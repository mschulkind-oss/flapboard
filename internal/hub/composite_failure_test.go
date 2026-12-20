package hub

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// openTrigger opens the hub's SQLite file directly so a test can install a
// failure trigger, the same fault-injection seam the roadmap tests use.
func openTrigger(t *testing.T, path, ddl string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
}

func compositeDBPath(h *Hub) string { return h.cfg.DBPath }

func noGroup(t *testing.T, ch <-chan []model.Event) {
	t.Helper()
	select {
	case g := <-ch:
		t.Fatalf("unexpected group %+v", g)
	case <-time.After(100 * time.Millisecond):
	}
}

// A failing first index transaction (step 3.1) publishes no comment.created,
// skips the update check and the update, and reports the comment stage.
func TestCompositeCommentIndexFailurePublishesNothing(t *testing.T) {
	h := newCompositeTestHub(t)
	tk := compositeTicket(t, h)
	gs, err := h.SubscribeGroups(context.Background(), index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer gs.Cancel()
	openTrigger(t, compositeDBPath(h), `CREATE TRIGGER fail_comment BEFORE INSERT ON events WHEN NEW.type = 'comment.created' BEGIN SELECT RAISE(FAIL, 'comment index down'); END`)

	checked := false
	_, _, err = h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
		Update:         UpdateTicketInput{Status: strp("in_progress"), Actor: "proj/agent"},
		Comment:        "note",
		PreUpdateCheck: func() (string, error) { checked = true; return "", nil },
	})
	var ce *CompositeError
	if !errors.As(err, &ce) || ce.Stage != CompositeStageComment {
		t.Fatalf("err = %v, want comment-stage composite error", err)
	}
	if checked {
		t.Fatal("PreUpdateCheck ran after the comment index failed")
	}
	noGroup(t, gs.Live)
	disk, _, err := h.store.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if disk.Status == "in_progress" {
		t.Fatal("update ran after the comment index failed")
	}
	evs, _ := h.index.EventsSince(0, index.EventFilter{})
	for _, ev := range evs {
		if ev.Type == "comment.created" || ev.Type == "ticket.status_changed" {
			t.Fatalf("event indexed after comment index failure: %+v", ev)
		}
	}
}

// A failing second transaction (step 3.4) rolls back completely: the comment and
// its untagged comment.created stay, no update event is indexed, the ticket file
// holds the update, and only the untagged comment.created is published.
func TestCompositeSecondTransactionFailureKeepsUntaggedComment(t *testing.T) {
	h := newCompositeTestHub(t)
	tk := compositeTicket(t, h)
	gs, err := h.SubscribeGroups(context.Background(), index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer gs.Cancel()
	openTrigger(t, compositeDBPath(h), `CREATE TRIGGER fail_update BEFORE INSERT ON events WHEN NEW.type = 'ticket.status_changed' BEGIN SELECT RAISE(FAIL, 'update index down'); END`)

	_, _, err = h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
		Update:  UpdateTicketInput{Status: strp("in_progress"), Actor: "proj/agent"},
		Comment: "note",
	})
	var ce *CompositeError
	if !errors.As(err, &ce) || ce.Stage != CompositeStageUpdate || !strings.Contains(err.Error(), "run reindex") {
		t.Fatalf("err = %v, want update-stage run-reindex error", err)
	}
	g := recvGroup(t, gs.Live)
	if len(g) != 1 || g[0].Type != "comment.created" {
		t.Fatalf("group = %+v", g)
	}
	if _, ok := batchOf(g[0]); ok {
		t.Fatalf("published comment is tagged: %#v", g[0].Payload)
	}
	noGroup(t, gs.Live)

	evs, _ := h.index.EventsSince(0, index.EventFilter{})
	var comments int
	for _, ev := range evs {
		if _, ok := batchOf(ev); ok {
			t.Fatalf("rolled-back batch left a tag: %+v", ev)
		}
		switch ev.Type {
		case "comment.created":
			comments++
			if ev.Seq != g[0].Seq {
				t.Fatalf("comment.created moved from seq %d to %d", g[0].Seq, ev.Seq)
			}
		case "ticket.status_changed":
			t.Fatalf("update event indexed after rollback: %+v", ev)
		}
	}
	if comments != 1 {
		t.Fatalf("comment.created rows = %d, want 1", comments)
	}
	_, idxComments, _ := h.index.GetTicket(tk.ID)
	if len(idxComments) != 1 {
		t.Fatalf("indexed comments = %d, want 1", len(idxComments))
	}
	disk, _, err := h.store.GetTicket(tk.ID)
	if err != nil || disk.Status != "in_progress" {
		t.Fatalf("ticket file status = %q (%v), want in_progress", disk.Status, err)
	}
}

// roadmapCompositeFixture syncs one unmaterialized roadmap entry in alpha and
// files the beta ticket a composite update will make depend on it.
func roadmapCompositeFixture(t *testing.T) (*Hub, string, model.Ticket) {
	t.Helper()
	h, st, _ := newTestRoadmapHub(t)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{Title: "Blocker", DocPath: "docs/blocker.md"}}}); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "beta", Kind: "task", Title: "Needs blocker", Actor: "beta/agent"})
	if err != nil {
		t.Fatal(err)
	}
	return h, filepath.Join(st.Root(), "flapboard.db"), tk
}

// When the update materializes a roadmap dependency, the untagged ticket.created
// is published first, and comment.created plus the update event follow as one
// tagged group at consecutive seqs after it.
func TestCompositeRoadmapEventsPrecedeTheBatch(t *testing.T) {
	h, _, tk := roadmapCompositeFixture(t)
	gs, err := h.SubscribeGroups(context.Background(), index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer gs.Cancel()

	if _, _, err := h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
		Update:  UpdateTicketInput{Status: strp("in_progress"), AddDependsOn: []string{"alpha:docs/blocker.md"}, Actor: "beta/agent"},
		Comment: "blocked on the roadmap item",
	}); err != nil {
		t.Fatal(err)
	}

	first := recvGroup(t, gs.Live)
	if len(first) != 1 || first[0].Type != "ticket.created" {
		t.Fatalf("first group = %+v, want the roadmap ticket.created", first)
	}
	if _, ok := batchOf(first[0]); ok {
		t.Fatalf("roadmap event tagged: %#v", first[0].Payload)
	}
	batch := recvGroup(t, gs.Live)
	if len(batch) != 2 || batch[0].Type != "comment.created" || batch[1].Type != "ticket.status_changed" {
		t.Fatalf("batch group = %+v", batch)
	}
	if batch[0].Seq <= first[0].Seq || batch[1].Seq != batch[0].Seq+1 {
		t.Fatalf("seqs: roadmap %d, batch %d,%d", first[0].Seq, batch[0].Seq, batch[1].Seq)
	}
	for i, ev := range batch {
		b, ok := batchOf(ev)
		if !ok || asInt(b["index"]) != i || asInt(b["size"]) != 2 {
			t.Fatalf("event %d batch = %#v", i, ev.Payload)
		}
	}

	// The index agrees: the moved comment.created left no gap readers can see,
	// and nothing falls between the batch events.
	evs, _ := h.index.EventsSince(first[0].Seq-1, index.EventFilter{})
	var types []string
	for _, ev := range evs {
		types = append(types, ev.Type)
	}
	if strings.Join(types, ",") != "ticket.created,comment.created,ticket.status_changed" {
		t.Fatalf("index order = %v", types)
	}
}

// When the roadmap step fails after committing ticket.created, the comment stays
// untagged at its original seq and is published before the roadmap event.
func TestCompositeRoadmapFailureAfterInterveningEvent(t *testing.T) {
	h, dbPath, tk := roadmapCompositeFixture(t)
	gs, err := h.SubscribeGroups(context.Background(), index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer gs.Cancel()
	openTrigger(t, dbPath, `CREATE TRIGGER fail_binding BEFORE UPDATE OF materialized_ticket_id ON roadmap_entries BEGIN SELECT RAISE(FAIL, 'binding failure'); END`)

	_, _, err = h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
		Update:  UpdateTicketInput{Status: strp("in_progress"), AddDependsOn: []string{"alpha:docs/blocker.md"}, Actor: "beta/agent"},
		Comment: "blocked",
	})
	var ce *CompositeError
	if !errors.As(err, &ce) || ce.Stage != CompositeStageUpdate {
		t.Fatalf("err = %v, want update-stage composite error", err)
	}
	c := recvGroup(t, gs.Live)
	r := recvGroup(t, gs.Live)
	if len(c) != 1 || c[0].Type != "comment.created" || len(r) != 1 || r[0].Type != "ticket.created" {
		t.Fatalf("groups = %+v then %+v", c, r)
	}
	if c[0].Seq >= r[0].Seq {
		t.Fatalf("comment seq %d not before roadmap seq %d", c[0].Seq, r[0].Seq)
	}
	for _, ev := range []model.Event{c[0], r[0]} {
		if _, ok := batchOf(ev); ok {
			t.Fatalf("event tagged after failure: %+v", ev)
		}
	}
	noGroup(t, gs.Live)
}

// A panic inside the locked section (here from PreUpdateCheck) must release the
// event lock and roadmapMu, so event writes, event reads, and roadmap syncs
// continue once the caller recovers.
func TestCompositePanicReleasesLocks(t *testing.T) {
	h, _, tk := roadmapCompositeFixture(t)

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("PreUpdateCheck panic was not propagated")
			}
		}()
		_, _, _ = h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
			// AddWatchers makes the composite hold roadmapMu as well.
			Update:         UpdateTicketInput{Status: strp("in_progress"), AddWatchers: []string{"carol/agent"}, Actor: "beta/agent"},
			Comment:        "boom",
			PreUpdateCheck: func() (string, error) { panic("check exploded") },
		})
	}()

	done := make(chan error, 1)
	go func() {
		if _, err := h.index.HeadSeq(); err != nil {
			done <- err
			return
		}
		if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "after", Actor: "beta/agent"}); err != nil {
			done <- err
			return
		}
		_, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{Title: "Blocker", DocPath: "docs/blocker.md"}}})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("event or roadmap lock still held after a recovered panic")
	}
}

package index

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestIndexFTS5AndRebuild(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "flapboard.db")
	idx, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	t1 := model.Ticket{
		ID:        "TILLR-1",
		Slug:      "sse-reconnect-drops-events",
		Project:   "tillr",
		Kind:      "bug",
		Title:     "SSE reconnect drops events",
		Body:      "When the client reconnects after a timeout, buffered events vanish.",
		Status:    "open",
		Priority:  "high",
		Labels:    []string{"repro-attached"},
		Reporter:  "consumer/agent",
		CreatedAt: now,
		UpdatedAt: now,
	}

	ev, err := idx.UpsertTicketAndEvent(t1, model.Event{
		Type:      "ticket.created",
		Project:   t1.Project,
		TicketID:  t1.ID,
		DisplayID: t1.DisplayID(),
		Status:    t1.Status,
		Kind:      t1.Kind,
		Actor:     t1.Reporter,
	}, "idem-1")
	if err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}
	if ev.Seq != 1 || ev.Epoch != idx.Epoch() {
		t.Fatalf("unexpected event: %+v", ev)
	}

	// Add comment and verify FTS5 matches comment text too.
	c1 := model.Comment{
		ID:        "01JTESTCOMMENT",
		TicketID:  t1.ID,
		Author:    "upstream/agent",
		Body:      "Reproduced with curlie and Last-Event-ID header.",
		CreatedAt: now.Add(time.Second),
	}
	t1.UpdatedAt = c1.CreatedAt
	if _, err := idx.AddCommentAndEvent(t1, c1, model.Event{
		Type:      "comment.created",
		Project:   t1.Project,
		TicketID:  t1.ID,
		DisplayID: t1.DisplayID(),
		Status:    t1.Status,
		Kind:      t1.Kind,
		Actor:     c1.Author,
	}, ""); err != nil {
		t.Fatalf("AddCommentAndEvent: %v", err)
	}

	res, err := idx.SearchTickets("curlie", ListFilter{Projects: []string{"tillr"}})
	if err != nil {
		t.Fatalf("SearchTickets: %v", err)
	}
	if len(res) != 1 || res[0].ID != "TILLR-1" {
		t.Fatalf("expected TILLR-1 from comment FTS5 search, got %+v", res)
	}

	// Forgiving lookup by slugged ID.
	got, comments, err := idx.GetTicket("tillr-1-sse-reconnect-drops-events")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if got.ID != "TILLR-1" || len(comments) != 1 {
		t.Fatalf("unexpected GetTicket: %+v comments=%+v", got, comments)
	}

	// Rebuild generates a fresh epoch and preserves searchable state.
	oldEpoch := idx.Epoch()
	newEpoch, count, err := idx.Rebuild(
		[]model.Project{{Slug: "tillr", DisplayName: "tillr", IDPrefix: "TILLR", CreatedAt: now}},
		[]store.TicketBundle{{Ticket: t1, Comments: []model.Comment{c1}}},
	)
	if err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if newEpoch == oldEpoch || count != 1 {
		t.Fatalf("Rebuild epoch=%q old=%q count=%d", newEpoch, oldEpoch, count)
	}
	res2, err := idx.SearchTickets("buffered", ListFilter{})
	if err != nil || len(res2) != 1 {
		t.Fatalf("post-rebuild FTS5 search failed: res=%+v err=%v", res2, err)
	}
}

func TestIndexThreadedCommentsAndProjectSearch(t *testing.T) {
	idx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	if err := idx.UpsertProject(model.Project{
		Slug:        "yolo-jail",
		DisplayName: "Yolo Jail",
		Description: "Podman sandbox runner",
		Repo:        "github.com/mschulkind-oss/yolo-jail",
		Keywords:    []string{"sandbox", "containers"},
		Metadata:    map[string]string{"owner": "platform"},
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}

	found, err := idx.SearchProjectSummaries("podman platform")
	if err != nil {
		t.Fatalf("SearchProjectSummaries: %v", err)
	}
	if len(found) != 1 || found[0].Slug != "yolo-jail" {
		t.Fatalf("SearchProjectSummaries got %+v, want yolo-jail", found)
	}

	// Verify composite PK allows both tickets to have c1 without collision.
	for _, tid := range []string{"TILLR-1", "TILLR-2"} {
		tk := model.Ticket{ID: tid, Slug: "test", Project: "tillr", Kind: "task", Title: tid, Status: "open", Priority: "normal", Reporter: "a", CreatedAt: now, UpdatedAt: now}
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "tillr", TicketID: tid, Actor: "a"}, ""); err != nil {
			t.Fatalf("UpsertTicket %s: %v", tid, err)
		}
		c := model.Comment{ID: "c1", TicketID: tid, Author: "a", Body: "root on " + tid, CreatedAt: now}
		if _, err := idx.AddCommentAndEvent(tk, c, model.Event{Type: "comment.created", Project: "tillr", TicketID: tid, Actor: "a"}, ""); err != nil {
			t.Fatalf("AddComment %s/c1: %v", tid, err)
		}
	}

	resolvedAt := now.Add(time.Minute)
	c1Resolved := model.Comment{
		ID: "c1", TicketID: "TILLR-1", Author: "a", Body: "root on TILLR-1",
		Resolved: true, ResolvedBy: "maintainer", ResolvedAt: &resolvedAt, CreatedAt: now,
	}
	tk1 := model.Ticket{ID: "TILLR-1", Slug: "test", Project: "tillr", Kind: "task", Title: "TILLR-1", Status: "open", Priority: "normal", Reporter: "a", CreatedAt: now, UpdatedAt: resolvedAt}
	if _, err := idx.UpdateCommentAndEvent(tk1, c1Resolved, model.Event{Type: "comment.resolved", Project: "tillr", TicketID: "TILLR-1", Actor: "maintainer"}); err != nil {
		t.Fatalf("UpdateCommentAndEvent: %v", err)
	}
	gotC, err := idx.GetComment("TILLR-1", "C1")
	if err != nil || !gotC.Resolved || gotC.ResolvedBy != "maintainer" {
		t.Fatalf("GetComment(TILLR-1, C1) = %+v, err=%v", gotC, err)
	}
}

func TestSearchTicketsHyphenatedFTS5Query(t *testing.T) {
	idx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	tk := model.Ticket{
		ID: "INBOX-1", Slug: "yolo-jail-pack-bug", Project: model.InboxProject,
		Kind: "bug", Title: "yolo-jail: pack build capture fails", Body: "Happens on Go modules.",
		Status: "open", Priority: "normal", Reporter: "project:flapboard/agent",
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: tk.Project, TicketID: tk.ID, Actor: tk.Reporter}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}

	res, err := idx.SearchTickets("yolo-jail", ListFilter{Projects: []string{model.InboxProject}})
	if err != nil {
		t.Fatalf("SearchTickets(\"yolo-jail\") failed: %v", err)
	}
	if len(res) != 1 || res[0].ID != "INBOX-1" {
		t.Fatalf("SearchTickets(\"yolo-jail\") = %+v, want [INBOX-1]", res)
	}
}

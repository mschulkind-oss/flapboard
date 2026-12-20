package hub

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func newCompositeTestHub(t *testing.T) *Hub {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "flapboard.db")}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "proj", DisplayName: "proj"}); err != nil {
		t.Fatal(err)
	}
	return h
}

func compositeTicket(t *testing.T, h *Hub) model.Ticket {
	t.Helper()
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "proj", Kind: "bug", Title: "Batch me", Actor: "proj/agent"})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func batchOf(ev model.Event) (map[string]any, bool) {
	b, ok := ev.Payload["batch"].(map[string]any)
	return b, ok
}

func asInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	}
	return -1
}

func strp(s string) *string { return &s }

func recvGroup(t *testing.T, ch <-chan []model.Event) []model.Event {
	t.Helper()
	select {
	case g := <-ch:
		return g
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for group")
	}
	return nil
}

func TestCompositeUpdatePublishesOneTaggedGroup(t *testing.T) {
	h := newCompositeTestHub(t)
	tk := compositeTicket(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gs, err := h.SubscribeGroups(ctx, index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer gs.Cancel()
	plain, err := h.Subscribe(ctx, index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Cancel()

	updated, comment, err := h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
		Update:  UpdateTicketInput{Status: strp("in_progress"), Actor: "proj/agent"},
		Comment: "starting",
	})
	if err != nil {
		t.Fatalf("composite: %v", err)
	}
	if updated.Status != "in_progress" || comment.ID == "" {
		t.Fatalf("updated=%+v comment=%+v", updated, comment)
	}

	g := recvGroup(t, gs.Live)
	if len(g) != 2 || g[0].Type != "comment.created" || g[1].Type != "ticket.status_changed" {
		t.Fatalf("group = %+v", g)
	}
	if g[1].Seq != g[0].Seq+1 {
		t.Fatalf("seqs not consecutive: %d, %d", g[0].Seq, g[1].Seq)
	}
	wantID := tk.ID + ":" + comment.ID
	for i, ev := range g {
		b, ok := batchOf(ev)
		if !ok || b["id"] != wantID || asInt(b["index"]) != i || asInt(b["size"]) != 2 {
			t.Fatalf("event %d batch = %#v", i, ev.Payload["batch"])
		}
	}
	if g[0].Payload["comment_id"] != comment.ID || g[1].Payload["to"] != "in_progress" {
		t.Fatalf("payloads changed: %#v %#v", g[0].Payload, g[1].Payload)
	}

	// Subscribe flattens the group onto Live, one by one, in order.
	for _, want := range []string{"comment.created", "ticket.status_changed"} {
		select {
		case ev := <-plain.Live:
			if ev.Type != want {
				t.Fatalf("plain Live got %s, want %s", ev.Type, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("plain Live timed out")
		}
	}

	// Stored events carry the marker too.
	evs, err := h.index.EventsSince(0, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var tagged int
	for _, ev := range evs {
		if b, ok := batchOf(ev); ok && b["id"] == wantID {
			tagged++
		}
	}
	if tagged != 2 {
		t.Fatalf("stored tagged events = %d, want 2 (%+v)", tagged, evs)
	}
}

func TestCompositeNonStatusUpdateEmitsTicketUpdated(t *testing.T) {
	h := newCompositeTestHub(t)
	tk := compositeTicket(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gs, err := h.SubscribeGroups(ctx, index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer gs.Cancel()
	if _, _, err := h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
		Update:  UpdateTicketInput{Priority: strp("high"), Actor: "proj/agent"},
		Comment: "bumping",
	}); err != nil {
		t.Fatal(err)
	}
	g := recvGroup(t, gs.Live)
	if len(g) != 2 || g[0].Type != "comment.created" || g[1].Type != "ticket.updated" {
		t.Fatalf("group = %+v", g)
	}
}

func TestCompositeFilterDropsOneEventLeavesOneEventGroup(t *testing.T) {
	h := newCompositeTestHub(t)
	tk := compositeTicket(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	only, err := h.SubscribeGroups(ctx, index.EventFilter{Types: []string{"ticket.status_changed"}}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer only.Cancel()
	none, err := h.SubscribeGroups(ctx, index.EventFilter{Types: []string{"ticket.created"}}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer none.Cancel()
	if _, _, err := h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
		Update:  UpdateTicketInput{Status: strp("in_progress"), Actor: "proj/agent"},
		Comment: "x",
	}); err != nil {
		t.Fatal(err)
	}
	g := recvGroup(t, only.Live)
	if len(g) != 1 || g[0].Type != "ticket.status_changed" {
		t.Fatalf("group = %+v", g)
	}
	select {
	case g := <-none.Live:
		t.Fatalf("fully filtered subscriber got %+v", g)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestCompositeUpdateFailureLeavesUntaggedComment(t *testing.T) {
	h := newCompositeTestHub(t)
	tk := compositeTicket(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gs, err := h.SubscribeGroups(ctx, index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer gs.Cancel()

	_, _, err = h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
		Update:  UpdateTicketInput{Status: strp("bogus"), Actor: "proj/agent"},
		Comment: "note",
	})
	var ce *CompositeError
	if !errors.As(err, &ce) || ce.Stage != CompositeStageUpdate {
		t.Fatalf("err = %v, want update-stage composite error", err)
	}
	g := recvGroup(t, gs.Live)
	if len(g) != 1 || g[0].Type != "comment.created" {
		t.Fatalf("group = %+v", g)
	}
	if _, ok := batchOf(g[0]); ok {
		t.Fatalf("failed composite tagged its comment: %#v", g[0].Payload)
	}

	// A refusing PreUpdateCheck behaves the same: the comment stays, untagged.
	_, _, err = h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
		Update:         UpdateTicketInput{Status: strp("in_progress"), Actor: "proj/agent"},
		Comment:        "refused",
		PreUpdateCheck: func() (string, error) { return "", errors.New("denied") },
	})
	if !errors.As(err, &ce) || ce.Stage != CompositeStageUpdate {
		t.Fatalf("err = %v", err)
	}
	g = recvGroup(t, gs.Live)
	if len(g) != 1 || g[0].Type != "comment.created" {
		t.Fatalf("group = %+v", g)
	}
	got, _, _ := h.GetTicket(tk.ID, "")
	if got.Status == "in_progress" {
		t.Fatal("refused update was applied")
	}

	// A missing ticket fails at the comment step and publishes nothing.
	_, _, err = h.UpdateTicketWithComment("PROJ-999", UpdateWithCommentInput{
		Update:  UpdateTicketInput{Status: strp("in_progress"), Actor: "proj/agent"},
		Comment: "x",
	})
	if !errors.As(err, &ce) || ce.Stage != CompositeStageComment {
		t.Fatalf("err = %v, want comment-stage", err)
	}
	select {
	case g := <-gs.Live:
		t.Fatalf("unexpected group %+v", g)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestCompositeStandaloneWritesCarryNoBatch(t *testing.T) {
	h := newCompositeTestHub(t)
	tk := compositeTicket(t, h)
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "plain", Actor: "proj/agent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: strp("in_progress"), Actor: "proj/agent"}); err != nil {
		t.Fatal(err)
	}
	evs, err := h.index.EventsSince(0, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if _, ok := batchOf(ev); ok {
			t.Fatalf("standalone event tagged: %+v", ev)
		}
	}
}

// Under -race, concurrent independent writes never publish ahead of a lower-seq
// batch, and never take a seq between the batch's two events.
func TestCompositeConcurrentWritesKeepSeqOrder(t *testing.T) {
	h := newCompositeTestHub(t)
	tk := compositeTicket(t, h)
	other := compositeTicket(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gs, err := h.SubscribeGroups(ctx, index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer gs.Cancel()

	const n = 8
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			st := "in_progress"
			if i%2 == 1 {
				st = "open"
			}
			if _, _, err := h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
				Update: UpdateTicketInput{Status: &st, Actor: "proj/agent"}, Comment: "c",
			}); err != nil {
				t.Error(err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			if _, _, _, err := h.AddComment(other.ID, AddCommentInput{Body: "noise", Actor: "proj/agent"}); err != nil {
				t.Error(err)
			}
		}
	}()
	wg.Wait()

	var last int64
	batches := 0
	for got := 0; got < 3*n; {
		g := recvGroup(t, gs.Live)
		for _, ev := range g {
			if ev.Seq <= last {
				t.Fatalf("seq %d published after %d", ev.Seq, last)
			}
			last = ev.Seq
		}
		if len(g) == 2 {
			batches++
			if g[1].Seq != g[0].Seq+1 {
				t.Fatalf("batch seqs %d,%d not consecutive", g[0].Seq, g[1].Seq)
			}
		}
		got += len(g)
	}
	if batches != n {
		t.Fatalf("batches = %d, want %d", batches, n)
	}
}

func TestCompositeFollowUpOfDoesNotDeadlock(t *testing.T) {
	h := newCompositeTestHub(t)
	tk := compositeTicket(t, h)
	parent := compositeTicket(t, h)
	done := make(chan error, 1)
	go func() {
		_, _, err := h.UpdateTicketWithComment(tk.ID, UpdateWithCommentInput{
			Update:  UpdateTicketInput{FollowUpOf: strp(parent.ID), Status: strp("in_progress"), Actor: "proj/agent"},
			Comment: "follow up",
		})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("composite with follow_up_of deadlocked")
	}
}

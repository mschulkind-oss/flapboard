package hub

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// fakeTicketTimer records a grace callback so tests fire it on demand, never by sleeping.
type fakeTicketTimer struct {
	fn      func()
	stopped bool
	fired   bool
}

func (f *fakeTicketTimer) Stop() bool {
	was := !f.stopped && !f.fired
	f.stopped = true
	return was
}

// fire runs the callback unless the timer was stopped, matching time.AfterFunc semantics for a
// callback already queued before Stop.
func (f *fakeTicketTimer) fire() {
	if f.stopped || f.fired {
		return
	}
	f.fired = true
	f.fn()
}

// newSecondaryHub adopts alpha (the primary duty project) and beta (where BETA-1 lives), then has
// beta reply to BETA-1 targeting alpha so alpha has un-acked attention. Grace timers are fakes.
func newSecondaryHub(t *testing.T) (*Hub, model.Ticket, *[]*fakeTicketTimer) {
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
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "human"}); err != nil {
			t.Fatal(err)
		}
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "beta", Kind: "question", Title: "Design question", Actor: "project:beta/agent"})
	if err != nil {
		t.Fatal(err)
	}
	var timers []*fakeTicketTimer
	h.tw.after = func(_ time.Duration, f func()) ticketWatchTimer {
		ft := &fakeTicketTimer{fn: f}
		timers = append(timers, ft)
		return ft
	}
	return h, tk, &timers
}

// replyToAlpha is beta's reply on tk that targets alpha, creating alpha attention.
func replyToAlpha(t *testing.T, h *Hub, tk model.Ticket, body string) {
	t.Helper()
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{Body: body, Actor: "project:beta/agent", To: []string{"alpha"}}); err != nil {
		t.Fatalf("beta reply: %v", err)
	}
}

// subscribeTest opens a live group subscription and returns its channel.
func subscribeTest(t *testing.T, h *Hub, f index.EventFilter) <-chan []model.Event {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sub, err := h.SubscribeGroups(ctx, f, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sub.Cancel)
	return sub.Live
}

// sentinel files an alpha ticket (an event the primary always receives) and returns everything the
// channel delivered up to and including it. Ordering on one channel means anything before the
// sentinel was delivered before it.
func sentinel(t *testing.T, h *Hub, ch <-chan []model.Event) []model.Event {
	t.Helper()
	s, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "task", Title: "sentinel", Actor: "human"})
	if err != nil {
		t.Fatal(err)
	}
	var got []model.Event
	deadline := time.After(5 * time.Second)
	for {
		select {
		case group := <-ch:
			for _, ev := range group {
				if ev.TicketID == s.ID && ev.Type == "ticket.created" {
					return got
				}
				got = append(got, ev)
			}
		case <-deadline:
			t.Fatal("timed out waiting for sentinel")
		}
	}
}

func hasTicketEvent(evs []model.Event, ticketID string) bool {
	for _, ev := range evs {
		if ev.TicketID == ticketID {
			return true
		}
	}
	return false
}

func primaryFilter() index.EventFilter { return index.EventFilter{ForProjects: []string{"alpha"}} }

func secondaryFilter(id string) index.EventFilter {
	return index.EventFilter{Tickets: []string{id}}
}

// TestSecondaryWatchSuppressesPrimaryWhileConnected covers AC1: with a secondary connected for
// alpha/BETA-1, a beta reply reaches only the secondary, and the primary never sees it.
func TestSecondaryWatchSuppressesPrimaryWhileConnected(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	defer release()
	primary := subscribeTest(t, h, primaryFilter())
	secondary := subscribeTest(t, h, secondaryFilter(tk.ID))

	replyToAlpha(t, h, tk, "need your input")
	before := sentinel(t, h, primary)
	if hasTicketEvent(before, tk.ID) {
		t.Fatalf("primary received %s while a secondary was connected: %+v", tk.ID, before)
	}
	// The secondary is a ticket filter with no for-projects, so it receives the reply directly.
	var got []model.Event
	deadline := time.After(5 * time.Second)
	for !hasTicketEvent(got, tk.ID) {
		select {
		case g := <-secondary:
			got = append(got, g...)
		case <-deadline:
			t.Fatal("secondary did not receive the reply")
		}
	}
}

// TestSecondaryWatchAllEventsKeepsPrimaryDuplicate covers the --all-events escape: the primary
// receives the live duplicate while the secondary is still connected.
func TestSecondaryWatchAllEventsKeepsPrimaryDuplicate(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	defer release()
	f := primaryFilter()
	f.AllEvents = true
	primary := subscribeTest(t, h, f)

	replyToAlpha(t, h, tk, "duplicate allowed")
	if !hasTicketEvent(sentinel(t, h, primary), tk.ID) {
		t.Fatal("AllEvents primary did not receive the live duplicate")
	}
}

// TestSecondaryWatchMultiProjectPrimaryGetsCopyFromUnsuppressedDuty proves a primary watching two
// projects is suppressed only when every named project has a secondary for the ticket.
func TestSecondaryWatchMultiProjectPrimaryGetsCopyFromUnsuppressedDuty(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	defer release()
	ev := model.Event{TicketID: tk.ID, Project: "beta", Type: "comment.created"}
	if h.TicketWatchSuppresses(index.EventFilter{ForProjects: []string{"alpha", "gamma"}}, ev) {
		t.Fatal("gamma has no secondary, so the multi-project primary must not be suppressed")
	}
	if !h.TicketWatchSuppresses(index.EventFilter{ForProjects: []string{"alpha"}}, ev) {
		t.Fatal("alpha has a live secondary, so its primary must be suppressed")
	}
	if h.TicketWatchSuppresses(index.EventFilter{Tickets: []string{tk.ID}, ForProjects: []string{"alpha"}}, ev) {
		t.Fatal("a ticket-scoped stream is a secondary and must never be suppressed")
	}
}

// TestTicketWatchRegistryIgnoresBadAndUnknownIDs proves one malformed or unknown ID never creates a
// partial registration, and that a lowercase ID resolves to the canonical key.
func TestTicketWatchRegistryIgnoresBadAndUnknownIDs(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{"bogus", "BETA-999", "beta-" + tk.ID[len("BETA-"):]}, 0)
	defer release()
	h.tw.mu.Lock()
	n := len(h.tw.entries)
	_, ok := h.tw.entries[ticketWatchKey{project: "alpha", ticket: tk.ID}]
	h.tw.mu.Unlock()
	if n != 1 || !ok {
		t.Fatalf("entries = %d (canonical present=%v), want exactly one canonical pair", n, ok)
	}
}

// TestSecondaryWatchBubblesUpAfterGraceWithPendingAttention covers AC3: a secondary disconnects
// without acknowledging, and on expiry the primary receives one attention.pending event.
func TestSecondaryWatchBubblesUpAfterGraceWithPendingAttention(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	replyToAlpha(t, h, tk, "unacked")
	primary := subscribeTest(t, h, primaryFilter())
	release()
	if len(*timers) != 1 {
		t.Fatalf("timers armed = %d, want 1 grace window", len(*timers))
	}
	(*timers)[0].fire()

	evs := sentinel(t, h, primary)
	var pending []model.Event
	for _, ev := range evs {
		if ev.Type == AttentionPendingEventType {
			pending = append(pending, ev)
		}
	}
	if len(pending) != 1 || pending[0].TicketID != tk.ID || pending[0].Payload["for_project"] != "alpha" || pending[0].Seq != 0 {
		t.Fatalf("attention.pending = %+v, want one unpersisted event for alpha on %s", pending, tk.ID)
	}
	if h.TicketWatchSuppresses(primaryFilter(), model.Event{TicketID: tk.ID}) {
		t.Fatal("suppression survived the expiry claim")
	}
}

// TestSecondaryWatchAckDuringGraceCancelsBubbleUp covers AC2: an ack cancels the pending timer, so
// a later expiry emits nothing and the primary is never woken.
func TestSecondaryWatchAckDuringGraceCancelsBubbleUp(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	replyToAlpha(t, h, tk, "handled")
	primary := subscribeTest(t, h, primaryFilter())
	release()
	if _, err := h.AckTicket(tk.ID, "project:alpha/agent", ""); err != nil {
		t.Fatal(err)
	}
	if !(*timers)[0].stopped {
		t.Fatal("ack did not stop the pending grace timer")
	}
	(*timers)[0].fire()
	for _, ev := range sentinel(t, h, primary) {
		if ev.Type == AttentionPendingEventType {
			t.Fatalf("acknowledged pair still bubbled up: %+v", ev)
		}
	}
}

// TestSecondaryWatchRevisionReplyCancelsGrace proves a revision-bound reply acknowledges through the
// same cancellation path as an ack, and that a failed write does not cancel.
func TestSecondaryWatchRevisionReplyCancelsGrace(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	release()
	if _, _, _, err := h.AddCommentRevision(tk.ID, AddCommentInput{Body: "bad", Actor: "project:alpha/agent", Revision: "not-a-token"}); err == nil {
		t.Fatal("malformed revision should fail")
	}
	if (*timers)[0].stopped {
		t.Fatal("a failed revision reply must not cancel the grace window")
	}
	if _, _, _, err := h.AddCommentRevision(tk.ID, AddCommentInput{Body: "ok", Actor: "project:alpha/agent", Revision: revToken(tk, 0)}); err != nil {
		t.Fatal(err)
	}
	if !(*timers)[0].stopped {
		t.Fatal("a successful revision-bound reply must cancel the grace window")
	}
}

// TestSecondaryWatchRearmBeforeExpirySuppressesSeamlessly covers AC4: a --once reconnect before the
// timer fires cancels it, and the primary is still suppressed.
func TestSecondaryWatchRearmBeforeExpirySuppressesSeamlessly(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	release()
	again := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	defer again()
	if !(*timers)[0].stopped {
		t.Fatal("re-arm did not stop the grace timer")
	}
	(*timers)[0].fire()
	if !h.TicketWatchSuppresses(primaryFilter(), model.Event{TicketID: tk.ID}) {
		t.Fatal("re-armed secondary lost suppression")
	}
}

// TestSecondaryWatchStaleCallbackCannotExpireNewerWindow proves each grace window has its own
// identity: an earlier window's callback cannot end a newer one.
func TestSecondaryWatchStaleCallbackCannotExpireNewerWindow(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	first := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	first()
	(*timers)[0].stopped = false // simulate a Stop race where the old callback still runs
	second := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	second()
	if len(*timers) != 2 {
		t.Fatalf("timers = %d, want a second window", len(*timers))
	}
	(*timers)[0].fire()
	if !h.TicketWatchSuppresses(primaryFilter(), model.Event{TicketID: tk.ID}) {
		t.Fatal("stale callback from the first window expired the second window")
	}
	(*timers)[1].fire()
	if h.TicketWatchSuppresses(primaryFilter(), model.Event{TicketID: tk.ID}) {
		t.Fatal("current window did not expire")
	}
}

// TestSecondaryWatchLateReplyAfterExpiryRoutesToPrimary covers AC5: once the secondary is gone and
// the grace window has expired, a later reply reaches the primary directly.
func TestSecondaryWatchLateReplyAfterExpiryRoutesToPrimary(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	release()
	(*timers)[0].fire()
	primary := subscribeTest(t, h, primaryFilter())
	replyToAlpha(t, h, tk, "late reply")
	if !hasTicketEvent(sentinel(t, h, primary), tk.ID) {
		t.Fatal("late reply after handoff did not reach the primary")
	}
}

// TestSecondaryWatchReleaseIsIdempotent proves duplicate release arms a single window, and a Hub
// close stops pending timers without leaking the registry.
func TestSecondaryWatchReleaseIsIdempotent(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	release()
	release()
	if len(*timers) != 1 {
		t.Fatalf("duplicate release armed %d windows, want 1", len(*timers))
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if !(*timers)[0].stopped {
		t.Fatal("hub close did not stop the pending timer")
	}
}

// TestSecondaryWatchZeroGraceBubblesUpImmediately keeps the zero-grace path deterministic.
func TestSecondaryWatchZeroGraceBubblesUpImmediately(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	replyToAlpha(t, h, tk, "immediate")
	primary := subscribeTest(t, h, primaryFilter())
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, 0)
	release()
	if len(*timers) != 0 {
		t.Fatalf("zero grace armed %d timers", len(*timers))
	}
	found := false
	for _, ev := range sentinel(t, h, primary) {
		found = found || ev.Type == AttentionPendingEventType
	}
	if !found {
		t.Fatal("zero grace did not bubble up immediately")
	}
}

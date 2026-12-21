package hub

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// fakeTicketTimer records a grace callback so tests fire it on demand, never by sleeping. Its
// state is guarded so a fire racing a Stop (the ack/expiry race) is well-defined under -race.
type fakeTicketTimer struct {
	mu      sync.Mutex
	fn      func()
	stopped bool
	fired   bool
}

func (f *fakeTicketTimer) Stop() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	was := !f.stopped && !f.fired
	f.stopped = true
	return was
}

func (f *fakeTicketTimer) isStopped() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopped
}

// fire runs the callback unless the timer was stopped, matching time.AfterFunc semantics for a
// callback already queued before Stop.
func (f *fakeTicketTimer) fire() {
	f.mu.Lock()
	if f.stopped || f.fired {
		f.mu.Unlock()
		return
	}
	f.fired = true
	f.mu.Unlock()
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

// TestSecondaryWatchMultiProjectPrimaryGetsCopyFromUnsuppressedDuty proves a multi-project primary
// is suppressed only for events no uncovered watched project makes eligible.
func TestSecondaryWatchMultiProjectPrimaryGetsCopyFromUnsuppressedDuty(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	defer release()
	multi := index.EventFilter{ForProjects: []string{"alpha", "gamma"}}
	// Ineligible for uncovered gamma: only covered alpha's duty matches, so suppressed.
	ineligible := model.Event{TicketID: tk.ID, Project: "beta", Type: "comment.created"}
	if !h.TicketWatchSuppresses(multi, ineligible) {
		t.Fatal("event eligible only for covered alpha must be suppressed for the multi-project primary")
	}
	// Eligible for uncovered gamma through Targets: the primary gets it.
	eligible := model.Event{TicketID: tk.ID, Project: "beta", Type: "ticket.updated", Targets: []string{"gamma"}}
	if h.TicketWatchSuppresses(multi, eligible) {
		t.Fatal("uncovered gamma makes the event eligible, so the multi-project primary must receive it")
	}
	if !h.TicketWatchSuppresses(index.EventFilter{ForProjects: []string{"alpha"}}, eligible) {
		t.Fatal("alpha has a live secondary, so its single-project primary must be suppressed")
	}
	if h.TicketWatchSuppresses(index.EventFilter{Tickets: []string{tk.ID}, ForProjects: []string{"alpha"}}, ineligible) {
		t.Fatal("a ticket-scoped stream is a secondary and must never be suppressed")
	}
}

// TestSecondaryWatchPartialDutyDeliversUncoveredOnce drives the partial-duty case through live
// delivery: a reply that alpha's secondary covers is withheld from the alpha+gamma primary, and a
// reply eligible for uncovered gamma reaches that primary exactly once.
func TestSecondaryWatchPartialDutyDeliversUncoveredOnce(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	defer release()
	primary := subscribeTest(t, h, index.EventFilter{ForProjects: []string{"alpha", "gamma"}})

	replyToAlpha(t, h, tk, "alpha only")
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "for gamma", Actor: "project:beta/agent", To: []string{"gamma"}}); err != nil {
		t.Fatal(err)
	}
	evs := sentinel(t, h, primary)
	var bodies []string
	for _, ev := range evs {
		if ev.TicketID == tk.ID && ev.Type == "comment.created" {
			bodies = append(bodies, ev.Type)
			if !slices.Contains(payloadStrings(ev.Payload, "to"), "gamma") {
				t.Fatalf("alpha-only reply leaked to the multi-project primary: %+v", ev)
			}
		}
	}
	if len(bodies) != 1 {
		t.Fatalf("multi-project primary got %d comment events for %s (%v), want exactly the gamma reply", len(bodies), tk.ID, bodies)
	}
}

// TestSecondaryWatchMovedAliasRegistersCanonicalKey proves a ticket registered under its moved-from
// alias resolves to the canonical ID and suppresses that ticket's live delivery for the owner.
func TestSecondaryWatchMovedAliasRegistersCanonicalKey(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	oldID := tk.ID
	_, moved, err := h.MoveTicket(oldID, MoveTicketInput{TargetProject: "alpha", Actor: "human"})
	if err != nil {
		t.Fatal(err)
	}
	if moved.ID == oldID || !strings.HasPrefix(moved.ID, "ALPHA-") {
		t.Fatalf("moved ticket ID = %q, want a new canonical ALPHA ID", moved.ID)
	}
	release := h.OpenTicketWatch("alpha", []string{oldID}, DefaultTicketWatchGrace)
	defer release()
	h.tw.mu.Lock()
	_, ok := h.tw.entries[ticketWatchKey{project: "alpha", ticket: moved.ID}]
	n := len(h.tw.entries)
	h.tw.mu.Unlock()
	if !ok || n != 1 {
		t.Fatalf("alias registration: entries=%d canonical present=%v, want one canonical entry", n, ok)
	}
	ev := model.Event{TicketID: moved.ID, Project: "alpha", Type: "comment.created"}
	if !h.TicketWatchSuppresses(primaryFilter(), ev) {
		t.Fatal("alias-registered secondary did not suppress the canonical ticket for the primary")
	}
}

// TestSecondaryWatchDirectSubscribeAndAllEvents covers the non-group Subscribe path: a registered
// secondary suppresses the duty stream, and AllEvents lifts suppression on the same stream.
func TestSecondaryWatchDirectSubscribeAndAllEvents(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	plain, err := h.Subscribe(ctx, primaryFilter(), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Cancel()
	all := primaryFilter()
	all.AllEvents = true
	open, err := h.Subscribe(ctx, all, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer open.Cancel()
	replyToAlpha(t, h, tk, "direct")
	sent, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "task", Title: "direct sentinel", Actor: "human"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	var openGot, plainDone, openDone bool
	for !(plainDone && openDone) {
		select {
		case ev := <-open.Live:
			if ev.TicketID == tk.ID && ev.Type == "comment.created" {
				openGot = true
			}
			if ev.TicketID == sent.ID && ev.Type == "ticket.created" {
				openDone = true
			}
		case ev := <-plain.Live:
			if ev.TicketID == tk.ID {
				t.Fatalf("suppressed direct Subscribe received %s", ev.Type)
			}
			if ev.TicketID == sent.ID && ev.Type == "ticket.created" {
				plainDone = true
			}
		case <-deadline:
			t.Fatal("direct subscribers did not reach the sentinel")
		}
	}
	if !openGot {
		t.Fatal("AllEvents direct subscriber did not receive the duplicate")
	}
}

// TestSecondaryWatchGammaPrimaryDeliveredWhileAlphaLeased proves a different primary whose project is
// not covered still receives an event eligible for it while alpha's secondary holds a lease.
func TestSecondaryWatchGammaPrimaryDeliveredWhileAlphaLeased(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	defer release()
	gamma := subscribeTest(t, h, index.EventFilter{ForProjects: []string{"gamma"}})
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "for gamma", Actor: "project:beta/agent", To: []string{"gamma"}}); err != nil {
		t.Fatal(err)
	}
	sent, _, err := h.CreateTicket(CreateTicketInput{Project: "gamma", Kind: "task", Title: "gamma sentinel", Actor: "human"})
	if err != nil {
		t.Fatal(err)
	}
	var got int
	deadline := time.After(5 * time.Second)
	for done := false; !done; {
		select {
		case group := <-gamma:
			for _, ev := range group {
				if ev.TicketID == tk.ID && ev.Type == "comment.created" {
					got++
				}
				if ev.TicketID == sent.ID && ev.Type == "ticket.created" {
					done = true
				}
			}
		case <-deadline:
			t.Fatal("gamma primary did not reach the sentinel")
		}
	}
	if got != 1 {
		t.Fatalf("gamma primary received %d copies of the eligible reply, want exactly 1", got)
	}
}

// TestSecondaryWatchReplayStaysGaplessWhileConnected proves replay is not suppressed: a resuming
// primary with a secondary connected still sees the ticket's events in ascending seq order.
func TestSecondaryWatchReplayStaysGaplessWhileConnected(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	defer release()
	replyToAlpha(t, h, tk, "replayed")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := h.SubscribeGroups(ctx, primaryFilter(), "", 0, true)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	var last int64
	found := false
	for _, ev := range sub.Replay {
		if ev.Seq <= last {
			t.Fatalf("replay not ascending: seq %d after %d", ev.Seq, last)
		}
		last = ev.Seq
		found = found || (ev.TicketID == tk.ID && ev.Type == "comment.created")
	}
	if !found {
		t.Fatal("replay withheld the secondary-covered ticket event")
	}
}

// TestSecondaryWatchBatchCoalescingPreservesBoundaries publishes composite groups directly: an
// all-suppressed group is never emitted, and a mixed group keeps only its survivor in one group.
func TestSecondaryWatchBatchCoalescingPreservesBoundaries(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := h.SubscribeGroups(ctx, primaryFilter(), "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	covered := model.Event{TicketID: tk.ID, Project: "beta", Type: "ticket.updated", Actor: "human", Targets: []string{"alpha"}}
	survivor := model.Event{TicketID: "BETA-999", Project: "beta", Type: "ticket.updated", Actor: "human", Targets: []string{"alpha"}}
	h.publish(covered)
	h.publish(covered, survivor)
	s, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "task", Title: "boundary sentinel", Actor: "human"})
	if err != nil {
		t.Fatal(err)
	}
	var groups [][]model.Event
	deadline := time.After(5 * time.Second)
	for done := false; !done; {
		select {
		case g := <-sub.Live:
			if len(g) == 0 {
				t.Fatal("empty group emitted")
			}
			groups = append(groups, g)
			done = g[0].TicketID == s.ID
		case <-deadline:
			t.Fatal("timed out waiting for boundary sentinel")
		}
	}
	if len(groups) != 2 {
		t.Fatalf("groups = %+v, want the all-suppressed group dropped and the mixed group kept", groups)
	}
	if len(groups[0]) != 1 || groups[0][0].TicketID != "BETA-999" {
		t.Fatalf("mixed group = %+v, want only the survivor in its own group", groups[0])
	}
}

// TestSecondaryWatchConcurrentConnectionsHoldUntilLast proves a pair with several connections keeps
// conns > 0 with no timer, a duplicate release decrements once, and only the last release arms.
func TestSecondaryWatchConcurrentConnectionsHoldUntilLast(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	const n = 8
	releases := make([]func(), n)
	done := make(chan struct{})
	for i := range n {
		go func() {
			releases[i] = h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
			done <- struct{}{}
		}()
	}
	for range n {
		<-done
	}
	k := ticketWatchKey{project: "alpha", ticket: tk.ID}
	h.tw.mu.Lock()
	conns := h.tw.entries[k].conns
	h.tw.mu.Unlock()
	if conns != n || len(*timers) != 0 {
		t.Fatalf("conns=%d timers=%d, want %d connections and no timer", conns, len(*timers), n)
	}
	for i := range n - 1 {
		go releases[i]()
		releases[i]()
	}
	releases[n-1]()
	h.tw.mu.Lock()
	conns = h.tw.entries[k].conns
	h.tw.mu.Unlock()
	if conns != 0 || len(*timers) != 1 {
		t.Fatalf("after last release conns=%d timers=%d, want 0 and one timer", conns, len(*timers))
	}
}

// TestSecondaryWatchNoCrossTicketOrProjectLeak proves a registration for one pair never suppresses
// another ticket or another owning project.
func TestSecondaryWatchNoCrossTicketOrProjectLeak(t *testing.T) {
	h, tk, _ := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	defer release()
	if h.TicketWatchSuppresses(primaryFilter(), model.Event{TicketID: "BETA-999", Project: "beta", Type: "comment.created"}) {
		t.Fatal("a different ticket was suppressed")
	}
	if h.TicketWatchSuppresses(index.EventFilter{ForProjects: []string{"gamma"}}, model.Event{TicketID: tk.ID, Project: "beta", Type: "comment.created"}) {
		t.Fatal("a different owning project was suppressed")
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
	if !(*timers)[0].isStopped() {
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
	if (*timers)[0].isStopped() {
		t.Fatal("a failed revision reply must not cancel the grace window")
	}
	if _, _, _, err := h.AddCommentRevision(tk.ID, AddCommentInput{Body: "ok", Actor: "project:alpha/agent", Revision: revToken(tk, 0)}); err != nil {
		t.Fatal(err)
	}
	if !(*timers)[0].isStopped() {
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
	if !(*timers)[0].isStopped() {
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
	(*timers)[0].mu.Lock()
	(*timers)[0].stopped = false // simulate a Stop race where the old callback still runs
	(*timers)[0].mu.Unlock()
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
	if !(*timers)[0].isStopped() {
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

// pendingEvents returns the attention.pending events in evs.
func pendingEvents(evs []model.Event) []model.Event {
	var out []model.Event
	for _, ev := range evs {
		if ev.Type == AttentionPendingEventType {
			out = append(out, ev)
		}
	}
	return out
}

// TestSecondaryWatchAckBeforeDisconnectLeavesNothingToBubble covers an acknowledgement that lands
// before the secondary ever disconnects: the later expiry finds no open attention and emits nothing.
func TestSecondaryWatchAckBeforeDisconnectLeavesNothingToBubble(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	replyToAlpha(t, h, tk, "handled early")
	if _, err := h.AckTicket(tk.ID, "project:alpha/agent", ""); err != nil {
		t.Fatal(err)
	}
	primary := subscribeTest(t, h, primaryFilter())
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	release()
	if len(*timers) != 1 {
		t.Fatalf("timers armed = %d, want 1", len(*timers))
	}
	(*timers)[0].fire()
	if got := pendingEvents(sentinel(t, h, primary)); len(got) != 0 {
		t.Fatalf("expiry after prior ack emitted %+v", got)
	}
}

// TestSecondaryWatchExpiryWithNoPendingItemEmitsNothing covers expiry on a pair that never had
// attention: the entry is still removed and no attention.pending is published.
func TestSecondaryWatchExpiryWithNoPendingItemEmitsNothing(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	primary := subscribeTest(t, h, primaryFilter())
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	release()
	(*timers)[0].fire()
	if got := pendingEvents(sentinel(t, h, primary)); len(got) != 0 {
		t.Fatalf("expiry without attention emitted %+v", got)
	}
	if h.TicketWatchSuppresses(primaryFilter(), model.Event{TicketID: tk.ID}) {
		t.Fatal("expiry claim left the entry in place")
	}
}

// TestSecondaryWatchPlainCommentDoesNotCancelGrace proves a comment without a revision token is not
// an acknowledgement and leaves the pending grace window armed.
func TestSecondaryWatchPlainCommentDoesNotCancelGrace(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	release()
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "plain", Actor: "project:alpha/agent"}); err != nil {
		t.Fatal(err)
	}
	if (*timers)[0].isStopped() {
		t.Fatal("plain comment cancelled the grace window")
	}
}

// TestSecondaryWatchUnrelatedProjectAckDoesNotCancelGrace proves an acknowledgement by another
// project does not cancel the (alpha, ticket) pair's grace window.
func TestSecondaryWatchUnrelatedProjectAckDoesNotCancelGrace(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	release()
	if _, err := h.AckTicket(tk.ID, "project:beta/agent", ""); err != nil {
		t.Fatal(err)
	}
	if (*timers)[0].isStopped() {
		t.Fatal("unrelated-project ack cancelled alpha's grace window")
	}
}

// TestSecondaryWatchMultiConnectionReleaseCountsToLast proves the window arms only when the second
// of two secondaries releases, not when the first does.
func TestSecondaryWatchMultiConnectionReleaseCountsToLast(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	first := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	second := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	first()
	if len(*timers) != 0 {
		t.Fatalf("1-of-2 release armed %d windows, want 0", len(*timers))
	}
	if !h.TicketWatchSuppresses(primaryFilter(), model.Event{TicketID: tk.ID}) {
		t.Fatal("1-of-2 release dropped suppression while a secondary remains")
	}
	second()
	if len(*timers) != 1 {
		t.Fatalf("2-of-2 release armed %d windows, want 1", len(*timers))
	}
}

// TestSecondaryWatchLateReplacementAfterExpiryStartsFreshWindow pauses the expiry callback between
// its claim and its wake publication, registers a replacement secondary inside that gap, and then
// lets the callback finish. The claimed expiry must still publish exactly one wake (the replacement
// must not retroactively suppress it), and releasing the replacement must arm a fresh window.
func TestSecondaryWatchLateReplacementAfterExpiryStartsFreshWindow(t *testing.T) {
	h, tk, timers := newSecondaryHub(t)
	replyToAlpha(t, h, tk, "unacked")
	primary := subscribeTest(t, h, primaryFilter())
	release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	release()
	if len(*timers) != 1 {
		t.Fatalf("timers armed = %d, want 1", len(*timers))
	}

	claimed := make(chan struct{})
	proceed := make(chan struct{})
	var once sync.Once
	h.tw.afterClaim = func(ticketWatchKey) {
		once.Do(func() { close(claimed) })
		<-proceed
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		(*timers)[0].fire()
	}()
	<-claimed

	// Expiry has claimed the window but not yet published: a replacement arrives now.
	replacement := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
	if !h.TicketWatchSuppresses(primaryFilter(), model.Event{TicketID: tk.ID, Type: "comment.created"}) {
		t.Fatal("replacement registered after the claim did not suppress the primary's ticket events")
	}
	close(proceed)
	<-done

	got := pendingEvents(sentinel(t, h, primary))
	if len(got) != 1 || got[0].TicketID != tk.ID {
		t.Fatalf("claimed expiry wakes = %+v, want exactly one for %s", got, tk.ID)
	}

	// The replacement's own release starts a fresh grace window, and that window expires normally.
	replacement()
	if len(*timers) != 2 || (*timers)[1].isStopped() {
		t.Fatalf("replacement release armed %d windows, want a fresh live window", len(*timers))
	}
	if !h.TicketWatchSuppresses(primaryFilter(), model.Event{TicketID: tk.ID, Type: "comment.created"}) {
		t.Fatal("fresh grace window must still suppress before it expires")
	}
	(*timers)[1].fire()
	if got := pendingEvents(sentinel(t, h, primary)); len(got) != 1 {
		t.Fatalf("fresh window expiry wakes = %d, want 1", len(got))
	}
}

// TestSecondaryWatchConcurrentAckAndExpiryHandoffAtMostOnce races an acknowledgement against the
// grace callback under -race. Either the ack wins (no bubble-up) or the expiry claim wins (one
// bubble-up); never both, and never a duplicate wake.
func TestSecondaryWatchConcurrentAckAndExpiryHandoffAtMostOnce(t *testing.T) {
	for i := 0; i < 8; i++ {
		h, tk, timers := newSecondaryHub(t)
		replyToAlpha(t, h, tk, "race")
		primary := subscribeTest(t, h, primaryFilter())
		release := h.OpenTicketWatch("alpha", []string{tk.ID}, DefaultTicketWatchGrace)
		release()
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); (*timers)[0].fire() }()
		go func() {
			defer wg.Done()
			if _, err := h.AckTicket(tk.ID, "project:alpha/agent", ""); err != nil {
				t.Error(err)
			}
		}()
		wg.Wait()
		if got := pendingEvents(sentinel(t, h, primary)); len(got) > 1 {
			t.Fatalf("iteration %d: %d bubble-ups, want at most 1", i, len(got))
		}
		if h.TicketWatchSuppresses(primaryFilter(), model.Event{TicketID: tk.ID}) {
			t.Fatalf("iteration %d: entry survived the ack/expiry race", i)
		}
	}
}

func payloadStrings(p map[string]any, key string) []string {
	raw, _ := p[key].([]string)
	if raw != nil {
		return raw
	}
	var out []string
	if arr, ok := p[key].([]any); ok {
		for _, v := range arr {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

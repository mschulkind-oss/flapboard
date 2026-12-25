package hub

import (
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

func newDeferralTestHub(t *testing.T) (*Hub, *[]*fakeTicketTimer, func(time.Time)) {
	t.Helper()
	dir := t.TempDir()
	storePath := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	st, err := store.NewMarkdownStore(storePath)
	if err != nil {
		t.Fatalf("store.NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(dbPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	cfg := &config.Config{StoreDir: storePath, DBPath: dbPath}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	var mu sync.Mutex
	cur := time.Now().UTC()
	h.SetClock(func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return cur
	})
	setNow := func(ts time.Time) {
		mu.Lock()
		cur = ts.UTC()
		mu.Unlock()
	}

	var timers []*fakeTicketTimer
	var timerMu sync.Mutex
	h.def.after = func(_ time.Duration, f func()) ticketWatchTimer {
		ft := &fakeTicketTimer{fn: f}
		timerMu.Lock()
		timers = append(timers, ft)
		timerMu.Unlock()
		return ft
	}

	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "human"}); err != nil {
			t.Fatalf("AdoptProject(%s): %v", slug, err)
		}
	}
	return h, &timers, setNow
}

func sentinelForProject(t *testing.T, h *Hub, ch <-chan []model.Event, proj string) []model.Event {
	t.Helper()
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: proj, Kind: "task", Title: "sentinel", Actor: "human"})
	if err != nil {
		t.Fatalf("sentinel CreateTicket(%s): %v", proj, err)
	}
	var seen []model.Event
	deadline := time.After(5 * time.Second)
	for {
		select {
		case grp := <-ch:
			for _, ev := range grp {
				if ev.TicketID == tk.ID && ev.Type == "ticket.created" {
					return seen
				}
				seen = append(seen, ev)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s sentinel %s", proj, tk.ID)
		}
	}
}

func TestDeferTicketAttentionLifecycleAndRenewal(t *testing.T) {
	h, timers, setNow := newDeferralTestHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "alpha",
		Title:   "Incoming triage item",
		Kind:    "bug",
		Actor:   "project:beta/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	t0 := tk.UpdatedAt.Add(time.Second)
	setNow(t0)

	items, err := h.ListAttention([]string{"alpha"}, false)
	if err != nil || len(items) != 1 || items[0].TicketID != tk.ID || items[0].Revision == "" {
		t.Fatalf("expected 1 attention item with revision, got %+v (err=%v)", items, err)
	}
	rev := items[0].Revision

	ttl := "5m"
	res, err := h.DeferTicketAttention(tk.ID, "project:alpha/agent", "", rev, &ttl)
	if err != nil || !res.Deferred || res.Deferral == nil {
		t.Fatalf("DeferTicketAttention: res=%+v err=%v", res, err)
	}
	if len(*timers) != 1 {
		t.Fatalf("expected 1 timer armed, got %d", len(*timers))
	}

	// Canonical ticket.md must remain untouched (no acked_by / seen_comments written).
	diskTicket, _, err := h.store.GetTicket(tk.ID)
	if err != nil {
		t.Fatalf("store.GetTicket: %v", err)
	}
	if len(diskTicket.AckedBy) != 0 || len(diskTicket.SeenComments) != 0 {
		t.Fatalf("defer mutated canonical Markdown: acked_by=%v seen_comments=%v", diskTicket.AckedBy, diskTicket.SeenComments)
	}

	// Suppressed from default ListAttention, visible with IncludeDeferred.
	if hidden, err := h.ListAttention([]string{"alpha"}, false); err != nil || len(hidden) != 0 {
		t.Fatalf("expected deferred ticket hidden, got %+v (err=%v)", hidden, err)
	}
	withDef, err := h.ListAttentionWithOptions([]string{"alpha"}, index.AttentionOptions{IncludeDeferred: true})
	if err != nil || len(withDef.Items) != 1 || withDef.Items[0].Deferral == nil {
		t.Fatalf("expected deferred item with metadata, got %+v (err=%v)", withDef, err)
	}

	// Renewing stops the old timer and keeps the ticket suppressed.
	setNow(t0.Add(time.Minute))
	ttl2 := "10m"
	res2, err := h.DeferTicketAttention(tk.ID, "project:alpha/agent", "", rev, &ttl2)
	if err != nil || !res2.Deferred || !(*timers)[0].isStopped() {
		t.Fatalf("expected renewal to stop old timer; res2=%+v err=%v stopped=%v", res2, err, (*timers)[0].isStopped())
	}

	// Explicit cancel removes suppression and stops active timer.
	cancelRes, err := h.CancelTicketDeferral(tk.ID, "project:alpha/agent", "")
	if err != nil || !cancelRes.Cancelled || !(*timers)[1].isStopped() {
		t.Fatalf("CancelTicketDeferral: res=%+v err=%v", cancelRes, err)
	}
	cancelAgain, err := h.CancelTicketDeferral(tk.ID, "project:alpha/agent", "")
	if err != nil || cancelAgain.Cancelled {
		t.Fatalf("second cancel should report false, got %+v err=%v", cancelAgain, err)
	}
	if back, err := h.ListAttention([]string{"alpha"}, false); err != nil || len(back) != 1 {
		t.Fatalf("expected ticket visible after cancel, got %+v (err=%v)", back, err)
	}
}

func TestDeferTicketExpiryRecoversLiveAndAdvancesPerProjectSeq(t *testing.T) {
	h, timers, setNow := newDeferralTestHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "alpha",
		Title:   "Shared ticket for alpha and beta",
		Kind:    "bug",
		Actor:   "project:gamma/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if tk, _, _, err = h.AddComment(tk.ID, AddCommentInput{
		Body:  "Paging @beta for input",
		To:    []string{"beta"},
		Actor: "project:gamma/agent",
	}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	t0 := tk.UpdatedAt.Add(time.Second)
	setNow(t0)

	alphaItems, err := h.ListAttention([]string{"alpha"}, false)
	if err != nil || len(alphaItems) != 1 {
		t.Fatalf("alpha attention: %+v %v", alphaItems, err)
	}
	betaBefore, err := h.ListAttention([]string{"beta"}, false)
	if err != nil || len(betaBefore) != 1 {
		t.Fatalf("beta attention before: %+v %v", betaBefore, err)
	}
	origAlphaSeq := alphaItems[0].LatestSeq
	origBetaSeq := betaBefore[0].LatestSeq

	ttl := "5m"
	if _, err := h.DeferTicketAttention(tk.ID, "project:alpha/agent", "", alphaItems[0].Revision, &ttl); err != nil {
		t.Fatalf("DeferTicketAttention: %v", err)
	}

	// Project B is unaffected by Project A's deferral.
	if betaDuring, err := h.ListAttention([]string{"beta"}, false); err != nil || len(betaDuring) != 1 {
		t.Fatalf("beta should remain visible while alpha deferred: %+v %v", betaDuring, err)
	}

	// Another ticket advances global seq past tk's original seq.
	tkOther, _, err := h.CreateTicket(CreateTicketInput{
		Project: "alpha",
		Title:   "Unrelated ticket B",
		Kind:    "task",
		Actor:   "project:gamma/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket(other): %v", err)
	}
	alphaDuring, err := h.ListAttention([]string{"alpha"}, false)
	if err != nil || len(alphaDuring) != 1 || alphaDuring[0].TicketID != tkOther.ID {
		t.Fatalf("expected only unrelated ticket B visible while A deferred, got %+v %v", alphaDuring, err)
	}
	otherSeq := alphaDuring[0].LatestSeq

	// Subscribe live --for alpha and --for beta streams, then fire expiry timer.
	alphaLive := subscribeTest(t, h, index.EventFilter{ForProjects: []string{"alpha"}})
	betaLive := subscribeTest(t, h, index.EventFilter{ForProjects: []string{"beta"}})
	explicitExpired := subscribeTest(t, h, index.EventFilter{
		ForProjects: []string{"alpha"},
		Types:       []string{model.AttentionDeferralExpiredEventType},
	})

	setNow(t0.Add(6 * time.Minute))
	(*timers)[0].fire()

	alphaSeen := sentinelForProject(t, h, alphaLive, "alpha")
	betaSeen := sentinelForProject(t, h, betaLive, "beta")
	// Trigger sentinel for explicitExpired by checking channel non-blockingly after alpha sentinel.
	var expEvs []model.Event
	deadline := time.After(2 * time.Second)
	for len(expEvs) == 0 {
		select {
		case grp := <-explicitExpired:
			for _, ev := range grp {
				if ev.Type == model.AttentionDeferralExpiredEventType {
					expEvs = append(expEvs, ev)
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for explicit attention.deferral_expired event")
		}
	}

	pends := pendingEvents(alphaSeen)
	if len(pends) != 1 {
		t.Fatalf("expected 1 live attention.pending for alpha, got %d (%+v)", len(pends), pends)
	}
	if pends[0].Seq != 0 || pends[0].TicketID != tk.ID {
		t.Fatalf("unexpected live pending event: %+v", pends[0])
	}
	if pends[0].Payload["deferral_expired"] != true || pends[0].Payload["deferred_revision"] != alphaItems[0].Revision || pends[0].Payload["revision"] == "" {
		t.Fatalf("missing expiry metadata on live pending payload: %+v", pends[0].Payload)
	}
	// Default --for alpha stream must NOT receive persisted attention.deferral_expired.
	for _, ev := range alphaSeen {
		if ev.Type == model.AttentionDeferralExpiredEventType {
			t.Fatalf("default --for stream must suppress attention.deferral_expired: %+v", ev)
		}
	}
	// Project B must NOT receive Project A's attention.pending wake.
	if len(pendingEvents(betaSeen)) != 0 {
		t.Fatalf("beta must not receive alpha's attention.pending: %+v", betaSeen)
	}

	// Alpha's LatestSeq for tk must now exceed otherSeq (and origAlphaSeq), while beta's stays unchanged!
	alphaAfter, err := h.ListAttention([]string{"alpha"}, false)
	if err != nil {
		t.Fatalf("alpha attention after expiry: %v", err)
	}
	var gotAlphaSeq int64
	var gotAlphaRev string
	for _, it := range alphaAfter {
		if it.TicketID == tk.ID {
			gotAlphaSeq = it.LatestSeq
			gotAlphaRev = it.Revision
		}
	}
	if gotAlphaSeq <= otherSeq || gotAlphaSeq <= origAlphaSeq {
		t.Fatalf("expected alpha LatestSeq (%d) > otherSeq (%d) and origAlphaSeq (%d)", gotAlphaSeq, otherSeq, origAlphaSeq)
	}
	betaAfter, err := h.ListAttention([]string{"beta"}, false)
	if err != nil {
		t.Fatalf("beta attention after expiry: %v", err)
	}
	var gotBetaSeq int64
	for _, it := range betaAfter {
		if it.TicketID == tk.ID {
			gotBetaSeq = it.LatestSeq
		}
	}
	if gotBetaSeq != origBetaSeq {
		t.Fatalf("beta LatestSeq for %s must stay %d, got %d (%+v)", tk.ID, origBetaSeq, gotBetaSeq, betaAfter)
	}

	// Re-deferring after expiry succeeds cleanly.
	if redef, err := h.DeferTicketAttention(tk.ID, "project:alpha/agent", "", gotAlphaRev, &ttl); err != nil || !redef.Deferred {
		t.Fatalf("re-defer after expiry failed: res=%+v err=%v", redef, err)
	}
}

func TestDeferTicketInvalidatedByNewerRevisionAndDependencyAndWorkerSuccess(t *testing.T) {
	h, timers, setNow := newDeferralTestHub(t)

	// Case 1: newer comment from another actor invalidates deferral immediately.
	tk1, _, err := h.CreateTicket(CreateTicketInput{
		Project: "alpha",
		Title:   "Comment invalidation",
		Kind:    "bug",
		Actor:   "project:beta/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket(tk1): %v", err)
	}
	t0 := tk1.UpdatedAt.Add(time.Second)
	setNow(t0)
	att1, _ := h.ListAttention([]string{"alpha"}, false)
	ttl := "5m"
	if _, err := h.DeferTicketAttention(tk1.ID, "project:alpha/agent", "", att1[0].Revision, &ttl); err != nil {
		t.Fatalf("defer tk1: %v", err)
	}
	if _, _, _, err := h.AddComment(tk1.ID, AddCommentInput{
		Body:  "New repro details",
		Actor: "project:beta/agent",
		To:    []string{"alpha"},
	}); err != nil {
		t.Fatalf("AddComment(tk1): %v", err)
	}
	if !(*timers)[0].isStopped() {
		t.Fatal("expected comment to stop deferral timer")
	}
	afterComment, _ := h.ListAttention([]string{"alpha"}, false)
	if len(afterComment) != 1 || afterComment[0].TicketID != tk1.ID {
		t.Fatalf("expected tk1 visible immediately after newer comment, got %+v", afterComment)
	}
	// Stale revision must be rejected with ErrDeferralRevisionChanged.
	if _, err := h.DeferTicketAttention(tk1.ID, "project:alpha/agent", "", att1[0].Revision, &ttl); !errors.Is(err, model.ErrDeferralRevisionChanged) {
		t.Fatalf("expected ErrDeferralRevisionChanged, got %v", err)
	}
	// Worker acks tk1 -> no pending attention -> defer returns Deferred: false.
	if _, err := h.AckTicket(tk1.ID, "project:alpha/agent", ""); err != nil {
		t.Fatalf("AckTicket(tk1): %v", err)
	}
	tk1Now, tk1Comments, _ := h.GetTicket(tk1.ID, "")
	setNow(tk1Now.UpdatedAt.Add(time.Second))
	freshRev := model.FormatTicketRevision(model.TicketRevision{
		TicketID:   tk1Now.ID,
		UpdatedAt:  tk1Now.UpdatedAt,
		CommentNum: model.MaxCommentNumber(tk1Comments),
		ReadAt:     h.now(),
	})
	noAtt, err := h.DeferTicketAttention(tk1.ID, "project:alpha/agent", "", freshRev, &ttl)
	if err != nil || noAtt.Deferred || noAtt.Reason != "no_pending_attention" {
		t.Fatalf("expected Deferred=false no_pending_attention, got %+v err=%v", noAtt, err)
	}

	// Case 2: blocker resolution invalidates deferral even when ticket updated_at & comment_num are unchanged.
	blocker, _, err := h.CreateTicket(CreateTicketInput{
		Project: "beta",
		Title:   "Blocker",
		Kind:    "task",
		Actor:   "project:beta/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket(blocker): %v", err)
	}
	dep, _, err := h.CreateTicket(CreateTicketInput{
		Project:   "alpha",
		Title:     "Dependent open ticket",
		Kind:      "task",
		DependsOn: []string{blocker.ID},
		Actor:     "project:gamma/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket(dep): %v", err)
	}
	setNow(dep.UpdatedAt.Add(time.Second))
	depAtt, _ := h.ListAttention([]string{"alpha"}, false)
	if len(depAtt) != 1 || depAtt[0].TicketID != dep.ID {
		t.Fatalf("expected dep attention, got %+v", depAtt)
	}
	if _, err := h.DeferTicketAttention(dep.ID, "project:alpha/agent", "", depAtt[0].Revision, &ttl); err != nil {
		t.Fatalf("defer dep: %v", err)
	}
	if hidden, _ := h.ListAttention([]string{"alpha"}, false); len(hidden) != 0 {
		t.Fatalf("expected dep deferred, got %+v", hidden)
	}
	resolved := "resolved"
	if _, err := h.UpdateTicket(blocker.ID, UpdateTicketInput{Status: &resolved, Actor: "project:beta/agent"}); err != nil {
		t.Fatalf("resolve blocker: %v", err)
	}
	depAfterResolve, _ := h.ListAttention([]string{"alpha"}, false)
	if len(depAfterResolve) != 1 || depAfterResolve[0].TicketID != dep.ID {
		t.Fatalf("expected dep to wake immediately on blocker resolution, got %+v", depAfterResolve)
	}

	// Case 3: worker status transition out of open cancels deferral and emits zero wakes.
	triaged := "triaged"
	if _, err := h.UpdateTicket(dep.ID, UpdateTicketInput{Status: &triaged, Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("triage dep: %v", err)
	}
	// Ack any remaining dependency_resolved attention.
	if _, err := h.AckTicket(dep.ID, "project:alpha/agent", ""); err != nil {
		t.Fatalf("ack dep: %v", err)
	}
	alphaLive := subscribeTest(t, h, index.EventFilter{ForProjects: []string{"alpha"}})
	for _, ft := range *timers {
		ft.fire()
	}
	if pends := pendingEvents(sentinelForProject(t, h, alphaLive, "alpha")); len(pends) != 0 {
		t.Fatalf("expected zero wakes after worker handled tickets, got %+v", pends)
	}
}

func TestDeferTicketHubRestartAndReindex(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	cfg := &config.Config{StoreDir: storePath, DBPath: dbPath}

	openHub := func(now time.Time) (*Hub, *[]*fakeTicketTimer) {
		st, err := store.NewMarkdownStore(storePath)
		if err != nil {
			t.Fatalf("store.NewMarkdownStore: %v", err)
		}
		idx, err := index.Open(dbPath)
		if err != nil {
			t.Fatalf("index.Open: %v", err)
		}
		h, err := New(cfg, st, idx)
		if err != nil {
			t.Fatalf("hub.New: %v", err)
		}
		h.SetClock(func() time.Time { return now })
		var timers []*fakeTicketTimer
		h.def.after = func(_ time.Duration, f func()) ticketWatchTimer {
			ft := &fakeTicketTimer{fn: f}
			timers = append(timers, ft)
			return ft
		}
		return h, &timers
	}

	t0 := time.Now().UTC()
	h1, _ := openHub(t0)
	if _, _, err := h1.AdoptProject(AdoptProjectInput{Slug: "alpha", Actor: "human"}); err != nil {
		t.Fatalf("adopt alpha: %v", err)
	}
	if _, _, err := h1.AdoptProject(AdoptProjectInput{Slug: "beta", Actor: "human"}); err != nil {
		t.Fatalf("adopt beta: %v", err)
	}
	tkUnexpired, _, err := h1.CreateTicket(CreateTicketInput{Project: "alpha", Title: "Unexpired", Kind: "bug", Actor: "project:beta/agent"})
	if err != nil {
		t.Fatalf("CreateTicket(1): %v", err)
	}
	tkOverdue, _, err := h1.CreateTicket(CreateTicketInput{Project: "alpha", Title: "Overdue", Kind: "bug", Actor: "project:beta/agent"})
	if err != nil {
		t.Fatalf("CreateTicket(2): %v", err)
	}
	t1 := tkOverdue.UpdatedAt.Add(time.Second)
	h1.SetClock(func() time.Time { return t1 })

	att, _ := h1.ListAttention([]string{"alpha"}, false)
	if len(att) != 2 {
		t.Fatalf("expected 2 pending items, got %d", len(att))
	}
	var revUnexp, revOverdue string
	var origOverdueSeq int64
	for _, it := range att {
		switch it.TicketID {
		case tkUnexpired.ID:
			revUnexp = it.Revision
		case tkOverdue.ID:
			revOverdue = it.Revision
			origOverdueSeq = it.LatestSeq
		}
	}
	ttlLong := "1h"
	ttlShort := "2m"
	if _, err := h1.DeferTicketAttention(tkUnexpired.ID, "project:alpha/agent", "", revUnexp, &ttlLong); err != nil {
		t.Fatalf("defer unexpired: %v", err)
	}
	if _, err := h1.DeferTicketAttention(tkOverdue.ID, "project:alpha/agent", "", revOverdue, &ttlShort); err != nil {
		t.Fatalf("defer overdue: %v", err)
	}
	if err := h1.Close(); err != nil {
		t.Fatalf("h1.Close: %v", err)
	}

	// Restart hub 5 minutes later: tkOverdue expires on startup (bumping its seq); tkUnexpired stays deferred.
	t2 := t1.Add(5 * time.Minute)
	st2, err := store.NewMarkdownStore(storePath)
	if err != nil {
		t.Fatalf("store.NewMarkdownStore(2): %v", err)
	}
	idx2, err := index.Open(dbPath)
	if err != nil {
		t.Fatalf("index.Open(2): %v", err)
	}
	// Open hub with wall clock still ahead of tkOverdue.ExpiresAt? Use real short TTL or check rehydrate directly:
	// Since Hub.New calls h.now() before SetClock is called on h2, use real time.Now() + 1h vs past!
	// Let's re-defer tkOverdue with an already-past expires_at via SQLite? No, let's test both:
	// First verify h2 at real wall clock (t1 was ~now, so ttlShort 2m is still in future; let's verify unexpired survives restart).
	h2, err := New(cfg, st2, idx2)
	if err != nil {
		t.Fatalf("hub.New(2): %v", err)
	}
	defer func() { _ = h2.Close() }()

	// Unexpired rows survive restart and remain hidden.
	if hidden, err := h2.ListAttention([]string{"alpha"}, false); err != nil || len(hidden) != 0 {
		t.Fatalf("expected both unexpired deferrals to survive restart, got %+v err=%v", hidden, err)
	}

	// Simulate restart after tkOverdue's expires_at by advancing clock and running rehydrateDeferrals.
	h2.SetClock(func() time.Time { return t2 })
	if err := h2.rehydrateDeferrals(); err != nil {
		t.Fatalf("rehydrateDeferrals: %v", err)
	}
	afterRehydrate, err := h2.ListAttention([]string{"alpha"}, false)
	if err != nil || len(afterRehydrate) != 1 || afterRehydrate[0].TicketID != tkOverdue.ID {
		t.Fatalf("expected only overdue ticket surfaced after rehydrate, got %+v err=%v", afterRehydrate, err)
	}
	if afterRehydrate[0].LatestSeq <= origOverdueSeq {
		t.Fatalf("expected overdue ticket seq (%d) > original (%d)", afterRehydrate[0].LatestSeq, origOverdueSeq)
	}

	// Reindex drops remaining deferrals and surfaces all unacknowledged tickets cleanly.
	if _, _, err := h2.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	afterReindex, err := h2.ListAttention([]string{"alpha"}, false)
	if err != nil || len(afterReindex) != 2 {
		t.Fatalf("expected both tickets visible after reindex, got %+v err=%v", afterReindex, err)
	}
}

// collectGroupsUntil reads live groups from ch until done reports true, failing the test on timeout.
func collectGroupsUntil(t *testing.T, ch <-chan []model.Event, done func([]model.Event) bool) []model.Event {
	t.Helper()
	var seen []model.Event
	deadline := time.After(5 * time.Second)
	for {
		select {
		case grp := <-ch:
			seen = append(seen, grp...)
			if done(seen) {
				return seen
			}
		case <-deadline:
			t.Fatalf("timed out waiting for live events; seen %+v", seen)
		}
	}
}

// pendingForTicket counts live attention.pending events for ticketID.
func pendingForTicket(evs []model.Event, ticketID string) []model.Event {
	var out []model.Event
	for _, ev := range pendingEvents(evs) {
		if ev.TicketID == ticketID {
			out = append(out, ev)
		}
	}
	return out
}

// TestDeferralComposesWithSecondaryTicketWatchTimers coordinates the deferral expiry callback and
// a secondary ticket watch's grace callback on the same ticket, plus an unrelated ticket's wake.
// Neither registry suppresses the other, and concurrent callbacks complete without deadlock.
func TestDeferralComposesWithSecondaryTicketWatchTimers(t *testing.T) {
	h, timers, setNow := newDeferralTestHub(t)
	var graceMu sync.Mutex
	var graceTimers []*fakeTicketTimer
	h.tw.after = func(_ time.Duration, f func()) ticketWatchTimer {
		ft := &fakeTicketTimer{fn: f}
		graceMu.Lock()
		graceTimers = append(graceTimers, ft)
		graceMu.Unlock()
		return ft
	}

	tk1, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Title: "deferred", Kind: "bug", Actor: "project:beta/agent"})
	if err != nil {
		t.Fatalf("CreateTicket(tk1): %v", err)
	}
	tk2, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Title: "unrelated", Kind: "bug", Actor: "project:beta/agent"})
	if err != nil {
		t.Fatalf("CreateTicket(tk2): %v", err)
	}
	t0 := tk2.UpdatedAt.Add(time.Second)
	setNow(t0)

	att, err := h.ListAttention([]string{"alpha"}, false)
	if err != nil || len(att) != 2 {
		t.Fatalf("expected 2 attention items, got %+v (err=%v)", att, err)
	}
	var rev1 string
	for _, it := range att {
		if it.TicketID == tk1.ID {
			rev1 = it.Revision
		}
	}
	ttl := "5m"
	if _, err := h.DeferTicketAttention(tk1.ID, "project:alpha/agent", "", rev1, &ttl); err != nil {
		t.Fatalf("defer tk1: %v", err)
	}
	if len(*timers) != 1 {
		t.Fatalf("expected deferral timer armed, got %d", len(*timers))
	}

	primary := subscribeTest(t, h, index.EventFilter{ForProjects: []string{"alpha"}})
	release := h.OpenTicketWatch("alpha", []string{tk1.ID}, 15*time.Second)

	// Unrelated ticket wakes live immediately while tk1 is deferred and its secondary is connected.
	if _, _, _, err := h.AddComment(tk2.ID, AddCommentInput{Body: "new info", Actor: "project:beta/agent", To: []string{"alpha"}}); err != nil {
		t.Fatalf("AddComment(tk2): %v", err)
	}
	collectGroupsUntil(t, primary, func(evs []model.Event) bool {
		for _, ev := range evs {
			if ev.TicketID == tk2.ID && ev.Type == "comment.created" {
				return true
			}
		}
		return false
	})
	if (*timers)[0].isStopped() {
		t.Fatal("unrelated ticket wake must not stop tk1's deferral timer")
	}

	// Deferral expiry fires while the same-ticket secondary is still connected: the live wake is
	// not suppressed by the ticket watch registry.
	setNow(t0.Add(6 * time.Minute))
	(*timers)[0].fire()
	seen := collectGroupsUntil(t, primary, func(evs []model.Event) bool {
		return len(pendingForTicket(evs, tk1.ID)) > 0
	})
	expiry := pendingForTicket(seen, tk1.ID)
	if len(expiry) != 1 || expiry[0].Seq != 0 || expiry[0].Payload["deferral_expired"] != true {
		t.Fatalf("expected one live expiry wake for tk1 while secondary connected, got %+v", expiry)
	}

	// Re-defer, then release the secondary so its grace timer is armed. Fire both callbacks at once.
	if _, err := h.DeferTicketAttention(tk1.ID, "project:alpha/agent", "", rev1, &ttl); err != nil {
		t.Fatalf("re-defer tk1: %v", err)
	}
	release()
	graceMu.Lock()
	if len(graceTimers) != 1 {
		graceMu.Unlock()
		t.Fatalf("expected one secondary grace timer, got %d", len(graceTimers))
	}
	grace := graceTimers[0]
	graceMu.Unlock()

	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); (*timers)[len(*timers)-1].fire() }()
		go func() { defer wg.Done(); grace.fire() }()
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent deferral expiry and secondary grace callbacks deadlocked")
	}

	seen = collectGroupsUntil(t, primary, func(evs []model.Event) bool {
		return len(pendingForTicket(evs, tk1.ID)) >= 2
	})
	var expiries, bubbles int
	for _, ev := range pendingForTicket(seen, tk1.ID) {
		if ev.Seq != 0 {
			t.Fatalf("live wake must be live-only (Seq 0): %+v", ev)
		}
		if ev.Payload["deferral_expired"] == true {
			expiries++
		} else {
			bubbles++
		}
	}
	if expiries != 1 || bubbles != 1 {
		t.Fatalf("expected one expiry wake and one bubble-up wake, got expiry=%d bubble=%d", expiries, bubbles)
	}
}

// TestDeferralCancelledByRevisionBoundAckAndComment establishes an active deferral and clears it with
// a revision-bound acknowledgement or a revision-bound comment. Firing the old callback afterwards
// must produce no expiry event, and the persisted row must be gone.
func TestDeferralCancelledByRevisionBoundAckAndComment(t *testing.T) {
	ttl := "5m"
	cases := []struct {
		name  string
		clear func(t *testing.T, h *Hub, id, rev string)
	}{
		{"revision_ack", func(t *testing.T, h *Hub, id, rev string) {
			if _, err := h.AckTicketRevision(id, "project:alpha/agent", "", rev); err != nil {
				t.Fatalf("AckTicketRevision: %v", err)
			}
		}},
		{"revision_comment", func(t *testing.T, h *Hub, id, rev string) {
			if _, _, _, err := h.AddCommentRevision(id, AddCommentInput{Body: "handled", Actor: "project:alpha/agent", Revision: rev}); err != nil {
				t.Fatalf("AddCommentRevision: %v", err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, timers, setNow := newDeferralTestHub(t)
			tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Title: "triage", Kind: "bug", Actor: "project:beta/agent"})
			if err != nil {
				t.Fatalf("CreateTicket: %v", err)
			}
			setNow(tk.UpdatedAt.Add(time.Second))
			att, err := h.ListAttention([]string{"alpha"}, false)
			if err != nil || len(att) != 1 {
				t.Fatalf("expected 1 attention item, got %+v (err=%v)", att, err)
			}
			if _, err := h.DeferTicketAttention(tk.ID, "project:alpha/agent", "", att[0].Revision, &ttl); err != nil {
				t.Fatalf("DeferTicketAttention: %v", err)
			}
			if len(*timers) != 1 {
				t.Fatalf("expected 1 deferral timer, got %d", len(*timers))
			}
			old := (*timers)[0]

			live := subscribeTest(t, h, index.EventFilter{ForProjects: []string{"alpha"}})
			tc.clear(t, h, tk.ID, att[0].Revision)
			if !old.isStopped() {
				t.Fatal("clearing revision did not stop the deferral timer")
			}
			if rows, err := h.index.ListAttentionDeferrals(); err != nil || len(rows) != 0 {
				t.Fatalf("expected persisted deferral cleared, got %+v (err=%v)", rows, err)
			}
			// An acknowledgement clears attention; a revision-bound reply cancels the deferral but leaves
			// the ticket's open attention to the owner's later acknowledgement.
			if tc.name == "revision_ack" {
				if vis, err := h.ListAttention([]string{"alpha"}, false); err != nil || len(vis) != 0 {
					t.Fatalf("expected no attention after acknowledgement, got %+v (err=%v)", vis, err)
				}
			}

			// Simulate the already-queued callback running after cancellation.
			old.fn()
			seen := sentinelForProject(t, h, live, "alpha")
			for _, ev := range seen {
				if ev.Type == model.AttentionDeferralExpiredEventType || (ev.Type == AttentionPendingEventType && ev.TicketID == tk.ID) {
					t.Fatalf("cancelled deferral replayed expiry event: %+v", ev)
				}
			}
		})
	}
}

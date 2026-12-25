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

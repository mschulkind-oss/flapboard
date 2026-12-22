package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// TestProjectedCallerKeyCanonical: the caller key ignores slice order of Projects and Bindings, and
// distinguishes a nil bound from an empty non-nil bound.
func TestProjectedCallerKeyCanonical(t *testing.T) {
	t.Parallel()
	a := policy.Principal{ID: "p", Kind: policy.PrincipalProject, Projects: []string{"alpha", "beta"}}
	b := policy.Principal{ID: "p", Kind: policy.PrincipalProject, Projects: []string{"beta", "alpha"}}
	if projectedCallerKey(a, nil) != projectedCallerKey(b, nil) {
		t.Fatalf("project order changed the caller key")
	}
	if projectedCallerKey(a, nil) == projectedCallerKey(a, []string{}) {
		t.Fatalf("nil bound and empty non-nil bound share a caller key")
	}
	if projectedCallerKey(a, []string{"x", "y"}) != projectedCallerKey(a, []string{"y", "x"}) {
		t.Fatalf("bound order changed the caller key")
	}
	if projectedCallerKey(a, nil) == projectedCallerKey(policy.Principal{ID: "q", Kind: policy.PrincipalProject}, nil) {
		t.Fatalf("distinct principals share a caller key")
	}
}

// TestProjectedStateGenBumpsOnShrinkAndInvalidation: a same-epoch readability change (a previously
// readable sequence disappears) and an observed mode switch each bump gen, and append-only calls keep it.
func TestProjectedStateGenBumpsOnShrinkAndInvalidation(t *testing.T) {
	t.Parallel()
	_, h := setupProjectedFixture(t)
	srv, err := New(h, Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	p := partnerPrincipal()
	key := projectedCallerKey(p, nil)

	first, err := srv.projectedEventLog(p, nil, false)
	if err != nil || first.LoadErr || first.NotProjected {
		t.Fatalf("first projection: log=%+v err=%v", first, err)
	}
	if !strings.HasPrefix(first.Epoch, first.BaseEpoch+"-p") || strings.Contains(first.Epoch, ":") {
		t.Fatalf("projected epoch %q not of the form <epoch>-p<boot>-<gen>", first.Epoch)
	}
	again, err := srv.projectedEventLog(p, nil, false)
	if err != nil || again.Epoch != first.Epoch {
		t.Fatalf("stable projection changed epoch: %q -> %q (err=%v)", first.Epoch, again.Epoch, err)
	}

	// Simulate a readable sequence vanishing at the same epoch: the stored prefix no longer matches.
	srv.projectedSeqMu.Lock()
	st := srv.projectedSeq[key]
	st.readableSeqs = append(st.readableSeqs, 1<<40)
	srv.projectedSeqMu.Unlock()
	shrunk, err := srv.projectedEventLog(p, nil, false)
	if err != nil || shrunk.Epoch == first.Epoch {
		t.Fatalf("shrinkage kept epoch %q (err=%v)", shrunk.Epoch, err)
	}

	if !srv.checkProjectedStreamMode(p, nil) {
		t.Fatalf("audience principal not in projected mode")
	}
	srv.invalidateProjectedSeq(p, nil)
	bumped, err := srv.projectedEventLog(p, nil, false)
	if err != nil || bumped.Epoch == shrunk.Epoch {
		t.Fatalf("invalidation kept epoch %q (err=%v)", bumped.Epoch, err)
	}
}

// TestProjectedHeadCountsReadableOnly: VisibleHead counts exactly the readable events, stamped 1..n.
func TestProjectedHeadCountsReadableOnly(t *testing.T) {
	t.Parallel()
	_, h := setupProjectedFixture(t)
	srv, err := New(h, Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	p := partnerPrincipal()
	log, err := srv.projectedEventLog(p, nil, false)
	if err != nil {
		t.Fatalf("projectedEventLog: %v", err)
	}
	if log.VisibleHead != int64(len(log.Readable)) {
		t.Fatalf("VisibleHead=%d, readable=%d", log.VisibleHead, len(log.Readable))
	}
	for i, ev := range log.Readable {
		if ev.Seq != int64(i+1) || ev.Epoch != log.Epoch {
			t.Fatalf("readable[%d] seq=%d epoch=%q, want %d %q", i, ev.Seq, ev.Epoch, i+1, log.Epoch)
		}
	}
}

// TestHealthAudienceMemberUsesProjectedEpoch: an audience member's /v1/health reports the projected epoch
// and visible head, never the global epoch.
func TestHealthAudienceMemberUsesProjectedEpoch(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", provPartnerTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/health (partner) status=%d: %s", code, body)
	}
	m := decodeJSONMap(t, body)
	if epoch, _ := m["epoch"].(string); !strings.Contains(epoch, "-p") || epoch == h.Epoch() {
		t.Fatalf("partner health epoch=%v, want projected (global %q)", m["epoch"], h.Epoch())
	}
}

// TestHealthOwnerKeepsGlobalEpoch: a hub-level owner keeps today's global epoch and head.
func TestHealthOwnerKeepsGlobalEpoch(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/health (owner) status=%d: %s", code, body)
	}
	if m := decodeJSONMap(t, body); m["epoch"] != h.Epoch() {
		t.Fatalf("owner health epoch=%v, want global %q", m["epoch"], h.Epoch())
	}
}

// TestAttentionProjectedEpochMatchesHealth: /v1/attention keeps its envelope and reports the same projected
// epoch as /v1/health for the same audience caller, and a bare cursor beyond the projected head resets.
func TestAttentionProjectedEpochMatchesHealth(t *testing.T) {
	t.Parallel()
	ts, _ := setupProjectedFixture(t)
	client := ts.Client()
	_, hb := doReq(t, client, http.MethodGet, ts.URL+"/v1/health", provPartnerTok, "", "", nil)
	healthEpoch := decodeJSONMap(t, hb)["epoch"]

	code, body := doReq(t, client, http.MethodGet, ts.URL+"/v1/attention?for=beta&after_seq=999", provPartnerTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention (partner) status=%d: %s", code, body)
	}
	m := decodeJSONMap(t, body)
	if m["epoch"] != healthEpoch {
		t.Fatalf("attention epoch=%v, health epoch=%v", m["epoch"], healthEpoch)
	}
	if _, has := m["head_seq"]; has {
		t.Fatalf("attention carries head_seq: %s", body)
	}
	if _, ok := m["items"].([]any); !ok {
		t.Fatalf("attention items missing: %s", body)
	}
}

// TestAttentionOwnerKeepsGlobalEpoch: a hub-level owner keeps the global epoch on /v1/attention.
func TestAttentionOwnerKeepsGlobalEpoch(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/attention?for=beta", provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention (owner) status=%d: %s", code, body)
	}
	if m := decodeJSONMap(t, body); m["epoch"] != h.Epoch() {
		t.Fatalf("owner attention epoch=%v, want global %q", m["epoch"], h.Epoch())
	}
}

// projectedPartnerGrant lets the partner bridge read beta's roadmap and tickets as an audience member.
func projectedPartnerGrant() model.PolicyRule {
	return model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read"},
		Principals:   []string{partnerPrincipal().ID},
		Projects:     []string{"beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
}

// partnerPrincipal is the principal of the partner bridge token used by the projected fixture.
func partnerPrincipal() policy.Principal {
	return policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "")
}

// setupProjectedFixture builds a hub where the partner caller holds an audience view on beta.
func setupProjectedFixture(t *testing.T) (*httptest.Server, *hub.Hub) {
	t.Helper()
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{projectedPartnerGrant()}}, partnerSharing)
	return ts, h
}

// projectedPartnerSharing gives beta one audience whose principal is the partner bridge.
const projectedPartnerSharing = "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"

// projectedNoAudienceSharing is beta's sharing with the audience removed: the partner leaves audience mode.
const projectedNoAudienceSharing = "repositories: [acme/beta]\nroadmap_source: acme/beta\n"

// seedBetaTickets makes beta public (the partner grant only covers public projects) and files three
// tickets in it; the last one is the newest event on the hub.
func seedBetaTickets(t *testing.T, h *hub.Hub) string {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(h.Store().Root(), "beta", "project.yaml"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open beta project.yaml: %v", err)
	}
	if _, err := f.WriteString("visibility: public\n"); err != nil {
		t.Fatalf("write beta visibility: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close beta project.yaml: %v", err)
	}
	var last string
	for _, title := range []string{"first beta ticket", "second beta ticket", "third beta ticket"} {
		tk, _, err := h.CreateTicket(hub.CreateTicketInput{
			Project: "beta",
			Kind:    "task",
			Title:   title,
			Actor:   "project:alpha/agent",
		})
		if err != nil {
			t.Fatalf("CreateTicket %q: %v", title, err)
		}
		last = tk.ID
	}
	return last
}

// newProjectedTestServer returns a Server whose projected state is driven directly by the test.
func newProjectedTestServer(t *testing.T, h *hub.Hub) *Server {
	t.Helper()
	srv, err := New(h, Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	return srv
}

// mustProjection runs projectedEventLog for the partner and fails on any error.
func mustProjection(t *testing.T, srv *Server, p policy.Principal, bound []string) projectedLog {
	t.Helper()
	log, err := srv.projectedEventLog(p, bound, false)
	if err != nil {
		t.Fatalf("projectedEventLog: %v", err)
	}
	return log
}

// projectedStateView is a copy of one caller's projected state taken under projectedSeqMu.
type projectedStateView struct {
	present     bool
	gen         uint64
	baseEpoch   string
	readable    []int64
	invalidated bool
}

func snapshotProjectedState(srv *Server, key string) projectedStateView {
	srv.projectedSeqMu.Lock()
	defer srv.projectedSeqMu.Unlock()
	st := srv.projectedSeq[key]
	if st == nil {
		return projectedStateView{}
	}
	return projectedStateView{
		present:     true,
		gen:         st.gen,
		baseEpoch:   st.baseEpoch,
		readable:    slices.Clone(st.readableSeqs),
		invalidated: st.invalidated,
	}
}

// setStoredReadable overwrites the stored readable prefix for key, simulating a readability change.
func setStoredReadable(srv *Server, key string, seqs []int64) {
	srv.projectedSeqMu.Lock()
	defer srv.projectedSeqMu.Unlock()
	srv.projectedSeq[key].readableSeqs = slices.Clone(seqs)
}

// TestProjectedGenExactBumpsOnReadabilityChanges: same-epoch shrinkage and retroactive insertion before a
// previously readable event each bump gen by exactly one, while an append-only extension keeps gen.
func TestProjectedGenExactBumpsOnReadabilityChanges(t *testing.T) {
	t.Parallel()
	_, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	srv := newProjectedTestServer(t, h)
	p := partnerPrincipal()
	key := projectedCallerKey(p, nil)

	first := mustProjection(t, srv, p, nil)
	if len(first.Readable) < 2 {
		t.Fatalf("fixture has %d readable events, want at least 2", len(first.Readable))
	}
	base := snapshotProjectedState(srv, key)
	if !base.present || base.gen != 1 || len(base.readable) != len(first.Readable) {
		t.Fatalf("initial state=%+v, want gen 1 with %d readable", base, len(first.Readable))
	}

	// Append-only: the stored prefix is one shorter than the current readable set. gen is kept.
	setStoredReadable(srv, key, base.readable[:len(base.readable)-1])
	appended := mustProjection(t, srv, p, nil)
	if appended.Epoch != first.Epoch || snapshotProjectedState(srv, key).gen != base.gen {
		t.Fatalf("append-only change bumped gen: epoch %q -> %q", first.Epoch, appended.Epoch)
	}

	// Same-epoch shrinkage: the stored prefix holds a sequence that no longer is readable.
	before := snapshotProjectedState(srv, key)
	setStoredReadable(srv, key, append(slices.Clone(before.readable), 1<<40))
	shrunk := mustProjection(t, srv, p, nil)
	if got := snapshotProjectedState(srv, key).gen; got != before.gen+1 || shrunk.Epoch == first.Epoch {
		t.Fatalf("shrinkage: gen %d -> %d, epoch %q (first %q)", before.gen, got, shrunk.Epoch, first.Epoch)
	}

	// Retroactive insertion: an event becomes readable before the previously readable first event, so the
	// stored prefix no longer matches the start of the current readable set.
	before = snapshotProjectedState(srv, key)
	setStoredReadable(srv, key, before.readable[1:])
	inserted := mustProjection(t, srv, p, nil)
	if got := snapshotProjectedState(srv, key).gen; got != before.gen+1 || inserted.Epoch == shrunk.Epoch {
		t.Fatalf("retroactive insertion: gen %d -> %d, epoch %q (prior %q)", before.gen, got, inserted.Epoch, shrunk.Epoch)
	}
}

// TestProjectedModeSwitchInvalidationObserved: leaving audience mode is observed by checkProjectedStreamMode
// and by projectedEventLog (NotProjected), and returning to audience mode gets a new projected epoch.
func TestProjectedModeSwitchInvalidationObserved(t *testing.T) {
	t.Parallel()
	_, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	srv := newProjectedTestServer(t, h)
	p := partnerPrincipal()
	key := projectedCallerKey(p, nil)

	first := mustProjection(t, srv, p, nil)
	if first.NotProjected {
		t.Fatalf("partner not projected before the switch")
	}

	writeCharterSharing(t, h, "beta", projectedNoAudienceSharing)
	if srv.checkProjectedStreamMode(p, nil) {
		t.Fatalf("checkProjectedStreamMode still reports audience mode after the audience was removed")
	}
	if !snapshotProjectedState(srv, key).invalidated {
		t.Fatalf("checkProjectedStreamMode did not invalidate the stored projected state")
	}
	off := mustProjection(t, srv, p, nil)
	if !off.NotProjected || off.Epoch != "" {
		t.Fatalf("projectedEventLog after the switch: NotProjected=%v epoch=%q, want NotProjected", off.NotProjected, off.Epoch)
	}

	writeCharterSharing(t, h, "beta", projectedPartnerSharing)
	if !srv.checkProjectedStreamMode(p, nil) {
		t.Fatalf("checkProjectedStreamMode did not report audience mode after the audience returned")
	}
	before := snapshotProjectedState(srv, key)
	back := mustProjection(t, srv, p, nil)
	if back.NotProjected || back.Epoch == first.Epoch || snapshotProjectedState(srv, key).gen != before.gen+1 {
		t.Fatalf("returning to audience mode kept projected epoch %q (first %q)", back.Epoch, first.Epoch)
	}
}

// TestProjectedEventLogRetryExhaustionFailsClosed: when every attempt sees the epoch move, projectedEventLog
// returns an error after projectedMaxAttempts tries and leaves the caller's stored state untouched.
func TestProjectedEventLogRetryExhaustionFailsClosed(t *testing.T) {
	_, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	srv := newProjectedTestServer(t, h)
	p := partnerPrincipal()
	key := projectedCallerKey(p, nil)

	mustProjection(t, srv, p, nil)
	before := snapshotProjectedState(srv, key)
	if !before.present {
		t.Fatalf("no stored state before exhaustion")
	}

	attempts := 0
	projectedAttemptHook = func() {
		attempts++
		if _, _, err := h.Reindex(); err != nil {
			t.Errorf("Reindex in hook: %v", err)
		}
	}
	t.Cleanup(func() { projectedAttemptHook = nil })

	log, err := srv.projectedEventLog(p, nil, false)
	if err == nil || !strings.Contains(err.Error(), "unstable") {
		t.Fatalf("exhausted projection err=%v, want epoch-unstable error", err)
	}
	if log.NotProjected || log.LoadErr || log.Epoch != "" || len(log.Readable) != 0 {
		t.Fatalf("exhausted projection leaked a view: %+v", log)
	}
	if attempts != projectedMaxAttempts {
		t.Fatalf("attempts=%d, want %d", attempts, projectedMaxAttempts)
	}
	after := snapshotProjectedState(srv, key)
	if after.gen != before.gen || after.baseEpoch != before.baseEpoch || after.invalidated != before.invalidated ||
		!slices.Equal(after.readable, before.readable) {
		t.Fatalf("exhaustion mutated projected state: before=%+v after=%+v", before, after)
	}
}

// TestHealthRetryExhaustionReportsZeroHead: the HTTP health probe fails closed (head_seq 0) when the
// projection cannot stabilize.
func TestHealthRetryExhaustionReportsZeroHead(t *testing.T) {
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	projectedAttemptHook = func() {
		if _, _, err := h.Reindex(); err != nil {
			t.Errorf("Reindex in hook: %v", err)
		}
	}
	t.Cleanup(func() { projectedAttemptHook = nil })
	code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", provPartnerTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/health status=%d: %s", code, body)
	}
	if m := decodeJSONMap(t, body); m["head_seq"] != float64(0) {
		t.Fatalf("exhausted health head_seq=%v, want 0: %s", m["head_seq"], body)
	}
}

// TestProjectedEventLogRacesIndexRebuild: concurrent Index rebuilds never produce a torn view. Every
// success is internally consistent and in the current caller's projected epoch; failures are epoch errors.
func TestProjectedEventLogRacesIndexRebuild(t *testing.T) {
	t.Parallel()
	_, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	srv := newProjectedTestServer(t, h)
	p := partnerPrincipal()

	const rounds = 40
	var wg sync.WaitGroup
	errs := make(chan string, rounds*2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			if _, _, err := h.Reindex(); err != nil {
				errs <- fmt.Sprintf("Reindex: %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < rounds; i++ {
			log, err := srv.projectedEventLog(p, nil, false)
			if err != nil {
				if !strings.Contains(err.Error(), "unstable") {
					errs <- fmt.Sprintf("unexpected error: %v", err)
				}
				continue
			}
			if log.NotProjected || log.LoadErr {
				errs <- fmt.Sprintf("partner view not projected: %+v", log)
				continue
			}
			if !strings.HasPrefix(log.Epoch, log.BaseEpoch+"-p") {
				errs <- fmt.Sprintf("epoch %q not derived from base %q", log.Epoch, log.BaseEpoch)
			}
			if log.VisibleHead != int64(len(log.Readable)) {
				errs <- fmt.Sprintf("VisibleHead=%d, readable=%d", log.VisibleHead, len(log.Readable))
			}
			for i, ev := range log.Readable {
				if ev.Seq != int64(i+1) || ev.Epoch != log.Epoch {
					errs <- fmt.Sprintf("readable[%d] seq=%d epoch=%q, want %d %q", i, ev.Seq, ev.Epoch, i+1, log.Epoch)
					break
				}
			}
		}
	}()
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Error(msg)
	}
}

const projectedMixedTok = "fb_projected_mixed"

// newMixedRoleServer builds a hub where bridge:mixed owns alpha and is also an audience member of beta.
// Its token is bound to alpha only, so beta stays outside its bound projects while its audience view
// still selects the projected sequence space.
func newMixedRoleServer(t *testing.T) (*httptest.Server, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Policy: model.PolicyConfig{Rules: []model.PolicyRule{{
			Effect:       "allow",
			Actions:      []string{"project:discover", "roadmap:read", "ticket:read"},
			Principals:   []string{"bridge:mixed", "bridge:partner"},
			Projects:     []string{"beta"},
			Visibilities: []string{"public", "peers", "private"},
		}}},
		Tokens: []config.TokenEntry{
			{Name: "admin", Value: provAdminTok},
			{Name: "mixed", Kind: "bridge", Value: projectedMixedTok, Projects: []string{"alpha"}},
			// Unbound audience member of beta: may watch beta's projected stream, never alpha's.
			{Name: "partner", Kind: "bridge", Value: provPartnerTok},
		},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	srv, err := New(h, Options{DisableWebUI: true, TrustActorHeader: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	seedRoadmapFixture(t, ts, ts.URL, provAdminTok)
	writeCharterSharing(t, h, "beta", "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:mixed, bridge:partner]\n")
	for _, title := range []string{"first alpha ticket", "second alpha ticket"} {
		if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: title, Actor: "project:alpha/agent"}); err != nil {
			t.Fatalf("CreateTicket alpha: %v", err)
		}
	}
	return ts, h
}

// TestMixedRoleCallerUsesProjectedSpaceOnBothEndpoints: a caller that owns alpha and is in beta's audience
// gets one caller-wide projected epoch and head from /v1/health and the same epoch from /v1/attention.
func TestMixedRoleCallerUsesProjectedSpaceOnBothEndpoints(t *testing.T) {
	t.Parallel()
	ts, h := newMixedRoleServer(t)
	seedBetaTickets(t, h)
	client := ts.Client()

	code, hb := doReq(t, client, http.MethodGet, ts.URL+"/v1/health", projectedMixedTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/health (mixed) status=%d: %s", code, hb)
	}
	health := decodeJSONMap(t, hb)
	epoch, _ := health["epoch"].(string)
	if !strings.Contains(epoch, "-p") || epoch == h.Epoch() {
		t.Fatalf("mixed health epoch=%q, want projected (global %q)", epoch, h.Epoch())
	}
	if health["head_seq"] != float64(2) {
		t.Fatalf("mixed health head_seq=%v, want 2 owned alpha events", health["head_seq"])
	}

	code, ab := doReq(t, client, http.MethodGet, ts.URL+"/v1/attention?for=alpha", projectedMixedTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention (mixed) status=%d: %s", code, ab)
	}
	if got := decodeJSONMap(t, ab)["epoch"]; got != epoch {
		t.Fatalf("mixed attention epoch=%v, health epoch=%q", got, epoch)
	}

	// The projected cursor at the caller's own head (2) is the same space on both endpoints: nothing is newer.
	code, ab = doReq(t, client, http.MethodGet, ts.URL+"/v1/attention?for=alpha&after_seq="+epoch+":2", projectedMixedTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention after_seq at head status=%d: %s", code, ab)
	}
	if got := decodeJSONMap(t, ab)["epoch"]; got != epoch {
		t.Fatalf("cursor at head changed epoch to %v", got)
	}
}

// TestNonAudienceAttentionKeepsGlobalEpoch: a token with no audience view keeps the global epoch on
// /v1/attention, and its cursor is still compared against the global epoch.
func TestNonAudienceAttentionKeepsGlobalEpoch(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	client := ts.Client()
	code, body := doReq(t, client, http.MethodGet, ts.URL+"/v1/attention?for=alpha", provScopedTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention (scoped) status=%d: %s", code, body)
	}
	if m := decodeJSONMap(t, body); m["epoch"] != h.Epoch() {
		t.Fatalf("non-audience attention epoch=%v, want global %q", m["epoch"], h.Epoch())
	}
	code, body = doReq(t, client, http.MethodGet, ts.URL+"/v1/attention?for=alpha&after_seq="+h.Epoch()+":1", provScopedTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention (scoped, cursor) status=%d: %s", code, body)
	}
	if m := decodeJSONMap(t, body); m["epoch"] != h.Epoch() {
		t.Fatalf("non-audience cursor response epoch=%v, want global %q", m["epoch"], h.Epoch())
	}
}

// breakProjectCatalog makes the project catalog unreadable: the store root becomes a regular file, so
// ListProjects fails and the read gate fails closed (loadErr) for every caller.
func breakProjectCatalog(t *testing.T, h *hub.Hub) {
	t.Helper()
	root := h.Store().Root()
	saved := root + ".saved"
	if err := os.Rename(root, saved); err != nil {
		t.Fatalf("move store root: %v", err)
	}
	if err := os.WriteFile(root, []byte("not a directory"), 0o644); err != nil {
		t.Fatalf("replace store root: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Remove(root)
		_ = os.Rename(saved, root)
	})
}

// TestHealthCatalogLoadErrFailsClosed: with the catalog unreadable, /v1/health reports head_seq 0 for every
// caller, including the hub owner.
func TestHealthCatalogLoadErrFailsClosed(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	breakProjectCatalog(t, h)
	for _, tc := range []struct{ name, tok, actor string }{
		{"partner", provPartnerTok, ""},
		{"owner", provAdminTok, "human:admin"},
	} {
		code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", tc.tok, tc.actor, "", nil)
		if code != http.StatusOK {
			t.Fatalf("%s: GET /v1/health status=%d: %s", tc.name, code, body)
		}
		m := decodeJSONMap(t, body)
		if m["head_seq"] != float64(0) {
			t.Fatalf("%s: head_seq=%v with catalog unreadable, want 0: %s", tc.name, m["head_seq"], body)
		}
	}
}

// TestAttentionCatalogLoadErrFailsClosed: with the catalog unreadable, /v1/attention returns no items and
// the base epoch, even for a cursor that would otherwise select items.
func TestAttentionCatalogLoadErrFailsClosed(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	breakProjectCatalog(t, h)
	code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/attention?for=beta&after_seq=0", provPartnerTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention status=%d: %s", code, body)
	}
	m := decodeJSONMap(t, body)
	if items, _ := m["items"].([]any); len(items) != 0 {
		t.Fatalf("attention items with catalog unreadable: %s", body)
	}
	if m["epoch"] != failClosedEpoch {
		t.Fatalf("attention epoch=%v with catalog unreadable, want fail-closed %q", m["epoch"], failClosedEpoch)
	}
}

// TestAttentionPendingItemUsesProjectedSeq: a readable pending item reports the projected sequence of its
// latest event, agreeing with the health epoch, and a stale-epoch cursor returns every pending item.
func TestAttentionPendingItemUsesProjectedSeq(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	// A ticket filed into beta by another project is a pending incoming item for beta.
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "incoming beta ticket", Actor: "project:other/agent"})
	if err != nil {
		t.Fatalf("CreateTicket incoming: %v", err)
	}
	client := ts.Client()
	_, hb := doReq(t, client, http.MethodGet, ts.URL+"/v1/health", provPartnerTok, "", "", nil)
	health := decodeJSONMap(t, hb)
	epoch, _ := health["epoch"].(string)

	code, body := doReq(t, client, http.MethodGet, ts.URL+"/v1/attention?for=beta", provPartnerTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention (partner) status=%d: %s", code, body)
	}
	m := decodeJSONMap(t, body)
	if m["epoch"] != epoch {
		t.Fatalf("attention epoch=%v, health epoch=%q", m["epoch"], epoch)
	}
	items, _ := m["items"].([]any)
	var found map[string]any
	for _, raw := range items {
		if it, ok := raw.(map[string]any); ok && it["ticket_id"] == tk.ID {
			found = it
		}
	}
	if found == nil {
		t.Fatalf("pending item %s missing from attention: %s", tk.ID, body)
	}
	seq, _ := found["latest_seq"].(float64)
	if seq < 1 || seq > health["head_seq"].(float64) {
		t.Fatalf("latest_seq=%v outside projected head %v", found["latest_seq"], health["head_seq"])
	}

	// A cursor from a previous epoch is stale: every pending item is returned again.
	code, body = doReq(t, client, http.MethodGet, ts.URL+"/v1/attention?for=beta&after_seq=stale-epoch:999", provPartnerTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention (stale cursor) status=%d: %s", code, body)
	}
	m = decodeJSONMap(t, body)
	if m["epoch"] != epoch {
		t.Fatalf("stale cursor epoch=%v, want %q", m["epoch"], epoch)
	}
	if again, _ := m["items"].([]any); len(again) != len(items) {
		t.Fatalf("stale cursor returned %d items, want all %d", len(again), len(items))
	}
}

// lastGlobalSeqOf returns the global sequence of the newest persisted event on ticketID.
func lastGlobalSeqOf(t *testing.T, h *hub.Hub, ticketID string) int64 {
	t.Helper()
	events, err := h.Index().EventsSince(0, index.EventFilter{})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	var last int64
	for _, ev := range events {
		if ev.TicketID == ticketID && ev.Seq > last {
			last = ev.Seq
		}
	}
	if last == 0 {
		t.Fatalf("no persisted events for %s", ticketID)
	}
	return last
}

// globalHeadSeq returns the hub-wide head sequence as the JSON number a health response carries.
func globalHeadSeq(t *testing.T, h *hub.Hub) float64 {
	t.Helper()
	head, err := h.HeadSeq()
	if err != nil {
		t.Fatalf("HeadSeq: %v", err)
	}
	return float64(head)
}

// fileIncomingTicket files a ticket into project from another project, making it a pending item there.
func fileIncomingTicket(t *testing.T, h *hub.Hub, project, title string) string {
	t.Helper()
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: project, Kind: "task", Title: title, Actor: "project:other/agent"})
	if err != nil {
		t.Fatalf("CreateTicket %q: %v", title, err)
	}
	return tk.ID
}

// attentionItemFor returns the attention item for ticketID from a /v1/attention body.
func attentionItemFor(t *testing.T, body []byte, ticketID string) map[string]any {
	t.Helper()
	items, _ := decodeJSONMap(t, body)["items"].([]any)
	for _, raw := range items {
		if it, ok := raw.(map[string]any); ok && it["ticket_id"] == ticketID {
			return it
		}
	}
	t.Fatalf("attention item %s missing: %s", ticketID, body)
	return nil
}

// attentionIDs returns the ticket IDs in a /v1/attention body.
func attentionIDs(t *testing.T, body []byte) []string {
	t.Helper()
	items, _ := decodeJSONMap(t, body)["items"].([]any)
	ids := make([]string, 0, len(items))
	for _, raw := range items {
		if it, ok := raw.(map[string]any); ok {
			ids = append(ids, fmt.Sprint(it["ticket_id"]))
		}
	}
	return ids
}

// anonymousHealthTokens are the two anonymous forms: no Authorization header and an invalid bearer,
// which apiReadContext also treats as anonymous.
var anonymousHealthTokens = []struct{ name, tok string }{
	{"no-auth", ""},
	{"invalid-bearer", "fb_prov_not_a_real_token"},
}

// TestAnonymousHealthProjectsOnAudienceHub: on a hub with audience sharing, an anonymous /v1/health gets a
// projected epoch distinct from the global epoch, and head_seq counts only anonymous-readable events, so
// hidden events never reach it and new hidden events leave it unchanged.
func TestAnonymousHealthProjectsOnAudienceHub(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	client := ts.Client()
	for _, tc := range anonymousHealthTokens {
		code, body := doReq(t, client, http.MethodGet, ts.URL+"/v1/health", tc.tok, "", "", nil)
		if code != http.StatusOK {
			t.Fatalf("%s: GET /v1/health status=%d: %s", tc.name, code, body)
		}
		m := decodeJSONMap(t, body)
		epoch, _ := m["epoch"].(string)
		if m["status"] != "ok" || m["store_mode"] != "local" {
			t.Fatalf("%s: status/store_mode = %v/%v, want ok/local: %s", tc.name, m["status"], m["store_mode"], body)
		}
		if !strings.HasPrefix(epoch, h.Epoch()+"-p") || epoch == h.Epoch() {
			t.Fatalf("%s: epoch=%q, want projected form of base %q", tc.name, epoch, h.Epoch())
		}
		if m["head_seq"] != float64(0) {
			t.Fatalf("%s: head_seq=%v, want 0 (no anonymous-readable events): %s", tc.name, m["head_seq"], body)
		}
		if global := globalHeadSeq(t, h); m["head_seq"].(float64) >= global {
			t.Fatalf("%s: head_seq=%v not strictly below global head %v", tc.name, m["head_seq"], global)
		}
	}

	// New hidden events (alpha has no audience sharing and anonymous cannot read it) raise the global head
	// but leave the anonymous projected epoch and head unchanged.
	_, before := doReq(t, client, http.MethodGet, ts.URL+"/v1/health", "", "", "", nil)
	beforeM := decodeJSONMap(t, before)
	globalBefore := globalHeadSeq(t, h)
	for _, title := range []string{"hidden alpha one", "hidden alpha two"} {
		if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: title, Actor: "project:beta/agent"}); err != nil {
			t.Fatalf("CreateTicket %q: %v", title, err)
		}
	}
	if globalAfter := globalHeadSeq(t, h); globalAfter <= globalBefore {
		t.Fatalf("global head did not advance: %v -> %v", globalBefore, globalAfter)
	}
	_, after := doReq(t, client, http.MethodGet, ts.URL+"/v1/health", "", "", "", nil)
	afterM := decodeJSONMap(t, after)
	if afterM["epoch"] != beforeM["epoch"] || afterM["head_seq"] != beforeM["head_seq"] {
		t.Fatalf("hidden events changed anonymous health: before %s after %s", before, after)
	}
}

// TestAnonymousHealthFailsClosedOnLoadErr: with the catalog unreadable, an anonymous /v1/health reports
// head_seq 0 and the fail-closed epoch.
func TestAnonymousHealthFailsClosedOnLoadErr(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	breakProjectCatalog(t, h)
	for _, tc := range anonymousHealthTokens {
		code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", tc.tok, "", "", nil)
		if code != http.StatusOK {
			t.Fatalf("%s: GET /v1/health status=%d: %s", tc.name, code, body)
		}
		m := decodeJSONMap(t, body)
		if m["status"] != "ok" || m["store_mode"] != "local" || m["head_seq"] != float64(0) || m["epoch"] != failClosedEpoch {
			t.Fatalf("%s: got %s, want ok/local, head_seq 0, fail-closed epoch %q", tc.name, body, failClosedEpoch)
		}
	}
}

// TestHealthLegacyOwnerExactGlobalValues: a hub-level owner on a hub with non-zero global events gets the
// exact global epoch and head_seq on /v1/health.
func TestHealthLegacyOwnerExactGlobalValues(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/health (owner) status=%d: %s", code, body)
	}
	m := decodeJSONMap(t, body)
	if m["status"] != "ok" || m["store_mode"] != "local" || m["epoch"] != h.Epoch() || m["head_seq"] != globalHeadSeq(t, h) {
		t.Fatalf("owner health=%s, want ok/local, epoch %q, head_seq %v", body, h.Epoch(), globalHeadSeq(t, h))
	}
	if globalHeadSeq(t, h) == 0 {
		t.Fatalf("fixture has no global events")
	}
}

// TestAttentionLegacyOwnerExactGlobalValues: a hub-level owner gets the global epoch, the exact global
// latest_seq on a readable pending item, and global after_seq cursor filtering and reset.
func TestAttentionLegacyOwnerExactGlobalValues(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	id := fileIncomingTicket(t, h, "beta", "incoming for owner")
	seq := lastGlobalSeqOf(t, h, id)
	client := ts.Client()
	base := ts.URL + "/v1/attention?for=beta"

	code, body := doReq(t, client, http.MethodGet, base, provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention (owner) status=%d: %s", code, body)
	}
	if m := decodeJSONMap(t, body); m["epoch"] != h.Epoch() {
		t.Fatalf("owner attention epoch=%v, want global %q", m["epoch"], h.Epoch())
	}
	if got := attentionItemFor(t, body, id)["latest_seq"]; got != float64(seq) {
		t.Fatalf("owner latest_seq=%v, want global %d", got, seq)
	}

	// Cursor at seq-1 keeps the item; cursor at seq excludes it.
	cases := []struct {
		after string
		want  bool
	}{
		{fmt.Sprintf("%s:%d", h.Epoch(), seq-1), true},
		{fmt.Sprintf("%s:%d", h.Epoch(), seq), false},
	}
	for _, c := range cases {
		code, body = doReq(t, client, http.MethodGet, base+"&after_seq="+c.after, provAdminTok, "human:admin", "", nil)
		if code != http.StatusOK {
			t.Fatalf("after_seq=%s status=%d: %s", c.after, code, body)
		}
		if got := slices.Contains(attentionIDs(t, body), id); got != c.want {
			t.Fatalf("after_seq=%s contains %s=%v, want %v: %s", c.after, id, got, c.want, body)
		}
	}

	// A bare cursor beyond the global head resets to every pending item.
	code, body = doReq(t, client, http.MethodGet, fmt.Sprintf("%s&after_seq=%.0f", base, globalHeadSeq(t, h)+100), provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK || !slices.Contains(attentionIDs(t, body), id) {
		t.Fatalf("bare cursor beyond head did not reset: status=%d %s", code, body)
	}
	// A cursor from a previous epoch resets too.
	code, body = doReq(t, client, http.MethodGet, base+"&after_seq=stale-epoch:999", provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK || !slices.Contains(attentionIDs(t, body), id) {
		t.Fatalf("stale epoch cursor did not reset: status=%d %s", code, body)
	}
}

// TestHealthNonAudienceCallerGlobalValues: an authenticated principal with no audience view, on a hub with
// audience sharing elsewhere, gets the exact global epoch and head_seq on /v1/health.
func TestHealthNonAudienceCallerGlobalValues(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", provScopedTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/health (scoped) status=%d: %s", code, body)
	}
	m := decodeJSONMap(t, body)
	if m["status"] != "ok" || m["store_mode"] != "local" || m["epoch"] != h.Epoch() || m["head_seq"] != globalHeadSeq(t, h) {
		t.Fatalf("non-audience health=%s, want ok/local, epoch %q, head_seq %v", body, h.Epoch(), globalHeadSeq(t, h))
	}
}

// TestNonAudienceAttentionUsesGlobalSeq: an authenticated non-audience principal gets the global epoch, the
// exact global latest_seq on a readable pending item, and global after_seq cursor filtering and reset.
func TestNonAudienceAttentionUsesGlobalSeq(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	id := fileIncomingTicket(t, h, "alpha", "incoming for scoped")
	seq := lastGlobalSeqOf(t, h, id)
	client := ts.Client()
	base := ts.URL + "/v1/attention?for=alpha"

	code, body := doReq(t, client, http.MethodGet, base, provScopedTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention (scoped) status=%d: %s", code, body)
	}
	if m := decodeJSONMap(t, body); m["epoch"] != h.Epoch() {
		t.Fatalf("scoped attention epoch=%v, want global %q", m["epoch"], h.Epoch())
	}
	if got := attentionItemFor(t, body, id)["latest_seq"]; got != float64(seq) {
		t.Fatalf("scoped latest_seq=%v, want global %d", got, seq)
	}
	for _, c := range []struct {
		after string
		want  bool
	}{
		{fmt.Sprintf("%s:%d", h.Epoch(), seq-1), true},
		{fmt.Sprintf("%s:%d", h.Epoch(), seq), false},
	} {
		code, body = doReq(t, client, http.MethodGet, base+"&after_seq="+c.after, provScopedTok, "", "", nil)
		if code != http.StatusOK {
			t.Fatalf("after_seq=%s status=%d: %s", c.after, code, body)
		}
		if got := slices.Contains(attentionIDs(t, body), id); got != c.want {
			t.Fatalf("after_seq=%s contains %s=%v, want %v: %s", c.after, id, got, c.want, body)
		}
	}
	code, body = doReq(t, client, http.MethodGet, fmt.Sprintf("%s&after_seq=%.0f", base, globalHeadSeq(t, h)+100), provScopedTok, "", "", nil)
	if code != http.StatusOK || !slices.Contains(attentionIDs(t, body), id) {
		t.Fatalf("bare cursor beyond head did not reset: status=%d %s", code, body)
	}
}

// TestAnonymousHealthLegacyNoAudienceExactValues: on a hub with no audience sharing and non-zero events, an
// unauthenticated /v1/health returns the exact global epoch and head_seq.
func TestAnonymousHealthLegacyNoAudienceExactValues(t *testing.T) {
	t.Parallel()
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{}, projectedNoAudienceSharing)
	seedBetaTickets(t, h)
	if globalHeadSeq(t, h) == 0 {
		t.Fatalf("fixture has no global events")
	}
	code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", "", "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/health (anonymous) status=%d: %s", code, body)
	}
	m := decodeJSONMap(t, body)
	if m["status"] != "ok" || m["store_mode"] != "local" || m["epoch"] != h.Epoch() || m["head_seq"] != globalHeadSeq(t, h) {
		t.Fatalf("anonymous legacy health=%s, want ok/local, epoch %q, head_seq %v", body, h.Epoch(), globalHeadSeq(t, h))
	}
}

package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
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

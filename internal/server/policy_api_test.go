package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func newPolicyTestServer(t *testing.T, trustProxy bool) (*httptest.Server, *Server, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	cfg := &config.Config{
		AllowProjects: []string{"alpha", "beta"},
		Tokens: []config.TokenEntry{
			{Name: "alpha-agent", Value: "tok-alpha", Project: "alpha"},
			{Name: "multi-agent", Value: "tok-multi", Projects: []string{"alpha", "beta"}},
			{Name: "hub-admin", Value: "tok-hub"},
		},
		Policy: model.PolicyConfig{
			TrustedAuthors: []string{"trusted-alice"},
			Rules: []model.PolicyRule{
				{ID: "secret-other-jail", Principals: []string{"jail:other"}, Actions: []string{"*"}, Effect: "forbid", Reason: "quarantined"},
				{ID: "alpha-allow", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketFile}, Projects: []string{"alpha"}, Effect: "allow"},
			},
		},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "alpha", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject(alpha): %v", err)
	}
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "beta", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject(beta): %v", err)
	}
	if _, err := h.Store().UpdateProject("beta", func(p *model.Project) error {
		p.Policy = &model.PolicyConfig{
			AutoBuildKinds: []string{"bug", "task"},
			CloseOnPublish: "never",
		}
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject(beta): %v", err)
	}

	srv, err := New(h, Options{TrustActorHeader: trustProxy})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, srv, h
}

func TestPolicyExplainAndAuthoritativePrincipals(t *testing.T) {
	ts, srv, h := newPolicyTestServer(t, true)

	// Unauthenticated request is rejected.
	resp, err := ts.Client().Get(ts.URL + "/v1/policy/explain?action=ticket:file")
	if err != nil {
		t.Fatalf("GET explain: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", resp.StatusCode)
	}

	// Missing action -> 400.
	reqMissing, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/policy/explain", nil)
	reqMissing.Header.Set("Authorization", "Bearer tok-alpha")
	respMissing, err := ts.Client().Do(reqMissing)
	if err != nil {
		t.Fatalf("GET explain missing action: %v", err)
	}
	_ = respMissing.Body.Close()
	if respMissing.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing action status = %d, want 400", respMissing.StatusCode)
	}

	// Self-asserted X-Actor: human:cookie on a scoped token is rejected at token-scope layer,
	// and on an unscoped token MUST NOT make Principal human!
	reqForgedScoped, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/policy/explain?action=policy:approve&project=alpha", nil)
	reqForgedScoped.Header.Set("Authorization", "Bearer tok-alpha")
	reqForgedScoped.Header.Set("X-Actor", "human:cookie")
	respForgedScoped, err := ts.Client().Do(reqForgedScoped)
	if err != nil {
		t.Fatalf("GET explain forged scoped: %v", err)
	}
	_ = respForgedScoped.Body.Close()
	if respForgedScoped.StatusCode != http.StatusForbidden {
		t.Fatalf("forged scoped status = %d, want 403", respForgedScoped.StatusCode)
	}

	reqForged, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/policy/explain?action=policy:approve&project=alpha", nil)
	reqForged.Header.Set("Authorization", "Bearer tok-hub")
	reqForged.Header.Set("X-Actor", "human:cookie")
	respForged, err := ts.Client().Do(reqForged)
	if err != nil {
		t.Fatalf("GET explain forged: %v", err)
	}
	defer func() { _ = respForged.Body.Close() }()
	if respForged.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", respForged.StatusCode)
	}
	var forgedOut policyExplainResponse
	if err := json.NewDecoder(respForged.Body).Decode(&forgedOut); err != nil {
		t.Fatalf("decode explain: %v", err)
	}
	if forgedOut.Principal.IsHuman || forgedOut.Principal.ID != "hub:hub-admin" {
		t.Fatalf("forged X-Actor influenced principal: %+v", forgedOut.Principal)
	}
	if forgedOut.Decision.Effect != policy.EffectRequireHuman || forgedOut.Decision.Allowed {
		t.Fatalf("non-human must not satisfy policy:approve: %+v", forgedOut.Decision)
	}

	// Trusted proxy X-Scope-Project narrows multi-project token principal.
	reqProxy, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/policy/explain?action=gate:close_external&project=beta", nil)
	reqProxy.Header.Set("Authorization", "Bearer tok-multi")
	reqProxy.Header.Set("X-Scope-Project", "beta")
	respProxy, err := ts.Client().Do(reqProxy)
	if err != nil {
		t.Fatalf("GET explain proxy: %v", err)
	}
	defer func() { _ = respProxy.Body.Close() }()
	var proxyOut policyExplainResponse
	if err := json.NewDecoder(respProxy.Body).Decode(&proxyOut); err != nil {
		t.Fatalf("decode proxy explain: %v", err)
	}
	if proxyOut.Principal.ID != "project:beta" || proxyOut.Principal.ScopeProject != "beta" || proxyOut.Principal.IsHuman {
		t.Fatalf("unexpected proxy principal: %+v", proxyOut.Principal)
	}
	if proxyOut.Decision.Effect != policy.EffectDeny || proxyOut.Decision.Allowed {
		t.Fatalf("beta close_on_publish=never should deny: %+v", proxyOut.Decision)
	}

	// Host human cookie session yields IsHuman=true and satisfies policy:approve.
	humanClient := mintHumanSessionClient(t, ts, srv)
	respHuman, err := humanClient.Get(ts.URL + "/v1/policy/explain?action=policy:approve&project=alpha")
	if err != nil {
		t.Fatalf("GET explain human: %v", err)
	}
	defer func() { _ = respHuman.Body.Close() }()
	if respHuman.StatusCode != http.StatusOK {
		t.Fatalf("human explain status = %d, want 200", respHuman.StatusCode)
	}
	var humanOut policyExplainResponse
	if err := json.NewDecoder(respHuman.Body).Decode(&humanOut); err != nil {
		t.Fatalf("decode human explain: %v", err)
	}
	if !humanOut.Principal.IsHuman || humanOut.Principal.ID != "human:cookie" || !humanOut.Decision.Allowed {
		t.Fatalf("human session should satisfy policy:approve, got %+v", humanOut)
	}

	// Ticket context lookup and scope enforcement.
	created, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "beta",
		Title:   "External task fix",
		Kind:    "task",
		Actor:   "poller:github",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	// Alpha-scoped token cannot inspect beta ticket (404 under strict scope isolation).
	reqOutScope, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/policy/explain?action=gate:build&ticket="+created.ID, nil)
	reqOutScope.Header.Set("Authorization", "Bearer tok-alpha")
	respOutScope, err := ts.Client().Do(reqOutScope)
	if err != nil {
		t.Fatalf("GET explain out of scope: %v", err)
	}
	_ = respOutScope.Body.Close()
	if respOutScope.StatusCode != http.StatusNotFound {
		t.Fatalf("out-of-scope ticket status = %d, want 404", respOutScope.StatusCode)
	}

	// Hub token can inspect BETA-1 and gets beta's auto_build_kinds (docs -> allow).
	reqHubTkt, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/policy/explain?action=gate:build&provenance=github:issue&trust=untrusted&ticket="+created.ID, nil)
	reqHubTkt.Header.Set("Authorization", "Bearer tok-hub")
	respHubTkt, err := ts.Client().Do(reqHubTkt)
	if err != nil {
		t.Fatalf("GET explain hub ticket: %v", err)
	}
	defer func() { _ = respHubTkt.Body.Close() }()
	var hubOut policyExplainResponse
	if err := json.NewDecoder(respHubTkt.Body).Decode(&hubOut); err != nil {
		t.Fatalf("decode hub ticket explain: %v", err)
	}
	if hubOut.Resource.TicketID != created.ID || hubOut.Resource.Kind != "task" || !hubOut.Decision.Allowed {
		t.Fatalf("expected beta task auto_build_kinds allow, got %+v", hubOut)
	}
}

func TestPolicyRulesEndpointVisibility(t *testing.T) {
	ts, srv, _ := newPolicyTestServer(t, false)

	// Alpha-scoped token does not see secret-other-jail and cannot filter to beta.
	reqAlpha, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/policy/rules", nil)
	reqAlpha.Header.Set("Authorization", "Bearer tok-alpha")
	respAlpha, err := ts.Client().Do(reqAlpha)
	if err != nil {
		t.Fatalf("GET rules alpha: %v", err)
	}
	defer func() { _ = respAlpha.Body.Close() }()
	if respAlpha.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", respAlpha.StatusCode)
	}
	var alphaOut policyRulesResponse
	if err := json.NewDecoder(respAlpha.Body).Decode(&alphaOut); err != nil {
		t.Fatalf("decode alpha rules: %v", err)
	}
	for _, r := range alphaOut.Rules {
		if r.ID == "secret-other-jail" {
			t.Fatalf("alpha token saw rule targeting jail:other")
		}
	}

	reqBetaFilter, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/policy/rules?project=beta", nil)
	reqBetaFilter.Header.Set("Authorization", "Bearer tok-alpha")
	respBetaFilter, err := ts.Client().Do(reqBetaFilter)
	if err != nil {
		t.Fatalf("GET rules beta filter: %v", err)
	}
	_ = respBetaFilter.Body.Close()
	if respBetaFilter.StatusCode != http.StatusForbidden {
		t.Fatalf("out-of-scope project filter status = %d, want 403", respBetaFilter.StatusCode)
	}

	// Human session sees all rules.
	humanClient := mintHumanSessionClient(t, ts, srv)
	respHuman, err := humanClient.Get(ts.URL + "/v1/policy/rules")
	if err != nil {
		t.Fatalf("GET rules human: %v", err)
	}
	defer func() { _ = respHuman.Body.Close() }()
	var humanOut policyRulesResponse
	if err := json.NewDecoder(respHuman.Body).Decode(&humanOut); err != nil {
		t.Fatalf("decode human rules: %v", err)
	}
	found := false
	for _, r := range humanOut.Rules {
		if r.ID == "secret-other-jail" {
			found = true
		}
	}
	if !found {
		t.Fatalf("human session should see secret-other-jail")
	}
}

package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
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

// setPolicyProject adopts slug (allow-listing it first) and applies mutate to its stored project.
func setPolicyProject(t *testing.T, h *hub.Hub, slug string, mutate func(p *model.Project)) {
	t.Helper()
	cfg := h.Config()
	if len(cfg.AllowProjects) > 0 {
		cfg.AllowProjects = append(cfg.AllowProjects, slug)
	}
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug}); err != nil {
		t.Fatalf("AdoptProject(%s): %v", slug, err)
	}
	if _, err := h.Store().UpdateProject(slug, func(p *model.Project) error {
		mutate(p)
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject(%s): %v", slug, err)
	}
}

// addPolicyToken registers a bearer token bound to projects on srv (same package test seam).
func addPolicyToken(srv *Server, name, value string, projects ...string) {
	srv.tokens = append(srv.tokens, config.ResolvedToken{Name: name, Value: value, Projects: projects})
}

func bearerReq(token string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return req
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestWebReadContextAuthModes(t *testing.T) {
	ts, srv, _ := newPolicyTestServer(t, true)
	humanClient := mintHumanSessionClient(t, ts, srv)
	base, _ := url.Parse(ts.URL)
	humanCookies := humanClient.Jar.Cookies(base)

	// 1. Invalid explicit Authorization -> anonymous, no fallback to a valid human cookie.
	req := bearerReq("nope")
	for _, c := range humanCookies {
		req.AddCookie(c)
	}
	if p, bound := srv.webReadContext(req); p.Kind != policy.PrincipalAnonymous || p.IsHuman || bound != nil {
		t.Fatalf("invalid Authorization must be anonymous without fallback, got %+v bound=%v", p, bound)
	}

	// 2. Explicit valid bearer narrows to its bound projects.
	if p, bound := srv.webReadContext(bearerReq("tok-multi")); p.IsHuman || !sameStrings(bound, []string{"alpha", "beta"}) {
		t.Fatalf("bearer tok-multi: principal=%+v bound=%v", p, bound)
	}

	// 3. Valid login cookie carrying a scoped token keeps token limits, never HumanPrincipal.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: srv.webAuthCookieName(), Value: "tok-alpha"})
	if p, bound := srv.webReadContext(req); p.IsHuman || p.ScopeProject != "" || !sameStrings(bound, []string{"alpha"}) {
		t.Fatalf("login cookie tok-alpha must stay token-scoped, got principal=%+v bound=%v", p, bound)
	}
	req.Header.Set("X-Scope-Project", "beta")
	if p, bound := srv.webReadContext(req); p.Kind != policy.PrincipalAnonymous || bound == nil || len(bound) != 0 {
		t.Fatalf("X-Scope outside token must deny all (empty non-nil bound), got principal=%+v bound=%v", p, bound)
	}
	req.Header.Set("X-Scope-Project", "alpha")
	if p, bound := srv.webReadContext(req); p.IsHuman || p.ScopeProject != "alpha" || !sameStrings(bound, []string{"alpha"}) {
		t.Fatalf("X-Scope inside token must narrow to alpha, got principal=%+v bound=%v", p, bound)
	}

	// 4. Stale login cookie does not displace a valid human session.
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: srv.webAuthCookieName(), Value: "stale-token"})
	for _, c := range humanCookies {
		req.AddCookie(c)
	}
	if p, bound := srv.webReadContext(req); !p.IsHuman || p.ID != "human:cookie" || bound != nil {
		t.Fatalf("stale cookie must fall through to human session, got %+v bound=%v", p, bound)
	}

	// 5. Allowlisted Tailscale login (web auth enabled); non-allowlisted and no-credential requests are anonymous.
	cfg := srv.hub.Config()
	cfg.WebAuth.Enabled = true
	cfg.WebAuth.TrustTailscaleHeader = true
	cfg.WebAuth.TailscaleAllowedUsers = []string{"alice@example.com"}
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Tailscale-User-Login", "Alice@example.com")
	if p, bound := srv.webReadContext(req); p.IsHuman || p.ID != "tailscale:Alice@example.com" || bound != nil {
		t.Fatalf("allowlisted tailscale login: principal=%+v bound=%v", p, bound)
	}
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Tailscale-User-Login", "mallory@example.com")
	if p, _ := srv.webReadContext(req); p.Kind != policy.PrincipalAnonymous {
		t.Fatalf("non-allowlisted tailscale login must be anonymous, got %+v", p)
	}
	if p, _ := srv.webReadContext(httptest.NewRequest(http.MethodGet, "/", nil)); p.Kind != policy.PrincipalAnonymous {
		t.Fatalf("web auth enabled without credentials must be anonymous, got %+v", p)
	}

	// 6. Web auth disabled: trusted X-Scope-Project stays strictly scoped; otherwise local host viewer.
	cfg.WebAuth.Enabled = false
	cfg.WebAuth.TrustTailscaleHeader = false
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Scope-Project", "alpha")
	if p, bound := srv.webReadContext(req); p.ScopeProject != "alpha" || p.IsHuman || !sameStrings(bound, []string{"alpha"}) {
		t.Fatalf("trusted scope with webAuth disabled: principal=%+v bound=%v", p, bound)
	}
	if p, bound := srv.webReadContext(httptest.NewRequest(http.MethodGet, "/", nil)); p.ID != "web:local" || bound != nil {
		t.Fatalf("local host viewer: principal=%+v bound=%v", p, bound)
	}
}

func TestReadGateProjectDiscoverDenyOverAllow(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T, h *hub.Hub, srv *Server)
		want  bool
	}{
		{"owning project discoverable", func(*testing.T, *hub.Hub, *Server) {}, true},
		{"same-compartment public allowed", func(t *testing.T, h *hub.Hub, _ *Server) {
			setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
		}, true},
		{"same-compartment peers allowed", func(t *testing.T, h *hub.Hub, _ *Server) {
			setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "peers" })
		}, true},
		{"omitted visibility fails closed", func(t *testing.T, h *hub.Hub, _ *Server) {
			setPolicyProject(t, h, "gamma", func(*model.Project) {})
		}, false},
		{"private denied even with allow rule", func(t *testing.T, h *hub.Hub, _ *Server) {
			setPolicyProject(t, h, "gamma", func(*model.Project) {})
			h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
				ID: "gamma-allow", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionProjectDiscover}, Projects: []string{"gamma"}, Effect: "allow",
			})
		}, false},
		{"forbid overrides allow", func(t *testing.T, h *hub.Hub, _ *Server) {
			setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
			h.Config().Policy.Rules = append(h.Config().Policy.Rules,
				model.PolicyRule{ID: "gamma-allow", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionProjectDiscover}, Projects: []string{"gamma"}, Effect: "allow"},
				model.PolicyRule{ID: "gamma-forbid", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionProjectDiscover}, Projects: []string{"gamma"}, Effect: "forbid"},
			)
		}, false},
		{"token-unbound project hidden", func(t *testing.T, h *hub.Hub, _ *Server) {
			setPolicyProject(t, h, "delta", func(p *model.Project) { p.Visibility = "public" })
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, srv, h := newPolicyTestServer(t, false)
			addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
			tc.setup(t, h, srv)
			gate := srv.newWebReadGateForRequest(bearerReq("tok-ag"))
			if strings.Contains(tc.name, "fails closed") || strings.Contains(tc.name, "private denied") {
				// Foreign project principal (owns alpha only) with no explicit bound list.
				foreign := policy.Principal{ID: "project:alpha", Kind: policy.PrincipalProject, Projects: []string{"alpha"}}
				gate = srv.buildReadGate(foreign, nil)
			}
			slug := "gamma"
			if tc.name == "owning project discoverable" {
				slug = "alpha"
			}
			if tc.name == "token-unbound project hidden" {
				slug = "delta"
			}
			if got := gate.allowsProjectDiscover(slug); got != tc.want {
				t.Fatalf("allowsProjectDiscover(%s) = %v, want %v", slug, got, tc.want)
			}
		})
	}
}

func TestReadGateTicketRulesCandidatesAndPrefix(t *testing.T) {
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "gamma-no-bugs", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Kinds: []string{"bug"}, Effect: "forbid",
	})
	task, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "gamma task", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket task: %v", err)
	}
	bug, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "gamma bug", Kind: "bug", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket bug: %v", err)
	}
	gate := srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	if !gate.allowsTicket(task) {
		t.Fatalf("gamma task should be readable")
	}
	if gate.allowsTicket(bug) {
		t.Fatalf("gamma bug must be hidden by forbid rule")
	}
	allowed, cond, ok := gate.candidateProjects(nil)
	if !ok || !cond || !sameStrings(allowed, []string{"alpha", "gamma"}) {
		t.Fatalf("candidateProjects = %v cond=%v ok=%v, want [alpha gamma] with conditional rules", allowed, cond, ok)
	}
	if !gate.prefixReadable("alpha") || gate.prefixReadable("ZZZ") || !gate.prefixReadable("gamma") {
		t.Fatalf("prefixReadable alpha=%v zzz=%v gamma=%v", gate.prefixReadable("alpha"), gate.prefixReadable("ZZZ"), gate.prefixReadable("gamma"))
	}
	// Token narrowed to alpha cannot see gamma even though gamma is public.
	narrow := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))
	if narrow.allowsProjectDiscover("gamma") || narrow.allowsTicket(task) {
		t.Fatalf("token bound to alpha must not read gamma")
	}
}

func TestReadGateHasConditionalRules(t *testing.T) {
	_, srv, h := newPolicyTestServer(t, false)
	gate := srv.buildReadGate(policy.HumanPrincipal(), nil)
	for _, tc := range []struct {
		name string
		p    model.Project
		want bool
	}{
		{"plain", model.Project{Slug: "plain"}, false},
		{"docs rules", model.Project{Slug: "docs", Docs: &model.ProjectDocsConfig{Rules: []model.DocVisibilityRule{{Pattern: "*.md", Visibility: "public"}}}}, true},
		{"roadmap configured", model.Project{Slug: "rm", Visibility: "public", Docs: &model.ProjectDocsConfig{Roadmap: "ROADMAP.md"}}, true},
		{"roadmap visibility divergence", model.Project{Slug: "div", Visibility: "public", Docs: &model.ProjectDocsConfig{DefaultVisibility: "private"}}, true},
		{"project attribute rule", model.Project{Slug: "attr", Policy: &model.PolicyConfig{Rules: []model.PolicyRule{{Provenances: []string{"github:issue"}, Effect: "allow"}}}}, true},
	} {
		if got := gate.hasConditionalRules(tc.p); got != tc.want {
			t.Fatalf("%s: hasConditionalRules = %v, want %v", tc.name, got, tc.want)
		}
	}
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{Kinds: []string{"bug"}, Effect: "forbid"})
	if !srv.buildReadGate(policy.HumanPrincipal(), nil).hasConditionalRules(model.Project{Slug: "plain"}) {
		t.Fatalf("hub-level kind rule must make every project conditional")
	}
}

func TestPolicyExplainOverridesUniform404AndAgreement(t *testing.T) {
	ts, srv, h := newPolicyTestServer(t, false)
	beta, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "beta hidden", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}
	alphaT, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "alpha own", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket alpha: %v", err)
	}

	explain := func(token, rawQuery string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/policy/explain?"+rawQuery, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("GET explain %s: %v", rawQuery, err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	// Overrides populate the resource (canonical and legacy aliases).
	code, body := explain("tok-hub", "action=ticket:read&visibility=public&boundary=oss&audience_tags=team-x")
	var out policyExplainResponse
	if err := json.Unmarshal([]byte(body), &out); err != nil || code != http.StatusOK {
		t.Fatalf("override explain status=%d body=%s err=%v", code, body, err)
	}
	if out.Resource.Visibility != "public" || out.Resource.TargetBoundary != "oss" || !sameStrings(out.Resource.AudienceTags, []string{"team-x"}) {
		t.Fatalf("overrides not applied: %+v", out.Resource)
	}
	_, body = explain("tok-hub", "action=ticket:read&target_boundary=oss&audience=team-y")
	if err := json.Unmarshal([]byte(body), &out); err != nil || out.Resource.TargetBoundary != "oss" || !sameStrings(out.Resource.AudienceTags, []string{"team-y"}) {
		t.Fatalf("legacy aliases not applied: %+v err=%v", out.Resource, err)
	}

	// Hidden ticket by lowercase alias: uniform 404 echoing only the requested ID.
	requested := strings.ToLower(beta.ID)
	code, body = explain("tok-alpha", "action=ticket:read&ticket="+requested)
	if code != http.StatusNotFound {
		t.Fatalf("hidden ticket status = %d, want 404", code)
	}
	if strings.Contains(body, beta.ID) || strings.Contains(body, "project") || strings.Contains(body, "hidden") || strings.Contains(body, "beta hidden") {
		t.Fatalf("404 leaked canonical ID or project: %s", body)
	}
	// Nonexistent ticket gets the same shape.
	code2, body2 := explain("tok-alpha", "action=ticket:read&ticket=ZZZ-999")
	if code2 != http.StatusNotFound || !strings.Contains(body2, "ZZZ-999") {
		t.Fatalf("nonexistent ticket: status=%d body=%s", code2, body2)
	}

	// Agreement with readGate on allowed and hidden tickets.
	gate := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))
	for _, tc := range []struct {
		id      string
		allowed bool
	}{{alphaT.ID, true}, {beta.ID, false}} {
		tk, _, err := h.GetTicket(tc.id, "")
		if err != nil {
			t.Fatalf("GetTicket %s: %v", tc.id, err)
		}
		if gate.allowsTicket(tk) != tc.allowed {
			t.Fatalf("allowsTicket(%s) != %v", tc.id, tc.allowed)
		}
		code, _ := explain("tok-alpha", "action=ticket:read&ticket="+tc.id)
		if (code == http.StatusOK) != tc.allowed {
			t.Fatalf("explain(%s) status=%d, want allowed=%v", tc.id, code, tc.allowed)
		}
	}
}

package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func newPolicyTestServer(t *testing.T, trustProxy bool) (*httptest.Server, *Server, *hub.Hub) {
	t.Helper()
	ts, srv, h, _ := newPolicyTestServerIndexed(t, trustProxy)
	return ts, srv, h
}

// newPolicyTestServerIndexed is newPolicyTestServer that also returns the index, so tests can seed
// persisted events that predate the current publishers.
func newPolicyTestServerIndexed(t *testing.T, trustProxy bool) (*httptest.Server, *Server, *hub.Hub, *index.Index) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db") + "?_synchronous=OFF")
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
	return ts, srv, h, idx
}

func TestPolicyExplainAndAuthoritativePrincipals(t *testing.T) {
	t.Parallel()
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

	// Hub token can inspect BETA-1, an internal task. The ticket-backed Explain evaluates only the
	// canonical attributes, so the query's untrusted github provenance is ignored and the internal
	// ticket is allowed by its canonical default.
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
	if hubOut.Resource.TicketID != created.ID || hubOut.Resource.Kind != "task" || hubOut.Resource.Provenance != "" ||
		hubOut.Resource.Trust == "untrusted" || !hubOut.Decision.Allowed ||
		hubOut.Decision.MatchedRules[0].ID != "default:gate3-internal" {
		t.Fatalf("expected canonical internal evaluation (default:gate3-internal) ignoring query overrides, got %+v", hubOut)
	}

	// Hypothetical request without a ticket still applies the query: the untrusted github task is
	// denied by the repair default rather than admitted by kind alone.
	hypoExt := explainDecision(t, ts, "action=gate:build&project=beta&kind=task&provenance=github:issue&trust=untrusted")
	if hypoExt.Resource.TicketID != "" || hypoExt.Resource.Provenance != "github:issue" || hypoExt.Decision.Allowed ||
		hypoExt.Decision.MatchedRules[0].ID != "default:gate3-unverified" {
		t.Fatalf("hypothetical external task should be denied by default:gate3-unverified, got %+v", hypoExt)
	}
}

// TestPolicyExplainTicketIgnoresResourceQueryOverrides proves that a ticket-backed Explain judges
// only the ticket's canonical attributes: every conflicting resource query parameter leaves the
// Resource and Decision identical to the query-free ticket explain, which is what intake uses.
func TestPolicyExplainTicketIgnoresResourceQueryOverrides(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	cfg := h.Config()
	// A kind-scoped gate:admit deny rule, so kind overrides would change the outcome if honored.
	cfg.Policy.Rules = append(cfg.Policy.Rules, model.PolicyRule{
		ID: "no-bug-admit", Actions: []string{policy.ActionGateAdmit}, Kinds: []string{"bug"}, Effect: "deny", Reason: "bugs need review",
	})
	// Under consider: hold, only a trusted author could release the contribution via a trusted-author allow.
	cfg.Policy.ExternalDefaults = &model.ExternalActionDefaults{Consider: model.ConsiderHold}

	ticket, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project:    "beta",
		Actor:      "poller",
		Ref:        model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#77"},
		Kind:       "bug",
		Title:      "crash on load",
		Context:    map[string]string{"author": "someone"},
		Provenance: "github:issue",
		Trust:      model.TrustUntrusted,
		CreatedAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	id := ticket.ID

	conflicts := []string{
		"project=alpha",
		"kind=task",
		"kind=bug&project=beta",
		"trust=trusted",
		"provenance=internal",
		"sensitivity=public",
		"author=trusted-alice",
		"github_author=trusted-alice",
		"visibility=public",
		"boundary=public",
		"target_boundary=public",
		"audience=ops,team",
		"audience_tags=ops",
		"defect_verified=true",
	}
	for _, action := range []string{policy.ActionGateBuild, policy.ActionGateAdmit} {
		base := explainDecision(t, ts, "action="+action+"&ticket="+id)
		for _, q := range conflicts {
			got := explainDecision(t, ts, "action="+action+"&ticket="+id+"&"+q)
			if !reflect.DeepEqual(got.Resource, base.Resource) || got.Decision.Allowed != base.Decision.Allowed ||
				got.Decision.Effect != base.Decision.Effect || got.Decision.MatchedRules[0].ID != base.Decision.MatchedRules[0].ID {
				t.Fatalf("%s with %q diverged from canonical explain:\nbase=%+v\ngot=%+v", action, q, base, got)
			}
		}
	}

	// Canonical values drive the decisions: the bug is denied by the kind rule for admit and held
	// by consider: hold for build, and the trusted-author query cannot forge an allow.
	admit := explainDecision(t, ts, "action=gate:admit&ticket="+id+"&author=trusted-alice")
	if admit.Resource.GitHubAuthor != "someone" || admit.Decision.Allowed || admit.Decision.MatchedRules[0].ID != "no-bug-admit" {
		t.Fatalf("admit must use canonical kind and author, got %+v", admit)
	}
	build := explainDecision(t, ts, "action=gate:build&ticket="+id+"&github_author=trusted-alice&kind=task")
	if build.Resource.Kind != "bug" || build.Decision.Allowed || build.Resource.GitHubAuthor != "someone" {
		t.Fatalf("build must use canonical kind and author and not allow, got %+v", build)
	}

	// Hypothetical query without a ticket still applies the trusted author, showing the override
	// is real for hypothetical requests.
	hypo := explainDecision(t, ts, "action=gate:admit&project=beta&kind=task&author=trusted-alice")
	if !hypo.Decision.Allowed || hypo.Resource.GitHubAuthor != "trusted-alice" {
		t.Fatalf("hypothetical trusted author should allow admit, got %+v", hypo)
	}
}

// explainDecision calls GET /v1/policy/explain as the hub token and decodes the response.
func explainDecision(t *testing.T, ts *httptest.Server, rawQuery string) policyExplainResponse {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/policy/explain?"+rawQuery, nil)
	req.Header.Set("Authorization", "Bearer tok-hub")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET explain %q: %v", rawQuery, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("explain %q status = %d, want 200", rawQuery, resp.StatusCode)
	}
	var out policyExplainResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode explain %q: %v", rawQuery, err)
	}
	return out
}

func TestPolicyExplainDefectVerifiedOnlyFromCanonicalRecord(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	ticket, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project:    "beta",
		Actor:      "poller",
		Ref:        model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#41"},
		Kind:       "bug",
		Title:      "crash on save",
		Context:    map[string]string{"author": "someone"},
		Provenance: "github:issue",
		Trust:      model.TrustUntrusted,
		CreatedAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	id := ticket.ID

	// The query cannot forge a defect attestation on a ticket-backed explain.
	forged := explainDecision(t, ts, "action=gate:build&ticket="+id+"&defect_verified=true")
	if forged.Resource.DefectVerified || forged.Decision.Allowed || forged.Decision.MatchedRules[0].ID != "default:gate3-unverified" {
		t.Fatalf("query defect_verified must not forge a verification, got %+v", forged)
	}

	// Recording the canonical sidecar is the only way to make the bug allowed.
	if err := h.Store().SetDefectVerification(id, model.DefectVerification{
		ExpectedBehavior: "saving keeps the file", Reproduction: "save twice", VerifiedBy: "verifier", VerifiedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SetDefectVerification: %v", err)
	}
	verified := explainDecision(t, ts, "action=gate:build&ticket="+id)
	if !verified.Resource.DefectVerified || !verified.Decision.Allowed || verified.Decision.MatchedRules[0].ID != "verified-defect:bug" {
		t.Fatalf("canonical record should allow a verified bug, got %+v", verified)
	}
	// A query value of false cannot hide the recorded verification either.
	hidden := explainDecision(t, ts, "action=gate:build&ticket="+id+"&defect_verified=false")
	if !hidden.Resource.DefectVerified || !hidden.Decision.Allowed {
		t.Fatalf("query defect_verified=false must not override the canonical record, got %+v", hidden)
	}

	// Hypothetical requests without a ticket still accept defect_verified.
	hypo := explainDecision(t, ts, "action=gate:build&project=beta&kind=bug&provenance=github:issue&trust=untrusted&defect_verified=true")
	if !hypo.Resource.DefectVerified || !hypo.Decision.Allowed {
		t.Fatalf("hypothetical defect_verified=true should allow, got %+v", hypo)
	}
	// Explain agrees with intake: the external author is passed through for the admit decision.
	admit := explainDecision(t, ts, "action=gate:admit&ticket="+id)
	if admit.Resource.GitHubAuthor != "someone" || !admit.Decision.Allowed || admit.Decision.MatchedRules[0].ID != "default:consider" {
		t.Fatalf("ticket-backed admit should match intake (default:consider), got %+v", admit)
	}
}

func TestPolicyRulesEndpointVisibility(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

// sanitizeFixtureTicket builds a fresh ticket with every readGate-sanitized field populated.
// The refs are fixed so input and expected values can be rebuilt independently.
func sanitizeFixtureTicket(own, beta, gm string) model.Ticket {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	return model.Ticket{
		ID:              own,
		Project:         "alpha",
		Aliases:         []string{own, "BETA-77", "LEGACY-3"},
		DependsOn:       []string{own, beta, "ALPHA-999"},
		Targets:         []string{"alpha", "beta", "legacy"},
		ExcludedTargets: []string{"beta", "alpha"},
		TargetPingedAt:  map[string]time.Time{"alpha": at, "beta": at},
		FollowUpOf:      beta,
		Watchers:        []string{"project:beta", "project:alpha/agent", "human:matt", "beta", "alpha"},
		AckedBy:         map[string]string{"beta": "ack", "alpha": "ack", "legacy": "ack"},
		Context:         map[string]string{"survey": beta, "other": "keep", "gm": gm},
	}
}

// newSanitizeFixture seeds alpha (bound), beta (private), and gamma (public, custom id_prefix GM)
// and returns the IDs of one ticket in each project.
func newSanitizeFixture(t *testing.T) (*Server, *hub.Hub, string, string, string) {
	t.Helper()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	h.Config().AllowProjects = append(h.Config().AllowProjects, "gamma")
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "gamma", IDPrefix: "GM", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject(gamma): %v", err)
	}
	if _, err := h.Store().UpdateProject("gamma", func(p *model.Project) error {
		p.Visibility = "public"
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject(gamma): %v", err)
	}
	a, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "alpha one", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket alpha: %v", err)
	}
	b, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "beta one", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}
	g, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "gamma one", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket gamma: %v", err)
	}
	if !strings.HasPrefix(g.ID, "GM-") {
		t.Fatalf("gamma ticket ID = %q, want custom GM prefix", g.ID)
	}
	return srv, h, a.ID, b.ID, g.ID
}

func TestSanitizeTicketScopedGateStripsUnreadableRefs(t *testing.T) {
	t.Parallel()
	srv, _, own, beta, gm := newSanitizeFixture(t)
	gate := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))

	in := sanitizeFixtureTicket(own, beta, gm)
	got := gate.sanitizeTicket(in)
	if !reflect.DeepEqual(in, sanitizeFixtureTicket(own, beta, gm)) {
		t.Fatalf("sanitizeTicket mutated its input")
	}
	if want := []string{own, "ALPHA-999"}; !reflect.DeepEqual(got.DependsOn, want) {
		t.Errorf("DependsOn = %v, want %v (readable and dangling same-project kept, beta stripped)", got.DependsOn, want)
	}
	if want := []string{own}; !reflect.DeepEqual(got.Aliases, want) {
		// BETA-77 is a dangling beta alias the alpha-bound token may not discover; LEGACY-3 is an
		// unknown prefix and fails closed for the scoped principal.
		t.Errorf("Aliases = %v, want %v", got.Aliases, want)
	}
	if !reflect.DeepEqual(got.Targets, []string{"alpha"}) {
		t.Errorf("Targets = %v, want [alpha]", got.Targets)
	}
	if !reflect.DeepEqual(got.ExcludedTargets, []string{"alpha"}) {
		t.Errorf("ExcludedTargets = %v, want [alpha]", got.ExcludedTargets)
	}
	if _, ok := got.TargetPingedAt["beta"]; ok || len(got.TargetPingedAt) != 1 {
		t.Errorf("TargetPingedAt keys = %v, want only alpha", got.TargetPingedAt)
	}
	if got.FollowUpOf != "" {
		t.Errorf("FollowUpOf = %q, want stripped", got.FollowUpOf)
	}
	if want := []string{"project:alpha/agent", "human:matt", "alpha"}; !reflect.DeepEqual(got.Watchers, want) {
		t.Errorf("Watchers = %v, want %v", got.Watchers, want)
	}
	if _, ok := got.AckedBy["beta"]; ok || got.AckedBy["alpha"] != "ack" || len(got.AckedBy) != 1 {
		t.Errorf("AckedBy = %v, want only alpha", got.AckedBy)
	}
	if _, ok := got.Context["survey"]; ok || got.Context["other"] != "keep" || got.Context["gm"] != gm {
		t.Errorf("Context = %v, want survey stripped and others kept", got.Context)
	}
	// Clone safety: mutating the output must not reach the input.
	got.DependsOn[0] = "CHANGED"
	got.Context["other"] = "CHANGED"
	got.AckedBy["alpha"] = "CHANGED"
	if in.DependsOn[0] != own || in.Context["other"] != "keep" || in.AckedBy["alpha"] != "ack" {
		t.Fatalf("sanitized output aliases input slices or maps")
	}
}

func TestSanitizeTicketHumanGateKeepsLegacyAndCustomPrefixRefs(t *testing.T) {
	t.Parallel()
	srv, _, own, beta, gm := newSanitizeFixture(t)
	gate := srv.buildReadGate(policy.HumanPrincipal(), nil)
	in := sanitizeFixtureTicket(own, beta, gm)
	got := gate.sanitizeTicket(in)
	if !reflect.DeepEqual(got.DependsOn, in.DependsOn) || !reflect.DeepEqual(got.Aliases, in.Aliases) {
		t.Errorf("human gate DependsOn=%v Aliases=%v, want all kept", got.DependsOn, got.Aliases)
	}
	if !reflect.DeepEqual(got.Targets, in.Targets) || !reflect.DeepEqual(got.ExcludedTargets, in.ExcludedTargets) {
		t.Errorf("human gate Targets=%v ExcludedTargets=%v, want all kept", got.Targets, got.ExcludedTargets)
	}
	if got.FollowUpOf != beta || got.Context["survey"] != beta {
		t.Errorf("human gate FollowUpOf=%q survey=%q, want beta refs kept", got.FollowUpOf, got.Context["survey"])
	}
	if !reflect.DeepEqual(got.Watchers, in.Watchers) || len(got.AckedBy) != 3 || len(got.TargetPingedAt) != 2 {
		t.Errorf("human gate Watchers=%v AckedBy=%v TargetPingedAt=%v, want all kept", got.Watchers, got.AckedBy, got.TargetPingedAt)
	}
}

func TestSanitizeTicketCustomPrefixAndDanglingRefs(t *testing.T) {
	t.Parallel()
	srv, _, _, _, _ := newSanitizeFixture(t)
	scoped := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))
	ag := srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	in := model.Ticket{Project: "alpha", DependsOn: []string{"GM-1", "GM-500", "ALPHA-500"}}
	if got := scoped.sanitizeTicket(in).DependsOn; !reflect.DeepEqual(got, []string{"ALPHA-500"}) {
		t.Errorf("alpha-bound DependsOn = %v, want only same-project dangling ALPHA-500", got)
	}
	// gamma is public and bound for tok-ag, so the custom GM prefix resolves and stays readable.
	if got := ag.sanitizeTicket(in).DependsOn; !reflect.DeepEqual(got, in.DependsOn) {
		t.Errorf("tok-ag DependsOn = %v, want all custom-prefix refs kept", got)
	}
}

func TestSanitizeTicketLegacyAndMovedAliases(t *testing.T) {
	t.Parallel()
	srv, h, _, _, _ := newSanitizeFixture(t)
	moving, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "moving", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket moving: %v", err)
	}
	newID, _, err := h.MoveTicket(moving.ID, hub.MoveTicketInput{TargetProject: "beta", Actor: "test"})
	if err != nil {
		t.Fatalf("MoveTicket: %v", err)
	}
	in := model.Ticket{Project: "alpha", Aliases: []string{moving.ID}, DependsOn: []string{newID}}
	scoped := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))
	if got := scoped.sanitizeTicket(in); len(got.Aliases) != 0 || len(got.DependsOn) != 0 {
		t.Errorf("alpha-bound moved refs = aliases %v depends %v, want stripped", got.Aliases, got.DependsOn)
	}
	human := srv.buildReadGate(policy.HumanPrincipal(), nil)
	if got := human.sanitizeTicket(in); !reflect.DeepEqual(got.Aliases, in.Aliases) || !reflect.DeepEqual(got.DependsOn, in.DependsOn) {
		t.Errorf("human moved refs = aliases %v depends %v, want kept", got.Aliases, got.DependsOn)
	}
	// Unparseable references are never readable.
	if got := scoped.sanitizeTicket(model.Ticket{Project: "alpha", DependsOn: []string{"not an id"}}); len(got.DependsOn) != 0 {
		t.Errorf("unparseable DependsOn = %v, want stripped", got.DependsOn)
	}
}

func TestSanitizeTicketCompartmentAllowForbid(t *testing.T) {
	t.Parallel()
	srv, h, _, _, _ := newSanitizeFixture(t)
	setPolicyProject(t, h, "delta", func(p *model.Project) { p.Visibility = "public" })
	in := model.Ticket{Project: "alpha", Targets: []string{"delta"}, Watchers: []string{"project:delta"}}
	ag := func() *readGate { return srv.newWebReadGateForRequest(bearerReq("tok-ag")) }
	// delta is not bound to tok-ag, so it is stripped even though public.
	if got := ag().sanitizeTicket(in); len(got.Targets) != 0 || len(got.Watchers) != 0 {
		t.Fatalf("unbound public delta kept: targets=%v watchers=%v", got.Targets, got.Watchers)
	}
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "delta-allow", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionProjectDiscover}, Projects: []string{"delta"}, Effect: "allow",
	})
	// The narrow token still cannot expand beyond its bound projects.
	if got := ag().sanitizeTicket(in); len(got.Targets) != 0 {
		t.Fatalf("explicit allow must not expand bound token scope: targets=%v", got.Targets)
	}
	human := srv.buildReadGate(policy.HumanPrincipal(), nil)
	if got := human.sanitizeTicket(in); !reflect.DeepEqual(got.Targets, in.Targets) {
		t.Fatalf("human gate targets = %v, want kept", got.Targets)
	}
	// Forbid on the project principal strips alpha's view of gamma even when bound and public.
	in2 := model.Ticket{Project: "alpha", Targets: []string{"gamma"}}
	if got := ag().sanitizeTicket(in2); !reflect.DeepEqual(got.Targets, []string{"gamma"}) {
		t.Fatalf("bound public gamma targets = %v, want kept", got.Targets)
	}
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "gamma-forbid", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionProjectDiscover}, Projects: []string{"gamma"}, Effect: "forbid",
	})
	if got := srv.newWebReadGateForRequest(bearerReq("tok-ag")).sanitizeTicket(in2); len(got.Targets) != 0 {
		t.Fatalf("forbid must strip gamma target: targets=%v", got.Targets)
	}
}

// sanitizeEventFixture returns a payload as JSON replay produces it ([]any and map[string]any),
// alongside the same content built from Go literals.
func sanitizeEventPayload(t *testing.T, own, beta string) map[string]any {
	t.Helper()
	raw := `{
		"from_id": "` + beta + `",
		"old_id": "BETA-9",
		"ticket_id": "` + own + `",
		"blocker_id": "` + beta + `",
		"blocker_display_id": "` + beta + `-some-slug",
		"depends_on": ["` + beta + `", "` + own + `"],
		"targets": ["beta", "alpha"],
		"from_project": "beta",
		"old_project": "alpha",
		"acked_by": {"beta": "x", "alpha": "y"},
		"watchers": ["project:beta", "human:matt"],
		"note": "mentions beta freely"
	}`
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	return out
}

func TestSanitizeEventScopedReplayAndClone(t *testing.T) {
	t.Parallel()
	srv, _, own, beta, _ := newSanitizeFixture(t)
	gate := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))

	mk := func() model.Event {
		return model.Event{
			Project:  "alpha",
			TicketID: own,
			Watchers: []string{"project:beta", "project:alpha", "human:matt"},
			Targets:  []string{"beta", "alpha"},
			Payload:  sanitizeEventPayload(t, own, beta),
		}
	}
	in := mk()
	got := gate.sanitizeEvent(in)
	if !reflect.DeepEqual(in, mk()) {
		t.Fatalf("sanitizeEvent mutated its input")
	}
	p := got.Payload
	for _, k := range []string{"from_id", "old_id", "blocker_id", "blocker_display_id", "from_project"} {
		if _, ok := p[k]; ok {
			t.Errorf("payload %s kept, want stripped", k)
		}
	}
	if p["ticket_id"] != own || p["old_project"] != "alpha" || p["note"] != "mentions beta freely" {
		t.Errorf("readable scalars changed: ticket_id=%v old_project=%v note=%v", p["ticket_id"], p["old_project"], p["note"])
	}
	if want := []any{own}; !reflect.DeepEqual(p["depends_on"], want) {
		t.Errorf("depends_on = %v, want %v", p["depends_on"], want)
	}
	if want := []any{"alpha"}; !reflect.DeepEqual(p["targets"], want) {
		t.Errorf("targets = %v, want %v", p["targets"], want)
	}
	if want := map[string]any{"alpha": "y"}; !reflect.DeepEqual(p["acked_by"], want) {
		t.Errorf("acked_by = %v, want %v", p["acked_by"], want)
	}
	if want := []any{"human:matt"}; !reflect.DeepEqual(p["watchers"], want) {
		t.Errorf("payload watchers = %v, want %v", p["watchers"], want)
	}
	if want := []string{"project:alpha", "human:matt"}; !reflect.DeepEqual(got.Watchers, want) {
		t.Errorf("event Watchers = %v, want %v", got.Watchers, want)
	}
	if want := []string{"alpha"}; !reflect.DeepEqual(got.Targets, want) {
		t.Errorf("event Targets = %v, want %v", got.Targets, want)
	}
	// Clone safety on the replayed []any list.
	p["depends_on"].([]any)[0] = "CHANGED"
	if in.Payload["depends_on"].([]any)[0] != beta {
		t.Fatalf("sanitized payload aliases the input []any")
	}
}

func TestSanitizeEventStringAndStringSliceForms(t *testing.T) {
	t.Parallel()
	srv, _, own, beta, _ := newSanitizeFixture(t)
	gate := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))
	in := model.Event{Project: "alpha", Payload: map[string]any{
		"from_id":     beta,
		"depends_on":  []string{beta, own},
		"targets":     []string{"beta", "alpha"},
		"watchers":    []string{"project:beta"},
		"acked_by":    map[string]string{"beta": "x", "alpha": "y"},
		"unlisted_id": beta,
	}}
	got := gate.sanitizeEvent(in)
	if _, ok := got.Payload["from_id"]; ok {
		t.Errorf("from_id kept")
	}
	if want := []string{own}; !reflect.DeepEqual(got.Payload["depends_on"], want) {
		t.Errorf("depends_on = %v, want %v", got.Payload["depends_on"], want)
	}
	if want := []string{"alpha"}; !reflect.DeepEqual(got.Payload["targets"], want) {
		t.Errorf("targets = %v, want %v", got.Payload["targets"], want)
	}
	if want := []string{}; !reflect.DeepEqual(got.Payload["watchers"], []string(nil)) && !reflect.DeepEqual(got.Payload["watchers"], want) {
		t.Errorf("watchers = %v, want empty", got.Payload["watchers"])
	}
	if want := map[string]string{"alpha": "y"}; !reflect.DeepEqual(got.Payload["acked_by"], want) {
		t.Errorf("acked_by = %v, want %v", got.Payload["acked_by"], want)
	}
	if got.Payload["unlisted_id"] != beta {
		t.Errorf("non-reference payload key changed")
	}
	// Input slices and maps are untouched.
	if in.Payload["depends_on"].([]string)[0] != beta || len(in.Payload["acked_by"].(map[string]string)) != 2 {
		t.Fatalf("sanitizeEvent mutated input payload")
	}
	if got := srv.buildReadGate(policy.HumanPrincipal(), nil).sanitizeEvent(in); !reflect.DeepEqual(got.Payload["from_id"], beta) {
		t.Errorf("human gate from_id = %v, want kept", got.Payload["from_id"])
	}
}

func TestIDReadableHidesMovedFromAliasesFromHiddenProjects(t *testing.T) {
	t.Parallel()
	srv, h, _, beta, gm := newSanitizeFixture(t)
	// beta is private and hidden from tok-ag; moving its ticket into readable gamma must not
	// reveal the hidden moved-from alias or the ticket.moved from_id payload.
	_, movedTicket, err := h.MoveTicket(beta, hub.MoveTicketInput{TargetProject: "gamma", Actor: "test"})
	if err != nil {
		t.Fatalf("MoveTicket beta->gamma: %v", err)
	}
	moved := movedTicket.ID
	gate := srv.newReadGateForRequest(bearerReq("tok-ag"))
	if gate.idReadable(beta) {
		t.Fatalf("hidden moved-from alias %s must not be readable", beta)
	}
	if !gate.idReadable(moved) || !gate.idReadable(gm) {
		t.Fatalf("readable gamma ticket %s must stay readable", moved)
	}
	in := model.Ticket{Project: "gamma", Aliases: []string{beta}, DependsOn: []string{beta, moved}}
	got := gate.sanitizeTicket(in)
	if len(got.Aliases) != 0 || !reflect.DeepEqual(got.DependsOn, []string{moved}) {
		t.Errorf("hidden moved alias sanitized aliases=%v depends=%v, want aliases stripped and only %s kept", got.Aliases, got.DependsOn, moved)
	}
	ev := model.Event{Type: "ticket.moved", TicketID: moved, Payload: map[string]any{"from_id": beta, "to_id": moved}}
	if pl := gate.sanitizeEvent(ev).Payload; pl != nil {
		if _, leaked := pl["from_id"]; leaked {
			t.Errorf("ticket.moved payload leaked from_id: %v", pl)
		}
	}

	// GET /v1/policy/explain must answer a uniform 404 echoing only the requested ID.
	req := httptest.NewRequest(http.MethodGet, "/v1/policy/explain?action="+policy.ActionTicketRead+"&ticket="+beta, nil)
	req.Header.Set("Authorization", "Bearer tok-ag")
	rec := httptest.NewRecorder()
	srv.handlePolicyExplain(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("explain hidden moved alias status = %d body=%s, want 404", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), moved) {
		t.Errorf("explain 404 body leaked destination ID %s: %s", moved, rec.Body.String())
	}
}

func TestPolicyExplainNarrowedByTrustedScopeReturns404ForSiblingProjects(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, true)
	// Both sibling projects are public, so the only reason to hide a ticket is the scope narrowing.
	for _, slug := range []string{"alpha", "beta"} {
		if _, err := h.Store().UpdateProject(slug, func(p *model.Project) error {
			p.Visibility = "public"
			return nil
		}); err != nil {
			t.Fatalf("UpdateProject(%s): %v", slug, err)
		}
	}
	alphaTicket, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "alpha one", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket alpha: %v", err)
	}
	betaTicket, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "beta one", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}
	// Go through the full handler so the token scope middleware runs as in production.
	explain := func(token, scope, ticket string) int {
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/v1/policy/explain?action="+policy.ActionTicketRead+"&ticket="+ticket, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if scope != "" {
			req.Header.Set("X-Scope-Project", scope)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("explain request: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	// Control: the unnarrowed multi-project token can read the public sibling ticket.
	if code := explain("tok-multi", "", betaTicket.ID); code != http.StatusOK {
		t.Fatalf("unnarrowed tok-multi explain beta ticket = %d, want 200", code)
	}
	// Narrowing the multi-project token to alpha must hide the sibling beta ticket.
	if code := explain("tok-multi", "alpha", betaTicket.ID); code != http.StatusNotFound {
		t.Fatalf("tok-multi narrowed to alpha, explain beta ticket = %d, want 404", code)
	}
	if code := explain("tok-multi", "beta", alphaTicket.ID); code != http.StatusNotFound {
		t.Fatalf("tok-multi narrowed to beta, explain alpha ticket = %d, want 404", code)
	}
}

func TestCandidateProjectsRequiresDiscoverBeforeConditional(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
	// alpha is private and carries a project-level attribute rule (conditional). An anonymous
	// caller cannot discover it, so it must be excluded and must not flip hasConditional.
	if _, err := h.Store().UpdateProject("alpha", func(p *model.Project) error {
		p.Policy = &model.PolicyConfig{Rules: []model.PolicyRule{{ID: "alpha-bugs", Actions: []string{policy.ActionTicketRead}, Kinds: []string{"bug"}, Effect: "allow"}}}
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject(alpha): %v", err)
	}
	gate := srv.buildReadGate(policy.AnonymousPrincipal(), nil)
	if gate.allowsProjectDiscover("alpha") {
		t.Fatalf("anonymous must not discover private alpha")
	}
	allowed, cond, ok := gate.candidateProjects(nil)
	if !ok {
		t.Fatalf("candidateProjects ok=false")
	}
	if slices.Contains(allowed, "alpha") {
		t.Errorf("undiscoverable alpha retained in candidates %v", allowed)
	}
	if cond {
		t.Errorf("excluded alpha flipped hasConditional to true (allowed=%v)", allowed)
	}
}

func TestBuildReadGateCandidatesIncludeInboxForHubOnly(t *testing.T) {
	t.Parallel()
	_, srv, _ := newPolicyTestServer(t, true)
	addPolicyToken(srv, "alpha-only", "tok-alpha-only", "alpha")
	hubPrincipal := policy.Principal{ID: "web:local", Kind: policy.PrincipalHub}

	for name, gate := range map[string]*readGate{
		"human":         srv.buildReadGate(policy.HumanPrincipal(), nil),
		"unscoped-hub":  srv.buildReadGate(hubPrincipal, nil),
		"token-scoped":  srv.newReadGateForRequest(bearerReq("tok-alpha-only")),
		"x-scope-human": srv.buildReadGate(policy.HumanPrincipal(), []string{"alpha"}),
	} {
		allowed, _, ok := gate.candidateProjects(nil)
		if !ok {
			t.Fatalf("%s: candidateProjects ok=false", name)
		}
		wantInbox := name == "human" || name == "unscoped-hub"
		if got := slices.Contains(allowed, model.InboxProject); got != wantInbox {
			t.Errorf("%s: inbox in candidates = %v, want %v (allowed=%v)", name, got, wantInbox, allowed)
		}
		if !wantInbox && gate.allowsProjectDiscover(model.InboxProject) {
			t.Errorf("%s: scoped caller must not discover inbox", name)
		}
	}
}

func TestCandidateProjectsZeroPermittedIsNonNilAndFailsClosedDownstream(t *testing.T) {
	t.Parallel()
	srv, h, own, _, _ := newSanitizeFixture(t)
	gate := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))
	// An explicit empty narrowing permits zero projects.
	gate.bound = []string{}
	allowed, cond, ok := gate.candidateProjects(nil)
	if !ok || cond || allowed == nil || len(allowed) != 0 {
		t.Fatalf("candidateProjects zero-permitted = %#v cond=%v ok=%v, want non-nil empty ok", allowed, cond, ok)
	}
	// Passing the returned slice to the hub aggregates must yield nothing, not the whole hub.
	if counts, err := h.OutgoingCountsForProjects(allowed); err != nil || len(counts) != 0 {
		t.Fatalf("OutgoingCountsForProjects(empty) = %v, %v; want empty", counts, err)
	}
	if _, err := h.FlowStatsForProjects("", allowed, "7d"); err != nil {
		t.Fatalf("FlowStatsForProjects(empty): %v", err)
	}
	if sum, err := h.ExternalSummaryForProjects(allowed); err != nil || sum != (model.ExternalSummary{}) {
		t.Fatalf("ExternalSummaryForProjects(empty) = %+v, %v; want zero", sum, err)
	}
	if n, err := h.ActiveSurveyCountForProjects(allowed); err != nil || n != 0 {
		t.Fatalf("ActiveSurveyCountForProjects(empty) = %d, %v; want 0", n, err)
	}
	if ts, err := h.ListSurveysForProjects(nil, allowed, 10); err != nil || len(ts) != 0 {
		t.Fatalf("ListSurveysForProjects(empty) = %v, %v; want empty", ts, err)
	}
	if ts, err := h.ListSurveyFollowupsForProjects(own, allowed); err != nil || len(ts) != 0 {
		t.Fatalf("ListSurveyFollowupsForProjects(empty) = %v, %v; want empty", ts, err)
	}
	if cs, err := h.ListOutboxCommentsForProjects("", allowed); err != nil || len(cs) != 0 {
		t.Fatalf("ListOutboxCommentsForProjects(empty) = %v, %v; want empty", cs, err)
	}
}

func TestReadGateLoadErrFailsClosed(t *testing.T) {
	t.Parallel()
	srv, _, own, beta, gm := newSanitizeFixture(t)
	gate := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))
	gate.loadErr = true
	if gate.allowsProject(policy.ActionProjectDiscover, "alpha") || gate.allowsProjectDiscover("alpha") || gate.allowsProjectRead("alpha") {
		t.Fatalf("loadErr must deny project access")
	}
	human := srv.buildReadGate(policy.HumanPrincipal(), nil)
	human.loadErr = true
	if human.allowsProjectDiscover("alpha") || human.allowsTicket(model.Ticket{ID: own, Project: "alpha"}) {
		t.Fatalf("loadErr must deny even hub-level principals")
	}
	allowed, cond, ok := gate.candidateProjects(nil)
	if ok || cond || allowed == nil || len(allowed) != 0 {
		t.Fatalf("candidateProjects on loadErr = %#v cond=%v ok=%v, want []string{} false false", allowed, cond, ok)
	}
	if gate.allowsTicket(model.Ticket{ID: own, Project: "alpha"}) {
		t.Fatalf("allowsTicket must deny on loadErr")
	}
	if gate.prefixReadable("alpha") || gate.idReadable(own) {
		t.Fatalf("prefixReadable/idReadable must deny on loadErr")
	}
	got := gate.sanitizeTicket(sanitizeFixtureTicket(own, beta, gm))
	if len(got.Targets) != 0 || len(got.DependsOn) != 0 || got.FollowUpOf != "" {
		t.Fatalf("sanitizeTicket must strip refs on loadErr: %+v", got)
	}
	ev := gate.sanitizeEvent(model.Event{Project: "alpha", TicketID: own, Payload: map[string]any{"from_id": beta, "ticket_id": own}})
	if _, ok := ev.Payload["from_id"]; ok {
		t.Fatalf("sanitizeEvent kept from_id on loadErr")
	}
}

func TestSanitizeEventCommentAndMoveReferences(t *testing.T) {
	t.Parallel()
	srv, _, own, beta, _ := newSanitizeFixture(t)
	gate := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))

	mk := func() model.Event {
		return model.Event{Type: "comment.created", Project: "alpha", TicketID: own, Payload: map[string]any{
			"to":            []string{"project:beta", "project:alpha", "human:matt", "beta"},
			"parent_author": "beta",
		}}
	}
	in := mk()
	got := gate.sanitizeEvent(in)
	if !reflect.DeepEqual(in, mk()) {
		t.Fatalf("sanitizeEvent mutated comment input")
	}
	if want := []string{"project:alpha", "human:matt"}; !reflect.DeepEqual(got.Payload["to"], want) {
		t.Errorf("comment to []string = %v, want %v", got.Payload["to"], want)
	}
	if _, ok := got.Payload["parent_author"]; ok {
		t.Errorf("parent_author of unreadable project kept")
	}

	// JSON-replayed []any form, plus a scalar recipient.
	replay := model.Event{Type: "comment.created", Project: "alpha", TicketID: own, Payload: map[string]any{
		"to": []any{"project:beta", "human:matt"},
	}}
	rep := gate.sanitizeEvent(replay)
	if want := []any{"human:matt"}; !reflect.DeepEqual(rep.Payload["to"], want) {
		t.Errorf("comment to []any = %v, want %v", rep.Payload["to"], want)
	}
	if want := []any{"project:beta", "human:matt"}; !reflect.DeepEqual(replay.Payload["to"], want) {
		t.Fatalf("sanitizeEvent mutated replayed []any input: %v", replay.Payload["to"])
	}
	scalar := gate.sanitizeEvent(model.Event{Type: "comment.created", Project: "alpha", Payload: map[string]any{"to": "project:beta"}})
	if _, ok := scalar.Payload["to"]; ok {
		t.Errorf("unreadable scalar comment to kept")
	}

	// ticket.moved: destination ticket and project are sanitized.
	moved := gate.sanitizeEvent(model.Event{Type: "ticket.moved", Project: "alpha", TicketID: own, Payload: map[string]any{
		"from_id": beta, "to_id": beta, "from_project": "beta", "to_project": "beta",
	}})
	for _, k := range []string{"from_id", "to_id", "from_project", "to_project"} {
		if _, ok := moved.Payload[k]; ok {
			t.Errorf("ticket.moved %s kept, want stripped", k)
		}
	}
	readable := gate.sanitizeEvent(model.Event{Type: "ticket.moved", Project: "alpha", TicketID: own, Payload: map[string]any{
		"to_id": own, "to_project": "alpha",
	}})
	if readable.Payload["to_id"] != own || readable.Payload["to_project"] != "alpha" {
		t.Errorf("readable ticket.moved refs changed: %v", readable.Payload)
	}

	// ticket.status_changed keeps its scalar status string in "to".
	status := gate.sanitizeEvent(model.Event{Type: "ticket.status_changed", Project: "alpha", TicketID: own, Payload: map[string]any{
		"to": "in_progress",
	}})
	if status.Payload["to"] != "in_progress" {
		t.Errorf("status_changed to = %v, want kept", status.Payload["to"])
	}
}

// getReadSurface performs an authorized GET against a /v1 read route and returns status and body.
func getReadSurface(t *testing.T, ts *httptest.Server, token, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	if err != nil {
		t.Fatalf("NewRequest %s: %v", path, err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// TestReadSurfacesHideRestrictedTicketsAndLinks checks that a token bound to alpha cannot learn
// about beta tickets through ticket, list, or search responses, and that hidden lookups share the
// uniform not-found response.
func TestReadSurfacesHideRestrictedTicketsAndLinks(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	beta, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "beta secret", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}
	alpha, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "alpha public", Kind: "task", DependsOn: []string{beta.ID}, Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket alpha: %v", err)
	}

	code, hiddenBody := getReadSurface(t, ts, "tok-alpha", "/v1/tickets/"+beta.ID)
	_, missingBody := getReadSurface(t, ts, "tok-alpha", "/v1/tickets/NOPE-999")
	if code != http.StatusNotFound || hiddenBody != missingBody {
		t.Fatalf("hidden ticket GET = %d %q, want uniform 404 matching missing ticket %q", code, hiddenBody, missingBody)
	}

	code, body := getReadSurface(t, ts, "tok-alpha", "/v1/tickets/"+alpha.ID)
	if code != http.StatusOK || strings.Contains(body, beta.ID) {
		t.Fatalf("alpha ticket GET = %d, leaked restricted dependency %s: %s", code, beta.ID, body)
	}

	for _, path := range []string{"/v1/tickets", "/v1/tickets?limit=50", "/v1/search?q=alpha"} {
		code, body := getReadSurface(t, ts, "tok-alpha", path)
		if code != http.StatusOK || strings.Contains(body, beta.ID) || strings.Contains(body, "beta secret") {
			t.Fatalf("GET %s = %d, leaked beta ticket: %s", path, code, body)
		}
	}
}

// TestReadSurfacesPaginateOnlyPermittedTickets checks that a conditional ticket rule does not let
// hidden tickets consume the requested page size on list and search.
func TestReadSurfacesPaginateOnlyPermittedTickets(t *testing.T) {
	t.Parallel()
	ts, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "gamma-no-bugs-page", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Kinds: []string{"bug"}, Effect: "forbid",
	})
	for i := 0; i < 4; i++ {
		if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "gamma bug", Kind: "bug", Actor: "test"}); err != nil {
			t.Fatalf("CreateTicket bug: %v", err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "gamma task", Kind: "task", Actor: "test"}); err != nil {
			t.Fatalf("CreateTicket task: %v", err)
		}
	}

	_, body := getReadSurface(t, ts, "tok-ag", "/v1/tickets?limit=2")
	var list struct {
		Tickets []model.Ticket `json:"tickets"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("decode list: %v: %s", err, body)
	}
	if len(list.Tickets) != 2 {
		t.Fatalf("limit=2 list returned %d tickets, want 2 permitted: %s", len(list.Tickets), body)
	}
	for _, tk := range list.Tickets {
		if tk.Kind == "bug" {
			t.Fatalf("list leaked hidden bug %s", tk.ID)
		}
	}

	_, body = getReadSurface(t, ts, "tok-ag", "/v1/search?q=gamma&limit=2")
	var search struct {
		Results []model.SearchResult `json:"results"`
	}
	if err := json.Unmarshal([]byte(body), &search); err != nil {
		t.Fatalf("decode search: %v: %s", err, body)
	}
	if len(search.Results) != 2 {
		t.Fatalf("limit=2 search returned %d results, want 2 permitted: %s", len(search.Results), body)
	}
	for _, res := range search.Results {
		if res.Kind == "bug" {
			t.Fatalf("search leaked hidden bug %s", res.ID)
		}
	}
}

// TestReadSurfacesDenyUnboundJailToken checks that a jail principal denied every action sees no
// projects, tickets, attention items, or rules through the existing read routes.
func TestReadSurfacesDenyUnboundJailToken(t *testing.T) {
	t.Parallel()
	ts, srv, h := newPolicyTestServer(t, false)
	srv.tokens = append(srv.tokens, config.ResolvedToken{Name: "other", Value: "tok-other", Jail: "other"})
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "alpha item", Kind: "task", Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket alpha: %v", err)
	}

	for _, path := range []string{"/v1/projects", "/v1/tickets", "/v1/search?q=alpha", "/v1/attention?for=alpha", "/v1/outbox/pr-actions"} {
		code, body := getReadSurface(t, ts, "tok-other", path)
		if code != http.StatusOK && code != http.StatusNotFound {
			t.Fatalf("GET %s = %d: %s", path, code, body)
		}
		if strings.Contains(body, "alpha") {
			t.Fatalf("GET %s leaked restricted project/ticket: %s", path, body)
		}
	}

	code, body := getReadSurface(t, ts, "tok-other", "/v1/policy/rules?project=alpha")
	if code != http.StatusOK || strings.Contains(body, `"alpha-allow"`) {
		t.Fatalf("GET policy rules for hidden project = %d: %s", code, body)
	}
}

// TestReadSurfacesHideDeniedSidingAndAttention checks that github status and attention responses
// never name a project the token cannot discover.
func TestReadSurfacesHideDeniedSidingAndAttention(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "beta incoming", Kind: "task", Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}

	code, body := getReadSurface(t, ts, "tok-alpha", "/v1/github/status?siding=beta")
	if code != http.StatusNotFound {
		t.Fatalf("github status for denied siding = %d, want 404: %s", code, body)
	}

	code, body = getReadSurface(t, ts, "tok-alpha", "/v1/attention?for=beta")
	if strings.Contains(body, "beta incoming") || strings.Contains(body, "beta") && code == http.StatusOK {
		t.Fatalf("attention for denied project = %d, leaked beta item: %s", code, body)
	}
}

// sseMsg is one parsed server-sent event (event name and data payload).
type sseMsg struct{ event, data string }

// openEventStream starts GET /v1/events with token and returns a channel of parsed events. The
// stream is closed when the test ends.
func openEventStream(t *testing.T, ts *httptest.Server, token, query string) <-chan sseMsg {
	t.Helper()
	return openEventStreamWith(t, ts, ts.Client(), query, func(req *http.Request) {
		req.Header.Set("Authorization", "Bearer "+token)
	})
}

// openEventStreamWith is openEventStream for an arbitrary client and request authorization, such as a
// host human session cookie jar instead of a bearer token.
func openEventStreamWith(t *testing.T, ts *httptest.Server, client *http.Client, query string, authorize func(*http.Request)) <-chan sseMsg {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?"+query, nil)
	if err != nil {
		t.Fatalf("NewRequest events: %v", err)
	}
	authorize(req)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/events: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		t.Fatalf("GET /v1/events status=%d, want 200", resp.StatusCode)
	}
	ch := make(chan sseMsg, 256)
	go func() {
		defer close(ch)
		defer func() { _ = resp.Body.Close() }()
		sc := bufio.NewScanner(resp.Body)
		var cur sseMsg
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if cur.event != "" {
					ch <- cur
				}
				cur = sseMsg{}
			case strings.HasPrefix(line, "event: "):
				cur.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				cur.data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	return ch
}

// collectUntil reads events until one's data contains marker, returning everything read so far.
func collectUntil(t *testing.T, ch <-chan sseMsg, marker string) []sseMsg {
	t.Helper()
	timeout := time.After(5 * time.Second)
	var got []sseMsg
	for {
		select {
		case m, ok := <-ch:
			if !ok {
				t.Fatalf("stream closed before %q; got %+v", marker, got)
			}
			got = append(got, m)
			if strings.Contains(m.data, marker) {
				return got
			}
		case <-timeout:
			t.Fatalf("timed out waiting for %q; got %+v", marker, got)
		}
	}
}

func anyContains(msgs []sseMsg, s string) bool {
	for _, m := range msgs {
		if strings.Contains(m.data, s) {
			return true
		}
	}
	return false
}

// TestEventsSSEReplayLiveAndMidStreamRevocation checks that /v1/events applies readGate and
// sanitizeEvent to replayed and live events, that a policy change takes effect on an open stream
// without reconnecting, and that an unbound hub caller keeps full access.
func TestEventsSSEReplayLiveAndMidStreamRevocation(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	beta, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "beta secret", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}
	moving, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "moving secret", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket moving: %v", err)
	}
	if _, _, err := h.MoveTicket(moving.ID, hub.MoveTicketInput{TargetProject: "alpha", Actor: "test"}); err != nil {
		t.Fatalf("MoveTicket: %v", err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "replay marker", Kind: "task", Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket alpha replay: %v", err)
	}

	alphaCh := openEventStream(t, ts, "tok-alpha", "since=0")
	hubCh := openEventStream(t, ts, "tok-hub", "since=0")
	replay := collectUntil(t, alphaCh, "replay marker")
	if anyContains(replay, beta.ID) || anyContains(replay, "beta secret") {
		t.Fatalf("alpha replay leaked beta ticket: %+v", replay)
	}
	if anyContains(replay, moving.ID) {
		t.Fatalf("alpha replay leaked moved-from ID %s: %+v", moving.ID, replay)
	}
	if hubReplay := collectUntil(t, hubCh, "replay marker"); !anyContains(hubReplay, "beta secret") || !anyContains(hubReplay, moving.ID) {
		t.Fatalf("hub replay lost unrestricted access: %+v", hubReplay)
	}

	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "live question one", Kind: "question", Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket live one: %v", err)
	}
	if live := collectUntil(t, alphaCh, "live question one"); anyContains(live, beta.ID) {
		t.Fatalf("live alpha stream leaked beta ticket: %+v", live)
	}
	collectUntil(t, hubCh, "live question one")

	// Revoke alpha question reads for the open alpha token, then emit a denied event followed by an
	// allowed sentinel. Events are delivered in order, so the sentinel proves the denied one was handled.
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "revoke-alpha-questions", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead},
		Projects: []string{"alpha"}, Kinds: []string{"question"}, Effect: "forbid",
	})
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "revoked question two", Kind: "question", Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket revoked: %v", err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "sentinel task", Kind: "task", Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket sentinel: %v", err)
	}
	if after := collectUntil(t, alphaCh, "sentinel task"); anyContains(after, "revoked question two") {
		t.Fatalf("mid-stream revocation did not stop delivery: %+v", after)
	}
	if hubAfter := collectUntil(t, hubCh, "revoked question two"); !anyContains(hubAfter, "revoked question two") {
		t.Fatalf("unbound hub stream lost access after alpha revocation")
	}
}

// TestGetTicketSanitizesCommentReferences checks that a readable ticket does not disclose hidden
// project names through comment Author or To references, while visible recipients are kept.
func TestGetTicketSanitizesCommentReferences(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	alpha, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "alpha public", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket alpha: %v", err)
	}
	if _, _, _, err := h.AddComment(alpha.ID, hub.AddCommentInput{Body: "hello", Actor: "project:beta/agent", To: []string{"project:beta", "project:alpha"}}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}

	code, body := getReadSurface(t, ts, "tok-alpha", "/v1/tickets/"+alpha.ID)
	if code != http.StatusOK {
		t.Fatalf("alpha ticket GET = %d: %s", code, body)
	}
	if strings.Contains(body, "beta") {
		t.Fatalf("ticket GET leaked hidden project through comment references: %s", body)
	}
	var detail model.TicketDetail
	if err := json.Unmarshal([]byte(body), &detail); err != nil {
		t.Fatalf("decode ticket detail: %v: %s", err, body)
	}
	if len(detail.Comments) != 1 {
		t.Fatalf("comments = %+v, want one comment", detail.Comments)
	}
	c := detail.Comments[0]
	if c.Author != "" || !slices.Equal(c.To, []string{"alpha"}) {
		t.Fatalf("comment references = author %q to %v, want hidden author blanked and visible recipient kept", c.Author, c.To)
	}

	_, hubBody := getReadSurface(t, ts, "tok-hub", "/v1/tickets/"+alpha.ID)
	if !strings.Contains(hubBody, "project:beta/agent") {
		t.Fatalf("hub ticket GET lost unrestricted comment author: %s", hubBody)
	}
}

// TestAttentionFiltersConditionallyForbiddenTickets checks that attention hides a ticket a principal
// may not read even when its project is discoverable.
func TestAttentionFiltersConditionallyForbiddenTickets(t *testing.T) {
	t.Parallel()
	ts, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "gamma-no-bugs-attention", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Kinds: []string{"bug"}, Effect: "forbid",
	})
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "gamma hidden bug", Kind: "bug", Actor: "project:other/agent"}); err != nil {
		t.Fatalf("CreateTicket bug: %v", err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "gamma visible task", Kind: "task", Actor: "project:other/agent"}); err != nil {
		t.Fatalf("CreateTicket task: %v", err)
	}

	code, body := getReadSurface(t, ts, "tok-ag", "/v1/attention?for=gamma")
	if code != http.StatusOK || !strings.Contains(body, "gamma visible task") {
		t.Fatalf("attention control = %d, want visible task listed: %s", code, body)
	}
	if strings.Contains(body, "gamma hidden bug") {
		t.Fatalf("attention leaked conditionally forbidden ticket: %s", body)
	}
}

// TestPolicyRulesHideHiddenProjectNames checks that rule summaries list only projects the caller may
// discover, and that a rule naming only hidden projects is omitted.
func TestPolicyRulesHideHiddenProjectNames(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	h.Config().Policy.Rules = append(h.Config().Policy.Rules,
		model.PolicyRule{ID: "alpha-beta-mixed", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Projects: []string{"alpha", "beta"}, Effect: "allow"},
		model.PolicyRule{ID: "beta-only", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Projects: []string{"beta"}, Effect: "allow"},
	)

	code, body := getReadSurface(t, ts, "tok-alpha", "/v1/policy/rules")
	if code != http.StatusOK {
		t.Fatalf("rules GET = %d: %s", code, body)
	}
	var out policyRulesResponse
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("decode rules: %v", err)
	}
	var sawMixed bool
	for _, r := range out.Rules {
		if r.ID == "beta-only" {
			t.Fatalf("rule naming only hidden project was listed: %+v", r)
		}
		if r.ID == "alpha-beta-mixed" {
			sawMixed = true
			if !slices.Equal(r.Projects, []string{"alpha"}) {
				t.Fatalf("mixed rule projects = %v, want [alpha]", r.Projects)
			}
		}
	}
	if !sawMixed {
		t.Fatalf("mixed rule missing from alpha view: %s", body)
	}
	if strings.Contains(body, `"beta"`) {
		t.Fatalf("rules leaked hidden project name: %s", body)
	}
}

// TestEventsSSEAcceptsHumanSession checks that an authorized host human session can open /v1/events
// and receives unrestricted replay and live events, as the hub bearer token does.
func TestEventsSSEAcceptsHumanSession(t *testing.T) {
	t.Parallel()
	ts, srv, h := newPolicyTestServer(t, false)
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "beta human secret", Kind: "task", Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "human replay marker", Kind: "task", Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket alpha: %v", err)
	}

	humanClient := mintHumanSessionClient(t, ts, srv)
	noAuth := func(*http.Request) {}
	humanCh := openEventStreamWith(t, ts, humanClient, "since=0", noAuth)
	if replay := collectUntil(t, humanCh, "human replay marker"); !anyContains(replay, "beta human secret") {
		t.Fatalf("human session replay lost unrestricted access: %+v", replay)
	}

	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "human live marker", Kind: "task", Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket live: %v", err)
	}
	if live := collectUntil(t, humanCh, "human live marker"); !anyContains(live, "human live marker") {
		t.Fatalf("human session live delivery failed: %+v", live)
	}
}

func TestReadGateDiscoverableProjectsAndTicketIDReadable(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
	task, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "gamma task", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	gate := srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	got := gate.discoverableProjects()
	if got == nil || !sameStrings(got, []string{"alpha", "gamma"}) {
		t.Fatalf("discoverableProjects = %v, want sorted [alpha gamma]", got)
	}
	if !gate.ticketIDReadable(task.ID) {
		t.Fatalf("ticketIDReadable(%s) = false, want true", task.ID)
	}
	if gate.ticketIDReadable("ZZZ-999") || gate.ticketIDReadable("not a ticket") {
		t.Fatalf("unknown or malformed ticket reference must be unreadable")
	}
	// Token bound to alpha only: gamma's ticket is unreadable even by canonical ID.
	narrow := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))
	if narrow.ticketIDReadable(task.ID) {
		t.Fatalf("ticketIDReadable(%s) must be false for a token bound to alpha", task.ID)
	}
	// A loaded-failed catalog fails closed for discovery.
	broken := *gate
	broken.loadErr = true
	if d := broken.discoverableProjects(); d == nil || len(d) != 0 {
		t.Fatalf("loadErr discoverableProjects = %v, want empty non-nil", d)
	}
}

func TestDependencyEventsFailClosedOnHiddenOrMissingBlocker(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	dep, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "dependent", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket dep: %v", err)
	}
	hidden, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "hidden blocker", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket hidden: %v", err)
	}
	alphaGate := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))
	hubGate := srv.newWebReadGateForRequest(bearerReq("tok-hub"))
	for _, typ := range []string{"ticket.dependency_resolved", "ticket.all_dependencies_resolved", "ticket.dependency_declined", "ticket.dependency_unfulfilled"} {
		hiddenEv := model.Event{Type: typ, Project: "alpha", TicketID: dep.ID, Payload: map[string]any{"blocker_id": hidden.ID}}
		if srv.eventReadable(alphaGate, hiddenEv) {
			t.Fatalf("%s with hidden blocker must not be readable by alpha", typ)
		}
		// A missing blocker fails closed even on an unscoped event for an unnarrowed caller.
		missing := model.Event{Type: typ, Payload: map[string]any{}}
		if srv.eventReadable(hubGate, missing) {
			t.Fatalf("%s with missing blocker_id must fail closed", typ)
		}
		blank := model.Event{Type: typ, Payload: map[string]any{"blocker_id": "  "}}
		if srv.eventReadable(hubGate, blank) {
			t.Fatalf("%s with blank blocker_id must fail closed", typ)
		}
	}
}

func TestDependencyEventProjectionHidesSiblings(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	dep, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "dependent", Kind: "task", Actor: "test"})
	blocker, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "visible blocker", Kind: "task", Actor: "test"})
	openSib, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "visible open sibling", Kind: "task", Actor: "test"})
	hidden, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "hidden sibling", Kind: "task", Actor: "test"})
	gate := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))
	base := func(typ string, snapshot any, extra map[string]any) model.Event {
		p := map[string]any{"blocker_id": blocker.ID, "blocker_display_id": blocker.DisplayID(), "blocker_status": "resolved", "all_resolved": true}
		if snapshot != nil {
			p["unfulfilled_blockers"] = snapshot
		}
		for k, v := range extra {
			p[k] = v
		}
		return model.Event{Type: typ, Project: "alpha", TicketID: dep.ID, Payload: p}
	}

	// Hidden sibling only: visible scope is complete, so the event is all_dependencies_resolved.
	out := gate.sanitizeEvent(base("ticket.dependency_resolved", []string{hidden.ID}, nil))
	if out.Type != "ticket.all_dependencies_resolved" || out.Payload["all_resolved"] != true || out.Payload["scope"] != "visible_only" {
		t.Fatalf("hidden-sibling projection = %s %+v", out.Type, out.Payload)
	}
	if _, ok := out.Payload["unfulfilled_blockers"]; ok {
		t.Fatalf("unfulfilled_blockers leaked: %+v", out.Payload)
	}
	if strings.Contains(fmt.Sprint(out.Payload), hidden.ID) {
		t.Fatalf("hidden sibling %s leaked: %+v", hidden.ID, out.Payload)
	}

	// Visible open sibling: must not be promoted.
	out = gate.sanitizeEvent(base("ticket.all_dependencies_resolved", []string{openSib.ID, hidden.ID}, nil))
	if out.Type != "ticket.dependency_resolved" || out.Payload["all_resolved"] != false {
		t.Fatalf("visible open sibling was promoted: %s %+v", out.Type, out.Payload)
	}

	// Legacy pre-snapshot event: normalized, never promoted, no hidden sibling leaked.
	out = gate.sanitizeEvent(base("ticket.all_dependencies_resolved", nil, nil))
	if out.Type != "ticket.dependency_resolved" || out.Payload["snapshot_unavailable"] != true || out.Payload["scope"] != "visible_only" {
		t.Fatalf("legacy projection = %s %+v", out.Type, out.Payload)
	}
	if _, ok := out.Payload["all_resolved"]; ok {
		t.Fatalf("legacy all_resolved must be omitted: %+v", out.Payload)
	}
}

// TestDependencyFulfillmentWireRedaction checks the bytes a restricted viewer receives on
// /v1/events (live and ?type=-filtered replay) and /v1/attention when a hidden sibling is still open.
func TestDependencyFulfillmentWireRedaction(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	blocker, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "wire visible blocker", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket blocker: %v", err)
	}
	hidden, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "wire hidden sibling", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket hidden: %v", err)
	}
	dep, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "wire dependent", Kind: "task", Actor: "test", DependsOn: []string{blocker.ID, hidden.ID}})
	if err != nil {
		t.Fatalf("CreateTicket dep: %v", err)
	}
	resolved := "resolved"
	if _, err := h.UpdateTicket(blocker.ID, hub.UpdateTicketInput{Status: &resolved, Actor: "test"}); err != nil {
		t.Fatalf("resolve blocker: %v", err)
	}

	alphaReplay := collectUntil(t, openEventStream(t, ts, "tok-alpha", "since=0&type=ticket.all_dependencies_resolved"), `"type":"ticket.all_dependencies_resolved"`)
	if anyContains(alphaReplay, hidden.ID) || anyContains(alphaReplay, "unfulfilled_blockers") {
		t.Fatalf("restricted replay leaked hidden sibling or snapshot: %+v", alphaReplay)
	}
	if !anyContains(alphaReplay, dep.ID) || !anyContains(alphaReplay, "all_dependencies_resolved") {
		t.Fatalf("restricted replay should deliver all_dependencies_resolved for %s over visible blockers: %+v", dep.ID, alphaReplay)
	}

	code, body := getReadSurface(t, ts, "tok-alpha", "/v1/attention?for=alpha")
	if code != http.StatusOK {
		t.Fatalf("alpha attention = %d: %s", code, body)
	}
	if strings.Contains(body, hidden.ID) || strings.Contains(body, "unfulfilled_blockers") {
		t.Fatalf("attention leaked hidden blocker or snapshot: %s", body)
	}
}

// TestDependencyFulfillmentLiveWire checks live /v1/events and /v1/attention for a restricted viewer:
// a hidden blocker's fulfillment is suppressed, a visible blocker with a hidden open sibling is
// projected to all_dependencies_resolved, and neither the snapshot nor hidden IDs reach the wire.
func TestDependencyFulfillmentLiveWire(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	blocker, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "live visible blocker", Kind: "task", Actor: "test"})
	hiddenSib, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "live hidden sibling", Kind: "task", Actor: "test"})
	hiddenBlocker, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "live hidden blocker", Kind: "task", Actor: "test"})
	dep1, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "live dependent one", Kind: "task", Actor: "project:alpha/agent", DependsOn: []string{blocker.ID, hiddenSib.ID}})
	dep2, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "live dependent two", Kind: "task", Actor: "test", DependsOn: []string{hiddenBlocker.ID}})
	stream := openEventStream(t, ts, "tok-alpha", "")

	resolved := "resolved"
	if _, err := h.UpdateTicket(hiddenBlocker.ID, hub.UpdateTicketInput{Status: &resolved, Actor: "test"}); err != nil {
		t.Fatalf("resolve hidden blocker: %v", err)
	}
	if _, err := h.UpdateTicket(blocker.ID, hub.UpdateTicketInput{Status: &resolved, Actor: "test"}); err != nil {
		t.Fatalf("resolve blocker: %v", err)
	}
	got := collectUntil(t, stream, dep1.ID)
	if anyContains(got, hiddenBlocker.ID) || anyContains(got, hiddenSib.ID) || anyContains(got, dep2.ID) {
		t.Fatalf("live stream leaked hidden blocker, hidden sibling, or suppressed dependent: %+v", got)
	}
	if anyContains(got, "unfulfilled_blockers") {
		t.Fatalf("live stream exposed unfulfilled_blockers: %+v", got)
	}
	var projected bool
	for _, m := range got {
		if strings.Contains(m.data, dep1.ID) && strings.Contains(m.data, `"type":"ticket.all_dependencies_resolved"`) && strings.Contains(m.data, `"all_resolved":true`) {
			projected = true
		}
	}
	if !projected {
		t.Fatalf("live dependent did not receive projected all_dependencies_resolved: %+v", got)
	}

	code, body := getReadSurface(t, ts, "tok-alpha", "/v1/attention?for=alpha")
	if code != http.StatusOK {
		t.Fatalf("alpha attention = %d: %s", code, body)
	}
	if strings.Contains(body, hiddenSib.ID) || strings.Contains(body, hiddenBlocker.ID) || strings.Contains(body, "unfulfilled_blockers") {
		t.Fatalf("attention leaked hidden blocker or snapshot: %s", body)
	}
}

// TestDependencyLegacyReplayUnderTypeFilter checks that a persisted pre-snapshot
// all_dependencies_resolved is never promoted on a ?type= replay and that its normalized form omits
// the hidden sibling and the all_resolved flag.
func TestDependencyLegacyReplayUnderTypeFilter(t *testing.T) {
	t.Parallel()
	ts, _, h, idx := newPolicyTestServerIndexed(t, false)
	blocker, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "legacy blocker", Kind: "task", Actor: "test"})
	openSib, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "legacy open sibling", Kind: "task", Actor: "test"})
	hidden, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "legacy hidden sibling", Kind: "task", Actor: "test"})
	dep, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "legacy dependent", Kind: "task", Actor: "test", DependsOn: []string{blocker.ID, openSib.ID, hidden.ID}})
	if _, err := idx.AppendEvent(model.Event{
		Type: "ticket.all_dependencies_resolved", Project: "alpha", TicketID: dep.ID,
		Payload: map[string]any{"blocker_id": blocker.ID, "blocker_display_id": blocker.DisplayID(), "blocker_status": "resolved", "all_resolved": true},
	}); err != nil {
		t.Fatalf("AppendEvent legacy: %v", err)
	}
	resolved := "resolved"
	if _, err := h.UpdateTicket(openSib.ID, hub.UpdateTicketInput{Status: &resolved, Actor: "test"}); err != nil {
		t.Fatalf("resolve open sibling: %v", err)
	}

	legacy := collectUntil(t, openEventStream(t, ts, "tok-alpha", "since=0"), `"snapshot_unavailable":true`)
	for _, m := range legacy {
		if strings.Contains(m.data, "snapshot_unavailable") && strings.Contains(m.data, "all_resolved") {
			t.Fatalf("legacy normalized event carried all_resolved: %s", m.data)
		}
		if strings.Contains(m.data, dep.ID) && strings.Contains(m.data, `"type":"ticket.all_dependencies_resolved"`) {
			t.Fatalf("legacy event was promoted to all_dependencies_resolved: %s", m.data)
		}
	}
	if anyContains(legacy, hidden.ID) || anyContains(legacy, "unfulfilled_blockers") {
		t.Fatalf("legacy replay leaked hidden sibling or snapshot: %+v", legacy)
	}
	typed := collectUntil(t, openEventStream(t, ts, "tok-alpha", "since=0&type=ticket.dependency_resolved"), `"snapshot_unavailable":true`)
	if anyContains(typed, hidden.ID) || anyContains(typed, "unfulfilled_blockers") {
		t.Fatalf("type-filtered legacy replay leaked hidden sibling or snapshot: %+v", typed)
	}
}

// TestDependencyEventsRedactUndiscoverableSubscribers checks that a status change's
// lifecycle_subscribers list never names a project the restricted viewer cannot discover.
func TestDependencyEventsRedactUndiscoverableSubscribers(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	blocker, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "subscribed blocker", Kind: "task", Actor: "test"})
	if _, _, err := h.SetLifecycleSubscription(blocker.ID, "beta", []string{"started"}, "project:beta/agent"); err != nil {
		t.Fatalf("SetLifecycleSubscription: %v", err)
	}
	inProgress := "in_progress"
	if _, err := h.UpdateTicket(blocker.ID, hub.UpdateTicketInput{Status: &inProgress, Actor: "test"}); err != nil {
		t.Fatalf("UpdateTicket: %v", err)
	}
	got := collectUntil(t, openEventStream(t, ts, "tok-alpha", "since=0&type=ticket.status_changed"), `"to":"in_progress"`)
	if anyContains(got, "beta") {
		t.Fatalf("status_changed leaked undiscoverable co-subscriber: %+v", got)
	}
}

// TestDependencyMalformedEventsAgreeAcrossEventsAndAttention checks that a dependency event with a
// readable blocker_id but a missing blocker_display_id or blocker_status is withheld from /v1/events
// and cannot advance or create a /v1/attention item for the same viewer.
func TestDependencyMalformedEventsAgreeAcrossEventsAndAttention(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	blocker, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "malformed visible blocker", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket blocker: %v", err)
	}
	dep, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "malformed dependent", Kind: "task", Actor: "test", DependsOn: []string{blocker.ID}})
	if err != nil {
		t.Fatalf("CreateTicket dep: %v", err)
	}
	_, before := getReadSurface(t, ts, "tok-alpha", "/v1/attention?for=alpha")
	for _, payload := range []map[string]any{
		{"blocker_id": blocker.ID, "blocker_status": "open"},
		{"blocker_id": blocker.ID, "blocker_display_id": blocker.DisplayID()},
	} {
		if _, err := h.Index().AppendEvent(model.Event{Type: "ticket.dependency_unfulfilled", Project: "alpha", TicketID: dep.ID, Payload: payload}); err != nil {
			t.Fatalf("AppendEvent: %v", err)
		}
	}
	_, after := getReadSurface(t, ts, "tok-alpha", "/v1/attention?for=alpha")
	if after != before {
		t.Fatalf("malformed dependency events changed attention:\nbefore=%s\nafter=%s", before, after)
	}
	// A well-formed sentinel marks the end of the replay: nothing before it may be a dependency event.
	if _, err := h.Index().AppendEvent(model.Event{Type: "ticket.dependency_unfulfilled", Project: "alpha", TicketID: dep.ID, Payload: map[string]any{"blocker_id": blocker.ID, "blocker_display_id": blocker.DisplayID(), "blocker_status": "sentinel"}}); err != nil {
		t.Fatalf("AppendEvent sentinel: %v", err)
	}
	events := collectUntil(t, openEventStream(t, ts, "tok-alpha", "since=0&type=ticket.dependency_unfulfilled"), `"blocker_status":"sentinel"`)
	for _, m := range events {
		if strings.Contains(m.data, `"blocker_status":"sentinel"`) {
			break
		}
		if strings.Contains(m.data, "dependency_unfulfilled") {
			t.Fatalf("malformed dependency event leaked on /v1/events: %+v", events)
		}
	}
}

// TestTicketSubscriptionsGetPutDeleteNoDependency checks subscription lifecycle and that no
// dependency edge is created as a side effect.
func TestTicketSubscriptionsGetPutDeleteNoDependency(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	tk, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "subscribed", Kind: "task", Actor: "test"})
	put := func(token, body string) (int, []byte) {
		req, _ := http.NewRequest(http.MethodPut, ts.URL+"/v1/tickets/"+tk.ID+"/subscriptions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Actor", "project:alpha/agent")
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("PUT: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}
	if code, raw := put("tok-alpha", `{"transitions":["fulfilled"]}`); code != http.StatusOK {
		t.Fatalf("PUT status = %d (%s)", code, raw)
	}
	if code, raw := put("tok-alpha", `{"transitions":[]}`); code != http.StatusBadRequest {
		t.Fatalf("empty transitions status = %d (%s)", code, raw)
	}
	if code, raw := put("tok-alpha", `{"transitions":["fulfilled"],"project":"beta"}`); code != http.StatusForbidden {
		t.Fatalf("out-of-scope project status = %d (%s)", code, raw)
	}
	_, subs, err := h.ListLifecycleSubscriptions(tk.ID)
	if err != nil || len(subs) != 1 {
		t.Fatalf("subscriptions = %+v err=%v, want 1", subs, err)
	}
	deps, _ := h.DependencyEdgesForTickets([]string{tk.ID})
	if len(deps) != 0 {
		t.Fatalf("subscribing created dependency edges: %+v", deps)
	}
	req, _ := http.NewRequest(http.MethodDelete, ts.URL+"/v1/tickets/"+tk.ID+"/subscriptions?project=alpha", nil)
	req.Header.Set("Authorization", "Bearer tok-alpha")
	req.Header.Set("X-Actor", "project:alpha/agent")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("DELETE: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("DELETE status = %d", resp.StatusCode)
	}
	_, subs, _ = h.ListLifecycleSubscriptions(tk.ID)
	if len(subs) != 0 {
		t.Fatalf("subscription not removed: %+v", subs)
	}
}

// TestSubscriptionReplacementDoesNotSurfaceOldTransition checks that replacing a subscription's
// transitions does not retroactively surface an earlier event, and that a matching subscription
// still does.
func TestSubscriptionReplacementDoesNotSurfaceOldTransition(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	resolved, inProgress := "resolved", "in_progress"
	tk, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "subscribed", Kind: "task", Actor: "test"})
	if _, err := h.UpdateTicket(tk.ID, hub.UpdateTicketInput{Status: &resolved, Actor: "project:beta/agent"}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	put := func(body string) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPut, ts.URL+"/v1/tickets/"+tk.ID+"/subscriptions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok-alpha")
		req.Header.Set("X-Actor", "project:alpha/agent")
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("PUT: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT %s status = %d", body, resp.StatusCode)
		}
	}
	put(`{"transitions":["paused"]}`)
	if _, err := h.UpdateTicket(tk.ID, hub.UpdateTicketInput{Status: &inProgress, Actor: "project:beta/agent"}); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	put(`{"transitions":["reopened"]}`)

	code, body := getReadSurface(t, ts, "tok-alpha", "/v1/attention?for=alpha")
	if code != http.StatusOK {
		t.Fatalf("attention = %d: %s", code, body)
	}
	var items []model.AttentionItem
	if err := json.Unmarshal([]byte(body), &items); err != nil {
		var wrap struct {
			Items []model.AttentionItem `json:"items"`
		}
		if err2 := json.Unmarshal([]byte(body), &wrap); err2 != nil {
			t.Fatalf("decode attention: %v / %v", err, err2)
		}
		items = wrap.Items
	}
	for _, it := range items {
		if it.TicketID == tk.ID && it.Reason == "lifecycle_transition" {
			t.Fatalf("replaced subscription surfaced old transition: %s", body)
		}
	}
}

// graphTestGet fetches a graph read as token and returns the status, the decoded graph, and the raw body.
func graphTestGet(t *testing.T, ts *httptest.Server, token, path string) (int, model.TicketGraph, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	var g model.TicketGraph
	_ = json.Unmarshal(buf.Bytes(), &g)
	return resp.StatusCode, g, buf.Bytes()
}

// TestTicketGraphHiddenLinksLeaveCallerProjectionIdentical checks that hidden prerequisites added
// beyond the node budget leave the caller's graph byte-identical and never set traversal_limit.
func TestTicketGraphHiddenLinksLeaveCallerProjectionIdentical(t *testing.T) {
	origBudget := graphMaxUpstreamNodes
	graphMaxUpstreamNodes = 20
	t.Cleanup(func() { graphMaxUpstreamNodes = origBudget })

	ts, _, h := newPolicyTestServer(t, false)
	wontfix := "wontfix"
	leaf, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "declined leaf", Kind: "task", Actor: "test"})
	if _, err := h.UpdateTicket(leaf.ID, hub.UpdateTicketInput{Status: &wontfix, Actor: "test"}); err != nil {
		t.Fatalf("decline leaf: %v", err)
	}
	mid, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "mid", Kind: "task", Actor: "test", DependsOn: []string{leaf.ID}})
	root, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "root", Kind: "task", Actor: "test", DependsOn: []string{mid.ID}})
	if err != nil {
		t.Fatalf("CreateTicket root: %v", err)
	}
	path := "/v1/tickets/" + root.ID + "/graph"
	code, _, before := graphTestGet(t, ts, "tok-alpha", path)
	if code != http.StatusOK {
		t.Fatalf("graph before status = %d (%s)", code, before)
	}
	var hidden []string
	for i := 0; i < 30; i++ {
		hp, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "hidden", Kind: "task", Actor: "test"})
		hidden = append(hidden, hp.ID)
	}
	if _, err := h.UpdateTicket(mid.ID, hub.UpdateTicketInput{AddDependsOn: hidden, Actor: "test"}); err != nil {
		t.Fatalf("add hidden links: %v", err)
	}
	code, g, after := graphTestGet(t, ts, "tok-alpha", path)
	if code != http.StatusOK {
		t.Fatalf("graph after status = %d (%s)", code, after)
	}
	if !bytes.Equal(before, after) {
		t.Fatalf("hidden links changed the caller's projection:\nbefore: %s\nafter:  %s", before, after)
	}
	if slices.Contains(g.IncompleteReasons, "traversal_limit") || !g.UpstreamScanComplete {
		t.Fatalf("hidden links degraded the scan: reasons=%v upstream_scan_complete=%v", g.IncompleteReasons, g.UpstreamScanComplete)
	}
}

// TestTicketGraphVisibleOnlyDirectNeighborsAndHiddenNotDisclosed checks that a hidden prerequisite
// is neither returned as a node nor counted, and that a visible-only graph stays honest about gaps.
func TestTicketGraphVisibleOnlyDirectNeighborsAndHiddenNotDisclosed(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	visible, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "visible prereq", Kind: "task", Actor: "test"})
	hidden, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "hidden prereq", Kind: "task", Actor: "test"})
	root, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "root", Kind: "task", Actor: "test", DependsOn: []string{visible.ID, hidden.ID}})
	if err != nil {
		t.Fatalf("CreateTicket root: %v", err)
	}
	code, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+root.ID+"/graph")
	if code != http.StatusOK {
		t.Fatalf("graph status = %d (%s)", code, raw)
	}
	if g.RootID != root.ID || g.Scope != "visible_only" {
		t.Fatalf("graph root/scope = %q/%q", g.RootID, g.Scope)
	}
	if bytes.Contains(raw, []byte(hidden.ID)) {
		t.Fatalf("hidden prerequisite %s disclosed: %s", hidden.ID, raw)
	}
	if len(g.Nodes) != 2 || len(g.Edges) != 1 {
		t.Fatalf("nodes=%d edges=%d, want 2 and 1 visible direct links: %s", len(g.Nodes), len(g.Edges), raw)
	}
	var rootNode *model.GraphNode
	for i := range g.Nodes {
		if g.Nodes[i].IsRoot {
			rootNode = &g.Nodes[i]
		}
	}
	if rootNode == nil || rootNode.UpstreamCount != 1 {
		t.Fatalf("root upstream count must count visible prerequisites only: %+v", rootNode)
	}
	if g.Complete {
		t.Fatalf("graph with hidden neighbor reported complete: %+v", g)
	}
}

// TestTicketGraphEdgeAttributionWithheldWhenPrincipalHidden checks all-or-nothing withheld attribution.
func TestTicketGraphEdgeAttributionWithheldWhenPrincipalHidden(t *testing.T) {
	t.Parallel()
	ts, _, _ := newPolicyTestServer(t, false)
	// Declarations are recorded only by the HTTP create path, so file the edge over HTTP.
	_, preBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", "tok-alpha", "project:alpha/agent", "", map[string]any{"project": "alpha", "kind": "task", "title": "pre"})
	var pre model.Ticket
	_ = json.Unmarshal(preBody, &pre)
	_, rootBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", "tok-alpha", "project:alpha/agent", "", map[string]any{"project": "alpha", "kind": "task", "title": "root", "depends_on": []string{pre.ID}})
	var root model.Ticket
	_ = json.Unmarshal(rootBody, &root)
	code, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+root.ID+"/graph")
	if code != http.StatusOK || len(g.Edges) != 1 {
		t.Fatalf("graph status=%d edges=%d (%s)", code, len(g.Edges), raw)
	}
	att := g.Edges[0].Attribution
	if att.State != model.AttributionRecorded {
		t.Fatalf("attribution state = %q, want recorded for a readable principal", att.State)
	}
	if att.Principal != "project:alpha" || att.Actor != "project:alpha/agent" || att.Project != "alpha" {
		t.Fatalf("recorded attribution fields = %+v", att)
	}
}

// TestTicketGraphBoundsAndPagination checks invalid query params and cursor paging.
func TestTicketGraphBoundsAndPagination(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	var pre []string
	for i := 0; i < 3; i++ {
		p, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "pre", Kind: "task", Actor: "test"})
		pre = append(pre, p.ID)
	}
	root, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "root", Kind: "task", Actor: "test", DependsOn: pre})
	base := "/v1/tickets/" + root.ID + "/graph"
	for _, q := range []string{"?direction=sideways", "?limit=0", "?limit=101", "?limit=x", "?cursor=bogus"} {
		if code, _, _ := graphTestGet(t, ts, "tok-alpha", base+q); code != http.StatusBadRequest {
			t.Fatalf("%s status = %d, want 400", q, code)
		}
	}
	code, g, raw := graphTestGet(t, ts, "tok-alpha", base+"?limit=2")
	if code != http.StatusOK || !g.Pagination.HasMore || g.Pagination.NextCursor == "" || g.Complete {
		t.Fatalf("page1 status=%d pagination=%+v (%s)", code, g.Pagination, raw)
	}
	_, g2, _ := graphTestGet(t, ts, "tok-alpha", base+"?limit=2&cursor="+g.Pagination.NextCursor)
	if len(g2.Edges) != 1 || g2.Pagination.HasMore {
		t.Fatalf("page2 edges=%d pagination=%+v", len(g2.Edges), g2.Pagination)
	}
}

// TestTicketGraphHiddenRootUniform404 checks a hidden root answers exactly like a missing ticket.
func TestTicketGraphHiddenRootUniform404(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	hidden, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "hidden", Kind: "task", Actor: "test"})
	codeHidden, _, _ := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+hidden.ID+"/graph")
	codeMissing, _, _ := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/ALPHA-999/graph")
	if codeHidden != http.StatusNotFound || codeMissing != http.StatusNotFound {
		t.Fatalf("hidden=%d missing=%d, want both 404", codeHidden, codeMissing)
	}
}

// TestTicketGraphNodeBudgetBoundsDeclinedScan checks that the 500-node upstream budget bounds the
// admitted nodes and the declined output, not just the recursion, and says so honestly.
func TestTicketGraphNodeBudgetBoundsDeclinedScan(t *testing.T) {
	origBudget := graphMaxUpstreamNodes
	graphMaxUpstreamNodes = 20
	t.Cleanup(func() { graphMaxUpstreamNodes = origBudget })

	ts, _, h := newPolicyTestServer(t, false)
	wontfix := "wontfix"
	var pre []string
	for i := 0; i < 30; i++ {
		p, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "declined pre", Kind: "task", Actor: "test"})
		if _, err := h.UpdateTicket(p.ID, hub.UpdateTicketInput{Status: &wontfix, Actor: "test"}); err != nil {
			t.Fatalf("decline %d: %v", i, err)
		}
		pre = append(pre, p.ID)
	}
	root, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "root", Kind: "task", Actor: "test", DependsOn: pre})
	if err != nil {
		t.Fatalf("CreateTicket root: %v", err)
	}
	code, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+root.ID+"/graph")
	if code != http.StatusOK {
		t.Fatalf("graph status = %d", code)
	}
	if len(g.DeclinedPrerequisites) > graphMaxUpstreamNodes-1 {
		t.Fatalf("declined list has %d entries, want at most %d admitted", len(g.DeclinedPrerequisites), graphMaxUpstreamNodes-1)
	}
	if g.Complete || !slices.Contains(g.IncompleteReasons, "traversal_limit") {
		t.Fatalf("budget overflow not reported: complete=%v reasons=%v (%d bytes)", g.Complete, g.IncompleteReasons, len(raw))
	}
}

// TestTicketGraphShortestDepthNotHiddenByLongBranch checks that a prerequisite two hops from the
// root is reported even when a 32-hop branch also reaches the intermediate node.
func TestTicketGraphShortestDepthNotHiddenByLongBranch(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	wontfix := "wontfix"
	p, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "declined P", Kind: "task", Actor: "test"})
	if _, err := h.UpdateTicket(p.ID, hub.UpdateTicketInput{Status: &wontfix, Actor: "test"}); err != nil {
		t.Fatalf("decline P: %v", err)
	}
	x, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "X", Kind: "task", Actor: "test", DependsOn: []string{p.ID}})
	prev := x.ID
	for i := 0; i < 31; i++ {
		a, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "chain", Kind: "task", Actor: "test", DependsOn: []string{prev}})
		prev = a.ID
	}
	root, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "root", Kind: "task", Actor: "test", DependsOn: []string{prev, x.ID}})
	code, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+root.ID+"/graph")
	if code != http.StatusOK {
		t.Fatalf("graph status = %d (%s)", code, raw)
	}
	found := false
	for _, d := range g.DeclinedPrerequisites {
		if d.ID == p.ID {
			found = true
			if d.Depth != 2 {
				t.Fatalf("declined depth = %d, want shortest depth 2", d.Depth)
			}
		}
	}
	if !found {
		t.Fatalf("declined prerequisite %s at depth 2 hidden by long branch: %s", p.ID, raw)
	}
}

// TestTicketGraphStopsAtFulfilledBoundaryAndReappearsOnReopen checks that a declined prerequisite
// behind a fulfilled ticket is not propagated, reappears when that ticket reopens, and is still
// reported when the fulfilled ticket itself is the root.
func TestTicketGraphStopsAtFulfilledBoundaryAndReappearsOnReopen(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	wontfix, resolved, open := "wontfix", "resolved", "open"
	d, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "declined D", Kind: "task", Actor: "test"})
	if _, err := h.UpdateTicket(d.ID, hub.UpdateTicketInput{Status: &wontfix, Actor: "test"}); err != nil {
		t.Fatalf("decline D: %v", err)
	}
	f, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "fulfilled F", Kind: "task", Actor: "test", DependsOn: []string{d.ID}})
	if _, err := h.UpdateTicket(f.ID, hub.UpdateTicketInput{Status: &resolved, Actor: "test"}); err != nil {
		t.Fatalf("resolve F: %v", err)
	}
	root, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "root", Kind: "task", Actor: "test", DependsOn: []string{f.ID}})

	_, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+root.ID+"/graph")
	if len(g.DeclinedPrerequisites) != 0 {
		t.Fatalf("declined behind fulfilled boundary propagated: %s", raw)
	}
	_, fg, _ := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+f.ID+"/graph")
	if len(fg.DeclinedPrerequisites) != 1 || fg.DeclinedPrerequisites[0].ID != d.ID {
		t.Fatalf("fulfilled root lost its own declined prerequisite: %+v", fg.DeclinedPrerequisites)
	}

	if _, err := h.UpdateTicket(f.ID, hub.UpdateTicketInput{Status: &open, Actor: "test"}); err != nil {
		t.Fatalf("reopen F: %v", err)
	}
	_, g, raw = graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+root.ID+"/graph")
	if len(g.DeclinedPrerequisites) != 1 || g.DeclinedPrerequisites[0].ID != d.ID || g.DeclinedPrerequisites[0].Depth != 2 {
		t.Fatalf("declined did not reappear on reopen: %s", raw)
	}
}

// TestTicketGraphDepthBoundReportsTraversalLimit checks that a visible prerequisite beyond the
// 32-hop bound is never listed and marks the upstream scan incomplete.
func TestTicketGraphDepthBoundReportsTraversalLimit(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	wontfix := "wontfix"
	bottom, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "bottom", Kind: "task", Actor: "test"})
	if _, err := h.UpdateTicket(bottom.ID, hub.UpdateTicketInput{Status: &wontfix, Actor: "test"}); err != nil {
		t.Fatalf("decline bottom: %v", err)
	}
	prev := bottom.ID
	for i := 0; i < 33; i++ {
		a, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "chain", Kind: "task", Actor: "test", DependsOn: []string{prev}})
		prev = a.ID
	}
	root, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "root", Kind: "task", Actor: "test", DependsOn: []string{prev}})
	code, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+root.ID+"/graph")
	if code != http.StatusOK {
		t.Fatalf("graph status = %d (%s)", code, raw)
	}
	if slices.ContainsFunc(g.DeclinedPrerequisites, func(d model.GraphDeclinedPrerequisite) bool { return d.ID == bottom.ID }) {
		t.Fatalf("prerequisite beyond depth bound listed: %s", raw)
	}
	if g.Complete || !slices.Contains(g.IncompleteReasons, "traversal_limit") {
		t.Fatalf("depth bound not reported: complete=%v reasons=%v", g.Complete, g.IncompleteReasons)
	}
}

// TestTicketGraphContinuationPageIsIncomplete checks that a continuation page whose final neighbor
// is served after earlier neighbors were omitted never reports itself as complete.
func TestTicketGraphContinuationPageIsIncomplete(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	root, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "root", Kind: "task", Actor: "test"})
	for i := 0; i < 2; i++ {
		if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "leaf", Kind: "task", Actor: "test", DependsOn: []string{root.ID}}); err != nil {
			t.Fatalf("create leaf: %v", err)
		}
	}
	base := "/v1/tickets/" + root.ID + "/graph?direction=downstream&limit=1"
	_, g1, raw := graphTestGet(t, ts, "tok-alpha", base)
	if !g1.Pagination.HasMore || g1.Pagination.NextCursor == "" {
		t.Fatalf("page1 pagination = %+v (%s)", g1.Pagination, raw)
	}
	code, g2, raw := graphTestGet(t, ts, "tok-alpha", base+"&cursor="+g1.Pagination.NextCursor)
	if code != http.StatusOK || g2.Pagination.HasMore || len(g2.Nodes) == 0 {
		t.Fatalf("page2 status=%d pagination=%+v (%s)", code, g2.Pagination, raw)
	}
	if g2.Complete || !slices.Contains(g2.IncompleteReasons, "paginated") {
		t.Fatalf("final continuation page reported complete: complete=%v reasons=%v", g2.Complete, g2.IncompleteReasons)
	}
}

// TestTicketGraphHiddenOnlyPrerequisitesDoNotChangeVisibleProjection checks that a flood of hidden
// prerequisites neither sets traversal_limit nor changes the visible declined projection or completeness.
func TestTicketGraphHiddenOnlyPrerequisitesDoNotChangeVisibleProjection(t *testing.T) {
	origBudget := graphMaxUpstreamNodes
	graphMaxUpstreamNodes = 20
	t.Cleanup(func() { graphMaxUpstreamNodes = origBudget })

	ts, _, h := newPolicyTestServer(t, false)
	wontfix := "wontfix"
	vis, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "visible declined", Kind: "task", Actor: "test"})
	if _, err := h.UpdateTicket(vis.ID, hub.UpdateTicketInput{Status: &wontfix, Actor: "test"}); err != nil {
		t.Fatalf("decline visible: %v", err)
	}
	deps := []string{vis.ID}
	for i := 0; i < 30; i++ {
		hp, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "hidden declined", Kind: "task", Actor: "test"})
		if _, err := h.UpdateTicket(hp.ID, hub.UpdateTicketInput{Status: &wontfix, Actor: "test"}); err != nil {
			t.Fatalf("decline hidden %d: %v", i, err)
		}
		deps = append(deps, hp.ID)
	}
	root, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "root", Kind: "task", Actor: "test", DependsOn: deps})
	if err != nil {
		t.Fatalf("CreateTicket root: %v", err)
	}
	code, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+root.ID+"/graph")
	if code != http.StatusOK {
		t.Fatalf("graph status = %d (%s)", code, raw)
	}
	if slices.Contains(g.IncompleteReasons, "traversal_limit") {
		t.Fatalf("hidden-only prerequisites set traversal_limit: %v", g.IncompleteReasons)
	}
	if len(g.DeclinedPrerequisites) != 1 || g.DeclinedPrerequisites[0].ID != vis.ID {
		t.Fatalf("declined projection = %+v, want only %s", g.DeclinedPrerequisites, vis.ID)
	}
	if bytes.Contains(raw, []byte("beta")) {
		t.Fatalf("hidden project leaked: %s", raw)
	}
}

func TestTicketGraphUpstreamScanRowBound(t *testing.T) {
	orig := graphMaxScannedEdges
	graphMaxScannedEdges = 5
	t.Cleanup(func() { graphMaxScannedEdges = orig })

	ts, _, h := newPolicyTestServer(t, false)
	var deps []string
	for i := 0; i < 8; i++ {
		p, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: fmt.Sprintf("dep %d", i), Kind: "task", Actor: "test"})
		if err != nil {
			t.Fatalf("CreateTicket dep %d: %v", i, err)
		}
		deps = append(deps, p.ID)
	}
	root, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "root", Kind: "task", Actor: "test", DependsOn: deps})
	if err != nil {
		t.Fatalf("CreateTicket root: %v", err)
	}
	code, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+root.ID+"/graph")
	if code != http.StatusOK {
		t.Fatalf("graph status = %d (%s)", code, raw)
	}
	if g.UpstreamScanComplete {
		t.Fatalf("expected upstream_scan_complete=false when scanned rows exceed graphMaxScannedEdges")
	}
	if !slices.Contains(g.IncompleteReasons, "traversal_limit") {
		t.Fatalf("expected traversal_limit in incomplete_reasons, got %v", g.IncompleteReasons)
	}
	if g.Complete {
		t.Fatalf("expected complete=false when upstream scan is bounded")
	}
}

func TestPolicyExplainDesignApprovedOnlyFromCanonicalJudgment(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	ticket, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project:    "beta",
		Actor:      "poller",
		Ref:        model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#52"},
		Kind:       "feature",
		Title:      "add export",
		Context:    map[string]string{"author": "someone"},
		Provenance: "github:issue",
		Trust:      model.TrustUntrusted,
		CreatedAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	id := ticket.ID

	// A query cannot forge a design approval on a ticket-backed explain.
	forged := explainDecision(t, ts, "action=gate:design&ticket="+id+"&design_approved=true")
	if forged.Resource.DesignApproved || forged.Decision.Allowed {
		t.Fatalf("query design_approved must not forge an approval, got %+v", forged)
	}

	// A pending design request does not grant anything.
	rec, err := h.Store().CreateJudgmentRequest(id, model.JudgmentRequest{
		Action: model.JudgmentActionDesign, Requester: "someone", Summary: "design export", RequestedAt: time.Now().UTC(),
	}, nil)
	if err != nil {
		t.Fatalf("CreateJudgmentRequest: %v", err)
	}
	pending := explainDecision(t, ts, "action=gate:design&ticket="+id)
	if pending.Resource.DesignApproved || pending.Decision.Allowed {
		t.Fatalf("pending design judgment must not grant gate:design, got %+v", pending)
	}

	// A canonical approved design judgment grants gate:design only.
	if _, err := h.Store().UpdateJudgmentRequest(id, rec.ID, func(r *model.JudgmentRequest, _ []model.JudgmentRequest) error {
		r.Status = model.JudgmentStatusApproved
		r.DecidedBy = "human"
		r.DecidedAt = time.Now().UTC()
		return nil
	}); err != nil {
		t.Fatalf("UpdateJudgmentRequest: %v", err)
	}
	approved := explainDecision(t, ts, "action=gate:design&ticket="+id)
	if !approved.Resource.DesignApproved || !approved.Decision.Allowed || approved.Decision.MatchedRules[0].ID != "human-approved:design" {
		t.Fatalf("canonical approved design judgment should grant gate:design, got %+v", approved)
	}
	// Query false cannot hide the canonical approval.
	hidden := explainDecision(t, ts, "action=gate:design&ticket="+id+"&design_approved=false")
	if !hidden.Resource.DesignApproved || !hidden.Decision.Allowed {
		t.Fatalf("query design_approved=false must not override the canonical approval, got %+v", hidden)
	}
	// Build authority is never granted by design approval.
	build := explainDecision(t, ts, "action=gate:build&ticket="+id)
	if build.Decision.Allowed || build.Decision.MatchedRules[0].ID == "human-approved:design" {
		t.Fatalf("design approval must not grant gate:build, got %+v", build)
	}

	// Hypothetical requests without a ticket honor design_approved.
	hypo := explainDecision(t, ts, "action=gate:design&project=beta&kind=feature&provenance=github:issue&trust=untrusted&design_approved=true")
	if !hypo.Resource.DesignApproved || !hypo.Decision.Allowed {
		t.Fatalf("hypothetical design_approved=true should allow gate:design, got %+v", hypo)
	}
	hypoNo := explainDecision(t, ts, "action=gate:design&project=beta&kind=feature&provenance=github:issue&trust=untrusted")
	if hypoNo.Resource.DesignApproved || hypoNo.Decision.Allowed {
		t.Fatalf("hypothetical without design_approved must not allow, got %+v", hypoNo)
	}
}

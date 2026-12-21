package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// proxyTestOpts configures newProxyTestServer.
type proxyTestOpts struct {
	tokens    []config.TokenEntry
	rules     []model.PolicyRule
	trust     bool
	webAuth   bool
	webUIOff  bool
	extraConf func(*config.Config)
}

// newProxyTestServer starts a hub with the given tokens and policy rules. It adopts the
// projects alpha, beta, and gamma with the admin token.
func newProxyTestServer(t *testing.T, o proxyTestOpts) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	// The helper adopts the projects with its own admin token, added to every config.
	tokens := append([]config.TokenEntry{{Name: "admin", Value: "fb_admin"}}, o.tokens...)
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   tokens,
		Policy:   model.PolicyConfig{Rules: o.rules},
	}
	if o.webAuth {
		cfg.WebAuth = config.WebAuthConfig{Enabled: true, CookieName: "fb_session"}
	}
	if o.extraConf != nil {
		o.extraConf(cfg)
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
	srv, err := New(h, Options{DisableWebUI: o.webUIOff, TrustActorHeader: o.trust, HeartbeatInterval: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	const admin = "fb_admin"
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		code, raw := proxyDo(t, ts, http.MethodPost, ts.URL+"/v1/projects", admin, "project:"+slug+"/agent", "", nil, map[string]any{"slug": slug})
		if code != http.StatusCreated && code != http.StatusOK {
			t.Fatalf("adopt %s = %d: %s", slug, code, raw)
		}
	}
	return ts, admin
}

// proxyDo sends a request with the given identity headers and returns the status and body.
func proxyDo(t *testing.T, ts *httptest.Server, method, url, token, actor, scope string, headers map[string]string, body any) (int, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	if scope != "" {
		req.Header.Set("X-Scope-Project", scope)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// callerHeaders returns the X-Caller-Project header set for a workspace.
func callerHeaders(caller string) map[string]string {
	if caller == "" {
		return nil
	}
	return map[string]string{"X-Caller-Project": caller}
}

// fileTicket files a ticket in project as the proxy caller and returns the status and body.
func fileTicket(t *testing.T, ts *httptest.Server, token, caller, project string) (int, []byte) {
	t.Helper()
	return proxyDo(t, ts, http.MethodPost, ts.URL+"/v1/tickets", token, "", "", callerHeaders(caller), map[string]any{
		"project": project, "kind": "bug", "title": "proxy identity " + project,
	})
}

func TestProxyRequiresValidCallerProject(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{tokens: []config.TokenEntry{
		{Name: "proxy", Value: "fb_proxy", Kind: "proxy"},
	}})
	url := ts.URL + "/v1/tickets"
	cases := []struct {
		name, caller, actor string
		want                int
		code                string
	}{
		{"missing", "", "", http.StatusForbidden, "caller_project_required"},
		{"invalid", "Not Valid!", "", http.StatusForbidden, "invalid_caller_project"},
		{"actor mismatch", "alpha", "project:beta/agent", http.StatusForbidden, "project_out_of_scope"},
		{"actor match", "alpha", "project:alpha/agent", http.StatusOK, ""},
		{"unadopted slug", "unadopted", "", http.StatusOK, ""},
	}
	for _, c := range cases {
		code, raw := proxyDo(t, ts, http.MethodGet, url, "fb_proxy", c.actor, "", callerHeaders(c.caller), nil)
		if code != c.want {
			t.Errorf("%s: status = %d, want %d: %s", c.name, code, c.want, raw)
		}
		if c.code != "" && !strings.Contains(string(raw), c.code) {
			t.Errorf("%s: body %s does not name %q", c.name, raw, c.code)
		}
	}
}

func TestProxyCapRestrictsAssertedSlugs(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{tokens: []config.TokenEntry{
		{Name: "capped", Value: "fb_capped", Kind: "proxy", Projects: []string{"alpha"}},
	}})
	url := ts.URL + "/v1/tickets"
	if code, raw := proxyDo(t, ts, http.MethodGet, url, "fb_capped", "", "", callerHeaders("beta"), nil); code != http.StatusForbidden {
		t.Errorf("capped proxy asserting beta = %d, want 403: %s", code, raw)
	}
	if code, raw := proxyDo(t, ts, http.MethodGet, url, "fb_capped", "", "", callerHeaders("alpha"), nil); code != http.StatusOK {
		t.Errorf("capped proxy asserting alpha = %d, want 200: %s", code, raw)
	}
}

// TestProxyCrossProjectReadSearchAndFile covers the default reach of a proxy identity: a
// caller in alpha reads, searches, and files in beta, and the filed ticket records the
// caller's actor.
func TestProxyCrossProjectReadSearchAndFile(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{tokens: []config.TokenEntry{
		{Name: "proxy", Value: "fb_proxy", Kind: "proxy"},
	}})
	code, raw := fileTicket(t, ts, "fb_proxy", "alpha", "beta")
	if code != http.StatusCreated {
		t.Fatalf("cross-project file = %d, want 201: %s", code, raw)
	}
	var tk model.Ticket
	if err := json.Unmarshal(raw, &tk); err != nil {
		t.Fatalf("unmarshal ticket: %v", err)
	}
	if tk.Reporter != "project:alpha/agent" {
		t.Errorf("reporter = %q, want project:alpha/agent", tk.Reporter)
	}
	if code, raw := proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/tickets/"+tk.ID, "fb_proxy", "", "", callerHeaders("alpha"), nil); code != http.StatusOK {
		t.Errorf("cross-project read = %d, want 200: %s", code, raw)
	}
	if code, raw := proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/search?q=identity", "fb_proxy", "", "", callerHeaders("alpha"), nil); code != http.StatusOK || !strings.Contains(string(raw), tk.ID) {
		t.Errorf("cross-project search = %d, want 200 containing %s: %s", code, tk.ID, raw)
	}
}

// TestProxyForbidRuleIsCallerSpecific: a forbid naming project:alpha denies alpha's filing
// into beta, while gamma on the same token is unaffected.
func TestProxyForbidRuleIsCallerSpecific(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{
		tokens: []config.TokenEntry{{Name: "proxy", Value: "fb_proxy", Kind: "proxy"}},
		rules: []model.PolicyRule{{
			ID: "no-alpha-into-beta", Principals: []string{"project:alpha"},
			Actions: []string{"ticket:file"}, Projects: []string{"beta"}, Effect: "forbid", Reason: "test",
		}},
	})
	if code, raw := fileTicket(t, ts, "fb_proxy", "alpha", "beta"); code != http.StatusForbidden || !strings.Contains(string(raw), "policy_denied") {
		t.Errorf("alpha filing into beta = %d, want 403 policy_denied: %s", code, raw)
	}
	if code, raw := fileTicket(t, ts, "fb_proxy", "gamma", "beta"); code != http.StatusCreated {
		t.Errorf("gamma filing into beta = %d, want 201: %s", code, raw)
	}
}

// TestProxyPolicyExplainNamesCaller checks that the policy output names the caller identity.
func TestProxyPolicyExplainNamesCaller(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{tokens: []config.TokenEntry{{Name: "proxy", Value: "fb_proxy", Kind: "proxy"}}})
	code, raw := proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/policy/explain?action=ticket:read&project=beta", "fb_proxy", "", "", callerHeaders("alpha"), nil)
	if code != http.StatusOK || !strings.Contains(string(raw), "project:alpha") {
		t.Errorf("policy explain = %d, want 200 naming project:alpha: %s", code, raw)
	}
}

// TestProxyHumanGateDenied: a proxy principal is never human, so the human-gated route
// refuses it with human_approval_required.
func TestProxyHumanGateDenied(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{tokens: []config.TokenEntry{{Name: "proxy", Value: "fb_proxy", Kind: "proxy"}}})
	code, raw := fileTicket(t, ts, "fb_proxy", "alpha", "beta")
	if code != http.StatusCreated {
		t.Fatalf("seed file = %d: %s", code, raw)
	}
	var tk model.Ticket
	if err := json.Unmarshal(raw, &tk); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	code, raw = proxyDo(t, ts, http.MethodPost, ts.URL+"/v1/tickets/"+tk.ID+"/upstream", "fb_proxy", "", "", callerHeaders("alpha"), map[string]any{})
	if code != http.StatusForbidden || !strings.Contains(string(raw), "human_approval_required") {
		t.Errorf("proxy on human-gated route = %d, want 403 human_approval_required: %s", code, raw)
	}
}

// TestProxyScopeHeaderFlag: X-Scope-Project never reads without --trust-actor-header, and
// confines the proxy's reads under it.
func TestProxyScopeHeaderFlag(t *testing.T) {
	t.Parallel()
	for _, trust := range []bool{false, true} {
		ts, _ := newProxyTestServer(t, proxyTestOpts{trust: trust, tokens: []config.TokenEntry{{Name: "proxy", Value: "fb_proxy", Kind: "proxy"}}})
		code, raw := fileTicket(t, ts, "fb_proxy", "alpha", "alpha")
		if code != http.StatusCreated {
			t.Fatalf("trust=%v seed file = %d: %s", trust, code, raw)
		}
		var tk model.Ticket
		if err := json.Unmarshal(raw, &tk); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		// Caller gamma, scope header beta: the ticket in alpha is outside the trusted scope.
		code, raw = proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/tickets/"+tk.ID, "fb_proxy", "", "beta", callerHeaders("gamma"), nil)
		switch {
		case trust && code != http.StatusNotFound && code != http.StatusForbidden:
			t.Errorf("trust=true scoped read = %d, want 404/403: %s", code, raw)
		case !trust && code != http.StatusOK:
			t.Errorf("trust=false read = %d, want 200 (header ignored): %s", code, raw)
		}
	}
}

// TestHubTokenIgnoresCallerProject: a non-proxy token never reads X-Caller-Project, so the
// forbid on project:alpha does not apply to it.
func TestHubTokenIgnoresCallerProject(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{
		tokens: []config.TokenEntry{{Name: "hub", Value: "fb_hub"}},
		rules: []model.PolicyRule{{
			ID: "no-alpha-into-beta", Principals: []string{"project:alpha"},
			Actions: []string{"ticket:file"}, Projects: []string{"beta"}, Effect: "forbid", Reason: "test",
		}},
	})
	if code, raw := proxyDo(t, ts, http.MethodPost, ts.URL+"/v1/tickets", "fb_hub", "hub:x/agent", "", callerHeaders("alpha"), map[string]any{
		"project": "beta", "kind": "bug", "title": "hub ignores caller",
	}); code != http.StatusCreated {
		t.Errorf("hub token with X-Caller-Project = %d, want 201 (header ignored): %s", code, raw)
	}
}

// TestProxyWebRoutesApplySameIdentityRule: web routes refuse a proxy bearer whose identity
// or actor is refused, and serve it when valid.
func TestProxyWebRoutesApplySameIdentityRule(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{webAuth: true, tokens: []config.TokenEntry{{Name: "proxy", Value: "fb_proxy", Kind: "proxy"}}})
	board := ts.URL + "/v1/ui/board"
	if code, raw := proxyDo(t, ts, http.MethodGet, board, "fb_proxy", "project:beta/agent", "", callerHeaders("alpha"), nil); code != http.StatusForbidden {
		t.Errorf("mismatched actor on web read = %d, want 403: %s", code, raw)
	}
	if code, raw := proxyDo(t, ts, http.MethodGet, board, "fb_proxy", "", "", nil, nil); code != http.StatusForbidden {
		t.Errorf("missing caller on web read = %d, want 403: %s", code, raw)
	}
	if code, raw := proxyDo(t, ts, http.MethodGet, board, "fb_proxy", "", "", callerHeaders("alpha"), nil); code != http.StatusOK {
		t.Errorf("valid caller on web read = %d, want 200: %s", code, raw)
	}
}

// TestProxyExplicitEmptyActorRefused checks that an X-Actor header sent with an empty or
// whitespace-only value is refused, not treated as omitted (PX-D3). An omitted header
// still takes the workspace default.
func TestProxyExplicitEmptyActorRefused(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{tokens: []config.TokenEntry{{Name: "proxy", Value: "fb_proxy", Kind: "proxy"}}})
	url := ts.URL + "/v1/tickets"
	for _, actor := range []string{"", "   "} {
		headers := map[string]string{"X-Caller-Project": "alpha", "X-Actor": actor}
		if code, raw := proxyDo(t, ts, http.MethodGet, url, "fb_proxy", "", "", headers, nil); code != http.StatusForbidden {
			t.Errorf("explicit X-Actor %q = %d, want 403: %s", actor, code, raw)
		}
	}
	if code, raw := proxyDo(t, ts, http.MethodGet, url, "fb_proxy", "", "", callerHeaders("alpha"), nil); code != http.StatusOK {
		t.Errorf("omitted X-Actor = %d, want 200: %s", code, raw)
	}
}

// TestProxyTokenCannotStartWebSession checks that POST /login refuses a kind: proxy token
// and issues no login cookie, since a cookie cannot carry X-Caller-Project.
func TestProxyTokenCannotStartWebSession(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{webAuth: true, tokens: []config.TokenEntry{{Name: "proxy", Value: "fb_proxy", Kind: "proxy"}}})
	body := bytes.NewReader([]byte(`{"token":"fb_proxy"}`))
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/login", body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /login: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("proxy login status = %d, want 403", resp.StatusCode)
	}
	for _, c := range resp.Cookies() {
		if c.Value != "" {
			t.Errorf("proxy login issued cookie %q; want none", c.Name)
		}
	}
}

// TestProxyForbidRuleCoversOmittedProjectFiling: a forbid naming project:alpha on inbox also denies
// alpha filing without a project, because the hub files that ticket into inbox.
func TestProxyForbidRuleCoversOmittedProjectFiling(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{
		tokens: []config.TokenEntry{{Name: "proxy", Value: "fb_proxy", Kind: "proxy"}},
		rules: []model.PolicyRule{{
			ID: "no-alpha-into-inbox", Principals: []string{"project:alpha"},
			Actions: []string{"ticket:file"}, Projects: []string{model.InboxProject}, Effect: "forbid", Reason: "test",
		}},
	})
	if code, raw := fileTicket(t, ts, "fb_proxy", "alpha", model.InboxProject); code != http.StatusForbidden || !strings.Contains(string(raw), "policy_denied") {
		t.Errorf("alpha explicit inbox filing = %d, want 403 policy_denied: %s", code, raw)
	}
	if code, raw := fileTicket(t, ts, "fb_proxy", "alpha", ""); code != http.StatusForbidden || !strings.Contains(string(raw), "policy_denied") {
		t.Errorf("alpha omitted-project filing = %d, want 403 policy_denied: %s", code, raw)
	}
	if code, raw := fileTicket(t, ts, "fb_proxy", "gamma", ""); code != http.StatusCreated {
		t.Errorf("gamma omitted-project filing = %d, want 201: %s", code, raw)
	}
}

// TestProxyForbidRuleCoversUpdateAndMove checks that a forbid rule naming project:<caller>
// for ticket:update or ticket:move is enforced for proxy principals (returning 403), while
// another caller using the same proxy token can perform both operations (PX-D7).
func TestProxyForbidRuleCoversUpdateAndMove(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{
		tokens: []config.TokenEntry{{Name: "proxy", Value: "fb_proxy", Kind: "proxy"}},
		rules: []model.PolicyRule{{
			ID: "no-alpha-update-or-move", Principals: []string{"project:alpha"},
			Actions: []string{"ticket:update", "ticket:move"}, Effect: "forbid", Reason: "test",
		}},
	})
	code, raw := fileTicket(t, ts, "fb_proxy", "gamma", "alpha")
	if code != http.StatusCreated {
		t.Fatalf("seed ticket = %d: %s", code, raw)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.ID == "" {
		t.Fatalf("parse created ticket: %v (%s)", err, raw)
	}
	updURL := ts.URL + "/v1/tickets/" + created.ID
	moveURL := ts.URL + "/v1/tickets/" + created.ID + "/move"

	if code, raw := proxyDo(t, ts, http.MethodPatch, updURL, "fb_proxy", "", "", callerHeaders("alpha"), map[string]any{"status": "triaged"}); code != http.StatusForbidden || !strings.Contains(string(raw), "policy_denied") {
		t.Errorf("alpha update = %d, want 403 policy_denied: %s", code, raw)
	}
	if code, raw := proxyDo(t, ts, http.MethodPatch, updURL, "fb_proxy", "", "", callerHeaders("gamma"), map[string]any{"status": "triaged"}); code != http.StatusOK {
		t.Errorf("gamma update = %d, want 200: %s", code, raw)
	}
	if code, raw := proxyDo(t, ts, http.MethodPost, moveURL, "fb_proxy", "", "", callerHeaders("alpha"), map[string]any{"project": "beta"}); code != http.StatusForbidden || !strings.Contains(string(raw), "policy_denied") {
		t.Errorf("alpha move = %d, want 403 policy_denied: %s", code, raw)
	}
	if code, raw := proxyDo(t, ts, http.MethodPost, moveURL, "fb_proxy", "", "", callerHeaders("gamma"), map[string]any{"project": "beta"}); code != http.StatusOK {
		t.Errorf("gamma move = %d, want 200: %s", code, raw)
	}
}

// TestProxyLeadingDotWorkspaceNormalized checks that a dotdir workspace basename such as
// /home/matt/.dotfiles (expanded by yolo-jail's {workspace_name} to ".dotfiles" and
// "project:.dotfiles/agent") normalizes cleanly to "dotfiles" / "project:dotfiles/agent",
// while path traversal and multi-dot values remain rejected with 403 invalid_caller_project.
func TestProxyLeadingDotWorkspaceNormalized(t *testing.T) {
	t.Parallel()
	ts, _ := newProxyTestServer(t, proxyTestOpts{
		tokens: []config.TokenEntry{{Name: "proxy", Value: "fb_proxy", Kind: "proxy", Projects: []string{"dotfiles"}}},
	})

	// Leading single dot on both X-Caller-Project and X-Actor succeeds and canonicalizes actor.
	headers := map[string]string{
		"X-Caller-Project": ".dotfiles",
		"X-Actor":          "project:.dotfiles/agent",
	}
	code, raw := proxyDo(t, ts, http.MethodPost, ts.URL+"/v1/tickets", "fb_proxy", "", "", headers, map[string]any{
		"project": "alpha", "kind": "bug", "title": "dotdir workspace ticket",
	})
	if code != http.StatusCreated {
		t.Fatalf("dotdir create = %d, want 201: %s", code, raw)
	}
	var created struct {
		Reporter string `json:"reporter"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("parse created ticket: %v (%s)", err, raw)
	}
	if created.Reporter != "project:dotfiles/agent" {
		t.Errorf("created reporter = %q, want project:dotfiles/agent", created.Reporter)
	}

	// Omitted X-Actor with .dotfiles defaults to project:dotfiles/agent; canonical X-Actor also works.
	if code, raw := proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/tickets", "fb_proxy", "", "", map[string]string{"X-Caller-Project": ".dotfiles"}, nil); code != http.StatusOK {
		t.Errorf("dotdir omitted actor = %d, want 200: %s", code, raw)
	}
	if code, raw := proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/tickets", "fb_proxy", "", "", map[string]string{"X-Caller-Project": ".dotfiles", "X-Actor": "project:dotfiles/agent"}, nil); code != http.StatusOK {
		t.Errorf("dotdir canonical actor = %d, want 200: %s", code, raw)
	}

	// Mismatched actor is still refused.
	if code, raw := proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/tickets", "fb_proxy", "", "", map[string]string{"X-Caller-Project": ".dotfiles", "X-Actor": "project:other/agent"}, nil); code != http.StatusForbidden {
		t.Errorf("dotdir mismatched actor = %d, want 403: %s", code, raw)
	}

	// Path traversal and multi-dot slugs remain rejected.
	for _, bad := range []string{".", "..", "..dotfiles", "../etc"} {
		if code, raw := proxyDo(t, ts, http.MethodGet, ts.URL+"/v1/tickets", "fb_proxy", "", "", map[string]string{"X-Caller-Project": bad}, nil); code != http.StatusForbidden || !strings.Contains(string(raw), "invalid_caller_project") {
			t.Errorf("bad caller %q = %d, want 403 invalid_caller_project: %s", bad, code, raw)
		}
	}
}

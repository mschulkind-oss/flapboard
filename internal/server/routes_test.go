package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// TestRouteRegistryOnlyViaRegister rejects any mux.Handle/HandleFunc call outside register.
func TestRouteRegistryOnlyViaRegister(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			inRegister := fn.Name.Name == "register" && fn.Recv != nil
			ast.Inspect(fn, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
					return true
				}
				if !isMuxExpr(sel.X) {
					return true
				}
				if !inRegister {
					t.Errorf("%s: raw mux.%s call in %s; route through Server.register", fset.Position(call.Pos()), sel.Sel.Name, fn.Name.Name)
				}
				return true
			})
		}
	}
}

func isMuxExpr(x ast.Expr) bool {
	switch v := x.(type) {
	case *ast.Ident:
		return v.Name == "mux"
	case *ast.SelectorExpr:
		return v.Sel.Name == "mux"
	}
	return false
}

var routeTiers = map[string]bool{
	"public":      true,
	"requireAuth": true, "requireAdminAuth": true, "requireBearerOrAdminHumanSession": true,
	"requireAuthOrHumanSession": true, "requireAuthOrWebSession": true, "requireHumanApproval": true,
	"web public": true, "web protected": true, "web human-gated": true,
	"UI read": true, "UI human-gated JSON": true,
}

func newRouteMatrixServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens: []config.TokenEntry{
			{Name: "admin", Value: "fb_admin_token"},
			{Name: "scoped", Value: "fb_scoped_token", Projects: []string{"alpha"}},
			{Name: "multi", Value: "fb_multi_token", Projects: []string{"alpha", "beta"}},
		},
		Bridges: []config.BridgeConfig{{Name: "link", Projects: []string{"alpha", "beta"}}},
		WebAuth: config.WebAuthConfig{Enabled: true, CookieName: "fb_session"},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	for _, slug := range []string{"alpha", "beta"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, Type: "external", Repo: "owner/" + slug, Actor: "human:test"}); err != nil {
			t.Fatalf("adopt %s: %v", slug, err)
		}
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "bug", Title: "scoped beta target", Actor: "human:test"}); err != nil {
		t.Fatal(err)
	}
	srv, err := New(h, Options{TrustActorHeader: true, HeartbeatInterval: 5 * time.Second, WebDist: spaFixture})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts
}

var pathParamRe = regexp.MustCompile(`\{([a-zA-Z]+)(\.\.\.)?\}`)

func fillPath(pattern, value string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	path = pathParamRe.ReplaceAllStringFunc(path, func(m string) string {
		if strings.HasSuffix(m, "...}") {
			return value + "/x"
		}
		return value
	})
	if path == "/{$}" {
		path = "/"
	}
	return method, path
}

// TestRouteSecurityMatrix iterates every declared route and checks its tier's gates:
// bearer/admin routes refuse unauthenticated callers with 401, admin routes refuse scoped
// tokens with 403, human-gated browser writes refuse cross-site requests with 403, and a
// project-scoped token cannot read another project's {slug} routes.
func TestRouteSecurityMatrix(t *testing.T) {
	t.Parallel()
	srv, ts := newRouteMatrixServer(t)
	if len(srv.routes) == 0 {
		t.Fatal("no routes registered")
	}
	wantActions := map[string]string{
		"POST /v1/projects":                                   policy.ActionTicketUpdate,
		"POST /v1/projects/{slug}/docs/sync":                  policy.ActionDocSync,
		"POST /v1/projects/{slug}/roadmap/sync":               policy.ActionRoadmapSync,
		"POST /v1/projects/{slug}/roadmap/materialize":        policy.ActionTicketFile,
		"POST /v1/tickets/{id}/move":                          policy.ActionTicketMove,
		"POST /ui/feedback":                                   policy.ActionGitHubUpstream,
		"POST /v1/ui/feedback":                                policy.ActionGitHubUpstream,
		"POST /ui/sidings/{slug}/repo":                        policy.ActionTicketUpdate,
		"POST /v1/ui/sidings/{slug}/repo":                     policy.ActionTicketUpdate,
		"POST /ui/roadmap/{slug}/versions/{audience}/approve": policy.ActionRoadmapSync,
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	adminCookie := &http.Cookie{Name: humanSessionCookieName, Value: srv.signHumanSessionCookie(time.Now())}

	for _, spec := range srv.routes {
		if !routeTiers[spec.Tier] {
			t.Errorf("route %q has unknown tier %q", spec.Pattern, spec.Tier)
		}
		if action, ok := wantActions[spec.Pattern]; ok && spec.Action != action {
			t.Errorf("route %q action = %q, want %q", spec.Pattern, spec.Action, action)
		}
		if spec.Scope == "" {
			t.Errorf("route %q declares no scope class", spec.Pattern)
		}
		if spec.HumanGate && spec.Tier != "requireHumanApproval" && spec.Tier != "web human-gated" && spec.Tier != "UI human-gated JSON" {
			t.Errorf("route %q sets HumanGate on tier %q", spec.Pattern, spec.Tier)
		}
		if spec.Scope == "scoped" && spec.Action == "" && strings.HasPrefix(spec.Pattern, "GET /v1/") {
			t.Errorf("route %q does not declare its read policy action", spec.Pattern)
		}
		if spec.HumanGate && spec.Action == "" {
			t.Errorf("human-gated route %q does not declare its policy action", spec.Pattern)
		}
		method, path := fillPath(spec.Pattern, "x")
		url := ts.URL + path

		switch spec.Tier {
		case "requireAuth", "requireAdminAuth", "requireBearerOrAdminHumanSession", "requireAuthOrHumanSession", "requireAuthOrWebSession", "UI read", "UI human-gated JSON":
			req, _ := http.NewRequest(method, url, nil)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s unauthenticated: %v", spec.Pattern, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Errorf("%s unauthenticated = %d, want 401", spec.Pattern, resp.StatusCode)
			}
		case "web protected", "web human-gated":
			req, _ := http.NewRequest(method, url, nil)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s unauthenticated: %v", spec.Pattern, err)
			}
			_ = resp.Body.Close()
			if spec.Pattern == "GET /ui/events" {
				if resp.StatusCode != http.StatusUnauthorized {
					t.Errorf("%s unauthenticated = %d, want 401", spec.Pattern, resp.StatusCode)
				}
			} else if resp.StatusCode < 300 || resp.StatusCode >= 400 {
				t.Errorf("%s unauthenticated = %d, want login redirect", spec.Pattern, resp.StatusCode)
			}
		case "requireHumanApproval":
			req, _ := http.NewRequest(method, url, nil)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s unauthenticated: %v", spec.Pattern, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s without human approval = %d, want 403", spec.Pattern, resp.StatusCode)
			}
		}

		if spec.Tier == "requireAdminAuth" {
			req, _ := http.NewRequest(method, url, nil)
			req.Header.Set("Authorization", "Bearer fb_scoped_token")
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s scoped: %v", spec.Pattern, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s with scoped token = %d, want 403", spec.Pattern, resp.StatusCode)
			}
		}

		if spec.HumanGate {
			req, _ := http.NewRequest(method, url, strings.NewReader("x=1"))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			req.AddCookie(adminCookie)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s cross-site: %v", spec.Pattern, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s cross-site human write = %d, want 403", spec.Pattern, resp.StatusCode)
			}
		}

		if spec.Tier == "requireAuth" && method == http.MethodGet && strings.Contains(spec.Pattern, "{slug}") {
			_, scopedPath := fillPath(spec.Pattern, "beta")
			req, _ := http.NewRequest(method, ts.URL+scopedPath, nil)
			req.Header.Set("Authorization", "Bearer fb_scoped_token")
			req.Header.Set("X-Actor", "tester")
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("%s scope: %v", spec.Pattern, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode/100 == 2 {
				t.Errorf("%s: token scoped to alpha read beta (status %d)", spec.Pattern, resp.StatusCode)
			}
		}
	}
}

// TestRouteScopeIsolationMatrix narrows a multi-project browser session with
// X-Scope-Project and verifies every registered human-gated mutation fails closed
// before it can act on a beta-targeted or host-wide object.
func TestRouteScopeIsolationMatrix(t *testing.T) {
	t.Parallel()
	srv, ts := newRouteMatrixServer(t)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cookies := []*http.Cookie{
		{Name: srv.webAuthCookieName(), Value: "fb_scoped_token"},
		{Name: humanSessionCookieName, Value: srv.signHumanSessionCookie(time.Now())},
	}
	seen := map[string]bool{}
	for _, spec := range srv.routes {
		if !spec.HumanGate || (spec.Tier != "web human-gated" && spec.Tier != "UI human-gated JSON") {
			continue
		}
		method, path := fillPath(spec.Pattern, "BETA")
		req, _ := http.NewRequest(method, ts.URL+path, strings.NewReader("title=x&repo=https%3A%2F%2Fexample.com%2Fx&kind=idea&redirect=%2Foutbox"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Scope-Project", "alpha")
		if strings.HasPrefix(path, "/v1/ui/") {
			req.Header.Set("Accept", "application/json")
		}
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s scope isolation: %v", spec.Pattern, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode/100 == 2 || resp.StatusCode/100 == 3 {
			t.Errorf("%s allowed beta-targeted mutation under X-Scope-Project alpha (status %d)", spec.Pattern, resp.StatusCode)
		}
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s cross-scope status = %d, want 403 or 404", spec.Pattern, resp.StatusCode)
		}
		seen[spec.Pattern] = true
	}
	for _, pattern := range []string{
		"POST /ui/feedback", "POST /v1/ui/feedback",
		"POST /ui/sidings/{slug}/repo", "POST /v1/ui/sidings/{slug}/repo",
		"POST /ui/outbox/tickets/{id}/admit", "POST /v1/ui/outbox/tickets/{id}/admit",
		"POST /ui/outbox/proposals/{pid}/approve", "POST /v1/ui/outbox/proposals/{pid}/approve",
		"POST /ui/outbox/pr-actions/{id}/approve", "POST /v1/ui/outbox/pr-actions/{id}/approve",
		"POST /ui/outbox/bridge/{id}/approve", "POST /v1/ui/outbox/bridge/{id}/approve",
		"POST /ui/roadmap/{slug}/versions/{audience}/approve",
	} {
		if !seen[pattern] {
			t.Errorf("scope matrix did not cover registered route %q", pattern)
		}
	}
}

// TestRouteScopeIsolationAPIMatrix covers c3 bearer routes whose project is supplied by a body,
// a ticket path, or a bridge payload. A multi-project token narrowed to alpha must not regain beta
// reachability through the full token binding list.
func TestRouteScopeIsolationAPIMatrix(t *testing.T) {
	t.Parallel()
	_, ts := newRouteMatrixServer(t)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cases := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/v1/projects", `{"slug":"alpha","from_inbox":"all"}`},
		{http.MethodPost, "/v1/policy/proposals", `{"project":"beta","title":"x","rationale":"x","changes":{}}`},
		{http.MethodPut, "/v1/tickets/BETA-1/subscriptions", `{"project":"beta","status":"watch"}`},
		{http.MethodPost, "/v1/bridges/link/sync", `{"bridge":"link","tickets":[{"remote_id":"r1","project":"beta","title":"x"}]}`},
		{http.MethodGet, "/v1/projects/beta/roadmap", ""},
		{http.MethodPost, "/v1/projects/beta/roadmap/materialize", `{"repo_key":"missing"}`},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req, _ := http.NewRequest(tc.method, ts.URL+tc.path, strings.NewReader(tc.body))
			req.Header.Set("Authorization", "Bearer fb_multi_token")
			req.Header.Set("X-Scope-Project", "alpha")
			req.Header.Set("X-Actor", "test")
			req.Header.Set("Content-Type", "application/json")
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
				t.Errorf("scope-isolation status = %d, want 403 or 404", resp.StatusCode)
			}
		})
	}
}

// TestLogoutClearsAllSessionCookies verifies POST /logout expires every session cookie.
func TestLogoutClearsAllSessionCookies(t *testing.T) {
	t.Parallel()
	srv, ts := newRouteMatrixServer(t)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/logout", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	cleared := map[string]bool{}
	for _, c := range resp.Cookies() {
		if c.MaxAge < 0 {
			cleared[c.Name] = true
		}
	}
	for _, name := range srv.allSessionCookieNames() {
		if !cleared[name] {
			t.Errorf("logout did not clear cookie %q (cleared: %v)", name, cleared)
		}
	}
}

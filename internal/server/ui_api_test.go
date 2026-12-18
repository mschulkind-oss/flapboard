package server

import (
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
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// uiAPIPaths lists the seven read-only JSON view-model endpoints, with a builder for the ticket path.
var uiAPIPaths = []string{
	"/v1/ui/board",
	"/v1/ui/sidings",
	"/v1/ui/surveys",
	"/v1/ui/outbox",
	"/v1/ui/roadmap",
	"/v1/ui/feedback",
}

// uiGet performs a GET with optional bearer token, trusted scope header, and cookies.
func uiGet(t *testing.T, client *http.Client, url, token, scope string, cookies ...*http.Cookie) (int, string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if scope != "" {
		req.Header.Set("X-Scope-Project", scope)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", url, err)
	}
	return resp.StatusCode, string(body), resp.Header
}

// uiReadOnlyFlag decodes a JSON view model and returns its top-level ReadOnly field.
func uiReadOnlyFlag(t *testing.T, body string) bool {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("decode view model: %v\n%s", err, body)
	}
	v, ok := m["ReadOnly"].(bool)
	if !ok {
		t.Fatalf("view model has no top-level ReadOnly bool: %.200s", body)
	}
	return v
}

func seedUIProject(t *testing.T, ts *httptest.Server, token, slug string) {
	t.Helper()
	code, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", token, "project:"+slug+"/agent", "", map[string]any{"slug": slug})
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("adopt %s status = %d: %s", slug, code, raw)
	}
}

// newUIReadOnlyServer serves h read-only. Seeding goes through a writable server on the same hub.
func newUIReadOnlyServer(t *testing.T, h *hub.Hub) (*httptest.Server, *Server) {
	t.Helper()
	srv, err := New(h, Options{ReadOnly: true, HeartbeatInterval: 5 * time.Second})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, srv
}

func TestUIAPIEndpointsReadOnlyViewModels(t *testing.T) {
	rwTS, token, h := newTestServerWithWebAuth(t, config.WebAuthConfig{}, false)
	ticketID := seedWebAuthTicket(t, rwTS, token)
	ts, _ := newUIReadOnlyServer(t, h)
	client := ts.Client()

	// Bearer auth is required on every endpoint.
	for _, p := range append([]string{"/v1/ui/tickets/" + ticketID}, uiAPIPaths...) {
		if code, _, _ := uiGet(t, client, ts.URL+p, "", ""); code != http.StatusUnauthorized {
			t.Errorf("GET %s without token = %d, want 401", p, code)
		}
		if code, _, _ := uiGet(t, client, ts.URL+p, "wrong-token", ""); code != http.StatusUnauthorized {
			t.Errorf("GET %s with bad token = %d, want 401", p, code)
		}
	}

	// Every endpoint returns JSON with ReadOnly=true on a read-only server, including ticket detail.
	for _, p := range append([]string{"/v1/ui/tickets/" + ticketID}, uiAPIPaths...) {
		code, body, hdr := uiGet(t, client, ts.URL+p, token, "")
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", p, code, body)
		}
		if ct := hdr.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Errorf("GET %s content-type = %q, want application/json", p, ct)
		}
		if !uiReadOnlyFlag(t, body) {
			t.Errorf("GET %s ReadOnly = false on read-only server", p)
		}
	}

	// Ticket detail includes the ticket and missing tickets return a JSON 404.
	if _, body, _ := uiGet(t, client, ts.URL+"/v1/ui/tickets/"+ticketID, token, ""); !strings.Contains(body, ticketID) {
		t.Errorf("ticket view model does not mention %s", ticketID)
	}
	code, body, _ := uiGet(t, client, ts.URL+"/v1/ui/tickets/ALPHA-999", token, "")
	if code != http.StatusNotFound || !strings.Contains(body, `"not_found"`) {
		t.Errorf("missing ticket = %d %s, want 404 not_found JSON", code, body)
	}

	// Writable server reports ReadOnly=false on the same endpoints.
	for _, p := range append([]string{"/v1/ui/tickets/" + ticketID}, uiAPIPaths...) {
		code, body, _ := uiGet(t, rwTS.Client(), rwTS.URL+p, token, "")
		if code != http.StatusOK {
			t.Fatalf("writable GET %s = %d: %s", p, code, body)
		}
		if uiReadOnlyFlag(t, body) {
			t.Errorf("writable GET %s ReadOnly = true, want false", p)
		}
	}
}

func TestUIAPITrustedScopeIsolation(t *testing.T) {
	ts, token, _ := newTestServer(t, true)
	seedUIProject(t, ts, token, "alpha")
	seedUIProject(t, ts, token, "beta")
	code, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:alpha/agent", "", map[string]any{
		"project": "alpha", "kind": "bug", "title": "alpha only ticket",
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket = %d: %s", code, raw)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.ID == "" {
		t.Fatalf("decode ticket: %v %s", err, raw)
	}
	client := ts.Client()

	// In-scope lookup succeeds.
	if code, body, _ := uiGet(t, client, ts.URL+"/v1/ui/tickets/"+created.ID, token, "alpha"); code != http.StatusOK {
		t.Fatalf("in-scope ticket = %d: %s", code, body)
	}
	// Cross-project lookup via trusted X-Scope-Project returns the uniform 404.
	code, body, _ := uiGet(t, client, ts.URL+"/v1/ui/tickets/"+created.ID, token, "beta")
	if code != http.StatusNotFound {
		t.Fatalf("cross-project ticket = %d, want 404: %s", code, body)
	}
	if strings.Contains(body, "alpha only ticket") {
		t.Errorf("cross-project 404 leaked ticket content: %s", body)
	}

	// Collection views scoped to beta do not include alpha's ticket.
	for _, p := range []string{"/v1/ui/board?project=alpha", "/v1/ui/board"} {
		code, body, _ := uiGet(t, client, ts.URL+p, token, "beta")
		if code != http.StatusOK {
			t.Fatalf("GET %s scoped beta = %d: %s", p, code, body)
		}
		if strings.Contains(body, created.ID) || strings.Contains(body, "alpha only ticket") {
			t.Errorf("GET %s scoped beta leaked alpha ticket", p)
		}
	}
}

func TestUIAPIBrowserSessionAuthFlags(t *testing.T) {
	dir := t.TempDir()
	token := "fb_test_secret_token"
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: token}},
		WebAuth:  config.WebAuthConfig{Enabled: true, CookieName: "fb_session"},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	rwSrv, err := New(h, Options{HeartbeatInterval: 5 * time.Second})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	rwTS := httptest.NewServer(rwSrv.Handler())
	t.Cleanup(rwTS.Close)
	seedUIProject(t, rwTS, token, "alpha")
	code, raw := doReq(t, rwTS.Client(), http.MethodPost, rwTS.URL+"/v1/tickets", token, "project:alpha/agent", "", map[string]any{
		"project": "alpha", "kind": "bug", "title": "session ticket",
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket = %d: %s", code, raw)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("decode ticket: %v", err)
	}
	ts, roSrv := newUIReadOnlyServer(t, h)
	client := ts.Client()

	// No credentials: refused even though the HTML board would redirect to login.
	if code, _, _ := uiGet(t, client, ts.URL+"/v1/ui/board", "", ""); code != http.StatusUnauthorized {
		t.Errorf("anonymous /v1/ui/board = %d, want 401", code)
	}

	// A valid web-auth cookie carrying a configured token grants access without a bearer header.
	cookie := &http.Cookie{Name: "fb_session", Value: token}
	code, body, _ := uiGet(t, client, ts.URL+"/v1/ui/board", "", "", cookie)
	if code != http.StatusOK {
		t.Fatalf("session /v1/ui/board = %d: %s", code, body)
	}
	if !uiReadOnlyFlag(t, body) {
		t.Errorf("session board ReadOnly = false on read-only server")
	}
	// Human-session flag is false without a human session and true with a valid admin session.
	var board map[string]any
	if err := json.Unmarshal([]byte(body), &board); err != nil {
		t.Fatalf("decode board: %v", err)
	}
	if sb, _ := board["Sidebar"].(map[string]any); sb["HumanAuthenticated"] == true {
		t.Errorf("HumanAuthenticated = true without a human session")
	}
	humanCookie := &http.Cookie{Name: humanSessionCookieName, Value: roSrv.signHumanSessionCookie(time.Now())}
	code, body, _ = uiGet(t, client, ts.URL+"/v1/ui/tickets/"+created.ID, "", "", cookie, humanCookie)
	if code != http.StatusOK {
		t.Fatalf("human-session ticket = %d: %s", code, body)
	}
	var ticketVM map[string]any
	if err := json.Unmarshal([]byte(body), &ticketVM); err != nil {
		t.Fatalf("decode ticket view: %v", err)
	}
	if sb, _ := ticketVM["Sidebar"].(map[string]any); sb["HumanAuthenticated"] != true {
		t.Errorf("HumanAuthenticated = %v with valid human session, want true", sb["HumanAuthenticated"])
	}
	if !uiReadOnlyFlag(t, body) {
		t.Errorf("session ticket ReadOnly = false on read-only server")
	}

	// A stale cookie is not a valid browser session.
	stale := &http.Cookie{Name: "fb_session", Value: "stale-token"}
	if code, _, _ := uiGet(t, client, ts.URL+"/v1/ui/outbox", "", "", stale); code != http.StatusUnauthorized {
		t.Errorf("stale-cookie /v1/ui/outbox = %d, want 401", code)
	}
}

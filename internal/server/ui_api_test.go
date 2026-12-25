package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
	"github.com/mschulkind-oss/flapboard/internal/web"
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
	srv, err := New(h, Options{WebDist: spaFixture, ReadOnly: true, HeartbeatInterval: 5 * time.Second})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, srv
}

func TestUIAPIEndpointsReadOnlyViewModels(t *testing.T) {
	t.Parallel()
	rwTS, token, h := newTestServerWithWebAuth(t, config.WebAuthConfig{}, false)
	ticketID := seedWebAuthTicket(t, rwTS, token)
	ts, _ := newUIReadOnlyServer(t, h)
	client := ts.Client()

	// With web auth off, credential-free reads match the anonymous HTML pages; a bad token is ignored, as on HTML.
	for _, p := range append([]string{"/v1/ui/tickets/" + ticketID}, uiAPIPaths...) {
		if code, _, _ := uiGet(t, client, ts.URL+p, "", ""); code != http.StatusOK {
			t.Errorf("GET %s without token = %d, want 200", p, code)
		}
		want := http.StatusOK
		if strings.HasPrefix(p, "/v1/ui/tickets/") {
			want = http.StatusNotFound // a bogus bearer cannot resolve the ticket, on HTML too
		}
		if code, _, _ := uiGet(t, client, ts.URL+p, "wrong-token", ""); code != want {
			t.Errorf("GET %s with bad token = %d, want %d (web auth off)", p, code, want)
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
	t.Parallel()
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
	t.Parallel()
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
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	rwSrv, err := New(h, Options{WebDist: spaFixture, HeartbeatInterval: 5 * time.Second})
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

// postUIMutation posts a form to a /ui/* mutation route as the browser session, optionally
// asking for a JSON answer with Accept: application/json.
func postUIMutation(t *testing.T, client *http.Client, ts *httptest.Server, path string, form url.Values, acceptJSON bool) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if acceptJSON {
		req.Header.Set("Accept", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	return resp
}

func TestUIMutationAcceptJSONResponses(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	human := mintHumanSessionClient(t, ts, srv)

	newProposal := func(title string) string {
		t.Helper()
		prop, err := h.CreatePolicyProposal(hub.CreatePolicyProposalInput{
			Project:    "proj",
			Title:      title,
			ProposedBy: "project:proj/agent",
		})
		if err != nil {
			t.Fatalf("CreatePolicyProposal: %v", err)
		}
		return prop.ID
	}
	approveID := newProposal("Trust alice")
	rejectID := newProposal("Trust bob")
	rejectJSONID := newProposal("Trust carol")

	// /ui/* keeps its 303 See Other redirect even when the caller sends Accept: application/json.
	resp := postUIMutation(t, human, ts, "/ui/outbox/proposals/"+approveID+"/approve", url.Values{"redirect": {"/outbox"}}, true)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/outbox" {
		t.Fatalf("JSON-accept approve = %d Location=%q, want 303 to /outbox; body=%s", resp.StatusCode, resp.Header.Get("Location"), body)
	}

	// Errors on /ui/* stay plain text, not the JSON error shape.
	resp = postUIMutation(t, human, ts, "/ui/outbox/proposals/"+approveID+"/approve", url.Values{"redirect": {"/outbox"}}, true)
	body = readBody(t, resp)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("JSON-accept repeat approve status = %d, want 409; body=%s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); strings.HasPrefix(ct, "application/json") || strings.Contains(body, `"code"`) {
		t.Fatalf("JSON-accept repeat approve = Content-Type %q body %q, want plain text", ct, body)
	}

	resp = postUIMutation(t, human, ts, "/ui/outbox/proposals/PP-missing/approve", url.Values{}, true)
	body = readBody(t, resp)
	if resp.StatusCode != http.StatusNotFound || strings.Contains(body, `"code"`) {
		t.Fatalf("JSON-accept missing proposal = %d %q, want 404 plain text", resp.StatusCode, body)
	}

	resp = postUIMutation(t, human, ts, "/ui/outbox/proposals/"+rejectJSONID+"/reject", url.Values{"redirect": {"/outbox"}}, true)
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/outbox" {
		t.Fatalf("JSON-accept reject = %d Location=%q, want 303 to /outbox", resp.StatusCode, resp.Header.Get("Location"))
	}

	// Form submissions keep their 303 See Other redirect.
	resp = postUIMutation(t, human, ts, "/ui/outbox/proposals/"+rejectID+"/reject", url.Values{"redirect": {"/outbox"}}, false)
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/outbox" {
		t.Fatalf("form reject = %d Location=%q, want 303 to /outbox", resp.StatusCode, resp.Header.Get("Location"))
	}

	// PR-action routes follow the same /ui/* contract.
	prTicket := createPRGateTicket(t, h, "o/r#32", strings.Repeat("a", 40))
	jsonAction := createPendingReply(t, ts, prTicket.ID, strings.Repeat("a", 40), "json draft")
	resp = postUIMutation(t, human, ts, "/ui/outbox/pr-actions/"+jsonAction.ID+"/reject", url.Values{"redirect": {"/outbox"}}, true)
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/outbox" {
		t.Fatalf("JSON-accept PR-action reject = %d Location=%q, want 303", resp.StatusCode, resp.Header.Get("Location"))
	}
	formAction := createPendingReply(t, ts, prTicket.ID, strings.Repeat("a", 40), "form draft")
	resp = postUIMutation(t, human, ts, "/ui/outbox/pr-actions/"+formAction.ID+"/reject", url.Values{"redirect": {"/outbox"}}, false)
	_ = readBody(t, resp)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/outbox" {
		t.Fatalf("form PR-action reject = %d Location=%q, want 303 to /outbox", resp.StatusCode, resp.Header.Get("Location"))
	}
}

// uiPagePairs pairs each HTML page with its GET /v1/ui/* view-model twin.
var uiPagePairs = []struct{ html, api string }{
	{"/", "/v1/ui/board"},
	{"/sidings", "/v1/ui/sidings"},
	{"/surveys", "/v1/ui/surveys"},
	{"/outbox", "/v1/ui/outbox"},
	{"/roadmap", "/v1/ui/roadmap"},
	{"/feedback", "/v1/ui/feedback"},
	{"/tickets/{id}", "/v1/ui/tickets/{id}"},
}

// uiAllViewPaths returns the seven GET /v1/ui/* endpoints, with the ticket view for id.
func uiAllViewPaths(id string) []string {
	return append(slices.Clone(uiAPIPaths), "/v1/ui/tickets/"+id)
}

// uiStatusFor performs a GET with the given Accept header and returns status and body.
func uiStatusFor(t *testing.T, client *http.Client, target, accept, token, scope string, cookies ...*http.Cookie) (int, string) {
	t.Helper()
	// Redirects are not followed: an HTML page refused by requireWebAuth answers 302 to /login.
	client = noRedirectClient(client)
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Accept", accept)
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
		t.Fatalf("GET %s: %v", target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", target, err)
	}
	return resp.StatusCode, string(body)
}

// assertUIPairParity checks every HTML page and its /v1/ui twin make the same auth decision
// (allowed means 200) for one credential scenario, and returns the board's decision. The ticket
// pair may answer 404 where the board answers 401 or 200; HTML and /v1/ui must still agree.
func assertUIPairParity(t *testing.T, client *http.Client, ts *httptest.Server, ticketID, scenario, token, scope string, cookies ...*http.Cookie) bool {
	t.Helper()
	var decision bool
	for i, pair := range uiPagePairs {
		htmlPath := strings.ReplaceAll(pair.html, "{id}", ticketID)
		apiPath := strings.ReplaceAll(pair.api, "{id}", ticketID)
		htmlCode, _ := uiStatusFor(t, client, ts.URL+htmlPath, "text/html", token, scope, cookies...)
		apiCode, apiBody := uiStatusFor(t, client, ts.URL+apiPath, "application/json", token, scope, cookies...)
		// The page now serves the SPA shell (200) to any authorized browser, so
		// compare refusal outcomes only: a refused page and a refused API must agree.
		htmlRefused := htmlCode == http.StatusFound || htmlCode == http.StatusUnauthorized || htmlCode == http.StatusForbidden
		apiAllowed := apiCode == http.StatusOK
		apiRefused := apiCode == http.StatusUnauthorized || apiCode == http.StatusForbidden
		if htmlRefused != apiRefused {
			t.Errorf("%s: %s html=%d api=%d differ: %.200s", scenario, pair.api, htmlCode, apiCode, apiBody)
		}
		if i == 0 {
			decision = apiAllowed
		}
		if !apiAllowed && apiCode != http.StatusUnauthorized && apiCode != http.StatusNotFound {
			t.Errorf("%s: %s refused with %d, want 401 or 404", scenario, pair.api, apiCode)
		}
	}
	return decision
}

func TestUIAPIWebAuthOffCredentialFreeParity(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServer(t, true)
	seedUIProject(t, ts, token, "alpha")
	seedUIProject(t, ts, token, "beta")
	code, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:alpha/agent", "", map[string]any{
		"project": "alpha", "kind": "bug", "title": "open alpha ticket",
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

	// With web auth off, every page and view model is anonymous, and a bad bearer changes nothing (as on HTML).
	if !assertUIPairParity(t, client, ts, created.ID, "anonymous", "", "") {
		t.Errorf("anonymous reads refused with web auth off")
	}
	if !assertUIPairParity(t, client, ts, created.ID, "invalid bearer", "not-a-real-token", "") {
		t.Errorf("invalid bearer refused with web auth off")
	}
	// A trusted cross-project scope is refused with 404 on the ticket view, anonymously and with a bearer.
	for _, tok := range []string{"", token} {
		if code, body := uiStatusFor(t, client, ts.URL+"/v1/ui/tickets/"+created.ID, "application/json", tok, "beta"); code != http.StatusNotFound {
			t.Errorf("cross-project GET ticket token=%q = %d, want 404: %.200s", tok, code, body)
		} else if strings.Contains(body, "open alpha ticket") {
			t.Errorf("cross-project GET ticket leaked ticket content")
		}
	}
	// Anonymous collection reads honor the trusted scope too.
	if code, body := uiStatusFor(t, client, ts.URL+"/v1/ui/board", "application/json", "", "beta"); code != http.StatusOK {
		t.Fatalf("anonymous beta board = %d: %.200s", code, body)
	} else if strings.Contains(body, created.ID) {
		t.Errorf("anonymous beta board leaked alpha ticket")
	}
}

func TestUIAPIWebAuthOnParity(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServerWithWebAuth(t, config.WebAuthConfig{Enabled: true, CookieName: "fb_session"}, false)
	ticketID := seedWebAuthTicket(t, ts, token)
	client := ts.Client()
	session := &http.Cookie{Name: "fb_session", Value: token}
	stale := &http.Cookie{Name: "fb_session", Value: "stale-token"}

	if assertUIPairParity(t, client, ts, ticketID, "anonymous", "", "") {
		t.Errorf("anonymous reads allowed with web auth on")
	}
	if assertUIPairParity(t, client, ts, ticketID, "stale cookie", "", "", stale) {
		t.Errorf("stale cookie allowed with web auth on")
	}
	if assertUIPairParity(t, client, ts, ticketID, "invalid bearer", "not-a-real-token", "") {
		t.Errorf("invalid bearer allowed with web auth on")
	}
	if !assertUIPairParity(t, client, ts, ticketID, "valid bearer", token, "") {
		t.Errorf("valid bearer refused with web auth on")
	}
	if !assertUIPairParity(t, client, ts, ticketID, "session cookie", "", "", session) {
		t.Errorf("session cookie refused with web auth on")
	}

	// Session-backed view models report not-human and writable, like the HTML pages.
	for _, p := range uiAllViewPaths(ticketID) {
		code, body := uiStatusFor(t, client, ts.URL+p, "application/json", "", "", session)
		if code != http.StatusOK {
			t.Fatalf("session GET %s = %d: %.200s", p, code, body)
		}
		var vm map[string]any
		if err := json.Unmarshal([]byte(body), &vm); err != nil {
			t.Fatalf("decode %s: %v", p, err)
		}
		sb, _ := vm["Sidebar"].(map[string]any)
		if sb["HumanAuthenticated"] == true {
			t.Errorf("GET %s: HumanAuthenticated = true without a human session", p)
		}
		if uiReadOnlyFlag(t, body) {
			t.Errorf("GET %s: ReadOnly = true on writable server", p)
		}
	}
}

func TestUIAPIPOSTMutationsReturnJSON(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	human := mintHumanSessionClient(t, ts, srv)
	prop, err := h.CreatePolicyProposal(hub.CreatePolicyProposalInput{
		Project: "proj", Title: "Trust dave", ProposedBy: "project:proj/agent",
	})
	if err != nil {
		t.Fatalf("CreatePolicyProposal: %v", err)
	}
	path := "/v1/ui/outbox/proposals/" + prop.ID + "/approve"

	// Without a human session the additive route refuses with JSON and changes nothing.
	resp := postUIMutation(t, ts.Client(), ts, path, url.Values{"redirect": {"/outbox"}}, false)
	body := readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, `"code":"human_approval_required"`) {
		t.Fatalf("anonymous /v1/ui approve = %d %s, want 403 human_approval_required JSON", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("anonymous /v1/ui approve Content-Type = %q, want JSON", ct)
	}

	// A human session gets a structured JSON success, even without Accept: application/json.
	resp = postUIMutation(t, human, ts, path, url.Values{"redirect": {"/outbox"}}, false)
	body = readBody(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/v1/ui approve = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var okBody struct {
		OK       bool   `json:"ok"`
		Redirect string `json:"redirect"`
	}
	if err := json.Unmarshal([]byte(body), &okBody); err != nil || !okBody.OK || okBody.Redirect != "/outbox" {
		t.Fatalf("/v1/ui approve body = %s, want ok=true redirect=/outbox", body)
	}

	// Repeating the approval yields the structured JSON error shape.
	resp = postUIMutation(t, human, ts, path, url.Values{"redirect": {"/outbox"}}, true)
	body = readBody(t, resp)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("/v1/ui repeat approve = %d, want 409; body=%s", resp.StatusCode, body)
	}
	var errBody struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &errBody); err != nil || errBody.Code != "conflict" || errBody.Error == "" {
		t.Fatalf("/v1/ui repeat approve body = %s, want code=conflict", body)
	}

	// Cross-origin requests are refused by the same CSRF guard as /ui/*.
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/ui/outbox/proposals/"+prop.ID+"/reject", strings.NewReader(""))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err = human.Do(req)
	if err != nil {
		t.Fatalf("cross-origin POST: %v", err)
	}
	body = readBody(t, resp)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "csrf") && !strings.Contains(body, "cross-origin") {
		t.Fatalf("cross-origin /v1/ui reject = %d %s, want 403 CSRF refusal", resp.StatusCode, body)
	}
}

// TestUIAPIServerTimingMatchesHTMLPages checks that the four /v1/ui views whose HTML pages carry
// Server-Timing carry it too, and the three whose HTML pages carry none still carry none.
func TestUIAPIServerTimingMatchesHTMLPages(t *testing.T) {
	t.Parallel()
	rwTS, token, h := newTestServerWithWebAuth(t, config.WebAuthConfig{}, false)
	ticketID := seedWebAuthTicket(t, rwTS, token)
	ts, _ := newUIReadOnlyServer(t, h)

	withTiming := []string{"/v1/ui/board", "/v1/ui/tickets/" + ticketID, "/v1/ui/surveys", "/v1/ui/outbox"}
	for _, p := range withTiming {
		code, body, hdr := uiGet(t, ts.Client(), ts.URL+p, token, "")
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", p, code, body)
		}
		assertServerTimingHeader(t, hdr.Get("Server-Timing"))
	}
	for _, p := range []string{"/v1/ui/sidings", "/v1/ui/roadmap", "/v1/ui/feedback"} {
		code, body, hdr := uiGet(t, ts.Client(), ts.URL+p, token, "")
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", p, code, body)
		}
		if got := hdr.Get("Server-Timing"); got != "" {
			t.Errorf("GET %s Server-Timing = %q, want none", p, got)
		}
	}
}

// TestUIRoadmapCarriesDocBodies checks that /v1/ui/roadmap includes each readable doc's body so the
// SPA can show the document instead of metadata only.
func TestUIRoadmapCarriesDocBodies(t *testing.T) {
	t.Parallel()
	ts, token, h := newTestServerWithWebAuth(t, config.WebAuthConfig{}, false)
	seedUIProject(t, ts, token, "alpha")
	const body = "# Plan\n\nShip the viewer."
	if _, err := h.SyncDocs("alpha", model.DocsSnapshot{Project: "alpha", ContentHash: "h", SyncedAt: time.Now().UTC().Truncate(time.Second),
		Docs: []model.DocEntry{{RepoPath: "docs/plan.md", Title: "Plan", Visibility: "public", ContentHash: "h", Body: body}}}); err != nil {
		t.Fatalf("SyncDocs: %v", err)
	}
	code, raw, _ := uiGet(t, ts.Client(), ts.URL+"/v1/ui/roadmap?project=alpha", token, "")
	if code != http.StatusOK {
		t.Fatalf("GET /v1/ui/roadmap = %d: %s", code, raw)
	}
	var view web.RoadmapData
	if err := json.Unmarshal([]byte(raw), &view); err != nil {
		t.Fatalf("decode roadmap view: %v", err)
	}
	for _, sec := range view.Sections {
		for _, d := range sec.Docs {
			if d.RepoPath == "docs/plan.md" {
				if d.Body != body {
					t.Fatalf("doc body = %q, want %q", d.Body, body)
				}
				return
			}
		}
	}
	t.Fatalf("docs/plan.md missing from roadmap sections: %s", raw)
}

// uiNeedsYouRows decodes the NeedsYou strip of a /v1/ui/board view model into ticket objects.
func uiNeedsYouRows(t *testing.T, body string) []map[string]any {
	t.Helper()
	var m struct {
		NeedsYou            []struct{ Ticket map[string]any } `json:"NeedsYou"`
		NeedsYouUnavailable bool                              `json:"NeedsYouUnavailable"`
	}
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("decode board: %v", err)
	}
	if m.NeedsYouUnavailable {
		t.Fatalf("NeedsYouUnavailable = true on a healthy queue")
	}
	out := make([]map[string]any, 0, len(m.NeedsYou))
	for _, row := range m.NeedsYou {
		out = append(out, row.Ticket)
	}
	return out
}

// uiNeedsYouIDs returns the ids of the rows, in order.
func uiNeedsYouIDs(rows []map[string]any) []string {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		id, _ := r["id"].(string)
		ids = append(ids, id)
	}
	return ids
}

func TestUIBoardNeedsYouMatchesAttentionSelector(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	ranked := fileRequestAs(t, ts, "tok-rep", "alpha", "ranked", 2)
	top := fileRequestAs(t, ts, "tok-rep", "alpha", "top", 1)
	plain := fileRequestAs(t, ts, "tok-rep", "alpha", "plain", nil)
	if _, _, err := h.FileRequest(hub.FileRequestInput{
		Ticket:    hub.CreateTicketInput{Project: "beta", Kind: "question", Title: "beta-req", Actor: "a"},
		Type:      model.RequestTypeDecision,
		Principal: "participant:beta-bot",
	}); err != nil {
		t.Fatalf("file beta request: %v", err)
	}
	client := ts.Client()

	for _, tc := range []struct {
		name, board, attention string
	}{
		{"global", "/v1/ui/board", "/v1/attention?human=1"},
		{"project", "/v1/ui/board?project=alpha", "/v1/attention?human=1&project=alpha"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, body, _ := uiGet(t, client, ts.URL+tc.board, "tok-rep", "")
			if code != http.StatusOK {
				t.Fatalf("GET %s = %d: %s", tc.board, code, body)
			}
			rows := uiNeedsYouRows(t, body)
			acode, abody := doBindingReq(t, ts, http.MethodGet, tc.attention, "tok-rep", "", nil)
			if acode != http.StatusOK {
				t.Fatalf("GET %s = %d %v", tc.attention, acode, abody)
			}
			want := needsYouIDs(t, abody, "needs_you")
			got := uiNeedsYouIDs(rows)
			if !slices.Equal(got, want) {
				t.Fatalf("NeedsYou ids = %v, want attention order %v", got, want)
			}
			if !slices.Contains(got, ranked) || !slices.Contains(got, top) || !slices.Contains(got, plain) {
				t.Fatalf("NeedsYou ids = %v, want alpha requests %s %s %s", got, ranked, top, plain)
			}
			if got[0] != top || got[1] != ranked {
				t.Errorf("rank order = %v, want ranked 1 then 2 before unranked", got)
			}
			for i, r := range rows {
				req, ok := r["request"].(map[string]any)
				if !ok || req["type"] != "decision" {
					t.Errorf("row %d request = %v, want decision block", i, r["request"])
				}
				if _, ok := r["self_filed"].(bool); !ok {
					t.Errorf("row %d self_filed missing: %v", i, r)
				}
				if _, ok := r["all_dependencies_fulfilled"].(bool); !ok {
					t.Errorf("row %d all_dependencies_fulfilled missing: %v", i, r)
				}
			}
		})
	}

	// A read-only viewer gets the same rows, in the same order, with the same redaction as the selector.
	for _, board := range []string{"/v1/ui/board", "/v1/ui/board?project=alpha"} {
		attention := "/v1/attention?human=1"
		if strings.Contains(board, "project=") {
			attention += "&project=alpha"
		}
		_, body, _ := uiGet(t, client, ts.URL+board, "tok-view", "")
		rows := uiNeedsYouRows(t, body)
		acode, abody := doBindingReq(t, ts, http.MethodGet, attention, "tok-view", "", nil)
		if acode != http.StatusOK {
			t.Fatalf("viewer GET %s = %d %v", attention, acode, abody)
		}
		items, _ := abody["needs_you"].([]any)
		if len(rows) != len(items) {
			t.Fatalf("viewer %s rows = %d, selector = %d", board, len(rows), len(items))
		}
		for i := range rows {
			want, _ := items[i].(map[string]any)
			wantReq, _ := want["request"].(map[string]any)
			gotReq, _ := rows[i]["request"].(map[string]any)
			if fmt.Sprint(gotReq["requester"]) != fmt.Sprint(wantReq["requester"]) {
				t.Errorf("viewer %s row %d requester = %v, selector = %v", board, i, gotReq["requester"], wantReq["requester"])
			}
		}
	}

	// A project with no request tickets keeps an empty, available strip.
	code, body, _ := uiGet(t, client, ts.URL+"/v1/ui/board?project=beta", "tok-rep", "")
	if code == http.StatusOK && len(uiNeedsYouRows(t, body)) != 0 {
		t.Fatalf("beta NeedsYou under alpha-only token leaked rows: %s", body)
	}
}

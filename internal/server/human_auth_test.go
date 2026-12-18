package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func mintHumanSessionClient(t *testing.T, ts *httptest.Server, srv *Server) *http.Client {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/auth/human-code", nil)
	if err != nil {
		t.Fatalf("new human-code request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+srv.HumanToken())
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /v1/auth/human-code: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/auth/human-code = %d, want 200", resp.StatusCode)
	}
	var out struct {
		Code string `json:"code"`
		URL  string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode human-code response: %v", err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	exResp, err := client.Get(ts.URL + out.URL)
	if err != nil {
		t.Fatalf("GET %s: %v", out.URL, err)
	}
	_ = exResp.Body.Close()
	if exResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("GET %s = %d, want 303", out.URL, exResp.StatusCode)
	}
	return client
}

func TestHumanAuthTokenFileCreation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:0\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(dbPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	h, err := hub.New(&config.Config{
		StoreDir: storeDir,
		DBPath:   dbPath,
		Tokens:   []config.TokenEntry{{Name: "agent", Value: "agent-tok"}},
	}, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	srv, err := New(h, Options{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer func() { _ = srv.Close() }()

	tokPath := config.HumanTokenPath(cfgPath)
	info, err := os.Stat(tokPath)
	if err != nil {
		t.Fatalf("stat human.token: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("human.token mode = %o, want 0600", perm)
	}
	loaded, err := config.LoadHumanToken(tokPath)
	if err != nil {
		t.Fatalf("LoadHumanToken: %v", err)
	}
	if loaded != srv.HumanToken() || len(loaded) != 64 {
		t.Fatalf("loaded token mismatch or unexpected len %d", len(loaded))
	}
}

func TestHumanAuthCodeExchangeRollingCookieAndCSRF(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:0\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	tok := "fb_test_secret_token"
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	h, err := hub.New(&config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: tok}},
	}, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	srv, err := New(h, Options{ConfigPath: cfgPath, TrustActorHeader: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Agent bearer token cannot mint a human code.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/auth/human-code", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /v1/auth/human-code with agent token: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("agent token POST /v1/auth/human-code = %d, want 401", resp.StatusCode)
	}

	// Valid human.token mints single-use code.
	now := time.Unix(1700000000, 0)
	srv.humanClock = func() time.Time { return now }

	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/auth/human-code", nil)
	req.Header.Set("Authorization", "Bearer "+srv.HumanToken())
	resp, err = ts.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /v1/auth/human-code: %v", err)
	}
	var codeResp struct {
		Code string `json:"code"`
		URL  string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&codeResp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || codeResp.Code == "" || !strings.HasPrefix(codeResp.URL, "/auth/human?code=") {
		t.Fatalf("unexpected human-code response: status=%d %+v", resp.StatusCode, codeResp)
	}

	// Exchange sets permanent rolling HttpOnly SameSite=Strict cookie and redirects 303 to /outbox.
	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	exResp, err := noRedirect.Get(ts.URL + codeResp.URL)
	if err != nil {
		t.Fatalf("GET %s: %v", codeResp.URL, err)
	}
	_ = exResp.Body.Close()
	if exResp.StatusCode != http.StatusSeeOther || exResp.Header.Get("Location") != "/outbox" {
		t.Fatalf("exchange = %d loc=%q, want 303 /outbox", exResp.StatusCode, exResp.Header.Get("Location"))
	}
	var sessionCookie *http.Cookie
	for _, c := range exResp.Cookies() {
		if c.Name == humanSessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatalf("missing %s cookie", humanSessionCookieName)
	}
	if !sessionCookie.HttpOnly || sessionCookie.SameSite != http.SameSiteStrictMode || sessionCookie.MaxAge != humanSessionMaxAgeSecs {
		t.Fatalf("cookie attrs unexpected: %+v", sessionCookie)
	}

	// Code replay fails with 401.
	replayResp, err := noRedirect.Get(ts.URL + codeResp.URL)
	if err != nil {
		t.Fatalf("replay GET: %v", err)
	}
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replay = %d, want 401", replayResp.StatusCode)
	}

	// Expired code fails with 401.
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/v1/auth/human-code", nil)
	req.Header.Set("Authorization", "Bearer "+srv.HumanToken())
	resp, _ = ts.Client().Do(req)
	_ = json.NewDecoder(resp.Body).Decode(&codeResp)
	_ = resp.Body.Close()
	now = now.Add(humanCodeTTL + time.Second)
	expResp, _ := noRedirect.Get(ts.URL + codeResp.URL)
	_ = expResp.Body.Close()
	if expResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired code = %d, want 401", expResp.StatusCode)
	}

	// Rolling cookie refresh on GET /outbox after time advances.
	now = now.Add(24 * time.Hour)
	outboxReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/outbox", nil)
	outboxReq.AddCookie(sessionCookie)
	outboxResp, err := noRedirect.Do(outboxReq)
	if err != nil {
		t.Fatalf("GET /outbox: %v", err)
	}
	_ = outboxResp.Body.Close()
	if outboxResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /outbox = %d, want 200", outboxResp.StatusCode)
	}
	var refreshed *http.Cookie
	for _, c := range outboxResp.Cookies() {
		if c.Name == humanSessionCookieName {
			refreshed = c
		}
	}
	if refreshed == nil || refreshed.Value == sessionCookie.Value {
		t.Fatalf("expected refreshed %s cookie with updated timestamp, got %+v", humanSessionCookieName, refreshed)
	}

	// CSRF guard rejects cross-site Sec-Fetch-Site and mismatched Origin.
	csrfReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/ui/github/enable", strings.NewReader("redirect=/sidings"))
	csrfReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	csrfReq.Header.Set("Sec-Fetch-Site", "cross-site")
	csrfReq.AddCookie(refreshed)
	csrfResp, _ := noRedirect.Do(csrfReq)
	var errPayload map[string]any
	_ = json.NewDecoder(csrfResp.Body).Decode(&errPayload)
	_ = csrfResp.Body.Close()
	if csrfResp.StatusCode != http.StatusForbidden || errPayload["code"] != "human_approval_required" {
		t.Fatalf("cross-site CSRF = %d %v, want 403 human_approval_required", csrfResp.StatusCode, errPayload)
	}

	originReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/ui/github/enable", strings.NewReader("redirect=/sidings"))
	originReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	originReq.Header.Set("Origin", "https://evil.example")
	originReq.AddCookie(refreshed)
	originResp, _ := noRedirect.Do(originReq)
	_ = originResp.Body.Close()
	if originResp.StatusCode != http.StatusForbidden {
		t.Fatalf("mismatched Origin = %d, want 403", originResp.StatusCode)
	}
}

func TestHumanGatesRejectAgentTokensAndTailscaleHeader(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:0\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	h, err := hub.New(&config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens: []config.TokenEntry{
			{Name: "unscoped", Value: "unscoped-tok"},
			{Name: "scoped", Value: "scoped-tok", Project: "ext-lib"},
		},
		WebAuth: config.WebAuthConfig{
			Enabled:               true,
			TrustTailscaleHeader:  true,
			TailscaleAllowedUsers: []string{"matt@example.com"},
		},
		GitHubUpstream: config.GitHubUpstreamConfig{Enabled: true},
	}, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	srv, err := New(h, Options{ConfigPath: cfgPath, TrustActorHeader: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	_, _, _ = h.AdoptProject(hub.AdoptProjectInput{
		Slug:        "ext-lib",
		Type:        model.BoardTypeExternal,
		Repo:        "owner/ext-lib",
		DisplayName: "ext-lib",
	})
	tk, _, _ := h.CreateTicket(hub.CreateTicketInput{
		Project: "ext-lib",
		Kind:    "bug",
		Title:   "Gate test",
		Actor:   "project:ext-lib/agent",
	})

	routes := []struct {
		method string
		path   string
		body   string
		ct     string
	}{
		{http.MethodPost, "/ui/outbox/" + tk.DisplayID() + "/c1/approve", "", "application/x-www-form-urlencoded"},
		{http.MethodPost, "/ui/outbox/" + tk.DisplayID() + "/c1/reject", "", "application/x-www-form-urlencoded"},
		{http.MethodPost, "/ui/github/enable", "redirect=/sidings", "application/x-www-form-urlencoded"},
		{http.MethodPost, "/v1/tickets/" + tk.DisplayID() + "/upstream", `{"approved_by":"human:matt"}`, "application/json"},
	}

	for _, rt := range routes {
		for _, tc := range []struct {
			name    string
			headers map[string]string
			cookie  *http.Cookie
		}{
			{
				name:    "unscoped agent bearer + human X-Actor",
				headers: map[string]string{"Authorization": "Bearer unscoped-tok", "X-Actor": "human:matt"},
			},
			{
				name:    "project-scoped token + X-Scope-Project",
				headers: map[string]string{"Authorization": "Bearer scoped-tok", "X-Scope-Project": "ext-lib"},
			},
			{
				name:    "Tailscale-User-Login without human cookie",
				headers: map[string]string{"Tailscale-User-Login": "matt@example.com"},
			},
			{
				name:   "read-only web login cookie without human cookie",
				cookie: &http.Cookie{Name: config.DefaultWebAuthCookieName, Value: "unscoped-tok"},
			},
		} {
			req, _ := http.NewRequest(rt.method, ts.URL+rt.path, bytes.NewBufferString(rt.body))
			req.Header.Set("Content-Type", rt.ct)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			if tc.cookie != nil {
				req.AddCookie(tc.cookie)
			}
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatalf("%s %s (%s): %v", rt.method, rt.path, tc.name, err)
			}
			var payload map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&payload)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden || payload["code"] != "human_approval_required" {
				t.Fatalf("%s %s (%s) = %d %v, want 403 human_approval_required", rt.method, rt.path, tc.name, resp.StatusCode, payload)
			}
		}
	}

	// Confirm the /outbox page itself still loads with the human session cookie under web_auth.
	humanClient := mintHumanSessionClient(t, ts, srv)
	resp, err := humanClient.Get(ts.URL + "/outbox")
	if err != nil {
		t.Fatalf("GET /outbox with human session: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /outbox with human session = %d, want 200", resp.StatusCode)
	}

	// Sanity check form submit with human cookie on /ui/github/enable.
	enResp, err := humanClient.PostForm(ts.URL+"/ui/github/enable", url.Values{"redirect": {"/sidings"}})
	if err != nil {
		t.Fatalf("POST /ui/github/enable with human session: %v", err)
	}
	_ = enResp.Body.Close()
	if enResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /ui/github/enable with human session = %d, want 303", enResp.StatusCode)
	}
}

func TestHumanAuthPrefetchSignedInRedirectAndHTMLRecovery(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:0\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	h, err := hub.New(&config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	srv, err := New(h, Options{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	mintCode := func() string {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/auth/human-code", nil)
		req.Header.Set("Authorization", "Bearer "+srv.humanToken)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("POST /v1/auth/human-code: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		var body map[string]string
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatalf("decode code: %v", err)
		}
		return body["code"]
	}

	noRedirect := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	code := mintCode()

	// 1. HEAD and prefetch requests must NOT consume the single-use code.
	for _, tc := range []struct {
		name    string
		method  string
		headers map[string]string
	}{
		{name: "HEAD", method: http.MethodHead},
		{name: "Sec-Purpose prefetch", method: http.MethodGet, headers: map[string]string{"Sec-Purpose": "prefetch"}},
		{name: "Purpose prefetch", method: http.MethodGet, headers: map[string]string{"Purpose": "prefetch"}},
	} {
		req, _ := http.NewRequest(tc.method, ts.URL+"/auth/human?code="+url.QueryEscape(code), nil)
		for k, v := range tc.headers {
			req.Header.Set(k, v)
		}
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatalf("%s /auth/human: %v", tc.name, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("%s /auth/human = %d, want 204", tc.name, resp.StatusCode)
		}
	}

	// 2. Real browser GET now succeeds with 303 -> /outbox and sets cookie.
	resp, err := noRedirect.Get(ts.URL + "/auth/human?code=" + url.QueryEscape(code))
	if err != nil {
		t.Fatalf("GET /auth/human: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/outbox" {
		t.Fatalf("GET /auth/human = %d loc=%q, want 303 /outbox", resp.StatusCode, resp.Header.Get("Location"))
	}
	var sessionCookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == humanSessionCookieName {
			sessionCookie = c
		}
	}
	if sessionCookie == nil {
		t.Fatal("expected flapboard_human_session cookie")
	}

	// 3. Repeat GET /auth/human with the same code from an already signed-in browser redirects 303 -> /outbox.
	repeatReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/auth/human?code="+url.QueryEscape(code), nil)
	repeatReq.AddCookie(sessionCookie)
	repeatResp, err := noRedirect.Do(repeatReq)
	if err != nil {
		t.Fatalf("repeat GET /auth/human with cookie: %v", err)
	}
	_ = repeatResp.Body.Close()
	if repeatResp.StatusCode != http.StatusSeeOther || repeatResp.Header.Get("Location") != "/outbox" {
		t.Fatalf("repeat GET /auth/human with cookie = %d loc=%q, want 303 /outbox", repeatResp.StatusCode, repeatResp.Header.Get("Location"))
	}

	// 4. Expired/used code without cookie: Accept: text/html returns readable 401 HTML recovery page;
	// non-HTML returns JSON 401 invalid_code.
	htmlReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/auth/human?code="+url.QueryEscape(code), nil)
	htmlReq.Header.Set("Accept", "text/html,application/xhtml+xml")
	htmlResp, err := noRedirect.Do(htmlReq)
	if err != nil {
		t.Fatalf("GET /auth/human HTML error: %v", err)
	}
	htmlBody, _ := io.ReadAll(htmlResp.Body)
	_ = htmlResp.Body.Close()
	if htmlResp.StatusCode != http.StatusUnauthorized || !strings.Contains(htmlResp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("HTML recovery = %d ct=%q, want 401 text/html", htmlResp.StatusCode, htmlResp.Header.Get("Content-Type"))
	}
	if !strings.Contains(string(htmlBody), "flapboard auth browser") {
		t.Fatalf("HTML recovery missing flapboard auth browser guidance: %s", string(htmlBody))
	}

	apiResp, err := noRedirect.Get(ts.URL + "/auth/human?code=" + url.QueryEscape(code))
	if err != nil {
		t.Fatalf("GET /auth/human JSON error: %v", err)
	}
	var errPayload map[string]any
	_ = json.NewDecoder(apiResp.Body).Decode(&errPayload)
	_ = apiResp.Body.Close()
	if apiResp.StatusCode != http.StatusUnauthorized || errPayload["code"] != "invalid_code" {
		t.Fatalf("JSON error = %d %v, want 401 invalid_code", apiResp.StatusCode, errPayload)
	}
}

func FuzzHumanSessionCookie(f *testing.F) {
	srv := &Server{
		humanToken: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	now := time.Unix(1700000000, 0)
	valid := srv.signHumanSessionCookie(now)

	f.Add(valid)
	f.Add("")
	f.Add("v1.0.deadbeef")
	f.Add("v2.1700000000.deadbeef")
	f.Add("v1.notanumber.deadbeef")
	f.Add(valid + "x")

	f.Fuzz(func(t *testing.T, raw string) {
		_, ok := srv.verifyHumanSessionValue(raw, now)
		if ok && raw != valid {
			// Any other valid string must have a valid v1.<ts>.<hmac> for this token.
			parts := strings.Split(raw, ".")
			if len(parts) != 3 || parts[0] != humanCookieVersion {
				t.Fatalf("accepted malformed cookie %q", raw)
			}
		}
	})
}

func TestCheckSameOriginCSRF(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		host   string
		sfs    string
		origin string
		want   bool
	}{
		{
			name:   "same-origin with Origin null (no-referrer form POST)",
			host:   "127.0.0.1:8311",
			sfs:    "same-origin",
			origin: "null",
			want:   true,
		},
		{
			name:   "Origin null without Sec-Fetch-Site",
			host:   "127.0.0.1:8311",
			origin: "null",
			want:   false,
		},
		{
			name:   "Origin null with Sec-Fetch-Site none",
			host:   "127.0.0.1:8311",
			sfs:    "none",
			origin: "null",
			want:   false,
		},
		{
			name:   "Origin null with Sec-Fetch-Site cross-site",
			host:   "127.0.0.1:8311",
			sfs:    "cross-site",
			origin: "null",
			want:   false,
		},
		{
			name:   "same-origin with mismatched Origin",
			host:   "127.0.0.1:8311",
			sfs:    "same-origin",
			origin: "https://evil.example",
			want:   false,
		},
		{
			name:   "same-origin with matching Origin",
			host:   "127.0.0.1:8311",
			sfs:    "same-origin",
			origin: "http://127.0.0.1:8311",
			want:   true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, "http://"+tc.host+"/ui/outbox/FLAPBOARD-10/c4/approve", nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			req.Host = tc.host
			if tc.sfs != "" {
				req.Header.Set("Sec-Fetch-Site", tc.sfs)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if got := checkSameOriginCSRF(req); got != tc.want {
				t.Fatalf("checkSameOriginCSRF() = %v, want %v (sfs=%q origin=%q host=%q)", got, tc.want, tc.sfs, tc.origin, tc.host)
			}
		})
	}
}

func TestWebUIHumanAuthStatusBadge(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:0\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	h, err := hub.New(&config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: "agent-tok"}},
	}, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Actor: "human",
		Title: "Badge test ticket",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	srv, err := New(h, Options{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	pages := []string{
		"/",
		"/tickets/" + tk.ID,
		"/outbox",
		"/sidings",
		"/surveys",
		"/feedback",
	}

	wantHint := "flapboard auth browser --url " + ts.URL

	// 1. Unverified browser requests show "Allegedly a Bot (unverified)" and exact --url origin hint.
	for _, path := range pages {
		t.Run("unverified"+path, func(t *testing.T) {
			resp, err := ts.Client().Get(ts.URL + path)
			if err != nil {
				t.Fatalf("GET %s: %v", path, err)
			}
			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				t.Fatalf("read body %s: %v", path, err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s = %d, want 200", path, resp.StatusCode)
			}
			htmlStr := string(body)
			if !strings.Contains(htmlStr, "Allegedly a Bot (unverified)") {
				t.Fatalf("GET %s missing unverified badge", path)
			}
			if !strings.Contains(htmlStr, wantHint) {
				t.Fatalf("GET %s missing %q hint", path, wantHint)
			}
			if strings.Contains(htmlStr, "Certified Human") {
				t.Fatalf("GET %s unexpectedly rendered Certified Human without session cookie", path)
			}
		})
	}

	// 2. Forwarded origin headers are reflected in the --url hint.
	t.Run("forwarded_origin", func(t *testing.T) {
		req, err := http.NewRequest(http.MethodGet, ts.URL+"/outbox", nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("X-Forwarded-Proto", "https")
		req.Header.Set("X-Forwarded-Host", "flapboard.example.test:8443")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("GET /outbox forwarded: %v", err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		wantFwd := "flapboard auth browser --url https://flapboard.example.test:8443"
		if !strings.Contains(string(body), wantFwd) {
			t.Fatalf("forwarded GET /outbox missing %q", wantFwd)
		}
	})

	// 3. Verified human session cookie renders "Certified Human" across all six pages.
	humanClient := mintHumanSessionClient(t, ts, srv)
	for _, path := range pages {
		t.Run("verified"+path, func(t *testing.T) {
			resp, err := humanClient.Get(ts.URL + path)
			if err != nil {
				t.Fatalf("GET %s with human cookie: %v", path, err)
			}
			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				t.Fatalf("read body %s: %v", path, err)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s with human cookie = %d, want 200", path, resp.StatusCode)
			}
			htmlStr := string(body)
			if !strings.Contains(htmlStr, "Certified Human") {
				t.Fatalf("GET %s with human cookie missing Certified Human badge", path)
			}
			if strings.Contains(htmlStr, "Allegedly a Bot (unverified)") {
				t.Fatalf("GET %s with human cookie unexpectedly rendered unverified badge", path)
			}
			if strings.Contains(htmlStr, "flapboard auth browser --url") {
				t.Fatalf("GET %s with human cookie unexpectedly rendered --url auth hint", path)
			}
		})
	}
}

func TestHumanApprovalRequiredHTMLForBrowserAndJSONForAPI(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:0\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	h, err := hub.New(&config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens: []config.TokenEntry{
			{Name: "agent", Value: "agent-tok"},
		},
		GitHubUpstream: config.GitHubUpstreamConfig{Enabled: true},
	}, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	srv, err := New(h, Options{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	_, _, _ = h.AdoptProject(hub.AdoptProjectInput{
		Slug:        "ext-lib",
		Type:        model.BoardTypeExternal,
		Repo:        "owner/ext-lib",
		DisplayName: "ext-lib",
	})
	tk, _, _ := h.CreateTicket(hub.CreateTicketInput{
		Project: "ext-lib",
		Kind:    "bug",
		Title:   "Browser 403 test",
		Actor:   "project:ext-lib/agent",
	})

	routes := []struct {
		method string
		path   string
		body   string
		ct     string
	}{
		{http.MethodPost, "/ui/outbox/tickets/" + tk.DisplayID() + "/admit", "", "application/x-www-form-urlencoded"},
		{http.MethodPost, "/ui/outbox/" + tk.DisplayID() + "/c1/approve", "", "application/x-www-form-urlencoded"},
		{http.MethodPost, "/ui/github/enable", "redirect=/sidings", "application/x-www-form-urlencoded"},
		{http.MethodPost, "/v1/tickets/" + tk.DisplayID() + "/upstream", `{"approved_by":"human:matt"}`, "application/json"},
	}

	// Browser requests (Accept: text/html) get friendly HTML 403 with exact --url <origin>.
	for _, rt := range routes {
		for _, tc := range []struct {
			name       string
			host       string
			proto      string
			accept     string
			wantOrigin string
		}{
			{
				name:       "default test server origin",
				accept:     "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
				wantOrigin: ts.URL,
			},
			{
				name:       "localhost origin",
				host:       "localhost:8311",
				accept:     "text/html",
				wantOrigin: "http://localhost:8311",
			},
			{
				name:       "https via X-Forwarded-Proto",
				host:       "localhost:8443",
				proto:      "https",
				accept:     "text/html",
				wantOrigin: "https://localhost:8443",
			},
		} {
			req, err := http.NewRequest(rt.method, ts.URL+rt.path, bytes.NewBufferString(rt.body))
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			req.Header.Set("Content-Type", rt.ct)
			req.Header.Set("Accept", tc.accept)
			if tc.host != "" {
				req.Host = tc.host
			}
			if tc.proto != "" {
				req.Header.Set("X-Forwarded-Proto", tc.proto)
			}
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatalf("%s %s (%s): %v", rt.method, rt.path, tc.name, err)
			}
			bodyBytes, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("%s %s (%s) status = %d, want 403", rt.method, rt.path, tc.name, resp.StatusCode)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
				t.Fatalf("%s %s (%s) Content-Type = %q, want text/html", rt.method, rt.path, tc.name, ct)
			}
			wantCmd := "flapboard auth browser --url " + tc.wantOrigin
			if !strings.Contains(string(bodyBytes), wantCmd) {
				t.Fatalf("%s %s (%s) body missing %q:\n%s", rt.method, rt.path, tc.name, wantCmd, string(bodyBytes))
			}
		}
	}

	// JSON API callers (without Accept: text/html) still receive JSON 403 human_approval_required.
	for _, rt := range routes {
		for _, accept := range []string{"", "application/json", "*/*"} {
			req, err := http.NewRequest(rt.method, ts.URL+rt.path, bytes.NewBufferString(rt.body))
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			req.Header.Set("Content-Type", rt.ct)
			req.Header.Set("Authorization", "Bearer agent-tok")
			if accept != "" {
				req.Header.Set("Accept", accept)
			}
			resp, err := ts.Client().Do(req)
			if err != nil {
				t.Fatalf("%s %s (accept=%q): %v", rt.method, rt.path, accept, err)
			}
			var payload map[string]any
			decodeErr := json.NewDecoder(resp.Body).Decode(&payload)
			_ = resp.Body.Close()

			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("%s %s (accept=%q) status = %d, want 403", rt.method, rt.path, accept, resp.StatusCode)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
				t.Fatalf("%s %s (accept=%q) Content-Type = %q, want application/json", rt.method, rt.path, accept, ct)
			}
			if decodeErr != nil || payload["code"] != "human_approval_required" {
				t.Fatalf("%s %s (accept=%q) payload = %v (err=%v), want code=human_approval_required", rt.method, rt.path, accept, payload, decodeErr)
			}
		}
	}
}

func TestLoopbackIPRedirectsBrowsersToLocalhost(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, method, host, path, accept, xfh string
		want                                  string
	}{
		{"ipv4 browser", "GET", "127.0.0.1:8311", "/auth/human?code=abc", "text/html", "", "http://localhost:8311/auth/human?code=abc"},
		{"ipv6 browser", "GET", "[::1]:8311", "/outbox", "text/html,*/*", "", "http://localhost:8311/outbox"},
		{"localhost untouched", "GET", "localhost:8311", "/", "text/html", "", ""},
		{"api untouched", "GET", "127.0.0.1:8311", "/v1/tickets", "text/html", "", ""},
		{"json client untouched", "GET", "127.0.0.1:8311", "/", "application/json", "", ""},
		{"post untouched", "POST", "127.0.0.1:8311", "/outbox", "text/html", "", ""},
		{"proxied untouched", "GET", "127.0.0.1:8311", "/", "text/html", "hub.example", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, nil)
			r.Host = tc.host
			r.Header.Set("Accept", tc.accept)
			if tc.xfh != "" {
				r.Header.Set("X-Forwarded-Host", tc.xfh)
			}
			got, ok := canonicalLoopbackURL(r)
			if tc.want == "" {
				if ok {
					t.Fatalf("unexpected redirect to %q", got)
				}
				return
			}
			if !ok || got != tc.want {
				t.Fatalf("got (%q,%v), want %q", got, ok, tc.want)
			}
		})
	}
}

func TestCanonicalLocalhostOptionGatesRedirect(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{false, true} {
		ts, _, h := newTestServer(t, false)
		ts.Close()
		srv, err := New(h, Options{CanonicalLocalhost: on})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = "127.0.0.1:8311"
		r.Header.Set("Accept", "text/html")
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, r)
		if got := rec.Code == http.StatusTemporaryRedirect; got != on {
			t.Fatalf("CanonicalLocalhost=%v: redirected=%v (code %d)", on, got, rec.Code)
		}
		if on && rec.Header().Get("Location") != "http://localhost:8311/" {
			t.Fatalf("Location = %q", rec.Header().Get("Location"))
		}
	}
}

func TestGitHubStatusProbeIsCachedSoPageLoadsDoNotSpendAPIQuota(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	authCalls := 0
	runner := fakeServerGHRunner{fn: func(args ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case len(args) == 1 && args[0] == "--version":
			return []byte("gh version 2.60.0\n"), nil
		case len(args) >= 2 && args[0] == "auth" && args[1] == "status":
			authCalls++
			return []byte("Logged in to github.com account octocat (keyring)\n"), nil
		}
		return nil, io.EOF
	}}
	_, _, h := newTestServer(t, false)
	srv, err := New(h, Options{GitHubRunner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	for i := 0; i < 5; i++ {
		st := srv.probeGitHubStatus(context.Background(), "")
		if !st.GHAuthenticated || st.GHUser != "octocat" {
			t.Fatalf("probe %d = %+v", i, st)
		}
	}
	if authCalls != 1 {
		t.Fatalf("gh auth status ran %d times for 5 page loads, want 1 (it calls the GitHub API)", authCalls)
	}
}

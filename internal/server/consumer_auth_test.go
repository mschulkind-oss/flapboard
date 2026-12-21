package server

import (
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func newConsumerTestServer(t *testing.T, consumers []config.ConsumerConfig) (*Server, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(dbPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	h, err := hub.New(&config.Config{
		StoreDir: storeDir,
		DBPath:   dbPath,
		Tokens:   []config.TokenEntry{{Name: "agent", Value: "agent-tok"}},
		WebAuth:  config.WebAuthConfig{Consumers: consumers},
	}, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	srv, err := New(h, Options{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts
}

func mintConsumerClient(t *testing.T, ts *httptest.Server, srv *Server, principal string) *http.Client {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/auth/human-code?principal="+principal, nil)
	req.Header.Set("Authorization", "Bearer "+srv.HumanToken())
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mint %s = %d, want 200", principal, resp.StatusCode)
	}
	var out struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	exResp, err := client.Get(ts.URL + out.URL)
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	_ = exResp.Body.Close()
	if exResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("redeem = %d, want 303", exResp.StatusCode)
	}
	return client
}

func TestConsumerHumanMintAndCookieIdentity(t *testing.T) {
	t.Parallel()
	srv, ts := newConsumerTestServer(t, []config.ConsumerConfig{{Name: "hayley", Projects: []string{"demo"}}})

	for principal, want := range map[string]int{"human:nobody": http.StatusNotFound, "Bad.Name": http.StatusBadRequest} {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/auth/human-code?principal="+principal, nil)
		req.Header.Set("Authorization", "Bearer "+srv.HumanToken())
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("mint: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("mint %q = %d, want %d", principal, resp.StatusCode, want)
		}
	}

	client := mintConsumerClient(t, ts, srv, "human:hayley")
	u, _ := http.NewRequest(http.MethodGet, ts.URL, nil)
	var cookieVal string
	for _, c := range client.Jar.Cookies(u.URL) {
		if c.Name == humanSessionCookieName {
			cookieVal = c.Value
		}
	}
	if !strings.HasPrefix(cookieVal, "v2.") || !strings.Contains(cookieVal, ".hayley.") {
		t.Fatalf("consumer cookie = %q, want v2.<unix>.hayley.<hmac>", cookieVal)
	}

	req, _ := http.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: humanSessionCookieName, Value: cookieVal})
	if !srv.hasValidHumanSession(req) {
		t.Fatal("consumer cookie should grant shared read access")
	}
	if srv.hasAdminHumanSession(req) {
		t.Fatal("consumer cookie must not grant admin human approval")
	}
	p := srv.principalFromRequest(req)
	if p.Kind != policy.PrincipalConsumer || p.IsHuman || p.ID != "human:hayley" {
		t.Fatalf("principal = %+v, want consumer human:hayley, IsHuman=false", p)
	}

	// Refresh keeps the v2 identity and never promotes to v1.
	rec := httptest.NewRecorder()
	srv.setHumanSessionCookie(rec, req)
	if got := rec.Result().Cookies(); len(got) != 1 || !strings.HasPrefix(got[0].Value, "v2.") || !strings.Contains(got[0].Value, ".hayley.") {
		t.Fatalf("refreshed cookie = %+v, want v2 hayley", got)
	}
}

func TestConsumerRevokedWhenRemovedFromConfig(t *testing.T) {
	t.Parallel()
	srv, ts := newConsumerTestServer(t, []config.ConsumerConfig{{Name: "hayley"}})
	client := mintConsumerClient(t, ts, srv, "hayley")
	u, _ := http.NewRequest(http.MethodGet, ts.URL, nil)
	var cookieVal string
	for _, c := range client.Jar.Cookies(u.URL) {
		if c.Name == humanSessionCookieName {
			cookieVal = c.Value
		}
	}
	now := time.Now()
	if _, ok := srv.verifyHumanSessionValue(cookieVal, now); !ok {
		t.Fatal("cookie should verify while hayley is configured")
	}
	srv.hub.Config().WebAuth.Consumers = nil
	if _, ok := srv.verifyHumanSessionValue(cookieVal, now); ok {
		t.Fatal("cookie must fail closed once hayley is removed from web_auth.consumers")
	}
	// Host admin v1 cookies stay valid regardless of consumers.
	v1 := srv.signHumanSessionCookie(now)
	if sess, ok := srv.verifyHumanSessionValue(v1, now); !ok || sess.consumer != "" {
		t.Fatal("v1 host-admin cookie must remain valid")
	}
}

func TestConsumerBoundProjectsFailClosed(t *testing.T) {
	t.Parallel()
	srv, _ := newConsumerTestServer(t, []config.ConsumerConfig{{Name: "scoped", Boundaries: []string{"work"}}})
	p, bound := srv.consumerReadPrincipal("scoped")
	if p.Kind == policy.PrincipalConsumer || bound == nil || len(bound) != 0 {
		t.Fatalf("scoped consumer with no matching projects must fail closed, got %+v %v", p, bound)
	}
}

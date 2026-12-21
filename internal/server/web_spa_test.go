package server

import (
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// spaFixture is a stand-in SPA bundle, so server tests never depend on whether
// `just web-sync` has run.
var spaFixture = fstest.MapFS{
	"index.html":    {Data: []byte(`<!doctype html><html><body><div id="root"></div><script type="module" src="/assets/app.js"></script></body></html>`)},
	"assets/app.js": {Data: []byte("console.log('spa');")},
}

// spaPagePatterns are the nine browser page routes that serve the shell.
var spaPagePatterns = []string{
	"/",
	"/tickets/TST-1",
	"/sidings",
	"/external",
	"/surveys",
	"/outbox",
	"/roadmap",
	"/projects/alpha/roadmap",
	"/feedback",
}

func newSPATestServer(t *testing.T, dist fs.FS, disableWebUI bool) *httptest.Server {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: dir + "/store",
		DBPath:   dir + "/flapboard.db",
		Tokens:   []config.TokenEntry{{Name: "test", Value: "fb_test_secret_token"}},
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
	srv, err := New(h, Options{
		HeartbeatInterval: 5 * time.Second,
		WebDist:           dist,
		DisableWebUI:      disableWebUI,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func spaGet(t *testing.T, ts *httptest.Server, path string) (*http.Response, string) {
	t.Helper()
	resp, err := ts.Client().Get(ts.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return resp, string(body)
}

func TestSPAPagesServeShellWithSecurityHeaders(t *testing.T) {
	t.Parallel()
	ts := newSPATestServer(t, spaFixture, false)
	for _, p := range spaPagePatterns {
		resp, body := spaGet(t, ts, p)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", p, resp.StatusCode)
		}
		if !strings.Contains(body, `id="root"`) {
			t.Fatalf("GET %s body missing SPA root: %q", p, body)
		}
		if got := resp.Header.Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Fatalf("GET %s Content-Type = %q", p, got)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("GET %s Cache-Control = %q", p, got)
		}
		if resp.Header.Get("Content-Security-Policy") == "" || resp.Header.Get("X-Frame-Options") != "DENY" {
			t.Fatalf("GET %s missing security headers: %v", p, resp.Header)
		}
	}
}

func TestSPAShellIdenticalForUnknownTicket(t *testing.T) {
	t.Parallel()
	ts := newSPATestServer(t, spaFixture, false)
	_, a := spaGet(t, ts, "/tickets/does-not-exist")
	_, b := spaGet(t, ts, "/tickets/TST-1")
	if a != b {
		t.Fatalf("shell differs between tickets:\n%q\n%q", a, b)
	}
}

func TestSPAAssets(t *testing.T) {
	t.Parallel()
	ts := newSPATestServer(t, spaFixture, false)
	resp, body := spaGet(t, ts, "/assets/app.js")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "spa") {
		t.Fatalf("GET /assets/app.js = %d %q", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("asset Cache-Control = %q", got)
	}
	for _, p := range []string{"/assets/missing.js", "/assets/", "/assets"} {
		if resp, _ := spaGet(t, ts, p); resp.StatusCode != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", p, resp.StatusCode)
		}
	}
}

func TestSPAMissingBundleAnswers503(t *testing.T) {
	t.Parallel()
	ts := newSPATestServer(t, fstest.MapFS{}, false)
	for _, p := range spaPagePatterns {
		resp, body := spaGet(t, ts, p)
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("GET %s = %d, want 503", p, resp.StatusCode)
		}
		if !strings.Contains(body, "just web-sync") {
			t.Fatalf("GET %s 503 body does not name just web-sync: %q", p, body)
		}
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Fatalf("GET %s 503 Cache-Control = %q", p, got)
		}
	}
}

func TestSPAUnknownAPIPathIsNotShell(t *testing.T) {
	t.Parallel()
	ts := newSPATestServer(t, spaFixture, false)
	resp, body := spaGet(t, ts, "/v1/does-not-exist")
	if strings.Contains(body, `id="root"`) {
		t.Fatalf("unknown /v1 path served the shell: %d %q", resp.StatusCode, body)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /v1/does-not-exist = %d, want 404", resp.StatusCode)
	}
}

func TestSPADisableWebUIRegistersNoRoutes(t *testing.T) {
	t.Parallel()
	ts := newSPATestServer(t, spaFixture, true)
	for _, p := range append([]string{"/assets/app.js"}, spaPagePatterns...) {
		resp, body := spaGet(t, ts, p)
		if strings.Contains(body, `id="root"`) || resp.StatusCode == http.StatusOK {
			t.Fatalf("GET %s served web UI with DisableWebUI: %d", p, resp.StatusCode)
		}
	}
}

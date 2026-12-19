package hub

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// publicRoadmapContentsJSON builds a GitHub Contents API file response body.
func publicRoadmapContentsJSON(t *testing.T, content []byte, mutate func(map[string]any)) string {
	t.Helper()
	body := map[string]any{
		"type":     "file",
		"encoding": "base64",
		"content":  base64.StdEncoding.EncodeToString(content),
		"sha":      "abc123",
		"html_url": "https://github.com/acme/roadmap/blob/main/docs/roadmap.md",
	}
	if mutate != nil {
		mutate(body)
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func newPublicRoadmapTestServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *HTTPPublicRoadmapFetcher) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv, &HTTPPublicRoadmapFetcher{APIBaseURL: srv.URL}
}

func TestHTTPPublicRoadmapFetcherSendsZeroCredentialsAndHeaders(t *testing.T) {
	var got *http.Request
	_, f := newPublicRoadmapTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(r.Context())
		_, _ = w.Write([]byte(publicRoadmapContentsJSON(t, []byte("# Roadmap\n"), nil)))
	})
	res, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{
		Repo: "acme/roadmap",
		Path: "docs/a b/roadmap.md",
		Ref:  "feat/x",
	})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got == nil {
		t.Fatal("no request reached server")
	}
	for _, h := range []string{"Authorization", "Cookie", "Proxy-Authorization"} {
		if v := got.Header.Get(h); v != "" {
			t.Errorf("header %s sent with value %q; want none", h, v)
		}
	}
	if got.Header.Get("If-None-Match") != "" {
		t.Errorf("If-None-Match sent on unconditional request")
	}
	if got.Header.Get("Accept") != "application/vnd.github+json" {
		t.Errorf("Accept = %q", got.Header.Get("Accept"))
	}
	if got.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
		t.Errorf("X-GitHub-Api-Version = %q", got.Header.Get("X-GitHub-Api-Version"))
	}
	if got.Header.Get("User-Agent") != "flapboard" {
		t.Errorf("User-Agent = %q", got.Header.Get("User-Agent"))
	}
	if got.Method != http.MethodGet {
		t.Errorf("method = %s", got.Method)
	}
	if want := "/repos/acme/roadmap/contents/docs/a%20b/roadmap.md"; got.URL.EscapedPath() != want {
		t.Errorf("escaped path = %q, want %q", got.URL.EscapedPath(), want)
	}
	if ref := got.URL.Query().Get("ref"); ref != "feat/x" {
		t.Errorf("ref query = %q, want feat/x", ref)
	}
	if string(res.Content) != "# Roadmap\n" {
		t.Errorf("content = %q", res.Content)
	}
}

func TestHTTPPublicRoadmapFetcherOmitsRefWhenEmpty(t *testing.T) {
	var rawQuery string
	_, f := newPublicRoadmapTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		rawQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(publicRoadmapContentsJSON(t, []byte("x"), nil)))
	})
	if _, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "roadmap.md"}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if rawQuery != "" {
		t.Errorf("query = %q, want empty", rawQuery)
	}
}

func TestHTTPPublicRoadmapFetcherDecodesBase64AndValidatesMetadata(t *testing.T) {
	payload := []byte("# Roadmap\n\nline two\n")
	enc := base64.StdEncoding.EncodeToString(payload)
	// Insert line breaks as GitHub does in its base64 payloads.
	wrapped := enc[:8] + "\n" + enc[8:16] + "\r\n" + enc[16:]
	_, f := newPublicRoadmapTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{
			"type":     "file",
			"encoding": "base64",
			"content":  wrapped,
			"sha":      " deadbeef ",
			"html_url": "https://github.com/acme/roadmap/blob/main/docs/roadmap.md",
		}
		_ = json.NewEncoder(w).Encode(body)
	})
	res, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "docs/roadmap.md"})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if string(res.Content) != string(payload) {
		t.Errorf("content = %q, want %q", res.Content, payload)
	}
	if res.Revision != "deadbeef" {
		t.Errorf("revision = %q, want trimmed sha", res.Revision)
	}
	if res.SourceURL != "https://github.com/acme/roadmap/blob/main/docs/roadmap.md" {
		t.Errorf("source url = %q", res.SourceURL)
	}
	if res.NotModified {
		t.Error("NotModified set on 200")
	}
}

func TestHTTPPublicRoadmapFetcherRejectsInvalidHTMLURL(t *testing.T) {
	cases := map[string]string{
		"userinfo":   "https://user:pw@github.com/acme/roadmap/blob/main/x.md",
		"javascript": "javascript:alert(1)",
		"ftp":        "ftp://github.com/acme/roadmap/blob/main/x.md",
	}
	for name, u := range cases {
		t.Run(name, func(t *testing.T) {
			_, f := newPublicRoadmapTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(publicRoadmapContentsJSON(t, []byte("x"), func(m map[string]any) { m["html_url"] = u })))
			})
			_, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "x.md"})
			if err == nil {
				t.Fatal("expected error for invalid html_url")
			}
		})
	}
}

func TestGitHubBlobURLSynthesis(t *testing.T) {
	if got := githubBlobURL("acme/roadmap", "docs/a#b.md", "main"); got != "https://github.com/acme/roadmap/blob/main/docs/a%23b.md" {
		t.Errorf("escaped path synthesis = %q", got)
	}
	if got := githubBlobURL("acme/roadmap", "docs/roadmap.md", "a?b"); got != "https://github.com/acme/roadmap/blob/a%3Fb/docs/roadmap.md" {
		t.Errorf("escaped ref synthesis = %q", got)
	}
	if got := githubBlobURL("acme/roadmap", "docs/roadmap.md", ""); got != "https://github.com/acme/roadmap/blob/HEAD/docs/roadmap.md" {
		t.Errorf("HEAD synthesis = %q", got)
	}
	if got := githubBlobURL("acme/roadmap", "docs/roadmap.md", "release/1"); got != "https://github.com/acme/roadmap/blob/release/1/docs/roadmap.md" {
		t.Errorf("ref synthesis = %q", got)
	}
}

func TestHTTPPublicRoadmapFetcherNotModifiedRules(t *testing.T) {
	t.Run("with if-none-match", func(t *testing.T) {
		var inm string
		_, f := newPublicRoadmapTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			inm = r.Header.Get("If-None-Match")
			w.Header().Set("ETag", `"v2"`)
			w.WriteHeader(http.StatusNotModified)
		})
		res, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md", ETag: `"v1"`})
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if inm != `"v1"` {
			t.Errorf("If-None-Match = %q", inm)
		}
		if !res.NotModified {
			t.Error("NotModified = false, want true")
		}
	})
	t.Run("without if-none-match", func(t *testing.T) {
		_, f := newPublicRoadmapTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotModified)
		})
		res, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md"})
		if err == nil || !strings.Contains(err.Error(), "public source returned HTTP 304 without If-None-Match") {
			t.Fatalf("err = %v, want 304-without-If-None-Match failure", err)
		}
		if res.NotModified {
			t.Error("NotModified set on failure")
		}
	})
}

func TestHTTPPublicRoadmapFetcherRedirects(t *testing.T) {
	t.Run("same host followed", func(t *testing.T) {
		var hits atomic.Int32
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				http.Redirect(w, r, srv.URL+"/repos/acme/roadmap/contents/moved.md", http.StatusMovedPermanently)
				return
			}
			_, _ = w.Write([]byte(publicRoadmapContentsJSON(t, []byte("moved"), nil)))
		}))
		t.Cleanup(srv.Close)
		f := &HTTPPublicRoadmapFetcher{APIBaseURL: srv.URL}
		res, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md"})
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if string(res.Content) != "moved" {
			t.Errorf("content = %q", res.Content)
		}
	})
	t.Run("cross host refused", func(t *testing.T) {
		other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(publicRoadmapContentsJSON(t, []byte("evil"), nil)))
		}))
		t.Cleanup(other.Close)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+"/x", http.StatusFound)
		}))
		t.Cleanup(srv.Close)
		f := &HTTPPublicRoadmapFetcher{APIBaseURL: srv.URL}
		_, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md"})
		if err == nil {
			t.Fatal("expected cross-host redirect to be refused")
		}
		if strings.Contains(err.Error(), "evil") {
			t.Errorf("error leaked body: %v", err)
		}
	})
	t.Run("too many redirects", func(t *testing.T) {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, srv.URL+"/loop", http.StatusFound)
		}))
		t.Cleanup(srv.Close)
		f := &HTTPPublicRoadmapFetcher{APIBaseURL: srv.URL}
		if _, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md"}); err == nil {
			t.Fatal("expected redirect loop to fail")
		}
	})
}

func TestHTTPPublicRoadmapFetcherRejectsBadPayloads(t *testing.T) {
	big := make([]byte, model.MaxSnapshotBytes+1)
	for i := range big {
		big[i] = 'a'
	}
	cases := []struct {
		name string
		body string
	}{
		{"dir", publicRoadmapContentsJSON(t, []byte("x"), func(m map[string]any) { m["type"] = "dir" })},
		{"symlink", publicRoadmapContentsJSON(t, []byte("x"), func(m map[string]any) { m["type"] = "symlink" })},
		{"non-base64", publicRoadmapContentsJSON(t, []byte("x"), func(m map[string]any) { m["encoding"] = "none" })},
		{"invalid base64", publicRoadmapContentsJSON(t, []byte("x"), func(m map[string]any) { m["content"] = "!!!not base64!!!" })},
		{"empty sha", publicRoadmapContentsJSON(t, []byte("x"), func(m map[string]any) { m["sha"] = "   " })},
		{"oversized decoded", publicRoadmapContentsJSON(t, big, nil)},
		{"invalid json", "{not json"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, f := newPublicRoadmapTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			})
			if _, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md"}); err == nil {
				t.Fatal("expected failure")
			}
		})
	}
}

func TestHTTPPublicRoadmapFetcherSanitizedFailures(t *testing.T) {
	const secretBody = "SECRET-BODY-LEAK-123"
	cases := []struct {
		name    string
		status  int
		headers map[string]string
		want    string
	}{
		{"404", http.StatusNotFound, nil, "public source unavailable or private (HTTP 404)"},
		{"401", http.StatusUnauthorized, nil, "public source denied unauthenticated access (HTTP 401)"},
		{"403", http.StatusForbidden, nil, "public source denied unauthenticated access (HTTP 403)"},
		{"403 rate limit remaining", http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "0"}, "public source rate-limited (HTTP 403)"},
		{"403 retry-after", http.StatusForbidden, map[string]string{"Retry-After": "60"}, "public source rate-limited (HTTP 403)"},
		{"429", http.StatusTooManyRequests, nil, "public source rate-limited (HTTP 429)"},
		{"500", http.StatusInternalServerError, nil, "public source returned HTTP 500"},
		{"503", http.StatusServiceUnavailable, nil, "public source returned HTTP 503"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, f := newPublicRoadmapTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(secretBody))
			})
			_, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md"})
			if err == nil {
				t.Fatal("expected error")
			}
			if err.Error() != tc.want {
				t.Errorf("err = %q, want %q", err.Error(), tc.want)
			}
			if strings.Contains(err.Error(), secretBody) {
				t.Errorf("error leaked raw body: %v", err)
			}
		})
	}
}

func TestHTTPPublicRoadmapFetcherRejectsNonGitHubRepo(t *testing.T) {
	f := &HTTPPublicRoadmapFetcher{APIBaseURL: "http://127.0.0.1:1"}
	if _, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "not a repo", Path: "r.md"}); err == nil {
		t.Fatal("expected invalid repo to fail before any request")
	}
}

func TestPublicRoadmapHubWiring(t *testing.T) {
	h := &Hub{}
	if _, ok := h.publicRoadmapFetcherOrDefault().(*HTTPPublicRoadmapFetcher); !ok {
		t.Fatal("default fetcher is not HTTPPublicRoadmapFetcher")
	}
	custom := &HTTPPublicRoadmapFetcher{APIBaseURL: "http://example.invalid"}
	h.SetPublicRoadmapFetcher(custom)
	if got := h.publicRoadmapFetcherOrDefault(); got != PublicRoadmapFetcher(custom) {
		t.Fatalf("fetcher = %v, want injected fetcher", got)
	}
	if _, ok := h.publicRoadmapCacheGet("acme"); ok {
		t.Fatal("cache unexpectedly populated")
	}
	entry := publicRoadmapCacheEntry{source: "acme/roadmap", path: "docs/roadmap.md", ref: "main", etag: `"v1"`, revision: "abc", sourceURL: "https://github.com/acme/roadmap/blob/main/docs/roadmap.md", contentHash: "h1"}
	h.publicRoadmapCacheSet("acme", entry)
	if got, ok := h.publicRoadmapCacheGet("acme"); !ok || got != entry {
		t.Fatalf("cache get = %+v, %v", got, ok)
	}
	h.publicRoadmapCacheClear("acme")
	if _, ok := h.publicRoadmapCacheGet("acme"); ok {
		t.Fatal("cache entry survived clear")
	}
}

func TestHTTPPublicRoadmapFetcherIgnoresInjectedCookieJar(t *testing.T) {
	var cookieHeaders []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookieHeaders = append(cookieHeaders, r.Header.Get("Cookie"))
		if r.URL.Path != "/repos/acme/roadmap/contents/r.md" {
			http.Redirect(w, r, srv.URL+"/repos/acme/roadmap/contents/r.md", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(publicRoadmapContentsJSON(t, []byte("ok"), nil)))
	}))
	t.Cleanup(srv.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(srv.URL)
	jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "secret"}})
	f := &HTTPPublicRoadmapFetcher{APIBaseURL: srv.URL, Client: &http.Client{Jar: jar}}
	if _, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md"}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(cookieHeaders) == 0 {
		t.Fatal("no requests observed")
	}
	for i, c := range cookieHeaders {
		if c != "" {
			t.Errorf("request %d sent cookie %q from injected jar", i, c)
		}
	}
}

// credentialRoundTripper adds credentials to every request it carries, as an injected client might.
type credentialRoundTripper struct{ next http.RoundTripper }

func (rt credentialRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	r.Header.Set("Authorization", "token secret")
	r.Header.Set("Cookie", "session=secret")
	r.Header.Set("Proxy-Authorization", "Basic c2VjcmV0")
	return rt.next.RoundTrip(r)
}

// TestHTTPPublicRoadmapFetcherIgnoresInjectedRoundTripper verifies that credentials added by an
// injected transport never reach the server, including on the initial request.
func TestHTTPPublicRoadmapFetcherIgnoresInjectedRoundTripper(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization")+"|"+r.Header.Get("Cookie")+"|"+r.Header.Get("Proxy-Authorization"))
		_, _ = w.Write([]byte(publicRoadmapContentsJSON(t, []byte("ok"), nil)))
	}))
	t.Cleanup(srv.Close)
	f := &HTTPPublicRoadmapFetcher{APIBaseURL: srv.URL, Client: &http.Client{
		Transport: credentialRoundTripper{next: http.DefaultTransport},
	}}
	if _, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md"}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(seen) != 1 || seen[0] != "||" {
		t.Errorf("server saw credential headers %q, want none", seen)
	}
}

func TestHTTPPublicRoadmapFetcherRejectsUserInfoBaseURL(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(publicRoadmapContentsJSON(t, []byte("x"), nil)))
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	u.User = url.UserPassword("user", "pw")
	f := &HTTPPublicRoadmapFetcher{APIBaseURL: u.String()}
	if _, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md"}); err == nil {
		t.Fatal("expected userinfo API base URL to be rejected")
	}
	if hits.Load() != 0 {
		t.Errorf("made %d requests with userinfo base URL", hits.Load())
	}
}

func TestHTTPPublicRoadmapFetcherRejectsUserInfoRedirect(t *testing.T) {
	var srv *httptest.Server
	var hits atomic.Int32
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			u, _ := url.Parse(srv.URL + "/repos/acme/roadmap/contents/moved.md")
			u.User = url.UserPassword("user", "pw")
			http.Redirect(w, r, u.String(), http.StatusFound)
			return
		}
		_, _ = w.Write([]byte(publicRoadmapContentsJSON(t, []byte("moved"), nil)))
	}))
	t.Cleanup(srv.Close)
	f := &HTTPPublicRoadmapFetcher{APIBaseURL: srv.URL}
	if _, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md"}); err == nil {
		t.Fatal("expected redirect to URL with user information to be refused")
	}
	if hits.Load() != 1 {
		t.Errorf("hits = %d, want 1 (redirect must not be followed)", hits.Load())
	}
}

// TestHTTPPublicRoadmapFetcherNeverUsesProxyCredentials routes a client through a credentialed
// proxy. The fetcher must bypass it, so the proxy sees no request and no Proxy-Authorization.
func TestHTTPPublicRoadmapFetcherNeverUsesProxyCredentials(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	t.Cleanup(proxy.Close)
	var apiHits atomic.Int32
	var apiAuth string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHits.Add(1)
		apiAuth = r.Header.Get("Proxy-Authorization")
		_, _ = w.Write([]byte(publicRoadmapContentsJSON(t, []byte("ok"), nil)))
	}))
	t.Cleanup(api.Close)
	proxyURL, _ := url.Parse(proxy.URL)
	proxyURL.User = url.UserPassword("user", "pw")
	f := &HTTPPublicRoadmapFetcher{APIBaseURL: api.URL, Client: &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)},
	}}
	if _, err := f.Fetch(context.Background(), PublicRoadmapFetchRequest{Repo: "acme/roadmap", Path: "r.md"}); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if proxyHits.Load() != 0 {
		t.Errorf("proxy received %d requests; fetcher must bypass proxies", proxyHits.Load())
	}
	if apiHits.Load() != 1 || apiAuth != "" {
		t.Errorf("api hits=%d Proxy-Authorization=%q, want 1 and empty", apiHits.Load(), apiAuth)
	}
	if tr, ok := f.httpClient().Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Error("default fetcher transport must have Proxy disabled")
	}
}

// fakeUpstream is a synthetic public source. Each call is recorded and answered by respond, which
// receives the 1-based call number.
type fakeUpstream struct {
	mu      sync.Mutex
	calls   []PublicRoadmapFetchRequest
	respond func(n int) (PublicRoadmapFetchResult, error)
}

func (f *fakeUpstream) Fetch(_ context.Context, req PublicRoadmapFetchRequest) (PublicRoadmapFetchResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	n := len(f.calls)
	f.mu.Unlock()
	return f.respond(n)
}

func (f *fakeUpstream) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeUpstream) request(i int) PublicRoadmapFetchRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[i]
}

const publicRoadmapDoc = "# Roadmap\n\n## Now\n\n- Alpha: first item.\n"

func ok200(etag string) PublicRoadmapFetchResult {
	return PublicRoadmapFetchResult{Content: []byte(publicRoadmapDoc), Revision: "rev-" + etag, ETag: etag, SourceURL: "https://github.com/acme/beta/blob/main/docs/roadmap.md"}
}

func retrieveHub(t *testing.T, sharing string, up *fakeUpstream) (*Hub, *store.MarkdownStore) {
	t.Helper()
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", sharing)
	h.SetPublicRoadmapFetcher(up)
	return h, st
}

// TestRetrievePublicRoadmapDisabledNoFetch: without enabled and retrieve there is no upstream call
// and no disk write.
func TestRetrievePublicRoadmapDisabledNoFetch(t *testing.T) {
	up := &fakeUpstream{respond: func(int) (PublicRoadmapFetchResult, error) { return ok200(`"v1"`), nil }}
	h, st := retrieveHub(t, publicRoadmapSharing(false, ""), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); !errors.Is(err, ErrPublicRoadmapNotEnabled) {
		t.Fatalf("err = %v, want ErrPublicRoadmapNotEnabled", err)
	}
	if up.count() != 0 {
		t.Fatalf("upstream calls = %d, want 0", up.count())
	}
	if _, err := st.LoadRoadmapSnapshot("beta"); err == nil {
		t.Fatal("roadmap snapshot written while retrieval disabled")
	}
}

// TestRetrievePublicRoadmapSuccessThenNotModified: a 200 records a verified, bound, public snapshot
// and caches the ETag; the next call sends If-None-Match and a 304 refreshes verified_at only.
func TestRetrievePublicRoadmapSuccessThenNotModified(t *testing.T) {
	up := &fakeUpstream{respond: func(n int) (PublicRoadmapFetchResult, error) {
		if n == 1 {
			return ok200(`"v1"`), nil
		}
		return PublicRoadmapFetchResult{NotModified: true}, nil
	}}
	h, st := retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	first, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err != nil || first.NoOp {
		t.Fatalf("first: res=%+v err=%v", first, err)
	}
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil || rec.Status != model.VerificationVerified || rec.ContentHash != first.ContentHash ||
		rec.SourceRepo != "acme/beta" || rec.SourcePath != "docs/roadmap.md" || rec.SourceRef != "main" || !rec.PublicManaged {
		t.Fatalf("verified record = %+v err=%v", rec, err)
	}
	snap, err := st.LoadRoadmapSnapshot("beta")
	if err != nil || !snap.PublicRetrieved || snap.ContentHash != first.ContentHash {
		t.Fatalf("snapshot = %+v err=%v", snap, err)
	}
	second, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err != nil {
		t.Fatal(err)
	}
	if got := up.request(1); got.ETag != `"v1"` || got.Ref != "main" || got.Path != "docs/roadmap.md" {
		t.Fatalf("conditional request = %+v, want If-None-Match v1 on main", got)
	}
	if !second.NoOp || second.ContentHash != first.ContentHash {
		t.Fatalf("304 result = %+v, want NoOp with same hash", second)
	}
}

// TestRetrievePublicRoadmapFailurePersistsFailedRecord: an upstream error records a failed verification
// and leaves the canonical snapshot unchanged.
func TestRetrievePublicRoadmapFailurePersistsFailedRecord(t *testing.T) {
	up := &fakeUpstream{respond: func(n int) (PublicRoadmapFetchResult, error) {
		if n == 1 {
			return ok200(`"v1"`), nil
		}
		return PublicRoadmapFetchResult{}, errors.New("upstream exploded")
	}}
	h, st := retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	before, err := st.LoadRoadmapSnapshot("beta")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err == nil {
		t.Fatal("expected upstream failure")
	}
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil || rec.Status != model.VerificationFailed || !strings.Contains(rec.Reason, "upstream exploded") {
		t.Fatalf("record = %+v err=%v, want failed with reason", rec, err)
	}
	after, err := st.LoadRoadmapSnapshot("beta")
	if err != nil || after.ContentHash != before.ContentHash || !after.SyncedAt.Equal(before.SyncedAt) {
		t.Fatalf("snapshot changed on failure: before=%+v after=%+v err=%v", before, after, err)
	}
	// The failed record drops the conditional cache, so the next call is unconditional.
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err == nil {
		t.Fatal("expected upstream failure")
	}
	if got := up.request(2); got.ETag != "" {
		t.Fatalf("request after failure sent If-None-Match %q, want none", got.ETag)
	}
}

// TestRetrievePublicRoadmapTupleChangeForcesUnconditional: a changed ref never reuses the cached
// ETag, so the request is unconditional against the new binding.
func TestRetrievePublicRoadmapTupleChangeForcesUnconditional(t *testing.T) {
	up := &fakeUpstream{respond: func(n int) (PublicRoadmapFetchResult, error) { return ok200(`"v1"`), nil }}
	h, st := retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	writeProjectSharing(t, st, "beta", publicRoadmapSharing(true, "release"))
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	if got := up.request(1); got.ETag != "" || got.Ref != "release" {
		t.Fatalf("request after ref change = %+v, want unconditional on release", got)
	}
}

// waitForFlightFollowers blocks until n goroutines are parked receiving on an in-flight
// RetrievePublicRoadmap's done channel, excluding the leader (which is inside the upstream fetch).
func waitForFlightFollowers(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		buf := make([]byte, 1<<22)
		buf = buf[:runtime.Stack(buf, true)]
		parked := 0
		for _, g := range strings.Split(string(buf), "\n\n") {
			if strings.Contains(g, "[chan receive]") && strings.Contains(g, "publicRoadmapSingleflight") &&
				!strings.Contains(g, "retrievePublicRoadmapOnce") {
				parked++
			}
		}
		if parked >= n {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("only %d of %d followers joined the flight", parked, n)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestRetrievePublicRoadmapSingleflight: concurrent calls for one project share a single upstream fetch.
func TestRetrievePublicRoadmapSingleflight(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	up := &fakeUpstream{respond: func(int) (PublicRoadmapFetchResult, error) {
		started <- struct{}{}
		<-release
		return ok200(`"v1"`), nil
	}}
	h, _ := retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	const callers = 6
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	// The leader blocks inside the upstream fetch until release, so the flight stays registered for
	// every follower that calls before release.
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := h.RetrievePublicRoadmap(context.Background(), "beta")
		errs <- err
	}()
	<-started
	for range callers - 1 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := h.RetrievePublicRoadmap(context.Background(), "beta")
			errs <- err
		}()
	}
	// Release the leader only after every follower has joined the flight: a follower parked on
	// the flight's done channel has necessarily completed its lookup under publicRoadmapMu.
	waitForFlightFollowers(t, callers-1)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("caller err = %v", err)
		}
	}
	if got := up.count(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 (singleflight)", got)
	}
}

// TestRetrievePublicRoadmapRevokedBeforeNotModified: a concurrent manual revocation is preserved by
// the 304 re-check and never refreshed to verified.
func TestRetrievePublicRoadmapRevokedBeforeNotModified(t *testing.T) {
	up := &fakeUpstream{respond: func(int) (PublicRoadmapFetchResult, error) { return ok200(`"v1"`), nil }}
	h, st := retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	revoked := model.RoadmapVerificationRecord{Status: model.VerificationFailed, Reason: "revoked", PublicManaged: true}
	if err := st.SaveSourceVerification("beta", revoked); err != nil {
		t.Fatal(err)
	}
	verPath := filepath.Join(st.Root(), "beta", "snapshots", "roadmap.verification.json")
	before, err := os.ReadFile(verPath)
	if err != nil {
		t.Fatal(err)
	}
	h.roadmapMu.Lock()
	out, next, rerr := h.reconcileNotModifiedLocked("beta", publicRoadmapTuple{source: "acme/beta", repo: "acme/beta", path: "docs/roadmap.md", ref: "main"})
	h.roadmapMu.Unlock()
	if rerr == nil || next != nil || out.Verification.Status != model.VerificationFailed {
		t.Fatalf("revoked 304 re-check: out=%+v next=%v err=%v, want preserved failure", out, next, rerr)
	}
	after, err := os.ReadFile(verPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("revoked record was rewritten by the 304 re-check")
	}
}

// trackedFiles returns the bytes of every file under the project directory except the canonical
// roadmap snapshot pair, so tests can prove that private files and audience overlays are untouched.
func trackedFiles(t *testing.T, st *store.MarkdownStore, project string) map[string]string {
	t.Helper()
	root := filepath.Join(st.Root(), project)
	files := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if rel == filepath.Join("snapshots", "roadmap.json") || rel == filepath.Join("snapshots", "roadmap.verification.json") {
			return nil
		}
		data, rerr := os.ReadFile(p)
		files[rel] = string(data)
		return rerr
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// seedPrivateLinks writes a private linked file and an audience overlay that public retrieval must
// never read, publish, or modify.
func seedPrivateLinks(t *testing.T, st *store.MarkdownStore, project string) {
	t.Helper()
	for rel, body := range map[string]string{
		"private/notes.md":        "# Private\n\n### Secret\n\nDo not publish.\n",
		"audiences/partners.yaml": "entries:\n  - title: Partner only\n",
	} {
		p := filepath.Join(st.Root(), project, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func pushSnapshot(t *testing.T, h *Hub, title string) {
	t.Helper()
	if _, err := h.SyncRoadmap("beta", provenanceSnapshot(title)); err != nil {
		t.Fatalf("manual push: %v", err)
	}
}

// TestRetrievePublicRoadmapLinksStayUntouched: an initial retrieval and a 304 refresh never read into
// or rewrite linked private files or audience overlays, and the retrieved snapshot excludes them.
func TestRetrievePublicRoadmapLinksStayUntouched(t *testing.T) {
	up := &fakeUpstream{respond: func(n int) (PublicRoadmapFetchResult, error) {
		if n == 1 {
			return ok200(`"v1"`), nil
		}
		return PublicRoadmapFetchResult{NotModified: true}, nil
	}}
	h, st := retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	seedPrivateLinks(t, st, "beta")
	before := trackedFiles(t, st, "beta")
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	after := trackedFiles(t, st, "beta")
	if len(before) != len(after) {
		t.Fatalf("file set changed: before=%v after=%v", before, after)
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("%s changed during public retrieval", k)
		}
	}
	snap, err := st.LoadRoadmapSnapshot("beta")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range snap.Entries {
		if e.Title == "Partner only" || e.Title == "Secret" || e.Visibility != model.VisibilityPublic {
			t.Fatalf("snapshot leaked or mis-scoped entry %+v", e)
		}
	}
}

// TestRetrievePublicRoadmapManualPushDuringConditionalGET: a manual push that lands while the
// conditional GET is in flight makes the 304 fall back to exactly one unconditional GET; a second
// 304 on that fallback fails closed with no further request.
func TestRetrievePublicRoadmapManualPushDuringConditionalGET(t *testing.T) {
	var h *Hub
	up := &fakeUpstream{}
	up.respond = func(n int) (PublicRoadmapFetchResult, error) {
		switch n {
		case 1:
			return ok200(`"v1"`), nil
		case 2:
			pushSnapshot(t, h, "manual")
			return PublicRoadmapFetchResult{NotModified: true}, nil
		case 3:
			return ok200(`"v2"`), nil
		}
		return PublicRoadmapFetchResult{}, errors.New("unexpected extra request")
	}
	var st *store.MarkdownStore
	h, st = retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	res, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err != nil {
		t.Fatalf("fallback retrieval: %v", err)
	}
	if up.count() != 3 || up.request(2).ETag != "" || up.request(1).ETag != `"v1"` {
		t.Fatalf("requests = %d, want conditional then one unconditional", up.count())
	}
	if res.NoOp || res.Verification.Status != model.VerificationVerified {
		t.Fatalf("result = %+v, want fresh verified content", res)
	}
	snap, err := st.LoadRoadmapSnapshot("beta")
	if err != nil || !snap.PublicRetrieved || snap.ContentHash != res.ContentHash {
		t.Fatalf("snapshot = %+v err=%v", snap, err)
	}
}

// TestRetrievePublicRoadmapSecond304FailsClosed: a 304 on the single unconditional fallback fails
// closed, persists a failed record, and never loops into another request.
func TestRetrievePublicRoadmapSecond304FailsClosed(t *testing.T) {
	var h *Hub
	up := &fakeUpstream{}
	up.respond = func(n int) (PublicRoadmapFetchResult, error) {
		switch n {
		case 1:
			return ok200(`"v1"`), nil
		case 2:
			pushSnapshot(t, h, "manual")
			return PublicRoadmapFetchResult{NotModified: true}, nil
		case 3:
			return PublicRoadmapFetchResult{NotModified: true}, nil
		}
		return PublicRoadmapFetchResult{}, errors.New("unexpected extra request")
	}
	var st *store.MarkdownStore
	h, st = retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err == nil {
		t.Fatal("second 304 on fallback must fail")
	}
	if up.count() != 3 {
		t.Fatalf("upstream calls = %d, want 3 (no retry loop)", up.count())
	}
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil || rec.Status != model.VerificationFailed {
		t.Fatalf("record = %+v err=%v, want failed", rec, err)
	}
}

// TestRetrievePublicRoadmapTupleEditDuringConditionalGET: a source/path/ref edit that lands while the
// conditional GET is in flight triggers exactly one unconditional GET against the new binding.
func TestRetrievePublicRoadmapTupleEditDuringConditionalGET(t *testing.T) {
	var h *Hub
	var st *store.MarkdownStore
	up := &fakeUpstream{}
	up.respond = func(n int) (PublicRoadmapFetchResult, error) {
		switch n {
		case 1:
			return ok200(`"v1"`), nil
		case 2:
			writeProjectSharing(t, st, "beta", publicRoadmapSharing(true, "release"))
			return PublicRoadmapFetchResult{NotModified: true}, nil
		case 3:
			return ok200(`"v2"`), nil
		}
		return PublicRoadmapFetchResult{}, errors.New("unexpected extra request")
	}
	h, st = retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatalf("tuple-edit fallback: %v", err)
	}
	if up.count() != 3 {
		t.Fatalf("upstream calls = %d, want 3", up.count())
	}
	if got := up.request(2); got.ETag != "" || got.Ref != "release" {
		t.Fatalf("fallback request = %+v, want unconditional on release", got)
	}
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil || rec.Status != model.VerificationVerified || rec.SourceRef != "release" {
		t.Fatalf("record = %+v err=%v, want verified on release", rec, err)
	}
}

// TestRetrievePublicRoadmapRevocationDuringConditionalGET: a manual revocation that lands while the
// conditional GET is in flight is preserved: no overwrite, no fallback GET.
func TestRetrievePublicRoadmapRevocationDuringConditionalGET(t *testing.T) {
	var st *store.MarkdownStore
	up := &fakeUpstream{}
	up.respond = func(n int) (PublicRoadmapFetchResult, error) {
		switch n {
		case 1:
			return ok200(`"v1"`), nil
		case 2:
			if err := st.SaveSourceVerification("beta", model.RoadmapVerificationRecord{Status: model.VerificationFailed, Reason: "revoked", PublicManaged: true}); err != nil {
				t.Errorf("revoke: %v", err)
			}
			return PublicRoadmapFetchResult{NotModified: true}, nil
		}
		return PublicRoadmapFetchResult{}, errors.New("unexpected extra request")
	}
	var h *Hub
	h, st = retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	res, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err == nil || up.count() != 2 {
		t.Fatalf("err=%v calls=%d, want failure with no fallback", err, up.count())
	}
	if res.Verification.Status != model.VerificationFailed || res.Verification.Reason != "revoked" {
		t.Fatalf("result verification = %+v, want preserved revocation", res.Verification)
	}
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil || rec.Status != model.VerificationFailed || rec.Reason != "revoked" {
		t.Fatalf("record = %+v err=%v, want preserved revocation", rec, err)
	}
}

// TestRetrievePublicRoadmapOptOutDuringConditionalGET: opting out while the conditional GET is in
// flight returns ErrPublicRoadmapNotEnabled without refreshing the verification record.
func TestRetrievePublicRoadmapOptOutDuringConditionalGET(t *testing.T) {
	var st *store.MarkdownStore
	up := &fakeUpstream{}
	up.respond = func(n int) (PublicRoadmapFetchResult, error) {
		switch n {
		case 1:
			return ok200(`"v1"`), nil
		case 2:
			writeProjectSharing(t, st, "beta", publicRoadmapSharing(false, "main"))
			return PublicRoadmapFetchResult{NotModified: true}, nil
		}
		return PublicRoadmapFetchResult{}, errors.New("unexpected extra request")
	}
	var h *Hub
	h, st = retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	before, err := st.LoadSourceVerification("beta")
	if err != nil || before == nil {
		t.Fatalf("record before: %v", err)
	}
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); !errors.Is(err, ErrPublicRoadmapNotEnabled) {
		t.Fatalf("err = %v, want ErrPublicRoadmapNotEnabled", err)
	}
	after, err := st.LoadSourceVerification("beta")
	if err != nil || after == nil || !after.VerifiedAt.Equal(*before.VerifiedAt) {
		t.Fatalf("record refreshed on opt-out: before=%+v after=%+v err=%v", before, after, err)
	}
}

// TestRetrievePublicRoadmapReasonIsSanitized: a fetcher error with control characters and a long
// body is persisted as a single bounded line.
func TestRetrievePublicRoadmapReasonIsSanitized(t *testing.T) {
	long := strings.Repeat("x", 500)
	up := &fakeUpstream{respond: func(int) (PublicRoadmapFetchResult, error) {
		return PublicRoadmapFetchResult{}, errors.New("line one\n\tline two\x1b[31m " + long)
	}}
	h, st := retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err == nil {
		t.Fatal("expected failure")
	}
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil {
		t.Fatalf("record: %v", err)
	}
	if strings.ContainsAny(rec.Reason, "\n\t\x1b") || len([]rune(rec.Reason)) > maxPublicRoadmapReasonRunes {
		t.Fatalf("reason not sanitized: %q", rec.Reason)
	}
}

// TestRetrievePublicRoadmapUpstreamFailuresLeaveSnapshotUntouched: private conversion, transient and
// rate-limit failures all persist a failed record and
// leave roadmap.json untouched.
func TestRetrievePublicRoadmapUpstreamFailuresLeaveSnapshotUntouched(t *testing.T) {
	type upstreamReply struct {
		status int
		header map[string]string
	}
	replies := map[string]upstreamReply{
		"private-404":    {status: http.StatusNotFound},
		"denied-401":     {status: http.StatusUnauthorized},
		"denied-403":     {status: http.StatusForbidden},
		"rate-limit-403": {status: http.StatusForbidden, header: map[string]string{"X-RateLimit-Remaining": "0"}},
		"rate-limit-429": {status: http.StatusTooManyRequests},
		"transient-503":  {status: http.StatusServiceUnavailable},
	}
	body := publicRoadmapContentsJSON(t, []byte(publicRoadmapDoc), nil)
	for name, reply := range replies {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			_, fetcher := newPublicRoadmapTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					w.Header().Set("ETag", `"v1"`)
					_, _ = w.Write([]byte(body))
					return
				}
				for k, v := range reply.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(reply.status)
			})
			h, st, _ := newTestRoadmapHub(t)
			writeProjectSharing(t, st, "beta", publicRoadmapSharing(true, "main"))
			h.SetPublicRoadmapFetcher(fetcher)
			if _, _, err := h.CreateTicket(CreateTicketInput{Project: "beta", Kind: "task", Title: "Local ticket", Actor: "beta/agent"}); err != nil {
				t.Fatal(err)
			}
			if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
				t.Fatal(err)
			}
			before, err := st.LoadRoadmapSnapshot("beta")
			if err != nil {
				t.Fatal(err)
			}
			filesBefore := trackedFiles(t, st, "beta")
			res, err := h.RetrievePublicRoadmap(context.Background(), "beta")
			if err == nil {
				t.Fatal("expected failure")
			}
			if res.Verification.Status != model.VerificationFailed {
				t.Fatalf("result verification = %+v, want failed", res.Verification)
			}
			rec, err := st.LoadSourceVerification("beta")
			if err != nil || rec == nil || rec.Status != model.VerificationFailed || rec.ContentHash != "" {
				t.Fatalf("record = %+v err=%v, want failed with empty content hash", rec, err)
			}
			after, err := st.LoadRoadmapSnapshot("beta")
			if err != nil || after.ContentHash != before.ContentHash || !after.SyncedAt.Equal(before.SyncedAt) || len(after.Entries) != len(before.Entries) {
				t.Fatalf("snapshot changed on failure: before=%+v after=%+v err=%v", before, after, err)
			}
			if filesAfter := trackedFiles(t, st, "beta"); !maps.Equal(filesBefore, filesAfter) {
				t.Fatal("materialized tickets or project files changed on upstream failure")
			}
		})
	}
}

// TestRetrievePublicRoadmapOversizedSnapshotFails: a verified body whose snapshot exceeds the size
// cap is never recorded as verified, and the previous snapshot stays in place.
func TestRetrievePublicRoadmapOversizedSnapshotFails(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("# Roadmap\n\n## Now\n\n")
	for i := 0; sb.Len() <= model.MaxSnapshotBytes+1024; i++ {
		fmt.Fprintf(&sb, "- Item %d %s\n", i, strings.Repeat("x", 900))
	}
	big := sb.String()
	up := &fakeUpstream{respond: func(n int) (PublicRoadmapFetchResult, error) {
		if n == 1 {
			return ok200(`"v1"`), nil
		}
		res := ok200(`"v2"`)
		res.Content = []byte(big)
		return res, nil
	}}
	h, st := retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	before, err := st.LoadRoadmapSnapshot("beta")
	if err != nil {
		t.Fatal(err)
	}
	filesBefore := trackedFiles(t, st, "beta")
	res, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err == nil {
		t.Fatal("expected oversized snapshot failure")
	}
	if res.Verification.Status != model.VerificationFailed {
		t.Fatalf("result verification = %+v, want failed", res.Verification)
	}
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil || rec.Status != model.VerificationFailed {
		t.Fatalf("record = %+v err=%v, want failed", rec, err)
	}
	after, err := st.LoadRoadmapSnapshot("beta")
	if err != nil || after.ContentHash != before.ContentHash {
		t.Fatalf("snapshot changed on oversized failure: before=%+v after=%+v err=%v", before, after, err)
	}
	if !maps.Equal(filesBefore, trackedFiles(t, st, "beta")) {
		t.Fatal("materialized tickets changed on oversized failure")
	}
}

// publicRoadmapAudienceSharing enables retrieval and declares one audience so tests can observe
// review causes that a source change would add.
const publicRoadmapAudienceSharing = `repositories: [acme/beta]
roadmap_source: acme/beta
public_roadmap:
  enabled: true
  retrieve: true
  ref: main
roadmap_audiences:
  - name: partners
    principals: [hub:partner]
`

const publicRoadmapDocB = "# Roadmap\n\n## Now\n\n- Beta: second item.\n"

func roadmapFilePath(st *store.MarkdownStore, name string) string {
	return filepath.Join(st.Root(), "beta", "snapshots", name)
}

func readRoadmapFile(t *testing.T, st *store.MarkdownStore, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(roadmapFilePath(st, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// approvePartners publishes and approves the partners audience so review causes are observable.
func approvePartners(t *testing.T, h *Hub) {
	t.Helper()
	pub, err := h.PublishAudienceVersion("beta", "partners", model.RoadmapSnapshot{}, "human:admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ApproveAudienceVersion("beta", "partners", pub.ContentHash, "human:admin"); err != nil {
		t.Fatal(err)
	}
}

func partnersReviewCauses(t *testing.T, st *store.MarkdownStore) int {
	t.Helper()
	recs, err := st.LoadAudienceRecords("beta", "partners")
	if err != nil {
		t.Fatal(err)
	}
	if recs.Review == nil {
		return 0
	}
	return len(recs.Review.Causes)
}

// TestRetrievePublicRoadmapOptOutVariants: an absent public_roadmap block, enabled: false, and
// retrieve: false each stop before any HTTP request or verification write.
func TestRetrievePublicRoadmapOptOutVariants(t *testing.T) {
	cases := map[string]string{
		"absent":         "repositories: [acme/beta]\nroadmap_source: acme/beta\n",
		"enabled_false":  "repositories: [acme/beta]\nroadmap_source: acme/beta\npublic_roadmap:\n  enabled: false\n  retrieve: true\n",
		"retrieve_false": "repositories: [acme/beta]\nroadmap_source: acme/beta\npublic_roadmap:\n  enabled: true\n  retrieve: false\n",
	}
	for name, sharing := range cases {
		t.Run(name, func(t *testing.T) {
			up := &fakeUpstream{respond: func(int) (PublicRoadmapFetchResult, error) { return ok200(`"v1"`), nil }}
			h, st := retrieveHub(t, sharing, up)
			if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); !errors.Is(err, ErrPublicRoadmapNotEnabled) {
				t.Fatalf("err = %v, want ErrPublicRoadmapNotEnabled", err)
			}
			if up.count() != 0 {
				t.Fatalf("upstream calls = %d, want 0", up.count())
			}
			if _, err := os.Stat(roadmapFilePath(st, "roadmap.verification.json")); !os.IsNotExist(err) {
				t.Fatalf("verification record written while opted out (stat err=%v)", err)
			}
			if _, err := st.LoadRoadmapSnapshot("beta"); err == nil {
				t.Fatal("roadmap snapshot written while opted out")
			}
		})
	}
}

// TestRetrievePublicRoadmapNotModifiedRefreshesVerifiedAt: a 304 on a bound snapshot advances
// verified_at only. roadmap.json is byte-identical and no source_changed review cause is added.
func TestRetrievePublicRoadmapNotModifiedRefreshesVerifiedAt(t *testing.T) {
	up := &fakeUpstream{respond: func(n int) (PublicRoadmapFetchResult, error) {
		if n == 1 {
			return ok200(`"v1"`), nil
		}
		return PublicRoadmapFetchResult{NotModified: true}, nil
	}}
	h, st := retrieveHub(t, publicRoadmapAudienceSharing, up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	approvePartners(t, h)
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil {
		t.Fatalf("record = %+v err=%v", rec, err)
	}
	old := *rec
	old.VerifiedAt = timePtr(time.Date(2001, 1, 2, 3, 4, 5, 0, time.UTC))
	if err := st.SaveSourceVerification("beta", old); err != nil {
		t.Fatal(err)
	}
	snapBefore := readRoadmapFile(t, st, "roadmap.json")
	causesBefore := partnersReviewCauses(t, st)

	res, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err != nil {
		t.Fatal(err)
	}
	if got := up.request(1); got.ETag != `"v1"` {
		t.Fatalf("conditional request sent If-None-Match %q, want v1", got.ETag)
	}
	if !res.NoOp {
		t.Fatalf("304 result = %+v, want NoOp", res)
	}
	after, err := st.LoadSourceVerification("beta")
	if err != nil || after == nil || after.Status != model.VerificationVerified || after.ContentHash != rec.ContentHash {
		t.Fatalf("record after 304 = %+v err=%v", after, err)
	}
	if !after.VerifiedAt.After(*old.VerifiedAt) {
		t.Fatalf("verified_at = %v, want advanced past %v", after.VerifiedAt, old.VerifiedAt)
	}
	if !bytes.Equal(readRoadmapFile(t, st, "roadmap.json"), snapBefore) {
		t.Fatal("roadmap.json rewritten by a 304")
	}
	if got := partnersReviewCauses(t, st); got != causesBefore {
		t.Fatalf("review causes = %d after 304, want %d unchanged", got, causesBefore)
	}
}

// TestRetrievePublicRoadmapSameContentEmptyCache: a 200 with unchanged content after the conditional
// cache is lost is a NoOp: no snapshot rewrite, fresh verified_at, and no source_changed cause.
func TestRetrievePublicRoadmapSameContentEmptyCache(t *testing.T) {
	up := &fakeUpstream{respond: func(int) (PublicRoadmapFetchResult, error) { return ok200(`"v1"`), nil }}
	h, st := retrieveHub(t, publicRoadmapAudienceSharing, up)
	first, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err != nil {
		t.Fatal(err)
	}
	approvePartners(t, h)
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil {
		t.Fatalf("record = %+v err=%v", rec, err)
	}
	old := *rec
	old.VerifiedAt = timePtr(time.Date(2001, 1, 2, 3, 4, 5, 0, time.UTC))
	if err := st.SaveSourceVerification("beta", old); err != nil {
		t.Fatal(err)
	}
	h.publicRoadmapCacheClear("beta")
	snapBefore := readRoadmapFile(t, st, "roadmap.json")
	causesBefore := partnersReviewCauses(t, st)

	res, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err != nil {
		t.Fatal(err)
	}
	if got := up.request(1); got.ETag != "" {
		t.Fatalf("request with empty cache sent If-None-Match %q, want none", got.ETag)
	}
	if !res.NoOp || res.ContentHash != first.ContentHash {
		t.Fatalf("result = %+v, want NoOp with hash %s", res, first.ContentHash)
	}
	after, err := st.LoadSourceVerification("beta")
	if err != nil || after == nil || after.Status != model.VerificationVerified || !after.VerifiedAt.After(*old.VerifiedAt) {
		t.Fatalf("record after same-content 200 = %+v err=%v", after, err)
	}
	if !bytes.Equal(readRoadmapFile(t, st, "roadmap.json"), snapBefore) {
		t.Fatal("roadmap.json rewritten for unchanged content")
	}
	if got := partnersReviewCauses(t, st); got != causesBefore {
		t.Fatalf("review causes = %d, want %d unchanged", got, causesBefore)
	}
}

// TestRetrievePublicRoadmapRestoredAccessChangedContent: after a failed retrieval, restored access
// sends an unconditional GET and applies changed content as a verified update.
func TestRetrievePublicRoadmapRestoredAccessChangedContent(t *testing.T) {
	up := &fakeUpstream{respond: func(n int) (PublicRoadmapFetchResult, error) {
		switch n {
		case 1:
			return ok200(`"v1"`), nil
		case 2:
			return PublicRoadmapFetchResult{}, errors.New("upstream returned HTTP 503")
		default:
			return PublicRoadmapFetchResult{Content: []byte(publicRoadmapDocB), Revision: "rev-2", ETag: `"v2"`, SourceURL: "https://github.com/acme/beta/blob/main/docs/roadmap.md"}, nil
		}
	}}
	h, st := retrieveHub(t, publicRoadmapAudienceSharing, up)
	first, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err == nil {
		t.Fatal("expected upstream failure")
	}
	res, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err != nil {
		t.Fatal(err)
	}
	if got := up.request(2); got.ETag != "" {
		t.Fatalf("restored-access request sent If-None-Match %q, want unconditional", got.ETag)
	}
	if res.NoOp || res.ContentHash == first.ContentHash {
		t.Fatalf("restored result = %+v, want a changed snapshot", res)
	}
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil || rec.Status != model.VerificationVerified || rec.ContentHash != res.ContentHash {
		t.Fatalf("record = %+v err=%v, want verified with new hash", rec, err)
	}
	snap, err := st.LoadRoadmapSnapshot("beta")
	if err != nil || !snap.PublicRetrieved || snap.ContentHash != res.ContentHash {
		t.Fatalf("snapshot = %+v err=%v", snap, err)
	}
}

// TestRetrievePublicRoadmapRestoredAccessUnchangedContent: after a failed retrieval, restored access
// with unchanged content is an unconditional NoOp that keeps synced_at and the snapshot bytes.
func TestRetrievePublicRoadmapRestoredAccessUnchangedContent(t *testing.T) {
	up := &fakeUpstream{respond: func(n int) (PublicRoadmapFetchResult, error) {
		if n == 2 {
			return PublicRoadmapFetchResult{}, errors.New("upstream returned HTTP 503")
		}
		return ok200(`"v1"`), nil
	}}
	h, st := retrieveHub(t, publicRoadmapAudienceSharing, up)
	first, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err != nil {
		t.Fatal(err)
	}
	snapBefore := readRoadmapFile(t, st, "roadmap.json")
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err == nil {
		t.Fatal("expected upstream failure")
	}
	res, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err != nil {
		t.Fatal(err)
	}
	if got := up.request(2); got.ETag != "" {
		t.Fatalf("restored-access request sent If-None-Match %q, want unconditional", got.ETag)
	}
	if !res.NoOp || res.ContentHash != first.ContentHash || !res.SyncedAt.Equal(first.SyncedAt) {
		t.Fatalf("restored result = %+v, want NoOp preserving hash and synced_at %v", res, first.SyncedAt)
	}
	if !bytes.Equal(readRoadmapFile(t, st, "roadmap.json"), snapBefore) {
		t.Fatal("roadmap.json rewritten for unchanged restored content")
	}
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil || rec.Status != model.VerificationVerified {
		t.Fatalf("record = %+v err=%v, want verified", rec, err)
	}
}

// TestRetrievePublicRoadmapProvenanceUpgrade: a manually pushed snapshot with the same content
// hash is upgraded to public-retrieved provenance on the first retrieval. That rewrites
// roadmap.json once, keeps synced_at, and later 304s do not rewrite it again. A failed first
// retrieval before the upgrade leaves the manual snapshot untouched.
func TestRetrievePublicRoadmapProvenanceUpgrade(t *testing.T) {
	up := &fakeUpstream{respond: func(n int) (PublicRoadmapFetchResult, error) {
		switch n {
		case 1:
			return PublicRoadmapFetchResult{}, errors.New("upstream returned HTTP 503")
		case 2:
			return ok200(`"v1"`), nil
		default:
			return PublicRoadmapFetchResult{NotModified: true}, nil
		}
	}}
	h, st := retrieveHub(t, publicRoadmapAudienceSharing, up)
	entries, _ := model.ParseRoadmapMarkdown(publicRoadmapDoc, "docs/roadmap.md")
	for i := range entries {
		entries[i].Visibility = model.VisibilityPublic
	}
	oldSynced := time.Date(2001, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{Entries: entries, SyncedAt: oldSynced}); err != nil {
		t.Fatalf("manual push: %v", err)
	}
	if snap, err := st.LoadRoadmapSnapshot("beta"); err != nil || snap.PublicRetrieved {
		t.Fatalf("manual snapshot = %+v err=%v, want not public-retrieved", snap, err)
	}
	manualBytes := readRoadmapFile(t, st, "roadmap.json")

	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err == nil {
		t.Fatal("expected upstream failure")
	}
	if !bytes.Equal(readRoadmapFile(t, st, "roadmap.json"), manualBytes) {
		t.Fatal("failed retrieval rewrote the manual snapshot")
	}

	res, err := h.RetrievePublicRoadmap(context.Background(), "beta")
	if err != nil {
		t.Fatal(err)
	}
	if got := up.request(1); got.ETag != "" {
		t.Fatalf("upgrade request sent If-None-Match %q, want unconditional", got.ETag)
	}
	if !res.NoOp || !res.SyncedAt.Equal(oldSynced) {
		t.Fatalf("upgrade result = %+v, want NoOp preserving synced_at %v", res, oldSynced)
	}
	snap, err := st.LoadRoadmapSnapshot("beta")
	if err != nil || !snap.PublicRetrieved || !snap.SyncedAt.Equal(oldSynced) {
		t.Fatalf("upgraded snapshot = %+v err=%v", snap, err)
	}
	upgradedBytes := readRoadmapFile(t, st, "roadmap.json")
	if bytes.Equal(upgradedBytes, manualBytes) {
		t.Fatal("provenance upgrade did not rewrite roadmap.json")
	}

	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatal(err)
	}
	if got := up.request(2); got.ETag != `"v1"` {
		t.Fatalf("follow-up request sent If-None-Match %q, want v1", got.ETag)
	}
	if !bytes.Equal(readRoadmapFile(t, st, "roadmap.json"), upgradedBytes) {
		t.Fatal("roadmap.json rewritten again after the upgrade")
	}
}

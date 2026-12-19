package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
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

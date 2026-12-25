package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// rejectedWatchServer answers every request with status, so watch paths see a rejected token.
func rejectedWatchServer(t *testing.T, status int) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"code":"unauthorized","error":"unauthorized"}`))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestRejectedTokenPathNamedInWatchErrors(t *testing.T) {
	const secret = "retired-secret-token"
	tokPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokPath, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := rejectedWatchServer(t, http.StatusUnauthorized)
	client := &apiClient{baseURL: ts.URL, token: secret, tokenPath: tokPath, http: &http.Client{}}

	// SSE stream path.
	err := watchStream(context.Background(), watchConfig{client: client, query: url.Values{}, once: true, asJSON: true}, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), tokPath) {
		t.Fatalf("SSE watch err = %v, want 401 naming %s", err, tokPath)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("SSE watch err leaks token value: %v", err)
	}

	// Attention catch-up path (runs when forProjects is set).
	cfg := watchConfig{client: client, forProjects: []string{"tillr"}, query: url.Values{}, once: true, asJSON: true}
	err = watchStream(context.Background(), cfg, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "attention catch-up failed (401)") || !strings.Contains(err.Error(), tokPath) {
		t.Fatalf("attention watch err = %v, want 401 naming %s", err, tokPath)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("attention watch err leaks token value: %v", err)
	}

	// fetchUnfilteredAttention path.
	_, _, err = fetchUnfilteredAttention(context.Background(), cfg, &http.Client{}, time.Second)
	if err == nil || !strings.Contains(err.Error(), tokPath) {
		t.Fatalf("fetchUnfilteredAttention err = %v, want named token path %s", err, tokPath)
	}
}

func TestRejectedTokenPathOmittedWatchNon401AndNonFile(t *testing.T) {
	ts := rejectedWatchServer(t, http.StatusForbidden)
	client := &apiClient{baseURL: ts.URL, token: "tok", tokenPath: "/some/token", http: &http.Client{}}
	err := watchStream(context.Background(), watchConfig{client: client, query: url.Values{}, once: true, asJSON: true}, &strings.Builder{})
	if err == nil || strings.Contains(err.Error(), "rejected token file") {
		t.Fatalf("403 watch err = %v, want no token-file note", err)
	}

	ts401 := rejectedWatchServer(t, http.StatusUnauthorized)
	flagClient := &apiClient{baseURL: ts401.URL, token: "tok", http: &http.Client{}}
	err = watchStream(context.Background(), watchConfig{client: flagClient, query: url.Values{}, once: true, asJSON: true}, &strings.Builder{})
	if err == nil || strings.Contains(err.Error(), "rejected token file") {
		t.Fatalf("non-file 401 watch err = %v, want no token-file note", err)
	}
}

func TestRejectedTokenPathNamedInDoctorAuth401(t *testing.T) {
	ts := rejectedWatchServer(t, http.StatusUnauthorized)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FLAPBOARD_TOKEN", "")
	t.Setenv("FLAPBOARD_AUTH", "")
	tokPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokPath, []byte("bad-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLAPBOARD_TOKEN_FILE", tokPath)
	d, _, _ := runDoctorJSON(t, "--client", "--url", ts.URL)
	auth := checkByName(t, d, "auth")
	if !strings.Contains(auth.Detail, tokPath) || strings.Contains(auth.Detail, "bad-token") {
		t.Fatalf("auth detail %q should name %s without the token value", auth.Detail, tokPath)
	}
}

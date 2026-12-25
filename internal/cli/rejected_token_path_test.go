package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRejectedTokenFileNamedIn401 verifies that a 401 names the token file it was sent with:
// in the doctor auth check and in the next-step hints the CLI prints for an API 401.
func TestRejectedTokenFileNamedIn401(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/health" {
			_, _ = w.Write([]byte(`{"status":"ok","epoch":"abc123","head_seq":0}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer good-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"unauthorized","error":"unauthorized"}`))
			return
		}
		_, _ = w.Write([]byte(`{"projects":[]}`))
	}))
	t.Cleanup(ts.Close)

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FLAPBOARD_URL", "")
	t.Setenv("FLAPBOARD_TOKEN", "")
	t.Setenv("FLAPBOARD_AUTH", "")
	tokPath := filepath.Join(t.TempDir(), "retired-token")
	if err := os.WriteFile(tokPath, []byte("bad-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FLAPBOARD_TOKEN_FILE", tokPath)

	d, rc, _ := runDoctorJSON(t, "--client", "--url", ts.URL)
	if rc == 0 || d.OK {
		t.Fatalf("doctor with rejected token passed: rc=%d doc=%+v", rc, d)
	}
	auth := checkByName(t, d, "auth")
	if !strings.Contains(auth.Detail, "401") || !strings.Contains(auth.Detail, tokPath) {
		t.Fatalf("auth detail %q does not name rejected token file %s", auth.Detail, tokPath)
	}

	c, err := newClientWithStderr(ts.URL, "", "", os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	err = c.doJSON(http.MethodGet, "/v1/projects", nil, "", nil)
	hs, ok := err.(*httpStatusError)
	if !ok || hs.statusCode != http.StatusUnauthorized {
		t.Fatalf("doJSON err = %v, want 401 httpStatusError", err)
	}
	if hs.tokenPath != tokPath {
		t.Fatalf("tokenPath = %q, want %q", hs.tokenPath, tokPath)
	}
	var named bool
	for _, s := range nextSteps(err, "list") {
		if strings.Contains(s, tokPath) {
			named = true
		}
	}
	if !named {
		t.Fatalf("401 next steps do not name %s: %v", tokPath, nextSteps(err, "list"))
	}
}

// TestRejectedTokenPathOmittedForFlagToken keeps the hint silent when no token file was used.
func TestRejectedTokenPathOmittedForFlagToken(t *testing.T) {
	if got := rejectedTokenNote(http.StatusUnauthorized, ""); got != "" {
		t.Fatalf("note without path = %q, want empty", got)
	}
	if got := rejectedTokenNote(http.StatusForbidden, "/x/token"); got != "" {
		t.Fatalf("note for 403 = %q, want empty", got)
	}
}

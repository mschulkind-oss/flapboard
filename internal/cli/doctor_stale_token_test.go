package cli

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newGoodTokenHub serves a hub that accepts only "good-token".
func newGoodTokenHub(t *testing.T) *httptest.Server {
	t.Helper()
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
	return ts
}

// setupTokenEnv isolates config dirs and returns the default token file path (XDG config flapboard/token).
func setupTokenEnv(t *testing.T) string {
	t.Helper()
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FLAPBOARD_URL", "")
	t.Setenv("FLAPBOARD_TOKEN", "")
	t.Setenv("FLAPBOARD_AUTH", "")
	return filepath.Join(xdg, "flapboard", "token")
}

func writeTokenFile(t *testing.T, path, tok string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(tok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestDoctorWarnsOnStaleDefaultTokenFile: the active token comes from FLAPBOARD_TOKEN_FILE,
// while a retired token still sits in the default token file. Doctor must warn and name it.
func TestDoctorWarnsOnStaleDefaultTokenFile(t *testing.T) {
	ts := newGoodTokenHub(t)
	defPath := setupTokenEnv(t)
	writeTokenFile(t, defPath, "retired-token")
	active := filepath.Join(t.TempDir(), "active-token")
	writeTokenFile(t, active, "good-token")
	t.Setenv("FLAPBOARD_TOKEN_FILE", active)

	d, rc, _ := runDoctorJSON(t, "--client", "--url", ts.URL)
	if rc != 0 || !d.OK {
		t.Fatalf("doctor with valid active token failed: rc=%d doc=%+v", rc, d)
	}
	w := checkByName(t, d, "token-files")
	if !strings.Contains(w.Detail, "warning") || !strings.Contains(w.Detail, defPath) {
		t.Fatalf("token-files detail %q does not warn about stale file %s", w.Detail, defPath)
	}
}

// TestDoctorNoStaleWarningWhenTokenFilesMatch: a default token file holding the active token is not stale.
func TestDoctorNoStaleWarningWhenTokenFilesMatch(t *testing.T) {
	ts := newGoodTokenHub(t)
	defPath := setupTokenEnv(t)
	writeTokenFile(t, defPath, "good-token")

	d, rc, _ := runDoctorJSON(t, "--client", "--url", ts.URL)
	if rc != 0 || !d.OK {
		t.Fatalf("doctor failed: rc=%d doc=%+v", rc, d)
	}
	for _, c := range d.Checks {
		if c.Name == "token-files" {
			t.Fatalf("unexpected token-files warning for matching token file: %+v", c)
		}
	}
}

// TestDoctorNoStaleWarningWhenSelectedTokenRejectedFallbackValid: the selected FLAPBOARD_TOKEN_FILE
// token is rejected (401) while the default token file holds a valid hub token. Doctor must fail auth
// but must not recommend removing the valid fallback file as retired.
func TestDoctorNoStaleWarningWhenSelectedTokenRejectedFallbackValid(t *testing.T) {
	ts := newGoodTokenHub(t)
	defPath := setupTokenEnv(t)
	writeTokenFile(t, defPath, "good-token")
	active := filepath.Join(t.TempDir(), "active-token")
	writeTokenFile(t, active, "bad-token")
	t.Setenv("FLAPBOARD_TOKEN_FILE", active)

	d, rc, _ := runDoctorJSON(t, "--client", "--url", ts.URL)
	if rc == 0 || d.OK {
		t.Fatalf("doctor with rejected selected token unexpectedly passed: rc=%d doc=%+v", rc, d)
	}
	for _, c := range d.Checks {
		if c.Name == "token-files" {
			t.Fatalf("unexpected token-files warning when selected token was rejected: %+v", c)
		}
	}
}

// writeServerConfig writes a server-mode config.yaml with one hub token and returns its path.
func writeServerConfig(t *testing.T, dir, hubToken string) string {
	t.Helper()
	cfgPath := filepath.Join(dir, "config.yaml")
	body := "bind_addr: 127.0.0.1:0\n" +
		"store_dir: " + filepath.Join(dir, "store") + "\n" +
		"db_path: " + filepath.Join(dir, "flapboard.db") + "\n" +
		"tokens:\n  - name: hub\n    value: " + hubToken + "\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

// TestDoctorServerWarnsOnRetiredLocalTokenFile: config.yaml resolves an active hub token, while the
// sibling client token file holds a retired token. Doctor warns, names the file, and never prints the value.
func TestDoctorServerWarnsOnRetiredLocalTokenFile(t *testing.T) {
	setupTokenEnv(t)
	t.Setenv("FLAPBOARD_TOKEN_FILE", "")
	dir := t.TempDir()
	cfgPath := writeServerConfig(t, dir, "hub-token")
	sibling := filepath.Join(dir, "token")
	writeTokenFile(t, sibling, "retired-token")

	d, _, _ := runDoctorJSON(t, "--server", "--config", cfgPath)
	w := checkByName(t, d, "token-files")
	if !strings.Contains(w.Detail, "warning") || !strings.Contains(w.Detail, sibling) {
		t.Fatalf("token-files detail %q does not warn about retired file %s", w.Detail, sibling)
	}
	if strings.Contains(w.Detail, "retired-token") || strings.Contains(w.Detail, "hub-token") {
		t.Fatalf("token-files detail leaks a token value: %q", w.Detail)
	}
}

// TestDoctorServerNoWarningWhenLocalTokenMatchesHub: a local client token file matching an active hub token is silent.
func TestDoctorServerNoWarningWhenLocalTokenMatchesHub(t *testing.T) {
	setupTokenEnv(t)
	t.Setenv("FLAPBOARD_TOKEN_FILE", "")
	dir := t.TempDir()
	cfgPath := writeServerConfig(t, dir, "hub-token")
	writeTokenFile(t, filepath.Join(dir, "token"), "hub-token")

	d, _, _ := runDoctorJSON(t, "--server", "--config", cfgPath)
	for _, c := range d.Checks {
		if c.Name == "token-files" {
			t.Fatalf("unexpected token-files warning for matching local token: %+v", c)
		}
	}
}

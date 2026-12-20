package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func newProxyCLIHub(t *testing.T, proxyToken string) (*httptest.Server, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "machine-proxy", Value: proxyToken, Kind: "proxy"}},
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
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "sysadmin", DisplayName: "Sysadmin", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, h
}

func TestClientDefaultProjectWithProxyToken(t *testing.T) {
	const proxyTok = "fb_machine_proxy_tok"
	ts, _ := newProxyCLIHub(t, proxyTok)

	cfgHome := t.TempDir()
	cfgDir := filepath.Join(cfgHome, "flapboard")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgYAML := "client_url: " + ts.URL + "\ndefault_project: sysadmin\n"
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "token"), []byte(proxyTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("FLAPBOARD_AUTH", "")
	t.Setenv("FLAPBOARD_URL", "")
	t.Setenv("FLAPBOARD_TOKEN", "")
	t.Setenv("FLAPBOARD_TOKEN_FILE", "")
	t.Setenv("FLAPBOARD_ACTOR", "")
	t.Setenv("FLAPBOARD_CALLER_PROJECT", "")

	// 1. Ordinary CLI read uses default_project from config.yaml and succeeds on a kind: proxy token.
	var out, errOut bytes.Buffer
	rc := Run([]string{"projects"}, strings.NewReader(""), &out, &errOut)
	if rc != 0 {
		t.Fatalf("projects rc=%d stdout=%q stderr=%q", rc, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "sysadmin") {
		t.Fatalf("projects output missing sysadmin: %q", out.String())
	}

	// 2. doctor --client sends X-Caller-Project and reports caller_project.
	out.Reset()
	errOut.Reset()
	rc = Run([]string{"doctor", "--client"}, strings.NewReader(""), &out, &errOut)
	if rc != 0 {
		t.Fatalf("doctor --client rc=%d stdout=%q stderr=%q", rc, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "caller_project") || !strings.Contains(out.String(), "sysadmin") {
		t.Fatalf("doctor --client output missing caller_project sysadmin: %q", out.String())
	}
}

func TestClientCallerProjectPrecedenceAndProxyModeOmission(t *testing.T) {
	var gotCaller, gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCaller = r.Header.Get("X-Caller-Project")
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"projects":[]}`))
	}))
	defer ts.Close()

	cfgHome := t.TempDir()
	cfgDir := filepath.Join(cfgHome, "flapboard")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte("client_url: "+ts.URL+"\ndefault_project: from-cfg\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("FLAPBOARD_URL", "")
	t.Setenv("FLAPBOARD_TOKEN", "fb_tok")
	t.Setenv("FLAPBOARD_ACTOR", "")
	t.Setenv("FLAPBOARD_AUTH", "")
	t.Setenv("FLAPBOARD_CALLER_PROJECT", "")

	// Env overrides config.yaml default_project.
	t.Setenv("FLAPBOARD_CALLER_PROJECT", "from-env")
	var out, errOut bytes.Buffer
	if rc := Run([]string{"projects"}, strings.NewReader(""), &out, &errOut); rc != 0 {
		t.Fatalf("env override rc=%d: %s", rc, errOut.String())
	}
	if gotCaller != "from-env" {
		t.Fatalf("X-Caller-Project = %q, want from-env", gotCaller)
	}

	// Leading --caller-project flag overrides FLAPBOARD_CALLER_PROJECT.
	if rc := Run([]string{"--caller-project", "from-flag", "projects"}, strings.NewReader(""), &out, &errOut); rc != 0 {
		t.Fatalf("flag override rc=%d: %s", rc, errOut.String())
	}
	if gotCaller != "from-flag" {
		t.Fatalf("X-Caller-Project = %q, want from-flag", gotCaller)
	}

	// FLAPBOARD_AUTH=proxy omits BOTH Authorization and X-Caller-Project so the http_proxy owns them.
	t.Setenv("FLAPBOARD_AUTH", "proxy")
	if rc := Run([]string{"projects"}, strings.NewReader(""), &out, &errOut); rc != 0 {
		t.Fatalf("proxy mode rc=%d: %s", rc, errOut.String())
	}
	if gotAuth != "" || gotCaller != "" {
		t.Fatalf("proxy mode sent Authorization=%q X-Caller-Project=%q, want both empty", gotAuth, gotCaller)
	}
}

func TestClientCallerProjectDerivedFromProjectActor(t *testing.T) {
	cfg := &config.Config{}
	t.Setenv("FLAPBOARD_CALLER_PROJECT", "")
	if got := resolveClientCallerProject("", "project:yolo-mac/agent", cfg, false); got != "yolo-mac" {
		t.Fatalf("derived caller project = %q, want yolo-mac", got)
	}
	if got := resolveClientCallerProject("", "human:matt", cfg, false); got != "" {
		t.Fatalf("human actor derived caller project = %q, want empty", got)
	}
	if got := resolveClientCallerProject("", "project:yolo-mac/agent", cfg, true); got != "" {
		t.Fatalf("proxy mode derived caller project = %q, want empty", got)
	}
}

func TestClientCallerProjectActorBeforeConfigDefault(t *testing.T) {
	cfg := &config.Config{DefaultProject: "sysadmin"}
	t.Setenv("FLAPBOARD_CALLER_PROJECT", "")
	if got := resolveClientCallerProject("", "project:yolo-mac/agent", cfg, false); got != "yolo-mac" {
		t.Fatalf("--as project actor caller = %q, want yolo-mac (actor must precede config default)", got)
	}
	if got := resolveClientCallerProject("", "human:matt", cfg, false); got != "sysadmin" {
		t.Fatalf("human actor caller = %q, want config default sysadmin", got)
	}
}

func TestClientCallerProjectExplicitEnvWinsOverActor(t *testing.T) {
	cfg := &config.Config{DefaultProject: "sysadmin"}
	t.Setenv("FLAPBOARD_CALLER_PROJECT", "explicit-ws")
	if got := resolveClientCallerProject("", "project:yolo-mac/agent", cfg, false); got != "explicit-ws" {
		t.Fatalf("caller = %q, want explicit FLAPBOARD_CALLER_PROJECT explicit-ws", got)
	}
	if got := resolveClientCallerProject("flag-ws", "project:yolo-mac/agent", cfg, false); got != "flag-ws" {
		t.Fatalf("caller = %q, want --caller-project flag-ws", got)
	}
}

func TestNextStepsScopeHintNamesCallerProjectEnv(t *testing.T) {
	scope := nextSteps(&httpStatusError{statusCode: http.StatusForbidden, code: "project_out_of_scope", msg: "x"}, "file")
	if j := strings.Join(scope, "\n"); !strings.Contains(j, "FLAPBOARD_CALLER_PROJECT") {
		t.Fatalf("403 project_out_of_scope hint should name FLAPBOARD_CALLER_PROJECT: %q", j)
	}
}

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestInitLoadAndTokens(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")

	cfg, tok, tokPath, err := Init(cfgPath, storeDir, dbPath, "127.0.0.1:9999")
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if tok == "" {
		t.Fatal("expected generated token")
	}
	info, err := os.Stat(tokPath)
	if err != nil {
		t.Fatalf("stat token: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("token perms = %o, want 0600", perm)
	}

	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.BindAddr != cfg.BindAddr || loaded.StoreDir != storeDir || loaded.DBPath != dbPath {
		t.Fatalf("loaded mismatch: %+v", loaded)
	}
	tokens, err := loaded.ResolveTokens()
	if err != nil {
		t.Fatalf("ResolveTokens: %v", err)
	}
	if !MatchToken(tok, tokens) {
		t.Fatal("expected token match")
	}
	if MatchToken("wrong", tokens) {
		t.Fatal("unexpected match for wrong token")
	}

	// Empty bindAddr falls back to DefaultBindAddr (127.0.0.1:8311).
	cfgDef, _, _, err := Init(filepath.Join(t.TempDir(), "config.yaml"), storeDir, dbPath, "")
	if err != nil {
		t.Fatalf("Init default bind: %v", err)
	}
	if cfgDef.BindAddr != DefaultBindAddr || DefaultBindAddr != "127.0.0.1:8311" {
		t.Fatalf("default BindAddr = %q, want 127.0.0.1:8311", cfgDef.BindAddr)
	}
}

func TestPerProjectKinds(t *testing.T) {
	cfg := &Config{
		Projects: map[string]ProjectConfig{
			"home": {Kinds: []string{"chore", "errand"}},
		},
	}

	if err := cfg.ValidateKind("tillr", "bug"); err != nil {
		t.Errorf("default kind bug rejected: %v", err)
	}
	if err := cfg.ValidateKind("tillr", "task"); err != nil {
		t.Errorf("default kind task rejected: %v", err)
	}
	if err := cfg.ValidateKind("tillr", "chore"); err == nil {
		t.Error("expected chore to be rejected for default project")
	}
	if err := cfg.ValidateKind("home", "chore"); err != nil {
		t.Errorf("custom kind chore rejected: %v", err)
	}
	if err := cfg.ValidateKind("home", "bug"); err == nil {
		t.Error("expected bug to be rejected when custom kinds are set")
	}
}

func TestEffectiveBindAddrsAndClientURL(t *testing.T) {
	t.Run("nil and empty fallback", func(t *testing.T) {
		var nilCfg *Config
		if got := nilCfg.EffectiveBindAddrs(); !reflect.DeepEqual(got, []string{DefaultBindAddr}) {
			t.Fatalf("nil EffectiveBindAddrs = %v, want [%s]", got, DefaultBindAddr)
		}
		empty := &Config{}
		if got := empty.EffectiveBindAddrs(); !reflect.DeepEqual(got, []string{DefaultBindAddr}) {
			t.Fatalf("empty EffectiveBindAddrs = %v, want [%s]", got, DefaultBindAddr)
		}
		whitespace := &Config{BindAddrs: []string{"  ", ""}, BindAddr: "127.0.0.1:9001"}
		if got := whitespace.EffectiveBindAddrs(); !reflect.DeepEqual(got, []string{"127.0.0.1:9001"}) {
			t.Fatalf("whitespace BindAddrs EffectiveBindAddrs = %v, want [127.0.0.1:9001]", got)
		}
	})

	t.Run("trimmed and deduplicated bind_addrs", func(t *testing.T) {
		cfg := &Config{
			BindAddr:  "127.0.0.1:9000",
			BindAddrs: []string{" 127.0.0.1:8311 ", "100.64.0.1:8311", "127.0.0.1:8311", ""},
		}
		want := []string{"127.0.0.1:8311", "100.64.0.1:8311"}
		if got := cfg.EffectiveBindAddrs(); !reflect.DeepEqual(got, want) {
			t.Fatalf("EffectiveBindAddrs = %v, want %v", got, want)
		}
	})

	t.Run("load yaml with bind_addrs and client_url", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := `bind_addrs:
  - 127.0.0.1:8311
  - 100.64.10.20:8311
client_url: " http://100.64.10.20:8311 "
store_dir: store
db_path: flapboard.db
`
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		loaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		wantAddrs := []string{"127.0.0.1:8311", "100.64.10.20:8311"}
		if got := loaded.EffectiveBindAddrs(); !reflect.DeepEqual(got, wantAddrs) {
			t.Fatalf("EffectiveBindAddrs = %v, want %v", got, wantAddrs)
		}
		if loaded.BindAddr != "127.0.0.1:8311" {
			t.Fatalf("BindAddr alias = %q, want 127.0.0.1:8311", loaded.BindAddr)
		}
		if loaded.ClientURL != "http://100.64.10.20:8311" {
			t.Fatalf("ClientURL = %q, want http://100.64.10.20:8311", loaded.ClientURL)
		}
	})
}

func TestWebAuthConfigLoadAndDefaults(t *testing.T) {
	t.Run("default off when omitted", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := `bind_addr: 127.0.0.1:8311
store_dir: store
db_path: flapboard.db
`
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		loaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if loaded.WebAuth.Enabled {
			t.Fatal("expected WebAuth.Enabled to default to false")
		}
		if loaded.WebAuth.TrustTailscaleHeader {
			t.Fatal("expected WebAuth.TrustTailscaleHeader to default to false")
		}
		if got := loaded.WebAuth.EffectiveCookieName(); got != DefaultWebAuthCookieName {
			t.Fatalf("EffectiveCookieName = %q, want %q", got, DefaultWebAuthCookieName)
		}
	})

	t.Run("explicit web_auth options", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := `bind_addr: 127.0.0.1:8311
store_dir: store
db_path: flapboard.db
web_auth:
  enabled: true
  cookie_name: " custom_cookie "
  trust_tailscale_header: true
  tailscale_allowed_users:
    - " alice@example.com "
    - ""
    - "bob@github"
`
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		loaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !loaded.WebAuth.Enabled {
			t.Fatal("expected WebAuth.Enabled = true")
		}
		if !loaded.WebAuth.TrustTailscaleHeader {
			t.Fatal("expected WebAuth.TrustTailscaleHeader = true")
		}
		if got := loaded.WebAuth.EffectiveCookieName(); got != "custom_cookie" {
			t.Fatalf("EffectiveCookieName = %q, want custom_cookie", got)
		}
		wantUsers := []string{"alice@example.com", "bob@github"}
		if !reflect.DeepEqual(loaded.WebAuth.TailscaleAllowedUsers, wantUsers) {
			t.Fatalf("TailscaleAllowedUsers = %v, want %v", loaded.WebAuth.TailscaleAllowedUsers, wantUsers)
		}
	})
}

func TestHostAllowlist(t *testing.T) {
	t.Run("nil config allows loopback only", func(t *testing.T) {
		var nilCfg *Config
		al := nilCfg.BuildHostAllowlist()

		allowed := []string{
			"localhost",
			"localhost:8311",
			"LOCALHOST:8311",
			"127.0.0.1",
			"127.0.0.1:54321",
			"[::1]",
			"[::1]:8311",
			"host.containers.internal",
			"host.containers.internal:8311",
			"HOST.CONTAINERS.INTERNAL:8311",
			"host.docker.internal",
			"host.docker.internal:8311",
		}
		for _, h := range allowed {
			if !al.IsAllowed(h) {
				t.Errorf("IsAllowed(%q) = false, want true", h)
			}
		}

		rejected := []string{
			"",
			" ",
			" localhost",
			"evil.com",
			"evil.com:8311",
			"localhost.evil.com",
			"127.0.0.1.evil.com:8311",
			"127.0.0.1:",
			"127.0.0.1:notaport",
			"127.0.0.1:+8311",
			"127.0.0.1:0",
			"127.0.0.1:65536",
			"evil.com/@localhost",
			"[::1",
			"::1",
			"0.0.0.0",
		}
		for _, h := range rejected {
			if al.IsAllowed(h) {
				t.Errorf("IsAllowed(%q) = true, want false", h)
			}
		}
	})

	t.Run("bind_addrs client_url and yaml allowed_hosts", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := `bind_addrs:
  - 127.0.0.1:8311
  - 100.64.10.20:8311
  - "[fd7a:115c:a1e0::1]:8311"
  - 0.0.0.0:8311
  - ":8311"
  - "[::]:8311"
client_url: "https://flapboard.tail123.ts.net:8443"
allowed_hosts:
  - " board.internal "
  - "proxy.internal:8443"
  - "[fd7a::2]:8311"
  - "fd7a::3"
store_dir: store
db_path: flapboard.db
`
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		loaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		al := loaded.BuildHostAllowlist()

		allowed := []string{
			"localhost:8311",
			"127.0.0.1:8311",
			"[::1]:8311",
			"100.64.10.20",
			"100.64.10.20:8311",
			"[fd7a:115c:a1e0::1]",
			"[fd7a:115c:a1e0::1]:8311",
			"flapboard.tail123.ts.net",
			"flapboard.tail123.ts.net:8443",
			"board.internal",
			"Board.Internal:9000",
			"proxy.internal:8443",
			"[fd7a::2]:8311",
			"[fd7a::3]",
			"[fd7a::3]:8311",
		}
		for _, h := range allowed {
			if !al.IsAllowed(h) {
				t.Errorf("IsAllowed(%q) = false, want true", h)
			}
		}

		rejected := []string{
			"0.0.0.0:8311",
			"[::]:8311",
			"proxy.internal",
			"proxy.internal:9999",
			"[fd7a::2]",
			"[fd7a::2]:9999",
			"evil.com",
		}
		for _, h := range rejected {
			if al.IsAllowed(h) {
				t.Errorf("IsAllowed(%q) = true, want false", h)
			}
		}
	})
}

func TestScopedTokensConfig(t *testing.T) {
	dir := t.TempDir()
	tokFile := filepath.Join(dir, "alpha.tok")
	if err := os.WriteFile(tokFile, []byte("fb_alpha_file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	yamlBody := `
allow_projects:
  - alpha
  - beta
tokens:
  - name: admin
    value: fb_admin
  - name: alpha-jail
    file: alpha.tok
    project: ALPHA
  - name: multi-jail
    value: fb_multi
    projects:
      - " beta "
      - alpha
      - BETA
`
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	resolved, err := cfg.ResolveTokenScopes()
	if err != nil {
		t.Fatalf("ResolveTokenScopes: %v", err)
	}
	if len(resolved) != 3 {
		t.Fatalf("len(resolved) = %d, want 3", len(resolved))
	}

	tok, ok := MatchTokenScope("fb_admin", resolved)
	if !ok || len(tok.Projects) != 0 || tok.AllowCrossProjectFile {
		t.Fatalf("admin token = %+v (ok=%v), want unscoped with AllowCrossProjectFile=false", tok, ok)
	}
	tok, ok = MatchTokenScope("fb_alpha_file", resolved)
	if !ok || !reflect.DeepEqual(tok.Projects, []string{"alpha"}) || tok.AllowCrossProjectFile {
		t.Fatalf("alpha token = %+v (ok=%v), want [alpha] with AllowCrossProjectFile=false", tok, ok)
	}
	tok, ok = MatchTokenScope("fb_multi", resolved)
	if !ok || !reflect.DeepEqual(tok.Projects, []string{"beta", "alpha"}) || tok.AllowCrossProjectFile {
		t.Fatalf("multi token = %+v (ok=%v), want [beta alpha] with AllowCrossProjectFile=false", tok, ok)
	}
	if _, ok := MatchTokenScope("wrong", resolved); ok {
		t.Fatal("unexpected match for invalid token")
	}

	t.Run("allow_cross_project_file opt-in", func(t *testing.T) {
		crossCfgPath := filepath.Join(dir, "cross-config.yaml")
		crossYAML := `
allow_projects:
  - alpha
  - beta
tokens:
  - name: alpha-cross-file
    file: alpha.tok
    project: alpha
    allow_cross_project_file: true
  - name: multi-cross
    value: fb_multi_cross
    projects: [alpha, beta]
    allow_cross_project_file: true
  - name: alpha-default
    value: fb_alpha_default
    project: alpha
`
		if err := os.WriteFile(crossCfgPath, []byte(crossYAML), 0o600); err != nil {
			t.Fatal(err)
		}
		crossCfg, err := Load(crossCfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		crossResolved, err := crossCfg.ResolveTokenScopes()
		if err != nil {
			t.Fatalf("ResolveTokenScopes: %v", err)
		}
		if tok, ok := MatchTokenScope("fb_alpha_file", crossResolved); !ok || !tok.AllowCrossProjectFile || !reflect.DeepEqual(tok.Projects, []string{"alpha"}) {
			t.Fatalf("alpha-cross-file = %+v (ok=%v), want AllowCrossProjectFile=true, [alpha]", tok, ok)
		}
		if tok, ok := MatchTokenScope("fb_multi_cross", crossResolved); !ok || !tok.AllowCrossProjectFile || !reflect.DeepEqual(tok.Projects, []string{"alpha", "beta"}) {
			t.Fatalf("multi-cross = %+v (ok=%v), want AllowCrossProjectFile=true, [alpha beta]", tok, ok)
		}
		if tok, ok := MatchTokenScope("fb_alpha_default", crossResolved); !ok || tok.AllowCrossProjectFile {
			t.Fatalf("alpha-default = %+v (ok=%v), want AllowCrossProjectFile=false", tok, ok)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		badSlug := &Config{Tokens: []TokenEntry{{Name: "bad", Value: "v", Project: "Not Valid!"}}}
		if err := badSlug.ValidateTokens(); err == nil {
			t.Error("expected error for invalid slug")
		}
		emptyProjects := &Config{Tokens: []TokenEntry{{Name: "empty", Value: "v", Projects: []string{"  "}}}}
		if err := emptyProjects.ValidateTokens(); err == nil {
			t.Error("expected error for whitespace-only projects")
		}
		if disallowed := (&Config{
			AllowProjects: []string{"alpha"},
			Tokens:        []TokenEntry{{Name: "other", Value: "v", Project: "beta"}},
		}); disallowed.ValidateTokens() == nil {
			t.Error("expected error for project outside allow_projects")
		}
	})
}

func TestGitHubUpstreamConfigDefaults(t *testing.T) {
	t.Run("defaults when omitted", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := `bind_addr: 127.0.0.1:8311
store_dir: store
db_path: flapboard.db
`
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		loaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if loaded.GitHubUpstream.Enabled {
			t.Fatal("expected GitHubUpstream.Enabled to default to false")
		}
		if !loaded.GitHubUpstream.EffectiveAllowSelfFeedback() {
			t.Fatal("expected GitHubUpstream.EffectiveAllowSelfFeedback() to default to true")
		}
	})

	t.Run("explicit allow_self_feedback false", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := `bind_addr: 127.0.0.1:8311
store_dir: store
db_path: flapboard.db
github_upstream:
  enabled: true
  allow_self_feedback: false
`
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		loaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if !loaded.GitHubUpstream.Enabled {
			t.Fatal("expected GitHubUpstream.Enabled = true")
		}
		if loaded.GitHubUpstream.EffectiveAllowSelfFeedback() {
			t.Fatal("expected GitHubUpstream.EffectiveAllowSelfFeedback() = false")
		}
	})
}

func TestEnableGitHubUpstreamRoundTrip(t *testing.T) {
	t.Run("adds github_upstream block preserving comments and fields", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := `# host configuration
bind_addr: 127.0.0.1:8311
store_dir: store
db_path: flapboard.db
allow_projects:
  - tillr
tokens:
  - name: default
    file: token
`
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}

		cfg, err := EnableGitHubUpstream(cfgPath)
		if err != nil {
			t.Fatalf("EnableGitHubUpstream: %v", err)
		}
		if !cfg.GitHubUpstream.Enabled {
			t.Fatal("expected GitHubUpstream.Enabled = true")
		}
		if !cfg.GitHubUpstream.EffectiveAllowSelfFeedback() {
			t.Fatal("expected EffectiveAllowSelfFeedback() = true")
		}
		if cfg.BindAddr != "127.0.0.1:8311" || !reflect.DeepEqual(cfg.AllowProjects, []string{"tillr"}) {
			t.Fatalf("existing fields clobbered: %+v", cfg)
		}

		info, err := os.Stat(cfgPath)
		if err != nil {
			t.Fatalf("stat config: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("config perms = %o, want 0600", perm)
		}

		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("read config: %v", err)
		}
		rawStr := string(raw)
		if !strings.Contains(rawStr, "# host configuration") {
			t.Fatalf("expected comment to be preserved, got:\n%s", rawStr)
		}
		if !strings.Contains(rawStr, "store_dir: store") {
			t.Fatalf("expected relative store_dir to be preserved, got:\n%s", rawStr)
		}
	})

	t.Run("updates existing github_upstream block without clobbering allow_self_feedback", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := `bind_addr: 127.0.0.1:8311
store_dir: store
db_path: flapboard.db
github_upstream:
  enabled: false
  allow_self_feedback: false
`
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}

		cfg, err := EnableGitHubUpstream(cfgPath)
		if err != nil {
			t.Fatalf("EnableGitHubUpstream: %v", err)
		}
		if !cfg.GitHubUpstream.Enabled {
			t.Fatal("expected GitHubUpstream.Enabled = true")
		}
		if cfg.GitHubUpstream.EffectiveAllowSelfFeedback() {
			t.Fatal("expected EffectiveAllowSelfFeedback() to stay false")
		}

		reloaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load after enable: %v", err)
		}
		if !reloaded.GitHubUpstream.Enabled || reloaded.GitHubUpstream.EffectiveAllowSelfFeedback() {
			t.Fatalf("reloaded GitHubUpstream = %+v", reloaded.GitHubUpstream)
		}
	})
}

func TestDefaultPathsAndLegacyDB(t *testing.T) {
	t.Run("XDG_STATE_HOME and XDG_DATA_HOME defaults without legacy db", func(t *testing.T) {
		home := t.TempDir()
		xdgConfig := filepath.Join(home, "cfg")
		xdgData := filepath.Join(home, "data")
		xdgState := filepath.Join(home, "state")
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", xdgConfig)
		t.Setenv("XDG_DATA_HOME", xdgData)
		t.Setenv("XDG_STATE_HOME", xdgState)

		wantStore := filepath.Join(xdgData, "flapboard", "store")
		wantDB := filepath.Join(xdgState, "flapboard", "flapboard.db")

		cfg, _, _, err := Init("", "", "", "")
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		if cfg.StoreDir != wantStore {
			t.Fatalf("Init StoreDir = %q, want %q", cfg.StoreDir, wantStore)
		}
		if cfg.DBPath != wantDB {
			t.Fatalf("Init DBPath = %q, want %q", cfg.DBPath, wantDB)
		}

		// Load on a config.yaml that omits db_path resolves to XDG_STATE_HOME.
		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(cfgPath, []byte("store_dir: "+wantStore+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if loaded.DBPath != wantDB {
			t.Fatalf("Load DBPath = %q, want %q", loaded.DBPath, wantDB)
		}
	})

	t.Run("HOME fallback when XDG vars unset", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_DATA_HOME", "")
		t.Setenv("XDG_STATE_HOME", "")

		wantStore := filepath.Join(home, ".local", "share", "flapboard", "store")
		wantDB := filepath.Join(home, ".local", "state", "flapboard", "flapboard.db")

		gotStore, err := DefaultStoreDir()
		if err != nil {
			t.Fatalf("DefaultStoreDir: %v", err)
		}
		if gotStore != wantStore {
			t.Fatalf("DefaultStoreDir = %q, want %q", gotStore, wantStore)
		}

		gotDB, err := DefaultDBPath()
		if err != nil {
			t.Fatalf("DefaultDBPath: %v", err)
		}
		if gotDB != wantDB {
			t.Fatalf("DefaultDBPath = %q, want %q", gotDB, wantDB)
		}
	})

	t.Run("explicit db_path in config.yaml is preserved", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
		t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))

		dir := t.TempDir()
		absExplicit := filepath.Join(dir, "custom", "my.db")
		cfgAbs := filepath.Join(dir, "abs.yaml")
		if err := os.WriteFile(cfgAbs, []byte("db_path: "+absExplicit+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		loadedAbs, err := Load(cfgAbs)
		if err != nil {
			t.Fatalf("Load abs: %v", err)
		}
		if loadedAbs.DBPath != absExplicit {
			t.Fatalf("Load abs DBPath = %q, want %q", loadedAbs.DBPath, absExplicit)
		}

		cfgRel := filepath.Join(dir, "rel.yaml")
		if err := os.WriteFile(cfgRel, []byte("db_path: local.db\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		loadedRel, err := Load(cfgRel)
		if err != nil {
			t.Fatalf("Load rel: %v", err)
		}
		wantRel := filepath.Join(dir, "local.db")
		if loadedRel.DBPath != wantRel {
			t.Fatalf("Load rel DBPath = %q, want %q", loadedRel.DBPath, wantRel)
		}
	})

	t.Run("legacy db at prior default location is preserved when db_path unset", func(t *testing.T) {
		home := t.TempDir()
		xdgConfig := filepath.Join(home, "cfg")
		xdgData := filepath.Join(home, "data")
		xdgState := filepath.Join(home, "state")
		t.Setenv("HOME", home)
		t.Setenv("XDG_CONFIG_HOME", xdgConfig)
		t.Setenv("XDG_DATA_HOME", xdgData)
		t.Setenv("XDG_STATE_HOME", xdgState)

		legacyDB := filepath.Join(xdgData, "flapboard", "flapboard.db")
		if err := os.MkdirAll(filepath.Dir(legacyDB), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(legacyDB, []byte("legacy-sqlite"), 0o600); err != nil {
			t.Fatal(err)
		}

		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:8311\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if loaded.DBPath != legacyDB {
			t.Fatalf("Load DBPath = %q, want legacy %q", loaded.DBPath, legacyDB)
		}

		cfg, _, _, err := Init("", "", "", "")
		if err != nil {
			t.Fatalf("Init: %v", err)
		}
		if cfg.DBPath != legacyDB {
			t.Fatalf("Init DBPath = %q, want legacy %q", cfg.DBPath, legacyDB)
		}
	})
}

func TestGitHubOrgSyncConfig(t *testing.T) {
	t.Run("defaults and yaml round-trip", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := `store_dir: store
db_path: flapboard.db
github_sync:
  orgs:
    - org: mschulkind-oss
    - org: other-org
      enabled: false
      issues: false
      pull_requests: false
      include_archived: true
      discovery_interval: 30m
      poll_interval: 2m
      fallback_project: triage
`
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if len(loaded.GitHubSync.Orgs) != 2 {
			t.Fatalf("Orgs len = %d, want 2", len(loaded.GitHubSync.Orgs))
		}
		first := loaded.GitHubSync.Orgs[0]
		if !first.EffectiveEnabled() || !first.EffectiveIssues() || !first.EffectivePullRequests() {
			t.Fatalf("expected nil bools to default true: %+v", first)
		}
		if first.IncludeArchived {
			t.Fatalf("expected IncludeArchived default false")
		}
		if d, err := first.EffectiveDiscoveryInterval(); err != nil || d != 15*time.Minute {
			t.Fatalf("EffectiveDiscoveryInterval = %v, %v; want 15m", d, err)
		}
		if d, err := first.EffectivePollInterval(); err != nil || d != 60*time.Second {
			t.Fatalf("EffectivePollInterval = %v, %v; want 60s", d, err)
		}
		if got := first.EffectiveFallbackProject(); got != "inbox" {
			t.Fatalf("EffectiveFallbackProject = %q, want inbox", got)
		}
		if err := first.Validate(); err != nil {
			t.Fatalf("first.Validate: %v", err)
		}
		if !loaded.GitHubSync.PullRequestsEnabled() {
			t.Fatal("expected PullRequestsEnabled() true when first org is enabled with PRs")
		}

		second := loaded.GitHubSync.Orgs[1]
		if second.EffectiveEnabled() || second.EffectiveIssues() || second.EffectivePullRequests() {
			t.Fatalf("expected explicit false bools to be false: %+v", second)
		}
		if !second.IncludeArchived {
			t.Fatalf("expected IncludeArchived true")
		}
		if d, err := second.EffectiveDiscoveryInterval(); err != nil || d != 30*time.Minute {
			t.Fatalf("second EffectiveDiscoveryInterval = %v, %v; want 30m", d, err)
		}
		if d, err := second.EffectivePollInterval(); err != nil || d != 2*time.Minute {
			t.Fatalf("second EffectivePollInterval = %v, %v; want 2m", d, err)
		}
		if got := second.EffectiveFallbackProject(); got != "triage" {
			t.Fatalf("second EffectiveFallbackProject = %q, want triage", got)
		}
	})

	t.Run("PullRequestsEnabled false when disabled or empty", func(t *testing.T) {
		if (GitHubOrgSyncConfig{}).PullRequestsEnabled() {
			t.Fatal("empty config should not have PullRequestsEnabled")
		}
		f := false
		cfg := GitHubOrgSyncConfig{
			Orgs: []GitHubOrgConfig{
				{Org: "a", Enabled: &f},
				{Org: "b", PullRequests: &f},
			},
		}
		if cfg.PullRequestsEnabled() {
			t.Fatal("expected PullRequestsEnabled() false")
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		f := false
		cases := []struct {
			name string
			cfg  GitHubOrgConfig
		}{
			{"empty org", GitHubOrgConfig{Org: ""}},
			{"org with slash", GitHubOrgConfig{Org: "owner/repo"}},
			{"bad discovery interval", GitHubOrgConfig{Org: "org", DiscoveryInterval: "nope"}},
			{"zero discovery interval", GitHubOrgConfig{Org: "org", DiscoveryInterval: "0s"}},
			{"bad poll interval", GitHubOrgConfig{Org: "org", PollInterval: "bad"}},
			{"negative poll interval", GitHubOrgConfig{Org: "org", PollInterval: "-5s"}},
			{"both disabled", GitHubOrgConfig{Org: "org", Issues: &f, PullRequests: &f}},
		}
		for _, tc := range cases {
			if err := tc.cfg.Validate(); err == nil {
				t.Errorf("%s: expected validation error, got nil", tc.name)
			}
		}
	})
}

func TestWebImagesConfig(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yamlBody := `store_dir: store
db_path: flapboard.db
web_images:
  allowed_hosts:
    - " https://GitHub.com/ "
    - "*.githubusercontent.com"
    - "github.com"
    - "http://insecure.example.com"
    - "bad; img-src *"
    - "*"
    - "dependabot-badges.githubapp.com"
`
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := []string{"github.com", "*.githubusercontent.com", "dependabot-badges.githubapp.com"}
	if got := loaded.WebImages.EffectiveAllowedHosts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("EffectiveAllowedHosts = %v, want %v", got, want)
	}

	if !MatchesAllowedImageHost("user-images.githubusercontent.com", want) {
		t.Fatal("expected subdomain to match *.githubusercontent.com")
	}
	if MatchesAllowedImageHost("githubusercontent.com", want) {
		t.Fatal("bare domain should not match *.githubusercontent.com")
	}
	if !MatchesAllowedImageHost("GitHub.com", want) {
		t.Fatal("expected case-insensitive exact match for github.com")
	}
	if MatchesAllowedImageHost("tracker.example.com", want) {
		t.Fatal("unexpected match for tracker.example.com")
	}
}

func TestGitHubPRSearchAllowlistValidation(t *testing.T) {
	t.Run("yaml round-trip and defaults", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yamlBody := `store_dir: store
db_path: flapboard.db
github_sync:
  pr_discovery:
    allowlist:
      - "mschulkind-oss/*"
      - "acme/widget"
      - "*"
    outgoing_project: my-work
    review_requested_project: code-review
    poll_interval: 2m
`
		if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
			t.Fatal(err)
		}
		loaded, err := Load(cfgPath)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		d := loaded.GitHubSync.PRDiscovery
		if !d.EffectiveEnabled() {
			t.Fatal("expected PRDiscovery.EffectiveEnabled() true")
		}
		if err := d.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if len(d.Allowlist) != 3 {
			t.Fatalf("Allowlist len = %d, want 3", len(d.Allowlist))
		}
		if got := d.EffectiveOutgoingProject(); got != "my-work" {
			t.Fatalf("EffectiveOutgoingProject = %q, want my-work", got)
		}
		if got := d.EffectiveReviewRequestedProject(); got != "code-review" {
			t.Fatalf("EffectiveReviewRequestedProject = %q, want code-review", got)
		}
		if iv, err := d.EffectivePollInterval(); err != nil || iv != 2*time.Minute {
			t.Fatalf("EffectivePollInterval = %v, %v; want 2m", iv, err)
		}
		if !loaded.GitHubSync.PullRequestsEnabled() {
			t.Fatal("expected PullRequestsEnabled() true when pr_discovery has allowlist")
		}
	})

	t.Run("defaults when target projects and interval omitted", func(t *testing.T) {
		d := GitHubPRDiscoveryConfig{
			Allowlist: []string{"mschulkind-oss/flapboard"},
		}
		if err := d.Validate(); err != nil {
			t.Fatalf("Validate: %v", err)
		}
		if got := d.EffectiveOutgoingProject(); got != "inbox" {
			t.Fatalf("EffectiveOutgoingProject = %q, want inbox", got)
		}
		if got := d.EffectiveReviewRequestedProject(); got != "inbox" {
			t.Fatalf("EffectiveReviewRequestedProject = %q, want inbox", got)
		}
		if iv, err := d.EffectivePollInterval(); err != nil || iv != DefaultGitHubOrgPollInterval {
			t.Fatalf("EffectivePollInterval = %v, %v; want %v", iv, err, DefaultGitHubOrgPollInterval)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		cases := []struct {
			name string
			cfg  GitHubPRDiscoveryConfig
		}{
			{"empty allowlist pattern", GitHubPRDiscoveryConfig{Allowlist: []string{""}}},
			{"bare org without wildcard", GitHubPRDiscoveryConfig{Allowlist: []string{"mschulkind-oss"}}},
			{"wildcard org with repo", GitHubPRDiscoveryConfig{Allowlist: []string{"*/repo"}}},
			{"too many slashes", GitHubPRDiscoveryConfig{Allowlist: []string{"a/b/c"}}},
			{"invalid chars in org", GitHubPRDiscoveryConfig{Allowlist: []string{"bad org/repo"}}},
			{"invalid outgoing project slug", GitHubPRDiscoveryConfig{Allowlist: []string{"*"}, OutgoingProject: "Bad Slug!"}},
			{"invalid review_requested project slug", GitHubPRDiscoveryConfig{Allowlist: []string{"*"}, ReviewRequestedProject: "Bad Slug!"}},
			{"bad poll interval", GitHubPRDiscoveryConfig{Allowlist: []string{"*"}, PollInterval: "soon"}},
			{"zero poll interval", GitHubPRDiscoveryConfig{Allowlist: []string{"*"}, PollInterval: "0s"}},
		}
		for _, tc := range cases {
			if err := tc.cfg.Validate(); err == nil {
				t.Errorf("%s: expected validation error, got nil", tc.name)
			}
		}
	})
}

func TestNormalizeBridgesAppliesFailClosedDefaults(t *testing.T) {
	got, err := NormalizeBridges([]BridgeConfig{
		{Name: " Family ", RemoteURL: "https://family.example.net", Projects: []string{" Demo "}},
		{Name: "work", RemoteURL: "http://work.lan:8080", Projects: []string{"oss"}, TrustMode: "SAME_TRUST"},
	}, "/cfg")
	if err != nil {
		t.Fatalf("NormalizeBridges: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	cross := got[0]
	if cross.Name != "family" || cross.Direction != "push" || cross.TrustMode != "cross_trust" {
		t.Fatalf("cross defaults = %+v, want push/cross_trust", cross)
	}
	if !reflect.DeepEqual(cross.Visibilities, []string{"public"}) {
		t.Fatalf("cross_trust default visibilities = %v, want [public]", cross.Visibilities)
	}
	if !reflect.DeepEqual(cross.Projects, []string{"demo"}) {
		t.Fatalf("projects = %v, want [demo]", cross.Projects)
	}
	same := got[1]
	if same.TrustMode != "same_trust" {
		t.Fatalf("trust_mode = %q, want same_trust", same.TrustMode)
	}
	if !reflect.DeepEqual(same.Visibilities, []string{"public", "peers"}) {
		t.Fatalf("same_trust default visibilities = %v, want [public peers]", same.Visibilities)
	}
}

func TestNormalizeBridgesRejectsInvalidConfig(t *testing.T) {
	valid := func() BridgeConfig {
		return BridgeConfig{Name: "family", RemoteURL: "https://family.example.net", Projects: []string{"demo"}}
	}
	cases := map[string]func(*BridgeConfig){
		"empty projects":        func(b *BridgeConfig) { b.Projects = []string{" ", ""} },
		"private visibility":    func(b *BridgeConfig) { b.Visibilities = []string{"public", "private"} },
		"unknown visibility":    func(b *BridgeConfig) { b.Visibilities = []string{"secret"} },
		"invalid direction":     func(b *BridgeConfig) { b.Direction = "sideways" },
		"invalid trust_mode":    func(b *BridgeConfig) { b.TrustMode = "open" },
		"ftp remote_url":        func(b *BridgeConfig) { b.RemoteURL = "ftp://family.example.net" },
		"missing remote host":   func(b *BridgeConfig) { b.RemoteURL = "https://" },
		"bad name":              func(b *BridgeConfig) { b.Name = "Bad Name" },
		"empty project map key": func(b *BridgeConfig) { b.ProjectMap = map[string]string{"": "x"} },
		"bad poll_interval":     func(b *BridgeConfig) { b.PollInterval = "soon" },
		"zero poll_interval":    func(b *BridgeConfig) { b.PollInterval = "0s" },
	}
	for label, mutate := range cases {
		b := valid()
		mutate(&b)
		if _, err := NormalizeBridges([]BridgeConfig{b}, "/cfg"); err == nil {
			t.Errorf("%s: NormalizeBridges = nil error, want rejection", label)
		}
	}
	dup := []BridgeConfig{valid(), valid()}
	if _, err := NormalizeBridges(dup, "/cfg"); err == nil {
		t.Error("duplicate bridge names must be rejected")
	}
}

func TestNormalizeBridgesEmptyIsNil(t *testing.T) {
	got, err := NormalizeBridges(nil, "/cfg")
	if err != nil || got != nil {
		t.Fatalf("NormalizeBridges(nil) = %v, %v; want nil, nil", got, err)
	}
}

func TestLoadResolvesBridgeTokenFileAndValidates(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfgYAML := `store_dir: store
db_path: flapboard.db
bridges:
  - name: family
    remote_url: https://family.example.net
    token_file: secrets/family.token
    projects: [demo]
    tags: [Home]
`
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Bridges) != 1 {
		t.Fatalf("Bridges = %+v, want one bridge", cfg.Bridges)
	}
	b := cfg.Bridges[0]
	if want := filepath.Join(dir, "secrets/family.token"); b.TokenFile != want {
		t.Fatalf("TokenFile = %q, want %q", b.TokenFile, want)
	}
	if b.Direction != "push" || b.TrustMode != "cross_trust" || !reflect.DeepEqual(b.Tags, []string{"home"}) {
		t.Fatalf("bridge defaults/tags not applied: %+v", b)
	}

	bad := strings.Replace(cfgYAML, "projects: [demo]", "projects: []", 1)
	if err := os.WriteFile(cfgPath, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(cfgPath); err == nil {
		t.Fatal("Load with empty bridge projects = nil error, want rejection")
	}
}

func TestBridgeEffectivePollIntervalDefaultsAndParses(t *testing.T) {
	got, err := NormalizeBridges([]BridgeConfig{
		{Name: "fast", RemoteURL: "https://fast.example.net", Projects: []string{"demo"}, PollInterval: " 5s "},
		{Name: "plain", RemoteURL: "https://plain.example.net", Projects: []string{"demo"}},
	}, "/cfg")
	if err != nil {
		t.Fatalf("NormalizeBridges: %v", err)
	}
	fast, err := got[0].EffectivePollInterval()
	if err != nil || fast != 5*time.Second {
		t.Fatalf("fast interval = %v, %v; want 5s", fast, err)
	}
	plain, err := got[1].EffectivePollInterval()
	if err != nil || plain != 60*time.Second || DefaultBridgePollInterval != 60*time.Second {
		t.Fatalf("default interval = %v, %v; want 60s", plain, err)
	}
	if _, err := (BridgeConfig{Name: "x", PollInterval: "-1s"}).EffectivePollInterval(); err == nil {
		t.Fatal("negative poll_interval must be rejected")
	}
}

func TestExternalDefaultsConfigValidation(t *testing.T) {
	for _, body := range []string{
		"policy:\n  external_defaults:\n    consider: maybe\n",
		"policy:\n  external_defaults:\n    repair: always\n",
		"policy:\n  external_defaults:\n    design: hold\n",
	} {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(cfgPath); err == nil {
			t.Fatalf("Load(%q) accepted an unknown external_defaults value", body)
		}
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	valid := `policy:
  external_defaults:
    consider: hold
    repair: label
    design: allow
tokens:
  - name: verifier
    value: fb_verifier
    defect_verifier: true
    external_identities:
      - " GitHub:Alice "
`
	if err := os.WriteFile(cfgPath, []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load valid external_defaults: %v", err)
	}
	if cfg.Policy.ExternalDefaults == nil || cfg.Policy.ExternalDefaults.Consider != "hold" ||
		cfg.Policy.ExternalDefaults.Repair != "label" || cfg.Policy.ExternalDefaults.Design != "allow" {
		t.Fatalf("ExternalDefaults = %+v", cfg.Policy.ExternalDefaults)
	}
	resolved, err := cfg.ResolveTokenScopes()
	if err != nil {
		t.Fatalf("ResolveTokenScopes: %v", err)
	}
	if len(resolved) != 1 || !resolved[0].DefectVerifier || !reflect.DeepEqual(resolved[0].ExternalIdentities, []string{"github:alice"}) {
		t.Fatalf("resolved token = %+v", resolved)
	}

	badIdentity := strings.Replace(valid, "GitHub:Alice", "alice", 1)
	if err := os.WriteFile(cfgPath, []byte(badIdentity), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(cfgPath); err == nil {
		t.Fatal("Load accepted an external identity without <adapter>:<login>")
	}
}

func TestEditGitHubUpstreamPreservesExternalFields(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	body := `bind_addr: 127.0.0.1:8311
store_dir: store
policy:
  external_defaults:
    consider: hold
    repair: ask
tokens:
  - name: verifier
    value: fb_verifier
    defect_verifier: true
    external_identities:
      - github:alice
`
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableGitHubUpstream(cfgPath); err != nil {
		t.Fatalf("EnableGitHubUpstream: %v", err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Policy.ExternalDefaults == nil || cfg.Policy.ExternalDefaults.Consider != "hold" || cfg.Policy.ExternalDefaults.Repair != "ask" {
		t.Fatalf("policy.external_defaults clobbered: %+v", cfg.Policy.ExternalDefaults)
	}
	resolved, err := cfg.ResolveTokenScopes()
	if err != nil {
		t.Fatalf("ResolveTokenScopes: %v", err)
	}
	if len(resolved) != 1 || !resolved[0].DefectVerifier || !reflect.DeepEqual(resolved[0].ExternalIdentities, []string{"github:alice"}) {
		t.Fatalf("token fields clobbered: %+v", resolved)
	}
}

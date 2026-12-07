package config

import (
	"os"
	"path/filepath"
	"testing"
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

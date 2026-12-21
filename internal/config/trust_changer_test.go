package config

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestTrustChangerYAMLAndResolution(t *testing.T) {
	var cfg Config
	src := "tokens:\n  - name: triage\n    value: abc\n    trust_changer: true\n  - name: plain\n    value: def\n"
	if err := yaml.Unmarshal([]byte(src), &cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.Tokens[0].TrustChanger || cfg.Tokens[1].TrustChanger {
		t.Fatalf("trust_changer parsed as %+v", cfg.Tokens)
	}
	resolved, err := cfg.ResolveTokenScopes()
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 2 || !resolved[0].TrustChanger || resolved[1].TrustChanger {
		t.Fatalf("resolved trust_changer = %+v", resolved)
	}
}

func TestTrustChangerResolvesFromTokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(path, []byte("filetok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Tokens: []TokenEntry{{Name: "fromfile", File: path, TrustChanger: true}}}
	resolved, err := cfg.ResolveTokenScopes()
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 1 || !resolved[0].TrustChanger {
		t.Fatalf("file-backed token lost trust_changer: %+v", resolved)
	}
}

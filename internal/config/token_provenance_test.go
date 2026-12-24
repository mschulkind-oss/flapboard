package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestTokenProvenanceYAMLAndResolution(t *testing.T) {
	src := `
tokens:
  - name: mobile-owner
    value: tok-owner
    provenance: " mobile:voice "
  - name: mobile-peer
    value: tok-peer
    provenance: mobile:tablet
    trust: PEER
  - name: plain
    value: tok-plain
`
	var cfg Config
	if err := yaml.Unmarshal([]byte(src), &cfg); err != nil {
		t.Fatal(err)
	}
	resolved, err := cfg.ResolveTokenScopes()
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 3 {
		t.Fatalf("len(resolved) = %d, want 3", len(resolved))
	}
	if resolved[0].Provenance != "mobile:voice" || resolved[0].Trust != "" {
		t.Fatalf("owner token = %+v", resolved[0])
	}
	if resolved[1].Provenance != "mobile:tablet" || resolved[1].Trust != "peer" {
		t.Fatalf("peer token = %+v", resolved[1])
	}
	if resolved[2].Provenance != "" || resolved[2].Trust != "" {
		t.Fatalf("plain token = %+v", resolved[2])
	}
}

func TestTokenProvenanceResolvesFromTokenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(path, []byte("filetok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Tokens: []TokenEntry{{
		Name:       "mobile-file",
		File:       path,
		Provenance: "mobile:voice",
		Trust:      "untrusted",
	}}}
	resolved, err := cfg.ResolveTokenScopes()
	if err != nil {
		t.Fatal(err)
	}
	if len(resolved) != 1 || resolved[0].Provenance != "mobile:voice" || resolved[0].Trust != "untrusted" {
		t.Fatalf("file-backed token = %+v", resolved)
	}
}

func TestTokenProvenanceRejectsInvalidTrust(t *testing.T) {
	cfg := Config{Tokens: []TokenEntry{{
		Name:  "bad-trust",
		Value: "tok-bad",
		Trust: "bogus",
	}}}
	err := cfg.ValidateTokens()
	if err == nil {
		t.Fatal("expected error for invalid trust value")
	}
	if !strings.Contains(err.Error(), "bad-trust") {
		t.Fatalf("error %q should name token bad-trust", err.Error())
	}
}

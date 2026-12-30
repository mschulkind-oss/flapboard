package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestGitHubOrgFallbackProjectValidatedAndLowercased(t *testing.T) {
	ok := GitHubOrgConfig{Org: "acme", FallbackProject: "  Inbox-Sync "}
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid fallback rejected: %v", err)
	}
	if ok.FallbackProject != "inbox-sync" {
		t.Fatalf("Validate left FallbackProject = %q; want normalized", ok.FallbackProject)
	}
	if got := ok.EffectiveFallbackProject(); got != "inbox-sync" {
		t.Fatalf("EffectiveFallbackProject = %q; want lowercased", got)
	}
	for _, bad := range []string{"../etc", "a/b", "-lead", "has space"} {
		c := GitHubOrgConfig{Org: "acme", FallbackProject: bad}
		if err := c.Validate(); err == nil {
			t.Fatalf("fallback %q accepted; want rejection", bad)
		}
	}
}

func TestValidTokenKindIsClosedEnum(t *testing.T) {
	for _, k := range []string{"", "project", "jail", "poller", "bridge", "proxy", "PROJECT"} {
		if !ValidTokenKind(k) {
			t.Fatalf("kind %q rejected; want accepted", k)
		}
	}
	for _, k := range []string{"admin", "root", "project ", "proxy;", "jail/x"} {
		if ValidTokenKind(k) {
			t.Fatalf("kind %q accepted; want rejected", k)
		}
	}
}

func TestValidateTokensRejectsUnknownKind(t *testing.T) {
	c := &Config{Tokens: []TokenEntry{{Name: "t1", Value: "x", Kind: "superuser"}}}
	if err := c.ValidateTokens(); err == nil {
		t.Fatal("ValidateTokens accepted unknown kind")
	}
	if _, err := c.ResolveTokenScopes(); err == nil {
		t.Fatal("ResolveTokenScopes accepted unknown kind")
	}
}

func TestEnsureHumanTokenIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "human.token")
	first, err := EnsureHumanToken(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := EnsureHumanToken(path)
	if err != nil {
		t.Fatal(err)
	}
	if first == "" || first != second {
		t.Fatalf("token changed across calls: %q vs %q", first, second)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(raw)) != first {
		t.Fatalf("file %q does not hold the returned token", raw)
	}
}

func TestSetYAMLScalarClearsStaleChildrenAndAlias(t *testing.T) {
	var doc yaml.Node
	src := "anchor: &a {x: 1}\nkey: {nested: 2}\nref: *a\n"
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		t.Fatal(err)
	}
	m := doc.Content[0]
	setYAMLScalar(m, "key", "!!bool", "true")
	setYAMLScalar(m, "ref", "!!bool", "false")
	for _, idx := range []int{3, 5} {
		v := m.Content[idx]
		if v.Kind != yaml.ScalarNode || len(v.Content) != 0 || v.Alias != nil {
			t.Fatalf("stale state kept at %d: %+v", idx, v)
		}
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "key: true") || !strings.Contains(string(out), "ref: false") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestGitHubUpstreamIsSidingEnabled(t *testing.T) {
	legacy := GitHubUpstreamConfig{Enabled: true}
	if !legacy.IsSidingEnabled("anything") {
		t.Fatal("legacy global enabled must opt in every siding")
	}
	scoped := GitHubUpstreamConfig{Sidings: []string{" Pi ", "podman"}}
	if !scoped.IsSidingEnabled("pi") || !scoped.IsSidingEnabled("PODMAN") {
		t.Fatal("normalized membership should match")
	}
	if scoped.IsSidingEnabled("ghostty") {
		t.Fatal("siding isolation: pi/podman must not enable ghostty")
	}
	if scoped.IsSidingEnabled("") {
		t.Fatal("empty slug must not be enabled")
	}
	if (GitHubUpstreamConfig{}).IsSidingEnabled("pi") {
		t.Fatal("zero config must not enable a siding")
	}
}

func TestEnableDisableGitHubUpstreamSidingRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	body := "# host\nbind_addr: 127.0.0.1:8311\ngithub_upstream:\n  allow_self_feedback: false\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := EnableGitHubUpstreamSiding(cfgPath, " Pi ")
	if err != nil {
		t.Fatalf("enable siding: %v", err)
	}
	if !reflect.DeepEqual(cfg.GitHubUpstream.Sidings, []string{"pi"}) {
		t.Fatalf("sidings = %v, want [pi]", cfg.GitHubUpstream.Sidings)
	}
	if cfg.GitHubUpstream.Enabled {
		t.Fatal("siding enable must not flip the global flag")
	}
	if cfg.GitHubUpstream.EffectiveAllowSelfFeedback() {
		t.Fatal("existing allow_self_feedback clobbered")
	}

	// Idempotent add.
	if cfg, err = EnableGitHubUpstreamSiding(cfgPath, "pi"); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cfg.GitHubUpstream.Sidings, []string{"pi"}) {
		t.Fatalf("duplicate add produced %v", cfg.GitHubUpstream.Sidings)
	}
	if _, err := EnableGitHubUpstreamSiding(cfgPath, "podman"); err != nil {
		t.Fatal(err)
	}

	cfg, err = DisableGitHubUpstreamSiding(cfgPath, "pi")
	if err != nil {
		t.Fatalf("disable siding: %v", err)
	}
	if !reflect.DeepEqual(cfg.GitHubUpstream.Sidings, []string{"podman"}) {
		t.Fatalf("after disable sidings = %v, want [podman]", cfg.GitHubUpstream.Sidings)
	}
	if cfg.GitHubUpstream.IsSidingEnabled("pi") || !cfg.GitHubUpstream.IsSidingEnabled("podman") {
		t.Fatal("disable must only affect the named siding")
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "# host") || !strings.Contains(string(raw), "bind_addr") {
		t.Fatalf("unrelated config clobbered:\n%s", raw)
	}

	// Removing the last siding drops the list entirely.
	if cfg, err = DisableGitHubUpstreamSiding(cfgPath, "podman"); err != nil {
		t.Fatal(err)
	}
	if len(cfg.GitHubUpstream.Sidings) != 0 {
		t.Fatalf("sidings = %v, want empty", cfg.GitHubUpstream.Sidings)
	}
	raw, _ = os.ReadFile(cfgPath)
	if strings.Contains(string(raw), "sidings") {
		t.Fatalf("empty sidings key should be removed:\n%s", raw)
	}
}

func TestGitHubUpstreamSidingRejectsInvalidSlug(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:8311\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EnableGitHubUpstreamSiding(cfgPath, "bad slug/../x"); err == nil {
		t.Fatal("expected invalid slug error")
	}
}

func TestDisableGitHubUpstreamBareKeepsSidings(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("github_upstream:\n  enabled: true\n  sidings: [pi]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := DisableGitHubUpstream(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GitHubUpstream.Enabled || !reflect.DeepEqual(cfg.GitHubUpstream.Sidings, []string{"pi"}) {
		t.Fatalf("bare disable = %+v", cfg.GitHubUpstream)
	}
}

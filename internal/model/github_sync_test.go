package model

import (
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestGitHubSyncConfigDefaultsAndValidation(t *testing.T) {
	var c GitHubSyncConfig
	if d, err := c.EffectivePollInterval(); err != nil || d != 60*time.Second {
		t.Fatalf("default interval = %v err=%v", d, err)
	}
	if !c.EffectiveRequireHumanApproval() {
		t.Fatal("require_human_approval must default to true")
	}
	f := false
	c.RequireHumanApproval = &f
	if c.EffectiveRequireHumanApproval() {
		t.Fatal("explicit false ignored")
	}
	if c.EffectiveRepo(" o/p ") != "o/p" {
		t.Fatal("repo should fall back to project repo")
	}
	c.Repo = "x/y"
	if c.EffectiveRepo("o/p") != "x/y" {
		t.Fatal("explicit repo should win")
	}
	for _, bad := range []string{"soon", "0s", "-5s"} {
		c.PollInterval = bad
		if _, err := c.EffectivePollInterval(); err == nil {
			t.Errorf("poll_interval %q accepted", bad)
		}
	}
	c.PollInterval = "5m"
	if d, _ := c.EffectivePollInterval(); d != 5*time.Minute {
		t.Fatalf("interval = %v", d)
	}
}

func TestProjectSyncYAMLRoundTripIsOptIn(t *testing.T) {
	raw := "slug: p\nsync:\n  github:\n    enabled: true\n    repo: o/r\n    issues: true\n    pull_requests: true\n    poll_interval: 30s\n    require_human_approval: false\n"
	var p Project
	if err := yaml.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	g := p.Sync.GitHub
	if !p.GitHubSyncEnabled() || g.Repo != "o/r" || !g.Issues || !g.PullRequests || g.PollInterval != "30s" || g.EffectiveRequireHumanApproval() {
		t.Fatalf("parsed = %+v", g)
	}
	out, _ := yaml.Marshal(Project{Slug: "plain"})
	if string(out) != "slug: plain\ncreated_at: 0001-01-01T00:00:00Z\n" {
		t.Fatalf("project without sync must not emit sync keys: %q", out)
	}
	if (Project{Slug: "x"}).GitHubSyncEnabled() {
		t.Fatal("sync must be off by default")
	}
}

func TestCommentEffectiveVisibilityAndExternalBadge(t *testing.T) {
	if (Comment{}).EffectiveVisibility() != "internal" || (Comment{Visibility: "public"}).EffectiveVisibility() != "public" {
		t.Fatal("EffectiveVisibility")
	}
	cases := map[string]ExternalRef{
		"GITHUB #42":    {Adapter: "github", Key: "o/r#42", Kind: "issue"},
		"GITHUB PR #43": {Adapter: "github", Key: "o/r#43", Kind: "pr"},
	}
	for want, ref := range cases {
		r := ref
		if got := (Ticket{ExternalRef: &r}).ExternalBadge(); got != want {
			t.Errorf("badge = %q, want %q", got, want)
		}
	}
	if (Ticket{}).ExternalBadge() != "" || (Ticket{}).IsGitHub() {
		t.Fatal("local ticket must have no external badge")
	}
}

func TestNormalizeGitHubRepo(t *testing.T) {
	cases := map[string]string{
		"mschulkind-oss/flapboard":                "mschulkind-oss/flapboard",
		"https://github.com/MSchulkind-OSS/Tillr": "mschulkind-oss/tillr",
		"https://github.com/o/r.git":              "o/r",
		"git@github.com:o/r.git":                  "o/r",
		"ssh://git@github.com/o/r.git":            "o/r",
		"github.com/o/r/":                         "o/r",
		"not-a-repo":                              "",
		"https://gitlab.com/o/r":                  "",
	}
	for in, want := range cases {
		if got := NormalizeGitHubRepo(in); got != want {
			t.Errorf("NormalizeGitHubRepo(%q) = %q, want %q", in, got, want)
		}
	}
}

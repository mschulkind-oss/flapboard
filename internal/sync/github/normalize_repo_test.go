package github

import "testing"

func TestNormalizeGitHubRepo(t *testing.T) {
	cases := map[string]string{
		"badlogic/pi-mono":                         "badlogic/pi-mono",
		"  badlogic/pi-mono  ":                     "badlogic/pi-mono",
		"github.com/badlogic/pi-mono":              "badlogic/pi-mono",
		"https://github.com/badlogic/pi-mono":      "badlogic/pi-mono",
		"http://github.com/badlogic/pi-mono/":      "badlogic/pi-mono",
		"https://github.com/badlogic/pi-mono.git":  "badlogic/pi-mono",
		"https://github.com/badlogic/pi-mono.git/": "badlogic/pi-mono",
		"github.com/badlogic/pi-mono.git":          "badlogic/pi-mono",
		"badlogic/pi-mono/":                        "badlogic/pi-mono",
		"":                                         "",
		"justrepo":                                 "",
		"a/b/c":                                    "",
		"https://github.com/owner":                 "",
		"https://gitlab.com/owner/repo":            "",
		"https://gitlab.com/owner":                 "",
		"http://owner/repo":                        "",
		"gitlab.com/owner/repo":                    "",
		"https://github.com":                       "",
	}
	for in, want := range cases {
		if got := NormalizeGitHubRepo(in); got != want {
			t.Errorf("NormalizeGitHubRepo(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPrefilledIssueURLNormalizesRepo(t *testing.T) {
	got := PrefilledIssueURL("https://github.com/badlogic/pi-mono.git", "Bug", "")
	want := "https://github.com/badlogic/pi-mono/issues/new?title=Bug"
	if got != want {
		t.Fatalf("PrefilledIssueURL = %q, want %q", got, want)
	}
	if got := PrefilledIssueURL("owner/repo", "", ""); got != "https://github.com/owner/repo/issues/new" {
		t.Fatalf("bare owner/repo = %q", got)
	}
	if got := PrefilledIssueURL("not a repo", "t", ""); got != "" {
		t.Fatalf("invalid repo should yield empty URL, got %q", got)
	}
}

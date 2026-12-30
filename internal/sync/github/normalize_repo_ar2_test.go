package github

import "testing"

func TestNormalizeGitHubRepoSuffixesAndTraversal(t *testing.T) {
	cases := map[string]string{
		"https://github.com/badlogic/pi-mono.GIT":  "badlogic/pi-mono",
		"https://github.com/badlogic/pi-mono.GIT/": "badlogic/pi-mono",
		"github.com/badlogic/pi-mono.Git/":         "badlogic/pi-mono",
		"badlogic/pi-mono.git/":                    "badlogic/pi-mono",
		"badlogic/../pi-mono":                      "",
		"https://github.com/badlogic/..":           "",
		"https://github.com/badlogic/pi-mono/../x": "",
	}
	for in, want := range cases {
		if got := NormalizeGitHubRepo(in); got != want {
			t.Errorf("NormalizeGitHubRepo(%q) = %q, want %q", in, got, want)
		}
	}
}

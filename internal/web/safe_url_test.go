package web

import (
	"strings"
	"testing"
)

func TestSafeWebURL_AllowsOnlyHTTPAndHTTPS(t *testing.T) {
	cases := map[string]bool{
		"https://example.com/x": true,
		"http://example.com":    true,
		"HTTPS://example.com":   true,
		"javascript:alert(1)":   false,
		"data:text/html,hi":     false,
		"//evil.example/x":      false,
		"ftp://example.com/x":   false,
		"https:///nohost":       false,
		"":                      false,
	}
	for in, want := range cases {
		if got := SafeWebURL(in) != ""; got != want {
			t.Errorf("SafeWebURL(%q) allowed=%v, want %v", in, got, want)
		}
	}
}

func TestRepoWebURL_RejectsUnsafeSchemes(t *testing.T) {
	if got := RepoWebURL("javascript:alert(1)"); got != "" {
		t.Errorf("RepoWebURL(javascript:) = %q, want empty", got)
	}
	if got := RepoWebURL("github.com/org/repo"); got != "https://github.com/org/repo" {
		t.Errorf("RepoWebURL(github.com/org/repo) = %q", got)
	}
}

func TestLinkContext_DocURL_RejectsUnsafeVantageURL(t *testing.T) {
	ctx := LinkContext{Project: "flap", VantageURL: "javascript:alert(1)", VantageIsPerProj: true}
	if u, _ := ctx.DocURL("docs/a.md"); u != "" {
		t.Errorf("DocURL with javascript vantage = %q, want empty", u)
	}
}

func TestFilterExternalImages_BlocksProtocolRelative(t *testing.T) {
	out := filterExternalImages(`<img src="//evil.example/p.png" alt="p">`, nil)
	if strings.Contains(out, "<img") || strings.Contains(out, "src=\"//evil") {
		t.Errorf("protocol-relative image passed through: %s", out)
	}
	if !strings.Contains(out, "evil.example") {
		t.Errorf("expected hidden-host chip for evil.example: %s", out)
	}
}

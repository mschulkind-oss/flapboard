package model

import (
	"slices"
	"testing"
	"time"
)

func TestRoadmapTicketRefsAcceptDigitLeadingSegments(t *testing.T) {
	text := "see 3D-PRINTING-14, 2FA-SERVICE-2 and TILLR-14"
	got := roadmapTicketRe.FindAllString(text, -1)
	want := []string{"3D-PRINTING-14", "2FA-SERVICE-2", "TILLR-14"}
	if !slices.Equal(got, want) {
		t.Fatalf("roadmapTicketRe matches = %v, want %v", got, want)
	}
}

func TestEffectiveVisibilityForPathNormalizesPaths(t *testing.T) {
	cfg := &ProjectDocsConfig{
		DefaultVisibility: VisibilityPrivate,
		Rules: []DocVisibilityRule{
			{Pattern: "docs/public.md", Visibility: VisibilityPublic},
			{Pattern: "./docs/dotted.md", Visibility: VisibilityPublic},
			{Pattern: "/docs/rooted.md", Visibility: VisibilityPublic},
			{Pattern: `\docs\win.md`, Visibility: VisibilityPublic},
		},
	}
	cases := []struct {
		path string
		want string
	}{
		{"docs/public.md", VisibilityPublic},
		{"docs//public.md", VisibilityPublic},
		{"docs/./public.md", VisibilityPublic},
		{" docs/public.md ", VisibilityPublic},
		{"/docs/public.md", VisibilityPrivate},
		{"./docs/public.md", VisibilityPrivate},
		{`\docs\public.md`, VisibilityPrivate},
		{"docs/dotted.md", VisibilityPrivate},
		{"docs/rooted.md", VisibilityPrivate},
		{"docs/win.md", VisibilityPrivate},
		{"", VisibilityPrivate},
	}
	for _, tc := range cases {
		got, _ := cfg.EffectiveVisibilityForPath(tc.path)
		if got != tc.want {
			t.Errorf("EffectiveVisibilityForPath(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestBuildCommentTreeGuardsParentCycles(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	comments := []Comment{
		{ID: "c1", ParentID: "c2", CreatedAt: base},
		{ID: "c2", ParentID: "c1", CreatedAt: base.Add(time.Minute)},
		{ID: "c3", ParentID: "c3", CreatedAt: base.Add(2 * time.Minute)},
		{ID: "c4", CreatedAt: base.Add(3 * time.Minute)},
	}
	roots := BuildCommentTree(comments)
	seen := map[string]int{}
	var walk func(n *CommentNode, depth int)
	walk = func(n *CommentNode, depth int) {
		seen[NormalizeCommentID(n.Comment.ID)]++
		if depth > len(comments) {
			t.Fatalf("comment tree recursed past %d levels", len(comments))
		}
		for _, c := range n.Children {
			walk(c, depth+1)
		}
	}
	for _, r := range roots {
		walk(r, 0)
	}
	for _, id := range []string{"c1", "c2", "c3", "c4"} {
		if seen[id] != 1 {
			t.Errorf("comment %s appears %d times in tree, want 1", id, seen[id])
		}
	}
}

func TestBuildCommentTreeNormalizesParentCase(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	comments := []Comment{
		{ID: "C1", CreatedAt: base},
		{ID: "c2", ParentID: "C1", CreatedAt: base.Add(time.Minute)},
	}
	roots := BuildCommentTree(comments)
	if len(roots) != 1 || len(roots[0].Children) != 1 {
		t.Fatalf("case-mismatched parent must nest: roots=%d", len(roots))
	}
	if roots[0].Children[0].Comment.ID != "c2" {
		t.Fatalf("child = %q, want c2", roots[0].Children[0].Comment.ID)
	}
}

func TestNormalizeGitHubRepoSuffixesAndTraversal(t *testing.T) {
	cases := map[string]string{
		"https://github.com/Owner/Repo.GIT":  "owner/repo",
		"https://github.com/owner/repo.git/": "owner/repo",
		"github.com/owner/repo.Git/":         "owner/repo",
		"owner/repo.GIT":                     "owner/repo",
		"owner/repo/":                        "owner/repo",
		"owner/../repo":                      "",
		"owner/repo/../../x":                 "",
		"https://github.com/owner/..":        "",
	}
	for in, want := range cases {
		if got := NormalizeGitHubRepo(in); got != want {
			t.Errorf("NormalizeGitHubRepo(%q) = %q, want %q", in, got, want)
		}
	}
}

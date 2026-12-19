package web

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestRenderMarkdown_ExternalImages(t *testing.T) {
	t.Run("off by default renders subtle chips and disclosure", func(t *testing.T) {
		r := NewRenderer(false, "")
		md := "[![Dependabot compatibility score](https://dependabot-badges.githubapp.com/badges/compatibility_score?x=1)](https://docs.github.com/)\n\n![screenshot](https://user-images.githubusercontent.com/1/2.png)"
		got := string(r.RenderMarkdown(md, LinkContext{}))

		if strings.Contains(got, "<img") {
			t.Fatalf("expected no <img> tags when web_images is off, got:\n%s", got)
		}
		if !strings.Contains(got, `<span class="ext-img-chip"`) {
			t.Fatalf("expected linked badge to render as <span class=ext-img-chip> (no nested <a>), got:\n%s", got)
		}
		if !strings.Contains(got, `<a class="ext-img-chip" href="https://user-images.githubusercontent.com/1/2.png"`) {
			t.Fatalf("expected standalone image to render as <a class=ext-img-chip>, got:\n%s", got)
		}
		if !strings.Contains(got, `<details class="ext-img-disclosure"><summary>2 external images hidden (dependabot-badges.githubapp.com, user-images.githubusercontent.com)</summary>`) {
			t.Fatalf("expected collapsed disclosure listing hidden hosts, got:\n%s", got)
		}
		if !strings.Contains(got, `*.githubusercontent.com`) || !strings.Contains(got, `dependabot-badges.githubapp.com`) {
			t.Fatalf("expected recommended GitHub image hosts in disclosure, got:\n%s", got)
		}
	})

	t.Run("opt-in allowlist renders allowed hosts inline and still hides others", func(t *testing.T) {
		r := NewRenderer(false, "", WithAllowedImageHosts(config.RecommendedGitHubImageHosts))
		md := "[![Dependabot compatibility score](https://dependabot-badges.githubapp.com/badges/compatibility_score?x=1)](https://docs.github.com/)\n\n![screenshot](https://user-images.githubusercontent.com/1/2.png)\n\n![tracker](https://tracker.example.com/px.gif)"
		got := string(r.RenderMarkdown(md, LinkContext{}))

		if !strings.Contains(got, `src="https://dependabot-badges.githubapp.com/badges/compatibility_score?x=1"`) {
			t.Fatalf("expected dependabot badge <img> to remain, got:\n%s", got)
		}
		if !strings.Contains(got, `src="https://user-images.githubusercontent.com/1/2.png"`) {
			t.Fatalf("expected user-images.githubusercontent.com <img> to remain, got:\n%s", got)
		}
		if strings.Contains(got, `src="https://tracker.example.com/px.gif"`) {
			t.Fatalf("expected unallowed tracker <img> to be replaced, got:\n%s", got)
		}
		if !strings.Contains(got, `1 external image hidden (tracker.example.com)`) {
			t.Fatalf("expected disclosure only for tracker.example.com, got:\n%s", got)
		}
	})

	t.Run("relative and data images always render inline", func(t *testing.T) {
		r := NewRenderer(false, "")
		md := "![local](/static/logo.png) ![inline](data:image/png;base64,AAAA)"
		got := string(r.RenderMarkdown(md, LinkContext{}))
		if !strings.Contains(got, `src="/static/logo.png"`) || !strings.Contains(got, `src="data:image/png;base64,AAAA"`) {
			t.Fatalf("expected relative and data URIs to stay <img>, got:\n%s", got)
		}
		if strings.Contains(got, "ext-img-disclosure") {
			t.Fatalf("unexpected disclosure for local/data images:\n%s", got)
		}
	})
}

func TestSidebarActiveVsAllLinesPartition(t *testing.T) {
	flat := make([]ProjectNavItem, 10)
	for i := range flat {
		flat[i] = ProjectNavItem{Slug: fmt.Sprintf("line-%02d", i), DisplayName: fmt.Sprintf("Line %02d", i)}
	}
	top, other := PartitionSidebarProjects(flat, "line-09")
	if len(top) != 10 || len(other) != 0 {
		t.Fatalf("<=10 lines must stay flat: top=%d other=%d", len(top), len(other))
	}

	projects := make([]ProjectNavItem, 12)
	for i := range projects {
		projects[i] = ProjectNavItem{Slug: fmt.Sprintf("line-%02d", i), DisplayName: fmt.Sprintf("Line %02d", i), OpenCount: 12 - i}
	}
	projects[11].OpenCount = 0
	projects[11].OutgoingOpenCount = 0
	top, other = PartitionSidebarProjects(projects, projects[11].Slug)
	if len(top) != 8 || len(other) != 4 {
		t.Fatalf(">10 lines must partition: top=%d other=%d", len(top), len(other))
	}
	if top[0].Slug != "line-11" {
		t.Fatalf("selected quiet line must be promoted first, got %q", top[0].Slug)
	}
	if top[1].Slug != "line-00" || top[7].Slug != "line-06" {
		t.Fatalf("top lines must rank by open incoming + outgoing, got %v", top)
	}
	summaries := make([]model.ProjectSummary, len(projects))
	for i, p := range projects {
		summaries[i] = model.ProjectSummary{Project: model.Project{Slug: p.Slug, DisplayName: p.DisplayName}, OpenCount: p.OpenCount}
	}
	sidebar, _ := NewRenderer(false, "").BuildSidebar(summaries, nil, "line-11")
	if len(sidebar.TopProjects) != 8 || len(sidebar.OtherProjects) != 4 || sidebar.TopProjects[0].Slug != "line-11" {
		t.Fatalf("BuildSidebar must wire the active/all partition: %#v", sidebar)
	}
}

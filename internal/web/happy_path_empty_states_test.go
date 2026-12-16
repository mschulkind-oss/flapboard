package web

import (
	"bytes"
	"strings"
	"testing"
)

func renderToString(t *testing.T, render func(*bytes.Buffer) error) string {
	t.Helper()
	var buf bytes.Buffer
	if err := render(&buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	return buf.String()
}

func TestBoardFirstRunCardOnBrandNewHub(t *testing.T) {
	r := NewRenderer(false, "")
	html := renderToString(t, func(b *bytes.Buffer) error { return r.RenderBoard(b, BoardData{}) })
	if !strings.Contains(html, `id="first-run"`) || !strings.Contains(html, "Welcome to Flapboard") {
		t.Fatalf("brand-new hub should render the first-run card")
	}
	if !strings.Contains(html, `data-copy="flapboard adopt my-project"`) {
		t.Fatalf("first-run card should carry a copyable adopt command")
	}
	if strings.Contains(html, "clear-filters") {
		t.Fatalf("no active filter must not offer Clear filters")
	}
}

func TestBoardFilteredEmptyOffersClearFilters(t *testing.T) {
	r := NewRenderer(false, "")
	html := renderToString(t, func(b *bytes.Buffer) error {
		return r.RenderBoard(b, BoardData{
			Query:        "nomatch",
			Sidebar:      SidebarData{AdoptedProjects: []ProjectNavItem{{Slug: "widgets", DisplayName: "widgets"}}},
			SelectedProj: "widgets",
		})
	})
	if strings.Contains(html, `id="first-run"`) {
		t.Fatalf("filtered-empty view must not show the first-run card")
	}
	if !strings.Contains(html, `class="btn btn-muted clear-filters" href="/"`) || !strings.Contains(html, "No incoming tickets match the current filter.") {
		t.Fatalf("filtered-empty view should offer one-click Clear filters")
	}
}

func TestBoardEmptyWithProjectsNoFilterIsCalm(t *testing.T) {
	r := NewRenderer(false, "")
	html := renderToString(t, func(b *bytes.Buffer) error {
		return r.RenderBoard(b, BoardData{Sidebar: SidebarData{AdoptedProjects: []ProjectNavItem{{Slug: "widgets"}}}})
	})
	if strings.Contains(html, `id="first-run"`) || strings.Contains(html, "clear-filters") {
		t.Fatalf("adopted hub with no filter should show neither first-run card nor Clear filters")
	}
}

func TestSidingsSurveysOutboxCopyableEmptyStates(t *testing.T) {
	r := NewRenderer(false, "")
	sidings := renderToString(t, func(b *bytes.Buffer) error {
		return r.RenderExternal(b, ExternalData{SelectedSource: "tool-x"})
	})
	if !strings.Contains(sidings, `data-copy="flapboard file --siding tool-x --kind bug`) {
		t.Fatalf("sidings empty state should pre-fill the selected siding slug")
	}
	surveys := renderToString(t, func(b *bytes.Buffer) error { return r.RenderSurveys(b, SurveysData{}) })
	if !strings.Contains(surveys, `data-copy="flapboard survey --to-all`) || !strings.Contains(surveys, "copy-cmd") {
		t.Fatalf("surveys empty state should carry a copyable survey command")
	}
	outbox := renderToString(t, func(b *bytes.Buffer) error { return r.RenderOutbox(b, OutboxData{}) })
	if !strings.Contains(outbox, "Outbox is clear.") || !strings.Contains(outbox, "Gates open only when external work needs a human decision.") {
		t.Fatalf("outbox should say the queue is clear and explain when gates open, without claiming none are active")
	}
	if strings.Contains(outbox, "No approval gates active yet.") {
		t.Fatalf("outbox must not assert that no approval gates are active")
	}
	filtered := renderToString(t, func(b *bytes.Buffer) error {
		return r.RenderExternal(b, ExternalData{SelectedStatus: "resolved"})
	})
	if !strings.Contains(filtered, `class="btn btn-muted clear-filters" href="/sidings"`) || !strings.Contains(filtered, "No siding tickets match this filter.") {
		t.Fatalf("sidings with a non-default status filter and no tickets should offer Clear filters")
	}
	plain := renderToString(t, func(b *bytes.Buffer) error {
		return r.RenderExternal(b, ExternalData{SelectedStatus: "open"})
	})
	if strings.Contains(plain, "clear-filters") {
		t.Fatalf("default open status must not offer Clear filters")
	}
}

func TestReadOnlyAndAuthDisabledStatesExplainHostCommands(t *testing.T) {
	ro := NewRenderer(false, "", WithReadOnly(true))
	outbox := renderToString(t, func(b *bytes.Buffer) error {
		return ro.RenderOutbox(b, OutboxData{})
	})
	if !strings.Contains(outbox, "--read-only") || !strings.Contains(outbox, `data-copy="flapboard serve"`) {
		t.Fatalf("read-only outbox should explain --read-only and offer the exact host command")
	}
	if !strings.Contains(outbox, `data-copy="flapboard auth browser"`) {
		t.Fatalf("human-auth locked outbox should offer flapboard auth browser")
	}
}

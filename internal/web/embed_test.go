package web

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestRenderer_CachesTemplatesWhenNotDevMode(t *testing.T) {
	r := NewRenderer(false, "")

	board1, err := r.loadTemplate("board.html")
	if err != nil {
		t.Fatalf("loadTemplate(board.html) first call: %v", err)
	}
	board2, err := r.loadTemplate("board.html")
	if err != nil {
		t.Fatalf("loadTemplate(board.html) second call: %v", err)
	}
	if board1 != board2 {
		t.Fatalf("expected cached *template.Template pointer for board.html, got %p and %p", board1, board2)
	}

	ticket1, err := r.loadTemplate("ticket.html")
	if err != nil {
		t.Fatalf("loadTemplate(ticket.html) first call: %v", err)
	}
	ticket2, err := r.loadTemplate("ticket.html")
	if err != nil {
		t.Fatalf("loadTemplate(ticket.html) second call: %v", err)
	}
	if ticket1 != ticket2 {
		t.Fatalf("expected cached *template.Template pointer for ticket.html, got %p and %p", ticket1, ticket2)
	}

	if _, err := r.loadTemplate("nonexistent.html"); err == nil {
		t.Fatal("expected error for nonexistent template")
	}
}

func TestRenderer_ReloadsTemplatesFromDiskInDevMode(t *testing.T) {
	devDir := t.TempDir()
	tmplDir := filepath.Join(devDir, "templates")
	if err := os.MkdirAll(tmplDir, 0o755); err != nil {
		t.Fatal(err)
	}

	boardPath := filepath.Join(tmplDir, "board.html")
	if err := os.WriteFile(boardPath, []byte(`<div>version-1:{{.Query}}</div>`), 0o644); err != nil {
		t.Fatal(err)
	}

	r := NewRenderer(true, devDir)

	tmpl1, err := r.loadTemplate("board.html")
	if err != nil {
		t.Fatalf("loadTemplate(board.html) v1: %v", err)
	}
	var buf1 bytes.Buffer
	if err := r.RenderBoard(&buf1, BoardData{Query: "q1"}); err != nil {
		t.Fatalf("RenderBoard v1: %v", err)
	}
	if !strings.Contains(buf1.String(), "version-1:q1") {
		t.Fatalf("expected version-1:q1, got %q", buf1.String())
	}

	if err := os.WriteFile(boardPath, []byte(`<div>version-2:{{.Query}}</div>`), 0o644); err != nil {
		t.Fatal(err)
	}

	tmpl2, err := r.loadTemplate("board.html")
	if err != nil {
		t.Fatalf("loadTemplate(board.html) v2: %v", err)
	}
	if tmpl1 == tmpl2 {
		t.Fatalf("expected fresh *template.Template pointer in devMode, got same %p", tmpl1)
	}

	var buf2 bytes.Buffer
	if err := r.RenderBoard(&buf2, BoardData{Query: "q2"}); err != nil {
		t.Fatalf("RenderBoard v2: %v", err)
	}
	if !strings.Contains(buf2.String(), "version-2:q2") {
		t.Fatalf("expected version-2:q2, got %q", buf2.String())
	}
}

func TestRenderer_ConcurrentRenderNonDevMode(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	ticket := model.Ticket{
		ID:        "PROJ-1",
		Project:   "proj",
		Title:     "Test ticket",
		Body:      "Hello **world**",
		Kind:      "bug",
		Status:    "open",
		Priority:  "medium",
		Reporter:  "tester",
		CreatedAt: now,
		UpdatedAt: now,
	}
	summaries := []model.ProjectSummary{{Project: model.Project{Slug: "proj"}, OpenCount: 1, TotalCount: 1}}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var b1 bytes.Buffer
			if err := r.RenderBoard(&b1, BoardData{
				Tickets: []BoardRow{{Ticket: ticket, DisplayID: ticket.DisplayID()}},
			}); err != nil {
				t.Errorf("RenderBoard: %v", err)
			}
			var b2 bytes.Buffer
			if err := r.RenderTicket(&b2, ticket, nil, summaries, nil); err != nil {
				t.Errorf("RenderTicket: %v", err)
			}
		}()
	}
	wg.Wait()
}

func TestRenderer_IncludesLogoWiggleInteraction(t *testing.T) {
	r := NewRenderer(false, "")

	var boardBuf bytes.Buffer
	if err := r.RenderBoard(&boardBuf, BoardData{}); err != nil {
		t.Fatalf("RenderBoard: %v", err)
	}
	var ticketBuf bytes.Buffer
	if err := r.RenderTicket(&ticketBuf, model.Ticket{ID: "PROJ-1", Project: "proj", Title: "t"}, nil, nil, nil); err != nil {
		t.Fatalf("RenderTicket: %v", err)
	}

	for name, html := range map[string]string{
		"board.html":  boardBuf.String(),
		"ticket.html": ticketBuf.String(),
	} {
		for _, want := range []string{`class="logo"`, `querySelectorAll(".flap")`, `pointerenter`, `pointermove`, `flap-wave`, `flap-scrub-up`, `flap-scrub-down`, `REARM_DISTANCE`, `prefers-reduced-motion`} {
			if !strings.Contains(html, want) {
				t.Errorf("%s missing %q", name, want)
			}
		}
	}

	css, err := r.ReadCSS()
	if err != nil {
		t.Fatalf("ReadCSS: %v", err)
	}
	for _, want := range []string{`.flap {`, `@keyframes flap-nudge`, `@keyframes flap-scrub-up`, `@keyframes flap-scrub-down`, `prefers-reduced-motion`} {
		if !strings.Contains(string(css), want) {
			t.Errorf("style.css missing %q", want)
		}
	}
}

func TestRenderer_FaviconAndTitles(t *testing.T) {
	r := NewRenderer(false, "")

	svg, err := r.ReadFavicon()
	if err != nil {
		t.Fatalf("ReadFavicon: %v", err)
	}
	if !strings.Contains(string(svg), "<svg") {
		t.Fatalf("expected SVG markup, got %q", string(svg))
	}

	var boardAll bytes.Buffer
	if err := r.RenderBoard(&boardAll, BoardData{}); err != nil {
		t.Fatalf("RenderBoard all: %v", err)
	}
	if !strings.Contains(boardAll.String(), `<title>Flapboard — Concourse</title>`) {
		t.Errorf("unexpected default board title in %q", boardAll.String()[:400])
	}
	if !strings.Contains(boardAll.String(), `<link rel="icon" type="image/svg+xml" href="/favicon.svg">`) {
		t.Error("board.html missing favicon link")
	}

	var boardProj bytes.Buffer
	if err := r.RenderBoard(&boardProj, BoardData{
		SelectedDetail: &ProjectNavItem{Slug: "tillr", DisplayName: "Tillr"},
		Query:          "sse",
	}); err != nil {
		t.Fatalf("RenderBoard proj: %v", err)
	}
	if !strings.Contains(boardProj.String(), `<title>“sse” · Tillr · Flapboard</title>`) {
		t.Errorf("unexpected filtered board title in %q", boardProj.String()[:400])
	}

	devR := NewRenderer(true, "")
	var ticketBuf bytes.Buffer
	if err := devR.RenderTicket(&ticketBuf, model.Ticket{ID: "PROJ-7", Project: "proj", Title: "Fix tab title"}, nil, nil, nil); err != nil {
		t.Fatalf("RenderTicket: %v", err)
	}
	if !strings.Contains(ticketBuf.String(), `<title>[DEV] PROJ-7: Fix tab title · Flapboard</title>`) {
		t.Errorf("unexpected ticket title in %q", ticketBuf.String()[:400])
	}
	if !strings.Contains(ticketBuf.String(), `<link rel="icon" type="image/svg+xml" href="/favicon.svg">`) {
		t.Error("ticket.html missing favicon link")
	}
}

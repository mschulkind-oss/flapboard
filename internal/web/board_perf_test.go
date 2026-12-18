package web

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func boardRenderFixture() BoardData {
	rows := make([]BoardRow, 200)
	for i := range rows {
		tk := model.Ticket{ID: fmt.Sprintf("PERF-%d", i+1), Project: "perf", Kind: "bug", Status: "open", Priority: "high", Severity: "major", Title: "Board <title> & filter", Reporter: "project:perf/agent", Labels: []string{"label", "other"}, Topics: []string{"topic"}, UpdatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
		rows[i] = BoardRow{Ticket: tk, DisplayID: tk.ID, CommentCount: 3}
	}
	return BoardData{Tickets: rows, TickerTickets: rows, RecentlyCleared: rows[:2], FiledByTickets: rows[:2], SelectedProj: "perf", SelectedStatus: "active", SelectedKind: "bug", SelectedPriority: "high", SelectedSeverity: "major", SelectedLabel: "label", SelectedTopic: "topic", Query: "test & query"}
}

func TestRenderBoardOutput(t *testing.T) {
	r := NewRenderer(false, "")
	tmpl, err := r.loadTemplate("board.html")
	if err != nil {
		t.Fatal(err)
	}
	tmpl.Funcs(map[string]any{"relTime": func(time.Time) string { return "fixed relative time" }})
	var out bytes.Buffer
	if err := r.RenderBoard(&out, boardRenderFixture()); err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("%x", sha256.Sum256(out.Bytes()))
	// Captured after merging PR lifecycle badges and Happy Path onboarding onto local template bindings,
	// and again after adding the Roadmap & Docs sidebar link, and after the Concourse health table,
	// context panel, and toolbar outbox pill replaced the telemetry cards and outbox banner,
	// and again after the Concourse dispatch tables replaced the four-header board rows,
	// compacted the sidebar, and folded state/replies into the title-oriented layout,
	// and again after moving the compact GitHub PR/issue badge out of the board ID column into dispatch-flags.
	const want = "fdf684492b01384a0ad81ce38be82d4c80fd35b7cb8564441fa0d8237bf84363"
	if got != want {
		t.Fatalf("board output hash = %s, want %s", got, want)
	}
}

func TestBoardTemplateBindsRepeatedFields(t *testing.T) {
	src, err := embeddedFS.ReadFile("templates/board.html")
	if err != nil {
		t.Fatal(err)
	}
	// text/template resolves each field chain reflectively on every evaluation.
	// Keep the shared filter state and each row's ticket in local bindings rather
	// than repeatedly walking the large BoardData and BoardRow structs.
	for _, chain := range []string{".Ticket.", "$.FilterURLs", "$.Selected"} {
		if strings.Contains(string(src), chain) {
			t.Errorf("board.html repeats reflective field chain %q; use its local binding", chain)
		}
	}
}

func BenchmarkRenderBoard200Tickets(b *testing.B) {
	r := NewRenderer(false, "")
	data := boardRenderFixture()
	if err := r.RenderBoard(io.Discard, data); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := r.RenderBoard(io.Discard, data); err != nil {
			b.Fatal(err)
		}
	}
}

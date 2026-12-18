package web

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestViewSinkRendersWithoutTemplates proves that every /v1/ui/* view model reaches the sink
// without any template being loaded. Each template file is replaced on disk by a malformed
// fixture, and dev mode reads on-disk files before the embedded copies, so any template load
// would fail with a parse error instead of falling back to the embedded templates.
func TestViewSinkRendersWithoutTemplates(t *testing.T) {
	dir := t.TempDir()
	tdir := filepath.Join(dir, "templates")
	if err := os.MkdirAll(tdir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"board.html", "external.html", "surveys.html", "roadmap.html", "outbox.html", "feedback.html", "ticket.html"} {
		if err := os.WriteFile(filepath.Join(tdir, name), []byte("{{"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var got []any
	r := NewRenderer(true, dir).WithViewSink(func(v any) { got = append(got, v) })
	var buf bytes.Buffer

	steps := []struct {
		name string
		run  func() error
		want string
	}{
		{"board", func() error { return r.RenderBoard(&buf, BoardData{}) }, "web.BoardData"},
		{"external", func() error { return r.RenderExternal(&buf, ExternalData{}) }, "web.ExternalData"},
		{"surveys", func() error { return r.RenderSurveys(&buf, SurveysData{}) }, "web.SurveysData"},
		{"roadmap", func() error { return r.RenderRoadmap(&buf, RoadmapData{}) }, "web.RoadmapData"},
		{"outbox", func() error { return r.RenderOutbox(&buf, OutboxData{}) }, "web.OutboxData"},
		{"feedback", func() error { return r.RenderFeedback(&buf, FeedbackData{}) }, "web.FeedbackData"},
		{"ticket", func() error {
			return r.RenderTicketDetail(&buf, model.Ticket{ID: "TILLR-1", Project: "tillr", Title: "t"}, nil, nil, nil, TicketRenderOptions{})
		}, "web.TicketPageData"},
	}
	for _, s := range steps {
		before := len(got)
		if err := s.run(); err != nil {
			t.Fatalf("Render%s with sink: %v", s.name, err)
		}
		if len(got) != before+1 {
			t.Fatalf("Render%s: sink calls = %d, want 1", s.name, len(got)-before)
		}
		if buf.Len() != 0 {
			t.Fatalf("Render%s wrote %d bytes with a sink set", s.name, buf.Len())
		}
		if typ := fmt.Sprintf("%T", got[len(got)-1]); typ != s.want {
			t.Fatalf("Render%s sink value = %s, want %s", s.name, typ, s.want)
		}
	}
}

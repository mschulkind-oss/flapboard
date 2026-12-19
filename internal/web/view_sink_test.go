package web

import (
	"bytes"
	"errors"
	"fmt"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestViewSinkRendersEveryView proves that every /v1/ui/* view model reaches the sink and that
// no Render method writes HTML while a sink is set.
func TestViewSinkRendersEveryView(t *testing.T) {
	var got []any
	r := NewRenderer(false, "").WithViewSink(func(v any) { got = append(got, v) })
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

// TestRenderWithoutSinkIsRetired proves that HTML rendering no longer runs without a sink.
func TestRenderWithoutSinkIsRetired(t *testing.T) {
	r := NewRenderer(false, "")
	var buf bytes.Buffer
	if err := r.RenderBoard(&buf, BoardData{}); !errors.Is(err, ErrHTMLRenderingRetired) {
		t.Fatalf("RenderBoard without sink: err = %v, want ErrHTMLRenderingRetired", err)
	}
	if err := r.RenderTicketDetail(&buf, model.Ticket{ID: "TILLR-1", Project: "tillr", Title: "t"}, nil, nil, nil, TicketRenderOptions{}); !errors.Is(err, ErrHTMLRenderingRetired) {
		t.Fatalf("RenderTicketDetail without sink: err = %v, want ErrHTMLRenderingRetired", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("retired render wrote %d bytes", buf.Len())
	}
}

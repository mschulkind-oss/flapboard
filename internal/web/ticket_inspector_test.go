package web

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestRenderer_TicketInspectorProposedVsAccepted(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

	// Case 1: Proposed differs from Accepted for both Priority and Severity.
	revised := model.Ticket{
		ID:               "TILLR-10",
		Slug:             "revised-prio-sev",
		Project:          "tillr",
		Kind:             "bug",
		Title:            "Revised assessment",
		Status:           "triaged",
		Priority:         "normal",
		ProposedPriority: "urgent",
		Severity:         "minor",
		ProposedSeverity: "blocker",
		Reporter:         "filer",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	var buf bytes.Buffer
	if err := r.RenderTicket(&buf, revised, nil, nil, nil); err != nil {
		t.Fatalf("RenderTicket revised: %v", err)
	}
	html := buf.String()

	// Main header should stay clean (no status/kind/priority/severity chips in detail-id-row).
	idRowStart := strings.Index(html, `<div class="detail-id-row">`)
	idRowEnd := strings.Index(html, `<h1>`)
	if idRowStart < 0 || idRowEnd <= idRowStart {
		t.Fatalf("missing detail-id-row or h1")
	}
	idRow := html[idRowStart:idRowEnd]
	for _, forbidden := range []string{"priority:", "severity:", "kind-chip", "status-triaged"} {
		if strings.Contains(idRow, forbidden) {
			t.Errorf("detail-id-row should stay clean, found %q", forbidden)
		}
	}

	// Inspector should contain Status, Kind, Priority (Proposed -> Accepted), Severity (Proposed -> Accepted).
	inspectorStart := strings.Index(html, `<aside class="detail-inspector"`)
	if inspectorStart < 0 {
		t.Fatal("missing .detail-inspector")
	}
	inspector := html[inspectorStart:]
	for _, want := range []string{
		"<dt>Status</dt>", "TRIAGED",
		"<dt>Kind</dt>", `<span class="kind-chip">bug</span>`,
		"<dt>Priority</dt>", "Proposed:", "prio-urgent", "urgent", "Accepted:", "prio-normal", "normal",
		"<dt>Severity</dt>", "sev-blocker", "blocker", "sev-minor", "minor",
	} {
		if !strings.Contains(inspector, want) {
			t.Errorf("inspector missing %q", want)
		}
	}

	// Case 2: Open ticket where proposed == current -> shows "(proposed by filer)".
	openTk := model.Ticket{
		ID:               "TILLR-11",
		Project:          "tillr",
		Kind:             "task",
		Title:            "Untriaged",
		Status:           "open",
		Priority:         "high",
		ProposedPriority: "high",
		Severity:         "major",
		ProposedSeverity: "major",
		Reporter:         "filer",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	var openBuf bytes.Buffer
	if err := r.RenderTicket(&openBuf, openTk, nil, nil, nil); err != nil {
		t.Fatalf("RenderTicket open: %v", err)
	}
	if !strings.Contains(openBuf.String(), "(proposed by filer)") {
		t.Errorf("expected (proposed by filer) cue on open ticket")
	}

	// Case 3: Triaged ticket where proposed == current -> shows "(accepted)".
	acceptedTk := openTk
	acceptedTk.Status = "triaged"
	var acceptedBuf bytes.Buffer
	if err := r.RenderTicket(&acceptedBuf, acceptedTk, nil, nil, nil); err != nil {
		t.Fatalf("RenderTicket accepted: %v", err)
	}
	if !strings.Contains(acceptedBuf.String(), "(accepted)") {
		t.Errorf("expected (accepted) cue on triaged ticket")
	}
}

func TestRenderer_TicketInspectorShortActorWithHoverTitle(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

	tk := model.Ticket{
		ID:        "FLAPBOARD-42",
		Slug:      "inspector-actor-hover",
		Project:   "flapboard",
		Kind:      "task",
		Title:     "Shortened actor names in inspector",
		Status:    "open",
		Priority:  "normal",
		Reporter:  "project:tillr/agent",
		Watchers:  []string{"project:vantage/agent", "alice"},
		CreatedAt: now,
		UpdatedAt: now,
	}

	var buf bytes.Buffer
	if err := r.RenderTicket(&buf, tk, nil, nil, nil); err != nil {
		t.Fatalf("RenderTicket: %v", err)
	}
	html := buf.String()

	inspectorStart := strings.Index(html, `<aside class="detail-inspector"`)
	if inspectorStart < 0 {
		t.Fatal("missing .detail-inspector")
	}
	inspector := html[inspectorStart:]

	// Reporter should render shortened actor name with full actor in title attribute.
	wantReporter := `<span class="inspector-actor" title="project:tillr/agent">tillr</span>`
	if !strings.Contains(inspector, wantReporter) {
		t.Errorf("inspector missing shortened reporter with title hover %q\ngot:\n%s", wantReporter, inspector)
	}

	// Watchers should also render shortened actor names with full actor in title attribute.
	for _, wantWatcher := range []string{
		`<span class="label" title="project:vantage/agent">vantage</span>`,
		`<span class="label" title="alice">alice</span>`,
	} {
		if !strings.Contains(inspector, wantWatcher) {
			t.Errorf("inspector missing shortened watcher %q", wantWatcher)
		}
	}
}

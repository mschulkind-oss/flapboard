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
	for _, forbidden := range []string{"priority:", "severity:"} {
		if strings.Contains(idRow, forbidden) {
			t.Errorf("detail-id-row should stay clean, found %q", forbidden)
		}
	}
	for _, want := range []string{"status-triaged", `<span class="kind-chip">bug</span>`} {
		if !strings.Contains(idRow, want) {
			t.Errorf("detail-id-row should carry compact status/kind chips, missing %q", want)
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

func TestTicketDetailDenseLayoutAndConsolidatedInspector(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	survey := model.Ticket{
		ID: "GOLD-3", Slug: "batch-cli-survey", Project: "goldfish", Kind: "discussion",
		Title: "Batch CLI survey", Status: "in_progress", Targets: []string{"tillr", "yolo", "vantage"},
		CreatedAt: now, UpdatedAt: now,
	}
	tk := model.Ticket{
		ID: "TILLR-9", Slug: "add-batch-flag", Project: "tillr", Kind: "feature", Title: "Add batch flag",
		Status: "open", Priority: "normal", Reporter: "project:tillr/agent", Targets: []string{"tillr", "yolo"},
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#9", Kind: "pr", URL: "https://github.com/o/r/pull/9", HeadSHA: strings.Repeat("c", 40), Direction: model.PRDirectionReviewRequested},
		Context:     map[string]string{"ci_status": "success", "survey": "GOLD-3"},
		SourceRef:   "o/r#9",
		CreatedAt:   now, UpdatedAt: now,
	}
	comments := []model.Comment{
		{ID: "c1", TicketID: "TILLR-9", Author: "github:alice", Body: "public words", CreatedAt: now,
			Visibility: "public", ExternalState: "published", ExternalID: "1"},
		{ID: "c2", TicketID: "TILLR-9", Author: "project:tillr/agent", Body: "private triage", CreatedAt: now},
	}
	var buf bytes.Buffer
	if err := r.RenderTicketDetail(&buf, tk, comments, nil, nil, TicketRenderOptions{
		FromSurvey: &survey,
		PRActions:  nil,
	}); err != nil {
		t.Fatalf("RenderTicketDetail: %v", err)
	}
	html := buf.String()

	// 1. Unified sidebar carries Roadmap & Docs and Sidings.
	for _, want := range []string{"Roadmap &amp; Docs", ">Sidings</span>"} {
		if !strings.Contains(html, want) {
			t.Errorf("sidebar missing %q", want)
		}
	}

	// 2. From Survey renders exactly once, inside the Relationships table.
	if n := strings.Count(html, "From Survey"); n != 1 {
		t.Errorf("From Survey rendered %d times, want 1", n)
	}
	relStart := strings.Index(html, `<table class="dense-table inspector-rel-table"`)
	if relStart < 0 {
		t.Fatal("missing Relationships dense-table")
	}
	relEnd := strings.Index(html[relStart:], "</table>")
	rel := html[relStart : relStart+relEnd]
	for _, want := range []string{"<th>REL</th>", "<th>ID</th>", "<th>STATUS</th>", "<th>TITLE</th>", "From Survey", "GOLD-3"} {
		if !strings.Contains(rel, want) {
			t.Errorf("Relationships table missing %q", want)
		}
	}
	if strings.Contains(html[:relStart], "From Survey") {
		t.Error("From Survey must not appear before the Relationships table")
	}
	if strings.Contains(html, "<dt>survey</dt>") {
		t.Error("resolved survey must not also render as a Context item")
	}

	// 3. Inspector is a 300px scroll-contained rail with three flat sections.
	insStart := strings.Index(html, `<aside class="detail-inspector"`)
	if insStart < 0 {
		t.Fatal("missing .detail-inspector")
	}
	ins := html[insStart:]
	for _, want := range []string{`class="inspector-section inspector-meta"`, `class="inspector-section inspector-rel"`, "<dt>Status</dt>", "<dt>Kind</dt>"} {
		if !strings.Contains(ins, want) {
			t.Errorf("inspector missing %q", want)
		}
	}
	for _, forbidden := range []string{"Ticket Info", "inspector-card", "<h3>Project</h3>", "<dt>Project</dt>"} {
		if strings.Contains(ins, forbidden) {
			t.Errorf("inspector must not contain %q", forbidden)
		}
	}

	// 4. Survey Scorecard uses dedicated headers and a bar, no middle-dot tally.
	if !strings.Contains(html, `survey-scorecard"`) {
		t.Fatal("missing survey scorecard")
	}
	for _, want := range []string{"<th>RESPONDED</th>", "<th>ACKED</th>", "<th>PENDING</th>", "<th>SKIPPED</th>", "<th>PROGRESS</th>", "bar-inline"} {
		if !strings.Contains(html, want) {
			t.Errorf("scorecard missing %q", want)
		}
	}
	if strings.Contains(html, "responded ·") || strings.Contains(html, "survey-progress-bar") {
		t.Error("scorecard must not render the middle-dot tally or full-width bar")
	}

	// 5. PR micro-headers sit above each value.
	for _, want := range []string{`<span class="pr-micro">DIRECTION</span>`, `<span class="pr-micro">HEAD SHA</span>`, `<span class="pr-micro">CI</span>`, `<span class="pr-micro">SOURCE REF</span>`} {
		if !strings.Contains(html, want) {
			t.Errorf("PR strip missing micro-header %q", want)
		}
	}

	// 6. Header is compact: ID, slug, status, kind on one line; linked banner removed.
	if strings.Contains(html, "linked-ticket-banner") || strings.Contains(html, "Linked to GitHub") {
		t.Error("verbose linked-ticket banner must be replaced by compact chip and note")
	}

	// 7. Comments flatten: separate pills, no middle-dot soup.
	if strings.Contains(html, "Public · ") || strings.Contains(html, " · published") {
		t.Error("comment head must not use middle-dot soup")
	}
	if !strings.Contains(html, `<span class="visibility-badge visibility-public"`) {
		t.Error("public comment missing its visibility pill")
	}
	if !strings.Contains(html, `<span class="ext-pill ext-pill-state"`) {
		t.Error("external comment state missing its own pill")
	}

	primaryStart := strings.Index(html, `<div class="detail-primary">`)
	if primaryStart < 0 || insStart < primaryStart {
		t.Error("primary ticket content must precede the inspector in document order")
	}
}

func TestTicketDetailDenseResponsiveCSS(t *testing.T) {
	raw, err := embeddedFS.ReadFile("static/style.css")
	if err != nil {
		t.Fatalf("read embedded style.css: %v", err)
	}
	css := string(raw)

	for _, want := range []string{
		".markdown-body p, .markdown-body li {\n  max-width: 72ch;",
		".comment-children {\n  margin-left: 14px;",
		".comment-children .comment-children .comment-children .comment-children .comment-children {",
		"    order: 0;",
		"    width: 100%;\n    max-height: none;\n    overflow-y: visible;",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("ticket dense CSS missing %q", want)
		}
	}
}

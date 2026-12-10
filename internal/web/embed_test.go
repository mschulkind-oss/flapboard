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

func TestRenderSurveysAndTicketScorecard(t *testing.T) {
	r := NewRenderer(false, "")

	// 1. BuildSurveyProgress edge cases.
	if p := BuildSurveyProgress(nil); p.TotalTargets != 0 {
		t.Fatalf("nil progress = %+v", p)
	}
	pSmall := BuildSurveyProgress(&model.SurveyStatus{
		Responded: []string{"a"},
		Acked:     []string{"b"},
		Pending:   make([]string, 198),
	})
	if pSmall.RespondedPct != 1 || pSmall.AckedPct != 1 || pSmall.PendingPct != 98 {
		t.Fatalf("small pct = %+v, want 1/1/98", pSmall)
	}

	// 2. RenderSurveys empty state.
	var emptyBuf bytes.Buffer
	if err := r.RenderSurveys(&emptyBuf, SurveysData{
		Sidebar:        SidebarData{SurveysActive: true},
		SelectedStatus: "active",
	}); err != nil {
		t.Fatalf("RenderSurveys empty: %v", err)
	}
	if !strings.Contains(emptyBuf.String(), "flapboard survey --to-all") {
		t.Fatalf("expected survey empty state hint")
	}

	// 3. RenderSurveys with >12 targets uses collapsible <details>.
	targets := make([]string, 15)
	for i := range targets {
		targets[i] = "proj-" + string(rune('a'+i))
	}
	ss := &model.SurveyStatus{
		Responded: targets[:3],
		Acked:     targets[3:5],
		Pending:   targets[5:],
	}
	var listBuf bytes.Buffer
	if err := r.RenderSurveys(&listBuf, SurveysData{
		Sidebar:        SidebarData{SurveysActive: true, ActiveSurveyCount: 1},
		SelectedStatus: "active",
		ActiveCount:    1,
		AllCount:       1,
		Surveys: []SurveyListItem{
			{
				Ticket: model.Ticket{
					ID:      "GOLD-3",
					Slug:    "batch-cli-survey",
					Project: "goldfish",
					Title:   "Batch CLI survey",
					Status:  "in_progress",
					Targets: targets,
				},
				DisplayID:        "GOLD-3-batch-cli-survey",
				SurveyStatus:     ss,
				Progress:         BuildSurveyProgress(ss),
				PreviewTargets:   targets[:8],
				CollapseTargets:  true,
				RemainingTargets: 7,
			},
		},
	}); err != nil {
		t.Fatalf("RenderSurveys list: %v", err)
	}
	html := listBuf.String()
	for _, want := range []string{
		`class="survey-pill">SURVEY</span>`,
		`survey-progress-bar`,
		`sp-responded`,
		`sp-acked`,
		`sp-pending`,
		`3/15`,
		`<details class="survey-targets-details">`,
		`Show all 15 targets (+7 more)`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("surveys.html missing %q", want)
		}
	}

	// 4. RenderTicketDetail with Responded #cN jump-link, segmented bar, Followups, and FromSurvey.
	var tkBuf bytes.Buffer
	surveyTk := model.Ticket{
		ID:      "GOLD-3",
		Slug:    "batch-cli-survey",
		Project: "goldfish",
		Kind:    "discussion",
		Title:   "Batch CLI survey",
		Status:  "in_progress",
		Targets: []string{"tillr", "yolo"},
	}
	comments := []model.Comment{
		{ID: "c1", TicketID: "GOLD-3", Author: "project:tillr/agent", Body: "Works well."},
	}
	followupTk := model.Ticket{
		ID:      "TILLR-9",
		Slug:    "add-batch-flag",
		Project: "tillr",
		Kind:    "feature",
		Title:   "Add batch flag",
		Status:  "open",
		Context: map[string]string{"survey": "GOLD-3"},
	}
	if err := r.RenderTicketDetail(&tkBuf, surveyTk, comments, nil, nil, TicketRenderOptions{
		ActiveSurveyCount: 1,
		Followups:         []model.Ticket{followupTk},
	}); err != nil {
		t.Fatalf("RenderTicketDetail survey: %v", err)
	}
	tkHTML := tkBuf.String()
	for _, want := range []string{
		`class="survey-pill">SURVEY</span>`,
		`class="survey-progress-bar"`,
		`href="#c1"`,
		`Jump to tillr`,
		`response (#c1)`,
		`Follow-up Tickets (1)`,
		`TILLR-9`,
	} {
		if !strings.Contains(tkHTML, want) {
			t.Errorf("ticket.html survey missing %q", want)
		}
	}

	var fBuf bytes.Buffer
	if err := r.RenderTicketDetail(&fBuf, followupTk, nil, nil, nil, TicketRenderOptions{
		FromSurvey: &surveyTk,
	}); err != nil {
		t.Fatalf("RenderTicketDetail followup: %v", err)
	}
	if !strings.Contains(fBuf.String(), `From Survey · GOLD-3`) {
		t.Errorf("ticket.html followup missing From Survey pill")
	}
}

func TestRenderer_ResetsVisitedLinkStyling(t *testing.T) {
	r := NewRenderer(false, "")
	css, err := r.ReadCSS()
	if err != nil {
		t.Fatalf("ReadCSS: %v", err)
	}
	want := `:where(a, a:visited) { color: inherit; text-decoration: none; }`
	if !strings.Contains(string(css), want) {
		t.Errorf("style.css missing %q", want)
	}
}

func TestOutboxTemplatesAndReadOnly(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	ghTicket := model.Ticket{
		ID:      "FLAP-10",
		Slug:    "gh-sync-issue",
		Project: "flapboard",
		Kind:    "bug",
		Title:   "Sync issue with GitHub",
		Status:  "open",
		ExternalRef: &model.ExternalRef{
			Adapter: "github",
			Key:     "acme/flapboard#42",
			Kind:    "issue",
			URL:     "https://github.com/acme/flapboard/issues/42",
		},
	}
	pendingComment := model.Comment{
		ID:            "c1",
		TicketID:      "FLAP-10",
		Author:        "project:flapboard/agent",
		Body:          "Draft **reply** for GitHub",
		Visibility:    model.VisibilityPublic,
		ExternalState: model.ExternalStatePendingApproval,
		CreatedAt:     now,
	}
	failedComment := model.Comment{
		ID:            "c2",
		TicketID:      "FLAP-10",
		Author:        "project:flapboard/agent",
		Body:          "Failed draft",
		Visibility:    model.VisibilityPublic,
		ExternalState: model.ExternalStateFailed,
		CreatedAt:     now.Add(time.Minute),
	}

	rw := NewRenderer(false, "")
	ro := NewRenderer(false, "", WithReadOnly(true))

	// 1. Board banner when OutboxCount > 0.
	var boardBuf bytes.Buffer
	if err := rw.RenderBoard(&boardBuf, BoardData{
		Sidebar: SidebarData{OutboxCount: 2},
	}); err != nil {
		t.Fatalf("RenderBoard: %v", err)
	}
	boardHTML := boardBuf.String()
	for _, want := range []string{
		`Pending External Outbox`,
		`href="/outbox"`,
		`2 pending`,
	} {
		if !strings.Contains(boardHTML, want) {
			t.Errorf("board.html missing %q", want)
		}
	}

	// 2. RenderOutbox writable vs read-only.
	outboxData := OutboxData{
		Sidebar: SidebarData{OutboxActive: true, OutboxCount: 2},
		Items: []OutboxItem{
			{
				Ticket:       ghTicket,
				DisplayID:    ghTicket.DisplayID(),
				Comment:      pendingComment,
				BodyHTML:     rw.RenderMarkdown(pendingComment.Body, LinkContext{}),
				ExternalKey:  "acme/flapboard#42",
				ExternalURL:  "https://github.com/acme/flapboard/issues/42",
				ExternalKind: "Issue",
				IsFailed:     false,
			},
			{
				Ticket:       ghTicket,
				DisplayID:    ghTicket.DisplayID(),
				Comment:      failedComment,
				BodyHTML:     rw.RenderMarkdown(failedComment.Body, LinkContext{}),
				ExternalKey:  "acme/flapboard#42",
				ExternalURL:  "https://github.com/acme/flapboard/issues/42",
				ExternalKind: "Issue",
				IsFailed:     true,
			},
		},
	}

	var obRW bytes.Buffer
	if err := rw.RenderOutbox(&obRW, outboxData); err != nil {
		t.Fatalf("RenderOutbox writable: %v", err)
	}
	obRWHTML := obRW.String()
	for _, want := range []string{
		`Pending External Outbox`,
		`acme/flapboard#42`,
		`PENDING APPROVAL`,
		`FAILED`,
		`/ui/outbox/FLAP-10-gh-sync-issue/c1/approve`,
		`/ui/outbox/FLAP-10-gh-sync-issue/c1/reject`,
		`Approve &amp; Post`,
		`Edit &amp; Post`,
		`Reject (Convert to Internal)`,
	} {
		if !strings.Contains(obRWHTML, want) {
			t.Errorf("outbox.html writable missing %q", want)
		}
	}
	if strings.Contains(obRWHTML, `Read-only mode:`) {
		t.Errorf("outbox.html writable should not show read-only notice")
	}

	var obRO bytes.Buffer
	if err := ro.RenderOutbox(&obRO, outboxData); err != nil {
		t.Fatalf("RenderOutbox read-only: %v", err)
	}
	obROHTML := obRO.String()
	for _, want := range []string{
		`READ-ONLY`,
		`Read-only mode:`,
		`class="btn btn-approve" disabled`,
		`class="btn btn-muted btn-reject" disabled`,
		`class="outbox-edit-textarea" disabled`,
	} {
		if !strings.Contains(obROHTML, want) {
			t.Errorf("outbox.html read-only missing %q", want)
		}
	}

	// 3. RenderTicketDetail inline outbox controls writable vs read-only.
	var tkRW, tkRO bytes.Buffer
	if err := rw.RenderTicketDetail(&tkRW, ghTicket, []model.Comment{pendingComment}, nil, nil, TicketRenderOptions{OutboxCount: 1}); err != nil {
		t.Fatalf("RenderTicketDetail writable: %v", err)
	}
	if !strings.Contains(tkRW.String(), `/ui/outbox/FLAP-10-gh-sync-issue/c1/approve`) || !strings.Contains(tkRW.String(), `/ui/outbox/FLAP-10-gh-sync-issue/c1/reject`) {
		t.Errorf("ticket.html writable missing inline outbox forms")
	}
	if err := ro.RenderTicketDetail(&tkRO, ghTicket, []model.Comment{pendingComment}, nil, nil, TicketRenderOptions{OutboxCount: 1}); err != nil {
		t.Fatalf("RenderTicketDetail read-only: %v", err)
	}
	for _, want := range []string{
		`Read-only mode:`,
		`class="btn btn-approve" disabled`,
		`class="btn btn-muted btn-reject" disabled`,
		`class="outbox-edit-textarea" disabled`,
	} {
		if !strings.Contains(tkRO.String(), want) {
			t.Errorf("ticket.html read-only missing %q", want)
		}
	}
}

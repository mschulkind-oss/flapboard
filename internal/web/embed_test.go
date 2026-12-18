package web

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
	githubsync "github.com/mschulkind-oss/flapboard/internal/sync/github"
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
		`class="dense-table surveys-table"`,
		`<th>SPONSOR</th>`,
		`<th class="num-col">RESP</th>`,
		`<th class="num-col">ACK</th>`,
		`<th class="num-col">PEND</th>`,
		`<th>PROGRESS</th>`,
		`<th>UPDATED</th>`,
		`class="bar-inline surveys-bar"`,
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
		`class="bar-inline"`,
		`href="#c1"`,
		`Jump to tillr`,
		`response (#c1)`,
		`>Follow-up<`,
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
	if !strings.Contains(fBuf.String(), `rel-kind">From Survey</td>`) || !strings.Contains(fBuf.String(), `GOLD-3`) {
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

func TestOutboxDenseGateSummaryAndTables(t *testing.T) {
	now := time.Date(2026, 12, 17, 9, 0, 0, 0, time.UTC)
	gh := model.Ticket{
		ID:          "FLAP-10",
		Slug:        "gh-sync-issue",
		Project:     "flapboard",
		Kind:        "bug",
		Title:       "Sync issue with GitHub",
		Status:      "open",
		Reporter:    "project:flapboard/agent",
		Provenance:  "github",
		CreatedAt:   now,
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "acme/flapboard#42", Kind: "issue", URL: "https://github.com/acme/flapboard/issues/42"},
	}
	comment := model.Comment{
		ID:            "c1",
		TicketID:      "FLAP-10",
		Author:        "project:flapboard/agent",
		Body:          "Draft reply",
		Visibility:    model.VisibilityPublic,
		ExternalState: model.ExternalStatePendingApproval,
		CreatedAt:     now,
	}
	bridge := model.BridgeOutboxItem{ID: "bo-1", Bridge: "acme-bridge", Direction: model.BridgeDirectionPush, Status: "held", CreatedAt: now}
	data := OutboxData{
		Sidebar:            SidebarData{OutboxActive: true, OutboxCount: 4},
		HumanAuthenticated: true,
		Items: []OutboxItem{{
			Ticket:      gh,
			DisplayID:   gh.DisplayID(),
			Comment:     comment,
			BodyHTML:    "<p>Draft reply</p>",
			ExternalKey: "acme/flapboard#42",
			ExternalURL: "https://github.com/acme/flapboard/issues/42",
		}},
		QuarantinedItems:   []OutboxGateTicket{{Ticket: gh, DisplayID: gh.DisplayID(), ExternalKey: "acme/flapboard#42"}},
		BuildApprovalItems: []OutboxGateTicket{{Ticket: gh, DisplayID: gh.DisplayID()}},
		BridgeOutboxItems:  []OutboxBridgeItem{{Item: bridge, LocalProjects: []string{"flapboard"}, TicketCount: 1}},
		PRActions: []PRActionCard{{
			ID: "pra-1", Type: "reply", Status: model.PRActionPendingApproval, Body: "Review body",
			DisplayID: gh.DisplayID(), TicketTitle: gh.Title, Pending: true, Redirect: "/outbox",
		}},
	}

	rw := NewRenderer(false, "")
	ro := NewRenderer(false, "", WithReadOnly(true))

	// Writable render: sidebar, summary band, dense tables, POST actions.
	writable := renderToString(t, func(b *bytes.Buffer) error { return rw.RenderOutbox(b, data) })
	for _, want := range []string{
		`Roadmap &amp; Docs`,
		`Sidings`,
		`band-pair-wide`,
		`aria-label="6-Gate Summary"`,
		`>GATE<`, `>PENDING<`, `>JUMP<`,
		`aria-label="Session and safety"`,
		`>SESSION<`, `>STATE<`, `>HOST COMMAND<`,
		`dense-table outbox-table`,
		`>REPORTER<`, `>PROVENANCE<`, `>AUTHOR<`,
		`/ui/outbox/tickets/FLAP-10-gh-sync-issue/admit`,
		`/ui/outbox/FLAP-10-gh-sync-issue/c1/approve`,
		`/ui/outbox/pr-actions/pra-1/approve`,
		`/ui/outbox/bridge/bo-1/approve`,
	} {
		if !strings.Contains(writable, want) {
			t.Errorf("writable outbox missing %q", want)
		}
	}
	if strings.Contains(writable, "Read-only mode:") {
		t.Errorf("writable outbox should not show read-only notice")
	}
	for _, banned := range []string{"Reporter · Provenance", "Author · c1", "QUARANTINED", "AWAITING BUILD APPROVAL"} {
		if strings.Contains(writable, banned) {
			t.Errorf("writable outbox contains metadata soup or constant badge %q", banned)
		}
	}

	// Unavailable sources render an honest "no data" marker in the summary band.
	unavailable := data
	unavailable.TicketsUnavailable = true
	unavailable.PRActionsUnavailable = true
	unavailable.BridgeUnavailable = true
	unavailable.ProposalsUnavailable = true
	unavailable.CommentsUnavailable = true
	noData := renderToString(t, func(b *bytes.Buffer) error { return rw.RenderOutbox(b, unavailable) })
	if got := strings.Count(noData, `val-nodata">no data</span>`); got < 6 {
		t.Errorf("unavailable outbox rendered %d `no data` markers, want 6", got)
	}
	if !strings.Contains(noData, `>Locked<`) && !strings.Contains(noData, `>Unlocked<`) {
		t.Errorf("session panel missing auth state")
	}

	// Read-only render: POST controls disabled and read-only notice shown.
	readOnly := renderToString(t, func(b *bytes.Buffer) error { return ro.RenderOutbox(b, data) })
	for _, want := range []string{
		`Read-only mode:`,
		`--read-only`,
		`class="btn btn-approve" disabled`,
		`class="btn btn-muted btn-reject" disabled`,
	} {
		if !strings.Contains(readOnly, want) {
			t.Errorf("read-only outbox missing %q", want)
		}
	}

	// Unauthenticated (v2 consumer) render: no host-only approval forms.
	consumer := data
	consumer.HumanAuthenticated = false
	consumerHTML := renderToString(t, func(b *bytes.Buffer) error { return rw.RenderOutbox(b, consumer) })
	if !strings.Contains(consumerHTML, `Human approval locked:`) {
		t.Errorf("consumer outbox missing locked-session notice")
	}
	if strings.Contains(consumerHTML, `/ui/outbox/bridge/bo-1/approve`) {
		t.Errorf("consumer outbox must not expose bridge approve form")
	}
}

func TestRenderExternalAndTicketUpstreamHappyPath(t *testing.T) {
	rw := NewRenderer(false, "")
	ro := NewRenderer(false, "", WithReadOnly(true))
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)

	sidingNoRepo := model.ProjectSummary{
		Project: model.Project{Slug: "ext-norepo", Type: model.BoardTypeExternal, DisplayName: "Ext NoRepo"},
	}
	sidingWithRepo := model.ProjectSummary{
		Project: model.Project{Slug: "ext-lib", Type: model.BoardTypeExternal, DisplayName: "Ext Lib", Repo: "owner/ext-lib"},
	}
	sidingTicket := model.Ticket{
		ID:        "EXT-LIB-1",
		Slug:      "crash-on-startup",
		Project:   "ext-lib",
		Title:     "Crash on startup",
		Body:      "Steps to reproduce the crash.",
		Kind:      "bug",
		Status:    "open",
		Priority:  "high",
		Reporter:  "project:tillr/agent",
		CreatedAt: now,
		UpdatedAt: now,
	}
	sidingNoRepoTicket := model.Ticket{
		ID:        "EXT-NOREPO-1",
		Slug:      "missing-repo",
		Project:   "ext-norepo",
		Title:     "Missing repo ticket",
		Body:      "Body text",
		Kind:      "bug",
		Status:    "open",
		Reporter:  "project:tillr/agent",
		CreatedAt: now,
		UpdatedAt: now,
	}

	// 1. All 4 Happy Path rungs on /sidings (external.html).
	extCases := []struct {
		name     string
		renderer *Renderer
		data     ExternalData
		wants    []string
		forbids  []string
	}{
		{
			name:     "rung1_gh_missing",
			renderer: rw,
			data: ExternalData{
				Sources:          []model.ProjectSummary{sidingWithRepo},
				GitHubStatus:     &githubsync.GitHubStatus{GHInstalled: false, InstallHint: "brew install gh"},
				FallbackIssueURL: "https://github.com/owner/ext-lib/issues/new",
			},
			wants: []string{"brew install gh", "Re-check", "/v1/github/status", "Open pre-filled issue in GitHub", "https://github.com/owner/ext-lib/issues/new"},
		},
		{
			name:     "rung2_gh_unauthenticated",
			renderer: rw,
			data: ExternalData{
				Sources:          []model.ProjectSummary{sidingWithRepo},
				GitHubStatus:     &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: false, AuthHint: "gh auth login"},
				FallbackIssueURL: "https://github.com/owner/ext-lib/issues/new",
			},
			wants: []string{"gh auth login", "Re-check", "/v1/github/status", "Open pre-filled issue in GitHub"},
		},
		{
			name:     "rung3_upstream_disabled_writable",
			renderer: rw,
			data: ExternalData{
				Sources:          []model.ProjectSummary{sidingWithRepo},
				GitHubStatus:     &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, GHUser: "octocat", UpstreamEnabled: false},
				FallbackIssueURL: "https://github.com/owner/ext-lib/issues/new",
			},
			wants: []string{`action="/ui/github/enable"`, "Enable GitHub Upstream Feedback", "Re-check", "Open pre-filled issue in GitHub"},
		},
		{
			name:     "rung3_upstream_disabled_readonly",
			renderer: ro,
			data: ExternalData{
				Sources:          []model.ProjectSummary{sidingWithRepo},
				GitHubStatus:     &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, UpstreamEnabled: false, ReadOnly: true},
				FallbackIssueURL: "https://github.com/owner/ext-lib/issues/new",
			},
			wants:   []string{"flapboard github enable", "Re-check", "Open pre-filled issue in GitHub"},
			forbids: []string{`action="/ui/github/enable"`},
		},
		{
			name:     "rung4_missing_repo_writable",
			renderer: rw,
			data: ExternalData{
				Sources:            []model.ProjectSummary{sidingNoRepo},
				MissingRepoSidings: []model.ProjectSummary{sidingNoRepo},
				GitHubStatus:       &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, UpstreamEnabled: true, Ready: true},
			},
			wants: []string{`action="/ui/sidings/ext-norepo/repo"`, `name="repo"`, "Save Repo", "Re-check", "Open pre-filled issue in GitHub"},
		},
		{
			name:     "rung4_missing_repo_readonly",
			renderer: ro,
			data: ExternalData{
				Sources:            []model.ProjectSummary{sidingNoRepo},
				MissingRepoSidings: []model.ProjectSummary{sidingNoRepo},
				GitHubStatus:       &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, UpstreamEnabled: true, Ready: true, ReadOnly: true},
			},
			wants: []string{`action="/ui/sidings/ext-norepo/repo"`, `required disabled`, `<button type="submit" class="btn" disabled>Save Repo</button>`},
		},
	}

	for _, tc := range extCases {
		t.Run("external_"+tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := tc.renderer.RenderExternal(&buf, tc.data); err != nil {
				t.Fatalf("RenderExternal: %v", err)
			}
			html := buf.String()
			for _, w := range tc.wants {
				if !strings.Contains(html, w) {
					t.Errorf("%s: missing %q", tc.name, w)
				}
			}
			for _, f := range tc.forbids {
				if strings.Contains(html, f) {
					t.Errorf("%s: unexpectedly contains %q", tc.name, f)
				}
			}
		})
	}

	// 2. Quiet File on GitHub… trigger on /tickets/{id}: no amber banner, composer with primary browser link.
	managedSum := model.ProjectSummary{
		Project: model.Project{Slug: "core", Type: model.BoardTypeManaged, DisplayName: "Core"},
	}
	fullURLRepo := model.ProjectSummary{
		Project: model.Project{Slug: "ext-lib", Type: model.BoardTypeExternal, DisplayName: "Ext Lib", Repo: "https://github.com/owner/ext-lib.git"},
	}
	managedTicket := model.Ticket{
		ID: "CORE-1", Slug: "managed-bug", Project: "core", Title: "Managed bug", Body: "Managed body",
		Kind: "bug", Status: "open", Reporter: "project:tillr/agent", CreatedAt: now, UpdatedAt: now,
	}
	linkedSidingTicket := sidingTicket
	linkedSidingTicket.ExternalRef = &model.ExternalRef{Adapter: "github", Key: "owner/ext-lib#1", URL: "https://github.com/owner/ext-lib/issues/1"}
	for _, tc := range []struct {
		name     string
		renderer *Renderer
		ticket   model.Ticket
		sums     []model.ProjectSummary
		st       *githubsync.GitHubStatus
		wants    []string
		forbids  []string
	}{
		{
			name:     "ticket_trigger_gh_missing",
			renderer: rw,
			ticket:   sidingTicket,
			sums:     []model.ProjectSummary{sidingWithRepo},
			st:       &githubsync.GitHubStatus{GHInstalled: false, InstallHint: "pacman -S github-cli / apt install gh"},
			wants:    []string{`File on GitHub…`, `Open pre-filled in GitHub ↗`, `id="fog-open"`, "https://github.com/owner/ext-lib/issues/new?", "pacman -S github-cli", "Manual per-ticket filing only; does not enable GitHub sync.", `data-status-url="/v1/github/status?siding=ext-lib"`, "Re-check"},
			forbids:  []string{"GITHUB UPSTREAM", "Setup required", "Enable GitHub Upstream Feedback", "/ui/github/enable", "Create via gh"},
		},
		{
			name:     "ticket_trigger_gh_unauthenticated",
			renderer: rw,
			ticket:   sidingTicket,
			sums:     []model.ProjectSummary{sidingWithRepo},
			st:       &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: false},
			wants:    []string{`<code>gh auth login</code>`, `data-copy="gh auth login"`, "Manual per-ticket filing only", "Re-check"},
			forbids:  []string{"Enable GitHub Upstream Feedback", "/ui/github/enable", "Create via gh"},
		},
		{
			name:     "ticket_trigger_siding_not_enabled",
			renderer: rw,
			ticket:   sidingTicket,
			sums:     []model.ProjectSummary{sidingWithRepo},
			st:       &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, UpstreamEnabled: false},
			wants:    []string{`flapboard github enable --siding ext-lib`, "Manual per-ticket filing only", "Re-check"},
			forbids:  []string{"Enable GitHub Upstream Feedback", "/ui/github/enable", "Create via gh"},
		},
		{
			name:     "ticket_trigger_readonly",
			renderer: ro,
			ticket:   sidingTicket,
			sums:     []model.ProjectSummary{sidingWithRepo},
			st:       &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, UpstreamEnabled: true, Ready: true, ReadOnly: true},
			wants:    []string{`File on GitHub…`, `Open pre-filled in GitHub ↗`, "https://github.com/owner/ext-lib/issues/new?", `disabled data-read-only="true">Create via gh`, `name="repo"`},
			forbids:  []string{"GITHUB UPSTREAM", "Setup required", "Enable GitHub Upstream Feedback"},
		},
		{
			name:     "ticket_trigger_full_url_repo",
			renderer: rw,
			ticket:   sidingTicket,
			sums:     []model.ProjectSummary{fullURLRepo},
			st:       &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, UpstreamEnabled: true, Ready: true},
			wants:    []string{`File on GitHub…`, "https://github.com/owner/ext-lib/issues/new?", `value="owner/ext-lib"`, "Create via gh"},
			forbids:  []string{"GITHUB UPSTREAM", "Setup required", "Enable GitHub Upstream Feedback", "/ui/github/enable"},
		},
		{
			name:     "ticket_trigger_missing_repo_hint",
			renderer: rw,
			ticket:   sidingNoRepoTicket,
			sums:     []model.ProjectSummary{sidingNoRepo},
			st:       &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, UpstreamEnabled: true, Ready: true},
			wants:    []string{`File on GitHub…`, "Enter owner/repo to open a pre-filled GitHub issue", `aria-disabled="true"`, "Create via gh"},
			forbids:  []string{"GITHUB UPSTREAM", "Setup required", `href="https://github.com/`},
		},
		{
			name:     "ticket_no_trigger_managed",
			renderer: rw,
			ticket:   managedTicket,
			sums:     []model.ProjectSummary{managedSum},
			st:       &githubsync.GitHubStatus{GHInstalled: false},
			forbids:  []string{"File on GitHub…", `class="fog-panel"`, "Open pre-filled in GitHub"},
		},
		{
			name:     "ticket_no_trigger_linked_siding",
			renderer: rw,
			ticket:   linkedSidingTicket,
			sums:     []model.ProjectSummary{sidingWithRepo},
			st:       &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, UpstreamEnabled: true, Ready: true},
			forbids:  []string{"File on GitHub…", `class="fog-panel"`, "GITHUB UPSTREAM"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := tc.renderer.RenderTicketDetail(&buf, tc.ticket, nil, tc.sums, nil, TicketRenderOptions{GitHubStatus: tc.st}); err != nil {
				t.Fatalf("RenderTicketDetail: %v", err)
			}
			html := buf.String()
			for _, w := range tc.wants {
				if !strings.Contains(html, w) {
					t.Errorf("%s: missing %q", tc.name, w)
				}
			}
			for _, f := range tc.forbids {
				if strings.Contains(html, f) {
					t.Errorf("%s: unexpectedly contains %q", tc.name, f)
				}
			}
		})
	}

	// 3. Direct gh section: excludes internal comments by default, includes public comments, respects --read-only.
	comments := []model.Comment{
		{ID: "c1", Author: "project:tillr/agent", Visibility: model.VisibilityInternal, Body: "SECRET_INTERNAL_AGENT_NOTE", CreatedAt: now},
		{ID: "c2", Author: "project:tillr/agent", Visibility: "", Body: "DEFAULT_INTERNAL_NOTE", CreatedAt: now},
		{ID: "c3", Author: "human:matt", Visibility: model.VisibilityPublic, Body: "PUBLIC_REPRO_COMMENT", CreatedAt: now},
	}
	readySt := &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, GHUser: "octocat", UpstreamEnabled: true, Ready: true}

	var revRW, revRO bytes.Buffer
	if err := rw.RenderTicketDetail(&revRW, sidingTicket, comments, []model.ProjectSummary{sidingWithRepo}, nil, TicketRenderOptions{GitHubStatus: readySt}); err != nil {
		t.Fatalf("RenderTicketDetail review rw: %v", err)
	}
	revRWHTML := revRW.String()
	for _, want := range []string{
		`action="/v1/tickets/EXT-LIB-1-crash-on-startup/upstream"`,
		`value="owner/ext-lib"`,
		`value="Crash on startup"`,
		`Create via gh`,
		`as <strong>octocat</strong>`,
		`Steps to reproduce the crash.`,
		`PUBLIC_REPRO_COMMENT`,
	} {
		if !strings.Contains(revRWHTML, want) {
			t.Errorf("review writable missing %q", want)
		}
	}
	if strings.Contains(revRWHTML, "Review &amp; Submit Upstream") || strings.Contains(revRWHTML, "upstream-review-card") {
		t.Errorf("inline upstream review card should be removed from ticket page")
	}
	// Verify internal comments are excluded from the textarea body by default.
	taStart := strings.Index(revRWHTML, `<textarea id="fog-body"`)
	if taStart < 0 {
		t.Fatalf("fog-body textarea missing")
	}
	taEnd := strings.Index(revRWHTML[taStart:], `</textarea>`)
	taContent := revRWHTML[taStart : taStart+taEnd]
	for _, secret := range []string{"SECRET_INTERNAL_AGENT_NOTE", "DEFAULT_INTERNAL_NOTE"} {
		if strings.Contains(taContent, secret) {
			t.Errorf("textarea body should exclude internal comment %q by default, got: %s", secret, taContent)
		}
	}
	if !strings.Contains(taContent, "PUBLIC_REPRO_COMMENT") {
		t.Errorf("textarea body should include public comment, got: %s", taContent)
	}

	if err := ro.RenderTicketDetail(&revRO, sidingTicket, comments, []model.ProjectSummary{sidingWithRepo}, nil, TicketRenderOptions{GitHubStatus: readySt}); err != nil {
		t.Fatalf("RenderTicketDetail review ro: %v", err)
	}
	roHTML := revRO.String()
	if !strings.Contains(roHTML, `disabled data-read-only="true">Create via gh`) {
		t.Errorf("read-only page should disable Create via gh button")
	}
	for _, field := range []string{`<input id="fog-repo" type="text" name="repo"`, `<input id="fog-title" type="text" name="title"`, `<textarea id="fog-body"`} {
		i := strings.Index(roHTML, field)
		if i < 0 {
			t.Errorf("read-only page missing composer field %q", field)
			continue
		}
		if end := strings.Index(roHTML[i:], ">"); end < 0 || strings.Contains(roHTML[i:i+end], "disabled") {
			t.Errorf("read-only page must keep composer field active: %q", field)
		}
	}
	// 4. Post-submission state: GITHUB #42 badge + Phase 1 sync.github tip.
	upstreamedTicket := sidingTicket
	upstreamedTicket.Status = "upstreamed"
	upstreamedTicket.ExternalRef = &model.ExternalRef{
		Adapter: "github",
		Key:     "owner/ext-lib#42",
		URL:     "https://github.com/owner/ext-lib/issues/42",
		Kind:    "issue",
	}
	var upBuf bytes.Buffer
	if err := rw.RenderTicketDetail(&upBuf, upstreamedTicket, nil, []model.ProjectSummary{sidingWithRepo}, nil, TicketRenderOptions{GitHubStatus: readySt}); err != nil {
		t.Fatalf("RenderTicketDetail upstreamed: %v", err)
	}
	upHTML := upBuf.String()
	for _, want := range []string{
		`href="https://github.com/owner/ext-lib/issues/42"`,
		`GITHUB #42`,
		`sync.github`,
		`issues: true`,
	} {
		if !strings.Contains(upHTML, want) {
			t.Errorf("upstreamed ticket missing %q", want)
		}
	}
}

func TestSurveysVerticalAlignmentMarkupAndCSS(t *testing.T) {
	r := NewRenderer(false, "")

	var buf bytes.Buffer
	if err := r.RenderSurveys(&buf, SurveysData{
		Sidebar:        SidebarData{SurveysActive: true, ActiveSurveyCount: 1},
		SelectedStatus: "active",
		ActiveCount:    1,
		AllCount:       1,
		Surveys: []SurveyListItem{
			{
				Ticket: model.Ticket{
					ID:        "GOLD-3",
					Slug:      "batch-cli-survey",
					Project:   "goldfish",
					Title:     "Batch CLI survey",
					Status:    "in_progress",
					UpdatedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
				},
				DisplayID: "GOLD-3-batch-cli-survey",
			},
		},
	}); err != nil {
		t.Fatalf("RenderSurveys: %v", err)
	}
	html := buf.String()

	// The sponsor line renders as a SPONSOR table cell with the .proj-pill link.
	if strings.Contains(html, "Sponsored by") {
		t.Errorf("surveys.html still renders the prose 'Sponsored by' line")
	}
	for _, wantHTML := range []string{
		`<th>SPONSOR</th>`,
		`<a href="/?project=goldfish" class="proj-pill">goldfish</a>`,
	} {
		if !strings.Contains(html, wantHTML) {
			t.Errorf("surveys.html missing %q", wantHTML)
		}
	}

	cssBytes, err := r.ReadCSS()
	if err != nil {
		t.Fatalf("ReadCSS: %v", err)
	}
	css := string(cssBytes)

	for _, wantCSS := range []string{
		"vertical-align: middle;",
		".surveys-table-wrap",
		".surveys-table .bar-inline.surveys-bar",
	} {
		if !strings.Contains(css, wantCSS) {
			t.Errorf("style.css missing %q", wantCSS)
		}
	}
	for _, obsolete := range []string{".surveys-list", ".survey-card", ".survey-card-id", ".survey-card-link"} {
		if strings.Contains(css, obsolete) {
			t.Errorf("style.css still contains obsolete %q styling", obsolete)
		}
	}
}

func TestRenderSurveysPausedDraftAndSkipped(t *testing.T) {
	r := NewRenderer(false, "")

	ss := &model.SurveyStatus{
		Responded: []string{"alpha"},
		Acked:     []string{"beta"},
		Pending:   []string{"delta"},
		Skipped:   []string{"gamma"},
	}
	prog := BuildSurveyProgress(ss)
	if prog.TotalTargets != 3 || prog.SkippedCount != 1 {
		t.Fatalf("BuildSurveyProgress = %+v, want TotalTargets=3 SkippedCount=1", prog)
	}

	var buf bytes.Buffer
	if err := r.RenderSurveys(&buf, SurveysData{
		Sidebar:        SidebarData{SurveysActive: true, ActiveSurveyCount: 1},
		SelectedStatus: "paused",
		ActiveCount:    1,
		PausedCount:    2,
		CompletedCount: 1,
		AllCount:       4,
		Surveys: []SurveyListItem{
			{
				Ticket: model.Ticket{
					ID:        "GOLD-4",
					Slug:      "paused-survey",
					Project:   "goldfish",
					Title:     "Paused survey",
					Status:    "paused",
					Targets:   []string{"alpha", "beta", "delta", "gamma"},
					UpdatedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
				},
				DisplayID:    "GOLD-4-paused-survey",
				SurveyStatus: ss,
				Progress:     prog,
			},
			{
				Ticket: model.Ticket{
					ID:        "GOLD-5",
					Slug:      "draft-survey",
					Project:   "goldfish",
					Title:     "Draft survey",
					Status:    "open",
					Draft:     true,
					Targets:   []string{"alpha"},
					UpdatedAt: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
				},
				DisplayID:    "GOLD-5-draft-survey",
				SurveyStatus: &model.SurveyStatus{Pending: []string{"alpha"}},
				Progress:     BuildSurveyProgress(&model.SurveyStatus{Pending: []string{"alpha"}}),
			},
		},
	}); err != nil {
		t.Fatalf("RenderSurveys paused: %v", err)
	}
	html := buf.String()
	for _, want := range []string{
		`href="/surveys?status=active" class="tab">Active <span class="tab-count">1</span>`,
		`href="/surveys?status=paused" class="tab active">Paused <span class="tab-count">2</span>`,
		`href="/surveys?status=completed" class="tab">Completed <span class="tab-count">1</span>`,
		`href="/surveys?status=all" class="tab">All <span class="tab-count">4</span>`,
		`class="pill status-paused">PAUSED</span>`,
		`class="pill pill-draft">DRAFT</span>`,
		`class="chip chip-skipped" title="Skipped (non-blocking)">gamma</a>`,
		`<th class="num-col">SKIP</th>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("surveys.html missing %q", want)
		}
	}

	cssBytes, err := r.ReadCSS()
	if err != nil {
		t.Fatalf("ReadCSS: %v", err)
	}
	css := string(cssBytes)
	for _, wantCSS := range []string{
		".status-paused",
		".pill-draft",
		".chip-skipped",
	} {
		if !strings.Contains(css, wantCSS) {
			t.Errorf("style.css missing %q", wantCSS)
		}
	}
}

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

func TestRenderRoadmapShowsEntriesDocsAndSeparateStatus(t *testing.T) {
	r := NewRenderer(false, "")
	old := time.Now().UTC().AddDate(0, 0, -400)
	verifiedAt := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	data := RoadmapData{
		Sidebar: SidebarData{SelectedProj: "alpha"},
		Sections: []RoadmapSection{
			{
				Slug: "alpha", DisplayName: "Alpha",
				PublishedAt: old, ContentHash: "sha256:abc123",
				Verification: RoadmapVerification{},
				Entries: []RoadmapEntryView{{
					Title: "Ship scoped docs", RepoKey: "docs/design/scoped.md", Visibility: "public",
					Status: "now", TicketID: "ALPHA-7",
				}, {
					Title: "Private plan", RepoKey: "plan-x", Visibility: "private",
				}},
				Docs: []RoadmapDocView{{RepoPath: "docs/design/scoped.md", Title: "Scoped docs", Visibility: "public"}},
			},
			{
				Slug: "beta", DisplayName: "Beta", PublishedAt: old, ContentHash: "sha256:def",
				Verification: RoadmapVerification{Status: "verified", VerifiedAt: verifiedAt},
				Entries:      []RoadmapEntryView{{Title: "Beta item", RepoKey: "b", Visibility: "public"}},
			},
			{
				Slug: "gamma", DisplayName: "Gamma", PublishedAt: old, ContentHash: "sha256:ghi",
				Verification: RoadmapVerification{Status: "failed", Reason: "source became private"},
				Entries:      []RoadmapEntryView{{Title: "Gamma item", RepoKey: "g", Visibility: "public"}},
			},
		},
	}
	var buf bytes.Buffer
	if err := r.RenderRoadmap(&buf, data); err != nil {
		t.Fatalf("RenderRoadmap: %v", err)
	}
	out := buf.String()
	mustContain := []string{
		"Ship scoped docs", `href="/tickets/ALPHA-7"`, "docs/design/scoped.md", "Scoped docs",
		"sha256:abc123", "verify-unrecorded", "Verification unrecorded",
		"Verified", verifiedAt.Format("2006-01-02 15:04 UTC"), "verify-verified",
		"verify-failed", "source became private",
		"pill-visibility-private",
	}
	for _, want := range mustContain {
		if !strings.Contains(out, want) {
			t.Fatalf("roadmap output missing %q", want)
		}
	}
	// Failure warning appears only for the failed section, never from age of publication.
	if n := strings.Count(out, "verify-warning"); n != 1 {
		t.Fatalf("verification warning count = %d, want exactly 1 (failed section only)", n)
	}
	for _, banned := range []string{"stale", "Stale", "Out of date", "outdated"} {
		if strings.Contains(out, banned) {
			t.Fatalf("roadmap output derived staleness from age: found %q", banned)
		}
	}
}

func TestRenderRoadmapNormalizesUnverifiedStatus(t *testing.T) {
	r := NewRenderer(false, "")
	for _, status := range []string{"", "unverified"} {
		var buf bytes.Buffer
		data := RoadmapData{Sections: []RoadmapSection{{
			Slug: "alpha", DisplayName: "Alpha", Verification: RoadmapVerification{Status: status},
		}}}
		if err := r.RenderRoadmap(&buf, data); err != nil {
			t.Fatalf("RenderRoadmap(%q): %v", status, err)
		}
		out := buf.String()
		if !strings.Contains(out, "Verification unrecorded") || strings.Contains(out, "verify-warning") {
			t.Fatalf("status %q: want unrecorded without warning", status)
		}
		if strings.Contains(out, "Verified ") {
			t.Fatalf("status %q fabricated a verified timestamp", status)
		}
	}
}

// cssBlockBody returns the brace-delimited body of the first block whose
// header (the text before '{') is exactly header after trimming, or "" if none.
func cssBlockBody(css, header string) string {
	idx := 0
	for {
		open := strings.Index(css[idx:], "{")
		if open < 0 {
			return ""
		}
		open += idx
		if cssStripComments(css[lastBoundary(css, open):open]) == header {
			return cssBraceBody(css, open)
		}
		idx = open + 1
	}
}

// cssMediaBody returns the concatenated bodies of every @media block whose
// prelude matches exactly the given condition text (e.g. "(min-width: 1100px)").
func cssMediaBody(css, cond string) string {
	var out strings.Builder
	needle := "@media " + cond
	for i := 0; ; {
		j := strings.Index(css[i:], needle)
		if j < 0 {
			break
		}
		j += i
		open := strings.Index(css[j:], "{")
		if open < 0 {
			break
		}
		out.WriteString(cssBraceBody(css, j+open))
		i = j + len(needle)
	}
	return out.String()
}

var cssCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)

// cssStripComments removes CSS comments and surrounding whitespace.
func cssStripComments(s string) string {
	return strings.TrimSpace(cssCommentRe.ReplaceAllString(s, ""))
}

// lastBoundary finds the start of the selector/prelude that precedes an open
// brace: just after the previous '}' or ';' (or start of file).
func lastBoundary(css string, open int) int {
	return strings.LastIndexAny(css[:open], "};") + 1
}

// cssBraceBody returns the text between the '{' at open and its matching '}'.
func cssBraceBody(css string, open int) string {
	depth := 0
	for k := open; k < len(css); k++ {
		switch css[k] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return css[open+1 : k]
			}
		}
	}
	return css[open+1:]
}

// cssDeclaredTokens collects custom property names declared in a block body.
var cssTokenDeclRe = regexp.MustCompile(`(?m)(?:^|[;{\s])(--[a-zA-Z0-9_-]+)\s*:`)
var cssTokenRefRe = regexp.MustCompile(`var\(\s*(--[a-zA-Z0-9_-]+)`)

func cssDeclaredTokens(body string) map[string]bool {
	out := map[string]bool{}
	for _, m := range cssTokenDeclRe.FindAllStringSubmatch(body, -1) {
		out[m[1]] = true
	}
	return out
}

func TestDenseOperatorCSSPrimitivesAndTokenParity(t *testing.T) {
	raw, err := embeddedFS.ReadFile("static/style.css")
	if err != nil {
		t.Fatalf("read embedded style.css: %v", err)
	}
	css := string(raw)

	// Token parity: every static var(--...) reference must be declared in
	// both the Softened Dark (:root) and Warm Limestone Light token sets.
	// --flap-delay and --flap-dur are JS-driven animation properties with
	// explicit inline defaults and are allowlisted.
	allowDynamic := map[string]bool{"--flap-delay": true, "--flap-dur": true}
	darkTokens := cssDeclaredTokens(cssBlockBody(css, ":root"))
	lightTokens := cssDeclaredTokens(cssBlockBody(css, `[data-theme="light"]`))
	if len(darkTokens) == 0 || len(lightTokens) == 0 {
		t.Fatalf("missing token sets: :root has %d, light has %d declarations", len(darkTokens), len(lightTokens))
	}
	for _, m := range cssTokenRefRe.FindAllStringSubmatch(css, -1) {
		name := m[1]
		if allowDynamic[name] {
			continue
		}
		switch name {
		case "--surface", "--text-muted", "--font-mono", "--ok", "--warn":
			t.Errorf("retired token %s still referenced in style.css", name)
		}
		if !darkTokens[name] {
			t.Errorf("token %s referenced but not declared in :root (Softened Dark)", name)
		}
		// The light set overrides :root, so its effective tokens are the union.
		if !lightTokens[name] && !darkTokens[name] {
			t.Errorf("token %s referenced but not declared in [data-theme=\"light\"] (Warm Limestone Light)", name)
		}
	}

	// Dense operator primitives must exist as selectors in style.css.
	for _, sel := range []string{".dense-table", ".num-col", ".bar-inline", ".val-absent", ".val-nodata", ".table-legend", ".code-col"} {
		if !regexp.MustCompile(regexp.QuoteMeta(sel) + `\s*[{,]`).MatchString(css) {
			t.Errorf("primitive selector %s missing from style.css", sel)
		}
	}
	requireDecl := func(sel, prop, pattern string) {
		t.Helper()
		body := cssBlockBody(css, sel)
		if !regexp.MustCompile(`(^|[;{\s])` + regexp.QuoteMeta(prop) + `:\s*` + pattern + `\s*(;|$)`).MatchString(body) {
			t.Errorf("%s must declare %s matching %s, got block %q", sel, prop, pattern, body)
		}
	}
	requireDecl(".num-col", "font-variant-numeric", `tabular-nums`)
	requireDecl(".num-col", "font-family", `var\(--mono\)`)
	requireDecl(".num-col", "text-align", `right`)
	requireDecl(".num-col", "white-space", `nowrap`)
	if body := cssBlockBody(css, ".dense-table .num-col"); !strings.Contains(body, "text-align: right") {
		t.Errorf(".dense-table .num-col must restore right alignment over .dense-table td, got %q", body)
	}
	requireDecl(".bar-inline", "width", `72px`)
	requireDecl(".val-absent", "font-style", `normal`)
	requireDecl(".val-nodata", "font-family", `var\(--mono\)`)
	requireDecl(".val-nodata", "font-size", `0?\.72rem`)
	requireDecl(".val-nodata", "color", `var\(--muted\)`)
	if body := cssBlockBody(css, ".bar-inline"); !regexp.MustCompile(`height:\s*6px`).MatchString(body) {
		t.Errorf(".bar-inline must be 6px tall, got block %q", body)
	}
	if body := cssBlockBody(css, ".sidings-table,\n.dispatch-table"); !strings.Contains(body, "table-layout: auto") {
		t.Errorf("dispatch/sidings tables must size metadata tracks to content, got %q", body)
	}
	for _, want := range []string{".state-cluster", ".reply-pill", "width: 1%;", "width: 100%;"} {
		if !strings.Contains(css, want) {
			t.Errorf("compact dispatch/sidings CSS missing %q", want)
		}
	}
	if body := cssMediaBody(css, "(min-width: 1100px)"); !strings.Contains(body, ".band-pair") || !strings.Contains(body, ".band-pair-wide") {
		t.Errorf("@media (min-width: 1100px) must activate both .band-pair and .band-pair-wide")
	}
	if body := cssBlockBody(css, ".band-pair-wide"); body != "" && !strings.Contains(body, "minmax(0, 1fr)") {
		t.Errorf(".band-pair-wide base must be single-column below 1100px")
	}
	if body := cssBlockBody(css, ".main-canvas"); strings.Contains(body, "max-width:") || strings.Contains(body, "margin: 0 auto") {
		t.Errorf(".main-canvas must fill the viewport without a side-gutter cap, got block %q", body)
	} else {
		requireDecl(".main-canvas", "width", `100%`)
		requireDecl(".main-canvas", "padding", `12px 18px 24px`)
	}
	if body := cssBlockBody(css, ".main-content"); strings.Contains(body, "max-width: 720px") {
		t.Errorf(".main-content must not keep the competing 720px cap, got block %q", body)
	}
	for _, bp := range []string{"(max-width: 860px)", "(max-width: 640px)"} {
		if cssMediaBody(css, bp) == "" {
			t.Errorf("missing responsive breakpoint @media %s", bp)
		}
	}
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
	partitioned := renderToString(t, func(b *bytes.Buffer) error {
		return NewRenderer(false, "").RenderBoard(b, BoardData{Sidebar: sidebar})
	})
	for _, want := range []string{`class="sidebar-all-lines"`, `class="sidebar-filter"`, `placeholder="Filter lines…"`, `details.open=true`} {
		if !strings.Contains(partitioned, want) {
			t.Errorf("partitioned board sidebar missing %q", want)
		}
	}
	flatSidebar := sidebar
	flatSidebar.TopProjects, flatSidebar.OtherProjects = PartitionSidebarProjects(flat[:], "")
	flatSidebar.AdoptedProjects = flat
	unpartitioned := renderToString(t, func(b *bytes.Buffer) error {
		return NewRenderer(false, "").RenderBoard(b, BoardData{Sidebar: flatSidebar})
	})
	if strings.Contains(unpartitioned, `class="sidebar-all-lines"`) || strings.Contains(unpartitioned, `class="sidebar-filter"`) {
		t.Errorf("a <=10-line sidebar must stay flat without collapse/filter chrome")
	}

	for _, name := range []string{"board.html", "external.html", "ticket.html", "surveys.html", "outbox.html", "roadmap.html", "feedback.html"} {
		raw, err := embeddedFS.ReadFile("templates/" + name)
		if err != nil {
			t.Fatal(err)
		}
		src := string(raw)
		for _, want := range []string{".Sidebar.TopProjects", `.Sidebar.OtherProjects`, `class="sidebar-all-lines"`, `class="sidebar-filter"`} {
			if !strings.Contains(src, want) {
				t.Errorf("%s missing compact sidebar partition markup %q", name, want)
			}
		}
		if strings.Contains(src, `class="nav-name-stack"`) || strings.Contains(src, `<span class="nav-slug">{{.Slug}}</span>`) {
			t.Errorf("%s retains a two-line sidebar name/slug stack", name)
		}
	}
}

func TestHonestAbsenceFormattingHelpers(t *testing.T) {
	cases := []struct {
		name string
		got  string
		want string
	}{
		{"count measured zero", FormatCountOrAbsence(0, true), "0"},
		{"count unavailable zero", FormatCountOrAbsence(0, false), "no data"},
		{"count measured", FormatCountOrAbsence(7, true), "7"},
		{"optional measured zero is unset", FormatOptionalCount(0, true), "—"},
		{"optional unavailable is no data", FormatOptionalCount(0, false), "no data"},
		{"optional measured", FormatOptionalCount(3, true), "3"},
		{"optional text empty", FormatOptionalText(""), "—"},
		{"optional text blank", FormatOptionalText("   "), "—"},
		{"optional text value", FormatOptionalText(" acme "), "acme"},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestSidingsDenseTableAndConstantColumnOmission(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	row := BoardRow{
		DisplayID: "PODMAN-1",
		Ticket: model.Ticket{
			ID:        "PODMAN-1",
			Slug:      "rootless-net",
			Project:   "podman",
			Title:     "Rootless networking breaks",
			Kind:      "bug",
			Status:    "open",
			Priority:  "high",
			Reporter:  "project:tillr/agent",
			CreatedAt: now,
			UpdatedAt: now,
		},
	}
	unfiltered := renderToString(t, func(b *bytes.Buffer) error {
		return r.RenderExternal(b, ExternalData{
			Tickets:      []BoardRow{row},
			Summary:      model.ExternalSummary{SourceCount: 1, OpenCount: 1, TotalCount: 1},
			Sources:      []model.ProjectSummary{{Project: model.Project{Slug: "podman", Type: model.BoardTypeExternal}}},
			GitHubStatus: &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, UpstreamEnabled: true, Ready: true},
		})
	})
	for _, h := range []string{">ID<", ">SIDING<", ">STATE<", ">FRICTION / REPRO<", ">UPDATED<", ">REPORTER<"} {
		if !strings.Contains(unfiltered, h) {
			t.Errorf("unfiltered sidings missing dedicated header %q", h)
		}
	}
	for _, gone := range []string{">KIND<", ">PRIO<", ">REPLIES<"} {
		if strings.Contains(unfiltered, gone) {
			t.Errorf("dense sidings still has wide column %q", gone)
		}
	}
	for _, link := range []string{"Roadmap &amp; Docs", ">Outbox<", `class="dense-table sidings-table"`, "band-pair-wide", "table-legend"} {
		if !strings.Contains(unfiltered, link) {
			t.Errorf("unfiltered sidings missing %q", link)
		}
	}
	if body := unfiltered[strings.Index(unfiltered, "<body>"):]; strings.Contains(body, " · ") {
		t.Errorf("sidings must not render middle-dot metadata soup")
	}

	filtered := renderToString(t, func(b *bytes.Buffer) error {
		return r.RenderExternal(b, ExternalData{
			SelectedSource: "podman",
			Tickets:        []BoardRow{row},
			Summary:        model.ExternalSummary{SourceCount: 1, OpenCount: 1, TotalCount: 1},
		})
	})
	if strings.Contains(filtered, ">SIDING<") {
		t.Errorf("filtered sidings must omit the constant SIDING column")
	}
	if !strings.Contains(filtered, "podman") || !strings.Contains(filtered, "<h2>podman") {
		t.Errorf("filtered sidings must promote podman into the heading")
	}
	if !strings.Contains(filtered, ">FRICTION / REPRO<") {
		t.Errorf("filtered sidings should keep the single-fact FRICTION / REPRO header")
	}
	if strings.Contains(filtered, `class="dispatch-flags"`) {
		t.Errorf("ordinary siding rows must not render an empty dispatch-flags cluster")
	}
	withReply := row
	withReply.CommentCount = 2
	replied := renderToString(t, func(b *bytes.Buffer) error {
		return r.RenderExternal(b, ExternalData{Tickets: []BoardRow{withReply}})
	})
	if !strings.Contains(replied, `class="reply-pill"`) || !strings.Contains(replied, "2 replies") {
		t.Errorf("sidings replies must render inline in the friction cell: %s", replied)
	}

	unavailable := renderToString(t, func(b *bytes.Buffer) error {
		return r.RenderExternal(b, ExternalData{SummaryUnavailable: true, SourcesUnavailable: true})
	})
	if !strings.Contains(unavailable, "no data") {
		t.Errorf("unavailable ExternalSummary must render no data")
	}
}

func TestBoardDenseLayoutAndDeletionPass(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Now().UTC()
	tk := model.Ticket{ID: "PROJ-1", Project: "proj", Kind: "bug", Title: "Crash", Status: "open", Priority: "high", Severity: "major", Reporter: "project:proj/agent", CreatedAt: now, UpdatedAt: now}
	cleared := model.Ticket{ID: "PROJ-2", Project: "proj", Kind: "task", Title: "Done", Status: "resolved", Priority: "normal", Reporter: "project:proj/agent", CreatedAt: now, UpdatedAt: now}
	render := func(d BoardData) string {
		t.Helper()
		var buf bytes.Buffer
		if err := r.RenderBoard(&buf, d); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}

	filtered := render(BoardData{SelectedProj: "proj", SelectedStatus: "active", Tickets: []BoardRow{{Ticket: tk, DisplayID: "PROJ-1"}}, RecentlyCleared: []BoardRow{{Ticket: cleared, DisplayID: "PROJ-2"}}, FiledByTickets: []BoardRow{{Ticket: tk, DisplayID: "PROJ-1"}}, SelectedDetail: &ProjectNavItem{Slug: "proj", DisplayName: "proj"}})
	for _, want := range []string{
		`class="dense-table dispatch-table"`,
		`<th class="id-col">ID</th>`,
		`<th class="state-col">STATE</th>`,
		`<th class="dispatch-col">DISPATCH</th>`,
		`<th class="num-col updated-col">CLEARED</th>`,
		`<th class="line-col">TARGET LINE</th>`,
		`<section class="board">`,
		`class="table-legend"`,
		`<tr class="dispatch-row`,
	} {
		if !strings.Contains(filtered, want) {
			t.Errorf("dense board missing %q", want)
		}
	}
	for _, gone := range []string{"ID / LINE", "STATUS / META", "ID / TARGET", "showing 1 of", "ACTIVITY", ">KIND<", ">PRIO<", ">REPLIES<"} {
		if strings.Contains(filtered, gone) {
			t.Errorf("dense board still renders %q", gone)
		}
	}
	if strings.Contains(filtered, `<th class="line-col">LINE</th>`) {
		t.Errorf("LINE column must be omitted when filtered to a single line")
	}
	if !strings.Contains(filtered, `class="dispatch-flags"`) {
		t.Errorf("rows with a severity must render dispatch flags")
	}
	plain := tk
	plain.Severity = ""
	ordinary := render(BoardData{SelectedStatus: "active", Tickets: []BoardRow{{Ticket: plain, DisplayID: "PROJ-1"}}})
	if strings.Contains(ordinary, `class="dispatch-flags"`) || strings.Contains(ordinary, `class="reply-pill"`) {
		t.Errorf("ordinary rows must not reserve space for empty flags or replies")
	}
	withReply := render(BoardData{SelectedStatus: "active", Tickets: []BoardRow{{Ticket: plain, DisplayID: "PROJ-1", CommentCount: 3}}})
	if !strings.Contains(withReply, `class="reply-pill" title="3 replies"`) {
		t.Errorf("reply counts must render as an inline speech bubble in the dispatch title cell")
	}

	unfiltered := render(BoardData{SelectedStatus: "active", Tickets: []BoardRow{{Ticket: tk, DisplayID: "PROJ-1"}}})
	if !strings.Contains(unfiltered, `<th class="line-col">LINE</th>`) {
		t.Errorf("unfiltered board must show the LINE column")
	}
	start := strings.Index(unfiltered, `<section class="board">`)
	end := strings.Index(unfiltered[start:], "</table>")
	if start < 0 || end < 0 {
		t.Fatal("dispatch table missing from unfiltered board")
	}
	if table := unfiltered[start : start+end]; strings.Contains(table, " · ") {
		t.Errorf("dispatch rows must not render middle-dot metadata soup")
	}
}

func TestSurveysRoadmapFeedbackDenseTables(t *testing.T) {
	r := NewRenderer(false, "")

	var sv bytes.Buffer
	if err := r.RenderSurveys(&sv, SurveysData{
		Sidebar:        SidebarData{SurveysActive: true},
		SelectedStatus: "all",
		Surveys: []SurveyListItem{{
			Ticket:    model.Ticket{ID: "GOLD-9", Project: "goldfish", Title: "Empty", Status: "in_progress"},
			DisplayID: "GOLD-9-empty",
			Progress:  BuildSurveyProgress(nil),
		}},
	}); err != nil {
		t.Fatalf("RenderSurveys: %v", err)
	}
	for _, want := range []string{`surveys-table`, `<th class="num-col">RESP</th>`, `no data`} {
		if !strings.Contains(sv.String(), want) {
			t.Errorf("surveys.html missing %q", want)
		}
	}
	if strings.Contains(sv.String(), "responded · ") {
		t.Errorf("surveys.html still renders responded · acked · pending prose soup")
	}

	var rm bytes.Buffer
	if err := r.RenderRoadmap(&rm, RoadmapData{
		Sidebar: SidebarData{SelectedProj: "zeta"},
		Sections: []RoadmapSection{{
			Slug: "zeta", DisplayName: "Zeta",
			Entries: []RoadmapEntryView{{Title: "Zed entry", RepoKey: "z", Visibility: "public"}},
			Docs:    []RoadmapDocView{{RepoPath: "docs/z.md", Title: "Zed doc", Visibility: "public"}},
		}},
	}); err != nil {
		t.Fatalf("RenderRoadmap: %v", err)
	}
	rmHTML := rm.String()
	for _, want := range []string{`id="theme-toggle"`, `class="nav-item`, `band-pair-wide`, `roadmap-entries-table`, `roadmap-docs-table`, `Zed entry`, `Zed doc`, `SNAPSHOT`, `VERIFICATION`, `PUBLISHED`} {
		if !strings.Contains(rmHTML, want) {
			t.Errorf("roadmap.html missing %q", want)
		}
	}
	if strings.Contains(rmHTML, "alpha") {
		t.Errorf("roadmap.html hardcodes the alpha slug")
	}

	var rmEmpty bytes.Buffer
	if err := r.RenderRoadmap(&rmEmpty, RoadmapData{
		Sections: []RoadmapSection{{Slug: "quasar", DisplayName: "Quasar"}},
	}); err != nil {
		t.Fatalf("RenderRoadmap(empty): %v", err)
	}
	if emptyHTML := rmEmpty.String(); !strings.Contains(emptyHTML, `flapboard projects show quasar`) {
		t.Errorf("roadmap empty state did not render the section slug: %s", emptyHTML)
	}

	var fb bytes.Buffer
	if err := r.RenderFeedback(&fb, FeedbackData{TargetRepo: "owner/repo", FeedbackProject: "flapboard-feedback", AllowSelfFeedback: true}); err != nil {
		t.Fatalf("RenderFeedback: %v", err)
	}
	fbHTML := fb.String()
	for _, want := range []string{`main-canvas`, `band-pair-wide`, `feedback-status-table`, `<th>CHECK</th>`, `Target Repo`, `Local Siding`, `Self-Feedback`} {
		if !strings.Contains(fbHTML, want) {
			t.Errorf("feedback.html missing %q", want)
		}
	}
	for _, banned := range []string{"← Concourse", `>Sidings</a>`, `class="upstream-disclosure-sep"`, `&middot;`} {
		if strings.Contains(fbHTML, banned) {
			t.Errorf("feedback.html still has deleted disclosure or duplicate navigation markup %q", banned)
		}
	}
	for _, want := range []string{`Host gh CLI`, `GitHub Auth`, `Upstream Opt-In`, `Re-check`, `no data`} {
		if !strings.Contains(fbHTML, want) {
			t.Errorf("feedback.html Delivery Status missing %q", want)
		}
	}
	var fbGH bytes.Buffer
	if err := NewRenderer(false, "", WithReadOnly(true)).RenderFeedback(&fbGH, FeedbackData{TargetRepo: "owner/repo", FeedbackProject: "flapboard-feedback", AllowSelfFeedback: true, GitHubStatus: &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, GHUser: "octo"}}); err != nil {
		t.Fatalf("RenderFeedback(gh): %v", err)
	}
	for _, want := range []string{`@octo`, `flapboard github enable`, `github-recheck-btn`} {
		if !strings.Contains(fbGH.String(), want) {
			t.Errorf("feedback.html upstream row missing %q", want)
		}
	}
	var fbNoUser bytes.Buffer
	if err := r.RenderFeedback(&fbNoUser, FeedbackData{
		TargetRepo: "owner/repo", FeedbackProject: "flapboard-feedback", AllowSelfFeedback: true,
		GitHubStatus: &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true},
	}); err != nil {
		t.Fatalf("RenderFeedback(no user): %v", err)
	}
	if noUserHTML := fbNoUser.String(); !strings.Contains(noUserHTML, `<td>GitHub Auth</td><td><span class="val-nodata">no data</span></td>`) {
		t.Errorf("feedback.html authenticated GitHub without a username must render no data")
	}
	var fbEnable bytes.Buffer
	if err := r.RenderFeedback(&fbEnable, FeedbackData{
		TargetRepo: "owner/repo", FeedbackProject: "flapboard-feedback", AllowSelfFeedback: true,
		GitHubStatus: &githubsync.GitHubStatus{GHInstalled: true, GHAuthenticated: true, GHUser: "octo"},
	}); err != nil {
		t.Fatalf("RenderFeedback(enable): %v", err)
	}
	if enableHTML := fbEnable.String(); !strings.Contains(enableHTML, `action="/ui/github/enable"`) {
		t.Errorf("feedback.html dropped the authenticated upstream enable form: %s", enableHTML)
	} else if statusAt, composerAt := strings.Index(enableHTML, `feedback-status-card`), strings.Index(enableHTML, `feedback-form`); statusAt < composerAt {
		t.Errorf("feedback.html placed Delivery Status before the composer")
	}
	fbOff := bytes.Buffer{}
	if err := r.RenderFeedback(&fbOff, FeedbackData{TargetRepo: "owner/repo", FeedbackProject: "flapboard-feedback", AllowSelfFeedback: false}); err != nil {
		t.Fatalf("RenderFeedback(off): %v", err)
	}
	if strings.Contains(fbOff.String(), `id="feedback-github-fallback"`) {
		t.Errorf("feedback.html reuses duplicate feedback-github-fallback ID")
	}
}

func TestStyleCSS_BarInlineColumnsDoNotEllipsize(t *testing.T) {
	cssBytes, err := os.ReadFile("static/style.css")
	if err != nil {
		t.Fatalf("read static/style.css: %v", err)
	}
	css := string(cssBytes)
	for _, want := range []string{
		".health-table .trend-col { width: 96px; text-overflow: clip; }",
		".surveys-table .progress-col { width: 96px; text-overflow: clip; }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css missing %q (inline bars in dense-table cells would render clipped ellipsis dots)", want)
		}
	}
}

func TestStyleCSS_OperatePass2LayoutInvariants(t *testing.T) {
	cssBytes, err := os.ReadFile("static/style.css")
	if err != nil {
		t.Fatalf("read static/style.css: %v", err)
	}
	css := string(cssBytes)
	for _, want := range []string{
		".gate-summary-table .num-col { width: 76px; white-space: nowrap; }",
		".gate-summary-table .jump-col { width: 68px; white-space: nowrap; }",
		".safety-table td:nth-child(3) { white-space: normal; overflow: visible; }",
		".feedback-status-table td:last-child { white-space: normal; overflow-wrap: anywhere; }",
		".dispatch-table .dispatch-cell .title-text {",
		".controls-bar .search-form {",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css missing %q", want)
		}
	}
}

// TestTicketDependencyGraphDiagram renders the ticket page diagram from policy-filtered graph
// facts: isolated, shared, declined, partial, and stale reads (TG-10).
func TestTicketDependencyGraphDiagram(t *testing.T) {
	r := NewRenderer(false, "")
	root := model.Ticket{ID: "TG-2", Slug: "root", Project: "app", Title: "Root work", Status: "in_progress"}
	render := func(g *model.TicketGraph, unavailable bool, cursor string) string {
		var buf bytes.Buffer
		if err := r.RenderTicketDetail(&buf, root, nil, nil, nil, TicketRenderOptions{Graph: g, GraphUnavailable: unavailable, GraphCursor: cursor}); err != nil {
			t.Fatalf("RenderTicketDetail: %v", err)
		}
		return buf.String()
	}

	// Isolated ticket: complete and empty, not partial.
	iso := &model.TicketGraph{RootID: "TG-2", Scope: "visible_only", Complete: true, Nodes: []model.GraphNode{{ID: "TG-2", DisplayID: "TG-2", Project: "app", Title: "Root work", Status: "in_progress", IsRoot: true}}, Pagination: model.GraphPagination{Direction: "both", Limit: 100}}
	html := render(iso, false, "")
	if !strings.Contains(html, "No visible prerequisites or dependents") || !strings.Contains(html, "Complete view of visible links") {
		t.Errorf("isolated graph missing empty complete state")
	}
	if strings.Contains(html, "Partial view") {
		t.Errorf("isolated complete graph reported partial")
	}

	// Shared prerequisite once, declined deep path, attribution, active work, request, partial page.
	shared := &model.TicketGraph{
		RootID: "TG-2", Scope: "visible_only", Complete: false, IncompleteReasons: []string{"paginated"},
		Nodes: []model.GraphNode{
			{ID: "TG-1", DisplayID: "TG-1", Project: "lib", Title: "Shared base", Status: "open", Fulfillment: "outstanding", Request: map[string]any{"type": "decision"}},
			{ID: "TG-2", DisplayID: "TG-2", Project: "app", Title: "Root work", Status: "in_progress", IsRoot: true},
			{ID: "TG-3", DisplayID: "TG-3", Project: "app", Title: "Dependent", Status: "open", Fulfillment: "outstanding"},
		},
		Edges: []model.GraphEdge{
			{From: "TG-1", To: "TG-2", Attribution: model.GraphAttribution{State: "recorded", Actor: "agent", Project: "app"}},
			{From: "TG-2", To: "TG-3", Attribution: model.GraphAttribution{State: "unknown"}},
			{From: "TG-1", To: "TG-3", Attribution: model.GraphAttribution{State: "withheld"}},
		},
		DeclinedPrerequisites: []model.GraphDeclinedPrerequisite{{ID: "TG-9", Depth: 2}},
		Pagination:            model.GraphPagination{Direction: "both", Limit: 2, HasMore: true, NextCursor: "TG-3"},
	}
	html = render(shared, false, "")
	if strings.Count(html, `href="/tickets/TG-1"`) != 1 {
		t.Errorf("shared prerequisite not shown exactly once")
	}
	for _, want := range []string{
		"Partial view of visible links",
		"Attribution: recorded by agent in app",
		"HUMAN REQUEST",
		"ACTIVE",
		"DECLINED",
		"depth 2",
		`href="?graph_cursor=TG-3#dependency-graph"`,
		"TG-1 blocks TG-3 (withheld)",
		"Attribution: recorded by agent in app",
		`aria-current="true"`,
		"owner @lib",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("diagram missing %q", want)
		}
	}

	// Stale: a failed read keeps the ticket context, does not claim an empty plan, and offers refresh.
	stale := render(nil, true, "TG-3")
	if !strings.Contains(stale, "Stale: the dependency graph could not be read") || !strings.Contains(stale, `href="?graph_cursor=TG-3#dependency-graph"`) {
		t.Errorf("stale graph missing stale message or refresh")
	}
	if strings.Contains(stale, "No visible prerequisites or dependents") {
		t.Errorf("failed read reported an empty plan")
	}
	if !strings.Contains(stale, "Root work") {
		t.Errorf("failed read dropped the ticket context")
	}

	// Retained stale view: the client keeps the last diagram when a refresh read fails.
	if !strings.Contains(stale, `<script>`) || !strings.Contains(stale, "graph-retained") {
		t.Errorf("diagram lacks the client-side retained-stale handler")
	}

	// Selected ticket keeps its request and declined facts, like neighbour rows.
	rootFlags := &model.TicketGraph{
		RootID: "TG-2", Scope: "visible_only", Complete: true,
		Nodes:      []model.GraphNode{{ID: "TG-2", DisplayID: "TG-2", Project: "app", Title: "Root work", Status: "open", Fulfillment: model.FulfillmentDeclined, Request: map[string]any{"type": "decision"}, IsRoot: true}},
		Pagination: model.GraphPagination{Direction: "both", Limit: 100},
	}
	html = render(rootFlags, false, "")
	if !strings.Contains(html, "HUMAN REQUEST") || !strings.Contains(html, "DECLINED") {
		t.Errorf("selected ticket dropped request or declined marker")
	}

	// Continuation page: the cursor page renders its own rows and a link to the next page.
	page2 := &model.TicketGraph{
		RootID: "TG-2", Scope: "visible_only", Complete: false, IncompleteReasons: []string{"paginated"},
		Nodes: []model.GraphNode{
			{ID: "TG-2", DisplayID: "TG-2", Project: "app", Title: "Root work", Status: "in_progress", IsRoot: true},
			{ID: "TG-5", DisplayID: "TG-5", Project: "app", Title: "Later dependent", Status: "open", Fulfillment: "outstanding"},
		},
		Edges:      []model.GraphEdge{{From: "TG-2", To: "TG-5", Attribution: model.GraphAttribution{State: "unknown"}}},
		Pagination: model.GraphPagination{Direction: "both", Limit: 1, HasMore: true, NextCursor: "TG-5"},
	}
	html = render(page2, false, "TG-4")
	if !strings.Contains(html, "Later dependent") || strings.Contains(html, `href="/tickets/TG-1"`) {
		t.Errorf("continuation page did not render only its own rows")
	}
	if !strings.Contains(html, `href="?graph_cursor=TG-5#dependency-graph"`) {
		t.Errorf("continuation page missing next link")
	}
}

// TestTicketDependencyGraphOncePerTicket: a shared or legacy-cycle ticket renders once, and a
// declined ticket already shown in a group is not repeated under "Declined paths".
func TestTicketDependencyGraphOncePerTicket(t *testing.T) {
	r := NewRenderer(false, "")
	root := model.Ticket{ID: "TG-2", Slug: "root", Project: "app", Title: "Root work", Status: "in_progress"}
	g := &model.TicketGraph{
		RootID: "TG-2", Scope: "visible_only", Complete: true,
		Nodes: []model.GraphNode{
			{ID: "TG-1", DisplayID: "TG-1", Project: "lib", Title: "Declined base", Status: "wontfix", Fulfillment: model.FulfillmentDeclined},
			{ID: "TG-3", DisplayID: "TG-3", Project: "app", Title: "Cyclic", Status: "open", Fulfillment: "outstanding"},
			{ID: "TG-2", DisplayID: "TG-2", Project: "app", Title: "Root work", Status: "in_progress", IsRoot: true},
		},
		Edges: []model.GraphEdge{
			{From: "TG-1", To: "TG-2", Attribution: model.GraphAttribution{State: "recorded", Actor: "agent", Project: "app"}},
			{From: "TG-3", To: "TG-2", Attribution: model.GraphAttribution{State: "unknown"}},
			{From: "TG-2", To: "TG-3", Attribution: model.GraphAttribution{State: "unknown"}},
		},
		DeclinedPrerequisites: []model.GraphDeclinedPrerequisite{{ID: "TG-1", Depth: 1}, {ID: "TG-9", Depth: 2}},
		Pagination:            model.GraphPagination{Direction: "both", Limit: 100},
	}
	var buf bytes.Buffer
	if err := r.RenderTicketDetail(&buf, root, nil, nil, nil, TicketRenderOptions{Graph: g}); err != nil {
		t.Fatalf("RenderTicketDetail: %v", err)
	}
	html := buf.String()
	for _, id := range []string{"TG-1", "TG-3"} {
		if n := strings.Count(html, `href="/tickets/`+id+`" class="code-col"`); n != 1 {
			t.Errorf("%s rendered %d times, want once", id, n)
		}
	}
	if !strings.Contains(html, "ALSO A DEPENDENT") {
		t.Errorf("legacy cycle not flagged on the single entry")
	}
	if !strings.Contains(html, `href="/tickets/TG-9"`) || strings.Contains(html, `aria-label="Declined prerequisites"><li class="graph-item graph-declined"><a href="/tickets/TG-1"`) {
		t.Errorf("declined paths should list only deep declined tickets, not those already shown")
	}
}

// TestTicketDependencyGraphOneLevelExpansion: a neighbour expands one level in place, the selected
// ticket stays marked, a failed expansion reads as stale (not empty), and focus is moved after swaps.
func TestTicketDependencyGraphOneLevelExpansion(t *testing.T) {
	r := NewRenderer(false, "")
	root := model.Ticket{ID: "TG-2", Slug: "root", Project: "app", Title: "Root work", Status: "in_progress"}
	g := &model.TicketGraph{
		RootID: "TG-2", Scope: "visible_only", Complete: true,
		Nodes: []model.GraphNode{
			{ID: "TG-1", DisplayID: "TG-1", Project: "lib", Title: "Base", Status: "open", Fulfillment: "outstanding"},
			{ID: "TG-2", DisplayID: "TG-2", Project: "app", Title: "Root work", Status: "in_progress", IsRoot: true},
		},
		Edges:      []model.GraphEdge{{From: "TG-1", To: "TG-2", Attribution: model.GraphAttribution{State: "unknown"}}},
		Pagination: model.GraphPagination{Direction: "both", Limit: 100},
	}
	exp := &model.TicketGraph{
		RootID: "TG-1", Scope: "visible_only", Complete: false, IncompleteReasons: []string{"paginated"},
		Nodes: []model.GraphNode{
			{ID: "TG-0", DisplayID: "TG-0", Project: "core", Title: "Deeper base", Status: "open", Fulfillment: "outstanding"},
			{ID: "TG-1", DisplayID: "TG-1", Project: "lib", Title: "Base", Status: "open", IsRoot: true},
			{ID: "TG-2", DisplayID: "TG-2", Project: "app", Title: "Root work", Status: "in_progress"},
		},
		Edges: []model.GraphEdge{
			{From: "TG-0", To: "TG-1", Attribution: model.GraphAttribution{State: "unknown"}},
			{From: "TG-1", To: "TG-2", Attribution: model.GraphAttribution{State: "unknown"}},
		},
		Pagination: model.GraphPagination{Direction: "both", Limit: 100},
	}
	render := func(opts TicketRenderOptions) string {
		opts.Graph = g
		var buf bytes.Buffer
		if err := r.RenderTicketDetail(&buf, root, nil, nil, nil, opts); err != nil {
			t.Fatalf("RenderTicketDetail: %v", err)
		}
		return buf.String()
	}

	collapsed := render(TicketRenderOptions{})
	if !strings.Contains(collapsed, `href="?graph_expand=TG-1#dependency-graph"`) || strings.Contains(collapsed, "TG-0") {
		t.Errorf("collapsed diagram should offer a one-level expand link and hide the deeper ticket")
	}

	expanded := render(TicketRenderOptions{GraphExpand: "TG-1", GraphExpansion: exp})
	for _, want := range []string{`aria-expanded="true"`, `aria-label="Links of TG-1"`, "TG-0", "prerequisite of TG-1", `aria-current="true"`, "SELECTED", `href="#dependency-graph"`} {
		if !strings.Contains(expanded, want) {
			t.Errorf("expanded diagram missing %q", want)
		}
	}
	if n := strings.Count(expanded, `href="/tickets/TG-2"`); n != 1 {
		t.Errorf("selected ticket rendered %d times in the expanded diagram, want 1", n)
	}
	if !strings.Contains(expanded, "Partial links of TG-1") {
		t.Errorf("partial expansion not labelled partial")
	}

	stale := render(TicketRenderOptions{GraphExpand: "TG-1", GraphExpandUnavailable: true})
	if !strings.Contains(stale, "links of TG-1 could not be read") || strings.Contains(stale, "No further visible links") {
		t.Errorf("failed expansion must read as stale, not as an empty plan")
	}

	// Focus moves to the new section heading after a swap; a failed read keeps focus on the control.
	if !strings.Contains(collapsed, "h.focus()") || !strings.Contains(collapsed, "a.focus()") {
		t.Errorf("graph script lacks focus management for swaps and failed reads")
	}
	if !strings.Contains(collapsed, `id="dependency-graph-h" tabindex="-1"`) {
		t.Errorf("section heading is not a focus target")
	}

	// Pagination clears graph_expand so advancing to the next page works while a row is expanded,
	// and expanding a neighbour keeps links to tickets already shown without duplicating their card.
	gPage := &model.TicketGraph{
		RootID:   "TG-2",
		Complete: true,
		Pagination: model.GraphPagination{
			HasMore:    true,
			NextCursor: "cur2",
		},
		Nodes: []model.GraphNode{
			{ID: "TG-2", DisplayID: "TG-2", Title: "Current", Project: "alpha", Status: "open", IsRoot: true},
			{ID: "TG-1", DisplayID: "TG-1", Title: "Prereq A", Project: "alpha", Status: "open"},
			{ID: "TG-3", DisplayID: "TG-3", Title: "Prereq B", Project: "alpha", Status: "open"},
		},
		Edges: []model.GraphEdge{
			{From: "TG-1", To: "TG-2", Attribution: model.GraphAttribution{State: "recorded", Actor: "alice"}},
			{From: "TG-3", To: "TG-2", Attribution: model.GraphAttribution{State: "recorded", Actor: "alice"}},
		},
	}
	expShared := &model.TicketGraph{
		RootID:   "TG-1",
		Complete: true,
		Nodes: []model.GraphNode{
			{ID: "TG-1", DisplayID: "TG-1", Title: "Prereq A", Project: "alpha", Status: "open", IsRoot: true},
			{ID: "TG-3", DisplayID: "TG-3", Title: "Prereq B", Project: "alpha", Status: "open"},
		},
		Edges: []model.GraphEdge{
			{From: "TG-3", To: "TG-1", Attribution: model.GraphAttribution{State: "recorded", Actor: "bob"}},
		},
	}
	var sharedBuf bytes.Buffer
	if err := r.RenderTicketDetail(&sharedBuf, root, nil, nil, nil, TicketRenderOptions{Graph: gPage, GraphExpand: "TG-1", GraphExpansion: expShared}); err != nil {
		t.Fatalf("RenderTicketDetail shared: %v", err)
	}
	sharedHTML := sharedBuf.String()
	if !strings.Contains(sharedHTML, `href="?graph_cursor=cur2#dependency-graph"`) {
		t.Errorf("next-page link should clear graph_expand: %s", sharedHTML)
	}
	if !strings.Contains(sharedHTML, "TG-3 is prerequisite of TG-1 (recorded by bob)") {
		t.Errorf("expanded row dropped link to already-shown ticket TG-3")
	}
	if strings.Contains(sharedHTML, "No further visible links") {
		t.Errorf("expanded row falsely claimed no further visible links")
	}
	if n := strings.Count(sharedHTML, `href="/tickets/TG-3"`); n != 1 {
		t.Errorf("already-shown ticket TG-3 rendered %d times, want 1", n)
	}
}

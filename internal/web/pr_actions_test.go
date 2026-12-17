package web

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func prTestTicket(now time.Time, headSHA string) model.Ticket {
	return model.Ticket{
		ID: "PROJ-9", Slug: "pr-nine", Project: "proj", Kind: "pr", Title: "Review me", Status: "open", Priority: "normal",
		Reporter:    "github-sync",
		Context:     map[string]string{"ci_status": "success"},
		SourceRef:   "o/r#9",
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#9", Kind: "pr", URL: "https://github.com/o/r/pull/9", HeadSHA: headSHA, Direction: model.PRDirectionReviewRequested},
		CreatedAt:   now, UpdatedAt: now,
	}
}

func TestOutboxRendersPRActionCardsWithStaleNotice(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Now().UTC()
	cur := strings.Repeat("a", 40)
	tk := prTestTicket(now, cur)
	fresh := NewPRActionCard(model.PRAction{ID: "PRA-1", TicketID: tk.ID, Type: model.PRActionReview, HeadSHA: cur, Status: model.PRActionPendingApproval}, tk)
	stale := NewPRActionCard(model.PRAction{ID: "PRA-2", TicketID: tk.ID, Type: model.PRActionMerge, HeadSHA: strings.Repeat("b", 40), Status: model.PRActionPendingApproval}, tk)
	if stale.Stale != true || fresh.Stale {
		t.Fatalf("stale detection wrong: fresh=%v stale=%v", fresh.Stale, stale.Stale)
	}

	var buf bytes.Buffer
	if err := r.RenderOutbox(&buf, OutboxData{PRActions: []PRActionCard{fresh, stale}, TotalPending: 2, HumanAuthenticated: true}); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		"PR Actions (2)",
		`id="pr-action-PRA-1"`,
		"pr-stale-notice",
		`action="/ui/outbox/pr-actions/PRA-1/approve"`,
		`action="/ui/outbox/pr-actions/PRA-2/reject"`,
		">aaaaaaa<",
		"review_requested",
		"CI success",
		"source_ref",
		"o/r#9",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("outbox HTML missing %q", want)
		}
	}
	if strings.Count(html, "pr-stale-notice") != 1 {
		t.Errorf("expected exactly one stale notice, got %d", strings.Count(html, "pr-stale-notice"))
	}
}

func TestTicketAndBoardRenderPRMetadata(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Now().UTC()
	cur := strings.Repeat("c", 40)
	tk := prTestTicket(now, cur)
	card := NewPRActionCard(model.PRAction{ID: "PRA-3", TicketID: tk.ID, Type: model.PRActionReview, HeadSHA: cur, Status: model.PRActionPendingApproval}, tk)

	var buf bytes.Buffer
	if err := r.RenderTicketDetail(&buf, tk, nil, nil, nil, TicketRenderOptions{PRActions: []PRActionCard{card}}); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{"PR actions (1)", `action="/ui/outbox/pr-actions/PRA-3/approve"`, "ccccccc", "review_requested", "CI success", "source_ref"} {
		if !strings.Contains(html, want) {
			t.Errorf("ticket HTML missing %q", want)
		}
	}

	buf.Reset()
	if err := r.RenderBoard(&buf, BoardData{SelectedProj: "proj", Tickets: []BoardRow{{Ticket: tk, DisplayID: "PROJ-9"}}}); err != nil {
		t.Fatal(err)
	}
	board := buf.String()
	for _, want := range []string{"review_requested", "ccccccc", "CI success", "source_ref", "o/r#9"} {
		if !strings.Contains(board, want) {
			t.Errorf("board HTML missing %q", want)
		}
	}
}

func TestTicketCreatePRSeparatesBranchAndTitleMetadata(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Now().UTC()
	tk := prTestTicket(now, "")
	card := NewPRActionCard(model.PRAction{
		ID: "PRA-CREATE", TicketID: tk.ID, Type: model.PRActionCreatePR,
		Status: model.PRActionPendingApproval, Repo: "o/r", HeadBranch: "feature/dense-ui", BaseBranch: "main", Title: "Dense UI overhaul",
	}, tk)

	var buf bytes.Buffer
	if err := r.RenderTicketDetail(&buf, tk, nil, nil, nil, TicketRenderOptions{PRActions: []PRActionCard{card}}); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		`<span class="pr-action-meta-label">BRANCHES</span>`,
		`<span><code>o/r</code> feature/dense-ui → main</span>`,
		`<span class="pr-action-meta-label">TITLE</span><span>Dense UI overhaul</span>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("ticket PR action missing %q", want)
		}
	}
	if strings.Contains(html, "main · Dense UI overhaul") {
		t.Error("PR action must not combine title with branch metadata using a middle dot")
	}
}

func TestTicketRendersInlineCommentSourceRef(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Now().UTC()
	tk := prTestTicket(now, strings.Repeat("c", 40))
	c := model.Comment{ID: "c1", TicketID: tk.ID, Author: "reviewer", Body: "rename this", CreatedAt: now, SourceRef: "pkg/x.go:42"}

	var buf bytes.Buffer
	if err := r.RenderTicketDetail(&buf, tk, []model.Comment{c}, nil, nil, TicketRenderOptions{}); err != nil {
		t.Fatal(err)
	}
	if html := buf.String(); !strings.Contains(html, "pkg/x.go:42") {
		t.Errorf("ticket HTML missing inline comment source_ref pkg/x.go:42")
	}
}

func TestPRActionCardsRenderEditStaleDismissAndMetadata(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Now().UTC()
	cur := strings.Repeat("a", 40)
	tk := prTestTicket(now, cur)
	edit := NewPRActionCard(model.PRAction{ID: "PRA-4", TicketID: tk.ID, Type: model.PRActionReview, HeadSHA: cur,
		ReviewEvent: "REQUEST_CHANGES", Body: "nit", Status: model.PRActionPendingApproval, CreatedBy: "agent-7"}, tk)
	merge := NewPRActionCard(model.PRAction{ID: "PRA-5", TicketID: tk.ID, Type: model.PRActionMerge, HeadSHA: cur,
		MergeMethod: "squash", Status: model.PRActionStale}, tk)
	// Stale status (already staled by a head move): dismiss only, no approve.
	stale := merge
	stale.Stale = true

	var buf bytes.Buffer
	if err := r.RenderOutbox(&buf, OutboxData{PRActions: []PRActionCard{edit, stale}, TotalPending: 2, HumanAuthenticated: true}); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		"outbox-edit-details", `name="body"`, "Approve edited body",
		"REQUEST_CHANGES", "squash", "PROJ-9", "proposed by <strong>agent-7</strong>",
		`action="/ui/outbox/pr-actions/PRA-5/reject"`, "Dismiss Stale Action",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("outbox HTML missing %q", want)
		}
	}
	if strings.Contains(html, `action="/ui/outbox/pr-actions/PRA-5/approve"`) {
		t.Error("stale action must not render an approve form")
	}
}

func TestTicketOmitsEmptyPRMetaRow(t *testing.T) {
	r := NewRenderer(false, "")
	tk := model.Ticket{ID: "PROJ-10", Slug: "plain", Project: "proj", Kind: "bug", Title: "Plain", Status: "open",
		Priority: "normal", Reporter: "alice", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#1", Kind: "issue", URL: "https://github.com/o/r/issues/1"}}
	var buf bytes.Buffer
	if err := r.RenderTicketDetail(&buf, tk, nil, nil, nil, TicketRenderOptions{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), `class="pr-meta-row"`) {
		t.Error("non-PR ticket with no PR metadata must not render an empty pr-meta-row")
	}
}

func TestNewPRActionCardTerminalActionsNeverStale(t *testing.T) {
	now := time.Now()
	tk := prTestTicket(now, strings.Repeat("e", 40))
	for _, status := range []string{model.PRActionPublished, model.PRActionRejected, model.PRActionFailed} {
		c := NewPRActionCard(model.PRAction{ID: "PA-1", Type: "reply", Status: status, HeadSHA: strings.Repeat("d", 40)}, tk)
		if c.Stale || c.Pending {
			t.Fatalf("status %s: card = %+v, want neither stale nor pending", status, c)
		}
	}
	c := NewPRActionCard(model.PRAction{ID: "PA-2", Type: "reply", Status: model.PRActionPendingApproval, HeadSHA: strings.Repeat("d", 40)}, tk)
	if !c.Stale || c.Pending {
		t.Fatalf("pending action on moved head: card = %+v, want stale and not pending", c)
	}
}

package web

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestTicketRendersGitHubBadgeAndInternalVsPublicComments(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Now().UTC()
	tk := model.Ticket{
		ID: "PROJ-1", Slug: "s", Project: "proj", Kind: "pr", Title: "Add thing", Status: "open", Priority: "normal",
		Reporter:    "github-sync",
		Context:     map[string]string{"author": "alice"},
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#43", Kind: "pr", URL: "https://github.com/o/r/pull/43"},
		CreatedAt:   now, UpdatedAt: now,
	}
	comments := []model.Comment{
		{ID: "c1", TicketID: "PROJ-1", Author: "github:alice", Body: "public words", CreatedAt: now,
			Visibility: "public", ExternalState: "published", ExternalID: "1"},
		{ID: "c2", TicketID: "PROJ-1", Author: "project:proj/agent", Body: "private triage", CreatedAt: now},
	}
	var buf bytes.Buffer
	if err := r.RenderTicket(&buf, tk, comments, nil, nil); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		"GITHUB PR #43",
		`href="https://github.com/o/r/pull/43"`,
		`href="https://github.com/alice"`,
		"@alice",
		"gh-icon",
		"Internal note",
		"comment-internal",
		"comment-public",
		"Public</span><span class=\"ext-pill ext-pill-state\"",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("ticket HTML missing %q", want)
		}
	}
	if strings.Count(html, "Internal note</span>") != 1 {
		t.Errorf("expected exactly one internal badge, html has %d", strings.Count(html, "Internal note</span>"))
	}

	// Local tickets get no badges or visibility styling on comments.
	local := model.Ticket{ID: "PROJ-2", Slug: "l", Project: "proj", Kind: "bug", Title: "Local", Status: "open", Priority: "normal", CreatedAt: now, UpdatedAt: now}
	buf.Reset()
	if err := r.RenderTicket(&buf, local, []model.Comment{{ID: "c1", TicketID: "PROJ-2", Author: "a", Body: "x", CreatedAt: now}}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "Internal note</span>") || strings.Contains(buf.String(), `class="comment comment-`) || strings.Contains(buf.String(), "GITHUB") || strings.Contains(buf.String(), "linked-ticket-banner") {
		t.Error("local ticket rendered external markers")
	}
}

func TestBoardRowRendersGitHubBadgeAndClickableFilters(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Now().UTC()
	tk := model.Ticket{
		ID: "PROJ-1", Project: "proj", Kind: "bug", Title: "Crash", Status: "open", Priority: "high", Severity: "major",
		Reporter:    "github-sync",
		Context:     map[string]string{"author": "alice"},
		Topics:      []string{"auth"},
		Labels:      []string{"security"},
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#42", Kind: "issue", URL: "https://github.com/o/r/issues/42"},
		CreatedAt:   now, UpdatedAt: now,
	}
	var buf bytes.Buffer
	err := r.RenderBoard(&buf, BoardData{
		SelectedProj:   "proj",
		SelectedStatus: "active",
		Tickets:        []BoardRow{{Ticket: tk, DisplayID: "PROJ-1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		"row-linked",
		`class="external-id-link"`,
		`href="https://github.com/o/r/issues/42"`,
		"gh-icon",
		"#42",
		"@alice",
		"priority=high",
		"severity=major",
		"kind=bug",
		"topic=auth",
		"label=security",
		"status=open",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("board HTML missing %q", want)
		}
	}
	// Right-column actor-line inner text should show @alice rather than github-sync.
	idx := strings.Index(html, `class="actor-line`)
	if idx < 0 {
		t.Fatal("missing actor-line")
	}
	gt := strings.IndexByte(html[idx:], '>')
	end := strings.Index(html[idx:], "</span>")
	if gt < 0 || end < 0 || gt >= end {
		t.Fatalf("malformed actor-line: %q", html[idx:])
	}
	inner := strings.TrimSpace(html[idx+gt+1 : idx+end])
	if inner != "@alice" {
		t.Errorf("actor-line text = %q, want %q", inner, "@alice")
	}
}

func TestBoardRowKeepsIDColumnCompactForLinkedPR(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Now().UTC()
	prNone := model.Ticket{
		ID: "YOLO-JAIL-44", Project: "yolo-jail", Kind: "pr", Title: "chore(deps): weekly flake.lock bump",
		Status: "resolved", Priority: "normal", Reporter: "github-sync",
		SourceRef: "mschulkind-oss/yolo-jail#81",
		Context:   map[string]string{"ci_status": "none", "author": "dependabot[bot]"},
		ExternalRef: &model.ExternalRef{
			Adapter:   "github",
			Key:       "mschulkind-oss/yolo-jail#81",
			Kind:      "pr",
			State:     "open",
			Direction: "incoming",
			HeadSHA:   "f45c3e8000000000",
			URL:       "https://github.com/mschulkind-oss/yolo-jail/pull/81",
		},
		CreatedAt: now, UpdatedAt: now,
	}
	prFail := model.Ticket{
		ID: "YOLO-JAIL-48", Project: "yolo-jail", Kind: "pr", Title: "chore(deps): bump actions/cache",
		Status: "resolved", Priority: "normal", Reporter: "github-sync",
		SourceRef: "mschulkind-oss/yolo-jail#82",
		Context:   map[string]string{"ci_status": "failure", "author": "dependabot[bot]"},
		ExternalRef: &model.ExternalRef{
			Adapter:   "github",
			Key:       "mschulkind-oss/yolo-jail#82",
			Kind:      "pr",
			State:     "closed",
			Direction: "incoming",
			HeadSHA:   "06f552a000000000",
			URL:       "https://github.com/mschulkind-oss/yolo-jail/pull/82",
		},
		CreatedAt: now, UpdatedAt: now,
	}
	rowNone := BoardRow{Ticket: prNone, DisplayID: "YOLO-JAIL-44", ExternalShortRef: "PR #81"}
	rowFail := BoardRow{Ticket: prFail, DisplayID: "YOLO-JAIL-48", ExternalShortRef: "PR #82"}

	var buf bytes.Buffer
	err := r.RenderBoard(&buf, BoardData{
		SelectedProj:    "yolo-jail",
		SelectedDetail:  &ProjectNavItem{Slug: "yolo-jail", DisplayName: "yolo-jail"},
		SelectedStatus:  "active",
		Tickets:         []BoardRow{rowNone, rowFail},
		RecentlyCleared: []BoardRow{rowNone},
		FiledByTickets:  []BoardRow{rowNone},
	})
	if err != nil {
		t.Fatal(err)
	}
	html := buf.String()

	extractCells := func(marker string) []string {
		var cells []string
		rest := html
		for {
			idx := strings.Index(rest, marker)
			if idx < 0 {
				return cells
			}
			end := strings.Index(rest[idx:], "</td>")
			if end < 0 {
				t.Fatalf("unclosed cell after %s", marker)
			}
			cells = append(cells, rest[idx:idx+end])
			rest = rest[idx+end+len("</td>"):]
		}
	}

	idCells := extractCells(`<td class="code-col id-col"`)
	if len(idCells) != 4 {
		t.Fatalf("got %d id-col cells, want 4", len(idCells))
	}
	for i, cell := range idCells {
		if !strings.Contains(cell, "YOLO-JAIL-") {
			t.Errorf("id-col[%d] missing ticket ID: %s", i, cell)
		}
		for _, forbidden := range []string{"external-id-link", "board-source-ref", "pr-head-sha", "pr-direction"} {
			if strings.Contains(cell, forbidden) {
				t.Errorf("id-col[%d] must stay compact and not contain %q", i, forbidden)
			}
		}
	}

	dispatchCells := extractCells(`<td class="dispatch-cell"`)
	if len(dispatchCells) != 4 {
		t.Fatalf("got %d dispatch-cell cells, want 4", len(dispatchCells))
	}
	for i, cell := range dispatchCells {
		if !strings.Contains(cell, `class="external-id-link"`) {
			t.Errorf("dispatch-cell[%d] missing compact external-id-link", i)
		}
		if strings.Contains(cell, "board-source-ref") {
			t.Errorf("dispatch-cell[%d] must not contain redundant board-source-ref", i)
		}
		if strings.Contains(cell, "CI none") {
			t.Errorf("dispatch-cell[%d] must not render noisy CI none", i)
		}
	}
	if !strings.Contains(dispatchCells[0], "PR #81") || !strings.Contains(dispatchCells[0], "ext-state-open") {
		t.Errorf("dispatch-cell[0] missing PR #81 / ext-state-open: %s", dispatchCells[0])
	}
	if !strings.Contains(dispatchCells[1], "ci-badge") || !strings.Contains(dispatchCells[1], "CI failure") {
		t.Errorf("dispatch-cell[1] missing CI failure badge: %s", dispatchCells[1])
	}
}

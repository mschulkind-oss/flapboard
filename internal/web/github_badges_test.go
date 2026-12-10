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
		"Internal note",
		"comment-internal",
		"comment-public",
		"Public · published",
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
	if strings.Contains(buf.String(), "Internal note</span>") || strings.Contains(buf.String(), `class="comment comment-`) || strings.Contains(buf.String(), "GITHUB") {
		t.Error("local ticket rendered external markers")
	}
}

func TestBoardRowRendersGitHubBadge(t *testing.T) {
	r := NewRenderer(false, "")
	now := time.Now().UTC()
	tk := model.Ticket{
		ID: "PROJ-1", Project: "proj", Kind: "bug", Title: "Crash", Status: "open", Priority: "normal",
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#42", Kind: "issue"},
		CreatedAt:   now, UpdatedAt: now,
	}
	var buf bytes.Buffer
	if err := r.RenderBoard(&buf, BoardData{Tickets: []BoardRow{{Ticket: tk, DisplayID: "PROJ-1"}}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "GITHUB #42") {
		t.Error("board row missing GitHub issue badge")
	}
}

package web

import (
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

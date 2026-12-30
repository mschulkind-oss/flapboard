package hub

import (
	"testing"
)

// TestCompositeUpdateOnUnmaterializedRosterEntryUsesCanonicalID addresses a composite update by the
// unmaterialized roadmap key, not a canonical ticket ID. The update must materialize the entry under its
// canonical ID and apply the status change and comment there, not against the raw key.
func TestCompositeUpdateOnUnmaterializedRosterEntryUsesCanonicalID(t *testing.T) {
	t.Parallel()
	h, _, _ := roadmapCompositeFixture(t)

	updated, comment, err := h.UpdateTicketWithComment("alpha:docs/blocker.md", UpdateWithCommentInput{
		Update:  UpdateTicketInput{Status: strp("in_progress"), Actor: "alpha/agent"},
		Comment: "picked up from the roadmap",
	})
	if err != nil {
		t.Fatalf("UpdateTicketWithComment on unmaterialized entry: %v", err)
	}
	if updated.ID == "" || updated.ID == "alpha:docs/blocker.md" {
		t.Fatalf("updated ticket ID = %q, want canonical ID", updated.ID)
	}
	if updated.Status != "in_progress" {
		t.Fatalf("status = %q, want in_progress", updated.Status)
	}
	if comment.TicketID != updated.ID {
		t.Fatalf("comment ticket = %q, want %q", comment.TicketID, updated.ID)
	}
	got, _, err := h.GetTicket(updated.ID, "")
	if err != nil || got.Status != "in_progress" {
		t.Fatalf("GetTicket(%s) = %q, %v; want in_progress", updated.ID, got.Status, err)
	}
}

package index

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestRevisionAckKeepsLateReplyVisible is the rule-4 regression: a reply that arrives between a
// reader's read and its acknowledgment must never be hidden. The ack records only the comment
// number the reader saw (c1), so c2 stays unseen even though its timestamp precedes the ack.
func TestRevisionAckKeepsLateReplyVisible(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()
	base := time.Now().UTC().Truncate(time.Second)
	for _, slug := range []string{"alpha", "beta"} {
		if err := idx.UpsertProject(model.Project{Slug: slug, DisplayName: slug, IDPrefix: model.ProjectPrefix(slug), CreatedAt: base, UpdatedAt: base}); err != nil {
			t.Fatalf("UpsertProject: %v", err)
		}
	}
	tk := model.Ticket{
		ID: "ALPHA-1", Project: "alpha", Kind: "bug", Priority: "normal", Slug: "t",
		Status: "open", Title: "thread", Reporter: "project:alpha/agent",
		Watchers:  []string{"project:beta/agent"},
		CreatedAt: base, UpdatedAt: base,
	}
	comments := []model.Comment{
		{ID: "c1", TicketID: "ALPHA-1", Author: "project:alpha/agent", Body: "first", CreatedAt: base.Add(time.Minute)},
	}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}
	if _, err := idx.AddCommentAndEvent(tk, comments[0], model.Event{Type: "comment.added", Project: "alpha", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("AddCommentAndEvent: %v", err)
	}
	// The reader reads through c1 and acknowledges that revision. The ack timestamp is after c2's
	// timestamp, so a time-based test would hide c2; the revision-bound test must not.
	tk.SeenComments = map[string]int{"beta": 1}
	tk.AckedBy = map[string]string{"beta": base.Add(3 * time.Minute).Format(time.RFC3339Nano)}
	tk.UpdatedAt = base.Add(3 * time.Minute)
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.acked", Project: "alpha", TicketID: tk.ID, Actor: "beta"}, ""); err != nil {
		t.Fatalf("ack upsert: %v", err)
	}
	late := model.Comment{ID: "c2", TicketID: "ALPHA-1", Author: "project:alpha/agent", Body: "reply during read", CreatedAt: base.Add(2 * time.Minute)}
	if _, err := idx.AddCommentAndEvent(tk, late, model.Event{Type: "comment.added", Project: "alpha", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("AddCommentAndEvent late: %v", err)
	}

	items, err := idx.ListAttention([]string{"beta"}, false)
	if err != nil {
		t.Fatalf("ListAttention: %v", err)
	}
	for _, it := range items {
		if it.TicketID == "ALPHA-1" && it.LatestCommentID == "c2" {
			return
		}
	}
	t.Fatalf("late reply c2 was hidden by the revision ack; attention = %+v", items)
}

// TestSeenCommentsRoundTripsThroughReindex checks the seen_comments column is canonical data that
// survives an index rebuild from the stored ticket.
func TestSeenCommentsRoundTripsThroughIndex(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()
	now := time.Now().UTC().Truncate(time.Second)
	if err := idx.UpsertProject(model.Project{Slug: "alpha", DisplayName: "alpha", IDPrefix: model.ProjectPrefix("alpha"), CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	tk := model.Ticket{ID: "ALPHA-1", Project: "alpha", Kind: "bug", Priority: "normal", Slug: "t", Status: "open", Title: "x", Reporter: "project:alpha/agent", CreatedAt: now, UpdatedAt: now, SeenComments: map[string]int{"beta": 4}}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}
	got, _, err := idx.GetTicket("ALPHA-1")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if got.SeenComments["beta"] != 4 {
		t.Fatalf("SeenComments = %v, want beta:4", got.SeenComments)
	}
}

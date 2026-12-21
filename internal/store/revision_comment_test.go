package store

import (
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// revisionCommentFixture returns a store, a ticket, and a token for a read taken just after the
// ticket was filed, so the token is unchanged until another comment lands.
func revisionCommentFixture(t *testing.T) (*MarkdownStore, string, model.Ticket, string) {
	t.Helper()
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	read := tk.UpdatedAt.Add(500 * time.Millisecond)
	rev := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: tk.UpdatedAt, CommentNum: 0, ReadAt: read})
	return st, "", tk, rev
}

func TestCommentRevisionUnchangedStoresTokenOnly(t *testing.T) {
	st, _, tk, rev := revisionCommentFixture(t)
	got, c, outcome, err := st.AddCommentRevisionRecord(tk.ID, model.Comment{Author: "tillr", Body: "ok"}, rev, false, nil, tk.UpdatedAt.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if outcome != model.RevisionUnchanged {
		t.Fatalf("outcome = %v, want unchanged", outcome)
	}
	if !c.SeenThrough.IsZero() {
		t.Fatalf("seen_through = %v, want none for an unchanged read", c.SeenThrough)
	}
	if c.Revision != rev {
		t.Fatalf("revision = %q, want the token", c.Revision)
	}
	if got.SeenComments["tillr"] != 0 {
		t.Fatalf("seen_comments = %v, want tillr:0", got.SeenComments)
	}
}

func TestCommentRevisionChangedStoresSeenThrough(t *testing.T) {
	st, _, tk, rev := revisionCommentFixture(t)
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "b", Body: "one"}, false, nil); err != nil {
		t.Fatal(err)
	}
	read := tk.UpdatedAt.Add(500 * time.Millisecond)
	got, c, outcome, err := st.AddCommentRevisionRecord(tk.ID, model.Comment{Author: "tillr", Body: "two"}, rev, false, nil, tk.UpdatedAt.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if outcome != model.RevisionChanged {
		t.Fatalf("outcome = %v, want changed", outcome)
	}
	if !c.SeenThrough.Equal(read) {
		t.Fatalf("seen_through = %v, want read_at %v", c.SeenThrough, read)
	}
	if c.Revision != rev {
		t.Fatalf("revision = %q, want the token", c.Revision)
	}
	if got.SeenComments["tillr"] != 0 {
		t.Fatalf("seen_comments = %v, want tillr:0", got.SeenComments)
	}
}

func TestCommentRevisionInvalidWritesNothing(t *testing.T) {
	st, _, tk, _ := revisionCommentFixture(t)
	bad := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: tk.UpdatedAt, CommentNum: 5, ReadAt: tk.UpdatedAt})
	if _, _, _, err := st.AddCommentRevisionRecord(tk.ID, model.Comment{Author: "tillr", Body: "x"}, bad, false, nil, tk.UpdatedAt.Add(2*time.Second)); err == nil {
		t.Fatal("higher comment number accepted, want invalid")
	}
	_, comments, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 0 {
		t.Fatalf("invalid token wrote %d comments", len(comments))
	}
}

func TestRevisionLessCommentClearsSeenCommentsEntry(t *testing.T) {
	st, _, tk, rev := revisionCommentFixture(t)
	if _, _, _, err := st.AddCommentRevisionRecord(tk.ID, model.Comment{Author: "tillr", Body: "a"}, rev, false, nil, tk.UpdatedAt.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	got, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "tillr", Body: "b"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.SeenComments["tillr"]; ok {
		t.Fatalf("revision-less comment kept seen_comments: %v", got.SeenComments)
	}
}

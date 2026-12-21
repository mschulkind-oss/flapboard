package store

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestAckTicketRevisionRecordsSeenAndReadAt(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	read := time.Now().UTC()
	rev := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: tk.UpdatedAt, CommentNum: 0, ReadAt: read})
	got, outcome, err := st.AckTicketRevision(tk.ID, "tillr", rev, time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if outcome != model.RevisionUnchanged {
		t.Fatalf("outcome = %v, want unchanged", outcome)
	}
	if got.SeenComments["tillr"] != 0 {
		t.Fatalf("seen_comments = %v", got.SeenComments)
	}
	if got.AckedBy["tillr"] != read.Format(time.RFC3339Nano) {
		t.Fatalf("acked_by = %q, want read_at", got.AckedBy["tillr"])
	}
}

func TestAckTicketRevisionLowerNumberReplacesHigher(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "b", Body: "one"}, false, nil); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	lo := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: tk.UpdatedAt, CommentNum: 1, ReadAt: now.Add(-time.Second)})
	if _, _, err := st.AckTicketRevision(tk.ID, "tillr", lo, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "b", Body: "two"}, false, nil); err != nil {
		t.Fatal(err)
	}
	low := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: tk.UpdatedAt, CommentNum: 0, ReadAt: now.Add(-2 * time.Second)})
	got, outcome, err := st.AckTicketRevision(tk.ID, "tillr", low, now)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != model.RevisionChanged || got.SeenComments["tillr"] != 0 {
		t.Fatalf("outcome=%v seen=%v, want changed and 0", outcome, got.SeenComments)
	}
}

func TestAckTicketRevisionInvalidWritesNothing(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	matches, err := filepath.Glob(filepath.Join(dir, "*", tk.ID+"*", "ticket.md"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("ticket.md glob = %v, %v", matches, err)
	}
	path := matches[0]
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other := model.FormatTicketRevision(model.TicketRevision{TicketID: "TILLR-999", UpdatedAt: tk.UpdatedAt, CommentNum: 0, ReadAt: time.Now().UTC()})
	_, _, err = st.AckTicketRevision(tk.ID, "tillr", other, time.Now().UTC())
	if !errors.Is(err, model.ErrInvalidRevision) {
		t.Fatalf("err = %v, want ErrInvalidRevision", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("invalid revision changed ticket.md")
	}
}

func TestRevisionLessAckClearsSeenComments(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	now := time.Now().UTC()
	rev := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: tk.UpdatedAt, CommentNum: 0, ReadAt: now.Add(-time.Second)})
	if _, _, err := st.AckTicketRevision(tk.ID, "tillr", rev, now); err != nil {
		t.Fatal(err)
	}
	got, err := st.AckTicket(tk.ID, "tillr", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.SeenComments["tillr"]; ok {
		t.Fatalf("seen_comments not cleared: %v", got.SeenComments)
	}
}

// TestRevisionLessCommentClearsSeenComments checks that a revision-less comment authored by a
// project drops that project's seen_comments entry, as a revision-less ack does.
func TestRevisionLessCommentClearsSeenComments(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	now := time.Now().UTC()
	rev := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: tk.UpdatedAt, CommentNum: 0, ReadAt: now.Add(-time.Second)})
	if _, _, err := st.AckTicketRevision(tk.ID, "tillr", rev, now); err != nil {
		t.Fatal(err)
	}
	got, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "project:tillr/agent", Body: "plain"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got.SeenComments["tillr"]; ok {
		t.Fatalf("seen_comments not cleared by revision-less comment: %v", got.SeenComments)
	}
}

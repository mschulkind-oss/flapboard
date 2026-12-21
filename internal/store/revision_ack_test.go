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

// TestAckTicketRevisionMonotonicAckedByBothOutcomes checks that acked_by keeps a later existing
// value for both valid outcomes, while seen_comments still takes the token's comment number.
func TestAckTicketRevisionMonotonicAckedByBothOutcomes(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "b", Body: "one"}, false, nil); err != nil {
		t.Fatal(err)
	}
	cur, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	now := cur.UpdatedAt.Add(time.Hour)
	tok := func(n int, read time.Time) string {
		return model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: cur.UpdatedAt, CommentNum: n, ReadAt: read})
	}
	readA := cur.UpdatedAt.Add(10 * time.Second)
	// Changed: the token saw no comments while the ticket has one.
	got, outcome, err := st.AckTicketRevision(tk.ID, "tillr", tok(0, readA), now)
	if err != nil || outcome != model.RevisionChanged {
		t.Fatalf("first ack: outcome=%v err=%v", outcome, err)
	}
	if got.AckedBy["tillr"] != readA.Format(time.RFC3339Nano) {
		t.Fatalf("first acked_by = %q, want read_at", got.AckedBy["tillr"])
	}
	// Unchanged: an earlier read of the current state lowers seen_comments but not acked_by.
	readB := cur.UpdatedAt.Add(5 * time.Second)
	got, outcome, err = st.AckTicketRevision(tk.ID, "tillr", tok(1, readB), now)
	if err != nil || outcome != model.RevisionUnchanged {
		t.Fatalf("unchanged ack: outcome=%v err=%v", outcome, err)
	}
	if got.AckedBy["tillr"] != readA.Format(time.RFC3339Nano) {
		t.Fatalf("unchanged ack lowered acked_by to %q", got.AckedBy["tillr"])
	}
	if got.SeenComments["tillr"] != 1 {
		t.Fatalf("unchanged ack seen_comments = %v, want tillr:1", got.SeenComments)
	}
	// Changed again: an earlier read lowers seen_comments but keeps the later acked_by.
	readC := cur.UpdatedAt.Add(time.Second)
	got, outcome, err = st.AckTicketRevision(tk.ID, "tillr", tok(0, readC), now)
	if err != nil || outcome != model.RevisionChanged {
		t.Fatalf("second changed ack: outcome=%v err=%v", outcome, err)
	}
	if got.AckedBy["tillr"] != readA.Format(time.RFC3339Nano) {
		t.Fatalf("changed ack lowered acked_by to %q", got.AckedBy["tillr"])
	}
	if got.SeenComments["tillr"] != 0 {
		t.Fatalf("changed ack seen_comments = %v, want tillr:0", got.SeenComments)
	}
}

// TestAckTicketRevisionClockSetBack checks the rule for an acknowledgment whose read_at is earlier
// than the ticket's updated_at: an unchanged token records the ticket's updated_at, and a changed
// token in the same position records read_at.
func TestAckTicketRevisionClockSetBack(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	cur, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	read := cur.UpdatedAt.Add(-500 * time.Millisecond)
	unchanged := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: cur.UpdatedAt, CommentNum: 0, ReadAt: read})
	got, outcome, err := st.AckTicketRevision(tk.ID, "tillr", unchanged, cur.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != model.RevisionUnchanged {
		t.Fatalf("outcome = %v, want unchanged", outcome)
	}
	if got.AckedBy["tillr"] != cur.UpdatedAt.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("unchanged clock set-back acked_by = %q, want ticket updated_at %v", got.AckedBy["tillr"], cur.UpdatedAt)
	}

	// A comment after the read makes a token that saw none changed, in the same clock set-back position.
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "b", Body: "later"}, false, nil); err != nil {
		t.Fatal(err)
	}
	cur, _, err = st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	read = cur.UpdatedAt.Add(-500 * time.Millisecond)
	changed := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: cur.UpdatedAt, CommentNum: 0, ReadAt: read})
	got, outcome, err = st.AckTicketRevision(tk.ID, "other", changed, cur.UpdatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if outcome != model.RevisionChanged {
		t.Fatalf("outcome = %v, want changed", outcome)
	}
	if got.AckedBy["other"] != read.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("changed clock set-back acked_by = %q, want read_at %v", got.AckedBy["other"], read)
	}
}

// TestRevisionFrontmatterRoundTrip checks that seen_comments, a comment's seen_through, and its
// revision survive a write to disk and a re-read through GetTicket.
func TestRevisionFrontmatterRoundTrip(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "b", Body: "one"}, false, nil); err != nil {
		t.Fatal(err)
	}
	cur, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	read := cur.UpdatedAt.Add(-200 * time.Millisecond)
	rev := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: cur.UpdatedAt, CommentNum: 0, ReadAt: read})
	if _, _, _, err := st.AddCommentRevisionRecord(tk.ID, model.Comment{Author: "tillr", Body: "reply"}, rev, false, nil, cur.UpdatedAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, comments, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.SeenComments["tillr"] != 0 {
		t.Fatalf("seen_comments after re-read = %v, want tillr:0", got.SeenComments)
	}
	var reply *model.Comment
	for i := range comments {
		if comments[i].Body == "reply" {
			reply = &comments[i]
		}
	}
	if reply == nil {
		t.Fatal("reply not found after re-read")
	}
	if reply.Revision != rev {
		t.Fatalf("revision after re-read = %q, want %q", reply.Revision, rev)
	}
	if !reply.SeenThrough.Equal(read) {
		t.Fatalf("seen_through after re-read = %v, want %v", reply.SeenThrough, read)
	}
}

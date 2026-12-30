package hub

import (
	"errors"
	"testing"
)

// TestEditCommentRefusedWhilePublicationInFlight holds the same <ticket>/<comment> lock that the
// publication and outbox decision paths take. An edit must be refused while it is held, not interleaved,
// and must succeed once the in-flight publication releases the lock.
func TestEditCommentRefusedWhilePublicationInFlight(t *testing.T) {
	t.Parallel()
	h := newCompositeTestHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "proj", Kind: "bug", Title: "Edit race", Actor: "proj/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	_, c, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "original", Actor: "proj/agent"})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}

	lockKey := tk.ID + "/" + c.ID
	if !h.tryAcquireOutboxLock(lockKey) {
		t.Fatalf("could not acquire %s to simulate in-flight publication", lockKey)
	}
	_, _, err = h.EditComment(tk.ID, c.ID, EditCommentInput{Body: "edited during publish", Actor: "proj/agent"})
	if !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("EditComment while publication in flight err = %v, want ErrOutboxConflict", err)
	}
	h.releaseOutboxLock(lockKey)

	if _, _, err := h.EditComment(tk.ID, c.ID, EditCommentInput{Body: "edited after publish", Actor: "proj/agent"}); err != nil {
		t.Fatalf("EditComment after publication released: %v", err)
	}
}

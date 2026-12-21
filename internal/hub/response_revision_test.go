package hub

import (
	"errors"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// fileResponseRevisionRequest files an approval request and returns it with a token for its
// current state, read just after its last update.
func fileResponseRevisionRequest(t *testing.T, h *Hub) (model.Ticket, string) {
	t.Helper()
	req, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "approve", Actor: "a"},
		Type:      model.RequestTypeApproval,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	return req, revToken(req, 0)
}

// respondRevision records a granted response on the request, bound to token and key.
func respondRevision(h *Hub, id, token, key string) (model.Comment, bool, error) {
	_, c, replayed, err := h.RecordResponse(id, RecordResponseInput{
		Comment: AddCommentInput{Body: "ok", Actor: "matt", Revision: token, IdempotencyKey: key},
		Outcome: model.OutcomeGranted, Respondent: "matt", Principal: "participant:qa-bot",
	})
	return c, replayed, err
}

// TestResponseRevisionWritesResponseAndReplaysRetry checks a revision-bound response stores its
// token and response record, a same-key same-token retry replays it, and a different token conflicts.
func TestResponseRevisionWritesResponseAndReplaysRetry(t *testing.T) {
	h := newRequestTestHub(t)
	req, tok := fileResponseRevisionRequest(t, h)

	c1, replayed, err := respondRevision(h, req.ID, tok, "R1")
	if err != nil || replayed {
		t.Fatalf("first response err=%v replayed=%v", err, replayed)
	}
	if c1.Response == nil || c1.Revision != tok {
		t.Fatalf("response = %+v revision = %q, want a response carrying the token", c1.Response, c1.Revision)
	}

	c2, replayed, err := respondRevision(h, req.ID, tok, "R1")
	if err != nil || !replayed || c2.ID != c1.ID {
		t.Fatalf("same key same token: id=%s replayed=%v err=%v, want %s replayed", c2.ID, replayed, err, c1.ID)
	}

	if _, _, err := respondRevision(h, req.ID, revToken(req, 1), "R1"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same key different token err=%v, want ErrIdempotencyConflict", err)
	}
}

// TestResponseRevisionKindConflicts checks a key first used on comment-revision or on the ordinary
// /responses route is refused by response-revision, and a key first used on response-revision is
// refused by both ordinary routes.
func TestResponseRevisionKindConflicts(t *testing.T) {
	h := newRequestTestHub(t)
	req, tok := fileResponseRevisionRequest(t, h)

	if _, _, _, err := h.AddCommentRevision(req.ID, AddCommentInput{Body: "plain", Actor: "matt", Revision: tok, IdempotencyKey: "PLAIN"}); err != nil {
		t.Fatalf("comment-revision: %v", err)
	}
	if _, _, err := respondRevision(h, req.ID, tok, "PLAIN"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("response-revision on a comment-revision key err=%v, want ErrIdempotencyConflict", err)
	}

	if _, _, _, err := h.RecordResponse(req.ID, RecordResponseInput{Comment: AddCommentInput{Body: "x", Actor: "matt", IdempotencyKey: "LEGACY"}, Outcome: model.OutcomeGranted, Respondent: "matt", Principal: "participant:qa-bot"}); err != nil {
		t.Fatalf("ordinary response: %v", err)
	}
	if _, _, err := respondRevision(h, req.ID, tok, "LEGACY"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("response-revision on a /responses key err=%v, want ErrIdempotencyConflict", err)
	}

	c, replayed, err := respondRevision(h, req.ID, tok, "NEW")
	if err != nil || replayed {
		t.Fatalf("new key: err=%v replayed=%v", err, replayed)
	}
	if _, _, _, err := h.AddComment(req.ID, AddCommentInput{Body: "plain", Actor: "matt", IdempotencyKey: "NEW"}); err == nil {
		t.Fatalf("ordinary comment replayed response-revision key for %s", c.ID)
	}
}

// TestResponseRevisionRejectsMalformedToken checks a malformed token is refused before anything is
// written, and nothing is recorded under its key.
func TestResponseRevisionRejectsMalformedToken(t *testing.T) {
	h := newRequestTestHub(t)
	req, _ := fileResponseRevisionRequest(t, h)
	if _, _, err := respondRevision(h, req.ID, "not-a-token", "BAD"); !errors.Is(err, model.ErrInvalidRevision) {
		t.Fatalf("malformed token err = %v, want ErrInvalidRevision", err)
	}
	if _, _, err := respondRevision(h, req.ID, "not-a-token", "BAD"); !errors.Is(err, model.ErrInvalidRevision) {
		t.Fatalf("malformed token retry err = %v, want ErrInvalidRevision", err)
	}
}

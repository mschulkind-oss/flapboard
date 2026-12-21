package hub

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// newRevisionHub returns a hub with one adopted project and one ticket filed in it.
func newRevisionHub(t *testing.T) (*Hub, model.Ticket) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "flapboard.db")}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "alpha", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "Rev", Actor: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	return h, tk
}

// revToken returns a token for the ticket's current state with the given comment number, read
// just after its last update.
func revToken(tk model.Ticket, num int) string {
	return model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: tk.UpdatedAt, CommentNum: num, ReadAt: tk.UpdatedAt})
}

// TestCommentRevisionIdempotencyReplayAndConflict covers §4.4: a same-key same-token retry replays
// the first comment; a different token, or a key first used on the ordinary route, conflicts.
func TestCommentRevisionIdempotencyReplayAndConflict(t *testing.T) {
	h, tk := newRevisionHub(t)
	tok := revToken(tk, 0)
	_, c1, replayed, err := h.AddCommentRevision(tk.ID, AddCommentInput{Body: "ok", Actor: "bob", Revision: tok, IdempotencyKey: "K1"})
	if err != nil || replayed {
		t.Fatalf("first write err=%v replayed=%v", err, replayed)
	}

	_, c2, replayed, err := h.AddCommentRevision(tk.ID, AddCommentInput{Body: "ok", Actor: "bob", Revision: tok, IdempotencyKey: "K1"})
	if err != nil || !replayed || c2.ID != c1.ID {
		t.Fatalf("same key same token: id=%s replayed=%v err=%v, want %s replayed", c2.ID, replayed, err, c1.ID)
	}

	_, _, _, err = h.AddCommentRevision(tk.ID, AddCommentInput{Body: "ok", Actor: "bob", Revision: revToken(tk, 1), IdempotencyKey: "K1"})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("same key different token err=%v, want ErrIdempotencyConflict", err)
	}

	_, _, _, err = h.AddComment(tk.ID, AddCommentInput{Body: "plain", Actor: "carol", IdempotencyKey: "K2"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = h.AddCommentRevision(tk.ID, AddCommentInput{Body: "ok", Actor: "carol", Revision: tok, IdempotencyKey: "K2"})
	if !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("key first used on /comments err=%v, want ErrIdempotencyConflict", err)
	}
}

// TestCommentRevisionRejectsMissingToken checks an empty token is refused without writing.
func TestCommentRevisionRejectsMissingToken(t *testing.T) {
	h, tk := newRevisionHub(t)
	if _, _, _, err := h.AddCommentRevision(tk.ID, AddCommentInput{Body: "x", Actor: "bob"}); !errors.Is(err, model.ErrInvalidRevision) {
		t.Fatalf("err = %v, want ErrInvalidRevision", err)
	}
}

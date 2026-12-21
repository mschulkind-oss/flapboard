package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// Actors for the revision-bound ack end-to-end tests: A reads and acks, B replies, X owns the board.
const (
	revActorA = "project:alpha/agent"
	revActorB = "project:beta/agent"
	revActorX = "project:gamma/agent"
)

// newRevisionE2EServer serves an httptest hub with three adopted projects: alpha, beta, gamma.
// The admin token acts for any project; the X-Actor header names the acting project.
func newRevisionE2EServer(t *testing.T) (*httptest.Server, *hub.Hub) {
	t.Helper()
	return newRevisionE2EServerWith(t, Options{})
}

// newRevisionE2EServerWith is newRevisionE2EServer with the given server options.
func newRevisionE2EServerWith(t *testing.T, opts Options) (*httptest.Server, *hub.Hub) {
	t.Helper()
	ts, h, _ := newRevisionE2EServerAt(t, opts)
	return ts, h
}

// newRevisionE2EServerAt is newRevisionE2EServerWith, and also returns the path of the temp SQLite
// index so a test can seed idempotency rows the hub would not write.
func newRevisionE2EServerAt(t *testing.T, opts Options) (*httptest.Server, *hub.Hub, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "flapboard.db")
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(dbPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	cfg := &config.Config{
		AllowProjects: []string{"alpha", "beta", "gamma"},
		Tokens:        []config.TokenEntry{{Name: "admin", Value: tokAdmin}},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, Actor: "test"}); err != nil {
			t.Fatalf("AdoptProject(%s): %v", slug, err)
		}
	}
	srv, err := New(h, opts)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, h, dbPath
}

// fileRevisionTicket files an open task on gamma's board, reported by reporter.
func fileRevisionTicket(t *testing.T, ts *httptest.Server, reporter string) string {
	t.Helper()
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets", tokAdmin, reporter, map[string]any{
		"project": "gamma", "kind": "task", "title": "revision ack ticket",
	})
	if code != http.StatusCreated {
		t.Fatalf("file ticket status = %d %v, want 201", code, out)
	}
	id, _ := out["id"].(string)
	return id
}

// readRevision is the GET a reader does before acting; it returns the ticket's revision token.
func readRevision(t *testing.T, ts *httptest.Server, actor, id string) string {
	t.Helper()
	code, detail := doBindingReq(t, ts, http.MethodGet, "/v1/tickets/"+id, tokAdmin, actor, nil)
	if code != http.StatusOK {
		t.Fatalf("GET ticket status = %d, want 200", code)
	}
	rev, _ := detail["revision"].(string)
	if rev == "" {
		t.Fatalf("GET ticket has no revision: %v", detail)
	}
	return rev
}

// postReply has actor comment on the ticket and returns the new comment's ID.
func postReply(t *testing.T, ts *httptest.Server, actor, id, body string) string {
	t.Helper()
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/comments", tokAdmin, actor, map[string]any{"body": body})
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("comment status = %d %v", code, out)
	}
	cid, _ := out["id"].(string)
	if cid == "" {
		if c, ok := out["comment"].(map[string]any); ok {
			cid, _ = c["id"].(string)
		}
	}
	if cid == "" {
		t.Fatalf("comment response has no comment id: %v", out)
	}
	return cid
}

// ackRevision acknowledges the ticket as actor with revision and requires a 200.
func ackRevision(t *testing.T, ts *httptest.Server, actor, id, rev string) {
	t.Helper()
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/ack-revision", tokAdmin, actor, map[string]any{"revision": rev})
	if code != http.StatusOK {
		t.Fatalf("ack-revision status = %d %v, want 200", code, out)
	}
}

// attentionFor returns the attention item for ticket id in project's queue, or nil.
func attentionFor(t *testing.T, ts *httptest.Server, project, id string) map[string]any {
	t.Helper()
	code, out := doBindingReq(t, ts, http.MethodGet, "/v1/attention?for="+project, tokAdmin, "", nil)
	if code != http.StatusOK {
		t.Fatalf("attention status = %d %v", code, out)
	}
	items, _ := out["items"].([]any)
	for _, raw := range items {
		it, _ := raw.(map[string]any)
		if it["ticket_id"] == id {
			return it
		}
	}
	return nil
}

// TestRevisionAckSameSecondReplyStaysVisible is the end-to-end regression: A reads, B replies
// without any delay, A acknowledges with the token from its read, and B's reply must still be
// listed for A. Both variants run: A filed the ticket, or A is a watcher of it.
func TestRevisionAckSameSecondReplyStaysVisible(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{"filer", "watcher"} {
		t.Run(variant, func(t *testing.T) {
			ts, _ := newRevisionE2EServer(t)
			var id string
			if variant == "filer" {
				id = fileRevisionTicket(t, ts, revActorA)
			} else {
				id = fileRevisionTicket(t, ts, revActorX)
				code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/watchers", tokAdmin, revActorX,
					map[string]any{"watchers": []string{revActorA}})
				if code != http.StatusOK {
					t.Fatalf("add watcher status = %d %v", code, out)
				}
			}
			rev := readRevision(t, ts, revActorA, id)
			replyID := postReply(t, ts, revActorB, id, "reply from beta, no mention")
			ackRevision(t, ts, revActorA, id, rev)
			it := attentionFor(t, ts, "alpha", id)
			if it == nil {
				t.Fatalf("ticket %s is not in alpha's queue; B's reply %s was hidden", id, replyID)
			}
			if it["reason"] != "unanswered_reply" || it["latest_comment_id"] != replyID {
				t.Fatalf("attention item = %v, want unanswered_reply naming %s", it, replyID)
			}
		})
	}
}

// TestRevisionAckNoInterveningClears checks that when nothing changed between A's read and its
// acknowledgment, the ticket leaves A's unanswered-reply queue. The comment already present at the
// read has created_at later than the ticket's updated_at, which a time-based rule would misread.
func TestRevisionAckNoInterveningClears(t *testing.T) {
	t.Parallel()
	ts, h := newRevisionE2EServer(t)
	id := fileRevisionTicket(t, ts, revActorA)
	if _, _, err := h.ImportExternalComment(id, hub.ExternalCommentInput{
		Actor: revActorX, Author: "github:outsider", Body: "external note", ExternalID: "ext-1",
		Provenance: "github:outsider", CreatedAt: time.Now().UTC().Add(time.Hour),
	}); err != nil {
		t.Fatalf("ImportExternalComment: %v", err)
	}
	rev := readRevision(t, ts, revActorA, id)
	ackRevision(t, ts, revActorA, id, rev)
	if it := attentionFor(t, ts, "alpha", id); it != nil {
		t.Fatalf("ticket still in alpha's queue after an acknowledgment with nothing new: %v", it)
	}
}

// TestRevisionLessAckRegression checks the ordinary ack route still succeeds with no revision.
func TestRevisionLessAckRegression(t *testing.T) {
	t.Parallel()
	ts, _ := newRevisionE2EServer(t)
	id := fileRevisionTicket(t, ts, revActorA)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/ack", tokAdmin, revActorA, nil)
	if code != http.StatusOK {
		t.Fatalf("revision-less ack status = %d %v, want 200", code, out)
	}
}

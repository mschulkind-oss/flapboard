package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// doScopedReq is doBindingReq with a trusted X-Scope-Project header.
func doScopedReq(t *testing.T, ts *httptest.Server, method, path, token, actor, scope string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, ts.URL+path, rd)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	if scope != "" {
		req.Header.Set("X-Scope-Project", scope)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// ackAs acknowledges id as actor with rev and returns the status and body.
func ackAs(t *testing.T, ts *httptest.Server, actor, id, rev string) (int, map[string]any) {
	t.Helper()
	return doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/ack-revision", tokAdmin, actor, map[string]any{"revision": rev})
}

// commentRevisionRule4 is the §8.3 rule-4 fixture for a plain reply: A reads, B replies in the
// same second, then A replies with its read token. A's queue must still list the ticket, naming
// B's reply. Both filer and watcher variants run.
func TestCommentRevisionRule4SameSecondReplyStaysVisible(t *testing.T) {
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
			code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/comment-revision", tokAdmin, revActorA,
				map[string]any{"body": "my reply", "revision": rev})
			if code != http.StatusCreated {
				t.Fatalf("comment-revision status = %d %v, want 201", code, out)
			}
			it := attentionFor(t, ts, "alpha", id)
			if it == nil {
				t.Fatalf("ticket %s is not in alpha's queue; B's reply %s was hidden by A's reply", id, replyID)
			}
			if it["reason"] != "unanswered_reply" || it["latest_comment_id"] != replyID {
				t.Fatalf("attention item = %v, want unanswered_reply naming %s", it, replyID)
			}
		})
	}
}

// TestRevisionAckPlainNoInterveningClears: a reply exists before A reads, nothing lands between the
// read and the acknowledgment, so the ticket leaves A's queue on a revision-bound ack.
func TestRevisionAckPlainNoInterveningClears(t *testing.T) {
	t.Parallel()
	ts, _ := newRevisionE2EServer(t)
	id := fileRevisionTicket(t, ts, revActorA)
	postReply(t, ts, revActorB, id, "earlier reply")
	rev := readRevision(t, ts, revActorA, id)
	if code, out := ackAs(t, ts, revActorA, id, rev); code != http.StatusOK {
		t.Fatalf("ack-revision status = %d %v, want 200", code, out)
	}
	if it := attentionFor(t, ts, "alpha", id); it != nil {
		t.Fatalf("ticket still in alpha's queue after an ack with nothing new: %v", it)
	}
}

// TestRevisionLessCommentRegression: after a revision-bound ack, a revision-less comment by the same
// project succeeds and drops that project's seen_comments entry, so today's rules apply again.
func TestRevisionLessCommentRegression(t *testing.T) {
	t.Parallel()
	ts, h := newRevisionE2EServer(t)
	id := fileRevisionTicket(t, ts, revActorA)
	rev := readRevision(t, ts, revActorA, id)
	if code, out := ackAs(t, ts, revActorA, id, rev); code != http.StatusOK {
		t.Fatalf("ack-revision status = %d %v, want 200", code, out)
	}
	tk, _, err := h.GetTicket(id, "")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if _, ok := tk.SeenComments["alpha"]; !ok {
		t.Fatalf("precondition: ack-revision should set seen_comments[alpha]")
	}
	postReply(t, ts, revActorA, id, "revision-less reply")
	tk, _, err = h.GetTicket(id, "")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if _, ok := tk.SeenComments["alpha"]; ok {
		t.Fatalf("revision-less comment left seen_comments[alpha] = %d", tk.SeenComments["alpha"])
	}
}

// TestAckRevisionRepeatAndChangedSinceRead: a repeat with the same token returns 200 and the same
// seen_comments; after a reply, the old token acknowledges with changed_since_read true.
func TestAckRevisionRepeatAndChangedSinceRead(t *testing.T) {
	t.Parallel()
	ts, _ := newRevisionE2EServer(t)
	id := fileRevisionTicket(t, ts, revActorX)
	postReply(t, ts, revActorB, id, "first reply")
	rev := readRevision(t, ts, revActorA, id)
	for i := 0; i < 2; i++ {
		code, out := ackAs(t, ts, revActorA, id, rev)
		if code != http.StatusOK {
			t.Fatalf("repeat %d status = %d %v, want 200", i, code, out)
		}
		ack, _ := out["ack"].(map[string]any)
		if ack["seen_comments"] != float64(1) || ack["changed_since_read"] != false {
			t.Fatalf("repeat %d ack = %v, want seen_comments 1 and changed_since_read false", i, ack)
		}
	}
	postReply(t, ts, revActorB, id, "reply after the read")
	code, out := ackAs(t, ts, revActorA, id, rev)
	if code != http.StatusOK {
		t.Fatalf("stale-token ack status = %d %v, want 200", code, out)
	}
	ack, _ := out["ack"].(map[string]any)
	if ack["changed_since_read"] != true {
		t.Fatalf("stale-token ack = %v, want changed_since_read true", ack)
	}
}

// TestAckRevisionClockSetBackRefused: after a clock set-back leaves the token's read_at in the
// hub's future, the ack is refused with 400 invalid_revision and the first acknowledgment stands.
func TestAckRevisionClockSetBackRefused(t *testing.T) {
	t.Parallel()
	ts, h := newRevisionE2EServer(t)
	id := fileRevisionTicket(t, ts, revActorX)
	rev := readRevision(t, ts, revActorA, id)
	parsed, err := model.ParseTicketRevision(rev)
	if err != nil {
		t.Fatalf("ParseTicketRevision: %v", err)
	}
	if code, out := ackAs(t, ts, revActorA, id, rev); code != http.StatusOK {
		t.Fatalf("first ack status = %d %v, want 200", code, out)
	}
	before, _, err := h.GetTicket(id, "")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	h.SetClock(func() time.Time { return parsed.ReadAt.Add(-time.Hour) })
	t.Cleanup(func() { h.SetClock(nil) })
	code, out := ackAs(t, ts, revActorA, id, rev)
	if code != http.StatusBadRequest || out["code"] != "invalid_revision" {
		t.Fatalf("ack after set-back status = %d code = %v, want 400 invalid_revision", code, out["code"])
	}
	after, _, err := h.GetTicket(id, "")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if after.AckedBy["alpha"] != before.AckedBy["alpha"] {
		t.Fatalf("refused ack changed acked_by: %q -> %q", before.AckedBy["alpha"], after.AckedBy["alpha"])
	}
}

// TestRevisionRoutesScopeProject404 checks the trusted X-Scope-Project seam: a ticket outside the
// scope is a 404 on each revision route, and the same request in scope is accepted.
func TestRevisionRoutesScopeProject404(t *testing.T) {
	t.Parallel()
	ts, _ := newRevisionE2EServerWith(t, Options{TrustActorHeader: true})
	id := fileRevisionRequest(t, ts, revActorX)
	rev := readRevision(t, ts, revActorX, id)
	routes := []struct {
		name string
		path string
		body map[string]any
	}{
		{"ack-revision", "/ack-revision", map[string]any{"revision": rev}},
		{"comment-revision", "/comment-revision", map[string]any{"body": "x", "revision": rev}},
		{"response-revision", "/response-revision", map[string]any{"body": "x", "outcome": "answered", "respondent": "human:owner", "revision": rev}},
	}
	for _, rt := range routes {
		code, out := doScopedReq(t, ts, http.MethodPost, "/v1/tickets/"+id+rt.path, tokAdmin, revActorA, "alpha", rt.body)
		if code != http.StatusNotFound {
			t.Fatalf("%s out of scope status = %d %v, want 404", rt.name, code, out)
		}
	}
	if code, out := doScopedReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/ack-revision", tokAdmin, revActorX, "gamma", map[string]any{"revision": rev}); code != http.StatusOK {
		t.Fatalf("ack-revision in scope status = %d %v, want 200", code, out)
	}
}

// TestReplyThenPatchPreservesSeenComments: a revision-bound reply sets seen_comments, and a later
// ticket update by the same project keeps that entry.
func TestReplyThenPatchPreservesSeenComments(t *testing.T) {
	t.Parallel()
	ts, h := newRevisionE2EServer(t)
	id := fileRevisionTicket(t, ts, revActorX)
	postReply(t, ts, revActorB, id, "a reply to read")
	rev := readRevision(t, ts, revActorA, id)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/comment-revision", tokAdmin, revActorA,
		map[string]any{"body": "my reply", "revision": rev})
	if code != http.StatusCreated {
		t.Fatalf("comment-revision status = %d %v, want 201", code, out)
	}
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, tokAdmin, revActorA,
		map[string]any{"priority": "high"}); code != http.StatusOK {
		t.Fatalf("PATCH status = %d %v, want 200", code, out)
	}
	tk, _, err := h.GetTicket(id, "")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if tk.SeenComments["alpha"] != 1 {
		t.Fatalf("seen_comments[alpha] = %d after PATCH, want 1", tk.SeenComments["alpha"])
	}
}

// retryRoute is one reply route in the §4.4 matrix. of the §4.4 Idempotency-Key matrix for a reply route.
type retryRoute struct {
	name string
	path string
	file func(t *testing.T, ts *httptest.Server, actor string) string
	body func(rev string) map[string]any
}

var retryRoutes = []retryRoute{
	{
		name: "comment-revision",
		path: "/comment-revision",
		file: func(t *testing.T, ts *httptest.Server, actor string) string { return fileRevisionTicket(t, ts, actor) },
		body: func(rev string) map[string]any { return map[string]any{"body": "reply", "revision": rev} },
	},
	{
		name: "response-revision",
		path: "/response-revision",
		file: func(t *testing.T, ts *httptest.Server, actor string) string { return fileRevisionRequest(t, ts, actor) },
		body: func(rev string) map[string]any {
			return map[string]any{"body": "answer", "outcome": "answered", "respondent": "human:owner", "revision": rev}
		},
	},
}

// tokenFor builds a well-formed token naming ticket id with the given parts.
func tokenFor(id string, updated time.Time, comments int, readAt time.Time) string {
	return model.FormatTicketRevision(model.TicketRevision{TicketID: id, UpdatedAt: updated, CommentNum: comments, ReadAt: readAt})
}

// TestIdempotencyKeyRetryMatrix walks the ten §4.4 cases for each reply route on one ticket, in
// order, each with its own Idempotency-Key except where a case reuses one on purpose.
func TestIdempotencyKeyRetryMatrix(t *testing.T) {
	t.Parallel()
	for _, rt := range retryRoutes {
		t.Run(rt.name, func(t *testing.T) {
			ts, h := newRevisionE2EServer(t)
			path := "/v1/tickets/"
			tid := rt.file(t, ts, revActorX)
			other := rt.file(t, ts, revActorX)
			rev := readRevision(t, ts, revActorA, tid)
			otherRev := readRevision(t, ts, revActorA, other)
			parsed, err := model.ParseTicketRevision(rev)
			if err != nil {
				t.Fatalf("ParseTicketRevision: %v", err)
			}
			write := func(key string, token string) (int, map[string]any) {
				return doRevisionKeyReq(t, ts, path+tid+rt.path, tokAdmin, revActorX, key, rt.body(token))
			}
			// 1. A fresh key and a valid token write the reply: 201.
			code, first := write("m-1", rev)
			if code != http.StatusCreated {
				t.Fatalf("1 fresh write status = %d %v, want 201", code, first)
			}
			firstID, _ := first["id"].(string)
			// 2. The same key and the same token replay the stored reply: 200, same ID.
			code, out := write("m-1", rev)
			if code != http.StatusOK || out["id"] != firstID {
				t.Fatalf("2 same key same token = %d id %v, want 200 replaying %s", code, out["id"], firstID)
			}
			// 3. The same key with a different token: 409.
			code, out = write("m-1", tokenFor(tid, parsed.UpdatedAt, parsed.CommentNum, parsed.ReadAt.Add(time.Second)))
			if code != http.StatusConflict || out["code"] != "idempotency_conflict" {
				t.Fatalf("3 same key other token = %d %v, want 409 idempotency_conflict", code, out["code"])
			}
			// 4. A malformed token is refused before the key is looked up: 400, whatever the key.
			code, out = write("m-1", "not-a-token")
			if code != http.StatusBadRequest || out["code"] != "invalid_revision" {
				t.Fatalf("4 malformed token with used key = %d %v, want 400 invalid_revision", code, out["code"])
			}
			// 5. A used key with a well-formed token naming another ticket fails the match: 409.
			code, out = write("m-1", otherRev)
			if code != http.StatusConflict || out["code"] != "idempotency_conflict" {
				t.Fatalf("5 used key, token of another ticket = %d %v, want 409", code, out["code"])
			}
			// 6. A fresh key with a token naming another ticket is invalid: 400, and the key stays
			// unused, so a valid retry with it still writes.
			code, out = write("m-6", otherRev)
			if code != http.StatusBadRequest || out["code"] != "invalid_revision" {
				t.Fatalf("6 fresh key, token of another ticket = %d %v, want 400", code, out["code"])
			}
			code, out = write("m-6", rev)
			if code != http.StatusCreated {
				t.Fatalf("6 retry with the unused key = %d %v, want 201", code, out)
			}
			// 7. A fresh key with a comment number above the ticket's: 400.
			code, out = write("m-7", tokenFor(tid, parsed.UpdatedAt, 99, time.Now().UTC().Add(-time.Minute)))
			if code != http.StatusBadRequest || out["code"] != "invalid_revision" {
				t.Fatalf("7 comment number above ticket's = %d %v, want 400", code, out["code"])
			}
			// 8. A key first used on another ticket never replays here: 409.
			code, out = doRevisionKeyReq(t, ts, path+other+rt.path, tokAdmin, revActorX, "m-8", rt.body(otherRev))
			if code != http.StatusCreated {
				t.Fatalf("8 setup write on other ticket = %d %v, want 201", code, out)
			}
			code, out = write("m-8", rev)
			if code != http.StatusConflict || out["code"] != "idempotency_conflict" {
				t.Fatalf("8 key used on another ticket = %d %v, want 409", code, out["code"])
			}
			// 9. A key first used on the plain /comments route does not replay on the revision route: 409.
			code, out = doRevisionKeyReq(t, ts, path+tid+"/comments", tokAdmin, revActorX, "m-9", map[string]any{"body": "plain"})
			if code != http.StatusCreated {
				t.Fatalf("9 setup plain comment = %d %v, want 201", code, out)
			}
			code, out = write("m-9", rev)
			if code != http.StatusConflict || out["code"] != "idempotency_conflict" {
				t.Fatalf("9 key first used on /comments = %d %v, want 409", code, out["code"])
			}
			// 10. Clock set back before read_at: a used key replays with 200, and a fresh key with the
			// same token is refused with 400.
			h.SetClock(func() time.Time { return parsed.ReadAt.Add(-time.Hour) })
			t.Cleanup(func() { h.SetClock(nil) })
			code, out = write("m-1", rev)
			if code != http.StatusOK || out["id"] != firstID {
				t.Fatalf("10 replay after set-back = %d id %v, want 200 replaying %s", code, out["id"], firstID)
			}
			code, out = write("m-10", rev)
			if code != http.StatusBadRequest || out["code"] != "invalid_revision" {
				t.Fatalf("10 fresh key after set-back = %d %v, want 400", code, out["code"])
			}
		})
	}
}

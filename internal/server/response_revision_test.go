package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// doRevisionKeyReq is doBindingReq with an Idempotency-Key header.
func doRevisionKeyReq(t *testing.T, ts *httptest.Server, path, token, actor, key string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+path, io.Reader(bytes.NewReader(b)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// fileRevisionRequest files a decision request on gamma's board as actor and returns its ID.
func fileRevisionRequest(t *testing.T, ts *httptest.Server, actor string) string {
	t.Helper()
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", tokAdmin, actor, map[string]any{
		"project": "gamma", "kind": "question", "title": "need a decision", "type": "decision",
	})
	if code != http.StatusCreated {
		t.Fatalf("file request status = %d %v, want 201", code, out)
	}
	id, _ := out["id"].(string)
	return id
}

// fileRevisionApprovalRequest files an approval request in gamma and returns its ID.
func fileRevisionApprovalRequest(t *testing.T, ts *httptest.Server, actor string) string {
	t.Helper()
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", tokAdmin, actor, map[string]any{
		"project": "gamma", "kind": "question", "title": "need an approval", "type": "approval",
	})
	if code != http.StatusCreated {
		t.Fatalf("file approval request status = %d %v, want 201", code, out)
	}
	id, _ := out["id"].(string)
	return id
}

// TestResponseRevisionRouteRetryAndConflict covers response-revision: a new answer returns 201
// with seen_revision and changed_since_read, a same-key same-token retry replays with 200, a
// same-key different-token retry returns 409, and a malformed token returns 400 before any write.
func TestResponseRevisionRouteRetryAndConflict(t *testing.T) {
	t.Parallel()
	ts, _ := newRevisionE2EServer(t)
	id := fileRevisionRequest(t, ts, revActorX)
	rev := readRevision(t, ts, revActorX, id)

	path := "/v1/tickets/" + id + "/response-revision"
	body := map[string]any{"body": "answer", "outcome": "answered", "respondent": "human:owner", "revision": rev}
	code, out := doRevisionKeyReq(t, ts, path, tokAdmin, revActorX, "rr-1", body)
	if code != http.StatusCreated {
		t.Fatalf("first write status = %d body %v, want 201", code, out)
	}
	if out["seen_revision"] != rev {
		t.Fatalf("seen_revision = %v, want %s", out["seen_revision"], rev)
	}
	if _, ok := out["changed_since_read"]; !ok {
		t.Fatalf("response has no changed_since_read: %v", out)
	}

	code, out = doRevisionKeyReq(t, ts, path, tokAdmin, revActorX, "rr-1", body)
	if code != http.StatusOK {
		t.Fatalf("same key same token status = %d body %v, want 200", code, out)
	}

	other := map[string]any{"body": "answer", "outcome": "answered", "respondent": "human:owner", "revision": "ALPHA-1~2026-01-01T00:00:00Z~c9~2026-01-01T00:00:00Z"}
	code, out = doRevisionKeyReq(t, ts, path, tokAdmin, revActorX, "rr-1", other)
	if code != http.StatusConflict || out["code"] != "idempotency_conflict" {
		t.Fatalf("same key different token status = %d code = %v, want 409 idempotency_conflict", code, out["code"])
	}

	code, out = doBindingReq(t, ts, http.MethodPost, path, tokAdmin, revActorX, map[string]any{"body": "bad", "outcome": "answered", "respondent": "x", "revision": "not-a-token"})
	if code != http.StatusBadRequest || out["code"] != "invalid_revision" {
		t.Fatalf("malformed token status = %d code = %v, want 400 invalid_revision", code, out["code"])
	}
}

// TestResponseRevisionRouteMissingTicket checks an unknown ticket is a 404.
func TestResponseRevisionRouteMissingTicket(t *testing.T) {
	t.Parallel()
	ts, _ := newRevisionE2EServer(t)
	code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/GAMMA-999/response-revision", tokAdmin, revActorX, map[string]any{
		"body": "x", "outcome": "answered", "respondent": "x", "revision": "GAMMA-999~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z",
	})
	if code != http.StatusNotFound {
		t.Fatalf("missing ticket status = %d, want 404", code)
	}
}

// TestResponseRevisionRule4KeepsInterveningReply covers the §8.3 rule-4 fixture: A reads a
// request on X's board, B replies in the same second, then A responds with its read token. A's
// queue must still list the ticket, naming B's reply. Both filer and watcher variants run.
func TestResponseRevisionRule4KeepsInterveningReply(t *testing.T) {
	t.Parallel()
	for _, variant := range []string{"filer", "watcher"} {
		t.Run(variant, func(t *testing.T) {
			ts, h := newRevisionE2EServer(t)
			// An approval answered with changes_requested keeps the ticket open; an answered
			// decision would now resolve it, which hides it from the queue this test asserts on.
			var id string
			if variant == "filer" {
				id = fileRevisionApprovalRequest(t, ts, revActorA)
			} else {
				id = fileRevisionApprovalRequest(t, ts, revActorX)
				code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/watchers", tokAdmin, revActorX,
					map[string]any{"watchers": []string{revActorA}})
				if code != http.StatusOK {
					t.Fatalf("add watcher status = %d %v", code, out)
				}
			}
			rev := readRevision(t, ts, revActorA, id)
			replyID := postReply(t, ts, revActorB, id, "reply from beta, no mention")
			code, out := doRevisionKeyReq(t, ts, "/v1/tickets/"+id+"/response-revision", tokAdmin, revActorA, "rule4-"+variant,
				map[string]any{"body": "fix it", "outcome": "changes_requested", "respondent": "human:owner", "revision": rev})
			if code != http.StatusCreated {
				t.Fatalf("response-revision status = %d %v, want 201", code, out)
			}
			it := attentionFor(t, ts, "alpha", id)
			if it == nil {
				t.Fatalf("ticket %s is not in alpha's queue; B's reply %s was hidden by A's response", id, replyID)
			}
			parsed, err := model.ParseTicketRevision(rev)
			if err != nil {
				t.Fatalf("ParseTicketRevision: %v", err)
			}
			tk, _, err := h.GetTicket(id, "")
			if err != nil {
				t.Fatalf("GetTicket: %v", err)
			}
			if got := tk.SeenComments["alpha"]; got != parsed.CommentNum {
				t.Fatalf("seen_comments[alpha] = %d, want the read's comment number %d", got, parsed.CommentNum)
			}
			if it["reason"] != "unanswered_reply" || it["latest_comment_id"] != replyID {
				t.Fatalf("attention item = %v, want unanswered_reply naming %s", it, replyID)
			}
		})
	}
}

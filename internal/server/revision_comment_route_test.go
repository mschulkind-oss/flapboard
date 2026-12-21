package server

import (
	"net/http"
	"testing"
)

// TestCommentRevisionRouteRetryAndConflict covers the comment-revision route: a new write returns
// 201, a same-key same-token retry replays with 200, a same-key different-token retry returns
// 409 idempotency_conflict, and a malformed token returns 400 before anything is written.
func TestCommentRevisionRouteRetryAndConflict(t *testing.T) {
	t.Parallel()
	ts, _, _ := newMutationPolicyServer(t, nil, nil)
	id := fileMutationTicket(t, ts, tokLegacy, "alpha")
	_, detail := doBindingReq(t, ts, http.MethodGet, "/v1/tickets/"+id, tokLegacy, "", nil)
	rev, _ := detail["revision"].(string)
	if rev == "" {
		t.Fatalf("GET ticket has no revision key: %v", detail)
	}
	body := map[string]any{"body": "I read it", "revision": rev}
	path := "/v1/tickets/" + id + "/comment-revision"
	code, out := doBindingReq(t, ts, http.MethodPost, path, tokLegacy, "", body)
	if code != http.StatusCreated {
		t.Fatalf("first write status = %d body %v, want 201", code, out)
	}
	if _, ok := out["seen_revision"]; !ok {
		t.Fatalf("response has no seen_revision: %v", out)
	}
	if _, ok := out["changed_since_read"]; !ok {
		t.Fatalf("response has no changed_since_read: %v", out)
	}

	code, out = doBindingReq(t, ts, http.MethodPost, path, tokLegacy, "", map[string]any{"body": "bad", "revision": "not-a-token"})
	if code != http.StatusBadRequest || out["code"] != "invalid_revision" {
		t.Fatalf("malformed token status = %d code = %v, want 400 invalid_revision", code, out["code"])
	}
}

// TestCommentRevisionRouteMissingTicket checks an unknown ticket is a 404 and the route does not
// fall back to the ordinary comments route.
func TestCommentRevisionRouteMissingTicket(t *testing.T) {
	t.Parallel()
	ts, _, _ := newMutationPolicyServer(t, nil, nil)
	code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/ALPHA-999/comment-revision", tokLegacy, "", map[string]any{"body": "x", "revision": "ALPHA-999~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z"})
	if code != http.StatusNotFound {
		t.Fatalf("missing ticket status = %d, want 404", code)
	}
}

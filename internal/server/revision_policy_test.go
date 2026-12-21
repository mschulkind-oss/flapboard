package server

import (
	"net/http"
	"testing"
)

// TestRevisionRoutesEnforceTicketCommentPolicy checks that comment-revision and response-revision
// apply policy.ActionTicketComment like /comments and /responses, and refuse a viewer before the
// revision token is parsed (so a bad token from a denied caller is still a 403, not a 400).
func TestRevisionRoutesEnforceTicketCommentPolicy(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)

	code, reqOut := doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-rep", "", map[string]any{
		"project": "alpha", "kind": "question", "title": "need a decision", "type": "decision",
	})
	if code != http.StatusCreated {
		t.Fatalf("reporter request status = %d %v, want 201", code, reqOut)
	}
	id, _ := reqOut["id"].(string)

	// A viewer lacks ticket:comment: a malformed token still gets 403 policy_denied, not 400.
	for _, route := range []string{"/comment-revision", "/response-revision"} {
		code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+route, "tok-view", "", map[string]any{
			"body": "answer", "outcome": "answered", "respondent": "human:owner", "revision": "bogus",
		})
		if code != http.StatusForbidden || out["code"] != "policy_denied" {
			t.Fatalf("viewer %s = %d %v, want 403 policy_denied", route, code, out["code"])
		}
	}

	// A reporter may reply with a valid revision from a read.
	_, shown := doBindingReq(t, ts, http.MethodGet, "/v1/tickets/"+id, "tok-rep", "", nil)
	rev, _ := shown["revision"].(string)
	if rev == "" {
		t.Fatalf("GET ticket returned no revision: %v", shown)
	}
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/comment-revision", "tok-rep", "", map[string]any{
		"body": "hi", "revision": rev,
	})
	if code != http.StatusCreated {
		t.Fatalf("reporter comment-revision = %d %v, want 201", code, out)
	}

	// A maintainer may record a revision-bound response.
	_, shown = doBindingReq(t, ts, http.MethodGet, "/v1/tickets/"+id, "tok-maint", "", nil)
	rev, _ = shown["revision"].(string)
	code, out = doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/response-revision", "tok-maint", "", map[string]any{
		"body": "answer", "outcome": "answered", "respondent": "human:owner", "revision": rev,
	})
	if code != http.StatusCreated {
		t.Fatalf("maintainer response-revision = %d %v, want 201", code, out)
	}
}

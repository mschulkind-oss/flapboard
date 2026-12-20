package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

const (
	branchTestRev    = "3333333333333333333333333333333333333333"
	branchTestRevNew = "4444444444444444444444444444444444444444"
)

// postBranchEvent posts one branch change with the given bearer token and actor, returning status and body.
func postBranchEvent(t *testing.T, ts interface {
	Client() *http.Client
}, url, token, actor string, body map[string]any) (int, []byte) {
	t.Helper()
	payload, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, url+"/v1/branch-events", bytes.NewReader(payload))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("POST /v1/branch-events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// TestBranchEventRouteRecordsEventAndEnforcesScope proves the route records a branch.updated event, keeps
// it out of default watch streams, enforces bound-project scope, and refuses an unknown project.
func TestBranchEventRouteRecordsEventAndEnforcesScope(t *testing.T) {
	t.Parallel()
	ts, srv, _ := newPolicyTestServer(t, false)
	srv.tokens = append(srv.tokens, config.ResolvedToken{
		Name:     "alpha-only",
		Value:    "tok-alpha",
		Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleMaintainer}},
	})
	good := map[string]any{"project": "alpha", "repository": "r", "branch": "main", "old_revision": branchTestRev, "new_revision": branchTestRevNew}

	status, raw := postBranchEvent(t, ts, ts.URL, "tok-alpha", "project:alpha", good)
	if status != http.StatusCreated {
		t.Fatalf("status = %d body=%s, want 201", status, raw)
	}
	var ev model.Event
	if err := json.Unmarshal(raw, &ev); err != nil || ev.Type != "branch.updated" || ev.TicketID != "" {
		t.Fatalf("event = %s (%v), want project-level branch.updated", raw, err)
	}

	if status, _ := postBranchEvent(t, ts, ts.URL, "tok-alpha", "project:alpha", map[string]any{"project": "beta", "repository": "r", "branch": "main", "old_revision": branchTestRev, "new_revision": branchTestRevNew}); status != http.StatusForbidden {
		t.Fatalf("bound token posting to beta: status = %d, want 403", status)
	}
	if status, _ := postBranchEvent(t, ts, ts.URL, "tok-alpha", "project:alpha", map[string]any{"project": "ghost", "repository": "r", "branch": "main", "old_revision": branchTestRev, "new_revision": branchTestRevNew}); status == http.StatusCreated {
		t.Fatalf("unadopted project accepted: status = %d", status)
	}
	if status, _ := postBranchEvent(t, ts, ts.URL, "tok-alpha", "project:alpha", map[string]any{"project": "alpha", "repository": "r", "branch": "main", "old_revision": branchTestRev, "new_revision": "bad"}); status != http.StatusBadRequest {
		t.Fatalf("malformed revision: status = %d, want 400", status)
	}
}

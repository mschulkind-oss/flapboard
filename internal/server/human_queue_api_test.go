package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func ptr64(v int64) *int64 { return &v }

func fileRequestAs(t *testing.T, ts *httptest.Server, token, project, title string, rank any) string {
	t.Helper()
	body := map[string]any{"project": project, "kind": "question", "title": title, "type": "decision"}
	if rank != nil {
		body["human_rank"] = rank
	}
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", token, "", body)
	if code != http.StatusCreated {
		t.Fatalf("file %s = %d %v", title, code, out)
	}
	id, _ := out["id"].(string)
	return id
}

func needsYouIDs(t *testing.T, out map[string]any, key string) []string {
	t.Helper()
	items, _ := out[key].([]any)
	var ids []string
	for _, it := range items {
		m, _ := it.(map[string]any)
		ids = append(ids, m["id"].(string))
	}
	return ids
}

func TestAttentionHumanModeReturnsNeedsYou(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	id := fileRequestAs(t, ts, "tok-rep", "alpha", "queued", nil)
	code, out := doBindingReq(t, ts, http.MethodGet, "/v1/attention?human=1", "tok-rep", "", nil)
	if code != http.StatusOK {
		t.Fatalf("human attention = %d %v, want 200", code, out)
	}
	if _, ok := out["tickets"]; ok {
		t.Fatalf("human attention must not use the legacy tickets key: %v", out)
	}
	if got := needsYouIDs(t, out, "needs_you"); len(got) != 1 || got[0] != id {
		t.Fatalf("needs_you = %v, want [%s]", got, id)
	}
}

func TestAttentionHumanProjectIntersectsTokenScope(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	alpha := fileRequestAs(t, ts, "tok-rep", "alpha", "alpha-req", nil)
	beta, _, err := h.FileRequest(hub.FileRequestInput{
		Ticket:    hub.CreateTicketInput{Project: "beta", Kind: "question", Title: "beta-req", Actor: "a"},
		Type:      model.RequestTypeAction,
		Principal: "participant:beta-bot",
	})
	if err != nil {
		t.Fatalf("file beta request: %v", err)
	}
	// tok-alpha is scoped to alpha: asking for beta must intersect to an empty queue, not widen it.
	code, out := doBindingReq(t, ts, http.MethodGet, "/v1/attention?human=1&project=beta", "tok-alpha", "", nil)
	if code == http.StatusOK && len(needsYouIDs(t, out, "needs_you")) != 0 {
		t.Fatalf("beta under alpha scope leaked beta requests: %v", out)
	} else if code != http.StatusOK && code != http.StatusForbidden {
		t.Fatalf("beta under alpha scope = %d %v, want empty or 403", code, out)
	}
	code, out = doBindingReq(t, ts, http.MethodGet, "/v1/attention?human=1", "tok-alpha", "", nil)
	if ids := needsYouIDs(t, out, "needs_you"); code != http.StatusOK || len(ids) != 1 || ids[0] != alpha {
		t.Fatalf("alpha scoped queue = %d %v, want only %s", code, out, alpha)
	}
	for _, suffix := range []string{"", "/graph"} {
		for id, want := range map[string]int{alpha: http.StatusOK, beta.ID: http.StatusNotFound} {
			code, out := doBindingReq(t, ts, http.MethodGet, "/v1/tickets/"+id+suffix, "tok-alpha", "", nil)
			if code != want {
				t.Errorf("%s%s under alpha scope = %d %v, want %d", id, suffix, code, out, want)
			}
		}
	}
}

func TestPlainAttentionForBoundTokenKeepsLegacyBody(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	// A token bound to alpha supplies the project scope, so the legacy ordinary attention body applies.
	code, out := doBindingReq(t, ts, http.MethodGet, "/v1/attention", "tok-rep", "", nil)
	if code != http.StatusOK {
		t.Fatalf("bound plain attention = %d %v, want 200", code, out)
	}
	if _, ok := out["items"]; !ok {
		t.Fatalf("legacy attention body lost items key: %v", out)
	}
	if _, ok := out["needs_you"]; ok {
		t.Fatalf("legacy attention body gained needs_you: %v", out)
	}
}

func TestTicketListSelfFiledRequiresRequests(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	code, out := doBindingReq(t, ts, http.MethodGet, "/v1/tickets?self_filed=1", "tok-rep", "", nil)
	if code != http.StatusBadRequest {
		t.Fatalf("self_filed without requests = %d %v, want 400", code, out)
	}
}

func TestTicketListRequestsLimitAppliesAfterReadGate(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	// A higher-ranked beta request is unreadable to tok-rep; it must not consume the limit.
	if _, _, err := h.FileRequest(hub.FileRequestInput{
		Ticket:    hub.CreateTicketInput{Project: "beta", Kind: "question", Title: "hidden", Actor: "a", HumanRank: ptr64(0)},
		Type:      model.RequestTypeDecision,
		Principal: "participant:beta-bot",
	}); err != nil {
		t.Fatalf("file hidden request: %v", err)
	}
	first := fileRequestAs(t, ts, "tok-rep", "alpha", "first", int64(5))
	fileRequestAs(t, ts, "tok-rep", "alpha", "second", int64(6))
	code, out := doBindingReq(t, ts, http.MethodGet, "/v1/tickets?requests=1&limit=1", "tok-rep", "", nil)
	if code != http.StatusOK {
		t.Fatalf("requests list = %d %v", code, out)
	}
	if got := needsYouIDs(t, out, "tickets"); len(got) != 1 || got[0] != first {
		t.Fatalf("limit=1 returned %v, want [%s]", got, first)
	}
}

func TestCompositeChangesSetClearAndNoOpRank(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	id := fileRequestAs(t, ts, "tok-maint", "alpha", "composite", nil)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/changes", "tok-maint", "", map[string]any{
		"comment": "rank it", "human_rank": -2,
	})
	if code != http.StatusOK || out["human_rank"] != float64(-2) {
		t.Fatalf("composite set = %d %v, want human_rank -2", code, out)
	}
	code, out = doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/changes", "tok-maint", "", map[string]any{
		"comment": "reprioritise", "priority": "high",
	})
	if code != http.StatusOK || out["human_rank"] != float64(-2) {
		t.Fatalf("composite no-op rank = %d %v, want unchanged -2", code, out)
	}
	code, out = doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/changes", "tok-maint", "", map[string]any{
		"comment": "unrank", "human_rank": nil,
	})
	if code != http.StatusOK {
		t.Fatalf("composite clear = %d %v", code, out)
	}
	if _, ok := out["human_rank"]; ok {
		t.Fatalf("cleared composite still emits human_rank: %v", out["human_rank"])
	}
}

func TestHumanRankPolicyMaintainVersusUpdate(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	req := fileRequestAs(t, ts, "tok-rep", "alpha", "maintained", nil)
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+req, "tok-rep", "", map[string]any{"human_rank": 3}); code != http.StatusOK {
		t.Fatalf("requester rank on own request = %d %v, want 200 via request:maintain", code, out)
	}
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+req, "tok-view", "", map[string]any{"human_rank": 4}); code != http.StatusForbidden {
		t.Fatalf("viewer rank = %d %v, want 403", code, out)
	}
	_, plain := fileAlpha(t, ts, "tok-rep", "")
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+plain, "tok-rep", "", map[string]any{"human_rank": 3}); code != http.StatusForbidden {
		t.Fatalf("reporter rank on unrelated ticket = %d %v, want 403 (ticket:update)", code, out)
	}
}

func TestHumanRankStrictJSONRejectsMalformedOnCreateAndPatch(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	id := fileRequestAs(t, ts, "tok-maint", "alpha", "strict", nil)
	bad := []any{1.5, true, "4", []int{1}, map[string]int{"x": 1}}
	for _, v := range bad {
		if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-maint", "", map[string]any{"human_rank": v}); code != http.StatusBadRequest {
			t.Fatalf("patch human_rank %v = %d %v, want 400", v, code, out)
		}
		if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-maint", "", map[string]any{
			"project": "alpha", "kind": "question", "title": "bad", "type": "decision", "human_rank": v,
		}); code != http.StatusBadRequest {
			t.Fatalf("create human_rank %v = %d %v, want 400", v, code, out)
		}
	}
}

func TestHumanRankIntegerRangeRejectsOverflow(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	id := fileRequestAs(t, ts, "tok-maint", "alpha", "overflow", nil)
	for _, raw := range []string{"9223372036854775808", "-9223372036854775809"} {
		req, _ := http.NewRequest(http.MethodPatch, ts.URL+"/v1/tickets/"+id, strings.NewReader(`{"human_rank":`+raw+`}`))
		req.Header.Set("Authorization", "Bearer tok-maint")
		req.Header.Set("Content-Type", "application/json")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("patch: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("human_rank %s = %d, want 400", raw, resp.StatusCode)
		}
	}
}

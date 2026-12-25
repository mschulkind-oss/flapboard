package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestRequestRoutesEnforceFileAndCommentPolicy(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)

	// Viewer lacks ticket:file, so filing a request is denied.
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-view", "", map[string]any{
		"project": "alpha", "kind": "question", "title": "need a decision", "type": "decision",
	})
	if code != http.StatusForbidden || out["code"] != "policy_denied" {
		t.Fatalf("viewer request status = %d %v, want 403 policy_denied", code, out["code"])
	}

	// Reporter may file a request; the requester is the authenticated principal, recorded on the request.
	code, out = doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-rep", "", map[string]any{
		"project": "alpha", "kind": "question", "title": "need a decision", "type": "decision",
	})
	if code != http.StatusCreated {
		t.Fatalf("reporter request status = %d %v, want 201", code, out)
	}
	req, _ := out["request"].(map[string]any)
	if req == nil || req["type"] != "decision" || req["requester"] == "" {
		t.Fatalf("request block = %v, want type decision with a requester", out["request"])
	}
	id, _ := out["id"].(string)

	// A viewer may not record a response (no ticket:comment).
	code, out = doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/responses", "tok-view", "", map[string]any{
		"body": "answer", "outcome": "answered",
	})
	if code != http.StatusForbidden || out["code"] != "policy_denied" {
		t.Fatalf("viewer response status = %d %v, want 403 policy_denied", code, out["code"])
	}
	code, out = doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/responses", "tok-maint", "", map[string]any{
		"body": "answer", "outcome": "answered", "respondent": "human:owner",
	})
	if code != http.StatusCreated {
		t.Fatalf("maintainer response status = %d %v, want 201", code, out)
	}
	if resp, _ := out["response"].(map[string]any); resp == nil || resp["outcome"] != "answered" {
		t.Fatalf("response block = %v, want outcome answered", out["response"])
	}
}

func TestOrdinaryRoutesRejectReservedRecordKeys(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	for _, key := range []string{"request", "response", "requester", "recorder"} {
		code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets", "tok-maint", "", map[string]any{
			"project": "alpha", "kind": "task", "title": "reserved", key: "x",
		})
		if code != http.StatusBadRequest || out["code"] != "reserved_key" {
			t.Fatalf("POST /v1/tickets with %q = %d %v, want 400 reserved_key", key, code, out["code"])
		}
	}
	_, id := fileAlpha(t, ts, "tok-maint", "")
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/comments", "tok-maint", "", map[string]any{
		"body": "hi", "response": map[string]any{"outcome": "granted"},
	})
	if code != http.StatusBadRequest || out["code"] != "reserved_key" {
		t.Fatalf("comment with response key = %d %v, want 400 reserved_key", code, out["code"])
	}
}

func TestRequestUnfulfilledMapsTo409(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-rep", "", map[string]any{
		"project": "alpha", "kind": "question", "title": "unanswered", "type": "approval",
	})
	if code != http.StatusCreated {
		t.Fatalf("file request = %d %v", code, out)
	}
	id, _ := out["id"].(string)
	code, out = doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-maint", "", map[string]any{"status": "resolved"})
	if code != http.StatusConflict || out["code"] != "request_unfulfilled" {
		t.Fatalf("resolve unanswered request = %d %v, want 409 request_unfulfilled", code, out["code"])
	}
}

func TestRequestMaintainFallbackOnlyForRequester(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-rep", "", map[string]any{
		"project": "alpha", "kind": "question", "title": "fallback", "type": "decision",
	})
	if code != http.StatusCreated {
		t.Fatalf("file request = %d %v", code, out)
	}
	id, _ := out["id"].(string)

	// The requester may maintain request fields through the fallback.
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-rep", "", map[string]any{"title": "fallback renamed"}); code != http.StatusOK {
		t.Fatalf("requester PATCH request fields = %d %v, want 200", code, out)
	}
	// A key outside the request-only set is never covered by the fallback.
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-rep", "", map[string]any{"add_depends_on": []string{"ALPHA-1"}}); code != http.StatusForbidden || out["code"] != "policy_denied" {
		t.Fatalf("requester PATCH non-request key = %d %v, want 403 policy_denied", code, out["code"])
	}
	// Maintainer ticket:update still works on the same ticket.
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-maint", "", map[string]any{"priority": "high"}); code != http.StatusOK {
		t.Fatalf("maintainer PATCH = %d %v, want 200", code, out)
	}
}

func TestRequestResolvesOnlyAfterFulfillingResponse(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-rep", "", map[string]any{
		"project": "alpha", "kind": "question", "title": "approve", "type": "approval",
	})
	if code != http.StatusCreated {
		t.Fatalf("file request = %d %v", code, out)
	}
	id, _ := out["id"].(string)
	// A refusal is not fulfilling for an approval, so resolving stays refused.
	if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/responses", "tok-maint", "", map[string]any{
		"body": "no", "outcome": "refused", "respondent": "human:owner",
	}); code != http.StatusCreated {
		t.Fatalf("record refusal = %d %v", code, out)
	}
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-maint", "", map[string]any{"status": "resolved"}); code != http.StatusConflict || out["code"] != "request_unfulfilled" {
		t.Fatalf("resolve after refusal = %d %v, want 409 request_unfulfilled", code, out["code"])
	}
	if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/responses", "tok-maint", "", map[string]any{
		"body": "yes", "outcome": "granted", "respondent": "human:owner",
	}); code != http.StatusCreated {
		t.Fatalf("record grant = %d %v", code, out)
	}
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-maint", "", map[string]any{"status": "resolved"}); code != http.StatusOK {
		t.Fatalf("resolve after grant = %d %v, want 200", code, out)
	}
}

func TestResponsesRejectPublicVisibility(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-rep", "", map[string]any{
		"project": "alpha", "kind": "question", "title": "public", "type": "decision",
	})
	if code != http.StatusCreated {
		t.Fatalf("file request = %d %v", code, out)
	}
	id, _ := out["id"].(string)
	code, out = doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/responses", "tok-maint", "", map[string]any{
		"body": "answer", "outcome": "answered", "respondent": "human:owner", "visibility": "public",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("public response = %d %v, want 400", code, out)
	}
}

func TestHiddenRecorderAndRequesterRedactedOnDetail(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	// A principal in beta filed and answered a request on alpha. The alpha-scoped viewer cannot read beta.
	tk, _, err := h.FileRequest(hub.FileRequestInput{
		Ticket:    hub.CreateTicketInput{Project: "alpha", Kind: "question", Title: "hidden requester", Actor: "test"},
		Type:      "decision",
		Principal: "project:beta",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	if _, _, _, err := h.RecordResponse(tk.ID, hub.RecordResponseInput{
		Comment:    hub.AddCommentInput{Body: "answer", Actor: "test"},
		Outcome:    "answered",
		Respondent: "human:owner",
		Principal:  "project:beta",
	}); err != nil {
		t.Fatalf("RecordResponse: %v", err)
	}
	code, out := doBindingReq(t, ts, http.MethodGet, "/v1/tickets/"+tk.ID, "tok-alpha", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET ticket = %d %v", code, out)
	}
	req, _ := out["request"].(map[string]any)
	if req == nil || req["requester"] != "" || req["type"] != "decision" || req["latest_outcome"] != "answered" {
		t.Fatalf("request block = %v, want requester withheld with type and latest_outcome kept", out["request"])
	}
	comments, _ := out["comments"].([]any)
	if len(comments) == 0 {
		t.Fatalf("ticket detail has no comments: %v", out)
	}
	resp, _ := comments[len(comments)-1].(map[string]any)["response"].(map[string]any)
	if resp == nil || resp["recorder"] != "" || resp["outcome"] != "answered" || resp["respondent"] != "human:owner" {
		t.Fatalf("response block = %v, want recorder withheld with outcome and respondent kept", resp)
	}
	// The list route applies the same gate to the request block.
	if code, out := doBindingReq(t, ts, http.MethodGet, "/v1/tickets?project=alpha", "tok-alpha", "", nil); code != http.StatusOK {
		t.Fatalf("list tickets = %d %v", code, out)
	} else if strings.Contains(fmt.Sprint(out), "project:beta") {
		t.Fatalf("list leaks hidden requester: %v", out)
	}
	// Redaction never touches the canonical record.
	stored, _, err := h.GetTicket(tk.ID, "")
	if err != nil || stored.Request == nil || stored.Request.Requester != "project:beta" {
		t.Fatalf("stored requester = %+v, err %v; want unchanged project:beta", stored.Request, err)
	}
}

func TestRequestMaintainFallbackCarriesExplicitRules(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-rep", "", map[string]any{
		"project": "alpha", "kind": "question", "title": "ruled", "type": "decision",
	})
	if code != http.StatusCreated {
		t.Fatalf("file request = %d %v", code, out)
	}
	id, _ := out["id"].(string)
	requester, _ := out["request"].(map[string]any)["requester"].(string)
	if requester == "" {
		t.Fatalf("requester missing from filed request: %v", out)
	}
	// An explicit deny naming ticket:update also refuses the request:maintain fallback.
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "rep-no-update", Principals: []string{requester}, Actions: []string{"ticket:update"}, Effect: "deny",
	})
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-rep", "", map[string]any{"title": "denied"}); code != http.StatusForbidden || out["code"] != "policy_denied" {
		t.Fatalf("requester PATCH under deny = %d %v, want 403 policy_denied", code, out)
	}
	// A require_human rule refuses the fallback for a caller that is not a verified human.
	h.Config().Policy.Rules = []model.PolicyRule{{
		ID: "rep-human-update", Principals: []string{requester}, Actions: []string{"ticket:update"}, Effect: "require_human",
	}}
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-rep", "", map[string]any{"title": "human"}); code != http.StatusForbidden || out["code"] != "human_approval_required" {
		t.Fatalf("requester PATCH under require_human = %d %v, want 403 human_approval_required", code, out)
	}
}

func TestResponseRouteStatusContract(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	file := func(typ string) string {
		code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-rep", "", map[string]any{
			"project": "alpha", "kind": "question", "title": "ask", "type": typ,
		})
		if code != http.StatusCreated {
			t.Fatalf("file request = %d %v", code, out)
		}
		id, _ := out["id"].(string)
		return id
	}
	// Default: a fulfilling outcome resolves; the response carries the ticket and resulting_status.
	id := file("action")
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/responses", "tok-maint", "", map[string]any{
		"body": "done", "outcome": "completed", "respondent": "human:owner",
	})
	if code != http.StatusCreated {
		t.Fatalf("record completed = %d %v", code, out)
	}
	if out["resulting_status"] != "resolved" {
		t.Fatalf("resulting_status = %v, want resolved", out["resulting_status"])
	}
	if tk, _ := out["ticket"].(map[string]any); tk == nil || tk["status"] != "resolved" {
		t.Fatalf("ticket = %v, want resolved ticket", out["ticket"])
	}
	// keep_open: the status stays, and resulting_status is absent because no transition occurred.
	id = file("action")
	code, out = doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/responses", "tok-maint", "", map[string]any{
		"body": "progress", "outcome": "completed", "respondent": "human:owner", "keep_open": true,
	})
	if code != http.StatusCreated {
		t.Fatalf("record keep_open = %d %v", code, out)
	}
	if _, ok := out["resulting_status"]; ok {
		t.Fatalf("resulting_status present without a transition: %v", out)
	}
	if tk, _ := out["ticket"].(map[string]any); tk == nil || tk["status"] != "open" {
		t.Fatalf("ticket = %v, want open ticket", out["ticket"])
	}
}

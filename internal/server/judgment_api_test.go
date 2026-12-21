package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func postJudgmentRequest(t *testing.T, client *http.Client, url, token, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("X-Actor", "project:proj/agent")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func TestJudgmentRequestBearerCreateAndHostResolveOnce(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	tk := createGateTicket(t, h, "o/r#90", "feature", "Design me", "Details", "github:user", string(lifecycle.StateTriaging))
	createURL := ts.URL + "/v1/tickets/" + tk.ID + "/judgment-requests"

	if code, raw := postJudgmentRequest(t, ts.Client(), createURL, "", `{"action":"design","summary":"s"}`); code != http.StatusUnauthorized {
		t.Fatalf("anonymous create = %d (%s), want 401", code, raw)
	}
	if code, raw := postJudgmentRequest(t, ts.Client(), createURL, "agent-tok", `{"action":"design","summary":"s","requester":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d (%s), want 400", code, raw)
	}
	code, raw := postJudgmentRequest(t, ts.Client(), createURL, "agent-tok", `{"action":"design","summary":"needs a look"}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d (%s), want 201", code, raw)
	}
	var created struct {
		JudgmentRequest model.JudgmentRequest `json:"judgment_request"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	rid := created.JudgmentRequest.ID

	listReq, _ := http.NewRequest(http.MethodGet, createURL, nil)
	listReq.Header.Set("Authorization", "Bearer agent-tok")
	get, err := ts.Client().Do(listReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = get.Body.Close()
	if get.StatusCode != http.StatusOK {
		t.Fatalf("list = %d, want 200", get.StatusCode)
	}

	resolve := ts.URL + "/ui/outbox/tickets/" + tk.DisplayID() + "/judgment/" + rid + "/approve"
	// Bearer-only callers cannot resolve: the cookie-only guard refuses them.
	bearerReq, _ := http.NewRequest(http.MethodPost, resolve, strings.NewReader(url.Values{}.Encode()))
	bearerReq.Header.Set("Authorization", "Bearer agent-tok")
	bearerReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	br, err := ts.Client().Do(bearerReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = br.Body.Close()
	if br.StatusCode != http.StatusForbidden {
		t.Fatalf("bearer resolve = %d, want 403", br.StatusCode)
	}

	human := mintHumanSessionClient(t, ts, srv)
	first, err := human.PostForm(resolve, url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Body.Close()
	if first.StatusCode != http.StatusSeeOther {
		t.Fatalf("host approve = %d, want 303", first.StatusCode)
	}
	second, err := human.PostForm(resolve, url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	_ = second.Body.Close()
	if second.StatusCode == http.StatusSeeOther {
		t.Fatalf("second resolution succeeded; must resolve exactly once")
	}
}

func postJudgmentRoute(t *testing.T, client *http.Client, u, token string, form url.Values) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp
}

func errorCode(t *testing.T, raw []byte) string {
	t.Helper()
	var e struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatalf("decode error body %q: %v", raw, err)
	}
	return e.Code
}

func TestJudgmentRequestRefusalsDoNotLeakPolicy(t *testing.T) {
	t.Parallel()
	pol := model.PolicyConfig{Rules: []model.PolicyRule{{
		ID:      "secret-rule-id",
		Effect:  "forbid",
		Actions: []string{"gate:build"},
		Reason:  "SECRET-RATIONALE-TEXT",
	}}}
	h, _, ts := newOutboxGateTestServerPolicy(t, pol)
	tk := createGateTicket(t, h, "o/r#91", "feature", "Feature", "Body", "github:user", string(lifecycle.StateTriaging))
	u := ts.URL + "/v1/tickets/" + tk.ID + "/judgment-requests"

	code, raw := postJudgmentRequest(t, ts.Client(), u, "agent-tok", `{"action":"bogus","summary":"s"}`)
	if code != http.StatusBadRequest || errorCode(t, raw) != "invalid_judgment_request" {
		t.Fatalf("bad action = %d %s, want 400 invalid_judgment_request", code, raw)
	}
	code, raw = postJudgmentRequest(t, ts.Client(), u, "agent-tok", `{"action":"design","summary":"   "}`)
	if code != http.StatusBadRequest || errorCode(t, raw) != "invalid_judgment_request" {
		t.Fatalf("blank summary = %d %s, want 400", code, raw)
	}
	code, raw = postJudgmentRequest(t, ts.Client(), ts.URL+"/v1/tickets/PROJ-999/judgment-requests", "agent-tok", `{"action":"design","summary":"s"}`)
	if code != http.StatusNotFound || errorCode(t, raw) != "not_found" {
		t.Fatalf("unknown ticket = %d %s, want 404", code, raw)
	}
	code, raw = postJudgmentRequest(t, ts.Client(), u, "", `{"action":"design","summary":"s"}`)
	if code != http.StatusUnauthorized {
		t.Fatalf("anonymous = %d %s, want 401", code, raw)
	}
	// An explicit deny on gate:build refuses escalation with a generic message: the rule's
	// rationale and ID must not reach the agent.
	code, raw = postJudgmentRequest(t, ts.Client(), u, "agent-tok", `{"action":"build","summary":"s"}`)
	if code != http.StatusForbidden || errorCode(t, raw) != "policy_denied" {
		t.Fatalf("explicit deny = %d %s, want 403 policy_denied", code, raw)
	}
	for _, leak := range []string{"SECRET-RATIONALE-TEXT", "secret-rule-id"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("refusal leaks %q: %s", leak, raw)
		}
	}
}

func TestJudgmentOutboxSingleCardAndCounts(t *testing.T) {
	t.Parallel()
	h, _, ts := newOutboxGateTestServer(t)
	build := createGateTicket(t, h, "o/r#92", "feature", "Build me", "Body", "github:user", string(lifecycle.StateTriaging))
	design := createGateTicket(t, h, "o/r#93", "feature", "Design me", "Body", "github:user", string(lifecycle.StateTriaging))
	bu := ts.URL + "/v1/tickets/" + build.ID + "/judgment-requests"
	du := ts.URL + "/v1/tickets/" + design.ID + "/judgment-requests"

	code, raw := postJudgmentRequest(t, ts.Client(), bu, "agent-tok", `{"action":"build","summary":"build it?","recommendation":"yes"}`)
	if code != http.StatusCreated {
		t.Fatalf("build request = %d %s, want 201", code, raw)
	}
	code, raw = postJudgmentRequest(t, ts.Client(), du, "agent-tok", `{"action":"design","summary":"draft design"}`)
	if code != http.StatusCreated {
		t.Fatalf("design request = %d %s, want 201", code, raw)
	}

	view := getOutboxGateView(t, ts.Client(), ts)
	if view.JudgmentRequestsUnavailable {
		t.Fatal("judgment requests reported unavailable on a healthy hub")
	}
	if len(view.DesignJudgmentItems) != 1 || view.DesignJudgmentItems[0].Ticket.ID != design.ID {
		t.Fatalf("design items = %+v, want one for %s", view.DesignJudgmentItems, design.ID)
	}
	if view.DesignJudgmentItems[0].Request.Action != model.JudgmentActionDesign {
		t.Fatalf("design item action = %q", view.DesignJudgmentItems[0].Request.Action)
	}
	cards := 0
	for _, c := range view.BuildApprovalItems {
		if c.Ticket.ID == build.ID {
			cards++
			if c.PendingBuildRequest == nil {
				t.Fatal("build card lacks attached pending request")
			}
		}
	}
	if cards != 1 {
		t.Fatalf("build ticket rendered %d cards, want 1", cards)
	}
	if view.TotalPending < 1+len(view.DesignJudgmentItems) {
		t.Fatalf("TotalPending = %d, must count design items", view.TotalPending)
	}
}

func TestJudgmentHostResolutionAuthority(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	tk := createGateTicket(t, h, "o/r#94", "feature", "Design me", "Body", "github:user", string(lifecycle.StateTriaging))
	u := ts.URL + "/v1/tickets/" + tk.ID + "/judgment-requests"
	code, raw := postJudgmentRequest(t, ts.Client(), u, "agent-tok", `{"action":"design","summary":"draft"}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d %s", code, raw)
	}
	var created struct {
		JudgmentRequest model.JudgmentRequest `json:"judgment_request"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatal(err)
	}
	rid := created.JudgmentRequest.ID
	resolve := ts.URL + "/ui/outbox/tickets/" + tk.DisplayID() + "/judgment/" + rid + "/"

	// Bearer-only resolution is refused with the settled code.
	resp := postJudgmentRoute(t, ts.Client(), resolve+"approve", "agent-tok", url.Values{})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bearer approve = %d, want 403", resp.StatusCode)
	}

	human := mintHumanSessionClient(t, ts, srv)
	// Cross-origin resolution is refused even with a host session.
	req, _ := http.NewRequest(http.MethodPost, resolve+"approve", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	cross, err := human.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = cross.Body.Close()
	if cross.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-origin approve = %d, want 403", cross.StatusCode)
	}

	first := postJudgmentRoute(t, human, resolve+"approve", "", url.Values{})
	if first.StatusCode != http.StatusSeeOther {
		t.Fatalf("host approve = %d, want 303", first.StatusCode)
	}
	second := postJudgmentRoute(t, human, resolve+"decline", "", url.Values{})
	if second.StatusCode == http.StatusSeeOther {
		t.Fatal("second resolution succeeded; must resolve exactly once")
	}
}

func TestJudgmentHostDeferAndDecline(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	tk := createGateTicket(t, h, "o/r#95", "feature", "Design me", "Body", "github:user", string(lifecycle.StateTriaging))
	u := ts.URL + "/v1/tickets/" + tk.ID + "/judgment-requests"
	human := mintHumanSessionClient(t, ts, srv)
	for _, outcome := range []string{"defer", "decline"} {
		code, raw := postJudgmentRequest(t, ts.Client(), u, "agent-tok", `{"action":"design","summary":"draft"}`)
		if code != http.StatusCreated {
			t.Fatalf("create = %d %s", code, raw)
		}
		var created struct {
			JudgmentRequest model.JudgmentRequest `json:"judgment_request"`
		}
		if err := json.Unmarshal(raw, &created); err != nil {
			t.Fatal(err)
		}
		resp := postJudgmentRoute(t, human, ts.URL+"/ui/outbox/tickets/"+tk.DisplayID()+"/judgment/"+created.JudgmentRequest.ID+"/"+outcome, "", url.Values{})
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("%s = %d, want 303", outcome, resp.StatusCode)
		}
		// A decided request cannot be decided again.
		again := postJudgmentRoute(t, human, ts.URL+"/ui/outbox/tickets/"+tk.DisplayID()+"/judgment/"+created.JudgmentRequest.ID+"/approve", "", url.Values{})
		if again.StatusCode == http.StatusSeeOther {
			t.Fatalf("replay after %s succeeded", outcome)
		}
	}
}

// TestJudgmentQueryFailureIsUnavailableNotZero proves a failed pending-judgment read is reported as
// unavailable on the Outbox view and sidebar, never as an authoritative empty queue.
func TestJudgmentQueryFailureIsUnavailableNotZero(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	design := createGateTicket(t, h, "o/r#94", "feature", "Design me", "Body", "github:user", string(lifecycle.StateTriaging))
	code, raw := postJudgmentRequest(t, ts.Client(), ts.URL+"/v1/tickets/"+design.ID+"/judgment-requests", "agent-tok", `{"action":"design","summary":"draft design"}`)
	if code != http.StatusCreated {
		t.Fatalf("design request = %d %s, want 201", code, raw)
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/ui/outbox", nil)
	gate := srv.newWebReadGateForRequest(req)
	wa := srv.newWebAggregates(gate)
	if err := h.Index().Close(); err != nil {
		t.Fatalf("close index: %v", err)
	}
	sel := srv.outboxSelectionFor(wa)
	if sel.judgmentErr == nil {
		t.Fatal("failed judgment query was not recorded as an error")
	}
	if len(sel.designJudgments) != 0 {
		t.Fatalf("design items = %d on failed query, want none", len(sel.designJudgments))
	}
	page := srv.outboxPageData(wa)
	if !page.JudgmentRequestsUnavailable {
		t.Fatal("Outbox view reported a failed judgment query as an authoritative empty queue")
	}
	sidebar, _ := srv.buildUnifiedSidebarFor(req, "", gate, wa)
	if !sidebar.OutboxUnavailable {
		t.Fatal("sidebar OutboxUnavailable did not retain the failed judgment query")
	}
}

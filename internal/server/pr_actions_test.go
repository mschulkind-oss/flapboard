package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// recordingPRMutator records ReplyPR bodies so approval side effects can be asserted.
type recordingPRMutator struct {
	replies []string
}

func (m *recordingPRMutator) ReplyPR(_ context.Context, _ model.ExternalRef, body string) (hub.ExternalPublishResult, error) {
	m.replies = append(m.replies, body)
	return hub.ExternalPublishResult{ExternalID: "1", ExternalURL: "https://github.com/o/r/pull/9#c1"}, nil
}
func (m *recordingPRMutator) SubmitReview(context.Context, model.ExternalRef, string, string, string) error {
	return nil
}
func (m *recordingPRMutator) MergePR(context.Context, model.ExternalRef, string, string) error {
	return nil
}
func (m *recordingPRMutator) ClosePR(context.Context, model.ExternalRef) error { return nil }
func (m *recordingPRMutator) ApproveForkCI(context.Context, model.ExternalRef, string) error {
	return nil
}
func (m *recordingPRMutator) CreatePR(context.Context, string, string, string, string, string) (hub.PRCreateResult, error) {
	return hub.PRCreateResult{}, nil
}

// postHumanForm posts a form to a human-gated route using a cookie-bearing client.
func postHumanForm(t *testing.T, client *http.Client, ts *httptest.Server, path string, form url.Values) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	return resp
}

func createPendingReply(t *testing.T, ts *httptest.Server, ticketID, sha, body string) model.PRAction {
	t.Helper()
	created := doJSON(t, ts, http.MethodPost, "/v1/tickets/"+ticketID+"/pr-actions", "agent-tok", "agent",
		`{"type":"reply","head_sha":"`+sha+`","body":"`+body+`"}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, body=%s", created.StatusCode, readBody(t, created))
	}
	var action model.PRAction
	decodeJSONBody(t, created, &action)
	return action
}

func TestPRActionHumanApproveRejectCookieAndStale409(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	mut := &recordingPRMutator{}
	h.SetPRMutator(mut)
	human := mintHumanSessionClient(t, ts, srv)

	// Approve with a human cookie and an edited body: 303 and the edited body is posted.
	tk := createPRGateTicket(t, h, "o/r#9", strings.Repeat("a", 40))
	approved := createPendingReply(t, ts, tk.ID, strings.Repeat("a", 40), "draft")
	resp := postHumanForm(t, human, ts, "/ui/outbox/pr-actions/"+approved.ID+"/approve",
		url.Values{"body": {"edited reply"}, "redirect": {"/outbox"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("approve status = %d, want 303; body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()
	if len(mut.replies) != 1 || mut.replies[0] != "edited reply" {
		t.Fatalf("mutator replies = %v, want [edited reply]", mut.replies)
	}

	// Reject a pending action with a human cookie: 303.
	pending := createPendingReply(t, ts, tk.ID, strings.Repeat("a", 40), "later")
	resp = postHumanForm(t, human, ts, "/ui/outbox/pr-actions/"+pending.ID+"/reject", url.Values{"redirect": {"/outbox"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("reject pending status = %d, want 303; body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()

	// Head moves: a pending action becomes stale; approve returns 409 head_sha_changed.
	stale := createPendingReply(t, ts, tk.ID, strings.Repeat("a", 40), "old head")
	createPRGateTicket(t, h, "o/r#9", strings.Repeat("f", 40))
	resp = postHumanForm(t, human, ts, "/ui/outbox/pr-actions/"+stale.ID+"/approve", url.Values{"redirect": {"/outbox"}})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("approve stale status = %d, want 409", resp.StatusCode)
	}
	if body := readBody(t, resp); !strings.Contains(body, "head_sha_changed") {
		t.Fatalf("stale approve body %q missing head_sha_changed", body)
	}

	// A stale action can still be dismissed by a human: 303.
	resp = postHumanForm(t, human, ts, "/ui/outbox/pr-actions/"+stale.ID+"/reject", url.Values{"redirect": {"/outbox"}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("reject stale status = %d, want 303; body=%s", resp.StatusCode, readBody(t, resp))
	}
	resp.Body.Close()

	// Cross-origin CSRF with a valid cookie is rejected before the hub is touched.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/ui/outbox/pr-actions/"+pending.ID+"/approve", strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err := human.Do(req)
	if err != nil {
		t.Fatalf("CSRF POST: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("CSRF approve status = %d, want 403", resp.StatusCode)
	}
}

func TestTrackPRAPIEndpointCreatedAndUpdated(t *testing.T) {
	t.Parallel()
	_, srv, ts := newOutboxGateTestServer(t)
	srv.SetPRFetcher(hub.PRFetchFunc(func(_ context.Context, repo string, number int) (hub.ExternalTicketInput, error) {
		return hub.ExternalTicketInput{
			Project: "proj", Actor: "human",
			Ref: model.ExternalRef{Adapter: "github", Key: repo + "#" + strconv.Itoa(number), Kind: "pr", State: "open",
				URL: "https://github.com/" + repo + "/pull/" + strconv.Itoa(number), HeadSHA: strings.Repeat("a", 40), Direction: model.PRDirectionOutgoing},
			Kind: "pr", Title: "Tracked PR", Provenance: "github:" + repo,
			Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: repo + "#" + strconv.Itoa(number),
		}, nil
	}))
	body := `{"url":"https://github.com/o/r/pull/9","project":"proj","direction":"outgoing"}`
	created := doJSON(t, ts, http.MethodPost, "/v1/prs/track", "agent-tok", "agent", body)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("track create status = %d, body=%s", created.StatusCode, readBody(t, created))
	}
	created.Body.Close()
	again := doJSON(t, ts, http.MethodPost, "/v1/prs/track", "agent-tok", "agent", body)
	if again.StatusCode != http.StatusOK {
		t.Fatalf("track re-track status = %d, want 200; body=%s", again.StatusCode, readBody(t, again))
	}
	again.Body.Close()
}

func createPRGateTicket(t *testing.T, h *hub.Hub, key, headSHA string) model.Ticket {
	t.Helper()
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "proj",
		Actor:   "human",
		Ref: model.ExternalRef{Adapter: "github", Key: key, Kind: "pr", State: "open",
			URL: "https://github.com/" + strings.Replace(key, "#", "/pull/", 1), HeadSHA: headSHA, Direction: model.PRDirectionIncoming},
		Kind:        "pr",
		Title:       "PR under review",
		Body:        "",
		Provenance:  "github:o/r",
		Trust:       model.TrustUntrusted,
		Sensitivity: model.SensitivityPublic,
		SourceRef:   key,
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket %s: %v", key, err)
	}
	return tk
}

func TestPRActionAPICreateApproveStale409(t *testing.T) {
	t.Parallel()
	h, _, ts := newOutboxGateTestServer(t)
	tk := createPRGateTicket(t, h, "o/r#7", strings.Repeat("a", 40))

	// Stale proposal: SHA does not match the PR's current head_sha -> 409 head_sha_changed.
	stale := doJSON(t, ts, http.MethodPost, "/v1/tickets/"+tk.ID+"/pr-actions", "agent-tok", "agent",
		`{"type":"review","head_sha":"`+strings.Repeat("b", 40)+`","review_event":"APPROVE"}`)
	if stale.StatusCode != http.StatusConflict {
		t.Fatalf("stale proposal status = %d, want 409", stale.StatusCode)
	}
	if body := readBody(t, stale); !strings.Contains(body, "head_sha_changed") {
		t.Fatalf("stale body %q missing head_sha_changed", body)
	}

	// Current SHA proposal is accepted and appears in the pending list.
	ok := doJSON(t, ts, http.MethodPost, "/v1/tickets/"+tk.ID+"/pr-actions", "agent-tok", "agent",
		`{"type":"review","head_sha":"`+strings.Repeat("a", 40)+`","review_event":"COMMENT","body":"lgtm"}`)
	if ok.StatusCode != http.StatusCreated {
		t.Fatalf("proposal status = %d, want 201; body=%s", ok.StatusCode, readBody(t, ok))
	}
	ok.Body.Close()
	list := doJSON(t, ts, http.MethodGet, "/v1/outbox/pr-actions", "agent-tok", "agent", "")
	if list.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d", list.StatusCode)
	}
	if body := readBody(t, list); !strings.Contains(body, `"pending_approval"`) {
		t.Fatalf("pending list missing action: %s", body)
	}
}

func TestPRActionOutboxRequiresHumanCookie403(t *testing.T) {
	t.Parallel()
	h, _, ts := newOutboxGateTestServer(t)
	tk := createPRGateTicket(t, h, "o/r#8", strings.Repeat("c", 40))
	created := doJSON(t, ts, http.MethodPost, "/v1/tickets/"+tk.ID+"/pr-actions", "agent-tok", "agent",
		`{"type":"reply","head_sha":"`+strings.Repeat("c", 40)+`","body":"hi"}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d", created.StatusCode)
	}
	var action model.PRAction
	decodeJSONBody(t, created, &action)

	for _, path := range []string{"/ui/outbox/pr-actions/" + action.ID + "/approve", "/ui/outbox/pr-actions/" + action.ID + "/reject"} {
		resp := doJSON(t, ts, http.MethodPost, path, "", "", "")
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("POST %s without cookie = %d, want 403", path, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

func TestTrackPRAPIEndpoint(t *testing.T) {
	t.Parallel()
	_, _, ts := newOutboxGateTestServer(t)
	// No PR fetcher configured on this hub: tracking is unavailable, not silently accepted.
	resp := doJSON(t, ts, http.MethodPost, "/v1/prs/track", "agent-tok", "agent",
		`{"url":"https://github.com/o/r/pull/9","project":"proj","direction":"outgoing"}`)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("track without fetcher = %d, want 503", resp.StatusCode)
	}
	resp.Body.Close()
	// Unauthenticated access is rejected.
	resp = doJSON(t, ts, http.MethodPost, "/v1/prs/track", "", "", `{"url":"https://github.com/o/r/pull/9"}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("track without token = %d, want 401", resp.StatusCode)
	}
	resp.Body.Close()
}

// doJSON issues a request against the test server. Empty token/actor send no auth headers.
func doJSON(t *testing.T, ts *httptest.Server, method, path, token, actor, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(b)
}

func decodeJSONBody(t *testing.T, resp *http.Response, v any) {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatalf("decode: %v", err)
	}
}

func TestPRActionStaledBySHAChangeStaysVisibleOnOutbox(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	tk := createPRGateTicket(t, h, "o/r#9", strings.Repeat("d", 40))
	created := doJSON(t, ts, http.MethodPost, "/v1/tickets/"+tk.ID+"/pr-actions", "agent-tok", "agent",
		`{"type":"reply","head_sha":"`+strings.Repeat("d", 40)+`","body":"draft"}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d", created.StatusCode)
	}
	created.Body.Close()

	// A force-push moves the PR head: the pending action must be staled, not dropped.
	if _, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "proj", Actor: "human",
		Ref: model.ExternalRef{Adapter: "github", Key: "o/r#9", Kind: "pr", State: "open",
			URL: "https://github.com/o/r/pull/9", HeadSHA: strings.Repeat("e", 40), Direction: model.PRDirectionIncoming},
		Kind: "pr", Title: "PR under review", Provenance: "github:o/r",
		Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "o/r#9",
	}); err != nil {
		t.Fatalf("UpsertExternalTicket new head: %v", err)
	}
	cards := srv.openPRActionCards("")
	if len(cards) != 1 || !cards[0].Stale {
		t.Fatalf("open cards = %+v, want one stale card", cards)
	}
}

func TestPRActionRejectedStaysDismissedAfterHeadMoves(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	tk := createPRGateTicket(t, h, "o/r#10", strings.Repeat("d", 40))
	created := doJSON(t, ts, http.MethodPost, "/v1/tickets/"+tk.ID+"/pr-actions", "agent-tok", "agent",
		`{"type":"reply","head_sha":"`+strings.Repeat("d", 40)+`","body":"draft"}`)
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d", created.StatusCode)
	}
	var action model.PRAction
	decodeJSONBody(t, created, &action)

	if _, _, err := h.RejectPRAction(context.Background(), action.ID, hub.RejectPRActionInput{Actor: "human"}); err != nil {
		t.Fatalf("RejectPRAction: %v", err)
	}
	if _, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "proj", Actor: "human",
		Ref: model.ExternalRef{Adapter: "github", Key: "o/r#10", Kind: "pr", State: "open",
			URL: "https://github.com/o/r/pull/10", HeadSHA: strings.Repeat("e", 40), Direction: model.PRDirectionIncoming},
		Kind: "pr", Title: "PR under review", Provenance: "github:o/r",
		Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "o/r#10",
	}); err != nil {
		t.Fatalf("UpsertExternalTicket new head: %v", err)
	}
	if cards := srv.openPRActionCards(""); len(cards) != 0 {
		t.Fatalf("open cards = %+v, want none for a rejected action after a head move", cards)
	}
}

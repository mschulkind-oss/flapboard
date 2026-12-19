package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/web"
)

// newScopedConsumerOutboxFixture builds a hub with projects demo (consumer-bound) and other
// (outside the consumer's allowlist). Each project has an awaiting-outbox ticket with a
// public draft reply carrying a distinct marker, so leakage shows up in /outbox HTML.
func newScopedConsumerOutboxFixture(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	srv, ts := newConsumerTestServer(t, []config.ConsumerConfig{{Name: "hayley", Projects: []string{"demo"}}})
	for _, slug := range []string{"demo", "other"} {
		if _, _, err := srv.hub.AdoptProject(hub.AdoptProjectInput{Slug: slug, Actor: "test"}); err != nil {
			t.Fatalf("AdoptProject(%s): %v", slug, err)
		}
	}
	for _, c := range []struct{ project, key, marker string }{
		{"demo", "o/r#1", "VISIBLE-DEMO"},
		{"other", "o/r#2", "SECRET-OTHER"},
	} {
		tk, _, _, err := srv.hub.UpsertExternalTicket(hub.ExternalTicketInput{
			Project:        c.project,
			Actor:          "github:user",
			Ref:            model.ExternalRef{Adapter: "github", Key: c.key, Kind: "issue", State: "open", URL: "https://github.com/o/r/issues/" + c.key[len(c.key)-1:]},
			Kind:           "bug",
			Title:          "Ticket " + c.marker,
			Body:           "Details",
			Provenance:     "github:o/r",
			Trust:          model.TrustUntrusted,
			Sensitivity:    model.SensitivityPublic,
			SourceRef:      c.key,
			LifecycleState: string(lifecycle.StateAwaitingOutbox),
		})
		if err != nil {
			t.Fatalf("UpsertExternalTicket %s: %v", c.key, err)
		}
		if _, _, _, err := srv.hub.AddComment(tk.ID, hub.AddCommentInput{
			Actor:      "project:" + c.project + "/agent",
			Body:       c.marker + " reply",
			Visibility: model.VisibilityPublic,
		}); err != nil {
			t.Fatalf("AddComment %s: %v", c.project, err)
		}
	}
	return srv, ts
}

func getOutboxHTML(t *testing.T, client *http.Client, ts *httptest.Server) string {
	t.Helper()
	resp, err := client.Get(ts.URL + "/outbox")
	if err != nil {
		t.Fatalf("GET /outbox: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /outbox = %d, want 200", resp.StatusCode)
	}
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

func getOutboxView(t *testing.T, client *http.Client, ts *httptest.Server) web.OutboxData {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, ts.URL+"/v1/ui/outbox", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/ui/outbox: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/ui/outbox = %d, want 200", resp.StatusCode)
	}
	var view web.OutboxData
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil {
		t.Fatalf("decode /v1/ui/outbox: %v", err)
	}
	return view
}

// webGetOutboxView is webGet for GET /v1/ui/outbox. It decodes the view model when the status is
// 200 and returns the raw body for leak checks.
func webGetOutboxView(t *testing.T, ts *httptest.Server, cookie, scope string) (int, web.OutboxData, string) {
	t.Helper()
	code, raw := webGet(t, ts, "/v1/ui/outbox", cookie, scope)
	var view web.OutboxData
	if code == http.StatusOK {
		if err := json.Unmarshal([]byte(raw), &view); err != nil {
			t.Fatalf("decode /v1/ui/outbox: %v", err)
		}
	}
	return code, view, raw
}

// outboxItemsJSON returns the JSON of view.Items, so a leak check covers every item field.
func outboxItemsJSON(t *testing.T, view web.OutboxData) string {
	t.Helper()
	b, err := json.Marshal(view.Items)
	if err != nil {
		t.Fatalf("marshal outbox items: %v", err)
	}
	return string(b)
}

func TestConsumerOutboxIsScopedToBoundProjects(t *testing.T) {
	t.Parallel()
	srv, ts := newScopedConsumerOutboxFixture(t)

	admin := mintHumanSessionClient(t, ts, srv)
	if items := outboxItemsJSON(t, getOutboxView(t, admin, ts)); !strings.Contains(items, "SECRET-OTHER") || !strings.Contains(items, "VISIBLE-DEMO") {
		t.Fatalf("admin /v1/ui/outbox should show both projects (control check)")
	}

	consumer := mintConsumerClient(t, ts, srv, "hayley")
	items := outboxItemsJSON(t, getOutboxView(t, consumer, ts))
	if strings.Contains(items, "SECRET-OTHER") {
		t.Fatal("consumer /v1/ui/outbox leaked a comment from an out-of-scope project")
	}
	if !strings.Contains(items, "VISIBLE-DEMO") {
		t.Fatal("consumer /v1/ui/outbox should show comments in its bound project")
	}
}

func TestConsumerCannotPassHumanApprovalGate(t *testing.T) {
	t.Parallel()
	srv, ts := newScopedConsumerOutboxFixture(t)
	consumer := mintConsumerClient(t, ts, srv, "hayley")

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tickets/demo-1/upstream", nil)
	resp, err := consumer.Do(req)
	if err != nil {
		t.Fatalf("POST upstream: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("consumer approval route = %d, want 403", resp.StatusCode)
	}
}

func TestHostAdminRedemptionOverConsumerCookieIssuesV1(t *testing.T) {
	t.Parallel()
	srv, ts := newScopedConsumerOutboxFixture(t)
	consumer := mintConsumerClient(t, ts, srv, "hayley")

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/auth/human-code", nil)
	req.Header.Set("Authorization", "Bearer "+srv.HumanToken())
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("mint admin code: %v", err)
	}
	var out struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	_ = resp.Body.Close()

	// Redeem the host-admin link while the browser still carries the v2 consumer cookie.
	redeem, err := consumer.Get(ts.URL + out.URL)
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	_ = redeem.Body.Close()

	u, _ := url.Parse(ts.URL)
	var cookieVal string
	for _, c := range consumer.Jar.Cookies(u) {
		if c.Name == humanSessionCookieName {
			cookieVal = c.Value
		}
	}
	if !strings.HasPrefix(cookieVal, "v1.") {
		t.Fatalf("admin redemption cookie = %q, want a fresh v1 host-admin cookie", cookieVal)
	}
	adminReq, _ := http.NewRequest(http.MethodGet, "/", nil)
	adminReq.AddCookie(&http.Cookie{Name: humanSessionCookieName, Value: cookieVal})
	if !srv.hasAdminHumanSession(adminReq) {
		t.Fatal("redeemed host-admin cookie should grant admin approval")
	}
}

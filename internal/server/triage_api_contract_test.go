package server

import (
	"bytes"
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
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

// triageResponse is the settled 200 shape of POST /v1/tickets/{id}/triage-complete.
type triageResponse struct {
	Ticket struct {
		ID             string `json:"id"`
		LifecycleState string `json:"lifecycle_state"`
	} `json:"ticket"`
	Decision struct {
		Effect    string `json:"effect"`
		Rationale string `json:"rationale"`
	} `json:"decision"`
	FromLifecycle  string `json:"from_lifecycle"`
	ToLifecycle    string `json:"to_lifecycle"`
	LifecycleEvent string `json:"lifecycle_event"`
}

// verifyDefect records a defect verification by the configured verifier so a bug can route to build.
func verifyDefect(t *testing.T, h *hub.Hub, id string) {
	t.Helper()
	verifier := policy.PrincipalFromToken(config.ResolvedToken{Name: "qa", Kind: "project", DefectVerifier: true}, "")
	if _, err := h.RecordDefectVerification(id, verifier, "works", "steps"); err != nil {
		t.Fatalf("RecordDefectVerification: %v", err)
	}
}

// createAuthoredBug creates an external bug with a recorded author so a verifier can be independent.
func createAuthoredBug(t *testing.T, h *hub.Hub, key, title, lc string) model.Ticket {
	t.Helper()
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "proj", Actor: "github", Kind: "bug", Title: title,
		Context:    map[string]string{"author": "bob"},
		Ref:        model.ExternalRef{Adapter: "github", Key: key, Kind: "issue", State: "open", URL: "https://github.com/o/r/issues/" + strings.TrimPrefix(key, "o/r#")},
		Provenance: "github:o/r", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: key,
		LifecycleState: lc,
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket %s: %v", key, err)
	}
	return tk
}

func TestTriageCompleteAllowShape(t *testing.T) {
	t.Parallel()
	h, _, ts := newOutboxGateTestServer(t)
	tk := createAuthoredBug(t, h, "o/r#80", "Verified bug", string(lifecycle.StateTriaging))
	verifyDefect(t, h, tk.ID)
	code, raw := postTriage(t, ts, ts.URL+"/v1/tickets/"+tk.ID+"/triage-complete", "agent-tok", "{}")
	if code != http.StatusOK {
		t.Fatalf("allow = %d (%s), want 200", code, raw)
	}
	var got triageResponse
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Ticket.ID != tk.ID || got.Ticket.LifecycleState != string(lifecycle.StateBuilding) {
		t.Errorf("ticket = %+v, want %s in building", got.Ticket, tk.ID)
	}
	if got.Decision.Effect != string(policy.EffectAllow) {
		t.Errorf("decision.effect = %q, want allow", got.Decision.Effect)
	}
	if got.FromLifecycle != string(lifecycle.StateTriaging) || got.ToLifecycle != string(lifecycle.StateBuilding) {
		t.Errorf("transition = %q -> %q, want triaging -> building", got.FromLifecycle, got.ToLifecycle)
	}
	if got.LifecycleEvent != "triage_complete" {
		t.Errorf("lifecycle_event = %q, want triage_complete", got.LifecycleEvent)
	}
}

func TestTriageCompleteRequireHumanShapeAndApproval(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	tk := createGateTicket(t, h, "o/r#81", "feature", "Feature triage", "Details", "github:user", string(lifecycle.StateTriaging))
	code, raw := postTriage(t, ts, ts.URL+"/v1/tickets/"+tk.ID+"/triage-complete", "agent-tok", "")
	if code != http.StatusOK {
		t.Fatalf("require_human = %d (%s), want 200", code, raw)
	}
	var got triageResponse
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Decision.Effect != string(policy.EffectRequireHuman) || got.ToLifecycle != string(lifecycle.StateAwaitingBuildApproval) {
		t.Fatalf("got decision %q to %q, want require_human to awaiting_build_approval", got.Decision.Effect, got.ToLifecycle)
	}
	if got.FromLifecycle != string(lifecycle.StateTriaging) {
		t.Errorf("from_lifecycle = %q, want triaging", got.FromLifecycle)
	}

	human := mintHumanSessionClient(t, ts, srv)
	view := getOutboxGateView(t, human, ts)
	found := false
	for _, it := range view.BuildApprovalItems {
		if it.Ticket.ID == tk.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("ticket %s missing from BuildApprovalItems", tk.ID)
	}

	r, err := human.PostForm(ts.URL+"/ui/outbox/tickets/"+tk.DisplayID()+"/approve-build", url.Values{})
	if err != nil {
		t.Fatalf("approve-build: %v", err)
	}
	_ = r.Body.Close()
	if r.StatusCode != http.StatusSeeOther {
		t.Fatalf("approve-build = %d, want 303", r.StatusCode)
	}
	got2, _, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got2.LifecycleState != string(lifecycle.StateBuilding) {
		t.Errorf("after approve-build lifecycle = %q, want building", got2.LifecycleState)
	}
}

func TestTriageCompleteDeniedShape(t *testing.T) {
	t.Parallel()
	h, _, ts := newOutboxGateTestServer(t)
	tk := createGateTicket(t, h, "o/r#82", "bug", "Unverified bug", "Details", "github:user", string(lifecycle.StateTriaging))
	code, raw := postTriage(t, ts, ts.URL+"/v1/tickets/"+tk.ID+"/triage-complete", "agent-tok", "")
	if code != http.StatusConflict {
		t.Fatalf("denied = %d (%s), want 409", code, raw)
	}
	var got struct {
		Code     string `json:"code"`
		Error    string `json:"error"`
		Hint     string `json:"hint"`
		Decision struct {
			Effect string `json:"effect"`
		} `json:"decision"`
		Ticket struct {
			ID             string `json:"id"`
			LifecycleState string `json:"lifecycle_state"`
		} `json:"ticket"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Code != "triage_denied" || got.Error == "" || got.Hint == "" {
		t.Errorf("denial = %+v, want code triage_denied with rationale and remedy", got)
	}
	if got.Decision.Effect != string(policy.EffectDeny) {
		t.Errorf("decision.effect = %q, want deny", got.Decision.Effect)
	}
	if got.Ticket.ID != tk.ID || got.Ticket.LifecycleState != string(lifecycle.StateTriaging) {
		t.Errorf("ticket = %+v, want %s still triaging", got.Ticket, tk.ID)
	}
	if disk, _, _ := h.GetTicket(tk.ID, ""); disk.LifecycleState != string(lifecycle.StateTriaging) {
		t.Errorf("disk lifecycle = %q, want triaging", disk.LifecycleState)
	}
}

func TestTriageCompleteLifecycleConflictIs409(t *testing.T) {
	t.Parallel()
	h, _, ts := newOutboxGateTestServer(t)
	tk := createAuthoredBug(t, h, "o/r#83", "Quarantined bug", string(lifecycle.StateQuarantined))
	verifyDefect(t, h, tk.ID)
	code, raw := postTriage(t, ts, ts.URL+"/v1/tickets/"+tk.ID+"/triage-complete", "agent-tok", "{}")
	if code != http.StatusConflict {
		t.Fatalf("quarantined = %d (%s), want 409", code, raw)
	}
	var got struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &got)
	if got.Code != "lifecycle_conflict" {
		t.Errorf("code = %q, want lifecycle_conflict", got.Code)
	}
}

// postRaw sends a bearer-token POST and returns status and exact body bytes.
func postRaw(t *testing.T, ts *httptest.Server, path, token string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.URL+path, bytes.NewReader(nil))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Actor", "project:alpha/rep")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func TestTriageCompleteScopeHidesHiddenTickets(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	visible, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "alpha", Actor: "github", Kind: "bug", Title: "Alpha bug",
		Ref:        model.ExternalRef{Adapter: "github", Key: "o/r#90", Kind: "issue", State: "open", URL: "https://github.com/o/r/issues/90"},
		Provenance: "github:o/r", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "o/r#90",
		LifecycleState: string(lifecycle.StateTriaging),
	})
	if err != nil {
		t.Fatalf("visible ticket: %v", err)
	}
	hidden, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "beta", Actor: "github", Kind: "bug", Title: "Beta bug",
		Ref:        model.ExternalRef{Adapter: "github", Key: "o/r#91", Kind: "issue", State: "open", URL: "https://github.com/o/r/issues/91"},
		Provenance: "github:o/r", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "o/r#91",
		LifecycleState: string(lifecycle.StateTriaging),
	})
	if err != nil {
		t.Fatalf("hidden ticket: %v", err)
	}

	// The reporter binding on alpha lacks gate:triage: a visible ticket is a policy denial.
	code, raw := postRaw(t, ts, "/v1/tickets/"+visible.ID+"/triage-complete", "tok-rep")
	if code != http.StatusForbidden || !strings.Contains(string(raw), "policy_denied") {
		t.Fatalf("reporter on visible ticket = %d (%s), want 403 policy_denied", code, raw)
	}

	// A cross-project ticket and an unknown ticket must be indistinguishable to the caller.
	hCode, hRaw := postRaw(t, ts, "/v1/tickets/"+hidden.ID+"/triage-complete", "tok-rep")
	uCode, uRaw := postRaw(t, ts, "/v1/tickets/ALPHA-99999/triage-complete", "tok-rep")
	if hCode != http.StatusNotFound || uCode != http.StatusNotFound {
		t.Fatalf("hidden = %d, unknown = %d, want both 404", hCode, uCode)
	}
	if string(hRaw) != string(uRaw) {
		t.Errorf("hidden body %s differs from unknown body %s", hRaw, uRaw)
	}
	if strings.Contains(string(hRaw), hidden.ID) {
		t.Errorf("hidden 404 leaks ticket id: %s", hRaw)
	}
}

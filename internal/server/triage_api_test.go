package server

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

// postTriage sends a raw-body POST to the triage-complete route with the given bearer token.
func postTriage(t *testing.T, ts interface{ Client() *http.Client }, url, token, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Actor", "project:proj/agent")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func TestTriageCompleteBodyValidation(t *testing.T) {
	t.Parallel()
	h, _, ts := newOutboxGateTestServer(t)
	tk := createGateTicket(t, h, "o/r#70", "bug", "Body check", "Details", "github:user", string(lifecycle.StateTriaging))
	url := ts.URL + "/v1/tickets/" + tk.ID + "/triage-complete"
	for _, body := range []string{`{"auto_build":true}`, `{"kind":"feature"}`, `[]`, `{} {}`, `{`} {
		if code, raw := postTriage(t, ts, url, "agent-tok", body); code != http.StatusBadRequest {
			t.Errorf("body %q = %d (%s), want 400", body, code, raw)
		}
	}
	big := `{"x":"` + strings.Repeat("a", 5000) + `"}`
	if code, _ := postTriage(t, ts, url, "agent-tok", big); code != http.StatusBadRequest {
		t.Errorf("oversized body = %d, want 400", code)
	}
}

func TestTriageCompleteDeniedIsConflict(t *testing.T) {
	t.Parallel()
	h, _, ts := newOutboxGateTestServer(t)
	tk := createGateTicket(t, h, "o/r#71", "bug", "Unverified bug", "Details", "github:user", string(lifecycle.StateTriaging))
	code, raw := postTriage(t, ts, ts.URL+"/v1/tickets/"+tk.ID+"/triage-complete", "agent-tok", "")
	if code != http.StatusConflict {
		t.Fatalf("unverified bug = %d (%s), want 409", code, raw)
	}
	var denied struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &denied)
	if denied.Code != "triage_denied" {
		t.Fatalf("code = %q, want triage_denied", denied.Code)
	}
}

func TestTriageCompleteUnknownTicketIsNotFound(t *testing.T) {
	t.Parallel()
	_, _, ts := newOutboxGateTestServer(t)
	code, raw := postTriage(t, ts, ts.URL+"/v1/tickets/PROJ-99999/triage-complete", "agent-tok", "")
	if code != http.StatusNotFound {
		t.Fatalf("unknown ticket = %d (%s), want 404", code, raw)
	}
}

func TestTriageCompleteRequireHumanReachesOutbox(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "proj", Actor: "github", Kind: "feature", Title: "Feature triage",
		Context:    map[string]string{"author": "bob"},
		Ref:        model.ExternalRef{Adapter: "github", Key: "o/r#72", Kind: "issue", State: "open", URL: "https://github.com/o/r/issues/72"},
		Provenance: "github:o/r", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "o/r#72",
		LifecycleState: string(lifecycle.StateTriaging),
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	verifier := policy.PrincipalFromToken(config.ResolvedToken{Name: "qa", Kind: "project", DefectVerifier: true}, "")
	if _, err := h.RecordDefectVerification(tk.ID, verifier, "works", "steps"); err != nil {
		t.Fatalf("RecordDefectVerification: %v", err)
	}
	code, raw := postTriage(t, ts, ts.URL+"/v1/tickets/"+tk.ID+"/triage-complete", "agent-tok", "{}")
	if code != http.StatusOK {
		t.Fatalf("require_human triage = %d (%s), want 200", code, raw)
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
}

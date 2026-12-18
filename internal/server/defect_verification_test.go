package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// verifyReq sends a bearer-authenticated request with an optional JSON body.
func verifyReq(t *testing.T, ts *httptest.Server, method, path, token, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func explainEffect(t *testing.T, ts *httptest.Server, query string) (string, bool) {
	t.Helper()
	resp := verifyReq(t, ts, http.MethodGet, "/v1/policy/explain?"+query, "tok-hub", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("explain %q status = %d", query, resp.StatusCode)
	}
	var out struct {
		Decision struct {
			Effect  string `json:"effect"`
			Allowed bool   `json:"allowed"`
		} `json:"decision"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out.Decision.Effect, out.Decision.Allowed
}

func TestDefectVerificationRoutesAndExplainAgreement(t *testing.T) {
	t.Parallel()
	ts, srv, h := newPolicyTestServer(t, false)
	srv.tokens = append(srv.tokens,
		config.ResolvedToken{Name: "qa", Value: "tok-qa", Kind: "project", Projects: []string{"alpha"}, DefectVerifier: true},
		config.ResolvedToken{Name: "qa-self", Value: "tok-self", Kind: "project", Projects: []string{"alpha"}, DefectVerifier: true, ExternalIdentities: []string{"github:bob"}},
		config.ResolvedToken{Name: "plain", Value: "tok-plain", Kind: "project", Projects: []string{"alpha"}},
	)
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "alpha", Actor: "github", Kind: "bug", Title: "Crash",
		Context:    map[string]string{"author": "bob"},
		Ref:        model.ExternalRef{Adapter: "github", Key: "o/a#1", Kind: "issue", State: "open"},
		Provenance: "github:o/a", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "o/a#1",
	})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/v1/tickets/%s/defect-verification", tk.ID)
	body := `{"expected_behavior":"no crash","reproduction":"run twice"}`
	ticketQ := "action=gate:build&ticket=" + tk.ID

	// Unverified: build is denied, and a hypothetical defect_verified query is ignored for tickets.
	if eff, _ := explainEffect(t, ts, ticketQ); eff != "deny" {
		t.Fatalf("unverified ticket explain effect = %q, want deny", eff)
	}
	if eff, _ := explainEffect(t, ts, ticketQ+"&defect_verified=true"); eff != "deny" {
		t.Fatalf("ticket-backed explain must ignore defect_verified query, got %q", eff)
	}

	// Refusals: a token without defect_verifier is forbidden; a token holding the author's identity conflicts.
	if resp := verifyReq(t, ts, http.MethodPost, path, "tok-plain", body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-verifier POST status = %d, want 403", resp.StatusCode)
	}
	if resp := verifyReq(t, ts, http.MethodPost, path, "tok-self", body); resp.StatusCode != http.StatusConflict {
		t.Fatalf("author-identity POST status = %d, want 409", resp.StatusCode)
	}

	// An independent verifier records the attestation; intake-equivalent Explain now allows the scoped repair.
	if resp := verifyReq(t, ts, http.MethodPost, path, "tok-qa", body); resp.StatusCode != http.StatusOK {
		t.Fatalf("verifier POST status = %d, want 200", resp.StatusCode)
	}
	if eff, allowed := explainEffect(t, ts, ticketQ); eff != "allow" || !allowed {
		t.Fatalf("verified ticket explain = %q/%v, want allow", eff, allowed)
	}

	// Oversized fields are refused with 400 and the record is not written.
	big := strings.Repeat("x", model.MaxBodyBytes+1)
	if resp := verifyReq(t, ts, http.MethodPost, path, "tok-qa", fmt.Sprintf(`{"expected_behavior":%q,"reproduction":"r"}`, big)); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized field status = %d, want 400", resp.StatusCode)
	}

	// Clearing removes the record and Explain goes back to deny.
	if resp := verifyReq(t, ts, http.MethodDelete, path, "tok-qa", ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", resp.StatusCode)
	}
	if eff, _ := explainEffect(t, ts, ticketQ); eff != "deny" {
		t.Fatalf("cleared ticket explain effect = %q, want deny", eff)
	}
}

func TestHypotheticalExplainReadsDefectVerifiedQuery(t *testing.T) {
	t.Parallel()
	ts, _, _ := newPolicyTestServer(t, false)
	base := "action=gate:build&project=alpha&kind=bug&provenance=github:o/a&trust=untrusted"
	if eff, _ := explainEffect(t, ts, base); eff != "deny" {
		t.Fatalf("hypothetical unverified effect = %q, want deny", eff)
	}
	if eff, allowed := explainEffect(t, ts, base+"&defect_verified=true"); eff != "allow" || !allowed {
		t.Fatalf("hypothetical verified effect = %q/%v, want allow", eff, allowed)
	}
	resp := verifyReq(t, ts, http.MethodGet, "/v1/policy/explain?"+base+"&defect_verified=maybe", "tok-hub", "")
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed defect_verified status = %d, want 400", resp.StatusCode)
	}
}

func TestTicketExplainAdmitMatchesIntakeAuthor(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	h.Config().Policy.ExternalDefaults = &model.ExternalActionDefaults{Consider: model.ConsiderHold}
	for _, author := range []string{"trusted-alice", "bob"} {
		tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
			Project: "alpha", Actor: "github", Kind: "feature", Title: "Idea " + author,
			Context:    map[string]string{"author": author},
			Ref:        model.ExternalRef{Adapter: "github", Key: "o/a#" + author, Kind: "issue", State: "open"},
			Provenance: "github:o/a", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "o/a#" + author,
		})
		if err != nil {
			t.Fatal(err)
		}
		var want string
		if author == "trusted-alice" {
			want = "allow"
		} else {
			want = "require_human"
		}
		if eff, _ := explainEffect(t, ts, "action=gate:admit&ticket="+tk.ID); eff != want {
			t.Fatalf("explain admit for %s = %q, want %q (must match intake)", author, eff, want)
		}
	}
}

// TestDefectVerificationEscapedFieldsAtLimitThroughHTTP sends two fields that each decode to exactly
// model.MaxBodyBytes but are written as six-byte \u00XX escapes, so the raw body is far larger than
// the decoded size. Valid encodings of in-limit fields must be accepted, and one byte more must not.
func TestDefectVerificationEscapedFieldsAtLimitThroughHTTP(t *testing.T) {
	t.Parallel()
	ts, srv, h := newPolicyTestServer(t, false)
	srv.tokens = append(srv.tokens,
		config.ResolvedToken{Name: "qa", Value: "tok-qa", Kind: "project", Projects: []string{"alpha"}, DefectVerifier: true},
	)
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "alpha", Actor: "github", Kind: "bug", Title: "Crash",
		Context:    map[string]string{"author": "bob"},
		Ref:        model.ExternalRef{Adapter: "github", Key: "o/a#2", Kind: "issue", State: "open"},
		Provenance: "github:o/a", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "o/a#2",
	})
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/v1/tickets/%s/defect-verification", tk.ID)

	atLimit, err := json.Marshal(map[string]string{
		"expected_behavior": strings.Repeat("\x01", model.MaxBodyBytes),
		"reproduction":      strings.Repeat("\x02", model.MaxBodyBytes),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(atLimit) <= 2*model.MaxBodyBytes {
		t.Fatalf("test body %d bytes must exceed the old raw cap to prove the boundary", len(atLimit))
	}
	if resp := verifyReq(t, ts, http.MethodPost, path, "tok-qa", string(atLimit)); resp.StatusCode != http.StatusOK {
		t.Fatalf("escaped in-limit fields status = %d, want 200", resp.StatusCode)
	}
	if got, err := h.GetDefectVerification(tk.ID); err != nil || got == nil || len(got.ExpectedBehavior) != model.MaxBodyBytes {
		t.Fatalf("stored record after escaped write: %v, %v", got != nil, err)
	}

	over, err := json.Marshal(map[string]string{
		"expected_behavior": strings.Repeat("\x01", model.MaxBodyBytes+1),
		"reproduction":      "r",
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp := verifyReq(t, ts, http.MethodPost, path, "tok-qa", string(over)); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("escaped field one byte over the limit status = %d, want 400", resp.StatusCode)
	}
}

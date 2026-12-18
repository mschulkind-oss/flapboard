package hub

import (
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

// TestDefectVerificationFieldLimit rejects an oversized field before writing anything.
func TestDefectVerificationFieldLimit(t *testing.T) {
	h := newSyncHub(t, false)
	tk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: "proj", Actor: "github", Kind: "bug", Title: "Crash",
		Context:    map[string]string{"author": "bob"},
		Ref:        model.ExternalRef{Adapter: "github", Key: "o/r#9", Kind: "issue", State: "open"},
		Provenance: "github:o/r", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "o/r#9",
	})
	if err != nil {
		t.Fatal(err)
	}
	verifier := policy.PrincipalFromToken(config.ResolvedToken{Name: "qa", Kind: "project", DefectVerifier: true}, "")
	big := strings.Repeat("x", model.MaxBodyBytes+1)
	if _, err := h.RecordDefectVerification(tk.ID, verifier, big, "steps"); err == nil {
		t.Fatal("expected_behavior above MaxBodyBytes must be refused")
	}
	if _, err := h.RecordDefectVerification(tk.ID, verifier, "works", big); err == nil {
		t.Fatal("reproduction above MaxBodyBytes must be refused")
	}
	if got, err := h.GetDefectVerification(tk.ID); err != nil || got != nil {
		t.Fatalf("refused write must leave no record, got %+v, %v", got, err)
	}
}

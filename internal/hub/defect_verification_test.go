package hub

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// upsertBobBug files an untrusted GitHub bug whose contribution author is bob.
func upsertBobBug(t *testing.T, h *Hub, project, key, title string) model.Ticket {
	t.Helper()
	tk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: project, Actor: "github", Kind: "bug", Title: title,
		Context:    map[string]string{"author": "bob"},
		Ref:        model.ExternalRef{Adapter: "github", Key: key, Kind: "issue", State: "open"},
		Provenance: "github:o/r", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: key,
	})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func verifierPrincipal() policy.Principal {
	return policy.PrincipalFromToken(config.ResolvedToken{Name: "qa", Kind: "project", DefectVerifier: true}, "")
}

func TestDefectVerificationIndependenceAndRoundTrip(t *testing.T) {
	h := newSyncHub(t, false)
	tk := upsertBobBug(t, h, "proj", "o/r#1", "Crash")

	if _, err := h.RecordDefectVerification(tk.ID, policy.HumanPrincipal(), "works", "steps"); !errors.Is(err, ErrDefectVerifierForbidden) {
		t.Fatalf("human principal without defect_verifier must get ErrDefectVerifierForbidden, got %v", err)
	}
	for _, kind := range []policy.PrincipalKind{policy.PrincipalPoller, policy.PrincipalBridge, policy.PrincipalAnonymous, policy.PrincipalConsumer} {
		p := policy.Principal{ID: "x", Kind: kind, DefectVerifier: true}
		if _, err := h.RecordDefectVerification(tk.ID, p, "works", "steps"); !errors.Is(err, ErrVerificationNotIndependent) {
			t.Fatalf("kind %s must be refused as not independent, got %v", kind, err)
		}
	}
	plain := policy.PrincipalFromToken(config.ResolvedToken{Name: "bot", Kind: "project"}, "")
	if _, err := h.RecordDefectVerification(tk.ID, plain, "works", "steps"); !errors.Is(err, ErrDefectVerifierForbidden) {
		t.Fatalf("token without defect_verifier must be forbidden, got %v", err)
	}
	self := policy.PrincipalFromToken(config.ResolvedToken{Name: "bob", Kind: "project", DefectVerifier: true, ExternalIdentities: []string{"github:bob"}}, "")
	if _, err := h.RecordDefectVerification(tk.ID, self, "works", "steps"); !errors.Is(err, ErrVerificationNotIndependent) {
		t.Fatalf("author's own identity must not verify, got %v", err)
	}
	// A non-GitHub source has no author key, so independence cannot be shown.
	bridgeLike, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: "proj", Actor: "github", Kind: "bug", Title: "Email bug",
		Context:    map[string]string{"author": "carol"},
		Ref:        model.ExternalRef{Adapter: "email", Key: "mail-1", Kind: "issue", State: "open"},
		Provenance: "email:x", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "mail-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.RecordDefectVerification(bridgeLike.ID, verifierPrincipal(), "works", "steps"); !errors.Is(err, ErrVerificationNotIndependent) {
		t.Fatalf("non-GitHub source must be refused as not independent, got %v", err)
	}
	if _, err := h.RecordDefectVerification(tk.ID, verifierPrincipal(), "  ", "steps"); err == nil {
		t.Fatal("empty expected_behavior must be rejected")
	}
	rec, err := h.RecordDefectVerification(tk.ID, verifierPrincipal(), "no crash", "run twice")
	if err != nil {
		t.Fatalf("independent verifier should record: %v", err)
	}
	got, err := h.GetDefectVerification(tk.ID)
	if err != nil || got == nil || got.VerifiedBy != rec.VerifiedBy || got.Reproduction != "run twice" {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	if err := h.ClearDefectVerification(tk.ID, plain); !errors.Is(err, ErrDefectVerifierForbidden) {
		t.Fatalf("clear by non-verifier must be forbidden, got %v", err)
	}
	if err := h.ClearDefectVerification(tk.ID, verifierPrincipal()); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.GetDefectVerification(tk.ID); got != nil {
		t.Fatalf("record should be cleared, got %+v", got)
	}
}

// TestDefectVerificationSurvivesLifecycle records a verification and checks that every normal
// write path, external refresh, move, slug rename and reindex leaves the sidecar in place.
func TestDefectVerificationSurvivesLifecycle(t *testing.T) {
	h := newSyncHub(t, false)
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "other", DisplayName: "other"}); err != nil {
		t.Fatal(err)
	}
	h.Config().Policy.ExternalDefaults = &model.ExternalActionDefaults{Consider: model.ConsiderHold}
	tk := upsertBobBug(t, h, "proj", "o/r#7", "Crash")
	if _, err := h.RecordDefectVerification(tk.ID, verifierPrincipal(), "no crash", "run twice"); err != nil {
		t.Fatal(err)
	}
	requireRecord := func(id, step string) {
		t.Helper()
		got, err := h.GetDefectVerification(id)
		if err != nil || got == nil || got.Reproduction != "run twice" {
			t.Fatalf("after %s: record = %+v, %v", step, got, err)
		}
	}

	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "human", Body: strPtr("new body")}); err != nil {
		t.Fatal(err)
	}
	requireRecord(tk.ID, "update")

	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "a comment", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	requireRecord(tk.ID, "comment")

	if _, err := h.AdmitTicket(context.Background(), tk.ID, "human", ""); err != nil {
		t.Fatal(err)
	}
	requireRecord(tk.ID, "lifecycle transition")

	if _, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: "proj", Actor: "github", Kind: "bug", Title: "Crash (renamed upstream)",
		Context:    map[string]string{"author": "bob"},
		Ref:        model.ExternalRef{Adapter: "github", Key: "o/r#7", Kind: "issue", State: "open"},
		Provenance: "github:o/r", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "o/r#7",
	}); err != nil {
		t.Fatal(err)
	}
	requireRecord(tk.ID, "external refresh")

	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "human", Slug: strPtr("renamed-slug")}); err != nil {
		t.Fatal(err)
	}
	requireRecord(tk.ID, "slug rename")

	_, moved, err := h.MoveTicket(tk.ID, MoveTicketInput{TargetProject: "other", Actor: "human"})
	if err != nil {
		t.Fatal(err)
	}
	requireRecord(moved.ID, "move")

	if _, _, err := h.Reindex(); err != nil {
		t.Fatal(err)
	}
	requireRecord(moved.ID, "reindex")
}

// TestDefectVerificationReindexFromCanonicalStore rebuilds the index from disk into a new database
// and checks the sidecar is still readable from the canonical store.
func TestDefectVerificationReindexFromCanonicalStore(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "store")
	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(&config.Config{StoreDir: storeDir, DBPath: filepath.Join(dir, "flapboard.db")}, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "proj", DisplayName: "proj", Repo: "o/r"}); err != nil {
		t.Fatal(err)
	}
	tk := upsertBobBug(t, h, "proj", "o/r#3", "Crash")
	if _, err := h.RecordDefectVerification(tk.ID, verifierPrincipal(), "no crash", "run twice"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatal(err)
	}
	got, err := h.GetDefectVerification(tk.ID)
	if err != nil || got == nil || got.Reproduction != "run twice" {
		t.Fatalf("after reindex: %+v, %v", got, err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}

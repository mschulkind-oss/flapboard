package hub

import (
	"context"
	"errors"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// admittedGitHubTicket files an untrusted GitHub issue through the real external intake. Policy
// auto-admits it (lifecycle admitted), with no test-only lifecycle write.
func admittedGitHubTicket(t *testing.T, h *Hub, key string) model.Ticket {
	t.Helper()
	tk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: "proj", Actor: "github", Kind: "bug", Title: "Report " + key,
		Context:    map[string]string{"author": "bob"},
		Ref:        model.ExternalRef{Adapter: "github", Key: key, Kind: "issue", State: "open"},
		Provenance: "github:o/r", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: key,
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	return tk
}

// TestAutoAdmittedIntakeReachesJudgment proves an auto-admitted intake ticket (lifecycle admitted, set
// by policy, not a test cheat) takes a judgment request without a 409 or lifecycle error.
func TestAutoAdmittedIntakeReachesJudgment(t *testing.T) {
	ctx := context.Background()
	h, _ := newTriageHub(t)
	tk := admittedGitHubTicket(t, h, "o/r#admit")
	if tk.LifecycleState != model.LifecycleAdmitted {
		t.Fatalf("intake lifecycle = %q, want admitted", tk.LifecycleState)
	}
	rec, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: model.JudgmentActionBuild, Summary: "build?", Recommendation: "yes"}, "")
	if err != nil {
		t.Fatalf("CreateJudgmentRequest on admitted ticket: %v", err)
	}
	if got := lifecycleOnDisk(t, h, tk.ID); got != "awaiting_build_approval" {
		t.Fatalf("after request lifecycle = %q, want awaiting_build_approval", got)
	}
	if _, out, err := h.DecideJudgmentRequest(ctx, tk.ID, rec.ID, "approve", "human", "go", ""); err != nil {
		t.Fatalf("DecideJudgmentRequest approve: %v", err)
	} else if out.LifecycleState != "building" {
		t.Fatalf("after approve lifecycle = %q, want building", out.LifecycleState)
	}
}

// TestGate1QuarantinedIntakeFailsClosedOnPRActions proves a cross-trust quarantined bridge intake
// ticket cannot take a PR action proposal (fail closed at Gate 1).
func TestGate1QuarantinedIntakeFailsClosedOnPRActions(t *testing.T) {
	ctx := context.Background()
	h, _, _ := newBridgeTestHub(t, model.BridgeTrustCross, model.BridgeDirectionPull, []string{model.VisibilityPublic, model.VisibilityPeers}, nil)
	if _, err := h.ApplyBridgePayload("peer", model.BridgeSyncPayload{Bridge: "peer", Tickets: []model.BridgeTicketPayload{{
		RemoteID: "TILLR-41", Project: "proj", Kind: "feature", Title: "Held", Visibility: model.VisibilityPeers,
	}}}); err != nil {
		t.Fatalf("ApplyBridgePayload: %v", err)
	}
	tk, err := h.index.FindTicketByExternalRef("bridge:peer", "proj/TILLR-41")
	if err != nil {
		t.Fatalf("FindTicketByExternalRef: %v", err)
	}
	if tk.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("intake lifecycle = %q, want quarantined", tk.LifecycleState)
	}
	_, _, err = h.ProposePRAction(ctx, ProposePRActionInput{TicketID: tk.ID, Type: model.PRActionCreatePR, Repo: "o/r", Title: "t", HeadBranch: "b", BaseBranch: "main"})
	if !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("ProposePRAction on quarantined = %v, want ErrOutboxConflict", err)
	}
}

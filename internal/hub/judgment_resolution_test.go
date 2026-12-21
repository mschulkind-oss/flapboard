package hub

import (
	"context"
	"sync"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// A legacy approve must not trip over an earlier decided build request on the same ticket.
func TestLegacyApproveAfterEarlierDeferredRequest(t *testing.T) {
	ctx := context.Background()
	h, _ := newTriageHub(t)
	tk := triageTicket(t, h, "feature", "o/r#legacy-after-defer")
	setLifecycle(t, h, tk.ID, "triaging", "")
	first, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "build", Summary: "first"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.DecideJudgmentRequest(ctx, tk.ID, first.ID, "defer", "human", "later", ""); err != nil {
		t.Fatalf("defer: %v", err)
	}
	if _, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "build", Summary: "second"}, ""); err != nil {
		t.Fatalf("second request: %v", err)
	}
	if _, err := h.ApproveBuildTicket(ctx, tk.ID, "human", ""); err != nil {
		t.Fatalf("legacy approve after earlier decision: %v", err)
	}
	for _, r := range judgmentRecords(t, h, tk.ID) {
		if r.Status == model.JudgmentStatusPending {
			t.Fatalf("pending request left: %+v", r)
		}
	}
	if got := lifecycleOnDisk(t, h, tk.ID); got != "building" {
		t.Fatalf("lifecycle = %q, want building", got)
	}
}

// Concurrent submission and resolution must leave the index agreeing with the canonical sidecar.
func TestConcurrentSubmitAndResolveKeepsIndexCanonical(t *testing.T) {
	ctx := context.Background()
	h, _ := newTriageHub(t)
	tk := triageTicket(t, h, "feature", "o/r#concurrent")
	setLifecycle(t, h, tk.ID, "triaging", "")
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _, _ = h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "build", Summary: "concurrent"}, "")
		}()
		go func() {
			defer wg.Done()
			_, _ = h.ApproveBuildTicket(ctx, tk.ID, "human", "")
		}()
	}
	wg.Wait()
	canonical := judgmentRecords(t, h, tk.ID)
	pending := 0
	for _, r := range canonical {
		if r.Status == model.JudgmentStatusPending {
			pending++
		}
	}
	if pending > 1 {
		t.Fatalf("more than one pending request on disk: %+v", canonical)
	}
	indexed, err := h.index.ListJudgmentRequests(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(indexed) != len(canonical) {
		t.Fatalf("index has %d records, canonical %d", len(indexed), len(canonical))
	}
	for i := range canonical {
		if indexed[i].ID != canonical[i].ID || indexed[i].Status != canonical[i].Status {
			t.Fatalf("index %+v disagrees with canonical %+v", indexed[i], canonical[i])
		}
	}
	pendingIdx, err := h.index.ListPendingJudgmentRequests([]string{tk.Project})
	if err != nil {
		t.Fatal(err)
	}
	var _ []index.PendingJudgmentRequest = pendingIdx
	if len(pendingIdx) != pending {
		t.Fatalf("index pending %d, canonical pending %d", len(pendingIdx), pending)
	}
}

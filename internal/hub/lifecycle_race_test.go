package hub

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestCompetingLifecycleTransitionsSerialize races two mutually exclusive Gate 1 admits through
// transitionLifecycle on one real quarantined bridge intake ticket. EventAdmit is only legal from
// quarantined, so each step must read the fresh lifecycle under the store lock: exactly one admit
// wins, the loser fails closed with ErrOutboxConflict, and the persisted state is that winner's.
func TestCompetingLifecycleTransitionsSerialize(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h, _, _ := newBridgeTestHub(t, model.BridgeTrustCross, model.BridgeDirectionPull, []string{model.VisibilityPublic, model.VisibilityPeers}, nil)
	if _, err := h.ApplyBridgePayload("peer", model.BridgeSyncPayload{Bridge: "peer", Tickets: []model.BridgeTicketPayload{{
		RemoteID: "TILLR-77", Project: "proj", Kind: "feature", Title: "Race", Visibility: model.VisibilityPeers,
	}}}); err != nil {
		t.Fatalf("ApplyBridgePayload: %v", err)
	}
	tk, err := h.index.FindTicketByExternalRef("bridge:peer", "proj/TILLR-77")
	if err != nil {
		t.Fatalf("FindTicketByExternalRef: %v", err)
	}
	if tk.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("intake lifecycle = %q, want quarantined", tk.LifecycleState)
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = h.AdmitTicket(ctx, tk.ID, "human:matt", "")
		}(i)
	}
	wg.Wait()

	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrOutboxConflict) {
			t.Fatalf("losing admit = %v, want ErrOutboxConflict", err)
		}
	}
	if ok != 1 {
		t.Fatalf("successful admits = %d (errs %v), want exactly 1", ok, errs)
	}
	if got := lifecycleOnDisk(t, h, tk.ID); got != string(lifecycle.StateTriaging) {
		t.Fatalf("lifecycle after race = %q, want %q", got, lifecycle.StateTriaging)
	}
}

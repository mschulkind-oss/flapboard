package hub

import (
	"context"
	"sync"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestBridgeOutboxApproveRejectRaceSingleDecision races approve and reject on one staged item. The
// shared canonical-ID lock lets exactly one decision win; the item never ends up both sent and rejected.
func TestBridgeOutboxApproveRejectRaceSingleDecision(t *testing.T) {
	h, _, fake := newBridgeTestHub(t, model.BridgeTrustCross, model.BridgeDirectionPush, bridgePublicVis, nil)
	mustCreateTicket(t, h, CreateTicketInput{Title: "Staged", Labels: []string{"release"}})
	if _, err := h.BridgeSync(context.Background(), "peer"); err != nil {
		t.Fatal(err)
	}
	items, _ := h.ListBridgeOutbox(model.BridgeOutboxPending)
	if len(items) != 1 {
		t.Fatalf("pending = %d, want 1", len(items))
	}
	id := items[0].ID

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = h.ApproveBridgeOutboxItem(context.Background(), id, "admin")
	}()
	go func() {
		defer wg.Done()
		_, _ = h.RejectBridgeOutboxItem(id, "admin")
	}()
	wg.Wait()

	published, _ := h.ListBridgeOutbox(model.BridgeOutboxPublished)
	rejected, _ := h.ListBridgeOutbox(model.BridgeOutboxRejected)
	if len(published)+len(rejected) != 1 {
		t.Fatalf("decisions recorded = %d published + %d rejected, want exactly one", len(published), len(rejected))
	}
	if len(rejected) == 1 && len(fake.syncs) != 0 {
		t.Fatalf("item rejected yet %d payload(s) sent", len(fake.syncs))
	}
	if len(published) == 1 && len(fake.syncs) != 1 {
		t.Fatalf("item published but sent %d payload(s), want 1", len(fake.syncs))
	}
}

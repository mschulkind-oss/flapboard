package web

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestRenderOutboxBridgeCardsGateApproveForms(t *testing.T) {
	r := NewRenderer(false, "")
	item := model.BridgeOutboxItem{
		ID: "BRO-7", Bridge: "peer-link", Direction: model.BridgeDirectionPush,
		Status: model.BridgeOutboxPending, CreatedAt: time.Now().UTC(),
		Payload: model.BridgeSyncPayload{Bridge: "peer-link", Tickets: []model.BridgeTicketPayload{{RemoteID: "T-1", Project: "demo", Title: "x"}}},
	}
	card := OutboxBridgeItem{Item: item, LocalProjects: []string{"demo"}, TicketCount: 1}

	var admin bytes.Buffer
	if err := r.RenderOutbox(&admin, OutboxData{BridgeOutboxItems: []OutboxBridgeItem{card}, TotalPending: 1, HumanAuthenticated: true}); err != nil {
		t.Fatalf("render admin: %v", err)
	}
	for _, want := range []string{"Bridge Outbox", "peer-link", "/ui/outbox/bridge/BRO-7/approve", "/ui/outbox/bridge/BRO-7/reject"} {
		if !strings.Contains(admin.String(), want) {
			t.Fatalf("admin outbox missing %q", want)
		}
	}

	var consumer bytes.Buffer
	if err := r.RenderOutbox(&consumer, OutboxData{BridgeOutboxItems: []OutboxBridgeItem{card}, TotalPending: 1}); err != nil {
		t.Fatalf("render consumer: %v", err)
	}
	if !strings.Contains(consumer.String(), "peer-link") {
		t.Fatal("non-admin outbox should still show the bridge card")
	}
	if strings.Contains(consumer.String(), "/ui/outbox/bridge/") {
		t.Fatal("non-admin outbox must not render bridge approve/reject forms")
	}
}

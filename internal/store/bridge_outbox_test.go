package store_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestBridgeOutboxStoreRoundTripAndTransitions(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(dir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}

	payload := model.BridgeSyncPayload{
		Bridge: "family",
		Tickets: []model.BridgeTicketPayload{{
			RemoteID: "DEMO-3",
			Project:  "demo",
			Title:    "Groceries",
			Comments: []model.BridgeCommentPayload{{RemoteID: "DEMO-3/c1", Body: "milk"}},
		}},
	}
	b1, err := st.CreateBridgeOutboxItem(model.BridgeOutboxItem{
		Bridge:      "family",
		Direction:   model.BridgeDirectionPush,
		PayloadHash: "sha256:one",
		Payload:     payload,
	})
	if err != nil {
		t.Fatalf("CreateBridgeOutboxItem b1: %v", err)
	}
	if b1.ID != "BO-1" || b1.Status != model.BridgeOutboxPending || b1.CreatedAt.IsZero() {
		t.Fatalf("unexpected b1: %+v", b1)
	}
	b2, err := st.CreateBridgeOutboxItem(model.BridgeOutboxItem{Bridge: "family", Direction: model.BridgeDirectionPush, PayloadHash: "sha256:two", Payload: payload})
	if err != nil {
		t.Fatalf("CreateBridgeOutboxItem b2: %v", err)
	}
	if b2.ID != "BO-2" {
		t.Fatalf("b2 ID = %s, want BO-2", b2.ID)
	}

	got, err := st.GetBridgeOutboxItem("bo-1")
	if err != nil {
		t.Fatalf("GetBridgeOutboxItem: %v", err)
	}
	if !reflect.DeepEqual(got.Payload, payload) || got.PayloadHash != "sha256:one" || got.Bridge != "family" {
		t.Fatalf("round-trip mismatch: %+v", got)
	}

	updated, err := st.UpdateBridgeOutboxItem("BO-1", func(b *model.BridgeOutboxItem) error {
		b.Status = model.BridgeOutboxPublished
		b.ReviewedBy = "human:cookie"
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateBridgeOutboxItem: %v", err)
	}
	if updated.Status != model.BridgeOutboxPublished || updated.ReviewedBy != "human:cookie" {
		t.Fatalf("update not applied: %+v", updated)
	}

	pending, err := st.ListBridgeOutboxItems(model.BridgeOutboxPending)
	if err != nil {
		t.Fatalf("ListBridgeOutboxItems: %v", err)
	}
	if len(pending) != 1 || pending[0].ID != "BO-2" {
		t.Fatalf("pending = %+v, want only BO-2", pending)
	}
	all, err := st.ListBridgeOutboxItems("")
	if err != nil || len(all) != 2 {
		t.Fatalf("all = %d items (err %v), want 2", len(all), err)
	}

	if _, err := st.GetBridgeOutboxItem("BO-99"); err == nil {
		t.Fatal("missing item must return ErrNotFound")
	}
	if _, err := st.GetBridgeOutboxItem("../BO-1"); err == nil {
		t.Fatal("path-like ID must be rejected")
	}

	// Canonical file lives under <store>/.bridge_outbox/BO-<N>.yaml and no temp files linger.
	entries, err := os.ReadDir(filepath.Join(dir, ".bridge_outbox"))
	if err != nil {
		t.Fatalf("read .bridge_outbox: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") || !strings.HasPrefix(e.Name(), "BO-") {
			t.Fatalf("unexpected file in .bridge_outbox: %s", e.Name())
		}
	}
}

func TestBridgeOutboxListEmptyWithoutDir(t *testing.T) {
	st, err := store.NewMarkdownStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	items, err := st.ListBridgeOutboxItems("")
	if err != nil || len(items) != 0 {
		t.Fatalf("ListBridgeOutboxItems on empty store = %v, %v; want none", items, err)
	}
}

package hub

import (
	"context"
	"io"
	"log"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// startBridgeSyncer runs a scheduler for h until the test ends.
func startBridgeSyncer(t *testing.T, h *Hub, debounce time.Duration) {
	t.Helper()
	s := h.NewBridgeSyncer(log.New(io.Discard, "", 0))
	s.debounce = debounce
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("BridgeSyncer.Run did not stop after ctx cancel")
		}
	})
}

// waitFor polls cond until it holds or the deadline passes.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestBridgeSyncTriggerEventFiltersBridgeAuthoredEvents(t *testing.T) {
	cases := []struct {
		ev   model.Event
		want bool
	}{
		{model.Event{Type: "ticket.created", Project: "proj", Actor: "alice"}, true},
		{model.Event{Type: "comment.created", Project: "proj", Actor: "alice"}, true},
		{model.Event{Type: "ticket.updated", Project: "proj", Actor: "github-sync"}, true},
		{model.Event{Type: "ticket.created", Project: "proj", Actor: "bridge:peer"}, false},
		{model.Event{Type: "comment.created", Project: "proj", Actor: "Bridge:peer"}, false},
		{model.Event{Type: "ticket.acked", Project: "proj", Actor: "alice"}, false},
		{model.Event{Type: "ticket.created", Actor: "alice"}, false},
	}
	for _, c := range cases {
		if got := bridgeSyncTriggerEvent(c.ev); got != c.want {
			t.Errorf("bridgeSyncTriggerEvent(%s by %q) = %v, want %v", c.ev.Type, c.ev.Actor, got, c.want)
		}
	}
}

func TestBridgeSyncerAutoSyncsSameTrustOnStartupAndLocalMutation(t *testing.T) {
	h, _, fake := newBridgeTestHub(t, model.BridgeTrustSame, model.BridgeDirectionPush, []string{model.VisibilityPublic, model.VisibilityPeers}, nil)
	h.Config().Bridges[0].PollInterval = "1h"
	mustCreateTicket(t, h, CreateTicketInput{Title: "Before start"})
	startBridgeSyncer(t, h, 10*time.Millisecond)

	// Startup run sends the ticket that already existed.
	waitFor(t, "startup sync", func() bool { return fake.lastSyncTickets() == 1 })

	// A new local ticket is pushed without any manual BridgeSync call.
	mustCreateTicket(t, h, CreateTicketInput{Title: "Created later"})
	waitFor(t, "auto-sync of new ticket", func() bool { return fake.lastSyncTickets() == 2 })
}

func TestBridgeSyncerPollsOnEffectiveInterval(t *testing.T) {
	h, _, fake := newBridgeTestHub(t, model.BridgeTrustSame, model.BridgeDirectionPush, []string{model.VisibilityPublic, model.VisibilityPeers}, nil)
	h.Config().Bridges[0].PollInterval = "20ms"
	// Debounce is pushed out so only the poll timer can drive this sync.
	startBridgeSyncer(t, h, time.Hour)
	time.Sleep(30 * time.Millisecond)
	mustCreateTicket(t, h, CreateTicketInput{Title: "Polled"})
	waitFor(t, "poll-driven sync", func() bool { return fake.lastSyncTickets() == 1 })
}

func TestBridgeSyncerCrossTrustStagesOutboxWithoutSending(t *testing.T) {
	h, _, fake := newBridgeTestHub(t, model.BridgeTrustCross, model.BridgeDirectionPush, bridgePublicVis, nil)
	h.Config().Bridges[0].PollInterval = "1h"
	startBridgeSyncer(t, h, 10*time.Millisecond)

	mustCreateTicket(t, h, CreateTicketInput{Title: "Public work"})
	waitFor(t, "outbox staging", func() bool {
		items, err := h.ListBridgeOutbox(model.BridgeOutboxPending)
		return err == nil && len(items) == 1
	})
	if n := fake.lastSyncTickets(); n != 0 {
		t.Fatalf("cross_trust sent %d tickets before approval, want 0", n)
	}
}

func TestBridgeSyncerStopsOnContextCancel(t *testing.T) {
	h, _, _ := newBridgeTestHub(t, model.BridgeTrustSame, model.BridgeDirectionPush, nil, nil)
	s := h.NewBridgeSyncer(nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx) }()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

package hub

import (
	"context"
	"io"
	"log"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// bridgeSyncDebounce coalesces bursts of local mutations into one prompt sync.
const bridgeSyncDebounce = 500 * time.Millisecond

// BridgeSyncer runs configured bridge syncs in a single goroutine so cycles never
// overlap. It syncs every bridge at startup, on each bridge's EffectivePollInterval,
// and promptly (debounced) after a local non-bridge mutation touches one of the
// bridge's allowlisted projects. A failing bridge is logged and does not block the
// others.
type BridgeSyncer struct {
	hub      *Hub
	logger   *log.Logger
	debounce time.Duration
}

// NewBridgeSyncer builds a scheduler for the hub's configured bridges. A nil logger
// discards output.
func (h *Hub) NewBridgeSyncer(logger *log.Logger) *BridgeSyncer {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	return &BridgeSyncer{hub: h, logger: logger, debounce: bridgeSyncDebounce}
}

type bridgeSchedule struct {
	name     string
	projects map[string]bool
	interval time.Duration
	next     time.Time
}

// bridgeSyncTriggerEvent reports whether ev is a local, non-bridge mutation that
// should prompt a bridge sync. Bridge-authored events are excluded to prevent echo
// loops.
func bridgeSyncTriggerEvent(ev model.Event) bool {
	switch ev.Type {
	case "ticket.created", "ticket.updated", "comment.created":
	default:
		return false
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(ev.Actor)), bridgeAdapterPrefix) {
		return false
	}
	return strings.TrimSpace(ev.Project) != ""
}

// Run blocks until ctx is done. It is safe to call once per hub.
func (s *BridgeSyncer) Run(ctx context.Context) {
	cfg := s.hub.Config()
	if cfg == nil || len(cfg.Bridges) == 0 {
		return
	}
	now := time.Now()
	scheds := make([]*bridgeSchedule, 0, len(cfg.Bridges))
	for _, b := range cfg.Bridges {
		interval, err := b.EffectivePollInterval()
		if err != nil {
			s.logger.Printf("bridge %s: %v; using default %s", b.Name, err, config.DefaultBridgePollInterval)
			interval = config.DefaultBridgePollInterval
		}
		projects := make(map[string]bool, len(b.Projects))
		for _, p := range b.Projects {
			projects[strings.ToLower(strings.TrimSpace(p))] = true
		}
		// next == now runs every bridge once at startup.
		scheds = append(scheds, &bridgeSchedule{name: b.Name, projects: projects, interval: interval, next: now})
	}

	sub, err := s.hub.Subscribe(ctx, index.EventFilter{}, "", 0, false)
	if err != nil {
		s.logger.Printf("bridge sync: subscribe to events: %v; poll-only mode", err)
		sub = nil
	}
	var live <-chan model.Event
	if sub != nil {
		defer sub.Cancel()
		live = sub.Live
	}

	for {
		var earliest time.Time
		for _, sc := range scheds {
			if earliest.IsZero() || sc.next.Before(earliest) {
				earliest = sc.next
			}
		}
		wait := time.Until(earliest)
		if wait < 0 {
			wait = 0
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case ev, ok := <-live:
			timer.Stop()
			if !ok {
				live = nil
				continue
			}
			if !bridgeSyncTriggerEvent(ev) {
				continue
			}
			deadline := time.Now().Add(s.debounce)
			proj := strings.ToLower(strings.TrimSpace(ev.Project))
			for _, sc := range scheds {
				if sc.projects[proj] && deadline.Before(sc.next) {
					sc.next = deadline
				}
			}
		case <-timer.C:
			due := time.Now()
			for _, sc := range scheds {
				if sc.next.After(due) {
					continue
				}
				if ctx.Err() != nil {
					return
				}
				s.runBridge(ctx, sc.name)
				sc.next = time.Now().Add(sc.interval)
			}
		}
	}
}

func (s *BridgeSyncer) runBridge(ctx context.Context, name string) {
	res, err := s.hub.BridgeSync(ctx, name)
	if err != nil {
		s.logger.Printf("bridge %s: sync failed: %v", name, err)
		return
	}
	if len(res.Inbound.Errors) > 0 {
		s.logger.Printf("bridge %s: %d inbound errors (first: %s)", name, len(res.Inbound.Errors), res.Inbound.Errors[0])
	}
}

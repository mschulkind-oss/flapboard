package hub

import (
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// Secondary ticket-scoped watchers (docs/design/secondary-ticket-watch-handoff.md, D-SW1..D-SW3).
//
// The registry is ephemeral, process-local state. It counts live `watch --ticket` streams per
// (owning project, canonical ticket ID). While an entry exists, live events for that ticket are
// withheld from the owning project's broad --for stream. When the last secondary closes, the entry
// stays for the re-arm grace window; if it expires with the attention item still open, one
// unpersisted attention.pending event is published to the project's --for streams. Acknowledging
// the ticket (or a revision-bound reply) during the window drops the entry.

// AttentionPendingEventType is the live-only event type for an un-acked ticket bubbled up to a primary.
const AttentionPendingEventType = "attention.pending"

// DefaultTicketWatchGrace is the default --once re-arm window after the last secondary disconnects.
const DefaultTicketWatchGrace = 15 * time.Second

type ticketWatchKey struct {
	project string
	ticket  string
}

// ticketWatchTimer is the subset of *time.Timer the registry needs; tests inject a fake.
type ticketWatchTimer interface{ Stop() bool }

type ticketWatchEntry struct {
	conns int
	// gen identifies the grace window this entry is in. Every arm takes a fresh generation, so a
	// callback from an earlier window can never expire a newer one.
	gen   uint64
	timer ticketWatchTimer
}

type ticketWatchRegistry struct {
	mu      sync.Mutex
	closed  bool
	nextGen uint64
	after   func(d time.Duration, f func()) ticketWatchTimer
	entries map[ticketWatchKey]*ticketWatchEntry
	// afterClaim, when set, runs after an expiry claim releases tw.mu and before its wake is
	// published. Tests use it to interleave a replacement registration at that exact boundary.
	afterClaim func(ticketWatchKey)
}

func newTicketWatchRegistry() *ticketWatchRegistry {
	return &ticketWatchRegistry{
		after: func(d time.Duration, f func()) ticketWatchTimer {
			return time.AfterFunc(d, f)
		},
		entries: map[ticketWatchKey]*ticketWatchEntry{},
	}
}

// ticketWatchKeys canonicalizes ticketIDs under project through the index so aliases resolve to
// the canonical ID. Malformed or unknown IDs are skipped and duplicates collapse, so one bad entry
// never creates a partial registration for the others.
func (h *Hub) ticketWatchKeys(project string, ticketIDs []string) []ticketWatchKey {
	project = strings.ToLower(strings.TrimSpace(project))
	if project == "" || h.index == nil {
		return nil
	}
	var keys []ticketWatchKey
	seen := map[ticketWatchKey]bool{}
	for _, raw := range ticketIDs {
		raw = strings.TrimSpace(raw)
		if _, _, _, err := model.ParseTicketID(raw); err != nil {
			continue
		}
		t, _, err := h.index.GetTicket(raw)
		if err != nil {
			continue
		}
		k := ticketWatchKey{project: project, ticket: t.ID}
		if seen[k] {
			continue
		}
		seen[k] = true
		keys = append(keys, k)
	}
	return keys
}

// OpenTicketWatch registers a live ticket-scoped watcher owned by project for ticketIDs and returns
// an idempotent release func for when that stream closes. When the last watcher for a pair
// closes, the release arms a grace window of length grace (zero or negative expires at once).
// A watcher connecting before expiry cancels that window.
func (h *Hub) OpenTicketWatch(project string, ticketIDs []string, grace time.Duration) func() {
	keys := h.ticketWatchKeys(project, ticketIDs)
	if len(keys) == 0 || h.tw == nil {
		return func() {}
	}
	tw := h.tw
	tw.mu.Lock()
	if tw.closed {
		tw.mu.Unlock()
		return func() {}
	}
	for _, k := range keys {
		e := tw.entries[k]
		if e == nil {
			e = &ticketWatchEntry{}
			tw.entries[k] = e
		}
		e.conns++
		if e.timer != nil {
			e.timer.Stop()
			e.timer = nil
		}
	}
	tw.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() { h.releaseTicketWatch(keys, grace) })
	}
}

// releaseTicketWatch drops one connection from each key. A key whose last connection closed arms
// a fresh grace window (or expires immediately when the grace is not positive).
func (h *Hub) releaseTicketWatch(keys []ticketWatchKey, grace time.Duration) {
	type due struct {
		k   ticketWatchKey
		gen uint64
	}
	var immediate []due
	tw := h.tw
	tw.mu.Lock()
	for _, k := range keys {
		e := tw.entries[k]
		if e == nil || e.conns == 0 {
			continue
		}
		e.conns--
		if e.conns > 0 || tw.closed {
			continue
		}
		tw.nextGen++
		e.gen = tw.nextGen
		if grace <= 0 {
			immediate = append(immediate, due{k, e.gen})
			continue
		}
		kk, gen := k, e.gen
		e.timer = tw.after(grace, func() { h.expireTicketWatch(kk, gen) })
	}
	tw.mu.Unlock()
	for _, d := range immediate {
		h.expireTicketWatch(d.k, d.gen)
	}
}

// expireTicketWatch claims the grace window identified by gen. A stale callback, a window that has
// been re-armed, or a window cancelled by an acknowledgement does nothing.
func (h *Hub) expireTicketWatch(k ticketWatchKey, gen uint64) {
	tw := h.tw
	tw.mu.Lock()
	e := tw.entries[k]
	if tw.closed || e == nil || e.conns > 0 || e.gen != gen {
		tw.mu.Unlock()
		return
	}
	delete(tw.entries, k)
	hook := tw.afterClaim
	tw.mu.Unlock()
	if hook != nil {
		hook(k)
	}
	h.publishTicketBubbleUp(k)
}

// cancelTicketWatchGrace ends a grace window for project/ticket after an acknowledgement. A pair
// with a connected secondary keeps its suppression, because that secondary is still listening.
func (h *Hub) cancelTicketWatchGrace(project, ticketID string) {
	if h.tw == nil {
		return
	}
	keys := h.ticketWatchKeys(project, []string{ticketID})
	if len(keys) == 0 {
		return
	}
	tw := h.tw
	tw.mu.Lock()
	defer tw.mu.Unlock()
	e := tw.entries[keys[0]]
	if e == nil || e.conns > 0 {
		return
	}
	if e.timer != nil {
		e.timer.Stop()
	}
	delete(tw.entries, keys[0])
}

// TicketWatchSuppresses reports whether a live event should be withheld from f. Only broad
// project-duty streams are covered: a stream with ticket filters is a secondary, and the opt-in
// AllEvents routing flag lifts suppression. A project with a registered secondary for the event's
// ticket is covered. When every ForProject is covered the event is suppressed. When only some are
// covered, the event is suppressed unless a reduced copy of f limited to the uncovered projects still
// matches ev, so an uncovered watched project that makes ev eligible still receives it once.
func (h *Hub) TicketWatchSuppresses(f index.EventFilter, ev model.Event) bool {
	if h == nil || h.tw == nil || f.AllEvents || len(f.ForProjects) == 0 || len(f.Tickets) > 0 || ev.TicketID == "" {
		return false
	}
	// A bubble-up wake is the handoff itself: a replacement secondary that registers after the
	// expiry claim must not retroactively suppress it before live delivery.
	if ev.Type == AttentionPendingEventType {
		return false
	}
	var uncovered []string
	tw := h.tw
	tw.mu.Lock()
	for _, p := range f.ForProjects {
		if _, ok := tw.entries[ticketWatchKey{project: p, ticket: ev.TicketID}]; !ok {
			uncovered = append(uncovered, p)
		}
	}
	tw.mu.Unlock()
	if len(uncovered) == len(f.ForProjects) {
		return false
	}
	if len(uncovered) == 0 {
		return true
	}
	// tw.mu is released before any index access so the registry never nests index.mu.
	reduced := f
	reduced.ForProjects = uncovered
	if len(f.ForTopics) > 0 {
		topics, err := h.index.SubscribedTopics(uncovered)
		if err != nil {
			return false
		}
		reduced.ForTopics = topics
	}
	return !reduced.Matches(ev)
}

// publishTicketBubbleUp publishes one unpersisted attention.pending event when the ticket still has
// open attention for the project. It is never inserted into SQLite and carries no sequence.
func (h *Hub) publishTicketBubbleUp(k ticketWatchKey) {
	// A deferral only omits catch-up items from /v1/attention; the secondary's disconnect wake is live
	// and must not be hidden by an active attention deferral on the same ticket.
	res, err := h.ListAttentionWithOptions([]string{k.project}, index.AttentionOptions{
		IncludeDeferred: true,
		Now:             h.now(),
	})
	if err != nil {
		return
	}
	for _, it := range res.Items {
		if it.TicketID != k.ticket {
			continue
		}
		payload := map[string]any{
			"for_project":       k.project,
			"reason":            it.Reason,
			"title":             it.Title,
			"latest_comment_id": it.LatestCommentID,
			"latest_actor":      it.LatestActor,
		}
		if it.Revision != "" {
			payload["revision"] = it.Revision
		}
		h.publish(model.Event{
			Type:      AttentionPendingEventType,
			Project:   it.Project,
			TicketID:  it.TicketID,
			DisplayID: it.DisplayID,
			Status:    it.Status,
			Kind:      it.Kind,
			Actor:     "flapboard",
			Targets:   []string{k.project},
			Timestamp: time.Now().UTC(),
			Payload:   payload,
		})
		return
	}
}

// shutdown stops pending timers and clears the registry; later callbacks become no-ops.
func (tw *ticketWatchRegistry) shutdown() {
	tw.mu.Lock()
	defer tw.mu.Unlock()
	tw.closed = true
	for _, e := range tw.entries {
		if e.timer != nil {
			e.timer.Stop()
		}
	}
	tw.entries = map[ticketWatchKey]*ticketWatchEntry{}
}

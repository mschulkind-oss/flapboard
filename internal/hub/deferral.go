package hub

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// ErrDeferralInvalidActor is returned when defer/cancel is called without a canonical project actor.
var ErrDeferralInvalidActor = errors.New("defer requires a project actor (e.g. --as project:<slug>/agent)")

// DeferTicketResult is the outcome of Hub.DeferTicketAttention.
type DeferTicketResult struct {
	Deferred  bool                     `json:"deferred"`
	Reason    string                   `json:"reason,omitempty"`
	Deferral  *model.AttentionDeferral `json:"deferral,omitempty"`
	Project   string                   `json:"project,omitempty"`
	TicketID  string                   `json:"ticket_id,omitempty"`
	DisplayID string                   `json:"display_id,omitempty"`
}

// CancelDeferralResult is the outcome of Hub.CancelTicketDeferral.
type CancelDeferralResult struct {
	Cancelled bool   `json:"cancelled"`
	Project   string `json:"project"`
	TicketID  string `json:"ticket_id"`
	DisplayID string `json:"display_id"`
}

type deferralKey struct {
	project string
	ticket  string
}

type deferralTimerEntry struct {
	gen   uint64
	timer ticketWatchTimer
}

// deferralRegistry owns in-process expiry timers for persisted attention_deferrals rows.
// Lock-ordering invariant: mu is a leaf lock and is never held across any Index, Store,
// or pub/sub call, and never nests inside index.mu, eventMu, or store.mu.
type deferralRegistry struct {
	mu      sync.Mutex
	closed  bool
	after   func(d time.Duration, f func()) ticketWatchTimer
	entries map[deferralKey]*deferralTimerEntry
}

func newDeferralRegistry() *deferralRegistry {
	return &deferralRegistry{
		after: func(d time.Duration, f func()) ticketWatchTimer {
			return time.AfterFunc(d, f)
		},
		entries: map[deferralKey]*deferralTimerEntry{},
	}
}

func (dr *deferralRegistry) arm(d model.AttentionDeferral, delay time.Duration, fn func()) {
	k := deferralKey{project: strings.ToLower(strings.TrimSpace(d.Project)), ticket: d.TicketID}
	dr.mu.Lock()
	defer dr.mu.Unlock()
	if dr.closed {
		return
	}
	if prev, ok := dr.entries[k]; ok {
		if prev.gen > d.Gen {
			// A newer deferral already armed after this one committed.
			return
		}
		if prev.timer != nil {
			prev.timer.Stop()
		}
	}
	dr.entries[k] = &deferralTimerEntry{
		gen:   d.Gen,
		timer: dr.after(delay, fn),
	}
}

func (dr *deferralRegistry) claim(d model.AttentionDeferral, fromTimer bool) bool {
	k := deferralKey{project: strings.ToLower(strings.TrimSpace(d.Project)), ticket: d.TicketID}
	dr.mu.Lock()
	defer dr.mu.Unlock()
	if dr.closed {
		return false
	}
	e, ok := dr.entries[k]
	if fromTimer {
		if !ok || e.gen != d.Gen {
			return false
		}
		delete(dr.entries, k)
		return true
	}
	if ok && e.gen > d.Gen {
		return false
	}
	if ok && e.gen == d.Gen {
		if e.timer != nil {
			e.timer.Stop()
		}
		delete(dr.entries, k)
	}
	return true
}

func (dr *deferralRegistry) cancel(project, ticketID string) {
	if dr == nil {
		return
	}
	k := deferralKey{project: strings.ToLower(strings.TrimSpace(project)), ticket: ticketID}
	dr.mu.Lock()
	defer dr.mu.Unlock()
	if e, ok := dr.entries[k]; ok {
		if e.timer != nil {
			e.timer.Stop()
		}
		delete(dr.entries, k)
	}
}

func (dr *deferralRegistry) cancelTicket(ticketID string) {
	if dr == nil || ticketID == "" {
		return
	}
	dr.mu.Lock()
	defer dr.mu.Unlock()
	for k, e := range dr.entries {
		if k.ticket == ticketID {
			if e.timer != nil {
				e.timer.Stop()
			}
			delete(dr.entries, k)
		}
	}
}

func (dr *deferralRegistry) clear() {
	if dr == nil {
		return
	}
	dr.mu.Lock()
	defer dr.mu.Unlock()
	for k, e := range dr.entries {
		if e.timer != nil {
			e.timer.Stop()
		}
		delete(dr.entries, k)
	}
}

func (dr *deferralRegistry) shutdown() {
	if dr == nil {
		return
	}
	dr.mu.Lock()
	defer dr.mu.Unlock()
	dr.closed = true
	for k, e := range dr.entries {
		if e.timer != nil {
			e.timer.Stop()
		}
		delete(dr.entries, k)
	}
}

// DeferTicketAttention creates or renews an ephemeral, TTL-bounded deferral for one
// (project, ticket, revision) so a parent watcher can delegate triage to a short-lived worker
// and immediately re-arm without duplicate catch-up wakes for that revision.
func (h *Hub) DeferTicketAttention(id, actor, scopeProject, revision string, ttl *string) (DeferTicketResult, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return DeferTicketResult{}, fmt.Errorf("actor is required")
	}
	project := model.CanonicalProject(actor)
	if project == "" {
		return DeferTicketResult{}, ErrDeferralInvalidActor
	}
	rev, err := model.ParseTicketRevision(revision)
	if err != nil {
		return DeferTicketResult{}, err
	}
	dur, err := model.ParseDeferralTTL(ttl)
	if err != nil {
		return DeferTicketResult{}, err
	}

	ticket, comments, err := h.GetTicket(id, scopeProject)
	if err != nil {
		return DeferTicketResult{}, err
	}
	now := h.now()
	maxCommentNum := model.MaxCommentNumber(comments)
	outcome, err := model.ClassifyTicketRevision(rev, ticket.ID, ticket.Aliases, ticket.UpdatedAt, maxCommentNum, now)
	if err != nil {
		return DeferTicketResult{}, err
	}
	if outcome == model.RevisionChanged {
		cur := model.FormatTicketRevision(model.TicketRevision{
			TicketID:   ticket.ID,
			UpdatedAt:  ticket.UpdatedAt,
			CommentNum: maxCommentNum,
			ReadAt:     now,
		})
		return DeferTicketResult{}, model.DeferralRevisionChangedError{CurrentRevision: cur}
	}

	attRes, err := h.ListAttentionWithOptions([]string{project}, index.AttentionOptions{
		IncludeDeferred: true,
		Now:             now,
	})
	if err != nil {
		return DeferTicketResult{}, err
	}
	hasPending := false
	for _, it := range attRes.Items {
		if it.TicketID == ticket.ID && it.ForProject == project {
			hasPending = true
			break
		}
	}
	if !hasPending {
		_, _ = h.index.DeleteAttentionDeferral(project, ticket.ID)
		h.def.cancel(project, ticket.ID)
		return DeferTicketResult{
			Deferred:  false,
			Reason:    "no_pending_attention",
			Project:   project,
			TicketID:  ticket.ID,
			DisplayID: ticket.DisplayID(),
		}, nil
	}

	def, matched, err := h.index.UpsertAttentionDeferral(project, ticket.ID, revision, ticket.UpdatedAt, maxCommentNum, now, now.Add(dur))
	if err != nil {
		return DeferTicketResult{}, err
	}
	if !matched {
		curRev := ""
		if latest, latestComments, gerr := h.GetTicket(ticket.ID, scopeProject); gerr == nil {
			curRev = model.FormatTicketRevision(model.TicketRevision{
				TicketID:   latest.ID,
				UpdatedAt:  latest.UpdatedAt,
				CommentNum: model.MaxCommentNumber(latestComments),
				ReadAt:     h.now(),
			})
		}
		return DeferTicketResult{}, model.DeferralRevisionChangedError{CurrentRevision: curRev}
	}

	def.DisplayID = ticket.DisplayID()
	def.TTL = dur.String()
	captured := def
	h.def.arm(captured, dur, func() { h.expireDeferral(captured, true) })

	return DeferTicketResult{
		Deferred:  true,
		Deferral:  &def,
		Project:   project,
		TicketID:  ticket.ID,
		DisplayID: ticket.DisplayID(),
	}, nil
}

// CancelTicketDeferral explicitly removes any active deferral for actor's project on ticket id.
func (h *Hub) CancelTicketDeferral(id, actor, scopeProject string) (CancelDeferralResult, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return CancelDeferralResult{}, fmt.Errorf("actor is required")
	}
	project := model.CanonicalProject(actor)
	if project == "" {
		return CancelDeferralResult{}, ErrDeferralInvalidActor
	}
	ticket, _, err := h.GetTicket(id, scopeProject)
	if err != nil {
		return CancelDeferralResult{}, err
	}
	cancelled, err := h.index.DeleteAttentionDeferral(project, ticket.ID)
	if err != nil {
		return CancelDeferralResult{}, err
	}
	h.def.cancel(project, ticket.ID)
	return CancelDeferralResult{
		Cancelled: cancelled,
		Project:   project,
		TicketID:  ticket.ID,
		DisplayID: ticket.DisplayID(),
	}, nil
}

// rehydrateDeferrals restores persisted deferrals after a hub restart: overdue rows expire
// immediately (advancing per-project LatestSeq for reconnecting watchers) while unexpired rows
// arm timers for their remaining TTL.
func (h *Hub) rehydrateDeferrals() error {
	rows, err := h.index.ListAttentionDeferrals()
	if err != nil {
		return err
	}
	now := h.now()
	for _, d := range rows {
		if !now.Before(d.ExpiresAt) {
			h.expireDeferral(d, false)
			continue
		}
		remaining := d.ExpiresAt.Sub(now)
		captured := d
		h.def.arm(captured, remaining, func() { h.expireDeferral(captured, true) })
	}
	return nil
}

func (h *Hub) expireDeferral(d model.AttentionDeferral, fromTimer bool) {
	if h.def == nil || !h.def.claim(d, fromTimer) {
		return
	}
	now := h.now()
	attRes, err := h.ListAttentionWithOptions([]string{d.Project}, index.AttentionOptions{
		IncludeDeferred: true,
		Now:             now,
	})
	if err != nil {
		return
	}
	var item model.AttentionItem
	found := false
	for _, it := range attRes.Items {
		if it.TicketID == d.TicketID && it.ForProject == d.Project {
			item = it
			found = true
			break
		}
	}
	if !found {
		_ = h.index.DeleteAttentionDeferralIfGen(d.Project, d.TicketID, d.Gen)
		return
	}

	expiredEv := model.Event{
		Type:      model.AttentionDeferralExpiredEventType,
		Project:   item.Project,
		TicketID:  item.TicketID,
		DisplayID: item.DisplayID,
		Status:    item.Status,
		Kind:      item.Kind,
		Actor:     "flapboard",
		Targets:   []string{d.Project},
		Timestamp: now,
		Payload: map[string]any{
			"for_project": d.Project,
			"revision":    d.Revision,
			"reason":      item.Reason,
			"expired_at":  now.Format(time.RFC3339Nano),
		},
	}
	_, expired, err := h.index.ExpireAttentionDeferral(d, expiredEv)
	if err != nil || !expired {
		return
	}

	payload := map[string]any{
		"for_project":       d.Project,
		"reason":            item.Reason,
		"title":             item.Title,
		"latest_comment_id": item.LatestCommentID,
		"latest_actor":      item.LatestActor,
		"deferral_expired":  true,
		"deferred_revision": d.Revision,
	}
	if item.Revision != "" {
		payload["revision"] = item.Revision
	}
	h.publish(model.Event{
		Type:      AttentionPendingEventType,
		Project:   item.Project,
		TicketID:  item.TicketID,
		DisplayID: item.DisplayID,
		Status:    item.Status,
		Kind:      item.Kind,
		Actor:     "flapboard",
		Targets:   []string{d.Project},
		Timestamp: now,
		Payload:   payload,
	})
}

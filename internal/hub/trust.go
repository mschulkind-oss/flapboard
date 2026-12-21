package hub

import (
	"fmt"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

// trustActor derives the attribution for a caller-authorized trust change. Only the server-side
// principal is consulted; caller-supplied attribution is never read.
func trustActor(p policy.Principal) (kind, actor string) {
	if p.IsHuman {
		return model.TrustActorHuman, p.ID
	}
	return model.TrustActorAgent, p.ID
}

// ChangeTicketTrust records a trust change on a ticket for an authorized principal. The server
// must have already evaluated policy.ActionTrustChange for p.
func (h *Hub) ChangeTicketTrust(id string, p policy.Principal, newTrust, reason string) (model.Ticket, model.TrustChange, error) {
	kind, actor := trustActor(p)
	return h.changeTicketTrust(id, model.TrustChange{ActorKind: kind, Actor: actor, NewTrust: newTrust, Reason: reason})
}

// ChangeCommentTrust records a trust change on one comment for an authorized principal.
func (h *Hub) ChangeCommentTrust(id, commentID string, p policy.Principal, newTrust, reason string) (model.Ticket, model.Comment, model.TrustChange, error) {
	kind, actor := trustActor(p)
	return h.changeCommentTrust(id, commentID, model.TrustChange{ActorKind: kind, Actor: actor, NewTrust: newTrust, Reason: reason})
}

// ApplyTicketTrustRule records a trust change made by a named automatic rule. It is hub-internal:
// no HTTP or CLI request body can reach it.
func (h *Hub) ApplyTicketTrustRule(id, ruleID, newTrust, reason string) (model.Ticket, model.TrustChange, error) {
	if strings.TrimSpace(ruleID) == "" {
		return model.Ticket{}, model.TrustChange{}, fmt.Errorf("rule id is required")
	}
	return h.changeTicketTrust(id, model.TrustChange{ActorKind: model.TrustActorRule, Actor: "rule:" + ruleID, RuleID: ruleID, NewTrust: newTrust, Reason: reason})
}

// ApplyCommentTrustRule is the comment-target counterpart of ApplyTicketTrustRule.
func (h *Hub) ApplyCommentTrustRule(id, commentID, ruleID, newTrust, reason string) (model.Ticket, model.Comment, model.TrustChange, error) {
	if strings.TrimSpace(ruleID) == "" {
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, fmt.Errorf("rule id is required")
	}
	return h.changeCommentTrust(id, commentID, model.TrustChange{ActorKind: model.TrustActorRule, Actor: "rule:" + ruleID, RuleID: ruleID, NewTrust: newTrust, Reason: reason})
}

// ListTrustHistory returns the trust-change records for a ticket, oldest first. A non-empty
// commentID limits the result to that comment. A missing or out-of-view ticket returns store.ErrNotFound.
func (h *Hub) ListTrustHistory(id, commentID string) ([]model.TrustChange, error) {
	t, _, err := h.GetTicket(id, "")
	if err != nil {
		return nil, err
	}
	return h.index.ListTrustHistory(t.ID, commentID)
}

// changeTicketTrust writes canonical Markdown first, then updates SQLite and publishes only after
// the write succeeds. A store failure leaves SQLite and the bus untouched.
func (h *Hub) changeTicketTrust(id string, req model.TrustChange) (model.Ticket, model.TrustChange, error) {
	t, rec, err := h.store.ChangeTicketTrust(id, req)
	if err != nil {
		return model.Ticket{}, model.TrustChange{}, err
	}
	ev := trustEvent(t, rec, nil)
	if _, err := h.index.UpsertTicketTrustAndEvent(t, rec, ev); err != nil {
		return model.Ticket{}, model.TrustChange{}, fmt.Errorf("index trust change after disk write (run reindex): %w", err)
	}
	return t, rec, nil
}

// changeCommentTrust is the comment-target counterpart of changeTicketTrust.
func (h *Hub) changeCommentTrust(id, commentID string, req model.TrustChange) (model.Ticket, model.Comment, model.TrustChange, error) {
	t, c, rec, err := h.store.ChangeCommentTrust(id, commentID, req)
	if err != nil {
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, err
	}
	ev := trustEvent(t, rec, &c)
	if _, err := h.index.UpdateCommentTrustAndEvent(t, c, rec, ev); err != nil {
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, fmt.Errorf("index comment trust change after disk write (run reindex): %w", err)
	}
	return t, c, rec, nil
}

// trustEvent builds the envelope for a trust change. Its payload carries metadata only: never the
// free-text reason and never a ticket or comment body.
func trustEvent(t model.Ticket, rec model.TrustChange, c *model.Comment) model.Event {
	payload := map[string]any{
		"history_id":  rec.ID,
		"target_kind": rec.TargetKind,
		"old_trust":   rec.OldTrust,
		"new_trust":   rec.NewTrust,
		"actor_kind":  rec.ActorKind,
		"actor":       rec.Actor,
		"changed_at":  rec.ChangedAt.UTC().Format("2006-01-02T15:04:05.000000000Z"),
	}
	if rec.TargetKind == model.TrustTargetComment {
		payload["comment_id"] = rec.CommentID
	}
	if rec.RuleID != "" {
		payload["rule_id"] = rec.RuleID
	}
	if rec.SourceRef != "" {
		payload["source_ref"] = rec.SourceRef
	}
	ev := model.Event{
		Project:   t.Project,
		TicketID:  t.ID,
		DisplayID: t.DisplayID(),
		Status:    t.Status,
		Kind:      t.Kind,
		Actor:     rec.Actor,
		Watchers:  t.Watchers,
		Topics:    t.Topics,
		Trust:     rec.NewTrust,
		SourceRef: rec.SourceRef,
		Payload:   payload,
	}
	if c != nil {
		ev.Provenance = c.Provenance
	}
	return ev
}

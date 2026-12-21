package model

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
)

// Trust-change targets and writer kinds for canonical trust history.
const (
	TrustTargetTicket  = "ticket"
	TrustTargetComment = "comment"

	TrustActorHuman = "human"
	TrustActorAgent = "agent"
	TrustActorRule  = "rule"
)

// TrustChange is one immutable record of a ticket or comment trust change. It lives in
// <ticket-dir>/trust-history/<YYYYMMDDTHHMMSSZ>-<ULID>.md with an empty Markdown body.
type TrustChange struct {
	ID         string    `yaml:"id" json:"id"`
	TicketID   string    `yaml:"ticket_id" json:"ticket_id"`
	TargetKind string    `yaml:"target_kind" json:"target_kind"`
	CommentID  string    `yaml:"comment_id,omitempty" json:"comment_id,omitempty"`
	OldTrust   string    `yaml:"old_trust" json:"old_trust"`
	NewTrust   string    `yaml:"new_trust" json:"new_trust"`
	SourceRef  string    `yaml:"source_ref,omitempty" json:"source_ref,omitempty"`
	Provenance string    `yaml:"provenance,omitempty" json:"provenance,omitempty"`
	ActorKind  string    `yaml:"actor_kind" json:"actor_kind"`
	Actor      string    `yaml:"actor" json:"actor"`
	RuleID     string    `yaml:"rule_id,omitempty" json:"rule_id,omitempty"`
	Reason     string    `yaml:"reason" json:"reason"`
	ChangedAt  time.Time `yaml:"changed_at" json:"changed_at"`
}

// NormalizeTrust accepts trusted, peer, or untrusted (case-insensitive, trimmed) and fails closed.
func NormalizeTrust(s string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	switch v {
	case TrustTrusted, TrustPeer, TrustUntrusted:
		return v, nil
	}
	return "", fmt.Errorf("invalid trust %q: want trusted, peer, or untrusted", s)
}

// ValidateTrustChange checks every invariant of a trust-history record.
func ValidateTrustChange(rec TrustChange) error {
	parsedID, err := ulid.ParseStrict(rec.ID)
	if err != nil {
		return fmt.Errorf("trust change id must be a ULID: %w", err)
	}
	if parsedID.String() != rec.ID {
		return fmt.Errorf("trust change id %q must be canonical uppercase ULID", rec.ID)
	}
	canonicalTicket, _, _, err := ParseTicketID(rec.TicketID)
	if err != nil {
		return fmt.Errorf("trust change ticket_id: %w", err)
	}
	if canonicalTicket != rec.TicketID {
		return fmt.Errorf("trust change ticket_id %q must be canonical %q", rec.TicketID, canonicalTicket)
	}
	switch rec.TargetKind {
	case TrustTargetTicket:
		if rec.CommentID != "" {
			return errors.New("ticket trust change must not carry comment_id")
		}
	case TrustTargetComment:
		if NormalizeCommentID(rec.CommentID) == "" || NormalizeCommentID(rec.CommentID) != rec.CommentID {
			return errors.New("comment trust change requires a normalized comment_id")
		}
	default:
		return fmt.Errorf("invalid trust change target_kind %q", rec.TargetKind)
	}
	if rec.OldTrust != "" {
		oldTrust, err := NormalizeTrust(rec.OldTrust)
		if err != nil {
			return fmt.Errorf("old_trust: %w", err)
		}
		if oldTrust != rec.OldTrust {
			return fmt.Errorf("old_trust %q must be lowercase and trimmed", rec.OldTrust)
		}
	}
	newTrust, err := NormalizeTrust(rec.NewTrust)
	if err != nil {
		return fmt.Errorf("new_trust: %w", err)
	}
	if newTrust != rec.NewTrust {
		return fmt.Errorf("new_trust %q must be lowercase", rec.NewTrust)
	}
	if rec.NewTrust == rec.OldTrust {
		return errors.New("trust change must change the trust level")
	}
	switch rec.ActorKind {
	case TrustActorHuman, TrustActorAgent:
		if rec.RuleID != "" {
			return errors.New("rule_id is only valid for rule actors")
		}
	case TrustActorRule:
		if strings.TrimSpace(rec.RuleID) == "" {
			return errors.New("rule actor requires rule_id")
		}
		if rec.Actor != "rule:"+rec.RuleID {
			return fmt.Errorf("rule actor must be rule:%s", rec.RuleID)
		}
	default:
		return fmt.Errorf("invalid actor_kind %q", rec.ActorKind)
	}
	if strings.TrimSpace(rec.Actor) == "" {
		return errors.New("trust change actor is required")
	}
	if rec.Reason == "" || strings.TrimSpace(rec.Reason) != rec.Reason {
		return errors.New("trust change reason must be non-empty and trimmed")
	}
	if len(rec.Reason) > MaxBodyBytes {
		return fmt.Errorf("trust change reason exceeds %d bytes", MaxBodyBytes)
	}
	if rec.ChangedAt.IsZero() {
		return errors.New("trust change changed_at is required")
	}
	return nil
}

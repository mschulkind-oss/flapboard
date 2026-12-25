package model

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// AttentionDeferralExpiredEventType is the ephemeral event type written when an active
// revision-scoped attention deferral expires while the ticket still has pending attention.
const AttentionDeferralExpiredEventType = "attention.deferral_expired"

// DefaultDeferralTTL is used when POST /v1/tickets/{id}/defer omits ttl.
const DefaultDeferralTTL = 5 * time.Minute

// MaxDeferralTTL caps a single attention deferral so it stays crash-recovery protection rather than a mute.
const MaxDeferralTTL = 24 * time.Hour

// ErrInvalidDeferralTTL is returned when a deferral TTL is malformed, non-positive, or exceeds MaxDeferralTTL.
var ErrInvalidDeferralTTL = errors.New("invalid deferral ttl")

// ErrDeferralRevisionChanged is returned when a ticket changed after the revision token supplied to defer.
var ErrDeferralRevisionChanged = errors.New("ticket changed since revision")

// DeferralRevisionChangedError wraps ErrDeferralRevisionChanged with the ticket's current revision token.
type DeferralRevisionChangedError struct {
	CurrentRevision string
}

func (e DeferralRevisionChangedError) Error() string {
	if e.CurrentRevision != "" {
		return fmt.Sprintf("ticket changed since revision; current revision is %s", e.CurrentRevision)
	}
	return ErrDeferralRevisionChanged.Error()
}

func (e DeferralRevisionChangedError) Unwrap() error {
	return ErrDeferralRevisionChanged
}

// AttentionDeferral is an ephemeral, TTL-bounded suppression record for one (project, ticket_id)
// bound to a specific ticket revision and event sequence.
type AttentionDeferral struct {
	Project     string    `json:"project,omitempty"`
	TicketID    string    `json:"ticket_id,omitempty"`
	DisplayID   string    `json:"display_id,omitempty"`
	Revision    string    `json:"revision"`
	UpdatedAt   time.Time `json:"-"`
	CommentNum  int       `json:"-"`
	DeferredSeq int64     `json:"-"`
	DeferredAt  time.Time `json:"deferred_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	TTL         string    `json:"ttl,omitempty"`
	Gen         uint64    `json:"-"`
}

// AttentionDeferralInfo is the additive deferral metadata attached to AttentionItem when
// GET /v1/attention?include_deferred=1 is requested.
type AttentionDeferralInfo struct {
	Revision   string    `json:"revision"`
	DeferredAt time.Time `json:"deferred_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// ParseDeferralTTL validates a deferral TTL. A nil pointer selects DefaultDeferralTTL; an
// explicit empty/whitespace string, malformed duration, non-positive duration, or duration
// exceeding MaxDeferralTTL returns an error wrapping ErrInvalidDeferralTTL.
func ParseDeferralTTL(raw *string) (time.Duration, error) {
	if raw == nil {
		return DefaultDeferralTTL, nil
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return 0, fmt.Errorf("%w: ttl must be a positive duration", ErrInvalidDeferralTTL)
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalidDeferralTTL, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%w: ttl must be > 0", ErrInvalidDeferralTTL)
	}
	if d > MaxDeferralTTL {
		return 0, fmt.Errorf("%w: ttl %s exceeds maximum %s", ErrInvalidDeferralTTL, d, MaxDeferralTTL)
	}
	return d, nil
}

// DeferralCoversTicket reports whether d still suppresses catch-up attention for a ticket at now.
// Any expiration, ticket updated_at change, comment-count change, or newer attention-relevant
// event sequence immediately invalidates coverage.
func DeferralCoversTicket(d AttentionDeferral, updatedAt time.Time, maxCommentNum int, latestRelevantSeq int64, now time.Time) bool {
	return now.Before(d.ExpiresAt) &&
		updatedAt.Equal(d.UpdatedAt) &&
		maxCommentNum == d.CommentNum &&
		latestRelevantSeq <= d.DeferredSeq
}

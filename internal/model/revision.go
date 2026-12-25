package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// RevisionOutcome is the classification of a revision token against a ticket's current state.
type RevisionOutcome int

const (
	// RevisionUnchanged means the token's updated_at and comment number match the ticket's.
	RevisionUnchanged RevisionOutcome = iota
	// RevisionChanged means the ticket changed after the read the token describes.
	RevisionChanged
)

// ErrInvalidRevision is returned when a revision token would hide something if accepted.
var ErrInvalidRevision = errors.New("invalid revision")

// TicketRevision is the state a reader saw on a GET of a ticket:
// <ticket ID>~<updated_at RFC3339Nano>~c<highest comment number>~<read_at RFC3339Nano>.
type TicketRevision struct {
	TicketID   string
	UpdatedAt  time.Time
	CommentNum int
	ReadAt     time.Time
}

// FormatTicketRevision renders a revision token. Times are formatted as RFC3339Nano in UTC.
func FormatTicketRevision(r TicketRevision) string {
	return strings.Join([]string{
		r.TicketID,
		r.UpdatedAt.UTC().Format(time.RFC3339Nano),
		"c" + strconv.Itoa(r.CommentNum),
		r.ReadAt.UTC().Format(time.RFC3339Nano),
	}, "~")
}

// ParseTicketRevision parses a revision token. It only checks shape; classification is separate.
func ParseTicketRevision(raw string) (TicketRevision, error) {
	parts := strings.Split(strings.TrimSpace(raw), "~")
	if len(parts) != 4 {
		return TicketRevision{}, fmt.Errorf("%w: malformed revision token", ErrInvalidRevision)
	}
	id := strings.TrimSpace(parts[0])
	if id == "" {
		return TicketRevision{}, fmt.Errorf("%w: malformed revision token", ErrInvalidRevision)
	}
	updated, err := time.Parse(time.RFC3339Nano, parts[1])
	if err != nil {
		return TicketRevision{}, fmt.Errorf("%w: malformed updated_at", ErrInvalidRevision)
	}
	n, ok := parseCanonicalCommentNum(parts[2])
	if !ok {
		return TicketRevision{}, fmt.Errorf("%w: malformed comment number", ErrInvalidRevision)
	}
	if updated.IsZero() {
		return TicketRevision{}, fmt.Errorf("%w: zero updated_at", ErrInvalidRevision)
	}
	readAt, err := time.Parse(time.RFC3339Nano, parts[3])
	if err != nil {
		return TicketRevision{}, fmt.Errorf("%w: malformed read_at", ErrInvalidRevision)
	}
	if readAt.IsZero() {
		return TicketRevision{}, fmt.Errorf("%w: zero read_at", ErrInvalidRevision)
	}
	return TicketRevision{TicketID: id, UpdatedAt: updated, CommentNum: n, ReadAt: readAt}, nil
}

// parseCanonicalCommentNum accepts only c<N> with ASCII digits and no sign, in canonical form
// (no leading zeros except c0 itself). It rejects forms such as c+1, c-0, and c01.
func parseCanonicalCommentNum(raw string) (int, bool) {
	if len(raw) < 2 || raw[0] != 'c' {
		return 0, false
	}
	digits := raw[1:]
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(digits)
	if err != nil || strconv.Itoa(n) != digits {
		return 0, false
	}
	return n, true
}

// ClassifyTicketRevision decides whether a token may be accepted against the ticket's current
// state. It returns ErrInvalidRevision (wrapped) when accepting it could hide something: the
// token names another ticket (neither canonicalID nor aliases), its comment number is above the
// ticket's, or its read_at is later than now. Otherwise it reports unchanged or changed.
func ClassifyTicketRevision(r TicketRevision, canonicalID string, aliases []string, updatedAt time.Time, maxCommentNum int, now time.Time) (RevisionOutcome, error) {
	known := strings.EqualFold(r.TicketID, canonicalID)
	for _, a := range aliases {
		if strings.EqualFold(r.TicketID, a) {
			known = true
		}
	}
	if !known {
		return 0, fmt.Errorf("%w: token names another ticket", ErrInvalidRevision)
	}
	if r.CommentNum > maxCommentNum {
		return 0, fmt.Errorf("%w: token comment number is above the ticket's", ErrInvalidRevision)
	}
	if r.ReadAt.After(now) {
		return 0, fmt.Errorf("%w: read_at is in the future", ErrInvalidRevision)
	}
	if r.UpdatedAt.Equal(updatedAt) && r.CommentNum == maxCommentNum {
		return RevisionUnchanged, nil
	}
	return RevisionChanged, nil
}

// MaxCommentNumber returns the highest numeric comment ID (c<N>) across comments, or 0 if none.
func MaxCommentNumber(comments []Comment) int {
	maxN := 0
	for _, c := range comments {
		if n, err := strconv.Atoi(strings.TrimPrefix(c.ID, "c")); err == nil && n > maxN {
			maxN = n
		}
	}
	return maxN
}

package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Judgment-request actions and statuses. A request lives in
// <ticket-dir>/judgment-requests.yaml and never in ticket.md frontmatter.
const (
	JudgmentActionBuild  = "build"
	JudgmentActionDesign = "design"

	JudgmentStatusPending  = "pending"
	JudgmentStatusApproved = "approved"
	JudgmentStatusDeferred = "deferred"
	JudgmentStatusDeclined = "declined"
)

// JudgmentRequest is one agent request for a human judgment on a ticket. Summary and
// recommendation are agent text; decided_* and decision_note are set on human resolution.
type JudgmentRequest struct {
	ID             string    `yaml:"id" json:"id"`
	Action         string    `yaml:"action" json:"action"`
	Status         string    `yaml:"status" json:"status"`
	Requester      string    `yaml:"requester" json:"requester"`
	Summary        string    `yaml:"summary" json:"summary"`
	Recommendation string    `yaml:"recommendation,omitempty" json:"recommendation,omitempty"`
	RequestedAt    time.Time `yaml:"requested_at" json:"requested_at"`
	DecidedBy      string    `yaml:"decided_by,omitempty" json:"decided_by,omitempty"`
	DecidedAt      time.Time `yaml:"decided_at,omitempty" json:"decided_at,omitempty"`
	DecisionNote   string    `yaml:"decision_note,omitempty" json:"decision_note,omitempty"`
}

// NormalizeJudgmentAction accepts only the exact known actions and fails closed otherwise.
func NormalizeJudgmentAction(s string) (string, error) {
	switch s {
	case JudgmentActionBuild, JudgmentActionDesign:
		return s, nil
	}
	return "", fmt.Errorf("invalid judgment action %q: want build or design", s)
}

// NormalizeJudgmentStatus accepts only the exact known statuses and fails closed otherwise.
func NormalizeJudgmentStatus(s string) (string, error) {
	switch s {
	case JudgmentStatusPending, JudgmentStatusApproved, JudgmentStatusDeferred, JudgmentStatusDeclined:
		return s, nil
	}
	return "", fmt.Errorf("invalid judgment status %q: want pending, approved, deferred, or declined", s)
}

// JudgmentRequestSeq parses a canonical "JR-<N>" ID and returns N. Leading zeros, signs,
// and other spellings are rejected so each request has exactly one textual ID.
func JudgmentRequestSeq(id string) (int, error) {
	num, ok := strings.CutPrefix(id, "JR-")
	if !ok {
		return 0, fmt.Errorf("judgment request id %q must look like JR-<N>", id)
	}
	n, err := strconv.Atoi(num)
	if err != nil || n < 1 || "JR-"+strconv.Itoa(n) != id {
		return 0, fmt.Errorf("judgment request id %q must look like JR-<N>", id)
	}
	return n, nil
}

// ValidateJudgmentRequest checks every invariant of a canonical judgment record.
func ValidateJudgmentRequest(rec JudgmentRequest) error {
	if _, err := JudgmentRequestSeq(rec.ID); err != nil {
		return err
	}
	if _, err := NormalizeJudgmentAction(rec.Action); err != nil {
		return err
	}
	status, err := NormalizeJudgmentStatus(rec.Status)
	if err != nil {
		return err
	}
	if err := checkJudgmentText("requester", rec.Requester, false); err != nil {
		return err
	}
	if err := checkJudgmentText("summary", rec.Summary, false); err != nil {
		return err
	}
	if err := checkJudgmentText("recommendation", rec.Recommendation, true); err != nil {
		return err
	}
	if rec.RequestedAt.IsZero() {
		return errors.New("judgment request requested_at is required")
	}
	if status == JudgmentStatusPending {
		if rec.DecidedBy != "" || !rec.DecidedAt.IsZero() || rec.DecisionNote != "" {
			return fmt.Errorf("pending judgment request %s must not carry decision fields", rec.ID)
		}
		return nil
	}
	if err := checkJudgmentText("decided_by", rec.DecidedBy, false); err != nil {
		return err
	}
	if rec.DecidedAt.IsZero() {
		return fmt.Errorf("judgment request %s requires decided_at once %s", rec.ID, status)
	}
	return checkJudgmentText("decision_note", rec.DecisionNote, true)
}

// checkJudgmentText enforces trimmed, non-blank, size-bounded text. Optional text may be empty.
func checkJudgmentText(field, s string, optional bool) error {
	if s == "" {
		if optional {
			return nil
		}
		return fmt.Errorf("judgment request %s is required", field)
	}
	if strings.TrimSpace(s) == "" || strings.TrimSpace(s) != s {
		return fmt.Errorf("judgment request %s must be non-blank and trimmed", field)
	}
	if len(s) > MaxBodyBytes {
		return fmt.Errorf("judgment request %s exceeds %d bytes", field, MaxBodyBytes)
	}
	return nil
}

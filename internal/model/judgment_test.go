package model

import (
	"strings"
	"testing"
	"time"
)

func validJudgment() JudgmentRequest {
	return JudgmentRequest{
		ID:             "JR-1",
		Action:         JudgmentActionBuild,
		Status:         JudgmentStatusPending,
		Requester:      "participant:worker",
		Summary:        "Intended behavior for empty query is unclear.",
		Recommendation: "Return 400 invalid_query.",
		RequestedAt:    time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
	}
}

func TestValidateJudgmentRequestAcceptsCanonicalRecords(t *testing.T) {
	pending := validJudgment()
	if err := ValidateJudgmentRequest(pending); err != nil {
		t.Fatalf("pending: %v", err)
	}
	decided := validJudgment()
	decided.ID = "JR-2"
	decided.Status = JudgmentStatusApproved
	decided.DecidedBy = "human"
	decided.DecidedAt = decided.RequestedAt.Add(time.Minute)
	decided.DecisionNote = "Approved."
	decided.Recommendation = ""
	if err := ValidateJudgmentRequest(decided); err != nil {
		t.Fatalf("decided: %v", err)
	}
}

func TestValidateJudgmentRequestFailsClosed(t *testing.T) {
	long := strings.Repeat("x", MaxBodyBytes+1)
	cases := map[string]func(r *JudgmentRequest){
		"bad id":                func(r *JudgmentRequest) { r.ID = "JR-01" },
		"zero id":               func(r *JudgmentRequest) { r.ID = "JR-0" },
		"unknown action":        func(r *JudgmentRequest) { r.Action = "ship" },
		"unknown status":        func(r *JudgmentRequest) { r.Status = "queued" },
		"blank summary":         func(r *JudgmentRequest) { r.Summary = "   " },
		"untrimmed summary":     func(r *JudgmentRequest) { r.Summary = " hi" },
		"oversized summary":     func(r *JudgmentRequest) { r.Summary = long },
		"blank recommendation":  func(r *JudgmentRequest) { r.Recommendation = " " },
		"oversized recommend":   func(r *JudgmentRequest) { r.Recommendation = long },
		"missing requester":     func(r *JudgmentRequest) { r.Requester = "" },
		"missing requested_at":  func(r *JudgmentRequest) { r.RequestedAt = time.Time{} },
		"pending with decision": func(r *JudgmentRequest) { r.DecidedBy = "human" },
		"approved without decider": func(r *JudgmentRequest) {
			r.Status = JudgmentStatusApproved
			r.DecidedAt = r.RequestedAt
		},
		"approved without decided_at": func(r *JudgmentRequest) {
			r.Status = JudgmentStatusDeclined
			r.DecidedBy = "human"
		},
	}
	for name, mutate := range cases {
		r := validJudgment()
		mutate(&r)
		if err := ValidateJudgmentRequest(r); err == nil {
			t.Errorf("%s: accepted %+v", name, r)
		}
	}
}

func TestJudgmentRequestSeqIsCanonical(t *testing.T) {
	if n, err := JudgmentRequestSeq("JR-12"); err != nil || n != 12 {
		t.Fatalf("JR-12 = %d, %v", n, err)
	}
	for _, bad := range []string{"", "JR-", "jr-1", "JR-+1", "JR-01", "R-1", "JR-1 "} {
		if _, err := JudgmentRequestSeq(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := NormalizeJudgmentAction("Build"); err == nil {
		t.Error("action normalization must not fold case")
	}
	if _, err := NormalizeJudgmentStatus("open"); err == nil {
		t.Error("unknown status accepted")
	}
}

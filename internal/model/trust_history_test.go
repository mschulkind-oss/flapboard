package model

import (
	"strings"
	"testing"
	"time"
)

const testULID = "01JXYZ8K4M2N6P8Q0R2S4T6V8W"

func validTrustRecord() TrustChange {
	return TrustChange{
		ID:         testULID,
		TicketID:   "FLAPBOARD-42",
		TargetKind: TrustTargetComment,
		CommentID:  "c3",
		OldTrust:   TrustUntrusted,
		NewTrust:   TrustPeer,
		ActorKind:  TrustActorHuman,
		Actor:      "human:cookie",
		Reason:     "maintainer confirmed reporter account",
		ChangedAt:  time.Date(2026, 12, 21, 14, 5, 12, 123456789, time.UTC),
	}
}

func TestNormalizeTrustTable(t *testing.T) {
	cases := []struct {
		in, want string
		wantErr  bool
	}{
		{"trusted", "trusted", false},
		{"  PEER ", "peer", false},
		{"Untrusted", "untrusted", false},
		{"", "", true},
		{"   ", "", true},
		{"sideways", "", true},
	}
	for _, tc := range cases {
		got, err := NormalizeTrust(tc.in)
		if (err != nil) != tc.wantErr {
			t.Errorf("NormalizeTrust(%q) err = %v, wantErr %v", tc.in, err, tc.wantErr)
		}
		if got != tc.want {
			t.Errorf("NormalizeTrust(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestValidateTrustChangeTable(t *testing.T) {
	ticketRec := func() TrustChange {
		r := validTrustRecord()
		r.TargetKind = TrustTargetTicket
		r.CommentID = ""
		return r
	}
	ruleRec := func() TrustChange {
		r := validTrustRecord()
		r.ActorKind = TrustActorRule
		r.RuleID = "dependabot-trusted"
		r.Actor = "rule:dependabot-trusted"
		return r
	}
	cases := []struct {
		name    string
		mutate  func(r *TrustChange)
		base    func() TrustChange
		wantErr bool
	}{
		{name: "valid comment", base: validTrustRecord},
		{name: "valid ticket", base: ticketRec},
		{name: "valid rule", base: ruleRec},
		{name: "unset old trust is truthful", base: validTrustRecord, mutate: func(r *TrustChange) { r.OldTrust = "" }},
		{name: "empty id", base: validTrustRecord, mutate: func(r *TrustChange) { r.ID = "" }, wantErr: true},
		{name: "non-ulid id", base: validTrustRecord, mutate: func(r *TrustChange) { r.ID = "not-a-ulid" }, wantErr: true},
		{name: "lowercase ulid rejected by strict parse", base: validTrustRecord, mutate: func(r *TrustChange) { r.ID = strings.ToLower(testULID) }, wantErr: true},
		{name: "non-canonical ticket id", base: validTrustRecord, mutate: func(r *TrustChange) { r.TicketID = "flapboard-42" }, wantErr: true},
		{name: "malformed ticket id", base: validTrustRecord, mutate: func(r *TrustChange) { r.TicketID = "42" }, wantErr: true},
		{name: "ticket with comment id", base: ticketRec, mutate: func(r *TrustChange) { r.CommentID = "c1" }, wantErr: true},
		{name: "comment missing comment id", base: validTrustRecord, mutate: func(r *TrustChange) { r.CommentID = "" }, wantErr: true},
		{name: "comment id not normalized", base: validTrustRecord, mutate: func(r *TrustChange) { r.CommentID = "C3" }, wantErr: true},
		{name: "unknown target kind", base: validTrustRecord, mutate: func(r *TrustChange) { r.TargetKind = "thread" }, wantErr: true},
		{name: "old trust unknown", base: validTrustRecord, mutate: func(r *TrustChange) { r.OldTrust = "maybe" }, wantErr: true},
		{name: "old trust not trimmed", base: validTrustRecord, mutate: func(r *TrustChange) { r.OldTrust = " peer" }, wantErr: true},
		{name: "new trust uppercase", base: validTrustRecord, mutate: func(r *TrustChange) { r.NewTrust = "Peer" }, wantErr: true},
		{name: "new trust empty", base: validTrustRecord, mutate: func(r *TrustChange) { r.NewTrust = "" }, wantErr: true},
		{name: "old equals new", base: validTrustRecord, mutate: func(r *TrustChange) { r.NewTrust = TrustUntrusted }, wantErr: true},
		{name: "unset old and new empty", base: validTrustRecord, mutate: func(r *TrustChange) { r.OldTrust = ""; r.NewTrust = "" }, wantErr: true},
		{name: "unknown actor kind", base: validTrustRecord, mutate: func(r *TrustChange) { r.ActorKind = "bot" }, wantErr: true},
		{name: "empty actor", base: validTrustRecord, mutate: func(r *TrustChange) { r.Actor = " " }, wantErr: true},
		{name: "human with rule id", base: validTrustRecord, mutate: func(r *TrustChange) { r.RuleID = "x" }, wantErr: true},
		{name: "rule without rule id", base: ruleRec, mutate: func(r *TrustChange) { r.RuleID = "" }, wantErr: true},
		{name: "rule actor mismatch", base: ruleRec, mutate: func(r *TrustChange) { r.Actor = "rule:other" }, wantErr: true},
		{name: "reason empty", base: validTrustRecord, mutate: func(r *TrustChange) { r.Reason = "" }, wantErr: true},
		{name: "reason whitespace only", base: validTrustRecord, mutate: func(r *TrustChange) { r.Reason = "   " }, wantErr: true},
		{name: "reason untrimmed", base: validTrustRecord, mutate: func(r *TrustChange) { r.Reason = " ok " }, wantErr: true},
		{name: "reason at cap", base: validTrustRecord, mutate: func(r *TrustChange) { r.Reason = strings.Repeat("a", MaxBodyBytes) }},
		{name: "reason over cap", base: validTrustRecord, mutate: func(r *TrustChange) { r.Reason = strings.Repeat("a", MaxBodyBytes+1) }, wantErr: true},
		{name: "zero changed_at", base: validTrustRecord, mutate: func(r *TrustChange) { r.ChangedAt = time.Time{} }, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := tc.base()
			if tc.mutate != nil {
				tc.mutate(&rec)
			}
			err := ValidateTrustChange(rec)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateTrustChange err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

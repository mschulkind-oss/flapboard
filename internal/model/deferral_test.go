package model

import (
	"errors"
	"testing"
	"time"
)

func TestParseDeferralTTL(t *testing.T) {
	strPtr := func(s string) *string { return &s }

	got, err := ParseDeferralTTL(nil)
	if err != nil || got != DefaultDeferralTTL {
		t.Fatalf("ParseDeferralTTL(nil) = (%v, %v), want (%v, nil)", got, err, DefaultDeferralTTL)
	}

	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"30s", 30 * time.Second},
		{"5m", 5 * time.Minute},
		{" 2h ", 2 * time.Hour},
		{"24h", MaxDeferralTTL},
	} {
		got, err := ParseDeferralTTL(strPtr(tc.raw))
		if err != nil || got != tc.want {
			t.Fatalf("ParseDeferralTTL(%q) = (%v, %v), want (%v, nil)", tc.raw, got, err, tc.want)
		}
	}

	for _, bad := range []string{"", "   ", "0s", "-1m", "not-a-duration", "24h1s", "48h"} {
		if _, err := ParseDeferralTTL(strPtr(bad)); !errors.Is(err, ErrInvalidDeferralTTL) {
			t.Fatalf("ParseDeferralTTL(%q) err = %v, want ErrInvalidDeferralTTL", bad, err)
		}
	}
}

func TestDeferralCoversTicket(t *testing.T) {
	t0 := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	d := AttentionDeferral{
		Project:     "alpha",
		TicketID:    "ALPHA-1",
		UpdatedAt:   t0,
		CommentNum:  2,
		DeferredSeq: 50,
		DeferredAt:  t0,
		ExpiresAt:   t0.Add(5 * time.Minute),
	}

	if !DeferralCoversTicket(d, t0, 2, 50, t0.Add(time.Minute)) {
		t.Fatal("expected exact matching active deferral to cover ticket")
	}
	if !DeferralCoversTicket(d, t0, 2, 49, t0.Add(time.Minute)) {
		t.Fatal("expected lower relevant seq to remain covered")
	}
	if DeferralCoversTicket(d, t0, 2, 50, d.ExpiresAt) {
		t.Fatal("expected deferral at exact ExpiresAt to stop covering ticket")
	}
	if DeferralCoversTicket(d, t0, 2, 50, d.ExpiresAt.Add(time.Nanosecond)) {
		t.Fatal("expected expired deferral not to cover ticket")
	}
	if DeferralCoversTicket(d, t0.Add(time.Nanosecond), 2, 50, t0.Add(time.Minute)) {
		t.Fatal("expected changed updated_at to invalidate coverage")
	}
	if DeferralCoversTicket(d, t0.Add(-time.Nanosecond), 2, 50, t0.Add(time.Minute)) {
		t.Fatal("expected earlier updated_at to invalidate coverage")
	}
	if DeferralCoversTicket(d, t0, 1, 50, t0.Add(time.Minute)) {
		t.Fatal("expected lower comment number to invalidate coverage")
	}
	if DeferralCoversTicket(d, t0, 3, 50, t0.Add(time.Minute)) {
		t.Fatal("expected newer comment number to invalidate coverage")
	}
	if DeferralCoversTicket(d, t0, 2, 51, t0.Add(time.Minute)) {
		t.Fatal("expected newer relevant event seq to invalidate coverage")
	}
}

func TestMaxCommentNumber(t *testing.T) {
	if got := MaxCommentNumber(nil); got != 0 {
		t.Fatalf("MaxCommentNumber(nil) = %d, want 0", got)
	}
	comments := []Comment{{ID: "c1"}, {ID: "c12"}, {ID: "c3"}, {ID: "bad"}}
	if got := MaxCommentNumber(comments); got != 12 {
		t.Fatalf("MaxCommentNumber = %d, want 12", got)
	}
}

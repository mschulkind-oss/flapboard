//go:build !bridge_only

package model

import (
	"testing"
	"time"
)

func i64(v int64) *int64 { return &v }

func TestHumanQueueLessOrdersBucketRankCreatedID(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mk := func(id, prio string, rank *int64, age int) Ticket {
		return Ticket{ID: id, Priority: prio, HumanRank: rank, CreatedAt: base.Add(time.Duration(age) * time.Hour)}
	}
	got := []Ticket{
		mk("T-5", "low", i64(0), 0),
		mk("T-4", "normal", nil, 2),
		mk("T-3", "normal", nil, 1),
		mk("T-2", "normal", i64(9), 3),
		mk("T-1", "urgent", nil, 4),
		mk("T-6", "normal", i64(-1), 5),
	}
	SortHumanQueue(got)
	want := []string{"T-1", "T-6", "T-2", "T-3", "T-4", "T-5"}
	for i, id := range want {
		if got[i].ID != id {
			t.Fatalf("position %d = %s, want %s (order %v)", i, got[i].ID, id, ids(got))
		}
	}
}

func TestHumanQueueLessBreaksTiesByIDWhenCreatedEqual(t *testing.T) {
	ts := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := Ticket{ID: "A-2", Priority: "normal", CreatedAt: ts}
	b := Ticket{ID: "A-1", Priority: "normal", CreatedAt: ts}
	if !HumanQueueLess(b, a) || HumanQueueLess(a, b) {
		t.Fatal("equal bucket/rank/created must order by ID ascending")
	}
}

func TestSelfFiledUsesRequesterThenReporter(t *testing.T) {
	cases := []struct {
		name string
		t    Ticket
		want bool
	}{
		{"requester matches", Ticket{Project: "alpha", Request: &HumanRequest{Requester: "project:alpha/agent"}, Reporter: "human:x"}, true},
		{"requester other project", Ticket{Project: "alpha", Request: &HumanRequest{Requester: "project:beta/agent"}, Reporter: "project:alpha/agent"}, false},
		{"no requester falls back to reporter", Ticket{Project: "Alpha", Reporter: "project:alpha/agent"}, true},
		{"neither carries a project", Ticket{Project: "alpha", Reporter: "human:matt"}, false},
	}
	for _, c := range cases {
		if got := SelfFiled(c.t); got != c.want {
			t.Errorf("%s: SelfFiled = %v, want %v", c.name, got, c.want)
		}
	}
}

func ids(ts []Ticket) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.ID)
	}
	return out
}

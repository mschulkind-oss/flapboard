//go:build !bridge_only

package model

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestWatcherRuleIsTicketLocalAndHelpersDoNotMutate(t *testing.T) {
	at := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	a := Ticket{ID: "A-1", Status: "open", WatcherRules: map[string]WatcherRule{
		"project:x": {States: []string{"paused"}},
	}}
	b := Ticket{ID: "B-1", Status: "open", WatcherRules: map[string]WatcherRule{
		"project:x": {States: []string{"in_progress"}},
	}}
	beforeA := cloneRules(a.WatcherRules)
	beforeB := cloneRules(b.WatcherRules)

	_ = a.WatcherRules["project:x"].MatchesStatus("paused")
	_, _ = TerminalTransitionAt(BoardTypeManaged, a.Status, "closed", at)
	ActionableFor(BoardTypeManaged, "open")

	if !reflect.DeepEqual(a.WatcherRules, beforeA) {
		t.Fatalf("helpers mutated ticket A rules: %v != %v", a.WatcherRules, beforeA)
	}
	if !reflect.DeepEqual(b.WatcherRules, beforeB) {
		t.Fatalf("helpers mutated ticket B rules: %v != %v", b.WatcherRules, beforeB)
	}
	if b.WatcherRules["project:x"].MatchesStatus("paused") {
		t.Fatal("rule on ticket A leaked into ticket B")
	}
}

func cloneRules(in map[string]WatcherRule) map[string]WatcherRule {
	out := make(map[string]WatcherRule, len(in))
	for k, v := range in {
		v.States = slices.Clone(v.States)
		out[k] = v
	}
	return out
}

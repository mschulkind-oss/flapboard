package model

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestActionableForBuiltinStatuses(t *testing.T) {
	cases := []struct {
		boardType string
		status    string
		want      []string
	}{
		{BoardTypeManaged, "open", []string{RoleOwner}},
		{BoardTypeManaged, "triaged", []string{}},
		{BoardTypeManaged, "in_progress", []string{}},
		{BoardTypeManaged, "paused", []string{}},
		{BoardTypeManaged, "needs_info", []string{RoleFiler}},
		{BoardTypeManaged, "resolved", []string{RoleFiler}},
		{BoardTypeManaged, "wontfix", []string{RoleFiler}},
		{BoardTypeManaged, "closed", []string{RoleFiler}},
		{BoardTypeExternal, "open", []string{}},
		{BoardTypeExternal, "upstreamed", []string{RoleFiler}},
		{BoardTypeExternal, "resolved", []string{RoleFiler}},
		{BoardTypeExternal, "dismissed", []string{RoleFiler}},
	}
	for _, tc := range cases {
		got := ActionableFor(tc.boardType, tc.status)
		if got == nil {
			t.Fatalf("ActionableFor(%q, %q) = nil, want non-nil slice", tc.boardType, tc.status)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("ActionableFor(%q, %q) = %v, want %v", tc.boardType, tc.status, got, tc.want)
		}
	}
}

func TestActionableForAliasesAndEmptyBoardType(t *testing.T) {
	for _, name := range []string{"", "managed", "MANAGED", " managed "} {
		if got := ActionableFor(name, "open"); !slices.Equal(got, []string{RoleOwner}) {
			t.Fatalf("ActionableFor(%q, open) = %v, want [owner]", name, got)
		}
	}
	for _, name := range []string{"external", "siding", "sidings", "Siding"} {
		if got := ActionableFor(name, "resolved"); !slices.Equal(got, []string{RoleFiler}) {
			t.Fatalf("ActionableFor(%q, resolved) = %v, want [filer]", name, got)
		}
		if got := ActionableFor(name, "open"); len(got) != 0 {
			t.Fatalf("ActionableFor(%q, open) = %v, want no roles", name, got)
		}
	}
}

func TestActionableForUnknownInputsReturnNoRoles(t *testing.T) {
	cases := []struct{ boardType, status string }{
		{"nonexistent", "open"},
		{BoardTypeManaged, "unknown"},
		{BoardTypeManaged, ""},
		{BoardTypeExternal, "triaged"},
		{BoardTypeExternal, "in_progress"},
		{BoardTypeManaged, "upstreamed"},
		{BoardTypeManaged, "dismissed"},
	}
	for _, tc := range cases {
		got := ActionableFor(tc.boardType, tc.status)
		if len(got) != 0 {
			t.Fatalf("ActionableFor(%q, %q) = %v, want no roles", tc.boardType, tc.status, got)
		}
	}
}

func TestActionableForReturnsFreshSlice(t *testing.T) {
	first := ActionableFor(BoardTypeManaged, "open")
	first[0] = "mutated"
	first = append(first, RoleHuman)
	_ = first
	second := ActionableFor(BoardTypeManaged, "open")
	if !slices.Equal(second, []string{RoleOwner}) {
		t.Fatalf("ActionableFor after mutation = %v, want [owner]", second)
	}
}

func TestLifecycleActionableRoleMetadataPreservesStatusArrays(t *testing.T) {
	bt, ok := LookupBoardType(BoardTypeManaged)
	if !ok {
		t.Fatal("LookupBoardType(managed) failed")
	}
	wantStatuses := []string{"open", "triaged", "in_progress", "needs_info", "paused", "resolved", "closed", "wontfix"}
	if !slices.Equal(bt.Statuses, wantStatuses) {
		t.Fatalf("managed Statuses = %v, want %v", bt.Statuses, wantStatuses)
	}
	for _, s := range bt.Statuses {
		if _, ok := bt.ActionableFor[s]; !ok {
			t.Fatalf("managed stage %q has no actionable_for entry", s)
		}
	}
	ext, _ := LookupBoardType(BoardTypeExternal)
	for _, s := range ext.Statuses {
		if _, ok := ext.ActionableFor[s]; !ok {
			t.Fatalf("external stage %q has no actionable_for entry", s)
		}
	}
}

func TestNormalizeWatcherRuleStatesDedupeLowercaseAndOrder(t *testing.T) {
	in := WatcherRule{States: []string{" In_Progress ", "paused", "IN_PROGRESS", "paused"}}
	got, err := NormalizeWatcherRule(BoardTypeManaged, in)
	if err != nil {
		t.Fatalf("NormalizeWatcherRule: %v", err)
	}
	if want := []string{"in_progress", "paused"}; !slices.Equal(got.States, want) {
		t.Fatalf("States = %v, want %v", got.States, want)
	}
	if !slices.Equal(in.States, []string{" In_Progress ", "paused", "IN_PROGRESS", "paused"}) {
		t.Fatalf("NormalizeWatcherRule mutated input states: %v", in.States)
	}
}

func TestNormalizeWatcherRuleRejectsBlankAndUnknownStates(t *testing.T) {
	for _, bad := range [][]string{{""}, {"   "}, {"nope"}, {"open", "upstreamed"}} {
		if _, err := NormalizeWatcherRule(BoardTypeManaged, WatcherRule{States: bad}); err == nil {
			t.Fatalf("NormalizeWatcherRule(managed, %v) error = nil, want rejection", bad)
		}
	}
	if _, err := NormalizeWatcherRule(BoardTypeExternal, WatcherRule{States: []string{"in_progress"}}); err == nil {
		t.Fatal("expected external board to reject managed-only state in_progress")
	}
}

func TestNormalizeWatcherRuleZeroRemainsZero(t *testing.T) {
	got, err := NormalizeWatcherRule(BoardTypeManaged, WatcherRule{})
	if err != nil {
		t.Fatalf("NormalizeWatcherRule(zero): %v", err)
	}
	if !got.IsZero() || got.States != nil {
		t.Fatalf("zero rule normalized to %+v, want zero with nil states", got)
	}
}

func TestNormalizeWatcherRulesMapDropsZeroEntriesAndOmitsEmpty(t *testing.T) {
	got, err := NormalizeWatcherRules(BoardTypeManaged, map[string]WatcherRule{
		"project:a": {},
	})
	if err != nil {
		t.Fatalf("NormalizeWatcherRules: %v", err)
	}
	if got != nil {
		t.Fatalf("zero-only map normalized to %v, want nil", got)
	}
	got, err = NormalizeWatcherRules(BoardTypeManaged, map[string]WatcherRule{
		"project:b": {Metadata: true},
		"project:a": {States: []string{"paused"}},
		"project:c": {},
	})
	if err != nil {
		t.Fatalf("NormalizeWatcherRules: %v", err)
	}
	if len(got) != 2 || !got["project:a"].MatchesStatus("paused") || !got["project:b"].Metadata {
		t.Fatalf("normalized map = %v", got)
	}
	if _, ok := got["project:c"]; ok {
		t.Fatal("zero rule entry should be dropped")
	}
}

func TestWatcherRuleMatchesStatusAndMetadata(t *testing.T) {
	rule := WatcherRule{States: []string{"in_progress", "paused"}, Metadata: true}
	if !rule.MatchesStatus("in_progress") || !rule.MatchesStatus("paused") {
		t.Fatal("rule should match subscribed states")
	}
	if rule.MatchesStatus("triaged") || rule.MatchesStatus("") {
		t.Fatal("rule should not match unsubscribed or blank states")
	}
	if !rule.MatchesMetadata() {
		t.Fatal("rule with metadata=true should match metadata updates")
	}
	if (WatcherRule{States: []string{"paused"}}).MatchesMetadata() {
		t.Fatal("rule with metadata unset should not match metadata updates")
	}
}

func TestTerminalTransitionDetection(t *testing.T) {
	at := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	got, ok := TerminalTransitionAt(BoardTypeManaged, "in_progress", "closed", at)
	if !ok || !got.Equal(at) {
		t.Fatalf("in_progress->closed = (%v,%v), want (%v,true)", got, ok, at)
	}
	if _, ok := TerminalTransitionAt(BoardTypeManaged, "closed", "closed", at); ok {
		t.Fatal("unchanged terminal status must not stamp a transition")
	}
	if _, ok := TerminalTransitionAt(BoardTypeManaged, "open", "triaged", at); ok {
		t.Fatal("non-terminal destination must not stamp a transition")
	}
	if _, ok := TerminalTransitionAt(BoardTypeExternal, "open", "upstreamed", at); !ok {
		t.Fatal("external upstreamed should be terminal")
	}
	if _, ok := TerminalTransitionAt("bogus", "open", "closed", at); ok {
		t.Fatal("unknown board type must not stamp a transition")
	}
}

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

func TestNormalizeWatcherRulesRejectsSubscriberCollisionAfterTrim(t *testing.T) {
	_, err := NormalizeWatcherRules(BoardTypeManaged, map[string]WatcherRule{
		"project:a":  {States: []string{"paused"}},
		" project:a": {Metadata: true},
	})
	if err == nil {
		t.Fatalf("NormalizeWatcherRules collision error = nil, want rejection (no silent overwrite)")
	}
	_, err = NormalizeWatcherRules(BoardTypeManaged, map[string]WatcherRule{
		"project:a":  {},
		" project:a": {},
	})
	if err == nil {
		t.Fatalf("NormalizeWatcherRules zero-rule collision error = nil, want rejection")
	}
}

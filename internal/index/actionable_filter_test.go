package index

import (
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func duty(p ...string) EventFilter { return EventFilter{ForProjects: p} }

func TestActionableStatusTransitionsDefaultDuty(t *testing.T) {
	owner, filer := "alpha", "beta"
	cases := []struct {
		name    string
		status  string
		payload map[string]any
		want    map[string]bool // project -> wake
	}{
		{"open->triaged informational", "triaged", map[string]any{DutyProjectsKey: []string{}}, map[string]bool{owner: false, filer: false}},
		{"triaged->in_progress", "in_progress", map[string]any{DutyProjectsKey: []string{}}, map[string]bool{owner: false, filer: false}},
		{"in_progress->paused", "paused", map[string]any{DutyProjectsKey: []string{}}, map[string]bool{owner: false, filer: false}},
		{"needs_info wakes filer", "needs_info", map[string]any{DutyProjectsKey: []string{filer}}, map[string]bool{owner: false, filer: true}},
		{"resolved wakes filer", "resolved", map[string]any{DutyProjectsKey: []string{filer}}, map[string]bool{owner: false, filer: true}},
		{"closed wakes terminal watcher", "closed", map[string]any{DutyProjectsKey: []string{filer, "gamma"}}, map[string]bool{owner: false, filer: true, "gamma": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ev := model.Event{Type: "ticket.status_changed", Project: owner, Status: tc.status, Payload: tc.payload}
			for p, want := range tc.want {
				if got := duty(p).Matches(ev); got != want {
					t.Fatalf("project %s: Matches = %v, want %v", p, got, want)
				}
			}
		})
	}
}

func TestActionableStatusOwnerWakesOnOpen(t *testing.T) {
	ev := model.Event{Type: "ticket.status_changed", Project: "alpha", Status: "open",
		Payload: map[string]any{DutyProjectsKey: []string{"alpha"}}}
	if !duty("alpha").Matches(ev) {
		t.Fatal("owner should wake on open")
	}
	if duty("beta").Matches(ev) {
		t.Fatal("non-owner should not wake on open")
	}
}

func TestActionableWatcherRuleAllowsInformationalStage(t *testing.T) {
	ev := model.Event{Type: "ticket.status_changed", Project: "alpha", Status: "in_progress",
		Payload: map[string]any{DutyProjectsKey: []string{"gamma"}}}
	if !duty("gamma").Matches(ev) {
		t.Fatal("concrete-state rule match should wake gamma on informational stage")
	}
	if duty("delta").Matches(ev) {
		t.Fatal("unmatched watcher must stay quiet")
	}
}

func TestActionableMetadataUpdateOnlyForMetadataRule(t *testing.T) {
	quiet := model.Event{Type: "ticket.updated", Project: "alpha",
		Payload: map[string]any{DutyProjectsKey: []string{}}}
	if duty("alpha").Matches(quiet) {
		t.Fatal("metadata edit should not wake owner by default")
	}
	ruled := model.Event{Type: "ticket.updated", Project: "alpha",
		Payload: map[string]any{DutyProjectsKey: []string{"gamma"}}}
	if !duty("gamma").Matches(ruled) {
		t.Fatal("metadata rule match should wake gamma")
	}
	if !(EventFilter{ForProjects: []string{"alpha"}, AllEvents: true}).Matches(quiet) {
		t.Fatal("all-events should restore metadata edit")
	}
}

func TestActionableCommentsKeepOtherActorDelivery(t *testing.T) {
	ev := model.Event{Type: "comment.created", Project: "alpha", Actor: "project:beta/agent",
		Watchers: []string{"project:gamma"}}
	if !duty("gamma").Matches(ev) {
		t.Fatal("watcher should receive other actor's comment")
	}
	if !duty("alpha").Matches(ev) {
		t.Fatal("owner should receive other actor's comment")
	}
	self := ev
	self.Actor = "project:alpha/agent"
	if duty("alpha").Matches(self) {
		t.Fatal("self-authored comment must be suppressed")
	}
	if !(EventFilter{ForProjects: []string{"alpha"}, IncludeSelf: true}).Matches(self) {
		t.Fatal("include_self should admit own comment")
	}
}

func TestActionableTicketCreatedWakesOwnerOrTargetOnly(t *testing.T) {
	ev := model.Event{Type: "ticket.created", Project: "alpha", Targets: []string{"beta"},
		Watchers: []string{"project:gamma"}}
	if !duty("beta").Matches(ev) {
		t.Fatal("explicit target should wake on create")
	}
	if duty("gamma").Matches(ev) {
		t.Fatal("pure watcher should not wake on create")
	}
}

func TestAllEventsDoesNotBypassHardFilters(t *testing.T) {
	quarantined := model.Event{Type: "ticket.status_changed", Project: "alpha", Status: "in_progress",
		LifecycleState: model.LifecycleQuarantined, Payload: map[string]any{DutyProjectsKey: []string{"alpha"}}}
	if (EventFilter{ForProjects: []string{"alpha"}, AllEvents: true}).Matches(quarantined) {
		t.Fatal("all-events must not bypass quarantine")
	}
	self := model.Event{Type: "ticket.updated", Project: "beta", Actor: "project:alpha/agent"}
	if (EventFilter{ForProjects: []string{"alpha"}, AllEvents: true}).Matches(self) {
		t.Fatal("all-events must not bypass self-actor suppression")
	}
	if (EventFilter{ForProjects: []string{"alpha"}, AllEvents: true, Statuses: []string{"closed"}}).Matches(model.Event{Type: "ticket.status_changed", Project: "alpha", Status: "in_progress"}) {
		t.Fatal("all-events must not bypass explicit status filter")
	}
}

func TestExplicitTypeCombinesWithDuty(t *testing.T) {
	ack := model.Event{Type: "ticket.acked", Project: "alpha"}
	if !(EventFilter{ForProjects: []string{"alpha"}, Types: []string{"ticket.acked"}}).Matches(ack) {
		t.Fatal("explicit type should admit acked for owner")
	}
	if (EventFilter{ForProjects: []string{"alpha"}, Types: []string{"ticket.updated"}}).Matches(ack) {
		t.Fatal("explicit type must still filter other types")
	}
}

// A metadata-only edit that removes an excluded target must not wake that target without a metadata rule.
func TestActionableExcludedTargetRemovalWithoutStatusChangeStaysQuiet(t *testing.T) {
	ev := model.Event{Type: "ticket.updated", Project: "alpha", Targets: []string{"gamma"},
		Payload: map[string]any{DutyProjectsKey: []string{}}}
	if duty("gamma").Matches(ev) {
		t.Fatal("excluded target removal without status change must not wake without metadata rule")
	}
}

// An informational status hop must not wake a plain active target.
func TestActionableInformationalStatusDoesNotWakeTargets(t *testing.T) {
	ev := model.Event{Type: "ticket.status_changed", Project: "alpha", Status: "triaged", Targets: []string{"gamma"},
		Payload: map[string]any{DutyProjectsKey: []string{}}}
	if duty("gamma").Matches(ev) {
		t.Fatal("plain target must not widen informational stage")
	}
}

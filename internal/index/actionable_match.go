package index

import (
	"slices"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// DutyProjectsKey is the additive event payload key that snapshots the project-duty recipients of a
// ticket.status_changed or metadata-only ticket.updated event at event time (D-AL3, D-AL4). Its presence
// selects the actionable decision for ForProjects; events without it keep the legacy predicate.
const DutyProjectsKey = "duty_projects"

// actionableProjectMatch applies the project-duty defaults to ev for f.ForProjects. decided is false when
// the default does not govern ev: AllEvents, comments, other types, and legacy events without a snapshot.
// The caller keeps the legacy predicate for undecided events.
//
// Decisions:
//   - ticket.created wakes the owner or an explicitly targeted/topic-subscribed project only (D-AL3 rule 1).
//   - ticket.status_changed wakes only the snapshotted actionable/rule recipients and explicit lifecycle
//     subscribers (D-AL3 rule 3, D-AL4). Targets and topics do not widen an informational stage.
//   - ticket.updated (metadata-only) wakes only the snapshotted metadata: true rule recipients (D-AL3).
func actionableProjectMatch(f EventFilter, ev model.Event) (matched, decided bool) {
	if f.AllEvents {
		return false, false
	}
	switch ev.Type {
	case "ticket.created":
		return slices.Contains(f.ForProjects, ev.Project) || slicesIntersects(f.ForProjects, ev.Targets) ||
			(len(f.ForTopics) > 0 && slicesIntersects(f.ForTopics, ev.Topics)), true
	case "ticket.status_changed":
		if _, ok := ev.Payload[DutyProjectsKey]; !ok {
			return false, false
		}
		return slicesIntersects(f.ForProjects, payloadStringSlice(ev.Payload, DutyProjectsKey)) ||
			slicesIntersects(f.ForProjects, payloadStringSlice(ev.Payload, "lifecycle_subscribers")), true
	case "ticket.updated":
		if _, ok := ev.Payload[DutyProjectsKey]; !ok {
			return false, false
		}
		return slicesIntersects(f.ForProjects, payloadStringSlice(ev.Payload, DutyProjectsKey)), true
	}
	return false, false
}

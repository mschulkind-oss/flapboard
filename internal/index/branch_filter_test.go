package index

import (
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestEventFilterDropsBranchUpdatedUnlessNamed proves branch.updated reaches only filters that name its
// type, so default watch and subscriptions without the type never see it.
func TestEventFilterDropsBranchUpdatedUnlessNamed(t *testing.T) {
	ev := model.Event{Type: BranchUpdatedEventType, Project: "alpha", Actor: "project:alpha"}
	if (EventFilter{}).Matches(ev) {
		t.Fatalf("unfiltered stream must not carry branch.updated")
	}
	if (EventFilter{ForProjects: []string{"alpha"}}).Matches(ev) {
		t.Fatalf("project-scoped default watch must not carry branch.updated")
	}
	if !(EventFilter{Types: []string{BranchUpdatedEventType}}).Matches(ev) {
		t.Fatalf("filter naming branch.updated must receive it")
	}
	if (EventFilter{Types: []string{"ticket.created"}}).Matches(ev) {
		t.Fatalf("filter naming other types must not receive branch.updated")
	}
}

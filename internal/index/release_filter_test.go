package index

import (
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestEventFilterDropsReleaseAndTagUnlessNamed proves tag.created and release.published reach only
// subscriptions that name their exact type, and that naming one opt-in type never admits another.
func TestEventFilterDropsReleaseAndTagUnlessNamed(t *testing.T) {
	for _, typ := range []string{TagCreatedEventType, ReleasePublishedEventType} {
		ev := model.Event{Type: typ, Project: "alpha", Actor: "project:alpha"}
		if (EventFilter{}).Matches(ev) {
			t.Fatalf("%s: unfiltered stream must not carry it", typ)
		}
		if (EventFilter{Projects: []string{"alpha"}}).Matches(ev) {
			t.Fatalf("%s: project-filtered stream without Types must not carry it", typ)
		}
		if (EventFilter{ForProjects: []string{"alpha"}}).Matches(ev) {
			t.Fatalf("%s: project-scoped duty watch must not carry it", typ)
		}
		if !(EventFilter{Types: []string{typ}}).Matches(ev) {
			t.Fatalf("%s: filter naming the type must receive it", typ)
		}
		if !(EventFilter{ScopeProject: "alpha", Types: []string{typ}}).Matches(ev) {
			t.Fatalf("%s: matching ScopeProject with Types must receive it", typ)
		}
		if (EventFilter{ScopeProject: "beta", Types: []string{typ}}).Matches(ev) {
			t.Fatalf("%s: mismatched ScopeProject must not receive it", typ)
		}
		for _, other := range []string{BranchUpdatedEventType, TagCreatedEventType, ReleasePublishedEventType} {
			if other == typ {
				continue
			}
			if (EventFilter{Types: []string{other}}).Matches(ev) {
				t.Fatalf("%s: filter naming only %s must not receive it", typ, other)
			}
		}
	}
}

// TestEventFilterVersionTypesNeedTypesAcrossSelectors proves Watchers and Topics selectors, like the
// other selectors, never admit tag.created or release.published unless Types names the exact type.
func TestEventFilterVersionTypesNeedTypesAcrossSelectors(t *testing.T) {
	for _, typ := range []string{TagCreatedEventType, ReleasePublishedEventType} {
		ev := model.Event{Type: typ, Project: "alpha", Actor: "project:alpha", Watchers: []string{"w"}, Topics: []string{"tool:x"}}
		for name, f := range map[string]EventFilter{
			"watchers": {Watchers: []string{"w"}},
			"topics":   {Topics: []string{"tool:x"}},
		} {
			if f.Matches(ev) {
				t.Fatalf("%s: %s filter without Types must not receive it", typ, name)
			}
		}
		if !(EventFilter{Types: []string{typ}, ScopeProject: "alpha"}).Matches(ev) {
			t.Fatalf("%s: Types-only filter must receive it", typ)
		}
	}
}

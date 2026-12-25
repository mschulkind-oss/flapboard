package model

import "testing"

// TestAllDependenciesFulfilledClassifiesEveryPrerequisite checks the aggregate over the complete set:
// empty is true; any dangling, declined, or outstanding prerequisite forces false.
func TestAllDependenciesFulfilledClassifiesEveryPrerequisite(t *testing.T) {
	resolved := Ticket{ID: "A-1", Status: "resolved"}
	wontfix := Ticket{ID: "A-2", Status: "wontfix"}
	open := Ticket{ID: "A-3", Status: "open"}
	loaded := map[string]Ticket{"A-1": resolved, "A-2": wontfix, "A-3": open}

	cases := []struct {
		name string
		ids  []string
		want bool
	}{
		{"empty", nil, true},
		{"fulfilled", []string{"A-1"}, true},
		{"declined", []string{"A-1", "A-2"}, false},
		{"outstanding", []string{"A-1", "A-3"}, false},
		{"dangling", []string{"A-1", "A-9"}, false},
	}
	for _, c := range cases {
		if got := PrerequisitesFulfilled(c.ids, loaded); got != c.want {
			t.Errorf("%s: PrerequisitesFulfilled = %v, want %v", c.name, got, c.want)
		}
	}
}

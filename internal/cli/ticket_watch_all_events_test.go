//go:build !bridge_only

package cli

import "testing"

// TestSecondaryWatchAllEventsFlagSetsQuery proves --all-events is opt-in: it sets all_events=1 on a
// broad --for stream.
func TestSecondaryWatchAllEventsFlagSetsQuery(t *testing.T) {
	q, err := runWatch(t, map[string]string{"FLAPBOARD_FOR": "alpha"}, "--for", "alpha", "--all-events")
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("all_events") != "1" {
		t.Fatalf("all_events = %q, want 1 on a broad --for stream", q.Get("all_events"))
	}
}

// TestAllEventsScopeHandling proves --all-events sends all_events=1 only on a broad --for stream:
// on a ticket-only secondary and on a --project stream it is a documented no-op and sends no query.
func TestAllEventsScopeHandling(t *testing.T) {
	q, err := runWatch(t, map[string]string{"FLAPBOARD_FOR": "alpha"}, "--for", "alpha", "--all-events")
	if err != nil {
		t.Fatal(err)
	}
	if got := q["all_events"]; len(got) != 1 || got[0] != "1" {
		t.Fatalf("broad --for all_events = %v, want [1]", got)
	}
	for _, args := range [][]string{{"--ticket", "BETA-1", "--all-events"}, {"--project", "alpha", "--all-events"}} {
		q, err := runWatch(t, nil, args...)
		if err != nil {
			t.Fatalf("watch %v: %v", args, err)
		}
		if _, ok := q["all_events"]; ok {
			t.Fatalf("watch %v sent all_events=%v; want a no-op", args, q["all_events"])
		}
	}
}

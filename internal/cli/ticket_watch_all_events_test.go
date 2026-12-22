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
	if q.Get("all_events") != "true" {
		t.Fatalf("all_events = %q, want true on a broad --for stream", q.Get("all_events"))
	}
}

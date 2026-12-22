//go:build !bridge_only

package cli

import (
	"flag"
	"net/url"
)

// registerWatchAllEvents registers the watch --all-events flag on fs and returns a function that
// adds all_events=1 to a watch query when the flag was given.
func registerWatchAllEvents(fs *flag.FlagSet) func(q url.Values) {
	allEvents := fs.Bool("all-events", false, "with --for, deliver every ticket event: lifts the default actionable filter (passive acks, informational status changes such as open -> triaged and in_progress -> paused, and metadata edits) and also delivers live events a connected secondary --ticket watcher already covers (duplicate delivery). Without --for (for example --ticket alone) it is a documented no-op and sends no query. A hub that predates actionable filtering ignores this flag and keeps its existing delivery; the CLI never switches endpoints to recreate filtering")
	return func(q url.Values) {
		if *allEvents {
			q.Set("all_events", "1")
		}
	}
}

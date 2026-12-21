//go:build !bridge_only

package cli

import (
	"flag"
	"net/url"
)

// registerWatchAllEvents registers the watch --all-events flag on fs and returns a function that
// adds all_events=1 to a watch query when the flag was given.
func registerWatchAllEvents(fs *flag.FlagSet) func(q url.Values) {
	allEvents := fs.Bool("all-events", false, "with --for, also deliver live events that a connected secondary --ticket watcher already covers (duplicate delivery)")
	return func(q url.Values) {
		if *allEvents {
			q.Set("all_events", "1")
		}
	}
}

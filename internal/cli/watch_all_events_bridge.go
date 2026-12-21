//go:build bridge_only

package cli

import (
	"flag"
	"net/url"
)

// registerWatchAllEvents is the bridge build's no-op: the bridge exposes no live-duplicate flag and never
// adds the opt-in query parameter.
func registerWatchAllEvents(*flag.FlagSet) func(q url.Values) {
	return func(url.Values) {}
}

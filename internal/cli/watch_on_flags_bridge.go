//go:build bridge_only

package cli

import "flag"

// watchUsageLine is the bridge build's watch usage line: the bridge exposes no --all-events flag.
const watchUsageLine = "usage: flapboard watch [--for <project>] [--project <slug>] [--once] [--since <cursor>] [--json] [--actionable] [--compact] [flags]"

// watchActionableUsage is the bridge build's --actionable help: the bridge keeps the client filter and
// exposes no subscription or duty-default surface.
const watchActionableUsage = "skip passive bookkeeping events (ticket.acked and open -> in_progress status changes); explicit reping wakes, tickets, comments, mentions, attention items, and terminal/needs_info transitions still arrive"

// effectiveWatchActionable is the bridge's unchanged client predicate.
func effectiveWatchActionable(actionable, _ bool) bool {
	return actionable
}

// registerFileWatchOn is the bridge build's no-op: it registers no subscription flag and sends no key.
func registerFileWatchOn(*flag.FlagSet) func(map[string]any, bool) error {
	return func(map[string]any, bool) error { return nil }
}

// registerUpdateWatchOn is the bridge build's no-op: it registers no subscription flags and sends no keys.
func registerUpdateWatchOn(*flag.FlagSet) func(map[string]any) error {
	return func(map[string]any) error { return nil }
}

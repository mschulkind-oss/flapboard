//go:build !bridge_only

package cli

import (
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// watchUsageLine is the watch usage line for feature builds, which expose --all-events.
const watchUsageLine = "usage: flapboard watch [--for <project>] [--project <slug>] [--once] [--since <cursor>] [--json] [--actionable] [--all-events] [--compact] [--grace <duration>] [flags]"

// watchActionableUsage documents --actionable for both scopes: in project-duty mode the hub's actionable
// default already applies and the flag adds no client filter; elsewhere it keeps its client filter.
const watchActionableUsage = "in --for project-duty mode the hub's actionable default applies and this flag adds no client filter (--all-events delivers everything); outside duty mode it skips passive ticket.acked and open -> in_progress status changes, while explicit reping wakes, tickets, comments, mentions, attention items, and terminal/needs_info transitions still arrive"

// effectiveWatchActionable reports whether the client-side actionable predicate applies. In project-duty
// mode the hub owns the actionable default, so the flag adds no second client filter.
func effectiveWatchActionable(actionable, dutyMode bool) bool {
	return actionable && !dutyMode
}

// normalizeWatchOnStates trims, lowercases, and dedupes comma-separated or repeated state values, in
// first-seen order. Blank values and states unknown to every named board type are rejected before any
// request; the hub stays the authority for per-board validation.
func normalizeWatchOnStates(flagName string, raw []string, boardTypes ...string) ([]string, error) {
	var out []string
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			s := strings.ToLower(strings.TrimSpace(part))
			if s == "" {
				return nil, fmt.Errorf("--%s state must not be blank", flagName)
			}
			if !watchStateKnown(s, boardTypes) {
				return nil, fmt.Errorf("unknown --%s state %q", flagName, strings.TrimSpace(part))
			}
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out, nil
}

func watchStateKnown(s string, boardTypes []string) bool {
	for _, name := range boardTypes {
		if bt, ok := model.LookupBoardType(name); ok && slices.Contains(bt.Statuses, s) {
			return true
		}
	}
	return false
}

// registerFileWatchOn registers file --watch-on and returns a function that adds the watch_on key to a
// create body. It sends the key only when a state was given, so old-shape bodies are unchanged.
func registerFileWatchOn(fs *flag.FlagSet) func(payload map[string]any, external bool) error {
	var on stringSlice
	fs.Var(&on, "watch-on", "status to subscribe to for this ticket, repeatable or comma-separated (e.g. resolved,closed); applies to the filing actor")
	return func(payload map[string]any, external bool) error {
		bt := model.BoardTypeManaged
		if external {
			bt = model.BoardTypeExternal
		}
		states, err := normalizeWatchOnStates("watch-on", on, bt)
		if err != nil {
			return err
		}
		if len(states) > 0 {
			payload["watch_on"] = states
		}
		return nil
	}
}

// registerUpdateWatchOn registers update --watch-on and --unwatch-on and returns a function that adds
// the watch_on/unwatch_on keys to a PATCH or composite body only when given.
func registerUpdateWatchOn(fs *flag.FlagSet) func(payload map[string]any) error {
	var on, off stringSlice
	fs.Var(&on, "watch-on", "status to subscribe the calling actor to on this ticket (repeatable or comma-separated)")
	fs.Var(&off, "unwatch-on", "status to remove from the calling actor's subscription on this ticket (repeatable or comma-separated)")
	return func(payload map[string]any) error {
		names := []string{model.BoardTypeManaged, model.BoardTypeExternal}
		watch, err := normalizeWatchOnStates("watch-on", on, names...)
		if err != nil {
			return err
		}
		unwatch, err := normalizeWatchOnStates("unwatch-on", off, names...)
		if err != nil {
			return err
		}
		for _, s := range watch {
			if slices.Contains(unwatch, s) {
				return fmt.Errorf("state %q cannot be both --watch-on and --unwatch-on", s)
			}
		}
		if len(watch) > 0 {
			payload["watch_on"] = watch
		}
		if len(unwatch) > 0 {
			payload["unwatch_on"] = unwatch
		}
		return nil
	}
}

// Discovery text for the subscription and duty-mode flags. docs.go is compiled into the bridge build,
// so these feature spellings live here and are applied only in feature builds.
func init() {
	for i := range commandRegistry {
		switch commandRegistry[i].Name {
		case "file":
			commandRegistry[i].Summary = "Create a new ticket (--watch-on subscribes the filer to states on this ticket)"
			commandRegistry[i].Examples = append(commandRegistry[i].Examples, "flapboard file --project <slug> --title <t> --watch-on resolved,closed")
		case "update":
			commandRegistry[i].Summary = "Update ticket status, priority, severity, labels, title, or per-ticket watch states (--watch-on, --unwatch-on)"
			commandRegistry[i].Examples = append(commandRegistry[i].Examples, "flapboard update <ID> --watch-on resolved --unwatch-on closed")
		case "watch":
			commandRegistry[i].Summary = "Catch up on pending attention (--for) and stream live SSE events; --for is actionable by default (quiet for passive acks, informational transitions, and metadata; --all-events sends all_events=1 to deliver everything (a no-op without --for); a hub that predates actionable filtering keeps its existing delivery and the CLI never switches endpoints); --actionable is a no-op under --for and otherwise drops passive acks/in_progress bounces; --compact prints one line per event; --grace <duration> sets the re-arm window of a secondary --ticket watch without --for (default 15s, 0s disables); --ticket <ID> without --for infers its owner from FLAPBOARD_FOR or FLAPBOARD_ACTOR"
			commandRegistry[i].Examples = append(commandRegistry[i].Examples, "flapboard watch --for <project> --all-events")
		}
	}
}

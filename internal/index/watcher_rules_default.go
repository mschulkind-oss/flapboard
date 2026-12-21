//go:build !bridge_only

package index

import (
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// ticketWatcherRuleColumns returns the watcher_rules_json and terminal_changed_at column values for t.
// Absent rules and an unset terminal timestamp are stored as empty strings.
func ticketWatcherRuleColumns(t model.Ticket) (string, string) {
	terminal := ""
	if t.TerminalChangedAt != nil && !t.TerminalChangedAt.IsZero() {
		terminal = t.TerminalChangedAt.UTC().Format(time.RFC3339Nano)
	}
	return encodeWatcherRulesProjection(t.WatcherRules), terminal
}

// hydrateWatcherRuleColumns restores the rule map and canonical terminal timestamp onto t.
func hydrateWatcherRuleColumns(t *model.Ticket, rulesJSON, terminal string) {
	t.WatcherRules = decodeWatcherRulesProjection(rulesJSON)
	if terminal != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, terminal); err == nil {
			t.TerminalChangedAt = &parsed
		}
	}
}

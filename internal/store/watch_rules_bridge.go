//go:build bridge_only

package store

import (
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// The bridge build does not model watcher rules or terminal timestamps; both survive through
// UnknownFrontmatter, so these hooks are no-ops.
func normalizeTicketWatchRules(string, *model.Ticket) error { return nil }

func snapshotWatchRules(*model.Ticket) map[string]model.WatcherRule { return nil }

func normalizeChangedWatchRules(string, map[string]model.WatcherRule, *model.Ticket) error {
	return nil
}

func stampTerminalTransition(string, string, *model.Ticket, time.Time) {}

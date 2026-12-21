//go:build !bridge_only

package hub

import "github.com/mschulkind-oss/flapboard/internal/model"

// ticketWatcherRules returns the per-ticket watcher rules that feed duty snapshots.
func ticketWatcherRules(t model.Ticket) map[string]model.WatcherRule { return t.WatcherRules }

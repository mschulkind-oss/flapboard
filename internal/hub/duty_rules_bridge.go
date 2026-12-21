//go:build bridge_only

package hub

import "github.com/mschulkind-oss/flapboard/internal/model"

// The bridge build never emits watcher rules, so duty snapshots carry no rule matches.
func ticketWatcherRules(model.Ticket) map[string]model.WatcherRule { return nil }

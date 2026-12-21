//go:build bridge_only

package server

import "github.com/mschulkind-oss/flapboard/internal/model"

// addWatcherRulesResponse is a no-op in the bridge build, which has no subscriber rules to expose.
func addWatcherRulesResponse(map[string]any, model.Ticket) {}

// sanitizeWatcherRules is a no-op in the bridge build, which has no subscriber rules to filter.
func (g *readGate) sanitizeWatcherRules(*model.Ticket, model.Ticket) {}

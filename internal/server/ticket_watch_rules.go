//go:build !bridge_only

package server

import "github.com/mschulkind-oss/flapboard/internal/model"

// addWatcherRulesResponse adds the additive watcher_rules key to a ticket response when the ticket
// has subscriber rules.
func addWatcherRulesResponse(resp map[string]any, t model.Ticket) {
	if len(t.WatcherRules) > 0 {
		resp["watcher_rules"] = t.WatcherRules
	}
}

// sanitizeWatcherRules copies the rules of t onto out, keeping only subscribers the gate's principal
// can discover. The input is never mutated.
func (g *readGate) sanitizeWatcherRules(out *model.Ticket, t model.Ticket) {
	if len(t.WatcherRules) == 0 {
		return
	}
	rules := make(map[string]model.WatcherRule, len(t.WatcherRules))
	for k, v := range t.WatcherRules {
		if g.refReadable(refActor, k) {
			rules[k] = v
		}
	}
	out.WatcherRules = nil
	if len(rules) > 0 {
		out.WatcherRules = rules
	}
}

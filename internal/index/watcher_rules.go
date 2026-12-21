package index

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// encodeWatcherRulesProjection serializes a ticket's rule map for the tickets row. An absent or empty
// map is stored as the empty string so ordinary tickets index exactly as before.
func encodeWatcherRulesProjection(rules map[string]model.WatcherRule) string {
	if len(rules) == 0 {
		return ""
	}
	b, err := json.Marshal(rules)
	if err != nil {
		return ""
	}
	return string(b)
}

// decodeWatcherRulesProjection hydrates a stored rule map. It fails closed: absent, empty, legacy
// "null", and malformed JSON all yield no rules, and never affect the rest of the ticket's visibility.
func decodeWatcherRulesProjection(raw string) map[string]model.WatcherRule {
	if raw == "" || raw == "null" || raw == "{}" {
		return nil
	}
	var rules map[string]model.WatcherRule
	if err := json.Unmarshal([]byte(raw), &rules); err != nil || len(rules) == 0 {
		return nil
	}
	return rules
}

// WatcherRuleProjects is the pure projection behind watcher-rule matching. It returns the sorted,
// deduplicated project slugs whose subscriber rules match a destination status (status != "") or a
// metadata-only update (metadata). Subscribers that are not project-scoped are ignored, and malformed
// or absent JSON fails closed to nil.
func WatcherRuleProjects(rulesJSON, status string, metadata bool) []string {
	rules := decodeWatcherRulesProjection(rulesJSON)
	if len(rules) == 0 {
		return nil
	}
	var out []string
	for subscriber, rule := range rules {
		project := model.CanonicalProject(subscriber)
		if project == "" {
			continue
		}
		if !(rule.MatchesStatus(status) || (metadata && rule.MatchesMetadata())) {
			continue
		}
		if !slices.Contains(out, project) {
			out = append(out, project)
		}
	}
	slices.Sort(out)
	return out
}

// WatcherRuleSubscriberProjects resolves ticketID (canonical or moved-from alias) and returns the
// projects subscribed to the destination status or metadata-only update. It reads only the ticket's
// own projection row, so one ticket's malformed rules never change another ticket's answer.
func (idx *Index) WatcherRuleSubscriberProjects(ticketID, status string, metadata bool) ([]string, error) {
	canonical, _, _, err := model.ParseTicketID(ticketID)
	if err != nil {
		return nil, store.ErrNotFound
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var rulesJSON string
	err = idx.db.QueryRow(`SELECT watcher_rules_json FROM tickets WHERE id = ?`, canonical).Scan(&rulesJSON)
	if errors.Is(err, sql.ErrNoRows) {
		var resolved string
		if aerr := idx.db.QueryRow(`SELECT ticket_id FROM ticket_aliases WHERE alias = ?`, canonical).Scan(&resolved); aerr != nil {
			return nil, store.ErrNotFound
		}
		if err = idx.db.QueryRow(`SELECT watcher_rules_json FROM tickets WHERE id = ?`, resolved).Scan(&rulesJSON); err != nil {
			return nil, store.ErrNotFound
		}
	} else if err != nil {
		return nil, err
	}
	return WatcherRuleProjects(rulesJSON, status, metadata), nil
}

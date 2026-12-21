//go:build !bridge_only

package store

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// normalizeTicketWatchRules validates and canonicalizes t.WatcherRules for boardType before any
// write. A malformed or unknown state refuses the whole mutation.
func normalizeTicketWatchRules(boardType string, t *model.Ticket) error {
	rules, err := model.NormalizeWatcherRules(boardType, t.WatcherRules)
	if err != nil {
		return err
	}
	t.WatcherRules = rules
	return nil
}

// snapshotWatchRules copies t.WatcherRules so a later mutation can be diffed against it.
func snapshotWatchRules(t *model.Ticket) map[string]model.WatcherRule {
	if t.WatcherRules == nil {
		return nil
	}
	out := make(map[string]model.WatcherRule, len(t.WatcherRules))
	for k, v := range t.WatcherRules {
		v.States = slices.Clone(v.States)
		out[k] = v
	}
	return out
}

// normalizeChangedWatchRules validates and canonicalizes only the subscriber entries a mutation
// added or changed relative to before. Within a changed entry, only the states newly requested
// relative to that subscriber's prior rule are validated against boardType; states already carried
// over (for example a source-board state left behind by a cross-board move) are kept verbatim, so
// they never block a valid edit by the same subscriber or unrelated writes.
func normalizeChangedWatchRules(boardType string, before map[string]model.WatcherRule, t *model.Ticket) error {
	type change struct {
		key  string
		rule model.WatcherRule
	}
	var changes []change
	for k, r := range t.WatcherRules {
		old, existed := before[k]
		if existed && slices.Equal(old.States, r.States) && old.Metadata == r.Metadata {
			continue
		}
		if strings.TrimSpace(k) == "" {
			return fmt.Errorf("watcher rule subscriber must not be blank")
		}
		var added []string
		for _, s := range r.States {
			if !slices.Contains(old.States, s) {
				added = append(added, s)
			}
		}
		norm, err := model.NormalizeWatcherRule(boardType, model.WatcherRule{States: added})
		if err != nil {
			return fmt.Errorf("watcher rule %q: %w", k, err)
		}
		var states []string
		for _, s := range r.States {
			if slices.Contains(old.States, s) && !slices.Contains(states, s) {
				states = append(states, s)
			}
		}
		for _, s := range norm.States {
			if !slices.Contains(states, s) {
				states = append(states, s)
			}
		}
		changes = append(changes, change{key: k, rule: model.WatcherRule{States: states, Metadata: r.Metadata}})
	}
	for _, c := range changes {
		if c.rule.IsZero() {
			delete(t.WatcherRules, c.key)
		} else {
			t.WatcherRules[c.key] = c.rule
		}
	}
	if len(t.WatcherRules) == 0 {
		t.WatcherRules = nil
	}
	return nil
}

// stampTerminalTransition sets t.TerminalChangedAt only on a real transition into a terminal status.
func stampTerminalTransition(boardType, oldStatus string, t *model.Ticket, at time.Time) {
	if ts, ok := model.TerminalTransitionAt(boardType, oldStatus, t.Status, at); ok {
		t.TerminalChangedAt = &ts
	}
}

package model

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Actionable role names carried by a lifecycle stage's actionable_for set (D-AL1).
const (
	RoleOwner = "owner"
	RoleFiler = "filer"
	RoleHuman = "human"
)

// ActionableFor returns a fresh copy of the roles a status wakes by default on boardType.
// Aliases resolve through LookupBoardType; unknown board types, unknown statuses, and
// statuses from another board type return an empty, non-nil slice.
func ActionableFor(boardType, status string) []string {
	bt, ok := LookupBoardType(boardType)
	if !ok {
		return []string{}
	}
	roles, ok := bt.ActionableFor[status]
	if !ok {
		return []string{}
	}
	out := make([]string, len(roles))
	copy(out, roles)
	return out
}

// WatcherRule is a subscriber's per-ticket opt-in to concrete destination states and,
// optionally, metadata-only updates. The zero rule is omitted from canonical frontmatter.
type WatcherRule struct {
	States   []string `yaml:"states,omitempty" json:"states,omitempty"`
	Metadata bool     `yaml:"metadata,omitempty" json:"metadata,omitempty"`
}

// IsZero reports whether the rule subscribes to nothing.
func (r WatcherRule) IsZero() bool {
	return len(r.States) == 0 && !r.Metadata
}

// MatchesStatus reports whether status is one of the rule's subscribed destination states.
func (r WatcherRule) MatchesStatus(status string) bool {
	return status != "" && slices.Contains(r.States, status)
}

// MatchesMetadata reports whether the rule subscribes to metadata-only ticket updates.
func (r WatcherRule) MatchesMetadata() bool {
	return r.Metadata
}

// NormalizeWatcherRule trims and lowercases states, rejects blank or unknown states for
// boardType, deduplicates them keeping first-seen order, and returns a fresh rule.
func NormalizeWatcherRule(boardType string, rule WatcherRule) (WatcherRule, error) {
	bt, ok := LookupBoardType(boardType)
	if !ok {
		return WatcherRule{}, fmt.Errorf("unknown board type %q", boardType)
	}
	var states []string
	for _, raw := range rule.States {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			return WatcherRule{}, fmt.Errorf("watcher rule state must not be blank")
		}
		if !slices.Contains(bt.Statuses, s) {
			return WatcherRule{}, fmt.Errorf("unknown state %q for board type %q", raw, bt.Name)
		}
		if !slices.Contains(states, s) {
			states = append(states, s)
		}
	}
	return WatcherRule{States: states, Metadata: rule.Metadata}, nil
}

// NormalizeWatcherRules normalizes every rule in rules. Subscriber keys are trimmed and must be
// non-blank. Zero rules are dropped, and an empty result is returned as nil so that it is omitted.
func NormalizeWatcherRules(boardType string, rules map[string]WatcherRule) (map[string]WatcherRule, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(rules))
	for k := range rules {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out map[string]WatcherRule
	seen := make(map[string]string, len(keys))
	for _, k := range keys {
		key := strings.TrimSpace(k)
		if key == "" {
			return nil, fmt.Errorf("watcher rule subscriber must not be blank")
		}
		if prev, dup := seen[key]; dup {
			return nil, fmt.Errorf("watcher rule subscribers %q and %q collide after trimming", prev, k)
		}
		seen[key] = k
		norm, err := NormalizeWatcherRule(boardType, rules[k])
		if err != nil {
			return nil, fmt.Errorf("watcher rule %q: %w", key, err)
		}
		if norm.IsZero() {
			continue
		}
		if out == nil {
			out = make(map[string]WatcherRule, len(keys))
		}
		out[key] = norm
	}
	return out, nil
}

// TerminalTransitionAt reports whether moving from oldStatus to newStatus is a real transition
// into a terminal status of boardType. When it is, it returns at as the transition time. An
// unchanged terminal status, or any non-terminal destination, returns false.
func TerminalTransitionAt(boardType, oldStatus, newStatus string, at time.Time) (time.Time, bool) {
	if oldStatus == newStatus || !IsTerminalStatusForType(boardType, newStatus) {
		return time.Time{}, false
	}
	return at, true
}

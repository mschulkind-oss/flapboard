//go:build !bridge_only

package hub

import (
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

var errWatchSubscriberRequired = errors.New("watch subscriber actor is required")

// applyWatchOnRules applies one subscriber's watch_on/unwatch_on states to t.WatcherRules and
// reports whether the rule map changed. The subscriber is always the resolved actor; request fields
// never choose it, and the flat watchers list is left untouched. Unknown or blank states are refused
// before any mutation. boardType must be the ticket's effective board type read under the store lock.
func applyWatchOnRules(t *model.Ticket, boardType, subscriber string, watchOn, unwatchOn []string) (bool, error) {
	if len(watchOn) == 0 && len(unwatchOn) == 0 {
		return false, nil
	}
	subscriber = strings.TrimSpace(subscriber)
	if subscriber == "" {
		return false, errWatchSubscriberRequired
	}
	add, err := model.NormalizeWatcherRule(boardType, model.WatcherRule{States: watchOn})
	if err != nil {
		return false, err
	}
	rm, err := model.NormalizeWatcherRule(boardType, model.WatcherRule{States: unwatchOn})
	if err != nil {
		return false, err
	}
	before := cloneWatchRules(t.WatcherRules)
	rule := t.WatcherRules[subscriber]
	for _, s := range add.States {
		if !slices.Contains(rule.States, s) {
			rule.States = append(rule.States, s)
		}
	}
	rule.States = slices.DeleteFunc(rule.States, func(s string) bool { return slices.Contains(rm.States, s) })
	if rule.IsZero() {
		delete(t.WatcherRules, subscriber)
		if len(t.WatcherRules) == 0 {
			t.WatcherRules = nil
		}
	} else {
		if t.WatcherRules == nil {
			t.WatcherRules = make(map[string]model.WatcherRule)
		}
		t.WatcherRules[subscriber] = rule
	}
	return !reflect.DeepEqual(before, t.WatcherRules), nil
}

func cloneWatchRules(in map[string]model.WatcherRule) map[string]model.WatcherRule {
	if in == nil {
		return nil
	}
	out := make(map[string]model.WatcherRule, len(in))
	for k, v := range in {
		v.States = slices.Clone(v.States)
		out[k] = v
	}
	return out
}

// ValidateWatchOnStates checks watch_on/unwatch_on against the ticket's effective board type without
// writing anything. The composite route calls it before the comment is written, so an invalid state
// cannot leave a comment behind.
func (h *Hub) ValidateWatchOnStates(id string, watchOn, unwatchOn []string) error {
	if len(watchOn) == 0 && len(unwatchOn) == 0 {
		return nil
	}
	t, _, err := h.GetTicket(id, "")
	if err != nil {
		return err
	}
	btype := model.BoardTypeManaged
	if proj, perr := h.store.GetProject(t.Project); perr == nil {
		btype = proj.EffectiveType()
	}
	if _, err := model.NormalizeWatcherRule(btype, model.WatcherRule{States: watchOn}); err != nil {
		return err
	}
	_, err = model.NormalizeWatcherRule(btype, model.WatcherRule{States: unwatchOn})
	return err
}

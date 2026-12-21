//go:build bridge_only

package hub

import (
	"errors"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

var errWatchRulesUnsupported = errors.New("watch subscriptions are not supported by this build")

// The bridge build refuses watch requests; it never writes rule state itself.
func applyWatchOnRules(_ *model.Ticket, _, _ string, watchOn, unwatchOn []string) (bool, error) {
	if len(watchOn) > 0 || len(unwatchOn) > 0 {
		return false, errWatchRulesUnsupported
	}
	return false, nil
}

// ValidateWatchOnStates refuses watch requests in the bridge build, before any comment is written.
func (h *Hub) ValidateWatchOnStates(_ string, watchOn, unwatchOn []string) error {
	if len(watchOn) > 0 || len(unwatchOn) > 0 {
		return errWatchRulesUnsupported
	}
	return nil
}

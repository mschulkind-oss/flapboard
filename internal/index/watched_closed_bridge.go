//go:build bridge_only

package index

import (
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// The bridge build does not model terminal timestamps, so watched_closed never surfaces there.
func watchedClosedAttention(model.Ticket, string, string, bool, time.Time) (model.AttentionItem, bool) {
	return model.AttentionItem{}, false
}

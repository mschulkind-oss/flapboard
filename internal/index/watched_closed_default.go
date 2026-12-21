//go:build !bridge_only

package index

import (
	"slices"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// watchedClosedAttention surfaces a terminal ticket to its filer or an existing watcher when the
// canonical terminal-transition timestamp is after that project's watermark. It keys only on
// TerminalChangedAt, never on UpdatedAt, so metadata writes cannot recreate a cleared closure.
func watchedClosedAttention(t model.Ticket, boardType, p string, filerOrWatcher bool, wm time.Time) (model.AttentionItem, bool) {
	if !filerOrWatcher || t.TerminalChangedAt == nil || t.TerminalChangedAt.IsZero() || !model.IsTerminalStatusForType(boardType, t.Status) {
		return model.AttentionItem{}, false
	}
	if !slices.Contains(model.ActionableFor(boardType, t.Status), model.RoleFiler) {
		return model.AttentionItem{}, false
	}
	if !t.TerminalChangedAt.After(wm) {
		return model.AttentionItem{}, false
	}
	return attentionItemFor(t, p, "watched_closed", "", "", *t.TerminalChangedAt), true
}

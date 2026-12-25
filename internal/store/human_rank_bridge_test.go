//go:build bridge_only

package store

import (
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestBridgeHumanRankSurvivesOrdinaryRewrites proves the bridge build, which omits the typed
// HumanRank field, preserves an already-written human_rank scalar (0 and negative) verbatim
// through ordinary rewrites via UnknownFrontmatter.
func TestBridgeHumanRankSurvivesOrdinaryRewrites(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want any
	}{
		{"zero", "human_rank: 0\n", 0},
		{"negative", "human_rank: -3\n", -3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st, dir := newRequestStore(t)
			tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "task", Title: "Ranked", Reporter: "a"})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "tillr", tk.DisplayID(), "ticket.md")
			injectTicketFrontmatter(t, path, tc.raw)
			want := map[string]any{"human_rank": tc.want}
			assertUnknownFrontmatter(t, path, want)
			if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "b", Body: "hi"}, false, nil); err != nil {
				t.Fatal(err)
			}
			assertUnknownFrontmatter(t, path, want)
			if _, err := st.UpdateTicket(tk.ID, func(x *model.Ticket) error { x.Priority = "high"; return nil }); err != nil {
				t.Fatal(err)
			}
			assertUnknownFrontmatter(t, path, want)
		})
	}
}

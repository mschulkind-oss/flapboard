//go:build !bridge_only

package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"gopkg.in/yaml.v3"
)

// TestHumanRankCanonicalZeroAndNegativeSurviveRewrites proves a canonical human_rank scalar is
// parsed into the typed field (0 and negatives are present, not absent) and survives ordinary rewrites.
func TestHumanRankCanonicalZeroAndNegativeSurviveRewrites(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want int64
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
			got, _, err := st.GetTicket(tk.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.HumanRank == nil || *got.HumanRank != tc.want {
				t.Fatalf("HumanRank = %v, want %d", got.HumanRank, tc.want)
			}
			if _, err := st.UpdateTicket(tk.ID, func(x *model.Ticket) error { x.Priority = "high"; return nil }); err != nil {
				t.Fatal(err)
			}
			got, _, err = st.GetTicket(tk.ID)
			if err != nil {
				t.Fatal(err)
			}
			if got.HumanRank == nil || *got.HumanRank != tc.want {
				t.Fatalf("after rewrite HumanRank = %v, want %d", got.HumanRank, tc.want)
			}
		})
	}
}

// TestHumanRankAbsentStaysAbsent proves a ticket without human_rank keeps the field nil and writes no key.
func TestHumanRankAbsentStaysAbsent(t *testing.T) {
	st, dir := newRequestStore(t)
	tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "task", Title: "Unranked", Reporter: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateTicket(tk.ID, func(x *model.Ticket) error { x.Priority = "high"; return nil }); err != nil {
		t.Fatal(err)
	}
	got, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.HumanRank != nil {
		t.Fatalf("HumanRank = %d, want nil", *got.HumanRank)
	}
	assertNoFrontmatterKey(t, filepath.Join(dir, "tillr", tk.DisplayID(), "ticket.md"), "human_rank")
}

// assertNoFrontmatterKey fails when ticket.md frontmatter carries key.
func assertNoFrontmatterKey(t *testing.T, path, key string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fm, _, err := splitFrontmatter(raw)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(fm, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m[key]; ok {
		t.Fatalf("frontmatter unexpectedly has %s:\n%s", key, fm)
	}
}

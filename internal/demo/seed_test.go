package demo

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func openTestHub(t *testing.T) *hub.Hub {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")

	cfg, _, _, err := config.Init(cfgPath, storeDir, dbPath, config.DefaultBindAddr)
	if err != nil {
		t.Fatalf("config.Init: %v", err)
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		_ = idx.Close()
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func TestSeedAndReindex(t *testing.T) {
	h := openTestHub(t)

	fixedNow := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	if err := SeedAt(h, fixedNow); err != nil {
		t.Fatalf("SeedAt: %v", err)
	}

	// Verify only the 5 named fictional projects are adopted on disk.
	projects, err := h.Store().ListProjects()
	if err != nil {
		t.Fatalf("Store().ListProjects: %v", err)
	}
	gotSlugs := make([]string, len(projects))
	for i, p := range projects {
		gotSlugs[i] = p.Slug
	}
	wantSlugs := slices.Clone(ProjectSlugs)
	slices.Sort(wantSlugs)
	if !slices.Equal(gotSlugs, wantSlugs) {
		t.Fatalf("adopted projects = %v, want %v", gotSlugs, wantSlugs)
	}

	// Verify Hub.Reindex() succeeds cleanly and preserves all tickets.
	_, reindexCount, err := h.Reindex()
	if err != nil {
		t.Fatalf("Hub.Reindex: %v", err)
	}

	tickets, err := h.ListTickets(index.ListFilter{})
	if err != nil {
		t.Fatalf("ListTickets: %v", err)
	}
	if len(tickets) != reindexCount || len(tickets) == 0 {
		t.Fatalf("tickets after reindex = %d (reindexCount=%d), want non-empty equal counts", len(tickets), reindexCount)
	}

	kinds := make(map[string]bool)
	statuses := make(map[string]bool)
	priorities := make(map[string]bool)
	severities := make(map[string]bool)
	hasRevisedPriority := false
	hasRevisedSeverity := false
	hasAlias := false
	hasBranchingThread := false
	hasResolvedThread := false
	createdTimes := make(map[time.Time]bool)

	for _, tk := range tickets {
		kinds[tk.Kind] = true
		statuses[tk.Status] = true
		priorities[tk.Priority] = true
		if tk.Severity != "" {
			severities[tk.Severity] = true
		}
		if tk.ProposedPriority != "" && tk.ProposedPriority != tk.Priority {
			hasRevisedPriority = true
		}
		if tk.ProposedSeverity != "" && tk.ProposedSeverity != tk.Severity {
			hasRevisedSeverity = true
		}
		if len(tk.Aliases) > 0 {
			hasAlias = true
		}
		createdTimes[tk.CreatedAt] = true

		_, comments, err := h.GetTicket(tk.ID, "")
		if err != nil {
			t.Fatalf("GetTicket(%s): %v", tk.ID, err)
		}
		for _, c := range comments {
			if c.ParentID != "" {
				hasBranchingThread = true
			}
			if c.Resolved {
				hasResolvedThread = true
			}
		}
	}

	for _, k := range model.DefaultKinds {
		if !kinds[k] {
			t.Errorf("missing kind %q in seeded dataset", k)
		}
	}
	for _, s := range []string{"open", "triaged", "in_progress", "resolved"} {
		if !statuses[s] {
			t.Errorf("missing status %q in seeded dataset", s)
		}
	}
	for _, p := range model.ValidPriorities {
		if !priorities[p] {
			t.Errorf("missing priority %q in seeded dataset", p)
		}
	}
	for _, sv := range model.ValidSeverities {
		if !severities[sv] {
			t.Errorf("missing severity %q in seeded dataset", sv)
		}
	}
	if !hasRevisedPriority {
		t.Error("expected at least one ticket with revised priority != proposed_priority")
	}
	if !hasRevisedSeverity {
		t.Error("expected at least one ticket with revised severity != proposed_severity")
	}
	if !hasAlias {
		t.Error("expected at least one moved ticket with aliases")
	}
	if !hasBranchingThread {
		t.Error("expected at least one branching comment reply")
	}
	if !hasResolvedThread {
		t.Error("expected at least one resolved comment")
	}
	if len(createdTimes) < 5 {
		t.Errorf("expected staggered ticket timestamps, got only %d distinct CreatedAt values", len(createdTimes))
	}

	outgoing, err := h.OutgoingCounts()
	if err != nil {
		t.Fatalf("OutgoingCounts: %v", err)
	}
	if len(outgoing) == 0 {
		t.Error("expected cross-project filings in OutgoingCounts")
	}
}

func TestSeedDeterministic(t *testing.T) {
	fixedNow := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)

	h1 := openTestHub(t)
	if err := SeedAt(h1, fixedNow); err != nil {
		t.Fatalf("SeedAt h1: %v", err)
	}
	h2 := openTestHub(t)
	if err := SeedAt(h2, fixedNow); err != nil {
		t.Fatalf("SeedAt h2: %v", err)
	}

	t1, err := h1.ListTickets(index.ListFilter{})
	if err != nil {
		t.Fatalf("ListTickets h1: %v", err)
	}
	t2, err := h2.ListTickets(index.ListFilter{})
	if err != nil {
		t.Fatalf("ListTickets h2: %v", err)
	}
	if len(t1) != len(t2) {
		t.Fatalf("ticket count mismatch: %d vs %d", len(t1), len(t2))
	}
	for i := range t1 {
		if t1[i].ID != t2[i].ID || t1[i].Title != t2[i].Title || !t1[i].CreatedAt.Equal(t2[i].CreatedAt) {
			t.Errorf("ticket[%d] mismatch: %+v vs %+v", i, t1[i], t2[i])
		}
	}
}

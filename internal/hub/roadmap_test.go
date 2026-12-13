package hub

import (
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestRoadmapDiffPure(t *testing.T) {
	prev := []model.RoadmapEntry{
		{
			RoadmapPath: "docs/roadmap.md",
			Section:     "Now",
			Title:       "Doc backed item",
			DocPath:     "docs/design/auth.md",
			Milestone:   "v1",
		},
		{
			RoadmapPath: "docs/roadmap.md",
			Section:     "Next",
			Title:       "Implement cache eviction worker",
		},
		{
			RoadmapPath: "docs/roadmap.md",
			Section:     "Next",
			Title:       "Completely removed item",
		},
	}

	incoming := []model.RoadmapEntry{
		// Doc-backed: title reworded, same DocPath -> Updated, not Removed+Added.
		{
			RoadmapPath: "docs/roadmap.md",
			Section:     "Now",
			Title:       "Reworded doc backed title",
			DocPath:     "docs/design/auth.md",
			Milestone:   "v2",
		},
		// Heading-backed rename in same section with Jaccard >= 0.5 ("implement", "cache", "eviction" / "worker" vs "daemon": 3/5 = 0.6).
		{
			RoadmapPath: "docs/roadmap.md",
			Section:     "Next",
			Title:       "Implement cache eviction daemon",
		},
		// Duplicate slugs in same section -> -2 / -3 ordinal suffixes + warnings.
		{
			RoadmapPath: "docs/roadmap.md",
			Section:     "Later",
			Title:       "Duplicate Task",
		},
		{
			RoadmapPath: "docs/roadmap.md",
			Section:     "Later",
			Title:       "Duplicate Task",
		},
		{
			RoadmapPath: "docs/roadmap.md",
			Section:     "Later",
			Title:       "Duplicate Task",
		},
	}

	diff := DiffRoadmapSnapshots(prev, incoming)
	if len(diff.Updated) != 1 || diff.Updated[0].RepoKey != "docs/design/auth.md" {
		t.Fatalf("Updated = %+v, want 1 doc-backed update", diff.Updated)
	}
	if len(diff.SuspectedRenames) != 1 {
		t.Fatalf("SuspectedRenames = %+v, want 1", diff.SuspectedRenames)
	}
	sr := diff.SuspectedRenames[0]
	if sr.Similarity < 0.5 || sr.OldKey != "docs/roadmap.md#next/implement-cache-eviction-worker" || sr.NewKey != "docs/roadmap.md#next/implement-cache-eviction-daemon" {
		t.Fatalf("SuspectedRename = %+v", sr)
	}
	if len(diff.Removed) != 1 || diff.Removed[0].RepoKey != "docs/roadmap.md#next/completely-removed-item" {
		t.Fatalf("Removed = %+v, want 1 truly removed entry", diff.Removed)
	}
	if len(diff.Added) != 3 {
		t.Fatalf("Added = %d, want 3 duplicate-slug entries", len(diff.Added))
	}
	if diff.Added[0].RepoKey != "docs/roadmap.md#later/duplicate-task" ||
		diff.Added[1].RepoKey != "docs/roadmap.md#later/duplicate-task-2" ||
		diff.Added[2].RepoKey != "docs/roadmap.md#later/duplicate-task-3" {
		t.Fatalf("Added keys = %q, %q, %q", diff.Added[0].RepoKey, diff.Added[1].RepoKey, diff.Added[2].RepoKey)
	}
	if len(diff.Warnings) != 2 {
		t.Fatalf("Warnings = %v, want 2 duplicate warnings", diff.Warnings)
	}
}

func TestSyncRoadmapAndDocsPersistence(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(dir + "/flapboard.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()

	h, err := New(&config.Config{}, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "alpha", Actor: "system"}); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	res1, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		ContentHash: "hash-1",
		SyncedAt:    now,
		Entries: []model.RoadmapEntry{
			{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship sync", Visibility: model.VisibilityPublic},
		},
	})
	if err != nil {
		t.Fatalf("SyncRoadmap 1: %v", err)
	}
	if res1.NoOp || len(res1.Diff.Added) != 1 {
		t.Fatalf("res1 = %+v", res1)
	}

	// Identical content_hash -> no-op.
	res2, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		ContentHash: "hash-1",
		SyncedAt:    now.Add(time.Minute),
		Entries: []model.RoadmapEntry{
			{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship sync", Visibility: model.VisibilityPublic},
		},
	})
	if err != nil {
		t.Fatalf("SyncRoadmap 2: %v", err)
	}
	if !res2.NoOp {
		t.Fatalf("expected NoOp=true on identical content_hash, got %+v", res2)
	}

	// Empty snapshot clears unmaterialized entries while preserving materialized tickets.
	matTicket, err := st.CreateTicket(model.Ticket{
		Project:   "alpha",
		Kind:      model.KindRoadmap,
		Title:     "Materialized roadmap item",
		Status:    "open",
		Priority:  "normal",
		Reporter:  "agent",
		SourceRef: "docs/roadmap.md#now/ship-sync",
	})
	if err != nil {
		t.Fatalf("store.CreateTicket roadmap: %v", err)
	}
	if _, err := idx.UpsertTicketAndEvent(matTicket, model.Event{Type: "ticket.created", Project: "alpha", TicketID: matTicket.ID}, ""); err != nil {
		t.Fatalf("idx.UpsertTicketAndEvent roadmap: %v", err)
	}
	resEmpty, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		ContentHash: "hash-empty",
		SyncedAt:    now.Add(2 * time.Minute),
		Entries:     nil,
	})
	if err != nil {
		t.Fatalf("SyncRoadmap empty: %v", err)
	}
	if resEmpty.NoOp || len(resEmpty.Diff.Removed) != 1 {
		t.Fatalf("resEmpty = %+v", resEmpty)
	}
	entries, err := idx.ListRoadmapEntries("alpha")
	if err != nil || len(entries) != 0 {
		t.Fatalf("ListRoadmapEntries after empty sync = %d err=%v, want 0", len(entries), err)
	}
	if _, _, err := h.GetTicket(matTicket.ID, ""); err != nil {
		t.Fatalf("materialized ticket should be preserved after empty sync: %v", err)
	}

	// Docs sync + no-op + Reindex round-trip.
	dres1, err := h.SyncDocs("alpha", model.DocsSnapshot{
		ContentHash: "docs-hash-1",
		SyncedAt:    now,
		Docs: []model.DocEntry{
			{RepoPath: "docs/guides/intro.md", Title: "Intro"},
		},
	})
	if err != nil || dres1.NoOp || dres1.Count != 1 {
		t.Fatalf("SyncDocs 1 = %+v err=%v", dres1, err)
	}
	dres2, err := h.SyncDocs("alpha", model.DocsSnapshot{
		ContentHash: "docs-hash-1",
		SyncedAt:    now,
		Docs: []model.DocEntry{
			{RepoPath: "docs/guides/intro.md", Title: "Intro"},
		},
	})
	if err != nil || !dres2.NoOp {
		t.Fatalf("SyncDocs 2 = %+v err=%v, want NoOp", dres2, err)
	}

	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	docs, err := idx.ListProjectDocs("alpha")
	if err != nil || len(docs) != 1 || docs[0].Visibility != model.VisibilityPrivate {
		t.Fatalf("ListProjectDocs after Reindex = %+v err=%v", docs, err)
	}

	// Payload > 1 MiB is rejected.
	oversized := strings.Repeat("a", model.MaxSnapshotBytes+1024)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		Entries: []model.RoadmapEntry{{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Big", Body: oversized}},
	}); err == nil {
		t.Fatalf("expected oversized snapshot error")
	}
}

func TestSyncRoadmapAndDocsFallbackHashNoOpAndReindex(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(dir + "/flapboard.db")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()

	h, err := New(&config.Config{}, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "alpha", Actor: "system"}); err != nil {
		t.Fatal(err)
	}

	t1 := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)

	// Omit ContentHash: identical roadmap synced at different timestamps must trigger no-op.
	r1, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		SyncedAt: t1,
		Entries: []model.RoadmapEntry{
			{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship sync", Visibility: model.VisibilityPublic},
		},
	})
	if err != nil {
		t.Fatalf("SyncRoadmap 1: %v", err)
	}
	if r1.NoOp || r1.ContentHash == "" {
		t.Fatalf("r1 = %+v, want NoOp=false and non-empty ContentHash", r1)
	}

	r2, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		SyncedAt: t2,
		Entries: []model.RoadmapEntry{
			{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship sync", Visibility: model.VisibilityPublic},
		},
	})
	if err != nil {
		t.Fatalf("SyncRoadmap 2: %v", err)
	}
	if !r2.NoOp {
		t.Fatalf("expected SyncRoadmap NoOp=true when ContentHash omitted at different timestamp (hash1=%q hash2=%q)", r1.ContentHash, r2.ContentHash)
	}

	// Omit ContentHash: identical docs synced at different timestamps must trigger no-op.
	d1, err := h.SyncDocs("alpha", model.DocsSnapshot{
		SyncedAt: t1,
		Docs: []model.DocEntry{
			{RepoPath: "docs/guides/intro.md", Title: "Intro"},
		},
	})
	if err != nil {
		t.Fatalf("SyncDocs 1: %v", err)
	}
	if d1.NoOp || d1.ContentHash == "" {
		t.Fatalf("d1 = %+v, want NoOp=false and non-empty ContentHash", d1)
	}

	d2, err := h.SyncDocs("alpha", model.DocsSnapshot{
		SyncedAt: t2,
		Docs: []model.DocEntry{
			{RepoPath: "docs/guides/intro.md", Title: "Intro"},
		},
	})
	if err != nil {
		t.Fatalf("SyncDocs 2: %v", err)
	}
	if !d2.NoOp {
		t.Fatalf("expected SyncDocs NoOp=true when ContentHash omitted at different timestamp (hash1=%q hash2=%q)", d1.ContentHash, d2.ContentHash)
	}

	// Reindex replays both non-empty roadmap and docs snapshots from disk.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	entries, err := idx.ListRoadmapEntries("alpha")
	if err != nil || len(entries) != 1 || entries[0].RepoKey != "docs/roadmap.md#now/ship-sync" {
		t.Fatalf("ListRoadmapEntries after Reindex = %+v err=%v", entries, err)
	}
	docs, err := idx.ListProjectDocs("alpha")
	if err != nil || len(docs) != 1 || docs[0].RepoPath != "docs/guides/intro.md" {
		t.Fatalf("ListProjectDocs after Reindex = %+v err=%v", docs, err)
	}
}

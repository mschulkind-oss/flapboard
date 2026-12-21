package hub

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	t.Parallel()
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
	t.Parallel()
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

func newTestRoadmapHub(t *testing.T) (*Hub, *store.MarkdownStore, *index.Index) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(dir + "/flapboard.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	h, err := New(&config.Config{}, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "alpha", Actor: "system"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "beta", Actor: "system"}); err != nil {
		t.Fatal(err)
	}
	return h, st, idx
}

func TestLazyMaterialize(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)

	// Create an originating ticket in alpha to verify it gets linked on materialization.
	origTk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "alpha",
		Kind:    "feature",
		Title:   "Originating feature request",
		Actor:   "alpha/agent",
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		ContentHash: "rm-1",
		SyncedAt:    now,
		Entries: []model.RoadmapEntry{
			{
				RoadmapPath:        "docs/roadmap.md",
				Section:            "Now",
				Title:              "Auth boundary design",
				DocPath:            "docs/design/auth.md",
				Milestone:          "v1",
				Priority:           "high",
				Visibility:         model.VisibilityPublic,
				OriginatingTickets: []string{origTk.ID},
				Body:               "Design doc body",
			},
			{
				RoadmapPath: "docs/roadmap.md",
				Section:     "Next",
				Title:       "Second roadmap item",
				Visibility:  model.VisibilityPublic,
			},
			{
				RoadmapPath: "docs/roadmap.md",
				Section:     "Later",
				Title:       "Third roadmap item",
				Visibility:  model.VisibilityPublic,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Sync creates zero kind:roadmap tickets.
	rmTickets, err := idx.ListTickets(index.ListFilter{Projects: []string{"alpha"}, Kinds: []string{model.KindRoadmap}})
	if err != nil || len(rmTickets) != 0 {
		t.Fatalf("expected 0 roadmap tickets after sync, got %d err=%v", len(rmTickets), err)
	}

	// 1. First watch materializes exactly one kind:roadmap ticket bound to source_ref.
	watchedTk, err := h.WatchRoadmapEntry("alpha", "docs/design/auth.md", "beta/agent")
	if err != nil {
		t.Fatalf("WatchRoadmapEntry: %v", err)
	}
	if watchedTk.Kind != model.KindRoadmap || watchedTk.SourceRef != "docs/design/auth.md" {
		t.Fatalf("watchedTk = %+v, want kind=roadmap source_ref=docs/design/auth.md", watchedTk)
	}
	if watchedTk.Context["milestone"] != "v1" || watchedTk.Context["originating_tickets"] != origTk.ID {
		t.Fatalf("watchedTk.Context = %+v, want milestone=v1 and originating_tickets=%s", watchedTk.Context, origTk.ID)
	}

	// Repeated watch/comment/materialize reuses the same ticket.
	againTk, created, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{
		Project: "alpha",
		RepoKey: "docs/design/auth.md",
		Actor:   "gamma/agent",
	})
	if err != nil || created || againTk.ID != watchedTk.ID {
		t.Fatalf("MaterializeRoadmapEntry repeat = (%s, created=%v, err=%v), want %s created=false", againTk.ID, created, err, watchedTk.ID)
	}

	// 2. First comment on an unmaterialized repo key materializes one ticket and appends the comment.
	commentTk, c1, _, err := h.CommentOnRoadmapEntry("alpha", "docs/roadmap.md#next/second-roadmap-item", AddCommentInput{
		Body:  "When is this scheduled?",
		Actor: "beta/agent",
	})
	if err != nil {
		t.Fatalf("CommentOnRoadmapEntry: %v", err)
	}
	if commentTk.Kind != model.KindRoadmap || commentTk.SourceRef != "docs/roadmap.md#next/second-roadmap-item" || c1.Body != "When is this scheduled?" {
		t.Fatalf("commentTk=%+v c1=%+v", commentTk, c1)
	}
	// Repeating comment via AddComment using the repo key reuses the same ticket.
	commentTk2, _, _, err := h.AddComment("alpha:docs/roadmap.md#next/second-roadmap-item", AddCommentInput{
		Body:  "Follow-up comment",
		Actor: "beta/agent",
	})
	if err != nil || commentTk2.ID != commentTk.ID {
		t.Fatalf("AddComment by repo key = %s err=%v, want %s", commentTk2.ID, err, commentTk.ID)
	}

	// 3. First depends_on referencing an unmaterialized repo key materializes one ticket and links DependsOn.
	depTk, _, err := h.CreateTicket(CreateTicketInput{
		Project:   "beta",
		Kind:      "task",
		Title:     "Blocked on alpha third item",
		DependsOn: []string{"alpha:docs/roadmap.md#later/third-roadmap-item"},
		Actor:     "beta/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket with roadmap depends_on: %v", err)
	}
	if len(depTk.DependsOn) != 1 {
		t.Fatalf("depTk.DependsOn = %v, want 1 resolved ticket ID", depTk.DependsOn)
	}
	blocker, _, err := h.GetTicket(depTk.DependsOn[0], "")
	if err != nil {
		t.Fatalf("GetTicket blocker %s: %v", depTk.DependsOn[0], err)
	}
	if blocker.Kind != model.KindRoadmap || blocker.SourceRef != "docs/roadmap.md#later/third-roadmap-item" {
		t.Fatalf("blocker = %+v", blocker)
	}

	// Exactly 3 roadmap tickets exist in alpha (no duplicates).
	rmTickets, err = idx.ListTickets(index.ListFilter{Projects: []string{"alpha"}, Kinds: []string{model.KindRoadmap}})
	if err != nil || len(rmTickets) != 3 {
		t.Fatalf("expected 3 roadmap tickets in alpha, got %d err=%v", len(rmTickets), err)
	}

	// Reindex preserves materialization binding on roadmap_entries.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	reEntry, err := idx.GetRoadmapEntry("alpha", "docs/design/auth.md")
	if err != nil || reEntry.MaterializedTicket != watchedTk.ID {
		t.Fatalf("GetRoadmapEntry after Reindex = %+v err=%v, want MaterializedTicket=%s", reEntry, err, watchedTk.ID)
	}
}

func TestSyncRoadmapUpdatesMaterializedTicket(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)

	now := time.Now().UTC().Truncate(time.Second)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		ContentHash: "upd-1",
		SyncedAt:    now,
		Entries: []model.RoadmapEntry{
			{
				RoadmapPath: "docs/roadmap.md",
				Section:     "Now",
				Title:       "Auth design",
				DocPath:     "docs/design/auth.md",
				Milestone:   "v1",
				Priority:    "normal",
				Status:      "open",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	tk, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{
		Project: "alpha",
		RepoKey: "docs/design/auth.md",
		Actor:   "beta/agent",
	})
	if err != nil {
		t.Fatal(err)
	}

	sub, err := h.Subscribe(context.Background(), index.EventFilter{Projects: []string{"alpha"}}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()

	// Subsequent sync updates milestone, priority, and status.
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		ContentHash: "upd-2",
		SyncedAt:    now.Add(time.Minute),
		Entries: []model.RoadmapEntry{
			{
				RoadmapPath: "docs/roadmap.md",
				Section:     "Now",
				Title:       "Auth design v2",
				DocPath:     "docs/design/auth.md",
				Milestone:   "v2",
				Priority:    "high",
				Status:      "in_progress",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	got, _, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Auth design v2" || got.Context["milestone"] != "v2" || got.Priority != "high" || got.Status != "in_progress" {
		t.Fatalf("updated ticket = %+v (context=%+v)", got, got.Context)
	}

	// Verify ticket.status_changed event was published.
	select {
	case ev := <-sub.Live:
		if ev.Type != "ticket.status_changed" || ev.TicketID != tk.ID || ev.Status != "in_progress" {
			t.Fatalf("unexpected event = %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for ticket.status_changed event")
	}

	// Also verify milestone/priority-only update fires ticket.updated.
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		ContentHash: "upd-3",
		SyncedAt:    now.Add(2 * time.Minute),
		Entries: []model.RoadmapEntry{
			{
				RoadmapPath: "docs/roadmap.md",
				Section:     "Now",
				Title:       "Auth design v2",
				DocPath:     "docs/design/auth.md",
				Milestone:   "v3",
				Priority:    "urgent",
				Status:      "in_progress",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	got2, _, err := h.GetTicket(tk.ID, "")
	if err != nil || got2.Priority != "urgent" || got2.Context["milestone"] != "v3" {
		t.Fatalf("got2 = %+v err=%v", got2, err)
	}
	evs, err := idx.EventsSince(0, index.EventFilter{Projects: []string{"alpha"}})
	if err != nil {
		t.Fatal(err)
	}
	var sawUpdated bool
	for _, ev := range evs {
		if ev.TicketID == tk.ID && ev.Type == "ticket.updated" {
			sawUpdated = true
		}
	}
	if !sawUpdated {
		t.Fatalf("expected ticket.updated event in log, got %+v", evs)
	}
}

func TestVanishedKeyAndSuspectedRename(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)

	now := time.Now().UTC().Truncate(time.Second)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		ContentHash: "vr-1",
		SyncedAt:    now,
		Entries: []model.RoadmapEntry{
			{RoadmapPath: "docs/roadmap.md", Section: "Next", Title: "Implement cache eviction worker"},
			{RoadmapPath: "docs/roadmap.md", Section: "Next", Title: "Obsolete legacy task"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	renameTk, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{
		Project: "alpha",
		RepoKey: "docs/roadmap.md#next/implement-cache-eviction-worker",
		Actor:   "beta/agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	vanishTk, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{
		Project: "alpha",
		RepoKey: "docs/roadmap.md#next/obsolete-legacy-task",
		Actor:   "beta/agent",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Next sync renames the first item (Jaccard >= 0.5) and drops the second completely.
	res, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		ContentHash: "vr-2",
		SyncedAt:    now.Add(time.Minute),
		Entries: []model.RoadmapEntry{
			{RoadmapPath: "docs/roadmap.md", Section: "Next", Title: "Implement cache eviction daemon"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diff.SuspectedRenames) != 1 || len(res.Diff.Removed) != 1 {
		t.Fatalf("diff = %+v", res.Diff)
	}

	// Suspected rename flags needs_rebind on the new roadmap_entries row and ticket, and emits wake event.
	newEntry, err := idx.GetRoadmapEntry("alpha", "docs/roadmap.md#next/implement-cache-eviction-daemon")
	if err != nil {
		t.Fatalf("GetRoadmapEntry renamed: %v", err)
	}
	if !newEntry.NeedsRebind || newEntry.MaterializedTicket != renameTk.ID {
		t.Fatalf("newEntry = %+v, want NeedsRebind=true MaterializedTicket=%s", newEntry, renameTk.ID)
	}
	gotRenameTk, _, err := h.GetTicket(renameTk.ID, "")
	if err != nil || gotRenameTk.Context["needs_rebind"] != "true" {
		t.Fatalf("gotRenameTk = %+v err=%v", gotRenameTk, err)
	}

	// Vanished key moves materialized ticket to needs_info and emits wake event for owning project's watcher.
	gotVanishTk, _, err := h.GetTicket(vanishTk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if gotVanishTk.Status != "needs_info" {
		t.Fatalf("vanished ticket status = %q, want needs_info", gotVanishTk.Status)
	}

	evs, err := idx.EventsSince(0, index.EventFilter{ForProjects: []string{"alpha"}, IncludeSelf: true})
	if err != nil {
		t.Fatal(err)
	}
	var sawRenameWake, sawVanishStatus, sawVanishWake bool
	for _, ev := range evs {
		if ev.Type == "roadmap.rename_suspected" && ev.TicketID == renameTk.ID {
			sawRenameWake = true
		}
		if ev.Type == "roadmap.key_vanished" && ev.TicketID == vanishTk.ID {
			sawVanishWake = true
		}
	}
	// needs_info is a filer-actionable stage (ActionableFor). The filer here is a non-project actor, so the
	// status change has no project-duty recipient; the owner is woken by roadmap.key_vanished above. The
	// status change itself must still be emitted.
	allEvs, err := idx.EventsSince(0, index.EventFilter{AllEvents: true, IncludeSelf: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range allEvs {
		if ev.Type == "ticket.status_changed" && ev.TicketID == vanishTk.ID && ev.Status == "needs_info" {
			sawVanishStatus = true
		}
	}
	if !sawRenameWake || !sawVanishStatus || !sawVanishWake {
		t.Fatalf("missing wake events: rename=%v vanishStatus=%v vanishWake=%v (events=%+v)", sawRenameWake, sawVanishStatus, sawVanishWake, evs)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatal(err)
	}
	rebound, created, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: newEntry.RepoKey, Actor: "agent"})
	if err != nil || created || rebound.ID != renameTk.ID {
		t.Fatalf("reindex lost rename binding: %+v created=%v err=%v", rebound, created, err)
	}
}

func TestLazyMaterializeConcurrencyAndUpdateHooks(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)

	now := time.Now().UTC().Truncate(time.Second)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{
		ContentHash: "conc-1",
		SyncedAt:    now,
		Entries: []model.RoadmapEntry{
			{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Concurrent item", Visibility: model.VisibilityPublic},
			{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Watched via UpdateTicket", Visibility: model.VisibilityPublic},
			{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Dep via UpdateTicket", Visibility: model.VisibilityPublic},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Concurrent MaterializeRoadmapEntry calls must materialize exactly once.
	const workers = 6
	var wg sync.WaitGroup
	ids := make([]string, workers)
	createdFlags := make([]bool, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tk, created, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{
				Project: "alpha",
				RepoKey: "docs/roadmap.md#now/concurrent-item",
				Actor:   "beta/agent",
			})
			ids[idx] = tk.ID
			createdFlags[idx] = created
			errs[idx] = err
		}(i)
	}
	wg.Wait()

	createdCount := 0
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d err = %v", i, errs[i])
		}
		if ids[i] != ids[0] {
			t.Fatalf("worker %d id = %s, want %s", i, ids[i], ids[0])
		}
		if createdFlags[i] {
			createdCount++
		}
	}
	if createdCount != 1 {
		t.Fatalf("createdCount = %d, want 1", createdCount)
	}

	// UpdateTicket with AddWatchers against repo key materializes and adds watcher.
	watched, err := h.UpdateTicket("alpha:docs/roadmap.md#now/watched-via-updateticket", UpdateTicketInput{
		Actor:       "beta/agent",
		AddWatchers: []string{"carol/agent"},
	})
	if err != nil {
		t.Fatalf("UpdateTicket AddWatchers on repo key: %v", err)
	}
	if watched.Kind != model.KindRoadmap || watched.SourceRef != "docs/roadmap.md#now/watched-via-updateticket" {
		t.Fatalf("watched = %+v", watched)
	}

	// UpdateTicket with AddDependsOn against repo key materializes and links dependency.
	taskTk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "beta",
		Kind:    "task",
		Title:   "Task to update with dep",
		Actor:   "beta/agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	updatedTask, err := h.UpdateTicket(taskTk.ID, UpdateTicketInput{
		Actor:        "beta/agent",
		AddDependsOn: []string{"alpha:docs/roadmap.md#now/dep-via-updateticket"},
	})
	if err != nil || len(updatedTask.DependsOn) != 1 {
		t.Fatalf("UpdateTicket AddDependsOn = %+v err=%v", updatedTask, err)
	}

	rmTickets, err := idx.ListTickets(index.ListFilter{Projects: []string{"alpha"}, Kinds: []string{model.KindRoadmap}})
	if err != nil || len(rmTickets) != 3 {
		t.Fatalf("expected 3 roadmap tickets, got %d err=%v", len(rmTickets), err)
	}
}

func TestConcurrentRoadmapSyncIdenticalHash(t *testing.T) {
	h, _, _ := newTestRoadmapHub(t)
	const n = 32
	start := make(chan struct{})
	results := make(chan SyncRoadmapResult, n)
	errs := make(chan error, n)
	var wg sync.WaitGroup
	snap := model.RoadmapSnapshot{ContentHash: "same", Entries: []model.RoadmapEntry{{RoadmapPath: "roadmap.md", Section: "Now", Title: "Concurrent sync"}}}
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			result, err := h.SyncRoadmap("alpha", snap)
			results <- result
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	writes := 0
	for result := range results {
		if !result.NoOp {
			writes++
		}
	}
	if writes != 1 {
		t.Fatalf("got %d non-no-op syncs, want 1", writes)
	}
}

func TestRoadmapRecoveryAndScope(t *testing.T) {
	h, st, idx := newTestRoadmapHub(t)
	key := "docs/a.md"
	snap := model.RoadmapSnapshot{ContentHash: "one", Entries: []model.RoadmapEntry{{Title: "A", DocPath: key}}}
	if _, err := h.SyncRoadmap("alpha", snap); err != nil {
		t.Fatal(err)
	}
	canonical, err := st.CreateTicket(model.Ticket{Project: "alpha", Kind: model.KindRoadmap, Title: "A", Status: "open", Priority: "normal", Reporter: "agent", SourceRef: key})
	if err != nil {
		t.Fatal(err)
	}
	tk, created, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: key, Actor: "agent"})
	if err != nil || created || tk.ID != canonical.ID {
		t.Fatalf("recovery: %+v %v %v", tk, created, err)
	}
	entries, err := st.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("duplicate canonical tickets: %d", len(entries))
	}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "two", Entries: []model.RoadmapEntry{{Title: "A", DocPath: key, Body: strings.Repeat("x", model.MaxBodyBytes+1)}}}); err == nil {
		t.Fatal("expected oversized ticket failure")
	}
	hash, _, err := idx.GetSnapshotHash("alpha", "roadmap")
	if err != nil || hash != "one" {
		t.Fatalf("failed sync advanced hash %q %v", hash, err)
	}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "two", Entries: []model.RoadmapEntry{{Title: "A", DocPath: key, Body: strings.Repeat("x", model.MaxBodyBytes+1)}}}); err == nil {
		t.Fatal("retry falsely succeeded")
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "beta", Title: "blocked", Kind: "task", Actor: "agent", ScopeProject: "beta", DependsOn: []string{tk.ID}}); err != nil {
		t.Fatalf("existing dependencies remain readable: %v", err)
	}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "three", Entries: []model.RoadmapEntry{{Title: "A", DocPath: key}, {Title: "B", DocPath: "docs/b.md"}}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "beta", Title: "blocked", Kind: "task", Actor: "agent", ScopeProject: "beta", DependsOn: []string{"alpha:docs/b.md"}}); err == nil {
		t.Fatal("cross-scope materialization succeeded")
	}
	if _, err := idx.GetRoadmapTicketBySourceRef("alpha", "docs/b.md"); err == nil {
		t.Fatal("cross-scope ticket created")
	}
}

func TestVanishedKeyAlreadyNeedsInfo(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)
	snap := model.RoadmapSnapshot{ContentHash: "first", Entries: []model.RoadmapEntry{{Title: "A", DocPath: "docs/a.md", Status: "needs_info"}}}
	if _, err := h.SyncRoadmap("alpha", snap); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: "docs/a.md", Actor: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "empty"}); err != nil {
		t.Fatal(err)
	}
	evs, err := idx.EventsSince(0, index.EventFilter{ForProjects: []string{"alpha"}, IncludeSelf: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Type == "roadmap.key_vanished" && ev.TicketID == tk.ID {
			return
		}
	}
	t.Fatal("missing wake for ticket already needs_info")
}

func TestRoadmapSyncConcurrentIdenticalRename(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)
	old := model.RoadmapEntry{RoadmapPath: "roadmap.md", Section: "next", Title: "Build cache eviction worker"}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "old", Entries: []model.RoadmapEntry{old}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: "roadmap.md#next/build-cache-eviction-worker", Actor: "agent"}); err != nil {
		t.Fatal(err)
	}
	snap := model.RoadmapSnapshot{ContentHash: "new", Entries: []model.RoadmapEntry{{RoadmapPath: "roadmap.md", Section: "next", Title: "Build cache eviction daemon"}}}
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range errs {
		wg.Add(1)
		go func(i int) { defer wg.Done(); _, errs[i] = h.SyncRoadmap("alpha", snap) }(i)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	events, err := idx.EventsSince(0, index.EventFilter{ForProjects: []string{"alpha"}, IncludeSelf: true})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, ev := range events {
		if ev.Type == "roadmap.rename_suspected" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("got %d rename events", count)
	}
}

func TestRoadmapReturningKeyReconciles(t *testing.T) {
	h, _, _ := newTestRoadmapHub(t)
	entry := model.RoadmapEntry{RoadmapPath: "roadmap.md", Section: "Now", Title: "Item", DocPath: "docs/item.md", Status: "open", Priority: "normal", Milestone: "v1"}
	sync := func(hash string, entries ...model.RoadmapEntry) {
		t.Helper()
		if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: hash, Entries: entries}); err != nil {
			t.Fatal(err)
		}
	}
	sync("return-1", entry)
	tk, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: "docs/item.md", Actor: "test"})
	if err != nil {
		t.Fatal(err)
	}
	sync("return-2")
	entry.Status = "in_progress"
	entry.Priority = "high"
	entry.Milestone = "v2"
	sync("return-3", entry)
	got, _, err := h.GetTicket(tk.ID, "")
	if err != nil || got.Status != "in_progress" || got.Priority != "high" || got.Context["milestone"] != "v2" {
		t.Fatalf("returning ticket = %+v, %v", got, err)
	}
}

func TestRoadmapRejectedInteractionsDoNotMaterialize(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)
	entry := model.RoadmapEntry{RoadmapPath: "roadmap.md", Section: "Now", Title: "Item", DocPath: "docs/item.md"}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "reject-1", Entries: []model.RoadmapEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := h.AddComment("alpha:docs/item.md", AddCommentInput{Actor: "test", Body: "reply", ParentID: "c99"}); err == nil {
		t.Fatal("invalid reply accepted")
	}
	if _, _, _, err := h.AddComment("alpha:docs/item.md", AddCommentInput{Actor: "test", Body: strings.Repeat("x", model.MaxBodyBytes+1)}); err == nil {
		t.Fatal("oversized comment accepted")
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "task", Title: "Bad deps", Actor: "test", DependsOn: []string{"docs/item.md", "NOPE-999"}}); err == nil {
		t.Fatal("invalid dependency accepted")
	}
	tickets, err := idx.ListTickets(index.ListFilter{Projects: []string{"alpha"}, Kinds: []string{model.KindRoadmap}})
	if err != nil || len(tickets) != 0 {
		t.Fatalf("unexpected materialization: %+v %v", tickets, err)
	}
}

// Rejected updates must not create either their target or any roadmap blocker.
func TestRoadmapRejectedUpdateDoesNotMaterialize(t *testing.T) {
	for _, tc := range []struct {
		name        string
		deps        []string
		status      string
		blockerBody string
	}{
		{name: "missing blocker", deps: []string{"docs/blocker.md", "NOPE-999"}},
		{name: "oversized blocker", deps: []string{"docs/blocker.md"}, blockerBody: strings.Repeat("x", model.MaxBodyBytes+1)},
		{name: "self dependency", deps: []string{"alpha:docs/item.md"}},
		{name: "invalid status", deps: []string{"docs/blocker.md"}, status: "invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, st, idx := newTestRoadmapHub(t)
			if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
				{Title: "Item", DocPath: "docs/item.md"},
				{Title: "Blocker", DocPath: "docs/blocker.md", Body: tc.blockerBody},
			}}); err != nil {
				t.Fatal(err)
			}
			before, err := idx.EventsSince(0, index.EventFilter{ForProjects: []string{"alpha"}, IncludeSelf: true})
			if err != nil {
				t.Fatal(err)
			}
			in := UpdateTicketInput{Actor: "test", AddDependsOn: tc.deps}
			if tc.status != "" {
				in.Status = &tc.status
			}
			if _, err := h.UpdateTicket("alpha:docs/item.md", in); err == nil {
				t.Fatal("invalid update accepted")
			}
			bundles, err := st.LoadAll()
			if err != nil || len(bundles) != 0 {
				t.Errorf("rejected update wrote canonical tickets: %+v, %v", bundles, err)
			}
			tickets, err := idx.ListTickets(index.ListFilter{Projects: []string{"alpha"}, Kinds: []string{model.KindRoadmap}})
			if err != nil || len(tickets) != 0 {
				t.Errorf("rejected update indexed tickets: %+v, %v", tickets, err)
			}
			after, err := idx.EventsSince(0, index.EventFilter{ForProjects: []string{"alpha"}, IncludeSelf: true})
			if err != nil || len(after) != len(before) {
				t.Errorf("rejected update announced events: before=%d after=%d, %v", len(before), len(after), err)
			}
		})
	}
}

func TestRoadmapMaterializeRetryRepairsIndexedBinding(t *testing.T) {
	h, st, idx := newTestRoadmapHub(t)
	const key = "docs/item.md"
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{Title: "Item", DocPath: key}}}); err != nil {
		t.Fatal(err)
	}
	// Fail only the binding write, after the ticket and creation event commit.
	db, err := sql.Open("sqlite", filepath.Join(st.Root(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TRIGGER fail_roadmap_binding BEFORE UPDATE OF materialized_ticket_id ON roadmap_entries BEGIN SELECT RAISE(FAIL, 'binding unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	in := MaterializeRoadmapInput{Project: "alpha", RepoKey: key, Actor: "test"}
	if _, _, err := h.MaterializeRoadmapEntry(in); err == nil {
		t.Fatal("binding failure not reported")
	}
	original, err := idx.GetRoadmapTicketBySourceRef("alpha", key)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.MaterializeRoadmapEntry(in); err == nil {
		t.Error("retry ignored continuing binding failure")
	}
	if _, err := db.Exec(`DROP TRIGGER fail_roadmap_binding`); err != nil {
		t.Fatal(err)
	}
	tk, created, err := h.MaterializeRoadmapEntry(in)
	if err != nil || created || tk.ID != original.ID {
		t.Fatalf("retry = %+v, created=%v, err=%v", tk, created, err)
	}
	entry, err := idx.GetRoadmapEntry("alpha", key)
	if err != nil || entry.MaterializedTicket != tk.ID {
		t.Errorf("retry left missing binding: %+v, %v", entry, err)
	}
	bundles, err := st.LoadAll()
	if err != nil || len(bundles) != 1 {
		t.Errorf("retry duplicated canonical ticket: %d, %v", len(bundles), err)
	}
	events, err := idx.EventsSince(0, index.EventFilter{ForProjects: []string{"alpha"}, IncludeSelf: true})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, ev := range events {
		if ev.Type == "ticket.created" && ev.TicketID == tk.ID {
			count++
		}
	}
	if count != 1 {
		t.Errorf("retry duplicated creation event: %d", count)
	}
}

func TestRoadmapOversizedLaterUpdateDoesNotLeaveStaleEarlierTicket(t *testing.T) {
	h, st, idx := newTestRoadmapHub(t)
	entries := []model.RoadmapEntry{
		{Title: "First", DocPath: "docs/first.md", Body: "original", Status: "open", Priority: "normal", Milestone: "v1"},
		{Title: "Second", DocPath: "docs/second.md", Body: "original"},
	}
	original := model.RoadmapSnapshot{ContentHash: "original", Entries: entries}
	if _, err := h.SyncRoadmap("alpha", original); err != nil {
		t.Fatal(err)
	}
	var tickets []model.Ticket
	for _, entry := range entries {
		tk, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: entry.DocPath, Actor: "test"})
		if err != nil {
			t.Fatal(err)
		}
		tickets = append(tickets, tk)
	}
	before, err := idx.EventsSince(0, index.EventFilter{ForProjects: []string{"alpha"}, IncludeSelf: true})
	if err != nil {
		t.Fatal(err)
	}
	bad := append([]model.RoadmapEntry(nil), entries...)
	bad[0].Body, bad[0].Status, bad[0].Priority, bad[0].Milestone = "rejected", "in_progress", "high", "v2"
	bad[1].Body = strings.Repeat("x", model.MaxBodyBytes+1)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "rejected", Entries: bad}); err == nil {
		t.Fatal("oversized later ticket accepted")
	}
	hash, _, err := idx.GetSnapshotHash("alpha", "roadmap")
	if err != nil || hash != "original" {
		t.Errorf("failed sync advanced hash: %q, %v", hash, err)
	}
	saved, err := st.LoadRoadmapSnapshot("alpha")
	if err != nil || saved.ContentHash != "original" {
		t.Errorf("failed sync advanced canonical snapshot: %+v, %v", saved, err)
	}
	// A different hash forces a successful sync whose first entry is unchanged
	// relative to the saved snapshot, not relative to a partially written ticket.
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "restored", Entries: entries}); err != nil {
		t.Fatal(err)
	}
	for _, tk := range tickets {
		got, _, err := h.GetTicket(tk.ID, "")
		if err != nil || got.Body != tk.Body || got.Status != tk.Status || got.Priority != tk.Priority || got.Context["milestone"] != tk.Context["milestone"] {
			t.Errorf("valid restore left stale ticket: %+v, %v", got, err)
		}
		canonical, _, err := st.GetTicket(tk.ID)
		if err != nil || canonical.Body != tk.Body || canonical.Status != tk.Status || canonical.Priority != tk.Priority || canonical.Context["milestone"] != tk.Context["milestone"] {
			t.Errorf("valid restore left stale canonical ticket: %+v, %v", canonical, err)
		}
	}
	after, err := idx.EventsSince(0, index.EventFilter{ForProjects: []string{"alpha"}, IncludeSelf: true})
	if err != nil || len(after) != len(before) {
		t.Errorf("rejected sync published ticket updates: before=%d after=%d, %v", len(before), len(after), err)
	}
}

func TestRoadmapRejectedExistingUpdateDoesNotMaterializeBlocker(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{Title: "Blocker", DocPath: "docs/blocker.md"}}}); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "task", Title: "Existing", Actor: "test"})
	if err != nil {
		t.Fatal(err)
	}
	status := "invalid"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "test", Status: &status, AddDependsOn: []string{"docs/blocker.md"}}); err == nil {
		t.Fatal("invalid status accepted")
	}
	tickets, err := idx.ListTickets(index.ListFilter{Projects: []string{"alpha"}, Kinds: []string{model.KindRoadmap}})
	if err != nil || len(tickets) != 0 {
		t.Errorf("rejected existing update materialized blocker: %+v, %v", tickets, err)
	}
}

func TestRoadmapSnapshotCannotBindUnrelatedTicket(t *testing.T) {
	for _, tc := range []struct{ project, kind string }{
		{"beta", "task"}, {"alpha", "task"}, {"alpha", model.KindRoadmap},
	} {
		t.Run(tc.project+"/"+tc.kind, func(t *testing.T) {
			h, st, idx := newTestRoadmapHub(t)
			unrelated, err := st.CreateTicket(model.Ticket{Project: tc.project, Kind: tc.kind, Title: "Unrelated", Reporter: "test", Status: "open", Priority: "normal", SourceRef: "docs/unrelated.md"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := idx.UpsertTicketAndEvent(unrelated, model.Event{Type: "ticket.created", Project: tc.project, TicketID: unrelated.ID}, ""); err != nil {
				t.Fatal(err)
			}
			entry := model.RoadmapEntry{Title: "Item", DocPath: "docs/item.md", MaterializedTicket: unrelated.ID, NeedsRebind: true}
			if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "first", Entries: []model.RoadmapEntry{entry}}); err != nil {
				t.Fatal(err)
			}
			indexed, err := idx.GetRoadmapEntry("alpha", entry.DocPath)
			if err != nil || indexed.MaterializedTicket != "" || indexed.NeedsRebind {
				t.Fatalf("untrusted binding accepted: %+v, %v", indexed, err)
			}
			entry.Title, entry.Status = "Changed", "in_progress"
			if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "second", Entries: []model.RoadmapEntry{entry}}); err != nil {
				t.Fatal(err)
			}
			got, _, err := st.GetTicket(unrelated.ID)
			if err != nil || got.Title != unrelated.Title || got.Status != unrelated.Status {
				t.Fatalf("sync changed unrelated ticket: %+v, %v", got, err)
			}
			tk, created, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: entry.DocPath, Actor: "test"})
			if err != nil || !created || tk.ID == unrelated.ID || tk.SourceRef != entry.DocPath {
				t.Fatalf("materialization reused unrelated ticket: %+v, %v, %v", tk, created, err)
			}
		})
	}
}

func TestRoadmapDependencyUpdateMaterializesTargetAndBlocker(t *testing.T) {
	h, st, idx := newTestRoadmapHub(t)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{Title: "Target", DocPath: "docs/target.md"},
		{Title: "Blocker", DocPath: "docs/blocker.md"},
	}}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		tk, err := h.UpdateTicket("alpha:docs/target.md", UpdateTicketInput{Actor: "test", AddDependsOn: []string{"docs/blocker.md"}})
		if err != nil {
			t.Fatal(err)
		}
		blocker, err := idx.GetRoadmapTicketBySourceRef("alpha", "docs/blocker.md")
		if err != nil || len(tk.DependsOn) != 1 || tk.DependsOn[0] != blocker.ID {
			t.Fatalf("dependency update = %+v, blocker=%+v, %v", tk, blocker, err)
		}
	}
	bundles, err := st.LoadAll()
	if err != nil || len(bundles) != 2 {
		t.Fatalf("repeat interaction duplicated tickets: %d, %v", len(bundles), err)
	}
}

func TestRoadmapLaterIndexFailureRestoresAfterReindex(t *testing.T) {
	h, st, idx := newTestRoadmapHub(t)
	entries := []model.RoadmapEntry{{Title: "First", DocPath: "docs/first.md", Body: "original"}, {Title: "Second", DocPath: "docs/second.md", Body: "original"}}
	original := model.RoadmapSnapshot{ContentHash: "original", Entries: entries}
	if _, err := h.SyncRoadmap("alpha", original); err != nil {
		t.Fatal(err)
	}
	var tickets []model.Ticket
	for _, e := range entries {
		tk, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: e.DocPath})
		if err != nil {
			t.Fatal(err)
		}
		tickets = append(tickets, tk)
	}
	db, err := sql.Open("sqlite", filepath.Join(st.Root(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_later BEFORE INSERT ON tickets WHEN NEW.id = '` + tickets[1].ID + `' BEGIN SELECT RAISE(FAIL, 'later failure'); END`); err != nil {
		t.Fatal(err)
	}
	changed := append([]model.RoadmapEntry(nil), entries...)
	for i := range changed {
		changed[i].Body = "rejected"
		changed[i].Priority = "high"
		changed[i].Status = "in_progress"
	}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "rejected", Entries: changed}); err == nil {
		t.Fatal("expected later index failure")
	}
	got, _, err := st.GetTicket(tickets[0].ID)
	if err != nil || got.Body != "rejected" {
		t.Fatalf("first write did not precede failure: %+v %v", got, err)
	}
	if _, err := db.Exec(`DROP TRIGGER fail_later`); err != nil {
		t.Fatal(err)
	}
	// Independent canonical edits survive recovery, even if the cache is rebuilt.
	if _, err := st.UpdateTicket(tickets[0].ID, func(tk *model.Ticket) error {
		tk.Labels = []string{"independent"}
		tk.Context["independent"] = "keep"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatal(err)
	}
	// A fresh hub has no in-memory recovery state.
	recovered, err := New(&config.Config{}, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recovered.SyncRoadmap("alpha", original); err != nil {
		t.Fatal(err)
	}
	for i, tk := range tickets {
		for _, read := range []func(string) (model.Ticket, []model.Comment, error){st.GetTicket, idx.GetTicket} {
			got, _, err := read(tk.ID)
			if err != nil || got.Body != tk.Body || got.Priority != tk.Priority || got.Status != tk.Status {
				t.Errorf("restore left rejected fields: %+v %v", got, err)
			}
			if i == 0 && (len(got.Labels) != 1 || got.Context["independent"] != "keep") {
				t.Errorf("lost independent edit: %+v", got)
			}
		}
	}
}

func TestRoadmapReturningSuspectedRenameReconciles(t *testing.T) {
	h, st, idx := newTestRoadmapHub(t)
	entry := model.RoadmapEntry{Title: "Fast search", RoadmapPath: "docs/roadmap.md", Section: "Now", Body: "original", Status: "open"}
	sync := func(entries ...model.RoadmapEntry) {
		t.Helper()
		if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: entries}); err != nil {
			t.Fatal(err)
		}
	}
	sync(entry)
	assigned, _ := model.AssignRoadmapRepoKeys([]model.RoadmapEntry{entry})
	tk, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: assigned[0].RepoKey})
	if err != nil {
		t.Fatal(err)
	}
	entry.Title = "Fast search indexing"
	sync(entry)
	sync()
	entry.Body = "returned"
	entry.Priority = "high"
	sync(entry)
	assigned, _ = model.AssignRoadmapRepoKeys([]model.RoadmapEntry{entry})
	for _, read := range []func(string) (model.Ticket, []model.Comment, error){st.GetTicket, idx.GetTicket} {
		got, _, err := read(tk.ID)
		if err != nil || got.Body != "returned" || got.Status != "open" || got.Priority != "high" || got.Context["vanished_at"] != "" || got.SourceRef != tk.SourceRef || got.Context["suspected_new_key"] != assigned[0].RepoKey {
			t.Errorf("return not reconciled: %+v %v", got, err)
		}
	}
}

func TestRoadmapBindingFailureDeliversCommittedCreation(t *testing.T) {
	h, st, idx := newTestRoadmapHub(t)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{Title: "Item", DocPath: "docs/item.md"}}}); err != nil {
		t.Fatal(err)
	}
	sub, err := h.Subscribe(context.Background(), index.EventFilter{Projects: []string{"alpha"}}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	db, err := sql.Open("sqlite", filepath.Join(st.Root(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_binding BEFORE UPDATE OF materialized_ticket_id ON roadmap_entries BEGIN SELECT RAISE(FAIL, 'binding failure'); END`); err != nil {
		t.Fatal(err)
	}
	in := MaterializeRoadmapInput{Project: "alpha", RepoKey: "docs/item.md"}
	if _, _, err := h.MaterializeRoadmapEntry(in); err == nil {
		t.Fatal("expected binding failure")
	}
	var event model.Event
	select {
	case event = <-sub.Live:
		if event.Type != "ticket.created" {
			t.Fatalf("unexpected live event: %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("committed creation not delivered")
	}
	if _, err := db.Exec(`DROP TRIGGER fail_binding`); err != nil {
		t.Fatal(err)
	}
	tk, created, err := h.MaterializeRoadmapEntry(in)
	if err != nil || created || tk.ID != event.TicketID {
		t.Fatalf("retry: %+v %v %v", tk, created, err)
	}
	events, err := idx.EventsSince(0, index.EventFilter{Projects: []string{"alpha"}, IncludeSelf: true})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, ev := range events {
		if ev.Type == "ticket.created" && ev.TicketID == tk.ID {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("creation event count=%d", count)
	}
	// Subscribe's forwarding goroutine can lag; fence it with a new event.
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "test", AddWatchers: []string{"fence"}}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-sub.Live:
		if ev.Type == "ticket.created" {
			t.Fatal("duplicate live creation")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing fence event")
	}
}

func TestRoadmapLaterCanonicalFailureRestoresAfterReindex(t *testing.T) {
	h, st, idx := newTestRoadmapHub(t)
	entries := []model.RoadmapEntry{{Title: "First", DocPath: "docs/first.md", Body: "original"}, {Title: "Second", DocPath: "docs/second.md", Body: "original"}}
	original := model.RoadmapSnapshot{ContentHash: "original", Entries: entries}
	if _, err := h.SyncRoadmap("alpha", original); err != nil {
		t.Fatal(err)
	}
	var tickets []model.Ticket
	for _, e := range entries {
		tk, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: e.DocPath})
		if err != nil {
			t.Fatal(err)
		}
		tickets = append(tickets, tk)
	}
	path := filepath.Join(st.Root(), "alpha", tickets[1].DisplayID(), "ticket.md")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	changed := append([]model.RoadmapEntry(nil), entries...)
	changed[0].Body = "rejected"
	changed[1].Body = "rejected"
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "rejected", Entries: changed}); err == nil {
		t.Fatal("expected later canonical failure")
	}
	got, _, err := st.GetTicket(tickets[0].ID)
	if err != nil || got.Body != "rejected" {
		t.Fatalf("first write did not commit: %+v %v", got, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatal(err)
	}
	fresh, err := New(&config.Config{}, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fresh.SyncRoadmap("alpha", original); err != nil {
		t.Fatal(err)
	}
	for _, tk := range tickets {
		got, _, err := st.GetTicket(tk.ID)
		if err != nil || got.Body != tk.Body {
			t.Fatalf("restore left rejected canonical fields: %+v %v", got, err)
		}
	}
}

func TestRoadmapCommittedSnapshotRecoversIndexBeforeNoOp(t *testing.T) {
	h, st, idx := newTestRoadmapHub(t)
	original := model.RoadmapSnapshot{ContentHash: "original", Entries: []model.RoadmapEntry{{Title: "Item", DocPath: "docs/item.md", Body: "original"}}}
	if _, err := h.SyncRoadmap("alpha", original); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: "docs/item.md"})
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(st.Root(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_snapshot_index BEFORE INSERT ON snapshot_state WHEN NEW.content_hash = 'target' BEGIN SELECT RAISE(FAIL, 'snapshot index failure'); END`); err != nil {
		t.Fatal(err)
	}
	target := model.RoadmapSnapshot{ContentHash: "target", Entries: []model.RoadmapEntry{{Title: "Item", DocPath: "docs/item.md", Body: "accepted"}}}
	if _, err := h.SyncRoadmap("alpha", target); err == nil {
		t.Fatal("expected snapshot index failure")
	}
	saved, err := st.LoadRoadmapSnapshot("alpha")
	if err != nil || saved.ContentHash != "target" {
		t.Fatalf("missing canonical commit: %+v %v", saved, err)
	}
	if _, err := db.Exec(`DROP TRIGGER fail_snapshot_index`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error { t.Priority = "high"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatal(err)
	}
	fresh, err := New(&config.Config{}, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	result, err := fresh.SyncRoadmap("alpha", target)
	if err != nil || !result.NoOp {
		t.Fatalf("committed retry: %+v %v", result, err)
	}
	for _, read := range []func(string) (model.Ticket, []model.Comment, error){st.GetTicket, idx.GetTicket} {
		got, _, err := read(tk.ID)
		if err != nil || got.Body != "accepted" || got.Priority != "high" {
			t.Fatalf("committed recovery lost fields: %+v %v", got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(st.Root(), "alpha", "snapshots", "roadmap-recovery.json")); !os.IsNotExist(err) {
		t.Fatalf("recovery record not cleared: %v", err)
	}
}

func TestRoadmapSnapshotOnlyIndexFailureRecoversBeforeStaleHashNoOp(t *testing.T) {
	for _, reindex := range []bool{false, true} {
		t.Run(fmt.Sprintf("reindex=%v", reindex), func(t *testing.T) {
			h, st, idx := newTestRoadmapHub(t)
			original := model.RoadmapSnapshot{ContentHash: "original", Entries: []model.RoadmapEntry{{Title: "Original", DocPath: "docs/item.md"}}}
			if _, err := h.SyncRoadmap("alpha", original); err != nil {
				t.Fatal(err)
			}
			db, err := sql.Open("sqlite", filepath.Join(st.Root(), "flapboard.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(`CREATE TRIGGER fail_snapshot BEFORE INSERT ON snapshot_state WHEN NEW.kind = 'roadmap' BEGIN SELECT RAISE(FAIL, 'snapshot failure'); END`); err != nil {
				t.Fatal(err)
			}
			changed := model.RoadmapSnapshot{ContentHash: "changed", Entries: []model.RoadmapEntry{{Title: "Changed", DocPath: "docs/item.md"}}}
			if _, err := h.SyncRoadmap("alpha", changed); err == nil {
				t.Fatal("expected snapshot index failure")
			}
			canonical, err := st.LoadRoadmapSnapshot("alpha")
			if err != nil || canonical.ContentHash != "changed" {
				t.Fatalf("canonical snapshot: %+v %v", canonical, err)
			}
			// Recovery must retain its evidence when repairing the same index fails again.
			if _, err := h.SyncRoadmap("alpha", original); err == nil {
				t.Fatal("stale hash bypassed pending snapshot recovery")
			}
			if _, err := db.Exec(`DROP TRIGGER fail_snapshot`); err != nil {
				t.Fatal(err)
			}
			if reindex {
				if _, _, err := h.Reindex(); err != nil {
					t.Fatal(err)
				}
			}
			fresh, err := New(&config.Config{}, st, idx)
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err := fresh.SyncRoadmap("alpha", original); err != nil {
					t.Fatal(err)
				}
				canonical, err := st.LoadRoadmapSnapshot("alpha")
				if err != nil || canonical.ContentHash != "original" {
					t.Fatalf("successful sync left canonical snapshot stale: %+v %v", canonical, err)
				}
				if _, _, err := fresh.Reindex(); err != nil {
					t.Fatal(err)
				}
				hash, _, err := idx.GetSnapshotHash("alpha", "roadmap")
				if err != nil || hash != "original" {
					t.Fatalf("reindex resurrected rejected snapshot: %q %v", hash, err)
				}
			}
		})
	}
}

func TestRoadmapDuplicateCanonicalTicketRecoversIntermediateWriteAfterReindex(t *testing.T) {
	h, st, idx := newTestRoadmapHub(t)
	a := model.RoadmapEntry{Title: "Fast search", RoadmapPath: "docs/roadmap.md", Section: "Now", Body: "original", Priority: "normal"}
	sync := func(hash string, entries ...model.RoadmapEntry) {
		t.Helper()
		if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: hash, Entries: entries}); err != nil {
			t.Fatal(err)
		}
	}
	sync("a", a)
	assigned, _ := model.AssignRoadmapRepoKeys([]model.RoadmapEntry{a})
	tk, _, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{Project: "alpha", RepoKey: assigned[0].RepoKey})
	if err != nil {
		t.Fatal(err)
	}
	b := a
	b.Title = "Fast search indexing"
	sync("b", b)
	baseline, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(st.Root(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_second BEFORE INSERT ON tickets WHEN NEW.priority = 'high' BEGIN SELECT RAISE(FAIL, 'second write'); END`); err != nil {
		t.Fatal(err)
	}
	b.Priority = "low"
	a.Priority = "high"
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "both", Entries: []model.RoadmapEntry{b, a}}); err == nil {
		t.Fatal("expected second write index failure")
	}
	intermediate, _, err := idx.GetTicket(tk.ID)
	if err != nil || intermediate.Priority != "low" {
		t.Fatalf("first alias did not reconcile: %+v %v", intermediate, err)
	}
	// Recreate a crash after the second intent record, before its ticket write:
	// the index still holds the first canonical image, while the record holds both intents.
	if _, err := st.UpdateTicket(tk.ID, func(tk *model.Ticket) error {
		*tk = intermediate
		tk.Labels = []string{"independent"}
		tk.Context["independent"] = "keep"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TRIGGER fail_second`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, _, err := h.Reindex(); err != nil {
			t.Fatal(err)
		}
		fresh, err := New(&config.Config{}, st, idx)
		if err != nil {
			t.Fatal(err)
		}
		if err := fresh.recoverRoadmapSync("alpha"); err != nil {
			t.Fatal(err)
		}
		for _, read := range []func(string) (model.Ticket, []model.Comment, error){st.GetTicket, idx.GetTicket} {
			got, _, err := read(tk.ID)
			if err != nil || got.Priority != baseline.Priority || got.Title != baseline.Title || got.Body != baseline.Body || got.Context["suspected_new_key"] != baseline.Context["suspected_new_key"] || got.Context["independent"] != "keep" || len(got.Labels) != 1 {
				t.Fatalf("recovery lost baseline or independent edit: %+v %v", got, err)
			}
		}
	}
}

func TestRoadmapSidecarVisibilityResolution(t *testing.T) {
	t.Parallel()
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
	setRules := func(rules []model.DocVisibilityRule) {
		t.Helper()
		if _, err := st.UpdateProject("alpha", func(p *model.Project) error {
			p.Docs = &model.ProjectDocsConfig{Rules: rules}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	setRules([]model.DocVisibilityRule{
		{Pattern: "docs/roadmap.md", Visibility: model.VisibilityPublic, Audience: []string{"oss"}},
		{Pattern: "docs/guides/*.md", Visibility: model.VisibilityPublic},
		{Pattern: "docs/design/*.md", Visibility: model.VisibilityPeers, Audience: []string{"ops"}},
	})

	entries := []model.RoadmapEntry{
		{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Roadmap rule"},
		{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Guide doc", DocPath: "docs/guides/intro.md"},
		{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Unmatched", DocPath: "docs/unlisted.md"},
		{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Explicit private", DocPath: "docs/guides/secret.md", Visibility: model.VisibilityPrivate},
		{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Explicit peers keeps rule audience", DocPath: "docs/design/x.md", Visibility: "PEERS"},
		{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Explicit keeps own audience", DocPath: "docs/design/x.md", Visibility: "peers", AudienceTags: []string{"family"}},
	}
	res1, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: entries})
	if err != nil {
		t.Fatalf("SyncRoadmap: %v", err)
	}
	snap, err := st.LoadRoadmapSnapshot("alpha")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"Roadmap rule":                       model.VisibilityPublic,
		"Guide doc":                          model.VisibilityPublic,
		"Unmatched":                          model.VisibilityPrivate,
		"Explicit private":                   model.VisibilityPrivate,
		"Explicit peers keeps rule audience": model.VisibilityPeers,
		"Explicit keeps own audience":        model.VisibilityPeers,
	}
	wantAud := map[string]string{
		"Roadmap rule":                       "oss",
		"Explicit peers keeps rule audience": "ops",
		"Explicit keeps own audience":        "family",
	}
	for _, e := range snap.Entries {
		if e.Visibility != want[e.Title] {
			t.Errorf("roadmap %q visibility = %q, want %q", e.Title, e.Visibility, want[e.Title])
		}
		if w, ok := wantAud[e.Title]; ok && strings.Join(e.AudienceTags, ",") != w {
			t.Errorf("roadmap %q audience = %v, want [%s]", e.Title, e.AudienceTags, w)
		}
	}

	// A permissive sidecar rule must never widen an explicit private doc, and
	// rule audience is inherited even when the incoming visibility is explicit.
	docs, err := h.SyncDocs("alpha", model.DocsSnapshot{Docs: []model.DocEntry{
		{RepoPath: "docs/guides/intro.md", Title: "Intro"},
		{RepoPath: "docs/guides/locked.md", Title: "Locked", Visibility: model.VisibilityPrivate},
		{RepoPath: "docs/design/arch.md", Title: "Arch"},
		{RepoPath: "docs/unlisted.md", Title: "Unlisted"},
		{RepoPath: "docs/design/explicit.md", Title: "Explicit", Visibility: model.VisibilityPublic},
	}})
	if err != nil {
		t.Fatalf("SyncDocs: %v", err)
	}
	if docs.Count != 5 || docs.NoOp {
		t.Fatalf("docs result = %+v", docs)
	}
	dsnap, err := st.LoadDocsSnapshot("alpha")
	if err != nil {
		t.Fatal(err)
	}
	wantDocs := map[string]string{
		"docs/guides/intro.md":    model.VisibilityPublic,
		"docs/guides/locked.md":   model.VisibilityPrivate,
		"docs/design/arch.md":     model.VisibilityPeers,
		"docs/unlisted.md":        model.VisibilityPrivate,
		"docs/design/explicit.md": model.VisibilityPublic,
	}
	wantDocAud := map[string]string{
		"docs/design/arch.md":     "ops",
		"docs/design/explicit.md": "ops",
	}
	for _, d := range dsnap.Docs {
		if d.Visibility != wantDocs[d.RepoPath] {
			t.Errorf("doc %s visibility = %q, want %q", d.RepoPath, d.Visibility, wantDocs[d.RepoPath])
		}
		if w, ok := wantDocAud[d.RepoPath]; ok && strings.Join(d.AudienceTags, ",") != w {
			t.Errorf("doc %s audience = %v, want [%s]", d.RepoPath, d.AudienceTags, w)
		}
	}

	// Changing a project.yaml rule must change the server-computed content hash.
	setRules([]model.DocVisibilityRule{{Pattern: "docs/roadmap.md", Visibility: model.VisibilityPrivate}})
	res2, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	if res1.ContentHash == "" || res2.ContentHash == res1.ContentHash || res2.NoOp {
		t.Fatalf("hash did not change on sidecar rule change: %q -> %q (noop=%v)", res1.ContentHash, res2.ContentHash, res2.NoOp)
	}
}

// TestPublishCharterRefusalSentinels pins which sentinels each refusal wraps and that a refused
// publish writes nothing, while an identical republish is a no-op.
func TestPublishCharterRefusalSentinels(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)

	_, _, err := h.PublishCharter("alpha", PublishCharterInput{Title: "a\x00b", Body: "x"})
	if !errors.Is(err, ErrInvalidCharter) || !errors.Is(err, model.ErrCharterTitleNUL) {
		t.Fatalf("NUL title err = %v, want ErrInvalidCharter and ErrCharterTitleNUL", err)
	}
	_, _, err = h.PublishCharter("alpha", PublishCharterInput{Title: "a", Body: ""})
	if !errors.Is(err, ErrInvalidCharter) || errors.Is(err, model.ErrCharterTitleNUL) {
		t.Fatalf("empty body err = %v, want ErrInvalidCharter only", err)
	}
	if _, err := st.LoadCharter("alpha"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("refused publish wrote charter.json: %v", err)
	}

	first, noOp, err := h.PublishCharter("alpha", PublishCharterInput{Title: "a", Body: "b"})
	if err != nil || noOp {
		t.Fatalf("first publish = %v noOp=%v", err, noOp)
	}
	again, noOp, err := h.PublishCharter("alpha", PublishCharterInput{Title: "a", Body: "b", SourceRevision: "r2"})
	if err != nil || !noOp || again.PublishedAt != first.PublishedAt {
		t.Fatalf("republish noOp=%v err=%v, want stored charter no-op", noOp, err)
	}
}

// writeProjectSharing writes sharing.yaml for project directly, as the hub administrator would.
func writeProjectSharing(t *testing.T, st *store.MarkdownStore, project, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(st.Root(), project, store.SharingFileName), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

const provenanceSharing = `repositories: [acme/beta]
roadmap_source: acme/beta
roadmap_audiences:
  - name: partners
    principals: [hub:partner]
  - name: fast
    principals: [hub:fast]
    maintainer_updates: true
`

// TestSyncSourceCheckAppliesOnlyWithSourceRepo: a sync that sends source_repo must match the
// effective source and a refusal writes nothing; a legacy sync without source_repo is accepted.
func TestSyncSourceCheckAppliesOnlyWithSourceRepo(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", provenanceSharing)
	entry := []model.RoadmapEntry{{RepoKey: "k1", Title: "one"}}
	snapPath := filepath.Join(st.Root(), "beta", "snapshots", "roadmap.json")

	if _, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{Entries: entry, SourceRepo: "acme/beta"}); err != nil {
		t.Fatalf("matching source sync: %v", err)
	}
	before, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{"   ", "acme/other", "acme/beta/x"} {
		next := []model.RoadmapEntry{{RepoKey: "k2", Title: "two " + src}}
		_, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{Entries: next, SourceRepo: src})
		if !errors.Is(err, ErrRoadmapSourceMismatch) {
			t.Fatalf("source %q: err = %v, want ErrRoadmapSourceMismatch", src, err)
		}
		if after, _ := os.ReadFile(snapPath); !bytes.Equal(before, after) {
			t.Fatalf("refused sync %q changed roadmap.json", src)
		}
	}
	if _, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k3", Title: "legacy"}}}); err != nil {
		t.Fatalf("legacy sync without source_repo: %v", err)
	}

	// A project with no effective source refuses any source_repo, including whitespace.
	for _, src := range []string{"acme/alpha", "   "} {
		_, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: entry, SourceRepo: src})
		if !errors.Is(err, ErrRoadmapSourceMismatch) {
			t.Fatalf("alpha source %q: err = %v, want ErrRoadmapSourceMismatch", src, err)
		}
	}
}

// TestSyncRevisionOnlyChangeIsNoOp: identical entries with a new source_revision are a no-op and
// leave roadmap.json byte-identical, because the revision is excluded from the content hash.
func TestSyncRevisionOnlyChangeIsNoOp(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", provenanceSharing)
	snapPath := filepath.Join(st.Root(), "beta", "snapshots", "roadmap.json")
	entries := func() []model.RoadmapEntry {
		return []model.RoadmapEntry{{RepoKey: "k1", Title: "one"}}
	}
	if _, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{Entries: entries(), SourceRepo: "acme/beta", SourceRevision: "r1"}); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	before, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{Entries: entries(), SourceRepo: "acme/beta", SourceRevision: "r2"})
	if err != nil {
		t.Fatalf("revision-only sync: %v", err)
	}
	if !res.NoOp {
		t.Fatalf("revision-only sync NoOp = false, want true: %+v", res)
	}
	after, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("revision-only sync changed roadmap.json")
	}
}

// TestSyncLegacyWithInvalidRoadmapSourceAccepted: an invalid roadmap_source refuses source-bearing
// syncs only; a legacy sync is accepted as today.
func TestSyncLegacyWithInvalidRoadmapSourceAccepted(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "alpha", "roadmap_source: not-a-repo\n")
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "a", Title: "a"}}}); err != nil {
		t.Fatalf("legacy sync on invalid roadmap_source: %v", err)
	}
}

// TestPublishWithoutSharingIsNotFound: publishing with no sharing.yaml returns not-found, not a panic.
func TestPublishWithoutSharingIsNotFound(t *testing.T) {
	h, _, _ := newTestRoadmapHub(t)
	_, err := h.PublishAudienceVersion("alpha", "partners", model.RoadmapSnapshot{}, "human:admin")
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("publish without sharing: err = %v, want store.ErrNotFound", err)
	}
}

// TestEmptyAudienceVersionCanBeApproved: an empty publication hashes like any other and approves.
func TestEmptyAudienceVersionCanBeApproved(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", provenanceSharing)

	pending, err := h.PublishAudienceVersion("beta", "partners", model.RoadmapSnapshot{}, "human:admin")
	if err != nil {
		t.Fatalf("manual empty publish: %v", err)
	}
	if !pending.Pending || pending.ContentHash == "" {
		t.Fatalf("empty manual publish = %+v, want pending with a hash", pending)
	}
	if _, err := h.ApproveAudienceVersion("beta", "partners", pending.ContentHash, "human:admin"); err != nil {
		t.Fatalf("approve empty pending version: %v", err)
	}

	auto, err := h.PublishAudienceVersion("beta", "fast", model.RoadmapSnapshot{SourceRepo: "acme/beta"}, "human:admin")
	if err != nil {
		t.Fatalf("maintainer empty publish: %v", err)
	}
	if !auto.Approved || auto.ContentHash == "" {
		t.Fatalf("maintainer empty publish = %+v, want approved with a hash", auto)
	}
}

// TestVerificationKeepsPublicationHistory: verification never rewrites publication files, and a
// result for an approved hash other than the current one is stale.
func TestVerificationKeepsPublicationHistory(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", provenanceSharing)
	entries := func(title string) model.RoadmapSnapshot {
		return model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: title}}}
	}
	a, err := h.PublishAudienceVersion("beta", "partners", entries("A"), "human:admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ApproveAudienceVersion("beta", "partners", a.ContentHash, "human:admin"); err != nil {
		t.Fatal(err)
	}
	b, err := h.PublishAudienceVersion("beta", "partners", entries("B"), "human:other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ApproveAudienceVersion("beta", "partners", b.ContentHash, "human:admin"); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(st.Root(), "beta", "snapshots", "audiences", "partners")
	files := []string{"pending.json", "approved.json"}
	read := func() map[string][]byte {
		out := map[string][]byte{}
		for _, f := range files {
			data, err := os.ReadFile(filepath.Join(dir, f))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			out[f] = data
		}
		return out
	}
	before := read()

	if _, err := h.RecordRoadmapVerification("beta", "partners", a.ContentHash, model.VerificationVerified, ""); !errors.Is(err, store.ErrStaleVersion) {
		t.Fatalf("verify superseded hash: err = %v, want store.ErrStaleVersion", err)
	}
	if _, err := h.RecordRoadmapVerification("beta", "partners", b.ContentHash, model.VerificationVerified, "reason"); !errors.Is(err, ErrInvalidVerification) {
		t.Fatalf("verified with reason: err = %v, want ErrInvalidVerification", err)
	}
	rec, err := h.RecordRoadmapVerification("beta", "partners", b.ContentHash, model.VerificationFailed, "tests red")
	if err != nil || rec.Status != model.VerificationFailed {
		t.Fatalf("verify approved hash: rec=%+v err=%v", rec, err)
	}
	after := read()
	for _, f := range files {
		if !bytes.Equal(before[f], after[f]) {
			t.Fatalf("verification rewrote %s", f)
		}
	}
}

// TestSourceSyncCoalescesReviewCauses: source-changed syncs add one cause to an approved audience,
// and a publish clears the review record.
func TestSourceSyncCoalescesReviewCauses(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", provenanceSharing)
	pub, err := h.PublishAudienceVersion("beta", "partners", model.RoadmapSnapshot{}, "human:admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ApproveAudienceVersion("beta", "partners", pub.ContentHash, "human:admin"); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"one", "two"} {
		if _, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: title}}, SourceRepo: "acme/beta"}); err != nil {
			t.Fatalf("sync %s: %v", title, err)
		}
	}
	recs, err := st.LoadAudienceRecords("beta", "partners")
	if err != nil {
		t.Fatal(err)
	}
	if recs.Review == nil || len(recs.Review.Causes) != 1 || recs.Review.Causes[0] != model.ReviewCauseSourceChanged {
		t.Fatalf("review after two source syncs = %+v, want one source_changed cause", recs.Review)
	}
	if _, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: "three"}}}); err != nil {
		t.Fatal(err)
	}
	recs, _ = st.LoadAudienceRecords("beta", "partners")
	if recs.Review == nil || len(recs.Review.Causes) != 1 {
		t.Fatalf("legacy sync changed review = %+v, want the same single cause", recs.Review)
	}
	if _, err := h.PublishAudienceVersion("beta", "partners", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: "four"}}}, "human:admin"); err != nil {
		t.Fatal(err)
	}
	recs, _ = st.LoadAudienceRecords("beta", "partners")
	if recs.Review != nil {
		t.Fatalf("publish left review %+v", recs.Review)
	}
}

// TestRoadmapEntriesHashEmptyContract: empty entries hash to "" and non-empty entries to the
// snapshot hash.
func TestRoadmapEntriesHashEmptyContract(t *testing.T) {
	h, _, _ := newTestRoadmapHub(t)
	for _, entries := range [][]model.RoadmapEntry{nil, {}} {
		got, err := h.RoadmapEntriesHash(entries)
		if err != nil || got != "" {
			t.Fatalf("RoadmapEntriesHash(%v) = %q, %v; want \"\"", entries, got, err)
		}
	}
	entries := []model.RoadmapEntry{{RepoKey: "k", Title: "one"}}
	got, err := h.RoadmapEntriesHash(entries)
	want, _ := computeSnapshotHash(entries)
	if err != nil || got == "" || got != want {
		t.Fatalf("RoadmapEntriesHash(one) = %q, %v; want %q", got, err, want)
	}
}

// TestIdenticalPublishClearsReviewAndKeepsPublishedAt: an unchanged publish is a no-op that still
// clears review.json and reports the unchanged record's published_at.
func TestIdenticalPublishClearsReviewAndKeepsPublishedAt(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", provenanceSharing)
	first, err := h.PublishAudienceVersion("beta", "partners", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: "one"}}}, "human:admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.ApproveAudienceVersion("beta", "partners", first.ContentHash, "human:admin"); err != nil {
		t.Fatal(err)
	}
	// Re-publishing approved content leaves an identical pending version that the next identical
	// publish is a no-op against.
	repub, err := h.PublishAudienceVersion("beta", "partners", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: "one"}}}, "human:admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: "two"}}, SourceRepo: "acme/beta"}); err != nil {
		t.Fatal(err)
	}
	if recs, _ := st.LoadAudienceRecords("beta", "partners"); recs.Review == nil {
		t.Fatal("source sync queued no review")
	}
	time.Sleep(1100 * time.Millisecond)
	again, err := h.PublishAudienceVersion("beta", "partners", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: "one"}}}, "human:admin")
	if err != nil {
		t.Fatal(err)
	}
	if !again.NoOp || again.ContentHash != first.ContentHash {
		t.Fatalf("identical publish = %+v, want no-op with hash %s", again, first.ContentHash)
	}
	if !again.PublishedAt.Equal(repub.PublishedAt) {
		t.Fatalf("no-op published_at = %v, want unchanged %v", again.PublishedAt, repub.PublishedAt)
	}
	if recs, _ := st.LoadAudienceRecords("beta", "partners"); recs.Review != nil {
		t.Fatalf("identical publish left review %+v", recs.Review)
	}
}

// TestPublishConfiguredMalformedAudienceIsInvalid: a configured audience with a malformed name is
// audience_invalid, while an unconfigured name is not found.
func TestPublishConfiguredMalformedAudienceIsInvalid(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", "roadmap_audiences:\n  - name: Bad Name\n    principals: [hub:x]\n")
	snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: "t"}}}
	if _, err := h.PublishAudienceVersion("beta", "Bad Name", snap, "human:admin"); !errors.Is(err, ErrAudienceInvalid) {
		t.Fatalf("configured malformed audience: err = %v, want ErrAudienceInvalid", err)
	}
	if _, err := h.PublishAudienceVersion("beta", "unknown", snap, "human:admin"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unconfigured audience: err = %v, want store.ErrNotFound", err)
	}
}

// TestRoadmapFulfillmentPublishesDependentEvents checks that a materialized roadmap blocker moving to
// resolved publishes an enriched status_changed and exactly one all_dependencies_resolved on its
// dependent, and that vanishing back to needs_info publishes dependency_unfulfilled without touching
// the dependent's own status.
func TestRoadmapFulfillmentPublishesDependentEvents(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{Title: "Target", DocPath: "docs/target.md", Status: "open"},
		{Title: "Blocker", DocPath: "docs/blocker.md", Status: "open"},
	}}); err != nil {
		t.Fatal(err)
	}
	dep, err := h.UpdateTicket("alpha:docs/target.md", UpdateTicketInput{Actor: "test", AddDependsOn: []string{"docs/blocker.md"}})
	if err != nil {
		t.Fatal(err)
	}
	blocker, err := idx.GetRoadmapTicketBySourceRef("alpha", "docs/blocker.md")
	if err != nil {
		t.Fatal(err)
	}
	depStatus := dep.Status

	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{Title: "Target", DocPath: "docs/target.md", Status: "open"},
		{Title: "Blocker", DocPath: "docs/blocker.md", Status: "resolved"},
	}}); err != nil {
		t.Fatal(err)
	}
	var sawStatus bool
	for _, ev := range depEvents(t, idx, blocker.ID) {
		if ev.Type == "ticket.status_changed" && ev.Payload["to"] == "resolved" {
			sawStatus = true
			if ev.Payload["fulfillment"] == nil || ev.Payload["previous_fulfillment"] == nil || ev.Payload["transitions"] == nil {
				t.Fatalf("roadmap status_changed not enriched: %+v", ev.Payload)
			}
		}
	}
	if !sawStatus {
		t.Fatalf("roadmap resolve published no enriched status_changed")
	}
	var fulfilled int
	for _, ev := range depEvents(t, idx, dep.ID) {
		if ev.Type == "ticket.all_dependencies_resolved" && ev.Payload["blocker_id"] == blocker.ID {
			fulfilled++
			if ev.Payload["all_resolved"] != true {
				t.Fatalf("all_dependencies_resolved all_resolved = %v", ev.Payload["all_resolved"])
			}
		}
	}
	if fulfilled != 1 {
		t.Fatalf("want exactly one all_dependencies_resolved on dependent, got %d", fulfilled)
	}
	after, _, err := h.GetTicket(dep.ID, "")
	if err != nil || after.Status != depStatus {
		t.Fatalf("dependent status changed: before=%q after=%+v, %v", depStatus, after, err)
	}

	// Vanishing the blocker entry reopens it to needs_info: dependents see dependency_unfulfilled.
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{Title: "Target", DocPath: "docs/target.md", Status: "open"},
	}}); err != nil {
		t.Fatal(err)
	}
	var unfulfilled int
	for _, ev := range depEvents(t, idx, dep.ID) {
		if ev.Type == "ticket.dependency_unfulfilled" && ev.Payload["blocker_id"] == blocker.ID {
			unfulfilled++
		}
	}
	if unfulfilled != 1 {
		t.Fatalf("want exactly one dependency_unfulfilled after vanish, got %d", unfulfilled)
	}
}

// publicRoadmapSharing returns sharing.yaml that opts into public_roadmap, optionally with
// checkout-free retrieval and an explicit ref.
func publicRoadmapSharing(retrieve bool, ref string) string {
	s := "repositories: [acme/beta]\nroadmap_source: acme/beta\npublic_roadmap:\n  enabled: true\n"
	if retrieve {
		s += "  retrieve: true\n"
	}
	if ref != "" {
		s += "  ref: " + ref + "\n"
	}
	return s
}

func provenanceSnapshot(title string) model.RoadmapSnapshot {
	return model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: title}}}
}

// TestRoadmapProvenanceExternalSyncForcesPublicRetrievedFalse: an HTTP-style sync can never claim
// public retrieval, and it leaves roadmap.verification.json untouched.
func TestRoadmapProvenanceExternalSyncForcesPublicRetrievedFalse(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", publicRoadmapSharing(false, ""))
	if _, err := h.SyncRoadmap("beta", provenanceSnapshot("one")); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSourceVerification("beta", model.RoadmapVerificationRecord{Status: model.VerificationFailed, ContentHash: "x", Reason: "kept"}); err != nil {
		t.Fatal(err)
	}
	verPath := filepath.Join(st.Root(), "beta", "snapshots", "roadmap.verification.json")
	before, err := os.ReadFile(verPath)
	if err != nil {
		t.Fatal(err)
	}

	spoof := provenanceSnapshot("one")
	spoof.PublicRetrieved = true
	if _, err := h.SyncRoadmap("beta", spoof); err != nil {
		t.Fatal(err)
	}
	changed := provenanceSnapshot("two")
	changed.PublicRetrieved = true
	if _, err := h.SyncRoadmap("beta", changed); err != nil {
		t.Fatal(err)
	}
	snap, err := st.LoadRoadmapSnapshot("beta")
	if err != nil {
		t.Fatal(err)
	}
	if snap.PublicRetrieved {
		t.Fatal("external sync persisted PublicRetrieved = true")
	}
	after, err := os.ReadFile(verPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("external sync changed roadmap.verification.json")
	}
}

// TestRoadmapProvenancePublicSameHashUpgradesOnce: the first same-hash public sync upgrades the
// provenance flag once, keeping SyncedAt; a repeat is a no-op that rewrites nothing.
func TestRoadmapProvenancePublicSameHashUpgradesOnce(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", publicRoadmapSharing(false, ""))
	if _, err := h.SyncRoadmap("beta", provenanceSnapshot("one")); err != nil {
		t.Fatal(err)
	}
	first, err := st.LoadRoadmapSnapshot("beta")
	if err != nil {
		t.Fatal(err)
	}
	snapPath := filepath.Join(st.Root(), "beta", "snapshots", "roadmap.json")

	res, err := h.syncRoadmap("beta", provenanceSnapshot("one"), true)
	if err != nil || !res.NoOp {
		t.Fatalf("first public same-hash sync: res=%+v err=%v, want NoOp", res, err)
	}
	upgraded, err := st.LoadRoadmapSnapshot("beta")
	if err != nil {
		t.Fatal(err)
	}
	if !upgraded.PublicRetrieved || upgraded.ContentHash != first.ContentHash || !upgraded.SyncedAt.Equal(first.SyncedAt) {
		t.Fatalf("upgrade = %+v, want PublicRetrieved with hash and SyncedAt preserved", upgraded)
	}
	bytesOnce, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}

	res, err = h.syncRoadmap("beta", provenanceSnapshot("one"), true)
	if err != nil || !res.NoOp {
		t.Fatalf("repeat public sync: res=%+v err=%v, want NoOp", res, err)
	}
	bytesTwice, err := os.ReadFile(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytesOnce, bytesTwice) {
		t.Fatal("repeat public sync rewrote an already-retrieved snapshot")
	}
}

// TestRoadmapProvenanceVerifiedRefusedWhenRetrieveEnabled: with checkout-free retrieval on, the
// operator cannot mark the source verified by hand, but may still record failed to revoke it.
func TestRoadmapProvenanceVerifiedRefusedWhenRetrieveEnabled(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", publicRoadmapSharing(true, "main"))
	if _, err := h.SyncRoadmap("beta", provenanceSnapshot("one")); err != nil {
		t.Fatal(err)
	}
	snap, err := st.LoadRoadmapSnapshot("beta")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.RecordRoadmapVerification("beta", "", snap.ContentHash, model.VerificationVerified, ""); !errors.Is(err, ErrInvalidVerification) {
		t.Fatalf("manual verified with retrieve: err = %v, want ErrInvalidVerification", err)
	}
	rec, err := h.RecordRoadmapVerification("beta", "", snap.ContentHash, model.VerificationFailed, "revoked")
	if err != nil || rec.Status != model.VerificationFailed || !rec.PublicManaged {
		t.Fatalf("manual failed with retrieve: rec=%+v err=%v", rec, err)
	}
}

// TestRoadmapProvenanceVerificationBindsHashAndTuple: a source verification binds the current
// snapshot hash and the configured (source, path, ref) tuple, and a stale caller hash is refused.
func TestRoadmapProvenanceVerificationBindsHashAndTuple(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", publicRoadmapSharing(false, "release"))
	if _, err := h.SyncRoadmap("beta", provenanceSnapshot("one")); err != nil {
		t.Fatal(err)
	}
	snap, err := st.LoadRoadmapSnapshot("beta")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.RecordRoadmapVerification("beta", "", "sha256:stale", model.VerificationVerified, ""); !errors.Is(err, store.ErrStaleVersion) {
		t.Fatalf("stale hash: err = %v, want store.ErrStaleVersion", err)
	}
	rec, err := h.RecordRoadmapVerification("beta", "", "", model.VerificationVerified, "")
	if err != nil {
		t.Fatal(err)
	}
	if rec.ContentHash != snap.ContentHash || rec.SourceRepo != "acme/beta" || rec.SourcePath != "docs/roadmap.md" || rec.SourceRef != "release" || !rec.PublicManaged {
		t.Fatalf("bound record = %+v", rec)
	}
	loaded, err := st.LoadSourceVerification("beta")
	if err != nil || loaded == nil || loaded.ContentHash != snap.ContentHash || loaded.SourceRef != "release" {
		t.Fatalf("persisted record = %+v err=%v", loaded, err)
	}
}

// verifyBeta syncs one snapshot to beta and records it verified against the current hash.
func verifyBeta(t *testing.T, h *Hub, st *store.MarkdownStore, sharing string) {
	t.Helper()
	writeProjectSharing(t, st, "beta", sharing)
	if _, err := h.SyncRoadmap("beta", provenanceSnapshot("one")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RecordRoadmapVerification("beta", "", "", model.VerificationVerified, ""); err != nil {
		t.Fatal(err)
	}
}

// TestPublicRoadmapStateVerifiedBindsCurrentSnapshot: Verified holds only for the snapshot that was
// verified; a new snapshot hash withdraws it and marks the record superseded.
func TestPublicRoadmapStateVerifiedBindsCurrentSnapshot(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	verifyBeta(t, h, st, publicRoadmapSharing(false, "release"))
	state := h.PublicRoadmapState("beta")
	if !state.Verified || state.Withdrawn || state.RawSuperseded || state.Effective == nil || state.Effective.Status != model.VerificationVerified {
		t.Fatalf("verified state = %+v", state)
	}
	if _, err := h.SyncRoadmap("beta", provenanceSnapshot("two")); err != nil {
		t.Fatal(err)
	}
	state = h.PublicRoadmapState("beta")
	if state.Verified || !state.Withdrawn || !state.RawSuperseded || state.Effective == nil || state.Effective.Status != "unverified" {
		t.Fatalf("drifted snapshot state = %+v", state)
	}
}

// TestPublicRoadmapStateTupleDriftWithdraws: changing the configured ref withdraws a verification
// bound to the old tuple.
func TestPublicRoadmapStateTupleDriftWithdraws(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	verifyBeta(t, h, st, publicRoadmapSharing(false, "release"))
	writeProjectSharing(t, st, "beta", publicRoadmapSharing(false, "other"))
	if state := h.PublicRoadmapState("beta"); state.Verified || !state.Withdrawn {
		t.Fatalf("ref drift state = %+v, want withdrawn", state)
	}
}

// TestPublicRoadmapStateOptOutWithdraws: opting out withdraws the public roadmap even though the
// verification record still matches the snapshot.
func TestPublicRoadmapStateOptOutWithdraws(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	verifyBeta(t, h, st, publicRoadmapSharing(false, "release"))
	writeProjectSharing(t, st, "beta", "repositories: [acme/beta]\nroadmap_source: acme/beta\npublic_roadmap:\n  enabled: false\n")
	state := h.PublicRoadmapState("beta")
	if state.Verified || !state.Withdrawn || !state.Configured || state.Enabled {
		t.Fatalf("opt-out state = %+v, want withdrawn", state)
	}
}

// TestPublicRoadmapStateFailedAndUnreadableWithdraw: a failed record and an unreadable record both
// withdraw the roadmap fail-closed.
func TestPublicRoadmapStateFailedAndUnreadableWithdraw(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	verifyBeta(t, h, st, publicRoadmapSharing(false, "release"))
	if _, err := h.RecordRoadmapVerification("beta", "", "", model.VerificationFailed, "tests red"); err != nil {
		t.Fatal(err)
	}
	state := h.PublicRoadmapState("beta")
	if state.Verified || !state.Withdrawn || state.Effective == nil || state.Effective.Status != model.VerificationFailed {
		t.Fatalf("failed state = %+v", state)
	}

	verPath := filepath.Join(st.Root(), "beta", "snapshots", "roadmap.verification.json")
	if err := os.WriteFile(verPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	state = h.PublicRoadmapState("beta")
	if state.Verified || !state.Withdrawn || state.Effective == nil || state.Effective.Reason != "verification record unreadable" {
		t.Fatalf("unreadable state = %+v", state)
	}
}

// TestPublicRoadmapStateLegacyUnaffected: projects that never opted in are never withdrawn and
// expose no effective public verification.
func TestPublicRoadmapStateLegacyUnaffected(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	if state := h.PublicRoadmapState("alpha"); state.Withdrawn || state.Verified || state.Effective != nil {
		t.Fatalf("project without sharing = %+v", state)
	}
	writeProjectSharing(t, st, "beta", "repositories: [acme/beta]\nroadmap_source: acme/beta\n")
	if _, err := h.SyncRoadmap("beta", provenanceSnapshot("one")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.RecordRoadmapVerification("beta", "", "", model.VerificationVerified, ""); err != nil {
		t.Fatal(err)
	}
	if state := h.PublicRoadmapState("beta"); state.Withdrawn || state.Verified || state.Effective != nil {
		t.Fatalf("legacy verified project = %+v", state)
	}
}

// TestPublicRoadmapStateRetrieveRequiresProvenance: with retrieve enabled, Verified also needs a
// public-retrieved snapshot and the revision and URL recorded by retrieval.
func TestPublicRoadmapStateRetrieveRequiresProvenance(t *testing.T) {
	h, st, _ := newTestRoadmapHub(t)
	writeProjectSharing(t, st, "beta", publicRoadmapSharing(true, "release"))
	if _, err := h.SyncRoadmap("beta", provenanceSnapshot("one")); err != nil {
		t.Fatal(err)
	}
	snap, err := st.LoadRoadmapSnapshot("beta")
	if err != nil {
		t.Fatal(err)
	}
	rec := model.RoadmapVerificationRecord{
		Status: model.VerificationVerified, ContentHash: snap.ContentHash,
		SourceRepo: "acme/beta", SourcePath: "docs/roadmap.md", SourceRef: "release",
		SourceRevision: "r1", SourceURL: "https://github.com/acme/beta/blob/release/docs/roadmap.md",
	}
	if err := st.SaveSourceVerification("beta", rec); err != nil {
		t.Fatal(err)
	}
	if state := h.PublicRoadmapState("beta"); state.Verified || !state.Withdrawn {
		t.Fatalf("ordinary push with retrieve = %+v, want not verified", state)
	}

	snap.PublicRetrieved = true
	if _, err := h.syncRoadmap("beta", snap, true); err != nil {
		t.Fatal(err)
	}
	if state := h.PublicRoadmapState("beta"); !state.Verified || state.Withdrawn || !state.RetrieveEnabled || !state.PublicRetrieved {
		t.Fatalf("retrieved with provenance = %+v, want verified", state)
	}

	rec.SourceRevision = ""
	if err := st.SaveSourceVerification("beta", rec); err != nil {
		t.Fatal(err)
	}
	if state := h.PublicRoadmapState("beta"); state.Verified {
		t.Fatalf("missing revision = %+v, want not verified", state)
	}
}

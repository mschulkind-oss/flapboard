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

func newRoadmapTestHub(t *testing.T) *Hub {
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
	return h
}

func roadmapKeyFor(t *testing.T, e model.RoadmapEntry) string {
	t.Helper()
	out, _ := model.AssignRoadmapRepoKeys([]model.RoadmapEntry{e})
	return out[0].RepoKey
}

func countRoadmapTickets(t *testing.T, h *Hub) int {
	t.Helper()
	tickets, err := h.Index().ListTickets(index.ListFilter{Projects: []string{"alpha"}, Kinds: []string{model.KindRoadmap}})
	if err != nil {
		t.Fatal(err)
	}
	return len(tickets)
}

func TestLazyMaterializeOnceAndBindsSourceRef(t *testing.T) {
	h := newRoadmapTestHub(t)
	entry := model.RoadmapEntry{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship sync", DocPath: "docs/design/sync.md", Visibility: model.VisibilityPublic}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h1", Entries: []model.RoadmapEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	if n := countRoadmapTickets(t, h); n != 0 {
		t.Fatalf("sync must not materialize; got %d roadmap tickets", n)
	}
	key := roadmapKeyFor(t, entry)

	t1, created, err := h.MaterializeRoadmapEntry("alpha", key, "agent-1")
	if err != nil {
		t.Fatalf("first materialize: %v", err)
	}
	if !created || t1.Kind != model.KindRoadmap || t1.SourceRef != key {
		t.Fatalf("first materialize ticket = %+v created=%v", t1, created)
	}
	t2, created2, err := h.MaterializeRoadmapEntry("alpha", key, "agent-2")
	if err != nil || created2 || t2.ID != t1.ID {
		t.Fatalf("second materialize = %+v created=%v err=%v; want reuse of %s", t2, created2, err, t1.ID)
	}

	// comment and depends_on resolve the repo key through the same path.
	ref := "roadmap:alpha:" + key
	if _, _, _, err := h.AddComment(ref, AddCommentInput{Body: "hello", Actor: "agent-3"}); err != nil {
		t.Fatalf("comment on repo key: %v", err)
	}
	if n := countRoadmapTickets(t, h); n != 1 {
		t.Fatalf("want exactly one roadmap ticket, got %d", n)
	}
}

func TestSyncRoadmapPropagatesUpdatesToMaterializedTicket(t *testing.T) {
	h := newRoadmapTestHub(t)
	entry := model.RoadmapEntry{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship sync", Priority: "normal", Status: "open"}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h1", Entries: []model.RoadmapEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	key := roadmapKeyFor(t, entry)
	tk, _, err := h.MaterializeRoadmapEntry("alpha", key, "agent-1")
	if err != nil {
		t.Fatal(err)
	}
	entry.Priority = "high"
	entry.Status = "in_progress"
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h2", Entries: []model.RoadmapEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	got, _, err := h.Index().GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Priority != "high" || got.Status != "in_progress" {
		t.Fatalf("materialized ticket not updated: priority=%q status=%q", got.Priority, got.Status)
	}
	evs, err := h.Index().EventsSince(0, index.EventFilter{Types: []string{"ticket.status_changed"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) == 0 {
		t.Fatal("want ticket.status_changed event after sync")
	}
}

func TestVanishedKeyMovesToNeedsInfoAndWakes(t *testing.T) {
	h := newRoadmapTestHub(t)
	entry := model.RoadmapEntry{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship sync", DocPath: "docs/design/sync.md"}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h1", Entries: []model.RoadmapEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	key := roadmapKeyFor(t, entry)
	tk, _, err := h.MaterializeRoadmapEntry("alpha", key, "agent-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h2", Entries: nil}); err != nil {
		t.Fatal(err)
	}
	got, _, err := h.Index().GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "needs_info" {
		t.Fatalf("vanished key status = %q, want needs_info", got.Status)
	}
	evs, err := h.Index().EventsSince(0, index.EventFilter{Types: []string{EventRoadmapKeyVanished}})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].TicketID != tk.ID {
		t.Fatalf("want one %s wake event for %s, got %+v", EventRoadmapKeyVanished, tk.ID, evs)
	}
}

func TestSuspectedRenameEmitsRebindEvent(t *testing.T) {
	h := newRoadmapTestHub(t)
	entry := model.RoadmapEntry{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship sync rollout"}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h1", Entries: []model.RoadmapEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	key := roadmapKeyFor(t, entry)
	tk, _, err := h.MaterializeRoadmapEntry("alpha", key, "agent-1")
	if err != nil {
		t.Fatal(err)
	}
	renamed := model.RoadmapEntry{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship sync rollout now"}
	res, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h2", Entries: []model.RoadmapEntry{renamed}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diff.SuspectedRenames) != 1 {
		t.Fatalf("want one suspected rename, got %+v", res.Diff)
	}
	got, _, err := h.Index().GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status == "needs_info" {
		t.Fatal("suspected rename must not move ticket to needs_info")
	}
	evs, err := h.Index().EventsSince(0, index.EventFilter{Types: []string{EventRoadmapRebindSuspected}})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].TicketID != tk.ID {
		t.Fatalf("want one %s event for %s, got %+v", EventRoadmapRebindSuspected, tk.ID, evs)
	}
}

func TestLazyMaterializeViaWatchAndDependsOnReusesTicket(t *testing.T) {
	h := newRoadmapTestHub(t)
	entry := model.RoadmapEntry{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship lazy", Priority: "normal", Status: "open"}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h1", Entries: []model.RoadmapEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	key := roadmapKeyFor(t, entry)
	ref := "roadmap:alpha:" + key

	// watch (UpdateTicket AddWatchers) on an unmaterialized key creates exactly one ticket.
	tk, err := h.UpdateTicket(ref, UpdateTicketInput{Actor: "agent-1", AddWatchers: []string{"agent-2"}})
	if err != nil {
		t.Fatalf("watch on repo key: %v", err)
	}
	if tk.Kind != model.KindRoadmap || tk.SourceRef != key {
		t.Fatalf("watch materialized %+v", tk)
	}
	if n := countRoadmapTickets(t, h); n != 1 {
		t.Fatalf("want 1 roadmap ticket after watch, got %d", n)
	}
	got, err := h.Index().GetRoadmapEntry("alpha", key)
	if err != nil {
		t.Fatal(err)
	}
	if got.MaterializedTicket != tk.ID {
		t.Fatalf("roadmap entry materialized_ticket_id = %q, want %q", got.MaterializedTicket, tk.ID)
	}

	// depends_on the same repo key reuses the materialized ticket.
	other, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "task", Title: "Depends", Actor: "agent-3"})
	if err != nil {
		t.Fatal(err)
	}
	dep, err := h.UpdateTicket(other.ID, UpdateTicketInput{Actor: "agent-3", AddDependsOn: []string{ref}})
	if err != nil {
		t.Fatalf("depends_on repo key: %v", err)
	}
	if len(dep.DependsOn) != 1 || dep.DependsOn[0] != tk.ID {
		t.Fatalf("depends_on = %v, want [%s]", dep.DependsOn, tk.ID)
	}
	if n := countRoadmapTickets(t, h); n != 1 {
		t.Fatalf("want 1 roadmap ticket after depends_on, got %d", n)
	}
}

func TestLazyMaterializeFirstCommentAndRejectedRequestsLeaveNoTicket(t *testing.T) {
	h := newRoadmapTestHub(t)
	entry := model.RoadmapEntry{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship reject"}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h1", Entries: []model.RoadmapEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	key := roadmapKeyFor(t, entry)
	ref := "roadmap:alpha:" + key

	// Out-of-scope, empty body, and invalid visibility are rejected before any materialization.
	if _, _, _, err := h.AddComment(ref, AddCommentInput{Body: "x", Actor: "a", ScopeProject: "beta"}); err == nil {
		t.Fatal("out-of-scope comment must fail")
	}
	if _, _, _, err := h.AddComment(ref, AddCommentInput{Body: " ", Actor: "a"}); err == nil {
		t.Fatal("empty comment must fail")
	}
	if _, _, _, err := h.AddComment(ref, AddCommentInput{Body: "x", Actor: "a", Visibility: "bogus"}); err == nil {
		t.Fatal("invalid visibility must fail")
	}
	if _, err := h.UpdateTicket(ref, UpdateTicketInput{Actor: "a", ScopeProject: "beta", AddWatchers: []string{"b"}}); err == nil {
		t.Fatal("out-of-scope watch must fail")
	}
	if _, err := h.UpdateTicket(ref, UpdateTicketInput{Actor: "a", Priority: ptrString("bogus")}); err == nil {
		t.Fatal("invalid priority must fail")
	}
	if _, err := h.UpdateTicket(ref, UpdateTicketInput{Actor: "a", AddDependsOn: []string{"roadmap:alpha:" + key}}); err == nil {
		t.Fatal("self depends_on must fail")
	}
	if _, err := h.UpdateTicket(ref, UpdateTicketInput{Actor: "a", ScopeProject: "beta", AddDependsOn: []string{ref}}); err == nil {
		t.Fatal("out-of-scope depends_on materialization must fail")
	}
	if n := countRoadmapTickets(t, h); n != 0 {
		t.Fatalf("rejected requests materialized %d tickets", n)
	}

	// First valid comment materializes exactly once and is reused by the next one.
	tk, _, _, err := h.AddComment(ref, AddCommentInput{Body: "hello", Actor: "a"})
	if err != nil {
		t.Fatalf("first comment: %v", err)
	}
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "again", Actor: "a"}); err != nil {
		t.Fatal(err)
	}
	if n := countRoadmapTickets(t, h); n != 1 {
		t.Fatalf("want 1 roadmap ticket, got %d", n)
	}
}

func ptrString(s string) *string { return &s }

func TestSuspectedRenameFlagsNeedsRebind(t *testing.T) {
	h := newRoadmapTestHub(t)
	entry := model.RoadmapEntry{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship sync rollout"}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h1", Entries: []model.RoadmapEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.MaterializeRoadmapEntry("alpha", roadmapKeyFor(t, entry), "agent-1"); err != nil {
		t.Fatal(err)
	}
	renamed := model.RoadmapEntry{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship sync rollout now"}
	res, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h2", Entries: []model.RoadmapEntry{renamed}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Diff.SuspectedRenames) != 1 {
		t.Fatalf("want one suspected rename, got %+v", res.Diff)
	}
	got, err := h.Index().GetRoadmapEntry("alpha", res.Diff.SuspectedRenames[0].NewKey)
	if err != nil {
		t.Fatal(err)
	}
	if !got.NeedsRebind {
		t.Fatal("suspected rename must persist needs_rebind on the new key")
	}
}

func TestDependsOnFirstInteractionMaterializesOnceAndRejectsLeaveNoTicket(t *testing.T) {
	h := newRoadmapTestHub(t)
	entry := model.RoadmapEntry{RoadmapPath: "docs/roadmap.md", Section: "Now", Title: "Ship deps"}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{ContentHash: "h1", Entries: []model.RoadmapEntry{entry}}); err != nil {
		t.Fatal(err)
	}
	ref := "roadmap:alpha:" + roadmapKeyFor(t, entry)

	// Rejected dependency lists must not materialize the entry: out-of-scope, and a bogus second ref.
	if _, err := h.UpdateTicket(ref, UpdateTicketInput{Actor: "a", ScopeProject: "beta", AddDependsOn: []string{"roadmap:alpha:nope"}}); err == nil {
		t.Fatal("out-of-scope update must fail")
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Title: "x", Actor: "a", DependsOn: []string{ref, "roadmap:alpha:nope"}}); err == nil {
		t.Fatal("missing second dependency must fail")
	}
	if n := countRoadmapTickets(t, h); n != 0 {
		t.Fatalf("rejected dependency lists materialized %d roadmap tickets", n)
	}

	// First successful depends_on on CreateTicket materializes exactly once and links it.
	dep, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Title: "needs roadmap", Actor: "a", DependsOn: []string{ref}})
	if err != nil {
		t.Fatalf("create with roadmap dependency: %v", err)
	}
	if n := countRoadmapTickets(t, h); n != 1 {
		t.Fatalf("want one roadmap ticket after depends_on, got %d", n)
	}
	// UpdateTicket with the same ref reuses the materialized ticket and rejects self/scope violations without writes.
	if _, err := h.UpdateTicket(dep.ID, UpdateTicketInput{Actor: "a", ScopeProject: "beta", AddDependsOn: []string{ref}}); err == nil {
		t.Fatal("out-of-scope add_depends_on must fail")
	}
	if _, err := h.UpdateTicket(dep.ID, UpdateTicketInput{Actor: "a", AddDependsOn: []string{ref}}); err != nil {
		t.Fatalf("reuse via add_depends_on: %v", err)
	}
	if n := countRoadmapTickets(t, h); n != 1 {
		t.Fatalf("want still one roadmap ticket, got %d", n)
	}
}

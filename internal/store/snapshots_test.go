package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestSnapshotStoreRoundTripAndEmpty(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}

	if _, err := st.LoadRoadmapSnapshot("alpha"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LoadRoadmapSnapshot missing = %v, want ErrNotFound", err)
	}
	if _, err := st.LoadDocsSnapshot("alpha"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LoadDocsSnapshot missing = %v, want ErrNotFound", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	rsnap := model.RoadmapSnapshot{
		Project:     "alpha",
		ContentHash: "sha256:abc",
		SyncedAt:    now,
		Entries: []model.RoadmapEntry{
			{
				RepoKey:    "docs/design/foo.md",
				Title:      "Foo design",
				DocPath:    "docs/design/foo.md",
				Visibility: model.VisibilityPublic,
			},
		},
	}
	if err := st.SaveRoadmapSnapshot("alpha", rsnap); err != nil {
		t.Fatalf("SaveRoadmapSnapshot: %v", err)
	}

	// Verify canonical location under <store>/<project>/snapshots/
	if _, err := os.Stat(filepath.Join(dir, "alpha", "snapshots", "roadmap.json")); err != nil {
		t.Fatalf("expected canonical roadmap.json: %v", err)
	}

	gotR, err := st.LoadRoadmapSnapshot("alpha")
	if err != nil {
		t.Fatalf("LoadRoadmapSnapshot: %v", err)
	}
	if gotR.ContentHash != "sha256:abc" || len(gotR.Entries) != 1 || gotR.Entries[0].RepoKey != "docs/design/foo.md" {
		t.Fatalf("LoadRoadmapSnapshot = %+v", gotR)
	}

	// Empty snapshot round-trip clears entries cleanly.
	emptyR := model.RoadmapSnapshot{Project: "alpha", ContentHash: "sha256:empty", SyncedAt: now}
	if err := st.SaveRoadmapSnapshot("alpha", emptyR); err != nil {
		t.Fatalf("SaveRoadmapSnapshot empty: %v", err)
	}
	gotEmpty, err := st.LoadRoadmapSnapshot("alpha")
	if err != nil || len(gotEmpty.Entries) != 0 || gotEmpty.ContentHash != "sha256:empty" {
		t.Fatalf("LoadRoadmapSnapshot empty = %+v err=%v", gotEmpty, err)
	}

	// Docs snapshot round-trip.
	dsnap := model.DocsSnapshot{
		Project:     "alpha",
		ContentHash: "sha256:docs1",
		SyncedAt:    now,
		Docs: []model.DocEntry{
			{RepoPath: "docs/guides/start.md", Title: "Start", Visibility: model.VisibilityPeers},
		},
	}
	if err := st.SaveDocsSnapshot("alpha", dsnap); err != nil {
		t.Fatalf("SaveDocsSnapshot: %v", err)
	}
	gotD, err := st.LoadDocsSnapshot("alpha")
	if err != nil || len(gotD.Docs) != 1 || gotD.Docs[0].RepoPath != "docs/guides/start.md" {
		t.Fatalf("LoadDocsSnapshot = %+v err=%v", gotD, err)
	}
}

func TestSnapshotStoreSizeCap(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}

	oversized := strings.Repeat("x", model.MaxSnapshotBytes+1)
	rsnap := model.RoadmapSnapshot{
		Project: "alpha",
		Entries: []model.RoadmapEntry{
			{RepoKey: "docs/roadmap.md#now/big", Title: oversized},
		},
	}
	if err := st.SaveRoadmapSnapshot("alpha", rsnap); !errors.Is(err, ErrSnapshotTooLarge) {
		t.Fatalf("SaveRoadmapSnapshot oversized = %v, want ErrSnapshotTooLarge", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "alpha", "snapshots", "roadmap.json")); !os.IsNotExist(err) {
		t.Fatalf("roadmap.json should not exist after ErrSnapshotTooLarge, stat err = %v", err)
	}

	dsnap := model.DocsSnapshot{
		Project: "alpha",
		Docs: []model.DocEntry{
			{RepoPath: "docs/big.md", Title: "Big", Body: oversized},
		},
	}
	if err := st.SaveDocsSnapshot("alpha", dsnap); !errors.Is(err, ErrSnapshotTooLarge) {
		t.Fatalf("SaveDocsSnapshot oversized = %v, want ErrSnapshotTooLarge", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "alpha", "snapshots", "docs.json")); !os.IsNotExist(err) {
		t.Fatalf("docs.json should not exist after ErrSnapshotTooLarge, stat err = %v", err)
	}
}

func TestSnapshotStoreAdoptedProjectChecks(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, project := range []string{"unadopted", model.InboxProject} {
		if err := st.SaveRoadmapSnapshot(project, model.RoadmapSnapshot{}); !errors.Is(err, ErrProjectNotAdopted) {
			t.Errorf("SaveRoadmapSnapshot(%q) = %v, want ErrProjectNotAdopted", project, err)
		}
		if _, err := st.LoadRoadmapSnapshot(project); !errors.Is(err, ErrProjectNotAdopted) {
			t.Errorf("LoadRoadmapSnapshot(%q) = %v, want ErrProjectNotAdopted", project, err)
		}
		if err := st.SaveDocsSnapshot(project, model.DocsSnapshot{}); !errors.Is(err, ErrProjectNotAdopted) {
			t.Errorf("SaveDocsSnapshot(%q) = %v, want ErrProjectNotAdopted", project, err)
		}
		if _, err := st.LoadDocsSnapshot(project); !errors.Is(err, ErrProjectNotAdopted) {
			t.Errorf("LoadDocsSnapshot(%q) = %v, want ErrProjectNotAdopted", project, err)
		}
	}

	for _, badSlug := range []string{"", "Invalid_Slug", "../escape"} {
		if err := st.SaveRoadmapSnapshot(badSlug, model.RoadmapSnapshot{}); err == nil || !strings.Contains(err.Error(), "invalid project slug") {
			t.Errorf("SaveRoadmapSnapshot(%q) = %v, want invalid project slug error", badSlug, err)
		}
		if _, err := st.LoadRoadmapSnapshot(badSlug); err == nil || !strings.Contains(err.Error(), "invalid project slug") {
			t.Errorf("LoadRoadmapSnapshot(%q) = %v, want invalid project slug error", badSlug, err)
		}
		if err := st.SaveDocsSnapshot(badSlug, model.DocsSnapshot{}); err == nil || !strings.Contains(err.Error(), "invalid project slug") {
			t.Errorf("SaveDocsSnapshot(%q) = %v, want invalid project slug error", badSlug, err)
		}
		if _, err := st.LoadDocsSnapshot(badSlug); err == nil || !strings.Contains(err.Error(), "invalid project slug") {
			t.Errorf("LoadDocsSnapshot(%q) = %v, want invalid project slug error", badSlug, err)
		}
	}
}

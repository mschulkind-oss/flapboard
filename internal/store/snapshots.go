package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// ErrSnapshotTooLarge is returned when a serialized snapshot exceeds model.MaxSnapshotBytes.
var ErrSnapshotTooLarge = errors.New("snapshot payload exceeds 1 MiB limit")

func (s *MarkdownStore) snapshotsDir(project string) string {
	return filepath.Join(s.root, project, "snapshots")
}

func (s *MarkdownStore) ensureAdoptedLocked(project string) error {
	if err := model.ValidateProjectSlug(project); err != nil {
		return err
	}
	if project == model.InboxProject {
		return ErrProjectNotAdopted
	}
	if _, err := os.Stat(filepath.Join(s.root, project, "project.yaml")); err != nil {
		if os.IsNotExist(err) {
			return ErrProjectNotAdopted
		}
		return err
	}
	return nil
}

// SaveRoadmapSnapshot atomically writes <store>/<project>/snapshots/roadmap.json.
func (s *MarkdownStore) SaveRoadmapSnapshot(project string, snap model.RoadmapSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureAdoptedLocked(project); err != nil {
		return err
	}
	snap.Project = project
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal roadmap snapshot: %w", err)
	}
	if len(data) > model.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}
	dir := s.snapshotsDir(project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create snapshots dir %s: %w", dir, err)
	}
	return writeFileAtomic(filepath.Join(dir, "roadmap.json"), data, 0o644)
}

// LoadRoadmapSnapshot reads <store>/<project>/snapshots/roadmap.json.
func (s *MarkdownStore) LoadRoadmapSnapshot(project string) (model.RoadmapSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureAdoptedLocked(project); err != nil {
		return model.RoadmapSnapshot{}, err
	}
	raw, err := os.ReadFile(filepath.Join(s.snapshotsDir(project), "roadmap.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return model.RoadmapSnapshot{}, ErrNotFound
		}
		return model.RoadmapSnapshot{}, fmt.Errorf("read roadmap snapshot: %w", err)
	}
	var snap model.RoadmapSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return model.RoadmapSnapshot{}, fmt.Errorf("parse roadmap snapshot: %w", err)
	}
	return snap, nil
}

// SaveDocsSnapshot atomically writes <store>/<project>/snapshots/docs.json.
func (s *MarkdownStore) SaveDocsSnapshot(project string, snap model.DocsSnapshot) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureAdoptedLocked(project); err != nil {
		return err
	}
	snap.Project = project
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal docs snapshot: %w", err)
	}
	if len(data) > model.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}
	dir := s.snapshotsDir(project)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create snapshots dir %s: %w", dir, err)
	}
	return writeFileAtomic(filepath.Join(dir, "docs.json"), data, 0o644)
}

// LoadDocsSnapshot reads <store>/<project>/snapshots/docs.json.
func (s *MarkdownStore) LoadDocsSnapshot(project string) (model.DocsSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureAdoptedLocked(project); err != nil {
		return model.DocsSnapshot{}, err
	}
	raw, err := os.ReadFile(filepath.Join(s.snapshotsDir(project), "docs.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return model.DocsSnapshot{}, ErrNotFound
		}
		return model.DocsSnapshot{}, fmt.Errorf("read docs snapshot: %w", err)
	}
	var snap model.DocsSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return model.DocsSnapshot{}, fmt.Errorf("parse docs snapshot: %w", err)
	}
	return snap, nil
}

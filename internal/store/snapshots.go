package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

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

// ErrStaleVersion is returned when a hash-bound write names a version that is no longer current.
var ErrStaleVersion = errors.New("stale version")

// ErrNoApprovedVersion is returned when a verification names an audience with no approved version.
var ErrNoApprovedVersion = errors.New("no approved version")

// AudienceRecords holds the on-disk records for one roadmap audience. Missing files are nil.
type AudienceRecords struct {
	Pending      *model.AudienceVersion
	Approved     *model.AudienceVersion
	Verification *model.RoadmapVerificationRecord
	Review       *model.RoadmapReview
}

func (s *MarkdownStore) audienceDir(project, audience string) (string, error) {
	if !model.ValidAudienceName(audience) {
		return "", fmt.Errorf("invalid audience name %q", audience)
	}
	return filepath.Join(s.snapshotsDir(project), "audiences", audience), nil
}

// writeJSONLocked atomically writes v as indented JSON. The caller holds s.mu.
func (s *MarkdownStore) writeJSONLocked(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", filepath.Base(path), err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create dir for %s: %w", filepath.Base(path), err)
	}
	return writeFileAtomic(path, data, 0o644)
}

// readJSONFile decodes path into v. It reports found=false when the file is missing.
func readJSONFile(path string, v any) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return false, fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	return true, nil
}

// SaveCharter atomically writes <store>/<project>/snapshots/charter.json.
func (s *MarkdownStore) SaveCharter(project string, c model.Charter) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureAdoptedLocked(project); err != nil {
		return err
	}
	return s.writeJSONLocked(filepath.Join(s.snapshotsDir(project), "charter.json"), c)
}

// LoadCharter reads charter.json. A missing file returns ErrNotFound.
func (s *MarkdownStore) LoadCharter(project string) (model.Charter, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureAdoptedLocked(project); err != nil {
		return model.Charter{}, err
	}
	var c model.Charter
	found, err := readJSONFile(filepath.Join(s.snapshotsDir(project), "charter.json"), &c)
	if err != nil {
		return model.Charter{}, err
	}
	if !found {
		return model.Charter{}, ErrNotFound
	}
	return c, nil
}

// SaveSourceVerification atomically writes snapshots/roadmap.verification.json.
// It never touches roadmap.json.
func (s *MarkdownStore) SaveSourceVerification(project string, rec model.RoadmapVerificationRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureAdoptedLocked(project); err != nil {
		return err
	}
	return s.writeJSONLocked(filepath.Join(s.snapshotsDir(project), "roadmap.verification.json"), rec)
}

// LoadSourceVerification reads roadmap.verification.json. A missing file returns (nil, nil).
func (s *MarkdownStore) LoadSourceVerification(project string) (*model.RoadmapVerificationRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureAdoptedLocked(project); err != nil {
		return nil, err
	}
	var rec model.RoadmapVerificationRecord
	found, err := readJSONFile(filepath.Join(s.snapshotsDir(project), "roadmap.verification.json"), &rec)
	if err != nil || !found {
		return nil, err
	}
	return &rec, nil
}

// LoadAudienceRecords reads all four audience files. Missing files are nil; malformed ones are errors.
func (s *MarkdownStore) LoadAudienceRecords(project, audience string) (AudienceRecords, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.audienceDir(project, audience)
	if err != nil {
		return AudienceRecords{}, err
	}
	if err := s.ensureAdoptedLocked(project); err != nil {
		return AudienceRecords{}, err
	}
	var out AudienceRecords
	var pending, approved model.AudienceVersion
	var ver model.RoadmapVerificationRecord
	var rev model.RoadmapReview
	if found, err := readJSONFile(filepath.Join(dir, "pending.json"), &pending); err != nil {
		return AudienceRecords{}, err
	} else if found {
		out.Pending = &pending
	}
	if found, err := readJSONFile(filepath.Join(dir, "approved.json"), &approved); err != nil {
		return AudienceRecords{}, err
	} else if found {
		out.Approved = &approved
	}
	if found, err := readJSONFile(filepath.Join(dir, "verification.json"), &ver); err != nil {
		return AudienceRecords{}, err
	} else if found {
		out.Verification = &ver
	}
	if found, err := readJSONFile(filepath.Join(dir, "review.json"), &rev); err != nil {
		return AudienceRecords{}, err
	} else if found {
		out.Review = &rev
	}
	return out, nil
}

// LoadServableAudienceRecords reads only approved.json and verification.json, so a malformed
// pending.json or review.json cannot break a servable audience view. Missing files are nil;
// malformed ones and invalid project or audience names are errors.
func (s *MarkdownStore) LoadServableAudienceRecords(project, audience string) (AudienceRecords, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.audienceDir(project, audience)
	if err != nil {
		return AudienceRecords{}, err
	}
	if err := s.ensureAdoptedLocked(project); err != nil {
		return AudienceRecords{}, err
	}
	var out AudienceRecords
	var approved model.AudienceVersion
	var ver model.RoadmapVerificationRecord
	if found, err := readJSONFile(filepath.Join(dir, "approved.json"), &approved); err != nil {
		return AudienceRecords{}, err
	} else if found {
		out.Approved = &approved
	}
	if found, err := readJSONFile(filepath.Join(dir, "verification.json"), &ver); err != nil {
		return AudienceRecords{}, err
	} else if found {
		out.Verification = &ver
	}
	return out, nil
}

// SavePendingAudienceVersion atomically writes audiences/<name>/pending.json.
func (s *MarkdownStore) SavePendingAudienceVersion(project, audience string, v model.AudienceVersion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.audienceDir(project, audience)
	if err != nil {
		return err
	}
	if err := s.ensureAdoptedLocked(project); err != nil {
		return err
	}
	return s.writeJSONLocked(filepath.Join(dir, "pending.json"), v)
}

// SaveApprovedAudienceVersion writes approved.json, then removes pending.json.
// The maintainer_updates path uses this.
func (s *MarkdownStore) SaveApprovedAudienceVersion(project, audience string, v model.AudienceVersion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveApprovedLocked(project, audience, v)
}

func (s *MarkdownStore) saveApprovedLocked(project, audience string, v model.AudienceVersion) error {
	if v.Publication.ContentHash == "" || v.Approval == nil || v.Approval.ContentHash != v.Publication.ContentHash {
		return fmt.Errorf("approval does not name the published content hash")
	}
	dir, err := s.audienceDir(project, audience)
	if err != nil {
		return err
	}
	if err := s.ensureAdoptedLocked(project); err != nil {
		return err
	}
	if err := s.writeJSONLocked(filepath.Join(dir, "approved.json"), v); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "pending.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove pending.json: %w", err)
	}
	return nil
}

// ApproveAudienceVersion approves the pending version only if its hash matches contentHash.
// Otherwise it returns ErrStaleVersion and writes nothing.
func (s *MarkdownStore) ApproveAudienceVersion(project, audience, contentHash string, approval model.AudienceApproval) (model.AudienceVersion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.audienceDir(project, audience)
	if err != nil {
		return model.AudienceVersion{}, err
	}
	if err := s.ensureAdoptedLocked(project); err != nil {
		return model.AudienceVersion{}, err
	}
	var pending model.AudienceVersion
	found, err := readJSONFile(filepath.Join(dir, "pending.json"), &pending)
	if err != nil {
		return model.AudienceVersion{}, err
	}
	if contentHash == "" || !found || pending.Publication.ContentHash != contentHash {
		return model.AudienceVersion{}, ErrStaleVersion
	}
	approval.ContentHash = pending.Publication.ContentHash
	pending.Approval = &approval
	if err := s.saveApprovedLocked(project, audience, pending); err != nil {
		return model.AudienceVersion{}, err
	}
	return pending, nil
}

// RecordAudienceVerification writes audiences/<name>/verification.json only while rec.ContentHash
// still matches the approved version. It returns ErrNoApprovedVersion or ErrStaleVersion and writes nothing otherwise.
func (s *MarkdownStore) RecordAudienceVerification(project, audience string, rec model.RoadmapVerificationRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.audienceDir(project, audience)
	if err != nil {
		return err
	}
	if err := s.ensureAdoptedLocked(project); err != nil {
		return err
	}
	var approved model.AudienceVersion
	found, err := readJSONFile(filepath.Join(dir, "approved.json"), &approved)
	if err != nil {
		return err
	}
	if !found || approved.Approval == nil {
		return ErrNoApprovedVersion
	}
	if rec.ContentHash == "" || approved.Approval.ContentHash == "" || approved.Approval.ContentHash != rec.ContentHash {
		return ErrStaleVersion
	}
	return s.writeJSONLocked(filepath.Join(dir, "verification.json"), rec)
}

// AddAudienceReviewCause records cause in audiences/<name>/review.json. It keeps the first
// requested_at. A cause already present writes nothing and returns added=false.
func (s *MarkdownStore) AddAudienceReviewCause(project, audience, cause string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.audienceDir(project, audience)
	if err != nil {
		return false, err
	}
	if err := s.ensureAdoptedLocked(project); err != nil {
		return false, err
	}
	path := filepath.Join(dir, "review.json")
	var rev model.RoadmapReview
	found, err := readJSONFile(path, &rev)
	if err != nil {
		return false, err
	}
	if !found {
		rev = model.RoadmapReview{RequestedAt: now}
	}
	if slices.Contains(rev.Causes, cause) {
		return false, nil
	}
	rev.Causes = append(rev.Causes, cause)
	if err := s.writeJSONLocked(path, rev); err != nil {
		return false, err
	}
	return true, nil
}

// ClearAudienceReview removes audiences/<name>/review.json. A missing file is not an error.
func (s *MarkdownStore) ClearAudienceReview(project, audience string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.audienceDir(project, audience)
	if err != nil {
		return err
	}
	if err := s.ensureAdoptedLocked(project); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(dir, "review.json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove review.json: %w", err)
	}
	return nil
}

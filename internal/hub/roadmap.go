package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// SyncRoadmapResult summarizes the outcome of Hub.SyncRoadmap.
type SyncRoadmapResult struct {
	Project     string             `json:"project"`
	ContentHash string             `json:"content_hash"`
	NoOp        bool               `json:"no_op"`
	Diff        model.SnapshotDiff `json:"diff,omitempty"`
	Warnings    []string           `json:"warnings,omitempty"`
	SyncedAt    time.Time          `json:"synced_at"`
}

// SyncDocsResult summarizes the outcome of Hub.SyncDocs.
type SyncDocsResult struct {
	Project     string    `json:"project"`
	ContentHash string    `json:"content_hash"`
	NoOp        bool      `json:"no_op"`
	Count       int       `json:"count"`
	SyncedAt    time.Time `json:"synced_at"`
}

// DiffRoadmapSnapshots computes the pure diff (added, updated, removed, suspected_renames)
// between prev and incoming roadmap entries without touching disk or SQLite.
// Matched suspected renames (heading-backed entries in the same section with title token
// Jaccard similarity >= 0.5) are moved from Removed/Added into SuspectedRenames.
func DiffRoadmapSnapshots(prev, incoming []model.RoadmapEntry) model.SnapshotDiff {
	normPrev, _ := model.AssignRoadmapRepoKeys(prev)
	normInc, warnings := model.AssignRoadmapRepoKeys(incoming)

	prevByKey := make(map[string]model.RoadmapEntry, len(normPrev))
	for _, e := range normPrev {
		prevByKey[e.RepoKey] = e
	}
	incByKey := make(map[string]model.RoadmapEntry, len(normInc))
	for _, e := range normInc {
		incByKey[e.RepoKey] = e
	}

	var diff model.SnapshotDiff
	diff.Warnings = warnings

	var rawAdded []model.RoadmapEntry
	for _, e := range normInc {
		old, exists := prevByKey[e.RepoKey]
		if !exists {
			rawAdded = append(rawAdded, e)
			continue
		}
		if roadmapEntryChanged(old, e) {
			diff.Updated = append(diff.Updated, e)
		}
	}

	var rawRemoved []model.RoadmapEntry
	for _, e := range normPrev {
		if _, exists := incByKey[e.RepoKey]; !exists {
			rawRemoved = append(rawRemoved, e)
		}
	}

	type renameCandidate struct {
		remIdx int
		addIdx int
		sim    float64
	}
	var candidates []renameCandidate
	for ri, rem := range rawRemoved {
		if rem.DocPath != "" {
			continue
		}
		remTokens := tokenizeTitle(rem.Title)
		if len(remTokens) == 0 {
			continue
		}
		for ai, add := range rawAdded {
			if add.DocPath != "" {
				continue
			}
			if rem.RoadmapPath != add.RoadmapPath || rem.SectionSlug != add.SectionSlug {
				continue
			}
			sim := jaccardSimilarity(remTokens, tokenizeTitle(add.Title))
			if sim >= 0.5 {
				candidates = append(candidates, renameCandidate{remIdx: ri, addIdx: ai, sim: sim})
			}
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].sim != candidates[j].sim {
			return candidates[i].sim > candidates[j].sim
		}
		ri, rj := rawRemoved[candidates[i].remIdx].RepoKey, rawRemoved[candidates[j].remIdx].RepoKey
		if ri != rj {
			return ri < rj
		}
		return rawAdded[candidates[i].addIdx].RepoKey < rawAdded[candidates[j].addIdx].RepoKey
	})

	usedRem := make(map[int]bool)
	usedAdd := make(map[int]bool)
	for _, c := range candidates {
		if usedRem[c.remIdx] || usedAdd[c.addIdx] {
			continue
		}
		usedRem[c.remIdx] = true
		usedAdd[c.addIdx] = true
		rem := rawRemoved[c.remIdx]
		add := rawAdded[c.addIdx]
		diff.SuspectedRenames = append(diff.SuspectedRenames, model.SuspectedRename{
			OldKey:     rem.RepoKey,
			NewKey:     add.RepoKey,
			OldEntry:   rem,
			NewEntry:   add,
			Similarity: c.sim,
		})
	}

	for i, e := range rawAdded {
		if !usedAdd[i] {
			diff.Added = append(diff.Added, e)
		}
	}
	for i, e := range rawRemoved {
		if !usedRem[i] {
			diff.Removed = append(diff.Removed, e)
		}
	}

	return diff
}

func roadmapEntryChanged(a, b model.RoadmapEntry) bool {
	return a.Title != b.Title ||
		a.RoadmapPath != b.RoadmapPath ||
		a.Section != b.Section ||
		a.DocPath != b.DocPath ||
		a.Milestone != b.Milestone ||
		a.Priority != b.Priority ||
		a.Status != b.Status ||
		a.Visibility != b.Visibility ||
		a.Body != b.Body ||
		!slices.Equal(a.AudienceTags, b.AudienceTags) ||
		!slices.Equal(a.OriginatingTickets, b.OriginatingTickets)
}

func tokenizeTitle(s string) map[string]struct{} {
	tokens := make(map[string]struct{})
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens[cur.String()] = struct{}{}
			cur.Reset()
		}
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func jaccardSimilarity(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func computeSnapshotHash(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// SyncRoadmap persists a project's roadmap snapshot to the canonical store and SQLite index.
func (h *Hub) SyncRoadmap(project string, snap model.RoadmapSnapshot) (SyncRoadmapResult, error) {
	if _, err := h.store.GetProject(project); err != nil {
		return SyncRoadmapResult{}, err
	}

	now := snap.SyncedAt
	if now.IsZero() {
		now = time.Now().UTC().Truncate(time.Second)
	}
	entries, warnings := model.AssignRoadmapRepoKeys(snap.Entries)
	if strings.TrimSpace(snap.ContentHash) == "" {
		hash, err := computeSnapshotHash(entries)
		if err != nil {
			return SyncRoadmapResult{}, fmt.Errorf("hash roadmap snapshot: %w", err)
		}
		snap.ContentHash = hash
	}
	for i := range entries {
		if entries[i].SyncedAt.IsZero() {
			entries[i].SyncedAt = now
		}
	}
	snap.Project = project
	snap.SyncedAt = now
	snap.Entries = entries
	snap.Warnings = warnings

	if prevHash, prevSynced, err := h.index.GetSnapshotHash(project, "roadmap"); err == nil && prevHash != "" && prevHash == snap.ContentHash {
		return SyncRoadmapResult{
			Project:     project,
			ContentHash: snap.ContentHash,
			NoOp:        true,
			SyncedAt:    prevSynced,
		}, nil
	}

	var prevEntries []model.RoadmapEntry
	if prevSnap, err := h.store.LoadRoadmapSnapshot(project); err == nil {
		prevEntries = prevSnap.Entries
	} else if !errors.Is(err, store.ErrNotFound) {
		return SyncRoadmapResult{}, err
	}

	diff := DiffRoadmapSnapshots(prevEntries, entries)

	if err := h.store.SaveRoadmapSnapshot(project, snap); err != nil {
		return SyncRoadmapResult{}, err
	}
	if err := h.index.UpsertRoadmapSnapshot(snap); err != nil {
		return SyncRoadmapResult{}, fmt.Errorf("index roadmap snapshot after disk write (run reindex): %w", err)
	}

	return SyncRoadmapResult{
		Project:     project,
		ContentHash: snap.ContentHash,
		NoOp:        false,
		Diff:        diff,
		Warnings:    warnings,
		SyncedAt:    now,
	}, nil
}

// SyncDocs persists a project's docs snapshot to the canonical store and SQLite index.
func (h *Hub) SyncDocs(project string, snap model.DocsSnapshot) (SyncDocsResult, error) {
	if _, err := h.store.GetProject(project); err != nil {
		return SyncDocsResult{}, err
	}

	now := snap.SyncedAt
	if now.IsZero() {
		now = time.Now().UTC().Truncate(time.Second)
	}
	docs := make([]model.DocEntry, 0, len(snap.Docs))
	for _, d := range snap.Docs {
		rp := model.NormalizeRepoPath(d.RepoPath)
		if rp == "" {
			continue
		}
		d.RepoPath = rp
		d.Visibility = model.NormalizeVisibility(d.Visibility)
		docs = append(docs, d)
	}
	if strings.TrimSpace(snap.ContentHash) == "" {
		hash, err := computeSnapshotHash(docs)
		if err != nil {
			return SyncDocsResult{}, fmt.Errorf("hash docs snapshot: %w", err)
		}
		snap.ContentHash = hash
	}
	for i := range docs {
		if docs[i].SyncedAt.IsZero() {
			docs[i].SyncedAt = now
		}
	}
	snap.Project = project
	snap.SyncedAt = now
	snap.Docs = docs

	if prevHash, prevSynced, err := h.index.GetSnapshotHash(project, "docs"); err == nil && prevHash != "" && prevHash == snap.ContentHash {
		return SyncDocsResult{
			Project:     project,
			ContentHash: snap.ContentHash,
			NoOp:        true,
			Count:       len(docs),
			SyncedAt:    prevSynced,
		}, nil
	}

	if err := h.store.SaveDocsSnapshot(project, snap); err != nil {
		return SyncDocsResult{}, err
	}
	if err := h.index.UpsertDocsSnapshot(snap); err != nil {
		return SyncDocsResult{}, fmt.Errorf("index docs snapshot after disk write (run reindex): %w", err)
	}

	return SyncDocsResult{
		Project:     project,
		ContentHash: snap.ContentHash,
		NoOp:        false,
		Count:       len(docs),
		SyncedAt:    now,
	}, nil
}

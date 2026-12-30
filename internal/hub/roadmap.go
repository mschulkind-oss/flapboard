package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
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

// resolveSidecarVisibility applies hub-side project.yaml sidecar rules to one
// incoming item. An empty visibility is filled from the matching rule (or the
// default, failing closed to private); an explicit visibility is preserved and
// normalized so a permissive rule never widens it. Rule audience tags are
// inherited whenever the incoming audience tags are empty, regardless of
// visibility.
func resolveSidecarVisibility(docs *model.ProjectDocsConfig, target, visibility string, audience []string) (string, []string) {
	ruleVis, ruleAud := docs.EffectiveVisibilityForPath(target)
	if strings.TrimSpace(visibility) == "" {
		visibility = ruleVis
	} else {
		visibility = model.NormalizeVisibility(visibility)
	}
	if len(audience) == 0 {
		audience = ruleAud
	}
	return visibility, audience
}

// applyRoadmapSidecar resolves hub-side sidecar visibility for every roadmap entry.
// The rule target is the entry's doc path, falling back to its roadmap path.
func applyRoadmapSidecar(docs *model.ProjectDocsConfig, entries []model.RoadmapEntry) []model.RoadmapEntry {
	out := make([]model.RoadmapEntry, len(entries))
	copy(out, entries)
	for i := range out {
		target := model.NormalizeRepoPath(out[i].DocPath)
		if target == "" {
			target = model.NormalizeRepoPath(out[i].RoadmapPath)
		}
		if target == "" {
			target = "docs/roadmap.md"
		}
		out[i].Visibility, out[i].AudienceTags = resolveSidecarVisibility(docs, target, out[i].Visibility, out[i].AudienceTags)
	}
	return out
}

// SyncRoadmap persists a project's roadmap snapshot to the canonical store and SQLite index.
// It is the HTTP-facing entry point: it never records public-source retrieval, so a caller cannot
// claim provenance it did not earn. It leaves roadmap.verification.json untouched.
func (h *Hub) SyncRoadmap(project string, snap model.RoadmapSnapshot) (SyncRoadmapResult, error) {
	snap.PublicRetrieved = false
	return h.syncRoadmap(project, snap, false)
}

// syncRoadmap is SyncRoadmap with the public-retrieval provenance supplied by the caller. Only the
// hub's own retrieval path may pass publicRetrieved=true.
func (h *Hub) syncRoadmap(project string, snap model.RoadmapSnapshot, publicRetrieved bool) (SyncRoadmapResult, error) {
	h.roadmapMu.Lock()
	defer h.roadmapMu.Unlock()
	return h.syncRoadmapLocked(project, snap, publicRetrieved)
}

// syncRoadmapLocked is syncRoadmap for callers that already hold h.roadmapMu, so they can commit
// verification metadata in the same critical section as the snapshot write.
func (h *Hub) syncRoadmapLocked(project string, snap model.RoadmapSnapshot, publicRetrieved bool) (SyncRoadmapResult, error) {
	proj, err := h.store.GetProject(project)
	if err != nil {
		return SyncRoadmapResult{}, err
	}

	// A sync that names a source repository must match the effective roadmap source. A sync
	// without source_repo skips this check. A refused sync writes nothing.
	var sharing *model.SharingConfig
	if snap.SourceRepo != "" {
		sharing, err = h.checkRoadmapSource(project, proj, snap.SourceRepo)
		if err != nil {
			return SyncRoadmapResult{}, err
		}
		snap.SourceRepo = model.NormalizeRepoRef(snap.SourceRepo)
	}

	now := snap.SyncedAt
	if now.IsZero() {
		now = time.Now().UTC().Truncate(time.Second)
	}
	entries, warnings := model.AssignRoadmapRepoKeys(applyRoadmapSidecar(proj.Docs, snap.Entries))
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
	snap.PublicRetrieved = publicRetrieved
	snap.Entries = entries
	snap.Warnings = warnings
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return SyncRoadmapResult{}, err
	}
	if len(data) > model.MaxSnapshotBytes {
		return SyncRoadmapResult{}, store.ErrSnapshotTooLarge
	}

	// The caller holds h.roadmapMu: the no-op check and diff are serialized with snapshot writes and materialization.
	if err := h.recoverRoadmapSync(project); err != nil {
		return SyncRoadmapResult{}, err
	}
	if prevHash, prevSynced, err := h.index.GetSnapshotHash(project, "roadmap"); err == nil && prevHash != "" && prevHash == snap.ContentHash {
		if publicRetrieved {
			if err := h.markSnapshotPublicRetrieved(project); err != nil {
				return SyncRoadmapResult{}, err
			}
		}
		return SyncRoadmapResult{
			Project:     project,
			ContentHash: snap.ContentHash,
			NoOp:        true,
			SyncedAt:    prevSynced,
		}, nil
	}

	// Review causes are written before the snapshot, so a failed write leaves at most a spurious
	// review request that the retry re-adds idempotently.
	// Legacy syncs without source_repo track review too. An unparseable sharing.yaml names no
	// audiences, so it adds no causes and the sync is still accepted.
	if sharing == nil {
		if loaded, err := h.ProjectSharing(project); err == nil {
			sharing = loaded
		}
	}
	if err := h.addSourceChangedCauses(project, sharing, now); err != nil {
		return SyncRoadmapResult{}, err
	}

	var prevEntries []model.RoadmapEntry
	if prevSnap, err := h.store.LoadRoadmapSnapshot(project); err == nil {
		prevEntries = prevSnap.Entries
	} else if !errors.Is(err, store.ErrNotFound) {
		return SyncRoadmapResult{}, err
	}

	diff := DiffRoadmapSnapshots(prevEntries, entries)

	btype := proj.EffectiveType()

	reconcileDiff := diff
	reconcileDiff.Updated = append([]model.RoadmapEntry(nil), diff.Updated...)
	matUpdated := make(map[string]model.Ticket)
	// An entry that returns after disappearing is classified as added, but its
	// canonical ticket still exists and must receive the incoming fields.
	for _, e := range diff.Added {
		if tk, ok := h.findMaterializedRoadmapTicket(project, e.RepoKey); ok {
			matUpdated[e.RepoKey] = tk
			reconcileDiff.Updated = append(reconcileDiff.Updated, e)
		}
	}
	for _, e := range diff.Updated {
		if tk, ok := h.findMaterializedRoadmapTicket(project, e.RepoKey); ok {
			matUpdated[e.RepoKey] = tk
		}
	}
	matRenames := make(map[string]model.Ticket)
	for _, sr := range diff.SuspectedRenames {
		if tk, ok := h.findMaterializedRoadmapTicket(project, sr.OldKey); ok {
			matRenames[sr.OldKey] = tk
		}
	}
	matRemoved := make(map[string]model.Ticket)
	for _, rem := range diff.Removed {
		if tk, ok := h.findMaterializedRoadmapTicket(project, rem.RepoKey); ok {
			matRemoved[rem.RepoKey] = tk
		}
	}

	// Reconcile before advancing the snapshot: a failed ticket write must leave
	// the old diff available for retry rather than falsely reporting a hash no-op.
	if err := h.reconcileMaterializedRoadmapDiff(project, snap.ContentHash, btype, now, reconcileDiff, matUpdated, matRenames, matRemoved); err != nil {
		return SyncRoadmapResult{}, err
	}
	if err := h.store.RecordRoadmapSnapshotIntent(project, snap.ContentHash); err != nil {
		return SyncRoadmapResult{}, err
	}
	if err := h.store.SaveRoadmapSnapshot(project, snap); err != nil {
		return SyncRoadmapResult{}, err
	}
	if err := h.index.UpsertRoadmapSnapshot(snap); err != nil {
		return SyncRoadmapResult{}, fmt.Errorf("index roadmap snapshot after disk write (run reindex): %w", err)
	}

	if err := h.store.ClearRoadmapRecovery(project); err != nil {
		return SyncRoadmapResult{}, err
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

// markSnapshotPublicRetrieved upgrades the canonical snapshot's provenance flag after a public
// retrieval whose content hash matched the stored snapshot. It rewrites nothing when the flag is
// already set, and keeps SyncedAt. The caller holds h.roadmapMu.
func (h *Hub) markSnapshotPublicRetrieved(project string) error {
	prev, err := h.store.LoadRoadmapSnapshot(project)
	if err != nil {
		return err
	}
	if prev.PublicRetrieved {
		return nil
	}
	prev.PublicRetrieved = true
	if err := h.store.SaveRoadmapSnapshot(project, prev); err != nil {
		return err
	}
	if err := h.index.UpsertRoadmapSnapshot(prev); err != nil {
		return fmt.Errorf("index roadmap snapshot after disk write (run reindex): %w", err)
	}
	return nil
}

// roadmapUpsertTicketAndEvent indexes a roadmap recovery or materialization event.
// The caller holds h.roadmapMu; when a composite update set h.roadmapBatch, the write
// joins that batch (published when the composite releases it) instead of taking the
// event lock again.
func (h *Hub) roadmapUpsertTicketAndEvent(t model.Ticket, ev model.Event, key string) (model.Event, error) {
	if h.roadmapBatch != nil {
		return h.roadmapBatch.UpsertTicketAndEvent(t, ev, key)
	}
	return h.index.UpsertTicketAndEvent(t, ev, key)
}

// Recovery runs before hash no-op and materialization. Markdown and its durable
// recovery record survive reindex; SQLite is repaired only after canonical files.
func (h *Hub) recoverRoadmapSync(project string) error {
	tickets, pending, err := h.store.RecoverRoadmapSync(project)
	if err != nil || !pending {
		return err
	}
	for _, tk := range tickets {
		_, err = h.roadmapUpsertTicketAndEvent(tk, model.Event{
			Type: "ticket.updated", Project: project, TicketID: tk.ID,
			DisplayID: tk.DisplayID(), Status: tk.Status, Kind: tk.Kind,
			Actor: "system", Watchers: dedupeStrings(append(tk.Watchers, "project:"+project)),
			Targets: []string{project}, SourceRef: tk.SourceRef,
			Payload: map[string]any{"roadmap_recovered": true},
		}, "")
		if err != nil {
			return err
		}
	}
	if snap, err := h.store.LoadRoadmapSnapshot(project); err == nil {
		if err := h.index.UpsertRoadmapSnapshot(snap); err != nil {
			return err
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return h.store.ClearRoadmapRecovery(project)
}

// SyncDocs persists a project's docs snapshot to the canonical store and SQLite index.
func (h *Hub) SyncDocs(project string, snap model.DocsSnapshot) (SyncDocsResult, error) {
	h.docsMu.Lock()
	defer h.docsMu.Unlock()
	proj, err := h.store.GetProject(project)
	if err != nil {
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
		d.Visibility, d.AudienceTags = resolveSidecarVisibility(proj.Docs, rp, d.Visibility, d.AudienceTags)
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

// RoadmapEntryProject resolves a roadmap reference without creating a ticket.
func (h *Hub) RoadmapEntryProject(ref string) (string, error) {
	project, _, err := h.index.FindRoadmapEntry("", ref)
	return project, err
}

// MaterializeRoadmapInput holds parameters for lazily materializing a synced roadmap entry.
type MaterializeRoadmapInput struct {
	Project  string
	RepoKey  string
	Actor    string
	Watchers []string
	// Authorized, when set, is the entry the caller authorized. Materialization refuses with
	// ErrRoadmapEntryChanged unless the key still resolves to exactly this entry under roadmapMu.
	Authorized *model.RoadmapEntry
}

// MaterializeRoadmapEntry atomically creates a kind:roadmap ticket bound to source_ref on first interaction,
// or returns the existing materialized ticket (created=false) on subsequent calls.
func (h *Hub) MaterializeRoadmapEntry(in MaterializeRoadmapInput) (model.Ticket, bool, error) {
	project, repoKey, actor, err := normalizeMaterializeInput(in)
	if err != nil {
		return model.Ticket{}, false, err
	}

	h.roadmapMu.Lock()
	defer h.roadmapMu.Unlock()
	return h.materializeRoadmapEntryLocked(in, project, repoKey, actor)
}

func normalizeMaterializeInput(in MaterializeRoadmapInput) (project, repoKey, actor string, err error) {
	project = strings.TrimSpace(in.Project)
	repoKey = strings.TrimSpace(in.RepoKey)
	if project == "" || repoKey == "" {
		return "", "", "", fmt.Errorf("project and repo_key are required")
	}
	actor = strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "system"
	}
	return project, repoKey, actor, nil
}

// materializeRoadmapEntryFor materializes through the composite's held locks when
// cs is set, and through MaterializeRoadmapEntry otherwise.
func (h *Hub) materializeRoadmapEntryFor(cs *compositeUpdate, in MaterializeRoadmapInput) (model.Ticket, bool, error) {
	if cs == nil {
		return h.MaterializeRoadmapEntry(in)
	}
	if !cs.roadmapHeld {
		return model.Ticket{}, false, errors.New("composite update: roadmap materialization without the roadmap lock")
	}
	project, repoKey, actor, err := normalizeMaterializeInput(in)
	if err != nil {
		return model.Ticket{}, false, err
	}
	return h.materializeRoadmapEntryLocked(in, project, repoKey, actor)
}

// materializeRoadmapEntryLocked is MaterializeRoadmapEntry for callers that hold
// h.roadmapMu. When a composite update holds it, h.roadmapBatch routes event writes
// through the composite's event batch.
func (h *Hub) materializeRoadmapEntryLocked(in MaterializeRoadmapInput, project, repoKey, actor string) (model.Ticket, bool, error) {
	if err := h.recoverRoadmapSync(project); err != nil {
		return model.Ticket{}, false, err
	}
	proj, err := h.store.GetProject(project)
	if err != nil {
		return model.Ticket{}, false, err
	}
	entry, err := h.index.GetRoadmapEntry(project, repoKey)
	if err != nil {
		return model.Ticket{}, false, err
	}

	if in.Authorized != nil && !reflect.DeepEqual(*in.Authorized, entry) {
		return model.Ticket{}, false, ErrRoadmapEntryChanged
	}

	if tk, ok := h.findMaterializedRoadmapTicket(project, repoKey); ok {
		// The ticket/event transaction can succeed before the binding write
		// fails. A source_ref retry must complete that write, not bypass it.
		if err := h.index.SetRoadmapEntryMaterialized(project, repoKey, tk.ID, tk.SourceRef != repoKey); err != nil {
			return model.Ticket{}, false, err
		}
		return tk, false, nil
	}

	// A previous attempt may have committed Markdown but failed to update
	// SQLite. Recover that canonical ticket before allocating another ID.
	bundles, err := h.store.LoadAll()
	if err != nil {
		return model.Ticket{}, false, err
	}
	for _, bundle := range bundles {
		tk := bundle.Ticket
		if tk.Project != project || tk.Kind != model.KindRoadmap || (tk.SourceRef != repoKey && !(tk.Context["needs_rebind"] == "true" && tk.Context["suspected_new_key"] == repoKey)) {
			continue
		}
		_, err = h.roadmapUpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: project, TicketID: tk.ID, DisplayID: tk.DisplayID(), Status: tk.Status, Kind: tk.Kind, Actor: tk.Reporter, Watchers: tk.Watchers, Targets: []string{project}, SourceRef: tk.SourceRef}, "")
		if err != nil {
			return model.Ticket{}, false, err
		}
		if err := h.index.SetRoadmapEntryMaterialized(project, repoKey, tk.ID, tk.SourceRef != repoKey); err != nil {
			return model.Ticket{}, false, err
		}
		return tk, false, nil
	}

	btype := proj.EffectiveType()
	status := "open"
	if s := strings.TrimSpace(entry.Status); s != "" && model.IsValidStatusForType(btype, s) {
		status = s
	}
	priority := "normal"
	if p := strings.TrimSpace(entry.Priority); p != "" && model.IsValidPriority(p) {
		priority = p
	}
	title := strings.TrimSpace(entry.Title)
	if title == "" {
		title = entry.RepoKey
	}

	var rawWatchers []string
	rawWatchers = append(rawWatchers, "project:"+project, actor)
	for _, w := range in.Watchers {
		if trimmed := strings.TrimSpace(w); trimmed != "" {
			rawWatchers = append(rawWatchers, trimmed)
		}
	}
	watchers := dedupeStrings(rawWatchers)

	ctx := buildRoadmapTicketContext(entry, h.resolveOriginatingTicketIDs(entry.OriginatingTickets), nil)

	created, err := h.store.CreateTicket(model.Ticket{
		Project:   project,
		Kind:      model.KindRoadmap,
		Title:     title,
		Body:      entry.Body,
		Status:    status,
		Priority:  priority,
		Reporter:  actor,
		Watchers:  watchers,
		SourceRef: entry.RepoKey,
		Context:   ctx,
	})
	if err != nil {
		return model.Ticket{}, false, err
	}

	_, err = h.roadmapUpsertTicketAndEvent(created, model.Event{
		Type:      "ticket.created",
		Project:   project,
		TicketID:  created.ID,
		DisplayID: created.DisplayID(),
		Status:    created.Status,
		Kind:      created.Kind,
		Actor:     actor,
		Watchers:  created.Watchers,
		Targets:   []string{project},
		SourceRef: created.SourceRef,
		Payload: map[string]any{
			"title":      created.Title,
			"source_ref": created.SourceRef,
		},
	}, "")
	if err != nil {
		return model.Ticket{}, false, fmt.Errorf("index materialized roadmap ticket after disk write (run reindex): %w", err)
	}

	// The creation event is committed independently of the repairable binding.
	if err := h.index.SetRoadmapEntryMaterialized(project, entry.RepoKey, created.ID, false); err != nil {
		return model.Ticket{}, false, err
	}

	return created, true, nil
}

// WatchRoadmapEntry lazily materializes a roadmap entry if needed and ensures the caller/watchers are watching it.
func (h *Hub) WatchRoadmapEntry(project, repoKey, actor string, watchers ...string) (model.Ticket, error) {
	if strings.TrimSpace(actor) == "" {
		actor = "system"
	}
	tk, created, err := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{
		Project:  project,
		RepoKey:  repoKey,
		Actor:    actor,
		Watchers: watchers,
	})
	if err != nil {
		return model.Ticket{}, err
	}
	if created {
		return tk, nil
	}
	desired := dedupeStrings(append([]string{actor}, watchers...))
	var missing []string
	for _, w := range desired {
		w = strings.TrimSpace(w)
		if w != "" && !slices.Contains(tk.Watchers, w) {
			missing = append(missing, w)
		}
	}
	if len(missing) == 0 {
		return tk, nil
	}
	return h.UpdateTicket(tk.ID, UpdateTicketInput{
		Actor:       actor,
		AddWatchers: missing,
	})
}

// CommentOnRoadmapEntry lazily materializes a roadmap entry if needed and appends a comment to it.
func (h *Hub) CommentOnRoadmapEntry(project, repoKey string, in AddCommentInput) (model.Ticket, model.Comment, bool, error) {
	return h.AddComment(project+":"+repoKey, in)
}

func (h *Hub) findMaterializedRoadmapTicket(project, repoKey string) (model.Ticket, bool) {
	if entry, err := h.index.GetRoadmapEntry(project, repoKey); err == nil && entry.MaterializedTicket != "" {
		if tk, _, gerr := h.index.GetTicket(entry.MaterializedTicket); gerr == nil && tk.Project == project && tk.Kind == model.KindRoadmap && (tk.SourceRef == repoKey || (tk.Context["needs_rebind"] == "true" && tk.Context["suspected_new_key"] == repoKey)) {
			return tk, true
		}
	}
	if tk, err := h.index.GetRoadmapTicketBySourceRef(project, repoKey); err == nil {
		return tk, true
	}
	return model.Ticket{}, false
}

func (h *Hub) resolveOriginatingTicketIDs(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	var out []string
	for _, item := range raw {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if tk, _, err := h.index.GetTicket(item); err == nil {
			out = append(out, tk.ID)
		} else {
			out = append(out, item)
		}
	}
	return dedupeStrings(out)
}

func buildRoadmapTicketContext(entry model.RoadmapEntry, origIDs []string, base map[string]string) map[string]string {
	ctx := make(map[string]string, len(base)+6)
	for k, v := range base {
		ctx[k] = v
	}
	if entry.RoadmapPath != "" {
		ctx["roadmap_path"] = entry.RoadmapPath
	} else {
		delete(ctx, "roadmap_path")
	}
	if entry.Section != "" {
		ctx["section"] = entry.Section
	} else {
		delete(ctx, "section")
	}
	if entry.Milestone != "" {
		ctx["milestone"] = entry.Milestone
	} else {
		delete(ctx, "milestone")
	}
	if entry.DocPath != "" {
		ctx["doc_path"] = entry.DocPath
	} else {
		delete(ctx, "doc_path")
	}
	if entry.Visibility != "" {
		ctx["visibility"] = model.NormalizeVisibility(entry.Visibility)
	}
	if len(origIDs) > 0 {
		ctx["originating_tickets"] = strings.Join(origIDs, ",")
	} else {
		delete(ctx, "originating_tickets")
	}
	return ctx
}

func (h *Hub) reconcileMaterializedRoadmapDiff(
	project, targetHash, btype string,
	now time.Time,
	diff model.SnapshotDiff,
	matUpdated, matRenames, matRemoved map[string]model.Ticket,
) error {
	// Validate every planned ticket body before any canonical write or event.
	// Otherwise a later oversized entry can strand earlier writes against the
	// old snapshot, making a valid restore look unchanged on the next sync.
	for _, e := range diff.Updated {
		if _, ok := matUpdated[e.RepoKey]; ok && len(e.Body) > model.MaxBodyBytes {
			return fmt.Errorf("ticket body exceeds %d bytes", model.MaxBodyBytes)
		}
	}
	for _, e := range diff.Updated {
		tk, ok := matUpdated[e.RepoKey]
		if !ok {
			continue
		}
		oldStatus := tk.Status
		newTitle := strings.TrimSpace(e.Title)
		if newTitle == "" {
			newTitle = tk.Title
		}
		newPriority := tk.Priority
		if p := strings.TrimSpace(e.Priority); p != "" && model.IsValidPriority(p) {
			newPriority = p
		}
		newStatus := tk.Status
		if s := strings.TrimSpace(e.Status); s != "" && model.IsValidStatusForType(btype, s) {
			newStatus = s
		}
		newCtx := buildRoadmapTicketContext(e, h.resolveOriginatingTicketIDs(e.OriginatingTickets), tk.Context)
		delete(newCtx, "vanished_at")
		changed := newTitle != tk.Title ||
			e.Body != tk.Body ||
			newPriority != tk.Priority ||
			newStatus != tk.Status ||
			!mapsEqual(tk.Context, newCtx)
		if !changed {
			continue
		}
		updated, err := h.store.UpdateRoadmapTicket(project, targetHash, tk.ID, func(t *model.Ticket) error {
			if strings.TrimSpace(e.Title) != "" {
				t.Title = newTitle
			}
			t.Body = e.Body
			if p := strings.TrimSpace(e.Priority); p != "" && model.IsValidPriority(p) {
				t.Priority = p
			}
			if status := strings.TrimSpace(e.Status); status != "" && model.IsValidStatusForType(btype, status) {
				t.Status = status
			}
			t.Context = buildRoadmapTicketContext(e, h.resolveOriginatingTicketIDs(e.OriginatingTickets), t.Context)
			delete(t.Context, "vanished_at")
			return nil
		})
		if err != nil {
			return err
		}
		evType := "ticket.updated"
		payload := map[string]any{"title": updated.Title, "source_ref": updated.SourceRef}
		if updated.Status != oldStatus {
			evType = "ticket.status_changed"
			payload["from"] = oldStatus
			payload["to"] = updated.Status
			h.enrichStatusChangePayload(payload, updated, oldStatus, tk.Request)
		}
		watchers := dedupeStrings(append(updated.Watchers, "project:"+project))
		_, err = h.index.UpsertTicketAndEvent(updated, model.Event{
			Type:      evType,
			Project:   project,
			TicketID:  updated.ID,
			DisplayID: updated.DisplayID(),
			Status:    updated.Status,
			Kind:      updated.Kind,
			Actor:     "system",
			Watchers:  watchers,
			Targets:   []string{project},
			SourceRef: updated.SourceRef,
			Payload:   payload,
		}, "")
		if err != nil {
			return err
		}
		if updated.Status != oldStatus {
			h.notifyDependentsFulfillmentChanged(updated, model.StatusFulfillment(oldStatus, tk.Request), model.DependencyFulfillment(updated), "system")
		}
	}

	for _, sr := range diff.SuspectedRenames {
		tk, ok := matRenames[sr.OldKey]
		if !ok {
			continue
		}
		updated, err := h.store.UpdateRoadmapTicket(project, targetHash, tk.ID, func(t *model.Ticket) error {
			if t.Context == nil {
				t.Context = make(map[string]string)
			}
			t.Context["needs_rebind"] = "true"
			t.Context["suspected_new_key"] = sr.NewKey
			return nil
		})
		if err != nil {
			return err
		}
		watchers := dedupeStrings(append(updated.Watchers, "project:"+project))
		_, err = h.index.UpsertTicketAndEvent(updated, model.Event{
			Type:      "ticket.updated",
			Project:   project,
			TicketID:  updated.ID,
			DisplayID: updated.DisplayID(),
			Status:    updated.Status,
			Kind:      updated.Kind,
			Actor:     "system",
			Watchers:  watchers,
			SourceRef: updated.SourceRef,
			Payload:   map[string]any{"needs_rebind": true, "suspected_new_key": sr.NewKey},
		}, "")
		if err != nil {
			return err
		}
		_, err = h.index.AppendEvent(model.Event{
			Type:      "roadmap.rename_suspected",
			Project:   project,
			TicketID:  updated.ID,
			DisplayID: updated.DisplayID(),
			Status:    updated.Status,
			Kind:      updated.Kind,
			Actor:     "system",
			Watchers:  watchers,
			Targets:   []string{project},
			SourceRef: sr.OldKey,
			Payload: map[string]any{
				"old_key":    sr.OldKey,
				"new_key":    sr.NewKey,
				"similarity": sr.Similarity,
			},
		})
		if err != nil {
			return err
		}
	}

	for _, rem := range diff.Removed {
		tk, ok := matRemoved[rem.RepoKey]
		if !ok {
			continue
		}
		oldStatus := tk.Status
		updated, err := h.store.UpdateRoadmapTicket(project, targetHash, tk.ID, func(t *model.Ticket) error {
			t.Status = "needs_info"
			if t.Context == nil {
				t.Context = make(map[string]string)
			}
			t.Context["vanished_at"] = now.UTC().Format(time.RFC3339)
			return nil
		})
		if err != nil {
			return err
		}
		watchers := dedupeStrings(append(updated.Watchers, "project:"+project))
		eventType := "ticket.status_changed"
		if oldStatus == updated.Status {
			eventType = "ticket.updated"
		}
		vanishPayload := map[string]any{
			"from":       oldStatus,
			"to":         "needs_info",
			"source_ref": rem.RepoKey,
			"reason":     "vanished_key",
		}
		if eventType == "ticket.status_changed" {
			h.enrichStatusChangePayload(vanishPayload, updated, oldStatus, tk.Request)
		}
		_, err = h.index.UpsertTicketAndEvent(updated, model.Event{
			Type:      eventType,
			Project:   project,
			TicketID:  updated.ID,
			DisplayID: updated.DisplayID(),
			Status:    "needs_info",
			Kind:      updated.Kind,
			Actor:     "system",
			Watchers:  watchers,
			Targets:   []string{project},
			SourceRef: updated.SourceRef,
			Payload:   vanishPayload,
		}, "")
		if err != nil {
			return err
		}
		if eventType == "ticket.status_changed" {
			h.notifyDependentsFulfillmentChanged(updated, model.StatusFulfillment(oldStatus, tk.Request), model.DependencyFulfillment(updated), "system")
		}

		_, err = h.index.AppendEvent(model.Event{
			Type:      "roadmap.key_vanished",
			Project:   project,
			TicketID:  updated.ID,
			DisplayID: updated.DisplayID(),
			Status:    "needs_info",
			Kind:      updated.Kind,
			Actor:     "system",
			Watchers:  watchers,
			Targets:   []string{project},
			SourceRef: rem.RepoKey,
			Payload: map[string]any{
				"source_ref": rem.RepoKey,
			},
		})
		if err != nil {
			return err
		}
	}

	return nil
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

// ErrInvalidCharter reports a charter publish refused before anything is hashed or written.
var ErrInvalidCharter = errors.New("invalid charter")

// PublishCharterInput is one charter publish request.
type PublishCharterInput struct {
	Title          string
	Body           string
	SourceRepo     string
	SourceRevision string
	PublishedBy    string
}

// ProjectSharing returns the parsed sharing.yaml for project, or (nil, nil) when it is absent.
func (h *Hub) ProjectSharing(project string) (*model.SharingConfig, error) {
	return h.store.LoadSharing(project)
}

// GetCharter returns the served charter record for project. A missing file returns store.ErrNotFound.
func (h *Hub) GetCharter(project string) (model.Charter, error) {
	return h.store.LoadCharter(project)
}

// PublishCharter writes snapshots/charter.json for project. An identical content hash returns the
// stored charter with noOp=true and leaves the file untouched. Publishing emits no event.
func (h *Hub) PublishCharter(project string, in PublishCharterInput) (model.Charter, bool, error) {
	c := model.Charter{
		Title:          in.Title,
		Body:           in.Body,
		SourceRepo:     model.NormalizeRepoRef(in.SourceRepo),
		SourceRevision: strings.TrimSpace(in.SourceRevision),
		PublishedBy:    in.PublishedBy,
	}
	if err := c.Validate(); err != nil {
		return model.Charter{}, false, fmt.Errorf("%w: %w", ErrInvalidCharter, err)
	}
	if in.Body == "" {
		return model.Charter{}, false, fmt.Errorf("%w: empty body", ErrInvalidCharter)
	}
	c.ContentHash = c.ComputeHash()

	h.roadmapMu.Lock()
	defer h.roadmapMu.Unlock()

	if _, err := h.store.GetProject(project); err != nil {
		return model.Charter{}, false, err
	}
	prev, err := h.store.LoadCharter(project)
	if err == nil && prev.ContentHash == c.ContentHash {
		return prev, true, nil
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return model.Charter{}, false, err
	}
	c.PublishedAt = time.Now().UTC()
	if err := h.store.SaveCharter(project, c); err != nil {
		return model.Charter{}, false, err
	}
	return c, false, nil
}

// ErrRoadmapSourceMismatch refuses a sync whose source_repo is not the effective roadmap source.
var ErrRoadmapSourceMismatch = errors.New("roadmap_source_mismatch")

// ErrRoadmapEntryChanged is returned when a materialization bound to an authorized entry finds the key
// replaced (by a sync, or an opt-out's snapshot change) before the ticket is created.
var ErrRoadmapEntryChanged = errors.New("roadmap_entry_changed")

// ErrAudienceInvalid refuses a publish to an audience whose configuration is malformed.
var ErrAudienceInvalid = errors.New("audience_invalid")

// ErrInvalidVerification refuses a verification with an unknown status or a misplaced reason.
var ErrInvalidVerification = errors.New("invalid verification")

// checkRoadmapSource resolves the effective roadmap source and requires sourceRepo to match it.
// An unparseable sharing.yaml, an invalid roadmap_source, or no effective source all refuse.
func (h *Hub) checkRoadmapSource(project string, proj model.Project, sourceRepo string) (*model.SharingConfig, error) {
	sharing, err := h.ProjectSharing(project)
	if err != nil {
		return nil, ErrRoadmapSourceMismatch
	}
	source, invalid := sharing.EffectiveRoadmapSource(proj.Repo)
	if invalid || source == "" || model.NormalizeRepoRef(sourceRepo) != source {
		return nil, ErrRoadmapSourceMismatch
	}
	return sharing, nil
}

// validAudience reports whether the audience entry named name is servable: a valid, unique name
// with at least one principal selector.
func validAudience(sharing *model.SharingConfig, name string) (model.RoadmapAudience, bool) {
	if sharing == nil || !model.ValidAudienceName(name) {
		return model.RoadmapAudience{}, false
	}
	found := false
	var out model.RoadmapAudience
	for _, a := range sharing.RoadmapAudiences {
		if a.Name != name {
			continue
		}
		if found {
			return model.RoadmapAudience{}, false
		}
		found, out = true, a
	}
	if !found || len(out.Principals) == 0 {
		return model.RoadmapAudience{}, false
	}
	return out, true
}

// addSourceChangedCauses adds source_changed to review.json of every valid audience that has an
// approved version.
func (h *Hub) addSourceChangedCauses(project string, sharing *model.SharingConfig, now time.Time) error {
	if sharing == nil {
		return nil
	}
	seen := make(map[string]bool)
	for _, a := range sharing.RoadmapAudiences {
		if seen[a.Name] {
			continue
		}
		seen[a.Name] = true
		if _, ok := validAudience(sharing, a.Name); !ok {
			continue
		}
		recs, err := h.store.LoadAudienceRecords(project, a.Name)
		if err != nil {
			return err
		}
		if recs.Approved == nil {
			continue
		}
		if _, err := h.store.AddAudienceReviewCause(project, a.Name, model.ReviewCauseSourceChanged, now); err != nil {
			return err
		}
	}
	return nil
}

// RoadmapEntriesHash returns the content hash of entries. An empty publication hashes like any
// other, so an empty version can still be approved.
func (h *Hub) RoadmapEntriesHash(entries []model.RoadmapEntry) (string, error) {
	if len(entries) == 0 {
		return "", nil
	}
	return computeSnapshotHash(entries)
}

// entriesOrEmpty normalizes nil to an empty slice so an empty publication hashes like a list.
func entriesOrEmpty(entries []model.RoadmapEntry) []model.RoadmapEntry {
	if entries == nil {
		return []model.RoadmapEntry{}
	}
	return entries
}

// PublishAudienceResult reports the outcome of PublishAudienceVersion.
type PublishAudienceResult struct {
	Project     string    `json:"project"`
	Audience    string    `json:"audience"`
	ContentHash string    `json:"content_hash"`
	PublishedAt time.Time `json:"published_at"`
	NoOp        bool      `json:"no_op"`
	Pending     bool      `json:"pending"`
	Approved    bool      `json:"approved"`
	ApprovalURL string    `json:"approval_url,omitempty"`
	Warnings    []string  `json:"warnings,omitempty"`
}

// PublishAudienceVersion writes a roadmap version for one audience. It is pending until approved,
// unless the audience has maintainer_updates, in which case it is approved at once.
func (h *Hub) PublishAudienceVersion(project, audience string, snap model.RoadmapSnapshot, publishedBy string) (PublishAudienceResult, error) {
	if _, err := h.store.GetProject(project); err != nil {
		return PublishAudienceResult{}, err
	}
	sharing, err := h.ProjectSharing(project)
	if err != nil {
		return PublishAudienceResult{}, err
	}
	aud, ok := validAudience(sharing, audience)
	if !ok {
		if sharing != nil {
			for _, a := range sharing.RoadmapAudiences {
				if a.Name == audience {
					return PublishAudienceResult{}, ErrAudienceInvalid
				}
			}
		}
		return PublishAudienceResult{}, store.ErrNotFound
	}
	h.roadmapMu.Lock()
	defer h.roadmapMu.Unlock()

	entries, warnings := model.AssignRoadmapRepoKeys(snap.Entries)
	// A publication always gets a non-empty content hash, even when empty, so it stays addressable
	// for approval and verification. RoadmapEntriesHash keeps its "" contract for empty entries.
	hash, err := computeSnapshotHash(entriesOrEmpty(entries))
	if err != nil {
		return PublishAudienceResult{}, fmt.Errorf("hash audience version: %w", err)
	}
	publishedAt := time.Now().UTC().Truncate(time.Second)
	for i := range entries {
		entries[i].SyncedAt = publishedAt
	}
	sourceHash, _, err := h.index.GetSnapshotHash(project, "roadmap")
	if err != nil {
		sourceHash = ""
	}
	sourceRepo := model.NormalizeRepoRef(snap.SourceRepo)
	version := model.AudienceVersion{
		Snapshot: model.RoadmapSnapshot{
			Project:        project,
			ContentHash:    hash,
			SyncedAt:       publishedAt,
			Entries:        entries,
			Warnings:       warnings,
			SourceRepo:     sourceRepo,
			SourceRevision: strings.TrimSpace(snap.SourceRevision),
		},
		Publication: model.AudiencePublication{
			ContentHash:       hash,
			PublishedAt:       publishedAt,
			PublishedBy:       publishedBy,
			SourceRepo:        sourceRepo,
			SourceRevision:    strings.TrimSpace(snap.SourceRevision),
			SourceContentHash: sourceHash,
		},
	}
	recs, err := h.store.LoadAudienceRecords(project, audience)
	if err != nil {
		return PublishAudienceResult{}, err
	}
	replaced := recs.Pending
	if aud.MaintainerUpdates {
		replaced = recs.Approved
	}
	if replaced != nil && replaced.Publication.ContentHash == hash {
		// An identical publication keeps its record, but it still answers the queued review.
		if err := h.store.ClearAudienceReview(project, audience); err != nil {
			return PublishAudienceResult{}, err
		}
		res := PublishAudienceResult{Project: project, Audience: audience, ContentHash: hash, PublishedAt: replaced.Publication.PublishedAt, NoOp: true, Pending: !aud.MaintainerUpdates, Approved: aud.MaintainerUpdates, Warnings: warnings}
		if !aud.MaintainerUpdates {
			res.ApprovalURL = "/projects/" + project + "/roadmap#audience-" + audience
		}
		return res, nil
	}

	res := PublishAudienceResult{Project: project, Audience: audience, ContentHash: hash, PublishedAt: publishedAt, Warnings: warnings}
	if aud.MaintainerUpdates {
		version.Approval = &model.AudienceApproval{
			ContentHash: hash,
			ApprovedAt:  publishedAt,
			ApprovedBy:  publishedBy,
			Basis:       model.ApprovalBasisMaintainerUpdates,
		}
		if err := h.store.SaveApprovedAudienceVersion(project, audience, version); err != nil {
			return PublishAudienceResult{}, err
		}
		res.Approved = true
	} else {
		if err := h.store.SavePendingAudienceVersion(project, audience, version); err != nil {
			return PublishAudienceResult{}, err
		}
		res.Pending = true
		res.ApprovalURL = "/projects/" + project + "/roadmap#audience-" + audience
	}
	if err := h.store.ClearAudienceReview(project, audience); err != nil {
		return PublishAudienceResult{}, err
	}
	return res, nil
}

// ApproveAudienceVersion approves the pending version whose hash is contentHash, with basis human.
func (h *Hub) ApproveAudienceVersion(project, audience, contentHash, approvedBy string) (model.AudienceVersion, error) {
	return h.store.ApproveAudienceVersion(project, audience, contentHash, model.AudienceApproval{
		ApprovedAt: time.Now().UTC().Truncate(time.Second),
		ApprovedBy: approvedBy,
		Basis:      model.ApprovalBasisHuman,
	})
}

// RecordRoadmapVerification records a verification result. An empty audience writes the source
// record. The hub stamps verified_at and never writes publication fields.
func (h *Hub) RecordRoadmapVerification(project, audience, contentHash, status, reason string) (model.RoadmapVerificationRecord, error) {
	switch status {
	case model.VerificationVerified:
		if reason != "" {
			return model.RoadmapVerificationRecord{}, fmt.Errorf("%w: reason is only valid with failed", ErrInvalidVerification)
		}
	case model.VerificationFailed:
	default:
		return model.RoadmapVerificationRecord{}, fmt.Errorf("%w: status must be verified or failed", ErrInvalidVerification)
	}
	if audience != "" && !model.ValidAudienceName(audience) {
		return model.RoadmapVerificationRecord{}, fmt.Errorf("%w: invalid audience name", ErrInvalidVerification)
	}
	if _, err := h.store.GetProject(project); err != nil {
		return model.RoadmapVerificationRecord{}, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	rec := model.RoadmapVerificationRecord{Status: status, VerifiedAt: &now, ContentHash: contentHash}
	if status == model.VerificationFailed {
		rec.Reason = reason
	}
	if audience == "" {
		return h.recordSourceVerification(project, rec)
	}
	if err := h.store.RecordAudienceVerification(project, audience, rec); err != nil {
		return model.RoadmapVerificationRecord{}, err
	}
	return rec, nil
}

// recordSourceVerification persists the source verification record. For a project that opted into
// public_roadmap, a verified record is bound to the current snapshot hash and the configured
// (source, path, ref) tuple, and a failed record drops the project's conditional-request cache.
// Legacy projects keep the record shape but bind the hash when the caller omitted it.
func (h *Hub) recordSourceVerification(project string, rec model.RoadmapVerificationRecord) (model.RoadmapVerificationRecord, error) {
	h.roadmapMu.Lock()
	defer h.roadmapMu.Unlock()

	sharing, sharingErr := h.ProjectSharing(project)
	managed := sharingErr == nil && sharing.PublicRoadmapEnabled()
	if managed {
		rec.PublicManaged = true
	}
	switch {
	case managed && rec.Status == model.VerificationVerified:
		if sharing.PublicRoadmapRetrieveEnabled() {
			return model.RoadmapVerificationRecord{}, fmt.Errorf("%w: verified is recorded by public retrieval when public_roadmap.retrieve is enabled", ErrInvalidVerification)
		}
		proj, err := h.store.GetProject(project)
		if err != nil {
			return model.RoadmapVerificationRecord{}, err
		}
		source, sourceInvalid := sharing.EffectiveRoadmapSource(proj.Repo)
		roadmapPath, pathInvalid := sharing.EffectivePublicRoadmapPath(proj.Docs)
		if sourceInvalid || pathInvalid {
			return model.RoadmapVerificationRecord{}, fmt.Errorf("%w: roadmap source or public path is invalid", ErrInvalidVerification)
		}
		curHash, _, err := h.index.GetSnapshotHash(project, "roadmap")
		if err != nil || curHash == "" {
			return model.RoadmapVerificationRecord{}, fmt.Errorf("%w: no roadmap snapshot to verify", ErrInvalidVerification)
		}
		if rec.ContentHash != "" && rec.ContentHash != curHash {
			return model.RoadmapVerificationRecord{}, store.ErrStaleVersion
		}
		rec.ContentHash = curHash
		rec.SourceRepo = source
		rec.SourcePath = roadmapPath
		rec.SourceRef = h.publicRoadmapRef(sharing, project)
	case rec.Status == model.VerificationVerified:
		curHash, _, err := h.index.GetSnapshotHash(project, "roadmap")
		if err != nil {
			return model.RoadmapVerificationRecord{}, err
		}
		if rec.ContentHash != "" && rec.ContentHash != curHash {
			return model.RoadmapVerificationRecord{}, store.ErrStaleVersion
		}
		if rec.ContentHash == "" {
			rec.ContentHash = curHash
		}
	}
	if err := h.store.SaveSourceVerification(project, rec); err != nil {
		return model.RoadmapVerificationRecord{}, err
	}
	if rec.Status == model.VerificationFailed {
		h.publicRoadmapCacheClear(project)
	}
	return rec, nil
}

// RequestAudienceRefresh adds refresh_requested to review.json for a configured audience.
func (h *Hub) RequestAudienceRefresh(project, audience string) error {
	sharing, err := h.ProjectSharing(project)
	if err != nil {
		return err
	}
	if _, ok := validAudience(sharing, audience); !ok {
		return store.ErrNotFound
	}
	_, err = h.store.AddAudienceReviewCause(project, audience, model.ReviewCauseRefreshRequested, time.Now().UTC())
	return err
}

// AudienceVersionStatus is one audience's records in the owner listing.
type AudienceVersionStatus struct {
	Name              string                           `json:"name"`
	Principals        []string                         `json:"principals"`
	MaintainerUpdates bool                             `json:"maintainer_updates"`
	Pending           *model.AudienceVersion           `json:"pending,omitempty"`
	Approved          *model.AudienceVersion           `json:"approved,omitempty"`
	Verification      *model.RoadmapVerificationRecord `json:"verification,omitempty"`
	Review            *model.RoadmapReview             `json:"review,omitempty"`
	Superseded        bool                             `json:"superseded"`
}

// AudienceVersionListing is the owner's view of every audience's records and the source.
type AudienceVersionListing struct {
	Project              string                           `json:"project"`
	Repositories         []string                         `json:"repositories"`
	RoadmapSource        string                           `json:"roadmap_source,omitempty"`
	RoadmapSourceInvalid bool                             `json:"roadmap_source_invalid"`
	SharingErrors        []string                         `json:"sharing_errors,omitempty"`
	AudienceErrors       []string                         `json:"audience_errors,omitempty"`
	Audiences            []AudienceVersionStatus          `json:"audiences"`
	SourceVerification   *model.RoadmapVerificationRecord `json:"source_verification,omitempty"`
	// PublicRoadmap and PublicRoadmapErrors echo the public_roadmap block and its validation errors.
	PublicRoadmap       *model.SharingPublicRoadmap `json:"public_roadmap,omitempty"`
	PublicRoadmapErrors []string                    `json:"public_roadmap_errors,omitempty"`
	// SourceVerificationSuperseded is set when the recorded source verification no longer applies.
	SourceVerificationSuperseded bool                 `json:"source_verification_superseded,omitempty"`
	SharingParsed                bool                 `json:"-"`
	Sharing                      *model.SharingConfig `json:"-"`
}

// AudienceVersionListing returns the owner listing for project. An unparseable sharing.yaml is
// reported in SharingErrors and leaves SharingParsed false.
func (h *Hub) AudienceVersionListing(project string) (AudienceVersionListing, error) {
	proj, err := h.store.GetProject(project)
	if err != nil {
		return AudienceVersionListing{}, err
	}
	out := AudienceVersionListing{Project: project, Audiences: []AudienceVersionStatus{}}
	sharing, err := h.ProjectSharing(project)
	if err != nil {
		out.SharingErrors = []string{err.Error()}
	} else {
		out.SharingParsed = true
		out.Sharing = sharing
		out.AudienceErrors = sharing.AudienceErrors()
	}
	out.Repositories = sharing.EffectiveRepositories(proj.Repo)
	source, invalid := sharing.EffectiveRoadmapSource(proj.Repo)
	out.RoadmapSource, out.RoadmapSourceInvalid = source, invalid
	if rec, err := h.store.LoadSourceVerification(project); err == nil {
		out.SourceVerification = rec
	}
	out.SourceVerificationSuperseded = h.PublicRoadmapState(project).RawSuperseded
	if sharing != nil {
		out.PublicRoadmap = sharing.PublicRoadmap
		out.PublicRoadmapErrors = sharing.PublicRoadmapErrors()
	}
	if sharing == nil {
		return out, nil
	}
	for _, a := range sharing.RoadmapAudiences {
		st := AudienceVersionStatus{Name: a.Name, Principals: a.Principals, MaintainerUpdates: a.MaintainerUpdates}
		if model.ValidAudienceName(a.Name) {
			recs, err := h.store.LoadAudienceRecords(project, a.Name)
			if err != nil {
				return AudienceVersionListing{}, err
			}
			st.Pending, st.Approved, st.Verification, st.Review = recs.Pending, recs.Approved, recs.Verification, recs.Review
			if st.Verification != nil && (st.Approved == nil || st.Approved.Approval == nil || st.Approved.Approval.ContentHash != st.Verification.ContentHash) {
				st.Superseded = true
			}
		}
		out.Audiences = append(out.Audiences, st)
	}
	return out, nil
}

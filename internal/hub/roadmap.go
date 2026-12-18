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
func (h *Hub) SyncRoadmap(project string, snap model.RoadmapSnapshot) (SyncRoadmapResult, error) {
	proj, err := h.store.GetProject(project)
	if err != nil {
		return SyncRoadmapResult{}, err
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
	snap.Entries = entries
	snap.Warnings = warnings
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return SyncRoadmapResult{}, err
	}
	if len(data) > model.MaxSnapshotBytes {
		return SyncRoadmapResult{}, store.ErrSnapshotTooLarge
	}

	// Serialize the no-op check and diff against snapshot writes and materialization.
	h.roadmapMu.Lock()
	defer h.roadmapMu.Unlock()

	if err := h.recoverRoadmapSync(project); err != nil {
		return SyncRoadmapResult{}, err
	}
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

// Recovery runs before hash no-op and materialization. Markdown and its durable
// recovery record survive reindex; SQLite is repaired only after canonical files.
func (h *Hub) recoverRoadmapSync(project string) error {
	tickets, pending, err := h.store.RecoverRoadmapSync(project)
	if err != nil || !pending {
		return err
	}
	for _, tk := range tickets {
		ev, err := h.index.UpsertTicketAndEvent(tk, model.Event{
			Type: "ticket.updated", Project: project, TicketID: tk.ID,
			DisplayID: tk.DisplayID(), Status: tk.Status, Kind: tk.Kind,
			Actor: "system", Watchers: dedupeStrings(append(tk.Watchers, "project:"+project)),
			Targets: []string{project}, SourceRef: tk.SourceRef,
			Payload: map[string]any{"roadmap_recovered": true},
		}, "")
		if err != nil {
			return err
		}
		h.bus.TryPub(ev, eventTopic)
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
}

// MaterializeRoadmapEntry atomically creates a kind:roadmap ticket bound to source_ref on first interaction,
// or returns the existing materialized ticket (created=false) on subsequent calls.
func (h *Hub) MaterializeRoadmapEntry(in MaterializeRoadmapInput) (model.Ticket, bool, error) {
	project := strings.TrimSpace(in.Project)
	repoKey := strings.TrimSpace(in.RepoKey)
	if project == "" || repoKey == "" {
		return model.Ticket{}, false, fmt.Errorf("project and repo_key are required")
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "system"
	}

	h.roadmapMu.Lock()
	defer h.roadmapMu.Unlock()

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
		ev, err := h.index.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: project, TicketID: tk.ID, DisplayID: tk.DisplayID(), Status: tk.Status, Kind: tk.Kind, Actor: tk.Reporter, Watchers: tk.Watchers, Targets: []string{project}, SourceRef: tk.SourceRef}, "")
		if err != nil {
			return model.Ticket{}, false, err
		}
		h.bus.TryPub(ev, eventTopic)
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

	ev, err := h.index.UpsertTicketAndEvent(created, model.Event{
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
	h.bus.TryPub(ev, eventTopic)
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
		}
		watchers := dedupeStrings(append(updated.Watchers, "project:"+project))
		ev, err := h.index.UpsertTicketAndEvent(updated, model.Event{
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
		h.bus.TryPub(ev, eventTopic)
		if updated.Status != oldStatus && model.IsTerminalStatusForType(btype, updated.Status) && !model.IsTerminalStatusForType(btype, oldStatus) {
			h.notifyDependentsUnblocked(updated, "system")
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
		updateEv, err := h.index.UpsertTicketAndEvent(updated, model.Event{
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
		h.bus.TryPub(updateEv, eventTopic)
		wakeEv, err := h.index.AppendEvent(model.Event{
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
		h.bus.TryPub(wakeEv, eventTopic)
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
		statusEv, err := h.index.UpsertTicketAndEvent(updated, model.Event{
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
			Payload: map[string]any{
				"from":       oldStatus,
				"to":         "needs_info",
				"source_ref": rem.RepoKey,
				"reason":     "vanished_key",
			},
		}, "")
		if err != nil {
			return err
		}
		h.bus.TryPub(statusEv, eventTopic)

		wakeEv, err := h.index.AppendEvent(model.Event{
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
		h.bus.TryPub(wakeEv, eventTopic)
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

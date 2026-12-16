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
	if err := h.applyRoadmapCatchUp(project, diff); err != nil {
		return SyncRoadmapResult{}, fmt.Errorf("roadmap catch-up for materialized tickets: %w", err)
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

const (
	// EventRoadmapKeyVanished wakes the owning project's watcher when a materialized
	// roadmap key disappears without a matching rename; its ticket moves to needs_info.
	EventRoadmapKeyVanished = "roadmap.key_vanished"
	// EventRoadmapRebindSuspected wakes the owning project's watcher when a materialized
	// roadmap key is suspected to have been renamed and needs rebinding.
	EventRoadmapRebindSuspected = "roadmap.rebind_suspected"

	roadmapSyncActor = "roadmap-sync"
	roadmapRefPrefix = "roadmap:"
)

// ParseRoadmapRef recognizes an unmaterialized roadmap reference of the form
// "roadmap:<project>:<repo_key>" wherever a ticket reference is accepted.
func ParseRoadmapRef(ref string) (project, repoKey string, ok bool) {
	rest, found := strings.CutPrefix(strings.TrimSpace(ref), roadmapRefPrefix)
	if !found {
		return "", "", false
	}
	project, repoKey, found = strings.Cut(rest, ":")
	if !found || project == "" || repoKey == "" {
		return "", "", false
	}
	return project, repoKey, true
}

// MaterializeRoadmapEntry returns the kind: roadmap ticket bound to repoKey in project,
// creating it on first use. Find-or-create runs under roadmapMu and writes ticket.md
// (via the store) before SQLite and pub/sub, so concurrent first interactions create one ticket.
func (h *Hub) MaterializeRoadmapEntry(project, repoKey, actor string) (model.Ticket, bool, error) {
	h.roadmapMu.Lock()
	defer h.roadmapMu.Unlock()

	if id, err := h.index.FindRoadmapTicketID(project, repoKey); err != nil {
		return model.Ticket{}, false, err
	} else if id != "" {
		tk, _, err := h.index.GetTicket(id)
		return tk, false, err
	}

	entry, err := h.index.GetRoadmapEntry(project, repoKey)
	if err != nil {
		return model.Ticket{}, false, fmt.Errorf("roadmap entry %q not found in project %q: %w", repoKey, project, err)
	}
	if strings.TrimSpace(actor) == "" {
		actor = roadmapSyncActor
	}
	priority := "normal"
	if model.IsValidPriority(entry.Priority) {
		priority = entry.Priority
	}
	var deps []string
	for _, ref := range entry.OriginatingTickets {
		if tk, _, gerr := h.index.GetTicket(ref); gerr == nil && !slices.Contains(deps, tk.ID) {
			deps = append(deps, tk.ID)
		}
	}

	created, err := h.store.CreateTicket(model.Ticket{
		Project:          project,
		Kind:             model.KindRoadmap,
		Title:            entry.Title,
		Body:             entry.Body,
		Status:           "open",
		Priority:         priority,
		ProposedPriority: priority,
		DependsOn:        deps,
		Reporter:         actor,
		Watchers:         []string{actor},
		SourceRef:        repoKey,
	})
	if err != nil {
		return model.Ticket{}, false, err
	}
	ev, err := h.index.UpsertTicketAndEvent(created, model.Event{
		Type:      "ticket.created",
		Project:   created.Project,
		TicketID:  created.ID,
		DisplayID: created.DisplayID(),
		Status:    created.Status,
		Kind:      created.Kind,
		Actor:     actor,
		Watchers:  created.Watchers,
		Payload:   map[string]any{"title": created.Title, "priority": created.Priority},
	}, "")
	if err != nil {
		return model.Ticket{}, false, fmt.Errorf("index materialized roadmap ticket after disk write (run reindex): %w", err)
	}
	if err := h.index.SetRoadmapMaterialized(project, repoKey, created.ID); err != nil {
		return model.Ticket{}, false, fmt.Errorf("bind materialized roadmap entry %q: %w", repoKey, err)
	}
	h.bus.TryPub(ev, eventTopic)
	return created, true, nil
}

// preflightRoadmapRef checks that roadmap ref p/k may be used under scopeProject and exists,
// without writing. A materialized entry passes through to the ticket's own checks.
func (h *Hub) preflightRoadmapRef(p, k, scopeProject string) error {
	if scopeProject != "" && p != scopeProject {
		return store.ErrNotFound
	}
	id, err := h.index.FindRoadmapTicketID(p, k)
	if err != nil {
		return err
	}
	if id != "" {
		return nil
	}
	if _, err := h.index.GetRoadmapEntry(p, k); err != nil {
		return fmt.Errorf("roadmap entry %q not found in project %q: %w", k, p, err)
	}
	return nil
}

// preflightRoadmapUpdate validates an UpdateTicket request before anything is materialized, so
// a rejected request (bad scope, status, topics, or dependencies) writes nothing. It covers both a
// roadmap-ref target and an ordinary target that names roadmap refs in add_depends_on.
func (h *Hub) preflightRoadmapUpdate(id string, in UpdateTicketInput) error {
	var selfID, selfProj, selfKey, project string
	if p, k, ok := ParseRoadmapRef(id); ok {
		if err := h.preflightRoadmapRef(p, k, in.ScopeProject); err != nil {
			return err
		}
		selfProj, selfKey, project = p, k, p
		if mid, _ := h.index.FindRoadmapTicketID(p, k); mid != "" {
			selfID = mid
		}
	} else {
		tk, _, err := h.GetTicket(id, in.ScopeProject)
		if err != nil {
			return err
		}
		selfID, project = tk.ID, tk.Project
	}
	btype := model.BoardTypeManaged
	if proj, perr := h.store.GetProject(project); perr == nil {
		btype = proj.EffectiveType()
	}
	if in.Status != nil && !model.IsValidStatusForType(btype, *in.Status) {
		bt, _ := model.LookupBoardType(btype)
		return fmt.Errorf("invalid status %q for %s board (allowed: %s)", *in.Status, btype, strings.Join(bt.Statuses, ", "))
	}
	if len(in.AddTopics) > 0 {
		if _, err := model.NormalizeTopics(in.AddTopics); err != nil {
			return err
		}
	}
	if len(in.RemoveTopics) > 0 {
		if _, err := model.NormalizeTopics(in.RemoveTopics); err != nil {
			return err
		}
	}
	return h.validateDependencyRefs(selfID, selfProj, selfKey, in.ScopeProject, in.AddDependsOn)
}

// validateDependencyRefs checks every dependency reference read-only: roadmap refs must be in
// scopeProject and name an existing entry, ordinary refs must exist, and nothing may depend on
// the ticket itself (selfID, or the roadmap key selfProj:selfKey when unmaterialized).
func (h *Hub) validateDependencyRefs(selfID, selfProj, selfKey, scopeProject string, raw []string) error {
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if pp, pk, ok := ParseRoadmapRef(part); ok {
				if scopeProject != "" && pp != scopeProject {
					return fmt.Errorf("dependency ticket %q not found", part)
				}
				if err := h.preflightRoadmapRef(pp, pk, ""); err != nil {
					return fmt.Errorf("dependency ticket %q not found: %w", part, err)
				}
				if pp == selfProj && pk == selfKey {
					return fmt.Errorf("ticket %s cannot depend on itself", part)
				}
				if mid, _ := h.index.FindRoadmapTicketID(pp, pk); mid != "" && mid == selfID {
					return fmt.Errorf("ticket %s cannot depend on itself", selfID)
				}
				continue
			}
			tk, _, err := h.index.GetTicket(part)
			if err != nil {
				return fmt.Errorf("dependency ticket %q not found", part)
			}
			if selfID != "" && tk.ID == selfID {
				return fmt.Errorf("ticket %s cannot depend on itself", selfID)
			}
		}
	}
	return nil
}

// preflightRoadmapComment validates an AddComment request against an unmaterialized roadmap
// ref so that rejected requests materialize nothing.
func (h *Hub) preflightRoadmapComment(p, k, ref string, in AddCommentInput) error {
	if err := h.preflightRoadmapRef(p, k, in.ScopeProject); err != nil {
		return err
	}
	if id, _ := h.index.FindRoadmapTicketID(p, k); id != "" {
		return nil
	}
	vis := strings.TrimSpace(in.Visibility)
	if in.CloseIssue && vis != model.VisibilityPublic {
		return errors.New("close_issue requires visibility=public")
	}
	if vis == model.VisibilityPublic {
		return fmt.Errorf("public comments are only supported on GitHub-sourced tickets")
	}
	if strings.TrimSpace(in.ParentID) != "" {
		return fmt.Errorf("%w: parent comment %q on %s", store.ErrNotFound, in.ParentID, ref)
	}
	return nil
}

// materializeScopedRoadmapRef resolves a "roadmap:<project>:<key>" reference to its ticket ID,
// materializing on first use. A reference outside scopeProject reports store.ErrNotFound before any write.
func (h *Hub) materializeScopedRoadmapRef(id, scopeProject, actor string) (string, error) {
	p, k, ok := ParseRoadmapRef(id)
	if !ok {
		return id, nil
	}
	if scopeProject != "" && p != scopeProject {
		return "", store.ErrNotFound
	}
	tk, _, err := h.MaterializeRoadmapEntry(p, k, actor)
	if err != nil {
		return "", err
	}
	return tk.ID, nil
}

// applyRoadmapCatchUp propagates a roadmap diff onto materialized tickets: updated entries
// refresh priority/status/title, suspected renames wake the watcher for rebind, and vanished
// keys move their ticket to needs_info with a wake event.
func (h *Hub) applyRoadmapCatchUp(project string, diff model.SnapshotDiff) error {
	h.roadmapMu.Lock()
	defer h.roadmapMu.Unlock()

	proj, err := h.store.GetProject(project)
	if err != nil {
		return err
	}
	btype := proj.EffectiveType()

	for _, e := range diff.Updated {
		id, err := h.index.FindRoadmapTicketID(project, e.RepoKey)
		if err != nil {
			return err
		}
		if id == "" {
			continue
		}
		tk, _, err := h.index.GetTicket(id)
		if err != nil {
			return err
		}
		in := UpdateTicketInput{Actor: roadmapSyncActor}
		if model.IsValidPriority(e.Priority) && e.Priority != tk.Priority {
			p := e.Priority
			in.Priority = &p
		}
		if e.Status != "" && e.Status != tk.Status && model.IsValidStatusForType(btype, e.Status) {
			s := e.Status
			in.Status = &s
		}
		if e.Title != "" && e.Title != tk.Title {
			title := e.Title
			in.Title = &title
		}
		if in.Priority == nil && in.Status == nil && in.Title == nil {
			continue
		}
		if _, err := h.UpdateTicket(id, in); err != nil {
			return err
		}
	}

	for _, e := range diff.Removed {
		id, err := h.index.FindRoadmapTicketID(project, e.RepoKey)
		if err != nil {
			return err
		}
		if id == "" {
			continue
		}
		tk, _, err := h.index.GetTicket(id)
		if err != nil {
			return err
		}
		if tk.Status == "needs_info" || tk.Status == "resolved" || tk.Status == "closed" || tk.Status == "wontfix" {
			continue
		}
		needsInfo := "needs_info"
		if _, err := h.UpdateTicket(id, UpdateTicketInput{Status: &needsInfo, Actor: roadmapSyncActor}); err != nil {
			return err
		}
		if err := h.publishRoadmapWake(project, EventRoadmapKeyVanished, id, map[string]any{"repo_key": e.RepoKey}); err != nil {
			return err
		}
	}

	for _, r := range diff.SuspectedRenames {
		id, err := h.index.FindRoadmapTicketID(project, r.OldKey)
		if err != nil {
			return err
		}
		if id == "" {
			continue
		}
		if err := h.index.SetRoadmapNeedsRebind(project, r.NewKey, true); err != nil {
			return err
		}
		if err := h.publishRoadmapWake(project, EventRoadmapRebindSuspected, id, map[string]any{
			"old_key":    r.OldKey,
			"new_key":    r.NewKey,
			"similarity": r.Similarity,
		}); err != nil {
			return err
		}
	}
	return nil
}

// publishRoadmapWake appends a watcher wake event for project to the index event log and pub/sub.
func (h *Hub) publishRoadmapWake(project, evType, ticketID string, payload map[string]any) error {
	ev, err := h.index.AppendEvent(model.Event{
		Type:     evType,
		Project:  project,
		TicketID: ticketID,
		Actor:    roadmapSyncActor,
		Watchers: []string{"project:" + project},
		Payload:  payload,
	})
	if err != nil {
		return fmt.Errorf("append %s event: %w", evType, err)
	}
	h.bus.TryPub(ev, eventTopic)
	return nil
}

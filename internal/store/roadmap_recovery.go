package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// Roadmap reconciliation is not a multi-file transaction. This additive record
// retains only the fields it writes, so recovery never replaces a whole ticket.
type roadmapSyncFields struct {
	Title    string            `json:"title"`
	Body     string            `json:"body"`
	Status   string            `json:"status"`
	Priority string            `json:"priority"`
	Context  map[string]string `json:"context"`
}
type roadmapSyncChange struct {
	TicketID     string              `json:"ticket_id"`
	Before       roadmapSyncFields   `json:"before"`
	After        roadmapSyncFields   `json:"after"`
	Intermediate []roadmapSyncFields `json:"intermediate,omitempty"`
}
type roadmapSyncRecovery struct {
	Version    int                 `json:"version"`
	TargetHash string              `json:"target_hash"`
	Changes    []roadmapSyncChange `json:"changes"`
}

func roadmapFields(t model.Ticket) roadmapSyncFields {
	return roadmapSyncFields{t.Title, t.Body, t.Status, t.Priority, maps.Clone(t.Context)}
}
func (s *MarkdownStore) roadmapRecoveryPath(project string) string {
	return filepath.Join(s.snapshotsDir(project), "roadmap-recovery.json")
}
func (s *MarkdownStore) loadRoadmapRecoveryLocked(project string) (roadmapSyncRecovery, error) {
	if err := s.ensureAdoptedLocked(project); err != nil {
		return roadmapSyncRecovery{}, err
	}
	data, err := os.ReadFile(s.roadmapRecoveryPath(project))
	if err != nil {
		return roadmapSyncRecovery{}, err
	}
	var rec roadmapSyncRecovery
	if err := json.Unmarshal(data, &rec); err != nil {
		return rec, err
	}
	if rec.Version != 1 || rec.TargetHash == "" {
		return rec, fmt.Errorf("invalid roadmap recovery record for %s", project)
	}
	return rec, nil
}

// RecordRoadmapSnapshotIntent ensures even snapshot-only transitions retain
// recovery evidence before the canonical snapshot advances.
func (s *MarkdownStore) RecordRoadmapSnapshotIntent(project, targetHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadRoadmapRecoveryLocked(project)
	if errors.Is(err, os.ErrNotExist) {
		rec = roadmapSyncRecovery{Version: 1, TargetHash: targetHash}
	} else if err != nil {
		return err
	}
	if rec.TargetHash != targetHash {
		return fmt.Errorf("pending roadmap recovery for %s", project)
	}
	return s.saveRoadmapRecoveryLocked(project, rec)
}

func (s *MarkdownStore) saveRoadmapRecoveryLocked(project string, rec roadmapSyncRecovery) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.snapshotsDir(project), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(s.roadmapRecoveryPath(project), data, 0o644)
}

// UpdateRoadmapTicket durably records intended field changes under the same store
// mutex as the canonical write. The record survives ticket/index/snapshot errors.
func (s *MarkdownStore) UpdateRoadmapTicket(project, targetHash, id string, mutate func(*model.Ticket) error) (model.Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadRoadmapRecoveryLocked(project)
	if errors.Is(err, os.ErrNotExist) {
		rec = roadmapSyncRecovery{Version: 1, TargetHash: targetHash}
	} else if err != nil {
		return model.Ticket{}, err
	}
	if rec.TargetHash != targetHash {
		return model.Ticket{}, fmt.Errorf("pending roadmap recovery for %s", project)
	}
	return s.updateTicketLocked(id, func(t *model.Ticket) error {
		if t.Project != project || t.Kind != model.KindRoadmap {
			return fmt.Errorf("invalid roadmap recovery ticket %s", id)
		}
		before := roadmapFields(*t)
		if err := mutate(t); err != nil {
			return err
		}
		found := false
		for i := range rec.Changes {
			if rec.Changes[i].TicketID == id {
				// A second key may resolve to this ticket. Keep every prior
				// intent: a crash can leave any of those canonical images.
				rec.Changes[i].Intermediate = append(rec.Changes[i].Intermediate, rec.Changes[i].After)
				rec.Changes[i].After = roadmapFields(*t)
				found = true
				break
			}
		}
		if !found {
			rec.Changes = append(rec.Changes, roadmapSyncChange{TicketID: id, Before: before, After: roadmapFields(*t)})
		}
		return s.saveRoadmapRecoveryLocked(project, rec)
	})
}

// RecoverRoadmapSync rolls back an interrupted reconciliation unless its target
// snapshot was committed. It leaves evidence until the caller repairs SQLite.
// A field differing from both images is ambiguous: refuse instead of clobbering
// a newer edit. Fields already restored are safe to retry after another failure.
func (s *MarkdownStore) RecoverRoadmapSync(project string) ([]model.Ticket, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadRoadmapRecoveryLocked(project)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	committed := false
	data, err := os.ReadFile(filepath.Join(s.snapshotsDir(project), "roadmap.json"))
	if err == nil {
		var snap model.RoadmapSnapshot
		if err := json.Unmarshal(data, &snap); err != nil {
			return nil, true, err
		}
		committed = snap.ContentHash == rec.TargetHash
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, true, err
	}
	var tickets []model.Ticket
	for i := len(rec.Changes) - 1; i >= 0; i-- {
		change := rec.Changes[i]
		dir, err := s.findTicketDirLocked(change.TicketID)
		if err != nil {
			return nil, true, err
		}
		tk, err := readTicketMarkdown(filepath.Join(dir, "ticket.md"))
		if err != nil {
			return nil, true, err
		}
		if err := attachRequestRecord(dir, &tk); err != nil {
			return nil, true, err
		}
		if tk.Project != project || tk.Kind != model.KindRoadmap {
			return nil, true, fmt.Errorf("invalid roadmap recovery ticket %s", change.TicketID)
		}
		if !committed {
			before := roadmapFields(tk)
			if err := restoreRoadmapFields(&tk, change); err != nil {
				return nil, true, fmt.Errorf("recover roadmap ticket %s: %w", change.TicketID, err)
			}
			after := roadmapFields(tk)
			if before.Title != after.Title || before.Body != after.Body || before.Status != after.Status || before.Priority != after.Priority || !maps.Equal(before.Context, after.Context) {
				tk, err = s.updateTicketLocked(change.TicketID, func(t *model.Ticket) error {
					return restoreRoadmapFields(t, change)
				})
			}
		}
		if err != nil {
			return nil, true, fmt.Errorf("recover roadmap ticket %s: %w", change.TicketID, err)
		}
		tickets = append(tickets, tk)
	}
	return tickets, true, nil
}
func restoreRoadmapFields(t *model.Ticket, c roadmapSyncChange) error {
	images := append([]roadmapSyncFields{c.After}, c.Intermediate...)
	for _, f := range []struct {
		name  string
		value *string
		get   func(roadmapSyncFields) string
	}{
		{"title", &t.Title, func(s roadmapSyncFields) string { return s.Title }},
		{"body", &t.Body, func(s roadmapSyncFields) string { return s.Body }},
		{"status", &t.Status, func(s roadmapSyncFields) string { return s.Status }},
		{"priority", &t.Priority, func(s roadmapSyncFields) string { return s.Priority }},
	} {
		before := f.get(c.Before)
		changed, matches := false, false
		for _, image := range images {
			value := f.get(image)
			changed = changed || value != before
			matches = matches || *f.value == value
		}
		if !changed || *f.value == before {
			continue
		}
		if !matches {
			return fmt.Errorf("ambiguous %s; preserve canonical edit and recovery record", f.name)
		}
		*f.value = before
	}
	keys := maps.Clone(c.Before.Context)
	if keys == nil {
		keys = make(map[string]string)
	}
	for _, image := range images {
		maps.Copy(keys, image.Context)
	}
	for k := range keys {
		before, bok := c.Before.Context[k]
		current, cok := t.Context[k]
		changed, matches := false, false
		for _, image := range images {
			after, aok := image.Context[k]
			changed = changed || before != after || bok != aok
			matches = matches || (current == after && cok == aok)
		}
		if !changed || (current == before && cok == bok) {
			continue
		}
		if !matches {
			return fmt.Errorf("ambiguous context.%s; preserve canonical edit and recovery record", k)
		}
		if bok {
			if t.Context == nil {
				t.Context = make(map[string]string)
			}
			t.Context[k] = before
		} else {
			delete(t.Context, k)
		}
	}
	return nil
}

// ClearRoadmapRecovery is called only after canonical recovery and index repair,
// or after both canonical snapshot and index have successfully committed.
func (s *MarkdownStore) ClearRoadmapRecovery(project string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureAdoptedLocked(project); err != nil {
		return err
	}
	err := os.Remove(s.roadmapRecoveryPath(project))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

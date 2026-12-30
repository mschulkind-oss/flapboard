package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"gopkg.in/yaml.v3"
)

// Architecture and invariants: docs/reference/github-pr-lifecycle.md

const prActionsDir = ".pr_actions"

func (s *MarkdownStore) prActionsPath() string {
	return filepath.Join(s.root, prActionsDir)
}

func normalizePRActionID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, "/\\.") {
		return "", fmt.Errorf("%w: invalid pr action ID %q", ErrNotFound, id)
	}
	return strings.ToUpper(id), nil
}

// CreatePRAction validates and atomically persists a new PRAction under
// <store>/.pr_actions/PA-<N>.yaml.
func (s *MarkdownStore) CreatePRAction(a model.PRAction) (model.PRAction, error) {
	if err := a.Validate(); err != nil {
		return model.PRAction{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	dir := s.prActionsPath()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return model.PRAction{}, fmt.Errorf("create pr_actions dir: %w", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return model.PRAction{}, fmt.Errorf("read pr_actions dir: %w", err)
	}
	maxSeq := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		base := strings.TrimSuffix(e.Name(), ".yaml")
		if numStr, ok := strings.CutPrefix(strings.ToUpper(base), "PA-"); ok {
			if n, convErr := strconv.Atoi(numStr); convErr == nil && n > maxSeq {
				maxSeq = n
			}
		}
	}

	now := time.Now().UTC()
	a.ID = fmt.Sprintf("PA-%d", maxSeq+1)
	if a.Status == "" {
		a.Status = model.PRActionPendingApproval
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	a.UpdatedAt = now

	raw, err := yaml.Marshal(a)
	if err != nil {
		return model.PRAction{}, fmt.Errorf("marshal pr action: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, a.ID+".yaml"), raw, 0o644); err != nil {
		return model.PRAction{}, err
	}
	return a, nil
}

// GetPRAction loads a single PRAction by ID (case-insensitive).
func (s *MarkdownStore) GetPRAction(id string) (model.PRAction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getPRActionLocked(id)
}

func (s *MarkdownStore) getPRActionLocked(id string) (model.PRAction, error) {
	norm, err := normalizePRActionID(id)
	if err != nil {
		return model.PRAction{}, err
	}
	path := filepath.Join(s.prActionsPath(), norm+".yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return model.PRAction{}, fmt.Errorf("%w: pr action %s", ErrNotFound, norm)
		}
		return model.PRAction{}, fmt.Errorf("read pr action %s: %w", norm, err)
	}
	var a model.PRAction
	if err := yaml.Unmarshal(raw, &a); err != nil {
		return model.PRAction{}, fmt.Errorf("parse pr action %s: %w", norm, err)
	}
	if a.ID != "" && a.ID != norm {
		return model.PRAction{}, fmt.Errorf("parse pr action %s: id %q does not match file", norm, a.ID)
	}
	if a.UnknownYAML, err = unknownTopLevelYAML(raw, yamlKnownKeys(model.PRAction{})); err != nil {
		return model.PRAction{}, fmt.Errorf("parse pr action %s: %w", norm, err)
	}
	if a.ID == "" {
		a.ID = norm
	}
	return a, nil
}

// ListPRActions returns all PRActions, optionally filtered by ticketID and/or status.
func (s *MarkdownStore) ListPRActions(ticketID, status string) ([]model.PRAction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listPRActionsLocked(ticketID, status)
}

func (s *MarkdownStore) listPRActionsLocked(ticketID, status string) ([]model.PRAction, error) {
	dir := s.prActionsPath()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read pr_actions dir: %w", err)
	}

	ticketID = strings.ToUpper(strings.TrimSpace(ticketID))
	status = strings.ToLower(strings.TrimSpace(status))
	var out []model.PRAction
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var a model.PRAction
		if err := yaml.Unmarshal(raw, &a); err != nil {
			continue
		}
		if ticketID != "" && !strings.EqualFold(a.TicketID, ticketID) {
			continue
		}
		if status != "" && strings.ToLower(a.Status) != status {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// UpdatePRAction atomically mutates a PRAction on disk under the store mutex.
func (s *MarkdownStore) UpdatePRAction(id string, mutate func(*model.PRAction) error) (model.PRAction, error) {
	norm, err := normalizePRActionID(id)
	if err != nil {
		return model.PRAction{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	a, err := s.getPRActionLocked(norm)
	if err != nil {
		return model.PRAction{}, err
	}
	if err := mutate(&a); err != nil {
		return model.PRAction{}, err
	}
	if a.ID != norm {
		return model.PRAction{}, fmt.Errorf("update pr action %s: id is immutable", norm)
	}
	if err := a.Validate(); err != nil {
		return model.PRAction{}, err
	}
	a.UpdatedAt = time.Now().UTC()
	raw, err := marshalYAMLPreserving(a, a.UnknownYAML)
	if err != nil {
		return model.PRAction{}, fmt.Errorf("marshal pr action: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(s.prActionsPath(), norm+".yaml"), raw, 0o644); err != nil {
		return model.PRAction{}, err
	}
	return a, nil
}

// StalePendingPRActions atomically marks all pending SHA-pinned PRActions for
// ticketID as stale and returns the updated records.
func (s *MarkdownStore) StalePendingPRActions(ticketID string) ([]model.PRAction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pending, err := s.listPRActionsLocked(ticketID, model.PRActionPendingApproval)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	var staled []model.PRAction
	for _, a := range pending {
		if !a.IsSHAPinned() {
			continue
		}
		a.Status = model.PRActionStale
		a.UpdatedAt = now
		raw, err := yaml.Marshal(a)
		if err != nil {
			return nil, fmt.Errorf("marshal pr action %s: %w", a.ID, err)
		}
		if err := writeFileAtomic(filepath.Join(s.prActionsPath(), a.ID+".yaml"), raw, 0o644); err != nil {
			return nil, err
		}
		staled = append(staled, a)
	}
	return staled, nil
}

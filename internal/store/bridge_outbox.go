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

const bridgeOutboxDir = ".bridge_outbox"

func (s *MarkdownStore) outboxDir() string {
	return filepath.Join(s.root, bridgeOutboxDir)
}

func normalizeBridgeOutboxID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, "/\\.") {
		return "", fmt.Errorf("%w: invalid bridge outbox ID %q", ErrNotFound, id)
	}
	return strings.ToUpper(id), nil
}

// CreateBridgeOutboxItem persists a new BridgeOutboxItem under <store>/.bridge_outbox/BO-<N>.yaml.
func (s *MarkdownStore) CreateBridgeOutboxItem(p model.BridgeOutboxItem) (model.BridgeOutboxItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := s.outboxDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return model.BridgeOutboxItem{}, fmt.Errorf("create bridge outbox dir: %w", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return model.BridgeOutboxItem{}, fmt.Errorf("read bridge outbox dir: %w", err)
	}
	maxSeq := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		base := strings.TrimSuffix(e.Name(), ".yaml")
		if numStr, ok := strings.CutPrefix(strings.ToUpper(base), "BO-"); ok {
			if n, convErr := strconv.Atoi(numStr); convErr == nil && n > maxSeq {
				maxSeq = n
			}
		}
	}

	now := time.Now().UTC()
	p.ID = fmt.Sprintf("BO-%d", maxSeq+1)
	if p.Status == "" {
		p.Status = model.BridgeOutboxPending
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now

	raw, err := yaml.Marshal(p)
	if err != nil {
		return model.BridgeOutboxItem{}, fmt.Errorf("marshal bridge outbox item: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, p.ID+".yaml"), raw, 0o644); err != nil {
		return model.BridgeOutboxItem{}, err
	}
	return p, nil
}

// GetBridgeOutboxItem loads a single BridgeOutboxItem by ID (case-insensitive).
func (s *MarkdownStore) GetBridgeOutboxItem(id string) (model.BridgeOutboxItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getBridgeOutboxItemLocked(id)
}

func (s *MarkdownStore) getBridgeOutboxItemLocked(id string) (model.BridgeOutboxItem, error) {
	norm, err := normalizeBridgeOutboxID(id)
	if err != nil {
		return model.BridgeOutboxItem{}, err
	}
	path := filepath.Join(s.outboxDir(), norm+".yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return model.BridgeOutboxItem{}, fmt.Errorf("%w: bridge outbox item %s", ErrNotFound, norm)
		}
		return model.BridgeOutboxItem{}, fmt.Errorf("read bridge outbox item %s: %w", norm, err)
	}
	var p model.BridgeOutboxItem
	if err := yaml.Unmarshal(raw, &p); err != nil {
		return model.BridgeOutboxItem{}, fmt.Errorf("parse bridge outbox item %s: %w", norm, err)
	}
	if p.ID != "" && p.ID != norm {
		return model.BridgeOutboxItem{}, fmt.Errorf("parse bridge outbox item %s: id %q does not match file", norm, p.ID)
	}
	if p.UnknownYAML, err = unknownTopLevelYAML(raw, yamlKnownKeys(model.BridgeOutboxItem{})); err != nil {
		return model.BridgeOutboxItem{}, fmt.Errorf("parse bridge outbox item %s: %w", norm, err)
	}
	if p.ID == "" {
		p.ID = norm
	}
	return p, nil
}

// ListBridgeOutboxItems returns all BridgeOutboxItems, optionally filtered by status.
func (s *MarkdownStore) ListBridgeOutboxItems(status string) ([]model.BridgeOutboxItem, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := s.outboxDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read bridge outbox dir: %w", err)
	}

	status = strings.ToLower(strings.TrimSpace(status))
	var out []model.BridgeOutboxItem
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var p model.BridgeOutboxItem
		if err := yaml.Unmarshal(raw, &p); err != nil {
			continue
		}
		if status != "" && strings.ToLower(p.Status) != status {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// UpdateBridgeOutboxItem atomically mutates a BridgeOutboxItem on disk under the store mutex.
func (s *MarkdownStore) UpdateBridgeOutboxItem(id string, mutate func(*model.BridgeOutboxItem) error) (model.BridgeOutboxItem, error) {
	norm, err := normalizeBridgeOutboxID(id)
	if err != nil {
		return model.BridgeOutboxItem{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	p, err := s.getBridgeOutboxItemLocked(norm)
	if err != nil {
		return model.BridgeOutboxItem{}, err
	}
	if err := mutate(&p); err != nil {
		return model.BridgeOutboxItem{}, err
	}
	if p.ID != norm {
		return model.BridgeOutboxItem{}, fmt.Errorf("update bridge outbox item %s: id is immutable", norm)
	}
	p.UpdatedAt = time.Now().UTC()
	raw, err := marshalYAMLPreserving(p, p.UnknownYAML)
	if err != nil {
		return model.BridgeOutboxItem{}, fmt.Errorf("marshal bridge outbox item: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(s.outboxDir(), norm+".yaml"), raw, 0o644); err != nil {
		return model.BridgeOutboxItem{}, err
	}
	return p, nil
}

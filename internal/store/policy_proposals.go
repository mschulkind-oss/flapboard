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

const policyProposalsDir = ".policy_proposals"

func (s *MarkdownStore) proposalsDir() string {
	return filepath.Join(s.root, policyProposalsDir)
}

func normalizeProposalID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, "/\\.") {
		return "", fmt.Errorf("%w: invalid proposal ID %q", ErrNotFound, id)
	}
	return strings.ToUpper(id), nil
}

// CreatePolicyProposal persists a new PolicyProposal under <store>/.policy_proposals/PP-<N>.yaml.
func (s *MarkdownStore) CreatePolicyProposal(p model.PolicyProposal) (model.PolicyProposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := s.proposalsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return model.PolicyProposal{}, fmt.Errorf("create proposals dir: %w", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return model.PolicyProposal{}, fmt.Errorf("read proposals dir: %w", err)
	}
	maxSeq := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		base := strings.TrimSuffix(e.Name(), ".yaml")
		if numStr, ok := strings.CutPrefix(strings.ToUpper(base), "PP-"); ok {
			if n, convErr := strconv.Atoi(numStr); convErr == nil && n > maxSeq {
				maxSeq = n
			}
		}
	}

	now := time.Now().UTC()
	p.ID = fmt.Sprintf("PP-%d", maxSeq+1)
	if p.Status == "" {
		p.Status = model.PolicyProposalPending
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = now
	}
	p.UpdatedAt = now

	raw, err := yaml.Marshal(p)
	if err != nil {
		return model.PolicyProposal{}, fmt.Errorf("marshal policy proposal: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, p.ID+".yaml"), raw, 0o644); err != nil {
		return model.PolicyProposal{}, err
	}
	return p, nil
}

// GetPolicyProposal loads a single PolicyProposal by ID (case-insensitive).
func (s *MarkdownStore) GetPolicyProposal(id string) (model.PolicyProposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getPolicyProposalLocked(id)
}

func (s *MarkdownStore) getPolicyProposalLocked(id string) (model.PolicyProposal, error) {
	norm, err := normalizeProposalID(id)
	if err != nil {
		return model.PolicyProposal{}, err
	}
	path := filepath.Join(s.proposalsDir(), norm+".yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return model.PolicyProposal{}, fmt.Errorf("%w: proposal %s", ErrNotFound, norm)
		}
		return model.PolicyProposal{}, fmt.Errorf("read proposal %s: %w", norm, err)
	}
	var p model.PolicyProposal
	if err := yaml.Unmarshal(raw, &p); err != nil {
		return model.PolicyProposal{}, fmt.Errorf("parse proposal %s: %w", norm, err)
	}
	if p.ID != "" && p.ID != norm {
		return model.PolicyProposal{}, fmt.Errorf("parse proposal %s: id %q does not match file", norm, p.ID)
	}
	if p.UnknownYAML, err = unknownTopLevelYAML(raw, yamlKnownKeys(model.PolicyProposal{})); err != nil {
		return model.PolicyProposal{}, fmt.Errorf("parse proposal %s: %w", norm, err)
	}
	if p.ID == "" {
		p.ID = norm
	}
	return p, nil
}

// ListPolicyProposals returns all PolicyProposals, optionally filtered by status.
func (s *MarkdownStore) ListPolicyProposals(status string) ([]model.PolicyProposal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	dir := s.proposalsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read proposals dir: %w", err)
	}

	status = strings.ToLower(strings.TrimSpace(status))
	var out []model.PolicyProposal
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".yaml") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var p model.PolicyProposal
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

// UpdatePolicyProposal atomically mutates a PolicyProposal on disk under the store mutex.
func (s *MarkdownStore) UpdatePolicyProposal(id string, mutate func(*model.PolicyProposal) error) (model.PolicyProposal, error) {
	norm, err := normalizeProposalID(id)
	if err != nil {
		return model.PolicyProposal{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	p, err := s.getPolicyProposalLocked(norm)
	if err != nil {
		return model.PolicyProposal{}, err
	}
	if err := mutate(&p); err != nil {
		return model.PolicyProposal{}, err
	}
	if p.ID != norm {
		return model.PolicyProposal{}, fmt.Errorf("update proposal %s: id is immutable", norm)
	}
	p.UpdatedAt = time.Now().UTC()
	raw, err := marshalYAMLPreserving(p, p.UnknownYAML)
	if err != nil {
		return model.PolicyProposal{}, fmt.Errorf("marshal policy proposal: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(s.proposalsDir(), norm+".yaml"), raw, 0o644); err != nil {
		return model.PolicyProposal{}, err
	}
	return p, nil
}

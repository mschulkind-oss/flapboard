package store

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// judgmentRequestsFile is the canonical per-ticket sidecar. Older binaries never touch it.
const judgmentRequestsFile = "judgment-requests.yaml"

// readJudgmentRequestsFile parses <ticketDir>/judgment-requests.yaml. An absent file is an empty
// history; any malformed, unknown-key, duplicate, or invalid record fails closed with an error.
// Records are returned oldest-first by sequence number.
func readJudgmentRequestsFile(ticketDir string) ([]model.JudgmentRequest, error) {
	raw, err := os.ReadFile(filepath.Join(ticketDir, judgmentRequestsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var recs []model.JudgmentRequest
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&recs); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", judgmentRequestsFile, err)
	}
	// Exactly one YAML document is allowed; trailing documents or content fail closed.
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: trailing content after the judgment list", judgmentRequestsFile)
	}
	seen := make(map[string]bool, len(recs))
	for _, rec := range recs {
		if err := model.ValidateJudgmentRequest(rec); err != nil {
			return nil, fmt.Errorf("%s: %w", judgmentRequestsFile, err)
		}
		if seen[rec.ID] {
			return nil, fmt.Errorf("%s: duplicate judgment request %s", judgmentRequestsFile, rec.ID)
		}
		seen[rec.ID] = true
	}
	sort.Slice(recs, func(i, j int) bool {
		a, _ := model.JudgmentRequestSeq(recs[i].ID)
		b, _ := model.JudgmentRequestSeq(recs[j].ID)
		return a < b
	})
	return recs, nil
}

// writeJudgmentRequestsLocked validates and atomically writes the full sidecar list.
func writeJudgmentRequestsLocked(ticketDir string, recs []model.JudgmentRequest) error {
	seen := make(map[string]bool, len(recs))
	for _, rec := range recs {
		if err := model.ValidateJudgmentRequest(rec); err != nil {
			return err
		}
		if seen[rec.ID] {
			return fmt.Errorf("%s: duplicate judgment request %s", judgmentRequestsFile, rec.ID)
		}
		seen[rec.ID] = true
	}
	if recs == nil {
		recs = []model.JudgmentRequest{}
	}
	data, err := yaml.Marshal(recs)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(ticketDir, judgmentRequestsFile), data, 0o644)
}

// GetJudgmentRequests returns the ticket's judgment history oldest-first. It returns nil when no
// sidecar exists and an error (never an empty history) when the sidecar is malformed.
func (s *MarkdownStore) GetJudgmentRequests(id string) ([]model.JudgmentRequest, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return nil, err
	}
	return readJudgmentRequestsFile(dir)
}

// CreateJudgmentRequest allocates the next sequential "JR-<N>" ID for the ticket and appends rec
// as pending. check runs under the store mutex against the current history and may refuse the
// write; a refusal or invalid record leaves the sidecar untouched.
func (s *MarkdownStore) CreateJudgmentRequest(id string, rec model.JudgmentRequest, check func(existing []model.JudgmentRequest) error) (model.JudgmentRequest, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return model.JudgmentRequest{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return model.JudgmentRequest{}, err
	}
	existing, err := readJudgmentRequestsFile(dir)
	if err != nil {
		return model.JudgmentRequest{}, err
	}
	if check != nil {
		snapshot := append([]model.JudgmentRequest(nil), existing...)
		if err := check(snapshot); err != nil {
			return model.JudgmentRequest{}, err
		}
	}
	next := 1
	for _, e := range existing {
		if n, _ := model.JudgmentRequestSeq(e.ID); n >= next {
			next = n + 1
		}
	}
	rec.ID = fmt.Sprintf("JR-%d", next)
	rec.Status = model.JudgmentStatusPending
	rec.DecidedBy, rec.DecidedAt, rec.DecisionNote = "", time.Time{}, ""
	if err := model.ValidateJudgmentRequest(rec); err != nil {
		return model.JudgmentRequest{}, err
	}
	out := append(existing, rec)
	if err := writeJudgmentRequestsLocked(dir, out); err != nil {
		return model.JudgmentRequest{}, err
	}
	return rec, nil
}

// UpdateJudgmentRequest applies mutate to one existing record under the store mutex and writes the
// sidecar atomically. mutate receives a private copy of the full history so callers can re-check
// other records without aliasing the store's data. mutate may not change the record's ID.
func (s *MarkdownStore) UpdateJudgmentRequest(id, requestID string, mutate func(rec *model.JudgmentRequest, all []model.JudgmentRequest) error) (model.JudgmentRequest, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return model.JudgmentRequest{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return model.JudgmentRequest{}, err
	}
	recs, err := readJudgmentRequestsFile(dir)
	if err != nil {
		return model.JudgmentRequest{}, err
	}
	idx := -1
	for i := range recs {
		if recs[i].ID == requestID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return model.JudgmentRequest{}, ErrNotFound
	}
	updated := recs[idx]
	snapshot := append([]model.JudgmentRequest(nil), recs...)
	if err := mutate(&updated, snapshot); err != nil {
		return model.JudgmentRequest{}, err
	}
	if updated.ID != requestID {
		return model.JudgmentRequest{}, fmt.Errorf("judgment request %s: ID cannot change to %q", requestID, updated.ID)
	}
	recs[idx] = updated
	if err := writeJudgmentRequestsLocked(dir, recs); err != nil {
		return model.JudgmentRequest{}, err
	}
	return updated, nil
}

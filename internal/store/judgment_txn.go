package store

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"gopkg.in/yaml.v3"
)

// UpdateTicketWithJudgments runs fn against the current ticket and its judgment history under one
// store mutex. fn may mutate both copies it receives. Nothing is written when fn returns an error.
// On success the sidecar is written first (when changed) and then ticket.md (when changed). If the
// ticket write fails after the sidecar was written, the prior sidecar is restored; a restore failure
// is joined into the returned error and never discarded.
func (s *MarkdownStore) UpdateTicketWithJudgments(id string, fn func(t *model.Ticket, recs *[]model.JudgmentRequest) error) (model.Ticket, []model.JudgmentRequest, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	t, err := readTicketMarkdown(filepath.Join(dir, "ticket.md"))
	if err != nil {
		return model.Ticket{}, nil, err
	}
	if err := attachRequestRecord(dir, &t); err != nil {
		return model.Ticket{}, nil, err
	}
	before, err := readJudgmentRequestsFile(dir)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	// Snapshot canonical bytes before fn runs: fn may mutate nested slices or maps in place, which
	// a shallow copy would share and hide from a change check.
	ticketBefore, err := marshalTicketMarkdown(t)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	sidecarBefore, err := yaml.Marshal(before)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	sidecarPath := filepath.Join(dir, judgmentRequestsFile)
	_, statErr := os.Stat(sidecarPath)
	sidecarExisted := statErr == nil
	if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return model.Ticket{}, nil, statErr
	}
	work := append([]model.JudgmentRequest(nil), before...)
	if err := fn(&t, &work); err != nil {
		return model.Ticket{}, nil, err
	}
	ticketAfter, err := marshalTicketMarkdown(t)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	sidecarAfter, err := yaml.Marshal(work)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	ticketChanged := !bytes.Equal(ticketBefore, ticketAfter)
	sidecarChanged := !bytes.Equal(sidecarBefore, sidecarAfter)
	if sidecarChanged {
		if err := writeJudgmentRequestsLocked(dir, work); err != nil {
			return model.Ticket{}, nil, err
		}
	}
	if ticketChanged {
		updated, err := s.updateTicketLocked(canonical, func(dst *model.Ticket) error {
			*dst = t
			return nil
		})
		if err != nil {
			if sidecarChanged {
				if rerr := restoreJudgmentSidecar(dir, before, sidecarExisted); rerr != nil {
					return model.Ticket{}, nil, errors.Join(err, fmt.Errorf("restore judgment requests for %s: %w", canonical, rerr))
				}
			}
			return model.Ticket{}, nil, err
		}
		t = updated
	}
	return t, work, nil
}

// restoreJudgmentSidecar puts the sidecar back as it was before a failed transaction. A sidecar
// created by the transaction is removed, not left behind as an empty list.
func restoreJudgmentSidecar(dir string, before []model.JudgmentRequest, existed bool) error {
	if !existed {
		if err := os.Remove(filepath.Join(dir, judgmentRequestsFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	return writeJudgmentRequestsLocked(dir, before)
}

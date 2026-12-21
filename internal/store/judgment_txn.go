package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"

	"github.com/mschulkind-oss/flapboard/internal/model"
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
	origTicket := t
	work := append([]model.JudgmentRequest(nil), before...)
	if err := fn(&t, &work); err != nil {
		return model.Ticket{}, nil, err
	}
	ticketChanged := !reflect.DeepEqual(origTicket, t)
	sidecarChanged := !reflect.DeepEqual(before, work)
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
				if rerr := writeJudgmentRequestsLocked(dir, before); rerr != nil {
					return model.Ticket{}, nil, errors.Join(err, fmt.Errorf("restore judgment requests for %s: %w", canonical, rerr))
				}
			}
			return model.Ticket{}, nil, err
		}
		t = updated
	}
	return t, work, nil
}

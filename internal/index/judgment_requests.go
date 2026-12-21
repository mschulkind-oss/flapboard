package index

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// judgmentTimeLayout is fixed-width UTC so lexical ORDER BY requested_at matches chronological order.
const judgmentTimeLayout = "2006-01-02T15:04:05.000000000Z"

// PendingJudgmentRequest is one pending request with the ticket and project it currently belongs to.
type PendingJudgmentRequest struct {
	TicketID string
	Project  string
	Request  model.JudgmentRequest
}

// formatJudgmentTime stores zero times as empty text so decided fields stay absent while pending.
func formatJudgmentTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(judgmentTimeLayout)
}

func parseJudgmentTime(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	return time.Parse(judgmentTimeLayout, raw)
}

// replaceJudgmentRequestsTx makes the ticket's rows exactly equal to the canonical history. Live
// writes and Rebuild share it so both paths produce identical rows.
func replaceJudgmentRequestsTx(tx *sql.Tx, ticketID, project string, recs []model.JudgmentRequest) error {
	if _, err := tx.Exec(`DELETE FROM judgment_requests WHERE ticket_id = ?`, ticketID); err != nil {
		return err
	}
	for _, rec := range recs {
		if _, err := tx.Exec(`INSERT INTO judgment_requests (ticket_id, id, project, action, status, requester, summary, recommendation, requested_at, decided_by, decided_at, decision_note) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			ticketID, rec.ID, project, rec.Action, rec.Status, rec.Requester, rec.Summary, rec.Recommendation,
			formatJudgmentTime(rec.RequestedAt), rec.DecidedBy, formatJudgmentTime(rec.DecidedAt), rec.DecisionNote); err != nil {
			return fmt.Errorf("insert judgment request %s: %w", rec.ID, err)
		}
	}
	return nil
}

// ReplaceJudgmentRequests atomically sets a ticket's judgment rows to the given canonical history.
// Callers pass the full sidecar after every canonical write, so the index never drifts from it.
func (idx *Index) ReplaceJudgmentRequests(ticketID, project string, recs []model.JudgmentRequest) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := replaceJudgmentRequestsTx(tx, ticketID, project, recs); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	idx.maybeCheckpointLocked()
	return nil
}

// ListJudgmentRequests returns a ticket's indexed judgment rows in canonical sequence order.
func (idx *Index) ListJudgmentRequests(ticketID string) ([]model.JudgmentRequest, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	rows, err := idx.db.Query(`SELECT id, action, status, requester, summary, recommendation, requested_at, decided_by, decided_at, decision_note FROM judgment_requests WHERE ticket_id = ? ORDER BY CAST(substr(id, 4) AS INTEGER), id`, ticketID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]model.JudgmentRequest, 0)
	for rows.Next() {
		rec, err := scanJudgmentRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ListPendingJudgmentRequests returns pending requests in the given projects, oldest-first by
// requested_at, then ticket ID, then request ID. Filtering happens in SQL before any caller limit,
// so an earlier cap can never starve a later project. An empty allowlist returns nothing.
func (idx *Index) ListPendingJudgmentRequests(projects []string) ([]PendingJudgmentRequest, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	scope, args := inClause("project", projects)
	rows, err := idx.db.Query(`SELECT ticket_id, project, id, action, status, requester, summary, recommendation, requested_at, decided_by, decided_at, decision_note FROM judgment_requests WHERE status = 'pending' AND `+scope+` ORDER BY requested_at ASC, ticket_id ASC, id ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]PendingJudgmentRequest, 0)
	for rows.Next() {
		var ticketID, project string
		var rec model.JudgmentRequest
		var requestedAt, decidedAt string
		if err := rows.Scan(&ticketID, &project, &rec.ID, &rec.Action, &rec.Status, &rec.Requester, &rec.Summary, &rec.Recommendation, &requestedAt, &rec.DecidedBy, &decidedAt, &rec.DecisionNote); err != nil {
			return nil, err
		}
		if rec.RequestedAt, err = parseJudgmentTime(requestedAt); err != nil {
			return nil, err
		}
		if rec.DecidedAt, err = parseJudgmentTime(decidedAt); err != nil {
			return nil, err
		}
		out = append(out, PendingJudgmentRequest{TicketID: ticketID, Project: project, Request: rec})
	}
	return out, rows.Err()
}

// rekeyJudgmentRequestsTx moves a ticket's judgment rows to its new canonical ID and project. Any
// rows already stored under the destination ID are stale and are dropped first.
func rekeyJudgmentRequestsTx(tx *sql.Tx, oldID string, moved model.Ticket) error {
	if _, err := tx.Exec(`DELETE FROM judgment_requests WHERE ticket_id = ? AND ticket_id <> ?`, moved.ID, oldID); err != nil {
		return err
	}
	_, err := tx.Exec(`UPDATE judgment_requests SET ticket_id = ?, project = ? WHERE ticket_id = ?`, moved.ID, moved.Project, oldID)
	return err
}

func scanJudgmentRequest(s scanner) (model.JudgmentRequest, error) {
	var rec model.JudgmentRequest
	var requestedAt, decidedAt string
	if err := s.Scan(&rec.ID, &rec.Action, &rec.Status, &rec.Requester, &rec.Summary, &rec.Recommendation, &requestedAt, &rec.DecidedBy, &decidedAt, &rec.DecisionNote); err != nil {
		return rec, err
	}
	var err error
	if rec.RequestedAt, err = parseJudgmentTime(requestedAt); err != nil {
		return rec, err
	}
	if rec.DecidedAt, err = parseJudgmentTime(decidedAt); err != nil {
		return rec, err
	}
	return rec, nil
}

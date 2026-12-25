package index

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// AttentionOptions configures ListAttentionWithOptions.
type AttentionOptions struct {
	IncludeResolved bool
	IncludeDeferred bool
	VisibleBlocker  func(string) bool
	Now             time.Time
}

// AttentionListResult is the evaluated attention queue plus the count of actively deferred items hidden.
type AttentionListResult struct {
	Items         []model.AttentionItem
	DeferredCount int
}

// ListAttentionWithOptions computes the project-keyed attention queue with optional blocker filtering
// and revision-scoped deferral visibility.
func (idx *Index) ListAttentionWithOptions(forProjects []string, opts AttentionOptions) (AttentionListResult, error) {
	seenProj := make(map[string]bool, len(forProjects))
	projs := make([]string, 0, len(forProjects))
	for _, p := range forProjects {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" && !seenProj[p] {
			seenProj[p] = true
			projs = append(projs, p)
		}
	}
	if len(projs) == 0 {
		return AttentionListResult{}, nil
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	// Rows are loaded under the index lock and the lock is released before evaluation,
	// so VisibleBlocker may safely read the index (e.g. Hub.GetTicket) without re-entering the lock.
	in, err := idx.loadBlockerAttentionInputs(projs, opts.IncludeResolved)
	if err != nil {
		return AttentionListResult{}, err
	}
	return evaluateBlockerAttentionWithOptions(in, projs, opts.IncludeResolved, opts.IncludeDeferred, opts.VisibleBlocker, now), nil
}

func nextDeferralGenTx(tx *sql.Tx) (uint64, error) {
	var raw string
	err := tx.QueryRow(`SELECT value FROM meta WHERE key = 'deferral_gen'`).Scan(&raw)
	var cur uint64
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read deferral_gen: %w", err)
	}
	if err == nil && raw != "" {
		parsed, perr := strconv.ParseUint(raw, 10, 64)
		if perr != nil {
			return 0, fmt.Errorf("parse deferral_gen: %w", perr)
		}
		cur = parsed
	}
	next := cur + 1
	if _, err := tx.Exec(`INSERT OR REPLACE INTO meta(key, value) VALUES('deferral_gen', ?)`, strconv.FormatUint(next, 10)); err != nil {
		return 0, fmt.Errorf("write deferral_gen: %w", err)
	}
	return next, nil
}

func ticketRevisionSnapshotTx(tx *sql.Tx, ticketID string) (updatedAt time.Time, maxCommentNum int, latestRelevantSeq int64, ok bool, err error) {
	var updatedRaw string
	err = tx.QueryRow(`SELECT updated_at FROM tickets WHERE id = ?`, ticketID).Scan(&updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, 0, 0, false, nil
	}
	if err != nil {
		return time.Time{}, 0, 0, false, fmt.Errorf("read ticket updated_at: %w", err)
	}
	updatedAt, err = time.Parse(time.RFC3339Nano, updatedRaw)
	if err != nil {
		return time.Time{}, 0, 0, false, fmt.Errorf("parse ticket updated_at: %w", err)
	}

	cRows, err := tx.Query(`SELECT id FROM comments WHERE ticket_id = ?`, ticketID)
	if err != nil {
		return time.Time{}, 0, 0, false, fmt.Errorf("read comment ids: %w", err)
	}
	for cRows.Next() {
		var cid string
		if serr := cRows.Scan(&cid); serr != nil {
			_ = cRows.Close()
			return time.Time{}, 0, 0, false, serr
		}
		if n, aerr := strconv.Atoi(strings.TrimPrefix(cid, "c")); aerr == nil && n > maxCommentNum {
			maxCommentNum = n
		}
	}
	if err := cRows.Err(); err != nil {
		_ = cRows.Close()
		return time.Time{}, 0, 0, false, err
	}
	_ = cRows.Close()

	err = tx.QueryRow(`
		SELECT COALESCE(MAX(seq), 0)
		FROM events
		WHERE ticket_id = ?
		  AND type NOT IN ('ticket.acked', 'ticket.watchers_changed', ?)`,
		ticketID, model.AttentionDeferralExpiredEventType,
	).Scan(&latestRelevantSeq)
	if err != nil {
		return time.Time{}, 0, 0, false, fmt.Errorf("read latest relevant seq: %w", err)
	}
	return updatedAt, maxCommentNum, latestRelevantSeq, true, nil
}

// UpsertAttentionDeferral atomically re-verifies that ticketID is still at (updatedAt, commentNum)
// under the event lock and writes an ephemeral deferral row bound to its current relevant event seq.
// Returns matched=false if the ticket changed or vanished concurrently.
func (idx *Index) UpsertAttentionDeferral(project, ticketID, revision string, updatedAt time.Time, commentNum int, deferredAt, expiresAt time.Time) (model.AttentionDeferral, bool, error) {
	project = strings.ToLower(strings.TrimSpace(project))
	idx.eventMu.Lock()
	defer idx.eventMu.Unlock()
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return model.AttentionDeferral{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	curUpdatedAt, curMaxCommentNum, deferredSeq, exists, err := ticketRevisionSnapshotTx(tx, ticketID)
	if err != nil {
		return model.AttentionDeferral{}, false, err
	}
	if !exists || !curUpdatedAt.Equal(updatedAt) || curMaxCommentNum != commentNum {
		return model.AttentionDeferral{}, false, nil
	}

	gen, err := nextDeferralGenTx(tx)
	if err != nil {
		return model.AttentionDeferral{}, false, err
	}

	def := model.AttentionDeferral{
		Project:     project,
		TicketID:    ticketID,
		Revision:    revision,
		UpdatedAt:   curUpdatedAt.UTC(),
		CommentNum:  curMaxCommentNum,
		DeferredSeq: deferredSeq,
		DeferredAt:  deferredAt.UTC(),
		ExpiresAt:   expiresAt.UTC(),
		Gen:         gen,
	}
	if _, err := tx.Exec(`
		INSERT OR REPLACE INTO attention_deferrals(
			project, ticket_id, revision, updated_at, comment_num, deferred_seq, deferred_at, expires_at, gen
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		def.Project,
		def.TicketID,
		def.Revision,
		def.UpdatedAt.Format(time.RFC3339Nano),
		def.CommentNum,
		def.DeferredSeq,
		def.DeferredAt.Format(time.RFC3339Nano),
		def.ExpiresAt.Format(time.RFC3339Nano),
		def.Gen,
	); err != nil {
		return model.AttentionDeferral{}, false, fmt.Errorf("upsert attention deferral: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return model.AttentionDeferral{}, false, err
	}
	idx.maybeCheckpointLocked()
	return def, true, nil
}

// DeleteAttentionDeferral removes any active deferral for (project, ticketID).
func (idx *Index) DeleteAttentionDeferral(project, ticketID string) (bool, error) {
	project = strings.ToLower(strings.TrimSpace(project))
	idx.mu.Lock()
	defer idx.mu.Unlock()

	res, err := idx.db.Exec(`DELETE FROM attention_deferrals WHERE project = ? AND ticket_id = ?`, project, ticketID)
	if err != nil {
		return false, fmt.Errorf("delete attention deferral: %w", err)
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		idx.maybeCheckpointLocked()
	}
	return n > 0, nil
}

// DeleteAttentionDeferralIfGen deletes (project, ticketID) only when its generation matches gen.
func (idx *Index) DeleteAttentionDeferralIfGen(project, ticketID string, gen uint64) error {
	project = strings.ToLower(strings.TrimSpace(project))
	idx.mu.Lock()
	defer idx.mu.Unlock()

	res, err := idx.db.Exec(`DELETE FROM attention_deferrals WHERE project = ? AND ticket_id = ? AND gen = ?`, project, ticketID, gen)
	if err != nil {
		return fmt.Errorf("delete attention deferral by gen: %w", err)
	}
	if n, _ := res.RowsAffected(); n > 0 {
		idx.maybeCheckpointLocked()
	}
	return nil
}

// ListAttentionDeferrals returns every persisted deferral row in flapboard.db (used on hub startup).
func (idx *Index) ListAttentionDeferrals() ([]model.AttentionDeferral, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	rows, err := idx.db.Query(`
		SELECT project, ticket_id, revision, updated_at, comment_num, deferred_seq, deferred_at, expires_at, gen
		FROM attention_deferrals
		ORDER BY expires_at ASC, project ASC, ticket_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list attention deferrals: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []model.AttentionDeferral
	for rows.Next() {
		d, err := scanAttentionDeferral(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func scanAttentionDeferral(scanner interface{ Scan(dest ...any) error }) (model.AttentionDeferral, error) {
	var d model.AttentionDeferral
	var updatedRaw, deferredRaw, expiresRaw string
	if err := scanner.Scan(
		&d.Project, &d.TicketID, &d.Revision,
		&updatedRaw, &d.CommentNum, &d.DeferredSeq,
		&deferredRaw, &expiresRaw, &d.Gen,
	); err != nil {
		return model.AttentionDeferral{}, err
	}
	var err error
	if d.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedRaw); err != nil {
		return model.AttentionDeferral{}, fmt.Errorf("parse deferral updated_at: %w", err)
	}
	if d.DeferredAt, err = time.Parse(time.RFC3339Nano, deferredRaw); err != nil {
		return model.AttentionDeferral{}, fmt.Errorf("parse deferral deferred_at: %w", err)
	}
	if d.ExpiresAt, err = time.Parse(time.RFC3339Nano, expiresRaw); err != nil {
		return model.AttentionDeferral{}, fmt.Errorf("parse deferral expires_at: %w", err)
	}
	return d, nil
}

// ExpireAttentionDeferral atomically claims (d.Project, d.TicketID, d.Gen), verifies the ticket
// has not moved past d's revision/sequence, and appends the ephemeral attention.deferral_expired
// event in the same SQLite transaction. Returns expired=false without writing an event if the
// deferral was already cancelled, renewed, acked, or superseded by a newer revision.
func (idx *Index) ExpireAttentionDeferral(d model.AttentionDeferral, ev model.Event) (model.Event, bool, error) {
	idx.eventMu.Lock()
	defer idx.eventMu.Unlock()
	committed, expired, err := idx.expireAttentionDeferral(d, ev)
	if err == nil && expired {
		idx.publish(committed)
	}
	return committed, expired, err
}

func (idx *Index) expireAttentionDeferral(d model.AttentionDeferral, ev model.Event) (model.Event, bool, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return model.Event{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(`DELETE FROM attention_deferrals WHERE project = ? AND ticket_id = ? AND gen = ?`,
		strings.ToLower(strings.TrimSpace(d.Project)), d.TicketID, d.Gen)
	if err != nil {
		return model.Event{}, false, fmt.Errorf("claim expired deferral: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return model.Event{}, false, nil
	}

	curUpdatedAt, curMaxCommentNum, curLatestRelevantSeq, exists, err := ticketRevisionSnapshotTx(tx, d.TicketID)
	if err != nil {
		return model.Event{}, false, err
	}
	if !exists || !curUpdatedAt.Equal(d.UpdatedAt) || curMaxCommentNum != d.CommentNum || curLatestRelevantSeq > d.DeferredSeq {
		// Stale row: commit its deletion without emitting any expiry event.
		if err := tx.Commit(); err != nil {
			return model.Event{}, false, err
		}
		idx.maybeCheckpointLocked()
		return model.Event{}, false, nil
	}

	ev.Epoch = idx.epoch
	committed, err := appendEventTx(tx, ev)
	if err != nil {
		return model.Event{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return model.Event{}, false, err
	}
	idx.maybeCheckpointLocked()
	return committed, true, nil
}

// deleteDeferralsForEventTx cleans up attention_deferrals invalidated by ev inside the mutation's transaction.
func deleteDeferralsForEventTx(tx *sql.Tx, ev model.Event) error {
	if ev.TicketID == "" || ev.Type == "ticket.watchers_changed" || ev.Type == model.AttentionDeferralExpiredEventType {
		return nil
	}
	if ev.Type == "ticket.acked" {
		proj := strings.ToLower(strings.TrimSpace(payloadString(ev.Payload, "acked_by")))
		if proj == "" {
			proj = model.CanonicalProject(ev.Actor)
		}
		if proj == "" {
			return nil
		}
		_, err := tx.Exec(`DELETE FROM attention_deferrals WHERE project = ? AND ticket_id = ?`, proj, ev.TicketID)
		return err
	}
	if ev.Seq > 0 {
		_, err := tx.Exec(`DELETE FROM attention_deferrals WHERE ticket_id = ? AND deferred_seq < ?`, ev.TicketID, ev.Seq)
		return err
	}
	_, err := tx.Exec(`DELETE FROM attention_deferrals WHERE ticket_id = ?`, ev.TicketID)
	return err
}

func loadAttentionDeferralsLocked(db *sql.DB, projs, ticketIDs []string) (map[string]map[string]model.AttentionDeferral, error) {
	out := make(map[string]map[string]model.AttentionDeferral)
	if len(projs) == 0 || len(ticketIDs) == 0 {
		return out, nil
	}
	for _, chunk := range chunkStrings(ticketIDs, sqlInChunk) {
		args := make([]any, 0, len(projs)+len(chunk))
		for _, p := range projs {
			args = append(args, p)
		}
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := db.Query(`
			SELECT project, ticket_id, revision, updated_at, comment_num, deferred_seq, deferred_at, expires_at, gen
			FROM attention_deferrals
			WHERE project IN (`+placeholders(len(projs))+`) AND ticket_id IN (`+placeholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("list attention deferrals: %w", err)
		}
		for rows.Next() {
			d, err := scanAttentionDeferral(rows)
			if err != nil {
				_ = rows.Close()
				return nil, err
			}
			if out[d.Project] == nil {
				out[d.Project] = make(map[string]model.AttentionDeferral)
			}
			out[d.Project][d.TicketID] = d
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

func loadExpiredDeferralSeqsLocked(db *sql.DB, projs, ticketIDs []string) (map[string]map[string]int64, error) {
	out := make(map[string]map[string]int64)
	if len(projs) == 0 || len(ticketIDs) == 0 {
		return out, nil
	}
	projSet := make(map[string]bool, len(projs))
	for _, p := range projs {
		projSet[p] = true
	}
	for _, chunk := range chunkStrings(ticketIDs, sqlInChunk) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, model.AttentionDeferralExpiredEventType)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := db.Query(`
			SELECT ticket_id, seq, COALESCE(payload_json, '')
			FROM events
			WHERE type = ? AND ticket_id IN (`+placeholders(len(chunk))+`)`, args...)
		if err != nil {
			return nil, fmt.Errorf("list expired deferral seqs: %w", err)
		}
		for rows.Next() {
			var tid, pj string
			var seq int64
			if err := rows.Scan(&tid, &seq, &pj); err != nil {
				_ = rows.Close()
				return nil, err
			}
			var payload map[string]any
			_ = json.Unmarshal([]byte(pj), &payload)
			fp := strings.ToLower(strings.TrimSpace(payloadString(payload, "for_project")))
			if fp == "" || !projSet[fp] {
				continue
			}
			if out[fp] == nil {
				out[fp] = make(map[string]int64)
			}
			if seq > out[fp][tid] {
				out[fp][tid] = seq
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

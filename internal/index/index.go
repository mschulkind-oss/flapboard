package index

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// ListFilter narrows ticket listings and FTS5 search results.
type ListFilter struct {
	Projects     []string
	Statuses     []string
	Kinds        []string
	Labels       []string
	Reporter     string
	Assignee     string
	UpdatedSince *time.Time
	Limit        int
}

// EventFilter narrows event replay and live pub/sub subscriptions.
type EventFilter struct {
	Projects []string
	Tickets  []string
	Statuses []string
	Kinds    []string
	Types    []string
}

// Matches reports whether ev satisfies f.
func (f EventFilter) Matches(ev model.Event) bool {
	if len(f.Projects) > 0 && !slices.Contains(f.Projects, ev.Project) {
		return false
	}
	if len(f.Tickets) > 0 {
		matched := false
		for _, raw := range f.Tickets {
			if cid, _, _, err := model.ParseTicketID(raw); err == nil && cid == ev.TicketID {
				matched = true
				break
			}
			if strings.EqualFold(raw, ev.TicketID) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(f.Statuses) > 0 && !slices.Contains(f.Statuses, ev.Status) {
		return false
	}
	if len(f.Kinds) > 0 && !slices.Contains(f.Kinds, ev.Kind) {
		return false
	}
	if len(f.Types) > 0 && !slices.Contains(f.Types, ev.Type) {
		return false
	}
	return true
}

// Index wraps the ephemeral SQLite database (ticket cache, FTS5 search, event log, idempotency).
type Index struct {
	db    *sql.DB
	mu    sync.RWMutex
	epoch string
}

// Open initializes or opens the SQLite index at dbPath.
func Open(dbPath string) (*Index, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}
	// Single connection keeps SQLite writes serialized and avoids SQLITE_BUSY under -race.
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(`
		PRAGMA journal_mode=WAL;
		PRAGMA busy_timeout=5000;
		PRAGMA foreign_keys=ON;
	`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("configure sqlite pragmas: %w", err)
	}

	idx := &Index{db: db}
	if err := idx.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return idx, nil
}

// Close closes the underlying SQLite connection.
func (idx *Index) Close() error {
	return idx.db.Close()
}

// Epoch returns the current database epoch UUID (regenerated on every full rebuild).
func (idx *Index) Epoch() string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.epoch
}

// HeadSeq returns the latest event sequence number (0 if no events).
func (idx *Index) HeadSeq() (int64, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var seq sql.NullInt64
	if err := idx.db.QueryRow(`SELECT MAX(seq) FROM events`).Scan(&seq); err != nil {
		return 0, err
	}
	if !seq.Valid {
		return 0, nil
	}
	return seq.Int64, nil
}

// TicketCount returns the number of indexed tickets.
func (idx *Index) TicketCount() (int, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var n int
	if err := idx.db.QueryRow(`SELECT COUNT(*) FROM tickets`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// CheckFTS5 verifies that SQLite FTS5 is functional.
func (idx *Index) CheckFTS5() error {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var n int
	return idx.db.QueryRow(`SELECT COUNT(*) FROM tickets_fts`).Scan(&n)
}

func (idx *Index) initSchema() error {
	ddl := `
	CREATE TABLE IF NOT EXISTS meta (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);

	CREATE TABLE IF NOT EXISTS tickets (
		id TEXT PRIMARY KEY,
		slug TEXT NOT NULL,
		project TEXT NOT NULL,
		kind TEXT NOT NULL,
		title TEXT NOT NULL,
		body TEXT NOT NULL,
		status TEXT NOT NULL,
		priority TEXT NOT NULL,
		labels_json TEXT NOT NULL,
		reporter TEXT NOT NULL,
		assignee TEXT NOT NULL,
		context_json TEXT NOT NULL,
		external_ref_json TEXT NOT NULL,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_tickets_project_status ON tickets(project, status);
	CREATE INDEX IF NOT EXISTS idx_tickets_updated_at ON tickets(updated_at DESC);

	CREATE TABLE IF NOT EXISTS comments (
		id TEXT PRIMARY KEY,
		ticket_id TEXT NOT NULL,
		author TEXT NOT NULL,
		body TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_comments_ticket_id ON comments(ticket_id, created_at ASC);

	CREATE VIRTUAL TABLE IF NOT EXISTS tickets_fts USING fts5(
		ticket_id UNINDEXED,
		title,
		body,
		labels,
		comments_text,
		tokenize='porter unicode61'
	);

	CREATE TABLE IF NOT EXISTS events (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		epoch TEXT NOT NULL,
		type TEXT NOT NULL,
		project TEXT NOT NULL,
		ticket_id TEXT NOT NULL,
		display_id TEXT NOT NULL,
		status TEXT NOT NULL,
		kind TEXT NOT NULL,
		actor TEXT NOT NULL,
		timestamp TEXT NOT NULL,
		payload_json TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_events_project_seq ON events(project, seq);

	CREATE TABLE IF NOT EXISTS idempotency_keys (
		key TEXT PRIMARY KEY,
		resource_type TEXT NOT NULL,
		resource_id TEXT NOT NULL,
		created_at TEXT NOT NULL
	);
	`
	if _, err := idx.db.Exec(ddl); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}

	var epoch string
	err := idx.db.QueryRow(`SELECT value FROM meta WHERE key = 'epoch'`).Scan(&epoch)
	if errors.Is(err, sql.ErrNoRows) {
		epoch = uuid.NewString()
		if _, err := idx.db.Exec(`INSERT INTO meta(key, value) VALUES('epoch', ?)`, epoch); err != nil {
			return fmt.Errorf("init epoch: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("read epoch: %w", err)
	}
	idx.epoch = epoch
	return nil
}

// Rebuild wipes all cached tables, assigns a fresh epoch UUID, and re-indexes every bundle.
func (idx *Index) Rebuild(bundles []store.TicketBundle) (string, int, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, stmt := range []string{
		`DELETE FROM tickets`,
		`DELETE FROM comments`,
		`DELETE FROM tickets_fts`,
		`DELETE FROM events`,
		`DELETE FROM idempotency_keys`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return "", 0, fmt.Errorf("clear table: %w", err)
		}
	}

	newEpoch := uuid.NewString()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO meta(key, value) VALUES('epoch', ?)`, newEpoch); err != nil {
		return "", 0, fmt.Errorf("update epoch: %w", err)
	}

	for _, b := range bundles {
		if err := upsertTicketTx(tx, b.Ticket); err != nil {
			return "", 0, err
		}
		for _, c := range b.Comments {
			if err := insertCommentTx(tx, c); err != nil {
				return "", 0, err
			}
		}
		if err := rebuildFTSTx(tx, b.Ticket, b.Comments); err != nil {
			return "", 0, err
		}
	}

	if err := tx.Commit(); err != nil {
		return "", 0, err
	}
	idx.epoch = newEpoch
	return newEpoch, len(bundles), nil
}

// UpsertTicketAndEvent writes a ticket update, refreshes its FTS5 row, and appends an event atomically.
func (idx *Index) UpsertTicketAndEvent(t model.Ticket, ev model.Event, idempotencyKey string) (model.Event, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return model.Event{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertTicketTx(tx, t); err != nil {
		return model.Event{}, err
	}
	comments, err := loadCommentsTx(tx, t.ID)
	if err != nil {
		return model.Event{}, err
	}
	if err := rebuildFTSTx(tx, t, comments); err != nil {
		return model.Event{}, err
	}
	ev.Epoch = idx.epoch
	ev, err = appendEventTx(tx, ev)
	if err != nil {
		return model.Event{}, err
	}
	if idempotencyKey != "" {
		if err := recordIdempotencyTx(tx, idempotencyKey, "ticket", t.ID); err != nil {
			return model.Event{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return model.Event{}, err
	}
	return ev, nil
}

// AddCommentAndEvent writes a comment + updated ticket timestamp, refreshes FTS5, and appends an event.
func (idx *Index) AddCommentAndEvent(t model.Ticket, c model.Comment, ev model.Event, idempotencyKey string) (model.Event, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return model.Event{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertTicketTx(tx, t); err != nil {
		return model.Event{}, err
	}
	if err := insertCommentTx(tx, c); err != nil {
		return model.Event{}, err
	}
	comments, err := loadCommentsTx(tx, t.ID)
	if err != nil {
		return model.Event{}, err
	}
	if err := rebuildFTSTx(tx, t, comments); err != nil {
		return model.Event{}, err
	}
	ev.Epoch = idx.epoch
	ev, err = appendEventTx(tx, ev)
	if err != nil {
		return model.Event{}, err
	}
	if idempotencyKey != "" {
		if err := recordIdempotencyTx(tx, idempotencyKey, "comment", c.ID); err != nil {
			return model.Event{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return model.Event{}, err
	}
	return ev, nil
}

// GetTicket fetches a ticket and its chronological comments by canonical or slugged ID.
func (idx *Index) GetTicket(id string) (model.Ticket, []model.Comment, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return model.Ticket{}, nil, store.ErrNotFound
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	row := idx.db.QueryRow(`
		SELECT id, slug, project, kind, title, body, status, priority,
		       labels_json, reporter, assignee, context_json, external_ref_json,
		       created_at, updated_at
		FROM tickets WHERE id = ?`, canonical)

	t, err := scanTicket(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Ticket{}, nil, store.ErrNotFound
	}
	if err != nil {
		return model.Ticket{}, nil, err
	}

	comments, err := loadCommentsDB(idx.db, t.ID)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	return t, comments, nil
}

// GetComment fetches a single comment by ULID.
func (idx *Index) GetComment(commentID string) (model.Comment, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var c model.Comment
	var ts string
	err := idx.db.QueryRow(`SELECT id, ticket_id, author, body, created_at FROM comments WHERE id = ?`, commentID).
		Scan(&c.ID, &c.TicketID, &c.Author, &c.Body, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Comment{}, store.ErrNotFound
	}
	if err != nil {
		return model.Comment{}, err
	}
	c.CreatedAt, _ = time.Parse(time.RFC3339, ts)
	return c, nil
}

// ListTickets returns tickets matching f ordered by updated_at DESC.
func (idx *Index) ListTickets(f ListFilter) ([]model.Ticket, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	where, args := buildFilterSQL(f, "t")
	q := `
		SELECT t.id, t.slug, t.project, t.kind, t.title, t.body, t.status, t.priority,
		       t.labels_json, t.reporter, t.assignee, t.context_json, t.external_ref_json,
		       t.created_at, t.updated_at
		FROM tickets t`
	if where != "" {
		q += " WHERE " + where
	}
	q += " ORDER BY t.updated_at DESC, t.id DESC"
	if f.Limit > 0 && len(f.Labels) == 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}

	rows, err := idx.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []model.Ticket
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		if !hasAllLabels(t.Labels, f.Labels) {
			continue
		}
		out = append(out, t)
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	return out, rows.Err()
}

// SearchTickets performs FTS5 full-text search combined with structured filters.
func (idx *Index) SearchTickets(query string, f ListFilter) ([]model.SearchResult, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	query = strings.TrimSpace(query)
	if query == "" {
		tickets, err := idx.ListTickets(f)
		if err != nil {
			return nil, err
		}
		res := make([]model.SearchResult, 0, len(tickets))
		for _, t := range tickets {
			res = append(res, model.SearchResult{Ticket: t, DisplayID: t.DisplayID()})
		}
		return res, nil
	}

	where, args := buildFilterSQL(f, "t")
	allArgs := append([]any{query}, args...)
	q := `
		SELECT t.id, t.slug, t.project, t.kind, t.title, t.body, t.status, t.priority,
		       t.labels_json, t.reporter, t.assignee, t.context_json, t.external_ref_json,
		       t.created_at, t.updated_at,
		       COALESCE(
		           NULLIF(snippet(tickets_fts, 2, '[', ']', '...', 18), ''),
		           NULLIF(snippet(tickets_fts, 4, '[', ']', '...', 18), ''),
		           snippet(tickets_fts, 1, '[', ']', '...', 18)
		       ) AS snip,
		       bm25(tickets_fts) AS rank
		FROM tickets_fts
		JOIN tickets t ON t.id = tickets_fts.ticket_id
		WHERE tickets_fts MATCH ?`
	if where != "" {
		q += " AND " + where
	}
	q += " ORDER BY rank ASC, t.updated_at DESC"
	if f.Limit > 0 && len(f.Labels) == 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}

	rows, err := idx.db.Query(q, allArgs...)
	if err != nil {
		return nil, fmt.Errorf("fts5 search %q: %w", query, err)
	}
	defer func() { _ = rows.Close() }()

	var out []model.SearchResult
	for rows.Next() {
		var t model.Ticket
		var labelsJSON, ctxJSON, extJSON, createdStr, updatedStr, snip string
		var rank float64
		if err := rows.Scan(
			&t.ID, &t.Slug, &t.Project, &t.Kind, &t.Title, &t.Body, &t.Status, &t.Priority,
			&labelsJSON, &t.Reporter, &t.Assignee, &ctxJSON, &extJSON,
			&createdStr, &updatedStr, &snip, &rank,
		); err != nil {
			return nil, err
		}
		hydrateTicketJSON(&t, labelsJSON, ctxJSON, extJSON, createdStr, updatedStr)
		if !hasAllLabels(t.Labels, f.Labels) {
			continue
		}
		out = append(out, model.SearchResult{
			Ticket:    t,
			DisplayID: t.DisplayID(),
			Snippet:   snip,
			Rank:      rank,
		})
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	return out, rows.Err()
}

// EventsSince returns stored events with seq > since matching f.
func (idx *Index) EventsSince(since int64, f EventFilter) ([]model.Event, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	rows, err := idx.db.Query(`
		SELECT seq, epoch, type, project, ticket_id, display_id, status, kind, actor, timestamp, payload_json
		FROM events
		WHERE seq > ?
		ORDER BY seq ASC`, since)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []model.Event
	for rows.Next() {
		var ev model.Event
		var ts, payloadJSON string
		if err := rows.Scan(
			&ev.Seq, &ev.Epoch, &ev.Type, &ev.Project, &ev.TicketID, &ev.DisplayID,
			&ev.Status, &ev.Kind, &ev.Actor, &ts, &payloadJSON,
		); err != nil {
			return nil, err
		}
		ev.Timestamp, _ = time.Parse(time.RFC3339, ts)
		if payloadJSON != "" && payloadJSON != "null" {
			_ = json.Unmarshal([]byte(payloadJSON), &ev.Payload)
		}
		if f.Matches(ev) {
			out = append(out, ev)
		}
	}
	return out, rows.Err()
}

// ListProjects returns sorted distinct project slugs present in the index.
func (idx *Index) ListProjects() ([]string, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	rows, err := idx.db.Query(`SELECT DISTINCT project FROM tickets ORDER BY project ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LookupIdempotency checks whether key was already processed in this DB epoch.
func (idx *Index) LookupIdempotency(key string) (resourceType, resourceID string, ok bool, err error) {
	if key == "" {
		return "", "", false, nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	err = idx.db.QueryRow(`SELECT resource_type, resource_id FROM idempotency_keys WHERE key = ?`, key).
		Scan(&resourceType, &resourceID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return resourceType, resourceID, true, nil
}

func upsertTicketTx(tx *sql.Tx, t model.Ticket) error {
	labelsJSON, _ := json.Marshal(nonNilSlice(t.Labels))
	ctxJSON, _ := json.Marshal(t.Context)
	extJSON, _ := json.Marshal(t.ExternalRef)

	_, err := tx.Exec(`
		INSERT OR REPLACE INTO tickets (
			id, slug, project, kind, title, body, status, priority,
			labels_json, reporter, assignee, context_json, external_ref_json,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Slug, t.Project, t.Kind, t.Title, t.Body, t.Status, t.Priority,
		string(labelsJSON), t.Reporter, t.Assignee, string(ctxJSON), string(extJSON),
		t.CreatedAt.UTC().Format(time.RFC3339), t.UpdatedAt.UTC().Format(time.RFC3339),
	)
	return err
}

func insertCommentTx(tx *sql.Tx, c model.Comment) error {
	_, err := tx.Exec(`
		INSERT OR REPLACE INTO comments (id, ticket_id, author, body, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		c.ID, c.TicketID, c.Author, c.Body, c.CreatedAt.UTC().Format(time.RFC3339),
	)
	return err
}

func rebuildFTSTx(tx *sql.Tx, t model.Ticket, comments []model.Comment) error {
	if _, err := tx.Exec(`DELETE FROM tickets_fts WHERE ticket_id = ?`, t.ID); err != nil {
		return err
	}
	var cBodies []string
	for _, c := range comments {
		cBodies = append(cBodies, c.Body)
	}
	_, err := tx.Exec(`
		INSERT INTO tickets_fts (ticket_id, title, body, labels, comments_text)
		VALUES (?, ?, ?, ?, ?)`,
		t.ID, t.Title, t.Body, strings.Join(t.Labels, " "), strings.Join(cBodies, "\n"),
	)
	return err
}

func appendEventTx(tx *sql.Tx, ev model.Event) (model.Event, error) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC().Truncate(time.Second)
	}
	payloadJSON, _ := json.Marshal(ev.Payload)
	res, err := tx.Exec(`
		INSERT INTO events (epoch, type, project, ticket_id, display_id, status, kind, actor, timestamp, payload_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.Epoch, ev.Type, ev.Project, ev.TicketID, ev.DisplayID,
		ev.Status, ev.Kind, ev.Actor, ev.Timestamp.UTC().Format(time.RFC3339), string(payloadJSON),
	)
	if err != nil {
		return model.Event{}, err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return model.Event{}, err
	}
	ev.Seq = seq
	return ev, nil
}

func recordIdempotencyTx(tx *sql.Tx, key, resType, resID string) error {
	_, err := tx.Exec(`
		INSERT OR IGNORE INTO idempotency_keys (key, resource_type, resource_id, created_at)
		VALUES (?, ?, ?, ?)`,
		key, resType, resID, time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func loadCommentsTx(tx *sql.Tx, ticketID string) ([]model.Comment, error) {
	rows, err := tx.Query(`SELECT id, ticket_id, author, body, created_at FROM comments WHERE ticket_id = ? ORDER BY created_at ASC, id ASC`, ticketID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanComments(rows)
}

func loadCommentsDB(db *sql.DB, ticketID string) ([]model.Comment, error) {
	rows, err := db.Query(`SELECT id, ticket_id, author, body, created_at FROM comments WHERE ticket_id = ? ORDER BY created_at ASC, id ASC`, ticketID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanComments(rows)
}

func scanComments(rows *sql.Rows) ([]model.Comment, error) {
	var out []model.Comment
	for rows.Next() {
		var c model.Comment
		var ts string
		if err := rows.Scan(&c.ID, &c.TicketID, &c.Author, &c.Body, &ts); err != nil {
			return nil, err
		}
		c.CreatedAt, _ = time.Parse(time.RFC3339, ts)
		out = append(out, c)
	}
	return out, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanTicket(s scanner) (model.Ticket, error) {
	var t model.Ticket
	var labelsJSON, ctxJSON, extJSON, createdStr, updatedStr string
	if err := s.Scan(
		&t.ID, &t.Slug, &t.Project, &t.Kind, &t.Title, &t.Body, &t.Status, &t.Priority,
		&labelsJSON, &t.Reporter, &t.Assignee, &ctxJSON, &extJSON,
		&createdStr, &updatedStr,
	); err != nil {
		return model.Ticket{}, err
	}
	hydrateTicketJSON(&t, labelsJSON, ctxJSON, extJSON, createdStr, updatedStr)
	return t, nil
}

func hydrateTicketJSON(t *model.Ticket, labelsJSON, ctxJSON, extJSON, createdStr, updatedStr string) {
	_ = json.Unmarshal([]byte(labelsJSON), &t.Labels)
	if t.Labels == nil {
		t.Labels = []string{}
	}
	if ctxJSON != "" && ctxJSON != "null" {
		_ = json.Unmarshal([]byte(ctxJSON), &t.Context)
	}
	if extJSON != "" && extJSON != "null" {
		_ = json.Unmarshal([]byte(extJSON), &t.ExternalRef)
	}
	t.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
	t.UpdatedAt, _ = time.Parse(time.RFC3339, updatedStr)
}

func buildFilterSQL(f ListFilter, alias string) (string, []any) {
	var clauses []string
	var args []any

	addIn := func(col string, vals []string) {
		if len(vals) == 0 {
			return
		}
		placeholders := make([]string, len(vals))
		for i, v := range vals {
			placeholders[i] = "?"
			args = append(args, v)
		}
		clauses = append(clauses, fmt.Sprintf("%s.%s IN (%s)", alias, col, strings.Join(placeholders, ",")))
	}

	addIn("project", f.Projects)
	addIn("status", f.Statuses)
	addIn("kind", f.Kinds)
	if f.Reporter != "" {
		clauses = append(clauses, fmt.Sprintf("%s.reporter = ?", alias))
		args = append(args, f.Reporter)
	}
	if f.Assignee != "" {
		clauses = append(clauses, fmt.Sprintf("%s.assignee = ?", alias))
		args = append(args, f.Assignee)
	}
	if f.UpdatedSince != nil {
		clauses = append(clauses, fmt.Sprintf("%s.updated_at >= ?", alias))
		args = append(args, f.UpdatedSince.UTC().Format(time.RFC3339))
	}
	return strings.Join(clauses, " AND "), args
}

func hasAllLabels(have, want []string) bool {
	for _, w := range want {
		if !slices.Contains(have, w) {
			return false
		}
	}
	return true
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

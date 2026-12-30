package index

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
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
	Projects        []string
	ProjectType     string
	ExcludeProject  string
	Statuses        []string
	LifecycleStates []string
	Kinds           []string
	Priorities      []string
	Severities      []string
	Labels          []string
	Topics          []string
	Reporter        string
	ReporterPrefix  string
	UpdatedSince    *time.Time
	IncludeRoadmap  bool
	// Requests selects the Needs You request set (request.yaml, open, non-draft) and orders it with
	// model.SortHumanQueue; Limit then applies after that ordering.
	Requests bool
	// SelfFiled keeps only self-filed requests (model.SelfFiled); it is meaningful only with Requests.
	SelfFiled bool
	Limit     int
}

// BranchUpdatedEventType is the event type for a branch change posted by a caller (no ticket is created).
const BranchUpdatedEventType = "branch.updated"

// TagCreatedEventType is the event type for a newly observed tag in a repository (no ticket is created).
const TagCreatedEventType = "tag.created"

// ReleasePublishedEventType is the event type for a newly observed published release (no ticket is created).
const ReleasePublishedEventType = "release.published"

// isOptInEventType reports whether a type reaches only subscriptions that name it in Types
// (design: branch-change-watch-events D-BE4, release-and-tag-watch-events D-RT2).
func isOptInEventType(t string) bool {
	switch t {
	case BranchUpdatedEventType, TagCreatedEventType, ReleasePublishedEventType:
		return true
	}
	return false
}

// EventFilter narrows event replay and live pub/sub subscriptions.
type EventFilter struct {
	ForProjects   []string
	ForTopics     []string
	IncludeSelf   bool
	Projects      []string
	Watchers      []string
	Topics        []string
	ScopeProject  string
	ScopeProjects []string
	Tickets       []string
	Statuses      []string
	Kinds         []string
	Types         []string
	// AllEvents is a routing flag: it lifts the D-SW2 live suppression of a broad --for stream by
	// secondary ticket watchers, and it skips the D-AL3 actionable-event defaults (actionable_match.go).
	// It bypasses no other predicate: explicit filters, self exclusion, Gate 1 quarantine, and
	// scope/read gates all still apply.
	AllEvents bool
}

// Matches reports whether ev satisfies f.
func (f EventFilter) Matches(ev model.Event) bool {
	if f.ScopeProject != "" && ev.Project != f.ScopeProject {
		return false
	}
	if len(f.ScopeProjects) > 0 && !slices.Contains(f.ScopeProjects, ev.Project) {
		return false
	}
	// Opt-in version and branch events reach only subscriptions that name their exact type.
	if isOptInEventType(ev.Type) && !slices.Contains(f.Types, ev.Type) {
		return false
	}
	if ev.Type == "store.reindexed" && len(f.ForProjects) == 0 && len(f.Projects) == 0 && len(f.Watchers) == 0 && len(f.Topics) == 0 {
		return true
	}
	if len(f.ForProjects) > 0 {
		// Gate 1 quarantine: quarantined tickets are excluded from agent watch --for until admitted.
		if ev.LifecycleState == model.LifecycleQuarantined {
			return false
		}
		// Pure attention-queue acknowledgments, passive watcher-list edits, and ephemeral
		// deferral-expiry sequence markers never require action from a project-duty watcher
		// unless explicitly requested via Types.
		if (ev.Type == "ticket.acked" || ev.Type == "ticket.watchers_changed" || ev.Type == model.AttentionDeferralExpiredEventType) && len(f.Types) == 0 {
			return false
		}
		// Per-project attention wake and expiry events belong strictly to their named target project(s).
		if (ev.Type == "attention.pending" || ev.Type == model.AttentionDeferralExpiredEventType) && len(ev.Targets) > 0 && !slicesIntersects(f.ForProjects, ev.Targets) {
			return false
		}
		// Suppress self-authored events from any project in the duty set unless IncludeSelf is set.
		if !f.IncludeSelf {
			if actorProj := model.CanonicalProject(ev.Actor); actorProj != "" && slices.Contains(f.ForProjects, actorProj) {
				return false
			}
		}
		ownerMatch := slices.Contains(f.ForProjects, ev.Project)
		matched := ownerMatch
		actionable, decided := actionableProjectMatch(f, ev)
		if decided {
			matched = actionable
		} else if ev.Type == "comment.created" {
			toTargets := payloadStringSlice(ev.Payload, "to")
			toMatch := projectsMatchAnyTarget(f.ForProjects, toTargets)
			parentProj := model.CanonicalProject(payloadString(ev.Payload, "parent_author"))
			parentMatch := parentProj != "" && slices.Contains(f.ForProjects, parentProj)
			if len(toTargets) > 0 {
				if !ownerMatch && !toMatch && !parentMatch {
					return false
				}
				matched = true
			} else if !ownerMatch && (len(ev.Targets) > 0 || distinctWatcherProjects(ev.Watchers) >= 4) {
				if !toMatch && !parentMatch {
					return false
				}
				matched = true
			} else if toMatch || parentMatch {
				matched = true
			}
		}
		if !matched && !decided {
			for _, w := range ev.Watchers {
				if wp := model.CanonicalProject(w); wp != "" && slices.Contains(f.ForProjects, wp) {
					matched = true
					break
				}
				if slices.Contains(f.ForProjects, strings.ToLower(strings.TrimSpace(w))) {
					matched = true
					break
				}
			}
		}
		if !matched && !decided && len(f.ForTopics) > 0 && slicesIntersects(f.ForTopics, ev.Topics) {
			matched = true
		}
		if !matched && !decided && len(ev.Targets) > 0 && slicesIntersects(f.ForProjects, ev.Targets) {
			matched = true
		}
		// Lifecycle subscribers snapshotted onto a status change at event time (TG-D12).
		if !matched && !decided && ev.Type == "ticket.status_changed" && slicesIntersects(f.ForProjects, payloadStringSlice(ev.Payload, "lifecycle_subscribers")) {
			matched = true
		}
		if !matched {
			return false
		}
	}
	if len(f.Topics) > 0 && !slicesIntersects(f.Topics, ev.Topics) {
		return false
	}
	if len(f.Projects) > 0 && len(f.Watchers) > 0 {
		if !slices.Contains(f.Projects, ev.Project) && !slicesIntersects(f.Watchers, ev.Watchers) {
			return false
		}
	} else if len(f.Projects) > 0 {
		if !slices.Contains(f.Projects, ev.Project) {
			return false
		}
	} else if len(f.Watchers) > 0 {
		if !slicesIntersects(f.Watchers, ev.Watchers) {
			return false
		}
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

	// eventMu orders every events-table write, its bus publication, and every
	// events-table read. Lock order: eventMu before mu. Ordinary ticket, comment,
	// and subscription reads do not take it.
	eventMu   sync.RWMutex
	publisher func(evs ...model.Event)

	writesSinceCheckpoint int
	checkpointInterval    int

	aggMu    sync.Mutex
	aggStamp string
	aggTotal []countRow // (project, status) ticket counts
	aggRep   []countRow // (project, normalized project reporter, status) ticket counts
}

const (
	defaultBusyTimeoutMs       = 5000
	defaultJournalSizeLimit    = 16 * 1024 * 1024 // 16 MiB
	defaultWALCheckpointWrites = 64
)

// countRow is one GROUP BY result row for the cached ticket aggregates.
type countRow struct {
	project  string
	reporter string
	status   string
	n        int
}

// aggStampLocked identifies the current database content: total_changes() advances on
// every write through this connection and data_version on writes from any other, so a
// cached aggregate keyed on it can never be stale. Caller holds aggMu.
func (idx *Index) aggStampLocked() (string, error) {
	var changes, version int64
	if err := idx.db.QueryRow(`SELECT total_changes()`).Scan(&changes); err != nil {
		return "", err
	}
	if err := idx.db.QueryRow(`PRAGMA data_version`).Scan(&version); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d/%d", changes, version), nil
}

// statusCounts returns ticket counts per (project, status). The full-corpus scan runs
// once per database change; repeated reads (board, surveys, flow stats) share the result.
func (idx *Index) statusCounts() ([]countRow, error) {
	idx.aggMu.Lock()
	defer idx.aggMu.Unlock()
	stamp, err := idx.aggStampLocked()
	if err != nil {
		return nil, err
	}
	if idx.aggTotal != nil && idx.aggStamp == stamp {
		return idx.aggTotal, nil
	}
	rows, err := idx.db.Query(`SELECT project, status, COUNT(*) FROM tickets WHERE kind != ? GROUP BY project, status`, model.KindRoadmap)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []countRow{}
	for rows.Next() {
		var r countRow
		if err := rows.Scan(&r.project, &r.status, &r.n); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	idx.aggTotal = out
	idx.aggRep = nil
	idx.aggStamp = stamp
	return out, nil
}

// reporterCounts returns ticket counts per (project, lower-cased trimmed reporter, status)
// for tickets filed by a project: reporter. Cached like statusCounts.
func (idx *Index) reporterCounts() ([]countRow, error) {
	idx.aggMu.Lock()
	defer idx.aggMu.Unlock()
	stamp, err := idx.aggStampLocked()
	if err != nil {
		return nil, err
	}
	if idx.aggRep != nil && idx.aggStamp == stamp {
		return idx.aggRep, nil
	}
	rows, err := idx.db.Query(`SELECT project, LOWER(TRIM(reporter)), status, COUNT(*) FROM tickets WHERE kind != ? AND LOWER(TRIM(reporter)) >= 'project:' AND LOWER(TRIM(reporter)) < 'project;' GROUP BY project, LOWER(TRIM(reporter)), status`, model.KindRoadmap)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []countRow{}
	for rows.Next() {
		var r countRow
		if err := rows.Scan(&r.project, &r.reporter, &r.status, &r.n); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if idx.aggStamp != stamp {
		idx.aggTotal = nil
	}
	idx.aggRep = out
	idx.aggStamp = stamp
	return out, nil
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

	if _, err := db.Exec(fmt.Sprintf(`
		PRAGMA journal_mode=WAL;
		PRAGMA busy_timeout=%d;
		PRAGMA journal_size_limit=%d;
		PRAGMA foreign_keys=ON;
		-- 64 MiB page cache: the default (~2 MiB) re-reads pages from the OS on every
		-- large scan, which dominates board/flow-stats latency at 100k+ tickets.
		PRAGMA cache_size=-65536;
	`, defaultBusyTimeoutMs, defaultJournalSizeLimit)); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("configure sqlite pragmas: %w", err)
	}

	idx := &Index{
		db:                 db,
		checkpointInterval: defaultWALCheckpointWrites,
	}
	if err := idx.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return idx, nil
}

// Checkpoint runs PRAGMA wal_checkpoint(TRUNCATE) to flush WAL frames into the main
// database file and truncate the WAL back to zero bytes.
func (idx *Index) Checkpoint() error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	return idx.checkpointWALLocked()
}

func (idx *Index) checkpointWALLocked() error {
	var busy, logFrames, checkpointed int
	if err := idx.db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		return err
	}
	idx.writesSinceCheckpoint = 0
	return nil
}

// maybeCheckpointLocked runs a TRUNCATE checkpoint after checkpointInterval writes
// so the WAL cannot grow unbounded over long-lived daemon runs.
func (idx *Index) maybeCheckpointLocked() {
	idx.writesSinceCheckpoint++
	interval := idx.checkpointInterval
	if interval <= 0 {
		interval = defaultWALCheckpointWrites
	}
	if idx.writesSinceCheckpoint >= interval {
		if err := idx.checkpointWALLocked(); err != nil {
			// Reset even on error/busy so we do not stall every subsequent write.
			idx.writesSinceCheckpoint = 0
		}
	}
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
	idx.eventMu.RLock()
	defer idx.eventMu.RUnlock()
	return idx.headSeq()
}

func (idx *Index) headSeq() (int64, error) {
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
	if _, err := idx.db.Exec(`
		CREATE TABLE IF NOT EXISTS meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);
	`); err != nil {
		return fmt.Errorf("init meta table: %w", err)
	}

	const targetSchemaVersion = "29"
	var curVersion string
	_ = idx.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&curVersion)
	if curVersion != targetSchemaVersion {
		for _, stmt := range []string{
			`DROP TABLE IF EXISTS projects`,
			`DROP TABLE IF EXISTS tickets`,
			`DROP TABLE IF EXISTS ticket_aliases`,
			`DROP TABLE IF EXISTS ticket_dependencies`,
			`DROP TABLE IF EXISTS ticket_lifecycle_subscriptions`,
			`DROP TABLE IF EXISTS comments`,
			`DROP TABLE IF EXISTS tickets_fts`,
			`DROP TABLE IF EXISTS events`,
			`DROP TABLE IF EXISTS idempotency_keys`,
			`DROP TABLE IF EXISTS pr_actions`,
			`DROP TABLE IF EXISTS roadmap_entries`,
			`DROP TABLE IF EXISTS project_docs`,
			`DROP TABLE IF EXISTS snapshot_state`,
			`DROP TABLE IF EXISTS trust_history`,
			`DROP TABLE IF EXISTS judgment_requests`,
			// Rotate the epoch on every schema change so cursors from the old schema cannot resume.
			`DELETE FROM meta WHERE key = 'epoch'`,
		} {
			if _, err := idx.db.Exec(stmt); err != nil {
				return fmt.Errorf("reset ephemeral schema: %w", err)
			}
		}
	}

	ddl := `
	CREATE TABLE IF NOT EXISTS projects (
		slug TEXT PRIMARY KEY,
		type TEXT NOT NULL DEFAULT 'managed',
		display_name TEXT NOT NULL,
		description TEXT NOT NULL,
		id_prefix TEXT NOT NULL,
		kinds_json TEXT NOT NULL,
		repo TEXT NOT NULL DEFAULT '',
		keywords_json TEXT NOT NULL DEFAULT '[]',
		topics_json TEXT NOT NULL DEFAULT '[]',
		metadata_json TEXT NOT NULL DEFAULT '{}',
		sync_json TEXT NOT NULL DEFAULT '{}',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS tickets (
		id TEXT PRIMARY KEY,
		slug TEXT NOT NULL,
		aliases_json TEXT NOT NULL DEFAULT '[]',
		project TEXT NOT NULL,
		kind TEXT NOT NULL,
		title TEXT NOT NULL,
		body TEXT NOT NULL,
		status TEXT NOT NULL,
		priority TEXT NOT NULL,
		proposed_priority TEXT NOT NULL DEFAULT '',
		severity TEXT NOT NULL DEFAULT '',
		proposed_severity TEXT NOT NULL DEFAULT '',
		labels_json TEXT NOT NULL,
		topics_json TEXT NOT NULL DEFAULT '[]',
		targets_json TEXT NOT NULL DEFAULT '[]',
		excluded_targets_json TEXT NOT NULL DEFAULT '[]',
		follow_up_of TEXT NOT NULL DEFAULT '',
		duplicate_of TEXT NOT NULL DEFAULT '',
		draft INTEGER NOT NULL DEFAULT 0,
		survey_pinged_at TEXT NOT NULL DEFAULT '',
		target_pinged_at_json TEXT NOT NULL DEFAULT '{}',
		depends_on_json TEXT NOT NULL DEFAULT '[]',
		dependency_declarations_json TEXT NOT NULL DEFAULT '[]',
		reporter TEXT NOT NULL,
		watchers_json TEXT NOT NULL DEFAULT '[]',
		acked_by_json TEXT NOT NULL DEFAULT '{}',
		seen_comments_json TEXT NOT NULL DEFAULT '{}',
		context_json TEXT NOT NULL,
		external_ref_json TEXT NOT NULL,
		provenance TEXT NOT NULL DEFAULT '',
		trust TEXT NOT NULL DEFAULT '',
		sensitivity TEXT NOT NULL DEFAULT '',
		source_ref TEXT NOT NULL DEFAULT '',
		lifecycle_state TEXT NOT NULL DEFAULT '',
		request_json TEXT NOT NULL DEFAULT '',
		watcher_rules_json TEXT NOT NULL DEFAULT '',
		terminal_changed_at TEXT NOT NULL DEFAULT '',
		human_rank INTEGER,
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	-- Covering indexes for board listings, flow/summary counts, and comment counts.
	CREATE INDEX IF NOT EXISTS idx_tickets_proj_status_updated ON tickets(project, status, updated_at DESC, id DESC);
	CREATE INDEX IF NOT EXISTS idx_tickets_updated ON tickets(updated_at DESC, id DESC);
	-- Range/candidate scans: FlowStats windows and ListAttention active-ticket lookups.
	-- Narrow (project, status) index: per-project/status counts scan far fewer pages than the wide listing index.
	CREATE INDEX IF NOT EXISTS idx_tickets_proj_status ON tickets(project, status);
	CREATE INDEX IF NOT EXISTS idx_tickets_active ON tickets(project, priority, kind) WHERE status IN ('open','triaged','in_progress','needs_info');
	-- Covering index over every column ListAttention's candidate prefilter reads, so scanning the
	-- (small) active set never touches wide ticket rows.
	CREATE INDEX IF NOT EXISTS idx_tickets_attention_cand ON tickets(project, reporter, targets_json, watchers_json, title, body, topics_json, id) WHERE status IN ('open','triaged','in_progress','needs_info');
	CREATE INDEX IF NOT EXISTS idx_tickets_created ON tickets(created_at);
	CREATE INDEX IF NOT EXISTS idx_tickets_surveys ON tickets(updated_at DESC, id DESC) WHERE targets_json != '[]' AND targets_json != '';
	CREATE INDEX IF NOT EXISTS idx_tickets_reporter_norm ON tickets(LOWER(TRIM(reporter)), project, status);
	CREATE INDEX IF NOT EXISTS idx_tickets_status_updated ON tickets(status, updated_at DESC, id DESC);
	CREATE INDEX IF NOT EXISTS idx_tickets_lifecycle_state ON tickets(lifecycle_state) WHERE lifecycle_state != '';
	-- Watcher-rule and terminal-transition projections: only tickets carrying either value are indexed.
	CREATE INDEX IF NOT EXISTS idx_tickets_watcher_rules ON tickets(project) WHERE watcher_rules_json != '';
	CREATE INDEX IF NOT EXISTS idx_tickets_terminal_changed ON tickets(project, terminal_changed_at) WHERE terminal_changed_at != '';

	CREATE TABLE IF NOT EXISTS ticket_aliases (
		alias TEXT PRIMARY KEY,
		ticket_id TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_ticket_aliases_ticket_id ON ticket_aliases(ticket_id);

	CREATE TABLE IF NOT EXISTS comments (
		id TEXT NOT NULL,
		ticket_id TEXT NOT NULL,
		parent_id TEXT NOT NULL DEFAULT '',
		author TEXT NOT NULL,
		to_json TEXT NOT NULL DEFAULT '[]',
		body TEXT NOT NULL,
		resolved INTEGER NOT NULL DEFAULT 0,
		resolved_by TEXT NOT NULL DEFAULT '',
		resolved_at TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		visibility TEXT NOT NULL DEFAULT 'internal',
		external_state TEXT NOT NULL DEFAULT '',
		external_id TEXT NOT NULL DEFAULT '',
		external_url TEXT NOT NULL DEFAULT '',
		approved_by TEXT NOT NULL DEFAULT '',
		provenance TEXT NOT NULL DEFAULT '',
		trust TEXT NOT NULL DEFAULT '',
		sensitivity TEXT NOT NULL DEFAULT '',
		source_ref TEXT NOT NULL DEFAULT '',
		lifecycle_state TEXT NOT NULL DEFAULT '',
		edit_history_json TEXT NOT NULL DEFAULT '[]',
		close_issue INTEGER NOT NULL DEFAULT 0,
		response_json TEXT NOT NULL DEFAULT '',
		seen_through TEXT NOT NULL DEFAULT '',
		revision TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (ticket_id, id)
	);
	CREATE INDEX IF NOT EXISTS idx_comments_ticket_id ON comments(ticket_id, created_at ASC);
	CREATE INDEX IF NOT EXISTS idx_comments_external_id ON comments(ticket_id, external_id) WHERE external_id != '';
	CREATE INDEX IF NOT EXISTS idx_comments_author ON comments(LOWER(TRIM(author)), ticket_id);
	CREATE INDEX IF NOT EXISTS idx_comments_open_targeted ON comments(ticket_id) WHERE resolved = 0 AND to_json != '[]' AND to_json != '';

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
		watchers_json TEXT NOT NULL DEFAULT '[]',
		topics_json TEXT NOT NULL DEFAULT '[]',
		targets_json TEXT NOT NULL DEFAULT '[]',
		timestamp TEXT NOT NULL,
		payload_json TEXT NOT NULL,
		provenance TEXT NOT NULL DEFAULT '',
		trust TEXT NOT NULL DEFAULT '',
		sensitivity TEXT NOT NULL DEFAULT '',
		source_ref TEXT NOT NULL DEFAULT '',
		lifecycle_state TEXT NOT NULL DEFAULT ''
	);
	CREATE INDEX IF NOT EXISTS idx_events_project_seq ON events(project, seq);
	CREATE INDEX IF NOT EXISTS idx_events_ticket_seq ON events(ticket_id, seq);

	CREATE TABLE IF NOT EXISTS idempotency_keys (
		key TEXT PRIMARY KEY,
		resource_type TEXT NOT NULL,
		resource_id TEXT NOT NULL,
		created_at TEXT NOT NULL,
		ticket_id TEXT NOT NULL DEFAULT ''
	);

	CREATE TABLE IF NOT EXISTS ticket_dependencies (
		ticket_id TEXT NOT NULL,
		depends_on_id TEXT NOT NULL,
		declared_project TEXT,
		declared_principal TEXT,
		declared_actor TEXT,
		declared_at TEXT,
		PRIMARY KEY (ticket_id, depends_on_id)
	);
	CREATE INDEX IF NOT EXISTS idx_ticket_deps_target ON ticket_dependencies(depends_on_id, ticket_id);

	CREATE TABLE IF NOT EXISTS ticket_lifecycle_subscriptions (
		ticket_id TEXT NOT NULL,
		project TEXT NOT NULL,
		transitions_json TEXT NOT NULL,
		subscriber TEXT,
		created_at TEXT,
		updated_at TEXT,
		PRIMARY KEY (ticket_id, project)
	);
	CREATE INDEX IF NOT EXISTS idx_ticket_lifecycle_subs_project ON ticket_lifecycle_subscriptions(project, ticket_id);

	CREATE TABLE IF NOT EXISTS trust_history (
		id TEXT PRIMARY KEY,
		ticket_id TEXT NOT NULL,
		recorded_ticket_id TEXT NOT NULL,
		target_kind TEXT NOT NULL,
		comment_id TEXT NOT NULL DEFAULT '',
		old_trust TEXT NOT NULL,
		new_trust TEXT NOT NULL,
		source_ref TEXT NOT NULL DEFAULT '',
		provenance TEXT NOT NULL DEFAULT '',
		actor_kind TEXT NOT NULL,
		actor TEXT NOT NULL,
		rule_id TEXT NOT NULL DEFAULT '',
		reason TEXT NOT NULL,
		changed_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_trust_history_ticket ON trust_history(ticket_id, changed_at, id);

	CREATE TABLE IF NOT EXISTS judgment_requests (
		ticket_id TEXT NOT NULL,
		id TEXT NOT NULL,
		project TEXT NOT NULL,
		action TEXT NOT NULL,
		status TEXT NOT NULL,
		requester TEXT NOT NULL DEFAULT '',
		summary TEXT NOT NULL DEFAULT '',
		recommendation TEXT NOT NULL DEFAULT '',
		requested_at TEXT NOT NULL,
		decided_by TEXT NOT NULL DEFAULT '',
		decided_at TEXT NOT NULL DEFAULT '',
		decision_note TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (ticket_id, id)
	);
	CREATE INDEX IF NOT EXISTS idx_judgment_requests_pending ON judgment_requests(project, requested_at) WHERE status = 'pending';

	CREATE TABLE IF NOT EXISTS pr_actions (
		id TEXT PRIMARY KEY,
		ticket_id TEXT NOT NULL,
		type TEXT NOT NULL,
		head_sha TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL,
		review_event TEXT NOT NULL DEFAULT '',
		merge_method TEXT NOT NULL DEFAULT '',
		body TEXT NOT NULL DEFAULT '',
		repo TEXT NOT NULL DEFAULT '',
		base_branch TEXT NOT NULL DEFAULT '',
		head_branch TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL DEFAULT '',
		created_by TEXT NOT NULL DEFAULT '',
		approved_by TEXT NOT NULL DEFAULT '',
		error TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_pr_actions_ticket_status ON pr_actions(ticket_id, status, created_at ASC);
	CREATE INDEX IF NOT EXISTS idx_pr_actions_status ON pr_actions(status, created_at ASC);

	CREATE TABLE IF NOT EXISTS roadmap_entries (
		project TEXT NOT NULL,
		repo_key TEXT NOT NULL,
		roadmap_path TEXT NOT NULL DEFAULT '',
		section TEXT NOT NULL DEFAULT '',
		section_slug TEXT NOT NULL DEFAULT '',
		title TEXT NOT NULL,
		item_slug TEXT NOT NULL DEFAULT '',
		doc_path TEXT NOT NULL DEFAULT '',
		milestone TEXT NOT NULL DEFAULT '',
		priority TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT '',
		visibility TEXT NOT NULL DEFAULT 'private',
		audience_tags_json TEXT NOT NULL DEFAULT '[]',
		originating_tickets_json TEXT NOT NULL DEFAULT '[]',
		body TEXT NOT NULL DEFAULT '',
		materialized_ticket_id TEXT NOT NULL DEFAULT '',
		needs_rebind INTEGER NOT NULL DEFAULT 0,
		synced_at TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (project, repo_key)
	);
	CREATE INDEX IF NOT EXISTS idx_roadmap_entries_project ON roadmap_entries(project, section_slug, repo_key);

	CREATE TABLE IF NOT EXISTS project_docs (
		project TEXT NOT NULL,
		repo_path TEXT NOT NULL,
		title TEXT NOT NULL,
		visibility TEXT NOT NULL DEFAULT 'private',
		audience_tags_json TEXT NOT NULL DEFAULT '[]',
		content_hash TEXT NOT NULL DEFAULT '',
		body TEXT NOT NULL DEFAULT '',
		synced_at TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (project, repo_path)
	);
	CREATE INDEX IF NOT EXISTS idx_project_docs_project ON project_docs(project, repo_path);

	CREATE TABLE IF NOT EXISTS snapshot_state (
		project TEXT NOT NULL,
		kind TEXT NOT NULL,
		content_hash TEXT NOT NULL DEFAULT '',
		synced_at TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (project, kind)
	);

	CREATE TABLE IF NOT EXISTS attention_deferrals (
		project TEXT NOT NULL,
		ticket_id TEXT NOT NULL,
		revision TEXT NOT NULL,
		updated_at TEXT NOT NULL,
		comment_num INTEGER NOT NULL,
		deferred_seq INTEGER NOT NULL,
		deferred_at TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		gen INTEGER NOT NULL,
		PRIMARY KEY (project, ticket_id)
	);
	CREATE INDEX IF NOT EXISTS idx_attention_deferrals_ticket ON attention_deferrals(ticket_id);
	`
	if _, err := idx.db.Exec(ddl); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}
	if _, err := idx.db.Exec(`INSERT OR REPLACE INTO meta(key, value) VALUES('schema_version', ?)`, targetSchemaVersion); err != nil {
		return fmt.Errorf("write schema_version: %w", err)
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

// Rebuild wipes all cached tables, assigns a fresh epoch UUID, and re-indexes every project & bundle.
func (idx *Index) Rebuild(projects []model.Project, bundles []store.TicketBundle) (string, int, error) {
	idx.eventMu.Lock()
	defer idx.eventMu.Unlock()
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = tx.Rollback() }()

	for _, stmt := range []string{
		`DELETE FROM projects`,
		`DELETE FROM tickets`,
		`DELETE FROM ticket_aliases`,
		`DELETE FROM ticket_dependencies`,
		`DELETE FROM ticket_lifecycle_subscriptions`,
		`DELETE FROM comments`,
		`DELETE FROM tickets_fts`,
		`DELETE FROM events`,
		`DELETE FROM idempotency_keys`,
		`DELETE FROM trust_history`,
		`DELETE FROM judgment_requests`,
		`DELETE FROM attention_deferrals`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return "", 0, fmt.Errorf("clear table: %w", err)
		}
	}

	newEpoch := uuid.NewString()
	if _, err := tx.Exec(`INSERT OR REPLACE INTO meta(key, value) VALUES('epoch', ?)`, newEpoch); err != nil {
		return "", 0, fmt.Errorf("update epoch: %w", err)
	}

	for _, p := range projects {
		if err := upsertProjectTx(tx, p); err != nil {
			return "", 0, err
		}
	}

	for _, b := range bundles {
		if err := upsertTicketRowTx(tx, b.Ticket); err != nil {
			return "", 0, err
		}
		for _, c := range b.Comments {
			if err := insertCommentTx(tx, c); err != nil {
				return "", 0, err
			}
		}
		for _, rec := range b.TrustHistory {
			if err := insertTrustHistoryTx(tx, b.Ticket.ID, rec); err != nil {
				return "", 0, err
			}
		}
		if err := replaceJudgmentRequestsTx(tx, b.Ticket.ID, b.Ticket.Project, b.JudgmentRequests); err != nil {
			return "", 0, err
		}
		if err := rebuildFTSTx(tx, b.Ticket, b.Comments); err != nil {
			return "", 0, err
		}
		for _, sub := range b.Subscriptions {
			if err := insertLifecycleSubscriptionTx(tx, b.Ticket.ID, sub); err != nil {
				return "", 0, err
			}
		}
	}

	// Pass 2: every alias is loaded, so each dependent's links are computed independent of file order.
	if err := recomputeAllDependenciesTx(tx, bundles); err != nil {
		return "", 0, err
	}

	if err := tx.Commit(); err != nil {
		return "", 0, err
	}
	idx.epoch = newEpoch
	_ = idx.checkpointWALLocked()
	return newEpoch, len(bundles), nil
}

// UpsertProject records an adopted project in the index.
func (idx *Index) UpsertProject(p model.Project) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := upsertProjectTx(tx, p); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	idx.maybeCheckpointLocked()
	return nil
}

// MoveTicketAndEvent removes oldID's rows, indexes the moved ticket + comments + aliases, and appends an event.
func (idx *Index) MoveTicketAndEvent(oldID string, moved model.Ticket, comments []model.Comment, ev model.Event) (model.Event, error) {
	idx.eventMu.Lock()
	defer idx.eventMu.Unlock()
	ev, err := idx.moveTicketAndEvent(oldID, moved, comments, ev)
	if err == nil {
		idx.publish(ev)
	}
	return ev, err
}

func (idx *Index) moveTicketAndEvent(oldID string, moved model.Ticket, comments []model.Comment, ev model.Event) (model.Event, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return model.Event{}, err
	}
	defer func() { _ = tx.Rollback() }()

	prevAliases, err := storedAliasesTx(tx, oldID)
	if err != nil {
		return model.Event{}, err
	}
	if _, err := tx.Exec(`DELETE FROM tickets WHERE id = ?`, oldID); err != nil {
		return model.Event{}, err
	}
	if _, err := tx.Exec(`DELETE FROM tickets_fts WHERE ticket_id = ?`, oldID); err != nil {
		return model.Event{}, err
	}
	if _, err := tx.Exec(`DELETE FROM comments WHERE ticket_id = ?`, oldID); err != nil {
		return model.Event{}, err
	}
	if _, err := tx.Exec(`DELETE FROM ticket_aliases WHERE ticket_id = ?`, oldID); err != nil {
		return model.Event{}, err
	}
	if _, err := tx.Exec(`DELETE FROM ticket_dependencies WHERE ticket_id = ?`, oldID); err != nil {
		return model.Event{}, err
	}
	if _, err := tx.Exec(`DELETE FROM attention_deferrals WHERE ticket_id = ? OR ticket_id = ?`, oldID, moved.ID); err != nil {
		return model.Event{}, err
	}
	if _, err := tx.Exec(`UPDATE trust_history SET ticket_id = ? WHERE ticket_id = ?`, moved.ID, oldID); err != nil {
		return model.Event{}, err
	}
	if _, err := tx.Exec(`UPDATE ticket_lifecycle_subscriptions SET ticket_id = ? WHERE ticket_id = ?`, moved.ID, oldID); err != nil {
		return model.Event{}, err
	}
	if err := rekeyJudgmentRequestsTx(tx, oldID, moved); err != nil {
		return model.Event{}, err
	}
	names := append([]string{oldID, moved.ID}, moved.Aliases...)
	names = append(names, prevAliases...)
	dependents, err := affectedDependentsTx(tx, names, moved.ID)
	if err != nil {
		return model.Event{}, err
	}

	if err := upsertTicketRowTx(tx, moved); err != nil {
		return model.Event{}, err
	}
	for _, c := range comments {
		if err := insertCommentTx(tx, c); err != nil {
			return model.Event{}, err
		}
	}
	if err := rebuildFTSTx(tx, moved, comments); err != nil {
		return model.Event{}, err
	}

	// Recompute, never patch: the moved ticket and every dependent that named oldID or moved.ID.
	resolver, err := loadDependencyResolverTx(tx)
	if err != nil {
		return model.Event{}, err
	}
	if err := replaceTicketDependenciesTx(tx, moved.ID, moved.DependsOn, moved.DependencyDeclarations, resolver); err != nil {
		return model.Event{}, err
	}
	for _, id := range dependents {
		if err := recomputeStoredDependenciesTx(tx, id, resolver); err != nil {
			return model.Event{}, err
		}
	}

	ev, err = commitEventTx(tx, idx.epoch, moved, ev)
	if err != nil {
		return model.Event{}, err
	}

	if err := tx.Commit(); err != nil {
		return model.Event{}, err
	}
	idx.maybeCheckpointLocked()
	return ev, nil
}

// UpsertTicketAndEvent writes a ticket update, refreshes its FTS5 row, and appends an event atomically.
func (idx *Index) UpsertTicketAndEvent(t model.Ticket, ev model.Event, idempotencyKey string) (model.Event, error) {
	idx.eventMu.Lock()
	defer idx.eventMu.Unlock()
	ev, err := idx.upsertTicketAndEvent(t, ev, idempotencyKey)
	if err == nil {
		idx.publish(ev)
	}
	return ev, err
}

func (idx *Index) upsertTicketAndEvent(t model.Ticket, ev model.Event, idempotencyKey string) (model.Event, error) {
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
	ev, err = commitEventTx(tx, idx.epoch, t, ev)
	if err != nil {
		return model.Event{}, err
	}
	if idempotencyKey != "" {
		if err := recordIdempotencyTx(tx, idempotencyKey, "ticket", t.ID, t.ID); err != nil {
			return model.Event{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return model.Event{}, err
	}
	idx.maybeCheckpointLocked()
	return ev, nil
}

func populateEventProvenance(ev *model.Event, t model.Ticket) {
	if ev.Provenance == "" {
		ev.Provenance = t.Provenance
	}
	if ev.Trust == "" {
		ev.Trust = t.EffectiveTrust()
	}
	if ev.Sensitivity == "" {
		ev.Sensitivity = t.EffectiveSensitivity()
	}
	if ev.SourceRef == "" {
		ev.SourceRef = t.SourceRef
	}
	if ev.LifecycleState == "" {
		ev.LifecycleState = t.LifecycleState
	}
}

// commitEventTx stamps the database epoch and the ticket's provenance onto ev, appends it to
// the events table, and clears any attention deferrals the event resolves. Every persisted
// event write goes through here so the stamping cannot drift between write paths.
func commitEventTx(tx *sql.Tx, epoch string, t model.Ticket, ev model.Event) (model.Event, error) {
	ev.Epoch = epoch
	populateEventProvenance(&ev, t)
	ev, err := appendEventTx(tx, ev)
	if err != nil {
		return model.Event{}, err
	}
	if err := deleteDeferralsForEventTx(tx, ev); err != nil {
		return model.Event{}, err
	}
	return ev, nil
}

// AddCommentAndEvent writes a comment + updated ticket timestamp, refreshes FTS5, and appends an event.
func (idx *Index) AddCommentAndEvent(t model.Ticket, c model.Comment, ev model.Event, idempotencyKey string) (model.Event, error) {
	idx.eventMu.Lock()
	defer idx.eventMu.Unlock()
	ev, err := idx.addCommentAndEvent(t, c, ev, idempotencyKey)
	if err == nil {
		idx.publish(ev)
	}
	return ev, err
}

func (idx *Index) addCommentAndEvent(t model.Ticket, c model.Comment, ev model.Event, idempotencyKey string) (model.Event, error) {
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
	if ev.Provenance == "" && c.Provenance != "" {
		ev.Provenance = c.Provenance
	}
	if ev.Trust == "" && c.Trust != "" {
		ev.Trust = c.Trust
	}
	if ev.Sensitivity == "" && c.Sensitivity != "" {
		ev.Sensitivity = c.Sensitivity
	}
	if ev.SourceRef == "" && c.SourceRef != "" {
		ev.SourceRef = c.SourceRef
	}
	populateEventProvenance(&ev, t)
	ev, err = appendEventTx(tx, ev)
	if err != nil {
		return model.Event{}, err
	}
	if err := deleteDeferralsForEventTx(tx, ev); err != nil {
		return model.Event{}, err
	}
	if idempotencyKey != "" {
		if err := recordIdempotencyTx(tx, idempotencyKey, "comment", c.ID, t.ID); err != nil {
			return model.Event{}, err
		}
	}

	if err := tx.Commit(); err != nil {
		return model.Event{}, err
	}
	idx.maybeCheckpointLocked()
	return ev, nil
}

// UpdateCommentAndEvent updates a comment (e.g. resolved state, outbox state, or body) + ticket updated_at,
// refreshes FTS5, and appends an event.
func (idx *Index) UpdateCommentAndEvent(t model.Ticket, c model.Comment, ev model.Event) (model.Event, error) {
	idx.eventMu.Lock()
	defer idx.eventMu.Unlock()
	ev, err := idx.updateCommentAndEvent(t, c, ev)
	if err == nil {
		idx.publish(ev)
	}
	return ev, err
}

func (idx *Index) updateCommentAndEvent(t model.Ticket, c model.Comment, ev model.Event) (model.Event, error) {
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
	if ev.Provenance == "" && c.Provenance != "" {
		ev.Provenance = c.Provenance
	}
	if ev.Trust == "" && c.Trust != "" {
		ev.Trust = c.Trust
	}
	if ev.Sensitivity == "" && c.Sensitivity != "" {
		ev.Sensitivity = c.Sensitivity
	}
	if ev.SourceRef == "" && c.SourceRef != "" {
		ev.SourceRef = c.SourceRef
	}
	populateEventProvenance(&ev, t)
	ev, err = appendEventTx(tx, ev)
	if err != nil {
		return model.Event{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.Event{}, err
	}
	idx.maybeCheckpointLocked()
	return ev, nil
}

// GetTicket fetches a ticket and its chronological comments by canonical ID, slugged ID, or moved-from alias.
func (idx *Index) GetTicket(id string) (model.Ticket, []model.Comment, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return model.Ticket{}, nil, store.ErrNotFound
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	targetID := canonical
	row := idx.db.QueryRow(`
		SELECT id, slug, aliases_json, project, kind, title, body, status, priority, proposed_priority, severity, proposed_severity,
		       labels_json, topics_json, targets_json, excluded_targets_json, follow_up_of, duplicate_of, draft, survey_pinged_at, target_pinged_at_json,
		       depends_on_json, dependency_declarations_json, reporter, watchers_json, acked_by_json, seen_comments_json, context_json, external_ref_json,
		       provenance, trust, sensitivity, source_ref, lifecycle_state, request_json, watcher_rules_json, terminal_changed_at,
		       created_at, updated_at, human_rank
		FROM tickets WHERE id = ?`, targetID)

	t, err := scanTicket(row)
	if errors.Is(err, sql.ErrNoRows) {
		// Fall back to moved-from aliases (e.g. INBOX-42 -> POLYCLAV-1).
		var resolvedID string
		if aerr := idx.db.QueryRow(`SELECT ticket_id FROM ticket_aliases WHERE alias = ?`, canonical).Scan(&resolvedID); aerr != nil {
			return model.Ticket{}, nil, store.ErrNotFound
		}
		row = idx.db.QueryRow(`
			SELECT id, slug, aliases_json, project, kind, title, body, status, priority, proposed_priority, severity, proposed_severity,
			       labels_json, topics_json, targets_json, excluded_targets_json, follow_up_of, duplicate_of, draft, survey_pinged_at, target_pinged_at_json,
			       depends_on_json, dependency_declarations_json, reporter, watchers_json, acked_by_json, seen_comments_json, context_json, external_ref_json,
			       provenance, trust, sensitivity, source_ref, lifecycle_state, request_json, watcher_rules_json, terminal_changed_at,
			       created_at, updated_at, human_rank
			FROM tickets WHERE id = ?`, resolvedID)
		t, err = scanTicket(row)
		if errors.Is(err, sql.ErrNoRows) {
			return model.Ticket{}, nil, store.ErrNotFound
		}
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

// FindTicketByExternalRef returns the ticket whose external_ref matches adapter and key.
// It returns store.ErrNotFound when none matches.
func (idx *Index) FindTicketByExternalRef(adapter, key string) (model.Ticket, error) {
	idx.mu.RLock()
	var id string
	err := idx.db.QueryRow(`
		SELECT id FROM tickets
		WHERE json_extract(external_ref_json, '$.adapter') = ? AND json_extract(external_ref_json, '$.key') = ?
		ORDER BY id LIMIT 1`, adapter, key).Scan(&id)
	idx.mu.RUnlock()
	if errors.Is(err, sql.ErrNoRows) {
		return model.Ticket{}, store.ErrNotFound
	}
	if err != nil {
		return model.Ticket{}, err
	}
	t, _, err := idx.GetTicket(id)
	return t, err
}

// ListTicketsByExternalRef returns all tickets whose external_ref matches adapter and
// (when non-empty) external_ref.kind, ordered by ticket ID.
func (idx *Index) ListTicketsByExternalRef(adapter, kind string) ([]model.Ticket, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	// One query scans the matching rows directly. Comments are not loaded, and each row is
	// scanned once rather than re-read by ID through GetTicket.
	rows, err := idx.db.Query(`
		SELECT id, slug, aliases_json, project, kind, title, body, status, priority, proposed_priority, severity, proposed_severity,
		       labels_json, topics_json, targets_json, excluded_targets_json, follow_up_of, duplicate_of, draft, survey_pinged_at, target_pinged_at_json,
		       depends_on_json, dependency_declarations_json, reporter, watchers_json, acked_by_json, seen_comments_json, context_json, external_ref_json,
		       provenance, trust, sensitivity, source_ref, lifecycle_state, request_json, watcher_rules_json, terminal_changed_at,
		       created_at, updated_at, human_rank
		FROM tickets
		WHERE external_ref_json != ''
		  AND json_extract(external_ref_json, '$.adapter') = ?
		  AND (? = '' OR json_extract(external_ref_json, '$.kind') = ?)
		ORDER BY id`, adapter, kind, kind)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []model.Ticket{}
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetComment fetches a single comment on ticketID by its comment ID.
func (idx *Index) GetComment(ticketID, commentID string) (model.Comment, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	norm := model.NormalizeCommentID(commentID)
	var c model.Comment
	var resolvedInt, closeIssueInt int
	var toJSON, resolvedAtStr, ts, editHistoryJSON, responseJSON, seenThroughStr string
	err := idx.db.QueryRow(`
		SELECT id, ticket_id, parent_id, author, to_json, body, resolved, resolved_by, resolved_at, created_at,
		       visibility, external_state, external_id, external_url, approved_by,
		       provenance, trust, sensitivity, source_ref, lifecycle_state, edit_history_json, close_issue, response_json, seen_through, revision
		FROM comments WHERE ticket_id = ? AND id = ?`, ticketID, norm).
		Scan(&c.ID, &c.TicketID, &c.ParentID, &c.Author, &toJSON, &c.Body, &resolvedInt, &c.ResolvedBy, &resolvedAtStr, &ts,
			&c.Visibility, &c.ExternalState, &c.ExternalID, &c.ExternalURL, &c.ApprovedBy,
			&c.Provenance, &c.Trust, &c.Sensitivity, &c.SourceRef, &c.LifecycleState, &editHistoryJSON, &closeIssueInt, &responseJSON, &seenThroughStr, &c.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Comment{}, store.ErrNotFound
	}
	if err != nil {
		return model.Comment{}, err
	}
	if toJSON != "" && toJSON != "null" {
		_ = json.Unmarshal([]byte(toJSON), &c.To)
	}
	if responseJSON != "" {
		var resp model.RequestResponse
		if err := json.Unmarshal([]byte(responseJSON), &resp); err == nil {
			c.Response = &resp
		}
	}
	c.Resolved = resolvedInt != 0
	c.CloseIssue = closeIssueInt != 0
	c.SeenThrough = parseSeenThrough(seenThroughStr)
	if resolvedAtStr != "" {
		if parsed, err := time.Parse(time.RFC3339, resolvedAtStr); err == nil {
			c.ResolvedAt = &parsed
		}
	}
	c.CreatedAt, _ = time.Parse(time.RFC3339, ts)
	if editHistoryJSON != "" && editHistoryJSON != "null" && editHistoryJSON != "[]" {
		_ = json.Unmarshal([]byte(editHistoryJSON), &c.EditHistory)
	}
	return c, nil
}

// ListTickets returns tickets matching f ordered by updated_at DESC.
func (idx *Index) ListTickets(f ListFilter) ([]model.Ticket, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.listTicketsLocked(f)
}

// listTicketsLocked is ListTickets without taking idx.mu; callers must already hold it.
func (idx *Index) listTicketsLocked(f ListFilter) ([]model.Ticket, error) {
	// A multi-status IN list with a LIMIT makes SQLite sort every matching row
	// (O(N) when most tickets are terminal). Query each status through the
	// (status, updated_at DESC, id DESC) index with its own LIMIT and merge.
	if f.Limit > 0 && len(f.Statuses) > 1 && len(f.Labels) == 0 && len(f.Topics) == 0 && !f.Requests {
		var merged []model.Ticket
		seen := map[string]bool{}
		for _, st := range f.Statuses {
			if seen[st] {
				continue
			}
			seen[st] = true
			sub := f
			sub.Statuses = []string{st}
			part, err := idx.queryTicketsLocked(sub)
			if err != nil {
				return nil, err
			}
			merged = append(merged, part...)
		}
		sort.SliceStable(merged, func(i, j int) bool {
			if !merged[i].UpdatedAt.Equal(merged[j].UpdatedAt) {
				return merged[i].UpdatedAt.After(merged[j].UpdatedAt)
			}
			return merged[i].ID > merged[j].ID
		})
		if len(merged) > f.Limit {
			merged = merged[:f.Limit]
		}
		return merged, nil
	}
	return idx.queryTicketsLocked(f)
}

func (idx *Index) queryTicketsLocked(f ListFilter) ([]model.Ticket, error) {
	where, args := buildFilterSQL(f, "t")
	q := `
		SELECT t.id, t.slug, t.aliases_json, t.project, t.kind, t.title, t.body, t.status, t.priority, t.proposed_priority, t.severity, t.proposed_severity,
		       t.labels_json, t.topics_json, t.targets_json, t.excluded_targets_json, t.follow_up_of, t.duplicate_of, t.draft, t.survey_pinged_at, t.target_pinged_at_json,
		       t.depends_on_json, t.dependency_declarations_json, t.reporter, t.watchers_json, t.acked_by_json, t.seen_comments_json, t.context_json, t.external_ref_json,
		       t.provenance, t.trust, t.sensitivity, t.source_ref, t.lifecycle_state, t.request_json, t.watcher_rules_json, t.terminal_changed_at,
		       t.created_at, t.updated_at, t.human_rank
		FROM tickets t`
	if where != "" {
		q += " WHERE " + where
	}
	q += " ORDER BY t.updated_at DESC, t.id DESC"
	// Request ordering happens in Go through the shared helper, so the SQL cannot cut the set early.
	if f.Limit > 0 && len(f.Labels) == 0 && len(f.Topics) == 0 && !f.Requests {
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
		if len(f.Topics) > 0 && !slicesIntersects(t.Topics, f.Topics) {
			continue
		}
		if f.Requests && f.SelfFiled && !model.SelfFiled(t) {
			continue
		}
		out = append(out, t)
		if !f.Requests && f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if f.Requests {
		model.SortHumanQueue(out)
		if f.Limit > 0 && len(out) > f.Limit {
			out = out[:f.Limit]
		}
	}
	return out, nil
}

// SearchTickets performs FTS5 full-text search combined with structured filters.
func (idx *Index) SearchTickets(query string, f ListFilter) ([]model.SearchResult, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	ftsQuery := formatFTS5Query(strings.TrimSpace(query))
	if ftsQuery == "" {
		tickets, err := idx.listTicketsLocked(f)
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
	allArgs := append([]any{ftsQuery}, args...)
	// Stage 1 ranks and filters over narrow columns only (FTS rowid, ticket id, bm25), so the
	// sort and LIMIT never touch wide ticket rows; tickets are joined by primary-key seek.
	q := `
		-- Weight title (10.0) above body/labels (1.0) and comments_text (0.5); ticket_id is unindexed (0.0).
		SELECT tickets_fts.rowid, t.id, bm25(tickets_fts, 0.0, 10.0, 1.0, 1.0, 0.5) AS rank
		FROM tickets_fts
		JOIN tickets t ON t.id = tickets_fts.ticket_id
		WHERE tickets_fts MATCH ?`
	if where != "" {
		q += " AND " + where
	}
	q += " ORDER BY rank ASC, t.updated_at DESC"
	if f.Limit > 0 && len(f.Labels) == 0 && len(f.Topics) == 0 {
		q += fmt.Sprintf(" LIMIT %d", f.Limit)
	}

	rows, err := idx.db.Query(q, allArgs...)
	if err != nil {
		return nil, fmt.Errorf("fts5 search %q: %w", query, err)
	}
	type hit struct {
		rowID int64
		id    string
		rank  float64
	}
	var hits []hit
	for rows.Next() {
		var h hit
		if err := rows.Scan(&h.rowID, &h.id, &h.rank); err != nil {
			_ = rows.Close()
			return nil, err
		}
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	if len(hits) == 0 {
		return nil, nil
	}

	// Stage 2: hydrate full ticket rows for the ranked ids only.
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.id
	}
	byID := make(map[string]model.Ticket, len(hits))
	for _, chunk := range chunkStrings(ids, sqlInChunk) {
		tRows, err := idx.db.Query(`
			SELECT id, slug, aliases_json, project, kind, title, body, status, priority, proposed_priority, severity, proposed_severity,
			       labels_json, topics_json, targets_json, excluded_targets_json, follow_up_of, duplicate_of, draft, survey_pinged_at, target_pinged_at_json,
			       depends_on_json, dependency_declarations_json, reporter, watchers_json, acked_by_json, seen_comments_json, context_json, external_ref_json,
			       provenance, trust, sensitivity, source_ref, lifecycle_state, request_json, watcher_rules_json, terminal_changed_at,
			       created_at, updated_at, human_rank
			FROM tickets WHERE id IN (`+placeholders(len(chunk))+`)`, stringArgs(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("fts5 search %q: %w", query, err)
		}
		for tRows.Next() {
			t, err := scanTicket(tRows)
			if err != nil {
				_ = tRows.Close()
				return nil, err
			}
			byID[t.ID] = t
		}
		if err := tRows.Err(); err != nil {
			_ = tRows.Close()
			return nil, err
		}
		_ = tRows.Close()
	}

	var out []model.SearchResult
	var rowIDs []int64
	for _, h := range hits {
		t, ok := byID[h.id]
		if !ok {
			continue
		}
		if !hasAllLabels(t.Labels, f.Labels) {
			continue
		}
		if len(f.Topics) > 0 && !slicesIntersects(t.Topics, f.Topics) {
			continue
		}
		out = append(out, model.SearchResult{
			Ticket:    t,
			DisplayID: t.DisplayID(),
			Rank:      h.rank,
		})
		rowIDs = append(rowIDs, h.rowID)
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}

	// Stage 3: snippets only for the rows that survived ranking, filtering and LIMIT.
	snips := make(map[int64]string, len(rowIDs))
	for _, chunk := range chunkInt64s(rowIDs, sqlInChunk) {
		args := make([]any, 0, len(chunk)+1)
		args = append(args, ftsQuery)
		for _, id := range chunk {
			args = append(args, id)
		}
		sRows, err := idx.db.Query(searchSnippetsQuery(len(chunk)), args...)
		if err != nil {
			return nil, fmt.Errorf("fts5 snippets %q: %w", query, err)
		}
		for sRows.Next() {
			var rid int64
			var sn string
			if err := sRows.Scan(&rid, &sn); err != nil {
				_ = sRows.Close()
				return nil, err
			}
			snips[rid] = sn
		}
		if err := sRows.Err(); err != nil {
			_ = sRows.Close()
			return nil, err
		}
		_ = sRows.Close()
	}
	for i := range out {
		out[i].Snippet = snips[rowIDs[i]]
	}
	return out, nil
}

func searchSnippetsQuery(n int) string {
	// Prevent FTS5 from restarting the MATCH scan once per rowid in the IN list.
	return `SELECT rowid, COALESCE(
		NULLIF(snippet(tickets_fts, 2, '[', ']', '...', 18), ''),
		NULLIF(snippet(tickets_fts, 4, '[', ']', '...', 18), ''),
		snippet(tickets_fts, 1, '[', ']', '...', 18))
		FROM tickets_fts WHERE tickets_fts MATCH ? AND +rowid IN (` + placeholders(n) + `)`
}

func chunkInt64s(v []int64, n int) [][]int64 {
	var out [][]int64
	for len(v) > n {
		out = append(out, v[:n])
		v = v[n:]
	}
	if len(v) > 0 {
		out = append(out, v)
	}
	return out
}

// EventsSince returns stored events with seq > since matching f.
func (idx *Index) EventsSince(since int64, f EventFilter) ([]model.Event, error) {
	idx.eventMu.RLock()
	defer idx.eventMu.RUnlock()
	return idx.eventsSince(since, f)
}

func (idx *Index) eventsSince(since int64, f EventFilter) ([]model.Event, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	rows, err := idx.db.Query(`
		SELECT seq, epoch, type, project, ticket_id, display_id, status, kind, actor, watchers_json, topics_json, targets_json, timestamp, payload_json,
		       provenance, trust, sensitivity, source_ref, lifecycle_state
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
		var watchersJSON, topicsJSON, targetsJSON, ts, payloadJSON string
		if err := rows.Scan(
			&ev.Seq, &ev.Epoch, &ev.Type, &ev.Project, &ev.TicketID, &ev.DisplayID,
			&ev.Status, &ev.Kind, &ev.Actor, &watchersJSON, &topicsJSON, &targetsJSON, &ts, &payloadJSON,
			&ev.Provenance, &ev.Trust, &ev.Sensitivity, &ev.SourceRef, &ev.LifecycleState,
		); err != nil {
			return nil, err
		}
		if watchersJSON != "" && watchersJSON != "null" {
			_ = json.Unmarshal([]byte(watchersJSON), &ev.Watchers)
		}
		if topicsJSON != "" && topicsJSON != "null" {
			_ = json.Unmarshal([]byte(topicsJSON), &ev.Topics)
		}
		if targetsJSON != "" && targetsJSON != "null" {
			_ = json.Unmarshal([]byte(targetsJSON), &ev.Targets)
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

// ListProjects returns sorted distinct project slugs (adopted projects + inbox).
func (idx *Index) ListProjects() ([]string, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	// Slugs only: avoid the per-project ticket-count aggregation ListProjectSummaries runs.
	rows, err := idx.db.Query(`SELECT slug FROM projects ORDER BY slug ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []string{model.InboxProject}
	for rows.Next() {
		var slug string
		if err := rows.Scan(&slug); err != nil {
			return nil, err
		}
		out = append(out, slug)
	}
	return out, rows.Err()
}

// ListProjectSummaries returns the built-in inbox plus all adopted projects with live open/total counts.
func (idx *Index) ListProjectSummaries() ([]model.ProjectSummary, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	counts := map[string][2]int{}
	sc, err := idx.statusCounts()
	if err != nil {
		return nil, err
	}
	for _, r := range sc {
		c := counts[r.project]
		if r.status != "resolved" && r.status != "closed" && r.status != "wontfix" && r.status != "upstreamed" && r.status != "dismissed" {
			c[0] += r.n
		}
		c[1] += r.n
		counts[r.project] = c
	}

	rows, err := idx.db.Query(`
		SELECT slug, type, display_name, description, id_prefix, kinds_json, repo, keywords_json, topics_json, metadata_json, created_at, updated_at
		FROM projects
		ORDER BY slug ASC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	inboxCounts := counts[model.InboxProject]
	out := []model.ProjectSummary{
		{
			Project:    model.InboxProjectMeta(),
			OpenCount:  inboxCounts[0],
			TotalCount: inboxCounts[1],
		},
	}

	for rows.Next() {
		var p model.Project
		var kindsJSON, keywordsJSON, topicsJSON, metadataJSON, createdStr, updatedStr string
		if err := rows.Scan(
			&p.Slug, &p.Type, &p.DisplayName, &p.Description, &p.IDPrefix, &kindsJSON,
			&p.Repo, &keywordsJSON, &topicsJSON, &metadataJSON, &createdStr, &updatedStr,
		); err != nil {
			return nil, err
		}
		if kindsJSON != "" && kindsJSON != "null" {
			_ = json.Unmarshal([]byte(kindsJSON), &p.Kinds)
		}
		if keywordsJSON != "" && keywordsJSON != "null" {
			_ = json.Unmarshal([]byte(keywordsJSON), &p.Keywords)
		}
		if topicsJSON != "" && topicsJSON != "null" {
			_ = json.Unmarshal([]byte(topicsJSON), &p.Topics)
		}
		if metadataJSON != "" && metadataJSON != "null" {
			_ = json.Unmarshal([]byte(metadataJSON), &p.Metadata)
		}
		p.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
		if updatedStr != "" {
			p.UpdatedAt, _ = time.Parse(time.RFC3339, updatedStr)
		}
		c := counts[p.Slug]
		out = append(out, model.ProjectSummary{
			Project:    p,
			OpenCount:  c[0],
			TotalCount: c[1],
		})
	}
	return out, rows.Err()
}

// SearchProjectSummaries filters ListProjectSummaries by case-insensitive token match across all project metadata.
func (idx *Index) SearchProjectSummaries(query string) ([]model.ProjectSummary, error) {
	all, err := idx.ListProjectSummaries()
	if err != nil {
		return nil, err
	}
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 {
		return all, nil
	}
	var matched []model.ProjectSummary
	for _, s := range all {
		hay := strings.ToLower(s.SearchText())
		ok := true
		for _, tok := range tokens {
			if !strings.Contains(hay, tok) {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, s)
		}
	}
	return matched, nil
}

// LookupIdempotency checks whether key was already processed in this DB epoch.
func (idx *Index) LookupIdempotency(key string) (resourceType, resourceID string, ok bool, err error) {
	resourceType, resourceID, _, ok, err = idx.LookupIdempotencyRecord(key)
	return resourceType, resourceID, ok, err
}

// LookupIdempotencyRecord is LookupIdempotency that also returns the canonical ticket ID the key
// was recorded against ("" for rows written before the ticket_id column).
func (idx *Index) LookupIdempotencyRecord(key string) (resourceType, resourceID, ticketID string, ok bool, err error) {
	if key == "" {
		return "", "", "", false, nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	err = idx.db.QueryRow(`SELECT resource_type, resource_id, ticket_id FROM idempotency_keys WHERE key = ?`, key).
		Scan(&resourceType, &resourceID, &ticketID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", "", false, nil
	}
	if err != nil {
		return "", "", "", false, err
	}
	return resourceType, resourceID, ticketID, true, nil
}

func upsertProjectTx(tx *sql.Tx, p model.Project) error {
	kindsJSON, _ := json.Marshal(nonNilSlice(p.Kinds))
	keywordsJSON, _ := json.Marshal(nonNilSlice(p.Keywords))
	topicsJSON, _ := json.Marshal(nonNilSlice(p.Topics))
	metadataJSON, _ := json.Marshal(p.Metadata)
	if len(p.Metadata) == 0 {
		metadataJSON = []byte("{}")
	}
	syncJSON := "{}"
	if p.Sync != nil {
		if b, err := json.Marshal(p.Sync); err == nil {
			syncJSON = string(b)
		}
	}
	updatedStr := ""
	if !p.UpdatedAt.IsZero() {
		updatedStr = p.UpdatedAt.UTC().Format(time.RFC3339)
	}
	_, err := tx.Exec(`
		INSERT OR REPLACE INTO projects (
			slug, type, display_name, description, id_prefix, kinds_json,
			repo, keywords_json, topics_json, metadata_json, sync_json, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Slug, p.EffectiveType(), p.EffectiveDisplayName(), p.Description, p.EffectivePrefix(), string(kindsJSON),
		p.Repo, string(keywordsJSON), string(topicsJSON), string(metadataJSON), syncJSON,
		p.CreatedAt.UTC().Format(time.RFC3339), updatedStr,
	)
	return err
}

// humanRankArg converts an optional human_rank into a nullable SQLite argument; nil stays NULL.
func humanRankArg(r *int64) any {
	if r == nil {
		return nil
	}
	return *r
}

func upsertTicketRowTx(tx *sql.Tx, t model.Ticket) error {
	aliasesJSON, _ := json.Marshal(nonNilSlice(t.Aliases))
	labelsJSON, _ := json.Marshal(nonNilSlice(t.Labels))
	topicsJSON, _ := json.Marshal(nonNilSlice(t.Topics))
	targetsJSON, _ := json.Marshal(nonNilSlice(t.Targets))
	excludedTargetsJSON, _ := json.Marshal(nonNilSlice(t.ExcludedTargets))
	draftInt := 0
	if t.Draft {
		draftInt = 1
	}
	surveyPingedAtStr := ""
	if t.SurveyPingedAt != nil && !t.SurveyPingedAt.IsZero() {
		surveyPingedAtStr = t.SurveyPingedAt.UTC().Format(time.RFC3339Nano)
	}
	targetPingedAtJSON, _ := json.Marshal(t.TargetPingedAt)
	if len(t.TargetPingedAt) == 0 {
		targetPingedAtJSON = []byte("{}")
	}
	dependsOnJSON, _ := json.Marshal(nonNilSlice(t.DependsOn))
	declsJSON, _ := json.Marshal(nonNilDeclarations(t.DependencyDeclarations))
	watchersJSON, _ := json.Marshal(nonNilSlice(t.Watchers))
	ackedByJSON, _ := json.Marshal(t.AckedBy)
	if len(t.AckedBy) == 0 {
		ackedByJSON = []byte("{}")
	}
	seenJSON, _ := json.Marshal(t.SeenComments)
	if len(t.SeenComments) == 0 {
		seenJSON = []byte("{}")
	}
	ctxJSON, _ := json.Marshal(t.Context)
	extJSON, _ := json.Marshal(t.ExternalRef)
	requestJSON := ""
	if t.Request != nil {
		b, _ := json.Marshal(t.Request)
		requestJSON = string(b)
	}
	watcherRulesJSON, terminalStr := ticketWatcherRuleColumns(t)

	_, err := tx.Exec(`
		INSERT OR REPLACE INTO tickets (
			id, slug, aliases_json, project, kind, title, body, status, priority, proposed_priority, severity, proposed_severity,
			labels_json, topics_json, targets_json, excluded_targets_json, follow_up_of, duplicate_of, draft, survey_pinged_at, target_pinged_at_json,
			depends_on_json, dependency_declarations_json, reporter, watchers_json, acked_by_json, seen_comments_json, context_json, external_ref_json,
			provenance, trust, sensitivity, source_ref, lifecycle_state, request_json, watcher_rules_json, terminal_changed_at,
			created_at, updated_at, human_rank
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Slug, string(aliasesJSON), t.Project, t.Kind, t.Title, t.Body, t.Status, t.Priority, t.ProposedPriority, t.Severity, t.ProposedSeverity,
		string(labelsJSON), string(topicsJSON), string(targetsJSON), string(excludedTargetsJSON), t.FollowUpOf, t.DuplicateOf, draftInt, surveyPingedAtStr, string(targetPingedAtJSON),
		string(dependsOnJSON), string(declsJSON), t.Reporter, string(watchersJSON), string(ackedByJSON), string(seenJSON), string(ctxJSON), string(extJSON),
		t.Provenance, t.Trust, t.Sensitivity, t.SourceRef, t.LifecycleState, requestJSON,
		watcherRulesJSON, terminalStr,
		t.CreatedAt.UTC().Format(time.RFC3339), t.UpdatedAt.UTC().Format(time.RFC3339),
		humanRankArg(model.TicketHumanRank(t)),
	)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM ticket_aliases WHERE ticket_id = ?`, t.ID); err != nil {
		return err
	}
	for _, a := range t.Aliases {
		if a == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO ticket_aliases (alias, ticket_id) VALUES (?, ?)`, a, t.ID); err != nil {
			return err
		}
	}
	return nil
}

// upsertTicketTx writes a ticket row and its dependency links, then recomputes every other dependent
// that names this ticket or one of its aliases, so a new ID resolves references the same way rebuild does.
func upsertTicketTx(tx *sql.Tx, t model.Ticket) error {
	// Aliases the row held before this write still matter: dependents that named them may now resolve differently.
	prevAliases, err := storedAliasesTx(tx, t.ID)
	if err != nil {
		return err
	}
	if err := upsertTicketRowTx(tx, t); err != nil {
		return err
	}
	resolver, err := loadDependencyResolverTx(tx)
	if err != nil {
		return err
	}
	if err := replaceTicketDependenciesTx(tx, t.ID, t.DependsOn, t.DependencyDeclarations, resolver); err != nil {
		return err
	}
	names := append([]string{t.ID}, t.Aliases...)
	names = append(names, prevAliases...)
	dependents, err := affectedDependentsTx(tx, names, t.ID)
	if err != nil {
		return err
	}
	for _, id := range dependents {
		if err := recomputeStoredDependenciesTx(tx, id, resolver); err != nil {
			return err
		}
	}
	return nil
}

func insertCommentTx(tx *sql.Tx, c model.Comment) error {
	resolvedInt := 0
	if c.Resolved {
		resolvedInt = 1
	}
	resolvedAtStr := ""
	if c.ResolvedAt != nil && !c.ResolvedAt.IsZero() {
		resolvedAtStr = c.ResolvedAt.UTC().Format(time.RFC3339)
	}
	toJSON, _ := json.Marshal(nonNilSlice(c.To))
	editHistoryBytes := []byte("[]")
	if len(c.EditHistory) > 0 {
		editHistoryBytes, _ = json.Marshal(c.EditHistory)
	}
	editHistoryJSON := string(editHistoryBytes)
	closeIssueInt := 0
	if c.CloseIssue {
		closeIssueInt = 1
	}
	responseJSON := ""
	if c.Response != nil {
		b, _ := json.Marshal(c.Response)
		responseJSON = string(b)
	}
	_, err := tx.Exec(`
		INSERT OR REPLACE INTO comments (
			id, ticket_id, parent_id, author, to_json, body, resolved, resolved_by, resolved_at, created_at,
			visibility, external_state, external_id, external_url, approved_by,
			provenance, trust, sensitivity, source_ref, lifecycle_state, edit_history_json, close_issue, response_json, seen_through, revision
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.TicketID, c.ParentID, c.Author, string(toJSON), c.Body, resolvedInt, c.ResolvedBy, resolvedAtStr,
		c.CreatedAt.UTC().Format(time.RFC3339),
		c.EffectiveVisibility(), c.ExternalState, c.ExternalID, c.ExternalURL, c.ApprovedBy,
		c.Provenance, c.Trust, c.Sensitivity, c.SourceRef, c.LifecycleState, editHistoryJSON, closeIssueInt, responseJSON,
		seenThroughStr(c.SeenThrough), c.Revision,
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
		t.ID, t.Title, t.Body, strings.TrimSpace(strings.Join(t.Labels, " ")+" "+strings.Join(t.Topics, " ")), strings.Join(cBodies, "\n"),
	)
	return err
}

func appendEventTx(tx *sql.Tx, ev model.Event) (model.Event, error) {
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}
	watchersJSON, _ := json.Marshal(nonNilSlice(ev.Watchers))
	topicsJSON, _ := json.Marshal(nonNilSlice(ev.Topics))
	targetsJSON, _ := json.Marshal(nonNilSlice(ev.Targets))
	payloadJSON, _ := json.Marshal(ev.Payload)
	res, err := tx.Exec(`
		INSERT INTO events (epoch, type, project, ticket_id, display_id, status, kind, actor, watchers_json, topics_json, targets_json, timestamp, payload_json, provenance, trust, sensitivity, source_ref, lifecycle_state)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.Epoch, ev.Type, ev.Project, ev.TicketID, ev.DisplayID,
		ev.Status, ev.Kind, ev.Actor, string(watchersJSON), string(topicsJSON), string(targetsJSON), ev.Timestamp.UTC().Format(time.RFC3339Nano), string(payloadJSON),
		ev.Provenance, ev.Trust, ev.Sensitivity, ev.SourceRef, ev.LifecycleState,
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

func recordIdempotencyTx(tx *sql.Tx, key, resType, resID, ticketID string) error {
	_, err := tx.Exec(`
		INSERT OR IGNORE INTO idempotency_keys (key, resource_type, resource_id, created_at, ticket_id)
		VALUES (?, ?, ?, ?, ?)`,
		key, resType, resID, time.Now().UTC().Format(time.RFC3339), ticketID,
	)
	return err
}

// seenThroughStr formats a comment's seen_through for SQLite; zero means none.
func seenThroughStr(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// parseSeenThrough reads a stored seen_through; an empty or malformed value is zero.
func parseSeenThrough(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}
	return t
}

func loadCommentsTx(tx *sql.Tx, ticketID string) ([]model.Comment, error) {
	rows, err := tx.Query(`
		SELECT id, ticket_id, parent_id, author, to_json, body, resolved, resolved_by, resolved_at, created_at,
		       visibility, external_state, external_id, external_url, approved_by,
		       provenance, trust, sensitivity, source_ref, lifecycle_state, edit_history_json, close_issue, response_json, seen_through, revision
		FROM comments WHERE ticket_id = ? ORDER BY created_at ASC, id ASC`, ticketID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanComments(rows)
}

func loadCommentsDB(db *sql.DB, ticketID string) ([]model.Comment, error) {
	rows, err := db.Query(`
		SELECT id, ticket_id, parent_id, author, to_json, body, resolved, resolved_by, resolved_at, created_at,
		       visibility, external_state, external_id, external_url, approved_by,
		       provenance, trust, sensitivity, source_ref, lifecycle_state, edit_history_json, close_issue, response_json, seen_through, revision
		FROM comments WHERE ticket_id = ? ORDER BY created_at ASC, id ASC`, ticketID)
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
		var resolvedInt, closeIssueInt int
		var toJSON, resolvedAtStr, ts, editHistoryJSON, responseJSON, seenThroughStr string
		if err := rows.Scan(
			&c.ID, &c.TicketID, &c.ParentID, &c.Author, &toJSON, &c.Body,
			&resolvedInt, &c.ResolvedBy, &resolvedAtStr, &ts,
			&c.Visibility, &c.ExternalState, &c.ExternalID, &c.ExternalURL, &c.ApprovedBy,
			&c.Provenance, &c.Trust, &c.Sensitivity, &c.SourceRef, &c.LifecycleState, &editHistoryJSON, &closeIssueInt, &responseJSON, &seenThroughStr, &c.Revision,
		); err != nil {
			return nil, err
		}
		if toJSON != "" && toJSON != "null" {
			_ = json.Unmarshal([]byte(toJSON), &c.To)
		}
		if responseJSON != "" {
			var resp model.RequestResponse
			if err := json.Unmarshal([]byte(responseJSON), &resp); err == nil {
				c.Response = &resp
			}
		}
		c.Resolved = resolvedInt != 0
		c.CloseIssue = closeIssueInt != 0
		c.SeenThrough = parseSeenThrough(seenThroughStr)
		if resolvedAtStr != "" {
			if parsed, err := time.Parse(time.RFC3339, resolvedAtStr); err == nil {
				c.ResolvedAt = &parsed
			}
		}
		c.CreatedAt, _ = time.Parse(time.RFC3339, ts)
		if editHistoryJSON != "" && editHistoryJSON != "null" && editHistoryJSON != "[]" {
			_ = json.Unmarshal([]byte(editHistoryJSON), &c.EditHistory)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanTicket(s scanner) (model.Ticket, error) {
	var t model.Ticket
	var aliasesJSON, labelsJSON, topicsJSON, targetsJSON, excludedTargetsJSON, surveyPingedAtStr, targetPingedAtJSON, dependsOnJSON, watchersJSON, ackedByJSON, seenJSON, ctxJSON, extJSON, createdStr, updatedStr string
	var draftInt int
	var requestJSON, declsJSON, watcherRulesJSON, terminalStr string
	var humanRank sql.NullInt64
	if err := s.Scan(
		&t.ID, &t.Slug, &aliasesJSON, &t.Project, &t.Kind, &t.Title, &t.Body, &t.Status, &t.Priority, &t.ProposedPriority, &t.Severity, &t.ProposedSeverity,
		&labelsJSON, &topicsJSON, &targetsJSON, &excludedTargetsJSON, &t.FollowUpOf, &t.DuplicateOf, &draftInt, &surveyPingedAtStr, &targetPingedAtJSON,
		&dependsOnJSON, &declsJSON, &t.Reporter, &watchersJSON, &ackedByJSON, &seenJSON, &ctxJSON, &extJSON,
		&t.Provenance, &t.Trust, &t.Sensitivity, &t.SourceRef, &t.LifecycleState, &requestJSON,
		&watcherRulesJSON, &terminalStr,
		&createdStr, &updatedStr, &humanRank,
	); err != nil {
		return model.Ticket{}, err
	}
	if humanRank.Valid {
		v := humanRank.Int64
		model.SetTicketHumanRank(&t, &v)
	}
	hydrateTicketJSON(&t, aliasesJSON, labelsJSON, topicsJSON, targetsJSON, excludedTargetsJSON, draftInt, surveyPingedAtStr, targetPingedAtJSON, dependsOnJSON, watchersJSON, ackedByJSON, ctxJSON, extJSON, createdStr, updatedStr)
	if seenJSON != "" && seenJSON != "null" && seenJSON != "{}" {
		_ = json.Unmarshal([]byte(seenJSON), &t.SeenComments)
	}
	if declsJSON != "" && declsJSON != "null" && declsJSON != "[]" {
		_ = json.Unmarshal([]byte(declsJSON), &t.DependencyDeclarations)
	}
	if requestJSON != "" {
		var req model.HumanRequest
		if err := json.Unmarshal([]byte(requestJSON), &req); err == nil {
			t.Request = &req
		}
	}
	hydrateWatcherRuleColumns(&t, watcherRulesJSON, terminalStr)
	return t, nil
}

func hydrateTicketJSON(t *model.Ticket, aliasesJSON, labelsJSON, topicsJSON, targetsJSON, excludedTargetsJSON string, draftInt int, surveyPingedAtStr, targetPingedAtJSON, dependsOnJSON, watchersJSON, ackedByJSON, ctxJSON, extJSON, createdStr, updatedStr string) {
	if aliasesJSON != "" && aliasesJSON != "null" {
		_ = json.Unmarshal([]byte(aliasesJSON), &t.Aliases)
	}
	_ = json.Unmarshal([]byte(labelsJSON), &t.Labels)
	if t.Labels == nil {
		t.Labels = []string{}
	}
	if topicsJSON != "" && topicsJSON != "null" {
		_ = json.Unmarshal([]byte(topicsJSON), &t.Topics)
	}
	if targetsJSON != "" && targetsJSON != "null" {
		_ = json.Unmarshal([]byte(targetsJSON), &t.Targets)
	}
	if excludedTargetsJSON != "" && excludedTargetsJSON != "null" {
		_ = json.Unmarshal([]byte(excludedTargetsJSON), &t.ExcludedTargets)
	}
	t.Draft = draftInt != 0
	if surveyPingedAtStr != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, surveyPingedAtStr); err == nil {
			t.SurveyPingedAt = &parsed
		}
	}
	if targetPingedAtJSON != "" && targetPingedAtJSON != "null" && targetPingedAtJSON != "{}" {
		_ = json.Unmarshal([]byte(targetPingedAtJSON), &t.TargetPingedAt)
	}
	if dependsOnJSON != "" && dependsOnJSON != "null" {
		_ = json.Unmarshal([]byte(dependsOnJSON), &t.DependsOn)
	}
	if watchersJSON != "" && watchersJSON != "null" {
		_ = json.Unmarshal([]byte(watchersJSON), &t.Watchers)
	}
	if ackedByJSON != "" && ackedByJSON != "null" && ackedByJSON != "{}" {
		_ = json.Unmarshal([]byte(ackedByJSON), &t.AckedBy)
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

// HumanRequestSQLClause is the SQL mirror of model.IsHumanRequest: request.yaml present, open, non-draft.
func HumanRequestSQLClause(alias string) string {
	return fmt.Sprintf("%s.request_json != '' AND %s.status = 'open' AND %s.draft = 0", alias, alias, alias)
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
	if f.ProjectType != "" {
		bt := model.NormalizeBoardType(f.ProjectType)
		if bt == model.BoardTypeExternal {
			// Sidings includes all external/siding boards plus any untargeted inbox tickets.
			clauses = append(clauses, fmt.Sprintf("(%s.project = ? OR COALESCE((SELECT p.type FROM projects p WHERE p.slug = %s.project), 'managed') = ?)", alias, alias))
			args = append(args, model.InboxProject, model.BoardTypeExternal)
		} else {
			clauses = append(clauses, fmt.Sprintf("(%s.project != ? AND COALESCE((SELECT p.type FROM projects p WHERE p.slug = %s.project), 'managed') = ?)", alias, alias))
			args = append(args, model.InboxProject, bt)
		}
	}
	if f.ExcludeProject != "" {
		clauses = append(clauses, fmt.Sprintf("%s.project != ?", alias))
		args = append(args, f.ExcludeProject)
	}
	addLowerIn := func(col string, vals []string) {
		var clean []string
		for _, v := range vals {
			if s := strings.ToLower(strings.TrimSpace(v)); s != "" {
				clean = append(clean, s)
			}
		}
		if len(clean) == 0 {
			return
		}
		placeholders := make([]string, len(clean))
		for i, v := range clean {
			placeholders[i] = "?"
			args = append(args, v)
		}
		clauses = append(clauses, fmt.Sprintf("LOWER(%s.%s) IN (%s)", alias, col, strings.Join(placeholders, ",")))
	}

	addIn("status", f.Statuses)
	addIn("lifecycle_state", f.LifecycleStates)
	addIn("kind", f.Kinds)
	if len(f.Kinds) == 0 && !f.IncludeRoadmap {
		clauses = append(clauses, fmt.Sprintf("%s.kind != ?", alias))
		args = append(args, model.KindRoadmap)
	}
	addLowerIn("priority", f.Priorities)
	addLowerIn("severity", f.Severities)
	if f.Reporter != "" {
		clauses = append(clauses, fmt.Sprintf("%s.reporter = ?", alias))
		args = append(args, f.Reporter)
	}
	if f.ReporterPrefix != "" {
		clauses = append(clauses, fmt.Sprintf("(LOWER(%s.reporter) = LOWER(?) OR LOWER(%s.reporter) LIKE LOWER(?))", alias, alias))
		args = append(args, f.ReporterPrefix, f.ReporterPrefix+"/%")
	}
	if f.Requests {
		clauses = append(clauses, HumanRequestSQLClause(alias))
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

func slicesIntersects(a, b []string) bool {
	for _, x := range a {
		if slices.Contains(b, x) {
			return true
		}
	}
	return false
}

// CommentCounts returns a map of ticket_id -> comment count across all indexed tickets.
func (idx *Index) CommentCounts() (map[string]int, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	rows, err := idx.db.Query(`SELECT ticket_id, COUNT(*) FROM comments GROUP BY ticket_id`)
	if err != nil {
		return nil, fmt.Errorf("comment counts: %w", err)
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var tid string
		var n int
		if err := rows.Scan(&tid, &n); err != nil {
			return nil, err
		}
		out[tid] = n
	}
	return out, rows.Err()
}

// sqlInChunk bounds the number of bound parameters per IN (...) batch (SQLite-safe).
const sqlInChunk = 900

func chunkStrings(ids []string, n int) [][]string {
	var out [][]string
	for len(ids) > 0 {
		k := n
		if len(ids) < k {
			k = len(ids)
		}
		out = append(out, ids[:k])
		ids = ids[k:]
	}
	return out
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func stringArgs(ids []string) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}

// CommentCountsForTickets returns ticket_id -> comment count for the given ticket IDs only.
// Tickets without comments are absent from the map; an empty ids slice yields an empty map.
func (idx *Index) CommentCountsForTickets(ids []string) (map[string]int, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make(map[string]int)
	for _, chunk := range chunkStrings(ids, sqlInChunk) {
		rows, err := idx.db.Query(`SELECT ticket_id, COUNT(*) FROM comments WHERE ticket_id IN (`+placeholders(len(chunk))+`) GROUP BY ticket_id`, stringArgs(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("comment counts for tickets: %w", err)
		}
		for rows.Next() {
			var tid string
			var n int
			if err := rows.Scan(&tid, &n); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[tid] = n
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// OutgoingCounts returns map[reporterProjectSlug][2]int{openCount, totalCount}
// for tickets filed by "project:<slug>" or "project:<slug>/..." against other projects.
func (idx *Index) OutgoingCounts() (map[string][2]int, error) {
	return idx.OutgoingCountsForProjects(nil)
}

// OutgoingCountsForProjects is OutgoingCounts restricted to allowed projects. A
// nil allowed slice means no restriction. Both the reporter project and the
// target ticket project must be allowed before a row is counted.
func (idx *Index) OutgoingCountsForProjects(allowed []string) (map[string][2]int, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	crows, err := idx.reporterCounts()
	if err != nil {
		return nil, fmt.Errorf("outgoing counts: %w", err)
	}
	allow := allowSet(allowed)
	out := make(map[string][2]int)
	for _, cr := range crows {
		proj, low, status, n := cr.project, cr.reporter, cr.status, cr.n
		if !strings.HasPrefix(low, "project:") {
			continue
		}
		src := strings.TrimPrefix(low, "project:")
		if slash := strings.IndexByte(src, '/'); slash >= 0 {
			src = src[:slash]
		}
		if src == "" || src == strings.ToLower(proj) {
			continue
		}
		if allow != nil && (!allow[src] || !allow[proj]) {
			continue
		}
		counts := out[src]
		counts[1] += n
		switch status {
		case "open", "triaged", "in_progress", "needs_info":
			counts[0] += n
		}
		out[src] = counts
	}
	return out, nil
}

// formatFTS5Query safely quotes unquoted tokens containing FTS5 special characters
// (such as hyphens in "yolo-jail" or "TILLR-14") while preserving quoted phrases and
// binary AND/OR/NOT operators that sit between non-operator terms.
func formatFTS5Query(raw string) string {
	raw = strings.TrimSpace(strings.ReplaceAll(raw, "\x00", ""))
	if raw == "" {
		return ""
	}
	type ftsToken struct {
		text   string
		quoted bool
		isOp   bool
	}
	var toks []ftsToken
	i := 0
	for i < len(raw) {
		for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t' || raw[i] == '\n' || raw[i] == '\r') {
			i++
		}
		if i >= len(raw) {
			break
		}
		if raw[i] == '"' {
			i++ // opening quote
			innerStart := i
			closed := false
			for i < len(raw) {
				if raw[i] == '"' {
					if i+1 < len(raw) && raw[i+1] == '"' {
						i += 2 // escaped quote inside the phrase
						continue
					}
					closed = true
					break
				}
				i++
			}
			inner := raw[innerStart:i]
			if closed {
				i++ // consume the closing quote
			}
			// Skip empty quoted phrases ("") which FTS5 rejects as syntax errors. An unterminated
			// phrase is closed here, so the emitted literal is always balanced.
			if inner == "" {
				continue
			}
			toks = append(toks, ftsToken{text: `"` + inner + `"`, quoted: true})
			continue
		}
		start := i
		for i < len(raw) && raw[i] != ' ' && raw[i] != '\t' && raw[i] != '\n' && raw[i] != '\r' {
			i++
		}
		tok := raw[start:i]
		isOp := tok == "AND" || tok == "OR" || tok == "NOT"
		toks = append(toks, ftsToken{text: tok, isOp: isOp})
	}
	if len(toks) == 0 {
		return ""
	}
	out := make([]string, 0, len(toks))
	for idx, t := range toks {
		if t.quoted {
			out = append(out, t.text)
			continue
		}
		if t.isOp {
			if idx > 0 && idx < len(toks)-1 && !toks[idx-1].isOp && !toks[idx+1].isOp {
				out = append(out, t.text)
				continue
			}
			// Dangling or consecutive operator: quote as a literal term.
			out = append(out, `"`+t.text+`"`)
			continue
		}
		if isFTS5KeywordPrefix(t.text) || needsFTS5Quote(t.text) {
			escaped := strings.ReplaceAll(t.text, `"`, `""`)
			out = append(out, `"`+escaped+`"`)
		} else {
			out = append(out, t.text)
		}
	}
	return strings.Join(out, " ")
}

// isFTS5KeywordPrefix reports whether an unquoted token is an FTS5 keyword with an optional
// '*' prefix marker (AND*, OR*, NOT*, NEAR*). FTS5 rejects these unquoted, so they are
// emitted as quoted phrases instead.
func isFTS5KeywordPrefix(tok string) bool {
	switch strings.TrimSuffix(tok, "*") {
	case "AND", "OR", "NOT", "NEAR":
		return true
	}
	return false
}

func needsFTS5Quote(tok string) bool {
	for i, r := range tok {
		isAlnum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
		if isAlnum {
			continue
		}
		if r == '*' && i == len(tok)-1 && len(tok) > 1 {
			continue
		}
		return true
	}
	return false
}

// FlowStats holds live station-concourse health and flow metrics across all tickets (or a single project).
type FlowStats struct {
	Total           int
	InboxOpen       int
	Open            int
	Triaged         int
	InProgress      int
	NeedsInfo       int
	Resolved        int
	Closed          int
	Wontfix         int
	HighUrgent      int
	BugOpen         int
	WindowKey       string // "6h", "24h", or "7d"
	WindowLabel     string // human label, e.g. "6h", "24h", "7d"
	BucketUnit      string // "30m", "hr", or "day"
	CreatedInWindow int
	ClearedInWindow int
	BucketTimes     []time.Time // UTC start timestamp of each bucket (oldest -> now)
	CreatedBuckets  []int       // bucket counts over the selected window (oldest -> now, UTC)
	ClearedBuckets  []int       // cleared bucket counts over the selected window (oldest -> now, UTC)
	WaitingMost     []ProjectWaitStat
}

// NormalizeFlowWindow clamps a requested timeframe key to a supported window ("6h", "24h", "7d").
func NormalizeFlowWindow(w string) string {
	switch strings.ToLower(strings.TrimSpace(w)) {
	case "6h":
		return "6h"
	case "7d":
		return "7d"
	default:
		return "24h"
	}
}

// ProjectWaitStat summarizes how many open outgoing tickets a project is waiting on.
type ProjectWaitStat struct {
	Project     string
	OpenWaiting int
	TotalFiled  int
}

// FlowStats computes live flow and health metrics (pass project="" for global concourse view, window="" for default "24h").
func (idx *Index) FlowStats(project, window string) (FlowStats, error) {
	return idx.FlowStatsForProjects(project, nil, window)
}

// FlowStatsForProjects computes flow stats over only the allowed projects. A nil
// allowed slice means no restriction. An explicit project outside allowed yields
// empty stats, and the global view sums and ranks only allowed projects.
func (idx *Index) FlowStatsForProjects(project string, allowed []string, window string) (FlowStats, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	allow := allowSet(allowed)
	denied := project != "" && allow != nil && !allow[project]
	win := NormalizeFlowWindow(window)
	var numBuckets int
	var bucketDur time.Duration
	var bucketUnit string
	switch win {
	case "6h":
		numBuckets = 12
		bucketDur = 30 * time.Minute
		bucketUnit = "30m"
	case "7d":
		numBuckets = 7
		bucketDur = 24 * time.Hour
		bucketUnit = "day"
	default: // "24h"
		numBuckets = 24
		bucketDur = time.Hour
		bucketUnit = "hr"
	}

	fs := FlowStats{
		WindowKey:      win,
		WindowLabel:    win,
		BucketUnit:     bucketUnit,
		CreatedBuckets: make([]int, numBuckets),
		ClearedBuckets: make([]int, numBuckets),
	}
	var scopeSQL string
	var scopeArgs []any
	switch {
	case denied || (project == "" && allow != nil && len(allowed) == 0):
		scopeSQL = `0`
	case project != "":
		scopeSQL = `project = ?`
		scopeArgs = append(scopeArgs, project)
	default:
		// Global Concourse flow stats exclude external boards so third-party friction
		// never pollutes owned-project metrics or "Waiting on Other Lines".
		scopeSQL = `project NOT IN (SELECT p.slug FROM projects p WHERE p.type = ?)`
		scopeArgs = append(scopeArgs, model.BoardTypeExternal)
		if allow != nil {
			clause, args := inClause("project", allowed)
			scopeSQL += ` AND ` + clause
			scopeArgs = append(scopeArgs, args...)
		}
	}

	now := time.Now().UTC()
	var windowEnd time.Time
	if win == "7d" {
		todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		windowEnd = todayStart.Add(24 * time.Hour)
	} else {
		windowEnd = now.Truncate(bucketDur).Add(bucketDur)
	}
	windowStart := windowEnd.Add(-time.Duration(numBuckets) * bucketDur)
	fs.BucketTimes = make([]time.Time, numBuckets)
	for i := 0; i < numBuckets; i++ {
		fs.BucketTimes[i] = windowStart.Add(time.Duration(i) * bucketDur)
	}

	if denied || (project == "" && allow != nil && len(allowed) == 0) {
		// Nothing is readable: return zeroed stats without touching the aggregates.
		return fs, nil
	}
	// Status totals from a covering-index GROUP BY.
	// Status totals come from the cached (project, status) aggregate; scope is applied in
	// Go over the small per-project result (external boards excluded from the global view).
	externals := map[string]bool{}
	if project == "" {
		eRows, err := idx.db.Query(`SELECT slug FROM projects WHERE type = ?`, model.BoardTypeExternal)
		if err != nil {
			return fs, fmt.Errorf("flow stats externals: %w", err)
		}
		for eRows.Next() {
			var slug string
			if err := eRows.Scan(&slug); err == nil {
				externals[slug] = true
			}
		}
		_ = eRows.Close()
	}
	inScope := func(proj string) bool {
		if denied {
			return false
		}
		if allow != nil && !allow[proj] {
			return false
		}
		if project != "" {
			return proj == project
		}
		return !externals[proj]
	}
	counts, err := idx.statusCounts()
	if err != nil {
		return fs, fmt.Errorf("flow stats: %w", err)
	}
	for _, cr := range counts {
		if !inScope(cr.project) {
			continue
		}
		status, n := cr.status, cr.n
		fs.Total += n
		switch status {
		case "open":
			fs.Open += n
		case "triaged":
			fs.Triaged += n
		case "in_progress":
			fs.InProgress += n
		case "needs_info":
			fs.NeedsInfo += n
		case "resolved", "upstreamed":
			fs.Resolved += n
		case "closed":
			fs.Closed += n
		case "wontfix", "dismissed":
			fs.Wontfix += n
		}
	}

	// Inbox / high-urgent / bug tallies only touch active rows (status index).
	err = idx.db.QueryRow(`SELECT
			COALESCE(SUM(CASE WHEN project = ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN priority IN ('high','urgent') THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN kind = 'bug' THEN 1 ELSE 0 END), 0)
		FROM tickets INDEXED BY idx_tickets_active WHERE status IN ('open','triaged','in_progress','needs_info') AND kind != 'roadmap' AND `+scopeSQL,
		append([]any{model.InboxProject}, scopeArgs...)...).Scan(&fs.InboxOpen, &fs.HighUrgent, &fs.BugOpen)
	if err != nil {
		return fs, fmt.Errorf("flow stats active: %w", err)
	}

	// Window-bounded timestamp scans (created_at / updated_at are UTC RFC3339 text, so
	// lexical comparison matches chronological order).
	startStr := windowStart.Format(time.RFC3339)
	endStr := windowEnd.Format(time.RFC3339)
	bucketize := func(raw string, buckets []int, total *int) {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			return
		}
		u := t.UTC()
		if u.Before(windowStart) || !u.Before(windowEnd) {
			return
		}
		if b := int(u.Sub(windowStart) / bucketDur); b >= 0 && b < numBuckets {
			buckets[b]++
			*total++
		}
	}
	cRows, err := idx.db.Query(`SELECT created_at FROM tickets WHERE `+scopeSQL+` AND kind != 'roadmap' AND created_at >= ? AND created_at < ?`, append(append([]any{}, scopeArgs...), startStr, endStr)...)
	if err != nil {
		return fs, fmt.Errorf("flow stats created window: %w", err)
	}
	for cRows.Next() {
		var raw string
		if err := cRows.Scan(&raw); err == nil {
			bucketize(raw, fs.CreatedBuckets, &fs.CreatedInWindow)
		}
	}
	_ = cRows.Close()
	uRows, err := idx.db.Query(`SELECT updated_at FROM tickets WHERE `+scopeSQL+` AND kind != 'roadmap' AND status IN ('resolved','upstreamed','closed') AND updated_at >= ? AND updated_at < ?`, append(append([]any{}, scopeArgs...), startStr, endStr)...)
	if err != nil {
		return fs, fmt.Errorf("flow stats cleared window: %w", err)
	}
	for uRows.Next() {
		var raw string
		if err := uRows.Scan(&raw); err == nil {
			bucketize(raw, fs.ClearedBuckets, &fs.ClearedInWindow)
		}
	}
	_ = uRows.Close()

	// Cross-project "waiting on other lines" tallies: only project-reported tickets.
	waitByProj := make(map[string]*ProjectWaitStat)
	wCounts, err := idx.reporterCounts()
	if err != nil {
		return fs, fmt.Errorf("flow stats waiting: %w", err)
	}
	for _, cr := range wCounts {
		proj, reporter, status, n := cr.project, cr.reporter, cr.status, cr.n
		if !inScope(proj) {
			continue
		}
		active := status == "open" || status == "triaged" || status == "in_progress" || status == "needs_info"
		src := strings.TrimPrefix(reporter, "project:")
		if slash := strings.IndexByte(src, '/'); slash >= 0 {
			src = src[:slash]
		}
		if allow != nil && !allow[src] {
			continue
		}
		if src != "" && src != strings.ToLower(proj) {
			st := waitByProj[src]
			if st == nil {
				st = &ProjectWaitStat{Project: src}
				waitByProj[src] = st
			}
			st.TotalFiled += n
			if active {
				st.OpenWaiting += n
			}
		}
	}

	for _, st := range waitByProj {
		if st.OpenWaiting > 0 {
			fs.WaitingMost = append(fs.WaitingMost, *st)
		}
	}
	sort.Slice(fs.WaitingMost, func(i, j int) bool {
		if fs.WaitingMost[i].OpenWaiting != fs.WaitingMost[j].OpenWaiting {
			return fs.WaitingMost[i].OpenWaiting > fs.WaitingMost[j].OpenWaiting
		}
		return fs.WaitingMost[i].Project < fs.WaitingMost[j].Project
	})
	return fs, nil
}

// likeEscape escapes LIKE wildcards in v for use with ESCAPE '\'.
func likeEscape(v string) string {
	return strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(v)
}

// attentionTicketsQuery builds the candidate-ticket query for ListAttention. Kept separate so
// tests can EXPLAIN the exact SQL that runs.
func attentionTicketsQuery(projs []string, topicsByProject map[string][]string, includeResolved bool) (string, []any) {
	q := `
		SELECT id, slug, aliases_json, project, kind, title, body, status, priority, proposed_priority, severity, proposed_severity,
		       labels_json, topics_json, targets_json, excluded_targets_json, follow_up_of, duplicate_of, draft, survey_pinged_at, target_pinged_at_json,
		       depends_on_json, dependency_declarations_json, reporter, watchers_json, acked_by_json, seen_comments_json, context_json, external_ref_json,
		       provenance, trust, sensitivity, source_ref, lifecycle_state, request_json, watcher_rules_json, terminal_changed_at,
		       created_at, updated_at, human_rank
		FROM tickets`
	var qargs []any
	if !includeResolved {
		// Active tickets are narrowed in SQL to those that can possibly relate to a
		// requested duty project (the same relations evaluateTicketAttention checks), so a
		// large active corpus is not hydrated and evaluated wholesale. Resolved tickets
		// qualify only through unresolved targeted comments (partial index).
		var rel, termRel []string
		var termArgs []any
		for _, p := range projs {
			like := "%" + likeEscape(p) + "%"
			// Terminal rows qualify for watched_closed only through filer/watcher relations.
			termRel = append(termRel, `LOWER(reporter) LIKE ? ESCAPE '\'`, `LOWER(watchers_json) LIKE ? ESCAPE '\'`)
			termArgs = append(termArgs, like, like)
			rel = append(rel,
				`LOWER(project) = ?`,
				`LOWER(reporter) LIKE ? ESCAPE '\'`,
				`LOWER(targets_json) LIKE ? ESCAPE '\'`,
				`LOWER(watchers_json) LIKE ? ESCAPE '\'`,
				`LOWER(title) LIKE ? ESCAPE '\'`,
				`LOWER(body) LIKE ? ESCAPE '\'`,
				`id IN (SELECT ticket_id FROM comments WHERE LOWER(TRIM(author)) >= ? AND LOWER(TRIM(author)) < ?)`)
			qargs = append(qargs, p, like, like, like,
				"%@"+likeEscape(p)+"%", "%@"+likeEscape(p)+"%",
				"project:"+p, "project:"+p+"\U0010ffff")
			if len(topicsByProject[p]) > 0 {
				rel = append(rel, `(topics_json != '[]' AND topics_json != '' AND topics_json != 'null')`)
			}
		}
		// Join against a materialized candidate-id set rather than `id IN (...)`, which SQLite
		// plans as a full primary-key scan of tickets; the join fetches ticket rows by seek.
		q = strings.Replace(q, "FROM tickets", `FROM (
		          SELECT id AS cid FROM tickets INDEXED BY idx_tickets_attention_cand WHERE status IN ('open','triaged','in_progress','needs_info') AND (`+strings.Join(rel, " OR ")+`)
		          UNION
		          SELECT id FROM tickets INDEXED BY idx_tickets_terminal_changed WHERE terminal_changed_at != '' AND status IN ('resolved','closed','wontfix','upstreamed','dismissed') AND (`+strings.Join(termRel, " OR ")+`)
		          UNION
		          SELECT ticket_id FROM comments WHERE resolved = 0 AND to_json != '[]' AND to_json != ''
		      ) cand CROSS JOIN tickets ON tickets.id = cand.cid`, 1)
		qargs = append(qargs, termArgs...)
	}
	return q, qargs
}

// ListAttention computes the persistent project-keyed attention queue for forProjects.
// Every item is derived purely from canonical ticket & comment data so reindex is lossless.
func (idx *Index) ListAttention(forProjects []string, includeResolved bool) ([]model.AttentionItem, error) {
	return idx.ListAttentionWithBlockerFilter(forProjects, includeResolved, nil)
}

// SubscribedTopics returns the deduplicated union of topics subscribed by the given projects.
func (idx *Index) SubscribedTopics(projects []string) ([]string, error) {
	if len(projects) == 0 {
		return nil, nil
	}
	want := make(map[string]bool, len(projects))
	for _, p := range projects {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			want[p] = true
		}
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	rows, err := idx.db.Query(`SELECT slug, topics_json FROM projects`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	seen := make(map[string]bool)
	var out []string
	for rows.Next() {
		var slug, tj string
		if err := rows.Scan(&slug, &tj); err != nil {
			return nil, err
		}
		if !want[strings.ToLower(slug)] || tj == "" || tj == "[]" || tj == "null" {
			continue
		}
		var ts []string
		if json.Unmarshal([]byte(tj), &ts) == nil {
			for _, t := range ts {
				if !seen[t] {
					seen[t] = true
					out = append(out, t)
				}
			}
		}
	}
	return out, rows.Err()
}

func isTerminalAttentionStatus(status string) bool {
	switch status {
	case "resolved", "closed", "wontfix", "upstreamed", "dismissed":
		return true
	default:
		return false
	}
}

type blockerStatus struct {
	Status    string
	UpdatedAt time.Time
}

func isExcludedTarget(excluded []string, p string) bool {
	for _, ex := range excluded {
		if strings.EqualFold(strings.TrimSpace(ex), p) {
			return true
		}
	}
	return false
}

func effectiveSurveyPingAt(t model.Ticket, target string) time.Time {
	pingAt := t.CreatedAt
	if t.SurveyPingedAt != nil && t.SurveyPingedAt.After(pingAt) {
		pingAt = *t.SurveyPingedAt
	}
	if tp, ok := t.TargetPingedAt[target]; ok && tp.After(pingAt) {
		pingAt = tp
	} else {
		for k, v := range t.TargetPingedAt {
			if strings.EqualFold(strings.TrimSpace(k), target) && v.After(pingAt) {
				pingAt = v
			}
		}
	}
	return pingAt
}

// unseenByProject reports whether comment c is unseen by project p. A revision-bound project
// (one with a seen_comments entry) sees a comment as unseen exactly when its number is above that
// entry, whatever its timestamp; otherwise the watermark's time test applies as before.
func unseenByProject(c model.Comment, watermark time.Time, t model.Ticket, p string) bool {
	if seenN, ok := t.SeenComments[p]; ok {
		if n, err := strconv.Atoi(strings.TrimPrefix(c.ID, "c")); err == nil && strings.HasPrefix(c.ID, "c") {
			return n > seenN
		}
	}
	return c.CreatedAt.After(watermark)
}

func evaluateTicketAttention(t model.Ticket, boardType string, comments []model.Comment, p string, subscribedTopics []string, blockerInfo map[string]blockerStatus, includeResolved bool) (model.AttentionItem, bool) {
	if t.Draft || t.IsQuarantined() {
		return model.AttentionItem{}, false
	}
	reporterProj := model.CanonicalProject(t.Reporter)

	// Compute P's watermark: max of (ticket creation if P filed it, P's own comments, P's ack).
	var watermark time.Time
	var ackTime time.Time
	if reporterProj == p {
		watermark = t.CreatedAt
	}
	topicMatched := len(subscribedTopics) > 0 && slicesIntersects(t.Topics, subscribedTopics)
	participated := t.Project == p || reporterProj == p || topicMatched
	watching := false
	watcherProjs := make(map[string]bool)
	for _, w := range t.Watchers {
		wp := model.CanonicalProject(w)
		if wp != "" {
			watcherProjs[wp] = true
		}
		if wp == p || strings.EqualFold(strings.TrimSpace(w), p) {
			participated = true
			watching = true
		}
	}

	byID := make(map[string]model.Comment, len(comments))
	for _, c := range comments {
		byID[c.ID] = c
		if model.CanonicalProject(c.Author) == p {
			participated = true
			at := c.CreatedAt
			if _, bound := t.SeenComments[p]; bound && !c.SeenThrough.IsZero() {
				at = c.SeenThrough
			}
			if at.After(watermark) {
				watermark = at
			}
		}
	}
	if rawAck, ok := t.AckedBy[p]; ok && rawAck != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, rawAck); err == nil {
			ackTime = parsed
			if parsed.After(watermark) {
				watermark = parsed
			}
		}
	}

	makeItem := func(reason string, latestCID, latestActor string, since time.Time) model.AttentionItem {
		return model.AttentionItem{
			ForProject:      p,
			Reason:          reason,
			TicketID:        t.ID,
			DisplayID:       t.DisplayID(),
			Project:         t.Project,
			Status:          t.Status,
			Kind:            t.Kind,
			Priority:        t.Priority,
			Severity:        t.Severity,
			Title:           t.Title,
			LatestCommentID: latestCID,
			LatestActor:     latestActor,
			WaitingSince:    since,
			UpdatedAt:       t.UpdatedAt,
			Provenance:      t.Provenance,
			Trust:           t.EffectiveTrust(),
			Sensitivity:     t.EffectiveSensitivity(),
			SourceRef:       t.SourceRef,
			LifecycleState:  t.LifecycleState,
		}
	}

	// 1. Explicitly targeted comment (--to or inline @project) after P's watermark.
	var latestTargeted *model.Comment
	for i := range comments {
		c := &comments[i]
		if c.Resolved || !unseenByProject(*c, watermark, t, p) {
			continue
		}
		if model.CanonicalProject(c.Author) == p {
			continue
		}
		for _, target := range c.To {
			if strings.EqualFold(target, p) || model.CanonicalProject(target) == p {
				latestTargeted = c
				break
			}
		}
	}
	if latestTargeted != nil {
		return makeItem("targeted_comment", latestTargeted.ID, latestTargeted.Author, latestTargeted.CreatedAt), true
	}

	// Watched terminal closure for the filer or an existing watcher, evaluated before the terminal early return.
	if item, ok := watchedClosedAttention(t, boardType, p, reporterProj == p || watching, watermark); ok {
		return item, true
	}

	// For paused or terminal tickets (resolved/closed/wontfix/etc.), only explicit unanswered
	// @project / --to mentions surface unless includeResolved is explicitly requested for terminal tickets.
	if t.Status == "paused" || (!includeResolved && isTerminalAttentionStatus(t.Status)) {
		return model.AttentionItem{}, false
	}

	// 2. Incoming untriaged open ticket on P's own board (unless acked at/after UpdatedAt,
	// or P created a targeted survey on its own board).
	if t.Project == p && t.Status == "open" && !(len(t.Targets) > 0 && reporterProj == p) {
		if ackTime.IsZero() || t.UpdatedAt.After(ackTime) {
			latestCID, latestActor, since := "", t.Reporter, t.CreatedAt
			if len(comments) > 0 {
				last := comments[len(comments)-1]
				latestCID = last.ID
				latestActor = last.Author
				since = last.CreatedAt
			}
			return makeItem("incoming_open", latestCID, latestActor, since), true
		}
	}

	// 2a. Targeted survey request awaiting P's response or ack.
	if len(t.Targets) > 0 && slices.Contains(t.Targets, p) && !isExcludedTarget(t.ExcludedTargets, p) && reporterProj != p {
		effectivePingAt := effectiveSurveyPingAt(t, p)
		if effectivePingAt.After(watermark) {
			return makeItem("survey_requested", "", t.Reporter, effectivePingAt), true
		}
	}

	// 2b. Unacknowledged new cross-project ticket tagging @P in title/body or explicitly watching P.
	if t.Project != p && reporterProj != p && t.CreatedAt.After(watermark) {
		for _, m := range model.ExtractProjectMentions(t.Title + "\n" + t.Body) {
			if m == p {
				return makeItem("targeted_ticket", "", t.Reporter, t.CreatedAt), true
			}
		}
		for _, w := range t.Watchers {
			if wp := model.CanonicalProject(w); wp == p || strings.EqualFold(strings.TrimSpace(w), p) {
				return makeItem("watched_new_ticket", "", t.Reporter, t.CreatedAt), true
			}
		}
		if topicMatched {
			return makeItem("topic_ticket", "", t.Reporter, t.CreatedAt), true
		}
	}

	// 2c. Upstream dependency resolved on a non-terminal ticket owned by P.
	if t.Project == p && len(t.DependsOn) > 0 && !isTerminalAttentionStatus(t.Status) {
		allResolved := true
		var latestResolved time.Time
		anyResolvedAfterWatermark := false
		for _, depID := range t.DependsOn {
			bs, ok := blockerInfo[depID]
			if !ok || !isTerminalAttentionStatus(bs.Status) {
				allResolved = false
				continue
			}
			if bs.UpdatedAt.After(latestResolved) {
				latestResolved = bs.UpdatedAt
			}
			if bs.UpdatedAt.After(watermark) {
				anyResolvedAfterWatermark = true
			}
		}
		if anyResolvedAfterWatermark {
			reason := "dependency_resolved"
			if allResolved {
				reason = "all_dependencies_resolved"
			}
			return makeItem(reason, "", "", latestResolved), true
		}
	}

	// 3. needs_info waiting on the original reporter project P.
	if t.Status == "needs_info" && reporterProj == p && t.UpdatedAt.After(watermark) {
		latestCID, latestActor, since := "", "", t.UpdatedAt
		if len(comments) > 0 {
			last := comments[len(comments)-1]
			if model.CanonicalProject(last.Author) != p {
				latestCID = last.ID
				latestActor = last.Author
				since = last.CreatedAt
			}
		}
		return makeItem("needs_info_waiting", latestCID, latestActor, since), true
	}

	// 4. Unanswered reply in a conversation P participates in or watches.
	// On targeted surveys, other respondents' answers must not cross-wake P.
	// On broadcast discussion threads (>=4 distinct project watchers) or threads P explicitly
	// unwatched (not in Watchers and not board owner/reporter), ignore unrelated top-level peer
	// replies — only direct threaded replies to P's comment (or explicit --to/@P in step 1) wake P.
	isSurveyTarget := len(t.Targets) > 0 && slices.Contains(t.Targets, p) && t.Project != p && reporterProj != p
	isBroadcastOrUnwatched := t.Project != p && reporterProj != p && (len(watcherProjs) >= 4 || !watching)
	if participated && !isSurveyTarget {
		var latestReply *model.Comment
		for i := range comments {
			c := &comments[i]
			if c.Resolved || !unseenByProject(*c, watermark, t, p) {
				continue
			}
			if model.CanonicalProject(c.Author) == p {
				continue
			}
			// If the comment explicitly targets other projects (and not P), don't ping P.
			if len(c.To) > 0 {
				continue
			}
			if isBroadcastOrUnwatched {
				if c.ParentID == "" {
					continue
				}
				parent, ok := byID[c.ParentID]
				if !ok || model.CanonicalProject(parent.Author) != p {
					continue
				}
			} else if c.ParentID != "" {
				// Derive interest from threading when parent_id is set (OQ-3).
				parent, ok := byID[c.ParentID]
				if ok {
					parentProj := model.CanonicalProject(parent.Author)
					if parentProj != p && t.Project != p {
						continue
					}
				}
			}
			latestReply = c
		}
		if latestReply != nil {
			return makeItem("unanswered_reply", latestReply.ID, latestReply.Author, latestReply.CreatedAt), true
		}
	}

	return model.AttentionItem{}, false
}

// ExternalSummary returns total external source count and open/total ticket counts across external boards.
func (idx *Index) ExternalSummary() (model.ExternalSummary, error) {
	return idx.ExternalSummaryForProjects(nil)
}

// ExternalSummaryForProjects counts only the allowed external boards and their
// tickets. The inbox counts only when it is allowed. A nil slice means no restriction.
func (idx *Index) ExternalSummaryForProjects(allowed []string) (model.ExternalSummary, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	allow := allowSet(allowed)
	var sum model.ExternalSummary
	extClause, extArgs := projectFilter("p.slug", allow, allowed)
	if err := idx.db.QueryRow(`SELECT COUNT(*) FROM projects p WHERE p.type = ? AND `+extClause, append([]any{model.BoardTypeExternal}, extArgs...)...).Scan(&sum.SourceCount); err != nil {
		return sum, err
	}
	var inboxOpen, inboxTotal int
	if allow == nil || allow[model.InboxProject] {
		if err := idx.db.QueryRow(`
		SELECT
			COALESCE(SUM(CASE WHEN status NOT IN ('upstreamed', 'resolved', 'dismissed', 'closed', 'wontfix') THEN 1 ELSE 0 END), 0),
			COUNT(*)
		FROM tickets
		WHERE project = ?`, model.InboxProject).Scan(&inboxOpen, &inboxTotal); err != nil {
			return sum, err
		}
	}
	if inboxTotal > 0 {
		sum.SourceCount++
	}
	if sum.SourceCount == 0 {
		return sum, nil
	}
	var extOpen, extTotal int
	err := idx.db.QueryRow(`
		SELECT
			COALESCE(SUM(CASE WHEN t.status NOT IN ('upstreamed', 'resolved', 'dismissed', 'closed', 'wontfix') THEN 1 ELSE 0 END), 0),
			COUNT(*)
		FROM tickets t
		JOIN projects p ON p.slug = t.project
		WHERE p.type = ? AND `+extClause, append([]any{model.BoardTypeExternal}, extArgs...)...).Scan(&extOpen, &extTotal)
	sum.OpenCount = extOpen + inboxOpen
	sum.TotalCount = extTotal + inboxTotal
	return sum, err
}

// ListCommentsForTickets batch-loads chronological comments for the given ticket IDs.
func (idx *Index) ListCommentsForTickets(ticketIDs []string) (map[string][]model.Comment, error) {
	out := make(map[string][]model.Comment)
	if len(ticketIDs) == 0 {
		return out, nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	placeholders := make([]string, len(ticketIDs))
	args := make([]any, len(ticketIDs))
	for i, id := range ticketIDs {
		placeholders[i] = "?"
		args[i] = id
	}
	query := fmt.Sprintf(`
		SELECT id, ticket_id, parent_id, author, to_json, body, resolved, resolved_by, resolved_at, created_at,
		       visibility, external_state, external_id, external_url, approved_by,
		       provenance, trust, sensitivity, source_ref, lifecycle_state, edit_history_json, close_issue, response_json, seen_through, revision
		FROM comments
		WHERE ticket_id IN (%s)
		ORDER BY created_at ASC, id ASC`, strings.Join(placeholders, ","))
	rows, err := idx.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	comments, err := scanComments(rows)
	if err != nil {
		return nil, err
	}
	for _, c := range comments {
		out[c.TicketID] = append(out[c.TicketID], c)
	}
	return out, nil
}

// ListOutboxComments returns public comments in pending_approval or failed state ordered oldest-first.
// When scopeProject is non-empty, results are restricted to tickets in that project.
func (idx *Index) ListOutboxComments(scopeProject string) ([]model.Comment, error) {
	return idx.ListOutboxCommentsForProjects(scopeProject, nil)
}

// ListOutboxCommentsForProjects is ListOutboxComments restricted to tickets in
// allowed projects before any ordering. A nil allowed slice means no restriction.
func (idx *Index) ListOutboxCommentsForProjects(scopeProject string, allowed []string) ([]model.Comment, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	query := `
		SELECT c.id, c.ticket_id, c.parent_id, c.author, c.to_json, c.body,
		       c.resolved, c.resolved_by, c.resolved_at, c.created_at,
		       c.visibility, c.external_state, c.external_id, c.external_url, c.approved_by,
		       c.provenance, c.trust, c.sensitivity, c.source_ref, c.lifecycle_state, c.edit_history_json, c.close_issue, c.response_json, c.seen_through, c.revision
		FROM comments c
		JOIN tickets t ON t.id = c.ticket_id
		WHERE c.visibility = ? AND c.external_state IN (?, ?)`
	args := []any{
		model.VisibilityPublic,
		model.ExternalStatePendingApproval,
		model.ExternalStateFailed,
	}
	if scopeProject != "" {
		query += ` AND t.project = ?`
		args = append(args, scopeProject)
	}
	if allowed != nil {
		clause, cargs := inClause("t.project", allowed)
		query += ` AND ` + clause
		args = append(args, cargs...)
	}
	query += ` ORDER BY c.created_at ASC, c.ticket_id ASC, c.id ASC`

	rows, err := idx.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	return scanComments(rows)
}

// ActiveSurveyCount returns the number of active targeted surveys on managed boards.
func (idx *Index) ActiveSurveyCount() (int, error) {
	return idx.ActiveSurveyCountForProjects(nil)
}

// ActiveSurveyCountForProjects counts active surveys whose ticket project is allowed.
// A nil allowed slice means no restriction.
func (idx *Index) ActiveSurveyCountForProjects(allowed []string) (int, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	clause, cargs := projectFilter("t.project", allowSet(allowed), allowed)
	var count int
	err := idx.db.QueryRow(`
		SELECT COUNT(*)
		FROM tickets t
		WHERE t.targets_json != '[]' AND t.targets_json != ''
		  AND t.status IN ('open', 'triaged', 'in_progress', 'needs_info')
		  AND t.draft = 0
		  AND COALESCE((SELECT p.type FROM projects p WHERE p.slug = t.project), 'managed') != ?
		  AND `+clause,
		append([]any{model.BoardTypeExternal}, cargs...)...,
	).Scan(&count)
	return count, err
}

// ListSurveys returns targeted survey tickets (len(Targets) > 0) optionally filtered by status.
func (idx *Index) ListSurveys(statuses []string, limit int) ([]model.Ticket, error) {
	return idx.ListSurveysForProjects(statuses, nil, limit)
}

// ListSurveysForProjects returns surveys whose project is allowed. The project
// filter is applied in SQL before LIMIT so hidden rows never take up a slot.
// A nil allowed slice means no restriction.
func (idx *Index) ListSurveysForProjects(statuses []string, allowed []string, limit int) ([]model.Ticket, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var where []string
	var args []any
	where = append(where, `t.targets_json != '[]' AND t.targets_json != ''`)
	where = append(where, `COALESCE((SELECT p.type FROM projects p WHERE p.slug = t.project), 'managed') != ?`)
	args = append(args, model.BoardTypeExternal)
	if allowed != nil {
		clause, cargs := inClause("t.project", allowed)
		where = append(where, clause)
		args = append(args, cargs...)
	}
	if len(statuses) > 0 {
		ph := make([]string, len(statuses))
		for i, st := range statuses {
			ph[i] = "?"
			args = append(args, st)
		}
		where = append(where, "t.status IN ("+strings.Join(ph, ",")+")")
	}
	if limit <= 0 {
		limit = 200
	}
	args = append(args, limit)
	query := fmt.Sprintf(`
		SELECT t.id, t.slug, t.aliases_json, t.project, t.kind, t.title, t.body, t.status, t.priority, t.proposed_priority, t.severity, t.proposed_severity,
		       t.labels_json, t.topics_json, t.targets_json, t.excluded_targets_json, t.follow_up_of, t.duplicate_of, t.draft, t.survey_pinged_at, t.target_pinged_at_json,
		       t.depends_on_json, t.dependency_declarations_json, t.reporter, t.watchers_json, t.acked_by_json, t.seen_comments_json, t.context_json, t.external_ref_json,
		       t.provenance, t.trust, t.sensitivity, t.source_ref, t.lifecycle_state, t.request_json, t.watcher_rules_json, t.terminal_changed_at,
		       t.created_at, t.updated_at, t.human_rank
		FROM tickets t INDEXED BY idx_tickets_surveys
		WHERE %s
		ORDER BY t.updated_at DESC, t.id DESC
		LIMIT ?`, strings.Join(where, " AND "))

	rows, err := idx.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []model.Ticket
	for rows.Next() {
		tk, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		if len(tk.Targets) > 0 {
			out = append(out, tk)
		}
	}
	return out, rows.Err()
}

// ListSurveyFollowups returns tickets whose context.survey references surveyID (or any of its aliases).
func (idx *Index) ListSurveyFollowups(surveyID string) ([]model.Ticket, error) {
	return idx.ListSurveyFollowupsForProjects(surveyID, nil)
}

// ListSurveyFollowupsForProjects returns followups in allowed projects only. A
// nil allowed slice means no restriction.
func (idx *Index) ListSurveyFollowupsForProjects(surveyID string, allowed []string) ([]model.Ticket, error) {
	surveyID = strings.TrimSpace(surveyID)
	if surveyID == "" {
		return nil, nil
	}
	matchIDs := make(map[string]bool)
	if canonical, _, _, err := model.ParseTicketID(surveyID); err == nil {
		matchIDs[canonical] = true
	} else {
		matchIDs[strings.ToUpper(surveyID)] = true
	}
	if surveyTk, _, err := idx.GetTicket(surveyID); err == nil {
		matchIDs[strings.ToUpper(surveyTk.ID)] = true
		for _, a := range surveyTk.Aliases {
			if canonical, _, _, perr := model.ParseTicketID(a); perr == nil {
				matchIDs[canonical] = true
			} else {
				matchIDs[strings.ToUpper(strings.TrimSpace(a))] = true
			}
		}
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	rows, err := idx.db.Query(`
		SELECT t.id, t.slug, t.aliases_json, t.project, t.kind, t.title, t.body, t.status, t.priority, t.proposed_priority, t.severity, t.proposed_severity,
		       t.labels_json, t.topics_json, t.targets_json, t.excluded_targets_json, t.follow_up_of, t.duplicate_of, t.draft, t.survey_pinged_at, t.target_pinged_at_json,
		       t.depends_on_json, t.dependency_declarations_json, t.reporter, t.watchers_json, t.acked_by_json, t.seen_comments_json, t.context_json, t.external_ref_json,
		       t.provenance, t.trust, t.sensitivity, t.source_ref, t.lifecycle_state, t.request_json, t.watcher_rules_json, t.terminal_changed_at,
		       t.created_at, t.updated_at, t.human_rank
		FROM tickets t
		WHERE json_extract(t.context_json, '$.survey') IS NOT NULL
		  AND json_extract(t.context_json, '$.survey') != ''
		ORDER BY t.created_at DESC, t.id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	allow := allowSet(allowed)
	var out []model.Ticket
	for rows.Next() {
		tk, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		if matchIDs[strings.ToUpper(tk.ID)] {
			continue
		}
		if allow != nil && !allow[tk.Project] {
			continue
		}
		ref := strings.TrimSpace(tk.Context["survey"])
		if ref == "" {
			continue
		}
		refKey := strings.ToUpper(ref)
		if canonical, _, _, err := model.ParseTicketID(ref); err == nil {
			refKey = canonical
		}
		if matchIDs[refKey] {
			out = append(out, tk)
		}
	}
	return out, rows.Err()
}

// DependencySummaries returns the resolved DependencyRef slices for a ticket's
// upstream blockers (dependsOn) and downstream dependents (blocks).
func (idx *Index) DependencySummaries(ticketID string) (dependsOn []model.DependencyRef, blocks []model.DependencyRef, err error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	depRows, err := idx.db.Query(`
		SELECT t.id, t.slug, t.project, t.status, t.title
		FROM ticket_dependencies d
		JOIN tickets t ON t.id = d.depends_on_id
		WHERE d.ticket_id = ?
		ORDER BY t.id ASC`, ticketID)
	if err != nil {
		return nil, nil, err
	}
	for depRows.Next() {
		var id, slug, proj, status, title string
		if err := depRows.Scan(&id, &slug, &proj, &status, &title); err != nil {
			_ = depRows.Close()
			return nil, nil, err
		}
		disp := id
		if slug != "" {
			disp = id + "-" + slug
		}
		dependsOn = append(dependsOn, model.DependencyRef{
			ID:        id,
			DisplayID: disp,
			Project:   proj,
			Status:    status,
			Title:     title,
		})
	}
	if err := depRows.Err(); err != nil {
		_ = depRows.Close()
		return nil, nil, err
	}
	_ = depRows.Close()

	blkRows, err := idx.db.Query(`
		SELECT t.id, t.slug, t.project, t.status, t.title
		FROM ticket_dependencies d
		JOIN tickets t ON t.id = d.ticket_id
		WHERE d.depends_on_id = ?
		ORDER BY t.id ASC`, ticketID)
	if err != nil {
		return nil, nil, err
	}
	for blkRows.Next() {
		var id, slug, proj, status, title string
		if err := blkRows.Scan(&id, &slug, &proj, &status, &title); err != nil {
			_ = blkRows.Close()
			return nil, nil, err
		}
		disp := id
		if slug != "" {
			disp = id + "-" + slug
		}
		blocks = append(blocks, model.DependencyRef{
			ID:        id,
			DisplayID: disp,
			Project:   proj,
			Status:    status,
			Title:     title,
		})
	}
	if err := blkRows.Err(); err != nil {
		_ = blkRows.Close()
		return nil, nil, err
	}
	_ = blkRows.Close()
	return dependsOn, blocks, nil
}

// DependentTickets returns all tickets that declare depends_on containing blockerID.
func (idx *Index) DependentTickets(blockerID string) ([]model.Ticket, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	rows, err := idx.db.Query(`
		SELECT t.id, t.slug, t.aliases_json, t.project, t.kind, t.title, t.body, t.status, t.priority, t.proposed_priority, t.severity, t.proposed_severity,
		       t.labels_json, t.topics_json, t.targets_json, t.excluded_targets_json, t.follow_up_of, t.duplicate_of, t.draft, t.survey_pinged_at, t.target_pinged_at_json,
		       t.depends_on_json, t.dependency_declarations_json, t.reporter, t.watchers_json, t.acked_by_json, t.seen_comments_json, t.context_json, t.external_ref_json,
		       t.provenance, t.trust, t.sensitivity, t.source_ref, t.lifecycle_state, t.request_json, t.watcher_rules_json, t.terminal_changed_at,
		       t.created_at, t.updated_at, t.human_rank
		FROM ticket_dependencies d
		JOIN tickets t ON t.id = d.ticket_id
		WHERE d.depends_on_id = ?
		ORDER BY t.id ASC`, blockerID)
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
		out = append(out, t)
	}
	return out, rows.Err()
}

// AppendEvent appends a standalone event (e.g. a dependency unblock notification) to the SQLite event log.
func (idx *Index) AppendEvent(ev model.Event) (model.Event, error) {
	idx.eventMu.Lock()
	defer idx.eventMu.Unlock()
	ev, err := idx.appendEvent(ev)
	if err == nil {
		idx.publish(ev)
	}
	return ev, err
}

func (idx *Index) appendEvent(ev model.Event) (model.Event, error) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return model.Event{}, err
	}
	defer func() { _ = tx.Rollback() }()

	ev.Epoch = idx.epoch
	ev, err = appendEventTx(tx, ev)
	if err != nil {
		return model.Event{}, err
	}
	if err := deleteDeferralsForEventTx(tx, ev); err != nil {
		return model.Event{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.Event{}, err
	}
	idx.maybeCheckpointLocked()
	return ev, nil
}

func payloadString(payload map[string]any, key string) string {
	if len(payload) == 0 {
		return ""
	}
	v, ok := payload[key]
	if !ok || v == nil {
		return ""
	}
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func payloadStringSlice(payload map[string]any, key string) []string {
	if len(payload) == 0 {
		return nil
	}
	v, ok := payload[key]
	if !ok || v == nil {
		return nil
	}
	switch xs := v.(type) {
	case []string:
		return xs
	case []any:
		out := make([]string, 0, len(xs))
		for _, item := range xs {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func distinctWatcherProjects(watchers []string) int {
	if len(watchers) == 0 {
		return 0
	}
	seen := make(map[string]bool, len(watchers))
	for _, w := range watchers {
		if wp := model.CanonicalProject(w); wp != "" {
			seen[wp] = true
		} else if norm := strings.ToLower(strings.TrimSpace(w)); norm != "" {
			seen[norm] = true
		}
	}
	return len(seen)
}

func projectsMatchAnyTarget(forProjects, targets []string) bool {
	if len(forProjects) == 0 || len(targets) == 0 {
		return false
	}
	for _, tgt := range targets {
		if tp := model.CanonicalProject(tgt); tp != "" && slices.Contains(forProjects, tp) {
			return true
		}
		if slices.Contains(forProjects, strings.ToLower(strings.TrimSpace(tgt))) {
			return true
		}
	}
	return false
}

// UpsertPRAction inserts or updates a PRAction row in SQLite.
func (idx *Index) UpsertPRAction(a model.PRAction) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := upsertPRActionTx(tx, a); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	idx.maybeCheckpointLocked()
	return nil
}

// RebuildPRActions replaces all pr_actions rows from canonical YAML records.
func (idx *Index) RebuildPRActions(actions []model.PRAction) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM pr_actions`); err != nil {
		return fmt.Errorf("clear pr_actions: %w", err)
	}
	for _, a := range actions {
		if err := upsertPRActionTx(tx, a); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	_ = idx.checkpointWALLocked()
	return nil
}

func upsertPRActionTx(tx *sql.Tx, a model.PRAction) error {
	_, err := tx.Exec(`
		INSERT INTO pr_actions (
			id, ticket_id, type, head_sha, status, review_event, merge_method,
			body, repo, base_branch, head_branch, title, created_by, approved_by,
			error, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			ticket_id = excluded.ticket_id,
			type = excluded.type,
			head_sha = excluded.head_sha,
			status = excluded.status,
			review_event = excluded.review_event,
			merge_method = excluded.merge_method,
			body = excluded.body,
			repo = excluded.repo,
			base_branch = excluded.base_branch,
			head_branch = excluded.head_branch,
			title = excluded.title,
			created_by = excluded.created_by,
			approved_by = excluded.approved_by,
			error = excluded.error,
			created_at = excluded.created_at,
			updated_at = excluded.updated_at
	`,
		strings.ToUpper(strings.TrimSpace(a.ID)),
		a.TicketID,
		a.Type,
		a.HeadSHA,
		a.Status,
		a.ReviewEvent,
		a.MergeMethod,
		a.Body,
		a.Repo,
		a.BaseBranch,
		a.HeadBranch,
		a.Title,
		a.CreatedBy,
		a.ApprovedBy,
		a.Error,
		a.CreatedAt.UTC().Format(time.RFC3339Nano),
		a.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("upsert pr_action %s: %w", a.ID, err)
	}
	return nil
}

// GetPRAction returns a single PRAction from the index by ID.
func (idx *Index) GetPRAction(id string) (model.PRAction, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	norm := strings.ToUpper(strings.TrimSpace(id))
	row := idx.db.QueryRow(`
		SELECT id, ticket_id, type, head_sha, status, review_event, merge_method,
		       body, repo, base_branch, head_branch, title, created_by, approved_by,
		       error, created_at, updated_at
		FROM pr_actions
		WHERE id = ?
	`, norm)
	var a model.PRAction
	var createdStr, updatedStr string
	if err := row.Scan(
		&a.ID, &a.TicketID, &a.Type, &a.HeadSHA, &a.Status, &a.ReviewEvent, &a.MergeMethod,
		&a.Body, &a.Repo, &a.BaseBranch, &a.HeadBranch, &a.Title, &a.CreatedBy, &a.ApprovedBy,
		&a.Error, &createdStr, &updatedStr,
	); err != nil {
		return model.PRAction{}, err
	}
	a.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	a.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
	return a, nil
}

// ListPRActions returns indexed PRActions, optionally filtered by ticketID and/or status.
func (idx *Index) ListPRActions(ticketID, status string) ([]model.PRAction, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	var where []string
	var args []any
	if tid := strings.TrimSpace(ticketID); tid != "" {
		where = append(where, "LOWER(ticket_id) = LOWER(?)")
		args = append(args, tid)
	}
	if st := strings.TrimSpace(status); st != "" {
		where = append(where, "LOWER(status) = LOWER(?)")
		args = append(args, st)
	}
	q := `
		SELECT id, ticket_id, type, head_sha, status, review_event, merge_method,
		       body, repo, base_branch, head_branch, title, created_by, approved_by,
		       error, created_at, updated_at
		FROM pr_actions`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY created_at ASC, id ASC"

	rows, err := idx.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []model.PRAction
	for rows.Next() {
		var a model.PRAction
		var createdStr, updatedStr string
		if err := rows.Scan(
			&a.ID, &a.TicketID, &a.Type, &a.HeadSHA, &a.Status, &a.ReviewEvent, &a.MergeMethod,
			&a.Body, &a.Repo, &a.BaseBranch, &a.HeadBranch, &a.Title, &a.CreatedBy, &a.ApprovedBy,
			&a.Error, &createdStr, &updatedStr,
		); err != nil {
			return nil, err
		}
		a.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
		a.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetSnapshotHash returns the last recorded content_hash and synced_at for a project's
// snapshot kind ("roadmap" or "docs"), or ("", zero, nil) if none is recorded.
func (idx *Index) GetSnapshotHash(project, kind string) (string, time.Time, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var hash, ts string
	err := idx.db.QueryRow(`SELECT content_hash, synced_at FROM snapshot_state WHERE project = ? AND kind = ?`, project, kind).Scan(&hash, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	var parsed time.Time
	if ts != "" {
		parsed, _ = time.Parse(time.RFC3339, ts)
	}
	return hash, parsed, nil
}

// UpsertRoadmapSnapshot replaces the indexed roadmap entries for snap.Project and
// records the snapshot content_hash in snapshot_state.
func (idx *Index) UpsertRoadmapSnapshot(snap model.RoadmapSnapshot) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM roadmap_entries WHERE project = ?`, snap.Project); err != nil {
		return err
	}

	defaultSynced := ""
	if !snap.SyncedAt.IsZero() {
		defaultSynced = snap.SyncedAt.UTC().Format(time.RFC3339)
	}

	for _, e := range snap.Entries {
		audJSON, _ := json.Marshal(nonNilSlice(e.AudienceTags))
		origJSON, _ := json.Marshal(nonNilSlice(e.OriginatingTickets))
		synced := defaultSynced
		if !e.SyncedAt.IsZero() {
			synced = e.SyncedAt.UTC().Format(time.RFC3339)
		}
		// Bind only to canonical ticket data, never to an untrusted snapshot pointer.
		// The suspected key is stored in ticket context so reindex restores it too.
		matID := ""
		needsRebind := 0
		var foundID, sourceRef string
		if err := tx.QueryRow(`SELECT id, source_ref FROM tickets WHERE project = ? AND kind = ? AND (source_ref = ? OR (json_extract(context_json, '$.needs_rebind') = 'true' AND json_extract(context_json, '$.suspected_new_key') = ?)) ORDER BY CASE WHEN source_ref = ? THEN 0 ELSE 1 END, created_at ASC LIMIT 1`, snap.Project, model.KindRoadmap, e.RepoKey, e.RepoKey, e.RepoKey).Scan(&foundID, &sourceRef); err == nil {
			matID = foundID
			if sourceRef != e.RepoKey {
				needsRebind = 1
			}
		}
		vis := model.NormalizeVisibility(e.Visibility)
		if _, err := tx.Exec(`
			INSERT INTO roadmap_entries (
				project, repo_key, roadmap_path, section, section_slug, title, item_slug,
				doc_path, milestone, priority, status, visibility, audience_tags_json,
				originating_tickets_json, body, materialized_ticket_id, needs_rebind, synced_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			snap.Project, e.RepoKey, e.RoadmapPath, e.Section, e.SectionSlug, e.Title, e.ItemSlug,
			e.DocPath, e.Milestone, e.Priority, e.Status, vis, string(audJSON),
			string(origJSON), e.Body, matID, needsRebind, synced,
		); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`
		INSERT INTO snapshot_state (project, kind, content_hash, synced_at)
		VALUES (?, 'roadmap', ?, ?)
		ON CONFLICT(project, kind) DO UPDATE SET
			content_hash = excluded.content_hash,
			synced_at = excluded.synced_at`,
		snap.Project, snap.ContentHash, defaultSynced,
	); err != nil {
		return err
	}

	return tx.Commit()
}

// ListRoadmapEntries returns all indexed roadmap entries for project.
func (idx *Index) ListRoadmapEntries(project string) ([]model.RoadmapEntry, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	rows, err := idx.db.Query(`
		SELECT repo_key, roadmap_path, section, section_slug, title, item_slug,
		       doc_path, milestone, priority, status, visibility, audience_tags_json,
		       originating_tickets_json, body, materialized_ticket_id, needs_rebind, synced_at
		FROM roadmap_entries
		WHERE project = ?
		ORDER BY section_slug ASC, repo_key ASC`, project)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []model.RoadmapEntry
	for rows.Next() {
		e, err := scanRoadmapEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// GetRoadmapEntry returns one indexed roadmap entry by (project, repoKey).
func (idx *Index) GetRoadmapEntry(project, repoKey string) (model.RoadmapEntry, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	row := idx.db.QueryRow(`
		SELECT repo_key, roadmap_path, section, section_slug, title, item_slug,
		       doc_path, milestone, priority, status, visibility, audience_tags_json,
		       originating_tickets_json, body, materialized_ticket_id, needs_rebind, synced_at
		FROM roadmap_entries
		WHERE project = ? AND repo_key = ?`, project, repoKey)
	e, err := scanRoadmapEntry(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.RoadmapEntry{}, store.ErrNotFound
	}
	return e, err
}

func scanRoadmapEntry(s scanner) (model.RoadmapEntry, error) {
	var e model.RoadmapEntry
	var audJSON, origJSON, syncedStr string
	var needsRebind int
	if err := s.Scan(
		&e.RepoKey, &e.RoadmapPath, &e.Section, &e.SectionSlug, &e.Title, &e.ItemSlug,
		&e.DocPath, &e.Milestone, &e.Priority, &e.Status, &e.Visibility, &audJSON,
		&origJSON, &e.Body, &e.MaterializedTicket, &needsRebind, &syncedStr,
	); err != nil {
		return model.RoadmapEntry{}, err
	}
	e.Visibility = model.NormalizeVisibility(e.Visibility)
	e.NeedsRebind = needsRebind != 0
	if audJSON != "" && audJSON != "[]" {
		_ = json.Unmarshal([]byte(audJSON), &e.AudienceTags)
	}
	if origJSON != "" && origJSON != "[]" {
		_ = json.Unmarshal([]byte(origJSON), &e.OriginatingTickets)
	}
	if syncedStr != "" {
		e.SyncedAt, _ = time.Parse(time.RFC3339, syncedStr)
	}
	return e, nil
}

// SetRoadmapEntryMaterialized updates materialized_ticket_id and needs_rebind on an indexed roadmap entry.
func (idx *Index) SetRoadmapEntryMaterialized(project, repoKey, ticketID string, needsRebind bool) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	nr := 0
	if needsRebind {
		nr = 1
	}
	res, err := idx.db.Exec(
		`UPDATE roadmap_entries SET materialized_ticket_id = ?, needs_rebind = ? WHERE project = ? AND repo_key = ?`,
		ticketID, nr, project, repoKey,
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return store.ErrNotFound
	}
	return nil
}

// GetRoadmapTicketBySourceRef resolves an exact source_ref or canonical pending-rebind target.
func (idx *Index) GetRoadmapTicketBySourceRef(project, sourceRef string) (model.Ticket, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	row := idx.db.QueryRow(`
		SELECT id, slug, aliases_json, project, kind, title, body, status, priority, proposed_priority, severity, proposed_severity,
		       labels_json, topics_json, targets_json, excluded_targets_json, follow_up_of, duplicate_of, draft, survey_pinged_at, target_pinged_at_json,
		       depends_on_json, dependency_declarations_json, reporter, watchers_json, acked_by_json, seen_comments_json, context_json, external_ref_json,
		       provenance, trust, sensitivity, source_ref, lifecycle_state, request_json, watcher_rules_json, terminal_changed_at,
		       created_at, updated_at, human_rank
		FROM tickets
		WHERE project = ? AND kind = ? AND (source_ref = ? OR (json_extract(context_json, '$.needs_rebind') = 'true' AND json_extract(context_json, '$.suspected_new_key') = ?))
		ORDER BY CASE WHEN source_ref = ? THEN 0 ELSE 1 END, created_at ASC, id ASC LIMIT 1`, project, model.KindRoadmap, sourceRef, sourceRef, sourceRef)
	t, err := scanTicket(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Ticket{}, store.ErrNotFound
	}
	return t, err
}

// FindRoadmapEntry resolves either "<project>:<repo_key>" or a bare "<repo_key>" (checking projectHint first).
func (idx *Index) FindRoadmapEntry(projectHint, ref string) (string, model.RoadmapEntry, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", model.RoadmapEntry{}, store.ErrNotFound
	}
	if p, rk, ok := strings.Cut(ref, ":"); ok && model.ValidateProjectSlug(p) == nil && strings.TrimSpace(rk) != "" {
		e, err := idx.GetRoadmapEntry(p, strings.TrimSpace(rk))
		if err == nil {
			return p, e, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return "", model.RoadmapEntry{}, err
		}
	}
	if projectHint != "" {
		e, err := idx.GetRoadmapEntry(projectHint, ref)
		if err == nil {
			return projectHint, e, nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return "", model.RoadmapEntry{}, err
		}
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	rows, err := idx.db.Query(`
		SELECT project, repo_key, roadmap_path, section, section_slug, title, item_slug,
		       doc_path, milestone, priority, status, visibility, audience_tags_json,
		       originating_tickets_json, body, materialized_ticket_id, needs_rebind, synced_at
		FROM roadmap_entries
		WHERE repo_key = ?
		LIMIT 2`, ref)
	if err != nil {
		return "", model.RoadmapEntry{}, err
	}
	defer func() { _ = rows.Close() }()

	type match struct {
		project string
		entry   model.RoadmapEntry
	}
	var matches []match
	for rows.Next() {
		var p string
		var e model.RoadmapEntry
		var audJSON, origJSON, syncedStr string
		var needsRebind int
		if err := rows.Scan(
			&p, &e.RepoKey, &e.RoadmapPath, &e.Section, &e.SectionSlug, &e.Title, &e.ItemSlug,
			&e.DocPath, &e.Milestone, &e.Priority, &e.Status, &e.Visibility, &audJSON,
			&origJSON, &e.Body, &e.MaterializedTicket, &needsRebind, &syncedStr,
		); err != nil {
			return "", model.RoadmapEntry{}, err
		}
		e.Visibility = model.NormalizeVisibility(e.Visibility)
		e.NeedsRebind = needsRebind != 0
		if audJSON != "" && audJSON != "[]" {
			_ = json.Unmarshal([]byte(audJSON), &e.AudienceTags)
		}
		if origJSON != "" && origJSON != "[]" {
			_ = json.Unmarshal([]byte(origJSON), &e.OriginatingTickets)
		}
		if syncedStr != "" {
			e.SyncedAt, _ = time.Parse(time.RFC3339, syncedStr)
		}
		matches = append(matches, match{project: p, entry: e})
	}
	if err := rows.Err(); err != nil {
		return "", model.RoadmapEntry{}, err
	}
	if len(matches) == 0 {
		return "", model.RoadmapEntry{}, store.ErrNotFound
	}
	if len(matches) > 1 {
		return "", model.RoadmapEntry{}, fmt.Errorf("ambiguous roadmap key %q across multiple projects (use <project>:<repo_key>)", ref)
	}
	return matches[0].project, matches[0].entry, nil
}

// UpsertDocsSnapshot replaces the indexed docs for snap.Project and records the
// snapshot content_hash in snapshot_state.
func (idx *Index) UpsertDocsSnapshot(snap model.DocsSnapshot) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(`DELETE FROM project_docs WHERE project = ?`, snap.Project); err != nil {
		return err
	}

	defaultSynced := ""
	if !snap.SyncedAt.IsZero() {
		defaultSynced = snap.SyncedAt.UTC().Format(time.RFC3339)
	}

	for _, d := range snap.Docs {
		audJSON, _ := json.Marshal(nonNilSlice(d.AudienceTags))
		synced := defaultSynced
		if !d.SyncedAt.IsZero() {
			synced = d.SyncedAt.UTC().Format(time.RFC3339)
		}
		vis := model.NormalizeVisibility(d.Visibility)
		if _, err := tx.Exec(`
			INSERT INTO project_docs (
				project, repo_path, title, visibility, audience_tags_json,
				content_hash, body, synced_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			snap.Project, d.RepoPath, d.Title, vis, string(audJSON),
			d.ContentHash, d.Body, synced,
		); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(`
		INSERT INTO snapshot_state (project, kind, content_hash, synced_at)
		VALUES (?, 'docs', ?, ?)
		ON CONFLICT(project, kind) DO UPDATE SET
			content_hash = excluded.content_hash,
			synced_at = excluded.synced_at`,
		snap.Project, snap.ContentHash, defaultSynced,
	); err != nil {
		return err
	}

	return tx.Commit()
}

// ListProjectDocs returns all indexed docs for project.
func (idx *Index) ListProjectDocs(project string) ([]model.DocEntry, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	rows, err := idx.db.Query(`
		SELECT repo_path, title, visibility, audience_tags_json, content_hash, body, synced_at
		FROM project_docs
		WHERE project = ?
		ORDER BY repo_path ASC`, project)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []model.DocEntry
	for rows.Next() {
		d, err := scanProjectDoc(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetProjectDoc returns one indexed doc by (project, repoPath).
func (idx *Index) GetProjectDoc(project, repoPath string) (model.DocEntry, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	row := idx.db.QueryRow(`
		SELECT repo_path, title, visibility, audience_tags_json, content_hash, body, synced_at
		FROM project_docs
		WHERE project = ? AND repo_path = ?`, project, repoPath)
	d, err := scanProjectDoc(row)
	if errors.Is(err, sql.ErrNoRows) {
		return model.DocEntry{}, store.ErrNotFound
	}
	return d, err
}

func scanProjectDoc(s scanner) (model.DocEntry, error) {
	var d model.DocEntry
	var audJSON, syncedStr string
	if err := s.Scan(&d.RepoPath, &d.Title, &d.Visibility, &audJSON, &d.ContentHash, &d.Body, &syncedStr); err != nil {
		return model.DocEntry{}, err
	}
	d.Visibility = model.NormalizeVisibility(d.Visibility)
	if audJSON != "" && audJSON != "[]" {
		_ = json.Unmarshal([]byte(audJSON), &d.AudienceTags)
	}
	if syncedStr != "" {
		d.SyncedAt, _ = time.Parse(time.RFC3339, syncedStr)
	}
	return d, nil
}

// FindRoadmapTicketID returns the ID of the kind: roadmap ticket in project bound to
// sourceRef (the roadmap repo key), or "" when no entry has been materialized yet.
func (idx *Index) FindRoadmapTicketID(project, sourceRef string) (string, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var id string
	err := idx.db.QueryRow(`
		SELECT id FROM tickets
		WHERE project = ? AND kind = ? AND source_ref = ?
		ORDER BY id LIMIT 1`, project, model.KindRoadmap, sourceRef).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// SetRoadmapMaterialized records ticketID as the materialized ticket of roadmap entry repoKey.
func (idx *Index) SetRoadmapMaterialized(project, repoKey, ticketID string) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	_, err := idx.db.Exec(`UPDATE roadmap_entries SET materialized_ticket_id = ? WHERE project = ? AND repo_key = ?`, ticketID, project, repoKey)
	return err
}

// SetRoadmapNeedsRebind flags roadmap entry repoKey as needing rebind to its materialized ticket.
func (idx *Index) SetRoadmapNeedsRebind(project, repoKey string, needs bool) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	v := 0
	if needs {
		v = 1
	}
	_, err := idx.db.Exec(`UPDATE roadmap_entries SET needs_rebind = ? WHERE project = ? AND repo_key = ?`, v, project, repoKey)
	return err
}

// RecoverRoadmapBindings re-derives materialized_ticket_id for project's roadmap entries from
// the canonical kind: roadmap tickets bound to each repo key, so a rebuild keeps bindings.
func (idx *Index) RecoverRoadmapBindings(project string) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	_, err := idx.db.Exec(`
		UPDATE roadmap_entries SET materialized_ticket_id = COALESCE((
			SELECT t.id FROM tickets t
			WHERE t.project = roadmap_entries.project AND t.kind = ? AND t.source_ref = roadmap_entries.repo_key
			ORDER BY t.id LIMIT 1), '')
		WHERE project = ? AND materialized_ticket_id = ''`, model.KindRoadmap, project)
	return err
}

// allowSet converts an allowlist into a lookup set. A nil allowlist means no
// restriction and returns nil; an empty non-nil allowlist allows nothing.
func allowSet(allowed []string) map[string]bool {
	if allowed == nil {
		return nil
	}
	set := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		set[a] = true
	}
	return set
}

// inClause returns a SQL predicate restricting col to allowed. An empty
// allowlist yields a predicate that is always false.
func inClause(col string, allowed []string) (string, []any) {
	if len(allowed) == 0 {
		return "0", nil
	}
	ph := make([]string, len(allowed))
	args := make([]any, len(allowed))
	for i, a := range allowed {
		ph[i] = "?"
		args[i] = a
	}
	return col + " IN (" + strings.Join(ph, ",") + ")", args
}

// projectFilter returns the SQL predicate and args for an optional allowlist.
// With no allowlist (allow == nil) it returns a predicate that is always true.
func projectFilter(col string, allow map[string]bool, allowed []string) (string, []any) {
	if allow == nil {
		return "1", nil
	}
	return inClause(col, allowed)
}

// insertLifecycleSubscriptionTx writes one canonical subscription row. Live writes and Rebuild share it so both paths stay identical.
func insertLifecycleSubscriptionTx(tx *sql.Tx, ticketID string, s model.LifecycleSubscription) error {
	transitions := s.Transitions
	if transitions == nil {
		transitions = []string{}
	}
	tj, err := json.Marshal(transitions)
	if err != nil {
		return fmt.Errorf("encode lifecycle transitions: %w", err)
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO ticket_lifecycle_subscriptions (ticket_id, project, transitions_json, subscriber, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		ticketID, s.Project, string(tj), s.Subscriber, s.CreatedAt.UTC().Format(time.RFC3339Nano), s.UpdatedAt.UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("insert lifecycle subscription: %w", err)
	}
	return nil
}

// UpsertLifecycleSubscription writes a project's canonical subscription to a ticket's lifecycle transitions.
func (idx *Index) UpsertLifecycleSubscription(ticketID string, s model.LifecycleSubscription) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	tx, err := idx.db.Begin()
	if err != nil {
		return fmt.Errorf("begin subscription tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertLifecycleSubscriptionTx(tx, ticketID, s); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteLifecycleSubscription removes a project's subscription to a ticket.
func (idx *Index) DeleteLifecycleSubscription(ticketID, project string) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if _, err := idx.db.Exec(`DELETE FROM ticket_lifecycle_subscriptions WHERE ticket_id = ? AND project = ?`, ticketID, project); err != nil {
		return fmt.Errorf("delete lifecycle subscription: %w", err)
	}
	return nil
}

// ListLifecycleSubscriptions returns a ticket's subscriptions sorted by project.
func (idx *Index) ListLifecycleSubscriptions(ticketID string) ([]model.LifecycleSubscription, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	rows, err := idx.db.Query(`SELECT project, transitions_json, subscriber, created_at, updated_at FROM ticket_lifecycle_subscriptions WHERE ticket_id = ? ORDER BY project`, ticketID)
	if err != nil {
		return nil, fmt.Errorf("list lifecycle subscriptions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []model.LifecycleSubscription
	for rows.Next() {
		var s model.LifecycleSubscription
		var tj, sub, created, updated sql.NullString
		if err := rows.Scan(&s.Project, &tj, &sub, &created, &updated); err != nil {
			return nil, err
		}
		if tj.Valid && tj.String != "" {
			if err := json.Unmarshal([]byte(tj.String), &s.Transitions); err != nil {
				return nil, fmt.Errorf("decode lifecycle transitions: %w", err)
			}
		}
		s.Subscriber = sub.String
		s.CreatedAt, _ = time.Parse(time.RFC3339Nano, created.String)
		s.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated.String)
		out = append(out, s)
	}
	return out, rows.Err()
}

// LifecycleSubscribersForTransitions returns the sorted, unique projects whose stored subscription on ticketID
// matches the fired transitions (TG-D12 event-time snapshot helper).
func (idx *Index) LifecycleSubscribersForTransitions(ticketID string, fired []string, statusChanged bool) ([]string, error) {
	subs, err := idx.ListLifecycleSubscriptions(ticketID)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	var out []string
	for _, s := range subs {
		if s.Project == "" || seen[s.Project] {
			continue
		}
		if model.LifecycleSubscriptionMatches(s.Transitions, fired, statusChanged) {
			seen[s.Project] = true
			out = append(out, s.Project)
		}
	}
	sort.Strings(out)
	return out, nil
}

// IndexedDependencyEdge is one stored ticket_dependencies row with its declaration attribution (TG-D11).
type IndexedDependencyEdge struct {
	TicketID          string
	DependsOnID       string
	DeclaredProject   *string
	DeclaredPrincipal *string
	DeclaredActor     *string
	DeclaredAt        *time.Time
}

func nullableDependencyString(ns sql.NullString) *string {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	s := ns.String
	return &s
}

// DependencyEdgesUpstream returns upstream prerequisite edges where ticket_id is in ids,
// capped at limit scanned rows (limit <= 0 returns no rows with truncated=false).
// When more than limit rows exist, truncated is true and at most limit rows are returned.
func (idx *Index) DependencyEdgesUpstream(ids []string, limit int) ([]IndexedDependencyEdge, bool, error) {
	if len(ids) == 0 || limit <= 0 {
		return nil, false, nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	seen := make(map[string]bool)
	var out []IndexedDependencyEdge
	for _, chunk := range chunkStrings(ids, sqlInChunk) {
		remaining := limit - len(out)
		if remaining <= 0 {
			// Probe for at least one more row to report truncation accurately.
			remaining = 0
		}
		args := append(stringArgs(chunk), remaining+1)
		rows, err := idx.db.Query(`
			SELECT ticket_id, depends_on_id, declared_project, declared_principal, declared_actor, declared_at
			FROM ticket_dependencies
			WHERE ticket_id IN (`+placeholders(len(chunk))+`)
			ORDER BY ticket_id, depends_on_id
			LIMIT ?`, args...)
		if err != nil {
			return nil, false, fmt.Errorf("upstream dependency edges: %w", err)
		}
		for rows.Next() {
			var e IndexedDependencyEdge
			var proj, prin, act, at sql.NullString
			if err := rows.Scan(&e.TicketID, &e.DependsOnID, &proj, &prin, &act, &at); err != nil {
				_ = rows.Close()
				return nil, false, err
			}
			key := e.TicketID + "\x00" + e.DependsOnID
			if seen[key] {
				continue
			}
			if len(out) >= limit {
				_ = rows.Close()
				return out, true, nil
			}
			seen[key] = true
			e.DeclaredProject = nullableDependencyString(proj)
			e.DeclaredPrincipal = nullableDependencyString(prin)
			e.DeclaredActor = nullableDependencyString(act)
			if s := nullableDependencyString(at); s != nil {
				if ts, perr := time.Parse(time.RFC3339Nano, *s); perr == nil {
					e.DeclaredAt = &ts
				}
			}
			out = append(out, e)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, false, err
		}
		_ = rows.Close()
	}
	return out, false, nil
}

// DependencyEdgesForTickets returns every edge where a given ticket is the dependent or the named blocker.
func (idx *Index) DependencyEdgesForTickets(ids []string) ([]IndexedDependencyEdge, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	seen := make(map[string]bool)
	var out []IndexedDependencyEdge
	for _, chunk := range chunkStrings(ids, sqlInChunk) {
		args := append(stringArgs(chunk), stringArgs(chunk)...)
		rows, err := idx.db.Query(`
			SELECT ticket_id, depends_on_id, declared_project, declared_principal, declared_actor, declared_at
			FROM ticket_dependencies
			WHERE ticket_id IN (`+placeholders(len(chunk))+`) OR depends_on_id IN (`+placeholders(len(chunk))+`)
			ORDER BY ticket_id, depends_on_id`, args...)
		if err != nil {
			return nil, fmt.Errorf("dependency edges: %w", err)
		}
		for rows.Next() {
			var e IndexedDependencyEdge
			var proj, prin, act, at sql.NullString
			if err := rows.Scan(&e.TicketID, &e.DependsOnID, &proj, &prin, &act, &at); err != nil {
				_ = rows.Close()
				return nil, err
			}
			key := e.TicketID + "\x00" + e.DependsOnID
			if seen[key] {
				continue
			}
			seen[key] = true
			e.DeclaredProject = nullableDependencyString(proj)
			e.DeclaredPrincipal = nullableDependencyString(prin)
			e.DeclaredActor = nullableDependencyString(act)
			if s := nullableDependencyString(at); s != nil {
				if ts, perr := time.Parse(time.RFC3339Nano, *s); perr == nil {
					e.DeclaredAt = &ts
				}
			}
			out = append(out, e)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

// TicketsByIDs loads canonical tickets by ID keyed by ID. Unknown IDs are omitted.
func (idx *Index) TicketsByIDs(ids []string) (map[string]model.Ticket, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return ticketsByIDsLocked(idx.db, ids)
}

// ticketsByIDsLocked is TicketsByIDs without locking; callers must hold idx.mu.
func ticketsByIDsLocked(db *sql.DB, ids []string) (map[string]model.Ticket, error) {
	out := make(map[string]model.Ticket, len(ids))
	for _, chunk := range chunkStrings(ids, sqlInChunk) {
		rows, err := db.Query(`
			SELECT id, slug, aliases_json, project, kind, title, body, status, priority, proposed_priority, severity, proposed_severity,
			       labels_json, topics_json, targets_json, excluded_targets_json, follow_up_of, duplicate_of, draft, survey_pinged_at, target_pinged_at_json,
			       depends_on_json, dependency_declarations_json, reporter, watchers_json, acked_by_json, seen_comments_json, context_json, external_ref_json,
			       provenance, trust, sensitivity, source_ref, lifecycle_state, request_json, watcher_rules_json, terminal_changed_at,
			       created_at, updated_at, human_rank
			FROM tickets WHERE id IN (`+placeholders(len(chunk))+`)`, stringArgs(chunk)...)
		if err != nil {
			return nil, fmt.Errorf("tickets by ids: %w", err)
		}
		for rows.Next() {
			t, err := scanTicket(rows)
			if err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[t.ID] = t
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return out, nil
}

// attnBlockerRow is one visible dependency row with its live blocker state for fulfillment (TG-D12).
type attnBlockerRow struct {
	DependsOnID string
	Exists      bool
	Status      string
	UpdatedAt   time.Time
	Request     *model.HumanRequest
}

// attnEvent is a lifecycle-relevant event loaded for attention evaluation.
type attnEvent struct {
	Seq            int64
	Type           string
	At             time.Time
	Actor          string
	LifecycleState string
	Payload        map[string]any
}

// attentionWatermarkFor mirrors evaluateTicketAttention's watermark: max of P's filing, P's comments, and P's ack.
func attentionWatermarkFor(t model.Ticket, comments []model.Comment, p string, events []attnEvent) time.Time {
	var wm time.Time
	if model.CanonicalProject(t.Reporter) == p {
		wm = t.CreatedAt
	}
	// comment.created events carry the reply's event-precision time; the comment record is whole-second.
	preciseAt := make(map[string]time.Time)
	for _, ev := range events {
		if ev.Type != "comment.created" {
			continue
		}
		if id := model.NormalizeCommentID(payloadString(ev.Payload, "comment_id")); id != "" {
			if prev, ok := preciseAt[id]; !ok || ev.At.After(prev) {
				preciseAt[id] = ev.At
			}
		}
	}
	for _, c := range comments {
		if model.CanonicalProject(c.Author) != p {
			continue
		}
		at := c.CreatedAt
		if pt, ok := preciseAt[model.NormalizeCommentID(c.ID)]; ok {
			at = pt
		}
		// A revision-bound project's reply contributes its seen_through (read_at) when set.
		if _, bound := t.SeenComments[p]; bound && !c.SeenThrough.IsZero() {
			at = c.SeenThrough
		}
		if at.After(wm) {
			wm = at
		}
	}
	if raw, ok := t.AckedBy[p]; ok && raw != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil && parsed.After(wm) {
			wm = parsed
		}
	}
	return wm
}

// ListAttentionWithBlockerFilter is ListAttention with blocker visibility applied (TG-D11/TG-D12).
// visibleBlocker reports whether a blocker ID may be shown to the viewer; a nil func permits all.
// Fulfillment is evaluated strictly over visible blocker rows, and lifecycle_transition catch-up
// requires exact event-time subscriber eligibility. ListAttention itself is unchanged.
func (idx *Index) ListAttentionWithBlockerFilter(forProjects []string, includeResolved bool, visibleBlocker func(string) bool) ([]model.AttentionItem, error) {
	res, err := idx.ListAttentionWithOptions(forProjects, AttentionOptions{
		IncludeResolved: includeResolved,
		VisibleBlocker:  visibleBlocker,
	})
	if err != nil {
		return nil, err
	}
	return res.Items, nil
}

// blockerAttentionInputs is everything ListAttentionWithBlockerFilter needs, fully loaded into memory.
type blockerAttentionInputs struct {
	tickets                   []model.Ticket
	topicsByProject           map[string][]string
	commentsByTicket          map[string][]model.Comment
	latestSeqByTicket         map[string]int64
	latestRelevantSeqByTicket map[string]int64
	depSeqsByTicket           map[string][]attnDepSeq
	blockersByTicket          map[string][]attnBlockerRow
	subsByTicket              map[string]map[string]model.LifecycleSubscription
	eventsByTicket            map[string][]attnEvent
	// boardTypeByProject maps a lowercase project slug to its normalized board type.
	boardTypeByProject  map[string]string
	deferralsByProject  map[string]map[string]model.AttentionDeferral
	expiredSeqByProject map[string]map[string]int64
}

// attnDepSeq is one blocker-scoped dependency event: its seq and the blocker it names.
type attnDepSeq struct {
	Seq       int64
	BlockerID string
}

// loadBlockerAttentionInputs reads all attention inputs under the index read lock and returns without holding it.
func (idx *Index) loadBlockerAttentionInputs(projs []string, includeResolved bool) (blockerAttentionInputs, error) {
	idx.eventMu.RLock()
	defer idx.eventMu.RUnlock()
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	var zero blockerAttentionInputs

	topicsByProject := make(map[string][]string, len(projs))
	if pRows, err := idx.db.Query(`SELECT slug, topics_json FROM projects`); err == nil {
		for pRows.Next() {
			var slug, tj string
			if err := pRows.Scan(&slug, &tj); err == nil && tj != "" && tj != "[]" && tj != "null" {
				var ts []string
				if json.Unmarshal([]byte(tj), &ts) == nil && len(ts) > 0 {
					topicsByProject[strings.ToLower(slug)] = ts
				}
			}
		}
		_ = pRows.Close()
	}

	boardTypeByProject := make(map[string]string)
	if tRows, err := idx.db.Query(`SELECT slug, type FROM projects`); err == nil {
		for tRows.Next() {
			var slug, typ string
			if err := tRows.Scan(&slug, &typ); err == nil {
				boardTypeByProject[strings.ToLower(slug)] = model.NormalizeBoardType(typ)
			}
		}
		_ = tRows.Close()
	}

	q, qargs := attentionTicketsQuery(projs, topicsByProject, includeResolved)
	rows, err := idx.db.Query(q, qargs...)
	if err != nil {
		return zero, fmt.Errorf("list attention tickets: %w", err)
	}
	var tickets []model.Ticket
	seenTicket := make(map[string]bool)
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			_ = rows.Close()
			return zero, err
		}
		tickets = append(tickets, t)
		seenTicket[t.ID] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return zero, err
	}
	_ = rows.Close()

	// Subscribed tickets are candidates even when no other attention path selects them.
	subRows, err := idx.db.Query(`SELECT DISTINCT ticket_id FROM ticket_lifecycle_subscriptions WHERE project IN (`+placeholders(len(projs))+`)`, stringArgs(projs)...)
	if err != nil {
		return zero, fmt.Errorf("list subscribed attention tickets: %w", err)
	}
	var extraIDs []string
	for subRows.Next() {
		var id string
		if err := subRows.Scan(&id); err != nil {
			_ = subRows.Close()
			return zero, err
		}
		if !seenTicket[id] {
			extraIDs = append(extraIDs, id)
		}
	}
	_ = subRows.Close()
	if len(extraIDs) > 0 {
		extra, err := ticketsByIDsLocked(idx.db, extraIDs)
		if err != nil {
			return zero, err
		}
		for _, id := range extraIDs {
			if t, ok := extra[id]; ok {
				tickets = append(tickets, t)
			}
		}
	}

	candidateIDs := make([]string, len(tickets))
	for i, t := range tickets {
		candidateIDs[i] = t.ID
	}

	commentsByTicket := make(map[string][]model.Comment)
	latestSeqByTicket := make(map[string]int64)
	latestRelevantSeqByTicket := make(map[string]int64)
	depSeqsByTicket := make(map[string][]attnDepSeq)
	blockersByTicket := make(map[string][]attnBlockerRow)
	subsByTicket := make(map[string]map[string]model.LifecycleSubscription)
	eventsByTicket := make(map[string][]attnEvent)
	for _, chunk := range chunkStrings(candidateIDs, sqlInChunk) {
		cRows, err := idx.db.Query(`
			SELECT id, ticket_id, parent_id, author, to_json, body, resolved, resolved_by, resolved_at, created_at,
			       visibility, external_state, external_id, external_url, approved_by,
			       provenance, trust, sensitivity, source_ref, lifecycle_state, edit_history_json, close_issue, response_json, seen_through, revision
			FROM comments WHERE ticket_id IN (`+placeholders(len(chunk))+`) ORDER BY created_at ASC, id ASC`, stringArgs(chunk)...)
		if err != nil {
			return zero, fmt.Errorf("list attention comments: %w", err)
		}
		cs, err := scanComments(cRows)
		_ = cRows.Close()
		if err != nil {
			return zero, err
		}
		for _, c := range cs {
			commentsByTicket[c.TicketID] = append(commentsByTicket[c.TicketID], c)
		}

		sRows, err := idx.db.Query(`
			SELECT ticket_id,
			       MAX(seq),
			       COALESCE(MAX(CASE WHEN type NOT IN ('ticket.acked', 'ticket.watchers_changed') THEN seq END), 0)
			FROM events
			WHERE ticket_id IN (`+placeholders(len(chunk))+`)
			  AND type NOT IN ('ticket.dependency_resolved', 'ticket.all_dependencies_resolved', 'ticket.dependency_declined', 'ticket.dependency_unfulfilled', 'attention.deferral_expired')
			GROUP BY ticket_id`, stringArgs(chunk)...)
		if err != nil {
			return zero, fmt.Errorf("list attention seq: %w", err)
		}
		for sRows.Next() {
			var tid string
			var maxSeq, maxRelSeq int64
			if err := sRows.Scan(&tid, &maxSeq, &maxRelSeq); err == nil {
				latestSeqByTicket[tid] = maxSeq
				latestRelevantSeqByTicket[tid] = maxRelSeq
			}
		}
		_ = sRows.Close()

		dRows, err := idx.db.Query(`SELECT ticket_id, seq, COALESCE(payload_json, '') FROM events WHERE ticket_id IN (`+placeholders(len(chunk))+`) AND type IN ('ticket.dependency_resolved', 'ticket.all_dependencies_resolved', 'ticket.dependency_declined', 'ticket.dependency_unfulfilled')`, stringArgs(chunk)...)
		if err != nil {
			return zero, fmt.Errorf("list attention dependency seq: %w", err)
		}
		for dRows.Next() {
			var tid, pj string
			var seq int64
			if err := dRows.Scan(&tid, &seq, &pj); err != nil {
				_ = dRows.Close()
				return zero, err
			}
			var payload map[string]any
			_ = json.Unmarshal([]byte(pj), &payload)
			bid, _ := payload["blocker_id"].(string)
			if strings.TrimSpace(bid) == "" {
				continue
			}
			// Same required-field contract as server eventReadable: malformed events are never readable, so they must not advance the watermark.
			if dispID, _ := payload["blocker_display_id"].(string); strings.TrimSpace(dispID) == "" {
				continue
			}
			if st, _ := payload["blocker_status"].(string); strings.TrimSpace(st) == "" {
				continue
			}
			depSeqsByTicket[tid] = append(depSeqsByTicket[tid], attnDepSeq{Seq: seq, BlockerID: strings.TrimSpace(bid)})
		}
		_ = dRows.Close()

		// Dependency rows keep visibility filtering before any fulfillment decision.
		bRows, err := idx.db.Query(`
			SELECT d.ticket_id, d.depends_on_id, b.id IS NOT NULL, b.status, b.updated_at, b.request_json
			FROM ticket_dependencies d
			LEFT JOIN tickets b ON b.id = d.depends_on_id
			WHERE d.ticket_id IN (`+placeholders(len(chunk))+`)
			ORDER BY d.ticket_id, d.depends_on_id`, stringArgs(chunk)...)
		if err != nil {
			return zero, fmt.Errorf("list attention blockers: %w", err)
		}
		for bRows.Next() {
			var tid, depID string
			var exists bool
			var status, updated, reqJSON sql.NullString
			if err := bRows.Scan(&tid, &depID, &exists, &status, &updated, &reqJSON); err != nil {
				_ = bRows.Close()
				return zero, err
			}
			row := attnBlockerRow{DependsOnID: depID, Exists: exists, Status: status.String}
			row.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated.String)
			if reqJSON.Valid && reqJSON.String != "" && reqJSON.String != "null" {
				var req model.HumanRequest
				if json.Unmarshal([]byte(reqJSON.String), &req) == nil {
					row.Request = &req
				}
			}
			blockersByTicket[tid] = append(blockersByTicket[tid], row)
		}
		if err := bRows.Err(); err != nil {
			_ = bRows.Close()
			return zero, err
		}
		_ = bRows.Close()

		sbRows, err := idx.db.Query(`
			SELECT ticket_id, project, transitions_json, subscriber, created_at, updated_at
			FROM ticket_lifecycle_subscriptions WHERE ticket_id IN (`+placeholders(len(chunk))+`)`, stringArgs(chunk)...)
		if err != nil {
			return zero, fmt.Errorf("list attention subscriptions: %w", err)
		}
		for sbRows.Next() {
			var tid, proj string
			var tj, sub, created, updated sql.NullString
			if err := sbRows.Scan(&tid, &proj, &tj, &sub, &created, &updated); err != nil {
				_ = sbRows.Close()
				return zero, err
			}
			if !slices.Contains(projs, proj) {
				continue
			}
			var s model.LifecycleSubscription
			s.Project = proj
			if tj.Valid && tj.String != "" {
				_ = json.Unmarshal([]byte(tj.String), &s.Transitions)
			}
			s.Subscriber = sub.String
			s.CreatedAt, _ = time.Parse(time.RFC3339Nano, created.String)
			s.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated.String)
			if subsByTicket[tid] == nil {
				subsByTicket[tid] = make(map[string]model.LifecycleSubscription)
			}
			subsByTicket[tid][proj] = s
		}
		_ = sbRows.Close()

		eRows, err := idx.db.Query(`
			SELECT ticket_id, seq, type, timestamp, actor, payload_json, lifecycle_state
			FROM events
			WHERE type IN ('ticket.status_changed', 'ticket.dependency_unfulfilled', 'comment.created') AND ticket_id IN (`+placeholders(len(chunk))+`)
			ORDER BY seq ASC`, stringArgs(chunk)...)
		if err != nil {
			return zero, fmt.Errorf("list attention events: %w", err)
		}
		for eRows.Next() {
			var tid, typ, ts, actor, lifecycleState string
			var seq int64
			var payloadJSON sql.NullString
			if err := eRows.Scan(&tid, &seq, &typ, &ts, &actor, &payloadJSON, &lifecycleState); err != nil {
				_ = eRows.Close()
				return zero, err
			}
			ev := attnEvent{Seq: seq, Type: typ, Actor: actor, LifecycleState: lifecycleState}
			ev.At, _ = time.Parse(time.RFC3339, ts)
			if payloadJSON.Valid && payloadJSON.String != "" {
				_ = json.Unmarshal([]byte(payloadJSON.String), &ev.Payload)
			}
			eventsByTicket[tid] = append(eventsByTicket[tid], ev)
		}
		_ = eRows.Close()
	}

	deferralsByProject, err := loadAttentionDeferralsLocked(idx.db, projs, candidateIDs)
	if err != nil {
		return zero, err
	}
	expiredSeqByProject, err := loadExpiredDeferralSeqsLocked(idx.db, projs, candidateIDs)
	if err != nil {
		return zero, err
	}

	return blockerAttentionInputs{
		tickets:                   tickets,
		topicsByProject:           topicsByProject,
		commentsByTicket:          commentsByTicket,
		latestSeqByTicket:         latestSeqByTicket,
		latestRelevantSeqByTicket: latestRelevantSeqByTicket,
		depSeqsByTicket:           depSeqsByTicket,
		blockersByTicket:          blockersByTicket,
		subsByTicket:              subsByTicket,
		eventsByTicket:            eventsByTicket,
		boardTypeByProject:        boardTypeByProject,
		deferralsByProject:        deferralsByProject,
		expiredSeqByProject:       expiredSeqByProject,
	}, nil
}

// evaluateBlockerAttention runs the attention classifier over loaded inputs. It holds no index lock.
// visibleWatermark is the newest event seq a viewer can see on a ticket: hidden-blocker dependency
// events are suppressed on SSE, so they must not move the attention cursor. A missing blocker fails closed.
func visibleWatermark(base int64, deps []attnDepSeq, visibleBlocker func(string) bool) int64 {
	latest := base
	for _, d := range deps {
		if visibleBlocker != nil && (d.BlockerID == "" || !visibleBlocker(d.BlockerID)) {
			continue
		}
		if d.Seq > latest {
			latest = d.Seq
		}
	}
	return latest
}

func evaluateBlockerAttentionWithOptions(in blockerAttentionInputs, projs []string, includeResolved, includeDeferred bool, visibleBlocker func(string) bool, now time.Time) AttentionListResult {
	tickets := in.tickets
	topicsByProject := in.topicsByProject
	commentsByTicket := in.commentsByTicket
	latestSeqByTicket := in.latestSeqByTicket
	latestRelevantSeqByTicket := in.latestRelevantSeqByTicket
	blockersByTicket := in.blockersByTicket
	subsByTicket := in.subsByTicket
	eventsByTicket := in.eventsByTicket

	var out []model.AttentionItem
	deferredCount := 0
	for _, t := range tickets {
		if t.Draft || t.IsQuarantined() {
			continue
		}
		comments := commentsByTicket[t.ID]
		maxCommentNum := model.MaxCommentNumber(comments)
		blockers := visibleBlockerRows(blockersByTicket[t.ID], visibleBlocker)
		events := eventsByTicket[t.ID]
		baseSeq := visibleWatermark(latestSeqByTicket[t.ID], in.depSeqsByTicket[t.ID], visibleBlocker)
		relevantSeq := visibleWatermark(latestRelevantSeqByTicket[t.ID], in.depSeqsByTicket[t.ID], visibleBlocker)
		for _, p := range projs {
			latestSeq := baseSeq
			if expSeq := in.expiredSeqByProject[p][t.ID]; expSeq > latestSeq {
				latestSeq = expSeq
			}
			item, ok := blockerAwareAttention(t, in.boardTypeByProject[strings.ToLower(t.Project)], comments, p, topicsByProject[p], blockers, events, subsByTicket[t.ID][p], visibleBlocker, includeResolved, latestSeq)
			if !ok {
				continue
			}
			readAt := t.UpdatedAt
			if item.WaitingSince.After(readAt) {
				readAt = item.WaitingSince
			}
			if readAt.After(now) {
				readAt = now
			}
			item.Revision = model.FormatTicketRevision(model.TicketRevision{
				TicketID:   t.ID,
				UpdatedAt:  t.UpdatedAt,
				CommentNum: maxCommentNum,
				ReadAt:     readAt,
			})
			if def, hasDef := in.deferralsByProject[p][t.ID]; hasDef && model.DeferralCoversTicket(def, t.UpdatedAt, maxCommentNum, relevantSeq, now) {
				if !includeDeferred {
					deferredCount++
					continue
				}
				item.Deferral = &model.AttentionDeferralInfo{
					Revision:   def.Revision,
					DeferredAt: def.DeferredAt,
					ExpiresAt:  def.ExpiresAt,
				}
			}
			out = append(out, item)
		}
	}

	reasonRank := func(r string) int {
		switch r {
		case "needs_info_waiting":
			return 0
		case "targeted_comment", "targeted_ticket", "all_dependencies_resolved", "dependency_resolved",
			"dependency_declined", "dependency_unfulfilled", "lifecycle_transition":
			return 1
		case "incoming_open":
			return 2
		case "watched_new_ticket", "topic_ticket":
			return 3
		default:
			return 4
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ri, rj := reasonRank(out[i].Reason), reasonRank(out[j].Reason)
		if ri != rj {
			return ri < rj
		}
		if !out[i].WaitingSince.Equal(out[j].WaitingSince) {
			return out[i].WaitingSince.Before(out[j].WaitingSince)
		}
		return out[i].TicketID < out[j].TicketID
	})
	return AttentionListResult{Items: out, DeferredCount: deferredCount}
}

// visibleBlockerRows keeps only dependency rows whose blocker the viewer may read. A nil predicate permits all rows.
func visibleBlockerRows(rows []attnBlockerRow, visibleBlocker func(string) bool) []attnBlockerRow {
	if visibleBlocker == nil {
		return rows
	}
	out := make([]attnBlockerRow, 0, len(rows))
	for _, r := range rows {
		if visibleBlocker(r.DependsOnID) {
			out = append(out, r)
		}
	}
	return out
}

// blockerAwareAttention resolves one ticket for one project with blocker-aware steps layered on evaluateTicketAttention.
// Ordering mirrors evaluateTicketAttention: step 1, lifecycle, pre-2c steps, dependency fulfillment (2c), then the rest.
func blockerAwareAttention(t model.Ticket, boardType string, comments []model.Comment, p string, topics []string, blockers []attnBlockerRow, events []attnEvent, sub model.LifecycleSubscription, visibleBlocker func(string) bool, includeResolved bool, latestSeq int64) (model.AttentionItem, bool) {
	// Base evaluation with no blocker info so only non-dependency steps can fire.
	base, baseOK := evaluateTicketAttention(t, boardType, comments, p, topics, map[string]blockerStatus{}, includeResolved)
	finish := func(item model.AttentionItem) (model.AttentionItem, bool) {
		item.LatestSeq = latestSeq
		return item, true
	}
	if baseOK && base.Reason == "targeted_comment" {
		return finish(base)
	}

	wm := attentionWatermarkFor(t, comments, p, events)
	if item, ok := lifecycleAttention(t, p, sub, events, wm); ok {
		return finish(item)
	}

	if baseOK {
		switch base.Reason {
		case "incoming_open", "survey_requested", "targeted_ticket", "watched_new_ticket", "topic_ticket", "watched_closed":
			return finish(base)
		}
	}

	if item, ok := dependencyFulfillmentAttention(t, p, wm, blockers, events, visibleBlocker); ok {
		return finish(item)
	}

	if baseOK {
		return finish(base)
	}
	return model.AttentionItem{}, false
}

// attentionItemFor builds an AttentionItem with the same fields evaluateTicketAttention emits.
func attentionItemFor(t model.Ticket, p, reason, latestCID, latestActor string, since time.Time) model.AttentionItem {
	return model.AttentionItem{
		ForProject:      p,
		Reason:          reason,
		TicketID:        t.ID,
		DisplayID:       t.DisplayID(),
		Project:         t.Project,
		Status:          t.Status,
		Kind:            t.Kind,
		Priority:        t.Priority,
		Severity:        t.Severity,
		Title:           t.Title,
		LatestCommentID: latestCID,
		LatestActor:     latestActor,
		WaitingSince:    since,
		UpdatedAt:       t.UpdatedAt,
		Provenance:      t.Provenance,
		Trust:           t.EffectiveTrust(),
		Sensitivity:     t.EffectiveSensitivity(),
		SourceRef:       t.SourceRef,
		LifecycleState:  t.LifecycleState,
	}
}

// lifecycleAttention emits lifecycle_transition only for an exact event-time catch-up: a status change after
// P's watermark, by another project, whose snapshot listed P as a subscriber, and whose fired transitions still
// match P's current subscription. Non-status edits and snapshot-free events never qualify.
func lifecycleAttention(t model.Ticket, p string, sub model.LifecycleSubscription, events []attnEvent, wm time.Time) (model.AttentionItem, bool) {
	if sub.Project == "" {
		return model.AttentionItem{}, false
	}
	var latest *attnEvent
	for i := range events {
		ev := &events[i]
		if ev.Type != "ticket.status_changed" || !ev.At.After(wm) {
			continue
		}
		// Live delivery rejects quarantined events (EventFilter.Matches); catch-up must agree.
		if ev.LifecycleState == model.LifecycleQuarantined {
			continue
		}
		if model.CanonicalProject(ev.Actor) == p {
			continue
		}
		if !slices.Contains(payloadStringSlice(ev.Payload, "lifecycle_subscribers"), p) {
			continue
		}
		fired := payloadStringSlice(ev.Payload, "transitions")
		if !model.LifecycleSubscriptionMatches(sub.Transitions, fired, true) {
			continue
		}
		latest = ev
	}
	if latest == nil {
		return model.AttentionItem{}, false
	}
	return attentionItemFor(t, p, "lifecycle_transition", "", latest.Actor, latest.At), true
}

// dependencyFulfillmentAttention is step 2c over visible blocker rows only. Hidden rows never change allFulfilled.
func dependencyFulfillmentAttention(t model.Ticket, p string, wm time.Time, blockers []attnBlockerRow, events []attnEvent, visibleBlocker func(string) bool) (model.AttentionItem, bool) {
	if t.Project != p || len(blockers) == 0 || t.Status == "paused" || isTerminalAttentionStatus(t.Status) {
		return model.AttentionItem{}, false
	}
	allFulfilled := true
	var latestDeclined, latestFulfilled time.Time
	anyDeclined, anyFulfilled := false, false
	for _, b := range blockers {
		if !b.Exists {
			allFulfilled = false
			continue
		}
		switch model.StatusFulfillment(b.Status, b.Request) {
		case model.FulfillmentFulfilled:
			if b.UpdatedAt.After(wm) {
				anyFulfilled = true
				if b.UpdatedAt.After(latestFulfilled) {
					latestFulfilled = b.UpdatedAt
				}
			}
		case model.FulfillmentDeclined:
			allFulfilled = false
			if b.UpdatedAt.After(wm) {
				anyDeclined = true
				if b.UpdatedAt.After(latestDeclined) {
					latestDeclined = b.UpdatedAt
				}
			}
		default:
			allFulfilled = false
		}
	}
	if anyDeclined {
		return attentionItemFor(t, p, "dependency_declined", "", "", latestDeclined), true
	}
	if anyFulfilled {
		reason := "dependency_resolved"
		if allFulfilled {
			reason = "all_dependencies_resolved"
		}
		return attentionItemFor(t, p, reason, "", "", latestFulfilled), true
	}
	if allFulfilled {
		return model.AttentionItem{}, false
	}
	// Fail closed: an unfulfilled event needs a non-empty blocker_id that is still a visible dependency.
	var latest *attnEvent
	for i := range events {
		ev := &events[i]
		if ev.Type != "ticket.dependency_unfulfilled" || !ev.At.After(wm) {
			continue
		}
		bid := payloadString(ev.Payload, "blocker_id")
		if bid == "" {
			continue
		}
		if visibleBlocker != nil && !visibleBlocker(bid) {
			continue
		}
		latest = ev
	}
	if latest == nil {
		return model.AttentionItem{}, false
	}
	return attentionItemFor(t, p, "dependency_unfulfilled", "", latest.Actor, latest.At), true
}

// trustChangedAtLayout is fixed-width UTC so lexical ORDER BY changed_at matches chronological order.
const trustChangedAtLayout = "2006-01-02T15:04:05.000000000Z"

// insertTrustHistoryTx stores one canonical trust-change record. ticketID is the ticket's current
// canonical ID; rec.TicketID is kept as recorded_ticket_id.
func insertTrustHistoryTx(tx *sql.Tx, ticketID string, rec model.TrustChange) error {
	_, err := tx.Exec(`INSERT INTO trust_history (id, ticket_id, recorded_ticket_id, target_kind, comment_id, old_trust, new_trust, source_ref, provenance, actor_kind, actor, rule_id, reason, changed_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.ID, ticketID, rec.TicketID, rec.TargetKind, rec.CommentID, rec.OldTrust, rec.NewTrust, rec.SourceRef, rec.Provenance, rec.ActorKind, rec.Actor, rec.RuleID, rec.Reason, rec.ChangedAt.UTC().Format(trustChangedAtLayout))
	return err
}

// trustChangedEvent fills the event type, ticket, and project for a trust-change record.
func trustChangedEvent(ev model.Event, t model.Ticket, rec model.TrustChange) model.Event {
	if rec.TargetKind == model.TrustTargetComment {
		ev.Type = "comment.trust_changed"
	} else {
		ev.Type = "ticket.trust_changed"
	}
	if ev.TicketID == "" {
		ev.TicketID = t.ID
	}
	if ev.Project == "" {
		ev.Project = t.Project
	}
	return ev
}

// UpsertTicketTrustAndEvent stores a ticket's new trust state, appends its trust-history row, and
// appends a ticket.trust_changed event in one transaction. Publication happens only after commit.
func (idx *Index) UpsertTicketTrustAndEvent(t model.Ticket, rec model.TrustChange, ev model.Event) (model.Event, error) {
	idx.eventMu.Lock()
	defer idx.eventMu.Unlock()
	ev, err := idx.upsertTicketTrustAndEvent(t, rec, ev)
	if err == nil {
		idx.publish(ev)
	}
	return ev, err
}

func (idx *Index) upsertTicketTrustAndEvent(t model.Ticket, rec model.TrustChange, ev model.Event) (model.Event, error) {
	if rec.TargetKind != model.TrustTargetTicket {
		return model.Event{}, fmt.Errorf("ticket trust change has target_kind %q", rec.TargetKind)
	}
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
	if err := insertTrustHistoryTx(tx, t.ID, rec); err != nil {
		return model.Event{}, err
	}
	ev = trustChangedEvent(ev, t, rec)
	ev.Epoch = idx.epoch
	populateEventProvenance(&ev, t)
	ev, err = appendEventTx(tx, ev)
	if err != nil {
		return model.Event{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.Event{}, err
	}
	idx.maybeCheckpointLocked()
	return ev, nil
}

// UpdateCommentTrustAndEvent stores a comment's new trust state, appends its trust-history row, and
// appends a comment.trust_changed event in one transaction. Publication happens only after commit.
func (idx *Index) UpdateCommentTrustAndEvent(t model.Ticket, c model.Comment, rec model.TrustChange, ev model.Event) (model.Event, error) {
	idx.eventMu.Lock()
	defer idx.eventMu.Unlock()
	ev, err := idx.updateCommentTrustAndEvent(t, c, rec, ev)
	if err == nil {
		idx.publish(ev)
	}
	return ev, err
}

func (idx *Index) updateCommentTrustAndEvent(t model.Ticket, c model.Comment, rec model.TrustChange, ev model.Event) (model.Event, error) {
	if rec.TargetKind != model.TrustTargetComment || model.NormalizeCommentID(rec.CommentID) == "" || model.NormalizeCommentID(rec.CommentID) != model.NormalizeCommentID(c.ID) {
		return model.Event{}, fmt.Errorf("comment trust change %q does not match comment %q", rec.CommentID, c.ID)
	}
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
	if err := insertTrustHistoryTx(tx, t.ID, rec); err != nil {
		return model.Event{}, err
	}
	ev = trustChangedEvent(ev, t, rec)
	ev.Epoch = idx.epoch
	if ev.Provenance == "" && c.Provenance != "" {
		ev.Provenance = c.Provenance
	}
	if ev.Trust == "" && c.Trust != "" {
		ev.Trust = c.Trust
	}
	if ev.SourceRef == "" && c.SourceRef != "" {
		ev.SourceRef = c.SourceRef
	}
	populateEventProvenance(&ev, t)
	ev, err = appendEventTx(tx, ev)
	if err != nil {
		return model.Event{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.Event{}, err
	}
	idx.maybeCheckpointLocked()
	return ev, nil
}

// ListTrustHistory returns indexed trust-change records for a ticket, oldest first. ticketID may be a
// canonical ID, slugged ID, or moved-from alias. A non-empty commentID limits records to that comment;
// an empty commentID returns ticket-level and comment-level records. The result is never nil.
func (idx *Index) ListTrustHistory(ticketID, commentID string) ([]model.TrustChange, error) {
	canonical, _, _, err := model.ParseTicketID(ticketID)
	if err != nil {
		return nil, store.ErrNotFound
	}
	comment := model.NormalizeCommentID(commentID)

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	targetID := canonical
	var found string
	switch err := idx.db.QueryRow(`SELECT id FROM tickets WHERE id = ?`, canonical).Scan(&found); {
	case errors.Is(err, sql.ErrNoRows):
		if aerr := idx.db.QueryRow(`SELECT ticket_id FROM ticket_aliases WHERE alias = ?`, canonical).Scan(&targetID); aerr != nil {
			if errors.Is(aerr, sql.ErrNoRows) {
				return []model.TrustChange{}, nil
			}
			return nil, aerr
		}
	case err != nil:
		return nil, err
	}

	q := `SELECT id, recorded_ticket_id, target_kind, comment_id, old_trust, new_trust, source_ref, provenance, actor_kind, actor, rule_id, reason, changed_at FROM trust_history WHERE ticket_id = ?`
	args := []any{targetID}
	if comment != "" {
		q += ` AND comment_id = ?`
		args = append(args, comment)
	}
	q += ` ORDER BY changed_at, id`
	rows, err := idx.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []model.TrustChange{}
	for rows.Next() {
		var rec model.TrustChange
		var changed string
		if err := rows.Scan(&rec.ID, &rec.TicketID, &rec.TargetKind, &rec.CommentID, &rec.OldTrust, &rec.NewTrust, &rec.SourceRef, &rec.Provenance, &rec.ActorKind, &rec.Actor, &rec.RuleID, &rec.Reason, &changed); err != nil {
			return nil, err
		}
		rec.ChangedAt, err = time.Parse(trustChangedAtLayout, changed)
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

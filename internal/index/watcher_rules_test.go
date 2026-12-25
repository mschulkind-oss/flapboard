//go:build !bridge_only

package index

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// wrTicket builds a managed ticket carrying watcher rules and an optional canonical terminal timestamp.
func wrTicket(id string, status string, rules map[string]model.WatcherRule, terminal *time.Time) model.Ticket {
	tk := tgDepTicket(id, nil, nil, nil)
	tk.Status = status
	tk.WatcherRules = rules
	tk.TerminalChangedAt = terminal
	return tk
}

// wrRow returns the raw projection columns for one ticket row.
func wrRow(t *testing.T, idx *Index, id string) (string, string) {
	t.Helper()
	var rulesJSON, terminal string
	if err := idx.db.QueryRow(`SELECT watcher_rules_json, terminal_changed_at FROM tickets WHERE id = ?`, id).Scan(&rulesJSON, &terminal); err != nil {
		t.Fatalf("row %s: %v", id, err)
	}
	return rulesJSON, terminal
}

// wrDump returns every ticket's projection columns in id order, for live-versus-rebuild parity.
func wrDump(t *testing.T, idx *Index) []string {
	t.Helper()
	rows, err := idx.db.Query(`SELECT id, watcher_rules_json, terminal_changed_at FROM tickets ORDER BY id`)
	if err != nil {
		t.Fatalf("dump: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id, rulesJSON, terminal string
		if err := rows.Scan(&id, &rulesJSON, &terminal); err != nil {
			t.Fatalf("scan dump: %v", err)
		}
		out = append(out, id+"|"+rulesJSON+"|"+terminal)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("dump rows: %v", err)
	}
	return out
}

func wrRules() map[string]model.WatcherRule {
	return map[string]model.WatcherRule{
		"project:alpha": {States: []string{"in_progress", "paused"}},
		"human:matt":    {Metadata: true},
	}
}

func wrAt() time.Time {
	return time.Date(2026, 12, 20, 9, 30, 0, 123456789, time.UTC)
}

func TestWatcherRuleLiveUpsertHydratesRulesAndTerminal(t *testing.T) {
	idx := tgSubIdx(t)
	at := wrAt()
	tgUpsert(t, idx, wrTicket("W-1", "closed", wrRules(), &at), model.Event{})

	got, _, err := idx.GetTicket("W-1")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if !reflect.DeepEqual(got.WatcherRules, wrRules()) {
		t.Fatalf("GetTicket rules = %+v", got.WatcherRules)
	}
	if got.TerminalChangedAt == nil || !got.TerminalChangedAt.Equal(at) {
		t.Fatalf("GetTicket terminal = %v, want %v", got.TerminalChangedAt, at)
	}
	byID, err := idx.TicketsByIDs([]string{"W-1"})
	if err != nil || !reflect.DeepEqual(byID["W-1"].WatcherRules, wrRules()) || byID["W-1"].TerminalChangedAt == nil {
		t.Fatalf("TicketsByIDs = %+v err=%v", byID["W-1"], err)
	}
	listed, err := idx.ListTickets(ListFilter{Projects: []string{"tillr"}})
	if err != nil || len(listed) != 1 || !reflect.DeepEqual(listed[0].WatcherRules, wrRules()) || listed[0].TerminalChangedAt == nil {
		t.Fatalf("ListTickets = %+v err=%v", listed, err)
	}
}

func TestWatcherRuleLiveUpdateMatchesRebuildParity(t *testing.T) {
	idx := tgSubIdx(t)
	at := wrAt()
	tgUpsert(t, idx, wrTicket("W-1", "closed", wrRules(), &at), model.Event{})
	// A metadata-only live rewrite that adds a subscriber keeps the canonical terminal timestamp.
	edited := wrTicket("W-1", "closed", wrRules(), &at)
	edited.WatcherRules["project:beta"] = model.WatcherRule{Metadata: true}
	edited.Priority = "high"
	edited.UpdatedAt = at.Add(time.Hour)
	tgUpsert(t, idx, edited, model.Event{})
	tgUpsert(t, idx, tgDepTicket("P-1", nil, nil, nil), model.Event{})

	live := wrDump(t, idx)
	if _, _, err := idx.Rebuild(nil, []store.TicketBundle{{Ticket: edited}, {Ticket: tgDepTicket("P-1", nil, nil, nil)}}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if rebuilt := wrDump(t, idx); !reflect.DeepEqual(live, rebuilt) {
		t.Fatalf("live %v != rebuilt %v", live, rebuilt)
	}
	got, _, _ := idx.GetTicket("W-1")
	if !got.TerminalChangedAt.Equal(at) || len(got.WatcherRules) != 3 {
		t.Fatalf("rebuild lost terminal or rules: %+v", got)
	}
}

func TestWatcherRuleOrdinaryTicketIndexesExactlyAsBefore(t *testing.T) {
	idx := tgSubIdx(t)
	tgUpsert(t, idx, tgDepTicket("P-1", nil, nil, nil), model.Event{})
	rulesJSON, terminal := wrRow(t, idx, "P-1")
	if rulesJSON != "" || terminal != "" {
		t.Fatalf("ordinary ticket projection = %q / %q, want empty", rulesJSON, terminal)
	}
	got, _, err := idx.GetTicket("P-1")
	if err != nil || got.WatcherRules != nil || got.TerminalChangedAt != nil {
		t.Fatalf("ordinary ticket hydrated rules=%v terminal=%v err=%v", got.WatcherRules, got.TerminalChangedAt, err)
	}
}

func TestWatcherRuleSchemaMigrationFromV27(t *testing.T) {
	path := filepath.Join(t.TempDir(), "flapboard.db")
	idx, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// Pin the prior schema marker so the next open resets ephemeral tables to the v28 shape.
	for _, stmt := range []string{
		`UPDATE meta SET value = '27' WHERE key = 'schema_version'`,
	} {
		if _, err := idx.db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if err := idx.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	var version string
	if err := reopened.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil || version != "29" {
		t.Fatalf("schema_version = %q err=%v, want 28", version, err)
	}
	for _, col := range []string{"watcher_rules_json", "terminal_changed_at"} {
		var n int
		if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('tickets') WHERE name = ?`, col).Scan(&n); err != nil || n != 1 {
			t.Fatalf("column %s present=%d err=%v", col, n, err)
		}
	}
	// The migrated index is rebuildable: the reset ephemeral rows are restored from canonical bundles.
	at := wrAt()
	if _, _, err := reopened.Rebuild(nil, []store.TicketBundle{{Ticket: wrTicket("W-1", "closed", wrRules(), &at)}}); err != nil {
		t.Fatalf("Rebuild after migration: %v", err)
	}
	got, _, err := reopened.GetTicket("W-1")
	if err != nil || !reflect.DeepEqual(got.WatcherRules, wrRules()) || !got.TerminalChangedAt.Equal(at) {
		t.Fatalf("migrated ticket = %+v err=%v", got, err)
	}
}

func TestWatcherRuleMoveCarriesRulesAndTerminalTimestamp(t *testing.T) {
	idx := tgSubIdx(t)
	at := wrAt()
	tgUpsert(t, idx, wrTicket("A-1", "closed", wrRules(), &at), model.Event{})
	moved := wrTicket("B-1", "closed", wrRules(), &at)
	moved.Aliases = []string{"A-1"}
	if _, err := idx.MoveTicketAndEvent("A-1", moved, nil, model.Event{Type: "ticket.moved", Project: "tillr", TicketID: "B-1", DisplayID: moved.DisplayID(), Status: moved.Status, Kind: moved.Kind, Actor: "r"}); err != nil {
		t.Fatalf("move: %v", err)
	}
	for _, id := range []string{"B-1", "A-1"} {
		got, _, err := idx.GetTicket(id)
		if err != nil || got.ID != "B-1" || !reflect.DeepEqual(got.WatcherRules, wrRules()) || got.TerminalChangedAt == nil || !got.TerminalChangedAt.Equal(at) {
			t.Fatalf("GetTicket(%s) after move = %+v err=%v", id, got, err)
		}
	}
	subs, err := idx.WatcherRuleSubscriberProjects("A-1", "in_progress", false)
	if err != nil || !reflect.DeepEqual(subs, []string{"alpha"}) {
		t.Fatalf("alias projection after move = %v err=%v", subs, err)
	}
}

func TestWatcherRuleProjectsPureHelperFailsClosed(t *testing.T) {
	cases := []struct {
		name     string
		rules    string
		status   string
		metadata bool
		want     []string
	}{
		{"absent", "", "in_progress", true, nil},
		{"empty map", "{}", "in_progress", true, nil},
		{"legacy null", "null", "in_progress", true, nil},
		{"malformed", `{"project:a": `, "in_progress", true, nil},
		{"wrong shape", `{"project:a": "in_progress"}`, "in_progress", false, nil},
		{"state dedup by project", `{"project:b":{"states":["in_progress"]},"project:a":{"states":["in_progress"]},"project:a/agent":{"states":["in_progress"]}}`, "in_progress", false, []string{"a", "b"}},
		{"non-project subscriber", `{"human:matt":{"states":["in_progress"]}}`, "in_progress", false, nil},
		{"unsubscribed state", `{"project:a":{"states":["paused"]}}`, "in_progress", false, nil},
		{"metadata only", `{"project:c":{"metadata":true},"project:d":{"states":["in_progress"]}}`, "", true, []string{"c"}},
		{"metadata not requested", `{"project:c":{"metadata":true}}`, "", false, nil},
		{"state change ignores metadata rule", `{"project:c":{"metadata":true}}`, "in_progress", false, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := WatcherRuleProjects(tc.rules, tc.status, tc.metadata)
			again := WatcherRuleProjects(tc.rules, tc.status, tc.metadata)
			if !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(got, again) {
				t.Fatalf("WatcherRuleProjects = %v (again %v), want %v", got, again, tc.want)
			}
		})
	}
}

func TestWatcherRuleSubscriberProjectsPerTicketIsolation(t *testing.T) {
	idx := tgSubIdx(t)
	at := wrAt()
	tgUpsert(t, idx, wrTicket("W-1", "closed", map[string]model.WatcherRule{"project:alpha": {States: []string{"closed"}}}, &at), model.Event{})
	tgUpsert(t, idx, wrTicket("W-2", "open", map[string]model.WatcherRule{"project:beta": {States: []string{"closed"}}}, nil), model.Event{})
	tgUpsert(t, idx, tgDepTicket("P-1", nil, nil, nil), model.Event{})

	w1, err := idx.WatcherRuleSubscriberProjects("W-1", "closed", false)
	if err != nil || !reflect.DeepEqual(w1, []string{"alpha"}) {
		t.Fatalf("W-1 = %v err=%v", w1, err)
	}
	w2, err := idx.WatcherRuleSubscriberProjects("W-2", "closed", false)
	if err != nil || !reflect.DeepEqual(w2, []string{"beta"}) {
		t.Fatalf("W-2 = %v err=%v", w2, err)
	}
	p1, err := idx.WatcherRuleSubscriberProjects("P-1", "closed", false)
	if err != nil || p1 != nil {
		t.Fatalf("ordinary ticket projection = %v err=%v", p1, err)
	}
	all, err := idx.ListTickets(ListFilter{Projects: []string{"tillr"}})
	if err != nil || len(all) != 3 {
		t.Fatalf("rules must not hide tickets: %d err=%v", len(all), err)
	}
}

func TestWatcherRuleStoredMalformedAndLegacyNullFailClosed(t *testing.T) {
	idx := tgSubIdx(t)
	at := wrAt()
	tgUpsert(t, idx, wrTicket("W-1", "closed", wrRules(), &at), model.Event{})
	tgUpsert(t, idx, wrTicket("W-2", "closed", wrRules(), &at), model.Event{})
	if _, err := idx.db.Exec(`UPDATE tickets SET watcher_rules_json = 'null' WHERE id = 'W-1'`); err != nil {
		t.Fatalf("set null: %v", err)
	}
	if _, err := idx.db.Exec(`UPDATE tickets SET watcher_rules_json = '{broken' WHERE id = 'W-2'`); err != nil {
		t.Fatalf("set malformed: %v", err)
	}
	for _, id := range []string{"W-1", "W-2"} {
		got, _, err := idx.GetTicket(id)
		if err != nil || got.WatcherRules != nil || got.Title != id {
			t.Fatalf("GetTicket(%s) = rules %v err=%v", id, got.WatcherRules, err)
		}
		subs, err := idx.WatcherRuleSubscriberProjects(id, "closed", true)
		if err != nil || subs != nil {
			t.Fatalf("projection(%s) = %v err=%v, want fail-closed", id, subs, err)
		}
	}
	listed, err := idx.ListTickets(ListFilter{Projects: []string{"tillr"}})
	if err != nil || len(listed) != 2 {
		t.Fatalf("legacy rows must stay visible: %d err=%v", len(listed), err)
	}
}

func TestWatcherRuleMetadataRewriteKeepsTerminalTimestamp(t *testing.T) {
	idx := tgSubIdx(t)
	at := wrAt()
	tgUpsert(t, idx, wrTicket("W-1", "resolved", wrRules(), &at), model.Event{})
	before := wrDump(t, idx)
	_, beforeTerminal := wrRow(t, idx, "W-1")

	// Metadata-only rewrites (priority, labels, watchers) carry the same canonical timestamp.
	for i := 0; i < 2; i++ {
		edit := wrTicket("W-1", "resolved", wrRules(), &at)
		edit.Priority = "urgent"
		edit.Labels = []string{"later"}
		edit.UpdatedAt = at.Add(time.Duration(i+1) * time.Hour)
		tgUpsert(t, idx, edit, model.Event{})
	}
	if _, terminal := wrRow(t, idx, "W-1"); terminal != beforeTerminal {
		t.Fatalf("metadata rewrite changed terminal timestamp: %q", terminal)
	}

	// A reindex from the same canonical timestamp reproduces the same projection.
	edit := wrTicket("W-1", "resolved", wrRules(), &at)
	if _, _, err := idx.Rebuild(nil, []store.TicketBundle{{Ticket: edit}}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	after := wrDump(t, idx)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("reindex changed projection: before %v after %v", before, after)
	}
}

func TestWatcherRuleDecodeRowHandlesNilTerminal(t *testing.T) {
	// The projection columns decode through scanTicket; an unset timestamp stays nil.
	idx := tgSubIdx(t)
	tgUpsert(t, idx, wrTicket("W-1", "open", wrRules(), nil), model.Event{})
	got, _, err := idx.GetTicket("W-1")
	if err != nil || got.TerminalChangedAt != nil {
		t.Fatalf("non-terminal ticket terminal = %v err=%v", got.TerminalChangedAt, err)
	}
}

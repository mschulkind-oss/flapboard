package index

import (
	"fmt"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func auditTicket(id string, now time.Time) model.Ticket {
	return model.Ticket{
		ID: id, Slug: "slug-" + id, Project: model.InboxProject, Kind: "bug",
		Title: "audit " + id, Body: "body text", Status: "open", Priority: "normal",
		Reporter: "project:flapboard/agent", CreatedAt: now, UpdatedAt: now,
	}
}

// SearchTickets("") must not re-acquire idx.mu while holding it; with a concurrent writer
// that queues a Lock, a recursive RLock would deadlock under -race.
func TestSearchTicketsEmptyQueryNoDeadlockUnderWrites(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	now := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 5; i++ {
		if _, err := idx.UpsertTicketAndEvent(auditTicket(fmt.Sprintf("INBOX-%d", i+1), now), model.Event{Type: "ticket.created", Project: model.InboxProject, TicketID: fmt.Sprintf("INBOX-%d", i+1), Actor: "a"}, ""); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			id := fmt.Sprintf("INBOX-%d", i%5+1)
			_, _ = idx.UpsertTicketAndEvent(auditTicket(id, now.Add(time.Duration(i)*time.Second)), model.Event{Type: "ticket.updated", Project: model.InboxProject, TicketID: id, Actor: "a"}, "")
		}
	}()
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			if _, err := idx.SearchTickets("", ListFilter{}); err != nil {
				t.Errorf("SearchTickets(\"\"): %v", err)
				return
			}
		}
	}()

	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("SearchTickets(\"\") deadlocked under concurrent writes")
	}
	wg.Wait()
}

// Every formatted query must be accepted by FTS5 (no syntax error) and quoting must be balanced.
func TestFormatFTS5QueryGrammarCombinations(t *testing.T) {
	cases := map[string]string{
		`"""`:         ``,
		`"a""`:        `"a"""`,
		`AND*`:        `"AND*"`,
		`OR* x`:       `"OR*" x`,
		`NOT*`:        `"NOT*"`,
		`NEAR*`:       `"NEAR*"`,
		`a AND b`:     `a AND b`,
		`yolo-jail`:   `"yolo-jail"`,
		`"quoted ok"`: `"quoted ok"`,
	}
	idx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	for raw, want := range cases {
		got := formatFTS5Query(raw)
		if want != "" && got != want {
			t.Errorf("formatFTS5Query(%q) = %q, want %q", raw, got, want)
		}
		if got == "" {
			continue
		}
		var n int
		if err := idx.db.QueryRow(`SELECT COUNT(*) FROM tickets_fts WHERE tickets_fts MATCH ?`, got).Scan(&n); err != nil {
			t.Errorf("FTS5 rejected formatFTS5Query(%q) = %q: %v", raw, got, err)
		}
	}
}

// A move must persist its event with the epoch stamped and be visible via EventsSince.
func TestMoveTicketAndEventPersistsStampedEvent(t *testing.T) {
	idx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	now := time.Now().UTC().Truncate(time.Second)
	tk := auditTicket("INBOX-1", now)
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: model.InboxProject, TicketID: tk.ID, Actor: "a"}, ""); err != nil {
		t.Fatalf("seed: %v", err)
	}
	moved := tk
	moved.ID = "INBOX-2"
	ev, err := idx.MoveTicketAndEvent("INBOX-1", moved, nil, model.Event{Type: "ticket.moved", Project: model.InboxProject, TicketID: "INBOX-2", Actor: "a"})
	if err != nil {
		t.Fatalf("MoveTicketAndEvent: %v", err)
	}
	if ev.Seq <= 0 || ev.Epoch != idx.epoch {
		t.Fatalf("moved event not stamped: seq=%d epoch=%q want %q", ev.Seq, ev.Epoch, idx.epoch)
	}
	evs, err := idx.EventsSince(0, EventFilter{})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	found := false
	for _, e := range evs {
		if e.Type == "ticket.moved" && e.Seq == ev.Seq {
			found = true
		}
	}
	if !found {
		t.Fatalf("ticket.moved seq=%d not persisted in events", ev.Seq)
	}
}

// A schema-version change must rotate the epoch so old cursors cannot resume.
func TestSchemaVersionChangeRotatesEpoch(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "flapboard.db")
	idx, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	first := idx.epoch
	if _, err := idx.db.Exec(`UPDATE meta SET value = '0' WHERE key = 'schema_version'`); err != nil {
		t.Fatalf("downgrade meta: %v", err)
	}
	_ = idx.Close()

	idx2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = idx2.Close() }()
	if idx2.epoch == first {
		t.Fatalf("epoch not rotated on schema change: %q", first)
	}
}

// Rebuild must leave the table set and each table's DDL identical to a fresh index.
func TestRebuildSchemaParity(t *testing.T) {
	idx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	schema := func() map[string]string {
		rows, err := idx.db.Query(`SELECT name, COALESCE(sql,'') FROM sqlite_master WHERE type='table' ORDER BY name`)
		if err != nil {
			t.Fatalf("sqlite_master: %v", err)
		}
		defer func() { _ = rows.Close() }()
		out := map[string]string{}
		for rows.Next() {
			var n, s string
			if err := rows.Scan(&n, &s); err != nil {
				t.Fatalf("scan: %v", err)
			}
			out[n] = s
		}
		return out
	}
	before := schema()
	if _, _, err := idx.Rebuild(nil, nil); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if after := schema(); !reflect.DeepEqual(before, after) {
		t.Fatalf("schema drifted across Rebuild:\nbefore=%v\nafter=%v", before, after)
	}
}

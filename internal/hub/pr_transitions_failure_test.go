package hub

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// newPRTransitionHub is newSyncHub that also reports the store and SQLite paths, so tests can inject
// failures after the canonical write.
func newPRTransitionHub(t *testing.T) (*Hub, string, string) {
	t.Helper()
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	cfg := &config.Config{StoreDir: storeDir, DBPath: dbPath}
	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "proj", DisplayName: "proj"}); err != nil {
		t.Fatal(err)
	}
	return h, storeDir, dbPath
}

func prSample(state, head, ciState string, reviews map[string]string) ExternalTicketInput {
	return ExternalTicketInput{
		Project: "proj", Actor: "github-sync", Kind: "pr", Title: "PR #11",
		Ref: model.ExternalRef{Adapter: "github", Key: "o/r#11", Kind: "pr", State: state,
			HeadSHA: head, CISHA: head, Direction: model.PRDirectionOutgoing},
		Context: map[string]string{
			"ci_checks":  mustJSONAny(map[string]any{"sha": head, "checks": map[string]string{"check_run:test": ciState}}),
			"pr_reviews": mustJSONAny(reviews),
		},
	}
}

func mustJSONAny(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func drainPRTransitions(live <-chan model.Event, wait time.Duration) int {
	n := 0
	deadline := time.After(wait)
	for {
		select {
		case ev := <-live:
			if ev.Type == "ticket.updated" && ev.Payload["pr_transitions"] != nil {
				n++
			}
		case <-deadline:
			return n
		}
	}
}

// TestRefreshExternalTicketConcurrentIdenticalRefreshesEmitOnce races identical refreshes (as the poller
// and POST /v1/prs/track can) and checks exactly one ticket.updated names the transitions.
func TestRefreshExternalTicketConcurrentIdenticalRefreshesEmitOnce(t *testing.T) {
	h, _, _ := newPRTransitionHub(t)
	if _, _, _, err := h.UpsertExternalTicket(prSample("open", "s1", "pending", map[string]string{})); err != nil {
		t.Fatalf("create: %v", err)
	}
	sub, err := h.Subscribe(context.Background(), index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	sample := prSample("merged", "s1", "failure", map[string]string{"github:alice": "CHANGES_REQUESTED@42"})
	const workers = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, _, _, err := h.UpsertExternalTicket(sample); err != nil {
				errs <- err
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent refresh: %v", err)
	}
	if n := drainPRTransitions(sub.Live, 300*time.Millisecond); n != 1 {
		t.Fatalf("ticket.updated with pr_transitions = %d, want exactly 1", n)
	}
}

// TestRefreshExternalTicketIndexFailureNeverReplays injects a failure in the index transaction that
// writes the ticket.updated event. No event is published, and neither a later ordered refresh nor a
// reindex reports the transition.
func TestRefreshExternalTicketIndexFailureNeverReplays(t *testing.T) {
	h, _, dbPath := newPRTransitionHub(t)
	if _, _, _, err := h.UpsertExternalTicket(prSample("open", "s1", "pending", map[string]string{})); err != nil {
		t.Fatalf("create: %v", err)
	}
	sub, err := h.Subscribe(context.Background(), index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(`CREATE TRIGGER fail_pr_transitions BEFORE INSERT ON events
		WHEN instr(NEW.payload_json, 'pr_transitions') > 0
		BEGIN SELECT RAISE(ABORT, 'injected index failure'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}

	sample := prSample("merged", "s1", "failure", map[string]string{})
	if _, _, _, err := h.UpsertExternalTicket(sample); err == nil {
		t.Fatal("refresh succeeded, want injected index failure")
	}
	if n := drainPRTransitions(sub.Live, 200*time.Millisecond); n != 0 {
		t.Fatalf("failed refresh published %d transition events", n)
	}
	if _, err := db.Exec(`DROP TRIGGER fail_pr_transitions`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}

	if _, _, changed, err := h.UpsertExternalTicket(sample); err != nil || changed {
		t.Fatalf("ordered refresh after failure: changed=%v err=%v, want no write", changed, err)
	}
	if n := drainPRTransitions(sub.Live, 200*time.Millisecond); n != 0 {
		t.Fatalf("later ordered refresh replayed %d transition events", n)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	evs, err := h.index.EventsSince(0, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Payload["pr_transitions"] != nil {
			t.Fatalf("reindex replayed transitions: %#v", ev.Payload)
		}
	}
}

// TestRefreshExternalTicketStaleActionFailureNeverReplays fails Store.StalePendingPRActions on a head
// change by making the PR action directory unreadable. No event is published, and neither a later
// ordered refresh nor a reindex reports the transition.
func TestRefreshExternalTicketStaleActionFailureNeverReplays(t *testing.T) {
	h, storeDir, _ := newPRTransitionHub(t)
	if _, _, _, err := h.UpsertExternalTicket(prSample("open", "s1", "pending", map[string]string{})); err != nil {
		t.Fatalf("create: %v", err)
	}
	sub, err := h.Subscribe(context.Background(), index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	actionsDir := filepath.Join(storeDir, ".pr_actions")
	if err := os.RemoveAll(actionsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(actionsDir, []byte("not a directory"), 0o644); err != nil {
		t.Fatal(err)
	}

	sample := prSample("merged", "s2", "failure", map[string]string{})
	if _, _, _, err := h.UpsertExternalTicket(sample); err == nil {
		t.Fatal("refresh succeeded, want injected stale-action failure")
	}
	if n := drainPRTransitions(sub.Live, 200*time.Millisecond); n != 0 {
		t.Fatalf("failed refresh published %d transition events", n)
	}

	if err := os.Remove(actionsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(actionsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, changed, err := h.UpsertExternalTicket(sample); err != nil || changed {
		t.Fatalf("ordered refresh after failure: changed=%v err=%v, want no write", changed, err)
	}
	if n := drainPRTransitions(sub.Live, 200*time.Millisecond); n != 0 {
		t.Fatalf("later ordered refresh replayed %d transition events", n)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	evs, err := h.index.EventsSince(0, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range evs {
		if ev.Payload["pr_transitions"] != nil {
			t.Fatalf("reindex replayed transitions: %#v", ev.Payload)
		}
	}
}

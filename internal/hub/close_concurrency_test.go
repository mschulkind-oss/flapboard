package hub

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func openConcurrencyHub(t *testing.T, dir string) *Hub {
	t.Helper()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "flapboard.db")}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	return h
}

// TestCloseRacesPublishAndSubscribe proves Close cannot deadlock against concurrent publishers and
// subscribers, and that a subscription requested after Close fails fast.
func TestCloseRacesPublishAndSubscribe(t *testing.T) {
	t.Parallel()
	h := openConcurrencyHub(t, t.TempDir())
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "tillr", Actor: "project:tillr/agent"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				sub, err := h.SubscribeGroups(context.Background(), index.EventFilter{}, "", 0, false)
				if err == nil {
					sub.Cancel()
				}
				h.publish(model.Event{Type: "test.ping"})
			}
		}()
	}
	done := make(chan struct{})
	go func() {
		_ = h.Close()
		close(done)
	}()
	wg.Wait()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close deadlocked against concurrent publish/subscribe")
	}
	if _, err := h.SubscribeGroups(context.Background(), index.EventFilter{}, "", 0, false); err == nil {
		t.Fatal("SubscribeGroups after Close returned no error")
	}
}

// TestRestartWithZeroTicketsKeepsProjects proves a hub restarted over a store with projects but no
// tickets rebuilds the same project set that the first hub saw.
func TestRestartWithZeroTicketsKeepsProjects(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h := openConcurrencyHub(t, dir)
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "tillr", Actor: "project:tillr/agent"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Reopen over the same store: the restart must rebuild the index from canonical files.
	h2 := openConcurrencyHub(t, dir)
	defer func() { _ = h2.Close() }()
	if _, err := h2.store.GetProject("tillr"); err != nil {
		t.Fatalf("GetProject after restart: %v", err)
	}
	n, err := h2.index.TicketCount()
	if err != nil || n != 0 {
		t.Fatalf("TicketCount after restart = %d, %v; want 0", n, err)
	}
}

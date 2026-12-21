//go:build !bridge_only

package hub

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// openWatchRulesHub opens a hub over dir's store and index so a test can drop the index and reopen it.
func openWatchRulesHub(t *testing.T, dir string) *Hub {
	t.Helper()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "flapboard.db")}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// dropIndexFiles removes the ephemeral SQLite database so the next open starts empty.
func dropIndexFiles(t *testing.T, dir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "flapboard.db*"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range matches {
		if err := os.Remove(m); err != nil {
			t.Fatal(err)
		}
	}
}

// ticketMDPath returns the single canonical ticket.md written for a project's ticket in the store.
func ticketMDPath(t *testing.T, dir, project string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "store", project, "*", "ticket.md"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("ticket.md glob = %v err=%v", matches, err)
	}
	return matches[0]
}

func TestWatcherRuleCanonicalReindexRecreatesRulesAndTerminalTimestamp(t *testing.T) {
	dir := t.TempDir()
	h := openWatchRulesHub(t, dir)
	for _, slug := range []string{"alpha", "beta"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "human"}); err != nil {
			t.Fatal(err)
		}
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alice", WatchOn: []string{"closed", "in_progress"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", Status: watchStrPtr("closed")}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "bob", WatchOn: []string{"closed"}}); err != nil {
		t.Fatal(err)
	}
	live, _, err := h.GetTicket(tk.ID, "")
	if err != nil || live.TerminalChangedAt == nil || len(live.WatcherRules) != 2 {
		t.Fatalf("live ticket = rules %+v terminal %v err=%v", live.WatcherRules, live.TerminalChangedAt, err)
	}

	// Drop the index entirely and rebuild from ticket.md alone.
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	dropIndexFiles(t, dir)
	h2 := openWatchRulesHub(t, dir)
	t.Cleanup(func() { _ = h2.Close() })
	if _, _, err := h2.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	got, _, err := h2.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.WatcherRules, live.WatcherRules) {
		t.Fatalf("reindexed rules %+v != live %+v", got.WatcherRules, live.WatcherRules)
	}
	if got.TerminalChangedAt == nil || !got.TerminalChangedAt.Equal(*live.TerminalChangedAt) {
		t.Fatalf("reindexed terminal %v != live %v", got.TerminalChangedAt, live.TerminalChangedAt)
	}
}

func TestWatcherRuleReindexRefusesMalformedCanonicalYAML(t *testing.T) {
	dir := t.TempDir()
	h := openWatchRulesHub(t, dir)
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "alpha", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alice", WatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	path := ticketMDPath(t, dir, "alpha")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt the frontmatter with an unclosed flow sequence under the rules key.
	corrupt := strings.Replace(string(raw), "\n---\n", "\nwatcher_rules: [oops\n---\n", 1)
	if corrupt == string(raw) {
		t.Fatal("frontmatter closer not found")
	}
	if err := os.WriteFile(path, []byte(corrupt), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Reindex(); err == nil {
		t.Fatal("Reindex accepted malformed watcher_rules YAML")
	}
	if _, _, err := h.GetTicket(tk.ID, ""); err != nil {
		t.Fatalf("live index lost ticket after refused reindex: %v", err)
	}
}

func TestWatcherRuleMetadataRewriteAndReindexKeepTerminalAttentionCleared(t *testing.T) {
	dir := t.TempDir()
	h := openWatchRulesHub(t, dir)
	t.Cleanup(func() { _ = h.Close() })
	for _, slug := range []string{"alpha", "beta"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "human"}); err != nil {
			t.Fatal(err)
		}
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alice", WatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	closed, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", Status: watchStrPtr("closed")})
	if err != nil || closed.TerminalChangedAt == nil {
		t.Fatalf("close: terminal=%v err=%v", closed.TerminalChangedAt, err)
	}
	// The project acknowledged the closure: its watermark sits at or after the terminal transition.
	watermark := *closed.TerminalChangedAt
	eligible := func(tk model.Ticket) bool {
		return tk.TerminalChangedAt != nil && tk.TerminalChangedAt.After(watermark)
	}

	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", Priority: watchStrPtr("urgent"), AddLabels: []string{"later"}}); err != nil {
		t.Fatal(err)
	}
	// A later metadata-only rewrite and a full reindex from canonical Markdown must not resurface the closure.
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", AddWatchers: []string{"carol"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatal(err)
	}
	after, _, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if after.TerminalChangedAt == nil || !after.TerminalChangedAt.Equal(watermark) {
		t.Fatalf("metadata rewrite/reindex moved terminal timestamp: %v want %v", after.TerminalChangedAt, watermark)
	}
	if eligible(after) {
		t.Fatal("cleared terminal transition became eligible after metadata rewrite and reindex")
	}
	// A genuinely newer terminal transition, by contrast, is eligible again.
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", Status: watchStrPtr("in_progress")}); err != nil {
		t.Fatal(err)
	}
	// Canonical timestamps are second-precision, so the re-closure needs a distinct second.
	time.Sleep(1100 * time.Millisecond)
	reopened, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", Status: watchStrPtr("closed")})
	if err != nil {
		t.Fatal(err)
	}
	if !eligible(reopened) {
		t.Fatalf("re-closed transition not eligible: %v watermark %v", reopened.TerminalChangedAt, watermark)
	}
}

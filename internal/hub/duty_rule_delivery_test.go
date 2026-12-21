//go:build !bridge_only

package hub

import (
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// TestRuleMatchDeliversInformationalStage proves that a per-ticket watcher rule on an informational
// stage (triaged) snapshots its subscriber into the duty list and the ForProjects filter delivers it.
// The subscriber is also a watcher so the rule passes the private-visibility relationship check.
func TestRuleMatchDeliversInformationalStage(t *testing.T) {
	t.Parallel()
	h, idx := newDutyTestHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "tillr", Title: "Rule", Actor: "project:tillr/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{AddWatchers: []string{"project:flapboard/agent"}, WatchOn: []string{"triaged"}, Actor: "project:flapboard/agent"}); err != nil {
		t.Fatalf("UpdateTicket watch: %v", err)
	}
	status := "triaged"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: &status, Actor: "project:tillr/agent"}); err != nil {
		t.Fatalf("UpdateTicket triaged: %v", err)
	}
	got, err := idx.EventsSince(0, index.EventFilter{ForProjects: []string{"flapboard"}})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	if len(got) != 1 || got[0].Type != "ticket.status_changed" {
		t.Fatalf("flapboard delivered %d events, want one ticket.status_changed", len(got))
	}
}

func newDutyTestHub(t *testing.T) (*Hub, *index.Index) {
	t.Helper()
	dir := t.TempDir()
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
	t.Cleanup(func() { _ = h.Close() })
	for _, p := range []string{"tillr", "flapboard"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: p, Actor: "project:" + p + "/agent"}); err != nil {
			t.Fatalf("AdoptProject %s: %v", p, err)
		}
	}
	return h, idx
}

// TestRepingWithMetadataEditDoesNotWakeDutyWithoutRule proves that an explicit reping combined with a
// priority edit and no status change does not put the pinged project into the ticket.updated duty list.
// Only a matching metadata:true rule delivers a metadata-only update in project-duty mode (D-AL3).
func TestRepingWithMetadataEditDoesNotWakeDutyWithoutRule(t *testing.T) {
	t.Parallel()
	h, idx := newDutyTestHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "tillr", Title: "Reping", Actor: "project:tillr/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{AddWatchers: []string{"project:flapboard/agent"}, Actor: "project:flapboard/agent"}); err != nil {
		t.Fatalf("UpdateTicket watch: %v", err)
	}
	prio := "high"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Priority: &prio, Reping: true, Actor: "project:tillr/agent"}); err != nil {
		t.Fatalf("UpdateTicket reping+priority: %v", err)
	}
	got, err := idx.EventsSince(0, index.EventFilter{ForProjects: []string{"flapboard"}})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	for _, ev := range got {
		if ev.Type == "ticket.updated" {
			t.Fatalf("flapboard woke on reping+priority metadata update without a metadata rule: %+v", ev)
		}
	}
}

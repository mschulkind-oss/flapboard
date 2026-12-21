package hub

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// TestStatusChangeSnapshotsDutyProjects proves the event-time duty snapshot: informational hops carry no
// recipients, while a filer terminal carries the filing project.
func TestStatusChangeSnapshotsDutyProjects(t *testing.T) {
	t.Parallel()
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
	defer func() { _ = h.Close() }()
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "tillr", Actor: "project:tillr/agent"}); err != nil {
		t.Fatalf("AdoptProject tillr: %v", err)
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "tillr", Title: "Snapshot", Actor: "project:flapboard/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	setStatus := func(status string) {
		t.Helper()
		if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: &status, Actor: "project:tillr/agent"}); err != nil {
			t.Fatalf("UpdateTicket %s: %v", status, err)
		}
	}
	duty := func() []string {
		t.Helper()
		evs, err := idx.EventsSince(0, index.EventFilter{})
		if err != nil {
			t.Fatalf("EventsSince: %v", err)
		}
		last := evs[len(evs)-1]
		if last.Type != "ticket.status_changed" {
			t.Fatalf("last event type = %q, want ticket.status_changed", last.Type)
		}
		raw, _ := last.Payload[index.DutyProjectsKey].([]any)
		var got []string
		for _, v := range raw {
			if s, ok := v.(string); ok {
				got = append(got, s)
			}
		}
		return got
	}

	setStatus("triaged")
	if got := duty(); len(got) != 0 {
		t.Fatalf("open->triaged duty_projects = %v, want none", got)
	}
	setStatus("resolved")
	if got := duty(); !slices.Equal(got, []string{"flapboard"}) {
		t.Fatalf("resolved duty_projects = %v, want [flapboard]", got)
	}

	// Replay parity: the indexed replay and a live Matches decision agree on every stored event.
	f := index.EventFilter{ForProjects: []string{"flapboard"}}
	replay, err := idx.EventsSince(0, f)
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	all, err := idx.EventsSince(0, index.EventFilter{})
	if err != nil {
		t.Fatalf("EventsSince all: %v", err)
	}
	var live []int64
	for _, ev := range all {
		if f.Matches(ev) {
			live = append(live, ev.Seq)
		}
	}
	var replayed []int64
	for _, ev := range replay {
		replayed = append(replayed, ev.Seq)
	}
	if !slices.Equal(replayed, live) {
		t.Fatalf("replay seqs %v != live Matches seqs %v", replayed, live)
	}
}

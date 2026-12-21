//go:build !bridge_only

package index

import (
	"slices"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// wcTicket builds a terminal ticket filed by reporter and watched by watchers, with an optional
// canonical terminal-transition timestamp.
func wcTicket(id, status, project, reporter string, watchers []string, terminal *time.Time) model.Ticket {
	tk := tgDepTicket(id, nil, nil, nil)
	tk.Project = project
	tk.Status = status
	tk.Reporter = reporter
	tk.Watchers = watchers
	tk.TerminalChangedAt = terminal
	return tk
}

// wcIdx opens an index with a managed board "tillr" and an external board "ext" adopted.
func wcIdx(t *testing.T) *Index {
	t.Helper()
	idx := tgSubIdx(t)
	for _, p := range []model.Project{{Slug: "tillr", Type: model.BoardTypeManaged}, {Slug: "ext", Type: model.BoardTypeExternal}} {
		if err := idx.UpsertProject(p); err != nil {
			t.Fatalf("UpsertProject %s: %v", p.Slug, err)
		}
	}
	return idx
}

func wcAttention(t *testing.T, idx *Index, forProjects []string) map[string]string {
	t.Helper()
	items, err := idx.ListAttention(forProjects, false)
	if err != nil {
		t.Fatalf("ListAttention: %v", err)
	}
	out := make(map[string]string)
	for _, it := range items {
		out[it.ForProject+"/"+it.TicketID] = it.Reason
	}
	return out
}

func wcAt(d time.Duration) *time.Time {
	ts := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).Add(d)
	return &ts
}

func TestWatchedClosedManagedAndExternalStatusesSurfaceForFiler(t *testing.T) {
	idx := wcIdx(t)
	for _, status := range []string{"resolved", "wontfix", "closed"} {
		tgUpsert(t, idx, wcTicket("M-"+status, status, "tillr", "project:alpha/agent", nil, wcAt(time.Hour)), model.Event{})
	}
	for _, status := range []string{"upstreamed", "resolved", "dismissed"} {
		tgUpsert(t, idx, wcTicket("X-"+status, status, "ext", "project:alpha/agent", nil, wcAt(time.Hour)), model.Event{})
	}
	got := wcAttention(t, idx, []string{"alpha"})
	for _, id := range []string{"M-resolved", "M-wontfix", "M-closed", "X-upstreamed", "X-resolved", "X-dismissed"} {
		if got["alpha/"+id] != "watched_closed" {
			t.Fatalf("%s: want watched_closed, got %q (all %v)", id, got["alpha/"+id], got)
		}
	}
}

func TestWatchedClosedRejectsStatusFromOtherBoardType(t *testing.T) {
	idx := wcIdx(t)
	// Managed board must not grant filer action for external-only terminal statuses.
	for _, status := range []string{"upstreamed", "dismissed"} {
		tgUpsert(t, idx, wcTicket("M-"+status, status, "tillr", "project:alpha/agent", nil, wcAt(time.Hour)), model.Event{})
	}
	// External board must not grant filer action for managed-only terminal statuses.
	for _, status := range []string{"closed", "wontfix"} {
		tgUpsert(t, idx, wcTicket("X-"+status, status, "ext", "project:alpha/agent", nil, wcAt(time.Hour)), model.Event{})
	}
	got := wcAttention(t, idx, []string{"alpha"})
	if len(got) != 0 {
		t.Fatalf("cross-board terminal statuses must not surface watched_closed: %v", got)
	}
	// The blocker-aware path agrees.
	items, err := idx.ListAttentionWithBlockerFilter([]string{"alpha"}, false, func(string) bool { return true })
	if err != nil {
		t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("blocker-aware path surfaced cross-board closure: %+v", items)
	}
}

func TestWatchedClosedEligibilityFilerWatcherOnly(t *testing.T) {
	idx := wcIdx(t)
	// Owner-only (project tillr, filed by alpha) with no watcher link for beta.
	tgUpsert(t, idx, wcTicket("O-1", "resolved", "ext", "project:alpha/agent", nil, wcAt(time.Hour)), model.Event{})
	// beta watches it: eligible through the watcher path.
	tgUpsert(t, idx, wcTicket("W-1", "resolved", "tillr", "project:alpha/agent", []string{"beta"}, wcAt(time.Hour)), model.Event{})
	got := wcAttention(t, idx, []string{"beta"})
	if _, ok := got["beta/O-1"]; ok {
		t.Fatalf("owner beta, neither filer nor watcher, must not surface: %v", got)
	}
	if got["beta/W-1"] != "watched_closed" {
		t.Fatalf("watcher beta must surface W-1: %v", got)
	}
	// Unrelated project gamma sees neither.
	if g := wcAttention(t, idx, []string{"gamma"}); len(g) != 0 {
		t.Fatalf("unrelated project must see nothing: %v", g)
	}
}

func TestWatchedClosedLegacyTimestampAndNonTerminalDoNotQualify(t *testing.T) {
	idx := wcIdx(t)
	tgUpsert(t, idx, wcTicket("L-1", "resolved", "tillr", "project:alpha/agent", nil, nil), model.Event{})
	tgUpsert(t, idx, wcTicket("N-1", "paused", "tillr", "project:alpha/agent", nil, wcAt(time.Hour)), model.Event{})
	got := wcAttention(t, idx, []string{"alpha"})
	if len(got) != 0 {
		t.Fatalf("legacy terminal without timestamp and non-terminal must not surface: %v", got)
	}
}

func TestWatchedClosedAckClearsAndNeverResurfacesOnMetadataOrReindex(t *testing.T) {
	idx := wcIdx(t)
	tk := wcTicket("A-1", "closed", "tillr", "project:alpha/agent", []string{"beta"}, wcAt(time.Hour))
	tgUpsert(t, idx, tk, model.Event{})
	if got := wcAttention(t, idx, []string{"alpha"}); got["alpha/A-1"] != "watched_closed" {
		t.Fatalf("filer should see closure before ack: %v", got)
	}

	// Ack by alpha at a time after the terminal transition clears it for alpha only.
	acked := tk
	acked.AckedBy = map[string]string{"alpha": wcAt(2 * time.Hour).Format(time.RFC3339Nano)}
	tgUpsert(t, idx, acked, model.Event{Type: "ticket.acknowledged", Project: "alpha", TicketID: "A-1", Actor: "project:alpha/agent"})
	if got := wcAttention(t, idx, []string{"alpha"}); len(got) != 0 {
		t.Fatalf("ack must clear watched_closed for alpha: %v", got)
	}
	if got := wcAttention(t, idx, []string{"beta"}); got["beta/A-1"] != "watched_closed" {
		t.Fatalf("beta's watermark must be untouched by alpha's ack: %v", got)
	}

	// Post-ack metadata edit (priority/labels/updated_at) must not resurface it.
	meta := acked
	meta.Priority = "high"
	meta.Labels = []string{"x"}
	meta.UpdatedAt = *wcAt(3 * time.Hour)
	tgUpsert(t, idx, meta, model.Event{})
	if got := wcAttention(t, idx, []string{"alpha"}); len(got) != 0 {
		t.Fatalf("post-ack metadata edit resurfaced closure: %v", got)
	}

	// Delete/reindex cycle: rebuilding the same canonical ticket must not resurface it either.
	if _, _, err := idx.Rebuild(nil, []store.TicketBundle{{Ticket: meta}}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if got := wcAttention(t, idx, []string{"alpha"}); len(got) != 0 {
		t.Fatalf("delete/reindex resurfaced closure: %v", got)
	}

	// A later non-terminal -> terminal transition stamps a newer timestamp and surfaces again.
	reopened := meta
	reopened.Status = "in_progress"
	reopened.TerminalChangedAt = nil
	tgUpsert(t, idx, reopened, model.Event{})
	reclosed := reopened
	reclosed.Status = "closed"
	reclosed.TerminalChangedAt = wcAt(4 * time.Hour)
	reclosed.UpdatedAt = *wcAt(4 * time.Hour)
	tgUpsert(t, idx, reclosed, model.Event{})
	if got := wcAttention(t, idx, []string{"alpha"}); got["alpha/A-1"] != "watched_closed" {
		t.Fatalf("re-closure must surface again for alpha: %v", got)
	}
}

func TestWatchedClosedCommentStillFollowsExplicitPrecedence(t *testing.T) {
	idx := wcIdx(t)
	tk := wcTicket("C-1", "resolved", "tillr", "project:alpha/agent", nil, wcAt(time.Hour))
	tgUpsert(t, idx, tk, model.Event{})
	c := model.Comment{ID: "c1", TicketID: "C-1", Author: "project:beta/agent", To: []string{"alpha"}, Body: "@alpha reopen?", CreatedAt: *wcAt(2 * time.Hour)}
	if _, err := idx.AddCommentAndEvent(tk, c, model.Event{Type: "comment.created", Project: "beta", TicketID: "C-1", Actor: "project:beta/agent"}, ""); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if got := wcAttention(t, idx, []string{"alpha"}); got["alpha/C-1"] != "targeted_comment" {
		t.Fatalf("explicit targeted comment must keep its precedence: %v", got)
	}
}

func TestWatchedClosedBlockerAwarePathAgrees(t *testing.T) {
	idx := wcIdx(t)
	tgUpsert(t, idx, wcTicket("B-1", "dismissed", "ext", "project:alpha/agent", nil, wcAt(time.Hour)), model.Event{})
	items, err := idx.ListAttentionWithBlockerFilter([]string{"alpha"}, false, func(string) bool { return true })
	if err != nil {
		t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
	}
	var reasons []string
	for _, it := range items {
		reasons = append(reasons, it.TicketID+":"+it.Reason)
	}
	if !slices.Contains(reasons, "B-1:watched_closed") {
		t.Fatalf("blocker-aware path must surface watched_closed: %v", reasons)
	}
}

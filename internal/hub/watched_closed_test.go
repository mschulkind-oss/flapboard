//go:build !bridge_only

package hub

import (
	"testing"
	"time"
)

// wcAttentionReasons maps ticket ID to attention reason for one duty project.
func wcAttentionReasons(t *testing.T, h *Hub, project string) map[string]string {
	t.Helper()
	items, err := h.ListAttention([]string{project}, false)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string)
	for _, it := range items {
		out[it.TicketID] = it.Reason
	}
	return out
}

func TestWatchedClosedAckClearsAndStaysClearedThroughEdits(t *testing.T) {
	dir := t.TempDir()
	h := openWatchRulesHub(t, dir)
	t.Cleanup(func() { _ = h.Close() })
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "human"}); err != nil {
			t.Fatal(err)
		}
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alpha", AddWatchers: []string{"beta"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alpha", Status: watchStrPtr("resolved")}); err != nil {
		t.Fatal(err)
	}
	// Filer alpha and watcher beta surface the closure; unrelated gamma does not.
	for _, p := range []string{"alpha", "beta"} {
		if got := wcAttentionReasons(t, h, p)[tk.ID]; got != "watched_closed" {
			t.Fatalf("%s: want watched_closed, got %q", p, got)
		}
	}
	if got := wcAttentionReasons(t, h, "gamma"); len(got) != 0 {
		t.Fatalf("unrelated gamma sees %v", got)
	}

	// alpha acknowledges (revision-less): alpha is cleared, beta's watermark is untouched.
	if _, err := h.AckTicket(tk.ID, "alpha", "alpha"); err != nil {
		t.Fatalf("AckTicket: %v", err)
	}
	if got := wcAttentionReasons(t, h, "alpha")[tk.ID]; got != "" {
		t.Fatalf("alpha ack did not clear: %q", got)
	}
	if got := wcAttentionReasons(t, h, "beta")[tk.ID]; got != "watched_closed" {
		t.Fatalf("beta lost closure after alpha ack: %q", got)
	}

	// Post-ack metadata edit, drop-and-reindex cycle, and an ordinary comment rewrite must not resurface it for alpha.
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alpha", Priority: watchStrPtr("urgent"), AddLabels: []string{"later"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{Actor: "project:gamma/agent", Body: "ordinary rewrite"}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if got := wcAttentionReasons(t, h, "alpha")[tk.ID]; got != "" {
		t.Fatalf("post-ack metadata/reindex/rewrite resurfaced closure for alpha: %q", got)
	}
	if got := wcAttentionReasons(t, h, "beta")[tk.ID]; got != "watched_closed" {
		t.Fatalf("beta lost closure after rewrites: %q", got)
	}

	// A later non-terminal -> terminal transition stamps a newer timestamp and surfaces again for alpha.
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alpha", Status: watchStrPtr("in_progress")}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alpha", Status: watchStrPtr("closed")}); err != nil {
		t.Fatal(err)
	}
	if got := wcAttentionReasons(t, h, "alpha")[tk.ID]; got != "watched_closed" {
		t.Fatalf("re-closure must surface again for alpha: %q", got)
	}
}

func TestWatchedClosedSurvivesIndexDropAndReindex(t *testing.T) {
	dir := t.TempDir()
	h := openWatchRulesHub(t, dir)
	for _, slug := range []string{"alpha", "beta"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "human"}); err != nil {
			t.Fatal(err)
		}
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alpha", Status: watchStrPtr("resolved")}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.AckTicket(tk.ID, "alpha", "alpha"); err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	// Delete the ephemeral index and reopen: rebuilt from ticket.md, alpha stays cleared.
	dropIndexFiles(t, dir)
	h = openWatchRulesHub(t, dir)
	t.Cleanup(func() { _ = h.Close() })
	if got := wcAttentionReasons(t, h, "alpha")[tk.ID]; got != "" {
		t.Fatalf("drop/reindex resurfaced acked closure: %q", got)
	}
}

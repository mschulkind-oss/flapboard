//go:build !bridge_only

package hub

import (
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func newWatchRulesHub(t *testing.T) *Hub {
	t.Helper()
	dir := t.TempDir()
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
	t.Cleanup(func() { _ = h.Close() })
	for _, slug := range []string{"alpha", "beta"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "human"}); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

func TestWatchOnFilingActorPersistsAndIsNotWatchersEdit(t *testing.T) {
	h := newWatchRulesHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alice", WatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	if r := tk.WatcherRules["alice"]; !equalStrings(r.States, []string{"closed"}) {
		t.Fatalf("filing actor rule = %#v", tk.WatcherRules)
	}
	if len(tk.Watchers) != 1 || tk.Watchers[0] != "alice" {
		t.Fatalf("watch_on changed flat watchers: %v", tk.Watchers)
	}
	// Editing watchers must not create or alter rule state.
	up, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "bob", AddWatchers: []string{"carol"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(up.WatcherRules) != 1 || !equalStrings(up.WatcherRules["alice"].States, []string{"closed"}) {
		t.Fatalf("watchers edit altered rules: %#v", up.WatcherRules)
	}
	if _, ok := up.WatcherRules["carol"]; ok {
		t.Fatal("flat watcher became a rule subscriber")
	}
}

func TestWatchOnMultipleSubscribersAddRemoveAndNoop(t *testing.T) {
	h := newWatchRulesHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	up, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", WatchOn: []string{"closed", "CLOSED"}})
	if err != nil {
		t.Fatal(err)
	}
	up, err = h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "bob", WatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(up.WatcherRules["alice"].States, []string{"closed"}) || !equalStrings(up.WatcherRules["bob"].States, []string{"closed"}) {
		t.Fatalf("multiple subscribers = %#v", up.WatcherRules)
	}
	// Idempotent repeat adds nothing.
	again, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", WatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(again.WatcherRules["alice"].States, []string{"closed"}) {
		t.Fatalf("repeat watch duplicated state: %#v", again.WatcherRules)
	}
	gone, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "bob", UnwatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := gone.WatcherRules["bob"]; ok {
		t.Fatalf("empty entry not removed: %#v", gone.WatcherRules)
	}
	if _, ok := gone.WatcherRules["alice"]; !ok {
		t.Fatal("unwatch by bob removed alice")
	}
	// Unwatching a state that is not subscribed is a no-op.
	noop, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "bob", UnwatchOn: []string{"resolved"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(noop.WatcherRules) != 1 {
		t.Fatalf("no-op unwatch changed rules: %#v", noop.WatcherRules)
	}
}

func TestWatchOnMalformedRefusedBeforeIndexEffect(t *testing.T) {
	h := newWatchRulesHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	seqBefore, err := h.HeadSeq()
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range []UpdateTicketInput{
		{Actor: "bob", WatchOn: []string{"bogus"}},
		{Actor: "bob", WatchOn: []string{"  "}},
		{Actor: "bob", UnwatchOn: []string{"nope"}},
	} {
		if _, err := h.UpdateTicket(tk.ID, in); err == nil {
			t.Fatalf("malformed watch_on %+v accepted", in)
		}
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "Bad", Actor: "alice", WatchOn: []string{"bogus"}}); err == nil {
		t.Fatal("malformed create watch_on accepted")
	}
	got, _, err := h.Store().GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.WatcherRules) != 0 {
		t.Fatalf("refused update persisted rules: %#v", got.WatcherRules)
	}
	seqAfter, err := h.HeadSeq()
	if err != nil {
		t.Fatal(err)
	}
	if seqAfter != seqBefore {
		t.Fatalf("refused writes emitted events: %d -> %d", seqBefore, seqAfter)
	}
}

func TestWatchOnSurvivesOrdinaryWritesMoveRenameAckReindex(t *testing.T) {
	h := newWatchRulesHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alice", WatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	check := func(stage string, got model.Ticket) {
		t.Helper()
		if !equalStrings(got.WatcherRules["alice"].States, []string{"closed"}) {
			t.Fatalf("%s dropped watcher rules: %#v", stage, got.WatcherRules)
		}
	}
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "hi", Actor: "bob"}); err != nil {
		t.Fatal(err)
	}
	got, _, err := h.Store().GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	check("comment", got)
	if got, err = h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", Slug: watchStrPtr("renamed-slug")}); err != nil {
		t.Fatal(err)
	}
	check("rename", got)
	if _, err := h.AckTicket(tk.ID, "alice", ""); err != nil {
		t.Fatal(err)
	}
	got, _, err = h.Store().GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	check("ack", got)
	_, moved, err := h.MoveTicket(tk.ID, MoveTicketInput{TargetProject: "beta", Actor: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	check("move", moved)
	if _, _, err := h.Reindex(); err != nil {
		t.Fatal(err)
	}
	got, _, err = h.Store().GetTicket(moved.ID)
	if err != nil {
		t.Fatal(err)
	}
	check("reindex", got)
}

func TestWatchOnTerminalMetadataStableAcrossRewrites(t *testing.T) {
	h := newWatchRulesHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alice", WatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	closed, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", Status: watchStrPtr("closed")})
	if err != nil {
		t.Fatal(err)
	}
	if closed.TerminalChangedAt == nil {
		t.Fatal("terminal transition not stamped")
	}
	again, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", WatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	if again.TerminalChangedAt == nil || !again.TerminalChangedAt.Equal(*closed.TerminalChangedAt) {
		t.Fatalf("watch_on rewrite changed terminal stamp: %v", again.TerminalChangedAt)
	}
}

func watchStrPtr(s string) *string { return &s }

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestWatchOnNoopRuleUpdateWritesNothing(t *testing.T) {
	h := newWatchRulesHub(t)
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alice", WatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	before, _, err := h.Store().GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Re-adding an existing subscription and removing an absent one change nothing.
	got, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "alice", WatchOn: []string{"closed"}, UnwatchOn: []string{"resolved"}})
	if err != nil {
		t.Fatal(err)
	}
	after, _, err := h.Store().GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("no-op rule update bumped UpdatedAt: %v -> %v", before.UpdatedAt, after.UpdatedAt)
	}
	if !equalStrings(got.WatcherRules["alice"].States, []string{"closed"}) {
		t.Fatalf("no-op returned rules = %#v", got.WatcherRules)
	}
}

func TestWatchOnValidatesRemovalAgainstEffectiveBoardAndPreservesAcrossMove(t *testing.T) {
	h := newWatchRulesHub(t)
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "ext", Type: model.BoardTypeExternal, Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alice", WatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	_, moved, err := h.MoveTicket(tk.ID, MoveTicketInput{TargetProject: "ext", Actor: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	// "closed" is not a state on the external board: a removal naming it is refused and writes nothing.
	if _, err := h.UpdateTicket(moved.ID, UpdateTicketInput{Actor: "alice", UnwatchOn: []string{"closed"}}); err == nil {
		t.Fatal("removal of a state foreign to the effective board was accepted")
	}
	pre, _, err := h.Store().GetTicket(moved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(pre.WatcherRules["alice"].States, []string{"closed"}) {
		t.Fatalf("refused removal changed rules: %#v", pre.WatcherRules)
	}
	// Unrelated writes after the cross-board move still succeed and keep the source-board rule.
	got, err := h.UpdateTicket(moved.ID, UpdateTicketInput{Actor: "bob", AddWatchers: []string{"carol"}})
	if err != nil {
		t.Fatalf("unrelated write after move failed: %v", err)
	}
	if !equalStrings(got.WatcherRules["alice"].States, []string{"closed"}) {
		t.Fatalf("unrelated write dropped source-board rule: %#v", got.WatcherRules)
	}
}

// A subscriber whose carried-over source-board state survives a cross-board move can still add a
// valid destination-board state; only the newly requested state is validated.
func TestWatchOnSameSubscriberAddsDestinationStateAfterCrossBoardMove(t *testing.T) {
	h := newWatchRulesHub(t)
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "ext", Type: model.BoardTypeExternal, Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "T", Actor: "alice", WatchOn: []string{"closed"}})
	if err != nil {
		t.Fatal(err)
	}
	_, moved, err := h.MoveTicket(tk.ID, MoveTicketInput{TargetProject: "ext", Actor: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := h.UpdateTicket(moved.ID, UpdateTicketInput{Actor: "alice", WatchOn: []string{"resolved"}})
	if err != nil {
		t.Fatalf("same subscriber could not add a valid destination state after move: %v", err)
	}
	if !equalStrings(got.WatcherRules["alice"].States, []string{"closed", "resolved"}) {
		t.Fatalf("carried and added states not both kept: %#v", got.WatcherRules)
	}
	// Adding a state foreign to the destination board is still refused.
	if _, err := h.UpdateTicket(moved.ID, UpdateTicketInput{Actor: "alice", WatchOn: []string{"in_progress"}}); err == nil {
		t.Fatal("foreign destination state accepted")
	}
}

//go:build !bridge_only

package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func newWatchRulesStore(t *testing.T) (*MarkdownStore, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "proj", Type: model.BoardTypeManaged}); err != nil {
		t.Fatal(err)
	}
	return st, dir
}

func watchRulesTicket(t *testing.T, st *MarkdownStore, rules map[string]model.WatcherRule) model.Ticket {
	t.Helper()
	tk, err := st.CreateTicket(model.Ticket{Project: "proj", Kind: "bug", Title: "Rules", Reporter: "alice", WatcherRules: rules})
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestWatcherRulesPersistNormalizedOnCreate(t *testing.T) {
	st, _ := newWatchRulesStore(t)
	tk := watchRulesTicket(t, st, map[string]model.WatcherRule{
		" alice ": {States: []string{" Closed ", "closed"}},
		"bob":     {},
	})
	if len(tk.WatcherRules) != 1 || !equalStrings(tk.WatcherRules["alice"].States, []string{"closed"}) {
		t.Fatalf("created rules = %#v", tk.WatcherRules)
	}
	got, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !equalStrings(got.WatcherRules["alice"].States, []string{"closed"}) || len(got.WatcherRules) != 1 {
		t.Fatalf("persisted rules = %#v", got.WatcherRules)
	}
}

func TestWatcherRuleMalformedRejectedBeforeWrite(t *testing.T) {
	st, dir := newWatchRulesStore(t)
	tk := watchRulesTicket(t, st, map[string]model.WatcherRule{"alice": {States: []string{"closed"}}})
	path := filepath.Join(dir, "proj", tk.DisplayID(), "ticket.md")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.UpdateTicket(tk.ID, func(t *model.Ticket) error {
		t.WatcherRules["bob"] = model.WatcherRule{States: []string{"bogus"}}
		return nil
	})
	if err == nil {
		t.Fatal("unknown state accepted")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("refused update still rewrote ticket.md")
	}
	if _, err := st.CreateTicket(model.Ticket{Project: "proj", Kind: "bug", Title: "Bad", Reporter: "alice",
		WatcherRules: map[string]model.WatcherRule{"alice": {States: []string{""}}}}); err == nil {
		t.Fatal("blank state accepted on create")
	}
}

func TestWatcherRuleTerminalChangedAtOnlyOnRealTransition(t *testing.T) {
	st, _ := newWatchRulesStore(t)
	tk := watchRulesTicket(t, st, nil)
	if tk.TerminalChangedAt != nil {
		t.Fatal("create set terminal_changed_at")
	}
	setStatus := func(status string) model.Ticket {
		t.Helper()
		out, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error { t.Status = status; return nil })
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	closed := setStatus("closed")
	if closed.TerminalChangedAt == nil {
		t.Fatal("open->closed did not stamp terminal_changed_at")
	}
	stamp := *closed.TerminalChangedAt
	time.Sleep(1100 * time.Millisecond)
	again := setStatus("closed")
	if again.TerminalChangedAt == nil || !again.TerminalChangedAt.Equal(stamp) {
		t.Fatalf("closed->closed changed stamp: %v -> %v", stamp, again.TerminalChangedAt)
	}
	titled, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error { t.Title = "Renamed"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if titled.TerminalChangedAt == nil || !titled.TerminalChangedAt.Equal(stamp) {
		t.Fatalf("ordinary rewrite changed stamp: %v", titled.TerminalChangedAt)
	}
	reopened := setStatus("open")
	if reopened.TerminalChangedAt == nil || !reopened.TerminalChangedAt.Equal(stamp) {
		t.Fatalf("reopen cleared or changed stamp: %v", reopened.TerminalChangedAt)
	}
}

func TestWatcherRulesSurviveOrdinaryRewriteAndCompareUnequalToWatchers(t *testing.T) {
	st, _ := newWatchRulesStore(t)
	tk := watchRulesTicket(t, st, map[string]model.WatcherRule{"alice": {States: []string{"closed"}, Metadata: true}})
	out, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error { t.Body = "edited"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	if r := out.WatcherRules["alice"]; !equalStrings(r.States, []string{"closed"}) || !r.Metadata {
		t.Fatalf("rule lost on rewrite: %#v", out.WatcherRules)
	}
	if len(out.Watchers) != 0 {
		t.Fatalf("rules leaked into flat watchers: %v", out.Watchers)
	}
}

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

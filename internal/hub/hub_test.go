package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestHubPubSubIdempotencyAndReindex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Projects: map[string]config.ProjectConfig{
			"home": {Kinds: []string{"chore", "errand"}},
		},
	}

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

	// Adopt tillr before filing into it.
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "tillr", DisplayName: "tillr"}); err != nil {
		t.Fatalf("AdoptProject tillr: %v", err)
	}

	// File untargeted ticket -> inbox, then adopt polyclav pulling it from inbox.
	inboxTk, _, err := h.CreateTicket(CreateTicketInput{
		Kind:  "feature",
		Title: "Polyclav MIDI routing",
		Body:  "Needs @polyclav support",
		Actor: "consumer/agent",
	})
	if err != nil || inboxTk.Project != "inbox" || inboxTk.ID != "INBOX-1" {
		t.Fatalf("CreateTicket inbox: tk=%+v err=%v", inboxTk, err)
	}
	_, movedList, err := h.AdoptProject(AdoptProjectInput{
		Slug:           "polyclav",
		DisplayName:    "Polyclav",
		FromInboxQuery: "MIDI",
		Actor:          "triage/agent",
	})
	if err != nil || len(movedList) != 1 || movedList[0].ID != "POLYCLAV-1" {
		t.Fatalf("AdoptProject --from-inbox: moved=%+v err=%v", movedList, err)
	}
	resolvedByAlias, _, err := h.GetTicket("INBOX-1", "")
	if err != nil || resolvedByAlias.ID != "POLYCLAV-1" {
		t.Fatalf("GetTicket alias INBOX-1: got=%+v err=%v", resolvedByAlias, err)
	}

	// Idempotent ticket creation.
	t1, replayed, err := h.CreateTicket(CreateTicketInput{
		Project:        "tillr",
		Kind:           "bug",
		Title:          "Watch drops events",
		Body:           "Details here",
		Actor:          "consumer/agent",
		IdempotencyKey: "gw:letter-1",
	})
	if err != nil || replayed {
		t.Fatalf("CreateTicket 1: replayed=%v err=%v", replayed, err)
	}
	t1Dup, replayed, err := h.CreateTicket(CreateTicketInput{
		Project:        "tillr",
		Kind:           "bug",
		Title:          "Watch drops events",
		Body:           "Details here",
		Actor:          "consumer/agent",
		IdempotencyKey: "gw:letter-1",
	})
	if err != nil || !replayed || t1Dup.ID != t1.ID {
		t.Fatalf("expected idempotent replay of %s, got id=%s replayed=%v err=%v", t1.ID, t1Dup.ID, replayed, err)
	}

	// Subscribe with catch-up from seq 0, then verify live delivery.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := h.Subscribe(ctx, index.EventFilter{Projects: []string{"tillr"}}, h.Epoch(), 0, true)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	if len(sub.Replay) != 1 || sub.Replay[0].Type != "ticket.created" {
		t.Fatalf("expected 1 replayed ticket.created event, got %+v", sub.Replay)
	}

	status := "triaged"
	if _, err := h.UpdateTicket(t1.DisplayID(), UpdateTicketInput{
		Status: &status,
		Actor:  "upstream/agent",
	}); err != nil {
		t.Fatalf("UpdateTicket: %v", err)
	}

	select {
	case ev := <-sub.Live:
		if ev.Type != "ticket.status_changed" || ev.Status != "triaged" {
			t.Fatalf("unexpected live event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for live event")
	}

	// Simulate deleting SQLite DB and restarting from canonical Markdown store.
	_ = h.Close()
	if err := os.Remove(cfg.DBPath); err != nil {
		t.Fatalf("remove db: %v", err)
	}
	idx2, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	h2, err := New(cfg, st, idx2)
	if err != nil {
		t.Fatalf("hub.New after DB wipe: %v", err)
	}
	defer func() { _ = h2.Close() }()

	got, _, err := h2.GetTicket("tillr-1", "")
	if err != nil {
		t.Fatalf("GetTicket after DB wipe: %v", err)
	}
	if got.Status != "triaged" || got.Title != "Watch drops events" {
		t.Fatalf("unexpected ticket after rebuild: %+v", got)
	}
}

func TestHubThreadedCommentsAndProjectMetadata(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}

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

	adopted, _, err := h.AdoptProject(AdoptProjectInput{
		Slug:        "yolo-jail",
		DisplayName: "Yolo Jail",
		Description: "Podman sandbox runner",
		Repo:        "github.com/mschulkind-oss/yolo-jail",
		Keywords:    []string{"sandbox", "containers"},
		Metadata:    map[string]string{"owner": "platform"},
		Actor:       "project:yolo-jail/agent",
	})
	if err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	if adopted.Repo != "github.com/mschulkind-oss/yolo-jail" {
		t.Fatalf("adopted = %+v", adopted)
	}

	newDesc := "Podman & macOS sandbox runner"
	updatedProj, err := h.UpdateProject("yolo-jail", UpdateProjectInput{
		Description: &newDesc,
		AddKeywords: []string{"loopholes"},
		SetMetadata: map[string]string{"lang": "go"},
		Actor:       "project:yolo-jail/agent",
	})
	if err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}
	if updatedProj.Metadata["lang"] != "go" {
		t.Fatalf("updatedProj = %+v", updatedProj)
	}

	hits, err := h.SearchProjectSummaries("loopholes go")
	if err != nil || len(hits) != 1 || hits[0].Slug != "yolo-jail" {
		t.Fatalf("SearchProjectSummaries(loopholes go) = %+v, err=%v", hits, err)
	}

	tk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "yolo-jail",
		Kind:    "discussion",
		Title:   "HTTP broker design",
		Actor:   "project:flapboard/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	_, c1, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "Option A vs B", Actor: "a"})
	if err != nil {
		t.Fatalf("AddComment c1: %v", err)
	}
	_, c2, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "Prefer Option A", ParentID: c1.ID, Actor: "b"})
	if err != nil {
		t.Fatalf("AddComment c2: %v", err)
	}
	_, c3, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "Agreed on SSE flush", ParentID: c2.ID, Actor: "a"})
	if err != nil {
		t.Fatalf("AddComment c3: %v", err)
	}
	if c3.ParentID != "c2" {
		t.Fatalf("c3.ParentID = %q, want c2", c3.ParentID)
	}

	_, resolved, err := h.SetCommentResolved(tk.ID, c2.ID, ResolveCommentInput{Resolved: true, Actor: "b"})
	if err != nil || !resolved.Resolved || resolved.ResolvedBy != "b" {
		t.Fatalf("SetCommentResolved true: %+v err=%v", resolved, err)
	}
	_, reopened, err := h.SetCommentResolved(tk.ID, c2.ID, ResolveCommentInput{Resolved: false, Actor: "a"})
	if err != nil || reopened.Resolved {
		t.Fatalf("SetCommentResolved false: %+v err=%v", reopened, err)
	}
}

func TestHubWatchersAutoWatchAndExplicitUpdate(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: "secret"}},
	}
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

	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "alpha", Actor: "admin"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}

	// Filing auto-adds reporter to Watchers.
	tk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "alpha",
		Kind:    "bug",
		Title:   "Auto-watch check",
		Actor:   "project:beta/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if !slices.Equal(tk.Watchers, []string{"project:beta/agent"}) {
		t.Fatalf("CreateTicket watchers = %v, want [project:beta/agent]", tk.Watchers)
	}

	// Commenting auto-adds author; commenting with NoWatch does not.
	tk, _, _, err = h.AddComment(tk.ID, AddCommentInput{Body: "Triaging", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if !slices.Equal(tk.Watchers, []string{"project:beta/agent", "project:alpha/agent"}) {
		t.Fatalf("AddComment watchers = %v", tk.Watchers)
	}

	tk, _, _, err = h.AddComment(tk.ID, AddCommentInput{Body: "Drive-by note", Actor: "observer", NoWatch: true})
	if err != nil {
		t.Fatalf("AddComment no_watch: %v", err)
	}
	if slices.Contains(tk.Watchers, "observer") {
		t.Fatalf("expected observer not to be added with NoWatch=true, got %v", tk.Watchers)
	}

	// Explicit add/remove watchers.
	tk, err = h.UpdateTicket(tk.ID, UpdateTicketInput{
		AddWatchers:    []string{"project:gamma/agent"},
		RemoveWatchers: []string{"project:beta/agent"},
		Actor:          "project:alpha/agent",
	})
	if err != nil {
		t.Fatalf("UpdateTicket watchers: %v", err)
	}
	if !slices.Equal(tk.Watchers, []string{"project:alpha/agent", "project:gamma/agent"}) {
		t.Fatalf("UpdateTicket watchers = %v", tk.Watchers)
	}

	// Reindex preserves watchers from canonical Markdown frontmatter.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	reloaded, _, err := h.GetTicket(tk.ID, "")
	if err != nil || !slices.Equal(reloaded.Watchers, []string{"project:alpha/agent", "project:gamma/agent"}) {
		t.Fatalf("after Reindex watchers = %v, err=%v", reloaded.Watchers, err)
	}
}

func TestProposedPriorityAndSeverityImmutability(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}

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

	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "alpha", Actor: "admin"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}

	created, _, err := h.CreateTicket(CreateTicketInput{
		Project:  "alpha",
		Kind:     "bug",
		Title:    "Filer proposes urgent blocker",
		Body:     "Unique search token xylophone",
		Priority: "urgent",
		Severity: "blocker",
		Actor:    "filer/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if created.Priority != "urgent" || created.ProposedPriority != "urgent" {
		t.Fatalf("created priority=%q proposed_priority=%q, want urgent/urgent", created.Priority, created.ProposedPriority)
	}
	if created.Severity != "blocker" || created.ProposedSeverity != "blocker" {
		t.Fatalf("created severity=%q proposed_severity=%q, want blocker/blocker", created.Severity, created.ProposedSeverity)
	}

	// Acceptor revises priority and severity during triage.
	newStatus := "triaged"
	newPrio := "normal"
	newSev := "minor"
	updated, err := h.UpdateTicket(created.ID, UpdateTicketInput{
		Status:   &newStatus,
		Priority: &newPrio,
		Severity: &newSev,
		Actor:    "acceptor/agent",
	})
	if err != nil {
		t.Fatalf("UpdateTicket: %v", err)
	}
	if updated.Priority != "normal" || updated.ProposedPriority != "urgent" {
		t.Fatalf("updated priority=%q proposed_priority=%q, want normal/urgent", updated.Priority, updated.ProposedPriority)
	}
	if updated.Severity != "minor" || updated.ProposedSeverity != "blocker" {
		t.Fatalf("updated severity=%q proposed_severity=%q, want minor/blocker", updated.Severity, updated.ProposedSeverity)
	}

	// Verify GetTicket, ListTickets, SearchTickets before and after Reindex.
	checkQueries := func(phase string) {
		t.Helper()
		got, _, err := h.GetTicket(created.ID, "")
		if err != nil {
			t.Fatalf("%s GetTicket: %v", phase, err)
		}
		if got.Priority != "normal" || got.ProposedPriority != "urgent" || got.Severity != "minor" || got.ProposedSeverity != "blocker" {
			t.Fatalf("%s GetTicket got %+v", phase, got)
		}

		listed, err := h.ListTickets(index.ListFilter{Projects: []string{"alpha"}})
		if err != nil || len(listed) != 1 {
			t.Fatalf("%s ListTickets: len=%d err=%v", phase, len(listed), err)
		}
		if listed[0].Priority != "normal" || listed[0].ProposedPriority != "urgent" || listed[0].Severity != "minor" || listed[0].ProposedSeverity != "blocker" {
			t.Fatalf("%s ListTickets[0] got %+v", phase, listed[0])
		}

		searched, err := h.SearchTickets("xylophone", index.ListFilter{Projects: []string{"alpha"}})
		if err != nil || len(searched) != 1 {
			t.Fatalf("%s SearchTickets: len=%d err=%v", phase, len(searched), err)
		}
		if searched[0].Priority != "normal" || searched[0].ProposedPriority != "urgent" || searched[0].Severity != "minor" || searched[0].ProposedSeverity != "blocker" {
			t.Fatalf("%s SearchTickets[0] got %+v", phase, searched[0])
		}
	}

	checkQueries("before Reindex")
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	checkQueries("after Reindex")
}

func TestProjectAdoptAndUpdatePublishEvents(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	sub, err := h.Subscribe(context.Background(), index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	if _, _, err := h.AdoptProject(AdoptProjectInput{
		Slug:        "beacon-cli",
		DisplayName: "Beacon CLI",
		Actor:       "project:beacon-cli/agent",
	}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}

	select {
	case ev := <-sub.Live:
		if ev.Type != "project.adopted" || ev.Project != "beacon-cli" {
			t.Fatalf("got event %+v, want project.adopted for beacon-cli", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for project.adopted event")
	}

	desc := "Updated description"
	if _, err := h.UpdateProject("beacon-cli", UpdateProjectInput{
		Description: &desc,
		Actor:       "project:beacon-cli/agent",
	}); err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}

	select {
	case ev := <-sub.Live:
		if ev.Type != "project.updated" || ev.Project != "beacon-cli" {
			t.Fatalf("got event %+v, want project.updated for beacon-cli", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for project.updated event")
	}
}

func TestAttentionDutyInlineMentionsAndReindex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{
			Slug:  slug,
			Actor: "project:" + slug + "/agent",
		}); err != nil {
			t.Fatalf("AdoptProject(%s): %v", slug, err)
		}
	}

	// 1. Alpha files a ticket on Beta -> Beta has incoming_open.
	tk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "beta",
		Kind:    "bug",
		Title:   "Cross-project handshake fails",
		Actor:   "project:alpha/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	items, err := h.ListAttention([]string{"beta"}, false)
	if err != nil {
		t.Fatalf("ListAttention(beta): %v", err)
	}
	if len(items) != 1 || items[0].Reason != "incoming_open" || items[0].TicketID != tk.ID {
		t.Fatalf("beta attention = %+v, want 1 incoming_open for %s", items, tk.ID)
	}

	// 2. Beta triages to needs_info and tags @gamma inline + mentions unknown @not-adopted.
	time.Sleep(1100 * time.Millisecond) // timestamps are truncated to 1s in MarkdownStore
	status := "needs_info"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{
		Status: &status,
		Actor:  "project:beta/agent",
	}); err != nil {
		t.Fatalf("UpdateTicket: %v", err)
	}
	updatedTk, c1, _, err := h.AddComment(tk.ID, AddCommentInput{
		Body:  "Need logs from alpha; cc @gamma (ignore @not-adopted and user@example.com)",
		Actor: "project:beta/agent",
	})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if len(c1.To) != 1 || c1.To[0] != "gamma" {
		t.Fatalf("comment.To = %v, want [gamma]", c1.To)
	}
	foundGammaWatch := false
	for _, w := range updatedTk.Watchers {
		if w == "project:gamma" {
			foundGammaWatch = true
		}
	}
	if !foundGammaWatch {
		t.Fatalf("expected project:gamma auto-added to watchers, got %v", updatedTk.Watchers)
	}

	// Gamma should see targeted_comment; Alpha should see needs_info_waiting!
	gammaItems, err := h.ListAttention([]string{"gamma"}, false)
	if err != nil {
		t.Fatalf("ListAttention(gamma): %v", err)
	}
	if len(gammaItems) != 1 || gammaItems[0].Reason != "targeted_comment" || gammaItems[0].LatestCommentID != c1.ID {
		t.Fatalf("gamma attention = %+v, want targeted_comment %s", gammaItems, c1.ID)
	}
	alphaItems, err := h.ListAttention([]string{"alpha"}, false)
	if err != nil {
		t.Fatalf("ListAttention(alpha): %v", err)
	}
	if len(alphaItems) != 1 || alphaItems[0].Reason != "needs_info_waiting" {
		t.Fatalf("alpha attention = %+v, want needs_info_waiting", alphaItems)
	}

	// 3. Reindex must preserve the exact attention queue from canonical Markdown!
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	gammaAfterReindex, err := h.ListAttention([]string{"gamma"}, false)
	if err != nil || len(gammaAfterReindex) != 1 || gammaAfterReindex[0].Reason != "targeted_comment" {
		t.Fatalf("gamma attention after reindex = %+v (err=%v)", gammaAfterReindex, err)
	}

	// 4. Gamma acks without commenting -> cleared for Gamma, still pending for Alpha.
	if _, err := h.AckTicket(tk.ID, "project:gamma/agent", ""); err != nil {
		t.Fatalf("AckTicket(gamma): %v", err)
	}
	gammaAfterAck, err := h.ListAttention([]string{"gamma"}, false)
	if err != nil {
		t.Fatalf("ListAttention(gamma) after ack: %v", err)
	}
	if len(gammaAfterAck) != 0 {
		t.Fatalf("expected gamma attention cleared after ack, got %+v", gammaAfterAck)
	}

	// 5. Subscribe with ForProjects: Gamma receives events on watched cross-project ticket,
	//    but self-authored events from gamma are suppressed.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := h.Subscribe(ctx, index.EventFilter{ForProjects: []string{"gamma"}}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	// Self event from gamma should be suppressed.
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{
		Body:  "Gamma self note",
		Actor: "project:gamma/agent",
	}); err != nil {
		t.Fatalf("AddComment(gamma): %v", err)
	}
	select {
	case ev := <-sub.Live:
		t.Fatalf("expected self-authored event from gamma to be suppressed, got %+v", ev)
	case <-time.After(100 * time.Millisecond):
	}

	// Event from beta on the watched ticket wakes gamma!
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{
		Body:  "Beta follow-up",
		Actor: "project:beta/agent",
	}); err != nil {
		t.Fatalf("AddComment(beta): %v", err)
	}
	select {
	case ev := <-sub.Live:
		if ev.Type != "comment.created" || ev.Actor != "project:beta/agent" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for cross-project watched event for gamma")
	}

	// 6. New cross-project ticket tagging @gamma in ticket body auto-watches gamma
	//    and surfaces in gamma's forced catch-up as targeted_ticket until acked.
	tk2, _, err := h.CreateTicket(CreateTicketInput{
		Project: "beta",
		Kind:    "feature",
		Title:   "Coordinate API change",
		Body:    "Hey @gamma please confirm schema compatibility",
		Actor:   "project:alpha/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket(tk2): %v", err)
	}
	gammaNew, err := h.ListAttention([]string{"gamma"}, false)
	if err != nil {
		t.Fatalf("ListAttention(gamma) for tk2: %v", err)
	}
	foundTargetedTicket := false
	for _, it := range gammaNew {
		if it.TicketID == tk2.ID && it.Reason == "targeted_ticket" {
			foundTargetedTicket = true
		}
	}
	if !foundTargetedTicket {
		t.Fatalf("expected targeted_ticket for %s in gamma attention, got %+v", tk2.ID, gammaNew)
	}
	if _, err := h.AckTicket(tk2.ID, "project:gamma/agent", ""); err != nil {
		t.Fatalf("AckTicket(tk2): %v", err)
	}
	gammaAfterTk2Ack, err := h.ListAttention([]string{"gamma"}, false)
	if err != nil {
		t.Fatalf("ListAttention(gamma) after tk2 ack: %v", err)
	}
	for _, it := range gammaAfterTk2Ack {
		if it.TicketID == tk2.ID {
			t.Fatalf("expected %s cleared after ack, still present: %+v", tk2.ID, it)
		}
	}
}

func TestExternalBoardTypeIsolationLifecycleAndReindex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	if _, _, err := h.AdoptProject(AdoptProjectInput{
		Slug:  "owned-app",
		Actor: "project:owned-app/agent",
	}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}

	// Refuses to shadow an existing managed project with --external.
	if _, _, err := h.CreateTicket(CreateTicketInput{
		Project:   "owned-app",
		BoardType: model.BoardTypeExternal,
		Title:     "Should fail",
		Actor:     "project:owned-app/agent",
	}); err == nil {
		t.Fatalf("expected error shadowing managed project with BoardType=external")
	}

	// Auto-creates external board on first report.
	extTk, _, err := h.CreateTicket(CreateTicketInput{
		Project:   "podman",
		BoardType: model.BoardTypeExternal,
		Repo:      "github.com/containers/podman",
		Kind:      "bug",
		Title:     "Rootless port forward stalls on reconnect",
		Actor:     "project:owned-app/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket(external): %v", err)
	}
	if extTk.Project != "podman" {
		t.Fatalf("extTk.Project = %q, want podman", extTk.Project)
	}

	// Excluded from global Concourse FlowStats, counted in ExternalSummary.
	fs, err := h.FlowStats("", "24h")
	if err != nil {
		t.Fatalf("FlowStats: %v", err)
	}
	if fs.Total != 0 || fs.Open != 0 {
		t.Fatalf("external ticket leaked into Concourse FlowStats: %+v", fs)
	}
	es, err := h.ExternalSummary()
	if err != nil {
		t.Fatalf("ExternalSummary: %v", err)
	}
	if es.SourceCount != 1 || es.OpenCount != 1 || es.TotalCount != 1 {
		t.Fatalf("ExternalSummary = %+v, want {1 1 1}", es)
	}

	// External board rejects managed-only statuses (e.g. triaged) and accepts upstreamed.
	badStatus := "triaged"
	if _, err := h.UpdateTicket(extTk.ID, UpdateTicketInput{Status: &badStatus, Actor: "human:matt"}); err == nil {
		t.Fatalf("expected error setting managed-only status 'triaged' on external board")
	}
	goodStatus := "upstreamed"
	if _, err := h.UpdateTicket(extTk.ID, UpdateTicketInput{Status: &goodStatus, Actor: "human:matt"}); err != nil {
		t.Fatalf("UpdateTicket(upstreamed): %v", err)
	}

	// Reindex preserves external board type and counts.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	esAfter, err := h.ExternalSummary()
	if err != nil {
		t.Fatalf("ExternalSummary after reindex: %v", err)
	}
	if esAfter.SourceCount != 1 || esAfter.OpenCount != 0 || esAfter.TotalCount != 1 {
		t.Fatalf("ExternalSummary after reindex = %+v, want {1 0 1}", esAfter)
	}
}

func TestAdoptPromotesExternalBoardToManaged(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	// 1. Another workspace files --external goldfish before goldfish adopts itself.
	tk, _, err := h.CreateTicket(CreateTicketInput{
		Project:   "goldfish",
		BoardType: model.BoardTypeExternal,
		Repo:      "https://github.com/mschulkind-oss/goldfish",
		Kind:      "bug",
		Title:     "Pre-adoption external bug",
		Actor:     "project:other/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket external: %v", err)
	}
	if tk.ID != "GOLDFISH-1" {
		t.Fatalf("id = %q, want GOLDFISH-1", tk.ID)
	}

	// Managed status is rejected while board is external.
	triaged := "triaged"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: &triaged, Actor: "project:goldfish/agent"}); err == nil {
		t.Fatalf("expected triaged to be rejected on external board")
	}

	// 2. Owning workspace runs adopt -> promotes external board to managed in place.
	promoted, _, err := h.AdoptProject(AdoptProjectInput{
		Slug:        "goldfish",
		DisplayName: "Goldfish",
		Description: "Memory tool",
		Repo:        "github.com/mschulkind-oss/goldfish",
		Keywords:    []string{"memory"},
		Metadata:    map[string]string{"feedback_style": "concise"},
		Actor:       "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("AdoptProject promote: %v", err)
	}
	if promoted.EffectiveType() != model.BoardTypeManaged {
		t.Fatalf("promoted type = %q, want managed", promoted.EffectiveType())
	}
	if promoted.DisplayName != "Goldfish" || promoted.Repo != "github.com/mschulkind-oss/goldfish" {
		t.Fatalf("promoted metadata = %+v", promoted)
	}

	// 3. Existing ticket is preserved and now accepts managed statuses.
	updated, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: &triaged, Actor: "project:goldfish/agent"})
	if err != nil {
		t.Fatalf("UpdateTicket(triaged) after promote: %v", err)
	}
	if updated.Status != "triaged" {
		t.Fatalf("status = %q, want triaged", updated.Status)
	}

	// External Shelf count drops to 0.
	es, err := h.ExternalSummary()
	if err != nil {
		t.Fatalf("ExternalSummary: %v", err)
	}
	if es.SourceCount != 0 || es.TotalCount != 0 {
		t.Fatalf("ExternalSummary after promote = %+v, want empty", es)
	}

	// Reindex preserves promoted managed type.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	gotProj, err := st.GetProject("goldfish")
	if err != nil || gotProj.EffectiveType() != model.BoardTypeManaged {
		t.Fatalf("GetProject after reindex = %+v, err=%v", gotProj, err)
	}

	// 4. Adopting an already-managed project still fails with ErrProjectExists.
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "goldfish", Actor: "project:goldfish/agent"}); !errors.Is(err, store.ErrProjectExists) {
		t.Fatalf("second adopt err = %v, want ErrProjectExists", err)
	}
}

func TestListAttentionIncludesTargetedCommentOnResolvedTicket(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	for _, slug := range []string{"dotfiles", "forms-auto-review"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "project:" + slug + "/agent"}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}

	// 1. forms-auto-review files a ticket on dotfiles.
	tk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "dotfiles",
		Kind:    "feature",
		Title:   "Support MCP form elicitation",
		Actor:   "project:forms-auto-review/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	// 2. dotfiles resolves the ticket.
	time.Sleep(1100 * time.Millisecond)
	resolved := "resolved"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: &resolved, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("UpdateTicket resolved: %v", err)
	}

	// Unmentioned resolved ticket: the filer sees only the watched_closed closure (c1), never a targeted comment.
	items, err := h.ListAttention([]string{"forms-auto-review"}, false)
	if err != nil {
		t.Fatalf("ListAttention before mention: %v", err)
	}
	if len(items) != 1 || items[0].Reason != "watched_closed" {
		t.Fatalf("expected only a watched_closed item on resolved ticket without mention, got %+v", items)
	}

	// 3. dotfiles posts a follow-up comment tagging @forms-auto-review on the resolved ticket.
	time.Sleep(1100 * time.Millisecond)
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{
		Body:  "Shipped follow-up patch — ready to test @forms-auto-review!",
		Actor: "project:dotfiles/agent",
	}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}

	// 4. forms-auto-review MUST see targeted_comment even though ticket is resolved.
	items, err = h.ListAttention([]string{"forms-auto-review"}, false)
	if err != nil {
		t.Fatalf("ListAttention after mention: %v", err)
	}
	if len(items) != 1 || items[0].TicketID != tk.ID || items[0].Reason != "targeted_comment" {
		t.Fatalf("attention after @mention on resolved ticket = %+v, want 1 targeted_comment for %s", items, tk.ID)
	}

	// 5. After forms-auto-review acks the ticket, attention clears cleanly.
	if _, err := h.AckTicket(tk.ID, "project:forms-auto-review/agent", ""); err != nil {
		t.Fatalf("AckTicket: %v", err)
	}
	items, err = h.ListAttention([]string{"forms-auto-review"}, false)
	if err != nil {
		t.Fatalf("ListAttention after ack: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected 0 attention items after ack, got %+v", items)
	}
}

func TestCrossProjectTopicSubscriptionsFanOutAndReindex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	// Two projects subscribe to the shared monorepo branch topic "forms/ms-dev"; a third does not.
	if _, _, err := h.AdoptProject(AdoptProjectInput{
		Slug:   "forms-qa",
		Topics: []string{"#Forms/MS-Dev"},
		Actor:  "project:forms-qa/agent",
	}); err != nil {
		t.Fatalf("adopt forms-qa: %v", err)
	}
	if _, _, err := h.AdoptProject(AdoptProjectInput{
		Slug:   "forms-review",
		Topics: []string{"forms/ms-dev"},
		Actor:  "project:forms-review/agent",
	}); err != nil {
		t.Fatalf("adopt forms-review: %v", err)
	}
	if _, _, err := h.AdoptProject(AdoptProjectInput{
		Slug:  "unrelated",
		Actor: "project:unrelated/agent",
	}); err != nil {
		t.Fatalf("adopt unrelated: %v", err)
	}

	// Start a live ForProjects subscription for forms-review (no explicit --topic needed).
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := h.Subscribe(ctx, index.EventFilter{ForProjects: []string{"forms-review"}}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	// forms-qa files a coordination ticket tagged with topic "forms/ms-dev".
	tk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "forms-qa",
		Kind:    "discussion",
		Title:   "Untracking .tillr.toml on MS/dev",
		Topics:  []string{"forms/ms-dev"},
		Actor:   "project:forms-qa/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	// Live SSE stream for forms-review receives the topic event!
	select {
	case ev := <-sub.Live:
		if ev.TicketID != tk.ID || !slices.Contains(ev.Topics, "forms/ms-dev") {
			t.Fatalf("unexpected live event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for subscribed topic event on forms-review")
	}

	// Persistent attention for forms-review surfaces topic_ticket; unrelated gets 0; author forms-qa gets 0.
	items, err := h.ListAttention([]string{"forms-review"}, false)
	if err != nil {
		t.Fatalf("ListAttention forms-review: %v", err)
	}
	if len(items) != 1 || items[0].TicketID != tk.ID || items[0].Reason != "topic_ticket" {
		t.Fatalf("forms-review attention = %+v, want topic_ticket for %s", items, tk.ID)
	}
	if unItems, err := h.ListAttention([]string{"unrelated"}, false); err != nil || len(unItems) != 0 {
		t.Fatalf("unrelated attention = %+v, err=%v, want empty", unItems, err)
	}

	// ListTickets --topic filters accurately and survives reindex.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	listed, err := h.ListTickets(index.ListFilter{Topics: []string{"forms/ms-dev"}})
	if err != nil || len(listed) != 1 || listed[0].ID != tk.ID {
		t.Fatalf("ListTickets(topic) after reindex = %+v, err=%v", listed, err)
	}

	// Acking clears topic_ticket attention for forms-review.
	if _, err := h.AckTicket(tk.ID, "project:forms-review/agent", ""); err != nil {
		t.Fatalf("AckTicket: %v", err)
	}
	if afterAck, err := h.ListAttention([]string{"forms-review"}, false); err != nil || len(afterAck) != 0 {
		t.Fatalf("attention after ack = %+v, err=%v, want empty", afterAck, err)
	}
}

func TestUpdateTicketWatchersOnlyEmitsPassiveEventAndSkipsDutyWake(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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
	tk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "tillr",
		Title:   "Efficiency audit",
		Actor:   "project:flapboard/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	dutyFilter := index.EventFilter{ForProjects: []string{"tillr"}}
	unscopedFilter := index.EventFilter{}

	// 1. Passive watcher add emits ticket.watchers_changed and does NOT wake --for tillr.
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{
		AddWatchers: []string{"project:yolo-jail/agent"},
		Actor:       "project:yolo-jail/agent",
	}); err != nil {
		t.Fatalf("UpdateTicket AddWatchers: %v", err)
	}
	events, err := idx.EventsSince(0, unscopedFilter)
	if err != nil || len(events) == 0 {
		t.Fatalf("EventsSince: %v (len=%d)", err, len(events))
	}
	addEv := events[len(events)-1]
	if addEv.Type != "ticket.watchers_changed" {
		t.Fatalf("AddWatchers event type = %q, want ticket.watchers_changed", addEv.Type)
	}
	if dutyFilter.Matches(addEv) {
		t.Fatalf("duty filter should ignore passive watcher-add event %+v", addEv)
	}

	// 2. Passive watcher remove (unwatch) also emits ticket.watchers_changed and does NOT wake --for tillr.
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{
		RemoveWatchers: []string{"project:yolo-jail/agent"},
		Actor:          "project:yolo-jail/agent",
	}); err != nil {
		t.Fatalf("UpdateTicket RemoveWatchers: %v", err)
	}
	events, err = idx.EventsSince(addEv.Seq, unscopedFilter)
	if err != nil || len(events) != 1 {
		t.Fatalf("EventsSince after remove: %+v, err=%v", events, err)
	}
	if events[0].Type != "ticket.watchers_changed" {
		t.Fatalf("RemoveWatchers event type = %q, want ticket.watchers_changed", events[0].Type)
	}
	if dutyFilter.Matches(events[0]) {
		t.Fatalf("duty filter should ignore passive watcher-remove event %+v", events[0])
	}

	// 3. Updating priority alongside AddWatchers is actionable and MUST still emit ticket.updated and wake --for tillr.
	prio := "high"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{
		Priority:    &prio,
		AddWatchers: []string{"project:yolo-jail/agent"},
		Actor:       "project:yolo-jail/agent",
	}); err != nil {
		t.Fatalf("UpdateTicket Priority+AddWatchers: %v", err)
	}
	events, err = idx.EventsSince(events[0].Seq, unscopedFilter)
	if err != nil || len(events) != 1 {
		t.Fatalf("EventsSince after priority update: %+v, err=%v", events, err)
	}
	if events[0].Type != "ticket.updated" {
		t.Fatalf("Priority+AddWatchers event type = %q, want ticket.updated", events[0].Type)
	}
	// Actionable defaults: a metadata-only edit wakes project duty only through a metadata: true rule (c3).
	if dutyFilter.Matches(events[0]) {
		t.Fatalf("duty filter should not wake on metadata-only priority update without a rule %+v", events[0])
	}
}

func TestSurveyDefaultStatusAndFollowups(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer idx.Close()
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatalf("New hub: %v", err)
	}
	defer h.Close()

	for _, slug := range []string{"goldfish", "tillr", "yolo"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "human:matt"}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}

	// Targeted survey defaults to in_progress.
	survey, _, err := h.CreateTicket(CreateTicketInput{
		Project: "goldfish",
		Kind:    "discussion",
		Title:   "Batch CLI survey",
		Targets: []string{"tillr", "yolo"},
		Actor:   "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket survey: %v", err)
	}
	if survey.Status != "in_progress" {
		t.Fatalf("survey.Status = %q, want in_progress", survey.Status)
	}

	// Ordinary untargeted ticket still defaults to open.
	plain, _, err := h.CreateTicket(CreateTicketInput{
		Project: "goldfish",
		Kind:    "bug",
		Title:   "Ordinary bug",
		Actor:   "project:tillr/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket plain: %v", err)
	}
	if plain.Status != "open" {
		t.Fatalf("plain.Status = %q, want open", plain.Status)
	}

	// Follow-up tickets referencing context.survey (exact ID, lowercase/slugged) are returned by ListSurveyFollowups.
	f1, _, err := h.CreateTicket(CreateTicketInput{
		Project: "tillr",
		Kind:    "task",
		Title:   "Follow-up 1",
		Context: map[string]string{"survey": survey.ID},
		Actor:   "project:tillr/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket f1: %v", err)
	}
	f2, _, err := h.CreateTicket(CreateTicketInput{
		Project: "yolo",
		Kind:    "feature",
		Title:   "Follow-up 2",
		Context: map[string]string{"survey": strings.ToLower(survey.DisplayID())},
		Actor:   "project:yolo/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket f2: %v", err)
	}

	followups, err := h.ListSurveyFollowups(survey.ID)
	if err != nil {
		t.Fatalf("ListSurveyFollowups: %v", err)
	}
	if len(followups) != 2 {
		t.Fatalf("len(followups) = %d, want 2 (%+v)", len(followups), followups)
	}
	gotIDs := map[string]bool{followups[0].ID: true, followups[1].ID: true}
	if !gotIDs[f1.ID] || !gotIDs[f2.ID] {
		t.Fatalf("followups = %+v, want %s and %s", followups, f1.ID, f2.ID)
	}

	if cnt, err := h.ActiveSurveyCount(); err != nil || cnt != 1 {
		t.Fatalf("ActiveSurveyCount = %d, err=%v, want 1", cnt, err)
	}
}

func TestTicketDependenciesAndUnblockWake(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	for _, slug := range []string{"sysadmin", "dotfiles"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "project:" + slug + "/agent"}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}

	b1, _, err := h.CreateTicket(CreateTicketInput{
		Project: "sysadmin",
		Kind:    "task",
		Title:   "Install host proxy",
		Actor:   "project:dotfiles/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket b1: %v", err)
	}
	b2, _, err := h.CreateTicket(CreateTicketInput{
		Project: "sysadmin",
		Kind:    "task",
		Title:   "Open firewall port",
		Actor:   "project:dotfiles/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket b2: %v", err)
	}

	// Unknown dependency is rejected.
	if _, _, err := h.CreateTicket(CreateTicketInput{
		Project:   "dotfiles",
		Kind:      "task",
		Title:     "Bad dep",
		DependsOn: []string{"SYSADMIN-999"},
		Actor:     "project:dotfiles/agent",
	}); err == nil {
		t.Fatalf("expected error for unknown dependency ticket")
	}

	// Dependent ticket accepts both slugged DisplayID and canonical ID.
	dep, _, err := h.CreateTicket(CreateTicketInput{
		Project:   "dotfiles",
		Kind:      "task",
		Title:     "Enable remote sync",
		DependsOn: []string{b1.DisplayID(), b2.ID},
		Actor:     "project:dotfiles/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket dep: %v", err)
	}
	if len(dep.DependsOn) != 2 || dep.DependsOn[0] != b1.ID || dep.DependsOn[1] != b2.ID {
		t.Fatalf("dep.DependsOn = %v, want [%s %s]", dep.DependsOn, b1.ID, b2.ID)
	}

	// Self-dependency is rejected.
	if _, err := h.UpdateTicket(dep.ID, UpdateTicketInput{
		AddDependsOn: []string{dep.ID},
		Actor:        "project:dotfiles/agent",
	}); err == nil {
		t.Fatalf("expected error for self-dependency")
	}

	// DependencySummaries returns forward & reverse links.
	depsOn, blocks, err := h.DependencySummaries(dep.ID)
	if err != nil || len(depsOn) != 2 || len(blocks) != 0 {
		t.Fatalf("DependencySummaries(dep) = (%+v, %+v, %v)", depsOn, blocks, err)
	}
	_, b1Blocks, err := h.DependencySummaries(b1.ID)
	if err != nil || len(b1Blocks) != 1 || b1Blocks[0].ID != dep.ID {
		t.Fatalf("DependencySummaries(b1) blocks = %+v, err=%v", b1Blocks, err)
	}

	// Move dep to triaged and ack so initial open doesn't mask dependency attention.
	triaged := "triaged"
	if _, err := h.UpdateTicket(dep.ID, UpdateTicketInput{Status: &triaged, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("triage dep: %v", err)
	}
	if _, err := h.AckTicket(dep.ID, "project:dotfiles/agent", ""); err != nil {
		t.Fatalf("ack dep: %v", err)
	}

	// Subscribe to duty stream for dotfiles.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := h.Subscribe(ctx, index.EventFilter{ForProjects: []string{"dotfiles"}}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()
	evCh := sub.Live

	// Sleep 1s so blocker resolution timestamp is strictly after dep's ack watermark (RFC3339 seconds).
	time.Sleep(1100 * time.Millisecond)

	// Resolving b1 wakes dotfiles with ticket.dependency_resolved (all_resolved=false).
	resolved := "resolved"
	if _, err := h.UpdateTicket(b1.ID, UpdateTicketInput{Status: &resolved, Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("resolve b1: %v", err)
	}

	var gotDepEv model.Event
	deadline := time.After(2 * time.Second)
	for gotDepEv.Type != "ticket.dependency_resolved" {
		select {
		case ev := <-evCh:
			if ev.TicketID == dep.ID {
				gotDepEv = ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for ticket.dependency_resolved on %s", dep.ID)
		}
	}
	if gotDepEv.Payload["blocker_id"] != b1.ID || gotDepEv.Payload["all_resolved"] != false {
		t.Fatalf("unexpected dependency_resolved payload: %+v", gotDepEv.Payload)
	}

	// Persistent attention reports dependency_resolved for dotfiles.
	att, err := h.ListAttention([]string{"dotfiles"}, false)
	if err != nil {
		t.Fatalf("ListAttention: %v", err)
	}
	foundDepAtt := false
	for _, a := range att {
		if a.TicketID == dep.ID && a.Reason == "dependency_resolved" {
			foundDepAtt = true
		}
	}
	if !foundDepAtt {
		t.Fatalf("expected dependency_resolved attention for %s, got %+v", dep.ID, att)
	}

	// Resolving b2 wakes dotfiles with ticket.all_dependencies_resolved (all_resolved=true).
	if _, err := h.UpdateTicket(b2.ID, UpdateTicketInput{Status: &resolved, Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("resolve b2: %v", err)
	}
	var gotAllEv model.Event
	deadline = time.After(2 * time.Second)
	for gotAllEv.Type != "ticket.all_dependencies_resolved" {
		select {
		case ev := <-evCh:
			if ev.TicketID == dep.ID {
				gotAllEv = ev
			}
		case <-deadline:
			t.Fatalf("timed out waiting for ticket.all_dependencies_resolved on %s", dep.ID)
		}
	}
	if gotAllEv.Payload["all_resolved"] != true {
		t.Fatalf("unexpected all_dependencies_resolved payload: %+v", gotAllEv.Payload)
	}

	att, err = h.ListAttention([]string{"dotfiles"}, false)
	if err != nil {
		t.Fatalf("ListAttention after all resolved: %v", err)
	}
	foundAllAtt := false
	for _, a := range att {
		if a.TicketID == dep.ID && a.Reason == "all_dependencies_resolved" {
			foundAllAtt = true
		}
	}
	if !foundAllAtt {
		t.Fatalf("expected all_dependencies_resolved attention for %s, got %+v", dep.ID, att)
	}

	// Reindex preserves ticket_dependencies cleanly.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	depsOnAfter, _, err := h.DependencySummaries(dep.ID)
	if err != nil || len(depsOnAfter) != 2 {
		t.Fatalf("DependencySummaries after reindex = %+v, err=%v", depsOnAfter, err)
	}
}

func setupOutboxTestHub(t *testing.T, requireApproval *bool) (*Hub, model.Ticket, model.Ticket) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	if _, _, err := h.AdoptProject(AdoptProjectInput{
		Slug:  "ghproj",
		Actor: "human",
	}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	if _, err := st.UpdateProject("ghproj", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{
			GitHub: &model.GitHubSyncConfig{
				Enabled:              true,
				Repo:                 "o/r",
				Issues:               true,
				PullRequests:         true,
				RequireHumanApproval: requireApproval,
			},
		}
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}

	localTk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "ghproj",
		Kind:    "bug",
		Title:   "Local ticket",
		Body:    "local body",
		Actor:   "agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket local: %v", err)
	}

	ghTk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: "ghproj",
		Actor:   "github-sync",
		Kind:    "bug",
		Title:   "GitHub issue",
		Body:    "gh body",
		Ref: model.ExternalRef{
			Adapter: "github",
			Key:     "o/r#42",
			Kind:    "issue",
			URL:     "https://github.com/o/r/issues/42",
		},
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}

	return h, localTk, ghTk
}

func TestAddCommentVisibilityGuardrailsAndAutoPublish(t *testing.T) {
	h, localTk, ghTk := setupOutboxTestHub(t, nil) // RequireHumanApproval nil => default true

	// Invalid visibility rejected before touching disk.
	if _, _, _, err := h.AddComment(ghTk.ID, AddCommentInput{
		Body:       "bad vis",
		Visibility: "secret",
		Actor:      "agent",
	}); err == nil {
		t.Fatalf("expected error for invalid visibility")
	}

	// Public visibility rejected on local (non-GitHub) tickets.
	if _, _, _, err := h.AddComment(localTk.ID, AddCommentInput{
		Body:       "should fail",
		Visibility: model.VisibilityPublic,
		Actor:      "agent",
	}); err == nil {
		t.Fatalf("expected error for --public on local ticket")
	}

	// Default ("" or "internal") on GitHub ticket stays internal with no external_state.
	_, cInt, _, err := h.AddComment(ghTk.ID, AddCommentInput{
		Body:  "internal triage note",
		Actor: "agent",
	})
	if err != nil {
		t.Fatalf("AddComment internal: %v", err)
	}
	if cInt.EffectiveVisibility() != model.VisibilityInternal || cInt.ExternalState != "" {
		t.Fatalf("internal comment = %+v", cInt)
	}

	// Public on GitHub ticket with default require_human_approval queues pending_approval.
	_, cPub, _, err := h.AddComment(ghTk.ID, AddCommentInput{
		Body:       "public draft",
		Visibility: model.VisibilityPublic,
		Actor:      "agent",
	})
	if err != nil {
		t.Fatalf("AddComment public: %v", err)
	}
	if cPub.Visibility != model.VisibilityPublic || cPub.ExternalState != model.ExternalStatePendingApproval {
		t.Fatalf("public queued comment = %+v, want public/pending_approval", cPub)
	}

	outbox, err := h.ListOutboxComments("")
	if err != nil || len(outbox) != 1 || outbox[0].ID != cPub.ID {
		t.Fatalf("ListOutboxComments = %+v, err=%v", outbox, err)
	}

	// require_human_approval: false with configured publisher publishes immediately.
	f := false
	hAuto, _, ghAuto := setupOutboxTestHub(t, &f)
	var called int
	hAuto.SetCommentPublisher(PublishCommentFunc(func(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error) {
		called++
		if ref.Key != "o/r#42" || body != "auto reply" {
			t.Fatalf("unexpected publish args: ref=%+v body=%q", ref, body)
		}
		return ExternalPublishResult{
			ExternalID:  "555",
			ExternalURL: "https://github.com/o/r/issues/42#issuecomment-555",
		}, nil
	}))

	_, cAuto, _, err := hAuto.AddComment(ghAuto.ID, AddCommentInput{
		Body:       "auto reply",
		Visibility: model.VisibilityPublic,
		Actor:      "agent",
	})
	if err != nil {
		t.Fatalf("AddComment auto-publish: %v", err)
	}
	if called != 1 || cAuto.ExternalState != model.ExternalStatePublished || cAuto.ExternalID != "555" {
		t.Fatalf("auto-published comment = %+v, called=%d", cAuto, called)
	}

	// require_human_approval: false when publisher fails transitions to failed and preserves draft.
	hAuto.SetCommentPublisher(PublishCommentFunc(func(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error) {
		return ExternalPublishResult{}, errors.New("gh network down")
	}))
	_, cFail, _, err := hAuto.AddComment(ghAuto.ID, AddCommentInput{
		Body:       "auto fail reply",
		Visibility: model.VisibilityPublic,
		Actor:      "agent",
	})
	if err == nil {
		t.Fatalf("expected error when auto-publish fails")
	}
	if cFail.Visibility != model.VisibilityPublic || cFail.ExternalState != model.ExternalStateFailed {
		t.Fatalf("failed auto-publish comment = %+v, want public/failed", cFail)
	}
}

func TestOutboxApproveEditRejectAndFailureTransitions(t *testing.T) {
	h, _, ghTk := setupOutboxTestHub(t, nil)

	_, c1, _, err := h.AddComment(ghTk.ID, AddCommentInput{
		Body:       "draft one",
		Visibility: model.VisibilityPublic,
		Actor:      "agent",
	})
	if err != nil {
		t.Fatalf("AddComment c1: %v", err)
	}
	_, c2, _, err := h.AddComment(ghTk.ID, AddCommentInput{
		Body:       "draft two",
		Visibility: model.VisibilityPublic,
		Actor:      "agent",
	})
	if err != nil {
		t.Fatalf("AddComment c2: %v", err)
	}

	// 1. Publisher failure records failed state (and retains edited body) in Markdown & SQLite.
	h.SetCommentPublisher(PublishCommentFunc(func(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatalf("expected publish context to carry 30s deadline")
		}
		return ExternalPublishResult{}, errors.New("gh exit 1")
	}))
	edited := "edited draft one"
	_, failedC1, err := h.ApproveOutboxComment(context.Background(), ghTk.ID, c1.ID, ApproveOutboxCommentInput{
		Body:  &edited,
		Actor: "alice",
	})
	if err == nil {
		t.Fatalf("expected error on gh failure")
	}
	if failedC1.ExternalState != model.ExternalStateFailed || failedC1.Body != edited {
		t.Fatalf("failed comment = %+v, want failed with edited body", failedC1)
	}

	// Empty edited body is rejected without calling publisher.
	empty := "   "
	if _, _, err := h.ApproveOutboxComment(context.Background(), ghTk.ID, c1.ID, ApproveOutboxCommentInput{
		Body:  &empty,
		Actor: "alice",
	}); err == nil {
		t.Fatalf("expected error for empty edited body")
	}

	// 2. Retry failed comment with working publisher -> published with external_id, external_url, approved_by.
	h.SetCommentPublisher(PublishCommentFunc(func(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error) {
		if body != edited {
			t.Fatalf("published body = %q, want %q", body, edited)
		}
		return ExternalPublishResult{
			ExternalID:  "9001",
			ExternalURL: "https://github.com/o/r/issues/42#issuecomment-9001",
		}, nil
	}))
	_, pubC1, err := h.ApproveOutboxComment(context.Background(), ghTk.ID, c1.ID, ApproveOutboxCommentInput{
		Actor: "alice",
	})
	if err != nil {
		t.Fatalf("ApproveOutboxComment retry: %v", err)
	}
	if pubC1.ExternalState != model.ExternalStatePublished || pubC1.ExternalID != "9001" || pubC1.ExternalURL != "https://github.com/o/r/issues/42#issuecomment-9001" || pubC1.ApprovedBy != "alice" {
		t.Fatalf("published comment = %+v", pubC1)
	}

	// Re-approving or rejecting an already-published comment returns ErrOutboxConflict.
	if _, _, err := h.ApproveOutboxComment(context.Background(), ghTk.ID, c1.ID, ApproveOutboxCommentInput{Actor: "alice"}); !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("re-approve err = %v, want ErrOutboxConflict", err)
	}
	if _, _, err := h.RejectOutboxComment(ghTk.ID, c1.ID, RejectOutboxCommentInput{Actor: "alice"}); !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("reject published err = %v, want ErrOutboxConflict", err)
	}

	// 3. Reject c2 -> visibility: internal, external_state: rejected, content preserved.
	_, rejC2, err := h.RejectOutboxComment(ghTk.ID, c2.ID, RejectOutboxCommentInput{Actor: "bob"})
	if err != nil {
		t.Fatalf("RejectOutboxComment: %v", err)
	}
	if rejC2.Visibility != model.VisibilityInternal || rejC2.ExternalState != model.ExternalStateRejected || rejC2.Body != "draft two" {
		t.Fatalf("rejected comment = %+v", rejC2)
	}

	// Re-rejecting or approving a rejected comment returns ErrOutboxConflict.
	if _, _, err := h.RejectOutboxComment(ghTk.ID, c2.ID, RejectOutboxCommentInput{Actor: "bob"}); !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("re-reject err = %v, want ErrOutboxConflict", err)
	}
	if _, _, err := h.ApproveOutboxComment(context.Background(), ghTk.ID, c2.ID, ApproveOutboxCommentInput{Actor: "bob"}); !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("approve rejected err = %v, want ErrOutboxConflict", err)
	}

	// Verify canonical Markdown persistence survives full Reindex.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	_, comments, err := h.GetTicket(ghTk.ID, "")
	if err != nil || len(comments) != 2 {
		t.Fatalf("GetTicket after reindex: comments=%+v err=%v", comments, err)
	}
	if comments[0].ExternalState != model.ExternalStatePublished || comments[0].ExternalID != "9001" || comments[0].ApprovedBy != "alice" || comments[0].Body != edited {
		t.Fatalf("reindexed c1 = %+v", comments[0])
	}
	if comments[1].Visibility != model.VisibilityInternal || comments[1].ExternalState != model.ExternalStateRejected || comments[1].Body != "draft two" {
		t.Fatalf("reindexed c2 = %+v", comments[1])
	}
}

func TestOutboxConcurrentDoubleApproveConflict(t *testing.T) {
	h, _, ghTk := setupOutboxTestHub(t, nil)

	_, c1, _, err := h.AddComment(ghTk.ID, AddCommentInput{
		Body:       "concurrent draft",
		Visibility: model.VisibilityPublic,
		Actor:      "agent",
	})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var pubCalls int
	var mu sync.Mutex
	h.SetCommentPublisher(PublishCommentFunc(func(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error) {
		mu.Lock()
		pubCalls++
		mu.Unlock()
		close(started)
		<-release
		return ExternalPublishResult{
			ExternalID:  "777",
			ExternalURL: "https://github.com/o/r/issues/42#issuecomment-777",
		}, nil
	}))

	errCh1 := make(chan error, 1)
	go func() {
		_, _, err := h.ApproveOutboxComment(context.Background(), ghTk.ID, c1.ID, ApproveOutboxCommentInput{Actor: "alice"})
		errCh1 <- err
	}()

	<-started

	// Second approve while first is in flight must fail immediately with ErrOutboxConflict.
	if _, _, err := h.ApproveOutboxComment(context.Background(), ghTk.ID, c1.ID, ApproveOutboxCommentInput{Actor: "bob"}); !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("concurrent approve err = %v, want ErrOutboxConflict", err)
	}
	// Concurrent reject while approve is in flight must also fail with ErrOutboxConflict.
	if _, _, err := h.RejectOutboxComment(ghTk.ID, c1.ID, RejectOutboxCommentInput{Actor: "bob"}); !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("concurrent reject err = %v, want ErrOutboxConflict", err)
	}

	close(release)
	if err := <-errCh1; err != nil {
		t.Fatalf("first approve err = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if pubCalls != 1 {
		t.Fatalf("publisher calls = %d, want 1", pubCalls)
	}
}

func TestAddCommentAutoPublishAcquiresOutboxLock(t *testing.T) {
	f := false
	h, _, ghTk := setupOutboxTestHub(t, &f)

	started := make(chan struct{})
	release := make(chan struct{})
	var pubCalls int
	var mu sync.Mutex
	h.SetCommentPublisher(PublishCommentFunc(func(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error) {
		mu.Lock()
		pubCalls++
		mu.Unlock()
		close(started)
		<-release
		return ExternalPublishResult{
			ExternalID:  "888",
			ExternalURL: "https://github.com/o/r/issues/42#issuecomment-888",
		}, nil
	}))

	type addRes struct {
		comment model.Comment
		err     error
	}
	resCh := make(chan addRes, 1)
	go func() {
		_, c, _, err := h.AddComment(ghTk.ID, AddCommentInput{
			Body:       "auto publish draft",
			Visibility: model.VisibilityPublic,
			Actor:      "agent",
		})
		resCh <- addRes{comment: c, err: err}
	}()

	<-started

	// The comment was persisted as pending_approval before publishing; find its ID.
	outbox, err := h.ListOutboxComments("")
	if err != nil || len(outbox) != 1 {
		t.Fatalf("ListOutboxComments while auto-publish in flight = %+v, err=%v", outbox, err)
	}
	cid := outbox[0].ID

	// Concurrent approve and reject must fail immediately with ErrOutboxConflict.
	if _, _, err := h.ApproveOutboxComment(context.Background(), ghTk.ID, cid, ApproveOutboxCommentInput{Actor: "alice"}); !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("concurrent approve during auto-publish err = %v, want ErrOutboxConflict", err)
	}
	if _, _, err := h.RejectOutboxComment(ghTk.ID, cid, RejectOutboxCommentInput{Actor: "alice"}); !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("concurrent reject during auto-publish err = %v, want ErrOutboxConflict", err)
	}

	close(release)
	res := <-resCh
	if res.err != nil {
		t.Fatalf("AddComment auto-publish err = %v", res.err)
	}
	if res.comment.ExternalState != model.ExternalStatePublished || res.comment.ExternalID != "888" {
		t.Fatalf("auto-published comment = %+v", res.comment)
	}
	mu.Lock()
	defer mu.Unlock()
	if pubCalls != 1 {
		t.Fatalf("publisher calls = %d, want 1", pubCalls)
	}
}

func TestCreateTicketPersistsRepoOnExistingSiding(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	// Create an existing siding without a repo.
	if _, _, err := h.AdoptProject(AdoptProjectInput{
		Slug:  "upstream-lib",
		Type:  model.BoardTypeExternal,
		Actor: "human",
	}); err != nil {
		t.Fatalf("AdoptProject siding: %v", err)
	}

	// Filing into the existing siding with Repo set persists Repo onto project.yaml and index.
	if _, _, err := h.CreateTicket(CreateTicketInput{
		Project:   "upstream-lib",
		BoardType: "siding",
		Repo:      "owner/upstream-lib",
		Kind:      "bug",
		Title:     "Crash on startup",
		Actor:     "human",
	}); err != nil {
		t.Fatalf("CreateTicket with repo: %v", err)
	}

	storeProj, err := st.GetProject("upstream-lib")
	if err != nil {
		t.Fatalf("store.GetProject: %v", err)
	}
	if storeProj.Repo != "owner/upstream-lib" {
		t.Fatalf("storeProj.Repo = %q, want owner/upstream-lib", storeProj.Repo)
	}

	// Filing again with a different Repo must not overwrite the already-set Repo.
	if _, _, err := h.CreateTicket(CreateTicketInput{
		Project:   "upstream-lib",
		BoardType: "siding",
		Repo:      "other/repo",
		Kind:      "bug",
		Title:     "Another bug",
		Actor:     "human",
	}); err != nil {
		t.Fatalf("CreateTicket second: %v", err)
	}
	projAfter, err := st.GetProject("upstream-lib")
	if err != nil {
		t.Fatalf("store.GetProject after: %v", err)
	}
	if projAfter.Repo != "owner/upstream-lib" {
		t.Fatalf("projAfter.Repo = %q, want owner/upstream-lib (not overwritten)", projAfter.Repo)
	}
}

func TestHubUpstreamTicket(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "managed-proj", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "upstream-lib", Type: model.BoardTypeExternal, Repo: "owner/upstream-lib", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: SelfFeedbackProject, Type: model.BoardTypeExternal, Repo: "mschulkind-oss/flapboard", Actor: "human"}); err != nil {
		t.Fatal(err)
	}

	managedTk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "managed-proj",
		Kind:    "bug",
		Title:   "Internal bug",
		Actor:   "human",
	})
	if err != nil {
		t.Fatal(err)
	}
	sidingTk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "upstream-lib",
		Kind:    "bug",
		Title:   "Crash on startup",
		Body:    "Steps to reproduce",
		Actor:   "project:tillr/agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	feedbackTk, _, err := h.CreateTicket(CreateTicketInput{
		Project: SelfFeedbackProject,
		Kind:    "idea",
		Title:   "Great tool",
		Actor:   "human",
	})
	if err != nil {
		t.Fatal(err)
	}

	var calls int
	h.SetIssueCreator(CreateIssueFunc(func(ctx context.Context, repo, title, body string) (IssueResult, error) {
		calls++
		return IssueResult{
			Number: 42 + calls - 1,
			URL:    fmt.Sprintf("https://github.com/%s/issues/%d", repo, 42+calls-1),
			Key:    fmt.Sprintf("%s#%d", repo, 42+calls-1),
		}, nil
	}))

	// 1. Disabled opt-in rejects.
	if _, _, err := h.UpstreamTicket(context.Background(), sidingTk.ID, UpstreamTicketInput{ApprovedBy: "human:matt"}); !errors.Is(err, ErrUpstreamDisabled) {
		t.Fatalf("disabled err = %v, want ErrUpstreamDisabled", err)
	}

	// Enable github_upstream.
	f := false
	h.SetConfig(&config.Config{
		StoreDir:       cfg.StoreDir,
		DBPath:         cfg.DBPath,
		GitHubUpstream: config.GitHubUpstreamConfig{Enabled: true, AllowSelfFeedback: &f},
	})

	// 2. Non-siding managed board rejects.
	if _, _, err := h.UpstreamTicket(context.Background(), managedTk.ID, UpstreamTicketInput{Repo: "owner/repo", ApprovedBy: "human:matt"}); !errors.Is(err, ErrUpstreamNotEligible) {
		t.Fatalf("managed err = %v, want ErrUpstreamNotEligible", err)
	}

	// 3. Self-feedback rejects when allow_self_feedback is false.
	if _, _, err := h.UpstreamTicket(context.Background(), feedbackTk.ID, UpstreamTicketInput{ApprovedBy: "human:matt"}); !errors.Is(err, ErrUpstreamNotEligible) {
		t.Fatalf("self-feedback disabled err = %v, want ErrUpstreamNotEligible", err)
	}

	// Enable allow_self_feedback.
	tr := true
	h.SetConfig(&config.Config{
		StoreDir:       cfg.StoreDir,
		DBPath:         cfg.DBPath,
		GitHubUpstream: config.GitHubUpstreamConfig{Enabled: true, AllowSelfFeedback: &tr},
	})

	// 4. Success on siding ticket.
	updated, auditComment, err := h.UpstreamTicket(context.Background(), sidingTk.ID, UpstreamTicketInput{
		ApprovedBy: "human:matt",
	})
	if err != nil {
		t.Fatalf("UpstreamTicket: %v", err)
	}
	if updated.Status != "upstreamed" {
		t.Fatalf("Status = %q, want upstreamed", updated.Status)
	}
	if updated.ExternalRef == nil || updated.ExternalRef.Adapter != "github" || updated.ExternalRef.Key != "owner/upstream-lib#42" || updated.ExternalRef.URL != "https://github.com/owner/upstream-lib/issues/42" || updated.ExternalRef.Kind != "issue" {
		t.Fatalf("ExternalRef = %+v", updated.ExternalRef)
	}
	if auditComment.Visibility != model.VisibilityPublic || auditComment.ExternalState != model.ExternalStatePublished || auditComment.ApprovedBy != "human:matt" || auditComment.ExternalURL != updated.ExternalRef.URL || !strings.Contains(auditComment.Body, "[PUBLIC · PUBLISHED]") {
		t.Fatalf("auditComment = %+v", auditComment)
	}

	// 5. Canonical Markdown persistence survives Reindex.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	reloaded, comments, err := h.GetTicket(sidingTk.ID, "")
	if err != nil {
		t.Fatalf("GetTicket after Reindex: %v", err)
	}
	if reloaded.Status != "upstreamed" || reloaded.ExternalRef == nil || reloaded.ExternalRef.Key != "owner/upstream-lib#42" {
		t.Fatalf("reloaded ticket = %+v", reloaded)
	}
	if len(comments) != 1 || comments[0].ApprovedBy != "human:matt" || comments[0].ExternalState != model.ExternalStatePublished {
		t.Fatalf("reloaded comments = %+v", comments)
	}

	// 6. Already-upstreamed conflict.
	if _, _, err := h.UpstreamTicket(context.Background(), sidingTk.ID, UpstreamTicketInput{ApprovedBy: "human:matt"}); !errors.Is(err, ErrUpstreamConflict) {
		t.Fatalf("conflict err = %v, want ErrUpstreamConflict", err)
	}

	// 7. Self-feedback succeeds when allow_self_feedback is true.
	fbUpdated, _, err := h.UpstreamTicket(context.Background(), feedbackTk.ID, UpstreamTicketInput{ApprovedBy: "human:matt"})
	if err != nil {
		t.Fatalf("self-feedback UpstreamTicket: %v", err)
	}
	if fbUpdated.ExternalRef == nil || fbUpdated.ExternalRef.Key != "mschulkind-oss/flapboard#43" {
		t.Fatalf("fbUpdated.ExternalRef = %+v", fbUpdated.ExternalRef)
	}
}

func TestSubscribeBareCursorBeyondHeadIsEpochReset(t *testing.T) {
	t.Parallel()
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
	defer func() { _ = h.Close() }()
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "tillr"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "tillr", Kind: "bug", Title: "new epoch ticket", Actor: "x/agent"}); err != nil {
		t.Fatal(err)
	}
	head, err := h.HeadSeq()
	if err != nil || head < 1 || head >= 145 {
		t.Fatalf("head=%d err=%v", head, err)
	}

	// Watcher armed with a stale bare cursor 145 from the previous (longer) epoch.
	sub, err := h.Subscribe(context.Background(), index.EventFilter{}, "", 145, true)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	if !sub.ResyncRequired {
		t.Fatal("expected ResyncRequired for bare cursor beyond head")
	}
	if int64(len(sub.Replay)) != head || sub.Replay[0].Seq != 1 {
		t.Fatalf("expected replay of events 1..%d, got %d events", head, len(sub.Replay))
	}

	// A bare cursor at or below head keeps normal behavior.
	sub2, err := h.Subscribe(context.Background(), index.EventFilter{}, "", head, true)
	if err != nil {
		t.Fatal(err)
	}
	defer sub2.Cancel()
	if sub2.ResyncRequired || len(sub2.Replay) != 0 {
		t.Fatalf("unexpected resync/replay at head: %+v", sub2)
	}
}

func TestSurveyLifecyclePauseResumeRepingAndReindex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer idx.Close()
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatalf("New hub: %v", err)
	}
	defer h.Close()

	for _, slug := range []string{"goldfish", "alpha", "beta", "gamma"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "human:matt"}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}

	hasAttentionKind := func(project, ticketID, kind string) bool {
		t.Helper()
		items, err := h.ListAttention([]string{project}, false)
		if err != nil {
			t.Fatalf("ListAttention(%s): %v", project, err)
		}
		for _, item := range items {
			if item.TicketID == ticketID && item.Reason == kind {
				return true
			}
		}
		return false
	}

	// 1. Create a draft survey with normalized excluded targets.
	survey, _, err := h.CreateTicket(CreateTicketInput{
		Project:         "goldfish",
		Kind:            "discussion",
		Title:           "Goldfish v2 survey",
		Targets:         []string{"alpha", "beta", "gamma"},
		ExcludedTargets: []string{" project:Gamma/agent ", "gamma"},
		Draft:           true,
		Actor:           "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket draft survey: %v", err)
	}
	if !survey.Draft || survey.Status != "in_progress" {
		t.Fatalf("draft survey = %+v, want Draft=true Status=in_progress", survey)
	}
	if !slices.Equal(survey.ExcludedTargets, []string{"gamma"}) {
		t.Fatalf("ExcludedTargets = %v, want [gamma]", survey.ExcludedTargets)
	}
	if cnt, err := h.ActiveSurveyCount(); err != nil || cnt != 0 {
		t.Fatalf("ActiveSurveyCount (draft) = %d, err=%v, want 0", cnt, err)
	}
	for _, target := range []string{"alpha", "beta", "gamma"} {
		if hasAttentionKind(target, survey.ID, "survey_requested") {
			t.Fatalf("draft survey should not wake %s", target)
		}
	}

	// 2. Publish the draft survey: alpha and beta wake, gamma (excluded) does not.
	falseVal := false
	published, err := h.UpdateTicket(survey.ID, UpdateTicketInput{
		Draft: &falseVal,
		Actor: "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("publish UpdateTicket: %v", err)
	}
	if published.Draft {
		t.Fatalf("expected Draft=false after publish")
	}
	if cnt, err := h.ActiveSurveyCount(); err != nil || cnt != 1 {
		t.Fatalf("ActiveSurveyCount (published) = %d, err=%v, want 1", cnt, err)
	}
	if !hasAttentionKind("alpha", survey.ID, "survey_requested") || !hasAttentionKind("beta", survey.ID, "survey_requested") {
		t.Fatalf("expected alpha and beta to have survey_requested after publish")
	}
	if hasAttentionKind("gamma", survey.ID, "survey_requested") {
		t.Fatalf("excluded target gamma should not have survey_requested")
	}

	// 3. Alpha responds; then pause the survey.
	if _, _, _, err := h.AddComment(survey.ID, AddCommentInput{
		Body:  "alpha response",
		Actor: "project:alpha/agent",
	}); err != nil {
		t.Fatalf("alpha AddComment: %v", err)
	}
	pausedStatus := "paused"
	if _, err := h.UpdateTicket(survey.ID, UpdateTicketInput{
		Status: &pausedStatus,
		Actor:  "project:goldfish/agent",
	}); err != nil {
		t.Fatalf("pause UpdateTicket: %v", err)
	}
	if cnt, err := h.ActiveSurveyCount(); err != nil || cnt != 0 {
		t.Fatalf("ActiveSurveyCount (paused) = %d, err=%v, want 0", cnt, err)
	}
	if hasAttentionKind("beta", survey.ID, "survey_requested") {
		t.Fatalf("paused survey should suppress survey_requested for beta")
	}

	// 4. Resume the survey: only pending target beta wakes; alpha (responded) and gamma (excluded) stay quiet.
	inProgStatus := "in_progress"
	if _, err := h.UpdateTicket(survey.ID, UpdateTicketInput{
		Status: &inProgStatus,
		Actor:  "project:goldfish/agent",
	}); err != nil {
		t.Fatalf("resume UpdateTicket: %v", err)
	}
	if hasAttentionKind("alpha", survey.ID, "survey_requested") {
		t.Fatalf("plain resume should not re-wake prior respondent alpha")
	}
	if !hasAttentionKind("beta", survey.ID, "survey_requested") {
		t.Fatalf("resume should wake pending target beta")
	}
	if hasAttentionKind("gamma", survey.ID, "survey_requested") {
		t.Fatalf("resume should not wake excluded target gamma")
	}

	// 5. Reping selected target alpha: alpha wakes via TargetPingedAt.
	repingAlpha, err := h.UpdateTicket(survey.ID, UpdateTicketInput{
		RepingTargets: []string{" project:Alpha/agent "},
		Actor:         "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("reping_targets UpdateTicket: %v", err)
	}
	if repingAlpha.TargetPingedAt["alpha"].IsZero() {
		t.Fatalf("expected TargetPingedAt[alpha] to be set")
	}
	if !hasAttentionKind("alpha", survey.ID, "survey_requested") {
		t.Fatalf("reping_targets should re-wake alpha")
	}

	// 6. Alpha acks, then reping all: SurveyPingedAt wakes alpha again.
	if _, err := h.AckTicket(survey.ID, "project:alpha/agent", ""); err != nil {
		t.Fatalf("alpha AckTicket: %v", err)
	}
	if hasAttentionKind("alpha", survey.ID, "survey_requested") {
		t.Fatalf("alpha should not have survey_requested immediately after ack")
	}
	repingAll, err := h.UpdateTicket(survey.ID, UpdateTicketInput{
		Reping: true,
		Actor:  "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("reping all UpdateTicket: %v", err)
	}
	if repingAll.SurveyPingedAt == nil || repingAll.SurveyPingedAt.IsZero() {
		t.Fatalf("expected SurveyPingedAt to be set")
	}
	if !hasAttentionKind("alpha", survey.ID, "survey_requested") {
		t.Fatalf("reping all should re-wake alpha after earlier ack")
	}

	// 7. Skip beta and unskip gamma.
	skipped, err := h.UpdateTicket(survey.ID, UpdateTicketInput{
		AddExcludedTargets:    []string{"Beta"},
		RemoveExcludedTargets: []string{"project:gamma/agent"},
		Actor:                 "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("skip/unskip UpdateTicket: %v", err)
	}
	if !slices.Equal(skipped.ExcludedTargets, []string{"beta"}) {
		t.Fatalf("ExcludedTargets = %v, want [beta]", skipped.ExcludedTargets)
	}
	if hasAttentionKind("beta", survey.ID, "survey_requested") {
		t.Fatalf("skipped target beta should not have survey_requested")
	}
	if !hasAttentionKind("gamma", survey.ID, "survey_requested") {
		t.Fatalf("unskipped target gamma should now have survey_requested")
	}

	// 8. Follow-up survey normalizes FollowUpOf and survives Reindex round-trip.
	followUp, _, err := h.CreateTicket(CreateTicketInput{
		Project:    "goldfish",
		Kind:       "discussion",
		Title:      "Goldfish v2 follow-up",
		Targets:    []string{"alpha"},
		FollowUpOf: strings.ToLower(survey.DisplayID()),
		Actor:      "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket follow-up: %v", err)
	}
	if followUp.FollowUpOf != survey.ID {
		t.Fatalf("FollowUpOf = %q, want %q", followUp.FollowUpOf, survey.ID)
	}

	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	gotSurvey, _, err := h.GetTicket(survey.ID, "")
	if err != nil {
		t.Fatalf("GetTicket survey after reindex: %v", err)
	}
	if !slices.Equal(gotSurvey.ExcludedTargets, []string{"beta"}) || gotSurvey.SurveyPingedAt == nil || gotSurvey.TargetPingedAt["alpha"].IsZero() {
		t.Fatalf("survey after reindex = %+v", gotSurvey)
	}
	gotFollowUp, _, err := h.GetTicket(followUp.ID, "")
	if err != nil {
		t.Fatalf("GetTicket followUp after reindex: %v", err)
	}
	if gotFollowUp.FollowUpOf != survey.ID {
		t.Fatalf("followUp.FollowUpOf after reindex = %q, want %q", gotFollowUp.FollowUpOf, survey.ID)
	}
}

func TestSurveyLifecycleSSEEvents(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer idx.Close()
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatalf("New hub: %v", err)
	}
	defer h.Close()

	for _, slug := range []string{"goldfish", "alpha", "beta", "gamma"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "human:matt"}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	subAlpha, err := h.Subscribe(ctx, index.EventFilter{ForProjects: []string{"alpha"}}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe alpha: %v", err)
	}
	defer subAlpha.Cancel()
	subBeta, err := h.Subscribe(ctx, index.EventFilter{ForProjects: []string{"beta"}}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe beta: %v", err)
	}
	defer subBeta.Cancel()
	subGamma, err := h.Subscribe(ctx, index.EventFilter{ForProjects: []string{"gamma"}}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe gamma: %v", err)
	}
	defer subGamma.Cancel()

	expectEvent := func(ch <-chan model.Event, name, wantType, wantTicket string) {
		t.Helper()
		select {
		case ev := <-ch:
			if ev.Type != wantType || ev.TicketID != wantTicket {
				t.Fatalf("%s got event (%s, %s), want (%s, %s)", name, ev.Type, ev.TicketID, wantType, wantTicket)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s timed out waiting for %s on %s", name, wantType, wantTicket)
		}
	}
	expectNoEvent := func(ch <-chan model.Event, name string) {
		t.Helper()
		select {
		case ev := <-ch:
			t.Fatalf("%s unexpectedly received event %+v", name, ev)
		case <-time.After(40 * time.Millisecond):
		}
	}

	// 1. Draft survey with @beta mention and ExcludedTargets must NOT wake alpha, beta, or gamma.
	draftTk, _, err := h.CreateTicket(CreateTicketInput{
		Project:         "goldfish",
		Kind:            "discussion",
		Title:           "Draft survey @beta",
		Topics:          []string{"ops"},
		Targets:         []string{"alpha", "beta", "gamma"},
		ExcludedTargets: []string{"gamma"},
		Draft:           true,
		Actor:           "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket draft: %v", err)
	}
	expectNoEvent(subAlpha.Live, "alpha-draft")
	expectNoEvent(subBeta.Live, "beta-draft")
	expectNoEvent(subGamma.Live, "gamma-draft")

	// 2. Active survey with ExcludedTargets wakes alpha and beta, never gamma.
	activeTk, _, err := h.CreateTicket(CreateTicketInput{
		Project:         "goldfish",
		Kind:            "discussion",
		Title:           "Active survey",
		Targets:         []string{"alpha", "beta", "gamma"},
		ExcludedTargets: []string{"gamma"},
		Actor:           "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket active: %v", err)
	}
	expectEvent(subAlpha.Live, "alpha-active", "ticket.created", activeTk.ID)
	expectEvent(subBeta.Live, "beta-active", "ticket.created", activeTk.ID)
	expectNoEvent(subGamma.Live, "gamma-excluded")

	// 3. Publish draft survey: wakes alpha and beta, not gamma.
	falseVal := false
	if _, err := h.UpdateTicket(draftTk.ID, UpdateTicketInput{
		Draft: &falseVal,
		Actor: "project:goldfish/agent",
	}); err != nil {
		t.Fatalf("publish draft: %v", err)
	}
	expectEvent(subAlpha.Live, "alpha-publish", "ticket.updated", draftTk.ID)
	expectEvent(subBeta.Live, "beta-publish", "ticket.updated", draftTk.ID)
	expectNoEvent(subGamma.Live, "gamma-publish")

	// 4. Alpha responds to activeTk (where beta is a target, not an @mention watcher), then pause and resume: only pending beta wakes.
	if _, _, _, err := h.AddComment(activeTk.ID, AddCommentInput{
		Body:  "alpha done",
		Actor: "project:alpha/agent",
	}); err != nil {
		t.Fatalf("alpha AddComment: %v", err)
	}
	expectNoEvent(subBeta.Live, "beta-comment-not-watcher")
	pausedStatus := "paused"
	if _, err := h.UpdateTicket(activeTk.ID, UpdateTicketInput{
		Status: &pausedStatus,
		Actor:  "project:goldfish/agent",
	}); err != nil {
		t.Fatalf("pause: %v", err)
	}
	expectNoEvent(subAlpha.Live, "alpha-pause")
	expectNoEvent(subBeta.Live, "beta-pause")
	expectNoEvent(subGamma.Live, "gamma-pause")

	inProgStatus := "in_progress"
	if _, err := h.UpdateTicket(activeTk.ID, UpdateTicketInput{
		Status: &inProgStatus,
		Actor:  "project:goldfish/agent",
	}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	expectNoEvent(subAlpha.Live, "alpha-resume-already-responded")
	expectEvent(subBeta.Live, "beta-resume-pending", "ticket.status_changed", activeTk.ID)
	expectNoEvent(subGamma.Live, "gamma-resume-excluded")

	// 5. Reping selected target alpha: wakes alpha only.
	if _, err := h.UpdateTicket(activeTk.ID, UpdateTicketInput{
		RepingTargets: []string{"alpha"},
		Actor:         "project:goldfish/agent",
	}); err != nil {
		t.Fatalf("reping alpha: %v", err)
	}
	// Actionable defaults: a metadata-only ticket.updated reaches project duty only through a metadata:true rule,
	// so a reping alone does not wake alpha in project-duty mode (D-AL3). Survey publish/resume still does.
	expectNoEvent(subAlpha.Live, "alpha-reping-target")
	expectNoEvent(subBeta.Live, "beta-reping-other")
	expectNoEvent(subGamma.Live, "gamma-reping-excluded")

	// 6. Reping all: wakes alpha and beta, not gamma.
	if _, err := h.UpdateTicket(activeTk.ID, UpdateTicketInput{
		Reping: true,
		Actor:  "project:goldfish/agent",
	}); err != nil {
		t.Fatalf("reping all: %v", err)
	}
	expectNoEvent(subAlpha.Live, "alpha-reping-all")
	expectNoEvent(subBeta.Live, "beta-reping-all")
	expectNoEvent(subGamma.Live, "gamma-reping-all-excluded")
}

func TestDraftCommentProposedCloseIssueAndReindex(t *testing.T) {
	h, _, ghTk := setupOutboxTestHub(t, nil)

	// Internal comment with CloseIssue must be rejected.
	if _, _, _, err := h.AddComment(ghTk.ID, AddCommentInput{
		Body:       "internal note",
		CloseIssue: true,
		Actor:      "project:proj/agent",
	}); err == nil {
		t.Fatalf("expected error for CloseIssue on internal comment")
	}

	// Public draft comment with CloseIssue=true persists across Reindex.
	_, c1, _, err := h.AddComment(ghTk.ID, AddCommentInput{
		Body:       "Fixed in main.",
		Visibility: model.VisibilityPublic,
		CloseIssue: true,
		Actor:      "project:proj/agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !c1.CloseIssue {
		t.Fatalf("expected c1.CloseIssue = true")
	}

	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	reloaded, err := h.index.GetComment(ghTk.ID, c1.ID)
	if err != nil {
		t.Fatalf("GetComment after Reindex: %v", err)
	}
	if !reloaded.CloseIssue {
		t.Fatalf("expected reloaded.CloseIssue = true after Reindex")
	}

	var published []string
	var closed []string
	h.SetCommentPublisher(PublishCommentFunc(func(_ context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error) {
		published = append(published, ref.Key+":"+body)
		return ExternalPublishResult{ExternalID: "c100", ExternalURL: ref.URL + "#c100"}, nil
	}))
	h.SetIssueCloser(CloseIssueFunc(func(_ context.Context, repo string, num int) error {
		closed = append(closed, fmt.Sprintf("%s#%d", repo, num))
		return nil
	}))

	// Approving with CloseIssueOverride=nil honors c1.CloseIssue == true.
	closedTk, _, err := h.ApproveOutboxComment(context.Background(), ghTk.ID, c1.ID, ApproveOutboxCommentInput{
		Actor: "human:matt",
	})
	if err != nil {
		t.Fatalf("ApproveOutboxComment: %v", err)
	}
	if len(published) != 1 || len(closed) != 1 || closed[0] != "o/r#42" {
		t.Fatalf("published=%v closed=%v, want 1 publish and [o/r#42]", published, closed)
	}
	if closedTk.ExternalState() != "closed" {
		t.Fatalf("ExternalState = %q, want closed", closedTk.ExternalState())
	}
}

func TestAllowedKindsIncludesPRForOrgSync(t *testing.T) {
	t.Parallel()
	newHub := func(orgs []config.GitHubOrgConfig) *Hub {
		t.Helper()
		dir := t.TempDir()
		cfg := &config.Config{
			StoreDir: filepath.Join(dir, "store"),
			DBPath:   filepath.Join(dir, "flapboard.db"),
			GitHubSync: config.GitHubOrgSyncConfig{
				Orgs: orgs,
			},
		}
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
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "alpha", DisplayName: "alpha"}); err != nil {
			t.Fatalf("AdoptProject: %v", err)
		}
		return h
	}

	// "pr" is in model.DefaultKinds, so default projects allow it even when org sync is disabled.
	hDisabled := newHub(nil)
	if !slices.Contains(hDisabled.AllowedKinds(model.InboxProject), "pr") {
		t.Fatal("inbox should allow pr via DefaultKinds")
	}
	if !slices.Contains(hDisabled.AllowedKinds("alpha"), "pr") {
		t.Fatal("alpha should allow pr via DefaultKinds")
	}
	// Custom kinds without "pr" still require org sync PRs to append "pr".
	if _, err := hDisabled.Store().UpdateProject("alpha", func(p *model.Project) error {
		p.Kinds = []string{"bug"}
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}
	if slices.Contains(hDisabled.AllowedKinds("alpha"), "pr") {
		t.Fatal("alpha with custom kinds should not allow pr when org sync is disabled")
	}

	hEnabled := newHub([]config.GitHubOrgConfig{{Org: "mschulkind-oss"}})
	if !slices.Contains(hEnabled.AllowedKinds(model.InboxProject), "pr") {
		t.Fatal("inbox should allow pr when org sync PRs are enabled")
	}
	if _, err := hEnabled.Store().UpdateProject("alpha", func(p *model.Project) error {
		p.Kinds = []string{"bug"}
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}
	if !slices.Contains(hEnabled.AllowedKinds("alpha"), "pr") {
		t.Fatal("alpha should allow pr when org sync PRs are enabled")
	}
}

func TestAddComment_BroadcastDoesNotAutoWatchAndSetsParentAuthor(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	for _, slug := range []string{"backplane", "onthequiet", "flapboard", "tillr", "yolo-jail"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, DisplayName: slug}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}

	tk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "backplane",
		Kind:    "discussion",
		Title:   "Broadcast survey",
		Body:    "Calling @onthequiet @flapboard @tillr @yolo-jail",
		Actor:   "project:backplane/agent",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Reply from project:onthequiet/agent on a >=4-watcher foreign broadcast thread must NOT auto-add project:onthequiet/agent.
	_, c1, _, err := h.AddComment(tk.ID, AddCommentInput{
		Actor: "project:onthequiet/agent",
		Body:  "Our response",
	})
	if err != nil {
		t.Fatal(err)
	}
	after, _, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(after.Watchers, "project:onthequiet/agent") {
		t.Fatalf("foreign broadcast reply unexpectedly auto-added project:onthequiet/agent to Watchers: %v", after.Watchers)
	}

	// Threaded reply populates parent_author in the comment.created event payload.
	sub, err := h.Subscribe(context.Background(), index.EventFilter{ForProjects: []string{"onthequiet"}}, "", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Cancel()
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{
		Actor:    "project:backplane/agent",
		ParentID: c1.ID,
		Body:     "Thanks!",
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-sub.Live:
		if got := ev.Payload["parent_author"]; got != "project:onthequiet/agent" {
			t.Fatalf("event payload parent_author = %v, want project:onthequiet/agent", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for comment.created event")
	}
}

// TestHubUpstreamTicketPerSidingOptIn checks that a siding listed in github_upstream.sidings
// may file upstream while the legacy global flag stays off, and other sidings stay refused.
func TestHubUpstreamTicketPerSidingOptIn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	for _, slug := range []string{"pi", "podman"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Type: model.BoardTypeExternal, Repo: "owner/" + slug, Actor: "human"}); err != nil {
			t.Fatal(err)
		}
	}
	piTk, _, err := h.CreateTicket(CreateTicketInput{Project: "pi", Kind: "bug", Title: "Crash", Actor: "project:tillr/agent"})
	if err != nil {
		t.Fatal(err)
	}
	podTk, _, err := h.CreateTicket(CreateTicketInput{Project: "podman", Kind: "bug", Title: "Crash", Actor: "project:tillr/agent"})
	if err != nil {
		t.Fatal(err)
	}

	h.SetIssueCreator(CreateIssueFunc(func(ctx context.Context, repo, title, body string) (IssueResult, error) {
		return IssueResult{Number: 7, URL: fmt.Sprintf("https://github.com/%s/issues/7", repo), Key: repo + "#7"}, nil
	}))
	h.SetConfig(&config.Config{
		StoreDir:       cfg.StoreDir,
		DBPath:         cfg.DBPath,
		GitHubUpstream: config.GitHubUpstreamConfig{Sidings: []string{" PI "}},
	})

	if _, _, err := h.UpstreamTicket(context.Background(), podTk.ID, UpstreamTicketInput{ApprovedBy: "human:matt"}); !errors.Is(err, ErrUpstreamDisabled) {
		t.Fatalf("non-opted siding err = %v, want ErrUpstreamDisabled", err)
	}
	updated, _, err := h.UpstreamTicket(context.Background(), piTk.ID, UpstreamTicketInput{ApprovedBy: "human:matt"})
	if err != nil {
		t.Fatalf("opted-in siding UpstreamTicket: %v", err)
	}
	if updated.Status != "upstreamed" || updated.ExternalRef == nil || updated.ExternalRef.Key != "owner/pi#7" {
		t.Fatalf("updated = %+v", updated)
	}
}

func TestHubUpstreamTicketNormalizesFullGitHubURLRepo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir:       filepath.Join(dir, "store"),
		DBPath:         filepath.Join(dir, "flapboard.db"),
		GitHubUpstream: config.GitHubUpstreamConfig{Enabled: true},
	}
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

	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "upstream-lib", Type: model.BoardTypeExternal, Repo: "owner/upstream-lib", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	var gotRepo string
	h.SetIssueCreator(CreateIssueFunc(func(ctx context.Context, repo, title, body string) (IssueResult, error) {
		gotRepo = repo
		return IssueResult{Number: 7, URL: "https://github.com/" + repo + "/issues/7"}, nil
	}))
	for _, raw := range []string{"https://github.com/owner/fixed-lib.git", "github.com/owner/fixed-lib/"} {
		gotRepo = ""
		tk, _, err := h.CreateTicket(CreateTicketInput{Project: "upstream-lib", Kind: "bug", Title: "Crash " + raw, Body: "Steps", Actor: "project:tillr/agent"})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := h.UpstreamTicket(context.Background(), tk.ID, UpstreamTicketInput{Repo: raw, ApprovedBy: "human:matt"}); err != nil {
			t.Fatalf("UpstreamTicket(%q): %v", raw, err)
		}
		if gotRepo != "owner/fixed-lib" {
			t.Fatalf("UpstreamTicket(%q) filed to %q, want owner/fixed-lib", raw, gotRepo)
		}
	}
}

func TestForProjectsAggregatesHonorAllowlist(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, DisplayName: slug}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}
	// alpha files into beta (a denied target when only alpha is allowed) and
	// alpha files a survey aimed at gamma.
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "beta", Kind: "task", Title: "from alpha", Actor: "project:alpha"}); err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "task", Title: "own", Actor: "project:alpha"}); err != nil {
		t.Fatalf("CreateTicket alpha: %v", err)
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "task", Title: "survey", Actor: "human", Targets: []string{"gamma"}}); err != nil {
		t.Fatalf("CreateTicket survey: %v", err)
	}

	allowAlpha := []string{"alpha"}
	out, err := h.OutgoingCountsForProjects(allowAlpha)
	if err != nil {
		t.Fatalf("OutgoingCountsForProjects: %v", err)
	}
	if out["alpha"][1] != 0 {
		t.Fatalf("alpha outgoing total with beta denied = %d, want 0 (target beta excluded)", out["alpha"][1])
	}
	if both, _ := h.OutgoingCountsForProjects([]string{"alpha", "beta"}); both["alpha"][1] != 1 {
		t.Fatalf("alpha outgoing total with both allowed = %d, want 1", both["alpha"][1])
	}
	if _, leaked := out["beta"]; leaked {
		t.Fatalf("denied reporter leaked into outgoing counts: %v", out)
	}

	if fs, err := h.FlowStatsForProjects("beta", allowAlpha, ""); err != nil || fs.Total != 0 {
		t.Fatalf("FlowStatsForProjects(beta, alpha-only) = total %d err %v, want empty", fs.Total, err)
	}
	if fs, err := h.FlowStatsForProjects("", allowAlpha, ""); err != nil || fs.Total != 2 {
		t.Fatalf("global FlowStatsForProjects total = %d err %v, want 2 (alpha only)", fs.Total, err)
	}

	// A newer survey in denied beta must not take the single LIMIT slot from alpha.
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "beta", Kind: "task", Title: "newer beta survey", Actor: "human", Targets: []string{"gamma"}}); err != nil {
		t.Fatalf("CreateTicket newer beta survey: %v", err)
	}
	if n, err := h.ActiveSurveyCountForProjects([]string{"gamma"}); err != nil || n != 0 {
		t.Fatalf("ActiveSurveyCountForProjects(gamma) = %d, %v; want 0", n, err)
	}
	if n, err := h.ActiveSurveyCountForProjects(allowAlpha); err != nil || n != 1 {
		t.Fatalf("ActiveSurveyCountForProjects(alpha) = %d, %v; want 1", n, err)
	}
	surveys, err := h.ListSurveysForProjects(nil, allowAlpha, 1)
	if err != nil {
		t.Fatalf("ListSurveysForProjects: %v", err)
	}
	if len(surveys) != 1 || surveys[0].Project != "alpha" {
		t.Fatalf("ListSurveysForProjects(alpha, limit=1) = %+v, want the alpha survey ahead of the newer denied beta survey", surveys)
	}
	if none, err := h.ListSurveysForProjects(nil, []string{}, 10); err != nil || len(none) != 0 {
		t.Fatalf("empty allowlist surveys = %d, %v; want 0", len(none), err)
	}
}

func TestResolveTicketVisibilityBranches(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, DisplayName: slug}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}
	// alpha: explicit project visibility. beta: unconfigured (fail closed).
	// gamma: docs default, roadmap path, and a path rule.
	if _, err := st.UpdateProject("alpha", func(p *model.Project) error {
		p.Visibility = model.VisibilityPeers
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject alpha: %v", err)
	}
	if _, err := st.UpdateProject("gamma", func(p *model.Project) error {
		p.Docs = &model.ProjectDocsConfig{
			DefaultVisibility: model.VisibilityPeers,
			Roadmap:           "roadmap.md",
			Rules: []model.DocVisibilityRule{
				{Pattern: "roadmap.md", Visibility: model.VisibilityPublic, Audience: []string{"team"}},
			},
		}
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject gamma: %v", err)
	}
	if err := idx.UpsertRoadmapSnapshot(model.RoadmapSnapshot{
		Project: "gamma",
		Entries: []model.RoadmapEntry{{RepoKey: "roadmap.md#item-a", Title: "A", Visibility: model.VisibilityPeers, AudienceTags: []string{"ops"}}},
	}); err != nil {
		t.Fatalf("UpsertRoadmapSnapshot: %v", err)
	}

	cases := []struct {
		name     string
		t        model.Ticket
		wantVis  string
		wantTags []string
	}{
		{"ordinary explicit project visibility", model.Ticket{Project: "alpha", Kind: "task"}, model.VisibilityPeers, nil},
		{"ordinary unconfigured project fails closed", model.Ticket{Project: "beta", Kind: "task"}, model.VisibilityPrivate, nil},
		{"ordinary docs default", model.Ticket{Project: "gamma", Kind: "task"}, model.VisibilityPeers, nil},
		{"ordinary missing project fails closed", model.Ticket{Project: "nope", Kind: "task"}, model.VisibilityPrivate, nil},
		{"roadmap indexed entry", model.Ticket{Project: "gamma", Kind: model.KindRoadmap, SourceRef: "roadmap.md#item-a"}, model.VisibilityPeers, []string{"ops"}},
		{"roadmap fragment stripped to path rule", model.Ticket{Project: "gamma", Kind: model.KindRoadmap, SourceRef: "roadmap.md#unindexed"}, model.VisibilityPublic, []string{"team"}},
		{"roadmap empty path uses docs roadmap", model.Ticket{Project: "gamma", Kind: model.KindRoadmap, SourceRef: "#unindexed"}, model.VisibilityPublic, []string{"team"}},
		{"roadmap unmatched path uses docs default", model.Ticket{Project: "gamma", Kind: model.KindRoadmap, SourceRef: "other.md#x"}, model.VisibilityPeers, nil},
		{"roadmap without docs fails closed", model.Ticket{Project: "beta", Kind: model.KindRoadmap, SourceRef: "roadmap.md#x"}, model.VisibilityPrivate, nil},
		{"roadmap missing project fails closed", model.Ticket{Project: "nope", Kind: model.KindRoadmap, SourceRef: "roadmap.md#x"}, model.VisibilityPrivate, nil},
		{"roadmap without source ref uses project visibility", model.Ticket{Project: "gamma", Kind: model.KindRoadmap}, model.VisibilityPeers, nil},
	}
	for _, c := range cases {
		vis, tags := h.ResolveTicketVisibility(c.t)
		if vis != c.wantVis {
			t.Errorf("%s: visibility = %q, want %q", c.name, vis, c.wantVis)
		}
		if !slices.Equal(tags, c.wantTags) {
			t.Errorf("%s: audience tags = %v, want %v", c.name, tags, c.wantTags)
		}
	}
}

func TestForProjectsWrappersHonorAllowlist(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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

	for _, slug := range []string{"alpha", "beta"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, DisplayName: slug}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}
	// Survey in beta, followup in alpha and beta, and an untargeted ticket in the inbox.
	survey, _, err := h.CreateTicket(CreateTicketInput{Project: "beta", Kind: "task", Title: "survey", Actor: "human", Targets: []string{"alpha"}})
	if err != nil {
		t.Fatalf("CreateTicket survey: %v", err)
	}
	for _, proj := range []string{"alpha", "beta"} {
		if _, _, err := h.CreateTicket(CreateTicketInput{Project: proj, Kind: "task", Title: "followup " + proj, Actor: "human", Context: map[string]string{"survey": survey.ID}}); err != nil {
			t.Fatalf("CreateTicket followup %s: %v", proj, err)
		}
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Kind: "task", Title: "loose", Actor: "human"}); err != nil {
		t.Fatalf("CreateTicket inbox: %v", err)
	}

	fu, err := h.ListSurveyFollowupsForProjects(survey.ID, []string{"alpha"})
	if err != nil {
		t.Fatalf("ListSurveyFollowupsForProjects: %v", err)
	}
	if len(fu) != 1 || fu[0].Project != "alpha" {
		t.Fatalf("ListSurveyFollowupsForProjects(alpha) = %+v, want one alpha followup", fu)
	}
	if none, err := h.ListSurveyFollowupsForProjects(survey.ID, []string{}); err != nil || len(none) != 0 {
		t.Fatalf("empty allowlist followups = %d, %v; want 0", len(none), err)
	}

	if sum, err := h.ExternalSummaryForProjects([]string{"alpha"}); err != nil || sum.TotalCount != 0 {
		t.Fatalf("ExternalSummaryForProjects(alpha) = %+v, %v; want no inbox tickets", sum, err)
	}
	if sum, err := h.ExternalSummaryForProjects([]string{model.InboxProject}); err != nil || sum.TotalCount != 1 {
		t.Fatalf("ExternalSummaryForProjects(inbox) = %+v, %v; want the inbox ticket", sum, err)
	}

	if out, err := h.ListOutboxCommentsForProjects("", []string{}); err != nil || len(out) != 0 {
		t.Fatalf("ListOutboxCommentsForProjects(empty allowlist) = %d, %v; want 0", len(out), err)
	}
}

func newRequestTestHub(t *testing.T) *Hub {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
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
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "qa", Actor: "project:qa/agent"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	return h
}

func TestFileRequestRejectsBadInput(t *testing.T) {
	h := newRequestTestHub(t)
	base := CreateTicketInput{Project: "qa", Kind: "feature", Title: "Ship?", Actor: "a"}
	cases := map[string]FileRequestInput{
		"inbox":           {Ticket: CreateTicketInput{Project: "inbox", Kind: "feature", Title: "x", Actor: "a"}, Type: model.RequestTypeDecision, Principal: "participant:p"},
		"empty project":   {Ticket: CreateTicketInput{Kind: "feature", Title: "x", Actor: "a"}, Type: model.RequestTypeDecision, Principal: "participant:p"},
		"invalid type":    {Ticket: base, Type: "vote", Principal: "participant:p"},
		"empty principal": {Ticket: base, Type: model.RequestTypeDecision},
	}
	for name, in := range cases {
		if _, _, err := h.FileRequest(in); err == nil {
			t.Errorf("%s: FileRequest accepted bad input", name)
		}
	}
}

func TestFileRequestRecordsPrincipalNotActor(t *testing.T) {
	h := newRequestTestHub(t)
	tk, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "Approve release", Actor: "some/agent"},
		Type:      model.RequestTypeApproval,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	got, _, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if got.Request == nil || got.Request.Requester != "participant:qa-bot" || got.Request.Type != model.RequestTypeApproval {
		t.Fatalf("request = %+v", got.Request)
	}
	if got.Request.LatestOutcome != "" {
		t.Fatalf("latest outcome = %q, want empty", got.Request.LatestOutcome)
	}
}

func TestApprovalFulfillmentGuard(t *testing.T) {
	h := newRequestTestHub(t)
	tk, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "Approve", Actor: "a"},
		Type:      model.RequestTypeApproval,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	resolved := "resolved"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: &resolved, Actor: "a"}); !errors.Is(err, ErrRequestUnfulfilled) {
		t.Fatalf("resolve without response: err=%v, want ErrRequestUnfulfilled", err)
	}
	respond := func(outcome string) {
		t.Helper()
		// KeepOpen pins the status so this test exercises only the fulfillment guard.
		if _, _, _, err := h.RecordResponse(tk.ID, RecordResponseInput{
			Comment:    AddCommentInput{Body: "answer", Actor: "matt"},
			Outcome:    outcome,
			Respondent: "matt",
			Principal:  "participant:qa-bot",
			KeepOpen:   true,
		}); err != nil {
			t.Fatalf("RecordResponse %s: %v", outcome, err)
		}
	}
	respond(model.OutcomeChangesRequested)
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: &resolved, Actor: "a"}); !errors.Is(err, ErrRequestUnfulfilled) {
		t.Fatalf("resolve after changes_requested: err=%v", err)
	}
	respond(model.OutcomeGranted)
	after, _, _, _ := h.RecordResponse(tk.ID, RecordResponseInput{Comment: AddCommentInput{Body: "later", Actor: "matt"}, Outcome: model.OutcomeRefused, Respondent: "matt", Principal: "participant:qa-bot", KeepOpen: true})
	if after.Status != tk.Status {
		t.Fatalf("recording a response changed status to %q", after.Status)
	}
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: &resolved, Actor: "a"}); !errors.Is(err, ErrRequestUnfulfilled) {
		t.Fatalf("resolve after later refusal: err=%v", err)
	}
}

func TestDecisionAnsweredNoCanResolve(t *testing.T) {
	h := newRequestTestHub(t)
	tk, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "Proceed?", Body: "Proceed?", Actor: "a"},
		Type:      model.RequestTypeDecision,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	if _, _, _, err := h.RecordResponse(tk.ID, RecordResponseInput{
		Comment:    AddCommentInput{Body: "no", Actor: "matt"},
		Outcome:    model.OutcomeAnswered,
		Respondent: "matt",
		Principal:  "participant:qa-bot",
	}); err != nil {
		t.Fatalf("RecordResponse: %v", err)
	}
	resolved := "resolved"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: &resolved, Actor: "a"}); err != nil {
		t.Fatalf("resolve after answered decision: %v", err)
	}
}

func TestRecordResponseRejections(t *testing.T) {
	h := newRequestTestHub(t)
	plain, _, err := h.CreateTicket(CreateTicketInput{Project: "qa", Kind: "feature", Title: "plain", Actor: "a"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	req, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "approve", Actor: "a"},
		Type:      model.RequestTypeApproval,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	ok := RecordResponseInput{Comment: AddCommentInput{Body: "x", Actor: "matt"}, Outcome: model.OutcomeGranted, Respondent: "matt", Principal: "participant:qa-bot"}
	cases := map[string]struct {
		id string
		in RecordResponseInput
	}{
		"no request record":  {plain.ID, ok},
		"mismatched outcome": {req.ID, func() RecordResponseInput { in := ok; in.Outcome = model.OutcomeAnswered; return in }()},
		"public visibility":  {req.ID, func() RecordResponseInput { in := ok; in.Comment.Visibility = model.VisibilityPublic; return in }()},
		"empty respondent":   {req.ID, func() RecordResponseInput { in := ok; in.Respondent = " "; return in }()},
		"empty principal":    {req.ID, func() RecordResponseInput { in := ok; in.Principal = ""; return in }()},
	}
	for name, c := range cases {
		if _, _, _, err := h.RecordResponse(c.id, c.in); err == nil {
			t.Errorf("%s: RecordResponse accepted bad input", name)
		}
	}
}

func TestRequestRecordsSurviveReindex(t *testing.T) {
	h := newRequestTestHub(t)
	tk, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "approve", Actor: "a"},
		Type:      model.RequestTypeApproval,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	_, c, _, err := h.RecordResponse(tk.ID, RecordResponseInput{Comment: AddCommentInput{Body: "x", Actor: "matt"}, Outcome: model.OutcomeGranted, Respondent: "matt", Principal: "participant:qa-bot"})
	if err != nil {
		t.Fatalf("RecordResponse: %v", err)
	}
	check := func(stage string) {
		t.Helper()
		got, comments, err := h.GetTicket(tk.ID, "")
		if err != nil {
			t.Fatalf("%s GetTicket: %v", stage, err)
		}
		if got.Request == nil || got.Request.LatestOutcome != model.OutcomeGranted || got.Request.Requester != "participant:qa-bot" {
			t.Fatalf("%s request = %+v", stage, got.Request)
		}
		var found bool
		for _, cm := range comments {
			if cm.ID == c.ID {
				found = true
				if cm.Response == nil || cm.Response.Recorder != "participant:qa-bot" || cm.Response.Respondent != "matt" {
					t.Fatalf("%s response = %+v", stage, cm.Response)
				}
			}
		}
		if !found {
			t.Fatalf("%s comment %s missing", stage, c.ID)
		}
	}
	check("before reindex")
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	check("after reindex")
}

func TestFailedQAApprovalRepairThenGranted(t *testing.T) {
	h := newRequestTestHub(t)
	req, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "Release approval", Actor: "a"},
		Type:      model.RequestTypeApproval,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	if _, _, _, err := h.RecordResponse(req.ID, RecordResponseInput{Comment: AddCommentInput{Body: "fix QA", Actor: "matt"}, Outcome: model.OutcomeChangesRequested, Respondent: "matt", Principal: "participant:qa-bot"}); err != nil {
		t.Fatalf("RecordResponse changes_requested: %v", err)
	}
	repair, _, err := h.CreateTicket(CreateTicketInput{Project: "qa", Kind: "task", Title: "Repair QA failure", Actor: "a"})
	if err != nil {
		t.Fatalf("CreateTicket repair: %v", err)
	}
	if _, err := h.UpdateTicket(req.ID, UpdateTicketInput{AddDependsOn: []string{repair.ID}, Actor: "a"}); err != nil {
		t.Fatalf("UpdateTicket add prerequisite: %v", err)
	}
	if _, _, _, err := h.RecordResponse(req.ID, RecordResponseInput{Comment: AddCommentInput{Body: "granted", Actor: "matt"}, Outcome: model.OutcomeGranted, Respondent: "matt", Principal: "participant:qa-bot"}); err != nil {
		t.Fatalf("RecordResponse granted: %v", err)
	}
	resolved := "resolved"
	if _, err := h.UpdateTicket(req.ID, UpdateTicketInput{Status: &resolved, Actor: "a"}); err != nil {
		t.Fatalf("resolve after granted: %v", err)
	}
}

func TestFeatureDependsOnTwoRequests(t *testing.T) {
	h := newRequestTestHub(t)
	var reqs []string
	for _, title := range []string{"Decide scope", "Approve launch"} {
		typ := model.RequestTypeDecision
		outcome := model.OutcomeAnswered
		if title == "Approve launch" {
			typ, outcome = model.RequestTypeApproval, model.OutcomeGranted
		}
		tk, _, err := h.FileRequest(FileRequestInput{
			Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: title, Actor: "a"},
			Type:      typ,
			Principal: "participant:qa-bot",
		})
		if err != nil {
			t.Fatalf("FileRequest %s: %v", title, err)
		}
		if _, _, _, err := h.RecordResponse(tk.ID, RecordResponseInput{Comment: AddCommentInput{Body: "ok", Actor: "matt"}, Outcome: outcome, Respondent: "matt", Principal: "participant:qa-bot"}); err != nil {
			t.Fatalf("RecordResponse %s: %v", title, err)
		}
		reqs = append(reqs, tk.ID)
	}
	feat, _, err := h.CreateTicket(CreateTicketInput{Project: "qa", Kind: "feature", Title: "Ship", Actor: "a", DependsOn: reqs})
	if err != nil {
		t.Fatalf("CreateTicket with two gates: %v", err)
	}
	if len(feat.DependsOn) != 2 {
		t.Fatalf("depends_on = %v, want two gates", feat.DependsOn)
	}
}

func TestRequestEventsCarryNoRequestOrResponseData(t *testing.T) {
	h := newRequestTestHub(t)
	tk, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "Approve", Actor: "some/agent"},
		Type:      model.RequestTypeApproval,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	if _, _, _, err := h.RecordResponse(tk.ID, RecordResponseInput{Comment: AddCommentInput{Body: "ok", Actor: "matt-actor"}, Outcome: model.OutcomeGranted, Respondent: "matt", Principal: "participant:qa-bot"}); err != nil {
		t.Fatalf("RecordResponse: %v", err)
	}
	resolved := "resolved"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: &resolved, Actor: "a"}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	evs, err := h.index.EventsSince(0, index.EventFilter{Projects: []string{"qa"}, IncludeSelf: true})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	if len(evs) == 0 {
		t.Fatal("no events recorded")
	}
	for _, ev := range evs {
		raw, _ := json.Marshal(ev.Payload)
		if ev.Type == "ticket.response_recorded" {
			// The additive response event carries exactly the keys the contract names (request_type
			// included); it never carries bodies, requester, recorder, or principal identities.
			if len(ev.Payload) != 7 {
				t.Fatalf("response_recorded payload %s has %d keys, want 7", raw, len(ev.Payload))
			}
			for _, banned := range []string{"requester", "recorder", "participant:qa-bot", "body"} {
				if strings.Contains(string(raw), banned) {
					t.Fatalf("event %s payload %s contains %q", ev.Type, raw, banned)
				}
			}
			continue
		}
		for _, banned := range []string{"request", "response", "requester", "recorder", "participant:qa-bot"} {
			if strings.Contains(string(raw), banned) {
				t.Fatalf("event %s payload %s contains %q", ev.Type, raw, banned)
			}
		}
	}
}

func TestListTicketsRequestSurvivesReindexAndOrphansStayAbsent(t *testing.T) {
	h := newRequestTestHub(t)
	tk, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "Approve", Actor: "a"},
		Type:      model.RequestTypeApproval,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	if _, _, _, err := h.RecordResponse(tk.ID, RecordResponseInput{Comment: AddCommentInput{Body: "ok", Actor: "matt"}, Outcome: model.OutcomeRefused, Respondent: "matt", Principal: "participant:qa-bot"}); err != nil {
		t.Fatalf("RecordResponse: %v", err)
	}
	check := func(stage string, wantRequests int) {
		t.Helper()
		list, err := h.ListTickets(index.ListFilter{Projects: []string{"qa"}})
		if err != nil {
			t.Fatalf("%s ListTickets: %v", stage, err)
		}
		n := 0
		for _, x := range list {
			if x.Request != nil {
				n++
				if x.Request.LatestOutcome != model.OutcomeRefused {
					t.Fatalf("%s latest outcome = %q", stage, x.Request.LatestOutcome)
				}
			}
		}
		if n != wantRequests {
			t.Fatalf("%s request tickets = %d, want %d", stage, n, wantRequests)
		}
	}
	check("before reindex", 1)
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	check("after reindex", 1)
}

func TestIdempotencyKeysDoNotCrossOrdinaryAndRequestWrites(t *testing.T) {
	h := newRequestTestHub(t)
	ord, _, err := h.CreateTicket(CreateTicketInput{Project: "qa", Kind: "feature", Title: "Ordinary", Actor: "a", IdempotencyKey: "K-ticket"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	// A request filed under an ordinary ticket's key must not replay that ticket.
	if _, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "Ship?", Actor: "a", IdempotencyKey: "K-ticket"},
		Type:      model.RequestTypeDecision,
		Principal: "participant:p",
	}); err == nil {
		t.Fatalf("FileRequest replayed an ordinary ticket key")
	}
	// An ordinary create under a request's key must not replay the request.
	reqTk, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "Ship?", Actor: "a", IdempotencyKey: "K-req"},
		Type:      model.RequestTypeDecision,
		Principal: "participant:p",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "qa", Kind: "feature", Title: "x", Actor: "a", IdempotencyKey: "K-req"}); err == nil {
		t.Fatalf("CreateTicket replayed a request key")
	}
	// Legitimate retries of each kind still replay.
	if got, replay, err := h.CreateTicket(CreateTicketInput{Project: "qa", Kind: "feature", Title: "Ordinary", Actor: "a", IdempotencyKey: "K-ticket"}); err != nil || !replay || got.ID != ord.ID {
		t.Fatalf("ordinary retry: got %v replay=%v err=%v", got.ID, replay, err)
	}
	if got, replay, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "Ship?", Actor: "a", IdempotencyKey: "K-req"},
		Type:      model.RequestTypeDecision,
		Principal: "participant:p",
	}); err != nil || !replay || got.ID != reqTk.ID {
		t.Fatalf("request retry: got %v replay=%v err=%v", got.ID, replay, err)
	}
}

func TestResponseKeyDoesNotReplayOrdinaryComment(t *testing.T) {
	h := newRequestTestHub(t)
	reqTk, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "Approve?", Actor: "a"},
		Type:      model.RequestTypeApproval,
		Principal: "participant:p",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	if _, _, _, err := h.AddComment(reqTk.ID, AddCommentInput{Body: "chatter", Actor: "a", IdempotencyKey: "K-c"}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	in := RecordResponseInput{
		Comment:    AddCommentInput{Body: "ok", Actor: "a", IdempotencyKey: "K-c"},
		Outcome:    model.OutcomeGranted,
		Respondent: "participant:r",
		Principal:  "participant:r",
	}
	if _, _, replay, err := h.RecordResponse(reqTk.ID, in); err == nil || replay {
		t.Fatalf("RecordResponse replayed an ordinary comment: replay=%v err=%v", replay, err)
	}
	got, _, err := h.GetTicket(reqTk.ID, "")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if got.Request == nil || got.Request.LatestOutcome != "" {
		t.Fatalf("request outcome = %+v, want none recorded", got.Request)
	}
	// A legitimate response retry replays the response.
	in.Comment.IdempotencyKey = "K-resp"
	_, c1, _, err := h.RecordResponse(reqTk.ID, in)
	if err != nil {
		t.Fatalf("RecordResponse: %v", err)
	}
	_, c2, replay, err := h.RecordResponse(reqTk.ID, in)
	if err != nil || !replay || c2.ID != c1.ID || c2.Response == nil {
		t.Fatalf("response retry: replay=%v id=%s/%s err=%v", replay, c1.ID, c2.ID, err)
	}
}

func newTG7cHub(t *testing.T) *Hub {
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
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "dotfiles", Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	return h
}

func tg7cCreate(t *testing.T, h *Hub, title string, deps ...string) model.Ticket {
	t.Helper()
	tk, _, err := h.CreateTicket(CreateTicketInput{Project: "dotfiles", Kind: "task", Title: title, DependsOn: deps, Actor: "project:dotfiles/agent"})
	if err != nil {
		t.Fatalf("CreateTicket %s: %v", title, err)
	}
	return tk
}

func tg7cAddDep(h *Hub, id string, deps ...string) error {
	_, err := h.UpdateTicket(id, UpdateTicketInput{AddDependsOn: deps, Actor: "project:dotfiles/agent"})
	return err
}

func TestDependencyWritesRefuseCyclesSelfAndMissing(t *testing.T) {
	h := newTG7cHub(t)
	a := tg7cCreate(t, h, "a")
	b := tg7cCreate(t, h, "b", a.ID)

	if err := tg7cAddDep(h, a.ID, b.ID); err == nil {
		t.Fatalf("expected cycle refusal adding %s -> %s", a.ID, b.ID)
	}
	if err := tg7cAddDep(h, a.ID, a.ID); err == nil {
		t.Fatalf("expected self-link refusal")
	}
	if err := tg7cAddDep(h, a.ID, "DOTFILES-999"); err == nil {
		t.Fatalf("expected missing-target refusal")
	}
	before, _, _ := h.GetTicket(a.ID, "")
	if len(before.DependsOn) != 0 {
		t.Fatalf("refused update mutated depends_on: %v", before.DependsOn)
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "dotfiles", Kind: "task", Title: "bad", DependsOn: []string{"DOTFILES-999"}, Actor: "project:dotfiles/agent"}); err == nil {
		t.Fatalf("expected missing-target create refusal")
	}
	all, err := h.ListTickets(index.ListFilter{Projects: []string{"dotfiles"}})
	if err != nil {
		t.Fatalf("ListTickets: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("refused create left a ticket behind: %d tickets", len(all))
	}
}

func TestDependencyBatchAddRemoveValidatesOnlyNetNew(t *testing.T) {
	h := newTG7cHub(t)
	a := tg7cCreate(t, h, "a")
	b := tg7cCreate(t, h, "b", a.ID)
	// Adding a->b (which would close a cycle) while removing b->a in the same batch nets to no new cycle
	// only if the removal is applied; a->b is net-new against a post-removal graph, so it must still be refused
	// when a->b would close a cycle against the remaining graph.
	if _, err := h.UpdateTicket(a.ID, UpdateTicketInput{AddDependsOn: []string{b.ID}, RemoveDependsOn: []string{b.ID}, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("add+remove of same target should net to no change: %v", err)
	}
	// Removing the existing b->a link while adding a->b is valid: the final graph has no cycle.
	if _, err := h.UpdateTicket(b.ID, UpdateTicketInput{RemoveDependsOn: []string{a.ID}, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("remove b->a: %v", err)
	}
	if _, err := h.UpdateTicket(a.ID, UpdateTicketInput{AddDependsOn: []string{b.ID}, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("add a->b after removing b->a should be valid: %v", err)
	}
}

func TestDependencyDiamondIsNotACycle(t *testing.T) {
	h := newTG7cHub(t)
	d := tg7cCreate(t, h, "d")
	b := tg7cCreate(t, h, "b", d.ID)
	c := tg7cCreate(t, h, "c", d.ID)
	a := tg7cCreate(t, h, "a", b.ID, c.ID)
	if err := tg7cAddDep(h, a.ID, d.ID); err != nil {
		t.Fatalf("diamond a->d must be allowed: %v", err)
	}
}

func TestDependencyLegacyLoopDoesNotBlockUnrelatedWrites(t *testing.T) {
	h := newTG7cHub(t)
	x := tg7cCreate(t, h, "x")
	y := tg7cCreate(t, h, "y", x.ID)
	z := tg7cCreate(t, h, "z")
	// Force a legacy two-node cycle directly on disk, bypassing the checked write path.
	if _, err := h.store.UpdateTicket(x.ID, func(tk *model.Ticket) error { tk.DependsOn = []string{y.ID}; return nil }); err != nil {
		t.Fatalf("seed legacy loop: %v", err)
	}
	if _, err := h.UpdateTicket(x.ID, UpdateTicketInput{Title: ptrTG7c("x renamed"), Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("non-dependency update must not consult the graph: %v", err)
	}
	if err := tg7cAddDep(h, x.ID, z.ID); err != nil {
		t.Fatalf("net-new non-cyclic link on a legacy loop must be accepted: %v", err)
	}
	// Repairing the loop by removing one edge is allowed.
	if _, err := h.UpdateTicket(x.ID, UpdateTicketInput{RemoveDependsOn: []string{y.ID}, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("removing a legacy loop edge: %v", err)
	}
	rx, _, _ := h.store.GetTicket(x.ID)
	if slices.Contains(rx.DependsOn, y.ID) || !slices.Contains(rx.DependsOn, z.ID) {
		t.Fatalf("after loop repair x deps = %v", rx.DependsOn)
	}
}

func TestDependencyLegacySelfLoopIsRemovable(t *testing.T) {
	h := newTG7cHub(t)
	x := tg7cCreate(t, h, "x")
	if _, err := h.store.UpdateTicket(x.ID, func(tk *model.Ticket) error { tk.DependsOn = []string{x.ID}; return nil }); err != nil {
		t.Fatalf("seed legacy self-loop: %v", err)
	}
	if _, err := h.UpdateTicket(x.ID, UpdateTicketInput{Title: ptrTG7c("x renamed"), Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("unrelated update with legacy self-loop: %v", err)
	}
	if _, err := h.UpdateTicket(x.ID, UpdateTicketInput{RemoveDependsOn: []string{x.ID}, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("removing legacy self-loop: %v", err)
	}
	rx, _, _ := h.store.GetTicket(x.ID)
	if len(rx.DependsOn) != 0 {
		t.Fatalf("self-loop not repaired: deps=%v", rx.DependsOn)
	}
}

func ptrTG7c(s string) *string { return &s }

func TestDependencyDeclarationAttribution(t *testing.T) {
	h := newTG7cHub(t)
	a := tg7cCreate(t, h, "a")
	b, _, err := h.CreateTicket(CreateTicketInput{Project: "dotfiles", Kind: "task", Title: "b", DependsOn: []string{a.ID}, Actor: "project:dotfiles/agent", Principal: "tok:alice"})
	if err != nil {
		t.Fatalf("create b: %v", err)
	}
	raw, _, err := h.store.GetTicket(b.ID)
	if err != nil {
		t.Fatalf("store.GetTicket: %v", err)
	}
	if len(raw.DependencyDeclarations) != 1 {
		t.Fatalf("want 1 declaration, got %d", len(raw.DependencyDeclarations))
	}
	d := raw.DependencyDeclarations[0]
	if d.Project != "dotfiles" || d.Principal != "tok:alice" || d.Actor != "project:dotfiles/agent" {
		t.Fatalf("declaration = %+v", d)
	}
	// Ticket JSON never carries declarations.
	if raw.DependencyDeclarations == nil {
		t.Fatalf("expected declarations on canonical ticket")
	}
	// A no-op re-add keeps the original declaration.
	if _, err := h.UpdateTicket(b.ID, UpdateTicketInput{AddDependsOn: []string{a.ID}, Actor: "project:dotfiles/other", Principal: "tok:bob"}); err != nil {
		t.Fatalf("no-op re-add: %v", err)
	}
	raw, _, _ = h.store.GetTicket(b.ID)
	if len(raw.DependencyDeclarations) != 1 || raw.DependencyDeclarations[0].Principal != "tok:alice" {
		t.Fatalf("no-op re-add changed declaration: %+v", raw.DependencyDeclarations)
	}
	// Removing the link drops the declaration.
	if _, err := h.UpdateTicket(b.ID, UpdateTicketInput{RemoveDependsOn: []string{a.ID}, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	raw, _, _ = h.store.GetTicket(b.ID)
	if len(raw.DependencyDeclarations) != 0 {
		t.Fatalf("removal left declarations: %+v", raw.DependencyDeclarations)
	}
}

func TestDependencyDeclarationOmitsEmptyPrincipalAndSurvivesMove(t *testing.T) {
	h := newTG7cHub(t)
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "sysadmin", Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	a := tg7cCreate(t, h, "a")
	b := tg7cCreate(t, h, "b")
	if _, err := h.UpdateTicket(b.ID, UpdateTicketInput{AddDependsOn: []string{a.ID}, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("add: %v", err)
	}
	raw, _, _ := h.store.GetTicket(b.ID)
	if len(raw.DependencyDeclarations) != 0 || len(raw.DependsOn) != 1 || raw.DependsOn[0] != a.ID {
		t.Fatalf("empty principal must omit declaration: deps=%v decls=%+v", raw.DependsOn, raw.DependencyDeclarations)
	}
	newID, _, err := h.MoveTicket(a.ID, MoveTicketInput{TargetProject: "sysadmin", Actor: "project:dotfiles/agent"})
	if err != nil {
		t.Fatalf("MoveTicket: %v", err)
	}
	raw, _, _ = h.store.GetTicket(b.ID)
	if len(raw.DependencyDeclarations) != 0 || len(raw.DependsOn) != 1 || raw.DependsOn[0] != a.ID {
		t.Fatalf("move must not rewrite links: deps=%v decls=%+v new=%s", raw.DependsOn, raw.DependencyDeclarations, newID)
	}
}

func newTG7cHubDir(t *testing.T) (*Hub, string) {
	t.Helper()
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "store")
	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := New(&config.Config{StoreDir: storeDir, DBPath: filepath.Join(dir, "flapboard.db")}, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "dotfiles", Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	return h, storeDir
}

func TestDependencyAmbiguousAliasRefusedAsMissing(t *testing.T) {
	h := newTG7cHub(t)
	a := tg7cCreate(t, h, "a")
	b := tg7cCreate(t, h, "b")
	c := tg7cCreate(t, h, "c")
	for _, id := range []string{a.ID, b.ID} {
		if _, err := h.store.UpdateTicket(id, func(tk *model.Ticket) error {
			tk.Aliases = append(tk.Aliases, "shared-old")
			return nil
		}); err != nil {
			t.Fatalf("alias %s: %v", id, err)
		}
	}
	// Dependent a itself holds the ambiguous alias: refused as missing, never as self-link.
	err := tg7cAddDep(h, a.ID, "shared-old")
	if err == nil || !strings.Contains(err.Error(), `dependency ticket "shared-old" not found`) || strings.Contains(err.Error(), "itself") {
		t.Fatalf("self-holder ambiguous add: want missing refusal, got %v", err)
	}
	// Create with an ambiguous alias plus a sibling token: refused, nothing created.
	before, _ := h.index.ListTickets(index.ListFilter{})
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "dotfiles", Kind: "task", Title: "d", DependsOn: []string{"shared-old", "tg-missing-sibling"}, Actor: "project:dotfiles/agent"}); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("ambiguous create: want not-found refusal, got %v", err)
	}
	after, _ := h.index.ListTickets(index.ListFilter{})
	if len(after) != len(before) {
		t.Fatalf("refused create still wrote a ticket: before=%d after=%d", len(before), len(after))
	}
	// Legacy stored ambiguous reference is removable by its normalized key.
	if _, err := h.store.UpdateTicket(c.ID, func(tk *model.Ticket) error {
		tk.DependsOn = []string{"shared-old"}
		return nil
	}); err != nil {
		t.Fatalf("seed ambiguous stored ref: %v", err)
	}
	if _, err := h.UpdateTicket(c.ID, UpdateTicketInput{RemoveDependsOn: []string{"shared-old"}, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("remove ambiguous stored ref: %v", err)
	}
	rc, _, _ := h.store.GetTicket(c.ID)
	if len(rc.DependsOn) != 0 {
		t.Fatalf("ambiguous stored ref not removed by key: %v", rc.DependsOn)
	}
}

func TestDependencyConcurrentOpposingUpdatesWriteNoCycle(t *testing.T) {
	h := newTG7cHub(t)
	a := tg7cCreate(t, h, "a")
	b := tg7cCreate(t, h, "b")
	var wg sync.WaitGroup
	errs := make([]error, 2)
	start := make(chan struct{})
	for i, pair := range [][2]string{{a.ID, b.ID}, {b.ID, a.ID}} {
		wg.Add(1)
		go func(i int, from, to string) {
			defer wg.Done()
			<-start
			errs[i] = tg7cAddDep(h, from, to)
		}(i, pair[0], pair[1])
	}
	close(start)
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		}
	}
	if ok != 1 {
		t.Fatalf("exactly one opposing write must succeed, got %d (%v)", ok, errs)
	}
	ra, _, _ := h.store.GetTicket(a.ID)
	rb, _, _ := h.store.GetTicket(b.ID)
	if slices.Contains(ra.DependsOn, b.ID) && slices.Contains(rb.DependsOn, a.ID) {
		t.Fatalf("cycle written: a=%v b=%v", ra.DependsOn, rb.DependsOn)
	}
}

func TestDependencyUnreadableUnrelatedTicketBlocksOnlyDependencyWrites(t *testing.T) {
	h, storeDir := newTG7cHubDir(t)
	a := tg7cCreate(t, h, "a")
	b := tg7cCreate(t, h, "b")
	c := tg7cCreate(t, h, "c")
	matches, err := filepath.Glob(filepath.Join(storeDir, "*", c.ID+"-*", "ticket.md"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("locate ticket.md for %s: %v %v", c.ID, matches, err)
	}
	if err := os.WriteFile(matches[0], []byte("---\n: [bad\n---\n"), 0o644); err != nil {
		t.Fatalf("corrupt: %v", err)
	}
	if _, _, err := h.CreateTicket(CreateTicketInput{Project: "dotfiles", Kind: "task", Title: "d", Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("ordinary create blocked by unrelated corrupt ticket: %v", err)
	}
	if _, err := h.UpdateTicket(a.ID, UpdateTicketInput{Status: ptrTG7c("resolved"), Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("status-only update blocked: %v", err)
	}
	if _, _, err := h.MoveTicket(b.ID, MoveTicketInput{TargetProject: "dotfiles", Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("move blocked by unrelated corrupt ticket: %v", err)
	}
	if err := tg7cAddDep(h, a.ID, b.ID); err == nil {
		t.Fatalf("checked dependency write must fail closed on unreadable ticket.md")
	}
}

func TestDependencyAliasCycleRefusalDisclosesOnlyCallerTerms(t *testing.T) {
	h := newTG7cHub(t)
	a := tg7cCreate(t, h, "a")
	b := tg7cCreate(t, h, "b", a.ID)
	c := tg7cCreate(t, h, "c", b.ID)
	if _, err := h.store.UpdateTicket(c.ID, func(tk *model.Ticket) error {
		tk.Aliases = append(tk.Aliases, "c-old")
		return nil
	}); err != nil {
		t.Fatalf("alias c: %v", err)
	}
	err := tg7cAddDep(h, a.ID, "c-old")
	if err == nil {
		t.Fatalf("expected cycle refusal for alias c-old via multi-hop chain")
	}
	msg := err.Error()
	if !strings.Contains(msg, a.ID) || !strings.Contains(msg, "c-old") {
		t.Fatalf("refusal must name dependent ID and caller-sent alias: %q", msg)
	}
	for _, hidden := range []string{b.ID, c.ID} {
		if strings.Contains(msg, hidden) {
			t.Fatalf("refusal leaked hidden ticket %s: %q", hidden, msg)
		}
	}
}

func TestDependencyOrphanDeclarationNotInheritedByNewLink(t *testing.T) {
	h := newTG7cHub(t)
	a := tg7cCreate(t, h, "a")
	seedOrphan := func(id string) {
		t.Helper()
		if _, err := h.store.UpdateTicket(id, func(tk *model.Ticket) error {
			tk.DependencyDeclarations = []model.DependencyDeclaration{{
				Target: a.ID, Project: "dotfiles", Principal: "tok:stale", Actor: "project:dotfiles/old", DeclaredAt: time.Now().UTC().Add(-time.Hour),
			}}
			return nil
		}); err != nil {
			t.Fatalf("seed orphan: %v", err)
		}
	}

	withPrincipal := tg7cCreate(t, h, "with-principal")
	seedOrphan(withPrincipal.ID)
	if _, err := h.UpdateTicket(withPrincipal.ID, UpdateTicketInput{AddDependsOn: []string{a.ID}, Actor: "project:dotfiles/agent", Principal: "tok:new"}); err != nil {
		t.Fatalf("add with principal: %v", err)
	}
	raw, _, _ := h.store.GetTicket(withPrincipal.ID)
	if len(raw.DependencyDeclarations) != 1 {
		t.Fatalf("want exactly one fresh declaration, got %+v", raw.DependencyDeclarations)
	}
	if d := raw.DependencyDeclarations[0]; d.Principal != "tok:new" || d.Actor != "project:dotfiles/agent" || d.Target != a.ID {
		t.Fatalf("orphan declaration leaked into new link: %+v", d)
	}

	emptyPrincipal := tg7cCreate(t, h, "empty-principal")
	seedOrphan(emptyPrincipal.ID)
	if _, err := h.UpdateTicket(emptyPrincipal.ID, UpdateTicketInput{AddDependsOn: []string{a.ID}, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("add without principal: %v", err)
	}
	raw, _, _ = h.store.GetTicket(emptyPrincipal.ID)
	if len(raw.DependsOn) != 1 || len(raw.DependencyDeclarations) != 0 {
		t.Fatalf("empty principal must not inherit orphan or record declaration: deps=%v decls=%+v", raw.DependsOn, raw.DependencyDeclarations)
	}
}

func TestDependencyDeclarationLifecycleAcrossMovesAndAliases(t *testing.T) {
	h := newTG7cHub(t)
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "sysadmin", Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	a := tg7cCreate(t, h, "a")
	b := tg7cCreate(t, h, "b")
	if _, err := h.store.UpdateTicket(a.ID, func(tk *model.Ticket) error {
		tk.Aliases = append(tk.Aliases, "a-alias")
		return nil
	}); err != nil {
		t.Fatalf("alias a: %v", err)
	}
	if _, err := h.UpdateTicket(b.ID, UpdateTicketInput{AddDependsOn: []string{a.ID}, Actor: "project:dotfiles/agent", Principal: "tok:alice"}); err != nil {
		t.Fatalf("attributed add: %v", err)
	}

	aNew, _, err := h.MoveTicket(a.ID, MoveTicketInput{TargetProject: "sysadmin", Actor: "project:dotfiles/agent"})
	if err != nil {
		t.Fatalf("move target: %v", err)
	}
	bNew, _, err := h.MoveTicket(b.ID, MoveTicketInput{TargetProject: "sysadmin", Actor: "project:dotfiles/agent"})
	if err != nil {
		t.Fatalf("move dependent: %v", err)
	}
	raw, _, err := h.store.GetTicket(bNew)
	if err != nil {
		t.Fatalf("GetTicket moved dependent: %v", err)
	}
	if len(raw.DependencyDeclarations) != 1 {
		t.Fatalf("moves must keep the declaration, got %+v", raw.DependencyDeclarations)
	}
	if d := raw.DependencyDeclarations[0]; d.Principal != "tok:alice" || d.Project != "dotfiles" || d.Actor != "project:dotfiles/agent" {
		t.Fatalf("declaration changed across moves: %+v", d)
	}

	// A no-op re-add through the alias by another principal keeps the original declaration.
	if _, err := h.UpdateTicket(bNew, UpdateTicketInput{AddDependsOn: []string{"a-alias"}, Actor: "project:sysadmin/agent", Principal: "tok:bob"}); err != nil {
		t.Fatalf("alias re-add: %v", err)
	}
	raw, _, _ = h.store.GetTicket(bNew)
	if len(raw.DependencyDeclarations) != 1 || raw.DependencyDeclarations[0].Principal != "tok:alice" {
		t.Fatalf("alias no-op re-add changed attribution: %+v", raw.DependencyDeclarations)
	}

	// Removing through the alias drops the link and its declaration.
	if _, err := h.UpdateTicket(bNew, UpdateTicketInput{RemoveDependsOn: []string{"a-alias"}, Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("alias remove: %v", err)
	}
	raw, _, _ = h.store.GetTicket(bNew)
	if len(raw.DependsOn) != 0 || len(raw.DependencyDeclarations) != 0 {
		t.Fatalf("removal left link or declaration: deps=%v decls=%+v", raw.DependsOn, raw.DependencyDeclarations)
	}

	// Re-adding after removal records the new principal, not the old one.
	if _, err := h.UpdateTicket(bNew, UpdateTicketInput{AddDependsOn: []string{aNew}, Actor: "project:sysadmin/agent", Principal: "tok:carol"}); err != nil {
		t.Fatalf("re-add by carol: %v", err)
	}
	raw, _, _ = h.store.GetTicket(bNew)
	if len(raw.DependencyDeclarations) != 1 {
		t.Fatalf("want one declaration after re-add, got %+v", raw.DependencyDeclarations)
	}
	if d := raw.DependencyDeclarations[0]; d.Principal != "tok:carol" || d.Actor != "project:sysadmin/agent" {
		t.Fatalf("re-add kept stale attribution: %+v", d)
	}
}

// A close that is not a fulfillment (open->closed) must not announce dependency fulfillment,
// and the dependent keeps its status (no downstream status change).
func TestDependencyFulfillmentNotAnnouncedOnPlainClose(t *testing.T) {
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
	for _, slug := range []string{"sysadmin", "dotfiles"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "project:" + slug + "/agent"}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}
	b, _, err := h.CreateTicket(CreateTicketInput{Project: "sysadmin", Kind: "task", Title: "Blocker", Actor: "project:sysadmin/agent"})
	if err != nil {
		t.Fatalf("CreateTicket blocker: %v", err)
	}
	dep, _, err := h.CreateTicket(CreateTicketInput{Project: "dotfiles", Kind: "task", Title: "Dependent", DependsOn: []string{b.ID}, Actor: "project:dotfiles/agent"})
	if err != nil {
		t.Fatalf("CreateTicket dep: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sub, err := h.Subscribe(ctx, index.EventFilter{ForProjects: []string{"dotfiles"}}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	closed := "closed"
	if _, err := h.UpdateTicket(b.ID, UpdateTicketInput{Status: &closed, Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("close blocker: %v", err)
	}
	after, _, err := h.GetTicket(dep.ID, "")
	if err != nil || after.Status != dep.Status {
		t.Fatalf("dependent status changed: before=%q after=%q err=%v", dep.Status, after.Status, err)
	}
	deadline := time.After(300 * time.Millisecond)
	for {
		select {
		case ev := <-sub.Live:
			if ev.TicketID == dep.ID && (ev.Type == "ticket.dependency_resolved" || ev.Type == "ticket.all_dependencies_resolved") {
				t.Fatalf("plain close announced fulfillment: %s %+v", ev.Type, ev.Payload)
			}
		case <-deadline:
			return
		}
	}
}

// A hidden blocker's decline must not move the dependent's attention watermark, because the viewer
// never receives that dependency event on SSE.
func TestAttentionWatermarkIgnoresHiddenBlockerEvents(t *testing.T) {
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
	for _, slug := range []string{"sysadmin", "dotfiles"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "project:" + slug + "/agent"}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}
	b, _, err := h.CreateTicket(CreateTicketInput{Project: "sysadmin", Kind: "task", Title: "Hidden blocker", Actor: "project:sysadmin/agent"})
	if err != nil {
		t.Fatalf("CreateTicket blocker: %v", err)
	}
	dep, _, err := h.CreateTicket(CreateTicketInput{Project: "dotfiles", Kind: "task", Title: "Dependent", DependsOn: []string{b.ID}, Actor: "project:dotfiles/agent"})
	if err != nil {
		t.Fatalf("CreateTicket dep: %v", err)
	}
	hidden := func(id string) bool { return id != b.ID }
	seqOf := func() int64 {
		items, err := h.ListAttentionWithBlockerFilter([]string{"dotfiles"}, true, hidden)
		if err != nil {
			t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
		}
		for _, it := range items {
			if it.TicketID == dep.ID {
				return it.LatestSeq
			}
		}
		t.Fatalf("no attention item for dependent %s in %+v", dep.ID, items)
		return 0
	}
	before := seqOf()
	declined := "wontfix"
	if _, err := h.UpdateTicket(b.ID, UpdateTicketInput{Status: &declined, Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("decline blocker: %v", err)
	}
	if after := seqOf(); after != before {
		t.Fatalf("hidden blocker decline moved attention watermark: before=%d after=%d", before, after)
	}
}

// Fulfilling the last outstanding prerequisite emits ticket.all_dependencies_resolved with an explicit
// empty snapshot; while a sibling is still open the event is ticket.dependency_resolved listing it.
// Declining a prerequisite emits ticket.dependency_declined and never changes the dependent.
func TestDependencyFulfillmentSnapshotAndDecline(t *testing.T) {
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
	for _, slug := range []string{"sysadmin", "dotfiles"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, Actor: "project:" + slug + "/agent"}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}
	b1, _, err := h.CreateTicket(CreateTicketInput{Project: "sysadmin", Kind: "task", Title: "First", Actor: "project:sysadmin/agent"})
	if err != nil {
		t.Fatalf("CreateTicket b1: %v", err)
	}
	b2, _, err := h.CreateTicket(CreateTicketInput{Project: "sysadmin", Kind: "task", Title: "Second", Actor: "project:sysadmin/agent"})
	if err != nil {
		t.Fatalf("CreateTicket b2: %v", err)
	}
	dep, _, err := h.CreateTicket(CreateTicketInput{Project: "dotfiles", Kind: "task", Title: "Dependent", DependsOn: []string{b1.ID, b2.ID}, Actor: "project:dotfiles/agent"})
	if err != nil {
		t.Fatalf("CreateTicket dep: %v", err)
	}
	resolved := "resolved"
	if _, err := h.UpdateTicket(b1.ID, UpdateTicketInput{Status: &resolved, Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("resolve b1: %v", err)
	}
	if _, err := h.UpdateTicket(b2.ID, UpdateTicketInput{Status: &resolved, Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("resolve b2: %v", err)
	}
	after, _, err := h.GetTicket(dep.ID, "")
	if err != nil || after.Status != dep.Status {
		t.Fatalf("dependent status changed: before=%q after=%q err=%v", dep.Status, after.Status, err)
	}
	var got []model.Event
	all := depEvents(t, idx, dep.ID)
	for _, ev := range all {
		if strings.HasPrefix(ev.Type, "ticket.dependency_") || ev.Type == "ticket.all_dependencies_resolved" {
			got = append(got, ev)
		}
	}
	if len(got) != 2 {
		t.Fatalf("want 2 fulfillment events, got %d: %+v", len(got), got)
	}
	if got[0].Type != "ticket.dependency_resolved" || got[0].Payload["blocker_id"] != b1.ID {
		t.Fatalf("first event = %s %+v, want dependency_resolved for b1", got[0].Type, got[0].Payload)
	}
	if u := snapshotIDs(got[0].Payload["unfulfilled_blockers"]); len(u) != 1 || u[0] != b2.ID {
		t.Fatalf("first unfulfilled_blockers = %#v, want [%s]", got[0].Payload["unfulfilled_blockers"], b2.ID)
	}
	if got[1].Type != "ticket.all_dependencies_resolved" || got[1].Payload["blocker_id"] != b2.ID {
		t.Fatalf("second event = %s %+v, want all_dependencies_resolved for b2", got[1].Type, got[1].Payload)
	}
	if u, ok := got[1].Payload["unfulfilled_blockers"].([]any); !ok || u == nil || len(u) != 0 {
		t.Fatalf("second unfulfilled_blockers = %#v, want explicit empty slice", got[1].Payload["unfulfilled_blockers"])
	}

	wontfix := "wontfix"
	if _, err := h.UpdateTicket(b1.ID, UpdateTicketInput{Status: &wontfix, Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("decline b1: %v", err)
	}
	all = depEvents(t, idx, dep.ID)
	last := all[len(all)-1]
	if last.Type != "ticket.dependency_declined" || last.Payload["blocker_id"] != b1.ID {
		t.Fatalf("decline event = %s %+v, want ticket.dependency_declined for b1", last.Type, last.Payload)
	}
	if after, _, err := h.GetTicket(dep.ID, ""); err != nil || after.Status != dep.Status {
		t.Fatalf("decline changed dependent status: before=%q after=%q err=%v", dep.Status, after.Status, err)
	}
}

// depEvents returns every event recorded on ticketID, oldest first.
func depEvents(t *testing.T, idx *index.Index, ticketID string) []model.Event {
	t.Helper()
	evs, err := idx.EventsSince(0, index.EventFilter{})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	var out []model.Event
	for _, ev := range evs {
		if ev.TicketID == ticketID {
			out = append(out, ev)
		}
	}
	return out
}

// snapshotIDs reads an unfulfilled_blockers payload value in either in-memory or JSON-decoded form.
func snapshotIDs(v any) []string {
	var out []string
	switch x := v.(type) {
	case []string:
		out = x
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func TestStatusChangedCarriesFulfillmentOnUpdate(t *testing.T) {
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
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "sysadmin", Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	b, _, err := h.CreateTicket(CreateTicketInput{Project: "sysadmin", Kind: "task", Title: "Blocker", Actor: "project:sysadmin/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	ip := "in_progress"
	if _, err := h.UpdateTicket(b.ID, UpdateTicketInput{Status: &ip, Actor: "project:sysadmin/agent"}); err != nil {
		t.Fatalf("UpdateTicket: %v", err)
	}
	var found bool
	for _, ev := range depEvents(t, idx, b.ID) {
		if ev.Type != "ticket.status_changed" {
			continue
		}
		found = true
		if _, ok := ev.Payload["transitions"]; !ok {
			t.Fatalf("status_changed missing transitions: %+v", ev.Payload)
		}
		if ev.Payload["fulfillment"] == nil || ev.Payload["previous_fulfillment"] == nil {
			t.Fatalf("status_changed missing fulfillment fields: %+v", ev.Payload)
		}
	}
	if !found {
		t.Fatalf("no ticket.status_changed recorded for %s", b.ID)
	}
}

// TestDeclineQuarantinedPublishesFulfillmentDecline checks that declining a quarantined blocker
// publishes an enriched ticket.status_changed on the blocker and exactly one dependency_declined
// on its direct dependent, without changing the dependent's status.
func TestDeclineQuarantinedPublishesFulfillmentDecline(t *testing.T) {
	h := newPRTestHub(t)
	blocker, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project:        "alpha",
		Actor:          "github-sync",
		Kind:           "pr",
		Title:          "quarantined blocker",
		LifecycleState: string(lifecycle.StateQuarantined),
		Ref: model.ExternalRef{
			Adapter:   "github",
			Kind:      "pr",
			Key:       "acme/repo#9",
			State:     "open",
			Direction: "incoming",
		},
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	dep, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "task", Title: "dependent", DependsOn: []string{blocker.ID}, Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket dep: %v", err)
	}
	before, _, _ := h.GetTicket(dep.ID, "")
	if _, err := h.DeclineQuarantinedTicket(context.Background(), blocker.ID, "human:matt", "no", ""); err != nil {
		t.Fatalf("DeclineQuarantinedTicket: %v", err)
	}
	after, _, _ := h.GetTicket(dep.ID, "")
	if after.Status != before.Status {
		t.Fatalf("decline changed dependent status: before=%q after=%q", before.Status, after.Status)
	}
	var sawStatus bool
	for _, ev := range depEvents(t, h.index, blocker.ID) {
		if ev.Type == "ticket.status_changed" {
			sawStatus = true
			if ev.Payload["fulfillment"] == nil || ev.Payload["previous_fulfillment"] == nil || ev.Payload["transitions"] == nil {
				t.Fatalf("decline status_changed not enriched: %+v", ev.Payload)
			}
		}
	}
	if !sawStatus {
		t.Fatalf("decline published no ticket.status_changed for %s", blocker.ID)
	}
	var declined int
	for _, ev := range depEvents(t, h.index, dep.ID) {
		if ev.Type == "ticket.dependency_declined" && ev.Payload["blocker_id"] == blocker.ID {
			declined++
		}
		if ev.Type == "ticket.dependency_resolved" || ev.Type == "ticket.all_dependencies_resolved" {
			t.Fatalf("decline announced fulfillment: %+v", ev)
		}
	}
	if declined != 1 {
		t.Fatalf("want exactly one dependency_declined on dependent, got %d", declined)
	}
}

// TestUpstreamTicketPublishesNoFulfillment checks that upstreaming an open blocker publishes an
// enriched ticket.status_changed on the blocker, but no fulfillment event on its dependent, and
// leaves the dependent's status unchanged.
func TestUpstreamTicketPublishesNoFulfillment(t *testing.T) {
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
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "pi", Type: model.BoardTypeExternal, Repo: "owner/pi", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	blocker, _, err := h.CreateTicket(CreateTicketInput{Project: "pi", Kind: "bug", Title: "Crash", Actor: "project:tillr/agent"})
	if err != nil {
		t.Fatal(err)
	}
	dep, _, err := h.CreateTicket(CreateTicketInput{Project: "pi", Kind: "task", Title: "dependent", DependsOn: []string{blocker.ID}, Actor: "project:tillr/agent"})
	if err != nil {
		t.Fatal(err)
	}
	h.SetIssueCreator(CreateIssueFunc(func(ctx context.Context, repo, title, body string) (IssueResult, error) {
		return IssueResult{Number: 7, URL: fmt.Sprintf("https://github.com/%s/issues/7", repo), Key: repo + "#7"}, nil
	}))
	h.SetConfig(&config.Config{
		StoreDir:       cfg.StoreDir,
		DBPath:         cfg.DBPath,
		GitHubUpstream: config.GitHubUpstreamConfig{Sidings: []string{"pi"}},
	})
	before, _, _ := h.GetTicket(dep.ID, "")
	if _, _, err := h.UpstreamTicket(context.Background(), blocker.ID, UpstreamTicketInput{ApprovedBy: "human:matt"}); err != nil {
		t.Fatalf("UpstreamTicket: %v", err)
	}
	after, _, _ := h.GetTicket(dep.ID, "")
	if after.Status != before.Status {
		t.Fatalf("upstream changed dependent status: before=%q after=%q", before.Status, after.Status)
	}
	var sawStatus bool
	for _, ev := range depEvents(t, idx, blocker.ID) {
		if ev.Type == "ticket.status_changed" && ev.Payload["to"] == "upstreamed" {
			sawStatus = true
			if ev.Payload["fulfillment"] == nil || ev.Payload["previous_fulfillment"] == nil || ev.Payload["transitions"] == nil {
				t.Fatalf("upstream status_changed not enriched: %+v", ev.Payload)
			}
		}
	}
	if !sawStatus {
		t.Fatalf("upstream published no enriched status_changed")
	}
	for _, ev := range depEvents(t, idx, dep.ID) {
		if ev.Type == "ticket.dependency_resolved" || ev.Type == "ticket.all_dependencies_resolved" {
			t.Fatalf("upstream announced fulfillment: %+v", ev)
		}
	}
}

// TestDeclineBuildPublishesFulfillmentDecline checks the DeclineBuildTicket path (via transitionLifecycle):
// the enriched status_changed and the dependency_declined on the direct dependent carry the ticket's
// own lifecycle state, and the dependent's status is unchanged.
func TestDeclineBuildPublishesFulfillmentDecline(t *testing.T) {
	h := newPRTestHub(t)
	blocker, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project:        "alpha",
		Actor:          "github-sync",
		Kind:           "pr",
		Title:          "build-gated blocker",
		LifecycleState: string(lifecycle.StateAwaitingBuildApproval),
		Ref: model.ExternalRef{
			Adapter:   "github",
			Kind:      "pr",
			Key:       "acme/repo#21",
			State:     "open",
			Direction: "incoming",
		},
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	dep, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "task", Title: "dependent", DependsOn: []string{blocker.ID}, Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket dep: %v", err)
	}
	before, _, _ := h.GetTicket(dep.ID, "")
	if _, err := h.DeclineBuildTicket(context.Background(), blocker.ID, "human:matt", "no", ""); err != nil {
		t.Fatalf("DeclineBuildTicket: %v", err)
	}
	after, _, _ := h.GetTicket(dep.ID, "")
	if after.Status != before.Status {
		t.Fatalf("decline changed dependent status: before=%q after=%q", before.Status, after.Status)
	}
	bl, _, _ := h.GetTicket(blocker.ID, "")
	var sawStatus bool
	for _, ev := range depEvents(t, h.index, blocker.ID) {
		if ev.Type == "ticket.status_changed" {
			sawStatus = true
			if ev.LifecycleState != bl.LifecycleState {
				t.Fatalf("status_changed lifecycle_state=%q, want ticket's %q", ev.LifecycleState, bl.LifecycleState)
			}
		}
	}
	if !sawStatus {
		t.Fatalf("DeclineBuildTicket published no ticket.status_changed")
	}
	var declined int
	for _, ev := range depEvents(t, h.index, dep.ID) {
		if ev.Type == "ticket.dependency_resolved" || ev.Type == "ticket.all_dependencies_resolved" {
			t.Fatalf("decline announced fulfillment: %+v", ev)
		}
		if ev.Type == "ticket.dependency_declined" && ev.Payload["blocker_id"] == blocker.ID {
			declined++
			if ev.LifecycleState != after.LifecycleState {
				t.Fatalf("dependency_declined lifecycle_state=%q, want dependent's %q", ev.LifecycleState, after.LifecycleState)
			}
		}
	}
	if declined != 1 {
		t.Fatalf("want exactly one dependency_declined on dependent, got %d", declined)
	}
}

// TestUnconfirmedResolvedRequestAnnouncesNoFulfillment checks that a human request moved to resolved
// without a fulfilling outcome (legacy shape) publishes its enriched status_changed as unconfirmed and
// announces no fulfillment to its direct dependent.
func TestUnconfirmedResolvedRequestAnnouncesNoFulfillment(t *testing.T) {
	h := newRequestTestHub(t)
	req, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "Approve release", Actor: "some/agent"},
		Type:      model.RequestTypeApproval,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	dep, _, err := h.CreateTicket(CreateTicketInput{Project: "qa", Kind: "task", Title: "dependent", DependsOn: []string{req.ID}, Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket dep: %v", err)
	}
	// Persist the legacy shape directly: resolved with no fulfilling outcome. UpdateTicket refuses this write.
	if _, err := h.store.UpdateTicket(req.ID, func(tk *model.Ticket) error {
		tk.Status = "resolved"
		return nil
	}); err != nil {
		t.Fatalf("persist legacy resolved: %v", err)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	open := "open"
	if _, err := h.UpdateTicket(req.ID, UpdateTicketInput{Status: &open, Actor: "test"}); err != nil {
		t.Fatalf("UpdateTicket reopen: %v", err)
	}
	var sawUnconfirmed bool
	for _, ev := range depEvents(t, h.index, req.ID) {
		if ev.Type == "ticket.status_changed" && ev.Payload["from"] == "resolved" {
			sawUnconfirmed = ev.Payload["previous_fulfillment"] == model.FulfillmentUnconfirmed
		}
	}
	if !sawUnconfirmed {
		t.Fatalf("legacy resolved request status_changed not marked unconfirmed previous_fulfillment")
	}
	for _, ev := range depEvents(t, h.index, dep.ID) {
		if ev.Type == "ticket.dependency_resolved" || ev.Type == "ticket.all_dependencies_resolved" {
			t.Fatalf("unconfirmed legacy resolved request announced fulfillment: %+v", ev)
		}
	}
}

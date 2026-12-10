package hub

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestHubPubSubIdempotencyAndReindex(t *testing.T) {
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
		Body:  "Needs polyclav support",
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
	resolved := "resolved"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Status: &resolved, Actor: "project:dotfiles/agent"}); err != nil {
		t.Fatalf("UpdateTicket resolved: %v", err)
	}

	// Unmentioned resolved ticket should NOT surface in attention when includeResolved=false.
	items, err := h.ListAttention([]string{"forms-auto-review"}, false)
	if err != nil {
		t.Fatalf("ListAttention before mention: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("expected 0 attention items on resolved ticket without mention, got %+v", items)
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
	if !dutyFilter.Matches(events[0]) {
		t.Fatalf("duty filter should wake on actionable priority+watcher update %+v", events[0])
	}
}

func TestSurveyDefaultStatusAndFollowups(t *testing.T) {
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

package index

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestIndexFTS5AndRebuild(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "flapboard.db")
	idx, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	t1 := model.Ticket{
		ID:        "TILLR-1",
		Slug:      "sse-reconnect-drops-events",
		Project:   "tillr",
		Kind:      "bug",
		Title:     "SSE reconnect drops events",
		Body:      "When the client reconnects after a timeout, buffered events vanish.",
		Status:    "open",
		Priority:  "high",
		Labels:    []string{"repro-attached"},
		Reporter:  "consumer/agent",
		CreatedAt: now,
		UpdatedAt: now,
	}

	ev, err := idx.UpsertTicketAndEvent(t1, model.Event{
		Type:      "ticket.created",
		Project:   t1.Project,
		TicketID:  t1.ID,
		DisplayID: t1.DisplayID(),
		Status:    t1.Status,
		Kind:      t1.Kind,
		Actor:     t1.Reporter,
	}, "idem-1")
	if err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}
	if ev.Seq != 1 || ev.Epoch != idx.Epoch() {
		t.Fatalf("unexpected event: %+v", ev)
	}

	// Add comment and verify FTS5 matches comment text too.
	c1 := model.Comment{
		ID:        "01JTESTCOMMENT",
		TicketID:  t1.ID,
		Author:    "upstream/agent",
		Body:      "Reproduced with curlie and Last-Event-ID header.",
		CreatedAt: now.Add(time.Second),
	}
	t1.UpdatedAt = c1.CreatedAt
	if _, err := idx.AddCommentAndEvent(t1, c1, model.Event{
		Type:      "comment.created",
		Project:   t1.Project,
		TicketID:  t1.ID,
		DisplayID: t1.DisplayID(),
		Status:    t1.Status,
		Kind:      t1.Kind,
		Actor:     c1.Author,
	}, ""); err != nil {
		t.Fatalf("AddCommentAndEvent: %v", err)
	}

	res, err := idx.SearchTickets("curlie", ListFilter{Projects: []string{"tillr"}})
	if err != nil {
		t.Fatalf("SearchTickets: %v", err)
	}
	if len(res) != 1 || res[0].ID != "TILLR-1" {
		t.Fatalf("expected TILLR-1 from comment FTS5 search, got %+v", res)
	}

	// Forgiving lookup by slugged ID.
	got, comments, err := idx.GetTicket("tillr-1-sse-reconnect-drops-events")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if got.ID != "TILLR-1" || len(comments) != 1 {
		t.Fatalf("unexpected GetTicket: %+v comments=%+v", got, comments)
	}

	// Rebuild generates a fresh epoch and preserves searchable state.
	oldEpoch := idx.Epoch()
	newEpoch, count, err := idx.Rebuild(
		[]model.Project{{Slug: "tillr", DisplayName: "tillr", IDPrefix: "TILLR", CreatedAt: now}},
		[]store.TicketBundle{{Ticket: t1, Comments: []model.Comment{c1}}},
	)
	if err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if newEpoch == oldEpoch || count != 1 {
		t.Fatalf("Rebuild epoch=%q old=%q count=%d", newEpoch, oldEpoch, count)
	}
	res2, err := idx.SearchTickets("buffered", ListFilter{})
	if err != nil || len(res2) != 1 {
		t.Fatalf("post-rebuild FTS5 search failed: res=%+v err=%v", res2, err)
	}
}

func TestIndexThreadedCommentsAndProjectSearch(t *testing.T) {
	idx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	if err := idx.UpsertProject(model.Project{
		Slug:        "yolo-jail",
		DisplayName: "Yolo Jail",
		Description: "Podman sandbox runner",
		Repo:        "github.com/mschulkind-oss/yolo-jail",
		Keywords:    []string{"sandbox", "containers"},
		Metadata:    map[string]string{"owner": "platform"},
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}

	found, err := idx.SearchProjectSummaries("podman platform")
	if err != nil {
		t.Fatalf("SearchProjectSummaries: %v", err)
	}
	if len(found) != 1 || found[0].Slug != "yolo-jail" {
		t.Fatalf("SearchProjectSummaries got %+v, want yolo-jail", found)
	}

	// Verify composite PK allows both tickets to have c1 without collision.
	for _, tid := range []string{"TILLR-1", "TILLR-2"} {
		tk := model.Ticket{ID: tid, Slug: "test", Project: "tillr", Kind: "task", Title: tid, Status: "open", Priority: "normal", Reporter: "a", CreatedAt: now, UpdatedAt: now}
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "tillr", TicketID: tid, Actor: "a"}, ""); err != nil {
			t.Fatalf("UpsertTicket %s: %v", tid, err)
		}
		c := model.Comment{ID: "c1", TicketID: tid, Author: "a", Body: "root on " + tid, CreatedAt: now}
		if _, err := idx.AddCommentAndEvent(tk, c, model.Event{Type: "comment.created", Project: "tillr", TicketID: tid, Actor: "a"}, ""); err != nil {
			t.Fatalf("AddComment %s/c1: %v", tid, err)
		}
	}

	resolvedAt := now.Add(time.Minute)
	c1Resolved := model.Comment{
		ID: "c1", TicketID: "TILLR-1", Author: "a", Body: "root on TILLR-1",
		Resolved: true, ResolvedBy: "maintainer", ResolvedAt: &resolvedAt, CreatedAt: now,
	}
	tk1 := model.Ticket{ID: "TILLR-1", Slug: "test", Project: "tillr", Kind: "task", Title: "TILLR-1", Status: "open", Priority: "normal", Reporter: "a", CreatedAt: now, UpdatedAt: resolvedAt}
	if _, err := idx.UpdateCommentAndEvent(tk1, c1Resolved, model.Event{Type: "comment.resolved", Project: "tillr", TicketID: "TILLR-1", Actor: "maintainer"}); err != nil {
		t.Fatalf("UpdateCommentAndEvent: %v", err)
	}
	gotC, err := idx.GetComment("TILLR-1", "C1")
	if err != nil || !gotC.Resolved || gotC.ResolvedBy != "maintainer" {
		t.Fatalf("GetComment(TILLR-1, C1) = %+v, err=%v", gotC, err)
	}
}

func TestSearchTicketsHyphenatedFTS5Query(t *testing.T) {
	idx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	tk := model.Ticket{
		ID: "INBOX-1", Slug: "yolo-jail-pack-bug", Project: model.InboxProject,
		Kind: "bug", Title: "yolo-jail: pack build capture fails", Body: "Happens on Go modules.",
		Status: "open", Priority: "normal", Reporter: "project:flapboard/agent",
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: tk.Project, TicketID: tk.ID, Actor: tk.Reporter}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}

	res, err := idx.SearchTickets("yolo-jail", ListFilter{Projects: []string{model.InboxProject}})
	if err != nil {
		t.Fatalf("SearchTickets(\"yolo-jail\") failed: %v", err)
	}
	if len(res) != 1 || res[0].ID != "INBOX-1" {
		t.Fatalf("SearchTickets(\"yolo-jail\") = %+v, want [INBOX-1]", res)
	}
}

func TestCoveringIndexesAndQueryPlans(t *testing.T) {
	idx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	// Verify required SQLite indexes exist.
	wantIndexes := []string{
		"idx_tickets_proj_status_updated",
		"idx_tickets_updated",
		"idx_comments_ticket_id",
		"idx_events_ticket_seq",
	}
	for _, name := range wantIndexes {
		var found string
		err := idx.db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, name).Scan(&found)
		if err != nil {
			t.Fatalf("expected index %q in sqlite_master: %v", name, err)
		}
	}

	// Seed sample data across projects so SQLite query planner has realistic statistics.
	now := time.Now().UTC().Truncate(time.Second)
	for i := 0; i < 10; i++ {
		proj := "alpha"
		prefix := "ALPHA"
		if i%2 == 1 {
			proj = "beta"
			prefix = "BETA"
		}
		tk := model.Ticket{
			ID:        prefix + "-" + string(rune('1'+i)),
			Slug:      "ticket",
			Project:   proj,
			Kind:      "bug",
			Title:     "Ticket",
			Status:    "open",
			Priority:  "high",
			Reporter:  "project:gamma/agent",
			CreatedAt: now,
			UpdatedAt: now.Add(time.Duration(i) * time.Second),
		}
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: proj, TicketID: tk.ID, Actor: tk.Reporter}, ""); err != nil {
			t.Fatalf("UpsertTicketAndEvent: %v", err)
		}
		c := model.Comment{
			ID:        "c1",
			TicketID:  tk.ID,
			Author:    "agent",
			Body:      "comment body",
			CreatedAt: now,
		}
		if _, err := idx.AddCommentAndEvent(tk, c, model.Event{Type: "comment.created", Project: proj, TicketID: tk.ID, Actor: "agent"}, ""); err != nil {
			t.Fatalf("AddCommentAndEvent: %v", err)
		}
	}

	explain := func(query string, args ...any) string {
		t.Helper()
		rows, err := idx.db.Query("EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatalf("EXPLAIN QUERY PLAN %q: %v", query, err)
		}
		defer func() { _ = rows.Close() }()
		var details []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatalf("scan explain: %v", err)
			}
			details = append(details, detail)
		}
		return strings.Join(details, "\n")
	}

	// CommentCounts uses covering index idx_comments_ticket.
	ccPlan := explain(`SELECT ticket_id, COUNT(*) FROM comments GROUP BY ticket_id`)
	if !strings.Contains(ccPlan, "COVERING INDEX idx_comments_ticket") {
		t.Fatalf("CommentCounts plan did not use covering index idx_comments_ticket:\n%s", ccPlan)
	}

	// ListTickets with project+status filter uses idx_tickets_proj_status_updated without temp B-tree sort.
	projPlan := explain(`SELECT id FROM tickets t WHERE t.project IN (?) AND t.status IN (?) ORDER BY t.updated_at DESC, t.id DESC`, "alpha", "open")
	if !strings.Contains(projPlan, "idx_tickets_proj_status_updated") {
		t.Fatalf("ListTickets(project,status) plan did not use idx_tickets_proj_status_updated:\n%s", projPlan)
	}
	if strings.Contains(projPlan, "TEMP B-TREE") {
		t.Fatalf("ListTickets(project,status) plan used TEMP B-TREE:\n%s", projPlan)
	}

	// ListTickets unfiltered uses idx_tickets_updated without temp B-tree sort.
	allPlan := explain(`SELECT id FROM tickets t ORDER BY t.updated_at DESC, t.id DESC`)
	if !strings.Contains(allPlan, "idx_tickets_updated") {
		t.Fatalf("ListTickets(all) plan did not use idx_tickets_updated:\n%s", allPlan)
	}
	if strings.Contains(allPlan, "TEMP B-TREE") {
		t.Fatalf("ListTickets(all) plan used TEMP B-TREE:\n%s", allPlan)
	}

	// FlowStats with project filter uses an index search rather than a full table scan.
	flowPlan := explain(`SELECT project, status, priority, kind, reporter FROM tickets WHERE project = ?`, "alpha")
	if !strings.Contains(flowPlan, "SEARCH tickets USING INDEX") {
		t.Fatalf("FlowStats(project) plan did not search using index:\n%s", flowPlan)
	}

	// Verify CommentCounts, OutgoingCounts, FlowStats, and ListTickets return expected results.
	cc, err := idx.CommentCounts()
	if err != nil || len(cc) != 10 {
		t.Fatalf("CommentCounts = %v (len=%d), err=%v", cc, len(cc), err)
	}
	oc, err := idx.OutgoingCounts()
	if err != nil || oc["gamma"] != [2]int{10, 10} {
		t.Fatalf("OutgoingCounts = %v, err=%v", oc, err)
	}
	fs, err := idx.FlowStats("alpha", "")
	if err != nil || fs.Total != 5 || fs.Open != 5 || fs.HighUrgent != 5 || fs.BugOpen != 5 {
		t.Fatalf("FlowStats(alpha) = %+v, err=%v", fs, err)
	}
	listed, err := idx.ListTickets(ListFilter{Projects: []string{"alpha"}, Statuses: []string{"open"}})
	if err != nil || len(listed) != 5 {
		t.Fatalf("ListTickets(alpha,open) len=%d, err=%v", len(listed), err)
	}
}

func TestIndexWatchersPersistenceAndEventFilter(t *testing.T) {
	idx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	tk := model.Ticket{
		ID:        "BETA-1",
		Slug:      "cross-proj-watcher",
		Project:   "beta",
		Kind:      "bug",
		Title:     "Watcher search target",
		Body:      "Body text for watcher test",
		Status:    "open",
		Priority:  "normal",
		Reporter:  "project:alpha/agent",
		Watchers:  []string{"project:alpha/agent", "project:beta/agent"},
		CreatedAt: now,
		UpdatedAt: now,
	}
	ev, err := idx.UpsertTicketAndEvent(tk, model.Event{
		Type:      "ticket.created",
		Project:   tk.Project,
		TicketID:  tk.ID,
		DisplayID: tk.DisplayID(),
		Status:    tk.Status,
		Kind:      tk.Kind,
		Actor:     tk.Reporter,
		Watchers:  tk.Watchers,
	}, "")
	if err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}
	if !slices.Equal(ev.Watchers, tk.Watchers) {
		t.Fatalf("event watchers = %v, want %v", ev.Watchers, tk.Watchers)
	}

	got, _, err := idx.GetTicket(tk.ID)
	if err != nil || !slices.Equal(got.Watchers, tk.Watchers) {
		t.Fatalf("GetTicket watchers = %v, want %v (err=%v)", got.Watchers, tk.Watchers, err)
	}
	listed, err := idx.ListTickets(ListFilter{Projects: []string{"beta"}})
	if err != nil || len(listed) != 1 || !slices.Equal(listed[0].Watchers, tk.Watchers) {
		t.Fatalf("ListTickets watchers = %+v, err=%v", listed, err)
	}
	searched, err := idx.SearchTickets("Watcher", ListFilter{Projects: []string{"beta"}})
	if err != nil || len(searched) != 1 || !slices.Equal(searched[0].Watchers, tk.Watchers) {
		t.Fatalf("SearchTickets watchers = %+v, err=%v", searched, err)
	}

	// EventsSince preserves ev.Watchers and applies EventFilter OR/AND semantics.
	replayed, err := idx.EventsSince(0, EventFilter{
		Projects: []string{"alpha"},
		Watchers: []string{"project:alpha/agent"},
		Statuses: []string{"open"},
	})
	if err != nil || len(replayed) != 1 || !slices.Equal(replayed[0].Watchers, tk.Watchers) {
		t.Fatalf("EventsSince OR match = %+v, err=%v", replayed, err)
	}

	// Statuses remain an AND filter even when Projects and Watchers are ORed.
	replayedClosed, err := idx.EventsSince(0, EventFilter{
		Projects: []string{"alpha"},
		Watchers: []string{"project:alpha/agent"},
		Statuses: []string{"closed"},
	})
	if err != nil || len(replayedClosed) != 0 {
		t.Fatalf("EventsSince status AND filter = %+v, err=%v", replayedClosed, err)
	}

	// ScopeProject remains a strict AND filter so ?watcher=... cannot leak cross-project events.
	replayedScoped, err := idx.EventsSince(0, EventFilter{
		Projects:     []string{"alpha"},
		Watchers:     []string{"project:alpha/agent"},
		ScopeProject: "alpha",
	})
	if err != nil || len(replayedScoped) != 0 {
		t.Fatalf("EventsSince ScopeProject leak = %+v, err=%v", replayedScoped, err)
	}
}

func TestIndexProposedPriorityAndSeverity(t *testing.T) {
	dir := t.TempDir()
	idx, err := Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	tk := model.Ticket{
		ID:               "TILLR-9",
		Slug:             "proposed-fields",
		Project:          "tillr",
		Kind:             "bug",
		Title:            "Proposed fields persistence",
		Body:             "Token quicksilver",
		Status:           "triaged",
		Priority:         "low",
		ProposedPriority: "urgent",
		Severity:         "papercut",
		ProposedSeverity: "major",
		Reporter:         "filer",
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{
		Type:      "ticket.created",
		Project:   tk.Project,
		TicketID:  tk.ID,
		DisplayID: tk.DisplayID(),
		Status:    tk.Status,
		Kind:      tk.Kind,
		Actor:     tk.Reporter,
	}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}

	got, _, err := idx.GetTicket(tk.ID)
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if got.ProposedPriority != "urgent" || got.ProposedSeverity != "major" || got.Priority != "low" || got.Severity != "papercut" {
		t.Fatalf("GetTicket mismatch: %+v", got)
	}

	listed, err := idx.ListTickets(ListFilter{Projects: []string{"tillr"}})
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListTickets: len=%d err=%v", len(listed), err)
	}
	if listed[0].ProposedPriority != "urgent" || listed[0].ProposedSeverity != "major" {
		t.Fatalf("ListTickets mismatch: %+v", listed[0])
	}

	searched, err := idx.SearchTickets("quicksilver", ListFilter{Projects: []string{"tillr"}})
	if err != nil || len(searched) != 1 {
		t.Fatalf("SearchTickets: len=%d err=%v", len(searched), err)
	}
	if searched[0].ProposedPriority != "urgent" || searched[0].ProposedSeverity != "major" {
		t.Fatalf("SearchTickets mismatch: %+v", searched[0])
	}
}

func TestFlowStatsWindowBuckets(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC()
	tickets := []model.Ticket{
		{
			ID: "ACME-1", Project: "acme", Slug: "open-today",
			Kind: "bug", Status: "open", Priority: "high", Title: "Open today",
			Reporter: "project:ui/agent", CreatedAt: now.Add(-2 * time.Hour), UpdatedAt: now.Add(-1 * time.Hour),
		},
		{
			ID: "ACME-2", Project: "acme", Slug: "resolved-today",
			Kind: "task", Status: "resolved", Priority: "normal", Title: "Resolved today",
			Reporter: "project:ui/agent", CreatedAt: now.AddDate(0, 0, -3), UpdatedAt: now.Add(-30 * time.Minute),
		},
		{
			ID: "ACME-3", Project: "acme", Slug: "resolved-old",
			Kind: "feature", Status: "resolved", Priority: "low", Title: "Resolved long ago",
			Reporter: "project:ui/agent", CreatedAt: now.AddDate(0, 0, -30), UpdatedAt: now.AddDate(0, 0, -25),
		},
	}
	for _, tk := range tickets {
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{
			Type: "ticket.created", Project: tk.Project, TicketID: tk.ID,
			DisplayID: tk.DisplayID(), Status: tk.Status, Kind: tk.Kind, Actor: tk.Reporter,
		}, ""); err != nil {
			t.Fatalf("UpsertTicketAndEvent %s: %v", tk.ID, err)
		}
	}

	// Default 24h window: 24 hourly buckets.
	fs24, err := idx.FlowStats("", "")
	if err != nil {
		t.Fatalf("FlowStats 24h: %v", err)
	}
	if fs24.WindowKey != "24h" || len(fs24.CreatedBuckets) != 24 || len(fs24.ClearedBuckets) != 24 {
		t.Fatalf("24h window shape = %q/%d/%d, want 24h/24/24", fs24.WindowKey, len(fs24.CreatedBuckets), len(fs24.ClearedBuckets))
	}
	if fs24.CreatedInWindow != 1 || fs24.ClearedInWindow != 1 {
		t.Fatalf("24h counts = created:%d cleared:%d, want 1/1", fs24.CreatedInWindow, fs24.ClearedInWindow)
	}

	// 6h window: 12 x 30m buckets.
	fs6, err := idx.FlowStats("", "6h")
	if err != nil {
		t.Fatalf("FlowStats 6h: %v", err)
	}
	if fs6.WindowKey != "6h" || len(fs6.CreatedBuckets) != 12 {
		t.Fatalf("6h window shape = %q/%d, want 6h/12", fs6.WindowKey, len(fs6.CreatedBuckets))
	}
	if fs6.CreatedInWindow != 1 || fs6.ClearedInWindow != 1 {
		t.Fatalf("6h counts = created:%d cleared:%d, want 1/1", fs6.CreatedInWindow, fs6.ClearedInWindow)
	}

	// 7d window: 7 daily buckets (includes 3-day-old ticket, excludes 30-day-old ticket).
	fs7, err := idx.FlowStats("", "7d")
	if err != nil {
		t.Fatalf("FlowStats 7d: %v", err)
	}
	if fs7.WindowKey != "7d" || len(fs7.CreatedBuckets) != 7 {
		t.Fatalf("7d window shape = %q/%d, want 7d/7", fs7.WindowKey, len(fs7.CreatedBuckets))
	}
	if fs7.CreatedInWindow != 2 || fs7.ClearedInWindow != 1 {
		t.Fatalf("7d counts = created:%d cleared:%d, want 2/1", fs7.CreatedInWindow, fs7.ClearedInWindow)
	}
}

func TestEventFilterForProjectsSuppressesTicketAcked(t *testing.T) {
	ackEv := model.Event{
		Type:     "ticket.acked",
		Project:  "flapboard",
		TicketID: "FLAPBOARD-9",
		Actor:    "project:yolo-jail/agent",
		Watchers: []string{"project:yolo-jail/agent", "project:flapboard/agent"},
	}

	// Project-duty watch (--for flapboard) should NOT wake on another project's ack.
	if (EventFilter{ForProjects: []string{"flapboard"}}).Matches(ackEv) {
		t.Fatalf("ForProjects filter unexpectedly matched ticket.acked event")
	}

	// Explicit type filter still receives ticket.acked if requested.
	if !(EventFilter{ForProjects: []string{"flapboard"}, Types: []string{"ticket.acked"}}).Matches(ackEv) {
		t.Fatalf("ForProjects filter with explicit Types=[ticket.acked] should match")
	}

	// Unscoped streams (e.g. Web UI / admin) still receive ticket.acked.
	if !(EventFilter{}).Matches(ackEv) {
		t.Fatalf("unscoped filter should still match ticket.acked")
	}

	// Normal actionable events (e.g. comment.created) still wake ForProjects watchers.
	commentEv := ackEv
	commentEv.Type = "comment.created"
	if !(EventFilter{ForProjects: []string{"flapboard"}}).Matches(commentEv) {
		t.Fatalf("ForProjects filter should still match comment.created")
	}
}

func TestEventFilterForProjectsSuppressesWatchersChanged(t *testing.T) {
	watchEv := model.Event{
		Type:     "ticket.watchers_changed",
		Project:  "tillr",
		TicketID: "TILLR-121",
		Actor:    "project:forms-auto-review/agent",
		Watchers: []string{"project:tillr/agent", "project:flapboard/agent"},
	}

	// Project-duty watch (--for tillr) should NOT wake on passive watcher-list edits.
	if (EventFilter{ForProjects: []string{"tillr"}}).Matches(watchEv) {
		t.Fatalf("ForProjects filter unexpectedly matched ticket.watchers_changed event")
	}

	// Explicit type filter still receives ticket.watchers_changed if requested.
	if !(EventFilter{ForProjects: []string{"tillr"}, Types: []string{"ticket.watchers_changed"}}).Matches(watchEv) {
		t.Fatalf("ForProjects filter with explicit Types=[ticket.watchers_changed] should match")
	}

	// Unscoped streams (e.g. Web UI / admin) still receive ticket.watchers_changed.
	if !(EventFilter{}).Matches(watchEv) {
		t.Fatalf("unscoped filter should still match ticket.watchers_changed")
	}
}

func TestSchemaV12CommentColumnsAndExternalRefLookup(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "flapboard.db")
	idx, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var ver string
	if err := idx.db.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&ver); err != nil || ver != "12" {
		t.Fatalf("schema_version = %q err=%v, want 12", ver, err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	tk := model.Ticket{
		ID: "P-1", Slug: "x", Project: "p", Kind: "pr", Title: "T", Status: "open", Priority: "normal", Reporter: "r",
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#5", Kind: "pr"}, CreatedAt: now, UpdatedAt: now,
	}
	c := model.Comment{ID: "c1", TicketID: "P-1", Author: "a", Body: "b", CreatedAt: now,
		Visibility: "public", ExternalState: "published", ExternalID: "77", ExternalURL: "u", ApprovedBy: "h"}
	plain := model.Comment{ID: "c2", TicketID: "P-1", Author: "a", Body: "n", CreatedAt: now}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "p", TicketID: "P-1"}, ""); err != nil {
		t.Fatal(err)
	}
	for _, cm := range []model.Comment{c, plain} {
		if _, err := idx.AddCommentAndEvent(tk, cm, model.Event{Type: "comment.created", Project: "p", TicketID: "P-1"}, ""); err != nil {
			t.Fatal(err)
		}
	}
	got, err := idx.GetComment("P-1", "c1")
	if err != nil || got.Visibility != "public" || got.ExternalState != "published" || got.ExternalID != "77" || got.ExternalURL != "u" || got.ApprovedBy != "h" {
		t.Fatalf("GetComment = %+v err=%v", got, err)
	}
	if g2, _ := idx.GetComment("P-1", "c2"); g2.Visibility != "internal" {
		t.Fatalf("default visibility = %q", g2.Visibility)
	}
	found, err := idx.FindTicketByExternalRef("github", "o/r#5")
	if err != nil || found.ID != "P-1" || found.ExternalRef.Kind != "pr" {
		t.Fatalf("FindTicketByExternalRef = %+v err=%v", found, err)
	}
	if _, err := idx.FindTicketByExternalRef("github", "o/r#6"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing ref err = %v", err)
	}
	_ = idx.Close()

	// Reopening a database left at schema version 11 recreates the ephemeral schema.
	raw, _ := Open(dbPath)
	if _, err := raw.db.Exec(`UPDATE meta SET value='11' WHERE key='schema_version'`); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	idx2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen at v11: %v", err)
	}
	defer func() { _ = idx2.Close() }()
	if _, err := idx2.FindTicketByExternalRef("github", "o/r#5"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("v11 reset should drop rows, err = %v", err)
	}
}

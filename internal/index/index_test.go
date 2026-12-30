package index

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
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
	if err := idx.db.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&ver); err != nil || ver != "29" {
		t.Fatalf("schema_version = %q err=%v, want 28", ver, err)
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

func TestListTicketsByExternalRef(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	fixtures := []model.Ticket{
		{
			ID: "P-1", Project: "p", Kind: "pr", Title: "PR ticket", Status: "open",
			Priority: "normal", Reporter: "a", CreatedAt: now, UpdatedAt: now,
			ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#1", Kind: "pr", State: "open"},
		},
		{
			ID: "P-2", Project: "p", Kind: "task", Title: "Task with PR", Status: "in_progress",
			Priority: "normal", Reporter: "a", CreatedAt: now, UpdatedAt: now,
			ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#2", Kind: "pr", State: "open"},
		},
		{
			ID: "P-3", Project: "p", Kind: "bug", Title: "GitHub issue", Status: "open",
			Priority: "normal", Reporter: "a", CreatedAt: now, UpdatedAt: now,
			ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#3", Kind: "issue", State: "open"},
		},
		{
			ID: "P-4", Project: "p", Kind: "task", Title: "Other adapter PR", Status: "open",
			Priority: "normal", Reporter: "a", CreatedAt: now, UpdatedAt: now,
			ExternalRef: &model.ExternalRef{Adapter: "jira", Key: "J-1", Kind: "pr", State: "open"},
		},
		{
			ID: "P-5", Project: "p", Kind: "task", Title: "No external ref", Status: "open",
			Priority: "normal", Reporter: "a", CreatedAt: now, UpdatedAt: now,
		},
	}
	for _, tk := range fixtures {
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "p", TicketID: tk.ID}, ""); err != nil {
			t.Fatal(err)
		}
	}

	prs, err := idx.ListTicketsByExternalRef("github", "pr")
	if err != nil {
		t.Fatalf("ListTicketsByExternalRef(github, pr): %v", err)
	}
	if len(prs) != 2 || prs[0].ID != "P-1" || prs[1].ID != "P-2" {
		t.Fatalf("ListTicketsByExternalRef(github, pr) = %+v, want [P-1, P-2]", prs)
	}

	allGH, err := idx.ListTicketsByExternalRef("github", "")
	if err != nil {
		t.Fatalf("ListTicketsByExternalRef(github, ''): %v", err)
	}
	if len(allGH) != 3 || allGH[0].ID != "P-1" || allGH[1].ID != "P-2" || allGH[2].ID != "P-3" {
		t.Fatalf("ListTicketsByExternalRef(github, '') = %+v, want [P-1, P-2, P-3]", allGH)
	}
}

func TestListTicketsByExternalRefMatchesGetTicket(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	tk := model.Ticket{
		ID: "P-1", Project: "p", Kind: "pr", Title: "PR ticket", Status: "open", Labels: []string{"deps"},
		Priority: "normal", Reporter: "a", CreatedAt: now, UpdatedAt: now,
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#1", Kind: "pr", State: "open"},
	}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "p", TicketID: tk.ID}, ""); err != nil {
		t.Fatal(err)
	}
	c := model.Comment{ID: "c1", TicketID: tk.ID, Author: "a", Body: "b", CreatedAt: now}
	if _, err := idx.AddCommentAndEvent(tk, c, model.Event{Type: "comment.added", Project: "p", TicketID: tk.ID, Actor: "a"}, ""); err != nil {
		t.Fatal(err)
	}

	listed, err := idx.ListTicketsByExternalRef("github", "pr")
	if err != nil {
		t.Fatalf("ListTicketsByExternalRef: %v", err)
	}
	got, _, err := idx.GetTicket("P-1")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if len(listed) != 1 || !reflect.DeepEqual(listed[0], got) {
		t.Fatalf("ListTicketsByExternalRef = %+v, want exactly GetTicket's %+v", listed, got)
	}
	if none, err := idx.ListTicketsByExternalRef("jira", "pr"); err != nil || len(none) != 0 {
		t.Fatalf("no-match = %+v, %v; want empty", none, err)
	}
}

func TestCommentCountsForTicketsScoped(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()
	now := time.Now().UTC().Truncate(time.Second)
	if err := idx.UpsertProject(model.Project{Slug: "tillr", DisplayName: "Tillr", IDPrefix: "TILLR", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	mk := func(n int) model.Ticket {
		return model.Ticket{ID: model.FormatTicketID("tillr", n), Slug: "t", Project: "tillr", Kind: "bug", Status: "open", Title: "t", Priority: "normal", Reporter: "r", CreatedAt: now, UpdatedAt: now}
	}
	for n := 1; n <= 3; n++ {
		tk := mk(n)
		ev := model.Event{Type: "ticket.created", Project: "tillr", TicketID: tk.ID, Actor: "r"}
		if _, err := idx.UpsertTicketAndEvent(tk, ev, ""); err != nil {
			t.Fatalf("UpsertTicketAndEvent: %v", err)
		}
	}
	tk1 := mk(1)
	for _, cid := range []string{"c1", "c2"} {
		c := model.Comment{ID: cid, TicketID: tk1.ID, Author: "a", Body: "b", CreatedAt: now}
		if _, err := idx.AddCommentAndEvent(tk1, c, model.Event{Type: "comment.added", Project: "tillr", TicketID: tk1.ID, Actor: "a"}, ""); err != nil {
			t.Fatalf("AddCommentAndEvent: %v", err)
		}
	}
	if got, err := idx.CommentCountsForTickets(nil); err != nil || len(got) != 0 {
		t.Fatalf("empty ids = %v, %v; want empty map", got, err)
	}
	got, err := idx.CommentCountsForTickets([]string{"TILLR-1", "TILLR-2"})
	if err != nil {
		t.Fatalf("CommentCountsForTickets: %v", err)
	}
	if got["TILLR-1"] != 2 || len(got) != 1 {
		t.Fatalf("counts = %v, want only TILLR-1:2 (zero-comment tickets absent)", got)
	}
	// More IDs than one SQL chunk must still work.
	many := make([]string, 0, sqlInChunk*2+1)
	for i := 0; i < sqlInChunk*2; i++ {
		many = append(many, "NONE-"+strings.Repeat("x", 1)+string(rune('a'+i%26)))
	}
	many = append(many, "TILLR-1")
	if got, err := idx.CommentCountsForTickets(many); err != nil || got["TILLR-1"] != 2 {
		t.Fatalf("chunked counts = %v, %v", got, err)
	}
	// Attention with no candidates (all duty projects have none) must not error.
	if _, err := idx.ListAttention([]string{"nobody"}, false); err != nil {
		t.Fatalf("ListAttention: %v", err)
	}
}

func TestFlowStatsExcludesExternalBoardsInGlobalView(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()
	now := time.Now().UTC().Truncate(time.Second)
	for _, p := range []model.Project{
		{Slug: "tillr", DisplayName: "Tillr", IDPrefix: "TILLR", CreatedAt: now, UpdatedAt: now},
		{Slug: "podman", Type: model.BoardTypeExternal, DisplayName: "Podman", IDPrefix: "PODMAN", CreatedAt: now, UpdatedAt: now},
	} {
		if err := idx.UpsertProject(p); err != nil {
			t.Fatalf("UpsertProject: %v", err)
		}
	}
	for i, proj := range []string{"tillr", "podman", "podman"} {
		tk := model.Ticket{ID: model.FormatTicketID(proj, i+1), Slug: "t", Project: proj, Kind: "bug", Status: "open", Title: "t", Priority: "high", Reporter: "project:tillr/agent", CreatedAt: now, UpdatedAt: now}
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: proj, TicketID: tk.ID, Actor: "r"}, ""); err != nil {
			t.Fatalf("UpsertTicketAndEvent: %v", err)
		}
	}
	global, err := idx.FlowStats("", "24h")
	if err != nil {
		t.Fatalf("FlowStats: %v", err)
	}
	if global.Total != 1 || global.Open != 1 || global.BugOpen != 1 || global.HighUrgent != 1 || global.CreatedInWindow != 1 {
		t.Fatalf("global stats = %+v, want only the managed ticket", global)
	}
	if len(global.WaitingMost) != 0 {
		t.Fatalf("WaitingMost = %v, want none (same-project reporter)", global.WaitingMost)
	}
	ext, err := idx.FlowStats("podman", "24h")
	if err != nil {
		t.Fatalf("FlowStats: %v", err)
	}
	if ext.Total != 2 || len(ext.WaitingMost) != 1 || ext.WaitingMost[0].Project != "tillr" || ext.WaitingMost[0].OpenWaiting != 2 {
		t.Fatalf("podman stats = %+v", ext)
	}
}

func TestCachedAggregatesInvalidateOnWrite(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()
	now := time.Now().UTC().Truncate(time.Second)
	if err := idx.UpsertProject(model.Project{Slug: "tillr", DisplayName: "Tillr", IDPrefix: "TILLR", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	put := func(n int, status string) {
		tk := model.Ticket{ID: model.FormatTicketID("tillr", n), Slug: "t", Project: "tillr", Kind: "bug", Status: status, Title: "t", Priority: "normal", Reporter: "project:other/agent", CreatedAt: now, UpdatedAt: now}
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "tillr", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
			t.Fatalf("UpsertTicketAndEvent: %v", err)
		}
	}
	summary := func() (open, total int) {
		sums, err := idx.ListProjectSummaries()
		if err != nil {
			t.Fatalf("ListProjectSummaries: %v", err)
		}
		for _, s := range sums {
			if s.Slug == "tillr" {
				return s.OpenCount, s.TotalCount
			}
		}
		t.Fatal("tillr summary missing")
		return
	}
	if o, n := summary(); o != 0 || n != 0 {
		t.Fatalf("empty summary = %d/%d", o, n)
	}
	put(1, "open")
	if o, n := summary(); o != 1 || n != 1 {
		t.Fatalf("after first write summary = %d/%d, want 1/1 (stale cache)", o, n)
	}
	put(1, "resolved") // status change on the same ticket
	put(2, "open")
	if o, n := summary(); o != 1 || n != 2 {
		t.Fatalf("after status change summary = %d/%d, want 1/2", o, n)
	}
	out, err := idx.OutgoingCounts()
	if err != nil {
		t.Fatalf("OutgoingCounts: %v", err)
	}
	if got := out["other"]; got != [2]int{1, 2} {
		t.Fatalf("OutgoingCounts[other] = %v, want [1 2]", got)
	}
	put(3, "open")
	if out, _ = idx.OutgoingCounts(); out["other"] != [2]int{2, 3} {
		t.Fatalf("OutgoingCounts after write = %v, want [2 3]", out["other"])
	}
	slugs, err := idx.ListProjects()
	if err != nil || len(slugs) != 2 || slugs[0] != model.InboxProject || slugs[1] != "tillr" {
		t.Fatalf("ListProjects = %v, %v", slugs, err)
	}
}

func TestListTicketsMultiStatusLimitMergesByUpdatedAt(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	if err := idx.UpsertProject(model.Project{Slug: "tillr", DisplayName: "Tillr", IDPrefix: "TILLR", CreatedAt: base, UpdatedAt: base}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	statuses := []string{"open", "resolved", "triaged", "closed", "open"}
	for i, st := range statuses {
		ts := base.Add(time.Duration(i) * time.Minute)
		tk := model.Ticket{ID: model.FormatTicketID("tillr", i+1), Slug: "t", Project: "tillr", Kind: "bug", Status: st, Title: "t", Priority: "normal", Reporter: "u", CreatedAt: ts, UpdatedAt: ts}
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "tillr", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
			t.Fatalf("UpsertTicketAndEvent: %v", err)
		}
	}
	got, err := idx.ListTickets(ListFilter{Statuses: []string{"open", "triaged", "resolved", "open"}, Limit: 3})
	if err != nil {
		t.Fatalf("ListTickets: %v", err)
	}
	var ids []string
	for _, tk := range got {
		ids = append(ids, tk.ID)
	}
	want := []string{model.FormatTicketID("tillr", 5), model.FormatTicketID("tillr", 3), model.FormatTicketID("tillr", 2)}
	if len(ids) != 3 || ids[0] != want[0] || ids[1] != want[1] || ids[2] != want[2] {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
}

func TestListAttentionPrefilterKeepsRelatedTickets(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()
	now := time.Now().UTC().Truncate(time.Second)
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if err := idx.UpsertProject(model.Project{Slug: slug, DisplayName: slug, IDPrefix: model.ProjectPrefix(slug), CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatalf("UpsertProject: %v", err)
		}
	}
	put := func(tk model.Ticket) {
		tk.Slug, tk.Kind, tk.Priority, tk.CreatedAt, tk.UpdatedAt = "t", "bug", "normal", now, now
		if tk.Status == "needs_info" {
			tk.UpdatedAt = now.Add(time.Minute) // after the reporter's creation watermark
		}
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: tk.Project, TicketID: tk.ID, Actor: "r"}, ""); err != nil {
			t.Fatalf("UpsertTicketAndEvent: %v", err)
		}
	}
	put(model.Ticket{ID: "BETA-1", Project: "beta", Status: "open", Title: "own board", Reporter: "project:gamma/agent"})              // beta's own incoming
	put(model.Ticket{ID: "GAMMA-1", Project: "gamma", Status: "open", Title: "ping @beta please", Reporter: "project:gamma/agent"})    // mention
	put(model.Ticket{ID: "GAMMA-2", Project: "gamma", Status: "open", Title: "unrelated", Reporter: "project:gamma/agent"})            // unrelated
	put(model.Ticket{ID: "ALPHA-1", Project: "alpha", Status: "needs_info", Title: "waiting on beta", Reporter: "project:beta/agent"}) // needs_info reporter
	put(model.Ticket{ID: "GAMMA-3", Project: "gamma", Status: "resolved", Title: "done", Reporter: "project:gamma/agent"})             // terminal
	items, err := idx.ListAttention([]string{"beta"}, false)
	if err != nil {
		t.Fatalf("ListAttention: %v", err)
	}
	got := map[string]string{}
	for _, it := range items {
		got[it.TicketID] = it.Reason
	}
	want := map[string]string{"BETA-1": "incoming_open", "GAMMA-1": "targeted_ticket", "ALPHA-1": "needs_info_waiting"}
	if len(got) != len(want) {
		t.Fatalf("attention = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("attention = %v, want %v", got, want)
		}
	}
}

func TestOutboxCommentsUpdateOrderAndReindexRecovery(t *testing.T) {
	st, err := store.NewMarkdownStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	for _, slug := range []string{"alpha", "beta"} {
		if _, err := st.AdoptProject(model.Project{Slug: slug}); err != nil {
			t.Fatalf("AdoptProject(%s): %v", slug, err)
		}
	}
	tkAlpha, err := st.CreateTicket(model.Ticket{
		Project: "alpha", Kind: "bug", Title: "Alpha issue", Reporter: "r",
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/a#1", Kind: "issue"},
	})
	if err != nil {
		t.Fatal(err)
	}
	tkBeta, err := st.CreateTicket(model.Ticket{
		Project: "beta", Kind: "pr", Title: "Beta PR", Reporter: "r",
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/b#2", Kind: "pr"},
	})
	if err != nil {
		t.Fatal(err)
	}

	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	for _, slug := range []string{"alpha", "beta"} {
		p, err := st.GetProject(slug)
		if err != nil {
			t.Fatal(err)
		}
		if err := idx.UpsertProject(p); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := idx.UpsertTicketAndEvent(tkAlpha, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tkAlpha.ID}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := idx.UpsertTicketAndEvent(tkBeta, model.Event{Type: "ticket.created", Project: "beta", TicketID: tkBeta.ID}, ""); err != nil {
		t.Fatal(err)
	}

	t0 := time.Now().UTC().Truncate(time.Second)
	addComment := func(tk model.Ticket, body, vis, state string, ts time.Time) model.Comment {
		_, c, err := st.AddCommentRecord(tk.ID, model.Comment{
			Author: "agent", Body: body, Visibility: vis, ExternalState: state,
		}, false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SetCommentTimestamps(tk.ID, c.ID, ts, nil); err != nil {
			t.Fatal(err)
		}
		c.CreatedAt = ts
		if _, err := idx.AddCommentAndEvent(tk, c, model.Event{Type: "comment.created", Project: tk.Project, TicketID: tk.ID}, ""); err != nil {
			t.Fatal(err)
		}
		return c
	}

	// Older pending_approval on beta, newer failed on alpha, plus internal/published/rejected excluded.
	cBetaPending := addComment(tkBeta, "beta pending oldest", model.VisibilityPublic, model.ExternalStatePendingApproval, t0.Add(-3*time.Minute))
	_ = addComment(tkAlpha, "internal note", model.VisibilityInternal, "", t0.Add(-2*time.Minute))
	cAlphaFailed := addComment(tkAlpha, "alpha failed originalword", model.VisibilityPublic, model.ExternalStateFailed, t0.Add(-1*time.Minute))
	_ = addComment(tkAlpha, "already published", model.VisibilityPublic, model.ExternalStatePublished, t0)
	_ = addComment(tkBeta, "rejected draft", model.VisibilityInternal, model.ExternalStateRejected, t0.Add(time.Minute))

	outbox, err := idx.ListOutboxComments("")
	if err != nil {
		t.Fatalf("ListOutboxComments: %v", err)
	}
	if len(outbox) != 2 {
		t.Fatalf("outbox len = %d, want 2: %+v", len(outbox), outbox)
	}
	if outbox[0].TicketID != tkBeta.ID || outbox[0].ID != cBetaPending.ID {
		t.Fatalf("outbox[0] = %s/%s, want %s/%s", outbox[0].TicketID, outbox[0].ID, tkBeta.ID, cBetaPending.ID)
	}
	if outbox[1].TicketID != tkAlpha.ID || outbox[1].ID != cAlphaFailed.ID {
		t.Fatalf("outbox[1] = %s/%s, want %s/%s", outbox[1].TicketID, outbox[1].ID, tkAlpha.ID, cAlphaFailed.ID)
	}

	scoped, err := idx.ListOutboxComments("alpha")
	if err != nil {
		t.Fatalf("ListOutboxComments(alpha): %v", err)
	}
	if len(scoped) != 1 || scoped[0].ID != cAlphaFailed.ID || scoped[0].TicketID != tkAlpha.ID {
		t.Fatalf("scoped outbox = %+v", scoped)
	}

	// UpdateCommentAndEvent updates body, visibility/external fields, and FTS5.
	tkAlphaUpdated, cAlphaPublished, err := st.UpdateComment(tkAlpha.ID, cAlphaFailed.ID, func(c *model.Comment) error {
		c.Body = "alpha published replacementword"
		c.Visibility = model.VisibilityPublic
		c.ExternalState = model.ExternalStatePublished
		c.ExternalID = "444"
		c.ExternalURL = "https://github.com/o/a/issues/1#issuecomment-444"
		c.ApprovedBy = "human"
		return nil
	})
	if err != nil {
		t.Fatalf("store.UpdateComment: %v", err)
	}
	if _, err := idx.UpdateCommentAndEvent(tkAlphaUpdated, cAlphaPublished, model.Event{Type: "comment.published", Project: "alpha", TicketID: tkAlpha.ID}); err != nil {
		t.Fatalf("UpdateCommentAndEvent: %v", err)
	}

	if hits, err := idx.SearchTickets("replacementword", ListFilter{}); err != nil || len(hits) != 1 || hits[0].Ticket.ID != tkAlpha.ID {
		t.Fatalf("FTS5 search for replacementword = %+v err=%v", hits, err)
	}
	if hits, err := idx.SearchTickets("originalword", ListFilter{}); err != nil || len(hits) != 0 {
		t.Fatalf("FTS5 search for stale originalword = %+v err=%v", hits, err)
	}

	gotAlpha, err := idx.GetComment(tkAlpha.ID, cAlphaFailed.ID)
	if err != nil {
		t.Fatalf("GetComment: %v", err)
	}
	if gotAlpha.ExternalState != model.ExternalStatePublished || gotAlpha.ExternalID != "444" || gotAlpha.ExternalURL != "https://github.com/o/a/issues/1#issuecomment-444" || gotAlpha.ApprovedBy != "human" {
		t.Fatalf("GetComment after update = %+v", gotAlpha)
	}

	// Outbox now only has beta's pending_approval comment.
	outbox, err = idx.ListOutboxComments("")
	if err != nil || len(outbox) != 1 || outbox[0].ID != cBetaPending.ID {
		t.Fatalf("outbox after publish = %+v err=%v", outbox, err)
	}

	// Reindex into a fresh ephemeral SQLite DB from canonical Markdown and verify recovery.
	idx2, err := Open(filepath.Join(t.TempDir(), "rebuilt.db"))
	if err != nil {
		t.Fatalf("Open rebuilt: %v", err)
	}
	defer func() { _ = idx2.Close() }()

	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	bundles, err := st.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := idx2.Rebuild(projects, bundles); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}

	rebuiltAlpha, err := idx2.GetComment(tkAlpha.ID, cAlphaFailed.ID)
	if err != nil {
		t.Fatalf("rebuilt GetComment: %v", err)
	}
	if rebuiltAlpha.Body != "alpha published replacementword" ||
		rebuiltAlpha.Visibility != model.VisibilityPublic ||
		rebuiltAlpha.ExternalState != model.ExternalStatePublished ||
		rebuiltAlpha.ExternalID != "444" ||
		rebuiltAlpha.ExternalURL != "https://github.com/o/a/issues/1#issuecomment-444" ||
		rebuiltAlpha.ApprovedBy != "human" {
		t.Fatalf("rebuilt comment mismatch = %+v", rebuiltAlpha)
	}

	rebuiltOutbox, err := idx2.ListOutboxComments("")
	if err != nil || len(rebuiltOutbox) != 1 || rebuiltOutbox[0].TicketID != tkBeta.ID || rebuiltOutbox[0].ID != cBetaPending.ID {
		t.Fatalf("rebuilt outbox = %+v err=%v", rebuiltOutbox, err)
	}
}

func TestListAttentionQueryPlanAvoidsTicketsFullScan(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()
	// EXPLAIN the exact SQL ListAttention runs: ticket rows must be reached by seek from the
	// candidate-id set, never by a full scan of tickets' primary-key index.
	for _, topics := range []map[string][]string{nil, {"x": {"t"}}} {
		q, args := attentionTicketsQuery([]string{"x", "y"}, topics, false)
		rows, err := idx.db.Query("EXPLAIN QUERY PLAN "+q, args...)
		if err != nil {
			t.Fatalf("explain: %v", err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		_ = rows.Close()
		joined := strings.Join(plan, "\n")
		sawSeek := false
		for _, d := range plan {
			if d == "SCAN tickets" || strings.Contains(d, "SCAN tickets USING INDEX sqlite_autoindex_tickets_1") ||
				(strings.HasPrefix(d, "SCAN tickets USING") && !strings.Contains(d, "idx_tickets_attention_cand") && !strings.Contains(d, "idx_tickets_terminal_changed")) {
				t.Fatalf("full-table tickets scan %q in plan:\n%s", d, joined)
			}
			if strings.HasPrefix(d, "SEARCH tickets USING") && strings.Contains(d, "(id=?)") && !strings.Contains(d, "COVERING") {
				sawSeek = true
			}
		}
		if !sawSeek {
			t.Fatalf("ticket rows are not fetched by id seek; plan:\n%s", joined)
		}
	}
}

func TestSearchSnippetsPlanScansMatchesOnce(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	rows, err := idx.db.Query("EXPLAIN QUERY PLAN "+searchSnippetsQuery(3), "latency", 1, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var id, parent, unused int
	var detail string
	if !rows.Next() {
		t.Fatal("missing query plan")
	}
	if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
		t.Fatal(err)
	}
	// An equality constraint on FTS rowid causes a separate MATCH scan per ID.
	if !strings.Contains(detail, "VIRTUAL TABLE INDEX 0:M") {
		t.Fatalf("snippet query must scan FTS matches once, got %q", detail)
	}
}

func TestSearchTicketsSnippetsAndLimit(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()
	now := time.Now().UTC().Truncate(time.Second)
	if err := idx.UpsertProject(model.Project{Slug: "alpha", DisplayName: "alpha", IDPrefix: "ALPHA", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		tk := model.Ticket{ID: model.FormatTicketID("alpha", i), Slug: "t", Project: "alpha", Kind: "bug", Status: "open", Priority: "normal",
			Title: "latency spike", Body: "the latency is high", Reporter: "r", CreatedAt: now, UpdatedAt: now}
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
			t.Fatal(err)
		}
	}
	res, err := idx.SearchTickets("latency", ListFilter{Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 {
		t.Fatalf("len = %d, want 3", len(res))
	}
	for _, r := range res {
		if !strings.Contains(r.Snippet, "[latency]") {
			t.Fatalf("snippet %q lacks highlighted match", r.Snippet)
		}
	}
}

func TestSearchTicketsWeightsTitleAboveBodyAndComments(t *testing.T) {
	idx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	if err := idx.UpsertProject(model.Project{
		Slug:        "tillr",
		DisplayName: "Tillr",
		IDPrefix:    "TILLR",
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}

	// Insert 12 body/comment-only hits with repeated occurrences so unweighted BM25
	// would rank them ahead of a single title match and crowd it out of Limit=10.
	for i := 1; i <= 12; i++ {
		id := fmt.Sprintf("TILLR-%d", i)
		tk := model.Ticket{
			ID:        id,
			Slug:      fmt.Sprintf("unrelated-worker-%d", i),
			Project:   "tillr",
			Kind:      "bug",
			Title:     fmt.Sprintf("Unrelated worker issue %d", i),
			Body:      "completes:hook failed in completes:hook handler under completes:hook load",
			Status:    "open",
			Priority:  "normal",
			Reporter:  "project:tillr/agent",
			CreatedAt: now,
			UpdatedAt: now.Add(time.Duration(i) * time.Second),
		}
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "tillr", TicketID: id, Actor: tk.Reporter}, ""); err != nil {
			t.Fatalf("UpsertTicketAndEvent %s: %v", id, err)
		}
		c := model.Comment{ID: "c1", TicketID: id, Author: tk.Reporter, Body: "completes:hook also logged here", CreatedAt: now}
		if _, err := idx.AddCommentAndEvent(tk, c, model.Event{Type: "comment.created", Project: "tillr", TicketID: id, Actor: tk.Reporter}, ""); err != nil {
			t.Fatalf("AddCommentAndEvent %s: %v", id, err)
		}
	}

	titleHit := model.Ticket{
		ID:        "TILLR-13",
		Slug:      "completes-hook-drops-events",
		Project:   "tillr",
		Kind:      "bug",
		Title:     "completes:hook registration drops events when queue is full",
		Body:      "Observed during startup.",
		Status:    "open",
		Priority:  "normal",
		Reporter:  "project:tillr/agent",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, err := idx.UpsertTicketAndEvent(titleHit, model.Event{Type: "ticket.created", Project: "tillr", TicketID: titleHit.ID, Actor: titleHit.Reporter}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent titleHit: %v", err)
	}

	res, err := idx.SearchTickets("completes OR hook", ListFilter{Projects: []string{"tillr"}, Limit: 10})
	if err != nil {
		t.Fatalf("SearchTickets: %v", err)
	}
	if len(res) != 10 {
		t.Fatalf("SearchTickets len = %d, want 10", len(res))
	}
	if res[0].ID != "TILLR-13" {
		t.Fatalf("SearchTickets[0] = %s (%q, rank=%f), want TILLR-13 (title match) to rank first ahead of body-only hits", res[0].ID, res[0].Title, res[0].Rank)
	}
}

func TestWALPragmasConfigured(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "flapboard.db")
	idx, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	var journalMode string
	if err := idx.db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}

	var busyTimeout int
	if err := idx.db.QueryRow(`PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if busyTimeout != defaultBusyTimeoutMs {
		t.Fatalf("busy_timeout = %d, want %d", busyTimeout, defaultBusyTimeoutMs)
	}

	var journalSizeLimit int64
	if err := idx.db.QueryRow(`PRAGMA journal_size_limit`).Scan(&journalSizeLimit); err != nil {
		t.Fatalf("PRAGMA journal_size_limit: %v", err)
	}
	if journalSizeLimit != defaultJournalSizeLimit {
		t.Fatalf("journal_size_limit = %d, want %d", journalSizeLimit, defaultJournalSizeLimit)
	}

	// Ensure in-memory databases still open cleanly with the same pragmas.
	memIdx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:): %v", err)
	}
	_ = memIdx.Close()
}

func TestPeriodicWALTruncateCheckpoint(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "flapboard.db")
	idx, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	walPath := dbPath + "-wal"
	now := time.Now().UTC().Truncate(time.Second)
	if err := idx.UpsertProject(model.Project{
		Slug:        "tillr",
		DisplayName: "Tillr",
		IDPrefix:    "TILLR",
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}

	// UpsertProject counted as write #1; perform writes up to checkpointInterval-1
	// and confirm the WAL has accumulated frames before the periodic checkpoint.
	for i := 2; i < defaultWALCheckpointWrites; i++ {
		tk := model.Ticket{
			ID:        model.FormatTicketID("tillr", i),
			Slug:      fmt.Sprintf("ticket-%d", i),
			Project:   "tillr",
			Kind:      "bug",
			Title:     fmt.Sprintf("Ticket %d", i),
			Status:    "open",
			Priority:  "normal",
			Reporter:  "tester",
			CreatedAt: now,
			UpdatedAt: now,
		}
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{
			Type:     "ticket.created",
			Project:  "tillr",
			TicketID: tk.ID,
			Actor:    "tester",
		}, ""); err != nil {
			t.Fatalf("UpsertTicketAndEvent(%d): %v", i, err)
		}
	}

	info, err := os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat wal before checkpoint: %v", err)
	}
	if info.Size() == 0 {
		t.Fatalf("expected non-empty WAL before periodic checkpoint")
	}

	// The Nth write triggers PRAGMA wal_checkpoint(TRUNCATE) and truncates the WAL to 0.
	lastID := model.FormatTicketID("tillr", defaultWALCheckpointWrites)
	if _, err := idx.UpsertTicketAndEvent(model.Ticket{
		ID:        lastID,
		Slug:      "ticket-last",
		Project:   "tillr",
		Kind:      "bug",
		Title:     "Ticket last",
		Status:    "open",
		Priority:  "normal",
		Reporter:  "tester",
		CreatedAt: now,
		UpdatedAt: now,
	}, model.Event{
		Type:     "ticket.created",
		Project:  "tillr",
		TicketID: lastID,
		Actor:    "tester",
	}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent(last): %v", err)
	}

	info, err = os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat wal after periodic checkpoint: %v", err)
	}
	if info.Size() != 0 {
		t.Fatalf("WAL size after periodic TRUNCATE checkpoint = %d, want 0", info.Size())
	}

	// Write again so WAL grows, then verify explicit Checkpoint() also truncates to 0.
	extraID := model.FormatTicketID("tillr", defaultWALCheckpointWrites+1)
	if _, err := idx.UpsertTicketAndEvent(model.Ticket{
		ID:        extraID,
		Slug:      "ticket-extra",
		Project:   "tillr",
		Kind:      "bug",
		Title:     "Ticket extra",
		Status:    "open",
		Priority:  "normal",
		Reporter:  "tester",
		CreatedAt: now,
		UpdatedAt: now,
	}, model.Event{
		Type:     "ticket.created",
		Project:  "tillr",
		TicketID: extraID,
		Actor:    "tester",
	}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent(extra): %v", err)
	}
	if err := idx.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	info, err = os.Stat(walPath)
	if err != nil {
		t.Fatalf("stat wal after explicit Checkpoint: %v", err)
	}
	if info.Size() != 0 {
		t.Fatalf("WAL size after explicit Checkpoint = %d, want 0", info.Size())
	}
}

func TestSchemaV14LifecycleFieldsRoundTripAndReindex(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	pingAll := now.Add(2 * time.Minute)
	pingAlpha := now.Add(5 * time.Minute)
	proj := model.Project{
		Slug:        "surv",
		DisplayName: "Survey",
		IDPrefix:    "SURV",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := idx.UpsertProject(proj); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}

	tk := model.Ticket{
		ID:              "SURV-2",
		Slug:            "follow-up-round",
		Project:         "surv",
		Kind:            "discussion",
		Title:           "Lifecycle roundtrip survey",
		Body:            "roundtrip lifecycle body",
		Status:          "paused",
		Priority:        "normal",
		Targets:         []string{"alpha", "beta", "charlie"},
		ExcludedTargets: []string{"charlie"},
		FollowUpOf:      "SURV-1",
		Draft:           true,
		SurveyPingedAt:  &pingAll,
		TargetPingedAt:  map[string]time.Time{"alpha": pingAlpha},
		Reporter:        "project:surv/agent",
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "surv", TicketID: "SURV-2", Actor: tk.Reporter}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}

	assertTicket := func(label string, got model.Ticket) {
		t.Helper()
		if !got.Draft {
			t.Fatalf("%s: Draft = false, want true", label)
		}
		if got.FollowUpOf != "SURV-1" {
			t.Fatalf("%s: FollowUpOf = %q, want SURV-1", label, got.FollowUpOf)
		}
		if !slices.Equal(got.ExcludedTargets, []string{"charlie"}) {
			t.Fatalf("%s: ExcludedTargets = %v, want [charlie]", label, got.ExcludedTargets)
		}
		if got.SurveyPingedAt == nil || !got.SurveyPingedAt.Equal(pingAll) {
			t.Fatalf("%s: SurveyPingedAt = %v, want %v", label, got.SurveyPingedAt, pingAll)
		}
		if gotTP := got.TargetPingedAt["alpha"]; !gotTP.Equal(pingAlpha) {
			t.Fatalf("%s: TargetPingedAt[alpha] = %v, want %v", label, gotTP, pingAlpha)
		}
	}

	got, _, err := idx.GetTicket("SURV-2")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	assertTicket("GetTicket", got)

	listed, err := idx.ListTickets(ListFilter{Projects: []string{"surv"}})
	if err != nil || len(listed) != 1 {
		t.Fatalf("ListTickets = %d err=%v, want 1", len(listed), err)
	}
	assertTicket("ListTickets", listed[0])

	searched, err := idx.SearchTickets("roundtrip", ListFilter{})
	if err != nil || len(searched) != 1 {
		t.Fatalf("Search = %d err=%v, want 1", len(searched), err)
	}
	assertTicket("Search", searched[0].Ticket)

	surveys, err := idx.ListSurveys([]string{"paused"}, 10)
	if err != nil || len(surveys) != 1 {
		t.Fatalf("ListSurveys = %d err=%v, want 1", len(surveys), err)
	}
	assertTicket("ListSurveys", surveys[0])

	// Rebuild (used by hub.Reindex) into a fresh DB must round-trip all v14 fields.
	idx2, err := Open(filepath.Join(t.TempDir(), "reindexed.db"))
	if err != nil {
		t.Fatalf("Open idx2: %v", err)
	}
	defer func() { _ = idx2.Close() }()
	if _, _, err := idx2.Rebuild([]model.Project{proj}, []store.TicketBundle{{Ticket: tk}}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	rebuilt, _, err := idx2.GetTicket("SURV-2")
	if err != nil {
		t.Fatalf("GetTicket after Rebuild: %v", err)
	}
	assertTicket("Rebuild", rebuilt)
}

func TestEvaluateTicketAttentionDraftAndPaused(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	for _, p := range []model.Project{
		{Slug: "alpha", DisplayName: "alpha", IDPrefix: "ALPHA", CreatedAt: now, UpdatedAt: now},
		{Slug: "beta", DisplayName: "beta", IDPrefix: "BETA", CreatedAt: now, UpdatedAt: now},
		{Slug: "gamma", DisplayName: "gamma", IDPrefix: "GAMMA", Topics: []string{"ops"}, CreatedAt: now, UpdatedAt: now},
	} {
		if err := idx.UpsertProject(p); err != nil {
			t.Fatalf("UpsertProject(%s): %v", p.Slug, err)
		}
	}

	// Resolved blocker so dependency-resolved attention would otherwise fire for alpha.
	if _, err := idx.UpsertTicketAndEvent(model.Ticket{
		ID: "BETA-1", Slug: "blocker", Project: "beta", Kind: "task", Title: "Blocker",
		Status: "resolved", Priority: "normal", Reporter: "project:beta/agent",
		CreatedAt: now, UpdatedAt: now.Add(time.Minute),
	}, model.Event{Type: "ticket.created", Project: "beta", TicketID: "BETA-1", Actor: "project:beta/agent"}, ""); err != nil {
		t.Fatalf("UpsertTicket(BETA-1): %v", err)
	}

	// Draft ticket suppresses all attention including incoming_open, survey_requested,
	// targeted_ticket, watched_new_ticket, topic_ticket, dependency_resolved, and targeted_comment.
	draftTk := model.Ticket{
		ID: "ALPHA-1", Slug: "draft-all", Project: "alpha", Kind: "discussion",
		Title: "Draft @beta @gamma", Body: "body", Status: "open", Priority: "normal",
		Draft: true, Targets: []string{"beta"}, Watchers: []string{"gamma"}, Topics: []string{"ops"},
		DependsOn: []string{"BETA-1"}, Reporter: "project:alpha/agent",
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := idx.UpsertTicketAndEvent(draftTk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: "ALPHA-1", Actor: draftTk.Reporter}, ""); err != nil {
		t.Fatalf("UpsertTicket(ALPHA-1): %v", err)
	}
	if _, err := idx.AddCommentAndEvent(draftTk, model.Comment{
		ID: "c1", TicketID: "ALPHA-1", Author: "project:alpha/agent", To: []string{"beta"},
		Body: "@beta please check draft", CreatedAt: now.Add(2 * time.Minute),
	}, model.Event{Type: "comment.created", Project: "alpha", TicketID: "ALPHA-1", Actor: "project:alpha/agent"}, ""); err != nil {
		t.Fatalf("AddComment(ALPHA-1): %v", err)
	}

	items, err := idx.ListAttention([]string{"alpha", "beta", "gamma"}, false)
	if err != nil {
		t.Fatalf("ListAttention(draft): %v", err)
	}
	for _, it := range items {
		if it.TicketID == "ALPHA-1" {
			t.Fatalf("expected no attention for draft ticket ALPHA-1, got %+v", it)
		}
	}

	// Paused non-draft ticket suppresses survey_requested, targeted_ticket, watched_new_ticket,
	// topic_ticket, dependency_resolved, and non-targeted replies, while preserving targeted_comment.
	pausedTk := model.Ticket{
		ID: "ALPHA-2", Slug: "paused-thread", Project: "alpha", Kind: "discussion",
		Title: "Paused @gamma", Body: "body", Status: "paused", Priority: "normal",
		Targets: []string{"beta"}, Watchers: []string{"gamma"}, Topics: []string{"ops"},
		DependsOn: []string{"BETA-1"}, Reporter: "project:alpha/agent",
		CreatedAt: now, UpdatedAt: now,
	}
	if _, err := idx.UpsertTicketAndEvent(pausedTk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: "ALPHA-2", Actor: pausedTk.Reporter}, ""); err != nil {
		t.Fatalf("UpsertTicket(ALPHA-2): %v", err)
	}
	// Non-targeted comment should not wake watcher gamma on a paused ticket.
	if _, err := idx.AddCommentAndEvent(pausedTk, model.Comment{
		ID: "c1", TicketID: "ALPHA-2", Author: "project:alpha/agent",
		Body: "general update while paused", CreatedAt: now.Add(2 * time.Minute),
	}, model.Event{Type: "comment.created", Project: "alpha", TicketID: "ALPHA-2", Actor: "project:alpha/agent"}, ""); err != nil {
		t.Fatalf("AddComment(ALPHA-2 c1): %v", err)
	}
	// Explicit targeted comment to beta MUST still surface via ListAttention candidate selection.
	if _, err := idx.AddCommentAndEvent(pausedTk, model.Comment{
		ID: "c2", TicketID: "ALPHA-2", Author: "project:alpha/agent", To: []string{"beta"},
		Body: "@beta direct question while paused", CreatedAt: now.Add(3 * time.Minute),
	}, model.Event{Type: "comment.created", Project: "alpha", TicketID: "ALPHA-2", Actor: "project:alpha/agent"}, ""); err != nil {
		t.Fatalf("AddComment(ALPHA-2 c2): %v", err)
	}

	items, err = idx.ListAttention([]string{"alpha", "beta", "gamma"}, false)
	if err != nil {
		t.Fatalf("ListAttention(paused): %v", err)
	}
	var pausedItems []model.AttentionItem
	for _, it := range items {
		if it.TicketID == "ALPHA-2" {
			pausedItems = append(pausedItems, it)
		}
	}
	if len(pausedItems) != 1 || pausedItems[0].ForProject != "beta" || pausedItems[0].Reason != "targeted_comment" {
		t.Fatalf("paused attention = %+v, want single targeted_comment for beta", pausedItems)
	}
}

func TestEvaluateTicketAttentionSurveyExcludedResumeAndReping(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	t0 := time.Now().UTC().Truncate(time.Second)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(2 * time.Minute)
	t3 := t0.Add(3 * time.Minute)

	for _, slug := range []string{"alpha", "beta", "gamma", "delta", "epsilon"} {
		if err := idx.UpsertProject(model.Project{Slug: slug, DisplayName: slug, IDPrefix: model.ProjectPrefix(slug), CreatedAt: t0, UpdatedAt: t0}); err != nil {
			t.Fatalf("UpsertProject(%s): %v", slug, err)
		}
	}

	tk := model.Ticket{
		ID: "ALPHA-10", Slug: "fleet-survey", Project: "alpha", Kind: "discussion",
		Title: "Fleet survey", Status: "in_progress", Priority: "normal",
		Targets:         []string{"beta", "gamma", "delta", "epsilon"},
		ExcludedTargets: []string{"epsilon"},
		AckedBy:         map[string]string{"gamma": t1.Format(time.RFC3339Nano)},
		Reporter:        "project:alpha/agent",
		CreatedAt:       t0,
		UpdatedAt:       t0,
	}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tk.ID, Actor: tk.Reporter}, ""); err != nil {
		t.Fatalf("UpsertTicket: %v", err)
	}
	// beta responds at t1.
	if _, err := idx.AddCommentAndEvent(tk, model.Comment{
		ID: "c1", TicketID: tk.ID, Author: "project:beta/agent", Body: "beta done", CreatedAt: t1,
	}, model.Event{Type: "comment.created", Project: "alpha", TicketID: tk.ID, Actor: "project:beta/agent"}, ""); err != nil {
		t.Fatalf("AddComment: %v", err)
	}

	surveyTargetsWaiting := func() map[string]time.Time {
		items, err := idx.ListAttention([]string{"beta", "gamma", "delta", "epsilon"}, false)
		if err != nil {
			t.Fatalf("ListAttention: %v", err)
		}
		got := make(map[string]time.Time)
		for _, it := range items {
			if it.TicketID == tk.ID && it.Reason == "survey_requested" {
				got[it.ForProject] = it.WaitingSince
			}
		}
		return got
	}

	// Initially: beta responded, gamma acked, epsilon excluded -> only delta wakes.
	if got := surveyTargetsWaiting(); len(got) != 1 || !got["delta"].Equal(t0) {
		t.Fatalf("initial survey_requested = %v, want only delta@t0", got)
	}

	// Pause: nobody wakes.
	tk.Status = "paused"
	tk.UpdatedAt = t1
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.updated", Project: "alpha", TicketID: tk.ID, Actor: tk.Reporter}, ""); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if got := surveyTargetsWaiting(); len(got) != 0 {
		t.Fatalf("paused survey_requested = %v, want empty", got)
	}

	// Plain resume (paused -> in_progress): only remaining pending target (delta) wakes.
	tk.Status = "in_progress"
	tk.UpdatedAt = t2
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.updated", Project: "alpha", TicketID: tk.ID, Actor: tk.Reporter}, ""); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if got := surveyTargetsWaiting(); len(got) != 1 || !got["delta"].Equal(t0) {
		t.Fatalf("plain resume survey_requested = %v, want only delta@t0", got)
	}

	// Reping selected target gamma at t2: gamma and delta wake; beta stays quiet; epsilon excluded.
	tk.TargetPingedAt = map[string]time.Time{"gamma": t2}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.updated", Project: "alpha", TicketID: tk.ID, Actor: tk.Reporter}, ""); err != nil {
		t.Fatalf("reping target gamma: %v", err)
	}
	got := surveyTargetsWaiting()
	if len(got) != 2 || !got["gamma"].Equal(t2) || !got["delta"].Equal(t0) {
		t.Fatalf("reping gamma survey_requested = %v, want gamma@t2 and delta@t0", got)
	}

	// Reping all at t3: beta, gamma, delta wake with WaitingSince == t3; epsilon still excluded.
	tk.SurveyPingedAt = &t3
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.updated", Project: "alpha", TicketID: tk.ID, Actor: tk.Reporter}, ""); err != nil {
		t.Fatalf("reping all: %v", err)
	}
	got = surveyTargetsWaiting()
	if len(got) != 3 || !got["beta"].Equal(t3) || !got["gamma"].Equal(t3) || !got["delta"].Equal(t3) {
		t.Fatalf("reping all survey_requested = %v, want beta/gamma/delta@t3 (epsilon excluded)", got)
	}
}

func TestActiveSurveyCountExcludesPausedAndDraft(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	if err := idx.UpsertProject(model.Project{Slug: "alpha", DisplayName: "alpha", IDPrefix: "ALPHA", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}

	cases := []struct {
		id     string
		status string
		draft  bool
	}{
		{"ALPHA-1", "open", false},
		{"ALPHA-2", "in_progress", false},
		{"ALPHA-3", "paused", false},
		{"ALPHA-4", "in_progress", true},
		{"ALPHA-5", "resolved", false},
	}
	for _, tc := range cases {
		if _, err := idx.UpsertTicketAndEvent(model.Ticket{
			ID: tc.id, Slug: strings.ToLower(tc.id), Project: "alpha", Kind: "discussion",
			Title: tc.id, Status: tc.status, Priority: "normal", Draft: tc.draft,
			Targets: []string{"beta"}, Reporter: "project:alpha/agent", CreatedAt: now, UpdatedAt: now,
		}, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tc.id, Actor: "project:alpha/agent"}, ""); err != nil {
			t.Fatalf("UpsertTicket(%s): %v", tc.id, err)
		}
	}

	count, err := idx.ActiveSurveyCount()
	if err != nil {
		t.Fatalf("ActiveSurveyCount: %v", err)
	}
	if count != 2 {
		t.Fatalf("ActiveSurveyCount() = %d, want 2 (open + in_progress non-draft)", count)
	}
}

func TestListAndSearchFilterByPriorityAndSeverity(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()

	if err := idx.UpsertProject(model.Project{Slug: "alpha", DisplayName: "Alpha", Type: model.BoardTypeManaged}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tickets := []model.Ticket{
		{ID: "ALPHA-1", Slug: "a1", Project: "alpha", Kind: "bug", Title: "Token auth bug", Status: "open", Priority: "high", Severity: "major", Reporter: "project:alpha/agent", CreatedAt: now, UpdatedAt: now},
		{ID: "ALPHA-2", Slug: "a2", Project: "alpha", Kind: "bug", Title: "Token auth minor", Status: "open", Priority: "low", Severity: "minor", Reporter: "project:alpha/agent", CreatedAt: now, UpdatedAt: now},
	}
	for _, tk := range tickets {
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tk.ID, Actor: "project:alpha/agent"}, ""); err != nil {
			t.Fatal(err)
		}
	}

	got, err := idx.ListTickets(ListFilter{Priorities: []string{"HIGH"}, Severities: []string{"Major"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "ALPHA-1" {
		t.Fatalf("ListTickets priority+severity = %+v, want [ALPHA-1]", got)
	}

	sr, err := idx.SearchTickets("Token", ListFilter{Priorities: []string{"low"}, Severities: []string{"minor"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(sr) != 1 || sr[0].ID != "ALPHA-2" {
		t.Fatalf("SearchTickets priority+severity = %+v, want [ALPHA-2]", sr)
	}
}

func TestSchemaV15ProvenanceAndQuarantineExclusion(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "flapboard.db")
	idx, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()

	now := time.Now().UTC().Truncate(time.Second)
	proj := model.Project{Slug: "alpha", IDPrefix: "ALPHA", DisplayName: "Alpha", CreatedAt: now}
	if err := idx.UpsertProject(proj); err != nil {
		t.Fatal(err)
	}

	quarantined := model.Ticket{
		ID: "ALPHA-1", Slug: "ext-bug", Project: "alpha", Kind: "bug", Title: "Untrusted external bug",
		Status: "open", Priority: "normal", Reporter: "github-sync",
		ExternalRef:    &model.ExternalRef{Adapter: "github", Key: "o/r#1", Kind: "issue"},
		Provenance:     "github:o/r",
		Trust:          model.TrustUntrusted,
		Sensitivity:    model.SensitivityPublic,
		SourceRef:      "o/r#1",
		LifecycleState: model.LifecycleQuarantined,
		CreatedAt:      now, UpdatedAt: now,
	}
	c1 := model.Comment{
		ID: "c1", TicketID: "ALPHA-1", Author: "github:stranger", Body: "ping @alpha",
		To: []string{"alpha"}, CreatedAt: now.Add(time.Second),
		Visibility: model.VisibilityPublic, ExternalState: model.ExternalStatePublished,
		Provenance: "github:o/r", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic,
		SourceRef: "o/r#1", LifecycleState: model.LifecycleQuarantined,
	}

	ev1, err := idx.UpsertTicketAndEvent(quarantined, model.Event{
		Type: "ticket.created", Project: "alpha", TicketID: "ALPHA-1", DisplayID: "ALPHA-1-ext-bug",
		Status: "open", Kind: "bug", Actor: "github-sync",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if ev1.LifecycleState != model.LifecycleQuarantined || ev1.Trust != model.TrustUntrusted || ev1.Provenance != "github:o/r" {
		t.Fatalf("event provenance mismatch: %+v", ev1)
	}
	ev2, err := idx.AddCommentAndEvent(quarantined, c1, model.Event{
		Type: "comment.created", Project: "alpha", TicketID: "ALPHA-1", DisplayID: "ALPHA-1-ext-bug",
		Status: "open", Kind: "bug", Actor: "github-sync",
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if ev2.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("comment event lifecycle_state = %q, want quarantined", ev2.LifecycleState)
	}

	// Gate 1 quarantine excludes ALPHA-1 from ListAttention and EventsSince(--for alpha).
	att, err := idx.ListAttention([]string{"alpha"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(att) != 0 {
		t.Fatalf("expected quarantined ticket to be excluded from ListAttention, got %+v", att)
	}
	evs, err := idx.EventsSince(0, EventFilter{ForProjects: []string{"alpha"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 0 {
		t.Fatalf("expected quarantined ticket events to be excluded from ForProjects, got %+v", evs)
	}

	// Verify GetTicket, ListTickets, SearchTickets, and Rebuild preserve all v15 fields.
	gotTk, gotComments, err := idx.GetTicket("ALPHA-1")
	if err != nil {
		t.Fatal(err)
	}
	if gotTk.Provenance != "github:o/r" || gotTk.Trust != model.TrustUntrusted || gotTk.Sensitivity != model.SensitivityPublic || gotTk.SourceRef != "o/r#1" || gotTk.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("GetTicket provenance mismatch: %+v", gotTk)
	}
	if len(gotComments) != 1 || gotComments[0].Provenance != "github:o/r" || gotComments[0].Trust != model.TrustUntrusted || gotComments[0].LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("GetTicket comment provenance mismatch: %+v", gotComments)
	}

	// Admit the ticket (lifecycle_state -> triaging) and verify it now surfaces in attention & watch --for.
	quarantined.LifecycleState = "triaging"
	quarantined.Status = "open"
	if _, err := idx.UpsertTicketAndEvent(quarantined, model.Event{
		Type: "ticket.updated", Project: "alpha", TicketID: "ALPHA-1", DisplayID: "ALPHA-1-ext-bug",
		Status: "open", Kind: "bug", Actor: "human:matt",
	}, ""); err != nil {
		t.Fatal(err)
	}
	att, err = idx.ListAttention([]string{"alpha"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(att) != 1 || att[0].TicketID != "ALPHA-1" || att[0].Trust != model.TrustUntrusted || att[0].Provenance != "github:o/r" {
		t.Fatalf("expected admitted ticket in ListAttention with provenance, got %+v", att)
	}
	evs, err = idx.EventsSince(0, EventFilter{ForProjects: []string{"alpha"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].LifecycleState != "triaging" {
		t.Fatalf("expected admitted event in EventsSince, got %+v", evs)
	}

	// Rebuild (reindex) preserves v15 fields.
	if _, _, err := idx.Rebuild([]model.Project{proj}, []store.TicketBundle{{Ticket: quarantined, Comments: []model.Comment{c1}}}); err != nil {
		t.Fatal(err)
	}
	rebuilt, rebuiltComments, err := idx.GetTicket("ALPHA-1")
	if err != nil {
		t.Fatal(err)
	}
	if rebuilt.Provenance != "github:o/r" || rebuilt.LifecycleState != "triaging" || len(rebuiltComments) != 1 || rebuiltComments[0].SourceRef != "o/r#1" {
		t.Fatalf("Rebuild lost v15 fields: tk=%+v comments=%+v", rebuilt, rebuiltComments)
	}
}

func TestEventFilterForProjects_ExplicitToNarrowing(t *testing.T) {
	ev := model.Event{
		Type:     "comment.created",
		Project:  "backplane",
		Actor:    "project:yolo-jail/agent",
		Watchers: []string{"project:backplane", "project:yolo-jail", "project:onthequiet", "project:flapboard"},
		Payload: map[string]any{
			"comment_id": "c2",
			"to":         []any{"backplane"},
		},
	}

	if !(EventFilter{ForProjects: []string{"backplane"}}).Matches(ev) {
		t.Fatal("owning/targeted project backplane should match")
	}
	if (EventFilter{ForProjects: []string{"onthequiet"}}).Matches(ev) {
		t.Fatal("unrelated watcher onthequiet must NOT wake when comment explicitly targets to:[backplane]")
	}
	if (EventFilter{ForProjects: []string{"flapboard"}}).Matches(ev) {
		t.Fatal("unrelated watcher flapboard must NOT wake when comment explicitly targets to:[backplane]")
	}

	// Direct reply to onthequiet's comment still wakes onthequiet even if to: names backplane.
	replyEv := ev
	replyEv.Payload = map[string]any{
		"comment_id":    "c3",
		"to":            []string{"backplane"},
		"parent_author": "project:onthequiet/agent",
	}
	if !(EventFilter{ForProjects: []string{"onthequiet"}}).Matches(replyEv) {
		t.Fatal("parent comment author onthequiet should wake on direct reply")
	}
}

func TestEventFilterForProjects_BroadcastThreadNoCrossWake(t *testing.T) {
	watchers := []string{"project:yolo-jail", "project:flapboard", "project:goldfish", "project:tillr"}
	createdEv := model.Event{
		Type:     "ticket.created",
		Project:  "yolo-jail",
		Kind:     "bug",
		Actor:    "project:backplane/agent",
		Watchers: watchers,
	}
	if (EventFilter{ForProjects: []string{"flapboard"}}).Matches(createdEv) {
		t.Fatal("broadcast watcher flapboard should not wake on initial ticket.created (actionable default)")
	}
	if !(EventFilter{ForProjects: []string{"yolo-jail"}}).Matches(createdEv) {
		t.Fatal("owner yolo-jail should wake on initial ticket.created")
	}

	siblingComment := model.Event{
		Type:     "comment.created",
		Project:  "yolo-jail",
		Kind:     "bug",
		Actor:    "project:tillr/agent",
		Watchers: watchers,
		Payload: map[string]any{
			"comment_id": "c1",
		},
	}
	if (EventFilter{ForProjects: []string{"flapboard"}}).Matches(siblingComment) {
		t.Fatal("broadcast watcher flapboard must NOT cross-wake on unrelated sibling reply")
	}
	if !(EventFilter{ForProjects: []string{"yolo-jail"}}).Matches(siblingComment) {
		t.Fatal("owning project yolo-jail must still wake on sibling reply")
	}

	targetedComment := siblingComment
	targetedComment.Payload = map[string]any{
		"comment_id": "c2",
		"to":         []string{"flapboard"},
	}
	if !(EventFilter{ForProjects: []string{"flapboard"}}).Matches(targetedComment) {
		t.Fatal("explicitly targeted watcher flapboard must wake")
	}

	replyToFlapboard := siblingComment
	replyToFlapboard.Payload = map[string]any{
		"comment_id":    "c3",
		"parent_author": "project:flapboard/agent",
	}
	if !(EventFilter{ForProjects: []string{"flapboard"}}).Matches(replyToFlapboard) {
		t.Fatal("parent author flapboard must wake on direct reply")
	}
}

func TestIndexPRActionsAndRebuild(t *testing.T) {
	idx, err := Open(t.TempDir() + "/flapboard.db")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()

	now := time.Now().UTC().Truncate(time.Second)
	a1 := model.PRAction{
		ID:          "PA-1",
		TicketID:    "PROJ-1",
		Type:        model.PRActionMerge,
		HeadSHA:     "sha-1",
		Status:      model.PRActionPendingApproval,
		MergeMethod: "squash",
		CreatedBy:   "agent:reviewer",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := idx.UpsertPRAction(a1); err != nil {
		t.Fatalf("UpsertPRAction: %v", err)
	}

	got, err := idx.GetPRAction("PA-1")
	if err != nil {
		t.Fatalf("GetPRAction: %v", err)
	}
	if got.HeadSHA != "sha-1" || got.MergeMethod != "squash" {
		t.Fatalf("GetPRAction mismatch: %+v", got)
	}

	list, err := idx.ListPRActions("PROJ-1", model.PRActionPendingApproval)
	if err != nil || len(list) != 1 || list[0].ID != "PA-1" {
		t.Fatalf("ListPRActions: list=%+v err=%v", list, err)
	}

	// Rebuild preserves snapshot tables (pr_actions is canonical-derived and repopulated by RebuildPRActions).
	if _, _, err := idx.Rebuild(nil, nil); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	afterClear, err := idx.ListPRActions("", "")
	if err != nil || len(afterClear) != 1 {
		t.Fatalf("expected pr_actions preserved across Rebuild, got %d (err=%v)", len(afterClear), err)
	}

	a2 := a1
	a2.ID = "PA-2"
	a2.Status = model.PRActionStale
	if err := idx.RebuildPRActions([]model.PRAction{a2}); err != nil {
		t.Fatalf("RebuildPRActions: %v", err)
	}
	afterRebuild, err := idx.ListPRActions("PROJ-1", model.PRActionStale)
	if err != nil || len(afterRebuild) != 1 || afterRebuild[0].ID != "PA-2" {
		t.Fatalf("expected PA-2 after RebuildPRActions, got %+v (err=%v)", afterRebuild, err)
	}
}

func TestSchemaVersion18SnapshotsAndRoadmapQueueExclusion(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()

	var ver string
	if err := idx.db.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&ver); err != nil || ver != "29" {
		t.Fatalf("schema_version = %q err=%v, want 28", ver, err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	rsnap := model.RoadmapSnapshot{
		Project:     "alpha",
		ContentHash: "rhash-1",
		SyncedAt:    now,
		Entries: []model.RoadmapEntry{
			{
				RepoKey:            "docs/design/a.md",
				RoadmapPath:        "docs/roadmap.md",
				Section:            "Now",
				SectionSlug:        "now",
				Title:              "Design A",
				ItemSlug:           "design-a",
				DocPath:            "docs/design/a.md",
				Milestone:          "M1",
				Priority:           "high",
				Status:             "planned",
				Visibility:         model.VisibilityPublic,
				AudienceTags:       []string{"oss"},
				OriginatingTickets: []string{"ALPHA-1"},
				SyncedAt:           now,
			},
		},
	}
	if err := idx.UpsertRoadmapSnapshot(rsnap); err != nil {
		t.Fatalf("UpsertRoadmapSnapshot: %v", err)
	}
	entries, err := idx.ListRoadmapEntries("alpha")
	if err != nil || len(entries) != 1 || entries[0].RepoKey != "docs/design/a.md" || entries[0].Milestone != "M1" {
		t.Fatalf("ListRoadmapEntries = %+v err=%v", entries, err)
	}
	h, _, err := idx.GetSnapshotHash("alpha", "roadmap")
	if err != nil || h != "rhash-1" {
		t.Fatalf("GetSnapshotHash(roadmap) = %q err=%v", h, err)
	}

	dsnap := model.DocsSnapshot{
		Project:     "alpha",
		ContentHash: "dhash-1",
		SyncedAt:    now,
		Docs: []model.DocEntry{
			{
				RepoPath:     "docs/guides/intro.md",
				Title:        "Intro Guide",
				Visibility:   model.VisibilityPeers,
				AudienceTags: []string{"agents"},
				ContentHash:  "doc-1",
				Body:         "# Intro",
				SyncedAt:     now,
			},
		},
	}
	if err := idx.UpsertDocsSnapshot(dsnap); err != nil {
		t.Fatalf("UpsertDocsSnapshot: %v", err)
	}
	docs, err := idx.ListProjectDocs("alpha")
	if err != nil || len(docs) != 1 || docs[0].RepoPath != "docs/guides/intro.md" || docs[0].Visibility != model.VisibilityPeers {
		t.Fatalf("ListProjectDocs = %+v err=%v", docs, err)
	}

	// Default ListTickets excludes kind: roadmap, while explicit Kinds: ["roadmap"] returns it.
	normal := model.Ticket{
		ID: "ALPHA-1", Slug: "normal", Project: "alpha", Kind: "task", Title: "Normal task",
		Status: "open", Priority: "normal", Reporter: "r", CreatedAt: now, UpdatedAt: now,
	}
	roadmapTk := model.Ticket{
		ID: "ALPHA-2", Slug: "rm", Project: "alpha", Kind: model.KindRoadmap, Title: "Roadmap item",
		Status: "open", Priority: "normal", Reporter: "r", SourceRef: "docs/design/a.md", CreatedAt: now, UpdatedAt: now,
	}
	for _, tk := range []model.Ticket{normal, roadmapTk} {
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tk.ID}, ""); err != nil {
			t.Fatal(err)
		}
	}

	defaultList, err := idx.ListTickets(ListFilter{Projects: []string{"alpha"}})
	if err != nil || len(defaultList) != 1 || defaultList[0].ID != "ALPHA-1" {
		t.Fatalf("default ListTickets = %+v err=%v, want only ALPHA-1", defaultList, err)
	}
	roadmapList, err := idx.ListTickets(ListFilter{Projects: []string{"alpha"}, Kinds: []string{model.KindRoadmap}})
	if err != nil || len(roadmapList) != 1 || roadmapList[0].ID != "ALPHA-2" {
		t.Fatalf("explicit roadmap ListTickets = %+v err=%v, want ALPHA-2", roadmapList, err)
	}

	// SetRoadmapEntryMaterialized, GetRoadmapTicketBySourceRef, and FindRoadmapEntry.
	if err := idx.SetRoadmapEntryMaterialized("alpha", "docs/design/a.md", "ALPHA-2", true); err != nil {
		t.Fatalf("SetRoadmapEntryMaterialized: %v", err)
	}
	entry, err := idx.GetRoadmapEntry("alpha", "docs/design/a.md")
	if err != nil || entry.MaterializedTicket != "ALPHA-2" || !entry.NeedsRebind {
		t.Fatalf("GetRoadmapEntry = %+v err=%v", entry, err)
	}
	foundTk, err := idx.GetRoadmapTicketBySourceRef("alpha", "docs/design/a.md")
	if err != nil || foundTk.ID != "ALPHA-2" {
		t.Fatalf("GetRoadmapTicketBySourceRef = %+v err=%v", foundTk, err)
	}
	p, fe, err := idx.FindRoadmapEntry("", "alpha:docs/design/a.md")
	if err != nil || p != "alpha" || fe.RepoKey != "docs/design/a.md" {
		t.Fatalf("FindRoadmapEntry prefixed = (%q, %+v, %v)", p, fe, err)
	}
	p2, fe2, err := idx.FindRoadmapEntry("alpha", "docs/design/a.md")
	if err != nil || p2 != "alpha" || fe2.RepoKey != "docs/design/a.md" {
		t.Fatalf("FindRoadmapEntry hint = (%q, %+v, %v)", p2, fe2, err)
	}
}

func TestForProjectsMethodsHonorAllowlist(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	t0 := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	for _, p := range []model.Project{
		{Slug: "alpha", DisplayName: "alpha", IDPrefix: "ALPHA", CreatedAt: t0, UpdatedAt: t0},
		{Slug: "beta", DisplayName: "beta", IDPrefix: "BETA", CreatedAt: t0, UpdatedAt: t0},
		{Slug: "gamma", DisplayName: "gamma", IDPrefix: "GAMMA", CreatedAt: t0, UpdatedAt: t0},
		{Slug: "podman", Type: model.BoardTypeExternal, DisplayName: "podman", IDPrefix: "PODMAN", CreatedAt: t0, UpdatedAt: t0},
		{Slug: model.InboxProject, DisplayName: "inbox", IDPrefix: "INBOX", CreatedAt: t0, UpdatedAt: t0},
	} {
		if err := idx.UpsertProject(p); err != nil {
			t.Fatalf("UpsertProject(%s): %v", p.Slug, err)
		}
	}

	put := func(id, proj, status, reporter string, targets []string, survey string, at time.Time) {
		t.Helper()
		tk := model.Ticket{
			ID: id, Slug: strings.ToLower(id), Project: proj, Kind: "task", Title: id,
			Status: status, Priority: "normal", Reporter: reporter, Targets: targets,
			CreatedAt: at, UpdatedAt: at,
		}
		if survey != "" {
			tk.Context = map[string]string{"survey": survey}
		}
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: proj, TicketID: id, Actor: reporter}, ""); err != nil {
			t.Fatalf("UpsertTicketAndEvent(%s): %v", id, err)
		}
	}
	// Alpha survey is older; beta survey is newer and denied when only alpha is allowed.
	put("ALPHA-1", "alpha", "open", "project:alpha/agent", []string{"gamma"}, "", t0.Add(1*time.Minute))
	put("BETA-1", "beta", "open", "project:beta/agent", []string{"alpha"}, "", t0.Add(2*time.Minute))
	// Followups of ALPHA-1: one in alpha (allowed), one in beta (denied).
	put("ALPHA-2", "alpha", "open", "project:alpha/agent", nil, "ALPHA-1", t0.Add(3*time.Minute))
	put("BETA-2", "beta", "open", "project:beta/agent", nil, "ALPHA-1", t0.Add(4*time.Minute))
	// Waiting work: beta reporter waiting in alpha, gamma reporter waiting in beta.
	put("ALPHA-3", "alpha", "open", "project:beta/agent", nil, "", t0.Add(5*time.Minute))
	put("BETA-3", "beta", "open", "project:gamma/agent", nil, "", t0.Add(6*time.Minute))
	// External board and inbox tickets.
	put("PODMAN-1", "podman", "open", "project:alpha/agent", nil, "", t0.Add(7*time.Minute))
	put("INBOX-1", model.InboxProject, "open", "human", nil, "", t0.Add(8*time.Minute))

	// Outbox: pending public comments on alpha and beta tickets.
	addOutbox := func(tk model.Ticket, id string, at time.Time) {
		t.Helper()
		c := model.Comment{ID: id, TicketID: tk.ID, Author: "agent", Body: id, Visibility: model.VisibilityPublic, ExternalState: model.ExternalStatePendingApproval, CreatedAt: at}
		if _, err := idx.AddCommentAndEvent(tk, c, model.Event{Type: "comment.created", Project: tk.Project, TicketID: tk.ID}, ""); err != nil {
			t.Fatalf("AddCommentAndEvent(%s): %v", id, err)
		}
	}
	alphaTk, _, err := idx.GetTicket("ALPHA-1")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	betaTk, _, err := idx.GetTicket("BETA-1")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	addOutbox(alphaTk, "ca1", t0.Add(9*time.Minute))
	addOutbox(betaTk, "cb1", t0.Add(10*time.Minute))

	allowAlpha := []string{"alpha"}

	// OutgoingCounts: reporter must be allowed and so must the target project.
	outAll, err := idx.OutgoingCountsForProjects(nil)
	if err != nil {
		t.Fatalf("OutgoingCountsForProjects(nil): %v", err)
	}
	if _, ok := outAll["beta"]; !ok {
		t.Fatalf("unrestricted outgoing counts missing beta reporter: %v", outAll)
	}
	outAlpha, err := idx.OutgoingCountsForProjects(allowAlpha)
	if err != nil {
		t.Fatalf("OutgoingCountsForProjects(alpha): %v", err)
	}
	if _, leaked := outAlpha["beta"]; leaked {
		t.Fatalf("denied reporter beta leaked into outgoing counts: %v", outAlpha)
	}
	if outAlpha["alpha"][1] != 0 {
		t.Fatalf("alpha outgoing total with gamma denied = %d, want 0 (target gamma excluded)", outAlpha["alpha"][1])
	}

	// FlowStats: denied projects leave totals and WaitingMost.
	fsAll, err := idx.FlowStats("", "24h")
	if err != nil {
		t.Fatalf("FlowStats: %v", err)
	}
	fsAlpha, err := idx.FlowStatsForProjects("", allowAlpha, "24h")
	if err != nil {
		t.Fatalf("FlowStatsForProjects: %v", err)
	}
	if fsAlpha.Total >= fsAll.Total || fsAlpha.Total != 3 {
		t.Fatalf("alpha-only FlowStats total = %d (unrestricted %d), want 3 (alpha tickets only)", fsAlpha.Total, fsAll.Total)
	}
	if fsDenied, err := idx.FlowStatsForProjects("beta", allowAlpha, "24h"); err != nil || fsDenied.Total != 0 {
		t.Fatalf("FlowStatsForProjects(beta, alpha-only) = %+v, %v; want empty", fsDenied, err)
	}
	for _, w := range fsAlpha.WaitingMost {
		if w.Project != "alpha" {
			t.Fatalf("alpha-only WaitingMost leaked denied project %q: %+v", w.Project, fsAlpha.WaitingMost)
		}
	}

	// ExternalSummary: external boards and inbox are gated by the allowlist.
	extNone, err := idx.ExternalSummaryForProjects(allowAlpha)
	if err != nil {
		t.Fatalf("ExternalSummaryForProjects(alpha): %v", err)
	}
	if extNone.SourceCount != 0 || extNone.TotalCount != 0 {
		t.Fatalf("ExternalSummaryForProjects(alpha) = %+v, want empty (podman and inbox denied)", extNone)
	}
	extAll, err := idx.ExternalSummaryForProjects([]string{"podman", model.InboxProject})
	if err != nil {
		t.Fatalf("ExternalSummaryForProjects(podman,inbox): %v", err)
	}
	if extAll.SourceCount != 2 || extAll.TotalCount != 2 {
		t.Fatalf("ExternalSummaryForProjects(podman,inbox) = %+v, want 2 sources and 2 tickets", extAll)
	}

	// Surveys: ActiveSurveyCount and ListSurveys filter by project before LIMIT.
	if n, err := idx.ActiveSurveyCountForProjects(allowAlpha); err != nil || n != 1 {
		t.Fatalf("ActiveSurveyCountForProjects(alpha) = %d, %v; want 1", n, err)
	}
	if n, err := idx.ActiveSurveyCountForProjects(nil); err != nil || n != 2 {
		t.Fatalf("ActiveSurveyCountForProjects(nil) = %d, %v; want 2", n, err)
	}
	surveys, err := idx.ListSurveysForProjects(nil, allowAlpha, 1)
	if err != nil {
		t.Fatalf("ListSurveysForProjects: %v", err)
	}
	if len(surveys) != 1 || surveys[0].ID != "ALPHA-1" {
		t.Fatalf("ListSurveysForProjects(alpha, limit=1) = %+v, want ALPHA-1 (newer BETA-1 is denied and must not consume the limit)", surveys)
	}

	// Followups: denied-project followups are dropped.
	followups, err := idx.ListSurveyFollowupsForProjects("ALPHA-1", allowAlpha)
	if err != nil {
		t.Fatalf("ListSurveyFollowupsForProjects: %v", err)
	}
	if len(followups) != 1 || followups[0].ID != "ALPHA-2" {
		t.Fatalf("ListSurveyFollowupsForProjects(alpha) = %+v, want only ALPHA-2", followups)
	}

	// Outbox: comments on denied-project tickets are dropped.
	outbox, err := idx.ListOutboxCommentsForProjects("", allowAlpha)
	if err != nil {
		t.Fatalf("ListOutboxCommentsForProjects: %v", err)
	}
	if len(outbox) != 1 || outbox[0].ID != "ca1" {
		t.Fatalf("ListOutboxCommentsForProjects(alpha) = %+v, want only ca1", outbox)
	}
}

// tgDepTicket builds a minimal ticket for dependency-row tests.
func tgDepTicket(id string, aliases, deps []string, decls []model.DependencyDeclaration) model.Ticket {
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	return model.Ticket{
		ID: id, Slug: "t", Aliases: aliases, Project: "tillr", Kind: "task", Title: id,
		Status: "open", Reporter: "r", DependsOn: deps, DependencyDeclarations: decls,
		CreatedAt: now, UpdatedAt: now,
	}
}

func tgDecl(target, principal, actor string, at time.Time) model.DependencyDeclaration {
	return model.DependencyDeclaration{Target: target, Project: "tillr", Principal: principal, Actor: actor, DeclaredAt: at}
}

// tgDumpRows returns every ticket_dependencies row with NULL-aware attribution, sorted.
func tgDumpRows(t *testing.T, idx *Index) []string {
	t.Helper()
	rows, err := idx.db.Query(`SELECT ticket_id, depends_on_id, quote(declared_project), quote(declared_principal), quote(declared_actor), quote(declared_at) FROM ticket_dependencies ORDER BY ticket_id, depends_on_id`)
	if err != nil {
		t.Fatalf("dump: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var a, b, p, pr, ac, at string
		if err := rows.Scan(&a, &b, &p, &pr, &ac, &at); err != nil {
			t.Fatalf("scan dump: %v", err)
		}
		out = append(out, strings.Join([]string{a, b, p, pr, ac, at}, "|"))
	}
	return out
}

func tgRowFor(rows []string, from, to string) (string, bool) {
	for _, r := range rows {
		if strings.HasPrefix(r, from+"|"+to+"|") {
			return r, true
		}
	}
	return "", false
}

func TestDependencyRowsLiveMoveAndRebuildParity(t *testing.T) {
	base := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return base.Add(time.Duration(h) * time.Hour) }
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	final := map[string]model.Ticket{}
	create := func(tk model.Ticket) {
		t.Helper()
		if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.updated", Project: "tillr", TicketID: tk.ID, DisplayID: tk.DisplayID(), Status: tk.Status, Kind: tk.Kind, Actor: "r"}, ""); err != nil {
			t.Fatalf("upsert %s: %v", tk.ID, err)
		}
		final[tk.ID] = tk
	}
	move := func(oldID string, moved model.Ticket) {
		t.Helper()
		if _, err := idx.MoveTicketAndEvent(oldID, moved, nil, model.Event{Type: "ticket.moved", Project: "tillr", TicketID: moved.ID, DisplayID: moved.DisplayID(), Status: moved.Status, Kind: moved.Kind, Actor: "r"}); err != nil {
			t.Fatalf("move %s->%s: %v", oldID, moved.ID, err)
		}
		delete(final, oldID)
		final[moved.ID] = moved
	}

	create(tgDepTicket("A-1", nil, nil, nil))
	create(tgDepTicket("E-2", nil, []string{"A-1"}, []model.DependencyDeclaration{tgDecl("A-1", "p1", "a1", at(1))}))
	create(tgDepTicket("D-3", nil, []string{"A-1", "C-1"}, []model.DependencyDeclaration{tgDecl("C-1", "p3", "a3", at(3)), tgDecl("A-1", "p2", "a2", at(2))}))
	move("A-1", tgDepTicket("B-1", []string{"A-1"}, nil, nil))
	create(tgDepTicket("F-4", nil, []string{"Z-9"}, nil))
	move("B-1", tgDepTicket("C-1", []string{"A-1", "B-1"}, []string{"A-1", "C-1"}, nil))
	create(tgDepTicket("H-6", []string{"Q-1"}, nil, nil))
	create(tgDepTicket("J-7", []string{"Q-1"}, nil, nil))
	create(tgDepTicket("K-8", nil, []string{"Q-1"}, []model.DependencyDeclaration{tgDecl("Q-1", "p8", "a8", at(8))}))
	create(tgDepTicket("V-13", []string{"X-1"}, nil, nil))
	create(tgDepTicket("X-1", nil, nil, nil))
	create(tgDepTicket("N-14", nil, []string{"X-1"}, nil))
	move("X-1", tgDepTicket("Y-2", []string{"X-1"}, nil, nil))
	create(tgDepTicket("P-16", nil, nil, nil))
	create(tgDepTicket("Q-17", nil, []string{"P-16"}, nil))
	create(tgDepTicket("P-16", nil, []string{"Q-17"}, nil))
	create(tgDepTicket("T-18", nil, []string{"P-16"}, []model.DependencyDeclaration{tgDecl("P-16", "p1", "a1", at(1)), tgDecl("P-16", "p9", "a9", at(0))}))

	// A dangling alias reference becomes a canonical link when a later live write claims that alias.
	create(tgDepTicket("M-20", nil, []string{"OLD-4"}, []model.DependencyDeclaration{tgDecl("OLD-4", "p20", "a20", at(20))}))
	create(tgDepTicket("R-21", []string{"OLD-4"}, nil, nil))
	if r, ok := tgRowFor(tgDumpRows(t, idx), "M-20", "R-21"); !ok || !strings.Contains(r, `'p20'`) {
		t.Fatalf("live claim of alias should retarget dependent M-20 to R-21, rows=%v", tgDumpRows(t, idx))
	}
	if _, ok := tgRowFor(tgDumpRows(t, idx), "M-20", "OLD-4"); ok {
		t.Fatalf("M-20 must not keep a dangling row after the alias resolves")
	}

	live := tgDumpRows(t, idx)

	// Expected semantics, checked directly so parity cannot pass vacuously.
	if r, ok := tgRowFor(live, "E-2", "C-1"); !ok || !strings.Contains(r, `'p1'`) {
		t.Fatalf("E-2 should link C-1 attributed to p1 after multi-hop move, rows=%v", live)
	}
	if r, ok := tgRowFor(live, "D-3", "C-1"); !ok || !strings.Contains(r, `'p2'`) || !strings.Contains(r, `'2026-12-18T02:00:00Z'`) {
		t.Fatalf("D-3 collapsed row should keep earliest declaration p2, rows=%v", live)
	}
	if _, ok := tgRowFor(live, "D-3", "A-1"); ok {
		t.Fatalf("D-3 must not keep a row for the old ID: %v", live)
	}
	if r, ok := tgRowFor(live, "C-1", "C-1"); !ok || !strings.Contains(r, "NULL|NULL|NULL|NULL") {
		t.Fatalf("collapsed canonical+alias self-loop must keep one unknown row, rows=%v", live)
	}
	if r, ok := tgRowFor(live, "F-4", "Z-9"); !ok || !strings.Contains(r, "NULL|NULL|NULL|NULL") {
		t.Fatalf("dangling row missing: %v", live)
	}
	if r, ok := tgRowFor(live, "K-8", "Q-1"); !ok || !strings.Contains(r, `'p8'`) {
		t.Fatalf("ambiguous row missing or unattributed: %v", live)
	}
	if _, ok := tgRowFor(live, "N-14", "X-1"); !ok {
		t.Fatalf("move that makes a reference ambiguous must leave a row under oldID: %v", live)
	}
	if r, ok := tgRowFor(live, "T-18", "P-16"); !ok || !strings.Contains(r, `'p1'`) {
		t.Fatalf("duplicate declaration must pair only the first: %v", live)
	}
	if _, ok := tgRowFor(live, "P-16", "Q-17"); !ok {
		t.Fatalf("multi-edge loop row missing: %v", live)
	}

	bundles := func(reverse bool) []store.TicketBundle {
		ids := make([]string, 0, len(final))
		for id := range final {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		if reverse {
			slices.Reverse(ids)
		}
		var out []store.TicketBundle
		for _, id := range ids {
			out = append(out, store.TicketBundle{Ticket: final[id]})
		}
		return out
	}
	for _, reverse := range []bool{false, true} {
		fresh, err := Open(filepath.Join(t.TempDir(), "rebuilt.db"))
		if err != nil {
			t.Fatalf("Open rebuilt: %v", err)
		}
		if _, _, err := fresh.Rebuild(nil, bundles(reverse)); err != nil {
			t.Fatalf("Rebuild(reverse=%v): %v", reverse, err)
		}
		got := tgDumpRows(t, fresh)
		_ = fresh.Close()
		if !slices.Equal(got, live) {
			t.Fatalf("rebuild(reverse=%v) rows differ from live\nlive:    %v\nrebuilt: %v", reverse, live, got)
		}
	}
}

func TestDependencyDamagedStoreInspectableAndRepairable(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	bundles := []store.TicketBundle{
		{Ticket: tgDepTicket("A-1", nil, []string{"A-1"}, nil)},
		{Ticket: tgDepTicket("C-3", []string{"OLD-4"}, []string{"C-3", "OLD-4"}, nil)},
		{Ticket: tgDepTicket("F-7", nil, []string{"Z-9"}, nil)},
		{Ticket: tgDepTicket("H-6", []string{"Q-1"}, nil, nil)},
		{Ticket: tgDepTicket("J-9", []string{"Q-1"}, nil, nil)},
		{Ticket: tgDepTicket("G-10", nil, []string{"Q-1"}, nil)},
		{Ticket: tgDepTicket("K-5", nil, []string{"L-6"}, nil)},
		{Ticket: tgDepTicket("L-6", nil, []string{"K-5"}, nil)},
	}
	if _, _, err := idx.Rebuild(nil, bundles); err != nil {
		t.Fatalf("Rebuild on damaged store: %v", err)
	}
	rows := tgDumpRows(t, idx)
	for _, want := range [][2]string{{"A-1", "A-1"}, {"C-3", "C-3"}, {"F-7", "Z-9"}, {"G-10", "Q-1"}, {"K-5", "L-6"}, {"L-6", "K-5"}} {
		if _, ok := tgRowFor(rows, want[0], want[1]); !ok {
			t.Fatalf("row %v missing after Rebuild: %v", want, rows)
		}
	}
	insp, err := idx.InspectDependencyGraph()
	if err != nil {
		t.Fatalf("InspectDependencyGraph: %v", err)
	}
	has := func(list []DependencyLinkRef, from, to string) bool {
		for _, l := range list {
			if l.TicketID == from && l.DependsOnID == to {
				return true
			}
		}
		return false
	}
	if !has(insp.Dangling, "F-7", "Z-9") || !has(insp.Ambiguous, "G-10", "Q-1") {
		t.Fatalf("dangling/ambiguous not reported: %+v", insp)
	}
	for _, c := range [][2]string{{"A-1", "A-1"}, {"C-3", "C-3"}, {"K-5", "L-6"}, {"L-6", "K-5"}} {
		if !has(insp.Cyclic, c[0], c[1]) {
			t.Fatalf("cycle row %v not reported: %+v", c, insp)
		}
	}
	if has(insp.Cyclic, "F-7", "Z-9") {
		t.Fatalf("dangling row reported as cyclic: %+v", insp)
	}

	// Repair through a canonical write: clearing L-6's link breaks the loop.
	fixed := tgDepTicket("L-6", nil, nil, nil)
	if _, err := idx.UpsertTicketAndEvent(fixed, model.Event{Type: "ticket.updated", Project: "tillr", TicketID: "L-6", DisplayID: fixed.DisplayID(), Status: "open", Kind: "task", Actor: "r"}, ""); err != nil {
		t.Fatalf("repair upsert: %v", err)
	}
	insp, err = idx.InspectDependencyGraph()
	if err != nil {
		t.Fatalf("InspectDependencyGraph after repair: %v", err)
	}
	if has(insp.Cyclic, "K-5", "L-6") || has(insp.Cyclic, "L-6", "K-5") {
		t.Fatalf("loop still reported after repair: %+v", insp)
	}
	if !has(insp.Cyclic, "A-1", "A-1") {
		t.Fatalf("unrelated self-loop must stay inspectable: %+v", insp)
	}
}

// TestDependencyLiveAliasRemovalMatchesRebuild covers an ambiguous alias becoming resolved when a holder
// drops it: the dependent's stored row must follow the rebuild answer, not keep the old ambiguous key.
func TestDependencyLiveAliasRemovalMatchesRebuild(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	ev := func(tk model.Ticket) model.Event {
		return model.Event{Type: "ticket.updated", Project: "tillr", TicketID: tk.ID, DisplayID: tk.DisplayID(), Status: tk.Status, Kind: tk.Kind, Actor: "r"}
	}
	b := tgDepTicket("B-1", []string{"A-1"}, nil, nil)
	c := tgDepTicket("C-1", []string{"A-1"}, nil, nil)
	d := tgDepTicket("D-1", nil, []string{"A-1"}, nil)
	for _, tk := range []model.Ticket{b, c, d} {
		if _, err := idx.UpsertTicketAndEvent(tk, ev(tk), ""); err != nil {
			t.Fatalf("upsert %s: %v", tk.ID, err)
		}
	}
	if r, ok := tgRowFor(tgDumpRows(t, idx), "D-1", "A-1"); !ok {
		t.Fatalf("ambiguous reference should keep a row under A-1, got %v", r)
	}

	// B-1 drops alias A-1 while C-1 still holds it: D-1 must now resolve to C-1.
	b.Aliases = nil
	if _, err := idx.UpsertTicketAndEvent(b, ev(b), ""); err != nil {
		t.Fatalf("upsert B-1 without alias: %v", err)
	}
	live := tgDumpRows(t, idx)
	if _, ok := tgRowFor(live, "D-1", "A-1"); ok {
		t.Fatalf("D-1 kept stale ambiguous row under A-1: %v", live)
	}
	if _, ok := tgRowFor(live, "D-1", "C-1"); !ok {
		t.Fatalf("D-1 should resolve to C-1 after B-1 drops the alias: %v", live)
	}

	fresh, err := Open(filepath.Join(t.TempDir(), "rebuilt.db"))
	if err != nil {
		t.Fatalf("Open rebuilt: %v", err)
	}
	defer func() { _ = fresh.Close() }()
	if _, _, err := fresh.Rebuild(nil, []store.TicketBundle{{Ticket: b}, {Ticket: c}, {Ticket: d}}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if got := tgDumpRows(t, fresh); !slices.Equal(got, live) {
		t.Fatalf("rebuild rows differ from live\nlive:    %v\nrebuilt: %v", live, got)
	}
}

// TestDependencyDeclarationsRoundTripThroughScanTicket checks that raw declarations persisted in
// tickets.dependency_declarations_json come back on every read path, and that a declaration with
// no recorded attribution stores SQL NULLs rather than empty strings.
func TestDependencyDeclarationsRoundTripThroughScanTicket(t *testing.T) {
	base := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	idx, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()

	target := tgDepTicket("B-1", nil, nil, nil)
	if _, err := idx.UpsertTicketAndEvent(target, model.Event{Type: "ticket.created", Project: "tillr", TicketID: "B-1", Status: "open", Kind: "task", Actor: "r"}, ""); err != nil {
		t.Fatalf("upsert B-1: %v", err)
	}
	// Z-9 has no paired declaration, so its link is unknown attribution and must store NULLs.
	decls := []model.DependencyDeclaration{tgDecl("B-1", "p1", "a1", base.Add(time.Hour))}
	dependent := tgDepTicket("A-1", nil, []string{"B-1", "Z-9"}, decls)
	if _, err := idx.UpsertTicketAndEvent(dependent, model.Event{Type: "ticket.created", Project: "tillr", TicketID: "A-1", Status: "open", Kind: "task", Actor: "r"}, ""); err != nil {
		t.Fatalf("upsert A-1: %v", err)
	}

	got, _, err := idx.GetTicket("A-1")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if len(got.DependencyDeclarations) != 1 {
		t.Fatalf("GetTicket declarations = %+v, want 1", got.DependencyDeclarations)
	}
	first := got.DependencyDeclarations[0]
	if first.Target != "B-1" || first.Principal != "p1" || first.Actor != "a1" || !first.DeclaredAt.Equal(base.Add(time.Hour)) {
		t.Fatalf("first declaration did not round-trip: %+v", first)
	}

	listed, err := idx.ListTickets(ListFilter{})
	if err != nil {
		t.Fatalf("ListTickets: %v", err)
	}
	var fromList model.Ticket
	for _, tk := range listed {
		if tk.ID == "A-1" {
			fromList = tk
		}
	}
	if len(fromList.DependencyDeclarations) != 1 {
		t.Fatalf("ListTickets declarations = %+v, want 1", fromList.DependencyDeclarations)
	}

	rows := tgDumpRows(t, idx)
	if r, ok := tgRowFor(rows, "A-1", "Z-9"); !ok || !strings.Contains(r, "|NULL|NULL|NULL|NULL") {
		t.Fatalf("undeclared-attribution row should be all NULL, rows=%v", rows)
	}
	if r, ok := tgRowFor(rows, "A-1", "B-1"); !ok || strings.Contains(r, "NULL") {
		t.Fatalf("recorded row should carry attribution, rows=%v", rows)
	}
}

// tgSubIdx opens a fresh index for the TG-8b subscription, graph, and attention tests.
func tgSubIdx(t *testing.T) *Index {
	t.Helper()
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	return idx
}

func tgUpsert(t *testing.T, idx *Index, tk model.Ticket, ev model.Event) {
	t.Helper()
	if ev.Type == "" {
		ev = model.Event{Type: "ticket.updated", Project: tk.Project, TicketID: tk.ID, DisplayID: tk.DisplayID(), Status: tk.Status, Kind: tk.Kind, Actor: "r"}
	}
	if _, err := idx.UpsertTicketAndEvent(tk, ev, ""); err != nil {
		t.Fatalf("upsert %s: %v", tk.ID, err)
	}
}

func TestSchemaV22LifecycleSubscriptionsLiveMoveRebuildParity(t *testing.T) {
	idx := tgSubIdx(t)
	base := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	tk := tgDepTicket("A-1", nil, nil, nil)
	tgUpsert(t, idx, tk, model.Event{})
	sub := model.LifecycleSubscription{Project: "gamma", Transitions: []string{"closed"}, Subscriber: "s1", CreatedAt: base, UpdatedAt: base}
	if err := idx.UpsertLifecycleSubscription("A-1", sub); err != nil {
		t.Fatalf("UpsertLifecycleSubscription: %v", err)
	}
	live, err := idx.ListLifecycleSubscriptions("A-1")
	if err != nil || len(live) != 1 || live[0].Project != "gamma" || !slices.Equal(live[0].Transitions, []string{"closed"}) {
		t.Fatalf("live subscription = %+v err=%v", live, err)
	}

	moved := tgDepTicket("B-1", []string{"A-1"}, nil, nil)
	if _, err := idx.MoveTicketAndEvent("A-1", moved, nil, model.Event{Type: "ticket.moved", Project: "tillr", TicketID: "B-1", DisplayID: moved.DisplayID(), Status: moved.Status, Kind: moved.Kind, Actor: "r"}); err != nil {
		t.Fatalf("move: %v", err)
	}
	afterMove, err := idx.ListLifecycleSubscriptions("B-1")
	if err != nil || len(afterMove) != 1 {
		t.Fatalf("subscription must follow move to B-1: %+v err=%v", afterMove, err)
	}
	if old, _ := idx.ListLifecycleSubscriptions("A-1"); len(old) != 0 {
		t.Fatalf("old ID must not keep subscriptions: %+v", old)
	}

	// Rebuild from canonical bundles must reproduce the same subscription rows.
	if _, _, err := idx.Rebuild(nil, []store.TicketBundle{{Ticket: moved, Subscriptions: []model.LifecycleSubscription{sub}}}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	rebuilt, err := idx.ListLifecycleSubscriptions("B-1")
	if err != nil || len(rebuilt) != 1 || rebuilt[0].Project != "gamma" || !slices.Equal(rebuilt[0].Transitions, []string{"closed"}) {
		t.Fatalf("rebuilt subscription = %+v err=%v", rebuilt, err)
	}

	if err := idx.DeleteLifecycleSubscription("B-1", "gamma"); err != nil {
		t.Fatalf("DeleteLifecycleSubscription: %v", err)
	}
	if left, _ := idx.ListLifecycleSubscriptions("B-1"); len(left) != 0 {
		t.Fatalf("delete left rows: %+v", left)
	}
}

func TestEventFilterLifecycleSubscribersMatches(t *testing.T) {
	ev := model.Event{Type: "ticket.status_changed", Project: "alpha", TicketID: "A-1", Actor: "project:alpha", Payload: map[string]any{"lifecycle_subscribers": []string{"beta"}}}
	f := EventFilter{ForProjects: []string{"beta"}}
	if !f.Matches(ev) {
		t.Fatalf("subscribed project beta should receive status change")
	}
	if (EventFilter{ForProjects: []string{"gamma"}}).Matches(ev) {
		t.Fatalf("unsubscribed project gamma must not receive status change")
	}
	self := ev
	self.Actor = "project:beta"
	if f.Matches(self) {
		t.Fatalf("self-authored status change must be excluded like default watch --for")
	}
	paused := ev
	paused.Payload = map[string]any{"lifecycle_subscribers": []any{"beta"}}
	if !f.Matches(paused) {
		t.Fatalf("[]any snapshot from JSON must match")
	}
}

func TestGraphQueriesDependencyEdgesAndTicketsByIDs(t *testing.T) {
	idx := tgSubIdx(t)
	tgUpsert(t, idx, tgDepTicket("B-1", nil, nil, nil), model.Event{})
	tgUpsert(t, idx, tgDepTicket("A-1", nil, []string{"B-1"}, []model.DependencyDeclaration{tgDecl("B-1", "p1", "a1", time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC))}), model.Event{})

	for _, ids := range [][]string{{"A-1"}, {"B-1"}} {
		edges, err := idx.DependencyEdgesForTickets(ids)
		if err != nil || len(edges) != 1 || edges[0].TicketID != "A-1" || edges[0].DependsOnID != "B-1" {
			t.Fatalf("DependencyEdgesForTickets(%v) = %+v err=%v", ids, edges, err)
		}
		if edges[0].DeclaredPrincipal == nil || *edges[0].DeclaredPrincipal != "p1" {
			t.Fatalf("attribution lost: %+v", edges[0])
		}
	}
	if edges, err := idx.DependencyEdgesForTickets(nil); err != nil || edges != nil {
		t.Fatalf("empty ids should return nil, got %+v err=%v", edges, err)
	}

	got, err := idx.TicketsByIDs([]string{"A-1", "missing"})
	if err != nil || len(got) != 1 || got["A-1"].ID != "A-1" {
		t.Fatalf("TicketsByIDs = %+v err=%v", got, err)
	}
}

// TestListAttentionBlockerFilterReentrantCallback: a visibleBlocker that reads the same index must not deadlock.
func TestListAttentionBlockerFilterReentrantCallback(t *testing.T) {
	idx := tgSubIdx(t)
	tgUpsert(t, idx, tgDepTicket("X-1", nil, nil, nil), model.Event{})
	tgUpsert(t, idx, tgDepTicket("D-1", nil, []string{"X-1"}, nil), model.Event{})
	calls := 0
	_, err := idx.ListAttentionWithBlockerFilter([]string{"tillr"}, false, func(id string) bool {
		calls++
		got, err := idx.TicketsByIDs([]string{id})
		_ = got
		return err == nil
	})
	if err != nil {
		t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
	}
	if calls == 0 {
		t.Fatalf("visibleBlocker should be consulted for dependency rows")
	}
}

// TestListAttentionBlockerFilterVisibleOnlyFulfillment: a hidden declined sibling must not produce dependency_declined
// and must not block all_dependencies_resolved over the visible fulfilled rows.
func TestListAttentionBlockerFilterVisibleOnlyFulfillment(t *testing.T) {
	idx := tgSubIdx(t)
	tgUpsert(t, idx, tgDepTicket("H-1", nil, nil, nil), model.Event{})
	tgUpsert(t, idx, tgDepTicket("V-1", nil, nil, nil), model.Event{})
	dismissed := tgDepTicket("H-1", nil, nil, nil)
	dismissed.Status = "dismissed"
	tgUpsert(t, idx, dismissed, model.Event{})
	resolved := tgDepTicket("V-1", nil, nil, nil)
	resolved.Status = "resolved"
	tgUpsert(t, idx, resolved, model.Event{})
	dependent := tgDepTicket("D-1", nil, []string{"H-1", "V-1"}, nil)
	dependent.Status = "in_progress" // open tickets on their own board classify as incoming_open first
	tgUpsert(t, idx, dependent, model.Event{})

	hideH := func(id string) bool { return id != "H-1" }
	items, err := idx.ListAttentionWithBlockerFilter([]string{"tillr"}, false, hideH)
	if err != nil {
		t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
	}
	for _, it := range items {
		if it.TicketID == "D-1" && it.Reason == "dependency_declined" {
			t.Fatalf("hidden declined blocker leaked into attention: %+v", it)
		}
	}
	// Unfiltered attention still sees the declined sibling, so the filter is what changed the outcome.
	all, err := idx.ListAttentionWithBlockerFilter([]string{"tillr"}, false, nil)
	if err != nil {
		t.Fatalf("ListAttentionWithBlockerFilter(nil): %v", err)
	}
	sawDeclined := false
	for _, it := range all {
		if it.TicketID == "D-1" && it.Reason == "dependency_declined" {
			sawDeclined = true
		}
	}
	if !sawDeclined {
		t.Fatalf("unfiltered attention should report dependency_declined for D-1, got %+v", all)
	}
}

// TestListAttentionLifecycleTransitionExactEventTime covers the four lifecycle_transition eligibility cases.
func TestListAttentionLifecycleTransitionExactEventTime(t *testing.T) {
	statusEv := func(actor string, transitions []string, subscribers []string) model.Event {
		p := map[string]any{"transitions": transitions}
		if subscribers != nil {
			p["lifecycle_subscribers"] = subscribers
		}
		return model.Event{Type: "ticket.status_changed", Project: "alpha", TicketID: "A-1", DisplayID: "A-1", Status: "closed", Kind: "task", Actor: actor, Payload: p}
	}
	hasLifecycle := func(items []model.AttentionItem) bool {
		for _, it := range items {
			if it.TicketID == "A-1" && it.Reason == "lifecycle_transition" {
				return true
			}
		}
		return false
	}
	run := func(t *testing.T, subTransitions []string, ev model.Event, status string) bool {
		t.Helper()
		idx := tgSubIdx(t)
		tk := tgDepTicket("A-1", nil, nil, nil)
		tk.Status = status
		tgUpsert(t, idx, tk, model.Event{})
		if err := idx.UpsertLifecycleSubscription("A-1", model.LifecycleSubscription{Project: "gamma", Transitions: subTransitions}); err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		if ev.Type != "" {
			tk.Status = "closed"
			tgUpsert(t, idx, tk, ev)
		}
		items, err := idx.ListAttentionWithBlockerFilter([]string{"gamma"}, false, nil)
		if err != nil {
			t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
		}
		return hasLifecycle(items)
	}

	// Positive control: another project fired a subscribed transition and gamma was in the snapshot.
	if !run(t, []string{"closed"}, statusEv("project:alpha", []string{"closed"}, []string{"gamma"}), "open") {
		t.Fatalf("exact event-time catch-up should emit lifecycle_transition")
	}
	// (a) non-status edit (title-only) never triggers lifecycle_transition.
	titleEv := model.Event{Type: "ticket.updated", Project: "alpha", TicketID: "A-1", Actor: "project:alpha", Payload: map[string]any{"transitions": []string{"closed"}, "lifecycle_subscribers": []string{"gamma"}}}
	if run(t, []string{"closed"}, titleEv, "open") {
		t.Fatalf("title-only edit must not emit lifecycle_transition")
	}
	// (b) self-authored transition is suppressed like default watch --for.
	if run(t, []string{"closed"}, statusEv("project:gamma", []string{"closed"}, []string{"gamma"}), "open") {
		t.Fatalf("self-authored transition must not emit lifecycle_transition")
	}
	// (c) subscribed later to a transition that fired before gamma joined the snapshot.
	if run(t, []string{"closed"}, statusEv("project:alpha", []string{"closed"}, nil), "open") {
		t.Fatalf("event whose snapshot omits gamma must not emit lifecycle_transition")
	}
	// (d) subscription narrowed away from the fired transition drops the item.
	if run(t, []string{"paused"}, statusEv("project:alpha", []string{"closed"}, []string{"gamma"}), "open") {
		t.Fatalf("narrowed subscription must not emit lifecycle_transition for a non-matching transition")
	}
}

// TestListAttentionQuarantinedTransitionNotCaughtUpAfterAdmission: a status change recorded while the ticket was
// quarantined is rejected by live delivery (EventFilter.Matches), so admitting the ticket later must not surface it.
func TestListAttentionQuarantinedTransitionNotCaughtUpAfterAdmission(t *testing.T) {
	idx := tgSubIdx(t)
	tk := tgDepTicket("A-1", nil, nil, nil)
	tk.LifecycleState = model.LifecycleQuarantined
	tgUpsert(t, idx, tk, model.Event{})
	if err := idx.UpsertLifecycleSubscription("A-1", model.LifecycleSubscription{Project: "gamma", Transitions: []string{"closed"}}); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	tk.Status = "closed"
	ev := model.Event{Type: "ticket.status_changed", Project: "alpha", TicketID: "A-1", DisplayID: "A-1", Status: "closed", Kind: "task", Actor: "project:alpha",
		Payload: map[string]any{"transitions": []string{"closed"}, "lifecycle_subscribers": []string{"gamma"}}}
	tgUpsert(t, idx, tk, ev)
	// Admit the ticket after the quarantined transition.
	tk.LifecycleState = model.LifecycleAdmitted
	tgUpsert(t, idx, tk, model.Event{})
	items, err := idx.ListAttentionWithBlockerFilter([]string{"gamma"}, false, nil)
	if err != nil {
		t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
	}
	for _, it := range items {
		if it.TicketID == "A-1" && it.Reason == "lifecycle_transition" {
			t.Fatalf("quarantined transition must not surface as lifecycle_transition after admission: %+v", items)
		}
	}
}

// TestLifecycleSubscribersForTransitionsSnapshot: returns sorted unique projects whose stored transitions match.
func TestLifecycleSubscribersForTransitionsSnapshot(t *testing.T) {
	idx := tgSubIdx(t)
	tgUpsert(t, idx, tgDepTicket("A-1", nil, nil, nil), model.Event{})
	for _, s := range []model.LifecycleSubscription{
		{Project: "zeta", Transitions: []string{"closed"}},
		{Project: "gamma", Transitions: []string{"closed"}},
		{Project: "delta", Transitions: []string{"paused"}},
	} {
		if err := idx.UpsertLifecycleSubscription("A-1", s); err != nil {
			t.Fatalf("subscribe: %v", err)
		}
	}
	got, err := idx.LifecycleSubscribersForTransitions("A-1", []string{"closed"}, true)
	if err != nil || !slices.Equal(got, []string{"gamma", "zeta"}) {
		t.Fatalf("LifecycleSubscribersForTransitions = %v err=%v", got, err)
	}
	none, err := idx.LifecycleSubscribersForTransitions("A-1", []string{"reopened"}, true)
	if err != nil || len(none) != 0 {
		t.Fatalf("expected no subscribers for reopened, got %v err=%v", none, err)
	}
}

// TestGraphQueriesParityAfterMoveAndRebuild: live edges and tickets match a Rebuild from canonical bundles.
func TestGraphQueriesParityAfterMoveAndRebuild(t *testing.T) {
	idx := tgSubIdx(t)
	at := time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)
	b := tgDepTicket("B-1", nil, nil, nil)
	a := tgDepTicket("A-1", nil, []string{"B-1"}, []model.DependencyDeclaration{tgDecl("B-1", "p1", "a1", at)})
	tgUpsert(t, idx, b, model.Event{})
	tgUpsert(t, idx, a, model.Event{})
	moved := tgDepTicket("B-2", []string{"B-1"}, nil, nil)
	if _, err := idx.MoveTicketAndEvent("B-1", moved, nil, model.Event{Type: "ticket.moved", Project: "tillr", TicketID: "B-2", DisplayID: moved.DisplayID(), Status: moved.Status, Kind: moved.Kind, Actor: "r"}); err != nil {
		t.Fatalf("move: %v", err)
	}
	dump := func() string {
		edges, err := idx.DependencyEdgesForTickets([]string{"A-1", "B-1", "B-2"})
		if err != nil {
			t.Fatalf("edges: %v", err)
		}
		tks, err := idx.TicketsByIDs([]string{"A-1", "B-1", "B-2"})
		if err != nil {
			t.Fatalf("tickets: %v", err)
		}
		var lines []string
		for _, e := range edges {
			lines = append(lines, fmt.Sprintf("edge %s->%s p=%v", e.TicketID, e.DependsOnID, e.DeclaredPrincipal != nil))
		}
		var ids []string
		for id := range tks {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return strings.Join(lines, "|") + " tickets=" + strings.Join(ids, ",")
	}
	live := dump()
	if _, _, err := idx.Rebuild(nil, []store.TicketBundle{{Ticket: a}, {Ticket: moved}}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if rebuilt := dump(); rebuilt != live {
		t.Fatalf("graph parity mismatch:\nlive    %s\nrebuilt %s", live, rebuilt)
	}
}

// TestListAttentionFractionalSecondCatchUp: a transition 400ms after the ack in the same second must still surface.
func TestListAttentionFractionalSecondCatchUp(t *testing.T) {
	idx := tgSubIdx(t)
	tk := tgDepTicket("A-1", nil, nil, nil)
	tk.AckedBy = map[string]string{"gamma": time.Date(2026, 12, 18, 12, 0, 0, 500_000_000, time.UTC).Format(time.RFC3339Nano)}
	tgUpsert(t, idx, tk, model.Event{})
	if err := idx.UpsertLifecycleSubscription("A-1", model.LifecycleSubscription{Project: "gamma", Transitions: []string{"closed"}}); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	tk.Status = "closed"
	ev := model.Event{Type: "ticket.status_changed", Project: "alpha", TicketID: "A-1", DisplayID: "A-1", Status: "closed", Kind: "task", Actor: "project:alpha",
		Timestamp: time.Date(2026, 12, 18, 12, 0, 0, 900_000_000, time.UTC),
		Payload:   map[string]any{"transitions": []string{"closed"}, "lifecycle_subscribers": []string{"gamma"}}}
	tgUpsert(t, idx, tk, ev)
	items, err := idx.ListAttentionWithBlockerFilter([]string{"gamma"}, false, nil)
	if err != nil {
		t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
	}
	found := false
	for _, it := range items {
		if it.TicketID == "A-1" && it.Reason == "lifecycle_transition" {
			found = true
		}
	}
	if !found {
		t.Fatalf("sub-second transition after ack was suppressed: %+v", items)
	}
}

// TestListAttentionHiddenSiblingDoesNotBlockAllResolved: a hidden open-unfulfilled sibling must not mask all_dependencies_resolved.
func TestListAttentionHiddenSiblingDoesNotBlockAllResolved(t *testing.T) {
	idx := tgSubIdx(t)
	h := tgDepTicket("H-1", nil, nil, nil)
	h.Status = "open"
	v := tgDepTicket("V-1", nil, nil, nil)
	v.Status = "resolved"
	tgUpsert(t, idx, h, model.Event{})
	tgUpsert(t, idx, v, model.Event{})
	d := tgDepTicket("D-1", nil, []string{"H-1", "V-1"}, nil)
	d.Status = "in_progress"
	tgUpsert(t, idx, d, model.Event{})
	items, err := idx.ListAttentionWithBlockerFilter([]string{"tillr"}, false, func(id string) bool { return id != "H-1" })
	if err != nil {
		t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
	}
	got := ""
	for _, it := range items {
		if it.TicketID == "D-1" {
			got = it.Reason
		}
	}
	if got != "all_dependencies_resolved" {
		t.Fatalf("D-1 reason = %q, want all_dependencies_resolved", got)
	}
}

// TestListAttentionUnconfirmedHumanRequestBlocksAllResolved: a resolved decision with no answer is not fulfilled.
func TestListAttentionUnconfirmedHumanRequestBlocksAllResolved(t *testing.T) {
	idx := tgSubIdx(t)
	r := tgDepTicket("R-1", nil, nil, nil)
	r.Status = "resolved"
	r.Request = &model.HumanRequest{Type: model.RequestTypeDecision, Requester: "x", FiledAt: time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)}
	tgUpsert(t, idx, r, model.Event{})
	d := tgDepTicket("D-1", nil, []string{"R-1"}, nil)
	d.Status = "in_progress"
	tgUpsert(t, idx, d, model.Event{})
	items, err := idx.ListAttentionWithBlockerFilter([]string{"tillr"}, false, nil)
	if err != nil {
		t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
	}
	for _, it := range items {
		if it.TicketID == "D-1" && (it.Reason == "all_dependencies_resolved" || it.Reason == "dependency_resolved") {
			t.Fatalf("unanswered human request must not count as fulfilled: %+v", it)
		}
	}
}

// TestListAttentionDependencyUnfulfilledFilteredByBlocker: an unfulfilled event naming a hidden blocker is suppressed.
func TestListAttentionDependencyUnfulfilledFilteredByBlocker(t *testing.T) {
	at := time.Date(2026, 12, 18, 2, 0, 0, 0, time.UTC)
	run := func(blockerID string, visible func(string) bool) string {
		idx := tgSubIdx(t)
		tgUpsert(t, idx, tgDepTicket("O-1", nil, nil, nil), model.Event{})
		tgUpsert(t, idx, tgDepTicket("H-1", nil, nil, nil), model.Event{})
		d := tgDepTicket("D-1", nil, []string{"O-1", "H-1"}, nil)
		d.Status = "in_progress"
		tgUpsert(t, idx, d, model.Event{Type: "ticket.dependency_unfulfilled", Project: "tillr", TicketID: "D-1", DisplayID: "D-1", Status: "in_progress", Kind: "task", Actor: "project:tillr", Timestamp: at, Payload: map[string]any{"blocker_id": blockerID}})
		items, err := idx.ListAttentionWithBlockerFilter([]string{"tillr"}, false, visible)
		if err != nil {
			t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
		}
		for _, it := range items {
			if it.TicketID == "D-1" {
				return it.Reason
			}
		}
		return ""
	}
	if got := run("H-1", func(id string) bool { return id != "H-1" }); got == "dependency_unfulfilled" {
		t.Fatalf("event naming hidden blocker must be filtered")
	}
	if got := run("", nil); got == "dependency_unfulfilled" {
		t.Fatalf("empty blocker_id must fail closed")
	}
	if got := run("H-1", nil); got != "dependency_unfulfilled" {
		t.Fatalf("visible blocker event should surface dependency_unfulfilled, got %q", got)
	}
}

// TestLifecycleCatchUpAfterRebuild: Rebuild clears events but keeps canonical subscriptions; no fabricated catch-up.
func TestLifecycleCatchUpAfterRebuild(t *testing.T) {
	idx := tgSubIdx(t)
	tk := tgDepTicket("A-1", nil, nil, nil)
	sub := model.LifecycleSubscription{Project: "gamma", Transitions: []string{"closed"}}
	tk.Status = "closed"
	if _, _, err := idx.Rebuild(nil, []store.TicketBundle{{Ticket: tk, Subscriptions: []model.LifecycleSubscription{sub}}}); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	subs, err := idx.ListLifecycleSubscriptions("A-1")
	if err != nil || len(subs) != 1 {
		t.Fatalf("subscriptions must survive rebuild: %+v err=%v", subs, err)
	}
	items, err := idx.ListAttentionWithBlockerFilter([]string{"gamma"}, false, nil)
	if err != nil {
		t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
	}
	for _, it := range items {
		if it.Reason == "lifecycle_transition" {
			t.Fatalf("rebuild must not fabricate lifecycle_transition: %+v", it)
		}
	}
}

// TestListAttentionLifecycleReplySubSecondOrdering: a reply and a transition in the same wall-clock second must be
// ordered by their event-precision times. The comment record is whole-second; its comment.created event is not.
func TestListAttentionLifecycleReplySubSecondOrdering(t *testing.T) {
	sec := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	run := func(t *testing.T, replyAt, transitionAt time.Duration) bool {
		t.Helper()
		idx := tgSubIdx(t)
		tk := tgDepTicket("A-1", nil, nil, nil)
		tgUpsert(t, idx, tk, model.Event{})
		if err := idx.UpsertLifecycleSubscription("A-1", model.LifecycleSubscription{Project: "gamma", Transitions: []string{"closed"}}); err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		c := model.Comment{ID: "c1", TicketID: "A-1", Author: "project:gamma", Body: "ack", CreatedAt: sec}
		replyEv := model.Event{Type: "comment.created", Project: "tillr", TicketID: "A-1", DisplayID: "A-1", Status: "open", Kind: "task",
			Actor: "project:gamma", Timestamp: sec.Add(replyAt), Payload: map[string]any{"comment_id": "c1"}}
		if _, err := idx.AddCommentAndEvent(tk, c, replyEv, ""); err != nil {
			t.Fatalf("reply: %v", err)
		}
		tk.Status = "closed"
		tgUpsert(t, idx, tk, model.Event{Type: "ticket.status_changed", Project: "alpha", TicketID: "A-1", DisplayID: "A-1", Status: "closed", Kind: "task",
			Actor: "project:alpha", Timestamp: sec.Add(transitionAt),
			Payload: map[string]any{"transitions": []string{"closed"}, "lifecycle_subscribers": []string{"gamma"}}})
		items, err := idx.ListAttentionWithBlockerFilter([]string{"gamma"}, false, nil)
		if err != nil {
			t.Fatalf("ListAttentionWithBlockerFilter: %v", err)
		}
		for _, it := range items {
			if it.TicketID == "A-1" && it.Reason == "lifecycle_transition" {
				return true
			}
		}
		return false
	}
	// Transition at .200 before the reply at .800 in the same second: already seen, must not resurface.
	if run(t, 800*time.Millisecond, 200*time.Millisecond) {
		t.Fatalf("transition before a same-second reply must not resurface as lifecycle_transition")
	}
	// Transition at .800 after the reply at .200 in the same second: must still surface.
	if !run(t, 200*time.Millisecond, 800*time.Millisecond) {
		t.Fatalf("transition after a same-second reply must surface as lifecycle_transition")
	}
}

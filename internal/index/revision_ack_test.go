package index

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// TestRevisionAckKeepsLateReplyVisible is the rule-4 regression: a reply that arrives between a
// reader's read and its acknowledgment must never be hidden. The ack records only the comment
// number the reader saw (c1), so c2 stays unseen even though its timestamp precedes the ack.
func TestRevisionAckKeepsLateReplyVisible(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()
	base := time.Now().UTC().Truncate(time.Second)
	for _, slug := range []string{"alpha", "beta"} {
		if err := idx.UpsertProject(model.Project{Slug: slug, DisplayName: slug, IDPrefix: model.ProjectPrefix(slug), CreatedAt: base, UpdatedAt: base}); err != nil {
			t.Fatalf("UpsertProject: %v", err)
		}
	}
	tk := model.Ticket{
		ID: "ALPHA-1", Project: "alpha", Kind: "bug", Priority: "normal", Slug: "t",
		Status: "open", Title: "thread", Reporter: "project:alpha/agent",
		Watchers:  []string{"project:beta/agent"},
		CreatedAt: base, UpdatedAt: base,
	}
	comments := []model.Comment{
		{ID: "c1", TicketID: "ALPHA-1", Author: "project:alpha/agent", Body: "first", CreatedAt: base.Add(time.Minute)},
	}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}
	if _, err := idx.AddCommentAndEvent(tk, comments[0], model.Event{Type: "comment.added", Project: "alpha", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("AddCommentAndEvent: %v", err)
	}
	// The reader reads through c1 and acknowledges that revision. The ack timestamp is after c2's
	// timestamp, so a time-based test would hide c2; the revision-bound test must not.
	tk.SeenComments = map[string]int{"beta": 1}
	tk.AckedBy = map[string]string{"beta": base.Add(3 * time.Minute).Format(time.RFC3339Nano)}
	tk.UpdatedAt = base.Add(3 * time.Minute)
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.acked", Project: "alpha", TicketID: tk.ID, Actor: "beta"}, ""); err != nil {
		t.Fatalf("ack upsert: %v", err)
	}
	late := model.Comment{ID: "c2", TicketID: "ALPHA-1", Author: "project:alpha/agent", Body: "reply during read", CreatedAt: base.Add(2 * time.Minute)}
	if _, err := idx.AddCommentAndEvent(tk, late, model.Event{Type: "comment.added", Project: "alpha", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("AddCommentAndEvent late: %v", err)
	}

	items, err := idx.ListAttention([]string{"beta"}, false)
	if err != nil {
		t.Fatalf("ListAttention: %v", err)
	}
	for _, it := range items {
		if it.TicketID == "ALPHA-1" && it.LatestCommentID == "c2" {
			return
		}
	}
	t.Fatalf("late reply c2 was hidden by the revision ack; attention = %+v", items)
}

// TestSeenCommentsRoundTripsThroughReindex checks the seen_comments column is canonical data that
// survives an index rebuild from the stored ticket.
func TestSeenCommentsRoundTripsThroughIndex(t *testing.T) {
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer idx.Close()
	now := time.Now().UTC().Truncate(time.Second)
	if err := idx.UpsertProject(model.Project{Slug: "alpha", DisplayName: "alpha", IDPrefix: model.ProjectPrefix("alpha"), CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	tk := model.Ticket{ID: "ALPHA-1", Project: "alpha", Kind: "bug", Priority: "normal", Slug: "t", Status: "open", Title: "x", Reporter: "project:alpha/agent", CreatedAt: now, UpdatedAt: now, SeenComments: map[string]int{"beta": 4}}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}
	got, _, err := idx.GetTicket("ALPHA-1")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if got.SeenComments["beta"] != 4 {
		t.Fatalf("SeenComments = %v, want beta:4", got.SeenComments)
	}
}

// revFixture opens an index with alpha, beta, and gamma adopted. The ticket GAMMA-1 sits on a
// third board, is open, and is filed by alpha, so rule 4 (unanswered_reply) is the rule that fires.
type revFixture struct {
	idx  *Index
	base time.Time
	tk   model.Ticket
}

func newRevFixture(t *testing.T, base time.Time) *revFixture {
	t.Helper()
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if err := idx.UpsertProject(model.Project{Slug: slug, DisplayName: slug, IDPrefix: model.ProjectPrefix(slug), CreatedAt: base, UpdatedAt: base}); err != nil {
			t.Fatalf("UpsertProject: %v", err)
		}
	}
	tk := model.Ticket{ID: "GAMMA-1", Project: "gamma", Kind: "bug", Priority: "normal", Slug: "t", Status: "open", Title: "thread", Reporter: "project:alpha/agent", CreatedAt: base, UpdatedAt: base}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "gamma", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}
	return &revFixture{idx: idx, base: base, tk: tk}
}

// comment adds a comment to the fixture ticket, keeping the in-memory ticket in step with the index.
func (f *revFixture) comment(t *testing.T, c model.Comment) {
	t.Helper()
	if _, err := f.idx.AddCommentAndEvent(f.tk, c, model.Event{Type: "comment.added", Project: "gamma", TicketID: f.tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("AddCommentAndEvent %s: %v", c.ID, err)
	}
}

// ack writes the fixture ticket with the given reader state for project p.
func (f *revFixture) ack(t *testing.T, p string, seen int, acked time.Time) {
	t.Helper()
	if f.tk.SeenComments == nil {
		f.tk.SeenComments = map[string]int{}
	}
	if f.tk.AckedBy == nil {
		f.tk.AckedBy = map[string]string{}
	}
	f.tk.SeenComments[p] = seen
	f.tk.AckedBy[p] = acked.Format(time.RFC3339Nano)
	if _, err := f.idx.UpsertTicketAndEvent(f.tk, model.Event{Type: "ticket.acked", Project: "gamma", TicketID: f.tk.ID, Actor: p}, ""); err != nil {
		t.Fatalf("ack upsert: %v", err)
	}
}

// attentionFor returns the attention item for GAMMA-1 for project p, if any.
func (f *revFixture) attentionFor(t *testing.T, p string) (model.AttentionItem, bool) {
	t.Helper()
	items, err := f.idx.ListAttention([]string{p}, false)
	if err != nil {
		t.Fatalf("ListAttention: %v", err)
	}
	for _, it := range items {
		if it.TicketID == "GAMMA-1" {
			return it, true
		}
	}
	return model.AttentionItem{}, false
}

// TestSameSecondReplyVisibleAfterRevisionAck reproduces §1: alpha files at T, beta replies at T,
// and alpha's read recorded seen_comments=0 at T. beta's reply must still be visible to alpha.
func TestSameSecondReplyVisibleAfterRevisionAck(t *testing.T) {
	base := time.Now().UTC().Truncate(time.Second)
	f := newRevFixture(t, base)
	f.comment(t, model.Comment{ID: "c1", TicketID: "GAMMA-1", Author: "project:beta/agent", Body: "reply same second", CreatedAt: base})
	f.ack(t, "alpha", 0, base)
	it, ok := f.attentionFor(t, "alpha")
	if !ok || it.Reason != "unanswered_reply" || it.LatestCommentID != "c1" {
		t.Fatalf("same-second reply not visible: ok=%v item=%+v", ok, it)
	}
}

// TestRevisionAckClockSkewCommentSeen: a comment at or below seen_comments is seen even when its
// supplied created_at is later than the ticket's updated_at and the acknowledgment.
func TestRevisionAckClockSkewCommentSeen(t *testing.T) {
	base := time.Now().UTC().Truncate(time.Second)
	f := newRevFixture(t, base)
	f.comment(t, model.Comment{ID: "c1", TicketID: "GAMMA-1", Author: "project:beta/agent", Body: "seen", CreatedAt: base.Add(time.Hour)})
	f.ack(t, "alpha", 1, base.Add(30*time.Minute))
	if it, ok := f.attentionFor(t, "alpha"); ok {
		t.Fatalf("seen skewed comment resurfaced: %+v", it)
	}
}

// TestRevisionAckClockSetBackClearsRuleTwo: an open ticket on alpha's board updated at T, acknowledged
// with an unchanged token whose read_at is earlier than T, records T as acked_by and leaves the queue.
func TestRevisionAckClockSetBackClearsRuleTwo(t *testing.T) {
	base := time.Now().UTC().Truncate(time.Second)
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	for _, slug := range []string{"alpha", "beta"} {
		if err := idx.UpsertProject(model.Project{Slug: slug, DisplayName: slug, IDPrefix: model.ProjectPrefix(slug), CreatedAt: base, UpdatedAt: base}); err != nil {
			t.Fatalf("UpsertProject: %v", err)
		}
	}
	tk := model.Ticket{ID: "ALPHA-1", Project: "alpha", Kind: "bug", Priority: "normal", Slug: "t", Status: "open", Title: "x", Reporter: "project:beta/agent", CreatedAt: base, UpdatedAt: base}
	tk.SeenComments = map[string]int{"alpha": 0}
	tk.AckedBy = map[string]string{"alpha": base.Format(time.RFC3339Nano)}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}
	items, err := idx.ListAttention([]string{"alpha"}, false)
	if err != nil {
		t.Fatalf("ListAttention: %v", err)
	}
	for _, it := range items {
		if it.TicketID == "ALPHA-1" {
			t.Fatalf("acknowledged ticket with unchanged token stayed in queue: %+v", it)
		}
	}
}

// TestRevisionAckSeenThroughKeepsLaterChange: alpha's own revision-bound reply carries seen_through
// earlier than a later change by beta, so beta's later reply stays visible to alpha.
func TestRevisionAckSeenThroughKeepsLaterChange(t *testing.T) {
	base := time.Now().UTC().Truncate(time.Second)
	f := newRevFixture(t, base)
	f.comment(t, model.Comment{ID: "c1", TicketID: "GAMMA-1", Author: "project:alpha/agent", Body: "mine", CreatedAt: base.Add(5 * time.Second), SeenThrough: base.Add(-2 * time.Second)})
	f.ack(t, "alpha", 1, base.Add(-2*time.Second))
	f.comment(t, model.Comment{ID: "c2", TicketID: "GAMMA-1", Author: "project:beta/agent", Body: "later", CreatedAt: base.Add(10 * time.Second)})
	it, ok := f.attentionFor(t, "alpha")
	if !ok || it.LatestCommentID != "c2" {
		t.Fatalf("later change by beta hidden by seen_through: ok=%v item=%+v", ok, it)
	}
}

// TestRevisionAckTwoReadersOneProject: reader 1 reads at c7, beta posts c8, reader 2 acks at c8,
// and reader 1 then acks its c7 read. c8 must stay unseen for alpha.
func TestRevisionAckTwoReadersOneProject(t *testing.T) {
	base := time.Now().UTC().Truncate(time.Second)
	f := newRevFixture(t, base)
	for i := 1; i <= 7; i++ {
		f.comment(t, model.Comment{ID: fmt.Sprintf("c%d", i), TicketID: "GAMMA-1", Author: "project:beta/agent", Body: "x", CreatedAt: base})
	}
	f.ack(t, "alpha", 7, base)
	f.comment(t, model.Comment{ID: "c8", TicketID: "GAMMA-1", Author: "project:beta/agent", Body: "late", CreatedAt: base})
	f.ack(t, "alpha", 8, base.Add(time.Second))
	f.ack(t, "alpha", 7, base)
	it, ok := f.attentionFor(t, "alpha")
	if !ok || it.LatestCommentID != "c8" {
		t.Fatalf("c8 hidden after two readers: ok=%v item=%+v", ok, it)
	}
}

// TestRevisionAckNoEntryMatchesTodayEvaluator: with no seen_comments entry for alpha, a seen_through
// on alpha's comment is ignored, so the queue equals the queue on the same data without it.
func TestRevisionAckNoEntryMatchesTodayEvaluator(t *testing.T) {
	base := time.Now().UTC().Truncate(time.Second)
	run := func(seenThrough time.Time) (model.AttentionItem, bool) {
		f := newRevFixture(t, base)
		f.comment(t, model.Comment{ID: "c1", TicketID: "GAMMA-1", Author: "project:alpha/agent", Body: "mine", CreatedAt: base, SeenThrough: seenThrough})
		f.comment(t, model.Comment{ID: "c2", TicketID: "GAMMA-1", Author: "project:beta/agent", Body: "reply", CreatedAt: base.Add(30 * time.Minute)})
		return f.attentionFor(t, "alpha")
	}
	withNew, okNew := run(base.Add(time.Hour))
	without, okOld := run(time.Time{})
	if okNew != okOld || withNew.Reason != without.Reason || withNew.LatestCommentID != without.LatestCommentID {
		t.Fatalf("no-entry queue differs: with seen_through=%v/%+v, without=%v/%+v", okNew, withNew, okOld, without)
	}
}

// TestRevisionReindexRoundTrip writes revision state through the MarkdownStore, rebuilds the index
// from LoadAll, and checks GetComment and attention match what the store wrote.
func TestRevisionReindexRoundTrip(t *testing.T) {
	st, err := store.NewMarkdownStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if _, err := st.AdoptProject(model.Project{Slug: slug}); err != nil {
			t.Fatalf("AdoptProject: %v", err)
		}
	}
	tk, err := st.CreateTicket(model.Ticket{Project: "gamma", Kind: "bug", Title: "thread", Reporter: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "project:beta/agent", Body: "one"}, false, nil); err != nil {
		t.Fatalf("AddCommentRecord: %v", err)
	}
	cur, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	read := cur.UpdatedAt
	rev := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: cur.UpdatedAt, CommentNum: 0, ReadAt: read})
	if _, _, _, err := st.AddCommentRevisionRecord(tk.ID, model.Comment{Author: "project:alpha/agent", Body: "reply"}, rev, false, nil, read.Add(time.Minute)); err != nil {
		t.Fatalf("AddCommentRevisionRecord: %v", err)
	}
	projects, err := st.ListProjects()
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	bundles, err := st.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	if _, _, err := idx.Rebuild(projects, bundles); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	got, _, err := idx.GetTicket(tk.ID)
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if got.SeenComments["alpha"] != 0 {
		t.Fatalf("seen_comments after reindex = %v, want alpha:0", got.SeenComments)
	}
	comments, err := idx.ListCommentsForTickets([]string{tk.ID})
	if err != nil {
		t.Fatalf("ListCommentsForTickets: %v", err)
	}
	var reply *model.Comment
	for i := range comments[tk.ID] {
		if comments[tk.ID][i].Body == "reply" {
			reply = &comments[tk.ID][i]
		}
	}
	if reply == nil {
		t.Fatal("reply missing after reindex")
	}
	if reply.Revision != rev {
		t.Fatalf("revision after reindex = %q, want %q", reply.Revision, rev)
	}
}

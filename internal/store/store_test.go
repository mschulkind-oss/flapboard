package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestMarkdownStoreLifecycle(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}

	// Filing to an unadopted project must fail.
	if _, err := st.CreateTicket(model.Ticket{
		Project:  "tillr",
		Kind:     "bug",
		Title:    "Should fail before adopt",
		Reporter: "consumer/agent",
	}); err == nil {
		t.Fatal("expected ErrProjectNotAdopted before adopting tillr")
	}

	// Omitting project defaults to built-in inbox holding queue.
	inboxTk, err := st.CreateTicket(model.Ticket{
		Kind:     "feature",
		Title:    "Audio device support",
		Reporter: "consumer/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket inbox: %v", err)
	}
	if inboxTk.Project != model.InboxProject || inboxTk.ID != "INBOX-1" {
		t.Fatalf("expected INBOX-1 in inbox, got project=%q id=%q", inboxTk.Project, inboxTk.ID)
	}

	// Adopt tillr and polyclav (with custom prefix).
	if _, err := st.AdoptProject(model.Project{Slug: "tillr", DisplayName: "tillr"}); err != nil {
		t.Fatalf("AdoptProject tillr: %v", err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "polyclav", DisplayName: "Polyclav", IDPrefix: "PC"}); err != nil {
		t.Fatalf("AdoptProject polyclav: %v", err)
	}

	// Move INBOX-1 -> polyclav and verify old alias resolves.
	oldID, moved, _, err := st.MoveTicket(inboxTk.ID, "polyclav")
	if err != nil {
		t.Fatalf("MoveTicket: %v", err)
	}
	if oldID != "INBOX-1" || moved.ID != "PC-1" || moved.Project != "polyclav" {
		t.Fatalf("unexpected move result: old=%q moved=%+v", oldID, moved)
	}
	byAlias, _, err := st.GetTicket("INBOX-1")
	if err != nil || byAlias.ID != "PC-1" {
		t.Fatalf("GetTicket by alias INBOX-1 failed: got=%+v err=%v", byAlias, err)
	}

	t1, err := st.CreateTicket(model.Ticket{
		Project:  "tillr",
		Kind:     "bug",
		Title:    "SSE reconnect drops buffered events",
		Body:     "Repro steps here.",
		Labels:   []string{"repro-attached"},
		Reporter: "project:consumer/agent",
		Context:  map[string]string{"source_repo": "consumer"},
	})
	if err != nil {
		t.Fatalf("CreateTicket 1: %v", err)
	}
	if t1.ID != "TILLR-1" {
		t.Fatalf("ID = %q, want TILLR-1", t1.ID)
	}
	if t1.DisplayID() != "TILLR-1-sse-reconnect-drops-buffered-events" {
		t.Fatalf("DisplayID = %q", t1.DisplayID())
	}

	// Verify directory layout on disk.
	ticketFile := filepath.Join(dir, "tillr", t1.DisplayID(), "ticket.md")
	if _, err := os.Stat(ticketFile); err != nil {
		t.Fatalf("expected ticket.md at %s: %v", ticketFile, err)
	}

	// Sequential numbering across a fresh store instance (ephemeral restart simulation).
	st2, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatalf("NewMarkdownStore 2: %v", err)
	}
	t2, err := st2.CreateTicket(model.Ticket{
		Project:  "tillr",
		Kind:     "feature",
		Title:    "Add JSON output",
		Reporter: "maintainer",
	})
	if err != nil {
		t.Fatalf("CreateTicket 2: %v", err)
	}
	if t2.ID != "TILLR-2" {
		t.Fatalf("second ID = %q, want TILLR-2", t2.ID)
	}

	// Forgiving lookup by lowercase short ID and full slugged ID.
	_, c1, err := st2.AddComment("tillr-1", "upstream/agent", "Confirmed on main.", "")
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if c1.TicketID != "TILLR-1" || c1.ID != "c1" {
		t.Fatalf("comment = %+v", c1)
	}

	// Branching replies (arbitrary depth) + resolve/reopen.
	_, c2, err := st2.AddComment("TILLR-1", "consumer/agent", "Can you share logs?", "C1")
	if err != nil {
		t.Fatalf("AddComment reply c2: %v", err)
	}
	if c2.ID != "c2" || c2.ParentID != "c1" {
		t.Fatalf("c2 = %+v, want id=c2 parent=c1", c2)
	}
	_, c3, err := st2.AddComment("TILLR-1", "upstream/agent", "Logs attached.", "c2")
	if err != nil {
		t.Fatalf("AddComment nested reply c3: %v", err)
	}
	if c3.ID != "c3" || c3.ParentID != "c2" {
		t.Fatalf("c3 = %+v, want id=c3 parent=c2", c3)
	}
	if _, _, err := st2.AddComment("TILLR-1", "upstream/agent", "Bad parent", "c99"); err == nil {
		t.Fatal("expected error for missing parent comment")
	}

	_, resolvedC2, err := st2.SetCommentResolved("TILLR-1", "C2", "maintainer", true)
	if err != nil {
		t.Fatalf("SetCommentResolved true: %v", err)
	}
	if !resolvedC2.Resolved || resolvedC2.ResolvedBy != "maintainer" || resolvedC2.ResolvedAt == nil {
		t.Fatalf("resolvedC2 = %+v", resolvedC2)
	}
	_, reopenedC2, err := st2.SetCommentResolved("TILLR-1", "c2", "maintainer", false)
	if err != nil {
		t.Fatalf("SetCommentResolved false: %v", err)
	}
	if reopenedC2.Resolved || reopenedC2.ResolvedBy != "" || reopenedC2.ResolvedAt != nil {
		t.Fatalf("reopenedC2 = %+v", reopenedC2)
	}

	// UpdateProject persists searchable metadata on disk.
	updatedProj, err := st2.UpdateProject("tillr", func(p *model.Project) error {
		p.Description = "Orchestration runner"
		p.Repo = "github.com/mschulkind-oss/tillr"
		p.Keywords = []string{"queue", "drains"}
		p.Metadata = map[string]string{"language": "go"}
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}
	if updatedProj.Repo != "github.com/mschulkind-oss/tillr" || len(updatedProj.Keywords) != 2 || updatedProj.Metadata["language"] != "go" {
		t.Fatalf("updatedProj = %+v", updatedProj)
	}

	updated, err := st2.UpdateTicket(t1.DisplayID(), func(tk *model.Ticket) error {
		tk.Status = "triaged"
		tk.Priority = "high"
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateTicket: %v", err)
	}
	if updated.Status != "triaged" || updated.Priority != "high" {
		t.Fatalf("unexpected updated ticket: %+v", updated)
	}

	got, comments, err := st2.GetTicket("TILLR-1")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if got.Status != "triaged" || len(comments) != 3 || comments[0].Body != "Confirmed on main." {
		t.Fatalf("unexpected GetTicket result: %+v comments=%+v", got, comments)
	}

	bundles, err := st2.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(bundles) != 3 {
		t.Fatalf("LoadAll len = %d, want 3", len(bundles))
	}
}

func TestCustomAndUpdatableSlug(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "flapboard", DisplayName: "Flapboard"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}

	created, err := st.CreateTicket(model.Ticket{
		Project:  "flapboard",
		Kind:     "bug",
		Title:    "Adopt from inbox fails on hyphenated slugs",
		Slug:     "fts5-hyphen-adopt",
		Reporter: "project:yolo-jail/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if created.Slug != "fts5-hyphen-adopt" {
		t.Fatalf("created.Slug = %q, want fts5-hyphen-adopt", created.Slug)
	}

	updated, err := st.UpdateTicket(created.ID, func(tk *model.Ticket) error {
		tk.Slug = "fts5-quoted-queries"
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateTicket slug: %v", err)
	}
	if updated.Slug != "fts5-quoted-queries" {
		t.Fatalf("updated.Slug = %q, want fts5-quoted-queries", updated.Slug)
	}

	got, _, err := st.GetTicket(created.ID)
	if err != nil {
		t.Fatalf("GetTicket after slug rename: %v", err)
	}
	if got.DisplayID() != "FLAPBOARD-1-fts5-quoted-queries" {
		t.Fatalf("DisplayID = %q, want FLAPBOARD-1-fts5-quoted-queries", got.DisplayID())
	}
}

func TestCommentExternalFieldsAndProjectSyncPersist(t *testing.T) {
	st, err := NewMarkdownStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "proj"}); err != nil {
		t.Fatal(err)
	}
	tk, err := st.CreateTicket(model.Ticket{
		Project: "proj", Kind: "pr", Title: "PR", Reporter: "x",
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#1", Kind: "pr"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// An ordinary comment must not write empty external keys.
	_, plain, err := st.AddComment(tk.ID, "a", "hello", "")
	if err != nil {
		t.Fatal(err)
	}
	if plain.Visibility != "" {
		t.Fatalf("plain visibility = %q", plain.Visibility)
	}
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{
		Author: "github:al", Body: "pub", Visibility: "public", ExternalState: "published",
		ExternalID: "9", ExternalURL: "https://g/9", ApprovedBy: "human",
	}, false, nil); err != nil {
		t.Fatal(err)
	}
	got, comments, err := st.GetTicket(tk.ID)
	if err != nil || len(comments) != 2 {
		t.Fatalf("GetTicket: %v %d", err, len(comments))
	}
	if got.ExternalRef.Kind != "pr" {
		t.Fatalf("external_ref.kind lost: %+v", got.ExternalRef)
	}
	var pub model.Comment
	for _, c := range comments {
		if c.ExternalID == "9" {
			pub = c
		}
	}
	if pub.Visibility != "public" || pub.ExternalState != "published" || pub.ExternalURL != "https://g/9" || pub.ApprovedBy != "human" {
		t.Fatalf("round-trip = %+v", pub)
	}
	entries, _ := os.ReadDir(filepath.Join(st.Root(), "proj", got.DisplayID(), "comments"))
	for _, e := range entries {
		b, _ := os.ReadFile(filepath.Join(st.Root(), "proj", got.DisplayID(), "comments", e.Name()))
		if strings.Contains(string(b), "hello") && (strings.Contains(string(b), "visibility") || strings.Contains(string(b), "external_")) {
			t.Fatalf("plain comment file has noisy keys:\n%s", b)
		}
	}

	p, err := st.UpdateProject("proj", func(p *model.Project) error {
		f := false
		p.Sync = &model.ProjectSyncConfig{GitHub: &model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, PullRequests: true, PollInterval: "30s", RequireHumanApproval: &f}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	re, err := st.GetProject("proj")
	if err != nil {
		t.Fatal(err)
	}
	g := re.Sync.GitHub
	if g == nil || !g.Enabled || g.Repo != "o/r" || g.PollInterval != "30s" || g.RequireHumanApproval == nil || *g.RequireHumanApproval || p.Sync == nil {
		t.Fatalf("project sync round-trip = %+v", g)
	}
}

func TestUpdateCommentOutboxRoundTrip(t *testing.T) {
	st, err := NewMarkdownStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "proj"}); err != nil {
		t.Fatal(err)
	}
	tk, err := st.CreateTicket(model.Ticket{
		Project: "proj", Kind: "bug", Title: "Outbox", Reporter: "x",
		ExternalRef: &model.ExternalRef{Adapter: "github", Key: "o/r#10", Kind: "issue"},
	})
	if err != nil {
		t.Fatal(err)
	}
	oldUpdated := tk.UpdatedAt.Add(-time.Minute)
	if err := st.SetTicketTimestamps(tk.ID, tk.CreatedAt, oldUpdated); err != nil {
		t.Fatal(err)
	}

	_, c1, err := st.AddCommentRecord(tk.ID, model.Comment{
		Author:        "agent",
		Body:          "draft reply",
		Visibility:    model.VisibilityPublic,
		ExternalState: model.ExternalStatePendingApproval,
	}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Reset ticket UpdatedAt back so we verify UpdateComment bumps it.
	if err := st.SetTicketTimestamps(tk.ID, tk.CreatedAt, oldUpdated); err != nil {
		t.Fatal(err)
	}

	// Rejecting empty body must fail without modifying disk.
	if _, _, err := st.UpdateComment(tk.ID, c1.ID, func(c *model.Comment) error {
		c.Body = "   "
		return nil
	}); err == nil {
		t.Fatal("expected error for empty comment body")
	}

	// Approve & edit transition.
	updatedTicket, updatedComment, err := st.UpdateComment(tk.ID, c1.ID, func(c *model.Comment) error {
		c.Body = "edited public reply"
		c.Visibility = model.VisibilityPublic
		c.ExternalState = model.ExternalStatePublished
		c.ExternalID = "98765"
		c.ExternalURL = "https://github.com/o/r/issues/10#issuecomment-98765"
		c.ApprovedBy = "alice"
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateComment: %v", err)
	}
	if !updatedTicket.UpdatedAt.After(oldUpdated) {
		t.Fatalf("expected UpdatedAt > %v, got %v", oldUpdated, updatedTicket.UpdatedAt)
	}
	if updatedComment.Body != "edited public reply" ||
		updatedComment.Visibility != model.VisibilityPublic ||
		updatedComment.ExternalState != model.ExternalStatePublished ||
		updatedComment.ExternalID != "98765" ||
		updatedComment.ExternalURL != "https://github.com/o/r/issues/10#issuecomment-98765" ||
		updatedComment.ApprovedBy != "alice" {
		t.Fatalf("unexpected updated comment: %+v", updatedComment)
	}

	// Verify canonical Markdown round-trip from disk.
	_, comments, err := st.GetTicket(tk.ID)
	if err != nil || len(comments) != 1 {
		t.Fatalf("GetTicket: %v len=%d", err, len(comments))
	}
	got := comments[0]
	if got.Body != "edited public reply" ||
		got.Visibility != model.VisibilityPublic ||
		got.ExternalState != model.ExternalStatePublished ||
		got.ExternalID != "98765" ||
		got.ExternalURL != "https://github.com/o/r/issues/10#issuecomment-98765" ||
		got.ApprovedBy != "alice" {
		t.Fatalf("disk round-trip mismatch: %+v", got)
	}

	// Reject transition preserves body and marks visibility internal + external_state rejected.
	if _, _, err := st.UpdateComment(tk.ID, c1.ID, func(c *model.Comment) error {
		c.Visibility = model.VisibilityInternal
		c.ExternalState = model.ExternalStateRejected
		c.ExternalID = ""
		c.ExternalURL = ""
		c.ApprovedBy = ""
		return nil
	}); err != nil {
		t.Fatalf("UpdateComment reject: %v", err)
	}
	_, comments, err = st.GetTicket(tk.ID)
	if err != nil || len(comments) != 1 {
		t.Fatalf("GetTicket after reject: %v len=%d", err, len(comments))
	}
	if comments[0].Visibility != model.VisibilityInternal || comments[0].ExternalState != model.ExternalStateRejected || comments[0].Body != "edited public reply" {
		t.Fatalf("rejected round-trip mismatch: %+v", comments[0])
	}
}

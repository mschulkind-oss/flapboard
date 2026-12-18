package store

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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

func newRequestStore(t *testing.T) (*MarkdownStore, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "tillr", DisplayName: "tillr"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	return st, dir
}

func newRequestTicket(t *testing.T, st *MarkdownStore, typ string) model.Ticket {
	t.Helper()
	tk, err := st.CreateTicket(model.Ticket{
		Project:  "tillr",
		Kind:     "task",
		Title:    "Please approve the release",
		Reporter: "participant:qa-bot",
		Request:  &model.HumanRequest{Type: typ, Requester: "participant:qa-bot", FiledAt: time.Now().UTC()},
	})
	if err != nil {
		t.Fatalf("CreateTicket request: %v", err)
	}
	return tk
}

func respond(outcome string) *model.RequestResponse {
	return &model.RequestResponse{Outcome: outcome, Respondent: "matt", Recorder: "participant:qa-bot"}
}

func TestRequestRecordsAreWrittenBeforeMarkdownAndNeverInMarkdown(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	ticketDir := filepath.Join(dir, "tillr", tk.DisplayID())
	if _, err := os.Stat(filepath.Join(ticketDir, "request.yaml")); err != nil {
		t.Fatalf("request.yaml missing: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(ticketDir, "ticket.md"))
	for _, key := range []string{"requester", "filed_at", "latest_outcome", "type: approval"} {
		if strings.Contains(string(raw), key) {
			t.Errorf("ticket.md contains record key %q", key)
		}
	}

	_, c, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "matt", Body: "granted", Response: respond(model.OutcomeGranted)}, false, nil)
	if err != nil {
		t.Fatalf("AddCommentRecord: %v", err)
	}
	if c.Response == nil || c.Response.Outcome != model.OutcomeGranted {
		t.Fatalf("returned comment response = %+v", c.Response)
	}
	entries, _ := os.ReadDir(filepath.Join(ticketDir, "comments"))
	if len(entries) != 1 {
		t.Fatalf("want 1 comment file, got %d", len(entries))
	}
	cRaw, _ := os.ReadFile(filepath.Join(ticketDir, "comments", entries[0].Name()))
	if strings.Contains(string(cRaw), "outcome") || strings.Contains(string(cRaw), "recorder") {
		t.Errorf("comment file contains record keys:\n%s", cRaw)
	}
	_, ulidStr, ok := splitCommentFileName(entries[0].Name())
	if !ok {
		t.Fatalf("comment name %q has no ULID", entries[0].Name())
	}
	if _, err := os.Stat(filepath.Join(ticketDir, "responses", ulidStr+".yaml")); err != nil {
		t.Errorf("response record for comment ULID missing: %v", err)
	}
}

func failMarkdownWrites(t *testing.T) {
	t.Helper()
	prev := markdownWriteFault
	markdownWriteFault = func(path string) error {
		return fmt.Errorf("injected markdown write failure: %s", path)
	}
	t.Cleanup(func() { markdownWriteFault = prev })
}

func TestRecordWrittenBeforeFailedMarkdownLeavesOnlyOrphanRecord(t *testing.T) {
	st, dir := newRequestStore(t)

	// Ticket creation: request.yaml lands, ticket.md write fails.
	failMarkdownWrites(t)
	_, err := st.CreateTicket(model.Ticket{
		Project:  "tillr",
		Kind:     "task",
		Title:    "Please approve the release",
		Reporter: "participant:qa-bot",
		Request:  &model.HumanRequest{Type: model.RequestTypeApproval, Requester: "participant:qa-bot", FiledAt: time.Now().UTC()},
	})
	if err == nil {
		t.Fatal("CreateTicket succeeded despite injected ticket.md failure")
	}
	markdownWriteFault = func(string) error { return nil }
	orphans, _ := filepath.Glob(filepath.Join(dir, "tillr", "*", "request.yaml"))
	if len(orphans) != 1 {
		t.Fatalf("want exactly one orphan request.yaml, got %v", orphans)
	}
	orphanDir := filepath.Dir(orphans[0])
	if _, err := os.Stat(filepath.Join(orphanDir, "ticket.md")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ticket.md exists after failed write: %v", err)
	}
	all, err := st.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	for _, b := range all {
		if b.Ticket.Request != nil {
			t.Errorf("orphan request attached to ticket %s", b.Ticket.DisplayID())
		}
	}

	// Response creation: a real request ticket, then the response's comment write fails.
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	ticketDir := filepath.Join(dir, "tillr", tk.DisplayID())
	failMarkdownWrites(t)
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "matt", Body: "granted", Response: respond(model.OutcomeGranted)}, false, nil); err == nil {
		t.Fatal("AddCommentRecord succeeded despite injected comment write failure")
	}
	markdownWriteFault = func(string) error { return nil }
	recs, _ := os.ReadDir(filepath.Join(ticketDir, "responses"))
	if len(recs) != 1 {
		t.Fatalf("want exactly one response record after failed comment write, got %d", len(recs))
	}
	comments, _ := os.ReadDir(filepath.Join(ticketDir, "comments"))
	for _, e := range comments {
		if strings.HasSuffix(e.Name(), ".md") {
			t.Fatalf("comment file written despite injected failure: %s", e.Name())
		}
	}
	got, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if got.Request == nil || got.Request.LatestOutcome != "" {
		t.Fatalf("orphan response leaked into latest_outcome: %+v", got.Request)
	}
}

func TestResponseRejectedWithoutRequestOrForWrongOutcome(t *testing.T) {
	st, dir := newRequestStore(t)
	plain, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "task", Title: "plain", Reporter: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AddCommentRecord(plain.ID, model.Comment{Author: "m", Body: "ok", Response: respond(model.OutcomeAnswered)}, false, nil); err == nil {
		t.Fatal("response on ticket without request accepted")
	}
	decision := newRequestTicket(t, st, model.RequestTypeDecision)
	if _, _, err := st.AddCommentRecord(decision.ID, model.Comment{Author: "m", Body: "ok", Response: respond(model.OutcomeGranted)}, false, nil); err == nil {
		t.Fatal("granted accepted for a decision")
	}
	ticketDir := filepath.Join(dir, "tillr", decision.DisplayID())
	if entries, _ := os.ReadDir(filepath.Join(ticketDir, "comments")); len(entries) != 0 {
		t.Errorf("rejected response wrote %d comment files", len(entries))
	}
	if entries, _ := os.ReadDir(filepath.Join(ticketDir, "responses")); len(entries) != 0 {
		t.Errorf("rejected response wrote %d response records", len(entries))
	}
}

func TestLatestOutcomeFollowsCommentSequence(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	later := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	// c1 granted is recorded with a later creation time than c2 refused.
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "m", Body: "a", CreatedAt: later.Add(time.Hour), Response: respond(model.OutcomeGranted)}, false, nil); err != nil {
		t.Fatal(err)
	}
	got, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "m", Body: "b", CreatedAt: later, Response: respond(model.OutcomeRefused)}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Request == nil || got.Request.LatestOutcome != model.OutcomeRefused {
		t.Fatalf("returned latest_outcome = %+v, want refused (c2 after c1)", got.Request)
	}
	again, comments, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Request.LatestOutcome != model.OutcomeRefused {
		t.Errorf("GetTicket latest_outcome = %q", again.Request.LatestOutcome)
	}
	if len(comments) != 2 || comments[1].ID != "c2" || comments[1].Response == nil {
		t.Errorf("comments = %+v", comments)
	}

	got, _, err = st.AddCommentRecord(tk.ID, model.Comment{Author: "m", Body: "c", Response: respond(model.OutcomeGranted)}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Request.LatestOutcome != model.OutcomeGranted {
		t.Errorf("after granted, latest_outcome = %q", got.Request.LatestOutcome)
	}
}

func TestOrphanRecordsNeverAttach(t *testing.T) {
	st, dir := newRequestStore(t)
	orphan := newRequestTicket(t, st, model.RequestTypeApproval)
	orphanDir := filepath.Join(dir, "tillr", orphan.DisplayID())
	if err := os.Remove(filepath.Join(orphanDir, "ticket.md")); err != nil {
		t.Fatal(err)
	}
	bundles, err := st.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	if len(bundles) != 0 {
		t.Fatalf("orphan request loaded as ticket: %d bundles", len(bundles))
	}
	next, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "task", Title: "next", Reporter: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if next.ID == orphan.ID {
		t.Fatalf("orphan ticket ID %s was reused", orphan.ID)
	}
}

func TestOrphanResponseIgnoredByLaterComment(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	ticketDir := filepath.Join(dir, "tillr", tk.DisplayID())
	if err := os.MkdirAll(filepath.Join(ticketDir, "responses"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ticketDir, "responses", "01ORPHANORPHANORPHANORPH.yaml"), []byte("outcome: granted\nrespondent: x\nrecorder: y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, c, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "m", Body: "plain comment"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Response != nil || got.Request.LatestOutcome != "" {
		t.Fatalf("orphan attached: comment=%+v latest=%q", c.Response, got.Request.LatestOutcome)
	}
}

func TestRecordsSurviveMoveRestampAndRewrites(t *testing.T) {
	st, _ := newRequestStore(t)
	if _, err := st.AdoptProject(model.Project{Slug: "other", DisplayName: "other"}); err != nil {
		t.Fatal(err)
	}
	tk := newRequestTicket(t, st, model.RequestTypeDecision)
	_, c, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "m", Body: "yes", Response: respond(model.OutcomeAnswered)}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error { t.Title = "renamed title"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.UpdateComment(tk.ID, c.ID, func(cm *model.Comment) error { cm.Body = "yes, edited"; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SetCommentResolved(tk.ID, c.ID, "m", true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetCommentTimestamps(tk.ID, c.ID, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), nil); err != nil {
		t.Fatal(err)
	}
	oldID, moved, comments, err := st.MoveTicket(tk.ID, "other")
	if err != nil {
		t.Fatal(err)
	}
	if oldID != tk.ID || moved.Request == nil || moved.Request.LatestOutcome != model.OutcomeAnswered {
		t.Fatalf("after move: old=%s request=%+v", oldID, moved.Request)
	}
	if len(comments) != 1 || comments[0].Response == nil || comments[0].Response.Respondent != "matt" {
		t.Fatalf("after move comment response = %+v", comments)
	}
	if !model.RequestFulfilled(moved.Request.Type, moved.Request.LatestOutcome) {
		t.Errorf("decision answered should be fulfilled after move")
	}
}

func TestRequestFieldsReachEveryReturningMethod(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	_, c, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "m", Body: "granted", Response: respond(model.OutcomeGranted)}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, tkOut model.Ticket, cOut model.Comment) {
		t.Helper()
		if tkOut.Request == nil || tkOut.Request.LatestOutcome != model.OutcomeGranted {
			t.Errorf("%s: ticket request = %+v", name, tkOut.Request)
		}
		if cOut.ID != "" && cOut.Response == nil {
			t.Errorf("%s: comment %s has no response", name, cOut.ID)
		}
	}
	gt, comments, err := st.GetTicket(tk.ID)
	if err != nil || len(comments) != 1 {
		t.Fatal(err)
	}
	check("GetTicket", gt, comments[0])
	all, err := st.LoadAll()
	if err != nil || len(all) != 1 {
		t.Fatalf("LoadAll: %v", err)
	}
	check("LoadAll", all[0].Ticket, all[0].Comments[0])
	ack, err := st.AckTicket(tk.ID, "matt", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	check("AckTicket", ack, model.Comment{})
	rt, rc, err := st.SetCommentResolved(tk.ID, c.ID, "m", true)
	if err != nil {
		t.Fatal(err)
	}
	check("SetCommentResolved", rt, rc)
	ut, uc, err := st.UpdateComment(tk.ID, c.ID, func(cm *model.Comment) error { cm.Body = "again"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	check("UpdateComment", ut, uc)
	mt, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	check("UpdateTicket", mt, model.Comment{})
}

func TestUpdateTicketMutateSeesLatestOutcome(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "m", Body: "no", Response: respond(model.OutcomeRefused)}, false, nil); err != nil {
		t.Fatal(err)
	}
	var seen string
	if _, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error {
		if t.Request != nil {
			seen = t.Request.LatestOutcome
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if seen != model.OutcomeRefused {
		t.Errorf("mutate saw latest_outcome %q", seen)
	}
}

func TestResolvedRequestReadsRefusedWhenNoFulfillingResponse(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "m", Body: "no", Response: respond(model.OutcomeRefused)}, false, nil); err != nil {
		t.Fatal(err)
	}
	ticketPath := filepath.Join(dir, "tillr", tk.DisplayID(), "ticket.md")
	raw, _ := os.ReadFile(ticketPath)
	rewritten := strings.Replace(string(raw), "status: open", "status: resolved", 1)
	if err := os.WriteFile(ticketPath, []byte(rewritten), 0o644); err != nil {
		t.Fatal(err)
	}
	got, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "resolved" || got.Request.LatestOutcome != model.OutcomeRefused {
		t.Errorf("status=%s latest=%q", got.Status, got.Request.LatestOutcome)
	}
}

func TestCreateTicketIgnoresPrefilledLatestOutcome(t *testing.T) {
	st, _ := newRequestStore(t)
	tk, err := st.CreateTicket(model.Ticket{
		Project:  "tillr",
		Kind:     "task",
		Title:    "Please approve",
		Reporter: "participant:qa-bot",
		Request: &model.HumanRequest{Type: model.RequestTypeApproval, Requester: "participant:qa-bot",
			FiledAt: time.Now().UTC(), LatestOutcome: model.OutcomeGranted},
	})
	if err != nil {
		t.Fatal(err)
	}
	if tk.Request == nil || tk.Request.LatestOutcome != "" {
		t.Fatalf("CreateTicket returned latest_outcome %+v, want empty", tk.Request)
	}
	got, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Request == nil || got.Request.LatestOutcome != "" {
		t.Fatalf("GetTicket latest_outcome = %+v, want empty", got.Request)
	}
}

func TestUpdateCallbacksCannotChangeReturnedAttachments(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	_, c, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "m", Body: "ok", Response: respond(model.OutcomeRefused)}, false, nil)
	if err != nil {
		t.Fatal(err)
	}

	// UpdateTicket: callback clears the request and fabricates an outcome.
	got, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error {
		t.Request = &model.HumanRequest{Type: model.RequestTypeApproval, Requester: "x", LatestOutcome: model.OutcomeGranted}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Request == nil || got.Request.LatestOutcome != model.OutcomeRefused || got.Request.Requester != "participant:qa-bot" {
		t.Fatalf("UpdateTicket returned request %+v, want canonical refused", got.Request)
	}

	// UpdateComment: callback replaces the response and clears the request on the ticket path.
	ticket, cc, err := st.UpdateComment(tk.ID, c.ID, func(c *model.Comment) error {
		c.Body = "edited"
		c.Response = &model.RequestResponse{Outcome: model.OutcomeGranted}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if cc.Response == nil || cc.Response.Outcome != model.OutcomeRefused {
		t.Fatalf("UpdateComment returned response %+v, want canonical refused", cc.Response)
	}
	if ticket.Request == nil || ticket.Request.LatestOutcome != model.OutcomeRefused {
		t.Fatalf("UpdateComment returned request %+v, want canonical refused", ticket.Request)
	}
	again, comments, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Request.LatestOutcome != model.OutcomeRefused || comments[len(comments)-1].Response.Outcome != model.OutcomeRefused {
		t.Fatalf("canonical records changed: %+v / %+v", again.Request, comments)
	}
}

func TestExternalDefaultsSidecarIsReadButNeverWrittenByUpdateProject(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "tillr", DisplayName: "tillr"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	sidecar := filepath.Join(dir, "tillr", "external-defaults.yaml")
	body := []byte("consider: hold\nrepair: verified\n")
	if err := os.WriteFile(sidecar, body, 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := st.GetProject("tillr")
	if err != nil {
		t.Fatalf("GetProject: %v", err)
	}
	if p.ExternalDefaults == nil || p.ExternalDefaults.Consider != "hold" || p.ExternalDefaults.Repair != "verified" || p.ExternalDefaultsErr != "" {
		t.Fatalf("ExternalDefaults = %+v err=%q", p.ExternalDefaults, p.ExternalDefaultsErr)
	}

	if _, err := st.UpdateProject("tillr", func(p *model.Project) error {
		p.DisplayName = "Tillr Renamed"
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject: %v", err)
	}
	got, err := os.ReadFile(sidecar)
	if err != nil || string(got) != string(body) {
		t.Fatalf("external-defaults.yaml changed: %q err=%v", got, err)
	}
	projYAML, err := os.ReadFile(filepath.Join(dir, "tillr", "project.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(projYAML), "external_defaults") || strings.Contains(string(projYAML), "consider") {
		t.Fatalf("project.yaml gained external defaults:\n%s", projYAML)
	}
}

func TestMalformedExternalDefaultsSidecarKeepsProjectListed(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "tillr", DisplayName: "tillr"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tillr", "external-defaults.yaml"), []byte("consider: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	projects, err := st.ListProjects()
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	var found *model.Project
	for i := range projects {
		if projects[i].Slug == "tillr" {
			found = &projects[i]
		}
	}
	if found == nil {
		t.Fatal("malformed external-defaults.yaml hid the project")
	}
	if found.ExternalDefaults != nil || !strings.Contains(found.ExternalDefaultsErr, "external-defaults.yaml") {
		t.Fatalf("ExternalDefaults = %+v err=%q", found.ExternalDefaults, found.ExternalDefaultsErr)
	}
}

func TestDefectVerificationSidecarSurvivesTicketWrites(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	for _, slug := range []string{"tillr", "polyclav"} {
		if _, err := st.AdoptProject(model.Project{Slug: slug, DisplayName: slug, IDPrefix: strings.ToUpper(slug[:2])}); err != nil {
			t.Fatalf("AdoptProject %s: %v", slug, err)
		}
	}
	created, err := st.CreateTicket(model.Ticket{
		Project:  "tillr",
		Kind:     "bug",
		Title:    "Build fails on empty config",
		Reporter: "project:consumer/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	if rec, err := st.GetDefectVerification(created.ID); err != nil || rec != nil {
		t.Fatalf("absent record = %+v err=%v, want nil nil", rec, err)
	}
	want := model.DefectVerification{
		ExpectedBehavior: "empty config loads with defaults",
		Reproduction:     "write an empty config.yaml and run serve",
		VerifiedBy:       "verifier",
		VerifiedAt:       time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC),
	}
	if err := st.SetDefectVerification(created.ID, want); err != nil {
		t.Fatalf("SetDefectVerification: %v", err)
	}
	if err := st.SetDefectVerification(created.ID, model.DefectVerification{Reproduction: "x"}); err == nil {
		t.Fatal("SetDefectVerification accepted a record without expected_behavior")
	}
	assertRecord := func(stage, id string) {
		t.Helper()
		got, err := st.GetDefectVerification(id)
		if err != nil || got == nil {
			t.Fatalf("%s: GetDefectVerification(%s) = %+v err=%v", stage, id, got, err)
		}
		if got.ExpectedBehavior != want.ExpectedBehavior || got.Reproduction != want.Reproduction ||
			got.VerifiedBy != want.VerifiedBy || !got.VerifiedAt.Equal(want.VerifiedAt) {
			t.Fatalf("%s: record = %+v, want %+v", stage, got, want)
		}
	}
	findSidecar := func(project string) string {
		t.Helper()
		matches, err := filepath.Glob(filepath.Join(dir, project, "*", "defect-verification.md"))
		if err != nil || len(matches) != 1 {
			t.Fatalf("defect-verification.md under %s: %v err=%v", project, matches, err)
		}
		return matches[0]
	}
	sidecarBytes := func(project string) []byte {
		t.Helper()
		b, err := os.ReadFile(findSidecar(project))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	assertRecord("after set", created.ID)
	before := sidecarBytes("tillr")

	if _, err := st.UpdateTicket(created.ID, func(tk *model.Ticket) error {
		tk.Title = "Build fails on an empty config file"
		return nil
	}); err != nil {
		t.Fatalf("UpdateTicket: %v", err)
	}
	if got := sidecarBytes("tillr"); string(got) != string(before) {
		t.Fatalf("ticket update changed defect-verification.md")
	}
	assertRecord("after update", created.ID)

	// Simulate a pre-tg-3 rewrite of ticket.md through marshalTicketMarkdown alone.
	cur, _, err := st.GetTicket(created.ID)
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	md, err := marshalTicketMarkdown(cur)
	if err != nil {
		t.Fatalf("marshalTicketMarkdown: %v", err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(findSidecar("tillr")), "ticket.md"), md, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := sidecarBytes("tillr"); string(got) != string(before) {
		t.Fatalf("pre-tg-3 rewrite changed defect-verification.md")
	}
	assertRecord("after pre-tg-3 rewrite", created.ID)

	if _, err := st.UpdateTicket(created.ID, func(tk *model.Ticket) error {
		tk.Slug = "empty-config-build-failure"
		return nil
	}); err != nil {
		t.Fatalf("UpdateTicket slug: %v", err)
	}
	assertRecord("after slug rename", created.ID)

	oldID, moved, _, err := st.MoveTicket(created.ID, "polyclav")
	if err != nil {
		t.Fatalf("MoveTicket: %v", err)
	}
	if got := sidecarBytes("polyclav"); string(got) != string(before) {
		t.Fatalf("move changed defect-verification.md")
	}
	assertRecord("after move", moved.ID)
	assertRecord("after move via alias", oldID)

	if err := st.ClearDefectVerification(moved.ID); err != nil {
		t.Fatalf("ClearDefectVerification: %v", err)
	}
	if got, err := st.GetDefectVerification(moved.ID); err != nil || got != nil {
		t.Fatalf("after clear = %+v err=%v, want nil nil", got, err)
	}
	if err := st.ClearDefectVerification(moved.ID); err != nil {
		t.Fatalf("second ClearDefectVerification: %v", err)
	}
}

// writeRawTicket writes ticket.md for t into <root>/<project>/<dirName>, bypassing store validation.
func writeRawTicket(t *testing.T, root, project, dirName string, tk model.Ticket) {
	t.Helper()
	dir := filepath.Join(root, project, dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	data, err := marshalTicketMarkdown(tk)
	if err != nil {
		t.Fatalf("marshal %s: %v", dirName, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ticket.md"), data, 0o644); err != nil {
		t.Fatalf("write %s: %v", dirName, err)
	}
}

// probeGraph captures the locked dependency graph from a checked create that always refuses,
// so the probe leaves no disk artifacts.
func probeGraph(t *testing.T, st *MarkdownStore) *DependencyGraph {
	t.Helper()
	var g *DependencyGraph
	errProbe := errors.New("probe")
	_, err := st.CreateTicketChecked(model.Ticket{Project: "tillr", Title: "probe"}, func(gg *DependencyGraph, _ *model.Ticket) error {
		g = gg
		return errProbe
	})
	if !errors.Is(err, errProbe) {
		t.Fatalf("probe: want refusal, got %v", err)
	}
	if g == nil {
		t.Fatal("probe: graph not captured")
	}
	return g
}

func TestNextSequenceReservesMovedFromAlias(t *testing.T) {
	st, _ := newRequestStore(t)
	for i := 0; i < 2; i++ {
		if _, err := st.CreateTicket(model.Ticket{Project: "tillr", Title: fmt.Sprintf("t%d", i)}); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	// Move TILLR-2 out; its moved-from alias must keep the number reserved in tillr.
	if _, _, _, err := st.MoveTicket("TILLR-2", model.InboxProject); err != nil {
		t.Fatalf("move: %v", err)
	}
	tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Title: "after"})
	if err != nil {
		t.Fatalf("create after move: %v", err)
	}
	if tk.ID != "TILLR-3" {
		t.Fatalf("want TILLR-3 (TILLR-2 reserved as alias), got %s", tk.ID)
	}
}

func TestNextSequenceReservesDependsOnWithoutProjectDir(t *testing.T) {
	st, root := newRequestStore(t)
	// Inbox directory does not exist yet; a readable depends_on names INBOX-1.
	writeRawTicket(t, root, "tillr", "TILLR-1-a", model.Ticket{ID: "TILLR-1", Project: "tillr", Slug: "a", Title: "a", DependsOn: []string{"INBOX-1"}})
	if _, err := os.Stat(filepath.Join(root, model.InboxProject)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("inbox dir should not exist yet, stat err=%v", err)
	}
	tk, err := st.CreateTicket(model.Ticket{Title: "inbox first"})
	if err != nil {
		t.Fatalf("create inbox: %v", err)
	}
	if tk.ID != "INBOX-2" {
		t.Fatalf("want INBOX-2 (INBOX-1 named by depends_on), got %s", tk.ID)
	}
}

func TestNextSequenceReservesDependsOnAlongsideOrphanDir(t *testing.T) {
	st, root := newRequestStore(t)
	writeRawTicket(t, root, "tillr", "TILLR-1-a", model.Ticket{ID: "TILLR-1", Project: "tillr", Slug: "a", Title: "a", DependsOn: []string{"TILLR-3"}})
	if err := os.MkdirAll(filepath.Join(root, "tillr", "TILLR-2-orphan"), 0o755); err != nil {
		t.Fatal(err)
	}
	tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Title: "next"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if tk.ID != "TILLR-4" {
		t.Fatalf("want TILLR-4 (orphan dir 2, depends_on 3 reserved), got %s", tk.ID)
	}
}

func TestOrdinaryWritesIgnoreUnreadableTicket(t *testing.T) {
	st, root := newRequestStore(t)
	if _, err := st.AdoptProject(model.Project{Slug: "other", DisplayName: "other"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(model.Ticket{Project: "tillr", Title: "good"}); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(root, "other", "OTHER-1-bad")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "ticket.md"), []byte("---\n: : not yaml [\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateTicket(model.Ticket{Project: "tillr", Title: "second"}); err != nil {
		t.Fatalf("ordinary create blocked by unrelated unreadable ticket: %v", err)
	}
	if _, _, _, err := st.MoveTicket("TILLR-1", "inbox"); err != nil {
		t.Fatalf("move blocked by unrelated unreadable ticket: %v", err)
	}
}

func TestDependencyGraphResolveAndHasPath(t *testing.T) {
	st, root := newRequestStore(t)
	writeRawTicket(t, root, "tillr", "TILLR-1-a", model.Ticket{ID: "TILLR-1", Project: "tillr", Slug: "a", Title: "a", Aliases: []string{"OLD-9"}, DependsOn: []string{"TILLR-2"}})
	writeRawTicket(t, root, "tillr", "TILLR-2-b", model.Ticket{ID: "TILLR-2", Project: "tillr", Slug: "b", Title: "b", DependsOn: []string{"TILLR-3"}})
	writeRawTicket(t, root, "tillr", "TILLR-3-c", model.Ticket{ID: "TILLR-3", Project: "tillr", Slug: "c", Title: "c", DependsOn: []string{"TILLR-1"}})
	writeRawTicket(t, root, "tillr", "TILLR-4-d", model.Ticket{ID: "TILLR-4", Project: "tillr", Slug: "d", Title: "d", Aliases: []string{"DUP-1"}})
	writeRawTicket(t, root, "tillr", "TILLR-5-e", model.Ticket{ID: "TILLR-5", Project: "tillr", Slug: "e", Title: "e", Aliases: []string{"DUP-1"}})
	writeRawTicket(t, root, "tillr", "TILLR-6-f", model.Ticket{ID: "TILLR-6", Project: "tillr", Slug: "f", Title: "f", DependsOn: []string{"TILLR-4"}})
	writeRawTicket(t, root, "tillr", "TILLR-7-g", model.Ticket{ID: "TILLR-7", Project: "tillr", Slug: "g", Title: "g", DependsOn: []string{"TILLR-6", "TILLR-4"}})
	// Empty orphan directory holding a number: never resolvable as a ticket.
	if err := os.MkdirAll(filepath.Join(root, "tillr", "TILLR-8-empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	g := probeGraph(t, st)

	cases := []struct {
		raw    string
		want   string
		status model.DependencyResolution
	}{
		{"TILLR-2", "TILLR-2", model.ResolutionResolved},
		{" tillr-2 ", "TILLR-2", model.ResolutionResolved},
		{"OLD-9", "TILLR-1", model.ResolutionResolved},
		{"DUP-1", "", model.ResolutionAmbiguous},
		{"TILLR-8", "", model.ResolutionDangling},
		{"NOPE-1", "", model.ResolutionDangling},
	}
	for _, c := range cases {
		got, status, _ := g.Resolve(c.raw)
		if got != c.want || status != c.status {
			t.Errorf("Resolve(%q) = (%q,%s), want (%q,%s)", c.raw, got, status, c.want, c.status)
		}
	}
	if !g.HasPath("TILLR-7", "TILLR-4") {
		t.Error("diamond: TILLR-7 -> TILLR-4 (direct and via TILLR-6) must be reachable")
	}
	if g.HasPath("TILLR-7", "TILLR-2") {
		t.Error("TILLR-2 is not reachable from TILLR-7")
	}
	if !g.HasPath("TILLR-1", "TILLR-1") {
		t.Error("HasPath(x, x) must be true")
	}
	if !g.HasPath("TILLR-1", "TILLR-3") {
		t.Error("direct+multi-hop path TILLR-1 -> TILLR-2 -> TILLR-3 missing")
	}
	// Legacy cycle 1 -> 2 -> 3 -> 1 must terminate; TILLR-6 is not reachable from TILLR-4.
	if g.HasPath("TILLR-4", "TILLR-6") {
		t.Error("TILLR-4 has no outgoing links; TILLR-6 must be unreachable")
	}
	if g.HasPath("TILLR-6", "TILLR-5") {
		t.Error("unrelated TILLR-5 must be unreachable")
	}
}

func TestDependencyGraphMembershipMatchesLoadAll(t *testing.T) {
	st, root := newRequestStore(t)
	writeRawTicket(t, root, "tillr", "TILLR-1-a", model.Ticket{ID: "TILLR-1", Project: "tillr", Slug: "a", Title: "a", Aliases: []string{"OLD-1"}})
	// Holder of OLD-1 is an alias; a dangling symlink ticket.md is skipped by LoadAll and the graph.
	bad := filepath.Join(root, "tillr", "TILLR-2-link")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(bad, "missing-target.md"), filepath.Join(bad, "ticket.md")); err != nil {
		t.Fatal(err)
	}
	// Malformed sidecars in an unrelated ticket must not fail the dependency scan.
	writeRawTicket(t, root, "tillr", "TILLR-3-c", model.Ticket{ID: "TILLR-3", Project: "tillr", Slug: "c", Title: "c"})
	cdir := filepath.Join(root, "tillr", "TILLR-3-c", "comments")
	if err := os.MkdirAll(cdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cdir, "bad.md"), []byte("not frontmatter"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tillr", "TILLR-3-c", "request.yaml"), []byte(": [bad"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := probeGraph(t, st)
	if got, status, _ := g.Resolve("OLD-1"); got != "TILLR-1" || status != model.ResolutionResolved {
		t.Fatalf("OLD-1 should resolve to holder TILLR-1, got (%q,%s)", got, status)
	}
	if got, status, _ := g.Resolve("TILLR-2"); got != "" || status != model.ResolutionDangling {
		t.Fatalf("broken-symlink ticket must not be resolvable, got (%q,%s)", got, status)
	}
}

func TestCheckedWritesFailClosedOnMalformedTicket(t *testing.T) {
	st, root := newRequestStore(t)
	good, err := st.CreateTicket(model.Ticket{Project: "tillr", Title: "good"})
	if err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(root, "tillr", "TILLR-9-bad")
	if err := os.MkdirAll(bad, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bad, "ticket.md"), []byte("---\n: : not yaml [\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(root, "tillr", good.DisplayID(), "ticket.md"))
	if err != nil {
		t.Fatal(err)
	}

	// Checked create into a fresh project directory must refuse without creating it, even with no check.
	if _, err := st.CreateTicketChecked(model.Ticket{Title: "inbox"}, nil); err == nil {
		t.Fatal("checked create with nil check must fail closed on malformed ticket.md")
	}
	if _, err := os.Stat(filepath.Join(root, model.InboxProject)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("refused checked create left inbox dir, stat err=%v", err)
	}
	if _, err := st.CreateTicketChecked(model.Ticket{Project: "tillr", Title: "x"}, func(*DependencyGraph, *model.Ticket) error { return nil }); err == nil {
		t.Fatal("checked create must fail closed on malformed ticket.md")
	}
	if _, err := st.UpdateTicketChecked(good.ID, func(_ *DependencyGraph, tk *model.Ticket) error {
		tk.Title = "changed"
		return nil
	}); err == nil {
		t.Fatal("checked update must fail closed on malformed ticket.md")
	}
	if _, _, _, err := st.ResolveDependencyRef("TILLR-1"); err == nil {
		t.Fatal("ResolveDependencyRef must fail closed on malformed ticket.md")
	}
	after, err := os.ReadFile(filepath.Join(root, "tillr", good.DisplayID(), "ticket.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("refused checked update changed ticket.md")
	}
}

func TestCheckedRefusalLeavesNoArtifacts(t *testing.T) {
	st, root := newRequestStore(t)
	refuse := errors.New("refused")
	_, err := st.CreateTicketChecked(model.Ticket{Title: "inbox refused"}, func(*DependencyGraph, *model.Ticket) error { return refuse })
	if !errors.Is(err, refuse) {
		t.Fatalf("want refusal, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, model.InboxProject)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("refused create left inbox dir, stat err=%v", err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 1 {
		t.Fatalf("refused create left store artifacts: %v", entries)
	}

	tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Title: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateTicketChecked(tk.ID, func(_ *DependencyGraph, t *model.Ticket) error {
		t.Title = "mutated"
		return refuse
	}); !errors.Is(err, refuse) {
		t.Fatalf("want update refusal, got %v", err)
	}
	got, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "keep" {
		t.Fatalf("refused update persisted title %q", got.Title)
	}
}

func TestMovePreservesDeclarationsAndDependents(t *testing.T) {
	st, root := newRequestStore(t)
	decl := model.DependencyDeclaration{Target: "TILLR-2", Project: "tillr", Principal: "p", Actor: "a", DeclaredAt: time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)}
	writeRawTicket(t, root, "tillr", "TILLR-1-a", model.Ticket{ID: "TILLR-1", Project: "tillr", Slug: "a", Title: "a", DependsOn: []string{"TILLR-2"}, DependencyDeclarations: []model.DependencyDeclaration{decl}})
	writeRawTicket(t, root, "tillr", "TILLR-2-b", model.Ticket{ID: "TILLR-2", Project: "tillr", Slug: "b", Title: "b"})
	dependentPath := filepath.Join(root, "tillr", "TILLR-1-a", "ticket.md")
	before, err := os.ReadFile(dependentPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.MoveTicket("TILLR-2", model.InboxProject); err != nil {
		t.Fatalf("move: %v", err)
	}
	after, err := os.ReadFile(dependentPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("move rewrote dependent ticket.md")
	}
	moved, _, err := st.GetTicket("INBOX-1")
	if err != nil {
		t.Fatalf("GetTicket moved: %v", err)
	}
	if len(moved.DependencyDeclarations) != 0 {
		// Declarations on the dependent are unchanged; the moved ticket carries none of its own.
		t.Fatalf("moved ticket gained declarations: %+v", moved.DependencyDeclarations)
	}
	dep, _, err := st.GetTicket("TILLR-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(dep.DependencyDeclarations) != 1 || dep.DependencyDeclarations[0].Target != "TILLR-2" {
		t.Fatalf("dependent declarations changed: %+v", dep.DependencyDeclarations)
	}
}

func TestLifecycleSubscriptionSidecar(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha", DisplayName: "Alpha"}); err != nil {
		t.Fatalf("adopt alpha: %v", err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "beta", DisplayName: "Beta"}); err != nil {
		t.Fatalf("adopt beta: %v", err)
	}
	tk, err := st.CreateTicket(model.Ticket{Project: "alpha", Kind: "task", Title: "Sub target", Reporter: "human:matt"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	mdPath := filepath.Join(dir, "alpha")
	entries, _ := os.ReadDir(mdPath)
	var ticketDir string
	for _, e := range entries {
		if e.IsDir() {
			ticketDir = filepath.Join(mdPath, e.Name())
		}
	}
	before, err := os.ReadFile(filepath.Join(ticketDir, "ticket.md"))
	if err != nil {
		t.Fatalf("read ticket.md: %v", err)
	}
	pinned := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(ticketDir, "ticket.md"), pinned, pinned); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	assertTicketMarkdownPristine := func(stage string) {
		t.Helper()
		info, err := os.Stat(filepath.Join(ticketDir, "ticket.md"))
		if err != nil {
			t.Fatalf("stat ticket.md after %s: %v", stage, err)
		}
		if !info.ModTime().Equal(pinned) {
			t.Fatalf("%s rewrote ticket.md (mtime %v)", stage, info.ModTime())
		}
	}

	assertTicketMarkdownPristine("create")
	if _, _, err := st.SetLifecycleSubscription(tk.ID, model.LifecycleSubscription{Project: "beta", Transitions: []string{"declined", "fulfill"}, Subscriber: "participant:beta-bot"}); err != nil {
		t.Fatalf("SetLifecycleSubscription: %v", err)
	}
	if _, _, err := st.SetLifecycleSubscription(tk.ID, model.LifecycleSubscription{Project: "inbox", Transitions: []string{"all"}}); err == nil {
		t.Fatal("inbox subscription must be refused")
	}
	_, subs, err := st.ListLifecycleSubscriptions(tk.ID)
	if err != nil || len(subs) != 1 || subs[0].Project != "beta" || !slices.Equal(subs[0].Transitions, []string{"declined", "fulfilled"}) {
		t.Fatalf("list = %+v, %v", subs, err)
	}
	created := subs[0].CreatedAt

	if _, _, err := st.SetLifecycleSubscription(tk.ID, model.LifecycleSubscription{Project: "beta", Transitions: []string{"all"}}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	assertTicketMarkdownPristine("replace")
	_, subs, _ = st.ListLifecycleSubscriptions(tk.ID)
	if len(subs) != 1 || !slices.Equal(subs[0].Transitions, []string{"all"}) || !subs[0].CreatedAt.Equal(created) {
		t.Fatalf("replace result = %+v", subs)
	}

	after, _ := os.ReadFile(filepath.Join(ticketDir, "ticket.md"))
	if !bytes.Equal(before, after) {
		t.Fatal("subscribing modified ticket.md")
	}

	if _, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error { t.Title = "Renamed"; return nil }); err != nil {
		t.Fatalf("UpdateTicket: %v", err)
	}
	if err := os.Chtimes(filepath.Join(ticketDir, "ticket.md"), pinned, pinned); err != nil {
		t.Fatalf("re-pin chtimes: %v", err)
	}
	bundles, err := st.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	var found bool
	for _, b := range bundles {
		if b.Ticket.ID == tk.ID {
			found = len(b.Subscriptions) == 1 && b.Subscriptions[0].Project == "beta"
		}
	}
	if !found {
		t.Fatal("LoadAll did not surface subscriptions after update")
	}

	_, removed, err := st.RemoveLifecycleSubscription(tk.ID, "beta")
	if err != nil || !removed {
		t.Fatalf("remove: %v %v", removed, err)
	}
	assertTicketMarkdownPristine("remove")
	_, removed, err = st.RemoveLifecycleSubscription(tk.ID, "beta")
	if err != nil || removed {
		t.Fatalf("second remove should be idempotent: %v %v", removed, err)
	}
	if _, err := os.Stat(filepath.Join(ticketDir, subscriptionsFileName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("empty sidecar should be removed, stat err=%v", err)
	}
}

func TestLifecycleSubscriptionsSurviveMoveAndStayIsolated(t *testing.T) {
	st, root := newRequestStore(t)
	writeRawTicket(t, root, "tillr", "TILLR-1-a", model.Ticket{ID: "TILLR-1", Project: "tillr", Slug: "a", Title: "a", DependsOn: []string{"TILLR-2"}})
	writeRawTicket(t, root, "tillr", "TILLR-2-b", model.Ticket{ID: "TILLR-2", Project: "tillr", Slug: "b", Title: "b"})
	depPath := filepath.Join(root, "tillr", "TILLR-1-a", "ticket.md")
	depBefore, err := os.ReadFile(depPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.SetLifecycleSubscription("TILLR-2", model.LifecycleSubscription{Project: "tillr", Transitions: []string{"fulfilled"}}); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if depAfter, _ := os.ReadFile(depPath); string(depAfter) != string(depBefore) {
		t.Fatal("subscribing rewrote the dependent ticket.md")
	}

	if _, _, _, err := st.MoveTicket("TILLR-2", model.InboxProject); err != nil {
		t.Fatalf("move: %v", err)
	}
	id, subs, err := st.ListLifecycleSubscriptions("TILLR-2")
	if err != nil || id != "INBOX-1" || len(subs) != 1 || subs[0].Project != "tillr" {
		t.Fatalf("moved-from alias list = %q %+v %v; want INBOX-1 with the subscription", id, subs, err)
	}
	if id, removed, err := st.RemoveLifecycleSubscription("TILLR-2", "tillr"); err != nil || !removed || id != "INBOX-1" {
		t.Fatalf("moved-from alias remove = %q %v %v", id, removed, err)
	}

	// An orphan sidecar (no ticket.md) must be ignored by scans and never addressable.
	orphan := filepath.Join(root, "tillr", "TILLR-9-orphan")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphan, subscriptionsFileName), []byte("subscriptions:\n  - project: tillr\n    transitions: [all]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bundles, err := st.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll with orphan sidecar: %v", err)
	}
	for _, b := range bundles {
		if b.Ticket.ID == "TILLR-9" || len(b.Subscriptions) != 0 && b.Ticket.ID == "" {
			t.Fatalf("orphan sidecar surfaced in LoadAll: %+v", b)
		}
	}
	if _, _, err := st.ListLifecycleSubscriptions("TILLR-9"); err == nil {
		t.Fatal("orphan ticket must not be addressable for subscriptions")
	}
	if _, _, err := st.RemoveLifecycleSubscription("TILLR-9", "tillr"); err == nil {
		t.Fatal("orphan ticket must not be mutable through remove")
	}
	if _, err := os.Stat(filepath.Join(orphan, subscriptionsFileName)); err != nil {
		t.Fatalf("orphan sidecar must be untouched: %v", err)
	}

	// A malformed sidecar must not block the locked dependency-graph load.
	if err := os.WriteFile(filepath.Join(root, "tillr", "TILLR-1-a", subscriptionsFileName), []byte("subscriptions: [unclosed"), 0o644); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	_, gerr := st.loadDependencyGraphLocked()
	st.mu.Unlock()
	if gerr != nil {
		t.Fatalf("malformed subscriptions.yaml blocked loadDependencyGraphLocked: %v", gerr)
	}
}

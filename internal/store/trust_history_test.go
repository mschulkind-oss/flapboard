package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func trustReq(newTrust string) model.TrustChange {
	return model.TrustChange{
		NewTrust:  newTrust,
		ActorKind: model.TrustActorHuman,
		Actor:     "human:cookie",
		Reason:    "reviewed the source",
	}
}

func TestChangeTicketTrustRecordsHistoryAndSurvivesLoadAll(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)

	upd, rec, err := st.ChangeTicketTrust(tk.ID, trustReq(model.TrustTrusted))
	if err != nil {
		t.Fatalf("ChangeTicketTrust: %v", err)
	}
	if upd.Trust != model.TrustTrusted {
		t.Fatalf("trust = %q, want trusted", upd.Trust)
	}
	if rec.TargetKind != model.TrustTargetTicket || rec.NewTrust != model.TrustTrusted || rec.Reason != "reviewed the source" {
		t.Fatalf("unexpected record: %+v", rec)
	}
	if rec.OldTrust != tk.EffectiveTrust() {
		t.Fatalf("old_trust = %q, want %q", rec.OldTrust, tk.EffectiveTrust())
	}

	entries, err := os.ReadDir(filepath.Join(dir, "tillr", filepath.Base(findTicketDirForTest(t, dir, tk.ID))))
	if err != nil {
		t.Fatal(err)
	}
	var sawHistory bool
	for _, e := range entries {
		if e.Name() == trustHistoryDir && e.IsDir() {
			sawHistory = true
		}
	}
	if !sawHistory {
		t.Fatal("trust-history directory not created")
	}

	// Canonical history must survive a fresh scan: this is what reindex consumes.
	st2, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	bundles, err := st2.LoadAll()
	if err != nil {
		t.Fatalf("LoadAll: %v", err)
	}
	var got []model.TrustChange
	for _, b := range bundles {
		if b.Ticket.ID == tk.ID {
			got = b.TrustHistory
		}
	}
	if len(got) != 1 || got[0] != rec {
		t.Fatalf("LoadAll trust history = %+v, want [%+v]", got, rec)
	}
}

func TestChangeCommentTrustLeavesTicketFileAlone(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	_, c, err := st.AddComment(tk.ID, "participant:qa-bot", "looks plausible", "")
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	before, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}

	ticket, got, rec, err := st.ChangeCommentTrust(tk.ID, c.ID, trustReq(model.TrustUntrusted))
	if err != nil {
		t.Fatalf("ChangeCommentTrust: %v", err)
	}
	if got.Trust != model.TrustUntrusted || rec.TargetKind != model.TrustTargetComment || rec.CommentID != model.NormalizeCommentID(c.ID) {
		t.Fatalf("comment=%+v rec=%+v", got, rec)
	}
	if ticket.Trust != before.Trust || ticket.UpdatedAt != before.UpdatedAt {
		t.Fatalf("ticket changed: before=%+v after=%+v", before, ticket)
	}
	hist, err := st.ListTrustHistory(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 1 || hist[0].ID != rec.ID {
		t.Fatalf("ListTrustHistory = %+v", hist)
	}
}

func TestTrustChangeRejectsNoopAndInvalidLevel(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if _, _, err := st.ChangeTicketTrust(tk.ID, trustReq("sideways")); err == nil {
		t.Fatal("invalid trust accepted")
	}
	if _, _, err := st.ChangeTicketTrust(tk.ID, trustReq(model.TrustTrusted)); err != nil {
		t.Fatalf("first change: %v", err)
	}
	if _, _, err := st.ChangeTicketTrust(tk.ID, trustReq(model.TrustTrusted)); !errors.Is(err, ErrTrustUnchanged) {
		t.Fatalf("no-op change err = %v, want ErrTrustUnchanged", err)
	}
	hist, err := st.ListTrustHistory(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 1 {
		t.Fatalf("rejected changes left history: %+v", hist)
	}
}

func TestReadTrustHistoryFailsClosedOnMalformedFile(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if _, _, err := st.ChangeTicketTrust(tk.ID, trustReq(model.TrustPeer)); err != nil {
		t.Fatal(err)
	}
	ticketDir := findTicketDirForTest(t, dir, tk.ID)
	histDir := filepath.Join(ticketDir, trustHistoryDir)
	entries, err := os.ReadDir(histDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("history entries = %v err=%v", entries, err)
	}
	bad := filepath.Join(histDir, entries[0].Name())
	if err := os.WriteFile(bad, []byte("---\nid: nope\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ListTrustHistory(tk.ID); err == nil || !strings.Contains(err.Error(), entries[0].Name()) {
		t.Fatalf("malformed history err = %v, want failure naming the file", err)
	}
}

// findTicketDirForTest returns the absolute ticket directory for a canonical ID.
func findTicketDirForTest(t *testing.T, root, id string) string {
	t.Helper()
	projDirs, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range projDirs {
		tds, err := os.ReadDir(filepath.Join(root, p.Name()))
		if err != nil {
			continue
		}
		for _, td := range tds {
			if strings.HasPrefix(td.Name(), id+"-") || td.Name() == id {
				return filepath.Join(root, p.Name(), td.Name())
			}
		}
	}
	t.Fatalf("ticket dir for %s not found", id)
	return ""
}

func trustHistoryFiles(t *testing.T, ticketDir string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(ticketDir, trustHistoryDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			names = append(names, e.Name())
		}
	}
	return names
}

func TestTrustChangeTicketFaultRollsBackHistory(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	ticketDir := findTicketDirForTest(t, dir, tk.ID)
	before, err := os.ReadFile(filepath.Join(ticketDir, "ticket.md"))
	if err != nil {
		t.Fatal(err)
	}

	failMarkdownWrites(t)
	if _, _, err := st.ChangeTicketTrust(tk.ID, trustReq(model.TrustTrusted)); err == nil {
		t.Fatal("ChangeTicketTrust succeeded despite injected ticket.md failure")
	}
	markdownWriteFault = func(string) error { return nil }

	if files := trustHistoryFiles(t, ticketDir); len(files) != 0 {
		t.Fatalf("pending history survived fault: %v", files)
	}
	after, err := os.ReadFile(filepath.Join(ticketDir, "ticket.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("ticket.md changed despite fault")
	}
}

func TestTrustChangeCommentFaultRollsBackHistory(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	_, c, err := st.AddComment(tk.ID, "participant:qa-bot", "looks plausible", "")
	if err != nil {
		t.Fatal(err)
	}
	ticketDir := findTicketDirForTest(t, dir, tk.ID)
	commentFiles, _ := filepath.Glob(filepath.Join(ticketDir, "comments", "*.md"))
	if len(commentFiles) != 1 {
		t.Fatalf("comment files = %v", commentFiles)
	}
	before, err := os.ReadFile(commentFiles[0])
	if err != nil {
		t.Fatal(err)
	}

	failMarkdownWrites(t)
	if _, _, _, err := st.ChangeCommentTrust(tk.ID, c.ID, trustReq(model.TrustUntrusted)); err == nil {
		t.Fatal("ChangeCommentTrust succeeded despite injected comment write failure")
	}
	markdownWriteFault = func(string) error { return nil }

	if files := trustHistoryFiles(t, ticketDir); len(files) != 0 {
		t.Fatalf("pending history survived fault: %v", files)
	}
	after, err := os.ReadFile(commentFiles[0])
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("comment file changed despite fault")
	}
}

func TestTrustChangeNoopCreatesNoHistoryDirectory(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if _, err := st.UpdateTicket(tk.ID, func(cur *model.Ticket) error {
		cur.Trust = model.TrustTrusted
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ticketDir := findTicketDirForTest(t, dir, tk.ID)
	if _, _, err := st.ChangeTicketTrust(tk.ID, trustReq(model.TrustTrusted)); !errors.Is(err, ErrTrustUnchanged) {
		t.Fatalf("no-op err = %v, want ErrTrustUnchanged", err)
	}
	if _, err := os.Stat(filepath.Join(ticketDir, trustHistoryDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no-op created trust-history/: %v", err)
	}
}

func TestTrustHistoryOrderedWithTruthfulOldTrustAndPreservedChangedAt(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if tk.EffectiveTrust() != "" {
		t.Fatalf("precondition: unset trust, got %q", tk.EffectiveTrust())
	}
	at := time.Date(2026, 12, 21, 14, 5, 12, 123456789, time.UTC)
	req := trustReq(model.TrustPeer)
	req.ChangedAt = at
	upd, first, err := st.ChangeTicketTrust(tk.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	if first.OldTrust != "" || !first.ChangedAt.Equal(at) {
		t.Fatalf("first record = %+v", first)
	}
	if !upd.UpdatedAt.Equal(at.Truncate(time.Second)) {
		t.Fatalf("updated_at = %v, want %v", upd.UpdatedAt, at.Truncate(time.Second))
	}
	later := trustReq(model.TrustTrusted)
	later.ChangedAt = at.Add(time.Minute)
	if _, _, err := st.ChangeTicketTrust(tk.ID, later); err != nil {
		t.Fatal(err)
	}
	hist, err := st.ListTrustHistory(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 2 || hist[0].ID != first.ID || hist[1].OldTrust != model.TrustPeer {
		t.Fatalf("history = %+v", hist)
	}
	if hist[0].SourceRef != "" || hist[0].Provenance != tk.Provenance {
		t.Fatalf("provenance/source_ref altered: %+v", hist[0])
	}
}

func TestTrustHistorySurvivesOrdinaryRewritesAndMove(t *testing.T) {
	st, dir := newRequestStore(t)
	if _, err := st.AdoptProject(model.Project{Slug: "other", DisplayName: "other"}); err != nil {
		t.Fatal(err)
	}
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	_, rec, err := st.ChangeTicketTrust(tk.ID, trustReq(model.TrustTrusted))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateTicket(tk.ID, func(cur *model.Ticket) error {
		cur.Title = "Renamed after trust change"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AddComment(tk.ID, "participant:qa-bot", "hello", ""); err != nil {
		t.Fatal(err)
	}
	oldID, moved, _, err := st.MoveTicket(tk.ID, "other")
	if err != nil {
		t.Fatalf("MoveTicket: %v", err)
	}
	if moved.Trust != model.TrustTrusted {
		t.Fatalf("moved trust = %q", moved.Trust)
	}
	hist, err := st.ListTrustHistory(moved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(hist) != 1 || hist[0].ID != rec.ID || hist[0].TicketID != oldID {
		t.Fatalf("history after move = %+v (old id %s)", hist, oldID)
	}
	bundles, err := st.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, b := range bundles {
		if b.Ticket.ID == moved.ID {
			found = len(b.TrustHistory) == 1
		}
	}
	if !found {
		t.Fatal("LoadAll lost moved ticket history")
	}
	_ = dir
}

func TestLoadAllFailsClosedOnMalformedTrustHistory(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if _, _, err := st.ChangeTicketTrust(tk.ID, trustReq(model.TrustPeer)); err != nil {
		t.Fatal(err)
	}
	histDir := filepath.Join(findTicketDirForTest(t, dir, tk.ID), trustHistoryDir)
	entries, err := os.ReadDir(histDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v err=%v", entries, err)
	}
	if err := os.WriteFile(filepath.Join(histDir, entries[0].Name()), []byte("no frontmatter"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadAll(); err == nil || !strings.Contains(err.Error(), entries[0].Name()) {
		t.Fatalf("LoadAll err = %v, want failure naming %s", err, entries[0].Name())
	}
}

package index

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func judgmentTestRec(id, action, status string, at time.Time) model.JudgmentRequest {
	rec := model.JudgmentRequest{
		ID:          id,
		Action:      action,
		Status:      model.JudgmentStatusPending,
		Requester:   "participant:worker",
		Summary:     "judgment summary",
		RequestedAt: at,
	}
	if status != model.JudgmentStatusPending {
		rec.Status = status
		rec.DecidedBy = "human:cookie"
		rec.DecidedAt = at.Add(time.Minute)
		rec.DecisionNote = "decided"
	}
	return rec
}

func openJudgmentTestIndex(t *testing.T) *Index {
	t.Helper()
	idx, err := Open(filepath.Join(t.TempDir(), "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	return idx
}

// TestJudgmentRequestsRebuildFromCanonicalSidecars proves delete-and-reindex restores every
// judgment row, pending and decided alike, from judgment-requests.yaml.
func TestJudgmentRequestsRebuildFromCanonicalSidecars(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "tillr", DisplayName: "tillr"}); err != nil {
		t.Fatal(err)
	}
	tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "task", Title: "judged", Reporter: "participant:qa-bot"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateJudgmentRequest(tk.ID, judgmentTestRec("", model.JudgmentActionBuild, model.JudgmentStatusPending, time.Now().UTC()), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateJudgmentRequest(tk.ID, judgmentTestRec("", model.JudgmentActionDesign, model.JudgmentStatusPending, time.Now().UTC().Add(time.Second)), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateJudgmentRequest(tk.ID, "JR-1", func(rec *model.JudgmentRequest, _ []model.JudgmentRequest) error {
		rec.Status = model.JudgmentStatusApproved
		rec.DecidedBy = "human:cookie"
		rec.DecidedAt = time.Now().UTC()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	canonical, err := st.GetJudgmentRequests(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(canonical) != 2 {
		t.Fatalf("canonical len = %d, want 2", len(canonical))
	}

	projects, err := st.ListProjects()
	if err != nil {
		t.Fatal(err)
	}
	bundles, err := st.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	idx := openJudgmentTestIndex(t)
	if _, _, err := idx.Rebuild(projects, bundles); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	got, err := idx.ListJudgmentRequests(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, canonical) {
		t.Fatalf("indexed judgments != canonical:\nindexed=%+v\ncanonical=%+v", got, canonical)
	}
	pending, err := idx.ListPendingJudgmentRequests([]string{"tillr"})
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Request.ID != "JR-2" || pending[0].TicketID != tk.ID || pending[0].Project != "tillr" {
		t.Fatalf("pending after reindex = %+v, want only JR-2", pending)
	}

	// Delete-and-reindex: a brand-new database built from the same canonical store is identical.
	fresh := openJudgmentTestIndex(t)
	if _, _, err := fresh.Rebuild(projects, bundles); err != nil {
		t.Fatal(err)
	}
	again, err := fresh.ListJudgmentRequests(tk.ID)
	if err != nil || !reflect.DeepEqual(again, got) {
		t.Fatalf("fresh rebuild = %+v err=%v, want %+v", again, err, got)
	}
}

// TestJudgmentRequestsLiveWritesEqualReindex proves live replacement after create and resolve
// matches what a post-reindex database holds, and that a move leaves no stale old-ID rows.
func TestJudgmentRequestsLiveWritesEqualReindex(t *testing.T) {
	idx := openJudgmentTestIndex(t)
	base := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	tk := trustTestTicket("INBOX-3")
	tk.Project = "inbox"
	if _, _, err := idx.Rebuild([]model.Project{{Slug: "inbox", IDPrefix: "INBOX"}}, []store.TicketBundle{{Ticket: tk}}); err != nil {
		t.Fatal(err)
	}

	recs := []model.JudgmentRequest{judgmentTestRec("JR-1", model.JudgmentActionBuild, model.JudgmentStatusPending, base)}
	if err := idx.ReplaceJudgmentRequests("INBOX-3", "inbox", recs); err != nil {
		t.Fatal(err)
	}
	// Live resolution replaces the full canonical history for the ticket.
	recs[0] = judgmentTestRec("JR-1", model.JudgmentActionBuild, model.JudgmentStatusApproved, base)
	if err := idx.ReplaceJudgmentRequests("INBOX-3", "inbox", recs); err != nil {
		t.Fatal(err)
	}
	live, err := idx.ListJudgmentRequests("INBOX-3")
	if err != nil {
		t.Fatal(err)
	}
	if len(live) != 1 || live[0].Status != model.JudgmentStatusApproved {
		t.Fatalf("live after resolve = %+v", live)
	}
	if pending, _ := idx.ListPendingJudgmentRequests([]string{"inbox"}); len(pending) != 0 {
		t.Fatalf("resolved request still pending: %+v", pending)
	}

	// Move INBOX-3 to TILLR-7. The canonical sidecar moves with the directory, so the index must rekey.
	moved := trustTestTicket("TILLR-7")
	moved.Project = "tillr"
	moved.Aliases = []string{"INBOX-3"}
	if _, err := idx.MoveTicketAndEvent("INBOX-3", moved, nil, model.Event{Type: "ticket.moved"}); err != nil {
		t.Fatal(err)
	}
	if old, err := idx.ListJudgmentRequests("INBOX-3"); err != nil || len(old) != 0 {
		t.Fatalf("stale old-ID rows = %+v err=%v", old, err)
	}
	afterMove, err := idx.ListJudgmentRequests("TILLR-7")
	if err != nil || !reflect.DeepEqual(afterMove, live) {
		t.Fatalf("moved rows = %+v err=%v, want %+v", afterMove, err, live)
	}

	// Equality with a post-reindex database: rebuild from the same logical state.
	fresh := openJudgmentTestIndex(t)
	post := trustTestTicket("TILLR-7")
	post.Project = "tillr"
	if _, _, err := fresh.Rebuild([]model.Project{{Slug: "tillr", IDPrefix: "TILLR"}}, []store.TicketBundle{{Ticket: post, JudgmentRequests: live}}); err != nil {
		t.Fatal(err)
	}
	reindexed, err := fresh.ListJudgmentRequests("TILLR-7")
	if err != nil || !reflect.DeepEqual(afterMove, reindexed) {
		t.Fatalf("live != reindexed: live=%+v reindexed=%+v err=%v", afterMove, reindexed, err)
	}
}

// TestPendingJudgmentRequestsDeterministicAndUncapped proves pending selection is project-scoped,
// ordered oldest-first with stable tie-breaks, and never truncated before filtering.
func TestPendingJudgmentRequestsDeterministicAndUncapped(t *testing.T) {
	idx := openJudgmentTestIndex(t)
	base := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	var bundles []store.TicketBundle
	// 60 older pending requests in "other" would starve a naive capped query for "tillr".
	for i := 0; i < 60; i++ {
		id := fmt.Sprintf("OTHER-%d", i+1)
		tk := trustTestTicket(id)
		tk.Project = "other"
		rec := judgmentTestRec("JR-1", model.JudgmentActionBuild, model.JudgmentStatusPending, base.Add(time.Duration(i)*time.Second))
		bundles = append(bundles, store.TicketBundle{Ticket: tk, JudgmentRequests: []model.JudgmentRequest{rec}})
	}
	// Two tillr requests share a timestamp: ticket ID then request ID break the tie.
	tkB := trustTestTicket("TILLR-2")
	tkB.Project = "tillr"
	tkA := trustTestTicket("TILLR-1")
	tkA.Project = "tillr"
	same := base.Add(time.Hour)
	bundles = append(bundles,
		store.TicketBundle{Ticket: tkB, JudgmentRequests: []model.JudgmentRequest{judgmentTestRec("JR-1", model.JudgmentActionDesign, model.JudgmentStatusPending, same)}},
		store.TicketBundle{Ticket: tkA, JudgmentRequests: []model.JudgmentRequest{
			judgmentTestRec("JR-1", model.JudgmentActionBuild, model.JudgmentStatusDeclined, same.Add(-time.Minute)),
			judgmentTestRec("JR-2", model.JudgmentActionBuild, model.JudgmentStatusPending, same),
		}},
	)
	if _, _, err := idx.Rebuild([]model.Project{{Slug: "tillr", IDPrefix: "TILLR"}, {Slug: "other", IDPrefix: "OTHER"}}, bundles); err != nil {
		t.Fatal(err)
	}

	tillr, err := idx.ListPendingJudgmentRequests([]string{"tillr"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tillr) != 2 || tillr[0].TicketID != "TILLR-1" || tillr[0].Request.ID != "JR-2" || tillr[1].TicketID != "TILLR-2" {
		t.Fatalf("tillr pending = %+v, want TILLR-1/JR-2 then TILLR-2/JR-1", tillr)
	}
	all, err := idx.ListPendingJudgmentRequests([]string{"other", "tillr"})
	if err != nil || len(all) != 62 {
		t.Fatalf("all pending len = %d err=%v, want 62 uncapped", len(all), err)
	}
	if all[0].Project != "other" || all[60].TicketID != "TILLR-1" {
		t.Fatalf("oldest-first order broken: first=%+v", all[0])
	}
	again, err := idx.ListPendingJudgmentRequests([]string{"other", "tillr"})
	if err != nil || !reflect.DeepEqual(all, again) {
		t.Fatal("pending listing is not deterministic")
	}
	if none, err := idx.ListPendingJudgmentRequests(nil); err != nil || len(none) != 0 {
		t.Fatalf("empty allowlist = %+v err=%v, want none", none, err)
	}
}

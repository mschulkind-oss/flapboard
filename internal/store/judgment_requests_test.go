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

func newJudgmentStore(t *testing.T) (*MarkdownStore, string, model.Ticket) {
	t.Helper()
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
	tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "bug", Title: "Empty query panics", Reporter: "project:consumer/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	return st, dir, tk
}

func newJudgmentRequest(summary string, at time.Time) model.JudgmentRequest {
	return model.JudgmentRequest{
		Action:      model.JudgmentActionBuild,
		Requester:   "participant:worker",
		Summary:     summary,
		RequestedAt: at,
	}
}

func sidecarPath(t *testing.T, dir, project string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, project, "*", judgmentRequestsFile))
	if err != nil || len(matches) != 1 {
		t.Fatalf("%s under %s: %v err=%v", judgmentRequestsFile, project, matches, err)
	}
	return matches[0]
}

func TestJudgmentRequestsRoundTripSequentialAndOldestFirst(t *testing.T) {
	st, dir, tk := newJudgmentStore(t)
	base := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	if got, err := st.GetJudgmentRequests(tk.ID); err != nil || got != nil {
		t.Fatalf("absent sidecar = %+v err=%v, want nil nil", got, err)
	}
	first, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("first", base), nil)
	if err != nil || first.ID != "JR-1" || first.Status != model.JudgmentStatusPending {
		t.Fatalf("first = %+v err=%v", first, err)
	}
	second, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("second", base.Add(time.Hour)), nil)
	if err != nil || second.ID != "JR-2" {
		t.Fatalf("second = %+v err=%v", second, err)
	}
	decided, err := st.UpdateJudgmentRequest(tk.ID, "JR-1", func(rec *model.JudgmentRequest, _ []model.JudgmentRequest) error {
		rec.Status = model.JudgmentStatusDeclined
		rec.DecidedBy = "human"
		rec.DecidedAt = base.Add(2 * time.Hour)
		rec.DecisionNote = "Not needed."
		return nil
	})
	if err != nil || decided.Status != model.JudgmentStatusDeclined {
		t.Fatalf("decide = %+v err=%v", decided, err)
	}

	// Reopen the store to prove the canonical file alone carries the history.
	reopened, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := reopened.GetJudgmentRequests(tk.ID)
	if err != nil || len(got) != 2 {
		t.Fatalf("reopened = %+v err=%v", got, err)
	}
	if got[0].ID != "JR-1" || got[0].Status != model.JudgmentStatusDeclined || got[0].DecidedBy != "human" ||
		!got[0].DecidedAt.Equal(base.Add(2*time.Hour)) || got[0].DecisionNote != "Not needed." {
		t.Fatalf("JR-1 = %+v", got[0])
	}
	if got[1].ID != "JR-2" || got[1].Status != model.JudgmentStatusPending || got[1].Summary != "second" {
		t.Fatalf("JR-2 = %+v", got[1])
	}
	if _, err := reopened.UpdateJudgmentRequest(tk.ID, "JR-9", func(*model.JudgmentRequest, []model.JudgmentRequest) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown request err = %v, want ErrNotFound", err)
	}
}

func TestJudgmentRequestIDsAreNeverReused(t *testing.T) {
	st, dir, tk := newJudgmentStore(t)
	base := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	if _, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("one", base), nil); err != nil {
		t.Fatal(err)
	}
	// Remove the sidecar's history by hand and re-add a later one; the next ID must still be
	// derived from the file's maximum, not from a recount, so JR-1 never comes back for a new record.
	path := sidecarPath(t, dir, "tillr")
	if err := os.WriteFile(path, []byte("- id: JR-5\n  action: build\n  status: pending\n  requester: participant:worker\n  summary: five\n  requested_at: \"2026-12-21T12:00:00Z\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	next, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("six", base.Add(time.Hour)), nil)
	if err != nil || next.ID != "JR-6" {
		t.Fatalf("next = %+v err=%v, want JR-6", next, err)
	}
}

func TestJudgmentCheckRefusalLeavesSidecarUntouched(t *testing.T) {
	st, dir, tk := newJudgmentStore(t)
	base := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	if _, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("one", base), nil); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(sidecarPath(t, dir, "tillr"))
	if err != nil {
		t.Fatal(err)
	}
	refused := errors.New("already pending")
	if _, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("two", base), func([]model.JudgmentRequest) error { return refused }); !errors.Is(err, refused) {
		t.Fatalf("check err = %v", err)
	}
	if _, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("   ", base), nil); err == nil {
		t.Fatal("blank summary accepted")
	}
	after, err := os.ReadFile(sidecarPath(t, dir, "tillr"))
	if err != nil || string(after) != string(before) {
		t.Fatalf("refused write changed sidecar: err=%v\n%s", err, after)
	}
}

func TestMalformedJudgmentSidecarFailsClosed(t *testing.T) {
	st, dir, tk := newJudgmentStore(t)
	if _, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("seed", time.Now().UTC()), nil); err != nil {
		t.Fatal(err)
	}
	path := sidecarPath(t, dir, "tillr")
	cases := map[string]string{
		"garbage":       "[: not yaml\n",
		"mapping":       "id: JR-1\n",
		"unknown key":   "- id: JR-1\n  action: build\n  status: pending\n  requester: r\n  summary: s\n  requested_at: \"2026-12-21T12:00:00Z\"\n  surprise: 1\n",
		"unknown act":   "- id: JR-1\n  action: ship\n  status: pending\n  requester: r\n  summary: s\n  requested_at: \"2026-12-21T12:00:00Z\"\n",
		"unknown stat":  "- id: JR-1\n  action: build\n  status: open\n  requester: r\n  summary: s\n  requested_at: \"2026-12-21T12:00:00Z\"\n",
		"trailing doc":  "[]\n---\n- [: not yaml\n",
		"trailing list": "- id: JR-1\n  action: build\n  status: pending\n  requester: r\n  summary: s\n  requested_at: \"2026-12-21T12:00:00Z\"\n---\n- id: JR-2\n  action: build\n  status: pending\n  requester: r\n  summary: s\n  requested_at: \"2026-12-21T12:00:00Z\"\n",
		"duplicate id":  "- id: JR-1\n  action: build\n  status: pending\n  requester: r\n  summary: s\n  requested_at: \"2026-12-21T12:00:00Z\"\n- id: JR-1\n  action: design\n  status: pending\n  requester: r\n  summary: s\n  requested_at: \"2026-12-21T12:00:00Z\"\n",
	}
	for name, body := range cases {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := st.GetJudgmentRequests(tk.ID)
		if err == nil {
			t.Errorf("%s: accepted, got %+v", name, got)
		}
		if _, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("x", time.Now().UTC()), nil); err == nil {
			t.Errorf("%s: create appended to a malformed sidecar", name)
		}
	}
}

func TestJudgmentSidecarSurvivesTicketWritesAndMoves(t *testing.T) {
	st, dir, tk := newJudgmentStore(t)
	base := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	if _, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("keep me", base), nil); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(sidecarPath(t, dir, "tillr"))
	if err != nil {
		t.Fatal(err)
	}
	assertHistory := func(stage, id string) {
		t.Helper()
		got, err := st.GetJudgmentRequests(id)
		if err != nil || len(got) != 1 || got[0].ID != "JR-1" || got[0].Summary != "keep me" {
			t.Fatalf("%s: history = %+v err=%v", stage, got, err)
		}
	}

	if _, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error {
		t.Title = "Empty query panics on search"
		return nil
	}); err != nil {
		t.Fatalf("UpdateTicket: %v", err)
	}
	if got := mustRead(t, sidecarPath(t, dir, "tillr")); got != string(before) {
		t.Fatal("ticket update changed judgment-requests.yaml")
	}
	assertHistory("after update", tk.ID)

	// An old binary knows nothing about the sidecar; it rewrites ticket.md through the model alone.
	cur, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	md, err := marshalTicketMarkdown(cur)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(sidecarPath(t, dir, "tillr")), "ticket.md"), md, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := mustRead(t, sidecarPath(t, dir, "tillr")); got != string(before) {
		t.Fatal("old-style rewrite changed judgment-requests.yaml")
	}
	assertHistory("after old-style rewrite", tk.ID)

	if _, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error {
		t.Slug = "empty-query-search-panic"
		return nil
	}); err != nil {
		t.Fatalf("slug rename: %v", err)
	}
	assertHistory("after slug rename", tk.ID)

	oldID, moved, _, err := st.MoveTicket(tk.ID, "polyclav")
	if err != nil {
		t.Fatalf("MoveTicket: %v", err)
	}
	if got := mustRead(t, sidecarPath(t, dir, "polyclav")); got != string(before) {
		t.Fatal("move changed judgment-requests.yaml")
	}
	assertHistory("after move", moved.ID)
	assertHistory("after move via alias", oldID)
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestUpdateJudgmentRequestCannotChangeIDOrCorruptHistory(t *testing.T) {
	st, dir, tk := newJudgmentStore(t)
	base := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	for _, sum := range []string{"one", "two"} {
		if _, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest(sum, base), nil); err != nil {
			t.Fatal(err)
		}
	}
	before := mustRead(t, sidecarPath(t, dir, "tillr"))

	// Changing the selected record's ID to a sibling's ID must be refused and leave the file untouched.
	_, err := st.UpdateJudgmentRequest(tk.ID, "JR-1", func(rec *model.JudgmentRequest, _ []model.JudgmentRequest) error {
		rec.ID = "JR-2"
		return nil
	})
	if err == nil {
		t.Fatal("ID change accepted")
	}
	if got := mustRead(t, sidecarPath(t, dir, "tillr")); got != before {
		t.Fatalf("sidecar changed after refused ID change:\n%s", got)
	}
	if _, err := st.GetJudgmentRequests(tk.ID); err != nil {
		t.Fatalf("history unreadable after refused ID change: %v", err)
	}

	// Callbacks get a private copy of the history: mutating it must not affect the stored records.
	_, err = st.UpdateJudgmentRequest(tk.ID, "JR-1", func(rec *model.JudgmentRequest, all []model.JudgmentRequest) error {
		all[0].Summary = "tampered"
		all[1].ID = "JR-9"
		return nil
	})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err := st.GetJudgmentRequests(tk.ID)
	if err != nil || len(got) != 2 || got[0].Summary != "one" || got[1].ID != "JR-2" {
		t.Fatalf("history after aliasing callback = %+v err=%v", got, err)
	}
}

func TestJudgmentCreateCheckCannotMutateHistoryOrNextID(t *testing.T) {
	st, _, tk := newJudgmentStore(t)
	base := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	if _, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("one", base), nil); err != nil {
		t.Fatal(err)
	}
	// A callback that rewrites an existing record's ID to an unused value must not persist.
	if _, err := st.CreateJudgmentRequest(tk.ID, newJudgmentRequest("two", base), func(all []model.JudgmentRequest) error {
		all[0].ID = "JR-9"
		all[0].Summary = "rewritten"
		return nil
	}); err != nil {
		t.Fatalf("create: %v", err)
	}
	recs, err := st.GetJudgmentRequests(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].ID != "JR-1" || recs[0].Summary != "one" || recs[1].ID != "JR-2" {
		t.Fatalf("callback mutated history: %+v", recs)
	}
}

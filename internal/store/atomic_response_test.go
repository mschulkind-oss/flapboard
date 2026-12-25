package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// decideFor mirrors the hub's decider: the pure transition for the request's type.
func decideFor(keepOpen bool) ResponseDecider {
	return func(t model.Ticket, r model.RequestResponse) (string, bool, error) {
		return model.DecideRequestTransition(t.Request.Type, r.Outcome, keepOpen)
	}
}

func reloadStatus(t *testing.T, st *MarkdownStore, id string) string {
	t.Helper()
	tk, _, err := st.GetTicket(id)
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	return tk.Status
}

func TestAtomicResponseAppliesTransitionInSameWrite(t *testing.T) {
	cases := []struct {
		name     string
		typ      string
		outcome  string
		keepOpen bool
		want     string
	}{
		{"action completed resolves", model.RequestTypeAction, model.OutcomeCompleted, false, "resolved"},
		{"action declined wontfix", model.RequestTypeAction, model.OutcomeDeclined, false, "wontfix"},
		{"decision answered resolves", model.RequestTypeDecision, model.OutcomeAnswered, false, "resolved"},
		{"approval granted resolves", model.RequestTypeApproval, model.OutcomeGranted, false, "resolved"},
		{"approval refused wontfix", model.RequestTypeApproval, model.OutcomeRefused, false, "wontfix"},
		{"changes_requested keeps open", model.RequestTypeApproval, model.OutcomeChangesRequested, false, "open"},
		{"keep_open keeps open", model.RequestTypeAction, model.OutcomeCompleted, true, "open"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, _ := newRequestStore(t)
			tk := newRequestTicket(t, st, tc.typ)
			_, c, err := st.AddResponseWithDecision(tk.ID, model.Comment{Author: "m", Body: "ok", Response: respond(tc.outcome)}, false, nil, decideFor(tc.keepOpen))
			if err != nil {
				t.Fatalf("AddResponseWithDecision: %v", err)
			}
			if c.Response == nil || c.Response.Outcome != tc.outcome {
				t.Fatalf("comment response = %+v, want outcome %q", c.Response, tc.outcome)
			}
			if got := reloadStatus(t, st, tk.ID); got != tc.want {
				t.Fatalf("status = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAtomicResponseNilDecideMatchesAddCommentRecord(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if _, _, err := st.AddResponseWithDecision(tk.ID, model.Comment{Author: "m", Body: "ok", Response: respond(model.OutcomeGranted)}, false, nil, nil); err != nil {
		t.Fatalf("AddResponseWithDecision nil decide: %v", err)
	}
	if got := reloadStatus(t, st, tk.ID); got != "open" {
		t.Fatalf("nil decide changed status to %q", got)
	}
}

func TestAtomicResponseDeciderErrorWritesNothing(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	boom := func(model.Ticket, model.RequestResponse) (string, bool, error) {
		return "", false, os.ErrInvalid
	}
	if _, _, err := st.AddResponseWithDecision(tk.ID, model.Comment{Author: "m", Body: "ok", Response: respond(model.OutcomeGranted)}, false, nil, boom); err == nil {
		t.Fatal("decider error accepted")
	}
	ticketDir := filepath.Join(dir, "tillr", tk.DisplayID())
	if entries, _ := os.ReadDir(filepath.Join(ticketDir, "comments")); len(entries) != 0 {
		t.Errorf("failed decision wrote %d comment files", len(entries))
	}
	if entries, _ := os.ReadDir(filepath.Join(ticketDir, "responses")); len(entries) != 0 {
		t.Errorf("failed decision wrote %d response records", len(entries))
	}
	if got := reloadStatus(t, st, tk.ID); got != "open" {
		t.Fatalf("status = %q after failed decision, want open", got)
	}
}

func TestAtomicResponseCommentWriteFailureLeavesStatus(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeAction)
	failMarkdownWrites(t)
	if _, _, err := st.AddResponseWithDecision(tk.ID, model.Comment{Author: "m", Body: "done", Response: respond(model.OutcomeCompleted)}, false, nil, decideFor(false)); err == nil {
		t.Fatal("injected comment write failure accepted")
	}
	markdownWriteFault = func(string) error { return nil }
	if got := reloadStatus(t, st, tk.ID); got != "open" {
		t.Fatalf("status = %q after failed comment write, want open", got)
	}
}

func TestAtomicResponseConsecutiveResponsesLatestWins(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	if _, _, err := st.AddResponseWithDecision(tk.ID, model.Comment{Author: "m", Body: "ok", Response: respond(model.OutcomeGranted)}, false, nil, decideFor(false)); err != nil {
		t.Fatalf("first response: %v", err)
	}
	if got := reloadStatus(t, st, tk.ID); got != "resolved" {
		t.Fatalf("after granted status = %q, want resolved", got)
	}
	after, _, err := st.AddResponseWithDecision(tk.ID, model.Comment{Author: "m", Body: "no", Response: respond(model.OutcomeRefused)}, false, nil, decideFor(false))
	if err != nil {
		t.Fatalf("second response: %v", err)
	}
	if after.Status != "wontfix" || after.Request == nil || after.Request.LatestOutcome != model.OutcomeRefused {
		t.Fatalf("after refusal status=%q latest=%+v, want wontfix and refused", after.Status, after.Request)
	}
}

func TestAtomicResponseRejectsInvalidPairWithoutWrites(t *testing.T) {
	st, dir := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeDecision)
	if _, _, err := st.AddResponseWithDecision(tk.ID, model.Comment{Author: "m", Body: "ok", Response: respond(model.OutcomeCompleted)}, false, nil, decideFor(false)); err == nil {
		t.Fatal("completed accepted for a decision")
	}
	ticketDir := filepath.Join(dir, "tillr", tk.DisplayID())
	if entries, _ := os.ReadDir(filepath.Join(ticketDir, "comments")); len(entries) != 0 {
		t.Errorf("invalid pair wrote %d comment files", len(entries))
	}
	if got := reloadStatus(t, st, tk.ID); got != "open" {
		t.Fatalf("status = %q after invalid pair, want open", got)
	}
}

func TestAtomicResponseNonRequestTicketRejected(t *testing.T) {
	st, _ := newRequestStore(t)
	plain, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "task", Title: "plain", Reporter: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AddResponseWithDecision(plain.ID, model.Comment{Author: "m", Body: "ok", Response: respond(model.OutcomeAnswered)}, false, nil, decideFor(false)); err == nil {
		t.Fatal("response accepted on a ticket without a request")
	}
	if got := reloadStatus(t, st, plain.ID); got != "open" {
		t.Fatalf("status = %q, want open", got)
	}
}

func TestAtomicResponseRevisionAppliesTransition(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeApproval)
	token := model.FormatTicketRevision(model.TicketRevision{TicketID: tk.ID, UpdatedAt: tk.UpdatedAt, CommentNum: 0, ReadAt: tk.UpdatedAt})
	_, c, outcome, err := st.AddResponseRevisionWithDecision(tk.ID, model.Comment{Author: "m", Body: "ok", Response: respond(model.OutcomeGranted)}, token, false, nil, tk.UpdatedAt, decideFor(false))
	if err != nil {
		t.Fatalf("AddResponseRevisionWithDecision: %v (outcome %v)", err, outcome)
	}
	if c.Response == nil {
		t.Fatal("revision response missing response record")
	}
	if got := reloadStatus(t, st, tk.ID); got != "resolved" {
		t.Fatalf("status = %q, want resolved", got)
	}
}

func TestAtomicResponseTicketWriteFailureLeavesStatusAndUpdatedAt(t *testing.T) {
	st, _ := newRequestStore(t)
	tk := newRequestTicket(t, st, model.RequestTypeAction)
	before, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	prev := markdownWriteFault
	markdownWriteFault = func(path string) error {
		if filepath.Base(path) == "ticket.md" {
			return os.ErrPermission
		}
		return nil
	}
	t.Cleanup(func() { markdownWriteFault = prev })
	if _, _, err := st.AddResponseWithDecision(tk.ID, model.Comment{Author: "m", Body: "done", Response: respond(model.OutcomeCompleted)}, false, nil, decideFor(false)); err == nil {
		t.Fatal("injected ticket.md write failure accepted")
	}
	markdownWriteFault = prev
	after, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if after.Status != before.Status || after.Status != "open" {
		t.Fatalf("status = %q, want unchanged %q", after.Status, before.Status)
	}
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("updated_at = %v, want unchanged %v", after.UpdatedAt, before.UpdatedAt)
	}
}

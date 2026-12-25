package hub

import (
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func fileTypedRequest(t *testing.T, h *Hub, typ string) model.Ticket {
	t.Helper()
	tk, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "task", Title: "needs you", Actor: "a"},
		Type:      typ,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	return tk
}

func recordOutcome(h *Hub, id, outcome string, keepOpen bool) (model.Ticket, error) {
	tk, _, _, err := h.RecordResponse(id, RecordResponseInput{
		Comment:    AddCommentInput{Body: "answer", Actor: "matt"},
		Outcome:    outcome,
		Respondent: "matt",
		Principal:  "participant:qa-bot",
		KeepOpen:   keepOpen,
	})
	return tk, err
}

func TestAtomicResponseHubStatusTransitions(t *testing.T) {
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
		{"changes_requested stays open", model.RequestTypeApproval, model.OutcomeChangesRequested, false, "open"},
		{"keep_open completed stays open", model.RequestTypeAction, model.OutcomeCompleted, true, "open"},
		{"keep_open refused stays open", model.RequestTypeApproval, model.OutcomeRefused, true, "open"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newRequestTestHub(t)
			tk := fileTypedRequest(t, h, tc.typ)
			after, err := recordOutcome(h, tk.ID, tc.outcome, tc.keepOpen)
			if err != nil {
				t.Fatalf("RecordResponse: %v", err)
			}
			if after.Status != tc.want {
				t.Fatalf("returned status = %q, want %q", after.Status, tc.want)
			}
			reloaded, _, err := h.GetTicket(tk.ID, "")
			if err != nil {
				t.Fatalf("GetTicket: %v", err)
			}
			if reloaded.Status != tc.want {
				t.Fatalf("stored status = %q, want %q", reloaded.Status, tc.want)
			}
		})
	}
}

func TestAtomicResponseHubInvalidPairLeavesStatus(t *testing.T) {
	h := newRequestTestHub(t)
	tk := fileTypedRequest(t, h, model.RequestTypeDecision)
	if _, err := recordOutcome(h, tk.ID, model.OutcomeCompleted, false); err == nil {
		t.Fatal("completed accepted for a decision")
	}
	if _, err := recordOutcome(h, tk.ID, model.OutcomeCompleted, true); err == nil {
		t.Fatal("keep_open blessed an invalid pair")
	}
	reloaded, _, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != "open" {
		t.Fatalf("status = %q after invalid pair, want open", reloaded.Status)
	}
}

func TestAtomicResponseHubConsecutiveResponses(t *testing.T) {
	h := newRequestTestHub(t)
	tk := fileTypedRequest(t, h, model.RequestTypeApproval)
	if _, err := recordOutcome(h, tk.ID, model.OutcomeGranted, false); err != nil {
		t.Fatalf("granted: %v", err)
	}
	after, err := recordOutcome(h, tk.ID, model.OutcomeRefused, false)
	if err != nil {
		t.Fatalf("refused: %v", err)
	}
	if after.Status != "wontfix" {
		t.Fatalf("status = %q after refusal, want wontfix", after.Status)
	}
	if after.Request == nil || after.Request.LatestOutcome != model.OutcomeRefused {
		t.Fatalf("latest outcome = %+v, want refused", after.Request)
	}
}

func TestAtomicResponseHubRevisionBoundStatus(t *testing.T) {
	h := newRequestTestHub(t)
	tk := fileTypedRequest(t, h, model.RequestTypeAction)
	token := revToken(tk, 0)
	_, _, _, err := h.RecordResponse(tk.ID, RecordResponseInput{
		Comment:    AddCommentInput{Body: "done", Actor: "matt", Revision: token, IdempotencyKey: "atomic-rev-1"},
		Outcome:    model.OutcomeCompleted,
		Respondent: "matt",
		Principal:  "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("revision-bound RecordResponse: %v", err)
	}
	reloaded, _, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Status != "resolved" {
		t.Fatalf("status = %q after revision-bound completion, want resolved", reloaded.Status)
	}
}

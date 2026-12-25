package hub

import (
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/index"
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

func TestAtomicResponseRecordedEventPayload(t *testing.T) {
	h := newRequestTestHub(t)
	tk := fileTypedRequest(t, h, model.RequestTypeAction)
	if _, err := recordOutcome(h, tk.ID, model.OutcomeCompleted, false); err != nil {
		t.Fatalf("RecordResponse: %v", err)
	}
	evs, err := h.index.EventsSince(0, index.EventFilter{Projects: []string{"qa"}, IncludeSelf: true})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	var recorded []model.Event
	for _, ev := range evs {
		if ev.Type == "ticket.response_recorded" {
			recorded = append(recorded, ev)
		}
	}
	if len(recorded) != 1 {
		t.Fatalf("response_recorded events = %d, want 1", len(recorded))
	}
	ev := recorded[0]
	if ev.TicketID != tk.ID || ev.Status != "resolved" {
		t.Fatalf("event ticket/status = %q/%q, want %q/resolved", ev.TicketID, ev.Status, tk.ID)
	}
	keys := make([]string, 0, len(ev.Payload))
	for k := range ev.Payload {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := []string{"comment_id", "display_id", "outcome", "project", "request_type", "status", "ticket_id"}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("payload keys = %v, want %v", keys, want)
	}
	if ev.Payload["request_type"] != model.RequestTypeAction || ev.Payload["outcome"] != model.OutcomeCompleted || ev.Payload["status"] != "resolved" {
		t.Fatalf("payload = %v", ev.Payload)
	}
}

func TestAtomicResponseNoEventOnRejectedPair(t *testing.T) {
	h := newRequestTestHub(t)
	tk := fileTypedRequest(t, h, model.RequestTypeDecision)
	before, err := h.index.EventsSince(0, index.EventFilter{Projects: []string{"qa"}, IncludeSelf: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recordOutcome(h, tk.ID, model.OutcomeCompleted, false); err == nil {
		t.Fatal("completed accepted for a decision")
	}
	after, err := h.index.EventsSince(0, index.EventFilter{Projects: []string{"qa"}, IncludeSelf: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("events after rejected response = %d, want %d", len(after), len(before))
	}
}

// Two concurrent responses to one action request record two comments but exactly one
// status transition: the decision reads the canonical ticket under the store lock.
func TestAtomicResponseConcurrentSingleTransition(t *testing.T) {
	h := newRequestTestHub(t)
	tk := fileTypedRequest(t, h, model.RequestTypeAction)
	var wg sync.WaitGroup
	results := make([]ResponseResult, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = h.RecordResponseResult(tk.ID, RecordResponseInput{
				Comment:    AddCommentInput{Body: "done", Actor: "matt-actor"},
				Outcome:    model.OutcomeCompleted,
				Respondent: "matt",
				Principal:  "participant:qa-bot",
			})
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("response %d: %v", i, err)
		}
	}
	transitions := 0
	for _, r := range results {
		if r.Transitioned {
			transitions++
		}
	}
	if transitions != 1 {
		t.Fatalf("transitions = %d, want exactly 1", transitions)
	}
	evs, err := h.index.EventsSince(0, index.EventFilter{Projects: []string{"qa"}, IncludeSelf: true})
	if err != nil {
		t.Fatal(err)
	}
	var recorded, changed int
	for _, ev := range evs {
		switch ev.Type {
		case "ticket.response_recorded":
			recorded++
		case "ticket.status_changed":
			changed++
		}
	}
	if recorded != 2 || changed != 1 {
		t.Fatalf("recorded=%d status_changed=%d, want 2 and 1", recorded, changed)
	}
}

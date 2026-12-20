package hub

import (
	"errors"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

const (
	branchOld = "1111111111111111111111111111111111111111"
	branchNew = "2222222222222222222222222222222222222222"
)

// TestRecordBranchChangeAppendsEventWithoutTicket proves a branch change is logged as branch.updated with
// the normalized payload and creates no ticket or Markdown.
func TestRecordBranchChangeAppendsEventWithoutTicket(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)
	ev, err := h.RecordBranchChange(BranchChangeInput{
		Project: "Alpha", Repository: " github.com/o/r ", Branch: "refs/heads/main",
		OldRevision: branchOld, NewRevision: strings.ToUpper(branchNew), Actor: "project:alpha",
	})
	if err != nil {
		t.Fatalf("RecordBranchChange: %v", err)
	}
	if ev.Type != index.BranchUpdatedEventType || ev.Project != "alpha" || ev.TicketID != "" {
		t.Fatalf("event = %+v, want project-level branch.updated", ev)
	}
	if ev.Payload["repository"] != "github.com/o/r" || ev.Payload["branch"] != "main" {
		t.Fatalf("payload = %+v, want normalized repository and branch", ev.Payload)
	}
	if ev.Payload["new_revision"] != branchNew {
		t.Fatalf("new_revision = %v, want lowercased %s", ev.Payload["new_revision"], branchNew)
	}
	events, err := idx.EventsSince(0, index.EventFilter{Types: []string{index.BranchUpdatedEventType}})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("indexed branch events = %d, want 1", len(events))
	}
	tickets, err := idx.ListTickets(index.ListFilter{Projects: []string{"alpha"}})
	if err != nil {
		t.Fatalf("ListTickets: %v", err)
	}
	if len(tickets) != 0 {
		t.Fatalf("branch change created %d tickets, want 0", len(tickets))
	}
}

// TestRecordBranchChangeRefusals covers each refusal: bad body, tags, zero pairs, equal revisions, inbox,
// and unadopted projects. None of them write an event.
func TestRecordBranchChangeRefusals(t *testing.T) {
	h, _, idx := newTestRoadmapHub(t)
	base := BranchChangeInput{Project: "alpha", Repository: "r", Branch: "main", OldRevision: branchOld, NewRevision: branchNew, Actor: "a"}
	cases := map[string]func(BranchChangeInput) BranchChangeInput{
		"tag ref":        func(in BranchChangeInput) BranchChangeInput { in.Branch = "refs/tags/v1"; return in },
		"short revision": func(in BranchChangeInput) BranchChangeInput { in.NewRevision = "abc"; return in },
		"mixed length":   func(in BranchChangeInput) BranchChangeInput { in.NewRevision = branchNew + "ff00"; return in },
		"both zero": func(in BranchChangeInput) BranchChangeInput {
			in.OldRevision, in.NewRevision = zeroRevision40, zeroRevision40
			return in
		},
		"equal":         func(in BranchChangeInput) BranchChangeInput { in.NewRevision = branchOld; return in },
		"no repository": func(in BranchChangeInput) BranchChangeInput { in.Repository = " "; return in },
		"inbox":         func(in BranchChangeInput) BranchChangeInput { in.Project = model.InboxProject; return in },
		"unadopted":     func(in BranchChangeInput) BranchChangeInput { in.Project = "ghost"; return in },
	}
	for name, mutate := range cases {
		_, err := h.RecordBranchChange(mutate(base))
		if name == "unadopted" {
			if !errors.Is(err, store.ErrProjectNotAdopted) {
				t.Fatalf("%s: err = %v, want ErrProjectNotAdopted", name, err)
			}
			continue
		}
		if !errors.Is(err, ErrInvalidBranchEvent) {
			t.Fatalf("%s: err = %v, want ErrInvalidBranchEvent", name, err)
		}
	}
	events, err := idx.EventsSince(0, index.EventFilter{Types: []string{index.BranchUpdatedEventType}})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	if len(events) != 0 {
		t.Fatalf("refused branch changes wrote %d events", len(events))
	}
}

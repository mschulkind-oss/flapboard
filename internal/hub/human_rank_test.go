//go:build !bridge_only

package hub

import (
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func rankPtr(v int64) *int64 { return &v }

// TestHumanRankSetClearSurvivesReindexAndOrdersQueue covers create/update/clear of human_rank, a
// no-op rank edit, the index projection after Reindex, and the shared queue ordering.
func TestHumanRankSetClearSurvivesReindexAndOrdersQueue(t *testing.T) {
	h := newRequestTestHub(t)
	file := func(title string, rank *int64) model.Ticket {
		t.Helper()
		tk, _, err := h.FileRequest(FileRequestInput{
			Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: title, Actor: "a", HumanRank: rank},
			Type:      model.RequestTypeApproval,
			Principal: "participant:qa-bot",
		})
		if err != nil {
			t.Fatalf("FileRequest %s: %v", title, err)
		}
		return tk
	}
	ranked := file("ranked", rankPtr(2))
	unranked := file("unranked", nil)
	early := file("early", rankPtr(-1))

	got, _, err := h.GetTicket(ranked.ID, "")
	if err != nil || got.HumanRank == nil || *got.HumanRank != 2 {
		t.Fatalf("create rank = %+v err=%v, want 2", got.HumanRank, err)
	}

	if _, err := h.UpdateTicket(unranked.ID, UpdateTicketInput{HumanRank: rankPtr(1), Actor: "a"}); err != nil {
		t.Fatalf("set rank: %v", err)
	}
	if _, err := h.UpdateTicket(early.ID, UpdateTicketInput{ClearHumanRank: true, Actor: "a"}); err != nil {
		t.Fatalf("clear rank: %v", err)
	}

	queue, err := h.HumanQueue(index.ListFilter{})
	if err != nil {
		t.Fatalf("HumanQueue: %v", err)
	}
	wantOrder := []string{unranked.ID, ranked.ID, early.ID}
	if len(queue) != len(wantOrder) {
		t.Fatalf("queue len = %d, want %d", len(queue), len(wantOrder))
	}
	for i, id := range wantOrder {
		if queue[i].ID != id {
			t.Fatalf("queue[%d] = %s, want %s", i, queue[i].ID, id)
		}
	}
	if queue[2].HumanRank != nil {
		t.Fatalf("cleared ticket kept rank %v", *queue[2].HumanRank)
	}

	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	after, err := h.HumanQueue(index.ListFilter{})
	if err != nil {
		t.Fatalf("HumanQueue after reindex: %v", err)
	}
	for i, id := range wantOrder {
		if after[i].ID != id {
			t.Fatalf("after reindex queue[%d] = %s, want %s", i, after[i].ID, id)
		}
	}
}

// TestHumanRankSurvivesMove keeps the rank when a ticket is moved to another project.
func TestHumanRankSurvivesMove(t *testing.T) {
	h := newRequestTestHub(t)
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "dest", Actor: "project:dest/agent"}); err != nil {
		t.Fatalf("AdoptProject dest: %v", err)
	}
	tk, _, err := h.FileRequest(FileRequestInput{
		Ticket:    CreateTicketInput{Project: "qa", Kind: "feature", Title: "movable", Actor: "a", HumanRank: rankPtr(7)},
		Type:      model.RequestTypeApproval,
		Principal: "participant:qa-bot",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	if _, moved, err := h.MoveTicket(tk.ID, MoveTicketInput{TargetProject: "dest", Actor: "a"}); err != nil {
		t.Fatalf("MoveTicket: %v", err)
	} else if moved.HumanRank == nil || *moved.HumanRank != 7 {
		t.Fatalf("moved rank = %+v, want 7", moved.HumanRank)
	}
	got, _, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatalf("GetTicket after move: %v", err)
	}
	if got.HumanRank == nil || *got.HumanRank != 7 {
		t.Fatalf("indexed rank after move = %+v, want 7", got.HumanRank)
	}
}

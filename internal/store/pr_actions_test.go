package store_test

import (
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestPRActionStoreCRUDAndStaleInvalidation(t *testing.T) {
	st, err := store.NewMarkdownStore(t.TempDir())
	if err != nil {
		t.Fatalf("store.NewMarkdownStore: %v", err)
	}

	a1, err := st.CreatePRAction(model.PRAction{
		TicketID:    "PROJ-10",
		Type:        model.PRActionMerge,
		HeadSHA:     "sha-1",
		MergeMethod: "squash",
		CreatedBy:   "agent:reviewer",
	})
	if err != nil {
		t.Fatalf("CreatePRAction a1: %v", err)
	}
	if a1.ID != "PA-1" || a1.Status != model.PRActionPendingApproval {
		t.Fatalf("unexpected a1: %+v", a1)
	}

	a2, err := st.CreatePRAction(model.PRAction{
		TicketID:  "PROJ-10",
		Type:      model.PRActionCreatePR,
		Title:     "feat: something",
		CreatedBy: "agent:author",
	})
	if err != nil {
		t.Fatalf("CreatePRAction a2: %v", err)
	}
	if a2.ID != "PA-2" {
		t.Fatalf("unexpected a2 ID: %s", a2.ID)
	}

	got, err := st.GetPRAction("pa-1")
	if err != nil {
		t.Fatalf("GetPRAction: %v", err)
	}
	if got.HeadSHA != "sha-1" || got.MergeMethod != "squash" {
		t.Fatalf("GetPRAction mismatch: %+v", got)
	}

	updated, err := st.UpdatePRAction("PA-2", func(a *model.PRAction) error {
		a.Status = model.PRActionRejected
		a.ApprovedBy = "human:matt"
		return nil
	})
	if err != nil {
		t.Fatalf("UpdatePRAction: %v", err)
	}
	if updated.Status != model.PRActionRejected {
		t.Fatalf("expected rejected, got %s", updated.Status)
	}

	staled, err := st.StalePendingPRActions("PROJ-10")
	if err != nil {
		t.Fatalf("StalePendingPRActions: %v", err)
	}
	if len(staled) != 1 || staled[0].ID != "PA-1" || staled[0].Status != model.PRActionStale {
		t.Fatalf("unexpected staled actions: %+v", staled)
	}

	list, err := st.ListPRActions("PROJ-10", model.PRActionStale)
	if err != nil {
		t.Fatalf("ListPRActions: %v", err)
	}
	if len(list) != 1 || list[0].ID != "PA-1" {
		t.Fatalf("unexpected list: %+v", list)
	}
}

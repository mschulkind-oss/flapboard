package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func newRoadmapRecoveryStore(t *testing.T) (*MarkdownStore, model.Ticket) {
	t.Helper()
	st, err := NewMarkdownStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveRoadmapSnapshot("alpha", model.RoadmapSnapshot{ContentHash: "original"}); err != nil {
		t.Fatal(err)
	}
	tk, err := st.CreateTicket(model.Ticket{Project: "alpha", Kind: model.KindRoadmap, Title: "Original", Body: "original", Status: "open", Priority: "normal", SourceRef: "docs/item.md", Context: map[string]string{"milestone": "v1", "remove": "old"}})
	if err != nil {
		t.Fatal(err)
	}
	return st, tk
}
func changeRoadmapRecoveryTicket(t *testing.T, st *MarkdownStore, tk model.Ticket) model.Ticket {
	t.Helper()
	changed, err := st.UpdateRoadmapTicket("alpha", "target", tk.ID, func(t *model.Ticket) error {
		t.Body = "changed"
		t.Status = "in_progress"
		t.Context["milestone"] = "v2"
		delete(t.Context, "remove")
		t.Context["added"] = "new"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return changed
}

func TestRoadmapRecoveryPreservesIndependentEditsAndIsRepeatable(t *testing.T) {
	st, tk := newRoadmapRecoveryStore(t)
	changeRoadmapRecoveryTicket(t, st, tk)
	if _, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error {
		t.Labels = []string{"keep"}
		t.Priority = "high"
		t.Context["independent"] = "keep"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		fresh, err := NewMarkdownStore(st.Root())
		if err != nil {
			t.Fatal(err)
		}
		tickets, pending, err := fresh.RecoverRoadmapSync("alpha")
		if err != nil || !pending || len(tickets) != 1 {
			t.Fatalf("recovery: %+v %v %v", tickets, pending, err)
		}
		got := tickets[0]
		if got.Body != tk.Body || got.Status != tk.Status || got.Priority != "high" || got.Context["milestone"] != "v1" || got.Context["remove"] != "old" || got.Context["added"] != "" || got.Context["independent"] != "keep" || len(got.Labels) != 1 {
			t.Fatalf("recovery lost fields: %+v", got)
		}
	}
	if _, err := os.Stat(st.roadmapRecoveryPath("alpha")); err != nil {
		t.Fatalf("evidence removed before index repair: %v", err)
	}
	if err := st.ClearRoadmapRecovery("alpha"); err != nil {
		t.Fatal(err)
	}
	if _, pending, err := st.RecoverRoadmapSync("alpha"); err != nil || pending {
		t.Fatalf("cleared record: %v %v", pending, err)
	}
}

func TestRoadmapRecoveryRefusesAmbiguousFields(t *testing.T) {
	for _, field := range []string{"body", "context"} {
		t.Run(field, func(t *testing.T) {
			st, tk := newRoadmapRecoveryStore(t)
			changeRoadmapRecoveryTicket(t, st, tk)
			if _, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error {
				if field == "body" {
					t.Body = "newer canonical edit"
				} else {
					t.Context["milestone"] = "newer canonical edit"
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			before, _, err := st.GetTicket(tk.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := st.RecoverRoadmapSync("alpha"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
				t.Fatalf("expected explicit ambiguity: %v", err)
			}
			got, _, err := st.GetTicket(tk.ID)
			if err != nil || got.Body != before.Body || got.Status != before.Status || got.Context["milestone"] != before.Context["milestone"] {
				t.Fatalf("ambiguous recovery mutated ticket: %+v %v", got, err)
			}
			if _, err := os.Stat(st.roadmapRecoveryPath("alpha")); err != nil {
				t.Fatal("lost ambiguous recovery evidence", err)
			}
		})
	}
}

func TestRoadmapRecoveryRetainsEvidenceAcrossLaterRestorationFailure(t *testing.T) {
	st, first := newRoadmapRecoveryStore(t)
	second, err := st.CreateTicket(model.Ticket{Project: "alpha", Kind: model.KindRoadmap, Title: "Second", Body: "original", Status: "open", Priority: "normal", SourceRef: "docs/second.md", Context: map[string]string{"milestone": "v1"}})
	if err != nil {
		t.Fatal(err)
	}
	changeRoadmapRecoveryTicket(t, st, first)
	changeRoadmapRecoveryTicket(t, st, second)
	// Recovery traverses the records in reverse. Make its later read fail using a
	// directory, not permissions (the tests must also work when run as root).
	dir, err := st.findTicketDirLocked(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "ticket.md")
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.RecoverRoadmapSync("alpha"); err == nil {
		t.Fatal("expected later restoration failure")
	}
	restored, _, err := st.GetTicket(second.ID)
	if err != nil || restored.Body != second.Body {
		t.Fatalf("first restoration did not commit: %+v %v", restored, err)
	}
	if _, err := os.Stat(st.roadmapRecoveryPath("alpha")); err != nil {
		t.Fatal("lost recovery evidence", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, saved, 0o644); err != nil {
		t.Fatal(err)
	}
	fresh, err := NewMarkdownStore(st.Root())
	if err != nil {
		t.Fatal(err)
	}
	tickets, pending, err := fresh.RecoverRoadmapSync("alpha")
	if err != nil || !pending || len(tickets) != 2 {
		t.Fatalf("retry recovery: %+v %v %v", tickets, pending, err)
	}
	for _, got := range tickets {
		if got.Body != "original" || got.Status != "open" {
			t.Fatalf("retry failed: %+v", got)
		}
	}
}

func TestRoadmapRecoveryAfterSnapshotCommitDoesNotRollback(t *testing.T) {
	st, tk := newRoadmapRecoveryStore(t)
	changeRoadmapRecoveryTicket(t, st, tk)
	if err := st.SaveRoadmapSnapshot("alpha", model.RoadmapSnapshot{ContentHash: "target"}); err != nil {
		t.Fatal(err)
	}
	// Simulate a crash between snapshot commit and recovery-record cleanup, with
	// a later independent edit to a roadmap-owned field. Accepted writes stay put.
	if _, err := st.UpdateTicket(tk.ID, func(t *model.Ticket) error { t.Body = "newer accepted edit"; return nil }); err != nil {
		t.Fatal(err)
	}
	dir, err := st.findTicketDirLocked(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "ticket.md")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := NewMarkdownStore(st.Root())
	if err != nil {
		t.Fatal(err)
	}
	tickets, pending, err := fresh.RecoverRoadmapSync("alpha")
	if err != nil || !pending || len(tickets) != 1 || tickets[0].Body != "newer accepted edit" {
		t.Fatalf("committed recovery: %+v %v %v", tickets, pending, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatalf("committed recovery rewrote canonical ticket: %v", err)
	}
}

func TestRoadmapSnapshotSaveFailureRetainsRollback(t *testing.T) {
	st, tk := newRoadmapRecoveryStore(t)
	changeRoadmapRecoveryTicket(t, st, tk)
	// A directory at the destination forces atomic rename to fail deterministically.
	path := filepath.Join(st.snapshotsDir("alpha"), "roadmap.json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveRoadmapSnapshot("alpha", model.RoadmapSnapshot{ContentHash: "target"}); err == nil {
		t.Fatal("expected snapshot rename failure")
	}
	if _, _, err := st.RecoverRoadmapSync("alpha"); err == nil {
		t.Fatal("unreadable snapshot must not discard recovery")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}
	tickets, pending, err := st.RecoverRoadmapSync("alpha")
	if err != nil || !pending || len(tickets) != 1 || tickets[0].Body != tk.Body {
		t.Fatalf("snapshot failure recovery: %+v %v %v", tickets, pending, err)
	}
}

func TestRoadmapRecoveryRetainsIntermediateImages(t *testing.T) {
	for _, crashBeforeSecondWrite := range []bool{false, true} {
		t.Run(map[bool]string{false: "second-write-committed", true: "second-intent-only"}[crashBeforeSecondWrite], func(t *testing.T) {
			st, original := newRoadmapRecoveryStore(t)
			if _, err := st.UpdateRoadmapTicket("alpha", "target", original.ID, func(tk *model.Ticket) error {
				tk.Title = "Intermediate"
				tk.Body = "intermediate"
				tk.Priority = "low"
				tk.Status = "in_progress"
				tk.Context["milestone"] = "v2"
				delete(tk.Context, "remove")
				tk.Context["added"] = "intermediate"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			dir, err := st.findTicketDirLocked(original.ID)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "ticket.md")
			intermediate, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.UpdateRoadmapTicket("alpha", "target", original.ID, func(tk *model.Ticket) error {
				tk.Title = "Final"
				tk.Body = original.Body // A cycle must still recognize the intermediate image.
				tk.Priority = "high"
				tk.Status = original.Status
				tk.Context["milestone"] = "v3"
				tk.Context["remove"] = original.Context["remove"]
				delete(tk.Context, "added")
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if crashBeforeSecondWrite {
				if err := os.WriteFile(path, intermediate, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := st.UpdateTicket(original.ID, func(tk *model.Ticket) error {
				tk.Labels = []string{"keep"}
				tk.Context["independent"] = "keep"
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				fresh, err := NewMarkdownStore(st.Root())
				if err != nil {
					t.Fatal(err)
				}
				tickets, pending, err := fresh.RecoverRoadmapSync("alpha")
				if err != nil || !pending || len(tickets) != 1 {
					t.Fatalf("recovery: %+v %v %v", tickets, pending, err)
				}
				got := tickets[0]
				if got.Title != original.Title || got.Body != original.Body || got.Priority != original.Priority || got.Status != original.Status || got.Context["milestone"] != "v1" || got.Context["remove"] != "old" || got.Context["added"] != "" || got.Context["independent"] != "keep" || len(got.Labels) != 1 {
					t.Fatalf("recovery lost baseline or independent edits: %+v", got)
				}
			}
		})
	}
}

func TestRoadmapTicketCarriesRequestRecordOnRecoveryPaths(t *testing.T) {
	st, tk := newRoadmapRecoveryStore(t)
	ticketDir := filepath.Join(st.Root(), "alpha", tk.DisplayID())
	if err := writeRequestRecordOnce(ticketDir, model.HumanRequest{Type: model.RequestTypeDecision, Requester: "participant:qa", FiledAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "m", Body: "yes", Response: &model.RequestResponse{Outcome: model.OutcomeAnswered, Respondent: "matt", Recorder: "participant:qa"}}, false, nil); err != nil {
		t.Fatal(err)
	}
	changed, err := st.UpdateRoadmapTicket("alpha", "target", tk.ID, func(t *model.Ticket) error {
		if t.Request == nil || t.Request.LatestOutcome != model.OutcomeAnswered {
			return fmt.Errorf("mutate saw request %+v", t.Request)
		}
		t.Body = "changed"
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if changed.Request == nil || changed.Request.LatestOutcome != model.OutcomeAnswered {
		t.Fatalf("UpdateRoadmapTicket request = %+v", changed.Request)
	}
}

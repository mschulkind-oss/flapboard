package hub

import (
	"context"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// A failed SQLite projection after a judgment's canonical commit reports the index error for
// reindex but never reverts disk: the sidecar and ticket lifecycle stay as committed.
func TestJudgmentIndexFailureAfterCanonicalCommitKeepsDisk(t *testing.T) {
	ctx := context.Background()

	t.Run("create", func(t *testing.T) {
		h, _ := newTriageHub(t)
		tk := triageTicket(t, h, "feature", "o/r#idx-create")
		setLifecycle(t, h, tk.ID, "triaging", "")
		openTrigger(t, compositeDBPath(h), `CREATE TRIGGER fail_judgment_requested BEFORE INSERT ON events WHEN NEW.type = 'ticket.judgment_requested' BEGIN SELECT RAISE(FAIL, 'judgment index down'); END`)

		_, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "build", Summary: "needs a human"}, "")
		if err == nil || !strings.Contains(err.Error(), "run reindex") {
			t.Fatalf("err = %v, want index error naming reindex", err)
		}
		recs := judgmentRecords(t, h, tk.ID)
		if len(recs) != 1 || recs[0].Status != model.JudgmentStatusPending {
			t.Fatalf("canonical sidecar = %+v, want one pending request", recs)
		}
		if got := lifecycleOnDisk(t, h, tk.ID); got != "awaiting_build_approval" {
			t.Fatalf("canonical lifecycle = %q, want awaiting_build_approval", got)
		}
	})

	t.Run("decide", func(t *testing.T) {
		h, _ := newTriageHub(t)
		tk := triageTicket(t, h, "feature", "o/r#idx-decide")
		setLifecycle(t, h, tk.ID, "triaging", "")
		rec, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "build", Summary: "needs a human"}, "")
		if err != nil {
			t.Fatal(err)
		}
		openTrigger(t, compositeDBPath(h), `CREATE TRIGGER fail_build_approved BEFORE INSERT ON events WHEN NEW.type = 'ticket.build_approved' BEGIN SELECT RAISE(FAIL, 'approve index down'); END`)

		_, _, err = h.DecideJudgmentRequest(ctx, tk.ID, rec.ID, "approve", "human", "", "")
		if err == nil || !strings.Contains(err.Error(), "run reindex") {
			t.Fatalf("err = %v, want index error naming reindex", err)
		}
		recs := judgmentRecords(t, h, tk.ID)
		if len(recs) != 1 || recs[0].Status != model.JudgmentStatusApproved {
			t.Fatalf("canonical sidecar = %+v, want approved request", recs)
		}
		if got := lifecycleOnDisk(t, h, tk.ID); got != "building" {
			t.Fatalf("canonical lifecycle = %q, want building", got)
		}
	})
}

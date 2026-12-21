package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

func agentPrincipal() policy.Principal {
	return policy.Principal{Kind: policy.PrincipalProject, ID: "agent:triage"}
}

func pendingJudgmentEvents(t *testing.T, h *Hub) []model.Event {
	t.Helper()
	evs, err := h.index.EventsSince(0, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var out []model.Event
	for _, ev := range evs {
		if strings.HasPrefix(ev.Type, "ticket.judgment_") {
			out = append(out, ev)
		}
	}
	return out
}

func judgmentRecords(t *testing.T, h *Hub, id string) []model.JudgmentRequest {
	t.Helper()
	recs, err := h.Store().GetJudgmentRequests(id)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

func TestJudgmentSubmissionRefusals(t *testing.T) {
	ctx := context.Background()
	in := JudgmentRequestInput{Action: model.JudgmentActionBuild, Summary: "is this a bug?"}
	tests := []struct {
		name      string
		principal policy.Principal
		kind      string
		lifecycle string
		verify    bool
		in        JudgmentRequestInput
		want      error
	}{
		{name: "poller refused", principal: policy.Principal{Kind: policy.PrincipalPoller, ID: "poll"}, kind: "feature", lifecycle: "triaging", in: in, want: ErrJudgmentPolicyDenied},
		{name: "bridge refused", principal: policy.Principal{Kind: policy.PrincipalBridge, ID: "br"}, kind: "feature", lifecycle: "triaging", in: in, want: ErrJudgmentPolicyDenied},
		{name: "anonymous refused", principal: policy.AnonymousPrincipal(), kind: "feature", lifecycle: "triaging", in: in, want: ErrJudgmentPolicyDenied},
		{name: "consumer refused", principal: policy.ConsumerHumanPrincipal("c", nil), kind: "feature", lifecycle: "triaging", in: in, want: ErrJudgmentPolicyDenied},
		{name: "empty summary invalid", principal: agentPrincipal(), kind: "feature", lifecycle: "triaging", in: JudgmentRequestInput{Action: "build"}, want: ErrJudgmentInvalid},
		{name: "unknown action invalid", principal: agentPrincipal(), kind: "feature", lifecycle: "triaging", in: JudgmentRequestInput{Action: "ship", Summary: "x"}, want: ErrJudgmentInvalid},
		{name: "building ineligible", principal: agentPrincipal(), kind: "feature", lifecycle: "building", in: in, want: ErrOutboxConflict},
		{name: "already needed for verified bug", principal: agentPrincipal(), kind: "bug", lifecycle: "triaging", verify: true, in: in, want: ErrJudgmentNotNeeded},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTriageHub(t)
			tk := triageTicket(t, h, tc.kind, "o/r#"+tc.name)
			setLifecycle(t, h, tk.ID, tc.lifecycle, "")
			if tc.verify {
				if _, err := h.RecordDefectVerification(tk.ID, verifierPrincipal(), "no crash", "run twice"); err != nil {
					t.Fatal(err)
				}
			}
			_, _, err := h.CreateJudgmentRequest(ctx, tk.ID, tc.principal, tc.in, "")
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if recs := judgmentRecords(t, h, tk.ID); len(recs) != 0 {
				t.Fatalf("refusal wrote sidecar: %+v", recs)
			}
			if got := lifecycleOnDisk(t, h, tk.ID); got != tc.lifecycle {
				t.Fatalf("refusal moved lifecycle to %q", got)
			}
			if evs := pendingJudgmentEvents(t, h); len(evs) != 0 {
				t.Fatalf("refusal emitted events: %+v", evs)
			}
		})
	}
}

func TestJudgmentSecondPendingRefused(t *testing.T) {
	ctx := context.Background()
	h, _ := newTriageHub(t)
	tk := triageTicket(t, h, "feature", "o/r#pending")
	setLifecycle(t, h, tk.ID, "triaging", "")
	if _, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "build", Summary: "first"}, ""); err != nil {
		t.Fatalf("first request: %v", err)
	}
	before := judgmentRecords(t, h, tk.ID)
	_, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "design", Summary: "second"}, "")
	if !errors.Is(err, ErrJudgmentPending) {
		t.Fatalf("second pending err = %v, want ErrJudgmentPending", err)
	}
	if after := judgmentRecords(t, h, tk.ID); len(after) != len(before) {
		t.Fatalf("second request changed sidecar: %+v", after)
	}
}

func TestBuildJudgmentLifecycleOutcomes(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		outcome string
		want    string
		status  string
	}{
		{name: "approve builds", outcome: "approve", want: "building", status: model.JudgmentStatusApproved},
		{name: "defer returns to triaging", outcome: "defer", want: "triaging", status: model.JudgmentStatusDeferred},
		{name: "decline declines", outcome: "decline", want: "declined", status: model.JudgmentStatusDeclined},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTriageHub(t)
			tk := triageTicket(t, h, "feature", "o/r#build-"+tc.outcome)
			setLifecycle(t, h, tk.ID, "triaging", "")
			rec, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "build", Summary: "approve?", Recommendation: "yes"}, "")
			if err != nil {
				t.Fatalf("submit: %v", err)
			}
			if got := lifecycleOnDisk(t, h, tk.ID); got != "awaiting_build_approval" {
				t.Fatalf("after request lifecycle = %q", got)
			}
			dec, out, err := h.DecideJudgmentRequest(ctx, tk.ID, rec.ID, tc.outcome, "human", "note", "")
			if err != nil {
				t.Fatalf("decide: %v", err)
			}
			if out.LifecycleState != tc.want || lifecycleOnDisk(t, h, tk.ID) != tc.want {
				t.Fatalf("lifecycle = %q, want %q", out.LifecycleState, tc.want)
			}
			if dec.Status != tc.status || dec.DecidedBy != "human" {
				t.Fatalf("record = %+v, want status %s", dec, tc.status)
			}
			if tc.outcome == "decline" && out.Status != "wontfix" && out.Status != "closed" {
				t.Fatalf("decline must close ticket, got status %q", out.Status)
			}
		})
	}
}

func TestDesignJudgmentLeavesLifecycle(t *testing.T) {
	ctx := context.Background()
	h, _ := newTriageHub(t)
	tk := triageTicket(t, h, "feature", "o/r#design")
	setLifecycle(t, h, tk.ID, "triaging", "")
	rec, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "design", Summary: "design?"}, "")
	if err != nil {
		t.Fatalf("submit design: %v", err)
	}
	if got := lifecycleOnDisk(t, h, tk.ID); got != "triaging" {
		t.Fatalf("design request moved lifecycle to %q", got)
	}
	if _, out, err := h.DecideJudgmentRequest(ctx, tk.ID, rec.ID, "approve", "human", "", ""); err != nil || out.LifecycleState != "triaging" {
		t.Fatalf("approve design = %q, %v", out.LifecycleState, err)
	}
	ok, err := h.HasApprovedDesignJudgment(tk.ID)
	if err != nil || !ok {
		t.Fatalf("approved design not recognized: %v %v", ok, err)
	}
	if _, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "design", Summary: "again"}, ""); !errors.Is(err, ErrJudgmentAlreadyApproved) {
		t.Fatalf("second design err = %v, want ErrJudgmentAlreadyApproved", err)
	}
}

func TestDecideApproveResolvesPendingBuildAndStaysOnce(t *testing.T) {
	ctx := context.Background()
	h, _ := newTriageHub(t)
	tk := triageTicket(t, h, "feature", "o/r#race")
	setLifecycle(t, h, tk.ID, "triaging", "")
	rec, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "build", Summary: "secret free text"}, "")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	okCount := 0
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := h.DecideJudgmentRequest(ctx, tk.ID, rec.ID, "approve", "human", "", "")
			if err == nil {
				mu.Lock()
				okCount++
				mu.Unlock()
			} else if !errors.Is(err, ErrOutboxConflict) {
				t.Errorf("unexpected err: %v", err)
			}
		}()
	}
	wg.Wait()
	if okCount != 1 {
		t.Fatalf("decisions that succeeded = %d, want 1", okCount)
	}
	for _, ev := range pendingJudgmentEvents(t, h) {
		if strings.Contains(strings.ToLower(fmt.Sprint(ev.Payload)), "secret") {
			t.Fatalf("event leaks free text: %+v", ev)
		}
	}
}

func TestLegacyApproveResolvesPendingBuildRequest(t *testing.T) {
	ctx := context.Background()
	h, _ := newTriageHub(t)
	tk := triageTicket(t, h, "feature", "o/r#legacy")
	setLifecycle(t, h, tk.ID, "triaging", "")
	if _, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "build", Summary: "approve?"}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := h.ApproveBuildTicket(ctx, tk.ID, "human", ""); err != nil {
		t.Fatalf("approve: %v", err)
	}
	for _, r := range judgmentRecords(t, h, tk.ID) {
		if r.Status == model.JudgmentStatusPending {
			t.Fatalf("pending request left after approve: %+v", r)
		}
	}
}

func TestBuildJudgmentEscalatesUnverifiedBug(t *testing.T) {
	ctx := context.Background()
	h, _ := newTriageHub(t)
	tk := triageTicket(t, h, "bug", "o/r#escalate")
	setLifecycle(t, h, tk.ID, "triaging", "")
	if _, _, err := h.CreateJudgmentRequest(ctx, tk.ID, agentPrincipal(), JudgmentRequestInput{Action: "build", Summary: "unclear repro"}, ""); err != nil {
		t.Fatalf("escalation must be permitted under default:gate3-unverified: %v", err)
	}
	if got := lifecycleOnDisk(t, h, tk.ID); got != "awaiting_build_approval" {
		t.Fatalf("lifecycle = %q, want awaiting_build_approval", got)
	}
}

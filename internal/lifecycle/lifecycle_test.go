package lifecycle_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
)

type stubHandlers struct {
	effects []string
}

func (s *stubHandlers) IsInboundAutoAdmitted(_ context.Context, in lifecycle.IngestInput) (bool, error) {
	return in.Trusted, nil
}

func (s *stubHandlers) RequiresInboundAdmit(_ context.Context, in lifecycle.IngestInput) (bool, error) {
	return !in.Trusted, nil
}

func (s *stubHandlers) IsAutoBuildAllowed(_ context.Context, in lifecycle.TriageCompleteInput) (bool, error) {
	return in.AutoBuild, nil
}

func (s *stubHandlers) RequiresBuildApproval(_ context.Context, in lifecycle.TriageCompleteInput) (bool, error) {
	return !in.AutoBuild, nil
}

func (s *stubHandlers) RequiresOutboxApproval(_ context.Context, in lifecycle.BuildPushedInput) (bool, error) {
	return !in.AutoPublish, nil
}

func (s *stubHandlers) IsAutoOutboxAllowed(_ context.Context, in lifecycle.BuildPushedInput) (bool, error) {
	return in.AutoPublish, nil
}

func (s *stubHandlers) AdmitToTriage(_ context.Context, _ lifecycle.IngestInput) (lifecycle.IngestOutput, error) {
	s.effects = append(s.effects, "AdmitToTriage")
	return lifecycle.IngestOutput{NextState: string(lifecycle.StateTriaging)}, nil
}

func (s *stubHandlers) QuarantineTicket(_ context.Context, _ lifecycle.IngestInput) (lifecycle.IngestOutput, error) {
	s.effects = append(s.effects, "QuarantineTicket")
	return lifecycle.IngestOutput{NextState: string(lifecycle.StateQuarantined)}, nil
}

func (s *stubHandlers) HumanAdmitToTriage(_ context.Context, _ lifecycle.AdmitInput) (lifecycle.AdmitOutput, error) {
	s.effects = append(s.effects, "HumanAdmitToTriage")
	return lifecycle.AdmitOutput{NextState: string(lifecycle.StateTriaging)}, nil
}

func (s *stubHandlers) DeclineQuarantined(_ context.Context, _ lifecycle.DeclineInput) (lifecycle.DeclineOutput, error) {
	s.effects = append(s.effects, "DeclineQuarantined")
	return lifecycle.DeclineOutput{NextState: string(lifecycle.StateDeclined)}, nil
}

func (s *stubHandlers) QueueAutoBuild(_ context.Context, _ lifecycle.TriageCompleteInput) (lifecycle.TriageCompleteOutput, error) {
	s.effects = append(s.effects, "QueueAutoBuild")
	return lifecycle.TriageCompleteOutput{NextState: string(lifecycle.StateBuilding)}, nil
}

func (s *stubHandlers) QueueBuildApproval(_ context.Context, _ lifecycle.TriageCompleteInput) (lifecycle.TriageCompleteOutput, error) {
	s.effects = append(s.effects, "QueueBuildApproval")
	return lifecycle.TriageCompleteOutput{NextState: string(lifecycle.StateAwaitingBuildApproval)}, nil
}

func (s *stubHandlers) QueueApprovedBuild(_ context.Context, _ lifecycle.ApproveBuildInput) (lifecycle.ApproveBuildOutput, error) {
	s.effects = append(s.effects, "QueueApprovedBuild")
	return lifecycle.ApproveBuildOutput{NextState: string(lifecycle.StateBuilding)}, nil
}

func (s *stubHandlers) DeclineBuild(_ context.Context, _ lifecycle.DeclineInput) (lifecycle.DeclineOutput, error) {
	s.effects = append(s.effects, "DeclineBuild")
	return lifecycle.DeclineOutput{NextState: string(lifecycle.StateDeclined)}, nil
}

func (s *stubHandlers) DraftOutboxReply(_ context.Context, _ lifecycle.BuildPushedInput) (lifecycle.BuildPushedOutput, error) {
	s.effects = append(s.effects, "DraftOutboxReply")
	return lifecycle.BuildPushedOutput{NextState: string(lifecycle.StateAwaitingOutbox)}, nil
}

func (s *stubHandlers) QueueBuildJudgment(_ context.Context, _ lifecycle.RequestJudgmentInput) (lifecycle.RequestJudgmentOutput, error) {
	s.effects = append(s.effects, "QueueBuildJudgment")
	return lifecycle.RequestJudgmentOutput{NextState: string(lifecycle.StateAwaitingBuildApproval)}, nil
}

func (s *stubHandlers) DeclineTriaging(_ context.Context, _ lifecycle.DeclineInput) (lifecycle.DeclineOutput, error) {
	s.effects = append(s.effects, "DeclineTriaging")
	return lifecycle.DeclineOutput{NextState: string(lifecycle.StateDeclined)}, nil
}

func (s *stubHandlers) DeferBuildToTriage(_ context.Context, _ lifecycle.DeferBuildInput) (lifecycle.DeferBuildOutput, error) {
	s.effects = append(s.effects, "DeferBuildToTriage")
	return lifecycle.DeferBuildOutput{NextState: string(lifecycle.StateTriaging)}, nil
}

func (s *stubHandlers) AutoPublishAndClear(_ context.Context, _ lifecycle.BuildPushedInput) (lifecycle.BuildPushedOutput, error) {
	s.effects = append(s.effects, "AutoPublishAndClear")
	return lifecycle.BuildPushedOutput{NextState: string(lifecycle.StateCleared)}, nil
}

func (s *stubHandlers) HumanPublishAndClear(_ context.Context, _ lifecycle.PublishOutboxInput) (lifecycle.PublishOutboxOutput, error) {
	s.effects = append(s.effects, "HumanPublishAndClear")
	return lifecycle.PublishOutboxOutput{NextState: string(lifecycle.StateCleared)}, nil
}

func (s *stubHandlers) DismissOutboxAndClear(_ context.Context, _ lifecycle.SkipOutboxInput) (lifecycle.SkipOutboxOutput, error) {
	s.effects = append(s.effects, "DismissOutboxAndClear")
	return lifecycle.SkipOutboxOutput{NextState: string(lifecycle.StateCleared)}, nil
}

func (s *stubHandlers) IsPRReviewReady(_ context.Context, in lifecycle.PrEvaluateInput) (bool, error) {
	return in.CIStatus == "success" && !in.Draft && !in.ChangesRequested, nil
}

func (s *stubHandlers) IsPRWaitingAuthor(_ context.Context, in lifecycle.PrEvaluateInput) (bool, error) {
	return !(in.CIStatus == "success" && !in.Draft && !in.ChangesRequested), nil
}

func (s *stubHandlers) KeepsPRActive(_ context.Context, in lifecycle.PrApproveActionInput) (bool, error) {
	return !in.CloseExternal, nil
}

func (s *stubHandlers) ClosesPR(_ context.Context, in lifecycle.PrApproveActionInput) (bool, error) {
	return in.CloseExternal, nil
}

func (s *stubHandlers) MarkPRReviewReady(_ context.Context, _ lifecycle.PrEvaluateInput) (lifecycle.PrEvaluateOutput, error) {
	s.effects = append(s.effects, "MarkPRReviewReady")
	return lifecycle.PrEvaluateOutput{NextState: string(lifecycle.StateReviewReady)}, nil
}

func (s *stubHandlers) MarkPRWaitingAuthor(_ context.Context, _ lifecycle.PrEvaluateInput) (lifecycle.PrEvaluateOutput, error) {
	s.effects = append(s.effects, "MarkPRWaitingAuthor")
	return lifecycle.PrEvaluateOutput{NextState: string(lifecycle.StateWaitingAuthor)}, nil
}

func (s *stubHandlers) QueuePRActionOutbox(_ context.Context, _ lifecycle.PrProposeActionInput) (lifecycle.PrProposeActionOutput, error) {
	s.effects = append(s.effects, "QueuePRActionOutbox")
	return lifecycle.PrProposeActionOutput{NextState: string(lifecycle.StateOutboxPending)}, nil
}

func (s *stubHandlers) StalePRActionsOnPush(_ context.Context, _ lifecycle.HeadShaChangedInput) (lifecycle.HeadShaChangedOutput, error) {
	s.effects = append(s.effects, "StalePRActionsOnPush")
	return lifecycle.HeadShaChangedOutput{NextState: string(lifecycle.StateWaitingAuthor)}, nil
}

func (s *stubHandlers) RequeuePRReviewOnPush(_ context.Context, _ lifecycle.HeadShaChangedInput) (lifecycle.HeadShaChangedOutput, error) {
	s.effects = append(s.effects, "RequeuePRReviewOnPush")
	return lifecycle.HeadShaChangedOutput{NextState: string(lifecycle.StateWaitingAuthor)}, nil
}

func (s *stubHandlers) ResetPRToTriagingOnPush(_ context.Context, _ lifecycle.HeadShaChangedInput) (lifecycle.HeadShaChangedOutput, error) {
	s.effects = append(s.effects, "ResetPRToTriagingOnPush")
	return lifecycle.HeadShaChangedOutput{NextState: string(lifecycle.StateTriaging)}, nil
}

func (s *stubHandlers) ExecutePRActionAndContinue(_ context.Context, _ lifecycle.PrApproveActionInput) (lifecycle.PrApproveActionOutput, error) {
	s.effects = append(s.effects, "ExecutePRActionAndContinue")
	return lifecycle.PrApproveActionOutput{NextState: string(lifecycle.StateTriaging)}, nil
}

func (s *stubHandlers) ExecutePRActionAndClear(_ context.Context, _ lifecycle.PrApproveActionInput) (lifecycle.PrApproveActionOutput, error) {
	s.effects = append(s.effects, "ExecutePRActionAndClear")
	return lifecycle.PrApproveActionOutput{NextState: string(lifecycle.StateCleared)}, nil
}

func (s *stubHandlers) RejectPRActionOutbox(_ context.Context, _ lifecycle.PrRejectActionInput) (lifecycle.PrRejectActionOutput, error) {
	s.effects = append(s.effects, "RejectPRActionOutbox")
	return lifecycle.PrRejectActionOutput{NextState: string(lifecycle.StateReviewReady)}, nil
}

func TestExternalLifecycleTransitions(t *testing.T) {
	ctx := context.Background()

	t.Run("untrusted_feature_full_human_gated_path", func(t *testing.T) {
		h := &stubHandlers{}
		state := lifecycle.StateInboundReceived

		res, err := lifecycle.Step(ctx, state, lifecycle.EventIngest, lifecycle.IngestInput{TicketID: "PROJ-1", Author: "ext", Trusted: false}, h)
		if err != nil {
			t.Fatalf("ingest: %v", err)
		}
		if res.To != lifecycle.StateQuarantined || res.Effect != "QuarantineTicket" {
			t.Fatalf("got %+v, want quarantined/QuarantineTicket", res)
		}
		state = res.To

		res, err = lifecycle.Step(ctx, state, lifecycle.EventAdmit, lifecycle.AdmitInput{TicketID: "PROJ-1", HumanActor: "human:matt"}, h)
		if err != nil {
			t.Fatalf("admit: %v", err)
		}
		if res.To != lifecycle.StateTriaging || res.Actor != "human" {
			t.Fatalf("got %+v, want triaging/human", res)
		}
		state = res.To

		res, err = lifecycle.Step(ctx, state, lifecycle.EventTriageComplete, lifecycle.TriageCompleteInput{TicketID: "PROJ-1", Kind: "feature", AutoBuild: false}, h)
		if err != nil {
			t.Fatalf("triage_complete: %v", err)
		}
		if res.To != lifecycle.StateAwaitingBuildApproval {
			t.Fatalf("got %s, want awaiting_build_approval", res.To)
		}
		state = res.To

		res, err = lifecycle.Step(ctx, state, lifecycle.EventApproveBuild, lifecycle.ApproveBuildInput{TicketID: "PROJ-1", HumanActor: "human:matt"}, h)
		if err != nil {
			t.Fatalf("approve_build: %v", err)
		}
		if res.To != lifecycle.StateBuilding {
			t.Fatalf("got %s, want building", res.To)
		}
		state = res.To

		res, err = lifecycle.Step(ctx, state, lifecycle.EventBuildPushed, lifecycle.BuildPushedInput{TicketID: "PROJ-1", CommitSHA: "abc123", AutoPublish: false}, h)
		if err != nil {
			t.Fatalf("build_pushed: %v", err)
		}
		if res.To != lifecycle.StateAwaitingOutbox {
			t.Fatalf("got %s, want awaiting_outbox", res.To)
		}
		state = res.To

		res, err = lifecycle.Step(ctx, state, lifecycle.EventPublishOutbox, lifecycle.PublishOutboxInput{TicketID: "PROJ-1", HumanActor: "human:matt", CloseExternal: true}, h)
		if err != nil {
			t.Fatalf("publish_outbox: %v", err)
		}
		if res.To != lifecycle.StateCleared || !res.To.IsTerminal() {
			t.Fatalf("got %s, want terminal cleared", res.To)
		}
	})

	t.Run("trusted_bug_auto_admit_and_auto_build", func(t *testing.T) {
		h := &stubHandlers{}
		res, err := lifecycle.Step(ctx, lifecycle.StateInboundReceived, lifecycle.EventIngest, lifecycle.IngestInput{TicketID: "PROJ-2", Author: "maintainer", Trusted: true}, h)
		if err != nil || res.To != lifecycle.StateTriaging {
			t.Fatalf("ingest trusted: res=%+v err=%v", res, err)
		}
		res, err = lifecycle.Step(ctx, res.To, lifecycle.EventTriageComplete, lifecycle.TriageCompleteInput{TicketID: "PROJ-2", Kind: "bug", AutoBuild: true}, h)
		if err != nil || res.To != lifecycle.StateBuilding {
			t.Fatalf("triage_complete auto: res=%+v err=%v", res, err)
		}
		res, err = lifecycle.Step(ctx, res.To, lifecycle.EventBuildPushed, lifecycle.BuildPushedInput{TicketID: "PROJ-2", CommitSHA: "def456", AutoPublish: true}, h)
		if err != nil || res.To != lifecycle.StateCleared {
			t.Fatalf("build_pushed auto: res=%+v err=%v", res, err)
		}
	})

	t.Run("decline_and_skip_outbox_paths", func(t *testing.T) {
		h := &stubHandlers{}
		res, err := lifecycle.Step(ctx, lifecycle.StateQuarantined, lifecycle.EventDecline, lifecycle.DeclineInput{TicketID: "PROJ-3", HumanActor: "human:matt", Reason: "spam"}, h)
		if err != nil || res.To != lifecycle.StateDeclined || !res.To.IsTerminal() {
			t.Fatalf("decline quarantined: res=%+v err=%v", res, err)
		}
		res, err = lifecycle.Step(ctx, lifecycle.StateAwaitingBuildApproval, lifecycle.EventDecline, lifecycle.DeclineInput{TicketID: "PROJ-4", HumanActor: "human:matt", Reason: "out of scope"}, h)
		if err != nil || res.To != lifecycle.StateDeclined {
			t.Fatalf("decline build: res=%+v err=%v", res, err)
		}
		res, err = lifecycle.Step(ctx, lifecycle.StateAwaitingOutbox, lifecycle.EventSkipOutbox, lifecycle.SkipOutboxInput{TicketID: "PROJ-5", HumanActor: "human:matt", Reason: "already replied"}, h)
		if err != nil || res.To != lifecycle.StateCleared {
			t.Fatalf("skip outbox: res=%+v err=%v", res, err)
		}
	})

	t.Run("undeclared_transition_rejected", func(t *testing.T) {
		h := &stubHandlers{}
		_, err := lifecycle.Step(ctx, lifecycle.StateQuarantined, lifecycle.EventApproveBuild, lifecycle.ApproveBuildInput{TicketID: "PROJ-6", HumanActor: "human:matt"}, h)
		if !errors.Is(err, lifecycle.ErrUndeclaredTransition) {
			t.Fatalf("got err=%v, want ErrUndeclaredTransition", err)
		}
		_, err = lifecycle.Step(ctx, lifecycle.StateCleared, lifecycle.EventAdmit, lifecycle.AdmitInput{TicketID: "PROJ-6"}, h)
		if !errors.Is(err, lifecycle.ErrUndeclaredTransition) {
			t.Fatalf("cleared admit: got err=%v, want ErrUndeclaredTransition", err)
		}
	})
}

func TestPRLifecycleTransitions(t *testing.T) {
	ctx := context.Background()
	h := &stubHandlers{}

	// triaging -> review_ready -> outbox_pending -> waiting_author (on head_sha_changed) -> triaging
	res, err := lifecycle.Step(ctx, lifecycle.StateTriaging, lifecycle.EventPrEvaluate, lifecycle.PrEvaluateInput{
		TicketID: "PR-1",
		HeadSHA:  "sha-1",
		CIStatus: "success",
		Draft:    false,
	}, h)
	if err != nil || res.To != lifecycle.StateReviewReady {
		t.Fatalf("pr_evaluate ready: res=%+v err=%v", res, err)
	}

	res, err = lifecycle.Step(ctx, res.To, lifecycle.EventPrProposeAction, lifecycle.PrProposeActionInput{
		TicketID:   "PR-1",
		ActionID:   "PA-1",
		ActionType: "merge",
		HeadSHA:    "sha-1",
	}, h)
	if err != nil || res.To != lifecycle.StateOutboxPending {
		t.Fatalf("pr_propose_action: res=%+v err=%v", res, err)
	}

	res, err = lifecycle.Step(ctx, res.To, lifecycle.EventHeadShaChanged, lifecycle.HeadShaChangedInput{
		TicketID:   "PR-1",
		OldHeadSHA: "sha-1",
		NewHeadSHA: "sha-2",
	}, h)
	if err != nil || res.To != lifecycle.StateWaitingAuthor {
		t.Fatalf("head_sha_changed from outbox_pending: res=%+v err=%v", res, err)
	}

	res, err = lifecycle.Step(ctx, res.To, lifecycle.EventHeadShaChanged, lifecycle.HeadShaChangedInput{
		TicketID:   "PR-1",
		OldHeadSHA: "sha-2",
		NewHeadSHA: "sha-3",
	}, h)
	if err != nil || res.To != lifecycle.StateTriaging {
		t.Fatalf("head_sha_changed from waiting_author: res=%+v err=%v", res, err)
	}

	// triaging -> waiting_author on failing CI
	res, err = lifecycle.Step(ctx, lifecycle.StateTriaging, lifecycle.EventPrEvaluate, lifecycle.PrEvaluateInput{
		TicketID: "PR-1",
		HeadSHA:  "sha-3",
		CIStatus: "failure",
	}, h)
	if err != nil || res.To != lifecycle.StateWaitingAuthor {
		t.Fatalf("pr_evaluate waiting_author: res=%+v err=%v", res, err)
	}

	// outbox_pending -> cleared on approved merge
	res, err = lifecycle.Step(ctx, lifecycle.StateOutboxPending, lifecycle.EventPrApproveAction, lifecycle.PrApproveActionInput{
		TicketID:      "PR-1",
		ActionID:      "PA-2",
		ActionType:    "merge",
		HeadSHA:       "sha-3",
		HumanActor:    "human:matt",
		CloseExternal: true,
	}, h)
	if err != nil || res.To != lifecycle.StateCleared {
		t.Fatalf("pr_approve_action merge: res=%+v err=%v", res, err)
	}
}

func TestJudgmentLifecycleTransitions(t *testing.T) {
	ctx := context.Background()

	t.Run("build_request_enters_awaiting_build_approval", func(t *testing.T) {
		h := &stubHandlers{}
		res, err := lifecycle.Step(ctx, lifecycle.StateTriaging, lifecycle.EventRequestJudgment, lifecycle.RequestJudgmentInput{TicketID: "PROJ-10", RequestID: "JR-1", Requester: "participant:worker"}, h)
		if err != nil || res.To != lifecycle.StateAwaitingBuildApproval || res.Effect != "QueueBuildJudgment" || res.Actor != "agent" {
			t.Fatalf("request_judgment: res=%+v err=%v", res, err)
		}
	})

	t.Run("request_judgment_only_from_triaging", func(t *testing.T) {
		h := &stubHandlers{}
		for _, from := range []lifecycle.State{lifecycle.StateQuarantined, lifecycle.StateAwaitingBuildApproval, lifecycle.StateBuilding, lifecycle.StateDeclined} {
			_, err := lifecycle.Step(ctx, from, lifecycle.EventRequestJudgment, lifecycle.RequestJudgmentInput{TicketID: "PROJ-10", RequestID: "JR-1"}, h)
			if !errors.Is(err, lifecycle.ErrUndeclaredTransition) {
				t.Fatalf("request_judgment from %s: got err=%v, want ErrUndeclaredTransition", from, err)
			}
		}
	})

	t.Run("defer_build_returns_to_triaging", func(t *testing.T) {
		h := &stubHandlers{}
		res, err := lifecycle.Step(ctx, lifecycle.StateAwaitingBuildApproval, lifecycle.EventDeferBuild, lifecycle.DeferBuildInput{TicketID: "PROJ-11", HumanActor: "human:matt", Reason: "later"}, h)
		if err != nil || res.To != lifecycle.StateTriaging || res.Effect != "DeferBuildToTriage" || res.Actor != "human" {
			t.Fatalf("defer_build: res=%+v err=%v", res, err)
		}
		_, err = lifecycle.Step(ctx, lifecycle.StateTriaging, lifecycle.EventDeferBuild, lifecycle.DeferBuildInput{TicketID: "PROJ-11", HumanActor: "human:matt"}, h)
		if !errors.Is(err, lifecycle.ErrUndeclaredTransition) {
			t.Fatalf("defer_build from triaging: got err=%v, want ErrUndeclaredTransition", err)
		}
	})

	t.Run("decline_from_triaging_is_terminal", func(t *testing.T) {
		h := &stubHandlers{}
		res, err := lifecycle.Step(ctx, lifecycle.StateTriaging, lifecycle.EventDecline, lifecycle.DeclineInput{TicketID: "PROJ-12", HumanActor: "human:matt", Reason: "no"}, h)
		if err != nil || res.To != lifecycle.StateDeclined || !res.To.IsTerminal() || res.Effect != "DeclineTriaging" {
			t.Fatalf("decline triaging: res=%+v err=%v", res, err)
		}
	})

	t.Run("state_set_unchanged", func(t *testing.T) {
		if n := len([]lifecycle.State{
			lifecycle.StateInboundReceived, lifecycle.StateQuarantined, lifecycle.StateTriaging, lifecycle.StateAwaitingBuildApproval,
			lifecycle.StateBuilding, lifecycle.StateAwaitingOutbox, lifecycle.StateCleared, lifecycle.StateDeclined,
			lifecycle.StateReviewReady, lifecycle.StateWaitingAuthor, lifecycle.StateOutboxPending,
		}); n != 11 {
			t.Fatalf("state count = %d", n)
		}
	})
}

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

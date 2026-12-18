package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// EditComment edits an existing comment's body in place, appending the prior body,
// editor, and timestamp to EditHistory, saving Markdown + SQLite, and publishing comment.updated.
func (h *Hub) EditComment(ticketID, commentID string, in EditCommentInput) (model.Ticket, model.Comment, error) {
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		return model.Ticket{}, model.Comment{}, errors.New("actor is required")
	}
	hasBody := strings.TrimSpace(in.Body) != ""
	if !hasBody && in.CloseIssue == nil {
		return model.Ticket{}, model.Comment{}, errors.New("comment body or close_issue is required")
	}
	if len(in.Body) > model.MaxBodyBytes {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("comment body exceeds %d bytes", model.MaxBodyBytes)
	}

	existing, _, err := h.GetTicket(ticketID, in.ScopeProject)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	now := time.Now().UTC()
	updated, comment, err := h.store.UpdateComment(existing.ID, commentID, func(c *model.Comment) error {
		if in.CloseIssue != nil {
			if *in.CloseIssue && c.EffectiveVisibility() != model.VisibilityPublic {
				return errors.New("close_issue requires visibility=public")
			}
			c.CloseIssue = *in.CloseIssue
		}
		if hasBody && in.Body != c.Body {
			c.EditHistory = append(c.EditHistory, model.CommentRevision{
				Body:     c.Body,
				EditedBy: actor,
				EditedAt: now,
			})
			c.Body = in.Body
		}
		return nil
	})
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	ev, err := h.index.UpdateCommentAndEvent(updated, comment, model.Event{
		Type:      "comment.updated",
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     actor,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload: map[string]any{
			"comment_id":         comment.ID,
			"edit_history_count": len(comment.EditHistory),
		},
	})
	if err != nil {
		return updated, comment, fmt.Errorf("index comment after disk write (run reindex): %w", err)
	}
	h.bus.TryPub(ev, eventTopic)
	return updated, comment, nil
}

type hubLifecycleHandlers struct{}

func (hubLifecycleHandlers) IsInboundAutoAdmitted(_ context.Context, in lifecycle.IngestInput) (bool, error) {
	return in.Trusted, nil
}

func (hubLifecycleHandlers) RequiresInboundAdmit(_ context.Context, in lifecycle.IngestInput) (bool, error) {
	return !in.Trusted, nil
}

func (hubLifecycleHandlers) IsAutoBuildAllowed(_ context.Context, in lifecycle.TriageCompleteInput) (bool, error) {
	return in.AutoBuild, nil
}

func (hubLifecycleHandlers) RequiresBuildApproval(_ context.Context, in lifecycle.TriageCompleteInput) (bool, error) {
	return !in.AutoBuild, nil
}

func (hubLifecycleHandlers) RequiresOutboxApproval(_ context.Context, in lifecycle.BuildPushedInput) (bool, error) {
	return !in.AutoPublish, nil
}

func (hubLifecycleHandlers) IsAutoOutboxAllowed(_ context.Context, in lifecycle.BuildPushedInput) (bool, error) {
	return in.AutoPublish, nil
}

func (hubLifecycleHandlers) AdmitToTriage(_ context.Context, _ lifecycle.IngestInput) (lifecycle.IngestOutput, error) {
	return lifecycle.IngestOutput{NextState: string(lifecycle.StateTriaging)}, nil
}

func (hubLifecycleHandlers) QuarantineTicket(_ context.Context, _ lifecycle.IngestInput) (lifecycle.IngestOutput, error) {
	return lifecycle.IngestOutput{NextState: string(lifecycle.StateQuarantined)}, nil
}

func (hubLifecycleHandlers) HumanAdmitToTriage(_ context.Context, _ lifecycle.AdmitInput) (lifecycle.AdmitOutput, error) {
	return lifecycle.AdmitOutput{NextState: string(lifecycle.StateTriaging)}, nil
}

func (hubLifecycleHandlers) DeclineQuarantined(_ context.Context, _ lifecycle.DeclineInput) (lifecycle.DeclineOutput, error) {
	return lifecycle.DeclineOutput{NextState: string(lifecycle.StateDeclined)}, nil
}

func (hubLifecycleHandlers) QueueAutoBuild(_ context.Context, _ lifecycle.TriageCompleteInput) (lifecycle.TriageCompleteOutput, error) {
	return lifecycle.TriageCompleteOutput{NextState: string(lifecycle.StateBuilding)}, nil
}

func (hubLifecycleHandlers) QueueBuildApproval(_ context.Context, _ lifecycle.TriageCompleteInput) (lifecycle.TriageCompleteOutput, error) {
	return lifecycle.TriageCompleteOutput{NextState: string(lifecycle.StateAwaitingBuildApproval)}, nil
}

func (hubLifecycleHandlers) QueueApprovedBuild(_ context.Context, _ lifecycle.ApproveBuildInput) (lifecycle.ApproveBuildOutput, error) {
	return lifecycle.ApproveBuildOutput{NextState: string(lifecycle.StateBuilding)}, nil
}

func (hubLifecycleHandlers) DeclineBuild(_ context.Context, _ lifecycle.DeclineInput) (lifecycle.DeclineOutput, error) {
	return lifecycle.DeclineOutput{NextState: string(lifecycle.StateDeclined)}, nil
}

func (hubLifecycleHandlers) DraftOutboxReply(_ context.Context, _ lifecycle.BuildPushedInput) (lifecycle.BuildPushedOutput, error) {
	return lifecycle.BuildPushedOutput{NextState: string(lifecycle.StateAwaitingOutbox)}, nil
}

func (hubLifecycleHandlers) AutoPublishAndClear(_ context.Context, _ lifecycle.BuildPushedInput) (lifecycle.BuildPushedOutput, error) {
	return lifecycle.BuildPushedOutput{NextState: string(lifecycle.StateCleared)}, nil
}

func (hubLifecycleHandlers) HumanPublishAndClear(_ context.Context, _ lifecycle.PublishOutboxInput) (lifecycle.PublishOutboxOutput, error) {
	return lifecycle.PublishOutboxOutput{NextState: string(lifecycle.StateCleared)}, nil
}

func (hubLifecycleHandlers) DismissOutboxAndClear(_ context.Context, _ lifecycle.SkipOutboxInput) (lifecycle.SkipOutboxOutput, error) {
	return lifecycle.SkipOutboxOutput{NextState: string(lifecycle.StateCleared)}, nil
}

func (hubLifecycleHandlers) IsPRReviewReady(_ context.Context, in lifecycle.PrEvaluateInput) (bool, error) {
	return in.CIStatus == "success" && !in.Draft && !in.ChangesRequested, nil
}

func (hubLifecycleHandlers) IsPRWaitingAuthor(_ context.Context, in lifecycle.PrEvaluateInput) (bool, error) {
	return !(in.CIStatus == "success" && !in.Draft && !in.ChangesRequested), nil
}

func (hubLifecycleHandlers) KeepsPRActive(_ context.Context, in lifecycle.PrApproveActionInput) (bool, error) {
	return !in.CloseExternal, nil
}

func (hubLifecycleHandlers) ClosesPR(_ context.Context, in lifecycle.PrApproveActionInput) (bool, error) {
	return in.CloseExternal, nil
}

func (hubLifecycleHandlers) MarkPRReviewReady(_ context.Context, _ lifecycle.PrEvaluateInput) (lifecycle.PrEvaluateOutput, error) {
	return lifecycle.PrEvaluateOutput{NextState: string(lifecycle.StateReviewReady)}, nil
}

func (hubLifecycleHandlers) MarkPRWaitingAuthor(_ context.Context, _ lifecycle.PrEvaluateInput) (lifecycle.PrEvaluateOutput, error) {
	return lifecycle.PrEvaluateOutput{NextState: string(lifecycle.StateWaitingAuthor)}, nil
}

func (hubLifecycleHandlers) QueuePRActionOutbox(_ context.Context, _ lifecycle.PrProposeActionInput) (lifecycle.PrProposeActionOutput, error) {
	return lifecycle.PrProposeActionOutput{NextState: string(lifecycle.StateOutboxPending)}, nil
}

func (hubLifecycleHandlers) StalePRActionsOnPush(_ context.Context, _ lifecycle.HeadShaChangedInput) (lifecycle.HeadShaChangedOutput, error) {
	return lifecycle.HeadShaChangedOutput{NextState: string(lifecycle.StateWaitingAuthor)}, nil
}

func (hubLifecycleHandlers) RequeuePRReviewOnPush(_ context.Context, _ lifecycle.HeadShaChangedInput) (lifecycle.HeadShaChangedOutput, error) {
	return lifecycle.HeadShaChangedOutput{NextState: string(lifecycle.StateWaitingAuthor)}, nil
}

func (hubLifecycleHandlers) ResetPRToTriagingOnPush(_ context.Context, _ lifecycle.HeadShaChangedInput) (lifecycle.HeadShaChangedOutput, error) {
	return lifecycle.HeadShaChangedOutput{NextState: string(lifecycle.StateTriaging)}, nil
}

func (hubLifecycleHandlers) ExecutePRActionAndContinue(_ context.Context, _ lifecycle.PrApproveActionInput) (lifecycle.PrApproveActionOutput, error) {
	return lifecycle.PrApproveActionOutput{NextState: string(lifecycle.StateTriaging)}, nil
}

func (hubLifecycleHandlers) ExecutePRActionAndClear(_ context.Context, _ lifecycle.PrApproveActionInput) (lifecycle.PrApproveActionOutput, error) {
	return lifecycle.PrApproveActionOutput{NextState: string(lifecycle.StateCleared)}, nil
}

func (hubLifecycleHandlers) RejectPRActionOutbox(_ context.Context, _ lifecycle.PrRejectActionInput) (lifecycle.PrRejectActionOutput, error) {
	return lifecycle.PrRejectActionOutput{NextState: string(lifecycle.StateReviewReady)}, nil
}

func (h *Hub) transitionLifecycle(ctx context.Context, ticketID string, event lifecycle.Event, input any, actor, eventType, scopeProject string) (model.Ticket, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	existing, _, err := h.GetTicket(ticketID, scopeProject)
	if err != nil {
		return model.Ticket{}, err
	}
	oldStatus := existing.Status
	oldReq := existing.Request
	curState := lifecycle.State(existing.LifecycleState)
	res, err := lifecycle.Step(ctx, curState, event, input, hubLifecycleHandlers{})
	if err != nil {
		if errors.Is(err, lifecycle.ErrUndeclaredTransition) {
			return model.Ticket{}, fmt.Errorf("%w: %v", ErrOutboxConflict, err)
		}
		return model.Ticket{}, err
	}

	if actor == "" {
		actor = "human"
	}

	var boardType string
	if proj, perr := h.store.GetProject(existing.Project); perr == nil {
		boardType = proj.EffectiveType()
	}

	updated, err := h.store.UpdateTicket(existing.ID, func(t *model.Ticket) error {
		t.LifecycleState = string(res.To)
		if res.To == lifecycle.StateDeclined {
			if model.IsValidStatusForType(boardType, "wontfix") {
				t.Status = "wontfix"
			} else if model.IsValidStatusForType(boardType, "closed") {
				t.Status = "closed"
			}
		}
		return nil
	})
	if err != nil {
		return model.Ticket{}, err
	}

	ev, err := h.index.UpsertTicketAndEvent(updated, model.Event{
		Type:      eventType,
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     actor,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload: map[string]any{
			"from_lifecycle":  string(res.From),
			"to_lifecycle":    string(res.To),
			"lifecycle_event": string(res.Event),
		},
	}, "")
	if err != nil {
		return updated, fmt.Errorf("index ticket after disk write (run reindex): %w", err)
	}
	h.bus.TryPub(ev, eventTopic)
	if updated.Status != oldStatus {
		payload := map[string]any{"from": oldStatus, "to": updated.Status}
		h.enrichStatusChangePayload(payload, updated, oldStatus, oldReq)
		sev, serr := h.index.AppendEvent(model.Event{
			Type:           "ticket.status_changed",
			Project:        updated.Project,
			TicketID:       updated.ID,
			DisplayID:      updated.DisplayID(),
			Status:         updated.Status,
			Kind:           updated.Kind,
			Actor:          actor,
			LifecycleState: updated.LifecycleState,
			Watchers:       updated.Watchers,
			Topics:         updated.Topics,
			Payload:        payload,
		})
		if serr == nil {
			h.bus.TryPub(sev, eventTopic)
		}
		h.notifyDependentsFulfillmentChanged(updated, model.StatusFulfillment(oldStatus, oldReq), model.DependencyFulfillment(updated), actor)
	}
	return updated, nil
}

// AdmitTicket transitions a Gate 1 quarantined ticket to triaging.
func (h *Hub) AdmitTicket(ctx context.Context, ticketID, actor, scopeProject string) (model.Ticket, error) {
	return h.transitionLifecycle(ctx, ticketID, lifecycle.EventAdmit, lifecycle.AdmitInput{
		TicketID:   ticketID,
		HumanActor: actor,
	}, actor, "ticket.admitted", scopeProject)
}

// DeclineQuarantinedTicket transitions a Gate 1 quarantined ticket to declined.
func (h *Hub) DeclineQuarantinedTicket(ctx context.Context, ticketID, actor, reason, scopeProject string) (model.Ticket, error) {
	return h.transitionLifecycle(ctx, ticketID, lifecycle.EventDecline, lifecycle.DeclineInput{
		TicketID:   ticketID,
		HumanActor: actor,
		Reason:     reason,
	}, actor, "ticket.declined", scopeProject)
}

// ApproveBuildTicket transitions a Gate 3 awaiting_build_approval ticket to building.
func (h *Hub) ApproveBuildTicket(ctx context.Context, ticketID, actor, scopeProject string) (model.Ticket, error) {
	return h.transitionLifecycle(ctx, ticketID, lifecycle.EventApproveBuild, lifecycle.ApproveBuildInput{
		TicketID:   ticketID,
		HumanActor: actor,
	}, actor, "ticket.build_approved", scopeProject)
}

// DeclineBuildTicket transitions a Gate 3 awaiting_build_approval ticket to declined.
func (h *Hub) DeclineBuildTicket(ctx context.Context, ticketID, actor, reason, scopeProject string) (model.Ticket, error) {
	return h.transitionLifecycle(ctx, ticketID, lifecycle.EventDecline, lifecycle.DeclineInput{
		TicketID:   ticketID,
		HumanActor: actor,
		Reason:     reason,
	}, actor, "ticket.declined", scopeProject)
}

// SkipOutboxTicket transitions a Gate 5/6 awaiting_outbox ticket to cleared without posting an outbound reply.
func (h *Hub) SkipOutboxTicket(ctx context.Context, ticketID, actor, reason, scopeProject string) (model.Ticket, error) {
	return h.transitionLifecycle(ctx, ticketID, lifecycle.EventSkipOutbox, lifecycle.SkipOutboxInput{
		TicketID:   ticketID,
		HumanActor: actor,
		Reason:     reason,
	}, actor, "ticket.outbox_skipped", scopeProject)
}

// CreatePolicyProposalInput holds parameters for submitting a policy change proposal to /outbox.
type CreatePolicyProposalInput struct {
	Project    string
	Title      string
	Rationale  string
	ProposedBy string
	Changes    map[string]any
}

// CreatePolicyProposal persists a new pending policy change proposal and publishes an event.
func (h *Hub) CreatePolicyProposal(in CreatePolicyProposalInput) (model.PolicyProposal, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return model.PolicyProposal{}, errors.New("title is required")
	}
	proposedBy := strings.TrimSpace(in.ProposedBy)
	if proposedBy == "" {
		return model.PolicyProposal{}, errors.New("proposed_by is required")
	}
	project := strings.ToLower(strings.TrimSpace(in.Project))
	if project != "" {
		if _, err := h.store.GetProject(project); err != nil {
			return model.PolicyProposal{}, err
		}
	}

	p, err := h.store.CreatePolicyProposal(model.PolicyProposal{
		Project:    project,
		Title:      title,
		Rationale:  strings.TrimSpace(in.Rationale),
		ProposedBy: proposedBy,
		Status:     model.PolicyProposalPending,
		Changes:    in.Changes,
	})
	if err != nil {
		return model.PolicyProposal{}, err
	}
	h.bus.TryPub(model.Event{
		Type:    "policy.proposal.created",
		Project: p.Project,
		Actor:   p.ProposedBy,
		Payload: map[string]any{
			"proposal_id": p.ID,
			"title":       p.Title,
			"status":      p.Status,
		},
	}, eventTopic)
	return p, nil
}

// ListPolicyProposals returns policy proposals, optionally filtered by status.
func (h *Hub) ListPolicyProposals(status string) ([]model.PolicyProposal, error) {
	return h.store.ListPolicyProposals(status)
}

// ApprovePolicyProposal marks a pending policy proposal as approved by a human.
func (h *Hub) ApprovePolicyProposal(pid, actor string) (model.PolicyProposal, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "human"
	}
	now := time.Now().UTC()
	p, err := h.store.UpdatePolicyProposal(pid, func(prop *model.PolicyProposal) error {
		if prop.Status != model.PolicyProposalPending {
			return fmt.Errorf("%w: proposal %s is already %s", ErrOutboxConflict, prop.ID, prop.Status)
		}
		prop.Status = model.PolicyProposalApproved
		prop.ReviewedBy = actor
		prop.ReviewedAt = &now
		return nil
	})
	if err != nil {
		return model.PolicyProposal{}, err
	}
	h.bus.TryPub(model.Event{
		Type:    "policy.proposal.approved",
		Project: p.Project,
		Actor:   actor,
		Payload: map[string]any{
			"proposal_id": p.ID,
			"status":      p.Status,
		},
	}, eventTopic)
	return p, nil
}

// RejectPolicyProposal marks a pending policy proposal as rejected by a human.
func (h *Hub) RejectPolicyProposal(pid, actor string) (model.PolicyProposal, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "human"
	}
	now := time.Now().UTC()
	p, err := h.store.UpdatePolicyProposal(pid, func(prop *model.PolicyProposal) error {
		if prop.Status != model.PolicyProposalPending {
			return fmt.Errorf("%w: proposal %s is already %s", ErrOutboxConflict, prop.ID, prop.Status)
		}
		prop.Status = model.PolicyProposalRejected
		prop.ReviewedBy = actor
		prop.ReviewedAt = &now
		return nil
	})
	if err != nil {
		return model.PolicyProposal{}, err
	}
	h.bus.TryPub(model.Event{
		Type:    "policy.proposal.rejected",
		Project: p.Project,
		Actor:   actor,
		Payload: map[string]any{
			"proposal_id": p.ID,
			"status":      p.Status,
		},
	}, eventTopic)
	return p, nil
}

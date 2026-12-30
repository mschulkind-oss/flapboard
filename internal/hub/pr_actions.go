package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// Architecture and invariants: docs/reference/github-pr-lifecycle.md

var (
	// ErrStaleHeadSHA is returned when a SHA-pinned PR action no longer matches the PR's head_sha.
	ErrStaleHeadSHA = errors.New("head_sha_changed")
	// ErrDraftPRMerge is returned when a merge action is proposed or executed on a draft PR.
	ErrDraftPRMerge = errors.New("cannot merge draft PR")
)

// PRCreateResult holds the URL and number returned by creating a GitHub PR.
type PRCreateResult struct {
	Number int
	URL    string
	Key    string
}

// PRMutator executes approved outbound GitHub PR mutations.
type PRMutator interface {
	ReplyPR(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error)
	SubmitReview(ctx context.Context, ref model.ExternalRef, headSHA, event, body string) error
	MergePR(ctx context.Context, ref model.ExternalRef, headSHA, mergeMethod string) error
	ClosePR(ctx context.Context, ref model.ExternalRef) error
	ApproveForkCI(ctx context.Context, ref model.ExternalRef, headSHA string) error
	CreatePR(ctx context.Context, repo, baseBranch, headBranch, title, body string) (PRCreateResult, error)
}

// ProposePRActionInput describes an agent-proposed outbound PR action queued in /outbox.
type ProposePRActionInput struct {
	TicketID         string
	Type             string
	HeadSHA          string
	ReviewEvent      string
	MergeMethod      string
	Body             string
	Repo             string
	BaseBranch       string
	HeadBranch       string
	Title            string
	Actor            string
	ScopeProject     string
	OverrideCIStatus bool
}

// ApprovePRActionInput describes human approval of a pending /outbox PRAction.
type ApprovePRActionInput struct {
	Actor        string
	Body         *string
	ScopeProject string
}

// RejectPRActionInput describes human rejection of a pending /outbox PRAction.
type RejectPRActionInput struct {
	Actor        string
	Reason       string
	ScopeProject string
}

// ProposePRAction validates, persists, and queues a SHA-pinned outbound PR action in /outbox.
func (h *Hub) ProposePRAction(ctx context.Context, in ProposePRActionInput) (model.Ticket, model.PRAction, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ticket, _, err := h.GetTicket(in.TicketID, in.ScopeProject)
	if err != nil {
		return model.Ticket{}, model.PRAction{}, err
	}
	if err := gate1Refusal(ticket); err != nil {
		return model.Ticket{}, model.PRAction{}, err
	}

	actionType := strings.ToLower(strings.TrimSpace(in.Type))
	headSHA := strings.TrimSpace(in.HeadSHA)
	if actionType != model.PRActionCreatePR {
		if ticket.ExternalRef == nil || !ticket.IsGitHub() {
			return model.Ticket{}, model.PRAction{}, fmt.Errorf("ticket %s is not GitHub-sourced", ticket.ID)
		}
		if headSHA == "" {
			headSHA = strings.TrimSpace(ticket.ExternalRef.HeadSHA)
		}
		if headSHA == "" {
			return model.Ticket{}, model.PRAction{}, fmt.Errorf("head_sha is required for %s action", actionType)
		}
		if cur := strings.TrimSpace(ticket.ExternalRef.HeadSHA); cur != "" && headSHA != cur {
			return model.Ticket{}, model.PRAction{}, fmt.Errorf("%w: proposed head_sha %s != current %s", ErrStaleHeadSHA, headSHA, cur)
		}
	}

	if actionType == model.PRActionMerge {
		if strings.EqualFold(strings.TrimSpace(ticket.Context["pr_draft"]), "true") {
			return model.Ticket{}, model.PRAction{}, fmt.Errorf("%w: ticket %s is a draft PR", ErrDraftPRMerge, ticket.ID)
		}
		if ciStatus := strings.TrimSpace(ticket.Context["ci_status"]); ciStatus != "" && !strings.EqualFold(ciStatus, "success") && !in.OverrideCIStatus {
			return model.Ticket{}, model.PRAction{}, fmt.Errorf("cannot propose merge: ci_status is %q (want success)", ciStatus)
		}
	}

	mergeMethod := strings.ToLower(strings.TrimSpace(in.MergeMethod))
	if actionType == model.PRActionMerge && mergeMethod == "" {
		mergeMethod = "squash"
	}
	reviewEvent := strings.ToUpper(strings.TrimSpace(in.ReviewEvent))
	if actionType == model.PRActionReview && reviewEvent == "" {
		reviewEvent = "COMMENT"
	}

	repo := strings.TrimSpace(in.Repo)
	if repo == "" && ticket.ExternalRef != nil {
		if r, _, ok := strings.Cut(ticket.ExternalRef.Key, "#"); ok {
			repo = r
		}
	}
	if repo == "" {
		if proj, perr := h.store.GetProject(ticket.Project); perr == nil && proj.Sync != nil && proj.Sync.GitHub != nil {
			repo = strings.TrimSpace(proj.Sync.GitHub.Repo)
		}
	}
	if actionType == model.PRActionCreatePR {
		if repo == "" {
			return model.Ticket{}, model.PRAction{}, fmt.Errorf("repo is required for create_pr action")
		}
		if strings.TrimSpace(in.HeadBranch) == "" {
			return model.Ticket{}, model.PRAction{}, fmt.Errorf("head_branch is required for create_pr action")
		}
		if strings.TrimSpace(in.Title) == "" {
			return model.Ticket{}, model.PRAction{}, fmt.Errorf("title is required for create_pr action")
		}
	}

	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "agent"
	}

	a := model.PRAction{
		TicketID:    ticket.ID,
		Type:        actionType,
		HeadSHA:     headSHA,
		Status:      model.PRActionPendingApproval,
		ReviewEvent: reviewEvent,
		MergeMethod: mergeMethod,
		Body:        in.Body,
		Repo:        repo,
		BaseBranch:  strings.TrimSpace(in.BaseBranch),
		HeadBranch:  strings.TrimSpace(in.HeadBranch),
		Title:       strings.TrimSpace(in.Title),
		CreatedBy:   actor,
	}

	created, err := h.store.CreatePRAction(a)
	if err != nil {
		return model.Ticket{}, model.PRAction{}, err
	}
	if err := h.index.UpsertPRAction(created); err != nil {
		return ticket, created, fmt.Errorf("index pr action after disk write (run reindex): %w", err)
	}

	curState := lifecycleStateOf(ticket.LifecycleState)
	if curState == lifecycle.StateTriaging || curState == lifecycle.StateReviewReady || curState == lifecycle.StateWaitingAuthor {
		updated, terr := h.transitionLifecycle(ctx, ticket.ID, lifecycle.EventPrProposeAction, lifecycle.PrProposeActionInput{
			ActionID:   created.ID,
			ActionType: created.Type,
			HeadSHA:    created.HeadSHA,
		}, actor, "ticket.pr_action_proposed", in.ScopeProject)
		if terr != nil {
			return ticket, created, terr
		}
		ticket = updated
	}

	h.emitPRActionEvent("pr_action.proposed", ticket, created, actor)
	return ticket, created, nil
}

// ApprovePRAction verifies head_sha pinning and executes an approved /outbox PR action.
// Failed mutations transition to failed with the verbatim error and never auto-retry.
func (h *Hub) ApprovePRAction(ctx context.Context, actionID string, in ApprovePRActionInput) (model.Ticket, model.PRAction, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	action, err := h.store.GetPRAction(actionID)
	if err != nil {
		return model.Ticket{}, model.PRAction{}, err
	}

	lockKey := "pr-action:" + action.ID
	if !h.tryAcquireOutboxLock(lockKey) {
		return model.Ticket{}, model.PRAction{}, fmt.Errorf("%w: %s is already in flight", ErrOutboxConflict, lockKey)
	}
	defer h.releaseOutboxLock(lockKey)

	// Re-read under lock to avoid racing with concurrent approve/reject/stale transitions.
	action, err = h.store.GetPRAction(action.ID)
	if err != nil {
		return model.Ticket{}, model.PRAction{}, err
	}
	switch action.Status {
	case model.PRActionPendingApproval:
	case model.PRActionStale:
		return model.Ticket{}, action, fmt.Errorf("%w: pr action %s is stale", ErrStaleHeadSHA, action.ID)
	default:
		return model.Ticket{}, action, fmt.Errorf("%w: pr action %s is %s", ErrOutboxConflict, action.ID, action.Status)
	}

	ticket, _, err := h.GetTicket(action.TicketID, in.ScopeProject)
	if err != nil {
		return model.Ticket{}, action, err
	}
	if err := gate1Refusal(ticket); err != nil {
		return model.Ticket{}, action, err
	}

	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "human"
	}

	// Enforce head_sha pinning before calling GitHub.
	if action.IsSHAPinned() {
		curSHA := ""
		if ticket.ExternalRef != nil {
			curSHA = strings.TrimSpace(ticket.ExternalRef.HeadSHA)
		}
		if curSHA == "" || action.HeadSHA != curSHA {
			staled, uerr := h.store.UpdatePRAction(action.ID, func(a *model.PRAction) error {
				a.Status = model.PRActionStale
				a.Error = fmt.Sprintf("head_sha_changed: expected %s, current %s", action.HeadSHA, curSHA)
				return nil
			})
			if uerr == nil {
				_ = h.index.UpsertPRAction(staled)
				action = staled
				h.emitPRActionEvent("pr_action.staled", ticket, staled, actor)
			}
			return ticket, action, fmt.Errorf("%w: action head_sha %s != current %s", ErrStaleHeadSHA, action.HeadSHA, curSHA)
		}
	}

	if action.Type == model.PRActionMerge && strings.EqualFold(strings.TrimSpace(ticket.Context["pr_draft"]), "true") {
		return ticket, action, fmt.Errorf("%w: ticket %s is a draft PR", ErrDraftPRMerge, ticket.ID)
	}

	finalBody := action.Body
	if in.Body != nil {
		finalBody = *in.Body
	}

	mut := h.prMutatorOrNil()
	if mut == nil {
		return ticket, action, errors.New("outbound PR mutator is not configured")
	}

	pubCtx, cancel := context.WithTimeout(ctx, outboxPublishTimeout)
	defer cancel()

	var createRes PRCreateResult
	var mutErr error
	switch action.Type {
	case model.PRActionReply:
		_, mutErr = mut.ReplyPR(pubCtx, *ticket.ExternalRef, finalBody)
	case model.PRActionReview:
		mutErr = mut.SubmitReview(pubCtx, *ticket.ExternalRef, action.HeadSHA, action.ReviewEvent, finalBody)
	case model.PRActionMerge:
		mutErr = mut.MergePR(pubCtx, *ticket.ExternalRef, action.HeadSHA, action.MergeMethod)
	case model.PRActionClose:
		mutErr = mut.ClosePR(pubCtx, *ticket.ExternalRef)
	case model.PRActionApproveCI:
		mutErr = mut.ApproveForkCI(pubCtx, *ticket.ExternalRef, action.HeadSHA)
	case model.PRActionCreatePR:
		createRes, mutErr = mut.CreatePR(pubCtx, action.Repo, action.BaseBranch, action.HeadBranch, action.Title, finalBody)
	default:
		mutErr = fmt.Errorf("unsupported pr action type %q", action.Type)
	}

	if mutErr != nil {
		if errors.Is(mutErr, ErrStaleHeadSHA) {
			staled, uerr := h.store.UpdatePRAction(action.ID, func(a *model.PRAction) error {
				a.Status = model.PRActionStale
				a.Error = mutErr.Error()
				return nil
			})
			if uerr == nil {
				_ = h.index.UpsertPRAction(staled)
				action = staled
				h.emitPRActionEvent("pr_action.staled", ticket, staled, actor)
			}
			return ticket, action, mutErr
		}

		// Non-retrying failed transition with verbatim error.
		failed, uerr := h.store.UpdatePRAction(action.ID, func(a *model.PRAction) error {
			a.Status = model.PRActionFailed
			a.Body = finalBody
			a.ApprovedBy = actor
			a.Error = mutErr.Error()
			return nil
		})
		if uerr != nil {
			return ticket, action, fmt.Errorf("pr action failed (%v) and failed to record state: %w", mutErr, uerr)
		}
		if ierr := h.index.UpsertPRAction(failed); ierr != nil {
			return ticket, failed, fmt.Errorf("index failed pr action after disk write (run reindex): %w", ierr)
		}
		h.emitPRActionEvent("pr_action.failed", ticket, failed, actor)
		return ticket, failed, mutErr
	}

	published, uerr := h.store.UpdatePRAction(action.ID, func(a *model.PRAction) error {
		a.Status = model.PRActionPublished
		a.Body = finalBody
		a.ApprovedBy = actor
		a.Error = ""
		return nil
	})
	if uerr != nil {
		return ticket, action, fmt.Errorf("pr action succeeded but failed to record published state: %w", uerr)
	}
	if ierr := h.index.UpsertPRAction(published); ierr != nil {
		return ticket, published, fmt.Errorf("index pr action after disk write (run reindex): %w", ierr)
	}

	if action.Type == model.PRActionCreatePR && createRes.URL != "" {
		updatedTk, tkErr := h.store.UpdateTicket(ticket.ID, func(t *model.Ticket) error {
			t.Kind = "pr"
			t.ExternalRef = &model.ExternalRef{
				Adapter:   "github",
				Kind:      "pr",
				Key:       createRes.Key,
				URL:       createRes.URL,
				State:     "open",
				Direction: "outgoing",
			}
			return nil
		})
		if tkErr == nil {
			_, _ = h.index.UpsertTicketAndEvent(updatedTk, model.Event{
				Type:      "ticket.updated",
				Project:   updatedTk.Project,
				TicketID:  updatedTk.ID,
				DisplayID: updatedTk.DisplayID(),
				Status:    updatedTk.Status,
				Kind:      updatedTk.Kind,
				Actor:     actor,
				Watchers:  updatedTk.Watchers,
				Topics:    updatedTk.Topics,
				Payload: map[string]any{
					"pr_url": createRes.URL,
					"pr_key": createRes.Key,
				},
			}, "")
			ticket = updatedTk
		}
	}

	if ticket.LifecycleState == string(lifecycle.StateOutboxPending) {
		closeExternal := published.Type == model.PRActionMerge || published.Type == model.PRActionClose
		updatedTk, terr := h.transitionLifecycle(ctx, ticket.ID, lifecycle.EventPrApproveAction, lifecycle.PrApproveActionInput{
			ActionID:      published.ID,
			CloseExternal: closeExternal,
		}, actor, "ticket.pr_action_executed", in.ScopeProject)
		if terr != nil {
			return ticket, published, terr
		}
		ticket = updatedTk
	}

	h.emitPRActionEvent("pr_action.published", ticket, published, actor)
	return ticket, published, nil
}

// RejectPRAction rejects a pending /outbox PR action without executing it.
func (h *Hub) RejectPRAction(ctx context.Context, actionID string, in RejectPRActionInput) (model.Ticket, model.PRAction, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	action, err := h.store.GetPRAction(actionID)
	if err != nil {
		return model.Ticket{}, model.PRAction{}, err
	}

	lockKey := "pr-action:" + action.ID
	if !h.tryAcquireOutboxLock(lockKey) {
		return model.Ticket{}, model.PRAction{}, fmt.Errorf("%w: %s is already in flight", ErrOutboxConflict, lockKey)
	}
	defer h.releaseOutboxLock(lockKey)

	action, err = h.store.GetPRAction(action.ID)
	if err != nil {
		return model.Ticket{}, model.PRAction{}, err
	}
	if action.Status != model.PRActionPendingApproval && action.Status != model.PRActionStale {
		return model.Ticket{}, action, fmt.Errorf("%w: pr action %s is %s", ErrOutboxConflict, action.ID, action.Status)
	}

	ticket, _, err := h.GetTicket(action.TicketID, in.ScopeProject)
	if err != nil {
		return model.Ticket{}, action, err
	}

	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "human"
	}

	rejected, uerr := h.store.UpdatePRAction(action.ID, func(a *model.PRAction) error {
		a.Status = model.PRActionRejected
		a.ApprovedBy = actor
		if strings.TrimSpace(in.Reason) != "" {
			a.Error = strings.TrimSpace(in.Reason)
		}
		return nil
	})
	if uerr != nil {
		return ticket, action, uerr
	}
	if ierr := h.index.UpsertPRAction(rejected); ierr != nil {
		return ticket, rejected, fmt.Errorf("index pr action after disk write (run reindex): %w", ierr)
	}

	if ticket.LifecycleState == string(lifecycle.StateOutboxPending) {
		remaining, lerr := h.store.ListPRActions(ticket.ID, model.PRActionPendingApproval)
		if lerr == nil && len(remaining) == 0 {
			updatedTk, terr := h.transitionLifecycle(ctx, ticket.ID, lifecycle.EventPrRejectAction, lifecycle.PrRejectActionInput{
				ActionID: rejected.ID,
			}, actor, "ticket.pr_action_rejected", in.ScopeProject)
			if terr != nil {
				return ticket, rejected, terr
			}
			ticket = updatedTk
		}
	}

	h.emitPRActionEvent("pr_action.rejected", ticket, rejected, actor)
	return ticket, rejected, nil
}

func (h *Hub) emitPRActionEvent(evType string, ticket model.Ticket, action model.PRAction, actor string) {
	payload := map[string]any{
		"action_id": action.ID,
		"type":      action.Type,
		"status":    action.Status,
	}
	if action.HeadSHA != "" {
		payload["head_sha"] = action.HeadSHA
	}
	if action.Error != "" {
		payload["error"] = action.Error
	}
	_, _ = h.index.AppendEvent(model.Event{
		Type:      evType,
		Project:   ticket.Project,
		TicketID:  ticket.ID,
		DisplayID: ticket.DisplayID(),
		Status:    ticket.Status,
		Kind:      ticket.Kind,
		Actor:     actor,
		Watchers:  ticket.Watchers,
		Topics:    ticket.Topics,
		Payload:   payload,
	})
}

// ListPRActions returns persisted PRActions filtered by ticket and status (empty means any),
// restricted to tickets visible in scopeProject when scopeProject is non-empty.
func (h *Hub) ListPRActions(ticketID, status, scopeProject string) ([]model.PRAction, error) {
	actions, err := h.store.ListPRActions(ticketID, status)
	if err != nil {
		return nil, err
	}
	if scopeProject == "" {
		return actions, nil
	}
	out := make([]model.PRAction, 0, len(actions))
	for _, a := range actions {
		if _, _, gerr := h.GetTicket(a.TicketID, scopeProject); gerr == nil {
			out = append(out, a)
		}
	}
	return out, nil
}

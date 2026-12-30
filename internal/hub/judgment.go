package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// Typed judgment refusals. Callers match them with errors.Is; every refusal happens before any write.
var (
	ErrJudgmentPolicyDenied    = errors.New("policy_denied")
	ErrJudgmentInvalid         = errors.New("invalid_judgment_request")
	ErrJudgmentNotNeeded       = errors.New("judgment_not_needed")
	ErrJudgmentAlreadyApproved = errors.New("judgment_already_approved")
	ErrJudgmentPending         = errors.New("judgment_request_pending")
)

// defaultGate3Unverified is the built-in deny a build judgment request may escalate past.
const defaultGate3Unverified = "default:gate3-unverified"

// JudgmentRequestInput is an agent's request for a human judgment.
type JudgmentRequestInput struct {
	Action         string
	Summary        string
	Recommendation string
}

// judgmentSpec is the sidecar half of a human resolution, committed in the same store transaction
// as its lifecycle step. An empty requestID targets the first pending build request, if any.
type judgmentSpec struct {
	requestID string
	outcome   string // approve, defer, or decline
	decidedBy string
	note      string
	now       time.Time
	resolved  *model.JudgmentRequest
}

func judgmentStatusFor(outcome string) string {
	switch outcome {
	case "approve":
		return model.JudgmentStatusApproved
	case "defer":
		return model.JudgmentStatusDeferred
	}
	return model.JudgmentStatusDeclined
}

// settle moves the targeted request to its decided status. An explicit requestID must name a
// pending record. An empty requestID settles every pending build record, so a legacy approve, defer,
// or decline never leaves a pending build request behind. Only pending records can be settled, so racing
// resolutions decide at most once. It runs under the store mutex.
func (sp *judgmentSpec) settle(all []model.JudgmentRequest) ([]model.JudgmentRequest, error) {
	found := false
	for i, r := range all {
		if sp.requestID != "" && r.ID != sp.requestID {
			continue
		}
		if sp.requestID == "" && (r.Status != model.JudgmentStatusPending || r.Action != model.JudgmentActionBuild) {
			// Legacy approve/defer/decline settles only pending build requests; decided history and
			// design requests are left alone.
			continue
		}
		found = true
		if r.Status != model.JudgmentStatusPending {
			return all, fmt.Errorf("%w: judgment request %s is already %s", ErrOutboxConflict, r.ID, r.Status)
		}
		r.Status = judgmentStatusFor(sp.outcome)
		r.DecidedBy = sp.decidedBy
		r.DecidedAt = sp.now
		r.DecisionNote = sp.note
		all[i] = r
		if sp.resolved == nil {
			done := r
			sp.resolved = &done
		}
	}
	if !found && sp.requestID != "" {
		return all, store.ErrNotFound
	}
	return all, nil
}

// judgmentEligible reports whether a ticket may take a new judgment request.
func judgmentEligible(t model.Ticket) error {
	if model.IsTerminalStatus(t.Status) {
		return fmt.Errorf("%w: ticket %s is terminal (%s)", ErrOutboxConflict, t.ID, t.Status)
	}
	switch t.LifecycleState {
	case string(lifecycle.StateTriaging), model.LifecycleAdmitted:
		return nil
	}
	return fmt.Errorf("%w: lifecycle %q is not eligible for a judgment request", ErrOutboxConflict, t.LifecycleState)
}

// judgmentRefusal reports why a new request of action cannot be appended to history.
func judgmentRefusal(recs []model.JudgmentRequest, action string) error {
	for _, r := range recs {
		if r.Status == model.JudgmentStatusPending {
			return fmt.Errorf("%w: %s (%s) is already pending", ErrJudgmentPending, r.ID, r.Action)
		}
		if action == model.JudgmentActionDesign && r.Action == model.JudgmentActionDesign && r.Status == model.JudgmentStatusApproved {
			return fmt.Errorf("%w: %s already approved design work", ErrJudgmentAlreadyApproved, r.ID)
		}
	}
	return nil
}

// nextJudgmentID returns the next sequential JR-<N> ID for a history.
func nextJudgmentID(recs []model.JudgmentRequest) string {
	next := 1
	for _, e := range recs {
		if n, err := model.JudgmentRequestSeq(e.ID); err == nil && n >= next {
			next = n + 1
		}
	}
	return fmt.Sprintf("JR-%d", next)
}

// lifecycleStateOf maps a stored lifecycle value onto the state machine. The Gate 1 admitted marker
// (auto-admitted or human-admitted tickets) is the triaging stage the machine steps from, so it is
// normalized here, centrally, for judgment and PR actions alike.
func lifecycleStateOf(raw string) lifecycle.State {
	if raw == model.LifecycleAdmitted {
		return lifecycle.StateTriaging
	}
	return lifecycle.State(raw)
}

// gate1Refusal fails closed for tickets Gate 1 has held back: a quarantined or declined ticket takes
// no PR action until a human admits it.
func gate1Refusal(t model.Ticket) error {
	switch t.LifecycleState {
	case model.LifecycleQuarantined, string(lifecycle.StateDeclined):
		return fmt.Errorf("%w: ticket %s is %s at Gate 1", ErrOutboxConflict, t.ID, t.LifecycleState)
	}
	return nil
}

// applyLifecycleLocked runs a lifecycle step against t and mirrors transitionLifecycle's effect on
// the ticket. It is called only inside a store transaction.
func (h *Hub) applyLifecycleLocked(ctx context.Context, t *model.Ticket, boardType string, event lifecycle.Event, input any) (lifecycle.TransitionResult, error) {
	res, err := lifecycle.Step(ctx, lifecycleStateOf(t.LifecycleState), event, input, hubLifecycleHandlers{})
	if err != nil {
		if errors.Is(err, lifecycle.ErrUndeclaredTransition) {
			return res, fmt.Errorf("%w: %v", ErrOutboxConflict, err)
		}
		return res, err
	}
	t.LifecycleState = string(res.To)
	if res.To == lifecycle.StateDeclined {
		if model.IsValidStatusForType(boardType, "wontfix") {
			t.Status = "wontfix"
		} else if model.IsValidStatusForType(boardType, "closed") {
			t.Status = "closed"
		}
	}
	return res, nil
}

// boardTypeOf returns the project's effective board type, or "" when the project is unreadable.
func (h *Hub) boardTypeOf(project string) string {
	if proj, err := h.store.GetProject(project); err == nil {
		return proj.EffectiveType()
	}
	return ""
}

// CreateJudgmentRequest is the sole writer for a new judgment request. Principal, input, eligibility,
// policy, and single-pending refusals all happen before any write. A build request moves the ticket
// to awaiting_build_approval and appends its pending record in one store transaction; a design
// request appends only to the sidecar.
func (h *Hub) CreateJudgmentRequest(ctx context.Context, ticketID string, p policy.Principal, in JudgmentRequestInput, scopeProject string) (model.JudgmentRequest, model.Ticket, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	switch p.Kind {
	case policy.PrincipalPoller, policy.PrincipalBridge, policy.PrincipalAnonymous, policy.PrincipalConsumer:
		return model.JudgmentRequest{}, model.Ticket{}, fmt.Errorf("%w: principal kind %q may not request judgment", ErrJudgmentPolicyDenied, p.Kind)
	}
	action, err := model.NormalizeJudgmentAction(in.Action)
	if err != nil {
		return model.JudgmentRequest{}, model.Ticket{}, fmt.Errorf("%w: %v", ErrJudgmentInvalid, err)
	}
	summary := strings.TrimSpace(in.Summary)
	recommendation := strings.TrimSpace(in.Recommendation)
	if summary == "" {
		return model.JudgmentRequest{}, model.Ticket{}, fmt.Errorf("%w: summary is required", ErrJudgmentInvalid)
	}
	if len(summary) > model.MaxBodyBytes || len(recommendation) > model.MaxBodyBytes {
		return model.JudgmentRequest{}, model.Ticket{}, fmt.Errorf("%w: summary and recommendation must each be at most %d bytes", ErrJudgmentInvalid, model.MaxBodyBytes)
	}
	existing, _, err := h.GetTicket(ticketID, scopeProject)
	if err != nil {
		return model.JudgmentRequest{}, model.Ticket{}, err
	}
	// Pending and already-approved refusals are reported before eligibility; the store transaction
	// repeats both checks under its mutex.
	prior, err := h.store.GetJudgmentRequests(existing.ID)
	if err != nil {
		return model.JudgmentRequest{}, model.Ticket{}, err
	}
	if err := judgmentRefusal(prior, action); err != nil {
		return model.JudgmentRequest{}, model.Ticket{}, err
	}
	if err := judgmentEligible(existing); err != nil {
		return model.JudgmentRequest{}, model.Ticket{}, err
	}
	dv, err := h.GetDefectVerification(existing.ID)
	if err != nil {
		return model.JudgmentRequest{}, model.Ticket{}, fmt.Errorf("defect verification for %s: %w", existing.ID, err)
	}
	res := h.triageResource(existing, dv != nil)
	gate := policy.ActionGateBuild
	if action == model.JudgmentActionDesign {
		gate = policy.ActionGateDesign
	}
	dec := h.triagePolicyEngine().Evaluate(ctx, policy.Request{Principal: p, Action: gate, Resource: res})
	switch dec.Effect {
	case policy.EffectAllow:
		return model.JudgmentRequest{}, model.Ticket{}, fmt.Errorf("%w: %s allowed by %s", ErrJudgmentNotNeeded, gate, dec.Origin)
	case policy.EffectDeny:
		// Only the built-in unverified-bug deny on a build request may be escalated past.
		escalatable := action == model.JudgmentActionBuild && len(dec.MatchedRules) > 0
		for _, m := range dec.MatchedRules {
			if m.Effect == policy.EffectDeny && m.ID != defaultGate3Unverified {
				escalatable = false
			}
		}
		if !escalatable {
			return model.JudgmentRequest{}, model.Ticket{}, fmt.Errorf("%w: %s denied: %s", ErrJudgmentPolicyDenied, gate, dec.Rationale)
		}
	case policy.EffectRequireHuman:
	default:
		return model.JudgmentRequest{}, model.Ticket{}, fmt.Errorf("%s returned unknown effect %q", gate, dec.Effect)
	}

	now := time.Now().UTC()
	boardType := h.boardTypeOf(existing.Project)
	// judgmentMu keeps SQLite projections in canonical commit order: a later commit's snapshot can
	// never be overwritten by an earlier one's index write.
	h.judgmentMu.Lock()
	defer h.judgmentMu.Unlock()
	var created model.JudgmentRequest
	var fromLifecycle string
	updated, recs, err := h.store.UpdateTicketWithJudgments(existing.ID, func(t *model.Ticket, all *[]model.JudgmentRequest) error {
		if err := judgmentRefusal(*all, action); err != nil {
			return err
		}
		if err := judgmentEligible(*t); err != nil {
			return err
		}
		fromLifecycle = t.LifecycleState
		if action == model.JudgmentActionBuild {
			if _, err := h.applyLifecycleLocked(ctx, t, boardType, lifecycle.EventRequestJudgment, lifecycle.RequestJudgmentInput{
				TicketID: t.ID, Requester: p.ID,
			}); err != nil {
				return err
			}
		}
		created = model.JudgmentRequest{
			ID:             nextJudgmentID(*all),
			Action:         action,
			Status:         model.JudgmentStatusPending,
			Summary:        summary,
			Recommendation: recommendation,
			Requester:      p.ID,
			RequestedAt:    now,
		}
		*all = append(*all, created)
		return nil
	})
	if err != nil {
		return model.JudgmentRequest{}, model.Ticket{}, err
	}
	// Canonical writes are done; index failures below are reported for reindex, never reverted.
	ev := model.Event{
		Type:           "ticket.judgment_requested",
		Project:        updated.Project,
		TicketID:       updated.ID,
		DisplayID:      updated.DisplayID(),
		Status:         updated.Status,
		Kind:           updated.Kind,
		Actor:          p.ID,
		LifecycleState: updated.LifecycleState,
		Watchers:       updated.Watchers,
		Topics:         updated.Topics,
		Payload: map[string]any{
			"request_id":     created.ID,
			"action":         action,
			"requester":      p.ID,
			"from_lifecycle": fromLifecycle,
			"to_lifecycle":   updated.LifecycleState,
		},
	}
	if action == model.JudgmentActionBuild {
		_, err = h.index.UpsertTicketAndEvent(updated, ev, "")
	} else {
		_, err = h.index.AppendEvent(ev)
	}
	if err != nil {
		return created, updated, fmt.Errorf("index judgment request after disk write (run reindex): %w", err)
	}
	if err := h.index.ReplaceJudgmentRequests(updated.ID, updated.Project, recs); err != nil {
		return created, updated, fmt.Errorf("index judgment requests after disk write (run reindex): %w", err)
	}
	return created, updated, nil
}

// commitJudgment settles the sidecar request (when spec is set) and applies the lifecycle step (when
// event is set) in one store transaction, so a refused step leaves the request pending and a settled
// request always has its lifecycle step. Index writes follow the canonical write.
func (h *Hub) commitJudgment(ctx context.Context, ticketID, scopeProject string, event lifecycle.Event, input any, eventType, actor string, spec *judgmentSpec) (model.Ticket, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	existing, _, err := h.GetTicket(ticketID, scopeProject)
	if err != nil {
		return model.Ticket{}, err
	}
	boardType := h.boardTypeOf(existing.Project)
	h.judgmentMu.Lock()
	defer h.judgmentMu.Unlock()
	oldStatus := existing.Status
	oldReq := existing.Request
	fromLifecycle := existing.LifecycleState
	updated, recs, err := h.store.UpdateTicketWithJudgments(existing.ID, func(t *model.Ticket, all *[]model.JudgmentRequest) error {
		if spec != nil {
			next, err := spec.settle(*all)
			if err != nil {
				return err
			}
			*all = next
		}
		if event != "" {
			if _, err := h.applyLifecycleLocked(ctx, t, boardType, event, input); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return model.Ticket{}, err
	}
	// Canonical writes are done; index failures below are reported for reindex, never reverted.
	if event != "" || updated.LifecycleState != fromLifecycle {
		_, err = h.index.UpsertTicketAndEvent(updated, model.Event{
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
				"from_lifecycle":  fromLifecycle,
				"to_lifecycle":    updated.LifecycleState,
				"lifecycle_event": string(event),
			},
		}, "")
		if err != nil {
			return updated, fmt.Errorf("index ticket after disk write (run reindex): %w", err)
		}
	}
	if spec != nil && spec.resolved != nil {
		if err := h.index.ReplaceJudgmentRequests(updated.ID, updated.Project, recs); err != nil {
			return updated, fmt.Errorf("index judgment requests after disk write (run reindex): %w", err)
		}
		_, _ = h.index.AppendEvent(judgmentDecidedEvent(updated, spec.resolved.ID, spec.resolved.Action, spec.outcome, spec.decidedBy, fromLifecycle, updated.LifecycleState))
	}
	if updated.Status != oldStatus {
		payload := map[string]any{"from": oldStatus, "to": updated.Status}
		h.enrichStatusChangePayload(payload, updated, oldStatus, oldReq)
		_, _ = h.index.AppendEvent(model.Event{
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
		h.notifyDependentsFulfillmentChanged(updated, model.StatusFulfillment(oldStatus, oldReq), model.DependencyFulfillment(updated), actor)
	}
	return updated, nil
}

// DecideJudgmentRequest is the human resolution writer, reached only through host-cookie /outbox
// routes. Build requests drive the lifecycle. Design requests change only the sidecar, so an
// approved design stays recognized by policy and the lifecycle is untouched.
func (h *Hub) DecideJudgmentRequest(ctx context.Context, ticketID, requestID, outcome, actor, note, scopeProject string) (model.JudgmentRequest, model.Ticket, error) {
	switch outcome {
	case "approve", "defer", "decline":
	default:
		return model.JudgmentRequest{}, model.Ticket{}, fmt.Errorf("%w: outcome %q must be approve, defer, or decline", ErrJudgmentInvalid, outcome)
	}
	actor = normalizeJudgmentActor(actor)
	note = strings.TrimSpace(note)
	if len(note) > model.MaxBodyBytes {
		return model.JudgmentRequest{}, model.Ticket{}, fmt.Errorf("%w: decision note exceeds %d bytes", ErrJudgmentInvalid, model.MaxBodyBytes)
	}
	existing, _, err := h.GetTicket(ticketID, scopeProject)
	if err != nil {
		return model.JudgmentRequest{}, model.Ticket{}, err
	}
	recs, err := h.store.GetJudgmentRequests(existing.ID)
	if err != nil {
		return model.JudgmentRequest{}, model.Ticket{}, err
	}
	var target *model.JudgmentRequest
	for i := range recs {
		if (requestID == "" && recs[i].Status == model.JudgmentStatusPending && recs[i].Action == model.JudgmentActionBuild) || (requestID != "" && recs[i].ID == requestID) {
			target = &recs[i]
			break
		}
	}
	if target == nil {
		return model.JudgmentRequest{}, model.Ticket{}, fmt.Errorf("%w: ticket %s has no matching judgment request", store.ErrNotFound, existing.ID)
	}
	spec := &judgmentSpec{requestID: target.ID, outcome: outcome, decidedBy: actor, note: note, now: time.Now().UTC()}

	var event lifecycle.Event
	var input any
	var eventType string
	switch {
	case target.Action == model.JudgmentActionDesign:
		// Design decisions never move the lifecycle, except that a declined design declines the ticket.
		if outcome == "decline" {
			event, eventType = lifecycle.EventDecline, "ticket.declined"
			input = lifecycle.DeclineInput{TicketID: existing.ID, HumanActor: actor, Reason: note}
		}
	case outcome == "approve":
		event, eventType = lifecycle.EventApproveBuild, "ticket.build_approved"
		input = lifecycle.ApproveBuildInput{TicketID: existing.ID, HumanActor: actor}
	case outcome == "defer":
		event, eventType = lifecycle.EventDeferBuild, "ticket.build_deferred"
		input = lifecycle.DeferBuildInput{TicketID: existing.ID, HumanActor: actor, Reason: note}
	default:
		event, eventType = lifecycle.EventDecline, "ticket.declined"
		input = lifecycle.DeclineInput{TicketID: existing.ID, HumanActor: actor, Reason: note}
	}
	updated, err := h.commitJudgment(ctx, existing.ID, scopeProject, event, input, eventType, actor, spec)
	if err != nil {
		return model.JudgmentRequest{}, updated, err
	}
	if spec.resolved == nil {
		return model.JudgmentRequest{}, updated, store.ErrNotFound
	}
	return *spec.resolved, updated, nil
}

// DeferBuildTicket returns a Gate 3 awaiting_build_approval ticket to triaging. A pending build
// request, if any, is resolved as deferred in the same store transaction.
func (h *Hub) DeferBuildTicket(ctx context.Context, ticketID, actor, reason, scopeProject string) (model.Ticket, error) {
	actor = normalizeJudgmentActor(actor)
	reason = strings.TrimSpace(reason)
	return h.commitJudgment(ctx, ticketID, scopeProject, lifecycle.EventDeferBuild, lifecycle.DeferBuildInput{
		TicketID: ticketID, HumanActor: actor, Reason: reason,
	}, "ticket.build_deferred", actor, &judgmentSpec{outcome: "defer", decidedBy: actor, note: reason, now: time.Now().UTC()})
}

// ListPendingJudgmentRequests returns pending judgment requests across the allowed projects.
func (h *Hub) ListPendingJudgmentRequests(projects []string) ([]index.PendingJudgmentRequest, error) {
	return h.index.ListPendingJudgmentRequests(projects)
}

// judgmentDecidedEvent builds the minimal resolution event; it carries no request free text.
func judgmentDecidedEvent(t model.Ticket, requestID, action, outcome, actor, from, to string) model.Event {
	return model.Event{
		Type:           "ticket.judgment_decided",
		Project:        t.Project,
		TicketID:       t.ID,
		DisplayID:      t.DisplayID(),
		Status:         t.Status,
		Kind:           t.Kind,
		Actor:          actor,
		LifecycleState: t.LifecycleState,
		Watchers:       t.Watchers,
		Topics:         t.Topics,
		Payload: map[string]any{
			"request_id":     requestID,
			"action":         action,
			"outcome":        outcome,
			"decided_by":     actor,
			"from_lifecycle": from,
			"to_lifecycle":   to,
		},
	}
}

// normalizeJudgmentActor trims the human actor and defaults it to "human", matching transitionLifecycle.
func normalizeJudgmentActor(actor string) string {
	if a := strings.TrimSpace(actor); a != "" {
		return a
	}
	return "human"
}

// ListJudgmentRequests returns every judgment request recorded on one ticket, in recorded order.
// Scope and visibility are the caller's responsibility.
func (h *Hub) ListJudgmentRequests(ticketID string) ([]model.JudgmentRequest, error) {
	existing, _, err := h.GetTicket(ticketID, "")
	if err != nil {
		return nil, err
	}
	return h.store.GetJudgmentRequests(existing.ID)
}

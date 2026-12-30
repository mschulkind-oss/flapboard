package hub

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// MergeTicketInput specifies merging a duplicate source ticket into a canonical target ticket.
type MergeTicketInput struct {
	TargetID     string
	Actor        string
	Reason       string
	ScopeProject string
}

// MergeTicketResult returns both updated tickets, their bidirectional cross-reference comments,
// and the newly transferred watchers added to the canonical target ticket.
type MergeTicketResult struct {
	Source              model.Ticket  `json:"source"`
	Target              model.Ticket  `json:"target"`
	SourceComment       model.Comment `json:"source_comment"`
	TargetComment       model.Comment `json:"target_comment"`
	TransferredWatchers []string      `json:"transferred_watchers,omitempty"`
}

// MergeTicket folds sourceID as a duplicate into in.TargetID. It transitions the source ticket to
// a terminal duplicate state (closed on managed boards, dismissed on external boards) with
// duplicate_of set to the canonical target ID, transfers source watchers and reporter onto the
// target ticket, records bidirectional cross-reference comments, clears source attention, updates
// SQLite, and publishes events.
func (h *Hub) MergeTicket(sourceID string, in MergeTicketInput) (MergeTicketResult, error) {
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		return MergeTicketResult{}, fmt.Errorf("actor is required")
	}
	targetRef := strings.TrimSpace(in.TargetID)
	if targetRef == "" {
		return MergeTicketResult{}, fmt.Errorf("target ticket ID is required")
	}

	// Concurrent merges are serialized so two cycles cannot both pass the cycle checks.
	h.mergeMu.Lock()
	defer h.mergeMu.Unlock()

	source, sourceComments, err := h.GetTicket(sourceID, in.ScopeProject)
	if err != nil {
		return MergeTicketResult{}, err
	}
	target, _, err := h.GetTicket(targetRef, in.ScopeProject)
	if err != nil {
		return MergeTicketResult{}, err
	}
	if source.ID == target.ID {
		return MergeTicketResult{}, fmt.Errorf("cannot merge ticket %s into itself", source.DisplayID())
	}
	if target.DuplicateOf != "" {
		return MergeTicketResult{}, fmt.Errorf("target ticket %s is already a duplicate of %s; merge into %s instead", target.DisplayID(), target.DuplicateOf, target.DuplicateOf)
	}
	if source.DuplicateOf != "" && source.DuplicateOf != target.ID {
		return MergeTicketResult{}, fmt.Errorf("ticket %s is already merged as duplicate of %s", source.DisplayID(), source.DuplicateOf)
	}

	sourceBoardType := model.BoardTypeManaged
	if p, perr := h.store.GetProject(source.Project); perr == nil {
		sourceBoardType = p.EffectiveType()
	}
	terminalStatus := "closed"
	if sourceBoardType == model.BoardTypeExternal {
		terminalStatus = "dismissed"
	}

	// Collect all watchers + reporter from source not already watching target.
	transferred := collectTransferredWatchers(source, target)

	now := time.Now().UTC().Truncate(time.Second)
	oldStatus := source.Status
	updatedSource, err := h.store.UpdateTicket(source.ID, func(t *model.Ticket) error {
		t.Status = terminalStatus
		t.DuplicateOf = target.ID
		t.UpdatedAt = now
		return nil
	})
	if err != nil {
		return MergeTicketResult{}, err
	}

	reason := strings.TrimSpace(in.Reason)
	sourceBody := fmt.Sprintf("Merged as duplicate of %s.", target.DisplayID())
	if reason != "" {
		sourceBody += "\n\nReason: " + reason
	}
	updatedSource, sourceComment, err := h.store.AddCommentWithOptions(updatedSource.ID, actor, sourceBody, "", nil, false, nil)
	if err != nil {
		return MergeTicketResult{}, err
	}

	var targetSummaryParts []string
	targetSummaryParts = append(targetSummaryParts, fmt.Sprintf("Merged duplicate %s (%s) into this ticket.", updatedSource.DisplayID(), updatedSource.Title))
	if len(transferred) > 0 {
		targetSummaryParts = append(targetSummaryParts, fmt.Sprintf("Transferred watchers: %s.", strings.Join(transferred, ", ")))
	}
	if len(sourceComments) > 0 {
		targetSummaryParts = append(targetSummaryParts, fmt.Sprintf("Source ticket has %d prior comment(s).", len(sourceComments)))
	}
	targetBody := strings.Join(targetSummaryParts, " ")
	if reason != "" {
		targetBody += "\n\nReason: " + reason
	}
	updatedTarget, targetComment, err := h.store.AddCommentWithOptions(target.ID, actor, targetBody, "", nil, false, transferred)
	if err != nil {
		return MergeTicketResult{}, err
	}

	// Update ephemeral SQLite index + publish events after all canonical Markdown writes succeed.
	_, err = h.index.UpsertTicketAndEvent(updatedSource, model.Event{
		Type:        "ticket.merged",
		Project:     updatedSource.Project,
		TicketID:    updatedSource.ID,
		DisplayID:   updatedSource.DisplayID(),
		Status:      updatedSource.Status,
		Kind:        updatedSource.Kind,
		Actor:       actor,
		Watchers:    updatedSource.Watchers,
		Topics:      updatedSource.Topics,
		Trust:       updatedSource.EffectiveTrust(),
		Sensitivity: updatedSource.EffectiveSensitivity(),
		Payload: map[string]any{
			"from":                 oldStatus,
			"to":                   updatedSource.Status,
			"duplicate_of":         updatedTarget.ID,
			"target_display_id":    updatedTarget.DisplayID(),
			"transferred_watchers": transferred,
			"title":                updatedSource.Title,
		},
	}, "")
	if err != nil {
		return MergeTicketResult{}, fmt.Errorf("index merged source ticket after disk write (run reindex): %w", err)
	}

	_, err = h.index.AddCommentAndEvent(updatedSource, sourceComment, model.Event{
		Type:        "comment.created",
		Project:     updatedSource.Project,
		TicketID:    updatedSource.ID,
		DisplayID:   updatedSource.DisplayID(),
		Status:      updatedSource.Status,
		Kind:        updatedSource.Kind,
		Actor:       actor,
		Watchers:    updatedSource.Watchers,
		Topics:      updatedSource.Topics,
		Trust:       updatedSource.EffectiveTrust(),
		Sensitivity: updatedSource.EffectiveSensitivity(),
		Payload: map[string]any{
			"comment_id": sourceComment.ID,
			"root_id":    sourceComment.ID,
		},
	}, "")
	if err != nil {
		return MergeTicketResult{}, fmt.Errorf("index source merge comment after disk write (run reindex): %w", err)
	}

	_, err = h.index.AddCommentAndEvent(updatedTarget, targetComment, model.Event{
		Type:        "comment.created",
		Project:     updatedTarget.Project,
		TicketID:    updatedTarget.ID,
		DisplayID:   updatedTarget.DisplayID(),
		Status:      updatedTarget.Status,
		Kind:        updatedTarget.Kind,
		Actor:       actor,
		Watchers:    updatedTarget.Watchers,
		Topics:      updatedTarget.Topics,
		Trust:       updatedTarget.EffectiveTrust(),
		Sensitivity: updatedTarget.EffectiveSensitivity(),
		Payload: map[string]any{
			"comment_id": targetComment.ID,
			"root_id":    targetComment.ID,
		},
	}, "")
	if err != nil {
		return MergeTicketResult{}, fmt.Errorf("index target merge comment after disk write (run reindex): %w", err)
	}

	// Dependents of the source see its status change as a fulfillment change.
	h.notifyDependentsFulfillmentChanged(updatedSource, model.StatusFulfillment(oldStatus, source.Request), model.DependencyFulfillment(updatedSource), actor)

	return MergeTicketResult{
		Source:              updatedSource,
		Target:              updatedTarget,
		SourceComment:       sourceComment,
		TargetComment:       targetComment,
		TransferredWatchers: transferred,
	}, nil
}

func collectTransferredWatchers(source, target model.Ticket) []string {
	existing := make(map[string]bool, len(target.Watchers))
	for _, w := range target.Watchers {
		if n := strings.TrimSpace(w); n != "" {
			existing[n] = true
		}
	}
	var out []string
	add := func(actor string) {
		n := strings.TrimSpace(actor)
		if n == "" || existing[n] || slices.Contains(out, n) {
			return
		}
		out = append(out, n)
	}
	add(source.Reporter)
	for _, w := range source.Watchers {
		add(w)
	}
	return out
}

package hub

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// UpdateWithCommentInput is a composite update: one comment plus one ticket update,
// written as one batch so that watchers wake once (see
// docs/design/composite-update-watch-coalescing.md).
type UpdateWithCommentInput struct {
	Update  UpdateTicketInput
	Comment string
	// PreUpdateCheck, when set, runs after the comment is indexed and before the
	// update. It returns the scope project for the update, or an error to refuse
	// the update (the comment stays posted, as after today's refused PATCH). It
	// must take only store and index read locks.
	PreUpdateCheck func() (scopeProject string, err error)
}

// CompositeStage names the step of a composite update that returned an error.
type CompositeStage int

const (
	// CompositeStageComment means the comment step failed: nothing of the update ran.
	CompositeStageComment CompositeStage = iota + 1
	// CompositeStageUpdate means the comment was posted and the update was refused or failed.
	CompositeStageUpdate
)

// CompositeError wraps a composite update failure with the step that failed.
type CompositeError struct {
	Stage CompositeStage
	Err   error
}

func (e *CompositeError) Error() string { return e.Err.Error() }
func (e *CompositeError) Unwrap() error { return e.Err }

// BatchID returns the payload.batch id for a composite update's events.
func BatchID(ticketID, commentID string) string { return ticketID + ":" + commentID }

// compositeUpdate carries a composite update's held event batch into updateTicket.
type compositeUpdate struct {
	batch       *index.EventBatch
	commentEv   model.Event
	roadmapHeld bool
	after       func()
}

func (cs *compositeUpdate) commitUpdate(t model.Ticket, ev model.Event) error {
	_, _, err := cs.batch.CommitBatchPair(t, cs.commentEv, ev, BatchID(t.ID, stringPayload(cs.commentEv.Payload, "comment_id")))
	return err
}

func stringPayload(p map[string]any, key string) string {
	s, _ := p[key].(string)
	return s
}

// UpdateTicketWithComment posts a comment and applies a ticket update as one
// batch. The outcome at every failure point matches today's POST comment then
// PATCH ticket. On success, comment.created and the update event are consecutive,
// carry payload.batch, and are published as one bus group.
func (h *Hub) UpdateTicketWithComment(id string, in UpdateWithCommentInput) (model.Ticket, model.Comment, error) {
	upd := in.Update
	if strings.TrimSpace(in.Comment) == "" {
		return model.Ticket{}, model.Comment{}, &CompositeError{Stage: CompositeStageComment, Err: errors.New("comment body is required")}
	}

	// Step 1: comment checks and canonical comment write (no locks held).
	prep, err := h.prepareComment(id, AddCommentInput{Body: in.Comment, Actor: upd.Actor, ScopeProject: upd.ScopeProject}, nil, nil)
	if err != nil {
		return model.Ticket{}, model.Comment{}, &CompositeError{Stage: CompositeStageComment, Err: err}
	}

	// Steps 2-4 run under the held locks; lockedComposite releases them with a
	// deferred call so a panic in a callback or the update path cannot leave the
	// event lock (or roadmapMu) held.
	cs := &compositeUpdate{roadmapHeld: len(upd.AddWatchers) > 0 || len(upd.AddDependsOn) > 0}
	updated, err := h.lockedComposite(id, upd, in.PreUpdateCheck, prep, cs)
	if err != nil {
		var ce *CompositeError
		if errors.As(err, &ce) && ce.Stage == CompositeStageComment {
			return model.Ticket{}, model.Comment{}, err
		}
		return model.Ticket{}, prep.comment, err
	}
	// Step 5: post-publish work.
	h.def.cancelTicket(updated.ID)
	if cs.after != nil {
		cs.after()
	}
	return updated, prep.comment, nil
}

// lockedComposite runs composite steps 2 through 4: it takes roadmapMu (when the
// update can materialize roadmap entries) and the event lock, indexes the comment,
// runs the caller's update check, runs the update, and publishes on release. The
// locks are released by a deferred call, so they are freed on every return and on
// a panic.
func (h *Hub) lockedComposite(id string, upd UpdateTicketInput, check func() (string, error), prep preparedComment, cs *compositeUpdate) (model.Ticket, error) {
	if cs.roadmapHeld {
		h.roadmapMu.Lock()
		defer h.roadmapMu.Unlock()
	}
	cs.batch = h.index.BeginEventBatch()
	// Deferred calls run last-in first-out: the batch publishes and releases the
	// event lock before roadmapMu is unlocked.
	defer cs.batch.Release()
	if cs.roadmapHeld {
		h.roadmapBatch = cs.batch
		defer func() { h.roadmapBatch = nil }()
	}

	// Step 3.1: index the comment and its untagged event.
	var err error
	cs.commentEv, err = cs.batch.AddCommentAndEvent(prep.updated, prep.comment, prep.ev, "")
	if err != nil {
		return model.Ticket{}, &CompositeError{Stage: CompositeStageComment, Err: fmt.Errorf("index comment after disk write (run reindex): %w", err)}
	}

	// Step 3.2: the caller's update checks, against the post-comment index.
	if check != nil {
		scope, cerr := check()
		if cerr != nil {
			return model.Ticket{}, &CompositeError{Stage: CompositeStageUpdate, Err: cerr}
		}
		upd.ScopeProject = scope
	}

	// Steps 3.3 and 3.4: today's update path, indexing through the batch. Step 4
	// (publish, then release) runs in the deferred calls.
	// Use the canonical ID resolved in prepareComment: id may be an alias or display form that
	// does not match an unmaterialized roadmap entry.
	updated, err := h.updateTicket(prep.updated.ID, upd, cs)
	if err != nil {
		return model.Ticket{}, &CompositeError{Stage: CompositeStageUpdate, Err: err}
	}
	return updated, nil
}

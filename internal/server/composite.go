package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// ticketChangesReq is the body of POST /v1/tickets/{id}/changes: every PATCH field
// plus a required comment body.
type ticketChangesReq struct {
	updateTicketReq
	Comment *string `json:"comment"`
}

func (r updateTicketReq) hasField() bool {
	return r.Status != nil || r.Priority != nil || r.HumanRank.Set || r.Severity != nil || r.Title != nil ||
		r.Slug != nil || r.Body != nil || r.Draft != nil || r.FollowUpOf != nil ||
		len(r.AddLabels) > 0 || len(r.RemoveLabels) > 0 || len(r.AddTopics) > 0 ||
		len(r.RemoveTopics) > 0 || len(r.AddWatchers) > 0 || len(r.RemoveWatchers) > 0 ||
		len(r.AddExcludedTargets) > 0 || len(r.RemoveExcludedTargets) > 0 ||
		len(r.AddDependsOn) > 0 || len(r.RemoveDependsOn) > 0 || r.Reping || len(r.RepingTargets) > 0 ||
		len(r.WatchOn) > 0 || len(r.UnwatchOn) > 0
}

// heldResponse buffers a refusal written by a check helper so the composite route
// can decide inside the hub's locks and write the response after they are released.
type heldResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newHeldResponse() *heldResponse { return &heldResponse{header: http.Header{}} }

func (h *heldResponse) Header() http.Header { return h.header }
func (h *heldResponse) Write(b []byte) (int, error) {
	if h.status == 0 {
		h.status = http.StatusOK
	}
	return h.body.Write(b)
}
func (h *heldResponse) WriteHeader(code int) {
	if h.status == 0 {
		h.status = code
	}
}

func (h *heldResponse) replay(w http.ResponseWriter) {
	for k, v := range h.header {
		w.Header()[k] = v
	}
	status := h.status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	_, _ = w.Write(h.body.Bytes())
}

// singleRouteBodyLimit is the request limit PATCH /v1/tickets/{id} and POST
// /v1/tickets/{id}/comments each apply on their own.
const singleRouteBodyLimit = model.MaxBodyBytes + 32*1024

// ticketChangesBodyLimit lets the composite route carry everything the two
// requests it replaces accept separately: a full PATCH body and a full comment
// body, plus room for the extra key and JSON punctuation. Per-field size limits
// still apply in the hub, exactly as on the two separate routes.
const ticketChangesBodyLimit = 2*singleRouteBodyLimit + 1024

var errUpdateRefused = errors.New("update refused")

// handleTicketChanges applies a comment and a ticket update as one composite
// write, so watchers wake once. Each failure point leaves the same result as
// POST /comments followed by PATCH (see docs/design/composite-update-watch-coalescing.md §2.1).
func (s *Server) handleTicketChanges(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	raw, keys, ok := readBodyKeys(w, r, ticketChangesBodyLimit)
	if !ok {
		return
	}
	if !rejectReservedKeys(w, keys, ordinaryReservedHint) {
		return
	}
	var req ticketChangesReq
	if !decodeBody(w, raw, &req) {
		return
	}
	id := r.PathValue("id")
	commentScope, ok := s.checkTicketInScope(w, r, id)
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketComment, id) {
		return
	}
	if req.Comment == nil || strings.TrimSpace(*req.Comment) == "" {
		writeError(w, http.StatusBadRequest, "comment_failed", "comment body is required")
		return
	}
	if !req.hasField() {
		writeError(w, http.StatusBadRequest, "invalid_request", "at least one update field is required")
		return
	}
	if len(req.WatchOn) > 0 || len(req.UnwatchOn) > 0 {
		// Validate before the comment is written: the comment is already on disk when the update runs.
		if err := s.hub.ValidateWatchOnStates(id, req.WatchOn, req.UnwatchOn); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusNotFound, "not_found", "ticket not found")
				return
			}
			writeError(w, http.StatusBadRequest, "update_failed", err.Error())
			return
		}
	}
	updateKeys := make(map[string]json.RawMessage, len(keys))
	for k, v := range keys {
		if k != "comment" {
			updateKeys[k] = v
		}
	}

	// The PATCH handler's checks, run by the hub after the comment is indexed. A
	// refusal is buffered and written after the hub releases its locks.
	var refusal *heldResponse
	preUpdate := func() (string, error) {
		held := newHeldResponse()
		scope, ok := s.checkTicketInScope(held, r, id)
		if !ok {
			refusal = held
			return "", errUpdateRefused
		}
		if !s.enforceUpdateTicketPolicy(held, r, id, updateKeys) {
			refusal = held
			return "", errUpdateRefused
		}
		hint := ""
		if cur, _, gerr := s.hub.GetTicket(id, ""); gerr == nil {
			hint = cur.Project
		} else if scope != "" {
			hint = scope
		} else if rp, perr := s.hub.RoadmapEntryProject(id); perr == nil {
			hint = rp
		}
		if tok, withheld := s.withheldDependency(r, hint, req.AddDependsOn); withheld {
			writeError(held, http.StatusBadRequest, "update_failed", fmt.Sprintf("dependency ticket %q not found", tok))
			refusal = held
			return "", errUpdateRefused
		}
		return scope, nil
	}

	updated, comment, err := s.hub.UpdateTicketWithComment(id, hub.UpdateWithCommentInput{
		Update: hub.UpdateTicketInput{
			Status:                req.Status,
			Priority:              req.Priority,
			HumanRank:             req.HumanRank.Value,
			ClearHumanRank:        req.HumanRank.Set && req.HumanRank.Value == nil,
			Severity:              req.Severity,
			Title:                 req.Title,
			Slug:                  req.Slug,
			Body:                  req.Body,
			Draft:                 req.Draft,
			FollowUpOf:            req.FollowUpOf,
			AddLabels:             req.AddLabels,
			RemoveLabels:          req.RemoveLabels,
			AddTopics:             req.AddTopics,
			RemoveTopics:          req.RemoveTopics,
			AddWatchers:           req.AddWatchers,
			RemoveWatchers:        req.RemoveWatchers,
			AddExcludedTargets:    req.AddExcludedTargets,
			RemoveExcludedTargets: req.RemoveExcludedTargets,
			AddDependsOn:          req.AddDependsOn,
			RemoveDependsOn:       req.RemoveDependsOn,
			Reping:                req.Reping,
			RepingTargets:         req.RepingTargets,
			WatchOn:               req.WatchOn,
			UnwatchOn:             req.UnwatchOn,
			Actor:                 actor,
			Principal:             s.principalFromRequest(r).ID,
			ScopeProject:          commentScope,
		},
		Comment:        *req.Comment,
		PreUpdateCheck: preUpdate,
	})
	if err != nil {
		var ce *hub.CompositeError
		stage := hub.CompositeStageUpdate
		if errors.As(err, &ce) {
			stage = ce.Stage
		}
		switch {
		case refusal != nil:
			refusal.replay(w)
		case stage == hub.CompositeStageComment && errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", err.Error())
		case stage == hub.CompositeStageComment:
			writeError(w, http.StatusBadRequest, "comment_failed", err.Error())
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		case errors.Is(err, hub.ErrRequestUnfulfilled):
			writeError(w, http.StatusConflict, "request_unfulfilled", err.Error())
		default:
			writeError(w, http.StatusBadRequest, "update_failed", err.Error())
		}
		return
	}
	gate := s.newReadGateForRequest(r)
	resp := ticketResponse(gate.mutationTicket(gate.redactRequest(updated)))
	writeJSON(w, http.StatusOK, withCommentID(resp, comment.ID))
}

// withCommentID adds the additive top-level comment_id key to a ticket response.
func withCommentID(resp any, commentID string) any {
	b, err := json.Marshal(resp)
	if err != nil {
		return resp
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return resp
	}
	m["comment_id"] = commentID
	return m
}

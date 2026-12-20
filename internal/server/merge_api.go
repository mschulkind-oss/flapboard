package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

type mergeTicketReq struct {
	Into   string `json:"into"`
	Reason string `json:"reason,omitempty"`
}

func (s *Server) handleMergeTicket(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req mergeTicketReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, model.MaxBodyBytes+32*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	sourceID := r.PathValue("id")
	targetID := strings.TrimSpace(req.Into)
	if targetID == "" {
		writeError(w, http.StatusBadRequest, "missing_target", "target ticket ID ('into') is required")
		return
	}
	if scope := s.scopeProject(r); scope != "" {
		if _, _, err := s.hub.GetTicket(sourceID, scope); errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "ticket not found")
			return
		}
		if _, _, err := s.hub.GetTicket(targetID, scope); errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "ticket not found")
			return
		}
	}
	if _, ok := s.checkTicketInScope(w, r, sourceID); !ok {
		return
	}
	if _, ok := s.checkTicketInScope(w, r, targetID); !ok {
		return
	}
	if s.audienceWithheldTarget(r, sourceID, "") || s.audienceWithheldTarget(r, targetID, "") {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketUpdate, sourceID) {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketUpdate, targetID) {
		return
	}

	res, err := s.hub.MergeTicket(sourceID, hub.MergeTicketInput{
		TargetID:     targetID,
		Actor:        actor,
		Reason:       req.Reason,
		ScopeProject: s.scopeProject(r),
	})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "merge_failed", err.Error())
		return
	}

	gate := s.newReadGateForRequest(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"source":               ticketResponse(gate.mutationTicket(res.Source)),
		"target":               ticketResponse(gate.mutationTicket(res.Target)),
		"source_comment":       res.SourceComment,
		"target_comment":       res.TargetComment,
		"transferred_watchers": res.TransferredWatchers,
	})
}

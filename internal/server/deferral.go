package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

const maxDeferRequestBodyBytes = 64 << 10

type deferTicketReq struct {
	Revision string  `json:"revision"`
	TTL      *string `json:"ttl,omitempty"`
}

func (s *Server) handleDeferTicket(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	if model.CanonicalProject(actor) == "" {
		writeError(w, http.StatusBadRequest, "invalid_actor", hub.ErrDeferralInvalidActor.Error())
		return
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketUpdate, r.PathValue("id")) {
		return
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxDeferRequestBodyBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "failed to read request body")
		return
	}
	if len(raw) > maxDeferRequestBodyBytes {
		writeError(w, http.StatusBadRequest, "invalid_body", "request body exceeds 64 KiB limit")
		return
	}
	var req deferTicketReq
	if err := json.Unmarshal(raw, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "body must be JSON with a revision")
		return
	}

	res, err := s.hub.DeferTicketAttention(r.PathValue("id"), actor, scope, req.Revision, req.TTL)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if errors.Is(err, hub.ErrDeferralInvalidActor) {
		writeError(w, http.StatusBadRequest, "invalid_actor", err.Error())
		return
	}
	if errors.Is(err, model.ErrInvalidRevision) {
		writeError(w, http.StatusBadRequest, "invalid_revision", err.Error())
		return
	}
	if errors.Is(err, model.ErrInvalidDeferralTTL) {
		writeError(w, http.StatusBadRequest, "invalid_ttl", err.Error())
		return
	}
	if errors.Is(err, model.ErrDeferralRevisionChanged) {
		writeError(w, http.StatusConflict, "revision_changed", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "defer_failed", err.Error())
		return
	}
	if res.Deferred {
		writeJSON(w, http.StatusOK, map[string]any{
			"deferred": true,
			"deferral": res.Deferral,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deferred":   false,
		"reason":     res.Reason,
		"project":    res.Project,
		"ticket_id":  res.TicketID,
		"display_id": res.DisplayID,
	})
}

func (s *Server) handleCancelTicketDeferral(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	if model.CanonicalProject(actor) == "" {
		writeError(w, http.StatusBadRequest, "invalid_actor", hub.ErrDeferralInvalidActor.Error())
		return
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketUpdate, r.PathValue("id")) {
		return
	}

	res, err := s.hub.CancelTicketDeferral(r.PathValue("id"), actor, scope)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if errors.Is(err, hub.ErrDeferralInvalidActor) {
		writeError(w, http.StatusBadRequest, "invalid_actor", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "defer_cancel_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"cancelled":  res.Cancelled,
		"project":    res.Project,
		"ticket_id":  res.TicketID,
		"display_id": res.DisplayID,
	})
}

package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// judgmentRequestBodyLimit caps the raw body of POST /v1/tickets/{id}/judgment-requests.
const judgmentRequestBodyLimit = 2*model.MaxBodyBytes + 4*1024

// judgmentRequestBody is the agent's request. Unknown fields are refused so a caller cannot smuggle
// a decision or requester into the record.
type judgmentRequestBody struct {
	Action         string `json:"action"`
	Summary        string `json:"summary"`
	Recommendation string `json:"recommendation"`
}

// handleCreateJudgmentRequest serves POST /v1/tickets/{id}/judgment-requests (bearer agents only).
func (s *Server) handleCreateJudgmentRequest(w http.ResponseWriter, r *http.Request) {
	var body judgmentRequestBody
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, judgmentRequestBodyLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	id := r.PathValue("id")
	gate := s.newReadGateForRequest(r)
	// Hidden tickets (out of scope, unreadable, or unknown) share one not-found response.
	if !gate.ticketIDReadable(id) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	rec, tk, err := s.hub.CreateJudgmentRequest(r.Context(), id, s.principalFromRequest(r), hub.JudgmentRequestInput{
		Action:         body.Action,
		Summary:        body.Summary,
		Recommendation: body.Recommendation,
	}, s.scopeProject(r))
	if err != nil {
		writeJudgmentRequestErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"judgment_request": gate.redactJudgmentRequest(rec),
		"ticket":           ticketResponse(gate.mutationTicket(gate.redactRequest(tk))),
	})
}

// writeJudgmentRequestErr maps hub refusals to settled codes. Messages never name hidden tickets.
func writeJudgmentRequestErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, hub.ErrJudgmentInvalid):
		writeError(w, http.StatusBadRequest, "invalid_judgment_request", err.Error())
	case errors.Is(err, hub.ErrJudgmentPolicyDenied):
		// The hub's message carries the winning rule's rationale, which may be unreadable here.
		writeError(w, http.StatusForbidden, "policy_denied", "policy denies a judgment request for this ticket")
	case errors.Is(err, hub.ErrJudgmentNotNeeded):
		writeError(w, http.StatusConflict, "judgment_not_needed", "policy already permits this action; no judgment is needed")
	case errors.Is(err, hub.ErrJudgmentAlreadyApproved):
		writeError(w, http.StatusConflict, "judgment_already_approved", err.Error())
	case errors.Is(err, hub.ErrJudgmentPending):
		writeError(w, http.StatusConflict, "judgment_request_pending", err.Error())
	case errors.Is(err, hub.ErrOutboxConflict):
		writeError(w, http.StatusConflict, "lifecycle_conflict", err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
	default:
		writeError(w, http.StatusInternalServerError, "judgment_failed", "judgment request failed")
	}
}

// writeJudgmentResolveErr maps host-cookie resolution refusals. Unexpected failures are server
// errors with a generic message, never raw storage or index text.
func writeJudgmentResolveErr(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, hub.ErrJudgmentInvalid):
		writeUIMutationError(w, r, http.StatusBadRequest, err.Error())
	case errors.Is(err, hub.ErrOutboxConflict):
		writeUIMutationError(w, r, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeUIMutationError(w, r, http.StatusNotFound, "judgment request not found")
	default:
		writeUIMutationError(w, r, http.StatusInternalServerError, "judgment resolution failed")
	}
}

// handleListJudgmentRequests serves GET /v1/tickets/{id}/judgment-requests.
func (s *Server) handleListJudgmentRequests(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	gate := s.newReadGateForRequest(r)
	if !gate.ticketIDReadable(id) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	recs, err := s.hub.ListJudgmentRequests(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "judgment_failed", "judgment requests unavailable")
		return
	}
	out := make([]model.JudgmentRequest, 0, len(recs))
	for _, rec := range recs {
		out = append(out, gate.redactJudgmentRequest(rec))
	}
	writeJSON(w, http.StatusOK, map[string]any{"judgment_requests": out})
}

// redactJudgmentRequest withholds requester and decider names the gate's principal cannot discover.
func (g *readGate) redactJudgmentRequest(rec model.JudgmentRequest) model.JudgmentRequest {
	if !g.refReadable(refActor, rec.Requester) {
		rec.Requester = ""
	}
	if !g.refReadable(refActor, rec.DecidedBy) {
		rec.DecidedBy = ""
	}
	return rec
}

// handleWebJudgmentResolve returns a host-cookie handler that resolves one judgment request as
// approve, defer, or decline. The route guards (cookie session, same-origin CSRF, writable mode)
// run before it; a second resolution finds no pending record and answers not-found.
func (s *Server) handleWebJudgmentResolve(outcome string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
			return
		}
		ticketID := r.PathValue("id")
		requestID := r.PathValue("rid")
		redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
		gate := s.newWebReadGateForRequest(r)
		if !gate.ticketIDReadable(ticketID) {
			writeUIMutationError(w, r, http.StatusNotFound, "ticket not found")
			return
		}
		note := strings.TrimSpace(r.PostFormValue("note"))
		if _, _, err := s.hub.DecideJudgmentRequest(r.Context(), ticketID, requestID, outcome, s.outboxHumanActor(r), note, s.scopeProject(r)); err != nil {
			writeJudgmentResolveErr(w, r, err)
			return
		}
		writeUIMutationOK(w, r, redirectTarget)
	}
}

// handleWebOutboxDeferBuild returns a Gate 3 build ticket to triaging from the Outbox.
func (s *Server) handleWebOutboxDeferBuild(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	ticketID := r.PathValue("id")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	gate := s.newWebReadGateForRequest(r)
	if !gate.ticketIDReadable(ticketID) {
		writeUIMutationError(w, r, http.StatusNotFound, "ticket not found")
		return
	}
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if _, err := s.hub.DeferBuildTicket(r.Context(), ticketID, s.outboxHumanActor(r), reason, s.scopeProject(r)); err != nil {
		writeJudgmentResolveErr(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

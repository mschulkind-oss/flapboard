package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// triageCompleteBodyLimit caps the raw body of POST /v1/tickets/{id}/triage-complete.
const triageCompleteBodyLimit = 4 * 1024

// decodeTriageCompleteBody accepts an empty body or exactly one JSON object with no fields.
// Every policy-relevant field (auto_build, kind, trust, ...) is refused, so the route never
// accepts caller overrides of the gate:build outcome.
func decodeTriageCompleteBody(w http.ResponseWriter, r *http.Request) error {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, triageCompleteBodyLimit))
	if err != nil {
		return err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	if trimmed[0] != '{' {
		return errors.New("body must be empty or a JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var body struct{}
	if err := dec.Decode(&body); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after JSON object")
	}
	return nil
}

// handleTriageComplete serves POST /v1/tickets/{id}/triage-complete.
func (s *Server) handleTriageComplete(w http.ResponseWriter, r *http.Request) {
	if err := decodeTriageCompleteBody(w, r); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	id := r.PathValue("id")
	// Hidden tickets (out of scope, unreadable, or unknown) share one not-found response.
	gate := s.newReadGateForRequest(r)
	if !gate.ticketIDReadable(id) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionGateTriage, id) {
		return
	}
	res, err := s.hub.CompleteTriage(r.Context(), id, s.principalFromRequest(r), s.scopeProject(r))
	if err != nil {
		s.writeTriageCompleteErr(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ticket":          ticketResponse(gate.mutationTicket(gate.redactRequest(res.Ticket))),
		"decision":        res.Decision,
		"from_lifecycle":  res.From,
		"to_lifecycle":    res.To,
		"lifecycle_event": "triage_complete",
	})
}

// writeTriageCompleteErr maps hub refusals to the settled triage-complete codes.
func (s *Server) writeTriageCompleteErr(w http.ResponseWriter, r *http.Request, err error) {
	var denied *hub.TriageDeniedError
	switch {
	case errors.As(err, &denied):
		gate := s.newReadGateForRequest(r)
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":     "triage_denied",
			"error":    denied.Decision.Rationale,
			"hint":     strings.TrimSpace(denied.Decision.Remedy),
			"decision": denied.Decision,
			"ticket":   ticketResponse(gate.mutationTicket(gate.redactRequest(denied.Ticket))),
		})
	case errors.Is(err, hub.ErrOutboxConflict):
		writeError(w, http.StatusConflict, "lifecycle_conflict", err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
	default:
		writeError(w, http.StatusInternalServerError, "triage_failed", err.Error())
	}
}

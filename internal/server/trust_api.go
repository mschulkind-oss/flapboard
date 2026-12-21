package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// trustChangeReq is the only client-controlled input for trust changes. Attribution fields such as
// actor, actor_kind, rule_id, and source_ref are not decoded, so they are ignored.
type trustChangeReq struct {
	Trust  string `json:"trust"`
	Reason string `json:"reason"`
}

// trustWriteAuthorized accepts bearer callers and enforces the host-admin cookie plus same-origin
// CSRF for cookie callers. Named consumer cookies are refused with human_approval_required.
func (s *Server) trustWriteAuthorized(w http.ResponseWriter, r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		return true
	}
	if !s.hasAdminHumanSession(r) {
		writeHumanApprovalRequired(w, r)
		return false
	}
	if !checkSameOriginCSRF(r) {
		writeError(w, http.StatusForbidden, "human_approval_required", "cross-origin request rejected by CSRF guard")
		return false
	}
	s.setHumanSessionCookie(w, r)
	return true
}

// decodeTrustChange parses the bounded body and validates trust and reason. It writes the 400 itself.
func decodeTrustChange(w http.ResponseWriter, r *http.Request) (trustChangeReq, bool) {
	var req trustChangeReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 6*model.MaxBodyBytes+4*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return req, false
	}
	if _, err := model.NormalizeTrust(req.Trust); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_trust", err.Error())
		return req, false
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || len(reason) > model.MaxBodyBytes {
		writeError(w, http.StatusBadRequest, "invalid_reason", "reason is required and must be at most the body size limit")
		return req, false
	}
	req.Reason = reason
	return req, true
}

// trustTicketAllowed applies scope and the read gate, then evaluates trust:change for every principal.
// A ticket outside the caller's view reads as not found; a policy refusal writes the 403.
func (s *Server) trustTicketAllowed(w http.ResponseWriter, r *http.Request, t model.Ticket) bool {
	scope := s.scopeProject(r)
	if (scope != "" && t.Project != scope) || !s.newReadGateForRequest(r).allowsTicket(t) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return false
	}
	p := s.principalFromRequest(r)
	res := ticketPolicyResource(t)
	dec := s.policyEngine().Evaluate(r.Context(), policy.Request{Principal: p, Action: policy.ActionTrustChange, Resource: res})
	addAuditDecision(r, p.ID, dec.RelevantBinding)
	if !dec.Allowed {
		writeActionDenied(w, p, policy.ActionTrustChange, res, dec)
		return false
	}
	return true
}

// writeTrustErr maps hub refusals to the documented trust-change error codes.
func writeTrustErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, store.ErrTrustUnchanged):
		writeError(w, http.StatusBadRequest, "trust_unchanged", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "trust_change_failed", err.Error())
	}
}

// handleChangeTicketTrust serves POST /v1/tickets/{id}/trust.
func (s *Server) handleChangeTicketTrust(w http.ResponseWriter, r *http.Request) {
	if !s.trustWriteAuthorized(w, r) {
		return
	}
	req, ok := decodeTrustChange(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	t, _, err := s.hub.GetTicket(id, "")
	if err != nil || !s.trustTicketAllowedOrWrite(w, r, t, err) {
		return
	}
	updated, rec, err := s.hub.ChangeTicketTrust(t.ID, s.principalFromRequest(r), req.Trust, req.Reason)
	if err != nil {
		writeTrustErr(w, err)
		return
	}
	gate := s.newReadGateForRequest(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"ticket":       ticketResponse(gate.sanitizeTicket(updated)),
		"trust_change": rec,
	})
}

// handleChangeCommentTrust serves POST /v1/tickets/{id}/comments/{cid}/trust.
func (s *Server) handleChangeCommentTrust(w http.ResponseWriter, r *http.Request) {
	if !s.trustWriteAuthorized(w, r) {
		return
	}
	req, ok := decodeTrustChange(w, r)
	if !ok {
		return
	}
	cid, ok := normalizeTrustCommentID(r.PathValue("cid"))
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_comment_id", "comment id is malformed")
		return
	}
	id := r.PathValue("id")
	t, _, err := s.hub.GetTicket(id, "")
	if err != nil || !s.trustTicketAllowedOrWrite(w, r, t, err) {
		return
	}
	_, c, rec, err := s.hub.ChangeCommentTrust(t.ID, cid, s.principalFromRequest(r), req.Trust, req.Reason)
	if err != nil {
		writeTrustErr(w, err)
		return
	}
	gate := s.newReadGateForRequest(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"comment":      gate.sanitizeComment(c),
		"trust_change": rec,
	})
}

// trustTicketAllowedOrWrite maps a lookup error to 404 and otherwise applies trustTicketAllowed.
// It reports whether the handler should continue.
func (s *Server) trustTicketAllowedOrWrite(w http.ResponseWriter, r *http.Request, t model.Ticket, err error) bool {
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return false
	}
	return s.trustTicketAllowed(w, r, t)
}

// handleListTrustHistory serves GET /v1/tickets/{id}/trust-history[?comment=<cid>].
func (s *Server) handleListTrustHistory(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	cid := ""
	if raw := strings.TrimSpace(r.URL.Query().Get("comment")); raw != "" {
		var ok bool
		if cid, ok = normalizeTrustCommentID(raw); !ok {
			writeError(w, http.StatusBadRequest, "invalid_comment_id", "comment id is malformed")
			return
		}
	}
	// Same visibility as GET /v1/tickets/{id}: hidden and missing tickets share one 404.
	if !s.newReadGateForRequest(r).ticketIDReadable(id) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	t, _, err := s.hub.GetTicket(id, s.scopeProject(r))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error())
		return
	}
	entries, err := s.hub.ListTrustHistory(t.ID, cid)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "trust_history_failed", err.Error())
		return
	}
	if entries == nil {
		entries = []model.TrustChange{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticket_id": t.ID, "entries": entries})
}

// normalizeTrustCommentID accepts only well-formed comment IDs (c<N>, case-insensitive) and returns the canonical form.
func normalizeTrustCommentID(raw string) (string, bool) {
	if _, ok := model.ParseCommentSeq(strings.TrimSpace(raw)); !ok {
		return "", false
	}
	return model.NormalizeCommentID(raw), true
}

package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func (s *Server) outboxHumanActor(r *http.Request) string {
	actor := "human"
	if s.opts.TrustActorHeader {
		if hdr := strings.TrimSpace(r.Header.Get("X-Actor")); hdr != "" {
			actor = hdr
		}
	}
	return actor
}

func (s *Server) writeOutboxGateError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeUIMutationError(w, r, http.StatusNotFound, err.Error())
	case errors.Is(err, hub.ErrOutboxConflict):
		writeUIMutationError(w, r, http.StatusConflict, err.Error())
	default:
		writeUIMutationError(w, r, http.StatusBadRequest, err.Error())
	}
}

func (s *Server) handleWebOutboxAdmit(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	ticketID := r.PathValue("id")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	if _, err := s.hub.AdmitTicket(r.Context(), ticketID, s.outboxHumanActor(r), ""); err != nil {
		s.writeOutboxGateError(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

func (s *Server) handleWebOutboxDecline(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	ticketID := r.PathValue("id")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if _, err := s.hub.DeclineQuarantinedTicket(r.Context(), ticketID, s.outboxHumanActor(r), reason, ""); err != nil {
		s.writeOutboxGateError(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

func (s *Server) handleWebOutboxApproveBuild(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	ticketID := r.PathValue("id")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	if _, err := s.hub.ApproveBuildTicket(r.Context(), ticketID, s.outboxHumanActor(r), ""); err != nil {
		s.writeOutboxGateError(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

func (s *Server) handleWebOutboxDeclineBuild(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	ticketID := r.PathValue("id")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if _, err := s.hub.DeclineBuildTicket(r.Context(), ticketID, s.outboxHumanActor(r), reason, ""); err != nil {
		s.writeOutboxGateError(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

func (s *Server) handleWebOutboxSkip(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	ticketID := r.PathValue("id")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if _, err := s.hub.SkipOutboxTicket(r.Context(), ticketID, s.outboxHumanActor(r), reason, ""); err != nil {
		s.writeOutboxGateError(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

type createPolicyProposalReq struct {
	Project   string         `json:"project"`
	Title     string         `json:"title"`
	Rationale string         `json:"rationale"`
	Changes   map[string]any `json:"changes"`
}

func (s *Server) handleCreatePolicyProposal(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req createPolicyProposalReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	project := strings.ToLower(strings.TrimSpace(req.Project))
	if scope := s.scopeProject(r); scope != "" {
		if project != "" && project != scope {
			writeError(w, http.StatusNotFound, "not_found", "project not in scope")
			return
		}
		project = scope
	}
	prop, err := s.hub.CreatePolicyProposal(hub.CreatePolicyProposalInput{
		Project:    project,
		Title:      req.Title,
		Rationale:  req.Rationale,
		ProposedBy: actor,
		Changes:    req.Changes,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "create_proposal_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, prop)
}

func (s *Server) handleWebOutboxProposalApprove(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	pid := r.PathValue("pid")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	if _, err := s.hub.ApprovePolicyProposal(pid, s.outboxHumanActor(r)); err != nil {
		s.writeOutboxGateError(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

func (s *Server) handleWebOutboxProposalReject(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	pid := r.PathValue("pid")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	if _, err := s.hub.RejectPolicyProposal(pid, s.outboxHumanActor(r)); err != nil {
		s.writeOutboxGateError(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

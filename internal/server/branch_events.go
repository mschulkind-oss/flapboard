package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

type branchEventReq struct {
	Project     string `json:"project"`
	Repository  string `json:"repository"`
	Branch      string `json:"branch"`
	OldRevision string `json:"old_revision"`
	NewRevision string `json:"new_revision"`
}

// handleBranchEvent records a branch change as a branch.updated event without creating a ticket
// (design: branch-change-watch-events §2.2). Checks run in order: project slug, scope, policy, body
// and adoption.
func (s *Server) handleBranchEvent(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req branchEventReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, model.MaxBodyBytes+32*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	project := strings.ToLower(strings.TrimSpace(req.Project))
	if err := model.ValidateProjectSlug(project); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_branch_event", fmt.Sprintf("project: %v", err))
		return
	}
	if sp := s.scopeProject(r); sp != "" && project != sp {
		writeError(w, http.StatusForbidden, "project_out_of_scope", fmt.Sprintf("project %q is outside the scoped project %q", project, sp))
		return
	}
	if bound := s.boundProjects(r); len(bound) > 0 && !slices.Contains(bound, project) {
		writeError(w, http.StatusForbidden, "project_out_of_scope", fmt.Sprintf("project %q is outside token bound project(s): %s", project, strings.Join(bound, ", ")))
		return
	}
	if _, ok := s.enforceActionPolicy(w, r, policy.ActionTicketUpdate, policy.Resource{Project: project}); !ok {
		return
	}
	ev, err := s.hub.RecordBranchChange(hub.BranchChangeInput{
		Project:     project,
		Repository:  req.Repository,
		Branch:      req.Branch,
		OldRevision: req.OldRevision,
		NewRevision: req.NewRevision,
		Actor:       actor,
	})
	if errors.Is(err, store.ErrProjectNotAdopted) {
		writeError(w, http.StatusNotFound, "project_not_adopted", err.Error())
		return
	}
	if errors.Is(err, hub.ErrInvalidBranchEvent) {
		writeError(w, http.StatusBadRequest, "invalid_branch_event", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "branch_event_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, ev)
}

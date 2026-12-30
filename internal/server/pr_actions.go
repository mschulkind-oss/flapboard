package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
	"github.com/mschulkind-oss/flapboard/internal/web"
)

// Architecture and invariants: docs/reference/github-pr-lifecycle.md

// SetPRFetcher configures the GitHub PR fetcher used by POST /v1/prs/track.
func (s *Server) SetPRFetcher(f hub.PRFetcher) {
	s.prFetcher = f
}

type proposePRActionReq struct {
	Type             string `json:"type"`
	HeadSHA          string `json:"head_sha"`
	ReviewEvent      string `json:"review_event,omitempty"`
	MergeMethod      string `json:"merge_method,omitempty"`
	Body             string `json:"body,omitempty"`
	Repo             string `json:"repo,omitempty"`
	BaseBranch       string `json:"base_branch,omitempty"`
	HeadBranch       string `json:"head_branch,omitempty"`
	Title            string `json:"title,omitempty"`
	OverrideCIStatus bool   `json:"override_ci_status,omitempty"`
}

// writePRActionError maps hub PR action errors onto API status codes.
func writePRActionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, hub.ErrStaleHeadSHA):
		writeError(w, http.StatusConflict, "head_sha_changed", err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, hub.ErrOutboxConflict):
		writeError(w, http.StatusConflict, "outbox_conflict", err.Error())
	default:
		writeError(w, http.StatusBadRequest, "pr_action_failed", err.Error())
	}
}

func (s *Server) handleProposePRAction(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	scope, ok := s.checkTicketInScope(w, r, id)
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketUpdate, id) {
		return
	}
	var req proposePRActionReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	_, action, err := s.hub.ProposePRAction(r.Context(), hub.ProposePRActionInput{
		TicketID:         id,
		Type:             req.Type,
		HeadSHA:          req.HeadSHA,
		ReviewEvent:      req.ReviewEvent,
		MergeMethod:      req.MergeMethod,
		Body:             req.Body,
		Repo:             req.Repo,
		BaseBranch:       req.BaseBranch,
		HeadBranch:       req.HeadBranch,
		Title:            req.Title,
		Actor:            actor,
		ScopeProject:     scope,
		OverrideCIStatus: req.OverrideCIStatus,
	})
	if err != nil {
		writePRActionError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, action)
}

func (s *Server) handleListPRActions(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status == "" {
		status = model.PRActionPendingApproval
	}
	actions, err := s.hub.ListPRActions("", status, s.scopeProject(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}
	gate := s.newReadGateForRequest(r)
	actions = slices.DeleteFunc(actions, func(a model.PRAction) bool { return !gate.ticketIDReadable(a.TicketID) })
	if actions == nil {
		actions = []model.PRAction{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"pr_actions": actions})
}

type trackPRReq struct {
	URL       string `json:"url"`
	Project   string `json:"project"`
	Direction string `json:"direction"`
}

func (s *Server) handleTrackPR(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req trackPRReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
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
	if bound := s.boundProjects(r); len(bound) > 0 && s.scopeProject(r) == "" {
		if project == "" && len(bound) == 1 {
			project = bound[0]
		}
		if project == "" {
			writeError(w, http.StatusBadRequest, "project_required", "project is required for a multi-project token")
			return
		}
		if !slices.Contains(bound, project) {
			writeError(w, http.StatusNotFound, "not_found", "project not in scope")
			return
		}
	}
	targetProject := project
	if targetProject == "" {
		targetProject = model.InboxProject
	}
	if _, ok := s.enforceActionPolicy(w, r, policy.ActionTicketUpdate, policy.Resource{Project: targetProject}); !ok {
		return
	}
	if s.prFetcher == nil {
		writeError(w, http.StatusServiceUnavailable, "pr_fetcher_unavailable", "GitHub PR tracking is not configured on this hub")
		return
	}
	t, created, changed, err := s.hub.TrackPRByURL(r.Context(), req.URL, project, req.Direction, actor, s.prFetcher)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "track_failed", err.Error())
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	t = s.newReadGateForRequest(r).redactRequest(t)
	writeJSON(w, status, map[string]any{"ticket": t, "created": created, "changed": changed})
}

func (s *Server) handleWebPRActionApprove(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	var body *string
	if r.PostForm.Has("body") {
		b := r.PostFormValue("body")
		body = &b
	}
	if !s.webPRActionVisible(r, r.PathValue("id")) {
		writeUIMutationError(w, r, http.StatusNotFound, "not found")
		return
	}
	_, _, err := s.hub.ApprovePRAction(r.Context(), r.PathValue("id"), hub.ApprovePRActionInput{
		Actor: s.outboxHumanActor(r),
		Body:  body,
	})
	if err != nil {
		writePRActionWebError(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

func (s *Server) handleWebPRActionReject(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	if !s.webPRActionVisible(r, r.PathValue("id")) {
		writeUIMutationError(w, r, http.StatusNotFound, "not found")
		return
	}
	_, _, err := s.hub.RejectPRAction(r.Context(), r.PathValue("id"), hub.RejectPRActionInput{
		Actor:  s.outboxHumanActor(r),
		Reason: strings.TrimSpace(r.PostFormValue("reason")),
	})
	if err != nil {
		writePRActionWebError(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

// webPRActionVisible reports whether the web caller's gate can see the PR action's ticket.
func (s *Server) webPRActionVisible(r *http.Request, id string) bool {
	action, err := s.hub.Store().GetPRAction(id)
	if err != nil {
		return false
	}
	return s.newWebReadGateForRequest(r).ticketIDReadable(action.TicketID)
}

func writePRActionWebError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, hub.ErrStaleHeadSHA):
		writeUIMutationError(w, r, http.StatusConflict, "head_sha_changed: "+err.Error())
	case errors.Is(err, store.ErrNotFound):
		writeUIMutationError(w, r, http.StatusNotFound, err.Error())
	case errors.Is(err, hub.ErrOutboxConflict):
		writeUIMutationError(w, r, http.StatusConflict, err.Error())
	default:
		writeUIMutationError(w, r, http.StatusBadRequest, err.Error())
	}
}

// openPRActionCards returns pending and stale PR action cards (empty ticketID means all tickets).
// Stale cards keep their SHA-changed notice visible until a human rejects them.
func (s *Server) openPRActionCards(ticketID string) []web.PRActionCard {
	var out []web.PRActionCard
	for _, c := range s.prActionCards(ticketID, "") {
		if c.Pending || c.Stale {
			out = append(out, c)
		}
	}
	return out
}

// prActionCards loads actions with the given status (empty means any) for ticketID (empty
// means all tickets) and pairs each with its ticket for rendering.
func (s *Server) prActionCards(ticketID, status string) []web.PRActionCard {
	actions, err := s.hub.ListPRActions(ticketID, status, "")
	if err != nil || len(actions) == 0 {
		return nil
	}
	cards := make([]web.PRActionCard, 0, len(actions))
	for _, a := range actions {
		t, _, gerr := s.hub.GetTicket(a.TicketID, "")
		if gerr != nil {
			continue
		}
		cards = append(cards, web.NewPRActionCard(a, t))
	}
	return cards
}

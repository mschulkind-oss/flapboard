package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// subscriptionTicket resolves the path ticket for subscription routes through the read gate.
// Unreadable or missing tickets get the uniform not-found response.
func (s *Server) subscriptionTicket(w http.ResponseWriter, r *http.Request, gate *readGate) (model.Ticket, bool) {
	id := r.PathValue("id")
	if !gate.ticketIDReadable(id) {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ticket %q not found", id))
		return model.Ticket{}, false
	}
	t, _, err := s.hub.GetTicket(id, "")
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ticket %q not found", id))
			return model.Ticket{}, false
		}
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error())
		return model.Ticket{}, false
	}
	return t, true
}

// subscriptionProject resolves the subscribing project: explicit, else the scope, else the actor's
// project. It refuses the inbox and projects outside explicit token bounds.
func (s *Server) subscriptionProject(w http.ResponseWriter, r *http.Request, actor, raw string) (string, bool) {
	project := strings.ToLower(strings.TrimSpace(raw))
	if project == "" {
		project = s.scopeProject(r)
	}
	if project == "" {
		project = model.CanonicalProject(actor)
	}
	if project == "" || project == model.InboxProject {
		writeError(w, http.StatusBadRequest, "invalid_project", "a subscribing project is required and cannot be the inbox")
		return "", false
	}
	if sc := s.scopeProject(r); sc != "" && project != sc {
		writeError(w, http.StatusForbidden, "scope_denied", fmt.Sprintf("project %q is outside this request's scope", project))
		return "", false
	}
	if bound := s.boundProjects(r); len(bound) > 0 && !slices.Contains(bound, project) {
		writeError(w, http.StatusForbidden, "scope_denied", fmt.Sprintf("project %q is outside this token's scope", project))
		return "", false
	}
	return project, true
}

// handleListSubscriptions serves GET /v1/tickets/{id}/subscriptions.
func (s *Server) handleListSubscriptions(w http.ResponseWriter, r *http.Request) {
	gate := s.newReadGateForRequest(r)
	t, ok := s.subscriptionTicket(w, r, gate)
	if !ok {
		return
	}
	_, subs, err := s.hub.ListLifecycleSubscriptions(t.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}
	out := []model.LifecycleSubscription{}
	for _, sub := range subs {
		if gate.allowsProjectDiscover(sub.Project) {
			out = append(out, gate.redactLifecycleSubscription(sub))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	writeJSON(w, http.StatusOK, map[string]any{"ticket_id": t.ID, "subscriptions": out})
}

// handlePutSubscription serves PUT /v1/tickets/{id}/subscriptions. It never creates a dependency.
func (s *Server) handlePutSubscription(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	raw, _, ok := readBodyKeys(w, r, model.MaxBodyBytes+32*1024)
	if !ok {
		return
	}
	var body struct {
		Project     string   `json:"project"`
		Transitions []string `json:"transitions"`
	}
	if !decodeBody(w, raw, &body) {
		return
	}
	transitions, err := model.NormalizeLifecycleTransitions(body.Transitions)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_transitions", err.Error())
		return
	}
	gate := s.newReadGateForRequest(r)
	t, ok := s.subscriptionTicket(w, r, gate)
	if !ok {
		return
	}
	project, ok := s.subscriptionProject(w, r, actor, body.Project)
	if !ok {
		return
	}
	if _, ok := s.enforceActionPolicy(w, r, policy.ActionTicketSubscribe, policy.Resource{Project: project, TicketID: t.ID}); !ok {
		return
	}
	_, sub, err := s.hub.SetLifecycleSubscription(t.ID, project, transitions, s.principalFromRequest(r).ID)
	if errors.Is(err, store.ErrProjectNotAdopted) {
		writeError(w, http.StatusBadRequest, "invalid_project", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "subscribe_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticket_id": t.ID, "subscription": gate.redactLifecycleSubscription(sub)})
}

// handleDeleteSubscription serves DELETE /v1/tickets/{id}/subscriptions (?project= or a JSON body).
func (s *Server) handleDeleteSubscription(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	raw := r.URL.Query().Get("project")
	if raw == "" && r.ContentLength != 0 {
		body, _, ok := readBodyKeys(w, r, model.MaxBodyBytes+32*1024)
		if !ok {
			return
		}
		var b struct {
			Project string `json:"project"`
		}
		if !decodeBody(w, body, &b) {
			return
		}
		raw = b.Project
	}
	gate := s.newReadGateForRequest(r)
	t, ok := s.subscriptionTicket(w, r, gate)
	if !ok {
		return
	}
	project, ok := s.subscriptionProject(w, r, actor, raw)
	if !ok {
		return
	}
	if _, ok := s.enforceActionPolicy(w, r, policy.ActionTicketSubscribe, policy.Resource{Project: project, TicketID: t.ID}); !ok {
		return
	}
	_, removed, err := s.hub.RemoveLifecycleSubscription(t.ID, project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "unsubscribe_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ticket_id": t.ID, "project": project, "removed": removed})
}

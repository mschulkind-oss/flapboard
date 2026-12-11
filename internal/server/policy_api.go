package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

type policyExplainResponse struct {
	Principal policy.Principal `json:"principal"`
	Action    string           `json:"action"`
	Resource  policy.Resource  `json:"resource"`
	Decision  policy.Decision  `json:"decision"`
}

type policyRulesResponse struct {
	Principal policy.Principal         `json:"principal"`
	Rules     []policy.RuleSummary     `json:"rules"`
	Defaults  policy.EffectiveDefaults `json:"defaults"`
}

func (s *Server) policyEngine() *policy.Engine {
	var hubPolicy model.PolicyConfig
	if s.hub != nil && s.hub.Config() != nil {
		hubPolicy = s.hub.Config().Policy
	}
	var projects []model.Project
	if s.hub != nil && s.hub.Store() != nil {
		if ps, err := s.hub.Store().ListProjects(); err == nil {
			projects = ps
		}
	}
	return policy.NewEngine(hubPolicy, projects)
}

// principalFromRequest derives the authoritative Principal from the verified
// bearer token (+ trusted X-Scope-Project when TrustActorHeader is enabled) or
// the host-only human session cookie. Self-asserted X-Actor is never used.
func (s *Server) principalFromRequest(r *http.Request) policy.Principal {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		if tok, ok := config.MatchTokenScope(token, s.tokens); ok {
			trustedScope := ""
			if s.opts.TrustActorHeader {
				trustedScope = strings.ToLower(strings.TrimSpace(r.Header.Get("X-Scope-Project")))
			}
			return policy.PrincipalFromToken(tok, trustedScope)
		}
	}
	if s.hasValidHumanSession(r) {
		return policy.HumanPrincipal()
	}
	return policy.AnonymousPrincipal()
}

func (s *Server) requireAuthOrHumanSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(r.Header.Get("Authorization")) == "" && s.hasValidHumanSession(r) {
			next.ServeHTTP(w, r)
			return
		}
		s.requireAuth(next).ServeHTTP(w, r)
	})
}

func (s *Server) handlePolicyExplain(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rawAction := strings.TrimSpace(q.Get("action"))
	if rawAction == "" {
		writeError(w, http.StatusBadRequest, "missing_action", "query parameter 'action' is required")
		return
	}

	principal := s.principalFromRequest(r)
	res := policy.Resource{
		Project:      strings.TrimSpace(q.Get("project")),
		Kind:         strings.TrimSpace(q.Get("kind")),
		Provenance:   strings.TrimSpace(q.Get("provenance")),
		Trust:        strings.TrimSpace(q.Get("trust")),
		Sensitivity:  strings.TrimSpace(q.Get("sensitivity")),
		GitHubAuthor: strings.TrimSpace(q.Get("author")),
	}
	if res.GitHubAuthor == "" {
		res.GitHubAuthor = strings.TrimSpace(q.Get("github_author"))
	}

	if ticketID := strings.TrimSpace(q.Get("ticket")); ticketID != "" {
		scope, ok := s.checkTicketInScope(w, r, ticketID)
		if !ok {
			return
		}
		t, _, err := s.hub.GetTicket(ticketID, scope)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ticket %q not found", ticketID))
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "get_failed", err.Error())
			return
		}
		res.TicketID = t.ID
		if res.Project == "" {
			res.Project = t.Project
		}
		if res.Kind == "" {
			res.Kind = t.Kind
		}
		if t.ExternalRef != nil {
			if res.Provenance == "" && t.ExternalRef.Adapter != "" {
				if t.ExternalRef.Kind != "" {
					res.Provenance = t.ExternalRef.Adapter + ":" + t.ExternalRef.Kind
				} else {
					res.Provenance = t.ExternalRef.Adapter
				}
			}
			if res.Trust == "" {
				res.Trust = "untrusted"
			}
			if res.SourceRef == "" {
				res.SourceRef = t.ExternalRef.Key
				if res.SourceRef == "" {
					res.SourceRef = t.ExternalRef.URL
				}
			}
		}
	}

	eng := s.policyEngine()
	dec := eng.Evaluate(r.Context(), policy.Request{
		Principal: principal,
		Action:    rawAction,
		Resource:  res,
	})

	writeJSON(w, http.StatusOK, policyExplainResponse{
		Principal: principal,
		Action:    policy.NormalizeAction(rawAction),
		Resource:  res,
		Decision:  dec,
	})
}

func (s *Server) handlePolicyRules(w http.ResponseWriter, r *http.Request) {
	principal := s.principalFromRequest(r)
	projectFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("project")))
	if projectFilter != "" {
		if bound := s.boundProjects(r); len(bound) > 0 && !slices.Contains(bound, projectFilter) {
			writeError(w, http.StatusForbidden, "project_out_of_scope", fmt.Sprintf("project %q is outside token bound project(s): %s", projectFilter, strings.Join(bound, ", ")))
			return
		}
	}

	eng := s.policyEngine()
	rules := eng.RulesForPrincipal(principal, projectFilter)
	writeJSON(w, http.StatusOK, policyRulesResponse{
		Principal: principal,
		Rules:     rules,
		Defaults:  eng.Defaults(),
	})
}

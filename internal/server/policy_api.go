package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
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
			if config.IsProxyKind(tok.Kind) {
				caller := proxyCaller(r, tok)
				if caller == "" {
					return policy.AnonymousPrincipal()
				}
				return policy.PrincipalFromProxy(tok, caller, trustedScope)
			}
			return policy.PrincipalFromToken(tok, trustedScope)
		}
	}
	if sess, ok := s.humanSessionFromRequest(r); ok {
		if sess.consumer == "" {
			return policy.HumanPrincipal()
		}
		p, _ := s.consumerReadPrincipal(sess.consumer)
		return p
	}
	return policy.AnonymousPrincipal()
}

// consumerReadPrincipal resolves a named consumer session to its principal and
// explicit bound projects. An unscoped consumer returns nil bound (all hub
// projects). A scoped consumer whose allowlist matches nothing fails closed.
func (s *Server) consumerReadPrincipal(name string) (policy.Principal, []string) {
	cc, ok := s.configuredConsumer(name)
	if !ok {
		return policy.AnonymousPrincipal(), []string{}
	}
	if len(cc.Projects) == 0 && len(cc.Boundaries) == 0 {
		return policy.ConsumerHumanPrincipal(name, nil), nil
	}
	bound := slices.Clone(cc.Projects)
	if len(cc.Boundaries) > 0 && s.hub != nil {
		summaries, err := s.hub.ListProjectSummaries()
		if err == nil {
			for _, ps := range summaries {
				if slices.Contains(cc.Boundaries, ps.EffectiveBoundary()) && !slices.Contains(bound, ps.Slug) {
					bound = append(bound, ps.Slug)
				}
			}
		}
	}
	if len(bound) == 0 {
		return policy.AnonymousPrincipal(), []string{}
	}
	if bound == nil {
		bound = []string{}
	}
	return policy.ConsumerHumanPrincipal(name, bound), bound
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

	gate := s.newReadGateForRequest(r)
	var res policy.Resource
	if ticketID := strings.TrimSpace(q.Get("ticket")); ticketID != "" {
		t, _, err := s.hub.GetTicket(ticketID, "")
		hidden := errors.Is(err, store.ErrNotFound)
		if err == nil {
			// Judge the requested reference's prefix too, so a moved-from alias of a hidden project
			// stays hidden even when the ticket now lives in a readable project.
			_, prefix, _, perr := model.ParseTicketID(ticketID)
			hidden = perr != nil || !gate.prefixReadable(prefix) || !gate.allowsTicket(t)
		}
		if hidden {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ticket %q not found", ticketID))
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "get_failed", err.Error())
			return
		}
		// A ticket-backed explain judges only the ticket's canonical attributes, exactly as intake
		// does. Every resource query parameter is ignored, so a caller cannot forge a different
		// project, kind, trust, provenance, author, or defect attestation.
		res = gate.ticketResource(t)
		// Intake judges gate:admit on the contribution author, so Explain must too.
		res.GitHubAuthor = strings.TrimSpace(t.Context["author"])
		// defect_verified comes only from the canonical sidecar.
		dv, derr := s.hub.GetDefectVerification(t.ID)
		if derr != nil {
			writeError(w, http.StatusInternalServerError, "get_failed", derr.Error())
			return
		}
		res.DefectVerified = dv != nil
		// design_approved likewise comes only from the canonical judgment sidecar.
		approved, aerr := s.hub.HasApprovedDesignJudgment(t.ID)
		if aerr != nil {
			writeError(w, http.StatusInternalServerError, "get_failed", aerr.Error())
			return
		}
		res.DesignApproved = approved
	} else {
		// Hypothetical request without a ticket: the query supplies every resource attribute.
		res = policy.Resource{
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
		if v := strings.TrimSpace(q.Get("defect_verified")); v != "" {
			b, perr := strconv.ParseBool(v)
			if perr != nil {
				writeError(w, http.StatusBadRequest, "invalid_defect_verified", "query parameter 'defect_verified' must be a boolean")
				return
			}
			res.DefectVerified = b
		}
		if v := strings.TrimSpace(q.Get("design_approved")); v != "" {
			b, perr := strconv.ParseBool(v)
			if perr != nil {
				writeError(w, http.StatusBadRequest, "invalid_design_approved", "query parameter 'design_approved' must be a boolean")
				return
			}
			res.DesignApproved = b
		}
		if v := strings.TrimSpace(q.Get("visibility")); v != "" {
			res.Visibility = v
		}
		if v := firstNonEmpty(strings.TrimSpace(q.Get("boundary")), strings.TrimSpace(q.Get("target_boundary"))); v != "" {
			res.TargetBoundary = v
		}
		if raw := firstNonEmpty(strings.TrimSpace(q.Get("audience_tags")), strings.TrimSpace(q.Get("audience"))); raw != "" {
			res.AudienceTags = parseAudienceTags(raw)
		}
	}

	dec := gate.eng.Evaluate(r.Context(), policy.Request{
		Principal: gate.principal,
		Action:    rawAction,
		Resource:  res,
	})

	writeJSON(w, http.StatusOK, policyExplainResponse{
		Principal: gate.principal,
		Action:    policy.NormalizeAction(rawAction),
		Resource:  res,
		Decision:  dec,
	})
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func parseAudienceTags(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		tag := strings.ToLower(strings.TrimSpace(part))
		if tag != "" && !slices.Contains(out, tag) {
			out = append(out, tag)
		}
	}
	return out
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
	rules := []policy.RuleSummary{}
	// A project the principal cannot discover yields no rules, so hidden projects are not revealed.
	if projectFilter == "" || s.newReadGateForRequest(r).allowsProjectDiscover(projectFilter) {
		rules = eng.RulesForPrincipal(principal, projectFilter)
		gate := s.newReadGateForRequest(r)
		rules = sanitizeRuleProjects(rules, gate)
	}
	writeJSON(w, http.StatusOK, policyRulesResponse{
		Principal: principal,
		Rules:     rules,
		Defaults:  eng.Defaults(),
	})
}

// sanitizeRuleProjects returns rules with each Projects slice reduced to the projects the gate may
// discover. A rule whose every listed project is hidden is dropped, since an empty list would read as
// an unrestricted rule. The input slice and its Projects slices are never mutated.
func sanitizeRuleProjects(rules []policy.RuleSummary, gate *readGate) []policy.RuleSummary {
	out := make([]policy.RuleSummary, 0, len(rules))
	for _, rule := range rules {
		if len(rule.Projects) > 0 {
			visible := filterRefs(rule.Projects, gate.allowsProjectDiscover)
			if len(visible) == 0 {
				continue
			}
			rule.Projects = visible
		}
		out = append(out, rule)
	}
	return out
}

// tokenReadContext derives the principal and explicit bound projects for a verified
// bearer token (or login cookie token). A trusted X-Scope-Project may only narrow the
// token's own projects; an out-of-token scope yields a deny-all context (empty non-nil bound).
func tokenReadContext(tok config.ResolvedToken, trustedScope, caller string) (policy.Principal, []string) {
	if config.IsProxyKind(tok.Kind) {
		// A proxy token acts as the workspace named by X-Caller-Project with hub-level
		// reach; a missing or invalid identity is anonymous. A trusted X-Scope-Project
		// still confines reads, as it does for every token.
		if caller == "" {
			return policy.AnonymousPrincipal(), []string{}
		}
		p := policy.PrincipalFromProxy(tok, caller, trustedScope)
		if trustedScope != "" {
			return p, []string{trustedScope}
		}
		return p, nil
	}
	var tokBound []string
	for _, p := range tok.Projects {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" && !slices.Contains(tokBound, p) {
			tokBound = append(tokBound, p)
		}
	}
	// Binding tokens are bounded by their approved projects; Bindings flow into the principal below.
	for _, b := range tok.Bindings {
		if !slices.Contains(tokBound, b.Project) {
			tokBound = append(tokBound, b.Project)
		}
	}
	if trustedScope != "" {
		if len(tokBound) > 0 && !slices.Contains(tokBound, trustedScope) {
			return policy.AnonymousPrincipal(), []string{}
		}
		return policy.PrincipalFromToken(tok, trustedScope), []string{trustedScope}
	}
	return policy.PrincipalFromToken(tok, ""), tokBound
}

// enforceActionPolicy evaluates action on res for the authoritative principal of a binding (participant)
// token and writes a 403 when denied. Legacy tokens (no bindings) keep their existing scope checks and
// are not evaluated here. On success or denial the audit slot records the participant and deciding binding.
func (s *Server) enforceActionPolicy(w http.ResponseWriter, r *http.Request, action string, res policy.Resource) (policy.Decision, bool) {
	p := s.principalFromRequest(r)
	if len(p.Bindings) == 0 && p.Kind != policy.PrincipalParticipant && !p.Proxy {
		return policy.Decision{Allowed: true}, true
	}
	dec := s.policyEngine().Evaluate(r.Context(), policy.Request{Principal: p, Action: action, Resource: res})
	addAuditDecision(r, p.ID, dec.RelevantBinding)
	if dec.Allowed {
		return dec, true
	}
	writeActionDenied(w, p, action, res, dec)
	return dec, false
}

// writeActionDenied writes the 403 for a denied policy decision.
func writeActionDenied(w http.ResponseWriter, p policy.Principal, action string, res policy.Resource, dec policy.Decision) {
	code := "policy_denied"
	if dec.Effect == policy.EffectRequireHuman {
		code = "human_approval_required"
	}
	writeErrorHint(w, http.StatusForbidden, code,
		fmt.Sprintf("action %q on project %q denied for %s: %s", action, res.Project, p.ID, dec.Rationale),
		dec.Remedy)
}

// enforceTicketMovePolicy enforces ticket:move on both the ticket's current project and the destination
// project. Legacy tokens keep their existing scope checks. When every side is allowed, the audit slot
// records the binding of each side; when any side is denied, it records only the denying side(s) and
// writes the 403 for the first denial in source-then-destination order.
func (s *Server) enforceTicketMovePolicy(w http.ResponseWriter, r *http.Request, ticketID, dest string) bool {
	p := s.principalFromRequest(r)
	if len(p.Bindings) == 0 && p.Kind != policy.PrincipalParticipant && !p.Proxy {
		return true
	}
	type sideCheck struct {
		res policy.Resource
		dec policy.Decision
	}
	var sides []sideCheck
	if t, _, err := s.hub.GetTicket(ticketID, ""); err == nil {
		sides = append(sides, sideCheck{res: policy.Resource{Project: t.Project, TicketID: t.ID}})
	}
	sides = append(sides, sideCheck{res: policy.Resource{Project: strings.ToLower(strings.TrimSpace(dest))}})
	var firstDenied *sideCheck
	for i := range sides {
		sides[i].dec = s.policyEngine().Evaluate(r.Context(), policy.Request{Principal: p, Action: policy.ActionTicketMove, Resource: sides[i].res})
		if !sides[i].dec.Allowed && firstDenied == nil {
			firstDenied = &sides[i]
		}
	}
	if firstDenied == nil {
		for _, sc := range sides {
			addAuditDecision(r, p.ID, sc.dec.RelevantBinding)
		}
		return true
	}
	for _, sc := range sides {
		if !sc.dec.Allowed {
			addAuditDecision(r, p.ID, sc.dec.RelevantBinding)
		}
	}
	writeActionDenied(w, p, policy.ActionTicketMove, firstDenied.res, firstDenied.dec)
	return false
}

// enforceTicketPolicy resolves the ticket's project and enforces action on it. A missing ticket is not
// a policy decision: it returns true so the handler's own 404 applies.
func (s *Server) enforceTicketPolicy(w http.ResponseWriter, r *http.Request, action, ticketID string) bool {
	if s.audienceWithheldTarget(r, ticketID, "") {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return false
	}
	t, _, err := s.hub.GetTicket(ticketID, "")
	if err != nil {
		return true
	}
	_, ok := s.enforceActionPolicy(w, r, action, policy.Resource{Project: t.Project, TicketID: t.ID})
	return ok
}

// apiReadContext derives the authoritative principal and explicit bound projects for bearer-token
// API requests and host human sessions. A trusted X-Scope-Project narrows both the token's
// projects and a human session. An invalid explicit Authorization header is anonymous and never
// falls through to cookie or session authority.
func (s *Server) apiReadContext(r *http.Request) (policy.Principal, []string) {
	trustedScope := ""
	if s.opts.TrustActorHeader {
		trustedScope = strings.ToLower(strings.TrimSpace(r.Header.Get("X-Scope-Project")))
	}

	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if strings.HasPrefix(auth, "Bearer ") {
			token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
			if tok, ok := config.MatchTokenScope(token, s.tokens); ok {
				return tokenReadContext(tok, trustedScope, proxyCaller(r, tok))
			}
		}
		return policy.AnonymousPrincipal(), nil
	}

	if sess, ok := s.humanSessionFromRequest(r); ok {
		if sess.consumer != "" {
			p, bound := s.consumerReadPrincipal(sess.consumer)
			if trustedScope != "" {
				if bound != nil && !slices.Contains(bound, trustedScope) {
					return policy.AnonymousPrincipal(), []string{}
				}
				p.ScopeProject = trustedScope
				p.Projects = []string{trustedScope}
				return p, []string{trustedScope}
			}
			return p, bound
		}
		p := policy.HumanPrincipal()
		if trustedScope != "" {
			p.ScopeProject = trustedScope
			p.Projects = []string{trustedScope}
			return p, []string{trustedScope}
		}
		return p, nil
	}

	return policy.AnonymousPrincipal(), nil
}

// webReadContext derives the authoritative principal and explicit bound projects for a
// web or API read request. Branches are evaluated in strict priority order; cookie-backed
// token principals are never promoted to HumanPrincipal.
func (s *Server) webReadContext(r *http.Request) (policy.Principal, []string) {
	trustedScope := ""
	if s.opts.TrustActorHeader {
		trustedScope = strings.ToLower(strings.TrimSpace(r.Header.Get("X-Scope-Project")))
	}

	// 1. Explicit Authorization header: authoritative, never falls through.
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if strings.HasPrefix(auth, "Bearer ") {
			token := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
			if tok, ok := config.MatchTokenScope(token, s.tokens); ok {
				return tokenReadContext(tok, trustedScope, proxyCaller(r, tok))
			}
		}
		return policy.AnonymousPrincipal(), nil
	}

	// 2. Valid login cookie carrying a configured token. A stale cookie falls through.
	if c, err := r.Cookie(s.webAuthCookieName()); err == nil {
		if tok, ok := config.MatchTokenScope(strings.TrimSpace(c.Value), s.tokens); ok {
			return tokenReadContext(tok, trustedScope, proxyCaller(r, tok))
		}
	}

	// 3. Valid host human session cookie.
	if sess, ok := s.humanSessionFromRequest(r); ok {
		if sess.consumer != "" {
			p, bound := s.consumerReadPrincipal(sess.consumer)
			if trustedScope != "" {
				if bound != nil && !slices.Contains(bound, trustedScope) {
					return policy.AnonymousPrincipal(), []string{}
				}
				p.ScopeProject = trustedScope
				p.Projects = []string{trustedScope}
				return p, []string{trustedScope}
			}
			return p, bound
		}
		p := policy.HumanPrincipal()
		if trustedScope != "" {
			p.ScopeProject = trustedScope
			p.Projects = []string{trustedScope}
			return p, []string{trustedScope}
		}
		return p, nil
	}

	var cfg *config.Config
	if s.hub != nil {
		cfg = s.hub.Config()
	}

	// 4. Allowlisted Tailscale login (non-human viewer).
	if cfg != nil && cfg.WebAuth.Enabled && cfg.WebAuth.TrustTailscaleHeader {
		if login := strings.TrimSpace(r.Header.Get("Tailscale-User-Login")); login != "" && tailscaleLoginAllowed(cfg.WebAuth.TailscaleAllowedUsers, login) {
			p := policy.Principal{ID: "tailscale:" + login, Kind: policy.PrincipalHub, ScopeProject: trustedScope}
			if trustedScope != "" {
				return p, []string{trustedScope}
			}
			return p, nil
		}
	}

	// 5. Web auth disabled: trusted scope stays strictly scoped; otherwise the local host viewer.
	if !s.webAuthEnabled() {
		if trustedScope != "" {
			return policy.Principal{
				ID:           "project:" + trustedScope,
				Kind:         policy.PrincipalProject,
				Projects:     []string{trustedScope},
				ScopeProject: trustedScope,
			}, []string{trustedScope}
		}
		return policy.Principal{ID: "web:local", Kind: policy.PrincipalHub}, nil
	}

	// 6. Otherwise anonymous.
	return policy.AnonymousPrincipal(), nil
}

// tailscaleLoginAllowed matches the login case-insensitively against the allowlist; an empty
// allowlist accepts any login, mirroring isWebAuthenticated.
func tailscaleLoginAllowed(allowed []string, login string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, a := range allowed {
		if strings.EqualFold(login, strings.TrimSpace(a)) {
			return true
		}
	}
	return false
}

// readGate evaluates read and discovery access for one request. Explicit token/proxy
// narrowing (bound) is intersected with policy.Engine decisions; deny > require_human > allow.
type readGate struct {
	srv       *Server
	eng       *policy.Engine
	principal policy.Principal
	bound     []string // nil means no explicit narrowing; non-nil must contain the project
	projects  map[string]model.Project
	hubPolicy model.PolicyConfig
	loadErr   bool
	views     map[string]roadmapView             // per-slug roadmap view cache for this request
	pubState  map[string]hub.PublicRoadmapStatus // per-slug public roadmap state cache for this request
}

// publicRoadmapState returns the public roadmap state for slug, computed once per gate.
func (g *readGate) publicRoadmapState(slug string) hub.PublicRoadmapStatus {
	slug = normalizeAPISlug(slug)
	if st, ok := g.pubState[slug]; ok {
		return st
	}
	if g.pubState == nil {
		g.pubState = map[string]hub.PublicRoadmapStatus{}
	}
	st := g.srv.hub.PublicRoadmapState(slug)
	g.pubState[slug] = st
	return st
}

// setPublicRoadmapState caches slug's public roadmap state for the rest of this request.
func (g *readGate) setPublicRoadmapState(slug string, st hub.PublicRoadmapStatus) {
	if g.pubState == nil {
		g.pubState = map[string]hub.PublicRoadmapStatus{}
	}
	g.pubState[normalizeAPISlug(slug)] = st
}

// publicRoadmapWithdrawn reports whether public roadmap content of slug must be withheld from a
// non-owner. Owners always keep read access. Legacy projects that never opted in are unaffected.
func (g *readGate) publicRoadmapWithdrawn(slug string) bool {
	slug = normalizeAPISlug(slug)
	if policy.IsOwnerPrincipal(g.principal, slug) {
		return false
	}
	return g.publicRoadmapState(slug).Withdrawn
}

// roadmapView is the roadmap one caller reads for one project. kind is "source" (today's roadmap,
// unchanged) or "audience". Under an audience view, state is "served" (version is the servable
// approved version), "unavailable", or "verification_failed" (the approved hash failed verification).
type roadmapView struct {
	kind         string
	audience     string
	version      *model.AudienceVersion
	verification *model.RoadmapVerificationRecord
	state        string
}

const (
	viewSource                  = "source"
	viewAudience                = "audience"
	viewStateServed             = "served"
	viewStateUnavailable        = "unavailable"
	viewStateVerificationFailed = "verification_failed"
)

// roadmapViewFor returns the roadmap view for slug, computed once per gate and project. Owners get
// the source view, as does any caller that matches no audience. A sharing.yaml error gives every
// non-owner an unavailable audience view.
func (g *readGate) roadmapViewFor(slug string) roadmapView {
	slug = normalizeAPISlug(slug)
	if v, ok := g.views[slug]; ok {
		return v
	}
	v := g.computeRoadmapView(slug)
	if g.views == nil {
		g.views = map[string]roadmapView{}
	}
	g.views[slug] = v
	return v
}

func (g *readGate) computeRoadmapView(slug string) roadmapView {
	source := roadmapView{kind: viewSource}
	if g.srv == nil || g.srv.hub == nil || policy.IsOwnerPrincipal(g.principal, slug) {
		return source
	}
	sharing, err := g.srv.hub.ProjectSharing(slug)
	if err != nil {
		return roadmapView{kind: viewAudience, state: viewStateUnavailable}
	}
	if sharing == nil {
		return source
	}
	for _, aud := range sharing.RoadmapAudiences {
		if g.eng.PrincipalMatchesSelectors(g.principal, slug, aud.Principals) {
			if audienceNameDuplicated(sharing.RoadmapAudiences, aud.Name) {
				// Duplicate names would resolve to the same records; a matched duplicate is unavailable.
				return roadmapView{kind: viewAudience, audience: aud.Name, state: viewStateUnavailable}
			}
			return g.audienceView(slug, aud)
		}
	}
	return source
}

// audienceNameDuplicated reports whether name appears more than once among audiences.
func audienceNameDuplicated(audiences []model.RoadmapAudience, name string) bool {
	n := 0
	for _, a := range audiences {
		if a.Name == name {
			n++
		}
	}
	return n > 1
}

// anyProjectHasAudienceSharing reports whether any project in the catalog has a readable sharing
// configuration with roadmap audiences, or a sharing.yaml error that must fail closed.
func (g *readGate) anyProjectHasAudienceSharing() bool {
	if g.srv == nil || g.srv.hub == nil {
		return false
	}
	for slug := range g.projects {
		sharing, err := g.srv.hub.ProjectSharing(slug)
		if err != nil || (sharing != nil && len(sharing.RoadmapAudiences) > 0) {
			return true
		}
	}
	return false
}

// audienceView applies the servable-version rule: an approved version whose approval hash equals its
// publication hash, and no failed verification bound to that hash. Anything else is unavailable.
func (g *readGate) audienceView(slug string, aud model.RoadmapAudience) roadmapView {
	v := roadmapView{kind: viewAudience, audience: aud.Name, state: viewStateUnavailable}
	if !model.ValidAudienceName(aud.Name) {
		return v
	}
	recs, err := g.srv.hub.Store().LoadServableAudienceRecords(slug, aud.Name)
	if err != nil || recs.Approved == nil || recs.Approved.Approval == nil {
		return v
	}
	hash := recs.Approved.Publication.ContentHash
	if recs.Approved.Approval.ContentHash != hash {
		return v
	}
	if ver := recs.Verification; ver != nil && ver.ContentHash == hash {
		if ver.Status == model.VerificationFailed {
			v.state = viewStateVerificationFailed
			return v
		}
		v.verification = ver
	}
	v.state = viewStateServed
	v.version = recs.Approved
	return v
}

// anyAudienceView reports whether any project in the catalog gives this caller an audience view.
func (g *readGate) anyAudienceView() bool {
	for slug := range g.projects {
		if g.roadmapViewFor(slug).kind == viewAudience {
			return true
		}
	}
	return false
}

// mutationTicket projects a ticket a write returns. Under an audience view on its project it is
// sanitized like a read; other callers keep the response they have always had.
func (g *readGate) mutationTicket(t model.Ticket) model.Ticket {
	t = g.deriveTicket(t)
	if g.roadmapViewFor(t.Project).kind == viewAudience {
		return g.sanitizeTicket(t)
	}
	return t
}

// audienceWithheldTarget reports whether id names a roadmap key or kind: roadmap ticket that the
// caller's audience view hides. Withheld targets must look exactly like missing ones to the caller.
// hint is the project a roadmap key resolves in first, matching the write that will resolve it.
func (s *Server) audienceWithheldTarget(r *http.Request, id, hint string) bool {
	g := s.newReadGateForRequest(r)
	if hint == "" {
		// Writes resolve a bare roadmap key under the request's project scope (checkTicketInScope), so the
		// audience check must resolve it the same way or a shared key can be materialized.
		hint = s.scopeProject(r)
	}
	t, _, err := s.hub.GetTicket(id, "")
	if err == nil {
		return t.Kind == model.KindRoadmap && g.roadmapViewFor(t.Project).kind == viewAudience && !g.allowsTicket(t)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return false
	}
	project, entry, lookupErr := s.hub.Index().FindRoadmapEntry(hint, id)
	if lookupErr != nil || g.roadmapViewFor(project).kind != viewAudience {
		return false
	}
	return model.NormalizeVisibility(entry.Visibility) != model.VisibilityPublic
}

// wire returns the allowlisted view object for a roadmap read. Publication, approval and
// verification appear only for a served view.
func (v roadmapView) wire() map[string]any {
	out := map[string]any{"kind": v.kind, "state": v.state}
	if v.audience != "" {
		out["audience"] = v.audience
	}
	if v.state == viewStateServed && v.version != nil {
		pub := v.version.Publication
		out["publication"] = map[string]any{"content_hash": pub.ContentHash, "published_at": pub.PublishedAt}
		if a := v.version.Approval; a != nil {
			out["approval"] = map[string]any{"approved_at": a.ApprovedAt}
		}
		if vr := v.verification; vr != nil {
			out["verification"] = map[string]any{"status": vr.Status, "verified_at": vr.VerifiedAt}
		}
	}
	return out
}

func (s *Server) buildReadGate(p policy.Principal, bound []string) *readGate {
	var hubPolicy model.PolicyConfig
	var projects []model.Project
	loadErr := false
	if s.hub != nil {
		if cfg := s.hub.Config(); cfg != nil {
			hubPolicy = cfg.Policy
		}
		if st := s.hub.Store(); st != nil {
			ps, err := st.ListProjects()
			if err != nil {
				loadErr = true
			} else {
				// ListProjects omits the built-in inbox; include its fail-closed private metadata
				// so hub-level callers can see it and scoped callers are denied it by policy.
				projects = append(ps, model.InboxProjectMeta())
			}
		}
	}
	g := &readGate{
		srv:       s,
		eng:       policy.NewEngine(hubPolicy, projects),
		principal: p,
		bound:     bound,
		projects:  make(map[string]model.Project, len(projects)),
		hubPolicy: hubPolicy,
		loadErr:   loadErr,
	}
	for _, pr := range projects {
		g.projects[strings.ToLower(strings.TrimSpace(pr.Slug))] = pr
	}
	return g
}

// newReadGateForRequest builds a gate for bearer-token and host human-session API requests
// (the principal used by requireAuthOrHumanSession routes such as policy explain).
func (s *Server) newReadGateForRequest(r *http.Request) *readGate {
	p, bound := s.apiReadContext(r)
	return s.buildReadGate(p, bound)
}

// newWebReadGateForRequest builds a gate for web/UI requests using the authoritative webReadContext.
func (s *Server) newWebReadGateForRequest(r *http.Request) *readGate {
	p, bound := s.webReadContext(r)
	return s.buildReadGate(p, bound)
}

func (g *readGate) allowsProject(action, slug string) bool {
	return g.projectDecision(action, slug).Allowed
}

// projectDecision evaluates action on the project and returns the full decision, including the
// deciding binding for binding principals. Catalog, scope, and empty-slug failures are bare denials.
func (g *readGate) projectDecision(action, slug string) policy.Decision {
	if g.loadErr {
		// The project catalog could not be loaded: fail closed rather than evaluating against an empty catalog.
		return policy.Decision{Allowed: false, Rationale: "project catalog unavailable"}
	}
	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug == "" {
		return policy.Decision{Allowed: false, Rationale: "no project named"}
	}
	if g.bound != nil && !slices.Contains(g.bound, slug) {
		return policy.Decision{Allowed: false, Rationale: "project outside the token's bound projects"}
	}
	res := policy.Resource{Project: slug, Visibility: model.VisibilityPrivate}
	if proj, ok := g.projects[slug]; ok {
		res.TargetBoundary = proj.EffectiveBoundary()
		res.Visibility = proj.EffectiveVisibility()
	}
	return g.eng.Evaluate(context.Background(), policy.Request{
		Principal: g.principal,
		Action:    action,
		Resource:  res,
	})
}

// recordBindingAudit records the authoritative participant and deciding binding in the request audit
// slot for binding principals only. Legacy principals keep their existing audit fields.
func recordBindingAudit(r *http.Request, p policy.Principal, dec policy.Decision) {
	if len(p.Bindings) == 0 && p.Kind != policy.PrincipalParticipant {
		return
	}
	addAuditDecision(r, p.ID, dec.RelevantBinding)
}

// allowsProjectDiscover reports whether the project may be discovered (listed/named).
func (g *readGate) allowsProjectDiscover(slug string) bool {
	return g.allowsProject(policy.ActionProjectDiscover, slug)
}

// allowsProjectRead reports whether the project's contents may be read at project level.
func (g *readGate) allowsProjectRead(slug string) bool {
	return g.allowsProject(policy.ActionTicketRead, slug)
}

// hasConditionalRules reports whether per-ticket or per-document rules can change read
// access within proj, so coarse project-level pruning must not drop it.
func (g *readGate) hasConditionalRules(proj model.Project) bool {
	if proj.Docs != nil {
		if len(proj.Docs.Rules) > 0 || proj.Docs.Roadmap != "" {
			return true
		}
		if proj.Docs.EffectiveDefaultVisibility() != proj.EffectiveVisibility() {
			return true
		}
	}
	if proj.Policy != nil && anyAttributeRule(proj.Policy.Rules) {
		return true
	}
	return anyAttributeRule(g.hubPolicy.Rules)
}

// anyAttributeRule reports whether any rule constrains ticket attributes or audience beyond
// principal, action, and project.
func anyAttributeRule(rules []model.PolicyRule) bool {
	for _, r := range rules {
		if len(r.Kinds) > 0 || len(r.Provenances) > 0 || len(r.Trusts) > 0 || len(r.Authors) > 0 ||
			len(r.AudienceTags) > 0 || len(r.Visibilities) > 0 || len(r.Boundaries) > 0 {
			return true
		}
	}
	return false
}

// candidateProjects returns the coarse project set worth querying. A project is retained when
// it is discoverable, readable at project level, or has conditional per-ticket rules. ok is
// false when the project catalog could not be loaded; callers must then fail closed.
func (g *readGate) candidateProjects(requested []string) (allowed []string, hasConditional bool, ok bool) {
	if g.loadErr {
		return []string{}, false, false
	}
	// allowed is always non-nil: a nil slice passed to a *ForProjects method means unrestricted.
	allowed = []string{}
	pool := make([]string, 0, len(requested))
	if len(requested) == 0 {
		for slug := range g.projects {
			pool = append(pool, slug)
		}
		sort.Strings(pool)
	} else {
		for _, slug := range requested {
			pool = append(pool, strings.ToLower(strings.TrimSpace(slug)))
		}
	}
	for _, slug := range pool {
		proj, known := g.projects[slug]
		if !known {
			continue
		}
		if g.bound != nil && !slices.Contains(g.bound, slug) {
			continue
		}
		if !g.allowsProjectDiscover(slug) {
			continue
		}
		cond := g.hasConditionalRules(proj)
		if !(g.allowsProjectRead(slug) || cond) {
			continue
		}
		if slices.Contains(allowed, slug) {
			continue
		}
		allowed = append(allowed, slug)
		hasConditional = hasConditional || cond
	}
	return allowed, hasConditional, true
}

// ticketPolicyResource maps the ticket's policy-relevant attributes into a Resource. The
// explicit ExternalRef fallbacks match the policy explain route.
func ticketPolicyResource(t model.Ticket) policy.Resource {
	res := policy.Resource{
		Project:     t.Project,
		Kind:        t.Kind,
		TicketID:    t.ID,
		Provenance:  t.Provenance,
		Trust:       t.EffectiveTrust(),
		Sensitivity: t.EffectiveSensitivity(),
		SourceRef:   t.SourceRef,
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
	return res
}

// ticketResource populates the full policy Resource for a ticket, including the resolved
// visibility, audience tags, and target compartment.
func (g *readGate) ticketResource(t model.Ticket) policy.Resource {
	res := ticketPolicyResource(t)
	res.Visibility = model.VisibilityPrivate
	if g.srv != nil && g.srv.hub != nil {
		vis, tags := g.srv.hub.ResolveTicketVisibility(t)
		res.Visibility = vis
		res.AudienceTags = tags
	}
	if proj, ok := g.projects[strings.ToLower(strings.TrimSpace(t.Project))]; ok {
		res.TargetBoundary = proj.EffectiveBoundary()
	}
	return res
}

// allowsTicket requires project discovery and ticket:read on the fully populated Resource.
func (g *readGate) allowsTicket(t model.Ticket) bool {
	if !g.allowsProjectDiscover(t.Project) {
		return false
	}
	if t.Kind == model.KindRoadmap && g.roadmapViewFor(t.Project).kind == viewAudience {
		vis, _ := g.srv.hub.ResolveTicketVisibility(t)
		if model.NormalizeVisibility(vis) != model.VisibilityPublic {
			return false
		}
	}
	if t.Kind == model.KindRoadmap {
		vis, _ := g.srv.hub.ResolveTicketVisibility(t)
		if model.NormalizeVisibility(vis) == model.VisibilityPublic && g.publicRoadmapWithdrawn(t.Project) {
			return false
		}
	}
	return g.eng.Evaluate(context.Background(), policy.Request{
		Principal: g.principal,
		Action:    policy.ActionTicketRead,
		Resource:  g.ticketResource(t),
	}).Allowed
}

// proposalReadable reports whether a pending policy proposal may be listed to this reader.
// Project-scoped proposals follow project discovery; hub-level proposals (no project) are
// withheld from named consumers, who are not hub-level principals.
func (g *readGate) proposalReadable(project string) bool {
	if project == "" {
		return g.principal.Kind != policy.PrincipalConsumer
	}
	return g.allowsProjectDiscover(project)
}

// ticketIDReadable reports whether the ticket named by id (canonical, slugged, or moved-from alias)
// exists and passes allowsTicket on its current state. A missing or unloadable ticket is hidden.
// The reference's own prefix must also be readable, so a moved-from alias of an undiscoverable
// project stays hidden even when the ticket now lives in a readable project.
func (g *readGate) ticketIDReadable(id string) bool {
	if g == nil || g.srv == nil || g.srv.hub == nil {
		return false
	}
	_, prefix, _, perr := model.ParseTicketID(id)
	if perr != nil || !g.prefixReadable(prefix) {
		return false
	}
	t, _, err := g.srv.hub.GetTicket(id, "")
	return err == nil && g.allowsTicket(t)
}

// discoverableProjects returns the sorted, always non-nil set of projects the reader may discover,
// honoring the fail-closed catalog load and the token's bound project list.
func (g *readGate) discoverableProjects() []string {
	out := []string{}
	if g == nil || g.loadErr {
		return out
	}
	for slug := range g.projects {
		if g.bound != nil && !slices.Contains(g.bound, slug) {
			continue
		}
		if g.allowsProjectDiscover(slug) {
			out = append(out, slug)
		}
	}
	sort.Strings(out)
	return out
}

// prefixReadable resolves a ticket ID prefix to its project (matching custom id_prefix first)
// and otherwise delegates to the lowercased slug.
func (g *readGate) prefixReadable(prefix string) bool {
	p := strings.TrimSpace(prefix)
	for slug, proj := range g.projects {
		if strings.EqualFold(proj.EffectivePrefix(), p) {
			return g.allowsProjectDiscover(slug)
		}
	}
	return g.allowsProjectDiscover(strings.ToLower(p))
}

// refKind classifies a reference found on a ticket or event: a ticket ID, a project slug, or
// an actor string (which may name a project as "project:<slug>[/agent]" or a bare slug).
type refKind int

const (
	refTicket refKind = iota
	refProject
	refActor
)

// refReadable reports whether a single reference of the given kind may be shown to the gate's
// principal. Empty references carry no information and are kept.
func (g *readGate) refReadable(kind refKind, ref string) bool {
	if strings.TrimSpace(ref) == "" {
		return true
	}
	switch kind {
	case refTicket:
		return g.idReadable(ref)
	case refActor:
		return g.actorReadable(ref)
	default:
		return g.projectRefReadable(ref)
	}
}

// idReadable reports whether a ticket ID (canonical, slugged, or legacy alias) may be shown.
// An existing ticket is judged by allowsTicket on its current state, so moved-from aliases
// resolve to the ticket's present project. A dangling reference (store.ErrNotFound) falls back
// to its parsed prefix, matching custom id_prefix values first, and unknown prefixes are
// delegated to allowsProjectDiscover so hub/human-readable legacy aliases are kept while
// scoped/cross-project principals fail closed. Unparseable references are never readable.
func (g *readGate) idReadable(ref string) bool {
	canonical, prefix, _, err := model.ParseTicketID(ref)
	if err != nil {
		return false
	}
	if g.srv != nil && g.srv.hub != nil {
		t, _, gerr := g.srv.hub.GetTicket(canonical, "")
		if gerr == nil {
			return g.prefixReadable(prefix) && g.allowsTicket(t)
		}
		if !errors.Is(gerr, store.ErrNotFound) {
			return false
		}
	}
	return g.prefixReadable(prefix)
}

// projectRefReadable reports whether a project slug (or a "project:<slug>[/agent]" actor naming
// one) may be discovered by the gate's principal.
func (g *readGate) projectRefReadable(ref string) bool {
	slug := model.CanonicalProject(ref)
	if slug == "" {
		slug = strings.ToLower(strings.TrimSpace(ref))
	}
	if slug == "" {
		return false
	}
	return g.allowsProjectDiscover(slug)
}

// actorReadable reports whether an actor or watcher string may be shown. Project-scoped actors
// are judged by their project; other typed actors (for example "human:matt") are not project
// references and are kept; bare names are treated as project slugs.
func (g *readGate) actorReadable(actor string) bool {
	s := strings.TrimSpace(actor)
	if s == "" {
		return false
	}
	if model.CanonicalProject(s) != "" || !strings.Contains(s, ":") {
		return g.projectRefReadable(s)
	}
	return true
}

// filterRefs returns a new slice holding the entries of in that keep accepts; nil stays nil.
func filterRefs(in []string, keep func(string) bool) []string {
	if in == nil {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if keep(s) {
			out = append(out, s)
		}
	}
	return out
}

// filterMapKeys returns a new map holding the entries of in whose keys keep accepts; nil stays nil.
func filterMapKeys[V any](in map[string]V, keep func(string) bool) map[string]V {
	if in == nil {
		return nil
	}
	out := make(map[string]V, len(in))
	for k, v := range in {
		if keep(k) {
			out[k] = v
		}
	}
	return out
}

// requestMaintainFields are the top-level ticket PATCH keys the request:maintain fallback accepts.
var requestMaintainFields = map[string]bool{
	"title": true, "slug": true, "body": true, "status": true, "priority": true, "severity": true,
	"add_labels": true, "remove_labels": true, "add_topics": true, "remove_topics": true,
	"human_rank": true,
}

// enforceUpdateTicketPolicy enforces ticket:update for a ticket PATCH. When ticket:update is refused and
// the caller is a binding principal whose ID equals the ticket's requester, with a body made only of
// request fields, request:maintain is evaluated instead. Exactly one audit decision is recorded: the
// request:maintain decision when the fallback ran, otherwise the ticket:update decision. A missing ticket
// is not a policy decision and returns true so the handler's own 404 applies.
func (s *Server) enforceUpdateTicketPolicy(w http.ResponseWriter, r *http.Request, ticketID string, bodyKeys map[string]json.RawMessage) bool {
	if s.audienceWithheldTarget(r, ticketID, "") {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return false
	}
	t, _, err := s.hub.GetTicket(ticketID, "")
	if err != nil {
		return true
	}
	p := s.principalFromRequest(r)
	if len(p.Bindings) == 0 && p.Kind != policy.PrincipalParticipant && !p.Proxy {
		return true
	}
	eng := s.policyEngine()
	res := policy.Resource{Project: t.Project, TicketID: t.ID}
	updDec := eng.Evaluate(r.Context(), policy.Request{Principal: p, Action: policy.ActionTicketUpdate, Resource: res})
	if updDec.Allowed {
		addAuditDecision(r, p.ID, updDec.RelevantBinding)
		return true
	}
	if t.Request != nil && t.Request.Requester != "" && p.ID == t.Request.Requester && len(bodyKeys) > 0 {
		onlyRequestFields := true
		for k := range bodyKeys {
			if !requestMaintainFields[k] {
				onlyRequestFields = false
				break
			}
		}
		if onlyRequestFields {
			rres := res
			rres.Requester = t.Request.Requester
			mDec := eng.Evaluate(r.Context(), policy.Request{Principal: p, Action: policy.ActionRequestMaintain, Resource: rres})
			addAuditDecision(r, p.ID, mDec.RelevantBinding)
			if mDec.Allowed {
				return true
			}
			writeActionDenied(w, p, policy.ActionRequestMaintain, rres, mDec)
			return false
		}
	}
	addAuditDecision(r, p.ID, updDec.RelevantBinding)
	writeActionDenied(w, p, policy.ActionTicketUpdate, res, updDec)
	return false
}

// redactRequest returns a copy of t whose request block withholds a requester the gate's principal
// cannot discover. Only the request block is replaced; the input and its record are never mutated.
// deriveTicket stamps the response-time derived fields onto t once. self_filed is computed from the
// canonical ticket before any request redaction, so a withheld requester never changes it. The
// aggregate all_dependencies_fulfilled comes from the complete direct-prerequisite set in the hub,
// never from the caller's visible subset. Existing values are kept, so repeated stamping is a no-op.
func (g *readGate) deriveTicket(t model.Ticket) model.Ticket {
	if t.SelfFiledView == nil {
		v := model.SelfFiled(t)
		t.SelfFiledView = &v
	}
	if t.AllDependenciesFulfilledView == nil {
		v := g.srv.hub.AllDependenciesFulfilled(t.ID)
		t.AllDependenciesFulfilledView = &v
	}
	return t
}

// redactRequest withholds the requester the caller cannot read. It derives the self-filed and
// aggregate fields first, so they reflect canonical state rather than the redacted view.
func (g *readGate) redactRequest(t model.Ticket) model.Ticket {
	t = g.deriveTicket(t)
	if t.Request == nil {
		return t
	}
	req := *t.Request
	if !g.refReadable(refActor, req.Requester) {
		req.Requester = ""
	}
	t.Request = &req
	return t
}

// redactResponse returns a copy of c whose response block withholds a recorder the gate's principal
// cannot discover. Only the response block is replaced; the input and its record are never mutated.
func (g *readGate) redactResponse(c model.Comment) model.Comment {
	if c.Response == nil {
		return c
	}
	resp := *c.Response
	if !g.refReadable(refActor, resp.Recorder) {
		resp.Recorder = ""
	}
	c.Response = &resp
	return c
}

// redactGraphAttribution returns the attribution of one dependency link for this gate (TG-D11).
// A link without a declaration is unknown. A declaration is recorded only when its project,
// principal, and actor are all readable; otherwise the attribution is all-or-nothing withheld.
func (g *readGate) redactGraphAttribution(decl *model.DependencyDeclaration) model.GraphAttribution {
	if decl == nil {
		return model.GraphAttribution{State: model.AttributionUnknown}
	}
	if g.refReadable(refProject, decl.Project) && g.refReadable(refActor, decl.Principal) && g.refReadable(refActor, decl.Actor) {
		at := decl.DeclaredAt
		return model.GraphAttribution{
			State:      model.AttributionRecorded,
			Project:    decl.Project,
			Principal:  decl.Principal,
			Actor:      decl.Actor,
			DeclaredAt: &at,
		}
	}
	return model.GraphAttribution{State: model.AttributionWithheld}
}

// redactLifecycleSubscription returns a copy of sub whose subscriber is blanked when the gate's
// principal cannot discover it. The input is never mutated.
func (g *readGate) redactLifecycleSubscription(sub model.LifecycleSubscription) model.LifecycleSubscription {
	if !g.refReadable(refActor, sub.Subscriber) {
		sub.Subscriber = ""
	}
	return sub
}

// sanitizeTicket returns a copy of t with cross-project references the gate's principal cannot
// read removed. The input and its slices and maps are never mutated.
func (g *readGate) sanitizeTicket(t model.Ticket) model.Ticket {
	out := t
	out.Aliases = filterRefs(t.Aliases, func(s string) bool { return g.refReadable(refTicket, s) })
	out.DependsOn = filterRefs(t.DependsOn, func(s string) bool { return g.refReadable(refTicket, s) })
	if t.FollowUpOf != "" && !g.refReadable(refTicket, t.FollowUpOf) {
		out.FollowUpOf = ""
	}
	out.Targets = filterRefs(t.Targets, func(s string) bool { return g.refReadable(refProject, s) })
	out.ExcludedTargets = filterRefs(t.ExcludedTargets, func(s string) bool { return g.refReadable(refProject, s) })
	out.TargetPingedAt = filterMapKeys(t.TargetPingedAt, func(s string) bool { return g.refReadable(refProject, s) })
	out.Watchers = filterRefs(t.Watchers, func(s string) bool { return g.refReadable(refActor, s) })
	g.sanitizeWatcherRules(&out, t)
	out.AckedBy = filterMapKeys(t.AckedBy, func(s string) bool { return g.refReadable(refActor, s) })
	if t.Context != nil {
		out.Context = make(map[string]string, len(t.Context))
		for k, v := range t.Context {
			out.Context[k] = v
		}
		if ref, ok := out.Context["survey"]; ok && !g.refReadable(refTicket, ref) {
			delete(out.Context, "survey")
		}
		if g.roadmapViewFor(t.Project).kind == viewAudience {
			g.projectRoadmapContext(t.Project, out.Context)
		}
	}
	return g.redactRequest(out)
}

// projectRoadmapContext trims roadmap rebind context under an audience view: originating ticket IDs
// the caller cannot read are dropped, and a suspected new key that is not a public entry removes both
// the key and the rebind flag. ctx is the caller's private copy.
func (g *readGate) projectRoadmapContext(project string, ctx map[string]string) {
	if raw, ok := ctx["originating_tickets"]; ok {
		var kept []string
		for _, id := range strings.Split(raw, ",") {
			if id = strings.TrimSpace(id); id != "" && g.ticketIDReadable(id) {
				kept = append(kept, id)
			}
		}
		if len(kept) == 0 {
			delete(ctx, "originating_tickets")
		} else {
			ctx["originating_tickets"] = strings.Join(kept, ",")
		}
	}
	if key, ok := ctx["suspected_new_key"]; ok {
		entry, err := g.srv.hub.Index().GetRoadmapEntry(project, key)
		if err != nil || model.NormalizeVisibility(entry.Visibility) != model.VisibilityPublic {
			delete(ctx, "suspected_new_key")
			delete(ctx, "needs_rebind")
		}
	}
}

// sanitizeComment returns a copy of c whose structured Author and To references the gate's principal
// cannot read are blanked or removed, so hidden project names are not disclosed on readable tickets.
// The input and its slices are never mutated.
func (g *readGate) sanitizeComment(c model.Comment) model.Comment {
	out := c
	if !g.refReadable(refActor, c.Author) {
		out.Author = ""
	}
	out.To = filterRefs(c.To, func(s string) bool { return g.refReadable(refActor, s) })
	return g.redactResponse(out)
}

// eventPayloadRefs maps payload keys that carry references to the kind of reference they hold.
var eventPayloadRefs = map[string]refKind{
	"ticket_id":             refTicket,
	"from_id":               refTicket,
	"old_id":                refTicket,
	"blocker_id":            refTicket,
	"blocker_display_id":    refTicket,
	"depends_on":            refTicket,
	"lifecycle_subscribers": refProject,
	index.DutyProjectsKey:   refProject,
	"targets":               refProject,
	"from_project":          refProject,
	"old_project":           refProject,
	"watchers":              refActor,
	"acked_by":              refActor,
}

// eventPayloadRefKind resolves the reference kind for a payload key on ev. Some keys are only
// references on specific event types: comment.created "to" holds recipient actors (a scalar status
// "to" on ticket.status_changed is not a reference), and ticket.moved carries the destination ticket
// and project in "to_id" and "to_project".
func eventPayloadRefKind(ev model.Event, key string) (refKind, bool) {
	switch key {
	case "to":
		if ev.Type == "comment.created" {
			return refActor, true
		}
		return 0, false
	case "parent_author":
		return refActor, true
	case "to_id":
		if ev.Type == "ticket.moved" {
			return refTicket, true
		}
		return 0, false
	case "to_project":
		if ev.Type == "ticket.moved" {
			return refProject, true
		}
		return 0, false
	}
	kind, ok := eventPayloadRefs[key]
	return kind, ok
}

// eventReadable reports whether gate may receive ev. A ticket event requires allowsTicket on the
// ticket's current state. Project-level events, and ticket events whose ticket no longer loads, require
// discover and read on the event's project. Events with no project are delivered only to unnarrowed callers.
func (s *Server) eventReadable(g *readGate, ev model.Event) bool {
	if g.loadErr {
		return false
	}
	// Fail closed before any early return: the triggering blocker must be present and readable.
	if isDependencyFulfillmentEvent(ev.Type) {
		blockerID, _ := ev.Payload["blocker_id"].(string)
		blockerID = strings.TrimSpace(blockerID)
		displayID, _ := ev.Payload["blocker_display_id"].(string)
		blockerStatus, _ := ev.Payload["blocker_status"].(string)
		if blockerID == "" || strings.TrimSpace(displayID) == "" || strings.TrimSpace(blockerStatus) == "" || !g.idReadable(blockerID) {
			return false
		}
	}
	if ev.Type == model.AttentionDeferralExpiredEventType {
		forProj, _ := ev.Payload["for_project"].(string)
		forProj = strings.ToLower(strings.TrimSpace(forProj))
		if forProj == "" || !g.allowsProjectDiscover(forProj) {
			return false
		}
	}
	if ev.Project == "" && ev.TicketID == "" {
		return g.bound == nil
	}
	if ev.Project != "" && g.roadmapViewFor(ev.Project).kind == viewAudience && roadmapBearingEvent(ev) && !s.roadmapEventPublic(g, ev) {
		return false
	}
	if ev.Project != "" && roadmapBearingEvent(ev) && g.publicRoadmapWithdrawn(ev.Project) && !s.roadmapEventNonPublic(g, ev) {
		return false
	}
	if ev.TicketID != "" {
		if t, _, err := s.hub.GetTicket(ev.TicketID, ""); err == nil {
			return g.allowsTicket(t)
		}
	}
	return g.allowsProjectDiscover(ev.Project) && g.allowsProjectRead(ev.Project)
}

// roadmapBearingEvent reports whether ev carries roadmap data: a roadmap ticket, a roadmap.* type, or a source ref.
func roadmapBearingEvent(ev model.Event) bool {
	return ev.Kind == model.KindRoadmap || strings.HasPrefix(ev.Type, "roadmap.") || ev.SourceRef != ""
}

// roadmapEventNonPublic reports whether a roadmap-bearing event of a withdrawn project may still reach
// a non-owner. Only events whose ticket is readable and whose every carried key resolves to a
// readable non-public entry qualify; public and vanished roadmap events are withheld.
func (s *Server) roadmapEventNonPublic(g *readGate, ev model.Event) bool {
	if ev.TicketID == "" {
		return false
	}
	t, _, err := s.hub.GetTicket(ev.TicketID, "")
	if err != nil || !g.allowsTicket(t) {
		return false
	}
	var keys []string
	if ev.SourceRef != "" {
		keys = append(keys, ev.SourceRef)
	}
	for _, k := range []string{"source_ref", "old_key", "new_key", "suspected_new_key"} {
		v, ok := ev.Payload[k]
		if !ok {
			continue
		}
		str, isStr := v.(string)
		if !isStr || strings.TrimSpace(str) == "" {
			return false
		}
		keys = append(keys, str)
	}
	for _, key := range keys {
		entry, err := s.hub.Index().GetRoadmapEntry(ev.Project, key)
		if err != nil || model.NormalizeVisibility(entry.Visibility) == model.VisibilityPublic {
			return false
		}
		if !g.itemAllowed(policy.ActionRoadmapRead, ev.Project, entry.Visibility, entry.AudienceTags) {
			return false
		}
	}
	return true
}

// roadmapEventPublic reports whether a roadmap-bearing event may reach an audience caller: its ticket
// loads and is allowed, and every carried key resolves to a public roadmap entry.
func (s *Server) roadmapEventPublic(g *readGate, ev model.Event) bool {
	if ev.TicketID == "" {
		return false
	}
	t, _, err := s.hub.GetTicket(ev.TicketID, "")
	if err != nil || !g.allowsTicket(t) {
		return false
	}
	var keys []string
	if ev.SourceRef != "" {
		keys = append(keys, ev.SourceRef)
	}
	for _, k := range []string{"source_ref", "old_key", "new_key", "suspected_new_key"} {
		v, ok := ev.Payload[k]
		if !ok {
			continue
		}
		// A present key must carry a non-empty string that resolves to a public entry.
		str, isStr := v.(string)
		if !isStr || strings.TrimSpace(str) == "" {
			return false
		}
		keys = append(keys, str)
	}
	for _, key := range keys {
		entry, err := s.hub.Index().GetRoadmapEntry(ev.Project, key)
		if err != nil || model.NormalizeVisibility(entry.Visibility) != model.VisibilityPublic {
			return false
		}
	}
	return true
}

// sanitizeEvent returns a copy of ev whose Targets, Watchers, and reference-bearing Payload values
// the gate's principal cannot read are removed. Payload values may be strings, []string, or the
// []any and map[string]any forms produced by JSON replay. The input is never mutated.
func (g *readGate) sanitizeEvent(ev model.Event) model.Event {
	out := ev
	out.Watchers = filterRefs(ev.Watchers, func(s string) bool { return g.refReadable(refActor, s) })
	out.Targets = filterRefs(ev.Targets, func(s string) bool { return g.refReadable(refProject, s) })
	if ev.Payload != nil {
		out.Payload = make(map[string]any, len(ev.Payload))
		for k, v := range ev.Payload {
			kind, isRef := eventPayloadRefKind(ev, k)
			if !isRef {
				out.Payload[k] = v
				continue
			}
			if nv, keep := g.sanitizePayloadRef(kind, v); keep {
				out.Payload[k] = nv
			}
		}
	}
	if isDependencyFulfillmentEvent(ev.Type) {
		g.projectDependencyEvent(&out)
	}
	return out
}

// isDependencyFulfillmentEvent reports whether t is one of the ticket.dependency_* blocker events.
func isDependencyFulfillmentEvent(t string) bool {
	switch t {
	case "ticket.dependency_resolved", "ticket.all_dependencies_resolved", "ticket.dependency_declined", "ticket.dependency_unfulfilled":
		return true
	}
	return false
}

// nonNilStringList returns the entries of an unfulfilled_blockers payload value and whether the
// value is a present, non-nil slice (an explicit [] counts; absent or nil does not).
func nonNilStringList(v any) ([]string, bool) {
	switch x := v.(type) {
	case []string:
		if x == nil {
			return nil, false
		}
		return x, true
	case []any:
		if x == nil {
			return nil, false
		}
		out := make([]string, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out, true
	}
	return nil, false
}

// projectDependencyEvent rewrites a dependency event over the gate's view of its blockers. It
// operates on out, which must already be a copy. unfulfilled_blockers is never exposed.
func (g *readGate) projectDependencyEvent(out *model.Event) {
	if out.Payload == nil {
		out.Payload = map[string]any{}
	}
	snapshot, ok := nonNilStringList(out.Payload["unfulfilled_blockers"])
	delete(out.Payload, "unfulfilled_blockers")
	switch out.Type {
	case "ticket.dependency_resolved", "ticket.all_dependencies_resolved":
		if ok {
			visible := 0
			for _, id := range snapshot {
				// A blank entry is not provably readable, so it stays unresolved (fail closed).
				if strings.TrimSpace(id) == "" || g.refReadable(refTicket, id) {
					visible++
				}
			}
			allResolved := visible == 0
			out.Type = "ticket.dependency_resolved"
			if allResolved {
				out.Type = "ticket.all_dependencies_resolved"
			}
			out.Payload["all_resolved"] = allResolved
		} else {
			out.Type = "ticket.dependency_resolved"
			delete(out.Payload, "all_resolved")
			out.Payload["snapshot_unavailable"] = true
		}
	}
	out.Payload["scope"] = "visible_only"
}

// sanitizePayloadRef returns a sanitized copy of one reference-bearing payload value and whether
// the value should be kept at all (a scalar that is unreadable is dropped entirely).
func (g *readGate) sanitizePayloadRef(kind refKind, v any) (any, bool) {
	keep := func(s string) bool { return g.refReadable(kind, s) }
	switch x := v.(type) {
	case string:
		return x, keep(x)
	case []string:
		return filterRefs(x, keep), true
	case []any:
		out := make([]any, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok && !keep(s) {
				continue
			}
			out = append(out, e)
		}
		return out, true
	case map[string]any:
		return filterMapKeys(x, keep), true
	case map[string]string:
		return filterMapKeys(x, keep), true
	default:
		return v, true
	}
}

type defectVerificationReq struct {
	ExpectedBehavior string `json:"expected_behavior"`
	Reproduction     string `json:"reproduction"`
}

// handleRecordDefectVerification serves POST /v1/tickets/{id}/defect-verification.
func (s *Server) handleRecordDefectVerification(w http.ResponseWriter, r *http.Request) {
	var req defectVerificationReq
	// Each decoded field is capped at model.MaxBodyBytes by the hub. A JSON string byte may be
	// written as a six-byte \u00XX escape, so two maximal fields need up to 12*MaxBodyBytes raw
	// bytes plus object overhead. The raw cap allows every valid encoding of in-limit fields.
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12*model.MaxBodyBytes+4*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	id := r.PathValue("id")
	if !s.defectVerificationTicketAllowed(w, r, id) {
		return
	}
	rec, err := s.hub.RecordDefectVerification(id, s.principalFromRequest(r), req.ExpectedBehavior, req.Reproduction)
	if !s.writeDefectVerificationErr(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"defect_verification": rec})
}

// handleClearDefectVerification serves DELETE /v1/tickets/{id}/defect-verification.
func (s *Server) handleClearDefectVerification(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.defectVerificationTicketAllowed(w, r, id) {
		return
	}
	if !s.writeDefectVerificationErr(w, s.hub.ClearDefectVerification(id, s.principalFromRequest(r))) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// writeDefectVerificationErr maps hub refusals to the documented codes and reports whether to continue.
func (s *Server) writeDefectVerificationErr(w http.ResponseWriter, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, hub.ErrVerificationNotIndependent):
		writeError(w, http.StatusConflict, "verification_not_independent", err.Error())
	case errors.Is(err, hub.ErrDefectVerifierForbidden):
		writeErrorHint(w, http.StatusForbidden, "policy_denied", err.Error(), "use a token declared with defect_verifier: true in config.yaml")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", err.Error())
	default:
		writeError(w, http.StatusBadRequest, "defect_verification_failed", err.Error())
	}
	return false
}

// defectVerificationTicketAllowed applies token and trusted-scope isolation, then gate:triage.
// A ticket outside the caller's scope reads as not found.
func (s *Server) defectVerificationTicketAllowed(w http.ResponseWriter, r *http.Request, id string) bool {
	scope, ok := s.checkTicketInScope(w, r, id)
	if !ok {
		return false
	}
	t, _, err := s.hub.GetTicket(id, "")
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return false
	}
	if scope != "" && t.Project != scope {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return false
	}
	return s.enforceTicketPolicy(w, r, policy.ActionGateTriage, id)
}

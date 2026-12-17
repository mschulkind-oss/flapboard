package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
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

	gate := s.newReadGateForRequest(r)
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
		t, _, err := s.hub.GetTicket(ticketID, "")
		if errors.Is(err, store.ErrNotFound) || (err == nil && !gate.allowsTicket(t)) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ticket %q not found", ticketID))
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "get_failed", err.Error())
			return
		}
		tr := gate.ticketResource(t)
		res.TicketID = tr.TicketID
		res.Project = firstNonEmpty(res.Project, tr.Project)
		res.Kind = firstNonEmpty(res.Kind, tr.Kind)
		res.Provenance = firstNonEmpty(res.Provenance, tr.Provenance)
		res.Trust = firstNonEmpty(res.Trust, tr.Trust)
		res.Sensitivity = firstNonEmpty(res.Sensitivity, tr.Sensitivity)
		res.SourceRef = firstNonEmpty(res.SourceRef, tr.SourceRef)
		res.TargetBoundary = tr.TargetBoundary
		res.Visibility = tr.Visibility
		res.AudienceTags = tr.AudienceTags
	}

	// Explicit query overrides take precedence over ticket-derived values.
	if v := strings.TrimSpace(q.Get("visibility")); v != "" {
		res.Visibility = v
	}
	if v := firstNonEmpty(strings.TrimSpace(q.Get("boundary")), strings.TrimSpace(q.Get("target_boundary"))); v != "" {
		res.TargetBoundary = v
	}
	if raw := firstNonEmpty(strings.TrimSpace(q.Get("audience_tags")), strings.TrimSpace(q.Get("audience"))); raw != "" {
		res.AudienceTags = parseAudienceTags(raw)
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
	rules := eng.RulesForPrincipal(principal, projectFilter)
	writeJSON(w, http.StatusOK, policyRulesResponse{
		Principal: principal,
		Rules:     rules,
		Defaults:  eng.Defaults(),
	})
}

// tokenReadContext derives the principal and explicit bound projects for a verified
// bearer token (or login cookie token). A trusted X-Scope-Project may only narrow the
// token's own projects; an out-of-token scope yields a deny-all context (empty non-nil bound).
func tokenReadContext(tok config.ResolvedToken, trustedScope string) (policy.Principal, []string) {
	var tokBound []string
	for _, p := range tok.Projects {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" && !slices.Contains(tokBound, p) {
			tokBound = append(tokBound, p)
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
				return tokenReadContext(tok, trustedScope)
			}
		}
		return policy.AnonymousPrincipal(), nil
	}

	// 2. Valid login cookie carrying a configured token. A stale cookie falls through.
	if c, err := r.Cookie(s.webAuthCookieName()); err == nil {
		if tok, ok := config.MatchTokenScope(strings.TrimSpace(c.Value), s.tokens); ok {
			return tokenReadContext(tok, trustedScope)
		}
	}

	// 3. Valid host human session cookie.
	if s.hasValidHumanSession(r) {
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
				projects = ps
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
	return s.buildReadGate(s.principalFromRequest(r), s.boundProjects(r))
}

// newWebReadGateForRequest builds a gate for web/UI requests using the authoritative webReadContext.
func (s *Server) newWebReadGateForRequest(r *http.Request) *readGate {
	p, bound := s.webReadContext(r)
	return s.buildReadGate(p, bound)
}

func (g *readGate) allowsProject(action, slug string) bool {
	slug = strings.ToLower(strings.TrimSpace(slug))
	if slug == "" {
		return false
	}
	if g.bound != nil && !slices.Contains(g.bound, slug) {
		return false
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
	}).Allowed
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
		return nil, false, false
	}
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
		cond := g.hasConditionalRules(proj)
		if !(g.allowsProjectDiscover(slug) || g.allowsProjectRead(slug) || cond) {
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
	return g.eng.Evaluate(context.Background(), policy.Request{
		Principal: g.principal,
		Action:    policy.ActionTicketRead,
		Resource:  g.ticketResource(t),
	}).Allowed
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

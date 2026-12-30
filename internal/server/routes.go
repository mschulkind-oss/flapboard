package server

import (
	"net/http"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

// routeSpec declares one HTTP route. Every route in the server is registered through
// Server.register; TestRouteRegistryOnlyViaRegister rejects any other mux.Handle call.
//
//   - Tier names the auth gate: "public", "bearer", "bearer-or-human", "bearer-or-web",
//     "admin", "human-gated", "web", "web-session", "web-human-gated", "ui-view", "ui-mutation".
//   - HumanGate marks a browser write that requires the admin human session and the
//     same-origin CSRF guard (requireHumanApproval).
//   - Scope is "scoped" when the handler honours bearer/X-Scope-Project bindings,
//     "unscoped" for admin-only routes, and "none" for routes with no project scope.
//   - Action is an optional policy action label; handlers still call enforceActionPolicy.
type routeSpec struct {
	Pattern   string
	Handler   http.Handler
	Tier      string
	Scope     string
	HumanGate bool
	Action    string
}

// routePolicyAction makes the policy surface of the registry explicit without requiring the
// registrar to guess from a handler function. Routes with no project policy action leave it empty.
func routePolicyAction(pattern string) string {
	method, path, _ := strings.Cut(pattern, " ")
	switch {
	case path == "/ui/github/enable" || path == "/v1/ui/github/enable":
		return policy.ActionGitHubEnable
	case strings.HasSuffix(path, "/feedback"):
		return policy.ActionGitHubUpstream
	case strings.HasSuffix(path, "/repo"):
		return policy.ActionTicketUpdate
	case strings.HasSuffix(path, "/proposals/{pid}/approve"), strings.HasSuffix(path, "/proposals/{pid}/reject"):
		return policy.ActionPolicyApprove
	case strings.Contains(path, "/outbox/bridge/"):
		return policy.ActionBridgeSync
	case strings.Contains(path, "/pr-actions/"):
		return policy.ActionGatePRReview
	case strings.Contains(path, "/outbox/tickets/") && strings.Contains(path, "/build"):
		return policy.ActionGateBuild
	case strings.Contains(path, "/outbox/tickets/"):
		return policy.ActionGateAdmit
	case strings.Contains(path, "/outbox/") && (strings.HasSuffix(path, "/approve") || strings.HasSuffix(path, "/reject")):
		return policy.ActionGateReply
	case path == "/v1/projects/{slug}/roadmap/materialize":
		return policy.ActionTicketFile
	case strings.Contains(path, "/v1/projects/{slug}/roadmap") && method != http.MethodGet && path != "/v1/projects/{slug}/roadmap/materialize":
		return policy.ActionRoadmapSync
	case path == "/v1/projects/{slug}/docs/sync":
		return policy.ActionDocSync
	case path == "/v1/tickets/{id}/move":
		return policy.ActionTicketMove
	case strings.Contains(path, "/roadmap/") && strings.Contains(path, "/versions/") && (strings.HasSuffix(path, "/approve") || strings.HasSuffix(path, "/refresh")):
		return policy.ActionRoadmapSync
	case path == "/v1/bridges/{name}/sync", path == "/v1/bridges/{name}/export":
		return policy.ActionBridgeSync
	case path == "/v1/policy/proposals":
		return policy.ActionPolicyPropose
	case path == "/v1/projects" && method == http.MethodPost:
		return policy.ActionTicketUpdate
	case strings.Contains(path, "/trust"):
		return policy.ActionTrustChange
	case strings.Contains(path, "/subscriptions") && method != http.MethodGet:
		return policy.ActionTicketSubscribe
	case strings.HasSuffix(path, "/comments"):
		return policy.ActionTicketComment
	case strings.HasSuffix(path, "/responses"):
		return policy.ActionGateReply
	case path == "/v1/tickets" && method == http.MethodPost:
		return policy.ActionTicketFile
	case path == "/v1/requests" && method == http.MethodPost:
		return policy.ActionTicketFile
	case path == "/v1/admin/reindex", !strings.HasPrefix(path, "/v1/"), path == "/v1/health", path == "/v1/auth/human-code":
		return ""
	case method == http.MethodGet || method == http.MethodHead:
		if strings.Contains(path, "/docs") {
			return policy.ActionDocRead
		}
		if strings.Contains(path, "/roadmap") {
			return policy.ActionRoadmapRead
		}
		if strings.Contains(path, "/projects") {
			return policy.ActionProjectDiscover
		}
		return policy.ActionTicketRead
	default:
		return policy.ActionTicketUpdate
	}
}

// register is the only place that calls mux.Handle. It records the spec so route-level
// tests can iterate the declared surface.
func (s *Server) register(spec routeSpec) {
	s.routes = append(s.routes, spec)
	s.mux.Handle(spec.Pattern, spec.Handler)
}

// allSessionCookieNames lists every browser session cookie a logout must clear.
func (s *Server) allSessionCookieNames() []string {
	return []string{s.webAuthCookieName(), humanSessionCookieName}
}

// requireAdmin admits only a valid, unscoped hub bearer token. A missing or invalid bearer is 401;
// any scoped, binding, proxy, bridge, poller, or jail token is 403.
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		token := ""
		if strings.HasPrefix(auth, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
		tok, ok := config.MatchTokenScope(token, s.tokens)
		if !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "missing or invalid bearer token")
			return
		}
		p := s.principalFromRequest(r)
		unscoped := p.Kind == policy.PrincipalHub && !p.BindingEnforced && len(p.Projects) == 0 &&
			p.ScopeProject == "" && len(s.boundProjects(r)) == 0 && s.scopeProject(r) == ""
		if tok.Kind != "" || len(tok.Projects) > 0 || len(tok.Bindings) > 0 || !unscoped {
			writeError(w, http.StatusForbidden, "admin_required", "this route requires an unscoped admin token")
			return
		}
		s.requireAuth(next).ServeHTTP(w, r)
	})
}

// Package server implements the flapboard HTTP/SSE API server and embedded Web UI routes.
// Architecture and invariants: docs/reference/happy-path-onboarding-and-goldfish/README.md
package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/buildinfo"
	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
	githubsync "github.com/mschulkind-oss/flapboard/internal/sync/github"
	"github.com/mschulkind-oss/flapboard/internal/web"
	embedweb "github.com/mschulkind-oss/flapboard/web"
)

// Options configures the HTTP + SSE server and embedded read-only Web UI.
type Options struct {
	// CanonicalLocalhost redirects browser page loads that arrive on a loopback
	// IP literal (127.0.0.1, [::1]) to localhost, so the human-login cookie
	// (kept per host name) matches whichever address was typed.
	CanonicalLocalhost bool
	TrustActorHeader   bool
	DevMode            bool
	DevWebDir          string
	DisableWebUI       bool
	ReadOnly           bool
	ConfigPath         string
	HumanToken         string
	GitHubRunner       githubsync.Runner
	LinkConfig         web.LinkConfig
	HeartbeatInterval  time.Duration
	// Deprecated: unused since the dev asset watcher was retired; kept for backwards compatibility.
	DevPollInterval time.Duration
	Logger          *slog.Logger
	Verbose         bool
	// WebDist is the SPA bundle root (index.html and assets/). Nil uses the embedded bundle.
	WebDist fs.FS
}

// Server exposes the flapboard HTTP/SSE API and embedded read-only Web UI.
type Server struct {
	hub           *hub.Hub
	prFetcher     hub.PRFetcher
	opts          Options
	ghProbe       ghProbeCache
	tokens        []config.ResolvedToken
	tokenValues   []string
	hostAllowlist *config.HostAllowlist
	web           *web.Renderer
	webDist       fs.FS
	webCSP        string
	mux           *http.ServeMux
	routes        []routeSpec
	logger        *slog.Logger
	slowThreshold time.Duration
	bootID        string
	humanToken    string
	humanCodesMu  sync.Mutex
	humanCodes    map[string]time.Time
	// humanCodeConsumers maps a minted consumer link code to its principal name.
	humanCodeConsumers map[string]string
	humanClock         func() time.Time
	// projectedSeqMu serializes per-caller D10 projected event sequence state (projected_seq.go).
	projectedSeqMu sync.Mutex
	projBootID     string
	projectedSeq   map[string]*projectedSeqState
	// sseAfterSubscribe is a test seam: when set, handleEvents calls it between Subscribe and the
	// post-Subscribe replay gate so tests can change the catalog in that window. Nil in production.
	sseAfterSubscribe func()
	// sseBeforeReplayEvent is a test seam: when set, handleEvents calls it with the index of each
	// replayed event before that event's read gate is rebuilt.
	sseBeforeReplayEvent func(i int)
	// roadmapMaterializeHook is a test seam: when set, handleMaterializeRoadmap calls it after authorizing
	// the entry and before materialization, so tests can interleave a sync or opt-out. Nil in production.
	roadmapMaterializeHook func()
	// sseBeforeLiveGate is a test seam: called for each live event before its gate is rebuilt.
	sseBeforeLiveGate func()
}

// New constructs a Server bound to h.
func New(h *hub.Hub, opts Options) (*Server, error) {
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = 20 * time.Second
	}
	tokens, err := h.Config().ResolveTokenScopes()
	if err != nil {
		return nil, err
	}
	tokenValues := make([]string, 0, len(tokens))
	for _, t := range tokens {
		tokenValues = append(tokenValues, t.Value)
	}
	humanToken, err := initHumanToken(opts)
	if err != nil {
		return nil, err
	}

	allowedImgHosts := h.Config().WebImages.EffectiveAllowedHosts()
	webDist := opts.WebDist
	if webDist == nil {
		webDist = embedweb.Dist()
	}
	s := &Server{
		hub:           h,
		opts:          opts,
		tokens:        tokens,
		tokenValues:   tokenValues,
		hostAllowlist: h.Config().BuildHostAllowlist(),
		web:           web.NewRenderer(opts.DevMode, opts.DevWebDir, web.WithLinkConfig(opts.LinkConfig), web.WithReadOnly(opts.ReadOnly), web.WithAllowedImageHosts(allowedImgHosts)),
		webDist:       webDist,
		webCSP:        buildWebCSP(allowedImgHosts),
		mux:           http.NewServeMux(),
		logger:        opts.Logger,
		slowThreshold: 50 * time.Millisecond,
		bootID:        fmt.Sprintf("%d", time.Now().UnixNano()),
		humanToken:    humanToken,
		humanCodes:    make(map[string]time.Time),
	}
	s.registerRoutes()
	return s, nil
}

// Close releases the Server. It owns no background goroutines, so it has nothing to stop.
func (s *Server) Close() error {
	return nil
}

// Handler returns the root http.Handler (wrapped with Host allowlist, read-only guard, and structured logging when configured).
func (s *Server) Handler() http.Handler {
	var h http.Handler = s.mux
	if s.opts.ReadOnly {
		h = s.readOnlyMiddleware(h)
	}
	if s.opts.CanonicalLocalhost {
		h = s.loopbackCanonicalMiddleware(h)
	}
	h = s.hostAllowlistMiddleware(h)
	if s.logger != nil {
		h = s.loggingMiddleware(h)
	}
	return h
}

func (s *Server) hostAllowlistMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.hostAllowlist.IsAllowed(r.Host) {
			writeError(w, http.StatusForbidden, "forbidden_host", "host header not allowed")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) readOnlyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if s.webAuthEnabled() && r.Method == http.MethodPost && (r.URL.Path == "/login" || r.URL.Path == "/logout") {
				next.ServeHTTP(w, r)
				return
			}
			writeErrorHint(w, http.StatusForbidden, "read_only", "server is running in read-only mode", "restart the hub without --read-only (host admin: flapboard serve), or ask the hub owner to lift read-only mode")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusResponseWriter struct {
	http.ResponseWriter
	status  int
	errBody bytes.Buffer
}

func (w *statusResponseWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusResponseWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.status >= 400 && w.errBody.Len() < 1024 {
		rem := 1024 - w.errBody.Len()
		if len(b) > rem {
			w.errBody.Write(b[:rem])
		} else {
			w.errBody.Write(b)
		}
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusResponseWriter{ResponseWriter: w}
		slot := &auditSlot{}
		r = r.WithContext(context.WithValue(r.Context(), auditSlotKey{}, slot))
		next.ServeHTTP(sw, r)

		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		attrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", status,
			"duration_ms", time.Since(start).Milliseconds(),
		}
		if actor := strings.TrimSpace(r.Header.Get("X-Actor")); actor != "" {
			attrs = append(attrs, "actor", actor)
		}
		if slot.participant != "" {
			attrs = append(attrs, "participant", slot.participant)
		}
		// A single deciding binding keeps the existing "binding" attribute. Several bindings are listed
		// in sorted order under "bindings" and never collapsed to one first or last project's binding.
		if keys := slot.bindingKeys(); len(keys) == 1 {
			attrs = append(attrs, "binding", keys[0])
		} else if len(keys) > 1 {
			attrs = append(attrs, "bindings", strings.Join(keys, ","))
		}
		if s.opts.Verbose || status >= 400 {
			if r.URL.RawQuery != "" {
				attrs = append(attrs, "query", r.URL.RawQuery)
			}
			attrs = append(attrs, "remote", r.RemoteAddr)
			if scope := strings.TrimSpace(r.Header.Get("X-Scope-Project")); scope != "" {
				attrs = append(attrs, "scope", scope)
			}
			if body := strings.TrimSpace(sw.errBody.String()); body != "" {
				attrs = append(attrs, "error_body", body)
			}
		}

		switch {
		case status >= 500:
			s.logger.Error("http request", attrs...)
		case status >= 400:
			s.logger.Warn("http request", attrs...)
		default:
			s.logger.Info("http request", attrs...)
		}
	})
}

func (s *Server) registerRoutes() {
	// Health is unauthenticated for liveness probes.
	s.register(routeSpec{Pattern: "GET /v1/health", Action: routePolicyAction("GET /v1/health"), Handler: http.HandlerFunc(s.handleHealth), Tier: "public", Scope: "none", HumanGate: false})

	// Authenticated API routes.
	s.register(routeSpec{Pattern: "GET /v1/projects", Action: routePolicyAction("GET /v1/projects"), Handler: s.requireAuth(http.HandlerFunc(s.handleListProjects)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/projects", Action: routePolicyAction("POST /v1/projects"), Handler: s.requireAuth(http.HandlerFunc(s.handleAdoptProject)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "PATCH /v1/projects/{slug}", Action: routePolicyAction("PATCH /v1/projects/{slug}"), Handler: s.requireAuth(http.HandlerFunc(s.handleUpdateProject)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets", Action: routePolicyAction("POST /v1/tickets"), Handler: s.requireAuth(http.HandlerFunc(s.handleCreateTicket)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/branch-events", Action: routePolicyAction("POST /v1/branch-events"), Handler: s.requireAuth(http.HandlerFunc(s.handleBranchEvent)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/release-events", Action: routePolicyAction("POST /v1/release-events"), Handler: s.requireAuth(http.HandlerFunc(s.handleReleaseEvent)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/tickets", Action: routePolicyAction("GET /v1/tickets"), Handler: s.requireAuth(http.HandlerFunc(s.handleListTickets)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/tickets/{id}", Action: routePolicyAction("GET /v1/tickets/{id}"), Handler: s.requireAuth(http.HandlerFunc(s.handleGetTicket)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/tickets/{id}/graph", Action: routePolicyAction("GET /v1/tickets/{id}/graph"), Handler: s.requireAuth(http.HandlerFunc(s.handleGetTicketGraph)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/tickets/{id}/subscriptions", Action: routePolicyAction("GET /v1/tickets/{id}/subscriptions"), Handler: s.requireAuth(http.HandlerFunc(s.handleListSubscriptions)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "PUT /v1/tickets/{id}/subscriptions", Action: routePolicyAction("PUT /v1/tickets/{id}/subscriptions"), Handler: s.requireAuth(http.HandlerFunc(s.handlePutSubscription)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "DELETE /v1/tickets/{id}/subscriptions", Action: routePolicyAction("DELETE /v1/tickets/{id}/subscriptions"), Handler: s.requireAuth(http.HandlerFunc(s.handleDeleteSubscription)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "PATCH /v1/tickets/{id}", Action: routePolicyAction("PATCH /v1/tickets/{id}"), Handler: s.requireBearerOrAdminHumanSession(http.HandlerFunc(s.handleUpdateTicket)), Tier: "requireBearerOrAdminHumanSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/watchers", Action: routePolicyAction("POST /v1/tickets/{id}/watchers"), Handler: s.requireAuth(http.HandlerFunc(s.handleAddWatchers)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "DELETE /v1/tickets/{id}/watchers", Action: routePolicyAction("DELETE /v1/tickets/{id}/watchers"), Handler: s.requireAuth(http.HandlerFunc(s.handleRemoveWatchers)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/attention", Action: routePolicyAction("GET /v1/attention"), Handler: s.requireAuth(http.HandlerFunc(s.handleAttention)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/ack", Action: routePolicyAction("POST /v1/tickets/{id}/ack"), Handler: s.requireAuth(http.HandlerFunc(s.handleAckTicket)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/ack-revision", Action: routePolicyAction("POST /v1/tickets/{id}/ack-revision"), Handler: s.requireAuth(http.HandlerFunc(s.handleAckTicketRevision)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/defer", Action: routePolicyAction("POST /v1/tickets/{id}/defer"), Handler: s.requireAuth(http.HandlerFunc(s.handleDeferTicket)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "DELETE /v1/tickets/{id}/defer", Action: routePolicyAction("DELETE /v1/tickets/{id}/defer"), Handler: s.requireAuth(http.HandlerFunc(s.handleCancelTicketDeferral)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/comment-revision", Action: routePolicyAction("POST /v1/tickets/{id}/comment-revision"), Handler: s.requireAuth(http.HandlerFunc(s.handleAddCommentRevision)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/response-revision", Action: routePolicyAction("POST /v1/tickets/{id}/response-revision"), Handler: s.requireAuth(http.HandlerFunc(s.handleAddResponseRevision)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/move", Action: routePolicyAction("POST /v1/tickets/{id}/move"), Handler: s.requireAuth(http.HandlerFunc(s.handleMoveTicket)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/merge", Action: routePolicyAction("POST /v1/tickets/{id}/merge"), Handler: s.requireAuth(http.HandlerFunc(s.handleMergeTicket)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/comments", Action: routePolicyAction("POST /v1/tickets/{id}/comments"), Handler: s.requireBearerOrAdminHumanSession(http.HandlerFunc(s.handleAddComment)), Tier: "requireBearerOrAdminHumanSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/changes", Action: routePolicyAction("POST /v1/tickets/{id}/changes"), Handler: s.requireAuth(http.HandlerFunc(s.handleTicketChanges)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/requests", Action: routePolicyAction("POST /v1/requests"), Handler: s.requireAuth(http.HandlerFunc(s.handleCreateRequest)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/responses", Action: routePolicyAction("POST /v1/tickets/{id}/responses"), Handler: s.requireBearerOrAdminHumanSession(http.HandlerFunc(s.handleAddResponse)), Tier: "requireBearerOrAdminHumanSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/defect-verification", Action: routePolicyAction("POST /v1/tickets/{id}/defect-verification"), Handler: s.requireAuth(http.HandlerFunc(s.handleRecordDefectVerification)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "DELETE /v1/tickets/{id}/defect-verification", Action: routePolicyAction("DELETE /v1/tickets/{id}/defect-verification"), Handler: s.requireAuth(http.HandlerFunc(s.handleClearDefectVerification)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/trust", Action: routePolicyAction("POST /v1/tickets/{id}/trust"), Handler: s.requireAuthOrHumanSession(http.HandlerFunc(s.handleChangeTicketTrust)), Tier: "requireAuthOrHumanSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/comments/{cid}/trust", Action: routePolicyAction("POST /v1/tickets/{id}/comments/{cid}/trust"), Handler: s.requireAuthOrHumanSession(http.HandlerFunc(s.handleChangeCommentTrust)), Tier: "requireAuthOrHumanSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/tickets/{id}/trust-history", Action: routePolicyAction("GET /v1/tickets/{id}/trust-history"), Handler: s.requireAuthOrHumanSession(http.HandlerFunc(s.handleListTrustHistory)), Tier: "requireAuthOrHumanSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/triage-complete", Action: routePolicyAction("POST /v1/tickets/{id}/triage-complete"), Handler: s.requireAuth(http.HandlerFunc(s.handleTriageComplete)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/judgment-requests", Action: routePolicyAction("POST /v1/tickets/{id}/judgment-requests"), Handler: s.requireAuth(http.HandlerFunc(s.handleCreateJudgmentRequest)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/tickets/{id}/judgment-requests", Action: routePolicyAction("GET /v1/tickets/{id}/judgment-requests"), Handler: s.requireAuthOrHumanSession(http.HandlerFunc(s.handleListJudgmentRequests)), Tier: "requireAuthOrHumanSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/pr-actions", Action: routePolicyAction("POST /v1/tickets/{id}/pr-actions"), Handler: s.requireAuth(http.HandlerFunc(s.handleProposePRAction)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/outbox/pr-actions", Action: routePolicyAction("GET /v1/outbox/pr-actions"), Handler: s.requireAuthOrHumanSession(http.HandlerFunc(s.handleListPRActions)), Tier: "requireAuthOrHumanSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/prs/track", Action: routePolicyAction("POST /v1/prs/track"), Handler: s.requireAuth(http.HandlerFunc(s.handleTrackPR)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "PATCH /v1/tickets/{id}/comments/{cid}", Action: routePolicyAction("PATCH /v1/tickets/{id}/comments/{cid}"), Handler: s.requireAuth(http.HandlerFunc(s.handleUpdateComment)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/auth/human-code", Action: routePolicyAction("POST /v1/auth/human-code"), Handler: http.HandlerFunc(s.handleCreateHumanCode), Tier: "public", Scope: "none", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/tickets/{id}/upstream", Action: routePolicyAction("POST /v1/tickets/{id}/upstream"), Handler: s.requireHumanApproval(http.HandlerFunc(s.handleUpstreamTicket)), Tier: "requireHumanApproval", Scope: "scoped", HumanGate: true})
	s.register(routeSpec{Pattern: "GET /v1/github/status", Action: routePolicyAction("GET /v1/github/status"), Handler: s.requireAuthOrWebSession(http.HandlerFunc(s.handleGitHubStatus)), Tier: "requireAuthOrWebSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/policy/explain", Action: routePolicyAction("GET /v1/policy/explain"), Handler: s.requireAuthOrHumanSession(http.HandlerFunc(s.handlePolicyExplain)), Tier: "requireAuthOrHumanSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/policy/rules", Action: routePolicyAction("GET /v1/policy/rules"), Handler: s.requireAuthOrHumanSession(http.HandlerFunc(s.handlePolicyRules)), Tier: "requireAuthOrHumanSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/policy/proposals", Action: routePolicyAction("POST /v1/policy/proposals"), Handler: s.requireAuth(http.HandlerFunc(s.handleCreatePolicyProposal)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/search", Action: routePolicyAction("GET /v1/search"), Handler: s.requireAuth(http.HandlerFunc(s.handleSearch)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/events", Action: routePolicyAction("GET /v1/events"), Handler: s.requireAuthOrHumanSession(http.HandlerFunc(s.handleEvents)), Tier: "requireAuthOrHumanSession", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/admin/reindex", Action: routePolicyAction("POST /v1/admin/reindex"), Handler: s.requireAdmin(http.HandlerFunc(s.handleReindex)), Tier: "requireAdminAuth", Scope: "unscoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/projects/{slug}/roadmap/sync", Action: routePolicyAction("POST /v1/projects/{slug}/roadmap/sync"), Handler: s.requireAuth(http.HandlerFunc(s.handleSyncRoadmap)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/bridges/{name}/sync", Action: routePolicyAction("POST /v1/bridges/{name}/sync"), Handler: s.requireAuth(http.HandlerFunc(s.handleBridgeSync)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/bridges/{name}/export", Action: routePolicyAction("GET /v1/bridges/{name}/export"), Handler: s.requireAuth(http.HandlerFunc(s.handleBridgeExport)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/projects/{slug}/roadmap", Action: routePolicyAction("GET /v1/projects/{slug}/roadmap"), Handler: s.requireAuth(http.HandlerFunc(s.handleListRoadmap)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/projects/{slug}/roadmap/retrieve", Action: routePolicyAction("POST /v1/projects/{slug}/roadmap/retrieve"), Handler: s.requireAuth(http.HandlerFunc(s.handleRetrievePublicRoadmap)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/projects/{slug}/roadmap/materialize", Action: routePolicyAction("POST /v1/projects/{slug}/roadmap/materialize"), Handler: s.requireAuth(http.HandlerFunc(s.handleMaterializeRoadmap)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/projects/{slug}/docs/sync", Action: routePolicyAction("POST /v1/projects/{slug}/docs/sync"), Handler: s.requireAuth(http.HandlerFunc(s.handleSyncDocs)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/projects/{slug}/docs", Action: routePolicyAction("GET /v1/projects/{slug}/docs"), Handler: s.requireAuth(http.HandlerFunc(s.handleListDocs)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/projects/{slug}/docs/{path...}", Action: routePolicyAction("GET /v1/projects/{slug}/docs/{path...}"), Handler: s.requireAuth(http.HandlerFunc(s.handleGetDoc)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/projects/{slug}/charter", Action: routePolicyAction("GET /v1/projects/{slug}/charter"), Handler: s.requireAuth(http.HandlerFunc(s.handleGetCharter)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "PUT /v1/projects/{slug}/charter", Action: routePolicyAction("PUT /v1/projects/{slug}/charter"), Handler: s.requireAuth(http.HandlerFunc(s.handlePublishCharter)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "GET /v1/projects/{slug}/roadmap/versions", Action: routePolicyAction("GET /v1/projects/{slug}/roadmap/versions"), Handler: s.requireAuth(http.HandlerFunc(s.handleListAudienceVersions)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/projects/{slug}/roadmap/versions/{audience}", Action: routePolicyAction("POST /v1/projects/{slug}/roadmap/versions/{audience}"), Handler: s.requireAuth(http.HandlerFunc(s.handlePublishAudienceVersion)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/projects/{slug}/roadmap/versions/{audience}/refresh", Action: routePolicyAction("POST /v1/projects/{slug}/roadmap/versions/{audience}/refresh"), Handler: s.requireAuth(http.HandlerFunc(s.handleRefreshAudienceVersion)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})
	s.register(routeSpec{Pattern: "POST /v1/projects/{slug}/roadmap/verification", Action: routePolicyAction("POST /v1/projects/{slug}/roadmap/verification"), Handler: s.requireAuth(http.HandlerFunc(s.handleRecordRoadmapVerification)), Tier: "requireAuth", Scope: "scoped", HumanGate: false})

	// Read-only JSON view models for the Vite/React UI (same handlers and scoping as /ui HTML).
	s.registerUIAPIRoutes()

	// Embedded read-only Web UI (enabled by default).
	if !s.opts.DisableWebUI {
		webRoute := func(pattern string, fn http.HandlerFunc) {
			s.register(routeSpec{Pattern: pattern, Action: routePolicyAction(pattern), Handler: s.webSecurityHeaders(fn), Tier: "web public", Scope: "none"})
		}
		protectedWebRoute := func(pattern string, fn http.HandlerFunc, isSSE bool) {
			wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !isSSE && s.hasValidHumanSession(r) {
					s.setHumanSessionCookie(w, r)
				}
				fn(w, r)
			})
			s.register(routeSpec{Pattern: pattern, Action: routePolicyAction(pattern), Handler: s.webSecurityHeaders(s.requireWebAuth(wrapped, isSSE)), Tier: "web protected", Scope: "none"})
		}
		humanGatedWebRoute := func(pattern string, fn http.HandlerFunc) {
			s.register(routeSpec{Pattern: pattern, Action: routePolicyAction(pattern), Handler: s.webSecurityHeaders(s.requireWebAuth(s.requireHumanApproval(fn), false)), Tier: "web human-gated", Scope: "scoped", HumanGate: true})
		}
		webRoute("GET /auth/human", s.handleHumanCodeExchange)
		// Browser pages are served by the embedded SPA shell; the React pages read
		// their data from /v1/ui/*. The page handlers stay as the /v1/ui/* builders.
		protectedWebRoute("GET /{$}", s.handleSPA, false)
		protectedWebRoute("GET /surveys", s.handleSPA, false)
		protectedWebRoute("GET /outbox", s.handleSPA, false)
		protectedWebRoute("GET /roadmap", s.handleSPA, false)
		protectedWebRoute("GET /projects/{slug}/roadmap", s.handleSPA, false)
		humanGatedWebRoute("POST /ui/outbox/{ticket}/{cid}/approve", s.handleWebOutboxApprove)
		humanGatedWebRoute("POST /ui/outbox/{ticket}/{cid}/reject", s.handleWebOutboxReject)
		humanGatedWebRoute("POST /ui/outbox/tickets/{id}/admit", s.handleWebOutboxAdmit)
		humanGatedWebRoute("POST /ui/outbox/tickets/{id}/decline", s.handleWebOutboxDecline)
		humanGatedWebRoute("POST /ui/outbox/tickets/{id}/approve-build", s.handleWebOutboxApproveBuild)
		humanGatedWebRoute("POST /ui/outbox/tickets/{id}/decline-build", s.handleWebOutboxDeclineBuild)
		humanGatedWebRoute("POST /ui/outbox/tickets/{id}/skip", s.handleWebOutboxSkip)
		humanGatedWebRoute("POST /ui/outbox/tickets/{id}/judgment/{rid}/approve", s.handleWebJudgmentResolve("approve"))
		humanGatedWebRoute("POST /ui/outbox/tickets/{id}/judgment/{rid}/defer", s.handleWebJudgmentResolve("defer"))
		humanGatedWebRoute("POST /ui/outbox/tickets/{id}/judgment/{rid}/decline", s.handleWebJudgmentResolve("decline"))
		humanGatedWebRoute("POST /ui/outbox/tickets/{id}/defer-build", s.handleWebOutboxDeferBuild)
		humanGatedWebRoute("POST /ui/outbox/proposals/{pid}/approve", s.handleWebOutboxProposalApprove)
		humanGatedWebRoute("POST /ui/outbox/proposals/{pid}/reject", s.handleWebOutboxProposalReject)
		humanGatedWebRoute("POST /ui/outbox/pr-actions/{id}/approve", s.handleWebPRActionApprove)
		humanGatedWebRoute("POST /ui/outbox/bridge/{id}/approve", s.handleWebOutboxBridgeApprove)
		humanGatedWebRoute("POST /ui/outbox/bridge/{id}/reject", s.handleWebOutboxBridgeReject)
		humanGatedWebRoute("POST /ui/outbox/pr-actions/{id}/reject", s.handleWebPRActionReject)
		protectedWebRoute("GET /sidings", s.handleSPA, false)
		protectedWebRoute("GET /external", s.handleSPA, false)
		protectedWebRoute("GET /feedback", s.handleSPA, false)
		humanGatedWebRoute("POST /ui/feedback", s.handleWebFeedbackSubmit)
		humanGatedWebRoute("POST /ui/github/enable", s.handleWebGitHubEnable)
		humanGatedWebRoute("POST /ui/roadmap/{slug}/versions/{audience}/approve", s.handleWebRoadmapApprove)
		humanGatedWebRoute("POST /ui/sidings/{slug}/repo", s.handleWebSidingRepo)
		protectedWebRoute("GET /tickets/{id}", s.handleSPA, false)
		webRoute("GET /assets/{path...}", s.handleSPAAsset)
		webRoute("GET /favicon.svg", s.handleWebFavicon)
		webRoute("GET /static/favicon.svg", s.handleWebFavicon)
		protectedWebRoute("GET /ui/events", s.handleWebEvents, true)
		if s.webAuthEnabled() {
			webRoute("GET /login", s.handleWebLoginGet)
			webRoute("POST /login", s.handleWebLoginPost)
			webRoute("POST /logout", s.handleWebLogout)
		}
	}
}

const defaultWebCSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

func buildWebCSP(allowedImageHosts []string) string {
	if len(allowedImageHosts) == 0 {
		return defaultWebCSP
	}
	var srcs []string
	for _, h := range allowedImageHosts {
		srcs = append(srcs, "https://"+h)
	}
	return strings.Replace(defaultWebCSP, "img-src 'self' data:", "img-src 'self' data: "+strings.Join(srcs, " "), 1)
}

func (s *Server) webSecurityHeaders(next http.Handler) http.Handler {
	csp := s.webCSP
	if csp == "" {
		csp = defaultWebCSP
	}
	return webSecurityHeadersWithCSP(csp, next)
}

func webSecurityHeaders(next http.Handler) http.Handler {
	return webSecurityHeadersWithCSP(defaultWebCSP, next)
}

func webSecurityHeadersWithCSP(csp string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

type ctxKey int

const tokenScopeKey ctxKey = 1

type tokenScope struct {
	bound                 []string
	scopeProject          string
	allowCrossProjectFile bool
	provenance            string
	trust                 string
}

// auditSlot is a request-scoped record of the authoritative participant and every binding that
// decided the request. It is kept separate from the informational X-Actor and logged by
// loggingMiddleware.
type auditSlot struct {
	participant string
	bindings    []model.ProjectBinding
	// decisions counts the policy decisions recorded on this request, one per addAuditDecision call.
	decisions int
}

type auditSlotKey struct{}

// bindingKeys returns the deduplicated "<project>:<role>" keys of the deciding bindings, sorted by
// (project ASC, role ASC).
func (a *auditSlot) bindingKeys() []string {
	bs := slices.Clone(a.bindings)
	slices.SortFunc(bs, func(x, y model.ProjectBinding) int {
		if c := strings.Compare(x.Project, y.Project); c != 0 {
			return c
		}
		return strings.Compare(x.Role, y.Role)
	})
	bs = slices.Compact(bs)
	keys := make([]string, 0, len(bs))
	for _, b := range bs {
		keys = append(keys, b.Key())
	}
	return keys
}

// addAuditDecision appends the authoritative participant and, when a binding decided the policy
// check, that binding to the request's audit slot. Repeated bindings are deduplicated at log time.
func addAuditDecision(r *http.Request, participant string, binding *model.ProjectBinding) {
	slot, ok := r.Context().Value(auditSlotKey{}).(*auditSlot)
	if !ok || slot == nil {
		return
	}
	slot.participant = participant
	slot.decisions++
	if binding != nil {
		slot.bindings = append(slot.bindings, *binding)
	}
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		token := ""
		if strings.HasPrefix(auth, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		}
		tok, ok := config.MatchTokenScope(token, s.tokens)
		if !ok {
			writeErrorHint(w, http.StatusUnauthorized, "unauthorized", "missing or invalid bearer token", "set FLAPBOARD_TOKEN_FILE to a valid token (check with: flapboard doctor --client), or ask the hub owner for a token")
			return
		}
		if config.IsProxyKind(tok.Kind) {
			ts, ok := s.enforceProxyScope(w, r, tok)
			if !ok {
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), tokenScopeKey, ts))
		} else if len(tok.Projects) > 0 || len(tok.Bindings) > 0 {
			ts, ok := s.enforceTokenScope(w, r, tok)
			if !ok {
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), tokenScopeKey, ts))
		} else if tok.Provenance != "" || tok.Trust != "" {
			r = r.WithContext(context.WithValue(r.Context(), tokenScopeKey, tokenScope{
				provenance: tok.Provenance,
				trust:      tok.Trust,
			}))
		}
		next.ServeHTTP(w, r)
	})
}

// requireBearerOrAdminHumanSession keeps bearer access exactly as requireAuth does. A request
// without an Authorization header may instead carry the host-admin human session cookie, which
// must pass the same-origin CSRF guard. Such a browser write is attributed to the server-derived
// "human" actor; any client-sent X-Actor is replaced, never trusted. Read-only mode is enforced
// globally before routing, so a read-only hub refuses these writes too.
func (s *Server) requireBearerOrAdminHumanSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(r.Header.Get("Authorization")) == "" && s.hasAdminHumanSession(r) {
			if !checkSameOriginCSRF(r) {
				writeError(w, http.StatusForbidden, "human_approval_required", "cross-origin request rejected by CSRF guard")
				return
			}
			s.setHumanSessionCookie(w, r)
			r.Header.Set("X-Actor", "human")
			next.ServeHTTP(w, r)
			return
		}
		s.requireAuth(next).ServeHTTP(w, r)
	})
}

func (s *Server) requireAuthOrWebSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.opts.DisableWebUI && strings.TrimSpace(r.Header.Get("Authorization")) == "" && s.isWebAuthenticated(r) {
			next.ServeHTTP(w, r)
			return
		}
		s.requireAuth(next).ServeHTTP(w, r)
	})
}

func (s *Server) enforceTokenScope(w http.ResponseWriter, r *http.Request, tok config.ResolvedToken) (tokenScope, bool) {
	bound := slices.Clone(tok.Projects)
	for _, b := range tok.Bindings {
		if !slices.Contains(bound, b.Project) {
			bound = append(bound, b.Project)
		}
	}
	allowCrossProjectFile := tok.AllowCrossProjectFile
	forbid := func(msg string) (tokenScope, bool) {
		writeErrorHint(w, http.StatusForbidden, "project_out_of_scope", msg, "use a token bound to this project, or ask the hub owner to add the project to your token's scope")
		return tokenScope{}, false
	}
	boundMsg := fmt.Sprintf("token is bound to project(s): %s", strings.Join(bound, ", "))

	// Binding tokens are authoritative as participant:<name>; X-Actor is informational only and
	// may name that participant or a bound project, never widen authority.
	participant := "participant:" + tok.Name
	isBinding := len(tok.Bindings) > 0
	if actor := strings.TrimSpace(r.Header.Get("X-Actor")); actor != "" {
		actorProj := model.CanonicalProject(actor)
		jailActor := tok.Jail != "" && actor == "jail:"+tok.Jail
		if isBinding && (actor == participant || jailActor) {
			// Informational identity matching the token's own participant or jail; never widens authority.
		} else if actorProj == "" || !slices.Contains(bound, actorProj) {
			return forbid(fmt.Sprintf("actor %q is outside token bound project(s): %s", actor, strings.Join(bound, ", ")))
		}
	} else if isBinding {
		r.Header.Set("X-Actor", participant)
	} else if len(bound) == 1 {
		r.Header.Set("X-Actor", "project:"+bound[0]+"/agent")
	}

	q := r.URL.Query()
	for _, raw := range q["for"] {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.ToLower(strings.TrimSpace(part)); p != "" && !slices.Contains(bound, p) {
				return forbid(boundMsg)
			}
		}
	}
	for _, raw := range q["project"] {
		if p := strings.ToLower(strings.TrimSpace(raw)); p != "" && !slices.Contains(bound, p) {
			return forbid(boundMsg)
		}
	}

	effectiveScope := ""
	if s.opts.TrustActorHeader {
		if hdrScope := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Scope-Project"))); hdrScope != "" {
			if !slices.Contains(bound, hdrScope) {
				return forbid(boundMsg)
			}
			effectiveScope = hdrScope
		}
	}
	if effectiveScope == "" && len(bound) == 1 {
		effectiveScope = bound[0]
	}

	return tokenScope{
		bound:                 bound,
		scopeProject:          effectiveScope,
		allowCrossProjectFile: allowCrossProjectFile,
		provenance:            tok.Provenance,
		trust:                 tok.Trust,
	}, true
}

// proxyCallerNameRe is the workspace caller name grammar (PX-D13 in
// docs/reference/per-token-proxy-scope.md), applied after normalizeProxyCallerSlug: one or
// more runs of ASCII letters and digits joined by single '-', '_', '.' or space. Unlike
// model.ValidateProjectSlug it accepts all-digit segments and separators, because a
// caller name never becomes a project, ticket prefix, or store path.
var proxyCallerNameRe = regexp.MustCompile(`^[a-z0-9]+(?:[-_. ][a-z0-9]+)*$`)

// proxyRefusalHint returns the next step for a refused proxy identity or web request.
func proxyRefusalHint(code string) string {
	switch code {
	case "caller_project_required":
		return "the workspace's flapboard pack revision must inject X-Caller-Project ([http_proxy.inject_headers] in loopholes/flapboard/loophole.toml)"
	case "invalid_caller_project":
		return "the yolo-jail proxy sends the workspace directory's basename; accepted names are letter/digit segments joined by a single '-', '_', '.' or space (e.g. 2fa-service, foo_bar, foo.bar); rename the workspace directory if its basename is refused"
	case "caller_project_out_of_scope":
		return "the proxy token's project list does not include this workspace name; only the hub owner can widen it"
	default:
		return "send X-Caller-Project with the workspace slug this request acts for, and a matching X-Actor or none"
	}
}

// normalizeProxyCallerSlug normalizes a workspace basename sent in X-Caller-Project.
// Dotdir workspaces (e.g. /home/matt/.dotfiles -> ".dotfiles") strip one leading dot
// so they map cleanly to their project slug ("dotfiles"), while ".", "..", multi-dot,
// and path-traversal strings stay invalid for proxyCallerNameRe to reject.
func normalizeProxyCallerSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(s, ".") && !strings.HasPrefix(s, "..") && len(s) > 1 {
		return s[1:]
	}
	return s
}

// normalizeProxyActor canonicalizes a dotdir workspace actor such as
// "project:.dotfiles/agent" -> "project:dotfiles/agent" when the project segment has
// a single leading dot. Other actor forms are returned trimmed unchanged.
func normalizeProxyActor(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < len("project:.") || !strings.EqualFold(trimmed[:len("project:")], "project:") {
		return trimmed
	}
	rest := trimmed[len("project:"):]
	if strings.HasPrefix(rest, ".") && !strings.HasPrefix(rest, "..") && len(rest) > 1 && rest[1] != '/' {
		return trimmed[:len("project:")] + rest[1:]
	}
	return trimmed
}

// proxyIdentity validates the workspace identity a kind: proxy token asserts in
// X-Caller-Project, and the X-Actor sent with it. It returns the lowercase slug, or a
// refusal code and message. Any valid slug is accepted, adopted or not; the token's
// optional project/projects list caps which slugs may be asserted. A sent X-Actor must
// canonicalize to project:<caller> (PX-D3).
func proxyIdentity(r *http.Request, tok config.ResolvedToken) (caller, code, msg string) {
	rawHeader := strings.TrimSpace(r.Header.Get("X-Caller-Project"))
	if rawHeader == "" {
		return "", "caller_project_required", "X-Caller-Project header is required on proxy tokens"
	}
	raw := normalizeProxyCallerSlug(rawHeader)
	if !proxyCallerNameRe.MatchString(raw) {
		return "", "invalid_caller_project", fmt.Sprintf("X-Caller-Project %q is not a valid project slug", rawHeader)
	}
	if len(tok.Projects) > 0 && !slices.Contains(tok.Projects, raw) {
		return "", "caller_project_out_of_scope", fmt.Sprintf("X-Caller-Project %q is outside the proxy token's allowed project(s): %s", raw, strings.Join(tok.Projects, ", "))
	}
	if len(r.Header.Values("X-Actor")) > 0 && model.CanonicalProject(normalizeProxyActor(r.Header.Get("X-Actor"))) != raw {
		return "", "project_out_of_scope", fmt.Sprintf("actor %q does not match X-Caller-Project %q", r.Header.Get("X-Actor"), raw)
	}
	return raw, "", ""
}

// proxyCaller returns the validated X-Caller-Project of a kind: proxy token, or "" for
// any other token or a refused identity.
func proxyCaller(r *http.Request, tok config.ResolvedToken) string {
	if !config.IsProxyKind(tok.Kind) {
		return ""
	}
	caller, code, _ := proxyIdentity(r, tok)
	if code != "" {
		return ""
	}
	return caller
}

// enforceProxyScope refuses a kind: proxy request without a valid X-Caller-Project and
// sets its identity. An omitted X-Actor becomes project:<caller>/agent; a sent X-Actor
// must canonicalize to project:<caller>. Unlike enforceTokenScope it does not bound the
// request's reach: the proxy token has hub-level reach, and only a trusted
// X-Scope-Project (under --trust-actor-header) confines it, as for every token.
func (s *Server) enforceProxyScope(w http.ResponseWriter, r *http.Request, tok config.ResolvedToken) (tokenScope, bool) {
	caller, code, msg := proxyIdentity(r, tok)
	if code != "" {
		writeErrorHint(w, http.StatusForbidden, code, msg, proxyRefusalHint(code))
		return tokenScope{}, false
	}
	if len(r.Header.Values("X-Actor")) == 0 {
		r.Header.Set("X-Actor", "project:"+caller+"/agent")
	} else {
		r.Header.Set("X-Actor", normalizeProxyActor(r.Header.Get("X-Actor")))
	}
	effectiveScope := ""
	if s.opts.TrustActorHeader {
		effectiveScope = strings.ToLower(strings.TrimSpace(r.Header.Get("X-Scope-Project")))
	}
	return tokenScope{
		scopeProject: effectiveScope,
		provenance:   tok.Provenance,
		trust:        tok.Trust,
	}, true
}

func (s *Server) webAuthEnabled() bool {
	if s.hub == nil {
		return false
	}
	cfg := s.hub.Config()
	return cfg != nil && cfg.WebAuth.Enabled
}

func (s *Server) webAuthCookieName() string {
	if s.hub != nil {
		if cfg := s.hub.Config(); cfg != nil {
			return cfg.WebAuth.EffectiveCookieName()
		}
	}
	return config.DefaultWebAuthCookieName
}

func (s *Server) isWebAuthenticated(r *http.Request) bool {
	if !s.webAuthEnabled() {
		return true
	}
	if s.hasValidHumanSession(r) {
		return true
	}
	// A kind: proxy token authenticates a web request only with a valid X-Caller-Project
	// and matching X-Actor (the same rule as the API). A proxy token in a login cookie
	// never authenticates: a cookie cannot carry the workspace identity.
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		if tok, ok := config.MatchTokenScope(strings.TrimSpace(strings.TrimPrefix(auth, "Bearer ")), s.tokens); ok {
			if !config.IsProxyKind(tok.Kind) {
				return true
			}
			if _, code, _ := proxyIdentity(r, tok); code == "" {
				return true
			}
		}
	}
	if c, err := r.Cookie(s.webAuthCookieName()); err == nil {
		if tok, ok := config.MatchTokenScope(strings.TrimSpace(c.Value), s.tokens); ok && !config.IsProxyKind(tok.Kind) {
			return true
		}
	}
	cfg := s.hub.Config()
	if cfg != nil && cfg.WebAuth.TrustTailscaleHeader {
		if login := strings.TrimSpace(r.Header.Get("Tailscale-User-Login")); login != "" {
			if len(cfg.WebAuth.TailscaleAllowedUsers) == 0 {
				return true
			}
			for _, allowed := range cfg.WebAuth.TailscaleAllowedUsers {
				if strings.EqualFold(login, strings.TrimSpace(allowed)) {
					return true
				}
			}
		}
	}
	return false
}

func prefersJSON(r *http.Request) bool {
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "application/json") && !strings.Contains(accept, "text/html")
}

func sanitizeNextPath(next string) string {
	next = strings.TrimSpace(next)
	if next == "" || !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.HasPrefix(next, `/\`) {
		return "/"
	}
	return next
}

// refuseProxyWebRequest answers 403 when a web request's bearer is a kind: proxy token whose
// X-Caller-Project or X-Actor is refused. It returns true when it wrote the response. Other
// bearers, and proxy bearers with a valid identity, return false.
func (s *Server) refuseProxyWebRequest(w http.ResponseWriter, r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return false
	}
	tok, ok := config.MatchTokenScope(strings.TrimSpace(strings.TrimPrefix(auth, "Bearer ")), s.tokens)
	if !ok || !config.IsProxyKind(tok.Kind) {
		return false
	}
	_, code, msg := proxyIdentity(r, tok)
	if code == "" {
		return false
	}
	writeErrorHint(w, http.StatusForbidden, code, msg, proxyRefusalHint(code))
	return true
}

func (s *Server) requireWebAuth(next http.Handler, isSSE bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.refuseProxyWebRequest(w, r) {
			return
		}
		if s.isWebAuthenticated(r) {
			next.ServeHTTP(w, r)
			return
		}
		if isSSE || prefersJSON(r) {
			writeErrorHint(w, http.StatusUnauthorized, "unauthorized", "authentication required", "send Authorization: Bearer <token> (see: flapboard doctor --client), or ask the hub owner for a token")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		nextPath := sanitizeNextPath(r.URL.RequestURI())
		http.Redirect(w, r, "/login?next="+url.QueryEscape(nextPath), http.StatusFound)
	})
}

func (s *Server) handleWebLoginGet(w http.ResponseWriter, r *http.Request) {
	nextPath := sanitizeNextPath(r.URL.Query().Get("next"))
	if s.isWebAuthenticated(r) {
		http.Redirect(w, r, nextPath, http.StatusFound)
		return
	}
	s.renderWebLogin(w, http.StatusOK, nextPath, "")
}

func (s *Server) handleWebLoginPost(w http.ResponseWriter, r *http.Request) {
	var token, nextPath string
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		var body struct {
			Token string `json:"token"`
			Next  string `json:"next"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_json", "invalid request body")
			return
		}
		token = strings.TrimSpace(body.Token)
		nextPath = sanitizeNextPath(body.Next)
	} else {
		if err := r.ParseForm(); err != nil {
			s.renderWebLogin(w, http.StatusBadRequest, "/", "Invalid form submission.")
			return
		}
		token = strings.TrimSpace(r.FormValue("token"))
		nextPath = sanitizeNextPath(r.FormValue("next"))
	}

	if !config.MatchToken(token, s.tokenValues) {
		if prefersJSON(r) || strings.Contains(ct, "application/json") {
			writeErrorHint(w, http.StatusUnauthorized, "unauthorized", "invalid bearer token", "set FLAPBOARD_TOKEN_FILE to a current token (check with: flapboard doctor --client), or ask the hub owner to rotate one for you")
			return
		}
		s.renderWebLogin(w, http.StatusUnauthorized, nextPath, "Invalid token.")
		return
	}

	if tok, ok := config.MatchTokenScope(token, s.tokens); ok && config.IsProxyKind(tok.Kind) {
		// A login cookie cannot carry X-Caller-Project, so a kind: proxy token never starts a web session.
		if prefersJSON(r) || strings.Contains(ct, "application/json") {
			writeErrorHint(w, http.StatusForbidden, "proxy_token_login_refused", "kind: proxy tokens cannot start a web session", "send the token as a bearer with X-Caller-Project on each request, or log in with a human token")
			return
		}
		s.renderWebLogin(w, http.StatusForbidden, nextPath, "Proxy tokens cannot start a web session.")
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     s.webAuthCookieName(),
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		Secure:   r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https"),
	})
	w.Header().Set("Cache-Control", "no-store")

	if prefersJSON(r) || strings.Contains(ct, "application/json") {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
		return
	}
	http.Redirect(w, r, nextPath, http.StatusSeeOther)
}

func (s *Server) handleWebLogout(w http.ResponseWriter, r *http.Request) {
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	for _, name := range s.allSessionCookieNames() {
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			Secure:   secure,
		})
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) renderWebLogin(w http.ResponseWriter, status int, nextPath, errMsg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)

	errBlock := ""
	if errMsg != "" {
		errBlock = `<p class="login-error" role="alert">` + html.EscapeString(errMsg) + `</p>`
	}
	_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>flapboard — Sign in</title>
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<style>
  body { font-family: system-ui, -apple-system, sans-serif; background: #111318; color: #e6e8ec; margin: 0; display: grid; place-items: center; min-height: 100vh; }
  .login-card { background: #191d24; border: 1px solid #2b313c; border-radius: 8px; padding: 2rem; width: 100%%; max-width: 360px; box-sizing: border-box; }
  h1 { margin: 0 0 0.5rem; font-size: 1.25rem; }
  p.sub { margin: 0 0 1.25rem; color: #9aa3b2; font-size: 0.9rem; }
  .login-error { background: #3b181d; border: 1px solid #7f2934; color: #ffb4bc; padding: 0.6rem 0.75rem; border-radius: 6px; font-size: 0.875rem; margin: 0 0 1rem; }
  label { display: block; font-size: 0.85rem; color: #c5cbd6; margin-bottom: 0.4rem; }
  input[type="password"] { width: 100%%; box-sizing: border-box; padding: 0.6rem 0.75rem; border-radius: 6px; border: 1px solid #353c49; background: #0f1216; color: #e6e8ec; font-size: 0.95rem; margin-bottom: 1rem; }
  button { width: 100%%; padding: 0.65rem 1rem; border: 0; border-radius: 6px; background: #f59e0b; color: #111318; font-weight: 600; font-size: 0.95rem; cursor: pointer; }
  button:hover { background: #fbbf24; }
</style>
</head>
<body>
  <main class="login-card">
    <h1>flapboard</h1>
    <p class="sub">Enter a bearer token to view the board.</p>
    %s
    <form method="post" action="/login">
      <input type="hidden" name="next" value="%s">
      <label for="token">Bearer token</label>
      <input id="token" name="token" type="password" autocomplete="current-password" required autofocus>
      <button type="submit">Sign in</button>
    </form>
  </main>
</body>
</html>
`, errBlock, html.EscapeString(nextPath))
}

func (s *Server) scopeProject(r *http.Request) string {
	if ts, ok := r.Context().Value(tokenScopeKey).(tokenScope); ok && ts.scopeProject != "" {
		return ts.scopeProject
	}
	if !s.opts.TrustActorHeader {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(r.Header.Get("X-Scope-Project")))
}

func (s *Server) boundProjects(r *http.Request) []string {
	if ts, ok := r.Context().Value(tokenScopeKey).(tokenScope); ok && len(ts.bound) > 0 {
		return ts.bound
	}
	if sp := s.scopeProject(r); sp != "" {
		return []string{sp}
	}
	return nil
}

func (s *Server) checkTicketInScope(w http.ResponseWriter, r *http.Request, id string) (string, bool) {
	if sp := s.scopeProject(r); sp != "" {
		return sp, true
	}
	bound := s.boundProjects(r)
	if len(bound) == 0 {
		return "", true
	}
	t, _, err := s.hub.GetTicket(id, "")
	if errors.Is(err, store.ErrNotFound) {
		project, lookupErr := s.hub.RoadmapEntryProject(id)
		if errors.Is(lookupErr, store.ErrNotFound) {
			return "", true
		}
		if lookupErr != nil {
			writeError(w, http.StatusInternalServerError, "get_failed", lookupErr.Error())
			return "", false
		}
		if !slices.Contains(bound, project) {
			if s.audienceWithheldTarget(r, id, "") {
				writeError(w, http.StatusNotFound, "not_found", "ticket not found")
				return "", false
			}
			writeError(w, http.StatusForbidden, "project_out_of_scope", "roadmap entry is outside token bound projects")
			return "", false
		}
		return project, true
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error())
		return "", false
	}
	if !slices.Contains(bound, t.Project) {
		if s.audienceWithheldTarget(r, id, "") {
			writeError(w, http.StatusNotFound, "not_found", "ticket not found")
			return "", false
		}
		writeError(w, http.StatusForbidden, "project_out_of_scope", fmt.Sprintf("ticket %q belongs to project %q, which is outside token bound project(s): %s", t.ID, t.Project, strings.Join(bound, ", ")))
		return "", false
	}
	return t.Project, true
}

func (s *Server) requireActor(w http.ResponseWriter, r *http.Request) (string, bool) {
	actor := strings.TrimSpace(r.Header.Get("X-Actor"))
	if actor == "" {
		writeError(w, http.StatusBadRequest, "missing_actor", "X-Actor header is required on write endpoints")
		return "", false
	}
	return actor, true
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	p, bound := s.apiReadContext(r)
	log, err := s.projectedEventLog(p, bound, true)
	bi := buildinfo.Current()
	payload := func(epoch string, headSeq int64) map[string]any {
		return map[string]any{
			"status":     "ok",
			"epoch":      epoch,
			"head_seq":   headSeq,
			"store_mode": "local",
			"version":    bi.Version,
			"commit":     bi.Commit,
			"dirty":      bi.Dirty,
			"build_time": bi.BuildTime,
			"web_bundle": bi.WebBundleHash,
		}
	}
	switch {
	case log.LoadErr:
		writeJSON(w, http.StatusOK, payload(failClosedEpoch, 0))
	case !log.NotProjected:
		epoch, headSeq := log.Epoch, log.VisibleHead
		if err != nil {
			epoch, headSeq = log.BaseEpoch, 0
		}
		writeJSON(w, http.StatusOK, payload(epoch, headSeq))
	default:
		headSeq, _ := s.hub.HeadSeq()
		writeJSON(w, http.StatusOK, payload(s.hub.Epoch(), headSeq))
	}
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	typeFilterRaw := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))
	if typeFilterRaw != "" && !model.IsValidBoardType(typeFilterRaw) {
		writeError(w, http.StatusBadRequest, "invalid_type", fmt.Sprintf("invalid board type %q", typeFilterRaw))
		return
	}
	typeFilter := ""
	if typeFilterRaw != "" {
		typeFilter = model.NormalizeBoardType(typeFilterRaw)
	}
	canFile := false
	switch strings.TrimSpace(r.URL.Query().Get("can_file")) {
	case "", "false":
	case "true":
		canFile = true
	default:
		writeError(w, http.StatusBadRequest, "invalid_can_file", "query parameter 'can_file' must be true or false")
		return
	}
	summaries, err := s.hub.SearchProjectSummaries(q)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_projects_failed", err.Error())
		return
	}
	if typeFilter != "" {
		filtered := make([]model.ProjectSummary, 0, len(summaries))
		for _, p := range summaries {
			if p.Slug == model.InboxProject {
				if typeFilter == model.BoardTypeExternal && p.TotalCount > 0 {
					filtered = append(filtered, p)
				}
				continue
			}
			if p.EffectiveType() == typeFilter {
				filtered = append(filtered, p)
			}
		}
		summaries = filtered
	}
	gate := s.newReadGateForRequest(r)
	filtered := make([]model.ProjectSummary, 0, len(summaries))
	for _, p := range summaries {
		if gate.allowsProjectDiscover(p.Slug) {
			filtered = append(filtered, p)
		}
	}
	summaries = filtered
	if summaries == nil {
		summaries = []model.ProjectSummary{}
	}
	if canFile {
		filtered = make([]model.ProjectSummary, 0, len(summaries))
		for _, p := range summaries {
			j := s.judgeFiling(r, p.Slug)
			if j.refusalCode == "" && (!j.judged || j.decision.Allowed) {
				filtered = append(filtered, p)
			}
		}
		summaries = filtered
		writeJSON(w, http.StatusOK, map[string]any{"projects": summaries, "can_file": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": summaries})
}

type adoptProjectReq struct {
	Slug        string            `json:"slug"`
	Type        string            `json:"type"`
	DisplayName string            `json:"display_name"`
	Description string            `json:"description"`
	IDPrefix    string            `json:"id_prefix"`
	Kinds       []string          `json:"kinds"`
	Repo        string            `json:"repo"`
	Keywords    []string          `json:"keywords"`
	Topics      []string          `json:"topics"`
	Metadata    map[string]string `json:"metadata"`
	FromInbox   string            `json:"from_inbox"`
}

func (s *Server) handleAdoptProject(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req adoptProjectReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, model.MaxBodyBytes+32*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	slug := strings.ToLower(strings.TrimSpace(req.Slug))
	if strings.TrimSpace(req.FromInbox) != "" {
		if scope := s.scopeProject(r); scope != "" && scope != model.InboxProject {
			writeError(w, http.StatusNotFound, "not_found", "inbox is outside the request scope")
			return
		}
		if bound := s.boundProjects(r); len(bound) > 0 && !slices.Contains(bound, model.InboxProject) {
			writeError(w, http.StatusForbidden, "project_out_of_scope", "inbox is outside the token's bound projects")
			return
		}
		if _, ok := s.enforceActionPolicy(w, r, policy.ActionTicketMove, policy.Resource{Project: model.InboxProject}); !ok {
			return
		}
	}
	if bound := s.boundProjects(r); len(bound) > 0 && !slices.Contains(bound, slug) {
		writeError(w, http.StatusForbidden, "project_out_of_scope", fmt.Sprintf("project %q is outside token bound project(s): %s", req.Slug, strings.Join(bound, ", ")))
		return
	}
	if _, ok := s.enforceActionPolicy(w, r, policy.ActionTicketUpdate, policy.Resource{Project: slug}); !ok {
		return
	}

	adopted, moved, err := s.hub.AdoptProject(hub.AdoptProjectInput{
		Slug:           req.Slug,
		Type:           req.Type,
		DisplayName:    req.DisplayName,
		Description:    req.Description,
		IDPrefix:       req.IDPrefix,
		Kinds:          req.Kinds,
		Repo:           req.Repo,
		Keywords:       req.Keywords,
		Topics:         req.Topics,
		Metadata:       req.Metadata,
		FromInboxQuery: req.FromInbox,
		Actor:          actor,
	})
	if errors.Is(err, store.ErrProjectExists) {
		writeError(w, http.StatusConflict, "project_exists", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "adopt_failed", err.Error())
		return
	}
	movedResponses := make([]map[string]any, 0, len(moved))
	movedGate := s.newReadGateForRequest(r)
	for _, t := range moved {
		if movedGate.allowsTicket(t) {
			movedResponses = append(movedResponses, ticketResponse(movedGate.sanitizeTicket(t)))
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"project": adopted,
		"moved":   movedResponses,
	})
}

type updateProjectReq struct {
	Type           *string           `json:"type"`
	DisplayName    *string           `json:"display_name"`
	Description    *string           `json:"description"`
	Repo           *string           `json:"repo"`
	Kinds          []string          `json:"kinds"`
	AddKeywords    []string          `json:"add_keywords"`
	RemoveKeywords []string          `json:"remove_keywords"`
	AddTopics      []string          `json:"add_topics"`
	RemoveTopics   []string          `json:"remove_topics"`
	SetMetadata    map[string]string `json:"set_metadata"`
	RemoveMetadata []string          `json:"remove_metadata"`
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req updateProjectReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, model.MaxBodyBytes+32*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	slug := r.PathValue("slug")
	if bound := s.boundProjects(r); len(bound) > 0 && !slices.Contains(bound, strings.ToLower(strings.TrimSpace(slug))) {
		writeError(w, http.StatusForbidden, "project_out_of_scope", fmt.Sprintf("project %q is outside token bound project(s): %s", slug, strings.Join(bound, ", ")))
		return
	}
	if _, ok := s.enforceActionPolicy(w, r, policy.ActionTicketUpdate, policy.Resource{Project: strings.ToLower(strings.TrimSpace(slug))}); !ok {
		return
	}
	updated, err := s.hub.UpdateProject(slug, hub.UpdateProjectInput{
		Type:           req.Type,
		DisplayName:    req.DisplayName,
		Description:    req.Description,
		Repo:           req.Repo,
		Kinds:          req.Kinds,
		AddKeywords:    req.AddKeywords,
		RemoveKeywords: req.RemoveKeywords,
		AddTopics:      req.AddTopics,
		RemoveTopics:   req.RemoveTopics,
		SetMetadata:    req.SetMetadata,
		RemoveMetadata: req.RemoveMetadata,
		Actor:          actor,
		ScopeProject:   s.scopeProject(r),
	})
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrProjectNotAdopted) {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "update_project_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

type createTicketReq struct {
	Project         string            `json:"project"`
	BoardType       string            `json:"board_type"`
	Repo            string            `json:"repo"`
	Kind            string            `json:"kind"`
	Title           string            `json:"title"`
	Slug            string            `json:"slug"`
	Body            string            `json:"body"`
	Priority        string            `json:"priority"`
	Severity        string            `json:"severity"`
	Labels          []string          `json:"labels"`
	Topics          []string          `json:"topics"`
	Targets         []string          `json:"targets"`
	TargetTopics    []string          `json:"target_topics"`
	TargetAll       bool              `json:"target_all"`
	ExcludedTargets []string          `json:"excluded_targets"`
	FollowUpOf      string            `json:"follow_up_of"`
	Draft           bool              `json:"draft"`
	DependsOn       []string          `json:"depends_on"`
	Context         map[string]string `json:"context"`
	WatchOn         []string          `json:"watch_on"`
	HumanRank       humanRankField    `json:"human_rank"`
}

func (s *Server) handleCreateTicket(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req createTicketReq
	raw, keys, ok := readBodyKeys(w, r, model.MaxBodyBytes+32*1024)
	if !ok {
		return
	}
	if !rejectReservedKeys(w, keys, ordinaryReservedHint) {
		return
	}
	if !decodeBody(w, raw, &req) {
		return
	}
	if !s.enforceCreateScope(w, r, &req) {
		return
	}

	if tok, withheld := s.withheldDependency(r, req.Project, req.DependsOn); withheld {
		writeError(w, http.StatusBadRequest, "create_failed", fmt.Sprintf("dependency ticket %q not found", tok))
		return
	}
	created, replayed, err := s.hub.CreateTicket(s.createTicketInput(r, req, actor))
	if errors.Is(err, store.ErrProjectNotAdopted) {
		writeError(w, http.StatusNotFound, "project_not_adopted", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "create_failed", err.Error())
		return
	}
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	gate := s.newReadGateForRequest(r)
	if replayed && gate.anyAudienceView() && !gate.allowsTicket(created) {
		// A replayed key can name a ticket in a project this audience caller cannot read; it must
		// look exactly like a missing ticket.
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	writeJSON(w, status, ticketResponse(gate.mutationTicket(created)))
}

// withheldDependency returns the first depends_on token (comma-separated entries are split) that
// names a target the caller's audience view hides, so it can be refused like a missing dependency.
func (s *Server) withheldDependency(r *http.Request, hint string, raw []string) (string, bool) {
	hint = strings.TrimSpace(hint)
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			if tok := strings.TrimSpace(part); tok != "" && s.audienceWithheldTarget(r, tok, hint) {
				return tok, true
			}
		}
	}
	return "", false
}

func (s *Server) createTicketInput(r *http.Request, req createTicketReq, actor string) hub.CreateTicketInput {
	ts, _ := r.Context().Value(tokenScopeKey).(tokenScope)
	return hub.CreateTicketInput{
		Project:         req.Project,
		BoardType:       req.BoardType,
		Repo:            req.Repo,
		Kind:            req.Kind,
		Title:           req.Title,
		Slug:            req.Slug,
		Body:            req.Body,
		Priority:        req.Priority,
		HumanRank:       req.HumanRank.Value,
		Severity:        req.Severity,
		Labels:          req.Labels,
		Topics:          req.Topics,
		Targets:         req.Targets,
		TargetTopics:    req.TargetTopics,
		TargetAll:       req.TargetAll,
		ExcludedTargets: req.ExcludedTargets,
		FollowUpOf:      req.FollowUpOf,
		Draft:           req.Draft,
		DependsOn:       req.DependsOn,
		Context:         req.Context,
		WatchOn:         req.WatchOn,
		Actor:           actor,
		Provenance:      ts.provenance,
		Trust:           ts.trust,
		Principal:       s.principalFromRequest(r).ID,
		IdempotencyKey:  strings.TrimSpace(r.Header.Get("Idempotency-Key")),
		ScopeProject:    s.scopeProject(r),
		ScopeProjects:   s.boundProjects(r),
	}
}

// enforceCreateScope applies the bound-project filing rules and ticket:file to a create body, which
// it may complete with the single bound project. It writes the refusal and returns false when denied.
func (s *Server) enforceCreateScope(w http.ResponseWriter, r *http.Request, req *createTicketReq) bool {
	if bound := s.boundProjects(r); len(bound) > 0 && strings.TrimSpace(req.Project) == "" {
		ts, _ := r.Context().Value(tokenScopeKey).(tokenScope)
		if len(bound) == 1 {
			req.Project = bound[0]
		} else if !ts.allowCrossProjectFile {
			writeError(w, http.StatusForbidden, "project_out_of_scope", fmt.Sprintf("project is required for token bound to projects: %s", strings.Join(bound, ", ")))
			return false
		}
	}
	j := s.judgeFiling(r, req.Project)
	if j.refusalCode != "" {
		writeError(w, http.StatusForbidden, j.refusalCode, j.refusalMessage)
		return false
	}
	if !j.judged {
		return true
	}
	addAuditDecision(r, j.principal.ID, j.decision.RelevantBinding)
	if !j.decision.Allowed {
		writeActionDenied(w, j.principal, policy.ActionTicketFile, policy.Resource{Project: filingDestination(req.Project)}, j.decision)
		return false
	}
	return true
}

// filingJudgement is the non-writing answer for one destination project: a bound-project refusal, or
// the ticket:file decision for the authoritative principal. Legacy tokens are not judged by policy.
type filingJudgement struct {
	refusalCode    string
	refusalMessage string
	judged         bool
	principal      policy.Principal
	decision       policy.Decision
}

// judgeFiling decides whether the request's credentials may file into project. It writes nothing and
// records no audit decision, so the create route and the filtered project list share one answer.
func (s *Server) judgeFiling(r *http.Request, project string) filingJudgement {
	if bound := s.boundProjects(r); len(bound) > 0 && strings.TrimSpace(project) != "" {
		ts, _ := r.Context().Value(tokenScopeKey).(tokenScope)
		if !ts.allowCrossProjectFile && !slices.Contains(bound, strings.ToLower(strings.TrimSpace(project))) {
			return filingJudgement{
				refusalCode:    "project_out_of_scope",
				refusalMessage: fmt.Sprintf("project %q is outside token bound project(s): %s", project, strings.Join(bound, ", ")),
			}
		}
	}
	p := s.principalFromRequest(r)
	if len(p.Bindings) == 0 && p.Kind != policy.PrincipalParticipant && !p.Proxy {
		return filingJudgement{principal: p, decision: policy.Decision{Allowed: true}}
	}
	dec := s.policyEngine().Evaluate(r.Context(), policy.Request{Principal: p, Action: policy.ActionTicketFile, Resource: policy.Resource{Project: filingDestination(project)}})
	return filingJudgement{judged: true, principal: p, decision: dec}
}

// filingDestination names the project a create body files into: the hub files an omitted project
// into the inbox holding queue, so policy must judge that project rather than an empty one.
func filingDestination(project string) string {
	if p := strings.ToLower(strings.TrimSpace(project)); p != "" {
		return p
	}
	return model.InboxProject
}

// Reserved keys name records the server writes itself. Ordinary routes refuse them so request and
// response records are only ever written through their dedicated routes.
const (
	ordinaryReservedHint  = "file requests through POST /v1/requests and record responses through POST /v1/tickets/{id}/responses"
	dedicatedReservedHint = "requester and recorder are set from the authenticated principal, and request and response records are written only by their dedicated routes"
)

var reservedRecordKeys = []string{"request", "response", "requester", "recorder"}

// readBodyKeys reads the body once, returning its bytes and its top-level keys by presence (a null
// value still counts). It writes the 400 and returns false when the body cannot be read as an object.
func readBodyKeys(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, map[string]json.RawMessage, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return nil, nil, false
	}
	var keys map[string]json.RawMessage
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&keys); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return nil, nil, false
	}
	return raw, keys, true
}

// rejectReservedKeys writes a 400 naming the first reserved key present and returns false.
func rejectReservedKeys(w http.ResponseWriter, keys map[string]json.RawMessage, hint string) bool {
	for _, k := range reservedRecordKeys {
		if _, ok := keys[k]; ok {
			writeErrorHint(w, http.StatusBadRequest, "reserved_key", fmt.Sprintf("%q is reserved and cannot be set on this route", k), hint)
			return false
		}
	}
	return true
}

// decodeBody decodes an already-read body into dst, writing the 400 on failure.
func decodeBody(w http.ResponseWriter, raw []byte, dst any) bool {
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return false
	}
	return true
}

// createRequestReq is the ordinary create body plus the request type.
type createRequestReq struct {
	createTicketReq
	Type string `json:"type"`
}

// handleCreateRequest files a human request: an ordinary ticket with a request record whose requester
// is the authenticated principal, never a caller-supplied value.
func (s *Server) handleCreateRequest(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	raw, keys, ok := readBodyKeys(w, r, model.MaxBodyBytes+32*1024)
	if !ok {
		return
	}
	if !rejectReservedKeys(w, keys, dedicatedReservedHint) {
		return
	}
	var req createRequestReq
	if !decodeBody(w, raw, &req) {
		return
	}
	if !s.enforceCreateScope(w, r, &req.createTicketReq) {
		return
	}
	created, replayed, err := s.hub.FileRequest(hub.FileRequestInput{
		Ticket:    s.createTicketInput(r, req.createTicketReq, actor),
		Type:      req.Type,
		Principal: s.principalFromRequest(r).ID,
	})
	if errors.Is(err, store.ErrProjectNotAdopted) {
		writeError(w, http.StatusNotFound, "project_not_adopted", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "create_failed", err.Error())
		return
	}
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	shown := s.newReadGateForRequest(r).redactRequest(created)
	body := ticketResponse(shown)
	body["request"] = shown.Request
	writeJSON(w, status, body)
}

func (s *Server) handleListTickets(w http.ResponseWriter, r *http.Request) {
	f, err := parseListFilter(r, s.scopeProject(r))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_filter", err.Error())
		return
	}
	if len(f.Projects) == 0 {
		if bound := s.boundProjects(r); len(bound) > 0 {
			f.Projects = bound
		}
	}
	// Filter by readGate before applying the limit so hidden tickets never consume the page.
	gate := s.newReadGateForRequest(r)
	limit := f.Limit
	f.Limit = 0
	all, err := s.hub.ListTickets(f)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_failed", err.Error())
		return
	}
	tickets := make([]model.Ticket, 0, len(all))
	for _, t := range all {
		if gate.allowsTicket(t) {
			tickets = append(tickets, gate.sanitizeTicket(t))
		}
	}
	if limit > 0 && len(tickets) > limit {
		tickets = tickets[:limit]
	}
	out := make([]map[string]any, 0, len(tickets))
	for _, t := range tickets {
		out = append(out, ticketResponse(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tickets": out})
}

func (s *Server) handleGetTicket(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	// Hidden tickets share the uniform not-found response with genuinely missing IDs.
	if !s.newReadGateForRequest(r).ticketIDReadable(id) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	t, comments, err := s.hub.GetTicket(id, s.scopeProject(r))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "get_failed", err.Error())
		return
	}
	if comments == nil {
		comments = []model.Comment{}
	}
	rawComments := comments
	gate := s.newReadGateForRequest(r)
	t = gate.deriveTicket(gate.sanitizeTicket(t))
	for i := range comments {
		comments[i] = gate.sanitizeComment(comments[i])
	}
	dependsOnRefs, blocksRefs, _ := s.hub.DependencySummaries(t.ID)
	dependsOnRefs = slices.DeleteFunc(dependsOnRefs, func(ref model.DependencyRef) bool { return !gate.ticketIDReadable(ref.ID) })
	blocksRefs = slices.DeleteFunc(blocksRefs, func(ref model.DependencyRef) bool { return !gate.ticketIDReadable(ref.ID) })
	writeJSON(w, http.StatusOK, model.TicketDetail{
		Ticket:        t,
		Revision:      ticketRevisionToken(t, rawComments, time.Now().UTC()),
		DisplayID:     t.DisplayID(),
		Comments:      comments,
		SurveyStatus:  model.ComputeSurveyStatus(t, comments),
		DependsOnRefs: dependsOnRefs,
		BlocksRefs:    blocksRefs,
	})
}

// ticketRevisionToken formats the revision a reader sees on a GET: the ticket ID, its updated_at,
// its highest comment number (counting comments the caller cannot read), and the hub's read time.
func ticketRevisionToken(t model.Ticket, comments []model.Comment, readAt time.Time) string {
	maxN := 0
	for _, c := range comments {
		if n, err := strconv.Atoi(strings.TrimPrefix(c.ID, "c")); err == nil && n > maxN {
			maxN = n
		}
	}
	return model.FormatTicketRevision(model.TicketRevision{
		TicketID:   t.ID,
		UpdatedAt:  t.UpdatedAt,
		CommentNum: maxN,
		ReadAt:     readAt,
	})
}

type updateTicketReq struct {
	Status                *string        `json:"status"`
	Priority              *string        `json:"priority"`
	Severity              *string        `json:"severity"`
	Title                 *string        `json:"title"`
	Slug                  *string        `json:"slug"`
	Body                  *string        `json:"body"`
	Draft                 *bool          `json:"draft"`
	FollowUpOf            *string        `json:"follow_up_of"`
	AddLabels             []string       `json:"add_labels"`
	RemoveLabels          []string       `json:"remove_labels"`
	AddTopics             []string       `json:"add_topics"`
	RemoveTopics          []string       `json:"remove_topics"`
	AddWatchers           []string       `json:"add_watchers"`
	RemoveWatchers        []string       `json:"remove_watchers"`
	AddExcludedTargets    []string       `json:"add_excluded_targets"`
	RemoveExcludedTargets []string       `json:"remove_excluded_targets"`
	AddDependsOn          []string       `json:"add_depends_on"`
	RemoveDependsOn       []string       `json:"remove_depends_on"`
	Reping                bool           `json:"reping"`
	RepingTargets         []string       `json:"reping_targets"`
	WatchOn               []string       `json:"watch_on"`
	UnwatchOn             []string       `json:"unwatch_on"`
	HumanRank             humanRankField `json:"human_rank"`
}

func (s *Server) handleUpdateTicket(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req updateTicketReq
	raw, keys, ok := readBodyKeys(w, r, model.MaxBodyBytes+32*1024)
	if !ok {
		return
	}
	if !decodeBody(w, raw, &req) {
		return
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceUpdateTicketPolicy(w, r, r.PathValue("id"), keys) {
		return
	}
	hint := ""
	if cur, _, gerr := s.hub.GetTicket(r.PathValue("id"), ""); gerr == nil {
		hint = cur.Project
	} else if scope != "" {
		hint = scope
	} else if rp, perr := s.hub.RoadmapEntryProject(r.PathValue("id")); perr == nil {
		hint = rp
	}
	if tok, withheld := s.withheldDependency(r, hint, req.AddDependsOn); withheld {
		writeError(w, http.StatusBadRequest, "update_failed", fmt.Sprintf("dependency ticket %q not found", tok))
		return
	}
	updated, err := s.hub.UpdateTicket(r.PathValue("id"), hub.UpdateTicketInput{
		Status:                req.Status,
		Priority:              req.Priority,
		HumanRank:             req.HumanRank.Value,
		ClearHumanRank:        req.HumanRank.Set && req.HumanRank.Value == nil,
		Severity:              req.Severity,
		Title:                 req.Title,
		Slug:                  req.Slug,
		Body:                  req.Body,
		Draft:                 req.Draft,
		FollowUpOf:            req.FollowUpOf,
		AddLabels:             req.AddLabels,
		RemoveLabels:          req.RemoveLabels,
		AddTopics:             req.AddTopics,
		RemoveTopics:          req.RemoveTopics,
		AddWatchers:           req.AddWatchers,
		RemoveWatchers:        req.RemoveWatchers,
		AddExcludedTargets:    req.AddExcludedTargets,
		RemoveExcludedTargets: req.RemoveExcludedTargets,
		AddDependsOn:          req.AddDependsOn,
		RemoveDependsOn:       req.RemoveDependsOn,
		Reping:                req.Reping,
		RepingTargets:         req.RepingTargets,
		WatchOn:               req.WatchOn,
		UnwatchOn:             req.UnwatchOn,
		Actor:                 actor,
		Principal:             s.principalFromRequest(r).ID,
		ScopeProject:          scope,
	})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if err != nil {
		if errors.Is(err, hub.ErrRequestUnfulfilled) {
			writeError(w, http.StatusConflict, "request_unfulfilled", err.Error())
			return
		}
		writeError(w, http.StatusBadRequest, "update_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ticketResponse(s.newReadGateForRequest(r).mutationTicket(s.newReadGateForRequest(r).redactRequest(updated))))
}

type watchersReq struct {
	Watcher  string   `json:"watcher"`
	Watchers []string `json:"watchers"`
}

func collectWatchersFromReq(req watchersReq) []string {
	var out []string
	if w := strings.TrimSpace(req.Watcher); w != "" {
		out = append(out, w)
	}
	for _, w := range req.Watchers {
		if trimmed := strings.TrimSpace(w); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func (s *Server) handleAddWatchers(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req watchersReq
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
			return
		}
	}
	watchers := collectWatchersFromReq(req)
	if len(watchers) == 0 {
		watchers = []string{actor}
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketUpdate, r.PathValue("id")) {
		return
	}
	updated, err := s.hub.UpdateTicket(r.PathValue("id"), hub.UpdateTicketInput{
		AddWatchers:  watchers,
		Actor:        actor,
		ScopeProject: scope,
	})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "update_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ticketResponse(s.newReadGateForRequest(r).mutationTicket(updated)))
}

func (s *Server) handleRemoveWatchers(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var watchers []string
	for _, qv := range r.URL.Query()["watcher"] {
		if trimmed := strings.TrimSpace(qv); trimmed != "" {
			watchers = append(watchers, trimmed)
		}
	}
	if r.Body != nil {
		var req watchersReq
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
			return
		}
		watchers = append(watchers, collectWatchersFromReq(req)...)
	}
	if len(watchers) == 0 {
		watchers = []string{actor}
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketUpdate, r.PathValue("id")) {
		return
	}
	updated, err := s.hub.UpdateTicket(r.PathValue("id"), hub.UpdateTicketInput{
		RemoveWatchers: watchers,
		Actor:          actor,
		ScopeProject:   scope,
	})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "update_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ticketResponse(s.newReadGateForRequest(r).mutationTicket(updated)))
}

type moveTicketReq struct {
	Project string `json:"project"`
}

func (s *Server) handleMoveTicket(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req moveTicketReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, model.MaxBodyBytes+32*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if bound := s.boundProjects(r); len(bound) > 0 {
		target := strings.ToLower(strings.TrimSpace(req.Project))
		if target == "" || !slices.Contains(bound, target) {
			writeError(w, http.StatusForbidden, "project_out_of_scope", fmt.Sprintf("target project %q is outside token bound project(s): %s", req.Project, strings.Join(bound, ", ")))
			return
		}
	}
	if _, ok := s.checkTicketInScope(w, r, r.PathValue("id")); !ok {
		return
	}
	if s.audienceWithheldTarget(r, r.PathValue("id"), "") {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if !s.enforceTicketMovePolicy(w, r, r.PathValue("id"), req.Project) {
		return
	}
	oldID, moved, err := s.hub.MoveTicket(r.PathValue("id"), hub.MoveTicketInput{
		TargetProject: req.Project,
		Actor:         actor,
		ScopeProject:  s.scopeProject(r),
	})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if errors.Is(err, store.ErrProjectNotAdopted) {
		writeError(w, http.StatusNotFound, "project_not_adopted", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "move_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"from_id": oldID,
		"ticket":  ticketResponse(s.newReadGateForRequest(r).mutationTicket(moved)),
	})
}

type addCommentReq struct {
	Body       string   `json:"body"`
	ParentID   string   `json:"parent_id"`
	To         []string `json:"to"`
	NoWatch    bool     `json:"no_watch"`
	Visibility string   `json:"visibility"`
	CloseIssue bool     `json:"close_issue"`
}

func (s *Server) handleAddComment(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req addCommentReq
	raw, keys, ok := readBodyKeys(w, r, model.MaxBodyBytes+32*1024)
	if !ok {
		return
	}
	if !rejectReservedKeys(w, keys, ordinaryReservedHint) {
		return
	}
	if !decodeBody(w, raw, &req) {
		return
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketComment, r.PathValue("id")) {
		return
	}
	ts, _ := r.Context().Value(tokenScopeKey).(tokenScope)
	_, comment, replayed, err := s.hub.AddComment(r.PathValue("id"), hub.AddCommentInput{
		Body:           req.Body,
		ParentID:       req.ParentID,
		To:             req.To,
		NoWatch:        req.NoWatch,
		Visibility:     req.Visibility,
		CloseIssue:     req.CloseIssue,
		Actor:          actor,
		Provenance:     ts.provenance,
		Trust:          ts.trust,
		IdempotencyKey: strings.TrimSpace(r.Header.Get("Idempotency-Key")),
		ScopeProject:   scope,
	})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "comment_failed", err.Error())
		return
	}
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	writeJSON(w, status, s.newReadGateForRequest(r).redactResponse(comment))
}

// addCommentRevisionReq is the comment body plus the revision token the author read (§4.3).
type addCommentRevisionReq struct {
	addCommentReq
	Revision string `json:"revision"`
}

// handleAddCommentRevision posts a plain reply bound to the revision token the author read. It
// applies handleAddComment's checks before parsing the token and calling the hub. It replays only a
// retry of the same protected write (docs/design/revision-bound-attention-ack.md §4.4).
func (s *Server) handleAddCommentRevision(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req addCommentRevisionReq
	raw, keys, ok := readBodyKeys(w, r, model.MaxBodyBytes+32*1024)
	if !ok {
		return
	}
	if !rejectReservedKeys(w, keys, ordinaryReservedHint) {
		return
	}
	if !decodeBody(w, raw, &req) {
		return
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketComment, r.PathValue("id")) {
		return
	}
	rev, err := model.ParseTicketRevision(req.Revision)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_revision", err.Error())
		return
	}
	ts, _ := r.Context().Value(tokenScopeKey).(tokenScope)
	_, comment, replayed, err := s.hub.AddCommentRevision(r.PathValue("id"), hub.AddCommentInput{
		Body:           req.Body,
		ParentID:       req.ParentID,
		To:             req.To,
		NoWatch:        req.NoWatch,
		Visibility:     req.Visibility,
		CloseIssue:     req.CloseIssue,
		Actor:          actor,
		Provenance:     ts.provenance,
		Trust:          ts.trust,
		IdempotencyKey: strings.TrimSpace(r.Header.Get("Idempotency-Key")),
		ScopeProject:   scope,
		Revision:       req.Revision,
	})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if errors.Is(err, hub.ErrIdempotencyConflict) {
		writeError(w, http.StatusConflict, "idempotency_conflict", err.Error())
		return
	}
	if errors.Is(err, model.ErrInvalidRevision) {
		writeError(w, http.StatusBadRequest, "invalid_revision", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "comment_failed", err.Error())
		return
	}
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	body, err := json.Marshal(s.newReadGateForRequest(r).redactResponse(comment))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encode_failed", err.Error())
		return
	}
	out := map[string]any{}
	if err := json.Unmarshal(body, &out); err != nil {
		writeError(w, http.StatusInternalServerError, "encode_failed", err.Error())
		return
	}
	out["seen_revision"] = model.FormatTicketRevision(rev)
	out["changed_since_read"] = !comment.SeenThrough.IsZero()
	writeJSON(w, status, out)
}

// addResponseRevisionReq is the request-response body plus the revision token the responder read (§4.3).
type addResponseRevisionReq struct {
	addResponseReq
	Revision string `json:"revision"`
}

// handleAddResponseRevision records a request response bound to the revision token the responder
// read. It applies handleAddResponse's checks before parsing the token, passes the token through
// Hub.RecordResponse, and replays only a retry of the same protected response (§4.4).
func (s *Server) handleAddResponseRevision(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	raw, keys, ok := readBodyKeys(w, r, model.MaxBodyBytes+32*1024)
	if !ok {
		return
	}
	if !rejectReservedKeys(w, keys, dedicatedReservedHint) {
		return
	}
	var req addResponseRevisionReq
	if !decodeBody(w, raw, &req) {
		return
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketComment, r.PathValue("id")) {
		return
	}
	rev, err := model.ParseTicketRevision(req.Revision)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_revision", err.Error())
		return
	}
	res, err := s.hub.RecordResponseResult(r.PathValue("id"), hub.RecordResponseInput{
		Comment: hub.AddCommentInput{
			Body:           req.Body,
			ParentID:       req.ParentID,
			To:             req.To,
			NoWatch:        req.NoWatch,
			Visibility:     req.Visibility,
			CloseIssue:     req.CloseIssue,
			Actor:          actor,
			IdempotencyKey: strings.TrimSpace(r.Header.Get("Idempotency-Key")),
			ScopeProject:   scope,
			Revision:       req.Revision,
		},
		Outcome:    req.Outcome,
		Respondent: req.Respondent,
		Principal:  s.principalFromRequest(r).ID,
		KeepOpen:   req.KeepOpen,
	})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if errors.Is(err, hub.ErrIdempotencyConflict) {
		writeError(w, http.StatusConflict, "idempotency_conflict", err.Error())
		return
	}
	if errors.Is(err, model.ErrInvalidRevision) {
		writeError(w, http.StatusBadRequest, "invalid_revision", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "response_failed", err.Error())
		return
	}
	status := http.StatusCreated
	if res.Replayed {
		status = http.StatusOK
	}
	out, err := s.responseBody(r, res)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encode_failed", err.Error())
		return
	}
	out["seen_revision"] = model.FormatTicketRevision(rev)
	out["changed_since_read"] = !res.Comment.SeenThrough.IsZero()
	writeJSON(w, status, out)
}

// addResponseReq is the ordinary comment body plus the response outcome and respondent.
type addResponseReq struct {
	addCommentReq
	Outcome    string `json:"outcome"`
	Respondent string `json:"respondent"`
	// KeepOpen leaves the ticket's status unchanged. Omitted means false (the outcome's default).
	KeepOpen bool `json:"keep_open,omitempty"`
}

// responseBody is the response contract: the redacted response comment, the ticket after the
// write, and resulting_status only when the response changed the ticket's status.
func (s *Server) responseBody(r *http.Request, res hub.ResponseResult) (map[string]any, error) {
	gate := s.newReadGateForRequest(r)
	body, err := json.Marshal(gate.redactResponse(res.Comment))
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	out["ticket"] = ticketResponse(gate.mutationTicket(gate.redactRequest(res.Ticket)))
	if res.Transitioned {
		out["resulting_status"] = res.Ticket.Status
	}
	return out, nil
}

// handleAddResponse records an answer to a human request as an ordinary comment with a response record.
func (s *Server) handleAddResponse(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	raw, keys, ok := readBodyKeys(w, r, model.MaxBodyBytes+32*1024)
	if !ok {
		return
	}
	if !rejectReservedKeys(w, keys, dedicatedReservedHint) {
		return
	}
	var req addResponseReq
	if !decodeBody(w, raw, &req) {
		return
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketComment, r.PathValue("id")) {
		return
	}
	res, err := s.hub.RecordResponseResult(r.PathValue("id"), hub.RecordResponseInput{
		Comment: hub.AddCommentInput{
			Body:           req.Body,
			ParentID:       req.ParentID,
			To:             req.To,
			NoWatch:        req.NoWatch,
			Visibility:     req.Visibility,
			CloseIssue:     req.CloseIssue,
			Actor:          actor,
			IdempotencyKey: strings.TrimSpace(r.Header.Get("Idempotency-Key")),
			ScopeProject:   scope,
		},
		Outcome:    req.Outcome,
		Respondent: req.Respondent,
		Principal:  s.principalFromRequest(r).ID,
		KeepOpen:   req.KeepOpen,
	})
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "response_failed", err.Error())
		return
	}
	status := http.StatusCreated
	if res.Replayed {
		status = http.StatusOK
	}
	out, err := s.responseBody(r, res)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encode_failed", err.Error())
		return
	}
	writeJSON(w, status, out)
}

type updateCommentReq struct {
	Resolved   *bool   `json:"resolved,omitempty"`
	Body       *string `json:"body,omitempty"`
	CloseIssue *bool   `json:"close_issue,omitempty"`
}

func (s *Server) handleUpdateComment(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req updateCommentReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, model.MaxBodyBytes+16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if req.Resolved == nil && req.Body == nil && req.CloseIssue == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "resolved, body, or close_issue field is required")
		return
	}
	if req.Body != nil && strings.TrimSpace(*req.Body) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "body cannot be empty")
		return
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketUpdate, r.PathValue("id")) {
		return
	}
	var comment model.Comment
	if req.Body != nil || req.CloseIssue != nil {
		var body string
		if req.Body != nil {
			body = *req.Body
		}
		_, edited, err := s.hub.EditComment(r.PathValue("id"), r.PathValue("cid"), hub.EditCommentInput{
			Body:         body,
			CloseIssue:   req.CloseIssue,
			Actor:        actor,
			ScopeProject: scope,
		})
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "update_comment_failed", err.Error())
			return
		}
		comment = edited
	}
	if req.Resolved != nil {
		_, resolved, err := s.hub.SetCommentResolved(r.PathValue("id"), r.PathValue("cid"), hub.ResolveCommentInput{
			Resolved:     *req.Resolved,
			Actor:        actor,
			ScopeProject: scope,
		})
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "update_comment_failed", err.Error())
			return
		}
		comment = resolved
	}
	writeJSON(w, http.StatusOK, s.newReadGateForRequest(r).redactResponse(comment))
}

func (s *Server) handleAttention(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if isTrueParam(q.Get("human")) {
		s.handleHumanAttention(w, r)
		return
	}
	var forProjs []string
	for _, raw := range q["for"] {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.ToLower(strings.TrimSpace(part)); p != "" {
				forProjs = append(forProjs, p)
			}
		}
	}
	if scope := s.scopeProject(r); scope != "" {
		forProjs = []string{scope}
	} else if bound := s.boundProjects(r); len(bound) > 0 && len(forProjs) == 0 {
		forProjs = bound
	}
	if len(forProjs) == 0 {
		writeError(w, http.StatusBadRequest, "missing_for", "at least one ?for=<project> parameter is required")
		return
	}
	incResolved := q.Get("include_resolved") == "1" || strings.EqualFold(q.Get("include_resolved"), "true")
	incDeferred := isTrueParam(q.Get("include_deferred"))
	var afterSeq int64
	var afterEpoch string
	hasAfterSeq := false
	if rawAfter := strings.TrimSpace(q.Get("after_seq")); rawAfter != "" {
		epoch, n, _, err := parseSince(rawAfter)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_after_seq", fmt.Sprintf("invalid after_seq %q", rawAfter))
			return
		}
		afterSeq, afterEpoch = n, epoch
		hasAfterSeq = true
	}
	p, bound := s.apiReadContext(r)
	log, logErr := s.projectedEventLog(p, bound, false)
	if log.LoadErr {
		writeJSON(w, http.StatusOK, map[string]any{"items": []model.AttentionItem{}, "epoch": failClosedEpoch})
		return
	}
	curEpoch := log.BaseEpoch
	projected := !log.NotProjected
	if projected && logErr == nil {
		curEpoch = log.Epoch
	}
	gate := log.Gate
	forProjs = slices.DeleteFunc(forProjs, func(p string) bool { return !gate.allowsProjectDiscover(p) })
	var items []model.AttentionItem
	if len(forProjs) > 0 {
		res, err := s.hub.ListAttentionWithOptions(forProjs, index.AttentionOptions{
			IncludeResolved: incResolved,
			IncludeDeferred: true,
			VisibleBlocker:  gate.idReadable,
		})
		if errors.Is(err, store.ErrProjectNotAdopted) {
			writeError(w, http.StatusNotFound, "project_not_adopted", err.Error())
			return
		}
		if err != nil {
			writeError(w, http.StatusBadRequest, "attention_failed", err.Error())
			return
		}
		items = res.Items
	}
	items = slices.DeleteFunc(items, func(it model.AttentionItem) bool {
		return !gate.allowsProjectDiscover(it.Project) || !gate.allowsProjectDiscover(it.ForProject) || !gate.ticketIDReadable(it.TicketID)
	})
	deferredCount := 0
	if !incDeferred {
		visible := make([]model.AttentionItem, 0, len(items))
		for _, it := range items {
			if it.Deferral != nil {
				deferredCount++
				continue
			}
			visible = append(visible, it)
		}
		items = visible
	}
	if projected {
		for i := range items {
			seq := log.LatestProjectedSeq[items[i].TicketID]
			if expSeq := log.ExpiredProjectedSeq[items[i].ForProject][items[i].TicketID]; expSeq > seq {
				seq = expSeq
			}
			items[i].LatestSeq = seq
			if logErr != nil {
				items[i].LatestSeq = 0
			}
		}
	}
	if afterSeq > 0 {
		// An epoch mismatch, or a bare cursor beyond the current head, means the hub was
		// rebuilt: the cursor belongs to a previous epoch, so keep every pending item.
		if projected {
			if logErr != nil || (afterEpoch != "" && afterEpoch != curEpoch) || afterSeq > log.VisibleHead {
				afterSeq = 0
				hasAfterSeq = false
			}
		} else if headSeq, herr := s.hub.HeadSeq(); herr != nil || (afterEpoch != "" && afterEpoch != curEpoch) || afterSeq > headSeq {
			afterSeq = 0
			hasAfterSeq = false
		}
	}
	if hasAfterSeq || afterSeq > 0 {
		filtered := make([]model.AttentionItem, 0, len(items))
		for _, it := range items {
			if it.LatestSeq > afterSeq {
				filtered = append(filtered, it)
			}
		}
		items = filtered
	}
	if items == nil {
		items = []model.AttentionItem{}
	}
	resp := map[string]any{"items": items, "epoch": curEpoch}
	if deferredCount > 0 {
		resp["deferred_count"] = deferredCount
	}
	writeJSON(w, http.StatusOK, resp)
}

// ackRevisionReq is the body of POST /v1/tickets/{id}/ack-revision.
type ackRevisionReq struct {
	Revision string `json:"revision"`
}

// handleAckTicketRevision acknowledges a ticket bound to the revision token the reader saw.
// It applies the same checks as handleAckTicket before it reads the token.
func (s *Server) handleAckTicketRevision(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketUpdate, r.PathValue("id")) {
		return
	}
	var req ackRevisionReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_body", "body must be JSON with a revision")
		return
	}
	res, err := s.hub.AckTicketRevision(r.PathValue("id"), actor, scope, req.Revision)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if errors.Is(err, model.ErrInvalidRevision) {
		writeError(w, http.StatusBadRequest, "invalid_revision", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "ack_failed", err.Error())
		return
	}
	body := ticketResponse(s.newReadGateForRequest(r).mutationTicket(res.Ticket))
	key := model.CanonicalProject(actor)
	if key == "" {
		key = strings.TrimSpace(actor)
	}
	body["ack"] = map[string]any{
		"project":            key,
		"revision":           req.Revision,
		"acked_by":           res.Ticket.AckedBy[key],
		"seen_comments":      res.Ticket.SeenComments[key],
		"changed_since_read": res.Outcome == model.RevisionChanged,
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) handleAckTicket(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	scope, ok := s.checkTicketInScope(w, r, r.PathValue("id"))
	if !ok {
		return
	}
	if !s.enforceTicketPolicy(w, r, policy.ActionTicketUpdate, r.PathValue("id")) {
		return
	}
	updated, err := s.hub.AckTicket(r.PathValue("id"), actor, scope)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "not_found", "ticket not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, "ack_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ticketResponse(s.newReadGateForRequest(r).mutationTicket(updated)))
}

// searchForGate runs a ticket search for gate's caller. For an audience caller (anyAudienceView),
// hits the caller may not read are dropped before ranking, every rank is 0, and hits sort by
// updated_at then id, both descending. Callers apply their own limit afterwards. Other callers get
// the unchanged SearchTickets result.
func (s *Server) searchForGate(gate *readGate, q string, f index.ListFilter) ([]model.SearchResult, error) {
	if !gate.anyAudienceView() {
		return s.hub.SearchTickets(q, f)
	}
	f.Limit = 0
	all, err := s.hub.SearchTickets(q, f)
	if err != nil {
		return nil, err
	}
	out := make([]model.SearchResult, 0, len(all))
	for _, res := range all {
		if gate.allowsTicket(res.Ticket) {
			res.Rank = 0
			out = append(out, res)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Ticket, out[j].Ticket
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		return a.ID > b.ID
	})
	return out, nil
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	f, err := parseListFilter(r, s.scopeProject(r))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_filter", err.Error())
		return
	}
	if len(f.Projects) == 0 {
		if bound := s.boundProjects(r); len(bound) > 0 {
			f.Projects = bound
		}
	}
	q := r.URL.Query().Get("q")
	gate := s.newReadGateForRequest(r)
	limit := f.Limit
	f.Limit = 0
	all, err := s.searchForGate(gate, q, f)
	if err != nil {
		writeError(w, http.StatusBadRequest, "search_failed", err.Error())
		return
	}
	results := make([]model.SearchResult, 0, len(all))
	for _, res := range all {
		if gate.allowsTicket(res.Ticket) {
			res.Ticket = gate.sanitizeTicket(res.Ticket)
			results = append(results, res)
		}
	}
	if limit > 0 && len(results) > limit {
		results = results[:limit]
	}
	if results == nil {
		results = []model.SearchResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming_unsupported", "streaming unsupported")
		return
	}

	q := r.URL.Query()
	var forProjs []string
	for _, raw := range q["for"] {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.ToLower(strings.TrimSpace(part)); p != "" {
				forProjs = append(forProjs, p)
			}
		}
	}
	var topics []string
	for _, raw := range q["topic"] {
		for _, part := range strings.Split(raw, ",") {
			if t := model.NormalizeTopic(part); t != "" {
				topics = append(topics, t)
			}
		}
	}
	incSelf := q.Get("include_self") == "1" || strings.EqualFold(q.Get("include_self"), "true")
	ef := index.EventFilter{
		ForProjects: forProjs,
		IncludeSelf: incSelf,
		Projects:    q["project"],
		Watchers:    q["watcher"],
		Topics:      topics,
		Tickets:     q["ticket"],
		Statuses:    q["status"],
		Kinds:       q["kind"],
		Types:       q["type"],
		AllEvents:   allEventsRequested(q),
	}
	// Dependency fulfillment events are projected after matching (a legacy-resolved event may
	// become ticket.all_dependencies_resolved only once its visible blockers are known), so the
	// caller's ?type= list is re-checked on the projected type.
	requestedTypes := slices.Clone(ef.Types)
	if slices.Contains(requestedTypes, "ticket.dependency_resolved") || slices.Contains(requestedTypes, "ticket.all_dependencies_resolved") {
		for _, t := range []string{"ticket.dependency_resolved", "ticket.all_dependencies_resolved"} {
			if !slices.Contains(ef.Types, t) {
				ef.Types = append(ef.Types, t)
			}
		}
	}
	if scope := s.scopeProject(r); scope != "" {
		ef.ScopeProject = scope
		ef.Projects = []string{scope}
		if len(ef.ForProjects) > 0 {
			ef.ForProjects = []string{scope}
		}
	} else if bound := s.boundProjects(r); len(bound) > 0 {
		ef.ScopeProjects = bound
		if len(ef.Projects) == 0 {
			ef.Projects = bound
		}
	}

	sinceRaw := strings.TrimSpace(q.Get("since"))
	if sinceRaw == "" {
		sinceRaw = strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	}
	sinceEpoch, sinceSeq, hasSince, err := parseSince(sinceRaw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_since", err.Error())
		return
	}
	// grace= is validated before the catalog gate so a malformed or negative value is refused with 400
	// even when the catalog cannot be read (ticket_watch.go).
	grace, err := ticketWatchGrace(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_grace", err.Error())
		return
	}

	p, bound := s.apiReadContext(r)
	gate := s.buildReadGate(p, bound)
	if gate.loadErr {
		// Fail closed: no subscription and no live loop while the catalog cannot be read.
		writeSSEHeaders(w)
		if hasSince && ((sinceEpoch != "" && sinceEpoch != failClosedEpoch) || sinceSeq > 0) {
			writeSSEResync(w, failClosedEpoch, 0)
		}
		flusher.Flush()
		return
	}
	// A ticket-scoped stream owned by a project is a secondary watcher: it suppresses that project's
	// --for stream for its readable tickets until it closes (ticket_watch.go). Registration precedes the
	// projected branch so audience-view streams register too.
	if len(ef.Tickets) > 0 && len(ef.ForProjects) == 0 {
		if owner, ok := s.ticketWatchOwner(r, p, bound); ok {
			registered, canonical := s.watchableTickets(gate, owner, ef.Tickets)
			ef.Tickets = canonical
			defer s.hub.OpenTicketWatch(owner, registered, grace)()
		}
	}
	if gate.anyAudienceView() {
		s.streamProjectedEvents(w, r, flusher, p, bound, ef, requestedTypes, sinceEpoch, sinceSeq, hasSince)
		return
	}

	// Invalidate the caller's projected state before Subscribe so a later audience re-entry bumps gen.
	s.invalidateProjectedSeq(p, bound)
	sub, err := s.hub.SubscribeGroups(r.Context(), ef, sinceEpoch, sinceSeq, hasSince)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "subscribe_failed", err.Error())
		return
	}
	defer sub.Cancel()
	if s.sseAfterSubscribe != nil {
		s.sseAfterSubscribe()
	}

	// Re-check the catalog after Subscribe: a load error or an audience view that appeared in the
	// gap must not leak global sequences; close cleanly so the client reconnects in the right mode.
	replayGate := s.buildReadGate(p, bound)
	if replayGate.loadErr {
		writeSSEHeaders(w)
		if hasSince && ((sinceEpoch != "" && sinceEpoch != failClosedEpoch) || sinceSeq > 0) {
			writeSSEResync(w, failClosedEpoch, 0)
		}
		flusher.Flush()
		return
	}
	if replayGate.anyAudienceView() {
		writeSSEHeaders(w)
		flusher.Flush()
		return
	}
	s.invalidateProjectedSeq(p, bound)

	writeSSEHeaders(w)
	if sub.ResyncRequired {
		writeSSEResync(w, sub.Epoch, sub.HeadSeq)
		flusher.Flush()
	}
	if len(sub.Replay) > 0 || !sub.ResyncRequired {
		i := 0
		for _, run := range batchRuns(sub.Replay) {
			var survivors []model.Event
			for _, ev := range run {
				if s.sseBeforeReplayEvent != nil {
					s.sseBeforeReplayEvent(i)
				}
				i++
				// Rebuild the gate per replayed event so a withdrawal or opt-out mid-replay applies
				// immediately, as it does for live events; a cached verification decision never persists.
				live := s.buildReadGate(p, bound)
				if live.loadErr || live.anyAudienceView() {
					flusher.Flush()
					return
				}
				if !s.eventReadable(live, ev) {
					continue
				}
				out := live.sanitizeEvent(ev)
				if !typeRequested(requestedTypes, ev, out) {
					continue
				}
				survivors = append(survivors, out)
			}
			writeSSEBatch(w, survivors)
		}
		// End of replay: no replayed event follows this comment, so a watcher holding
		// an open batch can close it here. Older clients skip comment lines.
		writeSSEKeepalive(w)
		flusher.Flush()
	}

	ticker := time.NewTicker(s.opts.HeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case group, open := <-sub.Live:
			if !open {
				return
			}
			// A group is one published unit (a composite update's batch, or one event).
			// Check every event before writing any, so a fail-closed check never splits it.
			var survivors []model.Event
			for _, ev := range group {
				if s.sseBeforeLiveGate != nil {
					s.sseBeforeLiveGate()
				}
				// Rebuild the gate for each live event so policy and visibility revocations apply mid-stream.
				live := s.buildReadGate(p, bound)
				if live.loadErr || live.anyAudienceView() {
					return
				}
				s.invalidateProjectedSeq(p, bound)
				if !s.eventReadable(live, ev) {
					continue
				}
				out := live.sanitizeEvent(ev)
				if !typeRequested(requestedTypes, ev, out) {
					continue
				}
				survivors = append(survivors, out)
			}
			if len(survivors) == 0 {
				continue
			}
			writeSSEBatch(w, survivors)
			flusher.Flush()
		}
	}
}

// ticketWatchOwner resolves the owning project of a ticket-scoped watch (a secondary). An explicit
// owner= or X-Caller-Project must be authorized by the request's scope and bindings, otherwise it is
// refused outright so a spoofed owner never suppresses another project's stream. Without one, the
// owner is inferred from the trusted scope, the single bound project, or the caller's project actor.
// ok is false for a non-project or ambiguous identity, which then keeps plain read-only ticket watch.
func (s *Server) ticketWatchOwner(r *http.Request, p policy.Principal, bound []string) (string, bool) {
	scope := s.scopeProject(r)
	explicit := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("owner")))
	if explicit == "" {
		explicit = strings.ToLower(strings.TrimSpace(r.Header.Get("X-Caller-Project")))
	}
	if explicit != "" {
		// An explicit owner is a claim, so it must be authorized by the request itself: the trusted
		// scope, a bound project, or (only for an unbound identity) the principal's own project.
		switch {
		case scope != "":
			if explicit != scope {
				return "", false
			}
		case len(bound) > 0:
			if !slices.Contains(bound, explicit) {
				return "", false
			}
		default:
			// An unrestricted or unbound token has no scope or binding that authorizes an explicit owner
			// claim, so the claim is refused and the stream keeps plain read-only ticket watch.
			return "", false
		}
		return explicit, true
	}
	if scope != "" {
		return scope, true
	}
	if scope != "" {
		return scope, true
	}
	if len(bound) == 1 {
		return bound[0], true
	}
	// Ambiguous or non-project identities are not secondaries. A multi-project token has no single
	// owner (its principal ID is only its first project), so only a validated X-Actor naming one of its
	// bound projects identifies the owner. On an unbound request the X-Actor is trusted only under
	// TrustActorHeader; otherwise only the unbound principal's own project identifies one.
	if len(bound) > 1 {
		if a := model.CanonicalProject(r.Header.Get("X-Actor")); a != "" && slices.Contains(bound, a) {
			return a, true
		}
		return "", false
	}
	if len(bound) > 0 {
		return "", false
	}
	if s.opts.TrustActorHeader {
		if a := model.CanonicalProject(r.Header.Get("X-Actor")); a != "" {
			return a, true
		}
	}
	if actor := model.CanonicalProject(p.ID); actor != "" {
		return actor, true
	}
	return "", false
}

// watchableTickets canonicalizes each ticket filter through the index (aliases resolve to the current
// canonical ID) and returns the subset that owner may register: a ticket of owner's own project that
// the read gate admits. The second result is the filter with resolvable entries canonicalized; any
// entry that does not resolve is kept verbatim so it still matches nothing.
func (s *Server) watchableTickets(g *readGate, owner string, raws []string) (registered, filter []string) {
	for _, raw := range raws {
		t, _, err := s.hub.GetTicket(strings.TrimSpace(raw), "")
		if err != nil {
			filter = append(filter, raw)
			continue
		}
		filter = append(filter, t.ID)
		if t.Project != owner || !g.idReadable(t.ID) || !g.allowsTicket(t) {
			continue
		}
		if !slices.Contains(registered, t.ID) {
			registered = append(registered, t.ID)
		}
	}
	return registered, filter
}

// ticketWatchGrace parses the optional grace= duration of a ticket-scoped watch. An absent grace key means
// the hub default (hub.DefaultTicketWatchGrace). A supplied key must carry a non-negative duration in every
// entry: an empty or whitespace-only value, a malformed or negative duration, or any malformed entry among
// repeated values is refused.
func ticketWatchGrace(r *http.Request) (time.Duration, error) {
	d := hub.DefaultTicketWatchGrace
	found := false
	// Scan the raw query rather than url.Query(): ParseQuery silently drops pairs with malformed escapes or
	// unescaped semicolons, which would let a malformed grace= fall back to the default.
	for _, seg := range strings.Split(r.URL.RawQuery, "&") {
		if seg == "" {
			continue
		}
		rawKey, rawVal, _ := strings.Cut(seg, "=")
		key, err := url.QueryUnescape(rawKey)
		if err != nil || key != "grace" {
			continue
		}
		found = true
		parsed, err := parseGraceValue(rawVal)
		if err != nil {
			return 0, err
		}
		d = parsed
	}
	if !found {
		return hub.DefaultTicketWatchGrace, nil
	}
	return d, nil
}

// parseGraceValue validates one raw grace= value: no unescaped ';', valid percent-encoding, and a
// non-empty non-negative duration.
func parseGraceValue(rawVal string) (time.Duration, error) {
	if strings.Contains(rawVal, ";") {
		return 0, fmt.Errorf("grace %q must not contain ';'", rawVal)
	}
	val, err := url.QueryUnescape(rawVal)
	if err != nil {
		return 0, fmt.Errorf("grace %q has malformed percent-encoding", rawVal)
	}
	trimmed := strings.TrimSpace(val)
	parsed, err := time.ParseDuration(trimmed)
	if trimmed == "" || err != nil || parsed < 0 {
		return 0, fmt.Errorf("grace %q must be a non-negative duration", rawVal)
	}
	return parsed, nil
}

// typeRequested reports whether an event that passed the subscription filter also satisfies the
// caller's ?type= list. Only dependency fulfillment events are re-checked on their projected type;
// other events keep the EventFilter.Matches behavior (control events such as store.reindexed bypass it).
func typeRequested(requested []string, raw, out model.Event) bool {
	if len(requested) == 0 || !isDependencyFulfillmentEvent(raw.Type) {
		return true
	}
	return slices.Contains(requested, out.Type)
}

func (s *Server) handleReindex(w http.ResponseWriter, _ *http.Request) {
	epoch, count, err := s.hub.Reindex()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "reindex_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"epoch":   epoch,
		"tickets": count,
	})
}

func durMS(d time.Duration) float64 {
	return math.Round(float64(d)/float64(time.Millisecond)*1000) / 1000
}

func formatServerTiming(dbDur, renderDur, totalDur time.Duration) string {
	return fmt.Sprintf("db;dur=%.2f, render;dur=%.2f, total;dur=%.2f", durMS(dbDur), durMS(renderDur), durMS(totalDur))
}

func (s *Server) logWebPerf(route, query string, dbCounts, dbList, dbFlow, dbProjects, render, total time.Duration, rows, respBytes int) {
	if s.logger == nil {
		return
	}
	if !s.opts.Verbose && total <= s.slowThreshold {
		return
	}
	s.logger.Info("web.perf",
		"route", route,
		"query", query,
		"db_counts_ms", durMS(dbCounts),
		"db_list_ms", durMS(dbList),
		"db_flow_ms", durMS(dbFlow),
		"db_projects_ms", durMS(dbProjects),
		"render_ms", durMS(render),
		"total_ms", durMS(total),
		"rows", rows,
		"bytes", respBytes,
	)
}

// recordWebPerf logs one web.perf record for an HTML page handler. Under a /v1/ui request it
// stores the arguments instead, and serveUIView logs them with the size of the JSON body.
func (s *Server) recordWebPerf(r *http.Request, route, query string, dbCounts, dbList, dbFlow, dbProjects, render, total time.Duration, rows, respBytes int) {
	if p, ok := r.Context().Value(uiPerfKey{}).(*pendingWebPerf); ok {
		*p = pendingWebPerf{
			set: true, route: route, query: query,
			dbCounts: dbCounts, dbList: dbList, dbFlow: dbFlow, dbProjects: dbProjects,
			render: render, total: total, rows: rows,
		}
		return
	}
	s.logWebPerf(route, query, dbCounts, dbList, dbFlow, dbProjects, render, total, rows, respBytes)
}

func (s *Server) handleWebBoard(w http.ResponseWriter, r *http.Request) {
	totalStart := time.Now()
	q := r.URL.Query()
	proj := strings.TrimSpace(q.Get("project"))
	status := strings.TrimSpace(q.Get("status"))
	if status == "" {
		status = "active"
	}
	kind := strings.TrimSpace(q.Get("kind"))
	priority := strings.TrimSpace(q.Get("priority"))
	severity := strings.TrimSpace(q.Get("severity"))
	topic := model.NormalizeTopic(q.Get("topic"))
	label := strings.TrimSpace(q.Get("label"))
	search := strings.TrimSpace(q.Get("q"))
	window := index.NormalizeFlowWindow(q.Get("window"))

	// Compartment/visibility gate: rows, counts, and listings only cover projects this principal
	// can discover and read; hidden items are omitted rather than redacted.
	gate := s.newWebReadGateForRequest(r)
	wa := s.newWebAggregates(gate)
	// A project the reader cannot read is treated exactly like a nonexistent one: no rows, no counts.
	projHidden := proj != "" && !slices.Contains(wa.allowed, proj)
	noRows := !wa.ok || len(wa.allowed) == 0 || projHidden

	f := index.ListFilter{Limit: 200}
	if proj != "" {
		f.Projects = []string{proj}
	} else {
		// Concourse view shows only managed boards (external feedback lives at /external).
		f.ProjectType = model.BoardTypeManaged
		f.Projects = wa.allowed
	}
	if status == "active" {
		f.Statuses = []string{"open", "triaged", "in_progress", "needs_info"}
	} else if status != "all" {
		f.Statuses = []string{status}
	}
	if kind != "" {
		f.Kinds = []string{kind}
	}
	if priority != "" {
		f.Priorities = []string{priority}
	}
	if severity != "" {
		f.Severities = []string{severity}
	}
	if topic != "" {
		f.Topics = []string{topic}
	}
	if label != "" {
		f.Labels = []string{label}
	}

	tCounts := time.Now()
	dbCountsDur := time.Since(tCounts)

	var commentsUnavailable bool
	// fetchRows applies the page cap after the authoritative per-ticket check. Conditional rules are
	// invisible to SQL, so the SQL limit is lifted whenever they can apply.
	fetchRows := func(filter index.ListFilter, capRows int) ([]web.BoardRow, int, error) {
		var out []web.BoardRow
		if wa.hasConditional {
			filter.Limit = 0
		}
		if search != "" {
			res, err := s.searchForGate(gate, search, filter)
			if err != nil {
				return nil, http.StatusBadRequest, err
			}
			for _, item := range res {
				if capRows > 0 && len(out) >= capRows {
					break
				}
				if !gate.allowsTicket(item.Ticket) {
					continue
				}
				out = append(out, web.BoardRow{
					Ticket:    gate.sanitizeTicket(item.Ticket),
					DisplayID: item.DisplayID,
					Snippet:   item.Snippet,
				})
			}
			if err := s.fillCommentCounts(out); err != nil {
				commentsUnavailable = true
			}
			return out, http.StatusOK, nil
		}
		tickets, err := s.hub.ListTickets(filter)
		if err != nil {
			return nil, http.StatusInternalServerError, err
		}
		for _, tk := range tickets {
			if capRows > 0 && len(out) >= capRows {
				break
			}
			if !gate.allowsTicket(tk) {
				continue
			}
			out = append(out, web.BoardRow{
				Ticket:    gate.sanitizeTicket(tk),
				DisplayID: tk.DisplayID(),
			})
		}
		if err := s.fillCommentCounts(out); err != nil {
			commentsUnavailable = true
		}
		return out, http.StatusOK, nil
	}

	tList := time.Now()
	var rows []web.BoardRow
	code, err := http.StatusOK, error(nil)
	if !noRows {
		rows, code, err = fetchRows(f, 200)
	}
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	if status == "open" {
		filtered := make([]web.BoardRow, 0, len(rows))
		for _, row := range rows {
			if len(row.Ticket.Targets) > 0 {
				continue
			}
			filtered = append(filtered, row)
		}
		rows = filtered
	}

	var recentlyCleared []web.BoardRow
	var recentlyClearedUnavailable bool
	if status == "active" && !noRows {
		clearedFilter := index.ListFilter{
			Projects:    f.Projects,
			ProjectType: f.ProjectType,
			Statuses:    []string{"resolved", "closed"},
			Kinds:       f.Kinds,
			Priorities:  f.Priorities,
			Severities:  f.Severities,
			Labels:      f.Labels,
			Topics:      f.Topics,
			Limit:       12,
		}
		var clearedErr error
		recentlyCleared, _, clearedErr = fetchRows(clearedFilter, 12)
		if clearedErr != nil {
			recentlyClearedUnavailable = true
			s.warnSidebar("recently cleared tickets", clearedErr)
		}
	}

	var filedByRows []web.BoardRow
	if !noRows && proj != "" && proj != model.InboxProject {
		outFilter := index.ListFilter{
			Projects:       wa.allowed,
			ExcludeProject: proj,
			ProjectType:    model.BoardTypeManaged,
			Statuses:       f.Statuses,
			Kinds:          f.Kinds,
			Priorities:     f.Priorities,
			Severities:     f.Severities,
			Labels:         f.Labels,
			Topics:         f.Topics,
			ReporterPrefix: "project:" + proj,
			Limit:          200,
		}
		filedByRows, code, err = fetchRows(outFilter, 200)
		if err != nil {
			http.Error(w, err.Error(), code)
			return
		}
	}
	dbListDur := time.Since(tList)

	// Enrich survey rows with response counts and build the Active Surveys strip.
	rawActiveSurveys := wa.surveys([]string{"open", "triaged", "in_progress", "needs_info"}, 50)
	activeSurveyTickets := make([]model.Ticket, 0, len(rawActiveSurveys))
	for _, tk := range rawActiveSurveys {
		if !gate.allowsTicket(tk) {
			continue
		}
		if tk.Draft || tk.Status == "paused" || model.IsTerminalStatusForType(model.BoardTypeManaged, tk.Status) {
			continue
		}
		activeSurveyTickets = append(activeSurveyTickets, tk)
	}
	surveyTicketIDs := make([]string, 0, len(activeSurveyTickets))
	seenSurveyID := make(map[string]bool)
	addSurveyID := func(tk model.Ticket) {
		if len(tk.Targets) > 0 && !seenSurveyID[tk.ID] {
			seenSurveyID[tk.ID] = true
			surveyTicketIDs = append(surveyTicketIDs, tk.ID)
		}
	}
	for _, tk := range activeSurveyTickets {
		addSurveyID(tk)
	}
	for _, row := range rows {
		addSurveyID(row.Ticket)
	}
	for _, row := range recentlyCleared {
		addSurveyID(row.Ticket)
	}
	for _, row := range filedByRows {
		addSurveyID(row.Ticket)
	}
	surveyComments, surveyCommentsErr := s.hub.ListCommentsForTickets(surveyTicketIDs)
	if surveyCommentsErr != nil {
		s.warnSidebar("survey comments", surveyCommentsErr)
		commentsUnavailable = true
	}
	enrichSurveyRows := func(list []web.BoardRow) {
		for i := range list {
			if len(list[i].Ticket.Targets) == 0 {
				continue
			}
			ss := model.ComputeSurveyStatus(list[i].Ticket, surveyComments[list[i].Ticket.ID])
			if ss != nil {
				list[i].SurveyResponded = len(ss.Responded)
				list[i].SurveyTotal = len(list[i].Ticket.Targets)
			}
		}
	}
	enrichSurveyRows(rows)
	enrichSurveyRows(recentlyCleared)
	enrichSurveyRows(filedByRows)

	var activeSurveys []web.ActiveSurveyStripItem
	projLower := strings.ToLower(proj)
	for _, tk := range activeSurveyTickets {
		if projHidden {
			break
		}
		isSponsor := projLower != "" && strings.EqualFold(tk.Project, projLower)
		isTarget := projLower != "" && slices.Contains(tk.Targets, projLower)
		if projLower != "" && !isSponsor && !isTarget {
			continue
		}
		ss := model.ComputeSurveyStatus(tk, surveyComments[tk.ID])
		prog := web.BuildSurveyProgress(ss)
		item := web.ActiveSurveyStripItem{
			Ticket:    tk,
			DisplayID: tk.DisplayID(),
			Progress:  prog,
			IsSponsor: isSponsor,
		}
		if projLower != "" {
			if isSponsor {
				item.TargetState = fmt.Sprintf("Sponsored · %d/%d responded", prog.RespondedCount, prog.TotalTargets)
				item.TargetStateClass = "state-sponsored"
			} else if ss != nil {
				switch {
				case slices.Contains(ss.Responded, projLower):
					item.TargetState = "Responded"
					item.TargetStateClass = "state-responded"
				case slices.Contains(ss.Acked, projLower):
					item.TargetState = "Acked"
					item.TargetStateClass = "state-acked"
				default:
					item.TargetState = "Awaiting response"
					item.TargetStateClass = "state-pending"
				}
			}
		}
		activeSurveys = append(activeSurveys, item)
	}

	// Needs You strip: the same selector, order, and read gate as GET /v1/attention?human=1. The
	// Concourse reads every readable project; a project page narrows to that project only.
	var needsYou []web.BoardRow
	var needsYouUnavailable bool
	if !noRows {
		queueProjects := wa.allowed
		if proj != "" {
			queueProjects = []string{proj}
		}
		queue, qErr := s.hub.HumanQueue(index.ListFilter{Projects: queueProjects})
		if qErr != nil {
			s.warnSidebar("needs you queue", qErr)
			needsYouUnavailable = true
		}
		for _, tk := range queue {
			if !gate.allowsTicket(tk) {
				continue
			}
			needsYou = append(needsYou, web.BoardRow{
				Ticket:    gate.sanitizeTicket(tk),
				DisplayID: tk.DisplayID(),
			})
		}
	}

	tickerRows := make([]web.BoardRow, 0, len(rows)+len(filedByRows))
	tickerRows = append(tickerRows, rows...)
	tickerRows = append(tickerRows, filedByRows...)

	tProjects := time.Now()
	selectedProj := proj
	if projHidden || !slices.Contains(wa.discoverable, proj) {
		selectedProj = ""
	}
	sidebar, bySlug := s.buildUnifiedSidebarFor(r, selectedProj, gate, wa)
	extSummary := sidebar.ExternalSummary
	projects, projectsErr := s.hub.ListProjects()
	if projectsErr != nil {
		s.warnSidebar("project list", projectsErr)
	}
	projects = slices.DeleteFunc(projects, func(slug string) bool { return !slices.Contains(wa.discoverable, slug) })
	kinds := s.hub.AllowedKinds(selectedProj)
	dbProjectsDur := time.Since(tProjects)

	tFlow := time.Now()
	fs := wa.flowStats(proj, window)
	var fsErr error
	dbFlowDur := time.Since(tFlow)

	done := fs.Resolved + fs.Closed
	inTransit := fs.InProgress + fs.Triaged
	blocked := fs.NeedsInfo + fs.HighUrgent
	flow := web.FlowOverview{
		Unavailable:      fsErr != nil,
		ActiveCount:      fs.Open + fs.Triaged + fs.InProgress + fs.NeedsInfo,
		WaitingCount:     fs.Open,
		InboxOpen:        fs.InboxOpen,
		InTransitCount:   inTransit,
		InProgressCount:  fs.InProgress,
		TriagedCount:     fs.Triaged,
		BlockedCount:     blocked,
		NeedsInfoCount:   fs.NeedsInfo,
		HighUrgentCount:  fs.HighUrgent,
		OpenBugsCount:    fs.BugOpen,
		DoneCount:        done,
		TotalCount:       fs.Total,
		WindowKey:        fs.WindowKey,
		WindowLabel:      fs.WindowLabel,
		BucketUnit:       fs.BucketUnit,
		CreatedInWindow:  fs.CreatedInWindow,
		ClearedInWindow:  fs.ClearedInWindow,
		CreatedSparkline: web.BuildSparkline(fs.CreatedBuckets, fs.BucketTimes, 160, 32),
		ClearedSparkline: web.BuildSparkline(fs.ClearedBuckets, fs.BucketTimes, 160, 32),
	}
	if fs.Total > 0 {
		flow.PctWaiting = (fs.Open * 100) / fs.Total
		flow.PctInTransit = (inTransit * 100) / fs.Total
		flow.PctBlocked = (fs.NeedsInfo * 100) / fs.Total
		flow.PctDone = (done * 100) / fs.Total
	}
	for _, wp := range fs.WaitingMost {
		flow.WaitingProjects = append(flow.WaitingProjects, web.WaitingProject{
			Project:     wp.Project,
			OpenWaiting: wp.OpenWaiting,
			TotalFiled:  wp.TotalFiled,
		})
	}

	tRender := time.Now()
	var buf bytes.Buffer
	if err := s.rendererFor(r).RenderBoard(&buf, web.BoardData{
		Sidebar:                    sidebar,
		SelectedDetail:             bySlug[selectedProj],
		Flow:                       flow,
		Projects:                   projects,
		Statuses:                   model.ValidStatuses,
		Kinds:                      kinds,
		SelectedProj:               selectedProj,
		SelectedStatus:             status,
		SelectedKind:               kind,
		SelectedPriority:           priority,
		SelectedSeverity:           severity,
		SelectedTopic:              topic,
		SelectedLabel:              label,
		SelectedWindow:             window,
		Query:                      search,
		ActiveSurveys:              activeSurveys,
		Tickets:                    rows,
		RecentlyCleared:            recentlyCleared,
		FiledByTickets:             filedByRows,
		TickerTickets:              tickerRows,
		TotalCount:                 len(rows),
		FiledByCount:               len(filedByRows),
		ExternalSummary:            extSummary,
		FlowUnavailable:            fsErr != nil,
		ExternalSummaryUnavailable: sidebar.ExternalUnavailable,
		ActiveSurveysUnavailable:   surveyCommentsErr != nil,
		CommentCountsUnavailable:   commentsUnavailable,
		ProjectsUnavailable:        projectsErr != nil,
		RecentlyClearedUnavailable: recentlyClearedUnavailable,
		NeedsYou:                   needsYou,
		NeedsYouUnavailable:        needsYouUnavailable,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderDur := time.Since(tRender)
	dbDur := dbCountsDur + dbListDur + dbFlowDur + dbProjectsDur
	totalDur := time.Since(totalStart)

	s.recordWebPerf(r, "/", r.URL.RawQuery, dbCountsDur, dbListDur, dbFlowDur, dbProjectsDur, renderDur, totalDur, len(rows)+len(filedByRows), buf.Len())

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Server-Timing", formatServerTiming(dbDur, renderDur, totalDur))
	_, _ = w.Write(buf.Bytes())
}

// fillCommentCounts sets CommentCount on rows using a comment-count query scoped to
// only the displayed ticket IDs (never the whole comments table).
func (s *Server) fillCommentCounts(rows []web.BoardRow) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]string, 0, len(rows))
	seen := make(map[string]bool, len(rows))
	for _, row := range rows {
		if !seen[row.Ticket.ID] {
			seen[row.Ticket.ID] = true
			ids = append(ids, row.Ticket.ID)
		}
	}
	counts, err := s.hub.CommentCountsForTickets(ids)
	if err != nil {
		s.warnSidebar("comment counts", err)
		return err
	}
	for i := range rows {
		rows[i].CommentCount = counts[rows[i].Ticket.ID]
	}
	return nil
}

// webOutboxCommentsChecked is the error-aware Web UI form of webAggregates.outboxComments.
// Aggregates intentionally fail closed, but rendered pages must still distinguish an empty
// collection from a failed comments or parent-ticket lookup.
// webSurveysChecked is the error-aware Web UI form of webAggregates.surveys. The aggregate
// helper intentionally fails closed, but a rendered directory must distinguish an empty survey
// collection from an index or conditional candidate read failure.
func (s *Server) webSurveysChecked(wa *webAggregates, statuses []string, limit int) ([]model.Ticket, error) {
	if wa == nil || wa.gate == nil || !wa.ok {
		return nil, errors.New("survey read policy unavailable")
	}
	if limit <= 0 {
		limit = 200
	}
	var surveys []model.Ticket
	if !wa.hasConditional {
		var err error
		surveys, err = s.hub.ListSurveysForProjects(statuses, wa.allowed, limit)
		if err != nil {
			return nil, err
		}
	} else {
		if !wa.ready() {
			return nil, errors.New("survey candidates unavailable")
		}
		for _, tk := range wa.permittedTickets() {
			if len(tk.Targets) == 0 || wa.isExternal(tk.Project) {
				continue
			}
			if len(statuses) > 0 && !slices.Contains(statuses, tk.Status) {
				continue
			}
			surveys = append(surveys, tk)
		}
		slices.SortStableFunc(surveys, func(a, b model.Ticket) int {
			if !a.UpdatedAt.Equal(b.UpdatedAt) {
				if a.UpdatedAt.After(b.UpdatedAt) {
					return -1
				}
				return 1
			}
			return strings.Compare(b.ID, a.ID)
		})
		if len(surveys) > limit {
			surveys = surveys[:limit]
		}
	}
	out := make([]model.Ticket, 0, len(surveys))
	for _, tk := range surveys {
		out = append(out, wa.gate.sanitizeTicket(tk))
	}
	return out, nil
}

func (s *Server) webOutboxCommentsChecked(wa *webAggregates) ([]model.Comment, map[string]model.Ticket, error) {
	parents := map[string]model.Ticket{}
	if wa == nil || wa.gate == nil {
		return nil, parents, errors.New("outbox read policy unavailable")
	}
	if !wa.ok {
		return nil, parents, errors.New("outbox read policy unavailable")
	}
	if len(wa.allowed) == 0 {
		return nil, parents, nil
	}
	comments, err := s.hub.ListOutboxCommentsForProjects("", wa.allowed)
	if err != nil {
		return nil, parents, err
	}
	var out []model.Comment
	var firstErr error
	cache := map[string]*model.Ticket{}
	for _, c := range comments {
		parent, seen := cache[c.TicketID]
		if !seen {
			tk, _, getErr := s.hub.GetTicket(c.TicketID, "")
			if getErr != nil {
				if firstErr == nil {
					firstErr = getErr
				}
				cache[c.TicketID] = nil
				continue
			}
			if !wa.gate.allowsTicket(tk) {
				cache[c.TicketID] = nil
				continue
			}
			parent = &tk
			cache[c.TicketID] = parent
		}
		if parent == nil {
			continue
		}
		parents[parent.ID] = wa.gate.sanitizeTicket(*parent)
		out = append(out, wa.gate.sanitizeComment(c))
	}
	return out, parents, firstErr
}

// visibleEnabledSidings builds the list from configuration, rather than relying on the GitHub
// probe to populate it. The probe reports tool/auth readiness, not project discovery authorization.
func (s *Server) visibleEnabledSidings(wa *webAggregates) []string {
	cfg := s.hub.Config()
	if cfg == nil || wa == nil {
		return []string{}
	}
	out := make([]string, 0, len(cfg.GitHubUpstream.Sidings))
	for _, slug := range cfg.GitHubUpstream.Sidings {
		slug = normalizeAPISlug(slug)
		if slug != "" && slices.Contains(wa.discoverable, slug) {
			out = append(out, slug)
		}
	}
	return out
}

// openPRActionCardsChecked is the error-aware counterpart to openPRActionCards for HTML view models.
func (s *Server) openPRActionCardsChecked(ticketID string) ([]web.PRActionCard, error) {
	actions, err := s.hub.ListPRActions(ticketID, "", "")
	if err != nil {
		return nil, err
	}
	out := make([]web.PRActionCard, 0, len(actions))
	for _, action := range actions {
		t, _, err := s.hub.GetTicket(action.TicketID, "")
		if err != nil {
			return out, err
		}
		card := web.NewPRActionCard(action, t)
		if card.Pending || card.Stale {
			out = append(out, card)
		}
	}
	return out, nil
}

func (s *Server) handleWebExternal(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	source := strings.ToLower(strings.TrimSpace(q.Get("source")))
	status := strings.TrimSpace(q.Get("status"))
	if status == "" {
		status = "open"
	}
	search := strings.TrimSpace(q.Get("q"))

	gate := s.newWebReadGateForRequest(r)
	wa := s.newWebAggregates(gate)

	allSummaries, summariesErr := s.hub.ListProjectSummaries()
	if summariesErr != nil {
		s.warnSidebar("project summaries", summariesErr)
	}
	// Discovery controls siding metadata; ticket-read controls the row and aggregate views.
	// In particular, a discoverable siding remains listed even when conditional ticket rules deny
	// every (or some) ticket in it, while its ticket counts are zeroed by projectSummaries.
	var sources []model.ProjectSummary
	for _, ps := range wa.projectSummaries(allSummaries) {
		if ps.EffectiveType() == model.BoardTypeExternal || (ps.Slug == model.InboxProject && ps.TotalCount > 0) {
			sources = append(sources, ps)
		}
	}
	// An unknown or undiscoverable ?source= is an existence-neutral empty view. Do not echo the
	// supplied slug, fall back to another siding's repository, or turn the request into the global
	// listing by blanking the selection and then continuing.
	requestedSource := source
	sourceDiscoverable := source == "" || slices.ContainsFunc(sources, func(ps model.ProjectSummary) bool { return ps.Slug == source })
	sourceTicketReadable := source == "" || gate.allowsProjectRead(source)
	if sourceDiscoverable && !sourceTicketReadable && source != "" && wa.hasConditional && wa.ready() {
		// Candidate membership is deliberately conservative: an unrelated hub-level attribute
		// rule can retain a project that is otherwise uniformly forbidden. Before exposing that
		// siding's selected metadata, prove that at least one ticket is authoritatively readable.
		sourceTicketReadable = slices.ContainsFunc(wa.permittedTickets(), func(t model.Ticket) bool {
			return strings.EqualFold(t.Project, source)
		})
	}
	sourceSelectionAllowed := sourceDiscoverable && sourceTicketReadable
	if !sourceSelectionAllowed {
		// A discoverable but uniformly unreadable siding is still present in the general source list,
		// but selecting it must be indistinguishable from selecting an unknown siding.
		source = ""
	}

	var rows []web.BoardRow
	if sourceSelectionAllowed && len(wa.allowed) > 0 {
		scope := wa.allowed
		if source != "" {
			scope = []string{source}
		}
		f := index.ListFilter{
			ProjectType: model.BoardTypeExternal,
			Projects:    scope,
			Limit:       200,
		}
		if wa.hasConditional {
			// Conditional rules are applied per ticket, so the SQL cap must not apply first.
			f.Limit = 0
		}
		if status != "all" {
			f.Statuses = []string{status}
		}

		if search != "" {
			res, err := s.searchForGate(gate, search, f)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			for _, item := range res {
				if len(rows) >= 200 {
					break
				}
				if !gate.allowsTicket(item.Ticket) {
					continue
				}
				rows = append(rows, web.BoardRow{
					Ticket:    gate.sanitizeTicket(item.Ticket),
					DisplayID: item.DisplayID,
					Snippet:   item.Snippet,
				})
			}
		} else {
			tickets, err := s.hub.ListTickets(f)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			for _, tk := range tickets {
				if len(rows) >= 200 {
					break
				}
				if !gate.allowsTicket(tk) {
					continue
				}
				tk = gate.sanitizeTicket(tk)
				rows = append(rows, web.BoardRow{
					Ticket:    tk,
					DisplayID: tk.DisplayID(),
				})
			}
		}
	}

	commentsUnavailable := s.fillCommentCounts(rows) != nil
	bt, _ := model.LookupBoardType(model.BoardTypeExternal)
	ghStatus := s.probeGitHubStatus(r.Context(), "")
	ghStatus.EnabledSidings = s.visibleEnabledSidings(wa)

	var selectedSidingRepo string
	var missingRepoSidings []model.ProjectSummary
	var firstSidingRepo string
	for _, ps := range sources {
		if ps.Slug == model.InboxProject {
			continue
		}
		repo := strings.TrimSpace(ps.Repo)
		if firstSidingRepo == "" && repo != "" {
			firstSidingRepo = repo
		}
		if sourceSelectionAllowed && source != "" && ps.Slug == source {
			selectedSidingRepo = repo
		}
		if ps.EffectiveType() == model.BoardTypeExternal && repo == "" {
			if sourceSelectionAllowed && (source == "" || ps.Slug == source) {
				missingRepoSidings = append(missingRepoSidings, ps)
			}
		}
	}
	fallbackRepo := selectedSidingRepo
	if fallbackRepo == "" && requestedSource == "" {
		fallbackRepo = firstSidingRepo
	}
	fallbackURL := githubsync.PrefilledIssueURL(fallbackRepo, "", "")

	extSidebar, _ := s.buildUnifiedSidebarFor(r, "", gate, wa)
	extSummary := extSidebar.ExternalSummary
	summaryUnavailable := extSidebar.ExternalUnavailable

	var buf bytes.Buffer
	if err := s.rendererFor(r).RenderExternal(&buf, web.ExternalData{
		Sidebar:                  extSidebar,
		SourcesUnavailable:       summariesErr != nil,
		Sources:                  sources,
		SelectedSource:           source,
		SelectedStatus:           status,
		Query:                    search,
		Statuses:                 bt.Statuses,
		Tickets:                  rows,
		Summary:                  extSummary,
		SummaryUnavailable:       summaryUnavailable,
		CommentCountsUnavailable: commentsUnavailable,
		ActiveSurveyUnavailable:  extSidebar.ActiveSurveyUnavailable,
		ActiveSurveyCount:        extSidebar.ActiveSurveyCount,
		GitHubStatus:             &ghStatus,
		SelectedSidingRepo:       selectedSidingRepo,
		MissingRepoSidings:       missingRepoSidings,
		FallbackIssueURL:         fallbackURL,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleWebTicket(w http.ResponseWriter, r *http.Request) {
	totalStart := time.Now()

	// Hidden tickets share the uniform not-found response with genuinely missing IDs.
	gate := s.newWebReadGateForRequest(r)
	wa := s.newWebAggregates(gate)
	if !gate.ticketIDReadable(r.PathValue("id")) {
		http.NotFound(w, r)
		return
	}
	tList := time.Now()
	t, comments, err := s.hub.GetTicket(r.PathValue("id"), "")
	dbListDur := time.Since(tList)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Survey membership is decided on the stored ticket; the view receives the sanitized copy.
	hasTargets := len(t.Targets) > 0
	t = gate.sanitizeTicket(t)
	sanitizedComments := make([]model.Comment, 0, len(comments))
	for _, c := range comments {
		sanitizedComments = append(sanitizedComments, gate.sanitizeComment(c))
	}
	comments = sanitizedComments

	tProjects := time.Now()
	allSummaries, summariesErr := s.hub.ListProjectSummaries()
	if summariesErr != nil {
		s.warnSidebar("project summaries", summariesErr)
	}
	summaries := wa.projectSummaries(allSummaries)
	dbProjectsDur := time.Since(tProjects)

	tCounts := time.Now()
	outgoingCounts := wa.outgoingCounts()
	var outErr error
	sideCounts, _ := s.buildUnifiedSidebarFor(r, t.Project, gate, wa)
	var followups []model.Ticket
	var followupsErr error
	if hasTargets {
		followups = wa.surveyFollowups(t.ID)
	}
	var fromSurvey *model.Ticket
	var fromSurveyErr error
	if surveyRef := strings.TrimSpace(t.Context["survey"]); surveyRef != "" && gate.ticketIDReadable(surveyRef) {
		if st, _, gerr := s.hub.GetTicket(surveyRef, ""); gerr != nil {
			fromSurveyErr = gerr
			s.warnSidebar("from-survey ticket", gerr)
		} else if gate.allowsTicket(st) {
			st = gate.sanitizeTicket(st)
			fromSurvey = &st
		}
	}
	dependsOnRefs, blocksRefs, depErr := s.hub.DependencySummaries(t.ID)
	if depErr != nil {
		s.warnSidebar("dependency summaries", depErr)
	}
	dependsOnRefs = slices.DeleteFunc(dependsOnRefs, func(ref model.DependencyRef) bool { return !gate.ticketIDReadable(ref.ID) })
	blocksRefs = slices.DeleteFunc(blocksRefs, func(ref model.DependencyRef) bool { return !gate.ticketIDReadable(ref.ID) })
	// The diagram uses the same policy-filtered read as GET /v1/tickets/{id}/graph (TG-D11).
	graphCursor := r.URL.Query().Get("graph_cursor")
	if graphCursor != "" {
		if canon, _, _, perr := model.ParseTicketID(graphCursor); perr != nil || canon != graphCursor {
			graphCursor = ""
		}
	}
	graph, graphErr := buildTicketGraph(gate, t.ID, "both", graphMaxLimit, graphCursor)
	if graphErr != nil {
		s.warnSidebar("dependency graph", graphErr)
	}
	var graphPtr *model.TicketGraph
	if graphErr == nil {
		graphPtr = &graph
	}
	// One-level expansion of a direct neighbour (TG-10): its own links are read through the same gate.
	graphExpand := r.URL.Query().Get("graph_expand")
	if graphExpand != "" {
		if canon, _, _, perr := model.ParseTicketID(graphExpand); perr != nil || canon != graphExpand {
			graphExpand = ""
		}
	}
	var expansion *model.TicketGraph
	expandUnavailable := false
	if graphExpand != "" && graphErr == nil && graphExpand != t.ID {
		exp, expErr := buildTicketGraph(gate, graphExpand, "both", graphMaxLimit, "")
		if expErr != nil {
			expandUnavailable = true
			s.warnSidebar("dependency graph expansion", expErr)
		} else {
			expansion = &exp
		}
	}
	dbCountsDur := time.Since(tCounts)

	var dbFlowDur time.Duration

	ghStatus := s.probeGitHubStatus(r.Context(), t.Project)
	ghStatus.EnabledSidings = slices.DeleteFunc(ghStatus.EnabledSidings, func(sd string) bool { return !slices.Contains(wa.discoverable, sd) })
	prActions, prActionsErr := s.openPRActionCardsChecked(t.ID)
	if prActionsErr != nil {
		s.warnSidebar("PR actions", prActionsErr)
	}

	tRender := time.Now()
	var buf bytes.Buffer
	if err := s.rendererFor(r).RenderTicketDetail(&buf, t, comments, summaries, outgoingCounts, web.TicketRenderOptions{
		PRActions:               prActions,
		PRActionsUnavailable:    prActionsErr != nil,
		Sidebar:                 &sideCounts,
		SummariesUnavailable:    summariesErr != nil,
		OutgoingUnavailable:     outErr != nil,
		FollowupsUnavailable:    followupsErr != nil,
		FromSurveyUnavailable:   fromSurveyErr != nil,
		DependenciesUnavailable: depErr != nil,
		ActiveSurveyCount:       sideCounts.ActiveSurveyCount,
		OutboxCount:             sideCounts.OutboxCount,
		Followups:               followups,
		FromSurvey:              fromSurvey,
		DependsOnRefs:           dependsOnRefs,
		BlocksRefs:              blocksRefs,
		Graph:                   graphPtr,
		GraphUnavailable:        graphErr != nil,
		GraphCursor:             graphCursor,
		GraphExpand:             graphExpand,
		GraphExpansion:          expansion,
		GraphExpandUnavailable:  expandUnavailable,
		GitHubStatus:            &ghStatus,
		HumanAuthenticated:      s.hasAdminHumanSession(r),
		HumanAuthOrigin:         requestOrigin(r),
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderDur := time.Since(tRender)
	dbDur := dbCountsDur + dbListDur + dbFlowDur + dbProjectsDur
	totalDur := time.Since(totalStart)

	s.recordWebPerf(r, "/tickets/{id}", r.URL.RawQuery, dbCountsDur, dbListDur, dbFlowDur, dbProjectsDur, renderDur, totalDur, len(comments), buf.Len())

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Server-Timing", formatServerTiming(dbDur, renderDur, totalDur))
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleWebSurveys(w http.ResponseWriter, r *http.Request) {
	status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status")))
	switch status {
	case "active", "paused", "completed", "all":
	default:
		status = "active"
	}

	totalStart := time.Now()
	tDB := time.Now()
	// Surveys are read-filtered before any count, so hidden surveys never affect the tallies.
	gate := s.newWebReadGateForRequest(r)
	wa := s.newWebAggregates(gate)
	allSurveys, surveysErr := s.webSurveysChecked(wa, nil, 200)
	if surveysErr != nil {
		http.Error(w, "surveys unavailable", http.StatusServiceUnavailable)
		return
	}
	sidebar, _ := s.buildUnifiedSidebarFor(r, "", gate, wa)
	sidebar.SurveysActive = true

	var activeCount, pausedCount, completedCount int
	var filtered []model.Ticket
	for _, tk := range allSurveys {
		isTerminal := model.IsTerminalStatusForType(model.BoardTypeManaged, tk.Status)
		isPaused := !isTerminal && (tk.Status == "paused" || tk.Draft)
		switch {
		case isTerminal:
			completedCount++
		case isPaused:
			pausedCount++
		default:
			activeCount++
		}
		switch status {
		case "active":
			if !isTerminal && !isPaused {
				filtered = append(filtered, tk)
			}
		case "paused":
			if isPaused {
				filtered = append(filtered, tk)
			}
		case "completed":
			if isTerminal {
				filtered = append(filtered, tk)
			}
		case "all":
			filtered = append(filtered, tk)
		}
	}

	surveyIDs := make([]string, len(filtered))
	for i, tk := range filtered {
		surveyIDs[i] = tk.ID
	}
	commentsByTicket, commentsErr := s.hub.ListCommentsForTickets(surveyIDs)
	if commentsErr != nil {
		s.warnSidebar("survey comments", commentsErr)
	}

	items := make([]web.SurveyListItem, 0, len(filtered))
	for _, tk := range filtered {
		ss := model.ComputeSurveyStatus(tk, commentsByTicket[tk.ID])
		prog := web.BuildSurveyProgress(ss)
		preview := tk.Targets
		collapse := len(tk.Targets) > 12
		remaining := 0
		if collapse {
			preview = tk.Targets[:8]
			remaining = len(tk.Targets) - 8
		}
		items = append(items, web.SurveyListItem{
			Ticket:           tk,
			DisplayID:        tk.DisplayID(),
			SurveyStatus:     ss,
			Progress:         prog,
			PreviewTargets:   preview,
			CollapseTargets:  collapse,
			RemainingTargets: remaining,
		})
	}

	dbDur := time.Since(tDB)

	tRender := time.Now()
	var buf bytes.Buffer
	if err := s.rendererFor(r).RenderSurveys(&buf, web.SurveysData{
		Sidebar:             sidebar,
		SelectedStatus:      status,
		ActiveCount:         activeCount,
		PausedCount:         pausedCount,
		CompletedCount:      completedCount,
		AllCount:            len(allSurveys),
		Surveys:             items,
		CommentsUnavailable: commentsErr != nil,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderDur := time.Since(tRender)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Server-Timing", formatServerTiming(dbDur, renderDur, time.Since(totalStart)))
	_, _ = w.Write(buf.Bytes())
}

func sanitizeRedirectPath(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, `/\`) {
		return fallback
	}
	return raw
}

func (s *Server) handleWebOutbox(w http.ResponseWriter, r *http.Request) {
	totalStart := time.Now()
	tDB := time.Now()

	// Scoped readers (named consumers, scoped tokens) see only comments, tickets, proposals,
	// PR actions, and counts within their readable projects and boundaries.
	gate := s.newWebReadGateForRequest(r)
	wa := s.newWebAggregates(gate)

	data := s.outboxPageData(wa)
	sidebar, _ := s.buildUnifiedSidebarFor(r, "", gate, wa)
	sidebar.OutboxActive = true
	data.Sidebar = sidebar
	data.CommentsUnavailable = data.CommentsUnavailable || sidebar.OutboxUnavailable
	data.HumanAuthenticated = sidebar.HumanAuthenticated

	dbDur := time.Since(tDB)
	tRender := time.Now()
	var buf bytes.Buffer
	if err := s.rendererFor(r).RenderOutbox(&buf, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	renderDur := time.Since(tRender)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Server-Timing", formatServerTiming(dbDur, renderDur, time.Since(totalStart)))
	_, _ = w.Write(buf.Bytes())
}

// outboxGateLifecycleStates are the lifecycle states that create an Outbox gate decision.
var outboxGateLifecycleStates = []string{"quarantined", "awaiting_build_approval", "awaiting_outbox"}

// outboxSelection is the set of pending Outbox decisions readable by one request. It is selected
// once per request (memoized on webAggregates) and shared by the Outbox page and the sidebar badge,
// so both always count the same decisions. It holds records only: no markup is rendered here.
// Gate tickets are selected by lifecycle state in the index before any limit, so terminal or
// unrelated tickets cannot push a pending decision out of view.
type outboxSelection struct {
	comments     []model.Comment
	parents      map[string]model.Ticket
	commentsErr  error
	summaries    map[string]model.ProjectSummary
	summariesErr error

	quarantined   []model.Ticket
	buildApproval []model.Ticket
	skipOutbox    []model.Ticket
	ticketsErr    error

	proposals    []model.PolicyProposal
	proposalsErr error

	bridge    []web.OutboxBridgeItem
	bridgeErr error

	prActions    []web.PRActionCard
	prActionsErr error

	// buildRequests maps a gate ticket ID to its pending build judgment request (attached to the card).
	buildRequests   map[string]*model.JudgmentRequest
	designJudgments []web.OutboxJudgmentItem
	judgmentErr     error
}

// pendingCount is the number of pending decisions the Outbox page lists.
func (sel *outboxSelection) pendingCount() int {
	return len(sel.comments) + len(sel.quarantined) + len(sel.buildApproval) + len(sel.skipOutbox) +
		len(sel.proposals) + len(sel.bridge) + len(sel.prActions) + len(sel.designJudgments)
}

// outboxSelectionFor returns the request's pending Outbox selection, computing it once.
func (s *Server) outboxSelectionFor(wa *webAggregates) *outboxSelection {
	if wa.outbox != nil {
		return wa.outbox
	}
	gate := wa.gate
	sel := &outboxSelection{
		proposals: []model.PolicyProposal{},
		bridge:    []web.OutboxBridgeItem{},
		prActions: []web.PRActionCard{},
	}

	outboxComments, parents, commentsErr := s.webOutboxCommentsChecked(wa)
	if commentsErr != nil {
		s.warnSidebar("outbox comments", commentsErr)
	}
	sel.commentsErr = commentsErr
	sel.parents = parents
	for _, c := range outboxComments {
		if _, ok := parents[c.TicketID]; ok {
			sel.comments = append(sel.comments, c)
		}
	}

	allSummaries, summariesErr := s.hub.ListProjectSummaries()
	if summariesErr != nil {
		s.warnSidebar("project summaries", summariesErr)
	}
	sel.summariesErr = summariesErr
	sel.summaries = make(map[string]model.ProjectSummary, len(allSummaries))
	for _, ps := range wa.projectSummaries(allSummaries) {
		sel.summaries[ps.Slug] = ps
	}

	// Gate tickets are drawn from the ticket-read candidate set before any cap, so conditional
	// rules cannot starve readable tickets behind hidden ones.
	var allTickets []model.Ticket
	var ticketsErr error
	if wa.ok && len(wa.allowed) > 0 {
		if wa.hasConditional {
			if wa.ready() {
				for _, tk := range wa.permittedTickets() {
					if tk.Kind != model.KindRoadmap {
						allTickets = append(allTickets, tk)
					}
				}
			} else {
				ticketsErr = errors.New("conditional outbox ticket query failed")
			}
		} else {
			allTickets, ticketsErr = s.hub.ListTickets(index.ListFilter{Projects: wa.allowed, LifecycleStates: outboxGateLifecycleStates})
		}
	} else if gate != nil && gate.loadErr {
		ticketsErr = errors.New("outbox read policy unavailable")
	}
	sel.ticketsErr = ticketsErr
	if ticketsErr != nil {
		s.warnSidebar("outbox gate tickets", ticketsErr)
	} else {
		outboxCommentTickets := make(map[string]bool, len(sel.comments))
		for _, c := range sel.comments {
			outboxCommentTickets[sel.parents[c.TicketID].ID] = true
		}
		for _, tk := range allTickets {
			if !gate.allowsTicket(tk) {
				continue
			}
			tk = gate.sanitizeTicket(tk)
			switch tk.LifecycleState {
			case "quarantined":
				if !model.IsTerminalStatus(tk.Status) {
					sel.quarantined = append(sel.quarantined, tk)
				}
			case "awaiting_build_approval":
				sel.buildApproval = append(sel.buildApproval, tk)
			case "awaiting_outbox":
				if !outboxCommentTickets[tk.ID] {
					sel.skipOutbox = append(sel.skipOutbox, tk)
				}
			}
		}
	}

	rawProposals, proposalsErr := s.hub.ListPolicyProposals(model.PolicyProposalPending)
	if proposalsErr != nil {
		s.warnSidebar("policy proposals", proposalsErr)
	}
	sel.proposalsErr = proposalsErr
	for _, p := range rawProposals {
		if !gate.proposalReadable(p.Project) || (p.Project == "" && gate.bound != nil) {
			continue
		}
		sel.proposals = append(sel.proposals, p)
	}

	rawBridge, bridgeErr := s.hub.ListBridgeOutbox("")
	if bridgeErr != nil {
		s.warnSidebar("bridge outbox", bridgeErr)
	} else {
		for _, it := range rawBridge {
			if it.Status != model.BridgeOutboxPending && it.Status != model.BridgeOutboxFailed {
				continue
			}
			locals, ok := s.bridgeOutboxVisible(gate, it)
			if !ok {
				continue
			}
			payloadReadable := true
			for _, payloadTicket := range it.Payload.Tickets {
				tk, _, err := s.hub.GetTicket(payloadTicket.RemoteID, "")
				if err != nil || !gate.allowsTicket(tk) {
					payloadReadable = false
					break
				}
			}
			if !payloadReadable {
				continue
			}
			sel.bridge = append(sel.bridge, web.OutboxBridgeItem{
				Item:          it,
				LocalProjects: locals,
				TicketCount:   len(it.Payload.Tickets),
			})
		}
	}
	sel.bridgeErr = bridgeErr

	allPRActions, prActionsErr := s.openPRActionCardsChecked("")
	if prActionsErr != nil {
		s.warnSidebar("PR actions", prActionsErr)
	}
	sel.prActionsErr = prActionsErr
	for _, card := range allPRActions {
		if gate.ticketIDReadable(card.TicketID) {
			sel.prActions = append(sel.prActions, card)
		}
	}

	s.selectPendingJudgments(wa, sel)

	wa.outbox = sel
	return sel
}

// selectPendingJudgments fills the judgment part of the selection. A pending build request attaches
// to its Gate 3 card (already counted there); a pending design request is its own counted item.
// Requests on tickets the gate cannot read are dropped, and requesters the gate cannot discover are
// withheld.
func (s *Server) selectPendingJudgments(wa *webAggregates, sel *outboxSelection) {
	sel.buildRequests = map[string]*model.JudgmentRequest{}
	sel.designJudgments = []web.OutboxJudgmentItem{}
	gate := wa.gate
	if !wa.ok {
		if gate != nil && gate.loadErr {
			sel.judgmentErr = errors.New("outbox read policy unavailable")
		}
		return
	}
	if len(wa.allowed) == 0 {
		return
	}
	pending, err := s.hub.ListPendingJudgmentRequests(wa.allowed)
	if err != nil {
		sel.judgmentErr = err
		s.warnSidebar("judgment requests", err)
		return
	}
	for _, p := range pending {
		tk, _, gerr := s.hub.GetTicket(p.TicketID, "")
		if gerr != nil || tk.Kind == model.KindRoadmap || !gate.allowsTicket(tk) {
			continue
		}
		rec := p.Request
		if !gate.refReadable(refActor, rec.Requester) {
			rec.Requester = ""
		}
		tk = gate.sanitizeTicket(tk)
		switch rec.Action {
		case model.JudgmentActionBuild:
			if tk.LifecycleState == "awaiting_build_approval" {
				if _, dup := sel.buildRequests[tk.ID]; !dup {
					r := rec
					sel.buildRequests[tk.ID] = &r
				}
			}
		case model.JudgmentActionDesign:
			sel.designJudgments = append(sel.designJudgments, web.OutboxJudgmentItem{
				Ticket:    tk,
				DisplayID: tk.DisplayID(),
				Request:   rec,
			})
		}
	}
}

// outboxGateTicket renders one gate ticket card for the Outbox page.
func (s *Server) outboxGateTicket(sel *outboxSelection, tk model.Ticket) web.OutboxGateTicket {
	var repo string
	var meta map[string]string
	if ps, ok := sel.summaries[tk.Project]; ok {
		repo = ps.Repo
		meta = ps.Metadata
	}
	lctx := web.ResolveLinkContext(tk.Project, repo, meta, s.opts.LinkConfig)
	var extKey, extURL, extKind string
	if tk.ExternalRef != nil {
		extKey = tk.ExternalRef.Key
		extURL = tk.ExternalRef.URL
		switch strings.ToLower(strings.TrimSpace(tk.ExternalRef.Kind)) {
		case "pr":
			extKind = "PR"
		case "issue":
			extKind = "Issue"
		}
	}
	return web.OutboxGateTicket{
		Ticket:              tk,
		DisplayID:           tk.DisplayID(),
		BodyHTML:            s.web.RenderMarkdown(tk.Body, lctx),
		ExternalKey:         extKey,
		ExternalURL:         extURL,
		ExternalKind:        extKind,
		PendingBuildRequest: sel.buildRequests[tk.ID],
	}
}

// outboxPageData renders the Outbox page's cards from the shared pending selection.
func (s *Server) outboxPageData(wa *webAggregates) web.OutboxData {
	sel := s.outboxSelectionFor(wa)

	items := make([]web.OutboxItem, 0, len(sel.comments))
	for _, c := range sel.comments {
		tk := sel.parents[c.TicketID]
		var repo string
		var meta map[string]string
		if ps, ok := sel.summaries[tk.Project]; ok {
			repo = ps.Repo
			meta = ps.Metadata
		}
		lctx := web.ResolveLinkContext(tk.Project, repo, meta, s.opts.LinkConfig)

		var extKey, extURL, extKind string
		var canClose bool
		if tk.ExternalRef != nil {
			extKey = tk.ExternalRef.Key
			extURL = tk.ExternalRef.URL
			switch strings.ToLower(strings.TrimSpace(tk.ExternalRef.Kind)) {
			case "pr":
				extKind = "PR"
			case "issue":
				extKind = "Issue"
				canClose = tk.IsGitHub()
			}
		}

		items = append(items, web.OutboxItem{
			Ticket:        tk,
			DisplayID:     tk.DisplayID(),
			Comment:       c,
			BodyHTML:      s.web.RenderMarkdown(c.Body, lctx),
			ExternalKey:   extKey,
			ExternalURL:   extURL,
			ExternalKind:  extKind,
			IsFailed:      c.ExternalState == model.ExternalStateFailed,
			CanCloseIssue: canClose,
		})
	}

	gateCards := func(tks []model.Ticket) []web.OutboxGateTicket {
		var out []web.OutboxGateTicket
		for _, tk := range tks {
			out = append(out, s.outboxGateTicket(sel, tk))
		}
		return out
	}

	proposals := make([]web.OutboxProposalItem, 0, len(sel.proposals))
	for _, p := range sel.proposals {
		var changesJSON string
		if len(p.Changes) > 0 {
			if b, jerr := json.MarshalIndent(p.Changes, "", "  "); jerr == nil {
				changesJSON = string(b)
			}
		}
		proposals = append(proposals, web.OutboxProposalItem{
			Proposal:    p,
			ChangesJSON: changesJSON,
		})
	}

	return web.OutboxData{
		CommentsUnavailable:         sel.commentsErr != nil,
		TicketsUnavailable:          sel.ticketsErr != nil || sel.summariesErr != nil,
		ProposalsUnavailable:        sel.proposalsErr != nil,
		BridgeUnavailable:           sel.bridgeErr != nil,
		PRActionsUnavailable:        sel.prActionsErr != nil,
		JudgmentRequestsUnavailable: sel.judgmentErr != nil,
		Items:                       items,
		DesignJudgmentItems:         sel.designJudgments,
		QuarantinedItems:            gateCards(sel.quarantined),
		BuildApprovalItems:          gateCards(sel.buildApproval),
		SkipOutboxItems:             gateCards(sel.skipOutbox),
		PolicyProposals:             proposals,
		BridgeOutboxItems:           sel.bridge,
		PRActions:                   sel.prActions,
		TotalPending:                sel.pendingCount(),
	}
}

func (s *Server) handleWebOutboxApprove(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	ticketID := r.PathValue("ticket")
	cid := r.PathValue("cid")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	if !s.newWebReadGateForRequest(r).ticketIDReadable(ticketID) {
		writeUIMutationError(w, r, http.StatusNotFound, "not found")
		return
	}

	var bodyPtr *string
	if r.PostForm.Has("body") {
		b := r.PostForm.Get("body")
		bodyPtr = &b
	}

	actor := "human"
	if s.opts.TrustActorHeader {
		if hdr := strings.TrimSpace(r.Header.Get("X-Actor")); hdr != "" {
			actor = hdr
		}
	}

	var closeIssueOverride *bool
	if r.PostForm.Has("close_issue_present") || r.PostForm.Has("close_issue") {
		closeIssueVal := strings.TrimSpace(r.PostFormValue("close_issue"))
		v := closeIssueVal == "1" || strings.EqualFold(closeIssueVal, "true") || strings.EqualFold(closeIssueVal, "on")
		closeIssueOverride = &v
	}

	_, _, err := s.hub.ApproveOutboxComment(r.Context(), ticketID, cid, hub.ApproveOutboxCommentInput{
		Body:               bodyPtr,
		Actor:              actor,
		CloseIssueOverride: closeIssueOverride,
	})
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeUIMutationError(w, r, http.StatusNotFound, err.Error())
		case errors.Is(err, hub.ErrOutboxConflict):
			writeUIMutationError(w, r, http.StatusConflict, err.Error())
		case strings.Contains(err.Error(), "publish comment:"), strings.Contains(err.Error(), "close issue:"):
			writeUIMutationError(w, r, http.StatusBadGateway, err.Error())
		default:
			writeUIMutationError(w, r, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

func (s *Server) handleWebOutboxReject(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	ticketID := r.PathValue("ticket")
	cid := r.PathValue("cid")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	if !s.newWebReadGateForRequest(r).ticketIDReadable(ticketID) {
		writeUIMutationError(w, r, http.StatusNotFound, "not found")
		return
	}

	actor := "human"
	if s.opts.TrustActorHeader {
		if hdr := strings.TrimSpace(r.Header.Get("X-Actor")); hdr != "" {
			actor = hdr
		}
	}

	_, _, err := s.hub.RejectOutboxComment(ticketID, cid, hub.RejectOutboxCommentInput{
		Actor: actor,
	})
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeUIMutationError(w, r, http.StatusNotFound, err.Error())
		case errors.Is(err, hub.ErrOutboxConflict):
			writeUIMutationError(w, r, http.StatusConflict, err.Error())
		default:
			writeUIMutationError(w, r, http.StatusBadRequest, err.Error())
		}
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

var githubRepoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

func isHumanActor(actor string) bool {
	a := strings.ToLower(strings.TrimSpace(actor))
	if a == "" {
		return false
	}
	if model.CanonicalProject(a) != "" {
		return false
	}
	if strings.HasSuffix(a, "/agent") || a == "agent" {
		return false
	}
	return true
}

// ghProbeTTL bounds how often a page load re-runs `gh --version` and `gh auth status`
// once gh is installed and authenticated. The auth check calls the GitHub API, so doing it
// per page view spent the same quota the poller needs. Only a healthy result is cached:
// while gh is missing or unauthenticated every load re-probes, so the "Re-check" path
// shows a fix immediately.
const ghProbeTTL = 5 * time.Minute

type ghProbeCache struct {
	mu       sync.Mutex
	at       time.Time
	enabled  bool
	readOnly bool
	st       githubsync.GitHubStatus
}

// probeGitHubStatus reports gh readiness. A non-empty siding evaluates upstream opt-in for that
// siding (legacy global enabled or siding membership); an empty siding keeps the global check.
func (s *Server) probeGitHubStatus(ctx context.Context, siding string) githubsync.GitHubStatus {
	runner := s.opts.GitHubRunner
	if runner == nil {
		runner = githubsync.ExecRunner{}
	}
	cfg := s.hub.Config()
	enabled := cfg != nil && cfg.GitHubUpstream.Enabled
	if siding != "" {
		enabled = cfg != nil && cfg.GitHubUpstream.IsSidingEnabled(siding)
	}

	c := &s.ghProbe
	c.mu.Lock()
	if !c.at.IsZero() && c.st.GHInstalled && c.st.GHAuthenticated && time.Since(c.at) < ghProbeTTL && c.enabled == enabled && c.readOnly == s.opts.ReadOnly {
		st := c.st
		c.mu.Unlock()
		return withRateLimit(st)
	}
	c.mu.Unlock()

	st := githubsync.ProbeStatus(ctx, runner, enabled, s.opts.ReadOnly)
	c.mu.Lock()
	c.at, c.enabled, c.readOnly, c.st = time.Now(), enabled, s.opts.ReadOnly, st
	c.mu.Unlock()
	return withRateLimit(st)
}

// withRateLimit attaches the poller's live quota, when it has one, to a status.
func withRateLimit(st githubsync.GitHubStatus) githubsync.GitHubStatus {
	rl := githubsync.CurrentRateLimit()
	st.RateLimit = &rl
	return st
}

func (s *Server) handleGitHubStatus(w http.ResponseWriter, r *http.Request) {
	siding := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("siding")))
	gate := s.newWebReadGateForRequest(r)
	if siding != "" && !gate.allowsProjectDiscover(siding) {
		writeError(w, http.StatusNotFound, "not_found", "siding not found")
		return
	}
	st := s.probeGitHubStatus(r.Context(), siding)
	st.Siding = siding
	if cfg := s.hub.Config(); cfg != nil {
		for _, sd := range cfg.GitHubUpstream.Sidings {
			if gate.allowsProjectDiscover(sd) {
				st.EnabledSidings = append(st.EnabledSidings, sd)
			}
		}
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleUpstreamTicket(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Repo       string `json:"repo"`
		Title      string `json:"title"`
		Body       string `json:"body"`
		ApprovedBy string `json:"approved_by"`
	}
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		if err := r.ParseForm(); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_form", err.Error())
			return
		}
		req.Repo = r.PostFormValue("repo")
		req.Title = r.PostFormValue("title")
		req.Body = r.PostFormValue("body")
		req.ApprovedBy = r.PostFormValue("approved_by")
	} else {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
			return
		}
	}

	if ts, ok := r.Context().Value(tokenScopeKey).(tokenScope); ok && len(ts.bound) > 0 {
		writeError(w, http.StatusForbidden, "human_required", "upstream issue creation requires a human actor")
		return
	}
	hdrActor := strings.TrimSpace(r.Header.Get("X-Actor"))
	if hdrActor != "" && !isHumanActor(hdrActor) {
		writeError(w, http.StatusForbidden, "human_required", "upstream issue creation requires a human actor")
		return
	}

	approvedBy := strings.TrimSpace(req.ApprovedBy)
	if approvedBy == "" {
		approvedBy = hdrActor
	}
	if approvedBy == "" && s.hasAdminHumanSession(r) {
		approvedBy = "human:browser"
	}
	if approvedBy == "" {
		writeError(w, http.StatusBadRequest, "missing_approved_by", "approved_by or human X-Actor header is required")
		return
	}
	if !isHumanActor(approvedBy) {
		writeError(w, http.StatusForbidden, "human_required", "upstream issue creation requires a human actor")
		return
	}

	id := r.PathValue("id")
	scope, ok := s.checkTicketInScope(w, r, id)
	if !ok {
		return
	}

	ticket, comment, err := s.hub.UpstreamTicket(r.Context(), id, hub.UpstreamTicketInput{
		Repo:         req.Repo,
		Title:        req.Title,
		Body:         req.Body,
		ApprovedBy:   approvedBy,
		ScopeProject: scope,
	})
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			writeError(w, http.StatusNotFound, "not_found", err.Error())
		case errors.Is(err, hub.ErrUpstreamDisabled):
			writeError(w, http.StatusForbidden, "upstream_disabled", err.Error())
		case errors.Is(err, hub.ErrUpstreamConflict):
			writeError(w, http.StatusConflict, "conflict", err.Error())
		case errors.Is(err, hub.ErrUpstreamNotEligible):
			writeError(w, http.StatusBadRequest, "not_eligible", err.Error())
		case strings.Contains(err.Error(), "create upstream issue:"):
			writeError(w, http.StatusBadGateway, "upstream_failed", err.Error())
		default:
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		}
		return
	}
	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") && !prefersJSON(r) {
		redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/tickets/"+ticket.DisplayID())
		http.Redirect(w, r, redirectTarget, http.StatusSeeOther)
		return
	}
	gate := s.newReadGateForRequest(r)
	ticket = gate.redactRequest(ticket)
	comment = gate.redactResponse(comment)
	writeJSON(w, http.StatusOK, map[string]any{
		"ticket":  ticket,
		"comment": comment,
	})
}

func (s *Server) handleWebGitHubEnable(w http.ResponseWriter, r *http.Request) {
	if s.scopeProject(r) != "" {
		writeUIMutationError(w, r, http.StatusForbidden, "github enable is host-wide and not available to project-scoped requests")
		return
	}
	if strings.TrimSpace(s.opts.ConfigPath) == "" {
		writeUIMutationError(w, r, http.StatusInternalServerError, "config path is not configured")
		return
	}
	_ = r.ParseForm()
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/sidings")

	updatedCfg, err := config.EnableGitHubUpstream(s.opts.ConfigPath)
	if err != nil {
		writeUIMutationError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	s.hub.SetConfig(updatedCfg)
	if uiJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":         updatedCfg.GitHubUpstream.Enabled,
			"github_upstream": updatedCfg.GitHubUpstream,
		})
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

func (s *Server) handleWebSidingRepo(w http.ResponseWriter, r *http.Request) {
	slug := strings.ToLower(strings.TrimSpace(r.PathValue("slug")))
	if !s.newWebReadGateForRequest(r).allowsProjectDiscover(slug) {
		writeUIMutationError(w, r, http.StatusNotFound, "not_found")
		return
	}
	var repo, redirectRaw string
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "application/json") {
		var req struct {
			Repo     string `json:"repo"`
			Redirect string `json:"redirect"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
			return
		}
		repo = strings.TrimSpace(req.Repo)
		redirectRaw = req.Redirect
	} else {
		if err := r.ParseForm(); err != nil {
			writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
			return
		}
		repo = strings.TrimSpace(r.PostFormValue("repo"))
		redirectRaw = r.PostFormValue("redirect")
	}
	if !githubRepoRe.MatchString(repo) {
		if uiJSON(r) {
			writeError(w, http.StatusBadRequest, "invalid_repo", "repo must be in owner/repo format")
			return
		}
		writeUIMutationError(w, r, http.StatusBadRequest, "repo must be in owner/repo format")
		return
	}

	proj, err := s.hub.Store().GetProject(slug)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrProjectNotAdopted) {
			if uiJSON(r) {
				writeError(w, http.StatusNotFound, "not_found", err.Error())
				return
			}
			writeUIMutationError(w, r, http.StatusNotFound, err.Error())
			return
		}
		writeUIMutationError(w, r, http.StatusInternalServerError, err.Error())
		return
	}
	if proj.EffectiveType() != model.BoardTypeExternal {
		if uiJSON(r) {
			writeError(w, http.StatusBadRequest, "not_siding", "project is not a siding")
			return
		}
		writeUIMutationError(w, r, http.StatusBadRequest, "project is not a siding")
		return
	}

	updated, err := s.hub.UpdateProject(slug, hub.UpdateProjectInput{
		Repo:         &repo,
		Actor:        s.outboxHumanActor(r),
		ScopeProject: s.scopeProject(r),
	})
	if err != nil {
		if uiJSON(r) {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		writeUIMutationError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	if uiJSON(r) {
		writeJSON(w, http.StatusOK, updated)
		return
	}
	redirectTarget := sanitizeRedirectPath(redirectRaw, "/sidings")
	writeUIMutationOK(w, r, redirectTarget)
}

func (s *Server) handleWebFeedback(w http.ResponseWriter, r *http.Request) {
	cfg := s.hub.Config()
	gate := s.newWebReadGateForRequest(r)
	wa := s.newWebAggregates(gate)
	ghStatus := s.probeGitHubStatus(r.Context(), "")
	ghStatus.EnabledSidings = s.visibleEnabledSidings(wa)

	sidebar, _ := s.buildUnifiedSidebarFor(r, "", gate, wa)
	extSummary := sidebar.ExternalSummary
	summaryUnavailable := sidebar.ExternalUnavailable

	defaultTitle := strings.TrimSpace(r.URL.Query().Get("title"))
	defaultBody := r.URL.Query().Get("body")
	defaultKind := strings.TrimSpace(r.URL.Query().Get("kind"))
	if defaultKind == "" {
		defaultKind = "idea"
	}
	allowSelf := cfg == nil || cfg.GitHubUpstream.EffectiveAllowSelfFeedback()
	feedbackProject := hub.SelfFeedbackProject
	_, selfFeedbackKnown := gate.projects[hub.SelfFeedbackProject]
	selfFeedbackVisible := slices.Contains(wa.discoverable, hub.SelfFeedbackProject)
	var kinds []string
	if gate.loadErr || (selfFeedbackKnown && !selfFeedbackVisible) || (gate.bound != nil && !selfFeedbackVisible) {
		allowSelf = false
		feedbackProject = ""
	} else {
		kinds = s.hub.AllowedKinds(hub.SelfFeedbackProject)
	}
	fallbackURL := githubsync.PrefilledIssueURL(hub.SelfFeedbackRepo, defaultTitle, defaultBody)

	var buf bytes.Buffer
	if err := s.rendererFor(r).RenderFeedback(&buf, web.FeedbackData{
		Sidebar:                    sidebar,
		ExternalSummary:            extSummary,
		SummaryUnavailable:         summaryUnavailable,
		ExternalSummaryUnavailable: summaryUnavailable,
		TargetRepo:                 hub.SelfFeedbackRepo,
		FeedbackProject:            feedbackProject,
		GitHubStatus:               &ghStatus,
		AllowSelfFeedback:          allowSelf,
		FallbackIssueURL:           fallbackURL,
		DefaultTitle:               defaultTitle,
		DefaultBody:                defaultBody,
		DefaultKind:                defaultKind,
		Kinds:                      kinds,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) handleWebFeedbackSubmit(w http.ResponseWriter, r *http.Request) {
	if sc := s.scopeProject(r); sc != "" && sc != hub.SelfFeedbackProject {
		writeUIMutationError(w, r, http.StatusNotFound, "not_found")
		return
	}
	cfg := s.hub.Config()
	if cfg != nil && !cfg.GitHubUpstream.EffectiveAllowSelfFeedback() {
		if uiJSON(r) {
			writeError(w, http.StatusForbidden, "self_feedback_disabled", "self-feedback upstreaming is disabled")
			return
		}
		writeUIMutationError(w, r, http.StatusForbidden, "self-feedback upstreaming is disabled")
		return
	}
	if cfg == nil || !cfg.GitHubUpstream.Enabled {
		if uiJSON(r) {
			writeError(w, http.StatusForbidden, "upstream_disabled", "github_upstream is not enabled")
			return
		}
		writeUIMutationError(w, r, http.StatusForbidden, "github_upstream is not enabled")
		return
	}

	var title, body, kind string
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "application/json") {
		var req struct {
			Title string `json:"title"`
			Body  string `json:"body"`
			Kind  string `json:"kind"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256*1024)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
			return
		}
		title = req.Title
		body = req.Body
		kind = req.Kind
	} else {
		if err := r.ParseForm(); err != nil {
			writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
			return
		}
		title = r.PostFormValue("title")
		body = r.PostFormValue("body")
		kind = r.PostFormValue("kind")
	}

	title = strings.TrimSpace(title)
	if title == "" {
		if uiJSON(r) {
			writeError(w, http.StatusBadRequest, "missing_title", "title is required")
			return
		}
		writeUIMutationError(w, r, http.StatusBadRequest, "title is required")
		return
	}
	kind = strings.TrimSpace(kind)
	if kind == "" {
		kind = "idea"
	}
	approvedBy := s.outboxHumanActor(r)
	if !isHumanActor(approvedBy) {
		if uiJSON(r) {
			writeError(w, http.StatusForbidden, "human_required", "upstream issue creation requires a human actor")
			return
		}
		writeUIMutationError(w, r, http.StatusForbidden, "upstream issue creation requires a human actor")
		return
	}

	created, _, err := s.hub.CreateTicket(hub.CreateTicketInput{
		Project:   hub.SelfFeedbackProject,
		BoardType: model.BoardTypeExternal,
		Repo:      hub.SelfFeedbackRepo,
		Kind:      kind,
		Title:     title,
		Body:      body,
		Actor:     approvedBy,
	})
	if err != nil {
		if uiJSON(r) {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		writeUIMutationError(w, r, http.StatusBadRequest, err.Error())
		return
	}

	updated, comment, err := s.hub.UpstreamTicket(r.Context(), created.ID, hub.UpstreamTicketInput{
		Repo:       hub.SelfFeedbackRepo,
		Title:      title,
		Body:       body,
		ApprovedBy: approvedBy,
	})
	if err != nil {
		status := http.StatusBadRequest
		code := "bad_request"
		switch {
		case errors.Is(err, hub.ErrUpstreamDisabled):
			status = http.StatusForbidden
			code = "upstream_disabled"
		case errors.Is(err, hub.ErrUpstreamNotEligible):
			status = http.StatusForbidden
			code = "not_eligible"
		case strings.Contains(err.Error(), "create upstream issue:"):
			status = http.StatusBadGateway
			code = "upstream_failed"
		}
		if uiJSON(r) {
			writeError(w, status, code, err.Error())
			return
		}
		writeUIMutationError(w, r, status, err.Error())
		return
	}

	if uiJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ticket":  s.newWebReadGateForRequest(r).sanitizeTicket(updated),
			"comment": comment,
		})
		return
	}
	writeUIMutationOK(w, r, "/tickets/"+updated.DisplayID())
}

func (s *Server) handleWebFavicon(w http.ResponseWriter, r *http.Request) {
	svg, err := s.web.ReadFavicon()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !s.opts.DevMode {
		sum := sha256.Sum256(svg)
		etag := fmt.Sprintf(`"%x"`, sum)
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "public, max-age=3600")
		if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatches(inm, etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	_, _ = w.Write(svg)
}

func etagMatches(header, etag string) bool {
	if strings.TrimSpace(header) == "*" {
		return true
	}
	for _, part := range strings.Split(header, ",") {
		candidate := strings.TrimSpace(part)
		candidate = strings.TrimPrefix(candidate, "W/")
		if candidate == etag {
			return true
		}
	}
	return false
}

func (s *Server) handleWebEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	gate := s.newWebReadGateForRequest(r)
	var filter index.EventFilter
	tid := strings.TrimSpace(r.URL.Query().Get("ticket"))
	ticketAllowed := tid == "" || gate.ticketIDReadable(tid)
	if tid != "" {
		filter.Tickets = []string{tid}
	}
	sub, err := s.hub.Subscribe(r.Context(), filter, "", 0, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer sub.Cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	if s.opts.DevMode {
		_, _ = fmt.Fprintf(w, "event: hello\ndata: {\"boot\":%q}\n\n", s.bootID)
	}
	flusher.Flush()

	ticker := time.NewTicker(s.opts.HeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case ev, open := <-sub.Live:
			if !open {
				return
			}
			// Each live event is re-checked against a fresh gate, so mid-stream revocation stops
			// delivery without a reconnect. An unreadable ?ticket= delivers nothing. The initial
			// result is also consulted so an authorization change cannot be inferred from stream
			// behavior while the request is being established.
			live := s.newWebReadGateForRequest(r)
			if !ticketAllowed || (tid != "" && !live.ticketIDReadable(tid)) {
				continue
			}
			if !s.webEventReadable(live, ev) {
				continue
			}
			payload, _ := json.Marshal(map[string]string{
				"type":       ev.Type,
				"ticket_id":  ev.TicketID,
				"display_id": ev.DisplayID,
			})
			_, _ = fmt.Fprintf(w, "event: change\ndata: %s\n\n", payload)
			flusher.Flush()
		}
	}
}

// webEventReadable applies the ordinary event policy and also protects the identifiers emitted by
// /ui/events. A moved-from alias belongs to its original project for discovery purposes even when it
// resolves to a ticket in a readable destination project.
func (s *Server) webEventReadable(g *readGate, ev model.Event) bool {
	if ev.TicketID != "" && !g.idReadable(ev.TicketID) {
		return false
	}
	if ev.DisplayID != "" && !g.idReadable(ev.DisplayID) {
		return false
	}
	return s.eventReadable(g, ev)
}

var tailscaleCGNATNet = func() *net.IPNet {
	_, ipNet, err := net.ParseCIDR("100.64.0.0/10")
	if err != nil {
		panic(err)
	}
	return ipNet
}()

// IsLoopbackAddr reports whether bindAddr binds strictly to loopback (127.0.0.1, ::1, localhost).
func IsLoopbackAddr(bindAddr string) bool {
	host, _, err := net.SplitHostPort(bindAddr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// IsTailscaleCGNATAddr reports whether addr binds to a Tailscale CGNAT IPv4 address (100.64.0.0/10, RFC 6598).
func IsTailscaleCGNATAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	ip4 := ip.To4()
	return ip4 != nil && tailscaleCGNATNet.Contains(ip4)
}

// IsTrustedLocalAddr reports whether addr is a loopback or Tailscale CGNAT address.
func IsTrustedLocalAddr(addr string) bool {
	return IsLoopbackAddr(addr) || IsTailscaleCGNATAddr(addr)
}

func parseListFilter(r *http.Request, scopeProject string) (index.ListFilter, error) {
	q := r.URL.Query()
	var filterTopics []string
	for _, raw := range q["topic"] {
		for _, part := range strings.Split(raw, ",") {
			if t := model.NormalizeTopic(part); t != "" {
				filterTopics = append(filterTopics, t)
			}
		}
	}
	var filterStatuses []string
	for _, raw := range q["status"] {
		for _, part := range strings.Split(raw, ",") {
			st := strings.ToLower(strings.TrimSpace(part))
			if st == "" || st == "all" {
				continue
			}
			if !model.IsKnownStatus(st) {
				return index.ListFilter{}, fmt.Errorf("invalid status %q (allowed: %s)", st, strings.Join(model.AllKnownStatuses(), ", "))
			}
			filterStatuses = append(filterStatuses, st)
		}
	}
	f := index.ListFilter{
		Projects:    q["project"],
		ProjectType: strings.ToLower(strings.TrimSpace(q.Get("type"))),
		Statuses:    filterStatuses,
		Kinds:       q["kind"],
		Labels:      q["label"],
		Topics:      filterTopics,
		Reporter:    strings.TrimSpace(q.Get("reporter")),
	}
	if f.ProjectType != "" && !model.IsValidBoardType(f.ProjectType) {
		return index.ListFilter{}, fmt.Errorf("invalid board type %q", f.ProjectType)
	}
	if scopeProject != "" {
		f.Projects = []string{scopeProject}
	}
	if lim := strings.TrimSpace(q.Get("limit")); lim != "" {
		n, err := strconv.Atoi(lim)
		if err != nil || n < 0 {
			return index.ListFilter{}, fmt.Errorf("invalid limit %q", lim)
		}
		f.Limit = n
	}
	if us := strings.TrimSpace(q.Get("updated_since")); us != "" {
		ts, err := time.Parse(time.RFC3339, us)
		if err != nil {
			return index.ListFilter{}, fmt.Errorf("invalid updated_since %q (expect RFC3339)", us)
		}
		f.UpdatedSince = &ts
	}
	f.Requests = isTrueParam(q.Get("requests"))
	f.SelfFiled = isTrueParam(q.Get("self_filed"))
	if f.SelfFiled && !f.Requests {
		return index.ListFilter{}, fmt.Errorf("self_filed=true requires requests=true")
	}
	return f, nil
}

// isTrueParam reports whether a boolean query value is true ("1" or "true", case-insensitive).
func isTrueParam(v string) bool {
	return v == "1" || strings.EqualFold(strings.TrimSpace(v), "true")
}

func parseSince(raw string) (epoch string, seq int64, hasSince bool, err error) {
	if raw == "" {
		return "", 0, false, nil
	}
	if parts := strings.SplitN(raw, ":", 2); len(parts) == 2 {
		n, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil || n < 0 {
			return "", 0, false, fmt.Errorf("invalid cursor %q", raw)
		}
		return parts[0], n, true, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return "", 0, false, fmt.Errorf("invalid since sequence %q", raw)
	}
	return "", n, true, nil
}

// writeSSEEventMore writes one event frame. With more set, the event carries the
// additive top-level "batch_more": true, meaning another event of its batch
// follows on this stream.
func writeSSEEventMore(w http.ResponseWriter, ev model.Event, more bool) {
	data, _ := json.Marshal(ev)
	if more && len(data) > 1 && data[len(data)-1] == '}' {
		data = append(data[:len(data)-1], []byte(`,"batch_more":true}`)...)
	}
	if ev.Type == hub.AttentionPendingEventType && ev.Seq == 0 {
		// An unpersisted bubble-up has no global cursor: omit the id line so it cannot advance a reconnect cursor.
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Type, data)
		return
	}
	_, _ = fmt.Fprintf(w, "id: %s\nevent: %s\ndata: %s\n\n", ev.Cursor(), ev.Type, data)
}

// writeSSEBatch writes the surviving events of one group or replay run in order,
// marking every event but the last with batch_more when they share a batch.
func writeSSEBatch(w http.ResponseWriter, evs []model.Event) {
	for i, ev := range evs {
		id := eventBatchID(ev)
		more := i < len(evs)-1 && id != "" && id == eventBatchID(evs[i+1])
		writeSSEEventMore(w, ev, more)
	}
}

func writeSSEKeepalive(w http.ResponseWriter) {
	_, _ = fmt.Fprint(w, ": keepalive\n\n")
}

// eventBatchID returns payload.batch.id, or "" for an event outside any batch.
func eventBatchID(ev model.Event) string {
	b, ok := ev.Payload["batch"].(map[string]any)
	if !ok {
		return ""
	}
	id, _ := b["id"].(string)
	return id
}

// batchRuns splits a replay list into runs: consecutive events sharing a
// payload.batch.id form one run, and every other event is its own run.
func batchRuns(evs []model.Event) [][]model.Event {
	var runs [][]model.Event
	for _, ev := range evs {
		id := eventBatchID(ev)
		if n := len(runs); n > 0 && id != "" && eventBatchID(runs[n-1][0]) == id {
			runs[n-1] = append(runs[n-1], ev)
			continue
		}
		runs = append(runs, []model.Event{ev})
	}
	return runs
}

func ticketResponse(t model.Ticket) map[string]any {
	labels := t.Labels
	if labels == nil {
		labels = []string{}
	}
	aliases := t.Aliases
	if aliases == nil {
		aliases = []string{}
	}
	watchers := t.Watchers
	if watchers == nil {
		watchers = []string{}
	}
	resp := map[string]any{
		"id":           t.ID,
		"slug":         t.Slug,
		"aliases":      aliases,
		"display_id":   t.DisplayID(),
		"project":      t.Project,
		"kind":         t.Kind,
		"title":        t.Title,
		"body":         t.Body,
		"status":       t.Status,
		"priority":     t.Priority,
		"labels":       labels,
		"reporter":     t.Reporter,
		"watchers":     watchers,
		"context":      t.Context,
		"external_ref": t.ExternalRef,
		"created_at":   t.CreatedAt,
		"updated_at":   t.UpdatedAt,
	}
	if len(t.Topics) > 0 {
		resp["topics"] = t.Topics
	}
	addWatcherRulesResponse(resp, t)
	if len(t.Targets) > 0 {
		resp["targets"] = t.Targets
	}
	if len(t.ExcludedTargets) > 0 {
		resp["excluded_targets"] = t.ExcludedTargets
	}
	if t.FollowUpOf != "" {
		resp["follow_up_of"] = t.FollowUpOf
	}
	if t.DuplicateOf != "" {
		resp["duplicate_of"] = t.DuplicateOf
	}
	if t.Draft {
		resp["draft"] = true
	}
	if t.Provenance != "" {
		resp["provenance"] = t.Provenance
	}
	if t.Trust != "" {
		resp["trust"] = t.Trust
	}
	if t.Sensitivity != "" {
		resp["sensitivity"] = t.Sensitivity
	}
	if t.SourceRef != "" {
		resp["source_ref"] = t.SourceRef
	}
	if t.LifecycleState != "" {
		resp["lifecycle_state"] = t.LifecycleState
	}
	if t.SurveyPingedAt != nil {
		resp["survey_pinged_at"] = t.SurveyPingedAt
	}
	if len(t.TargetPingedAt) > 0 {
		resp["target_pinged_at"] = t.TargetPingedAt
	}
	if r := model.TicketHumanRank(t); r != nil {
		resp["human_rank"] = *r
	}
	resp["self_filed"] = model.SelfFiled(t)
	if t.SelfFiledView != nil {
		resp["self_filed"] = *t.SelfFiledView
	}
	if t.AllDependenciesFulfilledView != nil {
		resp["all_dependencies_fulfilled"] = *t.AllDependenciesFulfilledView
	}
	return resp
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{
		"code":  code,
		"error": msg,
	})
}

// writeErrorHint is writeError plus an additive, optional `hint` field with a
// concrete next step for the caller (CLI command or owner handoff).
func writeErrorHint(w http.ResponseWriter, status int, code, msg, hint string) {
	body := map[string]string{
		"code":  code,
		"error": msg,
	}
	if hint != "" {
		body["hint"] = hint
	}
	writeJSON(w, status, body)
}

func requestOrigin(r *http.Request) string {
	if r == nil {
		return ""
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	} else if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		if first, _, _ := strings.Cut(proto, ","); strings.TrimSpace(first) != "" {
			scheme = strings.ToLower(strings.TrimSpace(first))
		}
	} else if r.URL != nil && r.URL.Scheme != "" {
		scheme = strings.ToLower(r.URL.Scheme)
	}
	host := strings.TrimSpace(r.Host)
	if fwdHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host")); fwdHost != "" {
		if first, _, _ := strings.Cut(fwdHost, ","); strings.TrimSpace(first) != "" {
			host = strings.TrimSpace(first)
		}
	}
	if host == "" && r.URL != nil {
		host = strings.TrimSpace(r.URL.Host)
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func (s *Server) applyHumanAuthSidebar(sb *web.SidebarData, r *http.Request) {
	sb.HumanAuthenticated = s.hasAdminHumanSession(r)
	sb.HumanAuthOrigin = requestOrigin(r)
}

// buildUnifiedSidebar is the single sidebar builder for every HTML route. Each secondary query
// that fails is logged once at warn level and recorded as an availability flag, so a failed
// count renders "no data" instead of a silent zero. selected is the highlighted line ("" for the Concourse).
func (s *Server) buildUnifiedSidebar(r *http.Request, selected string) (web.SidebarData, map[string]*web.ProjectNavItem) {
	gate := s.newWebReadGateForRequest(r)
	return s.buildUnifiedSidebarFor(r, selected, gate, s.newWebAggregates(gate))
}

// buildUnifiedSidebarFor builds the sidebar from the caller's read gate and aggregates, so counts
// never include tickets or roadmap lines the reader cannot read.
func (s *Server) buildUnifiedSidebarFor(r *http.Request, selected string, gate *readGate, wa *webAggregates) (web.SidebarData, map[string]*web.ProjectNavItem) {
	var conditionalErr error
	if wa.hasConditional {
		if !wa.ok {
			conditionalErr = errors.New("conditional read policy unavailable")
		} else if len(wa.allowed) > 0 && !wa.ready() {
			conditionalErr = errors.New("conditional ticket aggregates unavailable")
		}
	}

	allSummaries, err := s.hub.ListProjectSummaries()
	openUnavailable := err != nil
	if err != nil {
		s.warnSidebar("project summaries", err)
	}
	managed := make([]model.ProjectSummary, 0, len(allSummaries))
	for _, ps := range wa.projectSummaries(allSummaries) {
		if slices.Contains(wa.discoverable, ps.Slug) && ps.EffectiveType() != model.BoardTypeExternal {
			managed = append(managed, ps)
		}
	}
	// Fast path: the allowlist-scoped index queries report failures. Conditional rules route
	// through the per-ticket aggregates, which fail closed to zero.
	var outgoing map[string][2]int
	outgoingErr := error(nil)
	if !wa.hasConditional {
		outgoing, outgoingErr = s.hub.OutgoingCountsForProjects(wa.allowed)
	} else {
		outgoing = wa.outgoingCounts()
		outgoingErr = conditionalErr
	}
	if outgoingErr != nil {
		s.warnSidebar("outgoing counts", outgoingErr)
		outgoing = nil
	}
	sb, bySlug := s.web.BuildSidebar(managed, outgoing, selected)
	sb.OpenUnavailable = openUnavailable
	sb.OutgoingUnavailable = outgoingErr != nil

	if !wa.hasConditional {
		n, err := s.hub.ActiveSurveyCountForProjects(wa.allowed)
		if err != nil {
			s.warnSidebar("active survey count", err)
			sb.ActiveSurveyUnavailable = true
		} else {
			sb.ActiveSurveyCount = n
		}
		sel := s.outboxSelectionFor(wa)
		if errors.Join(sel.commentsErr, sel.judgmentErr) != nil {
			s.warnSidebar("outbox count", sel.commentsErr)
			sb.OutboxUnavailable = true
		} else {
			sb.OutboxCount = sel.pendingCount()
		}
	} else {
		sb.ActiveSurveyCount = wa.activeSurveyCount()
		sb.ActiveSurveyUnavailable = conditionalErr != nil
		sel := s.outboxSelectionFor(wa)
		commentsErr := errors.Join(sel.commentsErr, conditionalErr, sel.judgmentErr)
		if commentsErr != nil {
			s.warnSidebar("outbox count", commentsErr)
			sb.OutboxUnavailable = true
		} else {
			sb.OutboxCount = sel.pendingCount()
		}
	}
	if n, err := s.roadmapReadableCountChecked(gate, wa.discoverable); err != nil {
		s.warnSidebar("roadmap count", err)
		sb.RoadmapUnavailable = true
	} else {
		sb.RoadmapCount = n
	}
	var ext model.ExternalSummary
	var extErr error
	if wa.hasConditional {
		ext = wa.externalSummary()
		extErr = conditionalErr
	} else {
		ext, extErr = s.hub.ExternalSummaryForProjects(wa.allowed)
	}
	if extErr != nil {
		s.warnSidebar("external summary", extErr)
	}
	sb.ExternalSummary = ext
	sb.ExternalUnavailable = extErr != nil
	bi := buildinfo.Current()
	sb.Build = &bi
	s.applyHumanAuthSidebar(&sb, r)
	return sb, bySlug
}

// warnSidebar logs a degraded sidebar query once; the page still renders with the flag set.
func (s *Server) warnSidebar(query string, err error) {
	if s.logger != nil {
		s.logger.Warn("web sidebar query degraded", "query", query, "error", err)
	}
}

// roadmapReadableCountChecked counts roadmap entries the reader may see across the visible projects.
// It uses the same per-item policy as the Roadmap tab, so sidebar counts never exceed the page.
// A failed per-line listing is returned instead of being skipped, so the caller can flag it.
func (s *Server) roadmapReadableCountChecked(gate *readGate, visible []string) (int, error) {
	n := 0
	for _, slug := range visible {
		// Entries and the public roadmap state are read as one stable snapshot, matching the page.
		snap, err := gate.stableRoadmapRows(slug)
		if err != nil {
			return 0, err
		}
		for _, e := range snap.entries {
			if gate.itemAllowed(policy.ActionRoadmapRead, slug, e.Visibility, e.AudienceTags) {
				n++
			}
		}
		// An audience view also counts the servable approved version's entries, matching the page.
		if view := gate.roadmapViewFor(slug); view.kind == viewAudience && view.state == viewStateServed && view.version != nil {
			n += len(view.version.Snapshot.Entries)
		}
	}
	return n, nil
}

// roadmapEntryView converts one synced entry into its readable page model. Ticket links are
// emitted only when the reader may read the target ticket, so hidden tickets leave no trace.
func (s *Server) roadmapEntryView(gate *readGate, e model.RoadmapEntry) web.RoadmapEntryView {
	v := web.RoadmapEntryView{
		Title:        e.Title,
		RepoKey:      e.RepoKey,
		Section:      e.Section,
		Milestone:    e.Milestone,
		Priority:     e.Priority,
		Status:       e.Status,
		Visibility:   model.NormalizeVisibility(e.Visibility),
		NeedsRebind:  e.NeedsRebind,
		AudienceTags: e.AudienceTags,
	}
	if id := strings.TrimSpace(e.MaterializedTicket); id != "" && gate.ticketIDReadable(id) {
		v.TicketID = id
	}
	for _, id := range e.OriginatingTickets {
		id = strings.TrimSpace(id)
		if id != "" && gate.ticketIDReadable(id) {
			v.OriginatingTicketIDs = append(v.OriginatingTicketIDs, id)
		}
	}
	return v
}

// roadmapViewLabel names the view a reader is shown for one project's roadmap section.
func roadmapViewLabel(v roadmapView) string {
	if v.kind != viewAudience {
		return "Source view"
	}
	label := "Audience view"
	if v.audience != "" {
		label += ": " + v.audience
	}
	switch v.state {
	case viewStateUnavailable:
		label += " (unavailable)"
	case viewStateVerificationFailed:
		label += " (verification failed)"
	}
	return label
}

// handleWebRoadmapApprove serves POST /ui/roadmap/{slug}/versions/{audience}/approve. Only the host
// administrator reaches it (requireHumanApproval). A changed pending hash is refused with 409 and
// leaves pending.json in place.
func (s *Server) handleWebRoadmapApprove(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	slug := normalizeAPISlug(r.PathValue("slug"))
	if !s.newWebReadGateForRequest(r).allowsProjectDiscover(slug) {
		writeUIMutationError(w, r, http.StatusNotFound, "not found")
		return
	}
	audience := r.PathValue("audience")
	hash := strings.TrimSpace(r.PostFormValue("content_hash"))
	if _, err := s.hub.ApproveAudienceVersion(slug, audience, hash, "human:browser"); err != nil {
		switch {
		case errors.Is(err, store.ErrStaleVersion):
			writeUIMutationError(w, r, http.StatusConflict, "stale_version: the pending version changed; reload the roadmap and review it")
		case errors.Is(err, store.ErrNotFound):
			writeUIMutationError(w, r, http.StatusNotFound, "not found")
		default:
			writeUIMutationError(w, r, http.StatusInternalServerError, "approval failed")
		}
		return
	}
	writeUIMutationOK(w, r, "/projects/"+slug+"/roadmap")
}

// handleWebRoadmap serves GET /roadmap (all visible lines) and GET /projects/{slug}/roadmap.
// Disallowed and missing projects share one 404, and hidden entries, docs, and tickets are omitted.
func (s *Server) handleWebRoadmap(w http.ResponseWriter, r *http.Request) {
	gate := s.newWebReadGateForRequest(r)
	wa := s.newWebAggregates(gate)
	visible := wa.discoverable
	selected := normalizeAPISlug(r.PathValue("slug"))
	if selected != "" && !slices.Contains(visible, selected) {
		http.NotFound(w, r)
		return
	}
	scope := visible
	if selected != "" {
		scope = []string{selected}
	}

	sidebar, bySlug := s.buildUnifiedSidebarFor(r, selected, gate, wa)
	sidebar.RoadmapActive = true
	displayName := make(map[string]string, len(bySlug))
	for slug, item := range bySlug {
		displayName[slug] = item.DisplayName
	}

	data := web.RoadmapData{
		Sidebar:              sidebar,
		ProjectSlug:          selected,
		SummariesUnavailable: sidebar.OpenUnavailable,
	}
	for _, slug := range scope {
		snap, entriesErr := gate.stableRoadmapRows(slug)
		entries := snap.entries
		if entriesErr != nil {
			s.warnSidebar("roadmap entries", entriesErr)
			data.EntriesUnavailable = true
		}
		sec := web.RoadmapSection{Slug: slug, DisplayName: displayName[slug], EntriesUnavailable: entriesErr != nil}
		if sec.DisplayName == "" {
			sec.DisplayName = slug
		}
		view := gate.roadmapViewFor(slug)
		sec.ViewLabel = roadmapViewLabel(view)
		var rows []model.RoadmapEntry
		for _, e := range entries {
			if gate.itemAllowed(policy.ActionRoadmapRead, slug, e.Visibility, e.AudienceTags) {
				rows = append(rows, e)
			}
		}
		if view.kind == viewAudience {
			// Rows, hash and publication follow handleListRoadmap: public source rows, then the served version.
			sourceCount := len(rows)
			var syncedAt time.Time
			if view.state == viewStateServed && view.version != nil {
				syncedAt = view.version.Publication.PublishedAt
				rows = append(rows, view.version.Snapshot.Entries...)
			}
			for i := range rows {
				rows[i].SyncedAt = time.Time{}
				if i >= sourceCount {
					rows[i].SyncedAt = syncedAt
				}
				rows[i] = gate.projectEntryLinks(rows[i])
			}
			if len(rows) > 0 {
				if hash, hashErr := s.hub.RoadmapEntriesHash(rows); hashErr != nil {
					s.warnSidebar("roadmap hash", hashErr)
					sec.SnapshotUnavailable = true
					data.SnapshotsUnavailable = true
				} else {
					sec.ContentHash = hash
				}
			}
			if view.state == viewStateServed {
				sec.PublishedAt = syncedAt
			}
			if vr := view.verification; vr != nil && view.state == viewStateServed {
				// Under an audience view only the status and time are shown, never the hub's reason.
				sec.Verification = web.RoadmapVerification{Status: vr.Status, VerifiedAt: vr.VerifiedAt}
			}
		} else {
			hash, syncedAt, snapshotErr := snap.hash, snap.syncedAt, snap.hashErr
			if snapshotErr != nil {
				s.warnSidebar("roadmap snapshot", snapshotErr)
				sec.SnapshotUnavailable = true
				data.SnapshotsUnavailable = true
			} else if len(rows) > 0 {
				// Publication metadata is shown only when the reader can see at least one line of it.
				sec.ContentHash = hash
				sec.PublishedAt = syncedAt
			}
			// A source verification is the effective record for this snapshot; publication age never implies a result.
			if eff := gate.publicRoadmapState(slug).Effective; eff != nil {
				sec.Verification = web.RoadmapVerification{Status: eff.Status, VerifiedAt: eff.VerifiedAt, Reason: eff.Reason}
				if eff.Status == model.VerificationVerified {
					sec.Verification.SourceURL = eff.SourceURL
				}
			}
		}
		for _, e := range rows {
			sec.Entries = append(sec.Entries, s.roadmapEntryView(gate, e))
		}
		docs, docsErr := s.hub.Index().ListProjectDocs(slug)
		if docsErr != nil {
			s.warnSidebar("roadmap docs", docsErr)
			sec.DocsUnavailable = true
			data.DocsUnavailable = true
		} else {
			for _, d := range docs {
				if gate.itemAllowed(policy.ActionDocRead, slug, d.Visibility, d.AudienceTags) {
					sec.Docs = append(sec.Docs, web.RoadmapDocView{RepoPath: d.RepoPath, Title: d.Title, Visibility: model.NormalizeVisibility(d.Visibility), Body: d.Body})
				}
			}
		}
		// Owners with an admin human session see each pending audience version, with its approval form.
		if policy.IsOwnerPrincipal(gate.principal, slug) && s.hasAdminHumanSession(r) {
			listing, listErr := s.hub.AudienceVersionListing(slug)
			if listErr != nil {
				s.warnSidebar("roadmap audience listing", listErr)
			} else {
				for _, aud := range listing.Audiences {
					if aud.Pending == nil {
						continue
					}
					sec.AudienceCards = append(sec.AudienceCards, web.RoadmapAudienceCard{
						Slug:        slug,
						Audience:    aud.Name,
						ContentHash: aud.Pending.Publication.ContentHash,
						PublishedAt: aud.Pending.Publication.PublishedAt,
					})
				}
			}
		}
		// The aggregate page omits lines with nothing readable to show; a named line is always shown.
		if selected == "" && len(sec.Entries) == 0 && len(sec.Docs) == 0 && sec.ContentHash == "" && len(sec.AudienceCards) == 0 && sec.Verification.Status != model.VerificationFailed {
			continue
		}
		data.Sections = append(data.Sections, sec)
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.rendererFor(r).RenderRoadmap(w, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

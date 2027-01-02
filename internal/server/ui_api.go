// Architecture and invariants: docs/reference/dense-operator-web-ui/view-models-and-honest-absence.md
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/web"
)

// uiViewSinkKey carries a per-request view-model sink. When present, the HTML handlers hand their
// prepared view model to the sink instead of rendering HTML, which lets /v1/ui/* serve the same
// view models as JSON with identical scoping, read gating, and ReadOnly state.
type uiViewSinkKey struct{}

// rendererFor returns the renderer the handler should use for r. Normally this is the shared
// renderer; under a /v1/ui request it is a copy that captures view models.
func (s *Server) rendererFor(r *http.Request) *web.Renderer {
	if fn, ok := r.Context().Value(uiViewSinkKey{}).(func(any)); ok {
		return s.web.WithViewSink(fn)
	}
	return s.web
}

// uiPerfKey carries the pending web.perf record of a /v1/ui request. The HTML handlers store the
// arguments of their logWebPerf call there; serveUIView logs them once the JSON body is written,
// so the logged bytes describe the response the client received.
type uiPerfKey struct{}

// pendingWebPerf holds the arguments of one logWebPerf call for a /v1/ui request.
type pendingWebPerf struct {
	set                                                 bool
	route, query                                        string
	dbCounts, dbList, dbFlow, dbProjects, render, total time.Duration
	rows                                                int
}

// uiCapture is a minimal ResponseWriter that buffers what an HTML handler would have written,
// so the JSON layer can forward non-200 outcomes (404 etc.) without rendering HTML.
type uiCapture struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (c *uiCapture) Header() http.Header { return c.header }
func (c *uiCapture) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
}
func (c *uiCapture) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	return c.body.Write(p)
}

// serveUIView runs the HTML handler h for r and writes its view model as JSON. Handler error
// responses (for example 404 for hidden or missing tickets) are mapped to the JSON error shape.
func (s *Server) serveUIView(w http.ResponseWriter, r *http.Request, h http.HandlerFunc) {
	var view any
	rec := &uiCapture{header: http.Header{}}
	sink := func(v any) { view = v }
	perf := &pendingWebPerf{}
	ctx := context.WithValue(r.Context(), uiViewSinkKey{}, sink)
	ctx = context.WithValue(ctx, uiPerfKey{}, perf)
	h(rec, r.WithContext(ctx))
	if hdr := rec.header.Get("Server-Timing"); hdr != "" {
		w.Header().Set("Server-Timing", hdr)
	}
	if rec.status >= 400 {
		msg := strings.TrimSpace(rec.body.String())
		if msg == "" || strings.HasPrefix(msg, "<") {
			msg = http.StatusText(rec.status)
		}
		switch rec.status {
		case http.StatusNotFound:
			writeError(w, rec.status, "not_found", "not found")
		case http.StatusForbidden:
			writeError(w, rec.status, "forbidden", msg)
		default:
			writeError(w, rec.status, "ui_view_failed", msg)
		}
		return
	}
	if view == nil {
		writeError(w, http.StatusInternalServerError, "ui_view_failed", "view model unavailable")
		return
	}
	// Encode the body before logging so web.perf reports its length and is written before the
	// response is sent.
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(view); err != nil {
		writeError(w, http.StatusInternalServerError, "ui_view_failed", err.Error())
		return
	}
	if perf.set {
		s.logWebPerf(perf.route, perf.query, perf.dbCounts, perf.dbList, perf.dbFlow, perf.dbProjects, perf.render, perf.total, perf.rows, body.Len())
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body.Bytes())
}

// requireUIWebAuth guards GET /v1/ui/* with the same middleware as the HTML Web UI routes:
// s.requireWebAuth(..., true) answers 401 JSON whenever !s.isWebAuthenticated(r). A valid human
// session on a GET refreshes its sliding cookie, as protectedWebRoute does for HTML reads.
func (s *Server) requireUIWebAuth(next http.Handler) http.Handler {
	return s.requireWebAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && s.hasValidHumanSession(r) {
			s.setHumanSessionCookie(w, r)
		}
		next.ServeHTTP(w, r)
	}), true)
}

func (s *Server) registerUIAPIRoutes() {
	if s.opts.DisableWebUI {
		return
	}
	route := func(pattern string, h http.HandlerFunc) {
		s.register(routeSpec{Pattern: pattern, Action: routePolicyAction(pattern), Tier: "UI read", Scope: "scoped", Handler: s.webSecurityHeaders(s.requireUIWebAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.serveUIView(w, r, h)
		})))})
	}
	route("GET /v1/ui/board", s.handleWebBoard)
	route("GET /v1/ui/tickets/{id}", s.handleWebTicket)
	s.register(routeSpec{Pattern: "GET /v1/ui/tickets/{id}/graph", Action: routePolicyAction("GET /v1/ui/tickets/{id}/graph"), Tier: "UI read", Scope: "scoped", Handler: s.webSecurityHeaders(s.requireUIWebAuth(http.HandlerFunc(s.handleUITicketGraph)))})
	route("GET /v1/ui/sidings", s.handleWebExternal)
	route("GET /v1/ui/surveys", s.handleWebSurveys)
	route("GET /v1/ui/outbox", s.handleWebOutbox)
	route("GET /v1/ui/roadmap", func(w http.ResponseWriter, r *http.Request) {
		if slug := strings.TrimSpace(r.URL.Query().Get("project")); slug != "" {
			r.SetPathValue("slug", slug)
		}
		s.handleWebRoadmap(w, r)
	})
	route("GET /v1/ui/feedback", s.handleWebFeedback)
	s.registerUIMutationRoutes()
}

// registerUIMutationRoutes adds POST /v1/ui/* mirrors of the /ui/* mutation routes. They share the
// same handlers, human-approval gate, and CSRF guard, but always answer with structured JSON.
func (s *Server) registerUIMutationRoutes() {
	if s.opts.DisableWebUI {
		return
	}
	gated := func(pattern string, fn http.HandlerFunc) {
		s.register(routeSpec{Pattern: pattern, Action: routePolicyAction(pattern), Tier: "UI human-gated JSON", Scope: "scoped", HumanGate: true, Handler: s.webSecurityHeaders(markUIJSONMutation(s.requireWebAuth(s.requireHumanApproval(fn), true)))})
	}
	gated("POST /v1/ui/outbox/{ticket}/{cid}/approve", s.handleWebOutboxApprove)
	gated("POST /v1/ui/outbox/{ticket}/{cid}/reject", s.handleWebOutboxReject)
	gated("POST /v1/ui/outbox/tickets/{id}/admit", s.handleWebOutboxAdmit)
	gated("POST /v1/ui/outbox/tickets/{id}/decline", s.handleWebOutboxDecline)
	gated("POST /v1/ui/outbox/tickets/{id}/approve-build", s.handleWebOutboxApproveBuild)
	gated("POST /v1/ui/outbox/tickets/{id}/decline-build", s.handleWebOutboxDeclineBuild)
	gated("POST /v1/ui/outbox/tickets/{id}/skip", s.handleWebOutboxSkip)
	gated("POST /v1/ui/outbox/tickets/{id}/judgment/{rid}/approve", s.handleWebJudgmentResolve("approve"))
	gated("POST /v1/ui/outbox/tickets/{id}/judgment/{rid}/defer", s.handleWebJudgmentResolve("defer"))
	gated("POST /v1/ui/outbox/tickets/{id}/judgment/{rid}/decline", s.handleWebJudgmentResolve("decline"))
	gated("POST /v1/ui/outbox/tickets/{id}/defer-build", s.handleWebOutboxDeferBuild)
	gated("POST /v1/ui/outbox/proposals/{pid}/approve", s.handleWebOutboxProposalApprove)
	gated("POST /v1/ui/outbox/proposals/{pid}/reject", s.handleWebOutboxProposalReject)
	gated("POST /v1/ui/outbox/pr-actions/{id}/approve", s.handleWebPRActionApprove)
	gated("POST /v1/ui/outbox/bridge/{id}/approve", s.handleWebOutboxBridgeApprove)
	gated("POST /v1/ui/outbox/bridge/{id}/reject", s.handleWebOutboxBridgeReject)
	gated("POST /v1/ui/outbox/pr-actions/{id}/reject", s.handleWebPRActionReject)
	gated("POST /v1/ui/github/enable", s.handleWebGitHubEnable)
	gated("POST /v1/ui/feedback", s.handleWebFeedbackSubmit)
	gated("POST /v1/ui/sidings/{slug}/repo", s.handleWebSidingRepo)
}

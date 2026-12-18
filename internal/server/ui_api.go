package server

import (
	"bytes"
	"context"
	"net/http"
	"strings"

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
	h(rec, r.WithContext(context.WithValue(r.Context(), uiViewSinkKey{}, sink)))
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
	writeJSON(w, http.StatusOK, view)
}

// requireUIAuth accepts a valid bearer token (with token scope enforcement) or, when web auth is
// enabled, a valid browser session. It never grants anonymous access.
// It mirrors requireAuthOrWebSession: with web auth disabled (or a valid session, cookie, or
// allowlisted Tailscale identity) an unauthenticated browser reads the same view models as the
// HTML Web UI, while explicit bearer tokens and DisableWebUI fall through to requireAuth.
func (s *Server) requireUIAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.opts.DisableWebUI && strings.TrimSpace(r.Header.Get("Authorization")) == "" && s.isWebAuthenticated(r) {
			if s.hasValidHumanSession(r) {
				s.setHumanSessionCookie(w, r)
			}
			next.ServeHTTP(w, r)
			return
		}
		s.requireAuth(next).ServeHTTP(w, r)
	})
}

func (s *Server) registerUIAPIRoutes() {
	route := func(pattern string, h http.HandlerFunc) {
		s.mux.Handle(pattern, s.requireUIAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.serveUIView(w, r, h)
		})))
	}
	route("GET /v1/ui/board", s.handleWebBoard)
	route("GET /v1/ui/tickets/{id}", s.handleWebTicket)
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
		s.mux.Handle(pattern, s.webSecurityHeaders(markUIJSONMutation(s.requireUIAuth(s.requireHumanApproval(fn)))))
	}
	open := func(pattern string, fn http.HandlerFunc) {
		s.mux.Handle(pattern, s.webSecurityHeaders(markUIJSONMutation(s.requireUIAuth(fn))))
	}
	gated("POST /v1/ui/outbox/{ticket}/{cid}/approve", s.handleWebOutboxApprove)
	gated("POST /v1/ui/outbox/{ticket}/{cid}/reject", s.handleWebOutboxReject)
	gated("POST /v1/ui/outbox/tickets/{id}/admit", s.handleWebOutboxAdmit)
	gated("POST /v1/ui/outbox/tickets/{id}/decline", s.handleWebOutboxDecline)
	gated("POST /v1/ui/outbox/tickets/{id}/approve-build", s.handleWebOutboxApproveBuild)
	gated("POST /v1/ui/outbox/tickets/{id}/decline-build", s.handleWebOutboxDeclineBuild)
	gated("POST /v1/ui/outbox/tickets/{id}/skip", s.handleWebOutboxSkip)
	gated("POST /v1/ui/outbox/proposals/{pid}/approve", s.handleWebOutboxProposalApprove)
	gated("POST /v1/ui/outbox/proposals/{pid}/reject", s.handleWebOutboxProposalReject)
	gated("POST /v1/ui/outbox/pr-actions/{id}/approve", s.handleWebPRActionApprove)
	gated("POST /v1/ui/outbox/bridge/{id}/approve", s.handleWebOutboxBridgeApprove)
	gated("POST /v1/ui/outbox/bridge/{id}/reject", s.handleWebOutboxBridgeReject)
	gated("POST /v1/ui/outbox/pr-actions/{id}/reject", s.handleWebPRActionReject)
	gated("POST /v1/ui/github/enable", s.handleWebGitHubEnable)
	open("POST /v1/ui/feedback", s.handleWebFeedbackSubmit)
	open("POST /v1/ui/sidings/{slug}/repo", s.handleWebSidingRepo)
}

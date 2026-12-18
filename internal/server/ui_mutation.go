package server

import (
	"context"
	"net/http"
	"strings"
)

// uiJSONMutationKey marks a request routed through an additive POST /v1/ui/* mutation route. Only
// those routes set it; existing POST /ui/* routes never do.
type uiJSONMutationKey struct{}

// markUIJSONMutation wraps next so every mutation it serves answers with structured JSON.
func markUIJSONMutation(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), uiJSONMutationKey{}, true)))
	})
}

// wantsUIJSONMutation reports whether r was routed through an additive /v1/ui mutation route.
func wantsUIJSONMutation(r *http.Request) bool {
	on, _ := r.Context().Value(uiJSONMutationKey{}).(bool)
	return on
}

// uiJSON reports whether a handler with pre-FE-3 Accept: application/json JSON branches should
// answer with JSON for r: always on /v1/ui/* mutation routes, and on /ui/* routes only when the
// caller sends Accept: application/json. Only handleWebGitHubEnable, handleWebSidingRepo, and
// handleWebFeedbackSubmit use it; the shared writeUIMutation helpers never consult Accept.
func uiJSON(r *http.Request) bool {
	return wantsUIJSONMutation(r) || prefersJSON(r)
}

// writeUIMutationOK answers a successful POST mutation. Only the additive /v1/ui/* routes get a
// structured JSON body naming the redirect target; every /ui/* route keeps its 303 See Other
// redirect, even when the caller sends Accept: application/json.
func writeUIMutationOK(w http.ResponseWriter, r *http.Request, redirectTarget string) {
	if wantsUIJSONMutation(r) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "redirect": redirectTarget})
		return
	}
	http.Redirect(w, r, redirectTarget, http.StatusSeeOther)
}

// writeUIMutationError answers a failed POST mutation. Only the additive /v1/ui/* routes get the
// standard JSON error shape; every /ui/* route keeps its plain-text http.Error response, even
// when the caller sends Accept: application/json.
func writeUIMutationError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if wantsUIJSONMutation(r) {
		writeError(w, status, uiMutationErrorCode(status), msg)
		return
	}
	http.Error(w, msg, status)
}

// uiMutationErrorCode derives a stable machine code from an HTTP status, e.g. 409 -> "conflict".
func uiMutationErrorCode(status int) string {
	return strings.ToLower(strings.ReplaceAll(http.StatusText(status), " ", "_"))
}

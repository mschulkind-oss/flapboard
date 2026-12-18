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

// uiJSON reports whether a mutation handler should answer with JSON for r: always on /v1/ui/*
// mutation routes, and on /ui/* routes only when the caller sends Accept: application/json.
func uiJSON(r *http.Request) bool {
	return wantsUIJSONMutation(r) || prefersJSON(r)
}

// writeUIMutationOK answers a successful /ui/* POST mutation. Callers that send
// Accept: application/json get a structured JSON body naming the redirect target; form
// submissions keep the existing 303 See Other redirect.
func writeUIMutationOK(w http.ResponseWriter, r *http.Request, redirectTarget string) {
	if uiJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "redirect": redirectTarget})
		return
	}
	http.Redirect(w, r, redirectTarget, http.StatusSeeOther)
}

// writeUIMutationError answers a failed /ui/* POST mutation. Callers that send
// Accept: application/json get the standard JSON error shape; all other callers keep the
// plain-text http.Error response.
func writeUIMutationError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if uiJSON(r) {
		writeError(w, status, uiMutationErrorCode(status), msg)
		return
	}
	http.Error(w, msg, status)
}

// uiMutationErrorCode derives a stable machine code from an HTTP status, e.g. 409 -> "conflict".
func uiMutationErrorCode(status int) string {
	return strings.ToLower(strings.ReplaceAll(http.StatusText(status), " ", "_"))
}

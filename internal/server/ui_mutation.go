package server

import (
	"net/http"
	"strings"
)

// writeUIMutationOK answers a successful /ui/* POST mutation. Callers that send
// Accept: application/json get a structured JSON body naming the redirect target; form
// submissions keep the existing 303 See Other redirect.
func writeUIMutationOK(w http.ResponseWriter, r *http.Request, redirectTarget string) {
	if prefersJSON(r) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "redirect": redirectTarget})
		return
	}
	http.Redirect(w, r, redirectTarget, http.StatusSeeOther)
}

// writeUIMutationError answers a failed /ui/* POST mutation. Callers that send
// Accept: application/json get the standard JSON error shape; all other callers keep the
// plain-text http.Error response.
func writeUIMutationError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if prefersJSON(r) {
		writeError(w, status, uiMutationErrorCode(status), msg)
		return
	}
	http.Error(w, msg, status)
}

// uiMutationErrorCode derives a stable machine code from an HTTP status, e.g. 409 -> "conflict".
func uiMutationErrorCode(status int) string {
	return strings.ToLower(strings.ReplaceAll(http.StatusText(status), " ", "_"))
}

package server

import (
	"net/http"
	"slices"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/index"
)

// handleHumanAttention serves GET /v1/attention?human=true|1 [&project=<slug>]: the Needs You request
// queue in shared order under the "needs_you" key. The requested project, a trusted X-Scope-Project,
// and token-bound projects all narrow the set; they intersect rather than replace one another. The
// read gate filters hidden tickets before the response is written, so visibility never bypasses scope.
func (s *Server) handleHumanAttention(w http.ResponseWriter, r *http.Request) {
	requested := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("project")))
	var allowed []string
	if sp := s.scopeProject(r); sp != "" {
		allowed = []string{sp}
	} else {
		allowed = s.boundProjects(r)
	}
	var projects []string
	switch {
	case requested != "" && len(allowed) > 0:
		if !slices.Contains(allowed, requested) {
			writeJSON(w, http.StatusOK, map[string]any{"needs_you": []map[string]any{}})
			return
		}
		projects = []string{requested}
	case requested != "":
		projects = []string{requested}
	case len(allowed) > 0:
		projects = allowed
	}
	gate := s.newReadGateForRequest(r)
	all, err := s.hub.HumanQueue(index.ListFilter{Projects: projects})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "attention_failed", err.Error())
		return
	}
	out := make([]map[string]any, 0, len(all))
	for _, t := range all {
		if gate.allowsTicket(t) {
			clean := gate.sanitizeTicket(t)
			row := ticketResponse(clean)
			// The request block is additive; its requester is already redacted by sanitizeTicket.
			if clean.Request != nil {
				row["request"] = clean.Request
			}
			out = append(out, row)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"needs_you": out})
}

package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// releaseEventReq decodes a version marker. Optional keys stay raw so the handler can tell an
// absent key from an explicit null, empty, or false value (design: release-and-tag-watch-events §3.1).
type releaseEventReq struct {
	Type       string          `json:"type"`
	Project    string          `json:"project"`
	Repository string          `json:"repository"`
	Tag        string          `json:"tag"`
	Revision   string          `json:"revision"`
	Name       json.RawMessage `json:"name"`
	URL        json.RawMessage `json:"url"`
	Prerelease json.RawMessage `json:"prerelease"`
}

// rawPresent reports whether a key was in the body and, when it holds a non-null value, decodes it
// into dst. A wrong JSON type returns an error, which the handler reports as invalid_json.
func rawPresent(raw json.RawMessage, dst any) (bool, error) {
	if len(raw) == 0 {
		return false, nil
	}
	if string(bytes.TrimSpace(raw)) == "null" {
		return true, nil
	}
	return true, json.Unmarshal(raw, dst)
}

// handleReleaseEvent records a tag or published release as an indexed event without creating a
// ticket (design: release-and-tag-watch-events §3.1). Checks run in order: project slug, scope,
// policy, body and adoption.
func (s *Server) handleReleaseEvent(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	var req releaseEventReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, model.MaxBodyBytes+32*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	var in hub.VersionMarkerInput
	var err error
	if in.HasName, err = rawPresent(req.Name, &in.Name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "name: "+err.Error())
		return
	}
	if in.HasURL, err = rawPresent(req.URL, &in.URL); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "url: "+err.Error())
		return
	}
	if in.HasPrerelease, err = rawPresent(req.Prerelease, &in.Prerelease); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "prerelease: "+err.Error())
		return
	}
	project := strings.ToLower(strings.TrimSpace(req.Project))
	if err := model.ValidateProjectSlug(project); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_release_event", fmt.Sprintf("project: %v", err))
		return
	}
	if sp := s.scopeProject(r); sp != "" && project != sp {
		writeError(w, http.StatusForbidden, "project_out_of_scope", fmt.Sprintf("project %q is outside the scoped project %q", project, sp))
		return
	}
	if bound := s.boundProjects(r); len(bound) > 0 && !slices.Contains(bound, project) {
		writeError(w, http.StatusForbidden, "project_out_of_scope", fmt.Sprintf("project %q is outside token bound project(s): %s", project, strings.Join(bound, ", ")))
		return
	}
	if _, ok := s.enforceActionPolicy(w, r, policy.ActionTicketUpdate, policy.Resource{Project: project}); !ok {
		return
	}
	in.Type = req.Type
	in.Project = project
	in.Repository = req.Repository
	in.Tag = req.Tag
	in.Revision = req.Revision
	in.Source = hub.VersionSourcePost
	in.Actor = actor
	ev, err := s.hub.RecordVersionMarker(in)
	if errors.Is(err, store.ErrProjectNotAdopted) {
		writeError(w, http.StatusNotFound, "project_not_adopted", err.Error())
		return
	}
	if errors.Is(err, hub.ErrInvalidReleaseEvent) {
		writeError(w, http.StatusBadRequest, "invalid_release_event", err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "release_event_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, ev)
}

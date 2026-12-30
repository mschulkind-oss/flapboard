package server

import (
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

// Bounded bridge HTTP transport. Peers call these routes with a bearer token that the
// local hub resolves to a principal. Trust mode, allowed projects, visibilities, and tags
// come only from this hub's own BridgeConfig; nothing a sender asserts is honored.

// bridgeConfigByName returns the locally configured bridge with the given name.
func (s *Server) bridgeConfigByName(name string) (config.BridgeConfig, bool) {
	cfg := s.hub.Config()
	if cfg == nil {
		return config.BridgeConfig{}, false
	}
	for _, b := range cfg.Bridges {
		if b.Name == name {
			return b, true
		}
	}
	return config.BridgeConfig{}, false
}

// bridgeLocalForRemote maps a peer's project slug to a local allowlisted project. Anything
// outside the bridge allowlist fails closed.
func bridgeLocalForRemote(b config.BridgeConfig, remote string) (string, bool) {
	remote = normalizeAPISlug(remote)
	if remote == "" {
		return "", false
	}
	for _, p := range b.Projects {
		local := normalizeAPISlug(p)
		if local == "" {
			continue
		}
		mapped := local
		for k, v := range b.ProjectMap {
			if normalizeAPISlug(k) == local && strings.TrimSpace(v) != "" {
				mapped = normalizeAPISlug(v)
			}
		}
		if mapped == remote {
			return local, true
		}
	}
	return "", false
}

// bridgeLocalProjectsForPayload maps every ticket project in a payload to its local slug.
// ok is false when any ticket names a project outside the bridge allowlist.
func bridgeLocalProjectsForPayload(b config.BridgeConfig, payload model.BridgeSyncPayload) ([]string, bool) {
	var out []string
	for _, t := range payload.Tickets {
		local, ok := bridgeLocalForRemote(b, t.Project)
		if !ok {
			return nil, false
		}
		if !contains(out, local) {
			out = append(out, local)
		}
	}
	return out, true
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

// handleBridgeSync accepts an inbound payload for the named bridge. Each local project the
// payload touches must be discoverable and bridge:sync-able by the caller.
func (s *Server) handleBridgeSync(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	b, ok := s.bridgeConfigByName(name)
	if !ok {
		writeNotFoundItem(w)
		return
	}
	g := s.newReadGateForRequest(r)
	// Authorize access to the bridge itself before decoding payload bytes or consulting their
	// project mappings. The same 404 is used for an unknown bridge and a caller with no
	// discoverable, bridge:sync-authorized project on its allowlist.
	bridgeAuthorized := false
	var discoverableDecisions []policy.Decision
	for _, raw := range b.Projects {
		local := normalizeAPISlug(raw)
		if local == "" || !g.allowsProjectDiscover(local) {
			continue
		}
		dec := g.projectDecision(policy.ActionBridgeSync, local)
		discoverableDecisions = append(discoverableDecisions, dec)
		if dec.Allowed {
			bridgeAuthorized = true
			break
		}
	}
	if !bridgeAuthorized {
		if len(discoverableDecisions) == 0 {
			writeNotFoundItem(w)
			return
		}
		for _, dec := range discoverableDecisions {
			if !dec.Allowed {
				recordBindingAudit(r, g.principal, dec)
			}
		}
		writeNotFoundItem(w)
		return
	}
	var payload model.BridgeSyncPayload
	if !decodeSnapshotBody(w, r, &payload) {
		return
	}
	locals, mapped := bridgeLocalProjectsForPayload(b, payload)
	if !mapped {
		writeNotFoundItem(w)
		return
	}
	// Evaluate in sorted slug order so the audit does not depend on payload order.
	slices.Sort(locals)
	var decisions, denied []policy.Decision
	for _, local := range locals {
		if !g.allowsProjectDiscover(local) {
			writeNotFoundItem(w)
			return
		}
		dec := g.projectDecision(policy.ActionBridgeSync, local)
		decisions = append(decisions, dec)
		if !dec.Allowed {
			denied = append(denied, dec)
		}
	}
	// Record every deciding binding: each denying one on deny, otherwise every allowing one.
	recorded := decisions
	if len(denied) > 0 {
		recorded = denied
	}
	for _, dec := range recorded {
		recordBindingAudit(r, g.principal, dec)
	}
	if len(denied) > 0 {
		writeError(w, http.StatusForbidden, "forbidden", "caller may not bridge-sync this project")
		return
	}
	res, err := s.hub.ApplyBridgePayload(name, payload)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleBridgeExport returns the outbound payload for one allowlisted remote project.
// Optional since (RFC3339) limits output to changes after that instant.
func (s *Server) handleBridgeExport(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	b, ok := s.bridgeConfigByName(name)
	if !ok {
		writeNotFoundItem(w)
		return
	}
	local, ok := bridgeLocalForRemote(b, r.URL.Query().Get("project"))
	if !ok {
		writeNotFoundItem(w)
		return
	}
	var since time.Time
	if raw := strings.TrimSpace(r.URL.Query().Get("since")); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_since", "since must be RFC3339")
			return
		}
		since = parsed
	}
	g := s.newReadGateForRequest(r)
	if !g.allowsProjectDiscover(local) {
		writeNotFoundItem(w)
		return
	}
	if !g.allowsProject(policy.ActionBridgeSync, local) || !g.allowsProject(policy.ActionTicketRead, local) {
		writeError(w, http.StatusForbidden, "forbidden", "caller may not export this project over the bridge")
		return
	}
	payload, err := s.hub.ExportBridgePayload(name, local, since)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

// bridgeOutboxVisible reports whether a held outbound item may be shown to the reader: its
// bridge must still be configured, every ticket must map to an allowlisted local project,
// and the reader must be able to read each of those projects.
func (s *Server) bridgeOutboxVisible(gate *readGate, item model.BridgeOutboxItem) ([]string, bool) {
	b, ok := s.bridgeConfigByName(item.Bridge)
	if !ok || len(item.Payload.Tickets) == 0 {
		return nil, false
	}
	locals, mapped := bridgeLocalProjectsForPayload(b, item.Payload)
	if !mapped {
		return nil, false
	}
	for _, local := range locals {
		if !gate.allowsProjectRead(local) {
			return nil, false
		}
	}
	return locals, true
}

// webBridgeOutboxVisible reports whether the web caller may act on the held bridge item id.
func (s *Server) webBridgeOutboxVisible(r *http.Request, id string) bool {
	item, err := s.hub.Store().GetBridgeOutboxItem(id)
	if err != nil {
		return false
	}
	_, ok := s.bridgeOutboxVisible(s.newWebReadGateForRequest(r), item)
	return ok
}

// handleWebOutboxBridgeApprove sends one held bridge payload to its peer. Host admin only.
func (s *Server) handleWebOutboxBridgeApprove(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	id := r.PathValue("id")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	if !s.webBridgeOutboxVisible(r, id) {
		writeUIMutationError(w, r, http.StatusNotFound, "not found")
		return
	}
	updated, err := s.hub.ApproveBridgeOutboxItem(r.Context(), id, s.outboxHumanActor(r))
	// A failed send is recorded on the item (status failed, last_error) and shown on /outbox.
	if err != nil && updated.Status != model.BridgeOutboxFailed {
		s.writeOutboxGateError(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

// handleWebOutboxBridgeReject discards one held bridge payload without sending. Host admin only.
func (s *Server) handleWebOutboxBridgeReject(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeUIMutationError(w, r, http.StatusBadRequest, "invalid form submission")
		return
	}
	id := r.PathValue("id")
	redirectTarget := sanitizeRedirectPath(r.PostFormValue("redirect"), "/outbox")
	if !s.webBridgeOutboxVisible(r, id) {
		writeUIMutationError(w, r, http.StatusNotFound, "not found")
		return
	}
	if _, err := s.hub.RejectBridgeOutboxItem(id, s.outboxHumanActor(r)); err != nil {
		s.writeOutboxGateError(w, r, err)
		return
	}
	writeUIMutationOK(w, r, redirectTarget)
}

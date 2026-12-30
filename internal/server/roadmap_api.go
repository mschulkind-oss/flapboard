package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// Roadmap and docs HTTP API. Reads come from the SQLite index; sync writes the canonical
// snapshot through the hub. Every read is gated by compartment + visibility: an unknown,
// unreadable, or out-of-scope project or item yields the same 404 so existence never leaks.

// normalizeAPISlug canonicalizes a project slug taken from a request path.
func normalizeAPISlug(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

// writeNotFoundItem writes the single response shared by every unreadable project or item.
func writeNotFoundItem(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "not_found", "not found")
}

// itemAllowed reports whether the gate's principal may read one roadmap entry or doc in project.
// It requires project discovery, then evaluates action against the item's own visibility and
// audience tags within the project's compartment.
func (g *readGate) itemAllowed(action, project, visibility string, audience []string) bool {
	if g.loadErr {
		return false
	}
	slug := normalizeAPISlug(project)
	if !g.allowsProjectDiscover(slug) {
		return false
	}
	if action == policy.ActionRoadmapRead && g.roadmapViewFor(slug).kind == viewAudience && model.NormalizeVisibility(visibility) != model.VisibilityPublic {
		return false
	}
	if action == policy.ActionRoadmapRead && model.NormalizeVisibility(visibility) == model.VisibilityPublic && g.publicRoadmapWithdrawn(slug) {
		return false
	}
	res := policy.Resource{Project: slug, Visibility: model.NormalizeVisibility(visibility), AudienceTags: audience}
	if proj, ok := g.projects[slug]; ok {
		res.TargetBoundary = proj.EffectiveBoundary()
	}
	return g.eng.Evaluate(context.Background(), policy.Request{
		Principal: g.principal,
		Action:    action,
		Resource:  res,
	}).Allowed
}

// visibleProject returns the request's read gate when the project is discoverable and exists.
// Otherwise it writes the shared 404 and returns false.
func (s *Server) visibleProject(w http.ResponseWriter, r *http.Request, slug string) (*readGate, bool) {
	g := s.newReadGateForRequest(r)
	if !g.allowsProjectDiscover(slug) {
		writeNotFoundItem(w)
		return nil, false
	}
	if _, err := s.hub.Store().GetProject(slug); err != nil {
		writeNotFoundItem(w)
		return nil, false
	}
	return g, true
}

// decodeSnapshotBody decodes a sync payload capped at model.MaxSnapshotBytes. An oversized body
// yields 413 Payload Too Large; malformed JSON yields 400.
func decodeSnapshotBody(w http.ResponseWriter, r *http.Request, v any) bool {
	body := http.MaxBytesReader(w, r.Body, model.MaxSnapshotBytes)
	if err := json.NewDecoder(body).Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "snapshot payload exceeds 1 MiB limit")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid snapshot payload: "+err.Error())
		return false
	}
	return true
}

// writeSyncError maps hub sync failures onto HTTP statuses.
func writeSyncError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeNotFoundItem(w)
	case errors.Is(err, store.ErrSnapshotTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "snapshot payload exceeds 1 MiB limit")
	case errors.Is(err, hub.ErrRoadmapSourceMismatch):
		writeError(w, http.StatusConflict, "roadmap_source_mismatch", "source_repo does not match the effective roadmap source")
	case errors.Is(err, hub.ErrAudienceInvalid):
		writeError(w, http.StatusConflict, "audience_invalid", "audience configuration is invalid")
	case errors.Is(err, store.ErrStaleVersion):
		writeError(w, http.StatusConflict, "stale_version", "version is no longer current")
	case errors.Is(err, store.ErrNoApprovedVersion):
		writeError(w, http.StatusConflict, "no_approved_version", "audience has no approved version")
	case errors.Is(err, hub.ErrInvalidVerification):
		writeError(w, http.StatusBadRequest, "invalid_verification", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "sync_failed", err.Error())
	}
}

// authorizeSync checks that the caller may discover the project and push snapshots to it.
// Undiscoverable projects get the shared 404; discoverable but non-owned ones get 403.
func (s *Server) authorizeSync(w http.ResponseWriter, r *http.Request, slug, action string) bool {
	g := s.newReadGateForRequest(r)
	if !g.allowsProjectDiscover(slug) {
		writeNotFoundItem(w)
		return false
	}
	dec := g.projectDecision(action, slug)
	recordBindingAudit(r, g.principal, dec)
	if !dec.Allowed {
		writeError(w, http.StatusForbidden, "forbidden", "caller may not sync this project")
		return false
	}
	return true
}

func (s *Server) handleSyncRoadmap(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	if !s.authorizeSync(w, r, slug, policy.ActionRoadmapSync) {
		return
	}
	var snap model.RoadmapSnapshot
	if !decodeSnapshotBody(w, r, &snap) {
		return
	}
	res, err := s.hub.SyncRoadmap(slug, snap)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSyncDocs(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	if !s.authorizeSync(w, r, slug, policy.ActionDocSync) {
		return
	}
	var snap model.DocsSnapshot
	if !decodeSnapshotBody(w, r, &snap) {
		return
	}
	res, err := s.hub.SyncDocs(slug, snap)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// projectEntryLinks drops ticket links the caller may not read from an audience view entry, so the
// served entries and their content hash carry no withheld ticket reference.
func (g *readGate) projectEntryLinks(e model.RoadmapEntry) model.RoadmapEntry {
	if id := strings.TrimSpace(e.MaterializedTicket); id == "" || !g.ticketIDReadable(id) {
		// A withheld binding also withholds its rebind state, so neither the flag nor the hash reveals it.
		e.MaterializedTicket = ""
		e.NeedsRebind = false
	}
	var kept []string
	for _, id := range e.OriginatingTickets {
		if id = strings.TrimSpace(id); id != "" && g.ticketIDReadable(id) {
			kept = append(kept, id)
		}
	}
	e.OriginatingTickets = kept
	return e
}

// sourceVerificationWire projects the effective public source verification for the caller. Owners
// get the full record; audience views get only D8's allowlist (status and verified_at); other
// source views get the provenance fields, with source_revision and source_url only when verified.
func (g *readGate) sourceVerificationWire(slug string, kind string) map[string]any {
	st := g.publicRoadmapState(slug)
	eff := st.Effective
	if eff == nil {
		return nil
	}
	if policy.IsOwnerPrincipal(g.principal, slug) {
		out := map[string]any{"status": eff.Status, "reason": eff.Reason, "content_hash": eff.ContentHash,
			"source_repo": eff.SourceRepo, "source_path": eff.SourcePath, "source_ref": eff.SourceRef,
			"source_revision": eff.SourceRevision, "source_url": eff.SourceURL, "public_managed": eff.PublicManaged}
		if eff.VerifiedAt != nil {
			out["verified_at"] = eff.VerifiedAt
		}
		return out
	}
	out := map[string]any{"status": eff.Status}
	if eff.VerifiedAt != nil {
		out["verified_at"] = eff.VerifiedAt
	}
	if kind == viewAudience {
		return out
	}
	out["reason"] = eff.Reason
	out["source_repo"] = eff.SourceRepo
	out["source_path"] = eff.SourcePath
	if eff.Status == model.VerificationVerified {
		out["source_revision"] = eff.SourceRevision
		out["source_url"] = eff.SourceURL
	}
	return out
}

func (s *Server) handleRetrievePublicRoadmap(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	if !s.authorizeSync(w, r, slug, policy.ActionRoadmapSync) {
		return
	}
	res, err := s.hub.RetrievePublicRoadmap(r.Context(), slug)
	switch {
	case errors.Is(err, hub.ErrPublicRoadmapNotEnabled):
		writeError(w, http.StatusConflict, "public_roadmap_not_enabled", "public roadmap retrieval is not enabled for this project")
		return
	case errors.Is(err, store.ErrNotFound):
		writeNotFoundItem(w)
		return
	case res.Verification.Status == model.VerificationFailed:
		msg := res.Verification.Reason
		if err != nil {
			msg = err.Error()
		}
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":        "public_roadmap_verification_failed",
			"message":      msg,
			"verification": res.Verification,
		})
		return
	case err != nil:
		writeError(w, http.StatusInternalServerError, "retrieve_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project":      slug,
		"content_hash": res.ContentHash,
		"no_op":        res.NoOp,
		"synced_at":    res.SyncedAt,
		"verification": res.Verification,
	})
}

// roadmapRows is one roadmap read bound to a single public roadmap state: the index entries and the
// snapshot fingerprint were read between two equal reads of that state.
type roadmapRows struct {
	entries  []model.RoadmapEntry
	hash     string
	syncedAt time.Time
	hashErr  error
}

// roadmapReadHook, when set by tests, runs between the entry read and the fingerprint read of
// stableRoadmapRows so a test can interleave a snapshot or verification change.
var roadmapReadHook func(slug string)

// roadmapRowsAttempts bounds how often stableRoadmapRows re-reads a changing public roadmap.
const roadmapRowsAttempts = 3

// stableRoadmapRows loads slug's roadmap rows so they and the public roadmap state used to filter
// them describe the same snapshot. The state is read before and after the rows; a change between the
// two reads retries. If the state keeps changing, public content is withheld for this request.
func (g *readGate) stableRoadmapRows(slug string) (roadmapRows, error) {
	slug = normalizeAPISlug(slug)
	var out roadmapRows
	for attempt := 0; attempt < roadmapRowsAttempts; attempt++ {
		before := g.srv.hub.PublicRoadmapState(slug)
		entries, err := g.srv.hub.Index().ListRoadmapEntries(slug)
		if err != nil {
			return out, err
		}
		if roadmapReadHook != nil {
			roadmapReadHook(slug)
		}
		hash, syncedAt, hashErr := g.srv.hub.Index().GetSnapshotHash(slug, "roadmap")
		out = roadmapRows{entries: entries, hash: hash, syncedAt: syncedAt, hashErr: hashErr}
		after := g.srv.hub.PublicRoadmapState(slug)
		if reflect.DeepEqual(before, after) {
			g.setPublicRoadmapState(slug, after)
			return out, nil
		}
	}
	g.setPublicRoadmapState(slug, hub.PublicRoadmapStatus{
		Withdrawn: true,
		Effective: &model.RoadmapVerificationRecord{Status: model.VerificationFailed, Reason: "public roadmap changed during read"},
	})
	out.hash, out.syncedAt, out.hashErr = "", time.Time{}, nil
	return out, nil
}

func (s *Server) handleListRoadmap(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	g, ok := s.visibleProject(w, r, slug)
	if !ok {
		return
	}
	rows, err := g.stableRoadmapRows(slug)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_roadmap_failed", err.Error())
		return
	}
	out := make([]model.RoadmapEntry, 0, len(rows.entries))
	for _, e := range rows.entries {
		if g.itemAllowed(policy.ActionRoadmapRead, slug, e.Visibility, e.AudienceTags) {
			out = append(out, e)
		}
	}
	view := g.roadmapViewFor(slug)
	if view.kind == viewAudience {
		var syncedAt time.Time
		sourceCount := len(out)
		if view.state == viewStateServed && view.version != nil {
			syncedAt = view.version.Publication.PublishedAt
			out = append(out, view.version.Snapshot.Entries...)
		}
		for i := range out {
			out[i].SyncedAt = time.Time{}
			if i >= sourceCount {
				out[i].SyncedAt = syncedAt
			}
			out[i] = g.projectEntryLinks(out[i])
		}
		hash, err := s.hub.RoadmapEntriesHash(out)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "list_roadmap_failed", err.Error())
			return
		}
		resp := map[string]any{
			"project":      slug,
			"content_hash": hash,
			"synced_at":    syncedAt,
			"entries":      out,
			"view":         view.wire(),
		}
		if sv := g.sourceVerificationWire(slug, viewAudience); sv != nil {
			resp["source_verification"] = sv
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	for i := range out {
		out[i] = g.projectEntryLinks(out[i])
	}
	hash, syncedAt := rows.hash, rows.syncedAt
	if rows.hashErr != nil {
		hash, syncedAt = "", time.Time{}
	}
	if g.publicRoadmapWithdrawn(slug) && len(out) == 0 {
		// Withdrawn public content must not leak its snapshot fingerprint to non-owners.
		hash, syncedAt = "", time.Time{}
	}
	resp := map[string]any{
		"project":      slug,
		"content_hash": hash,
		"synced_at":    syncedAt,
		"entries":      out,
	}
	if sv := g.sourceVerificationWire(slug, viewSource); sv != nil {
		resp["source_verification"] = sv
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListDocs(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	g, ok := s.visibleProject(w, r, slug)
	if !ok {
		return
	}
	docs, err := s.hub.Index().ListProjectDocs(slug)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_docs_failed", err.Error())
		return
	}
	out := make([]model.DocEntry, 0, len(docs))
	for _, d := range docs {
		if !g.itemAllowed(policy.ActionDocRead, slug, d.Visibility, d.AudienceTags) {
			continue
		}
		// The index lists metadata; bodies are fetched per document.
		d.Body = ""
		out = append(out, d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": slug, "docs": out})
}

func (s *Server) handleGetDoc(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	g, ok := s.visibleProject(w, r, slug)
	if !ok {
		return
	}
	repoPath := model.NormalizeRepoPath(r.PathValue("path"))
	doc, err := s.hub.Index().GetProjectDoc(slug, repoPath)
	if err != nil {
		writeNotFoundItem(w)
		return
	}
	if !g.itemAllowed(policy.ActionDocRead, slug, doc.Visibility, doc.AudienceTags) {
		writeNotFoundItem(w)
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

type materializeRoadmapReq struct {
	RepoKey string `json:"repo_key"`
}

// handleMaterializeRoadmap lazily promotes one readable roadmap entry into a kind: roadmap
// ticket. The first call creates it (201); later calls return the existing ticket (200).
func (s *Server) handleMaterializeRoadmap(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireActor(w, r)
	if !ok {
		return
	}
	slug := normalizeAPISlug(r.PathValue("slug"))
	var req materializeRoadmapReq
	if !decodeSnapshotBody(w, r, &req) {
		return
	}
	repoKey := strings.TrimSpace(req.RepoKey)
	if repoKey == "" {
		writeError(w, http.StatusBadRequest, "missing_repo_key", "repo_key is required")
		return
	}
	g, ok := s.visibleProject(w, r, slug)
	if !ok {
		return
	}
	entry, err := s.hub.Index().GetRoadmapEntry(slug, repoKey)
	if err != nil {
		writeNotFoundItem(w)
		return
	}
	if !g.itemAllowed(policy.ActionRoadmapRead, slug, entry.Visibility, entry.AudienceTags) {
		writeNotFoundItem(w)
		return
	}
	if _, ok := s.enforceActionPolicy(w, r, policy.ActionTicketFile, policy.Resource{Project: slug}); !ok {
		return
	}
	view := g.roadmapViewFor(slug)
	if s.roadmapMaterializeHook != nil {
		s.roadmapMaterializeHook()
	}
	// Bind materialization to the entry authorized above: a sync that replaced the key in between refuses.
	t, created, err := s.hub.MaterializeRoadmapEntry(hub.MaterializeRoadmapInput{Project: slug, RepoKey: repoKey, Actor: actor, Authorized: &entry})
	if err != nil {
		if errors.Is(err, hub.ErrRoadmapEntryChanged) {
			writeError(w, http.StatusConflict, "roadmap_entry_changed", "roadmap entry changed since it was authorized; retry")
			return
		}
		writeSyncError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	// Authorize the returned content on a fresh gate. The request gate's cached publication state and
	// verification decision are not reused, so an opt-out or view change after authorization refuses.
	fresh := s.newReadGateForRequest(r)
	if fresh.loadErr || fresh.roadmapViewFor(slug).kind != view.kind {
		writeNotFoundItem(w)
		return
	}
	if view.kind == viewAudience {
		if !fresh.allowsTicket(t) {
			writeNotFoundItem(w)
			return
		}
		t = fresh.sanitizeTicket(t)
	} else {
		if !fresh.allowsTicket(t) {
			writeNotFoundItem(w)
			return
		}
		if vis, _ := s.hub.ResolveTicketVisibility(t); model.NormalizeVisibility(vis) == model.VisibilityPublic && fresh.publicRoadmapWithdrawn(slug) {
			writeNotFoundItem(w)
			return
		}
		t = fresh.sanitizeTicket(t)
	}
	writeJSON(w, status, map[string]any{"ticket": t, "created": created})
}

// handleGetCharter serves GET /v1/projects/{slug}/charter. Disclosure comes only from sharing.yaml.
// It never requires or reveals project:discover, so every non-served case returns the shared 404.
func (s *Server) handleGetCharter(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	g := s.newReadGateForRequest(r)
	if g.loadErr || (g.bound != nil && !slices.Contains(g.bound, slug)) {
		writeNotFoundItem(w)
		return
	}
	proj, err := s.hub.Store().GetProject(slug)
	if err != nil {
		writeNotFoundItem(w)
		return
	}
	sharing, err := s.hub.ProjectSharing(slug)
	if err != nil || sharing == nil || sharing.Charter == nil {
		writeNotFoundItem(w)
		return
	}
	charter, err := s.hub.GetCharter(slug)
	if err != nil {
		writeNotFoundItem(w)
		return
	}
	dec := g.eng.Evaluate(r.Context(), policy.Request{
		Principal: g.principal,
		Action:    policy.ActionCharterRead,
		Resource: policy.Resource{
			Project:        slug,
			TargetBoundary: proj.EffectiveBoundary(),
			Visibility:     model.NormalizeVisibility(sharing.Charter.Visibility),
			AudienceTags:   sharing.Charter.Audience,
		},
	})
	if !dec.Allowed {
		writeNotFoundItem(w)
		return
	}
	writeJSON(w, http.StatusOK, charter)
}

type publishCharterReq struct {
	Title          string `json:"title"`
	Body           string `json:"body"`
	SourceRepo     string `json:"source_repo,omitempty"`
	SourceRevision string `json:"source_revision,omitempty"`
}

// handlePublishCharter serves PUT /v1/projects/{slug}/charter. It publishes the canonical charter
// record and never changes sharing.yaml, so disclosure cannot widen through publishing.
func (s *Server) handlePublishCharter(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	if !s.authorizeSync(w, r, slug, policy.ActionDocSync) {
		return
	}
	var req publishCharterReq
	if !decodeSnapshotBody(w, r, &req) {
		return
	}
	c, noOp, err := s.hub.PublishCharter(slug, hub.PublishCharterInput{
		Title:          req.Title,
		Body:           req.Body,
		SourceRepo:     req.SourceRepo,
		SourceRevision: req.SourceRevision,
		PublishedBy:    s.principalFromRequest(r).ID,
	})
	if errors.Is(err, hub.ErrInvalidCharter) {
		writeError(w, http.StatusBadRequest, "invalid_charter", err.Error())
		return
	}
	if err != nil {
		writeSyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project":      slug,
		"content_hash": c.ContentHash,
		"published_at": c.PublishedAt,
		"no_op":        noOp,
	})
}

// requireOwnerPrincipal allows only owner principals of slug. Anyone else gets 403 with no records.
func (s *Server) requireOwnerPrincipal(w http.ResponseWriter, r *http.Request, slug string) bool {
	if !policy.IsOwnerPrincipal(s.principalFromRequest(r), slug) {
		writeError(w, http.StatusForbidden, "forbidden", "owner principal required")
		return false
	}
	return true
}

// handleListAudienceVersions serves GET /v1/projects/{slug}/roadmap/versions for owners only.
func (s *Server) handleListAudienceVersions(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	if !s.authorizeSync(w, r, slug, policy.ActionRoadmapSync) || !s.requireOwnerPrincipal(w, r, slug) {
		return
	}
	listing, err := s.hub.AudienceVersionListing(slug)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	g := s.newReadGateForRequest(r)
	uncovered := []string{}
	rollbackReady := listing.SharingParsed
	for _, a := range listing.Audiences {
		if len(a.Principals) == 0 {
			continue
		}
		if !g.eng.AudienceForbidCovered(slug, a.Principals) {
			uncovered = append(uncovered, a.Name)
			rollbackReady = false
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project":                        slug,
		"repositories":                   listing.Repositories,
		"roadmap_source":                 listing.RoadmapSource,
		"roadmap_source_invalid":         listing.RoadmapSourceInvalid,
		"sharing_errors":                 listing.SharingErrors,
		"audience_errors":                listing.AudienceErrors,
		"audiences":                      listing.Audiences,
		"source_verification":            listing.SourceVerification,
		"public_roadmap":                 listing.PublicRoadmap,
		"public_roadmap_errors":          listing.PublicRoadmapErrors,
		"source_verification_superseded": listing.SourceVerificationSuperseded,
		"rollback_ready":                 rollbackReady,
		"rollback_uncovered":             uncovered,
	})
}

// handlePublishAudienceVersion serves POST /v1/projects/{slug}/roadmap/versions/{audience}.
func (s *Server) handlePublishAudienceVersion(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	if !s.authorizeSync(w, r, slug, policy.ActionRoadmapSync) || !s.requireOwnerPrincipal(w, r, slug) {
		return
	}
	var snap model.RoadmapSnapshot
	if !decodeSnapshotBody(w, r, &snap) {
		return
	}
	res, err := s.hub.PublishAudienceVersion(slug, r.PathValue("audience"), snap, s.principalFromRequest(r).ID)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// handleRefreshAudienceVersion serves POST .../roadmap/versions/{audience}/refresh. Owners may
// refresh any audience; any other caller only its first matching audience. Everything else gets 404.
func (s *Server) handleRefreshAudienceVersion(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	audience := r.PathValue("audience")
	g := s.newReadGateForRequest(r)
	if g.loadErr {
		writeNotFoundItem(w)
		return
	}
	sharing, err := s.hub.ProjectSharing(slug)
	if err != nil || sharing == nil {
		writeNotFoundItem(w)
		return
	}
	p := s.principalFromRequest(r)
	if !policy.IsOwnerPrincipal(p, slug) {
		if (p.ScopeProject != "" && p.ScopeProject != slug) || (len(p.Projects) > 0 && !slices.Contains(p.Projects, slug)) {
			writeNotFoundItem(w)
			return
		}
		first := ""
		for _, a := range sharing.RoadmapAudiences {
			if g.eng.PrincipalMatchesSelectors(p, slug, a.Principals) {
				first = a.Name
				break
			}
		}
		if first == "" || first != audience {
			writeNotFoundItem(w)
			return
		}
	}
	if err := s.hub.RequestAudienceRefresh(slug, audience); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeNotFoundItem(w)
			return
		}
		writeSyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": slug, "audience": audience, "refresh_requested": true})
}

type recordVerificationReq struct {
	Audience    string `json:"audience,omitempty"`
	ContentHash string `json:"content_hash,omitempty"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
}

// handleRecordRoadmapVerification serves POST /v1/projects/{slug}/roadmap/verification. It never
// writes publication fields.
func (s *Server) handleRecordRoadmapVerification(w http.ResponseWriter, r *http.Request) {
	slug := normalizeAPISlug(r.PathValue("slug"))
	if !s.authorizeSync(w, r, slug, policy.ActionRoadmapSync) || !s.requireOwnerPrincipal(w, r, slug) {
		return
	}
	var req recordVerificationReq
	if !decodeSnapshotBody(w, r, &req) {
		return
	}
	rec, err := s.hub.RecordRoadmapVerification(slug, req.Audience, req.ContentHash, req.Status, req.Reason)
	if err != nil {
		writeSyncError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

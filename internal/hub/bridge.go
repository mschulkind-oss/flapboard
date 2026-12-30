package hub

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// bridgeAdapterPrefix namespaces ExternalRef adapters and comment ExternalIDs that
// were created by a bridge. Anything carrying it is never re-exported as new work,
// which is the echo-loop guard.
const bridgeAdapterPrefix = "bridge:"

// BridgeSyncResult summarizes one BridgeSync run.
type BridgeSyncResult struct {
	Bridge    string
	Direction string
	// Sent counts tickets delivered in a same_trust push.
	Sent int
	// Held is 1 when a cross_trust push was parked in the outbox (or 0 when the
	// identical payload was already held), with zero bytes sent.
	Held int
	// Inbound accumulates the results of applying pulled payloads.
	Inbound model.BridgeApplyResult
}

// BridgeTransport moves bridge payloads to a peer hub.
type BridgeTransport interface {
	Sync(ctx context.Context, b config.BridgeConfig, payload model.BridgeSyncPayload) (model.BridgeApplyResult, error)
	Export(ctx context.Context, b config.BridgeConfig, project string, since time.Time) (model.BridgeSyncPayload, error)
}

// HTTPBridgeTransport speaks the bridge HTTP API with Bearer auth:
// POST /v1/bridges/{name}/sync and GET /v1/bridges/{name}/export?project=...[&since=...].
type HTTPBridgeTransport struct {
	Client *http.Client
}

func (t *HTTPBridgeTransport) httpClient() *http.Client {
	if t.Client != nil {
		return t.Client
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func bridgeToken(b config.BridgeConfig) (string, error) {
	if tok := strings.TrimSpace(b.Token); tok != "" {
		return tok, nil
	}
	if b.TokenFile == "" {
		return "", fmt.Errorf("bridge %q: no token configured", b.Name)
	}
	raw, err := os.ReadFile(b.TokenFile)
	if err != nil {
		return "", fmt.Errorf("bridge %q: read token file: %w", b.Name, err)
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", fmt.Errorf("bridge %q: token file is empty", b.Name)
	}
	return tok, nil
}

func (t *HTTPBridgeTransport) do(ctx context.Context, b config.BridgeConfig, method, path string, q url.Values, body []byte, out any) error {
	tok, err := bridgeToken(b)
	if err != nil {
		return err
	}
	u := strings.TrimRight(b.RemoteURL, "/") + "/v1/bridges/" + url.PathEscape(b.Name) + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("bridge %q: build request: %w", b.Name, err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := t.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("bridge %q: %s %s: %w", b.Name, method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("bridge %q: read response: %w", b.Name, err)
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("bridge %q: remote %s %s returned %s: %s", b.Name, method, path, resp.Status, strings.TrimSpace(string(raw)))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("bridge %q: decode response: %w", b.Name, err)
	}
	return nil
}

// Sync POSTs payload to the remote /v1/bridges/{name}/sync endpoint.
func (t *HTTPBridgeTransport) Sync(ctx context.Context, b config.BridgeConfig, payload model.BridgeSyncPayload) (model.BridgeApplyResult, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return model.BridgeApplyResult{}, fmt.Errorf("bridge %q: encode payload: %w", b.Name, err)
	}
	var res model.BridgeApplyResult
	if err := t.do(ctx, b, http.MethodPost, "/sync", nil, body, &res); err != nil {
		return model.BridgeApplyResult{}, err
	}
	return res, nil
}

// Export GETs the remote /v1/bridges/{name}/export endpoint for one project.
func (t *HTTPBridgeTransport) Export(ctx context.Context, b config.BridgeConfig, project string, since time.Time) (model.BridgeSyncPayload, error) {
	q := url.Values{}
	q.Set("project", project)
	if !since.IsZero() {
		q.Set("since", since.UTC().Format(time.RFC3339))
	}
	var payload model.BridgeSyncPayload
	if err := t.do(ctx, b, http.MethodGet, "/export", q, nil, &payload); err != nil {
		return model.BridgeSyncPayload{}, err
	}
	return payload, nil
}

// findBridge returns the configured bridge with the given name.
func (h *Hub) findBridge(name string) (config.BridgeConfig, error) {
	if cfg := h.Config(); cfg != nil {
		for _, b := range cfg.Bridges {
			if b.Name == name {
				return b, nil
			}
		}
	}
	return config.BridgeConfig{}, fmt.Errorf("unknown bridge %q", name)
}

// bridgeTrustMode returns the effective trust mode. Anything other than an explicit
// same_trust fails closed to cross_trust.
func bridgeTrustMode(b config.BridgeConfig) string {
	if strings.EqualFold(strings.TrimSpace(b.TrustMode), model.BridgeTrustSame) {
		return model.BridgeTrustSame
	}
	return model.BridgeTrustCross
}

func bridgeHasProject(b config.BridgeConfig, local string) bool {
	for _, p := range b.Projects {
		if strings.EqualFold(strings.TrimSpace(p), local) {
			return true
		}
	}
	return false
}

// bridgeRemoteSlug maps a local project slug to the peer's slug via project_map.
func bridgeRemoteSlug(b config.BridgeConfig, local string) string {
	for k, v := range b.ProjectMap {
		if strings.EqualFold(strings.TrimSpace(k), local) && strings.TrimSpace(v) != "" {
			return strings.ToLower(strings.TrimSpace(v))
		}
	}
	return local
}

// bridgeLocalSlug maps a peer's slug back to a local allowlisted project.
func bridgeLocalSlug(b config.BridgeConfig, remote string) (string, bool) {
	for _, p := range b.Projects {
		local := strings.ToLower(strings.TrimSpace(p))
		if local != "" && bridgeRemoteSlug(b, local) == remote {
			return local, true
		}
	}
	return "", false
}

// bridgeVisibilityAllowed reports whether a ticket visibility tier may cross the
// bridge. private never crosses, and only the configured tiers are allowed.
func bridgeVisibilityAllowed(b config.BridgeConfig, vis string) bool {
	v := model.NormalizeVisibility(vis)
	if v == model.VisibilityPrivate {
		return false
	}
	for _, allowed := range b.Visibilities {
		if strings.EqualFold(strings.TrimSpace(allowed), v) {
			return true
		}
	}
	return false
}

// bridgeTagAllowed applies the bridge's case-insensitive tag allowlist. An empty
// allowlist places no restriction on tags.
func bridgeTagAllowed(b config.BridgeConfig, tags []string) bool {
	if len(b.Tags) == 0 {
		return true
	}
	for _, t := range tags {
		for _, allowed := range b.Tags {
			if strings.EqualFold(strings.TrimSpace(t), strings.TrimSpace(allowed)) {
				return true
			}
		}
	}
	return false
}

// bridgeCommentVisibility returns the normalized comment tier; "" means internal.
func bridgeCommentVisibility(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return model.VisibilityInternal
	}
	return v
}

// bridgeInboundCommentVisibility applies the local trust policy to an inbound
// comment tier. cross_trust admits only explicit public comments; same_trust
// admits public and internal (empty means internal and stays internal). Private,
// unknown, and other tiers are rejected. ok=false means skip.
func bridgeInboundCommentVisibility(trust, v string) (string, bool) {
	vis := bridgeCommentVisibility(v)
	if trust == model.BridgeTrustSame {
		switch vis {
		case model.VisibilityPublic, model.VisibilityInternal:
			return vis, true
		}
		return "", false
	}
	if strings.TrimSpace(v) != "" && vis == model.VisibilityPublic {
		return vis, true
	}
	return "", false
}

// bridgeCommentEligible decides whether a local comment may leave on the bridge.
// cross_trust sends only public comments; same_trust also sends internal ones.
// Bridge-imported comments and unsent GitHub drafts never leave.
func bridgeCommentEligible(trust string, c model.Comment, since time.Time) bool {
	if strings.HasPrefix(c.ExternalID, bridgeAdapterPrefix) {
		return false
	}
	if c.ExternalState == "pending_approval" || c.ExternalState == "rejected" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(c.Sensitivity), model.SensitivityPrivate) {
		return false
	}
	if !since.IsZero() && !c.CreatedAt.After(since) {
		return false
	}
	switch bridgeCommentVisibility(c.Visibility) {
	case model.VisibilityPublic:
		return true
	case model.VisibilityInternal:
		return trust == model.BridgeTrustSame
	default:
		return false
	}
}

func bridgeCommentPayloads(trust string, comments []model.Comment, since time.Time) []model.BridgeCommentPayload {
	var out []model.BridgeCommentPayload
	for _, c := range comments {
		if !bridgeCommentEligible(trust, c, since) {
			continue
		}
		out = append(out, model.BridgeCommentPayload{
			RemoteID:   c.ID,
			Author:     c.Author,
			Body:       c.Body,
			Visibility: bridgeCommentVisibility(c.Visibility),
			CreatedAt:  c.CreatedAt,
		})
	}
	return out
}

// bridgeOriginRef splits the ExternalRef key of a bridge-originated ticket
// ("<remote project>/<remote ticket ID>") into its parts.
func bridgeOriginRef(t model.Ticket) (string, string, bool) {
	if t.ExternalRef == nil {
		return "", "", false
	}
	key := t.ExternalRef.Key
	i := strings.LastIndex(key, "/")
	if i <= 0 || i == len(key)-1 {
		return "", "", false
	}
	return key[:i], key[i+1:], true
}

// ExportBridgePayload builds the outbound payload for bridge name. project limits
// the export to one allowlisted local project; "" exports every allowlisted project.
// Only tickets and comments that pass the visibility, tag, and echo rules are included.
func (h *Hub) ExportBridgePayload(name, project string, since time.Time) (model.BridgeSyncPayload, error) {
	b, err := h.findBridge(name)
	if err != nil {
		return model.BridgeSyncPayload{}, err
	}
	trust := bridgeTrustMode(b)

	var projects []string
	if local := strings.ToLower(strings.TrimSpace(project)); local != "" {
		if !bridgeHasProject(b, local) {
			return model.BridgeSyncPayload{}, fmt.Errorf("project %q is not in bridge %q allowlist", project, name)
		}
		projects = []string{local}
	} else {
		for _, p := range b.Projects {
			projects = append(projects, strings.ToLower(strings.TrimSpace(p)))
		}
		sort.Strings(projects)
	}

	out := model.BridgeSyncPayload{Bridge: name}
	for _, local := range projects {
		tickets, err := h.ListTickets(index.ListFilter{Projects: []string{local}})
		if err != nil {
			return model.BridgeSyncPayload{}, err
		}
		sort.Slice(tickets, func(i, j int) bool { return tickets[i].ID < tickets[j].ID })
		for _, t := range tickets {
			_, comments, err := h.GetTicket(t.ID, "")
			if err != nil {
				return model.BridgeSyncPayload{}, err
			}

			if t.ExternalRef != nil && strings.HasPrefix(t.ExternalRef.Adapter, bridgeAdapterPrefix) {
				// Only tickets this bridge created are reply targets; anything from
				// another bridge would be a multi-hop echo.
				if t.ExternalRef.Adapter != bridgeAdapterPrefix+name {
					continue
				}
				remoteProj, originID, ok := bridgeOriginRef(t)
				if !ok {
					continue
				}
				// The reply carrier is only as shareable as the local ticket is now:
				// a ticket made private or de-tagged after import must not cross.
				if !h.bridgeTicketAllowed(b, t) {
					continue
				}
				cs := bridgeCommentPayloads(trust, comments, since)
				if len(cs) == 0 {
					continue
				}
				out.Tickets = append(out.Tickets, model.BridgeTicketPayload{
					RemoteID:       t.ID,
					OriginTicketID: originID,
					Project:        remoteProj,
					CreatedAt:      t.CreatedAt,
					UpdatedAt:      t.UpdatedAt,
					Comments:       cs,
				})
				continue
			}

			if t.Draft || t.Kind == model.KindRoadmap {
				continue
			}
			vis, tags := h.ResolveTicketVisibility(t)
			if !bridgeVisibilityAllowed(b, vis) {
				continue
			}
			combined := append(append([]string{}, tags...), t.Topics...)
			combined = append(combined, t.Labels...)
			if !bridgeTagAllowed(b, combined) {
				continue
			}
			cs := bridgeCommentPayloads(trust, comments, since)
			if !since.IsZero() && !t.UpdatedAt.After(since) && len(cs) == 0 {
				continue
			}
			out.Tickets = append(out.Tickets, model.BridgeTicketPayload{
				RemoteID:     t.ID,
				Project:      bridgeRemoteSlug(b, local),
				Kind:         t.Kind,
				Title:        t.Title,
				Body:         t.Body,
				Status:       t.Status,
				Priority:     t.Priority,
				Labels:       t.Labels,
				Topics:       t.Topics,
				Reporter:     t.Reporter,
				Visibility:   model.NormalizeVisibility(vis),
				AudienceTags: tags,
				SourceRef:    t.SourceRef,
				CreatedAt:    t.CreatedAt,
				UpdatedAt:    t.UpdatedAt,
				Comments:     cs,
			})
		}
	}
	return out, nil
}

// ApplyBridgePayload applies a payload received on bridge name. same_trust inbound
// is admitted as trust: peer. cross_trust inbound is held as Gate 1 quarantine
// (trust: untrusted, lifecycle_state: quarantined). Local tickets win on refresh.
func (h *Hub) ApplyBridgePayload(name string, payload model.BridgeSyncPayload) (model.BridgeApplyResult, error) {
	b, err := h.findBridge(name)
	if err != nil {
		return model.BridgeApplyResult{}, err
	}
	res := model.BridgeApplyResult{Bridge: name}
	actor := bridgeAdapterPrefix + name
	trust, lifecycle := model.TrustPeer, model.LifecycleAdmitted
	if bridgeTrustMode(b) == model.BridgeTrustCross {
		trust, lifecycle = model.TrustUntrusted, model.LifecycleQuarantined
	}

	for _, t := range payload.Tickets {
		remoteProj := strings.ToLower(strings.TrimSpace(t.Project))
		localProj, ok := bridgeLocalSlug(b, remoteProj)
		if !ok || t.RemoteID == "" {
			res.Skipped++
			continue
		}

		if t.OriginTicketID != "" {
			// Reply on a ticket this hub originated: attach comments, never re-create it.
			origin, _, err := h.GetTicket(t.OriginTicketID, "")
			if err != nil || origin.Project != localProj || !h.bridgeTicketAllowed(b, origin) {
				res.Skipped++
				continue
			}
			h.applyBridgeComments(origin.ID, name, actor, t.RemoteID, trust, lifecycle, t.Comments, &res)
			continue
		}

		combined := append(append([]string{}, t.AudienceTags...), t.Topics...)
		combined = append(combined, t.Labels...)
		if !bridgeVisibilityAllowed(b, t.Visibility) || !bridgeTagAllowed(b, combined) {
			res.Skipped++
			continue
		}

		ticket, created, updated, err := h.UpsertExternalTicket(ExternalTicketInput{
			Project: localProj,
			Actor:   actor,
			Ref: model.ExternalRef{
				Adapter: bridgeAdapterPrefix + name,
				Key:     remoteProj + "/" + t.RemoteID,
			},
			Kind:   t.Kind,
			Title:  t.Title,
			Body:   t.Body,
			Labels: t.Labels,
			Context: map[string]string{
				"bridge":         name,
				"remote_project": remoteProj,
				"remote_id":      t.RemoteID,
			},
			Status:         t.Status,
			Provenance:     bridgeAdapterPrefix + name,
			Trust:          trust,
			SourceRef:      t.SourceRef,
			LifecycleState: lifecycle,
			CreatedAt:      t.CreatedAt,
		})
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("ticket %s: %v", t.RemoteID, err))
			res.Skipped++
			continue
		}
		if created {
			res.TicketsCreated++
		} else if updated {
			res.TicketsUpdated++
		}
		h.applyBridgeComments(ticket.ID, name, actor, t.RemoteID, trust, lifecycle, t.Comments, &res)
	}
	return res, nil
}

// applyBridgeComments imports comments onto ticketID, deduplicated by a per-bridge
// ExternalID so repeated syncs are idempotent.
// The receiving hub's own trust_mode decides which tiers may land; the sender's
// claimed trust is never consulted.
func (h *Hub) applyBridgeComments(ticketID, name, actor, remoteTicketID, trust, lifecycle string, comments []model.BridgeCommentPayload, res *model.BridgeApplyResult) {
	// The local bridge's trust_mode (not the derived trust level) gates visibility.
	// An unresolvable bridge fails closed to cross_trust.
	mode := model.BridgeTrustCross
	if b, err := h.findBridge(name); err == nil {
		mode = bridgeTrustMode(b)
	}
	for _, c := range comments {
		if strings.TrimSpace(c.Body) == "" || c.RemoteID == "" {
			continue
		}
		vis, ok := bridgeInboundCommentVisibility(mode, c.Visibility)
		if !ok {
			res.Skipped++
			continue
		}
		_, created, err := h.ImportExternalComment(ticketID, ExternalCommentInput{
			Actor:          actor,
			Author:         c.Author,
			Body:           c.Body,
			ExternalID:     bridgeAdapterPrefix + name + ":" + remoteTicketID + "/" + c.RemoteID,
			Provenance:     bridgeAdapterPrefix + name,
			Trust:          trust,
			Visibility:     vis,
			LifecycleState: lifecycle,
			CreatedAt:      c.CreatedAt,
		})
		if err != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("comment %s/%s: %v", remoteTicketID, c.RemoteID, err))
			continue
		}
		if created {
			res.CommentsAdded++
		}
	}
}

func mergeBridgeApply(dst *model.BridgeApplyResult, src model.BridgeApplyResult) {
	dst.TicketsCreated += src.TicketsCreated
	dst.TicketsUpdated += src.TicketsUpdated
	dst.CommentsAdded += src.CommentsAdded
	dst.Held += src.Held
	dst.Skipped += src.Skipped
	dst.Errors = append(dst.Errors, src.Errors...)
}

// BridgeSync runs one bounded sync for bridge name according to its direction.
// push and bidirectional send the export; pull and bidirectional fetch and apply
// each allowlisted project. same_trust pushes go out immediately; cross_trust
// pushes are parked in the outbox.
func (h *Hub) BridgeSync(ctx context.Context, name string) (BridgeSyncResult, error) {
	b, err := h.findBridge(name)
	if err != nil {
		return BridgeSyncResult{}, err
	}
	direction := strings.ToLower(strings.TrimSpace(b.Direction))
	if direction == "" {
		direction = model.BridgeDirectionPush
	}
	res := BridgeSyncResult{Bridge: name, Direction: direction}
	transport := h.bridgeTransportOrDefault()

	if direction == model.BridgeDirectionPush || direction == model.BridgeDirectionBidirectional {
		payload, err := h.ExportBridgePayload(name, "", time.Time{})
		if err != nil {
			return res, err
		}
		if len(payload.Tickets) > 0 {
			if bridgeTrustMode(b) == model.BridgeTrustSame {
				if _, err := transport.Sync(ctx, b, payload); err != nil {
					return res, err
				}
				res.Sent = len(payload.Tickets)
			} else {
				held, err := h.holdBridgeOutbound(b, payload)
				if err != nil {
					return res, err
				}
				if held {
					res.Held = 1
				}
			}
		}
	}

	if direction == model.BridgeDirectionPull || direction == model.BridgeDirectionBidirectional {
		projects := make([]string, 0, len(b.Projects))
		for _, p := range b.Projects {
			projects = append(projects, strings.ToLower(strings.TrimSpace(p)))
		}
		sort.Strings(projects)
		for _, local := range projects {
			remote := bridgeRemoteSlug(b, local)
			payload, err := transport.Export(ctx, b, remote, time.Time{})
			if err != nil {
				return res, err
			}
			applied, err := h.ApplyBridgePayload(name, payload)
			if err != nil {
				return res, err
			}
			mergeBridgeApply(&res.Inbound, applied)
		}
	}
	return res, nil
}

// holdBridgeOutbound parks a cross_trust payload in the outbox. Identical payloads
// (same PayloadHash) are deduplicated and not held twice. It reports whether a new
// item was created. Nothing is sent here.
func (h *Hub) holdBridgeOutbound(b config.BridgeConfig, payload model.BridgeSyncPayload) (bool, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return false, fmt.Errorf("encode bridge payload: %w", err)
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])

	h.outboxMu.Lock()
	defer h.outboxMu.Unlock()
	items, err := h.store.ListBridgeOutboxItems("")
	if err != nil {
		return false, err
	}
	for _, it := range items {
		if it.Bridge == b.Name && it.PayloadHash == hash {
			return false, nil
		}
	}
	if _, err := h.store.CreateBridgeOutboxItem(model.BridgeOutboxItem{
		Bridge:      b.Name,
		Direction:   model.BridgeDirectionPush,
		PayloadHash: hash,
		Payload:     payload,
		Status:      model.BridgeOutboxPending,
	}); err != nil {
		return false, err
	}
	return true, nil
}

// bridgeTicketAllowed re-resolves a local ticket against the bridge's current project,
// visibility, and tag allowlists. Visibility comes from the ticket's project (or roadmap
// entry) as it is now, not as it was when the ticket was imported.
func (h *Hub) bridgeTicketAllowed(b config.BridgeConfig, t model.Ticket) bool {
	if !bridgeHasProject(b, t.Project) {
		return false
	}
	vis, tags := h.ResolveTicketVisibility(t)
	if !bridgeVisibilityAllowed(b, vis) {
		return false
	}
	combined := append(append(append([]string{}, tags...), t.Topics...), t.Labels...)
	return bridgeTagAllowed(b, combined)
}

// revalidateBridgePayload checks every ticket in a held payload against the bridge's
// current allowlists. Reply carriers re-resolve their local ticket; new tickets are
// checked on the visibility and tags they were staged with. The first failure is returned.
func revalidateBridgePayload(h *Hub, b config.BridgeConfig, payload model.BridgeSyncPayload) error {
	for _, t := range payload.Tickets {
		if _, ok := bridgeLocalSlug(b, strings.ToLower(strings.TrimSpace(t.Project))); !ok {
			return fmt.Errorf("ticket %s: project %q is no longer in bridge %q allowlist", t.RemoteID, t.Project, b.Name)
		}
		if t.OriginTicketID != "" {
			local, _, err := h.GetTicket(t.RemoteID, "")
			if err != nil {
				return fmt.Errorf("reply on %s: local ticket %s: %w", t.OriginTicketID, t.RemoteID, err)
			}
			if !h.bridgeTicketAllowed(b, local) {
				return fmt.Errorf("reply on %s: local ticket %s is no longer permitted by bridge %q allowlists", t.OriginTicketID, local.ID, b.Name)
			}
			continue
		}
		// Every staged item re-checks its live local ticket, when one exists, so a local edit that
		// moved it out of the allowlists after staging blocks the send.
		if t.RemoteID != "" {
			if local, _, err := h.GetTicket(t.RemoteID, ""); err == nil && !h.bridgeTicketAllowed(b, local) {
				return fmt.Errorf("ticket %s: local ticket %s is no longer permitted by bridge %q allowlists", t.RemoteID, local.ID, b.Name)
			} else if err != nil && !errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("ticket %s: local lookup: %w", t.RemoteID, err)
			}
		}
		if !bridgeVisibilityAllowed(b, t.Visibility) {
			return fmt.Errorf("ticket %s: visibility %q is no longer permitted by bridge %q", t.RemoteID, t.Visibility, b.Name)
		}
		combined := append(append(append([]string{}, t.AudienceTags...), t.Topics...), t.Labels...)
		if !bridgeTagAllowed(b, combined) {
			return fmt.Errorf("ticket %s: tags are no longer permitted by bridge %q allowlist", t.RemoteID, b.Name)
		}
	}
	return nil
}

// ListBridgeOutbox lists cross_trust outbox items; status "" lists all.
func (h *Hub) ListBridgeOutbox(status string) ([]model.BridgeOutboxItem, error) {
	return h.store.ListBridgeOutboxItems(status)
}

// ApproveBridgeOutboxItem sends a held payload to its peer and records the outcome.
// Only pending or failed items may be approved.
func (h *Hub) ApproveBridgeOutboxItem(ctx context.Context, id, actor string) (model.BridgeOutboxItem, error) {
	if strings.TrimSpace(actor) == "" {
		return model.BridgeOutboxItem{}, fmt.Errorf("actor is required")
	}
	item, err := h.store.GetBridgeOutboxItem(id)
	if err != nil {
		return model.BridgeOutboxItem{}, err
	}
	// Lock on the canonical item ID so approve and reject, however they address the item, share one lock.
	key := bridgeOutboxLockKey(item.ID)
	if !h.tryAcquireOutboxLock(key) {
		return model.BridgeOutboxItem{}, fmt.Errorf("bridge outbox item %s is already in flight", id)
	}
	defer h.releaseOutboxLock(key)

	item, err = h.store.GetBridgeOutboxItem(id)
	if err != nil {
		return model.BridgeOutboxItem{}, err
	}
	if item.Status != model.BridgeOutboxPending && item.Status != model.BridgeOutboxFailed {
		return model.BridgeOutboxItem{}, fmt.Errorf("bridge outbox item %s is %s and cannot be approved", id, item.Status)
	}
	b, err := h.findBridge(item.Bridge)
	if err != nil {
		return model.BridgeOutboxItem{}, err
	}

	// The saved payload was permitted when staged. Re-check it against the bridge's
	// current project, visibility, and tag allowlists so a tightened config blocks it.
	sendErr := revalidateBridgePayload(h, b, item.Payload)
	if sendErr == nil {
		_, sendErr = h.bridgeTransportOrDefault().Sync(ctx, b, item.Payload)
	}
	now := time.Now().UTC()
	updated, err := h.store.UpdateBridgeOutboxItem(id, func(p *model.BridgeOutboxItem) error {
		p.ReviewedBy = actor
		p.ReviewedAt = &now
		if sendErr != nil {
			p.Status = model.BridgeOutboxFailed
			p.LastError = sendErr.Error()
			return nil
		}
		p.Status = model.BridgeOutboxPublished
		p.LastError = ""
		return nil
	})
	if err != nil {
		return model.BridgeOutboxItem{}, err
	}
	return updated, sendErr
}

// RejectBridgeOutboxItem discards a held payload without sending anything.
func (h *Hub) RejectBridgeOutboxItem(id, actor string) (model.BridgeOutboxItem, error) {
	if strings.TrimSpace(actor) == "" {
		return model.BridgeOutboxItem{}, fmt.Errorf("actor is required")
	}
	item, err := h.store.GetBridgeOutboxItem(id)
	if err != nil {
		return model.BridgeOutboxItem{}, err
	}
	key := bridgeOutboxLockKey(item.ID)
	if !h.tryAcquireOutboxLock(key) {
		return model.BridgeOutboxItem{}, fmt.Errorf("bridge outbox item %s is already in flight", id)
	}
	defer h.releaseOutboxLock(key)

	item, err = h.store.GetBridgeOutboxItem(id)
	if err != nil {
		return model.BridgeOutboxItem{}, err
	}
	if item.Status != model.BridgeOutboxPending && item.Status != model.BridgeOutboxFailed {
		return model.BridgeOutboxItem{}, fmt.Errorf("bridge outbox item %s is %s and cannot be rejected", id, item.Status)
	}
	now := time.Now().UTC()
	return h.store.UpdateBridgeOutboxItem(id, func(p *model.BridgeOutboxItem) error {
		p.Status = model.BridgeOutboxRejected
		p.ReviewedBy = actor
		p.ReviewedAt = &now
		return nil
	})
}

// bridgeOutboxLockKey is the single in-flight lock key shared by approve and reject for one item.
func bridgeOutboxLockKey(canonicalID string) string {
	return "bridge-outbox:" + canonicalID
}

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// ExternalTicketInput describes an inbound ticket mirrored from an external tracker.
type ExternalTicketInput struct {
	Project        string
	Actor          string
	Ref            model.ExternalRef
	Kind           string
	Title          string
	Body           string
	Labels         []string
	Context        map[string]string
	Status         string // target status applied on creation only (e.g. "closed", "resolved")
	Provenance     string
	Trust          string
	Sensitivity    string
	SourceRef      string
	LifecycleState string
	CreatedAt      time.Time
}

// UpsertExternalTicket creates a ticket for an external issue/PR, or refreshes the
// external_ref and context of the existing match. Matching is by adapter+key. Existing
// tickets keep their local status, title, body, labels and notes. It reports created=true
// for a new ticket and changed=true when anything was written.
func (h *Hub) UpsertExternalTicket(in ExternalTicketInput) (model.Ticket, bool, bool, error) {
	if strings.TrimSpace(in.Actor) == "" {
		return model.Ticket{}, false, false, fmt.Errorf("actor is required")
	}
	if in.Ref.Adapter == "" || in.Ref.Key == "" {
		return model.Ticket{}, false, false, fmt.Errorf("external ref adapter and key are required")
	}
	existing, err := h.index.FindTicketByExternalRef(in.Ref.Adapter, in.Ref.Key)
	if err == nil {
		return h.refreshExternalTicket(existing, in)
	}
	if !errors.Is(err, store.ErrNotFound) {
		return model.Ticket{}, false, false, err
	}

	if strings.TrimSpace(in.Title) == "" {
		return model.Ticket{}, false, false, fmt.Errorf("title is required")
	}
	if err := h.Config().ValidateProject(in.Project); err != nil {
		return model.Ticket{}, false, false, err
	}
	proj, err := h.store.GetProject(in.Project)
	if err != nil {
		return model.Ticket{}, false, false, err
	}
	allowed := h.allowedKindsFor(proj)
	kind := in.Kind
	if kind == "" {
		kind = allowed[0]
	}
	if !contains(allowed, kind) {
		return model.Ticket{}, false, false, fmt.Errorf("invalid kind %q for project %q (allowed: %s)", kind, in.Project, strings.Join(allowed, ", "))
	}
	status := "open"
	if in.Status != "" {
		if !model.IsValidStatusForType(proj.EffectiveType(), in.Status) {
			return model.Ticket{}, false, false, fmt.Errorf("invalid status %q for project %q", in.Status, in.Project)
		}
		status = in.Status
	}
	ref := in.Ref
	if ref.Kind == "pr" && ref.Direction == "" {
		ref.Direction = model.PRDirectionIncoming
	}
	trust := in.Trust
	if trust == "" && in.Provenance != "" {
		trust = model.DefaultTrustForProvenance(in.Provenance)
	}
	lifecycleState := h.resolveExternalLifecycleState(proj, kind, in.Actor, in.Context["author"], in.Provenance, trust, in.LifecycleState)
	t := model.Ticket{
		Project:          in.Project,
		Kind:             kind,
		Title:            strings.TrimSpace(in.Title),
		Body:             in.Body,
		Status:           status,
		Priority:         "normal",
		ProposedPriority: "normal",
		Labels:           dedupeStrings(in.Labels),
		Reporter:         in.Actor,
		Watchers:         []string{in.Actor},
		Context:          in.Context,
		ExternalRef:      &ref,
		Provenance:       in.Provenance,
		Trust:            trust,
		Sensitivity:      in.Sensitivity,
		SourceRef:        in.SourceRef,
		LifecycleState:   lifecycleState,
		CreatedAt:        in.CreatedAt.UTC().Truncate(time.Second),
	}
	created, err := h.store.CreateTicket(t)
	if err != nil {
		return model.Ticket{}, false, false, err
	}
	_, err = h.index.UpsertTicketAndEvent(created, model.Event{
		Type:      "ticket.created",
		Project:   created.Project,
		TicketID:  created.ID,
		DisplayID: created.DisplayID(),
		Status:    created.Status,
		Kind:      created.Kind,
		Actor:     in.Actor,
		Watchers:  created.Watchers,
		Payload: map[string]any{
			"title":        created.Title,
			"priority":     created.Priority,
			"external_key": ref.Key,
		},
	}, "")
	if err != nil {
		return model.Ticket{}, false, false, fmt.Errorf("index ticket after disk write (run reindex): %w", err)
	}
	return created, true, true, nil
}

// errRefreshNoChange is returned from the refresh mutator when canonical ticket.md already
// holds the merged external_ref and context, so nothing is written and no event is emitted.
var errRefreshNoChange = errors.New("external ticket already up to date")

// refreshExternalTicket merges an inbound external sample onto the canonical ticket. The merge,
// the no-op check, and the transition comparison all run inside Store.UpdateTicket's mutator,
// under the store mutex, against canonical ticket.md (never the index snapshot the caller read),
// so a concurrent refresh cannot roll back a baseline written after that snapshot.
func (h *Hub) refreshExternalTicket(existing model.Ticket, in ExternalTicketInput) (model.Ticket, bool, bool, error) {
	promoteAdmitted := false
	if existing.LifecycleState == model.LifecycleQuarantined {
		if proj, err := h.store.GetProject(existing.Project); err == nil {
			author, ok := in.Context["author"]
			if !ok {
				author = existing.Context["author"]
			}
			if h.externalReleaseAllowed(proj, existing.Kind, in.Actor, author, existing.Provenance, existing.Trust) {
				promoteAdmitted = true
			}
		}
	}
	var (
		oldStatus      string
		oldHeadSHA     string
		headSHAChanged bool
		finalRef       model.ExternalRef
		transitions    []map[string]any
	)
	updated, err := h.store.UpdateTicket(existing.ID, func(t *model.Ticket) error {
		newRef := in.Ref
		if t.ExternalRef != nil {
			if newRef.Kind == "" {
				newRef.Kind = t.ExternalRef.Kind
			}
			if newRef.State == "" {
				newRef.State = t.ExternalRef.State
			}
			if newRef.Direction == "" {
				newRef.Direction = t.ExternalRef.Direction
			}
		}
		if newRef.Kind == "pr" && newRef.Direction == "" {
			newRef.Direction = model.PRDirectionIncoming
		}
		oldHead := ""
		if t.ExternalRef != nil {
			oldHead = t.ExternalRef.HeadSHA
		}
		// SyncedAt changes on every poll; compare everything else to avoid noisy rewrites.
		same := t.ExternalRef != nil
		if same {
			a, b := *t.ExternalRef, newRef
			a.SyncedAt, b.SyncedAt = "", ""
			same = a == b
		}
		merged := map[string]string{}
		for k, v := range t.Context {
			merged[k] = v
		}
		for k, v := range in.Context {
			merged[k] = v
		}
		promote := promoteAdmitted && t.LifecycleState == model.LifecycleQuarantined
		if same && !promote && len(merged) == len(t.Context) && reflect.DeepEqual(nonNil(t.Context), merged) {
			return errRefreshNoChange
		}
		oldState := ""
		if t.ExternalRef != nil {
			oldState = t.ExternalRef.State
		}
		if newRef.Kind == "pr" {
			transitions = prTransitions(t.Context, oldState, merged, newRef.State)
		}
		oldStatus = t.Status
		oldHeadSHA = oldHead
		headSHAChanged = oldHead != "" && newRef.HeadSHA != "" && oldHead != newRef.HeadSHA
		finalRef = newRef
		r := newRef
		t.ExternalRef = &r
		if len(merged) > 0 {
			t.Context = merged
		}
		if promote {
			t.LifecycleState = model.LifecycleAdmitted
		}
		return nil
	})
	if errors.Is(err, errRefreshNoChange) {
		canonical, _, gerr := h.store.GetTicket(existing.ID)
		if gerr != nil {
			return existing, false, false, nil
		}
		return canonical, false, false, nil
	}
	if err != nil {
		return model.Ticket{}, false, false, err
	}
	if headSHAChanged {
		staled, err := h.store.StalePendingPRActions(existing.ID)
		if err != nil {
			return model.Ticket{}, false, false, fmt.Errorf("stale pending pr actions: %w", err)
		}
		for _, a := range staled {
			if err := h.index.UpsertPRAction(a); err != nil {
				return model.Ticket{}, false, false, fmt.Errorf("index pr action after disk write (run reindex): %w", err)
			}
		}
	}
	payload := map[string]any{"title": updated.Title, "external_key": finalRef.Key, "status": oldStatus}
	if headSHAChanged {
		payload["reason"] = "head_sha_changed"
		payload["old_head_sha"] = oldHeadSHA
		payload["head_sha"] = finalRef.HeadSHA
	}
	if len(transitions) > 0 {
		payload["pr_transitions"] = transitions
	}
	_, err = h.index.UpsertTicketAndEvent(updated, model.Event{
		Type:      "ticket.updated",
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     in.Actor,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload:   payload,
	}, "")
	if err != nil {
		return model.Ticket{}, false, false, fmt.Errorf("index update after disk write (run reindex): %w", err)
	}
	return updated, false, true, nil
}

// prTransitions names what changed between the stored PR baselines and a newer successful
// sample: CI checks first (by key), then reviews (by reviewer), then merge or close.
func prTransitions(oldCtx map[string]string, oldState string, newCtx map[string]string, newState string) []map[string]any {
	var out []map[string]any
	out = append(out, ciTransitions(oldCtx["ci_checks"], newCtx["ci_checks"])...)
	out = append(out, reviewTransitions(oldCtx["pr_reviews"], newCtx["pr_reviews"])...)
	if oldState == "open" {
		switch newState {
		case "merged":
			out = append(out, map[string]any{"type": "pr_merged", "previous_state": "open"})
		case "closed":
			out = append(out, map[string]any{"type": "pr_closed", "previous_state": "open"})
		}
	}
	return out
}

// ciTransitions compares two ci_checks baselines. A missing stored baseline records silently.
// A check on the same head sha is a transition when it becomes success or failure from any
// other state; on a new head sha every check already success or failure is one.
func ciTransitions(oldRaw, newRaw string) []map[string]any {
	if oldRaw == "" || newRaw == "" {
		return nil
	}
	var oldB, newB struct {
		SHA    string            `json:"sha"`
		Checks map[string]string `json:"checks"`
	}
	if json.Unmarshal([]byte(oldRaw), &oldB) != nil || json.Unmarshal([]byte(newRaw), &newB) != nil {
		return nil
	}
	keys := make([]string, 0, len(newB.Checks))
	for k := range newB.Checks {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []map[string]any
	for _, k := range keys {
		state := newB.Checks[k]
		if state != "success" && state != "failure" {
			continue
		}
		prev := ""
		if oldB.SHA == newB.SHA {
			prev = oldB.Checks[k]
		}
		if prev == state {
			continue
		}
		typ := "ci_check_passed"
		if state == "failure" {
			typ = "ci_check_failed"
		}
		source, name, _ := strings.Cut(k, ":")
		out = append(out, map[string]any{"type": typ, "check": name, "source": source, "head_sha": newB.SHA, "previous": prev})
	}
	return out
}

// reviewTransitions reports each reviewer whose decisive review is new (no stored entry) or has
// a strictly newer review id. A missing stored baseline records silently.
func reviewTransitions(oldRaw, newRaw string) []map[string]any {
	if oldRaw == "" || newRaw == "" {
		return nil
	}
	var oldM, newM map[string]string
	if json.Unmarshal([]byte(oldRaw), &oldM) != nil || json.Unmarshal([]byte(newRaw), &newM) != nil {
		return nil
	}
	logins := make([]string, 0, len(newM))
	for k := range newM {
		logins = append(logins, k)
	}
	slices.Sort(logins)
	var out []map[string]any
	for _, reviewer := range logins {
		state, newID, ok := parseReviewBaseline(newM[reviewer])
		if !ok || (state != "APPROVED" && state != "CHANGES_REQUESTED") {
			continue
		}
		if old, had := oldM[reviewer]; had {
			_, oldID, _ := parseReviewBaseline(old)
			if newID <= oldID {
				continue
			}
		}
		typ := "review_approved"
		if state == "CHANGES_REQUESTED" {
			typ = "review_changes_requested"
		}
		out = append(out, map[string]any{"type": typ, "reviewer": reviewer, "review_id": newID})
	}
	return out
}

// parseReviewBaseline splits a "<STATE>@<review id>" baseline value.
func parseReviewBaseline(v string) (string, int64, bool) {
	state, idStr, ok := strings.Cut(v, "@")
	if !ok {
		return "", 0, false
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return state, 0, false
	}
	return state, id, true
}

// ExternalCommentInput describes an inbound comment mirrored from an external tracker.
type ExternalCommentInput struct {
	Actor       string
	Author      string
	Body        string
	ExternalID  string
	ExternalURL string
	Provenance  string
	Trust       string
	Sensitivity string
	// Visibility is the comment tier ("public" or "internal"). Empty defaults to
	// public so existing GitHub callers are unchanged.
	Visibility     string
	SourceRef      string
	LifecycleState string
	CreatedAt      time.Time
}

// ImportExternalComment adds an inbound public, published comment to ticketID, deduplicated
// by ExternalID so repeated polls are idempotent. It reports created=false for a duplicate.
func (h *Hub) ImportExternalComment(ticketID string, in ExternalCommentInput) (model.Comment, bool, error) {
	if strings.TrimSpace(in.Actor) == "" {
		return model.Comment{}, false, fmt.Errorf("actor is required")
	}
	if strings.TrimSpace(in.ExternalID) == "" {
		return model.Comment{}, false, fmt.Errorf("external id is required")
	}
	if strings.TrimSpace(in.Body) == "" {
		return model.Comment{}, false, fmt.Errorf("comment body is required")
	}
	existing, comments, err := h.GetTicket(ticketID, "")
	if err != nil {
		return model.Comment{}, false, err
	}
	for _, c := range comments {
		if c.ExternalID == in.ExternalID {
			return c, false, nil
		}
	}
	author := strings.TrimSpace(in.Author)
	if author == "" {
		author = in.Actor
	}
	visibility := strings.ToLower(strings.TrimSpace(in.Visibility))
	if visibility == "" {
		visibility = model.VisibilityPublic
	}
	trust := in.Trust
	if trust == "" && in.Provenance != "" {
		trust = model.DefaultTrustForProvenance(in.Provenance)
	}
	var proj model.Project
	if p, err := h.store.GetProject(existing.Project); err == nil {
		proj = p
	}
	lifecycleState := h.resolveExternalLifecycleState(proj, existing.Kind, in.Actor, strings.TrimPrefix(author, "github:"), in.Provenance, trust, in.LifecycleState)
	updated, comment, err := h.store.AddCommentRecord(existing.ID, model.Comment{
		Author:         author,
		Body:           in.Body,
		CreatedAt:      in.CreatedAt,
		Visibility:     visibility,
		ExternalState:  "published",
		ExternalID:     in.ExternalID,
		ExternalURL:    in.ExternalURL,
		Provenance:     in.Provenance,
		Trust:          trust,
		Sensitivity:    in.Sensitivity,
		SourceRef:      in.SourceRef,
		LifecycleState: lifecycleState,
	}, false, nil)
	if err != nil {
		return model.Comment{}, false, err
	}
	all := append(append([]model.Comment{}, comments...), comment)
	_, err = h.index.AddCommentAndEvent(updated, comment, model.Event{
		Type:      "comment.created",
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     in.Actor,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload: map[string]any{
			"comment_id":  comment.ID,
			"root_id":     model.CommentRootID(all, comment.ID),
			"external_id": in.ExternalID,
		},
	}, "")
	if err != nil {
		return model.Comment{}, false, fmt.Errorf("index comment after disk write (run reindex): %w", err)
	}
	return comment, true, nil
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// PromoteQuarantinedTrustedTickets promotes existing quarantined tickets whose
// external author now matches policy.trusted_authors or project trusted_authors
// to admitted. When project is non-empty, only that project is scanned.
func (h *Hub) PromoteQuarantinedTrustedTickets(project, actor string) (int, error) {
	f := index.ListFilter{
		LifecycleStates: []string{model.LifecycleQuarantined},
		IncludeRoadmap:  true,
	}
	if project != "" {
		f.Projects = []string{project}
	}
	tickets, err := h.index.ListTickets(f)
	if err != nil {
		return 0, err
	}
	if len(tickets) == 0 {
		return 0, nil
	}
	projCache := map[string]model.Project{}
	promoted := 0
	for _, tk := range tickets {
		if tk.LifecycleState != model.LifecycleQuarantined {
			continue
		}
		proj, ok := projCache[tk.Project]
		if !ok {
			p, perr := h.store.GetProject(tk.Project)
			if perr != nil {
				continue
			}
			proj = p
			projCache[tk.Project] = proj
		}
		trust := tk.Trust
		if trust == "" && tk.Provenance != "" {
			trust = model.DefaultTrustForProvenance(tk.Provenance)
		}
		evActor := strings.TrimSpace(actor)
		if evActor == "" {
			evActor = tk.Reporter
		}
		if evActor == "" {
			evActor = "hub"
		}
		if !h.externalReleaseAllowed(proj, tk.Kind, evActor, tk.Context["author"], tk.Provenance, trust) {
			continue
		}
		updated, err := h.store.UpdateTicket(tk.ID, func(t *model.Ticket) error {
			if t.LifecycleState != model.LifecycleQuarantined {
				return nil
			}
			t.LifecycleState = model.LifecycleAdmitted
			return nil
		})
		if err != nil {
			return promoted, err
		}
		if updated.LifecycleState != model.LifecycleAdmitted {
			continue
		}
		payload := map[string]any{
			"title":           updated.Title,
			"status":          updated.Status,
			"lifecycle_state": updated.LifecycleState,
			"reason":          "trusted_author_promoted",
		}
		if updated.ExternalRef != nil && updated.ExternalRef.Key != "" {
			payload["external_key"] = updated.ExternalRef.Key
		}
		_, err = h.index.UpsertTicketAndEvent(updated, model.Event{
			Type:      "ticket.updated",
			Project:   updated.Project,
			TicketID:  updated.ID,
			DisplayID: updated.DisplayID(),
			Status:    updated.Status,
			Kind:      updated.Kind,
			Actor:     evActor,
			Watchers:  updated.Watchers,
			Topics:    updated.Topics,
			Payload:   payload,
		}, "")
		if err != nil {
			return promoted, fmt.Errorf("index ticket after disk write (run reindex): %w", err)
		}
		promoted++
	}
	return promoted, nil
}

func (h *Hub) resolveExternalLifecycleState(proj model.Project, kind, actor, githubAuthor, provenance, trust, explicitState string) string {
	if explicitState != "" {
		return explicitState
	}
	if trust != model.TrustUntrusted {
		return ""
	}
	var hubPolicy model.PolicyConfig
	if cfg := h.Config(); cfg != nil {
		hubPolicy = cfg.Policy
	}
	var projects []model.Project
	if proj.Slug != "" {
		projects = []model.Project{proj}
	}
	eng := policy.NewEngine(hubPolicy, projects)
	dec := eng.Evaluate(context.Background(), policy.Request{
		Principal: policy.Principal{ID: actor, Kind: policy.PrincipalPoller},
		Action:    policy.ActionGateAdmit,
		Resource: policy.Resource{
			Project:      proj.Slug,
			Provenance:   provenance,
			Trust:        trust,
			GitHubAuthor: githubAuthor,
			Kind:         kind,
		},
	})
	if dec.Effect == policy.EffectAllow {
		return model.LifecycleAdmitted
	}
	return model.LifecycleQuarantined
}

// externalReleaseAllowed reports whether a quarantined external ticket may be
// released to admitted on refresh or promotion. Only an explicit trusted-author rule
// releases a hold; the consider default admits new intake but never releases held tickets.
func (h *Hub) externalReleaseAllowed(proj model.Project, kind, actor, githubAuthor, provenance, trust string) bool {
	var hubPolicy model.PolicyConfig
	if cfg := h.Config(); cfg != nil {
		hubPolicy = cfg.Policy
	}
	var projects []model.Project
	if proj.Slug != "" {
		projects = []model.Project{proj}
	}
	eng := policy.NewEngine(hubPolicy, projects)
	dec := eng.Evaluate(context.Background(), policy.Request{
		Principal: policy.Principal{ID: actor, Kind: policy.PrincipalPoller},
		Action:    policy.ActionGateAdmit,
		Resource: policy.Resource{
			Project:      proj.Slug,
			Provenance:   provenance,
			Trust:        trust,
			GitHubAuthor: githubAuthor,
			Kind:         kind,
		},
	})
	if dec.Effect != policy.EffectAllow {
		return false
	}
	// Only the winning allow rule may release a hold. The rule must be the built-in
	// trusted-author match for this author, and the author must really be in
	// trusted_authors. A configured rule whose ID merely starts with "trusted-author:" does not qualify.
	for _, m := range dec.MatchedRules {
		if m.Effect == dec.Effect {
			if m.ID != policy.BuiltinTrustedAuthorRuleID(githubAuthor) {
				return false
			}
			return eng.TrustedAuthorMatch(proj.Slug, githubAuthor)
		}
	}
	return false
}

// GetDefectVerification returns the canonical defect-verification.md record for a ticket,
// or nil when none exists.
func (h *Hub) GetDefectVerification(id string) (*model.DefectVerification, error) {
	return h.store.GetDefectVerification(id)
}

func nonNil(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}

// ErrDefectVerifierForbidden reports a token without defect_verifier: true (403).
var ErrDefectVerifierForbidden = errors.New("defect verification requires a token with defect_verifier: true")

// ErrVerificationNotIndependent reports an attester that cannot be shown independent of the contribution author (409).
var ErrVerificationNotIndependent = errors.New("verification_not_independent")

// contributionAuthorKey returns the independence key for a ticket's external author,
// or "" when none is recorded. Only GitHub tickets carry one; reporter is never used.
func contributionAuthorKey(t model.Ticket) string {
	if t.ExternalRef == nil || strings.ToLower(t.ExternalRef.Adapter) != "github" {
		return ""
	}
	author := strings.ToLower(strings.TrimSpace(t.Context["author"]))
	if author == "" {
		return ""
	}
	return "github:" + author
}

// checkDefectVerifier applies the independence checks in order: refused principal kinds,
// a token without defect_verifier, a missing author key, then an author key the token holder declared.
func checkDefectVerifier(t model.Ticket, p policy.Principal) error {
	switch p.Kind {
	case policy.PrincipalPoller, policy.PrincipalBridge, policy.PrincipalAnonymous, policy.PrincipalConsumer:
		return fmt.Errorf("%w: principal kind %q may not attest defects", ErrVerificationNotIndependent, p.Kind)
	}
	if !p.DefectVerifier {
		return ErrDefectVerifierForbidden
	}
	key := contributionAuthorKey(t)
	if key == "" {
		return fmt.Errorf("%w: ticket has no recorded external author to verify independence against", ErrVerificationNotIndependent)
	}
	if slices.Contains(p.ExternalIdentities, key) {
		return fmt.Errorf("%w: verifier holds the external identity %q of this ticket's author", ErrVerificationNotIndependent, key)
	}
	return nil
}

// RecordDefectVerification records that an external defect was reproduced, after the
// independence checks, and emits ticket.defect_verified.
func (h *Hub) RecordDefectVerification(id string, p policy.Principal, expected, repro string) (model.DefectVerification, error) {
	if strings.TrimSpace(expected) == "" || strings.TrimSpace(repro) == "" {
		return model.DefectVerification{}, fmt.Errorf("expected_behavior and reproduction are required")
	}
	if len(expected) > model.MaxBodyBytes || len(repro) > model.MaxBodyBytes {
		return model.DefectVerification{}, fmt.Errorf("expected_behavior and reproduction must each be at most %d bytes", model.MaxBodyBytes)
	}
	t, _, err := h.GetTicket(id, "")
	if err != nil {
		return model.DefectVerification{}, err
	}
	if err := checkDefectVerifier(t, p); err != nil {
		return model.DefectVerification{}, err
	}
	rec := model.DefectVerification{
		ExpectedBehavior: strings.TrimSpace(expected),
		Reproduction:     strings.TrimSpace(repro),
		VerifiedBy:       p.ID,
		VerifiedAt:       time.Now().UTC(),
	}
	if err := h.store.SetDefectVerification(t.ID, rec); err != nil {
		return model.DefectVerification{}, err
	}
	h.emitDefectVerificationEvent("ticket.defect_verified", t, p.ID)
	return rec, nil
}

// ClearDefectVerification removes a recorded defect verification and emits ticket.defect_verification_cleared.
func (h *Hub) ClearDefectVerification(id string, p policy.Principal) error {
	t, _, err := h.GetTicket(id, "")
	if err != nil {
		return err
	}
	if err := checkDefectVerifier(t, p); err != nil {
		return err
	}
	if err := h.store.ClearDefectVerification(t.ID); err != nil {
		return err
	}
	h.emitDefectVerificationEvent("ticket.defect_verification_cleared", t, p.ID)
	return nil
}

func (h *Hub) emitDefectVerificationEvent(evType string, t model.Ticket, actor string) {
	// Append the event only. The sidecar write touches no ticket state, so rewriting the ticket
	// row from a snapshot could overwrite a concurrent update or re-index a moved ticket's old ID.
	_, _ = h.index.AppendEvent(model.Event{
		Type: evType, Project: t.Project, TicketID: t.ID, DisplayID: t.DisplayID(),
		Status: t.Status, Kind: t.Kind, Actor: actor,
		Payload: map[string]any{"verified_by": actor},
	})
}

package policy

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// Effect is the outcome of a policy evaluation.
type Effect string

const (
	EffectAllow        Effect = "allow"
	EffectRequireHuman Effect = "require_human"
	EffectDeny         Effect = "deny"
)

// NormalizeEffect parses a rule effect string ("allow", "require_human", "deny", "forbid", etc.).
func NormalizeEffect(raw string) (Effect, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "allow", "permit":
		return EffectAllow, true
	case "require_human", "human", "ask":
		return EffectRequireHuman, true
	case "deny", "forbid":
		return EffectDeny, true
	default:
		return "", false
	}
}

func effectRank(e Effect) int {
	switch e {
	case EffectDeny:
		return 3
	case EffectRequireHuman:
		return 2
	case EffectAllow:
		return 1
	default:
		return 0
	}
}

// PrincipalKind identifies the authoritative source of an authenticated caller.
type PrincipalKind string

const (
	PrincipalHuman     PrincipalKind = "human"
	PrincipalProject   PrincipalKind = "project"
	PrincipalJail      PrincipalKind = "jail"
	PrincipalPoller    PrincipalKind = "poller"
	PrincipalHub       PrincipalKind = "hub"
	PrincipalAnonymous PrincipalKind = "anonymous"
	// PrincipalConsumer is a named human consumer (web_auth.consumers) signed
	// in with a host-minted link. It is never a host-admin human.
	PrincipalConsumer PrincipalKind = "consumer"
	// PrincipalBridge is a bounded instance-to-instance bridge peer
	// authenticated by a kind: bridge bearer token. Never human.
	PrincipalBridge PrincipalKind = "bridge"
	// PrincipalParticipant is a token carrying approved (project, role) bindings.
	// Its authoritative ID is "participant:<token name>", never a first project.
	PrincipalParticipant PrincipalKind = "participant"
)

// Principal is the server-derived identity used for authorization.
// Self-asserted X-Actor headers must never be used to construct a Principal.
type Principal struct {
	ID           string        `json:"id"`
	Kind         PrincipalKind `json:"kind"`
	Projects     []string      `json:"projects,omitempty"`
	ScopeProject string        `json:"scope_project,omitempty"`
	Jail         string        `json:"jail,omitempty"`
	TokenName    string        `json:"token_name,omitempty"`
	IsHuman      bool          `json:"is_human"`
	// Proxy is true for a kind: proxy token's caller identity (X-Caller-Project). It
	// has hub-level reach, and policy rules still narrow it.
	Proxy bool `json:"proxy,omitempty"`
	// Bindings are approved (project, role) pairs; each pair is evaluated independently.
	Bindings []model.ProjectBinding `json:"bindings,omitempty"`
	// BindingEnforced is sticky: set when the token declared bindings, so narrowing or
	// invalidating Bindings can never turn a binding-scoped principal into an unbound one.
	BindingEnforced bool `json:"-"`
	// DefectVerifier and ExternalIdentities come from the token entry and gate defect verification.
	DefectVerifier     bool     `json:"defect_verifier,omitempty"`
	ExternalIdentities []string `json:"external_identities,omitempty"`
	// TrustChanger comes from the token entry's trust_changer opt-in and gates trust:change.
	TrustChanger bool `json:"trust_changer,omitempty"`
}

// HumanPrincipal returns the authoritative principal for a verified host human browser cookie.
func HumanPrincipal() Principal {
	return Principal{
		ID:      "human:cookie",
		Kind:    PrincipalHuman,
		IsHuman: true,
	}
}

// ConsumerHumanPrincipal returns the principal for a named consumer browser
// session. IsHuman stays false: only the host admin satisfies require_human.
// projects, when non-empty, binds the consumer to those projects.
func ConsumerHumanPrincipal(name string, projects []string) Principal {
	return Principal{
		ID:       "human:" + name,
		Kind:     PrincipalConsumer,
		Projects: slices.Clone(projects),
		IsHuman:  false,
	}
}

// AnonymousPrincipal returns an unauthenticated principal (always denied by default).
func AnonymousPrincipal() Principal {
	return Principal{
		ID:      "anonymous",
		Kind:    PrincipalAnonymous,
		IsHuman: false,
	}
}

// PrincipalFromToken derives an authoritative non-human Principal from a resolved bearer token
// and an optional trusted proxy scope project (e.g. X-Scope-Project when TrustActorHeader is enabled).
func PrincipalFromToken(tok config.ResolvedToken, trustedScopeProject string) Principal {
	p := principalFromToken(tok, trustedScopeProject)
	p.DefectVerifier = tok.DefectVerifier
	p.ExternalIdentities = slices.Clone(tok.ExternalIdentities)
	p.TrustChanger = tok.TrustChanger
	return p
}

// PrincipalFromProxy derives the non-human principal for a kind: proxy token. caller is
// the validated workspace slug from X-Caller-Project; the principal is project:<caller>
// with hub-level reach. A trusted X-Scope-Project (trustedScopeProject) still confines it.
func PrincipalFromProxy(tok config.ResolvedToken, caller, trustedScopeProject string) Principal {
	p := Principal{
		ID:                 "project:" + strings.ToLower(strings.TrimSpace(caller)),
		Kind:               PrincipalProject,
		TokenName:          strings.TrimSpace(tok.Name),
		IsHuman:            false,
		Proxy:              true,
		DefectVerifier:     tok.DefectVerifier,
		ExternalIdentities: slices.Clone(tok.ExternalIdentities),
		TrustChanger:       tok.TrustChanger,
	}
	if scope := strings.ToLower(strings.TrimSpace(trustedScopeProject)); scope != "" {
		p.ScopeProject = scope
		p.Projects = []string{scope}
	}
	return p
}

func principalFromToken(tok config.ResolvedToken, trustedScopeProject string) Principal {
	name := strings.TrimSpace(tok.Name)
	scopeProj := strings.ToLower(strings.TrimSpace(trustedScopeProject))
	// bindScope is the trusted scope before legacy reset; bindings fail closed when it is set.
	bindScope := scopeProj
	bindings := narrowBindingsToScope(tok.Bindings, bindScope)
	bound := make([]string, 0, len(tok.Projects))
	for _, p := range tok.Projects {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" && !slices.Contains(bound, p) {
			bound = append(bound, p)
		}
	}
	if scopeProj != "" && len(bound) > 0 && !slices.Contains(bound, scopeProj) {
		scopeProj = ""
	}

	kind := strings.ToLower(strings.TrimSpace(tok.Kind))
	jail := strings.TrimSpace(tok.Jail)
	// A jail name routes unkinded and project-kinded tokens to the jail principal; poller and
	// bridge tokens keep their own kind.
	if jail != "" && (kind == "" || kind == string(PrincipalProject) || kind == config.TokenKindProxy || kind == string(PrincipalJail)) {
		kind = string(PrincipalJail)
	}

	// Exhaustive over the closed token-kind enum; unknown kinds fail closed to anonymous.
	switch kind {
	case string(PrincipalPoller):
		id := "poller:" + name
		if name == "" {
			id = "poller:default"
		}
		return Principal{
			ID:              id,
			Kind:            PrincipalPoller,
			Projects:        bound,
			ScopeProject:    scopeProj,
			TokenName:       name,
			IsHuman:         false,
			Bindings:        bindings,
			BindingEnforced: len(tok.Bindings) > 0,
		}

	case string(PrincipalBridge):
		id := "bridge:" + name
		if name == "" {
			id = "bridge:default"
		}
		return Principal{
			ID:              id,
			Kind:            PrincipalBridge,
			Projects:        bound,
			ScopeProject:    scopeProj,
			TokenName:       name,
			IsHuman:         false,
			Bindings:        bindings,
			BindingEnforced: len(tok.Bindings) > 0,
		}

	case string(PrincipalJail):
		if jail == "" {
			jail = name
		}
		if jail == "" {
			jail = "default"
		}
		return Principal{
			ID:              "jail:" + jail,
			Kind:            PrincipalJail,
			Projects:        bound,
			ScopeProject:    scopeProj,
			Jail:            jail,
			TokenName:       name,
			IsHuman:         false,
			Bindings:        bindings,
			BindingEnforced: len(tok.Bindings) > 0,
		}

	case "", string(PrincipalProject), config.TokenKindProxy:
		if len(tok.Bindings) > 0 {
			return Principal{
				ID:              "participant:" + name,
				Kind:            PrincipalParticipant,
				Projects:        bound,
				ScopeProject:    scopeProj,
				TokenName:       name,
				IsHuman:         false,
				Bindings:        bindings,
				BindingEnforced: true,
			}
		}

		if len(bound) > 0 {
			primary := bound[0]
			if scopeProj != "" {
				primary = scopeProj
			}
			return Principal{
				ID:           "project:" + primary,
				Kind:         PrincipalProject,
				Projects:     bound,
				ScopeProject: scopeProj,
				TokenName:    name,
				IsHuman:      false,
			}
		}

		id := "hub:" + name
		if name == "" {
			id = "hub:default"
		}
		return Principal{
			ID:           id,
			Kind:         PrincipalHub,
			ScopeProject: scopeProj,
			TokenName:    name,
			IsHuman:      false,
		}
	}
	return AnonymousPrincipal()
}

// trustChangeMatch decides the built-in trust:change gate. Poller, bridge, and consumer principals
// are denied. A token with trust_changer: true may change trust; when it has project bindings it
// must hold a maintainer binding on the target project. Everyone else, including a host human, gets
// require_human. The built-in require_human outranks explicit allow rules, so an allow can never
// bypass this gate; explicit deny and require_human rules still tighten it.
func trustChangeMatch(p Principal, res Resource) RuleMatch {
	switch p.Kind {
	case PrincipalPoller, PrincipalBridge, PrincipalConsumer:
		return RuleMatch{
			ID:     "default:trust-change-denied",
			Origin: "default",
			Effect: EffectDeny,
			Reason: fmt.Sprintf("%s principals may not %s", p.Kind, ActionTrustChange),
		}
	}
	if p.IsHuman {
		return RuleMatch{
			ID:     "default:trust-change-human",
			Origin: "default",
			Effect: EffectRequireHuman,
			Reason: fmt.Sprintf("action %q requires a host human session", ActionTrustChange),
		}
	}
	if p.TrustChanger && trustChangeBindingOK(p, res) {
		return RuleMatch{
			ID:     "default:trust-change-token",
			Origin: "default",
			Effect: EffectAllow,
			Reason: fmt.Sprintf("trust_changer token %q may %s", p.ID, ActionTrustChange),
		}
	}
	return RuleMatch{
		ID:     "default:trust-change-human",
		Origin: "default",
		Effect: EffectRequireHuman,
		Reason: fmt.Sprintf("action %q requires a host human session or a trust_changer token", ActionTrustChange),
	}
}

// trustChangeBindingOK reports whether a trust_changer token may act on res. An unbound token is
// accepted; a bound token needs an approved maintainer pair on the target project.
func trustChangeBindingOK(p Principal, res Resource) bool {
	if !isBindingPrincipal(p) {
		// A non-binding project-scoped token may act only on its scope and bound projects.
		if p.ScopeProject != "" && p.ScopeProject != res.Project {
			return false
		}
		if len(p.Projects) > 0 && !slices.Contains(p.Projects, res.Project) {
			return false
		}
		return true
	}
	for _, b := range p.Bindings {
		if b.Project == res.Project && b.Role == model.RoleMaintainer {
			return true
		}
	}
	return false
}

// Canonical policy action names.
const (
	ActionTicketFile        = "ticket:file"
	ActionTicketRead        = "ticket:read"
	ActionTicketUpdate      = "ticket:update"
	ActionRequestMaintain   = "request:maintain"
	ActionTicketMove        = "ticket:move"
	ActionTicketComment     = "ticket:comment"
	ActionTicketSubscribe   = "ticket:subscribe"
	ActionProjectDiscover   = "project:discover"
	ActionDocRead           = "doc:read"
	ActionCharterRead       = "charter:read"
	ActionRoadmapRead       = "roadmap:read"
	ActionRoadmapSync       = "roadmap:sync"
	ActionDocSync           = "doc:sync"
	ActionBridgeSync        = "bridge:sync"
	ActionGateAdmit         = "gate:admit"
	ActionGateTriage        = "gate:triage"
	ActionGateBuild         = "gate:build"
	ActionGateDesign        = "gate:design"
	ActionGatePublish       = "gate:publish"
	ActionGateReply         = "gate:reply"
	ActionGateCloseExternal = "gate:close_external"
	ActionGatePRReview      = "gate:pr_review"
	ActionGatePRMerge       = "gate:pr_merge"
	ActionGatePRClose       = "gate:pr_close"
	ActionGatePRApproveCI   = "gate:pr_approve_ci"
	ActionGatePRCreate      = "gate:pr_create"
	ActionPolicyPropose     = "policy:propose"
	ActionPolicyApprove     = "policy:approve"
	ActionGitHubEnable      = "github:enable"
	ActionGitHubUpstream    = "github:upstream"
	ActionTrustChange       = "trust:change"
)

// NormalizeAction maps known shorthand action aliases to canonical action names.
func NormalizeAction(raw string) string {
	a := strings.ToLower(strings.TrimSpace(raw))
	switch a {
	case "file", "create":
		return ActionTicketFile
	case "read", "list", "show", "search":
		return ActionTicketRead
	case "discover":
		return ActionProjectDiscover
	case "doc_read", "read_doc":
		return ActionDocRead
	case "charter", "charter_read", "read_charter":
		return ActionCharterRead
	case "roadmap_read", "read_roadmap":
		return ActionRoadmapRead
	case "roadmap_sync":
		return ActionRoadmapSync
	case "doc_sync":
		return ActionDocSync
	case "bridge_sync":
		return ActionBridgeSync
	case "comment", "ticket:comment":
		return ActionTicketComment
	case "subscribe", "ticket:subscribe", "lifecycle:subscribe":
		return ActionTicketSubscribe
	case "update":
		return ActionTicketUpdate
	case "maintain_request":
		return ActionRequestMaintain
	case "move":
		return ActionTicketMove
	case "admit", "gate1":
		return ActionGateAdmit
	case "triage", "gate2":
		return ActionGateTriage
	case "build", "gate3":
		return ActionGateBuild
	case "design":
		return ActionGateDesign
	case "publish", "push", "gate4":
		return ActionGatePublish
	case "reply", "outbox", "gate5":
		return ActionGateReply
	case "close_external", "close", "gate6":
		return ActionGateCloseExternal
	case "pr_review":
		return ActionGatePRReview
	case "pr_merge":
		return ActionGatePRMerge
	case "pr_close":
		return ActionGatePRClose
	case "pr_approve_ci":
		return ActionGatePRApproveCI
	case "pr_create":
		return ActionGatePRCreate
	case "propose_policy":
		return ActionPolicyPropose
	case "approve_policy":
		return ActionPolicyApprove
	case "upstream":
		return ActionGitHubUpstream
	case "trust_change", "change_trust":
		return ActionTrustChange
	default:
		return a
	}
}

// Resource describes the target project or ticket for policy evaluation.
type Resource struct {
	Project        string   `json:"project,omitempty"`
	TargetBoundary string   `json:"target_boundary,omitempty"`
	Visibility     string   `json:"visibility,omitempty"`
	AudienceTags   []string `json:"audience_tags,omitempty"`
	TicketID       string   `json:"ticket_id,omitempty"`
	Kind           string   `json:"kind,omitempty"`
	Provenance     string   `json:"provenance,omitempty"`
	Trust          string   `json:"trust,omitempty"`
	Sensitivity    string   `json:"sensitivity,omitempty"`
	GitHubAuthor   string   `json:"github_author,omitempty"`
	GitHubRepo     string   `json:"github_repo,omitempty"`
	PRReviewEvent  string   `json:"pr_review_event,omitempty"`
	SourceRef      string   `json:"source_ref,omitempty"`
	Requester      string   `json:"requester,omitempty"`
	// DefectVerified is set from the canonical defect-verification record, never from a request body.
	DefectVerified bool `json:"defect_verified,omitempty"`
	// DesignApproved is set from the canonical judgment-request sidecar (an approved design
	// judgment), never from a request body. It grants gate:design only.
	DesignApproved bool `json:"design_approved,omitempty"`
}

// Request is the input to Engine.Evaluate.
type Request struct {
	Principal Principal `json:"principal"`
	Action    string    `json:"action"`
	Resource  Resource  `json:"resource"`
}

// RuleMatch records a single rule or built-in policy that matched a Request.
type RuleMatch struct {
	ID      string `json:"id"`
	Origin  string `json:"origin"`
	Effect  Effect `json:"effect"`
	Reason  string `json:"reason,omitempty"`
	Binding string `json:"binding,omitempty"`
	// Remedy is the next step for a built-in deny or require_human decision.
	Remedy string `json:"remedy,omitempty"`
}

// Decision is the deterministic output of Engine.Evaluate.
type Decision struct {
	Effect       Effect      `json:"effect"`
	Allowed      bool        `json:"allowed"`
	MatchedRules []RuleMatch `json:"matched_rules,omitempty"`
	Origin       string      `json:"origin"`
	Rationale    string      `json:"rationale"`
	Remedy       string      `json:"remedy,omitempty"`
	// Participant is the authoritative principal ID (never X-Actor or the first project).
	Participant string `json:"participant,omitempty"`
	// RelevantBinding is the (project, role) pair that decided the request, if any.
	RelevantBinding *model.ProjectBinding `json:"relevant_binding,omitempty"`
}

// RuleSummary describes an effective rule visible to a caller principal.
type RuleSummary struct {
	ID          string   `json:"id"`
	Origin      string   `json:"origin"`
	Source      string   `json:"source"` // "filing_rule", "policy_rule", "setting", "default"
	Principals  []string `json:"principals,omitempty"`
	Actions     []string `json:"actions,omitempty"`
	Projects    []string `json:"projects,omitempty"`
	Kinds       []string `json:"kinds,omitempty"`
	Provenances []string `json:"provenances,omitempty"`
	Trusts      []string `json:"trusts,omitempty"`
	Authors     []string `json:"authors,omitempty"`
	Effect      Effect   `json:"effect"`
	Reason      string   `json:"reason,omitempty"`
}

// EffectiveDefaults summarizes the resolved baseline policy settings.
type EffectiveDefaults struct {
	AutoBuildKinds       []string `json:"auto_build_kinds"`
	RequireHumanApproval bool     `json:"require_human_approval"`
	CloseOnPublish       string   `json:"close_on_publish"`
	TrustedAuthorsCount  int      `json:"trusted_authors_count"`
	// ExternalDefaults are the hub-level action defaults for untrusted external contributions
	// (config.yaml policy.external_defaults, with built-in values filled in for unset keys).
	ExternalDefaults model.ExternalActionDefaults `json:"external_defaults"`
}

// Engine evaluates (Principal, Action, Resource) requests against hub and per-project rules.
type Engine struct {
	hubPolicy model.PolicyConfig
	projects  map[string]model.Project
}

// NewEngine constructs a pure policy Engine from hub config and adopted projects.
func NewEngine(hubPolicy model.PolicyConfig, projects []model.Project) *Engine {
	pm := make(map[string]model.Project, len(projects))
	for _, p := range projects {
		slug := strings.ToLower(strings.TrimSpace(p.Slug))
		if slug != "" {
			pm[slug] = p
		}
	}
	return &Engine{
		hubPolicy: hubPolicy,
		projects:  pm,
	}
}

// Defaults returns the effective hub-level baseline defaults.
func (e *Engine) Defaults() EffectiveDefaults {
	return EffectiveDefaults{
		AutoBuildKinds:       e.hubPolicy.EffectiveAutoBuildKinds(),
		RequireHumanApproval: e.hubPolicy.EffectiveRequireHumanApproval(),
		CloseOnPublish:       e.hubPolicy.EffectiveCloseOnPublish(),
		TrustedAuthorsCount:  len(e.hubPolicy.TrustedAuthors),
		ExternalDefaults:     hubExternalDefaults(e.hubPolicy.ExternalDefaults),
	}
}

// hubExternalDefaults resolves the hub external_defaults map, filling built-in values for unset keys.
func hubExternalDefaults(d *model.ExternalActionDefaults) model.ExternalActionDefaults {
	out := model.ExternalActionDefaults{Consider: model.ConsiderAllow, Repair: model.RepairVerified, Design: model.DesignAsk}
	if d == nil {
		return out
	}
	if d.Consider != "" {
		out.Consider = d.Consider
	}
	if d.Repair != "" {
		out.Repair = d.Repair
	}
	if d.Design != "" {
		out.Design = d.Design
	}
	return out
}

// Evaluate computes a default-deny Decision with precedence forbid (deny) > require_human > allow.
func (e *Engine) Evaluate(_ context.Context, req Request) Decision {
	action := NormalizeAction(req.Action)
	res := normalizeResource(req.Resource)
	if isBindingPrincipal(req.Principal) {
		// Canonicalize, then narrow to the trusted scope project. Invalid bindings fail closed.
		nb, err := model.NormalizeProjectBindings(req.Principal.Bindings)
		if err != nil {
			nb = nil
		}
		req.Principal.Bindings = narrowBindingsToScope(nb, req.Principal.ScopeProject)
	}
	bound := isBindingPrincipal(req.Principal)

	var matches []RuleMatch
	srcBounds := e.principalBoundaries(req.Principal)
	targetBound := e.effectiveTargetBoundary(res)
	policyRuleMatched := false

	// 1. Evaluate explicit policy rules from config.yaml and target project.yaml.
	// request:maintain is never granted by an allow rule: allow matches are dropped.
	maintain := action == ActionRequestMaintain
	for i, r := range e.hubPolicy.Rules {
		if m, ok := evalPolicyRule(fmt.Sprintf("hub:rule:%d", i+1), "config.yaml", r, req.Principal, srcBounds, action, res, targetBound); ok {
			if maintain && m.Effect == EffectAllow {
				continue
			}
			matches = append(matches, m)
			policyRuleMatched = true
		}
	}
	if proj, ok := e.projects[res.Project]; ok && proj.Policy != nil {
		origin := "project.yaml:" + proj.Slug
		for i, r := range proj.Policy.Rules {
			if m, ok := evalPolicyRule(fmt.Sprintf("project:%s:rule:%d", proj.Slug, i+1), origin, r, req.Principal, srcBounds, action, res, targetBound); ok {
				if maintain && m.Effect == EffectAllow {
					continue
				}
				matches = append(matches, m)
				policyRuleMatched = true
			}
		}
	}

	// 2. Evaluate N x N filing rules for ticket:file.
	filingRuleMatched := false
	if action == ActionTicketFile {
		for i, fr := range e.hubPolicy.FilingRules {
			if m, ok := evalFilingRule(fmt.Sprintf("hub:filing:%d", i+1), "config.yaml", fr, req.Principal, res); ok {
				matches = append(matches, m)
				filingRuleMatched = true
			}
		}
		if proj, ok := e.projects[res.Project]; ok && proj.Policy != nil {
			origin := "project.yaml:" + proj.Slug
			for i, fr := range proj.Policy.FilingRules {
				if m, ok := evalFilingRule(fmt.Sprintf("project:%s:filing:%d", proj.Slug, i+1), origin, fr, req.Principal, res); ok {
					matches = append(matches, m)
					filingRuleMatched = true
				}
			}
		}
	}

	// 3. Anonymous principals are always denied (never satisfy built-in allow/require_human defaults).
	if req.Principal.Kind == "" || req.Principal.Kind == PrincipalAnonymous {
		if len(matches) == 0 {
			return Decision{
				Effect:    EffectDeny,
				Allowed:   false,
				Origin:    "default",
				Rationale: "default-deny: anonymous principal is not permitted",
				Remedy:    "authenticate with a bearer token or host human browser session",
			}
		}
		// Even if a rule matched, anonymous cannot be allowed.
		return Decision{
			Effect:       EffectDeny,
			Allowed:      false,
			MatchedRules: matches,
			Origin:       "default",
			Rationale:    "default-deny: anonymous principal cannot perform actions",
			Remedy:       "authenticate with a bearer token or host human browser session",
		}
	}

	// 4. Built-in defaults and trust/gate rules for authenticated principals.
	// Binding principals get no built-in allow (write, gate, or read defaults):
	// their grants come only from approved (project, role) pairs on the target
	// project (4b). Built-in denials and require_human rules still apply.
	if action == ActionTrustChange {
		// Trust changes never ride the bound-principal strip below: a trust_changer token gets its
		// allow only through trustChangeMatch, and every other principal is held for a host human.
		matches = append(matches, trustChangeMatch(req.Principal, res))
	} else if bound && isReadDiscoverAction(action) {
		if m, ok := e.evalBoundReadDiscover(req.Principal, action, res, targetBound, policyRuleMatched); ok {
			matches = append(matches, m)
		}
	} else if builtin, ok := e.evalBuiltin(req.Principal, action, res, filingRuleMatched, policyRuleMatched); ok {
		if !(bound && builtin.Effect == EffectAllow) {
			matches = append(matches, builtin)
		}
	}
	// 4b. Independent per-pair grants: each (project, role) grants only on its own project.
	// request:maintain additionally requires the requester to be the principal.
	requesterMatches := res.Requester != "" && res.Requester == req.Principal.ID
	pairGranted := false
	for _, b := range req.Principal.Bindings {
		if b.Project != res.Project || !roleAllowsAction(b.Role, action) {
			continue
		}
		if maintain && !requesterMatches {
			continue
		}
		pairGranted = true
		key := b.Key()
		matches = append(matches, RuleMatch{
			ID:      "binding:" + key,
			Origin:  "binding:" + key,
			Effect:  EffectAllow,
			Reason:  fmt.Sprintf("approved %s on project %q permits %s", b.Role, b.Project, action),
			Binding: key,
		})
	}

	// 4c. Eligibility gate: request:maintain is refused before rule effects are
	// weighed unless a reporter or maintainer pair on the project covers the requester.
	if maintain && !pairGranted {
		var why string
		switch {
		case !requesterMatches:
			why = "request:maintain requires a non-empty requester equal to the principal ID"
		default:
			why = fmt.Sprintf("request:maintain requires a reporter or maintainer pair on project %q", res.Project)
		}
		participant := ""
		if bound {
			participant = req.Principal.ID
		}
		return Decision{
			Effect:       EffectDeny,
			Allowed:      false,
			MatchedRules: matches,
			Origin:       "default",
			Rationale:    "default-deny: " + why,
			Remedy:       "file or update the request as its requester, through a project reporter or maintainer pair",
			Participant:  participant,
		}
	}

	// 5. Default-deny when no rule matched.
	if len(matches) == 0 {
		participant := ""
		if bound {
			participant = req.Principal.ID
		}
		return Decision{
			Effect:      EffectDeny,
			Allowed:     false,
			Origin:      "default",
			Rationale:   fmt.Sprintf("default-deny: no rule permits action %q", action),
			Remedy:      "check action name or add an explicit rule in config.yaml or project.yaml",
			Participant: participant,
		}
	}

	// 6. Conflict resolution: deny (forbid) > require_human > allow.
	winning := matches[0]
	for _, m := range matches[1:] {
		if effectRank(m.Effect) > effectRank(winning.Effect) {
			winning = m
		}
	}

	var relevant *model.ProjectBinding
	if bound {
		for _, b := range req.Principal.Bindings {
			if winning.Binding == b.Key() {
				bb := b
				relevant = &bb
			}
		}
	}
	allowed := false
	remedy := ""
	switch winning.Effect {
	case EffectAllow:
		allowed = true
	case EffectRequireHuman:
		if req.Principal.IsHuman {
			allowed = true
		} else {
			allowed = false
			remedy = "human browser session required; run 'flapboard auth browser' on the host or approve in /outbox"
		}
	case EffectDeny:
		allowed = false
		remedy = "forbidden by policy; requires a policy change proposal approved by a human"
	}
	if winning.Remedy != "" && !allowed {
		remedy = winning.Remedy
	}

	participant := ""
	if bound {
		participant = req.Principal.ID
	}
	return Decision{
		Effect:          winning.Effect,
		Allowed:         allowed,
		MatchedRules:    matches,
		Origin:          winning.Origin,
		Rationale:       winning.Reason,
		Remedy:          remedy,
		Participant:     participant,
		RelevantBinding: relevant,
	}
}

// roleAllowsAction reports whether an approved role directly grants action on its own project.
func roleAllowsAction(role, action string) bool {
	viewer := []string{ActionProjectDiscover, ActionTicketRead, ActionDocRead, ActionCharterRead, ActionRoadmapRead}
	reporter := append([]string{ActionTicketFile, ActionTicketComment, ActionTicketSubscribe, ActionPolicyPropose, ActionRequestMaintain}, viewer...)
	maintainer := append([]string{ActionTicketUpdate, ActionTicketMove, ActionRoadmapSync, ActionDocSync,
		ActionGateTriage, ActionGatePublish, ActionGateAdmit, ActionGateBuild, ActionGateDesign, ActionGateReply,
		ActionGateCloseExternal, ActionGatePRReview, ActionGatePRMerge, ActionGatePRClose,
		ActionGatePRApproveCI, ActionGatePRCreate}, reporter...)
	switch role {
	case model.RoleViewer:
		return slices.Contains(viewer, action)
	case model.RoleReporter:
		return slices.Contains(reporter, action)
	case model.RoleMaintainer:
		return slices.Contains(maintainer, action)
	}
	return false
}

// isBindingPrincipal reports whether p is authorized only through approved (project, role) pairs.
func isBindingPrincipal(p Principal) bool {
	return p.Kind == PrincipalParticipant || len(p.Bindings) > 0 || p.BindingEnforced
}

// narrowBindingsToScope returns a copy of bindings limited to scope when scope is set.
// A scope with no matching binding yields an empty list (fail closed).
func narrowBindingsToScope(bindings []model.ProjectBinding, scope string) []model.ProjectBinding {
	if len(bindings) == 0 {
		return nil
	}
	out := slices.Clone(bindings)
	if scope != "" {
		out = slices.DeleteFunc(out, func(b model.ProjectBinding) bool { return b.Project != scope })
	}
	return out
}

func isReadDiscoverAction(action string) bool {
	switch action {
	case ActionTicketRead, ActionProjectDiscover, ActionDocRead, ActionCharterRead, ActionRoadmapRead:
		return true
	}
	return false
}

// evalBoundReadDiscover evaluates read/discover for binding principals without a
// direct pair on the target project. Direct pair grants are attributed in Evaluate
// step 4b. Private targets fail closed; other targets are readable only through a
// pair whose project shares the target compartment, and each pair is independent.
func (e *Engine) evalBoundReadDiscover(p Principal, action string, res Resource, targetBound string, policyRuleMatched bool) (RuleMatch, bool) {
	for _, b := range p.Bindings {
		if b.Project == res.Project && roleAllowsAction(b.Role, action) {
			return RuleMatch{}, false
		}
	}
	vis := model.NormalizeVisibility(res.Visibility)
	if vis == model.VisibilityPrivate {
		return RuleMatch{
			ID:     "default:visibility-private",
			Origin: "default",
			Effect: EffectDeny,
			Reason: fmt.Sprintf("%s denied: item visibility is private (fail-closed)", action),
		}, true
	}
	for _, b := range p.Bindings {
		if b.Project == res.Project || !roleAllowsAction(b.Role, action) {
			continue
		}
		if e.projectBoundary(b.Project) != targetBound {
			continue
		}
		return RuleMatch{
			ID:      "default:same-compartment",
			Origin:  "default",
			Effect:  EffectAllow,
			Reason:  fmt.Sprintf("same-compartment %s in %q via approved %s on %q (%s)", action, targetBound, b.Role, b.Project, vis),
			Binding: b.Key(),
		}, true
	}
	if policyRuleMatched {
		return RuleMatch{}, false
	}
	return RuleMatch{
		ID:     "default:cross-compartment-deny",
		Origin: "default",
		Effect: EffectDeny,
		Reason: fmt.Sprintf("cross-compartment %s from %s to %q is denied by default", action, p.ID, targetBound),
	}, true
}

// bindingSelectorMatch matches binding:<project>:<role> and role:<role> selectors.
// Both require the bound project to equal the target project, so one project's
// role never applies to another project. It returns the matched binding key.
func bindingSelectorMatch(sel string, p Principal, targetProject string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(sel))
	if targetProject == "" {
		return "", false
	}
	if rest, ok := strings.CutPrefix(s, "binding:"); ok {
		proj, role, ok := strings.Cut(rest, ":")
		if !ok {
			return "", false
		}
		for _, b := range p.Bindings {
			if b.Project == proj && b.Role == role && b.Project == targetProject {
				return b.Key(), true
			}
		}
		return "", false
	}
	if rest, ok := strings.CutPrefix(s, "role:"); ok {
		for _, b := range p.Bindings {
			if b.Role == rest && b.Project == targetProject {
				return b.Key(), true
			}
		}
	}
	return "", false
}

func (e *Engine) evalBuiltin(p Principal, action string, res Resource, filingRuleMatched, policyRuleMatched bool) (RuleMatch, bool) {
	if (p.Kind == PrincipalConsumer || p.Kind == PrincipalBridge) && isWriteAction(action) {
		return RuleMatch{
			ID:     "default:" + string(p.Kind) + "-no-write",
			Origin: "default",
			Effect: EffectDeny,
			Reason: fmt.Sprintf("%s principals may not %s", p.Kind, action),
		}, true
	}
	switch action {
	case ActionTicketFile:
		if filingRuleMatched {
			return RuleMatch{}, false
		}
		return RuleMatch{
			ID:     "default:internal-filing",
			Origin: "default",
			Effect: EffectAllow,
			Reason: "default internal cross-project filing policy: allow",
		}, true

	case ActionTicketRead, ActionProjectDiscover, ActionDocRead, ActionCharterRead, ActionRoadmapRead:
		return e.evalReadDiscover(p, action, res, policyRuleMatched)

	case ActionRoadmapSync, ActionDocSync:
		if p.Kind == PrincipalConsumer {
			return RuleMatch{
				ID:     "default:consumer-no-sync",
				Origin: "default",
				Effect: EffectDeny,
				Reason: fmt.Sprintf("named consumers may not %s", action),
			}, true
		}
		if isHubLevelPrincipal(p) || principalOwnsProject(p, res.Project) {
			return RuleMatch{
				ID:     "default:" + action,
				Origin: "default",
				Effect: EffectAllow,
				Reason: fmt.Sprintf("default policy permits %s for owning project or hub principal", action),
			}, true
		}
		return RuleMatch{
			ID:     "default:sync-owner-only",
			Origin: "default",
			Effect: EffectDeny,
			Reason: fmt.Sprintf("only owning project or hub principal may %s %q", action, res.Project),
		}, true

	case ActionBridgeSync:
		if isHubLevelPrincipal(p) {
			return RuleMatch{
				ID:     "default:" + action,
				Origin: "default",
				Effect: EffectAllow,
				Reason: "default policy permits bridge:sync for hub principals",
			}, true
		}
		if p.Kind == PrincipalBridge && principalOwnsProject(p, res.Project) {
			return RuleMatch{
				ID:     "default:bridge-sync-owned",
				Origin: "default",
				Effect: EffectAllow,
				Reason: fmt.Sprintf("bridge principal %q bound to project %q may sync it", p.ID, res.Project),
			}, true
		}
		return RuleMatch{}, false

	case ActionTicketUpdate, ActionTicketMove, ActionTicketComment, ActionTicketSubscribe, ActionGateTriage, ActionGatePublish, ActionPolicyPropose:
		return RuleMatch{
			ID:     "default:" + action,
			Origin: "default",
			Effect: EffectAllow,
			Reason: fmt.Sprintf("default policy permits %s for authenticated principals", action),
		}, true

	case ActionGateAdmit:
		if isExternalUntrusted(res) {
			// Validate the setting first so a malformed sidecar or hub value fails closed
			// even when a trusted_authors entry would otherwise admit the item.
			val, origin, inv := e.externalSetting(res.Project, "consider")
			if inv != nil {
				return *inv, true
			}
			if origin, ok := e.isTrustedAuthor(res.Project, res.GitHubAuthor); ok {
				id := "trusted-author:" + res.GitHubAuthor
				reason := fmt.Sprintf("author %q is in trusted_authors", res.GitHubAuthor)
				if strings.TrimSpace(res.GitHubAuthor) == "" {
					id = "trusted-author:*"
					reason = "trusted_authors wildcard '*' opts out of Gate 1 quarantine"
				}
				return RuleMatch{
					ID:     id,
					Origin: origin,
					Effect: EffectAllow,
					Reason: reason,
				}, true
			}
			if val == model.ConsiderHold {
				return RuleMatch{
					ID:     "default:gate1-quarantine",
					Origin: origin,
					Effect: EffectRequireHuman,
					Reason: "untrusted external item is held for Gate 1 human admission (consider: hold)",
				}, true
			}
			return RuleMatch{
				ID:     "default:consider",
				Origin: origin,
				Effect: EffectAllow,
				Reason: "untrusted external item is admitted for consideration (consider: allow); it gets no build or design authority",
			}, true
		}
		return RuleMatch{
			ID:     "default:gate1-internal",
			Origin: "default",
			Effect: EffectAllow,
			Reason: "internal or trusted item auto-admitted",
		}, true

	case ActionGateBuild:
		if isExternalUntrusted(res) {
			// Validate repair before the kind check so a malformed value never falls through
			// to the generic build-approval rule.
			repair, rOrigin, rInv := e.externalSetting(res.Project, "repair")
			if rInv != nil {
				return *rInv, true
			}
			kinds, origin := e.effectiveAutoBuildKinds(res.Project)
			if res.Kind != "" && slices.Contains(kinds, res.Kind) {
				switch repair {
				case model.RepairLabel:
					return RuleMatch{
						ID:     "auto-build-kind:" + res.Kind,
						Origin: rOrigin,
						Effect: EffectAllow,
						Reason: fmt.Sprintf("external kind %q is in auto_build_kinds (%v) and repair: label", res.Kind, kinds),
					}, true
				case model.RepairAsk:
					return RuleMatch{
						ID:     "default:gate3-repair-ask",
						Origin: rOrigin,
						Effect: EffectRequireHuman,
						Reason: fmt.Sprintf("external kind %q requires human repair approval (repair: ask)", res.Kind),
					}, true
				}
				if res.DefectVerified {
					return RuleMatch{
						ID:     "verified-defect:" + res.Kind,
						Origin: rOrigin,
						Effect: EffectAllow,
						Reason: fmt.Sprintf("external %s has a hub-recorded defect verification (repair: verified)", res.Kind),
					}, true
				}
				return RuleMatch{
					ID:     "default:gate3-unverified",
					Origin: rOrigin,
					Effect: EffectDeny,
					Reason: fmt.Sprintf("external %s has no hub-recorded defect verification, so it stays in investigation (repair: verified)", res.Kind),
					Remedy: "record a defect verification with 'flapboard policy verify-defect', or file a build judgment with 'flapboard policy request-judgment' if the intended behavior is unclear",
				}, true
			}
			kindLabel := res.Kind
			if kindLabel == "" {
				kindLabel = "unspecified"
			}
			return RuleMatch{
				ID:     "default:gate3-build-approval",
				Origin: origin,
				Effect: EffectRequireHuman,
				Reason: fmt.Sprintf("external kind %q is not in auto_build_kinds (%v) and requires Gate 3 human build approval", kindLabel, kinds),
			}, true
		}
		return RuleMatch{
			ID:     "default:gate3-internal",
			Origin: "default",
			Effect: EffectAllow,
			Reason: "internal ticket eligible for automatic build",
		}, true

	case ActionGateDesign:
		if isExternalUntrusted(res) {
			val, origin, inv := e.externalSetting(res.Project, "design")
			if inv != nil {
				return *inv, true
			}
			if res.DesignApproved {
				// An approved design judgment grants gate:design only. Explicit deny and
				// require_human rules still win by conflict resolution (deny > require_human > allow).
				return RuleMatch{
					ID:     "human-approved:design",
					Origin: "judgment-request",
					Effect: EffectAllow,
					Reason: "design work on this untrusted external item was explicitly approved by a human",
				}, true
			}
			if val == model.DesignAllow {
				return RuleMatch{
					ID:     "default:design-allow",
					Origin: origin,
					Effect: EffectAllow,
					Reason: "untrusted external item may be designed (design: allow)",
				}, true
			}
			return RuleMatch{
				ID:     "default:design-ask",
				Origin: origin,
				Effect: EffectRequireHuman,
				Reason: "design work on an untrusted external item requires human judgment (design: ask); a defect verification does not permit design",
			}, true
		}
		return RuleMatch{
			ID:     "default:design-internal",
			Origin: "default",
			Effect: EffectAllow,
			Reason: "internal or trusted item may be designed",
		}, true

	case ActionGateReply:
		if res.Kind == "pr" || res.PRReviewEvent != "" {
			if origin, ok := e.isAutoPostNonApprovingCommentOrg(res); ok {
				return RuleMatch{
					ID:     "pr:auto-post-non-approving-comment",
					Origin: origin,
					Effect: EffectAllow,
					Reason: fmt.Sprintf("repo %q matches auto_post_non_approving_comments_orgs", res.GitHubRepo),
				}, true
			}
		}
		reqHuman, origin := e.effectiveRequireHumanApproval(res.Project)
		if reqHuman {
			return RuleMatch{
				ID:     "gate5:require-human-approval",
				Origin: origin,
				Effect: EffectRequireHuman,
				Reason: "outbound public reply requires human approval in /outbox",
			}, true
		}
		return RuleMatch{
			ID:     "gate5:auto-reply",
			Origin: origin,
			Effect: EffectAllow,
			Reason: "require_human_approval is false",
		}, true

	case ActionGatePRReview:
		ev := strings.ToUpper(strings.TrimSpace(res.PRReviewEvent))
		if ev == "COMMENT" || ev == "REQUEST_CHANGES" {
			if origin, ok := e.isAutoPostNonApprovingCommentOrg(res); ok {
				return RuleMatch{
					ID:     "pr:auto-post-non-approving-comment",
					Origin: origin,
					Effect: EffectAllow,
					Reason: fmt.Sprintf("non-approving PR review (%s) on %q matches auto_post_non_approving_comments_orgs", ev, res.GitHubRepo),
				}, true
			}
		}
		return RuleMatch{
			ID:     "default:pr-gate:" + action,
			Origin: "default",
			Effect: EffectRequireHuman,
			Reason: fmt.Sprintf("outbound PR action %q requires human approval in /outbox", action),
		}, true

	case ActionGatePRMerge, ActionGatePRClose, ActionGatePRApproveCI, ActionGatePRCreate:
		return RuleMatch{
			ID:     "default:pr-gate:" + action,
			Origin: "default",
			Effect: EffectRequireHuman,
			Reason: fmt.Sprintf("outbound PR action %q requires human approval in /outbox", action),
		}, true

	case ActionGateCloseExternal:
		mode, origin := e.effectiveCloseOnPublish(res.Project)
		switch mode {
		case model.CloseOnPublishNever:
			return RuleMatch{
				ID:     "gate6:close-never",
				Origin: origin,
				Effect: EffectDeny,
				Reason: "close_on_publish is set to never",
			}, true
		case model.CloseOnPublishAlways:
			reqHuman, _ := e.effectiveRequireHumanApproval(res.Project)
			if reqHuman {
				return RuleMatch{
					ID:     "gate6:close-always-human",
					Origin: origin,
					Effect: EffectRequireHuman,
					Reason: "close_on_publish is always; requires human approval in /outbox",
				}, true
			}
			return RuleMatch{
				ID:     "gate6:close-always",
				Origin: origin,
				Effect: EffectAllow,
				Reason: "close_on_publish is always and require_human_approval is false",
			}, true
		default:
			return RuleMatch{
				ID:     "gate6:close-ask",
				Origin: origin,
				Effect: EffectRequireHuman,
				Reason: "close_on_publish is 'ask'; human opt-in required in /outbox",
			}, true
		}

	case ActionPolicyApprove, ActionGitHubEnable, ActionGitHubUpstream:
		return RuleMatch{
			ID:     "default:human-only:" + action,
			Origin: "default",
			Effect: EffectRequireHuman,
			Reason: fmt.Sprintf("action %q is strictly human-gated", action),
		}, true

	default:
		return RuleMatch{}, false
	}
}

func (e *Engine) evalReadDiscover(p Principal, action string, res Resource, policyRuleMatched bool) (RuleMatch, bool) {
	if isHubLevelPrincipal(p) || (p.Kind == PrincipalConsumer && p.ScopeProject == "" && len(p.Projects) == 0) {
		return RuleMatch{
			ID:     "default:" + action,
			Origin: "default",
			Effect: EffectAllow,
			Reason: fmt.Sprintf("hub principal permitted for %s", action),
		}, true
	}
	if principalOwnsProject(p, res.Project) {
		return RuleMatch{
			ID:     "default:same-project-read",
			Origin: "default",
			Effect: EffectAllow,
			Reason: fmt.Sprintf("owning project %q permitted for %s", res.Project, action),
		}, true
	}
	vis := model.NormalizeVisibility(res.Visibility)
	if vis == model.VisibilityPrivate {
		return RuleMatch{
			ID:     "default:visibility-private",
			Origin: "default",
			Effect: EffectDeny,
			Reason: fmt.Sprintf("%s denied: item visibility is private (fail-closed)", action),
		}, true
	}
	targetBound := e.effectiveTargetBoundary(res)
	srcBounds := e.principalBoundaries(p)
	if slices.Contains(srcBounds, targetBound) {
		return RuleMatch{
			ID:     "default:same-compartment",
			Origin: "default",
			Effect: EffectAllow,
			Reason: fmt.Sprintf("same-compartment %s in %q (%s)", action, targetBound, vis),
		}, true
	}
	if policyRuleMatched {
		return RuleMatch{}, false
	}
	return RuleMatch{
		ID:     "default:cross-compartment-deny",
		Origin: "default",
		Effect: EffectDeny,
		Reason: fmt.Sprintf("cross-compartment %s from %v to %q is denied by default", action, srcBounds, targetBound),
	}, true
}

func (e *Engine) effectiveTargetBoundary(res Resource) string {
	if res.TargetBoundary != "" {
		return model.NormalizeBoundary(res.TargetBoundary)
	}
	if proj, ok := e.projects[res.Project]; ok {
		return proj.EffectiveBoundary()
	}
	return model.BoundaryPersonal
}

func (e *Engine) projectBoundary(slug string) string {
	if proj, ok := e.projects[strings.ToLower(strings.TrimSpace(slug))]; ok {
		return proj.EffectiveBoundary()
	}
	return model.BoundaryPersonal
}

func (e *Engine) principalBoundaries(p Principal) []string {
	if p.ScopeProject != "" {
		return []string{e.projectBoundary(p.ScopeProject)}
	}
	if len(p.Projects) == 0 {
		return nil
	}
	out := make([]string, 0, len(p.Projects))
	for _, proj := range p.Projects {
		b := e.projectBoundary(proj)
		if !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}

func isHubLevelPrincipal(p Principal) bool {
	return (p.Kind == PrincipalHuman || p.Kind == PrincipalHub || p.Kind == PrincipalPoller || (p.Kind == PrincipalProject && p.Proxy)) &&
		p.ScopeProject == "" && len(p.Projects) == 0
}

// isWriteAction reports whether action mutates tickets, gates, policy, or trust state.
// bridge:sync is excluded: it is the bridge's own sanctioned write path.
func isWriteAction(action string) bool {
	switch action {
	case ActionTicketFile, ActionTicketUpdate, ActionTicketMove, ActionTicketComment, ActionTicketSubscribe,
		ActionRoadmapSync, ActionDocSync, ActionPolicyPropose, ActionPolicyApprove,
		ActionGitHubEnable, ActionGitHubUpstream, ActionTrustChange:
		return true
	}
	return strings.HasPrefix(action, "gate:")
}

// IsOwnerPrincipal reports whether p owns slug: a hub-level principal, a principal
// whose scope or project list covers slug (ScopeProject takes precedence), or a
// maintainer binding on slug whose scope is empty or equal to slug.
func IsOwnerPrincipal(p Principal, slug string) bool {
	// Consumers and bridges never own a project, whatever their scope.
	if p.Kind == PrincipalConsumer || p.Kind == PrincipalBridge {
		return false
	}
	// Binding principals (participants, viewers, reporters, and any token whose bindings were
	// enforced, even if narrowed or invalidated to empty) own only through a maintainer pair.
	// This check precedes the hub-level grant so sticky enforcement cannot be bypassed.
	if isBindingPrincipal(p) {
		return slices.Contains(p.Bindings, model.ProjectBinding{Project: slug, Role: model.RoleMaintainer})
	}
	if isHubLevelPrincipal(p) {
		return true
	}
	if p.ScopeProject != "" && p.ScopeProject != slug {
		return false
	}
	return principalOwnsProject(p, slug)
}

// PrincipalMatchesSelectors reports whether p matches any of selectors for project.
// It uses the same two checks evalPolicyRule applies to PolicyRule.Principals.
// Empty selectors match nobody.
func (e *Engine) PrincipalMatchesSelectors(p Principal, project string, selectors []string) bool {
	srcBounds := e.principalBoundaries(p)
	for _, sel := range selectors {
		if principalSelectorMatchesWithBoundaries(sel, p, srcBounds) {
			return true
		}
		if _, ok := bindingSelectorMatch(sel, p, project); ok {
			return true
		}
	}
	return false
}

// AudienceForbidCovered reports whether a structural deny rule in the hub policy or
// the project's policy covers an audience of selectors for project: it must deny
// project:discover, roadmap:read and ticket:read (or *) for those principals, with
// no narrowing list. Empty selectors match nobody, so they are trivially covered.
func (e *Engine) AudienceForbidCovered(project string, selectors []string) bool {
	if len(selectors) == 0 {
		return true
	}
	proj := strings.ToLower(strings.TrimSpace(project))
	rules := slices.Clone(e.hubPolicy.Rules)
	if pr, ok := e.projects[proj]; ok && pr.Policy != nil {
		rules = append(rules, pr.Policy.Rules...)
	}
	want := make([]string, 0, len(selectors))
	for _, s := range selectors {
		want = append(want, strings.ToLower(strings.TrimSpace(s)))
	}
	for _, r := range rules {
		if ruleCoversAudience(r, proj, want) {
			return true
		}
	}
	return false
}

func ruleCoversAudience(r model.PolicyRule, project string, selectors []string) bool {
	if eff, ok := NormalizeEffect(r.Effect); !ok || eff != EffectDeny {
		return false
	}
	actions := make([]string, 0, len(r.Actions))
	for _, a := range r.Actions {
		actions = append(actions, NormalizeAction(a))
	}
	if !slices.Contains(actions, "*") {
		for _, need := range []string{ActionProjectDiscover, ActionRoadmapRead, ActionTicketRead} {
			if !slices.Contains(actions, need) {
				return false
			}
		}
	}
	if !listMatchesValue(r.Projects, project) {
		return false
	}
	principals := make([]string, 0, len(r.Principals))
	for _, p := range r.Principals {
		principals = append(principals, strings.ToLower(strings.TrimSpace(p)))
	}
	if !slices.Contains(principals, "*") {
		for _, sel := range selectors {
			if !slices.Contains(principals, sel) {
				return false
			}
		}
	}
	return len(r.Boundaries) == 0 && len(r.Visibilities) == 0 && len(r.AudienceTags) == 0 &&
		len(r.Kinds) == 0 && len(r.Provenances) == 0 && len(r.Trusts) == 0 && len(r.Authors) == 0
}

func principalOwnsProject(p Principal, projectSlug string) bool {
	if projectSlug == "" {
		return false
	}
	if p.ScopeProject != "" {
		return p.ScopeProject == projectSlug
	}
	return slices.Contains(p.Projects, projectSlug)
}

func isExternalUntrusted(res Resource) bool {
	if res.Trust == "untrusted" {
		return true
	}
	prov := strings.ToLower(strings.TrimSpace(res.Provenance))
	return prov == "github" || strings.HasPrefix(prov, "github:") ||
		prov == "email" || strings.HasPrefix(prov, "email:")
}

// TrustedAuthorMatch reports whether author is listed in trusted_authors for the project
// (the hub list, or the project's own list). It is the same check gate:admit uses.
func (e *Engine) TrustedAuthorMatch(projectSlug, author string) bool {
	_, ok := e.isTrustedAuthor(projectSlug, author)
	return ok
}

// BuiltinTrustedAuthorRuleID returns the rule ID the built-in gate:admit trusted-author match uses for
// an author. A configured PolicyRule cannot produce it unless it names this exact ID.
func BuiltinTrustedAuthorRuleID(author string) string {
	if strings.TrimSpace(author) == "" {
		return "trusted-author:*"
	}
	return "trusted-author:" + author
}

func (e *Engine) isTrustedAuthor(projectSlug, author string) (string, bool) {
	author = strings.ToLower(strings.TrimSpace(author))
	matches := func(entries []string) bool {
		for _, a := range entries {
			entry := strings.ToLower(strings.TrimSpace(a))
			if entry == "" {
				continue
			}
			if entry == "*" {
				return true
			}
			if author != "" && entry == author {
				return true
			}
		}
		return false
	}
	if matches(e.hubPolicy.TrustedAuthors) {
		return "config.yaml", true
	}
	if proj, ok := e.projects[projectSlug]; ok && proj.Policy != nil && matches(proj.Policy.TrustedAuthors) {
		return "project.yaml:" + proj.Slug, true
	}
	return "", false
}

func (e *Engine) isAutoPostNonApprovingCommentOrg(res Resource) (string, bool) {
	repo := strings.ToLower(strings.TrimSpace(res.GitHubRepo))
	if repo == "" && strings.HasPrefix(res.Provenance, "github:") {
		raw := strings.TrimPrefix(res.Provenance, "github:")
		if base, _, ok := strings.Cut(raw, "#"); ok {
			repo = base
		} else {
			repo = raw
		}
	}
	org, _, ok := strings.Cut(repo, "/")
	if !ok || org == "" {
		return "", false
	}
	matchesOrg := func(entries []string) bool {
		for _, entry := range entries {
			entry = strings.ToLower(strings.TrimSpace(entry))
			if entry == "" {
				continue
			}
			if entry == org || entry == repo {
				return true
			}
		}
		return false
	}
	if proj, ok := e.projects[res.Project]; ok && proj.Policy != nil && matchesOrg(proj.Policy.AutoPostNonApprovingCommentsOrgs) {
		return "project.yaml:" + proj.Slug, true
	}
	if matchesOrg(e.hubPolicy.AutoPostNonApprovingCommentsOrgs) {
		return "config.yaml", true
	}
	return "", false
}

// externalSetting resolves one policy.external_defaults key: the project sidecar,
// then the hub config, then the built-in default. An invalid value returns a
// require_human match with an invalid-setting rule ID and never falls back.
func (e *Engine) externalSetting(projectSlug, key string) (string, string, *RuleMatch) {
	valid := map[string][]string{
		"consider": {model.ConsiderAllow, model.ConsiderHold},
		"repair":   {model.RepairVerified, model.RepairLabel, model.RepairAsk},
		"design":   {model.DesignAsk, model.DesignAllow},
	}[key]
	defaults := map[string]string{"consider": model.ConsiderAllow, "repair": model.RepairVerified, "design": model.DesignAsk}
	pick := func(d *model.ExternalActionDefaults) string {
		if d == nil {
			return ""
		}
		switch key {
		case "consider":
			return d.Consider
		case "repair":
			return d.Repair
		}
		return d.Design
	}
	invalid := func(id, origin, reason string) *RuleMatch {
		return &RuleMatch{
			ID:     id,
			Origin: origin,
			Effect: EffectRequireHuman,
			Reason: reason,
			Remedy: "fix the external_defaults value and reload; the hub never silently falls back to a default",
		}
	}
	if proj, ok := e.projects[projectSlug]; ok {
		if proj.Policy != nil && proj.Policy.ExternalDefaults != nil {
			return "", "project.yaml:" + proj.Slug, invalid("invalid-setting:project.yaml:external_defaults", "project.yaml:"+proj.Slug,
				"policy.external_defaults in project.yaml is not honored; move it into external-defaults.yaml")
		}
		if proj.ExternalDefaultsErr != "" {
			return "", "external-defaults.yaml:" + proj.Slug, invalid("invalid-setting:external-defaults.yaml", "external-defaults.yaml:"+proj.Slug,
				"external-defaults.yaml is malformed: "+proj.ExternalDefaultsErr)
		}
		if v := pick(proj.ExternalDefaults); v != "" {
			origin := "external-defaults.yaml:" + proj.Slug
			if !slices.Contains(valid, v) {
				return "", origin, invalid("invalid-setting:external_defaults."+key, origin,
					fmt.Sprintf("external_defaults.%s %q is not one of %v", key, v, valid))
			}
			return v, origin, nil
		}
	}
	if v := pick(e.hubPolicy.ExternalDefaults); v != "" {
		if !slices.Contains(valid, v) {
			return "", "config.yaml", invalid("invalid-setting:external_defaults."+key, "config.yaml",
				fmt.Sprintf("policy.external_defaults.%s %q is not one of %v", key, v, valid))
		}
		return v, "config.yaml", nil
	}
	return defaults[key], "default", nil
}

func (e *Engine) effectiveAutoBuildKinds(projectSlug string) ([]string, string) {
	if proj, ok := e.projects[projectSlug]; ok && proj.Policy != nil && proj.Policy.AutoBuildKinds != nil {
		return proj.Policy.EffectiveAutoBuildKinds(), "project.yaml:" + proj.Slug
	}
	if e.hubPolicy.AutoBuildKinds != nil {
		return e.hubPolicy.EffectiveAutoBuildKinds(), "config.yaml"
	}
	return slices.Clone(model.DefaultAutoBuildKinds), "default"
}

func (e *Engine) effectiveRequireHumanApproval(projectSlug string) (bool, string) {
	if proj, ok := e.projects[projectSlug]; ok {
		if proj.Policy != nil && proj.Policy.RequireHumanApproval != nil {
			return *proj.Policy.RequireHumanApproval, "project.yaml:" + proj.Slug
		}
		if proj.Sync != nil && proj.Sync.GitHub != nil && proj.Sync.GitHub.RequireHumanApproval != nil {
			return *proj.Sync.GitHub.RequireHumanApproval, "project.yaml:" + proj.Slug
		}
	}
	if e.hubPolicy.RequireHumanApproval != nil {
		return *e.hubPolicy.RequireHumanApproval, "config.yaml"
	}
	return true, "default"
}

func (e *Engine) effectiveCloseOnPublish(projectSlug string) (string, string) {
	if proj, ok := e.projects[projectSlug]; ok && proj.Policy != nil && strings.TrimSpace(proj.Policy.CloseOnPublish) != "" {
		return proj.Policy.EffectiveCloseOnPublish(), "project.yaml:" + proj.Slug
	}
	if strings.TrimSpace(e.hubPolicy.CloseOnPublish) != "" {
		return e.hubPolicy.EffectiveCloseOnPublish(), "config.yaml"
	}
	return model.CloseOnPublishAsk, "default"
}

// RulesForPrincipal returns effective rules visible to p (omitting rules specifically
// targeting other principals so scoped agents cannot inspect another principal's constraints).
func (e *Engine) RulesForPrincipal(p Principal, projectFilter string) []RuleSummary {
	projectFilter = strings.ToLower(strings.TrimSpace(projectFilter))
	var out []RuleSummary

	srcBounds := e.principalBoundaries(p)
	for i, r := range e.hubPolicy.Rules {
		if !ruleVisibleToPrincipal(r.Principals, p, srcBounds, func(proj string) bool { return listMatchesValue(r.Projects, proj) }) {
			continue
		}
		if projectFilter != "" && !listMatchesValue(r.Projects, projectFilter) {
			continue
		}
		eff, ok := NormalizeEffect(r.Effect)
		if !ok {
			continue
		}
		id := r.ID
		if id == "" {
			id = fmt.Sprintf("hub:rule:%d", i+1)
		}
		out = append(out, RuleSummary{
			ID:          id,
			Origin:      "config.yaml",
			Source:      "policy_rule",
			Principals:  slices.Clone(r.Principals),
			Actions:     slices.Clone(r.Actions),
			Projects:    slices.Clone(r.Projects),
			Kinds:       slices.Clone(r.Kinds),
			Provenances: slices.Clone(r.Provenances),
			Trusts:      slices.Clone(r.Trusts),
			Authors:     slices.Clone(r.Authors),
			Effect:      eff,
			Reason:      r.Reason,
		})
	}

	for i, fr := range e.hubPolicy.FilingRules {
		if !principalSelectorMatches(fr.From, p) && !bindingSelectorVisible(fr.From, p, func(proj string) bool { return fr.To == "" || valueMatches(fr.To, proj) }) && p.Kind != PrincipalHuman && p.Kind != PrincipalHub {
			continue
		}
		if projectFilter != "" && !valueMatches(fr.To, projectFilter) {
			continue
		}
		eff, ok := NormalizeEffect(fr.Effect)
		if !ok {
			continue
		}
		out = append(out, RuleSummary{
			ID:          fmt.Sprintf("hub:filing:%d", i+1),
			Origin:      "config.yaml",
			Source:      "filing_rule",
			Principals:  nonEmptySlice(fr.From),
			Actions:     []string{ActionTicketFile},
			Projects:    nonEmptySlice(fr.To),
			Kinds:       slices.Clone(fr.Kinds),
			Provenances: slices.Clone(fr.Provenance),
			Trusts:      slices.Clone(fr.Trust),
			Effect:      eff,
			Reason:      fr.Reason,
		})
	}

	slugs := make([]string, 0, len(e.projects))
	for slug := range e.projects {
		slugs = append(slugs, slug)
	}
	slices.Sort(slugs)

	for _, slug := range slugs {
		if projectFilter != "" && slug != projectFilter {
			continue
		}
		if !projectVisibleToPrincipal(slug, p) {
			continue
		}
		proj := e.projects[slug]
		if proj.Policy == nil {
			continue
		}
		origin := "project.yaml:" + slug
		for i, r := range proj.Policy.Rules {
			if !ruleVisibleToPrincipal(r.Principals, p, srcBounds, func(proj string) bool { return listMatchesValue(r.Projects, proj) }) {
				continue
			}
			eff, ok := NormalizeEffect(r.Effect)
			if !ok {
				continue
			}
			id := r.ID
			if id == "" {
				id = fmt.Sprintf("project:%s:rule:%d", slug, i+1)
			}
			out = append(out, RuleSummary{
				ID:          id,
				Origin:      origin,
				Source:      "policy_rule",
				Principals:  slices.Clone(r.Principals),
				Actions:     slices.Clone(r.Actions),
				Projects:    slices.Clone(r.Projects),
				Kinds:       slices.Clone(r.Kinds),
				Provenances: slices.Clone(r.Provenances),
				Trusts:      slices.Clone(r.Trusts),
				Authors:     slices.Clone(r.Authors),
				Effect:      eff,
				Reason:      r.Reason,
			})
		}
		for i, fr := range proj.Policy.FilingRules {
			if !principalSelectorMatches(fr.From, p) && !bindingSelectorVisible(fr.From, p, func(proj string) bool { return fr.To == "" || valueMatches(fr.To, proj) }) && p.Kind != PrincipalHuman && p.Kind != PrincipalHub {
				continue
			}
			eff, ok := NormalizeEffect(fr.Effect)
			if !ok {
				continue
			}
			out = append(out, RuleSummary{
				ID:          fmt.Sprintf("project:%s:filing:%d", slug, i+1),
				Origin:      origin,
				Source:      "filing_rule",
				Principals:  nonEmptySlice(fr.From),
				Actions:     []string{ActionTicketFile},
				Projects:    nonEmptySlice(fr.To),
				Kinds:       slices.Clone(fr.Kinds),
				Provenances: slices.Clone(fr.Provenance),
				Trusts:      slices.Clone(fr.Trust),
				Effect:      eff,
				Reason:      fr.Reason,
			})
		}
	}

	// Include baseline default rules so callers can inspect built-in behavior.
	out = append(out,
		RuleSummary{
			ID:      "default:internal-filing",
			Origin:  "default",
			Source:  "default",
			Actions: []string{ActionTicketFile},
			Effect:  EffectAllow,
			Reason:  "internal cross-project filing defaults to allow",
		},
		RuleSummary{
			ID:      "default:gate1-quarantine",
			Origin:  "default",
			Source:  "default",
			Actions: []string{ActionGateAdmit},
			Trusts:  []string{"untrusted"},
			Effect:  EffectRequireHuman,
			Reason:  "untrusted external items require Gate 1 human admission unless author is in trusted_authors",
		},
		RuleSummary{
			ID:      "default:gate3-auto-build",
			Origin:  "default",
			Source:  "default",
			Actions: []string{ActionGateBuild},
			Kinds:   e.hubPolicy.EffectiveAutoBuildKinds(),
			Trusts:  []string{"untrusted"},
			Effect:  EffectAllow,
			Reason:  "external tickets matching auto_build_kinds are eligible for automatic build",
		},
		RuleSummary{
			ID:      "default:human-only-gates",
			Origin:  "default",
			Source:  "default",
			Actions: []string{ActionPolicyApprove, ActionGitHubEnable, ActionGitHubUpstream},
			Effect:  EffectRequireHuman,
			Reason:  "policy approvals and GitHub enable/upstream actions always require a host human cookie",
		},
	)

	return out
}

func nonEmptySlice(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return []string{s}
}

func ruleVisibleToPrincipal(selectors []string, p Principal, srcBounds []string, targetOK func(string) bool) bool {
	if p.Kind == PrincipalHuman || p.Kind == PrincipalHub {
		return true
	}
	if len(selectors) == 0 {
		return true
	}
	for _, sel := range selectors {
		if principalSelectorMatchesWithBoundaries(sel, p, srcBounds) || bindingSelectorVisible(sel, p, targetOK) {
			return true
		}
	}
	return false
}

// bindingSelectorVisible reports whether a binding:<project>:<role> or role:<role>
// selector can apply to p on a target project accepted by targetOK. A selector is
// visible only through a pair p actually holds, so other participants' pairs stay hidden.
func bindingSelectorVisible(sel string, p Principal, targetOK func(string) bool) bool {
	s := strings.ToLower(strings.TrimSpace(sel))
	if rest, ok := strings.CutPrefix(s, "binding:"); ok {
		proj, role, ok := strings.Cut(rest, ":")
		if !ok {
			return false
		}
		for _, b := range p.Bindings {
			if b.Project == proj && b.Role == role && targetOK(proj) {
				return true
			}
		}
		return false
	}
	if rest, ok := strings.CutPrefix(s, "role:"); ok {
		for _, b := range p.Bindings {
			if b.Role == rest && targetOK(b.Project) {
				return true
			}
		}
	}
	return false
}

func projectVisibleToPrincipal(slug string, p Principal) bool {
	// A trusted scope confines every principal, human included.
	if p.ScopeProject != "" {
		return p.ScopeProject == slug
	}
	if p.Kind == PrincipalHuman {
		return true
	}
	if p.Kind == PrincipalHub {
		return true
	}
	if len(p.Projects) == 0 {
		// Unscoped principals with hub reach see every project; others see none.
		return isHubLevelPrincipal(p) || (p.Kind == PrincipalConsumer)
	}
	return slices.Contains(p.Projects, slug)
}

func normalizeResource(r Resource) Resource {
	var tags []string
	for _, t := range r.AudienceTags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t != "" && !slices.Contains(tags, t) {
			tags = append(tags, t)
		}
	}
	var tb string
	if strings.TrimSpace(r.TargetBoundary) != "" {
		tb = model.NormalizeBoundary(r.TargetBoundary)
	}
	var vis string
	if strings.TrimSpace(r.Visibility) != "" {
		vis = model.NormalizeVisibility(r.Visibility)
	}
	return Resource{
		Project:        strings.ToLower(strings.TrimSpace(r.Project)),
		TargetBoundary: tb,
		Visibility:     vis,
		AudienceTags:   tags,
		TicketID:       strings.ToUpper(strings.TrimSpace(r.TicketID)),
		Kind:           strings.ToLower(strings.TrimSpace(r.Kind)),
		Provenance:     strings.ToLower(strings.TrimSpace(r.Provenance)),
		Trust:          strings.ToLower(strings.TrimSpace(r.Trust)),
		Sensitivity:    strings.ToLower(strings.TrimSpace(r.Sensitivity)),
		GitHubAuthor:   strings.ToLower(strings.TrimSpace(r.GitHubAuthor)),
		GitHubRepo:     strings.ToLower(strings.TrimSpace(r.GitHubRepo)),
		PRReviewEvent:  strings.ToUpper(strings.TrimSpace(r.PRReviewEvent)),
		SourceRef:      strings.TrimSpace(r.SourceRef),
		Requester:      r.Requester, // compared exactly to the principal ID; never trimmed
		DefectVerified: r.DefectVerified,
		DesignApproved: r.DesignApproved,
	}
}

func evalPolicyRule(defaultID, origin string, r model.PolicyRule, p Principal, srcBounds []string, action string, res Resource, targetBound string) (RuleMatch, bool) {
	eff, ok := NormalizeEffect(r.Effect)
	if !ok {
		return RuleMatch{}, false
	}
	bindingKey := ""
	if len(r.Principals) > 0 {
		matched := false
		for _, sel := range r.Principals {
			if principalSelectorMatchesWithBoundaries(sel, p, srcBounds) {
				matched = true
				break
			}
			if key, ok := bindingSelectorMatch(sel, p, res.Project); ok {
				bindingKey = key
				matched = true
				break
			}
		}
		if !matched {
			return RuleMatch{}, false
		}
	}
	if len(r.Actions) > 0 {
		matched := false
		for _, a := range r.Actions {
			norm := NormalizeAction(a)
			// deny and require_human rules naming ticket:update also constrain request:maintain.
			carried := action == ActionRequestMaintain && norm == ActionTicketUpdate && eff != EffectAllow
			if norm == "*" || norm == action || carried {
				matched = true
				break
			}
		}
		if !matched {
			return RuleMatch{}, false
		}
	}
	if !listMatchesValue(r.Projects, res.Project) {
		return RuleMatch{}, false
	}
	if !listMatchesValue(r.Boundaries, targetBound) {
		return RuleMatch{}, false
	}
	if !listMatchesValue(r.Visibilities, model.NormalizeVisibility(res.Visibility)) {
		return RuleMatch{}, false
	}
	if len(r.AudienceTags) > 0 && !listMatchesAny(r.AudienceTags, res.AudienceTags) {
		return RuleMatch{}, false
	}
	if !listMatchesValue(r.Kinds, res.Kind) {
		return RuleMatch{}, false
	}
	if !listMatchesValue(r.Provenances, res.Provenance) {
		return RuleMatch{}, false
	}
	if !listMatchesValue(r.Trusts, res.Trust) {
		return RuleMatch{}, false
	}
	if !listMatchesValue(r.Authors, res.GitHubAuthor) {
		return RuleMatch{}, false
	}
	id := strings.TrimSpace(r.ID)
	if id == "" {
		id = defaultID
	}
	reason := strings.TrimSpace(r.Reason)
	if reason == "" {
		reason = fmt.Sprintf("matched rule %s (%s)", id, eff)
	}
	return RuleMatch{
		ID:      id,
		Origin:  origin,
		Effect:  eff,
		Reason:  reason,
		Binding: bindingKey,
	}, true
}

func evalFilingRule(id, origin string, fr model.FilingRule, p Principal, res Resource) (RuleMatch, bool) {
	eff, ok := NormalizeEffect(fr.Effect)
	if !ok {
		return RuleMatch{}, false
	}
	bindingKey := ""
	if strings.TrimSpace(fr.From) != "" && !principalSelectorMatches(fr.From, p) {
		key, ok := bindingSelectorMatch(fr.From, p, res.Project)
		if !ok {
			return RuleMatch{}, false
		}
		bindingKey = key
	}
	if strings.TrimSpace(fr.To) != "" && !valueMatches(fr.To, res.Project) {
		return RuleMatch{}, false
	}
	if !listMatchesValue(fr.Kinds, res.Kind) {
		return RuleMatch{}, false
	}
	if !listMatchesValue(fr.Provenance, res.Provenance) {
		return RuleMatch{}, false
	}
	if !listMatchesValue(fr.Trust, res.Trust) {
		return RuleMatch{}, false
	}
	reason := strings.TrimSpace(fr.Reason)
	if reason == "" {
		reason = fmt.Sprintf("matched filing rule %s (%s -> %s: %s)", id, fr.From, fr.To, eff)
	}
	return RuleMatch{
		ID:      id,
		Origin:  origin,
		Effect:  eff,
		Reason:  reason,
		Binding: bindingKey,
	}, true
}

func principalSelectorMatches(sel string, p Principal) bool {
	return principalSelectorMatchesWithBoundaries(sel, p, nil)
}

func principalSelectorMatchesWithBoundaries(sel string, p Principal, srcBounds []string) bool {
	s := strings.ToLower(strings.TrimSpace(sel))
	if s == "" || s == "*" {
		return true
	}
	if strings.HasPrefix(s, "boundary:") {
		wantBound := strings.TrimPrefix(s, "boundary:")
		return wantBound != "" && slices.Contains(srcBounds, wantBound)
	}
	if s == strings.ToLower(p.ID) {
		return true
	}
	if s == string(p.Kind)+":*" || s == string(p.Kind) {
		return true
	}
	if p.Proxy {
		// A kind: proxy caller matches its bare workspace slug, the proxy kind, and any boundary.
		if s == "proxy" || s == "boundary:*" {
			return true
		}
		if caller := strings.TrimPrefix(strings.ToLower(p.ID), "project:"); caller != "" && s == caller {
			return true
		}
	}
	// Support matching project slug directly (e.g. "flapboard" or "project:flapboard")
	// for filing rules' From field.
	for _, proj := range p.Projects {
		if s == proj || s == "project:"+proj {
			return true
		}
	}
	if p.ScopeProject != "" && (s == p.ScopeProject || s == "project:"+p.ScopeProject) {
		return true
	}
	return false
}

func listMatchesAny(allowed, vals []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, v := range vals {
		if listMatchesValue(allowed, v) {
			return true
		}
	}
	return false
}

func listMatchesValue(allowed []string, val string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, item := range allowed {
		if valueMatches(item, val) {
			return true
		}
	}
	return false
}

func valueMatches(pattern, val string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "*" {
		return true
	}
	return p != "" && p == strings.ToLower(strings.TrimSpace(val))
}

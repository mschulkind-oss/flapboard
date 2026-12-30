package model

// Architecture and invariants: docs/reference/sidings-upstream-github-feedback/README.md

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	// MaxBodyBytes caps ticket and comment Markdown bodies in v1 (256 KiB).
	MaxBodyBytes = 256 * 1024

	// InboxProject is the built-in holding queue for tickets filed without --project.
	InboxProject = "inbox"

	// Built-in board types.
	// BoardTypeSiding ("siding") is the preferred user-facing name for unadopted/external boards;
	// on disk and on the wire it normalizes to BoardTypeExternal ("external") during bridge
	// releases so older servers and CLIs remain 100% compatible.
	BoardTypeManaged  = "managed"
	BoardTypeExternal = "external"
	BoardTypeSiding   = "siding"

	// Built-in Web UI sections.
	SectionConcourse = "concourse"
	SectionExternal  = "external"

	maxSlugWords = 5
	maxSlugChars = 36
)

// BoardType defines the lifecycle, UI section, and creation rules for a class of boards.
// Built-in presets ship out of the box; user-defined types can layer onto this registry later.
type BoardType struct {
	Name                    string   `json:"name"`
	Section                 string   `json:"section"`
	IncludeInConcourseStats bool     `json:"include_in_concourse_stats"`
	Statuses                []string `json:"statuses"`
	TerminalStatuses        []string `json:"terminal_statuses"`
	// ActionableFor maps every status in Statuses to the roles (owner | filer | human) that
	// the stage wakes by default; an empty slice marks an informational or unowned stage.
	ActionableFor map[string][]string `json:"actionable_for"`
	AutoCreate    bool                `json:"auto_create"`
}

var builtinBoardTypes = map[string]BoardType{
	BoardTypeManaged: {
		Name:                    BoardTypeManaged,
		Section:                 SectionConcourse,
		IncludeInConcourseStats: true,
		Statuses:                []string{"open", "triaged", "in_progress", "needs_info", "paused", "resolved", "closed", "wontfix"},
		TerminalStatuses:        []string{"resolved", "closed", "wontfix"},
		ActionableFor: map[string][]string{
			"open":        {RoleOwner},
			"triaged":     {},
			"in_progress": {},
			"needs_info":  {RoleFiler},
			"paused":      {},
			"resolved":    {RoleFiler},
			"closed":      {RoleFiler},
			"wontfix":     {RoleFiler},
		},
		AutoCreate: false,
	},
	BoardTypeExternal: {
		Name:                    BoardTypeExternal,
		Section:                 SectionExternal,
		IncludeInConcourseStats: false,
		Statuses:                []string{"open", "upstreamed", "resolved", "dismissed"},
		TerminalStatuses:        []string{"upstreamed", "resolved", "dismissed"},
		ActionableFor: map[string][]string{
			"open":       {},
			"upstreamed": {RoleFiler},
			"resolved":   {RoleFiler},
			"dismissed":  {RoleFiler},
		},
		AutoCreate: true,
	},
}

// NormalizeBoardType canonicalizes board type names and aliases ("siding"/"sidings" -> "external",
// empty -> "managed") so old and new clients/servers interoperate safely.
func NormalizeBoardType(name string) string {
	norm := strings.ToLower(strings.TrimSpace(name))
	switch norm {
	case "":
		return BoardTypeManaged
	case BoardTypeSiding, "sidings":
		return BoardTypeExternal
	default:
		return norm
	}
}

// LookupBoardType returns the BoardType preset for name (empty defaults to managed;
// "siding"/"sidings" aliases to "external").
func LookupBoardType(name string) (BoardType, bool) {
	bt, ok := builtinBoardTypes[NormalizeBoardType(name)]
	return bt, ok
}

// IsValidBoardType reports whether name is a known board type (or empty for default managed).
func IsValidBoardType(name string) bool {
	_, ok := LookupBoardType(name)
	return ok
}

// IsValidStatusForType reports whether status is allowed for boardType.
func IsValidStatusForType(boardType, status string) bool {
	bt, ok := LookupBoardType(boardType)
	if !ok {
		return false
	}
	return slices.Contains(bt.Statuses, status)
}

// IsTerminalStatusForType reports whether status is terminal (cleared/closed) for boardType.
func IsTerminalStatusForType(boardType, status string) bool {
	bt, ok := LookupBoardType(boardType)
	if !ok {
		return false
	}
	return slices.Contains(bt.TerminalStatuses, status)
}

// Project is the canonical metadata stored in <store>/<slug>/project.yaml.
type Project struct {
	Slug        string             `yaml:"slug" json:"slug"`
	Type        string             `yaml:"type,omitempty" json:"type,omitempty"`
	Boundary    string             `yaml:"boundary,omitempty" json:"boundary,omitempty"`
	Visibility  string             `yaml:"visibility,omitempty" json:"visibility,omitempty"`
	DisplayName string             `yaml:"display_name,omitempty" json:"display_name,omitempty"`
	Description string             `yaml:"description,omitempty" json:"description,omitempty"`
	IDPrefix    string             `yaml:"id_prefix,omitempty" json:"id_prefix,omitempty"`
	Kinds       []string           `yaml:"kinds,omitempty" json:"kinds,omitempty"`
	Repo        string             `yaml:"repo,omitempty" json:"repo,omitempty"`
	Keywords    []string           `yaml:"keywords,omitempty" json:"keywords,omitempty"`
	Topics      []string           `yaml:"topics,omitempty" json:"topics,omitempty"`
	Metadata    map[string]string  `yaml:"metadata,omitempty" json:"metadata,omitempty"`
	Sync        *ProjectSyncConfig `yaml:"sync,omitempty" json:"sync,omitempty"`
	Docs        *ProjectDocsConfig `yaml:"docs,omitempty" json:"docs,omitempty"`
	Policy      *PolicyConfig      `yaml:"policy,omitempty" json:"policy,omitempty"`
	// ExternalDefaults is read from <store>/<slug>/external-defaults.yaml only.
	// It is never marshaled into project.yaml.
	ExternalDefaults    *ExternalActionDefaults `yaml:"-" json:"-"`
	ExternalDefaultsErr string                  `yaml:"-" json:"-"`
	BuiltIn             bool                    `yaml:"-" json:"built_in,omitempty"`
	CreatedAt           time.Time               `yaml:"created_at" json:"created_at"`
	UpdatedAt           time.Time               `yaml:"updated_at,omitempty" json:"updated_at,omitempty"`
	// UnknownYAML preserves unmodeled project.yaml keys across read-modify-write (never JSON).
	UnknownYAML map[string]yaml.Node `yaml:"-" json:"-"`
}

// EffectiveVisibility returns the project's visibility tier. An explicit
// project visibility wins, then the docs default, and everything else fails
// closed to private.
func (p Project) EffectiveVisibility() string {
	if strings.TrimSpace(p.Visibility) != "" {
		return NormalizeVisibility(p.Visibility)
	}
	if p.Docs != nil && strings.TrimSpace(p.Docs.DefaultVisibility) != "" {
		return p.Docs.EffectiveDefaultVisibility()
	}
	return VisibilityPrivate
}

// Compartment boundary values for projects.
const (
	BoundaryOSS      = "oss"
	BoundaryPersonal = "personal"
	BoundaryFamily   = "family"
	BoundaryWork     = "work"
)

// NormalizeBoundary normalizes a compartment boundary name, defaulting to "personal" when unset.
func NormalizeBoundary(raw string) string {
	b := strings.ToLower(strings.TrimSpace(raw))
	if b == "" {
		return BoundaryPersonal
	}
	return b
}

// EffectiveBoundary returns Boundary normalized, defaulting to "personal" when unset.
func (p Project) EffectiveBoundary() string {
	return NormalizeBoundary(p.Boundary)
}

// ProjectDocsConfig holds sidecar visibility and path settings for a project's
// synced docs and roadmap in <store>/<slug>/project.yaml.
type ProjectDocsConfig struct {
	DefaultVisibility string              `yaml:"default_visibility,omitempty" json:"default_visibility,omitempty"`
	Roadmap           string              `yaml:"roadmap,omitempty" json:"roadmap,omitempty"`
	Paths             []string            `yaml:"paths,omitempty" json:"paths,omitempty"`
	Rules             []DocVisibilityRule `yaml:"rules,omitempty" json:"rules,omitempty"`
}

// DocVisibilityRule assigns a visibility tier and optional audience tags to
// repo-relative doc or roadmap paths matching a glob or exact pattern.
type DocVisibilityRule struct {
	Pattern    string   `yaml:"pattern" json:"pattern"`
	Visibility string   `yaml:"visibility,omitempty" json:"visibility,omitempty"`
	Audience   []string `yaml:"audience,omitempty" json:"audience,omitempty"`
}

// EffectiveDefaultVisibility returns the normalized default visibility, failing closed to "private".
func (c *ProjectDocsConfig) EffectiveDefaultVisibility() string {
	if c == nil {
		return VisibilityPrivate
	}
	return NormalizeVisibility(c.DefaultVisibility)
}

// EffectiveVisibilityForPath resolves the visibility tier and audience tags for a
// repo-relative path, failing closed to "private" when omitted or unmatched.
func (c *ProjectDocsConfig) EffectiveVisibilityForPath(relPath string) (string, []string) {
	if c == nil {
		return VisibilityPrivate, nil
	}
	clean, ok := normalizeDocRelPath(relPath)
	if !ok {
		return VisibilityPrivate, nil
	}
	for _, r := range c.Rules {
		pat, ok := normalizeDocRelPath(r.Pattern)
		if !ok {
			continue
		}
		if pat == clean {
			return NormalizeVisibility(r.Visibility), slices.Clone(r.Audience)
		}
		if matched, err := path.Match(pat, clean); err == nil && matched {
			return NormalizeVisibility(r.Visibility), slices.Clone(r.Audience)
		}
	}
	return c.EffectiveDefaultVisibility(), nil
}

// normalizeDocRelPath cleans a repo-relative doc path or rule pattern. It rejects empty input
// and any leading "/", "./", or a backslash, so such inputs never match a rule.
func normalizeDocRelPath(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, `\`) {
		return "", false
	}
	clean := path.Clean(s)
	if clean == "." {
		return "", false
	}
	return clean, true
}

// ProjectSyncConfig holds opt-in external tracker sync settings for a project.
type ProjectSyncConfig struct {
	GitHub *GitHubSyncConfig `yaml:"github,omitempty" json:"github,omitempty"`
}

// GitHubSyncConfig configures opt-in GitHub Issues and Pull Requests sync.
type GitHubSyncConfig struct {
	Enabled      bool   `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Repo         string `yaml:"repo,omitempty" json:"repo,omitempty"`
	Issues       bool   `yaml:"issues,omitempty" json:"issues,omitempty"`
	PullRequests bool   `yaml:"pull_requests,omitempty" json:"pull_requests,omitempty"`
	// Releases opts the project into polling the repository's releases and tags as version
	// markers (release-and-tag-watch-events §4). Default false; older project.yaml lacks the key.
	Releases             bool   `yaml:"releases,omitempty" json:"releases,omitempty"`
	PollInterval         string `yaml:"poll_interval,omitempty" json:"poll_interval,omitempty"`
	RequireHumanApproval *bool  `yaml:"require_human_approval,omitempty" json:"require_human_approval,omitempty"`
}

// DefaultGitHubPollInterval is used when sync.github.poll_interval is empty.
const DefaultGitHubPollInterval = 60 * time.Second

var githubRepoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// NormalizeGitHubRepo returns a lowercase owner/repo for GitHub URLs and identifiers, or empty for unknown formats.
func NormalizeGitHubRepo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, prefix := range []string{
		"https://github.com/",
		"http://github.com/",
		"ssh://git@github.com/",
		"git@github.com:",
		"github.com/",
	} {
		if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
			s = s[len(prefix):]
			break
		}
	}
	s = strings.Trim(s, "/")
	if len(s) >= len(".git") && strings.EqualFold(s[len(s)-len(".git"):], ".git") {
		s = strings.TrimRight(s[:len(s)-len(".git")], "/")
	}
	if strings.Contains(s, "..") {
		return ""
	}
	s = strings.ToLower(s)
	if !githubRepoRe.MatchString(s) {
		return ""
	}
	return s
}

// GitHubSyncEnabled reports whether GitHub sync is opted in for the project.
func (p Project) GitHubSyncEnabled() bool {
	return p.Sync != nil && p.Sync.GitHub != nil && p.Sync.GitHub.Enabled
}

// EffectiveRepo returns the configured GitHub repo, falling back to the project repo.
func (c GitHubSyncConfig) EffectiveRepo(projectRepo string) string {
	if r := strings.TrimSpace(c.Repo); r != "" {
		return r
	}
	return strings.TrimSpace(projectRepo)
}

// EffectivePollInterval parses PollInterval (default 60s); it errors on invalid or non-positive values.
func (c GitHubSyncConfig) EffectivePollInterval() (time.Duration, error) {
	if strings.TrimSpace(c.PollInterval) == "" {
		return DefaultGitHubPollInterval, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(c.PollInterval))
	if err != nil {
		return 0, fmt.Errorf("invalid poll_interval %q: %w", c.PollInterval, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("poll_interval %q must be positive", c.PollInterval)
	}
	return d, nil
}

// EffectiveRequireHumanApproval defaults to true when omitted.
func (c GitHubSyncConfig) EffectiveRequireHumanApproval() bool {
	return c.RequireHumanApproval == nil || *c.RequireHumanApproval
}

// DefaultAutoBuildKinds is the default set of ticket kinds eligible for
// automatic Gate 3 build authorization when auto_build_kinds is omitted.
var DefaultAutoBuildKinds = []string{"bug"}

const (
	CloseOnPublishAsk    = "ask"
	CloseOnPublishAlways = "always"
	CloseOnPublishNever  = "never"
)

// PolicyConfig holds declarative hub-level or per-project policy settings
// in config.yaml or <store>/<slug>/project.yaml.
type PolicyConfig struct {
	FilingRules                      []FilingRule            `yaml:"filing_rules,omitempty" json:"filing_rules,omitempty"`
	Rules                            []PolicyRule            `yaml:"rules,omitempty" json:"rules,omitempty"`
	TrustedAuthors                   []string                `yaml:"trusted_authors,omitempty" json:"trusted_authors,omitempty"`
	AutoBuildKinds                   []string                `yaml:"auto_build_kinds,omitempty" json:"auto_build_kinds,omitempty"`
	RequireHumanApproval             *bool                   `yaml:"require_human_approval,omitempty" json:"require_human_approval,omitempty"`
	CloseOnPublish                   string                  `yaml:"close_on_publish,omitempty" json:"close_on_publish,omitempty"`
	AutoPostNonApprovingCommentsOrgs []string                `yaml:"auto_post_non_approving_comments_orgs,omitempty" json:"auto_post_non_approving_comments_orgs,omitempty"`
	ExternalDefaults                 *ExternalActionDefaults `yaml:"external_defaults,omitempty" json:"external_defaults,omitempty"`
}

// ExternalActionDefaults sets the default action for untrusted external
// contributions. Empty fields take the built-in default.
type ExternalActionDefaults struct {
	Consider string `yaml:"consider,omitempty" json:"consider,omitempty"`
	Repair   string `yaml:"repair,omitempty" json:"repair,omitempty"`
	Design   string `yaml:"design,omitempty" json:"design,omitempty"`
}

// External action default values (the first value of each key is the default).
const (
	ConsiderAllow  = "allow"
	ConsiderHold   = "hold"
	RepairVerified = "verified"
	RepairLabel    = "label"
	RepairAsk      = "ask"
	DesignAsk      = "ask"
	DesignAllow    = "allow"
)

// DefectVerification is the hub-recorded attestation that an external defect
// was reproduced. It lives in <ticket-dir>/defect-verification.md.
type DefectVerification struct {
	ExpectedBehavior string    `yaml:"expected_behavior" json:"expected_behavior"`
	Reproduction     string    `yaml:"reproduction" json:"reproduction"`
	VerifiedBy       string    `yaml:"verified_by" json:"verified_by"`
	VerifiedAt       time.Time `yaml:"verified_at" json:"verified_at"`
}

// FilingRule controls N x N cross-project ticket filing between a source
// principal/project and a target project.
type FilingRule struct {
	From       string   `yaml:"from,omitempty" json:"from,omitempty"`
	To         string   `yaml:"to,omitempty" json:"to,omitempty"`
	Kinds      []string `yaml:"kinds,omitempty" json:"kinds,omitempty"`
	Provenance []string `yaml:"provenance,omitempty" json:"provenance,omitempty"`
	Trust      []string `yaml:"trust,omitempty" json:"trust,omitempty"`
	Effect     string   `yaml:"effect" json:"effect"`
	Reason     string   `yaml:"reason,omitempty" json:"reason,omitempty"`
}

// PolicyRule is a declarative rule over (Principal, Action, Resource).
type PolicyRule struct {
	ID           string   `yaml:"id,omitempty" json:"id,omitempty"`
	Principals   []string `yaml:"principals,omitempty" json:"principals,omitempty"`
	Actions      []string `yaml:"actions,omitempty" json:"actions,omitempty"`
	Projects     []string `yaml:"projects,omitempty" json:"projects,omitempty"`
	Boundaries   []string `yaml:"boundaries,omitempty" json:"boundaries,omitempty"`
	Visibilities []string `yaml:"visibilities,omitempty" json:"visibilities,omitempty"`
	AudienceTags []string `yaml:"audience_tags,omitempty" json:"audience_tags,omitempty"`
	Kinds        []string `yaml:"kinds,omitempty" json:"kinds,omitempty"`
	Provenances  []string `yaml:"provenances,omitempty" json:"provenances,omitempty"`
	Trusts       []string `yaml:"trusts,omitempty" json:"trusts,omitempty"`
	Authors      []string `yaml:"authors,omitempty" json:"authors,omitempty"`
	Effect       string   `yaml:"effect" json:"effect"`
	Reason       string   `yaml:"reason,omitempty" json:"reason,omitempty"`
}

// EffectiveAutoBuildKinds returns the normalized auto_build_kinds list,
// defaulting to ["bug"] when AutoBuildKinds is nil.
func (p PolicyConfig) EffectiveAutoBuildKinds() []string {
	if p.AutoBuildKinds == nil {
		return slices.Clone(DefaultAutoBuildKinds)
	}
	out := make([]string, 0, len(p.AutoBuildKinds))
	for _, k := range p.AutoBuildKinds {
		k = strings.ToLower(strings.TrimSpace(k))
		if k != "" && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// EffectiveRequireHumanApproval defaults to true when omitted.
func (p PolicyConfig) EffectiveRequireHumanApproval() bool {
	return p.RequireHumanApproval == nil || *p.RequireHumanApproval
}

// EffectiveCloseOnPublish returns "ask" (default), "always", or "never".
func (p PolicyConfig) EffectiveCloseOnPublish() string {
	switch strings.ToLower(strings.TrimSpace(p.CloseOnPublish)) {
	case CloseOnPublishAlways:
		return CloseOnPublishAlways
	case CloseOnPublishNever:
		return CloseOnPublishNever
	default:
		return CloseOnPublishAsk
	}
}

// EffectivePrefix returns IDPrefix if set, otherwise ProjectPrefix(Slug).
func (p Project) EffectivePrefix() string {
	if p.IDPrefix != "" {
		return strings.ToUpper(strings.TrimSpace(p.IDPrefix))
	}
	return ProjectPrefix(p.Slug)
}

// EffectiveDisplayName returns DisplayName if set, otherwise Slug.
func (p Project) EffectiveDisplayName() string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Slug
}

// EffectiveType returns Type normalized, defaulting to BoardTypeManaged.
func (p Project) EffectiveType() string {
	return NormalizeBoardType(p.Type)
}

// BoardType returns the resolved BoardType definition for p.
func (p Project) BoardType() BoardType {
	if bt, ok := LookupBoardType(p.EffectiveType()); ok {
		return bt
	}
	return builtinBoardTypes[BoardTypeManaged]
}

// ExternalSummary holds high-level counts for the quiet Concourse external-feedback badge.
type ExternalSummary struct {
	SourceCount int `json:"source_count"`
	OpenCount   int `json:"open_count"`
	TotalCount  int `json:"total_count"`
}

// InboxProjectMeta returns metadata for the built-in inbox holding queue.
func InboxProjectMeta() Project {
	return Project{
		Slug:        InboxProject,
		DisplayName: "Inbox",
		Description: "Holding queue for untargeted tickets awaiting triage or project adoption",
		IDPrefix:    "INBOX",
		BuiltIn:     true,
	}
}

// ProjectSummary combines canonical project metadata with live ticket counts.
type ProjectSummary struct {
	Project
	OpenCount  int `json:"open_count"`
	TotalCount int `json:"total_count"`
}

// KindRoadmap is the reserved ticket kind for lazily materialized roadmap entries.
const KindRoadmap = "roadmap"

// DefaultKinds are allowed when a project does not configure custom kinds.
var DefaultKinds = []string{"bug", "feature", "idea", "question", "task", "discussion", "pr"}

// ValidStatuses is the fixed v1 lifecycle status set.
var ValidStatuses = []string{
	"open",
	"triaged",
	"in_progress",
	"needs_info",
	"paused",
	"resolved",
	"closed",
	"wontfix",
}

// ValidPriorities is the fixed v1 priority set (receiving project's queue rate).
var ValidPriorities = []string{"low", "normal", "high", "urgent"}

// ValidSeverities is the optional impact severity set.
var ValidSeverities = []string{"papercut", "minor", "major", "blocker"}

// PR direction constants classifying why Flapboard tracks a PR.
const (
	PRDirectionIncoming        = "incoming"
	PRDirectionOutgoing        = "outgoing"
	PRDirectionReviewRequested = "review_requested"
)

// ExternalRef links a ticket to an external issue tracker (GitHub, Forgejo, Jira).
type ExternalRef struct {
	Adapter   string `yaml:"adapter,omitempty" json:"adapter,omitempty"`
	Kind      string `yaml:"kind,omitempty" json:"kind,omitempty"` // "issue" or "pr"
	Key       string `yaml:"key,omitempty" json:"key,omitempty"`
	URL       string `yaml:"url,omitempty" json:"url,omitempty"`
	ETag      string `yaml:"etag,omitempty" json:"etag,omitempty"`
	State     string `yaml:"state,omitempty" json:"state,omitempty"` // "open", "closed", or "merged"
	SyncedAt  string `yaml:"synced_at,omitempty" json:"synced_at,omitempty"`
	HeadSHA   string `yaml:"head_sha,omitempty" json:"head_sha,omitempty"`
	CISHA     string `yaml:"ci_sha,omitempty" json:"ci_sha,omitempty"`
	Direction string `yaml:"direction,omitempty" json:"direction,omitempty"`
}

// DisplayID returns the human-readable "<ID>-<slug>" form (or ID if slug is empty).
func (t Ticket) DisplayID() string {
	if t.Slug == "" {
		return t.ID
	}
	return t.ID + "-" + t.Slug
}

// Comment is a threaded reply stored under comments/<timestamp>-<id>-<ulid>.md.
type Comment struct {
	ID         string     `yaml:"id" json:"id"`
	TicketID   string     `yaml:"ticket_id" json:"ticket_id"`
	ParentID   string     `yaml:"parent_id,omitempty" json:"parent_id,omitempty"`
	Author     string     `yaml:"author" json:"author"`
	To         []string   `yaml:"to,omitempty" json:"to,omitempty"`
	Body       string     `yaml:"-" json:"body"`
	Resolved   bool       `yaml:"resolved,omitempty" json:"resolved,omitempty"`
	ResolvedBy string     `yaml:"resolved_by,omitempty" json:"resolved_by,omitempty"`
	ResolvedAt *time.Time `yaml:"resolved_at,omitempty" json:"resolved_at,omitempty"`
	CreatedAt  time.Time  `yaml:"created_at" json:"created_at"`

	// Visibility is "internal" (default when empty) or "public".
	Visibility string `yaml:"visibility,omitempty" json:"visibility,omitempty"`
	// ExternalState is "", "pending_approval", "published", "rejected", or "failed".
	ExternalState  string            `yaml:"external_state,omitempty" json:"external_state,omitempty"`
	ExternalID     string            `yaml:"external_id,omitempty" json:"external_id,omitempty"`
	ExternalURL    string            `yaml:"external_url,omitempty" json:"external_url,omitempty"`
	ApprovedBy     string            `yaml:"approved_by,omitempty" json:"approved_by,omitempty"`
	Provenance     string            `yaml:"provenance,omitempty" json:"provenance,omitempty"`
	Trust          string            `yaml:"trust,omitempty" json:"trust,omitempty"`
	Sensitivity    string            `yaml:"sensitivity,omitempty" json:"sensitivity,omitempty"`
	SourceRef      string            `yaml:"source_ref,omitempty" json:"source_ref,omitempty"`
	LifecycleState string            `yaml:"lifecycle_state,omitempty" json:"lifecycle_state,omitempty"`
	EditHistory    []CommentRevision `yaml:"edit_history,omitempty" json:"edit_history,omitempty"`
	CloseIssue     bool              `yaml:"close_issue,omitempty" json:"close_issue,omitempty"`
	// SeenThrough is the read time a revision-bound reply recorded when the ticket changed since
	// the read (see docs/design/revision-bound-attention-ack.md §3.2). Zero otherwise.
	SeenThrough time.Time `yaml:"seen_through,omitempty" json:"seen_through,omitempty"`
	// Revision is the revision token a revision-bound reply was sent with, as the hub formats it.
	// Only an idempotent retry reads it.
	Revision string `yaml:"revision,omitempty" json:"revision,omitempty"`
	// Response is the request response record (responses/<ULID>.yaml); never written into the comment file.
	Response *RequestResponse `json:"response,omitempty" yaml:"-"`
	// UnknownYAML holds comment frontmatter keys this binary does not model, verbatim, so ordinary
	// rewrites never drop them. Never serialized to JSON.
	UnknownYAML map[string]yaml.Node `yaml:"-" json:"-"`
}

// CommentRevision records a prior body revision when a comment is edited in place.
type CommentRevision struct {
	Body     string    `yaml:"body" json:"body"`
	EditedBy string    `yaml:"edited_by" json:"edited_by"`
	EditedAt time.Time `yaml:"edited_at" json:"edited_at"`
}

// Comment and doc/roadmap visibility values.
const (
	VisibilityInternal = "internal"
	VisibilityPublic   = "public"
	VisibilityPeers    = "peers"
	VisibilityPrivate  = "private"
)

// NormalizeVisibility normalizes a visibility tier, failing closed to "private"
// when empty or unrecognized.
func NormalizeVisibility(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case VisibilityPublic:
		return VisibilityPublic
	case VisibilityPeers:
		return VisibilityPeers
	case VisibilityPrivate:
		return VisibilityPrivate
	default:
		return VisibilityPrivate
	}
}

// Comment external state values.
const (
	ExternalStatePendingApproval = "pending_approval"
	ExternalStatePublished       = "published"
	ExternalStateRejected        = "rejected"
	ExternalStateFailed          = "failed"
)

// EffectiveVisibility returns "internal" when Visibility is empty.
func (c Comment) EffectiveVisibility() string {
	if c.Visibility == "" {
		return VisibilityInternal
	}
	return c.Visibility
}

// Provenance trust tiers.
const (
	TrustTrusted   = "trusted"
	TrustPeer      = "peer"
	TrustUntrusted = "untrusted"
)

// Data sensitivity levels.
const (
	SensitivityPublic   = "public"
	SensitivityInternal = "internal"
	SensitivityPrivate  = "private"
)

// LifecycleQuarantined is the Gate 1 quarantine state before human admission.
const LifecycleQuarantined = "quarantined"

// LifecycleAdmitted is the Gate 1 admitted state (human-admitted or auto-admitted via policy).
const LifecycleAdmitted = "admitted"

// DefaultTrustForProvenance returns the default trust tier for a provenance identifier.
func DefaultTrustForProvenance(provenance string) string {
	p := strings.ToLower(strings.TrimSpace(provenance))
	switch {
	case p == "":
		return ""
	case p == "human" || strings.HasPrefix(p, "human:"):
		return TrustTrusted
	case strings.HasPrefix(p, "local:") || strings.HasPrefix(p, "project:"):
		return TrustPeer
	case p == "github" || strings.HasPrefix(p, "github:") || p == "email" || strings.HasPrefix(p, "email:"):
		return TrustUntrusted
	default:
		return ""
	}
}

// EffectiveTrust returns the ticket's trust tier, falling back to provenance/reporter defaults.
func (t Ticket) EffectiveTrust() string {
	if t.Trust != "" {
		return t.Trust
	}
	if d := DefaultTrustForProvenance(t.Provenance); d != "" {
		return d
	}
	if t.IsGitHub() {
		return TrustUntrusted
	}
	rep := strings.ToLower(strings.TrimSpace(t.Reporter))
	if rep == "human" || strings.HasPrefix(rep, "human:") {
		return TrustTrusted
	}
	if CanonicalProject(t.Reporter) != "" {
		return TrustPeer
	}
	return ""
}

// EffectiveSensitivity returns the ticket's sensitivity level, defaulting to public for GitHub
// tickets and internal otherwise.
func (t Ticket) EffectiveSensitivity() string {
	if t.Sensitivity != "" {
		return t.Sensitivity
	}
	if t.IsGitHub() {
		return SensitivityPublic
	}
	return SensitivityInternal
}

// IsQuarantined reports whether the ticket is held in Gate 1 quarantine.
func (t Ticket) IsQuarantined() bool {
	return t.LifecycleState == LifecycleQuarantined
}

// EffectiveTrust returns the comment's trust tier, falling back to provenance/author defaults.
func (c Comment) EffectiveTrust() string {
	if c.Trust != "" {
		return c.Trust
	}
	if d := DefaultTrustForProvenance(c.Provenance); d != "" {
		return d
	}
	auth := strings.ToLower(strings.TrimSpace(c.Author))
	if strings.HasPrefix(auth, "github:") {
		return TrustUntrusted
	}
	if auth == "human" || strings.HasPrefix(auth, "human:") {
		return TrustTrusted
	}
	if CanonicalProject(c.Author) != "" {
		return TrustPeer
	}
	return ""
}

// EffectiveSensitivity returns the comment's sensitivity level, defaulting to public when
// Visibility is public and internal otherwise.
func (c Comment) EffectiveSensitivity() string {
	if c.Sensitivity != "" {
		return c.Sensitivity
	}
	if c.EffectiveVisibility() == VisibilityPublic {
		return SensitivityPublic
	}
	return SensitivityInternal
}

// IsQuarantined reports whether the comment is held in Gate 1 quarantine.
func (c Comment) IsQuarantined() bool {
	return c.LifecycleState == LifecycleQuarantined
}

// IsGitHub reports whether the ticket is backed by a GitHub issue or PR.
func (t Ticket) IsGitHub() bool {
	return t.ExternalRef != nil && t.ExternalRef.Adapter == "github"
}

// ExternalState returns the normalized external tracker state ("open", "closed",
// or "merged") when known, or "" otherwise.
func (t Ticket) ExternalState() string {
	if t.ExternalRef == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(t.ExternalRef.State))
}

// ExternalBadge returns a short label such as "GITHUB #42" or "GITHUB PR #43" for externally
// sourced tickets, or "" for local tickets.
func (t Ticket) ExternalBadge() string {
	if t.ExternalRef == nil || t.ExternalRef.Adapter == "" {
		return ""
	}
	label := strings.ToUpper(t.ExternalRef.Adapter)
	if t.ExternalRef.Kind == "pr" {
		label += " PR"
	}
	if i := strings.LastIndex(t.ExternalRef.Key, "#"); i >= 0 {
		label += " #" + t.ExternalRef.Key[i+1:]
	}
	return label
}

// CommentNode represents a comment in an arbitrary-depth branching discussion tree.
type CommentNode struct {
	Comment  Comment
	Children []*CommentNode
	Depth    int
}

// SurveyStatus summarizes per-target responses on a targeted feedback survey ticket.
type SurveyStatus struct {
	Responded []string `json:"responded"`
	Acked     []string `json:"acked"`
	Pending   []string `json:"pending"`
	Skipped   []string `json:"skipped,omitempty"`
}

func effectiveSurveyPingAt(t Ticket, target string) time.Time {
	pingAt := t.CreatedAt
	if t.SurveyPingedAt != nil && t.SurveyPingedAt.After(pingAt) {
		pingAt = *t.SurveyPingedAt
	}
	if tp, ok := t.TargetPingedAt[target]; ok && tp.After(pingAt) {
		pingAt = tp
	}
	return pingAt
}

// ComputeSurveyStatus computes the Responded / Acked / Pending / Skipped breakdown for a ticket with Targets.
// Returns nil if t has no Targets.
func ComputeSurveyStatus(t Ticket, comments []Comment) *SurveyStatus {
	if len(t.Targets) == 0 {
		return nil
	}
	respondedSet := make(map[string]bool)
	for _, c := range comments {
		if cp := CanonicalProject(c.Author); cp != "" {
			respondedSet[cp] = true
		}
	}
	excludedSet := make(map[string]bool, len(t.ExcludedTargets))
	for _, ex := range t.ExcludedTargets {
		if norm := strings.ToLower(strings.TrimSpace(ex)); norm != "" {
			excludedSet[norm] = true
		}
	}
	out := &SurveyStatus{
		Responded: []string{},
		Acked:     []string{},
		Pending:   []string{},
	}
	for _, target := range t.Targets {
		p := strings.ToLower(strings.TrimSpace(target))
		if p == "" {
			continue
		}
		if excludedSet[p] {
			out.Skipped = append(out.Skipped, p)
			continue
		}
		if respondedSet[p] {
			out.Responded = append(out.Responded, p)
			continue
		}
		acked := false
		pingAt := effectiveSurveyPingAt(t, p)
		if rawAck, ok := t.AckedBy[p]; ok && rawAck != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, rawAck); err == nil && !parsed.Before(pingAt) {
				acked = true
			}
		}
		if acked {
			out.Acked = append(out.Acked, p)
		} else {
			out.Pending = append(out.Pending, p)
		}
	}
	return out
}

// DependencyRef summarizes a linked blocker or dependent ticket with its live status.
type DependencyRef struct {
	ID        string `json:"id"`
	DisplayID string `json:"display_id"`
	Project   string `json:"project"`
	Status    string `json:"status"`
	Title     string `json:"title"`
}

// TicketDetail bundles a ticket with its chronological comments.
type TicketDetail struct {
	Ticket
	DisplayID     string          `json:"display_id"`
	Revision      string          `json:"revision,omitempty"`
	Comments      []Comment       `json:"comments"`
	SurveyStatus  *SurveyStatus   `json:"survey_status,omitempty"`
	DependsOnRefs []DependencyRef `json:"depends_on_refs,omitempty"`
	BlocksRefs    []DependencyRef `json:"blocks_refs,omitempty"`
}

// SearchResult is a ranked FTS5 match returned by search.
type SearchResult struct {
	Ticket
	DisplayID string  `json:"display_id"`
	Snippet   string  `json:"snippet"`
	Rank      float64 `json:"rank"`
}

// Event is an immutable entry in the append-only SQLite event log and SSE stream.
type Event struct {
	Seq            int64          `json:"seq"`
	Epoch          string         `json:"epoch"`
	Type           string         `json:"type"`
	Project        string         `json:"project"`
	TicketID       string         `json:"ticket_id"`
	DisplayID      string         `json:"display_id,omitempty"`
	Status         string         `json:"status,omitempty"`
	Kind           string         `json:"kind,omitempty"`
	Actor          string         `json:"actor"`
	Watchers       []string       `json:"watchers,omitempty"`
	Topics         []string       `json:"topics,omitempty"`
	Targets        []string       `json:"targets,omitempty"`
	Timestamp      time.Time      `json:"timestamp"`
	Payload        map[string]any `json:"payload,omitempty"`
	Provenance     string         `json:"provenance,omitempty"`
	Trust          string         `json:"trust,omitempty"`
	Sensitivity    string         `json:"sensitivity,omitempty"`
	SourceRef      string         `json:"source_ref,omitempty"`
	LifecycleState string         `json:"lifecycle_state,omitempty"`
}

// Cursor returns the resumable "<epoch>:<seq>" cursor string.
func (e Event) Cursor() string {
	return fmt.Sprintf("%s:%d", e.Epoch, e.Seq)
}

var (
	projectSlugRe = regexp.MustCompile(`^[0-9]*[a-z][a-z0-9]*(?:-[0-9]*[a-z][a-z0-9]*)*$`)
	ticketIDRe    = regexp.MustCompile(`^([0-9]*[A-Za-z][A-Za-z0-9]*(?:-[0-9]*[A-Za-z][A-Za-z0-9]*)*)-([0-9]+)(?:-.*)?$`)
	nonAlnumRe    = regexp.MustCompile(`[^a-z0-9]+`)
)

// ValidateProjectSlug checks that project is a lowercase slug (e.g. "tillr", "yolo-jail", "3d-printing").
func ValidateProjectSlug(project string) error {
	if !projectSlugRe.MatchString(project) {
		return fmt.Errorf("invalid project slug %q: must be lowercase alphanumeric segments containing at least one letter", project)
	}
	return nil
}

// ProjectPrefix returns the uppercase canonical ID prefix for a project slug.
func ProjectPrefix(project string) string {
	return strings.ToUpper(strings.TrimSpace(project))
}

// FormatTicketID builds a canonical sequential ID like "TILLR-14".
func FormatTicketID(project string, seq int) string {
	return FormatTicketIDWithPrefix(ProjectPrefix(project), seq)
}

// FormatTicketIDWithPrefix builds a canonical sequential ID using an explicit prefix.
func FormatTicketIDWithPrefix(prefix string, seq int) string {
	return fmt.Sprintf("%s-%d", strings.ToUpper(strings.TrimSpace(prefix)), seq)
}

// ValidateIDPrefix checks that an explicit project ID prefix matches the ticket ID prefix grammar.
func ValidateIDPrefix(prefix string) error {
	p := strings.ToUpper(strings.TrimSpace(prefix))
	if !projectSlugRe.MatchString(strings.ToLower(p)) {
		return fmt.Errorf("invalid id_prefix %q: must be alphanumeric segments containing at least one letter", prefix)
	}
	return nil
}

// ParseTicketID accepts either a canonical ID ("TILLR-14", case-insensitive) or
// a slugged display ID ("TILLR-14-sse-reconnect-drops") and returns the canonical
// uppercase ID, project prefix, and sequence number.
func ParseTicketID(raw string) (canonical string, prefix string, num int, err error) {
	trimmed := strings.TrimSpace(raw)
	m := ticketIDRe.FindStringSubmatch(trimmed)
	if m == nil {
		return "", "", 0, fmt.Errorf("invalid ticket ID %q", raw)
	}
	n, err := strconv.Atoi(m[2])
	if err != nil || n <= 0 {
		return "", "", 0, fmt.Errorf("invalid ticket sequence in %q", raw)
	}
	prefix = strings.ToUpper(m[1])
	return fmt.Sprintf("%s-%d", prefix, n), prefix, n, nil
}

// SlugifyExplicit turns a caller-supplied explicit --slug into a clean lowercase
// kebab-case slug with a generous cap (up to 10 words / 64 chars) and trims
// trailing stopwords if truncation occurs so phrases don't dangle mid-clause.
func SlugifyExplicit(raw string) string {
	return slugifyWithLimits(raw, 10, 64)
}

var slugTrailingStopwords = map[string]bool{
	"a": true, "an": true, "and": true, "for": true, "from": true,
	"in": true, "of": true, "on": true, "or": true, "the": true,
	"to": true, "with": true,
}

func slugifyWithLimits(title string, maxWords, maxChars int) string {
	s := strings.ToLower(strings.TrimSpace(title))
	s = nonAlnumRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "ticket"
	}
	parts := strings.Split(s, "-")
	var kept []string
	totalLen := 0
	truncated := false
	for _, p := range parts {
		if p == "" {
			continue
		}
		if len(kept) >= maxWords {
			truncated = true
			break
		}
		addLen := len(p)
		if len(kept) > 0 {
			addLen++ // hyphen
		}
		if totalLen+addLen > maxChars {
			if len(kept) == 0 {
				kept = append(kept, p[:maxChars])
			}
			truncated = true
			break
		}
		kept = append(kept, p)
		totalLen += addLen
	}
	if truncated {
		for len(kept) > 1 && slugTrailingStopwords[kept[len(kept)-1]] {
			kept = kept[:len(kept)-1]
		}
	}
	out := strings.TrimRight(strings.Join(kept, "-"), "-")
	if out == "" {
		return "ticket"
	}
	return out
}

// Slugify derives a compact kebab-case slug from a ticket title (max ~5 words / 36 chars).
func Slugify(title string) string {
	return slugifyWithLimits(title, maxSlugWords, maxSlugChars)
}

// SlugifyForProject generates a clean slug from title while stripping a redundant
// leading "<project>-" prefix (e.g. "yolo-jail: generic http proxy" -> "generic-http-proxy").
func SlugifyForProject(title, project string) string {
	s := strings.ToLower(strings.TrimSpace(title))
	s = nonAlnumRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	proj := strings.ToLower(strings.TrimSpace(project))
	if proj != "" && proj != InboxProject {
		if trimmed, ok := strings.CutPrefix(s, proj+"-"); ok && strings.Trim(trimmed, "-") != "" {
			s = trimmed
		}
	}
	return Slugify(s)
}

// IsValidStatus reports whether s is a valid v1 managed ticket status.
func IsValidStatus(s string) bool {
	return slices.Contains(ValidStatuses, s)
}

// AllKnownStatuses returns the union of all statuses across every registered board type.
func AllKnownStatuses() []string {
	seen := make(map[string]bool)
	var out []string
	for _, bt := range builtinBoardTypes {
		for _, s := range bt.Statuses {
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	return out
}

// IsKnownStatus reports whether s is a valid status on any registered board type.
func IsKnownStatus(s string) bool {
	return slices.Contains(AllKnownStatuses(), s)
}

// IsTerminalStatus reports whether s is a terminal status on any registered board type.
func IsTerminalStatus(s string) bool {
	for _, bt := range builtinBoardTypes {
		if slices.Contains(bt.TerminalStatuses, s) {
			return true
		}
	}
	return false
}

// IsValidPriority reports whether p is a valid v1 ticket priority.
func IsValidPriority(p string) bool {
	return slices.Contains(ValidPriorities, p)
}

// IsValidSeverity reports whether s is empty or a valid ticket severity.
func IsValidSeverity(s string) bool {
	return s == "" || slices.Contains(ValidSeverities, s)
}

var commentSeqRe = regexp.MustCompile(`^[cC]([1-9][0-9]*)$`)

// ParseCommentSeq parses a sequential per-ticket comment ID like "c1" or "C12".
func ParseCommentSeq(id string) (int, bool) {
	m := commentSeqRe.FindStringSubmatch(strings.TrimSpace(id))
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// NormalizeCommentID normalizes "C1" -> "c1" while preserving legacy ULIDs as-is.
func NormalizeCommentID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if n, ok := ParseCommentSeq(trimmed); ok {
		return fmt.Sprintf("c%d", n)
	}
	return trimmed
}

// SearchText returns a concatenated, deterministic string of all searchable project metadata.
func (p Project) SearchText() string {
	parts := []string{p.Slug, p.DisplayName, p.Description, p.IDPrefix, p.Repo}
	parts = append(parts, p.Keywords...)
	if len(p.Metadata) > 0 {
		keys := make([]string, 0, len(p.Metadata))
		for k := range p.Metadata {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			parts = append(parts, k, p.Metadata[k])
		}
	}
	var nonEmpty []string
	for _, s := range parts {
		if s = strings.TrimSpace(s); s != "" {
			nonEmpty = append(nonEmpty, s)
		}
	}
	return strings.Join(nonEmpty, " ")
}

// BuildCommentTree constructs an arbitrary-depth forest of comments ordered chronologically.
// Any comment referencing an unknown parent_id is gracefully attached at the root level.
func BuildCommentTree(comments []Comment) []*CommentNode {
	if len(comments) == 0 {
		return nil
	}
	sorted := make([]Comment, len(comments))
	copy(sorted, comments)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].CreatedAt.Equal(sorted[j].CreatedAt) {
			return sorted[i].CreatedAt.Before(sorted[j].CreatedAt)
		}
		si, oki := ParseCommentSeq(sorted[i].ID)
		sj, okj := ParseCommentSeq(sorted[j].ID)
		if oki && okj {
			return si < sj
		}
		return sorted[i].ID < sorted[j].ID
	})

	nodes := make(map[string]*CommentNode, len(sorted))
	ordered := make([]*CommentNode, 0, len(sorted))
	for _, c := range sorted {
		n := &CommentNode{Comment: c}
		nodes[NormalizeCommentID(c.ID)] = n
		ordered = append(ordered, n)
	}

	// Resolve each comment's effective parent (case-normalized, known, not itself). Walking up
	// from every comment and cutting the edge that closes a loop guarantees the forest is acyclic,
	// so a malformed ParentID cycle cannot drop comments or recurse without bound.
	effParent := make(map[string]string, len(ordered))
	for _, n := range ordered {
		id := NormalizeCommentID(n.Comment.ID)
		pid := NormalizeCommentID(n.Comment.ParentID)
		if pid == "" || pid == id {
			continue
		}
		if _, ok := nodes[pid]; ok {
			effParent[id] = pid
		}
	}
	for _, n := range ordered {
		start := NormalizeCommentID(n.Comment.ID)
		seen := map[string]bool{}
		for cur := start; ; {
			if seen[cur] {
				break
			}
			seen[cur] = true
			next, ok := effParent[cur]
			if !ok {
				break
			}
			if next == start {
				delete(effParent, cur)
				break
			}
			cur = next
		}
	}

	var roots []*CommentNode
	for _, n := range ordered {
		if pid, ok := effParent[NormalizeCommentID(n.Comment.ID)]; ok {
			nodes[pid].Children = append(nodes[pid].Children, n)
			continue
		}
		roots = append(roots, n)
	}

	var assignDepth func(list []*CommentNode, depth int)
	assignDepth = func(list []*CommentNode, depth int) {
		for _, n := range list {
			n.Depth = depth
			assignDepth(n.Children, depth+1)
		}
	}
	assignDepth(roots, 0)
	return roots
}

// CommentRootID walks ParentID links from commentID up to its top-level root comment ID.
func CommentRootID(comments []Comment, commentID string) string {
	norm := NormalizeCommentID(commentID)
	parentOf := make(map[string]string, len(comments))
	for _, c := range comments {
		parentOf[c.ID] = c.ParentID
	}
	cur := norm
	seen := map[string]bool{cur: true}
	for {
		pid, ok := parentOf[cur]
		if !ok || pid == "" || seen[pid] {
			return cur
		}
		seen[pid] = true
		cur = pid
	}
}

// FilterCommentSubtree returns the target comment and all of its descendants in chronological order.
func FilterCommentSubtree(comments []Comment, rootID string) ([]Comment, bool) {
	norm := NormalizeCommentID(rootID)
	byID := make(map[string]Comment, len(comments))
	children := make(map[string][]string)
	for _, c := range comments {
		byID[c.ID] = c
		if c.ParentID != "" {
			children[c.ParentID] = append(children[c.ParentID], c.ID)
		}
	}
	if _, ok := byID[norm]; !ok {
		return nil, false
	}
	keep := map[string]bool{norm: true}
	queue := []string{norm}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, ch := range children[cur] {
			if !keep[ch] {
				keep[ch] = true
				queue = append(queue, ch)
			}
		}
	}
	var out []Comment
	for _, c := range comments {
		if keep[c.ID] {
			out = append(out, c)
		}
	}
	return out, true
}

// AttentionItem represents a single ticket needing attention from a specific project.
type AttentionItem struct {
	ForProject      string                 `json:"for_project"`
	Reason          string                 `json:"reason"` // incoming_open | targeted_comment | needs_info_waiting | unanswered_reply
	TicketID        string                 `json:"ticket_id"`
	DisplayID       string                 `json:"display_id"`
	Project         string                 `json:"project"`
	Status          string                 `json:"status"`
	Kind            string                 `json:"kind"`
	Priority        string                 `json:"priority"`
	Severity        string                 `json:"severity,omitempty"`
	Title           string                 `json:"title"`
	LatestCommentID string                 `json:"latest_comment_id,omitempty"`
	LatestActor     string                 `json:"latest_actor,omitempty"`
	LatestSeq       int64                  `json:"latest_seq,omitempty"`
	WaitingSince    time.Time              `json:"waiting_since"`
	UpdatedAt       time.Time              `json:"updated_at"`
	Provenance      string                 `json:"provenance,omitempty"`
	Trust           string                 `json:"trust,omitempty"`
	Sensitivity     string                 `json:"sensitivity,omitempty"`
	SourceRef       string                 `json:"source_ref,omitempty"`
	LifecycleState  string                 `json:"lifecycle_state,omitempty"`
	Revision        string                 `json:"revision,omitempty"`
	Deferral        *AttentionDeferralInfo `json:"deferral,omitempty"`
}

// CanonicalProject extracts the lowercase project slug from a project-scoped actor
// (e.g. "project:forms-auto-qa/agent" or "project:forms-auto-qa" -> "forms-auto-qa").
// Returns "" for non-project actors (e.g. "human:matt").
func CanonicalProject(actor string) string {
	s := strings.TrimSpace(actor)
	if len(s) <= len("project:") || !strings.EqualFold(s[:len("project:")], "project:") {
		return ""
	}
	rest := s[len("project:"):]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		rest = rest[:slash]
	}
	slug := strings.ToLower(strings.TrimSpace(rest))
	if slug == "" {
		return ""
	}
	return slug
}

var mentionRe = regexp.MustCompile(`(?:^|[\s(\[,:;])@([a-zA-Z0-9][a-zA-Z0-9_-]{0,62})`)

// ExtractProjectMentions scans text for inline @<slug> mentions (skipping email addresses
// like user@example.com) and returns deduplicated lowercase slugs in order of appearance.
func ExtractProjectMentions(body string) []string {
	matches := mentionRe.FindAllStringSubmatch(body, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		slug := strings.ToLower(strings.TrimSpace(m[1]))
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		out = append(out, slug)
	}
	return out
}

var topicValidRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,79}$`)

// NormalizeTopic trims, lowercases, and strips a leading '#' from a topic name.
func NormalizeTopic(raw string) string {
	t := strings.ToLower(strings.TrimSpace(raw))
	t = strings.TrimPrefix(t, "#")
	t = strings.TrimSpace(t)
	return t
}

// ValidateTopic checks that a normalized topic name is safe and non-empty.
func ValidateTopic(raw string) (string, error) {
	t := NormalizeTopic(raw)
	if !topicValidRe.MatchString(t) {
		return "", fmt.Errorf("invalid topic %q: must start with alphanumeric and contain only a-z, 0-9, '.', '_', ':', '/', '-'", raw)
	}
	return t, nil
}

// NormalizeTopics validates, normalizes, and deduplicates a slice of topic names.
func NormalizeTopics(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		for _, part := range strings.Split(r, ",") {
			if strings.TrimSpace(part) == "" {
				continue
			}
			t, err := ValidateTopic(part)
			if err != nil {
				return nil, err
			}
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out, nil
}

// NormalizeEscapedNewlines unescapes literal `\n` (and `\r\n`) sequences into real
// newlines when text contains zero real newlines and has unescaped `\n` outside
// Markdown inline backtick code spans. This rescues CLI callers that pass
// double-quoted `--body "### Heading\nBody\n\n- item"` where the shell leaves
// `\n` literal, without altering genuine multi-line Markdown or code spans.
func NormalizeEscapedNewlines(s string) string {
	if s == "" || strings.Contains(s, "\n") || !strings.Contains(s, `\n`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	inBackticks := 0
	changed := false
	for i := 0; i < len(s); {
		if s[i] == '`' {
			j := i
			for j < len(s) && s[j] == '`' {
				j++
			}
			ticks := j - i
			if inBackticks == 0 {
				inBackticks = ticks
			} else if ticks == inBackticks {
				inBackticks = 0
			}
			b.WriteString(s[i:j])
			i = j
			continue
		}
		if inBackticks == 0 && s[i] == '\\' {
			// Preserve escaped backslashes (e.g. `\\n` stays `\\n`).
			if i+1 < len(s) && s[i+1] == '\\' {
				b.WriteString(`\\`)
				i += 2
				continue
			}
			if i+3 < len(s) && s[i+1] == 'r' && s[i+2] == '\\' && s[i+3] == 'n' {
				b.WriteByte('\n')
				changed = true
				i += 4
				continue
			}
			if i+1 < len(s) && s[i+1] == 'n' {
				b.WriteByte('\n')
				changed = true
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	if !changed {
		return s
	}
	return b.String()
}

// PolicyProposal status values.
const (
	PolicyProposalPending  = "pending"
	PolicyProposalApproved = "approved"
	PolicyProposalRejected = "rejected"
)

// PolicyProposal represents an agent-submitted request to update hub or project policy,
// queued in /outbox for human cookie approval.
type PolicyProposal struct {
	ID         string         `yaml:"id" json:"id"`
	Project    string         `yaml:"project,omitempty" json:"project,omitempty"`
	Title      string         `yaml:"title" json:"title"`
	Rationale  string         `yaml:"rationale,omitempty" json:"rationale,omitempty"`
	ProposedBy string         `yaml:"proposed_by" json:"proposed_by"`
	Status     string         `yaml:"status" json:"status"`
	Changes    map[string]any `yaml:"changes,omitempty" json:"changes,omitempty"`
	ReviewedBy string         `yaml:"reviewed_by,omitempty" json:"reviewed_by,omitempty"`
	ReviewedAt *time.Time     `yaml:"reviewed_at,omitempty" json:"reviewed_at,omitempty"`
	CreatedAt  time.Time      `yaml:"created_at" json:"created_at"`
	UpdatedAt  time.Time      `yaml:"updated_at" json:"updated_at"`
	// UnknownYAML preserves unmodeled top-level keys across read-modify-write (never JSON).
	UnknownYAML map[string]yaml.Node `yaml:"-" json:"-"`
}

// Bridge direction values (BridgeConfig.Direction).
const (
	BridgeDirectionPush          = "push"
	BridgeDirectionPull          = "pull"
	BridgeDirectionBidirectional = "bidirectional"
)

// Bridge trust mode values (BridgeConfig.TrustMode).
const (
	BridgeTrustSame  = "same_trust"
	BridgeTrustCross = "cross_trust"
)

// BridgeOutboxItem status values.
const (
	BridgeOutboxPending   = "pending"
	BridgeOutboxPublished = "published"
	BridgeOutboxFailed    = "failed"
	BridgeOutboxRejected  = "rejected"
)

// BridgeSyncPayload is the body of POST /v1/bridges/{name}/sync and the export of
// GET /v1/bridges/{name}/export. It carries allowlisted tickets and their comments.
type BridgeSyncPayload struct {
	Bridge  string                `yaml:"bridge" json:"bridge"`
	Tickets []BridgeTicketPayload `yaml:"tickets" json:"tickets"`
}

// BridgeTicketPayload is one ticket crossing a bounded bridge. RemoteID is the
// source hub's ticket ID; OriginTicketID is set on reply comments that target a
// ticket which originated on the receiving hub.
type BridgeTicketPayload struct {
	RemoteID       string                 `yaml:"remote_id" json:"remote_id"`
	OriginTicketID string                 `yaml:"origin_ticket_id,omitempty" json:"origin_ticket_id,omitempty"`
	Project        string                 `yaml:"project" json:"project"`
	Kind           string                 `yaml:"kind,omitempty" json:"kind,omitempty"`
	Title          string                 `yaml:"title" json:"title"`
	Body           string                 `yaml:"body,omitempty" json:"body,omitempty"`
	Status         string                 `yaml:"status,omitempty" json:"status,omitempty"`
	Priority       string                 `yaml:"priority,omitempty" json:"priority,omitempty"`
	Labels         []string               `yaml:"labels,omitempty" json:"labels,omitempty"`
	Topics         []string               `yaml:"topics,omitempty" json:"topics,omitempty"`
	Reporter       string                 `yaml:"reporter,omitempty" json:"reporter,omitempty"`
	Visibility     string                 `yaml:"visibility,omitempty" json:"visibility,omitempty"`
	AudienceTags   []string               `yaml:"audience_tags,omitempty" json:"audience_tags,omitempty"`
	SourceRef      string                 `yaml:"source_ref,omitempty" json:"source_ref,omitempty"`
	CreatedAt      time.Time              `yaml:"created_at" json:"created_at"`
	UpdatedAt      time.Time              `yaml:"updated_at" json:"updated_at"`
	Comments       []BridgeCommentPayload `yaml:"comments,omitempty" json:"comments,omitempty"`
}

// BridgeCommentPayload is one comment on a BridgeTicketPayload.
type BridgeCommentPayload struct {
	RemoteID   string    `yaml:"remote_id" json:"remote_id"`
	Author     string    `yaml:"author,omitempty" json:"author,omitempty"`
	Body       string    `yaml:"body" json:"body"`
	Visibility string    `yaml:"visibility,omitempty" json:"visibility,omitempty"`
	CreatedAt  time.Time `yaml:"created_at" json:"created_at"`
}

// BridgeApplyResult summarizes what ApplyBridgePayload did with a received payload.
type BridgeApplyResult struct {
	Bridge         string   `yaml:"bridge" json:"bridge"`
	TicketsCreated int      `yaml:"tickets_created" json:"tickets_created"`
	TicketsUpdated int      `yaml:"tickets_updated" json:"tickets_updated"`
	CommentsAdded  int      `yaml:"comments_added" json:"comments_added"`
	Held           int      `yaml:"held,omitempty" json:"held,omitempty"`
	Skipped        int      `yaml:"skipped,omitempty" json:"skipped,omitempty"`
	Errors         []string `yaml:"errors,omitempty" json:"errors,omitempty"`
}

// BridgeOutboxItem is a pending cross_trust bridge write held in the source hub's
// /outbox, persisted as <store>/.bridge_outbox/BO-<N>.yaml. Nothing leaves the hub
// until a host admin approves it.
type BridgeOutboxItem struct {
	ID          string            `yaml:"id" json:"id"`
	Bridge      string            `yaml:"bridge" json:"bridge"`
	Direction   string            `yaml:"direction" json:"direction"`
	PayloadHash string            `yaml:"payload_hash" json:"payload_hash"`
	Payload     BridgeSyncPayload `yaml:"payload" json:"payload"`
	Status      string            `yaml:"status" json:"status"`
	LastError   string            `yaml:"last_error,omitempty" json:"last_error,omitempty"`
	ReviewedBy  string            `yaml:"reviewed_by,omitempty" json:"reviewed_by,omitempty"`
	ReviewedAt  *time.Time        `yaml:"reviewed_at,omitempty" json:"reviewed_at,omitempty"`
	CreatedAt   time.Time         `yaml:"created_at" json:"created_at"`
	UpdatedAt   time.Time         `yaml:"updated_at" json:"updated_at"`
	// UnknownYAML preserves unmodeled top-level keys across read-modify-write (never JSON).
	UnknownYAML map[string]yaml.Node `yaml:"-" json:"-"`
}

// PRAction types for structured outbound GitHub PR mutations.
const (
	PRActionReply     = "reply"
	PRActionReview    = "review"
	PRActionMerge     = "merge"
	PRActionClose     = "close"
	PRActionApproveCI = "approve_ci"
	PRActionCreatePR  = "create_pr"
)

// PRAction statuses in /outbox.
const (
	PRActionPendingApproval = "pending_approval"
	PRActionPublished       = "published"
	PRActionFailed          = "failed"
	PRActionRejected        = "rejected"
	PRActionStale           = "stale"
)

// PRAction represents an agent-proposed, SHA-pinned outbound GitHub PR mutation
// queued in /outbox and persisted in <store>/.pr_actions/PA-<N>.yaml.
type PRAction struct {
	ID          string    `yaml:"id" json:"id"`
	TicketID    string    `yaml:"ticket_id" json:"ticket_id"`
	Type        string    `yaml:"type" json:"type"`
	HeadSHA     string    `yaml:"head_sha,omitempty" json:"head_sha,omitempty"`
	Status      string    `yaml:"status" json:"status"`
	ReviewEvent string    `yaml:"review_event,omitempty" json:"review_event,omitempty"`
	MergeMethod string    `yaml:"merge_method,omitempty" json:"merge_method,omitempty"`
	Body        string    `yaml:"body,omitempty" json:"body,omitempty"`
	Repo        string    `yaml:"repo,omitempty" json:"repo,omitempty"`
	BaseBranch  string    `yaml:"base_branch,omitempty" json:"base_branch,omitempty"`
	HeadBranch  string    `yaml:"head_branch,omitempty" json:"head_branch,omitempty"`
	Title       string    `yaml:"title,omitempty" json:"title,omitempty"`
	CreatedBy   string    `yaml:"created_by,omitempty" json:"created_by,omitempty"`
	ApprovedBy  string    `yaml:"approved_by,omitempty" json:"approved_by,omitempty"`
	Error       string    `yaml:"error,omitempty" json:"error,omitempty"`
	CreatedAt   time.Time `yaml:"created_at" json:"created_at"`
	UpdatedAt   time.Time `yaml:"updated_at" json:"updated_at"`
	// UnknownYAML preserves unmodeled top-level keys across read-modify-write (never JSON).
	UnknownYAML map[string]yaml.Node `yaml:"-" json:"-"`
}

// IsSHAPinned reports whether this action type requires pinning to a PR head_sha.
func (a PRAction) IsSHAPinned() bool {
	return a.Type != PRActionCreatePR
}

// Validate checks PRAction fields, enforcing head_sha on SHA-pinned actions and
// validating merge strategies and review events.
func (a PRAction) Validate() error {
	if strings.TrimSpace(a.TicketID) == "" {
		return fmt.Errorf("ticket_id is required")
	}
	switch a.Type {
	case PRActionReply, PRActionReview, PRActionMerge, PRActionClose, PRActionApproveCI, PRActionCreatePR:
	default:
		return fmt.Errorf("invalid pr action type %q", a.Type)
	}
	if a.IsSHAPinned() && strings.TrimSpace(a.HeadSHA) == "" {
		return fmt.Errorf("head_sha is required for %s action", a.Type)
	}
	if a.Type == PRActionMerge && a.MergeMethod != "" {
		switch strings.ToLower(strings.TrimSpace(a.MergeMethod)) {
		case "squash", "merge", "rebase":
		default:
			return fmt.Errorf("invalid merge_method %q (want squash, merge, or rebase)", a.MergeMethod)
		}
	}
	if a.Type == PRActionReview && a.ReviewEvent != "" {
		switch strings.ToUpper(strings.TrimSpace(a.ReviewEvent)) {
		case "APPROVE", "REQUEST_CHANGES", "COMMENT":
		default:
			return fmt.Errorf("invalid review_event %q (want APPROVE, REQUEST_CHANGES, or COMMENT)", a.ReviewEvent)
		}
	}
	if a.Status != "" {
		switch a.Status {
		case PRActionPendingApproval, PRActionPublished, PRActionFailed, PRActionRejected, PRActionStale:
		default:
			return fmt.Errorf("invalid pr action status %q", a.Status)
		}
	}
	return nil
}

// MaxSnapshotBytes caps incoming roadmap and doc sync snapshot payloads (1 MiB).
const MaxSnapshotBytes = 1024 * 1024

// RoadmapEntry represents one parsed item in a project's synced roadmap snapshot.
type RoadmapEntry struct {
	RepoKey            string    `json:"repo_key"`
	RoadmapPath        string    `json:"roadmap_path,omitempty"`
	Section            string    `json:"section,omitempty"`
	SectionSlug        string    `json:"section_slug,omitempty"`
	Title              string    `json:"title"`
	ItemSlug           string    `json:"item_slug,omitempty"`
	DocPath            string    `json:"doc_path,omitempty"`
	Milestone          string    `json:"milestone,omitempty"`
	Priority           string    `json:"priority,omitempty"`
	Status             string    `json:"status,omitempty"`
	Visibility         string    `json:"visibility,omitempty"`
	AudienceTags       []string  `json:"audience_tags,omitempty"`
	OriginatingTickets []string  `json:"originating_tickets,omitempty"`
	Body               string    `json:"body,omitempty"`
	MaterializedTicket string    `json:"materialized_ticket_id,omitempty"`
	NeedsRebind        bool      `json:"needs_rebind,omitempty"`
	SyncedAt           time.Time `json:"synced_at,omitempty"`
}

// RoadmapSnapshot is the canonical hub-side snapshot of a project's roadmap.
type RoadmapSnapshot struct {
	Project     string         `json:"project"`
	ContentHash string         `json:"content_hash"`
	SyncedAt    time.Time      `json:"synced_at"`
	Entries     []RoadmapEntry `json:"entries"`
	Warnings    []string       `json:"warnings,omitempty"`
	// SourceRepo and SourceRevision record the repository a sync came from.
	// They are provenance only and are excluded from ContentHash.
	SourceRepo     string `json:"source_repo,omitempty"`
	SourceRevision string `json:"source_revision,omitempty"`
	// PublicRetrieved marks a snapshot written by checkout-free public-source retrieval.
	PublicRetrieved bool `json:"public_retrieved,omitempty"`
}

// DocEntry represents one synced documentation file in a project's docs snapshot.
type DocEntry struct {
	RepoPath     string    `json:"repo_path"`
	Title        string    `json:"title"`
	Visibility   string    `json:"visibility,omitempty"`
	AudienceTags []string  `json:"audience_tags,omitempty"`
	ContentHash  string    `json:"content_hash,omitempty"`
	Body         string    `json:"body,omitempty"`
	SyncedAt     time.Time `json:"synced_at,omitempty"`
}

// DocsSnapshot is the canonical hub-side snapshot of a project's registered docs.
type DocsSnapshot struct {
	Project     string     `json:"project"`
	ContentHash string     `json:"content_hash"`
	SyncedAt    time.Time  `json:"synced_at"`
	Docs        []DocEntry `json:"docs"`
}

// SuspectedRename pairs a removed heading-backed key with a likely renamed entry in the same section.
type SuspectedRename struct {
	OldKey     string       `json:"old_key"`
	NewKey     string       `json:"new_key"`
	OldEntry   RoadmapEntry `json:"old_entry"`
	NewEntry   RoadmapEntry `json:"new_entry"`
	Similarity float64      `json:"similarity"`
}

// SnapshotDiff holds the pure diff between a previous and incoming roadmap snapshot.
type SnapshotDiff struct {
	Added            []RoadmapEntry    `json:"added,omitempty"`
	Updated          []RoadmapEntry    `json:"updated,omitempty"`
	Removed          []RoadmapEntry    `json:"removed,omitempty"`
	SuspectedRenames []SuspectedRename `json:"suspected_renames,omitempty"`
	Warnings         []string          `json:"warnings,omitempty"`
}

// NormalizeRepoPath cleans a repo-relative path and rejects traversal outside the repo.
func NormalizeRepoPath(raw string) string {
	s := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	s = strings.TrimPrefix(s, "/")
	if s == "" {
		return ""
	}
	clean := path.Clean(s)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return ""
	}
	return clean
}

// NormalizeHeadingSlug normalizes a roadmap section or item heading into a deterministic lowercase slug.
func NormalizeHeadingSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = nonAlnumRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return ""
	}
	return slugifyWithLimits(s, 12, 80)
}

// NormalizeRepoKey computes the deterministic repo key for a roadmap entry.
// Doc-backed entries key by normalized docPath; heading-backed entries key by
// (roadmap_path, section_slug, normalized_item_slug).
func NormalizeRepoKey(roadmapPath, section, title, docPath string) string {
	if dp := NormalizeRepoPath(docPath); dp != "" {
		return dp
	}
	rp := NormalizeRepoPath(roadmapPath)
	if rp == "" {
		rp = "docs/roadmap.md"
	}
	sec := NormalizeHeadingSlug(section)
	if sec == "" {
		sec = "default"
	}
	item := NormalizeHeadingSlug(title)
	if item == "" {
		item = "item"
	}
	return fmt.Sprintf("%s#%s/%s", rp, sec, item)
}

// AssignRoadmapRepoKeys normalizes entries, fails closed on visibility, and appends
// deterministic ordinal suffixes (-2, -3, ...) when duplicate keys occur in a snapshot.
func AssignRoadmapRepoKeys(entries []RoadmapEntry) ([]RoadmapEntry, []string) {
	out := make([]RoadmapEntry, len(entries))
	counts := make(map[string]int, len(entries))
	used := make(map[string]bool, len(entries))
	var warnings []string

	for i, e := range entries {
		e.DocPath = NormalizeRepoPath(e.DocPath)
		e.RoadmapPath = NormalizeRepoPath(e.RoadmapPath)
		if e.RoadmapPath == "" && e.DocPath == "" {
			e.RoadmapPath = "docs/roadmap.md"
		}
		if e.SectionSlug == "" {
			e.SectionSlug = NormalizeHeadingSlug(e.Section)
			if e.SectionSlug == "" && e.DocPath == "" {
				e.SectionSlug = "default"
			}
		}
		if e.ItemSlug == "" {
			e.ItemSlug = NormalizeHeadingSlug(e.Title)
			if e.ItemSlug == "" && e.DocPath == "" {
				e.ItemSlug = "item"
			}
		}
		e.Visibility = NormalizeVisibility(e.Visibility)

		baseKey := strings.TrimSpace(e.RepoKey)
		if baseKey == "" {
			baseKey = NormalizeRepoKey(e.RoadmapPath, e.Section, e.Title, e.DocPath)
		}
		counts[baseKey]++
		key := baseKey
		if counts[baseKey] > 1 || used[key] {
			n := counts[baseKey]
			if n < 2 {
				n = 2
			}
			for {
				candidate := fmt.Sprintf("%s-%d", baseKey, n)
				if !used[candidate] {
					key = candidate
					break
				}
				n++
			}
			warnings = append(warnings, fmt.Sprintf("duplicate roadmap key %q; assigned %q", baseKey, key))
		}
		used[key] = true
		e.RepoKey = key
		out[i] = e
	}
	return out, warnings
}

// Request types: a decision asks the person to choose; an approval asks for permission or acceptance;
// an action asks the person to perform work and report it completed or declined.
const (
	RequestTypeDecision = "decision"
	RequestTypeApproval = "approval"
	RequestTypeAction   = "action"
)

// Response outcomes recorded against a request.
const (
	OutcomeAnswered         = "answered"
	OutcomeGranted          = "granted"
	OutcomeRefused          = "refused"
	OutcomeChangesRequested = "changes_requested"
	OutcomeCompleted        = "completed"
	OutcomeDeclined         = "declined"
)

// HumanRequest is the request record of a ticket, stored in request.yaml.
// LatestOutcome is derived on every read and is never written.
type HumanRequest struct {
	Type          string    `yaml:"type" json:"type"`
	Requester     string    `yaml:"requester" json:"requester"`
	FiledAt       time.Time `yaml:"filed_at" json:"filed_at"`
	LatestOutcome string    `yaml:"-" json:"latest_outcome"`
}

// RequestResponse is the response record of a comment, stored in responses/<ULID>.yaml.
type RequestResponse struct {
	Outcome    string `yaml:"outcome" json:"outcome"`
	Respondent string `yaml:"respondent" json:"respondent"`
	Recorder   string `yaml:"recorder" json:"recorder"`
}

// ValidateRequestType accepts exactly the decision, approval and action request types.
func ValidateRequestType(t string) error {
	switch t {
	case RequestTypeDecision, RequestTypeApproval, RequestTypeAction:
		return nil
	}
	return fmt.Errorf("invalid request type %q: want %s, %s or %s", t, RequestTypeDecision, RequestTypeApproval, RequestTypeAction)
}

// ValidateResponseOutcome checks the outcome-per-type table: a decision takes answered;
// an approval takes granted, refused or changes_requested; an action takes completed or declined.
func ValidateResponseOutcome(requestType, outcome string) error {
	switch requestType {
	case RequestTypeDecision:
		if outcome == OutcomeAnswered {
			return nil
		}
	case RequestTypeApproval:
		switch outcome {
		case OutcomeGranted, OutcomeRefused, OutcomeChangesRequested:
			return nil
		}
	case RequestTypeAction:
		switch outcome {
		case OutcomeCompleted, OutcomeDeclined:
			return nil
		}
	default:
		return ValidateRequestType(requestType)
	}
	return fmt.Errorf("outcome %q is not allowed for a %s request", outcome, requestType)
}

// RequestFulfilled reports whether latestOutcome fulfills a request of requestType:
// answered fulfills a decision, granted fulfills an approval, completed fulfills an action;
// declined and every other outcome do not fulfill.
func RequestFulfilled(requestType, latestOutcome string) bool {
	switch requestType {
	case RequestTypeDecision:
		return latestOutcome == OutcomeAnswered
	case RequestTypeApproval:
		return latestOutcome == OutcomeGranted
	case RequestTypeAction:
		return latestOutcome == OutcomeCompleted
	}
	return false
}

// DecideRequestTransition is the pure status transition for a response to a request.
// The (type, outcome) pair is validated before keepOpen is considered, so keepOpen cannot
// bless an invalid outcome. Fulfilling outcomes resolve, refusing and declining outcomes
// become wontfix, and changes_requested or keepOpen leave the status unchanged.
func DecideRequestTransition(requestType, outcome string, keepOpen bool) (newStatus string, changed bool, err error) {
	if err := ValidateResponseOutcome(requestType, outcome); err != nil {
		return "", false, err
	}
	if keepOpen || outcome == OutcomeChangesRequested {
		return "", false, nil
	}
	switch outcome {
	case OutcomeAnswered, OutcomeGranted, OutcomeCompleted:
		return "resolved", true, nil
	case OutcomeRefused, OutcomeDeclined:
		return "wontfix", true, nil
	}
	return "", false, fmt.Errorf("outcome %q has no status transition", outcome)
}

// LatestRequestOutcome returns the response outcome of the comment with the highest
// comment sequence number that carries a response, or "" when none does. It never
// compares creation times.
func LatestRequestOutcome(comments []Comment) string {
	best := -1
	outcome := ""
	for _, c := range comments {
		if c.Response == nil {
			continue
		}
		n, ok := ParseCommentSeq(c.ID)
		if !ok {
			continue
		}
		if n > best {
			best = n
			outcome = c.Response.Outcome
		}
	}
	return outcome
}

// NormalizeRepoRef normalizes a repository reference for sharing.yaml and sync
// provenance. GitHub references use NormalizeGitHubRepo; other non-empty values
// are trimmed, lowercased and stripped of trailing "/" and ".git" so they still match.
func NormalizeRepoRef(raw string) string {
	if n := NormalizeGitHubRepo(raw); n != "" {
		return n
	}
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimRight(s, "/")
	s = strings.TrimSuffix(s, ".git")
	return strings.TrimRight(s, "/")
}

// SharingCharter configures charter visibility in <store>/<project>/sharing.yaml.
type SharingCharter struct {
	Visibility string   `yaml:"visibility,omitempty" json:"visibility,omitempty"`
	Audience   []string `yaml:"audience,omitempty" json:"audience,omitempty"`
}

// RoadmapAudience is one ordered roadmap audience in sharing.yaml.
type RoadmapAudience struct {
	Name              string   `yaml:"name" json:"name"`
	Principals        []string `yaml:"principals,omitempty" json:"principals,omitempty"`
	MaintainerUpdates bool     `yaml:"maintainer_updates,omitempty" json:"maintainer_updates,omitempty"`
}

// SharingConfig is the parsed <store>/<project>/sharing.yaml. Only the hub
// administrator edits this file; no binary writes it.
type SharingConfig struct {
	Repositories     []string              `yaml:"repositories,omitempty" json:"repositories,omitempty"`
	RoadmapSource    string                `yaml:"roadmap_source,omitempty" json:"roadmap_source,omitempty"`
	Charter          *SharingCharter       `yaml:"charter,omitempty" json:"charter,omitempty"`
	RoadmapAudiences []RoadmapAudience     `yaml:"roadmap_audiences,omitempty" json:"roadmap_audiences,omitempty"`
	PublicRoadmap    *SharingPublicRoadmap `yaml:"public_roadmap,omitempty" json:"public_roadmap,omitempty"`
}

// SharingPublicRoadmap is the optional public_roadmap block of sharing.yaml. Both switches
// default to off, so an absent block keeps public-source handling disabled.
type SharingPublicRoadmap struct {
	Enabled  bool   `yaml:"enabled,omitempty" json:"enabled,omitempty"`
	Retrieve bool   `yaml:"retrieve,omitempty" json:"retrieve,omitempty"`
	Path     string `yaml:"path,omitempty" json:"path,omitempty"`
	Ref      string `yaml:"ref,omitempty" json:"ref,omitempty"`
}

// PublicRoadmapEnabled reports whether public-source roadmap handling is opted in. Safe on nil.
func (s *SharingConfig) PublicRoadmapEnabled() bool {
	return s != nil && s.PublicRoadmap != nil && s.PublicRoadmap.Enabled
}

// PublicRoadmapRetrieveEnabled reports whether checkout-free hub retrieval is opted in.
// Retrieval requires both enabled and retrieve, so retrieve alone never fetches. Safe on nil.
func (s *SharingConfig) PublicRoadmapRetrieveEnabled() bool {
	return s.PublicRoadmapEnabled() && s.PublicRoadmap.Retrieve
}

// EffectivePublicRoadmapPath resolves the repo-relative roadmap path for public sources. A
// non-empty public_roadmap.path wins, then a non-empty docs.roadmap, then docs/roadmap.md.
// An explicit value that normalizes to nothing (for example traversal such as "../x")
// returns ("", true) and never falls back to the default. Safe on nil receiver and docs.
func (s *SharingConfig) EffectivePublicRoadmapPath(docs *ProjectDocsConfig) (string, bool) {
	if s != nil && s.PublicRoadmap != nil {
		if raw := strings.TrimSpace(s.PublicRoadmap.Path); raw != "" {
			if p := NormalizeRepoPath(raw); p != "" {
				return p, false
			}
			return "", true
		}
	}
	if docs != nil {
		if raw := strings.TrimSpace(docs.Roadmap); raw != "" {
			if p := NormalizeRepoPath(raw); p != "" {
				return p, false
			}
			return "", true
		}
	}
	return "docs/roadmap.md", false
}

// PublicRoadmapErrors reports invalid public_roadmap settings: retrieve without enabled, or a
// set path that fails normalization. Safe on nil.
func (s *SharingConfig) PublicRoadmapErrors() []string {
	if s == nil || s.PublicRoadmap == nil {
		return nil
	}
	var errs []string
	if s.PublicRoadmap.Retrieve && !s.PublicRoadmap.Enabled {
		errs = append(errs, "public_roadmap.retrieve is true but public_roadmap.enabled is false; retrieval is not enabled")
	}
	if strings.TrimSpace(s.PublicRoadmap.Path) != "" && NormalizeRepoPath(s.PublicRoadmap.Path) == "" {
		errs = append(errs, fmt.Sprintf("public_roadmap.path %q is not a valid repository-relative path", s.PublicRoadmap.Path))
	}
	return errs
}

var audienceNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ValidAudienceName reports whether name is a usable roadmap audience name.
func ValidAudienceName(name string) bool {
	return audienceNameRe.MatchString(name)
}

// EffectiveRepositories returns repo first, then repositories, each normalized with
// NormalizeRepoRef, dropping empty values and duplicates in order. Safe on nil.
func (s *SharingConfig) EffectiveRepositories(repo string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		n := NormalizeRepoRef(raw)
		if n == "" || seen[n] {
			return
		}
		seen[n] = true
		out = append(out, n)
	}
	add(repo)
	if s != nil {
		for _, r := range s.Repositories {
			add(r)
		}
	}
	return out
}

// EffectiveRoadmapSource resolves the roadmap source in four ordered steps. A set but
// invalid roadmap_source never falls through to repo. It returns invalid=true only for that case.
func (s *SharingConfig) EffectiveRoadmapSource(repo string) (source string, invalid bool) {
	if s != nil {
		if src := strings.TrimSpace(s.RoadmapSource); src != "" {
			n := NormalizeRepoRef(src)
			if slices.Contains(s.EffectiveRepositories(repo), n) {
				return n, false
			}
			return "", true
		}
	}
	if n := NormalizeRepoRef(repo); n != "" {
		return n, false
	}
	if repos := s.EffectiveRepositories(repo); len(repos) == 1 {
		return repos[0], false
	}
	return "", false
}

// AudienceErrors reports malformed audience entries: a bad name, a duplicate name or empty principals.
// Safe on nil.
func (s *SharingConfig) AudienceErrors() []string {
	if s == nil {
		return nil
	}
	var errs []string
	seen := map[string]bool{}
	for _, a := range s.RoadmapAudiences {
		if !ValidAudienceName(a.Name) {
			errs = append(errs, fmt.Sprintf("invalid audience name %q", a.Name))
		} else if seen[a.Name] {
			errs = append(errs, fmt.Sprintf("duplicate audience name %q", a.Name))
		}
		seen[a.Name] = true
		if len(a.Principals) == 0 {
			errs = append(errs, fmt.Sprintf("audience %q has no principals", a.Name))
		}
	}
	return errs
}

// ErrCharterTitleNUL is returned when a charter title contains a NUL byte. The hash framing needs this.
var ErrCharterTitleNUL = errors.New("charter title contains NUL")

// Charter is the canonical hub-side charter record (snapshots/charter.json).
type Charter struct {
	Title          string    `json:"title"`
	Body           string    `json:"body"`
	ContentHash    string    `json:"content_hash"`
	PublishedAt    time.Time `json:"published_at"`
	PublishedBy    string    `json:"published_by,omitempty"`
	SourceRepo     string    `json:"source_repo,omitempty"`
	SourceRevision string    `json:"source_revision,omitempty"`
}

// Validate rejects a title containing NUL, which would make the hash framing ambiguous.
func (c Charter) Validate() error {
	if strings.ContainsRune(c.Title, 0) {
		return ErrCharterTitleNUL
	}
	return nil
}

// ComputeHash returns "sha256:" plus lowercase hex of SHA-256(title + NUL + body).
func (c Charter) ComputeHash() string {
	h := sha256.New()
	h.Write([]byte(c.Title))
	h.Write([]byte{0})
	h.Write([]byte(c.Body))
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// AudiencePublication records who published an audience version and from which source.
type AudiencePublication struct {
	ContentHash       string    `json:"content_hash"`
	PublishedAt       time.Time `json:"published_at"`
	PublishedBy       string    `json:"published_by,omitempty"`
	SourceRepo        string    `json:"source_repo,omitempty"`
	SourceRevision    string    `json:"source_revision,omitempty"`
	SourceContentHash string    `json:"source_content_hash,omitempty"`
}

// ApprovalBasis values for AudienceApproval.Basis.
const (
	ApprovalBasisHuman             = "human"
	ApprovalBasisMaintainerUpdates = "maintainer_updates"
)

// AudienceApproval records how an audience version was approved.
type AudienceApproval struct {
	ContentHash string    `json:"content_hash"`
	ApprovedAt  time.Time `json:"approved_at"`
	ApprovedBy  string    `json:"approved_by,omitempty"`
	Basis       string    `json:"basis"`
}

// AudienceVersion is the shape of snapshots/audiences/<name>/pending.json and approved.json.
type AudienceVersion struct {
	Snapshot    RoadmapSnapshot     `json:"snapshot"`
	Publication AudiencePublication `json:"publication"`
	Approval    *AudienceApproval   `json:"approval,omitempty"`
}

// Verification status values for RoadmapVerificationRecord.Status.
const (
	VerificationVerified = "verified"
	VerificationFailed   = "failed"
)

// RoadmapVerificationRecord is a verification result. The same shape is used for the source
// (roadmap.verification.json) and for an audience (audiences/<name>/verification.json).
type RoadmapVerificationRecord struct {
	Status      string     `json:"status"`
	VerifiedAt  *time.Time `json:"verified_at,omitempty"`
	Reason      string     `json:"reason,omitempty"`
	ContentHash string     `json:"content_hash"`
	// Additive public-source provenance; omitted by older binaries and on pre-tg-6 records.
	SourceRepo     string `json:"source_repo,omitempty"`
	SourcePath     string `json:"source_path,omitempty"`
	SourceRef      string `json:"source_ref,omitempty"`
	SourceRevision string `json:"source_revision,omitempty"`
	SourceURL      string `json:"source_url,omitempty"`
	PublicManaged  bool   `json:"public_managed,omitempty"`
}

// Review cause values for RoadmapReview.Causes.
const (
	ReviewCauseSourceChanged    = "source_changed"
	ReviewCauseRefreshRequested = "refresh_requested"
)

// RoadmapReview marks an audience version as needing review (audiences/<name>/review.json).
type RoadmapReview struct {
	RequestedAt time.Time `json:"requested_at"`
	Causes      []string  `json:"causes"`
}

// DependencyDeclaration attributes one depends_on link to the principal and actor that declared it.
type DependencyDeclaration struct {
	Target     string    `yaml:"target,omitempty" json:"target,omitempty"`
	Project    string    `yaml:"project,omitempty" json:"project,omitempty"`
	Principal  string    `yaml:"principal,omitempty" json:"principal,omitempty"`
	Actor      string    `yaml:"actor,omitempty" json:"actor,omitempty"`
	DeclaredAt time.Time `yaml:"declared_at" json:"declared_at"`
}

// Attribution states for a dependency link.
const (
	AttributionRecorded = "recorded"
	AttributionUnknown  = "unknown"
	AttributionWithheld = "withheld"
)

// DependencyResolution is the TG-D9 outcome of resolving a raw reference.
type DependencyResolution string

// Resolution outcomes for a dependency reference.
const (
	ResolutionResolved  DependencyResolution = "resolved"
	ResolutionDangling  DependencyResolution = "dangling"
	ResolutionAmbiguous DependencyResolution = "ambiguous"
)

// PairedDependencyLink pairs one depends_on entry with its declaration, if any.
type PairedDependencyLink struct {
	Target      string
	Attribution string
	Declaration *DependencyDeclaration
}

// PairDependencyDeclarations pairs each depends_on entry with the first declaration whose
// Target matches it exactly. Orphans and duplicate targets are ignored.
func PairDependencyDeclarations(dependsOn []string, decls []DependencyDeclaration) []PairedDependencyLink {
	out := make([]PairedDependencyLink, 0, len(dependsOn))
	for _, entry := range dependsOn {
		link := PairedDependencyLink{Target: entry, Attribution: AttributionUnknown}
		for i := range decls {
			if decls[i].Target == entry {
				d := decls[i]
				link.Attribution = AttributionRecorded
				link.Declaration = &d
				break
			}
		}
		out = append(out, link)
	}
	return out
}

// PruneDependencyDeclarations keeps the first declaration per exact Target present in
// dependsOn, dropping orphans and duplicates. It returns nil when nothing remains.
func PruneDependencyDeclarations(dependsOn []string, decls []DependencyDeclaration) []DependencyDeclaration {
	want := make(map[string]bool, len(dependsOn))
	for _, entry := range dependsOn {
		want[entry] = true
	}
	seen := make(map[string]bool, len(decls))
	var out []DependencyDeclaration
	for _, d := range decls {
		if !want[d.Target] || seen[d.Target] {
			continue
		}
		seen[d.Target] = true
		out = append(out, d)
	}
	return out
}

// DependencyTicketNode is a ticket's canonical ID and alias list, used for reference resolution.
type DependencyTicketNode struct {
	ID      string
	Aliases []string
}

// DependencyResolver resolves raw references per TG-D9: canonical ID first, then a single alias holder.
type DependencyResolver struct {
	canonical map[string]bool
	holders   map[string][]string
}

// dependencyRefKey canonicalizes a trimmed reference when it parses as a ticket ID.
func dependencyRefKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if canonical, _, _, err := ParseTicketID(trimmed); err == nil {
		return canonical
	}
	return trimmed
}

// NewDependencyResolver indexes canonical IDs and the distinct holders of each alias.
func NewDependencyResolver(nodes []DependencyTicketNode) *DependencyResolver {
	r := &DependencyResolver{canonical: map[string]bool{}, holders: map[string][]string{}}
	for _, n := range nodes {
		id := dependencyRefKey(n.ID)
		if id == "" {
			continue
		}
		r.canonical[id] = true
		for _, a := range n.Aliases {
			key := dependencyRefKey(a)
			if key == "" {
				continue
			}
			if !slices.Contains(r.holders[key], id) {
				r.holders[key] = append(r.holders[key], id)
			}
		}
	}
	return r
}

// Resolve maps a raw reference to a target ID. key is the canonical or trimmed reference.
func (r *DependencyResolver) Resolve(raw string) (targetID string, status DependencyResolution, key string) {
	key = dependencyRefKey(raw)
	if key == "" {
		return "", ResolutionDangling, ""
	}
	if r == nil {
		return "", ResolutionDangling, key
	}
	if r.canonical[key] {
		return key, ResolutionResolved, key
	}
	holders := r.holders[key]
	switch {
	case len(holders) == 1:
		return holders[0], ResolutionResolved, key
	case len(holders) >= 2:
		return "", ResolutionAmbiguous, key
	}
	return "", ResolutionDangling, key
}

// ResolvedDependencyLink is one collapsed dependent-to-target link.
type ResolvedDependencyLink struct {
	DependsOnID string
	Resolution  DependencyResolution
	Attribution string
	Declaration *DependencyDeclaration
}

// ComputeDependencyLinks resolves and collapses a dependent's depends_on entries into one link per
// projected target. Self-loops are retained. Collapse keeps the earliest declared_at, ties to depends_on order.
func ComputeDependencyLinks(dependsOn []string, decls []DependencyDeclaration, resolver *DependencyResolver) []ResolvedDependencyLink {
	if resolver == nil {
		resolver = NewDependencyResolver(nil)
	}
	var out []ResolvedDependencyLink
	index := map[string]int{}
	for _, pair := range PairDependencyDeclarations(dependsOn, decls) {
		if strings.TrimSpace(pair.Target) == "" {
			continue
		}
		targetID, status, key := resolver.Resolve(pair.Target)
		depID := key
		if status == ResolutionResolved {
			depID = targetID
		}
		link := ResolvedDependencyLink{DependsOnID: depID, Resolution: status, Attribution: pair.Attribution, Declaration: pair.Declaration}
		i, ok := index[depID]
		if !ok {
			index[depID] = len(out)
			out = append(out, link)
			continue
		}
		cur := &out[i]
		switch {
		case cur.Declaration == nil && link.Declaration != nil:
			cur.Declaration = link.Declaration
			cur.Attribution = AttributionRecorded
		case cur.Declaration != nil && link.Declaration != nil && link.Declaration.DeclaredAt.Before(cur.Declaration.DeclaredAt):
			cur.Declaration = link.Declaration
		}
	}
	return out
}

// Fulfillment states classify a ticket's prerequisite outcome (TG-D12).
const (
	FulfillmentFulfilled   = "fulfilled"
	FulfillmentDeclined    = "declined"
	FulfillmentUnconfirmed = "unconfirmed"
	FulfillmentOutstanding = "outstanding"
	FulfillmentUnknown     = "unknown"
)

// Canonical lifecycle transition names a subscriber may select (TG-D12).
const (
	TransitionStarted   = "started"
	TransitionPaused    = "paused"
	TransitionDeclined  = "declined"
	TransitionFulfilled = "fulfilled"
	TransitionReopened  = "reopened"
	TransitionClosed    = "closed"
	TransitionAll       = "all"
)

// StatusFulfillment classifies a status (and optional human request) into a fulfillment state.
func StatusFulfillment(status string, req *HumanRequest) string {
	switch status {
	case "resolved":
		if req != nil && !RequestFulfilled(req.Type, req.LatestOutcome) {
			return FulfillmentUnconfirmed
		}
		return FulfillmentFulfilled
	case "wontfix", "dismissed":
		return FulfillmentDeclined
	case "closed", "upstreamed":
		return FulfillmentUnconfirmed
	case "open", "triaged", "in_progress", "needs_info", "paused":
		return FulfillmentOutstanding
	}
	return FulfillmentUnknown
}

// DependencyFulfillment classifies a ticket's fulfillment state for dependency purposes.
func DependencyFulfillment(t Ticket) string {
	return StatusFulfillment(t.Status, t.Request)
}

// NormalizeLifecycleTransition maps a raw transition name or alias to its canonical name.
func NormalizeLifecycleTransition(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "started", "start", "starting":
		return TransitionStarted, nil
	case "paused", "pause", "pausing":
		return TransitionPaused, nil
	case "declined", "decline", "declining":
		return TransitionDeclined, nil
	case "fulfilled", "fulfill", "fulfilling":
		return TransitionFulfilled, nil
	case "reopened", "reopen", "reopening":
		return TransitionReopened, nil
	case "closed", "close", "closing":
		return TransitionClosed, nil
	case "all", "*":
		return TransitionAll, nil
	}
	return "", fmt.Errorf("unknown lifecycle transition %q", raw)
}

// NormalizeLifecycleTransitions normalizes, deduplicates and sorts transition names.
// TransitionAll absorbs every other entry.
func NormalizeLifecycleTransitions(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("at least one lifecycle transition is required")
	}
	var out []string
	all := false
	for _, r := range raw {
		c, err := NormalizeLifecycleTransition(r)
		if err != nil {
			return nil, err
		}
		if c == TransitionAll {
			all = true
			continue
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	if all {
		return []string{TransitionAll}, nil
	}
	slices.Sort(out)
	return out, nil
}

// ClassifyLifecycleTransitions returns the transitions entered by a status change.
func ClassifyLifecycleTransitions(oldStatus, newStatus string, oldReq, newReq *HumanRequest) []string {
	if oldStatus == newStatus {
		return nil
	}
	var out []string
	if IsTerminalStatus(oldStatus) && !IsTerminalStatus(newStatus) {
		out = append(out, TransitionReopened)
	}
	if oldStatus != "in_progress" && newStatus == "in_progress" {
		out = append(out, TransitionStarted)
	}
	if oldStatus != "paused" && newStatus == "paused" {
		out = append(out, TransitionPaused)
	}
	oldF := StatusFulfillment(oldStatus, oldReq)
	newF := StatusFulfillment(newStatus, newReq)
	if oldF != FulfillmentDeclined && newF == FulfillmentDeclined {
		out = append(out, TransitionDeclined)
	}
	if oldF != FulfillmentFulfilled && newF == FulfillmentFulfilled {
		out = append(out, TransitionFulfilled)
	}
	if oldStatus != "closed" && oldStatus != "upstreamed" && (newStatus == "closed" || newStatus == "upstreamed") {
		out = append(out, TransitionClosed)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// LifecycleSubscriptionMatches reports whether a subscription matches the fired transitions.
func LifecycleSubscriptionMatches(subscribed []string, fired []string, statusChanged bool) bool {
	if statusChanged && slices.Contains(subscribed, TransitionAll) {
		return true
	}
	for _, s := range subscribed {
		if slices.Contains(fired, s) {
			return true
		}
	}
	return false
}

// LifecycleSubscription is a project's canonical subscription to a ticket's lifecycle transitions.
type LifecycleSubscription struct {
	Project     string    `yaml:"project" json:"project"`
	Transitions []string  `yaml:"transitions" json:"transitions"`
	Subscriber  string    `yaml:"subscriber,omitempty" json:"subscriber,omitempty"`
	CreatedAt   time.Time `yaml:"created_at" json:"created_at"`
	UpdatedAt   time.Time `yaml:"updated_at" json:"updated_at"`
}

// GraphAttribution is the attribution state of a dependency link (TG-D11).
type GraphAttribution struct {
	State      string     `json:"state"`
	Project    string     `json:"project,omitempty"`
	Principal  string     `json:"principal,omitempty"`
	Actor      string     `json:"actor,omitempty"`
	DeclaredAt *time.Time `json:"declared_at,omitempty"`
}

// GraphNode is a visible ticket in a dependency graph read (TG-D11).
type GraphNode struct {
	ID                 string `json:"id"`
	DisplayID          string `json:"display_id"`
	Project            string `json:"project"`
	Title              string `json:"title"`
	Kind               string `json:"kind"`
	Status             string `json:"status"`
	DuplicateOf        string `json:"duplicate_of,omitempty"`
	Fulfillment        string `json:"fulfillment"`
	Request            any    `json:"request,omitempty"`
	UpstreamCount      int    `json:"upstream_count"`
	DownstreamCount    int    `json:"downstream_count"`
	UpstreamExpanded   bool   `json:"upstream_expanded"`
	DownstreamExpanded bool   `json:"downstream_expanded"`
	IsRoot             bool   `json:"is_root,omitempty"`
	// HumanRank is the canonical human_rank, present only when set (same as the ticket projection).
	HumanRank *int64 `json:"human_rank,omitempty"`
	// SelfFiled is derived from canonical state before request redaction.
	SelfFiled bool `json:"self_filed"`
	// AllDependenciesFulfilled is the server-derived aggregate over the node's complete direct
	// prerequisite set, independent of which prerequisite rows the graph page renders.
	AllDependenciesFulfilled bool `json:"all_dependencies_fulfilled"`
}

// GraphEdge is a visible prerequisite link from From to To (TG-D11).
type GraphEdge struct {
	From        string           `json:"from"`
	To          string           `json:"to"`
	Attribution GraphAttribution `json:"attribution"`
}

// GraphDeclinedPrerequisite is a visible declined prerequisite reachable upstream (TG-D11).
type GraphDeclinedPrerequisite struct {
	ID    string `json:"id"`
	Depth int    `json:"depth"`
}

// GraphIssue is a visible damaged-graph fact (TG-D11).
type GraphIssue struct {
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to"`
}

// GraphPagination describes keyset pagination of a graph read (TG-D11).
type GraphPagination struct {
	Direction  string `json:"direction"`
	Limit      int    `json:"limit"`
	HasMore    bool   `json:"has_more"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// TicketGraph is the policy-filtered dependency graph read for one ticket (TG-D11).
type TicketGraph struct {
	RootID                string                      `json:"root_id"`
	Scope                 string                      `json:"scope"`
	Complete              bool                        `json:"complete"`
	IncompleteReasons     []string                    `json:"incomplete_reasons"`
	UpstreamScanComplete  bool                        `json:"upstream_scan_complete"`
	Nodes                 []GraphNode                 `json:"nodes"`
	Edges                 []GraphEdge                 `json:"edges"`
	DeclinedPrerequisites []GraphDeclinedPrerequisite `json:"declined_prerequisites"`
	Issues                []GraphIssue                `json:"issues"`
	Pagination            GraphPagination             `json:"pagination"`
}

// PrerequisitesFulfilled reports whether every direct prerequisite in ids resolves to a loaded ticket
// that classifies as fulfilled. The empty set is fulfilled. A prerequisite absent from loaded (dangling
// or failed to load) and any non-fulfilled classification, including declined, force false. It never
// reads visibility, so callers must pass the complete canonical prerequisite set.
func PrerequisitesFulfilled(ids []string, loaded map[string]Ticket) bool {
	for _, id := range ids {
		t, ok := loaded[id]
		if !ok || DependencyFulfillment(t) != FulfillmentFulfilled {
			return false
		}
	}
	return true
}

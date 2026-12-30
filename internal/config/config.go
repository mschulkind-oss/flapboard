package config

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// Architecture and invariants: docs/reference/sidings-upstream-github-feedback/README.md

const (
	DefaultBindAddr          = "127.0.0.1:8311"
	DefaultWebAuthCookieName = "flapboard_web_token"
	DefaultHumanTokenFile    = "human.token"
)

// Config holds the host daemon configuration (config.yaml).
type Config struct {
	BindAddr          string                   `yaml:"bind_addr"`
	BindAddrs         []string                 `yaml:"bind_addrs,omitempty"`
	ClientURL         string                   `yaml:"client_url,omitempty"`
	DefaultProject    string                   `yaml:"default_project,omitempty"`
	StoreDir          string                   `yaml:"store_dir"`
	DBPath            string                   `yaml:"db_path"`
	VantageURL        string                   `yaml:"vantage_url,omitempty"`
	VantageDocPattern string                   `yaml:"vantage_doc_pattern,omitempty"`
	AllowProjects     []string                 `yaml:"allow_projects,omitempty"`
	AllowedHosts      []string                 `yaml:"allowed_hosts,omitempty"`
	Tokens            []TokenEntry             `yaml:"tokens,omitempty"`
	Projects          map[string]ProjectConfig `yaml:"projects,omitempty"`
	WebAuth           WebAuthConfig            `yaml:"web_auth,omitempty"`
	WebImages         WebImagesConfig          `yaml:"web_images,omitempty"`
	GitHubUpstream    GitHubUpstreamConfig     `yaml:"github_upstream,omitempty"`
	GitHubSync        GitHubOrgSyncConfig      `yaml:"github_sync,omitempty"`
	Policy            model.PolicyConfig       `yaml:"policy,omitempty"`
	// Bridges declares bounded instance-to-instance bridges to peer hubs.
	Bridges []BridgeConfig `yaml:"bridges,omitempty"`
}

const (
	DefaultGitHubOrgDiscoveryInterval = 15 * time.Minute
	DefaultGitHubOrgPollInterval      = 60 * time.Second
	DefaultBridgePollInterval         = 60 * time.Second
)

var githubOrgNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// GitHubOrgSyncConfig configures optional org-wide GitHub repository auto-discovery
// and allowlisted outgoing/review-requested PR search discovery.
// Disabled by default when Orgs and PRDiscovery.Allowlist are empty.
type GitHubOrgSyncConfig struct {
	Orgs        []GitHubOrgConfig       `yaml:"orgs,omitempty"`
	PRDiscovery GitHubPRDiscoveryConfig `yaml:"pr_discovery,omitempty"`
}

// PullRequestsEnabled reports whether any enabled org sync entry or PR discovery config polls pull requests.
func (g GitHubOrgSyncConfig) PullRequestsEnabled() bool {
	for _, org := range g.Orgs {
		if org.EffectiveEnabled() && org.EffectivePullRequests() {
			return true
		}
	}
	return g.PRDiscovery.EffectiveEnabled() && len(g.PRDiscovery.EffectiveAllowlist()) > 0
}

// GitHubPRDiscoveryConfig configures allowlisted search discovery for outgoing
// (author:@me) and review-requested (review-requested:@me) pull requests.
type GitHubPRDiscoveryConfig struct {
	Enabled                *bool    `yaml:"enabled,omitempty"`
	Allowlist              []string `yaml:"allowlist,omitempty"`
	OutgoingProject        string   `yaml:"outgoing_project,omitempty"`
	ReviewRequestedProject string   `yaml:"review_requested_project,omitempty"`
	PollInterval           string   `yaml:"poll_interval,omitempty"`
}

// EffectiveEnabled reports whether PR search discovery is enabled (default true when allowlist is non-empty).
func (c GitHubPRDiscoveryConfig) EffectiveEnabled() bool {
	if c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

// EffectiveAllowlist returns trimmed, non-empty allowlist patterns.
func (c GitHubPRDiscoveryConfig) EffectiveAllowlist() []string {
	var out []string
	for _, raw := range c.Allowlist {
		if p := strings.TrimSpace(raw); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// EffectiveOutgoingProject returns the target project slug for outgoing PRs (default "inbox").
func (c GitHubPRDiscoveryConfig) EffectiveOutgoingProject() string {
	if p := strings.TrimSpace(c.OutgoingProject); p != "" {
		return strings.ToLower(p)
	}
	return model.InboxProject
}

// EffectiveReviewRequestedProject returns the target project slug for review-requested PRs (default "inbox").
func (c GitHubPRDiscoveryConfig) EffectiveReviewRequestedProject() string {
	if p := strings.TrimSpace(c.ReviewRequestedProject); p != "" {
		return strings.ToLower(p)
	}
	return model.InboxProject
}

// EffectivePollInterval returns the parsed PR search poll interval (default 60s).
func (c GitHubPRDiscoveryConfig) EffectivePollInterval() (time.Duration, error) {
	return parsePositiveDuration(c.PollInterval, DefaultGitHubOrgPollInterval, "poll_interval")
}

// Validate checks allowlist patterns (`*`, `<org>/*`, `<org>/<repo>`), target project slugs, and poll_interval.
func (c GitHubPRDiscoveryConfig) Validate() error {
	for _, raw := range c.Allowlist {
		if err := validatePRAllowlistPattern(raw); err != nil {
			return err
		}
	}
	if p := strings.TrimSpace(c.OutgoingProject); p != "" {
		if err := model.ValidateProjectSlug(strings.ToLower(p)); err != nil {
			return fmt.Errorf("outgoing_project: %w", err)
		}
	}
	if p := strings.TrimSpace(c.ReviewRequestedProject); p != "" {
		if err := model.ValidateProjectSlug(strings.ToLower(p)); err != nil {
			return fmt.Errorf("review_requested_project: %w", err)
		}
	}
	if _, err := c.EffectivePollInterval(); err != nil {
		return err
	}
	return nil
}

// MatchesRepo reports whether an "owner/repo" slug matches any pattern in the allowlist.
func (c GitHubPRDiscoveryConfig) MatchesRepo(repo string) bool {
	owner, name, ok := strings.Cut(strings.ToLower(strings.TrimSpace(repo)), "/")
	if !ok || owner == "" || name == "" {
		return false
	}
	for _, raw := range c.Allowlist {
		pat := strings.ToLower(strings.TrimSpace(raw))
		if pat == "" {
			continue
		}
		if pat == "*" {
			return true
		}
		pOwner, pName, ok := strings.Cut(pat, "/")
		if !ok {
			continue
		}
		if pOwner == owner && (pName == "*" || pName == name) {
			return true
		}
	}
	return false
}

func validatePRAllowlistPattern(raw string) error {
	pat := strings.TrimSpace(raw)
	if pat == "" {
		return fmt.Errorf("allowlist pattern must not be empty")
	}
	if pat == "*" {
		return nil
	}
	org, repo, ok := strings.Cut(pat, "/")
	if !ok || strings.Contains(repo, "/") {
		return fmt.Errorf("invalid allowlist pattern %q (want '*', 'org/*', or 'org/repo')", raw)
	}
	if !githubOrgNameRe.MatchString(org) {
		return fmt.Errorf("invalid org in allowlist pattern %q", raw)
	}
	if repo != "*" && !githubOrgNameRe.MatchString(repo) {
		return fmt.Errorf("invalid repo in allowlist pattern %q", raw)
	}
	return nil
}

func parsePositiveDuration(raw string, def time.Duration, field string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return def, nil
	}
	d, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("invalid %s %q: %w", field, raw, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("%s must be positive (got %s)", field, d)
	}
	return d, nil
}

// GitHubOrgConfig configures polling of all repositories in a GitHub organization.
type GitHubOrgConfig struct {
	Org               string `yaml:"org"`
	Enabled           *bool  `yaml:"enabled,omitempty"`
	Issues            *bool  `yaml:"issues,omitempty"`
	PullRequests      *bool  `yaml:"pull_requests,omitempty"`
	IncludeArchived   bool   `yaml:"include_archived,omitempty"`
	DiscoveryInterval string `yaml:"discovery_interval,omitempty"`
	PollInterval      string `yaml:"poll_interval,omitempty"`
	FallbackProject   string `yaml:"fallback_project,omitempty"`
}

// EffectiveEnabled reports whether this org sync entry is enabled (default true).
func (c GitHubOrgConfig) EffectiveEnabled() bool {
	if c.Enabled == nil {
		return true
	}
	return *c.Enabled
}

// EffectiveIssues reports whether GitHub issues are synced for this org (default true).
func (c GitHubOrgConfig) EffectiveIssues() bool {
	if c.Issues == nil {
		return true
	}
	return *c.Issues
}

// EffectivePullRequests reports whether GitHub pull requests are synced for this org (default true).
func (c GitHubOrgConfig) EffectivePullRequests() bool {
	if c.PullRequests == nil {
		return true
	}
	return *c.PullRequests
}

// EffectiveDiscoveryInterval returns the parsed repo discovery interval (default 15m).
func (c GitHubOrgConfig) EffectiveDiscoveryInterval() (time.Duration, error) {
	raw := strings.TrimSpace(c.DiscoveryInterval)
	if raw == "" {
		return DefaultGitHubOrgDiscoveryInterval, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid discovery_interval %q: %w", c.DiscoveryInterval, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("discovery_interval must be positive (got %s)", d)
	}
	return d, nil
}

// EffectivePollInterval returns the parsed per-repo poll interval (default 60s).
func (c GitHubOrgConfig) EffectivePollInterval() (time.Duration, error) {
	raw := strings.TrimSpace(c.PollInterval)
	if raw == "" {
		return DefaultGitHubOrgPollInterval, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid poll_interval %q: %w", c.PollInterval, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("poll_interval must be positive (got %s)", d)
	}
	return d, nil
}

// EffectiveFallbackProject returns the fallback project slug for unadopted repos (default "inbox").
func (c GitHubOrgConfig) EffectiveFallbackProject() string {
	if p := strings.ToLower(strings.TrimSpace(c.FallbackProject)); p != "" {
		return p
	}
	return model.InboxProject
}

// Validate checks that the org sync entry has a valid org name, positive intervals,
// and at least one enabled entity type (issues or pull_requests).
//
// Validate normalizes FallbackProject (trimmed, lowercased) in place once it validates, so the
// stored value matches what EffectiveFallbackProject routes to; hence the pointer receiver.
func (c *GitHubOrgConfig) Validate() error {
	org := strings.TrimSpace(c.Org)
	if !githubOrgNameRe.MatchString(org) {
		return fmt.Errorf("invalid org %q", c.Org)
	}
	if fb := strings.ToLower(strings.TrimSpace(c.FallbackProject)); fb != "" {
		if err := model.ValidateProjectSlug(fb); err != nil {
			return fmt.Errorf("org %q: fallback_project: %w", org, err)
		}
		c.FallbackProject = fb
	}
	if _, err := c.EffectiveDiscoveryInterval(); err != nil {
		return err
	}
	if _, err := c.EffectivePollInterval(); err != nil {
		return err
	}
	if !c.EffectiveIssues() && !c.EffectivePullRequests() {
		return fmt.Errorf("org %q: both issues and pull_requests are disabled", org)
	}
	return nil
}

// GitHubUpstreamConfig configures optional human-gated GitHub issue creation from Sidings.
// Disabled by default (enabled: false).
type GitHubUpstreamConfig struct {
	Enabled           bool     `yaml:"enabled,omitempty"`
	Sidings           []string `yaml:"sidings,omitempty" json:"sidings,omitempty"`
	AllowSelfFeedback *bool    `yaml:"allow_self_feedback,omitempty"`
}

// IsSidingEnabled reports whether GitHub upstream filing is opted in for slug. It is true
// when the legacy global github_upstream.enabled is true, or when slug is a member of
// sidings (compared case-insensitively after trimming).
func (g GitHubUpstreamConfig) IsSidingEnabled(slug string) bool {
	if g.Enabled {
		return true
	}
	want := normalizeSidingKey(slug)
	if want == "" {
		return false
	}
	for _, s := range g.Sidings {
		if normalizeSidingKey(s) == want {
			return true
		}
	}
	return false
}

func normalizeSidingKey(slug string) string {
	return strings.ToLower(strings.TrimSpace(slug))
}

// EffectiveAllowSelfFeedback reports whether self-feedback to Flapboard is allowed (default true).
func (g GitHubUpstreamConfig) EffectiveAllowSelfFeedback() bool {
	if g.AllowSelfFeedback == nil {
		return true
	}
	return *g.AllowSelfFeedback
}

// WebAuthConfig configures optional read authentication for the embedded Web UI.
// Disabled by default for backwards compatibility on loopback setups.
type WebAuthConfig struct {
	Enabled               bool     `yaml:"enabled,omitempty"`
	CookieName            string   `yaml:"cookie_name,omitempty"`
	TrustTailscaleHeader  bool     `yaml:"trust_tailscale_header,omitempty"`
	TailscaleAllowedUsers []string `yaml:"tailscale_allowed_users,omitempty"`
	// Consumers are named human principals that sign in with a host-minted
	// browser link. They never hold server admin privileges.
	Consumers []ConsumerConfig `yaml:"consumers,omitempty"`
}

// ConsumerConfig declares one named human consumer (for example "hayley").
// Name is the normalized slug used as principal "human:<name>". Projects and
// Boundaries are optional allowlists; both empty means every hub project.
type ConsumerConfig struct {
	Name       string   `yaml:"name"`
	Projects   []string `yaml:"projects,omitempty"`
	Boundaries []string `yaml:"boundaries,omitempty"`
}

var consumerNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// NormalizeConsumers validates web_auth.consumers: names are lowercased slugs,
// unique, and never contain '.'. Projects and boundaries are trimmed and lowercased.
func NormalizeConsumers(in []ConsumerConfig) ([]ConsumerConfig, error) {
	if len(in) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]ConsumerConfig, 0, len(in))
	for _, c := range in {
		name := strings.ToLower(strings.TrimSpace(c.Name))
		if !consumerNameRe.MatchString(name) {
			return nil, fmt.Errorf("web_auth.consumers: invalid consumer name %q (want [a-z0-9][a-z0-9_-]*)", c.Name)
		}
		if seen[name] {
			return nil, fmt.Errorf("web_auth.consumers: duplicate consumer name %q", name)
		}
		seen[name] = true
		out = append(out, ConsumerConfig{
			Name:       name,
			Projects:   lowerTrimList(c.Projects),
			Boundaries: lowerTrimList(c.Boundaries),
		})
	}
	return out, nil
}

// NormalizeConsumersNameValid reports whether name is a valid consumer slug.
func NormalizeConsumersNameValid(name string) bool {
	return consumerNameRe.MatchString(name)
}

func lowerTrimList(in []string) []string {
	var out []string
	for _, v := range in {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// EffectiveCookieName returns the configured login cookie name or DefaultWebAuthCookieName.
func (w WebAuthConfig) EffectiveCookieName() string {
	if name := strings.TrimSpace(w.CookieName); name != "" {
		return name
	}
	return DefaultWebAuthCookieName
}

// RecommendedGitHubImageHosts lists the GitHub image CDNs commonly needed to render
// synced issue/PR screenshots and Dependabot badges when web_images.allowed_hosts is enabled.
var RecommendedGitHubImageHosts = []string{
	"github.com",
	"*.githubusercontent.com",
	"dependabot-badges.githubapp.com",
}

// WebImagesConfig configures opt-in external HTTPS image allowlisting in the Web UI.
// Disabled by default (empty allowed_hosts keeps img-src 'self' data:).
type WebImagesConfig struct {
	AllowedHosts []string `yaml:"allowed_hosts,omitempty"`
}

// EffectiveAllowedHosts returns the normalized, validated, deduplicated host patterns.
func (w WebImagesConfig) EffectiveAllowedHosts() []string {
	var out []string
	for _, raw := range w.AllowedHosts {
		norm, ok := NormalizeImageHostPattern(raw)
		if !ok || slices.Contains(out, norm) {
			continue
		}
		out = append(out, norm)
	}
	return out
}

// NormalizeImageHostPattern validates and normalizes a CSP image host pattern
// (e.g. "github.com", "*.githubusercontent.com", or "https://github.com/").
func NormalizeImageHostPattern(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return "", false
	}
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimSuffix(s, "/")
	if s == "" || s == "*" {
		return "", false
	}
	if strings.ContainsAny(s, " \t\r\n/\\;'\"):?#") || strings.Contains(s, ":") {
		return "", false
	}
	host := s
	if strings.HasPrefix(s, "*.") {
		host = s[2:]
	} else if strings.Contains(s, "*") {
		return "", false
	}
	if !isValidImageHostname(host) {
		return "", false
	}
	return s, true
}

func isValidImageHostname(host string) bool {
	if len(host) == 0 || len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return false
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// MatchesAllowedImageHost reports whether host matches any normalized pattern in patterns.
func MatchesAllowedImageHost(host string, patterns []string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if stripped, _, err := net.SplitHostPort(h); err == nil {
		h = stripped
	}
	for _, pat := range patterns {
		if strings.HasPrefix(pat, "*.") {
			suffix := pat[1:] // ".domain.tld"
			if len(h) > len(suffix) && strings.HasSuffix(h, suffix) {
				return true
			}
			continue
		}
		if h == pat {
			return true
		}
	}
	return false
}

// TokenEntry defines a named bearer token (inline or referenced from a 0600 file).
// Project and Projects optionally bind the token to one or more project slugs;
// tokens with neither are unscoped (legacy behavior).
// AllowCrossProjectFile opts a project-bound token into filing new tickets
// (POST /v1/tickets) into other adopted projects, sidings, or inbox while
// keeping X-Actor and all read/list/search/other write endpoints bound.
type TokenEntry struct {
	Name                  string   `yaml:"name"`
	File                  string   `yaml:"file,omitempty"`
	Value                 string   `yaml:"value,omitempty"`
	Project               string   `yaml:"project,omitempty"`
	Projects              []string `yaml:"projects,omitempty"`
	AllowCrossProjectFile bool     `yaml:"allow_cross_project_file,omitempty"`
	Jail                  string   `yaml:"jail,omitempty"`
	Kind                  string   `yaml:"kind,omitempty"`
	// Bindings are approved (project, role) pairs. Legacy project/projects
	// narrow them when both are set. Absent bindings keep legacy behavior.
	Bindings []model.ProjectBinding `yaml:"bindings,omitempty"`
	// DefectVerifier lets this token attest external defect reproductions.
	DefectVerifier bool `yaml:"defect_verifier,omitempty"`
	// TrustChanger lets this token change ticket and comment trust (policy action trust:change).
	// Host-only opt-in; absent or false keeps the default require-human gate.
	TrustChanger bool `yaml:"trust_changer,omitempty" json:"trust_changer,omitempty"`
	// Provenance optionally stamps a default provenance string (e.g. "mobile:voice")
	// on tickets and comments created with this token.
	Provenance string `yaml:"provenance,omitempty" json:"provenance,omitempty"`
	// Trust optionally overrides the default trust tier ("trusted", "peer", "untrusted")
	// on tickets and comments created with this token.
	Trust string `yaml:"trust,omitempty" json:"trust,omitempty"`
	// ExternalIdentities lists the token holder's own external accounts as <adapter>:<login>.
	ExternalIdentities []string `yaml:"external_identities,omitempty"`
}

// TokenKindProxy marks the host proxy token (yolo-jail). Its requests must carry the
// workspace identity in X-Caller-Project; see docs/reference/per-token-proxy-scope.md.
const TokenKindProxy = "proxy"

// ValidTokenKind reports whether kind belongs to the closed token-kind enum: "" (unscoped
// operator token), "project", "jail", "poller", "bridge", or "proxy" (case-insensitive).
// Any other value is a typo that must fail closed instead of becoming an unscoped bearer token.
func ValidTokenKind(kind string) bool {
	switch strings.ToLower(kind) {
	case "", "project", "jail", "poller", "bridge", TokenKindProxy:
		return true
	}
	return false
}

// IsProxyKind reports whether a token kind is TokenKindProxy.
func IsProxyKind(kind string) bool {
	return strings.EqualFold(strings.TrimSpace(kind), TokenKindProxy)
}

// Scoped reports whether the token entry sets project, projects, or bindings.
func (e TokenEntry) Scoped() bool {
	return strings.TrimSpace(e.Project) != "" || len(e.Projects) > 0 || len(e.Bindings) > 0
}

// legacyProjects returns the normalized legacy project/projects list.
func (e TokenEntry) legacyProjects() []string {
	var out []string
	for _, raw := range append([]string{e.Project}, e.Projects...) {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "" || slices.Contains(out, p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// NormalizedBindings validates and canonicalizes the token's bindings. When
// legacy project/projects are also set they act as a narrowing cap; an empty
// intersection is an error. It returns nil when the token has no bindings.
func (e TokenEntry) NormalizedBindings() ([]model.ProjectBinding, error) {
	if len(e.Bindings) == 0 {
		return nil, nil
	}
	nb, err := model.NormalizeProjectBindings(e.Bindings)
	if err != nil {
		return nil, fmt.Errorf("token %q: %w", e.Name, err)
	}
	legacy := e.legacyProjects()
	if len(legacy) == 0 {
		return nb, nil
	}
	var kept []model.ProjectBinding
	for _, b := range nb {
		if slices.Contains(legacy, b.Project) {
			kept = append(kept, b)
		}
	}
	if len(kept) == 0 {
		return nil, fmt.Errorf("token %q: bindings have no project in the legacy project/projects list", e.Name)
	}
	return kept, nil
}

// BoundProjects returns the token's normalized (lowercase, trimmed, deduplicated)
// bound project slugs, or nil when the token is unscoped. Bindings, when set,
// define the bound projects (narrowed by legacy project/projects).
func (e TokenEntry) BoundProjects() []string {
	if len(e.Bindings) > 0 {
		nb, err := e.NormalizedBindings()
		if err != nil {
			return nil
		}
		var out []string
		for _, b := range nb {
			if !slices.Contains(out, b.Project) {
				out = append(out, b.Project)
			}
		}
		return out
	}
	var out []string
	for _, raw := range append([]string{e.Project}, e.Projects...) {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "" || slices.Contains(out, p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// ResolvedToken is a resolved bearer token value with its optional bound project slugs (nil = unscoped).
type ResolvedToken struct {
	Name                  string
	Value                 string
	Projects              []string
	AllowCrossProjectFile bool
	Jail                  string
	Kind                  string
	// Bindings are the canonical approved (project, role) pairs (nil = none).
	Bindings []model.ProjectBinding
	// DefectVerifier and ExternalIdentities mirror the token entry's operator declarations.
	DefectVerifier     bool
	TrustChanger       bool
	Provenance         string
	Trust              string
	ExternalIdentities []string
}

// ValidateTokens checks token entry scope fields (slug format and allow_projects membership).
func (c *Config) ValidateTokens() error {
	if c == nil {
		return nil
	}
	for _, e := range c.Tokens {
		if !ValidTokenKind(e.Kind) {
			return fmt.Errorf("token %q: unknown kind %q (valid: \"\", project, jail, poller, bridge, proxy)", e.Name, e.Kind)
		}
		if _, err := NormalizeExternalIdentities(e.ExternalIdentities); err != nil {
			return fmt.Errorf("token %q: %w", e.Name, err)
		}
		if strings.TrimSpace(e.Trust) != "" {
			if _, err := model.NormalizeTrust(e.Trust); err != nil {
				return fmt.Errorf("token %q: %w", e.Name, err)
			}
		}
	}
	for _, e := range c.Tokens {
		if IsProxyKind(e.Kind) {
			if err := validateProxyToken(e); err != nil {
				return err
			}
			continue
		}
		if len(e.Bindings) > 0 {
			if strings.TrimSpace(e.Name) == "" {
				return fmt.Errorf("token with bindings must have a non-empty name")
			}
			nb, err := e.NormalizedBindings()
			if err != nil {
				return err
			}
			for _, b := range nb {
				if err := c.ValidateProject(b.Project); err != nil {
					return fmt.Errorf("token %q: %w", e.Name, err)
				}
			}
			continue
		}
		if !e.Scoped() {
			continue
		}
		bound := e.BoundProjects()
		if len(bound) == 0 {
			return fmt.Errorf("token %q: project/projects must contain at least one non-empty slug", e.Name)
		}
		for _, p := range bound {
			if err := c.ValidateProject(p); err != nil {
				return fmt.Errorf("token %q: %w", e.Name, err)
			}
		}
	}
	return nil
}

// validateProxyToken checks a kind: proxy entry. Its optional project/projects list
// caps which workspace identities the proxy may assert; it is slug-checked only, so
// any valid slug is allowed without allow_projects. jail, bindings, and
// allow_cross_project_file select a different principal or scope and are refused.
func validateProxyToken(e TokenEntry) error {
	if strings.TrimSpace(e.Jail) != "" || len(e.Bindings) > 0 || e.AllowCrossProjectFile {
		return fmt.Errorf("token %q: kind %q cannot be combined with jail, bindings, or allow_cross_project_file", e.Name, TokenKindProxy)
	}
	for _, p := range e.legacyProjects() {
		if err := model.ValidateProjectSlug(p); err != nil {
			return fmt.Errorf("token %q: %w", e.Name, err)
		}
	}
	return nil
}

// ProjectConfig holds optional per-project overrides such as custom ticket kinds and link targets.
type ProjectConfig struct {
	Kinds         []string `yaml:"kinds,omitempty"`
	VantageURL    string   `yaml:"vantage_url,omitempty"`
	DefaultBranch string   `yaml:"default_branch,omitempty"`
}

func xdgFlapboardDir(envVar string, fallbackSubdirs ...string) (string, error) {
	base := os.Getenv(envVar)
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(append([]string{home}, fallbackSubdirs...)...)
	}
	return filepath.Join(base, "flapboard"), nil
}

// HumanTokenPath returns the host-only human.token path alongside configPath
// (falling back to DefaultConfigPath()'s directory when configPath is empty).
func HumanTokenPath(configPath string) string {
	trimmed := strings.TrimSpace(configPath)
	if trimmed == "" {
		defCfg, err := DefaultConfigPath()
		if err != nil {
			return DefaultHumanTokenFile
		}
		trimmed = defCfg
	}
	return filepath.Join(filepath.Dir(trimmed), DefaultHumanTokenFile)
}

// LoadHumanToken reads and trims the host-only human.token file at path.
func LoadHumanToken(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read human token %s: %w (run 'flapboard serve' on the host to initialize it)", path, err)
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", fmt.Errorf("human token %s is empty", path)
	}
	return tok, nil
}

// EnsureHumanToken reads an existing non-empty human.token at path, or creates it
// atomically with 32 random bytes (hex-encoded, mode 0600) in a 0700 parent directory.
func EnsureHumanToken(path string) (string, error) {
	if raw, err := os.ReadFile(path); err == nil {
		if tok := strings.TrimSpace(string(raw)); tok != "" {
			return tok, nil
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("read human token %s: %w", path, err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create human token dir %s: %w", dir, err)
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate human token: %w", err)
	}
	tok := hex.EncodeToString(buf)

	tmp, err := os.CreateTemp(dir, ".human.token-*")
	if err != nil {
		return "", fmt.Errorf("create temp human token: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("chmod temp human token: %w", err)
	}
	if _, err := tmp.WriteString(tok + "\n"); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("write temp human token: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", fmt.Errorf("fsync temp human token: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp human token: %w", err)
	}
	// os.Link publishes the token only if path is still absent, so a concurrent creator
	// is never overwritten (rename would silently replace it: a TOCTOU window).
	if err := os.Link(tmpName, path); err != nil {
		if errors.Is(err, fs.ErrExist) {
			raw, rerr := os.ReadFile(path)
			if rerr == nil {
				if existing := strings.TrimSpace(string(raw)); existing != "" {
					return existing, nil
				}
			}
			return "", fmt.Errorf("human token %s was created concurrently but is unreadable: %v", path, rerr)
		}
		return "", fmt.Errorf("publish human token %s: %w", path, err)
	}
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return tok, nil
}

// DefaultConfigPath returns ~/.config/flapboard/config.yaml (respecting XDG_CONFIG_HOME).
func DefaultConfigPath() (string, error) {
	dir, err := xdgFlapboardDir("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "config.yaml"), nil
}

// DefaultDataDir returns ~/.local/share/flapboard (respecting XDG_DATA_HOME).
func DefaultDataDir() (string, error) {
	return xdgFlapboardDir("XDG_DATA_HOME", ".local", "share")
}

// DefaultStateDir returns ~/.local/state/flapboard (respecting XDG_STATE_HOME).
func DefaultStateDir() (string, error) {
	return xdgFlapboardDir("XDG_STATE_HOME", ".local", "state")
}

// DefaultStoreDir returns ~/.local/share/flapboard/store (respecting XDG_DATA_HOME).
func DefaultStoreDir() (string, error) {
	dataDir, err := DefaultDataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dataDir, "store"), nil
}

// DefaultDBPath returns the default SQLite database path.
// If a legacy database file exists at <DefaultDataDir>/flapboard.db, it returns
// that path for backwards compatibility; otherwise it returns <DefaultStateDir>/flapboard.db.
func DefaultDBPath() (string, error) {
	dataDir, err := DefaultDataDir()
	if err != nil {
		return "", err
	}
	legacyPath := filepath.Join(dataDir, "flapboard.db")
	if info, err := os.Stat(legacyPath); err == nil && !info.IsDir() {
		return legacyPath, nil
	}
	stateDir, err := DefaultStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(stateDir, "flapboard.db"), nil
}

// Init creates config.yaml, store directory, and an initial 0600 bearer token file.
// Returns the config, the generated token string (if newly created), and the token file path.
func Init(configPath, storeDir, dbPath, bindAddr string) (*Config, string, string, error) {
	if configPath == "" {
		var err error
		configPath, err = DefaultConfigPath()
		if err != nil {
			return nil, "", "", err
		}
	}
	cfgDir := filepath.Dir(configPath)
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		return nil, "", "", fmt.Errorf("create config dir: %w", err)
	}

	if storeDir == "" {
		var err error
		storeDir, err = DefaultStoreDir()
		if err != nil {
			return nil, "", "", err
		}
	}
	if dbPath == "" {
		var err error
		dbPath, err = DefaultDBPath()
		if err != nil {
			return nil, "", "", err
		}
	}
	if bindAddr == "" {
		bindAddr = DefaultBindAddr
	}

	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		return nil, "", "", fmt.Errorf("create store dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, "", "", fmt.Errorf("create db dir: %w", err)
	}

	tokenPath := filepath.Join(cfgDir, "token")
	var tokenVal string
	if existing, err := os.ReadFile(tokenPath); err == nil && strings.TrimSpace(string(existing)) != "" {
		tokenVal = strings.TrimSpace(string(existing))
	} else {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return nil, "", "", fmt.Errorf("generate token: %w", err)
		}
		tokenVal = "fb_" + hex.EncodeToString(buf)
		if err := os.WriteFile(tokenPath, []byte(tokenVal+"\n"), 0o600); err != nil {
			return nil, "", "", fmt.Errorf("write token file: %w", err)
		}
	}

	cfg := &Config{
		BindAddr: bindAddr,
		StoreDir: storeDir,
		DBPath:   dbPath,
		Tokens: []TokenEntry{
			{Name: "default", File: filepath.Base(tokenPath)},
		},
	}

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		raw, err := yaml.Marshal(cfg)
		if err != nil {
			return nil, "", "", fmt.Errorf("marshal config: %w", err)
		}
		if err := os.WriteFile(configPath, raw, 0o600); err != nil {
			return nil, "", "", fmt.Errorf("write config: %w", err)
		}
	} else {
		loaded, err := Load(configPath)
		if err != nil {
			return nil, "", "", err
		}
		cfg = loaded
	}

	return cfg, tokenVal, tokenPath, nil
}

// Load reads and resolves a Config from configPath.
func Load(configPath string) (*Config, error) {
	if configPath == "" {
		var err error
		configPath, err = DefaultConfigPath()
		if err != nil {
			return nil, err
		}
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", configPath, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", configPath, err)
	}
	if err := ValidateExternalDefaults(cfg.Policy.ExternalDefaults); err != nil {
		return nil, fmt.Errorf("config %s: policy.external_defaults: %w", configPath, err)
	}
	for i := range cfg.Tokens {
		ids, err := NormalizeExternalIdentities(cfg.Tokens[i].ExternalIdentities)
		if err != nil {
			return nil, fmt.Errorf("config %s: token %q: %w", configPath, cfg.Tokens[i].Name, err)
		}
		cfg.Tokens[i].ExternalIdentities = ids
	}
	cfg.ClientURL = strings.TrimSpace(cfg.ClientURL)
	cfg.WebAuth.CookieName = strings.TrimSpace(cfg.WebAuth.CookieName)
	if len(cfg.WebAuth.TailscaleAllowedUsers) > 0 {
		cleaned := make([]string, 0, len(cfg.WebAuth.TailscaleAllowedUsers))
		for _, u := range cfg.WebAuth.TailscaleAllowedUsers {
			if trimmed := strings.TrimSpace(u); trimmed != "" {
				cleaned = append(cleaned, trimmed)
			}
		}
		cfg.WebAuth.TailscaleAllowedUsers = cleaned
	}
	consumers, err := NormalizeConsumers(cfg.WebAuth.Consumers)
	if err != nil {
		return nil, err
	}
	cfg.WebAuth.Consumers = consumers
	cfgDirForBridges := filepath.Dir(configPath)
	bridges, err := NormalizeBridges(cfg.Bridges, cfgDirForBridges)
	if err != nil {
		return nil, err
	}
	cfg.Bridges = bridges
	if cfg.BindAddr == "" {
		cfg.BindAddr = cfg.EffectiveBindAddrs()[0]
	}
	cfgDir := filepath.Dir(configPath)
	cfg.StoreDir = strings.TrimSpace(cfg.StoreDir)
	cfg.DBPath = strings.TrimSpace(cfg.DBPath)
	if cfg.StoreDir != "" && !filepath.IsAbs(cfg.StoreDir) {
		cfg.StoreDir = filepath.Join(cfgDir, cfg.StoreDir)
	}
	if cfg.DBPath == "" {
		var err error
		cfg.DBPath, err = DefaultDBPath()
		if err != nil {
			return nil, err
		}
	} else if !filepath.IsAbs(cfg.DBPath) {
		cfg.DBPath = filepath.Join(cfgDir, cfg.DBPath)
	}
	for i := range cfg.Tokens {
		if cfg.Tokens[i].File != "" && !filepath.IsAbs(cfg.Tokens[i].File) {
			cfg.Tokens[i].File = filepath.Join(cfgDir, cfg.Tokens[i].File)
		}
	}
	return &cfg, nil
}

// EnableGitHubUpstream atomically sets github_upstream.enabled: true in configPath
// via temp-file + rename (0600) while preserving existing fields and comments, then
// reloads and returns the updated Config.
func EnableGitHubUpstream(configPath string) (*Config, error) {
	return editGitHubUpstream(configPath, func(gu *yaml.Node) error {
		setYAMLScalar(gu, "enabled", "!!bool", "true")
		return nil
	})
}

// DisableGitHubUpstream atomically sets github_upstream.enabled: false in configPath,
// preserving every other key. Per-siding opt-ins in github_upstream.sidings are untouched.
func DisableGitHubUpstream(configPath string) (*Config, error) {
	return editGitHubUpstream(configPath, func(gu *yaml.Node) error {
		setYAMLScalar(gu, "enabled", "!!bool", "false")
		return nil
	})
}

// EnableGitHubUpstreamSiding atomically adds slug to github_upstream.sidings in configPath.
// Adding a slug that is already present is a no-op.
func EnableGitHubUpstreamSiding(configPath, slug string) (*Config, error) {
	key, err := normalizeSidingSlug(slug)
	if err != nil {
		return nil, err
	}
	return editGitHubUpstream(configPath, func(gu *yaml.Node) error {
		return addSidingYAML(gu, key)
	})
}

// DisableGitHubUpstreamSiding atomically removes slug from github_upstream.sidings in configPath.
// It does not change the legacy global github_upstream.enabled flag.
func DisableGitHubUpstreamSiding(configPath, slug string) (*Config, error) {
	key, err := normalizeSidingSlug(slug)
	if err != nil {
		return nil, err
	}
	return editGitHubUpstream(configPath, func(gu *yaml.Node) error {
		return removeSidingYAML(gu, key)
	})
}

func normalizeSidingSlug(slug string) (string, error) {
	key := normalizeSidingKey(slug)
	if err := model.ValidateProjectSlug(key); err != nil {
		return "", fmt.Errorf("invalid siding slug %q: %w", slug, err)
	}
	return key, nil
}

// githubUpstreamEditMu serializes editGitHubUpstream read-modify-write cycles.
var githubUpstreamEditMu sync.Mutex

// editGitHubUpstream loads configPath as a YAML document, applies edit to its
// github_upstream mapping (creating it when absent), and atomically rewrites the file.
func editGitHubUpstream(configPath string, edit func(gu *yaml.Node) error) (*Config, error) {
	// Serialize read-modify-write cycles so concurrent upstream edits cannot lose each other's update.
	githubUpstreamEditMu.Lock()
	defer githubUpstreamEditMu.Unlock()
	if configPath == "" {
		var err error
		configPath, err = DefaultConfigPath()
		if err != nil {
			return nil, err
		}
	}
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", configPath, err)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", configPath, err)
	}

	if doc.Kind == 0 {
		doc = yaml.Node{
			Kind: yaml.DocumentNode,
			Content: []*yaml.Node{
				{Kind: yaml.MappingNode},
			},
		}
	} else if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, fmt.Errorf("parse config %s: unexpected YAML document structure", configPath)
	}

	root := doc.Content[0]
	if root.Kind == yaml.ScalarNode && root.Tag == "!!null" {
		root.Kind = yaml.MappingNode
		root.Tag = "!!map"
		root.Value = ""
		root.Content = nil
	} else if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("parse config %s: top-level YAML value must be a mapping", configPath)
	}

	var guNode *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "github_upstream" {
			guNode = root.Content[i+1]
			break
		}
	}
	if guNode == nil {
		guNode = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		root.Content = append(root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "github_upstream"},
			guNode,
		)
	} else if guNode.Kind == yaml.ScalarNode && guNode.Tag == "!!null" {
		guNode.Kind = yaml.MappingNode
		guNode.Tag = "!!map"
		guNode.Value = ""
		guNode.Content = nil
		guNode.Alias = nil
	} else if guNode.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("parse config %s: github_upstream must be a mapping", configPath)
	}

	if err := edit(guNode); err != nil {
		return nil, fmt.Errorf("update github_upstream in %s: %w", configPath, err)
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, fmt.Errorf("encode config %s: %w", configPath, err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("close yaml encoder for %s: %w", configPath, err)
	}

	if err := writeFileAtomic(configPath, buf.Bytes(), 0o600); err != nil {
		return nil, fmt.Errorf("write config %s: %w", configPath, err)
	}
	return Load(configPath)
}

// setYAMLScalar sets mapping key to a scalar value, appending the key when absent.
func setYAMLScalar(m *yaml.Node, key, tag, value string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			val := m.Content[i+1]
			val.Kind = yaml.ScalarNode
			val.Tag = tag
			val.Value = value
			val.Style = 0
			val.Content = nil
			val.Alias = nil
			return
		}
	}
	m.Content = append(m.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		&yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: value},
	)
}

// sidingsSeqYAML returns the sidings sequence node in m, creating it when absent or null.
func sidingsSeqYAML(m *yaml.Node) (*yaml.Node, error) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != "sidings" {
			continue
		}
		val := m.Content[i+1]
		if val.Kind == yaml.ScalarNode && val.Tag == "!!null" {
			val.Kind = yaml.SequenceNode
			val.Tag = "!!seq"
			val.Value = ""
			val.Content = nil
		}
		if val.Kind != yaml.SequenceNode {
			return nil, errors.New("sidings must be a sequence")
		}
		return val, nil
	}
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "sidings"}, seq)
	return seq, nil
}

func addSidingYAML(m *yaml.Node, key string) error {
	seq, err := sidingsSeqYAML(m)
	if err != nil {
		return err
	}
	for _, item := range seq.Content {
		if normalizeSidingKey(item.Value) == key {
			return nil
		}
	}
	seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key})
	return nil
}

func removeSidingYAML(m *yaml.Node, key string) error {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != "sidings" {
			continue
		}
		seq, err := sidingsSeqYAML(m)
		if err != nil {
			return err
		}
		kept := seq.Content[:0]
		for _, item := range seq.Content {
			if normalizeSidingKey(item.Value) != key {
				kept = append(kept, item)
			}
		}
		seq.Content = kept
		if len(kept) == 0 {
			// Drop an emptied list so the file keeps no stray `sidings: []`.
			m.Content = append(m.Content[:i], m.Content[i+2:]...)
		}
		return nil
	}
	return nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	cleanup = false
	return nil
}

// EffectiveBindAddrs returns the configured bind addresses in priority order:
// non-empty BindAddrs (trimmed and deduplicated), else BindAddr, else DefaultBindAddr.
func (c *Config) EffectiveBindAddrs() []string {
	if c != nil && len(c.BindAddrs) > 0 {
		seen := make(map[string]struct{}, len(c.BindAddrs))
		out := make([]string, 0, len(c.BindAddrs))
		for _, raw := range c.BindAddrs {
			addr := strings.TrimSpace(raw)
			if addr == "" {
				continue
			}
			if _, ok := seen[addr]; ok {
				continue
			}
			seen[addr] = struct{}{}
			out = append(out, addr)
		}
		if len(out) > 0 {
			return out
		}
	}
	if c != nil {
		if addr := strings.TrimSpace(c.BindAddr); addr != "" {
			return []string{addr}
		}
	}
	return []string{DefaultBindAddr}
}

// AllowedKinds returns the allowed ticket kinds for project (custom override or DefaultKinds).
func (c *Config) AllowedKinds(project string) []string {
	if c != nil && c.Projects != nil {
		if pc, ok := c.Projects[project]; ok && len(pc.Kinds) > 0 {
			return pc.Kinds
		}
	}
	return model.DefaultKinds
}

// ValidateKind checks whether kind is permitted for project.
func (c *Config) ValidateKind(project, kind string) error {
	allowed := c.AllowedKinds(project)
	if !slices.Contains(allowed, kind) {
		return fmt.Errorf("invalid kind %q for project %q (allowed: %s)", kind, project, strings.Join(allowed, ", "))
	}
	return nil
}

// ValidateProject checks slug format and optional allow_projects list.
func (c *Config) ValidateProject(project string) error {
	if err := model.ValidateProjectSlug(project); err != nil {
		return err
	}
	if c != nil && len(c.AllowProjects) > 0 && !slices.Contains(c.AllowProjects, project) {
		return fmt.Errorf("project %q is not in allow_projects", project)
	}
	return nil
}

// ResolveTokens loads all configured bearer token values (from inline values and files).
func (c *Config) ResolveTokens() ([]string, error) {
	resolved, err := c.ResolveTokenScopes()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(resolved))
	for _, t := range resolved {
		out = append(out, t.Value)
	}
	return out, nil
}

// ResolveTokenScopes loads all configured bearer token values together with their bound projects.
func (c *Config) ResolveTokenScopes() ([]ResolvedToken, error) {
	if err := c.ValidateTokens(); err != nil {
		return nil, err
	}
	var out []ResolvedToken
	for _, entry := range c.Tokens {
		bound := entry.BoundProjects()
		bindings, err := entry.NormalizedBindings()
		if err != nil {
			return nil, err
		}
		identities, err := NormalizeExternalIdentities(entry.ExternalIdentities)
		if err != nil {
			return nil, fmt.Errorf("token %q: %w", entry.Name, err)
		}
		prov := strings.TrimSpace(entry.Provenance)
		trust := ""
		if strings.TrimSpace(entry.Trust) != "" {
			trust, err = model.NormalizeTrust(entry.Trust)
			if err != nil {
				return nil, fmt.Errorf("token %q: %w", entry.Name, err)
			}
		}
		if entry.Value != "" {
			if v := strings.TrimSpace(entry.Value); v != "" {
				out = append(out, ResolvedToken{
					Name:                  entry.Name,
					Value:                 v,
					Projects:              bound,
					AllowCrossProjectFile: entry.AllowCrossProjectFile,
					Jail:                  strings.TrimSpace(entry.Jail),
					Kind:                  strings.ToLower(strings.TrimSpace(entry.Kind)),
					Bindings:              bindings,
					DefectVerifier:        entry.DefectVerifier,
					TrustChanger:          entry.TrustChanger,
					Provenance:            prov,
					Trust:                 trust,
					ExternalIdentities:    identities,
				})
			}
		}
		if entry.File != "" {
			b, err := os.ReadFile(entry.File)
			if err != nil {
				return nil, fmt.Errorf("read token %q (%s): %w", entry.Name, entry.File, err)
			}
			if v := strings.TrimSpace(string(b)); v != "" {
				out = append(out, ResolvedToken{
					Name:                  entry.Name,
					Value:                 v,
					Projects:              bound,
					AllowCrossProjectFile: entry.AllowCrossProjectFile,
					Jail:                  strings.TrimSpace(entry.Jail),
					Kind:                  strings.ToLower(strings.TrimSpace(entry.Kind)),
					Bindings:              bindings,
					DefectVerifier:        entry.DefectVerifier,
					TrustChanger:          entry.TrustChanger,
					Provenance:            prov,
					Trust:                 trust,
					ExternalIdentities:    identities,
				})
			}
		}
	}
	return out, nil
}

// MatchTokenScope performs constant-time comparison of candidate against tokens
// (checking all entries) and returns the matching ResolvedToken.
func MatchTokenScope(candidate string, tokens []ResolvedToken) (ResolvedToken, bool) {
	var found ResolvedToken
	ok := false
	if candidate == "" {
		return found, false
	}
	cb := []byte(candidate)
	for _, t := range tokens {
		if subtle.ConstantTimeCompare(cb, []byte(t.Value)) == 1 && !ok {
			found, ok = t, true
		}
	}
	return found, ok
}

// MatchToken performs constant-time comparison of candidate against validTokens.
func MatchToken(candidate string, validTokens []string) bool {
	if candidate == "" {
		return false
	}
	cb := []byte(candidate)
	for _, vt := range validTokens {
		if subtle.ConstantTimeCompare(cb, []byte(vt)) == 1 {
			return true
		}
	}
	return false
}

// HostAllowlist validates HTTP Host headers against loopback, configured bind/client hosts,
// and optional config.yaml allowed_hosts entries to prevent DNS rebinding.
type HostAllowlist struct {
	hosts     map[string]struct{}
	hostPorts map[string]struct{}
}

// BuildHostAllowlist compiles the Host header allowlist for c (safe on nil Config).
func (c *Config) BuildHostAllowlist() *HostAllowlist {
	al := &HostAllowlist{
		hosts: map[string]struct{}{
			"localhost":                {},
			"127.0.0.1":                {},
			"::1":                      {},
			"host.containers.internal": {},
			"host.docker.internal":     {},
		},
		hostPorts: make(map[string]struct{}),
	}
	if c == nil {
		return al
	}

	addBindAddr := func(addr string) {
		addr = strings.TrimSpace(addr)
		if addr == "" {
			return
		}
		if h, _, err := net.SplitHostPort(addr); err == nil {
			al.addHost(h)
			return
		}
		al.addHost(strings.TrimSuffix(strings.TrimPrefix(addr, "["), "]"))
	}

	for _, addr := range c.EffectiveBindAddrs() {
		addBindAddr(addr)
	}
	addBindAddr(c.BindAddr)

	if uStr := strings.TrimSpace(c.ClientURL); uStr != "" {
		if u, err := url.Parse(uStr); err == nil && u.Hostname() != "" {
			al.addHost(u.Hostname())
		}
	}

	for _, raw := range c.AllowedHosts {
		al.addEntry(raw)
	}
	return al
}

func (al *HostAllowlist) addHost(raw string) {
	h := strings.ToLower(strings.TrimSpace(raw))
	if h == "" {
		return
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsUnspecified() {
		return
	}
	al.hosts[h] = struct{}{}
}

func (al *HostAllowlist) addEntry(raw string) {
	entry := strings.TrimSpace(raw)
	if entry == "" {
		return
	}
	if strings.HasPrefix(entry, "[") {
		end := strings.IndexByte(entry, ']')
		if end <= 1 {
			return
		}
		if end == len(entry)-1 {
			al.addHost(entry[1:end])
			return
		}
		h, p, err := net.SplitHostPort(entry)
		if err == nil && h != "" && isValidPort(p) {
			if ip := net.ParseIP(h); ip != nil && ip.IsUnspecified() {
				return
			}
			al.hostPorts[net.JoinHostPort(strings.ToLower(h), p)] = struct{}{}
		}
		return
	}
	if ip := net.ParseIP(entry); ip != nil {
		al.addHost(entry)
		return
	}
	if strings.Contains(entry, ":") {
		h, p, err := net.SplitHostPort(entry)
		if err == nil && h != "" && isValidPort(p) {
			if ip := net.ParseIP(h); ip != nil && ip.IsUnspecified() {
				return
			}
			al.hostPorts[net.JoinHostPort(strings.ToLower(h), p)] = struct{}{}
		}
		return
	}
	al.addHost(entry)
}

// IsAllowed reports whether the HTTP Host header value is permitted by the allowlist.
func (al *HostAllowlist) IsAllowed(rawHost string) bool {
	if al == nil {
		return false
	}
	hostname, port, ok := ParseHTTPHost(rawHost)
	if !ok {
		return false
	}
	if _, exists := al.hosts[hostname]; exists {
		return true
	}
	if port != "" {
		if _, exists := al.hostPorts[net.JoinHostPort(hostname, port)]; exists {
			return true
		}
	}
	return false
}

// ParseHTTPHost validates and splits an HTTP Host header into lowercase hostname and optional port.
func ParseHTTPHost(rawHost string) (hostname string, port string, ok bool) {
	if rawHost == "" || strings.TrimSpace(rawHost) != rawHost {
		return "", "", false
	}
	if strings.ContainsAny(rawHost, " \t\r\n/\\@?#") {
		return "", "", false
	}
	if strings.HasPrefix(rawHost, "[") {
		end := strings.IndexByte(rawHost, ']')
		if end <= 1 {
			return "", "", false
		}
		if end == len(rawHost)-1 {
			h := rawHost[1:end]
			if net.ParseIP(h) == nil {
				return "", "", false
			}
			return strings.ToLower(h), "", true
		}
		if rawHost[end+1] != ':' {
			return "", "", false
		}
		h, p, err := net.SplitHostPort(rawHost)
		if err != nil || h == "" || !isValidPort(p) || net.ParseIP(h) == nil {
			return "", "", false
		}
		return strings.ToLower(h), p, true
	}
	if strings.Contains(rawHost, ":") {
		h, p, err := net.SplitHostPort(rawHost)
		if err != nil || h == "" || !isValidPort(p) {
			return "", "", false
		}
		return strings.ToLower(h), p, true
	}
	return strings.ToLower(rawHost), "", true
}

func isValidPort(p string) bool {
	if len(p) == 0 || len(p) > 5 {
		return false
	}
	for i := 0; i < len(p); i++ {
		if p[i] < '0' || p[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535
}

// BridgeConfig declares one bounded instance-to-instance bridge to a peer hub
// (config.yaml `bridges:`). Name becomes principal "bridge:<name>". Credentials
// come from TokenFile (resolved relative to config.yaml) or inline Token.
type BridgeConfig struct {
	Name         string            `yaml:"name"`
	RemoteURL    string            `yaml:"remote_url"`
	TokenFile    string            `yaml:"token_file,omitempty"`
	Token        string            `yaml:"token,omitempty"`
	Direction    string            `yaml:"direction,omitempty"`
	TrustMode    string            `yaml:"trust_mode,omitempty"`
	Projects     []string          `yaml:"projects"`
	ProjectMap   map[string]string `yaml:"project_map,omitempty"`
	Visibilities []string          `yaml:"visibilities,omitempty"`
	Tags         []string          `yaml:"tags,omitempty"`
	// PollInterval is the optional auto-sync period (Go duration, default 60s).
	PollInterval string `yaml:"poll_interval,omitempty"`
}

// EffectivePollInterval returns the parsed bridge auto-sync interval (default 60s).
func (b BridgeConfig) EffectivePollInterval() (time.Duration, error) {
	raw := strings.TrimSpace(b.PollInterval)
	if raw == "" {
		return DefaultBridgePollInterval, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("bridge %q: invalid poll_interval %q: %w", b.Name, b.PollInterval, err)
	}
	if d <= 0 {
		return 0, fmt.Errorf("bridge %q: poll_interval must be positive (got %s)", b.Name, d)
	}
	return d, nil
}

var bridgeNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// NormalizeBridges validates and normalizes config bridges. It applies fail-closed
// defaults (direction push, trust_mode cross_trust, visibilities [public] for
// cross_trust and [public, peers] for same_trust) and resolves relative token_file
// paths against cfgDir. Empty input yields nil.
func NormalizeBridges(in []BridgeConfig, cfgDir string) ([]BridgeConfig, error) {
	if len(in) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]BridgeConfig, 0, len(in))
	for _, b := range in {
		name := strings.ToLower(strings.TrimSpace(b.Name))
		if !bridgeNameRe.MatchString(name) {
			return nil, fmt.Errorf("bridges: invalid bridge name %q (want [a-z0-9][a-z0-9_-]*)", b.Name)
		}
		if seen[name] {
			return nil, fmt.Errorf("bridges: duplicate bridge name %q", name)
		}
		seen[name] = true

		remote := strings.TrimSpace(b.RemoteURL)
		u, err := url.Parse(remote)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("bridge %q: remote_url %q must be an http:// or https:// URL", name, b.RemoteURL)
		}

		direction := strings.ToLower(strings.TrimSpace(b.Direction))
		switch direction {
		case "":
			direction = model.BridgeDirectionPush
		case model.BridgeDirectionPush, model.BridgeDirectionPull, model.BridgeDirectionBidirectional:
		default:
			return nil, fmt.Errorf("bridge %q: invalid direction %q (want push, pull, or bidirectional)", name, b.Direction)
		}

		trust := strings.ToLower(strings.TrimSpace(b.TrustMode))
		switch trust {
		case "":
			trust = model.BridgeTrustCross
		case model.BridgeTrustSame, model.BridgeTrustCross:
		default:
			return nil, fmt.Errorf("bridge %q: invalid trust_mode %q (want same_trust or cross_trust)", name, b.TrustMode)
		}

		projects := lowerTrimList(b.Projects)
		if len(projects) == 0 {
			return nil, fmt.Errorf("bridge %q: projects allowlist must be non-empty", name)
		}

		var projectMap map[string]string
		for local, remoteSlug := range b.ProjectMap {
			l := strings.ToLower(strings.TrimSpace(local))
			r := strings.ToLower(strings.TrimSpace(remoteSlug))
			if l == "" || r == "" {
				return nil, fmt.Errorf("bridge %q: project_map entries must be non-empty slugs", name)
			}
			if projectMap == nil {
				projectMap = make(map[string]string, len(b.ProjectMap))
			}
			projectMap[l] = r
		}

		visibilities := lowerTrimList(b.Visibilities)
		if len(visibilities) == 0 {
			if trust == model.BridgeTrustSame {
				visibilities = []string{model.VisibilityPublic, model.VisibilityPeers}
			} else {
				visibilities = []string{model.VisibilityPublic}
			}
		}
		for _, v := range visibilities {
			if v == model.VisibilityPrivate {
				return nil, fmt.Errorf("bridge %q: visibility %q can never cross a bridge", name, v)
			}
			if v != model.VisibilityPublic && v != model.VisibilityPeers {
				return nil, fmt.Errorf("bridge %q: invalid visibility %q (want public or peers)", name, v)
			}
		}

		pollInterval := strings.TrimSpace(b.PollInterval)
		if pollInterval != "" {
			if _, err := (BridgeConfig{Name: name, PollInterval: pollInterval}).EffectivePollInterval(); err != nil {
				return nil, err
			}
		}

		tokenFile := strings.TrimSpace(b.TokenFile)
		if tokenFile != "" && !filepath.IsAbs(tokenFile) {
			tokenFile = filepath.Join(cfgDir, tokenFile)
		}

		out = append(out, BridgeConfig{
			Name:         name,
			RemoteURL:    remote,
			TokenFile:    tokenFile,
			Token:        strings.TrimSpace(b.Token),
			Direction:    direction,
			TrustMode:    trust,
			Projects:     projects,
			ProjectMap:   projectMap,
			Visibilities: visibilities,
			Tags:         lowerTrimList(b.Tags),
			PollInterval: pollInterval,
		})
	}
	return out, nil
}

// ValidateExternalDefaults rejects unknown values for policy.external_defaults in config.yaml.
func ValidateExternalDefaults(d *model.ExternalActionDefaults) error {
	if d == nil {
		return nil
	}
	if d.Consider != "" && d.Consider != model.ConsiderAllow && d.Consider != model.ConsiderHold {
		return fmt.Errorf("consider %q must be allow or hold", d.Consider)
	}
	if d.Repair != "" && d.Repair != model.RepairVerified && d.Repair != model.RepairLabel && d.Repair != model.RepairAsk {
		return fmt.Errorf("repair %q must be verified, label or ask", d.Repair)
	}
	if d.Design != "" && d.Design != model.DesignAsk && d.Design != model.DesignAllow {
		return fmt.Errorf("design %q must be ask or allow", d.Design)
	}
	return nil
}

// NormalizeExternalIdentities lowercases and validates <adapter>:<login> identities.
func NormalizeExternalIdentities(in []string) ([]string, error) {
	var out []string
	for _, raw := range in {
		id := strings.ToLower(strings.TrimSpace(raw))
		adapter, login, ok := strings.Cut(id, ":")
		if !ok || adapter == "" || strings.TrimSpace(login) == "" {
			return nil, fmt.Errorf("external identity %q must be <adapter>:<login>", raw)
		}
		out = append(out, id)
	}
	return out, nil
}

package model

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// MaxBodyBytes caps ticket and comment Markdown bodies in v1 (256 KiB).
	MaxBodyBytes = 256 * 1024

	// InboxProject is the built-in holding queue for tickets filed without --project.
	InboxProject = "inbox"

	maxSlugWords = 5
	maxSlugChars = 36
)

// Project is the canonical metadata stored in <store>/<slug>/project.yaml.
type Project struct {
	Slug        string    `yaml:"slug" json:"slug"`
	DisplayName string    `yaml:"display_name,omitempty" json:"display_name,omitempty"`
	Description string    `yaml:"description,omitempty" json:"description,omitempty"`
	IDPrefix    string    `yaml:"id_prefix,omitempty" json:"id_prefix,omitempty"`
	Kinds       []string  `yaml:"kinds,omitempty" json:"kinds,omitempty"`
	BuiltIn     bool      `yaml:"-" json:"built_in,omitempty"`
	CreatedAt   time.Time `yaml:"created_at" json:"created_at"`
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

// DefaultKinds are allowed when a project does not configure custom kinds.
var DefaultKinds = []string{"bug", "feature", "idea", "question", "task"}

// ValidStatuses is the fixed v1 lifecycle status set.
var ValidStatuses = []string{
	"open",
	"triaged",
	"in_progress",
	"needs_info",
	"resolved",
	"closed",
	"wontfix",
}

// ValidPriorities is the fixed v1 priority set.
var ValidPriorities = []string{"low", "normal", "high", "urgent"}

// ExternalRef links a ticket to an external issue tracker (GitHub, Forgejo, Jira).
type ExternalRef struct {
	Adapter  string `yaml:"adapter,omitempty" json:"adapter,omitempty"`
	Key      string `yaml:"key,omitempty" json:"key,omitempty"`
	URL      string `yaml:"url,omitempty" json:"url,omitempty"`
	ETag     string `yaml:"etag,omitempty" json:"etag,omitempty"`
	SyncedAt string `yaml:"synced_at,omitempty" json:"synced_at,omitempty"`
}

// Ticket is the canonical work item stored in <store>/<project>/<ID>-<slug>/ticket.md.
type Ticket struct {
	ID          string            `yaml:"id" json:"id"`
	Slug        string            `yaml:"slug" json:"slug"`
	Aliases     []string          `yaml:"aliases,omitempty" json:"aliases,omitempty"`
	Project     string            `yaml:"project" json:"project"`
	Kind        string            `yaml:"kind" json:"kind"`
	Title       string            `yaml:"title" json:"title"`
	Body        string            `yaml:"-" json:"body"`
	Status      string            `yaml:"status" json:"status"`
	Priority    string            `yaml:"priority" json:"priority"`
	Labels      []string          `yaml:"labels,omitempty" json:"labels"`
	Reporter    string            `yaml:"reporter" json:"reporter"`
	Assignee    string            `yaml:"assignee,omitempty" json:"assignee,omitempty"`
	Context     map[string]string `yaml:"context,omitempty" json:"context,omitempty"`
	ExternalRef *ExternalRef      `yaml:"external_ref,omitempty" json:"external_ref,omitempty"`
	CreatedAt   time.Time         `yaml:"created_at" json:"created_at"`
	UpdatedAt   time.Time         `yaml:"updated_at" json:"updated_at"`
}

// DisplayID returns the human-readable "<ID>-<slug>" form (or ID if slug is empty).
func (t Ticket) DisplayID() string {
	if t.Slug == "" {
		return t.ID
	}
	return t.ID + "-" + t.Slug
}

// Comment is an immutable threaded reply stored under comments/<timestamp>-<ulid>.md.
type Comment struct {
	ID        string    `yaml:"id" json:"id"`
	TicketID  string    `yaml:"ticket_id" json:"ticket_id"`
	Author    string    `yaml:"author" json:"author"`
	Body      string    `yaml:"-" json:"body"`
	CreatedAt time.Time `yaml:"created_at" json:"created_at"`
}

// TicketDetail bundles a ticket with its chronological comments.
type TicketDetail struct {
	Ticket
	DisplayID string    `json:"display_id"`
	Comments  []Comment `json:"comments"`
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
	Seq       int64          `json:"seq"`
	Epoch     string         `json:"epoch"`
	Type      string         `json:"type"`
	Project   string         `json:"project"`
	TicketID  string         `json:"ticket_id"`
	DisplayID string         `json:"display_id,omitempty"`
	Status    string         `json:"status,omitempty"`
	Kind      string         `json:"kind,omitempty"`
	Actor     string         `json:"actor"`
	Timestamp time.Time      `json:"timestamp"`
	Payload   map[string]any `json:"payload,omitempty"`
}

// Cursor returns the resumable "<epoch>:<seq>" cursor string.
func (e Event) Cursor() string {
	return fmt.Sprintf("%s:%d", e.Epoch, e.Seq)
}

var (
	projectSlugRe = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$`)
	ticketIDRe    = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]*(?:-[A-Za-z][A-Za-z0-9]*)*)-([0-9]+)(?:-.*)?$`)
	nonAlnumRe    = regexp.MustCompile(`[^a-z0-9]+`)
)

// ValidateProjectSlug checks that project is a lowercase slug (e.g. "tillr", "yolo-jail").
func ValidateProjectSlug(project string) error {
	if !projectSlugRe.MatchString(project) {
		return fmt.Errorf("invalid project slug %q: must be lowercase alphanumeric segments starting with a letter", project)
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
		return fmt.Errorf("invalid id_prefix %q: must be alphanumeric segments starting with a letter", prefix)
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

// Slugify derives a compact kebab-case slug from a ticket title (max ~5 words / 36 chars).
func Slugify(title string) string {
	s := strings.ToLower(strings.TrimSpace(title))
	s = nonAlnumRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if s == "" {
		return "ticket"
	}
	parts := strings.Split(s, "-")
	if len(parts) > maxSlugWords {
		parts = parts[:maxSlugWords]
	}
	out := strings.Join(parts, "-")
	if len(out) > maxSlugChars {
		out = strings.TrimRight(out[:maxSlugChars], "-")
	}
	if out == "" {
		return "ticket"
	}
	return out
}

// IsValidStatus reports whether s is a valid v1 ticket status.
func IsValidStatus(s string) bool {
	return slices.Contains(ValidStatuses, s)
}

// IsValidPriority reports whether p is a valid v1 ticket priority.
func IsValidPriority(p string) bool {
	return slices.Contains(ValidPriorities, p)
}

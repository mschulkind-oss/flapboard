//go:build !bridge_only

package model

import (
	"time"

	"gopkg.in/yaml.v3"
)

// Ticket is the canonical work item stored in <store>/<project>/<ID>-<slug>/ticket.md.
type Ticket struct {
	ID               string               `yaml:"id" json:"id"`
	Slug             string               `yaml:"slug" json:"slug"`
	Aliases          []string             `yaml:"aliases,omitempty" json:"aliases,omitempty"`
	Project          string               `yaml:"project" json:"project"`
	Kind             string               `yaml:"kind" json:"kind"`
	Title            string               `yaml:"title" json:"title"`
	Body             string               `yaml:"-" json:"body"`
	Status           string               `yaml:"status" json:"status"`
	Priority         string               `yaml:"priority" json:"priority"`
	ProposedPriority string               `yaml:"proposed_priority,omitempty" json:"proposed_priority,omitempty"`
	Severity         string               `yaml:"severity,omitempty" json:"severity,omitempty"`
	ProposedSeverity string               `yaml:"proposed_severity,omitempty" json:"proposed_severity,omitempty"`
	Labels           []string             `yaml:"labels,omitempty" json:"labels"`
	Topics           []string             `yaml:"topics,omitempty" json:"topics,omitempty"`
	Targets          []string             `yaml:"targets,omitempty" json:"targets,omitempty"`
	ExcludedTargets  []string             `yaml:"excluded_targets,omitempty" json:"excluded_targets,omitempty"`
	FollowUpOf       string               `yaml:"follow_up_of,omitempty" json:"follow_up_of,omitempty"`
	DuplicateOf      string               `yaml:"duplicate_of,omitempty" json:"duplicate_of,omitempty"`
	Draft            bool                 `yaml:"draft,omitempty" json:"draft,omitempty"`
	SurveyPingedAt   *time.Time           `yaml:"survey_pinged_at,omitempty" json:"survey_pinged_at,omitempty"`
	TargetPingedAt   map[string]time.Time `yaml:"target_pinged_at,omitempty" json:"target_pinged_at,omitempty"`
	DependsOn        []string             `yaml:"depends_on,omitempty" json:"depends_on,omitempty"`
	// DependencyDeclarations record attribution for each depends_on link (TG-D4); never in ticket JSON.
	DependencyDeclarations []DependencyDeclaration `yaml:"dependency_declarations,omitempty" json:"-"`
	Reporter               string                  `yaml:"reporter" json:"reporter"`
	Watchers               []string                `yaml:"watchers,omitempty" json:"watchers,omitempty"`
	AckedBy                map[string]string       `yaml:"acked_by,omitempty" json:"acked_by,omitempty"`
	SeenComments           map[string]int          `yaml:"seen_comments,omitempty" json:"-"`
	Context                map[string]string       `yaml:"context,omitempty" json:"context,omitempty"`
	ExternalRef            *ExternalRef            `yaml:"external_ref,omitempty" json:"external_ref,omitempty"`
	Provenance             string                  `yaml:"provenance,omitempty" json:"provenance,omitempty"`
	Trust                  string                  `yaml:"trust,omitempty" json:"trust,omitempty"`
	Sensitivity            string                  `yaml:"sensitivity,omitempty" json:"sensitivity,omitempty"`
	SourceRef              string                  `yaml:"source_ref,omitempty" json:"source_ref,omitempty"`
	LifecycleState         string                  `yaml:"lifecycle_state,omitempty" json:"lifecycle_state,omitempty"`
	// HumanRank is the optional human-assigned queue rank; nil means unranked. Zero and negative are valid ranks.
	HumanRank *int64 `yaml:"human_rank,omitempty" json:"human_rank,omitempty"`
	// WatcherRules are per-subscriber state/metadata subscriptions (D-AL4); keyed by subscriber.
	WatcherRules map[string]WatcherRule `yaml:"watcher_rules,omitempty" json:"watcher_rules,omitempty"`
	// TerminalChangedAt is the canonical time of the latest real transition into a terminal status.
	// It is never derived from later metadata edits and is omitted for legacy or non-terminal tickets.
	TerminalChangedAt *time.Time `yaml:"terminal_changed_at,omitempty" json:"terminal_changed_at,omitempty"`
	// UnknownFrontmatter holds ticket.md frontmatter keys this binary does not model, verbatim, so that
	// ordinary rewrites preserve them (bridge seam). It is never serialized to JSON and never authoritative.
	UnknownFrontmatter map[string]yaml.Node `yaml:"-" json:"-"`
	CreatedAt          time.Time            `yaml:"created_at" json:"created_at"`
	UpdatedAt          time.Time            `yaml:"updated_at" json:"updated_at"`
	// Request is the human request record (request.yaml); never written into ticket.md.
	Request *HumanRequest `json:"request,omitempty" yaml:"-"`
	// Derived read-model fields, set per response by the read gate from canonical state. Never written
	// to ticket.md or the index, and nil on canonical reads. SelfFiledView is the deterministic
	// self-filed boolean computed before request redaction; AllDependenciesFulfilledView is the
	// aggregate over the complete direct-prerequisite set.
	SelfFiledView                *bool `yaml:"-" json:"self_filed,omitempty"`
	AllDependenciesFulfilledView *bool `yaml:"-" json:"all_dependencies_fulfilled,omitempty"`
}

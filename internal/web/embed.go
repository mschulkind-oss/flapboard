// Package web embeds and renders Flapboard's read-only split-flap Web UI.
// Architecture and invariants: docs/reference/happy-path-onboarding-and-goldfish/README.md
// Architecture and invariants: docs/reference/sidings-upstream-github-feedback/README.md
package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"github.com/mschulkind-oss/flapboard/internal/model"
	githubsync "github.com/mschulkind-oss/flapboard/internal/sync/github"
)

//go:embed templates/*.html static/*.css static/*.svg
var embeddedFS embed.FS

// ProjectNavItem holds display metadata, live ticket counts, and external links for a project.
type ProjectNavItem struct {
	Slug               string
	DisplayName        string
	Description        string
	Repo               string
	RepoURL            string
	VantageURL         string
	Keywords           []string
	MetaPairs          []MetaPair
	OpenCount          int // open + triaged + in_progress + needs_info filed FOR this project
	TotalCount         int
	OutgoingOpenCount  int // open + triaged + in_progress + needs_info filed BY this project elsewhere
	OutgoingTotalCount int
	FeedbackStyle      string
	FeedbackStyleLabel string
	FeedbackStyleDesc  string
	IsInbox            bool
}

// MetaPair is a sorted key/value pair for template rendering.
type MetaPair struct {
	Key   string
	Value string
}

// ContextItem is a sorted ticket context entry with auto-linked HTML value.
type ContextItem struct {
	Key       string
	ValueHTML template.HTML
}

// SidebarData feeds the persistent left project navigation rail on board and ticket pages.
type SidebarData struct {
	InboxItem          *ProjectNavItem
	AdoptedProjects    []ProjectNavItem
	TopProjects        []ProjectNavItem
	OtherProjects      []ProjectNavItem
	AllOpenCount       int
	AllTotalCount      int
	ActiveSurveyCount  int
	OutboxCount        int
	SurveysActive      bool
	OutboxActive       bool
	RoadmapActive      bool
	RoadmapCount       int
	SelectedProj       string
	VantageActive      bool
	HumanAuthenticated bool
	HumanAuthOrigin    string
	// Inverse availability flags: the zero value means the metric was read successfully.
	// A set flag means the backing query failed, so the template renders "no data", never "0".
	OpenUnavailable         bool
	ActiveSurveyUnavailable bool
	OutboxUnavailable       bool
	RoadmapUnavailable      bool
	OutgoingUnavailable     bool
	// ExternalSummary is the visible-project external (sidings) summary; ExternalUnavailable marks a failed read.
	ExternalSummary     model.ExternalSummary
	ExternalUnavailable bool
}

// PartitionSidebarProjects keeps small project lists flat and collapses larger lists into
// a selected/active top set plus a quiet remainder. It never mutates the input slice.
func PartitionSidebarProjects(projects []ProjectNavItem, selected string) (top, other []ProjectNavItem) {
	if len(projects) <= 10 {
		return append([]ProjectNavItem(nil), projects...), nil
	}

	const topLimit = 8
	selected = strings.ToLower(strings.TrimSpace(selected))
	ranked := append([]ProjectNavItem(nil), projects...)
	sort.SliceStable(ranked, func(i, j int) bool {
		left := ranked[i].OpenCount + ranked[i].OutgoingOpenCount
		right := ranked[j].OpenCount + ranked[j].OutgoingOpenCount
		return left > right
	})

	selectedSlugs := make(map[string]bool, topLimit)
	for _, p := range ranked {
		if strings.EqualFold(p.Slug, selected) {
			top = append(top, p)
			selectedSlugs[strings.ToLower(p.Slug)] = true
			break
		}
	}
	for _, p := range ranked {
		if len(top) >= topLimit {
			break
		}
		if selectedSlugs[strings.ToLower(p.Slug)] {
			continue
		}
		top = append(top, p)
		selectedSlugs[strings.ToLower(p.Slug)] = true
	}
	for _, p := range projects {
		if !selectedSlugs[strings.ToLower(p.Slug)] {
			other = append(other, p)
		}
	}
	return top, other
}

// FormatCountOrAbsence renders a count that is either measured (available) or absent.
// An unavailable metric renders "no data" even when n is zero, so failures never look like zeros.
func FormatCountOrAbsence(n int, available bool) string {
	if !available {
		return "no data"
	}
	return strconv.Itoa(n)
}

// FormatOptionalCount renders an optional count. A measured zero means "not set" and renders "—";
// an unavailable metric renders "no data".
func FormatOptionalCount(n int, available bool) string {
	if !available {
		return "no data"
	}
	if n == 0 {
		return "—"
	}
	return strconv.Itoa(n)
}

// FormatOptionalText renders an optional text cell; an empty or whitespace-only value renders "—".
func FormatOptionalText(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return strings.TrimSpace(s)
}

// SparkPoint is a single serialized coordinate for interactive hover scrubbing on a sparkline.
type SparkPoint struct {
	Time  string  `json:"t"`
	Value int     `json:"v"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
}

// Sparkline holds precomputed smooth monotone-cubic SVG paths and hover points for a bucketed series.
type Sparkline struct {
	Width      int
	Height     int
	LinePath   string
	AreaPath   string
	PointsJSON string
	Peak       int
	HasAny     bool
}

// BuildSparkline computes a smooth monotone-cubic SVG line + filled area path and interactive hover points.
func BuildSparkline(counts []int, times []time.Time, width, height int) Sparkline {
	sp := Sparkline{Width: width, Height: height}
	n := len(counts)
	if n == 0 || width <= 0 || height <= 0 {
		return sp
	}
	peak := 0
	for _, v := range counts {
		if v > peak {
			peak = v
		}
	}
	sp.Peak = peak
	sp.HasAny = peak > 0

	padTop := 4.0
	padBottom := 3.0
	usableH := float64(height) - padTop - padBottom
	denom := float64(peak)
	if denom < 1 {
		denom = 1
	}
	stepX := 0.0
	if n > 1 {
		stepX = float64(width) / float64(n-1)
	}

	pts := make([]SparkPoint, n)
	for i, v := range counts {
		x := float64(i) * stepX
		y := float64(height) - padBottom - (float64(v)/denom)*usableH
		ts := ""
		if i < len(times) && !times[i].IsZero() {
			ts = times[i].UTC().Format(time.RFC3339)
		}
		pts[i] = SparkPoint{
			Time:  ts,
			Value: v,
			X:     math.Round(x*10) / 10,
			Y:     math.Round(y*10) / 10,
		}
	}

	// Build smooth monotone-clamped cubic Bezier path (prevents overshoot below zero).
	var line strings.Builder
	fmt.Fprintf(&line, "M %.1f %.1f", pts[0].X, pts[0].Y)
	if n == 2 {
		fmt.Fprintf(&line, " L %.1f %.1f", pts[1].X, pts[1].Y)
	} else if n > 2 {
		d := make([]float64, n-1)
		for i := 0; i < n-1; i++ {
			dx := pts[i+1].X - pts[i].X
			if dx == 0 {
				d[i] = 0
			} else {
				d[i] = (pts[i+1].Y - pts[i].Y) / dx
			}
		}
		m := make([]float64, n)
		m[0] = d[0]
		m[n-1] = d[n-2]
		for i := 1; i < n-1; i++ {
			if d[i-1]*d[i] <= 0 {
				m[i] = 0
			} else {
				m[i] = (d[i-1] + d[i]) / 2
			}
		}
		// Fritsch-Carlson monotonicity clamp so curves never dip under the baseline.
		for i := 0; i < n-1; i++ {
			if d[i] == 0 {
				m[i] = 0
				m[i+1] = 0
				continue
			}
			a := m[i] / d[i]
			b := m[i+1] / d[i]
			s := a*a + b*b
			if s > 9 {
				tau := 3.0 / math.Sqrt(s)
				m[i] = tau * a * d[i]
				m[i+1] = tau * b * d[i]
			}
		}
		for i := 0; i < n-1; i++ {
			dx := (pts[i+1].X - pts[i].X) / 3.0
			cx1 := pts[i].X + dx
			cy1 := pts[i].Y + m[i]*dx
			cx2 := pts[i+1].X - dx
			cy2 := pts[i+1].Y - m[i+1]*dx
			fmt.Fprintf(&line, " C %.1f %.1f, %.1f %.1f, %.1f %.1f", cx1, cy1, cx2, cy2, pts[i+1].X, pts[i+1].Y)
		}
	}

	sp.LinePath = line.String()
	sp.AreaPath = fmt.Sprintf("%s L %.1f %d L %.1f %d Z", sp.LinePath, pts[n-1].X, height, pts[0].X, height)
	if raw, err := json.Marshal(pts); err == nil {
		sp.PointsJSON = string(raw)
	}
	return sp
}

// FlowOverview summarizes live concourse health and throughput for human operators.
type FlowOverview struct {
	Unavailable      bool // flow stats query failed; renders "no data" instead of zero
	ActiveCount      int  // open + triaged + in_progress + needs_info
	WaitingCount     int  // open (untriaged)
	InboxOpen        int
	InTransitCount   int // triaged + in_progress
	InProgressCount  int
	TriagedCount     int
	BlockedCount     int // needs_info + high/urgent active
	NeedsInfoCount   int
	HighUrgentCount  int
	OpenBugsCount    int
	DoneCount        int // resolved + closed
	TotalCount       int
	PctWaiting       int
	PctInTransit     int
	PctBlocked       int
	PctDone          int
	WindowKey        string // "6h", "24h", or "7d"
	WindowLabel      string // "6h", "24h", or "7d"
	BucketUnit       string // "30m", "hr", or "day"
	CreatedInWindow  int
	ClearedInWindow  int
	CreatedSparkline Sparkline
	ClearedSparkline Sparkline
	WaitingProjects  []WaitingProject
}

// WaitingProject shows a project that has open outgoing tickets waiting on other lines.
type WaitingProject struct {
	Project     string
	OpenWaiting int
	TotalFiled  int
}

// BoardData is the template model for GET /.
type BoardData struct {
	Sidebar                    SidebarData
	FlowUnavailable            bool
	ExternalSummaryUnavailable bool
	ActiveSurveysUnavailable   bool
	CommentCountsUnavailable   bool
	ProjectsUnavailable        bool
	RecentlyClearedUnavailable bool
	SelectedDetail             *ProjectNavItem
	Flow                       FlowOverview
	Projects                   []string
	Statuses                   []string
	Kinds                      []string
	SelectedProj               string
	SelectedStatus             string
	SelectedKind               string
	SelectedPriority           string
	SelectedSeverity           string
	SelectedTopic              string
	SelectedLabel              string
	SelectedWindow             string
	Query                      string
	ActiveSurveys              []ActiveSurveyStripItem
	Tickets                    []BoardRow
	RecentlyCleared            []BoardRow
	FiledByTickets             []BoardRow
	TickerTickets              []BoardRow
	DevMode                    bool
	ReadOnly                   bool
	TotalCount                 int
	FiledByCount               int
	ExternalSummary            model.ExternalSummary
	FilterURLs                 BoardFilterURLs
}

// HasActiveFilter reports whether any board filter or search narrows the Concourse view.
// The window selector is a display range, and the default "active" status is the
// baseline view, so neither counts as a filter.
func (d BoardData) HasActiveFilter() bool {
	if s := strings.TrimSpace(d.SelectedStatus); s != "" && s != "active" {
		return true
	}
	for _, v := range []string{d.SelectedProj, d.SelectedKind, d.SelectedPriority, d.SelectedSeverity, d.SelectedTopic, d.SelectedLabel, d.Query} {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// BoardFilterURLs holds precomputed base/clear URLs for clickable board filter chips.
type BoardFilterURLs struct {
	SetProject    string
	ClearProject  string
	SetStatus     string
	ResetStatus   string
	SetKind       string
	ClearKind     string
	SetPriority   string
	ClearPriority string
	SetSeverity   string
	ClearSeverity string
	SetTopic      string
	ClearTopic    string
	SetLabel      string
	ClearLabel    string
}

// ExternalData is the template model for GET /external (walled-off external feedback shelf).
type ExternalData struct {
	Sidebar                  SidebarData
	SourcesUnavailable       bool
	SummaryUnavailable       bool
	CommentCountsUnavailable bool
	ActiveSurveyUnavailable  bool
	Sources                  []model.ProjectSummary
	SelectedSource           string
	SelectedStatus           string
	Query                    string
	Statuses                 []string
	Tickets                  []BoardRow
	Summary                  model.ExternalSummary
	ActiveSurveyCount        int
	GitHubStatus             *githubsync.GitHubStatus
	SelectedSidingRepo       string
	MissingRepoSidings       []model.ProjectSummary
	FallbackIssueURL         string
	DevMode                  bool
	ReadOnly                 bool
}

// FeedbackData is the template model for GET /feedback ("Send Feedback to Flapboard").
type FeedbackData struct {
	Sidebar                    SidebarData
	SummaryUnavailable         bool
	ExternalSummaryUnavailable bool
	ExternalSummary            model.ExternalSummary
	TargetRepo                 string
	FeedbackProject            string
	GitHubStatus               *githubsync.GitHubStatus
	AllowSelfFeedback          bool
	FallbackIssueURL           string
	DefaultTitle               string
	DefaultBody                string
	DefaultKind                string
	Kinds                      []string
	DevMode                    bool
	ReadOnly                   bool
}

// SurveyProgress holds precomputed segmented bar counts and percentages.
type SurveyProgress struct {
	RespondedCount int
	AckedCount     int
	PendingCount   int
	SkippedCount   int
	TotalTargets   int
	RespondedPct   int
	AckedPct       int
	PendingPct     int
}

// BuildSurveyProgress computes segmented progress percentages summing to 100%.
func BuildSurveyProgress(ss *model.SurveyStatus) SurveyProgress {
	if ss == nil {
		return SurveyProgress{}
	}
	r := len(ss.Responded)
	a := len(ss.Acked)
	p := len(ss.Pending)
	total := r + a + p
	sp := SurveyProgress{
		RespondedCount: r,
		AckedCount:     a,
		PendingCount:   p,
		SkippedCount:   len(ss.Skipped),
		TotalTargets:   total,
	}
	if total == 0 {
		return sp
	}
	sp.RespondedPct = (r * 100) / total
	if r > 0 && sp.RespondedPct == 0 {
		sp.RespondedPct = 1
	}
	sp.AckedPct = (a * 100) / total
	if a > 0 && sp.AckedPct == 0 {
		sp.AckedPct = 1
	}
	if sp.RespondedPct+sp.AckedPct > 100 {
		sp.AckedPct = 100 - sp.RespondedPct
	}
	if p > 0 {
		sp.PendingPct = 100 - sp.RespondedPct - sp.AckedPct
		if sp.PendingPct < 0 {
			sp.PendingPct = 0
		}
	} else if a > 0 {
		sp.AckedPct = 100 - sp.RespondedPct
	} else if r > 0 {
		sp.RespondedPct = 100
	}
	return sp
}

// ActiveSurveyStripItem represents one survey in the compact Active Surveys strip on /.
type ActiveSurveyStripItem struct {
	Ticket           model.Ticket
	DisplayID        string
	Progress         SurveyProgress
	IsSponsor        bool
	TargetState      string
	TargetStateClass string
}

// SurveyListItem represents one survey card on GET /surveys.
type SurveyListItem struct {
	Ticket           model.Ticket
	DisplayID        string
	SurveyStatus     *model.SurveyStatus
	Progress         SurveyProgress
	PreviewTargets   []string
	CollapseTargets  bool
	RemainingTargets int
}

// SurveysData is the template model for GET /surveys.
type SurveysData struct {
	Sidebar             SidebarData
	CommentsUnavailable bool
	SelectedStatus      string
	ActiveCount         int
	PausedCount         int
	CompletedCount      int
	AllCount            int
	Surveys             []SurveyListItem
	DevMode             bool
	ReadOnly            bool
}

// RoadmapVerification is the hub-side verification record shown separately from publication.
// Status is "" or "unverified" (no check recorded), "verified", or "failed". VerifiedAt and Reason
// are rendered only when recorded; age of publication never implies verification failure.
type RoadmapVerification struct {
	Status     string
	VerifiedAt time.Time
	Reason     string
}

// RoadmapEntryView is one readable synced roadmap entry. TicketID is set only when the viewer may
// read the materialized ticket, so a hidden ticket never produces a link.
type RoadmapEntryView struct {
	Title      string
	RepoKey    string
	Section    string
	Milestone  string
	Priority   string
	Status     string
	Visibility string
	TicketID   string
	// OriginatingTicketIDs lists source tickets the reader may read (already visibility-filtered).
	OriginatingTicketIDs []string
	NeedsRebind          bool
	AudienceTags         []string
}

// RoadmapDocView is one readable entry in a project's docs index.
type RoadmapDocView struct {
	RepoPath   string
	Title      string
	Visibility string
}

// RoadmapSection groups one project's publication metadata, verification record, entries, and docs.
type RoadmapSection struct {
	EntriesUnavailable  bool
	DocsUnavailable     bool
	SnapshotUnavailable bool
	Slug                string
	DisplayName         string
	PublishedAt         time.Time
	ContentHash         string
	Verification        RoadmapVerification
	Entries             []RoadmapEntryView
	Docs                []RoadmapDocView
	// ViewLabel names the view the reader is shown (source or one audience).
	ViewLabel string
	// AudienceCards lists pending audience versions; set only for owners with an admin session.
	AudienceCards []RoadmapAudienceCard
}

// RoadmapAudienceCard is one pending audience version an owner may approve.
type RoadmapAudienceCard struct {
	Slug        string
	Audience    string
	ContentHash string
	PublishedAt time.Time
}

// RoadmapData is the template model for GET /roadmap and GET /projects/{slug}/roadmap.
type RoadmapData struct {
	Sidebar              SidebarData
	SummariesUnavailable bool
	EntriesUnavailable   bool
	DocsUnavailable      bool
	SnapshotsUnavailable bool
	ProjectSlug          string
	Sections             []RoadmapSection
	DevMode              bool
	ReadOnly             bool
}

// OutboxItem represents one pending or failed public comment in the Web UI Outbox.
type OutboxItem struct {
	Ticket        model.Ticket
	DisplayID     string
	Comment       model.Comment
	BodyHTML      template.HTML
	ExternalKey   string
	ExternalURL   string
	ExternalKind  string // "Issue" or "PR"
	IsFailed      bool
	CanCloseIssue bool
}

// OutboxGateTicket represents a ticket awaiting Gate 1 (inbound admit),
// Gate 3 (build approval), or Gate 5/6 (skip outbox) human action in /outbox.
type OutboxGateTicket struct {
	Ticket       model.Ticket
	DisplayID    string
	BodyHTML     template.HTML
	ExternalKey  string
	ExternalURL  string
	ExternalKind string
}

// OutboxProposalItem represents a pending policy change proposal in /outbox.
type OutboxProposalItem struct {
	Proposal    model.PolicyProposal
	ChangesJSON string
}

// OutboxBridgeItem is one held cross_trust bridge payload awaiting host-admin approval.
// LocalProjects lists the reader-visible local projects the payload touches.
type OutboxBridgeItem struct {
	Item          model.BridgeOutboxItem
	LocalProjects []string
	TicketCount   int
}

// OutboxData is the template model for GET /outbox.
type OutboxData struct {
	Sidebar              SidebarData
	CommentsUnavailable  bool
	TicketsUnavailable   bool
	ProposalsUnavailable bool
	BridgeUnavailable    bool
	PRActionsUnavailable bool
	HumanAuthenticated   bool
	Items                []OutboxItem
	QuarantinedItems     []OutboxGateTicket
	BuildApprovalItems   []OutboxGateTicket
	SkipOutboxItems      []OutboxGateTicket
	PolicyProposals      []OutboxProposalItem
	BridgeOutboxItems    []OutboxBridgeItem
	PRActions            []PRActionCard
	TotalPending         int
	DevMode              bool
	ReadOnly             bool
}

// PRActionCard is one SHA-pinned PR action rendered as a card on /outbox or ticket detail.
type PRActionCard struct {
	ID           string
	Type         string
	Status       string
	Body         string
	Actor        string
	Project      string
	TicketID     string
	DisplayID    string
	TicketTitle  string
	ExternalKey  string
	ExternalURL  string
	Direction    string
	HeadSHA      string
	HeadSHAShort string
	CIStatus     string
	SourceRef    string
	ReviewEvent  string
	MergeMethod  string
	Repo         string
	BaseBranch   string
	HeadBranch   string
	Title        string
	Stale        bool
	Pending      bool
	ReadOnly     bool
	Redirect     string
}

// NewPRActionCard builds a card for action a on ticket t. An action is stale when it is
// marked stale or when its pinned head SHA no longer matches the PR's current head SHA.
func NewPRActionCard(a model.PRAction, t model.Ticket) PRActionCard {
	c := PRActionCard{
		ID:           a.ID,
		Type:         a.Type,
		Status:       a.Status,
		Body:         a.Body,
		Actor:        a.CreatedBy,
		Project:      t.Project,
		TicketID:     t.ID,
		DisplayID:    t.DisplayID(),
		TicketTitle:  t.Title,
		HeadSHA:      a.HeadSHA,
		HeadSHAShort: ShortSHA(a.HeadSHA),
		SourceRef:    t.SourceRef,
		ReviewEvent:  a.ReviewEvent,
		MergeMethod:  a.MergeMethod,
		Repo:         a.Repo,
		BaseBranch:   a.BaseBranch,
		HeadBranch:   a.HeadBranch,
		Title:        a.Title,
		Pending:      a.Status == model.PRActionPendingApproval,
		Stale:        a.Status == model.PRActionStale,
		Redirect:     "/outbox",
	}
	if t.ExternalRef != nil {
		c.ExternalKey = t.ExternalRef.Key
		c.ExternalURL = t.ExternalRef.URL
		c.Direction = t.ExternalRef.Direction
		// Only actions still awaiting approval can be newly staled by a moved head; terminal
		// actions (published, rejected, failed) must never resurface as stale cards.
		if cur := t.ExternalRef.HeadSHA; c.Pending && cur != "" && a.HeadSHA != "" && cur != a.HeadSHA {
			c.Stale = true
			c.Pending = false
		}
	}
	c.CIStatus = t.Context["ci_status"]
	return c
}

// ShortSHA returns the first 7 characters of a commit SHA for display.
func ShortSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// ciStatusClass maps a ci_status value onto a CSS modifier class.
func ciStatusClass(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "success":
		return "ci-success"
	case "failure", "failed", "error":
		return "ci-failure"
	case "":
		return "ci-unknown"
	default:
		return "ci-pending"
	}
}

// BoardRow represents a single row on the split-flap board.
type BoardRow struct {
	Ticket           model.Ticket
	DisplayID        string
	Snippet          string
	CommentCount     int
	SurveyResponded  int
	SurveyTotal      int
	ReporterDisplay  string
	ReporterTitle    string
	ExternalShortRef string
}

// SurveyChip represents a responded target chip with an optional #cN jump-link anchor.
type SurveyChip struct {
	Project   string
	CommentID string
}

// SurveyFollowupItem represents a follow-up ticket linked via context.survey.
type SurveyFollowupItem struct {
	Ticket    model.Ticket
	DisplayID string
}

// FromSurveyRef represents the originating survey linked from a follow-up ticket.
type FromSurveyRef struct {
	ID        string
	DisplayID string
	Status    string
	Title     string
}

// UpstreamCommentOption represents a ticket comment selectable in the Review & Submit Upstream form.
type UpstreamCommentOption struct {
	ID         string
	Author     string
	Visibility string
	Body       string
	Selected   bool
}

// TicketRenderOptions supplies optional cross-ticket survey and dependency metadata to RenderTicketDetail.
type TicketRenderOptions struct {
	PRActions []PRActionCard
	// Sidebar is the unified sidebar built by the server; it is used verbatim so ticket detail
	// cannot drift from or overwrite the data shown by the other HTML routes.
	Sidebar                 *SidebarData
	SummariesUnavailable    bool
	OutgoingUnavailable     bool
	FollowupsUnavailable    bool
	FromSurveyUnavailable   bool
	DependenciesUnavailable bool
	PRActionsUnavailable    bool
	ActiveSurveyCount       int
	OutboxCount             int
	ActiveSurveyUnavailable bool
	OutboxUnavailable       bool
	RoadmapUnavailable      bool
	Followups               []model.Ticket
	FromSurvey              *model.Ticket
	DependsOnRefs           []model.DependencyRef
	BlocksRefs              []model.DependencyRef
	Graph                   *model.TicketGraph
	GraphUnavailable        bool
	GraphCursor             string
	GraphExpand             string
	GraphExpansion          *model.TicketGraph
	GraphExpandUnavailable  bool
	GitHubStatus            *githubsync.GitHubStatus
	HumanAuthenticated      bool
	HumanAuthOrigin         string
}

// TicketPageData is the template model for GET /tickets/{id}.
type TicketPageData struct {
	Sidebar                 SidebarData
	SummariesUnavailable    bool
	OutgoingUnavailable     bool
	FollowupsUnavailable    bool
	FromSurveyUnavailable   bool
	DependenciesUnavailable bool
	PRActionsUnavailable    bool
	ProjectInfo             *ProjectNavItem
	Ticket                  model.Ticket
	DisplayID               string
	ReporterHTML            template.HTML
	WatcherHTML             []template.HTML
	ProjectDirectoryJSON    template.JS
	BodyHTML                template.HTML
	ContextItems            []ContextItem
	SurveyStatus            *model.SurveyStatus
	SurveyProgress          SurveyProgress
	SurveyRespondedChips    []SurveyChip
	SurveyFollowups         []SurveyFollowupItem
	FromSurvey              *FromSurveyRef
	DependsOnRefs           []model.DependencyRef
	BlocksRefs              []model.DependencyRef
	GraphView               *TicketGraphView
	CommentCount            int
	CommentTree             []*RenderedCommentNode
	GitHubStatus            *githubsync.GitHubStatus
	IsSidingTicket          bool
	SidingRepo              string
	ShowFileOnGitHubPanel   bool
	CanReviewUpstream       bool
	ShowUpstreamSyncTip     bool
	UpstreamTitle           string
	UpstreamBody            string
	UpstreamComments        []UpstreamCommentOption
	FallbackIssueURL        string
	PRActions               []PRActionCard
	DevMode                 bool
	ReadOnly                bool
}

// RenderedCommentNode pairs a comment tree node with its safely rendered Markdown HTML.
type RenderedCommentNode struct {
	Comment  model.Comment
	BodyHTML template.HTML
	Children []*RenderedCommentNode
	Depth    int
	IsAuthor bool
	IsOwner  bool
	// External is true when the ticket is sourced from an external tracker, so the
	// template shows explicit internal/public visibility labels.
	External           bool
	AuthorHTML         template.HTML   // author name, linked to the project board when known
	ToHTML             []template.HTML // @target pills, linked when known
	TicketDisplayID    string
	IsOutboxActionable bool
	ReadOnly           bool
}

// Renderer serves the embedded (or disk-reloaded in --dev) read-only Web UI.
type Renderer struct {
	devMode           bool
	readOnly          bool
	devDir            string
	linkCfg           LinkConfig
	allowedImageHosts []string
	md                goldmark.Markdown
	funcs             template.FuncMap
	cache             *templateCache
	// sink, when set, receives each prepared view model in place of rendered HTML.
	sink func(any)
}

// templateCache holds parsed embedded templates. It is shared by shallow copies of a Renderer.
type templateCache struct {
	mu    sync.RWMutex
	tmpls map[string]*template.Template
}

// WithViewSink returns a shallow copy of r whose Render methods pass each prepared view model to fn
// instead of writing HTML. The copy shares r's template cache; r itself is unchanged.
func (r *Renderer) WithViewSink(fn func(any)) *Renderer {
	c := *r
	c.sink = fn
	return &c
}

// NewRenderer creates a Renderer. When devMode is true, templates and CSS are read
// from devDir on every request for live reload.
func NewRenderer(devMode bool, devDir string, opts ...RendererOption) *Renderer {
	if devDir == "" {
		devDir = filepath.Join("internal", "web")
	}
	r := &Renderer{
		cache:   &templateCache{},
		devMode: devMode,
		devDir:  devDir,
		md:      goldmark.New(goldmark.WithExtensions(extension.GFM)),
		funcs: template.FuncMap{
			"upper": strings.ToUpper,
			"fmtTime": func(t time.Time) string {
				if t.IsZero() {
					return ""
				}
				return t.UTC().Format("2006-01-02 15:04 UTC")
			},
			"isoTime": func(t time.Time) string {
				if t.IsZero() {
					return ""
				}
				return t.UTC().Format(time.RFC3339)
			},
			"relTime": formatRelativeTime,
			"shortActor": func(a string) string {
				a = strings.TrimSpace(a)
				a = strings.TrimPrefix(a, "project:")
				a = strings.TrimSuffix(a, "/agent")
				return a
			},
			"statusClass": func(s string) string {
				return "status-" + strings.ReplaceAll(strings.ToLower(s), "_", "-")
			},
			"boardFilterURL":   buildBoardFilterURL,
			"displayReporter":  displayReporter,
			"reporterTitle":    reporterTitle,
			"externalShortRef": externalShortRef,
			"shortSHA":         ShortSHA,
			"ciStatusClass":    ciStatusClass,
			"humanAuthBadge":   renderHumanAuthBadge,
			"fmtCount":         FormatCountOrAbsence,
			"fmtOptCount":      FormatOptionalCount,
			"fmtOpt":           FormatOptionalText,
			"add":              func(a, b int) int { return a + b },
		},
	}
	for _, opt := range opts {
		opt(r)
	}
	if !r.devMode {
		r.cache.tmpls = make(map[string]*template.Template, 7)
		_, _ = r.loadTemplate("board.html")
		_, _ = r.loadTemplate("ticket.html")
		_, _ = r.loadTemplate("surveys.html")
		_, _ = r.loadTemplate("external.html")
		_, _ = r.loadTemplate("outbox.html")
		_, _ = r.loadTemplate("feedback.html")
		_, _ = r.loadTemplate("roadmap.html")
	}
	return r
}

// RendererOption customizes a Renderer.
type RendererOption func(*Renderer)

// WithLinkConfig configures Vantage and GitHub auto-linking.
func WithLinkConfig(cfg LinkConfig) RendererOption {
	return func(r *Renderer) {
		r.linkCfg = cfg
	}
}

// WithReadOnly marks the renderer as serving a read-only preview.
func WithReadOnly(ro bool) RendererOption {
	return func(r *Renderer) {
		r.readOnly = ro
	}
}

// WithAllowedImageHosts configures opt-in external HTTPS image hosts rendered inline.
func WithAllowedImageHosts(hosts []string) RendererOption {
	return func(r *Renderer) {
		r.allowedImageHosts = append([]string(nil), hosts...)
	}
}

// BuildSidebar converts ProjectSummary rows and outgoing counts into sidebar and overview card models.
func (r *Renderer) BuildSidebar(summaries []model.ProjectSummary, outgoing map[string][2]int, selectedProj string) (SidebarData, map[string]*ProjectNavItem) {
	sb := SidebarData{
		SelectedProj:  selectedProj,
		VantageActive: strings.TrimSpace(r.linkCfg.VantageURL) != "",
	}
	bySlug := make(map[string]*ProjectNavItem, len(summaries))
	for _, s := range summaries {
		lctx := ResolveLinkContext(s.Slug, s.Repo, s.Metadata, r.linkCfg)
		if lctx.VantageURL != "" {
			sb.VantageActive = true
		}
		var pairs []MetaPair
		var keys []string
		for k := range s.Metadata {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			pairs = append(pairs, MetaPair{Key: k, Value: s.Metadata[k]})
		}
		display := s.DisplayName
		if display == "" {
			display = s.Slug
		}
		outCounts := outgoing[strings.ToLower(s.Slug)]
		fbRaw := strings.TrimSpace(s.Metadata["feedback_style"])
		fbLabel, fbDesc := describeFeedbackStyle(fbRaw)
		item := ProjectNavItem{
			Slug:               s.Slug,
			DisplayName:        display,
			Description:        s.Description,
			Repo:               s.Repo,
			RepoURL:            RepoWebURL(s.Repo),
			VantageURL:         lctx.VantageProjectURL(),
			Keywords:           s.Keywords,
			MetaPairs:          pairs,
			OpenCount:          s.OpenCount,
			TotalCount:         s.TotalCount,
			OutgoingOpenCount:  outCounts[0],
			OutgoingTotalCount: outCounts[1],
			FeedbackStyle:      fbRaw,
			FeedbackStyleLabel: fbLabel,
			FeedbackStyleDesc:  fbDesc,
			IsInbox:            s.Slug == model.InboxProject,
		}
		itemCopy := item
		bySlug[s.Slug] = &itemCopy
		if item.IsInbox {
			// Inbox is folded into Sidings (/sidings) rather than cluttering the Concourse sidebar.
			continue
		}
		sb.AllOpenCount += s.OpenCount
		sb.AllTotalCount += s.TotalCount
		sb.AdoptedProjects = append(sb.AdoptedProjects, item)
	}
	if inbox, ok := bySlug[model.InboxProject]; ok {
		copied := *inbox
		sb.InboxItem = &copied
	}
	sb.TopProjects, sb.OtherProjects = PartitionSidebarProjects(sb.AdoptedProjects, selectedProj)
	return sb, bySlug
}

// RenderMarkdown converts Markdown to safe HTML (goldmark omits raw HTML by default)
// and auto-links Vantage/GitHub docs, commits, repos, and ticket IDs.
func (r *Renderer) RenderMarkdown(src string, ctx LinkContext) template.HTML {
	src = model.NormalizeEscapedNewlines(src)
	var buf bytes.Buffer
	if err := r.md.Convert([]byte(src), &buf); err != nil {
		return template.HTML(template.HTMLEscapeString(src))
	}
	return template.HTML(filterExternalImages(LinkifyHTML(buf.String(), ctx), r.allowedImageHosts))
}

// RenderBoard renders the split-flap board page.
func (r *Renderer) RenderBoard(w io.Writer, data BoardData) error {
	data.DevMode = r.devMode
	data.ReadOnly = r.readOnly
	data.FilterURLs = buildBoardFilterURLs(&data)
	enrichBoardRowDisplay(data.Tickets)
	enrichBoardRowDisplay(data.RecentlyCleared)
	enrichBoardRowDisplay(data.FiledByTickets)
	if r.sink != nil {
		r.sink(data)
		return nil
	}
	tmpl, err := r.loadTemplate("board.html")
	if err != nil {
		return err
	}
	return tmpl.Execute(w, &data)
}

func enrichBoardRowDisplay(rows []BoardRow) {
	for i := range rows {
		rows[i].ReporterDisplay = displayReporter(rows[i].Ticket)
		rows[i].ReporterTitle = reporterTitle(rows[i].Ticket)
		rows[i].ExternalShortRef = externalShortRef(rows[i].Ticket)
	}
}

// RenderExternal renders the walled-off External Feedback shelf (GET /external).
func (r *Renderer) RenderExternal(w io.Writer, data ExternalData) error {
	data.DevMode = r.devMode
	data.ReadOnly = r.readOnly
	if r.sink != nil {
		r.sink(data)
		return nil
	}
	tmpl, err := r.loadTemplate("external.html")
	if err != nil {
		return err
	}
	return tmpl.Execute(w, &data)
}

// RenderSurveys renders the Concourse /surveys directory page.
func (r *Renderer) RenderSurveys(w io.Writer, data SurveysData) error {
	data.DevMode = r.devMode
	data.ReadOnly = r.readOnly
	if r.sink != nil {
		r.sink(data)
		return nil
	}
	tmpl, err := r.loadTemplate("surveys.html")
	if err != nil {
		return err
	}
	return tmpl.Execute(w, &data)
}

// RenderRoadmap renders the Roadmap & Docs tab (GET /roadmap and GET /projects/{slug}/roadmap).
func (r *Renderer) RenderRoadmap(w io.Writer, data RoadmapData) error {
	data.DevMode = r.devMode
	data.ReadOnly = r.readOnly
	if r.sink != nil {
		r.sink(data)
		return nil
	}
	tmpl, err := r.loadTemplate("roadmap.html")
	if err != nil {
		return err
	}
	return tmpl.Execute(w, &data)
}

// RenderOutbox renders the Pending External Outbox page (GET /outbox).
func (r *Renderer) RenderOutbox(w io.Writer, data OutboxData) error {
	data.DevMode = r.devMode
	data.ReadOnly = r.readOnly
	for i := range data.PRActions {
		data.PRActions[i].ReadOnly = r.readOnly
	}
	if r.sink != nil {
		r.sink(data)
		return nil
	}
	tmpl, err := r.loadTemplate("outbox.html")
	if err != nil {
		return err
	}
	return tmpl.Execute(w, &data)
}

// RenderFeedback renders the "Send Feedback to Flapboard" page (GET /feedback).
func (r *Renderer) RenderFeedback(w io.Writer, data FeedbackData) error {
	data.DevMode = r.devMode
	data.ReadOnly = r.readOnly
	if r.sink != nil {
		r.sink(data)
		return nil
	}
	tmpl, err := r.loadTemplate("feedback.html")
	if err != nil {
		return err
	}
	return tmpl.Execute(w, &data)
}

// RenderTicket renders a single ticket detail page.
func (r *Renderer) RenderTicket(w io.Writer, t model.Ticket, comments []model.Comment, summaries []model.ProjectSummary, outgoing map[string][2]int) error {
	return r.RenderTicketDetail(w, t, comments, summaries, outgoing, TicketRenderOptions{})
}

// RenderTicketDetail renders a single ticket detail page with optional survey follow-up and back-link metadata.
func (r *Renderer) RenderTicketDetail(w io.Writer, t model.Ticket, comments []model.Comment, summaries []model.ProjectSummary, outgoing map[string][2]int, opts TicketRenderOptions) error {
	sb, bySlug := r.BuildSidebar(summaries, outgoing, t.Project)
	if opts.Sidebar != nil {
		sb = *opts.Sidebar
	} else {
		sb.ActiveSurveyCount = opts.ActiveSurveyCount
		sb.OutboxCount = opts.OutboxCount
		sb.ActiveSurveyUnavailable = opts.ActiveSurveyUnavailable
		sb.OutboxUnavailable = opts.OutboxUnavailable
		sb.RoadmapUnavailable = opts.RoadmapUnavailable
	}
	sb.HumanAuthenticated = opts.HumanAuthenticated || sb.HumanAuthenticated
	if opts.HumanAuthOrigin != "" {
		sb.HumanAuthOrigin = opts.HumanAuthOrigin
	}
	projInfo := bySlug[t.Project]

	var repo string
	var meta map[string]string
	var projSummary *model.ProjectSummary
	for i := range summaries {
		if summaries[i].Slug == t.Project {
			projSummary = &summaries[i]
			repo = summaries[i].Repo
			meta = summaries[i].Metadata
			break
		}
	}
	// If the ticket is in inbox (no repo on inbox itself), fall back to the reporter's project repo if known!
	if repo == "" && strings.HasPrefix(t.Reporter, "project:") {
		repProj := strings.TrimPrefix(t.Reporter, "project:")
		if idx := strings.IndexByte(repProj, '/'); idx > 0 {
			repProj = repProj[:idx]
		}
		for _, s := range summaries {
			if s.Slug == repProj && s.Repo != "" {
				repo = s.Repo
				meta = s.Metadata
				break
			}
		}
	}
	lctx := ResolveLinkContext(t.Project, repo, meta, r.linkCfg)
	lctx.ProjectDirectory = BuildProjectDirectory(summaries)

	var keys []string
	for k := range t.Context {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	contextItems := make([]ContextItem, 0, len(keys))
	for _, k := range keys {
		if k == "survey" && opts.FromSurvey != nil {
			continue
		}
		// For source_doc, if reporter came from another adopted project, prefer that project's repo/Vantage context.
		valCtx := lctx
		if k == "source_doc" && strings.HasPrefix(t.Reporter, "project:") {
			repProj := strings.TrimPrefix(t.Reporter, "project:")
			if idx := strings.IndexByte(repProj, '/'); idx > 0 {
				repProj = repProj[:idx]
			}
			for _, s := range summaries {
				if s.Slug == repProj {
					valCtx = ResolveLinkContext(s.Slug, s.Repo, s.Metadata, r.linkCfg)
					break
				}
			}
		}
		contextItems = append(contextItems, ContextItem{
			Key:       k,
			ValueHTML: LinkifyValue(t.Context[k], valCtx),
		})
	}

	reporter := strings.TrimSpace(t.Reporter)
	ownerProj := strings.ToLower(strings.TrimSpace(t.Project))
	var buildRendered func(nodes []*model.CommentNode) []*RenderedCommentNode
	buildRendered = func(nodes []*model.CommentNode) []*RenderedCommentNode {
		if len(nodes) == 0 {
			return nil
		}
		out := make([]*RenderedCommentNode, 0, len(nodes))
		for _, n := range nodes {
			author := strings.TrimSpace(n.Comment.Author)
			toHTML := make([]template.HTML, 0, len(n.Comment.To))
			for _, to := range n.Comment.To {
				toHTML = append(toHTML, lctx.ProjectLink(to, "@"+to, "role-badge role-target", ""))
			}
			out = append(out, &RenderedCommentNode{
				AuthorHTML:         lctx.ActorLink(n.Comment.Author, "", "comment-author"),
				ToHTML:             toHTML,
				External:           t.ExternalRef != nil && t.ExternalRef.Adapter != "",
				TicketDisplayID:    t.DisplayID(),
				IsOutboxActionable: t.IsGitHub() && n.Comment.EffectiveVisibility() == model.VisibilityPublic && (n.Comment.ExternalState == model.ExternalStatePendingApproval || n.Comment.ExternalState == model.ExternalStateFailed),
				ReadOnly:           r.readOnly,
				Comment:            n.Comment,
				BodyHTML:           r.RenderMarkdown(n.Comment.Body, lctx),
				Children:           buildRendered(n.Children),
				Depth:              n.Depth,
				IsAuthor:           reporter != "" && strings.EqualFold(author, reporter),
				IsOwner:            ownerProj != "" && model.CanonicalProject(author) == ownerProj,
			})
		}
		return out
	}

	ss := model.ComputeSurveyStatus(t, comments)
	var respondedChips []SurveyChip
	if ss != nil {
		firstCommentByProj := make(map[string]string)
		for _, c := range comments {
			if cp := model.CanonicalProject(c.Author); cp != "" && firstCommentByProj[cp] == "" {
				firstCommentByProj[cp] = c.ID
			}
		}
		respondedChips = make([]SurveyChip, 0, len(ss.Responded))
		for _, p := range ss.Responded {
			respondedChips = append(respondedChips, SurveyChip{
				Project:   p,
				CommentID: firstCommentByProj[p],
			})
		}
	}

	var followupItems []SurveyFollowupItem
	for _, f := range opts.Followups {
		followupItems = append(followupItems, SurveyFollowupItem{
			Ticket:    f,
			DisplayID: f.DisplayID(),
		})
	}

	var fromSurvey *FromSurveyRef
	if opts.FromSurvey != nil {
		fromSurvey = &FromSurveyRef{
			ID:        opts.FromSurvey.ID,
			DisplayID: opts.FromSurvey.DisplayID(),
			Status:    opts.FromSurvey.Status,
			Title:     opts.FromSurvey.Title,
		}
	}

	isSiding := (projSummary != nil && projSummary.EffectiveType() == model.BoardTypeExternal) || strings.EqualFold(t.Project, "flapboard-feedback")
	sidingRepo := strings.TrimSpace(repo)
	if norm := githubsync.NormalizeGitHubRepo(sidingRepo); norm != "" {
		sidingRepo = norm
	}
	upstreamBody, upstreamComments := buildUpstreamPreview(t.Body, comments)
	fallbackIssueURL := githubsync.PrefilledIssueURL(sidingRepo, t.Title, upstreamBody)
	isOpen := t.Status == "open"
	hasExtRef := t.ExternalRef != nil
	ghReady := opts.GitHubStatus != nil && opts.GitHubStatus.Ready
	showFileOnGitHub := isSiding && isOpen && !hasExtRef
	canReviewUpstream := isSiding && isOpen && !hasExtRef && ghReady
	syncIssuesOn := projSummary != nil && projSummary.GitHubSyncEnabled() && projSummary.Sync.GitHub.Issues
	showUpstreamSyncTip := isSiding && t.IsGitHub() && !syncIssuesOn

	watcherHTML := make([]template.HTML, 0, len(t.Watchers))
	for _, wa := range t.Watchers {
		watcherHTML = append(watcherHTML, lctx.ActorLink(wa, shortActorName(wa), "label"))
	}

	prActions := append([]PRActionCard(nil), opts.PRActions...)
	for i := range prActions {
		prActions[i].ReadOnly = r.readOnly
		prActions[i].Redirect = "/tickets/" + t.DisplayID()
	}
	page := TicketPageData{
		Sidebar:                 sb,
		SummariesUnavailable:    opts.SummariesUnavailable,
		OutgoingUnavailable:     opts.OutgoingUnavailable,
		FollowupsUnavailable:    opts.FollowupsUnavailable,
		FromSurveyUnavailable:   opts.FromSurveyUnavailable,
		DependenciesUnavailable: opts.DependenciesUnavailable,
		PRActionsUnavailable:    opts.PRActionsUnavailable,
		ProjectInfo:             projInfo,
		Ticket:                  t,
		DisplayID:               t.DisplayID(),
		BodyHTML:                r.RenderMarkdown(t.Body, lctx),
		ContextItems:            contextItems,
		SurveyStatus:            ss,
		SurveyProgress:          BuildSurveyProgress(ss),
		SurveyRespondedChips:    respondedChips,
		SurveyFollowups:         followupItems,
		FromSurvey:              fromSurvey,
		DependsOnRefs:           opts.DependsOnRefs,
		BlocksRefs:              opts.BlocksRefs,
		GraphView:               buildTicketGraphView(t, opts.Graph, opts.GraphUnavailable, opts.GraphCursor, opts.GraphExpand, opts.GraphExpansion, opts.GraphExpandUnavailable),
		CommentCount:            len(comments),
		CommentTree:             buildRendered(model.BuildCommentTree(comments)),
		GitHubStatus:            opts.GitHubStatus,
		PRActions:               prActions,
		IsSidingTicket:          isSiding,
		SidingRepo:              sidingRepo,
		ShowFileOnGitHubPanel:   showFileOnGitHub,
		CanReviewUpstream:       canReviewUpstream,
		ShowUpstreamSyncTip:     showUpstreamSyncTip,
		UpstreamTitle:           t.Title,
		UpstreamBody:            upstreamBody,
		UpstreamComments:        upstreamComments,
		FallbackIssueURL:        fallbackIssueURL,
		ReporterHTML:            renderReporterHTML(lctx, t),
		WatcherHTML:             watcherHTML,
		ProjectDirectoryJSON:    lctx.DirectoryJSON(),
		DevMode:                 r.devMode,
		ReadOnly:                r.readOnly,
	}
	if r.sink != nil {
		r.sink(page)
		return nil
	}
	tmpl, err := r.loadTemplate("ticket.html")
	if err != nil {
		return err
	}
	return tmpl.Execute(w, page)
}

func shortActorName(a string) string {
	a = strings.TrimSpace(a)
	a = strings.TrimPrefix(a, "project:")
	return strings.TrimSuffix(a, "/agent")
}

func buildBoardFilterURLs(data *BoardData) BoardFilterURLs {
	encodeWithout := func(omit string) string {
		var b strings.Builder
		b.Grow(48)
		add := func(k, v string) {
			if k == omit {
				return
			}
			v = strings.TrimSpace(v)
			if v == "" {
				return
			}
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(k)
			b.WriteByte('=')
			b.WriteString(url.QueryEscape(v))
		}
		add("project", data.SelectedProj)
		add("status", data.SelectedStatus)
		add("kind", data.SelectedKind)
		add("priority", data.SelectedPriority)
		add("severity", data.SelectedSeverity)
		add("topic", data.SelectedTopic)
		add("label", data.SelectedLabel)
		add("q", data.Query)
		if w := strings.TrimSpace(data.SelectedWindow); w != "" && w != "24h" {
			add("window", w)
		}
		return b.String()
	}
	mkPair := func(key string) (setPrefix, clearURL string) {
		p := encodeWithout(key)
		if p == "" {
			return "/?" + key + "=", "/"
		}
		return "/?" + p + "&" + key + "=", "/?" + p
	}
	setProj, clearProj := mkPair("project")
	setStat, clearStat := mkPair("status")
	resetStat := "/?status=active"
	if clearStat != "/" {
		resetStat = setStat + "active"
	}
	setKind, clearKind := mkPair("kind")
	setPrio, clearPrio := mkPair("priority")
	setSev, clearSev := mkPair("severity")
	setTopic, clearTopic := mkPair("topic")
	setLabel, clearLabel := mkPair("label")
	return BoardFilterURLs{
		SetProject:    setProj,
		ClearProject:  clearProj,
		SetStatus:     setStat,
		ResetStatus:   resetStat,
		SetKind:       setKind,
		ClearKind:     clearKind,
		SetPriority:   setPrio,
		ClearPriority: clearPrio,
		SetSeverity:   setSev,
		ClearSeverity: clearSev,
		SetTopic:      setTopic,
		ClearTopic:    clearTopic,
		SetLabel:      setLabel,
		ClearLabel:    clearLabel,
	}
}

func buildBoardFilterURL(data *BoardData, key, val string) string {
	val = strings.TrimSpace(val)
	if data.FilterURLs.SetStatus == "" {
		data.FilterURLs = buildBoardFilterURLs(data)
	}
	u := data.FilterURLs
	var setPrefix, clearURL, cur string
	switch key {
	case "project":
		setPrefix, clearURL, cur = u.SetProject, u.ClearProject, data.SelectedProj
	case "status":
		if strings.EqualFold(strings.TrimSpace(data.SelectedStatus), val) && val != "active" {
			return u.ResetStatus
		}
		if val == "" {
			return u.ResetStatus
		}
		return u.SetStatus + url.QueryEscape(val)
	case "kind":
		setPrefix, clearURL, cur = u.SetKind, u.ClearKind, data.SelectedKind
	case "priority":
		setPrefix, clearURL, cur = u.SetPriority, u.ClearPriority, data.SelectedPriority
	case "severity":
		setPrefix, clearURL, cur = u.SetSeverity, u.ClearSeverity, data.SelectedSeverity
	case "topic":
		setPrefix, clearURL, cur = u.SetTopic, u.ClearTopic, data.SelectedTopic
	case "label":
		setPrefix, clearURL, cur = u.SetLabel, u.ClearLabel, data.SelectedLabel
	}
	if val == "" || strings.EqualFold(strings.TrimSpace(cur), val) {
		return clearURL
	}
	return setPrefix + url.QueryEscape(val)
}

func githubAuthor(t model.Ticket) string {
	if t.Context == nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(t.Context["author"]), "@")
}

func displayReporter(t model.Ticket) string {
	if author := githubAuthor(t); author != "" && t.IsGitHub() {
		return "@" + author
	}
	return shortActorName(t.Reporter)
}

func reporterTitle(t model.Ticket) string {
	if author := githubAuthor(t); author != "" && t.IsGitHub() {
		return fmt.Sprintf("GitHub author: @%s (synced via %s)", author, t.Reporter)
	}
	return "Reporter: " + t.Reporter
}

func externalShortRef(t model.Ticket) string {
	if t.ExternalRef == nil {
		return ""
	}
	if i := strings.LastIndex(t.ExternalRef.Key, "#"); i >= 0 {
		num := t.ExternalRef.Key[i+1:]
		if t.ExternalRef.Kind == "pr" {
			return "PR #" + num
		}
		return "#" + num
	}
	return t.ExternalBadge()
}

func renderReporterHTML(lctx LinkContext, t model.Ticket) template.HTML {
	if author := githubAuthor(t); author != "" && t.IsGitHub() {
		esc := template.HTMLEscapeString(author)
		return template.HTML(fmt.Sprintf(
			`<a class="inspector-actor" href="https://github.com/%s" target="_blank" rel="noopener noreferrer">@%s</a> <span class="muted">(via GitHub sync)</span>`,
			esc, esc,
		))
	}
	return lctx.ActorLink(t.Reporter, shortActorName(t.Reporter), "inspector-actor")
}

func buildUpstreamPreview(ticketBody string, comments []model.Comment) (string, []UpstreamCommentOption) {
	var parts []string
	if b := strings.TrimSpace(model.NormalizeEscapedNewlines(ticketBody)); b != "" {
		parts = append(parts, b)
	}
	var opts []UpstreamCommentOption
	for _, c := range comments {
		cBody := strings.TrimSpace(model.NormalizeEscapedNewlines(c.Body))
		if cBody == "" {
			continue
		}
		vis := c.EffectiveVisibility()
		isPublic := vis == model.VisibilityPublic
		author := strings.TrimSpace(c.Author)
		opts = append(opts, UpstreamCommentOption{
			ID:         c.ID,
			Author:     author,
			Visibility: vis,
			Body:       cBody,
			Selected:   isPublic,
		})
		if isPublic {
			label := c.ID
			if author != "" {
				label += " · " + author
			}
			parts = append(parts, fmt.Sprintf("Comment (%s):\n%s", label, cBody))
		}
	}
	return strings.Join(parts, "\n\n---\n\n"), opts
}

// ReadCSS returns the stylesheet bytes (from disk in --dev mode, embedded otherwise).
func (r *Renderer) ReadCSS() ([]byte, error) {
	if r.devMode {
		if b, err := os.ReadFile(filepath.Join(r.devDir, "static", "style.css")); err == nil {
			return b, nil
		}
	}
	return embeddedFS.ReadFile("static/style.css")
}

// ReadFavicon returns the SVG favicon bytes (from disk in --dev mode, embedded otherwise).
func (r *Renderer) ReadFavicon() ([]byte, error) {
	if r.devMode {
		if b, err := os.ReadFile(filepath.Join(r.devDir, "static", "favicon.svg")); err == nil {
			return b, nil
		}
	}
	return embeddedFS.ReadFile("static/favicon.svg")
}

// DevDir returns the filesystem directory used for templates and static assets in dev mode.
func (r *Renderer) DevDir() string {
	return r.devDir
}

func (r *Renderer) loadTemplate(name string) (*template.Template, error) {
	if r.devMode {
		p := filepath.Join(r.devDir, "templates", name)
		if b, err := os.ReadFile(p); err == nil {
			return template.New(name).Funcs(r.funcs).Parse(string(b))
		}
		b, err := embeddedFS.ReadFile("templates/" + name)
		if err != nil {
			return nil, fmt.Errorf("read embedded template %s: %w", name, err)
		}
		return template.New(name).Funcs(r.funcs).Parse(string(b))
	}

	r.cache.mu.RLock()
	if tmpl, ok := r.cache.tmpls[name]; ok {
		r.cache.mu.RUnlock()
		return tmpl, nil
	}
	r.cache.mu.RUnlock()

	r.cache.mu.Lock()
	defer r.cache.mu.Unlock()
	if tmpl, ok := r.cache.tmpls[name]; ok {
		return tmpl, nil
	}
	b, err := embeddedFS.ReadFile("templates/" + name)
	if err != nil {
		return nil, fmt.Errorf("read embedded template %s: %w", name, err)
	}
	tmpl, err := template.New(name).Funcs(r.funcs).Parse(string(b))
	if err != nil {
		return nil, err
	}
	if r.cache.tmpls == nil {
		r.cache.tmpls = make(map[string]*template.Template, 2)
	}
	r.cache.tmpls[name] = tmpl
	return tmpl, nil
}

func formatRelativeTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < 10*time.Second:
		return "just now"
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 14*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.UTC().Format("Jan 2")
	}
}

func describeFeedbackStyle(raw string) (string, string) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", ""
	case "papercuts-and-repros":
		return "Papercuts & Repros", "Welcomes small UX friction, papercuts, and minimal bug reproductions — file issues instead of silently working around them."
	case "papercuts-repros-and-discussions":
		return "Papercuts, Repros & Discussions", "Welcomes UX papercuts, minimal bug reproductions, missing capabilities, and open design/architecture discussions."
	case "design-discussions-welcome":
		return "Design Discussions Welcome", "Encourages early architecture questions, trade-off threads, and proposals alongside bug reports."
	case "include-logs-and-version":
		return "Include Logs & Version", "Prefers concrete bug reports that attach relevant command output, logs, and exact tool/commit versions."
	default:
		parts := strings.Split(strings.ReplaceAll(raw, "_", "-"), "-")
		for i, p := range parts {
			if len(p) > 0 {
				parts[i] = strings.ToUpper(p[:1]) + p[1:]
			}
		}
		return strings.Join(parts, " "), fmt.Sprintf("Custom project preference (%s) guiding agents and humans on what details to include when filing tickets.", raw)
	}
}

func renderHumanAuthBadge(sb SidebarData) template.HTML {
	if sb.HumanAuthenticated {
		return template.HTML(`<span class="human-auth-badge human-verified" title="Valid host-signed human browser session">Certified Human</span>`)
	}
	cmd := "flapboard auth browser"
	if origin := strings.TrimSpace(sb.HumanAuthOrigin); origin != "" {
		cmd += " --url " + origin
	}
	escapedCmd := html.EscapeString(cmd)
	return template.HTML(fmt.Sprintf(
		`<details class="human-auth-badge human-unverified"><summary class="human-auth-summary" title="Human approval locked — click for unlock command">Allegedly a Bot (unverified)</summary><div class="human-auth-hint"><p>Human approvals require a host-signed session cookie. Run on the host:</p><code>%s</code></div></details>`,
		escapedCmd,
	))
}

// TicketGraphRow is one ticket in the ticket page's dependency diagram and linked list. Every
// fact comes from the same model.TicketGraph the agent API returns; nothing is inferred.
type TicketGraphRow struct {
	ID          string
	DisplayID   string
	Href        string
	Title       string
	Project     string
	Status      string
	StatusLabel string
	Fulfillment string
	Attribution string
	Via         string
	Active      bool
	Declined    bool
	HasRequest  bool
	Current     bool
	Cycle       bool
	Depth       int
	ExpandHref  string
	RetryHref   string
	Expanded    bool
	SubStale    bool
	SubPartial  bool
	SubReasons  []string
	Sub         []TicketGraphRow
	SubLinks    []string
}

// TicketGraphGroup is one project's contribution in one direction. Groups expand and collapse.
type TicketGraphGroup struct {
	Project string
	Rows    []TicketGraphRow
}

// TicketGraphView is the template model for the ticket page dependency diagram (TG-D11).
type TicketGraphView struct {
	Unavailable   bool
	Stale         bool
	Root          TicketGraphRow
	Prereqs       []TicketGraphGroup
	Dependents    []TicketGraphGroup
	Declined      []TicketGraphRow
	Links         []string
	Issues        []string
	Complete      bool
	Empty         bool
	Status        string
	Reasons       []string
	HasMore       bool
	NextHref      string
	RefreshHref   string
	ExpandID      string
	ExpandFound   bool
	ExpandMissing bool
	CollapseHref  string
}

// graphHref builds the diagram's own state link: the page cursor and the one expanded row.
func graphHref(cursor, expand string) string {
	q := url.Values{}
	if cursor != "" {
		q.Set("graph_cursor", cursor)
	}
	if expand != "" {
		q.Set("graph_expand", expand)
	}
	if len(q) == 0 {
		return "#dependency-graph"
	}
	return "?" + q.Encode() + "#dependency-graph"
}

func graphStatusLabel(s string) string {
	return strings.ReplaceAll(s, "_", " ")
}

func graphAttributionText(a model.GraphAttribution) string {
	if a.State != "recorded" {
		return a.State
	}
	out := "recorded"
	if a.Actor != "" {
		out += " by " + a.Actor
	}
	if a.Project != "" {
		out += " in " + a.Project
	}
	if a.DeclaredAt != nil {
		out += " at " + a.DeclaredAt.UTC().Format(time.RFC3339)
	}
	return out
}

func graphRowFor(n model.GraphNode, ok bool, id string) TicketGraphRow {
	if !ok {
		return TicketGraphRow{ID: id, DisplayID: id, Href: "/tickets/" + url.PathEscape(id), Title: "(not in this read)"}
	}
	return TicketGraphRow{
		ID:          n.ID,
		DisplayID:   n.DisplayID,
		Href:        "/tickets/" + url.PathEscape(n.ID),
		Title:       n.Title,
		Project:     n.Project,
		Status:      n.Status,
		StatusLabel: graphStatusLabel(n.Status),
		Fulfillment: n.Fulfillment,
		Active:      n.Status == "in_progress",
		Declined:    n.Fulfillment == model.FulfillmentDeclined,
		HasRequest:  n.Request != nil,
		Current:     n.IsRoot,
	}
}

// buildTicketGraphView converts a policy-filtered graph read into the ticket page model. A nil
// graph with unavailable set keeps the ticket context and marks the diagram stale for refresh.
// expansion is the one-level read of expandID (a direct neighbour); each ticket appears once.
func buildTicketGraphView(root model.Ticket, g *model.TicketGraph, unavailable bool, cursor, expandID string, expansion *model.TicketGraph, expandUnavailable bool) *TicketGraphView {
	refresh := graphHref(cursor, expandID)
	if g == nil || unavailable {
		return &TicketGraphView{
			Unavailable: true,
			Stale:       true,
			Root:        TicketGraphRow{ID: root.ID, DisplayID: root.DisplayID(), Href: "/tickets/" + url.PathEscape(root.ID), Title: root.Title, Project: root.Project, Status: root.Status, StatusLabel: graphStatusLabel(root.Status), Current: true},
			RefreshHref: refresh,
		}
	}
	byID := map[string]model.GraphNode{}
	for _, n := range g.Nodes {
		byID[n.ID] = n
	}
	v := &TicketGraphView{
		Complete:     g.Complete,
		Reasons:      g.IncompleteReasons,
		HasMore:      g.Pagination.HasMore,
		RefreshHref:  refresh,
		ExpandID:     expandID,
		CollapseHref: graphHref(cursor, ""),
	}
	if rn, ok := byID[g.RootID]; ok {
		v.Root = graphRowFor(rn, true, g.RootID)
	} else {
		v.Root = graphRowFor(model.GraphNode{ID: root.ID, DisplayID: root.DisplayID(), Title: root.Title, Project: root.Project, Status: root.Status, Fulfillment: model.DependencyFulfillment(root), IsRoot: true}, true, root.ID)
	}
	v.Root.Href = "/tickets/" + url.PathEscape(root.ID)
	if g.Pagination.HasMore && g.Pagination.NextCursor != "" {
		// Advancing to another page clears graph_expand so pagination never fails when the
		// previously expanded row is absent from the next page.
		v.NextHref = graphHref(g.Pagination.NextCursor, "")
	}
	upIDs, downIDs := map[string]bool{}, map[string]bool{}
	for _, e := range g.Edges {
		if e.To == g.RootID && e.From != g.RootID {
			upIDs[e.From] = true
		}
		if e.From == g.RootID && e.To != g.RootID {
			downIDs[e.To] = true
		}
	}
	// seen holds every ticket already rendered anywhere in the diagram, so a shared ticket appears once.
	seen := map[string]bool{g.RootID: true}
	upGroups := map[string]*TicketGraphGroup{}
	downGroups := map[string]*TicketGraphGroup{}
	add := func(groups map[string]*TicketGraphGroup, id string, attr model.GraphAttribution) {
		if seen[id] {
			return
		}
		seen[id] = true
		n, ok := byID[id]
		row := graphRowFor(n, ok, id)
		row.Attribution = graphAttributionText(attr)
		row.Cycle = upIDs[id] && downIDs[id]
		grp := groups[row.Project]
		if grp == nil {
			grp = &TicketGraphGroup{Project: row.Project}
			groups[row.Project] = grp
		}
		grp.Rows = append(grp.Rows, row)
	}
	for _, e := range g.Edges {
		switch {
		case e.From == g.RootID && e.To == g.RootID:
			v.Links = append(v.Links, fmt.Sprintf("%s links to itself (%s)", root.DisplayID(), graphAttributionText(e.Attribution)))
		case e.To == g.RootID:
			add(upGroups, e.From, e.Attribution)
		case e.From == g.RootID:
			add(downGroups, e.To, e.Attribution)
		default:
			v.Links = append(v.Links, fmt.Sprintf("%s blocks %s (%s)", e.From, e.To, graphAttributionText(e.Attribution)))
		}
	}
	for id := range upIDs {
		if downIDs[id] {
			v.Links = append(v.Links, fmt.Sprintf("%s is both a prerequisite and a dependent of %s (legacy cycle; shown once as a prerequisite)", id, root.DisplayID()))
		}
	}
	sort.Strings(v.Links)
	v.Prereqs = sortedGraphGroups(upGroups)
	v.Dependents = sortedGraphGroups(downGroups)
	for _, d := range g.DeclinedPrerequisites {
		if seen[d.ID] {
			continue
		}
		seen[d.ID] = true
		n, ok := byID[d.ID]
		row := graphRowFor(n, ok, d.ID)
		row.Declined = true
		row.Depth = d.Depth
		v.Declined = append(v.Declined, row)
	}
	for _, is := range g.Issues {
		v.Issues = append(v.Issues, fmt.Sprintf("%s: %s -> %s", is.Kind, is.From, is.To))
	}
	v.Empty = g.Complete && len(v.Prereqs) == 0 && len(v.Dependents) == 0
	v.Status = "Complete view of visible links"
	if !g.Complete {
		v.Status = "Partial view of visible links; this is not a whole-plan result"
	}
	// A requested expansion that is not a direct link is reported without echoing its ID (it may be hidden).
	v.ExpandMissing = expandID != "" && !expandFoundIn(v, expandID)
	// Every row offers its own one-level toggle; only the requested row expands.
	for _, groups := range [][]TicketGraphGroup{v.Prereqs, v.Dependents} {
		for gi := range groups {
			for ri := range groups[gi].Rows {
				row := &groups[gi].Rows[ri]
				row.ExpandHref = graphHref(cursor, row.ID)
				if row.ID != expandID {
					continue
				}
				v.ExpandFound = true
				row.Expanded = true
				row.ExpandHref = graphHref(cursor, "")
				row.RetryHref = graphHref(cursor, row.ID)
				if expandUnavailable || expansion == nil {
					row.SubStale = true
					continue
				}
				row.SubPartial = !expansion.Complete
				row.SubReasons = expansion.IncompleteReasons
				row.Sub, row.SubLinks = expansionRows(expansion, row.ID, root, seen)
			}
		}
	}
	return v
}

// expansionRows lists the one-level links of an expanded neighbour. Tickets already rendered in the
// diagram are not duplicated as cards; their relationship, direction and attribution are returned in
// links so the expanded row still shows them.
func expansionRows(exp *model.TicketGraph, expandID string, root model.Ticket, seen map[string]bool) ([]TicketGraphRow, []string) {
	byID := map[string]model.GraphNode{}
	for _, n := range exp.Nodes {
		byID[n.ID] = n
	}
	via := map[string]model.GraphAttribution{}
	viaDir := map[string]string{}
	for _, e := range exp.Edges {
		// An edge From->To means From is a prerequisite of To.
		var other, dir string
		switch {
		case e.To == expandID && e.From != expandID:
			other, dir = e.From, "prerequisite of "
		case e.From == expandID && e.To != expandID:
			other, dir = e.To, "dependent of "
		default:
			continue
		}
		via[other] = e.Attribution
		viaDir[other] = dir + displayFor(byID, expandID)
	}
	var rows []TicketGraphRow
	var links []string
	ids := make([]string, 0, len(via))
	for id := range via {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if id == root.ID {
			continue
		}
		if seen[id] {
			links = append(links, fmt.Sprintf("%s is %s (%s)", displayFor(byID, id), viaDir[id], graphAttributionText(via[id])))
			continue
		}
		seen[id] = true
		n, ok := byID[id]
		row := graphRowFor(n, ok, id)
		row.Attribution = graphAttributionText(via[id])
		row.Via = viaDir[id]
		rows = append(rows, row)
	}
	return rows, links
}

func displayFor(byID map[string]model.GraphNode, id string) string {
	if n, ok := byID[id]; ok && n.DisplayID != "" {
		return n.DisplayID
	}
	return id
}

func sortedGraphGroups(m map[string]*TicketGraphGroup) []TicketGraphGroup {
	out := make([]TicketGraphGroup, 0, len(m))
	for _, grp := range m {
		sort.Slice(grp.Rows, func(i, j int) bool { return grp.Rows[i].DisplayID < grp.Rows[j].DisplayID })
		out = append(out, *grp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	return out
}

// expandFoundIn reports whether id is a row in one of the diagram's direct-link groups.
func expandFoundIn(v *TicketGraphView, id string) bool {
	for _, groups := range [][]TicketGraphGroup{v.Prereqs, v.Dependents} {
		for _, grp := range groups {
			for _, row := range grp.Rows {
				if row.ID == id {
					return true
				}
			}
		}
	}
	return false
}

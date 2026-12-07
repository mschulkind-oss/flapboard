package web

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"

	"github.com/mschulkind-oss/flapboard/internal/model"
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
	InboxItem       *ProjectNavItem
	AdoptedProjects []ProjectNavItem
	AllOpenCount    int
	AllTotalCount   int
	SelectedProj    string
	VantageActive   bool
}

// SparkBar is a single vertical bar in an inline SVG histogram sparkline.
type SparkBar struct {
	X      string
	Y      string
	Width  string
	Height string
	Count  int
	Active bool
}

// Sparkline holds precomputed inline SVG histogram bars for a bucketed time series.
type Sparkline struct {
	Width  int
	Height int
	Bars   []SparkBar
	Peak   int
	HasAny bool
}

// BuildSparkline turns bucket counts into crisp inline SVG histogram bars anchored on a baseline.
func BuildSparkline(counts []int, width, height int) Sparkline {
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

	gap := 2.0
	if n > 16 {
		gap = 1.5
	}
	barW := (float64(width) - gap*float64(n-1)) / float64(n)
	if barW < 1.5 {
		barW = 1.5
	}
	maxH := float64(height) - 2.0
	denom := float64(peak)
	if denom < 1 {
		denom = 1
	}

	bars := make([]SparkBar, n)
	for i, v := range counts {
		x := float64(i) * (barW + gap)
		h := 2.0 // quiet baseline tick so empty buckets stay grounded
		active := v > 0
		if active {
			h = 3.0 + (float64(v)/denom)*(maxH-3.0)
		}
		y := float64(height) - h
		bars[i] = SparkBar{
			X:      fmt.Sprintf("%.1f", x),
			Y:      fmt.Sprintf("%.1f", y),
			Width:  fmt.Sprintf("%.1f", barW),
			Height: fmt.Sprintf("%.1f", h),
			Count:  v,
			Active: active,
		}
	}
	sp.Bars = bars
	return sp
}

// FlowOverview summarizes live concourse health and throughput for human operators.
type FlowOverview struct {
	ActiveCount      int // open + triaged + in_progress + needs_info
	WaitingCount     int // open (untriaged)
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
	Sidebar         SidebarData
	SelectedDetail  *ProjectNavItem
	Flow            FlowOverview
	Projects        []string
	Statuses        []string
	Kinds           []string
	SelectedProj    string
	SelectedStatus  string
	SelectedKind    string
	SelectedWindow  string
	Query           string
	Tickets         []BoardRow
	RecentlyCleared []BoardRow
	FiledByTickets  []BoardRow
	TickerTickets   []BoardRow
	DevMode         bool
	ReadOnly        bool
	TotalCount      int
	FiledByCount    int
}

// BoardRow represents a single row on the split-flap board.
type BoardRow struct {
	Ticket       model.Ticket
	DisplayID    string
	Snippet      string
	CommentCount int
}

// TicketPageData is the template model for GET /tickets/{id}.
type TicketPageData struct {
	Sidebar      SidebarData
	ProjectInfo  *ProjectNavItem
	Ticket       model.Ticket
	DisplayID    string
	BodyHTML     template.HTML
	ContextItems []ContextItem
	CommentCount int
	CommentTree  []*RenderedCommentNode
	DevMode      bool
	ReadOnly     bool
}

// RenderedCommentNode pairs a comment tree node with its safely rendered Markdown HTML.
type RenderedCommentNode struct {
	Comment  model.Comment
	BodyHTML template.HTML
	Children []*RenderedCommentNode
	Depth    int
}

// Renderer serves the embedded (or disk-reloaded in --dev) read-only Web UI.
type Renderer struct {
	devMode  bool
	readOnly bool
	devDir   string
	linkCfg  LinkConfig
	md       goldmark.Markdown
	funcs    template.FuncMap
	tmplMu   sync.RWMutex
	tmpls    map[string]*template.Template
}

// NewRenderer creates a Renderer. When devMode is true, templates and CSS are read
// from devDir on every request for live reload.
func NewRenderer(devMode bool, devDir string, opts ...RendererOption) *Renderer {
	if devDir == "" {
		devDir = filepath.Join("internal", "web")
	}
	r := &Renderer{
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
		},
	}
	for _, opt := range opts {
		opt(r)
	}
	if !r.devMode {
		r.tmpls = make(map[string]*template.Template, 2)
		_, _ = r.loadTemplate("board.html")
		_, _ = r.loadTemplate("ticket.html")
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
		sb.AllOpenCount += s.OpenCount
		sb.AllTotalCount += s.TotalCount

		itemCopy := item
		bySlug[s.Slug] = &itemCopy
		if item.IsInbox {
			sb.InboxItem = &itemCopy
		} else {
			sb.AdoptedProjects = append(sb.AdoptedProjects, item)
		}
	}
	return sb, bySlug
}

// RenderMarkdown converts Markdown to safe HTML (goldmark omits raw HTML by default)
// and auto-links Vantage/GitHub docs, commits, repos, and ticket IDs.
func (r *Renderer) RenderMarkdown(src string, ctx LinkContext) template.HTML {
	var buf bytes.Buffer
	if err := r.md.Convert([]byte(src), &buf); err != nil {
		return template.HTML(template.HTMLEscapeString(src))
	}
	return template.HTML(LinkifyHTML(buf.String(), ctx))
}

// RenderBoard renders the split-flap board page.
func (r *Renderer) RenderBoard(w io.Writer, data BoardData) error {
	tmpl, err := r.loadTemplate("board.html")
	if err != nil {
		return err
	}
	data.DevMode = r.devMode
	data.ReadOnly = r.readOnly
	return tmpl.Execute(w, data)
}

// RenderTicket renders a single ticket detail page.
func (r *Renderer) RenderTicket(w io.Writer, t model.Ticket, comments []model.Comment, summaries []model.ProjectSummary, outgoing map[string][2]int) error {
	tmpl, err := r.loadTemplate("ticket.html")
	if err != nil {
		return err
	}
	sb, bySlug := r.BuildSidebar(summaries, outgoing, t.Project)
	projInfo := bySlug[t.Project]

	var repo string
	var meta map[string]string
	for _, s := range summaries {
		if s.Slug == t.Project {
			repo = s.Repo
			meta = s.Metadata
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

	var keys []string
	for k := range t.Context {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	contextItems := make([]ContextItem, 0, len(keys))
	for _, k := range keys {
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

	var buildRendered func(nodes []*model.CommentNode) []*RenderedCommentNode
	buildRendered = func(nodes []*model.CommentNode) []*RenderedCommentNode {
		if len(nodes) == 0 {
			return nil
		}
		out := make([]*RenderedCommentNode, 0, len(nodes))
		for _, n := range nodes {
			out = append(out, &RenderedCommentNode{
				Comment:  n.Comment,
				BodyHTML: r.RenderMarkdown(n.Comment.Body, lctx),
				Children: buildRendered(n.Children),
				Depth:    n.Depth,
			})
		}
		return out
	}

	return tmpl.Execute(w, TicketPageData{
		Sidebar:      sb,
		ProjectInfo:  projInfo,
		Ticket:       t,
		DisplayID:    t.DisplayID(),
		BodyHTML:     r.RenderMarkdown(t.Body, lctx),
		ContextItems: contextItems,
		CommentCount: len(comments),
		CommentTree:  buildRendered(model.BuildCommentTree(comments)),
		DevMode:      r.devMode,
		ReadOnly:     r.readOnly,
	})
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

// DevSnapshot returns lightweight mtime+size signatures for CSS and HTML/SVG assets under devDir.
func (r *Renderer) DevSnapshot() (cssSig, pageSig string) {
	statSig := func(parts ...string) string {
		fi, err := os.Stat(filepath.Join(append([]string{r.devDir}, parts...)...))
		if err != nil {
			return ""
		}
		return fmt.Sprintf("%d:%d", fi.ModTime().UnixNano(), fi.Size())
	}
	cssSig = statSig("static", "style.css")
	pageSig = strings.Join([]string{
		statSig("templates", "board.html"),
		statSig("templates", "ticket.html"),
		statSig("static", "favicon.svg"),
	}, "|")
	return cssSig, pageSig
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

	r.tmplMu.RLock()
	if tmpl, ok := r.tmpls[name]; ok {
		r.tmplMu.RUnlock()
		return tmpl, nil
	}
	r.tmplMu.RUnlock()

	r.tmplMu.Lock()
	defer r.tmplMu.Unlock()
	if tmpl, ok := r.tmpls[name]; ok {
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
	if r.tmpls == nil {
		r.tmpls = make(map[string]*template.Template, 2)
	}
	r.tmpls[name] = tmpl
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

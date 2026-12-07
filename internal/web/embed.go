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
	"time"

	"github.com/yuin/goldmark"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

//go:embed templates/*.html static/*.css
var embeddedFS embed.FS

// BoardData is the template model for GET /.
type BoardData struct {
	Projects       []string
	Statuses       []string
	Kinds          []string
	SelectedProj   string
	SelectedStatus string
	SelectedKind   string
	Query          string
	Tickets        []BoardRow
	DevMode        bool
	TotalCount     int
}

// BoardRow represents a single row on the split-flap board.
type BoardRow struct {
	Ticket    model.Ticket
	DisplayID string
	Snippet   string
}

// TicketPageData is the template model for GET /tickets/{id}.
type TicketPageData struct {
	Ticket       model.Ticket
	DisplayID    string
	BodyHTML     template.HTML
	ContextKeys  []string
	CommentCount int
	CommentTree  []*RenderedCommentNode
	DevMode      bool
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
	devMode bool
	devDir  string
	md      goldmark.Markdown
	funcs   template.FuncMap
}

// NewRenderer creates a Renderer. When devMode is true, templates and CSS are read
// from devDir on every request for live reload.
func NewRenderer(devMode bool, devDir string) *Renderer {
	if devDir == "" {
		devDir = filepath.Join("internal", "web")
	}
	return &Renderer{
		devMode: devMode,
		devDir:  devDir,
		md:      goldmark.New(),
		funcs: template.FuncMap{
			"upper": strings.ToUpper,
			"fmtTime": func(t time.Time) string {
				if t.IsZero() {
					return ""
				}
				return t.UTC().Format("2006-01-02 15:04 UTC")
			},
			"statusClass": func(s string) string {
				return "status-" + strings.ReplaceAll(strings.ToLower(s), "_", "-")
			},
		},
	}
}

// RenderMarkdown converts Markdown to safe HTML (goldmark omits raw HTML by default).
func (r *Renderer) RenderMarkdown(src string) template.HTML {
	var buf bytes.Buffer
	if err := r.md.Convert([]byte(src), &buf); err != nil {
		return template.HTML(template.HTMLEscapeString(src))
	}
	return template.HTML(buf.String())
}

// RenderBoard renders the split-flap board page.
func (r *Renderer) RenderBoard(w io.Writer, data BoardData) error {
	tmpl, err := r.loadTemplate("board.html")
	if err != nil {
		return err
	}
	data.DevMode = r.devMode
	return tmpl.Execute(w, data)
}

// RenderTicket renders a single ticket detail page.
func (r *Renderer) RenderTicket(w io.Writer, t model.Ticket, comments []model.Comment) error {
	tmpl, err := r.loadTemplate("ticket.html")
	if err != nil {
		return err
	}
	var keys []string
	for k := range t.Context {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var buildRendered func(nodes []*model.CommentNode) []*RenderedCommentNode
	buildRendered = func(nodes []*model.CommentNode) []*RenderedCommentNode {
		if len(nodes) == 0 {
			return nil
		}
		out := make([]*RenderedCommentNode, 0, len(nodes))
		for _, n := range nodes {
			out = append(out, &RenderedCommentNode{
				Comment:  n.Comment,
				BodyHTML: r.RenderMarkdown(n.Comment.Body),
				Children: buildRendered(n.Children),
				Depth:    n.Depth,
			})
		}
		return out
	}

	return tmpl.Execute(w, TicketPageData{
		Ticket:       t,
		DisplayID:    t.DisplayID(),
		BodyHTML:     r.RenderMarkdown(t.Body),
		ContextKeys:  keys,
		CommentCount: len(comments),
		CommentTree:  buildRendered(model.BuildCommentTree(comments)),
		DevMode:      r.devMode,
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

func (r *Renderer) loadTemplate(name string) (*template.Template, error) {
	if r.devMode {
		p := filepath.Join(r.devDir, "templates", name)
		if b, err := os.ReadFile(p); err == nil {
			return template.New(name).Funcs(r.funcs).Parse(string(b))
		}
	}
	b, err := embeddedFS.ReadFile("templates/" + name)
	if err != nil {
		return nil, fmt.Errorf("read embedded template %s: %w", name, err)
	}
	return template.New(name).Funcs(r.funcs).Parse(string(b))
}

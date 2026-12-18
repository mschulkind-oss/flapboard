package cli

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

var (
	roadmapStatusRe    = regexp.MustCompile(`\[((?:status|priority|milestone)\s*:[^\]]*)\]`)
	roadmapTicketRe    = regexp.MustCompile(`\b([A-Z][A-Z0-9]*(?:-[A-Z][A-Z0-9]*)*-[0-9]+)\b`)
	roadmapCheckboxRe  = regexp.MustCompile(`^\[([ xX])\]\s+`)
	roadmapLocalLinkRe = regexp.MustCompile(`^\[([^\]]+)\]\(([^)\s]+)\)`)
	roadmapBoldRe      = regexp.MustCompile(`^\*\*([^*]+)\*\*`)
	roadmapListRe      = regexp.MustCompile(`^(?:[-*+]|\d+\.)\s+(.*)$`)
)

func printRoadmapUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `usage: flapboard roadmap <sync|PROJECT> [flags]

Sync a checkout roadmap to the hub, or show a project's synced roadmap.

Subcommands:
  sync      Parse docs/roadmap.md locally and push it to the hub (--project, --file, --root, --url, --token, --json)
  PROJECT   Show the synced roadmap entries for a project (--url, --token, --json)

Examples:
  flapboard roadmap sync --project flapboard
  flapboard roadmap flapboard --json
`)
}

func cmdRoadmap(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printRoadmapUsage(stdout)
		return nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		printRoadmapUsage(stdout)
		return nil
	case "sync":
		return cmdRoadmapSync(args[1:], stdout, stderr)
	}
	return cmdRoadmapList(args, stdout, stderr)
}

// readFrontmatterOrEmpty loads one local doc's frontmatter. A missing or unreadable file
// returns false so the caller leaves visibility to hub sidecar resolution.
func readFrontmatterOrEmpty(root, repoPath string) (docFrontmatter, bool) {
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(repoPath)))
	if err != nil {
		return docFrontmatter{}, false
	}
	fm, _, err := splitFrontmatter(raw)
	if err != nil {
		return docFrontmatter{}, false
	}
	return fm, true
}

// fenceRun returns the leading run of a Markdown code fence (``` or ~~~, at least three
// characters) at the start of s, or "" when s does not open or close a fence.
func fenceRun(s string) string {
	if len(s) < 3 || (s[0] != '`' && s[0] != '~') {
		return ""
	}
	n := 0
	for n < len(s) && s[n] == s[0] {
		n++
	}
	if n < 3 {
		return ""
	}
	return s[:n]
}

// parseRoadmapMarkdown parses plain prose roadmap lists. roadmapPath is the repo-relative
// roadmap file; local .md link targets resolve relative to its directory. Fenced code
// blocks are skipped entirely so examples never become entries or change section state.
func parseRoadmapMarkdown(content string, roadmapPath, root string) ([]model.RoadmapEntry, []string) {
	entries := []model.RoadmapEntry{}
	var warnings []string
	section := ""
	milestone := ""
	seenH2 := false
	fence := ""
	var cur *model.RoadmapEntry
	roadmapPath = model.NormalizeRepoPath(roadmapPath)

	flush := func() {
		if cur != nil {
			cur.Body = strings.TrimSpace(cur.Body)
			entries = append(entries, *cur)
			cur = nil
		}
	}

	scanner := bufio.NewScanner(strings.NewReader(content))
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), " \t\r")
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if r := fenceRun(trimmed); r != "" && r[0] == fence[0] && len(r) >= len(fence) && len(r) == len(trimmed) {
				fence = ""
			}
			continue
		}
		if r := fenceRun(trimmed); r != "" {
			fence = r
			continue
		}
		switch {
		case strings.HasPrefix(line, "## "):
			flush()
			seenH2 = true
			section = strings.TrimSpace(strings.TrimPrefix(line, "## "))
			milestone = ""
			continue
		case strings.HasPrefix(line, "### "):
			flush()
			heading := strings.TrimSpace(strings.TrimPrefix(line, "### "))
			if seenH2 {
				milestone = heading
			} else {
				section = heading
				milestone = ""
			}
			continue
		case strings.HasPrefix(line, "# "):
			flush()
			continue
		}
		if m := roadmapListRe.FindStringSubmatch(line); m != nil && line == strings.TrimLeft(line, " \t") {
			flush()
			cur = parseRoadmapItem(m[1], roadmapPath, root, section, milestone, &warnings)
			continue
		}
		if cur == nil {
			continue
		}
		if trimmed == "" {
			flush()
			continue
		}
		if line != strings.TrimLeft(line, " \t") {
			// Indented continuation lines may carry inline metadata and ticket mentions.
			trimmed = applyRoadmapInline(cur, trimmed, &warnings)
			if trimmed == "" {
				continue
			}
		}
		if cur.Body != "" {
			cur.Body += "\n"
		}
		cur.Body += trimmed
	}
	flush()
	return entries, warnings
}

// applyRoadmapInline applies inline [status/priority/milestone] metadata from one line of
// an item, collects its originating ticket IDs, and returns the line without metadata.
func applyRoadmapInline(e *model.RoadmapEntry, text string, warnings *[]string) string {
	locs := roadmapStatusRe.FindAllStringSubmatchIndex(text, -1)
	if len(locs) > 0 {
		var b strings.Builder
		last := 0
		for _, loc := range locs {
			b.WriteString(text[last:loc[0]])
			last = loc[1]
			for _, pair := range strings.Split(text[loc[2]:loc[3]], ",") {
				k, v, ok := strings.Cut(pair, ":")
				if !ok {
					continue
				}
				k = strings.ToLower(strings.TrimSpace(k))
				v = strings.TrimSpace(v)
				switch k {
				case "status":
					if slices.Contains(model.ValidStatuses, v) {
						e.Status = v
					} else {
						*warnings = append(*warnings, fmt.Sprintf("unknown status %q in %q", v, text))
					}
				case "priority":
					if slices.Contains(model.ValidPriorities, v) {
						e.Priority = v
					} else {
						*warnings = append(*warnings, fmt.Sprintf("unknown priority %q in %q", v, text))
					}
				case "milestone":
					if v != "" {
						e.Milestone = v
					}
				}
			}
		}
		b.WriteString(text[last:])
		text = strings.TrimSpace(b.String())
	}
	for _, id := range roadmapTicketRe.FindAllString(text, -1) {
		if !slices.Contains(e.OriginatingTickets, id) {
			e.OriginatingTickets = append(e.OriginatingTickets, id)
		}
	}
	return text
}

func parseRoadmapItem(text, roadmapPath, root, section, milestone string, warnings *[]string) *model.RoadmapEntry {
	e := &model.RoadmapEntry{
		RoadmapPath: roadmapPath,
		Section:     section,
		Milestone:   milestone,
	}
	text = strings.TrimSpace(text)
	if m := roadmapCheckboxRe.FindStringSubmatch(text); m != nil {
		if m[1] != " " {
			e.Status = "resolved"
		}
		text = strings.TrimSpace(text[len(m[0]):])
	}
	text = applyRoadmapInline(e, text, warnings)

	rest := ""
	if m := roadmapLocalLinkRe.FindStringSubmatch(text); m != nil {
		e.Title = strings.TrimSpace(m[1])
		rest = text[len(m[0]):]
		if isLocalMarkdownLink(m[2]) {
			target := m[2]
			if i := strings.IndexByte(target, '#'); i >= 0 {
				target = target[:i]
			}
			e.DocPath = model.NormalizeRepoPath(path.Join(path.Dir(roadmapPath), target))
		}
	} else if m := roadmapBoldRe.FindStringSubmatch(text); m != nil {
		e.Title = strings.TrimRight(strings.TrimSpace(m[1]), ".:")
		rest = text[len(m[0]):]
	} else {
		cut, sepLen := -1, 0
		for _, sep := range []string{". ", " — ", " - "} {
			if i := strings.Index(text, sep); i >= 0 && (cut < 0 || i < cut) {
				cut, sepLen = i, len(sep)
			}
		}
		title := text
		if cut >= 0 {
			title = text[:cut]
			rest = text[cut+sepLen:]
		}
		e.Title = strings.TrimSpace(title)
	}
	rest = strings.TrimSpace(strings.TrimLeft(rest, " -–—:"))
	if rest != "" {
		e.Body = rest
	}

	if e.DocPath != "" {
		if fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(e.DocPath))); err == nil && fi.Mode().IsRegular() {
			if fm, ok := readFrontmatterOrEmpty(root, e.DocPath); ok {
				vis, tags := resolveFrontmatterVisibility(fm)
				e.Visibility = vis
				e.AudienceTags = tags
			}
		}
	}
	if e.Title == "" {
		e.Title = text
	}
	return e
}

// isLocalMarkdownLink reports whether a link target is a repo-relative .md path (not a
// URL, mailto:, or bare #anchor). A #fragment or ?query on the path is ignored.
func isLocalMarkdownLink(target string) bool {
	if strings.Contains(target, "://") || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "mailto:") {
		return false
	}
	base := target
	if i := strings.IndexAny(base, "#?"); i >= 0 {
		base = base[:i]
	}
	return strings.HasSuffix(strings.ToLower(base), ".md")
}

// repoRelative converts a local file path under root to a normalized repo path.
func repoRelative(root, file string) (string, error) {
	p := file
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q escapes --root %q", file, root)
	}
	return model.NormalizeRepoPath(filepath.ToSlash(rel)), nil
}

func cmdRoadmapSync(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("roadmap sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	project := fs.String("project", "", "project slug (defaults to FLAPBOARD_ACTOR)")
	file := fs.String("file", defaultRoadmapFile, "roadmap Markdown file, relative to --root")
	root := fs.String("root", ".", "repository checkout root")
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	repo := fs.String("repo", "", "source repository (owner/name) recorded as provenance")
	revision := fs.String("revision", "", "source revision recorded as provenance")
	jsonOut := fs.Bool("json", false, "output JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard roadmap sync [--project <slug>] [--file <path>] [--root <dir>] [--repo <repo>] [--revision <rev>] [--url <url>] [--token <tok>] [--json]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument(s): %s", strings.Join(fs.Args(), " "))
	}
	slug, err := resolveProjectSlug(*project)
	if err != nil {
		return err
	}
	rootAbs, err := resolveRoot(*root)
	if err != nil {
		return err
	}
	repoPath, err := repoRelative(rootAbs, *file)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(filepath.Join(rootAbs, filepath.FromSlash(repoPath)))
	if err != nil {
		return fmt.Errorf("read roadmap %s: %w", repoPath, err)
	}
	entries, warnings := parseRoadmapMarkdown(string(raw), repoPath, rootAbs)
	snap := model.RoadmapSnapshot{Entries: entries}
	// Provenance is sent only when given; a non-empty raw value counts as sent, so the hub can refuse it.
	if *repo != "" {
		snap.SourceRepo = *repo
	}
	if *revision != "" {
		snap.SourceRevision = *revision
	}

	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	var res roadmapSyncResponse
	if err := c.doJSON(http.MethodPost, "/v1/projects/"+url.PathEscape(slug)+"/roadmap/sync", snap, "", &res); err != nil {
		var hs *httpStatusError
		if errors.As(err, &hs) && hs.code == "roadmap_source_mismatch" {
			return fmt.Errorf("%w\nhint: --repo must match the project's effective roadmap source; run 'flapboard roadmap-version list %s' to see it", err, slug)
		}
		return err
	}
	for _, w := range warnings {
		_, _ = fmt.Fprintln(stderr, "warning: "+w)
	}
	if *jsonOut {
		return writeIndentedJSON(stdout, res)
	}
	_, _ = fmt.Fprintf(stdout, "roadmap synced: project=%s entries=%d content_hash=%s no_op=%v\n", slug, len(entries), res.ContentHash, res.NoOp)
	return nil
}

// roadmapSyncResponse mirrors the hub's POST /v1/projects/{slug}/roadmap/sync result.
type roadmapSyncResponse struct {
	Project     string    `json:"project"`
	ContentHash string    `json:"content_hash"`
	NoOp        bool      `json:"no_op"`
	Warnings    []string  `json:"warnings,omitempty"`
	SyncedAt    time.Time `json:"synced_at"`
}

// roadmapListPayload mirrors GET /v1/projects/{slug}/roadmap.
type roadmapListPayload struct {
	Project     string               `json:"project"`
	ContentHash string               `json:"content_hash"`
	SyncedAt    time.Time            `json:"synced_at"`
	Entries     []model.RoadmapEntry `json:"entries"`
}

func cmdRoadmapList(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("roadmap", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	jsonOut := fs.Bool("json", false, "output JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard roadmap <project> [--url <url>] [--token <tok>] [--json]")
		fs.PrintDefaults()
	}
	positionals, err := parseVariadicFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 1 {
		return fmt.Errorf("roadmap expects exactly one project slug, got %d\n%s", len(positionals), "usage: flapboard roadmap <project> [--json]")
	}
	slug := strings.ToLower(strings.TrimSpace(positionals[0]))

	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	var resp roadmapListPayload
	if err := c.doJSON(http.MethodGet, "/v1/projects/"+url.PathEscape(slug)+"/roadmap", nil, "", &resp); err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(stdout, resp)
	}
	_, _ = fmt.Fprintf(stdout, "roadmap: %s (content_hash=%s)\n", emptyDash(resp.Project), emptyDash(resp.ContentHash))
	if len(resp.Entries) == 0 {
		_, _ = fmt.Fprintln(stdout, "entries: (none)")
		return nil
	}
	for _, e := range resp.Entries {
		_, _ = fmt.Fprintf(stdout, "  [%s] %s\n", emptyDash(e.Section), e.Title)
		_, _ = fmt.Fprintf(stdout, "      repo_key=%s status=%s priority=%s milestone=%s ticket=%s visibility=%s\n",
			emptyDash(e.RepoKey), emptyDash(e.Status), emptyDash(e.Priority), emptyDash(e.Milestone),
			emptyDash(e.MaterializedTicket), emptyDash(e.Visibility))
	}
	return nil
}

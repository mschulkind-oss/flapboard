package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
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

// parseRoadmapMarkdown parses a checkout roadmap via the shared model parser. When root is
// set, each entry with a local DocPath takes its visibility and audience tags from that
// doc's frontmatter; a missing or unreadable doc leaves them to hub sidecar resolution.
func parseRoadmapMarkdown(content string, roadmapPath, root string) ([]model.RoadmapEntry, []string) {
	entries, warnings := model.ParseRoadmapMarkdown(content, roadmapPath)
	if root == "" {
		return entries, warnings
	}
	for i := range entries {
		e := &entries[i]
		if e.DocPath == "" {
			continue
		}
		if fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(e.DocPath))); err == nil && fi.Mode().IsRegular() {
			if fm, ok := readFrontmatterOrEmpty(root, e.DocPath); ok {
				vis, tags := resolveFrontmatterVisibility(fm)
				e.Visibility = vis
				e.AudienceTags = tags
			}
		}
	}
	return entries, warnings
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

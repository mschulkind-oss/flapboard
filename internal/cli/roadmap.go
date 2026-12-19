package cli

import (
	"encoding/json"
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
  sync --retrieve  Ask the hub to retrieve the public roadmap from its configured public source (--project, --url, --token, --json)
  PROJECT   Show the synced roadmap entries and public source verification for a project (--url, --token, --json)

Examples:
  flapboard roadmap sync --project flapboard
  flapboard roadmap sync --project flapboard --retrieve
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
	retrieve := fs.Bool("retrieve", false, "ask the hub to retrieve the public roadmap from its configured public source instead of pushing a local file")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard roadmap sync [--project <slug>] [--file <path>] [--root <dir>] [--repo <repo>] [--revision <rev>] [--url <url>] [--token <tok>] [--json] [--retrieve]")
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
	if *retrieve {
		var refused []string
		fs.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "file", "root", "repo", "revision":
				refused = append(refused, "--"+f.Name)
			}
		})
		if len(refused) > 0 {
			return fmt.Errorf("--retrieve fetches the public roadmap from the hub's configured source and cannot be combined with %s", strings.Join(refused, ", "))
		}
		return cmdRoadmapRetrieve(slug, *baseURL, *token, *jsonOut, stdout, stderr)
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

// roadmapRetrieveResponse mirrors the hub's POST /v1/projects/{slug}/roadmap/retrieve success body.
type roadmapRetrieveResponse struct {
	Project      string                          `json:"project"`
	ContentHash  string                          `json:"content_hash"`
	NoOp         bool                            `json:"no_op"`
	SyncedAt     time.Time                       `json:"synced_at"`
	Verification model.RoadmapVerificationRecord `json:"verification"`
}

// cmdRoadmapRetrieve asks the hub to retrieve the project's public roadmap. It prints the verification
// result honestly: a verified retrieval prints its source link, while 409 and 502 exit non-zero with
// the hub's failure reason.
func cmdRoadmapRetrieve(slug, baseURL, token string, jsonOut bool, stdout, stderr io.Writer) error {
	c, err := newClientWithStderr(baseURL, token, "", stderr)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, c.baseURL+"/v1/projects/"+url.PathEscape(slug)+"/roadmap/retrieve", nil)
	if err != nil {
		return err
	}
	c.applyAuthHeaders(req)
	if c.actor != "" {
		req.Header.Set("X-Actor", c.actor)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	// The hub's error envelope is {"code": <machine code>, "error": <human text>}. The 502 verification
	// failure carries its code in "error", its text in "message", and the verification record.
	var env struct {
		Code         string                          `json:"code"`
		Error        string                          `json:"error"`
		Message      string                          `json:"message"`
		Verification model.RoadmapVerificationRecord `json:"verification"`
	}
	_ = json.Unmarshal(raw, &env)
	switch {
	case resp.StatusCode == http.StatusNotFound && env.Code == "" && env.Error == "":
		return fmt.Errorf("hub returned 404 for roadmap retrieve: the hub predates public roadmap retrieval\nhint: upgrade the hub to a release that supports 'flapboard roadmap sync --retrieve'")
	case resp.StatusCode == http.StatusConflict:
		return fmt.Errorf("public roadmap retrieval is not enabled for %s (code=%s: %s)\nhint: set public_roadmap.enabled and public_roadmap.retrieve in sharing.yaml",
			slug, emptyDash(env.Code), emptyDash(env.Error))
	case resp.StatusCode == http.StatusBadGateway:
		return fmt.Errorf("public roadmap verification failed for %s (code=%s: %s): status=%s reason=%s source_repo=%s source_path=%s verified_at=%s",
			slug, emptyDash(env.Error), emptyDash(env.Message), emptyDash(env.Verification.Status), emptyDash(env.Verification.Reason),
			emptyDash(env.Verification.SourceRepo), emptyDash(env.Verification.SourcePath), verifiedAtText(env.Verification.VerifiedAt))
	case resp.StatusCode >= 400:
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var res roadmapRetrieveResponse
	if err := json.Unmarshal(raw, &res); err != nil {
		return fmt.Errorf("decode retrieve response: %w", err)
	}
	if jsonOut {
		var pass any
		if err := json.Unmarshal(raw, &pass); err != nil {
			return err
		}
		return writeIndentedJSON(stdout, pass)
	}
	v := res.Verification
	_, _ = fmt.Fprintf(stdout, "public roadmap retrieved: project=%s status=%s verified_at=%s source_revision=%s content_hash=%s no_op=%v\n",
		slug, emptyDash(v.Status), verifiedAtText(v.VerifiedAt), emptyDash(v.SourceRevision), emptyDash(res.ContentHash), res.NoOp)
	if v.SourceURL != "" {
		_, _ = fmt.Fprintf(stdout, "source: %s\n", v.SourceURL)
	}
	return nil
}

// verifiedAtText renders a verification timestamp, or a dash when none was recorded.
func verifiedAtText(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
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
	Project            string                           `json:"project"`
	ContentHash        string                           `json:"content_hash"`
	SyncedAt           time.Time                        `json:"synced_at"`
	Entries            []model.RoadmapEntry             `json:"entries"`
	SourceVerification *model.RoadmapVerificationRecord `json:"source_verification,omitempty"`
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
	var raw map[string]any
	if err := c.doJSON(http.MethodGet, "/v1/projects/"+url.PathEscape(slug)+"/roadmap", nil, "", &raw); err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(stdout, raw)
	}
	var resp roadmapListPayload
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "roadmap: %s (content_hash=%s)\n", emptyDash(resp.Project), emptyDash(resp.ContentHash))
	if sv := resp.SourceVerification; sv != nil {
		_, _ = fmt.Fprintf(stdout, "source verification: status=%s verified_at=%s", emptyDash(sv.Status), verifiedAtText(sv.VerifiedAt))
		if sv.SourceURL != "" {
			_, _ = fmt.Fprintf(stdout, " source=%s", sv.SourceURL)
		}
		if sv.Reason != "" {
			_, _ = fmt.Fprintf(stdout, " reason=%s", sv.Reason)
		}
		_, _ = fmt.Fprintln(stdout)
	}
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

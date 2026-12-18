package cli

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultCharterFile = "docs/charter.md"

func printCharterUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage: flapboard charter <command> [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "commands:")
	_, _ = fmt.Fprintln(w, "  show <project> [--json]                  show a project's published charter")
	_, _ = fmt.Fprintln(w, "  publish --project <slug> [--root .] [--file docs/charter.md] [--repo] [--revision]")
	_, _ = fmt.Fprintln(w, "                                           publish a charter file (title = first '# ' heading)")
}

// cmdCharter dispatches `flapboard charter`.
func cmdCharter(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printCharterUsage(stdout)
		return nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		printCharterUsage(stdout)
		return nil
	case "show":
		return cmdCharterShow(args[1:], stdout, stderr)
	case "publish":
		return cmdCharterPublish(args[1:], stdout, stderr)
	}
	return fmt.Errorf("unknown charter command %q\n%s", args[0], "usage: flapboard charter show|publish")
}

// charterPayload mirrors GET /v1/projects/{slug}/charter.
type charterPayload struct {
	Title          string    `json:"title"`
	Body           string    `json:"body"`
	ContentHash    string    `json:"content_hash"`
	PublishedAt    time.Time `json:"published_at"`
	PublishedBy    string    `json:"published_by,omitempty"`
	SourceRepo     string    `json:"source_repo,omitempty"`
	SourceRevision string    `json:"source_revision,omitempty"`
}

// charterPublishResponse mirrors PUT /v1/projects/{slug}/charter.
type charterPublishResponse struct {
	Project     string    `json:"project"`
	ContentHash string    `json:"content_hash"`
	PublishedAt time.Time `json:"published_at"`
	NoOp        bool      `json:"no_op"`
}

func cmdCharterShow(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("charter show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	jsonOut := fs.Bool("json", false, "output JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard charter show <project> [--url <url>] [--token <tok>] [--json]")
		fs.PrintDefaults()
	}
	positionals, err := parseVariadicFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 1 {
		return fmt.Errorf("charter show expects exactly one project slug, got %d\n%s", len(positionals), "usage: flapboard charter show <project> [--json]")
	}
	slug := strings.ToLower(strings.TrimSpace(positionals[0]))
	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	var resp charterPayload
	if err := c.doJSON(http.MethodGet, "/v1/projects/"+url.PathEscape(slug)+"/charter", nil, "", &resp); err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(stdout, resp)
	}
	_, _ = fmt.Fprintf(stdout, "charter: %s (content_hash=%s)\n", slug, emptyDash(resp.ContentHash))
	_, _ = fmt.Fprintln(stdout, resp.Body)
	return nil
}

// charterTitleFromFile returns the first "# " heading, or the file's base name when none exists.
func charterTitleFromFile(raw []byte, repoPath string) string {
	// Split on newlines rather than bufio.Scanner, which stops at a fixed token size and would
	// silently skip a heading that follows a very long line.
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimSpace(rawLine)
		if strings.HasPrefix(line, "# ") {
			if t := strings.TrimSpace(strings.TrimPrefix(line, "# ")); t != "" {
				return t
			}
		}
	}
	return filepath.Base(repoPath)
}

func cmdCharterPublish(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("charter publish", flag.ContinueOnError)
	fs.SetOutput(stderr)
	project := fs.String("project", "", "project slug (defaults to FLAPBOARD_ACTOR)")
	file := fs.String("file", defaultCharterFile, "charter Markdown file, relative to --root")
	root := fs.String("root", ".", "repository checkout root")
	repo := fs.String("repo", "", "source repository (owner/name)")
	revision := fs.String("revision", "", "source revision")
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	jsonOut := fs.Bool("json", false, "output JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard charter publish --project <slug> [--root <dir>] [--file <path>] [--repo <owner/name>] [--revision <rev>] [--url <url>] [--token <tok>] [--json]")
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
		return fmt.Errorf("read charter %s: %w", repoPath, err)
	}
	req := map[string]string{
		"title":           charterTitleFromFile(raw, repoPath),
		"body":            string(raw),
		"source_repo":     *repo,
		"source_revision": *revision,
	}
	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	var resp charterPublishResponse
	if err := c.doJSON(http.MethodPut, "/v1/projects/"+url.PathEscape(slug)+"/charter", req, "", &resp); err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(stdout, resp)
	}
	_, _ = fmt.Fprintf(stdout, "charter published: project=%s content_hash=%s no_op=%v\n", slug, resp.ContentHash, resp.NoOp)
	return nil
}

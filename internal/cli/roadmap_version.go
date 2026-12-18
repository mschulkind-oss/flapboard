package cli

import (
	"bytes"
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

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func printRoadmapVersionUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `usage: flapboard roadmap-version <list|publish|request-refresh|verify> [flags]

Owner workflows for per-audience approved roadmap versions. Owner principals only.

Subcommands:
  list <project>                  show every audience's versions, source and rollback readiness (--json)
  publish --project <slug> --audience <name> [--file docs/roadmap.md] [--root .] [--repo <repo>] [--revision <rev>]
                                  publish a roadmap file as the audience's version; prints the approval URL while pending
  request-refresh --project <slug> --audience <name>
                                  ask for a refresh of one audience's version
  verify --project <slug> [--audience <name> --hash <approved content_hash>] --status verified|failed [--reason <text>]
                                  record a verification result; omitting --audience records the source roadmap's result

Connection flags for every subcommand: --url, --token, --json (list and publish).
`)
}

// cmdRoadmapVersion dispatches `flapboard roadmap-version`.
func cmdRoadmapVersion(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		printRoadmapVersionUsage(stdout)
		return nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		printRoadmapVersionUsage(stdout)
		return nil
	case "list":
		return cmdRoadmapVersionList(args[1:], stdout, stderr)
	case "publish":
		return cmdRoadmapVersionPublish(args[1:], stdout, stderr)
	case "request-refresh":
		return cmdRoadmapVersionRefresh(args[1:], stdout, stderr)
	case "verify":
		return cmdRoadmapVersionVerify(args[1:], stdout, stderr)
	}
	return fmt.Errorf("unknown roadmap-version command %q\n%s", args[0], "usage: flapboard roadmap-version list|publish|request-refresh|verify")
}

// roadmapVersionListing mirrors the owner GET /v1/projects/{slug}/roadmap/versions response for human output.
// --json prints the raw response instead, so fields this struct does not name are never dropped.
type roadmapVersionListing struct {
	Project              string   `json:"project"`
	Repositories         []string `json:"repositories"`
	RoadmapSource        string   `json:"roadmap_source,omitempty"`
	RoadmapSourceInvalid bool     `json:"roadmap_source_invalid"`
	SourceVerification   any      `json:"source_verification,omitempty"`
	RollbackReady        bool     `json:"rollback_ready"`
	RollbackUncovered    []string `json:"rollback_uncovered"`
	SharingErrors        []string `json:"sharing_errors,omitempty"`
	AudienceErrors       []string `json:"audience_errors,omitempty"`
	Audiences            []struct {
		Name              string   `json:"name"`
		Principals        []string `json:"principals"`
		MaintainerUpdates bool     `json:"maintainer_updates"`
		Pending           any      `json:"pending,omitempty"`
		Approved          any      `json:"approved,omitempty"`
		Verification      any      `json:"verification,omitempty"`
		Review            any      `json:"review,omitempty"`
		Superseded        bool     `json:"superseded"`
	} `json:"audiences"`
}

// roadmapVersionPublishResult mirrors POST /v1/projects/{slug}/roadmap/versions/{audience}.
type roadmapVersionPublishResult struct {
	Project     string   `json:"project"`
	Audience    string   `json:"audience"`
	ContentHash string   `json:"content_hash"`
	NoOp        bool     `json:"no_op"`
	Pending     bool     `json:"pending"`
	Approved    bool     `json:"approved"`
	ApprovalURL string   `json:"approval_url,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

// roadmapVerificationBody mirrors the hub's POST /v1/projects/{slug}/roadmap/verification body.
type roadmapVerificationBody struct {
	Audience    string `json:"audience,omitempty"`
	ContentHash string `json:"content_hash,omitempty"`
	Status      string `json:"status"`
	Reason      string `json:"reason,omitempty"`
}

// roadmapVersionFlags holds the connection flags shared by every subcommand.
type roadmapVersionFlags struct {
	fs      *flag.FlagSet
	baseURL *string
	token   *string
	jsonOut *bool
	project *string
	stderr  io.Writer
}

func newRoadmapVersionFlags(name, usage string, stderr io.Writer) *roadmapVersionFlags {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	f := &roadmapVersionFlags{
		fs:      fs,
		baseURL: fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)"),
		token:   fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)"),
		jsonOut: fs.Bool("json", false, "output JSON"),
		project: fs.String("project", "", "project slug"),
		stderr:  stderr,
	}
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, usage)
		fs.PrintDefaults()
	}
	return f
}

func (f *roadmapVersionFlags) client() (*apiClient, error) {
	return newClientWithStderr(*f.baseURL, *f.token, "", f.stderr)
}

func cmdRoadmapVersionList(args []string, stdout, stderr io.Writer) error {
	f := newRoadmapVersionFlags("roadmap-version list", "usage: flapboard roadmap-version list <project> [--url <url>] [--token <tok>] [--json]", stderr)
	positionals, err := parseVariadicFlags(f.fs, args)
	if err != nil {
		return err
	}
	if len(positionals) != 1 {
		return fmt.Errorf("roadmap-version list expects exactly one project slug, got %d\n%s", len(positionals), "usage: flapboard roadmap-version list <project> [--json]")
	}
	slug := strings.ToLower(strings.TrimSpace(positionals[0]))
	c, err := f.client()
	if err != nil {
		return err
	}
	// Keep the raw response for --json so every field the hub sends, including additive ones, is re-emitted.
	var raw json.RawMessage
	if err := c.doJSON(http.MethodGet, "/v1/projects/"+url.PathEscape(slug)+"/roadmap/versions", nil, "", &raw); err != nil {
		return err
	}
	if *f.jsonOut {
		var buf bytes.Buffer
		if err := json.Indent(&buf, raw, "", "  "); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, buf.String())
		return nil
	}
	var resp roadmapVersionListing
	if err := json.Unmarshal(raw, &resp); err != nil {
		return err
	}
	if *f.jsonOut {
		return writeIndentedJSON(stdout, resp)
	}
	_, _ = fmt.Fprintf(stdout, "roadmap versions: %s (roadmap_source=%s rollback_ready=%v)\n", slug, emptyDash(resp.RoadmapSource), resp.RollbackReady)
	if len(resp.RollbackUncovered) > 0 {
		_, _ = fmt.Fprintf(stdout, "rollback_uncovered: %s\n", strings.Join(resp.RollbackUncovered, ", "))
	}
	if len(resp.Audiences) == 0 {
		_, _ = fmt.Fprintln(stdout, "audiences: (none)")
		return nil
	}
	for _, a := range resp.Audiences {
		_, _ = fmt.Fprintf(stdout, "  %s pending=%v approved=%v\n", a.Name, a.Pending != nil, a.Approved != nil)
	}
	return nil
}

func cmdRoadmapVersionPublish(args []string, stdout, stderr io.Writer) error {
	f := newRoadmapVersionFlags("roadmap-version publish", "usage: flapboard roadmap-version publish --project <slug> --audience <name> [--file <path>] [--root <dir>] [--repo <repo>] [--revision <rev>] [--url <url>] [--token <tok>] [--json]", stderr)
	audience := f.fs.String("audience", "", "audience name from sharing.yaml")
	file := f.fs.String("file", defaultRoadmapFile, "roadmap Markdown file, relative to --root")
	root := f.fs.String("root", ".", "repository checkout root")
	repo := f.fs.String("repo", "", "source repository (owner/name)")
	revision := f.fs.String("revision", "", "source revision")
	if err := f.fs.Parse(args); err != nil {
		return err
	}
	if f.fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument(s): %s", strings.Join(f.fs.Args(), " "))
	}
	slug, err := resolveProjectSlug(*f.project)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(*audience)
	if name == "" {
		return errors.New("roadmap-version publish requires --audience <name>")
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
	snap := model.RoadmapSnapshot{Entries: entries, SourceRepo: *repo, SourceRevision: *revision}
	c, err := f.client()
	if err != nil {
		return err
	}
	var res roadmapVersionPublishResult
	path := "/v1/projects/" + url.PathEscape(slug) + "/roadmap/versions/" + url.PathEscape(name)
	if err := c.doJSON(http.MethodPost, path, snap, "", &res); err != nil {
		return roadmapVersionError(err)
	}
	for _, w := range warnings {
		_, _ = fmt.Fprintln(stderr, "warning: "+w)
	}
	if *f.jsonOut {
		return writeIndentedJSON(stdout, res)
	}
	_, _ = fmt.Fprintf(stdout, "roadmap version published: project=%s audience=%s entries=%d content_hash=%s pending=%v approved=%v\n",
		slug, name, len(entries), res.ContentHash, res.Pending, res.Approved)
	if res.Pending && res.ApprovalURL != "" {
		_, _ = fmt.Fprintf(stdout, "approve in the Web UI: %s\n", res.ApprovalURL)
	}
	return nil
}

func cmdRoadmapVersionRefresh(args []string, stdout, stderr io.Writer) error {
	f := newRoadmapVersionFlags("roadmap-version request-refresh", "usage: flapboard roadmap-version request-refresh --project <slug> --audience <name> [--url <url>] [--token <tok>]", stderr)
	audience := f.fs.String("audience", "", "audience name from sharing.yaml")
	if err := f.fs.Parse(args); err != nil {
		return err
	}
	if f.fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument(s): %s", strings.Join(f.fs.Args(), " "))
	}
	slug, err := resolveProjectSlug(*f.project)
	if err != nil {
		return err
	}
	name := strings.TrimSpace(*audience)
	if name == "" {
		return errors.New("roadmap-version request-refresh requires --audience <name>")
	}
	c, err := f.client()
	if err != nil {
		return err
	}
	var res map[string]any
	path := "/v1/projects/" + url.PathEscape(slug) + "/roadmap/versions/" + url.PathEscape(name) + "/refresh"
	if err := c.doJSON(http.MethodPost, path, nil, "", &res); err != nil {
		return roadmapVersionError(err)
	}
	_, _ = fmt.Fprintf(stdout, "refresh requested: project=%s audience=%s\n", slug, name)
	return nil
}

func cmdRoadmapVersionVerify(args []string, stdout, stderr io.Writer) error {
	f := newRoadmapVersionFlags("roadmap-version verify", "usage: flapboard roadmap-version verify --project <slug> [--audience <name> --hash <content_hash>] --status verified|failed [--reason <text>] [--url <url>] [--token <tok>]", stderr)
	audience := f.fs.String("audience", "", "audience whose approved version was checked (omit for the source roadmap)")
	hash := f.fs.String("hash", "", "content_hash of the approved audience version that was checked")
	status := f.fs.String("status", "", "verified or failed")
	reason := f.fs.String("reason", "", "optional reason")
	if err := f.fs.Parse(args); err != nil {
		return err
	}
	if f.fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument(s): %s", strings.Join(f.fs.Args(), " "))
	}
	slug, err := resolveProjectSlug(*f.project)
	if err != nil {
		return err
	}
	st := strings.TrimSpace(*status)
	if st != model.VerificationVerified && st != model.VerificationFailed {
		return fmt.Errorf("--status must be %q or %q", model.VerificationVerified, model.VerificationFailed)
	}
	body := roadmapVerificationBody{
		Audience:    strings.TrimSpace(*audience),
		ContentHash: strings.TrimSpace(*hash),
		Status:      st,
		Reason:      strings.TrimSpace(*reason),
	}
	c, err := f.client()
	if err != nil {
		return err
	}
	if err := c.doJSON(http.MethodPost, "/v1/projects/"+url.PathEscape(slug)+"/roadmap/verification", body, "", &map[string]any{}); err != nil {
		return roadmapVersionError(err)
	}
	target := "source roadmap"
	if body.Audience != "" {
		target = "audience " + body.Audience
	}
	_, _ = fmt.Fprintf(stdout, "verification recorded: project=%s %s status=%s\n", slug, target, st)
	return nil
}

// roadmapVersionError adds the remedy for the hub's refusal codes that a roadmap-version caller can fix.
func roadmapVersionError(err error) error {
	var hs *httpStatusError
	if !errors.As(err, &hs) {
		return err
	}
	switch hs.code {
	case "stale_version":
		return fmt.Errorf("%w\nhint: the version changed; run 'flapboard roadmap-version list' and retry with the current content_hash", err)
	case "no_approved_version":
		return fmt.Errorf("%w\nhint: publish and approve the audience version before verifying it", err)
	case "forbidden":
		return fmt.Errorf("%w\nhint: roadmap-version requires an owner principal for the project", err)
	}
	return err
}

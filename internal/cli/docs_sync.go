package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	iofs "io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"gopkg.in/yaml.v3"
)

// defaultRoadmapFile is excluded from the default docs scan: the roadmap is synced
// by `roadmap sync`, not as a doc.
const defaultRoadmapFile = "docs/roadmap.md"

var docH1Re = regexp.MustCompile(`^#\s+(.+?)\s*$`)

// docFrontmatter is the subset of checkout YAML frontmatter the CLI reads.
// Unknown keys are ignored.
type docFrontmatter struct {
	Title      string `yaml:"title"`
	Visibility string `yaml:"visibility"`
	Audience   any    `yaml:"audience"`
}

// splitFrontmatter separates optional leading YAML frontmatter from the body.
func splitFrontmatter(raw []byte) (docFrontmatter, []byte, error) {
	var fm docFrontmatter
	if !bytes.HasPrefix(raw, []byte("---\n")) && !bytes.HasPrefix(raw, []byte("---\r\n")) {
		return fm, raw, nil
	}
	rest := raw[bytes.IndexByte(raw, '\n')+1:]
	end := -1
	for _, marker := range []string{"\n---\n", "\n---\r\n"} {
		if i := bytes.Index(rest, []byte(marker)); i >= 0 && (end < 0 || i < end) {
			end = i
		}
	}
	if end < 0 {
		if bytes.HasSuffix(rest, []byte("\n---")) {
			end = len(rest) - len("\n---")
		} else {
			return fm, raw, nil
		}
	}
	header := rest[:end]
	body := rest[end:]
	body = bytes.TrimPrefix(body, []byte("\n---\r\n"))
	body = bytes.TrimPrefix(body, []byte("\n---\n"))
	body = bytes.TrimPrefix(body, []byte("\n---"))
	if err := yaml.Unmarshal(header, &fm); err != nil {
		return docFrontmatter{}, nil, fmt.Errorf("parse frontmatter: %w", err)
	}
	return fm, body, nil
}

// audienceList normalizes a YAML audience value (string or list) to tags. Tags are
// trimmed, lowercased, and deduplicated in first-seen order.
func audienceList(v any) []string {
	var raw []string
	switch t := v.(type) {
	case string:
		raw = strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == ' ' })
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok {
				raw = append(raw, s)
			}
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, s := range raw {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// resolveFrontmatterVisibility maps frontmatter visibility and audience to a tier and
// remaining tags. Unknown explicit visibility fails closed to private. When visibility
// is omitted, the most restrictive tier named in audience wins and is removed from tags;
// with no tier present visibility stays empty for hub sidecar resolution.
func resolveFrontmatterVisibility(fm docFrontmatter) (string, []string) {
	tags := audienceList(fm.Audience)
	if v := strings.ToLower(strings.TrimSpace(fm.Visibility)); v != "" {
		return model.NormalizeVisibility(v), tags
	}
	tier := ""
	rank := map[string]int{model.VisibilityPrivate: 0, model.VisibilityPeers: 1, model.VisibilityPublic: 2}
	var rest []string
	for _, t := range tags {
		lt := strings.ToLower(t)
		if _, ok := rank[lt]; ok {
			if tier == "" || rank[lt] < rank[tier] {
				tier = lt
			}
			continue
		}
		rest = append(rest, t)
	}
	return tier, rest
}

// resolveRoot returns the absolute checkout root (default ".").
func resolveRoot(root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		root = "."
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	return abs, nil
}

func resolveProjectSlug(project string) (string, error) {
	slug := strings.ToLower(strings.TrimSpace(project))
	if slug == "" {
		slug = model.CanonicalProject(os.Getenv("FLAPBOARD_ACTOR"))
	}
	if strings.TrimSpace(slug) == "" {
		return "", errors.New("--project is required (or set FLAPBOARD_ACTOR)")
	}
	return slug, nil
}

// docsSyncResponse mirrors the hub's POST /v1/projects/{slug}/docs/sync result.
type docsSyncResponse struct {
	Project     string    `json:"project"`
	ContentHash string    `json:"content_hash"`
	NoOp        bool      `json:"no_op"`
	Count       int       `json:"count"`
	SyncedAt    time.Time `json:"synced_at"`
}

// docsSyncDefaultPath is the default doc scan root.
const docsSyncDefaultPath = "docs"

// collectDocFiles resolves --path arguments under root into sorted, de-duplicated repo paths.
func collectDocFiles(root string, paths []string) ([]string, error) {
	useDefault := len(paths) == 0
	if useDefault {
		paths = []string{docsSyncDefaultPath}
	}
	seen := map[string]bool{}
	var out []string
	add := func(rel string) {
		rel = model.NormalizeRepoPath(filepath.ToSlash(rel))
		if rel == "" || seen[rel] {
			return
		}
		if useDefault && rel == defaultRoadmapFile {
			return
		}
		seen[rel] = true
		out = append(out, rel)
	}
	for _, p := range paths {
		clean := filepath.Clean(filepath.FromSlash(strings.TrimSpace(p)))
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("--path %q escapes --root", p)
		}
		if strings.ContainsAny(clean, "*?[") {
			matches, err := filepath.Glob(filepath.Join(root, clean))
			if err != nil {
				return nil, fmt.Errorf("--path %q: %w", p, err)
			}
			for _, m := range matches {
				rel, err := filepath.Rel(root, m)
				if err != nil {
					return nil, err
				}
				if fi, err := os.Stat(m); err == nil && fi.Mode().IsRegular() && strings.EqualFold(filepath.Ext(m), ".md") {
					add(rel)
				}
			}
			continue
		}
		full := filepath.Join(root, clean)
		fi, err := os.Stat(full)
		if err != nil {
			return nil, fmt.Errorf("--path %q: %w", p, err)
		}
		if fi.IsDir() {
			err := filepath.WalkDir(full, func(fp string, d iofs.DirEntry, werr error) error {
				if werr != nil {
					return werr
				}
				if d.IsDir() || !strings.EqualFold(filepath.Ext(fp), ".md") {
					return nil
				}
				rel, err := filepath.Rel(root, fp)
				if err != nil {
					return err
				}
				add(rel)
				return nil
			})
			if err != nil {
				return nil, err
			}
			continue
		}
		rel, err := filepath.Rel(root, full)
		if err != nil {
			return nil, err
		}
		add(rel)
	}
	sort.Strings(out)
	return out, nil
}

// parseDocFile builds one docs snapshot entry from a checkout Markdown file.
func parseDocFile(raw []byte, repoPath string) (model.DocEntry, error) {
	sum := sha256.Sum256(raw)
	fm, body, err := splitFrontmatter(raw)
	if err != nil {
		return model.DocEntry{}, fmt.Errorf("%s: %w", repoPath, err)
	}
	title := strings.TrimSpace(fm.Title)
	if title == "" {
		for _, line := range strings.Split(string(body), "\n") {
			if m := docH1Re.FindStringSubmatch(strings.TrimRight(line, "\r")); m != nil {
				title = m[1]
				break
			}
		}
	}
	if title == "" {
		title = strings.TrimSuffix(path.Base(repoPath), path.Ext(repoPath))
	}
	vis, tags := resolveFrontmatterVisibility(fm)
	return model.DocEntry{
		RepoPath:     repoPath,
		Title:        title,
		Visibility:   vis,
		AudienceTags: tags,
		ContentHash:  "sha256:" + hex.EncodeToString(sum[:]),
		Body:         string(body),
	}, nil
}

func cmdDocsSync(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("docs sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	project := fs.String("project", "", "project slug (defaults to FLAPBOARD_ACTOR)")
	var paths stringSlice
	fs.Var(&paths, "path", "file, directory, or glob under --root to sync (repeatable; default docs)")
	root := fs.String("root", ".", "repository checkout root")
	baseURL := fs.String("url", "", "hub base URL (overrides FLAPBOARD_URL)")
	token := fs.String("token", "", "bearer token (overrides FLAPBOARD_TOKEN)")
	jsonOut := fs.Bool("json", false, "output JSON")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: flapboard docs sync [--project <slug>] [--path <file|dir|glob>]... [--root <dir>] [--url <url>] [--token <tok>] [--json]")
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
	repoPaths, err := collectDocFiles(rootAbs, paths)
	if err != nil {
		return err
	}
	docs := make([]model.DocEntry, 0, len(repoPaths))
	for _, rp := range repoPaths {
		raw, err := os.ReadFile(filepath.Join(rootAbs, filepath.FromSlash(rp)))
		if err != nil {
			return fmt.Errorf("read %s: %w", rp, err)
		}
		d, err := parseDocFile(raw, rp)
		if err != nil {
			return err
		}
		docs = append(docs, d)
	}
	snap := model.DocsSnapshot{Docs: docs}

	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	var res docsSyncResponse
	if err := c.doJSON(http.MethodPost, "/v1/projects/"+url.PathEscape(slug)+"/docs/sync", snap, "", &res); err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(stdout, res)
	}
	_, _ = fmt.Fprintf(stdout, "docs synced: project=%s docs=%d content_hash=%s no_op=%v\n", slug, res.Count, res.ContentHash, res.NoOp)
	return nil
}

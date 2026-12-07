package web

import (
	"html"
	"html/template"
	"regexp"
	"strings"
)

// DefaultVantageDocPattern is the default URL template used when vantage_url is configured.
// Supported placeholders: {vantage_url}, {project}, {repo}, {repo_name}, {path}.
const DefaultVantageDocPattern = "{vantage_url}/{project}/{path}"

// LinkConfig configures automatic Vantage and GitHub linking across the Web UI.
type LinkConfig struct {
	VantageURL        string
	VantageDocPattern string
	Projects          map[string]ProjectLinkConfig
}

// ProjectLinkConfig holds optional per-project link overrides.
type ProjectLinkConfig struct {
	VantageURL    string
	DefaultBranch string
}

// LinkContext carries the resolved repository and Vantage target for a ticket or project.
type LinkContext struct {
	Project           string
	Repo              string // e.g. "github.com/mschulkind-oss/flapboard"
	DefaultBranch     string // e.g. "main"
	VantageURL        string // per-project override or global base URL
	VantageIsPerProj  bool   // true when VantageURL is already scoped to this project
	VantageDocPattern string
	KnownProjects     map[string]bool // optional set of known project prefixes for ticket ID linking
}

// ResolveLinkContext builds a LinkContext for a project given its repo, metadata, and global LinkConfig.
func ResolveLinkContext(project, repo string, metadata map[string]string, cfg LinkConfig) LinkContext {
	ctx := LinkContext{
		Project:           project,
		Repo:              normalizeRepo(repo),
		DefaultBranch:     "main",
		VantageURL:        strings.TrimRight(strings.TrimSpace(cfg.VantageURL), "/"),
		VantageDocPattern: strings.TrimSpace(cfg.VantageDocPattern),
	}
	if ctx.VantageDocPattern == "" {
		ctx.VantageDocPattern = DefaultVantageDocPattern
	}
	if metadata != nil {
		if b := strings.TrimSpace(metadata["default_branch"]); b != "" {
			ctx.DefaultBranch = b
		}
		if v := strings.TrimRight(strings.TrimSpace(metadata["vantage_url"]), "/"); v != "" {
			ctx.VantageURL = v
			ctx.VantageIsPerProj = true
		}
	}
	if pc, ok := cfg.Projects[project]; ok {
		if b := strings.TrimSpace(pc.DefaultBranch); b != "" {
			ctx.DefaultBranch = b
		}
		if v := strings.TrimRight(strings.TrimSpace(pc.VantageURL), "/"); v != "" {
			ctx.VantageURL = v
			ctx.VantageIsPerProj = true
		}
	}
	return ctx
}

func normalizeRepo(repo string) string {
	r := strings.TrimSpace(repo)
	r = strings.TrimPrefix(r, "https://")
	r = strings.TrimPrefix(r, "http://")
	r = strings.TrimSuffix(r, ".git")
	r = strings.TrimRight(r, "/")
	return r
}

func repoBaseName(repo string) string {
	if repo == "" {
		return ""
	}
	parts := strings.Split(repo, "/")
	return parts[len(parts)-1]
}

// RepoWebURL returns the https:// URL for a repo string (e.g. github.com/org/repo).
func RepoWebURL(repo string) string {
	r := normalizeRepo(repo)
	if r == "" {
		return ""
	}
	if strings.HasPrefix(repo, "http://") || strings.HasPrefix(repo, "https://") {
		return strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(repo), "/"), ".git")
	}
	return "https://" + r
}

// VantageProjectURL returns the Vantage root URL for a project if Vantage is configured.
func (c LinkContext) VantageProjectURL() string {
	if c.VantageURL == "" || c.Project == "" || c.Project == "inbox" {
		return ""
	}
	if c.VantageIsPerProj {
		return c.VantageURL
	}
	return c.VantageURL + "/" + c.Project
}

// DocURL resolves a Markdown document path to a Vantage URL (if configured) or GitHub blob URL.
// Returns (url, provider) where provider is "vantage", "github", or "".
func (c LinkContext) DocURL(docPath string) (string, string) {
	p := strings.TrimPrefix(strings.TrimSpace(docPath), "./")
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return "", ""
	}
	if c.VantageURL != "" && c.Project != "" && c.Project != "inbox" {
		if c.VantageIsPerProj {
			return c.VantageURL + "/" + p, "vantage"
		}
		pat := c.VantageDocPattern
		if pat == "" {
			pat = DefaultVantageDocPattern
		}
		repl := strings.NewReplacer(
			"{vantage_url}", c.VantageURL,
			"{project}", c.Project,
			"{repo}", c.Repo,
			"{repo_name}", repoBaseName(c.Repo),
			"{path}", p,
		)
		return repl.Replace(pat), "vantage"
	}
	if u := c.GitHubBlobURL(p); u != "" {
		return u, "github"
	}
	return "", ""
}

// GitHubBlobURL returns https://<repo>/blob/<branch>/<path> when Repo is set.
func (c LinkContext) GitHubBlobURL(filePath string) string {
	if c.Repo == "" {
		return ""
	}
	p := strings.TrimPrefix(strings.TrimSpace(filePath), "./")
	p = strings.TrimPrefix(p, "/")
	if p == "" {
		return ""
	}
	branch := c.DefaultBranch
	if branch == "" {
		branch = "main"
	}
	return "https://" + c.Repo + "/blob/" + branch + "/" + p
}

// CommitURL returns https://<repo>/commit/<sha> when Repo is set.
func (c LinkContext) CommitURL(sha string) string {
	if c.Repo == "" || sha == "" {
		return ""
	}
	return "https://" + c.Repo + "/commit/" + sha
}

var (
	// Matches:
	// 1. https?:// URLs (for plain context values)
	// 2. github.com/<owner>/<repo> (not already preceded by https://)
	// 3. Repo/doc file paths with directory separator OR well-known root files (README.md, AGENTS.md, Justfile, pack.toml, etc.)
	// 4. Ticket IDs like FLAPBOARD-1, YOLO-JAIL-2, INBOX-5
	// 5. Commit SHAs (7-40 lowercase hex chars)
	reAutoToken = regexp.MustCompile(
		`(https?://[^\s<>"'()]+)` +
			`|(\bgithub\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)` +
			`|((?:[A-Za-z0-9_.-]+/)+[A-Za-z0-9_.-]+\.(?:md|go|toml|yaml|yml|json|sh|css|html|js|ts|py|rs|txt|service)(?:#[A-Za-z0-9_.-]+)?)` +
			`|(\b(?:README|AGENTS|CHANGELOG|LICENSE|CLAUDE)\.md(?:#[A-Za-z0-9_.-]+)?|\bJustfile\b)` +
			`|(\b[A-Z][A-Z0-9_]*(?:-[A-Z0-9_]+)*-[0-9]+\b)` +
			`|(\b[0-9a-f]{7,40}\b)`,
	)
)

// LinkifyValue formats a single metadata/context value as safe HTML with auto-linking.
func LinkifyValue(val string, ctx LinkContext) template.HTML {
	escaped := html.EscapeString(val)
	return template.HTML(linkifyPlainSegment(escaped, ctx, true))
}

// LinkifyHTML walks rendered HTML and auto-links ticket IDs, repos, docs/files, and commit SHAs
// outside of existing <a>...</a> anchors, <pre>...</pre> blocks, and HTML tag attributes.
func LinkifyHTML(input string, ctx LinkContext) string {
	var out strings.Builder
	out.Grow(len(input) + 128)

	inAnchor := 0
	inPre := 0
	i := 0
	for i < len(input) {
		if input[i] == '<' {
			end := strings.IndexByte(input[i:], '>')
			if end == -1 {
				out.WriteString(input[i:])
				break
			}
			tag := input[i : i+end+1]
			lower := strings.ToLower(tag)
			if strings.HasPrefix(lower, "<a ") || lower == "<a>" {
				inAnchor++
			} else if strings.HasPrefix(lower, "</a") {
				if inAnchor > 0 {
					inAnchor--
				}
			} else if strings.HasPrefix(lower, "<pre ") || lower == "<pre>" {
				inPre++
			} else if strings.HasPrefix(lower, "</pre") {
				if inPre > 0 {
					inPre--
				}
			}
			out.WriteString(tag)
			i += end + 1
			continue
		}

		nextTag := strings.IndexByte(input[i:], '<')
		var seg string
		if nextTag == -1 {
			seg = input[i:]
			i = len(input)
		} else {
			seg = input[i : i+nextTag]
			i += nextTag
		}

		if inAnchor > 0 || inPre > 0 || strings.TrimSpace(seg) == "" {
			out.WriteString(seg)
		} else {
			out.WriteString(linkifyPlainSegment(seg, ctx, false))
		}
	}
	return out.String()
}

func linkifyPlainSegment(seg string, ctx LinkContext, linkURLs bool) string {
	return reAutoToken.ReplaceAllStringFunc(seg, func(tok string) string {
		// 1. Raw http(s) URL (used in context values; goldmark GFM already handles Markdown URLs)
		if strings.HasPrefix(tok, "http://") || strings.HasPrefix(tok, "https://") {
			if !linkURLs {
				return tok
			}
			clean, trail := trimTrailingPunct(tok)
			return `<a class="auto-link link-external" href="` + clean + `" target="_blank" rel="noopener">` + clean + `</a>` + trail
		}

		// 2. github.com/org/repo
		if strings.HasPrefix(tok, "github.com/") {
			clean, trail := trimTrailingPunct(tok)
			return `<a class="auto-link link-repo" href="https://` + clean + `" target="_blank" rel="noopener" title="Open repository on GitHub">` + clean + `</a>` + trail
		}

		// 3. Doc or file path
		if isFileOrDocPath(tok) {
			clean, trail := trimTrailingPunct(tok)
			if isMarkdownPath(clean) {
				if u, prov := ctx.DocURL(clean); u != "" {
					cls := "auto-link link-file"
					title := "Open document on GitHub"
					if prov == "vantage" {
						cls = "auto-link link-vantage"
						title = "Open document in Vantage"
					}
					return `<a class="` + cls + `" href="` + html.EscapeString(u) + `" target="_blank" rel="noopener" title="` + title + `">` + clean + `</a>` + trail
				}
				return tok
			}
			if u := ctx.GitHubBlobURL(clean); u != "" {
				return `<a class="auto-link link-file" href="` + html.EscapeString(u) + `" target="_blank" rel="noopener" title="Open file on GitHub">` + clean + `</a>` + trail
			}
			return tok
		}

		// 4. Ticket ID (e.g. FLAPBOARD-1, YOLO-JAIL-2, INBOX-5)
		if isTicketIDToken(tok) {
			// Skip common non-ticket patterns like UTF-8, FTS-5, SHA-256, OQ-1, HTTP-2, ISO-8601
			if isExcludedTicketPrefix(tok) {
				return tok
			}
			return `<a class="auto-link link-ticket" href="/tickets/` + html.EscapeString(tok) + `" title="View ticket ` + html.EscapeString(tok) + `">` + tok + `</a>`
		}

		// 5. Commit SHA (7-40 lowercase hex chars with both digits and a-f letters)
		if isCommitSHA(tok) {
			if u := ctx.CommitURL(tok); u != "" {
				return `<a class="auto-link link-commit" href="` + html.EscapeString(u) + `" target="_blank" rel="noopener" title="View commit on GitHub">` + tok + `</a>`
			}
			return tok
		}

		return tok
	})
}

func trimTrailingPunct(s string) (string, string) {
	trimmed := strings.TrimRight(s, ".,;:!?")
	return trimmed, s[len(trimmed):]
}

func isMarkdownPath(p string) bool {
	base := p
	if idx := strings.IndexByte(base, '#'); idx != -1 {
		base = base[:idx]
	}
	return strings.HasSuffix(strings.ToLower(base), ".md")
}

func isFileOrDocPath(tok string) bool {
	if tok == "Justfile" {
		return true
	}
	if strings.Contains(tok, "/") && !strings.HasPrefix(tok, "http") && !strings.HasPrefix(tok, "github.com/") {
		return true
	}
	base := tok
	if idx := strings.IndexByte(base, '#'); idx != -1 {
		base = base[:idx]
	}
	switch base {
	case "README.md", "AGENTS.md", "CHANGELOG.md", "LICENSE.md", "CLAUDE.md":
		return true
	}
	return false
}

func isTicketIDToken(tok string) bool {
	idx := strings.LastIndexByte(tok, '-')
	if idx <= 0 || idx == len(tok)-1 {
		return false
	}
	prefix := tok[:idx]
	num := tok[idx+1:]
	for _, r := range prefix {
		if !((r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return false
		}
	}
	for _, r := range num {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isExcludedTicketPrefix(tok string) bool {
	idx := strings.LastIndexByte(tok, '-')
	if idx <= 0 {
		return true
	}
	switch tok[:idx] {
	case "UTF", "SHA", "ISO", "HTTP", "HTTPS", "RFC", "OQ", "PC", "PR", "CVE", "EXIT", "PORT":
		return true
	}
	return false
}

func isCommitSHA(tok string) bool {
	if len(tok) < 7 || len(tok) > 40 {
		return false
	}
	hasDigit := false
	hasHexAlpha := false
	for _, r := range tok {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r >= 'a' && r <= 'f':
			hasHexAlpha = true
		default:
			return false
		}
	}
	return hasDigit && hasHexAlpha
}

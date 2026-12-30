package web

import (
	"fmt"
	"html"
	neturl "net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/config"
)

var (
	htmlTagRe = regexp.MustCompile(`(?is)<(/?[a-z][a-z0-9]*)(\s[^>]*)?>`)
	imgAttrRe = regexp.MustCompile(`(?is)\b([a-z][a-z0-9_-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+))`)
)

// filterExternalImages replaces blocked external <img> tags (when opt-in is off or
// the host is not in allowedHosts) with subtle typographic chips and appends a single
// collapsed disclosure detailing the hidden host(s) and recommended config.yaml opt-in.
func filterExternalImages(htmlStr string, allowedHosts []string) string {
	if !strings.Contains(strings.ToLower(htmlStr), "<img") {
		return htmlStr
	}

	var out strings.Builder
	out.Grow(len(htmlStr))

	var hiddenHosts []string
	inAnchor := 0
	last := 0

	for _, loc := range htmlTagRe.FindAllStringSubmatchIndex(htmlStr, -1) {
		start, end := loc[0], loc[1]
		out.WriteString(htmlStr[last:start])
		last = end

		tag := htmlStr[start:end]
		name := strings.ToLower(htmlStr[loc[2]:loc[3]])
		switch name {
		case "a":
			inAnchor++
			out.WriteString(tag)
		case "/a":
			if inAnchor > 0 {
				inAnchor--
			}
			out.WriteString(tag)
		case "img":
			var attrs string
			if loc[4] >= 0 && loc[5] >= 0 {
				attrs = htmlStr[loc[4]:loc[5]]
			}
			replacement, hiddenHost, replaced := renderExternalImgChip(attrs, allowedHosts, inAnchor > 0)
			if !replaced {
				out.WriteString(tag)
				continue
			}
			out.WriteString(replacement)
			if hiddenHost != "" && !slices.Contains(hiddenHosts, hiddenHost) {
				hiddenHosts = append(hiddenHosts, hiddenHost)
			}
		default:
			out.WriteString(tag)
		}
	}
	out.WriteString(htmlStr[last:])

	if len(hiddenHosts) > 0 {
		out.WriteString(renderExternalImagesDisclosure(hiddenHosts, allowedHosts))
	}
	return out.String()
}

func renderExternalImgChip(attrs string, allowedHosts []string, insideAnchor bool) (string, string, bool) {
	src, alt := parseImgAttrs(attrs)
	trimmed := strings.TrimSpace(src)
	if trimmed == "" {
		return "", "", false
	}
	lower := strings.ToLower(trimmed)
	// Protocol-relative URLs (//host/x.png) inherit the page scheme and are never allowed through; they
	// fall through to the external chip path below so the host is disclosed rather than fetched.
	if strings.HasPrefix(trimmed, "//") {
		u, err := neturl.Parse("https:" + trimmed)
		if err != nil || u.Hostname() == "" {
			return "", "", false
		}
		label := strings.TrimSpace(alt)
		host := strings.ToLower(u.Hostname())
		if label == "" {
			label = host
		}
		tip := fmt.Sprintf("External image from %s hidden by default — allow in config.yaml", host)
		inner := `<span class="ext-img-label">` + html.EscapeString(label) + `</span><span class="ext-img-host">` + html.EscapeString(host) + `</span>`
		return `<span class="ext-img-chip" title="` + html.EscapeString(tip) + `">` + inner + `</span>`, host, true
	}
	// Relative URLs and data: URIs are always allowed by img-src 'self' data:.
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, "./") || strings.HasPrefix(trimmed, "../") || strings.HasPrefix(lower, "data:") {
		return "", "", false
	}
	u, err := neturl.Parse(trimmed)
	if err != nil || u.Hostname() == "" {
		return "", "", false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if scheme == "https" && config.MatchesAllowedImageHost(host, allowedHosts) {
		return "", "", false
	}

	label := strings.TrimSpace(alt)
	if label == "" {
		label = host
	}
	tip := fmt.Sprintf("External image from %s hidden by default — allow in config.yaml", host)
	inner := `<span class="ext-img-label">` + html.EscapeString(label) + `</span><span class="ext-img-host">` + html.EscapeString(host) + `</span>`

	if !insideAnchor && (scheme == "https" || scheme == "http") {
		return `<a class="ext-img-chip" href="` + html.EscapeString(trimmed) + `" target="_blank" rel="noopener noreferrer" title="` + html.EscapeString(tip) + `">` + inner + `</a>`, host, true
	}
	return `<span class="ext-img-chip" title="` + html.EscapeString(tip) + `">` + inner + `</span>`, host, true
}

func parseImgAttrs(attrs string) (src, alt string) {
	for _, m := range imgAttrRe.FindAllStringSubmatch(attrs, -1) {
		k := strings.ToLower(m[1])
		v := m[2]
		if v == "" {
			v = m[3]
		}
		if v == "" {
			v = m[4]
		}
		v = html.UnescapeString(v)
		switch k {
		case "src":
			src = v
		case "alt":
			alt = v
		}
	}
	return src, alt
}

func renderExternalImagesDisclosure(hiddenHosts, allowedHosts []string) string {
	noun := "external images"
	if len(hiddenHosts) == 1 {
		noun = "external image"
	}
	summary := fmt.Sprintf("%d %s hidden (%s)", len(hiddenHosts), noun, strings.Join(hiddenHosts, ", "))

	var yamlHosts []string
	for _, h := range allowedHosts {
		if !slices.Contains(yamlHosts, h) {
			yamlHosts = append(yamlHosts, h)
		}
	}
	for _, h := range config.RecommendedGitHubImageHosts {
		if !slices.Contains(yamlHosts, h) {
			yamlHosts = append(yamlHosts, h)
		}
	}
	for _, h := range hiddenHosts {
		if !config.MatchesAllowedImageHost(h, yamlHosts) && !slices.Contains(yamlHosts, h) {
			yamlHosts = append(yamlHosts, h)
		}
	}

	var cfgBuf strings.Builder
	cfgBuf.WriteString("web_images:\n  allowed_hosts:\n")
	for _, h := range yamlHosts {
		cfgBuf.WriteString("    - \"")
		cfgBuf.WriteString(h)
		cfgBuf.WriteString("\"\n")
	}

	return `<details class="ext-img-disclosure"><summary>` + html.EscapeString(summary) + `</summary>` +
		`<p>External images from untrusted issues/PRs are hidden by default to prevent third-party tracking. To load GitHub attachments and badges inline, add this opt-in allowlist to your host <code>config.yaml</code> and restart:</p>` +
		`<pre><code>` + html.EscapeString(strings.TrimSuffix(cfgBuf.String(), "\n")) + `</code></pre></details>`
}

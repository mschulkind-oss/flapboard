package model

import (
	"bufio"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

var (
	roadmapStatusRe    = regexp.MustCompile(`\[((?:status|priority|milestone)\s*:[^\]]*)\]`)
	roadmapTicketRe    = regexp.MustCompile(`\b((?:[0-9]+[A-Z]|[A-Z])[A-Z0-9]*(?:-(?:[0-9]+[A-Z]|[A-Z])[A-Z0-9]*)*-[0-9]+)\b`)
	roadmapCheckboxRe  = regexp.MustCompile(`^\[([ xX])\]\s+`)
	roadmapLocalLinkRe = regexp.MustCompile(`^\[([^\]]+)\]\(([^)\s]+)\)`)
	roadmapBoldRe      = regexp.MustCompile(`^\*\*([^*]+)\*\*`)
	roadmapListRe      = regexp.MustCompile(`^(?:[-*+]|\d+\.)\s+(.*)$`)
)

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

// ParseRoadmapMarkdown parses plain prose roadmap lists. roadmapPath is the repo-relative
// roadmap file; local .md link targets resolve relative to its directory. Fenced code
// blocks are skipped entirely so examples never become entries or change section state.
// It performs no filesystem access: DocPath is only a deterministic repo key, and callers
// that want local frontmatter visibility enrich the returned entries themselves.
func ParseRoadmapMarkdown(content string, roadmapPath string) ([]RoadmapEntry, []string) {
	entries := []RoadmapEntry{}
	var warnings []string
	section := ""
	milestone := ""
	seenH2 := false
	fence := ""
	var cur *RoadmapEntry
	roadmapPath = NormalizeRepoPath(roadmapPath)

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
			cur = parseRoadmapItem(m[1], roadmapPath, section, milestone, &warnings)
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
func applyRoadmapInline(e *RoadmapEntry, text string, warnings *[]string) string {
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
					if slices.Contains(ValidStatuses, v) {
						e.Status = v
					} else {
						*warnings = append(*warnings, fmt.Sprintf("unknown status %q in %q", v, text))
					}
				case "priority":
					if slices.Contains(ValidPriorities, v) {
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

func parseRoadmapItem(text, roadmapPath, section, milestone string, warnings *[]string) *RoadmapEntry {
	e := &RoadmapEntry{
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
			e.DocPath = NormalizeRepoPath(path.Join(path.Dir(roadmapPath), target))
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

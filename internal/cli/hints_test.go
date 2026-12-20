package cli

import (
	"bytes"
	"errors"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// Architecture and invariants: docs/reference/happy-path-onboarding-and-goldfish/README.md

// flapboardMentionRe finds each `flapboard <args>` mention in a hint or template.
var flapboardMentionRe = regexp.MustCompile(`flapboard[ \t]+`)

// templateActionRe matches a Go template action. Its value is unknown at lint time,
// so it is replaced with a placeholder word that carries no flag.
var templateActionRe = regexp.MustCompile(`\{\{[^}]*\}\}`)

// helpFlagRe matches one flag definition line in `flag.PrintDefaults` output.
var helpFlagRe = regexp.MustCompile(`(?m)^\s+-{1,2}([A-Za-z0-9][A-Za-z0-9-]*)`)

// extractFlapboardHints returns every `flapboard ...` hint in text as its argument
// tokens, e.g. "flapboard file --siding x" -> ["file", "--siding", "x"]. Text may be
// raw HTML template source: template actions become placeholders, HTML entities are
// decoded per token, quoted values (`"..."` or `&quot;...&quot;`) stay one token, and
// a hint ends at a newline, markup `<`, a backtick, a raw `>`, a parenthesis (prose
// aside), or the `"` that closes an HTML attribute (`">`).
func extractFlapboardHints(text string) [][]string {
	text = templateActionRe.ReplaceAllString(text, "x")
	var out [][]string
	for _, loc := range flapboardMentionRe.FindAllStringIndex(text, -1) {
		rest := text[loc[1]:]
		var toks []string
		var cur strings.Builder
		flush := func() {
			if cur.Len() > 0 {
				toks = append(toks, html.UnescapeString(cur.String()))
				cur.Reset()
			}
		}
		inQuote := false
	scan:
		for i := 0; i < len(rest); {
			switch {
			case strings.HasPrefix(rest[i:], "&quot;"):
				inQuote = !inQuote
				i += len("&quot;")
			case rest[i] == '"':
				if !inQuote && strings.HasPrefix(rest[i+1:], ">") {
					break scan
				}
				inQuote = !inQuote
				i++
			case rest[i] == '<' || rest[i] == '>' || rest[i] == '(' || rest[i] == ')' || rest[i] == '\n' || rest[i] == '\r' || rest[i] == '`':
				break scan
			case !inQuote && (rest[i] == ' ' || rest[i] == '\t'):
				flush()
				i++
			default:
				cur.WriteByte(rest[i])
				i++
			}
		}
		flush()
		if len(toks) > 0 {
			out = append(out, toks)
		}
	}
	return out
}

// actionDispatchers lists commands that require an action word after the subcommand
// (`flapboard github enable`). After any other command a bare word is a positional argument.
var actionDispatchers = map[string][]string{
	"auth":            {"browser"},
	"github":          {"status", "enable", "disable"},
	"policy":          {"explain", "rules"},
	"projects":        {"show", "update"},
	"pr":              {"track", "review", "merge", "close", "approve-ci", "create"},
	"roadmap":         {"sync"},
	"roadmap-version": {"list", "publish", "refresh", "verify"},
}

// liveFlagsFor returns the flag names a command path accepts, read from its live --help.
// Action commands such as `github enable` are addressed by passing every path element.
// The test fails if the path does not resolve (non-zero exit).
func liveFlagsFor(t *testing.T, path ...string) map[string]bool {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	var out, errBuf bytes.Buffer
	if code := Run(append(append([]string{}, path...), "--help"), strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("flapboard %s --help exited %d: %s", strings.Join(path, " "), code, strings.TrimSpace(errBuf.String()))
	}
	flags := map[string]bool{"help": true, "h": true}
	for _, m := range helpFlagRe.FindAllStringSubmatch(out.String()+errBuf.String(), -1) {
		flags[m[1]] = true
	}
	return flags
}

// verifyHints asserts every hint names a live subcommand and only live flags.
func verifyHints(t *testing.T, source string, hints [][]string) {
	t.Helper()
	if len(hints) == 0 {
		t.Fatalf("%s: extracted no flapboard hints; the extractor or source is broken", source)
	}
	known := map[string]bool{}
	for _, c := range commandRegistry {
		known[c.Name] = true
	}
	flagCache := map[string]map[string]bool{}
	for _, h := range hints {
		sub := h[0]
		if !known[sub] {
			t.Errorf("%s: hint %q names unknown subcommand %q", source, "flapboard "+strings.Join(h, " "), sub)
			continue
		}
		path := []string{sub}
		if actions, ok := actionDispatchers[sub]; ok && len(h) > 1 && !strings.HasPrefix(h[1], "-") {
			if !containsString(actions, h[1]) {
				t.Errorf("%s: hint %q names unknown %s action %q (expected one of %s)", source, "flapboard "+strings.Join(h, " "), sub, h[1], strings.Join(actions, ", "))
				continue
			}
			path = append(path, h[1])
		}
		key := strings.Join(path, " ")
		if _, ok := flagCache[key]; !ok {
			accepted := liveFlagsFor(t, sub)
			if len(path) > 1 {
				for f := range liveFlagsFor(t, path...) {
					accepted[f] = true
				}
			}
			flagCache[key] = accepted
		}
		for _, tok := range h[1:] {
			if !strings.HasPrefix(tok, "-") {
				continue
			}
			name := strings.TrimLeft(strings.SplitN(tok, "=", 2)[0], "-")
			if name == "" {
				continue
			}
			if !flagCache[key][name] {
				t.Errorf("%s: hint %q uses flag --%s, which %s does not accept", source, "flapboard "+strings.Join(h, " "), name, key)
			}
		}
	}
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestHintsFromCLIErrorsResolveAgainstLiveCLI(t *testing.T) {
	var all []string
	errs := []struct {
		err error
		cmd string
	}{
		{errors.New(`project "widgets" not found`), "file"},
		{errors.New(`project_not_adopted (404): project not adopted: "widgets"`), "move"},
		{&url.Error{Op: "Get", URL: "http://x", Err: errors.New("connection refused")}, "list"},
		{errors.New("flag provided but not defined: -bogus"), "list"},
		{httpStatusErrorFor(401, "unauthorized", "set FLAPBOARD_TOKEN_FILE to a valid token"), "list"},
		{httpStatusErrorFor(403, "read_only", "restart"), "file"},
		{httpStatusErrorFor(403, "forbidden", ""), "comment"},
	}
	for _, e := range errs {
		all = append(all, nextSteps(e.err, e.cmd)...)
	}
	verifyHints(t, "CLI error next-steps", extractFlapboardHints(strings.Join(all, "\n")))
}

func TestHintsFromDoctorResolveAgainstLiveCLI(t *testing.T) {
	var all []string
	for _, name := range []string{"token-perms", "config", "store", "tokens", "sqlite", "sqlite+fts5", "bind_addr", "client_url", "health", "auth", "token", "other"} {
		all = append(all, doctorRepair(name, errors.New("/tmp/tok has mode 644 (expected 0600)"), "/d"))
	}
	verifyHints(t, "doctor repairs", extractFlapboardHints(strings.Join(all, "\n")))
}

func TestHintsFromWebUIResolveAgainstLiveCLI(t *testing.T) {
	var files []string
	err := filepath.WalkDir(filepath.Join("..", "..", "frontend", "src"), func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if strings.HasSuffix(name, ".tsx") && !strings.HasSuffix(name, ".test.tsx") && !strings.HasSuffix(name, ".stories.tsx") {
			files = append(files, p)
		}
		return nil
	})
	if err != nil || len(files) == 0 {
		t.Fatalf("no React sources found: %v", err)
	}
	sort.Strings(files)
	yielded := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		sources := tsxHintSources(string(raw))
		if len(sources) == 0 {
			continue
		}
		hints := extractFlapboardHints(strings.Join(sources, "\n"))
		if len(hints) == 0 {
			continue
		}
		yielded++
		verifyHints(t, filepath.Base(f), hints)
	}
	if yielded == 0 {
		t.Fatal("no React source yielded a flapboard hint; the scan or source is broken")
	}
}

// tsxHintSources returns the text inside each JS string literal or JSX text run that
// contains "flapboard ". Delimiters are not returned, so no quote or backtick reaches
// extractFlapboardHints, and each ${...} interpolation becomes the placeholder x.
func tsxHintSources(src string) []string {
	var out []string
	add := func(s string) {
		if strings.Contains(s, "flapboard ") {
			out = append(out, tsxInterpolationRe.ReplaceAllString(s, "x"))
		}
	}
	for _, m := range tsxTemplateLiteralRe.FindAllStringSubmatch(src, -1) {
		add(m[1])
	}
	for _, line := range strings.Split(src, "\n") {
		for _, m := range tsxSingleQuotedRe.FindAllStringSubmatch(line, -1) {
			add(m[1])
		}
		for _, m := range tsxDoubleQuotedRe.FindAllStringSubmatch(line, -1) {
			add(m[1])
		}
		for _, m := range tsxJSXTextRe.FindAllStringSubmatch(line, -1) {
			add(m[1])
		}
	}
	return out
}

var (
	tsxTemplateLiteralRe = regexp.MustCompile("(?s)`([^`]*)`")
	tsxSingleQuotedRe    = regexp.MustCompile(`'([^'\n]*)'`)
	tsxDoubleQuotedRe    = regexp.MustCompile(`"([^"\n]*)"`)
	tsxJSXTextRe         = regexp.MustCompile(`>([^<>{}\n]*)<`)
	tsxInterpolationRe   = regexp.MustCompile(`\$\{[^}]*\}`)
)

func TestTSXHintSourcesStripDelimiters(t *testing.T) {
	cases := []struct {
		src  string
		want []string
	}{
		{`export const AUTH_COMMAND = 'flapboard auth browser'`, []string{"auth", "browser"}},
		{`<CmdCopy command="flapboard serve" />`, []string{"serve"}},
		{"`flapboard github enable --siding ${project}`", []string{"github", "enable", "--siding", "x"}},
		{`<code>flapboard serve</code>`, []string{"serve"}},
		{"`flapboard file --siding ${slug} --kind idea --title \"<what you need>\"`", []string{"file", "--siding", "x", "--kind", "idea", "--title"}},
	}
	for _, c := range cases {
		sources := tsxHintSources(c.src)
		if len(sources) != 1 {
			t.Fatalf("%s: want 1 source, got %q", c.src, sources)
		}
		hints := extractFlapboardHints(strings.Join(sources, "\n"))
		if len(hints) != 1 || strings.Join(hints[0], " ") != strings.Join(c.want, " ") {
			t.Errorf("%s: want tokens %v, got %v", c.src, c.want, hints)
		}
	}
}

func httpStatusErrorFor(status int, code, hint string) error {
	return &httpStatusError{statusCode: status, code: code, msg: "x", hint: hint}
}

func TestExtractFlapboardHintsKeepsTrailingFlags(t *testing.T) {
	cases := []struct {
		src   string
		flags []string
	}{
		{`<code>flapboard file --siding &lt;source&gt; --kind bug --title "..." --as project:&lt;repo&gt;/agent</code>`, []string{"siding", "kind", "title", "as"}},
		{`data-copy="flapboard survey --to-all --title &quot;...&quot;">Copy`, []string{"to-all", "title"}},
		{`flapboard file --siding {{if .S}}{{.S}}{{else}}x{{end}} --meta k=v --as a/b`, []string{"siding", "meta", "as"}},
		{`<code>flapboard file --siding x --kind bug --title "..." --meta k=v --as a/b</code>`, []string{"siding", "kind", "title", "meta", "as"}},
	}
	for _, c := range cases {
		hints := extractFlapboardHints(c.src)
		if len(hints) != 1 {
			t.Fatalf("%q: want 1 hint, got %v", c.src, hints)
		}
		got := map[string]bool{}
		for _, tok := range hints[0] {
			got[strings.TrimLeft(strings.SplitN(tok, "=", 2)[0], "-")] = true
		}
		for _, f := range c.flags {
			if !got[f] {
				t.Errorf("%q: hint %v lost flag --%s", c.src, hints[0], f)
			}
		}
	}
}

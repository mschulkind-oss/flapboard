package flapboard_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestPackTOML(t *testing.T) {
	data, err := os.ReadFile("pack.toml")
	if err != nil {
		t.Fatalf("read pack.toml: %v", err)
	}

	doc, err := parseTOML(string(data))
	if err != nil {
		t.Fatalf("parse pack.toml: %v", err)
	}

	if got, _ := doc.root["name"].(string); got != "flapboard" {
		t.Fatalf("pack.toml name = %q, want %q", got, "flapboard")
	}

	programs, ok := doc.arrays["program"]
	if !ok || len(programs) == 0 {
		t.Fatalf("pack.toml missing [[program]]")
	}
	if got, _ := programs[0]["bin"].(string); got != "flapboard" {
		t.Fatalf("pack.toml [[program]].bin = %q, want %q", got, "flapboard")
	}

	loopholes, ok := doc.arrays["loophole"]
	if !ok || len(loopholes) == 0 {
		t.Fatalf("pack.toml missing [[loophole]]")
	}
	var foundLoophole bool
	for _, lp := range loopholes {
		if _, hasPath := lp["path"]; hasPath {
			t.Fatalf("pack.toml [[loophole]] must use \"from\", not \"path\"")
		}
		lpFrom, _ := lp["from"].(string)
		if lpFrom == "loopholes/flapboard" {
			foundLoophole = true
			manifest := filepath.Join(lpFrom, "loophole.toml")
			if _, err := os.Stat(manifest); err != nil {
				t.Fatalf("loophole manifest %q missing: %v", manifest, err)
			}
		}
	}
	if !foundLoophole {
		t.Fatalf("pack.toml [[loophole]] missing entry with from = %q", "loopholes/flapboard")
	}

	envs, ok := doc.arrays["env"]
	if !ok || len(envs) == 0 {
		t.Fatalf("pack.toml missing [[env]]")
	}
	if got, _ := envs[0]["served_by"].(string); got != "flapboard" {
		t.Fatalf("pack.toml [[env]].served_by = %q, want %q", got, "flapboard")
	}
	envVars, ok := doc.tables["env.vars"]
	if !ok {
		t.Fatalf("pack.toml missing [env.vars] table")
	}
	if got, _ := envVars["FLAPBOARD_URL"].(string); got != "http://{listen}" {
		t.Fatalf("pack.toml [env.vars].FLAPBOARD_URL = %q, want %q", got, "http://{listen}")
	}
	if _, hasToken := envVars["FLAPBOARD_TOKEN"]; hasToken {
		t.Fatalf("pack.toml [env.vars] must not set FLAPBOARD_TOKEN (host http_proxy injects bearer auth without entering jail)")
	}
}

func TestFlapboardLoopholeTOML(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("loopholes", "flapboard", "loophole.toml"))
	if err != nil {
		t.Fatalf("read loopholes/flapboard/loophole.toml: %v", err)
	}

	content := string(raw)
	if strings.Contains(strings.ToLower(content), "x-scope-project") {
		t.Fatalf("loopholes/flapboard/loophole.toml must NOT inject X-Scope-Project")
	}

	doc, err := parseTOML(content)
	if err != nil {
		t.Fatalf("parse loopholes/flapboard/loophole.toml: %v", err)
	}

	if got, _ := doc.root["name"].(string); got != "flapboard" {
		t.Fatalf("loophole.toml name = %q, want %q", got, "flapboard")
	}
	if grants, ok := doc.arrays["grants"]; !ok || len(grants) == 0 {
		t.Fatalf("loophole.toml missing [[grants]]")
	}

	for _, setting := range []string{"settings.url", "settings.token_file", "settings.allowed_routes", "settings.allowed_methods"} {
		if _, ok := doc.tables[setting]; !ok {
			t.Fatalf("loophole.toml missing [%s] section", setting)
		}
	}

	wantMethods := []string{"GET", "HEAD", "POST", "PATCH", "PUT", "DELETE"}
	rawMethods, ok := doc.tables["settings.allowed_methods"]["default"].([]any)
	if !ok {
		t.Fatalf("[settings.allowed_methods].default = %#v, want string array", doc.tables["settings.allowed_methods"]["default"])
	}
	gotMethods := make([]string, len(rawMethods))
	for i, m := range rawMethods {
		s, ok := m.(string)
		if !ok {
			t.Fatalf("[settings.allowed_methods].default[%d] = %#v, want string", i, m)
		}
		gotMethods[i] = s
	}
	if !slices.Equal(gotMethods, wantMethods) {
		t.Fatalf("[settings.allowed_methods].default = %v, want %v", gotMethods, wantMethods)
	}

	hp, ok := doc.tables["http_proxy"]
	if !ok {
		t.Fatalf("loopholes/flapboard/loophole.toml missing [http_proxy] section")
	}
	if got, _ := hp["listen"].(string); got != "127.0.0.1:8311" {
		t.Fatalf("[http_proxy].listen = %#v, want %q", hp["listen"], "127.0.0.1:8311")
	}
	callerToken, ok := hp["caller_token"].(bool)
	if !ok || callerToken {
		t.Fatalf("[http_proxy].caller_token = %#v, want false", hp["caller_token"])
	}
	if _, hasHeaders := hp["headers"]; hasHeaders {
		t.Fatalf("[http_proxy] must not define headers (cross-workspace ticketing must stay unrestricted)")
	}
	if _, hasInject := hp["inject_headers"]; hasInject {
		t.Fatalf("[http_proxy] must not define inject_headers (cross-workspace ticketing must stay unrestricted)")
	}
}

func TestParseTOMLRejectsInvalidSyntax(t *testing.T) {
	invalid := []string{
		"name = ",
		"[unclosed",
		"[[unclosed]",
		"key without equals",
		`bad_string = "unterminated`,
		`bad_array = ["a", "b"`,
	}
	for _, src := range invalid {
		if _, err := parseTOML(src); err == nil {
			t.Errorf("parseTOML(%q) unexpectedly succeeded", src)
		}
	}
}

type tomlDoc struct {
	root   map[string]any
	tables map[string]map[string]any
	arrays map[string][]map[string]any
}

func parseTOML(src string) (*tomlDoc, error) {
	doc := &tomlDoc{
		root:   make(map[string]any),
		tables: make(map[string]map[string]any),
		arrays: make(map[string][]map[string]any),
	}
	current := doc.root

	lines := strings.Split(src, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(stripTOMLComment(lines[i]))
		if line == "" {
			continue
		}

		if strings.HasPrefix(line, "[[") {
			if !strings.HasSuffix(line, "]]") {
				return nil, fmt.Errorf("line %d: unclosed array of tables header %q", i+1, line)
			}
			name := strings.TrimSpace(line[2 : len(line)-2])
			if name == "" {
				return nil, fmt.Errorf("line %d: empty array of tables name", i+1)
			}
			entry := make(map[string]any)
			doc.arrays[name] = append(doc.arrays[name], entry)
			current = entry
			continue
		}

		if strings.HasPrefix(line, "[") {
			if !strings.HasSuffix(line, "]") {
				return nil, fmt.Errorf("line %d: unclosed table header %q", i+1, line)
			}
			name := strings.TrimSpace(line[1 : len(line)-1])
			if name == "" {
				return nil, fmt.Errorf("line %d: empty table name", i+1)
			}
			tbl, exists := doc.tables[name]
			if !exists {
				tbl = make(map[string]any)
				doc.tables[name] = tbl
			}
			current = tbl
			continue
		}

		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return nil, fmt.Errorf("line %d: expected key = value, got %q", i+1, line)
		}
		key := strings.TrimSpace(line[:eq])
		valRaw := strings.TrimSpace(line[eq+1:])
		if key == "" || valRaw == "" {
			return nil, fmt.Errorf("line %d: empty key or value", i+1)
		}

		// Support multiline arrays.
		for strings.HasPrefix(valRaw, "[") && !hasBalancedBrackets(valRaw) {
			i++
			if i >= len(lines) {
				return nil, fmt.Errorf("unterminated array for key %q", key)
			}
			next := strings.TrimSpace(stripTOMLComment(lines[i]))
			if next != "" {
				valRaw += " " + next
			}
		}

		val, err := parseTOMLValue(valRaw)
		if err != nil {
			return nil, fmt.Errorf("line %d (%s): %w", i+1, key, err)
		}
		if _, dup := current[key]; dup {
			return nil, fmt.Errorf("line %d: duplicate key %q", i+1, key)
		}
		current[key] = val
	}

	// Ensure reflect is used cleanly if needed in future checks; sanity check root isn't nil.
	if reflect.ValueOf(doc.root).IsNil() {
		return nil, fmt.Errorf("nil root")
	}
	return doc, nil
}

func stripTOMLComment(line string) string {
	var inDouble, inSingle, escaped bool
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		if c == '"' {
			inDouble = true
		} else if c == '\'' {
			inSingle = true
		} else if c == '#' {
			return line[:i]
		}
	}
	return line
}

func hasBalancedBrackets(s string) bool {
	depth := 0
	var inDouble, inSingle, escaped bool
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '[':
			depth++
		case ']':
			depth--
		}
	}
	return depth == 0 && !inDouble && !inSingle
}

func parseTOMLValue(raw string) (any, error) {
	switch {
	case raw == "true":
		return true, nil
	case raw == "false":
		return false, nil
	case strings.HasPrefix(raw, `"`):
		if len(raw) < 2 || !strings.HasSuffix(raw, `"`) {
			return nil, fmt.Errorf("unterminated double-quoted string")
		}
		s, err := strconv.Unquote(raw)
		if err != nil {
			return nil, err
		}
		return s, nil
	case strings.HasPrefix(raw, `'`):
		if len(raw) < 2 || !strings.HasSuffix(raw, `'`) {
			return nil, fmt.Errorf("unterminated single-quoted string")
		}
		return raw[1 : len(raw)-1], nil
	case strings.HasPrefix(raw, "["):
		if !strings.HasSuffix(raw, "]") {
			return nil, fmt.Errorf("unterminated array")
		}
		inner := strings.TrimSpace(raw[1 : len(raw)-1])
		if inner == "" {
			return []any{}, nil
		}
		parts, err := splitTOMLArray(inner)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(parts))
		for _, p := range parts {
			v, err := parseTOMLValue(p)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	default:
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return n, nil
		}
		return nil, fmt.Errorf("unsupported TOML value %q", raw)
	}
}

func splitTOMLArray(inner string) ([]string, error) {
	var parts []string
	var start int
	var depth int
	var inDouble, inSingle, escaped bool

	for i := 0; i < len(inner); i++ {
		c := inner[i]
		if escaped {
			escaped = false
			continue
		}
		if inDouble {
			if c == '\\' {
				escaped = true
			} else if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '[':
			depth++
		case ']':
			depth--
		case ',':
			if depth == 0 {
				item := strings.TrimSpace(inner[start:i])
				if item != "" {
					parts = append(parts, item)
				}
				start = i + 1
			}
		}
	}
	if inDouble || inSingle || depth != 0 {
		return nil, fmt.Errorf("malformed array %q", inner)
	}
	if tail := strings.TrimSpace(inner[start:]); tail != "" {
		parts = append(parts, tail)
	}
	return parts, nil
}

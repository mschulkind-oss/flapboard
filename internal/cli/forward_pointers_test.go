package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// hpFakeHub answers the endpoints the forward-pointer tests touch.
func hpFakeHub(t *testing.T, handler func(w http.ResponseWriter, r *http.Request) bool) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if handler(w, r) {
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func hpWriteJSON(w http.ResponseWriter, v any) {
	_ = json.NewEncoder(w).Encode(v)
}

func TestInitForwardPointersStayOnStderr(t *testing.T) {
	dir := t.TempDir()
	args := []string{"init",
		"--config", filepath.Join(dir, "config.yaml"),
		"--store", filepath.Join(dir, "store"),
		"--db", filepath.Join(dir, "flapboard.db"),
		"--bind", "127.0.0.1:0"}
	var out, errBuf bytes.Buffer
	if rc := Run(args, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("init rc=%d err=%s", rc, errBuf.String())
	}
	if strings.Contains(out.String(), "next:") || strings.Contains(out.String(), "flapboard serve") {
		t.Fatalf("init stdout polluted with pointers:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "export FLAPBOARD_TOKEN=") {
		t.Fatalf("init stdout lost export line:\n%s", out.String())
	}
	for _, want := range []string{"next: flapboard serve", "flapboard doctor", "flapboard adopt <slug>"} {
		if !strings.Contains(errBuf.String(), want) {
			t.Fatalf("init stderr missing %q:\n%s", want, errBuf.String())
		}
	}
}

func TestAdoptAndMoveForwardPointers(t *testing.T) {
	ts := hpFakeHub(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/projects":
			hpWriteJSON(w, map[string]any{"project": map[string]any{"slug": "polyclav", "id_prefix": "PC"}})
			return true
		case r.Method == http.MethodPost && r.URL.Path == "/v1/tickets/PC-1/move":
			hpWriteJSON(w, map[string]any{"from_id": "INBOX-1", "ticket": map[string]any{"display_id": "PC-2"}})
			return true
		}
		return false
	})

	var out, errBuf bytes.Buffer
	if rc := Run([]string{"adopt", "polyclav", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("adopt rc=%d err=%s", rc, errBuf.String())
	}
	if out.String() != "Adopted polyclav (prefix PC)\n" {
		t.Fatalf("adopt stdout changed: %q", out.String())
	}
	if !strings.Contains(errBuf.String(), "flapboard list --project polyclav") || !strings.Contains(errBuf.String(), "flapboard watch --for polyclav") {
		t.Fatalf("adopt stderr lacks pointers: %q", errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if rc := Run([]string{"adopt", "polyclav", "--json", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("adopt --json rc=%d err=%s", rc, errBuf.String())
	}
	if errBuf.Len() != 0 || !json.Valid(out.Bytes()) {
		t.Fatalf("adopt --json not clean: stdout=%q stderr=%q", out.String(), errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if rc := Run([]string{"move", "PC-1", "--to", "polyclav", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("move rc=%d err=%s", rc, errBuf.String())
	}
	if out.String() != "INBOX-1 -> PC-2\n" {
		t.Fatalf("move stdout changed: %q", out.String())
	}
	if !strings.Contains(errBuf.String(), "flapboard show PC-2") {
		t.Fatalf("move stderr lacks show pointer: %q", errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if rc := Run([]string{"move", "PC-1", "--to", "polyclav", "--json", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("move --json rc=%d err=%s", rc, errBuf.String())
	}
	if errBuf.Len() != 0 || !json.Valid(out.Bytes()) {
		t.Fatalf("move --json not clean: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
}

func TestEmptyStatesForwardPointers(t *testing.T) {
	ts := hpFakeHub(t, func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/v1/tickets":
			hpWriteJSON(w, map[string]any{"tickets": []any{}})
			return true
		case "/v1/search":
			hpWriteJSON(w, map[string]any{"results": []any{}})
			return true
		case "/v1/projects":
			hpWriteJSON(w, map[string]any{"projects": []any{}})
			return true
		}
		return false
	})

	cases := []struct {
		name string
		args []string
		want []string
		deny []string
	}{
		{"list unfiltered", []string{"list"}, []string{"no tickets in this hub yet", "next: flapboard projects"}, nil},
		{"list project only", []string{"list", "--project", "polyclav"}, []string{"no tickets match these filters", "flapboard file --project polyclav"}, []string{"--all"}},
		{"list status filtered", []string{"list", "--project", "polyclav", "--status", "open"}, []string{"next: flapboard list --project polyclav"}, []string{"--status open --all"}},
		{"search filtered", []string{"search", "fts", "--project", "polyclav"}, []string{`no results for "fts"`, `flapboard search "fts"`}, nil},
		{"search unfiltered", []string{"search", "fts"}, []string{`no results for "fts"`, "next: flapboard list"}, nil},
		{"projects query", []string{"projects", "--query", "zzz"}, []string{`no projects match "zzz"`, "next: flapboard projects"}, nil},
		{"projects none", []string{"projects"}, []string{"no projects adopted yet", "next: flapboard adopt <slug>"}, nil},
		{"projects external", []string{"projects", "--type", "external"}, []string{"no external boards yet", "flapboard file --siding <source>"}, []string{"adopt"}},
		{"projects siding", []string{"projects", "--type", " siding "}, []string{"no siding boards yet", "flapboard file --siding <source>"}, []string{"adopt"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			args := append(append([]string{}, tc.args...), "--url", ts.URL, "--token", "tok")
			if rc := Run(args, strings.NewReader(""), &out, &errBuf); rc != 0 {
				t.Fatalf("rc=%d err=%s", rc, errBuf.String())
			}
			for _, w := range tc.want {
				if !strings.Contains(errBuf.String(), w) {
					t.Fatalf("stderr missing %q:\n%s", w, errBuf.String())
				}
			}
			for _, d := range tc.deny {
				if strings.Contains(errBuf.String(), d) {
					t.Fatalf("stderr contains %q:\n%s", d, errBuf.String())
				}
			}
			if strings.Contains(out.String(), "next:") || strings.Contains(out.String(), "no ") {
				t.Fatalf("empty-state prose leaked to stdout: %q", out.String())
			}
			var jout, jerr bytes.Buffer
			jargs := append(append([]string{}, tc.args...), "--json", "--url", ts.URL, "--token", "tok")
			if rc := Run(jargs, strings.NewReader(""), &jout, &jerr); rc != 0 {
				t.Fatalf("json rc=%d err=%s", rc, jerr.String())
			}
			if jerr.Len() != 0 || !json.Valid(jout.Bytes()) {
				t.Fatalf("--json not clean: stdout=%q stderr=%q", jout.String(), jerr.String())
			}
		})
	}
}

func TestSurveyNoTargetsForwardPointers(t *testing.T) {
	ts := hpFakeHub(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/tickets" {
			hpWriteJSON(w, map[string]any{"display_id": "PC-9-ping", "targets": []any{}})
			return true
		}
		return false
	})
	args := []string{"survey", "--project", "polyclav", "--to-all", "--title", "Ping", "--url", ts.URL, "--token", "tok"}
	var out, errBuf bytes.Buffer
	if rc := Run(args, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("survey rc=%d err=%s", rc, errBuf.String())
	}
	if !strings.Contains(out.String(), "(no matching targets)") {
		t.Fatalf("survey stdout = %q", out.String())
	}
	if !strings.Contains(errBuf.String(), "next: flapboard projects") || !strings.Contains(errBuf.String(), `flapboard survey --to <slug> --title "Ping"`) {
		t.Fatalf("survey stderr lacks pointers: %q", errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	args = append(args, "--json")
	if rc := Run(args, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("survey --json rc=%d err=%s", rc, errBuf.String())
	}
	if errBuf.Len() != 0 || !json.Valid(out.Bytes()) {
		t.Fatalf("survey --json not clean: stdout=%q stderr=%q", out.String(), errBuf.String())
	}
}

func TestFileStdoutStaysMachineClean(t *testing.T) {
	ts := hpFakeHub(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/tickets" {
			hpWriteJSON(w, map[string]any{"display_id": "PC-7-fix-thing", "slug": "fix-thing"})
			return true
		}
		return false
	})
	var out, errBuf bytes.Buffer
	args := []string{"file", "--project", "polyclav", "--title", "Fix thing", "--force", "--url", ts.URL, "--token", "tok"}
	if rc := Run(args, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("file rc=%d err=%s", rc, errBuf.String())
	}
	if out.String() != "PC-7-fix-thing\n" {
		t.Fatalf("file stdout = %q, want bare ID", out.String())
	}
	out.Reset()
	errBuf.Reset()
	args = append(args, "--json")
	if rc := Run(args, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("file --json rc=%d err=%s", rc, errBuf.String())
	}
	if !json.Valid(out.Bytes()) {
		t.Fatalf("file --json stdout not JSON: %q", out.String())
	}
}

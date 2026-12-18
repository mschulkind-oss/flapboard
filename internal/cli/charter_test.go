package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCharterUsageAndDocsIndex(t *testing.T) {
	for _, args := range [][]string{nil, {"help"}, {"-h"}, {"--help"}} {
		var out bytes.Buffer
		if err := cmdCharter(args, &out, &out); err != nil {
			t.Fatalf("cmdCharter(%v): %v", args, err)
		}
		if !strings.Contains(out.String(), "usage: flapboard charter") {
			t.Fatalf("cmdCharter(%v) printed no usage: %q", args, out.String())
		}
	}
	var out bytes.Buffer
	if err := cmdDocs([]string{"--json"}, &out, &out); err != nil {
		t.Fatalf("cmdDocs --json: %v", err)
	}
	if !strings.Contains(out.String(), `"charter"`) {
		t.Fatalf("docs --json does not list charter")
	}
}

func TestCharterTitleFromFileAfterLongLine(t *testing.T) {
	long := strings.Repeat("x", 70*1024)
	raw := []byte(long + "\n# Actual title\nbody")
	if got := charterTitleFromFile(raw, "docs/charter.md"); got != "Actual title" {
		t.Fatalf("title after 70 KiB line = %q, want %q", got, "Actual title")
	}
}

func TestCharterTitleFromFile(t *testing.T) {
	if got := charterTitleFromFile([]byte("intro\n# Shared Charter\nbody"), "docs/charter.md"); got != "Shared Charter" {
		t.Fatalf("heading title = %q", got)
	}
	if got := charterTitleFromFile([]byte("no heading"), "docs/charter.md"); got != "charter.md" {
		t.Fatalf("fallback title = %q", got)
	}
}

func TestCharterShowAndPublishAgainstHub(t *testing.T) {
	var gotPut map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/v1/projects/alpha/charter":
			if err := json.NewDecoder(r.Body).Decode(&gotPut); err != nil {
				t.Errorf("decode: %v", err)
			}
			_, _ = w.Write([]byte(`{"project":"alpha","content_hash":"sha256:x","no_op":false}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/projects/alpha/charter":
			_, _ = w.Write([]byte(`{"title":"T","body":"B","content_hash":"sha256:x"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "charter.md"), []byte("# Title Here\nbody text\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := cmdCharter([]string{"publish", "--project", "alpha", "--root", root, "--url", srv.URL, "--token", "t"}, &out, &errOut); err != nil {
		t.Fatalf("publish: %v (%s)", err, errOut.String())
	}
	if gotPut["title"] != "Title Here" || !strings.Contains(gotPut["body"], "body text") {
		t.Fatalf("publish payload = %v", gotPut)
	}
	out.Reset()
	if err := cmdCharter([]string{"show", "alpha", "--url", srv.URL, "--token", "t"}, &out, &errOut); err != nil {
		t.Fatalf("show: %v", err)
	}
	if !strings.Contains(out.String(), "charter: alpha") {
		t.Fatalf("show output = %q", out.String())
	}
}

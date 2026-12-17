package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestAudienceListLowercasesAndDedupes(t *testing.T) {
	got := audienceList([]any{"OSS", " oss ", "Ops", ""})
	if want := []string{"oss", "ops"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("list audience = %v, want %v", got, want)
	}
	got = audienceList("Peers, ops  OPS")
	if want := []string{"peers", "ops"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("string audience = %v, want %v", got, want)
	}
	if got := audienceList(nil); len(got) != 0 {
		t.Fatalf("nil audience = %v, want empty", got)
	}
}

func TestResolveFrontmatterVisibilityFailsClosed(t *testing.T) {
	cases := []struct {
		name     string
		fm       docFrontmatter
		wantVis  string
		wantTags []string
	}{
		{"explicit case-insensitive", docFrontmatter{Visibility: " PUBLIC "}, model.VisibilityPublic, nil},
		{"unknown explicit fails closed", docFrontmatter{Visibility: "secret", Audience: "ops"}, model.VisibilityPrivate, []string{"ops"}},
		{"omitted with tier picks most restrictive", docFrontmatter{Audience: []any{"public", "Peers", "oss"}}, model.VisibilityPeers, []string{"oss"}},
		{"omitted without tier stays empty", docFrontmatter{Audience: "ops"}, "", []string{"ops"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			vis, tags := resolveFrontmatterVisibility(tc.fm)
			if vis != tc.wantVis || !reflect.DeepEqual(tags, tc.wantTags) {
				t.Fatalf("got (%q, %v), want (%q, %v)", vis, tags, tc.wantVis, tc.wantTags)
			}
		})
	}
}

func TestSplitFrontmatterSeparatesHeaderFromBody(t *testing.T) {
	fm, body, err := splitFrontmatter([]byte("---\ntitle: Intro\nvisibility: peers\n---\n# Body\n"))
	if err != nil {
		t.Fatal(err)
	}
	if fm.Title != "Intro" || fm.Visibility != "peers" {
		t.Fatalf("frontmatter = %+v", fm)
	}
	if string(body) != "# Body\n" {
		t.Fatalf("body = %q", body)
	}
	fm, body, err = splitFrontmatter([]byte("# No header\n"))
	if err != nil || fm.Title != "" || string(body) != "# No header\n" {
		t.Fatalf("no-frontmatter = (%+v, %q, %v)", fm, body, err)
	}
}

func TestCollectDocFilesDefaultsToDocsExcludingRoadmap(t *testing.T) {
	root := t.TempDir()
	writeDocsSyncFile(t, root, "docs/roadmap.md", "# Roadmap\n")
	writeDocsSyncFile(t, root, "docs/guides/intro.md", "# Intro\n")
	writeDocsSyncFile(t, root, "docs/design/arch.md", "# Arch\n")
	writeDocsSyncFile(t, root, "README.md", "# Outside docs\n")

	got, err := collectDocFiles(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"docs/design/arch.md", "docs/guides/intro.md"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("default docs = %v, want %v", got, want)
	}
	if _, err := collectDocFiles(root, []string{"../escape.md"}); err == nil {
		t.Fatal("expected --path escaping root to be rejected")
	}
}

func TestDocsSyncPushesEmptyHashWithoutMutatingRepo(t *testing.T) {
	root := t.TempDir()
	writeDocsSyncFile(t, root, "docs/guides/intro.md", "---\ntitle: Intro Guide\naudience: [OSS, oss, Ops]\n---\n# Ignored\n")
	writeDocsSyncFile(t, root, "docs/roadmap.md", "# Roadmap\n")
	before := snapshotDocsTree(t, root)

	var mu sync.Mutex
	var gotPath string
	var got model.DocsSnapshot
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(docsSyncResponse{Project: "alpha", ContentHash: "sha256:x", Count: len(got.Docs)})
	}))
	t.Cleanup(ts.Close)

	var stdout, stderr bytes.Buffer
	err := cmdDocsSync([]string{"--project", "alpha", "--root", root, "--url", ts.URL, "--token", "tok", "--json"}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("docs sync: %v (stderr=%s)", err, stderr.String())
	}
	if gotPath != "/v1/projects/alpha/docs/sync" {
		t.Fatalf("path = %q", gotPath)
	}
	if got.ContentHash != "" {
		t.Fatalf("pushed content_hash = %q, want empty for hub-side hashing", got.ContentHash)
	}
	if len(got.Docs) != 1 || got.Docs[0].RepoPath != "docs/guides/intro.md" {
		t.Fatalf("pushed docs = %+v", got.Docs)
	}
	d := got.Docs[0]
	if d.Title != "Intro Guide" || d.Visibility != "" || strings.Join(d.AudienceTags, ",") != "oss,ops" {
		t.Fatalf("doc entry = %+v, want title Intro Guide, empty visibility, tags [oss ops]", d)
	}
	if !strings.Contains(stdout.String(), `"content_hash": "sha256:x"`) {
		t.Fatalf("json output = %s", stdout.String())
	}
	if after := snapshotDocsTree(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("docs sync mutated repo files:\nbefore=%v\nafter=%v", before, after)
	}
}

func TestDocsSyncDispatchKeepsGoldfishDocs(t *testing.T) {
	var out bytes.Buffer
	if err := cmdDocs([]string{"--json"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	var doc docsOutput
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("docs --json not JSON: %v", err)
	}
	out.Reset()
	if err := cmdDocs([]string{"--output", "table"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "flapboard command index") {
		t.Fatalf("docs table = %q", out.String())
	}
	if err := cmdDocs([]string{"--output", "yaml"}, &out, &out); err == nil {
		t.Fatal("expected unsupported --output to fail")
	}
}

func writeDocsSyncFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func snapshotDocsTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[p] = string(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

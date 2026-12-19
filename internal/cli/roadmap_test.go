package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

const sampleRoadmap = `# Roadmap

## Now

### v1

- [x] [Ship sync](design/sync.md) — done [priority: high, milestone: v1] FLAPBOARD-32 and YOLO-JAIL-14
- **Auth bridge** notes, see FLAPBOARD-32 for context.
- [External](https://example.com/x.md) stays heading-backed.
1. Numbered item. Second sentence.
  continuation line for numbered item

## Later

* [bad](design/bad.md) [status: bogus]
`

func TestParseRoadmapMarkdownBullets(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs", "design"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "design", "sync.md"),
		[]byte("---\ntitle: Sync\nvisibility: public\naudience: [oss]\n---\n# Sync\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, warnings := parseRoadmapMarkdown(sampleRoadmap, "docs/roadmap.md", root)
	if len(entries) != 5 {
		t.Fatalf("entries = %d, want 5: %+v", len(entries), entries)
	}
	ship := entries[0]
	if ship.Title != "Ship sync" || ship.DocPath != "docs/design/sync.md" || ship.Section != "Now" || ship.Milestone != "v1" {
		t.Fatalf("doc-backed entry = %+v", ship)
	}
	if ship.Status != "resolved" || ship.Priority != "high" {
		t.Fatalf("checkbox/priority = status %q priority %q", ship.Status, ship.Priority)
	}
	if ship.Visibility != model.VisibilityPublic || strings.Join(ship.AudienceTags, ",") != "oss" {
		t.Fatalf("frontmatter visibility = %q tags %v", ship.Visibility, ship.AudienceTags)
	}
	if strings.Join(ship.OriginatingTickets, ",") != "FLAPBOARD-32,YOLO-JAIL-14" {
		t.Fatalf("originating tickets = %v", ship.OriginatingTickets)
	}
	bold := entries[1]
	if bold.Title != "Auth bridge" || bold.DocPath != "" || bold.Visibility != "" {
		t.Fatalf("bold entry = %+v", bold)
	}
	if strings.Join(bold.OriginatingTickets, ",") != "FLAPBOARD-32" {
		t.Fatalf("bold tickets = %v", bold.OriginatingTickets)
	}
	ext := entries[2]
	if ext.DocPath != "" || ext.Title != "External" {
		t.Fatalf("external link entry = %+v", ext)
	}
	num := entries[3]
	if num.Title != "Numbered item" || !strings.Contains(num.Body, "continuation") {
		t.Fatalf("numbered entry = %+v", num)
	}
	bad := entries[4]
	if bad.Section != "Later" || bad.Status != "" || len(warnings) != 1 {
		t.Fatalf("invalid status entry = %+v warnings=%v", bad, warnings)
	}
}

func TestParseDocFrontmatterAudienceTiers(t *testing.T) {
	cases := []struct {
		name, raw, title, vis, tags string
	}{
		{"visibility", "---\ntitle: A\nvisibility: public\n---\nbody", "A", "public", ""},
		{"one-line audience", "---\naudience: peers\n---\n# Heading\n", "Heading", "peers", ""},
		{"multi-tier fails closed", "---\naudience: [public, private]\n---\n", "", "private", ""},
		{"non-tier audience", "---\naudience: [ops]\n---\n# Ops\n", "Ops", "", "ops"},
		{"unknown keys ignored", "---\nfoo: bar\nvisibility: peers\n---\n# T\n", "T", "peers", ""},
		{"unknown visibility fails closed", "---\nvisibility: loud\n---\n# T\n", "T", "private", ""},
		{"no frontmatter", "# Plain\n\ntext", "Plain", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := parseDocFile([]byte(tc.raw), "docs/x.md")
			if err != nil {
				t.Fatal(err)
			}
			if d.Title != tc.title && tc.title != "" {
				t.Errorf("title = %q, want %q", d.Title, tc.title)
			}
			if d.Visibility != tc.vis {
				t.Errorf("visibility = %q, want %q", d.Visibility, tc.vis)
			}
			if strings.Join(d.AudienceTags, ",") != tc.tags {
				t.Errorf("audience tags = %v, want %q", d.AudienceTags, tc.tags)
			}
			if !strings.HasPrefix(d.ContentHash, "sha256:") {
				t.Errorf("content hash = %q", d.ContentHash)
			}
		})
	}
}

// roadmapTestHub starts a hub with project alpha and returns its base URL and token.
func roadmapTestHub(t *testing.T) (*hub.Hub, *store.MarkdownStore, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		AllowProjects: []string{"alpha"},
		Tokens:        []config.TokenEntry{{Name: "alpha-agent", Value: "tok-alpha", Project: "alpha"}},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "alpha", Actor: "test"}); err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(h, server.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return h, st, ts.URL
}

// treeSnapshot hashes every file under root so tests can prove no checkout mutation.
func treeSnapshot(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			b.WriteString("dir " + rel + "\n")
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		b.WriteString("file " + rel + " " + string(sum[:]) + "\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func writeCheckout(t *testing.T, root string) {
	t.Helper()
	files := map[string]string{
		"docs/roadmap.md":       sampleRoadmap,
		"docs/design/sync.md":   "---\ntitle: Sync\nvisibility: public\n---\n# Sync\n",
		"docs/guides/intro.md":  "# Intro\n\nHello.\n",
		"docs/guides/secret.md": "---\nvisibility: private\n---\n# Secret\n",
		"docs/guides/peers.md":  "---\naudience: peers\n---\n# Peers\n",
	}
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCLIRoadmapSyncDocsSyncAndNoCheckoutMutation(t *testing.T) {
	h, st, url := roadmapTestHub(t)
	root := t.TempDir()
	writeCheckout(t, root)
	before := treeSnapshot(t, root)

	// Hub sidecar: roadmap rule public for docs/design/*, default private for the rest.
	if _, err := st.UpdateProject("alpha", func(p *model.Project) error {
		p.Docs = &model.ProjectDocsConfig{Rules: []model.DocVisibilityRule{
			{Pattern: "docs/guides/*.md", Visibility: model.VisibilityPublic, Audience: []string{"oss"}},
		}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	args := []string{"roadmap", "sync", "--project", "alpha", "--root", root, "--url", url, "--token", "tok-alpha", "--json"}
	if code := Run(args, nil, &out, &errBuf); code != 0 {
		t.Fatalf("roadmap sync exit = %d stderr=%s", code, errBuf.String())
	}
	var res struct {
		ContentHash string `json:"content_hash"`
		NoOp        bool   `json:"no_op"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("roadmap sync JSON: %v\n%s", err, out.String())
	}
	if !strings.HasPrefix(res.ContentHash, "sha256:") || res.NoOp {
		t.Fatalf("roadmap sync result = %+v", res)
	}
	snap, err := st.LoadRoadmapSnapshot("alpha")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Entries) != 5 {
		t.Fatalf("hub roadmap entries = %d, want 5", len(snap.Entries))
	}

	// Second identical sync is a hash no-op.
	out.Reset()
	errBuf.Reset()
	if code := Run(args, nil, &out, &errBuf); code != 0 {
		t.Fatalf("second roadmap sync exit = %d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"no_op": true`) {
		t.Fatalf("expected no_op on identical resync: %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	docArgs := []string{"docs", "sync", "--project", "alpha", "--root", root, "--url", url, "--token", "tok-alpha"}
	if code := Run(docArgs, nil, &out, &errBuf); code != 0 {
		t.Fatalf("docs sync exit = %d stderr=%s", code, errBuf.String())
	}
	dsnap, err := st.LoadDocsSnapshot("alpha")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"docs/design/sync.md":   model.VisibilityPublic,
		"docs/guides/intro.md":  model.VisibilityPublic,
		"docs/guides/secret.md": model.VisibilityPrivate,
		"docs/guides/peers.md":  model.VisibilityPeers,
	}
	got := map[string]string{}
	for _, d := range dsnap.Docs {
		got[d.RepoPath] = d.Visibility
	}
	for p, v := range want {
		if got[p] != v {
			t.Errorf("doc %s visibility = %q, want %q (all=%v)", p, got[p], v, got)
		}
	}
	if _, ok := got["docs/roadmap.md"]; ok {
		t.Errorf("default scan must exclude docs/roadmap.md: %v", got)
	}
	_ = h

	if after := treeSnapshot(t, root); after != before {
		t.Fatalf("checkout mutated by sync:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestCLIRoadmapSyncErrorsDoNotMutateCheckout(t *testing.T) {
	_, _, url := roadmapTestHub(t)
	root := t.TempDir()
	writeCheckout(t, root)
	before := treeSnapshot(t, root)

	var out, errBuf bytes.Buffer
	// Bad token: 401/403 from the hub.
	if code := Run([]string{"roadmap", "sync", "--project", "alpha", "--root", root, "--url", url, "--token", "wrong"}, nil, &out, &errBuf); code == 0 {
		t.Fatalf("expected non-zero exit for bad token")
	}
	// Missing roadmap file exits non-zero without calling the hub.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"roadmap", "sync", "--project", "alpha", "--root", root, "--file", "docs/missing.md", "--url", url, "--token", "tok-alpha"}, nil, &out, &errBuf); code == 0 {
		t.Fatalf("expected non-zero exit for missing roadmap file")
	}
	// Oversized docs payload gets 413.
	big := filepath.Join(root, "docs", "huge.md")
	if err := os.WriteFile(big, []byte("# Huge\n\n"+strings.Repeat("x", model.MaxSnapshotBytes+10)), 0o644); err != nil {
		t.Fatal(err)
	}
	beforeBig := treeSnapshot(t, root)
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"docs", "sync", "--project", "alpha", "--root", root, "--path", "docs/huge.md", "--url", url, "--token", "tok-alpha"}, nil, &out, &errBuf); code == 0 {
		t.Fatalf("expected non-zero exit for 413")
	}
	if got := treeSnapshot(t, root); got != beforeBig {
		t.Fatalf("checkout mutated by failed sync")
	}
	if err := os.Remove(big); err != nil {
		t.Fatal(err)
	}
	if after := treeSnapshot(t, root); after != before {
		t.Fatalf("checkout mutated by failed syncs")
	}
}

func TestCLIRoadmapProjectListAndHelp(t *testing.T) {
	_, st, url := roadmapTestHub(t)
	root := t.TempDir()
	writeCheckout(t, root)
	var out, errBuf bytes.Buffer
	if code := Run([]string{"roadmap", "sync", "--project", "alpha", "--root", root, "--url", url, "--token", "tok-alpha"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("sync exit = %d stderr=%s", code, errBuf.String())
	}
	_ = st

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"roadmap", "alpha", "--url", url, "--token", "tok-alpha"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("roadmap alpha exit = %d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Ship sync") || !strings.Contains(out.String(), "roadmap: alpha") {
		t.Fatalf("text output missing entries: %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"roadmap", "alpha", "--json", "--url", url, "--token", "tok-alpha"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("roadmap alpha --json exit = %d stderr=%s", code, errBuf.String())
	}
	var payload struct {
		Project string               `json:"project"`
		Entries []model.RoadmapEntry `json:"entries"`
	}
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("json: %v\n%s", err, out.String())
	}
	if payload.Project != "alpha" || len(payload.Entries) != 5 {
		t.Fatalf("payload = %+v", payload)
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"roadmap", "--help"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("roadmap --help exit = %d", code)
	}
}

func TestCLIDocsGoldfishStillWorks(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run([]string{"docs", "--output", "json"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("docs --output json exit = %d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"roadmap"`) {
		t.Fatalf("roadmap missing from docs registry: %s", out.String())
	}
}

func TestParseRoadmapMarkdownD7Findings(t *testing.T) {
	root := t.TempDir()
	md := "# Title\n" +
		"## Real\n" +
		"```md\n" +
		"- [Fake](docs/fake.md) inside a fence\n" +
		"## Fenced heading\n" +
		"```\n" +
		"~~~\n" +
		"- ghost in tilde fence\n" +
		"~~~\n" +
		"- [Frag](design/sync.md#details) links with fragment [status: done]\n" +
		"  indented continuation [priority: urgent, milestone: v2] see FLAPBOARD-7\n"
	entries, warnings := parseRoadmapMarkdown(md, "docs/roadmap.md", root)
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1 (fenced items must be skipped): %+v", len(entries), entries)
	}
	e := entries[0]
	if e.Section != "Real" {
		t.Fatalf("section = %q, want Real (fenced ## must not change section)", e.Section)
	}
	if e.DocPath != "docs/design/sync.md" {
		t.Fatalf("doc path = %q, want fragment stripped", e.DocPath)
	}
	if e.Status != "" {
		t.Fatalf("status = %q, want empty for invalid inline status", e.Status)
	}
	if e.Priority != "urgent" || e.Milestone != "v2" {
		t.Fatalf("continuation metadata not applied: priority=%q milestone=%q", e.Priority, e.Milestone)
	}
	if strings.Join(e.OriginatingTickets, ",") != "FLAPBOARD-7" {
		t.Fatalf("tickets = %v", e.OriginatingTickets)
	}
	if len(warnings) == 0 {
		t.Fatalf("expected warning for invalid inline status 'done'")
	}
}

func TestParseRoadmapMarkdownH3BeforeH2IsSection(t *testing.T) {
	md := "### Early Section\n- [A](a.md)\n## Later\n### Milestone One\n- B item\n"
	entries, _ := parseRoadmapMarkdown(md, "docs/roadmap.md", t.TempDir())
	if len(entries) != 2 {
		t.Fatalf("entries = %d", len(entries))
	}
	if entries[0].Section != "Early Section" || entries[0].Milestone != "" {
		t.Fatalf("pre-H2 H3 must be section: %+v", entries[0])
	}
	if entries[1].Section != "Later" || entries[1].Milestone != "Milestone One" {
		t.Fatalf("post-H2 H3 must be milestone: %+v", entries[1])
	}
}

func TestCLIRoadmapHelpAndFlagOrder(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run([]string{"roadmap", "--help"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("roadmap --help exit = %d stderr=%s", code, errBuf.String())
	}
	_, _, url := roadmapTestHub(t)
	out.Reset()
	errBuf.Reset()
	// Flags before the project positional must parse too.
	if code := Run([]string{"roadmap", "--json", "alpha", "--url", url, "--token", "tok-alpha"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("flags-first exit = %d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"project"`) {
		t.Fatalf("json output = %s", out.String())
	}
}

func TestCLIRoadmapRetrieveFlagsAndStatusMapping(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if err := cmdRoadmapSync([]string{"--project", "acme", "--retrieve", "--file", "x.md"}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "--file") {
		t.Fatalf("--retrieve with --file: err=%v, want refusal naming --file", err)
	}
	if err := cmdRoadmapSync([]string{"--project", "acme", "--retrieve", "--repo", "a/b"}, &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "--repo") {
		t.Fatalf("--retrieve with --repo: err=%v, want refusal naming --repo", err)
	}

	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer legacy.Close()
	err := cmdRoadmapSync([]string{"--project", "acme", "--retrieve", "--url", legacy.URL, "--token", "t"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "predates") {
		t.Fatalf("plain 404: err=%v, want version-skew hint", err)
	}

	// Bodies below are the hub's real envelopes: writeError emits {"code", "error"}; the 502 verification
	// failure emits {"error": <code>, "message", "verification"}.
	disabled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"public_roadmap_not_enabled","error":"public roadmap retrieval is not enabled for this project"}`))
	}))
	defer disabled.Close()
	err = cmdRoadmapSync([]string{"--project", "acme", "--retrieve", "--url", disabled.URL, "--token", "t"}, &stdout, &stderr)
	if err == nil || !strings.Contains(err.Error(), "public_roadmap_not_enabled") || !strings.Contains(err.Error(), "is not enabled for this project") {
		t.Fatalf("409: err=%v, want hub code and message", err)
	}

	failed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":"public_roadmap_verification_failed","message":"fetch upstream: 503","verification":{"status":"failed","reason":"fetch upstream: 503","source_repo":"acme/beta","source_path":"docs/roadmap.md"}}`))
	}))
	defer failed.Close()
	err = cmdRoadmapSync([]string{"--project", "acme", "--retrieve", "--url", failed.URL, "--token", "t"}, &stdout, &stderr)
	for _, want := range []string{"public_roadmap_verification_failed", "fetch upstream: 503", "status=failed", "source_repo=acme/beta"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("502: err=%v, want %q", err, want)
		}
	}
}

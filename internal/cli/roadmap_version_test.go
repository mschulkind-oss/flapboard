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

const sharingAlpha = "repositories:\n  - owner/alpha\nroadmap_audiences:\n  - name: oss\n    principals:\n      - role:viewer\n"

func writeSharingAlpha(t *testing.T, storeRoot string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(storeRoot, "alpha", "sharing.yaml"), []byte(sharingAlpha), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCLIRoadmapSyncProvenanceFlagsSendOnlyWhenGiven(t *testing.T) {
	// Each case uses a fresh hub: provenance is excluded from ContentHash, so a second identical
	// sync is a no-op that does not rewrite the stored snapshot.
	cases := []struct {
		name     string
		extra    []string
		wantRepo string
		wantRev  string
	}{
		{"plain", nil, "", ""},
		{"flags", []string{"--repo", "owner/alpha", "--revision", "abc123"}, "owner/alpha", "abc123"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, st, url := roadmapTestHub(t)
			writeSharingAlpha(t, st.Root())
			root := t.TempDir()
			writeCheckout(t, root)
			args := append([]string{"roadmap", "sync", "--project", "alpha", "--root", root, "--url", url, "--token", "tok-alpha"}, tc.extra...)
			var out, errBuf bytes.Buffer
			if code := Run(args, nil, &out, &errBuf); code != 0 {
				t.Fatalf("sync exit = %d stderr=%s", code, errBuf.String())
			}
			snap, err := st.LoadRoadmapSnapshot("alpha")
			if err != nil {
				t.Fatal(err)
			}
			if snap.SourceRepo != tc.wantRepo || snap.SourceRevision != tc.wantRev {
				t.Fatalf("stored provenance = %q %q, want %q %q", snap.SourceRepo, snap.SourceRevision, tc.wantRepo, tc.wantRev)
			}
		})
	}
}

func TestCLIRoadmapSyncMismatchPrintsRemedy(t *testing.T) {
	_, st, url := roadmapTestHub(t)
	writeSharingAlpha(t, st.Root())
	root := t.TempDir()
	writeCheckout(t, root)
	var out, errBuf bytes.Buffer
	args := []string{"roadmap", "sync", "--project", "alpha", "--root", root, "--url", url, "--token", "tok-alpha", "--repo", "other/elsewhere"}
	if code := Run(args, nil, &out, &errBuf); code == 0 {
		t.Fatalf("mismatched --repo exit = 0, want failure")
	}
	if !strings.Contains(errBuf.String(), "roadmap_source") {
		t.Fatalf("mismatch remedy missing: %s", errBuf.String())
	}
}

func TestCLIRoadmapBareWordsStillProjectSlugs(t *testing.T) {
	_, _, url := roadmapTestHub(t)
	var out, errBuf bytes.Buffer
	for _, word := range []string{"version", "verify"} {
		out.Reset()
		errBuf.Reset()
		// A slug that does not exist is a hub 404, never the roadmap usage text.
		_ = Run([]string{"roadmap", word, "--url", url, "--token", "tok-alpha"}, nil, &out, &errBuf)
		if strings.Contains(out.String()+errBuf.String(), "usage: flapboard roadmap ") {
			t.Fatalf("roadmap %s printed usage instead of listing a project", word)
		}
	}
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"roadmap", "--help"}, nil, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "usage: flapboard roadmap") {
		t.Fatalf("roadmap --help = %d %q", code, out.String())
	}
}

func TestCLIRoadmapVersionWorkflows(t *testing.T) {
	_, st, url := roadmapTestHub(t)
	writeSharingAlpha(t, st.Root())
	root := t.TempDir()
	writeCheckout(t, root)
	tok := []string{"--url", url, "--token", "tok-alpha", "--project", "alpha"}
	var out, errBuf bytes.Buffer

	if code := Run(append([]string{"roadmap-version", "list", "alpha", "--json"}, tok[:4]...), nil, &out, &errBuf); code != 0 {
		t.Fatalf("list exit = %d stderr=%s", code, errBuf.String())
	}
	var listing struct {
		Project   string `json:"project"`
		Audiences []struct {
			Name string `json:"name"`
		} `json:"audiences"`
	}
	if err := json.Unmarshal(out.Bytes(), &listing); err != nil {
		t.Fatalf("list JSON: %v\n%s", err, out.String())
	}
	if listing.Project != "alpha" || len(listing.Audiences) != 1 || listing.Audiences[0].Name != "oss" {
		t.Fatalf("list = %+v", listing)
	}

	out.Reset()
	errBuf.Reset()
	pub := []string{"roadmap-version", "publish", "--audience", "oss", "--file", "docs/roadmap.md", "--root", root}
	if code := Run(append(pub, tok...), nil, &out, &errBuf); code != 0 {
		t.Fatalf("publish exit = %d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "audience=oss") {
		t.Fatalf("publish output = %s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := Run(append([]string{"roadmap-version", "request-refresh", "--audience", "oss"}, tok...), nil, &out, &errBuf); code != 0 {
		t.Fatalf("request-refresh exit = %d stderr=%s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := Run(append([]string{"roadmap-version", "verify", "--status", "verified"}, tok...), nil, &out, &errBuf); code != 0 {
		t.Fatalf("verify source exit = %d stderr=%s", code, errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := Run(append([]string{"roadmap-version", "verify", "--status", "bogus"}, tok...), nil, &out, &errBuf); code == 0 {
		t.Fatalf("verify with bogus status exit = 0")
	}
}

func TestCLIRoadmapVersionHelpAndDocsIndex(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := Run([]string{"roadmap-version", "--help"}, nil, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "publish") {
		t.Fatalf("roadmap-version --help = %d %q", code, out.String())
	}
	out.Reset()
	if code := Run([]string{"docs", "--json"}, nil, &out, &errBuf); code != 0 || !strings.Contains(out.String(), `"roadmap-version"`) {
		t.Fatalf("docs --json does not list roadmap-version: %s", out.String())
	}
}

// TestCLIRoadmapVersionListJSONKeepsEveryField serves a fully populated owner listing and checks
// that --json re-emits the source verification, invalid-source flag and per-audience records.
func TestCLIRoadmapVersionListJSONKeepsEveryField(t *testing.T) {
	const body = `{"project":"alpha","repositories":["owner/alpha"],"roadmap_source":"owner/alpha",` +
		`"roadmap_source_invalid":true,"source_verification":{"status":"verified","content_hash":"sha256:src"},` +
		`"rollback_ready":false,"rollback_uncovered":["oss"],"sharing_errors":[],"future_field":{"kept":true},` +
		`"audiences":[{"name":"oss","principals":["role:viewer"],"maintainer_updates":true,` +
		`"pending":{"content_hash":"sha256:p"},"approved":{"content_hash":"sha256:a"},` +
		`"verification":{"status":"failed","content_hash":"sha256:a","reason":"drift"},` +
		`"review":{"causes":["source_changed"]},"superseded":true}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/projects/alpha/roadmap/versions" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	var out, errBuf bytes.Buffer
	if code := Run([]string{"roadmap-version", "list", "alpha", "--json", "--url", srv.URL, "--token", "tok"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("list exit = %d stderr=%s", code, errBuf.String())
	}
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("list JSON: %v\n%s", err, out.String())
	}
	if got["roadmap_source_invalid"] != true || got["source_verification"] == nil {
		t.Fatalf("source fields dropped: %s", out.String())
	}
	aud := got["audiences"].([]any)[0].(map[string]any)
	for _, k := range []string{"verification", "review", "maintainer_updates", "approved", "pending"} {
		if aud[k] == nil {
			t.Fatalf("audience field %q dropped: %s", k, out.String())
		}
	}
	if _, ok := got["future_field"]; !ok {
		t.Fatalf("additive top-level field dropped: %s", out.String())
	}
	if aud["superseded"] != true {
		t.Fatalf("superseded dropped: %s", out.String())
	}
}

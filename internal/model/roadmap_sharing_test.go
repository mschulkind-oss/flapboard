package model

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestSharingPublicRoadmapFailsClosed(t *testing.T) {
	var nilCfg *SharingConfig
	if nilCfg.PublicRoadmapEnabled() || nilCfg.PublicRoadmapRetrieveEnabled() {
		t.Fatal("nil sharing config must not opt in")
	}
	if p, invalid := nilCfg.EffectivePublicRoadmapPath(nil); p != "docs/roadmap.md" || invalid {
		t.Fatalf("nil default path = %q, %v", p, invalid)
	}

	cases := []struct {
		name string
		cfg  *SharingConfig
		enab bool
		retr bool
	}{
		{"absent block", &SharingConfig{}, false, false},
		{"opt-out", &SharingConfig{PublicRoadmap: &SharingPublicRoadmap{Enabled: false, Retrieve: true}}, false, false},
		{"retrieve without enabled", &SharingConfig{PublicRoadmap: &SharingPublicRoadmap{Retrieve: true}}, false, false},
		{"enabled only", &SharingConfig{PublicRoadmap: &SharingPublicRoadmap{Enabled: true}}, true, false},
		{"enabled and retrieve", &SharingConfig{PublicRoadmap: &SharingPublicRoadmap{Enabled: true, Retrieve: true}}, true, true},
	}
	for _, tc := range cases {
		if got := tc.cfg.PublicRoadmapEnabled(); got != tc.enab {
			t.Errorf("%s: enabled = %v, want %v", tc.name, got, tc.enab)
		}
		if got := tc.cfg.PublicRoadmapRetrieveEnabled(); got != tc.retr {
			t.Errorf("%s: retrieve = %v, want %v", tc.name, got, tc.retr)
		}
	}
}

func TestEffectivePublicRoadmapPathResolution(t *testing.T) {
	cfgWithPath := func(p string) *SharingConfig {
		return &SharingConfig{PublicRoadmap: &SharingPublicRoadmap{Path: p}}
	}
	docs := func(r string) *ProjectDocsConfig { return &ProjectDocsConfig{Roadmap: r} }

	tests := []struct {
		name    string
		cfg     *SharingConfig
		docs    *ProjectDocsConfig
		want    string
		invalid bool
	}{
		{"default", nil, nil, "docs/roadmap.md", false},
		{"docs roadmap wins over default", nil, docs("plans/road.md"), "plans/road.md", false},
		{"public path wins over docs", cfgWithPath(" ROADMAP.md "), docs("plans/road.md"), "ROADMAP.md", false},
		{"public path traversal fails closed", cfgWithPath("../secret.md"), docs("docs/roadmap.md"), "", true},
		{"docs traversal fails closed", nil, docs("../secret.md"), "", true},
		{"docs traversal with public path omitted", &SharingConfig{PublicRoadmap: &SharingPublicRoadmap{Enabled: true}}, docs("../../x.md"), "", true},
		{"whitespace docs roadmap uses default", nil, docs("   "), "docs/roadmap.md", false},
	}
	for _, tc := range tests {
		got, invalid := tc.cfg.EffectivePublicRoadmapPath(tc.docs)
		if got != tc.want || invalid != tc.invalid {
			t.Errorf("%s: got (%q, %v), want (%q, %v)", tc.name, got, invalid, tc.want, tc.invalid)
		}
	}
}

func TestSharingPublicRoadmapYAMLRoundTrip(t *testing.T) {
	raw := `public_roadmap:
  enabled: true
  retrieve: true
  path: docs/roadmap.md
  ref: main
`
	var cfg SharingConfig
	if err := yaml.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatal(err)
	}
	if !cfg.PublicRoadmapRetrieveEnabled() || cfg.PublicRoadmap.Path != "docs/roadmap.md" || cfg.PublicRoadmap.Ref != "main" {
		t.Fatalf("parsed = %+v", cfg.PublicRoadmap)
	}
	out, err := yaml.Marshal(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	var back SharingConfig
	if err := yaml.Unmarshal(out, &back); err != nil {
		t.Fatal(err)
	}
	if *back.PublicRoadmap != *cfg.PublicRoadmap {
		t.Fatalf("round trip = %+v, want %+v", back.PublicRoadmap, cfg.PublicRoadmap)
	}

	// An absent block must not be serialized, so older hubs see no new key.
	empty, err := yaml.Marshal(&SharingConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(empty), "public_roadmap") {
		t.Fatalf("absent block serialized: %s", empty)
	}
}

func TestRoadmapAdditiveFieldsOmitEmpty(t *testing.T) {
	snap := RoadmapSnapshot{Project: "p", ContentHash: "sha256:x"}
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "public_retrieved") {
		t.Fatalf("zero PublicRetrieved serialized: %s", raw)
	}
	snap.PublicRetrieved = true
	raw, _ = json.Marshal(snap)
	var back RoadmapSnapshot
	if err := json.Unmarshal(raw, &back); err != nil || !back.PublicRetrieved {
		t.Fatalf("PublicRetrieved round trip failed: %v %+v", err, back)
	}

	rec := RoadmapVerificationRecord{Status: VerificationVerified, ContentHash: "sha256:y",
		SourceRepo: "o/r", SourcePath: "docs/roadmap.md", SourceRef: "main",
		SourceRevision: "abc", SourceURL: "https://github.com/o/r/blob/main/docs/roadmap.md", PublicManaged: true}
	raw, err = json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	var recBack RoadmapVerificationRecord
	if err := json.Unmarshal(raw, &recBack); err != nil || recBack != rec {
		t.Fatalf("verification round trip = %+v (%v), want %+v", recBack, err, rec)
	}
	bare, _ := json.Marshal(RoadmapVerificationRecord{Status: VerificationFailed})
	for _, k := range []string{"source_repo", "source_path", "source_ref", "source_revision", "source_url", "public_managed"} {
		if strings.Contains(string(bare), k) {
			t.Fatalf("empty %s serialized: %s", k, bare)
		}
	}
}

func TestParseRoadmapMarkdownZeroFilesystem(t *testing.T) {
	// Run from a directory that holds the linked doc. The pure parser must not stat or read it,
	// so frontmatter visibility stays unset and DocPath is only a repo key.
	dir := t.TempDir()
	doc := "---\nvisibility: private\n---\n# Doc\n"
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "feature.md"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })

	md := "## Now\n- [Feature](feature.md) — ships soon [status: in_progress]\n"
	entries, warnings := ParseRoadmapMarkdown(md, "docs/roadmap.md")
	if len(warnings) != 0 || len(entries) != 1 {
		t.Fatalf("entries=%+v warnings=%v", entries, warnings)
	}
	e := entries[0]
	if e.DocPath != "docs/feature.md" || e.Visibility != "" || len(e.AudienceTags) != 0 {
		t.Fatalf("pure parser touched disk: %+v", e)
	}
	if e.Title != "Feature" || e.Section != "Now" || e.Status != "in_progress" || e.Body != "ships soon" {
		t.Fatalf("entry = %+v", e)
	}
}

func TestParseRoadmapMarkdownParityEdges(t *testing.T) {
	md := strings.Join([]string{
		"# Title",
		"## Next",
		"### Milestone A",
		"- [x] **Done thing.** Body text [priority: high] see ENG-12",
		"  continuation ENG-12 [milestone: beta]",
		"```",
		"- not an entry",
		"## not a section",
		"```",
		"- Plain. rest of sentence",
		"1. Numbered — dash body",
	}, "\n")
	entries, _ := ParseRoadmapMarkdown(md, "./docs//roadmap.md")
	if len(entries) != 3 {
		t.Fatalf("entries = %d: %+v", len(entries), entries)
	}
	first := entries[0]
	if first.RoadmapPath != "docs/roadmap.md" || first.Section != "Next" {
		t.Fatalf("first = %+v", first)
	}
	if first.Status != "resolved" || first.Priority != "high" || first.Milestone != "beta" {
		t.Fatalf("metadata = %+v", first)
	}
	if len(first.OriginatingTickets) != 1 || first.OriginatingTickets[0] != "ENG-12" {
		t.Fatalf("tickets = %v", first.OriginatingTickets)
	}
	if entries[1].Title != "Plain" || entries[1].Section != "Next" || entries[1].Milestone != "Milestone A" {
		t.Fatalf("second = %+v", entries[1])
	}
	if entries[2].Title != "Numbered" || entries[2].Body != "dash body" {
		t.Fatalf("third = %+v", entries[2])
	}
}

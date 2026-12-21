package hub

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// ticketFileForTest returns the ticket.md path of a ticket in project alpha.
func ticketFileForTest(t *testing.T, root, id string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(root, "alpha", id+"*", "ticket.md"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("ticket.md for %s: %v %v", id, matches, err)
	}
	return matches[0]
}

// appendFrontmatterForTest appends raw YAML lines to the end of a ticket's frontmatter.
func appendFrontmatterForTest(t *testing.T, path, extra string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	end := strings.Index(s[4:], "\n---\n")
	if !strings.HasPrefix(s, "---\n") || end < 0 {
		t.Fatalf("no frontmatter in %s", path)
	}
	cut := end + 5
	if err := os.WriteFile(path, []byte(s[:cut]+extra+s[cut:]), 0o644); err != nil {
		t.Fatal(err)
	}
}

// effectiveFrontmatterForTest decodes ticket.md frontmatter with YAML merge semantics applied.
func effectiveFrontmatterForTest(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "<<") {
		t.Fatalf("literal merge key text in %s:\n%s", path, raw)
	}
	var got map[string]any
	end := strings.Index(string(raw)[4:], "\n---\n")
	if err := yaml.Unmarshal(raw[4:4+end], &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestMergeTicketPreservesMergedUnknownFrontmatter(t *testing.T) {
	t.Parallel()
	h, st, _ := newTestRoadmapHub(t)
	target, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "Root", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatal(err)
	}
	source, _, err := h.CreateTicket(CreateTicketInput{Project: "alpha", Kind: "bug", Title: "Dup", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatal(err)
	}
	srcPath := ticketFileForTest(t, st.Root(), source.ID)
	tgtPath := ticketFileForTest(t, st.Root(), target.ID)
	appendFrontmatterForTest(t, srcPath, "<<: {future_src: from-source}\nfuture_shared: source-explicit\n")
	appendFrontmatterForTest(t, tgtPath, "base_t: &bt {future_t: 1, future_shared: merged}\n<<: [*bt, {future_u: 2}]\n")

	if _, err := h.MergeTicket(source.ID, MergeTicketInput{TargetID: target.ID, Actor: "project:alpha/agent", Reason: "dup"}); err != nil {
		t.Fatalf("MergeTicket: %v", err)
	}

	wantSrc := map[string]any{"future_src": "from-source", "future_shared": "source-explicit", "status": "closed"}
	gotSrc := effectiveFrontmatterForTest(t, srcPath)
	for k, v := range wantSrc {
		if !reflect.DeepEqual(gotSrc[k], v) {
			t.Fatalf("source %s = %#v, want %#v", k, gotSrc[k], v)
		}
	}
	wantTgt := map[string]any{"future_t": 1, "future_u": 2, "future_shared": "merged"}
	gotTgt := effectiveFrontmatterForTest(t, tgtPath)
	for k, v := range wantTgt {
		if !reflect.DeepEqual(gotTgt[k], v) {
			t.Fatalf("target %s = %#v, want %#v", k, gotTgt[k], v)
		}
	}
}

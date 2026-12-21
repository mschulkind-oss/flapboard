package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"gopkg.in/yaml.v3"
)

// injectTicketFrontmatter appends raw YAML lines to ticket.md's frontmatter, as a newer writer would.
func injectTicketFrontmatter(t *testing.T, path, extra string) {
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
	s = s[:cut] + extra + s[cut:]
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// assertUnknownFrontmatter fails unless ticket.md still carries the unknown key with its original value.
func assertUnknownFrontmatter(t *testing.T, path string, want map[string]any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fm, _, err := splitFrontmatter(raw)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := yaml.Unmarshal(fm, &got); err != nil {
		t.Fatal(err)
	}
	for k, v := range want {
		if !reflect.DeepEqual(got[k], v) {
			t.Fatalf("after rewrite %s = %#v, want %#v\n%s", k, got[k], v, fm)
		}
	}
}

func TestUnknownFrontmatterSurvivesOrdinaryRewrites(t *testing.T) {
	st, dir := newRequestStore(t)
	if _, err := st.AdoptProject(model.Project{Slug: "other", DisplayName: "other"}); err != nil {
		t.Fatal(err)
	}
	tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "task", Title: "Unknown keys", Reporter: "a"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "tillr", tk.DisplayID(), "ticket.md")
	injectTicketFrontmatter(t, path, "future_rules:\n  - {states: [in_progress], metadata: true}\nfuture_scalar: 42\n")
	want := map[string]any{
		"future_rules":  []any{map[string]any{"states": []any{"in_progress"}, "metadata": true}},
		"future_scalar": 42,
	}
	assertUnknownFrontmatter(t, path, want)

	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "b", Body: "hi"}, false, nil); err != nil {
		t.Fatal(err)
	}
	assertUnknownFrontmatter(t, path, want)

	if _, err := st.AckTicket(tk.ID, "tillr", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	assertUnknownFrontmatter(t, path, want)

	if _, err := st.UpdateTicket(tk.ID, func(x *model.Ticket) error { x.Priority = "high"; return nil }); err != nil {
		t.Fatal(err)
	}
	assertUnknownFrontmatter(t, path, want)

	if _, err := st.UpdateTicket(tk.ID, func(x *model.Ticket) error { x.Slug = "renamed-slug"; return nil }); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "tillr", tk.ID+"-renamed-slug", "ticket.md")
	assertUnknownFrontmatter(t, path, want)

	_, moved, _, err := st.MoveTicket(tk.ID, "other")
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "other", moved.DisplayID(), "ticket.md")
	assertUnknownFrontmatter(t, path, want)
}

func TestUnknownFrontmatterNeverLeaksIntoJSON(t *testing.T) {
	st, dir := newRequestStore(t)
	tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "task", Title: "JSON", Reporter: "a"})
	if err != nil {
		t.Fatal(err)
	}
	injectTicketFrontmatter(t, filepath.Join(dir, "tillr", tk.DisplayID(), "ticket.md"), "future_scalar: 1\n")
	got, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.UnknownFrontmatter) != 1 {
		t.Fatalf("unknown frontmatter not captured: %v", got.UnknownFrontmatter)
	}
	bs, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bs), "future_scalar") {
		t.Fatalf("unknown key leaked into JSON: %s", bs)
	}
}

// TestUnknownFrontmatterAliasIntoKnownFieldStaysValid proves a preserved value that aliases an anchor
// on a known field is expanded, so the rewritten ticket.md parses and keeps the value.
func TestUnknownFrontmatterAliasIntoKnownFieldStaysValid(t *testing.T) {
	st, dir := newRequestStore(t)
	tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "task", Title: "Example", Reporter: "a"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "tillr", tk.DisplayID(), "ticket.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(raw), "title: Example", "title: &label Example", 1)
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	injectTicketFrontmatter(t, path, "future_label: *label\n")
	if _, err := st.UpdateTicket(tk.ID, func(x *model.Ticket) error { x.Priority = "high"; return nil }); err != nil {
		t.Fatalf("rewrite with aliased unknown value: %v", err)
	}
	assertUnknownFrontmatter(t, path, map[string]any{"future_label": "Example"})
	got, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatalf("reread after rewrite: %v", err)
	}
	if got.Title != "Example" {
		t.Fatalf("known title changed: %q", got.Title)
	}
}

// assertNoLiteralMergeKey fails if ticket.md carries a literal string key "<<", which would be
// re-read as a plain key rather than as a merge.
func assertNoLiteralMergeKey(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fm, _, err := splitFrontmatter(raw)
	if err != nil {
		t.Fatal(err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(fm, &doc); err != nil {
		t.Fatal(err)
	}
	m := doc.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "<<" && m.Content[i].Tag == "!!str" {
			t.Fatalf("literal \"<<\" key emitted:\n%s", fm)
		}
	}
}

// captureFrontmatterForTest parses a bare frontmatter mapping the way parseTicketMarkdown does.
func captureFrontmatterForTest(t *testing.T, fm string) model.Ticket {
	t.Helper()
	var tk model.Ticket
	if err := yaml.Unmarshal([]byte(fm), &tk); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if err := captureUnknownFrontmatter([]byte(fm), &tk); err != nil {
		t.Fatalf("capture: %v", err)
	}
	return tk
}

// unknownValue decodes one preserved unknown frontmatter value.
func unknownValue(t *testing.T, tk model.Ticket, key string) any {
	t.Helper()
	n, ok := tk.UnknownFrontmatter[key]
	if !ok {
		t.Fatalf("unknown key %q not captured; have %v", key, tk.UnknownFrontmatter)
	}
	var v any
	if err := n.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestUnknownFrontmatterMergeKeySurvivesOrdinaryRewrites(t *testing.T) {
	st, dir := newRequestStore(t)
	if _, err := st.AdoptProject(model.Project{Slug: "other", DisplayName: "other"}); err != nil {
		t.Fatal(err)
	}
	tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "task", Title: "Merge keys", Reporter: "a"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "tillr", tk.DisplayID(), "ticket.md")
	injectTicketFrontmatter(t, path, "<<: {future_key: value}\n")
	want := map[string]any{"future_key": "value"}
	assertUnknownFrontmatter(t, path, want)
	assertNoLiteralMergeKey(t, path)

	if _, _, err := st.AddCommentRecord(tk.ID, model.Comment{Author: "b", Body: "hi"}, false, nil); err != nil {
		t.Fatal(err)
	}
	assertUnknownFrontmatter(t, path, want)
	assertNoLiteralMergeKey(t, path)

	if _, err := st.AckTicket(tk.ID, "tillr", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	assertUnknownFrontmatter(t, path, want)
	assertNoLiteralMergeKey(t, path)

	if _, err := st.UpdateTicket(tk.ID, func(x *model.Ticket) error { x.Priority = "high"; return nil }); err != nil {
		t.Fatal(err)
	}
	assertUnknownFrontmatter(t, path, want)
	assertNoLiteralMergeKey(t, path)

	if _, err := st.UpdateTicket(tk.ID, func(x *model.Ticket) error { x.Slug = "merged-slug"; return nil }); err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "tillr", tk.ID+"-merged-slug", "ticket.md")
	assertUnknownFrontmatter(t, path, want)
	assertNoLiteralMergeKey(t, path)

	_, moved, _, err := st.MoveTicket(tk.ID, "other")
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "other", moved.DisplayID(), "ticket.md")
	assertUnknownFrontmatter(t, path, want)
	assertNoLiteralMergeKey(t, path)
}

func TestCaptureMergeKeySemantics(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		fm   string
		want map[string]any
	}{
		{"mapping merge", "<<: {future_key: value}\n", map[string]any{"future_key": "value"}},
		{"anchor merge", "base: &b {future_a: 1, shared: base}\n<<: *b\n",
			map[string]any{"future_a": 1, "shared": "base", "base": map[string]any{"future_a": 1, "shared": "base"}}},
		{"sequence earlier wins", "<<: [{future_k: first}, {future_k: second, only_second: 2}]\n",
			map[string]any{"future_k": "first", "only_second": 2}},
		{"explicit wins after merge", "<<: {future_k: merged}\nfuture_k: explicit\n", map[string]any{"future_k": "explicit"}},
		{"explicit wins before merge", "future_k: explicit\n<<: {future_k: merged}\n", map[string]any{"future_k": "explicit"}},
		{"quoted merge key is literal", "\"<<\": literal\n", map[string]any{"<<": "literal"}},
		{"nested merge inside unknown value", "base_val: &base {x: 1}\nfuture_obj: {<<: *base, extra: 1}\n",
			map[string]any{"base_val": map[string]any{"x": 1}, "future_obj": map[string]any{"x": 1, "extra": 1}}},
		{"nested merge inside merged mapping", "base: &b {<<: {future_n: 9}, future_m: 2}\n<<: *b\n",
			map[string]any{"future_n": 9, "future_m": 2, "base": map[string]any{"future_n": 9, "future_m": 2}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tk := captureFrontmatterForTest(t, c.fm)
			if _, ok := tk.UnknownFrontmatter["<<"]; ok && c.name != "quoted merge key is literal" {
				t.Fatalf("literal \"<<\" captured: %v", tk.UnknownFrontmatter)
			}
			for k, want := range c.want {
				if got := unknownValue(t, tk, k); !reflect.DeepEqual(got, want) {
					t.Fatalf("%s = %#v, want %#v", k, got, want)
				}
			}
			if len(tk.UnknownFrontmatter) != len(c.want) {
				t.Fatalf("captured %v, want keys %v", tk.UnknownFrontmatter, c.want)
			}
			// The rewritten frontmatter must re-parse and keep the same effective keys.
			out, err := marshalTicketFrontmatter(tk)
			if err != nil {
				t.Fatal(err)
			}
			re := captureFrontmatterForTest(t, string(out))
			if len(re.UnknownFrontmatter) != len(c.want) {
				t.Fatalf("re-captured %v from\n%s", re.UnknownFrontmatter, out)
			}
			for k, want := range c.want {
				if got := unknownValue(t, re, k); !reflect.DeepEqual(got, want) {
					t.Fatalf("after rewrite %s = %#v, want %#v", k, got, want)
				}
			}
		})
	}
}

func TestCaptureMergeKeyKnownFieldsNotResurrected(t *testing.T) {
	t.Parallel()
	tk := captureFrontmatterForTest(t, "title: T\n<<: {priority: high, future_k: 1}\n")
	if _, ok := tk.UnknownFrontmatter["priority"]; ok {
		t.Fatalf("known field from merge captured as unknown: %v", tk.UnknownFrontmatter)
	}
	if got := unknownValue(t, tk, "future_k"); got != 1 {
		t.Fatalf("future_k = %#v", got)
	}
	tk.Priority = ""
	out, err := marshalTicketFrontmatter(tk)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "high") {
		t.Fatalf("cleared known field resurrected:\n%s", out)
	}
}

func TestUnknownFrontmatterMergeKeyNeverLeaksIntoJSON(t *testing.T) {
	t.Parallel()
	tk := captureFrontmatterForTest(t, "<<: {future_key: value}\n")
	bs, err := json.Marshal(tk)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bs), "future_key") {
		t.Fatalf("merged unknown key leaked into JSON: %s", bs)
	}
}

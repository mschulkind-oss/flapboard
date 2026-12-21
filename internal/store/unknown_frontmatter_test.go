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

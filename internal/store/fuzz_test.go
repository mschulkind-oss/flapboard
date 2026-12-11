package store

import (
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"gopkg.in/yaml.v3"
)

func FuzzSplitFrontmatter(f *testing.F) {
	seeds := [][]byte{
		[]byte(""),
		[]byte("---\n---\n"),
		[]byte("---\nid: TILLR-1\n---\nhello\n"),
		[]byte("---\r\nid: TILLR-1\r\n---\r\nhello\r\n"),
		[]byte("---\nno-closing-fence"),
		[]byte("not-frontmatter\n---\n"),
		[]byte("---\n\x00\xff\n---\nbody"),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		_, _, _ = splitFrontmatter(raw)
	})
}

func FuzzTicketMarkdownRoundTrip(f *testing.F) {
	f.Add("TILLR-1", "tillr", "Fix bug", "Some body\nwith lines", "fix-bug", "urgent", "bug")
	f.Add("INBOX-42", "inbox", "Line\nBreak\nTitle", "---\nfake fence\n---", "slug", "a,b", "feature")
	f.Add("FLAP-9", "flapboard", "", "", "", "", "question")
	f.Fuzz(func(t *testing.T, id, project, title, body, slug, label, kind string) {
		for _, s := range []string{id, project, slug, label, kind} {
			if strings.ContainsAny(s, "\r\n") {
				return
			}
		}
		var labels []string
		if label != "" {
			labels = []string{label}
		}
		tk := model.Ticket{
			ID:      id,
			Project: project,
			Title:   title,
			Body:    body,
			Slug:    slug,
			Labels:  labels,
			Kind:    kind,
			Status:  "open",
		}
		raw, err := marshalTicketMarkdown(tk)
		if err != nil {
			return
		}
		fm, _, err := splitFrontmatter(raw)
		if err != nil {
			t.Fatalf("splitFrontmatter failed on marshaled ticket: %v", err)
		}
		var out model.Ticket
		if err := yaml.Unmarshal(fm, &out); err != nil {
			t.Fatalf("yaml.Unmarshal failed on marshaled ticket frontmatter: %v", err)
		}
	})
}

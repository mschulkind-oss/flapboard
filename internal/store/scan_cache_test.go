package store

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestScanCacheTracksTicketFileContent checks that the dependency and sequence scans reuse parsed
// tickets only while their ticket.md bytes are unchanged, and still fail closed on corruption.
func TestScanCacheTracksTicketFileContent(t *testing.T) {
	root := t.TempDir()
	st, err := NewMarkdownStore(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	a, err := st.CreateTicket(model.Ticket{Project: "alpha", Title: "a"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateTicket(model.Ticket{Project: "alpha", Title: "b"})
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(raw string) model.DependencyResolution {
		t.Helper()
		_, status, _, err := st.ResolveDependencyRef(raw)
		if err != nil {
			t.Fatalf("ResolveDependencyRef(%q): %v", raw, err)
		}
		return status
	}
	// The first resolve warms the scan cache; the rewrite below must still be picked up.
	if got := resolve(b.ID); got != model.ResolutionResolved {
		t.Fatalf("resolve %s = %v, want resolved", b.ID, got)
	}

	// Rewrite a's ticket.md on disk, bypassing the store, and check the next scan sees the new bytes.
	path := filepath.Join(root, "alpha", a.ID+"-"+a.Slug, "ticket.md")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("---\nid: "+a.ID+"\nproject: alpha\naliases: [ALPHA-77]\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := resolve("ALPHA-77"); got != model.ResolutionResolved {
		t.Fatalf("alias from rewritten ticket.md = %v, want resolved", got)
	}

	// Corrupt the file: the locked graph load must fail closed rather than serve the cached parse.
	if err := os.WriteFile(path, []byte("not frontmatter"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.ResolveDependencyRef(b.ID); err == nil {
		t.Fatal("malformed ticket.md must fail the dependency-graph load")
	}
}

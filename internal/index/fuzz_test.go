package index

import (
	"path/filepath"
	"testing"
)

func FuzzFormatFTS5Query(f *testing.F) {
	seeds := []string{
		"",
		"hello",
		"yolo-jail",
		"TILLR-14",
		`"exact phrase" AND other`,
		`"unclosed quote`,
		`foo OR bar NOT baz`,
		`AND OR NOT NEAR`,
		`* ^ : () [] {}`,
		`a-b-c:d*e"f'g`,
		"\x00\t\r\n",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	dbPath := filepath.Join(f.TempDir(), "fuzz-fts.db")
	idx, err := Open(dbPath)
	if err != nil {
		f.Fatalf("open fuzz index: %v", err)
	}
	f.Cleanup(func() {
		_ = idx.Close()
	})

	f.Fuzz(func(t *testing.T, raw string) {
		_ = formatFTS5Query(raw)
		if _, err := idx.SearchTickets(raw, ListFilter{Limit: 5}); err != nil {
			t.Fatalf("SearchTickets(%q) failed: %v", raw, err)
		}
	})
}

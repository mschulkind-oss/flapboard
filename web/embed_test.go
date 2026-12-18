package web

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
)

func TestDistExposesGitkeepWithoutBundle(t *testing.T) {
	dist := Dist()
	if dist == nil {
		t.Fatal("Dist() returned nil")
	}
	// .gitkeep is tracked, so it must always be embedded and readable even
	// before `just web-sync` has produced a bundle.
	if _, err := fs.Stat(dist, ".gitkeep"); err != nil {
		t.Fatalf("expected .gitkeep in Dist(): %v", err)
	}
}

func TestIndexHTMLGracefulWhenAbsentOrPresent(t *testing.T) {
	body, err := IndexHTML()
	if err != nil {
		// Without a built bundle the embed must report absence rather than panic.
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("IndexHTML() error = %v, want fs.ErrNotExist", err)
		}
		if body != nil {
			t.Fatalf("IndexHTML() body = %d bytes alongside error, want nil", len(body))
		}
		return
	}
	// A bundle was built into web/dist: it must be the SPA shell.
	if !strings.Contains(string(body), `id="root"`) {
		t.Fatalf("IndexHTML() missing #root mount point: %.120q", body)
	}
}

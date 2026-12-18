package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestLoadSharingMissingAndInvalid(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := st.LoadSharing("alpha")
	if err != nil || cfg != nil {
		t.Fatalf("missing file: got (%v, %v), want (nil, nil)", cfg, err)
	}
	path := filepath.Join(dir, "alpha", SharingFileName)
	for name, body := range map[string]string{
		"syntax":    "roadmap_audiences: [\n",
		"wrongType": "roadmap_audiences: \"x\"\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.LoadSharing("alpha"); !errors.Is(err, ErrSharingInvalid) {
			t.Fatalf("%s: err = %v, want ErrSharingInvalid", name, err)
		}
	}
	if _, err := st.LoadSharing("../x"); err == nil {
		t.Fatal("bad slug must be refused")
	}
}

func TestSharingFileSurvivesProjectWrites(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "alpha", SharingFileName)
	want := []byte("repositories: [acme/app]\n")
	if err := os.WriteFile(path, want, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateProject("alpha", func(p *model.Project) error { p.Repo = "acme/app"; return nil }); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("sharing.yaml changed by UpdateProject: %q, %v", got, err)
	}
}

func TestLoadSharingRejectsTrailingMalformedDocument(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "alpha", SharingFileName)
	for name, body := range map[string]string{
		"trailingMalformed": "repositories: [acme/app]\n---\nroadmap_audiences: [\n",
		"trailingValid":     "repositories: [acme/app]\n---\nrepositories: [acme/other]\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if cfg, err := st.LoadSharing("alpha"); !errors.Is(err, ErrSharingInvalid) {
			t.Fatalf("%s: got (%v, %v), want ErrSharingInvalid", name, cfg, err)
		}
	}
}

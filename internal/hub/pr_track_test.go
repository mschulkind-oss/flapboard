package hub

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestTrackPRByURL(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if _, _, err := h.AdoptProject(AdoptProjectInput{
		Slug:        "code-review",
		DisplayName: "Code Review",
		Kinds:       []string{"pr", "task"},
	}); err != nil {
		t.Fatal(err)
	}

	var fetchedRepo string
	var fetchedNumber int
	fetcher := PRFetchFunc(func(ctx context.Context, repo string, number int) (ExternalTicketInput, error) {
		fetchedRepo = repo
		fetchedNumber = number
		return ExternalTicketInput{
			Kind:  "pr",
			Title: "Add widget caching",
			Body:  "Improves cache hit rate",
			Ref: model.ExternalRef{
				Adapter: "github",
				Key:     fmt.Sprintf("%s#%d", repo, number),
				URL:     fmt.Sprintf("https://github.com/%s/pull/%d", repo, number),
				Kind:    "pr",
				State:   "open",
				HeadSHA: "deadbeef1234",
				CISHA:   "deadbeef1234",
			},
			Context: map[string]string{
				"author":    "alice",
				"ci_status": "success",
			},
			Provenance:  "github:" + repo,
			Trust:       model.TrustUntrusted,
			Sensitivity: model.SensitivityPublic,
			SourceRef:   fmt.Sprintf("%s#%d", repo, number),
			CreatedAt:   time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
		}, nil
	})

	tk, created, changed, err := h.TrackPRByURL(
		context.Background(),
		"https://github.com/mschulkind-oss/flapboard/pull/123",
		"code-review",
		model.PRDirectionReviewRequested,
		"matt",
		fetcher,
	)
	if err != nil {
		t.Fatalf("TrackPRByURL: %v", err)
	}
	if !created || !changed {
		t.Fatalf("created=%v changed=%v, want true, true", created, changed)
	}
	if fetchedRepo != "mschulkind-oss/flapboard" || fetchedNumber != 123 {
		t.Fatalf("fetched (%q, %d), want (mschulkind-oss/flapboard, 123)", fetchedRepo, fetchedNumber)
	}
	if tk.Project != "code-review" {
		t.Fatalf("Project = %q, want code-review", tk.Project)
	}
	if tk.ExternalRef == nil || tk.ExternalRef.Direction != model.PRDirectionReviewRequested {
		t.Fatalf("ExternalRef.Direction = %v, want %q", tk.ExternalRef, model.PRDirectionReviewRequested)
	}
	if tk.ExternalRef.HeadSHA != "deadbeef1234" {
		t.Fatalf("HeadSHA = %q, want deadbeef1234", tk.ExternalRef.HeadSHA)
	}

	// Rejects invalid URLs and invalid directions.
	if _, _, _, err := h.TrackPRByURL(context.Background(), "https://example.com/not-a-pr", "code-review", model.PRDirectionOutgoing, "matt", fetcher); err == nil {
		t.Fatal("expected error for invalid PR URL")
	}
	if _, _, _, err := h.TrackPRByURL(context.Background(), "https://github.com/o/r/pull/1", "code-review", "sideways", "matt", fetcher); err == nil {
		t.Fatal("expected error for invalid PR direction")
	}
}

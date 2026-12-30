package hub

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// TestTrackPRByURLRefusesProjectMove proves re-tracking an already tracked PR into a different project
// is refused, leaving the existing ticket in its original project.
func TestTrackPRByURLRefusesProjectMove(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "flapboard.db")}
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
	for _, slug := range []string{"code-review", "other"} {
		if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: slug, DisplayName: slug, Kinds: []string{"pr", "task"}}); err != nil {
			t.Fatal(err)
		}
	}
	fetcher := PRFetchFunc(func(_ context.Context, repo string, number int) (ExternalTicketInput, error) {
		return ExternalTicketInput{
			Kind: "pr", Title: "Widget", Ref: model.ExternalRef{Adapter: "github", Key: fmt.Sprintf("%s#%d", repo, number), Kind: "pr", State: "open", HeadSHA: "abc"},
			Context: map[string]string{"author": "alice"}, Provenance: "github:" + repo, Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic,
		}, nil
	})
	const url = "https://github.com/o/r/pull/7"
	first, _, _, err := h.TrackPRByURL(context.Background(), url, "code-review", model.PRDirectionReviewRequested, "matt", fetcher)
	if err != nil {
		t.Fatalf("first track: %v", err)
	}
	_, _, _, err = h.TrackPRByURL(context.Background(), url, "other", model.PRDirectionReviewRequested, "matt", fetcher)
	if !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("re-track into other project = %v, want ErrOutboxConflict", err)
	}
	got, _, err := h.GetTicket(first.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Project != "code-review" {
		t.Fatalf("ticket project = %q, want code-review", got.Project)
	}
}

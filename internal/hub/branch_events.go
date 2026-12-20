package hub

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// ErrInvalidBranchEvent refuses a branch change whose body or project cannot be recorded.
var ErrInvalidBranchEvent = errors.New("invalid branch event")

// BranchChangeInput describes one branch move in a repository. Revisions are full hashes; an
// all-zero old revision means the branch was created and an all-zero new revision means deleted.
type BranchChangeInput struct {
	Project     string
	Repository  string
	Branch      string
	OldRevision string
	NewRevision string
	Actor       string
}

const (
	maxBranchRepositoryBytes = 512
	zeroRevision40           = "0000000000000000000000000000000000000000"
	zeroRevision64           = "0000000000000000000000000000000000000000000000000000000000000000"
)

// RecordBranchChange validates a branch change and appends one branch.updated event to the events
// log. It writes no ticket and no Markdown (design: branch-change-watch-events §3). Callers must
// already have checked scope and policy; this method checks the body and adoption.
func (h *Hub) RecordBranchChange(in BranchChangeInput) (model.Event, error) {
	project := strings.ToLower(strings.TrimSpace(in.Project))
	if err := model.ValidateProjectSlug(project); err != nil {
		return model.Event{}, fmt.Errorf("%w: project: %w", ErrInvalidBranchEvent, err)
	}
	repo := strings.TrimSpace(in.Repository)
	if repo == "" || len(repo) > maxBranchRepositoryBytes {
		return model.Event{}, fmt.Errorf("%w: repository must be 1 to %d bytes", ErrInvalidBranchEvent, maxBranchRepositoryBytes)
	}
	branch := strings.TrimSpace(in.Branch)
	branch = strings.TrimPrefix(branch, "refs/heads/")
	if branch == "" {
		return model.Event{}, fmt.Errorf("%w: branch is required", ErrInvalidBranchEvent)
	}
	if strings.HasPrefix(branch, "refs/") {
		return model.Event{}, fmt.Errorf("%w: branch must name a branch, not %q (tags are not supported)", ErrInvalidBranchEvent, branch)
	}
	oldRev := strings.ToLower(strings.TrimSpace(in.OldRevision))
	newRev := strings.ToLower(strings.TrimSpace(in.NewRevision))
	if err := checkRevision("old_revision", oldRev); err != nil {
		return model.Event{}, err
	}
	if err := checkRevision("new_revision", newRev); err != nil {
		return model.Event{}, err
	}
	if len(oldRev) != len(newRev) {
		return model.Event{}, fmt.Errorf("%w: old_revision and new_revision must have the same length", ErrInvalidBranchEvent)
	}
	if isZeroRevision(oldRev) && isZeroRevision(newRev) {
		return model.Event{}, fmt.Errorf("%w: old_revision and new_revision cannot both be zero", ErrInvalidBranchEvent)
	}
	if oldRev == newRev {
		return model.Event{}, fmt.Errorf("%w: old_revision and new_revision are equal", ErrInvalidBranchEvent)
	}
	if project == model.InboxProject {
		return model.Event{}, fmt.Errorf("%w: %q is the holding queue and owns no repository", ErrInvalidBranchEvent, model.InboxProject)
	}
	if _, err := h.store.GetProject(project); err != nil {
		return model.Event{}, err
	}
	return h.index.AppendEvent(model.Event{
		Type:    index.BranchUpdatedEventType,
		Project: project,
		Actor:   in.Actor,
		Payload: map[string]any{
			"repository":   repo,
			"branch":       branch,
			"old_revision": oldRev,
			"new_revision": newRev,
		},
	})
}

func checkRevision(field, rev string) error {
	if len(rev) != 40 && len(rev) != 64 {
		return fmt.Errorf("%w: %s must be 40 or 64 hex characters", ErrInvalidBranchEvent, field)
	}
	for _, c := range rev {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return fmt.Errorf("%w: %s must be lowercase hex", ErrInvalidBranchEvent, field)
		}
	}
	return nil
}

func isZeroRevision(rev string) bool {
	return rev == zeroRevision40 || rev == zeroRevision64
}

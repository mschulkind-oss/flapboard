package hub

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// Architecture and invariants: docs/reference/github-pr-lifecycle.md

// PRFetcher fetches a single GitHub pull request by owner/repo and number.
type PRFetcher interface {
	FetchPR(ctx context.Context, repo string, number int) (ExternalTicketInput, error)
}

// PRFetchFunc adapts a function to PRFetcher.
type PRFetchFunc func(ctx context.Context, repo string, number int) (ExternalTicketInput, error)

// FetchPR implements PRFetcher.
func (f PRFetchFunc) FetchPR(ctx context.Context, repo string, number int) (ExternalTicketInput, error) {
	return f(ctx, repo, number)
}

// ParseGitHubPRURL parses a GitHub pull request URL (for example
// https://github.com/owner/repo/pull/123) into an "owner/repo" slug and PR number.
func ParseGitHubPRURL(rawURL string) (string, int, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", 0, fmt.Errorf("PR URL is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", 0, fmt.Errorf("invalid PR URL %q: %w", rawURL, err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return "", 0, fmt.Errorf("invalid PR URL %q: scheme must be http or https", rawURL)
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", 0, fmt.Errorf("invalid PR URL %q: missing host", rawURL)
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) < 4 || segs[2] != "pull" || segs[0] == "" || segs[1] == "" {
		return "", 0, fmt.Errorf("invalid PR URL %q: expected /<owner>/<repo>/pull/<number>", rawURL)
	}
	num, err := strconv.Atoi(segs[3])
	if err != nil || num <= 0 {
		return "", 0, fmt.Errorf("invalid PR URL %q: invalid pull request number %q", rawURL, segs[3])
	}
	return segs[0] + "/" + segs[1], num, nil
}

// TrackPRByURL parses prURL, fetches the PR via fetcher, and upserts it into project
// with the requested PR direction (incoming | outgoing | review_requested).
func (h *Hub) TrackPRByURL(ctx context.Context, prURL, project, direction, actor string, fetcher PRFetcher) (model.Ticket, bool, bool, error) {
	if fetcher == nil {
		return model.Ticket{}, false, false, fmt.Errorf("PR fetcher is not configured")
	}
	dir := strings.TrimSpace(direction)
	switch dir {
	case "", model.PRDirectionIncoming, model.PRDirectionOutgoing, model.PRDirectionReviewRequested:
	default:
		return model.Ticket{}, false, false, fmt.Errorf("invalid PR direction %q (want incoming, outgoing, or review_requested)", direction)
	}
	repo, number, err := ParseGitHubPRURL(prURL)
	if err != nil {
		return model.Ticket{}, false, false, err
	}
	targetProject := strings.TrimSpace(project)
	if targetProject == "" {
		targetProject = model.InboxProject
	}
	in, err := fetcher.FetchPR(ctx, repo, number)
	if err != nil {
		return model.Ticket{}, false, false, fmt.Errorf("fetch %s#%d: %w", repo, number, err)
	}
	// An existing ticket for this PR must already live in the target project; re-tracking
	// it under another project would silently move or fork it.
	if existing, err := h.index.FindTicketByExternalRef(in.Ref.Adapter, in.Ref.Key); err == nil {
		if existing.Project != targetProject {
			return model.Ticket{}, false, false, fmt.Errorf("%w: %s is tracked in project %q, not %q", ErrOutboxConflict, prURL, existing.Project, targetProject)
		}
	} else if !errors.Is(err, store.ErrNotFound) {
		return model.Ticket{}, false, false, err
	}
	in.Project = targetProject
	if dir != "" {
		in.Ref.Direction = dir
	}
	if trimmedActor := strings.TrimSpace(actor); trimmedActor != "" {
		in.Actor = trimmedActor
	}
	if in.Kind == "" {
		in.Kind = "pr"
	}
	return h.UpsertExternalTicket(in)
}

package hub

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// ErrInvalidReleaseEvent refuses a version marker whose body or project cannot be recorded.
var ErrInvalidReleaseEvent = errors.New("invalid release event")

const (
	// VersionSourcePost marks a marker posted by a caller through POST /v1/release-events.
	VersionSourcePost = "post"
	// VersionSourceGitHub marks a marker the hub observed on a GitHub poll.
	VersionSourceGitHub = "github"

	maxVersionTagBytes  = 255
	maxVersionNameBytes = 512
	maxVersionURLBytes  = 2048
)

// VersionMarkerInput describes one tag or published release. The Has* flags record whether the
// caller supplied a key at all, so an explicit empty or null value on a type that does not take the
// key is refused rather than ignored (design: release-and-tag-watch-events §3.1 step 4).
type VersionMarkerInput struct {
	Type          string
	Project       string
	Repository    string
	Tag           string
	Revision      string
	Name          string
	URL           string
	Prerelease    bool
	HasName       bool
	HasURL        bool
	HasPrerelease bool
	Source        string
	Actor         string
}

// RecordVersionMarker validates a tag or release marker and appends one event to the events log. It
// writes no ticket and no Markdown. Both the POST route and the GitHub poll call it, so both paths
// pass the same checks. Callers must already have checked scope and policy.
func (h *Hub) RecordVersionMarker(in VersionMarkerInput) (model.Event, error) {
	project := strings.ToLower(strings.TrimSpace(in.Project))
	if err := model.ValidateProjectSlug(project); err != nil {
		return model.Event{}, fmt.Errorf("%w: project: %w", ErrInvalidReleaseEvent, err)
	}
	if in.Source != VersionSourcePost && in.Source != VersionSourceGitHub {
		return model.Event{}, fmt.Errorf("%w: source must be %q or %q", ErrInvalidReleaseEvent, VersionSourcePost, VersionSourceGitHub)
	}
	repo := strings.TrimSpace(in.Repository)
	if repo == "" || len(repo) > maxBranchRepositoryBytes {
		return model.Event{}, fmt.Errorf("%w: repository must be 1 to %d bytes", ErrInvalidReleaseEvent, maxBranchRepositoryBytes)
	}
	tag := strings.TrimSpace(in.Tag)
	tag = strings.TrimPrefix(tag, "refs/tags/")
	if tag == "" {
		return model.Event{}, fmt.Errorf("%w: tag is required", ErrInvalidReleaseEvent)
	}
	if strings.HasPrefix(tag, "refs/") {
		return model.Event{}, fmt.Errorf("%w: tag must name a tag, not %q", ErrInvalidReleaseEvent, tag)
	}
	if len(tag) > maxVersionTagBytes {
		return model.Event{}, fmt.Errorf("%w: tag must be at most %d bytes", ErrInvalidReleaseEvent, maxVersionTagBytes)
	}
	for _, r := range tag {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return model.Event{}, fmt.Errorf("%w: tag must not contain whitespace or control characters", ErrInvalidReleaseEvent)
		}
	}
	rev := strings.ToLower(strings.TrimSpace(in.Revision))

	payload := map[string]any{"repository": repo, "tag": tag, "source": in.Source}
	switch in.Type {
	case index.TagCreatedEventType:
		if in.HasName || in.Name != "" {
			return model.Event{}, fmt.Errorf("%w: name is only valid for %s", ErrInvalidReleaseEvent, index.ReleasePublishedEventType)
		}
		if in.HasURL || in.URL != "" {
			return model.Event{}, fmt.Errorf("%w: url is only valid for %s", ErrInvalidReleaseEvent, index.ReleasePublishedEventType)
		}
		if in.HasPrerelease || in.Prerelease {
			return model.Event{}, fmt.Errorf("%w: prerelease is only valid for %s", ErrInvalidReleaseEvent, index.ReleasePublishedEventType)
		}
		if rev == "" {
			return model.Event{}, fmt.Errorf("%w: revision is required for %s", ErrInvalidReleaseEvent, index.TagCreatedEventType)
		}
		if err := checkVersionRevision(rev); err != nil {
			return model.Event{}, err
		}
		payload["revision"] = rev
	case index.ReleasePublishedEventType:
		if rev != "" {
			if err := checkVersionRevision(rev); err != nil {
				return model.Event{}, err
			}
			payload["revision"] = rev
		}
		if name := strings.TrimSpace(in.Name); name != "" {
			if len(name) > maxVersionNameBytes {
				return model.Event{}, fmt.Errorf("%w: name must be at most %d bytes", ErrInvalidReleaseEvent, maxVersionNameBytes)
			}
			payload["name"] = name
		}
		if u := strings.TrimSpace(in.URL); u != "" {
			if err := checkVersionURL(u); err != nil {
				return model.Event{}, err
			}
			payload["url"] = u
		}
		payload["prerelease"] = in.Prerelease
	default:
		return model.Event{}, fmt.Errorf("%w: type must be %q or %q", ErrInvalidReleaseEvent, index.TagCreatedEventType, index.ReleasePublishedEventType)
	}

	if project == model.InboxProject {
		return model.Event{}, fmt.Errorf("%w: %q is the holding queue and owns no repository", ErrInvalidReleaseEvent, model.InboxProject)
	}
	if _, err := h.store.GetProject(project); err != nil {
		return model.Event{}, err
	}
	return h.index.AppendEvent(model.Event{
		Type:    in.Type,
		Project: project,
		Actor:   in.Actor,
		Payload: payload,
	})
}

func checkVersionRevision(rev string) error {
	if len(rev) != 40 && len(rev) != 64 {
		return fmt.Errorf("%w: revision must be 40 or 64 hex characters", ErrInvalidReleaseEvent)
	}
	for _, c := range rev {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return fmt.Errorf("%w: revision must be lowercase hex", ErrInvalidReleaseEvent)
		}
	}
	if isZeroRevision(rev) {
		return fmt.Errorf("%w: revision cannot be all zeros", ErrInvalidReleaseEvent)
	}
	return nil
}

func checkVersionURL(raw string) error {
	if len(raw) > maxVersionURLBytes {
		return fmt.Errorf("%w: url must be at most %d bytes", ErrInvalidReleaseEvent, maxVersionURLBytes)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("%w: url must be an http or https URL with a host", ErrInvalidReleaseEvent)
	}
	return nil
}

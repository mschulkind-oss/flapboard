package github

import (
	"context"
	"fmt"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// Version markers (release-and-tag-watch-events §4.2). When sync.github.releases is on, each
// project poll lists every releases page and every tags page, compares them with grow-only seen
// sets, and records tag.created and release.published events for markers not seen before.

const (
	versionPageSize = 100
	// maxVersionPages bounds the page walk so a misbehaving listing cannot loop forever.
	maxVersionPages = 1000
)

// ghRelease is the subset of a GitHub release the marker pass reads.
type ghRelease struct {
	ID         int64  `json:"id"`
	TagName    string `json:"tag_name"`
	Name       string `json:"name"`
	HTMLURL    string `json:"html_url"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

// ghTag is the subset of a GitHub tag the marker pass reads.
type ghTag struct {
	Name   string `json:"name"`
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
}

// clearVersionBaseline forgets the version baseline so the next complete listing re-baselines.
// The caller holds st.mu.
func (st *projectState) clearVersionBaseline() {
	st.versionBaselineRepo = ""
	st.versionBaselineReady = false
	st.seenTagNames = nil
	st.seenReleaseIDs = nil
}

// resetVersionBaselineIfOff clears a project's version baseline whenever it observes that releases
// or GitHub sync are off, so turning either back on starts from a fresh baseline.
func (s *Syncer) resetVersionBaselineIfOff(p model.Project) {
	if p.GitHubSyncEnabled() && p.Sync.GitHub.Releases {
		return
	}
	st := s.state(p.Slug)
	st.mu.Lock()
	defer st.mu.Unlock()
	st.clearVersionBaseline()
}

// listAllPages fetches every page of base through getJSONCondStatus. A page with fewer than
// versionPageSize entries ends the walk. Each page is cached per path, so a 304 reuses its body.
func listAllPages[T any](ctx context.Context, s *Syncer, st *projectState, base string) ([]T, error) {
	var all []T
	for page := 1; page <= maxVersionPages; page++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var batch []T
		path := fmt.Sprintf("%s?per_page=%d&page=%d", base, versionPageSize, page)
		if _, err := s.getJSONCondStatus(ctx, st, path, &batch); err != nil {
			return nil, err
		}
		all = append(all, batch...)
		if len(batch) < versionPageSize {
			return all, nil
		}
	}
	return nil, fmt.Errorf("GET %s: more than %d pages", base, maxVersionPages)
}

// versionMarkerRelease reports whether a listed release is a published marker: drafts and
// releases without a tag are not.
func versionMarkerRelease(r ghRelease) bool {
	return !r.Draft && strings.TrimSpace(r.TagName) != "" && r.ID != 0
}

// syncVersionMarkers polls the repository's releases and tags and records events for unseen
// markers. It reports a change only when it wrote at least one event. A listing that fails part
// way leaves the baseline and seen sets unchanged, so the next poll retries the whole listing.
func (s *Syncer) syncVersionMarkers(ctx context.Context, p model.Project, repo string, st *projectState) (bool, error) {
	if s.Hub == nil {
		return false, nil
	}
	key := strings.ToLower(repo)
	rels, err := listAllPages[ghRelease](ctx, s, st, "repos/"+repo+"/releases")
	if err != nil {
		return false, err
	}
	tags, err := listAllPages[ghTag](ctx, s, st, "repos/"+repo+"/tags")
	if err != nil {
		return false, err
	}

	if !st.versionBaselineReady || st.versionBaselineRepo != key {
		// Silent baseline: record what exists now and announce nothing.
		st.seenTagNames = map[string]bool{}
		st.seenReleaseIDs = map[int64]bool{}
		for _, t := range tags {
			if name := strings.TrimSpace(t.Name); name != "" {
				st.seenTagNames[name] = true
			}
		}
		for _, r := range rels {
			if versionMarkerRelease(r) {
				st.seenReleaseIDs[r.ID] = true
			}
		}
		st.versionBaselineRepo = key
		st.versionBaselineReady = true
		s.logf("baseline %s: %d tags, %d releases; versions created while not polling are not announced",
			repo, len(st.seenTagNames), len(st.seenReleaseIDs))
		return false, nil
	}

	changed := false
	// Tags in listing order. Duplicates within one pass are dropped by the seen set.
	for _, t := range tags {
		name := strings.TrimSpace(t.Name)
		if name == "" || st.seenTagNames[name] {
			continue
		}
		if _, err := s.Hub.RecordVersionMarker(hub.VersionMarkerInput{
			Type: index.TagCreatedEventType, Project: p.Slug, Repository: repo,
			Tag: name, Revision: t.Commit.SHA, Source: hub.VersionSourceGitHub, Actor: s.actor(),
		}); err != nil {
			return changed, err
		}
		st.seenTagNames[name] = true
		changed = true
	}
	// Releases oldest to newest: GitHub lists newest first.
	for i := len(rels) - 1; i >= 0; i-- {
		r := rels[i]
		if !versionMarkerRelease(r) || st.seenReleaseIDs[r.ID] {
			continue
		}
		if _, err := s.Hub.RecordVersionMarker(hub.VersionMarkerInput{
			Type: index.ReleasePublishedEventType, Project: p.Slug, Repository: repo,
			Tag: r.TagName, Name: strings.TrimSpace(r.Name), URL: strings.TrimSpace(r.HTMLURL),
			Prerelease: r.Prerelease, Source: hub.VersionSourceGitHub, Actor: s.actor(),
		}); err != nil {
			return changed, err
		}
		st.seenReleaseIDs[r.ID] = true
		changed = true
	}
	return changed, nil
}

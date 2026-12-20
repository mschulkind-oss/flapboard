package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// verRepo is one repository's releases and tags, listed newest first as GitHub does. failPages
// names "releases:<page>" or "tags:<page>" listings that answer with a transport error.
type verRepo struct {
	rels      []ghRelease
	tags      []ghTag
	failPages map[string]bool
}

// verRunner answers the releases and tags listings from verRepo values keyed by "owner/repo" and
// delegates every other gh call to fallback. It answers 304 when If-None-Match matches the body.
type verRunner struct {
	mu       sync.Mutex
	repos    map[string]*verRepo
	fallback Runner
	calls    []string
}

func (r *verRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	path := args[len(args)-1]
	r.mu.Lock()
	r.calls = append(r.calls, path)
	r.mu.Unlock()
	kind, repo, page, isVersion := parseVerPath(path)
	if !isVersion {
		if r.fallback == nil {
			return nil, fmt.Errorf("unexpected gh call %v", args)
		}
		return r.fallback.Run(ctx, args...)
	}
	r.mu.Lock()
	vr := r.repos[repo]
	r.mu.Unlock()
	if vr == nil {
		vr = &verRepo{}
	}
	if vr.failPages[kind+":"+strconv.Itoa(page)] {
		return nil, errors.New("exit status 1: gh: HTTP 500")
	}
	var body []byte
	if kind == "releases" {
		body = verPage(vr.rels, page)
	} else {
		body = verPage(vr.tags, page)
	}
	etag := verETag(body)
	if hasHeader(args, `If-None-Match: `+etag) {
		return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1: gh: HTTP 304")
	}
	return ok(etag, "", string(body)), nil
}

// parseVerPath reads "repos/<owner>/<repo>/<releases|tags>?per_page=100&page=N".
func parseVerPath(path string) (kind, repo string, page int, good bool) {
	if !strings.HasPrefix(path, "repos/") {
		return "", "", 0, false
	}
	q := strings.Index(path, "?")
	if q < 0 {
		return "", "", 0, false
	}
	head, query := path[:q], path[q+1:]
	for _, k := range []string{"/releases", "/tags"} {
		if strings.HasSuffix(head, k) {
			kind = strings.TrimPrefix(k, "/")
			repo = strings.TrimSuffix(strings.TrimPrefix(head, "repos/"), k)
			for _, kv := range strings.Split(query, "&") {
				if v, found := strings.CutPrefix(kv, "page="); found {
					page, _ = strconv.Atoi(v)
				}
			}
			return kind, repo, page, page > 0
		}
	}
	return "", "", 0, false
}

// verPage returns page n (1-based) of items, 100 entries per page.
func verPage[T any](items []T, n int) []byte {
	lo, hi := (n-1)*versionPageSize, n*versionPageSize
	if lo > len(items) {
		lo = len(items)
	}
	if hi > len(items) {
		hi = len(items)
	}
	b, _ := json.Marshal(items[lo:hi])
	return b
}

func verETag(body []byte) string {
	h := fnv.New64a()
	_, _ = h.Write(body)
	return fmt.Sprintf(`"%x"`, h.Sum64())
}

func verRel(id int64, tag string) ghRelease {
	return ghRelease{ID: id, TagName: tag, Name: "Release " + tag, HTMLURL: "https://github.com/o/r/releases/tag/" + tag}
}

func verTag(name string) ghTag {
	var t ghTag
	t.Name = name
	t.Commit.SHA = strings.Repeat("a", 40)
	return t
}

// versionHub builds a project "proj" whose GitHub sync is gh, with the verRunner wired in.
func versionHub(t *testing.T, gh model.GitHubSyncConfig) (*hub.Hub, model.Project, *verRunner, *Syncer) {
	t.Helper()
	h, p := newHub(t, gh, "")
	vr := &verRunner{repos: map[string]*verRepo{}, fallback: fullRunner()}
	return h, p, vr, &Syncer{Hub: h, Runner: vr}
}

func versionEvents(t *testing.T, h *hub.Hub) []model.Event {
	t.Helper()
	evs, err := h.Index().EventsSince(0, index.EventFilter{Types: []string{index.TagCreatedEventType, index.ReleasePublishedEventType}})
	if err != nil {
		t.Fatalf("EventsSince: %v", err)
	}
	return evs
}

func syncOK(t *testing.T, s *Syncer, p model.Project) {
	t.Helper()
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatalf("SyncProject: %v", err)
	}
}

func TestVersionBaselineIsSilentThenAnnouncesNewTagOnLaterPage(t *testing.T) {
	gh := model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Releases: true}
	h, p, vr, s := versionHub(t, gh)
	var tags []ghTag
	for i := 0; i < 250; i++ {
		tags = append(tags, verTag(fmt.Sprintf("t%d", i)))
	}
	vr.repos["o/r"] = &verRepo{tags: tags}
	syncOK(t, s, p)
	if n := len(versionEvents(t, h)); n != 0 {
		t.Fatalf("baseline wrote %d events, want 0", n)
	}
	added := verTag("v-new")
	vr.repos["o/r"].tags = append(append([]ghTag{}, tags[:150]...), append([]ghTag{added}, tags[150:]...)...)
	syncOK(t, s, p)
	evs := versionEvents(t, h)
	if len(evs) != 1 || evs[0].Type != index.TagCreatedEventType {
		t.Fatalf("events = %+v, want one tag.created", evs)
	}
	if evs[0].Payload["tag"] != "v-new" || evs[0].Payload["repository"] != "o/r" || evs[0].Payload["revision"] != strings.Repeat("a", 40) {
		t.Fatalf("tag payload = %+v", evs[0].Payload)
	}
	syncOK(t, s, p)
	if n := len(versionEvents(t, h)); n != 1 {
		t.Fatalf("unchanged listing re-announced: %d events", n)
	}
}

func TestVersionReleasesOldestFirstWithoutRevision(t *testing.T) {
	gh := model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Releases: true}
	h, p, vr, s := versionHub(t, gh)
	vr.repos["o/r"] = &verRepo{rels: []ghRelease{verRel(1, "v1")}}
	syncOK(t, s, p)
	vr.repos["o/r"].rels = []ghRelease{verRel(3, "v3"), verRel(2, "v2"), verRel(1, "v1")}
	syncOK(t, s, p)
	evs := versionEvents(t, h)
	if len(evs) != 2 || evs[0].Payload["tag"] != "v2" || evs[1].Payload["tag"] != "v3" {
		t.Fatalf("events = %+v, want v2 then v3", evs)
	}
	for _, ev := range evs {
		if ev.Type != index.ReleasePublishedEventType {
			t.Fatalf("type = %s", ev.Type)
		}
		if _, has := ev.Payload["revision"]; has {
			t.Fatalf("release carried revision: %+v", ev.Payload)
		}
	}
}

func TestVersionZeroBaselineAnnouncesFirstMarkerAndSkipsDrafts(t *testing.T) {
	gh := model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Releases: true}
	h, p, vr, s := versionHub(t, gh)
	syncOK(t, s, p) // empty repository: baseline completes with nothing
	vr.repos["o/r"] = &verRepo{rels: []ghRelease{{ID: 9, TagName: "v9", Draft: true}}}
	syncOK(t, s, p)
	if n := len(versionEvents(t, h)); n != 0 {
		t.Fatalf("draft announced: %d events", n)
	}
	vr.repos["o/r"].rels[0].Draft = false
	syncOK(t, s, p)
	syncOK(t, s, p)
	evs := versionEvents(t, h)
	if len(evs) != 1 || evs[0].Payload["tag"] != "v9" {
		t.Fatalf("events = %+v, want one v9 release", evs)
	}
}

func TestVersionDeletionShiftNeverReannounces(t *testing.T) {
	gh := model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Releases: true}
	h, p, vr, s := versionHub(t, gh)
	var rels []ghRelease
	for i := 105; i >= 1; i-- {
		rels = append(rels, verRel(int64(i), fmt.Sprintf("v%d", i)))
	}
	vr.repos["o/r"] = &verRepo{rels: rels}
	syncOK(t, s, p)
	// Delete the newest release, shifting an already-seen entry from page 2 onto page 1.
	vr.repos["o/r"].rels = rels[1:]
	syncOK(t, s, p)
	if n := len(versionEvents(t, h)); n != 0 {
		t.Fatalf("deletion shift produced %d events, want 0", n)
	}
}

func TestVersionPageErrorKeepsBaselineAndRetriesOnce(t *testing.T) {
	gh := model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Releases: true}
	h, p, vr, s := versionHub(t, gh)
	var rels []ghRelease
	for i := 100; i >= 1; i-- {
		rels = append(rels, verRel(int64(i), fmt.Sprintf("v%d", i)))
	}
	vr.repos["o/r"] = &verRepo{rels: rels}
	syncOK(t, s, p)
	// A new release lands on page 2 while page 2 fails; page 1 answers 304 on the retry.
	vr.repos["o/r"].rels = append(append([]ghRelease{}, rels...), verRel(101, "vnew"))
	vr.repos["o/r"].failPages = map[string]bool{"releases:2": true}
	if err := s.SyncProject(context.Background(), p); err == nil {
		t.Fatal("page 2 failure must surface as a sync error")
	}
	if n := len(versionEvents(t, h)); n != 0 {
		t.Fatalf("partial listing wrote %d events", n)
	}
	vr.repos["o/r"].failPages = nil
	syncOK(t, s, p)
	syncOK(t, s, p)
	evs := versionEvents(t, h)
	if len(evs) != 1 || evs[0].Payload["tag"] != "vnew" {
		t.Fatalf("events = %+v, want exactly one vnew", evs)
	}
}

func TestVersionRepoChangeRebaselinesSilently(t *testing.T) {
	gh := model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Releases: true}
	h, p, vr, s := versionHub(t, gh)
	vr.repos["o/r"] = &verRepo{rels: []ghRelease{verRel(1, "v1")}, tags: []ghTag{verTag("shared")}}
	vr.repos["x/y"] = &verRepo{rels: []ghRelease{verRel(50, "x1")}, tags: []ghTag{verTag("shared")}}
	syncOK(t, s, p)
	p.Sync.GitHub.Repo = "x/y"
	syncOK(t, s, p)
	if n := len(versionEvents(t, h)); n != 0 {
		t.Fatalf("repo switch announced %d pre-existing markers", n)
	}
	vr.repos["x/y"].tags = append(vr.repos["x/y"].tags, verTag("fresh"))
	syncOK(t, s, p)
	evs := versionEvents(t, h)
	if len(evs) != 1 || evs[0].Payload["tag"] != "fresh" || evs[0].Payload["repository"] != "x/y" {
		t.Fatalf("events = %+v, want one fresh tag on x/y", evs)
	}
}

func TestVersionDisableClearsBaselineAndReenableIsSilent(t *testing.T) {
	gh := model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, Releases: true}
	h, p, vr, s := versionHub(t, gh)
	vr.repos["o/r"] = &verRepo{rels: []ghRelease{verRel(1, "v1")}}
	syncOK(t, s, p)
	p.Sync.GitHub.Releases = false
	syncOK(t, s, p)
	st := s.state(p.Slug)
	if st.versionBaselineReady || st.seenReleaseIDs != nil {
		t.Fatal("disabling releases must clear the version baseline")
	}
	vr.repos["o/r"].rels = append(vr.repos["o/r"].rels, verRel(2, "v2"))
	p.Sync.GitHub.Releases = true
	syncOK(t, s, p)
	if n := len(versionEvents(t, h)); n != 0 {
		t.Fatalf("re-enable announced %d events, want silent baseline", n)
	}
}

func TestReleasesOnlyProjectMakesNoIssueOrCommentRequests(t *testing.T) {
	gh := model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Releases: true}
	h, p, vr, s := versionHub(t, gh)
	vr.repos["o/r"] = &verRepo{rels: []ghRelease{verRel(1, "v1")}}
	syncOK(t, s, p)
	vr.calls = nil
	vr.repos["o/r"].rels = append(vr.repos["o/r"].rels, verRel(2, "v2"))
	syncOK(t, s, p)
	if len(vr.calls) == 0 {
		t.Fatal("no version listing requested")
	}
	for _, c := range vr.calls {
		if !strings.Contains(c, "/releases?") && !strings.Contains(c, "/tags?") {
			t.Fatalf("releases-only project requested %q", c)
		}
	}
	if n := len(versionEvents(t, h)); n != 1 {
		t.Fatalf("events = %d, want 1", n)
	}
}

func TestValidateAcceptsReleasesOnly(t *testing.T) {
	if _, err := validate(model.Project{Slug: "p", Sync: &model.ProjectSyncConfig{GitHub: &model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Releases: true}}}); err != nil {
		t.Fatalf("releases-only config rejected: %v", err)
	}
	if _, err := validate(model.Project{Slug: "p", Sync: &model.ProjectSyncConfig{GitHub: &model.GitHubSyncConfig{Enabled: true, Repo: "o/r"}}}); err == nil {
		t.Fatal("all-disabled config accepted")
	}
}

func TestIssuesAndReleasesIdleCycleIncrementsQuietOnce(t *testing.T) {
	gh := model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, Releases: true}
	_, p, vr, s := versionHub(t, gh)
	vr.repos["o/r"] = &verRepo{rels: []ghRelease{verRel(1, "v1")}}
	syncOK(t, s, p) // baseline and first listing
	syncOK(t, s, p)
	st := s.state(p.Slug)
	st.mu.Lock()
	before := st.quiet
	st.mu.Unlock()
	syncOK(t, s, p)
	st.mu.Lock()
	after := st.quiet
	st.mu.Unlock()
	if after != before+1 {
		t.Fatalf("quiet %d -> %d, want exactly +1 for one idle cycle", before, after)
	}
}

func TestAdaptiveIntervalPreservesLongPollInterval(t *testing.T) {
	if got := adaptiveInterval(10*time.Minute, 3); got != 10*time.Minute {
		t.Fatalf("adaptiveInterval(10m) = %s, want 10m", got)
	}
	if got := adaptiveInterval(60*time.Second, 4); got != 5*time.Minute {
		t.Fatalf("adaptiveInterval(60s, 4) = %s, want 5m cap", got)
	}
}

// A releases-only project must not mark its repo as covered, so github_sync.orgs keeps polling
// the repo's issues and pulls.
func TestReleasesOnlyProjectDoesNotSuppressOrgIssuePolling(t *testing.T) {
	h, st := newOrgTestHub(t, []config.GitHubOrgConfig{{Org: "mschulkind-oss"}})
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "covered", DisplayName: "Covered", Repo: "mschulkind-oss/covered"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateProject("covered", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{GitHub: &model.GitHubSyncConfig{Enabled: true, Releases: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"orgs/mschulkind-oss/repos?per_page=100&type=all&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"o1"`, "", `[{"full_name":"mschulkind-oss/covered","archived":false}]`), nil
		},
	}}
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC) }}
	s.runDue(context.Background(), map[string]string{})
	if got := len(r.callsTo("repos/mschulkind-oss/covered/issues")); got != 1 {
		t.Fatalf("org issue calls for releases-only covered repo = %d, want 1", got)
	}
}

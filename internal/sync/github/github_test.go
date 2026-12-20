package github

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// fakeRunner answers `gh api` calls from a map keyed by endpoint path (first page) and
// records every call's args.
type fakeRunner struct {
	mu    sync.Mutex
	calls [][]string
	resp  map[string]func(args []string) ([]byte, error)
}

func (f *fakeRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	f.calls = append(f.calls, args)
	f.mu.Unlock()
	path := args[len(args)-1]
	best := ""
	for prefix := range f.resp {
		if strings.HasPrefix(path, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	if best != "" {
		return f.resp[best](args)
	}
	return nil, fmt.Errorf("unexpected gh call %v", args)
}

func (f *fakeRunner) callsTo(prefix string) [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [][]string
	for _, c := range f.calls {
		if strings.HasPrefix(c[len(c)-1], prefix) {
			out = append(out, c)
		}
	}
	return out
}

func ok(etag, link, body string) []byte {
	h := "HTTP/2.0 200 OK\r\nEtag: " + etag + "\r\n"
	if link != "" {
		h += "Link: " + link + "\r\n"
	}
	return []byte(h + "\r\n" + body)
}

func hasHeader(args []string, want string) bool {
	for i, a := range args {
		if a == "-H" && i+1 < len(args) && args[i+1] == want {
			return true
		}
	}
	return false
}

func newHub(t *testing.T, gh model.GitHubSyncConfig, repo string) (*hub.Hub, model.Project) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "db")}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "proj", DisplayName: "proj", Repo: repo}); err != nil {
		t.Fatal(err)
	}
	p, err := st.UpdateProject("proj", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{GitHub: &gh}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return h, p
}

const issuesJSON = `[
 {"number":1,"title":"Crash","body":"boom","state":"open","html_url":"https://github.com/o/r/issues/1","user":{"login":"alice"},"labels":[{"name":"bug"}],"created_at":"2026-01-01T00:00:00Z"},
 {"number":2,"title":"Old","body":"","state":"closed","html_url":"https://github.com/o/r/issues/2","user":{"login":"bob"},"labels":[],"created_at":"2026-01-01T00:00:00Z"},
 {"number":3,"title":"A PR via issues","state":"open","html_url":"https://github.com/o/r/pull/3","user":{"login":"c"},"pull_request":{"url":"x"},"created_at":"2026-01-01T00:00:00Z"}
]`

const pullsJSON = `[
 {"number":3,"title":"Add thing","body":"pr","state":"open","draft":true,"merged_at":null,"html_url":"https://github.com/o/r/pull/3","user":{"login":"c"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"feat","sha":"abc"},"base":{"ref":"main"}},
 {"number":4,"title":"Merged","state":"closed","merged_at":"2026-01-02T00:00:00Z","html_url":"https://github.com/o/r/pull/4","user":{"login":"d"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"h"},"base":{"ref":"main"}}
]`

const commentsJSON = `[
 {"id":101,"body":"me too","html_url":"https://github.com/o/r/issues/1#issuecomment-101","issue_url":"https://api.github.com/repos/o/r/issues/1","user":{"login":"carol"},"created_at":"2026-01-03T00:00:00Z"},
 {"id":102,"body":"nice PR","html_url":"https://github.com/o/r/pull/3#issuecomment-102","issue_url":"https://api.github.com/repos/o/r/issues/3","user":{"login":"erin"},"created_at":"2026-01-03T00:00:00Z"},
 {"id":103,"body":"orphan","html_url":"u","issue_url":"https://api.github.com/repos/o/r/issues/99","user":{"login":"z"},"created_at":"2026-01-03T00:00:00Z"}
]`

func fullRunner() *fakeRunner {
	return &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/issues/comments": func(a []string) ([]byte, error) {
			if hasHeader(a, `If-None-Match: "c1"`) {
				return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1: gh: HTTP 304")
			}
			return ok(`"c1"`, "", commentsJSON), nil
		},
		"repos/o/r/pulls/comments": func([]string) ([]byte, error) {
			return ok(`"pc1"`, "", `[]`), nil
		},
		"repos/o/r/issues?": func(a []string) ([]byte, error) {
			if hasHeader(a, `If-None-Match: "i1"`) {
				return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1")
			}
			return ok(`"i1"`, "", issuesJSON), nil
		},
		"repos/o/r/commits/abc/check-runs": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `{"check_runs":[{"status":"completed","conclusion":"success"},{"status":"completed","conclusion":"failure"}]}`), nil
		},
		"repos/o/r/commits/abc/status": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `{"state":"success","total_count":1}`), nil
		},
		"repos/o/r/pulls/3/reviews": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `[{"state":"CHANGES_REQUESTED","user":{"login":"r1"}},{"state":"APPROVED","user":{"login":"r2"}},{"state":"COMMENTED","user":{"login":"r3"}}]`), nil
		},
		"repos/o/r/pulls?": func(a []string) ([]byte, error) {
			if hasHeader(a, `If-None-Match: "p1"`) {
				return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1")
			}
			return ok(`"p1"`, "", pullsJSON), nil
		},
	}}
}

func TestSyncProjectImportsIssuesPRsAndComments(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, PullRequests: true}, "")
	r := fullRunner()
	s := &Syncer{Hub: h, Runner: r}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	get := func(key string) model.Ticket {
		t.Helper()
		tk, err := h.Index().FindTicketByExternalRef("github", key)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		return tk
	}
	i1, i2, p3, p4 := get("o/r#1"), get("o/r#2"), get("o/r#3"), get("o/r#4")
	if i1.Kind != "bug" || i1.Status != "open" || i1.ExternalRef.Kind != "issue" || i1.ExternalRef.State != "open" || i1.Context["author"] != "alice" {
		t.Fatalf("issue 1 = %+v", i1)
	}
	if i2.Kind != "discussion" || i2.Status != "closed" || i2.ExternalRef.State != "closed" {
		t.Fatalf("closed issue 2 = %+v", i2)
	}
	if p3.Kind != "pr" || p3.ExternalRef.Kind != "pr" || p3.ExternalRef.State != "open" || p3.Context["pr_head"] != "feat" || p3.Context["pr_base"] != "main" || p3.Context["pr_draft"] != "true" || p3.Context["ci_status"] != "failure" || p3.Context["review_decision"] != "changes_requested" {
		t.Fatalf("pr 3 = %+v", p3)
	}
	if p4.Kind != "pr" || p4.Status != "resolved" || p4.ExternalRef.State != "merged" {
		t.Fatalf("merged pr 4 = %+v", p4)
	}
	all, _ := h.ListTickets(index.ListFilter{Projects: []string{"proj"}})
	if len(all) != 4 {
		t.Fatalf("tickets = %d, want 4 (PR from issues endpoint must not duplicate)", len(all))
	}
	_, c1, _ := h.GetTicket(i1.ID, "")
	if len(c1) != 1 || c1[0].Author != "github:carol" || c1[0].Visibility != "public" || c1[0].ExternalState != "published" || c1[0].ExternalID != "101" {
		t.Fatalf("issue comments = %+v", c1)
	}
	_, c3, _ := h.GetTicket(p3.ID, "")
	if len(c3) != 1 || c3[0].ExternalID != "102" {
		t.Fatalf("pr comments = %+v", c3)
	}

	// Second cycle: conditional requests, 304s, no duplicates.
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"repos/o/r/issues?", "repos/o/r/pulls?"} {
		calls := r.callsTo(prefix)
		if len(calls) != 2 || hasHeader(calls[0], "If-None-Match: ") || !strings.Contains(strings.Join(calls[1], " "), "If-None-Match: \"") {
			t.Fatalf("%s calls = %v", prefix, calls)
		}
	}
	// Both listings answered 304, so nothing changed: the comment endpoints are not fetched
	// again (they cannot use ETags), and no comment is duplicated.
	if cc := r.callsTo("repos/o/r/issues/comments"); len(cc) != 1 {
		t.Fatalf("comment calls after an unchanged cycle = %v, want only the first", cc)
	}
	_, c1, _ = h.GetTicket(i1.ID, "")
	if len(c1) != 1 {
		t.Fatalf("duplicate comment after repoll: %d", len(c1))
	}
}

func TestSyncProjectRespectsIssuesPRsToggles(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true}, "")
	r := fullRunner()
	if err := (&Syncer{Hub: h, Runner: r}).SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if len(r.callsTo("repos/o/r/pulls")) != 0 {
		t.Fatal("pulls polled with pull_requests disabled")
	}
	all, _ := h.ListTickets(index.ListFilter{Projects: []string{"proj"}})
	if len(all) != 2 {
		t.Fatalf("tickets = %d, want 2 issues only", len(all))
	}
}

func TestRepoFallsBackToProjectRepo(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Issues: true}, "o/r")
	r := fullRunner()
	if err := (&Syncer{Hub: h, Runner: r}).SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if len(r.callsTo("repos/o/r/issues?")) != 1 {
		t.Fatalf("calls = %v", r.calls)
	}
}

func TestPaginationAndErrorKeepsETag(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true}, "")
	page2Fail := true
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/issues/comments": func([]string) ([]byte, error) { return ok(`"c"`, "", "[]"), nil },
		"repos/o/r/pulls/comments":  func([]string) ([]byte, error) { return ok(`"pc"`, "", "[]"), nil },
		"repos/o/r/issues?": func(a []string) ([]byte, error) {
			path := a[len(a)-1]
			if strings.Contains(path, "&page=2") {
				if page2Fail {
					return nil, errors.New("boom")
				}
				return ok(`"x"`, "", `[{"number":2,"title":"Two","state":"open","html_url":"u2","user":{"login":"b"},"created_at":"2026-01-01T00:00:00Z"}]`), nil
			}
			if hasHeader(a, `If-None-Match: "pg"`) {
				return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1")
			}
			return ok(`"pg"`, `<https://api.github.com/x?page=2>; rel="next", <https://api.github.com/x?page=2>; rel="last"`,
				`[{"number":1,"title":"One","state":"open","html_url":"u1","user":{"login":"a"},"created_at":"2026-01-01T00:00:00Z"}]`), nil
		},
	}}
	s := &Syncer{Hub: h, Runner: r}
	if err := s.SyncProject(context.Background(), p); err == nil {
		t.Fatal("expected page 2 error")
	}
	// ETag must not have advanced, so the retry re-reads page 1 unconditionally.
	page2Fail = false
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	calls := r.callsTo("repos/o/r/issues?")
	if hasHeader(calls[len(calls)-2], `If-None-Match: "pg"`) {
		t.Fatalf("etag advanced after failed cycle: %v", calls)
	}
	all, _ := h.ListTickets(index.ListFilter{Projects: []string{"proj"}})
	if len(all) != 2 {
		t.Fatalf("tickets = %d, want 2 across pages", len(all))
	}
}

func TestValidateSkipsMisconfiguredProjects(t *testing.T) {
	cases := []struct {
		name string
		cfg  model.GitHubSyncConfig
		repo string
	}{
		{"no repo", model.GitHubSyncConfig{Enabled: true, Issues: true}, ""},
		{"bad repo", model.GitHubSyncConfig{Enabled: true, Repo: "nope", Issues: true}, ""},
		{"bad interval", model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, PollInterval: "soon"}, ""},
		{"zero interval", model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, PollInterval: "0s"}, ""},
		{"nothing enabled", model.GitHubSyncConfig{Enabled: true, Repo: "o/r"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, p := newHub(t, tc.cfg, tc.repo)
			r := fullRunner()
			s := &Syncer{Hub: h, Runner: r}
			if err := s.SyncProject(context.Background(), p); err == nil {
				t.Fatal("expected validation error")
			}
			if len(r.calls) != 0 {
				t.Fatalf("gh called for misconfigured project: %v", r.calls)
			}
		})
	}
}

func TestRunPollsEnabledProjectsAndStopsOnCancel(t *testing.T) {
	h, _ := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, PollInterval: "1h"}, "")
	// A second, broken project must not block the first.
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "bad", DisplayName: "bad"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Store().UpdateProject("bad", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{GitHub: &model.GitHubSyncConfig{Enabled: true, Issues: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	r := fullRunner()
	s := &Syncer{Hub: h, Runner: r, Tick: 5 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := h.Index().FindTicketByExternalRef("github", "o/r#1"); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // several ticks; poll_interval=1h means no re-poll
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop on cancel")
	}
	if n := len(r.callsTo("repos/o/r/issues?")); n != 1 {
		t.Fatalf("issues polled %d times, want 1 (poll_interval honored)", n)
	}
}

func TestParseResponse(t *testing.T) {
	r, err := parseResponse(ok(`W/"abc"`, `<u>; rel="next"`, `[1]`))
	if err != nil || r.status != 200 || r.etag != `W/"abc"` || !r.hasNext || string(r.body) != "[1]" {
		t.Fatalf("parse = %+v err=%v", r, err)
	}
	if _, err := parseResponse([]byte("garbage")); err == nil {
		t.Fatal("expected error for missing status line")
	}
}

func issueItem(n int) string {
	return fmt.Sprintf(`{"number":%d,"title":"T%d","state":"open","html_url":"u%d","user":{"login":"a"},"created_at":"2026-01-01T00:00:00Z"}`, n, n, n)
}

// With more than 100 issues, a new item must still be imported: it moves to page 1 and changes
// that ETag, while an unchanged repo costs one 304 request.
func TestMultiPageETagDoesNotMissNewItems(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true}, "")
	etag := `"v1"`
	var page1, page2 []string
	for i := 150; i > 50; i-- { // 100 items on page 1
		page1 = append(page1, issueItem(i))
	}
	for i := 50; i > 0; i-- {
		page2 = append(page2, issueItem(i))
	}
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/issues/comments": func([]string) ([]byte, error) { return ok(`"c"`, "", "[]"), nil },
		"repos/o/r/pulls/comments":  func([]string) ([]byte, error) { return ok(`"pc"`, "", "[]"), nil },
		"repos/o/r/issues?": func(a []string) ([]byte, error) {
			path := a[len(a)-1]
			if !strings.Contains(path, "sort=updated&direction=desc") {
				t.Errorf("must list newest-updated first: %s", path)
			}
			if strings.Contains(path, "&page=2") {
				return ok(`"p2"`, "", "["+strings.Join(page2, ",")+"]"), nil
			}
			if hasHeader(a, "If-None-Match: "+etag) {
				return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1")
			}
			return ok(etag, `<https://api.github.com/x?page=2>; rel="next"`, "["+strings.Join(page1, ",")+"]"), nil
		},
	}}
	s := &Syncer{Hub: h, Runner: r}
	count := func() int {
		all, _ := h.ListTickets(index.ListFilter{Projects: []string{"proj"}, Limit: 1000})
		return len(all)
	}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if count() != 150 {
		t.Fatalf("tickets = %d, want 150", count())
	}
	before := len(r.callsTo("repos/o/r/issues?"))
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if got := len(r.callsTo("repos/o/r/issues?")) - before; got != 1 {
		t.Fatalf("unchanged repo made %d issue requests, want 1 (304)", got)
	}
	// A new issue appears at the top: page 1 ETag changes, so everything is re-walked.
	etag = `"v2"`
	page1 = append([]string{issueItem(151)}, page1[:99]...)
	page2 = append([]string{issueItem(52)}, page2...)
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if count() != 151 {
		t.Fatalf("tickets = %d, want 151 after new issue", count())
	}
}

// CI and review state change without touching the PR listing's ETag, so they must be
// re-checked on a 304 for the pulls page.
func TestCIStatusRefreshesWhenPullsListing304(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", PullRequests: true}, "")
	var mu sync.Mutex
	state, review := "pending", "[]"
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/issues/comments": func([]string) ([]byte, error) { return ok(`"c"`, "", "[]"), nil },
		"repos/o/r/pulls/comments":  func([]string) ([]byte, error) { return ok(`"pc"`, "", "[]"), nil },
		"repos/o/r/pulls?": func(a []string) ([]byte, error) {
			if hasHeader(a, `If-None-Match: "p1"`) {
				return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1")
			}
			return ok(`"p1"`, "", pullsJSON), nil
		},
		"repos/o/r/commits/abc/check-runs": func([]string) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			if state == "pending" {
				return ok(`"x"`, "", `{"check_runs":[{"status":"in_progress"}]}`), nil
			}
			return ok(`"x"`, "", `{"check_runs":[{"status":"completed","conclusion":"success"}]}`), nil
		},
		"repos/o/r/commits/abc/status": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `{"state":"pending","total_count":0}`), nil
		},
		"repos/o/r/pulls/3/reviews": func([]string) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			return ok(`"x"`, "", review), nil
		},
	}}
	clock := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return clock }}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	get := func() model.Ticket {
		tk, err := h.Index().FindTicketByExternalRef("github", "o/r#3")
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	if tk := get(); tk.Context["ci_status"] != "pending" || tk.Context["review_decision"] != "review_required" {
		t.Fatalf("first cycle context = %v", tk.Context)
	}
	mu.Lock()
	state, review = "done", `[{"state":"APPROVED","user":{"login":"r"}}]`
	mu.Unlock()
	clock = clock.Add(pendingRecheckEvery) // a pending PR is re-checked after the recheck interval
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if n := len(r.callsTo("repos/o/r/pulls?")); n != 2 {
		t.Fatalf("pulls calls = %d, want 2 (second a conditional 304)", n)
	}
	if tk := get(); tk.Context["ci_status"] != "success" || tk.Context["review_decision"] != "approved" {
		t.Fatalf("context after 304 cycle = %v", tk.Context)
	}
}

type recordRunner struct {
	calls [][]string
	out   []byte
	err   error
}

func (r *recordRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	r.calls = append(r.calls, append([]string(nil), args...))
	return r.out, r.err
}

func TestPublishCommentDispatchAndParsing(t *testing.T) {
	cases := []struct {
		name     string
		ref      model.ExternalRef
		body     string
		ghOut    string
		wantArgs []string
		wantID   string
		wantURL  string
	}{
		{
			name:     "issue",
			ref:      model.ExternalRef{Adapter: "github", Kind: "issue", Key: "owner/repo#42"},
			body:     "Looks like a bug.",
			ghOut:    "https://github.com/owner/repo/issues/42#issuecomment-987654321\n",
			wantArgs: []string{"issue", "comment", "42", "--repo", "owner/repo", "--body", "Looks like a bug."},
			wantID:   "987654321",
			wantURL:  "https://github.com/owner/repo/issues/42#issuecomment-987654321",
		},
		{
			name:     "empty kind defaults to issue",
			ref:      model.ExternalRef{Adapter: "github", Key: "owner/repo#7"},
			body:     "Hello",
			ghOut:    "https://github.com/owner/repo/issues/7#issuecomment-101\n",
			wantArgs: []string{"issue", "comment", "7", "--repo", "owner/repo", "--body", "Hello"},
			wantID:   "101",
			wantURL:  "https://github.com/owner/repo/issues/7#issuecomment-101",
		},
		{
			name:     "pr",
			ref:      model.ExternalRef{Adapter: "github", Kind: "pr", Key: "my-org/my.repo#19"},
			body:     "LGTM!",
			ghOut:    "Notice: something\nhttps://github.com/my-org/my.repo/pull/19#issuecomment-555000\n",
			wantArgs: []string{"pr", "comment", "19", "--repo", "my-org/my.repo", "--body", "LGTM!"},
			wantID:   "555000",
			wantURL:  "https://github.com/my-org/my.repo/pull/19#issuecomment-555000",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &recordRunner{out: []byte(tc.ghOut)}
			p := &Publisher{Runner: r}
			res, err := p.PublishComment(context.Background(), tc.ref, tc.body)
			if err != nil {
				t.Fatalf("PublishComment error: %v", err)
			}
			if len(r.calls) != 1 || !slices.Equal(r.calls[0], tc.wantArgs) {
				t.Fatalf("calls = %v, want [%v]", r.calls, tc.wantArgs)
			}
			if res.ExternalID != tc.wantID || res.ExternalURL != tc.wantURL {
				t.Fatalf("got %+v, want id=%q url=%q", res, tc.wantID, tc.wantURL)
			}
		})
	}
}

func TestPublishCommentSyncerDelegation(t *testing.T) {
	r := &recordRunner{out: []byte("https://github.com/o/r/pull/3#issuecomment-42\n")}
	s := &Syncer{Runner: r}
	res, err := s.PublishComment(context.Background(), model.ExternalRef{Adapter: "github", Kind: "pr", Key: "o/r#3"}, "hi")
	if err != nil {
		t.Fatalf("Syncer.PublishComment error: %v", err)
	}
	if res.ExternalID != "42" || res.ExternalURL != "https://github.com/o/r/pull/3#issuecomment-42" {
		t.Fatalf("got %+v", res)
	}
}

func TestPublishCommentValidationErrorsDoNotInvokeRunner(t *testing.T) {
	cases := []struct {
		name string
		ref  model.ExternalRef
		body string
	}{
		{name: "empty body", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#1"}, body: ""},
		{name: "whitespace body", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#1"}, body: "  \n\t "},
		{name: "empty key", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: ""}, body: "ok"},
		{name: "missing number", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r"}, body: "ok"},
		{name: "trailing hash", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#"}, body: "ok"},
		{name: "zero number", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#0"}, body: "ok"},
		{name: "negative number", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#-1"}, body: "ok"},
		{name: "plus sign number", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#+1"}, body: "ok"},
		{name: "leading zero number", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#01"}, body: "ok"},
		{name: "non-numeric", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#abc"}, body: "ok"},
		{name: "extra hash", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#1#2"}, body: "ok"},
		{name: "missing owner", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "repo#1"}, body: "ok"},
		{name: "nested slash", ref: model.ExternalRef{Adapter: "github", Kind: "issue", Key: "a/b/c#1"}, body: "ok"},
		{name: "wrong adapter", ref: model.ExternalRef{Adapter: "jira", Kind: "issue", Key: "o/r#1"}, body: "ok"},
		{name: "unsupported kind", ref: model.ExternalRef{Adapter: "github", Kind: "epic", Key: "o/r#1"}, body: "ok"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &recordRunner{out: []byte("https://github.com/o/r/issues/1#issuecomment-1\n")}
			p := &Publisher{Runner: r}
			if _, err := p.PublishComment(context.Background(), tc.ref, tc.body); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if len(r.calls) != 0 {
				t.Fatalf("runner invoked %d times on validation failure: %v", len(r.calls), r.calls)
			}
		})
	}

	if _, err := (&Publisher{}).PublishComment(context.Background(), model.ExternalRef{Key: "o/r#1"}, "ok"); err == nil {
		t.Fatal("expected error for nil Runner")
	}
}

func TestPublishCommentOutputParsingErrors(t *testing.T) {
	cases := []struct {
		name  string
		ghOut string
	}{
		{name: "empty output", ghOut: "  \n"},
		{name: "not a url", ghOut: "comment created\n"},
		{name: "missing fragment", ghOut: "https://github.com/o/r/issues/1\n"},
		{name: "wrong fragment", ghOut: "https://github.com/o/r/issues/1#discussion_r123\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &recordRunner{out: []byte(tc.ghOut)}
			p := &Publisher{Runner: r}
			if _, err := p.PublishComment(context.Background(), model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#1"}, "hi"); err == nil {
				t.Fatalf("expected parse error for %q", tc.ghOut)
			}
		})
	}
}

func TestPublishCommentErrorPropagatedWithoutRetry(t *testing.T) {
	ghErr := errors.New("gh issue comment 1 --repo o/r: exit status 1: HTTP 403 Forbidden")
	r := &recordRunner{err: ghErr}
	p := &Publisher{Runner: r}
	_, err := p.PublishComment(context.Background(), model.ExternalRef{Adapter: "github", Kind: "issue", Key: "o/r#1"}, "hi")
	if !errors.Is(err, ghErr) {
		t.Fatalf("got err = %v, want errors.Is(..., ghErr)", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls = %d, want 1 (must never automatically retry)", len(r.calls))
	}
}

type scriptRunner struct {
	calls [][]string
	fn    func(args []string) ([]byte, error)
}

func (r *scriptRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	r.calls = append(r.calls, append([]string(nil), args...))
	return r.fn(args)
}

func TestProbeStatus(t *testing.T) {
	t.Run("gh missing", func(t *testing.T) {
		r := &scriptRunner{fn: func(args []string) ([]byte, error) {
			return nil, errors.New("exec: \"gh\": executable file not found in $PATH")
		}}
		st := ProbeStatus(context.Background(), r, true, false)
		if st.GHInstalled || st.GHAuthenticated || st.Ready {
			t.Fatalf("unexpected status = %+v", st)
		}
		if st.InstallHint == "" {
			t.Fatal("expected non-empty InstallHint when gh is missing")
		}
		if !st.UpstreamEnabled {
			t.Fatal("expected UpstreamEnabled=true")
		}
		if len(r.calls) != 1 || !slices.Equal(r.calls[0], []string{"--version"}) {
			t.Fatalf("calls = %v, want [[--version]]", r.calls)
		}
	})

	t.Run("gh unauthenticated", func(t *testing.T) {
		r := &scriptRunner{fn: func(args []string) ([]byte, error) {
			if slices.Equal(args, []string{"--version"}) {
				return []byte("gh version 2.45.0 (2024-03-04)\nhttps://github.com/cli/cli/releases\n"), nil
			}
			return nil, errors.New("exit status 1: You are not logged into any GitHub hosts")
		}}
		st := ProbeStatus(context.Background(), r, true, false)
		if !st.GHInstalled || st.GHAuthenticated || st.Ready {
			t.Fatalf("unexpected status = %+v", st)
		}
		if st.GHVersion != "gh version 2.45.0 (2024-03-04)" {
			t.Fatalf("GHVersion = %q", st.GHVersion)
		}
		if st.AuthHint != "gh auth login" {
			t.Fatalf("AuthHint = %q, want %q", st.AuthHint, "gh auth login")
		}
		if len(r.calls) != 2 {
			t.Fatalf("calls = %v, want 2 calls", r.calls)
		}
	})

	t.Run("authenticated but upstream disabled", func(t *testing.T) {
		r := &scriptRunner{fn: func(args []string) ([]byte, error) {
			if slices.Equal(args, []string{"--version"}) {
				return []byte("gh version 2.50.0\n"), nil
			}
			return []byte("github.com\n  ✓ Logged in to github.com account octocat (keyring)\n"), nil
		}}
		st := ProbeStatus(context.Background(), r, false, true)
		if !st.GHInstalled || !st.GHAuthenticated || st.UpstreamEnabled || st.Ready || !st.ReadOnly {
			t.Fatalf("unexpected status = %+v", st)
		}
		if st.GHUser != "octocat" {
			t.Fatalf("GHUser = %q, want octocat", st.GHUser)
		}
	})

	t.Run("ready (legacy auth format)", func(t *testing.T) {
		r := &scriptRunner{fn: func(args []string) ([]byte, error) {
			if slices.Equal(args, []string{"--version"}) {
				return []byte("gh version 2.40.0\n"), nil
			}
			return []byte("github.com\n  ✓ Logged in to github.com as alice-dev (/home/u/.config/gh/hosts.yml)\n"), nil
		}}
		st := ProbeStatus(context.Background(), r, true, false)
		if !st.GHInstalled || !st.GHAuthenticated || !st.UpstreamEnabled || !st.Ready || st.ReadOnly {
			t.Fatalf("unexpected status = %+v", st)
		}
		if st.GHUser != "alice-dev" {
			t.Fatalf("GHUser = %q, want alice-dev", st.GHUser)
		}
	})
}

func TestCreateIssueDispatchAndParsing(t *testing.T) {
	cases := []struct {
		name     string
		repo     string
		title    string
		body     string
		ghOut    string
		wantArgs []string
		wantNum  int
		wantURL  string
		wantKey  string
	}{
		{
			name:     "direct url",
			repo:     "owner/repo",
			title:    "Bug report",
			body:     "Steps to reproduce",
			ghOut:    "https://github.com/owner/repo/issues/42\n",
			wantArgs: []string{"issue", "create", "--repo", "owner/repo", "--title", "Bug report", "--body", "Steps to reproduce"},
			wantNum:  42,
			wantURL:  "https://github.com/owner/repo/issues/42",
			wantKey:  "owner/repo#42",
		},
		{
			name:     "preamble lines and empty body",
			repo:     "my-org/my.repo",
			title:    "Empty body issue",
			body:     "",
			ghOut:    "Creating issue in my-org/my.repo\n\nhttps://github.com/my-org/my.repo/issues/109\n",
			wantArgs: []string{"issue", "create", "--repo", "my-org/my.repo", "--title", "Empty body issue", "--body", ""},
			wantNum:  109,
			wantURL:  "https://github.com/my-org/my.repo/issues/109",
			wantKey:  "my-org/my.repo#109",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &recordRunner{out: []byte(tc.ghOut)}
			p := &Publisher{Runner: r}
			res, err := p.CreateIssue(context.Background(), tc.repo, tc.title, tc.body)
			if err != nil {
				t.Fatalf("CreateIssue error: %v", err)
			}
			if res.Number != tc.wantNum || res.URL != tc.wantURL || res.Key != tc.wantKey {
				t.Fatalf("got %+v, want Number=%d URL=%q Key=%q", res, tc.wantNum, tc.wantURL, tc.wantKey)
			}
			if len(r.calls) != 1 || !slices.Equal(r.calls[0], tc.wantArgs) {
				t.Fatalf("calls = %v, want [%v]", r.calls, tc.wantArgs)
			}
		})
	}
}

func TestCreateIssueValidationAndErrors(t *testing.T) {
	badInputs := []struct {
		name  string
		repo  string
		title string
	}{
		{name: "empty repo", repo: "", title: "hi"},
		{name: "missing slash", repo: "flapboard", title: "hi"},
		{name: "nested slash", repo: "a/b/c", title: "hi"},
		{name: "repo with issue number", repo: "o/r#1", title: "hi"},
		{name: "empty title", repo: "o/r", title: ""},
		{name: "whitespace title", repo: "o/r", title: "  \t\n "},
	}
	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			r := &recordRunner{out: []byte("https://github.com/o/r/issues/1\n")}
			p := &Publisher{Runner: r}
			if _, err := p.CreateIssue(context.Background(), tc.repo, tc.title, "body"); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
			if len(r.calls) != 0 {
				t.Fatalf("runner invoked on validation failure: %v", r.calls)
			}
		})
	}

	if _, err := (&Publisher{}).CreateIssue(context.Background(), "o/r", "title", "body"); err == nil {
		t.Fatal("expected error for nil Runner")
	}

	parseErrors := []struct {
		name  string
		ghOut string
	}{
		{name: "empty output", ghOut: " \n"},
		{name: "not a url", ghOut: "created issue\n"},
		{name: "pr url", ghOut: "https://github.com/o/r/pull/5\n"},
		{name: "missing number", ghOut: "https://github.com/o/r/issues/\n"},
	}
	for _, tc := range parseErrors {
		t.Run("parse_"+tc.name, func(t *testing.T) {
			p := &Publisher{Runner: &recordRunner{out: []byte(tc.ghOut)}}
			if _, err := p.CreateIssue(context.Background(), "o/r", "title", "body"); err == nil {
				t.Fatalf("expected parse error for %q", tc.ghOut)
			}
		})
	}

	t.Run("runner error without retry", func(t *testing.T) {
		ghErr := errors.New("exit status 1: HTTP 403")
		r := &recordRunner{err: ghErr}
		p := &Publisher{Runner: r}
		_, err := p.CreateIssue(context.Background(), "o/r", "title", "body")
		if !errors.Is(err, ghErr) {
			t.Fatalf("got err = %v, want errors.Is(..., ghErr)", err)
		}
		if len(r.calls) != 1 {
			t.Fatalf("calls = %d, want 1 (must not retry)", len(r.calls))
		}
	})
}

func TestPrefilledIssueURL(t *testing.T) {
	for _, bad := range []string{"", "noslash", "a/b/c", "o/r#1", "o / r"} {
		if got := PrefilledIssueURL(bad, "title", "body"); got != "" {
			t.Fatalf("PrefilledIssueURL(%q) = %q, want empty", bad, got)
		}
	}

	if got := PrefilledIssueURL("o/r", "", ""); got != "https://github.com/o/r/issues/new" {
		t.Fatalf("empty title/body URL = %q", got)
	}

	got := PrefilledIssueURL("mschulkind-oss/flapboard", "Bug: crash & burn", "Line 1\nLine 2 & more=1")
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", got, err)
	}
	if u.Scheme != "https" || u.Host != "github.com" || u.Path != "/mschulkind-oss/flapboard/issues/new" {
		t.Fatalf("unexpected URL parts: %+v", u)
	}
	q := u.Query()
	if q.Get("title") != "Bug: crash & burn" || q.Get("body") != "Line 1\nLine 2 & more=1" {
		t.Fatalf("unexpected query params: %v", q)
	}
}

func TestSyncProjectSetsProvenanceAndQuarantinesUntrustedItems(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, PullRequests: true}, "")
	// consider: hold keeps the legacy quarantine path under test.
	h.Config().Policy.ExternalDefaults = &model.ExternalActionDefaults{Consider: model.ConsiderHold}
	s := &Syncer{Hub: h, Runner: fullRunner()}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}

	tk, err := h.Index().FindTicketByExternalRef("github", "o/r#1")
	if err != nil {
		t.Fatal(err)
	}
	if tk.Provenance != "github:o/r" || tk.Trust != model.TrustUntrusted || tk.Sensitivity != model.SensitivityPublic || tk.SourceRef != "o/r#1" || tk.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("synced ticket provenance mismatch: %+v", tk)
	}

	_, comments, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 {
		t.Fatalf("comments len = %d, want 1", len(comments))
	}
	c := comments[0]
	if c.Provenance != "github:o/r" || c.Trust != model.TrustUntrusted || c.Sensitivity != model.SensitivityPublic || c.SourceRef != "o/r#1" || c.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("synced comment provenance mismatch: %+v", c)
	}

	att, err := h.ListAttention([]string{"proj"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(att) != 0 {
		t.Fatalf("expected quarantined GitHub tickets to be excluded from attention, got %+v", att)
	}
}

func TestPublisherCloseIssue(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		r := &recordRunner{}
		p := &Publisher{Runner: r}
		if err := p.CloseIssue(context.Background(), "o/r", 42); err != nil {
			t.Fatalf("CloseIssue: %v", err)
		}
		if len(r.calls) != 1 {
			t.Fatalf("calls = %d, want 1", len(r.calls))
		}
		want := []string{"issue", "close", "42", "--repo", "o/r"}
		if !slices.Equal(r.calls[0], want) {
			t.Fatalf("args = %v, want %v", r.calls[0], want)
		}
	})

	t.Run("validation", func(t *testing.T) {
		r := &recordRunner{}
		p := &Publisher{Runner: r}
		if err := p.CloseIssue(context.Background(), "invalid", 42); err == nil {
			t.Fatal("expected error for invalid repo")
		}
		if err := p.CloseIssue(context.Background(), "o/r", 0); err == nil {
			t.Fatal("expected error for issueNumber <= 0")
		}
		if err := (&Publisher{}).CloseIssue(context.Background(), "o/r", 42); err == nil {
			t.Fatal("expected error for nil runner")
		}
		if len(r.calls) != 0 {
			t.Fatalf("expected no runner calls on validation failure, got %d", len(r.calls))
		}
	})

	t.Run("runner error not retried", func(t *testing.T) {
		ghErr := errors.New("gh failed")
		r := &recordRunner{err: ghErr}
		p := &Publisher{Runner: r}
		err := p.CloseIssue(context.Background(), "o/r", 42)
		if !errors.Is(err, ghErr) {
			t.Fatalf("got err = %v, want errors.Is(..., ghErr)", err)
		}
		if len(r.calls) != 1 {
			t.Fatalf("calls = %d, want 1 (must not retry)", len(r.calls))
		}
	})
}

func newOrgTestHub(t *testing.T, orgs []config.GitHubOrgConfig) (*hub.Hub, *store.MarkdownStore) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir:   filepath.Join(dir, "store"),
		DBPath:     filepath.Join(dir, "db"),
		GitHubSync: config.GitHubOrgSyncConfig{Orgs: orgs},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h, st
}

func TestOrgSyncRoutingAndPRKind(t *testing.T) {
	h, _ := newOrgTestHub(t, []config.GitHubOrgConfig{{Org: "mschulkind-oss"}})
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
		Slug:        "custom-alpha",
		DisplayName: "Alpha",
		Repo:        "https://github.com/mschulkind-oss/alpha.git",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
		Slug:        "beta",
		DisplayName: "Beta",
	}); err != nil {
		t.Fatal(err)
	}

	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"orgs/mschulkind-oss/repos?per_page=100&type=all&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"org-1"`, "", `[
				{"full_name":"mschulkind-oss/alpha","archived":false},
				{"full_name":"mschulkind-oss/beta","archived":false},
				{"full_name":"mschulkind-oss/gamma","archived":false}
			]`), nil
		},
		"repos/mschulkind-oss/alpha/issues?state=all&per_page=100&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"a-i"`, "", `[{"number":1,"title":"Alpha issue","body":"","state":"open","html_url":"https://github.com/mschulkind-oss/alpha/issues/1","user":{"login":"u1"},"labels":[{"name":"bug"}],"created_at":"2026-01-01T00:00:00Z"}]`), nil
		},
		"repos/mschulkind-oss/beta/issues?state=all&per_page=100&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"b-i"`, "", `[{"number":2,"title":"Beta issue","body":"","state":"open","html_url":"https://github.com/mschulkind-oss/beta/issues/2","user":{"login":"u2"},"labels":[],"created_at":"2026-01-01T00:00:00Z"}]`), nil
		},
		"repos/mschulkind-oss/gamma/issues?state=all&per_page=100&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"g-i"`, "", `[{"number":3,"title":"Gamma issue","body":"","state":"open","html_url":"https://github.com/mschulkind-oss/gamma/issues/3","user":{"login":"u3"},"labels":[],"created_at":"2026-01-01T00:00:00Z"}]`), nil
		},
		"repos/mschulkind-oss/gamma/pulls?state=all&per_page=100&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"g-p"`, "", `[{"number":4,"title":"Gamma PR","body":"pr","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/mschulkind-oss/gamma/pull/4","user":{"login":"u4"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"f","sha":"123"},"base":{"ref":"main"}}]`), nil
		},
	}}

	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC) }}
	s.runDue(context.Background(), map[string]string{})

	alphaTks, err := h.ListTickets(index.ListFilter{Projects: []string{"custom-alpha"}})
	if err != nil || len(alphaTks) != 1 || alphaTks[0].Title != "Alpha issue" {
		t.Fatalf("alpha tickets = %+v, err=%v", alphaTks, err)
	}
	betaTks, err := h.ListTickets(index.ListFilter{Projects: []string{"beta"}})
	if err != nil || len(betaTks) != 1 || betaTks[0].Title != "Beta issue" {
		t.Fatalf("beta tickets = %+v, err=%v", betaTks, err)
	}
	inboxTks, err := h.ListTickets(index.ListFilter{Projects: []string{model.InboxProject}})
	if err != nil || len(inboxTks) != 2 {
		t.Fatalf("inbox tickets = %+v, err=%v (want 2: issue + PR)", inboxTks, err)
	}
	var sawPR bool
	for _, tk := range inboxTks {
		if tk.Kind == "pr" && tk.Title == "Gamma PR" {
			sawPR = true
		}
	}
	if !sawPR {
		t.Fatalf("expected PR with kind=pr in inbox, got %+v", inboxTks)
	}
}

func TestOrgSyncArchivedFiltering(t *testing.T) {
	run := func(includeArchived bool) int {
		h, _ := newOrgTestHub(t, []config.GitHubOrgConfig{{
			Org:             "mschulkind-oss",
			IncludeArchived: includeArchived,
		}})
		r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
			"orgs/mschulkind-oss/repos?per_page=100&type=all&sort=updated&direction=desc": func([]string) ([]byte, error) {
				return ok(`"e1"`, "", `[{"full_name":"mschulkind-oss/old","archived":true}]`), nil
			},
			"repos/mschulkind-oss/old/issues?state=all&per_page=100&sort=updated&direction=desc": func([]string) ([]byte, error) {
				return ok(`"e2"`, "", `[{"number":1,"title":"Old issue","body":"","state":"open","html_url":"https://github.com/mschulkind-oss/old/issues/1","user":{"login":"u"},"labels":[],"created_at":"2026-01-01T00:00:00Z"}]`), nil
			},
		}}
		s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC) }}
		s.runDue(context.Background(), map[string]string{})
		tks, err := h.ListTickets(index.ListFilter{Projects: []string{model.InboxProject}})
		if err != nil {
			t.Fatal(err)
		}
		return len(tks)
	}
	if got := run(false); got != 0 {
		t.Fatalf("archived repo should be skipped by default, got %d tickets", got)
	}
	if got := run(true); got != 1 {
		t.Fatalf("archived repo should be synced when include_archived=true, got %d tickets", got)
	}
}

func TestOrgSyncDiscoveryETag304(t *testing.T) {
	h, _ := newOrgTestHub(t, []config.GitHubOrgConfig{{Org: "mschulkind-oss"}})
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	orgCalls := 0
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"orgs/mschulkind-oss/repos?per_page=100&type=all&sort=updated&direction=desc": func(args []string) ([]byte, error) {
			orgCalls++
			if orgCalls == 1 {
				return ok(`"org-etag"`, "", `[{"full_name":"mschulkind-oss/one","archived":false}]`), nil
			}
			if !hasHeader(args, `If-None-Match: "org-etag"`) {
				return nil, fmt.Errorf("missing If-None-Match header on call %d: %v", orgCalls, args)
			}
			return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), nil
		},
		"repos/mschulkind-oss/one/issues?state=all&per_page=100&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"i-1"`, "", `[{"number":1,"title":"Issue 1","body":"","state":"open","html_url":"https://github.com/mschulkind-oss/one/issues/1","user":{"login":"u"},"labels":[],"created_at":"2026-01-01T00:00:00Z"}]`), nil
		},
	}}

	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return now }}
	warned := map[string]string{}
	s.runDue(context.Background(), warned)
	if orgCalls != 1 {
		t.Fatalf("orgCalls = %d, want 1", orgCalls)
	}

	// Advance past 15m discovery interval; 304 should keep cached repo list and still poll repo.
	now = now.Add(16 * time.Minute)
	s.runDue(context.Background(), warned)
	if orgCalls != 2 {
		t.Fatalf("orgCalls = %d, want 2", orgCalls)
	}
	issueCalls := r.callsTo("repos/mschulkind-oss/one/issues")
	if len(issueCalls) != 2 {
		t.Fatalf("expected 2 issue poll calls across 2 cycles, got %d", len(issueCalls))
	}
}

func TestOrgSyncSkipsPerProjectCoveredRepo(t *testing.T) {
	h, st := newOrgTestHub(t, []config.GitHubOrgConfig{{Org: "mschulkind-oss"}})
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
		Slug:        "covered",
		DisplayName: "Covered",
		Repo:        "mschulkind-oss/covered",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateProject("covered", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{
			GitHub: &model.GitHubSyncConfig{Enabled: true, Issues: true},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"orgs/mschulkind-oss/repos?per_page=100&type=all&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"o1"`, "", `[
				{"full_name":"mschulkind-oss/covered","archived":false},
				{"full_name":"mschulkind-oss/extra","archived":false}
			]`), nil
		},
	}}

	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC) }}
	s.runDue(context.Background(), map[string]string{})

	if got := len(r.callsTo("repos/mschulkind-oss/covered/issues")); got != 1 {
		t.Fatalf("covered repo issue calls = %d, want 1 (no double-polling)", got)
	}
	if got := len(r.callsTo("repos/mschulkind-oss/extra/issues")); got != 1 {
		t.Fatalf("extra repo issue calls = %d, want 1", got)
	}
}

func TestOrgSyncSkipsInvalidConfig(t *testing.T) {
	f := false
	h, _ := newOrgTestHub(t, []config.GitHubOrgConfig{
		{Org: "bad/org"},
		{Org: "good-disabled", Enabled: &f},
		{Org: "zero-poll", PollInterval: "0s"},
		{Org: "nothing-enabled", Issues: &f, PullRequests: &f},
	})
	r := &fakeRunner{}
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC) }}
	s.runDue(context.Background(), map[string]string{})
	if len(r.calls) != 0 {
		t.Fatalf("expected 0 runner calls for invalid/disabled orgs, got %d: %v", len(r.calls), r.calls)
	}
}

func TestSyncHonorsPolicyTrustedAuthors(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "db"),
		Policy: model.PolicyConfig{
			TrustedAuthors:   []string{"dependabot[bot]"},
			ExternalDefaults: &model.ExternalActionDefaults{Consider: model.ConsiderHold},
		},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "proj", DisplayName: "proj", Repo: "o/r"}); err != nil {
		t.Fatal(err)
	}
	p, err := st.UpdateProject("proj", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{
			GitHub: &model.GitHubSyncConfig{Enabled: true, Issues: true, PullRequests: true},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/issues?state=all&per_page=100&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"i1"`, "", `[{"number":1,"title":"Untrusted issue","body":"hi","state":"open","html_url":"https://github.com/o/r/issues/1","user":{"login":"alice"},"labels":[],"created_at":"2026-01-01T00:00:00Z"}]`), nil
		},
		"repos/o/r/pulls?state=all&per_page=100&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"p1"`, "", `[{"number":2,"title":"Bump foo","body":"deps","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/o/r/pull/2","user":{"login":"Dependabot[bot]"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"dep","sha":"abc"},"base":{"ref":"main"}}]`), nil
		},
		"repos/o/r/issues/comments?per_page=100&sort=created&direction=asc": func([]string) ([]byte, error) {
			return ok(`"c1"`, "", `[
				{"id":10,"body":"trusted note","html_url":"https://github.com/o/r/issues/1#issuecomment-10","issue_url":"https://api.github.com/repos/o/r/issues/1","user":{"login":"dependabot[bot]"},"created_at":"2026-01-02T00:00:00Z"},
				{"id":11,"body":"untrusted note","html_url":"https://github.com/o/r/issues/1#issuecomment-11","issue_url":"https://api.github.com/repos/o/r/issues/1","user":{"login":"alice"},"created_at":"2026-01-02T00:00:00Z"}
			]`), nil
		},
		"repos/o/r/pulls/comments?per_page=100&sort=created&direction=asc": func([]string) ([]byte, error) {
			return ok(`"pc1"`, "", `[]`), nil
		},
	}}

	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC) }}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatalf("SyncProject: %v", err)
	}

	untrustedTk, err := h.Index().FindTicketByExternalRef(Adapter, "o/r#1")
	if err != nil {
		t.Fatal(err)
	}
	if untrustedTk.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("alice issue LifecycleState = %q, want quarantined", untrustedTk.LifecycleState)
	}

	trustedPR, err := h.Index().FindTicketByExternalRef(Adapter, "o/r#2")
	if err != nil {
		t.Fatal(err)
	}
	if trustedPR.LifecycleState != model.LifecycleAdmitted {
		t.Fatalf("dependabot PR LifecycleState = %q, want admitted", trustedPR.LifecycleState)
	}

	_, comments, err := h.GetTicket(untrustedTk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 2 {
		t.Fatalf("comments len = %d, want 2", len(comments))
	}
	if comments[0].LifecycleState != model.LifecycleAdmitted {
		t.Fatalf("dependabot comment LifecycleState = %q, want admitted", comments[0].LifecycleState)
	}
	if comments[1].LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("alice comment LifecycleState = %q, want quarantined", comments[1].LifecycleState)
	}

	// Now add alice to trusted_authors and re-sync (refreshExternalTicket promotes quarantined -> admitted).
	cfg.Policy.TrustedAuthors = append(cfg.Policy.TrustedAuthors, "alice")
	r.resp["repos/o/r/issues?state=all&per_page=100&sort=updated&direction=desc"] = func([]string) ([]byte, error) {
		return ok(`"i2"`, "", `[{"number":1,"title":"Untrusted issue","body":"hi","state":"open","html_url":"https://github.com/o/r/issues/1","user":{"login":"alice"},"labels":[],"created_at":"2026-01-01T00:00:00Z"}]`), nil
	}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatalf("SyncProject 2: %v", err)
	}
	promotedTk, err := h.Index().FindTicketByExternalRef(Adapter, "o/r#1")
	if err != nil {
		t.Fatal(err)
	}
	if promotedTk.LifecycleState != model.LifecycleAdmitted {
		t.Fatalf("alice issue after trusting LifecycleState = %q, want admitted", promotedTk.LifecycleState)
	}
}

func TestSyncPromotesQuarantinedTrustedAuthorsOn304(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "db"),
		Policy:   model.PolicyConfig{ExternalDefaults: &model.ExternalActionDefaults{Consider: model.ConsiderHold}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "proj", DisplayName: "proj", Repo: "o/r"}); err != nil {
		t.Fatal(err)
	}
	p, err := st.UpdateProject("proj", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{
			GitHub: &model.GitHubSyncConfig{Enabled: true, Issues: true, PullRequests: true},
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/issues?state=all&per_page=100&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"i1"`, "", `[
				{"number":1,"title":"Alice issue","body":"hi","state":"open","html_url":"https://github.com/o/r/issues/1","user":{"login":"alice"},"labels":[],"created_at":"2026-01-01T00:00:00Z"},
				{"number":2,"title":"Eve issue","body":"hi","state":"open","html_url":"https://github.com/o/r/issues/2","user":{"login":"eve"},"labels":[],"created_at":"2026-01-01T00:00:00Z"}
			]`), nil
		},
		"repos/o/r/pulls?state=all&per_page=100&sort=updated&direction=desc": func([]string) ([]byte, error) {
			return ok(`"p1"`, "", `[
				{"number":9,"title":"Bump dep","body":"deps","state":"closed","draft":false,"merged_at":"2026-01-02T00:00:00Z","html_url":"https://github.com/o/r/pull/9","user":{"login":"dependabot[bot]"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"dep","sha":"abc"},"base":{"ref":"main"}}
			]`), nil
		},
		"repos/o/r/issues/comments?per_page=100&sort=created&direction=asc": func([]string) ([]byte, error) {
			return ok(`"c1"`, "", `[]`), nil
		},
		"repos/o/r/pulls/comments?per_page=100&sort=created&direction=asc": func([]string) ([]byte, error) {
			return ok(`"pc1"`, "", `[]`), nil
		},
	}}

	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return now }}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatalf("SyncProject 1: %v", err)
	}

	for _, key := range []string{"o/r#1", "o/r#2", "o/r#9"} {
		tk, err := h.Index().FindTicketByExternalRef(Adapter, key)
		if err != nil {
			t.Fatalf("FindTicketByExternalRef(%s): %v", key, err)
		}
		if tk.LifecycleState != model.LifecycleQuarantined {
			t.Fatalf("%s initial LifecycleState = %q, want quarantined", key, tk.LifecycleState)
		}
	}

	// Add dependabot[bot] to policy.trusted_authors and alice to project trusted_authors,
	// while GitHub returns 304 Not Modified on every endpoint.
	cfg.Policy.TrustedAuthors = []string{"dependabot[bot]"}
	p, err = st.UpdateProject("proj", func(p *model.Project) error {
		p.Policy = &model.PolicyConfig{TrustedAuthors: []string{"alice"}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	notMod := func([]string) ([]byte, error) {
		return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1")
	}
	r.resp["repos/o/r/issues?state=all&per_page=100&sort=updated&direction=desc"] = notMod
	r.resp["repos/o/r/pulls?state=all&per_page=100&sort=updated&direction=desc"] = notMod
	r.resp["repos/o/r/issues/comments?per_page=100&sort=created&direction=asc"] = notMod
	r.resp["repos/o/r/pulls/comments?per_page=100&sort=created&direction=asc"] = notMod

	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatalf("SyncProject 2 (304): %v", err)
	}

	gotDep, err := h.Index().FindTicketByExternalRef(Adapter, "o/r#9")
	if err != nil {
		t.Fatal(err)
	}
	if gotDep.LifecycleState != model.LifecycleAdmitted {
		t.Fatalf("dependabot PR after 304 sync LifecycleState = %q, want admitted", gotDep.LifecycleState)
	}
	if gotDep.Status != "resolved" {
		t.Fatalf("dependabot PR Status = %q, want resolved", gotDep.Status)
	}

	gotAlice, err := h.Index().FindTicketByExternalRef(Adapter, "o/r#1")
	if err != nil {
		t.Fatal(err)
	}
	if gotAlice.LifecycleState != model.LifecycleAdmitted {
		t.Fatalf("alice issue after 304 sync LifecycleState = %q, want admitted", gotAlice.LifecycleState)
	}

	gotEve, err := h.Index().FindTicketByExternalRef(Adapter, "o/r#2")
	if err != nil {
		t.Fatal(err)
	}
	if gotEve.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("eve issue after 304 sync LifecycleState = %q, want quarantined", gotEve.LifecycleState)
	}

	// Now trust eve in policy.trusted_authors and run a sync tick (runDue) while GitHub returns 304.
	cfg.Policy.TrustedAuthors = append(cfg.Policy.TrustedAuthors, "eve")
	now = now.Add(2 * time.Minute)
	s.runDue(context.Background(), map[string]string{})

	gotEveAfterTick, err := h.Index().FindTicketByExternalRef(Adapter, "o/r#2")
	if err != nil {
		t.Fatal(err)
	}
	if gotEveAfterTick.LifecycleState != model.LifecycleAdmitted {
		t.Fatalf("eve issue after 304 runDue tick LifecycleState = %q, want admitted", gotEveAfterTick.LifecycleState)
	}
}

func TestSyncPullsPopulatesHeadSHAAndCISHA(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", PullRequests: true}, "")
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/pulls?": func([]string) ([]byte, error) {
			return ok(`"p1"`, "", `[{"number":3,"title":"Add thing","body":"pr","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/o/r/pull/3","user":{"login":"c"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"feat","sha":"sha111"},"base":{"ref":"main"}}]`), nil
		},
		"repos/o/r/commits/sha111/check-runs": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `{"check_runs":[{"status":"completed","conclusion":"success"}]}`), nil
		},
		"repos/o/r/commits/sha111/status": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `{"state":"success","total_count":1}`), nil
		},
		"repos/o/r/pulls/3/reviews": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `[]`), nil
		},
		"repos/o/r/pulls/comments": func([]string) ([]byte, error) {
			return ok(`"pc1"`, "", `[]`), nil
		},
		"repos/o/r/issues/comments": func([]string) ([]byte, error) {
			return ok(`"c1"`, "", `[]`), nil
		},
	}}
	s := &Syncer{Hub: h, Runner: r}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatalf("SyncProject: %v", err)
	}
	tk, err := h.Index().FindTicketByExternalRef(Adapter, "o/r#3")
	if err != nil {
		t.Fatalf("FindTicketByExternalRef: %v", err)
	}
	if tk.ExternalRef == nil {
		t.Fatalf("expected non-nil ExternalRef")
	}
	if tk.ExternalRef.HeadSHA != "sha111" {
		t.Fatalf("HeadSHA = %q, want %q", tk.ExternalRef.HeadSHA, "sha111")
	}
	if tk.ExternalRef.CISHA != "sha111" {
		t.Fatalf("CISHA = %q, want %q", tk.ExternalRef.CISHA, "sha111")
	}
	if tk.ExternalRef.Direction != model.PRDirectionIncoming {
		t.Fatalf("Direction = %q, want %q", tk.ExternalRef.Direction, model.PRDirectionIncoming)
	}
	if tk.Context["ci_sha"] != "sha111" {
		t.Fatalf("Context[ci_sha] = %q, want %q", tk.Context["ci_sha"], "sha111")
	}
}

func TestSyncPullsHeadSHAChangeEmitsReasonAndStalesOutbox(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", PullRequests: true}, "")
	currentSHA := "sha111"
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/pulls?": func([]string) ([]byte, error) {
			body := fmt.Sprintf(`[{"number":3,"title":"Add thing","body":"pr","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/o/r/pull/3","user":{"login":"c"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"feat","sha":%q},"base":{"ref":"main"}}]`, currentSHA)
			return ok(`"p-`+currentSHA+`"`, "", body), nil
		},
		"repos/o/r/commits/": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `{"check_runs":[{"status":"completed","conclusion":"success"}],"state":"success","total_count":1}`), nil
		},
		"repos/o/r/pulls/3/reviews": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `[]`), nil
		},
		"repos/o/r/pulls/comments": func([]string) ([]byte, error) {
			return ok(`"pc1"`, "", `[]`), nil
		},
		"repos/o/r/issues/comments": func([]string) ([]byte, error) {
			return ok(`"c1"`, "", `[]`), nil
		},
	}}
	s := &Syncer{Hub: h, Runner: r}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatalf("SyncProject 1: %v", err)
	}
	tk, err := h.Index().FindTicketByExternalRef(Adapter, "o/r#3")
	if err != nil {
		t.Fatalf("FindTicketByExternalRef: %v", err)
	}

	pinned, err := h.Store().CreatePRAction(model.PRAction{
		TicketID:    tk.ID,
		Type:        model.PRActionMerge,
		HeadSHA:     "sha111",
		MergeMethod: "squash",
		CreatedBy:   "proj/agent",
	})
	if err != nil {
		t.Fatalf("CreatePRAction pinned: %v", err)
	}
	if err := h.Index().UpsertPRAction(pinned); err != nil {
		t.Fatalf("UpsertPRAction pinned: %v", err)
	}

	unpinned, err := h.Store().CreatePRAction(model.PRAction{
		TicketID:   tk.ID,
		Type:       model.PRActionCreatePR,
		Title:      "Draft PR",
		HeadBranch: "feat",
		BaseBranch: "main",
		CreatedBy:  "proj/agent",
	})
	if err != nil {
		t.Fatalf("CreatePRAction unpinned: %v", err)
	}
	if err := h.Index().UpsertPRAction(unpinned); err != nil {
		t.Fatalf("UpsertPRAction unpinned: %v", err)
	}

	sub, err := h.Subscribe(context.Background(), index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	currentSHA = "sha222"
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatalf("SyncProject 2: %v", err)
	}

	var sawReason bool
	timeout := time.After(2 * time.Second)
	for !sawReason {
		select {
		case ev := <-sub.Live:
			if ev.Type == "ticket.updated" && ev.TicketID == tk.ID && ev.Payload["reason"] == "head_sha_changed" {
				sawReason = true
			}
		case <-timeout:
			t.Fatalf("timed out waiting for ticket.updated with reason=head_sha_changed")
		}
	}

	gotPinned, err := h.Store().GetPRAction(pinned.ID)
	if err != nil {
		t.Fatalf("GetPRAction pinned: %v", err)
	}
	if gotPinned.Status != model.PRActionStale {
		t.Fatalf("pinned PRAction status = %q, want %q", gotPinned.Status, model.PRActionStale)
	}
	gotPinnedIdx, err := h.Index().GetPRAction(pinned.ID)
	if err != nil {
		t.Fatalf("Index.GetPRAction pinned: %v", err)
	}
	if gotPinnedIdx.Status != model.PRActionStale {
		t.Fatalf("indexed pinned PRAction status = %q, want %q", gotPinnedIdx.Status, model.PRActionStale)
	}

	gotUnpinned, err := h.Store().GetPRAction(unpinned.ID)
	if err != nil {
		t.Fatalf("GetPRAction unpinned: %v", err)
	}
	if gotUnpinned.Status != model.PRActionPendingApproval {
		t.Fatalf("unpinned CreatePR status = %q, want %q", gotUnpinned.Status, model.PRActionPendingApproval)
	}
}

func TestSyncInlineReviewCommentsAndReviewsSourceRef(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", PullRequests: true}, "")
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/pulls?": func(a []string) ([]byte, error) {
			if hasHeader(a, `If-None-Match: "p1"`) {
				return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1")
			}
			return ok(`"p1"`, "", `[{"number":3,"title":"Add thing","body":"pr","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/o/r/pull/3","user":{"login":"c"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"feat","sha":"sha111"},"base":{"ref":"main"}}]`), nil
		},
		"repos/o/r/commits/sha111/check-runs": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `{"check_runs":[{"status":"completed","conclusion":"success"}]}`), nil
		},
		"repos/o/r/commits/sha111/status": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `{"state":"success","total_count":1}`), nil
		},
		"repos/o/r/pulls/3/reviews": func([]string) ([]byte, error) {
			return ok(`"r1"`, "", `[
				{"id":501,"state":"COMMENTED","body":"Looks mostly good, two nits","html_url":"https://github.com/o/r/pull/3#pullrequestreview-501","user":{"login":"rev1"},"submitted_at":"2026-01-02T00:00:00Z"},
				{"id":502,"state":"APPROVED","body":"","html_url":"https://github.com/o/r/pull/3#pullrequestreview-502","user":{"login":"rev2"},"submitted_at":"2026-01-02T01:00:00Z"}
			]`), nil
		},
		"repos/o/r/pulls/comments": func([]string) ([]byte, error) {
			return ok(`"pc1"`, "", `[
				{"id":201,"body":"use helper here","html_url":"https://github.com/o/r/pull/3#discussion_r201","pull_request_url":"https://api.github.com/repos/o/r/pulls/3","path":"path/to/file.go","line":42,"original_line":40,"user":{"login":"rev1"},"created_at":"2026-01-02T00:01:00Z"},
				{"id":202,"body":"outdated nit","html_url":"https://github.com/o/r/pull/3#discussion_r202","pull_request_url":"https://api.github.com/repos/o/r/pulls/3","path":"other.go","line":0,"original_line":17,"user":{"login":"rev1"},"created_at":"2026-01-02T00:02:00Z"}
			]`), nil
		},
		"repos/o/r/issues/comments": func([]string) ([]byte, error) {
			return ok(`"c1"`, "", `[]`), nil
		},
	}}
	s := &Syncer{Hub: h, Runner: r}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatalf("SyncProject 1: %v", err)
	}
	tk, err := h.Index().FindTicketByExternalRef(Adapter, "o/r#3")
	if err != nil {
		t.Fatalf("FindTicketByExternalRef: %v", err)
	}
	_, comments, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if len(comments) != 3 {
		t.Fatalf("comments len = %d, want 3 (1 review body + 2 inline comments): %+v", len(comments), comments)
	}
	byBody := map[string]model.Comment{}
	for _, c := range comments {
		byBody[c.Body] = c
	}
	if c, ok := byBody["use helper here"]; !ok || c.SourceRef != "path/to/file.go:42" {
		t.Fatalf("inline comment 1 = %+v, want SourceRef=path/to/file.go:42", c)
	}
	if c, ok := byBody["outdated nit"]; !ok || c.SourceRef != "other.go:17" {
		t.Fatalf("inline comment 2 = %+v, want SourceRef=other.go:17", c)
	}
	if c, ok := byBody["Looks mostly good, two nits"]; !ok || c.SourceRef != "o/r#3" {
		t.Fatalf("review body = %+v, want SourceRef=o/r#3", c)
	}

	// Repoll must deduplicate by ExternalID.
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatalf("SyncProject 2: %v", err)
	}
	_, comments2, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatalf("GetTicket 2: %v", err)
	}
	if len(comments2) != 3 {
		t.Fatalf("comments len after repoll = %d, want 3", len(comments2))
	}
}

func TestSyncPullsPreservesExistingNonIncomingDirection(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", PullRequests: true}, "")

	// Pre-seed an outgoing PR and a review_requested PR.
	if _, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: p.Slug,
		Actor:   "github-sync",
		Kind:    "pr",
		Title:   "Outgoing PR",
		Ref: model.ExternalRef{
			Adapter:   Adapter,
			Key:       "o/r#10",
			Kind:      "pr",
			State:     "open",
			HeadSHA:   "sha10-old",
			CISHA:     "sha10-old",
			Direction: model.PRDirectionOutgoing,
		},
	}); err != nil {
		t.Fatalf("seed outgoing PR: %v", err)
	}
	if _, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: p.Slug,
		Actor:   "github-sync",
		Kind:    "pr",
		Title:   "Review Requested PR",
		Ref: model.ExternalRef{
			Adapter:   Adapter,
			Key:       "o/r#11",
			Kind:      "pr",
			State:     "open",
			HeadSHA:   "sha11",
			CISHA:     "sha11",
			Direction: model.PRDirectionReviewRequested,
		},
	}); err != nil {
		t.Fatalf("seed review_requested PR: %v", err)
	}

	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/pulls?": func([]string) ([]byte, error) {
			return ok(`"p1"`, "", `[
				{"number":10,"title":"Outgoing PR","body":"pr","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/o/r/pull/10","user":{"login":"me"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"feat10","sha":"sha10-new"},"base":{"ref":"main"}},
				{"number":11,"title":"Review Requested PR","body":"pr","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/o/r/pull/11","user":{"login":"other"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"feat11","sha":"sha11"},"base":{"ref":"main"}},
				{"number":12,"title":"New Incoming PR","body":"pr","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/o/r/pull/12","user":{"login":"ext"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"feat12","sha":"sha12"},"base":{"ref":"main"}}
			]`), nil
		},
		"repos/o/r/commits/": func([]string) ([]byte, error) {
			return ok(`"x"`, "", `{"check_runs":[{"status":"completed","conclusion":"success"}],"state":"success","total_count":1}`), nil
		},
		"repos/o/r/pulls/10/reviews": func([]string) ([]byte, error) { return ok(`"x"`, "", `[]`), nil },
		"repos/o/r/pulls/11/reviews": func([]string) ([]byte, error) { return ok(`"x"`, "", `[]`), nil },
		"repos/o/r/pulls/12/reviews": func([]string) ([]byte, error) { return ok(`"x"`, "", `[]`), nil },
		"repos/o/r/pulls/comments":   func([]string) ([]byte, error) { return ok(`"pc1"`, "", `[]`), nil },
		"repos/o/r/issues/comments":  func([]string) ([]byte, error) { return ok(`"c1"`, "", `[]`), nil },
	}}
	s := &Syncer{Hub: h, Runner: r}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatalf("SyncProject: %v", err)
	}

	for _, tc := range []struct {
		key     string
		wantDir string
		wantSHA string
	}{
		{"o/r#10", model.PRDirectionOutgoing, "sha10-new"},
		{"o/r#11", model.PRDirectionReviewRequested, "sha11"},
		{"o/r#12", model.PRDirectionIncoming, "sha12"},
	} {
		tk, err := h.Index().FindTicketByExternalRef(Adapter, tc.key)
		if err != nil {
			t.Fatalf("FindTicketByExternalRef(%s): %v", tc.key, err)
		}
		if tk.ExternalRef.Direction != tc.wantDir {
			t.Fatalf("%s Direction = %q, want %q", tc.key, tk.ExternalRef.Direction, tc.wantDir)
		}
		if tk.ExternalRef.HeadSHA != tc.wantSHA {
			t.Fatalf("%s HeadSHA = %q, want %q", tc.key, tk.ExternalRef.HeadSHA, tc.wantSHA)
		}
	}
}

func TestSyncPRSearchOutgoingAndReviewRequestedAllowlist(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		GitHubSync: config.GitHubOrgSyncConfig{
			PRDiscovery: config.GitHubPRDiscoveryConfig{
				Allowlist:              []string{"mschulkind-oss/*", "acme/widget"},
				OutgoingProject:        "my-work",
				ReviewRequestedProject: "code-review",
				PollInterval:           "1m",
			},
		},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	for _, slug := range []string{"my-work", "code-review"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, DisplayName: slug}); err != nil {
			t.Fatal(err)
		}
	}

	var queries []string
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"search/issues?": func(args []string) ([]byte, error) {
			path := args[len(args)-1]
			queries = append(queries, path)
			for _, a := range args {
				if strings.HasPrefix(a, "If-None-Match") {
					t.Fatalf("search/issues must not send If-None-Match: %v", args)
				}
			}
			if strings.Contains(path, "author%3A%40me") || strings.Contains(path, "author:@me") {
				return ok(`"s1"`, "", `{"items":[
					{"number":42,"title":"My outgoing PR","html_url":"https://github.com/mschulkind-oss/flapboard/pull/42","repository_url":"https://api.github.com/repos/mschulkind-oss/flapboard"},
					{"number":99,"title":"Out of allowlist","html_url":"https://github.com/other/repo/pull/99","repository_url":"https://api.github.com/repos/other/repo"}
				]}`), nil
			}
			if strings.Contains(path, "review-requested%3A%40me") || strings.Contains(path, "review-requested:@me") {
				return ok(`"s2"`, "", `{"items":[
					{"number":7,"title":"Please review widget","html_url":"https://github.com/acme/widget/pull/7","repository_url":"https://api.github.com/repos/acme/widget"}
				]}`), nil
			}
			return ok(`"s0"`, "", `{"items":[]}`), nil
		},
		"repos/mschulkind-oss/flapboard/pulls/42": func(args []string) ([]byte, error) {
			if strings.Contains(args[len(args)-1], "/reviews") {
				return ok(`"r1"`, "", `[]`), nil
			}
			return ok(`"p42"`, "", `{"number":42,"title":"My outgoing PR","body":"body42","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/mschulkind-oss/flapboard/pull/42","user":{"login":"me"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"feat","sha":"sha42"},"base":{"ref":"main"}}`), nil
		},
		"repos/acme/widget/pulls/7": func(args []string) ([]byte, error) {
			if strings.Contains(args[len(args)-1], "/reviews") {
				return ok(`"r2"`, "", `[]`), nil
			}
			return ok(`"p7"`, "", `{"number":7,"title":"Please review widget","body":"body7","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/acme/widget/pull/7","user":{"login":"alice"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"fix","sha":"sha7"},"base":{"ref":"main"}}`), nil
		},
		"repos/mschulkind-oss/flapboard/commits/": func([]string) ([]byte, error) {
			return ok(`"c1"`, "", `{"check_runs":[{"status":"completed","conclusion":"success"}],"state":"success","total_count":1}`), nil
		},
		"repos/acme/widget/commits/": func([]string) ([]byte, error) {
			return ok(`"c2"`, "", `{"check_runs":[],"state":"pending","total_count":0}`), nil
		},
	}}

	s := &Syncer{Hub: h, Runner: r}
	if err := s.syncPRSearch(context.Background()); err != nil {
		t.Fatalf("syncPRSearch: %v", err)
	}

	if len(queries) != 2 {
		t.Fatalf("search queries = %d, want 2 (%v)", len(queries), queries)
	}
	for _, q := range queries {
		if !strings.Contains(q, "org%3Amschulkind-oss") && !strings.Contains(q, "org:mschulkind-oss") {
			t.Fatalf("query missing org:mschulkind-oss qualifier: %s", q)
		}
		if !strings.Contains(q, "repo%3Aacme%2Fwidget") && !strings.Contains(q, "repo:acme/widget") {
			t.Fatalf("query missing repo:acme/widget qualifier: %s", q)
		}
	}

	tk42, err := h.Index().FindTicketByExternalRef(Adapter, "mschulkind-oss/flapboard#42")
	if err != nil {
		t.Fatalf("FindTicket outgoing: %v", err)
	}
	if tk42.Project != "my-work" {
		t.Fatalf("outgoing Project = %q, want my-work", tk42.Project)
	}
	if tk42.ExternalRef.Direction != model.PRDirectionOutgoing {
		t.Fatalf("outgoing Direction = %q, want %q", tk42.ExternalRef.Direction, model.PRDirectionOutgoing)
	}
	if tk42.ExternalRef.HeadSHA != "sha42" {
		t.Fatalf("outgoing HeadSHA = %q, want sha42", tk42.ExternalRef.HeadSHA)
	}

	tk7, err := h.Index().FindTicketByExternalRef(Adapter, "acme/widget#7")
	if err != nil {
		t.Fatalf("FindTicket review_requested: %v", err)
	}
	if tk7.Project != "code-review" {
		t.Fatalf("review_requested Project = %q, want code-review", tk7.Project)
	}
	if tk7.ExternalRef.Direction != model.PRDirectionReviewRequested {
		t.Fatalf("review_requested Direction = %q, want %q", tk7.ExternalRef.Direction, model.PRDirectionReviewRequested)
	}

	if _, err := h.Index().FindTicketByExternalRef(Adapter, "other/repo#99"); err == nil {
		t.Fatal("expected out-of-allowlist PR other/repo#99 to be skipped")
	}
}

func TestSyncRetryAfterPausesForTheFullWindow(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		GitHubSync: config.GitHubOrgSyncConfig{
			PRDiscovery: config.GitHubPRDiscoveryConfig{
				Allowlist:    []string{"*"},
				PollInterval: "30s",
			},
		},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	calls := 0
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"search/issues?": func([]string) ([]byte, error) {
			calls++
			// 429 with Retry-After: 3600: GitHub says to stay away for an hour.
			return []byte("HTTP/1.1 429 Too Many Requests\r\nRetry-After: 3600\r\n\r\n{\"message\":\"rate limit\"}"), errors.New("gh api: exit status 1")
		},
	}}

	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return now }}
	s.runDue(context.Background(), map[string]string{})
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}

	// Still paused at +59m59s: the governor answers without touching the network.
	now = now.Add(59*time.Minute + 59*time.Second)
	s.runDue(context.Background(), map[string]string{})
	if calls != 1 {
		t.Fatalf("expected the full Retry-After pause at +59m59s, got calls = %d", calls)
	}

	// At +60m the pause ends and search is polled again.
	now = now.Add(time.Second)
	s.runDue(context.Background(), map[string]string{})
	if calls != 2 {
		t.Fatalf("expected poll after the pause, got calls = %d", calls)
	}
}

func TestSyncerFetchPRForTrackPRByURL(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", PullRequests: true}, "")
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/other/proj/pulls/55": func([]string) ([]byte, error) {
			return ok(`"p55"`, "", `{"number":55,"title":"Track me","body":"details","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/other/proj/pull/55","user":{"login":"bob"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"feat","sha":"sha55"},"base":{"ref":"main"}}`), nil
		},
		"repos/other/proj/commits/": func([]string) ([]byte, error) {
			return ok(`"c55"`, "", `{"check_runs":[{"status":"completed","conclusion":"success"}],"state":"success","total_count":1}`), nil
		},
		"repos/other/proj/pulls/55/reviews": func([]string) ([]byte, error) {
			return ok(`"rev55"`, "", `[]`), nil
		},
	}}
	s := &Syncer{Hub: h, Runner: r}
	tk, created, _, err := h.TrackPRByURL(
		context.Background(),
		"https://github.com/other/proj/pull/55",
		p.Slug,
		model.PRDirectionOutgoing,
		"matt",
		s,
	)
	if err != nil {
		t.Fatalf("TrackPRByURL: %v", err)
	}
	if !created {
		t.Fatal("expected created=true")
	}
	if tk.ExternalRef == nil || tk.ExternalRef.Direction != model.PRDirectionOutgoing || tk.ExternalRef.HeadSHA != "sha55" {
		t.Fatalf("unexpected ExternalRef: %+v", tk.ExternalRef)
	}
}

// publicRoadmapUpstream is a synthetic public roadmap source that counts upstream fetches.
type publicRoadmapUpstream struct {
	mu    sync.Mutex
	calls int
}

const publicRoadmapTestDoc = "# Roadmap\n\n## Now\n\n- Alpha: first item.\n"

func (u *publicRoadmapUpstream) Fetch(_ context.Context, _ hub.PublicRoadmapFetchRequest) (hub.PublicRoadmapFetchResult, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.calls++
	return hub.PublicRoadmapFetchResult{Content: []byte(publicRoadmapTestDoc), Revision: "rev1", ETag: `"v1"`, SourceURL: "https://github.com/o/r/blob/main/docs/roadmap.md"}, nil
}

func (u *publicRoadmapUpstream) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.calls
}

// writePublicRoadmapSharing opts slug into public roadmap retrieval (or leaves it opted out).
func writePublicRoadmapSharing(t *testing.T, h *hub.Hub, slug string, retrieve bool) {
	t.Helper()
	body := "repositories: [o/r]\nroadmap_source: o/r\npublic_roadmap:\n  enabled: true\n"
	if retrieve {
		body += "  retrieve: true\n"
	}
	if err := os.WriteFile(filepath.Join(h.Store().Root(), slug, store.SharingFileName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSyncProjectRetrievesPublicRoadmapWhenEnabled(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, PollInterval: "1h"}, "")
	writePublicRoadmapSharing(t, h, p.Slug, true)
	up := &publicRoadmapUpstream{}
	h.SetPublicRoadmapFetcher(up)
	s := &Syncer{Hub: h, Runner: fullRunner()}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if up.count() != 1 {
		t.Fatalf("public roadmap fetches = %d, want 1", up.count())
	}
}

func TestSyncProjectSkipsPublicRoadmapWhenOptedOut(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, PollInterval: "1h"}, "")
	writePublicRoadmapSharing(t, h, p.Slug, false)
	up := &publicRoadmapUpstream{}
	h.SetPublicRoadmapFetcher(up)
	s := &Syncer{Hub: h, Runner: fullRunner()}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if up.count() != 0 {
		t.Fatalf("public roadmap fetches = %d, want 0 for opted-out project", up.count())
	}
}

func TestSyncProjectKeepsDisabledGitHubSyncGuard(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: false, Repo: "o/r"}, "")
	writePublicRoadmapSharing(t, h, p.Slug, true)
	up := &publicRoadmapUpstream{}
	h.SetPublicRoadmapFetcher(up)
	s := &Syncer{Hub: h, Runner: fullRunner()}
	if err := s.SyncProject(context.Background(), p); err == nil {
		t.Fatal("SyncProject with github sync disabled must keep its error guard")
	}
	if up.count() != 0 {
		t.Fatalf("public roadmap fetches = %d, want 0", up.count())
	}
}

func TestRunDueRetrievesPublicRoadmapWithoutGitHubSync(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: false, Repo: "o/r"}, "")
	writePublicRoadmapSharing(t, h, p.Slug, true)
	up := &publicRoadmapUpstream{}
	h.SetPublicRoadmapFetcher(up)
	r := fullRunner()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return now }}
	warned := map[string]string{}
	s.runDue(context.Background(), warned)
	if up.count() != 1 {
		t.Fatalf("public roadmap fetches after first runDue = %d, want 1", up.count())
	}
	// The project's poll timer gates the next retrieval: no duplicate polling before nextAt.
	s.runDue(context.Background(), warned)
	if up.count() != 1 {
		t.Fatalf("public roadmap fetches before nextAt = %d, want 1", up.count())
	}
	if len(r.calls) != 0 {
		t.Fatalf("gh calls = %d, want 0 for a project with github sync disabled", len(r.calls))
	}
	now = now.Add(2 * config.DefaultGitHubOrgPollInterval)
	s.runDue(context.Background(), warned)
	if up.count() != 2 {
		t.Fatalf("public roadmap fetches after nextAt = %d, want 2", up.count())
	}
}

func TestRunDueSkipsOptedOutPublicRoadmap(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: false, Repo: "o/r"}, "")
	writePublicRoadmapSharing(t, h, p.Slug, false)
	up := &publicRoadmapUpstream{}
	h.SetPublicRoadmapFetcher(up)
	s := &Syncer{Hub: h, Runner: fullRunner()}
	s.runDue(context.Background(), map[string]string{})
	if up.count() != 0 {
		t.Fatalf("public roadmap fetches = %d, want 0 for opted-out project", up.count())
	}
}

func TestRunDueRetrievesPublicRoadmapWithGitHubSync(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, PollInterval: "1h"}, "")
	writePublicRoadmapSharing(t, h, p.Slug, true)
	up := &publicRoadmapUpstream{}
	h.SetPublicRoadmapFetcher(up)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: fullRunner(), Now: func() time.Time { return now }}
	warned := map[string]string{}
	s.runDue(context.Background(), warned)
	if up.count() != 1 {
		t.Fatalf("public roadmap fetches after first runDue = %d, want 1", up.count())
	}
	// The project's poll timer gates the next retrieval: no duplicate polling before nextAt.
	s.runDue(context.Background(), warned)
	if up.count() != 1 {
		t.Fatalf("public roadmap fetches before nextAt = %d, want 1", up.count())
	}
	now = now.Add(7 * 24 * time.Hour)
	s.runDue(context.Background(), warned)
	if up.count() != 2 {
		t.Fatalf("public roadmap fetches after nextAt = %d, want 2", up.count())
	}
}

func TestRunDuePollsTrackedPRWithoutAllowlistOrProjectSync(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "db")}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "backplane", DisplayName: "backplane"}); err != nil {
		t.Fatal(err)
	}

	// Create a kind: task ticket with an attached outgoing PR ref (matching create_pr outbox flow),
	// with NO sync.github on the project and NO pr_discovery.allowlist in config.
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "backplane",
		Actor:   "matt",
		Ref: model.ExternalRef{
			Adapter:   Adapter,
			Key:       "music-assistant/server#42",
			URL:       "https://github.com/music-assistant/server/pull/42",
			Kind:      "pr",
			State:     "open",
			HeadSHA:   "sha1",
			Direction: model.PRDirectionOutgoing,
		},
		Kind:       "task",
		Title:      "Fix music assistant sync",
		Provenance: "github:music-assistant/server",
		Trust:      model.TrustTrusted,
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}

	initEvs, err := idx.EventsSince(0, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var seqBefore int64
	if len(initEvs) > 0 {
		seqBefore = initEvs[len(initEvs)-1].Seq
	}

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	prState := "initial"
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/music-assistant/server/pulls/42/reviews": func([]string) ([]byte, error) {
			return ok(`"rev42"`, "", `[{"id":901,"state":"APPROVED","body":"LGTM!","html_url":"https://github.com/music-assistant/server/pull/42#pullrequestreview-901","user":{"login":"reviewer"},"submitted_at":"2026-12-19T11:55:00Z"}]`), nil
		},
		"repos/music-assistant/server/pulls/42/comments": func([]string) ([]byte, error) {
			return ok(`"prc42"`, "", `[{"id":801,"body":"Nit on line 12","html_url":"https://github.com/music-assistant/server/pull/42#discussion_r801","pull_request_url":"https://api.github.com/repos/music-assistant/server/pulls/42","path":"server/sync.py","line":12,"user":{"login":"reviewer"},"created_at":"2026-12-19T11:56:00Z"}]`), nil
		},
		"repos/music-assistant/server/issues/42/comments": func([]string) ([]byte, error) {
			return ok(`"ic42"`, "", `[{"id":701,"body":"Thanks for the PR!","html_url":"https://github.com/music-assistant/server/pull/42#issuecomment-701","issue_url":"https://api.github.com/repos/music-assistant/server/issues/42","user":{"login":"maintainer"},"created_at":"2026-12-19T11:57:00Z"}]`), nil
		},
		"repos/music-assistant/server/pulls/42": func(args []string) ([]byte, error) {
			switch prState {
			case "initial":
				return ok(`"pr42-v1"`, "", `{"number":42,"updated_at":"2026-12-19T11:58:00Z","title":"Fix music assistant sync","body":"details","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/music-assistant/server/pull/42","user":{"login":"matt"},"labels":[],"created_at":"2026-12-19T11:00:00Z","head":{"ref":"fix","sha":"sha2"},"base":{"ref":"main"}}`), nil
			case "304":
				if hasHeader(args, `If-None-Match: "pr42-v1"`) {
					return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), nil
				}
				return ok(`"pr42-v1"`, "", `{"number":42,"updated_at":"2026-12-19T11:58:00Z","title":"Fix music assistant sync","body":"details","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/music-assistant/server/pull/42","user":{"login":"matt"},"labels":[],"created_at":"2026-12-19T11:00:00Z","head":{"ref":"fix","sha":"sha2"},"base":{"ref":"main"}}`), nil
			default:
				return ok(`"pr42-v2"`, "", `{"number":42,"updated_at":"2026-12-19T12:35:00Z","title":"Fix music assistant sync","body":"details","state":"closed","draft":false,"merged_at":"2026-12-19T12:35:00Z","html_url":"https://github.com/music-assistant/server/pull/42","user":{"login":"matt"},"labels":[],"created_at":"2026-12-19T11:00:00Z","head":{"ref":"fix","sha":"sha2"},"base":{"ref":"main"}}`), nil
			}
		},
		"repos/music-assistant/server/commits/sha2/check-runs": func([]string) ([]byte, error) {
			return ok(`"cr42"`, "", `{"check_runs":[{"status":"completed","conclusion":"success"}]}`), nil
		},
		"repos/music-assistant/server/commits/sha2/status": func([]string) ([]byte, error) {
			return ok(`"st42"`, "", `{"state":"success","total_count":1}`), nil
		},
	}}

	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return now }}
	warned := map[string]string{}
	s.runDue(context.Background(), warned)

	got, comments, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	if got.ExternalRef == nil {
		t.Fatal("expected ExternalRef")
	}
	if got.ExternalRef.HeadSHA != "sha2" {
		t.Fatalf("HeadSHA = %q, want sha2", got.ExternalRef.HeadSHA)
	}
	if got.ExternalRef.Direction != model.PRDirectionOutgoing {
		t.Fatalf("Direction = %q, want %q", got.ExternalRef.Direction, model.PRDirectionOutgoing)
	}
	if got.Context["ci_status"] != "success" {
		t.Fatalf("ci_status = %q, want success", got.Context["ci_status"])
	}
	if got.Context["review_decision"] != "approved" {
		t.Fatalf("review_decision = %q, want approved", got.Context["review_decision"])
	}
	if len(comments) != 3 {
		t.Fatalf("comments len = %d, want 3 (review body, inline review comment, issue comment): %+v", len(comments), comments)
	}
	var sawInline, sawIssue, sawReview bool
	for _, c := range comments {
		switch {
		case c.ExternalID == "pr-comment:801":
			sawInline = true
			if c.SourceRef != "server/sync.py:12" {
				t.Fatalf("inline comment SourceRef = %q, want server/sync.py:12", c.SourceRef)
			}
		case c.ExternalID == "701":
			sawIssue = true
		case c.ExternalID == "pr-review:901":
			sawReview = true
		}
	}
	if !sawInline || !sawIssue || !sawReview {
		t.Fatalf("missing expected comments: inline=%v issue=%v review=%v", sawInline, sawIssue, sawReview)
	}

	evs, err := idx.EventsSince(seqBefore, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	seqAfterFirst := seqBefore
	if len(evs) > 0 {
		seqAfterFirst = evs[len(evs)-1].Seq
	}
	var sawTicketUpdated, sawCommentCreated bool
	for _, ev := range evs {
		if ev.Type == "ticket.updated" && ev.TicketID == tk.ID {
			sawTicketUpdated = true
		}
		if ev.Type == "comment.created" && ev.TicketID == tk.ID {
			sawCommentCreated = true
		}
	}
	if !sawTicketUpdated || !sawCommentCreated {
		t.Fatalf("expected ticket.updated and comment.created events, got %+v", evs)
	}

	// Second poll with 304 Not Modified before commentsSweepEvery should NOT re-fetch comments.
	prState = "304"
	now = now.Add(60 * time.Second)
	s.runDue(context.Background(), warned)
	if len(r.callsTo("repos/music-assistant/server/issues/42/comments")) != 1 {
		t.Fatalf("expected issue comments not to be re-fetched on 304 before sweep, calls=%d", len(r.callsTo("repos/music-assistant/server/issues/42/comments")))
	}
	if len(r.callsTo("repos/music-assistant/server/pulls/42/comments")) != 1 {
		t.Fatalf("expected pull comments not to be re-fetched on 304 before sweep, calls=%d", len(r.callsTo("repos/music-assistant/server/pulls/42/comments")))
	}

	// Third poll after advancing past adaptive interval & merged_at set updates ExternalRef.State to merged.
	prState = "merged"
	now = now.Add(35 * time.Minute)
	s.runDue(context.Background(), warned)
	gotMerged, _, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if gotMerged.ExternalRef.State != "merged" {
		t.Fatalf("ExternalRef.State = %q, want merged", gotMerged.ExternalRef.State)
	}
	evsMerged, err := idx.EventsSince(seqAfterFirst, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var sawMergedEvent bool
	for _, ev := range evsMerged {
		if ev.Type == "ticket.updated" && ev.TicketID == tk.ID {
			sawMergedEvent = true
		}
	}
	if !sawMergedEvent {
		t.Fatalf("expected ticket.updated event on merge, got %+v", evsMerged)
	}
}

func TestRunDueTrackedPRSkipsTerminalAndCoveredRepos(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "db")}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	// Project with pull_requests: true (covered for PRs)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "covered", DisplayName: "covered", Repo: "o/covered"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateProject("covered", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{GitHub: &model.GitHubSyncConfig{Enabled: true, Repo: "o/covered", PullRequests: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Project with issues: true, pull_requests: false (NOT covered for PRs)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "issuesonly", DisplayName: "issuesonly", Repo: "o/issuesonly"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateProject("issuesonly", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{GitHub: &model.GitHubSyncConfig{Enabled: true, Repo: "o/issuesonly", Issues: true, PullRequests: false}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Project with no sync
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "plain", DisplayName: "plain"}); err != nil {
		t.Fatal(err)
	}

	// 1. Covered repo PR: should NOT be polled via /pulls/10
	if _, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "covered", Actor: "matt", Kind: "pr", Title: "Covered PR",
		Ref: model.ExternalRef{Adapter: Adapter, Key: "o/covered#10", Kind: "pr", State: "open"},
	}); err != nil {
		t.Fatal(err)
	}
	// 2. Issues-only repo PR: SHOULD be polled via /pulls/20
	if _, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "issuesonly", Actor: "matt", Kind: "pr", Title: "IssuesOnly PR",
		Ref: model.ExternalRef{Adapter: Adapter, Key: "o/issuesonly#20", Kind: "pr", State: "open"},
	}); err != nil {
		t.Fatal(err)
	}
	// 3. Terminal PRs in plain project: should NOT be polled
	for i, status := range []string{"resolved", "closed", "wontfix"} {
		if _, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
			Project: "plain", Actor: "matt", Kind: "pr", Title: "Terminal PR", Status: status,
			Ref: model.ExternalRef{Adapter: Adapter, Key: fmt.Sprintf("o/term#%d", 30+i), Kind: "pr", State: "closed"},
		}); err != nil {
			t.Fatal(err)
		}
	}

	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/covered/pulls?": func([]string) ([]byte, error) {
			return ok(`"cov-p"`, "", `[]`), nil
		},
		"repos/o/covered/issues/comments": func([]string) ([]byte, error) {
			return ok(`"cov-ic"`, "", `[]`), nil
		},
		"repos/o/covered/pulls/comments": func([]string) ([]byte, error) {
			return ok(`"cov-prc"`, "", `[]`), nil
		},
		"repos/o/issuesonly/issues?": func([]string) ([]byte, error) {
			return ok(`"io-i"`, "", `[]`), nil
		},
		"repos/o/issuesonly/issues/comments": func([]string) ([]byte, error) {
			return ok(`"io-ic"`, "", `[]`), nil
		},
		"repos/o/issuesonly/pulls/20/reviews": func([]string) ([]byte, error) {
			return ok(`"io-rev"`, "", `[]`), nil
		},
		"repos/o/issuesonly/pulls/20/comments": func([]string) ([]byte, error) {
			return ok(`"io-prc"`, "", `[]`), nil
		},
		"repos/o/issuesonly/issues/20/comments": func([]string) ([]byte, error) {
			return ok(`"io-ic20"`, "", `[]`), nil
		},
		"repos/o/issuesonly/pulls/20": func([]string) ([]byte, error) {
			return ok(`"io-p20"`, "", `{"number":20,"updated_at":"2026-12-19T12:00:00Z","title":"IssuesOnly PR","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/o/issuesonly/pull/20","user":{"login":"matt"},"created_at":"2026-12-19T11:00:00Z","head":{"ref":"f","sha":"sha20"},"base":{"ref":"main"}}`), nil
		},
		"repos/o/issuesonly/commits/sha20/": func([]string) ([]byte, error) {
			return ok(`"io-ci"`, "", `{"check_runs":[],"state":"success","total_count":0}`), nil
		},
	}}

	s := &Syncer{Hub: h, Runner: r}
	s.runDue(context.Background(), map[string]string{})

	exactCalls := func(path string) int {
		r.mu.Lock()
		defer r.mu.Unlock()
		n := 0
		for _, c := range r.calls {
			if c[len(c)-1] == path {
				n++
			}
		}
		return n
	}

	if n := exactCalls("repos/o/covered/pulls/10"); n != 0 {
		t.Fatalf("covered repo PR should not be double-polled, got %d calls", n)
	}
	if n := exactCalls("repos/o/issuesonly/pulls/20"); n != 1 {
		t.Fatalf("issues-only repo PR should be polled once, got %d calls", n)
	}
	if n := len(r.callsTo("repos/o/term/")); n != 0 {
		t.Fatalf("terminal PRs should not be polled, got %d calls", n)
	}
}

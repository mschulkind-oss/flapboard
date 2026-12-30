package github

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// ghFakeRunner answers gh calls like ExecRunner does: a non-zero exit becomes a RunError
// with the same "gh <args>: <err>: <stderr>" text, and a 304 is reported as exit status 1
// with its headers on stdout. Routing is by the longest matching endpoint prefix.
type ghFakeRunner struct {
	fakeRunner
}

func (f *ghFakeRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	out, err := f.fakeRunner.Run(ctx, args...)
	if err != nil && !strings.HasPrefix(err.Error(), "unexpected gh call") {
		return out, newRunError(args, err, "", out)
	}
	return out, err
}

func TestRunErrorKeepsExecRunnerTextAndReadsStatusStructurally(t *testing.T) {
	args := []string{"api", "-X", "PUT", "repos/o/r/pulls/409/merge", "-f", "sha=abc"}
	err := newRunError(args, errors.New("exit status 1"), "gh: Head branch was modified (HTTP 422)", nil)
	want := "gh api -X PUT repos/o/r/pulls/409/merge -f sha=abc: exit status 1: gh: Head branch was modified (HTTP 422)"
	if err.Error() != want {
		t.Fatalf("error text = %q, want %q", err.Error(), want)
	}
	// PR #409 in the args must not read as a 409 conflict.
	if isStaleSHAError(newRunError(args, errors.New("exit status 1"), "", nil)) {
		t.Fatal("status 409 inferred from argument text")
	}
	if httpStatus(newRunError(args, errors.New("exit status 1"), "", nil)) != 0 {
		t.Fatal("no reported status must read as 0")
	}
	// A real 409 is still recognized, from gh's status line.
	stale := newRunError(args, errors.New("exit status 1"), "", []byte("HTTP/2.0 409 Conflict\r\n\r\n"))
	if !isStaleSHAError(stale) {
		t.Fatal("HTTP 409 response not recognized as stale SHA")
	}
	if got := httpStatus(fmt.Errorf("wrapped: %w", stale)); got != 409 {
		t.Fatalf("wrapped status = %d, want 409", got)
	}
	// A plain error that merely mentions 409 is not a status.
	if isStaleSHAError(errors.New("gh api repos/o/r/pulls/409/reviews: boom")) {
		t.Fatal("plain error text must not drive status detection")
	}
	// PR #304 with a 304 answer on stdout is a 304, not something to fail on.
	healthy := newRunError([]string{"api", "repos/o/r/pulls/304/reviews"}, errors.New("exit status 1"), "", []byte("HTTP/2.0 304 Not Modified\r\n\r\n"))
	if httpStatus(healthy) != 304 {
		t.Fatalf("304 status = %d", httpStatus(healthy))
	}
}

func TestExecRunnerTimesOutWithoutParentDeadline(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "gh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := ghCommandTimeout
	ghCommandTimeout = 200 * time.Millisecond
	t.Cleanup(func() { ghCommandTimeout = old })

	start := time.Now()
	_, err := ExecRunner{}.Run(context.Background(), "api", "repos/o/r/pulls/304")
	if err == nil {
		t.Fatal("hung gh must fail")
	}
	if el := time.Since(start); el > 10*time.Second {
		t.Fatalf("command not bounded by timeout, took %v", el)
	}
	if !strings.HasPrefix(err.Error(), "gh api repos/o/r/pulls/304: ") {
		t.Fatalf("error lost ExecRunner wrapper: %v", err)
	}
}

func TestCIAndReviewsWalkEveryPage(t *testing.T) {
	r := &ghFakeRunner{fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/commits/sha/check-runs": func(a []string) ([]byte, error) {
			if strings.HasSuffix(a[len(a)-1], "&page=2") {
				return ok(`"p2"`, "", `{"check_runs":[{"name":"ci","status":"completed","conclusion":"failure"}]}`), nil
			}
			return ok(`"p1"`, `<https://x/next>; rel="next"`, `{"check_runs":[{"name":"lint","status":"completed","conclusion":"success"}]}`), nil
		},
		"repos/o/r/commits/sha/status": func([]string) ([]byte, error) {
			return ok(`"st"`, "", `{"state":"success","total_count":0,"statuses":[]}`), nil
		},
		"repos/o/r/pulls/7/reviews": func(a []string) ([]byte, error) {
			if strings.HasSuffix(a[len(a)-1], "&page=2") {
				return ok(`"r2"`, "", `[{"id":2,"state":"CHANGES_REQUESTED","user":{"login":"bob"}}]`), nil
			}
			return ok(`"r1"`, `<https://x/next>; rel="next"`, `[{"id":1,"state":"APPROVED","user":{"login":"ann"}}]`), nil
		},
	}}}
	s := &Syncer{Runner: r}
	ci, _, err := s.ciStatus(context.Background(), "o/r", "sha", nil)
	if err != nil || ci != "failure" {
		t.Fatalf("ciStatus = %q, %v; page 2 failure must count", ci, err)
	}
	dec, _, err := s.reviewDecision(context.Background(), "o/r", 7, nil)
	if err != nil || dec != "changes_requested" {
		t.Fatalf("reviewDecision = %q, %v; page 2 review must count", dec, err)
	}
}

func TestGovernorHealthy304LeavesLastErrorAlone(t *testing.T) {
	g := &Governor{}
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	g.after(resourceCore, []byte("HTTP/2.0 200 OK\r\nX-Ratelimit-Limit: 5000\r\nX-Ratelimit-Remaining: 4000\r\n\r\n{}"), nil, now)
	g.after(resourceCore, []byte("HTTP/2.0 500 Oops\r\n\r\n"), errors.New("exit status 1"), now)
	before := g.lastErr
	if before == "" {
		t.Fatal("a real failure must be recorded")
	}
	g.after(resourceCore, []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1"), now.Add(time.Second))
	if g.lastErr != before {
		t.Fatalf("healthy 304 overwrote LastError: %q", g.lastErr)
	}
}

func TestGovernorConditionalFloorNeverAbovePaidFloor(t *testing.T) {
	for limit := 1; limit <= 300; limit++ {
		for remaining := 0; remaining <= limit; remaining++ {
			g := &Governor{}
			now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
			q := g.quota(resourceSearch)
			q.limit, q.remaining, q.reset = limit, remaining, now.Add(time.Hour)
			paidErr := g.before(resourceSearch, false, now)
			condErr := g.before(resourceSearch, true, now)
			// A conditional request may only be blocked when a paid one would be too.
			if condErr != nil && paidErr == nil {
				t.Fatalf("limit=%d remaining=%d: conditional blocked but paid allowed", limit, remaining)
			}
		}
	}
}

// multiPRRunner serves a pulls listing that tests can change, and counts check-run fetches
// per commit SHA.
func multiPRRunner(listing *string, checks map[string]int, state map[string]string) *ghFakeRunner {
	return &ghFakeRunner{fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/issues":         func([]string) ([]byte, error) { return ok(`"i"`, "", "[]"), nil },
		"repos/o/r/pulls/comments": func([]string) ([]byte, error) { return ok(`"pc"`, "", "[]"), nil },
		"repos/o/r/pulls?":         func([]string) ([]byte, error) { return ok(`"l"`, "", *listing), nil },
		"repos/o/r/pulls/":         func([]string) ([]byte, error) { return ok(`"rv"`, "", "[]"), nil },
		"repos/o/r/commits/": func(a []string) ([]byte, error) {
			path := a[len(a)-1]
			if strings.Contains(path, "/status") {
				return ok(`"st"`, "", `{"state":"success","total_count":0,"statuses":[]}`), nil
			}
			sha := strings.Split(path, "/")[4]
			checks[sha]++
			return ok(`"ck"`, "", fmt.Sprintf(`{"check_runs":[{"name":"ci","status":"%s","conclusion":"%s"}]}`, state[sha], state[sha+"-conclusion"])), nil
		},
	}}}
}

func TestActiveRepoRechecksUnchangedPRWhenListingIs200(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", PullRequests: true}, "")
	listing := `[{"number":1,"updated_at":"t1","state":"open","head":{"sha":"a1"}},{"number":2,"updated_at":"t1","state":"open","head":{"sha":"b1"}}]`
	checks := map[string]int{}
	state := map[string]string{"a1": "in_progress", "b1": "in_progress"}
	r := multiPRRunner(&listing, checks, state)
	clock := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return clock }}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	// PR #1 stays unchanged while PR #2 gets a new head; the listing is a 200 each time.
	listing = `[{"number":1,"updated_at":"t1","state":"open","head":{"sha":"a1"}},{"number":2,"updated_at":"t2","state":"open","head":{"sha":"b2"}}]`
	state["a1-conclusion"] = "success"
	state["a1"] = "completed"
	clock = clock.Add(pendingRecheckEvery + time.Second)
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if checks["a1"] < 2 {
		t.Fatalf("unchanged PR #1 was not CI-rechecked on a 200 listing: checks=%v", checks)
	}
	if checks["b2"] == 0 {
		t.Fatalf("updated PR #2 was not fetched: checks=%v", checks)
	}
}

func TestClosedPRsAndSupersededSHAsAreEvicted(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", PullRequests: true}, "")
	listing := `[{"number":1,"updated_at":"t1","state":"open","head":{"sha":"live1"}}]`
	checks := map[string]int{}
	r := multiPRRunner(&listing, checks, map[string]string{"live1": "completed", "live1-conclusion": "success"})
	clock := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return clock }}
	st := s.state(p.Slug)
	st.mu.Lock()
	st.prSeen = map[int]*prTrack{}
	st.etags = map[string]string{}
	st.bodies = map[string][]byte{}
	for i := 0; i < 2000; i++ { // churn: many closed PRs and superseded SHAs
		n := 1000 + i
		st.prSeen[n] = &prTrack{updatedAt: "old", ci: "success", checkedAt: clock}
		st.etags[fmt.Sprintf("repos/o/r/pulls/%d/reviews?per_page=100", n)] = "e"
		st.bodies[fmt.Sprintf("reviews:repos/o/r/pulls/%d", n)] = []byte("[]")
		st.etags[fmt.Sprintf("repos/o/r/commits/old%d/check-runs?per_page=100", i)] = "e"
		st.bodies[fmt.Sprintf("checks:repos/o/r/commits/old%d", i)] = []byte("[]")
	}
	st.mu.Unlock()
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.prSeen) > 2 {
		t.Fatalf("closed PRs kept in prSeen: %d", len(st.prSeen))
	}
	churned := func(k string) bool {
		if strings.Contains(k, "/commits/old") || strings.Contains(k, ":repos/o/r/commits/old") {
			return true
		}
		if i := strings.Index(k, "/pulls/"); i >= 0 {
			digits := k[i+len("/pulls/"):]
			if j := strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }); j >= 0 {
				digits = digits[:j]
			}
			n, _ := strconv.Atoi(digits)
			return n >= 1000
		}
		return false
	}
	for k := range st.etags {
		if churned(k) {
			t.Fatalf("superseded or closed etag kept: %s", k)
		}
	}
	for k := range st.bodies {
		if churned(k) {
			t.Fatalf("superseded body kept: %s", k)
		}
	}
	if len(st.bodies) > 4 || len(st.etags) > 8 {
		t.Fatalf("caches not bounded after churn: bodies=%d etags=%d", len(st.bodies), len(st.etags))
	}
}

// A repeat cycle where page 1 answers 304 must still see a change on page 2: each page is
// revalidated with its own ETag rather than replayed from page 1's validator.
func TestRepeatCycleRevalidatesLaterPagesWhenPageOneIs304(t *testing.T) {
	page2Conclusion := "success"
	r := &ghFakeRunner{fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/commits/sha/check-runs": func(a []string) ([]byte, error) {
			if strings.HasSuffix(a[len(a)-1], "&page=2") {
				etag := `"p2-` + page2Conclusion + `"`
				if hasHeader(a, "If-None-Match: "+etag) {
					return []byte("HTTP/2.0 304 Not Modified\r\nEtag: " + etag + "\r\n\r\n"), errors.New("exit status 1")
				}
				body := fmt.Sprintf(`{"check_runs":[{"name":"ci","status":"completed","conclusion":"%s"}]}`, page2Conclusion)
				return ok(etag, "", body), nil
			}
			if hasHeader(a, `If-None-Match: "p1"`) {
				return []byte("HTTP/2.0 304 Not Modified\r\nEtag: \"p1\"\r\n\r\n"), errors.New("exit status 1")
			}
			return ok(`"p1"`, `<https://x/next>; rel="next"`, `{"check_runs":[{"name":"lint","status":"completed","conclusion":"success"}]}`), nil
		},
		"repos/o/r/commits/sha/status": func([]string) ([]byte, error) {
			return ok(`"st"`, "", `{"state":"success","total_count":0,"statuses":[]}`), nil
		},
	}}}
	s := &Syncer{Runner: r}
	st := &projectState{}
	ci, _, err := s.ciStatus(context.Background(), "o/r", "sha", st)
	if err != nil || ci != "success" {
		t.Fatalf("first cycle ciStatus = %q, %v; want success", ci, err)
	}
	page2Conclusion = "failure"
	ci, _, err = s.ciStatus(context.Background(), "o/r", "sha", st)
	if err != nil || ci != "failure" {
		t.Fatalf("repeat cycle ciStatus = %q, %v; page 2 change behind a page-1 304 must count", ci, err)
	}
}

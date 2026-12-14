package github

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func rlHeaders(limit, remaining int, reset time.Time) string {
	return fmt.Sprintf("X-Ratelimit-Limit: %d\r\nX-Ratelimit-Remaining: %d\r\nX-Ratelimit-Reset: %d\r\nX-Ratelimit-Resource: core\r\n", limit, remaining, reset.Unix())
}

func TestAdaptiveIntervalSlowsQuietReposAndRespectsConfiguredBase(t *testing.T) {
	base := time.Minute
	cases := []struct {
		quiet int
		want  time.Duration
	}{
		{0, time.Minute}, {1, 2 * time.Minute}, {2, 3 * time.Minute}, {4, 5 * time.Minute}, {40, 5 * time.Minute},
	}
	for _, c := range cases {
		if got := adaptiveInterval(base, c.quiet); got != c.want {
			t.Errorf("adaptiveInterval(1m, %d) = %v, want %v", c.quiet, got, c.want)
		}
	}
	if got := adaptiveInterval(10*time.Minute, 5); got != 10*time.Minute {
		t.Errorf("a configured base above the cap must be kept, got %v", got)
	}
}

func TestGovernorKeepsReserveForOtherUsersButLetsConditionalRequestsThrough(t *testing.T) {
	g := &Governor{}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	reset := now.Add(30 * time.Minute)
	out := []byte("HTTP/2.0 200 OK\r\n" + rlHeaders(5000, 900, reset) + "\r\n[]")
	g.after(resourceCore, out, nil, now)

	if err := g.before(resourceCore, false, now); err == nil {
		t.Fatal("a paid request below the 20% reserve must be refused")
	} else {
		var rl *rateLimitError
		if !errors.As(err, &rl) || rl.retryAfter != 30*time.Minute {
			t.Fatalf("want a rate-limit error pausing until reset, got %v", err)
		}
	}
	if err := g.before(resourceCore, true, now); err != nil {
		t.Fatalf("a conditional request is free on 304 and must still be allowed: %v", err)
	}

	g.after(resourceCore, []byte("HTTP/2.0 200 OK\r\n"+rlHeaders(5000, 10, reset)+"\r\n[]"), nil, now)
	if err := g.before(resourceCore, true, now); err == nil {
		t.Fatal("even conditional requests stop when the quota is nearly gone")
	}
	if err := g.before(resourceCore, false, reset.Add(time.Second)); err != nil {
		t.Fatalf("after the window resets requests flow again: %v", err)
	}
}

func TestGovernorSearchQuotaIsSeparateFromCore(t *testing.T) {
	g := &Governor{}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	g.after(resourceSearch, []byte("HTTP/2.0 200 OK\r\nX-Ratelimit-Limit: 30\r\nX-Ratelimit-Remaining: 2\r\nX-Ratelimit-Reset: "+fmt.Sprint(now.Add(time.Minute).Unix())+"\r\nX-Ratelimit-Resource: search\r\n\r\n{}"), nil, now)
	if err := g.before(resourceSearch, false, now); err == nil {
		t.Fatal("search below its own reserve must pause")
	}
	if err := g.before(resourceCore, false, now); err != nil {
		t.Fatalf("core must be unaffected by a search shortfall: %v", err)
	}
}

// TestPrimaryLimitWithoutRetryAfterPausesUntilReset reproduces the production incident: the
// hourly limit answers 403 with x-ratelimit-remaining: 0 and no Retry-After, which the
// poller used to treat as an ordinary error and retry every minute for hours.
func TestPrimaryLimitWithoutRetryAfterPausesUntilReset(t *testing.T) {
	h, _ := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true}, "")
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	reset := now.Add(20 * time.Minute)
	calls := 0
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/issues?": func([]string) ([]byte, error) {
			calls++
			return []byte("HTTP/2.0 403 Forbidden\r\n" + rlHeaders(5000, 0, reset) + "\r\n{\"message\":\"API rate limit exceeded\"}"),
				errors.New("gh: API rate limit exceeded (HTTP 403)")
		},
	}}
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return now }}

	s.runDue(context.Background(), map[string]string{})
	if calls != 1 {
		t.Fatalf("first poll calls = %d, want 1", calls)
	}
	// Walk the clock minute by minute up to just before reset: the network must stay quiet.
	start := now
	for m := 1; m < 20; m++ {
		now = start.Add(time.Duration(m) * time.Minute)
		s.runDue(context.Background(), map[string]string{})
	}
	if calls != 1 {
		t.Fatalf("calls while limited = %d, want 1 (no retry until the quota resets)", calls)
	}
	if st := s.governor().Snapshot(now); !st.Limited() || !strings.Contains(st.PauseReason, "quota exhausted") {
		t.Fatalf("snapshot should report the pause, got %+v", st)
	}

	now = reset.Add(time.Second)
	s.runDue(context.Background(), map[string]string{})
	if calls != 2 {
		t.Fatalf("calls after reset = %d, want 2", calls)
	}
}

func TestRateLimitMessageWithoutHeadersStillPauses(t *testing.T) {
	g := &Governor{}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	g.after(resourceCore, nil, errors.New("gh: API rate limit exceeded for user ID 1 (HTTP 403)"), now)
	err := g.before(resourceCore, true, now.Add(time.Minute))
	var rl *rateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("expected a pause from the message alone, got %v", err)
	}
}

func TestQuietRepoBacksOffAndActivityResetsIt(t *testing.T) {
	h, _ := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true}, "")
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	changed := false
	polls := 0
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/issues/comments": func([]string) ([]byte, error) { return ok(`"c"`, "", "[]"), nil },
		"repos/o/r/issues?": func(a []string) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			polls++
			if !changed && hasHeader(a, `If-None-Match: "i1"`) {
				return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1")
			}
			if changed {
				return ok(`"i2"`, "", `[]`), nil
			}
			return ok(`"i1"`, "", `[]`), nil
		},
	}}
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return now }}
	tick := func() { s.runDue(context.Background(), map[string]string{}) }

	tick() // first poll: 200, active
	if got := s.state("proj").quiet; got != 0 {
		t.Fatalf("quiet after a changed poll = %d", got)
	}
	var gaps []time.Duration
	last := now
	for i := 0; i < 5; i++ {
		before := polls
		for polls == before {
			now = now.Add(10 * time.Second)
			tick()
		}
		gaps = append(gaps, now.Sub(last).Round(10*time.Second))
		last = now
	}
	if gaps[len(gaps)-1] < 4*time.Minute || gaps[len(gaps)-1] > 5*time.Minute+10*time.Second {
		t.Fatalf("an idle repo should settle at about 5m between polls, gaps = %v", gaps)
	}
	mu.Lock()
	changed = true
	mu.Unlock()
	before := polls
	for i := 0; i < 100 && polls == before; i++ { // next poll after activity
		now = now.Add(10 * time.Second)
		tick()
	}
	if polls == before {
		t.Fatal("repo never polled again")
	}
	if got := s.state("proj").quiet; got != 0 {
		t.Fatalf("activity must reset the back-off, quiet = %d", got)
	}
}

func prRunnerWithCI(settled *bool, reviewCalls, ciCalls *int, conditionalCI *int) *fakeRunner {
	return &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/issues/comments": func([]string) ([]byte, error) { return ok(`"c"`, "", "[]"), nil },
		"repos/o/r/pulls/comments":  func([]string) ([]byte, error) { return ok(`"pc"`, "", "[]"), nil },
		"repos/o/r/pulls?": func(a []string) ([]byte, error) {
			if hasHeader(a, `If-None-Match: "p1"`) {
				return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1")
			}
			return ok(`"p1"`, "", pullsJSON), nil
		},
		"repos/o/r/commits/abc/check-runs": func(a []string) ([]byte, error) {
			*ciCalls++
			if hasHeader(a, `If-None-Match: "ck"`) {
				*conditionalCI++
				return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1")
			}
			if *settled {
				return ok(`"ck"`, "", `{"check_runs":[{"status":"completed","conclusion":"success"}]}`), nil
			}
			return ok(`"ck0"`, "", `{"check_runs":[{"status":"in_progress"}]}`), nil
		},
		"repos/o/r/commits/abc/status": func([]string) ([]byte, error) {
			return ok(`"st"`, "", `{"state":"success","total_count":0}`), nil
		},
		"repos/o/r/pulls/3/reviews": func([]string) ([]byte, error) {
			*reviewCalls++
			return ok(`"rv"`, "", `[]`), nil
		},
	}}
}

func TestSettledPRIsNotRecheckedEveryCycleAndRecheckIsConditional(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", PullRequests: true}, "")
	settled := true
	var reviewCalls, ciCalls, condCI int
	r := prRunnerWithCI(&settled, &reviewCalls, &ciCalls, &condCI)
	clock := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return clock }}

	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if ciCalls != 1 {
		t.Fatalf("first pass ci calls = %d, want 1", ciCalls)
	}
	firstReviews := reviewCalls
	// Many 304 cycles inside the settled window cost no CI or review calls at all.
	for i := 0; i < 10; i++ {
		clock = clock.Add(time.Minute)
		if err := s.SyncProject(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	if ciCalls != 1 || reviewCalls != firstReviews {
		t.Fatalf("settled PR rechecked too eagerly: ci=%d reviews=%d", ciCalls, reviewCalls)
	}
	// After the safety-net interval the recheck happens, but conditionally (free on 304).
	clock = clock.Add(settledRecheckEvery)
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if ciCalls != 2 || condCI != 1 {
		t.Fatalf("safety-net recheck should send If-None-Match: ci=%d conditional=%d", ciCalls, condCI)
	}
	tk, _ := h.Index().FindTicketByExternalRef("github", "o/r#3")
	if tk.Context["ci_status"] != "success" {
		t.Fatalf("cached body must still yield the status, got %v", tk.Context)
	}
}

func TestPendingPRIsRecheckedSoonerThanSettled(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", PullRequests: true}, "")
	settled := false
	var reviewCalls, ciCalls, condCI int
	r := prRunnerWithCI(&settled, &reviewCalls, &ciCalls, &condCI)
	clock := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return clock }}
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(pendingRecheckEvery - time.Second)
	_ = s.SyncProject(context.Background(), p)
	if ciCalls != 1 {
		t.Fatalf("recheck before %v: ci calls = %d", pendingRecheckEvery, ciCalls)
	}
	clock = clock.Add(time.Second)
	_ = s.SyncProject(context.Background(), p)
	if ciCalls != 2 {
		t.Fatalf("pending PR should be rechecked after %v, ci calls = %d", pendingRecheckEvery, ciCalls)
	}
}

func TestCommentEndpointsSweepPeriodicallyEvenWhenListingsAreUnchanged(t *testing.T) {
	h, p := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, PullRequests: true}, "")
	r := fullRunner()
	clock := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return clock }}
	for i := 0; i < 3; i++ {
		clock = clock.Add(time.Minute)
		if err := s.SyncProject(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(r.callsTo("repos/o/r/issues/comments")); n != 1 {
		t.Fatalf("comment calls inside the sweep window = %d, want 1", n)
	}
	clock = clock.Add(commentsSweepEvery)
	if err := s.SyncProject(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	cc := r.callsTo("repos/o/r/issues/comments")
	if len(cc) != 2 || !strings.Contains(cc[1][len(cc[1])-1], "&since=") {
		t.Fatalf("expected one sweep with a since watermark, got %v", cc)
	}
}

func TestSnapshotCountsPaidAndFreeRequests(t *testing.T) {
	g := &Governor{}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	reset := now.Add(40 * time.Minute)
	g.after(resourceCore, []byte("HTTP/2.0 200 OK\r\n"+rlHeaders(5000, 4000, reset)+"\r\n[]"), nil, now)
	g.after(resourceCore, []byte("HTTP/2.0 304 Not Modified\r\n"+rlHeaders(5000, 4000, reset)+"\r\n"), errors.New("exit status 1"), now)
	g.after(resourceCore, []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1"), now)
	st := g.Snapshot(now)
	if st.Limit != 5000 || st.Remaining != 4000 || st.PaidLastHour != 1 || st.FreeLastHour != 2 || st.Limited() {
		t.Fatalf("snapshot = %+v", st)
	}
	later := g.Snapshot(now.Add(2 * time.Hour))
	if later.PaidLastHour != 0 || later.FreeLastHour != 0 {
		t.Fatalf("counts must age out after an hour: %+v", later)
	}
}

// scaleRunner answers a whole org of repos the way GitHub does once ETags are warm: every
// conditional request is a free 304, and every other request spends quota.
type scaleRunner struct {
	mu    sync.Mutex
	repos []string
	paid  int
	free  int
}

func (r *scaleRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	path := args[len(args)-1]
	if isConditional(args) {
		r.free++
		return []byte("HTTP/2.0 304 Not Modified\r\n\r\n"), errors.New("exit status 1")
	}
	r.paid++
	switch {
	case strings.HasPrefix(path, "orgs/"):
		var items []string
		for _, repo := range r.repos {
			items = append(items, fmt.Sprintf(`{"full_name":%q,"archived":false}`, repo))
		}
		return ok(`"org"`, "", "["+strings.Join(items, ",")+"]"), nil
	case strings.Contains(path, "/pulls?"):
		var prs []string
		for n := 1; n <= 3; n++ {
			prs = append(prs, fmt.Sprintf(`{"number":%d,"title":"bump %d","body":"","state":"open","draft":false,"merged_at":null,"html_url":"https://github.com/x/y/pull/%d","updated_at":"2026-01-01T00:00:00Z","user":{"login":"dependabot[bot]"},"labels":[],"created_at":"2026-01-01T00:00:00Z","head":{"ref":"b","sha":"abc"},"base":{"ref":"main"}}`, n, n, n))
		}
		return ok(`"p"`, "", "["+strings.Join(prs, ",")+"]"), nil
	case strings.Contains(path, "/check-runs"):
		return ok(`"ck"`, "", `{"check_runs":[{"status":"completed","conclusion":"success"}]}`), nil
	case strings.Contains(path, "/status"):
		return ok(`"st"`, "", `{"state":"success","total_count":1}`), nil
	case strings.Contains(path, "/reviews"):
		return ok(`"rv"`, "", `[]`), nil
	}
	return ok(`"e"`, "", `[]`), nil
}

// TestFiftyRepoOrgStaysFarUnderTheHourlyQuota is the capacity check behind "good citizen
// by default": 50 repos with three settled Dependabot PRs each must spend a small fraction
// of GitHub's 5,000-requests-per-hour quota once warm, with no configuration.
func TestFiftyRepoOrgStaysFarUnderTheHourlyQuota(t *testing.T) {
	const nRepos = 50
	var repos []string
	for i := 0; i < nRepos; i++ {
		repos = append(repos, fmt.Sprintf("acme/repo%02d", i))
	}
	h, _ := newOrgTestHub(t, []config.GitHubOrgConfig{{Org: "acme"}})
	r := &scaleRunner{repos: repos}
	clock := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return clock }}
	tick := func(d time.Duration) {
		for end := clock.Add(d); clock.Before(end); {
			s.runDue(context.Background(), map[string]string{})
			clock = clock.Add(10 * time.Second)
		}
	}

	tick(time.Hour) // warm-up: the one-time full import plus ETag priming
	warmPaid := r.paid
	startPaid, startFree := r.paid, r.free
	tick(time.Hour)
	paid, free := r.paid-startPaid, r.free-startFree

	t.Logf("warm-up spent %d paid requests; steady state: %d paid + %d free per hour across %d repos", warmPaid, paid, free, nRepos)
	if limit := 5000 / 5; paid > limit {
		t.Fatalf("steady-state paid requests = %d per hour, want <= %d (20%% of the hourly quota)", paid, limit)
	}
	if free > 3000 {
		t.Fatalf("steady-state conditional requests = %d per hour, want <= 3000 (secondary-limit and runtime courtesy)", free)
	}
}

func TestPauseNoteExplainsWhatGitHubSaidAndWhatWasDecided(t *testing.T) {
	g := &Governor{}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	reset := now.Add(20 * time.Minute)
	out := []byte("HTTP/2.0 403 Forbidden\r\n" + rlHeaders(5000, 0, reset) + "\r\n{\"message\":\"API rate limit exceeded\"}")
	note := g.after(resourceCore, out, errors.New("exit status 1: gh: API rate limit exceeded (HTTP 403)"), now)
	for _, want := range []string{"PAUSED core", "12:20:00Z", "HTTP 403", "source=headers", "remaining=0/5000", "reset=12:20:00Z", "rate limit exceeded"} {
		if !strings.Contains(note, want) {
			t.Errorf("note missing %q:\n%s", want, note)
		}
	}
}

func TestHeaderlessLimitPauseDoublesOnRepeatedMissesAndResets(t *testing.T) {
	g := &Governor{}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	forbidden := []byte("HTTP/2.0 403 Forbidden\r\n\r\n{\"message\":\"API rate limit exceeded\"}")
	var got []time.Duration
	for i := 0; i < 4; i++ {
		note := g.after(resourceCore, forbidden, errors.New("exit status 1"), now)
		if !strings.Contains(note, "source=no reset header") {
			t.Fatalf("miss %d should say the pause is a guess: %s", i, note)
		}
		snap := g.Snapshot(now)
		until, _ := time.Parse(time.RFC3339, snap.PausedUntil)
		got = append(got, until.Sub(now))
		now = until.Add(time.Second) // pause ends; the next probe fails the same way
	}
	want := []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 40 * time.Minute}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("guessed pauses = %v, want %v", got, want)
		}
	}
	g.after(resourceCore, []byte("HTTP/2.0 200 OK\r\n"+rlHeaders(5000, 4000, now.Add(time.Hour))+"\r\n[]"), nil, now)
	note := g.after(resourceCore, forbidden, errors.New("exit status 1"), now)
	if !strings.Contains(note, "(5m0s)") {
		t.Fatalf("a success must reset the escalation back to 5m: %s", note)
	}
}

func TestResumeIsAnnouncedOnceWhenPauseEnds(t *testing.T) {
	g := &Governor{}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	g.after(resourceCore, []byte("HTTP/2.0 429 Too Many Requests\r\nRetry-After: 60\r\n\r\n{}"), errors.New("exit status 1"), now)
	if note := g.resumed(resourceCore, now.Add(30*time.Second)); note != "" {
		t.Fatalf("still paused, got %q", note)
	}
	if note := g.resumed(resourceCore, now.Add(61*time.Second)); !strings.Contains(note, "RESUMED core") {
		t.Fatalf("want a resume note, got %q", note)
	}
	if note := g.resumed(resourceCore, now.Add(62*time.Second)); note != "" {
		t.Fatalf("resume must be announced once, got %q", note)
	}
}

func TestPausedPollerLogsOncePerPauseNotOncePerRepoPerTick(t *testing.T) {
	h, _ := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true}, "")
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/issues?": func([]string) ([]byte, error) {
			return []byte("HTTP/2.0 403 Forbidden\r\n" + rlHeaders(5000, 0, now.Add(30*time.Minute)) + "\r\n{}"), errors.New("exit status 1")
		},
	}}
	var buf strings.Builder
	s := &Syncer{Hub: h, Runner: r, Logger: log.New(&buf, "", 0), Now: func() time.Time { return now }}
	for i := 0; i < 29; i++ { // still inside the 30-minute pause
		s.runDue(context.Background(), map[string]string{})
		now = now.Add(time.Minute)
	}
	out := buf.String()
	if n := strings.Count(out, "PAUSED core"); n != 1 {
		t.Fatalf("PAUSED lines = %d, want 1:\n%s", n, out)
	}
	if n := strings.Count(out, "rate-limited"); n > 1 {
		t.Fatalf("repeated per-repo rate-limited lines = %d, want at most 1:\n%s", n, out)
	}
	now = now.Add(2 * time.Minute) // past the pause
	s.runDue(context.Background(), map[string]string{})
	if !strings.Contains(buf.String(), "RESUMED core") {
		t.Fatalf("missing resume line:\n%s", buf.String())
	}
}

func TestBudgetSummaryLineIsReadableFromTheJournal(t *testing.T) {
	h, _ := newHub(t, model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true}, "")
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: fullRunner(), Now: func() time.Time { return now }}
	if line := s.budgetSummary(now); !strings.Contains(line, "quota unknown") {
		t.Fatalf("before any headers: %s", line)
	}
	s.governor().after(resourceCore, []byte("HTTP/2.0 200 OK\r\n"+rlHeaders(5000, 4200, now.Add(40*time.Minute))+"\r\n[]"), nil, now)
	line := s.budgetSummary(now)
	for _, want := range []string{"1 paid + 0 free", "core quota 4200/5000 left", "resets 2026-12-14T12:40:00Z", "repos tracked"} {
		if !strings.Contains(line, want) {
			t.Errorf("summary missing %q: %s", want, line)
		}
	}
}

func TestSnapshotStatesWhatIsKnownAndWhatIsNot(t *testing.T) {
	g := &Governor{}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	st := g.Snapshot(now)
	if st.QuotaKnown || st.RequestsTotal != 0 || st.LastRequestAt != "" {
		t.Fatalf("fresh governor must report nothing known: %+v", st)
	}
	// A 200 with no rate-limit headers is a request, but leaves the quota unknown.
	g.after(resourceCore, []byte("HTTP/2.0 200 OK\r\n\r\n[]"), nil, now)
	st = g.Snapshot(now)
	if st.QuotaKnown || st.RequestsTotal != 1 || st.PaidLastHour != 1 || st.LastRequestAt == "" {
		t.Fatalf("headerless 200: %+v", st)
	}
	g.after(resourceCore, []byte("HTTP/2.0 200 OK\r\n"+rlHeaders(5000, 4000, now.Add(time.Hour))+"\r\n[]"), nil, now)
	if st = g.Snapshot(now); !st.QuotaKnown || st.Remaining != 4000 {
		t.Fatalf("headers seen: %+v", st)
	}
	g.after(resourceCore, nil, errors.New("exit status 4: boom"), now)
	if st = g.Snapshot(now); st.LastError == "" || st.LastErrorAt == "" {
		t.Fatalf("error must be recorded: %+v", st)
	}
}

func TestRunStampsAHeartbeatEvenWhenNothingIsRequested(t *testing.T) {
	pollerBeat.mu.Lock()
	pollerBeat.cycles = 0
	pollerBeat.mu.Unlock()
	s := &Syncer{}
	s.recordCycle()
	ps := pollerSnapshot()
	if ps.Cycles != 1 || ps.LastCycleAt == "" {
		t.Fatalf("heartbeat missing: %+v", ps)
	}
}

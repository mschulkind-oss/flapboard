// Package github polls GitHub Issues, Pull Requests and their comments through the host's
// authenticated `gh` CLI, mirrors them into opted-in Flapboard projects, and publishes
// approved outbound comments back to GitHub.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// Architecture and invariants: docs/reference/sidings-upstream-github-feedback/README.md

// Adapter is the external_ref.adapter value for GitHub-sourced tickets.
const Adapter = "github"

// DefaultActor attributes inbound sync writes.
const DefaultActor = "github-sync"

// Runner executes `gh` with args and returns stdout. Tests inject a fake.
type Runner interface {
	Run(ctx context.Context, args ...string) ([]byte, error)
}

// ExecRunner runs the real `gh` binary.
type ExecRunner struct{}

// Run implements Runner. On failure the returned error includes stderr, and stdout is
// still returned because `gh api -i` prints headers for 304 responses before exiting non-zero.
func (ExecRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	// The timeout applies even when ctx has no deadline, so a hung gh cannot stall a sync
	// cycle forever. A shorter deadline on ctx still wins.
	ctx, cancel := context.WithTimeout(ctx, ghCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", args...)
	// Kill only the direct child on timeout, and stop waiting for its pipes shortly after, so
	// a grandchild holding stdout cannot keep the call alive.
	cmd.WaitDelay = time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.Bytes(), newRunError(args, err, strings.TrimSpace(errb.String()), out.Bytes())
	}
	return out.Bytes(), nil
}

// ghCommandTimeout bounds one `gh` invocation. A variable so tests can shorten it.
var ghCommandTimeout = 2 * time.Minute

// RunError is the error ExecRunner returns when gh fails. Its text is the historical
// "gh <args>: <err>: <stderr>" form, but callers read the HTTP status from the typed
// fields (see httpStatus), never by searching the argument text.
type RunError struct {
	Args   []string
	Err    error
	Stderr string
	Stdout []byte
}

func newRunError(args []string, err error, stderr string, stdout []byte) *RunError {
	return &RunError{Args: args, Err: err, Stderr: stderr, Stdout: stdout}
}

// Error implements error.
func (e *RunError) Error() string {
	return fmt.Sprintf("gh %s: %v: %s", strings.Join(e.Args, " "), e.Err, e.Stderr)
}

// Unwrap exposes the underlying exec error.
func (e *RunError) Unwrap() error { return e.Err }

var ghStderrStatusRe = regexp.MustCompile(`\(HTTP (\d{3})\)`)

// httpStatus returns the HTTP status a failed gh call reported, or 0 when it reported none.
// The status comes from the response headers gh printed (`gh api -i` writes them to stdout,
// even for 304) or from gh's own "(HTTP nnn)" stderr line. Argument text is never consulted.
func httpStatus(err error) int {
	var re *RunError
	if !errors.As(err, &re) {
		return 0
	}
	if resp, perr := parseResponse(re.Stdout); perr == nil && resp.status > 0 {
		return resp.status
	}
	if m := ghStderrStatusRe.FindStringSubmatch(re.Stderr); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

// Syncer polls GitHub for opted-in projects.
type Syncer struct {
	Hub    *hub.Hub
	Runner Runner
	Logger *log.Logger
	Actor  string
	// Tick is how often Run re-evaluates which projects are due (default 1s).
	Tick time.Duration
	Now  func() time.Time
	// Gov tracks the GitHub quota. New wires the shared DefaultGovernor; a zero Syncer lazily
	// gets a private one.
	Gov *Governor

	mu       sync.Mutex
	projects map[string]*projectState
	orgs     map[string]*orgState
}

type orgState struct {
	mu              sync.Mutex
	etags           map[string]string
	repos           []string
	nextDiscoveryAt time.Time
}

type projectState struct {
	mu              sync.Mutex
	etags           map[string]string // endpoint -> last ETag of page 1
	since           string            // RFC3339 watermark for the issues/comments endpoint
	prCommentsSince string            // RFC3339 watermark for the pulls/comments endpoint
	// openPRs are the open pull requests seen on the last walked pulls listing. CI and review
	// state change without touching the PR's updated_at, so they are re-checked even when the
	// listing answers 304.
	openPRs map[int]ghPull
	nextAt  time.Time

	// quiet counts consecutive cycles in which nothing changed; it slows polling of an idle
	// repo (see adaptiveInterval).
	quiet int
	// commentsSweepAt is when the comment endpoints are next fetched even though no listing
	// changed (a safety net: commenting normally changes a listing's ETag).
	commentsSweepAt time.Time
	// prSeen tracks, per PR number, what the last full pass saw, so unchanged PRs cost no
	// API calls and CI/review rechecks are throttled.
	prSeen map[int]*prTrack
	// bodies caches the last 200 body per CI/review endpoint so a conditional request that
	// answers 304 (free) can reuse it; the matching ETag lives in etags.
	bodies map[string][]byte

	// Version-marker baseline (release-and-tag-watch-events §4.2). seenTagNames and
	// seenReleaseIDs are grow-only for versionBaselineRepo (lowercase owner/repo) and are only
	// meaningful while versionBaselineReady is true. See versions.go.
	versionBaselineRepo  string
	versionBaselineReady bool
	seenTagNames         map[string]bool
	seenReleaseIDs       map[int64]bool
}

// prTrack is the poller's memory of one open or recently seen pull request.
type prTrack struct {
	updatedAt string
	ci        string
	checkedAt time.Time
}

const (
	commentsSweepEvery = 30 * time.Minute
	// pendingRecheckEvery re-checks a PR whose CI has not finished.
	pendingRecheckEvery = 2 * time.Minute
	// settledRecheckEvery re-checks a PR whose CI is final: a new push changes the pulls
	// listing, so this is only a safety net.
	settledRecheckEvery = 30 * time.Minute
	// trackedPRPollInterval is the base poll interval for individually tracked GitHub PR
	// tickets whose repository is not already polled by project/org PR sync.
	trackedPRPollInterval = 60 * time.Second
)

var _ hub.PRFetcher = (*Syncer)(nil)

// New returns a Syncer using the real gh binary.
func New(h *hub.Hub, logger *log.Logger) *Syncer {
	return &Syncer{Hub: h, Runner: ExecRunner{}, Logger: logger, Gov: DefaultGovernor}
}

func (s *Syncer) logf(format string, args ...any) {
	if s.Logger != nil {
		s.Logger.Printf("github-sync: "+format, args...)
	}
}

func (s *Syncer) governor() *Governor {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Gov == nil {
		s.Gov = &Governor{}
	}
	return s.Gov
}

// run sends one gh api request through the quota governor. While GitHub is rate limiting
// the account, or the reserve for other users is reached, it returns a *rateLimitError
// without touching the network.
func (s *Syncer) run(ctx context.Context, args ...string) ([]byte, error) {
	g := s.governor()
	resource := resourceFor(args)
	now := s.now()
	if note := g.resumed(resource, now); note != "" {
		s.logf("%s", note)
	}
	if err := g.before(resource, isConditional(args), now); err != nil {
		return nil, err
	}
	out, err := s.Runner.Run(ctx, args...)
	if note := g.after(resource, out, err, s.now()); note != "" {
		s.logf("%s", note)
	}
	return out, err
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Syncer) actor() string {
	if s.Actor != "" {
		return s.Actor
	}
	return DefaultActor
}

func (s *Syncer) state(slug string) *projectState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.projects == nil {
		s.projects = map[string]*projectState{}
	}
	st := s.projects[slug]
	if st == nil {
		st = &projectState{etags: map[string]string{}}
		s.projects[slug] = st
	}
	return st
}

func (s *Syncer) orgState(org string) *orgState {
	key := strings.ToLower(strings.TrimSpace(org))
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.orgs == nil {
		s.orgs = map[string]*orgState{}
	}
	ost := s.orgs[key]
	if ost == nil {
		ost = &orgState{etags: map[string]string{}}
		s.orgs[key] = ost
	}
	return ost
}

// Run polls until ctx is cancelled. Each tick it reloads project.yaml so new opt-ins take
// effect without a restart; projects run sequentially in this one goroutine, so cycles for a
// project never overlap. Misconfigured projects are logged and skipped.
func (s *Syncer) Run(ctx context.Context) {
	tick := s.Tick
	if tick <= 0 {
		tick = time.Second
	}
	t := time.NewTicker(tick)
	defer t.Stop()
	warned := map[string]string{}
	var nextSummary time.Time
	pollerBeat.mu.Lock()
	pollerBeat.running, pollerBeat.started = true, s.now()
	pollerBeat.mu.Unlock()
	defer func() {
		pollerBeat.mu.Lock()
		pollerBeat.running = false
		pollerBeat.mu.Unlock()
	}()
	for {
		s.runDue(ctx, warned)
		s.recordCycle()
		if now := s.now(); !now.Before(nextSummary) {
			s.logf("%s", s.budgetSummary(now))
			nextSummary = now.Add(budgetSummaryEvery)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Syncer) runDue(ctx context.Context, warned map[string]string) {
	if s.Hub != nil {
		if _, err := s.Hub.PromoteQuarantinedTrustedTickets("", s.actor()); err != nil {
			s.logf("promote quarantined trusted tickets: %v", err)
		}
	}
	projects, err := s.Hub.Store().ListProjects()
	if err != nil {
		s.logf("list projects: %v", err)
		return
	}
	coveredRepos := map[string]bool{}
	coveredPRRepos := map[string]bool{}
	for _, p := range projects {
		if ctx.Err() != nil {
			return
		}
		if !p.GitHubSyncEnabled() {
			s.resetVersionBaselineIfOff(p)
			s.runDuePublicRoadmap(ctx, p)
			continue
		}
		s.resetVersionBaselineIfOff(p)
		interval, err := validate(p)
		if err != nil {
			if warned[p.Slug] != err.Error() {
				warned[p.Slug] = err.Error()
				s.logf("skipping project %s: %v", p.Slug, err)
			}
			continue
		}
		delete(warned, p.Slug)
		if repo := strings.ToLower(strings.TrimSpace(p.Sync.GitHub.EffectiveRepo(p.Repo))); repo != "" && (p.Sync.GitHub.Issues || p.Sync.GitHub.PullRequests) {
			coveredRepos[repo] = true
			if p.Sync.GitHub.PullRequests {
				coveredPRRepos[repo] = true
			}
		}
		st := s.state(p.Slug)
		if s.now().Before(st.nextAt) {
			continue
		}
		if err := s.SyncProject(ctx, p); err != nil && ctx.Err() == nil {
			if d, ok := rateLimitBackoff(err, interval); ok {
				if !isShortCircuit(err) {
					s.logf("project %s rate-limited: %v (backing off %s)", p.Slug, err, d)
				}
				st.nextAt = s.now().Add(d)
				continue
			}
			s.logf("project %s: %v (will retry in %s)", p.Slug, err, interval)
		}
		st.nextAt = s.now().Add(adaptiveInterval(interval, st.quiet))
	}
	s.runDueOrgs(ctx, projects, coveredRepos, coveredPRRepos, warned)
	s.runDuePRSearch(ctx, warned)
	s.runDueTrackedPRs(ctx, projects, coveredPRRepos)
}

// runDuePublicRoadmap retrieves the public roadmap of a project that has GitHub sync disabled but
// public retrieval enabled. It reuses the project's poll timer (st.nextAt and adaptiveInterval)
// instead of a separate scheduler, and runs inline in runDue.
func (s *Syncer) runDuePublicRoadmap(ctx context.Context, p model.Project) {
	if s.Hub == nil || !s.Hub.PublicRoadmapRetrieveEnabled(p.Slug) {
		return
	}
	st := s.state(p.Slug)
	if s.now().Before(st.nextAt) {
		return
	}
	st.mu.Lock()
	s.retrievePublicRoadmap(ctx, p.Slug, st)
	st.mu.Unlock()
	st.nextAt = s.now().Add(adaptiveInterval(config.DefaultGitHubOrgPollInterval, st.quiet))
}

func (s *Syncer) runDueOrgs(ctx context.Context, projects []model.Project, coveredRepos, coveredPRRepos map[string]bool, warned map[string]string) {
	if s.Hub == nil || s.Hub.Config() == nil {
		return
	}
	for _, orgCfg := range s.Hub.Config().GitHubSync.Orgs {
		if ctx.Err() != nil {
			return
		}
		if !orgCfg.EffectiveEnabled() {
			continue
		}
		orgName := strings.TrimSpace(orgCfg.Org)
		orgKey := "org:" + strings.ToLower(orgName)
		if err := orgCfg.Validate(); err != nil {
			if warned[orgKey] != err.Error() {
				warned[orgKey] = err.Error()
				s.logf("skipping org %q: %v", orgCfg.Org, err)
			}
			continue
		}
		delete(warned, orgKey)
		discoveryInterval, _ := orgCfg.EffectiveDiscoveryInterval()
		pollInterval, _ := orgCfg.EffectivePollInterval()

		ost := s.orgState(orgName)
		ost.mu.Lock()
		if ost.nextDiscoveryAt.IsZero() || !s.now().Before(ost.nextDiscoveryAt) {
			if _, err := s.discoverOrgRepos(ctx, orgCfg, ost); err != nil && ctx.Err() == nil {
				if !isShortCircuit(err) {
					s.logf("org %s discovery: %v (will retry in %s)", orgName, err, discoveryInterval)
				}
			}
			ost.nextDiscoveryAt = s.now().Add(discoveryInterval)
		}
		repos := slices.Clone(ost.repos)
		ost.mu.Unlock()

		fallbackSlug := orgCfg.EffectiveFallbackProject()
		for _, repo := range repos {
			if ctx.Err() != nil {
				return
			}
			repoKey := strings.ToLower(repo)
			if coveredRepos[repoKey] {
				continue
			}
			coveredRepos[repoKey] = true
			if orgCfg.EffectivePullRequests() {
				coveredPRRepos[repoKey] = true
			}

			targetProj, ok := matchOrgRepoProject(projects, repo)
			if !ok {
				fb, err := s.Hub.Store().GetProject(fallbackSlug)
				if err != nil {
					warnKey := orgKey + ":fallback:" + fallbackSlug
					if warned[warnKey] != err.Error() {
						warned[warnKey] = err.Error()
						s.logf("org %s fallback project %q: %v", orgName, fallbackSlug, err)
					}
					continue
				}
				delete(warned, orgKey+":fallback:"+fallbackSlug)
				targetProj = fb
			}

			st := s.state("org:" + repoKey)
			if s.now().Before(st.nextAt) {
				continue
			}
			st.mu.Lock()
			err := s.syncRepo(ctx, targetProj, repo, orgCfg.EffectiveIssues(), orgCfg.EffectivePullRequests(), st)
			st.mu.Unlock()
			if err != nil && ctx.Err() == nil {
				if d, ok := rateLimitBackoff(err, pollInterval); ok {
					if !isShortCircuit(err) {
						s.logf("org %s repo %s rate-limited: %v (backing off %s)", orgName, repo, err, d)
					}
					st.nextAt = s.now().Add(d)
					continue
				}
				s.logf("org %s repo %s: %v (will retry in %s)", orgName, repo, err, pollInterval)
			}
			st.nextAt = s.now().Add(adaptiveInterval(pollInterval, st.quiet))
		}
	}
}

func (s *Syncer) runDuePRSearch(ctx context.Context, warned map[string]string) {
	if s.Hub == nil || s.Hub.Config() == nil {
		return
	}
	cfg := s.Hub.Config().GitHubSync.PRDiscovery
	if !cfg.EffectiveEnabled() || len(cfg.EffectiveAllowlist()) == 0 {
		return
	}
	if err := cfg.Validate(); err != nil {
		if warned["pr_discovery"] != err.Error() {
			warned["pr_discovery"] = err.Error()
			s.logf("skipping pr_discovery: %v", err)
		}
		return
	}
	delete(warned, "pr_discovery")
	interval, _ := cfg.EffectivePollInterval()

	st := s.state("_pr_search")
	if s.now().Before(st.nextAt) {
		return
	}
	if err := s.syncPRSearch(ctx); err != nil && ctx.Err() == nil {
		if d, ok := rateLimitBackoff(err, interval); ok {
			if !isShortCircuit(err) {
				s.logf("pr discovery rate-limited: %v (backing off %s)", err, d)
			}
			st.nextAt = s.now().Add(d)
			return
		}
		s.logf("pr discovery: %v (will retry in %s)", err, interval)
	}
	st.nextAt = s.now().Add(interval)
}

func (s *Syncer) runDueTrackedPRs(ctx context.Context, projects []model.Project, coveredPRRepos map[string]bool) {
	if s.Hub == nil || s.Hub.Index() == nil {
		return
	}
	projBySlug := make(map[string]model.Project, len(projects))
	for _, p := range projects {
		projBySlug[p.Slug] = p
	}
	tickets, err := s.Hub.Index().ListTicketsByExternalRef(Adapter, "pr")
	if err != nil {
		s.logf("list tracked prs: %v", err)
		return
	}
	for _, t := range tickets {
		if ctx.Err() != nil {
			return
		}
		proj, ok := projBySlug[t.Project]
		if !ok || model.IsTerminalStatusForType(proj.EffectiveType(), t.Status) || t.ExternalRef == nil {
			continue
		}
		repo, num, _, err := parsePRRef(*t.ExternalRef)
		if err != nil {
			continue
		}
		if coveredPRRepos[strings.ToLower(repo)] {
			continue
		}
		st := s.state(fmt.Sprintf("pr:%s#%d", strings.ToLower(repo), num))
		if s.now().Before(st.nextAt) {
			continue
		}
		st.mu.Lock()
		err = s.syncTrackedPR(ctx, proj, repo, num, t.ID, st)
		st.mu.Unlock()
		if err != nil && ctx.Err() == nil {
			if d, ok := rateLimitBackoff(err, trackedPRPollInterval); ok {
				if !isShortCircuit(err) {
					s.logf("tracked pr %s#%d rate-limited: %v (backing off %s)", repo, num, err, d)
				}
				st.nextAt = s.now().Add(d)
				continue
			}
			s.logf("tracked pr %s#%d: %v (will retry in %s)", repo, num, err, trackedPRPollInterval)
			st.nextAt = s.now().Add(trackedPRPollInterval)
			continue
		}
		st.nextAt = s.now().Add(adaptiveInterval(trackedPRPollInterval, st.quiet))
	}
}

func (s *Syncer) syncTrackedPR(ctx context.Context, p model.Project, repo string, number int, ticketID string, st *projectState) error {
	started := s.now().UTC()
	if st.prSeen == nil {
		st.prSeen = map[int]*prTrack{}
	}
	var it ghPull
	notModified, err := s.getJSONCondStatus(ctx, st, fmt.Sprintf("repos/%s/pulls/%d", repo, number), &it)
	if err != nil {
		return err
	}
	if it.Number == 0 {
		it.Number = number
	}
	changed := !notModified
	if changed {
		ci, err := s.upsertPullTracked(ctx, p, repo, it, st, true)
		if err != nil {
			return err
		}
		st.prSeen[number] = &prTrack{updatedAt: it.UpdatedAt, ci: ci, checkedAt: started}
	} else if pullStatus(it) == "" {
		tr := st.prSeen[number]
		recheck := tr == nil
		if tr != nil {
			age := started.Sub(tr.checkedAt)
			settled := tr.ci == "success" || tr.ci == "failure"
			recheck = (settled && age >= settledRecheckEvery) || (!settled && age >= pendingRecheckEvery)
		}
		if recheck {
			ci, err := s.upsertPullTracked(ctx, p, repo, it, st, false)
			if err != nil {
				return err
			}
			if tr == nil {
				tr = &prTrack{updatedAt: it.UpdatedAt}
				st.prSeen[number] = tr
			}
			tr.ci, tr.checkedAt = ci, started
		}
	}

	var errs []error
	sweep := st.since == "" || !started.Before(st.commentsSweepAt)
	if changed || sweep {
		if err := s.syncTrackedPRIssueComments(ctx, repo, number, ticketID, st, started); err != nil {
			errs = append(errs, fmt.Errorf("comments: %w", err))
		}
		if err := s.syncTrackedPRReviewComments(ctx, repo, number, ticketID, st, started); err != nil {
			errs = append(errs, fmt.Errorf("pr comments: %w", err))
		}
		if len(errs) == 0 {
			st.commentsSweepAt = started.Add(commentsSweepEvery)
		}
	}
	if len(errs) == 0 {
		tr := st.prSeen[number]
		unsettled := pullStatus(it) == "" && (tr == nil || (tr.ci != "success" && tr.ci != "failure"))
		if changed {
			st.quiet = 0
		} else if unsettled {
			st.quiet = min(st.quiet, 1)
		} else {
			st.quiet++
		}
	}
	return errors.Join(errs...)
}

type ghSearchItem struct {
	Number        int    `json:"number"`
	HTMLURL       string `json:"html_url"`
	RepositoryURL string `json:"repository_url"`
}

func (s *Syncer) syncPRSearch(ctx context.Context) error {
	if s.Hub == nil || s.Hub.Config() == nil {
		return nil
	}
	cfg := s.Hub.Config().GitHubSync.PRDiscovery
	allowlist := cfg.EffectiveAllowlist()
	if !cfg.EffectiveEnabled() || len(allowlist) == 0 {
		return nil
	}
	qualifiers := prSearchQualifiers(allowlist)
	searches := []struct {
		query     string
		project   string
		direction string
	}{
		{
			query:     strings.TrimSpace("is:pr is:open author:@me " + qualifiers),
			project:   cfg.EffectiveOutgoingProject(),
			direction: model.PRDirectionOutgoing,
		},
		{
			query:     strings.TrimSpace("is:pr is:open review-requested:@me " + qualifiers),
			project:   cfg.EffectiveReviewRequestedProject(),
			direction: model.PRDirectionReviewRequested,
		},
	}

	st := s.state("_pr_search")
	var errs []error
	for _, sr := range searches {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		targetProj, err := s.Hub.Store().GetProject(sr.project)
		if err != nil {
			errs = append(errs, fmt.Errorf("pr discovery target project %q: %w", sr.project, err))
			continue
		}
		path := "search/issues?q=" + url.QueryEscape(sr.query) + "&per_page=100&sort=updated&order=desc"
		// Page 1 is conditional: the query sorts newest-updated first, so an unchanged page 1
		// (304, free) proves no result changed. Each repeat cycle then costs no quota.
		_, err = s.pages(ctx, st, path, true, func(body []byte) error {
			var page struct {
				Items []ghSearchItem `json:"items"`
			}
			if err := json.Unmarshal(body, &page); err != nil {
				return fmt.Errorf("decode search results: %w", err)
			}
			for _, it := range page.Items {
				repo := repoFromSearchItem(it)
				if repo == "" || !cfg.MatchesRepo(repo) {
					continue
				}
				var pr ghPull
				if err := s.getJSON(ctx, fmt.Sprintf("repos/%s/pulls/%d", repo, it.Number), &pr); err != nil {
					if _, ok := rateLimitBackoff(err, 0); ok {
						return err
					}
					s.logf("pr discovery %s#%d: %v", repo, it.Number, err)
					continue
				}
				if err := s.upsertPullWithDirection(ctx, targetProj, repo, pr, sr.direction); err != nil {
					s.logf("pr discovery upsert %s#%d: %v", repo, it.Number, err)
				}
			}
			return nil
		})
		if err != nil {
			if _, ok := rateLimitBackoff(err, 0); ok {
				return err
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func prSearchQualifiers(allowlist []string) string {
	var parts []string
	for _, raw := range allowlist {
		pat := strings.TrimSpace(raw)
		if pat == "*" {
			return ""
		}
		if strings.HasSuffix(pat, "/*") {
			org := strings.TrimSuffix(pat, "/*")
			parts = append(parts, "org:"+org)
		} else if strings.Contains(pat, "/") {
			parts = append(parts, "repo:"+pat)
		}
	}
	return strings.Join(parts, " ")
}

func repoFromSearchItem(it ghSearchItem) string {
	if u := strings.TrimSpace(it.RepositoryURL); u != "" {
		if parsed, err := url.Parse(u); err == nil {
			const prefix = "/repos/"
			if idx := strings.Index(parsed.Path, prefix); idx >= 0 {
				repo := strings.Trim(parsed.Path[idx+len(prefix):], "/")
				if repoRe.MatchString(repo) {
					return repo
				}
			}
		}
	}
	if u := strings.TrimSpace(it.HTMLURL); u != "" {
		if parsed, err := url.Parse(u); err == nil {
			segs := strings.Split(strings.Trim(parsed.Path, "/"), "/")
			if len(segs) >= 2 {
				repo := segs[0] + "/" + segs[1]
				if repoRe.MatchString(repo) {
					return repo
				}
			}
		}
	}
	return ""
}

func validate(p model.Project) (time.Duration, error) {
	cfg := p.Sync.GitHub
	repo := cfg.EffectiveRepo(p.Repo)
	if repo == "" {
		return 0, errors.New("no sync.github.repo or project repo")
	}
	if !repoRe.MatchString(repo) {
		return 0, fmt.Errorf("invalid repo %q (want owner/name)", repo)
	}
	interval, err := cfg.EffectivePollInterval()
	if err != nil {
		return 0, err
	}
	if !cfg.Issues && !cfg.PullRequests && !cfg.Releases {
		return 0, errors.New("issues, pull_requests and releases are all disabled")
	}
	return interval, nil
}

var repoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

type ghUser struct {
	Login string `json:"login"`
}

type ghLabel struct {
	Name string `json:"name"`
}

type ghIssue struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	Body        string          `json:"body"`
	State       string          `json:"state"`
	HTMLURL     string          `json:"html_url"`
	User        ghUser          `json:"user"`
	Labels      []ghLabel       `json:"labels"`
	CreatedAt   time.Time       `json:"created_at"`
	PullRequest json.RawMessage `json:"pull_request"`
}

type ghPull struct {
	Number    int       `json:"number"`
	UpdatedAt string    `json:"updated_at"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	State     string    `json:"state"`
	HTMLURL   string    `json:"html_url"`
	Draft     bool      `json:"draft"`
	MergedAt  *string   `json:"merged_at"`
	User      ghUser    `json:"user"`
	Labels    []ghLabel `json:"labels"`
	CreatedAt time.Time `json:"created_at"`
	Head      struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

type ghComment struct {
	ID        int64     `json:"id"`
	Body      string    `json:"body"`
	HTMLURL   string    `json:"html_url"`
	IssueURL  string    `json:"issue_url"`
	User      ghUser    `json:"user"`
	CreatedAt time.Time `json:"created_at"`
}

type ghPullReviewComment struct {
	ID             int64     `json:"id"`
	Body           string    `json:"body"`
	HTMLURL        string    `json:"html_url"`
	PullRequestURL string    `json:"pull_request_url"`
	Path           string    `json:"path"`
	Line           int       `json:"line"`
	OriginalLine   int       `json:"original_line"`
	User           ghUser    `json:"user"`
	CreatedAt      time.Time `json:"created_at"`
}

type ghPullReview struct {
	ID          int64     `json:"id"`
	State       string    `json:"state"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	User        ghUser    `json:"user"`
	SubmittedAt time.Time `json:"submitted_at"`
}

type ghRepo struct {
	FullName string `json:"full_name"`
	Archived bool   `json:"archived"`
}

// SyncProject runs one poll cycle for p. Cycles for the same project are serialized.
func (s *Syncer) SyncProject(ctx context.Context, p model.Project) error {
	s.resetVersionBaselineIfOff(p) // before validate, which rejects an all-disabled config
	if !p.GitHubSyncEnabled() {
		return fmt.Errorf("project %s: github sync not enabled", p.Slug)
	}
	if _, err := validate(p); err != nil {
		return fmt.Errorf("project %s: %w", p.Slug, err)
	}
	cfg := p.Sync.GitHub
	repo := cfg.EffectiveRepo(p.Repo)
	st := s.state(p.Slug)
	st.mu.Lock()
	defer st.mu.Unlock()
	if s.Hub != nil {
		if _, err := s.Hub.PromoteQuarantinedTrustedTickets(p.Slug, s.actor()); err != nil {
			s.logf("project %s: promote quarantined trusted tickets: %v", p.Slug, err)
		}
	}
	var errs []error
	changed := false
	listed := true
	if cfg.Issues || cfg.PullRequests {
		c, ok, err := s.syncRepoPass(ctx, p, repo, cfg.Issues, cfg.PullRequests, st)
		changed, listed = changed || c, ok
		if err != nil {
			errs = append(errs, err)
		}
	}
	if cfg.Releases {
		c, err := s.syncVersionMarkers(ctx, p, repo, st)
		changed = changed || c
		if err != nil {
			errs = append(errs, fmt.Errorf("releases and tags: %w", err))
		}
	}
	// One combined quiet update for every enabled GitHub sync pass (design §4.2 step 5). A failed
	// pass leaves quiet untouched so rate-limit backoff in runDue applies.
	if len(errs) == 0 && listed {
		applyQuiet(st, changed)
	}
	s.retrievePublicRoadmap(ctx, p.Slug, st)
	return errors.Join(errs...)
}

// retrievePublicRoadmap runs public roadmap retrieval for an opted-in project on the project's
// existing poll cycle (the caller holds st.mu). Failures are logged and never stall issue/PR sync;
// quiet backoff resets only when retrieval actually changed the roadmap.
func (s *Syncer) retrievePublicRoadmap(ctx context.Context, slug string, st *projectState) {
	if s.Hub == nil || !s.Hub.PublicRoadmapRetrieveEnabled(slug) {
		return
	}
	res, err := s.Hub.RetrievePublicRoadmap(ctx, slug)
	if err != nil {
		if ctx.Err() == nil {
			s.logf("project %s: public roadmap retrieval: %v", slug, err)
		}
		return
	}
	if !res.NoOp {
		st.quiet = 0
	}
}

// syncRepo runs the issue and pull request pass for an org-discovered repository and keeps its own
// quiet accounting (runDueOrgs). SyncProject uses syncRepoPass and one combined update instead.
func (s *Syncer) syncRepo(ctx context.Context, p model.Project, repo string, issues, prs bool, st *projectState) error {
	changed, listed, err := s.syncRepoPass(ctx, p, repo, issues, prs, st)
	if listed {
		applyQuiet(st, changed)
	}
	return err
}

// applyQuiet updates the idle counter after a cycle in which every GitHub pass succeeded.
func applyQuiet(st *projectState, changed bool) {
	if changed || st.hasUnsettledPRs() {
		st.quiet = min(st.quiet, 1)
		if changed {
			st.quiet = 0
		}
	} else {
		st.quiet++
	}
}

// syncRepoPass runs the listings and comments. listed reports that both listings succeeded (the
// point at which the original code updated quiet); it does not touch st.quiet.
func (s *Syncer) syncRepoPass(ctx context.Context, p model.Project, repo string, issues, prs bool, st *projectState) (changed bool, listed bool, err error) {
	started := s.now().UTC()
	var errs []error
	if issues {
		c, err := s.syncIssues(ctx, p, repo, st)
		changed = changed || c
		if err != nil {
			errs = append(errs, fmt.Errorf("issues: %w", err))
		}
	}
	if prs {
		c, err := s.syncPulls(ctx, p, repo, st)
		changed = changed || c
		if err != nil {
			errs = append(errs, fmt.Errorf("pull requests: %w", err))
		}
	}
	listed = len(errs) == 0
	if listed {
		// Commenting on an issue or PR bumps its updated_at, which changes a listing's ETag.
		// So when both listings answered 304 there is nothing new to fetch, and the comment
		// endpoints (which cannot use ETags because their since= watermark moves) are
		// skipped, apart from a periodic sweep.
		sweep := st.since == "" || !started.Before(st.commentsSweepAt)
		if changed || sweep {
			if err := s.syncComments(ctx, p, repo, st, started); err != nil {
				errs = append(errs, fmt.Errorf("comments: %w", err))
			}
			if prs {
				if err := s.syncPullReviewComments(ctx, repo, st, started); err != nil {
					errs = append(errs, fmt.Errorf("pr comments: %w", err))
				}
			}
			if len(errs) == 0 {
				st.commentsSweepAt = started.Add(commentsSweepEvery)
			}
		}
	}
	return changed, listed, errors.Join(errs...)
}

// hasUnsettledPRs reports whether any open PR still has CI that has not finished, which
// keeps the repo on a short cadence.
func (st *projectState) hasUnsettledPRs() bool {
	for n := range st.openPRs {
		if tr := st.prSeen[n]; tr == nil || (tr.ci != "success" && tr.ci != "failure") {
			return true
		}
	}
	return false
}

func (s *Syncer) discoverOrgRepos(ctx context.Context, cfg config.GitHubOrgConfig, ost *orgState) ([]string, error) {
	org := strings.TrimSpace(cfg.Org)
	path := fmt.Sprintf("orgs/%s/repos?per_page=100&type=all&sort=updated&direction=desc", url.PathEscape(org))
	var discovered []string
	notModified, err := s.pagesWithETags(ctx, ost.etags, path, true, func(body []byte) error {
		var items []ghRepo
		if err := json.Unmarshal(body, &items); err != nil {
			return fmt.Errorf("decode org repos: %w", err)
		}
		for _, it := range items {
			if it.Archived && !cfg.IncludeArchived {
				continue
			}
			name := strings.TrimSpace(it.FullName)
			if repoRe.MatchString(name) {
				discovered = append(discovered, name)
			}
		}
		return nil
	})
	if err != nil {
		return ost.repos, err
	}
	if notModified {
		return ost.repos, nil
	}
	ost.repos = discovered
	return ost.repos, nil
}

func matchOrgRepoProject(projects []model.Project, repo string) (model.Project, bool) {
	normRepo := strings.ToLower(strings.TrimSpace(repo))
	_, repoName, _ := strings.Cut(normRepo, "/")
	for _, p := range projects {
		if p.EffectiveType() != model.BoardTypeManaged {
			continue
		}
		if model.NormalizeGitHubRepo(p.Repo) == normRepo && normRepo != "" {
			return p, true
		}
	}
	for _, p := range projects {
		if p.EffectiveType() != model.BoardTypeManaged {
			continue
		}
		if repoName != "" && strings.EqualFold(p.Slug, repoName) {
			return p, true
		}
	}
	return model.Project{}, false
}

func (s *Syncer) syncIssues(ctx context.Context, p model.Project, repo string, st *projectState) (bool, error) {
	notModified, err := s.pages(ctx, st, fmt.Sprintf("repos/%s/issues?state=all&per_page=100&sort=updated&direction=desc", repo), true, func(body []byte) error {
		var items []ghIssue
		if err := json.Unmarshal(body, &items); err != nil {
			return fmt.Errorf("decode issues: %w", err)
		}
		for _, it := range items {
			if len(it.PullRequest) > 0 && string(it.PullRequest) != "null" {
				continue // the issues endpoint also lists PRs; those come from /pulls
			}
			status := ""
			if it.State == "closed" {
				status = "closed"
			}
			labels := labelNames(it.Labels)
			if err := s.upsert(p, repo, "issue", it.Number, it.HTMLURL, it.Title, it.Body, labels, status, strings.ToLower(strings.TrimSpace(it.State)), it.CreatedAt, map[string]string{
				"author": it.User.Login,
				"labels": strings.Join(labels, ","),
			}, issueKind(labels)); err != nil {
				return err
			}
		}
		return nil
	})
	return !notModified, err
}

func (s *Syncer) syncPulls(ctx context.Context, p model.Project, repo string, st *projectState) (bool, error) {
	if st.prSeen == nil {
		st.prSeen = map[int]*prTrack{}
	}
	seen := map[int]ghPull{}
	notModified, err := s.pages(ctx, st, fmt.Sprintf("repos/%s/pulls?state=all&per_page=100&sort=updated&direction=desc", repo), true, func(body []byte) error {
		var items []ghPull
		if err := json.Unmarshal(body, &items); err != nil {
			return fmt.Errorf("decode pulls: %w", err)
		}
		for _, it := range items {
			if pullStatus(it) == "" {
				seen[it.Number] = it
			}
			// A PR whose updated_at is unchanged needs no API calls: its CI and reviews are
			// re-checked by the throttled pass below, not on every listing change.
			if tr := st.prSeen[it.Number]; tr != nil && it.UpdatedAt != "" && tr.updatedAt == it.UpdatedAt {
				continue
			}
			ci, err := s.upsertPullTracked(ctx, p, repo, it, st, true)
			if err != nil {
				return err
			}
			st.prSeen[it.Number] = &prTrack{updatedAt: it.UpdatedAt, ci: ci, checkedAt: s.now()}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if !notModified {
		st.openPRs = seen
		// Closed PRs leave the tracking map; the walk above has seen every open one.
		for n := range st.prSeen {
			if _, open := seen[n]; !open {
				delete(st.prSeen, n)
			}
		}
	}
	// Whether the listing changed or not, CI is not part of it. Re-check every open PR on a
	// throttle: soon while CI is running, rarely once it has settled. PRs just upserted above
	// carry a fresh checkedAt, so they are skipped here. Conditional requests make an
	// unchanged re-check free.
	var errs []error
	now := s.now()
	for n, it := range st.openPRs {
		tr := st.prSeen[n]
		if tr == nil {
			tr = &prTrack{updatedAt: it.UpdatedAt}
			st.prSeen[n] = tr
		}
		age := now.Sub(tr.checkedAt)
		settled := tr.ci == "success" || tr.ci == "failure"
		if (settled && age < settledRecheckEvery) || (!settled && age < pendingRecheckEvery) {
			continue
		}
		ci, err := s.upsertPullTracked(ctx, p, repo, it, st, false)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		tr.ci, tr.checkedAt = ci, now
	}
	st.evictStaleCache()
	return !notModified, errors.Join(errs...)
}

// evictStaleCache drops per-PR and per-SHA cache entries (etags and bodies) that no open PR
// refers to any more. Only endpoints keyed by "/pulls/<n>/" or "/commits/<sha>/" are
// considered; other keys (listings with watermarks, search) are kept.
func (st *projectState) evictStaleCache() {
	livePR := map[string]bool{}
	liveSHA := map[string]bool{}
	for n, it := range st.openPRs {
		livePR[strconv.Itoa(n)] = true
		if it.Head.SHA != "" {
			liveSHA[it.Head.SHA] = true
		}
	}
	stale := func(key string) bool {
		if m := pullKeyRe.FindStringSubmatch(key); m != nil {
			return !livePR[m[1]]
		}
		if m := commitKeyRe.FindStringSubmatch(key); m != nil {
			return !liveSHA[m[1]]
		}
		return false
	}
	for k := range st.etags {
		if stale(k) {
			delete(st.etags, k)
		}
	}
	for k := range st.bodies {
		if stale(k) {
			delete(st.bodies, k)
		}
	}
}

var (
	pullKeyRe   = regexp.MustCompile(`/pulls/(\d+)(?:[/?]|$)`)
	commitKeyRe = regexp.MustCompile(`/commits/([^/?]+)(?:[/?]|$)`)
)

func pullStatus(it ghPull) string {
	switch {
	case it.MergedAt != nil && *it.MergedAt != "":
		return "resolved"
	case it.State == "closed":
		return "closed"
	}
	return ""
}

func (s *Syncer) pullToExternalTicketInput(ctx context.Context, repo string, it ghPull, direction string, st *projectState) hub.ExternalTicketInput {
	status := pullStatus(it)
	labels := labelNames(it.Labels)
	cx := map[string]string{
		"author":   it.User.Login,
		"labels":   strings.Join(labels, ","),
		"pr_head":  it.Head.Ref,
		"pr_base":  it.Base.Ref,
		"pr_draft": strconv.FormatBool(it.Draft),
	}
	if it.Head.SHA != "" {
		cx["ci_sha"] = it.Head.SHA
	}
	if status == "" { // CI and reviews only matter while the PR is open
		s.prChecks(ctx, repo, it, cx, st)
	}
	extState := strings.ToLower(strings.TrimSpace(it.State))
	if it.MergedAt != nil && *it.MergedAt != "" {
		extState = "merged"
	}
	ref := model.ExternalRef{
		Adapter:   Adapter,
		Key:       fmt.Sprintf("%s#%d", repo, it.Number),
		URL:       it.HTMLURL,
		Kind:      "pr",
		State:     extState,
		HeadSHA:   it.Head.SHA,
		CISHA:     it.Head.SHA,
		Direction: direction,
		SyncedAt:  s.now().UTC().Format(time.RFC3339),
	}
	title := it.Title
	if title == "" {
		title = fmt.Sprintf("%s#%d", repo, it.Number)
	}
	return hub.ExternalTicketInput{
		Actor:       s.actor(),
		Ref:         ref,
		Kind:        "pr",
		Title:       title,
		Body:        it.Body,
		Labels:      labels,
		Context:     cx,
		Status:      status,
		Provenance:  "github:" + repo,
		Trust:       model.TrustUntrusted,
		Sensitivity: model.SensitivityPublic,
		SourceRef:   fmt.Sprintf("%s#%d", repo, it.Number),
		CreatedAt:   it.CreatedAt,
	}
}

// FetchPR fetches a single pull request and its CI/review metadata via the Runner seam
// so hub.TrackPRByURL can upsert it into a target project.
func (s *Syncer) FetchPR(ctx context.Context, repo string, number int) (hub.ExternalTicketInput, error) {
	var it ghPull
	if err := s.getJSON(ctx, fmt.Sprintf("repos/%s/pulls/%d", repo, number), &it); err != nil {
		return hub.ExternalTicketInput{}, err
	}
	if it.Number == 0 {
		it.Number = number
	}
	return s.pullToExternalTicketInput(ctx, repo, it, "", nil), nil
}

func (s *Syncer) upsertPullWithDirection(ctx context.Context, p model.Project, repo string, it ghPull, direction string) error {
	_, err := s.upsertPullFull(ctx, p, repo, it, direction, nil, true)
	return err
}

// upsertPullTracked upserts one PR using st's conditional-request cache and returns its CI
// status. reviewBodies also mirrors review bodies as comments (only needed when the PR
// changed, not on a CI recheck).
func (s *Syncer) upsertPullTracked(ctx context.Context, p model.Project, repo string, it ghPull, st *projectState, reviewBodies bool) (string, error) {
	return s.upsertPullFull(ctx, p, repo, it, "", st, reviewBodies)
}

func (s *Syncer) upsertPullFull(ctx context.Context, p model.Project, repo string, it ghPull, direction string, st *projectState, reviewBodies bool) (string, error) {
	in := s.pullToExternalTicketInput(ctx, repo, it, direction, st)
	if err := s.upsertWithRef(p, repo, it.Number, in.Ref, in.Title, in.Body, in.Labels, in.Status, in.CreatedAt, in.Context, in.Kind); err != nil {
		return "", err
	}
	if in.Status == "" && reviewBodies {
		if err := s.syncPullReviewBodies(ctx, repo, it.Number, st); err != nil {
			s.logf("%s#%d review bodies: %v", repo, it.Number, err)
		}
	}
	return in.Context["ci_status"], nil
}

// prChecks fills ci_status and review_decision for an open PR. Lookup failures are logged
// and leave the keys unset (so a previously stored value is not clobbered by a guess).
func (s *Syncer) prChecks(ctx context.Context, repo string, it ghPull, cx map[string]string, st *projectState) {
	if it.Head.SHA != "" {
		if v, checks, err := s.ciStatus(ctx, repo, it.Head.SHA, st); err != nil {
			s.logf("%s#%d ci status: %v", repo, it.Number, err)
		} else {
			cx["ci_status"] = v
			if b, err := json.Marshal(map[string]any{"sha": it.Head.SHA, "checks": checks}); err == nil {
				cx["ci_checks"] = string(b)
			}
		}
	}
	if v, reviews, err := s.reviewDecision(ctx, repo, it.Number, st); err != nil {
		s.logf("%s#%d reviews: %v", repo, it.Number, err)
	} else {
		cx["review_decision"] = v
		if b, err := json.Marshal(reviews); err == nil {
			cx["pr_reviews"] = string(b)
		}
	}
}

func (s *Syncer) getJSON(ctx context.Context, path string, v any) error {
	out, err := s.run(ctx, "api", "-i", "--method", "GET", path)
	resp, perr := parseResponseAt(out, s.now())
	if perr == nil && resp.isRateLimited() {
		return &rateLimitError{status: resp.status, retryAfter: capRateLimitBackoff(resp.limitDelay(s.now())), reason: limitReason(resp)}
	}
	if err != nil {
		return err
	}
	if perr != nil {
		return perr
	}
	if resp.status < 200 || resp.status > 299 {
		return fmt.Errorf("GET %s: HTTP %d", path, resp.status)
	}
	return json.Unmarshal(resp.body, v)
}

func (s *Syncer) getJSONCondStatus(ctx context.Context, st *projectState, path string, v any) (bool, error) {
	if st == nil {
		return false, s.getJSON(ctx, path, v)
	}
	if st.bodies == nil {
		st.bodies = map[string][]byte{}
	}
	args := []string{"api", "-i", "--method", "GET"}
	cached, haveBody := st.bodies[path]
	if et := st.etags[path]; et != "" && haveBody {
		args = append(args, "-H", "If-None-Match: "+et)
	}
	args = append(args, path)
	out, err := s.run(ctx, args...)
	resp, perr := parseResponseAt(out, s.now())
	if perr == nil && resp.status == 304 && haveBody {
		return true, json.Unmarshal(cached, v)
	}
	if perr == nil && resp.isRateLimited() {
		return false, &rateLimitError{status: resp.status, retryAfter: capRateLimitBackoff(resp.limitDelay(s.now())), reason: limitReason(resp)}
	}
	if err != nil {
		return false, err
	}
	if perr != nil {
		return false, perr
	}
	if resp.status < 200 || resp.status > 299 {
		return false, fmt.Errorf("GET %s: HTTP %d", path, resp.status)
	}
	if err := json.Unmarshal(resp.body, v); err != nil {
		return false, err
	}
	if resp.etag != "" {
		st.etags[path] = resp.etag
		st.bodies[path] = resp.body
	}
	return false, nil
}

// cachedPage is one page of a paginated listing as last fetched: its own ETag, whether a
// further page followed it, and its body. Each page is revalidated on its own, so a 304 on
// page 1 never hides a change on a later page.
type cachedPage struct {
	ETag string          `json:"etag,omitempty"`
	Next bool            `json:"next"`
	Body json.RawMessage `json:"body"`
}

// pagesCached walks every page of path and hands each page body to handle. Pages are cached
// under key in st.bodies together with their ETags: on a repeat cycle each page is requested
// with If-None-Match, a 304 replays that page's cached body at no quota cost, and a 200
// replaces it. Because every page is revalidated independently, a change on page 2+ is seen
// even when page 1 is unchanged. With a nil st it is a plain uncached walk.
func (s *Syncer) pagesCached(ctx context.Context, st *projectState, key, path string, handle func([]byte) error) error {
	if st == nil {
		_, err := s.pagesWithETags(ctx, map[string]string{}, path, false, handle)
		return err
	}
	if st.bodies == nil {
		st.bodies = map[string][]byte{}
	}
	var prev []cachedPage
	if raw, ok := st.bodies[key]; ok {
		if err := json.Unmarshal(raw, &prev); err != nil {
			prev = nil // a corrupt cache entry is refetched
		}
	}
	var next []cachedPage
	for page := 1; ; page++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var cached *cachedPage
		if page <= len(prev) {
			cached = &prev[page-1]
		}
		args := []string{"api", "-i", "--method", "GET"}
		p := path
		if page > 1 {
			p = fmt.Sprintf("%s&page=%d", path, page)
		}
		if cached != nil && cached.ETag != "" {
			args = append(args, "-H", "If-None-Match: "+cached.ETag)
		}
		args = append(args, p)
		out, err := s.run(ctx, args...)
		resp, perr := parseResponseAt(out, s.now())
		if cached != nil && ((perr == nil && resp.status == 304) || (err != nil && perr != nil && httpStatus(err) == 304)) {
			next = append(next, *cached)
			if err := handle(cached.Body); err != nil {
				return err
			}
			if !cached.Next {
				break
			}
			continue
		}
		if perr == nil && resp.isRateLimited() {
			return &rateLimitError{status: resp.status, retryAfter: capRateLimitBackoff(resp.limitDelay(s.now())), reason: limitReason(resp)}
		}
		if err != nil {
			return err // keep the cached pages; retry next tick
		}
		if perr != nil {
			return perr
		}
		if resp.status < 200 || resp.status > 299 {
			return fmt.Errorf("GET %s: HTTP %d", p, resp.status)
		}
		next = append(next, cachedPage{ETag: resp.etag, Next: resp.hasNext, Body: resp.body})
		if err := handle(resp.body); err != nil {
			return err
		}
		if !resp.hasNext {
			break
		}
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return err
	}
	st.bodies[key] = raw
	return nil
}

// ghCheckRun is one entry of the check-runs listing.
type ghCheckRun struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

// ciStatus combines check runs and legacy commit statuses into one of
// failure | pending | success | none.
//
// It also returns the per-check baseline (keys "check_run:<name>" and "status:<context>",
// values success | failure | pending) that transition events compare between samples.
func (s *Syncer) ciStatus(ctx context.Context, repo, sha string, st *projectState) (string, map[string]string, error) {
	// Every page is walked: a failing check on page 2+ must still turn the PR red.
	var checkRuns []ghCheckRun
	if err := s.pagesCached(ctx, st, fmt.Sprintf("checks:repos/%s/commits/%s", repo, sha), fmt.Sprintf("repos/%s/commits/%s/check-runs?per_page=100", repo, sha), func(body []byte) error {
		var page struct {
			CheckRuns []ghCheckRun `json:"check_runs"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return fmt.Errorf("decode check runs: %w", err)
		}
		checkRuns = append(checkRuns, page.CheckRuns...)
		return nil
	}); err != nil {
		return "", nil, err
	}
	var status struct {
		State      string `json:"state"`
		TotalCount int    `json:"total_count"`
		Statuses   []struct {
			Context string `json:"context"`
			State   string `json:"state"`
		} `json:"statuses"`
	}
	// The combined state covers every context, so it is taken from page 1; the statuses of
	// later pages are appended.
	first := true
	if err := s.pagesCached(ctx, st, fmt.Sprintf("status:repos/%s/commits/%s", repo, sha), fmt.Sprintf("repos/%s/commits/%s/status?per_page=100", repo, sha), func(body []byte) error {
		var page struct {
			State      string `json:"state"`
			TotalCount int    `json:"total_count"`
			Statuses   []struct {
				Context string `json:"context"`
				State   string `json:"state"`
			} `json:"statuses"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return fmt.Errorf("decode commit status: %w", err)
		}
		if first {
			status.State, status.TotalCount = page.State, page.TotalCount
			first = false
		}
		status.Statuses = append(status.Statuses, page.Statuses...)
		return nil
	}); err != nil {
		return "", nil, err
	}
	checks := map[string]string{}
	failed, pending, passed := false, false, false
	for _, r := range checkRuns {
		state := "failure"
		switch {
		case r.Status != "completed":
			state = "pending"
		case r.Conclusion == "success", r.Conclusion == "neutral", r.Conclusion == "skipped":
			state = "success"
		}
		if r.Name != "" {
			checks["check_run:"+r.Name] = state
		}
		if r.Status != "completed" {
			pending = true
			continue
		}
		switch r.Conclusion {
		case "success", "neutral", "skipped":
			passed = true
		default:
			failed = true
		}
	}
	for _, e := range status.Statuses {
		var state string
		switch e.State {
		case "success":
			state = "success"
		case "failure", "error":
			state = "failure"
		case "pending":
			state = "pending"
		default:
			continue
		}
		if e.Context != "" {
			checks["status:"+e.Context] = state
		}
	}
	if status.TotalCount > 0 {
		switch status.State {
		case "failure", "error":
			failed = true
		case "pending":
			pending = true
		case "success":
			passed = true
		}
	}
	switch {
	case failed:
		return "failure", checks, nil
	case pending:
		return "pending", checks, nil
	case passed:
		return "success", checks, nil
	}
	return "none", checks, nil
}

// reviewDecision reduces each reviewer's latest decisive review to approved |
// changes_requested | review_required.
//
// It also returns the pr_reviews baseline: "github:<login>" to "<STATE>@<review id>" for each
// reviewer whose latest decisive review is in effect.
func (s *Syncer) reviewDecision(ctx context.Context, repo string, number int, st *projectState) (string, map[string]string, error) {
	// Every page is walked: a changes-requested review on page 2+ must still count.
	var reviews []struct {
		ID    int64  `json:"id"`
		State string `json:"state"`
		User  ghUser `json:"user"`
	}
	if err := s.pagesCached(ctx, st, fmt.Sprintf("reviews:repos/%s/pulls/%d", repo, number), fmt.Sprintf("repos/%s/pulls/%d/reviews?per_page=100", repo, number), func(body []byte) error {
		var page []struct {
			ID    int64  `json:"id"`
			State string `json:"state"`
			User  ghUser `json:"user"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			return fmt.Errorf("decode reviews: %w", err)
		}
		reviews = append(reviews, page...)
		return nil
	}); err != nil {
		return "", nil, err
	}
	latest := map[string]string{}
	ids := map[string]int64{}
	for _, r := range reviews { // chronological
		switch r.State {
		case "APPROVED", "CHANGES_REQUESTED":
			latest[r.User.Login] = r.State
			ids[r.User.Login] = r.ID
		case "DISMISSED":
			delete(latest, r.User.Login)
			delete(ids, r.User.Login)
		}
	}
	baseline := map[string]string{}
	for login, state := range latest {
		if login == "" {
			continue
		}
		baseline["github:"+login] = fmt.Sprintf("%s@%d", state, ids[login])
	}
	approved := false
	for _, st := range latest {
		if st == "CHANGES_REQUESTED" {
			return "changes_requested", baseline, nil
		}
		approved = true
	}
	if approved {
		return "approved", baseline, nil
	}
	return "review_required", baseline, nil
}

func (s *Syncer) upsert(p model.Project, repo, refKind string, number int, url, title, body string, labels []string, status, extState string, created time.Time, ctxMap map[string]string, kind string) error {
	ref := model.ExternalRef{
		Adapter:  Adapter,
		Key:      fmt.Sprintf("%s#%d", repo, number),
		URL:      url,
		Kind:     refKind,
		State:    extState,
		SyncedAt: s.now().UTC().Format(time.RFC3339),
	}
	return s.upsertWithRef(p, repo, number, ref, title, body, labels, status, created, ctxMap, kind)
}

func (s *Syncer) upsertWithRef(p model.Project, repo string, number int, ref model.ExternalRef, title, body string, labels []string, status string, created time.Time, ctxMap map[string]string, kind string) error {
	if kind != "" && !contains(s.Hub.AllowedKinds(p.Slug), kind) {
		kind = "" // fall back to the project's default kind
	}
	if title == "" {
		title = fmt.Sprintf("%s#%d", repo, number)
	}
	_, _, _, err := s.Hub.UpsertExternalTicket(hub.ExternalTicketInput{
		Project:     p.Slug,
		Actor:       s.actor(),
		Ref:         ref,
		Kind:        kind,
		Title:       title,
		Body:        body,
		Labels:      labels,
		Context:     ctxMap,
		Status:      status,
		Provenance:  "github:" + repo,
		Trust:       model.TrustUntrusted,
		Sensitivity: model.SensitivityPublic,
		SourceRef:   fmt.Sprintf("%s#%d", repo, number),
		CreatedAt:   created,
	})
	if err != nil {
		return fmt.Errorf("%s#%d: %w", repo, number, err)
	}
	return nil
}

var issueNumRe = regexp.MustCompile(`/(\d+)$`)

func (s *Syncer) importIssueComment(repo, ticketID, numStr string, c ghComment) error {
	if _, _, err := s.Hub.ImportExternalComment(ticketID, hub.ExternalCommentInput{
		Actor:       s.actor(),
		Author:      "github:" + c.User.Login,
		Body:        c.Body,
		ExternalID:  strconv.FormatInt(c.ID, 10),
		ExternalURL: c.HTMLURL,
		Provenance:  "github:" + repo,
		Trust:       model.TrustUntrusted,
		Sensitivity: model.SensitivityPublic,
		SourceRef:   fmt.Sprintf("%s#%s", repo, numStr),
		CreatedAt:   c.CreatedAt,
	}); err != nil {
		return fmt.Errorf("comment %d: %w", c.ID, err)
	}
	return nil
}

func (s *Syncer) importPullReviewComment(repo, ticketID, numStr string, c ghPullReviewComment) error {
	line := c.Line
	if line <= 0 {
		line = c.OriginalLine
	}
	sourceRef := fmt.Sprintf("%s#%s", repo, numStr)
	if c.Path != "" {
		if line > 0 {
			sourceRef = fmt.Sprintf("%s:%d", c.Path, line)
		} else {
			sourceRef = c.Path
		}
	}
	if _, _, err := s.Hub.ImportExternalComment(ticketID, hub.ExternalCommentInput{
		Actor:       s.actor(),
		Author:      "github:" + c.User.Login,
		Body:        c.Body,
		ExternalID:  "pr-comment:" + strconv.FormatInt(c.ID, 10),
		ExternalURL: c.HTMLURL,
		Provenance:  "github:" + repo,
		Trust:       model.TrustUntrusted,
		Sensitivity: model.SensitivityPublic,
		SourceRef:   sourceRef,
		CreatedAt:   c.CreatedAt,
	}); err != nil {
		return fmt.Errorf("pr comment %d: %w", c.ID, err)
	}
	return nil
}

func (s *Syncer) syncComments(ctx context.Context, p model.Project, repo string, st *projectState, started time.Time) error {
	path := fmt.Sprintf("repos/%s/issues/comments?per_page=100&sort=created&direction=asc", repo)
	if st.since != "" {
		path += "&since=" + st.since
	}
	_, err := s.pages(ctx, st, path, false, func(body []byte) error {
		var items []ghComment
		if err := json.Unmarshal(body, &items); err != nil {
			return fmt.Errorf("decode comments: %w", err)
		}
		for _, c := range items {
			m := issueNumRe.FindStringSubmatch(c.IssueURL)
			if m == nil || strings.TrimSpace(c.Body) == "" {
				continue
			}
			t, err := s.Hub.Index().FindTicketByExternalRef(Adapter, repo+"#"+m[1])
			if err != nil {
				continue // ticket not mirrored (e.g. PRs disabled); skip
			}
			if err := s.importIssueComment(repo, t.ID, m[1], c); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Overlap by a minute so slightly-late comments are not missed; dedup is by external_id.
	st.since = started.Add(-time.Minute).Format(time.RFC3339)
	return nil
}

func (s *Syncer) syncPullReviewComments(ctx context.Context, repo string, st *projectState, started time.Time) error {
	path := fmt.Sprintf("repos/%s/pulls/comments?per_page=100&sort=created&direction=asc", repo)
	if st.prCommentsSince != "" {
		path += "&since=" + st.prCommentsSince
	}
	_, err := s.pages(ctx, st, path, false, func(body []byte) error {
		var items []ghPullReviewComment
		if err := json.Unmarshal(body, &items); err != nil {
			return fmt.Errorf("decode pr comments: %w", err)
		}
		for _, c := range items {
			m := issueNumRe.FindStringSubmatch(c.PullRequestURL)
			if m == nil || strings.TrimSpace(c.Body) == "" {
				continue
			}
			t, err := s.Hub.Index().FindTicketByExternalRef(Adapter, repo+"#"+m[1])
			if err != nil {
				continue // PR ticket not mirrored; skip
			}
			if err := s.importPullReviewComment(repo, t.ID, m[1], c); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	st.prCommentsSince = started.Add(-time.Minute).Format(time.RFC3339)
	return nil
}

func (s *Syncer) syncTrackedPRIssueComments(ctx context.Context, repo string, number int, ticketID string, st *projectState, started time.Time) error {
	path := fmt.Sprintf("repos/%s/issues/%d/comments?per_page=100&sort=created&direction=asc", repo, number)
	if st.since != "" {
		path += "&since=" + st.since
	}
	numStr := strconv.Itoa(number)
	// Never use conditional ETags on ascending comment streams.
	_, err := s.pages(ctx, st, path, false, func(body []byte) error {
		var items []ghComment
		if err := json.Unmarshal(body, &items); err != nil {
			return fmt.Errorf("decode comments: %w", err)
		}
		for _, c := range items {
			if strings.TrimSpace(c.Body) == "" {
				continue
			}
			if err := s.importIssueComment(repo, ticketID, numStr, c); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	st.since = started.Add(-time.Minute).Format(time.RFC3339)
	return nil
}

func (s *Syncer) syncTrackedPRReviewComments(ctx context.Context, repo string, number int, ticketID string, st *projectState, started time.Time) error {
	path := fmt.Sprintf("repos/%s/pulls/%d/comments?per_page=100&sort=created&direction=asc", repo, number)
	if st.prCommentsSince != "" {
		path += "&since=" + st.prCommentsSince
	}
	numStr := strconv.Itoa(number)
	// Never use conditional ETags on ascending comment streams.
	_, err := s.pages(ctx, st, path, false, func(body []byte) error {
		var items []ghPullReviewComment
		if err := json.Unmarshal(body, &items); err != nil {
			return fmt.Errorf("decode pr comments: %w", err)
		}
		for _, c := range items {
			if strings.TrimSpace(c.Body) == "" {
				continue
			}
			if err := s.importPullReviewComment(repo, ticketID, numStr, c); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	st.prCommentsSince = started.Add(-time.Minute).Format(time.RFC3339)
	return nil
}

func (s *Syncer) syncPullReviewBodies(ctx context.Context, repo string, number int, st *projectState) error {
	t, err := s.Hub.Index().FindTicketByExternalRef(Adapter, fmt.Sprintf("%s#%d", repo, number))
	if err != nil {
		return nil
	}
	path := fmt.Sprintf("repos/%s/pulls/%d/reviews?per_page=100", repo, number)
	// Conditional: an unchanged review listing answers 304, so nothing already imported is
	// fetched again. Its ETag lives in the project's etags, advanced only after every page.
	etags := map[string]string{}
	if st != nil {
		if st.etags == nil {
			st.etags = map[string]string{}
		}
		etags = st.etags
	}
	_, err = s.pagesWithETags(ctx, etags, path, true, func(body []byte) error {
		var reviews []ghPullReview
		if err := json.Unmarshal(body, &reviews); err != nil {
			return fmt.Errorf("decode pr reviews: %w", err)
		}
		for _, r := range reviews {
			if strings.TrimSpace(r.Body) == "" || r.ID == 0 {
				continue
			}
			if _, _, err := s.Hub.ImportExternalComment(t.ID, hub.ExternalCommentInput{
				Actor:       s.actor(),
				Author:      "github:" + r.User.Login,
				Body:        r.Body,
				ExternalID:  "pr-review:" + strconv.FormatInt(r.ID, 10),
				ExternalURL: r.HTMLURL,
				Provenance:  "github:" + repo,
				Trust:       model.TrustUntrusted,
				Sensitivity: model.SensitivityPublic,
				SourceRef:   fmt.Sprintf("%s#%d", repo, number),
				CreatedAt:   r.SubmittedAt,
			}); err != nil {
				return fmt.Errorf("pr review %d: %w", r.ID, err)
			}
		}
		return nil
	})
	return err
}

// pages fetches path and follows Link rel="next". When conditional, page 1 sends
// If-None-Match with the cached ETag and a 304 ends the walk at zero quota cost. That is only
// sound because callers list newest-updated first: any new or changed item moves to page 1 and
// changes its ETag, so a 304 on page 1 proves nothing past it changed either. Never use it
// with an ascending sort, where new items land on the last page.
func (s *Syncer) pages(ctx context.Context, st *projectState, path string, conditional bool, handle func([]byte) error) (bool, error) {
	return s.pagesWithETags(ctx, st.etags, path, conditional, handle)
}

func (s *Syncer) pagesWithETags(ctx context.Context, etags map[string]string, path string, conditional bool, handle func([]byte) error) (bool, error) {
	etagKey := path
	if i := strings.Index(path, "&since="); i >= 0 {
		etagKey = path[:i] // the watermark moves; the endpoint identity does not
	}
	return s.pagesWithETagKey(ctx, etags, etagKey, path, conditional, handle)
}

// pagesWithETagKey is pagesWithETags with an explicit cache key, for callers that cache a
// different view of the same endpoint than pagesWithETags does.
func (s *Syncer) pagesWithETagKey(ctx context.Context, etags map[string]string, etagKey, path string, conditional bool, handle func([]byte) error) (bool, error) {
	page := 1
	pending := ""
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		args := []string{"api", "-i", "--method", "GET"}
		p := path
		if page > 1 {
			p = fmt.Sprintf("%s&page=%d", path, page)
		} else if et := etags[etagKey]; conditional && et != "" {
			args = append(args, "-H", "If-None-Match: "+et)
		}
		args = append(args, p)
		out, err := s.run(ctx, args...)
		resp, perr := parseResponseAt(out, s.now())
		if perr == nil && resp.status == 304 {
			return page == 1, nil
		}
		if perr == nil && resp.isRateLimited() {
			return false, &rateLimitError{status: resp.status, retryAfter: capRateLimitBackoff(resp.limitDelay(s.now())), reason: limitReason(resp)}
		}
		if err != nil {
			if perr != nil && httpStatus(err) == 304 {
				return page == 1, nil
			}
			return false, err // keep the cached ETag; retry next tick
		}
		if perr != nil {
			return false, perr
		}
		if resp.status < 200 || resp.status > 299 {
			return false, fmt.Errorf("GET %s: HTTP %d", p, resp.status)
		}
		if err := handle(resp.body); err != nil {
			return false, err // ETag not advanced, so the next cycle reprocesses
		}
		if page == 1 && conditional && resp.etag != "" {
			pending = resp.etag
		}
		if !resp.hasNext {
			// Advance the cache only after every page was handled, so a failure retries all.
			if pending != "" {
				etags[etagKey] = pending
			}
			return false, nil
		}
		page++
	}
}

// maxRateLimitBackoff matches the governor's longest pause, so the backoff a caller logs
// is the pause actually in force.
const maxRateLimitBackoff = maxPause

type rateLimitError struct {
	status     int
	retryAfter time.Duration
	reason     string
	// shortCircuit marks an error the governor produced without sending a request, so
	// callers log it once at the start of a pause rather than once per repo per tick.
	shortCircuit bool
}

func isShortCircuit(err error) bool {
	var rl *rateLimitError
	return errors.As(err, &rl) && rl.shortCircuit
}

func (e *rateLimitError) Error() string {
	msg := fmt.Sprintf("github rate limit (HTTP %d)", e.status)
	if e.reason != "" {
		msg = "github rate limit: " + e.reason
	}
	if e.retryAfter > 0 {
		msg += fmt.Sprintf(" (pausing %s)", e.retryAfter.Round(time.Second))
	}
	return msg
}

func capRateLimitBackoff(d time.Duration) time.Duration {
	if d <= 0 {
		return 0
	}
	if d > maxRateLimitBackoff {
		return maxRateLimitBackoff
	}
	return d
}

func rateLimitBackoff(err error, fallback time.Duration) (time.Duration, bool) {
	var rl *rateLimitError
	if !errors.As(err, &rl) {
		return 0, false
	}
	if rl.retryAfter > 0 {
		return capRateLimitBackoff(rl.retryAfter), true
	}
	if fallback > 0 {
		return capRateLimitBackoff(fallback), true
	}
	return maxRateLimitBackoff, true
}

type response struct {
	status     int
	etag       string
	hasNext    bool
	retryAfter time.Duration
	body       []byte

	// x-ratelimit-* headers (zero when GitHub did not send them).
	rlLimit     int
	rlRemaining int
	rlReset     time.Time
	rlResource  string
	rlSeen      bool
}

func (r response) isRateLimited() bool {
	return r.status == 429 || (r.status == 403 && (r.retryAfter > 0 || r.exhausted() || isRateLimitMessage(string(r.body))))
}

// exhausted reports a primary-limit answer: GitHub sends x-ratelimit-remaining: 0 (and no
// Retry-After) when the hourly quota is spent.
func (r response) exhausted() bool { return r.rlSeen && r.rlRemaining == 0 }

// limitDelay is how long to stay away after a rate-limited answer: Retry-After when sent,
// else until the quota resets, else a conservative fallback. Zero when not rate limited.
func (r response) limitDelay(now time.Time) time.Duration {
	if !r.isRateLimited() {
		return 0
	}
	if r.retryAfter > 0 {
		return r.retryAfter
	}
	if !r.rlReset.IsZero() && r.rlReset.After(now) {
		return r.rlReset.Sub(now)
	}
	return fallbackPause
}

var nextRe = regexp.MustCompile(`<[^>]*>;\s*rel="next"`)

// parseResponse splits `gh api -i` output (status line, headers, blank line, body).
func parseResponse(out []byte) (response, error) {
	return parseResponseAt(out, time.Now())
}

func parseResponseAt(out []byte, now time.Time) (response, error) {
	var r response
	raw := strings.ReplaceAll(string(out), "\r\n", "\n")
	head, body, _ := strings.Cut(raw, "\n\n")
	lines := strings.Split(head, "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "HTTP/") {
		return r, errors.New("unexpected gh api output: missing HTTP status line")
	}
	fields := strings.Fields(lines[0])
	if len(fields) < 2 {
		return r, fmt.Errorf("bad status line %q", lines[0])
	}
	code, err := strconv.Atoi(fields[1])
	if err != nil {
		return r, fmt.Errorf("bad status line %q", lines[0])
	}
	r.status = code
	for _, l := range lines[1:] {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "etag":
			r.etag = strings.TrimSpace(v)
		case "link":
			r.hasNext = nextRe.MatchString(v)
		case "retry-after":
			r.retryAfter = parseRetryAfterHeader(v, now)
		case "x-ratelimit-limit":
			r.rlLimit, _ = strconv.Atoi(strings.TrimSpace(v))
		case "x-ratelimit-remaining":
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				r.rlRemaining, r.rlSeen = n, true
			}
		case "x-ratelimit-reset":
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && n > 0 {
				r.rlReset = time.Unix(n, 0)
			}
		case "x-ratelimit-resource":
			r.rlResource = strings.ToLower(strings.TrimSpace(v))
		}
	}
	r.body = []byte(body)
	return r, nil
}

func parseRetryAfterHeader(v string, now time.Time) time.Duration {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" {
		return 0
	}
	if secs, err := strconv.Atoi(trimmed); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(trimmed); err == nil {
		if now.IsZero() {
			now = time.Now()
		}
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

func labelNames(ls []ghLabel) []string {
	out := make([]string, 0, len(ls))
	for _, l := range ls {
		out = append(out, l.Name)
	}
	return out
}

func issueKind(labels []string) string {
	for _, l := range labels {
		switch strings.ToLower(l) {
		case "bug", "feature", "question":
			return strings.ToLower(l)
		}
	}
	return "discussion"
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// PublishResult holds the permalink and numeric comment ID returned by `gh issue/pr comment`.
type PublishResult struct {
	ExternalID  string
	ExternalURL string
}

// Publisher posts outbound comments to GitHub Issues and Pull Requests via `gh`.
type Publisher struct {
	Runner Runner
}

// NewPublisher returns a Publisher using the real `gh` binary.
func NewPublisher() *Publisher {
	return &Publisher{Runner: ExecRunner{}}
}

// PublishComment delegates to a Publisher backed by s.Runner.
func (s *Syncer) PublishComment(ctx context.Context, ref model.ExternalRef, body string) (PublishResult, error) {
	return (&Publisher{Runner: s.Runner}).PublishComment(ctx, ref, body)
}

// CloseIssue delegates to a Publisher backed by s.Runner.
func (s *Syncer) CloseIssue(ctx context.Context, repo string, issueNumber int) error {
	return (&Publisher{Runner: s.Runner}).CloseIssue(ctx, repo, issueNumber)
}

var issueCommentRe = regexp.MustCompile(`^issuecomment-(\d+)$`)

// PublishComment posts body to the GitHub issue or pull request identified by ref.
// It validates ref and body before invoking `gh`, never retries failed `gh` calls,
// and parses the returned permalink as ExternalURL and its #issuecomment-<id> fragment
// as ExternalID for inbound poll deduplication.
func (p *Publisher) PublishComment(ctx context.Context, ref model.ExternalRef, body string) (PublishResult, error) {
	if p == nil || p.Runner == nil {
		return PublishResult{}, errors.New("github publisher: runner is nil")
	}
	if strings.TrimSpace(body) == "" {
		return PublishResult{}, errors.New("comment body cannot be empty")
	}
	if ref.Adapter != "" && ref.Adapter != Adapter {
		return PublishResult{}, fmt.Errorf("unsupported external_ref adapter %q", ref.Adapter)
	}
	repo, numStr, ok := strings.Cut(ref.Key, "#")
	if !ok || !repoRe.MatchString(repo) {
		return PublishResult{}, fmt.Errorf("invalid github external_ref key %q (want owner/repo#<number>)", ref.Key)
	}
	num, err := strconv.Atoi(numStr)
	if err != nil || num <= 0 || strconv.Itoa(num) != numStr {
		return PublishResult{}, fmt.Errorf("invalid github external_ref key %q (want owner/repo#<number>)", ref.Key)
	}
	var subcmd string
	switch ref.Kind {
	case "pr":
		subcmd = "pr"
	case "issue", "":
		subcmd = "issue"
	default:
		return PublishResult{}, fmt.Errorf("unsupported github external_ref kind %q", ref.Kind)
	}
	out, err := p.Runner.Run(ctx, subcmd, "comment", numStr, "--repo", repo, "--body", body)
	if err != nil {
		return PublishResult{}, fmt.Errorf("gh %s comment %s: %w", subcmd, ref.Key, err)
	}
	return parseCommentPermalink(out)
}

func parseCommentPermalink(out []byte) (PublishResult, error) {
	raw := strings.TrimSpace(string(out))
	if raw == "" {
		return PublishResult{}, errors.New("gh comment returned empty output")
	}
	var permalink string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "https://") || strings.HasPrefix(line, "http://") {
			permalink = line
		}
	}
	if permalink == "" {
		return PublishResult{}, fmt.Errorf("unexpected gh comment output %q: missing permalink URL", raw)
	}
	u, err := url.Parse(permalink)
	if err != nil || u.Host == "" {
		return PublishResult{}, fmt.Errorf("invalid gh comment permalink %q", permalink)
	}
	m := issueCommentRe.FindStringSubmatch(u.Fragment)
	if m == nil {
		return PublishResult{}, fmt.Errorf("gh comment permalink %q missing #issuecomment-<id> fragment", permalink)
	}
	return PublishResult{
		ExternalID:  m[1],
		ExternalURL: permalink,
	}, nil
}

// GitHubStatus describes the host's readiness for outbound GitHub issue creation.
type GitHubStatus struct {
	GHInstalled     bool   `json:"gh_installed"`
	GHVersion       string `json:"gh_version,omitempty"`
	InstallHint     string `json:"install_hint,omitempty"`
	GHAuthenticated bool   `json:"gh_authenticated"`
	GHUser          string `json:"gh_user,omitempty"`
	AuthHint        string `json:"auth_hint,omitempty"`
	UpstreamEnabled bool   `json:"upstream_enabled"`
	Ready           bool   `json:"ready"`
	ReadOnly        bool   `json:"read_only"`
	// Siding is the siding slug readiness was evaluated for, when the request named one.
	Siding string `json:"siding,omitempty"`
	// EnabledSidings lists the sidings opted in via github_upstream.sidings.
	EnabledSidings []string `json:"enabled_sidings,omitempty"`
	// RateLimit is always present: the poller's request counts, whether the quota is known,
	// and the sync loop's heartbeat, so a quiet poller is never mistaken for a dead one.
	RateLimit *RateLimitState `json:"rate_limit,omitempty"`
}

var ghAuthUserRe = regexp.MustCompile(`(?i)Logged in to \S+ (?:account|as) ([^\s(]+)`)

func ghInstallHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "brew install gh"
	case "windows":
		return "winget install --id GitHub.cli"
	default:
		return "pacman -S github-cli / apt install gh"
	}
}

func firstNonEmptyLine(b []byte) string {
	for _, line := range strings.Split(string(b), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func parseGHAuthUser(out []byte) string {
	if m := ghAuthUserRe.FindSubmatch(out); len(m) > 1 {
		return string(m[1])
	}
	return ""
}

// ProbeStatus checks `gh --version` and `gh auth status` via r and combines them with
// upstreamEnabled and readOnly to report host readiness for upstream GitHub issue creation.
func ProbeStatus(ctx context.Context, r Runner, upstreamEnabled, readOnly bool) GitHubStatus {
	if r == nil {
		r = ExecRunner{}
	}
	st := GitHubStatus{
		UpstreamEnabled: upstreamEnabled,
		ReadOnly:        readOnly,
	}
	verOut, err := r.Run(ctx, "--version")
	if err != nil {
		st.InstallHint = ghInstallHint()
		return st
	}
	st.GHInstalled = true
	st.GHVersion = firstNonEmptyLine(verOut)

	authOut, err := r.Run(ctx, "auth", "status")
	if err != nil {
		st.AuthHint = "gh auth login"
		return st
	}
	st.GHAuthenticated = true
	st.GHUser = parseGHAuthUser(authOut)
	st.Ready = st.GHInstalled && st.GHAuthenticated && st.UpstreamEnabled
	return st
}

// IssueResult holds the created GitHub issue number, URL, and canonical external key.
type IssueResult struct {
	Number int
	URL    string
	Key    string
}

var createdIssueURLRe = regexp.MustCompile(`^/[^/]+/[^/]+/issues/(\d+)$`)

// CreateIssue creates a new GitHub issue via `gh issue create --repo <owner/repo> --title <title> --body <body>`.
// It validates repo and title before invoking `gh`, never retries failed calls, and parses
// the created issue URL and number from `gh`'s output.
func (p *Publisher) CreateIssue(ctx context.Context, repo, title, body string) (IssueResult, error) {
	if p == nil || p.Runner == nil {
		return IssueResult{}, errors.New("github publisher: runner is nil")
	}
	repo = strings.TrimSpace(repo)
	if !repoRe.MatchString(repo) {
		return IssueResult{}, fmt.Errorf("invalid github repo %q (want owner/repo)", repo)
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return IssueResult{}, errors.New("issue title cannot be empty")
	}
	out, err := p.Runner.Run(ctx, "issue", "create", "--repo", repo, "--title", title, "--body", body)
	if err != nil {
		return IssueResult{}, fmt.Errorf("gh issue create %s: %w", repo, err)
	}
	return parseCreatedIssueURL(repo, out)
}

// CloseIssue closes a GitHub issue via `gh issue close <num> --repo <owner/repo>`.
// It validates repo and issueNumber before invoking `gh` and never retries failed calls.
func (p *Publisher) CloseIssue(ctx context.Context, repo string, issueNumber int) error {
	if p == nil || p.Runner == nil {
		return errors.New("github publisher: runner is nil")
	}
	repo = strings.TrimSpace(repo)
	if !repoRe.MatchString(repo) {
		return fmt.Errorf("invalid github repo %q (want owner/repo)", repo)
	}
	if issueNumber <= 0 {
		return fmt.Errorf("invalid github issue number %d (want > 0)", issueNumber)
	}
	if _, err := p.Runner.Run(ctx, "issue", "close", strconv.Itoa(issueNumber), "--repo", repo); err != nil {
		return fmt.Errorf("gh issue close %s#%d: %w", repo, issueNumber, err)
	}
	return nil
}

func parseCreatedIssueURL(repo string, out []byte) (IssueResult, error) {
	raw := strings.TrimSpace(string(out))
	if raw == "" {
		return IssueResult{}, errors.New("gh issue create returned empty output")
	}
	var issueURL string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "https://") || strings.HasPrefix(line, "http://") {
			issueURL = line
		}
	}
	if issueURL == "" {
		return IssueResult{}, fmt.Errorf("unexpected gh issue create output %q: missing issue URL", raw)
	}
	u, err := url.Parse(issueURL)
	if err != nil || u.Host == "" {
		return IssueResult{}, fmt.Errorf("invalid gh issue URL %q", issueURL)
	}
	path := strings.TrimRight(u.Path, "/")
	m := createdIssueURLRe.FindStringSubmatch(path)
	if m == nil {
		return IssueResult{}, fmt.Errorf("gh issue URL %q missing /<owner>/<repo>/issues/<number> path", issueURL)
	}
	num, err := strconv.Atoi(m[1])
	if err != nil || num <= 0 {
		return IssueResult{}, fmt.Errorf("invalid gh issue number in URL %q", issueURL)
	}
	return IssueResult{
		Number: num,
		URL:    issueURL,
		Key:    fmt.Sprintf("%s#%d", repo, num),
	}, nil
}

// PrefilledIssueURL returns a pre-filled GitHub new-issue URL for zero-dead-end browser fallback,
// or "" if repo is not a valid owner/repo slug.
func PrefilledIssueURL(repo, title, body string) string {
	repo = NormalizeGitHubRepo(repo)
	if repo == "" {
		return ""
	}
	q := url.Values{}
	if title != "" {
		q.Set("title", title)
	}
	if body != "" {
		q.Set("body", body)
	}
	u := "https://github.com/" + repo + "/issues/new"
	if enc := q.Encode(); enc != "" {
		u += "?" + enc
	}
	return u
}

// NormalizeGitHubRepo returns the canonical owner/repo for raw, accepting owner/repo,
// github.com/owner/repo, https?://github.com/owner/repo, and trailing "/" or ".git"
// variants. It returns "" when raw does not name a valid owner/repo.
func NormalizeGitHubRepo(raw string) string {
	s := strings.TrimSpace(raw)
	scheme := false
	for _, prefix := range []string{"https://", "http://"} {
		if strings.HasPrefix(strings.ToLower(s), prefix) {
			s = s[len(prefix):]
			scheme = true
			break
		}
	}
	switch {
	case strings.HasPrefix(strings.ToLower(s), "github.com/"):
		s = s[len("github.com/"):]
	case scheme:
		// A URL must point at github.com; any other host is not a GitHub repo.
		return ""
	case strings.Contains(strings.SplitN(s, "/", 2)[0], "."):
		// GitHub owner names never contain dots, so a dotted first segment names another host.
		return ""
	}
	s = strings.TrimRight(s, "/")
	if len(s) >= len(".git") && strings.EqualFold(s[len(s)-len(".git"):], ".git") {
		s = s[:len(s)-len(".git")]
	}
	s = strings.TrimRight(s, "/")
	if strings.Contains(s, "..") {
		return ""
	}
	if !repoRe.MatchString(s) {
		return ""
	}
	return s
}

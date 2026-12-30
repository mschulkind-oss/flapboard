package github

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Rate-limit budgeting for the GitHub poller.
//
// GitHub gives an authenticated user 5,000 core requests per hour (Search is separate and
// far smaller: 30 per minute). That quota is shared by everything that user does:
// this poller, the user's own `gh`, other agents and CI watchers. The poller therefore:
//
//   - reads the live quota from the x-ratelimit-* headers of every response, so it never
//     guesses the limit;
//   - pauses until the quota resets when GitHub says it is exhausted (primary limit) or
//     sends Retry-After (secondary limit), instead of retrying every poll interval;
//   - keeps a reserve (20% of the limit) for other users of the same account: "paid"
//     requests (anything that is not a conditional request) stop when the remaining quota
//     falls below the reserve, while conditional requests, which cost nothing when the
//     answer is 304 Not Modified, keep flowing until the quota is nearly gone.

const (
	resourceCore   = "core"
	resourceSearch = "search"

	// reserveDivisor sets the share of each resource's limit kept for other users of the
	// same GitHub account.
	reserveDivisor = 5
	// probeFloor is the remaining quota below which even conditional requests stop.
	probeFloor = 25
	// fallbackPause is used when GitHub reports a limit without any reset information.
	fallbackPause = 5 * time.Minute
	// maxPause bounds a pause so a bogus reset header cannot park the poller forever.
	maxPause = 65 * time.Minute

	// quietIntervalCap is the slowest cadence for a repo with no activity.
	quietIntervalCap = 5 * time.Minute

	// budgetSummaryEvery is how often the poller logs one line with its quota and request counts.
	budgetSummaryEvery = 5 * time.Minute
)

// RateLimitState is a point-in-time view of the poller's GitHub quota, for doctor, the
// status endpoint and the Web UI.
type RateLimitState struct {
	Resource    string `json:"resource"`
	Limit       int    `json:"limit,omitempty"`
	Remaining   int    `json:"remaining,omitempty"`
	ResetAt     string `json:"reset_at,omitempty"`
	PausedUntil string `json:"paused_until,omitempty"`
	PauseReason string `json:"pause_reason,omitempty"`
	// PaidLastHour counts responses that spent quota; FreeLastHour counts 304 Not Modified
	// answers that did not.
	PaidLastHour int `json:"paid_last_hour"`
	FreeLastHour int `json:"free_last_hour"`
	// QuotaKnown is true once any response carried x-ratelimit headers. When false, Limit
	// and Remaining are zero because they are unknown, not because the quota is spent.
	QuotaKnown bool `json:"quota_known"`
	// RequestsTotal counts every governed request since the process started; LastRequestAt
	// and LastError (with LastErrorAt) say what the poller most recently did.
	RequestsTotal int    `json:"requests_total"`
	LastRequestAt string `json:"last_request_at,omitempty"`
	LastError     string `json:"last_error,omitempty"`
	LastErrorAt   string `json:"last_error_at,omitempty"`
	// Poller is what the sync loop itself reports, so "no requests" can be told apart from
	// "loop not running" and "nothing due".
	Poller PollerState `json:"poller"`
}

// PollerState is the sync loop's own heartbeat.
type PollerState struct {
	Running     bool   `json:"running"`
	StartedAt   string `json:"started_at,omitempty"`
	Cycles      int    `json:"cycles"`
	LastCycleAt string `json:"last_cycle_at,omitempty"`
	Repos       int    `json:"repos_tracked"`
	Idle        int    `json:"repos_idle"`
}

var pollerBeat struct {
	mu                  sync.Mutex
	running             bool
	started, lastCycle  time.Time
	cycles, repos, idle int
}

func pollerSnapshot() PollerState {
	b := &pollerBeat
	b.mu.Lock()
	defer b.mu.Unlock()
	ps := PollerState{Running: b.running, Cycles: b.cycles, Repos: b.repos, Idle: b.idle}
	if !b.started.IsZero() {
		ps.StartedAt = b.started.UTC().Format(time.RFC3339)
	}
	if !b.lastCycle.IsZero() {
		ps.LastCycleAt = b.lastCycle.UTC().Format(time.RFC3339)
	}
	return ps
}

// Limited reports whether the poller is currently paused by a rate limit.
func (s RateLimitState) Limited() bool { return s.PausedUntil != "" }

type resourceQuota struct {
	limit, remaining int
	reset            time.Time
	pausedUntil      time.Time
	reason           string
	// misses counts consecutive pauses that came with no reset information (so the pause
	// length was a guess); each one doubles the next guess until a request succeeds.
	misses int
	// resumePending is set while a pause is in force and consumed by resumed().
	resumePending bool
}

// Governor tracks GitHub quota across the poller's requests. The zero value is ready to use.
type Governor struct {
	mu   sync.Mutex
	res  map[string]*resourceQuota
	paid []time.Time
	free []time.Time

	total              int
	lastReq, lastErrAt time.Time
	lastErr            string
	headersSeen        bool
}

// DefaultGovernor is shared by every Syncer built with New, so the server can report the
// quota without holding a reference to the Syncer.
var DefaultGovernor = &Governor{}

func (g *Governor) quota(resource string) *resourceQuota {
	if g.res == nil {
		g.res = map[string]*resourceQuota{}
	}
	q := g.res[resource]
	if q == nil {
		q = &resourceQuota{}
		g.res[resource] = q
	}
	return q
}

// resourceFor maps a gh api path to the GitHub rate-limit resource it draws from.
func resourceFor(args []string) string {
	if len(args) > 0 {
		path := args[len(args)-1]
		if strings.HasPrefix(path, "search/") {
			return resourceSearch
		}
	}
	return resourceCore
}

// isConditional reports whether args carry an If-None-Match header, which makes a 304
// answer free of charge.
func isConditional(args []string) bool {
	for i, a := range args {
		if a == "-H" && i+1 < len(args) && strings.HasPrefix(strings.ToLower(args[i+1]), "if-none-match:") {
			return true
		}
	}
	return false
}

// before returns a *rateLimitError when the request must not be sent right now.
func (g *Governor) before(resource string, conditional bool, now time.Time) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	q := g.quota(resource)
	if now.Before(q.pausedUntil) {
		return &rateLimitError{status: 429, retryAfter: q.pausedUntil.Sub(now), reason: q.reason, shortCircuit: true}
	}
	if q.limit == 0 || !now.Before(q.reset) {
		return nil // quota unknown, or it has reset since the last response
	}
	// The paid floor is the share of the limit held back from everyone. A conditional request
	// may dip lower, but never below that share: with a small limit (Search: 30) the fixed
	// probeFloor would otherwise exceed the paid floor.
	floor := min(probeFloor, q.limit/reserveDivisor)
	if !conditional {
		floor = q.limit / reserveDivisor
	}
	if q.remaining < floor {
		why := "budget reserve: " + strconv.Itoa(q.remaining) + " of " + strconv.Itoa(q.limit) + " " + resource + " requests left"
		return &rateLimitError{status: 429, retryAfter: q.reset.Sub(now), reason: why, shortCircuit: true}
	}
	return nil
}

// after records the outcome of a request. out is the raw `gh api -i` output (headers
// included), err the runner error. It returns a one-line, log-ready note when the request
// started a pause, so an operator can see exactly what GitHub said and what was decided.
func (g *Governor) after(resource string, out []byte, err error, now time.Time) string {
	resp, perr := parseResponseAt(out, now)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.total++
	g.lastReq = now
	// A healthy 304 makes gh exit 1 ("exit status 1"); that is not an error worth recording.
	healthy304 := perr == nil && resp.status == 304
	if err != nil && !healthy304 {
		g.lastErr, g.lastErrAt = clipErr(err, 160), now
	}
	q := g.quota(resource)
	if perr == nil {
		if resp.rlResource != "" {
			resource = resp.rlResource
			q = g.quota(resource)
		}
		if resp.rlLimit > 0 {
			g.headersSeen = true
			q.limit, q.remaining = resp.rlLimit, resp.rlRemaining
			if !resp.rlReset.IsZero() {
				q.reset = resp.rlReset
			}
		}
		if resp.status == 304 {
			g.free = append(g.free, now)
		} else if resp.status >= 200 && resp.status < 300 {
			g.paid = append(g.paid, now)
		}
		if resp.status >= 200 && resp.status < 400 {
			q.misses = 0
		}
		g.pruneLocked(now)
		if delay := resp.limitDelay(now); delay > 0 {
			source := "headers"
			if resp.retryAfter <= 0 && (resp.rlReset.IsZero() || !resp.rlReset.After(now)) {
				source = "no reset header"
				delay = g.guessLocked(q, delay)
			}
			until := g.pauseLocked(q, now, delay, limitReason(resp))
			return fmt.Sprintf("PAUSED %s until %s (%s): HTTP %d, %s, source=%s, remaining=%d/%d, reset=%s, stdout=%q, err=%q",
				resource, until.UTC().Format("15:04:05Z"), delay.Round(time.Second), resp.status, limitReason(resp), source,
				resp.rlRemaining, resp.rlLimit, fmtTime(resp.rlReset), clip(string(out), 160), clipErr(err, 160))
		}
		return ""
	}
	// No parseable response (for example gh failed before printing headers). GitHub's
	// message is the only signal left.
	if err != nil && isRateLimitMessage(err.Error()) {
		until := fallbackPause
		source := "message only, no reset known"
		if !q.reset.IsZero() && q.reset.After(now) {
			until = q.reset.Sub(now)
			source = "message, last known reset"
		} else {
			until = g.guessLocked(q, until)
		}
		end := g.pauseLocked(q, now, until, "GitHub reported the API rate limit exceeded")
		return fmt.Sprintf("PAUSED %s until %s (%s): %s, source=%s, stdout=%q, err=%q",
			resource, end.UTC().Format("15:04:05Z"), until.Round(time.Second), "GitHub reported the API rate limit exceeded", source,
			clip(string(out), 160), clipErr(err, 160))
	}
	return ""
}

// guessLocked lengthens a guessed (header-less) pause on repeated misses: 5m, 10m, 20m, up
// to maxPause, so a limit GitHub never describes cannot be probed every few minutes forever.
func (g *Governor) guessLocked(q *resourceQuota, base time.Duration) time.Duration {
	d := base
	for i := 0; i < q.misses && d < maxPause; i++ {
		d *= 2
	}
	q.misses++
	if d > maxPause {
		d = maxPause
	}
	return d
}

// resumed returns a one-time log note when a pause for resource has just ended.
func (g *Governor) resumed(resource string, now time.Time) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	q := g.quota(resource)
	if !q.resumePending || now.Before(q.pausedUntil) {
		return ""
	}
	q.resumePending = false
	return fmt.Sprintf("RESUMED %s after pause (%s); next request will show whether GitHub accepts it", resource, q.reason)
}

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return t.UTC().Format("15:04:05Z")
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func clipErr(err error, n int) string {
	if err == nil {
		return ""
	}
	return clip(err.Error(), n)
}

func (g *Governor) pauseLocked(q *resourceQuota, now time.Time, d time.Duration, reason string) time.Time {
	if d > maxPause {
		d = maxPause
	}
	until := now.Add(d)
	if until.After(q.pausedUntil) {
		q.pausedUntil = until
		q.reason = reason
		q.resumePending = true
	}
	return q.pausedUntil
}

func limitReason(r response) string {
	if r.retryAfter > 0 {
		return "GitHub asked to slow down (Retry-After)"
	}
	return "GitHub API quota exhausted until reset"
}

func isRateLimitMessage(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "rate limit exceeded") || strings.Contains(m, "secondary rate limit")
}

func (g *Governor) pruneLocked(now time.Time) {
	cut := now.Add(-time.Hour)
	g.paid = pruneBefore(g.paid, cut)
	g.free = pruneBefore(g.free, cut)
}

func pruneBefore(ts []time.Time, cut time.Time) []time.Time {
	i := 0
	for i < len(ts) && ts[i].Before(cut) {
		i++
	}
	return ts[i:]
}

// Snapshot returns the current quota view for the core resource (the one the poller
// spends), plus the search resource's pause when it is the binding constraint.
func (g *Governor) Snapshot(now time.Time) RateLimitState {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.pruneLocked(now)
	st := RateLimitState{Resource: resourceCore, PaidLastHour: len(g.paid), FreeLastHour: len(g.free),
		QuotaKnown: g.headersSeen, RequestsTotal: g.total, LastError: g.lastErr, Poller: pollerSnapshot()}
	if !g.lastReq.IsZero() {
		st.LastRequestAt = g.lastReq.UTC().Format(time.RFC3339)
	}
	if !g.lastErrAt.IsZero() {
		st.LastErrorAt = g.lastErrAt.UTC().Format(time.RFC3339)
	}
	pick := g.quota(resourceCore)
	if s := g.quota(resourceSearch); now.Before(s.pausedUntil) && !now.Before(pick.pausedUntil) {
		pick = s
		st.Resource = resourceSearch
	}
	st.Limit, st.Remaining = pick.limit, pick.remaining
	if !pick.reset.IsZero() && now.Before(pick.reset) {
		st.ResetAt = pick.reset.UTC().Format(time.RFC3339)
	} else if !pick.reset.IsZero() {
		st.Remaining = st.Limit // the window has reset since the last response
	}
	if now.Before(pick.pausedUntil) {
		st.PausedUntil = pick.pausedUntil.UTC().Format(time.RFC3339)
		st.PauseReason = pick.reason
	}
	return st
}

// CurrentRateLimit reports the shared poller's quota state.
func CurrentRateLimit() RateLimitState { return DefaultGovernor.Snapshot(time.Now()) }

// adaptiveInterval slows a repo that keeps answering "nothing changed": one extra base
// interval per quiet cycle, up to quietIntervalCap. Any activity resets it to base. A base
// above the cap is respected as configured.
func adaptiveInterval(base time.Duration, quiet int) time.Duration {
	if quiet <= 0 || base <= 0 {
		return base
	}
	max := quietIntervalCap
	if base > max {
		return base
	}
	d := base * time.Duration(1+quiet)
	if d > max {
		d = max
	}
	return d
}

// budgetSummary is the periodic one-line status the poller writes to the log, so quota use
// can be read from the journal without querying anything.
func (s *Syncer) budgetSummary(now time.Time) string {
	st := s.governor().Snapshot(now)
	s.mu.Lock()
	tracked := len(s.projects)
	quiet := 0
	for _, p := range s.projects {
		if p.quiet > 0 {
			quiet++
		}
	}
	s.mu.Unlock()
	line := fmt.Sprintf("budget: %d paid + %d free (304) requests in the last hour", st.PaidLastHour, st.FreeLastHour)
	if st.Limit > 0 {
		line += fmt.Sprintf("; %s quota %d/%d left, resets %s", st.Resource, st.Remaining, st.Limit, st.ResetAt)
	} else {
		line += "; quota unknown (no rate-limit headers seen yet)"
	}
	if st.Limited() {
		line += fmt.Sprintf("; PAUSED until %s (%s)", st.PausedUntil, st.PauseReason)
	}
	return line + fmt.Sprintf("; %d repos tracked, %d idle (backing off)", tracked, quiet)
}

// recordCycle stamps the sync loop's heartbeat after each pass.
func (s *Syncer) recordCycle() {
	s.mu.Lock()
	tracked, quiet := len(s.projects), 0
	for _, p := range s.projects {
		if p.quiet > 0 {
			quiet++
		}
	}
	s.mu.Unlock()
	b := &pollerBeat
	b.mu.Lock()
	b.cycles++
	b.lastCycle = s.now()
	b.repos, b.idle = tracked, quiet
	b.mu.Unlock()
}

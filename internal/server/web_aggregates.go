package server

import (
	"slices"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// webAggregates answers request-scoped Web UI aggregate questions for one read gate.
//
// Discovery and ticket-read are kept apart: discoverable drives project-level surfaces and the
// roadmap count (policy.ActionProjectDiscover plus per-entry policy.ActionRoadmapRead), while
// allowed drives every policy.ActionTicketRead aggregate. When no conditional rule can change
// per-ticket access (fast path), aggregates are delegated to the allowlist-scoped index
// primitives. When conditional rules exist (Go path), they are recomputed over the permitted
// tickets so conditionally allowed tickets count and conditionally forbidden ones do not. Any
// error or unloadable catalog fails closed to empty or zeroed results.
type webAggregates struct {
	s              *Server
	gate           *readGate
	discoverable   []string
	allowed        []string
	hasConditional bool
	ok             bool

	permittedLoaded bool
	permitted       []model.Ticket

	// outbox memoizes the request's pending Outbox selection, shared by the page and sidebar.
	outbox *outboxSelection
}

// newWebAggregates captures the request's discovery and ticket-read candidate sets once.
func (s *Server) newWebAggregates(gate *readGate) *webAggregates {
	w := &webAggregates{s: s, gate: gate, discoverable: []string{}, allowed: []string{}}
	if gate == nil || s == nil || s.hub == nil {
		return w
	}
	w.discoverable = gate.discoverableProjects()
	w.allowed, w.hasConditional, w.ok = gate.candidateProjects(nil)
	return w
}

// ready lazily loads the permitted tickets once per request, only on the conditional path. A failed
// load fails the request closed: every helper then answers empty. It reports whether results may
// be computed from the candidates.
func (w *webAggregates) ready() bool {
	if !w.hasConditional || !w.ok || w.permittedLoaded {
		return w.ok
	}
	w.permittedLoaded = true
	if len(w.allowed) == 0 {
		return true
	}
	// IncludeRoadmap mirrors the index's unfiltered ticket scans; helpers exclude roadmap kind
	// explicitly wherever index.ForProjects does.
	tks, err := w.s.hub.ListTickets(index.ListFilter{Projects: w.allowed, IncludeRoadmap: true})
	if err != nil {
		w.ok, w.allowed, w.permitted = false, []string{}, nil
		return false
	}
	for _, tk := range tks {
		if w.gate.allowsTicket(tk) {
			w.permitted = append(w.permitted, tk)
		}
	}
	return true
}

// permittedTickets returns the ticket-read-permitted tickets; call ready first.
func (w *webAggregates) permittedTickets() []model.Ticket {
	return w.permitted
}

func (w *webAggregates) isExternal(slug string) bool {
	p, ok := w.gate.projects[slug]
	return ok && p.EffectiveType() == model.BoardTypeExternal
}

func isActiveStatus(status string) bool {
	switch status {
	case "open", "triaged", "in_progress", "needs_info":
		return true
	}
	return false
}

// projectSummaries retains discoverable projects from all (the index project listing). Ticket
// counts are zeroed for projects outside the ticket-read candidates and recomputed on the Go path.
func (w *webAggregates) projectSummaries(all []model.ProjectSummary) []model.ProjectSummary {
	out := []model.ProjectSummary{}
	disc := make(map[string]bool, len(w.discoverable))
	for _, s := range w.discoverable {
		disc[s] = true
	}
	allowed := make(map[string]bool, len(w.allowed))
	for _, s := range w.allowed {
		allowed[s] = true
	}
	counts := map[string][2]int{}
	if w.hasConditional && w.ready() {
		for _, tk := range w.permittedTickets() {
			if tk.Kind == model.KindRoadmap {
				continue
			}
			c := counts[tk.Project]
			if tk.Status != "resolved" && tk.Status != "closed" && tk.Status != "wontfix" {
				c[0]++
			}
			c[1]++
			counts[tk.Project] = c
		}
	}
	for _, ps := range all {
		slug := ps.Project.Slug
		if !disc[slug] {
			continue
		}
		switch {
		case !w.ok || !allowed[slug]:
			ps.OpenCount, ps.TotalCount = 0, 0
		case w.hasConditional:
			c := counts[slug]
			ps.OpenCount, ps.TotalCount = c[0], c[1]
		}
		out = append(out, ps)
	}
	return out
}

// flowWindowShell returns zeroed flow stats with bucket layout matching index.FlowStatsForProjects,
// plus the window bounds used by the Go path.
func flowWindowShell(window string, now time.Time) (index.FlowStats, time.Time, time.Time, time.Duration) {
	win := index.NormalizeFlowWindow(window)
	var numBuckets int
	var bucketDur time.Duration
	var unit string
	switch win {
	case "6h":
		numBuckets, bucketDur, unit = 12, 30*time.Minute, "30m"
	case "7d":
		numBuckets, bucketDur, unit = 7, 24*time.Hour, "day"
	default:
		numBuckets, bucketDur, unit = 24, time.Hour, "hr"
	}
	now = now.UTC()
	var windowEnd time.Time
	if win == "7d" {
		todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		windowEnd = todayStart.Add(24 * time.Hour)
	} else {
		windowEnd = now.Truncate(bucketDur).Add(bucketDur)
	}
	windowStart := windowEnd.Add(-time.Duration(numBuckets) * bucketDur)
	fs := index.FlowStats{
		WindowKey:      win,
		WindowLabel:    win,
		BucketUnit:     unit,
		CreatedBuckets: make([]int, numBuckets),
		ClearedBuckets: make([]int, numBuckets),
		BucketTimes:    make([]time.Time, numBuckets),
	}
	for i := range numBuckets {
		fs.BucketTimes[i] = windowStart.Add(time.Duration(i) * bucketDur)
	}
	return fs, windowStart, windowEnd, bucketDur
}

// flowStats mirrors index.FlowStatsForProjects. An explicit project outside the candidates, or a
// global view with no candidates, yields the zeroed shell (no existence oracle).
func (w *webAggregates) flowStats(project, window string) index.FlowStats {
	now := time.Now()
	if !w.hasConditional {
		allowed := w.allowed
		if !w.ok {
			allowed = []string{}
		}
		fs, err := w.s.hub.FlowStatsForProjects(project, allowed, window)
		if err != nil {
			shell, _, _, _ := flowWindowShell(window, now)
			return shell
		}
		return fs
	}
	fs, windowStart, windowEnd, bucketDur := flowWindowShell(window, now)
	ok := w.ready()
	allowed := make(map[string]bool, len(w.allowed))
	for _, s := range w.allowed {
		allowed[s] = true
	}
	denied := !ok ||
		(project != "" && !allowed[project]) ||
		(project == "" && len(w.allowed) == 0)
	if denied {
		return fs
	}
	inScope := func(tk model.Ticket) bool {
		if project != "" {
			return tk.Project == project
		}
		return !w.isExternal(tk.Project)
	}
	for _, tk := range w.permittedTickets() {
		if !inScope(tk) {
			continue
		}
		active := isActiveStatus(tk.Status)
		if tk.Kind != model.KindRoadmap {
			fs.Total++
			switch tk.Status {
			case "open":
				fs.Open++
			case "triaged":
				fs.Triaged++
			case "in_progress":
				fs.InProgress++
			case "needs_info":
				fs.NeedsInfo++
			case "resolved", "upstreamed":
				fs.Resolved++
			case "closed":
				fs.Closed++
			case "wontfix", "dismissed":
				fs.Wontfix++
			}
		}
		if active {
			if tk.Project == model.InboxProject {
				fs.InboxOpen++
			}
			if tk.Priority == "high" || tk.Priority == "urgent" {
				fs.HighUrgent++
			}
			if tk.Kind == "bug" {
				fs.BugOpen++
			}
		}
		if !tk.CreatedAt.IsZero() {
			if b, ok := bucketIndex(tk.CreatedAt, windowStart, windowEnd, bucketDur, len(fs.CreatedBuckets)); ok {
				fs.CreatedBuckets[b]++
				fs.CreatedInWindow++
			}
		}
		if tk.Status == "resolved" || tk.Status == "upstreamed" || tk.Status == "closed" {
			if b, ok := bucketIndex(tk.UpdatedAt, windowStart, windowEnd, bucketDur, len(fs.ClearedBuckets)); ok {
				fs.ClearedBuckets[b]++
				fs.ClearedInWindow++
			}
		}
	}

	// Cross-project waiting tallies: only project-reported, non-roadmap tickets.
	waitByProj := map[string]*index.ProjectWaitStat{}
	for _, tk := range w.permittedTickets() {
		if tk.Kind == model.KindRoadmap || !inScope(tk) {
			continue
		}
		src, ok := reporterSource(tk.Reporter)
		if !ok || !allowed[src] {
			continue
		}
		if src == strings.ToLower(tk.Project) {
			continue
		}
		st := waitByProj[src]
		if st == nil {
			st = &index.ProjectWaitStat{Project: src}
			waitByProj[src] = st
		}
		st.TotalFiled++
		if isActiveStatus(tk.Status) {
			st.OpenWaiting++
		}
	}
	for _, st := range waitByProj {
		if st.OpenWaiting > 0 {
			fs.WaitingMost = append(fs.WaitingMost, *st)
		}
	}
	slices.SortFunc(fs.WaitingMost, func(a, b index.ProjectWaitStat) int {
		if a.OpenWaiting != b.OpenWaiting {
			return b.OpenWaiting - a.OpenWaiting
		}
		return strings.Compare(a.Project, b.Project)
	})
	return fs
}

// bucketIndex places t in its bucket within [start, end), matching the index's window scan.
func bucketIndex(t, start, end time.Time, dur time.Duration, n int) (int, bool) {
	u := t.UTC().Truncate(time.Second)
	if u.Before(start) || !u.Before(end) {
		return 0, false
	}
	b := int(u.Sub(start) / dur)
	return b, b >= 0 && b < n
}

// reporterSource extracts the source project slug from a "project:<src>[/agent]" reporter.
func reporterSource(reporter string) (string, bool) {
	low := strings.ToLower(strings.TrimSpace(reporter))
	if !strings.HasPrefix(low, "project:") {
		return "", false
	}
	src := strings.TrimPrefix(low, "project:")
	if slash := strings.IndexByte(src, '/'); slash >= 0 {
		src = src[:slash]
	}
	return src, src != ""
}

// outgoingCounts mirrors index.OutgoingCountsForProjects: [0] open, [1] total, keyed by source.
func (w *webAggregates) outgoingCounts() map[string][2]int {
	out := map[string][2]int{}
	if !w.hasConditional {
		if !w.ok {
			return out
		}
		counts, err := w.s.hub.OutgoingCountsForProjects(w.allowed)
		if err != nil {
			return map[string][2]int{}
		}
		return counts
	}
	if !w.ready() {
		return out
	}
	allowed := make(map[string]bool, len(w.allowed))
	for _, s := range w.allowed {
		allowed[s] = true
	}
	for _, tk := range w.permittedTickets() {
		if tk.Kind == model.KindRoadmap {
			continue
		}
		src, ok := reporterSource(tk.Reporter)
		proj := strings.ToLower(tk.Project)
		if !ok || src == proj || !allowed[src] || !allowed[proj] {
			continue
		}
		c := out[src]
		c[1]++
		if isActiveStatus(tk.Status) {
			c[0]++
		}
		out[src] = c
	}
	return out
}

// externalSummary mirrors index.ExternalSummaryForProjects over the readable candidates.
func (w *webAggregates) externalSummary() model.ExternalSummary {
	var sum model.ExternalSummary
	if !w.hasConditional {
		if !w.ok {
			return sum
		}
		ext, err := w.s.hub.ExternalSummaryForProjects(w.allowed)
		if err != nil {
			return model.ExternalSummary{}
		}
		return ext
	}
	if !w.ready() {
		return sum
	}
	allowed := make(map[string]bool, len(w.allowed))
	for _, s := range w.allowed {
		allowed[s] = true
	}
	inboxTotal := 0
	for _, tk := range w.permittedTickets() {
		if tk.Project == model.InboxProject {
			inboxTotal++
		}
	}
	for _, s := range w.allowed {
		if w.isExternal(s) {
			sum.SourceCount++
		}
	}
	if inboxTotal > 0 {
		sum.SourceCount++
	}
	if sum.SourceCount == 0 {
		return sum
	}
	for _, tk := range w.permittedTickets() {
		if tk.Project != model.InboxProject && !w.isExternal(tk.Project) {
			continue
		}
		open := true
		switch tk.Status {
		case "upstreamed", "resolved", "dismissed", "closed", "wontfix":
			open = false
		}
		sum.TotalCount++
		if open {
			sum.OpenCount++
		}
	}
	return sum
}

// activeSurveyCount counts non-draft, active, targeted tickets on non-external boards.
func (w *webAggregates) activeSurveyCount() int {
	if !w.hasConditional {
		if !w.ok {
			return 0
		}
		n, err := w.s.hub.ActiveSurveyCountForProjects(w.allowed)
		if err != nil {
			return 0
		}
		return n
	}
	if !w.ready() {
		return 0
	}
	n := 0
	for _, tk := range w.permittedTickets() {
		if len(tk.Targets) > 0 && !tk.Draft && !w.isExternal(tk.Project) && isActiveStatus(tk.Status) {
			n++
		}
	}
	return n
}

// surveys returns sanitized targeted survey tickets, filtered before the limit is applied.
func (w *webAggregates) surveys(statuses []string, limit int) []model.Ticket {
	if limit <= 0 {
		limit = 200
	}
	var tks []model.Ticket
	if !w.hasConditional {
		if !w.ok {
			return []model.Ticket{}
		}
		got, err := w.s.hub.ListSurveysForProjects(statuses, w.allowed, limit)
		if err != nil {
			return []model.Ticket{}
		}
		tks = got
	} else {
		if !w.ready() {
			return []model.Ticket{}
		}
		for _, tk := range w.permittedTickets() {
			if len(tk.Targets) == 0 || w.isExternal(tk.Project) {
				continue
			}
			if len(statuses) > 0 && !slices.Contains(statuses, tk.Status) {
				continue
			}
			tks = append(tks, tk)
		}
		slices.SortStableFunc(tks, func(a, b model.Ticket) int {
			if !a.UpdatedAt.Equal(b.UpdatedAt) {
				if a.UpdatedAt.After(b.UpdatedAt) {
					return -1
				}
				return 1
			}
			return strings.Compare(b.ID, a.ID)
		})
		if len(tks) > limit {
			tks = tks[:limit]
		}
	}
	out := make([]model.Ticket, 0, len(tks))
	for _, tk := range tks {
		out = append(out, w.gate.sanitizeTicket(tk))
	}
	return out
}

// outboxComments returns sanitized public pending/failed outbox comments whose parent ticket the
// reader may read, keyed by sanitized parent ticket.
func (w *webAggregates) outboxComments() ([]model.Comment, map[string]model.Ticket) {
	parents := map[string]model.Ticket{}
	if !w.ok || len(w.allowed) == 0 {
		return nil, parents
	}
	comments, err := w.s.hub.ListOutboxCommentsForProjects("", w.allowed)
	if err != nil {
		return nil, parents
	}
	var out []model.Comment
	cache := map[string]*model.Ticket{}
	for _, c := range comments {
		parent, seen := cache[c.TicketID]
		if !seen {
			tk, _, gerr := w.s.hub.GetTicket(c.TicketID, "")
			if gerr != nil || !w.gate.allowsTicket(tk) {
				cache[c.TicketID] = nil
				continue
			}
			parent = &tk
			cache[c.TicketID] = parent
		}
		if parent == nil {
			continue
		}
		parents[parent.ID] = w.gate.sanitizeTicket(*parent)
		out = append(out, w.gate.sanitizeComment(c))
	}
	return out, parents
}

// outboxCount is the number of comments outboxComments would return.
func (w *webAggregates) outboxCount() int {
	comments, _ := w.outboxComments()
	return len(comments)
}

// surveyFollowups returns sanitized follow-up tickets of surveyID that the reader may read.
func (w *webAggregates) surveyFollowups(surveyID string) []model.Ticket {
	if !w.ok || len(w.allowed) == 0 {
		return nil
	}
	fus, err := w.s.hub.ListSurveyFollowupsForProjects(surveyID, w.allowed)
	if err != nil {
		return nil
	}
	var out []model.Ticket
	for _, fu := range fus {
		if !w.gate.allowsTicket(fu) {
			continue
		}
		out = append(out, w.gate.sanitizeTicket(fu))
	}
	return out
}

// roadmapCount counts roadmap entries readable under ActionProjectDiscover plus per-entry
// ActionRoadmapRead. It never consults ActionTicketRead.
func (w *webAggregates) roadmapCount() int {
	n, err := w.s.roadmapReadableCountChecked(w.gate, w.discoverable)
	if err != nil {
		return 0
	}
	return n
}

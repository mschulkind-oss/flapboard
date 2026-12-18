package server

import (
	"reflect"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

func seedWebAggregateFixture(t *testing.T, h *hub.Hub) {
	t.Helper()
	setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
	for _, in := range []hub.CreateTicketInput{
		{Project: "gamma", Title: "gamma task", Kind: "task", Actor: "test"},
		{Project: "gamma", Title: "gamma bug", Kind: "bug", Actor: "test"},
		{Project: "alpha", Title: "alpha task", Kind: "task", Actor: "test"},
	} {
		if _, _, err := h.CreateTicket(in); err != nil {
			t.Fatalf("CreateTicket %q: %v", in.Title, err)
		}
	}
}

func TestWebAggregatesFastPathMatchesIndex(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	seedWebAggregateFixture(t, h)
	gate := srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	w := srv.newWebAggregates(gate)
	if w.hasConditional {
		t.Fatalf("fixture without ticket rules must take the fast path")
	}

	wantSummaries, err := h.Index().ListProjectSummaries()
	if err != nil {
		t.Fatalf("ListProjectSummaries: %v", err)
	}
	var keep []model.ProjectSummary
	for _, s := range wantSummaries {
		if s.Project.Slug == "alpha" || s.Project.Slug == "gamma" {
			keep = append(keep, s)
		}
	}
	if got := w.projectSummaries(wantSummaries); !reflect.DeepEqual(got, keep) {
		t.Fatalf("projectSummaries fast path = %+v, want %+v", got, keep)
	}

	wantFlow, err := h.FlowStatsForProjects("", w.allowed, "24h")
	if err != nil {
		t.Fatalf("FlowStatsForProjects: %v", err)
	}
	if got := w.flowStats("", "24h"); got.Total != wantFlow.Total || got.Open != wantFlow.Open || got.BugOpen != wantFlow.BugOpen {
		t.Fatalf("flowStats fast path = %+v, want %+v", got, wantFlow)
	}

	wantOut, err := h.OutgoingCountsForProjects(w.allowed)
	if err != nil {
		t.Fatalf("OutgoingCountsForProjects: %v", err)
	}
	if got := w.outgoingCounts(); !reflect.DeepEqual(got, wantOut) {
		t.Fatalf("outgoingCounts fast path = %v, want %v", got, wantOut)
	}
	if got, want := w.activeSurveyCount(), 0; got != want {
		t.Fatalf("activeSurveyCount = %d, want %d", got, want)
	}
}

func TestWebAggregatesConditionalForbidDropsBugsAndFailsClosed(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	seedWebAggregateFixture(t, h)
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "gamma-no-bugs", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Kinds: []string{"bug"}, Effect: "forbid",
	})
	gate := srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	w := srv.newWebAggregates(gate)
	if !w.hasConditional || !w.ok {
		t.Fatalf("conditional ticket rule must take the Go path: cond=%v ok=%v", w.hasConditional, w.ok)
	}

	// Forbidden bug must not be counted: gamma has one readable task only.
	var gammaTotal int
	for _, s := range w.projectSummaries(mustSummaries(t, h)) {
		if s.Project.Slug == "gamma" {
			gammaTotal = s.TotalCount
		}
	}
	if gammaTotal != 1 {
		t.Fatalf("gamma TotalCount = %d, want 1 (conditionally forbidden bug excluded)", gammaTotal)
	}
	if got := w.flowStats("gamma", "24h"); got.Total != 1 || got.BugOpen != 0 {
		t.Fatalf("flowStats gamma = total %d bugOpen %d, want 1 and 0", got.Total, got.BugOpen)
	}

	// Fail closed: a read gate whose catalog failed to load yields no discoverable projects.
	broken := *gate
	broken.loadErr = true
	bw := srv.newWebAggregates(&broken)
	if len(bw.discoverable) != 0 || bw.roadmapCount() != 0 {
		t.Fatalf("loadErr gate must fail closed: discoverable=%v", bw.discoverable)
	}
	if got := bw.projectSummaries(mustSummaries(t, h)); len(got) != 0 {
		t.Fatalf("loadErr gate projectSummaries = %+v, want none", got)
	}
}

func mustSummaries(t *testing.T, h *hub.Hub) []model.ProjectSummary {
	t.Helper()
	all, err := h.Index().ListProjectSummaries()
	if err != nil {
		t.Fatalf("ListProjectSummaries: %v", err)
	}
	return all
}

func TestWebAggregatesRoadmapCountIgnoresTicketRead(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
	if _, err := h.SyncRoadmap("gamma", model.RoadmapSnapshot{ContentHash: "r1", Entries: []model.RoadmapEntry{
		{RoadmapPath: "roadmap.md", Section: "Now", Title: "One", DocPath: "gamma.md", Visibility: "public"},
		{RoadmapPath: "roadmap.md", Section: "Now", Title: "Two", DocPath: "gamma.md", Visibility: "public"},
	}}); err != nil {
		t.Fatalf("SyncRoadmap: %v", err)
	}

	// Uniform: no ticket rules, both entries counted.
	gate := srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	if got := srv.newWebAggregates(gate).roadmapCount(); got != 2 {
		t.Fatalf("uniform roadmapCount = %d, want 2", got)
	}

	// Conditional ticket:read forbid on everything must not hide roadmap entries.
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "gamma-no-tickets", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Kinds: []string{"task"}, Effect: "forbid",
	})
	gate = srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	if got := srv.newWebAggregates(gate).roadmapCount(); got != 2 {
		t.Fatalf("conditional ticket:read roadmapCount = %d, want 2", got)
	}

	// ActionRoadmapRead forbid on one entry's visibility removes exactly that entry.
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "gamma-no-roadmap", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionRoadmapRead}, Projects: []string{"gamma"}, Effect: "forbid",
	})
	gate = srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	if got := srv.newWebAggregates(gate).roadmapCount(); got != 0 {
		t.Fatalf("roadmap:read forbid roadmapCount = %d, want 0", got)
	}
}

func TestWebAggregatesRemainingHelpersMatchIndex(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	seedWebAggregateFixture(t, h)
	w := srv.newWebAggregates(srv.newWebReadGateForRequest(bearerReq("tok-ag")))

	wantExt, err := h.ExternalSummaryForProjects(w.allowed)
	if err != nil {
		t.Fatalf("ExternalSummaryForProjects: %v", err)
	}
	if got := w.externalSummary(); got != wantExt {
		t.Fatalf("externalSummary = %+v, want %+v", got, wantExt)
	}
	wantSurveys, err := h.ListSurveysForProjects(nil, w.allowed, 200)
	if err != nil {
		t.Fatalf("ListSurveysForProjects: %v", err)
	}
	if got := w.surveys(nil, 200); len(got) != len(wantSurveys) {
		t.Fatalf("surveys len = %d, want %d", len(got), len(wantSurveys))
	}
	if got := w.outboxCount(); got != 0 {
		t.Fatalf("outboxCount = %d, want 0 for fixture without outbox comments", got)
	}
	if got, _ := w.outboxComments(); len(got) != 0 {
		t.Fatalf("outboxComments = %d, want 0", len(got))
	}
	if got := w.surveyFollowups("GAMMA-1"); len(got) != 0 {
		t.Fatalf("surveyFollowups = %d, want 0", len(got))
	}
}

func TestWebAggregatesRoadmapPerEntryRoadmapRead(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
	if _, err := h.SyncRoadmap("gamma", model.RoadmapSnapshot{ContentHash: "r2", Entries: []model.RoadmapEntry{
		{RoadmapPath: "roadmap.md", Section: "Now", Title: "Open", DocPath: "gamma.md", Visibility: "public"},
		{RoadmapPath: "roadmap.md", Section: "Now", Title: "Hidden", DocPath: "gamma.md", Visibility: "private"},
	}}); err != nil {
		t.Fatalf("SyncRoadmap: %v", err)
	}
	// Uniform ticket:read denial on gamma must not change roadmap counts.
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "gamma-no-ticket-read", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Projects: []string{"gamma"}, Effect: "forbid",
	})
	gate := srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	if got := srv.newWebAggregates(gate).roadmapCount(); got != 2 {
		t.Fatalf("roadmapCount with ticket:read denied = %d, want 2 (both entries)", got)
	}
	// Per-entry roadmap:read denial removes only the private entry, not the whole project.
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "private-no-roadmap", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionRoadmapRead}, Visibilities: []string{"private"}, Effect: "forbid",
	})
	gate = srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	if got := srv.newWebAggregates(gate).roadmapCount(); got != 1 {
		t.Fatalf("per-entry roadmap:read forbid roadmapCount = %d, want 1", got)
	}
}

func TestWebAggregatesRoadmapExcludesUndiscoverableProject(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "al", "tok-al", "alpha")
	setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
	if _, err := h.SyncRoadmap("gamma", model.RoadmapSnapshot{ContentHash: "r3", Entries: []model.RoadmapEntry{
		{RoadmapPath: "roadmap.md", Section: "Now", Title: "One", DocPath: "gamma.md", Visibility: "public"},
	}}); err != nil {
		t.Fatalf("SyncRoadmap: %v", err)
	}
	gate := srv.newWebReadGateForRequest(bearerReq("tok-al"))
	if got := srv.newWebAggregates(gate).roadmapCount(); got != 0 {
		t.Fatalf("undiscoverable gamma roadmapCount = %d, want 0", got)
	}
}

func TestTicketIDReadableRejectsMovedAliasFromUndiscoverableProject(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "al", "tok-al", "alpha")
	seedWebAggregateFixture(t, h)
	var gammaTask model.Ticket
	all, err := h.ListTickets(index.ListFilter{Projects: []string{"gamma"}})
	if err != nil || len(all) == 0 {
		t.Fatalf("list gamma tickets: %v", err)
	}
	gammaTask = all[0]
	oldID := gammaTask.ID
	_, moved, err := h.MoveTicket(oldID, hub.MoveTicketInput{TargetProject: "alpha", Actor: "test"})
	if err != nil {
		t.Fatalf("MoveTicket: %v", err)
	}
	newID := moved.ID
	gate := srv.newWebReadGateForRequest(bearerReq("tok-al"))
	if gate.ticketIDReadable(oldID) {
		t.Fatalf("moved-from alias %s from undiscoverable gamma must be hidden", oldID)
	}
	if !gate.ticketIDReadable(newID) {
		t.Fatalf("canonical %s in readable alpha must be readable", newID)
	}
	if !gate.ticketIDReadable(newID + "-alpha-task") {
		t.Fatalf("slugged %s-alpha-task must be readable", newID)
	}
	if !gate.ticketIDReadable(strings.ToLower(newID)) {
		t.Fatalf("lowercase %s must be readable", newID)
	}
}

func TestWebAggregatesConditionalPathMatchesFastPath(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	seedWebAggregateFixture(t, h)
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "cross ask", Kind: "task", Actor: "project:gamma"}); err != nil {
		t.Fatalf("CreateTicket cross-project: %v", err)
	}
	fast := srv.newWebAggregates(srv.newWebReadGateForRequest(bearerReq("tok-ag")))
	if fast.hasConditional {
		t.Fatalf("fixture must take the fast path")
	}
	// An inert conditional rule (matches no ticket kind) forces the Go path without changing access.
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "inert", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Kinds: []string{"nonexistent"}, Effect: "forbid",
	})
	slow := srv.newWebAggregates(srv.newWebReadGateForRequest(bearerReq("tok-ag")))
	if !slow.hasConditional || !slow.ok {
		t.Fatalf("inert rule must take the Go path: cond=%v ok=%v", slow.hasConditional, slow.ok)
	}
	for _, project := range []string{"", "alpha", "gamma"} {
		for _, win := range []string{"6h", "24h", "7d"} {
			wantFS := fast.flowStats(project, win)
			gotFS := slow.flowStats(project, win)
			if !reflect.DeepEqual(gotFS.WaitingMost, wantFS.WaitingMost) || gotFS.Total != wantFS.Total || gotFS.Open != wantFS.Open ||
				gotFS.InboxOpen != wantFS.InboxOpen || gotFS.HighUrgent != wantFS.HighUrgent || gotFS.BugOpen != wantFS.BugOpen ||
				gotFS.CreatedInWindow != wantFS.CreatedInWindow || gotFS.ClearedInWindow != wantFS.ClearedInWindow ||
				!reflect.DeepEqual(gotFS.CreatedBuckets, wantFS.CreatedBuckets) || !reflect.DeepEqual(gotFS.ClearedBuckets, wantFS.ClearedBuckets) {
				t.Fatalf("flowStats(%q,%s) conditional = %+v, fast = %+v", project, win, gotFS, wantFS)
			}
		}
	}
	if got, want := slow.outgoingCounts(), fast.outgoingCounts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("outgoingCounts conditional = %v, fast = %v", got, want)
	}
	if got, want := slow.externalSummary(), fast.externalSummary(); got != want {
		t.Fatalf("externalSummary conditional = %+v, fast = %+v", got, want)
	}
	if got, want := slow.activeSurveyCount(), fast.activeSurveyCount(); got != want {
		t.Fatalf("activeSurveyCount conditional = %d, fast = %d", got, want)
	}
	all := mustSummaries(t, h)
	if got, want := slow.projectSummaries(all), fast.projectSummaries(all); !reflect.DeepEqual(got, want) {
		t.Fatalf("projectSummaries conditional = %+v, fast = %+v", got, want)
	}
	if got, want := slow.surveys(nil, 200), fast.surveys(nil, 200); !reflect.DeepEqual(got, want) {
		t.Fatalf("surveys conditional = %+v, fast = %+v", got, want)
	}
	if got, want := slow.outboxCount(), fast.outboxCount(); got != want {
		t.Fatalf("outboxCount conditional = %d, fast = %d", got, want)
	}
	if got, want := slow.surveyFollowups("GAMMA-1"), fast.surveyFollowups("GAMMA-1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("surveyFollowups conditional = %+v, fast = %+v", got, want)
	}
}

func TestWebAggregatesConditionalAllowCountsPrivateProjectBugs(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "private" })
	for _, in := range []hub.CreateTicketInput{
		{Project: "gamma", Title: "gamma task", Kind: "task", Actor: "test"},
		{Project: "gamma", Title: "gamma bug", Kind: "bug", Actor: "test"},
	} {
		if _, _, err := h.CreateTicket(in); err != nil {
			t.Fatalf("CreateTicket %q: %v", in.Title, err)
		}
	}
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "gamma-tasks-deny", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Projects: []string{"gamma"}, Kinds: []string{"task"}, Effect: "forbid",
	}, model.PolicyRule{
		ID: "gamma-bugs-allow", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Projects: []string{"gamma"}, Kinds: []string{"bug"}, Effect: "allow",
	})
	gate := srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	w := srv.newWebAggregates(gate)
	if !w.ok || !w.hasConditional {
		t.Fatalf("conditional allow must take the Go path: ok=%v cond=%v", w.ok, w.hasConditional)
	}
	found := false
	for _, s := range w.projectSummaries(mustSummaries(t, h)) {
		if s.Project.Slug == "gamma" {
			found = true
			if s.TotalCount != 1 {
				t.Fatalf("gamma TotalCount = %d, want 1 (conditionally allowed bug only)", s.TotalCount)
			}
		}
	}
	if !found {
		t.Fatalf("gamma must remain discoverable and listed via conditional ticket:read allow")
	}
	if got := w.flowStats("gamma", "24h"); got.Total != 1 || got.BugOpen != 1 {
		t.Fatalf("flowStats gamma = total %d bugOpen %d, want 1 and 1", got.Total, got.BugOpen)
	}
}

// seedRichWebAggregateFixture adds surveys (live and draft), a cross-project reporter, an inbox
// ticket, and synced roadmap entries so every aggregate field has non-trivial data to compare.
func seedRichWebAggregateFixture(t *testing.T, h *hub.Hub) {
	t.Helper()
	seedWebAggregateFixture(t, h)
	if cfg := h.Config(); len(cfg.AllowProjects) > 0 {
		cfg.AllowProjects = append(cfg.AllowProjects, model.InboxProject)
	}
	for _, in := range []hub.CreateTicketInput{
		{Project: "alpha", Title: "live survey", Kind: "task", Targets: []string{"gamma"}, Actor: "test"},
		{Project: "alpha", Title: "draft survey", Kind: "task", Targets: []string{"gamma"}, Draft: true, Actor: "test"},
		{Project: "alpha", Title: "cross ask", Kind: "bug", Actor: "project:gamma"},
		{Project: model.InboxProject, Title: "inbox item", Kind: "task", Actor: "test"},
	} {
		if _, _, err := h.CreateTicket(in); err != nil {
			t.Fatalf("CreateTicket %q: %v", in.Title, err)
		}
	}
	if _, err := h.SyncRoadmap("gamma", model.RoadmapSnapshot{ContentHash: "rich", Entries: []model.RoadmapEntry{
		{RoadmapPath: "roadmap.md", Section: "Now", Title: "Entry", DocPath: "gamma.md", Visibility: "public"},
	}}); err != nil {
		t.Fatalf("SyncRoadmap: %v", err)
	}
}

// TestWebAggregatesConditionalMatchesFastFieldForField forces the Go path with an inert rule and
// requires every field of every helper to equal the index-backed fast path on rich data.
func TestWebAggregatesConditionalMatchesFastFieldForField(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	seedRichWebAggregateFixture(t, h)
	fast := srv.newWebAggregates(srv.newWebReadGateForRequest(bearerReq("tok-ag")))
	if fast.hasConditional {
		t.Fatalf("fixture must take the fast path")
	}
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "inert", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Kinds: []string{"nonexistent"}, Effect: "forbid",
	})
	slow := srv.newWebAggregates(srv.newWebReadGateForRequest(bearerReq("tok-ag")))
	if !slow.hasConditional || !slow.ok {
		t.Fatalf("inert rule must take the Go path: cond=%v ok=%v", slow.hasConditional, slow.ok)
	}
	for _, project := range []string{"", "alpha", "gamma", "inbox"} {
		for _, win := range []string{"6h", "24h", "7d"} {
			if got, want := slow.flowStats(project, win), fast.flowStats(project, win); !reflect.DeepEqual(got, want) {
				t.Fatalf("flowStats(%q,%s) conditional = %+v, fast = %+v", project, win, got, want)
			}
		}
	}
	if got, want := slow.outgoingCounts(), fast.outgoingCounts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("outgoingCounts conditional = %v, fast = %v", got, want)
	}
	if got, want := slow.externalSummary(), fast.externalSummary(); got != want {
		t.Fatalf("externalSummary conditional = %+v, fast = %+v", got, want)
	}
	if got, want := slow.activeSurveyCount(), fast.activeSurveyCount(); got != want {
		t.Fatalf("activeSurveyCount conditional = %d, fast = %d", got, want)
	}
	if got, want := slow.surveys(nil, 200), fast.surveys(nil, 200); !reflect.DeepEqual(got, want) {
		t.Fatalf("surveys conditional = %+v, fast = %+v", got, want)
	}
	if got, want := slow.surveys([]string{"open"}, 1), fast.surveys([]string{"open"}, 1); !reflect.DeepEqual(got, want) {
		t.Fatalf("surveys(open,1) conditional = %+v, fast = %+v", got, want)
	}
	all := mustSummaries(t, h)
	if got, want := slow.projectSummaries(all), fast.projectSummaries(all); !reflect.DeepEqual(got, want) {
		t.Fatalf("projectSummaries conditional = %+v, fast = %+v", got, want)
	}
	if got, want := slow.outboxCount(), fast.outboxCount(); got != want {
		t.Fatalf("outboxCount conditional = %d, fast = %d", got, want)
	}
	if got, want := slow.roadmapCount(), fast.roadmapCount(); got != want || got == 0 {
		t.Fatalf("roadmapCount conditional = %d, fast = %d; want equal and nonzero", got, want)
	}
}

// TestWebAggregatesRoadmapConditionalTicketReadAllow proves a conditional ticket:read allow leaves
// roadmapCount on ActionProjectDiscover + ActionRoadmapRead and does not hide roadmap entries.
func TestWebAggregatesRoadmapConditionalTicketReadAllow(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, false)
	addPolicyToken(srv, "ag", "tok-ag", "alpha", "gamma")
	setPolicyProject(t, h, "gamma", func(p *model.Project) { p.Visibility = "public" })
	if _, err := h.SyncRoadmap("gamma", model.RoadmapSnapshot{ContentHash: "allow", Entries: []model.RoadmapEntry{
		{RoadmapPath: "roadmap.md", Section: "Now", Title: "One", DocPath: "gamma.md", Visibility: "public"},
		{RoadmapPath: "roadmap.md", Section: "Now", Title: "Two", DocPath: "gamma.md", Visibility: "public"},
	}}); err != nil {
		t.Fatalf("SyncRoadmap: %v", err)
	}
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "gamma-bugs-allow", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Projects: []string{"gamma"}, Kinds: []string{"bug"}, Effect: "allow",
	})
	gate := srv.newWebReadGateForRequest(bearerReq("tok-ag"))
	w := srv.newWebAggregates(gate)
	if !w.hasConditional || !w.ok {
		t.Fatalf("conditional allow must take the Go path: cond=%v ok=%v", w.hasConditional, w.ok)
	}
	if got := w.roadmapCount(); got != 2 {
		t.Fatalf("conditional ticket:read allow roadmapCount = %d, want 2", got)
	}
}

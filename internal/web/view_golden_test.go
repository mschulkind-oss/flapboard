package web

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	githubsync "github.com/mschulkind-oss/flapboard/internal/sync/github"
)

// updateGoldens rewrites testdata/view-models/*.json from the current view models:
//
//	go test ./internal/web/ -run TestViewModelGoldens -update
var updateGoldens = flag.Bool("update", false, "rewrite view-model golden fixtures")

// TestViewModelGoldens pins the wire shape of each /v1/ui/* view model. The fixtures are produced
// through Renderer.WithViewSink, the same path the server uses, and the frontend's Vitest suite
// reads the same files so the TypeScript types cannot drift from the Go structs unnoticed.
func TestViewModelGoldens(t *testing.T) {
	r := NewRenderer(false, "")
	var buf bytes.Buffer
	cases := []struct {
		name string
		run  func(*Renderer) error
	}{
		{"board", func(r *Renderer) error { return r.RenderBoard(&buf, goldenBoardData()) }},
		{"external", func(r *Renderer) error {
			return r.RenderExternal(&buf, ExternalData{GitHubStatus: &githubsync.GitHubStatus{
				GHInstalled: true, GHVersion: "2.50.0", GHAuthenticated: true, GHUser: "octocat",
				UpstreamEnabled: true, Ready: true, Siding: "tillr", EnabledSidings: []string{"tillr"},
				RateLimit: &githubsync.RateLimitState{
					Resource: "core", Limit: 5000, Remaining: 4990, ResetAt: "2026-12-30T04:00:00Z",
					PaidLastHour: 10, FreeLastHour: 3, QuotaKnown: true, RequestsTotal: 42,
					LastRequestAt: "2026-12-30T03:30:00Z",
					Poller: githubsync.PollerState{
						Running: true, StartedAt: "2026-12-30T03:00:00Z", Cycles: 7,
						LastCycleAt: "2026-12-30T03:29:00Z", Repos: 4, Idle: 2,
					},
				},
			}})
		}},
		{"surveys", func(r *Renderer) error { return r.RenderSurveys(&buf, goldenSurveysData()) }},
		{"roadmap", func(r *Renderer) error { return r.RenderRoadmap(&buf, goldenRoadmapData()) }},
		{"outbox", func(r *Renderer) error { return r.RenderOutbox(&buf, OutboxData{}) }},
		{"feedback", func(r *Renderer) error { return r.RenderFeedback(&buf, goldenFeedbackData()) }},
		{"ticket", func(r *Renderer) error {
			return r.RenderTicketDetail(&buf, model.Ticket{ID: "TILLR-1", Project: "tillr", Title: "t"}, nil, nil, nil, TicketRenderOptions{})
		}},
	}
	dir := filepath.Join("testdata", "view-models")
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got any
			sr := r.WithViewSink(func(v any) { got = v })
			if err := tc.run(sr); err != nil {
				t.Fatalf("render %s: %v", tc.name, err)
			}
			data, err := json.MarshalIndent(got, "", "  ")
			if err != nil {
				t.Fatalf("marshal %s: %v", tc.name, err)
			}
			data = append(data, '\n')
			path := filepath.Join(dir, tc.name+".json")
			if *updateGoldens {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read golden %s (run with -update to create): %v", path, err)
			}
			if !bytes.Equal(want, data) {
				t.Errorf("view model %s drifted from %s; rerun with -update if intended", tc.name, path)
			}
		})
	}
}

// goldenTime is a fixed UTC instant so the view-model goldens stay byte-stable across runs.
var goldenTime = time.Date(2026, time.December, 30, 3, 0, 0, 0, time.UTC)

// goldenBoardData populates every board field the page reads: flow counts, the selected status, the
// external summary, and one fully populated board row.
func goldenBoardData() BoardData {
	ticket := model.Ticket{
		ID: "TILLR-1", Slug: "board-filters", Project: "tillr", Kind: "bug",
		Title: "Board filters drop the status chip", Status: "open", Priority: "high",
		Reporter: "octocat", CreatedAt: goldenTime,
	}
	return BoardData{
		Flow: FlowOverview{
			ActiveCount: 3, WaitingCount: 1, InboxOpen: 1, InTransitCount: 1, InProgressCount: 1,
			TriagedCount: 1, BlockedCount: 1, NeedsInfoCount: 1, HighUrgentCount: 1, OpenBugsCount: 1,
			DoneCount: 2, TotalCount: 5, PctWaiting: 20, PctInTransit: 20, PctBlocked: 20, PctDone: 40,
			WindowKey: "24h", WindowLabel: "24h", BucketUnit: "hr", CreatedInWindow: 4, ClearedInWindow: 2,
		},
		Projects:       []string{"tillr"},
		Statuses:       []string{"open", "triaged", "in_progress"},
		Kinds:          []string{"bug", "feature"},
		SelectedProj:   "tillr",
		SelectedStatus: "open",
		SelectedWindow: "24h",
		Tickets: []BoardRow{{
			Ticket: ticket, DisplayID: "TILLR-1", Snippet: "Chip drops on reload.",
			CommentCount: 2, ReporterDisplay: "octocat", ReporterTitle: "octocat",
		}},
		TotalCount:      5,
		ExternalSummary: model.ExternalSummary{SourceCount: 2, OpenCount: 1, TotalCount: 3},
	}
}

// goldenSurveysData populates the surveys page: the selected status, the status counts, and one
// survey card with progress and preview targets.
func goldenSurveysData() SurveysData {
	ticket := model.Ticket{
		ID: "TILLR-2", Slug: "survey-q4", Project: "tillr", Kind: "question",
		Title: "Which roadmap items matter most?", Status: "open", Reporter: "octocat",
		CreatedAt: goldenTime,
	}
	status := &model.SurveyStatus{
		Responded: []string{"flapboard"},
		Acked:     []string{},
		Pending:   []string{"tillr-lane"},
	}
	return SurveysData{
		SelectedStatus: "active",
		ActiveCount:    1,
		PausedCount:    0,
		CompletedCount: 0,
		AllCount:       1,
		Surveys: []SurveyListItem{{
			Ticket:           ticket,
			DisplayID:        "TILLR-2",
			SurveyStatus:     status,
			Progress:         BuildSurveyProgress(status),
			PreviewTargets:   []string{"flapboard", "tillr-lane"},
			RemainingTargets: 1,
		}},
	}
}

// goldenRoadmapData populates one roadmap section with a fixed UTC publish time, a verified
// record, one entry, and one doc.
func goldenRoadmapData() RoadmapData {
	verifiedAt := goldenTime
	return RoadmapData{
		ProjectSlug: "tillr",
		Sections: []RoadmapSection{{
			Slug:        "tillr",
			DisplayName: "Tillr",
			PublishedAt: goldenTime,
			ContentHash: "sha256:0123456789abcdef",
			Verification: RoadmapVerification{
				Status:     "verified",
				VerifiedAt: &verifiedAt,
				SourceURL:  "https://github.com/mschulkind-oss/flapboard",
			},
			Entries: []RoadmapEntryView{{
				Title: "Board filters", RepoKey: "tillr", Section: "Now", Milestone: "v1",
				Priority: "high", Status: "open", Visibility: "public", TicketID: "TILLR-1",
				OriginatingTicketIDs: []string{"TILLR-1"}, AudienceTags: []string{"users"},
			}},
			Docs: []RoadmapDocView{{
				RepoPath: "docs/roadmap.md", Title: "Roadmap", Visibility: "public",
				Body: "# Roadmap\n",
			}},
			ViewLabel: "source",
		}},
	}
}

// goldenFeedbackData populates the feedback page: the delivery target, the GitHub status, the kind
// choices, and the fallback issue URL.
func goldenFeedbackData() FeedbackData {
	return FeedbackData{
		ExternalSummary: model.ExternalSummary{SourceCount: 2, OpenCount: 1, TotalCount: 3},
		TargetRepo:      "mschulkind-oss/flapboard",
		FeedbackProject: "flapboard-feedback",
		GitHubStatus: &githubsync.GitHubStatus{
			GHInstalled: true, GHVersion: "2.50.0", GHAuthenticated: true, GHUser: "octocat",
			UpstreamEnabled: true, Ready: true, Siding: "flapboard", EnabledSidings: []string{"flapboard"},
		},
		FallbackIssueURL: "https://github.com/mschulkind-oss/flapboard/issues/new",
		DefaultKind:      "bug",
		Kinds:            []string{"bug", "feature", "idea", "question"},
	}
}

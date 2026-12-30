package web

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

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
		{"board", func(r *Renderer) error { return r.RenderBoard(&buf, BoardData{}) }},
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
		{"surveys", func(r *Renderer) error { return r.RenderSurveys(&buf, SurveysData{}) }},
		{"roadmap", func(r *Renderer) error { return r.RenderRoadmap(&buf, RoadmapData{}) }},
		{"outbox", func(r *Renderer) error { return r.RenderOutbox(&buf, OutboxData{}) }},
		{"feedback", func(r *Renderer) error { return r.RenderFeedback(&buf, FeedbackData{}) }},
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

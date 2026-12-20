package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/store"
	ghsync "github.com/mschulkind-oss/flapboard/internal/sync/github"
)

// prStageRunner answers `gh api` calls for one tracked PR (o/r#42) from the current GitHub stage.
// Stage 0 is the baseline, 1 fails a check and requests changes, and 2 merges the PR. ETags change
// with the stage, as a real GitHub response does when the resource changes.
type prStageRunner struct {
	mu    sync.Mutex
	stage int
}

func (r *prStageRunner) setStage(n int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stage = n
}

func ghOK(etag, body string) []byte {
	return []byte("HTTP/2.0 200 OK\r\nEtag: " + etag + "\r\n\r\n" + body)
}

func (r *prStageRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	r.mu.Lock()
	stage := r.stage
	r.mu.Unlock()
	path := args[len(args)-1]
	switch {
	case strings.HasPrefix(path, "repos/o/r/commits/sha2/check-runs"):
		conclusion := `"success"`
		if stage >= 1 {
			conclusion = `"failure"`
		}
		return ghOK(fmt.Sprintf(`"cr-%d"`, stage), `{"check_runs":[{"name":"build","status":"completed","conclusion":`+conclusion+`}]}`), nil
	case strings.HasPrefix(path, "repos/o/r/commits/sha2/status"):
		return ghOK(fmt.Sprintf(`"st-%d"`, stage), `{"state":"success","total_count":0,"statuses":[]}`), nil
	case strings.HasPrefix(path, "repos/o/r/pulls/42/reviews"):
		body := `[]`
		if stage >= 1 {
			body = `[{"id":902,"state":"CHANGES_REQUESTED","body":"fix it","html_url":"https://github.com/o/r/pull/42#r902","user":{"login":"reviewer"},"submitted_at":"2026-12-20T10:00:00Z"}]`
		}
		return ghOK(fmt.Sprintf(`"rv-%d"`, stage), body), nil
	case strings.HasPrefix(path, "repos/o/r/pulls/42/comments"),
		strings.HasPrefix(path, "repos/o/r/issues/42/comments"):
		return ghOK(fmt.Sprintf(`"c-%d"`, stage), `[]`), nil
	case strings.HasPrefix(path, "repos/o/r/pulls/42"):
		state, mergedAt := "open", "null"
		if stage >= 2 {
			state, mergedAt = "closed", `"2026-12-20T11:00:00Z"`
		}
		return ghOK(fmt.Sprintf(`"pr-%d"`, stage), `{"number":42,"updated_at":"2026-12-20T11:00:00Z","title":"Track PR 42","body":"d","state":"`+state+`","draft":false,"merged_at":`+mergedAt+`,"html_url":"https://github.com/o/r/pull/42","user":{"login":"matt"},"labels":[],"created_at":"2026-12-20T09:00:00Z","head":{"ref":"fix","sha":"sha2"},"base":{"ref":"main"}}`), nil
	}
	return ghOK(`"x"`, `[]`), nil
}

func streamContainsAll(got string, wants ...string) bool {
	for _, w := range wants {
		if !strings.Contains(got, w) {
			return false
		}
	}
	return true
}

// TestTrackedPRTransitionsReachLiveEventStream registers a PR with POST /v1/prs/track on a project with
// no GitHub sync configured, keeps a live GET /v1/events stream open, and advances fake GitHub
// responses while the background poller runs. The stream must name the failed check, the requested
// changes, and the merge.
func TestTrackedPRTransitionsReachLiveEventStream(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: "test-tok"}},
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
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "alpha", Actor: "test"}); err != nil {
		t.Fatal(err)
	}
	srv, err := New(h, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	runner := &prStageRunner{}
	var clockMu sync.Mutex
	clock := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	now := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return clock
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		defer clockMu.Unlock()
		clock = clock.Add(d)
	}
	syncer := &ghsync.Syncer{Hub: h, Runner: runner, Now: now, Tick: 5 * time.Millisecond}
	srv.SetPRFetcher(syncer)

	// Open the live stream before anything is tracked.
	streamCtx, cancelStream := context.WithCancel(context.Background())
	defer cancelStream()
	req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, ts.URL+"/v1/events", nil)
	req.Header.Set("Authorization", "Bearer test-tok")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /v1/events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var streamMu sync.Mutex
	var stream strings.Builder
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			streamMu.Lock()
			stream.WriteString(sc.Text() + "\n")
			streamMu.Unlock()
		}
	}()
	streamHas := func() string {
		streamMu.Lock()
		defer streamMu.Unlock()
		return stream.String()
	}

	// Register the PR with no GitHub sync setting on the project.
	body, _ := json.Marshal(map[string]string{"url": "https://github.com/o/r/pull/42", "project": "alpha"})
	trackReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/prs/track", strings.NewReader(string(body)))
	trackReq.Header.Set("Authorization", "Bearer test-tok")
	trackReq.Header.Set("X-Actor", "matt")
	trackReq.Header.Set("Content-Type", "application/json")
	trackResp, err := ts.Client().Do(trackReq)
	if err != nil {
		t.Fatalf("POST /v1/prs/track: %v", err)
	}
	_ = trackResp.Body.Close()
	if trackResp.StatusCode/100 != 2 {
		t.Fatalf("POST /v1/prs/track status=%d", trackResp.StatusCode)
	}

	ctx, cancelPoller := context.WithCancel(context.Background())
	defer cancelPoller()
	go syncer.Run(ctx)

	// Each phase sets the fake GitHub stage and keeps moving the fake clock forward until the live
	// stream shows the expected transitions, so the test does not depend on poll cadence.
	phase := func(stage int, wants ...string) {
		t.Helper()
		runner.setStage(stage)
		deadline := time.Now().Add(10 * time.Second)
		for {
			advance(time.Hour)
			if streamContainsAll(streamHas(), wants...) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("event stream missing %v: %q", wants, streamHas())
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	phase(1, `"ci_check_failed"`, `"review_changes_requested"`, `"pr_transitions"`)
	phase(2, `"pr_merged"`)

	got := streamHas()
	if strings.Contains(got, `"ci_check_passed"`) || strings.Contains(got, `"pr_closed"`) {
		t.Fatalf("event stream reported an unexpected transition: %q", got)
	}
	if !strings.Contains(got, "ticket.updated") {
		t.Fatalf("expected ticket.updated on the stream: %q", got)
	}
}

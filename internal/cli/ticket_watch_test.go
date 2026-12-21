package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// captureWatchServer serves one SSE event for any /v1/events request and records each request's
// query so a test can assert the exact stream a watch command opened.
func captureWatchServer(t *testing.T) (*httptest.Server, func() []url.Values) {
	t.Helper()
	var mu sync.Mutex
	var queries []url.Values
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.Query())
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(sseEvent(1, "comment.created", "", false)))
	}))
	t.Cleanup(ts.Close)
	return ts, func() []url.Values {
		mu.Lock()
		defer mu.Unlock()
		return append([]url.Values(nil), queries...)
	}
}

// runWatch runs cmdWatch with a clean FLAPBOARD env and returns the live events query it opened.
func runWatch(t *testing.T, env map[string]string, args ...string) (url.Values, error) {
	t.Helper()
	for _, k := range []string{"FLAPBOARD_FOR", "FLAPBOARD_ACTOR", "FLAPBOARD_URL", "FLAPBOARD_TOKEN", "FLAPBOARD_TOKEN_FILE", "FLAPBOARD_AUTH"} {
		t.Setenv(k, "")
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	ts, queries := captureWatchServer(t)
	var out, errb bytes.Buffer
	err := cmdWatch(append([]string{"--url", ts.URL, "--token", "tok", "--once", "--json"}, args...), &out, &errb)
	qs := queries()
	if err != nil {
		return nil, err
	}
	if len(qs) == 0 {
		t.Fatalf("watch opened no /v1/events stream; stderr=%q", errb.String())
	}
	// The last request is the live stream: a --for watch first fetches pending attention from a
	// catch-up request that carries only the for= filter.
	return qs[len(qs)-1], nil
}

// TestSecondaryWatchInfersOwnerFromFlapboardFor is the D-SW1 regression: with FLAPBOARD_FOR set,
// `watch --ticket <ID> --once --json` must open the secondary stream (owner set, no for= filter),
// not the broad --for stream that the env var previously routed it to.
func TestSecondaryWatchInfersOwnerFromFlapboardFor(t *testing.T) {
	q, err := runWatch(t, map[string]string{"FLAPBOARD_FOR": "alpha"}, "--ticket", "BETA-1")
	if err != nil {
		t.Fatal(err)
	}
	if got := q["owner"]; len(got) != 1 || got[0] != "alpha" {
		t.Fatalf("owner = %v, want [alpha]; query=%v", got, q)
	}
	if len(q["for"]) != 0 {
		t.Fatalf("secondary stream carried for=%v; it must stay ticket-only", q["for"])
	}
	if got := q["ticket"]; len(got) != 1 || got[0] != "BETA-1" {
		t.Fatalf("ticket = %v, want [BETA-1]", got)
	}
}

// TestSecondaryWatchInfersOwnerFromActorWithoutFor covers the no-env case: the owner comes from
// FLAPBOARD_ACTOR when no --for or FLAPBOARD_FOR names one.
func TestSecondaryWatchInfersOwnerFromActorWithoutFor(t *testing.T) {
	q, err := runWatch(t, map[string]string{"FLAPBOARD_ACTOR": "project:alpha/agent"}, "--ticket", "BETA-1")
	if err != nil {
		t.Fatal(err)
	}
	if got := q["owner"]; len(got) != 1 || got[0] != "alpha" {
		t.Fatalf("owner = %v, want [alpha]", got)
	}
}

// TestSecondaryWatchGraceAndAllEventsFlags covers the --grace and --all-events flags: grace reaches
// the stream, all_events is opt-in, and a bad or misplaced grace is refused before any request.
func TestSecondaryWatchGraceAndAllEventsFlags(t *testing.T) {
	q, err := runWatch(t, map[string]string{"FLAPBOARD_FOR": "alpha"}, "--ticket", "BETA-1", "--grace", "30s")
	if err != nil {
		t.Fatal(err)
	}
	if got := q.Get("grace"); got != "30s" {
		t.Fatalf("grace = %q, want 30s", got)
	}
	if q.Get("all_events") != "" {
		t.Fatalf("all_events set without --all-events: %v", q)
	}

	q, err = runWatch(t, map[string]string{"FLAPBOARD_FOR": "alpha"}, "--for", "alpha", "--all-events")
	if err != nil {
		t.Fatal(err)
	}
	if q.Get("all_events") != "1" {
		t.Fatalf("all_events = %q, want 1 on a broad --for stream", q.Get("all_events"))
	}

	if _, err := runWatch(t, nil, "--ticket", "BETA-1", "--grace", "-1s"); err == nil || !strings.Contains(err.Error(), "--grace") {
		t.Fatalf("negative grace err=%v, want refusal", err)
	}
	if _, err := runWatch(t, nil, "--for", "alpha", "--grace", "5s"); err == nil || !strings.Contains(err.Error(), "secondary") {
		t.Fatalf("grace on a broad stream err=%v, want refusal", err)
	}
}

// TestFileHintNamesSecondaryWatchOnStderr covers D-SW4: the human `file` path prints a one-line
// next: hint naming `watch --ticket <ID>` on stderr, keeping stdout the bare ID; --json stays quiet.
func TestFileHintNamesSecondaryWatchOnStderr(t *testing.T) {
	ts := hpFakeHub(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/tickets" {
			hpWriteJSON(w, map[string]any{"display_id": "PC-7-fix-thing", "slug": "fix-thing"})
			return true
		}
		return false
	})
	args := []string{"file", "--project", "polyclav", "--title", "Fix thing", "--force", "--url", ts.URL, "--token", "tok"}
	var out, errBuf bytes.Buffer
	if rc := Run(args, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("file rc=%d err=%s", rc, errBuf.String())
	}
	if out.String() != "PC-7-fix-thing\n" {
		t.Fatalf("stdout = %q, want bare ID", out.String())
	}
	want := "next: flapboard watch --ticket PC-7-fix-thing --once --json"
	if !strings.Contains(errBuf.String(), want) {
		t.Fatalf("stderr = %q, want hint %q", errBuf.String(), want)
	}
	out.Reset()
	errBuf.Reset()
	if rc := Run(append(args, "--json"), strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("file --json rc=%d", rc)
	}
	if strings.Contains(errBuf.String(), "next:") {
		t.Fatalf("--json printed a hint on stderr: %q", errBuf.String())
	}
}

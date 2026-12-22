package cli

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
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

// TestSecondaryWatchGraceAndAllEventsFlags covers the --grace flag and the opt-in all_events query: grace reaches
// the stream, all_events is never set by default, and a bad or misplaced grace is refused before any request.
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

// eventsServer serves body as the SSE stream for every /v1/events request and records each
// request's path and query, so a test can assert the exact requests a watch made.
func eventsServer(t *testing.T, body string) (*httptest.Server, func() ([]string, []url.Values)) {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	var queries []url.Values
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		queries = append(queries, r.URL.Query())
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	return ts, func() ([]string, []url.Values) {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), paths...), append([]url.Values(nil), queries...)
	}
}

// watchQueryFor runs cmdWatch once against a one-event stream and returns the single /v1/events query.
func watchQueryFor(t *testing.T, env map[string]string, args ...string) url.Values {
	t.Helper()
	q, err := runWatch(t, env, args...)
	if err != nil {
		t.Fatalf("watch %v: %v", args, err)
	}
	return q
}

// TestSecondaryWatchRepeatedTicketFiltersInferOwner covers repeated --ticket filters on a ticket-only
// secondary: every ticket is sent, the owner is inferred, and no for= filter is added.
func TestSecondaryWatchRepeatedTicketFiltersInferOwner(t *testing.T) {
	q := watchQueryFor(t, map[string]string{"FLAPBOARD_FOR": "alpha"}, "--ticket", "BETA-1", "--ticket", "GAMMA-2")
	if got := q["ticket"]; len(got) != 2 || got[0] != "BETA-1" || got[1] != "GAMMA-2" {
		t.Fatalf("ticket = %v, want [BETA-1 GAMMA-2]", got)
	}
	if got := q["owner"]; len(got) != 1 || got[0] != "alpha" {
		t.Fatalf("owner = %v, want [alpha]", got)
	}
	if len(q["for"]) != 0 {
		t.Fatalf("secondary carried for=%v", q["for"])
	}
}

// TestSecondaryWatchCommaSeparatedTicketFilters proves --ticket BETA-1,GAMMA-2 sends the same two
// repeated ticket query values as two separate --ticket flags.
func TestSecondaryWatchCommaSeparatedTicketFilters(t *testing.T) {
	q := watchQueryFor(t, map[string]string{"FLAPBOARD_FOR": "alpha"}, "--ticket", "BETA-1,GAMMA-2")
	if got := q["ticket"]; len(got) != 2 || got[0] != "BETA-1" || got[1] != "GAMMA-2" {
		t.Fatalf("ticket = %v, want [BETA-1 GAMMA-2]", got)
	}
	if len(q["for"]) != 0 {
		t.Fatalf("secondary carried for=%v", q["for"])
	}
}

// TestExplicitForWithTicketIsBroadNotSecondary covers --for with --ticket: the broad --for duty
// stream stays the owner, the ticket filter is kept, and no owner or grace is sent.
func TestExplicitForWithTicketIsBroadNotSecondary(t *testing.T) {
	q := watchQueryFor(t, map[string]string{"FLAPBOARD_FOR": "gamma"}, "--for", "alpha", "--ticket", "BETA-1")
	if got := q["for"]; len(got) != 1 || got[0] != "alpha" {
		t.Fatalf("for = %v, want [alpha]", got)
	}
	if got := q["ticket"]; len(got) != 1 || got[0] != "BETA-1" {
		t.Fatalf("ticket = %v, want [BETA-1]", got)
	}
	if q.Get("owner") != "" || q.Get("grace") != "" {
		t.Fatalf("explicit --for stream was promoted to secondary: %v", q)
	}
}

// TestStreamsWithoutTicketAreNotSecondary keeps --project, --watcher, and --topic streams from
// being promoted to secondary watchers: none of them sends an owner or a for= filter.
func TestStreamsWithoutTicketAreNotSecondary(t *testing.T) {
	cases := map[string][]string{
		"project": {"--project", "alpha"},
		"watcher": {"--watcher", "project:alpha/agent"},
		"topic":   {"--topic", "release"},
	}
	for name, args := range cases {
		// Without an env default the stream carries no for= either; with FLAPBOARD_FOR it stays a
		// broad duty stream for alpha. Neither form is ever a secondary (no owner, grace, or ticket).
		q := watchQueryFor(t, nil, args...)
		if q.Get("owner") != "" || len(q["for"]) != 0 || q.Get("grace") != "" || len(q["ticket"]) != 0 {
			t.Fatalf("%s stream promoted to secondary: %v", name, q)
		}
		q = watchQueryFor(t, map[string]string{"FLAPBOARD_FOR": "alpha", "FLAPBOARD_ACTOR": "project:alpha/agent"}, args...)
		if q.Get("owner") != "" || q.Get("grace") != "" || len(q["ticket"]) != 0 {
			t.Fatalf("%s stream with FLAPBOARD_FOR promoted to secondary: %v", name, q)
		}
	}
}

// TestWatchCursorAndFlagsReachStream covers the cursor/--after-seq/--include-self/--actionable
// preservation: an explicit --after-seq sets the stream's since cursor, a saved --cursor-file cursor
// resumes from its epoch:seq, and --include-self still reaches the query.
func TestWatchCursorAndFlagsReachStream(t *testing.T) {
	q := watchQueryFor(t, map[string]string{"FLAPBOARD_FOR": "alpha"}, "--for", "alpha", "--after-seq", "E:7", "--include-self")
	if got := q.Get("since"); got != "E:7" {
		t.Fatalf("--after-seq E:7 did not reach the stream: since=%q query=%v", got, q)
	}
	if q.Get("include_self") != "1" {
		t.Fatalf("--include-self missing: %v", q)
	}

	cursorPath := t.TempDir() + "/cursor.json"
	if err := os.WriteFile(cursorPath, []byte(`{"epoch":"E","seq":5,"seen_zero_seq":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	q = watchQueryFor(t, map[string]string{"FLAPBOARD_FOR": "alpha"}, "--for", "alpha", "--cursor-file", cursorPath)
	if got := q.Get("since"); got != "E:5" {
		t.Fatalf("saved cursor did not resume the stream: since=%q query=%v", got, q)
	}
}

// TestWatchActionableFiltersPassiveAckOnTicketStream proves --actionable still drops passive
// ticket.acked on a ticket-only secondary stream and delivers the next actionable event.
func TestWatchActionableFiltersPassiveAckOnTicketStream(t *testing.T) {
	body := sseEvent(1, "ticket.acked", "", false) + sseEvent(2, "comment.created", "", false)
	ts, _ := eventsServer(t, body)
	for _, k := range []string{"FLAPBOARD_FOR", "FLAPBOARD_ACTOR"} {
		t.Setenv(k, "")
	}
	var out, errb bytes.Buffer
	if err := cmdWatch([]string{"--url", ts.URL, "--token", "tok", "--once", "--json", "--ticket", "BETA-1", "--actionable"}, &out, &errb); err != nil {
		t.Fatalf("watch: %v stderr=%s", err, errb.String())
	}
	if strings.Contains(out.String(), "ticket.acked") || !strings.Contains(out.String(), "comment.created") {
		t.Fatalf("--actionable output = %q; want comment.created only", out.String())
	}
}

// TestSecondaryWatchOldHubIgnoresNewParams is the skew proof: a hub that predates owner, grace, and
// all_events ignores them, and a --ticket watch still streams its event from exactly one request
// to /v1/events, with no catch-up request, retry, or fallback endpoint.
func TestSecondaryWatchOldHubIgnoresNewParams(t *testing.T) {
	ts, recorded := eventsServer(t, sseEvent(1, "comment.created", "", false))
	for _, k := range []string{"FLAPBOARD_FOR", "FLAPBOARD_ACTOR"} {
		t.Setenv(k, "")
	}
	t.Setenv("FLAPBOARD_FOR", "alpha")
	var out, errb bytes.Buffer
	args := []string{"--url", ts.URL, "--token", "tok", "--once", "--json", "--ticket", "BETA-1", "--grace", "30s", "--all-events"}
	if err := cmdWatch(args, &out, &errb); err != nil {
		t.Fatalf("watch against old hub: %v stderr=%s", err, errb.String())
	}
	paths, queries := recorded()
	if len(paths) != 1 || paths[0] != "/v1/events" {
		t.Fatalf("requests = %v, want exactly one /v1/events request", paths)
	}
	q := queries[0]
	if got := q["ticket"]; len(got) != 1 || got[0] != "BETA-1" {
		t.Fatalf("ticket = %v, want [BETA-1]", got)
	}
	if !strings.Contains(out.String(), "comment.created") {
		t.Fatalf("old hub stream delivered no event: stdout=%q stderr=%q", out.String(), errb.String())
	}
	if errb.Len() != 0 {
		t.Fatalf("unexpected stderr from old-hub stream: %q", errb.String())
	}
}

// TestSurveyHintNamesSecondaryWatchOnStderr covers cmdSurvey: the successful human path prints the
// bare-ID stdout plus the next: hint on stderr; --json and failure paths stay quiet on stderr.
func TestSurveyHintNamesSecondaryWatchOnStderr(t *testing.T) {
	respond := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/tickets" {
			hpWriteJSON(w, map[string]any{"display_id": "PC-9-survey", "targets": []string{"alpha"}})
			return true
		}
		return false
	}
	ts := hpFakeHub(t, respond)
	args := []string{"survey", "--project", "polyclav", "--title", "Pick one", "--to", "alpha", "--url", ts.URL, "--token", "tok"}
	var out, errb bytes.Buffer
	if rc := Run(args, strings.NewReader(""), &out, &errb); rc != 0 {
		t.Fatalf("survey rc=%d stderr=%s", rc, errb.String())
	}
	if !strings.HasPrefix(out.String(), "PC-9-survey (targets: alpha)") {
		t.Fatalf("stdout = %q", out.String())
	}
	want := "next: flapboard watch --ticket PC-9-survey --once --json"
	if !strings.Contains(errb.String(), want) {
		t.Fatalf("stderr = %q, want hint %q", errb.String(), want)
	}

	out.Reset()
	errb.Reset()
	if rc := Run(append(args, "--json"), strings.NewReader(""), &out, &errb); rc != 0 {
		t.Fatalf("survey --json rc=%d stderr=%s", rc, errb.String())
	}
	if strings.Contains(errb.String(), "next:") || !strings.Contains(out.String(), `"display_id"`) {
		t.Fatalf("--json stdout=%q stderr=%q; want JSON and no hint", out.String(), errb.String())
	}

	failing := hpFakeHub(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/tickets" {
			w.WriteHeader(http.StatusInternalServerError)
			hpWriteJSON(w, map[string]any{"error": map[string]any{"code": "boom", "message": "boom"}})
			return true
		}
		return false
	})
	out.Reset()
	errb.Reset()
	failArgs := []string{"survey", "--project", "polyclav", "--title", "Pick one", "--to", "alpha", "--url", failing.URL, "--token", "tok"}
	if rc := Run(failArgs, strings.NewReader(""), &out, &errb); rc == 0 {
		t.Fatalf("failed survey returned rc=0; stdout=%q", out.String())
	}
	if strings.Contains(errb.String(), "next:") || out.Len() != 0 {
		t.Fatalf("failed survey printed hint or stdout: stdout=%q stderr=%q", out.String(), errb.String())
	}
}

// TestWatchHelpDocumentsGraceAndAllEvents is the docs parity check: the watch help and the command
// registry both name --grace and --all-events, matching the live cmdWatch flag definitions.
func TestWatchHelpDocumentsGraceAndAllEvents(t *testing.T) {
	var errb bytes.Buffer
	_ = cmdWatch([]string{"--help"}, io.Discard, &errb)
	help := errb.String()
	for _, flagName := range []string{"-grace", "-all-events"} {
		if !strings.Contains(help, flagName) {
			t.Fatalf("watch --help lacks %s: %s", flagName, help)
		}
	}
	var summary string
	for _, d := range commandRegistry {
		if d.Name == "watch" {
			summary = d.Summary
		}
	}
	for _, want := range []string{"--grace", "--all-events", "--ticket", "FLAPBOARD_FOR"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("watch registry summary lacks %s: %q", want, summary)
		}
	}
}

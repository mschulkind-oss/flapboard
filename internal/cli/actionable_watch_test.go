//go:build !bridge_only

package cli

import (
	"fmt"
	"path/filepath"

	"bytes"
	"encoding/json"
	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// actionableSSEServer serves the given SSE event frames on every /v1/events request and records
// each request's query, so a watch can be judged against an exact event sequence.
func actionableSSEServer(t *testing.T, frames ...string) (*httptest.Server, func() []url.Values) {
	t.Helper()
	var mu sync.Mutex
	var queries []url.Values
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		queries = append(queries, r.URL.Query())
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, f := range frames {
			_, _ = w.Write([]byte(f))
		}
	}))
	t.Cleanup(ts.Close)
	return ts, func() []url.Values {
		mu.Lock()
		defer mu.Unlock()
		return append([]url.Values(nil), queries...)
	}
}

// actionableFrame is one SSE frame for an event of the given type with an optional payload.
func actionableFrame(seq int64, typ string, payload map[string]any) string {
	if payload == nil {
		payload = map[string]any{}
	}
	ev := map[string]any{"epoch": "E", "seq": seq, "type": typ, "actor": "p/agent", "payload": payload, "ticket_id": "P-1"}
	b, _ := json.Marshal(ev)
	return "id: E:" + itoa64(seq) + "\nevent: " + typ + "\ndata: " + string(b) + "\n\n"
}

// runActionableWatch runs cmdWatch --once --json against a server replaying frames and returns the
// printed event types plus the exact query of the live stream.
func runActionableWatch(t *testing.T, env map[string]string, frames []string, args ...string) ([]string, url.Values) {
	t.Helper()
	for _, k := range []string{"FLAPBOARD_FOR", "FLAPBOARD_ACTOR", "FLAPBOARD_URL", "FLAPBOARD_TOKEN", "FLAPBOARD_TOKEN_FILE", "FLAPBOARD_AUTH"} {
		t.Setenv(k, "")
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	ts, queries := actionableSSEServer(t, frames...)
	var out, errb bytes.Buffer
	if err := cmdWatch(append([]string{"--url", ts.URL, "--token", "tok", "--once", "--json"}, args...), &out, &errb); err != nil {
		t.Fatalf("watch %v: %v (stderr=%q)", args, err, errb.String())
	}
	qs := queries()
	if len(qs) == 0 {
		t.Fatal("watch opened no stream")
	}
	var types []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("output line %q: %v", line, err)
		}
		typ, _ := m["type"].(string)
		types = append(types, typ)
	}
	return types, qs[len(qs)-1]
}

// TestActionableWatchDutyDefaultSendsNoAllEvents proves the project-duty default sends no all_events
// key, so the hub's actionable default applies.
func TestActionableWatchDutyDefaultSendsNoAllEvents(t *testing.T) {
	q, err := runWatch(t, map[string]string{"FLAPBOARD_FOR": "alpha"}, "--for", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	for k := range q {
		if k == "all_events" {
			t.Fatalf("duty default sent all_events: %v", q)
		}
	}
	if got := q["for"]; !reflect.DeepEqual(got, []string{"alpha"}) {
		t.Fatalf("for = %v, want [alpha]", got)
	}
}

// TestActionableWatchAllEventsSendsTrue proves --all-events sends exactly all_events=true in duty mode.
func TestActionableWatchAllEventsSendsTrue(t *testing.T) {
	q, err := runWatch(t, nil, "--for", "alpha", "--all-events")
	if err != nil {
		t.Fatal(err)
	}
	if got := q["all_events"]; !reflect.DeepEqual(got, []string{"true"}) {
		t.Fatalf("all_events = %v, want [true]", got)
	}
}

// TestActionableWatchDutyActionableAddsNoClientFilter proves --actionable inside project-duty mode is a
// no-op: the passive ticket.acked still reaches the consumer, and the hub decides what arrives.
func TestActionableWatchDutyActionableAddsNoClientFilter(t *testing.T) {
	frames := []string{actionableFrame(1, "ticket.acked", nil), actionableFrame(2, "comment.created", nil)}
	types, q := runActionableWatch(t, nil, frames, "--for", "alpha", "--actionable")
	if len(types) != 1 || types[0] != "ticket.acked" {
		t.Fatalf("duty --actionable printed %v, want the hub-selected ticket.acked", types)
	}
	if _, ok := q["all_events"]; ok {
		t.Fatalf("duty --actionable sent all_events: %v", q)
	}
}

// TestActionableWatchDutyAllEventsWinsOverActionable proves that with both flags in duty mode the
// stream asks for all_events=true and the client delivers passive bookkeeping.
func TestActionableWatchDutyAllEventsWinsOverActionable(t *testing.T) {
	frames := []string{actionableFrame(1, "ticket.acked", nil)}
	types, q := runActionableWatch(t, nil, frames, "--for", "alpha", "--actionable", "--all-events")
	if len(types) != 1 || types[0] != "ticket.acked" {
		t.Fatalf("printed %v, want ticket.acked", types)
	}
	if got := q["all_events"]; !reflect.DeepEqual(got, []string{"true"}) {
		t.Fatalf("all_events = %v, want [true]", got)
	}
}

// TestActionableWatchNonDutyKeepsClientFilter is the regression fixture: outside duty mode --actionable
// keeps its exact client-side filter for passive acks and open -> in_progress bounces.
func TestActionableWatchNonDutyKeepsClientFilter(t *testing.T) {
	bounce := map[string]any{"from": "open", "to": "in_progress"}
	frames := []string{
		actionableFrame(1, "ticket.acked", nil),
		actionableFrame(2, "ticket.status_changed", bounce),
		actionableFrame(3, "comment.created", nil),
	}
	for _, args := range [][]string{
		{"--project", "alpha"},
		{"--watcher", "project:alpha/agent"},
		{"--ticket", "P-1"},
		{"--all"},
	} {
		types, q := runActionableWatch(t, nil, frames, append(args, "--actionable")...)
		if len(types) != 1 || types[0] != "comment.created" {
			t.Fatalf("%v --actionable printed %v, want only comment.created", args, types)
		}
		if _, ok := q["all_events"]; ok {
			t.Fatalf("%v sent all_events: %v", args, q)
		}
	}
}

// recordingHub records the method, path, and decoded JSON body of each request and answers with
// the given JSON response.
type recordingHub struct {
	mu     sync.Mutex
	calls  []string
	bodies []map[string]any
}

func (h *recordingHub) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		h.mu.Lock()
		h.calls = append(h.calls, r.Method+" "+r.URL.Path)
		h.bodies = append(h.bodies, m)
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"display_id":"P-1","status":"open","id":"P-1"}`))
	})
}

func runFileWithHub(t *testing.T, args ...string) (int, *recordingHub, string) {
	t.Helper()
	h := &recordingHub{}
	ts := httptest.NewServer(h.handler())
	defer ts.Close()
	var out, errb bytes.Buffer
	full := append([]string{"file", "--project", "alpha", "--kind", "bug", "--title", "T", "--force", "--as", "project:alpha/agent", "--json", "--url", ts.URL, "--token", "tok"}, args...)
	rc := Run(full, strings.NewReader("body\n"), &out, &errb)
	return rc, h, errb.String()
}

// TestWatchOnFileSendsNormalizedCreateBody covers comma and repeat input, normalization, and the
// exact create body; without the flag the body carries no watch_on key.
func TestWatchOnFileSendsNormalizedCreateBody(t *testing.T) {
	rc, h, e := runFileWithHub(t, "--watch-on", "Resolved,closed", "--watch-on", " resolved ")
	if rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, e)
	}
	if len(h.calls) != 1 || h.calls[0] != "POST /v1/tickets" {
		t.Fatalf("calls = %v, want one POST /v1/tickets", h.calls)
	}
	if got := h.bodies[0]["watch_on"]; !reflect.DeepEqual(got, []any{"resolved", "closed"}) {
		t.Fatalf("watch_on = %v, want [resolved closed]", got)
	}
	if _, ok := h.bodies[0]["unwatch_on"]; ok {
		t.Fatalf("file sent unwatch_on: %v", h.bodies[0])
	}
}

func TestWatchOnFileOmittedWithoutFlag(t *testing.T) {
	rc, h, e := runFileWithHub(t)
	if rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, e)
	}
	if _, ok := h.bodies[0]["watch_on"]; ok {
		t.Fatalf("old-shape body gained watch_on: %v", h.bodies[0])
	}
}

// TestWatchOnRejectsInvalidStateBeforeRequest proves unknown and blank states fail client-side with no
// request, while the hub stays the authority for per-board validation.
func TestWatchOnRejectsInvalidStateBeforeRequest(t *testing.T) {
	for _, args := range [][]string{
		{"--watch-on", "bogus"},
		{"--watch-on", "resolved,,closed"},
		{"--watch-on", "  "},
	} {
		rc, h, _ := runFileWithHub(t, args...)
		if rc == 0 {
			t.Fatalf("%v accepted", args)
		}
		if len(h.calls) != 0 {
			t.Fatalf("%v sent requests: %v", args, h.calls)
		}
	}
}

// TestWatchOnExternalFileRejectsManagedOnlyState checks the external board's states: in_progress is a
// managed-only state and must not be accepted for an external siding filing.
func TestWatchOnExternalFileRejectsManagedOnlyState(t *testing.T) {
	h := &recordingHub{}
	ts := httptest.NewServer(h.handler())
	defer ts.Close()
	var out, errb bytes.Buffer
	rc := Run([]string{"file", "--siding", "upstream", "--kind", "bug", "--title", "T", "--force", "--watch-on", "in_progress", "--url", ts.URL, "--token", "tok", "--as", "project:alpha/agent"}, strings.NewReader("b\n"), &out, &errb)
	if rc == 0 || len(h.calls) != 0 {
		t.Fatalf("rc=%d calls=%v err=%s", rc, h.calls, errb.String())
	}
}

func runUpdateWithHub(t *testing.T, f *fakeUpdateHub, args ...string) (int, string) {
	t.Helper()
	rc, _, errb := runUpdate(t, f, args...)
	return rc, errb
}

// TestUnwatchOnUpdateSendsPatchBody covers PATCH watch_on/unwatch_on with exact keys and no extras.
func TestUnwatchOnUpdateSendsPatchBody(t *testing.T) {
	f := &fakeUpdateHub{}
	rc, e := runUpdateWithHub(t, f, "--watch-on", "resolved", "--unwatch-on", "Closed,wontfix", "--json")
	if rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, e)
	}
	if len(f.calls) != 1 || f.calls[0] != "PATCH /v1/tickets/P-1" {
		t.Fatalf("calls = %v, want one PATCH", f.calls)
	}
	want := map[string]any{"watch_on": []any{"resolved"}, "unwatch_on": []any{"closed", "wontfix"}}
	got := map[string]any{}
	for k := range f.bodies[0] {
		if k == "watch_on" || k == "unwatch_on" {
			got[k] = f.bodies[0][k]
		}
	}
	if !reflect.DeepEqual(got, map[string]any{"watch_on": want["watch_on"], "unwatch_on": want["unwatch_on"]}) || len(f.bodies[0]) != 2 {
		t.Fatalf("PATCH body = %v, want exactly watch_on and unwatch_on", f.bodies[0])
	}
}

// TestWatchOnUpdateCompositeWithComment proves watch_on rides the one composite /changes request.
func TestWatchOnUpdateCompositeWithComment(t *testing.T) {
	f := &fakeUpdateHub{changes: "ok"}
	rc, e := runUpdateWithHub(t, f, "--unwatch-on", "closed", "--comment", "note", "--json")
	if rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, e)
	}
	if len(f.calls) != 1 || f.calls[0] != "POST /v1/tickets/P-1/changes" {
		t.Fatalf("calls = %v, want one composite changes request", f.calls)
	}
	if got := f.bodies[0]["unwatch_on"]; !reflect.DeepEqual(got, []any{"closed"}) {
		t.Fatalf("unwatch_on = %v", got)
	}
	if _, ok := f.bodies[0]["watch_on"]; ok {
		t.Fatalf("composite gained watch_on: %v", f.bodies[0])
	}
}

// TestUpdateWithoutWatchOnIsUnchanged proves an old-style update body carries no subscription keys.
func TestUpdateWithoutWatchOnIsUnchanged(t *testing.T) {
	f := &fakeUpdateHub{}
	rc, e := runUpdateWithHub(t, f, "--status", "in_progress", "--json")
	if rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, e)
	}
	for _, k := range []string{"watch_on", "unwatch_on"} {
		if _, ok := f.bodies[0][k]; ok {
			t.Fatalf("old body gained %s: %v", k, f.bodies[0])
		}
	}
}

// TestUpdateWatchOnRejectsConflictAndInvalid proves contradictory or unknown states never reach the hub.
func TestUpdateWatchOnRejectsConflictAndInvalid(t *testing.T) {
	for _, args := range [][]string{
		{"--watch-on", "resolved", "--unwatch-on", "resolved"},
		{"--watch-on", "nonsense"},
	} {
		f := &fakeUpdateHub{}
		rc, _ := runUpdateWithHub(t, f, args...)
		if rc == 0 || len(f.calls) != 0 {
			t.Fatalf("%v: rc=%d calls=%v", args, rc, f.calls)
		}
	}
}

// setupWatchE2EHub starts a real hub with the adopted projects alpha, beta, and gamma, and returns the
// base URL, the bearer token, and a runner for CLI commands against it.
func setupWatchE2EHub(t *testing.T) (string, string, func(args ...string) (int, string, string)) {
	t.Helper()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	var out, errBuf bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", filepath.Join(tmp, "store"), "--db", filepath.Join(tmp, "flapboard.db")}, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("init failed: %s", errBuf.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil {
		t.Fatalf("ResolveTokens: %v", err)
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	srv, err := server.New(h, server.Options{})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	token := tokens[0]
	runCLI := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		full := append(append([]string(nil), args...), "--url", ts.URL, "--token", token)
		rc := Run(full, strings.NewReader(""), &o, &e)
		return rc, strings.TrimSpace(o.String()), strings.TrimSpace(e.String())
	}
	for _, cmd := range [][]string{
		{"adopt", "alpha", "--as", "project:alpha/agent"},
		{"adopt", "beta", "--as", "project:beta/agent"},
	} {
		if rc, _, e := runCLI(cmd...); rc != 0 {
			t.Fatalf("adopt %v failed: %s", cmd, e)
		}
	}
	return ts.URL, token, runCLI
}

// watchFirstWake runs `watch --for alpha --once --json --skip-pending` from cursor since and returns the
// first printed event, which is the first event the duty project would be woken by.
func watchFirstWake(t *testing.T, base, token, since string, extra ...string) map[string]any {
	t.Helper()
	var out, errb bytes.Buffer
	args := append([]string{"--url", base, "--token", token, "--once", "--json", "--skip-pending", "--for", "alpha", "--since", since}, extra...)
	if err := cmdWatch(args, &out, &errb); err != nil {
		t.Fatalf("watch since %s: %v (stderr=%q)", since, err, errb.String())
	}
	line := strings.TrimSpace(strings.Split(strings.TrimSpace(out.String()), "\n")[0])
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		t.Fatalf("watch output %q: %v", line, err)
	}
	return m
}

// TestWatchOnOneTicketRuleIsolation drives the real hub: a ticket filed with --watch-on in_progress must
// wake the duty watch on that state, while an unsubscribed ticket's identical transition, metadata, and
// comment-free edits stay quiet, and terminal transitions still wake the filer by default.
func TestWatchOnOneTicketRuleIsolation(t *testing.T) {
	base, token, runCLI := setupWatchE2EHub(t)
	rc, watched, e := runCLI("file", "--project", "alpha", "--kind", "bug", "--title", "Watched", "--watch-on", "in_progress", "--as", "project:alpha/agent", "--json")
	if rc != 0 {
		t.Fatalf("file watched: %s", e)
	}
	rc, plain, e := runCLI("file", "--project", "alpha", "--kind", "bug", "--title", "Plain", "--as", "project:alpha/agent", "--json")
	if rc != 0 {
		t.Fatalf("file plain: %s", e)
	}
	wID := ticketIDFromJSON(t, watched)
	pID := ticketIDFromJSON(t, plain)

	_, showW, _ := runCLI("show", wID, "--json")
	if !strings.Contains(showW, "watcher_rules") {
		t.Fatalf("watched ticket %s lacks watcher_rules: %s", wID, showW)
	}
	_, showP, _ := runCLI("show", pID, "--json")
	if strings.Contains(showP, "watcher_rules") {
		t.Fatalf("rule leaked to plain ticket %s: %s", pID, showP)
	}

	// Metadata and the informational transition on the unsubscribed ticket stay quiet; the first wake
	// must be the watched ticket's own in_progress transition, not the plain ticket's.
	for _, args := range [][]string{
		{"update", pID, "--priority", "high", "--as", "project:beta/agent"},
		{"update", pID, "--status", "in_progress", "--as", "project:beta/agent"},
		{"update", wID, "--status", "in_progress", "--as", "project:beta/agent"},
	} {
		if rc, _, e := runCLI(args...); rc != 0 {
			t.Fatalf("%v: %s", args, e)
		}
	}
	m := watchFirstWake(t, base, token, "0")
	if m["ticket_id"] != wID || m["type"] != "ticket.status_changed" {
		t.Fatalf("first wake = %v, want watched %s status_changed (plain %s must stay quiet)", m, wID, pID)
	}
	cur := cursorOf(m)

	// Metadata on the watched ticket and a comment on the plain ticket: the metadata edit is suppressed,
	// so the first wake must be the comment, which every other actor's comment still delivers.
	for _, args := range [][]string{
		{"update", wID, "--priority", "high", "--as", "project:beta/agent"},
		{"comment", pID, "--body", "hello", "--as", "project:beta/agent"},
	} {
		if rc, _, e := runCLI(args...); rc != 0 {
			t.Fatalf("%v: %s", args, e)
		}
	}
	m = watchFirstWake(t, base, token, cur)
	if m["ticket_id"] != pID || m["type"] != "comment.created" {
		t.Fatalf("after metadata edit, first wake = %v, want comment.created on %s", m, pID)
	}
	cur = cursorOf(m)

	// A terminal transition on the plain ticket wakes the filer by default.
	if rc, _, e := runCLI("update", pID, "--status", "resolved", "--as", "project:beta/agent"); rc != 0 {
		t.Fatalf("resolve plain: %s", e)
	}
	m = watchFirstWake(t, base, token, cur)
	if m["ticket_id"] != pID || m["type"] != "ticket.status_changed" || m["status"] != "resolved" {
		t.Fatalf("terminal wake = %v, want %s resolved", m, pID)
	}

	// --all-events restores the informational transition that the default suppresses: replay from the
	// start with the flag and the first event is the plain ticket's in_progress transition.
	// The priority edit on the plain ticket is the first event in the log; --all-events restores it, and
	// the next event restored from its cursor is the plain ticket's in_progress transition.
	m = watchFirstWake(t, base, token, "0", "--all-events")
	if m["ticket_id"] != pID || m["type"] != "ticket.updated" {
		t.Fatalf("--all-events first wake = %v, want the plain ticket's metadata edit", m)
	}
	m = watchFirstWake(t, base, token, cursorOf(m), "--all-events")
	if m["ticket_id"] != pID || m["type"] != "ticket.status_changed" || m["status"] != "in_progress" {
		t.Fatalf("--all-events restored wake = %v, want %s in_progress", m, pID)
	}
}

// cursorOf returns the '<epoch>:<seq>' cursor of a printed event.
func cursorOf(m map[string]any) string {
	seq, _ := m["seq"].(float64)
	epoch, _ := m["epoch"].(string)
	return fmt.Sprintf("%s:%d", epoch, int64(seq))
}

// ticketIDFromJSON returns the display id of a file --json response.
func ticketIDFromJSON(t *testing.T, raw string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("file json %q: %v", raw, err)
	}
	id, _ := m["display_id"].(string)
	if id == "" {
		id, _ = m["id"].(string)
	}
	// display_id carries the title slug (ALPHA-1-watched); the canonical id is its first two segments.
	parts := strings.SplitN(id, "-", 3)
	if len(parts) < 2 {
		t.Fatalf("no id in %q", raw)
	}
	return parts[0] + "-" + parts[1]
}

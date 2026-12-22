//go:build !bridge_only

package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

// watchFrames opens an SSE events stream for dur with extra headers and returns its data frames.
func watchFrames(t *testing.T, client *http.Client, url, tok string, hdr map[string]string, dur time.Duration) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), dur)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out []string
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "data:") {
			out = append(out, line)
		}
	}
	return out
}

// framesMentioning counts data frames that name ticket tid and the event type typ.
func framesMentioning(frames []string, tid, typ string) int {
	n := 0
	for _, f := range frames {
		if strings.Contains(f, tid) && strings.Contains(f, `"type":"`+typ+`"`) {
			n++
		}
	}
	return n
}

// TestAllEventsReplayMatchesLiveFiltering proves replay (since=0) and live delivery apply the same
// all_events decision to a metadata-only update: suppressed by default, delivered with the opt-in.
func TestAllEventsReplayMatchesLiveFiltering(t *testing.T) {
	ts, tok, _ := newTestServer(t, false)
	client := ts.Client()
	adoptTwo(t, ts, tok)
	cases := []struct {
		query string
		want  int
	}{
		{"", 0},
		{"all_events=false", 0},
		{"all_events=yes", 0},
		{"all_events=true", 1},
		{"all_events=1", 1},
	}
	for _, c := range cases {
		// A fresh ticket per case keeps replay (since=0) counts independent of earlier cases.
		tid := fileWatchRuleTicket(t, client, ts.URL, tok, "proj-a")
		if st, raw := doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+tid, tok, "human:matt", "", map[string]any{"priority": "high"}); st != http.StatusOK {
			t.Fatalf("patch status=%d body=%s", st, raw)
		}
		base := ts.URL + "/v1/events?for=proj-a&since=0"
		if c.query != "" {
			base += "&" + c.query
		}
		replay := watchFrames(t, client, base, tok, nil, 500*time.Millisecond)
		if got := framesMentioning(replay, tid, "ticket.updated"); got != c.want {
			t.Fatalf("replay %q delivered %d ticket.updated frames, want %d", c.query, got, c.want)
		}

		live := make(chan []string, 1)
		url := ts.URL + "/v1/events?for=proj-a"
		if c.query != "" {
			url += "&" + c.query
		}
		go func() { live <- watchFrames(t, client, url, tok, nil, 800*time.Millisecond) }()
		time.Sleep(100 * time.Millisecond)
		if st, raw := doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+tid, tok, "human:matt", "", map[string]any{"priority": "low"}); st != http.StatusOK {
			t.Fatalf("live patch status=%d body=%s", st, raw)
		}
		if got := framesMentioning(<-live, tid, "ticket.updated"); got != c.want {
			t.Fatalf("live %q delivered %d ticket.updated frames, want %d", c.query, got, c.want)
		}
	}
}

// TestAllEventsTrustedProxyCannotReadOtherProject proves all_events=true never widens a trusted
// proxy's project scope: a proj-a scoped caller never receives a proj-b ticket's events, while the
// proj-b scoped caller does (positive control).
func TestAllEventsTrustedProxyCannotReadOtherProject(t *testing.T) {
	ts, tok, _ := newTestServer(t, true)
	client := ts.Client()
	adoptTwo(t, ts, tok)
	tid := fileWatchRuleTicket(t, client, ts.URL, tok, "proj-b")
	if st, raw := doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+tid, tok, "human:matt", "proj-b", map[string]any{"priority": "high"}); st != http.StatusOK {
		t.Fatalf("patch status=%d body=%s", st, raw)
	}
	for _, q := range []string{"/v1/events?since=0&all_events=true", "/v1/events?for=proj-a&since=0&all_events=true", "/v1/events?for=proj-b&since=0&all_events=true"} {
		hdr := map[string]string{"X-Actor": "human:matt", "X-Scope-Project": "proj-a"}
		if got := framesMentioning(watchFrames(t, client, ts.URL+q, tok, hdr, 500*time.Millisecond), tid, "ticket.created"); got != 0 {
			t.Fatalf("proj-a scoped caller received proj-b ticket on %s", q)
		}
	}
	ctrl := map[string]string{"X-Actor": "human:matt", "X-Scope-Project": "proj-b"}
	if got := framesMentioning(watchFrames(t, client, ts.URL+"/v1/events?since=0&all_events=true", tok, ctrl, 500*time.Millisecond), tid, "ticket.created"); got != 1 {
		t.Fatalf("proj-b scoped control saw %d ticket.created frames, want 1", got)
	}
}

func TestAllEventsKeepsAuthenticationAndTicketReadGate(t *testing.T) {
	ts, _, h := newPolicyTestServer(t, false)
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "hide-alpha-questions", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead},
		Projects: []string{"alpha"}, Kinds: []string{"question"}, Effect: "forbid",
	})
	create := func(kind string) string {
		t.Helper()
		ticket, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: kind, Kind: kind, Actor: "human:test"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.UpdateTicket(ticket.ID, hub.UpdateTicketInput{Priority: new("high"), Actor: "human:test"}); err != nil {
			t.Fatal(err)
		}
		return ticket.ID
	}
	hidden, visible := create("question"), create("task")
	path := ts.URL + "/v1/events?for=alpha&since=0&all_events=true"
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated all-events status = %d", resp.StatusCode)
	}
	frames := openEventStream(t, ts, "tok-alpha", "for=alpha&since=0&all_events=true")
	got := collectUntil(t, frames, `"type":"ticket.updated"`)
	if anyContains(got, hidden) || !anyContains(got, visible) {
		t.Fatalf("all-events must only expose readable updates: %v", got)
	}
}

func TestActionableWatchSanitizesDutyProjects(t *testing.T) {
	srv, _, own, _, _ := newSanitizeFixture(t)
	gate := srv.newWebReadGateForRequest(bearerReq("tok-alpha"))
	for name, list := range map[string]any{
		"live": []string{"alpha", "beta"}, "replay": []any{"alpha", "beta"},
	} {
		t.Run(name, func(t *testing.T) {
			ev := model.Event{Type: "ticket.status_changed", Project: "alpha", TicketID: own,
				Payload: map[string]any{index.DutyProjectsKey: list}}
			out := gate.sanitizeEvent(ev)
			got, err := json.Marshal(out.Payload[index.DutyProjectsKey])
			if err != nil || string(got) != `["alpha"]` {
				t.Fatalf("visible duty projects: %s (%v)", got, err)
			}
			original, err := json.Marshal(ev.Payload[index.DutyProjectsKey])
			if err != nil || string(original) != `["alpha","beta"]` {
				t.Fatalf("sanitization changed routing snapshot: %s (%v)", original, err)
			}
		})
	}
}

// countEventFrames returns the number of replayed data frames for a proj-a and proj-b replay.
func countEventFrames(t *testing.T, client *http.Client, ts *httptest.Server, tok string) int {
	t.Helper()
	return len(watchFrames(t, client, ts.URL+"/v1/events?since=0&all_events=true", tok, map[string]string{"X-Actor": "human:matt"}, 400*time.Millisecond))
}

// TestRejectedSubscriptionEditsWriteNothingAndEmitNothing proves malformed and denied watch_on edits
// leave the stored rules, the comment set, and the event stream unchanged.
func TestRejectedSubscriptionEditsWriteNothingAndEmitNothing(t *testing.T) {
	ts, tok, _ := newTestServer(t, true)
	client := ts.Client()
	adoptTwo(t, ts, tok)
	tid := fileWatchRuleTicket(t, client, ts.URL, tok, "proj-a")
	before := countEventFrames(t, client, ts, tok)

	// Malformed create: refused before any ticket is written.
	st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", tok, "human:matt", "", map[string]any{
		"project": "proj-a", "kind": "bug", "title": "Bad", "watch_on": []string{"bogus"},
	})
	if st != http.StatusBadRequest || !strings.Contains(string(raw), "create_failed") {
		t.Fatalf("malformed create status=%d body=%s, want 400 create_failed", st, raw)
	}
	// Malformed PATCH.
	st, raw = doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+tid, tok, "human:matt", "", map[string]any{"watch_on": []string{"bogus"}})
	if st != http.StatusBadRequest || !strings.Contains(string(raw), "update_failed") {
		t.Fatalf("malformed patch status=%d body=%s", st, raw)
	}
	// Malformed composite with a comment: no comment and no event.
	st, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/changes", tok, "human:matt", "", map[string]any{
		"comment": "must-not-land", "watch_on": []string{"bogus"},
	})
	if st != http.StatusBadRequest || !strings.Contains(string(raw), "update_failed") {
		t.Fatalf("malformed composite status=%d body=%s", st, raw)
	}
	// Denied cross-project PATCH and composite from a proj-b scoped caller on a proj-a ticket.
	st, raw = doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+tid, tok, "human:matt", "proj-b", map[string]any{"watch_on": []string{"resolved"}})
	if st != http.StatusNotFound {
		t.Fatalf("denied patch status=%d body=%s, want 404", st, raw)
	}
	st, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/changes", tok, "human:matt", "proj-b", map[string]any{
		"comment": "denied-must-not-land", "watch_on": []string{"resolved"},
	})
	if st != http.StatusNotFound {
		t.Fatalf("denied composite status=%d body=%s, want 404", st, raw)
	}

	if after := countEventFrames(t, client, ts, tok); after != before {
		t.Fatalf("rejected edits emitted events: before=%d after=%d", before, after)
	}
	st, raw = doReq(t, client, http.MethodGet, ts.URL+"/v1/tickets/"+tid, tok, "human:matt", "", nil)
	if st != http.StatusOK {
		t.Fatalf("get status=%d", st)
	}
	if strings.Contains(string(raw), "must-not-land") || strings.Contains(string(raw), "denied-must-not-land") {
		t.Fatalf("rejected edit persisted a comment: %s", raw)
	}
	if rules := watchRulesFor(t, decodeJSONMap(t, raw)); len(rules) != 0 {
		t.Fatalf("rejected edits changed rules: %v", rules)
	}
}

//go:build !bridge_only

package server

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// watchRulesFor returns the watcher_rules map of a ticket JSON body, or nil when absent.
func watchRulesFor(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	rules, _ := m["watcher_rules"].(map[string]any)
	return rules
}

// subscriberStates returns the states a subscriber holds in a ticket JSON body.
func subscriberStates(t *testing.T, m map[string]any, who string) []string {
	t.Helper()
	rule, _ := watchRulesFor(t, m)[who].(map[string]any)
	var out []string
	for _, s := range rule["states"].([]any) {
		out = append(out, s.(string))
	}
	return out
}

func adoptTwo(t *testing.T, ts *httptest.Server, tok string) {
	t.Helper()
	for _, slug := range []string{"proj-a", "proj-b"} {
		if st, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", tok, "admin", "", map[string]any{"slug": slug}); st != http.StatusCreated {
			t.Fatalf("adopt %s status=%d body=%s", slug, st, raw)
		}
	}
}

// fileWatchRuleTicket files a ticket in project and returns its id.
func fileWatchRuleTicket(t *testing.T, client *http.Client, base, tok, project string) string {
	t.Helper()
	st, raw := doReq(t, client, http.MethodPost, base+"/v1/tickets", tok, "human:matt", "", map[string]any{
		"project": project, "kind": "bug", "title": "Watched " + project,
	})
	if st != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", st, raw)
	}
	return decodeJSONMap(t, raw)["id"].(string)
}

// TestAllEventsOptInLiftsTicketWatchSuppression covers all_events on the live stream: a primary
// proj-a stream is suppressed for a comment on a ticket with a secondary proj-a watch, unless the
// caller opts in with all_events=true or 1. False, unknown, and absent values keep the suppression.
func TestAllEventsOptInLiftsTicketWatchSuppression(t *testing.T) {
	// The server trusts X-Scope-Project so the secondary can present an authorized proj-a identity; the
	// unbound admin token alone may not claim an owner.
	ts, tok, _ := newTestServer(t, true)
	client := ts.Client()
	adoptTwo(t, ts, tok)
	cases := []struct {
		query string
		want  bool
	}{
		{"all_events=true", true},
		{"all_events=1", true},
		{"all_events=false", false},
		{"all_events=yes", false},
		{"", false},
	}
	for _, c := range cases {
		tid := fileWatchRuleTicket(t, client, ts.URL, tok, "proj-a")
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		primaryURL := ts.URL + "/v1/events?for=proj-a"
		if c.query != "" {
			primaryURL += "&" + c.query
		}
		primary := openWatch(t, client, ctx, primaryURL, tok)
		secCtx, secCancel := context.WithCancel(ctx)
		secReq, err := http.NewRequestWithContext(secCtx, http.MethodGet, ts.URL+"/v1/events?ticket="+tid+"&owner=proj-a&grace=0s", nil)
		if err != nil {
			t.Fatal(err)
		}
		secReq.Header.Set("Authorization", "Bearer "+tok)
		secReq.Header.Set("X-Scope-Project", "proj-a")
		sec, err := client.Do(secReq)
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
		if st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/comments", tok, "human:matt", "", map[string]any{"body": "ping"}); st != http.StatusCreated {
			t.Fatalf("comment status=%d body=%s", st, raw)
		}
		done := make(chan bool, 1)
		go func() {
			sc := bufio.NewScanner(primary.Body)
			for sc.Scan() {
				if line := sc.Text(); strings.HasPrefix(line, "data:") && strings.Contains(line, tid) {
					done <- true
					return
				}
			}
			done <- false
		}()
		got := false
		select {
		case got = <-done:
		case <-time.After(800 * time.Millisecond):
		}
		secCancel()
		_ = sec.Body.Close()
		_ = primary.Body.Close()
		cancel()
		if got != c.want {
			t.Fatalf("live %q delivered=%v want %v", c.query, got, c.want)
		}
	}
}

// TestWatchOnCreatePatchAndUnwatch covers create watch_on, PATCH watch_on/unwatch_on, the additive
// watcher_rules response, and that unwatch_on is ignored on create.
func TestWatchOnCreatePatchAndUnwatch(t *testing.T) {
	ts, tok, _ := newTestServer(t, false)
	client := ts.Client()
	adoptTwo(t, ts, tok)
	st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", tok, "human:matt", "", map[string]any{
		"project": "proj-a", "kind": "bug", "title": "Rules", "watch_on": []string{"resolved"}, "unwatch_on": []string{"closed"},
	})
	if st != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", st, raw)
	}
	m := decodeJSONMap(t, raw)
	tid := m["id"].(string)
	if got := subscriberStates(t, m, "human:matt"); len(got) != 1 || got[0] != "resolved" {
		t.Fatalf("create watcher_rules states=%v", got)
	}
	if len(watchRulesFor(t, m)) != 1 {
		t.Fatalf("unwatch_on must be ignored on create: %v", m["watcher_rules"])
	}

	st, raw = doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+tid, tok, "human:matt", "", map[string]any{"watch_on": []string{"closed"}})
	if st != http.StatusOK {
		t.Fatalf("patch watch_on status=%d body=%s", st, raw)
	}
	if got := subscriberStates(t, decodeJSONMap(t, raw), "human:matt"); len(got) != 2 {
		t.Fatalf("patch watch_on states=%v", got)
	}
	st, raw = doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+tid, tok, "human:matt", "", map[string]any{"unwatch_on": []string{"resolved", "closed"}})
	if st != http.StatusOK {
		t.Fatalf("patch unwatch_on status=%d body=%s", st, raw)
	}
	if rules := watchRulesFor(t, decodeJSONMap(t, raw)); len(rules) != 0 {
		t.Fatalf("after unwatch watcher_rules=%v, want none", rules)
	}
}

// TestWatchOnSpoofingAndInvalidStateWriteNothing covers anti-spoofing (the subscriber is always the
// authenticated actor, never a body key) and invalid states refused with update_failed and no change.
func TestWatchOnSpoofingAndInvalidStateWriteNothing(t *testing.T) {
	ts, tok, _ := newTestServer(t, false)
	client := ts.Client()
	adoptTwo(t, ts, tok)
	st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", tok, "human:matt", "", map[string]any{
		"project": "proj-a", "kind": "bug", "title": "Spoof", "watch_on": []string{"resolved"},
		"watcher": "human:mallory", "subscriber": "human:mallory", "watcher_rules": map[string]any{"human:mallory": map[string]any{"states": []string{"resolved"}}},
	})
	if st != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", st, raw)
	}
	m := decodeJSONMap(t, raw)
	tid := m["id"].(string)
	if rules := watchRulesFor(t, m); rules["human:mallory"] != nil || rules["human:matt"] == nil {
		t.Fatalf("spoofed watcher_rules leaked into state: %v", rules)
	}

	st, raw = doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+tid, tok, "human:matt", "", map[string]any{"watch_on": []string{"bogus"}})
	if st != http.StatusBadRequest || !strings.Contains(string(raw), "update_failed") {
		t.Fatalf("invalid state patch status=%d body=%s, want 400 update_failed", st, raw)
	}
	st, raw = doReq(t, client, http.MethodGet, ts.URL+"/v1/tickets/"+tid, tok, "human:matt", "", nil)
	if st != http.StatusOK {
		t.Fatalf("get status=%d", st)
	}
	if got := subscriberStates(t, decodeJSONMap(t, raw), "human:matt"); len(got) != 1 {
		t.Fatalf("invalid PATCH changed rules: %v", got)
	}
}

// TestCompositeWatchOnInvalidStateWritesNoComment covers the composite route: an invalid watch
// state is refused before the comment is written, so no comment and no update result persist.
func TestCompositeWatchOnInvalidStateWritesNoComment(t *testing.T) {
	ts, tok, _ := newTestServer(t, false)
	client := ts.Client()
	adoptTwo(t, ts, tok)
	st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", tok, "human:matt", "", map[string]any{
		"project": "proj-a", "kind": "bug", "title": "Composite",
	})
	if st != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", st, raw)
	}
	tid := decodeJSONMap(t, raw)["id"].(string)

	st, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/changes", tok, "human:matt", "", map[string]any{
		"comment": "should not persist", "watch_on": []string{"bogus"},
	})
	if st != http.StatusBadRequest || !strings.Contains(string(raw), "update_failed") {
		t.Fatalf("composite invalid state status=%d body=%s", st, raw)
	}
	st, raw = doReq(t, client, http.MethodGet, ts.URL+"/v1/tickets/"+tid, tok, "human:matt", "", nil)
	if st != http.StatusOK {
		t.Fatalf("get status=%d", st)
	}
	if strings.Contains(string(raw), "should not persist") {
		t.Fatalf("rejected composite persisted its comment: %s", raw)
	}
	if rules := watchRulesFor(t, decodeJSONMap(t, raw)); len(rules) != 0 {
		t.Fatalf("rejected composite changed rules: %v", rules)
	}

	st, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/changes", tok, "human:matt", "", map[string]any{
		"comment": "accepted", "watch_on": []string{"resolved"},
	})
	if st != http.StatusOK {
		t.Fatalf("composite valid status=%d body=%s", st, raw)
	}
	if got := subscriberStates(t, decodeJSONMap(t, raw), "human:matt"); len(got) != 1 {
		t.Fatalf("composite valid states=%v", got)
	}
}

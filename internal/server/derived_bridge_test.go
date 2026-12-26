package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// getDerivedTicket reads GET /v1/tickets/{id} as the admin token and actor and returns the body.
func getDerivedTicket(t *testing.T, ts *httptest.Server, actor, id string) (int, map[string]any, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/tickets/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+tokAdmin)
	req.Header.Set("X-Actor", actor)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET ticket: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(buf.Bytes(), &out)
	return resp.StatusCode, out, buf.Bytes()
}

// wantAggregate asserts the derived all_dependencies_fulfilled value on a ticket read.
func wantAggregate(t *testing.T, ts *httptest.Server, id string, want bool) {
	t.Helper()
	code, out, raw := getDerivedTicket(t, ts, "human:owner", id)
	if code != http.StatusOK {
		t.Fatalf("GET %s = %d (%s)", id, code, raw)
	}
	if out["all_dependencies_fulfilled"] != want {
		t.Fatalf("%s all_dependencies_fulfilled = %v, want %v: %s", id, out["all_dependencies_fulfilled"], want, raw)
	}
}

// TestAllDependenciesFulfilledClassifiesCanonicalSet covers empty, fulfilled, outstanding, and
// declined direct prerequisites on the ticket route.
func TestAllDependenciesFulfilledClassifiesCanonicalSet(t *testing.T) {
	ts, h := newRevisionE2EServerWith(t, Options{TrustActorHeader: true})
	empty, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "empty", Kind: "task", Actor: "test"})
	wantAggregate(t, ts, empty.ID, true)

	resolved, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "done", Kind: "task", Actor: "test"})
	resolvedStatus := "resolved"
	if _, err := h.UpdateTicket(resolved.ID, hub.UpdateTicketInput{Status: &resolvedStatus, Actor: "test"}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	fulfilledRoot, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "fulfilled root", Kind: "task", Actor: "test", DependsOn: []string{resolved.ID}})
	wantAggregate(t, ts, fulfilledRoot.ID, true)

	open, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "open", Kind: "task", Actor: "test"})
	outstandingRoot, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "outstanding root", Kind: "task", Actor: "test", DependsOn: []string{resolved.ID, open.ID}})
	wantAggregate(t, ts, outstandingRoot.ID, false)

	declined, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "declined", Kind: "task", Actor: "test"})
	wontfix := "wontfix"
	if _, err := h.UpdateTicket(declined.ID, hub.UpdateTicketInput{Status: &wontfix, Actor: "test"}); err != nil {
		t.Fatalf("decline: %v", err)
	}
	declinedRoot, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "gamma", Title: "declined root", Kind: "task", Actor: "test", DependsOn: []string{declined.ID}})
	wantAggregate(t, ts, declinedRoot.ID, false)
}

// TestAllDependenciesFulfilledHiddenPrerequisiteStaysAbsent checks that a prerequisite hidden from the
// caller forces false while its ID never appears in any ticket payload.
func TestAllDependenciesFulfilledHiddenPrerequisiteStaysAbsent(t *testing.T) {
	ts, _, h := newPolicyTestServer(t, false)
	hidden, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "hidden open prereq", Kind: "task", Actor: "test"})
	visible, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "visible root", Kind: "task", Actor: "test", DependsOn: []string{hidden.ID}})

	code, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+visible.ID+"/graph")
	if code != http.StatusOK {
		t.Fatalf("graph = %d (%s)", code, raw)
	}
	for _, n := range g.Nodes {
		if n.IsRoot && n.AllDependenciesFulfilled {
			t.Fatalf("hidden unfulfilled prerequisite reported fulfilled: %s", raw)
		}
	}
	if bytes.Contains(raw, []byte(hidden.ID)) || bytes.Contains(raw, []byte(hidden.DisplayID())) {
		t.Fatalf("hidden prerequisite disclosed by graph: %s", raw)
	}
	if strings.Contains(string(raw), "hidden open prereq") {
		t.Fatalf("hidden prerequisite title disclosed: %s", raw)
	}
}

// TestGraphAllDependenciesFulfilledMatchesTicketRoute checks that graph nodes carry the same aggregate
// as the ticket route for an all-fulfilled and a declined prerequisite set.
func TestGraphAllDependenciesFulfilledMatchesTicketRoute(t *testing.T) {
	ts, _, h := newPolicyTestServer(t, false)
	done, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "done", Kind: "task", Actor: "test"})
	resolved := "resolved"
	if _, err := h.UpdateTicket(done.ID, hub.UpdateTicketInput{Status: &resolved, Actor: "test"}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	ok, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "ok root", Kind: "task", Actor: "test", DependsOn: []string{done.ID}})
	declined, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "declined", Kind: "task", Actor: "test"})
	wontfix := "wontfix"
	if _, err := h.UpdateTicket(declined.ID, hub.UpdateTicketInput{Status: &wontfix, Actor: "test"}); err != nil {
		t.Fatalf("decline: %v", err)
	}
	bad, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "bad root", Kind: "task", Actor: "test", DependsOn: []string{declined.ID}})
	empty, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "no deps", Kind: "task", Actor: "test"})

	want := map[string]bool{ok.ID: true, bad.ID: false, empty.ID: true}
	for id, w := range want {
		_, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+id+"/graph")
		var got *model.GraphNode
		for i := range g.Nodes {
			if g.Nodes[i].ID == id {
				got = &g.Nodes[i]
			}
		}
		if got == nil || got.AllDependenciesFulfilled != w {
			t.Fatalf("graph node %s all_dependencies_fulfilled = %+v, want %v: %s", id, got, w, raw)
		}
		if !bytes.Contains(raw, []byte(`"all_dependencies_fulfilled":`)) {
			t.Fatalf("graph node missing aggregate field: %s", raw)
		}
	}
}

// TestActionResponseFlipsDependentAggregateAndEmitsEvents covers an action request as a prerequisite:
// it is outstanding until a completed response, the dependent flips to true, and the SSE stream carries
// ticket.response_recorded alongside ticket.status_changed and ticket.dependency_resolved.
func TestActionResponseFlipsDependentAggregateAndEmitsEvents(t *testing.T) {
	ts, _ := newRevisionE2EServerWith(t, Options{TrustActorHeader: true})
	id := fileGammaAction(t, ts)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets", tokAdmin, "human:owner", map[string]any{
		"project": "gamma", "kind": "task", "title": "waits on action", "depends_on": []string{id},
	})
	if code != http.StatusCreated {
		t.Fatalf("file dependent = %d %v", code, out)
	}
	dependent, _ := out["id"].(string)
	wantAggregate(t, ts, dependent, false)

	live, cancel := openResponseEventStream(t, ts, "since=0", "gamma")
	rev := readRevision(t, ts, "human:owner", id)
	code, out = doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/response-revision", tokAdmin, "human:owner", map[string]any{
		"body": "done", "outcome": "completed", "respondent": "human:owner", "revision": rev,
	})
	if code != http.StatusCreated {
		t.Fatalf("response = %d %v", code, out)
	}
	wantAggregate(t, ts, dependent, true)

	stream := drainResponseEventStream(live, cancel, "ticket.all_dependencies_resolved", 10*time.Second)
	for _, want := range []string{"ticket.response_recorded", "ticket.status_changed", "ticket.all_dependencies_resolved"} {
		if !strings.Contains(stream, want) {
			t.Fatalf("stream missing %s: %q", want, stream)
		}
	}
	// A pre-bridge consumer decodes only its known fields and dispatches only known event types.
	var legacyStatus string
	for _, line := range strings.Split(stream, "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		var legacy struct {
			Type     string `json:"type"`
			TicketID string `json:"ticket_id"`
			Status   string `json:"status"`
		}
		if err := json.Unmarshal([]byte(data), &legacy); err != nil {
			t.Fatalf("legacy SSE decode: %v: %s", err, data)
		}
		if legacy.Type == "ticket.status_changed" && legacy.TicketID == id {
			legacyStatus = legacy.Status
		}
	}
	if legacyStatus != "resolved" {
		t.Fatalf("legacy consumer saw status %q: %s", legacyStatus, stream)
	}
}

// TestSelfFiledDerivedOnRequestCreate checks self_filed is a deterministic boolean from the canonical
// requester: a project filing its own action request is self-filed, a human filing one is not.
func TestSelfFiledDerivedOnRequestCreate(t *testing.T) {
	ts, _ := newRevisionE2EServerWith(t, Options{TrustActorHeader: true})
	selfID := fileGammaAction(t, ts)
	_, selfOut, _ := getDerivedTicket(t, ts, "project:gamma/agent", selfID)
	if selfOut["self_filed"] != true {
		t.Fatalf("project-filed request self_filed = %v, want true", selfOut["self_filed"])
	}
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", tokAdmin, "human:owner", map[string]any{
		"project": "gamma", "kind": "question", "title": "human asks", "type": "action",
	})
	if code != http.StatusCreated {
		t.Fatalf("human request = %d %v", code, out)
	}
	if out["self_filed"] != false {
		t.Fatalf("human-filed request self_filed = %v, want false", out["self_filed"])
	}
}

// TestBridgeSkewOldClientsIgnoreAdditiveFields decodes an old-shaped ticket and a new-shaped payload with
// unknown fields. Old clients (typed as the pre-bridge model) must still decode both without error.
func TestBridgeSkewOldClientsIgnoreAdditiveFields(t *testing.T) {
	oldShaped := []byte(`{"id":"TILLR-1","project":"gamma","kind":"task","title":"old","status":"open"}`)
	var tk model.Ticket
	if err := json.Unmarshal(oldShaped, &tk); err != nil || tk.ID != "TILLR-1" {
		t.Fatalf("old-shaped ticket decode = %v %+v", err, tk)
	}
	newShaped := []byte(`{"id":"TILLR-1","project":"gamma","title":"new","self_filed":true,"all_dependencies_fulfilled":false,"future_field":{"x":1}}`)
	if err := json.Unmarshal(newShaped, &tk); err != nil || tk.Title != "new" {
		t.Fatalf("new-shaped ticket decode = %v %+v", err, tk)
	}
	var g model.TicketGraph
	if err := json.Unmarshal([]byte(`{"root_id":"TILLR-1","nodes":[{"id":"TILLR-1","all_dependencies_fulfilled":true,"unknown":1}]}`), &g); err != nil || len(g.Nodes) != 1 {
		t.Fatalf("graph with additive node fields decode = %v %+v", err, g)
	}
}

// TestUnknownRouteStays404WithoutFallbackWrite checks that a plain 404 on a dedicated route is the
// skew signal: the call answers 404 and writes nothing, with no retry against an ordinary route.
func TestUnknownRouteStays404WithoutFallbackWrite(t *testing.T) {
	ts, _ := newRevisionE2EServerWith(t, Options{TrustActorHeader: true})
	id := fileRevisionTicket(t, ts, "human:owner")
	_, before, _ := getDerivedTicket(t, ts, "human:owner", id)
	code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/response-v2", tokAdmin, "human:owner", map[string]any{
		"body": "x", "outcome": "completed", "respondent": "human:owner",
	})
	if code != http.StatusNotFound {
		t.Fatalf("unknown dedicated route = %d, want 404", code)
	}
	_, after, _ := getDerivedTicket(t, ts, "human:owner", id)
	if before["status"] != after["status"] {
		t.Fatalf("404 route wrote state: %v -> %v", before["status"], after["status"])
	}
}

// getAsToken reads path as the bearer token holder and returns the decoded body and raw bytes.
func getAsToken(t *testing.T, ts *httptest.Server, tok, path string) (int, map[string]any, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(buf.Bytes(), &out)
	return resp.StatusCode, out, buf.Bytes()
}

// graphNodeOf returns the raw JSON node for id from a graph response body.
func graphNodeOf(t *testing.T, raw []byte, id string) map[string]any {
	t.Helper()
	var g struct {
		Nodes []map[string]any `json:"nodes"`
	}
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatalf("graph decode: %v", err)
	}
	for _, n := range g.Nodes {
		if n["id"] == id {
			return n
		}
	}
	t.Fatalf("graph has no node %s: %s", id, raw)
	return nil
}

// TestGraphParityRankSelfFiledAndWithheldRequester checks that graph nodes carry the same human_rank,
// self_filed, and all_dependencies_fulfilled as the ticket route for one viewer, with a beta requester
// withheld from an alpha-scoped viewer and an outstanding prerequisite forcing the aggregate false.
func TestGraphParityRankSelfFiledAndWithheldRequester(t *testing.T) {
	ts, _, h := newPolicyTestServer(t, false)
	rank := int64(3)
	own, _, err := h.FileRequest(hub.FileRequestInput{Ticket: hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "own ask", Actor: "test", HumanRank: &rank}, Type: "action", Principal: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("file own request: %v", err)
	}
	other, _, err := h.FileRequest(hub.FileRequestInput{Ticket: hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "beta ask", Actor: "test"}, Type: "action", Principal: "project:beta/agent"})
	if err != nil {
		t.Fatalf("file beta request: %v", err)
	}
	dependent, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "waits on beta ask", Kind: "task", Actor: "test", DependsOn: []string{other.ID}})
	if err != nil {
		t.Fatalf("file dependent: %v", err)
	}
	cases := []struct {
		id       string
		selfFile bool
		ranked   bool
		aggr     bool
	}{{own.ID, true, true, true}, {other.ID, false, false, true}, {dependent.ID, false, false, false}}
	for _, c := range cases {
		_, tk, rawT := getAsToken(t, ts, "tok-alpha", "/v1/tickets/"+c.id)
		code, _, rawG := getAsToken(t, ts, "tok-alpha", "/v1/tickets/"+c.id+"/graph")
		if code != http.StatusOK {
			t.Fatalf("graph %s = %d (%s)", c.id, code, rawG)
		}
		n := graphNodeOf(t, rawG, c.id)
		for name, pair := range map[string][2]any{
			"self_filed":                 {tk["self_filed"], n["self_filed"]},
			"all_dependencies_fulfilled": {tk["all_dependencies_fulfilled"], n["all_dependencies_fulfilled"]},
		} {
			want := map[string]bool{"self_filed": c.selfFile, "all_dependencies_fulfilled": c.aggr}[name]
			if pair[0] != want || pair[1] != want {
				t.Fatalf("%s %s: ticket=%v graph=%v want %v\nticket=%s\ngraph=%s", c.id, name, pair[0], pair[1], want, rawT, rawG)
			}
		}
		if c.ranked {
			if tk["human_rank"] != float64(rank) || n["human_rank"] != float64(rank) {
				t.Fatalf("%s human_rank ticket=%v graph=%v, want %d", c.id, tk["human_rank"], n["human_rank"], rank)
			}
		} else if _, ok := n["human_rank"]; ok {
			t.Fatalf("%s unranked graph node carries human_rank: %s", c.id, rawG)
		}
	}
	// The beta requester is withheld from the alpha viewer on both routes, while self_filed stays false.
	for _, raw := range [][]byte{rawGraphFor(t, ts, other.ID), rawTicketFor(t, ts, other.ID)} {
		if bytes.Contains(raw, []byte("project:beta/agent")) {
			t.Fatalf("withheld requester disclosed: %s", raw)
		}
	}
}

func rawGraphFor(t *testing.T, ts *httptest.Server, id string) []byte {
	t.Helper()
	_, _, raw := getAsToken(t, ts, "tok-alpha", "/v1/tickets/"+id+"/graph")
	return raw
}

func rawTicketFor(t *testing.T, ts *httptest.Server, id string) []byte {
	t.Helper()
	_, _, raw := getAsToken(t, ts, "tok-alpha", "/v1/tickets/"+id)
	return raw
}

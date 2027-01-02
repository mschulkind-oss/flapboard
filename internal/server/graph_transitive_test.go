package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func nodeByID(g model.TicketGraph, id string) (model.GraphNode, bool) {
	for _, n := range g.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return model.GraphNode{}, false
}

func hasEdge(g model.TicketGraph, from, to string) bool {
	for _, e := range g.Edges {
		if e.From == from && e.To == to {
			return true
		}
	}
	return false
}

// TestTicketGraphTransitiveMultiHopDAG builds A -> B -> C, B -> D where A is resolved,
// B is an open approval request, and C/D depend on B. Querying ?transitive=true from
// both A and C must return the full connected component with accurate fulfillment and
// request metadata, while the default (non-transitive) query stays 1-hop.
func TestTicketGraphTransitiveMultiHopDAG(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	resolved := "resolved"

	a, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "alpha",
		Title:   "node A resolved",
		Kind:    "task",
		Actor:   "test",
	})
	if err != nil {
		t.Fatalf("CreateTicket A: %v", err)
	}
	if _, err := h.UpdateTicket(a.ID, hub.UpdateTicketInput{Status: &resolved, Actor: "test"}); err != nil {
		t.Fatalf("resolve A: %v", err)
	}

	b, _, err := h.FileRequest(hub.FileRequestInput{
		Ticket: hub.CreateTicketInput{
			Project:   "alpha",
			Title:     "node B approval",
			Kind:      "task",
			Actor:     "test",
			DependsOn: []string{a.ID},
		},
		Type:      model.RequestTypeApproval,
		Principal: "project:alpha",
	})
	if err != nil {
		t.Fatalf("FileRequest B: %v", err)
	}

	c, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project:   "alpha",
		Title:     "node C downstream",
		Kind:      "task",
		Actor:     "test",
		DependsOn: []string{b.ID},
	})
	if err != nil {
		t.Fatalf("CreateTicket C: %v", err)
	}

	d, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project:   "alpha",
		Title:     "node D downstream",
		Kind:      "task",
		Actor:     "test",
		DependsOn: []string{b.ID},
	})
	if err != nil {
		t.Fatalf("CreateTicket D: %v", err)
	}

	for _, tc := range []struct {
		name string
		root string
		q    string
	}{
		{"from A transitive=true", a.ID, "?transitive=true"},
		{"from C transitive=true", c.ID, "?transitive=true"},
		{"from C transitive=1", c.ID, "?transitive=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+tc.root+"/graph"+tc.q)
			if code != http.StatusOK {
				t.Fatalf("GET graph status = %d (%s)", code, raw)
			}
			if g.RootID != tc.root || g.Scope != "visible_only" {
				t.Fatalf("root/scope = %q/%q, want %q/visible_only", g.RootID, g.Scope, tc.root)
			}
			if !g.Complete {
				t.Fatalf("expected complete=true, got reasons=%v", g.IncompleteReasons)
			}
			if len(g.Nodes) != 4 {
				t.Fatalf("got %d nodes, want 4: %s", len(g.Nodes), raw)
			}
			if len(g.Edges) != 3 {
				t.Fatalf("got %d edges, want 3: %s", len(g.Edges), raw)
			}
			for _, edge := range [][2]string{{a.ID, b.ID}, {b.ID, c.ID}, {b.ID, d.ID}} {
				if !hasEdge(g, edge[0], edge[1]) {
					t.Fatalf("missing edge %s -> %s in %+v", edge[0], edge[1], g.Edges)
				}
			}

			nA, ok := nodeByID(g, a.ID)
			if !ok || nA.Fulfillment != model.FulfillmentFulfilled {
				t.Fatalf("node A = %+v (ok=%v), want fulfillment=fulfilled", nA, ok)
			}
			nB, ok := nodeByID(g, b.ID)
			if !ok || nB.Fulfillment != model.FulfillmentOutstanding {
				t.Fatalf("node B = %+v (ok=%v), want fulfillment=outstanding", nB, ok)
			}
			reqMap, _ := nB.Request.(map[string]any)
			if reqMap["type"] != model.RequestTypeApproval {
				t.Fatalf("node B request = %+v, want type=approval", nB.Request)
			}
			for _, id := range []string{c.ID, d.ID} {
				n, ok := nodeByID(g, id)
				if !ok || n.Fulfillment != model.FulfillmentOutstanding {
					t.Fatalf("node %s = %+v (ok=%v), want fulfillment=outstanding", id, n, ok)
				}
			}
			rootNode, ok := nodeByID(g, tc.root)
			if !ok || !rootNode.IsRoot {
				t.Fatalf("root node %s not marked is_root: %+v", tc.root, rootNode)
			}
			for _, n := range g.Nodes {
				if !n.UpstreamExpanded || !n.DownstreamExpanded {
					t.Fatalf("expected all transitive nodes expanded, got %+v", n)
				}
			}
		})
	}

	// Default behavior (without transitive=true) remains 1-hop.
	code, g1, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+a.ID+"/graph")
	if code != http.StatusOK {
		t.Fatalf("default graph status = %d (%s)", code, raw)
	}
	if len(g1.Nodes) != 2 || len(g1.Edges) != 1 {
		t.Fatalf("default 1-hop graph got nodes=%d edges=%d, want 2 and 1: %s", len(g1.Nodes), len(g1.Edges), raw)
	}
	if _, ok := nodeByID(g1, c.ID); ok {
		t.Fatalf("default 1-hop graph unexpectedly included %s", c.ID)
	}
	if _, ok := nodeByID(g1, d.ID); ok {
		t.Fatalf("default 1-hop graph unexpectedly included %s", d.ID)
	}
	if !hasEdge(g1, a.ID, b.ID) {
		t.Fatalf("default 1-hop graph missing edge %s -> %s: %+v", a.ID, b.ID, g1.Edges)
	}
}

// TestTicketGraphTransitiveScopeIsolation ensures a hidden ticket linked into a chain is never
// returned in nodes/edges, never leaked in the response body, and never bridged through.
func TestTicketGraphTransitiveScopeIsolation(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)

	a1, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "alpha",
		Title:   "alpha upstream",
		Kind:    "task",
		Actor:   "test",
	})
	if err != nil {
		t.Fatalf("CreateTicket a1: %v", err)
	}
	hidden, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project:   "beta",
		Title:     "hidden bridge",
		Kind:      "task",
		Actor:     "test",
		DependsOn: []string{a1.ID},
	})
	if err != nil {
		t.Fatalf("CreateTicket hidden: %v", err)
	}
	a2, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project:   "alpha",
		Title:     "alpha downstream",
		Kind:      "task",
		Actor:     "test",
		DependsOn: []string{hidden.ID},
	})
	if err != nil {
		t.Fatalf("CreateTicket a2: %v", err)
	}

	code, g, raw := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+a1.ID+"/graph?transitive=true")
	if code != http.StatusOK {
		t.Fatalf("transitive graph status = %d (%s)", code, raw)
	}
	if bytes.Contains(raw, []byte(hidden.ID)) || bytes.Contains(raw, []byte("beta")) {
		t.Fatalf("hidden ticket %s leaked in transitive response: %s", hidden.ID, raw)
	}
	if len(g.Nodes) != 1 || g.Nodes[0].ID != a1.ID {
		t.Fatalf("expected only %s in visible component, got %+v", a1.ID, g.Nodes)
	}
	if len(g.Edges) != 0 {
		t.Fatalf("expected 0 visible edges, got %+v", g.Edges)
	}

	// Querying from the downstream alpha node also must not expose the hidden bridge or upstream node.
	code, g2, raw2 := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+a2.ID+"/graph?transitive=true")
	if code != http.StatusOK {
		t.Fatalf("transitive graph from a2 status = %d (%s)", code, raw2)
	}
	if bytes.Contains(raw2, []byte(hidden.ID)) || bytes.Contains(raw2, []byte("beta")) {
		t.Fatalf("hidden ticket %s leaked in transitive response from a2: %s", hidden.ID, raw2)
	}
	if len(g2.Nodes) != 1 || g2.Nodes[0].ID != a2.ID {
		t.Fatalf("expected only %s in visible component from a2, got %+v", a2.ID, g2.Nodes)
	}
	if len(g2.Edges) != 0 {
		t.Fatalf("expected 0 visible edges from a2, got %+v", g2.Edges)
	}

	// Querying the hidden root itself with transitive=true must still return 404.
	codeHidden, _, _ := graphTestGet(t, ts, "tok-alpha", "/v1/tickets/"+hidden.ID+"/graph?transitive=true")
	if codeHidden != http.StatusNotFound {
		t.Fatalf("hidden root transitive status = %d, want 404", codeHidden)
	}
}

// TestTicketGraphTransitiveUIRouteNoBearer verifies the browser UI route serves the transitive
// DAG JSON without an API bearer token (guarded by requireUIWebAuth + web read gate).
func TestTicketGraphTransitiveUIRouteNoBearer(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	a, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "alpha",
		Title:   "ui route A",
		Kind:    "task",
		Actor:   "test",
	})
	if err != nil {
		t.Fatalf("CreateTicket a: %v", err)
	}
	b, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project:   "alpha",
		Title:     "ui route B",
		Kind:      "task",
		Actor:     "test",
		DependsOn: []string{a.ID},
	})
	if err != nil {
		t.Fatalf("CreateTicket b: %v", err)
	}

	// Issue a plain browser GET with no Authorization header (graphTestGet always sets Bearer).
	resp, err := ts.Client().Get(ts.URL + "/v1/ui/tickets/" + b.ID + "/graph?transitive=true")
	if err != nil {
		t.Fatalf("GET UI graph route: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	var g model.TicketGraph
	_ = json.Unmarshal(buf.Bytes(), &g)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("UI graph route without bearer status = %d (%s), want 200", resp.StatusCode, buf.String())
	}
	if len(g.Nodes) != 2 || len(g.Edges) != 1 || !hasEdge(g, a.ID, b.ID) {
		t.Fatalf("UI graph route returned nodes=%d edges=%d (%s), want 2 and 1", len(g.Nodes), len(g.Edges), buf.String())
	}
}

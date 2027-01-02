package server

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// Bounds for the visible-only upstream walk of a graph read (TG-D11).
const (
	graphMaxDepth          = 32
	graphMaxLimit          = 100
	graphMaxComponentNodes = 150
)

// graphMaxUpstreamNodes is the upstream node budget (500). Var so budget tests can shrink it and
// seed a few dozen tickets instead of hundreds, keeping the -race suite within its time budget.
var graphMaxUpstreamNodes = 500

// graphMaxScannedEdges bounds total upstream dependency rows scanned across an entire walk so
// high-fanout graphs cannot trigger unbounded SQLite or ticket loads. Var for deterministic tests.
var graphMaxScannedEdges = 5000

// errGraphNotFound signals a missing, unreadable, or hidden graph root. Callers answer with the
// uniform not-found response so hidden tickets never reveal their existence.
var errGraphNotFound = errors.New("graph ticket not found")

// declFromEdge rebuilds the stored declaration of a link, or nil when none was recorded.
func declFromEdge(e index.IndexedDependencyEdge) *model.DependencyDeclaration {
	if e.DeclaredAt == nil && e.DeclaredProject == nil && e.DeclaredPrincipal == nil && e.DeclaredActor == nil {
		return nil
	}
	d := &model.DependencyDeclaration{}
	if e.DeclaredProject != nil {
		d.Project = *e.DeclaredProject
	}
	if e.DeclaredPrincipal != nil {
		d.Principal = *e.DeclaredPrincipal
	}
	if e.DeclaredActor != nil {
		d.Actor = *e.DeclaredActor
	}
	if e.DeclaredAt != nil {
		d.DeclaredAt = *e.DeclaredAt
	}
	return d
}

// loadLinks loads every dependency edge touching ids along with the tickets at both ends.
// Tickets absent from the map are dangling references.
func loadLinks(gate *readGate, ids []string) ([]index.IndexedDependencyEdge, map[string]model.Ticket, error) {
	h := gate.srv.hub
	edges, err := h.DependencyEdgesForTickets(ids)
	if err != nil {
		return nil, nil, err
	}
	keys := slices.Clone(ids)
	for _, e := range edges {
		keys = append(keys, e.TicketID, e.DependsOnID)
	}
	tickets, err := h.TicketsByIDs(keys)
	if err != nil {
		return nil, nil, err
	}
	return edges, tickets, nil
}

// boolOr dereferences a derived flag, treating an unset flag as false (never fulfilled).
func boolOr(v *bool) bool { return v != nil && *v }

// linkSet is the visible neighborhood of one ticket. Self-loops are reported separately so they
// never inflate neighbor counts; dangling prerequisite keys are those with no indexed ticket.
type linkSet struct {
	up, down, dangling []string
	selfLoop           bool
}

// neighbourSets derives the visible upstream (prerequisite) and downstream (dependent) neighbors
// of id. Hidden tickets are skipped silently, never counted, and never reported.
func neighbourSets(gate *readGate, edges []index.IndexedDependencyEdge, tickets map[string]model.Ticket, id string) linkSet {
	var ls linkSet
	seenUp, seenDown := map[string]bool{}, map[string]bool{}
	for _, e := range edges {
		if e.TicketID == id && e.DependsOnID == id {
			ls.selfLoop = true
			continue
		}
		if e.TicketID == id && !seenUp[e.DependsOnID] {
			seenUp[e.DependsOnID] = true
			t, ok := tickets[e.DependsOnID]
			switch {
			case !ok:
				ls.dangling = append(ls.dangling, e.DependsOnID)
			case gate.allowsTicket(t):
				ls.up = append(ls.up, e.DependsOnID)
			}
		}
		if e.DependsOnID == id && !seenDown[e.TicketID] {
			seenDown[e.TicketID] = true
			if t, ok := tickets[e.TicketID]; ok && gate.allowsTicket(t) {
				ls.down = append(ls.down, e.TicketID)
			}
		}
	}
	sort.Strings(ls.up)
	sort.Strings(ls.down)
	sort.Strings(ls.dangling)
	return ls
}

// upstreamWalk performs the bounded, visible-only walk of prerequisites from the anchor (TG-D11).
// It is breadth-first, so each admitted node carries its shortest visible depth, and the node
// budget counts admissions: a node is admitted only while budget remains, so nothing beyond the
// budget reaches the declined list, the issues, or the counts.
type upstreamWalk struct {
	gate    *readGate
	depth   map[string]int      // admitted visible nodes -> shortest depth from the anchor
	adj     map[string][]string // expanded nodes -> admitted visible prerequisites
	tickets map[string]model.Ticket
	issues  []model.GraphIssue
	limited bool
}

func (w *upstreamWalk) addIssue(kind, from, to string) {
	w.issues = append(w.issues, model.GraphIssue{Kind: kind, From: from, To: to})
}

// run walks prerequisites level by level from root, then checks the admitted subgraph for cycles.
// Fulfilled prerequisites are admitted but never expanded, so problems behind them do not propagate.
// Only upstream prerequisite rows (ticket_id IN frontier) are queried, and total scanned rows are
// capped by graphMaxScannedEdges so high-fanout frontiers never scan unbounded rows or load
// unbounded endpoint tickets. Visibility is applied before node admission so hidden prerequisites
// never consume the visible node budget. Issues at the depth bound are still reported.
func (w *upstreamWalk) run(root model.Ticket) {
	w.depth = map[string]int{root.ID: 0}
	w.adj = map[string][]string{}
	w.tickets = map[string]model.Ticket{root.ID: root}
	frontier := []string{root.ID}
	scannedEdges := 0
	for d := 0; len(frontier) > 0; d++ {
		remaining := graphMaxScannedEdges - scannedEdges
		if remaining <= 0 {
			w.limited = true
			break
		}
		edges, truncated, err := w.gate.srv.hub.DependencyEdgesUpstream(frontier, remaining)
		if err != nil {
			w.limited = true
			break
		}
		scannedEdges += len(edges)
		if truncated {
			w.limited = true
		}
		var keys []string
		byDependent := map[string][]index.IndexedDependencyEdge{}
		for _, e := range edges {
			byDependent[e.TicketID] = append(byDependent[e.TicketID], e)
			keys = append(keys, e.DependsOnID)
		}
		tickets, err := w.gate.srv.hub.TicketsByIDs(keys)
		if err != nil {
			w.limited = true
			break
		}
		for k, t := range tickets {
			w.tickets[k] = t
		}
		var next []string
		for _, id := range frontier {
			ls := neighbourSets(w.gate, byDependent[id], tickets, id)
			if ls.selfLoop {
				w.addIssue("cycle", id, id)
			}
			for _, k := range ls.dangling {
				if _, prefix, _, perr := model.ParseTicketID(k); perr == nil && w.gate.prefixReadable(prefix) {
					w.addIssue("dangling_reference", k, id)
				}
			}
			if d >= graphMaxDepth {
				if len(ls.up) > 0 {
					w.limited = true
				}
				continue
			}
			for _, n := range ls.up {
				if _, seen := w.depth[n]; seen {
					w.adj[id] = append(w.adj[id], n)
					continue
				}
				if len(w.depth) >= graphMaxUpstreamNodes {
					w.limited = true
					continue
				}
				w.depth[n] = d + 1
				w.adj[id] = append(w.adj[id], n)
				if model.DependencyFulfillment(tickets[n]) != model.FulfillmentFulfilled {
					next = append(next, n)
				}
			}
		}
		frontier = next
	}
	w.detectCycles(root.ID, map[string]int{})
}

// detectCycles reports back edges of the admitted subgraph with a DFS that tracks the active stack.
// state: 0 unvisited, 1 on the active stack, 2 finished.
func (w *upstreamWalk) detectCycles(id string, state map[string]int) {
	state[id] = 1
	for _, n := range w.adj[id] {
		switch state[n] {
		case 0:
			w.detectCycles(n, state)
		case 1:
			w.addIssue("cycle", n, id)
		}
	}
	state[id] = 2
}

// buildTicketGraph builds the policy-filtered graph read for rawID (TG-D11). Direct neighbors are
// paginated by canonical ID; the upstream walk always runs from the anchor.
func buildTicketGraph(gate *readGate, rawID, direction string, limit int, cursor string) (model.TicketGraph, error) {
	if gate == nil || gate.srv == nil || gate.srv.hub == nil || !gate.ticketIDReadable(rawID) {
		return model.TicketGraph{}, errGraphNotFound
	}
	root, _, err := gate.srv.hub.GetTicket(rawID, "")
	if err != nil {
		return model.TicketGraph{}, errGraphNotFound
	}
	wantUp := direction == "both" || direction == "upstream"
	wantDown := direction == "both" || direction == "downstream"

	// Candidate direct neighbors in the requested direction(s), in canonical ID order.
	rootEdges, rootTickets, err := loadLinks(gate, []string{root.ID})
	if err != nil {
		return model.TicketGraph{}, err
	}
	rootLS := neighbourSets(gate, rootEdges, rootTickets, root.ID)
	var cands []string
	if wantUp {
		cands = append(cands, rootLS.up...)
	}
	if wantDown {
		cands = append(cands, rootLS.down...)
	}
	slices.Sort(cands)
	cands = slices.Compact(cands)
	// Neighbors at or before the cursor were served by earlier pages, so this page is never the whole set.
	omittedBefore := false
	if cursor != "" {
		for _, id := range cands {
			if id <= cursor {
				omittedBefore = true
				break
			}
		}
		cands = slices.DeleteFunc(cands, func(id string) bool { return id <= cursor })
	}
	hasMore := len(cands) > limit
	page := cands
	if hasMore {
		page = cands[:limit]
	}

	// Load the anchor and its page together so counts and edges come from one consistent read.
	nodeIDs := append([]string{root.ID}, page...)
	pEdges, pTickets, err := loadLinks(gate, nodeIDs)
	if err != nil {
		return model.TicketGraph{}, err
	}
	pTickets[root.ID] = root
	nodeSet := map[string]bool{}
	for _, id := range nodeIDs {
		nodeSet[id] = true
	}

	unexpanded := false
	nodes := make([]model.GraphNode, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		// Derive before redaction: self_filed and the aggregate come from canonical state, and the
		// aggregate reads the complete direct-prerequisite set, not the visible neighbor subset.
		t := gate.deriveTicket(pTickets[id])
		req := gate.redactRequest(t)
		ls := neighbourSets(gate, pEdges, pTickets, id)
		isRoot := id == root.ID
		upC, downC := len(ls.up), len(ls.down)
		upExp := upC == 0 || (isRoot && wantUp)
		downExp := downC == 0 || (isRoot && wantDown)
		if (wantUp && !upExp) || (wantDown && !downExp) {
			unexpanded = true
		}
		n := model.GraphNode{
			ID:                 t.ID,
			DisplayID:          t.DisplayID(),
			Project:            t.Project,
			Title:              t.Title,
			Kind:               t.Kind,
			Status:             t.Status,
			DuplicateOf:        t.DuplicateOf,
			Fulfillment:        model.DependencyFulfillment(t),
			UpstreamCount:      upC,
			DownstreamCount:    downC,
			UpstreamExpanded:   upExp,
			DownstreamExpanded: downExp,
			IsRoot:             isRoot,
			HumanRank:          model.TicketHumanRank(t),
			SelfFiled:          boolOr(t.SelfFiledView),
			// Judged over the complete canonical prerequisite set, before the visible neighbor subset applies.
			AllDependenciesFulfilled: boolOr(t.AllDependenciesFulfilledView),
		}
		if req.Request != nil {
			n.Request = req.Request
		}
		nodes = append(nodes, n)
	}

	// Visible links between returned nodes. A legacy anchor self-loop appears on the first page only.
	var edges []model.GraphEdge
	for _, e := range pEdges {
		if !nodeSet[e.TicketID] || !nodeSet[e.DependsOnID] {
			continue
		}
		if e.TicketID == e.DependsOnID && (e.TicketID != root.ID || cursor != "") {
			continue
		}
		edges = append(edges, model.GraphEdge{
			From:        e.DependsOnID,
			To:          e.TicketID,
			Attribution: gate.redactGraphAttribution(declFromEdge(e)),
		})
	}
	slices.SortFunc(edges, func(a, b model.GraphEdge) int {
		if c := strings.Compare(a.From, b.From); c != 0 {
			return c
		}
		return strings.Compare(a.To, b.To)
	})

	// Bounded visible-only upstream walk from the anchor.
	walk := &upstreamWalk{gate: gate}
	walk.run(root)

	// Declined prerequisites among admitted visible nodes, nearest first.
	declined := []model.GraphDeclinedPrerequisite{}
	for id, d := range walk.depth {
		if id != root.ID && model.DependencyFulfillment(walk.tickets[id]) == model.FulfillmentDeclined {
			declined = append(declined, model.GraphDeclinedPrerequisite{ID: id, Depth: d})
		}
	}
	sort.Slice(declined, func(i, j int) bool {
		if declined[i].Depth != declined[j].Depth {
			return declined[i].Depth < declined[j].Depth
		}
		return declined[i].ID < declined[j].ID
	})

	issues := []model.GraphIssue{}
	seenIssue := map[model.GraphIssue]bool{}
	for _, is := range walk.issues {
		if !seenIssue[is] {
			seenIssue[is] = true
			issues = append(issues, is)
		}
	}
	slices.SortFunc(issues, func(a, b model.GraphIssue) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := strings.Compare(a.From, b.From); c != 0 {
			return c
		}
		return strings.Compare(a.To, b.To)
	})

	reasons := []string{}
	if hasMore || omittedBefore {
		reasons = append(reasons, "paginated")
	}
	if unexpanded {
		reasons = append(reasons, "collapsed_neighbors")
	}
	if walk.limited {
		reasons = append(reasons, "traversal_limit")
	}
	for _, is := range issues {
		reasons = append(reasons, is.Kind)
	}
	slices.Sort(reasons)
	reasons = slices.Compact(reasons)

	next := ""
	if hasMore {
		next = page[len(page)-1]
	}
	upstreamComplete := !walk.limited
	return model.TicketGraph{
		RootID:                root.ID,
		Scope:                 "visible_only",
		Complete:              !hasMore && !omittedBefore && !unexpanded && upstreamComplete && len(issues) == 0,
		IncompleteReasons:     reasons,
		UpstreamScanComplete:  upstreamComplete,
		Nodes:                 nodes,
		Edges:                 edges,
		DeclinedPrerequisites: declined,
		Issues:                issues,
		Pagination: model.GraphPagination{
			Direction:  direction,
			Limit:      limit,
			HasMore:    hasMore,
			NextCursor: next,
		},
	}, nil
}

// buildTransitiveTicketGraph builds the policy-filtered connected component graph containing rawID
// across both upstream and downstream links, bounded to maxNodes visible tickets.
func buildTransitiveTicketGraph(gate *readGate, rawID string, maxNodes int) (model.TicketGraph, error) {
	if gate == nil || gate.srv == nil || gate.srv.hub == nil || !gate.ticketIDReadable(rawID) {
		return model.TicketGraph{}, errGraphNotFound
	}
	root, _, err := gate.srv.hub.GetTicket(rawID, "")
	if err != nil {
		return model.TicketGraph{}, errGraphNotFound
	}
	if maxNodes < 1 {
		maxNodes = graphMaxComponentNodes
	}

	visited := map[string]bool{root.ID: true}
	order := []string{root.ID}
	queue := []string{root.ID}
	limited := false

	for len(queue) > 0 {
		// Expand in batches so BFS stays fast on multi-hop components.
		batch := queue
		queue = nil
		bEdges, bTickets, err := loadLinks(gate, batch)
		if err != nil {
			return model.TicketGraph{}, err
		}
		for _, id := range batch {
			ls := neighbourSets(gate, bEdges, bTickets, id)
			for _, next := range append(slices.Clone(ls.up), ls.down...) {
				if visited[next] {
					continue
				}
				if len(visited) >= maxNodes {
					limited = true
					continue
				}
				visited[next] = true
				order = append(order, next)
				queue = append(queue, next)
			}
		}
	}

	pEdges, pTickets, err := loadLinks(gate, order)
	if err != nil {
		return model.TicketGraph{}, err
	}
	pTickets[root.ID] = root

	slices.Sort(order)
	nodes := make([]model.GraphNode, 0, len(order))
	for _, id := range order {
		rawTicket, ok := pTickets[id]
		if !ok {
			continue
		}
		t := gate.deriveTicket(rawTicket)
		req := gate.redactRequest(t)
		ls := neighbourSets(gate, pEdges, pTickets, id)
		isRoot := id == root.ID
		n := model.GraphNode{
			ID:                       t.ID,
			DisplayID:                t.DisplayID(),
			Project:                  t.Project,
			Title:                    t.Title,
			Kind:                     t.Kind,
			Status:                   t.Status,
			DuplicateOf:              t.DuplicateOf,
			Fulfillment:              model.DependencyFulfillment(t),
			UpstreamCount:            len(ls.up),
			DownstreamCount:          len(ls.down),
			UpstreamExpanded:         true,
			DownstreamExpanded:       true,
			IsRoot:                   isRoot,
			HumanRank:                model.TicketHumanRank(t),
			SelfFiled:                boolOr(t.SelfFiledView),
			AllDependenciesFulfilled: boolOr(t.AllDependenciesFulfilledView),
		}
		if req.Request != nil {
			n.Request = req.Request
		}
		nodes = append(nodes, n)
	}

	var edges []model.GraphEdge
	seenEdge := map[[2]string]bool{}
	for _, e := range pEdges {
		if !visited[e.TicketID] || !visited[e.DependsOnID] {
			continue
		}
		key := [2]string{e.DependsOnID, e.TicketID}
		if seenEdge[key] {
			continue
		}
		seenEdge[key] = true
		edges = append(edges, model.GraphEdge{
			From:        e.DependsOnID,
			To:          e.TicketID,
			Attribution: gate.redactGraphAttribution(declFromEdge(e)),
		})
	}
	slices.SortFunc(edges, func(a, b model.GraphEdge) int {
		if c := strings.Compare(a.From, b.From); c != 0 {
			return c
		}
		return strings.Compare(a.To, b.To)
	})

	walk := &upstreamWalk{gate: gate}
	walk.run(root)

	declined := []model.GraphDeclinedPrerequisite{}
	for id, d := range walk.depth {
		if id != root.ID && model.DependencyFulfillment(walk.tickets[id]) == model.FulfillmentDeclined {
			declined = append(declined, model.GraphDeclinedPrerequisite{ID: id, Depth: d})
		}
	}
	sort.Slice(declined, func(i, j int) bool {
		if declined[i].Depth != declined[j].Depth {
			return declined[i].Depth < declined[j].Depth
		}
		return declined[i].ID < declined[j].ID
	})

	issues := []model.GraphIssue{}
	seenIssue := map[model.GraphIssue]bool{}
	for _, is := range walk.issues {
		if !seenIssue[is] {
			seenIssue[is] = true
			issues = append(issues, is)
		}
	}
	slices.SortFunc(issues, func(a, b model.GraphIssue) int {
		if c := strings.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := strings.Compare(a.From, b.From); c != 0 {
			return c
		}
		return strings.Compare(a.To, b.To)
	})

	reasons := []string{}
	if limited || walk.limited {
		reasons = append(reasons, "traversal_limit")
	}
	for _, is := range issues {
		reasons = append(reasons, is.Kind)
	}
	slices.Sort(reasons)
	reasons = slices.Compact(reasons)

	upstreamComplete := !walk.limited
	return model.TicketGraph{
		RootID:                root.ID,
		Scope:                 "visible_only",
		Complete:              !limited && upstreamComplete && len(issues) == 0,
		IncompleteReasons:     reasons,
		UpstreamScanComplete:  upstreamComplete,
		Nodes:                 nodes,
		Edges:                 edges,
		DeclinedPrerequisites: declined,
		Issues:                issues,
		Pagination: model.GraphPagination{
			Direction:  "both",
			Limit:      maxNodes,
			HasMore:    limited,
			NextCursor: "",
		},
	}, nil
}

// handleGetTicketGraph serves GET /v1/tickets/{id}/graph (TG-D11).
func (s *Server) handleGetTicketGraph(w http.ResponseWriter, r *http.Request) {
	s.serveTicketGraph(w, r, s.newReadGateForRequest(r))
}

// handleUITicketGraph serves GET /v1/ui/tickets/{id}/graph for the browser SPA using the web read gate.
func (s *Server) handleUITicketGraph(w http.ResponseWriter, r *http.Request) {
	s.serveTicketGraph(w, r, s.newWebReadGateForRequest(r))
}

func (s *Server) serveTicketGraph(w http.ResponseWriter, r *http.Request, gate *readGate) {
	id := r.PathValue("id")
	q := r.URL.Query()
	if q.Get("transitive") == "true" || q.Get("transitive") == "1" {
		g, err := buildTransitiveTicketGraph(gate, id, graphMaxComponentNodes)
		if errors.Is(err, errGraphNotFound) {
			writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ticket %q not found", id))
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "graph_failed", err.Error())
			return
		}
		writeJSON(w, http.StatusOK, g)
		return
	}
	direction := q.Get("direction")
	if direction == "" {
		direction = "both"
	}
	if direction != "both" && direction != "upstream" && direction != "downstream" {
		writeError(w, http.StatusBadRequest, "invalid_direction", "direction must be both, upstream, or downstream")
		return
	}
	limit := graphMaxLimit
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > graphMaxLimit {
			writeError(w, http.StatusBadRequest, "invalid_limit", "limit must be an integer from 1 to 100")
			return
		}
		limit = n
	}
	cursor := q.Get("cursor")
	if cursor != "" {
		canon, _, _, err := model.ParseTicketID(cursor)
		if err != nil || canon != cursor {
			writeError(w, http.StatusBadRequest, "invalid_cursor", "cursor must be a canonical ticket ID")
			return
		}
	}
	g, err := buildTicketGraph(gate, id, direction, limit, cursor)
	if errors.Is(err, errGraphNotFound) {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("ticket %q not found", id))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "graph_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, g)
}

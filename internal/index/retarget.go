package index

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// nonNilDeclarations returns a non-nil slice so the stored JSON is always an array.
func nonNilDeclarations(d []model.DependencyDeclaration) []model.DependencyDeclaration {
	if d == nil {
		return []model.DependencyDeclaration{}
	}
	return d
}

// normalizeRefKey mirrors the TG-D9 key: the canonical ID when the trimmed reference parses, else the trimmed string.
func normalizeRefKey(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if canonical, _, _, err := model.ParseTicketID(trimmed); err == nil {
		return canonical
	}
	return trimmed
}

// loadDependencyResolverTx builds the TG-D9 resolver from every ticket's stored aliases. The
// ticket_aliases table keeps only one holder per alias, so it cannot answer ambiguity.
func loadDependencyResolverTx(tx *sql.Tx) (*model.DependencyResolver, error) {
	rows, err := tx.Query(`SELECT id, aliases_json FROM tickets`)
	if err != nil {
		return nil, err
	}
	var nodes []model.DependencyTicketNode
	for rows.Next() {
		var id, aliasesJSON string
		if err := rows.Scan(&id, &aliasesJSON); err != nil {
			_ = rows.Close()
			return nil, err
		}
		var aliases []string
		if aliasesJSON != "" && aliasesJSON != "null" {
			_ = json.Unmarshal([]byte(aliasesJSON), &aliases)
		}
		nodes = append(nodes, model.DependencyTicketNode{ID: id, Aliases: aliases})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	return model.NewDependencyResolver(nodes), nil
}

// replaceTicketDependenciesTx replaces a dependent's rows as one set, computed by the shared
// model.ComputeDependencyLinks. Declarations are never copied from existing rows.
func replaceTicketDependenciesTx(tx *sql.Tx, ticketID string, dependsOn []string, decls []model.DependencyDeclaration, resolver *model.DependencyResolver) error {
	if _, err := tx.Exec(`DELETE FROM ticket_dependencies WHERE ticket_id = ?`, ticketID); err != nil {
		return err
	}
	for _, link := range model.ComputeDependencyLinks(dependsOn, decls, resolver) {
		var project, principal, actor, declaredAt any
		if d := link.Declaration; d != nil {
			project, principal, actor = d.Project, d.Principal, d.Actor
			declaredAt = d.DeclaredAt.UTC().Format(time.RFC3339Nano)
		}
		if _, err := tx.Exec(`INSERT INTO ticket_dependencies (ticket_id, depends_on_id, declared_project, declared_principal, declared_actor, declared_at) VALUES (?, ?, ?, ?, ?, ?)`,
			ticketID, link.DependsOnID, project, principal, actor, declaredAt); err != nil {
			return err
		}
	}
	return nil
}

// recomputeStoredDependenciesTx recomputes one dependent from the raw depends_on and declarations stored in tickets.
func recomputeStoredDependenciesTx(tx *sql.Tx, ticketID string, resolver *model.DependencyResolver) error {
	var dependsOnJSON, declsJSON string
	if err := tx.QueryRow(`SELECT depends_on_json, dependency_declarations_json FROM tickets WHERE id = ?`, ticketID).Scan(&dependsOnJSON, &declsJSON); err != nil {
		return err
	}
	var dependsOn []string
	if dependsOnJSON != "" && dependsOnJSON != "null" {
		_ = json.Unmarshal([]byte(dependsOnJSON), &dependsOn)
	}
	var decls []model.DependencyDeclaration
	if declsJSON != "" && declsJSON != "null" {
		_ = json.Unmarshal([]byte(declsJSON), &decls)
	}
	return replaceTicketDependenciesTx(tx, ticketID, dependsOn, decls, resolver)
}

// recomputeAllDependenciesTx is Rebuild's second pass: after every ticket and alias is loaded,
// each bundle's dependent rows are computed against one resolver.
func recomputeAllDependenciesTx(tx *sql.Tx, bundles []store.TicketBundle) error {
	resolver, err := loadDependencyResolverTx(tx)
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(bundles))
	for _, b := range bundles {
		id := b.Ticket.ID
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := recomputeStoredDependenciesTx(tx, id, resolver); err != nil {
			return err
		}
	}
	return nil
}

// affectedDependentsTx lists dependents whose links can change when any of names starts or stops
// meaning something: rows already pointing at a name, and raw references that normalize to one.
// Excluded IDs (the ticket being written) are dropped from the result.
func affectedDependentsTx(tx *sql.Tx, names []string, exclude ...string) ([]string, error) {
	keys := map[string]bool{}
	for _, n := range names {
		keys[normalizeRefKey(n)] = true
	}
	set := map[string]bool{}
	rows, err := tx.Query(`SELECT ticket_id, depends_on_id FROM ticket_dependencies`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, target string
		if err := rows.Scan(&id, &target); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if keys[target] {
			set[id] = true
		}
	}
	_ = rows.Close()

	rows, err = tx.Query(`SELECT id, depends_on_json FROM tickets`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, dependsOnJSON string
		if err := rows.Scan(&id, &dependsOnJSON); err != nil {
			_ = rows.Close()
			return nil, err
		}
		var dependsOn []string
		if dependsOnJSON != "" && dependsOnJSON != "null" {
			_ = json.Unmarshal([]byte(dependsOnJSON), &dependsOn)
		}
		for _, raw := range dependsOn {
			if keys[normalizeRefKey(raw)] {
				set[id] = true
				break
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	for _, x := range exclude {
		delete(set, x)
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

// DependencyLinkRef is one stored ticket_dependencies row.
type DependencyLinkRef struct {
	TicketID    string
	DependsOnID string
}

// DependencyGraphInspection reports damaged dependency rows. Rows are never removed by inspection.
type DependencyGraphInspection struct {
	// Dangling rows name a reference with no holder.
	Dangling []DependencyLinkRef
	// Ambiguous rows name an alias held by two or more tickets.
	Ambiguous []DependencyLinkRef
	// Stale rows name a reference that now resolves to a different ticket than the stored target.
	Stale []DependencyLinkRef
	// Cyclic rows lie on a cycle, including one-edge self-loops.
	Cyclic []DependencyLinkRef
}

// InspectDependencyGraph classifies stored dependency rows so damaged legacy data stays visible.
func (idx *Index) InspectDependencyGraph() (DependencyGraphInspection, error) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	var out DependencyGraphInspection
	nodes, err := idx.dependencyNodes()
	if err != nil {
		return out, err
	}
	resolver := model.NewDependencyResolver(nodes)
	canonical := make(map[string]bool, len(nodes))
	for _, n := range nodes {
		canonical[n.ID] = true
	}

	rows, err := idx.db.Query(`SELECT ticket_id, depends_on_id FROM ticket_dependencies ORDER BY ticket_id, depends_on_id`)
	if err != nil {
		return out, err
	}
	var all []DependencyLinkRef
	for rows.Next() {
		var l DependencyLinkRef
		if err := rows.Scan(&l.TicketID, &l.DependsOnID); err != nil {
			_ = rows.Close()
			return out, err
		}
		all = append(all, l)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return out, err
	}
	_ = rows.Close()

	adj := map[string][]string{}
	for _, l := range all {
		if canonical[l.DependsOnID] {
			adj[l.TicketID] = append(adj[l.TicketID], l.DependsOnID)
			continue
		}
		_, status, _ := resolver.Resolve(l.DependsOnID)
		switch status {
		case model.ResolutionAmbiguous:
			out.Ambiguous = append(out.Ambiguous, l)
		case model.ResolutionResolved:
			out.Stale = append(out.Stale, l)
		default:
			out.Dangling = append(out.Dangling, l)
		}
	}
	for _, l := range all {
		if !canonical[l.DependsOnID] {
			continue
		}
		if l.TicketID == l.DependsOnID || reaches(adj, l.DependsOnID, l.TicketID) {
			out.Cyclic = append(out.Cyclic, l)
		}
	}
	return out, nil
}

// dependencyNodes loads canonical IDs and aliases for resolver-based inspection.
func (idx *Index) dependencyNodes() ([]model.DependencyTicketNode, error) {
	rows, err := idx.db.Query(`SELECT id, aliases_json FROM tickets`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var nodes []model.DependencyTicketNode
	for rows.Next() {
		var id, aliasesJSON string
		if err := rows.Scan(&id, &aliasesJSON); err != nil {
			return nil, fmt.Errorf("scan dependency node: %w", err)
		}
		var aliases []string
		if aliasesJSON != "" && aliasesJSON != "null" {
			_ = json.Unmarshal([]byte(aliasesJSON), &aliases)
		}
		nodes = append(nodes, model.DependencyTicketNode{ID: id, Aliases: aliases})
	}
	return nodes, rows.Err()
}

// reaches reports whether to is reachable from from along dependency edges.
func reaches(adj map[string][]string, from, to string) bool {
	seen := map[string]bool{from: true}
	stack := []string{from}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n == to {
			return true
		}
		for _, next := range adj[n] {
			if !seen[next] {
				seen[next] = true
				stack = append(stack, next)
			}
		}
	}
	return false
}

// storedAliasesTx returns the aliases a ticket row currently holds, or nil when the row is absent.
func storedAliasesTx(tx *sql.Tx, ticketID string) ([]string, error) {
	var aliasesJSON string
	err := tx.QueryRow(`SELECT aliases_json FROM tickets WHERE id = ?`, ticketID).Scan(&aliasesJSON)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var aliases []string
	if aliasesJSON != "" && aliasesJSON != "null" {
		_ = json.Unmarshal([]byte(aliasesJSON), &aliases)
	}
	return aliases, nil
}

package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// DependencyGraph is a locked snapshot of live tickets for TG-D9 resolution and cycle checks.
type DependencyGraph struct {
	resolver *model.DependencyResolver
	adj      map[string][]string
}

// Resolve applies TG-D9 to a raw reference against the snapshot.
func (g *DependencyGraph) Resolve(raw string) (string, model.DependencyResolution, string) {
	if g == nil {
		return model.NewDependencyResolver(nil).Resolve(raw)
	}
	return g.resolver.Resolve(raw)
}

// HasPath reports whether wantID is reachable from fromID over resolved depends_on links
// (true when they are equal). A visited set makes legacy cycles and diamonds terminate.
func (g *DependencyGraph) HasPath(fromID, wantID string) bool {
	if fromID == wantID {
		return true
	}
	if g == nil {
		return false
	}
	visited := map[string]bool{fromID: true}
	queue := []string{fromID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, next := range g.adj[cur] {
			if next == wantID {
				return true
			}
			if !visited[next] {
				visited[next] = true
				queue = append(queue, next)
			}
		}
	}
	return false
}

// reservedSeqsLocked returns sequence numbers (for wantPrefix) held as moved-from aliases or named
// in depends_on by readable ticket.md files. Unreadable ticket.md files are skipped.
func (s *MarkdownStore) reservedSeqsLocked(wantPrefix string) (map[int]bool, error) {
	reserved := map[int]bool{}
	projEntries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return reserved, nil
		}
		return nil, fmt.Errorf("read store root: %w", err)
	}
	mark := func(entries []string) {
		for _, e := range entries {
			_, prefix, num, err := model.ParseTicketID(strings.TrimSpace(e))
			if err == nil && prefix == wantPrefix {
				reserved[num] = true
			}
		}
	}
	for _, pe := range projEntries {
		if !pe.IsDir() || strings.HasPrefix(pe.Name(), ".") {
			continue
		}
		projDir := filepath.Join(s.root, pe.Name())
		tEntries, err := os.ReadDir(projDir)
		if err != nil {
			return nil, fmt.Errorf("read project dir %s: %w", pe.Name(), err)
		}
		for _, te := range tEntries {
			if !te.IsDir() || strings.HasPrefix(te.Name(), ".") {
				continue
			}
			ticketPath := filepath.Join(projDir, te.Name(), "ticket.md")
			if _, err := os.Stat(ticketPath); err != nil {
				continue
			}
			tk, err := readTicketMarkdown(ticketPath)
			if err != nil {
				continue
			}
			mark(tk.Aliases)
			mark(tk.DependsOn)
		}
	}
	return reserved, nil
}

// loadDependencyGraphLocked requires s.mu. It mirrors LoadAll's live-ticket membership and fails
// closed when any statted ticket.md cannot be decoded.
func (s *MarkdownStore) loadDependencyGraphLocked() (*DependencyGraph, error) {
	projEntries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return buildDependencyGraph(nil), nil
		}
		return nil, fmt.Errorf("read store root: %w", err)
	}
	var tickets []model.Ticket
	for _, pe := range projEntries {
		if !pe.IsDir() || strings.HasPrefix(pe.Name(), ".") {
			continue
		}
		projDir := filepath.Join(s.root, pe.Name())
		tEntries, err := os.ReadDir(projDir)
		if err != nil {
			return nil, fmt.Errorf("read project dir %s: %w", pe.Name(), err)
		}
		for _, te := range tEntries {
			if !te.IsDir() || strings.HasPrefix(te.Name(), ".") {
				continue
			}
			ticketPath := filepath.Join(projDir, te.Name(), "ticket.md")
			if _, err := os.Stat(ticketPath); err != nil {
				continue
			}
			tk, err := readTicketMarkdown(ticketPath)
			if err != nil {
				return nil, fmt.Errorf("read ticket %s: %w", ticketPath, err)
			}
			tickets = append(tickets, tk)
		}
	}
	return buildDependencyGraph(tickets), nil
}

func buildDependencyGraph(tickets []model.Ticket) *DependencyGraph {
	nodes := make([]model.DependencyTicketNode, 0, len(tickets))
	for _, tk := range tickets {
		nodes = append(nodes, model.DependencyTicketNode{ID: tk.ID, Aliases: tk.Aliases})
	}
	resolver := model.NewDependencyResolver(nodes)
	g := &DependencyGraph{resolver: resolver, adj: map[string][]string{}}
	for _, tk := range tickets {
		from := tk.ID
		if canonical, _, _, err := model.ParseTicketID(tk.ID); err == nil {
			from = canonical
		}
		for _, link := range model.ComputeDependencyLinks(tk.DependsOn, tk.DependencyDeclarations, resolver) {
			if link.Resolution == model.ResolutionResolved {
				g.adj[from] = append(g.adj[from], link.DependsOnID)
			}
		}
	}
	return g
}

// ResolveDependencyRef resolves a raw reference under s.mu using the locked TG-D9 graph.
func (s *MarkdownStore) ResolveDependencyRef(raw string) (string, model.DependencyResolution, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.loadDependencyGraphLocked()
	if err != nil {
		return "", model.ResolutionDangling, "", err
	}
	targetID, status, key := g.Resolve(raw)
	return targetID, status, key, nil
}

// UpdateTicketChecked runs mutate with the locked dependency graph before writing; a refusal writes nothing.
func (s *MarkdownStore) UpdateTicketChecked(id string, mutate func(g *DependencyGraph, t *model.Ticket) error) (model.Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.loadDependencyGraphLocked()
	if err != nil {
		return model.Ticket{}, err
	}
	return s.updateTicketLocked(id, func(t *model.Ticket) error { return mutate(g, t) })
}

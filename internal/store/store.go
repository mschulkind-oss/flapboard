package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
	"gopkg.in/yaml.v3"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

var (
	// ErrNotFound is returned when a ticket or project does not exist in the store.
	ErrNotFound = errors.New("ticket not found")
)

// ExternalChange represents an inbound change pulled from an external tracker.
type ExternalChange struct {
	Ticket   *model.Ticket
	Comments []model.Comment
}

// SyncAdapter is the v1 seam for future two-way external trackers (GitHub, Forgejo, Jira).
type SyncAdapter interface {
	Pull(ctx context.Context, since string) ([]ExternalChange, string, error)
	PushTicket(ctx context.Context, t model.Ticket) (model.ExternalRef, error)
	PushComment(ctx context.Context, ref model.ExternalRef, c model.Comment) (model.ExternalRef, error)
}

// MarkdownStore manages canonical Markdown+YAML files on disk.
type MarkdownStore struct {
	root string
	mu   sync.Mutex
}

// NewMarkdownStore initializes a MarkdownStore rooted at dir.
func NewMarkdownStore(dir string) (*MarkdownStore, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create store root %s: %w", dir, err)
	}
	return &MarkdownStore{root: dir}, nil
}

// Root returns the canonical store directory path.
func (s *MarkdownStore) Root() string {
	return s.root
}

// CreateTicket assigns the next sequential ID for t.Project, generates its slug,
// and atomically writes <store>/<project>/<ID>-<slug>/ticket.md.
func (s *MarkdownStore) CreateTicket(t model.Ticket) (model.Ticket, error) {
	if err := model.ValidateProjectSlug(t.Project); err != nil {
		return model.Ticket{}, err
	}
	if len(t.Body) > model.MaxBodyBytes {
		return model.Ticket{}, fmt.Errorf("ticket body exceeds %d bytes", model.MaxBodyBytes)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	projDir := filepath.Join(s.root, t.Project)
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		return model.Ticket{}, fmt.Errorf("create project dir: %w", err)
	}

	nextSeq, err := s.nextSequenceLocked(projDir, model.ProjectPrefix(t.Project))
	if err != nil {
		return model.Ticket{}, err
	}

	now := time.Now().UTC().Truncate(time.Second)
	t.ID = model.FormatTicketID(t.Project, nextSeq)
	t.Slug = model.Slugify(t.Title)
	if t.Status == "" {
		t.Status = "open"
	}
	if t.Priority == "" {
		t.Priority = "normal"
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = t.CreatedAt

	ticketDir := filepath.Join(projDir, t.DisplayID())
	if err := os.MkdirAll(ticketDir, 0o755); err != nil {
		return model.Ticket{}, fmt.Errorf("create ticket dir: %w", err)
	}

	data, err := marshalTicketMarkdown(t)
	if err != nil {
		return model.Ticket{}, err
	}
	if err := writeFileAtomic(filepath.Join(ticketDir, "ticket.md"), data, 0o644); err != nil {
		return model.Ticket{}, err
	}
	return t, nil
}

// UpdateTicket atomically updates an existing ticket's ticket.md on disk.
func (s *MarkdownStore) UpdateTicket(id string, mutate func(t *model.Ticket) error) (model.Ticket, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return model.Ticket{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ticketDir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return model.Ticket{}, err
	}
	ticketPath := filepath.Join(ticketDir, "ticket.md")
	t, err := readTicketMarkdown(ticketPath)
	if err != nil {
		return model.Ticket{}, err
	}

	if err := mutate(&t); err != nil {
		return model.Ticket{}, err
	}
	if len(t.Body) > model.MaxBodyBytes {
		return model.Ticket{}, fmt.Errorf("ticket body exceeds %d bytes", model.MaxBodyBytes)
	}
	t.UpdatedAt = time.Now().UTC().Truncate(time.Second)

	data, err := marshalTicketMarkdown(t)
	if err != nil {
		return model.Ticket{}, err
	}
	if err := writeFileAtomic(ticketPath, data, 0o644); err != nil {
		return model.Ticket{}, err
	}
	return t, nil
}

// AddComment appends an immutable comment file under comments/ and bumps ticket.UpdatedAt.
func (s *MarkdownStore) AddComment(ticketID, author, body string) (model.Ticket, model.Comment, error) {
	canonical, _, _, err := model.ParseTicketID(ticketID)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if len(body) > model.MaxBodyBytes {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("comment body exceeds %d bytes", model.MaxBodyBytes)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ticketDir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	ticketPath := filepath.Join(ticketDir, "ticket.md")
	t, err := readTicketMarkdown(ticketPath)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	now := time.Now().UTC().Truncate(time.Second)
	c := model.Comment{
		ID:        ulid.Make().String(),
		TicketID:  t.ID,
		Author:    author,
		Body:      body,
		CreatedAt: now,
	}

	commentsDir := filepath.Join(ticketDir, "comments")
	if err := os.MkdirAll(commentsDir, 0o755); err != nil {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("create comments dir: %w", err)
	}
	filename := fmt.Sprintf("%s-%s.md", now.Format("20060102T150405Z"), c.ID)
	cdata, err := marshalCommentMarkdown(c)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if err := writeFileAtomic(filepath.Join(commentsDir, filename), cdata, 0o644); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	t.UpdatedAt = now
	tdata, err := marshalTicketMarkdown(t)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if err := writeFileAtomic(ticketPath, tdata, 0o644); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	return t, c, nil
}

// GetTicket loads a single ticket and its comments directly from disk.
func (s *MarkdownStore) GetTicket(id string) (model.Ticket, []model.Comment, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return model.Ticket{}, nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ticketDir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	return readTicketDir(ticketDir)
}

// TicketBundle pairs a ticket with all of its comments during full store scans.
type TicketBundle struct {
	Ticket   model.Ticket
	Comments []model.Comment
}

// LoadAll scans the entire canonical store directory for reindexing.
func (s *MarkdownStore) LoadAll() ([]TicketBundle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	projEntries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read store root: %w", err)
	}

	var bundles []TicketBundle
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
			tDir := filepath.Join(projDir, te.Name())
			if _, err := os.Stat(filepath.Join(tDir, "ticket.md")); err != nil {
				continue
			}
			t, comments, err := readTicketDir(tDir)
			if err != nil {
				return nil, fmt.Errorf("read ticket %s: %w", tDir, err)
			}
			bundles = append(bundles, TicketBundle{Ticket: t, Comments: comments})
		}
	}

	sort.Slice(bundles, func(i, j int) bool {
		return bundles[i].Ticket.CreatedAt.Before(bundles[j].Ticket.CreatedAt)
	})
	return bundles, nil
}

func (s *MarkdownStore) nextSequenceLocked(projDir, wantPrefix string) (int, error) {
	entries, err := os.ReadDir(projDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 1, nil
		}
		return 0, fmt.Errorf("scan project dir: %w", err)
	}
	maxSeq := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		_, prefix, num, err := model.ParseTicketID(e.Name())
		if err != nil {
			continue
		}
		if prefix == wantPrefix && num > maxSeq {
			maxSeq = num
		}
	}
	return maxSeq + 1, nil
}

func (s *MarkdownStore) findTicketDirLocked(canonical string) (string, error) {
	projEntries, err := os.ReadDir(s.root)
	if err != nil {
		return "", ErrNotFound
	}
	for _, pe := range projEntries {
		if !pe.IsDir() || strings.HasPrefix(pe.Name(), ".") {
			continue
		}
		projDir := filepath.Join(s.root, pe.Name())
		tEntries, err := os.ReadDir(projDir)
		if err != nil {
			continue
		}
		for _, te := range tEntries {
			if !te.IsDir() {
				continue
			}
			cid, _, _, err := model.ParseTicketID(te.Name())
			if err == nil && cid == canonical {
				return filepath.Join(projDir, te.Name()), nil
			}
		}
	}
	return "", ErrNotFound
}

func readTicketDir(ticketDir string) (model.Ticket, []model.Comment, error) {
	t, err := readTicketMarkdown(filepath.Join(ticketDir, "ticket.md"))
	if err != nil {
		return model.Ticket{}, nil, err
	}

	commentsDir := filepath.Join(ticketDir, "comments")
	entries, err := os.ReadDir(commentsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return t, nil, nil
		}
		return model.Ticket{}, nil, err
	}

	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	comments := make([]model.Comment, 0, len(names))
	for _, name := range names {
		c, err := readCommentMarkdown(filepath.Join(commentsDir, name))
		if err != nil {
			return model.Ticket{}, nil, fmt.Errorf("read comment %s: %w", name, err)
		}
		comments = append(comments, c)
	}
	return t, comments, nil
}

func marshalTicketMarkdown(t model.Ticket) ([]byte, error) {
	fm, err := yaml.Marshal(t)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(fm)
	buf.WriteString("---\n")
	if t.Body != "" {
		buf.WriteString("\n")
		buf.WriteString(t.Body)
		if !strings.HasSuffix(t.Body, "\n") {
			buf.WriteString("\n")
		}
	}
	return buf.Bytes(), nil
}

func readTicketMarkdown(path string) (model.Ticket, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return model.Ticket{}, err
	}
	fm, body, err := splitFrontmatter(raw)
	if err != nil {
		return model.Ticket{}, fmt.Errorf("%s: %w", path, err)
	}
	var t model.Ticket
	if err := yaml.Unmarshal(fm, &t); err != nil {
		return model.Ticket{}, fmt.Errorf("%s: parse frontmatter: %w", path, err)
	}
	t.Body = body
	return t, nil
}

func marshalCommentMarkdown(c model.Comment) ([]byte, error) {
	fm, err := yaml.Marshal(c)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(fm)
	buf.WriteString("---\n")
	if c.Body != "" {
		buf.WriteString("\n")
		buf.WriteString(c.Body)
		if !strings.HasSuffix(c.Body, "\n") {
			buf.WriteString("\n")
		}
	}
	return buf.Bytes(), nil
}

func readCommentMarkdown(path string) (model.Comment, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return model.Comment{}, err
	}
	fm, body, err := splitFrontmatter(raw)
	if err != nil {
		return model.Comment{}, fmt.Errorf("%s: %w", path, err)
	}
	var c model.Comment
	if err := yaml.Unmarshal(fm, &c); err != nil {
		return model.Comment{}, fmt.Errorf("%s: parse frontmatter: %w", path, err)
	}
	c.Body = body
	return c, nil
}

func splitFrontmatter(raw []byte) ([]byte, string, error) {
	s := string(raw)
	if !strings.HasPrefix(s, "---\n") {
		return nil, "", errors.New("missing opening YAML frontmatter delimiter")
	}
	rest := s[4:]
	idx := strings.Index(rest, "\n---\n")
	if idx == -1 {
		if strings.HasSuffix(rest, "\n---") {
			return []byte(rest[:len(rest)-4]), "", nil
		}
		return nil, "", errors.New("missing closing YAML frontmatter delimiter")
	}
	fm := rest[:idx]
	body := strings.TrimPrefix(rest[idx+5:], "\n")
	body = strings.TrimRight(body, "\n")
	return []byte(fm), body, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename temp file: %w", err)
	}
	cleanup = false
	return nil
}

package store

// Architecture and invariants: docs/reference/sidings-upstream-github-feedback/README.md

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
	"gopkg.in/yaml.v3"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

var (
	// ErrNotFound is returned when a ticket does not exist in the store.
	ErrNotFound = errors.New("ticket not found")
	// ErrProjectNotAdopted is returned when filing or moving to a project that has not been adopted.
	ErrProjectNotAdopted = errors.New("project not adopted")
	// ErrProjectExists is returned when adopting a project that already exists.
	ErrProjectExists = errors.New("project already adopted")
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
	// scanCache holds the last parsed ticket.md per path for dependency and sequence scans. It is
	// keyed by exact file content, so a changed file is always re-parsed. Guarded by mu.
	scanCache map[string]scanCacheEntry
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

// AdoptProject registers a new project by atomically writing <store>/<slug>/project.yaml.
func (s *MarkdownStore) AdoptProject(p model.Project) (model.Project, error) {
	if err := model.ValidateProjectSlug(p.Slug); err != nil {
		return model.Project{}, err
	}
	if p.Slug == model.InboxProject {
		return model.Project{}, fmt.Errorf("%w: %q is the built-in holding queue", ErrProjectExists, model.InboxProject)
	}
	if !model.IsValidBoardType(p.Type) {
		return model.Project{}, fmt.Errorf("invalid board type %q", p.Type)
	}
	p.Type = p.EffectiveType()
	if p.IDPrefix != "" {
		if err := model.ValidateIDPrefix(p.IDPrefix); err != nil {
			return model.Project{}, err
		}
		p.IDPrefix = strings.ToUpper(strings.TrimSpace(p.IDPrefix))
	} else {
		p.IDPrefix = model.ProjectPrefix(p.Slug)
	}
	if p.DisplayName == "" {
		p.DisplayName = p.Slug
	}
	if len(p.Topics) > 0 {
		normTopics, err := model.NormalizeTopics(p.Topics)
		if err != nil {
			return model.Project{}, err
		}
		p.Topics = normTopics
	}
	if p.CreatedAt.IsZero() {
		p.CreatedAt = time.Now().UTC().Truncate(time.Second)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	projDir := filepath.Join(s.root, p.Slug)
	projFile := filepath.Join(projDir, "project.yaml")
	if raw, err := os.ReadFile(projFile); err == nil {
		var existing model.Project
		if uerr := yaml.Unmarshal(raw, &existing); uerr == nil &&
			existing.EffectiveType() == model.BoardTypeExternal &&
			p.EffectiveType() == model.BoardTypeManaged {
			// Promote an auto-created external board to managed in place, preserving
			// existing tickets/IDs, IDPrefix, and CreatedAt while merging newly supplied metadata.
			existing.Type = model.BoardTypeManaged
			if p.DisplayName != "" && p.DisplayName != p.Slug {
				existing.DisplayName = p.DisplayName
			} else if existing.DisplayName == "" {
				existing.DisplayName = existing.Slug
			}
			if p.Description != "" {
				existing.Description = p.Description
			}
			if p.Repo != "" {
				existing.Repo = p.Repo
			}
			if len(p.Keywords) > 0 {
				existing.Keywords = p.Keywords
			}
			if len(p.Topics) > 0 {
				existing.Topics = p.Topics
			}
			if len(p.Metadata) > 0 {
				if existing.Metadata == nil {
					existing.Metadata = make(map[string]string, len(p.Metadata))
				}
				for k, v := range p.Metadata {
					existing.Metadata[k] = v
				}
			}
			if len(p.Kinds) > 0 {
				existing.Kinds = p.Kinds
			}
			existing.UpdatedAt = time.Now().UTC().Truncate(time.Second)
			p = existing
		} else {
			return model.Project{}, fmt.Errorf("%w: %q", ErrProjectExists, p.Slug)
		}
	}
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		return model.Project{}, fmt.Errorf("create project dir: %w", err)
	}
	data, err := yaml.Marshal(p)
	if err != nil {
		return model.Project{}, err
	}
	if err := writeFileAtomic(projFile, data, 0o644); err != nil {
		return model.Project{}, err
	}
	return p, nil
}

// UpdateProject atomically mutates an adopted project's project.yaml metadata on disk.
func (s *MarkdownStore) UpdateProject(slug string, mutate func(p *model.Project) error) (model.Project, error) {
	if err := model.ValidateProjectSlug(slug); err != nil {
		return model.Project{}, err
	}
	if slug == model.InboxProject {
		return model.Project{}, fmt.Errorf("cannot update built-in project %q", model.InboxProject)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	p, err := s.getProjectLocked(slug)
	if err != nil {
		return model.Project{}, err
	}
	origSlug := p.Slug
	origPrefix := p.IDPrefix
	if err := mutate(&p); err != nil {
		return model.Project{}, err
	}
	p.Slug = origSlug
	p.IDPrefix = origPrefix
	if strings.TrimSpace(p.DisplayName) == "" {
		p.DisplayName = p.Slug
	}
	if len(p.Topics) > 0 {
		normTopics, err := model.NormalizeTopics(p.Topics)
		if err != nil {
			return model.Project{}, err
		}
		p.Topics = normTopics
	}
	p.UpdatedAt = time.Now().UTC().Truncate(time.Second)

	projFile := filepath.Join(s.root, p.Slug, "project.yaml")
	data, err := marshalYAMLPreserving(p, p.UnknownYAML)
	if err != nil {
		return model.Project{}, err
	}
	if err := writeFileAtomic(projFile, data, 0o644); err != nil {
		return model.Project{}, err
	}
	return p, nil
}

// GetProject returns canonical metadata for an adopted project (or the built-in inbox).
func (s *MarkdownStore) GetProject(slug string) (model.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getProjectLocked(slug)
}

// ListProjects returns all adopted projects from <store>/*/project.yaml sorted by slug.
func (s *MarkdownStore) ListProjects() ([]model.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := os.ReadDir(s.root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read store root: %w", err)
	}
	var out []model.Project
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == model.InboxProject {
			continue
		}
		p, err := readProjectYAML(filepath.Join(s.root, e.Name(), "project.yaml"))
		if err != nil {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func (s *MarkdownStore) getProjectLocked(slug string) (model.Project, error) {
	if slug == model.InboxProject {
		return model.InboxProjectMeta(), nil
	}
	if err := model.ValidateProjectSlug(slug); err != nil {
		return model.Project{}, err
	}
	projFile := filepath.Join(s.root, slug, "project.yaml")
	rel, err := filepath.Rel(s.root, projFile)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return model.Project{}, fmt.Errorf("project %q escapes the store root", slug)
	}
	p, err := readProjectYAML(projFile)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return model.Project{}, fmt.Errorf("%w: %q (omit --project to file into inbox, or run 'flapboard adopt %s')", ErrProjectNotAdopted, slug, slug)
		}
		return model.Project{}, err
	}
	return p, nil
}

func readProjectYAML(path string) (model.Project, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return model.Project{}, err
	}
	var p model.Project
	if err := yaml.Unmarshal(raw, &p); err != nil {
		return model.Project{}, fmt.Errorf("%s: parse project.yaml: %w", path, err)
	}
	unknown, err := unknownTopLevelYAML(raw, yamlKnownKeys(model.Project{}))
	if err != nil {
		return model.Project{}, fmt.Errorf("%s: parse project.yaml: %w", path, err)
	}
	p.UnknownYAML = unknown
	if p.Slug == "" {
		p.Slug = filepath.Base(filepath.Dir(path))
	}
	if p.IDPrefix == "" {
		p.IDPrefix = model.ProjectPrefix(p.Slug)
	}
	if p.DisplayName == "" {
		p.DisplayName = p.Slug
	}
	// external-defaults.yaml is an operator-edited sidecar. A malformed file never fails the read.
	// Unknown values are kept per key so policy reports invalid-setting for that key only.
	if ext, err := os.ReadFile(filepath.Join(filepath.Dir(path), externalDefaultsFile)); err == nil {
		var d model.ExternalActionDefaults
		if err := yaml.Unmarshal(ext, &d); err != nil {
			p.ExternalDefaultsErr = fmt.Sprintf("parse %s: %v", externalDefaultsFile, err)
		} else {
			p.ExternalDefaults = &d
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		p.ExternalDefaultsErr = fmt.Sprintf("read %s: %v", externalDefaultsFile, err)
	}
	return p, nil
}

const (
	externalDefaultsFile   = "external-defaults.yaml"
	defectVerificationFile = "defect-verification.md"
)

// GetDefectVerification reads <ticket-dir>/defect-verification.md. It returns nil when absent.
func (s *MarkdownStore) GetDefectVerification(id string) (*model.DefectVerification, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, defectVerificationFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	fm, _, err := splitFrontmatter(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", defectVerificationFile, err)
	}
	var rec model.DefectVerification
	if err := yaml.Unmarshal(fm, &rec); err != nil {
		return nil, fmt.Errorf("%s: %w", defectVerificationFile, err)
	}
	if err := ValidateDefectVerification(rec); err != nil {
		return nil, fmt.Errorf("%s: %w", defectVerificationFile, err)
	}
	return &rec, nil
}

// SetDefectVerification atomically writes the defect verification record for a ticket.
func (s *MarkdownStore) SetDefectVerification(id string, rec model.DefectVerification) error {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return err
	}
	if err := ValidateDefectVerification(rec); err != nil {
		return err
	}
	fm, err := yaml.Marshal(rec)
	if err != nil {
		return err
	}
	data := append([]byte("---\n"), fm...)
	data = append(data, []byte("---\n")...)
	return writeFileAtomic(filepath.Join(dir, defectVerificationFile), data, 0o644)
}

// ClearDefectVerification removes the defect verification record for a ticket.
func (s *MarkdownStore) ClearDefectVerification(id string) error {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return err
	}
	err = os.Remove(filepath.Join(dir, defectVerificationFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// CreateTicket assigns the next sequential ID for t.Project, generates its slug,
// and atomically writes <store>/<project>/<ID>-<slug>/ticket.md.
// When t.Project is empty, it defaults to the built-in "inbox" holding queue.
// Filing to an unadopted project returns ErrProjectNotAdopted.
func (s *MarkdownStore) CreateTicket(t model.Ticket) (model.Ticket, error) {
	t, err := normalizeCreateTicket(t)
	if err != nil {
		return model.Ticket{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.createTicketLocked(t, false, nil, nil)
}

// CreateTicketChecked is CreateTicket with a TG-D9 dependency check. It always loads the locked
// dependency graph under s.mu (failing closed on unreadable ticket.md files) and runs check, when
// non-nil, before any project or ticket directory is created, so a refusal leaves no disk artifacts.
func (s *MarkdownStore) CreateTicketChecked(t model.Ticket, check func(g *DependencyGraph, t *model.Ticket) error) (model.Ticket, error) {
	t, err := normalizeCreateTicket(t)
	if err != nil {
		return model.Ticket{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.createTicketLocked(t, true, check, nil)
}

// ErrNoWrite is returned by a board-aware mutation that found nothing to change. The ticket is
// not rewritten and no index or event work should follow.
var ErrNoWrite = errors.New("store: mutation requires no canonical write")

// CreateTicketPrepared is CreateTicketChecked whose prepare runs under s.mu after the effective
// board type is resolved and before any canonical write. A prepare error writes nothing.
func (s *MarkdownStore) CreateTicketPrepared(t model.Ticket, prepare func(boardType string, t *model.Ticket) error, check func(g *DependencyGraph, t *model.Ticket) error) (model.Ticket, error) {
	t, err := normalizeCreateTicket(t)
	if err != nil {
		return model.Ticket{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.createTicketLocked(t, check != nil, check, prepare)
}

func normalizeCreateTicket(t model.Ticket) (model.Ticket, error) {
	if strings.TrimSpace(t.Project) == "" {
		t.Project = model.InboxProject
	}
	if err := model.ValidateProjectSlug(t.Project); err != nil {
		return model.Ticket{}, err
	}
	if len(t.Body) > model.MaxBodyBytes {
		return model.Ticket{}, fmt.Errorf("ticket body exceeds %d bytes", model.MaxBodyBytes)
	}
	return t, nil
}

// createTicketLocked requires s.mu. Only a checked create builds the dependency graph.
func (s *MarkdownStore) createTicketLocked(t model.Ticket, checked bool, check func(g *DependencyGraph, t *model.Ticket) error, prepare func(boardType string, t *model.Ticket) error) (model.Ticket, error) {
	proj, err := s.getProjectLocked(t.Project)
	if err != nil {
		return model.Ticket{}, err
	}
	if prepare != nil {
		if err := prepare(proj.EffectiveType(), &t); err != nil {
			return model.Ticket{}, err
		}
	}
	if err := normalizeTicketWatchRules(proj.EffectiveType(), &t); err != nil {
		return model.Ticket{}, err
	}

	projDir := filepath.Join(s.root, t.Project)
	prefix := proj.EffectivePrefix()
	var g *DependencyGraph
	if checked {
		g, err = s.loadDependencyGraphLocked()
		if err != nil {
			return model.Ticket{}, err
		}
	}
	nextSeq, err := s.nextSequenceLocked(projDir, prefix)
	if err != nil {
		return model.Ticket{}, err
	}

	now := time.Now().UTC().Truncate(time.Second)
	t.ID = model.FormatTicketIDWithPrefix(prefix, nextSeq)
	if strings.TrimSpace(t.Slug) != "" {
		t.Slug = model.SlugifyExplicit(t.Slug)
	} else {
		t.Slug = model.SlugifyForProject(t.Title, t.Project)
	}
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

	if check != nil {
		if err := check(g, &t); err != nil {
			return model.Ticket{}, err
		}
	}

	if err := os.MkdirAll(projDir, 0o755); err != nil {
		return model.Ticket{}, fmt.Errorf("create project dir: %w", err)
	}
	ticketDir := filepath.Join(projDir, t.DisplayID())
	if err := os.MkdirAll(ticketDir, 0o755); err != nil {
		return model.Ticket{}, fmt.Errorf("create ticket dir: %w", err)
	}

	if t.Request != nil {
		if err := writeRequestRecordOnce(ticketDir, *t.Request); err != nil {
			return model.Ticket{}, err
		}
	}

	data, err := marshalTicketMarkdown(t)
	if err != nil {
		return model.Ticket{}, err
	}
	if err := markdownWriteFault(filepath.Join(ticketDir, "ticket.md")); err != nil {
		return model.Ticket{}, err
	}
	if err := writeFileAtomic(filepath.Join(ticketDir, "ticket.md"), data, 0o644); err != nil {
		return model.Ticket{}, err
	}
	// Reload the canonical request so a caller-supplied LatestOutcome is never returned.
	if err := attachRequestRecord(ticketDir, &t); err != nil {
		return model.Ticket{}, err
	}
	return t, nil
}

// MoveTicket moves an existing ticket (and all its comments) to targetProject,
// allocating a new sequential ID in targetProject and recording the previous ID in Aliases.
func (s *MarkdownStore) MoveTicket(id, targetProject string) (string, model.Ticket, []model.Comment, error) {
	return s.MoveTicketIf(id, targetProject, nil)
}

// MoveTicketIf checks the canonical ticket and destination under the store lock.
// If allow rejects the move, it returns an empty old ID without writing anything.
func (s *MarkdownStore) MoveTicketIf(id, targetProject string, allow func(model.Ticket, model.Project) bool) (string, model.Ticket, []model.Comment, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return "", model.Ticket{}, nil, err
	}
	if err := model.ValidateProjectSlug(targetProject); err != nil {
		return "", model.Ticket{}, nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	targetProj, err := s.getProjectLocked(targetProject)
	if err != nil {
		return "", model.Ticket{}, nil, err
	}

	oldDir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return "", model.Ticket{}, nil, err
	}
	t, comments, err := readTicketDir(oldDir)
	if err != nil {
		return "", model.Ticket{}, nil, err
	}
	if allow != nil && !allow(t, targetProj) {
		return "", model.Ticket{}, nil, nil
	}
	if t.Project == targetProject {
		return t.ID, t, comments, nil
	}

	oldID := t.ID
	targetProjDir := filepath.Join(s.root, targetProject)
	if err := os.MkdirAll(targetProjDir, 0o755); err != nil {
		return "", model.Ticket{}, nil, fmt.Errorf("create target project dir: %w", err)
	}

	prefix := targetProj.EffectivePrefix()
	nextSeq, err := s.nextSequenceLocked(targetProjDir, prefix)
	if err != nil {
		return "", model.Ticket{}, nil, err
	}

	t.ID = model.FormatTicketIDWithPrefix(prefix, nextSeq)
	t.Project = targetProject
	t.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	hasAlias := false
	for _, a := range t.Aliases {
		if a == oldID {
			hasAlias = true
			break
		}
	}
	if !hasAlias {
		t.Aliases = append(t.Aliases, oldID)
	}

	// Stage every rewrite inside oldDir before the atomic directory rename. Each original file is
	// captured first; any failure restores them in reverse so a failed move leaves the source intact.
	type stagedFile struct {
		path string
		orig []byte
	}
	var staged []stagedFile
	rollback := func(cause error) error {
		errs := []error{cause}
		for i := len(staged) - 1; i >= 0; i-- {
			if rerr := writeFileAtomic(staged[i].path, staged[i].orig, 0o644); rerr != nil {
				errs = append(errs, fmt.Errorf("restore %s: %w", staged[i].path, rerr))
			}
		}
		return errors.Join(errs...)
	}
	stage := func(path string, data []byte) error {
		orig, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		staged = append(staged, stagedFile{path: path, orig: orig})
		if err := markdownWriteFault(path); err != nil {
			return err
		}
		return writeFileAtomic(path, data, 0o644)
	}

	tdata, err := marshalTicketMarkdown(t)
	if err != nil {
		return "", model.Ticket{}, nil, err
	}
	if err := stage(filepath.Join(oldDir, "ticket.md"), tdata); err != nil {
		return "", model.Ticket{}, nil, rollback(err)
	}

	commentsDir := filepath.Join(oldDir, "comments")
	entries, err := os.ReadDir(commentsDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", model.Ticket{}, nil, rollback(fmt.Errorf("read comments for move: %w", err))
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		cPath := filepath.Join(commentsDir, e.Name())
		c, err := readCommentMarkdown(cPath)
		if err != nil {
			return "", model.Ticket{}, nil, rollback(err)
		}
		c.TicketID = t.ID
		cdata, err := marshalCommentMarkdown(c)
		if err != nil {
			return "", model.Ticket{}, nil, rollback(err)
		}
		if err := stage(cPath, cdata); err != nil {
			return "", model.Ticket{}, nil, rollback(err)
		}
	}
	for i := range comments {
		comments[i].TicketID = t.ID
	}

	newDir := filepath.Join(targetProjDir, t.DisplayID())
	if err := os.Rename(oldDir, newDir); err != nil {
		return "", model.Ticket{}, nil, rollback(fmt.Errorf("move ticket dir: %w", err))
	}
	return oldID, t, comments, nil
}

// UpdateTicket atomically updates an existing ticket's ticket.md on disk.
func (s *MarkdownStore) UpdateTicket(id string, mutate func(t *model.Ticket) error) (model.Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateTicketLocked(id, mutate)
}

// UpdateTicketBoard is UpdateTicket whose mutate receives the effective board type under s.mu.
// It may return ErrNoWrite to skip the canonical write, index, and event work.
func (s *MarkdownStore) UpdateTicketBoard(id string, mutate func(t *model.Ticket, boardType string) error) (model.Ticket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.updateTicketBoardLocked(id, mutate)
}

func (s *MarkdownStore) updateTicketLocked(id string, mutate func(t *model.Ticket) error) (model.Ticket, error) {
	return s.updateTicketBoardLocked(id, func(t *model.Ticket, _ string) error { return mutate(t) })
}

// updateTicketBoardLocked requires s.mu. mutate receives the ticket's effective board type, read
// under the lock. Existing watcher rules are preserved verbatim on every write, including after a
// cross-board move; only states a caller newly requests are validated, by the mutate callback.
func (s *MarkdownStore) updateTicketBoardLocked(id string, mutate func(t *model.Ticket, boardType string) error) (model.Ticket, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return model.Ticket{}, err
	}

	ticketDir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return model.Ticket{}, err
	}
	ticketPath := filepath.Join(ticketDir, "ticket.md")
	t, err := readTicketMarkdown(ticketPath)
	if err != nil {
		return model.Ticket{}, err
	}
	if err := attachRequestRecord(ticketDir, &t); err != nil {
		return model.Ticket{}, err
	}

	boardType := model.BoardTypeManaged
	if proj, perr := s.getProjectLocked(t.Project); perr == nil {
		boardType = proj.EffectiveType()
	}
	oldSlug := t.Slug
	oldStatus := t.Status
	beforeRules := snapshotWatchRules(&t)
	if err := mutate(&t, boardType); err != nil {
		if errors.Is(err, ErrNoWrite) {
			return t, err
		}
		return model.Ticket{}, err
	}
	if err := normalizeChangedWatchRules(boardType, beforeRules, &t); err != nil {
		return model.Ticket{}, err
	}
	if strings.TrimSpace(t.Slug) == "" {
		t.Slug = oldSlug
	} else if t.Slug != oldSlug {
		t.Slug = model.SlugifyExplicit(t.Slug)
	}
	if len(t.Body) > model.MaxBodyBytes {
		return model.Ticket{}, fmt.Errorf("ticket body exceeds %d bytes", model.MaxBodyBytes)
	}
	t.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	stampTerminalTransition(boardType, oldStatus, &t, t.UpdatedAt)

	data, err := marshalTicketMarkdown(t)
	if err != nil {
		return model.Ticket{}, err
	}
	if err := writeFileAtomic(ticketPath, data, 0o644); err != nil {
		return model.Ticket{}, err
	}
	finalDir := ticketDir
	if t.Slug != oldSlug {
		newDir := filepath.Join(filepath.Dir(ticketDir), t.DisplayID())
		if newDir != ticketDir {
			if err := os.Rename(ticketDir, newDir); err != nil {
				return model.Ticket{}, fmt.Errorf("rename ticket dir for slug update: %w", err)
			}
			finalDir = newDir
		}
	}
	// Restore canonical request attachment: a mutate callback may have replaced or cleared it.
	if err := attachRequestRecord(finalDir, &t); err != nil {
		return model.Ticket{}, err
	}
	return t, nil
}

// AddComment appends a comment file under comments/ (optionally replying to parentID) and bumps ticket.UpdatedAt.
func (s *MarkdownStore) AddComment(ticketID, author, body, parentID string) (model.Ticket, model.Comment, error) {
	return s.AddCommentWithWatch(ticketID, author, body, parentID, false)
}

// AddCommentWithWatch appends a comment file under comments/, bumps ticket.UpdatedAt,
// and optionally auto-adds author to ticket.Watchers in ticket.md.
func (s *MarkdownStore) AddCommentWithWatch(ticketID, author, body, parentID string, autoWatch bool) (model.Ticket, model.Comment, error) {
	return s.AddCommentWithOptions(ticketID, author, body, parentID, nil, autoWatch, nil)
}

// AddCommentWithOptions appends a comment with optional target projects/actors (To),
// optional auto-watch of author, and additional watchers (e.g. targeted projects) in ticket.md.
func (s *MarkdownStore) AddCommentWithOptions(ticketID, author, body, parentID string, to []string, autoWatch bool, extraWatchers []string) (model.Ticket, model.Comment, error) {
	return s.AddCommentRecord(ticketID, model.Comment{Author: author, Body: body, ParentID: parentID, To: to}, autoWatch, extraWatchers)
}

// AddCommentRecord appends a comment built from tmpl (Author, Body, ParentID, To, and the
// visibility/external fields; ID, TicketID are allocated, CreatedAt defaults to now).
func (s *MarkdownStore) AddCommentRecord(ticketID string, tmpl model.Comment, autoWatch bool, extraWatchers []string) (model.Ticket, model.Comment, error) {
	return s.addCommentRecord(ticketID, tmpl, autoWatch, extraWatchers, nil, time.Time{}, nil)
}

// ResponseDecider receives the ticket as loaded under MarkdownStore.mu and the validated
// response. It returns the status the ticket should take; changed=false leaves status untouched.
type ResponseDecider func(t model.Ticket, resp model.RequestResponse) (newStatus string, changed bool, err error)

// AddResponseWithDecision appends a response comment like AddCommentRecord and, in the same
// locked operation, applies the status decide returns to the canonical ticket.md rewrite.
// decide runs after response validation and before any write, so a decider error or a failed
// write leaves ticket.md untouched. A nil decide behaves exactly like AddCommentRecord.
func (s *MarkdownStore) AddResponseWithDecision(ticketID string, tmpl model.Comment, autoWatch bool, extraWatchers []string, decide ResponseDecider) (model.Ticket, model.Comment, error) {
	if decide == nil {
		return s.AddCommentRecord(ticketID, tmpl, autoWatch, extraWatchers)
	}
	return s.addCommentRecord(ticketID, tmpl, autoWatch, extraWatchers, nil, time.Time{}, decide)
}

// AddResponseRevisionWithDecision is AddResponseWithDecision bound to a revision token like
// AddCommentRevisionRecord. The token classification and the status decision share one lock.
func (s *MarkdownStore) AddResponseRevisionWithDecision(ticketID string, tmpl model.Comment, token string, autoWatch bool, extraWatchers []string, now time.Time, decide ResponseDecider) (model.Ticket, model.Comment, model.RevisionOutcome, error) {
	rev, err := model.ParseTicketRevision(token)
	if err != nil {
		return model.Ticket{}, model.Comment{}, 0, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	binding := &revisionBinding{rev: rev, token: model.FormatTicketRevision(rev)}
	t, c, err := s.addCommentRecord(ticketID, tmpl, autoWatch, extraWatchers, binding, now, decide)
	return t, c, binding.outcome, err
}

// AddCommentRevisionRecord appends a comment like AddCommentRecord, bound to the revision token
// the author read (docs/design/revision-bound-attention-ack.md §3.2). It classifies the token under
// s.mu against the ticket on disk, before the comment ID is assigned. An invalid token writes
// nothing and returns an error wrapping model.ErrInvalidRevision. A valid token sets
// seen_comments[author] to its comment number and stores the formatted token as the comment's
// revision. A changed ticket also stores the token's read_at as the comment's seen_through.
// It returns the classification with the written ticket and comment.
func (s *MarkdownStore) AddCommentRevisionRecord(ticketID string, tmpl model.Comment, token string, autoWatch bool, extraWatchers []string, now time.Time) (model.Ticket, model.Comment, model.RevisionOutcome, error) {
	rev, err := model.ParseTicketRevision(token)
	if err != nil {
		return model.Ticket{}, model.Comment{}, 0, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	binding := &revisionBinding{rev: rev, token: model.FormatTicketRevision(rev)}
	t, c, err := s.addCommentRecord(ticketID, tmpl, autoWatch, extraWatchers, binding, now, nil)
	return t, c, binding.outcome, err
}

// revisionBinding carries a revision token into addCommentRecord and the outcome it classified.
type revisionBinding struct {
	rev     model.TicketRevision
	token   string
	outcome model.RevisionOutcome
}

func (s *MarkdownStore) addCommentRecord(ticketID string, tmpl model.Comment, autoWatch bool, extraWatchers []string, binding *revisionBinding, classifyAt time.Time, decide ResponseDecider) (model.Ticket, model.Comment, error) {
	author, body, parentID := tmpl.Author, tmpl.Body, tmpl.ParentID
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
	t, existingComments, err := readTicketDir(ticketDir)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	if tmpl.Response != nil {
		if t.Request == nil {
			return model.Ticket{}, model.Comment{}, fmt.Errorf("%s has no request record: a response needs a request", t.ID)
		}
		if err := model.ValidateResponseOutcome(t.Request.Type, tmpl.Response.Outcome); err != nil {
			return model.Ticket{}, model.Comment{}, err
		}
		if strings.TrimSpace(tmpl.Response.Respondent) == "" {
			return model.Ticket{}, model.Comment{}, errors.New("response respondent is required")
		}
	}
	if decide != nil && tmpl.Response == nil {
		return model.Ticket{}, model.Comment{}, errors.New("status transition requires a response")
	}

	if binding != nil {
		outcome, err := model.ClassifyTicketRevision(binding.rev, t.ID, t.Aliases, t.UpdatedAt, maxCommentNumber(existingComments), classifyAt)
		if err != nil {
			return model.Ticket{}, model.Comment{}, err
		}
		binding.outcome = outcome
	}

	// The status transition is decided here, under the lock and before any write, so a
	// decider error leaves nothing behind and the final ticket.md rewrite carries it.
	var nextStatus string
	if decide != nil {
		status, changed, err := decide(t, *tmpl.Response)
		if err != nil {
			return model.Ticket{}, model.Comment{}, err
		}
		if changed {
			if strings.TrimSpace(status) == "" {
				return model.Ticket{}, model.Comment{}, errors.New("status transition has no destination status")
			}
			nextStatus = status
		}
	}

	// Allocate next sequential per-ticket comment ID (c1, c2, ...).
	maxSeq := 0
	for _, ec := range existingComments {
		if n, ok := model.ParseCommentSeq(ec.ID); ok && n > maxSeq {
			maxSeq = n
		}
	}
	if maxSeq < len(existingComments) {
		maxSeq = len(existingComments)
	}

	resolvedParent := ""
	if strings.TrimSpace(parentID) != "" {
		want := model.NormalizeCommentID(parentID)
		found := false
		for _, ec := range existingComments {
			if ec.ID == want || model.NormalizeCommentID(ec.ID) == want {
				resolvedParent = ec.ID
				found = true
				break
			}
		}
		if !found {
			return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: parent comment %q on %s", ErrNotFound, parentID, t.ID)
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	c := tmpl
	c.ID = fmt.Sprintf("c%d", maxSeq+1)
	if binding != nil {
		c.Revision = binding.token
		c.SeenThrough = time.Time{}
		if binding.outcome == model.RevisionChanged {
			c.SeenThrough = binding.rev.ReadAt.UTC()
		}
	}
	c.TicketID = t.ID
	c.ParentID = resolvedParent
	c.CreatedAt = now
	if !tmpl.CreatedAt.IsZero() {
		c.CreatedAt = tmpl.CreatedAt.UTC().Truncate(time.Second)
	}

	// One ULID names both the response record and the comment file, so the record
	// attaches only to the comment file written for it.
	commentULID := ulid.Make().String()
	commentsDir := filepath.Join(ticketDir, "comments")
	if err := os.MkdirAll(commentsDir, 0o755); err != nil {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("create comments dir: %w", err)
	}
	if c.Response != nil {
		if err := writeResponseRecordOnce(ticketDir, commentULID, *c.Response); err != nil {
			return model.Ticket{}, model.Comment{}, err
		}
	}
	filename := fmt.Sprintf("%s-%s-%s.md", now.Format("20060102T150405Z"), c.ID, commentULID)
	cdata, err := marshalCommentMarkdown(c)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if err := markdownWriteFault(filepath.Join(commentsDir, filename)); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if err := writeFileAtomic(filepath.Join(commentsDir, filename), cdata, 0o644); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if err := attachResponseRecord(filepath.Join(commentsDir, filename), &c); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	t.UpdatedAt = now
	if nextStatus != "" {
		t.Status = nextStatus
	}
	// A revision-less comment drops the author's project seen comment number, as AckTicket does.
	// A revision-bound comment replaces it with the token's comment number instead.
	if key := seenCommentKey(author); key != "" {
		if binding != nil {
			if t.SeenComments == nil {
				t.SeenComments = make(map[string]int)
			}
			t.SeenComments[key] = binding.rev.CommentNum
		} else {
			delete(t.SeenComments, key)
		}
	}
	if autoWatch && strings.TrimSpace(author) != "" && !slices.Contains(t.Watchers, author) {
		t.Watchers = append(t.Watchers, author)
	}
	for _, w := range extraWatchers {
		w = strings.TrimSpace(w)
		if w != "" && !slices.Contains(t.Watchers, w) {
			t.Watchers = append(t.Watchers, w)
		}
	}
	tdata, err := marshalTicketMarkdown(t)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if err := markdownWriteFault(ticketPath); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if err := writeFileAtomic(ticketPath, tdata, 0o644); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	// Attach after the comment write, so LatestOutcome includes the new response.
	if err := attachRequestRecord(ticketDir, &t); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	return t, c, nil
}

// AckTicket records a monotonic acknowledgement watermark for key (canonical project slug or actor)
// in ticket.md without changing ticket.UpdatedAt (so other watchers are not falsely woken).
func (s *MarkdownStore) AckTicket(id, key string, at time.Time) (model.Ticket, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return model.Ticket{}, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return model.Ticket{}, fmt.Errorf("ack key is required")
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	watermark := at.UTC().Format(time.RFC3339Nano)

	s.mu.Lock()
	defer s.mu.Unlock()

	ticketDir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return model.Ticket{}, err
	}
	ticketPath := filepath.Join(ticketDir, "ticket.md")
	t, _, err := readTicketDir(ticketDir)
	if err != nil {
		return model.Ticket{}, err
	}
	if t.AckedBy == nil {
		t.AckedBy = make(map[string]string)
	}
	// A revision-less acknowledgment drops the project's seen comment number (revision-bound state).
	_, hadSeen := t.SeenComments[key]
	delete(t.SeenComments, key)
	// Monotonic: never overwrite a newer watermark with an older one.
	if prevRaw, ok := t.AckedBy[key]; ok {
		if prevT, err := time.Parse(time.RFC3339Nano, prevRaw); err == nil && !at.After(prevT) {
			if !hadSeen {
				return t, nil
			}
			return t, s.writeTicketFileLocked(ticketPath, t)
		}
	}
	t.AckedBy[key] = watermark
	return t, s.writeTicketFileLocked(ticketPath, t)
}

// writeTicketFileLocked marshals and atomically writes ticket.md. The caller holds s.mu.
func (s *MarkdownStore) writeTicketFileLocked(ticketPath string, t model.Ticket) error {
	tdata, err := marshalTicketMarkdown(t)
	if err != nil {
		return err
	}
	return writeFileAtomic(ticketPath, tdata, 0o644)
}

// seenCommentKey maps an actor to the seen_comments key its canonical project uses, falling back
// to the trimmed actor, matching Hub.AckTicket and Hub.AckTicketRevision.
func seenCommentKey(actor string) string {
	actor = strings.TrimSpace(actor)
	if key := model.CanonicalProject(actor); key != "" {
		return key
	}
	return actor
}

// AckTicketRevision acknowledges a ticket for key, bound to the revision token the reader saw.
// It classifies the token under s.mu against the ticket on disk. An invalid token (see
// model.ClassifyTicketRevision) writes nothing and returns an error wrapping
// model.ErrInvalidRevision. Otherwise it records seen_comments[key] as the token's comment number,
// replacing any earlier value, and acked_by[key] as read_at. An unchanged token whose ticket
// updated_at is later than read_at records the ticket's updated_at instead. The monotonic rule
// for acked_by still applies.
func (s *MarkdownStore) AckTicketRevision(id, key, token string, now time.Time) (model.Ticket, model.RevisionOutcome, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return model.Ticket{}, 0, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return model.Ticket{}, 0, fmt.Errorf("ack key is required")
	}
	rev, err := model.ParseTicketRevision(token)
	if err != nil {
		return model.Ticket{}, 0, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ticketDir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return model.Ticket{}, 0, err
	}
	ticketPath := filepath.Join(ticketDir, "ticket.md")
	t, comments, err := readTicketDir(ticketDir)
	if err != nil {
		return model.Ticket{}, 0, err
	}
	outcome, err := model.ClassifyTicketRevision(rev, t.ID, t.Aliases, t.UpdatedAt, maxCommentNumber(comments), now)
	if err != nil {
		return model.Ticket{}, 0, err
	}

	at := rev.ReadAt
	if outcome == model.RevisionUnchanged && t.UpdatedAt.After(at) {
		at = t.UpdatedAt
	}
	if t.AckedBy == nil {
		t.AckedBy = make(map[string]string)
	}
	if t.SeenComments == nil {
		t.SeenComments = make(map[string]int)
	}
	t.SeenComments[key] = rev.CommentNum
	if prevRaw, ok := t.AckedBy[key]; ok {
		if prevT, err := time.Parse(time.RFC3339Nano, prevRaw); err == nil && !at.After(prevT) {
			return t, outcome, s.writeTicketFileLocked(ticketPath, t)
		}
	}
	t.AckedBy[key] = at.UTC().Format(time.RFC3339Nano)
	return t, outcome, s.writeTicketFileLocked(ticketPath, t)
}

// maxCommentNumber returns the highest numeric c<N> comment ID, or 0 when there are none.
func maxCommentNumber(comments []model.Comment) int {
	maxN := 0
	for _, c := range comments {
		if n, err := strconv.Atoi(strings.TrimPrefix(c.ID, "c")); err == nil && n > maxN {
			maxN = n
		}
	}
	return maxN
}

// SetCommentResolved atomically marks a comment branch as resolved or reopened on disk.
func (s *MarkdownStore) SetCommentResolved(ticketID, commentID, actor string, resolved bool) (model.Ticket, model.Comment, error) {
	canonical, _, _, err := model.ParseTicketID(ticketID)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	wantID := model.NormalizeCommentID(commentID)
	if wantID == "" {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: comment ID is required", ErrNotFound)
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
	if err := attachRequestRecord(ticketDir, &t); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	commentsDir := filepath.Join(ticketDir, "comments")
	entries, err := os.ReadDir(commentsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: comment %q on %s", ErrNotFound, commentID, t.ID)
		}
		return model.Ticket{}, model.Comment{}, err
	}

	var targetPath string
	var target model.Comment
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		cPath := filepath.Join(commentsDir, e.Name())
		c, err := readCommentMarkdown(cPath)
		if err != nil {
			return model.Ticket{}, model.Comment{}, err
		}
		if c.ID == wantID || model.NormalizeCommentID(c.ID) == wantID {
			if err := attachResponseRecord(cPath, &c); err != nil {
				return model.Ticket{}, model.Comment{}, err
			}
			targetPath = cPath
			target = c
			break
		}
	}
	if targetPath == "" {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: comment %q on %s", ErrNotFound, commentID, t.ID)
	}

	now := time.Now().UTC().Truncate(time.Second)
	target.Resolved = resolved
	if resolved {
		target.ResolvedBy = actor
		ts := now
		target.ResolvedAt = &ts
	} else {
		target.ResolvedBy = ""
		target.ResolvedAt = nil
	}

	cdata, err := marshalCommentMarkdown(target)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if err := writeFileAtomic(targetPath, cdata, 0o644); err != nil {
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

	return t, target, nil
}

// UpdateComment atomically mutates a comment's fields and body on disk under the store mutex
// (via temp file + rename) and bumps ticket.UpdatedAt.
func (s *MarkdownStore) UpdateComment(ticketID, commentID string, mutate func(c *model.Comment) error) (model.Ticket, model.Comment, error) {
	canonical, _, _, err := model.ParseTicketID(ticketID)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	wantID := model.NormalizeCommentID(commentID)
	if wantID == "" {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: comment ID is required", ErrNotFound)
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
	if err := attachRequestRecord(ticketDir, &t); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	commentsDir := filepath.Join(ticketDir, "comments")
	entries, err := os.ReadDir(commentsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: comment %q on %s", ErrNotFound, commentID, t.ID)
		}
		return model.Ticket{}, model.Comment{}, err
	}

	var targetPath string
	var target model.Comment
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		cPath := filepath.Join(commentsDir, e.Name())
		c, err := readCommentMarkdown(cPath)
		if err != nil {
			return model.Ticket{}, model.Comment{}, err
		}
		if c.ID == wantID || model.NormalizeCommentID(c.ID) == wantID {
			if err := attachResponseRecord(cPath, &c); err != nil {
				return model.Ticket{}, model.Comment{}, err
			}
			targetPath = cPath
			target = c
			break
		}
	}
	if targetPath == "" {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: comment %q on %s", ErrNotFound, commentID, t.ID)
	}

	origID, origTicketID, origCreatedAt := target.ID, target.TicketID, target.CreatedAt
	if err := mutate(&target); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	target.ID = origID
	target.TicketID = origTicketID
	target.CreatedAt = origCreatedAt

	if strings.TrimSpace(target.Body) == "" {
		return model.Ticket{}, model.Comment{}, errors.New("comment body is required")
	}
	if len(target.Body) > model.MaxBodyBytes {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("comment body exceeds %d bytes", model.MaxBodyBytes)
	}

	cdata, err := marshalCommentMarkdown(target)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if err := writeFileAtomic(targetPath, cdata, 0o644); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	t.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	tdata, err := marshalTicketMarkdown(t)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if err := writeFileAtomic(ticketPath, tdata, 0o644); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	// Restore canonical attachments: mutate may have replaced or cleared Request or Response.
	if err := attachRequestRecord(ticketDir, &t); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if err := attachResponseRecord(targetPath, &target); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	return t, target, nil
}

// SetTicketTimestamps atomically updates CreatedAt and UpdatedAt on an existing ticket.md.
func (s *MarkdownStore) SetTicketTimestamps(id string, createdAt, updatedAt time.Time) error {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ticketDir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return err
	}
	ticketPath := filepath.Join(ticketDir, "ticket.md")
	t, err := readTicketMarkdown(ticketPath)
	if err != nil {
		return err
	}
	t.CreatedAt = createdAt.UTC().Truncate(time.Second)
	t.UpdatedAt = updatedAt.UTC().Truncate(time.Second)

	tdata, err := marshalTicketMarkdown(t)
	if err != nil {
		return err
	}
	return writeFileAtomic(ticketPath, tdata, 0o644)
}

// SetCommentTimestamps atomically updates CreatedAt (and ResolvedAt if resolved) on an existing comment file.
func (s *MarkdownStore) SetCommentTimestamps(ticketID, commentID string, createdAt time.Time, resolvedAt *time.Time) error {
	canonical, _, _, err := model.ParseTicketID(ticketID)
	if err != nil {
		return err
	}
	wantID := model.NormalizeCommentID(commentID)
	if wantID == "" {
		return fmt.Errorf("%w: comment ID is required", ErrNotFound)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ticketDir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return err
	}
	commentsDir := filepath.Join(ticketDir, "comments")
	entries, err := os.ReadDir(commentsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: comment %q on %s", ErrNotFound, commentID, canonical)
		}
		return err
	}

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		cPath := filepath.Join(commentsDir, e.Name())
		c, err := readCommentMarkdown(cPath)
		if err != nil {
			return err
		}
		if c.ID == wantID || model.NormalizeCommentID(c.ID) == wantID {
			c.CreatedAt = createdAt.UTC().Truncate(time.Second)
			if c.Resolved && resolvedAt != nil {
				ts := resolvedAt.UTC().Truncate(time.Second)
				c.ResolvedAt = &ts
			}
			cdata, err := marshalCommentMarkdown(c)
			if err != nil {
				return err
			}
			if err := writeFileAtomic(cPath, cdata, 0o644); err != nil {
				return err
			}
			// Keep the filename timestamp prefix aligned with CreatedAt.
			parts := strings.SplitN(e.Name(), "-", 3)
			if len(parts) == 3 {
				newName := fmt.Sprintf("%s-%s-%s", c.CreatedAt.Format("20060102T150405Z"), parts[1], parts[2])
				if newName != e.Name() {
					if err := os.Rename(cPath, filepath.Join(commentsDir, newName)); err != nil {
						return err
					}
				}
			}
			return nil
		}
	}
	return fmt.Errorf("%w: comment %q on %s", ErrNotFound, commentID, canonical)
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
	Ticket        model.Ticket
	Comments      []model.Comment
	Subscriptions []model.LifecycleSubscription
	TrustHistory  []model.TrustChange
	// JudgmentRequests is the canonical judgment-requests.yaml history, oldest-first.
	JudgmentRequests []model.JudgmentRequest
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
			subs, err := readSubscriptionsRecord(tDir)
			if err != nil {
				return nil, fmt.Errorf("read subscriptions %s: %w", tDir, err)
			}
			trust, err := readTrustHistory(tDir)
			if err != nil {
				return nil, fmt.Errorf("read trust history %s: %w", tDir, err)
			}
			judgments, err := readJudgmentRequestsFile(tDir)
			if err != nil {
				return nil, fmt.Errorf("read judgment requests %s: %w", tDir, err)
			}
			bundles = append(bundles, TicketBundle{Ticket: t, Comments: comments, Subscriptions: subs, TrustHistory: trust, JudgmentRequests: judgments})
		}
	}

	sort.Slice(bundles, func(i, j int) bool {
		return bundles[i].Ticket.CreatedAt.Before(bundles[j].Ticket.CreatedAt)
	})
	return bundles, nil
}

// nextSequenceLocked requires s.mu. It returns the lowest sequence above every directory name in
// projDir that is not held as a moved-from alias or named in any readable ticket's depends_on.
func (s *MarkdownStore) nextSequenceLocked(projDir, wantPrefix string) (int, error) {
	maxSeq := 0
	entries, err := os.ReadDir(projDir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return 0, fmt.Errorf("scan project dir: %w", err)
		}
	} else {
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
	}
	reserved, err := s.reservedSeqsLocked(wantPrefix)
	if err != nil {
		return 0, err
	}
	candidate := maxSeq + 1
	for reserved[candidate] {
		candidate++
	}
	return candidate, nil
}

func (s *MarkdownStore) findTicketDirLocked(canonical string) (string, error) {
	projEntries, err := os.ReadDir(s.root)
	if err != nil {
		return "", ErrNotFound
	}
	// A canonical directory match always wins, so look for it before reading any ticket.md.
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
	// Otherwise fall back to the first ticket that lists canonical as a moved-from alias.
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
			tDir := filepath.Join(projDir, te.Name())
			if tk, rerr := readTicketMarkdown(filepath.Join(tDir, "ticket.md")); rerr == nil {
				if slices.Contains(tk.Aliases, canonical) {
					return tDir, nil
				}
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
	if err := attachRequestRecord(ticketDir, &t); err != nil {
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
		cPath := filepath.Join(commentsDir, name)
		c, err := readCommentMarkdown(cPath)
		if err != nil {
			return model.Ticket{}, nil, fmt.Errorf("read comment %s: %w", name, err)
		}
		if err := attachResponseRecord(cPath, &c); err != nil {
			return model.Ticket{}, nil, err
		}
		comments = append(comments, c)
	}
	return t, comments, nil
}

// knownTicketFrontmatterKeys are the ticket.md frontmatter keys modeled by model.Ticket.
var knownTicketFrontmatterKeys = func() map[string]bool {
	keys := map[string]bool{}
	rt := reflect.TypeFor[model.Ticket]()
	for i := range rt.NumField() {
		name := strings.Split(rt.Field(i).Tag.Get("yaml"), ",")[0]
		if name != "" && name != "-" {
			keys[name] = true
		}
	}
	return keys
}()

// captureUnknownFrontmatter records frontmatter keys model.Ticket does not model in
// t.UnknownFrontmatter, so that an ordinary rewrite writes them back unchanged. Top-level YAML merge
// keys (`<<`) contribute their effective keys; known keys brought in by a merge stay governed by the
// typed model alone.
func captureUnknownFrontmatter(fm []byte, t *model.Ticket) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(fm, &doc); err != nil {
		return err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	keys, vals, err := collectUnknownMappingEntries(doc.Content[0], nil)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if knownTicketFrontmatterKeys[key] {
			continue
		}
		if t.UnknownFrontmatter == nil {
			t.UnknownFrontmatter = map[string]yaml.Node{}
		}
		v, err := detachYAMLNode(vals[key], nil)
		if err != nil {
			return fmt.Errorf("unknown frontmatter key %q: %w", key, err)
		}
		t.UnknownFrontmatter[key] = *v
	}
	return nil
}

// isYAMLMergeKey reports whether k is a plain `<<` merge key (a quoted "<<" is a literal string key).
func isYAMLMergeKey(k *yaml.Node) bool {
	return k.Kind == yaml.ScalarNode && k.Tag == "!!merge"
}

// derefYAMLNode follows an alias to its target, refusing dangling aliases.
func derefYAMLNode(n *yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.AliasNode {
		if n.Alias == nil {
			return nil, errors.New("dangling alias")
		}
		return n.Alias, nil
	}
	return n, nil
}

// collectUnknownMappingEntries resolves the effective top-level key/value pairs of mapping m under
// YAML merge-key rules: explicit keys always win over merged keys regardless of order; a `<<` mapping
// (direct or via an alias) supplies fallback keys; in a `<<` sequence earlier mappings win over later
// ones. Merge keys nested in merged mappings resolve recursively. active guards against merge cycles.
func collectUnknownMappingEntries(m *yaml.Node, active []*yaml.Node) ([]string, map[string]*yaml.Node, error) {
	if slices.Contains(active, m) {
		return nil, nil, errors.New("recursive merge key")
	}
	active = append(active, m)
	var keys []string
	vals := map[string]*yaml.Node{}
	put := func(key string, v *yaml.Node, explicit bool) {
		if _, ok := vals[key]; !ok {
			keys = append(keys, key)
		} else if !explicit {
			return
		}
		vals[key] = v
	}
	// Pass 1: explicit (non-merge) keys.
	for i := 0; i+1 < len(m.Content); i += 2 {
		if isYAMLMergeKey(m.Content[i]) {
			continue
		}
		put(m.Content[i].Value, m.Content[i+1], true)
	}
	// Pass 2: merge keys, in document order, filling only keys not already set.
	for i := 0; i+1 < len(m.Content); i += 2 {
		if !isYAMLMergeKey(m.Content[i]) {
			continue
		}
		src, err := derefYAMLNode(m.Content[i+1])
		if err != nil {
			return nil, nil, err
		}
		var sources []*yaml.Node
		switch src.Kind {
		case yaml.MappingNode:
			sources = []*yaml.Node{src}
		case yaml.SequenceNode:
			for _, item := range src.Content {
				mi, err := derefYAMLNode(item)
				if err != nil {
					return nil, nil, err
				}
				if mi.Kind != yaml.MappingNode {
					return nil, nil, errors.New("merge sequence element is not a mapping")
				}
				sources = append(sources, mi)
			}
		default:
			return nil, nil, errors.New("merge value is not a mapping or sequence of mappings")
		}
		for _, s := range sources {
			sk, sv, err := collectUnknownMappingEntries(s, active)
			if err != nil {
				return nil, nil, err
			}
			for _, key := range sk {
				put(key, sv[key], false)
			}
		}
	}
	return keys, vals, nil
}

// detachYAMLNode returns a deep copy of n with every alias expanded in place and every anchor removed.
// A preserved value therefore never refers to an anchor on a known field (anchors are not re-emitted
// for known fields), so the rewritten document cannot contain a dangling alias. Recursive aliases are
// refused rather than expanded forever.
func detachYAMLNode(n *yaml.Node, active []*yaml.Node) (*yaml.Node, error) {
	if n.Kind == yaml.AliasNode {
		if n.Alias == nil {
			return nil, errors.New("dangling alias")
		}
		if slices.Contains(active, n.Alias) {
			return nil, errors.New("recursive alias")
		}
		return detachYAMLNode(n.Alias, append(active, n.Alias))
	}
	c := *n
	c.Anchor = ""
	c.Alias = nil
	c.Content = nil
	for _, child := range n.Content {
		d, err := detachYAMLNode(child, active)
		if err != nil {
			return nil, err
		}
		c.Content = append(c.Content, d)
	}
	return &c, nil
}

// marshalTicketFrontmatter renders the modeled fields canonically, then appends preserved unknown
// keys (sorted). Known fields always come from the typed model, never from UnknownFrontmatter.
func marshalTicketFrontmatter(t model.Ticket) ([]byte, error) {
	fm, err := yaml.Marshal(t)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(t.UnknownFrontmatter))
	for k := range t.UnknownFrontmatter {
		if !knownTicketFrontmatterKeys[k] {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return fm, nil
	}
	sort.Strings(keys)
	var doc yaml.Node
	if err := yaml.Unmarshal(fm, &doc); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("ticket frontmatter is not a mapping")
	}
	m := doc.Content[0]
	for _, k := range keys {
		v := t.UnknownFrontmatter[k]
		keyNode := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}
		if k == "<<" {
			// A plain << would re-read as a merge key; quote it so it stays a literal key.
			keyNode.Style = yaml.DoubleQuotedStyle
		}
		m.Content = append(m.Content, keyNode, &v)
	}
	return yaml.Marshal(&doc)
}

func marshalTicketMarkdown(t model.Ticket) ([]byte, error) {
	fm, err := marshalTicketFrontmatter(t)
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
	return parseTicketMarkdown(path, raw)
}

func parseTicketMarkdown(path string, raw []byte) (model.Ticket, error) {
	fm, body, err := splitFrontmatter(raw)
	if err != nil {
		return model.Ticket{}, fmt.Errorf("%s: %w", path, err)
	}
	var t model.Ticket
	if err := yaml.Unmarshal(fm, &t); err != nil {
		return model.Ticket{}, fmt.Errorf("%s: parse frontmatter: %w", path, err)
	}
	if err := captureUnknownFrontmatter(fm, &t); err != nil {
		return model.Ticket{}, fmt.Errorf("%s: parse frontmatter: %w", path, err)
	}
	t.Body = body
	return t, nil
}

func marshalCommentMarkdown(c model.Comment) ([]byte, error) {
	fm, err := marshalYAMLPreserving(c, c.UnknownYAML)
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
	unknown, err := unknownTopLevelYAML(fm, yamlKnownKeys(model.Comment{}))
	if err != nil {
		return model.Comment{}, fmt.Errorf("%s: parse frontmatter: %w", path, err)
	}
	c.UnknownYAML = unknown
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

// markdownWriteFault runs before each canonical Markdown write (ticket.md or a comment file).
// Tests replace it to simulate a failed Markdown write after the record files were written.
var markdownWriteFault = func(string) error { return nil }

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

// Human request records: request.yaml beside ticket.md, and responses/<ULID>.yaml beside comments/.
// Records are written once, before the Markdown they belong to, and are never rewritten or deleted.
const (
	requestRecordName = "request.yaml"
	responsesDirName  = "responses"
)

// writeRequestRecordOnce writes ticketDir/request.yaml. It refuses to overwrite an existing record.
func writeRequestRecordOnce(ticketDir string, req model.HumanRequest) error {
	if err := model.ValidateRequestType(req.Type); err != nil {
		return err
	}
	path := filepath.Join(ticketDir, requestRecordName)
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("request record already exists: %s", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := yaml.Marshal(req)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0o644)
}

// writeResponseRecordOnce writes ticketDir/responses/<ulid>.yaml. It refuses to overwrite.
func writeResponseRecordOnce(ticketDir, ulidStr string, resp model.RequestResponse) error {
	dir := filepath.Join(ticketDir, responsesDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create responses dir: %w", err)
	}
	path := filepath.Join(dir, ulidStr+".yaml")
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("response record already exists: %s", path)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := yaml.Marshal(resp)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data, 0o644)
}

// readResponseRecord reads ticketDir/responses/<ulid>.yaml, or returns nil when absent.
func readResponseRecord(ticketDir, ulidStr string) (*model.RequestResponse, error) {
	path := filepath.Join(ticketDir, responsesDirName, ulidStr+".yaml")
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var resp model.RequestResponse
	if err := yaml.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("%s: parse response record: %w", path, err)
	}
	return &resp, nil
}

// splitCommentFileName splits "<timestamp>-<comment ID>-<ULID>.md" into comment ID and ULID.
func splitCommentFileName(name string) (commentID, ulidStr string, ok bool) {
	parts := strings.SplitN(name, "-", 3)
	if len(parts) != 3 {
		return "", "", false
	}
	ulidStr = strings.TrimSuffix(parts[2], ".md")
	if ulidStr == "" || ulidStr == parts[2] {
		return "", "", false
	}
	return parts[1], ulidStr, true
}

// attachRequestRecord sets t.Request from ticketDir/request.yaml when present. LatestOutcome is
// derived from comment file names alone: the response record of the comment with the highest
// comment sequence number. Creation times are never compared.
func attachRequestRecord(ticketDir string, t *model.Ticket) error {
	t.Request = nil
	raw, err := os.ReadFile(filepath.Join(ticketDir, requestRecordName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var req model.HumanRequest
	if err := yaml.Unmarshal(raw, &req); err != nil {
		return fmt.Errorf("%s: parse request record: %w", filepath.Join(ticketDir, requestRecordName), err)
	}

	entries, err := os.ReadDir(filepath.Join(ticketDir, "comments"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	bestSeq := -1
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		commentID, ulidStr, ok := splitCommentFileName(e.Name())
		if !ok {
			continue
		}
		// Parse the record before deciding whether it supplies latest_outcome, so a malformed
		// response is a read error on every path, as GetTicket reports it.
		resp, err := readResponseRecord(ticketDir, ulidStr)
		if err != nil {
			return err
		}
		seq, ok := model.ParseCommentSeq(commentID)
		if resp == nil || !ok || seq <= bestSeq {
			continue
		}
		bestSeq = seq
		req.LatestOutcome = resp.Outcome
	}
	t.Request = &req
	return nil
}

// attachResponseRecord sets c.Response from responses/<ULID>.yaml, where the ULID comes from the
// file the comment was read from. A file name without a ULID gets no record.
func attachResponseRecord(commentPath string, c *model.Comment) error {
	c.Response = nil
	_, ulidStr, ok := splitCommentFileName(filepath.Base(commentPath))
	if !ok {
		return nil
	}
	ticketDir := filepath.Dir(filepath.Dir(commentPath))
	resp, err := readResponseRecord(ticketDir, ulidStr)
	if err != nil {
		return err
	}
	c.Response = resp
	return nil
}

// ValidateDefectVerification rejects a record missing any field that makes it an attestation.
func ValidateDefectVerification(rec model.DefectVerification) error {
	switch {
	case strings.TrimSpace(rec.ExpectedBehavior) == "":
		return errors.New("expected_behavior is missing")
	case strings.TrimSpace(rec.Reproduction) == "":
		return errors.New("reproduction is missing")
	case strings.TrimSpace(rec.VerifiedBy) == "":
		return errors.New("verified_by is missing")
	case rec.VerifiedAt.IsZero():
		return errors.New("verified_at is missing")
	}
	return nil
}

// subscriptionsFileName is the canonical lifecycle subscription sidecar beside ticket.md (TG-D12).
const subscriptionsFileName = "subscriptions.yaml"

type subscriptionsFile struct {
	Subscriptions []model.LifecycleSubscription `yaml:"subscriptions"`
}

// readSubscriptionsRecord reads <ticketDir>/subscriptions.yaml sorted by project. A missing file
// yields nil; malformed YAML is an error.
func readSubscriptionsRecord(ticketDir string) ([]model.LifecycleSubscription, error) {
	raw, err := os.ReadFile(filepath.Join(ticketDir, subscriptionsFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", subscriptionsFileName, err)
	}
	var f subscriptionsFile
	if err := yaml.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("parse %s: %w", subscriptionsFileName, err)
	}
	subs := f.Subscriptions
	sort.SliceStable(subs, func(i, j int) bool { return subs[i].Project < subs[j].Project })
	if len(subs) == 0 {
		return nil, nil
	}
	return subs, nil
}

// writeSubscriptionsRecord atomically replaces <ticketDir>/subscriptions.yaml, removing it when empty.
func writeSubscriptionsRecord(ticketDir string, subs []model.LifecycleSubscription) error {
	path := filepath.Join(ticketDir, subscriptionsFileName)
	// Keys this binary does not model survive the rewrite; a malformed existing file fails closed.
	unknown, err := unknownTopLevelYAMLFile(path, yamlKnownKeys(subscriptionsFile{}))
	if err != nil {
		return err
	}
	if len(subs) == 0 && len(unknown) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove %s: %w", subscriptionsFileName, err)
		}
		return nil
	}
	data, err := marshalYAMLPreserving(subscriptionsFile{Subscriptions: subs}, unknown)
	if err != nil {
		return fmt.Errorf("marshal %s: %w", subscriptionsFileName, err)
	}
	return writeFileAtomic(path, data, 0o644)
}

// subscriptionTicketLocked resolves id (canonical, slugged or moved-from alias) to its current
// ticket directory and ticket.md. Callers must hold s.mu. Orphan directories without ticket.md fail.
func (s *MarkdownStore) subscriptionTicketLocked(id string) (string, model.Ticket, error) {
	parsed, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return "", model.Ticket{}, err
	}
	dir, err := s.findTicketDirLocked(parsed)
	if err != nil {
		return "", model.Ticket{}, err
	}
	t, err := readTicketMarkdown(filepath.Join(dir, "ticket.md"))
	if err != nil {
		return "", model.Ticket{}, err
	}
	return dir, t, nil
}

// ListLifecycleSubscriptions returns the current canonical ID and the lifecycle subscriptions on a ticket.
func (s *MarkdownStore) ListLifecycleSubscriptions(id string) (string, []model.LifecycleSubscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, t, err := s.subscriptionTicketLocked(id)
	if err != nil {
		return "", nil, err
	}
	subs, err := readSubscriptionsRecord(dir)
	if err != nil {
		return "", nil, err
	}
	return t.ID, subs, nil
}

// SetLifecycleSubscription upserts the subscription for sub.Project on a ticket, preserving
// CreatedAt on update. ticket.md and depends_on are never modified.
func (s *MarkdownStore) SetLifecycleSubscription(id string, sub model.LifecycleSubscription) (string, model.LifecycleSubscription, error) {
	sub.Project = strings.ToLower(strings.TrimSpace(sub.Project))
	if sub.Project == "" || sub.Project == model.InboxProject {
		return "", model.LifecycleSubscription{}, fmt.Errorf("subscriber project %q cannot subscribe", sub.Project)
	}
	trans, err := model.NormalizeLifecycleTransitions(sub.Transitions)
	if err != nil {
		return "", model.LifecycleSubscription{}, err
	}
	sub.Transitions = trans
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, t, err := s.subscriptionTicketLocked(id)
	if err != nil {
		return "", model.LifecycleSubscription{}, err
	}
	subs, err := readSubscriptionsRecord(dir)
	if err != nil {
		return "", model.LifecycleSubscription{}, err
	}
	now := time.Now().UTC()
	sub.CreatedAt = now
	sub.UpdatedAt = now
	found := false
	for i := range subs {
		if subs[i].Project == sub.Project {
			sub.CreatedAt = subs[i].CreatedAt
			subs[i] = sub
			found = true
			break
		}
	}
	if !found {
		subs = append(subs, sub)
	}
	if err := writeSubscriptionsRecord(dir, subs); err != nil {
		return "", model.LifecycleSubscription{}, err
	}
	return t.ID, sub, nil
}

// RemoveLifecycleSubscription removes the subscription for project if present. It is idempotent.
func (s *MarkdownStore) RemoveLifecycleSubscription(id, project string) (string, bool, error) {
	project = strings.ToLower(strings.TrimSpace(project))
	s.mu.Lock()
	defer s.mu.Unlock()
	dir, t, err := s.subscriptionTicketLocked(id)
	if err != nil {
		return "", false, err
	}
	subs, err := readSubscriptionsRecord(dir)
	if err != nil {
		return "", false, err
	}
	kept := subs[:0:0]
	for _, sub := range subs {
		if sub.Project != project {
			kept = append(kept, sub)
		}
	}
	if len(kept) == len(subs) {
		return t.ID, false, nil
	}
	if err := writeSubscriptionsRecord(dir, kept); err != nil {
		return "", false, err
	}
	return t.ID, true, nil
}

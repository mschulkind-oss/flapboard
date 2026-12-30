package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"gopkg.in/yaml.v3"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

const (
	trustHistoryDir = "trust-history"
	trustHistoryTS  = "20060102T150405Z"
)

// ErrTrustUnchanged reports a trust change that would not change the current trust level.
var ErrTrustUnchanged = errors.New("trust unchanged")

// ChangeTicketTrust records one trust change on a ticket. It writes the immutable history file
// before it rewrites the ticket's trust field, and removes the history file if that rewrite fails.
func (s *MarkdownStore) ChangeTicketTrust(id string, req model.TrustChange) (model.Ticket, model.TrustChange, error) {
	canonical, _, _, err := model.ParseTicketID(id)
	if err != nil {
		return model.Ticket{}, model.TrustChange{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return model.Ticket{}, model.TrustChange{}, err
	}
	ticketPath := filepath.Join(dir, "ticket.md")
	t, err := readTicketMarkdown(ticketPath)
	if err != nil {
		return model.Ticket{}, model.TrustChange{}, err
	}
	if err := attachRequestRecord(dir, &t); err != nil {
		return model.Ticket{}, model.TrustChange{}, err
	}
	rec, err := buildTrustChange(t, nil, req)
	if err != nil {
		return model.Ticket{}, model.TrustChange{}, err
	}
	path, err := writeTrustChangeOnce(dir, rec)
	if err != nil {
		return model.Ticket{}, model.TrustChange{}, err
	}
	fail := func(err error) (model.Ticket, model.TrustChange, error) {
		_ = os.Remove(path)
		return model.Ticket{}, model.TrustChange{}, err
	}
	t.Trust = rec.NewTrust
	t.UpdatedAt = rec.ChangedAt.Truncate(time.Second)
	data, err := marshalTicketMarkdown(t)
	if err != nil {
		return fail(err)
	}
	if err := markdownWriteFault(ticketPath); err != nil {
		return fail(err)
	}
	if err := writeFileAtomic(ticketPath, data, 0o644); err != nil {
		return fail(err)
	}
	if err := attachRequestRecord(dir, &t); err != nil {
		return model.Ticket{}, model.TrustChange{}, err
	}
	return t, rec, nil
}

// ChangeCommentTrust records one trust change on a comment. Only the comment file's trust field
// changes; ticket.md is left untouched.
func (s *MarkdownStore) ChangeCommentTrust(ticketID, commentID string, req model.TrustChange) (model.Ticket, model.Comment, model.TrustChange, error) {
	canonical, _, _, err := model.ParseTicketID(ticketID)
	if err != nil {
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, err
	}
	wantID := model.NormalizeCommentID(commentID)
	if wantID == "" {
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, fmt.Errorf("%w: comment ID is required", ErrNotFound)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	dir, err := s.findTicketDirLocked(canonical)
	if err != nil {
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, err
	}
	t, err := readTicketMarkdown(filepath.Join(dir, "ticket.md"))
	if err != nil {
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, err
	}
	if err := attachRequestRecord(dir, &t); err != nil {
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, err
	}
	cPath, c, err := findCommentLocked(dir, wantID)
	if err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return model.Ticket{}, model.Comment{}, model.TrustChange{}, fmt.Errorf("%w: comment %q on %s", ErrNotFound, commentID, t.ID)
		}
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, err
	}
	if err := attachResponseRecord(cPath, &c); err != nil {
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, err
	}
	rec, err := buildTrustChange(t, &c, req)
	if err != nil {
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, err
	}
	path, err := writeTrustChangeOnce(dir, rec)
	if err != nil {
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, err
	}
	c.Trust = rec.NewTrust
	data, err := marshalCommentMarkdown(c)
	if err == nil {
		err = markdownWriteFault(cPath)
	}
	if err == nil {
		err = writeFileAtomic(cPath, data, 0o644)
	}
	if err != nil {
		_ = os.Remove(path)
		return model.Ticket{}, model.Comment{}, model.TrustChange{}, err
	}
	return t, c, rec, nil
}

// ListTrustHistory returns the canonical trust-change records for a ticket, oldest first.
func (s *MarkdownStore) ListTrustHistory(id string) ([]model.TrustChange, error) {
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
	return readTrustHistory(dir)
}

// buildTrustChange fills the immutable canonical fields from the current item state.
func buildTrustChange(t model.Ticket, c *model.Comment, req model.TrustChange) (model.TrustChange, error) {
	newTrust, err := model.NormalizeTrust(req.NewTrust)
	if err != nil {
		return model.TrustChange{}, err
	}
	changedAt := req.ChangedAt.UTC()
	if req.ChangedAt.IsZero() {
		changedAt = time.Now().UTC()
	}
	rec := model.TrustChange{
		ID:         ulid.Make().String(),
		TicketID:   t.ID,
		TargetKind: model.TrustTargetTicket,
		OldTrust:   t.EffectiveTrust(),
		NewTrust:   newTrust,
		SourceRef:  DeriveTrustSourceRef(t, nil),
		Provenance: t.Provenance,
		ActorKind:  req.ActorKind,
		Actor:      req.Actor,
		RuleID:     req.RuleID,
		Reason:     strings.TrimSpace(req.Reason),
		ChangedAt:  changedAt,
	}
	if c != nil {
		rec.TargetKind = model.TrustTargetComment
		rec.CommentID = model.NormalizeCommentID(c.ID)
		rec.OldTrust = c.EffectiveTrust()
		rec.Provenance = c.Provenance
		rec.SourceRef = DeriveTrustSourceRef(t, c)
	}
	if rec.OldTrust == rec.NewTrust {
		return model.TrustChange{}, ErrTrustUnchanged
	}
	if err := model.ValidateTrustChange(rec); err != nil {
		return model.TrustChange{}, err
	}
	return rec, nil
}

// DeriveTrustSourceRef returns the canonical source reference for a trust change. A comment
// target prefers its own reference, then the ticket's; a ticket target uses the ticket's.
func DeriveTrustSourceRef(t model.Ticket, c *model.Comment) string {
	ticketRef := t.SourceRef
	if ticketRef == "" && t.ExternalRef != nil && t.ExternalRef.Key != "" {
		ticketRef = t.ExternalRef.Key
		if t.ExternalRef.Adapter != "" {
			ticketRef = t.ExternalRef.Adapter + ":" + ticketRef
		}
	}
	if c == nil {
		return ticketRef
	}
	for _, ref := range []string{c.SourceRef, c.ExternalURL, ticketRef} {
		if ref != "" {
			return ref
		}
	}
	return ""
}

// writeTrustChangeOnce creates <ticket-dir>/trust-history/<ts>-<ULID>.md and refuses to overwrite.
func writeTrustChangeOnce(ticketDir string, rec model.TrustChange) (string, error) {
	dir := filepath.Join(ticketDir, trustHistoryDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, rec.ChangedAt.UTC().Format(trustHistoryTS)+"-"+rec.ID+".md")
	if _, err := os.Stat(path); err == nil {
		return "", fmt.Errorf("trust history %s already exists", filepath.Base(path))
	}
	fm, err := yaml.Marshal(rec)
	if err != nil {
		return "", err
	}
	data := append([]byte("---\n"), fm...)
	data = append(data, []byte("---\n")...)
	if err := writeFileAtomic(path, data, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// readTrustHistory reads every trust-history file under a ticket directory. It fails closed on a
// malformed file and returns nil when no history exists.
func readTrustHistory(ticketDir string) ([]model.TrustChange, error) {
	dir := filepath.Join(ticketDir, trustHistoryDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []model.TrustChange
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".md") || strings.HasPrefix(name, ".") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		fm, _, err := splitFrontmatter(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		var rec model.TrustChange
		if err := yaml.Unmarshal(fm, &rec); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if !strings.HasSuffix(strings.TrimSuffix(name, ".md"), "-"+rec.ID) {
			return nil, fmt.Errorf("%s: filename does not match id %s", name, rec.ID)
		}
		if err := model.ValidateTrustChange(rec); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out = append(out, rec)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ChangedAt.Equal(out[j].ChangedAt) {
			return out[i].ChangedAt.Before(out[j].ChangedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// findCommentLocked requires s.mu. It returns the comment file path and parsed comment for wantID.
func findCommentLocked(ticketDir, wantID string) (string, model.Comment, error) {
	commentsDir := filepath.Join(ticketDir, "comments")
	entries, err := os.ReadDir(commentsDir)
	if err != nil {
		return "", model.Comment{}, err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		cPath := filepath.Join(commentsDir, e.Name())
		c, err := readCommentMarkdown(cPath)
		if err != nil {
			return "", model.Comment{}, err
		}
		if model.NormalizeCommentID(c.ID) == wantID {
			return cPath, c, nil
		}
	}
	return "", model.Comment{}, ErrNotFound
}

package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"gopkg.in/yaml.v3"
)

// TestGetProjectRejectsTraversalSlugs proves a hostile slug never resolves a project.yaml outside
// the store root, even when such a file exists there.
func TestGetProjectRejectsTraversalSlugs(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "store")
	st, err := NewMarkdownStore(root)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "evil")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "project.yaml"), []byte("slug: evil\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"../evil", "../../evil", "a/../../evil", "/etc", "", ".."} {
		if _, err := st.GetProject(slug); err == nil {
			t.Fatalf("GetProject(%q) succeeded; want rejection", slug)
		}
	}
}

// TestUpdateTicketWithJudgmentsDetectsInPlaceMutation proves a change made through a shared slice
// is still persisted: a shallow copy comparison would miss it.
func TestUpdateTicketWithJudgmentsDetectsInPlaceMutation(t *testing.T) {
	st, _, tk := newJudgmentStore(t)
	if _, err := st.UpdateTicket(tk.ID, func(dst *model.Ticket) error {
		dst.Labels = []string{"alpha"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got, _, err := st.UpdateTicketWithJudgments(tk.ID, func(ticket *model.Ticket, _ *[]model.JudgmentRequest) error {
		ticket.Labels[0] = "beta" // in-place: shares backing array with the original copy
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Labels[0] != "beta" {
		t.Fatalf("returned labels %v; want beta", got.Labels)
	}
	again, _, err := st.GetTicket(tk.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Labels) != 1 || again.Labels[0] != "beta" {
		t.Fatalf("persisted labels %v; in-place mutation was dropped", again.Labels)
	}
}

// TestUpdateTicketWithJudgmentsRollbackRemovesNewSidecar proves a failed ticket write removes a
// judgment sidecar the transaction created, instead of leaving an empty list behind.
func TestUpdateTicketWithJudgmentsRollbackRemovesNewSidecar(t *testing.T) {
	st, dir, tk := newJudgmentStore(t)
	failMarkdownWrites(t)
	_, _, err := st.UpdateTicketWithJudgments(tk.ID, func(ticket *model.Ticket, recs *[]model.JudgmentRequest) error {
		ticket.Title = "changed"
		*recs = append(*recs, newJudgmentRequest("new", time.Now().UTC()))
		return nil
	})
	if err == nil {
		t.Fatal("want injected ticket write failure")
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "tillr", "*", judgmentRequestsFile))
	if len(matches) != 0 {
		t.Fatalf("rollback left sidecar behind: %v", matches)
	}
}

// TestMoveTicketRollsBackOnMidMoveFailure fails the staged comment rewrite after ticket.md was
// already rewritten. The source ticket must be byte-identical afterwards and must not move.
func TestMoveTicketRollsBackOnMidMoveFailure(t *testing.T) {
	st, dir, tk := newJudgmentStore(t)
	if _, _, err := st.AddComment(tk.ID, "alice", "hello", ""); err != nil {
		t.Fatal(err)
	}
	ticketPath := filepath.Join(dir, "tillr", tk.DisplayID(), "ticket.md")
	before, err := os.ReadFile(ticketPath)
	if err != nil {
		t.Fatal(err)
	}
	prev := markdownWriteFault
	markdownWriteFault = func(path string) error {
		if strings.Contains(path, "comments") {
			return errors.New("injected comment write failure")
		}
		return nil
	}
	t.Cleanup(func() { markdownWriteFault = prev })
	if _, _, _, err := st.MoveTicket(tk.ID, "polyclav"); err == nil {
		t.Fatal("want move failure on comment write")
	}
	if _, err := os.Stat(filepath.Join(dir, "tillr", tk.DisplayID())); err != nil {
		t.Fatalf("source directory moved despite failure: %v", err)
	}
	after, err := os.ReadFile(ticketPath)
	if err != nil {
		t.Fatalf("source ticket moved despite failure: %v", err)
	}
	if string(after) != string(before) {
		t.Fatalf("ticket.md not restored after failed move:\n%s\n--- want ---\n%s", after, before)
	}
}

// TestMoveTicketRejectsUnreadableCommentsDir proves a comments path that exists but cannot be
// listed fails the move instead of being silently treated as "no comments".
func TestMoveTicketRejectsUnreadableCommentsDir(t *testing.T) {
	st, dir, tk := newJudgmentStore(t)
	commentsDir := filepath.Join(dir, "tillr", tk.DisplayID(), "comments")
	if err := os.WriteFile(commentsDir, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.MoveTicket(tk.ID, "polyclav"); err == nil {
		t.Fatal("want error when comments is not a directory")
	} else if errors.Is(err, ErrNotFound) {
		t.Fatalf("unexpected not-found error: %v", err)
	}
}

// TestUnknownYAMLRoundTrip is table-driven: every sidecar and canonical YAML file keeps a key this
// binary does not model across one ordinary read-modify-write.
func TestUnknownYAMLRoundTrip(t *testing.T) {
	const extra = "future_field:\n  n: 1\n  tags: [a, b]\n"
	cases := []struct {
		name   string
		setup  func(t *testing.T, st *MarkdownStore, dir string) string // returns file to inject into
		mutate func(t *testing.T, st *MarkdownStore, path string) error
		inject func(t *testing.T, path, extra string)
	}{
		{
			name: "project.yaml",
			setup: func(t *testing.T, st *MarkdownStore, dir string) string {
				if _, err := st.AdoptProject(model.Project{Slug: "rt", DisplayName: "rt"}); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(dir, "rt", "project.yaml")
			},
			mutate: func(t *testing.T, st *MarkdownStore, _ string) error {
				_, err := st.UpdateProject("rt", func(p *model.Project) error { p.Description = "d"; return nil })
				return err
			},
			inject: appendYAML,
		},
		{
			name: "comment",
			setup: func(t *testing.T, st *MarkdownStore, dir string) string {
				if _, err := st.AdoptProject(model.Project{Slug: "tillr", DisplayName: "tillr"}); err != nil {
					t.Fatal(err)
				}
				tk, err := st.CreateTicket(model.Ticket{Project: "tillr", Kind: "task", Title: "c", Reporter: "a"})
				if err != nil {
					t.Fatal(err)
				}
				_, c, err := st.AddComment(tk.ID, "alice", "hi", "")
				if err != nil {
					t.Fatal(err)
				}
				return filepath.Join(dir, "tillr", tk.DisplayID(), "comments", findCommentFile(t, dir, c.ID))
			},
			mutate: func(t *testing.T, st *MarkdownStore, path string) error {
				c, err := readCommentMarkdown(path)
				if err != nil {
					return err
				}
				_, _, _, err = st.ChangeCommentTrust(c.TicketID, c.ID, model.TrustChange{
					NewTrust:  model.TrustPeer,
					ActorKind: model.TrustActorHuman,
					Actor:     "human:cookie",
					Reason:    "reviewed the source",
				})
				return err
			},
			inject: injectTicketFrontmatterLike,
		},
		{
			name: "policy proposal",
			setup: func(t *testing.T, st *MarkdownStore, dir string) string {
				p, err := st.CreatePolicyProposal(model.PolicyProposal{Title: "p", ProposedBy: "a", Status: "pending"})
				if err != nil {
					t.Fatal(err)
				}
				return filepath.Join(st.proposalsDir(), p.ID+".yaml")
			},
			mutate: func(t *testing.T, st *MarkdownStore, path string) error {
				_, err := st.UpdatePolicyProposal(strings.TrimSuffix(filepath.Base(path), ".yaml"), func(p *model.PolicyProposal) error { p.Title = "p2"; return nil })
				return err
			},
			inject: appendYAML,
		},
		{
			name: "bridge outbox",
			setup: func(t *testing.T, st *MarkdownStore, dir string) string {
				b, err := st.CreateBridgeOutboxItem(model.BridgeOutboxItem{Bridge: "family", Direction: model.BridgeDirectionPush, PayloadHash: "sha256:x"})
				if err != nil {
					t.Fatal(err)
				}
				return filepath.Join(st.outboxDir(), b.ID+".yaml")
			},
			mutate: func(t *testing.T, st *MarkdownStore, path string) error {
				_, err := st.UpdateBridgeOutboxItem(strings.TrimSuffix(filepath.Base(path), ".yaml"), func(b *model.BridgeOutboxItem) error { b.LastError = "e"; return nil })
				return err
			},
			inject: appendYAML,
		},
		{
			name: "pr action",
			setup: func(t *testing.T, st *MarkdownStore, dir string) string {
				a, err := st.CreatePRAction(model.PRAction{TicketID: "PROJ-10", Type: model.PRActionMerge, HeadSHA: "sha-1", MergeMethod: "squash"})
				if err != nil {
					t.Fatal(err)
				}
				return filepath.Join(st.prActionsPath(), a.ID+".yaml")
			},
			mutate: func(t *testing.T, st *MarkdownStore, path string) error {
				_, err := st.UpdatePRAction(strings.TrimSuffix(filepath.Base(path), ".yaml"), func(a *model.PRAction) error { a.Error = "e"; return nil })
				return err
			},
			inject: appendYAML,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			st, err := NewMarkdownStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			path := tc.setup(t, st, dir)
			tc.inject(t, path, extra)
			if err := tc.mutate(t, st, path); err != nil {
				t.Fatalf("mutate: %v", err)
			}
			assertFutureField(t, path)
		})
	}
}

// TestUnknownYAMLInvalidAndTraversalInputsFailClosed covers malformed sidecars and hostile IDs.
func TestUnknownYAMLInvalidAndTraversalInputsFailClosed(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreatePolicyProposal(model.PolicyProposal{Title: "p", ProposedBy: "a", Status: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(st.proposalsDir(), p.ID+".yaml")
	if err := os.WriteFile(path, []byte("id: PP-1\nstatus: [unterminated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdatePolicyProposal("PP-1", func(*model.PolicyProposal) error { return nil }); err == nil {
		t.Fatal("corrupt proposal YAML must fail, not be rewritten")
	}
	for _, bad := range []string{"../../escape", "PP-1/../../x"} {
		if _, err := st.UpdatePolicyProposal(bad, func(*model.PolicyProposal) error { return nil }); err == nil {
			t.Fatalf("UpdatePolicyProposal(%q) accepted a traversal ID", bad)
		}
	}
}

// TestSubscriptionsPreserveUnknownKeys proves a rewrite keeps unknown keys in subscriptions.yaml.
func TestSubscriptionsPreserveUnknownKeys(t *testing.T) {
	ticketDir := t.TempDir()
	path := filepath.Join(ticketDir, subscriptionsFileName)
	if err := os.WriteFile(path, []byte("subscriptions: []\nfuture_field:\n  n: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeSubscriptionsRecord(ticketDir, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("empty write removed a file holding unknown keys: %v", err)
	}
	if !strings.Contains(string(raw), "future_field") {
		t.Fatalf("unknown key lost:\n%s", raw)
	}
	if err := os.WriteFile(path, []byte("subscriptions: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeSubscriptionsRecord(ticketDir, nil); err == nil {
		t.Fatal("malformed subscriptions.yaml must fail closed")
	}
}

func appendYAML(t *testing.T, path, extra string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(raw, []byte(extra)...), 0o644); err != nil {
		t.Fatal(err)
	}
}

func injectTicketFrontmatterLike(t *testing.T, path, extra string) {
	t.Helper()
	injectTicketFrontmatter(t, path, extra)
}

// findCommentFile returns the basename of the comment file carrying comment ID id.
func findCommentFile(t *testing.T, root, id string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(root, "tillr", "*", "comments", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range matches {
		c, err := readCommentMarkdown(m)
		if err == nil && c.ID == id {
			return filepath.Base(m)
		}
	}
	t.Fatalf("no comment file for %s", id)
	return ""
}

func assertFutureField(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	if i := strings.Index(body, "---\n"); i == 0 {
		// Comment frontmatter: parse the block between the delimiters.
		fm, _, err := splitFrontmatter(raw)
		if err != nil {
			t.Fatal(err)
		}
		raw = fm
	}
	var m map[string]any
	if err := yaml.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	ff, ok := m["future_field"].(map[string]any)
	if !ok || ff["n"] != 1 {
		t.Fatalf("%s lost future_field: %s", path, raw)
	}
}

// TestChangeCommentTrustPropagatesCommentReadErrors proves a broken comments/ directory or a
// malformed comment is reported as itself, not masked as "comment not found".
func TestChangeCommentTrustPropagatesCommentReadErrors(t *testing.T) {
	st, dir, tk := newJudgmentStore(t)
	commentsDir := filepath.Join(dir, "tillr", tk.DisplayID(), "comments")
	if err := os.RemoveAll(commentsDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(commentsDir, []byte("not a dir"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := st.ChangeCommentTrust(tk.ID, "c1", model.TrustChange{})
	if err == nil {
		t.Fatal("want error when comments is not a directory")
	}
	if errors.Is(err, ErrNotFound) {
		t.Fatalf("read error masked as not-found: %v", err)
	}
}

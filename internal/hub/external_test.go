package hub

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func newSyncHub(t *testing.T, prs bool) *Hub {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "flapboard.db")}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "proj", DisplayName: "proj"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateProject("proj", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{GitHub: &model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true, PullRequests: prs}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestAllowedKindsPRRequiresPullRequestSync(t *testing.T) {
	// "pr" is in model.DefaultKinds, so default projects allow it regardless of pull_requests sync.
	kDisabled := newSyncHub(t, false).AllowedKinds("proj")
	if !slices.Contains(kDisabled, "pr") || kDisabled[0] != "bug" {
		t.Fatalf("default kinds = %v, want pr included with bug first", kDisabled)
	}
	kEnabled := newSyncHub(t, true).AllowedKinds("proj")
	if !slices.Contains(kEnabled, "pr") || kEnabled[0] != "bug" {
		t.Fatalf("kinds = %v, want pr included with bug first", kEnabled)
	}

	// When a project configures custom kinds without "pr", pull_requests sync is required to append it.
	hCustomDisabled := newSyncHub(t, false)
	if _, err := hCustomDisabled.Store().UpdateProject("proj", func(p *model.Project) error {
		p.Kinds = []string{"bug"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if k := hCustomDisabled.AllowedKinds("proj"); slices.Contains(k, "pr") {
		t.Fatalf("custom kinds without pull_requests should not allow pr: %v", k)
	}
	hCustomEnabled := newSyncHub(t, true)
	if _, err := hCustomEnabled.Store().UpdateProject("proj", func(p *model.Project) error {
		p.Kinds = []string{"bug"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if k := hCustomEnabled.AllowedKinds("proj"); !slices.Contains(k, "pr") {
		t.Fatalf("custom kinds with pull_requests should allow pr: %v", k)
	}
}

func TestUpsertExternalTicketIdempotentAndKeepsLocalState(t *testing.T) {
	h := newSyncHub(t, true)
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	in := ExternalTicketInput{
		Project: "proj", Actor: "github-sync", Kind: "pr", Title: "Add thing", Body: "b",
		Ref:       model.ExternalRef{Adapter: "github", Key: "o/r#43", Kind: "pr", URL: "u"},
		Context:   map[string]string{"pr_head": "feat"},
		Status:    "resolved",
		CreatedAt: created,
	}
	tk, isNew, changed, err := h.UpsertExternalTicket(in)
	if err != nil || !isNew || !changed {
		t.Fatalf("first upsert: %+v new=%v changed=%v err=%v", tk, isNew, changed, err)
	}
	if tk.Kind != "pr" || tk.Status != "resolved" || !tk.CreatedAt.Equal(created) || tk.ExternalRef.Kind != "pr" {
		t.Fatalf("created ticket = %+v", tk)
	}

	// Local triage: reopen locally; poll must not clobber status, title or notes.
	st := "in_progress"
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Actor: "a/agent", Status: &st}); err != nil {
		t.Fatal(err)
	}
	again, isNew, changed, err := h.UpsertExternalTicket(in)
	if err != nil || isNew || changed {
		t.Fatalf("repeat upsert: new=%v changed=%v err=%v", isNew, changed, err)
	}
	if again.ID != tk.ID || again.Status != "in_progress" {
		t.Fatalf("repeat = %+v", again)
	}

	in.Title = "Renamed upstream"
	in.Context = map[string]string{"pr_head": "feat2"}
	upd, isNew, changed, err := h.UpsertExternalTicket(in)
	if err != nil || isNew || !changed {
		t.Fatalf("context change: new=%v changed=%v err=%v", isNew, changed, err)
	}
	if upd.Context["pr_head"] != "feat2" || upd.Title != "Add thing" || upd.Status != "in_progress" {
		t.Fatalf("updated = %+v", upd)
	}
	list, _ := h.ListTickets(index.ListFilter{Projects: []string{"proj"}})
	if len(list) != 1 {
		t.Fatalf("tickets = %d, want 1", len(list))
	}
}

func TestUpsertExternalTicketRejectsPRWhenDisabled(t *testing.T) {
	h := newSyncHub(t, false)
	// Restrict project kinds so "pr" is not allowed when pull_requests sync is disabled.
	if _, err := h.Store().UpdateProject("proj", func(p *model.Project) error {
		p.Kinds = []string{"bug"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: "proj", Actor: "github-sync", Kind: "pr", Title: "x",
		Ref: model.ExternalRef{Adapter: "github", Key: "o/r#1"},
	})
	if err == nil {
		t.Fatal("expected invalid kind error")
	}
}

func TestImportExternalCommentDedupAndDefaultInternal(t *testing.T) {
	h := newSyncHub(t, true)
	tk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: "proj", Actor: "github-sync", Title: "Bug",
		Ref: model.ExternalRef{Adapter: "github", Key: "o/r#1", Kind: "issue"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ci := ExternalCommentInput{Actor: "github-sync", Author: "github:octo", Body: "LGTM", ExternalID: "99", ExternalURL: "https://x/99"}
	c, created, err := h.ImportExternalComment(tk.ID, ci)
	if err != nil || !created {
		t.Fatalf("import: %+v created=%v err=%v", c, created, err)
	}
	if c.Visibility != "public" || c.ExternalState != "published" || c.ExternalID != "99" {
		t.Fatalf("imported = %+v", c)
	}
	c2, created, err := h.ImportExternalComment(tk.ID, ci)
	if err != nil || created || c2.ID != c.ID {
		t.Fatalf("duplicate import: %+v created=%v err=%v", c2, created, err)
	}
	// Identical short body with a different external id is a distinct comment.
	ci.ExternalID = "100"
	if _, created, err := h.ImportExternalComment(tk.ID, ci); err != nil || !created {
		t.Fatalf("second LGTM: created=%v err=%v", created, err)
	}

	_, local, _, err := h.AddComment(tk.ID, AddCommentInput{Actor: "proj/agent", Body: "triage note"})
	if err != nil {
		t.Fatal(err)
	}
	if local.Visibility != "internal" || local.EffectiveVisibility() != "internal" {
		t.Fatalf("local comment on GitHub ticket visibility = %q", local.Visibility)
	}
	_, comments, err := h.GetTicket(tk.ID, "")
	if err != nil || len(comments) != 3 {
		t.Fatalf("comments = %d err=%v", len(comments), err)
	}
	if comments[0].ExternalURL != "https://x/99" {
		t.Fatalf("external_url lost via index: %+v", comments[0])
	}
}

func TestRefreshExternalTicketHeadSHAChangeStalesPRActionsAndEmitsReason(t *testing.T) {
	h := newSyncHub(t, true)
	tk, created, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: "proj",
		Actor:   "github-sync",
		Kind:    "pr",
		Title:   "PR #1",
		Ref: model.ExternalRef{
			Adapter:   "github",
			Key:       "o/r#1",
			Kind:      "pr",
			State:     "open",
			HeadSHA:   "sha-1",
			CISHA:     "sha-1",
			Direction: model.PRDirectionOutgoing,
		},
	})
	if err != nil || !created {
		t.Fatalf("create PR ticket: created=%v err=%v", created, err)
	}

	pinned, err := h.Store().CreatePRAction(model.PRAction{
		TicketID:    tk.ID,
		Type:        model.PRActionReview,
		HeadSHA:     "sha-1",
		ReviewEvent: "APPROVE",
		CreatedBy:   "proj/agent",
	})
	if err != nil {
		t.Fatalf("CreatePRAction: %v", err)
	}
	if err := h.Index().UpsertPRAction(pinned); err != nil {
		t.Fatalf("UpsertPRAction: %v", err)
	}

	sub, err := h.Subscribe(context.Background(), index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	// Refresh with new HeadSHA and empty Direction (should preserve existing Direction).
	updated, _, changed, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: "proj",
		Actor:   "github-sync",
		Kind:    "pr",
		Title:   "PR #1",
		Ref: model.ExternalRef{
			Adapter: "github",
			Key:     "o/r#1",
			Kind:    "pr",
			State:   "open",
			HeadSHA: "sha-2",
			CISHA:   "sha-2",
		},
	})
	if err != nil || !changed {
		t.Fatalf("refresh PR ticket: changed=%v err=%v", changed, err)
	}
	if updated.ExternalRef.Direction != model.PRDirectionOutgoing {
		t.Fatalf("Direction = %q, want %q", updated.ExternalRef.Direction, model.PRDirectionOutgoing)
	}

	var sawReason bool
	select {
	case ev := <-sub.Live:
		if ev.Type == "ticket.updated" && ev.TicketID == tk.ID && ev.Payload["reason"] == "head_sha_changed" {
			sawReason = true
		}
	case <-time.After(2 * time.Second):
	}
	if !sawReason {
		t.Fatalf("expected ticket.updated event with reason=head_sha_changed")
	}

	gotAction, err := h.Store().GetPRAction(pinned.ID)
	if err != nil {
		t.Fatalf("GetPRAction: %v", err)
	}
	if gotAction.Status != model.PRActionStale {
		t.Fatalf("PRAction status = %q, want %q", gotAction.Status, model.PRActionStale)
	}
}

func TestStartupPromotesQuarantinedTrustedTickets(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")

	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	// consider: hold keeps new untrusted intake quarantined so startup promotion has work to do.
	cfg := &config.Config{StoreDir: storeDir, DBPath: dbPath, Policy: model.PolicyConfig{ExternalDefaults: &model.ExternalActionDefaults{Consider: model.ConsiderHold}}}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "proj-a", DisplayName: "proj-a", Repo: "o/a"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "proj-b", DisplayName: "proj-b", Repo: "o/b"}); err != nil {
		t.Fatal(err)
	}

	depTk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project:     "proj-a",
		Actor:       "github",
		Kind:        "bug",
		Title:       "Closed dependabot PR",
		Status:      "closed",
		Context:     map[string]string{"author": "dependabot[bot]"},
		Ref:         model.ExternalRef{Adapter: "github", Key: "o/a#9", Kind: "pr", State: "closed"},
		Provenance:  "github:o/a",
		Trust:       model.TrustUntrusted,
		Sensitivity: model.SensitivityPublic,
		SourceRef:   "o/a#9",
	})
	if err != nil {
		t.Fatal(err)
	}
	bobTk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project:     "proj-b",
		Actor:       "github",
		Kind:        "bug",
		Title:       "Bob issue",
		Context:     map[string]string{"author": "bob"},
		Ref:         model.ExternalRef{Adapter: "github", Key: "o/b#1", Kind: "issue", State: "open"},
		Provenance:  "github:o/b",
		Trust:       model.TrustUntrusted,
		Sensitivity: model.SensitivityPublic,
		SourceRef:   "o/b#1",
	})
	if err != nil {
		t.Fatal(err)
	}
	carolTk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project:     "proj-a",
		Actor:       "github",
		Kind:        "bug",
		Title:       "Carol issue",
		Context:     map[string]string{"author": "carol"},
		Ref:         model.ExternalRef{Adapter: "github", Key: "o/a#10", Kind: "issue", State: "open"},
		Provenance:  "github:o/a",
		Trust:       model.TrustUntrusted,
		Sensitivity: model.SensitivityPublic,
		SourceRef:   "o/a#10",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range []model.Ticket{depTk, bobTk, carolTk} {
		if tk.LifecycleState != model.LifecycleQuarantined {
			t.Fatalf("%s initial LifecycleState = %q, want quarantined", tk.ID, tk.LifecycleState)
		}
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}

	// Add dependabot[bot] to hub policy.trusted_authors and bob to proj-b's project trusted_authors.
	if _, err := st.UpdateProject("proj-b", func(p *model.Project) error {
		p.Policy = &model.PolicyConfig{TrustedAuthors: []string{"bob"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	idx2, err := index.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg2 := &config.Config{
		StoreDir: storeDir,
		DBPath:   dbPath,
		Policy: model.PolicyConfig{
			TrustedAuthors: []string{"dependabot[bot]"},
		},
	}
	h2, err := New(cfg2, st, idx2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h2.Close() })

	gotDep, _, err := h2.GetTicket(depTk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if gotDep.LifecycleState != model.LifecycleAdmitted {
		t.Fatalf("dependabot ticket LifecycleState = %q, want admitted", gotDep.LifecycleState)
	}
	if gotDep.Status != "closed" {
		t.Fatalf("dependabot ticket Status = %q, want closed", gotDep.Status)
	}

	gotBob, _, err := h2.GetTicket(bobTk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if gotBob.LifecycleState != model.LifecycleAdmitted {
		t.Fatalf("bob ticket LifecycleState = %q, want admitted", gotBob.LifecycleState)
	}

	gotCarol, _, err := h2.GetTicket(carolTk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if gotCarol.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("carol ticket LifecycleState = %q, want quarantined", gotCarol.LifecycleState)
	}
}

// TestIntakeAdmitRuleHonorsTicketKind guards the kind-scoped regression: intake must pass the
// ticket Kind into the gate:admit decision, so a rule limited to kind task refuses a task but admits a bug.
func TestIntakeAdmitRuleHonorsTicketKind(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Policy: model.PolicyConfig{
			Rules: []model.PolicyRule{
				{ID: "refuse-tasks", Actions: []string{policy.ActionGateAdmit}, Kinds: []string{"task"}, Effect: "forbid"},
			},
		},
	}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "proj-a", DisplayName: "proj-a", Repo: "o/a"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ kind, key, want string }{
		{"bug", "o/a#10", model.LifecycleAdmitted},
		{"task", "o/a#11", model.LifecycleQuarantined},
	} {
		tk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
			Project: "proj-a", Actor: "github", Kind: tc.kind, Title: tc.kind,
			Context:    map[string]string{"author": "carol"},
			Ref:        model.ExternalRef{Adapter: "github", Key: tc.key, Kind: "issue", State: "open"},
			Provenance: "github:o/a", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: tc.key,
		})
		if err != nil {
			t.Fatal(err)
		}
		if tk.LifecycleState != tc.want {
			t.Fatalf("kind %s intake lifecycle = %q, want %q", tc.kind, tk.LifecycleState, tc.want)
		}
	}
}

package hub

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

type fakePRMutator struct {
	replyFn     func(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error)
	reviewFn    func(ctx context.Context, ref model.ExternalRef, headSHA, event, body string) error
	mergeFn     func(ctx context.Context, ref model.ExternalRef, headSHA, mergeMethod string) error
	closeFn     func(ctx context.Context, ref model.ExternalRef) error
	approveCIFn func(ctx context.Context, ref model.ExternalRef, headSHA string) error
	createPRFn  func(ctx context.Context, repo, baseBranch, headBranch, title, body string) (PRCreateResult, error)
}

func (f *fakePRMutator) ReplyPR(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error) {
	if f.replyFn != nil {
		return f.replyFn(ctx, ref, body)
	}
	return ExternalPublishResult{ExternalID: "c-1", ExternalURL: "https://github.com/acme/repo/pull/1#issuecomment-1"}, nil
}

func (f *fakePRMutator) SubmitReview(ctx context.Context, ref model.ExternalRef, headSHA, event, body string) error {
	if f.reviewFn != nil {
		return f.reviewFn(ctx, ref, headSHA, event, body)
	}
	return nil
}

func (f *fakePRMutator) MergePR(ctx context.Context, ref model.ExternalRef, headSHA, mergeMethod string) error {
	if f.mergeFn != nil {
		return f.mergeFn(ctx, ref, headSHA, mergeMethod)
	}
	return nil
}

func (f *fakePRMutator) ClosePR(ctx context.Context, ref model.ExternalRef) error {
	if f.closeFn != nil {
		return f.closeFn(ctx, ref)
	}
	return nil
}

func (f *fakePRMutator) ApproveForkCI(ctx context.Context, ref model.ExternalRef, headSHA string) error {
	if f.approveCIFn != nil {
		return f.approveCIFn(ctx, ref, headSHA)
	}
	return nil
}

func (f *fakePRMutator) CreatePR(ctx context.Context, repo, baseBranch, headBranch, title, body string) (PRCreateResult, error) {
	if f.createPRFn != nil {
		return f.createPRFn(ctx, repo, baseBranch, headBranch, title, body)
	}
	return PRCreateResult{Number: 10, URL: "https://github.com/acme/repo/pull/10", Key: "acme/repo#10"}, nil
}

func newPRTestHub(t *testing.T) *Hub {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "alpha", DisplayName: "alpha"}); err != nil {
		t.Fatalf("AdoptProject alpha: %v", err)
	}
	return h
}

func TestApprovePRActionRejectsStaleHeadSHA409(t *testing.T) {
	h := newPRTestHub(t)
	mut := &fakePRMutator{}
	h.SetPRMutator(mut)

	tk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project:        "alpha",
		Actor:          "github-sync",
		Kind:           "pr",
		Title:          "PR 1",
		LifecycleState: string(lifecycle.StateReviewReady),
		Context: map[string]string{
			"ci_status": "success",
			"pr_draft":  "false",
		},
		Ref: model.ExternalRef{
			Adapter:   "github",
			Kind:      "pr",
			Key:       "acme/repo#1",
			State:     "open",
			HeadSHA:   "sha-111",
			CISHA:     "sha-111",
			Direction: "incoming",
		},
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}

	updatedTk, act, err := h.ProposePRAction(context.Background(), ProposePRActionInput{
		TicketID:    tk.ID,
		Type:        model.PRActionMerge,
		HeadSHA:     "sha-111",
		MergeMethod: "squash",
		Actor:       "agent",
	})
	if err != nil {
		t.Fatalf("ProposePRAction: %v", err)
	}
	if updatedTk.LifecycleState != string(lifecycle.StateOutboxPending) {
		t.Fatalf("LifecycleState = %q, want outbox_pending", updatedTk.LifecycleState)
	}

	// Simulate a force-push updating HeadSHA on the ticket.
	if _, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project: "alpha",
		Actor:   "github-sync",
		Kind:    "pr",
		Title:   "PR 1",
		Context: map[string]string{
			"ci_status": "success",
			"pr_draft":  "false",
		},
		Ref: model.ExternalRef{
			Adapter:   "github",
			Kind:      "pr",
			Key:       "acme/repo#1",
			State:     "open",
			HeadSHA:   "sha-222",
			CISHA:     "sha-222",
			Direction: "incoming",
		},
	}); err != nil {
		t.Fatalf("UpsertExternalTicket force-push: %v", err)
	}

	_, gotAct, err := h.ApprovePRAction(context.Background(), act.ID, ApprovePRActionInput{Actor: "human"})
	if !errors.Is(err, ErrStaleHeadSHA) {
		t.Fatalf("ApprovePRAction stale err = %v, want ErrStaleHeadSHA", err)
	}
	if gotAct.Status != model.PRActionStale {
		t.Fatalf("action status = %q, want stale", gotAct.Status)
	}
}

func TestProposeMergeRejectsDraftPR(t *testing.T) {
	h := newPRTestHub(t)

	tk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project:        "alpha",
		Actor:          "github-sync",
		Kind:           "pr",
		Title:          "Draft PR",
		LifecycleState: string(lifecycle.StateTriaging),
		Context: map[string]string{
			"ci_status": "success",
			"pr_draft":  "true",
		},
		Ref: model.ExternalRef{
			Adapter:   "github",
			Kind:      "pr",
			Key:       "acme/repo#2",
			State:     "open",
			HeadSHA:   "sha-draft",
			Direction: "incoming",
		},
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}

	_, _, err = h.ProposePRAction(context.Background(), ProposePRActionInput{
		TicketID:    tk.ID,
		Type:        model.PRActionMerge,
		HeadSHA:     "sha-draft",
		MergeMethod: "squash",
		Actor:       "agent",
	})
	if !errors.Is(err, ErrDraftPRMerge) {
		t.Fatalf("ProposePRAction draft merge err = %v, want ErrDraftPRMerge", err)
	}
}

func TestFailedMergeNeverAutoRetries(t *testing.T) {
	h := newPRTestHub(t)
	var calls atomic.Int32
	mut := &fakePRMutator{
		mergeFn: func(_ context.Context, _ model.ExternalRef, _, _ string) error {
			calls.Add(1)
			return errors.New("gh api: HTTP 405: Pull Request is not mergeable")
		},
	}
	h.SetPRMutator(mut)

	tk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project:        "alpha",
		Actor:          "github-sync",
		Kind:           "pr",
		Title:          "Mergeable PR",
		LifecycleState: string(lifecycle.StateReviewReady),
		Context: map[string]string{
			"ci_status": "success",
			"pr_draft":  "false",
		},
		Ref: model.ExternalRef{
			Adapter:   "github",
			Kind:      "pr",
			Key:       "acme/repo#3",
			State:     "open",
			HeadSHA:   "sha-333",
			Direction: "incoming",
		},
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}

	_, act, err := h.ProposePRAction(context.Background(), ProposePRActionInput{
		TicketID:    tk.ID,
		Type:        model.PRActionMerge,
		HeadSHA:     "sha-333",
		MergeMethod: "squash",
		Actor:       "agent",
	})
	if err != nil {
		t.Fatalf("ProposePRAction: %v", err)
	}

	_, failedAct, err := h.ApprovePRAction(context.Background(), act.ID, ApprovePRActionInput{Actor: "human"})
	if err == nil || !strings.Contains(err.Error(), "405") {
		t.Fatalf("ApprovePRAction err = %v, want 405 error", err)
	}
	if failedAct.Status != model.PRActionFailed {
		t.Fatalf("status = %q, want failed", failedAct.Status)
	}
	if !strings.Contains(failedAct.Error, "405") {
		t.Fatalf("Error = %q, want verbatim 405 error", failedAct.Error)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected exactly 1 MergePR call (no auto-retry), got %d", calls.Load())
	}

	// Re-approving a failed action must fail with ErrOutboxConflict without calling MergePR again.
	_, _, err = h.ApprovePRAction(context.Background(), act.ID, ApprovePRActionInput{Actor: "human"})
	if !errors.Is(err, ErrOutboxConflict) {
		t.Fatalf("re-approve failed err = %v, want ErrOutboxConflict", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected still 1 MergePR call, got %d", calls.Load())
	}
}

func TestRejectPRActionReturnsToReviewReady(t *testing.T) {
	h := newPRTestHub(t)

	tk, _, _, err := h.UpsertExternalTicket(ExternalTicketInput{
		Project:        "alpha",
		Actor:          "github-sync",
		Kind:           "pr",
		Title:          "PR 4",
		LifecycleState: string(lifecycle.StateReviewReady),
		Ref: model.ExternalRef{
			Adapter:   "github",
			Kind:      "pr",
			Key:       "acme/repo#4",
			State:     "open",
			HeadSHA:   "sha-444",
			Direction: "incoming",
		},
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}

	tk, act, err := h.ProposePRAction(context.Background(), ProposePRActionInput{
		TicketID:    tk.ID,
		Type:        model.PRActionReview,
		HeadSHA:     "sha-444",
		ReviewEvent: "APPROVE",
		Actor:       "agent",
	})
	if err != nil {
		t.Fatalf("ProposePRAction: %v", err)
	}
	if tk.LifecycleState != string(lifecycle.StateOutboxPending) {
		t.Fatalf("LifecycleState = %q, want outbox_pending", tk.LifecycleState)
	}

	tk, rejected, err := h.RejectPRAction(context.Background(), act.ID, RejectPRActionInput{
		Actor:  "human",
		Reason: "needs more tests",
	})
	if err != nil {
		t.Fatalf("RejectPRAction: %v", err)
	}
	if rejected.Status != model.PRActionRejected {
		t.Fatalf("status = %q, want rejected", rejected.Status)
	}
	if tk.LifecycleState != string(lifecycle.StateReviewReady) {
		t.Fatalf("LifecycleState = %q, want review_ready", tk.LifecycleState)
	}
}

func TestApprovePRActionCreatePRLinksURL(t *testing.T) {
	h := newPRTestHub(t)
	h.SetPRMutator(&fakePRMutator{
		createPRFn: func(_ context.Context, repo, base, head, title, body string) (PRCreateResult, error) {
			return PRCreateResult{
				Number: 77,
				URL:    "https://github.com/" + repo + "/pull/77",
				Key:    repo + "#77",
			}, nil
		},
	})

	tk, _, err := h.CreateTicket(CreateTicketInput{
		Project: "alpha",
		Kind:    "task",
		Title:   "Ship feature Y",
		Actor:   "agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	_, act, err := h.ProposePRAction(context.Background(), ProposePRActionInput{
		TicketID:   tk.ID,
		Type:       model.PRActionCreatePR,
		Repo:       "acme/repo",
		BaseBranch: "main",
		HeadBranch: "feat-y",
		Title:      "feat: ship Y",
		Body:       "Details",
		Actor:      "agent",
	})
	if err != nil {
		t.Fatalf("ProposePRAction: %v", err)
	}

	updatedTk, pubAct, err := h.ApprovePRAction(context.Background(), act.ID, ApprovePRActionInput{Actor: "human"})
	if err != nil {
		t.Fatalf("ApprovePRAction: %v", err)
	}
	if pubAct.Status != model.PRActionPublished {
		t.Fatalf("status = %q, want published", pubAct.Status)
	}
	if updatedTk.ExternalRef == nil || updatedTk.ExternalRef.URL != "https://github.com/acme/repo/pull/77" || updatedTk.ExternalRef.Direction != "outgoing" {
		t.Fatalf("ExternalRef = %+v, want linked outgoing PR #77", updatedTk.ExternalRef)
	}
}

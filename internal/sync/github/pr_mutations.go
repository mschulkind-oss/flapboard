package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// Architecture and invariants: docs/reference/github-pr-lifecycle.md

// Compile-time check that *Publisher implements hub.PRMutator.
var _ hub.PRMutator = (*Publisher)(nil)

var createdPRURLRe = regexp.MustCompile(`^/[^/]+/[^/]+/pull/(\d+)$`)

func parsePRRef(ref model.ExternalRef) (repo string, num int, numStr string, err error) {
	if ref.Adapter != "" && ref.Adapter != Adapter {
		return "", 0, "", fmt.Errorf("unsupported external_ref adapter %q", ref.Adapter)
	}
	if ref.Kind != "" && ref.Kind != "pr" {
		return "", 0, "", fmt.Errorf("unsupported external_ref kind %q (want pr)", ref.Kind)
	}
	repo, numStr, ok := strings.Cut(ref.Key, "#")
	if !ok || !repoRe.MatchString(repo) {
		return "", 0, "", fmt.Errorf("invalid github external_ref key %q (want owner/repo#<number>)", ref.Key)
	}
	num, err = strconv.Atoi(numStr)
	if err != nil || num <= 0 || strconv.Itoa(num) != numStr {
		return "", 0, "", fmt.Errorf("invalid github external_ref key %q (want owner/repo#<number>)", ref.Key)
	}
	return repo, num, numStr, nil
}

// ReplyPR posts a general PR comment using `gh pr comment`.
func (p *Publisher) ReplyPR(ctx context.Context, ref model.ExternalRef, body string) (hub.ExternalPublishResult, error) {
	if ref.Kind == "" {
		ref.Kind = "pr"
	}
	res, err := p.PublishComment(ctx, ref, body)
	if err != nil {
		return hub.ExternalPublishResult{}, err
	}
	return hub.ExternalPublishResult{
		ExternalID:  res.ExternalID,
		ExternalURL: res.ExternalURL,
	}, nil
}

// SubmitReview posts a SHA-pinned PR review via `POST repos/{repo}/pulls/{n}/reviews`.
func (p *Publisher) SubmitReview(ctx context.Context, ref model.ExternalRef, headSHA, event, body string) error {
	if p == nil || p.Runner == nil {
		return errors.New("github publisher: runner is nil")
	}
	repo, num, _, err := parsePRRef(ref)
	if err != nil {
		return err
	}
	headSHA = strings.TrimSpace(headSHA)
	if headSHA == "" {
		return errors.New("head_sha is required for SubmitReview")
	}
	event = strings.ToUpper(strings.TrimSpace(event))
	if event == "" {
		event = "COMMENT"
	}
	switch event {
	case "APPROVE", "REQUEST_CHANGES", "COMMENT":
	default:
		return fmt.Errorf("invalid review event %q", event)
	}

	args := []string{
		"api", "-X", "POST",
		fmt.Sprintf("repos/%s/pulls/%d/reviews", repo, num),
		"-f", "commit_id=" + headSHA,
		"-f", "event=" + event,
	}
	if strings.TrimSpace(body) != "" {
		args = append(args, "-f", "body="+body)
	}
	if _, err := p.Runner.Run(ctx, args...); err != nil {
		if isStaleSHAError(err) {
			return fmt.Errorf("%w: %v", hub.ErrStaleHeadSHA, err)
		}
		return fmt.Errorf("gh api review %s#%d: %w", repo, num, err)
	}
	return nil
}

// MergePR merges a PR via `PUT repos/{repo}/pulls/{n}/merge` pinned to headSHA.
// Never retries on failure; maps 409 head_sha mismatch to hub.ErrStaleHeadSHA.
func (p *Publisher) MergePR(ctx context.Context, ref model.ExternalRef, headSHA, mergeMethod string) error {
	if p == nil || p.Runner == nil {
		return errors.New("github publisher: runner is nil")
	}
	repo, num, _, err := parsePRRef(ref)
	if err != nil {
		return err
	}
	headSHA = strings.TrimSpace(headSHA)
	if headSHA == "" {
		return errors.New("head_sha is required for MergePR")
	}
	mergeMethod = strings.ToLower(strings.TrimSpace(mergeMethod))
	if mergeMethod == "" {
		mergeMethod = "squash"
	}
	switch mergeMethod {
	case "squash", "merge", "rebase":
	default:
		return fmt.Errorf("invalid merge_method %q", mergeMethod)
	}

	args := []string{
		"api", "-X", "PUT",
		fmt.Sprintf("repos/%s/pulls/%d/merge", repo, num),
		"-f", "sha=" + headSHA,
		"-f", "merge_method=" + mergeMethod,
	}
	if _, err := p.Runner.Run(ctx, args...); err != nil {
		if isStaleSHAError(err) {
			return fmt.Errorf("%w: %v", hub.ErrStaleHeadSHA, err)
		}
		return fmt.Errorf("gh api merge %s#%d: %w", repo, num, err)
	}
	return nil
}

// ClosePR closes a GitHub PR via `gh pr close <num> --repo <owner/repo>`.
func (p *Publisher) ClosePR(ctx context.Context, ref model.ExternalRef) error {
	if p == nil || p.Runner == nil {
		return errors.New("github publisher: runner is nil")
	}
	repo, num, numStr, err := parsePRRef(ref)
	if err != nil {
		return err
	}
	if _, err := p.Runner.Run(ctx, "pr", "close", numStr, "--repo", repo); err != nil {
		return fmt.Errorf("gh pr close %s#%d: %w", repo, num, err)
	}
	return nil
}

// ApproveForkCI approves pending `action_required` GitHub Actions workflow runs for headSHA.
func (p *Publisher) ApproveForkCI(ctx context.Context, ref model.ExternalRef, headSHA string) error {
	if p == nil || p.Runner == nil {
		return errors.New("github publisher: runner is nil")
	}
	repo, num, _, err := parsePRRef(ref)
	if err != nil {
		return err
	}
	headSHA = strings.TrimSpace(headSHA)
	if headSHA == "" {
		return errors.New("head_sha is required for ApproveForkCI")
	}

	listPath := fmt.Sprintf("repos/%s/actions/runs?head_sha=%s&status=action_required", repo, url.QueryEscape(headSHA))
	out, err := p.Runner.Run(ctx, "api", listPath)
	if err != nil {
		return fmt.Errorf("gh api list action_required runs %s#%d: %w", repo, num, err)
	}
	var resp struct {
		WorkflowRuns []struct {
			ID int64 `json:"id"`
		} `json:"workflow_runs"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return fmt.Errorf("parse workflow_runs for %s#%d: %w", repo, num, err)
	}
	if len(resp.WorkflowRuns) == 0 {
		return fmt.Errorf("no action_required workflow runs found for %s#%d at %s", repo, num, headSHA)
	}
	for _, run := range resp.WorkflowRuns {
		approvePath := fmt.Sprintf("repos/%s/actions/runs/%d/approve", repo, run.ID)
		if _, err := p.Runner.Run(ctx, "api", "-X", "POST", approvePath); err != nil {
			return fmt.Errorf("gh api approve workflow run %d for %s#%d: %w", run.ID, repo, num, err)
		}
	}
	return nil
}

// CreatePR creates an outgoing GitHub PR via `gh pr create` and returns its URL and number.
// Never retries failed calls.
func (p *Publisher) CreatePR(ctx context.Context, repo, baseBranch, headBranch, title, body string) (hub.PRCreateResult, error) {
	if p == nil || p.Runner == nil {
		return hub.PRCreateResult{}, errors.New("github publisher: runner is nil")
	}
	repo = strings.TrimSpace(repo)
	if !repoRe.MatchString(repo) {
		return hub.PRCreateResult{}, fmt.Errorf("invalid github repo %q (want owner/repo)", repo)
	}
	headBranch = strings.TrimSpace(headBranch)
	if headBranch == "" {
		return hub.PRCreateResult{}, errors.New("head_branch cannot be empty")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return hub.PRCreateResult{}, errors.New("pr title cannot be empty")
	}

	args := []string{"pr", "create", "--repo", repo, "--head", headBranch}
	if baseBranch = strings.TrimSpace(baseBranch); baseBranch != "" {
		args = append(args, "--base", baseBranch)
	}
	args = append(args, "--title", title, "--body", body)

	out, err := p.Runner.Run(ctx, args...)
	if err != nil {
		return hub.PRCreateResult{}, fmt.Errorf("gh pr create %s: %w", repo, err)
	}
	return parseCreatedPRURL(repo, out)
}

func parseCreatedPRURL(repo string, out []byte) (hub.PRCreateResult, error) {
	raw := strings.TrimSpace(string(out))
	if raw == "" {
		return hub.PRCreateResult{}, errors.New("gh pr create returned empty output")
	}
	var prURL string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "https://") || strings.HasPrefix(line, "http://") {
			prURL = line
		}
	}
	if prURL == "" {
		return hub.PRCreateResult{}, fmt.Errorf("unexpected gh pr create output %q: missing PR URL", raw)
	}
	u, err := url.Parse(prURL)
	if err != nil || u.Host == "" {
		return hub.PRCreateResult{}, fmt.Errorf("invalid gh pr create URL %q", prURL)
	}
	m := createdPRURLRe.FindStringSubmatch(u.Path)
	if m == nil {
		return hub.PRCreateResult{}, fmt.Errorf("unexpected gh pr create URL %q", prURL)
	}
	num, err := strconv.Atoi(m[1])
	if err != nil || num <= 0 {
		return hub.PRCreateResult{}, fmt.Errorf("invalid PR number in URL %q", prURL)
	}
	return hub.PRCreateResult{
		Number: num,
		URL:    prURL,
		Key:    fmt.Sprintf("%s#%d", repo, num),
	}, nil
}

func isStaleSHAError(err error) bool {
	if err == nil {
		return false
	}
	if httpStatus(err) == 409 {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "head branch was modified") ||
		strings.Contains(msg, "head_sha_changed")
}

package github

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestPRMutatorMergePassesSHAAndRejectsStale409(t *testing.T) {
	ref := model.ExternalRef{
		Adapter: "github",
		Kind:    "pr",
		Key:     "acme/repo#42",
	}

	var calls [][]string
	fr := runnerFunc(func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		joined := strings.Join(args, " ")
		if !strings.Contains(joined, "repos/acme/repo/pulls/42/merge") {
			return nil, errors.New("unexpected path: " + joined)
		}
		if slices.Contains(args, "sha=deadbeef") {
			return []byte(`{"merged":true}`), nil
		}
		return []byte(`{"message":"Head branch was modified. Review and try the merge again."}`), errors.New("gh api: HTTP 409: Head branch was modified")
	})

	pub := &Publisher{Runner: fr}
	if err := pub.MergePR(context.Background(), ref, "deadbeef", "squash"); err != nil {
		t.Fatalf("MergePR valid sha: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("expected 1 gh call, got %d: %v", len(calls), calls)
	}
	joined := strings.Join(calls[0], " ")
	if !strings.Contains(joined, "sha=deadbeef") || !strings.Contains(joined, "merge_method=squash") || !strings.Contains(joined, "PUT") {
		t.Fatalf("unexpected merge args: %v", calls[0])
	}

	// Stale SHA returns 409 -> wrapped ErrStaleHeadSHA, never retried.
	err := pub.MergePR(context.Background(), ref, "oldsha", "squash")
	if !errors.Is(err, hub.ErrStaleHeadSHA) {
		t.Fatalf("stale merge err = %v, want errors.Is(_, hub.ErrStaleHeadSHA)", err)
	}
	if len(calls) != 2 {
		t.Fatalf("expected 2 total calls (no retry on 409), got %d", len(calls))
	}
}

func TestPRMutatorCreatePRLinksURL(t *testing.T) {
	fr := &fakeRunner{
		resp: map[string]func(args []string) ([]byte, error){
			"Add feature X": func(args []string) ([]byte, error) {
				return []byte("https://github.com/acme/repo/pull/99\n"), nil
			},
		},
	}
	// Note: fakeRunner matches on args[len(args)-1]. For `gh pr create --repo acme/repo --head feat --title ... --body <body>`,
	// let's put a distinctive marker in body so fakeRunner routes cleanly.
	pub := &Publisher{Runner: fr}
	res, err := pub.CreatePR(context.Background(), "acme/repo", "main", "feat", "Add PR", "Add feature X")
	if err != nil {
		t.Fatalf("CreatePR: %v", err)
	}
	if res.Number != 99 || res.URL != "https://github.com/acme/repo/pull/99" || res.Key != "acme/repo#99" {
		t.Fatalf("unexpected CreatePR result: %+v", res)
	}
}

func TestPRMutatorSubmitReviewAndApproveCI(t *testing.T) {
	ref := model.ExternalRef{
		Adapter: "github",
		Kind:    "pr",
		Key:     "acme/repo#7",
	}

	fr := &fakeRunner{
		resp: map[string]func(args []string) ([]byte, error){
			"repos/acme/repo/pulls/7/reviews": func(args []string) ([]byte, error) {
				joined := strings.Join(args, " ")
				if !strings.Contains(joined, "commit_id=abc123") || !strings.Contains(joined, "event=REQUEST_CHANGES") {
					return nil, errors.New("missing commit_id or event")
				}
				return []byte(`{"id":555}`), nil
			},
			"repos/acme/repo/actions/runs?head_sha=abc123&status=action_required": func(args []string) ([]byte, error) {
				return []byte(`{"workflow_runs":[{"id":101},{"id":202}]}`), nil
			},
			"repos/acme/repo/actions/runs/101/approve": func(args []string) ([]byte, error) {
				return []byte(`{}`), nil
			},
			"repos/acme/repo/actions/runs/202/approve": func(args []string) ([]byte, error) {
				return []byte(`{}`), nil
			},
		},
	}
	// Adjust fakeRunner matching: SubmitReview passes -f flags after the path, so args[len(args)-1] is "-f" value, not path!
	// Let's use a custom runner for SubmitReview that inspects all args, or check if fakeRunner matches last arg.
	_ = fr
	var recorded [][]string
	custom := runnerFunc(func(ctx context.Context, args ...string) ([]byte, error) {
		recorded = append(recorded, args)
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "repos/acme/repo/pulls/7/reviews"):
			if !strings.Contains(joined, "commit_id=abc123") || !strings.Contains(joined, "event=REQUEST_CHANGES") {
				return nil, errors.New("missing commit_id or event")
			}
			return []byte(`{"id":555}`), nil
		case strings.Contains(joined, "repos/acme/repo/actions/runs?head_sha=abc123&status=action_required"):
			return []byte(`{"workflow_runs":[{"id":101},{"id":202}]}`), nil
		case strings.Contains(joined, "repos/acme/repo/actions/runs/101/approve"):
			return []byte(`{}`), nil
		case strings.Contains(joined, "repos/acme/repo/actions/runs/202/approve"):
			return []byte(`{}`), nil
		default:
			return nil, errors.New("unexpected call: " + joined)
		}
	})

	pub := &Publisher{Runner: custom}
	if err := pub.SubmitReview(context.Background(), ref, "abc123", "REQUEST_CHANGES", "Please fix"); err != nil {
		t.Fatalf("SubmitReview: %v", err)
	}
	if err := pub.ApproveForkCI(context.Background(), ref, "abc123"); err != nil {
		t.Fatalf("ApproveForkCI: %v", err)
	}
	if len(recorded) != 4 {
		t.Fatalf("expected 4 calls (1 review + 1 list runs + 2 approve runs), got %d", len(recorded))
	}
}

type runnerFunc func(ctx context.Context, args ...string) ([]byte, error)

func (f runnerFunc) Run(ctx context.Context, args ...string) ([]byte, error) {
	return f(ctx, args...)
}

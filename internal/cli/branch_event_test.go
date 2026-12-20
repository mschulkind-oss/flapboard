package cli

import (
	"strings"
	"testing"
)

// TestBranchEventCLIRecordsAndRequiresProject proves `flapboard branch-event` posts a branch change,
// and prints the recorded line; it refuses a missing --project instead of falling back to inbox.
func TestBranchEventCLIRecordsAndRequiresProject(t *testing.T) {
	_, runCLI := setupSurveyCLITestHub(t)
	rev1 := strings.Repeat("a", 40)
	rev2 := strings.Repeat("b", 40)

	rc, out, errOut := runCLI("branch-event", "--project", "alpha", "--repository", "github.com/o/r", "--branch", "main", "--old-revision", rev1, "--new-revision", rev2, "--as", "project:alpha")
	if rc != 0 {
		t.Fatalf("branch-event: rc=%d err=%s", rc, errOut)
	}
	if !strings.Contains(out, "main alpha in github.com/o/r") || !strings.Contains(out, "aaaaaaaaaaaa..bbbbbbbbbbbb") {
		t.Fatalf("output = %q, want repository, branch, and short revisions", out)
	}

	if rc, _, _ := runCLI("branch-event", "--repository", "r", "--branch", "main", "--old-revision", rev1, "--new-revision", rev2, "--as", "project:alpha"); rc == 0 {
		t.Fatalf("missing --project succeeded; branch events must never fall back to inbox")
	}

}

//go:build !bridge_only

package cli

import (
	"strings"
	"testing"
	"time"
)

// TestWatchedClosedCLIAckClearsAndTransitionResurfaces proves `flapboard ack` clears watched_closed for
// the filer, leaves the watcher's closure in place, and a later re-closure surfaces again.
func TestWatchedClosedCLIAckClearsAndTransitionResurfaces(t *testing.T) {
	_, runCLI := setupSurveyCLITestHub(t)
	rc, tid, e := runCLI("file", "--project", "alpha", "--kind", "bug", "--title", "Closed later", "--as", "project:alpha/agent")
	if rc != 0 {
		t.Fatalf("file: %s", e)
	}
	if rc, _, e := runCLI("update", tid, "--add-watcher", "project:beta/agent", "--as", "project:alpha/agent"); rc != 0 {
		t.Fatalf("add watcher: %s", e)
	}
	time.Sleep(1100 * time.Millisecond)
	if rc, _, e := runCLI("update", tid, "--status", "resolved", "--as", "project:alpha/agent"); rc != 0 {
		t.Fatalf("resolve: %s", e)
	}
	attention := func(p string) string {
		t.Helper()
		rc, out, e := runCLI("attention", "--for", p)
		if rc != 0 {
			t.Fatalf("attention %s: %s", p, e)
		}
		return out
	}
	if out := attention("alpha"); !strings.Contains(out, "watched_closed") {
		t.Fatalf("filer alpha want watched_closed, got %q", out)
	}
	if out := attention("beta"); !strings.Contains(out, "watched_closed") {
		t.Fatalf("watcher beta want watched_closed, got %q", out)
	}

	if rc, _, e := runCLI("ack", tid, "--as", "project:alpha/agent"); rc != 0 {
		t.Fatalf("ack: %s", e)
	}
	if out := attention("alpha"); strings.Contains(out, "watched_closed") {
		t.Fatalf("ack did not clear alpha: %q", out)
	}
	if out := attention("beta"); !strings.Contains(out, "watched_closed") {
		t.Fatalf("alpha ack disturbed beta's watermark: %q", out)
	}

	// Reopen then re-close after the ack: a new terminal transition resurfaces for the filer.
	time.Sleep(1100 * time.Millisecond)
	if rc, _, e := runCLI("update", tid, "--status", "in_progress", "--as", "project:alpha/agent"); rc != 0 {
		t.Fatalf("reopen: %s", e)
	}
	time.Sleep(1100 * time.Millisecond)
	if rc, _, e := runCLI("update", tid, "--status", "resolved", "--as", "project:alpha/agent"); rc != 0 {
		t.Fatalf("re-resolve: %s", e)
	}
	if out := attention("alpha"); !strings.Contains(out, "watched_closed") {
		t.Fatalf("re-closure must resurface for alpha: %q", out)
	}
}

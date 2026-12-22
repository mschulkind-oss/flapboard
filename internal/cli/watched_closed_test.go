//go:build !bridge_only

package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestWatchedClosedCLIAckClearsAndTransitionResurfaces proves `flapboard ack` clears watched_closed for
// the filer, leaves the watcher's closure in place, and a later re-closure surfaces again.
func TestWatchedClosedCLIAckClearsAndTransitionResurfaces(t *testing.T) {
	for _, status := range []string{"resolved", "wontfix", "closed", "upstreamed", "dismissed"} {
		t.Run(status, func(t *testing.T) { checkWatchedClosedCLI(t, status) })
	}
}

func checkWatchedClosedCLI(t *testing.T, status string) {
	t.Helper()
	_, runCLI := setupSurveyCLITestHub(t)
	board := []string{"--project", "alpha"}
	if status == "upstreamed" || status == "dismissed" {
		if rc, _, e := runCLI("projects", "update", "alpha", "--type", "external", "--as", "human:operator"); rc != 0 {
			t.Fatalf("set external board type: %s", e)
		}
		board = []string{"--external", "alpha"}
	}
	rc, tid, e := runCLI(append([]string{"file", "--kind", "bug", "--title", "Closed later", "--as", "project:alpha/agent"}, board...)...)
	if rc != 0 {
		t.Fatalf("file: %s", e)
	}
	if rc, _, e := runCLI("update", tid, "--add-watcher", "project:beta/agent", "--as", "project:alpha/agent"); rc != 0 {
		t.Fatalf("add watcher: %s", e)
	}
	time.Sleep(1100 * time.Millisecond)
	if rc, _, e := runCLI("update", tid, "--status", status, "--as", "project:alpha/agent"); rc != 0 {
		t.Fatalf("enter %s: %s", status, e)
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

	// Catch up before acknowledgement. Separately record the closure's SSE cursor to
	// simulate a watch that has already received the historical status event.
	catchUp := func(want string, extra ...string) {
		t.Helper()
		args := append([]string{"watch", "--for", "alpha", "--include-self", "--once", "--json"}, extra...)
		rc, out, e := runCLI(args...)
		if rc != 0 || !strings.Contains(out, want) {
			t.Fatalf("watch catch-up: want %q, got %q (rc=%d, stderr=%q)", want, out, rc, e)
		}
	}
	catchUp(`"reason":"watched_closed"`, "--since", "0")
	rc, closure, e := runCLI("watch", "--for", "alpha", "--since", "0", "--include-self", "--once", "--json", "--skip-pending", "--type", "ticket.status_changed")
	var event map[string]any
	if err := json.Unmarshal([]byte(closure), &event); rc != 0 || err != nil || event["status"] != status {
		t.Fatalf("closure SSE: %q (rc=%d, stderr=%q, JSON error=%v)", closure, rc, e, err)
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

	// A passive metadata edit is a replay sentinel. The resumed watch must reach it
	// without emitting the acknowledged closure in pending catch-up.
	if rc, _, e := runCLI("update", tid, "--add-label", "sentinel", "--as", "project:alpha/agent"); rc != 0 {
		t.Fatalf("sentinel update: %s", e)
	}
	catchUp(`"type":"ticket.updated"`, "--since", cursorOf(event), "--all-events")
	if rc, _, e := runCLI("ack", tid, "--as", "project:beta/agent"); rc != 0 {
		t.Fatalf("watcher ack: %s", e)
	}
	if out := attention("beta"); strings.Contains(out, "watched_closed") {
		t.Fatalf("watcher ack did not clear beta: %q", out)
	}
	if status != "resolved" {
		return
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

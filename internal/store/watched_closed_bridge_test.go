package store

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestWatchedClosedAckSurvivesBridgeWriterRewrite proves that a filer's acknowledgement of a watched closure
// stays cleared across an ordinary rewrite by the bridge_only writer, a reindex, and a feature-binary restart.
// The closure and ack are made by the feature binary, the rewrites by the bridge binary, and attention is read
// back from the feature binary. The other watcher's closure is never acknowledged and must remain surfaced.
func TestWatchedClosedAckSurvivesBridgeWriterRewrite(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the feature and bridge binaries")
	}
	feature := buildSkewBinary(t, "")
	bridge := buildSkewBinary(t, "", "bridge_only")
	dir := t.TempDir()

	stop := skewHub(t, feature, dir, true)
	skewRun(t, feature, dir, "adopt", "tillr")
	skewRun(t, feature, dir, "adopt", "other")
	skewRun(t, feature, dir, "file", "--project", "tillr", "--title", "Watched", "--body", "x")
	skewRun(t, feature, dir, "update", "TILLR-1", "--add-watcher", "project:other/agent")
	time.Sleep(1100 * time.Millisecond)
	skewRun(t, feature, dir, "update", "TILLR-1", "--status", "resolved")
	skewRun(t, feature, dir, "ack", "TILLR-1")
	stop()

	stop = skewHub(t, bridge, dir, false)
	skewRun(t, bridge, dir, "comment", "TILLR-1", "--body", "after ack")
	skewRun(t, bridge, dir, "update", "TILLR-1", "--priority", "high")
	stop()

	raw, err := os.ReadFile(ticketFileFor(t, dir, "TILLR-1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := frontmatterValues(t, raw)["terminal_changed_at"]; !ok {
		t.Fatalf("bridge rewrite dropped terminal_changed_at:\n%s", raw)
	}

	stop = skewHub(t, feature, dir, false)
	defer stop()
	skewRun(t, feature, dir, "reindex")
	attention := func(p string) string {
		t.Helper()
		return string(skewOutput(t, feature, dir, "attention", "--for", p, "--json"))
	}
	if out := attention("tillr"); strings.Contains(out, "watched_closed") {
		t.Fatalf("acknowledged closure resurfaced for filer after bridge rewrite and reindex:\n%s", out)
	}
	if out := attention("other"); !strings.Contains(out, "watched_closed") {
		t.Fatalf("unacknowledged watcher lost its closure after the filer ack:\n%s", out)
	}
}

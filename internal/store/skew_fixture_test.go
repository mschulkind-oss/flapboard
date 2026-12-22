package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// preBridgeRef is the last pre-feature revision on main (e36c4b3^), immediately before unreleased al-model
// landed. Its writer has no model for watcher_rules or terminal_changed_at, so it drops both on the first
// ordinary rewrite. It supports all six ordinary rewrites, including merge.
const preBridgeRef = "64260b80b9265e8ccd913488500516e22e70c588"

// preBridgeReleaseRef is the tagged release v0.1.0, the immediately pre-bridge shipped binary. No release was
// cut between v0.1.0 and the bridge, so this is the rollback boundary a deployed operator can reach. It
// predates merge, so only its five other ordinary rewrites run.
const preBridgeReleaseRef = "68d89614c20c9597705523860bb8b4844f33c617"

// unreleasedPostModelRef is fd1a287^, an unreleased trunk parent sitting atop unreleased al-model (e36c4b3).
// It already models watcher_rules and terminal_changed_at, yet still drops unknown frontmatter such as
// future_scalar until fd1a287 lands. It is never shipped, so it is secondary evidence only.
const unreleasedPostModelRef = "1bb8b61933da6c85584c29bdd109197cbe1b5b3d"

// featureKeys are the keys a feature binary writes: two modeled fields and one unknown stand-in.
var featureKeys = []string{"watcher_rules", "terminal_changed_at", "future_scalar"}

// skewFrontmatter is the frontmatter a feature binary would write. It is raw YAML so the fixture does
// not depend on any model type. future_scalar stands in for a key no shipped binary models.
const skewFrontmatter = "watcher_rules:\n  alice:\n    states: [in_progress]\n    metadata: true\n" +
	"terminal_changed_at: 2026-12-20T09:30:00Z\nfuture_scalar: 7\n"

// buildSkewBinary builds ./cmd/flapboard from ref (the working tree when ref is empty) with the given
// build tags, if any.
func buildSkewBinary(t *testing.T, ref string, tags ...string) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	src := root
	if ref != "" {
		src = t.TempDir()
		cmd := exec.Command("sh", "-c", fmt.Sprintf("git -C %q archive %s | tar -x -C %q", root, ref, src))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git archive %s: %v\n%s", ref, err, out)
		}
	}
	bin := filepath.Join(t.TempDir(), "flapboard")
	args := []string{"build", "-o", bin}
	if len(tags) > 0 {
		args = append(args, "-tags", strings.Join(tags, ","))
	}
	cmd := exec.Command("go", append(args, "./cmd/flapboard")...)
	cmd.Dir = src
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build (%s): %v\n%s", ref, err, out)
	}
	return bin
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// skewRun runs one flapboard command against the hub in dir, authenticated as the tillr actor.
func skewRun(t *testing.T, bin, dir string, args ...string) {
	t.Helper()
	tok, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil {
		t.Fatal(err)
	}
	addr := strings.TrimSpace(readFileOrEmpty(t, filepath.Join(dir, "addr")))
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "FLAPBOARD_URL=http://"+addr,
		"FLAPBOARD_TOKEN="+strings.TrimSpace(string(tok)), "FLAPBOARD_ACTOR=tillr")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", bin, args, err, out)
	}
}

func readFileOrEmpty(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// skewHub starts bin serving dir (initialized on first use) and returns a stop function.
func skewHub(t *testing.T, bin, dir string, first bool) func() {
	t.Helper()
	addr := freeAddr(t)
	cfg := filepath.Join(dir, "config.yaml")
	if first {
		out, err := exec.Command(bin, "init", "-config", cfg, "-store", filepath.Join(dir, "store"),
			"-db", filepath.Join(dir, "flapboard.db"), "-bind", addr).CombinedOutput()
		if err != nil {
			t.Fatalf("init: %v\n%s", err, out)
		}
	} else {
		// Rewrite the bind address for this run; the store and token stay in place.
		b, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(b), "\n")
		for i, l := range lines {
			if strings.HasPrefix(l, "bind_addr:") {
				lines[i] = "bind_addr: " + addr
			}
		}
		if err := os.WriteFile(cfg, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "addr"), []byte(addr), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "serve", "-config", cfg, "-disable-web-ui")
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("hub did not start: %v\n%s", err, logs.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	return func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}
}

// ticketFileFor returns the single ticket.md whose directory starts with id (e.g. "TILLR-1-").
func ticketFileFor(t *testing.T, dir, id string) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "store", "*", id+"-*", "ticket.md"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("ticket %s: %v %v", id, matches, err)
	}
	return matches[0]
}

func frontmatterValues(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	fm, _, err := splitFrontmatter(raw)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := yaml.Unmarshal(fm, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// skewStep is one ordinary rewrite. After it runs, the ticket tracked as id must still carry the
// injected frontmatter; move changes id to the destination display ID.
type skewStep struct {
	name string
	args []string
	id   string // display ID the ticket has after this step
}

// runSkewRewrites files a ticket, injects feature frontmatter as a newer writer would, then runs each
// ordinary rewrite path (comment, ack, update, slug rename, move, merge) with bin. After every step it
// reads ticket.md from disk and calls check with the step name and parsed frontmatter.
//
// withMerge false skips the file-merge-source and merge steps, for binaries that predate merge.
func runSkewRewrites(t *testing.T, bin, dir string, withMerge bool, check func(step string, fm map[string]any, raw []byte)) {
	t.Helper()
	stop := skewHub(t, bin, dir, true)
	skewRun(t, bin, dir, "adopt", "tillr")
	skewRun(t, bin, dir, "adopt", "other")
	skewRun(t, bin, dir, "file", "--project", "tillr", "--title", "Skew", "--body", "x")
	stop()

	ticket := ticketFileFor(t, dir, "TILLR-1")
	raw, err := os.ReadFile(ticket)
	if err != nil {
		t.Fatal(err)
	}
	// Insert before the closing frontmatter delimiter.
	cut := strings.Index(string(raw)[4:], "\n---\n") + 5
	if err := os.WriteFile(ticket, []byte(string(raw)[:cut]+skewFrontmatter+string(raw)[cut:]), 0o644); err != nil {
		t.Fatal(err)
	}
	injected, err := os.ReadFile(ticket)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range featureKeys {
		if _, ok := frontmatterValues(t, injected)[k]; !ok {
			t.Fatalf("injected ticket.md lacks %s before any rewrite:\n%s", k, injected)
		}
	}

	stop = skewHub(t, bin, dir, false)
	defer stop()
	steps := []skewStep{
		{"comment", []string{"comment", "TILLR-1", "--body", "hello"}, "TILLR-1"},
		{"ack", []string{"ack", "TILLR-1"}, "TILLR-1"},
		{"update", []string{"update", "TILLR-1", "--priority", "high"}, "TILLR-1"},
		{"slug rename", []string{"update", "TILLR-1", "--slug", "renamed"}, "TILLR-1"},
		{"move", []string{"move", "TILLR-1", "--to", "other"}, "OTHER-1"},
		{"file merge source", []string{"file", "--project", "other", "--title", "Dup", "--body", "y"}, ""},
		{"merge", []string{"merge", "OTHER-2", "--into", "OTHER-1"}, "OTHER-1"},
	}
	for _, s := range steps {
		if !withMerge && (s.name == "file merge source" || s.name == "merge") {
			continue
		}
		if s.id == "" {
			skewRun(t, bin, dir, s.args...)
			continue
		}
		skewRun(t, bin, dir, s.args...)
		raw, err := os.ReadFile(ticketFileFor(t, dir, s.id))
		if err != nil {
			t.Fatal(err)
		}
		check(s.name, frontmatterValues(t, raw), raw)
	}
}

// runPreBridgeDropCase runs the pre-bridge binary built from ref against a disposable store and proves that
// every feature key is dropped by the first ordinary rewrite (comment) and stays absent through every later
// rewrite. The binary is real (git archive build) and the frontmatter is raw YAML, with no decoder mock.
func runPreBridgeDropCase(t *testing.T, ref string, withMerge bool) {
	t.Helper()
	bin := buildSkewBinary(t, ref)
	firstSeen := map[string]string{} // key -> step where it was first absent
	runSkewRewrites(t, bin, t.TempDir(), withMerge, func(step string, fm map[string]any, raw []byte) {
		for _, k := range featureKeys {
			_, present := fm[k]
			if !present {
				if _, seen := firstSeen[k]; !seen {
					firstSeen[k] = step
					t.Logf("pre-bridge writer %s dropped %s at step %q", ref, k, step)
				}
				continue
			}
			if _, gone := firstSeen[k]; gone {
				t.Fatalf("%s reappeared at %q after being dropped at %q; raw:\n%s", k, step, firstSeen[k], raw)
			}
		}
	})
	for _, k := range featureKeys {
		step, ok := firstSeen[k]
		if !ok {
			t.Fatalf("pre-bridge writer %s kept %s through every rewrite; the rollback hazard is gone, revisit the release gate", ref, k)
		}
		if step != "comment" {
			t.Fatalf("pre-bridge writer %s dropped %s at %q, want the first ordinary rewrite (comment)", ref, k, step)
		}
	}
}

// TestPreBridgeWriterDropsFeatureFrontmatter proves the concrete loss that makes rollback past the bridge
// unsafe. Both pre-bridge boundaries drop watcher_rules, terminal_changed_at, and future_scalar on comment:
// the last pre-feature main revision (all six rewrites) and the immediately pre-bridge shipped release
// v0.1.0 (five rewrites, since merge postdates it).
func TestPreBridgeWriterDropsFeatureFrontmatter(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs pre-bridge binaries")
	}
	t.Run("last_pre_feature_main_64260b8", func(t *testing.T) {
		runPreBridgeDropCase(t, preBridgeRef, true)
	})
	t.Run("last_released_v0.1.0", func(t *testing.T) {
		runPreBridgeDropCase(t, preBridgeReleaseRef, false)
	})
}

// TestUnreleasedPostModelParentDropsUnknownFrontmatter is secondary evidence on the unreleased fd1a287^ trunk
// parent (1bb8b61). That commit already models watcher_rules and terminal_changed_at, inherited from
// unreleased al-model (e36c4b3) ahead of al-bridge, so it is not a loss of those fields. It still drops
// the unknown key future_scalar on the first comment, which is the defect fd1a287 fixes. It is not a
// shipped rollback boundary; v0.1.0 and 64260b8 are the pre-bridge boundaries.
func TestUnreleasedPostModelParentDropsUnknownFrontmatter(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the unreleased post-model binary")
	}
	bin := buildSkewBinary(t, unreleasedPostModelRef)
	var dropped bool
	runSkewRewrites(t, bin, t.TempDir(), true, func(step string, fm map[string]any, raw []byte) {
		if _, ok := fm["future_scalar"]; !ok && !dropped {
			dropped = true
			if step != "comment" {
				t.Fatalf("1bb8b61 dropped future_scalar at %q, want comment", step)
			}
			t.Logf("unreleased post-model parent dropped future_scalar at step %q", step)
		}
	})
	if !dropped {
		t.Fatal("unreleased post-model parent kept future_scalar through every rewrite; fd1a287 may already be in this ref, revisit the pin")
	}
}

// skewOutput runs one flapboard command against the hub in dir and returns its stdout.
func skewOutput(t *testing.T, bin, dir string, args ...string) []byte {
	t.Helper()
	tok, err := os.ReadFile(filepath.Join(dir, "token"))
	if err != nil {
		t.Fatal(err)
	}
	addr := strings.TrimSpace(readFileOrEmpty(t, filepath.Join(dir, "addr")))
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "FLAPBOARD_URL=http://"+addr,
		"FLAPBOARD_TOKEN="+strings.TrimSpace(string(tok)), "FLAPBOARD_ACTOR=tillr")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s %v: %v\n%s", bin, args, err, stderr.String())
	}
	return stdout.Bytes()
}

// TestBridgeWriterPreservesFeatureFrontmatterAcrossSkew runs the bridge binary (built with -tags
// bridge_only) through each ordinary rewrite and proves watcher_rules, terminal_changed_at, and the
// unknown future_scalar survive verbatim after every step. The bridge must also expose none of the
// feature surface: show --json omits the fields, --all-events is rejected, and watch help names no
// watch-on, unwatch-on, or all-events.
func TestBridgeWriterPreservesFeatureFrontmatterAcrossSkew(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the bridge binary")
	}
	bin := buildSkewBinary(t, "", "bridge_only")
	var want map[string]any
	if err := yaml.Unmarshal([]byte(skewFrontmatter), &want); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	runSkewRewrites(t, bin, dir, true, func(step string, fm map[string]any, raw []byte) {
		for k, v := range want {
			if !reflect.DeepEqual(fm[k], v) {
				t.Fatalf("bridge rewrite at %q changed %s: got %#v, want %#v\n%s", step, k, fm[k], v, raw)
			}
		}
	})

	stop := skewHub(t, bin, dir, false)
	defer func() { stop() }()
	var shown map[string]any
	if err := json.Unmarshal(skewOutput(t, bin, dir, "show", "OTHER-1", "--json"), &shown); err != nil {
		t.Fatalf("show --json: %v", err)
	}
	for k := range want {
		if _, ok := shown[k]; ok {
			t.Fatalf("bridge show --json emits %s", k)
		}
	}

	cmd := exec.Command(bin, "watch", "--for", "tillr", "--all-events", "--once")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("bridge accepted --all-events:\n%s", out)
	}
	help, _ := exec.Command(bin, "watch", "-h").CombinedOutput()
	for _, banned := range []string{"watch-on", "unwatch-on", "all-events"} {
		if strings.Contains(string(help), banned) {
			t.Fatalf("bridge watch help mentions %q:\n%s", banned, help)
		}
	}

	// The pre-bridge CLI is safe as a read-only client of a feature hub: it can display
	// a ticket whose response now contains watcher_rules. Never run its daemon on this store.
	feature := buildSkewBinary(t, "")
	oldClient := buildSkewBinary(t, preBridgeReleaseRef)
	stop()
	stop = func() {}
	stop = skewHub(t, feature, dir, false)
	skewRun(t, feature, dir, "reindex")
	fresh := skewOutput(t, feature, dir, "show", "OTHER-1", "--json")
	if !bytes.Contains(fresh, []byte(`"watcher_rules"`)) {
		t.Fatalf("feature hub did not expose rule: %s", fresh)
	}
	legacy := skewOutput(t, oldClient, dir, "show", "OTHER-1")
	if !bytes.Contains(legacy, []byte("OTHER-1")) {
		t.Fatalf("pre-bridge client did not display ticket: %s", legacy)
	}
}

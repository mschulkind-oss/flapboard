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
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// preBridgeRef is the immediate pre-bridge revision (fd1a287^). Its typed writer drops any unknown key,
// so it is the baseline that proves the rollback hazard for frontmatter a newer binary writes.
const preBridgeRef = "1bb8b61933da6c85584c29bdd109197cbe1b5b3d"

// modelLessRef predates the lifecycle model fields entirely (e36c4b3^, the last pre-al-model writer). Its
// writer drops watcher_rules and terminal_changed_at on the first ordinary rewrite; this is the concrete
// rollback hazard for the feature.
const modelLessRef = "64260b80b9265e8ccd913488500516e22e70c588"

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
func runSkewRewrites(t *testing.T, bin, dir string, check func(step string, fm map[string]any, raw []byte)) {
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

// TestPreBridgeWriterDropsUnknownFrontmatter runs the immediate pre-bridge binary against a disposable
// store and proves the concrete loss that makes rollback past the bridge unsafe: an unknown key that a
// newer binary wrote is gone after the first ordinary rewrite.
func TestPreBridgeWriterDropsUnknownFrontmatter(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the pre-bridge binary")
	}
	bin := buildSkewBinary(t, preBridgeRef)
	var dropped bool
	runSkewRewrites(t, bin, t.TempDir(), func(step string, fm map[string]any, raw []byte) {
		if _, ok := fm["future_scalar"]; !ok && !dropped {
			dropped = true
			t.Logf("pre-bridge writer dropped future_scalar at step %q", step)
		}
	})
	if !dropped {
		t.Fatal("pre-bridge writer kept future_scalar through every rewrite; the rollback hazard is gone, revisit the release gate")
	}
}

// TestModelLessWriterDropsFeatureFrontmatter runs the pre-model writer (64260b8) and proves the feature
// fields themselves are lost on rewrite, which is why rolling back past the bridge is unsafe.
func TestModelLessWriterDropsFeatureFrontmatter(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the model-less binary")
	}
	bin := buildSkewBinary(t, modelLessRef)
	var lost []string
	runSkewRewrites(t, bin, t.TempDir(), func(step string, fm map[string]any, raw []byte) {
		for _, k := range []string{"watcher_rules", "terminal_changed_at"} {
			if _, ok := fm[k]; !ok && !slices.Contains(lost, k) {
				lost = append(lost, k)
				t.Logf("model-less writer dropped %s at step %q", k, step)
			}
		}
	})
	if len(lost) != 2 {
		t.Fatalf("model-less writer kept feature fields %v; revisit the release gate", lost)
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
	runSkewRewrites(t, bin, dir, func(step string, fm map[string]any, raw []byte) {
		for k, v := range want {
			if !reflect.DeepEqual(fm[k], v) {
				t.Fatalf("bridge rewrite at %q changed %s: got %#v, want %#v\n%s", step, k, fm[k], v, raw)
			}
		}
	})

	stop := skewHub(t, bin, dir, false)
	defer stop()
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
}

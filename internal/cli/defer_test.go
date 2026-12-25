package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestWatchHelpDocumentsDelegatedTriage(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := Run([]string{"watch", "--help"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("watch --help exit=%d stderr=%s", code, errBuf.String())
	}
	combined := out.String() + errBuf.String()
	for _, want := range []string{
		"--since <epoch>:<seq>",
		"Delegated triage:",
		"--cursor-file <path>",
		"flapboard defer <ID> --revision <token> --ttl <dur>",
		"flapboard watch --ticket <ID> --grace <dur> --once --json",
	} {
		if !strings.Contains(combined, want) {
			t.Fatalf("watch --help missing %q:\n%s", want, combined)
		}
	}
}

func TestDeferCLIValidationAndSkew(t *testing.T) {
	t.Setenv("FLAPBOARD_TOKEN", "tok")
	t.Setenv("FLAPBOARD_ACTOR", "project:alpha/agent")

	hits := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.NotFound(w, r)
	}))
	defer ts.Close()
	t.Setenv("FLAPBOARD_URL", ts.URL)

	// Client-side validation rejects bad invocations without hitting the hub.
	for _, args := range [][]string{
		{"defer"},
		{"defer", "ALPHA-1", "ALPHA-2", "--revision", "ALPHA-1~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z"},
		{"defer", "ALPHA-1"},
		{"defer", "ALPHA-1", "--cancel", "--revision", "ALPHA-1~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z"},
		{"defer", "ALPHA-1", "--cancel", "--ttl", "5m"},
		{"defer", "ALPHA-1", "--revision", "ALPHA-1~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z", "--ttl", ""},
		{"defer", "ALPHA-1", "--revision", "ALPHA-1~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z", "--ttl", "0s"},
		{"defer", "ALPHA-1", "--revision", "ALPHA-1~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z", "--ttl", "-5s"},
	} {
		var out, errBuf bytes.Buffer
		if code := Run(args, strings.NewReader(""), &out, &errBuf); code == 0 {
			t.Fatalf("Run(%v) unexpectedly succeeded: stdout=%s", args, out.String())
		}
	}
	if hits != 0 {
		t.Fatalf("expected 0 HTTP requests for invalid CLI args, got %d", hits)
	}

	// Plain 404 from an older hub fails closed with version-skew error and never falls back to ack.
	var out, errBuf bytes.Buffer
	code := Run([]string{"defer", "ALPHA-1", "--revision", "ALPHA-1~2026-01-01T00:00:00Z~c0~2026-01-01T00:00:00Z"}, strings.NewReader(""), &out, &errBuf)
	if code == 0 {
		t.Fatal("expected non-zero exit on plain 404")
	}
	if !strings.Contains(errBuf.String(), "version skew") || !strings.Contains(errBuf.String(), "nothing was written") {
		t.Fatalf("expected version-skew message, got: %s", errBuf.String())
	}
	if hits != 1 {
		t.Fatalf("expected exactly 1 request (no fallback), got %d", hits)
	}
}

func TestDelegatedTriageCLIEndToEndWatchHandoffAndCrashRecovery(t *testing.T) {
	dir := t.TempDir()
	storePath := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	st, err := store.NewMarkdownStore(storePath)
	if err != nil {
		t.Fatalf("store.NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(dbPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	const token = "test-defer-token"
	cfg := &config.Config{
		StoreDir: storePath,
		DBPath:   dbPath,
		Tokens:   []config.TokenEntry{{Name: "test", Value: token}},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	defer func() { _ = h.Close() }()

	srv, err := server.New(h, server.Options{TrustActorHeader: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	for _, slug := range []string{"alpha", "beta"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, Actor: "human"}); err != nil {
			t.Fatalf("adopt %s: %v", slug, err)
		}
	}
	tkA, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "alpha",
		Title:   "Delegated ticket A",
		Kind:    "bug",
		Actor:   "project:beta/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket(A): %v", err)
	}

	t.Setenv("FLAPBOARD_URL", ts.URL)
	t.Setenv("FLAPBOARD_TOKEN", token)
	t.Setenv("FLAPBOARD_ACTOR", "project:alpha/agent")
	cursorPath := filepath.Join(dir, "alpha.cursor.json")

	// Turn 1: primary watcher starts with --cursor-file and wakes on ticket A with revision token.
	var out1, err1 bytes.Buffer
	if code := Run([]string{"watch", "--for", "alpha", "--cursor-file", cursorPath, "--once", "--json"}, strings.NewReader(""), &out1, &err1); code != 0 {
		t.Fatalf("watch turn 1 failed: code=%d stderr=%s", code, err1.String())
	}
	var wake1 map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out1.Bytes()), &wake1); err != nil {
		t.Fatalf("parse wake1 (%q): %v", out1.String(), err)
	}
	revA, _ := wake1["revision"].(string)
	if wake1["ticket_id"] != tkA.ID || revA == "" {
		t.Fatalf("expected wake1 for %s with revision, got %+v", tkA.ID, wake1)
	}

	// Parent delegates A to a short-lived worker by deferring its revision for 600ms.
	var defOut, defErr bytes.Buffer
	if code := Run([]string{"defer", tkA.ID, "--revision", revA, "--ttl", "600ms", "--as", "project:alpha/agent"}, strings.NewReader(""), &defOut, &defErr); code != 0 {
		t.Fatalf("defer failed: code=%d stderr=%s", code, defErr.String())
	}
	if !strings.Contains(defOut.String(), "deferred "+tkA.DisplayID()) {
		t.Fatalf("unexpected defer output: %q", defOut.String())
	}

	// Attention hides A with footer; --include-deferred reveals it.
	var attOut, attErr bytes.Buffer
	if code := Run([]string{"attention", "--for", "alpha"}, strings.NewReader(""), &attOut, &attErr); code != 0 {
		t.Fatalf("attention failed: code=%d stderr=%s", code, attErr.String())
	}
	if !strings.Contains(attOut.String(), "1 deferred item(s) hidden") {
		t.Fatalf("expected hidden deferred footer, got: %q", attOut.String())
	}
	var incOut, incErr bytes.Buffer
	if code := Run([]string{"attention", "--for", "alpha", "--include-deferred"}, strings.NewReader(""), &incOut, &incErr); code != 0 {
		t.Fatalf("attention --include-deferred failed: code=%d stderr=%s", code, incErr.String())
	}
	if !strings.Contains(incOut.String(), "[deferred until ") {
		t.Fatalf("expected [deferred until ...] marker, got: %q", incOut.String())
	}
	if !strings.Contains(incOut.String(), "revision="+revA) {
		t.Fatalf("expected text attention to show revision=%s, got: %q", revA, incOut.String())
	}

	// Unrelated ticket B arrives: parent re-arms and wakes on B (never repeating A).
	tkB, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "alpha",
		Title:   "Unrelated ticket B",
		Kind:    "task",
		Actor:   "project:beta/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket(B): %v", err)
	}
	// Resume before A as well as from the saved wake: suppression must come
	// from the hub, not just from a cursor already having seen A.
	for _, resume := range [][]string{
		nil,
		{"--since", "0"},
		{"--after-seq", "0"},
		{"--cursor-file", cursorPath},
	} {
		var out, stderr bytes.Buffer
		args := append([]string{"watch", "--for", "alpha", "--once", "--json"}, resume...)
		if code := Run(args, strings.NewReader(""), &out, &stderr); code != 0 {
			t.Fatalf("watch resume %v failed: code=%d stderr=%s", resume, code, stderr.String())
		}
		var wake map[string]any
		if err := json.Unmarshal(out.Bytes(), &wake); err != nil || wake["ticket_id"] != tkB.ID {
			t.Fatalf("watch resume %v: want only %s, got %q (decode: %v)", resume, tkB.ID, out.String(), err)
		}
	}

	// Worker handles B (advancing cursor past A), while A's worker dies!
	if _, err := h.AckTicket(tkB.ID, "project:alpha/agent", ""); err != nil {
		t.Fatalf("AckTicket(B): %v", err)
	}

	// Wait past A's 600ms TTL while parent is disconnected, then re-arm with the same --cursor-file.
	time.Sleep(750 * time.Millisecond)

	var out3, err3 bytes.Buffer
	if code := Run([]string{"watch", "--for", "alpha", "--cursor-file", cursorPath, "--once", "--json"}, strings.NewReader(""), &out3, &err3); code != 0 {
		t.Fatalf("watch turn 3 (recovery) failed: code=%d stderr=%s", code, err3.String())
	}
	var wake3 map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out3.Bytes()), &wake3); err != nil {
		t.Fatalf("parse wake3 (%q): %v", out3.String(), err)
	}
	if wake3["type"] != "attention.pending" || wake3["ticket_id"] != tkA.ID {
		t.Fatalf("expected recovered attention.pending for %s, got %+v", tkA.ID, wake3)
	}

	// Also verify post-reindex Seq==0 ticket recovery after cursor-file records SeenZeroSeq!
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	var out4, err4 bytes.Buffer
	if code := Run([]string{"watch", "--for", "alpha", "--cursor-file", cursorPath, "--once", "--json"}, strings.NewReader(""), &out4, &err4); code != 0 {
		t.Fatalf("watch post-reindex failed: code=%d stderr=%s", code, err4.String())
	}
	var wake4 map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out4.Bytes()), &wake4); err != nil {
		t.Fatalf("parse wake4 (%q): %v", out4.String(), err)
	}
	revA2, _ := wake4["revision"].(string)
	if wake4["ticket_id"] != tkA.ID || wake4["seq"] != float64(0) || revA2 == "" {
		t.Fatalf("expected seq=0 wake for %s after reindex, got %+v", tkA.ID, wake4)
	}
	// Defer seq-0 ticket for 200ms, let it expire while parent is disconnected, and verify recovery!
	var def2Out, def2Err bytes.Buffer
	if code := Run([]string{"defer", tkA.ID, "--revision", revA2, "--ttl", "200ms", "--as", "project:alpha/agent"}, strings.NewReader(""), &def2Out, &def2Err); code != 0 {
		t.Fatalf("defer post-reindex failed: code=%d stderr=%s", code, def2Err.String())
	}
	time.Sleep(350 * time.Millisecond)
	var out5, err5 bytes.Buffer
	if code := Run([]string{"watch", "--for", "alpha", "--cursor-file", cursorPath, "--once", "--json"}, strings.NewReader(""), &out5, &err5); code != 0 {
		t.Fatalf("watch post-reindex recovery failed: code=%d stderr=%s", code, err5.String())
	}
	var wake5 map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out5.Bytes()), &wake5); err != nil {
		t.Fatalf("parse wake5 (%q): %v", out5.String(), err)
	}
	if wake5["ticket_id"] != tkA.ID || wake5["seq"].(float64) <= 0 {
		t.Fatalf("expected seq>0 recovery wake for originally seq==0 ticket %s, got %+v", tkA.ID, wake5)
	}
}

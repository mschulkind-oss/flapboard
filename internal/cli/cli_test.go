package cli

import (
	"bytes"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestCLIEndToEndWorkflow(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")

	// 1. flapboard init
	var out, errBuf bytes.Buffer
	code := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("init failed (%d): %s", code, errBuf.String())
	}

	// 2. flapboard doctor
	out.Reset()
	errBuf.Reset()
	code = Run([]string{"doctor", "--config", cfgPath}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("doctor failed (%d): out=%s err=%s", code, out.String(), errBuf.String())
	}

	// Spin up test server backed by initialized config.
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("ResolveTokens: %v", err)
	}
	tok := tokens[0]

	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	defer func() { _ = h.Close() }()

	srv, err := server.New(h, server.Options{})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runCLI := func(args ...string) string {
		t.Helper()
		var stdout, stderr bytes.Buffer
		full := append(args, "--url", ts.URL, "--token", tok)
		rc := Run(full, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("cli %v failed (%d): stdout=%s stderr=%s", args, rc, stdout.String(), stderr.String())
		}
		return stdout.String()
	}

	// 3. file
	displayID := strings.TrimSpace(runCLI(
		"file", "--project", "tillr", "--kind", "bug",
		"--title", "SSE reconnect drops events",
		"--body", "Repro steps with Last-Event-ID",
		"--label", "repro-attached",
		"--context", "source_repo=consumer",
		"--as", "project:consumer/agent",
	))
	if displayID != "TILLR-1-sse-reconnect-drops-events" {
		t.Fatalf("file returned %q", displayID)
	}

	// 4. comment using short case-insensitive ID
	runCLI("comment", "tillr-1", "--body", "Confirmed on Linux", "--as", "upstream/agent")

	// 5. update using full slugged ID
	upd := runCLI("update", displayID, "--status", "triaged", "--assignee", "upstream/agent", "--as", "upstream/agent")
	if !strings.Contains(upd, "triaged") {
		t.Fatalf("unexpected update output: %q", upd)
	}

	// 6. search via FTS5 (matches comment text)
	srch := runCLI("search", "Confirmed", "--project", "tillr")
	if !strings.Contains(srch, displayID) {
		t.Fatalf("search output missing ticket: %q", srch)
	}

	// 7. show
	shown := runCLI("show", "TILLR-1")
	if !strings.Contains(shown, "Confirmed on Linux") {
		t.Fatalf("show output missing comment: %q", shown)
	}

	// 8. watch --since 0 --once --json
	watched := runCLI("watch", "--project", "tillr", "--since", "0", "--once", "--json")
	if !strings.Contains(watched, `"ticket_id":"TILLR-1"`) {
		t.Fatalf("watch output missing TILLR-1: %q", watched)
	}

	// 9. reindex over HTTP
	reidx := runCLI("reindex")
	if !strings.Contains(reidx, "Reindexed 1 tickets") {
		t.Fatalf("unexpected reindex output: %q", reidx)
	}

	// 10. FLAPBOARD_TOKEN_FILE resolution
	t.Setenv("FLAPBOARD_TOKEN", "")
	t.Setenv("FLAPBOARD_TOKEN_FILE", filepath.Join(dir, "token"))
	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"show", "TILLR-1", "--url", ts.URL}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("show via FLAPBOARD_TOKEN_FILE failed (%d): %s", rc, stderr.String())
	}
}

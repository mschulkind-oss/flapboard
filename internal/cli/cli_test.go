package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
	githubsync "github.com/mschulkind-oss/flapboard/internal/sync/github"
	"github.com/mschulkind-oss/flapboard/internal/web"
)

func TestCLIEndToEndWorkflow(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")

	// Pick an ephemeral free port so doctor's bind_addr check does not collide
	// with a live flapboard instance or proxy listening on default :8311.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	bindAddr := ln.Addr().String()
	_ = ln.Close()

	// 1. flapboard init
	var out, errBuf bytes.Buffer
	code := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath, "--bind", bindAddr}, strings.NewReader(""), &out, &errBuf)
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

	// 3. adopt tillr before filing into it
	adoptedTillr := runCLI("adopt", "tillr", "--name", "tillr", "--as", "maintainer")
	if !strings.Contains(adoptedTillr, "Adopted tillr (prefix TILLR)") {
		t.Fatalf("unexpected adopt output: %q", adoptedTillr)
	}

	// 4. file into tillr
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

	// 5. comment using short case-insensitive ID
	runCLI("comment", "tillr-1", "--body", "Confirmed on Linux", "--as", "upstream/agent")

	// 6. update using full slugged ID
	upd := runCLI("update", displayID, "--status", "triaged", "--as", "upstream/agent")
	if !strings.Contains(upd, "triaged") {
		t.Fatalf("unexpected update output: %q", upd)
	}

	// 7. search via FTS5 (matches comment text)
	srch := runCLI("search", "Confirmed", "--project", "tillr")
	if !strings.Contains(srch, displayID) {
		t.Fatalf("search output missing ticket: %q", srch)
	}

	// 8. show
	shown := runCLI("show", "TILLR-1")
	if !strings.Contains(shown, "Confirmed on Linux") {
		t.Fatalf("show output missing comment: %q", shown)
	}

	// 9. watch --since 0 --once --json
	watched := runCLI("watch", "--project", "tillr", "--since", "0", "--once", "--json")
	if !strings.Contains(watched, `"ticket_id":"TILLR-1"`) {
		t.Fatalf("watch output missing TILLR-1: %q", watched)
	}

	// 10. file without --project -> built-in inbox holding queue
	inboxID := strings.TrimSpace(runCLI(
		"file",
		"--title", "Polyclav MIDI sync jitter",
		"--body", "@polyclav: Clock drift observed on USB MIDI",
		"--as", "project:consumer/agent",
	))
	if !strings.HasPrefix(inboxID, "INBOX-1-") {
		t.Fatalf("inbox file returned %q, want INBOX-1-...", inboxID)
	}

	// 11. adopt polyclav with custom prefix, searchable metadata, and --from-inbox query
	adoptedPC := runCLI(
		"adopt", "polyclav",
		"--name", "Polyclav",
		"--prefix", "PC",
		"--repo", "github.com/mschulkind-oss/polyclav",
		"--keyword", "midi",
		"--keyword", "synth",
		"--meta", "lang=rust",
		"--from-inbox", "MIDI",
		"--as", "maintainer",
	)
	if !strings.Contains(adoptedPC, "Adopted polyclav (prefix PC)") || !strings.Contains(adoptedPC, "moved PC-1-") {
		t.Fatalf("unexpected polyclav adopt output: %q", adoptedPC)
	}

	// 11b. enrich project metadata and search projects
	updProj := runCLI(
		"projects", "update", "polyclav",
		"--add-keyword", "audio",
		"--meta", "hardware=usb",
		"--as", "maintainer",
	)
	if !strings.Contains(updProj, "Updated polyclav") {
		t.Fatalf("unexpected projects update output: %q", updProj)
	}
	foundProj := runCLI("projects", "--query", "audio rust")
	if !strings.Contains(foundProj, "polyclav") || strings.Contains(foundProj, "tillr") {
		t.Fatalf("projects --query output unexpected: %q", foundProj)
	}

	// 11c. branching comments, resolve/reopen, and show --thread
	c2Out := runCLI("comment", "TILLR-1", "--reply-to", "c1", "--body", "Can you share the stack trace?", "--as", "upstream/agent")
	if !strings.Contains(c2Out, "comment c2 added to TILLR-1 (reply to c1)") {
		t.Fatalf("unexpected c2 output: %q", c2Out)
	}
	c3Out := runCLI("comment", "TILLR-1", "--reply-to", "c2", "--body", "Attached trace here.", "--as", "project:consumer/agent")
	if !strings.Contains(c3Out, "comment c3 added to TILLR-1 (reply to c2)") {
		t.Fatalf("unexpected c3 output: %q", c3Out)
	}
	resOut := runCLI("comment", "resolve", "TILLR-1", "c2", "--as", "upstream/agent")
	if !strings.Contains(resOut, "comment c2 on TILLR-1 resolved") {
		t.Fatalf("unexpected resolve output: %q", resOut)
	}
	threadShow := runCLI("show", "TILLR-1", "--thread", "c2")
	if !strings.Contains(threadShow, "[c2]") || !strings.Contains(threadShow, "[RESOLVED by upstream/agent]") || !strings.Contains(threadShow, "[c3]") || strings.Contains(threadShow, "[c1]") {
		t.Fatalf("unexpected show --thread c2 output:\n%s", threadShow)
	}
	reopenOut := runCLI("comment", "reopen", "TILLR-1", "c2", "--as", "project:consumer/agent")
	if !strings.Contains(reopenOut, "comment c2 on TILLR-1 reopened") {
		t.Fatalf("unexpected reopen output: %q", reopenOut)
	}

	// 12. show INBOX-1 resolves via alias to PC-1
	shownAlias := runCLI("show", "INBOX-1")
	if !strings.Contains(shownAlias, "PC-1-") || !strings.Contains(shownAlias, "Project:  polyclav") {
		t.Fatalf("show INBOX-1 did not resolve to PC-1: %q", shownAlias)
	}

	// 13. projects lists inbox, polyclav, tillr
	projs := runCLI("projects")
	for _, want := range []string{"inbox", "polyclav", "tillr"} {
		if !strings.Contains(projs, want) {
			t.Fatalf("projects output missing %q: %q", want, projs)
		}
	}

	// 14. move ticket between adopted projects
	movedOut := strings.TrimSpace(runCLI("move", "PC-1", "--to", "tillr", "--as", "maintainer"))
	if !strings.HasPrefix(movedOut, "PC-1 -> TILLR-2-") {
		t.Fatalf("unexpected move output: %q", movedOut)
	}

	// 15. reindex over HTTP
	reidx := runCLI("reindex")
	if !strings.Contains(reidx, "Reindexed 2 tickets") {
		t.Fatalf("unexpected reindex output: %q", reidx)
	}

	// 16. FLAPBOARD_TOKEN_FILE resolution
	t.Setenv("FLAPBOARD_TOKEN", "")
	t.Setenv("FLAPBOARD_TOKEN_FILE", filepath.Join(dir, "token"))
	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"show", "TILLR-1", "--url", ts.URL}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("show via FLAPBOARD_TOKEN_FILE failed (%d): %s", rc, stderr.String())
	}
}

func initDoctorTestConfig(t *testing.T, bindAddr string) string {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	var out, errBuf bytes.Buffer
	code := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath, "--bind", bindAddr}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("init failed (%d): %s", code, errBuf.String())
	}
	return cfgPath
}

func TestDoctorBindAddrFreePort(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	cfgPath := initDoctorTestConfig(t, addr)
	var out, errBuf bytes.Buffer
	code := Run([]string{"doctor", "--config", cfgPath}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("doctor failed (%d): out=%s err=%s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "bind_addr available") {
		t.Fatalf("expected bind_addr available in output, got:\n%s", out.String())
	}
}

func TestDoctorBindAddrFlapboardRunning(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","epoch":"epoch-123","head_seq":0,"store_mode":"local"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	cfgPath := initDoctorTestConfig(t, ts.Listener.Addr().String())
	var out, errBuf bytes.Buffer
	code := Run([]string{"doctor", "--config", cfgPath}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("doctor failed (%d): out=%s err=%s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "flapboard already running") {
		t.Fatalf("expected flapboard already running in output, got:\n%s", out.String())
	}
}

func TestDoctorBindAddrForeignCollision(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "")
	t.Run("foreign HTTP service without flapboard epoch", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("not flapboard"))
		}))
		defer ts.Close()

		addr := ts.Listener.Addr().String()
		cfgPath := initDoctorTestConfig(t, addr)
		var out, errBuf bytes.Buffer
		code := Run([]string{"doctor", "--config", cfgPath}, strings.NewReader(""), &out, &errBuf)
		if code == 0 {
			t.Fatalf("expected doctor to fail on foreign HTTP collision, got exit 0:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "port collision") || !strings.Contains(out.String(), addr) {
			t.Fatalf("expected clear port collision error naming %s, got:\n%s", addr, out.String())
		}
	})

	t.Run("foreign HTTP 200 JSON missing epoch", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}))
		defer ts.Close()

		addr := ts.Listener.Addr().String()
		cfgPath := initDoctorTestConfig(t, addr)
		var out, errBuf bytes.Buffer
		code := Run([]string{"doctor", "--config", cfgPath}, strings.NewReader(""), &out, &errBuf)
		if code == 0 {
			t.Fatalf("expected doctor to fail when /v1/health lacks epoch, got exit 0:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "port collision") || !strings.Contains(out.String(), addr) {
			t.Fatalf("expected clear port collision error naming %s, got:\n%s", addr, out.String())
		}
	})

	t.Run("non-HTTP TCP listener", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen: %v", err)
		}
		defer func() { _ = ln.Close() }()

		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				conn, aerr := ln.Accept()
				if aerr != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		addr := ln.Addr().String()
		cfgPath := initDoctorTestConfig(t, addr)
		var out, errBuf bytes.Buffer
		code := Run([]string{"doctor", "--config", cfgPath}, strings.NewReader(""), &out, &errBuf)
		if code == 0 {
			t.Fatalf("expected doctor to fail on non-HTTP TCP collision, got exit 0:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "port collision") || !strings.Contains(out.String(), addr) {
			t.Fatalf("expected clear port collision error naming %s, got:\n%s", addr, out.String())
		}
	})
}

func TestWatchReconnectOnEOFOnceJSON(t *testing.T) {
	var attempts atomic.Int32
	var mu sync.Mutex
	var seenSince, seenLastEventID []string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		mu.Lock()
		seenSince = append(seenSince, r.URL.Query().Get("since"))
		seenLastEventID = append(seenLastEventID, r.Header.Get("Last-Event-ID"))
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		if n == 1 {
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			return
		}

		_, _ = fmt.Fprint(w, "id: ep1:7\nevent: ticket.created\ndata: {\"seq\":7,\"epoch\":\"ep1\",\"type\":\"ticket.created\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-7\",\"display_id\":\"TILLR-7-demo\",\"status\":\"open\",\"actor\":\"agent\"}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	rc := Run([]string{"watch", "--all", "--url", ts.URL, "--token", "tok", "--since", "ep1:5", "--once", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("watch failed (%d): stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected 2 connection attempts, got %d", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seenSince) != 2 || seenSince[1] != "ep1:5" {
		t.Fatalf("expected reconnect since=ep1:5, got %v", seenSince)
	}
	if len(seenLastEventID) != 2 || seenLastEventID[1] != "ep1:5" {
		t.Fatalf("expected reconnect Last-Event-ID=ep1:5, got %v", seenLastEventID)
	}
	if !strings.Contains(stdout.String(), `"ticket_id":"TILLR-7"`) {
		t.Fatalf("expected TILLR-7 event on stdout, got %q", stdout.String())
	}
}

func TestWatchReconnectAdvancesCursorAndRespectsContextCancel(t *testing.T) {
	var attempts atomic.Int32
	var mu sync.Mutex
	var seenSince, seenLastEventID []string
	thirdConnected := make(chan struct{})

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		mu.Lock()
		seenSince = append(seenSince, r.URL.Query().Get("since"))
		seenLastEventID = append(seenLastEventID, r.Header.Get("Last-Event-ID"))
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		switch n {
		case 1:
			_, _ = fmt.Fprint(w, "id: ep1:10\nevent: ticket.created\ndata: {\"seq\":10,\"epoch\":\"ep1\",\"type\":\"ticket.created\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-10\",\"display_id\":\"TILLR-10-first\",\"status\":\"open\",\"actor\":\"agent\"}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		case 2:
			_, _ = fmt.Fprint(w, "id: ep1:11\nevent: ticket.updated\ndata: {\"seq\":11,\"epoch\":\"ep1\",\"type\":\"ticket.updated\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-10\",\"display_id\":\"TILLR-10-first\",\"status\":\"triaged\",\"actor\":\"agent\"}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		default:
			close(thirdConnected)
			<-r.Context().Done()
		}
	}))
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var stdout bytes.Buffer
	errCh := make(chan error, 1)
	go func() {
		errCh <- watchStream(ctx, watchConfig{
			client:         &apiClient{baseURL: ts.URL, token: "tok"},
			query:          url.Values{},
			once:           false,
			asJSON:         true,
			initialBackoff: 10 * time.Millisecond,
			maxBackoff:     50 * time.Millisecond,
		}, &stdout)
	}()

	select {
	case <-thirdConnected:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for third reconnect")
	}
	cancel()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("watchStream returned unexpected error on cancel: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for watchStream to exit after cancel")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seenSince) < 3 || seenSince[1] != "ep1:10" || seenSince[2] != "ep1:11" {
		t.Fatalf("unexpected since cursors across reconnects: %v", seenSince)
	}
	if len(seenLastEventID) < 3 || seenLastEventID[1] != "ep1:10" || seenLastEventID[2] != "ep1:11" {
		t.Fatalf("unexpected Last-Event-ID cursors across reconnects: %v", seenLastEventID)
	}
	out := stdout.String()
	if !strings.Contains(out, `"seq":10`) || !strings.Contains(out, `"seq":11`) {
		t.Fatalf("expected both events on stdout, got %q", out)
	}
}

func TestWatchOnceNeverExitsZeroWithoutEventOnCancel(t *testing.T) {
	var attempts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()

	var stdout bytes.Buffer
	err := watchStream(ctx, watchConfig{
		client:         &apiClient{baseURL: ts.URL, token: "tok"},
		query:          url.Values{},
		once:           true,
		asJSON:         true,
		initialBackoff: 10 * time.Millisecond,
		maxBackoff:     20 * time.Millisecond,
	}, &stdout)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("expected empty stdout, got %q", stdout.String())
	}
	if attempts.Load() < 2 {
		t.Fatalf("expected multiple reconnect attempts before timeout, got %d", attempts.Load())
	}
}

func TestWatchExcludeActorOnce(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		events := []string{
			"id: ep1:1\nevent: ticket.created\ndata: {\"seq\":1,\"epoch\":\"ep1\",\"type\":\"ticket.created\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-1\",\"display_id\":\"TILLR-1-self\",\"status\":\"open\",\"actor\":\"project:consumer/agent\"}\n\n",
			"id: ep1:2\nevent: comment.created\ndata: {\"seq\":2,\"epoch\":\"ep1\",\"type\":\"comment.created\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-2\",\"display_id\":\"TILLR-2-bot\",\"status\":\"open\",\"actor\":\"other/bot\"}\n\n",
			"id: ep1:3\nevent: ticket.updated\ndata: {\"seq\":3,\"epoch\":\"ep1\",\"type\":\"ticket.updated\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-3\",\"display_id\":\"TILLR-3-human\",\"status\":\"triaged\",\"actor\":\"maintainer\"}\n\n",
		}
		for _, ev := range events {
			_, _ = fmt.Fprint(w, ev)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	rc := Run([]string{
		"watch", "--all", "--url", ts.URL, "--token", "tok",
		"--exclude-actor", "project:consumer/agent",
		"--exclude-actor", "other/bot",
		"--once", "--json",
	}, strings.NewReader(""), &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("watch failed (%d): stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}

	out := stdout.String()
	if strings.Contains(out, "TILLR-1") || strings.Contains(out, "TILLR-2") {
		t.Fatalf("expected excluded actor events to be skipped, got %q", out)
	}
	if !strings.Contains(out, `"ticket_id":"TILLR-3"`) {
		t.Fatalf("expected non-excluded TILLR-3 event on stdout, got %q", out)
	}
}

func TestWatchExcludeActorStreamingAndReconnectCursor(t *testing.T) {
	t.Run("streaming skips excluded actors and outputs non-excluded", func(t *testing.T) {
		var attempts atomic.Int32
		secondConnected := make(chan struct{})

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := attempts.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)

			if n == 1 {
				events := []string{
					"id: ep1:10\nevent: ticket.created\ndata: {\"seq\":10,\"epoch\":\"ep1\",\"type\":\"ticket.created\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-10\",\"display_id\":\"TILLR-10-first\",\"status\":\"open\",\"actor\":\"maintainer\"}\n\n",
					"id: ep1:11\nevent: comment.created\ndata: {\"seq\":11,\"epoch\":\"ep1\",\"type\":\"comment.created\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-10\",\"display_id\":\"TILLR-10-first\",\"status\":\"open\",\"actor\":\"project:tillr/agent\"}\n\n",
					"id: ep1:12\nevent: ticket.updated\ndata: {\"seq\":12,\"epoch\":\"ep1\",\"type\":\"ticket.updated\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-10\",\"display_id\":\"TILLR-10-first\",\"status\":\"triaged\",\"actor\":\"reviewer\"}\n\n",
				}
				for _, ev := range events {
					_, _ = fmt.Fprint(w, ev)
					if flusher != nil {
						flusher.Flush()
					}
				}
				return
			}
			close(secondConnected)
			<-r.Context().Done()
		}))
		defer ts.Close()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var stdout bytes.Buffer
		errCh := make(chan error, 1)
		go func() {
			errCh <- watchStream(ctx, watchConfig{
				client:         &apiClient{baseURL: ts.URL, token: "tok"},
				query:          url.Values{},
				excludeActors:  []string{"project:tillr/agent"},
				once:           false,
				asJSON:         true,
				initialBackoff: 10 * time.Millisecond,
				maxBackoff:     50 * time.Millisecond,
			}, &stdout)
		}()

		select {
		case <-secondConnected:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for reconnect")
		}
		cancel()

		if err := <-errCh; err != nil {
			t.Fatalf("watchStream returned error: %v", err)
		}
		out := stdout.String()
		if strings.Contains(out, `"seq":11`) {
			t.Fatalf("expected excluded actor event seq 11 to be skipped, got %q", out)
		}
		if !strings.Contains(out, `"seq":10`) || !strings.Contains(out, `"seq":12`) {
			t.Fatalf("expected non-excluded events seq 10 and 12, got %q", out)
		}
	})

	t.Run("once reconnects after excluded event EOF with updated cursor", func(t *testing.T) {
		var attempts atomic.Int32
		var mu sync.Mutex
		var seenSince []string

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := attempts.Add(1)
			mu.Lock()
			seenSince = append(seenSince, r.URL.Query().Get("since"))
			mu.Unlock()

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)

			if n == 1 {
				_, _ = fmt.Fprint(w, "id: ep1:20\nevent: comment.created\ndata: {\"seq\":20,\"epoch\":\"ep1\",\"type\":\"comment.created\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-20\",\"display_id\":\"TILLR-20-self\",\"status\":\"open\",\"actor\":\"project:tillr/agent\"}\n\n")
				if flusher != nil {
					flusher.Flush()
				}
				return
			}

			_, _ = fmt.Fprint(w, "id: ep1:21\nevent: ticket.updated\ndata: {\"seq\":21,\"epoch\":\"ep1\",\"type\":\"ticket.updated\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-21\",\"display_id\":\"TILLR-21-other\",\"status\":\"open\",\"actor\":\"maintainer\"}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		}))
		defer ts.Close()

		var stdout bytes.Buffer
		err := watchStream(context.Background(), watchConfig{
			client:         &apiClient{baseURL: ts.URL, token: "tok"},
			query:          url.Values{},
			excludeActors:  []string{"project:tillr/agent"},
			once:           true,
			asJSON:         true,
			initialBackoff: 10 * time.Millisecond,
			maxBackoff:     20 * time.Millisecond,
		}, &stdout)
		if err != nil {
			t.Fatalf("watchStream failed: %v", err)
		}
		if got := attempts.Load(); got != 2 {
			t.Fatalf("expected 2 attempts, got %d", got)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(seenSince) != 2 || seenSince[1] != "ep1:20" {
			t.Fatalf("expected reconnect since=ep1:20 past excluded event, got %v", seenSince)
		}
		out := stdout.String()
		if strings.Contains(out, "TILLR-20") || !strings.Contains(out, `"ticket_id":"TILLR-21"`) {
			t.Fatalf("unexpected stdout: %q", out)
		}
	})
}

func TestCLIWatchersAndCrossProjectWatch(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: "fb_cli_watchers"}},
	}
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

	srv, err := server.New(h, server.Options{HeartbeatInterval: 2 * time.Second})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runCLI := func(args ...string) string {
		t.Helper()
		var out, errBuf bytes.Buffer
		full := append(append([]string(nil), args...), "--url", ts.URL, "--token", "fb_cli_watchers")
		code := Run(full, strings.NewReader(""), &out, &errBuf)
		if code != 0 {
			t.Fatalf("flapboard %v failed (code %d): %s", args, code, errBuf.String())
		}
		return out.String()
	}

	runCLI("adopt", "proj-a", "--as", "admin")
	runCLI("adopt", "proj-b", "--as", "admin")

	// File ticket in proj-b as project:proj-a/agent -> auto-watched.
	out := runCLI("file", "--project", "proj-b", "--kind", "bug", "--title", "CLI watcher bug", "--as", "project:proj-a/agent", "--json")
	var filed map[string]any
	if err := json.Unmarshal([]byte(out), &filed); err != nil {
		t.Fatalf("unmarshal filed: %v", err)
	}
	tid := filed["id"].(string)

	// Comment with --no-watch does not add observer.
	runCLI("comment", tid, "--no-watch", "--body", "Observer note", "--as", "observer")

	// Update --add-watcher and --remove-watcher reflected in flapboard show.
	runCLI("update", tid, "--add-watcher", "project:proj-c/agent", "--as", "admin")
	showOut := runCLI("show", tid, "--comments=false")
	if !strings.Contains(showOut, "Watchers: project:proj-a/agent, project:proj-c/agent") {
		t.Fatalf("show missing expected Watchers line:\n%s", showOut)
	}
	if strings.Contains(showOut, "observer") {
		t.Fatalf("show should not include --no-watch observer:\n%s", showOut)
	}
	runCLI("update", tid, "--remove-watcher", "project:proj-c/agent", "--as", "admin")

	// Start cross-project watch with --project proj-a --watcher project:proj-a/agent --exclude-actor project:proj-a/agent --once --json.
	var watchOut, watchErr bytes.Buffer
	watchDone := make(chan int, 1)
	go func() {
		watchDone <- Run([]string{
			"watch", "--url", ts.URL, "--token", "fb_cli_watchers",
			"--project", "proj-a",
			"--watcher", "project:proj-a/agent",
			"--exclude-actor", "project:proj-a/agent",
			"--since", "0",
			"--once", "--json",
		}, strings.NewReader(""), &watchOut, &watchErr)
	}()

	// Wait briefly until the watcher connects, then comment as proj-b/agent.
	time.Sleep(50 * time.Millisecond)
	runCLI("comment", tid, "--body", "Reply from proj-b", "--as", "project:proj-b/agent")

	select {
	case code := <-watchDone:
		if code != 0 {
			t.Fatalf("watch exited %d: %s", code, watchErr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for cross-project watch --once; stderr=%s", watchErr.String())
	}

	got := watchOut.String()
	if !strings.Contains(got, `"type":"comment.created"`) || !strings.Contains(got, tid) {
		t.Fatalf("expected comment.created for %s, got %q", tid, got)
	}
	if strings.Contains(got, `"actor":"project:proj-a/agent"`) {
		t.Fatalf("self-echo should have been excluded, got %q", got)
	}
}

func TestWatchRequiresScope(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rc := Run([]string{"watch", "--url", "http://127.0.0.1:1", "--token", "tok"}, strings.NewReader(""), &stdout, &stderr)
	if rc == 0 {
		t.Fatalf("expected bare watch to fail, got rc=0")
	}
	if !strings.Contains(stderr.String(), "--for") {
		t.Fatalf("expected scope error mentioning --for, got %q", stderr.String())
	}
}

func TestAttentionAckAndWatchForCatchUp(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var outBuf, errBuf bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &outBuf, &errBuf); rc != 0 {
		t.Fatalf("init failed: %s", errBuf.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("resolve tokens: %v", err)
	}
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
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runCLI := func(args ...string) string {
		t.Helper()
		full := append(args, "--url", ts.URL, "--token", tokens[0])
		var o, e bytes.Buffer
		if rc := Run(full, strings.NewReader(""), &o, &e); rc != 0 {
			t.Fatalf("cli %v failed (%d): %s", args, rc, e.String())
		}
		return strings.TrimSpace(o.String())
	}

	runCLI("adopt", "proj-a", "--as", "project:proj-a/agent")
	runCLI("adopt", "proj-b", "--as", "project:proj-b/agent")
	runCLI("adopt", "proj-c", "--as", "project:proj-c/agent")

	tid := runCLI("file", "--project", "proj-b", "--kind", "bug", "--title", "Needs review", "--as", "project:proj-a/agent")
	time.Sleep(1100 * time.Millisecond)
	runCLI("comment", tid, "--body", "Looping in @proj-c for a quick check", "--as", "project:proj-b/agent")

	// proj-c should immediately see targeted_comment via `attention --for proj-c` and `watch --for proj-c --once --json`.
	attOut := runCLI("attention", "--for", "proj-c")
	if !strings.Contains(attOut, "targeted_comment") || !strings.Contains(attOut, tid) {
		t.Fatalf("attention output = %q, want targeted_comment for %s", attOut, tid)
	}

	watchOut := runCLI("watch", "--for", "proj-c", "--once", "--json")
	if !strings.Contains(watchOut, `"type":"attention.pending"`) || !strings.Contains(watchOut, `"reason":"targeted_comment"`) {
		t.Fatalf("watch --for catch-up = %q, want attention.pending targeted_comment", watchOut)
	}

	// Ack as proj-c clears proj-c's attention queue.
	runCLI("ack", tid, "--as", "project:proj-c/agent")
	attAfter := runCLI("attention", "--for", "proj-c")
	if !strings.Contains(attAfter, "no pending attention") {
		t.Fatalf("expected cleared attention for proj-c after ack, got %q", attAfter)
	}
}

func TestWatchForReconnectRunsAttentionCatchUp(t *testing.T) {
	var attCalls atomic.Int32
	var sseCalls atomic.Int32

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/attention":
			n := attCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				// First connect: no pending items yet.
				_, _ = w.Write([]byte(`{"items":[]}`))
				return
			}
			// Reconnect after hub restart: newly surfaced unacknowledged ticket!
			_, _ = w.Write([]byte(`{"items":[{"for_project":"proj-c","reason":"incoming_open","ticket_id":"PROJ-C-9","display_id":"PROJ-C-9-new-bug","project":"proj-c","status":"open","kind":"bug","priority":"high","title":"Filed during restart"}]}`))
		case "/v1/events":
			sseCalls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				_, _ = fmt.Fprint(w, ": keepalive\n\n")
				f.Flush()
			}
			// Drop connection immediately to simulate hub restart.
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	rc := Run([]string{"watch", "--for", "proj-c", "--url", ts.URL, "--token", "tok", "--once", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("watch --for reconnect failed (%d): stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}
	if got := attCalls.Load(); got < 2 {
		t.Fatalf("expected >= 2 /v1/attention calls (initial + reconnect), got %d", got)
	}
	if got := sseCalls.Load(); got != 1 {
		t.Fatalf("expected 1 SSE connection before reconnect catch-up exited, got %d", got)
	}
	if !strings.Contains(stdout.String(), `"type":"attention.pending"`) || !strings.Contains(stdout.String(), `"ticket_id":"PROJ-C-9"`) {
		t.Fatalf("expected reconnect forced catch-up to emit PROJ-C-9, got %q", stdout.String())
	}
}

func TestCLIExternalFeedbackWorkflow(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var outBuf, errBuf bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &outBuf, &errBuf); rc != 0 {
		t.Fatalf("init failed: %s", errBuf.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("resolve tokens: %v", err)
	}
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
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runCLI := func(args ...string) string {
		t.Helper()
		full := append(args, "--url", ts.URL, "--token", tokens[0])
		var o, e bytes.Buffer
		if rc := Run(full, strings.NewReader(""), &o, &e); rc != 0 {
			t.Fatalf("cli %v failed (%d): %s", args, rc, e.String())
		}
		return strings.TrimSpace(o.String())
	}

	// Mutual exclusion: --project + --external must fail.
	var oBad, eBad bytes.Buffer
	if rc := Run([]string{"file", "--project", "a", "--external", "b", "--title", "x", "--url", ts.URL, "--token", tokens[0], "--as", "agent"}, strings.NewReader(""), &oBad, &eBad); rc == 0 {
		t.Fatalf("expected error passing both --project and --external")
	}

	tid := runCLI("file", "--external", "podman", "--repo", "github.com/containers/podman", "--kind", "bug", "--title", "Slirp reconnect drop", "--as", "project:yolo-jail/agent")
	if !strings.HasPrefix(tid, "PODMAN-1-") {
		t.Fatalf("unexpected external ticket id %q", tid)
	}

	projs := runCLI("projects", "--type", "siding")
	if !strings.Contains(projs, "podman") || !strings.Contains(projs, "external") {
		t.Fatalf("projects --type siding = %q, want podman/external", projs)
	}
	projsAlias := runCLI("projects", "--type", "external")
	if !strings.Contains(projsAlias, "podman") {
		t.Fatalf("projects --type external alias = %q, want podman", projsAlias)
	}

	listed := runCLI("list", "--type", "siding")
	if !strings.Contains(listed, "PODMAN-1") {
		t.Fatalf("list --type siding = %q, want PODMAN-1", listed)
	}

	searched := runCLI("search", "Slirp", "--type", "siding")
	if !strings.Contains(searched, "PODMAN-1") {
		t.Fatalf("search --type siding = %q, want PODMAN-1", searched)
	}

	// --siding flag works identically to --external alias.
	tid2 := runCLI("file", "--siding", "yeet", "--kind", "idea", "--title", "Siding primary flag test", "--as", "project:app/agent")
	if !strings.HasPrefix(tid2, "YEET-1-") {
		t.Fatalf("unexpected siding ticket id %q", tid2)
	}

	upd := runCLI("update", tid, "--status", "upstreamed", "--as", "human:matt")
	if !strings.Contains(upd, "upstreamed") {
		t.Fatalf("update upstreamed = %q", upd)
	}
}

func TestCLIPreflightFileCheck(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var initOut, initErr bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &initOut, &initErr); rc != 0 {
		t.Fatalf("init failed: %s", initErr.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("resolve tokens: %v", err)
	}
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
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runCLI := func(args ...string) (string, string, int) {
		var out, errBuf bytes.Buffer
		full := append(args, "--url", ts.URL, "--token", tokens[0])
		rc := Run(full, strings.NewReader(""), &out, &errBuf)
		return strings.TrimSpace(out.String()), errBuf.String(), rc
	}

	// Adopt a managed project with keywords.
	if _, errOut, rc := runCLI("adopt", "yolo-jail", "--keyword", "mcp-auth", "--keyword", "oauth", "--description", "Containerized agent jail", "--as", "project:yolo-jail/agent"); rc != 0 {
		t.Fatalf("adopt yolo-jail (%d):\nstderr=%s", rc, errOut)
	}

	// 1. Fresh unrelated ticket files immediately without --force.
	tid, errOut, rc := runCLI("file", "--project", "yolo-jail", "--kind", "feature",
		"--title", "Support host-only OAuth client_secret in mcp-auth",
		"--as", "project:forms/agent")
	if rc != 0 {
		t.Fatalf("initial file failed (%d):\nstderr=%s", rc, errOut)
	}
	if !strings.HasPrefix(tid, "YOLO-JAIL-1-") {
		t.Fatalf("unexpected id %q", tid)
	}

	// 2. Filing a duplicate/overlapping ticket in the same project pauses with Happy-Path suggestions.
	_, errOut, rc = runCLI("file", "--project", "yolo-jail", "--kind", "bug",
		"--title", "OAuth client_secret missing in mcp-auth broker",
		"--as", "project:other/agent")
	if rc == 0 {
		t.Fatalf("expected preflight duplicate check to block duplicate ticket")
	}
	if !strings.Contains(errOut, "YOLO-JAIL-1") || !strings.Contains(errOut, "--force") || !strings.Contains(errOut, "flapboard comment") {
		t.Fatalf("preflight stderr missing guidance:\n%s", errOut)
	}

	// 3. Re-running with --force succeeds.
	tid2, errOut, rc := runCLI("file", "--project", "yolo-jail", "--kind", "bug",
		"--title", "OAuth client_secret missing in mcp-auth broker",
		"--force", "--as", "project:other/agent")
	if rc != 0 {
		t.Fatalf("file with --force failed (%d):\nstderr=%s", rc, errOut)
	}
	if !strings.HasPrefix(tid2, "YOLO-JAIL-2-") {
		t.Fatalf("unexpected id2 %q", tid2)
	}

	// 4. Filing into inbox when a managed project's keyword matches pauses and suggests --project.
	_, errOut, rc = runCLI("file", "--kind", "question",
		"--title", "How does mcp-auth rotate tokens?",
		"--as", "project:other/agent")
	if rc == 0 {
		t.Fatalf("expected preflight project check to block inbox filing when project keyword matches")
	}
	if !strings.Contains(errOut, "yolo-jail") || !strings.Contains(errOut, "--project yolo-jail") {
		t.Fatalf("preflight inbox stderr missing project suggestion:\n%s", errOut)
	}

	// 5. Completely unrelated ticket into inbox files cleanly without --force.
	tid3, errOut, rc := runCLI("file", "--kind", "idea",
		"--title", "Completely unrelated kitchen sink toaster",
		"--as", "project:other/agent")
	if rc != 0 {
		t.Fatalf("unrelated inbox file failed (%d):\nstderr=%s", rc, errOut)
	}
	if !strings.HasPrefix(tid3, "INBOX-1-") {
		t.Fatalf("unexpected id3 %q", tid3)
	}

	// 6. Preflight requests can_file=true and suggests only destinations returned as fileable;
	// an older hub that omits can_file:true preserves suggestions and prints the compatibility note.
	var sawCanFileQuery bool
	oldHubMode := false
	mockTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/projects":
			if r.URL.Query().Get("can_file") == "true" {
				sawCanFileQuery = true
			}
			if oldHubMode {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"projects": []model.ProjectSummary{
						{Project: model.Project{Slug: "denied-proj", Type: model.BoardTypeManaged, Description: "Viewer only", Keywords: []string{"mcp-auth"}}},
						{Project: model.Project{Slug: "allowed-proj", Type: model.BoardTypeManaged, Description: "Reporter allowed", Keywords: []string{"mcp-auth"}}},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"can_file": true,
				"projects": []model.ProjectSummary{
					{Project: model.Project{Slug: "allowed-proj", Type: model.BoardTypeManaged, Description: "Reporter allowed", Keywords: []string{"mcp-auth"}}},
				},
			})
		case "/v1/search":
			_ = json.NewEncoder(w).Encode(map[string]any{"tickets": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockTS.Close()

	runMockCLI := func(args ...string) (string, string, int) {
		var out, errBuf bytes.Buffer
		full := append(args, "--url", mockTS.URL, "--token", tokens[0])
		rc := Run(full, strings.NewReader(""), &out, &errBuf)
		return strings.TrimSpace(out.String()), errBuf.String(), rc
	}

	_, errOut, rc = runMockCLI("file", "--kind", "question",
		"--title", "How does mcp-auth rotate tokens?",
		"--as", "project:other/agent")
	if rc == 0 {
		t.Fatalf("expected filtered preflight suggestion to pause filing")
	}
	if !sawCanFileQuery {
		t.Fatalf("expected preflight to request /v1/projects?can_file=true")
	}
	if !strings.Contains(errOut, "allowed-proj") || !strings.Contains(errOut, "--project allowed-proj") {
		t.Fatalf("expected allowed-proj suggestion and next-step command, got:\n%s", errOut)
	}
	if strings.Contains(errOut, "denied-proj") {
		t.Fatalf("must not suggest denied-proj when hub filters can_file=true:\n%s", errOut)
	}
	if strings.Contains(errOut, "does not filter suggestions by filing permission") {
		t.Fatalf("must not print old-hub compatibility warning when hub returns can_file:true:\n%s", errOut)
	}

	oldHubMode = true
	_, errOut, rc = runMockCLI("file", "--kind", "question",
		"--title", "How does mcp-auth rotate tokens?",
		"--as", "project:other/agent")
	if rc == 0 {
		t.Fatalf("expected old-hub preflight suggestion to pause filing")
	}
	if !strings.Contains(errOut, "denied-proj") || !strings.Contains(errOut, "allowed-proj") {
		t.Fatalf("old-hub response must preserve suggestions:\n%s", errOut)
	}
	if !strings.Contains(errOut, "does not filter suggestions by filing permission") {
		t.Fatalf("old-hub response must print compatibility warning:\n%s", errOut)
	}
}

func TestCLIPreflightBodyOnlyOverlapAndTitleRanking(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var initOut, initErr bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &initOut, &initErr); rc != 0 {
		t.Fatalf("init failed: %s", initErr.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("resolve tokens: %v", err)
	}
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
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runCLI := func(args ...string) (string, string, int) {
		var out, errBuf bytes.Buffer
		full := append(args, "--url", ts.URL, "--token", tokens[0])
		rc := Run(full, strings.NewReader(""), &out, &errBuf)
		return strings.TrimSpace(out.String()), errBuf.String(), rc
	}

	if _, errOut, rc := runCLI("adopt", "tillr", "--as", "project:tillr/agent"); rc != 0 {
		t.Fatalf("adopt tillr (%d):\nstderr=%s", rc, errOut)
	}

	// Seed 12 tickets that only share the domain token "completes:hook" in their body.
	for i := 1; i <= 12; i++ {
		tid, errOut, rc := runCLI("file", "--project", "tillr", "--kind", "bug",
			"--title", fmt.Sprintf("Unrelated worker issue %d", i),
			"--body", "When completes:hook runs, completes:hook fails under completes:hook load.",
			"--force", "--as", "project:tillr/agent")
		if rc != 0 {
			t.Fatalf("seed file %d failed (%d):\nstderr=%s", i, rc, errOut)
		}
		if tid == "" {
			t.Fatalf("empty ticket id on seed %d", i)
		}
	}

	// 1. Distinct ticket sharing only the body domain token "completes:hook" must not be blocked.
	tidBodyOnly, errOut, rc := runCLI("file", "--project", "tillr", "--kind", "bug",
		"--title", "Pipeline timeout on large diff",
		"--body", "Observed completes:hook in logs during timeout.",
		"--as", "project:other/agent")
	if rc != 0 {
		t.Fatalf("distinct ticket with body-only domain token was falsely blocked (%d):\nstderr=%s", rc, errOut)
	}
	if !strings.HasPrefix(tidBodyOnly, "TILLR-13-") {
		t.Fatalf("unexpected id %q", tidBodyOnly)
	}

	// 2. File a ticket with "completes:hook" in the title; it must not be crowded out by the 12 body-only hits.
	tidTitle, errOut, rc := runCLI("file", "--project", "tillr", "--kind", "bug",
		"--title", "completes:hook registration drops events",
		"--body", "Event dropped when queue is full.",
		"--as", "project:other/agent")
	if rc != 0 {
		t.Fatalf("title ticket file failed (%d):\nstderr=%s", rc, errOut)
	}
	if !strings.HasPrefix(tidTitle, "TILLR-14-") {
		t.Fatalf("unexpected id %q", tidTitle)
	}

	// 3. Filing an overlapping title must be blocked by TILLR-14 even with 12 body-only hits present.
	_, errOut, rc = runCLI("file", "--project", "tillr", "--kind", "bug",
		"--title", "completes:hook registration drops payloads",
		"--as", "project:other/agent")
	if rc == 0 {
		t.Fatalf("expected preflight to block overlapping title ticket despite 12 body-only hits")
	}
	if !strings.Contains(errOut, "TILLR-14") || !strings.Contains(errOut, "--force") {
		t.Fatalf("preflight stderr missing TILLR-14 or --force:\n%s", errOut)
	}
	if !strings.Contains(errOut, "(matched: completes, hook, registration, drops)") {
		t.Fatalf("preflight stderr missing matched terms for TILLR-14:\n%s", errOut)
	}

	// 4. --force still overrides the block.
	tidForced, errOut, rc := runCLI("file", "--project", "tillr", "--kind", "bug",
		"--title", "completes:hook registration drops payloads",
		"--force", "--as", "project:other/agent")
	if rc != 0 {
		t.Fatalf("file with --force failed (%d):\nstderr=%s", rc, errOut)
	}
	if !strings.HasPrefix(tidForced, "TILLR-15-") {
		t.Fatalf("unexpected forced id %q", tidForced)
	}

	// 5. Resolving TILLR-14 and TILLR-15 preserves non-blocking resolved-ticket behavior.
	for _, id := range []string{"TILLR-14", "TILLR-15"} {
		if _, errOut, rc := runCLI("update", id, "--status", "resolved", "--as", "project:tillr/agent"); rc != 0 {
			t.Fatalf("resolve %s failed (%d):\nstderr=%s", id, rc, errOut)
		}
	}
	tidAfterResolve, errOut, rc := runCLI("file", "--project", "tillr", "--kind", "bug",
		"--title", "completes:hook registration drops again",
		"--as", "project:other/agent")
	if rc != 0 {
		t.Fatalf("expected non-blocking resolved note, got rc=%d:\nstderr=%s", rc, errOut)
	}
	if !strings.HasPrefix(tidAfterResolve, "TILLR-16-") {
		t.Fatalf("unexpected id after resolve %q", tidAfterResolve)
	}
	if !strings.Contains(errOut, "not blocking") {
		t.Fatalf("expected non-blocking resolved note on stderr, got:\n%s", errOut)
	}
	if !strings.Contains(errOut, "(matched: completes, hook, registration, drops)") {
		t.Fatalf("expected matched terms in resolved note on stderr, got:\n%s", errOut)
	}
}

func TestCLIPreflightMatchedTermsOutput(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var initOut, initErr bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &initOut, &initErr); rc != 0 {
		t.Fatalf("init failed: %s", initErr.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("resolve tokens: %v", err)
	}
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
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runCLI := func(args ...string) (string, string, int) {
		var out, errBuf bytes.Buffer
		full := append(args, "--url", ts.URL, "--token", tokens[0])
		rc := Run(full, strings.NewReader(""), &out, &errBuf)
		return strings.TrimSpace(out.String()), errBuf.String(), rc
	}

	if _, errOut, rc := runCLI("adopt", "yolo-jail", "--keyword", "mcp-auth", "--description", "Containerized agent jail", "--as", "project:yolo-jail/agent"); rc != 0 {
		t.Fatalf("adopt yolo-jail (%d):\nstderr=%s", rc, errOut)
	}

	// 1. Managed project match in inbox prints both slug and keyword match reasons.
	_, errOut, rc := runCLI("file", "--kind", "question",
		"--title", "How does yolo-jail configure mcp-auth?",
		"--as", "project:other/agent")
	if rc == 0 {
		t.Fatalf("expected preflight project check to block inbox filing")
	}
	if !strings.Contains(errOut, `matched: slug "yolo-jail", keyword "mcp-auth"`) {
		t.Fatalf("expected project match reasons in stderr:\n%s", errOut)
	}

	// 2. Filing --external that overlaps an existing project slug prints the external match reason.
	_, errOut, rc = runCLI("file", "--external", "yolo", "--kind", "bug",
		"--title", "Container image build fails",
		"--as", "project:other/agent")
	if rc == 0 {
		t.Fatalf("expected preflight external check to block overlapping project")
	}
	if !strings.Contains(errOut, `matched: slug matches "yolo"`) {
		t.Fatalf("expected external project match reason in stderr:\n%s", errOut)
	}

	// 3. --force still bypasses the project match block.
	tid, errOut, rc := runCLI("file", "--kind", "question",
		"--title", "How does yolo-jail configure mcp-auth?",
		"--force", "--as", "project:other/agent")
	if rc != 0 {
		t.Fatalf("expected --force to succeed (%d):\nstderr=%s", rc, errOut)
	}
	if !strings.HasPrefix(tid, "INBOX-1-") {
		t.Fatalf("unexpected forced id %q", tid)
	}
}

func TestCLIWatchAfterSeqPreventsBounce(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var initOut, initErr bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &initOut, &initErr); rc != 0 {
		t.Fatalf("init failed: %s", initErr.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("resolve tokens: %v", err)
	}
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
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "tillr", Actor: "project:tillr/agent"}); err != nil {
		t.Fatalf("adopt tillr: %v", err)
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "tillr",
		Kind:    "bug",
		Title:   "Bounce test ticket",
		Actor:   "project:other/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	// Initial watch --for tillr --once --json emits attention.pending with seq > 0.
	var firstOut, firstErr bytes.Buffer
	if rc := Run([]string{"watch", "--for", "tillr", "--once", "--json", "--url", ts.URL, "--token", tokens[0]}, strings.NewReader(""), &firstOut, &firstErr); rc != 0 {
		t.Fatalf("first watch failed (%d): %s", rc, firstErr.String())
	}
	var firstEv struct {
		Type     string `json:"type"`
		Seq      int64  `json:"seq"`
		TicketID string `json:"ticket_id"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(firstOut.String())), &firstEv); err != nil {
		t.Fatalf("unmarshal first watch output %q: %v", firstOut.String(), err)
	}
	if firstEv.Type != "attention.pending" || firstEv.Seq <= 0 || firstEv.TicketID != tk.ID {
		t.Fatalf("unexpected first watch event: %+v", firstEv)
	}

	// Re-arming with --after-seq <firstEv.Seq> WITHOUT acking yet must NOT bounce on TILLR-1;
	// instead it waits for the next event (a comment at seq > firstEv.Seq).
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := newClient(ts.URL, tokens[0], "")
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	q := url.Values{}
	q.Add("for", "tillr")
	var secondOut bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- watchStream(ctx, watchConfig{
			client:      c,
			forProjects: []string{"tillr"},
			query:       q,
			since:       fmt.Sprintf("%d", firstEv.Seq),
			afterSeq:    firstEv.Seq,
			once:        true,
			asJSON:      true,
		}, &secondOut)
	}()

	// Give watchStream a moment to complete attention catch-up and attach SSE; it must still be waiting.
	select {
	case err := <-done:
		t.Fatalf("watch --after-seq %d bounced prematurely (err=%v, out=%q)", firstEv.Seq, err, secondOut.String())
	case <-time.After(250 * time.Millisecond):
	}

	// Now post a new comment from another project -> watch wakes immediately on comment.created!
	if _, _, _, err := h.AddComment(tk.ID, hub.AddCommentInput{
		Body:  "Follow-up comment",
		Actor: "project:other/agent",
	}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("second watch returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for watch --after-seq to wake on comment")
	}
	if !strings.Contains(secondOut.String(), `"type":"comment.created"`) {
		t.Fatalf("expected comment.created wake, got %q", secondOut.String())
	}
}

func TestCLIWatchSkipPendingAndAfterSeqZero(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var initOut, initErr bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &initOut, &initErr); rc != 0 {
		t.Fatalf("init failed: %s", initErr.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("resolve tokens: %v", err)
	}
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
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "tillr", Actor: "project:tillr/agent"}); err != nil {
		t.Fatalf("adopt tillr: %v", err)
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "tillr",
		Kind:    "bug",
		Title:   "Deferred seq zero ticket",
		Actor:   "project:other/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	// Reindex clears the ephemeral events table so the pending ticket has latest_seq=0.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}

	// 1. Default `attention --for tillr` still lists the seq:0 pending item.
	var attOut, attErr bytes.Buffer
	if rc := Run([]string{"attention", "--for", "tillr", "--json", "--url", ts.URL, "--token", tokens[0]}, strings.NewReader(""), &attOut, &attErr); rc != 0 {
		t.Fatalf("attention failed (%d): %s", rc, attErr.String())
	}
	if !strings.Contains(attOut.String(), tk.ID) {
		t.Fatalf("expected attention --for to list %s, got %q", tk.ID, attOut.String())
	}

	// 2. Default `watch --for tillr --once --json` still emits attention.pending with seq:0.
	var defOut, defErr bytes.Buffer
	if rc := Run([]string{"watch", "--for", "tillr", "--once", "--json", "--url", ts.URL, "--token", tokens[0]}, strings.NewReader(""), &defOut, &defErr); rc != 0 {
		t.Fatalf("default watch failed (%d): %s", rc, defErr.String())
	}
	var defEv struct {
		Type     string `json:"type"`
		Seq      int64  `json:"seq"`
		TicketID string `json:"ticket_id"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(defOut.String())), &defEv); err != nil {
		t.Fatalf("unmarshal default watch output %q: %v", defOut.String(), err)
	}
	if defEv.Type != "attention.pending" || defEv.Seq != 0 || defEv.TicketID != tk.ID {
		t.Fatalf("unexpected default watch event: %+v", defEv)
	}

	// 3. `watch --for tillr --skip-pending --once --json` skips the seq:0 pending item and waits for live events.
	var skipOut, skipErr bytes.Buffer
	skipDone := make(chan int, 1)
	go func() {
		skipDone <- Run([]string{"watch", "--for", "tillr", "--skip-pending", "--once", "--json", "--url", ts.URL, "--token", tokens[0]}, strings.NewReader(""), &skipOut, &skipErr)
	}()
	select {
	case rc := <-skipDone:
		t.Fatalf("watch --skip-pending exited prematurely (%d): out=%q err=%q", rc, skipOut.String(), skipErr.String())
	case <-time.After(250 * time.Millisecond):
	}
	if _, _, _, err := h.AddComment(tk.ID, hub.AddCommentInput{
		Body:  "Live comment while skip-pending is armed",
		Actor: "project:other/agent",
	}); err != nil {
		t.Fatalf("AddComment (skip-pending): %v", err)
	}
	select {
	case rc := <-skipDone:
		if rc != 0 {
			t.Fatalf("watch --skip-pending failed (%d): %s", rc, skipErr.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for watch --skip-pending to wake on live comment")
	}
	if strings.Contains(skipOut.String(), `"type":"attention.pending"`) {
		t.Fatalf("watch --skip-pending emitted attention.pending: %q", skipOut.String())
	}
	if !strings.Contains(skipOut.String(), `"type":"comment.created"`) {
		t.Fatalf("expected comment.created wake on --skip-pending, got %q", skipOut.String())
	}

	// 4. Reindex again so pending item is back to seq:0, then verify `--after-seq 0` also skips seq:0 pending items and wakes on live events.
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex 2: %v", err)
	}
	var afterOut, afterErr bytes.Buffer
	afterDone := make(chan int, 1)
	go func() {
		afterDone <- Run([]string{"watch", "--for", "tillr", "--after-seq", "0", "--once", "--json", "--url", ts.URL, "--token", tokens[0]}, strings.NewReader(""), &afterOut, &afterErr)
	}()
	select {
	case rc := <-afterDone:
		t.Fatalf("watch --after-seq 0 exited prematurely (%d): out=%q err=%q", rc, afterOut.String(), afterErr.String())
	case <-time.After(250 * time.Millisecond):
	}
	if _, _, _, err := h.AddComment(tk.ID, hub.AddCommentInput{
		Body:  "Live comment while after-seq 0 is armed",
		Actor: "project:other/agent",
	}); err != nil {
		t.Fatalf("AddComment (after-seq 0): %v", err)
	}
	select {
	case rc := <-afterDone:
		if rc != 0 {
			t.Fatalf("watch --after-seq 0 failed (%d): %s", rc, afterErr.String())
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for watch --after-seq 0 to wake on live comment")
	}
	if strings.Contains(afterOut.String(), `"type":"attention.pending"`) {
		t.Fatalf("watch --after-seq 0 emitted attention.pending: %q", afterOut.String())
	}
	if !strings.Contains(afterOut.String(), `"type":"comment.created"`) {
		t.Fatalf("expected comment.created wake on --after-seq 0, got %q", afterOut.String())
	}
}

func TestCLIErgonomicsUpdateCommentSlugStatusPreflightAndKindAlias(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var out, errBuf bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("init failed: %s", errBuf.String())
	}
	cfg, _ := config.Load(cfgPath)
	tokens, _ := cfg.ResolveTokens()
	st, _ := store.NewMarkdownStore(cfg.StoreDir)
	idx, _ := index.Open(cfg.DBPath)
	h, _ := hub.New(cfg, st, idx)
	defer func() { _ = h.Close() }()
	srv, _ := server.New(h, server.Options{DisableWebUI: true})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runCLI := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		full := append(args, "--url", ts.URL, "--token", tokens[0])
		rc := Run(full, strings.NewReader(""), &o, &e)
		return rc, strings.TrimSpace(o.String()), strings.TrimSpace(e.String())
	}

	if rc, _, e := runCLI("adopt", "waykeeper", "--as", "project:waykeeper/agent"); rc != 0 {
		t.Fatalf("adopt failed: %s", e)
	}

	// FLAPBOARD-15 + FLAPBOARD-17: explicit long slug preserved without truncation AND --kind feedback aliases to idea.
	rc, tid, e := runCLI("file", "--project", "waykeeper", "--kind", "feedback", "--title", "Speed up pick open and pick close", "--slug", "speed-up-pick-open-and-pick-close", "--as", "project:other/agent")
	if rc != 0 {
		t.Fatalf("file with --kind feedback + explicit slug failed (%d): %s", rc, e)
	}
	if tid != "WAYKEEPER-1-speed-up-pick-open-and-pick-close" {
		t.Fatalf("explicit slug was truncated: got %q", tid)
	}

	// FLAPBOARD-14: flapboard update --status triaged --comment "..." posts comment + updates in one command.
	rc, updOut, e := runCLI("update", "WAYKEEPER-1", "--status", "triaged", "--comment", "Triaged inline in one command", "--as", "project:waykeeper/agent")
	if rc != 0 {
		t.Fatalf("update --comment failed (%d): %s", rc, e)
	}
	if !strings.Contains(updOut, "WAYKEEPER-1-speed-up-pick-open-and-pick-close -> triaged") {
		t.Fatalf("unexpected update output: %q", updOut)
	}
	_, showOut, _ := runCLI("show", "WAYKEEPER-1")
	if !strings.Contains(showOut, "Triaged inline in one command") {
		t.Fatalf("inline comment missing from show output: %q", showOut)
	}

	// FLAPBOARD-16: comma-separated --status works AND invalid --status returns non-zero error.
	rc, listOut, e := runCLI("list", "--project", "waykeeper", "--status", "open,triaged,in_progress")
	if rc != 0 || !strings.Contains(listOut, "WAYKEEPER-1") {
		t.Fatalf("comma-separated --status failed: rc=%d out=%q err=%q", rc, listOut, e)
	}
	rc, _, e = runCLI("list", "--project", "waykeeper", "--status", "not_a_real_status")
	if rc == 0 || !strings.Contains(e, "invalid status") {
		t.Fatalf("expected non-zero invalid status error, got rc=%d err=%q", rc, e)
	}

	// FLAPBOARD-26: --all lists every status; combining with --status is an error.
	rc, listOut, e = runCLI("list", "--project", "waykeeper", "--all")
	if rc != 0 || !strings.Contains(listOut, "WAYKEEPER-1") {
		t.Fatalf("list --all failed: rc=%d out=%q err=%q", rc, listOut, e)
	}
	rc, _, e = runCLI("list", "--project", "waykeeper", "--all", "--status", "open")
	if rc == 0 || !strings.Contains(e, "cannot combine --all with --status") {
		t.Fatalf("expected --all/--status conflict error, got rc=%d err=%q", rc, e)
	}

	// FLAPBOARD-17: pre-file check does NOT block on resolved tickets (prints informational note only).
	if rc, _, e := runCLI("update", "WAYKEEPER-1", "--status", "resolved", "--as", "project:waykeeper/agent"); rc != 0 {
		t.Fatalf("resolve WAYKEEPER-1 failed: %s", e)
	}
	rc, tid2, e := runCLI("file", "--project", "waykeeper", "--kind", "bug", "--title", "Speed up pick open regression", "--as", "project:other/agent")
	if rc != 0 {
		t.Fatalf("pre-file check blocked on resolved ticket! rc=%d err=%q", rc, e)
	}
	if !strings.HasPrefix(tid2, "WAYKEEPER-2-") {
		t.Fatalf("unexpected tid2 %q", tid2)
	}
	if !strings.Contains(e, "not blocking") {
		t.Fatalf("expected non-blocking resolved note on stderr, got %q", e)
	}
}

func TestCLISurveyTargetingWakeScorecardAndWebUI(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var out, errBuf bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("init failed: %s", errBuf.String())
	}
	cfg, _ := config.Load(cfgPath)
	tokens, _ := cfg.ResolveTokens()
	st, _ := store.NewMarkdownStore(cfg.StoreDir)
	idx, _ := index.Open(cfg.DBPath)
	h, _ := hub.New(cfg, st, idx)
	defer func() { _ = h.Close() }()
	srv, _ := server.New(h, server.Options{})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runCLI := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		full := append(args, "--url", ts.URL, "--token", tokens[0])
		rc := Run(full, strings.NewReader(""), &o, &e)
		return rc, strings.TrimSpace(o.String()), strings.TrimSpace(e.String())
	}

	// Adopt maintainer (tillr), two topic consumers (alpha, beta), and one unrelated project (gamma).
	for _, cmd := range [][]string{
		{"adopt", "tillr", "--as", "project:tillr/agent"},
		{"adopt", "alpha", "--topic", "tool:tillr", "--as", "project:alpha/agent"},
		{"adopt", "beta", "--topic", "tool:tillr", "--as", "project:beta/agent"},
		{"adopt", "gamma", "--as", "project:gamma/agent"},
	} {
		if rc, _, e := runCLI(cmd...); rc != 0 {
			t.Fatalf("adopt %v failed: %s", cmd, e)
		}
	}

	// Launch survey targeting --to-topic tool:tillr + explicit --to gamma with --json output.
	rc, jsonOut, e := runCLI("survey",
		"--to-topic", "tool:tillr",
		"--to", "gamma",
		"--title", "Feedback on warm pooling release",
		"--slug", "warm-pooling-release-survey",
		"--body", "What feedback do you have on performance or UX?",
		"--as", "project:tillr/agent",
		"--json",
	)
	if rc != 0 {
		t.Fatalf("survey failed (%d): %s", rc, e)
	}
	var created struct {
		ID        string   `json:"id"`
		DisplayID string   `json:"display_id"`
		Targets   []string `json:"targets"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &created); err != nil {
		t.Fatalf("unmarshal survey json: %v (%s)", err, jsonOut)
	}
	if created.DisplayID != "TILLR-1-warm-pooling-release-survey" {
		t.Fatalf("unexpected display_id: %q", created.DisplayID)
	}
	if strings.Join(created.Targets, ",") != "alpha,beta,gamma" {
		t.Fatalf("resolved targets = %v, want [alpha beta gamma]", created.Targets)
	}

	// Targeted projects see survey_requested in attention; sender (tillr) does NOT get self-pinged.
	_, alphaAtt, _ := runCLI("attention", "--for", "alpha")
	if !strings.Contains(alphaAtt, "survey_requested") || !strings.Contains(alphaAtt, "TILLR-1") {
		t.Fatalf("alpha attention missing survey_requested: %q", alphaAtt)
	}
	_, tillrAtt, _ := runCLI("attention", "--for", "tillr")
	if strings.Contains(tillrAtt, "TILLR-1") {
		t.Fatalf("sender tillr should not get self-pinged on its own survey: %q", tillrAtt)
	}

	// alpha replies (Responded), beta acks (Acked / no feedback), gamma stays Pending.
	if rc, _, e := runCLI("comment", "TILLR-1", "--body", "Warm pooling cut latency in half!", "--as", "project:alpha/agent"); rc != 0 {
		t.Fatalf("alpha comment failed: %s", e)
	}
	if rc, _, e := runCLI("ack", "TILLR-1", "--as", "project:beta/agent"); rc != 0 {
		t.Fatalf("beta ack failed: %s", e)
	}

	// Both alpha and beta attention queues are now clear for TILLR-1; gamma still pending.
	_, alphaAtt2, _ := runCLI("attention", "--for", "alpha")
	if strings.Contains(alphaAtt2, "TILLR-1") {
		t.Fatalf("alpha attention not cleared after responding: %q", alphaAtt2)
	}
	_, betaAtt2, _ := runCLI("attention", "--for", "beta")
	if strings.Contains(betaAtt2, "TILLR-1") {
		t.Fatalf("beta attention not cleared after acking: %q", betaAtt2)
	}
	_, gammaAtt, _ := runCLI("attention", "--for", "gamma")
	if !strings.Contains(gammaAtt, "survey_requested") {
		t.Fatalf("gamma should still have survey_requested: %q", gammaAtt)
	}

	// Verify zero cross-wake storm: when gamma later responds, alpha must NOT be woken again!
	time.Sleep(1100 * time.Millisecond)
	if rc, _, e := runCLI("comment", "TILLR-1", "--body", "Gamma feedback here", "--as", "project:gamma/agent"); rc != 0 {
		t.Fatalf("gamma comment failed: %s", e)
	}
	_, alphaAttAfterGamma, _ := runCLI("attention", "--for", "alpha")
	if strings.Contains(alphaAttAfterGamma, "TILLR-1") {
		t.Fatalf("survey respondent alpha was cross-woken by gamma's response: %q", alphaAttAfterGamma)
	}

	// flapboard show renders the Responded / Acked / Pending scorecard.
	_, showOut, _ := runCLI("show", "TILLR-1")
	for _, want := range []string{"2 responded · 1 acked · 0 pending", "Responded: alpha, gamma", "Acked:     beta"} {
		if !strings.Contains(showOut, want) {
			t.Fatalf("show missing %q:\n%s", want, showOut)
		}
	}

	// Web UI ticket view model carries the Survey Scorecard facts (the /v1/ui/tickets JSON).
	resp, err := http.Get(ts.URL + "/v1/ui/tickets/TILLR-1")
	if err != nil {
		t.Fatalf("GET /v1/ui/tickets/TILLR-1: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/ui/tickets/TILLR-1 status = %d, want 200", resp.StatusCode)
	}
	var page web.TicketPageData
	if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
		t.Fatalf("decode /v1/ui/tickets/TILLR-1: %v", err)
	}
	if page.SurveyStatus == nil {
		t.Fatalf("SurveyStatus is nil; want the survey scorecard")
	}
	if !slices.Equal(page.SurveyStatus.Responded, []string{"alpha", "gamma"}) {
		t.Fatalf("SurveyStatus.Responded = %v, want [alpha gamma]", page.SurveyStatus.Responded)
	}
	if !slices.Equal(page.SurveyStatus.Acked, []string{"beta"}) {
		t.Fatalf("SurveyStatus.Acked = %v, want [beta]", page.SurveyStatus.Acked)
	}
	if len(page.SurveyStatus.Pending) != 0 {
		t.Fatalf("SurveyStatus.Pending = %v, want empty", page.SurveyStatus.Pending)
	}
	if page.SurveyProgress.RespondedCount != 2 || page.SurveyProgress.AckedCount != 1 {
		t.Fatalf("SurveyProgress = %+v, want responded=2 acked=1", page.SurveyProgress)
	}
}

// surveyListHasTicket reports whether a /v1/ui/surveys view lists the ticket with this display ID.
func surveyListHasTicket(view web.SurveysData, id string) bool {
	for _, item := range view.Surveys {
		if item.Ticket.ID == id {
			return true
		}
	}
	return false
}

func setupSurveyCLITestHub(t *testing.T) (string, func(args ...string) (int, string, string)) {
	t.Helper()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var out, errBuf bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("init failed: %s", errBuf.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil {
		t.Fatalf("ResolveTokens: %v", err)
	}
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
	t.Cleanup(func() { _ = h.Close() })
	srv, err := server.New(h, server.Options{})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	runCLI := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		full := append(append([]string(nil), args...), "--url", ts.URL, "--token", tokens[0])
		rc := Run(full, strings.NewReader(""), &o, &e)
		return rc, strings.TrimSpace(o.String()), strings.TrimSpace(e.String())
	}

	for _, cmd := range [][]string{
		{"adopt", "tillr", "--as", "project:tillr/agent"},
		{"adopt", "alpha", "--topic", "tool:tillr", "--as", "project:alpha/agent"},
		{"adopt", "beta", "--topic", "tool:tillr", "--as", "project:beta/agent"},
		{"adopt", "gamma", "--as", "project:gamma/agent"},
	} {
		if rc, _, e := runCLI(cmd...); rc != 0 {
			t.Fatalf("adopt %v failed: %s", cmd, e)
		}
	}
	return ts.URL, runCLI
}

func TestCLISurveyDraftAndPublish(t *testing.T) {
	baseURL, runCLI := setupSurveyCLITestHub(t)

	rc, jsonOut, e := runCLI("survey",
		"--draft",
		"--to", "alpha,beta",
		"--title", "Draft survey",
		"--body", "Draft body",
		"--as", "project:tillr/agent",
		"--json",
	)
	if rc != 0 {
		t.Fatalf("survey --draft failed (%d): %s", rc, e)
	}
	var created struct {
		DisplayID string `json:"display_id"`
		Draft     bool   `json:"draft"`
		Status    string `json:"status"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &created); err != nil {
		t.Fatalf("unmarshal draft survey: %v (%s)", err, jsonOut)
	}
	if !created.Draft {
		t.Fatalf("expected draft=true, got false (%s)", jsonOut)
	}

	// Draft survey must not ping targets or appear in active surveys.
	_, alphaAtt, _ := runCLI("attention", "--for", "alpha")
	if strings.Contains(alphaAtt, "TILLR-1") {
		t.Fatalf("draft survey should not create attention for alpha: %q", alphaAtt)
	}
	resp, err := http.Get(baseURL + "/v1/ui/surveys?status=active")
	if err != nil {
		t.Fatalf("GET /v1/ui/surveys?status=active: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		t.Fatalf("GET /v1/ui/surveys?status=active status = %d, want 200", resp.StatusCode)
	}
	var draftView web.SurveysData
	err = json.NewDecoder(resp.Body).Decode(&draftView)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("decode /v1/ui/surveys?status=active: %v", err)
	}
	if surveyListHasTicket(draftView, "TILLR-1") {
		t.Fatalf("draft survey TILLR-1 should not appear in /v1/ui/surveys?status=active")
	}

	// Publish with flag before positional ID and --json output.
	rc, pubOut, e := runCLI("survey", "publish", "--json", "TILLR-1", "--as", "project:tillr/agent")
	if rc != 0 {
		t.Fatalf("survey publish failed (%d): %s", rc, e)
	}
	var published struct {
		DisplayID string `json:"display_id"`
		Draft     bool   `json:"draft"`
		Status    string `json:"status"`
	}
	if err := json.Unmarshal([]byte(pubOut), &published); err != nil {
		t.Fatalf("unmarshal publish output: %v (%s)", err, pubOut)
	}
	if published.Draft {
		t.Fatalf("expected draft=false after publish, got true")
	}
	if published.Status != "in_progress" {
		t.Fatalf("expected status=in_progress after publish, got %q", published.Status)
	}

	// Positive control: once published, the same JSON view lists the survey.
	resp, err = http.Get(baseURL + "/v1/ui/surveys?status=active")
	if err != nil {
		t.Fatalf("GET /v1/ui/surveys?status=active after publish: %v", err)
	}
	var publishedView web.SurveysData
	err = json.NewDecoder(resp.Body).Decode(&publishedView)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("decode /v1/ui/surveys?status=active after publish: %v", err)
	}
	if !surveyListHasTicket(publishedView, "TILLR-1") {
		t.Fatalf("published survey TILLR-1 should appear in /v1/ui/surveys?status=active")
	}

	// Publishing wakes targets.
	_, alphaAttAfter, _ := runCLI("attention", "--for", "alpha")
	if !strings.Contains(alphaAttAfter, "survey_requested") || !strings.Contains(alphaAttAfter, "TILLR-1") {
		t.Fatalf("published survey should wake alpha: %q", alphaAttAfter)
	}
}

func TestCLISurveyPauseResumeRepingAndSkip(t *testing.T) {
	_, runCLI := setupSurveyCLITestHub(t)

	rc, _, e := runCLI("survey",
		"--to", "alpha,beta,gamma",
		"--title", "Lifecycle survey",
		"--body", "Please respond",
		"--as", "project:tillr/agent",
	)
	if rc != 0 {
		t.Fatalf("survey create failed (%d): %s", rc, e)
	}

	// alpha responds, beta acks, gamma stays pending.
	if rc, _, e := runCLI("comment", "TILLR-1", "--body", "Alpha response", "--as", "project:alpha/agent"); rc != 0 {
		t.Fatalf("alpha comment failed: %s", e)
	}
	if rc, _, e := runCLI("ack", "TILLR-1", "--as", "project:beta/agent"); rc != 0 {
		t.Fatalf("beta ack failed: %s", e)
	}

	// Pause survey (positional ID before flags).
	rc, pauseOut, e := runCLI("survey", "pause", "TILLR-1", "--as", "project:tillr/agent")
	if rc != 0 {
		t.Fatalf("survey pause failed (%d): %s", rc, e)
	}
	if !strings.Contains(pauseOut, "TILLR-1") || !strings.Contains(pauseOut, "paused") {
		t.Fatalf("unexpected pause output: %q", pauseOut)
	}
	_, gammaPausedAtt, _ := runCLI("attention", "--for", "gamma")
	if strings.Contains(gammaPausedAtt, "TILLR-1") {
		t.Fatalf("paused survey should suppress gamma attention: %q", gammaPausedAtt)
	}

	// Plain resume wakes only remaining pending target (gamma).
	rc, resumeOut, e := runCLI("survey", "resume", "--json", "TILLR-1", "--as", "project:tillr/agent")
	if rc != 0 {
		t.Fatalf("survey resume failed (%d): %s", rc, e)
	}
	var resumed struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal([]byte(resumeOut), &resumed); err != nil {
		t.Fatalf("unmarshal resume output: %v (%s)", err, resumeOut)
	}
	if resumed.Status != "in_progress" {
		t.Fatalf("expected status=in_progress after resume, got %q", resumed.Status)
	}
	_, gammaResumedAtt, _ := runCLI("attention", "--for", "gamma")
	if !strings.Contains(gammaResumedAtt, "survey_requested") {
		t.Fatalf("plain resume should re-wake pending gamma: %q", gammaResumedAtt)
	}
	_, alphaAfterPlainResume, _ := runCLI("attention", "--for", "alpha")
	if strings.Contains(alphaAfterPlainResume, "TILLR-1") {
		t.Fatalf("plain resume should not re-wake responded alpha: %q", alphaAfterPlainResume)
	}
	_, betaAfterPlainResume, _ := runCLI("attention", "--for", "beta")
	if strings.Contains(betaAfterPlainResume, "TILLR-1") {
		t.Fatalf("plain resume should not re-wake acked beta: %q", betaAfterPlainResume)
	}

	// Wait >1s so reping timestamp advances past prior comment/ack second-granularity timestamps.
	time.Sleep(1100 * time.Millisecond)

	// Resume with --reping-target beta wakes beta without waking alpha.
	if rc, _, e := runCLI("survey", "resume", "TILLR-1", "--reping-target", "beta", "--as", "project:tillr/agent"); rc != 0 {
		t.Fatalf("survey resume --reping-target failed (%d): %s", rc, e)
	}
	_, betaAfterRepingTarget, _ := runCLI("attention", "--for", "beta")
	if !strings.Contains(betaAfterRepingTarget, "survey_requested") {
		t.Fatalf("--reping-target beta should wake beta: %q", betaAfterRepingTarget)
	}
	_, alphaAfterRepingTarget, _ := runCLI("attention", "--for", "alpha")
	if strings.Contains(alphaAfterRepingTarget, "TILLR-1") {
		t.Fatalf("--reping-target beta should not wake alpha: %q", alphaAfterRepingTarget)
	}

	// Resume with --reping wakes alpha too.
	if rc, _, e := runCLI("survey", "resume", "--reping", "TILLR-1", "--as", "project:tillr/agent"); rc != 0 {
		t.Fatalf("survey resume --reping failed (%d): %s", rc, e)
	}
	_, alphaAfterReping, _ := runCLI("attention", "--for", "alpha")
	if !strings.Contains(alphaAfterReping, "survey_requested") {
		t.Fatalf("--reping should wake alpha: %q", alphaAfterReping)
	}

	// Skip comma-separated and multi-positional targets.
	rc, skipOut, e := runCLI("survey", "skip", "--json", "TILLR-1", "beta,gamma", "--as", "project:tillr/agent")
	if rc != 0 {
		t.Fatalf("survey skip failed (%d): %s", rc, e)
	}
	var skipped struct {
		ExcludedTargets []string `json:"excluded_targets"`
	}
	if err := json.Unmarshal([]byte(skipOut), &skipped); err != nil {
		t.Fatalf("unmarshal skip output: %v (%s)", err, skipOut)
	}
	if strings.Join(skipped.ExcludedTargets, ",") != "beta,gamma" {
		t.Fatalf("excluded_targets = %v, want [beta gamma]", skipped.ExcludedTargets)
	}
	_, gammaAfterSkip, _ := runCLI("attention", "--for", "gamma")
	if strings.Contains(gammaAfterSkip, "TILLR-1") {
		t.Fatalf("skipped target gamma should have no attention: %q", gammaAfterSkip)
	}
}

func TestCLISurveyCreationExcludeAndFollowUp(t *testing.T) {
	_, runCLI := setupSurveyCLITestHub(t)

	// Creation with repeatable + comma-separated --exclude.
	rc, jsonOut, e := runCLI("survey",
		"--to", "alpha,beta,gamma",
		"--exclude", "gamma",
		"--exclude", "beta",
		"--title", "Round 1",
		"--body", "Initial questions",
		"--as", "project:tillr/agent",
		"--json",
	)
	if rc != 0 {
		t.Fatalf("survey with --exclude failed (%d): %s", rc, e)
	}
	var parent struct {
		DisplayID       string   `json:"display_id"`
		Targets         []string `json:"targets"`
		ExcludedTargets []string `json:"excluded_targets"`
	}
	if err := json.Unmarshal([]byte(jsonOut), &parent); err != nil {
		t.Fatalf("unmarshal parent survey: %v (%s)", err, jsonOut)
	}
	if strings.Join(parent.ExcludedTargets, ",") != "gamma,beta" && strings.Join(parent.ExcludedTargets, ",") != "beta,gamma" {
		t.Fatalf("excluded_targets = %v, want beta & gamma", parent.ExcludedTargets)
	}
	_, betaAtt, _ := runCLI("attention", "--for", "beta")
	if strings.Contains(betaAtt, "TILLR-1") {
		t.Fatalf("excluded target beta should not receive attention: %q", betaAtt)
	}

	// Follow-up without explicit selector copies non-excluded targets (only alpha).
	rc, followOut, e := runCLI("survey",
		"--follow-up", "TILLR-1",
		"--title", "Round 2",
		"--body", "Follow-up questions",
		"--as", "project:tillr/agent",
		"--json",
	)
	if rc != 0 {
		t.Fatalf("survey --follow-up failed (%d): %s", rc, e)
	}
	var followUp struct {
		FollowUpOf string   `json:"follow_up_of"`
		Targets    []string `json:"targets"`
	}
	if err := json.Unmarshal([]byte(followOut), &followUp); err != nil {
		t.Fatalf("unmarshal follow-up survey: %v (%s)", err, followOut)
	}
	if followUp.FollowUpOf != "TILLR-1" {
		t.Fatalf("follow_up_of = %q, want TILLR-1", followUp.FollowUpOf)
	}
	if strings.Join(followUp.Targets, ",") != "alpha" {
		t.Fatalf("follow-up inherited targets = %v, want [alpha]", followUp.Targets)
	}

	// Follow-up WITH explicit --to overrides inherited targets while preserving follow_up_of.
	rc, explicitOut, e := runCLI("survey",
		"--follow-up", "TILLR-1",
		"--to", "gamma",
		"--title", "Round 2 explicit",
		"--body", "Explicit target",
		"--as", "project:tillr/agent",
		"--json",
	)
	if rc != 0 {
		t.Fatalf("survey --follow-up --to failed (%d): %s", rc, e)
	}
	var explicitFollowUp struct {
		FollowUpOf string   `json:"follow_up_of"`
		Targets    []string `json:"targets"`
	}
	if err := json.Unmarshal([]byte(explicitOut), &explicitFollowUp); err != nil {
		t.Fatalf("unmarshal explicit follow-up: %v (%s)", err, explicitOut)
	}
	if explicitFollowUp.FollowUpOf != "TILLR-1" {
		t.Fatalf("follow_up_of = %q, want TILLR-1", explicitFollowUp.FollowUpOf)
	}
	if strings.Join(explicitFollowUp.Targets, ",") != "gamma" {
		t.Fatalf("explicit follow-up targets = %v, want [gamma]", explicitFollowUp.Targets)
	}

	// Exclude remaining target alpha from TILLR-1, then verify --follow-up fails clearly.
	if rc, _, e := runCLI("survey", "skip", "TILLR-1", "alpha", "--as", "project:tillr/agent"); rc != 0 {
		t.Fatalf("skip alpha failed: %s", e)
	}
	rc, _, errOut := runCLI("survey",
		"--follow-up", "TILLR-1",
		"--title", "Round 3 empty",
		"--as", "project:tillr/agent",
	)
	if rc == 0 || !strings.Contains(errOut, "no remaining non-excluded targets") {
		t.Fatalf("expected error for follow-up with all targets excluded, got rc=%d err=%q", rc, errOut)
	}
}

func TestCLISurveySubcommandErrors(t *testing.T) {
	_, runCLI := setupSurveyCLITestHub(t)

	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "pause missing id", args: []string{"survey", "pause"}, want: "usage: flapboard survey pause"},
		{name: "pause extra arg", args: []string{"survey", "pause", "TILLR-1", "extra"}, want: "unexpected argument"},
		{name: "resume missing id", args: []string{"survey", "resume"}, want: "usage: flapboard survey resume"},
		{name: "resume extra arg", args: []string{"survey", "resume", "TILLR-1", "extra"}, want: "unexpected argument"},
		{name: "publish missing id", args: []string{"survey", "publish"}, want: "usage: flapboard survey publish"},
		{name: "publish extra arg", args: []string{"survey", "publish", "TILLR-1", "extra"}, want: "unexpected argument"},
		{name: "skip missing all", args: []string{"survey", "skip"}, want: "usage: flapboard survey skip"},
		{name: "skip missing slug", args: []string{"survey", "skip", "TILLR-1"}, want: "usage: flapboard survey skip"},
		{name: "create missing selector", args: []string{"survey", "--title", "No target", "--as", "project:tillr/agent"}, want: "recipient selector is required"},
		{name: "follow-up missing parent", args: []string{"survey", "--follow-up", "TILLR-999", "--title", "Missing", "--as", "project:tillr/agent"}, want: "fetch follow-up survey TILLR-999"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rc, _, errOut := runCLI(tc.args...)
			if rc == 0 {
				t.Fatalf("%s: expected non-zero exit code", tc.name)
			}
			if !strings.Contains(errOut, tc.want) {
				t.Fatalf("%s: expected %q in error %q", tc.name, tc.want, errOut)
			}
		})
	}
}

func TestCLIUnwatchAndBroadcastDiscussionSuppression(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var out, errBuf bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &out, &errBuf); rc != 0 {
		t.Fatalf("init failed: %s", errBuf.String())
	}
	cfg, _ := config.Load(cfgPath)
	tokens, _ := cfg.ResolveTokens()
	st, _ := store.NewMarkdownStore(cfg.StoreDir)
	idx, _ := index.Open(cfg.DBPath)
	h, _ := hub.New(cfg, st, idx)
	defer func() { _ = h.Close() }()
	srv, _ := server.New(h, server.Options{DisableWebUI: true})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runCLI := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		full := append(args, "--url", ts.URL, "--token", tokens[0])
		rc := Run(full, strings.NewReader(""), &o, &e)
		return rc, strings.TrimSpace(o.String()), strings.TrimSpace(e.String())
	}

	for _, slug := range []string{"tillr", "dotfiles", "alpha", "beta", "gamma"} {
		if rc, _, e := runCLI("adopt", slug, "--as", "project:"+slug+"/agent"); rc != 0 {
			t.Fatalf("adopt %s failed: %s", slug, e)
		}
	}

	// File a broadcast discussion ticket paging 4 peer projects.
	rc, tid, e := runCLI("file", "--project", "tillr", "--kind", "discussion",
		"--title", "Fleet scout request",
		"--body", "Paging @dotfiles @alpha @beta @gamma",
		"--as", "project:tillr/agent")
	if rc != 0 {
		t.Fatalf("file broadcast discussion failed (%d): %s", rc, e)
	}

	// dotfiles responds once, then beta posts an unrelated peer comment later.
	if rc, _, e := runCLI("comment", tid, "--body", "dotfiles scout report", "--as", "project:dotfiles/agent"); rc != 0 {
		t.Fatalf("dotfiles comment failed: %s", e)
	}
	time.Sleep(1100 * time.Millisecond)
	if rc, _, e := runCLI("comment", tid, "--body", "beta scout report", "--as", "project:beta/agent"); rc != 0 {
		t.Fatalf("beta comment failed: %s", e)
	}

	// Broadcast discussion suppression: dotfiles must NOT get woken by beta's unrelated peer report.
	_, dotAtt, _ := runCLI("attention", "--for", "dotfiles")
	if strings.Contains(dotAtt, "TILLR-1") {
		t.Fatalf("dotfiles was woken by unrelated peer reply on broadcast discussion: %q", dotAtt)
	}

	// Explicit unwatch removes all watcher variants and acks; explicit @dotfiles still wakes!
	if rc, uOut, e := runCLI("unwatch", tid, "--as", "project:dotfiles/agent"); rc != 0 || !strings.Contains(uOut, "unwatched") {
		t.Fatalf("unwatch failed: rc=%d out=%q err=%q", rc, uOut, e)
	}
	time.Sleep(1100 * time.Millisecond)
	if rc, _, e := runCLI("comment", tid, "--body", "@dotfiles quick follow-up question", "--as", "project:tillr/agent"); rc != 0 {
		t.Fatalf("targeted follow-up failed: %s", e)
	}
	_, dotAttAfterMention, _ := runCLI("attention", "--for", "dotfiles")
	if !strings.Contains(dotAttAfterMention, "targeted_comment") {
		t.Fatalf("explicit @dotfiles mention should still wake after unwatch: %q", dotAttAfterMention)
	}
}

func TestRootHelpListsAllSubcommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	rc := Run([]string{"--help"}, strings.NewReader(""), &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("flapboard --help exited %d: %s", rc, stderr.String())
	}
	help := stdout.String()
	want := []string{
		"init", "serve", "reindex", "doctor",
		"adopt", "projects", "file", "survey", "comment",
		"show", "list", "search", "update", "move",
		"attention", "ack", "unwatch", "watch", "version",
	}
	for _, cmd := range want {
		if !strings.Contains(help, "\n  "+cmd+" ") {
			t.Errorf("root --help missing subcommand %q\nhelp:\n%s", cmd, help)
		}
	}
}

func TestServeMultiBindAndShutdown(t *testing.T) {
	ln1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 1: %v", err)
	}
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = ln1.Close()
		t.Fatalf("listen 2: %v", err)
	}
	addr1 := ln1.Addr().String()
	addr2 := ln2.Addr().String()

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.NotFound(w, r)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- serveListeners(ctx, []net.Listener{ln1, ln2}, handler)
	}()

	client := &http.Client{Timeout: 2 * time.Second}
	for _, addr := range []string{addr1, addr2} {
		resp, err := client.Get("http://" + addr + "/v1/health")
		if err != nil {
			t.Fatalf("GET http://%s/v1/health: %v", addr, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET http://%s/v1/health status = %d, want 200", addr, resp.StatusCode)
		}
	}

	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("serveListeners returned error on shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for serveListeners shutdown")
	}
}

func TestValidateTrustActorAndWebUI(t *testing.T) {
	if err := validateTrustActorBindAddrs(true, []string{"127.0.0.1:8311", "[::1]:8311"}); err != nil {
		t.Fatalf("expected loopback-only bind addrs to pass trust-actor-header: %v", err)
	}
	if err := validateTrustActorBindAddrs(true, []string{"127.0.0.1:8311", "100.64.0.1:8311"}); err == nil {
		t.Fatal("expected CGNAT address to be rejected by --trust-actor-header")
	}
	if err := validateTrustActorBindAddrs(true, []string{"0.0.0.0:8311"}); err == nil {
		t.Fatal("expected 0.0.0.0 to be rejected by --trust-actor-header")
	}
	if err := validateTrustActorBindAddrs(false, []string{"100.64.0.1:8311"}); err != nil {
		t.Fatalf("unexpected error when trust-actor-header is false: %v", err)
	}

	if shouldDisableWebUI([]string{"127.0.0.1:8311", "100.64.0.1:8311"}, false, false, false) {
		t.Fatal("expected Web UI enabled for loopback + Tailscale CGNAT addresses")
	}
	if !shouldDisableWebUI([]string{"127.0.0.1:8311", "100.64.0.1:8311"}, true, false, false) {
		t.Fatal("expected Web UI disabled when --disable-web-ui is set")
	}
	if !shouldDisableWebUI([]string{"127.0.0.1:8311", "0.0.0.0:8311"}, false, false, false) {
		t.Fatal("expected Web UI disabled when any address is non-trusted")
	}
	if shouldDisableWebUI([]string{"0.0.0.0:8311"}, false, false, true) {
		t.Fatal("expected Web UI enabled when --read-only is set")
	}
}

func TestDoctorMultiBindAddrs(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	freeAddr := ln.Addr().String()
	_ = ln.Close()

	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok","epoch":"epoch-multi","head_seq":0,"store_mode":"local"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer healthySrv.Close()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	if _, _, _, err := config.Init(cfgPath, storeDir, dbPath, freeAddr); err != nil {
		t.Fatalf("config.Init: %v", err)
	}
	multiYAML := fmt.Sprintf(`bind_addrs:
  - %s
  - %s
store_dir: %s
db_path: %s
tokens:
  - name: default
    file: token
`, freeAddr, healthySrv.Listener.Addr().String(), storeDir, dbPath)
	if err := os.WriteFile(cfgPath, []byte(multiYAML), 0o600); err != nil {
		t.Fatalf("write multi config: %v", err)
	}

	var out, errBuf bytes.Buffer
	if code := Run([]string{"doctor", "--config", cfgPath}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("doctor multi-bind failed (%d): out=%s err=%s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "bind_addr[0]") || !strings.Contains(out.String(), "bind_addr[1]") {
		t.Fatalf("expected bind_addr[0] and bind_addr[1] in doctor output, got:\n%s", out.String())
	}

	foreignSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer foreignSrv.Close()
	badYAML := fmt.Sprintf(`bind_addrs:
  - %s
  - %s
store_dir: %s
db_path: %s
tokens:
  - name: default
    file: token
`, freeAddr, foreignSrv.Listener.Addr().String(), storeDir, dbPath)
	if err := os.WriteFile(cfgPath, []byte(badYAML), 0o600); err != nil {
		t.Fatalf("write bad multi config: %v", err)
	}
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"doctor", "--config", cfgPath}, strings.NewReader(""), &out, &errBuf); code == 0 {
		t.Fatalf("expected doctor to fail on collision in second bind_addr, got:\n%s", out.String())
	}
}

func TestNewClientURLResolution(t *testing.T) {
	xdgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdgDir)
	t.Setenv("FLAPBOARD_URL", "")
	t.Setenv("FLAPBOARD_TOKEN", "fb_test_tok")

	// 1. Missing config.yaml -> default 127.0.0.1:8311.
	c, err := newClient("", "", "")
	if err != nil {
		t.Fatalf("newClient default: %v", err)
	}
	if c.baseURL != "http://127.0.0.1:8311" {
		t.Fatalf("default baseURL = %q, want http://127.0.0.1:8311", c.baseURL)
	}

	// 2. config.yaml client_url fallback.
	cfgDir := filepath.Join(xdgDir, "flapboard")
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	cfgYAML := "bind_addr: 127.0.0.1:8311\nclient_url: http://100.64.0.5:8311/\nstore_dir: store\ndb_path: flapboard.db\n"
	if err := os.WriteFile(filepath.Join(cfgDir, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}
	c, err = newClient("", "", "")
	if err != nil {
		t.Fatalf("newClient config client_url: %v", err)
	}
	if c.baseURL != "http://100.64.0.5:8311" {
		t.Fatalf("config client_url baseURL = %q, want http://100.64.0.5:8311", c.baseURL)
	}

	// 3. FLAPBOARD_URL overrides config.yaml client_url.
	t.Setenv("FLAPBOARD_URL", "http://100.64.0.9:8311/")
	c, err = newClient("", "", "")
	if err != nil {
		t.Fatalf("newClient FLAPBOARD_URL: %v", err)
	}
	if c.baseURL != "http://100.64.0.9:8311" {
		t.Fatalf("FLAPBOARD_URL baseURL = %q, want http://100.64.0.9:8311", c.baseURL)
	}

	// 4. Explicit --url overrides FLAPBOARD_URL and config.yaml client_url.
	c, err = newClient("http://127.0.0.1:9999/", "", "")
	if err != nil {
		t.Fatalf("newClient --url: %v", err)
	}
	if c.baseURL != "http://127.0.0.1:9999" {
		t.Fatalf("--url baseURL = %q, want http://127.0.0.1:9999", c.baseURL)
	}
}

func TestCLISeedDemo(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".dev-store", "config.yaml")

	var out, errBuf bytes.Buffer
	code := Run([]string{"seed-demo", "--config", cfgPath, "--init-if-missing"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("seed-demo failed (%d): out=%s err=%s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "Seeded demo dataset") || !strings.Contains(out.String(), "5 projects") {
		t.Fatalf("unexpected seed-demo output: %q", out.String())
	}

	out.Reset()
	errBuf.Reset()
	code = Run([]string{"reindex", "--config", cfgPath}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("reindex failed (%d): out=%s err=%s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "Reindexed") {
		t.Fatalf("unexpected reindex output: %q", out.String())
	}
}

func TestCLISeedDemoProfileAndAt(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".dev-store", "config.yaml")

	var out, errBuf bytes.Buffer
	if code := Run([]string{"seed-demo", "--config", cfgPath, "--profile", "bogus"}, strings.NewReader(""), &out, &errBuf); code == 0 {
		t.Fatalf("unknown --profile accepted: out=%s", out.String())
	} else if !strings.Contains(errBuf.String(), "unknown --profile") {
		t.Fatalf("unknown --profile error = %q", errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"seed-demo", "--config", cfgPath, "--at", "not-a-time"}, strings.NewReader(""), &out, &errBuf); code == 0 {
		t.Fatalf("invalid --at accepted: out=%s", out.String())
	} else if !strings.Contains(errBuf.String(), "invalid --at") {
		t.Fatalf("invalid --at error = %q", errBuf.String())
	}

	out.Reset()
	errBuf.Reset()
	code := Run([]string{"seed-demo", "--config", cfgPath, "--init-if-missing", "--profile", "stress", "--at", "2026-12-20T12:00:00Z"}, strings.NewReader(""), &out, &errBuf)
	if code != 0 {
		t.Fatalf("seed-demo stress failed (%d): out=%s err=%s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "Seeded demo dataset") || !strings.Contains(out.String(), "41 projects") {
		t.Fatalf("unexpected stress seed output: %q", out.String())
	}
}

// waitForStoreReindex waits on watcher notifications, not elapsed time.
func waitForStoreReindex(ctx context.Context, events <-chan model.Event, ready func() error) error {
	var lastState error
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return fmt.Errorf("subscription closed before expected indexed state (last check: %v)", lastState)
			}
			if ev.Type == "store.reindexed" {
				// A previous batch may have finished before the latest write.
				// Only a notification AND the expected indexed state are a barrier.
				lastState = ready()
				if lastState == nil {
					return nil
				}
			}
		case <-ctx.Done():
			return fmt.Errorf("%w waiting for expected indexed state (last check: %v)", ctx.Err(), lastState)
		}
	}
}

func TestWatchStoreReadOnly_WaitForIndexedState(t *testing.T) {
	// Two reindexes can straddle an external write. The first notification
	// does not prove that the index includes the write we are waiting for.
	events := make(chan model.Event, 3)
	events <- model.Event{Type: "store.reindexed"}
	events <- model.Event{Type: "ticket.created"}
	events <- model.Event{Type: "store.reindexed"}
	close(events)

	checks := 0
	err := waitForStoreReindex(context.Background(), events, func() error {
		checks++
		if checks == 1 {
			return errors.New("comments = [], want External comment")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checks != 2 {
		t.Fatalf("indexed-state checks = %d, want 2 (stale then current)", checks)
	}
}

func TestWatchStoreReadOnly_WaitRejectsIncompleteSync(t *testing.T) {
	for _, eventType := range []string{"store.reindexed", "ticket.created"} {
		t.Run(eventType, func(t *testing.T) {
			events := make(chan model.Event, 1)
			events <- model.Event{Type: eventType}
			close(events)
			err := waitForStoreReindex(context.Background(), events, func() error {
				if eventType != "store.reindexed" {
					t.Fatal("checked state without a reindex notification")
				}
				return errors.New("comment not indexed yet")
			})
			if err == nil {
				t.Fatal("incomplete sync succeeded without expected indexed state")
			}
		})
	}

	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := waitForStoreReindex(ctx, make(chan model.Event), func() error {
			t.Fatal("checked state without a reindex notification")
			return nil
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	})
}

func TestWatchStoreReadOnly_FSNotifySync(t *testing.T) {
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	cfg := &config.Config{
		StoreDir: storeDir,
		DBPath:   dbPath,
		Tokens:   []config.TokenEntry{{Name: "test", Value: "fb_ro_test"}},
	}

	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	done, err := startWatchStoreReadOnly(ctx, storeDir, h, logger, 30*time.Millisecond)
	if err != nil {
		t.Fatalf("startWatchStoreReadOnly: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		<-done
	})

	sub, err := h.Subscribe(ctx, index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	waitReindex := func(step string, ready func() error) {
		t.Helper()
		waitCtx, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		if err := waitForStoreReindex(waitCtx, sub.Live, ready); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
	}

	// Simulate an external writer sharing the same store directory.
	extStore, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Adopt a new project externally (creates new project directory + project.yaml).
	if _, err := extStore.AdoptProject(model.Project{Slug: "acme", DisplayName: "Acme"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	waitReindex("adopt project", func() error {
		projects, err := h.ListProjects()
		if err != nil {
			return err
		}
		for _, project := range projects {
			if project == "acme" {
				return nil
			}
		}
		return fmt.Errorf("projects = %v, want acme", projects)
	})

	// 2. File a new ticket externally (creates new ticket directory + ticket.md).
	created, err := extStore.CreateTicket(model.Ticket{
		Project: "acme",
		Kind:    "bug",
		Title:   "First external ticket",
		Body:    "Initial body",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	waitTicketTitle := func(want string) func() error {
		return func() error {
			ticket, _, err := h.GetTicket(created.ID, "")
			if err != nil {
				return err
			}
			if ticket.Title != want {
				return fmt.Errorf("title = %q, want %q", ticket.Title, want)
			}
			return nil
		}
	}
	waitReindex("create ticket", waitTicketTitle("First external ticket"))

	gotTicket, _, err := h.GetTicket(created.ID, "")
	if err != nil {
		t.Fatalf("GetTicket after create: %v", err)
	}
	if gotTicket.Title != "First external ticket" {
		t.Fatalf("title = %q, want %q", gotTicket.Title, "First external ticket")
	}

	// 3. Add a comment externally (creates new comments/ subdirectory + comment .md file).
	if _, _, err := extStore.AddComment(created.ID, "commenter", "External comment", ""); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	waitReindex("add comment", func() error {
		_, comments, err := h.GetTicket(created.ID, "")
		if err != nil {
			return err
		}
		if len(comments) != 1 || comments[0].Body != "External comment" {
			return fmt.Errorf("comments = %+v, want 1 comment with body %q", comments, "External comment")
		}
		return nil
	})

	_, comments, err := h.GetTicket(created.ID, "")
	if err != nil {
		t.Fatalf("GetTicket after comment: %v", err)
	}
	if len(comments) != 1 || comments[0].Body != "External comment" {
		t.Fatalf("comments = %+v, want 1 comment with body %q", comments, "External comment")
	}

	// 4. Edit ticket.md externally.
	ticketMDPath := filepath.Join(storeDir, "acme", created.DisplayID(), "ticket.md")
	raw, err := os.ReadFile(ticketMDPath)
	if err != nil {
		t.Fatalf("ReadFile ticket.md: %v", err)
	}
	edited := strings.Replace(string(raw), "First external ticket", "Edited external ticket", 1)
	if err := os.WriteFile(ticketMDPath, []byte(edited), 0o644); err != nil {
		t.Fatalf("WriteFile ticket.md: %v", err)
	}
	waitReindex("edit ticket", waitTicketTitle("Edited external ticket"))

	gotTicket, _, err = h.GetTicket(created.ID, "")
	if err != nil {
		t.Fatalf("GetTicket after edit: %v", err)
	}
	if gotTicket.Title != "Edited external ticket" {
		t.Fatalf("title after edit = %q, want %q", gotTicket.Title, "Edited external ticket")
	}
}

func doctorTestHub(t *testing.T, token string) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/health":
			_, _ = w.Write([]byte(`{"status":"ok","epoch":"abc123","head_seq":0}`))
		case "/v1/projects":
			if r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			_, _ = w.Write([]byte(`{"projects":[{"slug":"a"},{"slug":"b"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

type doctorJSON struct {
	OK     bool          `json:"ok"`
	Mode   string        `json:"mode"`
	Checks []doctorCheck `json:"checks"`
}

func runDoctorJSON(t *testing.T, args ...string) (doctorJSON, int, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	rc := Run(append([]string{"doctor", "--json"}, args...), strings.NewReader(""), &out, &errBuf)
	var got doctorJSON
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("doctor --json output not JSON (%v): out=%q err=%q", err, out.String(), errBuf.String())
	}
	return got, rc, errBuf.String()
}

func checkByName(t *testing.T, d doctorJSON, name string) doctorCheck {
	t.Helper()
	for _, c := range d.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q missing in %+v", name, d.Checks)
	return doctorCheck{}
}

func TestDoctorClientModes(t *testing.T) {
	ts := doctorTestHub(t, "good")
	names := []string{"config", "client_url", "token", "health", "auth"}

	assertAllOK := func(t *testing.T, d doctorJSON, rc int) {
		t.Helper()
		if rc != 0 || !d.OK || d.Mode != "client" || len(d.Checks) != len(names) {
			t.Fatalf("expected ok client run, rc=%d doc=%+v", rc, d)
		}
		for i, n := range names {
			if d.Checks[i].Name != n || !d.Checks[i].OK {
				t.Fatalf("check %d = %+v, want ok %s", i, d.Checks[i], n)
			}
		}
		if got := checkByName(t, d, "auth").Detail; got != "ok (2 projects)" {
			t.Fatalf("auth detail = %q", got)
		}
		if got := checkByName(t, d, "health").Detail; got != "200 OK (epoch=abc123)" {
			t.Fatalf("health detail = %q", got)
		}
	}
	noDB := func(t *testing.T, dir string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(dir, "flapboard.db")); !os.IsNotExist(err) {
			t.Fatalf("flapboard.db must not exist in %s (err=%v)", dir, err)
		}
	}

	t.Run("client_url-only config", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(cfgPath, []byte("client_url: "+ts.URL+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("FLAPBOARD_URL", "")
		t.Setenv("FLAPBOARD_TOKEN", "good")
		d, rc, _ := runDoctorJSON(t, "--config", cfgPath)
		assertAllOK(t, d, rc)
		noDB(t, dir)
	})

	t.Run("FLAPBOARD_URL with default config missing", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		t.Setenv("FLAPBOARD_URL", ts.URL)
		t.Setenv("FLAPBOARD_TOKEN", "good")
		d, rc, _ := runDoctorJSON(t)
		assertAllOK(t, d, rc)
		if got := checkByName(t, d, "config").Detail; got != "default (not found)" {
			t.Fatalf("config detail = %q", got)
		}
		noDB(t, dir)
	})

	t.Run("--client with text output", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", dir)
		t.Setenv("FLAPBOARD_URL", "")
		var out, errBuf bytes.Buffer
		rc := Run([]string{"doctor", "--client", "--url", ts.URL, "--token", "good"}, strings.NewReader(""), &out, &errBuf)
		if rc != 0 {
			t.Fatalf("rc=%d out=%s err=%s", rc, out.String(), errBuf.String())
		}
		for _, n := range names {
			if !strings.Contains(out.String(), "✓ "+n) {
				t.Fatalf("missing passing %s line:\n%s", n, out.String())
			}
		}
		if strings.Contains(out.String(), "good") {
			t.Fatalf("token leaked in output:\n%s", out.String())
		}
		noDB(t, dir)
	})

	t.Run("bad token fails auth", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("FLAPBOARD_URL", "")
		d, rc, _ := runDoctorJSON(t, "--client", "--url", ts.URL, "--token", "bad")
		if rc == 0 || d.OK {
			t.Fatalf("expected failure, rc=%d doc=%+v", rc, d)
		}
		if !checkByName(t, d, "health").OK || checkByName(t, d, "auth").OK {
			t.Fatalf("expected health ok / auth failed: %+v", d.Checks)
		}
	})

	t.Run("unreachable hub fails health", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("FLAPBOARD_URL", "")
		d, rc, _ := runDoctorJSON(t, "--client", "--url", "http://127.0.0.1:1", "--token", "x")
		if rc == 0 || d.OK || checkByName(t, d, "health").OK {
			t.Fatalf("expected health failure, rc=%d doc=%+v", rc, d)
		}
	})

	t.Run("client and server conflict", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		rc := Run([]string{"doctor", "--client", "--server"}, strings.NewReader(""), &out, &errBuf)
		if rc == 0 || !strings.Contains(errBuf.String(), "mutually exclusive") || out.Len() != 0 {
			t.Fatalf("rc=%d out=%q err=%q", rc, out.String(), errBuf.String())
		}
	})
}

func TestDoctorServerModeJSONAndForce(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	cfgPath := initDoctorTestConfig(t, addr)

	d, rc, _ := runDoctorJSON(t, "--config", cfgPath)
	if rc != 0 || !d.OK || d.Mode != "server" {
		t.Fatalf("rc=%d doc=%+v", rc, d)
	}
	checkByName(t, d, "store")

	// A URL in the environment selects client mode unless --server is forced.
	t.Setenv("FLAPBOARD_URL", "http://127.0.0.1:1")
	d, _, _ = runDoctorJSON(t, "--config", cfgPath)
	if d.Mode != "client" {
		t.Fatalf("mode = %q, want client", d.Mode)
	}
	d, rc, _ = runDoctorJSON(t, "--config", cfgPath, "--server")
	if rc != 0 || d.Mode != "server" {
		t.Fatalf("rc=%d doc=%+v", rc, d)
	}
}

func TestWatchInfersScopeFromActor(t *testing.T) {
	var gotFor atomic.Value
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/attention" {
			gotFor.Store(strings.Join(r.URL.Query()["for"], ","))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[{"for_project":"yolo-mac","reason":"incoming_open","ticket_id":"YOLO-MAC-1","display_id":"YOLO-MAC-1-x","project":"yolo-mac","status":"open","kind":"bug","priority":"high","title":"t"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()
	t.Setenv("FLAPBOARD_FOR", "")

	t.Run("project actor infers --for", func(t *testing.T) {
		t.Setenv("FLAPBOARD_ACTOR", "project:yolo-mac/agent")
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"watch", "--url", ts.URL, "--token", "tok", "--once", "--json"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("rc=%d stderr=%q", rc, stderr.String())
		}
		if got, _ := gotFor.Load().(string); got != "yolo-mac" {
			t.Fatalf("for = %q, want yolo-mac", got)
		}
	})

	t.Run("explicit --for overrides actor", func(t *testing.T) {
		t.Setenv("FLAPBOARD_ACTOR", "project:yolo-mac/agent")
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"watch", "--for", "other", "--url", ts.URL, "--token", "tok", "--once", "--json"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("rc=%d stderr=%q", rc, stderr.String())
		}
		if got, _ := gotFor.Load().(string); got != "other" {
			t.Fatalf("for = %q, want other", got)
		}
	})

	for _, actor := range []string{"", "human:matt"} {
		t.Run("no scope for actor "+actor, func(t *testing.T) {
			t.Setenv("FLAPBOARD_ACTOR", actor)
			var stdout, stderr bytes.Buffer
			rc := Run([]string{"watch", "--url", ts.URL, "--token", "tok", "--once"}, strings.NewReader(""), &stdout, &stderr)
			if rc == 0 || !strings.Contains(stderr.String(), "watch requires a scope") {
				t.Fatalf("rc=%d stderr=%q", rc, stderr.String())
			}
		})
	}

	t.Run("explicit --project does not inject duty scope", func(t *testing.T) {
		t.Setenv("FLAPBOARD_ACTOR", "project:yolo-mac/agent")
		gotFor.Store("unset")
		var stdout, stderr bytes.Buffer
		done := make(chan int, 1)
		go func() {
			done <- Run([]string{"watch", "--project", "p", "--url", ts.URL, "--token", "tok", "--once"}, strings.NewReader(""), &stdout, &stderr)
		}()
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
		}
		if got, _ := gotFor.Load().(string); got != "unset" {
			t.Fatalf("attention queried with for=%q despite explicit --project", got)
		}
	})
}

func TestDoctorScopedTokens(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "")
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	cfgPath := filepath.Join(dir, "config.yaml")
	validYAML := "bind_addr: " + addr + "\nstore_dir: " + storeDir + "\ndb_path: " + dbPath + "\ntokens:\n  - name: alpha-jail\n    value: fb_alpha\n    project: alpha\n"
	if err := os.WriteFile(cfgPath, []byte(validYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	d, rc, _ := runDoctorJSON(t, "--config", cfgPath)
	if rc != 0 || !d.OK {
		t.Fatalf("doctor failed rc=%d doc=%+v", rc, d)
	}
	sc := checkByName(t, d, "token-scope")
	if !sc.OK || !strings.Contains(sc.Detail, "alpha-jail bound to alpha") {
		t.Fatalf("unexpected token-scope check: %+v", sc)
	}

	// Invalid project slug in scoped token fails tokens check cleanly.
	badYAML := "bind_addr: " + addr + "\nstore_dir: " + storeDir + "\ndb_path: " + dbPath + "\ntokens:\n  - name: bad-jail\n    value: fb_bad\n    project: \"Bad Slug!\"\n"
	if err := os.WriteFile(cfgPath, []byte(badYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	d, rc, _ = runDoctorJSON(t, "--config", cfgPath)
	if rc == 0 || d.OK || checkByName(t, d, "tokens").OK {
		t.Fatalf("expected tokens failure on invalid scoped token, rc=%d doc=%+v", rc, d)
	}
}

func TestProjectsShow(t *testing.T) {
	created := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	updated := time.Date(2026, 12, 2, 12, 30, 0, 0, time.UTC)
	payload := struct {
		Projects []model.ProjectSummary `json:"projects"`
	}{
		Projects: []model.ProjectSummary{
			{
				Project: model.Project{
					Slug:        "polyclav",
					Type:        "managed",
					DisplayName: "PolyClav",
					Description: "Polyphonic synth",
					IDPrefix:    "PC",
					Kinds:       []string{"bug", "feature"},
					Repo:        "https://example.com/polyclav",
					Keywords:    []string{"synth", "audio"},
					Topics:      []string{"midi", "usb"},
					Metadata:    map[string]string{"lang": "rust", "arch": "arm64"},
					Sync: &model.ProjectSyncConfig{
						GitHub: &model.GitHubSyncConfig{
							Enabled:      true,
							Issues:       true,
							PullRequests: false,
						},
					},
					CreatedAt: created,
					UpdatedAt: updated,
				},
				OpenCount:  3,
				TotalCount: 7,
			},
		},
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/projects" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(payload)
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	t.Run("text output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"projects", "show", "polyclav", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("rc=%d stderr=%q", rc, stderr.String())
		}
		out := stdout.String()
		for _, want := range []string{
			"polyclav (managed | prefix PC)",
			"Name:        PolyClav",
			"Description: Polyphonic synth",
			"Repo:        https://example.com/polyclav",
			"Tickets:     3 open / 7 total",
			"Kinds:       bug, feature",
			"Keywords:    synth, audio",
			"Topics:      midi, usb",
			"Metadata:    arch=arm64, lang=rust",
			"GitHub Sync: enabled=true repo=https://example.com/polyclav issues=true prs=false releases=false",
			"Created:     2026-12-01T10:00:00Z",
			"Updated:     2026-12-02T12:30:00Z",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("text output missing %q\ngot:\n%s", want, out)
			}
		}
	})

	t.Run("json output", func(t *testing.T) {
		for _, args := range [][]string{
			{"projects", "show", "polyclav", "--json", "--url", ts.URL, "--token", "tok"},
			{"projects", "show", "--json", "--url", ts.URL, "--token", "tok", "polyclav"},
		} {
			var stdout, stderr bytes.Buffer
			rc := Run(args, strings.NewReader(""), &stdout, &stderr)
			if rc != 0 {
				t.Fatalf("args=%v rc=%d stderr=%q", args, rc, stderr.String())
			}
			var got model.ProjectSummary
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("unmarshal json: %v\nraw:\n%s", err, stdout.String())
			}
			if got.Slug != "polyclav" || got.DisplayName != "PolyClav" || got.OpenCount != 3 || got.TotalCount != 7 {
				t.Fatalf("unexpected decoded project: %+v", got)
			}
			if got.Metadata["lang"] != "rust" || len(got.Keywords) != 2 {
				t.Fatalf("unexpected metadata/keywords: %+v", got)
			}
		}
	})

	t.Run("not found", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"projects", "show", "missing", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 1 || !strings.Contains(stderr.String(), `project "missing" not found`) {
			t.Fatalf("rc=%d stderr=%q", rc, stderr.String())
		}
	})

	t.Run("missing slug", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"projects", "show"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 1 || !strings.Contains(stderr.String(), "usage: flapboard projects show <slug>") {
			t.Fatalf("rc=%d stderr=%q", rc, stderr.String())
		}
	})
}

func TestSingularProjectHint(t *testing.T) {
	for _, args := range [][]string{
		{"project"},
		{"project", "show", "tillr"},
		{"project", "--json"},
	} {
		var stdout, stderr bytes.Buffer
		rc := Run(args, strings.NewReader(""), &stdout, &stderr)
		if rc != 2 {
			t.Fatalf("args=%v rc=%d, want 2", args, rc)
		}
		errOut := stderr.String()
		if !strings.Contains(errOut, `unknown command "project"`) || !strings.Contains(errOut, `did you mean "flapboard projects"?`) {
			t.Fatalf("args=%v unexpected stderr:\n%s", args, errOut)
		}
	}
}

func TestInboxCommandHint(t *testing.T) {
	for _, args := range [][]string{
		{"inbox"},
		{"inbox", "--for", "tillr"},
		{"inbox", "--json"},
	} {
		var stdout, stderr bytes.Buffer
		rc := Run(args, strings.NewReader(""), &stdout, &stderr)
		if rc != 2 {
			t.Fatalf("args=%v rc=%d, want 2", args, rc)
		}
		if stdout.Len() != 0 {
			t.Fatalf("args=%v expected empty stdout, got %q", args, stdout.String())
		}
		errOut := stderr.String()
		if !strings.Contains(errOut, `unknown command "inbox"`) ||
			!strings.Contains(errOut, "flapboard attention --for <slug>") ||
			!strings.Contains(errOut, "flapboard list --project inbox") {
			t.Fatalf("args=%v unexpected stderr:\n%s", args, errOut)
		}
		if strings.Contains(errOut, "Host / admin commands:") {
			t.Fatalf("args=%v stderr unexpectedly dumped full usage:\n%s", args, errOut)
		}
	}
}

func TestAttention404VersionSkewError(t *testing.T) {
	t.Run("raw 404 reports actionable version-skew error", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer ts.Close()

		var stdout, stderr bytes.Buffer
		rc := Run([]string{"attention", "--for", "proj-c", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr)
		if rc == 0 {
			t.Fatalf("expected non-zero exit code on 404, got 0 (stdout=%q stderr=%q)", stdout.String(), stderr.String())
		}
		errText := stderr.String()
		if strings.Contains(errText, "404 page not found") {
			t.Fatalf("expected actionable version-skew error instead of raw 404 body, got %q", errText)
		}
		for _, want := range []string{"version skew", "upgrade", "--project", "--watcher", "--exclude-actor"} {
			if !strings.Contains(errText, want) {
				t.Errorf("stderr %q missing %q", errText, want)
			}
		}
	})

	t.Run("structured 404 project_not_adopted is preserved", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"project_not_adopted","error":"project \"proj-c\" is not adopted"}`))
		}))
		defer ts.Close()

		var stdout, stderr bytes.Buffer
		rc := Run([]string{"attention", "--for", "proj-c", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr)
		if rc == 0 {
			t.Fatalf("expected non-zero exit code, got 0")
		}
		errText := stderr.String()
		if !strings.Contains(errText, "project_not_adopted (404)") {
			t.Fatalf("expected structured project_not_adopted error, got %q", errText)
		}
	})

	t.Run("non-404 error handling is unchanged", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("internal boom"))
		}))
		defer ts.Close()

		var stdout, stderr bytes.Buffer
		rc := Run([]string{"attention", "--for", "proj-c", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr)
		if rc == 0 {
			t.Fatalf("expected non-zero exit code, got 0")
		}
		if !strings.Contains(stderr.String(), "HTTP 500: internal boom") {
			t.Fatalf("expected raw HTTP 500 error, got %q", stderr.String())
		}
	})
}

func TestCLICommentPublicFlagAndGuardrails(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "db"),
		Tokens:   []config.TokenEntry{{Name: "t", Value: "tok"}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		_ = idx.Close()
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "proj", DisplayName: "proj"}); err != nil {
		t.Fatal(err)
	}
	ghTicket, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "proj",
		Actor:   "github-sync",
		Title:   "External issue",
		Ref:     model.ExternalRef{Adapter: "github", Key: "o/r#42", Kind: "issue", URL: "https://github.com/o/r/issues/42"},
	})
	if err != nil {
		t.Fatal(err)
	}
	localTicket, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "proj",
		Kind:    "bug",
		Title:   "Local bug",
		Actor:   "project:proj/agent",
	})
	if err != nil {
		t.Fatal(err)
	}

	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var capturedPayloads []map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comments") {
			raw, _ := io.ReadAll(r.Body)
			var m map[string]any
			if err := json.Unmarshal(raw, &m); err == nil {
				mu.Lock()
				capturedPayloads = append(capturedPayloads, m)
				mu.Unlock()
			}
			r.Body = io.NopCloser(bytes.NewReader(raw))
		}
		srv.Handler().ServeHTTP(w, r)
	}))
	defer ts.Close()

	runCLI := func(args ...string) (int, string, string) {
		var o, e bytes.Buffer
		full := append(args, "--url", ts.URL, "--token", "tok")
		rc := Run(full, strings.NewReader(""), &o, &e)
		return rc, strings.TrimSpace(o.String()), strings.TrimSpace(e.String())
	}

	// 1. Default `flapboard comment` on a GitHub-sourced ticket omits visibility and stays internal.
	rc, out, errOut := runCLI("comment", ghTicket.ID, "--body", "internal triage note", "--as", "project:proj/agent")
	if rc != 0 {
		t.Fatalf("default comment failed (%d): %s", rc, errOut)
	}
	if strings.Contains(out, "/outbox") {
		t.Fatalf("default internal comment should not print /outbox notice, got %q", out)
	}
	mu.Lock()
	firstPayload := capturedPayloads[0]
	mu.Unlock()
	if _, hasVis := firstPayload["visibility"]; hasVis {
		t.Fatalf("default comment should not send visibility field, got %v", firstPayload)
	}
	_, comments, err := h.GetTicket(ghTicket.ID, "")
	if err != nil || len(comments) != 1 {
		t.Fatalf("GetTicket comments = %v, err = %v", comments, err)
	}
	if comments[0].EffectiveVisibility() != model.VisibilityInternal || comments[0].ExternalState != "" {
		t.Fatalf("default comment visibility/state = (%q, %q), want (internal, \"\")", comments[0].EffectiveVisibility(), comments[0].ExternalState)
	}

	// 2. `flapboard comment --public` on a GitHub-sourced ticket sends visibility=public,
	//    queues pending_approval, and prints the Web UI /outbox approval notice.
	rc, out, errOut = runCLI("comment", ghTicket.ID, "--public", "--body", "public reply draft", "--as", "project:proj/agent")
	if rc != 0 {
		t.Fatalf("comment --public failed (%d): %s", rc, errOut)
	}
	if !strings.Contains(out, "/outbox") {
		t.Fatalf("expected /outbox approval notice in stdout, got %q", out)
	}
	mu.Lock()
	secondPayload := capturedPayloads[1]
	mu.Unlock()
	if secondPayload["visibility"] != model.VisibilityPublic {
		t.Fatalf("expected visibility=%q in payload, got %v", model.VisibilityPublic, secondPayload["visibility"])
	}
	_, comments, err = h.GetTicket(ghTicket.ID, "")
	if err != nil || len(comments) != 2 {
		t.Fatalf("GetTicket comments = %v, err = %v", comments, err)
	}
	if comments[1].Visibility != model.VisibilityPublic || comments[1].ExternalState != model.ExternalStatePendingApproval {
		t.Fatalf("public comment visibility/state = (%q, %q), want (public, pending_approval)", comments[1].Visibility, comments[1].ExternalState)
	}

	// 3. `flapboard comment --public` on a local ticket fails with HTTP 400 clearly surfaced on stderr.
	rc, _, errOut = runCLI("comment", localTicket.ID, "--public", "--body", "should fail", "--as", "project:proj/agent")
	if rc == 0 {
		t.Fatalf("expected non-zero exit code for --public on local ticket")
	}
	if !strings.Contains(errOut, "400") || !strings.Contains(errOut, "GitHub-sourced") {
		t.Fatalf("expected HTTP 400 local ticket error on stderr, got %q", errOut)
	}
	_, localComments, err := h.GetTicket(localTicket.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(localComments) != 0 {
		t.Fatalf("expected 0 comments on local ticket after rejected --public, got %d", len(localComments))
	}
}

type mockPublishRunner struct {
	mu    sync.Mutex
	calls [][]string
	out   []byte
	err   error
}

func (m *mockPublishRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	m.mu.Lock()
	m.calls = append(m.calls, append([]string(nil), args...))
	m.mu.Unlock()
	return m.out, m.err
}

func TestStartGitHubSyncWiresCommentPublisher(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "db")}
	st, _ := store.NewMarkdownStore(cfg.StoreDir)
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		_ = idx.Close()
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "proj", DisplayName: "proj"}); err != nil {
		t.Fatal(err)
	}
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "proj",
		Actor:   "github-sync",
		Title:   "External issue",
		Ref:     model.ExternalRef{Adapter: "github", Key: "o/r#7", Kind: "issue", URL: "https://github.com/o/r/issues/7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, c, _, err := h.AddComment(tk.ID, hub.AddCommentInput{
		Actor:      "project:proj/agent",
		Body:       "Ready to post",
		Visibility: model.VisibilityPublic,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Under --read-only, publisher must NOT be wired.
	ro := &mockPublishRunner{out: []byte("https://github.com/o/r/issues/7#issuecomment-12345\n")}
	if startGitHubSync(ctx, h, true, ro, &bytes.Buffer{}) {
		t.Fatal("startGitHubSync returned true under --read-only")
	}
	if _, _, err := h.ApproveOutboxComment(ctx, tk.ID, c.ID, hub.ApproveOutboxCommentInput{Actor: "human"}); err == nil {
		t.Fatal("expected ApproveOutboxComment to fail when publisher is not wired under --read-only")
	}

	// In read-write mode, startGitHubSync wires the publisher using the supplied runner.
	rw := &mockPublishRunner{out: []byte("https://github.com/o/r/issues/7#issuecomment-12345\n")}
	if !startGitHubSync(ctx, h, false, rw, &bytes.Buffer{}) {
		t.Fatal("startGitHubSync returned false in read-write mode")
	}
	// Verify ExecRunner satisfies githubsync.Runner at compile time (matches cmdServe wiring).
	var _ githubsync.Runner = githubsync.ExecRunner{}

	_, published, err := h.ApproveOutboxComment(ctx, tk.ID, c.ID, hub.ApproveOutboxCommentInput{Actor: "human"})
	if err != nil {
		t.Fatalf("ApproveOutboxComment failed: %v", err)
	}
	if published.ExternalState != model.ExternalStatePublished || published.ExternalID != "12345" {
		t.Fatalf("published comment = %+v, want published with ExternalID 12345", published)
	}
	rw.mu.Lock()
	defer rw.mu.Unlock()
	if len(rw.calls) == 0 {
		t.Fatal("expected mock runner to be invoked by wired publisher")
	}
}

func TestCLI_GitHubStatusEnableAndServeWiring(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "")
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")

	var out, errBuf bytes.Buffer
	if code := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("init failed (%d): %s", code, errBuf.String())
	}

	origRunner := githubProbeRunner
	t.Cleanup(func() { githubProbeRunner = origRunner })
	githubProbeRunner = &mockPublishRunner{out: []byte("gh version 2.60.0\nLogged in to github.com account octocat\n")}

	// 1. flapboard github status --config <path> --json (before enable -> ready: false).
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"github", "status", "--config", cfgPath, "--json"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("github status failed (%d): %s", code, errBuf.String())
	}
	var st githubsync.GitHubStatus
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatalf("decode status json: %v (%s)", err, out.String())
	}
	if !st.GHInstalled || !st.GHAuthenticated || st.GHUser != "octocat" || st.UpstreamEnabled || st.Ready {
		t.Fatalf("status before enable = %+v", st)
	}

	// 2. flapboard github enable --config <path>.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"github", "enable", "--config", cfgPath}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("github enable failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "github_upstream.enabled: true") {
		t.Fatalf("enable output = %q", out.String())
	}

	// 3. flapboard github status --config <path> (after enable -> ready: true).
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"github", "status", "--config", cfgPath}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("github status after enable failed (%d): %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "upstream_enabled: true") || !strings.Contains(out.String(), "ready: true") {
		t.Fatalf("status after enable output = %q", out.String())
	}

	// 4. Verify startGitHubSync wires IssueCreator in read-write mode (and not in --read-only).
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, s, idx)
	if err != nil {
		_ = idx.Close()
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "siding-test", Type: model.BoardTypeExternal, Repo: "owner/repo", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "siding-test", Kind: "bug", Title: "CLI upstream test", Actor: "human"})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Under --read-only, IssueCreator is not wired.
	if startGitHubSync(ctx, h, true, &mockPublishRunner{out: []byte("https://github.com/owner/repo/issues/11\n")}, &bytes.Buffer{}) {
		t.Fatal("startGitHubSync returned true under --read-only")
	}
	if _, _, err := h.UpstreamTicket(ctx, tk.ID, hub.UpstreamTicketInput{ApprovedBy: "human:matt"}); err == nil {
		t.Fatal("expected UpstreamTicket to fail when IssueCreator is not wired")
	}

	// In read-write mode, IssueCreator is wired and succeeds.
	rwRunner := &mockPublishRunner{out: []byte("https://github.com/owner/repo/issues/11\n")}
	if !startGitHubSync(ctx, h, false, rwRunner, &bytes.Buffer{}) {
		t.Fatal("startGitHubSync returned false in read-write mode")
	}
	upTk, _, err := h.UpstreamTicket(ctx, tk.ID, hub.UpstreamTicketInput{ApprovedBy: "human:matt"})
	if err != nil {
		t.Fatalf("UpstreamTicket after wiring: %v", err)
	}
	if upTk.ExternalRef == nil || upTk.ExternalRef.Key != "owner/repo#11" || upTk.Status != "upstreamed" {
		t.Fatalf("upTk = %+v", upTk)
	}
}

func TestCLI_FeedbackCommand(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	tok := "test-feedback-token"
	cfgYAML := "bind_addr: 127.0.0.1:0\nstore_dir: " + storeDir + "\ndb_path: " + dbPath + "\ntokens:\n  - name: human\n    value: " + tok + "\n"
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	// Adopt a managed "flapboard" project first to verify zero collision.
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
		Slug:        "flapboard",
		DisplayName: "Flapboard Managed",
		Type:        model.BoardTypeManaged,
		Actor:       "human",
	}); err != nil {
		t.Fatal(err)
	}

	srv, err := server.New(h, server.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	rc := Run([]string{
		"feedback",
		"--url", ts.URL,
		"--token", tok,
		"--as", "human:matt",
		"--kind", "bug",
		"--title", "SSE reconnect drops",
		"--body", "Steps to repro:\n1. Open board",
	}, strings.NewReader(""), &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("flapboard feedback failed (%d): stdout=%s stderr=%s", rc, stdout.String(), stderr.String())
	}
	out := stdout.String()
	wantReviewURL := ts.URL + "/tickets/FLAPBOARD-FEEDBACK-1"
	wantGitHubURL := githubsync.PrefilledIssueURL("mschulkind-oss/flapboard", "SSE reconnect drops", "Steps to repro:\n1. Open board")
	for _, want := range []string{
		"FLAPBOARD-FEEDBACK-1",
		"flapboard-feedback",
		"mschulkind-oss/flapboard",
		wantReviewURL,
		wantGitHubURL,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("feedback output missing %q:\n%s", want, out)
		}
	}

	// Verify flapboard-feedback siding was created with mschulkind-oss/flapboard, leaving managed "flapboard" untouched.
	fbProj, err := st.GetProject("flapboard-feedback")
	if err != nil {
		t.Fatalf("GetProject(flapboard-feedback): %v", err)
	}
	if fbProj.EffectiveType() != model.BoardTypeExternal || fbProj.Repo != "mschulkind-oss/flapboard" {
		t.Fatalf("flapboard-feedback proj = %+v", fbProj)
	}
	managedProj, err := st.GetProject("flapboard")
	if err != nil || managedProj.EffectiveType() != model.BoardTypeManaged {
		t.Fatalf("managed flapboard project altered: %+v, err=%v", managedProj, err)
	}
	tk, _, err := h.GetTicket("FLAPBOARD-FEEDBACK-1", "")
	if err != nil || tk.Kind != "bug" || tk.Project != "flapboard-feedback" {
		t.Fatalf("created feedback ticket = %+v, err=%v", tk, err)
	}

	// Verify --json output includes review_url and github_fallback_url.
	stdout.Reset()
	stderr.Reset()
	rc = Run([]string{
		"feedback",
		"--url", ts.URL,
		"--token", tok,
		"--as", "human:matt",
		"--title", "Second feedback",
		"--json",
	}, strings.NewReader(""), &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("flapboard feedback --json failed (%d): %s", rc, stderr.String())
	}
	var jsonOut map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &jsonOut); err != nil {
		t.Fatalf("unmarshal --json output: %v\n%s", err, stdout.String())
	}
	if jsonOut["id"] != "FLAPBOARD-FEEDBACK-2" || jsonOut["review_url"] != ts.URL+"/tickets/"+jsonOut["display_id"].(string) {
		t.Fatalf("unexpected --json output: %+v", jsonOut)
	}
	if got, _ := jsonOut["github_fallback_url"].(string); !strings.HasPrefix(got, "https://github.com/mschulkind-oss/flapboard/issues/new") {
		t.Fatalf("unexpected github_fallback_url: %q", got)
	}
}

func TestCLIWatchAfterSeqEpochCursorAndReset(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	var initOut, initErr bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", filepath.Join(tmp, "store"), "--db", filepath.Join(tmp, "flapboard.db")}, strings.NewReader(""), &initOut, &initErr); rc != 0 {
		t.Fatalf("init failed: %s", initErr.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("tokens: %v", err)
	}
	st, _ := store.NewMarkdownStore(cfg.StoreDir)
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "tillr", Actor: "project:tillr/agent"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "tillr", Kind: "bug", Title: "restarted epoch", Actor: "project:other/agent"}); err != nil {
		t.Fatal(err)
	}

	for _, after := range []string{"145", "stale-epoch:145"} {
		var out, errOut bytes.Buffer
		rc := Run([]string{"watch", "--for", "tillr", "--once", "--json", "--after-seq", after, "--url", ts.URL, "--token", tokens[0]}, strings.NewReader(""), &out, &errOut)
		if rc != 0 {
			t.Fatalf("--after-seq %s rc=%d: %s", after, rc, errOut.String())
		}
		var ev struct {
			Type  string `json:"type"`
			Epoch string `json:"epoch"`
		}
		if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &ev); err != nil {
			t.Fatalf("%s: unmarshal %q: %v", after, out.String(), err)
		}
		if ev.Type != "attention.pending" || ev.Epoch != h.Epoch() {
			t.Fatalf("%s: got %+v want epoch %s", after, ev, h.Epoch())
		}
		if strings.Contains(after, ":") != strings.Contains(errOut.String(), "epoch mismatch") {
			t.Fatalf("%s: unexpected stderr %q", after, errOut.String())
		}
	}

	var out, errOut bytes.Buffer
	if rc := Run([]string{"watch", "--for", "tillr", "--once", "--after-seq", "bogus:x", "--url", ts.URL, "--token", tokens[0]}, strings.NewReader(""), &out, &errOut); rc == 0 {
		t.Fatal("expected invalid --after-seq to fail")
	}
}

func TestShowVariadic(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	tickets := map[string]model.TicketDetail{
		"TILLR-1": {
			Ticket: model.Ticket{
				ID:       "TILLR-1",
				Project:  "tillr",
				Kind:     "bug",
				Status:   "open",
				Priority: "high",
				Title:    "First bug",
				Reporter: "project:tillr/agent",
				Body:     "Body one",
			},
			DisplayID: "TILLR-1-first-bug",
			Comments: []model.Comment{
				{
					ID:        "c1",
					TicketID:  "TILLR-1",
					Author:    "project:tillr/agent",
					Body:      "Comment one",
					CreatedAt: now,
				},
			},
		},
		"TILLR-2": {
			Ticket: model.Ticket{
				ID:       "TILLR-2",
				Project:  "tillr",
				Kind:     "feature",
				Status:   "triaged",
				Priority: "normal",
				Title:    "Second feature",
				Reporter: "project:flapboard/agent",
				Body:     "Body two",
			},
			DisplayID: "TILLR-2-second-feature",
		},
	}

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/v1/tickets/") {
			http.NotFound(w, r)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/v1/tickets/")
		detail, ok := tickets[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"ticket not found"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(detail)
	}))
	defer ts.Close()

	runShow := func(args ...string) (int, string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		full := append([]string{"show"}, args...)
		full = append(full, "--url", ts.URL, "--token", "tok")
		rc := Run(full, strings.NewReader(""), &stdout, &stderr)
		return rc, stdout.String(), stderr.String()
	}

	t.Run("single ID human output preserves format without separator", func(t *testing.T) {
		rc, out, errOut := runShow("TILLR-1")
		if rc != 0 {
			t.Fatalf("rc=%d stderr=%s", rc, errOut)
		}
		if !strings.Contains(out, "TILLR-1-first-bug [OPEN | bug | high]") ||
			!strings.Contains(out, "Body one") ||
			!strings.Contains(out, "Comment one") {
			t.Fatalf("unexpected single human output:\n%s", out)
		}
		if strings.Contains(out, "========================================") {
			t.Fatalf("single human output should not contain multi-ticket separator:\n%s", out)
		}
	})

	t.Run("single ID json preserves single object shape", func(t *testing.T) {
		for _, args := range [][]string{{"TILLR-1", "--json"}, {"--json", "TILLR-1"}} {
			rc, out, errOut := runShow(args...)
			if rc != 0 {
				t.Fatalf("args=%v rc=%d stderr=%s", args, rc, errOut)
			}
			trimmed := strings.TrimSpace(out)
			if !strings.HasPrefix(trimmed, "{") {
				t.Fatalf("args=%v expected JSON object, got:\n%s", args, out)
			}
			var got model.TicketDetail
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("args=%v unmarshal single object: %v\n%s", args, err, out)
			}
			if got.ID != "TILLR-1" || len(got.Comments) != 1 {
				t.Fatalf("args=%v unexpected detail: %+v", args, got)
			}
		}
	})

	t.Run("multi ID human output renders all tickets with separator and trailing flags", func(t *testing.T) {
		rc, out, errOut := runShow("TILLR-1", "TILLR-2", "--comments=false")
		if rc != 0 {
			t.Fatalf("rc=%d stderr=%s", rc, errOut)
		}
		if !strings.Contains(out, "TILLR-1-first-bug [OPEN | bug | high]") ||
			!strings.Contains(out, "TILLR-2-second-feature [TRIAGED | feature | normal]") ||
			!strings.Contains(out, "\n========================================\n\n") {
			t.Fatalf("unexpected multi human output:\n%s", out)
		}
		if strings.Contains(out, "Comment one") {
			t.Fatalf("expected --comments=false to suppress comments in multi-ID mode:\n%s", out)
		}
	})

	t.Run("multi ID json emits JSON array with flags before or after IDs", func(t *testing.T) {
		for _, args := range [][]string{
			{"TILLR-1", "TILLR-2", "--json"},
			{"--json", "TILLR-1", "TILLR-2"},
			{"TILLR-1", "--json", "TILLR-2"},
		} {
			rc, out, errOut := runShow(args...)
			if rc != 0 {
				t.Fatalf("args=%v rc=%d stderr=%s", args, rc, errOut)
			}
			trimmed := strings.TrimSpace(out)
			if !strings.HasPrefix(trimmed, "[") {
				t.Fatalf("args=%v expected JSON array, got:\n%s", args, out)
			}
			var got []model.TicketDetail
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("args=%v unmarshal array: %v\n%s", args, err, out)
			}
			if len(got) != 2 || got[0].ID != "TILLR-1" || got[1].ID != "TILLR-2" {
				t.Fatalf("args=%v unexpected details: %+v", args, got)
			}
		}
	})

	t.Run("error cases", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if rc := Run([]string{"show"}, strings.NewReader(""), &stdout, &stderr); rc == 0 {
			t.Fatalf("expected non-zero exit for bare `show`")
		}
		if !strings.Contains(stderr.String(), "usage: flapboard show <id> [<id>...]") {
			t.Fatalf("unexpected bare show stderr: %q", stderr.String())
		}

		rc, out, errOut := runShow("--json")
		if rc == 0 || !strings.Contains(errOut, "ticket ID is required") {
			t.Fatalf("expected ticket ID required error, rc=%d out=%q err=%q", rc, out, errOut)
		}

		rc, out, errOut = runShow("TILLR-1", "TILLR-999", "--json")
		if rc == 0 {
			t.Fatalf("expected failure when one ticket is missing, out=%q", out)
		}
		if out != "" || !strings.Contains(errOut, "not found") {
			t.Fatalf("expected empty stdout and not found error, out=%q err=%q", out, errOut)
		}
	})
}

func TestAckVariadic(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "")
	t.Setenv("FLAPBOARD_TOKEN", "")
	t.Setenv("FLAPBOARD_ACTOR", "")

	var mu sync.Mutex
	var calls []string
	var actors []string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasPrefix(r.URL.Path, "/v1/tickets/") || !strings.HasSuffix(r.URL.Path, "/ack") {
			http.NotFound(w, r)
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/tickets/"), "/ack")
		if id == "MISSING-99" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"ticket not found"}`))
			return
		}
		mu.Lock()
		calls = append(calls, id)
		actors = append(actors, r.Header.Get("X-Actor"))
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":%q,"display_id":%q,"acked":true}`, id, id)
	}))
	defer ts.Close()

	resetCalls := func() {
		mu.Lock()
		calls = nil
		actors = nil
		mu.Unlock()
	}

	t.Run("single ID human output", func(t *testing.T) {
		resetCalls()
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"ack", "TILLR-1", "--as", "project:foo/agent", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("ack failed (%d): %s", rc, stderr.String())
		}
		if got := stdout.String(); got != "acknowledged TILLR-1\n" {
			t.Fatalf("unexpected stdout: %q", got)
		}
		if len(calls) != 1 || calls[0] != "TILLR-1" || actors[0] != "project:foo/agent" {
			t.Fatalf("unexpected calls=%v actors=%v", calls, actors)
		}
	})

	t.Run("single ID json preserves object shape", func(t *testing.T) {
		resetCalls()
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"ack", "--json", "TILLR-1", "--as", "project:foo/agent", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("ack --json failed (%d): %s", rc, stderr.String())
		}
		var obj map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &obj); err != nil {
			t.Fatalf("expected single JSON object, got err=%v body=%q", err, stdout.String())
		}
		if obj["display_id"] != "TILLR-1" {
			t.Fatalf("unexpected object: %#v", obj)
		}
	})

	t.Run("multiple IDs human output with trailing flags", func(t *testing.T) {
		resetCalls()
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"ack", "TILLR-1", "TILLR-2", "--as", "project:foo/agent", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("ack failed (%d): %s", rc, stderr.String())
		}
		if got := stdout.String(); got != "acknowledged TILLR-1\nacknowledged TILLR-2\n" {
			t.Fatalf("unexpected stdout: %q", got)
		}
		if len(calls) != 2 || calls[0] != "TILLR-1" || calls[1] != "TILLR-2" {
			t.Fatalf("unexpected calls=%v", calls)
		}
		if actors[0] != "project:foo/agent" || actors[1] != "project:foo/agent" {
			t.Fatalf("unexpected actors=%v", actors)
		}
	})

	t.Run("multiple IDs json with leading flags emits array", func(t *testing.T) {
		resetCalls()
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"ack", "--as", "project:foo/agent", "--json", "--url", ts.URL, "--token", "tok", "TILLR-1", "TILLR-2"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("ack --json failed (%d): %s", rc, stderr.String())
		}
		var arr []map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &arr); err != nil {
			t.Fatalf("expected JSON array, got err=%v body=%q", err, stdout.String())
		}
		if len(arr) != 2 || arr[0]["display_id"] != "TILLR-1" || arr[1]["display_id"] != "TILLR-2" {
			t.Fatalf("unexpected array: %#v", arr)
		}
	})

	t.Run("interleaved flags and double-dash", func(t *testing.T) {
		resetCalls()
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"ack", "TILLR-1", "--json", "--as", "project:foo/agent", "--url", ts.URL, "--token", "tok", "--", "TILLR-2"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("ack failed (%d): %s", rc, stderr.String())
		}
		var arr []map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &arr); err != nil {
			t.Fatalf("expected JSON array, got err=%v body=%q", err, stdout.String())
		}
		if len(arr) != 2 || arr[0]["display_id"] != "TILLR-1" || arr[1]["display_id"] != "TILLR-2" {
			t.Fatalf("unexpected array: %#v", arr)
		}
	})

	t.Run("missing ticket ID returns error", func(t *testing.T) {
		for _, args := range [][]string{
			{"ack"},
			{"ack", "--as", "project:foo/agent"},
		} {
			var stdout, stderr bytes.Buffer
			if rc := Run(args, strings.NewReader(""), &stdout, &stderr); rc == 0 {
				t.Fatalf("expected non-zero exit for %v, got 0", args)
			}
		}
	})

	t.Run("error on second ID in json mode emits no partial json", func(t *testing.T) {
		resetCalls()
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"ack", "TILLR-1", "MISSING-99", "--json", "--as", "project:foo/agent", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr)
		if rc == 0 {
			t.Fatalf("expected non-zero exit on 404, got 0")
		}
		if stdout.Len() != 0 {
			t.Fatalf("expected empty stdout on error, got %q", stdout.String())
		}
	})
}

func TestRejectExtraPositionalArgs(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "http://127.0.0.1:1")
	cases := []struct {
		name string
		args []string
	}{
		{
			name: "update leading id with extra arg",
			args: []string{"update", "TILLR-1", "TILLR-2", "--status", "triaged"},
		},
		{
			name: "update flag first with extra arg",
			args: []string{"update", "--status", "triaged", "TILLR-1", "TILLR-2"},
		},
		{
			name: "move leading id with extra arg",
			args: []string{"move", "TILLR-1", "TILLR-2", "--to", "other"},
		},
		{
			name: "move flag first with extra arg",
			args: []string{"move", "--to", "other", "TILLR-1", "extra"},
		},
		{
			name: "comment leading id with extra arg",
			args: []string{"comment", "TILLR-1", "TILLR-2", "--body", "hi"},
		},
		{
			name: "comment flag first with extra arg",
			args: []string{"comment", "--body", "hi", "TILLR-1", "extra"},
		},
		{
			name: "comment resolve with extra arg",
			args: []string{"comment", "resolve", "TILLR-1", "c1", "c2"},
		},
		{
			name: "comment resolve flag first with extra arg",
			args: []string{"comment", "resolve", "--as", "project:tillr/agent", "TILLR-1", "c1", "extra"},
		},
		{
			name: "comment reopen with extra arg",
			args: []string{"comment", "reopen", "TILLR-1", "c1", "c2"},
		},
		{
			name: "unwatch with extra arg",
			args: []string{"unwatch", "TILLR-1", "TILLR-2"},
		},
		{
			name: "mute alias with extra arg",
			args: []string{"mute", "TILLR-1", "TILLR-2"},
		},
		{
			name: "adopt with extra arg",
			args: []string{"adopt", "proj-a", "proj-b"},
		},
		{
			name: "projects update with extra arg",
			args: []string{"projects", "update", "proj-a", "proj-b", "--description", "desc"},
		},
		{
			name: "projects show leading slug with extra arg",
			args: []string{"projects", "show", "proj-a", "proj-b", "--json"},
		},
		{
			name: "projects show flag first with extra arg",
			args: []string{"projects", "show", "--json", "proj-a", "proj-b"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			rc := Run(tc.args, strings.NewReader(""), &stdout, &stderr)
			if rc == 0 {
				t.Fatalf("expected non-zero exit for %v, got rc=0 (stdout=%q stderr=%q)", tc.args, stdout.String(), stderr.String())
			}
			errOut := stderr.String()
			if !strings.Contains(errOut, "unexpected argument") || !strings.Contains(errOut, "usage: flapboard ") {
				t.Fatalf("expected unexpected-argument usage error for %v, got stderr=%q", tc.args, errOut)
			}
		})
	}
}

type ttyStubFileInfo struct {
	mode os.FileMode
}

func (fi ttyStubFileInfo) Name() string       { return "stdin" }
func (fi ttyStubFileInfo) Size() int64        { return 0 }
func (fi ttyStubFileInfo) Mode() os.FileMode  { return fi.mode }
func (fi ttyStubFileInfo) ModTime() time.Time { return time.Time{} }
func (fi ttyStubFileInfo) IsDir() bool        { return false }
func (fi ttyStubFileInfo) Sys() any           { return nil }

type ttyStubReader struct {
	r          io.Reader
	mode       os.FileMode
	readCalled bool
}

func (s *ttyStubReader) Read(p []byte) (int, error) {
	s.readCalled = true
	if s.r == nil {
		return 0, io.EOF
	}
	return s.r.Read(p)
}

func (s *ttyStubReader) Stat() (os.FileInfo, error) {
	return ttyStubFileInfo{mode: s.mode}, nil
}

func TestCLIFileStdinAutoRead(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "")
	t.Setenv("FLAPBOARD_TOKEN", "")
	t.Setenv("FLAPBOARD_ACTOR", "")

	var lastPayload map[string]any
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/tickets" {
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			lastPayload = payload
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"display_id": "TILLR-1-test-ticket",
				"slug":       "test-ticket",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	runFile := func(stdin io.Reader, extraArgs ...string) (string, string, int) {
		lastPayload = nil
		args := append([]string{
			"file",
			"--project", "tillr",
			"--title", "Test ticket",
			"--force",
			"--as", "project:tillr/agent",
			"--url", ts.URL,
			"--token", "tok",
		}, extraArgs...)
		var stdout, stderr bytes.Buffer
		rc := Run(args, stdin, &stdout, &stderr)
		return strings.TrimSpace(stdout.String()), stderr.String(), rc
	}

	t.Run("piped reader without body flags reads stdin", func(t *testing.T) {
		want := "line 1\nline 2\\nliteral\n"
		out, errOut, rc := runFile(strings.NewReader(want))
		if rc != 0 {
			t.Fatalf("file failed (%d): %s", rc, errOut)
		}
		if out != "TILLR-1-test-ticket" {
			t.Fatalf("unexpected stdout: %q", out)
		}
		if got, _ := lastPayload["body"].(string); got != want {
			t.Fatalf("body = %q, want %q", got, want)
		}
	})

	t.Run("real os.Pipe without body flags reads stdin", func(t *testing.T) {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatalf("os.Pipe: %v", err)
		}
		want := "heredoc line 1\nheredoc line 2\n"
		go func() {
			_, _ = io.WriteString(pw, want)
			_ = pw.Close()
		}()
		defer func() { _ = pr.Close() }()

		_, errOut, rc := runFile(pr)
		if rc != 0 {
			t.Fatalf("file failed (%d): %s", rc, errOut)
		}
		if got, _ := lastPayload["body"].(string); got != want {
			t.Fatalf("body = %q, want %q", got, want)
		}
	})

	t.Run("empty piped stdin sends empty body", func(t *testing.T) {
		_, errOut, rc := runFile(strings.NewReader(""))
		if rc != 0 {
			t.Fatalf("file failed (%d): %s", rc, errOut)
		}
		if got, _ := lastPayload["body"].(string); got != "" {
			t.Fatalf("body = %q, want empty", got)
		}
	})

	t.Run("piped stdin respects MaxBodyBytes+1 cap", func(t *testing.T) {
		oversized := bytes.Repeat([]byte("a"), model.MaxBodyBytes+1024)
		_, errOut, rc := runFile(bytes.NewReader(oversized))
		if rc != 0 {
			t.Fatalf("file failed (%d): %s", rc, errOut)
		}
		got, _ := lastPayload["body"].(string)
		if len(got) != model.MaxBodyBytes+1 {
			t.Fatalf("len(body) = %d, want %d", len(got), model.MaxBodyBytes+1)
		}
	})

	t.Run("TTY stdin without body flags does not read or block", func(t *testing.T) {
		tty := &ttyStubReader{
			r:    strings.NewReader("should never be read"),
			mode: os.ModeCharDevice | 0o600,
		}
		_, errOut, rc := runFile(tty)
		if rc != 0 {
			t.Fatalf("file failed (%d): %s", rc, errOut)
		}
		if tty.readCalled {
			t.Fatalf("expected TTY stdin not to be read when --body and --body-file are omitted")
		}
		if got, _ := lastPayload["body"].(string); got != "" {
			t.Fatalf("body = %q, want empty", got)
		}
	})

	t.Run("explicit --body overrides piped stdin", func(t *testing.T) {
		_, errOut, rc := runFile(strings.NewReader("from stdin"), "--body", "from flag\\nline2")
		if rc != 0 {
			t.Fatalf("file failed (%d): %s", rc, errOut)
		}
		if got, _ := lastPayload["body"].(string); got != "from flag\nline2" {
			t.Fatalf("body = %q, want %q", got, "from flag\nline2")
		}
	})

	t.Run("explicit empty --body overrides piped stdin", func(t *testing.T) {
		_, errOut, rc := runFile(strings.NewReader("from stdin"), "--body", "")
		if rc != 0 {
			t.Fatalf("file failed (%d): %s", rc, errOut)
		}
		if got, _ := lastPayload["body"].(string); got != "" {
			t.Fatalf("body = %q, want empty", got)
		}
	})

	t.Run("explicit --body-file - reads stdin even on TTY", func(t *testing.T) {
		tty := &ttyStubReader{
			r:    strings.NewReader("explicit stdin\n"),
			mode: os.ModeCharDevice | 0o600,
		}
		_, errOut, rc := runFile(tty, "--body-file", "-")
		if rc != 0 {
			t.Fatalf("file failed (%d): %s", rc, errOut)
		}
		if !tty.readCalled {
			t.Fatalf("expected --body-file - to read stdin")
		}
		if got, _ := lastPayload["body"].(string); got != "explicit stdin\n" {
			t.Fatalf("body = %q, want %q", got, "explicit stdin\n")
		}
	})

	t.Run("explicit --body-file - preserves precedence over --body", func(t *testing.T) {
		_, errOut, rc := runFile(strings.NewReader("from dash"), "--body", "ignored", "--body-file", "-")
		if rc != 0 {
			t.Fatalf("file failed (%d): %s", rc, errOut)
		}
		if got, _ := lastPayload["body"].(string); got != "from dash" {
			t.Fatalf("body = %q, want %q", got, "from dash")
		}
	})
}

func TestPathsCommand(t *testing.T) {
	t.Run("explicit config human and json", func(t *testing.T) {
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		storeDir := filepath.Join(dir, "custom-store")
		dbPath := filepath.Join(dir, "state", "flapboard.db")
		if _, _, _, err := config.Init(cfgPath, storeDir, dbPath, "127.0.0.1:0"); err != nil {
			t.Fatalf("config.Init: %v", err)
		}

		var stdout, stderr bytes.Buffer
		rc := Run([]string{"paths", "--config", cfgPath}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("paths rc=%d stderr=%q", rc, stderr.String())
		}
		out := stdout.String()
		for _, want := range []string{cfgPath, storeDir, dbPath, dbPath + "-wal"} {
			if !strings.Contains(out, want) {
				t.Errorf("human output missing %q:\n%s", want, out)
			}
		}

		stdout.Reset()
		stderr.Reset()
		rc = Run([]string{"paths", "--config", cfgPath, "--json"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("paths --json rc=%d stderr=%q", rc, stderr.String())
		}
		var got struct {
			ConfigPath string `json:"config_path"`
			StoreDir   string `json:"store_dir"`
			DBPath     string `json:"db_path"`
			WALPath    string `json:"wal_path"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, stdout.String())
		}
		if got.ConfigPath != cfgPath || got.StoreDir != storeDir || got.DBPath != dbPath || got.WALPath != dbPath+"-wal" {
			t.Fatalf("got %+v, want config=%q store=%q db=%q wal=%q", got, cfgPath, storeDir, dbPath, dbPath+"-wal")
		}
	})

	t.Run("missing config falls back to XDG defaults", func(t *testing.T) {
		base := t.TempDir()
		cfgHome := filepath.Join(base, "cfg")
		dataHome := filepath.Join(base, "data")
		stateHome := filepath.Join(base, "state")
		t.Setenv("XDG_CONFIG_HOME", cfgHome)
		t.Setenv("XDG_DATA_HOME", dataHome)
		t.Setenv("XDG_STATE_HOME", stateHome)

		var stdout, stderr bytes.Buffer
		rc := Run([]string{"paths", "--json"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("paths --json rc=%d stderr=%q", rc, stderr.String())
		}
		var got map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, stdout.String())
		}
		wantCfg := filepath.Join(cfgHome, "flapboard", "config.yaml")
		wantStore := filepath.Join(dataHome, "flapboard", "store")
		wantDB := filepath.Join(stateHome, "flapboard", "flapboard.db")
		wantWAL := wantDB + "-wal"
		if got["config_path"] != wantCfg || got["store_dir"] != wantStore || got["db_path"] != wantDB || got["wal_path"] != wantWAL {
			t.Fatalf("got %+v, want config=%q store=%q db=%q wal=%q", got, wantCfg, wantStore, wantDB, wantWAL)
		}
	})

	t.Run("config omitting store_dir falls back to XDG store_dir", func(t *testing.T) {
		base := t.TempDir()
		cfgHome := filepath.Join(base, "cfg")
		dataHome := filepath.Join(base, "data")
		stateHome := filepath.Join(base, "state")
		t.Setenv("XDG_CONFIG_HOME", cfgHome)
		t.Setenv("XDG_DATA_HOME", dataHome)
		t.Setenv("XDG_STATE_HOME", stateHome)

		cfgPath := filepath.Join(cfgHome, "flapboard", "config.yaml")
		if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:0\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		rc := Run([]string{"paths", "--json"}, strings.NewReader(""), &stdout, &stderr)
		if rc != 0 {
			t.Fatalf("paths --json rc=%d stderr=%q", rc, stderr.String())
		}
		var got map[string]string
		if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, stdout.String())
		}
		wantStore := filepath.Join(dataHome, "flapboard", "store")
		wantDB := filepath.Join(stateHome, "flapboard", "flapboard.db")
		if got["config_path"] != cfgPath || got["store_dir"] != wantStore || got["db_path"] != wantDB || got["wal_path"] != wantDB+"-wal" {
			t.Fatalf("got %+v, want config=%q store=%q db=%q wal=%q", got, cfgPath, wantStore, wantDB, wantDB+"-wal")
		}
	})

	t.Run("invalid config returns error", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "bad.yaml")
		if err := os.WriteFile(cfgPath, []byte(":::not yaml"), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"paths", "--config", cfgPath}, strings.NewReader(""), &stdout, &stderr)
		if rc == 0 {
			t.Fatalf("expected non-zero exit code for invalid config")
		}
	})

	t.Run("positional args return error", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		rc := Run([]string{"paths", "extra"}, strings.NewReader(""), &stdout, &stderr)
		if rc == 0 {
			t.Fatalf("expected non-zero exit code for positional arg")
		}
	})
}

func TestCLISidingFilterAlias(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")

	var outBuf, errBuf bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath}, strings.NewReader(""), &outBuf, &errBuf); rc != 0 {
		t.Fatalf("init failed: %s", errBuf.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("resolve tokens: %v", err)
	}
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
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runCLI := func(args ...string) string {
		t.Helper()
		full := append(args, "--url", ts.URL, "--token", tokens[0])
		var o, e bytes.Buffer
		if rc := Run(full, strings.NewReader(""), &o, &e); rc != 0 {
			t.Fatalf("cli %v failed (%d): %s", args, rc, e.String())
		}
		return strings.TrimSpace(o.String())
	}

	// Seed a managed project and two sidings, each with a "Slirp" ticket.
	runCLI("adopt", "app", "--as", "human:matt")
	runCLI("file", "--project", "app", "--kind", "bug", "--title", "Slirp in managed app", "--as", "project:app/agent")
	runCLI("file", "--siding", "podman", "--kind", "bug", "--title", "Slirp reconnect drop", "--as", "project:yolo-jail/agent")
	runCLI("file", "--siding", "yeet", "--kind", "bug", "--title", "Slirp timeout in yeet", "--as", "project:app/agent")

	t.Run("list --siding matches list --project", func(t *testing.T) {
		gotSiding := runCLI("list", "--siding", "podman")
		gotProject := runCLI("list", "--project", "podman")
		if gotSiding != gotProject {
			t.Fatalf("list --siding podman = %q, want %q", gotSiding, gotProject)
		}
		if !strings.Contains(gotSiding, "PODMAN-1") || strings.Contains(gotSiding, "YEET-1") || strings.Contains(gotSiding, "APP-1") {
			t.Fatalf("list --siding podman = %q, want only PODMAN-1", gotSiding)
		}
	})

	t.Run("list --siding is repeatable", func(t *testing.T) {
		got := runCLI("list", "--siding", "podman", "--siding", "yeet")
		if !strings.Contains(got, "PODMAN-1") || !strings.Contains(got, "YEET-1") || strings.Contains(got, "APP-1") {
			t.Fatalf("list --siding podman --siding yeet = %q, want PODMAN-1 and YEET-1 only", got)
		}
	})

	t.Run("search --siding matches search --project in both arg orders", func(t *testing.T) {
		want := runCLI("search", "Slirp", "--project", "podman")
		gotQueryFirst := runCLI("search", "Slirp", "--siding", "podman")
		if gotQueryFirst != want {
			t.Fatalf("search query-first = %q, want %q", gotQueryFirst, want)
		}

		t.Setenv("FLAPBOARD_URL", ts.URL)
		t.Setenv("FLAPBOARD_TOKEN", tokens[0])
		var o, e bytes.Buffer
		if rc := Run([]string{"search", "--siding", "podman", "Slirp"}, strings.NewReader(""), &o, &e); rc != 0 {
			t.Fatalf("search flag-first failed (%d): %s", rc, e.String())
		}
		gotFlagFirst := strings.TrimSpace(o.String())
		if gotFlagFirst != want {
			t.Fatalf("search flag-first = %q, want %q", gotFlagFirst, want)
		}
		if !strings.Contains(gotQueryFirst, "PODMAN-1") || strings.Contains(gotQueryFirst, "YEET-1") || strings.Contains(gotQueryFirst, "APP-1") {
			t.Fatalf("search --siding podman = %q, want only PODMAN-1", gotQueryFirst)
		}

		gotRepeat := runCLI("search", "Slirp", "--siding", "podman", "--siding", "yeet")
		if !strings.Contains(gotRepeat, "PODMAN-1") || !strings.Contains(gotRepeat, "YEET-1") || strings.Contains(gotRepeat, "APP-1") {
			t.Fatalf("search repeatable --siding = %q, want PODMAN-1 and YEET-1 only", gotRepeat)
		}
	})

	t.Run("mutual exclusion rejects --project with --siding", func(t *testing.T) {
		cases := [][]string{
			{"list", "--project", "app", "--siding", "podman", "--url", "http://127.0.0.1:1", "--token", "tok"},
			{"search", "Slirp", "--project", "app", "--siding", "podman", "--url", "http://127.0.0.1:1", "--token", "tok"},
		}
		for _, args := range cases {
			var o, e bytes.Buffer
			rc := Run(args, strings.NewReader(""), &o, &e)
			if rc == 0 {
				t.Fatalf("%v: expected non-zero exit code", args)
			}
			if !strings.Contains(e.String(), "cannot pass both --project and --siding") {
				t.Fatalf("%v: stderr = %q, want 'cannot pass both --project and --siding'", args, e.String())
			}
		}
	})

	t.Run("help documents --siding", func(t *testing.T) {
		for _, sub := range []string{"list", "search"} {
			var o, e bytes.Buffer
			_ = Run([]string{sub, "--help"}, strings.NewReader(""), &o, &e)
			if !strings.Contains(e.String(), "-siding") {
				t.Fatalf("%s --help stderr = %q, want -siding documented", sub, e.String())
			}
		}
	})
}

func TestClientAuthResolution(t *testing.T) {
	resetEnv := func(t *testing.T) string {
		t.Helper()
		xdg := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", xdg)
		t.Setenv("FLAPBOARD_AUTH", "")
		t.Setenv("FLAPBOARD_TOKEN", "")
		t.Setenv("FLAPBOARD_TOKEN_FILE", "")
		t.Setenv("FLAPBOARD_URL", "")
		return filepath.Join(xdg, "flapboard")
	}

	writeFile := func(t *testing.T, path, content string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}

	runProjects := func(t *testing.T, baseURL string) (int, string, string) {
		t.Helper()
		var out, errBuf bytes.Buffer
		rc := Run([]string{"projects", "--url", baseURL}, strings.NewReader(""), &out, &errBuf)
		return rc, out.String(), errBuf.String()
	}

	t.Run("implicit host token file", func(t *testing.T) {
		cfgDir := resetEnv(t)
		const secret = "host-token-secret"
		ts := doctorTestHub(t, secret)
		writeFile(t, filepath.Join(cfgDir, "token"), secret+"\n", 0o600)

		rc, out, errOut := runProjects(t, ts.URL)
		if rc != 0 || errOut != "" {
			t.Fatalf("projects rc=%d out=%q err=%q", rc, out, errOut)
		}

		d, rc, errOut := runDoctorJSON(t, "--client", "--url", ts.URL)
		if rc != 0 || !d.OK || errOut != "" {
			t.Fatalf("doctor rc=%d doc=%+v err=%q", rc, d, errOut)
		}
		if got := checkByName(t, d, "token").Detail; got != "from token file" {
			t.Fatalf("token detail = %q, want %q", got, "from token file")
		}
		if got := checkByName(t, d, "auth").Detail; got != "ok (2 projects)" {
			t.Fatalf("auth detail = %q, want %q", got, "ok (2 projects)")
		}
	})

	t.Run("implicit host config.yaml tokens", func(t *testing.T) {
		cfgDir := resetEnv(t)
		const secret = "yaml-token-secret"
		ts := doctorTestHub(t, secret)
		writeFile(t, filepath.Join(cfgDir, "config.yaml"), "tokens:\n  - name: default\n    value: "+secret+"\n", 0o600)

		rc, out, errOut := runProjects(t, ts.URL)
		if rc != 0 || errOut != "" {
			t.Fatalf("projects rc=%d out=%q err=%q", rc, out, errOut)
		}

		d, rc, errOut := runDoctorJSON(t, "--client", "--url", ts.URL)
		if rc != 0 || !d.OK || errOut != "" {
			t.Fatalf("doctor rc=%d doc=%+v err=%q", rc, d, errOut)
		}
		if got := checkByName(t, d, "token").Detail; got != "from config.yaml" {
			t.Fatalf("token detail = %q, want %q", got, "from config.yaml")
		}
		if got := checkByName(t, d, "auth").Detail; got != "ok (2 projects)" {
			t.Fatalf("auth detail = %q, want %q", got, "ok (2 projects)")
		}
	})

	t.Run("missing FLAPBOARD_TOKEN_FILE falls back to default token file", func(t *testing.T) {
		cfgDir := resetEnv(t)
		const secret = "fallback-file-secret"
		ts := doctorTestHub(t, secret)
		missingPath := filepath.Join(t.TempDir(), "nonexistent-token")
		t.Setenv("FLAPBOARD_TOKEN_FILE", missingPath)
		defaultTokPath := filepath.Join(cfgDir, "token")
		writeFile(t, defaultTokPath, secret+"\n", 0o600)

		rc, out, errOut := runProjects(t, ts.URL)
		if rc != 0 {
			t.Fatalf("projects rc=%d out=%q err=%q", rc, out, errOut)
		}
		if !strings.Contains(errOut, missingPath) || !strings.Contains(errOut, defaultTokPath) {
			t.Fatalf("expected warning mentioning %q and %q, got %q", missingPath, defaultTokPath, errOut)
		}
		if strings.Contains(errOut, secret) || strings.Contains(out, secret) {
			t.Fatalf("token secret leaked in output: out=%q err=%q", out, errOut)
		}

		d, rc, errOut := runDoctorJSON(t, "--client", "--url", ts.URL)
		if rc != 0 || !d.OK {
			t.Fatalf("doctor rc=%d doc=%+v err=%q", rc, d, errOut)
		}
		if !strings.Contains(errOut, missingPath) || !strings.Contains(errOut, defaultTokPath) {
			t.Fatalf("expected doctor warning mentioning %q and %q, got %q", missingPath, defaultTokPath, errOut)
		}
		if strings.Contains(errOut, secret) {
			t.Fatalf("token secret leaked in doctor stderr: %q", errOut)
		}
		if got := checkByName(t, d, "token").Detail; got != "from token file (fallback)" {
			t.Fatalf("token detail = %q, want %q", got, "from token file (fallback)")
		}
	})

	t.Run("empty FLAPBOARD_TOKEN_FILE falls back to config.yaml tokens", func(t *testing.T) {
		cfgDir := resetEnv(t)
		const secret = "fallback-yaml-secret"
		ts := doctorTestHub(t, secret)
		emptyPath := filepath.Join(t.TempDir(), "empty-token")
		writeFile(t, emptyPath, "   \n", 0o600)
		t.Setenv("FLAPBOARD_TOKEN_FILE", emptyPath)
		writeFile(t, filepath.Join(cfgDir, "config.yaml"), "tokens:\n  - name: default\n    value: "+secret+"\n", 0o600)

		rc, out, errOut := runProjects(t, ts.URL)
		if rc != 0 {
			t.Fatalf("projects rc=%d out=%q err=%q", rc, out, errOut)
		}
		if !strings.Contains(errOut, emptyPath) || !strings.Contains(errOut, "config.yaml") {
			t.Fatalf("expected warning mentioning %q and config.yaml, got %q", emptyPath, errOut)
		}
		if strings.Contains(errOut, secret) || strings.Contains(out, secret) {
			t.Fatalf("token secret leaked in output: out=%q err=%q", out, errOut)
		}

		d, rc, errOut := runDoctorJSON(t, "--client", "--url", ts.URL)
		if rc != 0 || !d.OK {
			t.Fatalf("doctor rc=%d doc=%+v err=%q", rc, d, errOut)
		}
		if got := checkByName(t, d, "token").Detail; got != "from config.yaml (fallback)" {
			t.Fatalf("token detail = %q, want %q", got, "from config.yaml (fallback)")
		}
	})

	t.Run("missing FLAPBOARD_TOKEN_FILE with no fallback returns actionable error", func(t *testing.T) {
		resetEnv(t)
		ts := doctorTestHub(t, "unused")
		missingPath := filepath.Join(t.TempDir(), "missing-token")
		t.Setenv("FLAPBOARD_TOKEN_FILE", missingPath)

		rc, _, errOut := runProjects(t, ts.URL)
		if rc == 0 {
			t.Fatalf("expected projects to fail")
		}
		for _, want := range []string{"FLAPBOARD_TOKEN_FILE", "~/.config/flapboard/token", "FLAPBOARD_AUTH=proxy"} {
			if !strings.Contains(errOut, want) {
				t.Fatalf("projects stderr = %q, want %q", errOut, want)
			}
		}

		d, rc, _ := runDoctorJSON(t, "--client", "--url", ts.URL)
		if rc == 0 || d.OK {
			t.Fatalf("expected doctor to fail, rc=%d doc=%+v", rc, d)
		}
		tokCheck := checkByName(t, d, "token")
		if tokCheck.OK {
			t.Fatalf("expected token check to fail: %+v", tokCheck)
		}
		for _, want := range []string{"FLAPBOARD_TOKEN_FILE", "~/.config/flapboard/token", "FLAPBOARD_AUTH=proxy"} {
			if !strings.Contains(tokCheck.Detail, want) {
				t.Fatalf("doctor token detail = %q, want %q", tokCheck.Detail, want)
			}
		}
	})

	t.Run("non-ErrNotExist error on FLAPBOARD_TOKEN_FILE fails fast without fallback", func(t *testing.T) {
		cfgDir := resetEnv(t)
		ts := doctorTestHub(t, "fallback-secret")
		writeFile(t, filepath.Join(cfgDir, "token"), "fallback-secret\n", 0o600)
		dirAsTokenFile := t.TempDir()
		t.Setenv("FLAPBOARD_TOKEN_FILE", dirAsTokenFile)

		rc, _, errOut := runProjects(t, ts.URL)
		if rc == 0 {
			t.Fatalf("expected projects to fail when FLAPBOARD_TOKEN_FILE is a directory")
		}
		if !strings.Contains(errOut, dirAsTokenFile) {
			t.Fatalf("expected error mentioning %q, got %q", dirAsTokenFile, errOut)
		}

		d, rc, _ := runDoctorJSON(t, "--client", "--url", ts.URL)
		if rc == 0 || d.OK {
			t.Fatalf("expected doctor to fail, rc=%d doc=%+v", rc, d)
		}
		if tok := checkByName(t, d, "token"); tok.OK || !strings.Contains(tok.Detail, dirAsTokenFile) {
			t.Fatalf("unexpected token check: %+v", tok)
		}
	})

	t.Run("FLAPBOARD_AUTH=proxy skips token files and omits Authorization header", func(t *testing.T) {
		proxyHub := func(t *testing.T, status int) *httptest.Server {
			t.Helper()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/health":
					_, _ = w.Write([]byte(`{"status":"ok","epoch":"proxy123","head_seq":0}`))
				case "/v1/projects":
					if got := r.Header.Get("Authorization"); got != "" {
						t.Errorf("expected empty Authorization header, got %q", got)
					}
					w.WriteHeader(status)
					if status == http.StatusOK {
						_, _ = w.Write([]byte(`{"projects":[{"slug":"a"},{"slug":"b"}]}`))
					} else {
						_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
					}
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)
			return srv
		}

		resetEnv(t)
		t.Setenv("FLAPBOARD_AUTH", " PROXY ")
		t.Setenv("FLAPBOARD_TOKEN_FILE", filepath.Join(t.TempDir(), "missing-token"))

		okSrv := proxyHub(t, http.StatusOK)
		rc, out, errOut := runProjects(t, okSrv.URL)
		if rc != 0 || errOut != "" {
			t.Fatalf("projects rc=%d out=%q err=%q", rc, out, errOut)
		}

		d, rc, errOut := runDoctorJSON(t, "--client", "--url", okSrv.URL)
		if rc != 0 || !d.OK || errOut != "" {
			t.Fatalf("doctor rc=%d doc=%+v err=%q", rc, d, errOut)
		}
		if got := checkByName(t, d, "token").Detail; got != "proxy mode (FLAPBOARD_AUTH=proxy)" {
			t.Fatalf("token detail = %q, want %q", got, "proxy mode (FLAPBOARD_AUTH=proxy)")
		}
		if got := checkByName(t, d, "auth").Detail; got != "ok (2 projects, proxy auth)" {
			t.Fatalf("auth detail = %q, want %q", got, "ok (2 projects, proxy auth)")
		}

		failSrv := proxyHub(t, http.StatusUnauthorized)
		d, rc, _ = runDoctorJSON(t, "--client", "--url", failSrv.URL)
		if rc == 0 || d.OK || checkByName(t, d, "auth").OK {
			t.Fatalf("expected doctor auth to fail on 401 in proxy mode, rc=%d doc=%+v", rc, d)
		}
	})

	t.Run("invalid FLAPBOARD_AUTH fails fast", func(t *testing.T) {
		resetEnv(t)
		t.Setenv("FLAPBOARD_AUTH", "bogus")
		ts := doctorTestHub(t, "unused")

		rc, _, errOut := runProjects(t, ts.URL)
		if rc == 0 {
			t.Fatalf("expected projects to fail on invalid FLAPBOARD_AUTH")
		}
		for _, want := range []string{"bogus", "token", "proxy"} {
			if !strings.Contains(errOut, want) {
				t.Fatalf("projects stderr = %q, want %q", errOut, want)
			}
		}

		d, rc, _ := runDoctorJSON(t, "--client", "--url", ts.URL)
		if rc == 0 || d.OK {
			t.Fatalf("expected doctor to fail on invalid FLAPBOARD_AUTH, rc=%d doc=%+v", rc, d)
		}
		tok := checkByName(t, d, "token")
		if tok.OK {
			t.Fatalf("expected token check to fail: %+v", tok)
		}
		for _, want := range []string{"bogus", "token", "proxy"} {
			if !strings.Contains(tok.Detail, want) {
				t.Fatalf("doctor token detail = %q, want %q", tok.Detail, want)
			}
		}
	})
}

func TestCLIFileCrossProjectScopedToken(t *testing.T) {
	const (
		adminTok       = "fb_cli_admin"
		alphaCrossTok  = "fb_cli_alpha_cross"
		alphaStrictTok = "fb_cli_alpha_strict"
	)
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens: []config.TokenEntry{
			{Name: "admin", Value: adminTok},
			{Name: "alpha-cross", Value: alphaCrossTok, Project: "alpha", AllowCrossProjectFile: true},
			{Name: "alpha-strict", Value: alphaStrictTok, Project: "alpha"},
		},
	}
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
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	runWithToken := func(tok string, args ...string) (int, string, string) {
		t.Helper()
		full := append(args, "--url", ts.URL, "--token", tok)
		var o, e bytes.Buffer
		rc := Run(full, strings.NewReader(""), &o, &e)
		return rc, strings.TrimSpace(o.String()), strings.TrimSpace(e.String())
	}

	for _, slug := range []string{"alpha", "beta"} {
		if rc, out, errOut := runWithToken(adminTok, "adopt", slug, "--as", "human:admin"); rc != 0 {
			t.Fatalf("adopt %s failed (%d): out=%s err=%s", slug, rc, out, errOut)
		}
	}
	// Seed a beta ticket with matching keywords so preflightFileCheck runs against a hub
	// where the scoped token cannot search foreign projects.
	if rc, out, errOut := runWithToken(adminTok, "file", "--project", "beta", "--kind", "bug", "--title", "existing beta issue", "--as", "human:admin"); rc != 0 {
		t.Fatalf("seed beta ticket failed (%d): out=%s err=%s", rc, out, errOut)
	}

	// Cross-project file into adopted project succeeds without --force despite pre-file search 403.
	rc, out, errOut := runWithToken(alphaCrossTok, "file", "--project", "beta", "--kind", "bug", "--title", "existing beta issue", "--as", "project:alpha/agent")
	if rc != 0 {
		t.Fatalf("cross-project file to beta failed (%d): out=%s err=%s", rc, out, errOut)
	}
	if !strings.HasPrefix(out, "BETA-2-") {
		t.Fatalf("cross-project file output = %q, want BETA-2-*", out)
	}

	// Cross-project file into inbox and siding also succeeds.
	rc, out, errOut = runWithToken(alphaCrossTok, "file", "--project", "inbox", "--kind", "idea", "--title", "cross inbox idea", "--as", "project:alpha/agent")
	if rc != 0 || !strings.HasPrefix(out, "INBOX-1-") {
		t.Fatalf("cross-project file to inbox rc=%d out=%q err=%q, want INBOX-1-*", rc, out, errOut)
	}
	rc, out, errOut = runWithToken(alphaCrossTok, "file", "--siding", "git", "--kind", "bug", "--title", "git siding friction", "--as", "project:alpha/agent")
	if rc != 0 || !strings.HasPrefix(out, "GIT-1-") {
		t.Fatalf("cross-project file to siding rc=%d out=%q err=%q, want GIT-1-*", rc, out, errOut)
	}

	// Foreign X-Actor is still rejected.
	if rc, _, errOut = runWithToken(alphaCrossTok, "file", "--project", "beta", "--kind", "bug", "--title", "spoofed actor", "--as", "project:beta/agent"); rc == 0 || !strings.Contains(errOut, "outside token bound") {
		t.Fatalf("expected foreign X-Actor rejection, rc=%d err=%q", rc, errOut)
	}

	// Token without allow_cross_project_file still rejects cross-project file.
	if rc, _, errOut = runWithToken(alphaStrictTok, "file", "--project", "beta", "--kind", "bug", "--title", "strict rejected", "--as", "project:alpha/agent"); rc == 0 || !strings.Contains(errOut, "outside token bound") {
		t.Fatalf("expected strict token rejection, rc=%d err=%q", rc, errOut)
	}

	// Read isolation remains enforced for foreign tickets.
	if rc, _, _ = runWithToken(alphaCrossTok, "show", "BETA-2"); rc == 0 {
		t.Fatalf("expected show BETA-2 to fail for alpha-bound token")
	}
}

func TestCLIAuthBrowser(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")

	var outBuf, errBuf bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath, "--bind", "127.0.0.1:0"}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("init failed (%d): %s", rc, errBuf.String())
	}

	// Missing human.token fails cleanly before serve creates it.
	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"auth", "browser", "--config", cfgPath, "--url", "http://127.0.0.1:1", "--no-open"}, &bytes.Buffer{}, &outBuf, &errBuf); rc == 0 {
		t.Fatalf("expected auth browser without human.token to fail")
	}

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	defer func() { _ = idx.Close() }()
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	srv, err := server.New(h, server.Options{ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Human output prints single-use login URL.
	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"auth", "browser", "--config", cfgPath, "--url", ts.URL, "--no-open"}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("auth browser failed (%d): %s", rc, errBuf.String())
	}
	if !strings.Contains(outBuf.String(), ts.URL+"/auth/human?code=") {
		t.Fatalf("auth browser output = %q, want %s/auth/human?code=...", outBuf.String(), ts.URL)
	}

	// JSON output returns url and expires_at.
	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"auth", "browser", "--config", cfgPath, "--url", ts.URL, "--no-open", "--json"}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("auth browser --json failed (%d): %s", rc, errBuf.String())
	}
	var payload map[string]string
	if err := json.Unmarshal(outBuf.Bytes(), &payload); err != nil {
		t.Fatalf("decode auth browser --json: %v (%s)", err, outBuf.String())
	}
	if !strings.HasPrefix(payload["url"], ts.URL+"/auth/human?code=") || payload["expires_at"] == "" {
		t.Fatalf("unexpected json payload: %v", payload)
	}
}

func TestCLIProvenanceBadgesAndQuarantineExclusion(t *testing.T) {
	t.Setenv("FLAPBOARD_ACTOR", "")
	t.Setenv("FLAPBOARD_FOR", "")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")

	var outBuf, errBuf bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", storeDir, "--db", dbPath, "--bind", "127.0.0.1:0"}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("init failed (%d): %s", rc, errBuf.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("ResolveTokens: %v (%v)", err, tokens)
	}
	adminTok := tokens[0]
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "proj-a", DisplayName: "Proj A"}); err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(h, server.Options{ConfigPath: cfgPath})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	quarantined, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project:        "proj-a",
		Actor:          "github-sync",
		Ref:            model.ExternalRef{Adapter: "github", Key: "o/r#10", Kind: "issue"},
		Kind:           "bug",
		Title:          "Quarantined bug",
		Body:           "untrusted",
		Provenance:     "github:o/r",
		Trust:          model.TrustUntrusted,
		Sensitivity:    model.SensitivityPublic,
		SourceRef:      "o/r#10",
		LifecycleState: model.LifecycleQuarantined,
	})
	if err != nil {
		t.Fatal(err)
	}
	admitted, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project:        "proj-a",
		Actor:          "github-sync",
		Ref:            model.ExternalRef{Adapter: "github", Key: "o/r#11", Kind: "bug"},
		Kind:           "bug",
		Title:          "Admitted bug",
		Body:           "triaging",
		Provenance:     "github:o/r",
		Trust:          model.TrustUntrusted,
		Sensitivity:    model.SensitivityPublic,
		SourceRef:      "o/r#11",
		LifecycleState: "triaging",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. show surfaces provenance/trust/sensitivity/quarantine badges in text and JSON.
	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"show", quarantined.ID, "--url", ts.URL, "--token", adminTok}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("show failed (%d): %s", rc, errBuf.String())
	}
	for _, want := range []string{"QUARANTINED", "trust:untrusted", "sensitivity:public", "provenance:github:o/r", "source:o/r#10"} {
		if !strings.Contains(outBuf.String(), want) {
			t.Fatalf("show output missing %q:\n%s", want, outBuf.String())
		}
	}

	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"show", quarantined.ID, "--json", "--url", ts.URL, "--token", adminTok}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("show --json failed (%d): %s", rc, errBuf.String())
	}
	var detail model.TicketDetail
	if err := json.Unmarshal(outBuf.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Provenance != "github:o/r" || detail.Trust != model.TrustUntrusted || detail.Sensitivity != model.SensitivityPublic || detail.SourceRef != "o/r#10" || detail.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("show --json provenance mismatch: %+v", detail.Ticket)
	}

	// 2. list surfaces badges.
	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"list", "--project", "proj-a", "--url", ts.URL, "--token", adminTok}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("list failed (%d): %s", rc, errBuf.String())
	}
	for _, want := range []string{"QUARANTINED", "untrusted", "public", "github:o/r"} {
		if !strings.Contains(outBuf.String(), want) {
			t.Fatalf("list output missing %q:\n%s", want, outBuf.String())
		}
	}

	// 3. attention excludes quarantined and includes admitted.
	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"attention", "--for", "proj-a", "--json", "--url", ts.URL, "--token", adminTok}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("attention failed (%d): %s", rc, errBuf.String())
	}
	if strings.Contains(outBuf.String(), quarantined.ID) {
		t.Fatalf("attention output leaked quarantined ticket %s:\n%s", quarantined.ID, outBuf.String())
	}
	if !strings.Contains(outBuf.String(), admitted.ID) {
		t.Fatalf("attention output missing admitted ticket %s:\n%s", admitted.ID, outBuf.String())
	}

	// 4. watch --for --once --json excludes quarantined and surfaces provenance on admitted.
	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"watch", "--for", "proj-a", "--once", "--json", "--url", ts.URL, "--token", adminTok}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("watch --for --once --json failed (%d): %s", rc, errBuf.String())
	}
	watchOut := outBuf.String()
	if strings.Contains(watchOut, quarantined.ID) {
		t.Fatalf("watch --for leaked quarantined ticket %s:\n%s", quarantined.ID, watchOut)
	}
	for _, want := range []string{admitted.ID, `"provenance":"github:o/r"`, `"trust":"untrusted"`, `"sensitivity":"public"`, `"lifecycle_state":"triaging"`} {
		if !strings.Contains(watchOut, want) {
			t.Fatalf("watch --json missing %q:\n%s", want, watchOut)
		}
	}
}

func TestCLICommentEditWithHistory(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "admin", Value: "tok-admin"}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = idx.Close() }()
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
		Slug:        "proj-a",
		DisplayName: "Project A",
		IDPrefix:    "PROJA",
		Actor:       "human",
	}); err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(h, server.Options{ConfigPath: cfgPath})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	adminTok := "tok-admin"

	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "proj-a",
		Actor:   "github:user",
		Ref:     model.ExternalRef{Adapter: "github", Key: "o/r#1", Kind: "issue"},
		Kind:    "bug",
		Title:   "Draft edit test",
	})
	if err != nil {
		t.Fatal(err)
	}

	var outBuf, errBuf bytes.Buffer
	if rc := Run([]string{"comment", tk.ID, "--public", "--body", "Draft v1", "--as", "project:proj-a/agent", "--url", ts.URL, "--token", adminTok}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("comment --public failed (%d): %s", rc, errBuf.String())
	}

	// Edit in place via --edit c1 --body "Draft v2".
	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"comment", tk.ID, "--edit", "c1", "--body", "Draft v2", "--json", "--as", "project:proj-a/agent", "--url", ts.URL, "--token", adminTok}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("comment --edit failed (%d): %s", rc, errBuf.String())
	}
	var updated model.Comment
	if err := json.Unmarshal(outBuf.Bytes(), &updated); err != nil {
		t.Fatalf("decode edited comment: %v\n%s", err, outBuf.String())
	}
	if updated.Body != "Draft v2" {
		t.Fatalf("body = %q, want Draft v2", updated.Body)
	}
	if len(updated.EditHistory) != 1 || updated.EditHistory[0].Body != "Draft v1" {
		t.Fatalf("edit_history = %+v, want 1 revision with Draft v1", updated.EditHistory)
	}

	// Reject combining --edit with --public or --reply-to.
	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"comment", tk.ID, "--edit", "c1", "--public", "--body", "x", "--as", "project:proj-a/agent", "--url", ts.URL, "--token", adminTok}, &bytes.Buffer{}, &outBuf, &errBuf); rc == 0 {
		t.Fatalf("expected non-zero exit when combining --edit and --public")
	}

	// Reject --close-issue without --public on create.
	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"comment", tk.ID, "--close-issue", "--body", "x", "--as", "project:proj-a/agent", "--url", ts.URL, "--token", adminTok}, &bytes.Buffer{}, &outBuf, &errBuf); rc == 0 {
		t.Fatalf("expected non-zero exit for --close-issue without --public")
	}

	// Create public draft with --close-issue, then toggle it off via --edit --close-issue=false.
	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"comment", tk.ID, "--public", "--close-issue", "--body", "Closing draft", "--json", "--as", "project:proj-a/agent", "--url", ts.URL, "--token", adminTok}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("comment --public --close-issue failed (%d): %s", rc, errBuf.String())
	}
	var c2 model.Comment
	if err := json.Unmarshal(outBuf.Bytes(), &c2); err != nil {
		t.Fatalf("decode c2: %v", err)
	}
	if !c2.CloseIssue {
		t.Fatalf("c2.CloseIssue = false, want true")
	}

	outBuf.Reset()
	errBuf.Reset()
	if rc := Run([]string{"comment", tk.ID, "--edit", c2.ID, "--close-issue=false", "--json", "--as", "project:proj-a/agent", "--url", ts.URL, "--token", adminTok}, &bytes.Buffer{}, &outBuf, &errBuf); rc != 0 {
		t.Fatalf("comment --edit --close-issue=false failed (%d): %s", rc, errBuf.String())
	}
	var c2Edited model.Comment
	if err := json.Unmarshal(outBuf.Bytes(), &c2Edited); err != nil {
		t.Fatalf("decode c2Edited: %v", err)
	}
	if c2Edited.CloseIssue {
		t.Fatalf("c2Edited.CloseIssue = true, want false")
	}
}

func TestHelpUsageExamplesPointerAndNoSideEffects(t *testing.T) {
	work := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()

	var out, errb bytes.Buffer
	if code := Run([]string{"--help"}, nil, &out, &errb); code != 0 {
		t.Fatalf("--help exit = %d, stderr=%q", code, errb.String())
	}
	text := out.String()
	if !strings.Contains(text, "Usage: flapboard <command> [flags]") {
		t.Fatalf("missing Usage header:\n%s", text)
	}
	if !strings.Contains(text, "Examples:") {
		t.Fatalf("missing Examples section:\n%s", text)
	}
	examples := 0
	after := text[strings.Index(text, "Examples:"):]
	for _, line := range strings.Split(after, "\n")[1:] {
		if strings.HasPrefix(line, "  flapboard ") {
			examples++
		}
	}
	if examples < 2 {
		t.Fatalf("want >=2 runnable examples, got %d:\n%s", examples, after)
	}
	if !strings.Contains(text, "flapboard docs") {
		t.Fatalf("missing pointer to flapboard docs:\n%s", text)
	}
	if strings.Contains(text, "\x1b[") {
		t.Fatalf("ANSI escapes in piped help output")
	}
	for _, cmd := range commandRegistry {
		if !strings.Contains(text, "  "+cmd.Name+" ") {
			t.Fatalf("command %q in registry but missing from --help", cmd.Name)
		}
	}
	assertDirEmpty(t, work, "--help")
	assertDirEmpty(t, home, "--help")
}

func TestDocsAndSchemaJSONAreLiveAndSideEffectFree(t *testing.T) {
	work := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()

	for _, args := range [][]string{{"docs", "--output", "json"}, {"docs", "--json"}, {"__schema"}} {
		var out, errb bytes.Buffer
		if code := Run(args, nil, &out, &errb); code != 0 {
			t.Fatalf("%v exit = %d, stderr=%q", args, code, errb.String())
		}
		if strings.Contains(out.String(), "\x1b[") {
			t.Fatalf("%v: ANSI escapes in piped output", args)
		}
		var doc docsOutput
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatalf("%v: invalid JSON: %v\n%s", args, err, out.String())
		}
		if len(doc.Commands) != len(commandRegistry) || len(doc.Commands) == 0 {
			t.Fatalf("%v: commands = %d, registry = %d", args, len(doc.Commands), len(commandRegistry))
		}
		for _, c := range doc.Commands {
			if c.Name == "" || c.Summary == "" || c.Group == "" || len(c.Examples) == 0 {
				t.Fatalf("%v: incomplete command metadata: %+v", args, c)
			}
		}
	}

	var out, errb bytes.Buffer
	if code := Run([]string{"docs"}, nil, &out, &errb); code != 0 {
		t.Fatalf("docs exit = %d, stderr=%q", code, errb.String())
	}
	if !strings.Contains(out.String(), "list") || strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("docs table output unexpected:\n%s", out.String())
	}
	assertDirEmpty(t, work, "docs")
	assertDirEmpty(t, home, "docs")
}

func assertDirEmpty(t *testing.T, dir, label string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("%s left filesystem side effects in %s: %d entries", label, dir, len(entries))
	}
}

func TestDoctorClientSendsTokenOnHealth(t *testing.T) {
	// A proxy-style hub requires the bearer token on both /v1/health and /v1/projects.
	const token = "proxy-token"
	var healthAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		switch r.URL.Path {
		case "/v1/health":
			healthAuth = r.Header.Get("Authorization")
			_, _ = w.Write([]byte(`{"status":"ok","epoch":"abc123","head_seq":0}`))
		case "/v1/projects":
			_, _ = w.Write([]byte(`{"projects":[{"slug":"a"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FLAPBOARD_URL", "")
	t.Setenv("FLAPBOARD_TOKEN", "")
	t.Setenv("FLAPBOARD_TOKEN_FILE", "")
	d, rc, errOut := runDoctorJSON(t, "--client", "--url", ts.URL, "--token", token)
	if rc != 0 || !d.OK {
		t.Fatalf("doctor rc=%d doc=%+v err=%q", rc, d, errOut)
	}
	if healthAuth != "Bearer "+token {
		t.Fatalf("health Authorization = %q, want Bearer token", healthAuth)
	}
}

func TestDoctorHealth401HintMentionsProxyAuth(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	t.Cleanup(ts.Close)

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FLAPBOARD_URL", "")
	d, rc, _ := runDoctorJSON(t, "--client", "--url", ts.URL, "--token", "good")
	if rc == 0 || d.OK {
		t.Fatalf("expected failure, rc=%d doc=%+v", rc, d)
	}
	hint := checkByName(t, d, "health").Hint
	if !strings.Contains(hint, "401") && !strings.Contains(hint, "FLAPBOARD_TOKEN") {
		t.Fatalf("health hint lacks 401/token guidance: %q", hint)
	}
	if !strings.Contains(hint, "proxy") || !strings.Contains(hint, "FLAPBOARD_TOKEN") {
		t.Fatalf("health 401 hint must mention proxy/caller-token auth and FLAPBOARD_TOKEN: %q", hint)
	}
}

// requestSkewStub answers like an older daemon: every dedicated request route is a plain 404.
// It records every ordinary-route write (create or comment) so tests can prove none was sent.
func requestSkewStub(t *testing.T, ordinaryWrites *[]string, mu *sync.Mutex) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ordinary := r.URL.Path == "/v1/tickets" || (strings.HasPrefix(r.URL.Path, "/v1/tickets/") && strings.HasSuffix(r.URL.Path, "/comments"))
		if r.Method != http.MethodGet && ordinary {
			mu.Lock()
			*ordinaryWrites = append(*ordinaryWrites, r.Method+" "+r.URL.Path)
			mu.Unlock()
		}
		http.NotFound(w, r)
	}))
}

func TestFileRequestVersionSkewOnOlderDaemon(t *testing.T) {
	var mu sync.Mutex
	var writes []string
	ts := requestSkewStub(t, &writes, &mu)
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	rc := Run([]string{"file", "--project", "tillr", "--title", "Approve release", "--request", "approval", "--url", ts.URL, "--token", "tok", "--as", "project:tillr/agent", "--force"}, strings.NewReader(""), &stdout, &stderr)
	if rc == 0 {
		t.Fatalf("expected failure against older daemon, stdout=%q", stdout.String())
	}
	msg := stderr.String()
	if !strings.Contains(msg, "version skew") || !strings.Contains(msg, "upgrade") {
		t.Fatalf("expected version-skew upgrade hint, got %q", msg)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(writes) != 0 {
		t.Fatalf("expected no ordinary-route writes, got %v", writes)
	}
}

func TestCommentResponseVersionSkewOnOlderDaemon(t *testing.T) {
	var mu sync.Mutex
	var writes []string
	ts := requestSkewStub(t, &writes, &mu)
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	rc := Run([]string{"comment", "TILLR-1", "--body", "granted", "--response", "granted", "--respondent", "matt", "--url", ts.URL, "--token", "tok", "--as", "project:tillr/agent"}, strings.NewReader(""), &stdout, &stderr)
	if rc == 0 {
		t.Fatalf("expected failure against older daemon, stdout=%q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "version skew") || !strings.Contains(stderr.String(), "upgrade") {
		t.Fatalf("expected version-skew upgrade hint, got %q", stderr.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(writes) != 0 {
		t.Fatalf("expected no ordinary-route writes, got %v", writes)
	}
}

func TestCommentResponseRequiresRespondentBeforeAnyRequest(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	}))
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	rc := Run([]string{"comment", "TILLR-1", "--body", "ok", "--response", "granted", "--url", ts.URL, "--token", "tok", "--as", "project:tillr/agent"}, strings.NewReader(""), &stdout, &stderr)
	if rc == 0 || !strings.Contains(stderr.String(), "--respondent") {
		t.Fatalf("expected --respondent refusal, rc=%d stderr=%q", rc, stderr.String())
	}
	if hits.Load() != 0 {
		t.Fatalf("expected no request before refusal, got %d", hits.Load())
	}
}

func TestRequestMarkedInListShowAndJSON(t *testing.T) {
	const ticket = `{"id":"TILLR-1","display_id":"TILLR-1-approve","project":"tillr","title":"Approve release","status":"open","kind":"task","priority":"normal","reporter":"project:tillr/agent","created_at":"2026-12-18T10:00:00Z","updated_at":"2026-12-18T10:00:00Z",` +
		`"request":{"type":"approval","requester":"participant:qa-bot","filed_at":"2026-12-18T10:00:00Z","latest_outcome":"granted"},` +
		`"comments":[{"id":"c1","ticket_id":"TILLR-1","author":"matt","body":"ok","created_at":"2026-12-18T11:00:00Z","response":{"outcome":"granted","respondent":"matt","recorder":"participant:qa-bot"}}]}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/tickets":
			_, _ = fmt.Fprintf(w, `{"tickets":[%s]}`, ticket)
		case r.URL.Path == "/v1/tickets/TILLR-1":
			_, _ = w.Write([]byte(ticket))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"list", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("list failed: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "[request: approval, latest: granted]") {
		t.Fatalf("list should mark the request type, got: %q stderr=%s", stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if rc := Run([]string{"show", "TILLR-1", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("show failed: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "Request:  approval, latest: granted") {
		t.Fatalf("show should print the request type and latest outcome, got:\n%s", stdout.String())
	}
	if !strings.Contains(stdout.String(), "[response: granted by matt]") {
		t.Fatalf("show should print the response outcome and respondent, got:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if rc := Run([]string{"show", "TILLR-1", "--json", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("show --json failed: %s", stderr.String())
	}
	var got struct {
		Request  *model.HumanRequest `json:"request"`
		Comments []model.Comment     `json:"comments"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("show --json not JSON: %v\n%s", err, stdout.String())
	}
	if got.Request == nil || got.Request.LatestOutcome != "granted" {
		t.Fatalf("--json should carry the request block, got %+v", got.Request)
	}
	if len(got.Comments) != 1 || got.Comments[0].Response == nil || got.Comments[0].Response.Respondent != "matt" {
		t.Fatalf("--json should carry the response block, got %+v", got.Comments)
	}
}

func TestExplicitEmptyRequestAndResponseFlagsRefusedBeforeAnyRequest(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.NotFound(w, r)
	}))
	defer ts.Close()

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"file empty request", []string{"file", "--project", "tillr", "--title", "x", "--request=", "--force"}, "--request"},
		{"file whitespace request", []string{"file", "--project", "tillr", "--title", "x", "--request", "  ", "--force"}, "--request"},
		{"comment empty response", []string{"comment", "TILLR-1", "--body", "ok", "--response=", "--respondent", "matt"}, "--response"},
		{"comment whitespace response", []string{"comment", "TILLR-1", "--body", "ok", "--response", " ", "--respondent", "matt"}, "--response"},
		{"comment empty respondent", []string{"comment", "TILLR-1", "--body", "ok", "--response", "granted", "--respondent="}, "--respondent"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := append(append([]string{}, tc.args...), "--url", ts.URL, "--token", "tok", "--as", "project:tillr/agent")
			var stdout, stderr bytes.Buffer
			rc := Run(args, strings.NewReader(""), &stdout, &stderr)
			if rc == 0 || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("rc=%d stderr=%q, want refusal mentioning %q", rc, stderr.String(), tc.want)
			}
		})
	}
	if hits.Load() != 0 {
		t.Fatalf("expected no HTTP request, got %d", hits.Load())
	}
}

// requestDaemonStub is a small stateful stand-in for a current daemon's dedicated request routes.
// It keeps filed requests and recorded responses so a CLI round trip can be checked end to end.
type requestDaemonStub struct {
	mu        sync.Mutex
	tickets   []map[string]any
	comments  map[string][]map[string]any
	idemReply map[string]map[string]any
}

func (d *requestDaemonStub) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		var body map[string]any
		if r.Body != nil && r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/requests":
			id := fmt.Sprintf("TILLR-%d", len(d.tickets)+1)
			tk := map[string]any{"id": id, "display_id": id + "-approve", "project": body["project"], "title": body["title"],
				"status": "open", "kind": "task", "priority": "normal", "reporter": "project:tillr/agent",
				"created_at": "2026-12-18T10:00:00Z", "updated_at": "2026-12-18T10:00:00Z",
				"request": map[string]any{"type": body["type"], "requester": "participant:qa-bot", "filed_at": "2026-12-18T10:00:00Z"}}
			d.tickets = append(d.tickets, tk)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(tk)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/tickets":
			_ = json.NewEncoder(w).Encode(map[string]any{"tickets": d.tickets})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/tickets/") && strings.HasSuffix(r.URL.Path, "/responses"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/tickets/"), "/responses")
			key := r.Header.Get("Idempotency-Key")
			if key != "" {
				if prev, ok := d.idemReply[key]; ok {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(prev)
					return
				}
			}
			outcome, _ := body["outcome"].(string)
			c := map[string]any{"id": fmt.Sprintf("c%d", len(d.comments[id])+1), "ticket_id": id, "author": "matt",
				"body": body["body"], "created_at": "2026-12-18T11:00:00Z",
				"response": map[string]any{"outcome": outcome, "respondent": body["respondent"], "recorder": "participant:qa-bot"}}
			d.comments[id] = append(d.comments[id], c)
			for _, tk := range d.tickets {
				if tk["id"] == id {
					tk["request"].(map[string]any)["latest_outcome"] = outcome
				}
			}
			if key != "" {
				d.idemReply[key] = c
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(c)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/tickets/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/tickets/")
			for _, tk := range d.tickets {
				if tk["id"] == id {
					comments := d.comments[id]
					if comments == nil {
						comments = []map[string]any{}
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "display_id": tk["display_id"], "project": tk["project"],
						"title": tk["title"], "status": "open", "kind": "task", "priority": "normal", "reporter": "project:tillr/agent",
						"created_at": tk["created_at"], "updated_at": tk["updated_at"], "request": tk["request"], "comments": comments})
					return
				}
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	})
}

func TestRequestFileAnswerRoundTripAgainstCurrentDaemon(t *testing.T) {
	d := &requestDaemonStub{comments: map[string][]map[string]any{}, idemReply: map[string]map[string]any{}}
	ts := httptest.NewServer(d.handler(t))
	defer ts.Close()
	common := []string{"--url", ts.URL, "--token", "tok"}

	var stdout, stderr bytes.Buffer
	if rc := Run(append([]string{"file", "--project", "tillr", "--title", "Approve release", "--request", "approval", "--force", "--as", "project:tillr/agent"}, common...), strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("file --request failed: %s", stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if rc := Run(append([]string{"list", "--project", "tillr"}, common...), strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("list failed: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "Approve release") || !strings.Contains(stdout.String(), "[request: approval, no response yet]") {
		t.Fatalf("request should appear in the project queue marked with its type, got:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if rc := Run(append([]string{"comment", "TILLR-1", "--body", "ship it", "--response", "granted", "--respondent", "matt", "--idempotency-key", "k1", "--as", "project:tillr/agent"}, common...), strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("comment --response failed: %s", stderr.String())
	}
	if !strings.Contains(stdout.String(), "granted by matt") {
		t.Fatalf("expected confirmation of the recorded answer, got %q", stdout.String())
	}

	// Replaying the same idempotency key with a different outcome returns the original answer; the
	// confirmation must report what the hub recorded, not what this caller submitted.
	stdout.Reset()
	stderr.Reset()
	if rc := Run(append([]string{"comment", "TILLR-1", "--body", "no", "--response", "refused", "--respondent", "other", "--idempotency-key", "k1", "--as", "project:tillr/agent"}, common...), strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("replayed comment --response failed: %s", stderr.String())
	}
	if strings.Contains(stdout.String(), "refused") || !strings.Contains(stdout.String(), "granted by matt") {
		t.Fatalf("replay must report the original recorded answer, got %q", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	if rc := Run(append([]string{"show", "TILLR-1", "--json"}, common...), strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("show --json failed: %s", stderr.String())
	}
	var got struct {
		Request  *model.HumanRequest `json:"request"`
		Comments []model.Comment     `json:"comments"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatalf("show --json not JSON: %v\n%s", err, stdout.String())
	}
	if got.Request == nil || got.Request.LatestOutcome != "granted" {
		t.Fatalf("read-back should carry latest_outcome granted, got %+v", got.Request)
	}
	if len(got.Comments) != 1 || got.Comments[0].Response == nil || got.Comments[0].Response.Outcome != "granted" {
		t.Fatalf("read-back should carry the recorded response, got %+v", got.Comments)
	}
}

// graphSubStub records every request line ("METHOD path?query") and serves canned graph and
// subscription responses. A nil status means the route answers a plain 404 (version skew).
type graphSubStub struct {
	mu       sync.Mutex
	requests []string
	bodies   []string
	skew     bool
}

func (s *graphSubStub) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests = append(s.requests, r.Method+" "+r.URL.RequestURI())
		if s.skew {
			http.NotFound(w, r)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/tickets/TILLR-1/graph":
			_, _ = w.Write([]byte(`{"root_id":"TILLR-1","scope":"visible_only","complete":false,
"incomplete_reasons":["paginated"],"upstream_scan_complete":true,
"nodes":[{"id":"TILLR-1","display_id":"TILLR-1","project":"tillr","title":"Root","kind":"task","status":"open","fulfillment":"outstanding","upstream_count":2,"downstream_count":0,"upstream_expanded":true,"downstream_expanded":true,"is_root":true}],
"edges":[{"from":"TILLR-2","to":"TILLR-1","attribution":{"state":"recorded","project":"tillr","principal":"p","actor":"a"}},{"from":"TILLR-3","to":"TILLR-1","attribution":{"state":"withheld"}},{"from":"TILLR-4","to":"TILLR-1","attribution":{"state":"unknown"}}],
"declined_prerequisites":[{"id":"TILLR-5","depth":1}],
"issues":[{"kind":"cycle","from":"TILLR-6","to":"TILLR-6"}],
"pagination":{"direction":"both","limit":100,"has_more":true,"next_cursor":"TILLR-9"}}`))
		case r.URL.Path == "/v1/tickets/TILLR-1/subscriptions" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"ticket_id":"TILLR-1","subscriptions":[{"project":"alpha","transitions":["started"],"created_at":"2026-12-18T00:00:00Z","updated_at":"2026-12-18T00:00:00Z"}]}`))
		case r.URL.Path == "/v1/tickets/TILLR-1/subscriptions" && r.Method == http.MethodPut:
			buf := new(strings.Builder)
			_, _ = io.Copy(buf, r.Body)
			s.bodies = append(s.bodies, buf.String())
			_, _ = w.Write([]byte(`{"ticket_id":"TILLR-1","subscription":{"project":"alpha","transitions":["started","fulfilled"]}}`))
		case r.URL.Path == "/v1/tickets/TILLR-1/subscriptions" && r.Method == http.MethodDelete:
			_, _ = w.Write([]byte(`{"ticket_id":"TILLR-1","project":"alpha","removed":true}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.RequestURI())
			http.NotFound(w, r)
		}
	})
}

func TestGraphCommandTextAndJSON(t *testing.T) {
	stub := &graphSubStub{}
	ts := httptest.NewServer(stub.handler(t))
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"graph", "TILLR-1", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("graph rc=%d stderr=%q", rc, stderr.String())
	}
	text := stdout.String()
	for _, want := range []string{"Scope: visible_only", "paginated", "recorded", "withheld", "unknown", "Declined prerequisites", "TILLR-5", "cycle", "--cursor TILLR-9"} {
		if !strings.Contains(text, want) {
			t.Fatalf("graph text missing %q:\n%s", want, text)
		}
	}
	if got := stub.requests[0]; got != "GET /v1/tickets/TILLR-1/graph?direction=both&limit=100" {
		t.Fatalf("graph request = %q", got)
	}

	stdout.Reset()
	if rc := Run([]string{"graph", "TILLR-1", "--json", "--direction", "upstream", "--limit", "5", "--cursor", "TILLR-2", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("graph --json rc=%d stderr=%q", rc, stderr.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("graph --json not JSON: %v\n%s", err, stdout.String())
	}
	if doc["scope"] != "visible_only" {
		t.Fatalf("graph --json scope = %v", doc["scope"])
	}
	if got := stub.requests[len(stub.requests)-1]; got != "GET /v1/tickets/TILLR-1/graph?cursor=TILLR-2&direction=upstream&limit=5" {
		t.Fatalf("graph --json request = %q", got)
	}
}

func TestGraphContinuationHintKeepsExplicitHubWithoutToken(t *testing.T) {
	stub := &graphSubStub{}
	ts := httptest.NewServer(stub.handler(t))
	defer ts.Close()

	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"graph", "TILLR-1", "--url", ts.URL, "--token", "secret-tok"}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("graph rc=%d stderr=%q", rc, stderr.String())
	}
	hint := ""
	for _, line := range strings.Split(stdout.String(), "\n") {
		if strings.HasPrefix(line, "More neighbors: ") {
			hint = line
		}
	}
	if hint == "" {
		t.Fatalf("no continuation hint:\n%s", stdout.String())
	}
	if !strings.Contains(hint, "--url '"+ts.URL+"'") {
		t.Fatalf("continuation hint dropped explicit hub: %q", hint)
	}
	if strings.Contains(hint, "secret-tok") || strings.Contains(hint, "--token") {
		t.Fatalf("continuation hint leaks token: %q", hint)
	}
}

func TestGraphRejectsBadFlagsBeforeRequest(t *testing.T) {
	stub := &graphSubStub{}
	ts := httptest.NewServer(stub.handler(t))
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"graph", "TILLR-1", "--limit", "101", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr); rc == 0 {
		t.Fatalf("expected --limit 101 to be refused")
	}
	if rc := Run([]string{"graph", "TILLR-1", "--direction", "sideways", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr); rc == 0 {
		t.Fatalf("expected bad --direction to be refused")
	}
	if len(stub.requests) != 0 {
		t.Fatalf("bad flags made requests: %v", stub.requests)
	}
}

func TestSubscribeListPutRemoveAndUnsubscribe(t *testing.T) {
	stub := &graphSubStub{}
	ts := httptest.NewServer(stub.handler(t))
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	base := []string{"--url", ts.URL, "--token", "tok"}

	if rc := Run(append([]string{"subscribe", "TILLR-1", "--project", "alpha", "--on", "started, fulfilled"}, base...), strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("subscribe rc=%d stderr=%q", rc, stderr.String())
	}
	if len(stub.bodies) != 1 || !strings.Contains(stub.bodies[0], `"project":"alpha"`) || !strings.Contains(stub.bodies[0], `"started","fulfilled"`) {
		t.Fatalf("subscribe body = %v", stub.bodies)
	}
	stdout.Reset()
	if rc := Run(append([]string{"subscribe", "TILLR-1", "--list"}, base...), strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("list rc=%d stderr=%q", rc, stderr.String())
	}
	if !strings.Contains(stdout.String(), "alpha") || !strings.Contains(stdout.String(), "started") {
		t.Fatalf("list output = %q", stdout.String())
	}
	stdout.Reset()
	if rc := Run(append([]string{"unsubscribe", "TILLR-1", "--project", "alpha", "--json"}, base...), strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("unsubscribe rc=%d stderr=%q", rc, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"removed": true`) {
		t.Fatalf("unsubscribe --json = %q", stdout.String())
	}
	if got := stub.requests[len(stub.requests)-1]; got != "DELETE /v1/tickets/TILLR-1/subscriptions?project=alpha" {
		t.Fatalf("unsubscribe request = %q", got)
	}
}

func TestSubscribeRefusesMissingOnBeforeRequest(t *testing.T) {
	stub := &graphSubStub{}
	ts := httptest.NewServer(stub.handler(t))
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"subscribe", "TILLR-1", "--project", "alpha", "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &stdout, &stderr); rc == 0 {
		t.Fatalf("expected missing --on to be refused")
	}
	if len(stub.requests) != 0 {
		t.Fatalf("missing --on made requests: %v", stub.requests)
	}
}

func TestSubscribeVersionSkewNeverFallsBack(t *testing.T) {
	stub := &graphSubStub{skew: true}
	ts := httptest.NewServer(stub.handler(t))
	defer ts.Close()
	base := []string{"--url", ts.URL, "--token", "tok"}
	cases := [][]string{
		append([]string{"graph", "TILLR-1"}, base...),
		append([]string{"subscribe", "TILLR-1", "--project", "alpha", "--on", "all"}, base...),
		append([]string{"subscribe", "TILLR-1", "--list"}, base...),
		append([]string{"unsubscribe", "TILLR-1", "--project", "alpha"}, base...),
	}
	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		if rc := Run(args, strings.NewReader(""), &stdout, &stderr); rc == 0 {
			t.Fatalf("%v: expected version-skew failure", args[0])
		}
		if !strings.Contains(stderr.String(), "version skew") {
			t.Fatalf("%v: stderr = %q", args[0], stderr.String())
		}
	}
	for _, req := range stub.requests {
		if !strings.Contains(req, "/graph") && !strings.Contains(req, "/subscriptions") {
			t.Fatalf("skew fell back to %q", req)
		}
	}
	if len(stub.requests) != len(cases) {
		t.Fatalf("requests = %v, want one per case", stub.requests)
	}
}

func TestGraphAndSubscribeRegistryAndUsage(t *testing.T) {
	for _, name := range []string{"graph", "subscribe", "unsubscribe"} {
		found := false
		for _, c := range commandRegistry {
			if c.Name == name {
				found = true
			}
		}
		if !found {
			t.Fatalf("%q missing from commandRegistry", name)
		}
	}
	var stdout, stderr bytes.Buffer
	if rc := Run([]string{"help"}, strings.NewReader(""), &stdout, &stderr); rc != 0 {
		t.Fatalf("help rc=%d", rc)
	}
	for _, name := range []string{"graph", "subscribe", "unsubscribe"} {
		if !strings.Contains(stdout.String(), "  "+name+" ") {
			t.Fatalf("%q missing from usage", name)
		}
	}
}

// TestSubscriptionTextUsesServerResolvedProject covers a request whose project the server defaulted
// from scope: the text confirmation must name the project the response returned.
func TestSubscriptionTextUsesServerResolvedProject(t *testing.T) {
	var put strings.Builder
	if err := renderSubscriptionResult(&put, "subscribe", "TILLR-1", "", map[string]any{
		"subscription": map[string]any{"project": "scoped"},
	}); err != nil {
		t.Fatal(err)
	}
	if got := put.String(); got != "subscribed scoped to TILLR-1\n" {
		t.Fatalf("subscribe text = %q, want the server-resolved project", got)
	}
	var del strings.Builder
	if err := renderSubscriptionResult(&del, "remove", "TILLR-1", "alpha", map[string]any{
		"project": "scoped", "removed": true,
	}); err != nil {
		t.Fatal(err)
	}
	if got := del.String(); got != "unsubscribed scoped from TILLR-1\n" {
		t.Fatalf("remove text = %q, want the server-resolved project", got)
	}
}

package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// setWatchIdleTimeout shortens the silence deadline for a test and restores it afterwards.
func setWatchIdleTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	prev := watchIdleTimeout
	watchIdleTimeout = d
	t.Cleanup(func() { watchIdleTimeout = prev })
}

func TestWatchIdleTimeoutReconnectsWithEpochCursor(t *testing.T) {
	var attempts atomic.Int32
	var mu sync.Mutex
	var seenSince []string
	thirdConnected := make(chan struct{})
	var thirdOnce sync.Once

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		mu.Lock()
		seenSince = append(seenSince, r.URL.Query().Get("since"))
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		switch n {
		case 1:
			// Deliver one event, then go silent like a half-open socket.
			_, _ = fmt.Fprint(w, "id: ep1:10\nevent: ticket.created\ndata: {\"seq\":10,\"epoch\":\"ep1\",\"type\":\"ticket.created\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-10\",\"display_id\":\"TILLR-10-first\",\"status\":\"open\",\"actor\":\"agent\"}\n\n")
			flusher.Flush()
			<-r.Context().Done()
		case 2:
			_, _ = fmt.Fprint(w, "id: ep1:11\nevent: ticket.updated\ndata: {\"seq\":11,\"epoch\":\"ep1\",\"type\":\"ticket.updated\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-11\",\"display_id\":\"TILLR-11-second\",\"status\":\"open\",\"actor\":\"agent\"}\n\n")
			flusher.Flush()
			<-r.Context().Done()
		default:
			thirdOnce.Do(func() { close(thirdConnected) })
			<-r.Context().Done()
		}
	}))
	defer ts.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout, stderr bytes.Buffer
	errCh := make(chan error, 1)
	go func() {
		errCh <- watchStream(ctx, watchConfig{
			client:         &apiClient{baseURL: ts.URL, token: "tok"},
			query:          url.Values{},
			asJSON:         true,
			stderr:         &stderr,
			idleTimeout:    100 * time.Millisecond,
			initialBackoff: 5 * time.Millisecond,
			maxBackoff:     10 * time.Millisecond,
		}, &stdout)
	}()

	select {
	case <-thirdConnected:
	case <-time.After(5 * time.Second):
		t.Fatal("silent stream was never detected as dead")
	}
	cancel()
	if err := <-errCh; err != nil {
		t.Fatalf("watchStream: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seenSince) < 3 || seenSince[0] != "" || seenSince[1] != "ep1:10" || seenSince[2] != "ep1:11" {
		t.Fatalf("expected resumes at since=ep1:10 then ep1:11, got %v", seenSince)
	}
	if !strings.Contains(stdout.String(), "TILLR-10") || !strings.Contains(stdout.String(), "TILLR-11") {
		t.Fatalf("expected both events on stdout, got %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "presumed dead") {
		t.Fatalf("expected dead-stream notice on stderr, got %q", stderr.String())
	}
}

func TestWatchIdleTimeoutCoversSilentHeaders(t *testing.T) {
	var attempts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			// Accept the request but never answer (half-open after sleep).
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "id: ep1:7\nevent: ticket.created\ndata: {\"seq\":7,\"epoch\":\"ep1\",\"type\":\"ticket.created\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-7\",\"display_id\":\"TILLR-7-x\",\"status\":\"open\",\"actor\":\"agent\"}\n\n")
		w.(http.Flusher).Flush()
	}))
	defer ts.Close()

	setWatchIdleTimeout(t, 100*time.Millisecond)
	var stdout, stderr bytes.Buffer
	rc := Run([]string{"watch", "--all", "--url", ts.URL, "--token", "tok", "--once", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("watch rc=%d stdout=%q stderr=%q", rc, stdout.String(), stderr.String())
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("expected reconnect after silent headers, got %d attempts", got)
	}
	if !strings.Contains(stdout.String(), `"ticket_id":"TILLR-7"`) {
		t.Fatalf("expected TILLR-7 after reconnect, got %q", stdout.String())
	}
}

func TestWatchKeepaliveCommentsKeepStreamAlive(t *testing.T) {
	var attempts atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		// Heartbeats arrive well inside the idle deadline, for much longer than it.
		for i := 0; i < 15; i++ {
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
			time.Sleep(20 * time.Millisecond)
		}
		_, _ = fmt.Fprint(w, "id: ep1:3\nevent: ticket.created\ndata: {\"seq\":3,\"epoch\":\"ep1\",\"type\":\"ticket.created\",\"project\":\"tillr\",\"ticket_id\":\"TILLR-3\",\"display_id\":\"TILLR-3-y\",\"status\":\"open\",\"actor\":\"agent\"}\n\n")
		flusher.Flush()
	}))
	defer ts.Close()

	setWatchIdleTimeout(t, 150*time.Millisecond)
	var stdout, stderr bytes.Buffer
	rc := Run([]string{"watch", "--all", "--url", ts.URL, "--token", "tok", "--once", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if rc != 0 {
		t.Fatalf("watch rc=%d stderr=%q", rc, stderr.String())
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("keepalive-fed stream was reconnected: %d attempts", got)
	}
	if strings.Contains(stderr.String(), "presumed dead") {
		t.Fatalf("live stream flagged dead: %q", stderr.String())
	}
}

func TestWatchHelpDocumentsOnceResumeWithEpochCursor(t *testing.T) {
	var stdout, stderr bytes.Buffer
	_ = Run([]string{"watch", "--help"}, strings.NewReader(""), &stdout, &stderr)
	out := stderr.String() + stdout.String()
	if !strings.Contains(out, "--since <epoch>:<seq>") || !strings.Contains(out, "--once") {
		t.Fatalf("watch --help must document re-arming --once with --since <epoch>:<seq>, got:\n%s", out)
	}
}

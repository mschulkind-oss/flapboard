package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fileGammaAction files an open action request on gamma, reported by the admin token.
func fileGammaAction(t *testing.T, ts *httptest.Server) string {
	t.Helper()
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", tokAdmin, "project:gamma/agent", map[string]any{
		"project": "gamma", "kind": "question", "title": "ask gamma", "type": "action",
	})
	if code != http.StatusCreated {
		t.Fatalf("file request = %d %v", code, out)
	}
	id, _ := out["id"].(string)
	return id
}

// TestResponseRevisionRouteStatusContract covers the revision-bound response route: keep_open
// leaves the status and omits resulting_status; a fulfilling response returns the ticket and
// resulting_status.
func TestResponseRevisionRouteStatusContract(t *testing.T) {
	ts, _ := newRevisionE2EServerWith(t, Options{TrustActorHeader: true})
	id := fileGammaAction(t, ts)

	rev := readRevision(t, ts, "human:owner", id)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/response-revision", tokAdmin, "human:owner", map[string]any{
		"body": "progress", "outcome": "completed", "respondent": "human:owner", "keep_open": true, "revision": rev,
	})
	if code != http.StatusCreated {
		t.Fatalf("keep_open revision response = %d %v", code, out)
	}
	if _, ok := out["resulting_status"]; ok {
		t.Fatalf("resulting_status present without a transition: %v", out)
	}
	if tk, _ := out["ticket"].(map[string]any); tk == nil || tk["status"] != "open" {
		t.Fatalf("ticket = %v, want open ticket", out["ticket"])
	}
	if out["seen_revision"] == nil {
		t.Fatalf("seen_revision missing: %v", out)
	}

	rev = readRevision(t, ts, "human:owner", id)
	code, out = doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/response-revision", tokAdmin, "human:owner", map[string]any{
		"body": "done", "outcome": "completed", "respondent": "human:owner", "revision": rev,
	})
	if code != http.StatusCreated {
		t.Fatalf("revision response = %d %v", code, out)
	}
	if out["resulting_status"] != "resolved" {
		t.Fatalf("resulting_status = %v, want resolved", out["resulting_status"])
	}
	if tk, _ := out["ticket"].(map[string]any); tk == nil || tk["status"] != "resolved" {
		t.Fatalf("ticket = %v, want resolved ticket", out["ticket"])
	}
}

// openResponseEventStream starts GET /v1/events with the given query and optional trusted scope. It returns
// once headers arrive, so the caller can write before reading the stream.
func openResponseEventStream(t *testing.T, ts *httptest.Server, query, scope string) (*http.Response, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?"+query, nil)
	req.Header.Set("Authorization", "Bearer "+tokAdmin)
	req.Header.Set("X-Actor", "human:owner")
	if scope != "" {
		req.Header.Set("X-Scope-Project", scope)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		cancel()
		t.Fatalf("GET /v1/events: %v", err)
	}
	return resp, cancel
}

// syncBuf is a goroutine-safe string accumulator for a streamed body.
type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// drainResponseEventStream reads the stream until want appears (or timeout elapses). An empty want
// reads for the whole timeout, which is how an absence check waits out a window.
func drainResponseEventStream(resp *http.Response, cancel context.CancelFunc, want string, timeout time.Duration) string {
	sb := &syncBuf{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(sb, resp.Body)
	}()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if want != "" && strings.Contains(sb.String(), want) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	_ = resp.Body.Close()
	<-done
	return sb.String()
}

// TestResponseRecordedLiveAndReplayScope checks that ticket.response_recorded reaches an authorized
// client over live SSE and replay, never leaks a comment body, and stays hidden from a client
// scoped to another project.
func TestResponseRecordedLiveAndReplayScope(t *testing.T) {
	ts, _ := newRevisionE2EServerWith(t, Options{TrustActorHeader: true})
	id := fileGammaAction(t, ts)
	const marker = "secret-response-body-marker"

	liveGamma, cancelGamma := openResponseEventStream(t, ts, "since=0", "gamma")
	liveBeta, cancelBeta := openResponseEventStream(t, ts, "since=0", "beta")

	rev := readRevision(t, ts, "human:owner", id)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/response-revision", tokAdmin, "human:owner", map[string]any{
		"body": marker, "outcome": "completed", "respondent": "human:owner", "revision": rev,
	})
	if code != http.StatusCreated {
		t.Fatalf("response = %d %v", code, out)
	}

	gammaStream := drainResponseEventStream(liveGamma, cancelGamma, "ticket.response_recorded", 10*time.Second)
	betaStream := drainResponseEventStream(liveBeta, cancelBeta, "", 2*time.Second)
	if !strings.Contains(gammaStream, "ticket.response_recorded") {
		t.Fatalf("live gamma stream missing ticket.response_recorded: %q", gammaStream)
	}
	if strings.Contains(betaStream, "ticket.response_recorded") || strings.Contains(betaStream, id) {
		t.Fatalf("beta-scoped live stream leaks gamma response: %q", betaStream)
	}

	replayGamma, cancelReplayGamma := openResponseEventStream(t, ts, "since=0", "gamma")
	replayGammaStream := drainResponseEventStream(replayGamma, cancelReplayGamma, "ticket.response_recorded", 10*time.Second)
	if !strings.Contains(replayGammaStream, "ticket.response_recorded") {
		t.Fatalf("replay gamma stream missing ticket.response_recorded: %q", replayGammaStream)
	}
	replayBeta, cancelReplayBeta := openResponseEventStream(t, ts, "since=0", "beta")
	replayBetaStream := drainResponseEventStream(replayBeta, cancelReplayBeta, "", 2*time.Second)
	if strings.Contains(replayBetaStream, "ticket.response_recorded") {
		t.Fatalf("beta-scoped replay leaks gamma response: %q", replayBetaStream)
	}
	for name, s := range map[string]string{"live gamma": gammaStream, "replay gamma": replayGammaStream} {
		if strings.Contains(s, marker) {
			t.Fatalf("%s stream leaks response body: %q", name, s)
		}
	}
}

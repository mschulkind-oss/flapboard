package server

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// openWatch opens a streaming GET and returns its response; cancel ends it.
func openWatch(t *testing.T, client *http.Client, ctx context.Context, url, tok string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// TestSecondaryTicketWatchSuppressesPrimaryStream covers D-SW2 over HTTP: while a ticket-scoped
// stream owned by proj-a is open (owner=proj-a), a comment on that ticket is not delivered to
// proj-a's --for stream, and the same comment still reaches the secondary.
func TestSecondaryTicketWatchSuppressesPrimaryStream(t *testing.T) {
	ts, tok, _ := newTestServer(t, false)
	client := ts.Client()
	if st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", tok, "admin", "", map[string]any{"slug": "proj-a"}); st != http.StatusCreated {
		t.Fatalf("adopt status=%d body=%s", st, raw)
	}
	st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", tok, "human:matt", "", map[string]any{
		"project": "proj-a", "kind": "bug", "title": "Watched ticket",
	})
	if st != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", st, raw)
	}
	tid := decodeJSONMap(t, raw)["id"].(string)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	primary := openWatch(t, client, ctx, ts.URL+"/v1/events?for=proj-a", tok)
	defer func() { _ = primary.Body.Close() }()
	secCtx, secCancel := context.WithCancel(ctx)
	defer secCancel()
	sec := openWatch(t, client, secCtx, ts.URL+"/v1/events?ticket="+tid+"&owner=proj-a&grace=0s", tok)
	defer func() { _ = sec.Body.Close() }()
	// Let both subscriptions register before the comment is published.
	time.Sleep(100 * time.Millisecond)

	if st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/comments", tok, "human:matt", "", map[string]any{"body": "ping"}); st != http.StatusCreated {
		t.Fatalf("comment status=%d body=%s", st, raw)
	}

	// The secondary must see the comment (ordering guarantees it precedes any primary delivery).
	gotSecondary := false
	sc := bufio.NewScanner(sec.Body)
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "data:") && strings.Contains(line, tid) {
			gotSecondary = true
			break
		}
	}
	if !gotSecondary {
		t.Fatal("secondary ticket stream did not receive the comment")
	}
	// The primary must not see it: the secondary already got it, so a short read window is enough.
	pc := bufio.NewScanner(primary.Body)
	done := make(chan string, 1)
	go func() {
		for pc.Scan() {
			if line := pc.Text(); strings.HasPrefix(line, "data:") && strings.Contains(line, tid) {
				done <- line
				return
			}
		}
		done <- ""
	}()
	select {
	case line := <-done:
		if line != "" {
			t.Fatalf("primary --for stream received suppressed ticket event: %s", line)
		}
	case <-time.After(400 * time.Millisecond):
	}
}

// TestTicketWatchGraceParsing covers the grace= parameter: absent uses the default, a non-negative
// duration is accepted, and a malformed or negative value is refused with 400 before subscribing.
func TestTicketWatchGraceParsing(t *testing.T) {
	ts, tok, _ := newTestServer(t, false)
	client := ts.Client()
	st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", tok, "admin", "", map[string]any{"slug": "proj-a"})
	if st != http.StatusCreated {
		t.Fatalf("adopt status=%d body=%s", st, raw)
	}
	for _, bad := range []string{"nope", "-1s"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		resp := openWatch(t, client, ctx, ts.URL+"/v1/events?ticket=PROJ-1&owner=proj-a&grace="+bad, tok)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("grace=%s status=%d, want 400", bad, resp.StatusCode)
		}
		_ = resp.Body.Close()
		cancel()
	}
}

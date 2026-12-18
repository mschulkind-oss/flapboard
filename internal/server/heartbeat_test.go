package server

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
)

// TestEventsStreamEmitsKeepaliveCommentsWhenIdle checks that an idle /v1/events stream
// sends ": keepalive" SSE comment frames on the configured heartbeat interval and never
// emits a synthetic data/event frame.
func TestEventsStreamEmitsKeepaliveCommentsWhenIdle(t *testing.T) {
	t.Parallel()
	const token = "fb_admin_heartbeat"
	// newScopedTestServer wires HeartbeatInterval to 50ms.
	ts, _ := newScopedTestServer(t, []config.TokenEntry{{Name: "admin", Value: token}})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?since=0", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /v1/events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	sc := bufio.NewScanner(resp.Body)
	beats := 0
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data:") || strings.HasPrefix(line, "event:") || strings.HasPrefix(line, "id:") {
			t.Fatalf("idle stream emitted a non-comment frame: %q", line)
		}
		if line == ": keepalive" {
			beats++
			if beats == 3 {
				return
			}
		}
	}
	t.Fatalf("saw %d keepalive comments before stream ended: %v", beats, sc.Err())
}

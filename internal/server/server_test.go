package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func newTestServer(t *testing.T, trustProxy bool) (*httptest.Server, string, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	token := "fb_test_secret_token"
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: token}},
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

	srv, err := New(h, Options{
		TrustActorHeader:  trustProxy,
		HeartbeatInterval: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, token, h
}

func TestAPIAuthScopeSSEAndWebUI(t *testing.T) {
	ts, token, _ := newTestServer(t, true)
	client := ts.Client()

	// Unauthenticated /v1/tickets fails with 401.
	resp, err := client.Get(ts.URL + "/v1/tickets")
	if err != nil {
		t.Fatalf("GET /v1/tickets: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}

	// Write without X-Actor fails with 400.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tickets", strings.NewReader(`{"project":"tillr","title":"hi"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("POST without actor: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}

	// Create tickets in two projects.
	create := func(project, title string) map[string]any {
		body, _ := json.Marshal(map[string]any{
			"project": project,
			"kind":    "bug",
			"title":   title,
			"body":    "Body for " + title,
		})
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tickets", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Actor", "consumer/agent")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("POST /v1/tickets: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusCreated {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("create status = %d: %s", resp.StatusCode, b)
		}
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out
	}

	tk1 := create("tillr", "SSE reconnect drops events")
	tk2 := create("swarf", "Sync hook timeout")

	// Trusted-proxy X-Scope-Project isolation: accessing swarf ticket with tillr scope returns 404.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/tickets/"+tk2["id"].(string), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Scope-Project", "tillr")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("scoped GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-project scoped GET status = %d, want 404", resp.StatusCode)
	}

	// Forgiving lookup on display_id works.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/tickets/"+tk1["display_id"].(string), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("GET by display_id: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET by display_id status = %d, want 200", resp.StatusCode)
	}

	// SSE stream replays events with since=0 and scoped to tillr.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?since=0", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Scope-Project", "tillr")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	sc := bufio.NewScanner(resp.Body)
	var sawEvent string
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") {
			sawEvent = strings.TrimPrefix(line, "data: ")
			break
		}
	}
	if !strings.Contains(sawEvent, `"ticket_id":"TILLR-1"`) {
		t.Fatalf("expected TILLR-1 SSE event, got %q", sawEvent)
	}

	// Embedded read-only Web UI renders board, ticket page, and CSS.
	for _, path := range []string{"/", "/tickets/" + tk1["display_id"].(string), "/static/style.css"} {
		resp, err := client.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || len(b) == 0 {
			t.Fatalf("GET %s status=%d len=%d", path, resp.StatusCode, len(b))
		}
		if path == "/" && !strings.Contains(string(b), "TILLR-1") {
			t.Fatalf("board HTML missing TILLR-1")
		}
	}
}

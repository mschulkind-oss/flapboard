package server

import (
	"bufio"
	"context"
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
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// TestUIEventsFrameContract pins the wire shape the Web UI depends on: /ui/events writes each live
// event as `event: change` with a JSON data payload carrying type, ticket_id and display_id. The
// frontend's LIVE_EVENT_TYPES must include `change` for these frames to reach subscribers.
func TestUIEventsFrameContract(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const token = "fb_ui_contract_test"
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: token}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	srv, err := New(h, Options{WebDist: spaFixture, HeartbeatInterval: time.Hour})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	client := ts.Client()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/ui/events", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /ui/events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	code, body := doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", token, "project:uictr/agent", "", map[string]any{
		"slug": "uictr",
		"name": "UI Contract",
	})
	if code != http.StatusCreated {
		t.Fatalf("adopt project status = %d (%s)", code, body)
	}
	code, body = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", token, "project:uictr/agent", "", map[string]any{
		"project": "uictr",
		"kind":    "task",
		"title":   "Frame contract ticket",
		"body":    "Create an event for the SSE frame contract.",
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket status = %d (%s)", code, body)
	}

	reader := bufio.NewReader(resp.Body)
	var event, data string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("reading /ui/events: %v (last event=%q)", err, event)
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		case line == "" && event == "change":
			var frame struct {
				Type      string `json:"type"`
				TicketID  string `json:"ticket_id"`
				DisplayID string `json:"display_id"`
			}
			if err := json.Unmarshal([]byte(data), &frame); err != nil {
				t.Fatalf("change frame data is not JSON: %v (%q)", err, data)
			}
			if frame.TicketID == "" {
				// project.adopted and other non-ticket events carry no ticket identity; keep reading.
				event, data = "", ""
				continue
			}
			if frame.Type == "" || frame.DisplayID == "" {
				t.Fatalf("change frame missing fields: %+v", frame)
			}
			if !strings.HasPrefix(frame.DisplayID, "UICTR-") {
				t.Errorf("display_id = %q, want UICTR-<n>", frame.DisplayID)
			}
			return
		default:
			if line == "" {
				event, data = "", ""
			}
		}
	}
}

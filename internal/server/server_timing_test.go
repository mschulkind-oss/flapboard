package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) Bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.buf.Bytes()...)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *syncBuffer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf.Reset()
}

func newPerfTestHub(t *testing.T) (*hub.Hub, model.Ticket) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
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

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "tillr", DisplayName: "Tillr", Actor: "tester"}); err != nil {
		t.Fatalf("AdoptProject: %v", err)
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "tillr",
		Title:   "Server timing check",
		Kind:    "bug",
		Actor:   "tester",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if _, _, _, err := h.AddComment(tk.ID, hub.AddCommentInput{Body: "first comment", Actor: "tester"}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	return h, tk
}

func assertServerTimingHeader(t *testing.T, hdr string) {
	t.Helper()
	if hdr == "" {
		t.Fatal("missing Server-Timing header")
	}
	for _, metric := range []string{"db;dur=", "render;dur=", "total;dur="} {
		if !strings.Contains(hdr, metric) {
			t.Fatalf("Server-Timing %q missing %q", hdr, metric)
		}
	}
}

func decodeWebPerfRecords(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("unmarshal log line %q: %v", line, err)
		}
		if rec["msg"] == "web.perf" {
			out = append(out, rec)
		}
	}
	return out
}

func assertWebPerfFields(t *testing.T, rec map[string]any, wantRoute string) {
	t.Helper()
	if rec["route"] != wantRoute {
		t.Fatalf("route = %v, want %q", rec["route"], wantRoute)
	}
	for _, key := range []string{
		"query",
		"db_counts_ms",
		"db_list_ms",
		"db_flow_ms",
		"db_projects_ms",
		"render_ms",
		"total_ms",
		"rows",
		"bytes",
	} {
		if _, ok := rec[key]; !ok {
			t.Fatalf("web.perf record missing %q: %v", key, rec)
		}
	}
	if b, ok := rec["bytes"].(float64); !ok || b <= 0 {
		t.Fatalf("bytes = %v, want > 0", rec["bytes"])
	}
}

func TestWebServerTimingHeaders(t *testing.T) {
	h, tk := newPerfTestHub(t)
	srv, err := New(h, Options{HeartbeatInterval: 5 * time.Second})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := ts.Client().Get(ts.URL + "/v1/ui/board")
	if err != nil {
		t.Fatalf("GET /v1/ui/board: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/ui/board status = %d, want 200", resp.StatusCode)
	}
	assertServerTimingHeader(t, resp.Header.Get("Server-Timing"))

	resp, err = ts.Client().Get(ts.URL + "/v1/ui/tickets/" + tk.ID)
	if err != nil {
		t.Fatalf("GET /v1/ui/tickets/%s: %v", tk.ID, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/ui/tickets/%s status = %d, want 200", tk.ID, resp.StatusCode)
	}
	assertServerTimingHeader(t, resp.Header.Get("Server-Timing"))
}

func TestWebPerfLoggingVerboseAndSlow(t *testing.T) {
	h, tk := newPerfTestHub(t)

	// 1. Verbose: true logs web.perf for both routes even when fast.
	var verboseBuf syncBuffer
	verboseLogger := slog.New(slog.NewJSONHandler(&verboseBuf, nil))
	verboseSrv, err := New(h, Options{
		HeartbeatInterval: 5 * time.Second,
		Logger:            verboseLogger,
		Verbose:           true,
	})
	if err != nil {
		t.Fatalf("server.New verbose: %v", err)
	}
	tsVerbose := httptest.NewServer(verboseSrv.Handler())
	defer tsVerbose.Close()

	var bodyLens []int
	for _, path := range []string{"/v1/ui/board?project=tillr&status=open", "/v1/ui/tickets/" + tk.ID} {
		resp, err := tsVerbose.Client().Get(tsVerbose.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		assertServerTimingHeader(t, resp.Header.Get("Server-Timing"))
		bodyLens = append(bodyLens, len(body))
	}

	recs := decodeWebPerfRecords(t, verboseBuf.Bytes())
	if len(recs) != 2 {
		t.Fatalf("verbose web.perf count = %d, want 2 (%s)", len(recs), verboseBuf.String())
	}
	assertWebPerfFields(t, recs[0], "/")
	if recs[0]["query"] != "project=tillr&status=open" {
		t.Fatalf("query = %v, want %q", recs[0]["query"], "project=tillr&status=open")
	}
	if recs[0]["rows"] != float64(1) {
		t.Fatalf("board rows = %v, want 1", recs[0]["rows"])
	}
	if recs[0]["bytes"] != float64(bodyLens[0]) {
		t.Fatalf("board bytes = %v, want JSON body length %d", recs[0]["bytes"], bodyLens[0])
	}
	assertWebPerfFields(t, recs[1], "/tickets/{id}")
	if recs[1]["bytes"] != float64(bodyLens[1]) {
		t.Fatalf("ticket bytes = %v, want JSON body length %d", recs[1]["bytes"], bodyLens[1])
	}
	if recs[1]["rows"] != float64(1) {
		t.Fatalf("ticket comment rows = %v, want 1", recs[1]["rows"])
	}

	// 2. Verbose: false does not log web.perf when under slowThreshold.
	var quietBuf syncBuffer
	quietLogger := slog.New(slog.NewJSONHandler(&quietBuf, nil))
	quietSrv, err := New(h, Options{
		HeartbeatInterval: 5 * time.Second,
		Logger:            quietLogger,
		Verbose:           false,
	})
	if err != nil {
		t.Fatalf("server.New quiet: %v", err)
	}
	// Use a generous threshold so parallel -race test load never causes a spurious slow log.
	quietSrv.slowThreshold = 5 * time.Second
	tsQuiet := httptest.NewServer(quietSrv.Handler())
	defer tsQuiet.Close()

	for _, path := range []string{"/v1/ui/board", "/v1/ui/tickets/" + tk.ID} {
		resp, err := tsQuiet.Client().Get(tsQuiet.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
	}
	if recs := decodeWebPerfRecords(t, quietBuf.Bytes()); len(recs) != 0 {
		t.Fatalf("quiet fast web.perf count = %d, want 0", len(recs))
	}

	// 3. Verbose: false DOES log web.perf when total > slowThreshold.
	quietBuf.Reset()
	quietSrv.slowThreshold = 0
	for _, path := range []string{"/v1/ui/board", "/v1/ui/tickets/" + tk.ID} {
		resp, err := tsQuiet.Client().Get(tsQuiet.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
	}
	slowRecs := decodeWebPerfRecords(t, quietBuf.Bytes())
	if len(slowRecs) != 2 {
		t.Fatalf("slow web.perf count = %d, want 2 (%s)", len(slowRecs), quietBuf.String())
	}
	assertWebPerfFields(t, slowRecs[0], "/")
	assertWebPerfFields(t, slowRecs[1], "/tickets/{id}")
}

func TestWebSurveysServerTimingHeader(t *testing.T) {
	h, _ := newPerfTestHub(t)
	srv, err := New(h, Options{HeartbeatInterval: 5 * time.Second})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/ui/surveys", nil)
	req.Host = "127.0.0.1"
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/ui/surveys status = %d, want 200", rec.Code)
	}
	assertServerTimingHeader(t, rec.Header().Get("Server-Timing"))
}

package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

const (
	scaleProjectCount = 20
	scaleTicketCount  = 1000
	scaleCommentCount = 3000
)

func writeTicketMD(tb testing.TB, path string, tk model.Ticket, body string) {
	tb.Helper()
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "---\nid: %s\nslug: %s\nproject: %s\nkind: %s\nstatus: %s\ntitle: %q\npriority: %s\nreporter: %s\ncreated_at: %s\nupdated_at: %s\n---\n\n%s\n",
		tk.ID, tk.Slug, tk.Project, tk.Kind, tk.Status, tk.Title, tk.Priority, tk.Reporter,
		tk.CreatedAt.Format(time.RFC3339), tk.UpdatedAt.Format(time.RFC3339), body)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		tb.Fatalf("os.WriteFile(%s): %v", path, err)
	}
}

func writeCommentMD(tb testing.TB, path string, cm model.Comment, body string) {
	tb.Helper()
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "---\nid: %s\nticket_id: %s\nauthor: %s\ncreated_at: %s\n---\n\n%s\n",
		cm.ID, cm.TicketID, cm.Author, cm.CreatedAt.Format(time.RFC3339), body)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		tb.Fatalf("os.WriteFile(%s): %v", path, err)
	}
}

func seedLargeHub(tb testing.TB) (*Server, model.Ticket) {
	tb.Helper()

	dir := tb.TempDir()
	cfg := &config.Config{
		StoreDir:     filepath.Join(dir, "store"),
		DBPath:       filepath.Join(dir, "flapboard.db"),
		AllowedHosts: []string{"example.com"},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		tb.Fatalf("NewMarkdownStore: %v", err)
	}

	baseTime := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	projects := make([]string, scaleProjectCount)
	projSeqs := make(map[string]int, scaleProjectCount)
	for i := 0; i < scaleProjectCount; i++ {
		slug := fmt.Sprintf("proj%02d", i+1)
		projects[i] = slug
		projDir := filepath.Join(cfg.StoreDir, slug)
		if err := os.MkdirAll(projDir, 0o755); err != nil {
			tb.Fatalf("MkdirAll(%s): %v", projDir, err)
		}
		proj := model.Project{
			Slug:        slug,
			DisplayName: fmt.Sprintf("Project %02d", i+1),
			IDPrefix:    model.ProjectPrefix(slug),
			CreatedAt:   baseTime,
			UpdatedAt:   baseTime,
		}
		raw, err := yaml.Marshal(proj)
		if err != nil {
			tb.Fatalf("yaml.Marshal(project %s): %v", slug, err)
		}
		if err := os.WriteFile(filepath.Join(projDir, "project.yaml"), raw, 0o644); err != nil {
			tb.Fatalf("WriteFile(project.yaml): %v", err)
		}
	}

	kinds := []string{"bug", "feature", "idea", "question", "task", "discussion"}
	priorities := model.ValidPriorities

	var sampleTicket model.Ticket
	commentsPerTicket := scaleCommentCount / scaleTicketCount
	extraComments := scaleCommentCount % scaleTicketCount

	for i := 0; i < scaleTicketCount; i++ {
		proj := projects[i%scaleProjectCount]
		projSeqs[proj]++
		seq := projSeqs[proj]
		id := model.FormatTicketID(proj, seq)

		title := fmt.Sprintf("Ticket %04d status check", i+1)
		body := fmt.Sprintf("Detailed description for ticket %04d in %s.", i+1, proj)
		if i%10 == 0 {
			title = fmt.Sprintf("Ticket %04d latency spike investigation", i+1)
			body = fmt.Sprintf("Investigate p99 latency regression on %s endpoint (%04d).", proj, i+1)
		}
		slug := model.Slugify(title)
		createdAt := baseTime.Add(time.Duration(i) * time.Minute)
		updatedAt := createdAt.Add(30 * time.Second)

		tk := model.Ticket{
			ID:        id,
			Slug:      slug,
			Project:   proj,
			Kind:      kinds[i%len(kinds)],
			Status:    "open",
			Title:     title,
			Priority:  priorities[i%len(priorities)],
			Reporter:  "seeder",
			CreatedAt: createdAt,
			UpdatedAt: updatedAt,
		}

		ticketDir := filepath.Join(cfg.StoreDir, proj, id+"-"+slug)
		commentsDir := filepath.Join(ticketDir, "comments")
		if err := os.MkdirAll(commentsDir, 0o755); err != nil {
			tb.Fatalf("MkdirAll(%s): %v", commentsDir, err)
		}
		writeTicketMD(tb, filepath.Join(ticketDir, "ticket.md"), tk, body)

		if i == 0 {
			sampleTicket = tk
		}

		nComments := commentsPerTicket
		if i < extraComments {
			nComments++
		}
		for c := 0; c < nComments; c++ {
			cid := fmt.Sprintf("c%d", c+1)
			cTime := createdAt.Add(time.Duration(c+1) * time.Second)
			cm := model.Comment{
				ID:        cid,
				TicketID:  id,
				Author:    "seeder",
				CreatedAt: cTime,
			}
			cFile := fmt.Sprintf("%s-%04d.md", cTime.Format("20060102T150405Z"), c+1)
			cBody := fmt.Sprintf("Comment %d on %s: verifying scale behavior.", c+1, id)
			writeCommentMD(tb, filepath.Join(commentsDir, cFile), cm, cBody)
		}
	}

	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		tb.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		tb.Fatalf("hub.New: %v", err)
	}
	tb.Cleanup(func() { _ = h.Close() })

	if _, count, err := h.Reindex(); err != nil {
		tb.Fatalf("Reindex: %v", err)
	} else if count != scaleTicketCount {
		tb.Fatalf("Reindex ticket count = %d, want %d", count, scaleTicketCount)
	}

	srv, err := New(h, Options{HeartbeatInterval: 5 * time.Second, GitHubRunner: fakeServerGHRunner{fn: func(args ...string) ([]byte, error) { return nil, fmt.Errorf("gh not available in perf test") }}})
	if err != nil {
		tb.Fatalf("server.New: %v", err)
	}

	return srv, sampleTicket
}

// TestWebScale1000Tickets verifies HTTP 200, Server-Timing headers, and scaleLatencyBudget
// (<250ms under !race; <1500ms under -race) across key Web UI routes on a 20-project, 1,000-ticket, 3,000-comment hub.
func TestWebScale1000Tickets(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 1,000-ticket scale test in -short mode")
	}
	srv, sampleTicket := seedLargeHub(t)
	handler := srv.Handler()

	latencyBudget := scaleLatencyBudget

	// Warm up template compilation and SQLite page cache before measuring latency budgets.
	for _, warmupPath := range []string{"/v1/ui/board", "/v1/ui/board?q=latency", "/v1/ui/tickets/" + sampleTicket.ID} {
		req := httptest.NewRequest(http.MethodGet, warmupPath, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("warmup GET %s status = %d", warmupPath, rec.Code)
		}
	}

	cases := []struct {
		name  string
		path  string
		check func(t *testing.T, body []byte)
	}{
		{
			name: "board_all",
			path: "/v1/ui/board",
			check: func(t *testing.T, body []byte) {
				var v struct {
					SelectedProj string `json:"SelectedProj"`
					Tickets      []any  `json:"Tickets"`
				}
				if err := json.Unmarshal(body, &v); err != nil {
					t.Fatalf("decode board_all JSON: %v", err)
				}
				if v.SelectedProj != "" || len(v.Tickets) == 0 {
					t.Fatalf("board_all SelectedProj=%q len(Tickets)=%d, want empty project and non-empty tickets", v.SelectedProj, len(v.Tickets))
				}
			},
		},
		{
			name: "board_project",
			path: "/v1/ui/board?project=proj01",
			check: func(t *testing.T, body []byte) {
				var v struct {
					SelectedProj string `json:"SelectedProj"`
					Tickets      []struct {
						Ticket struct {
							Project string `json:"project"`
						} `json:"Ticket"`
					} `json:"Tickets"`
				}
				if err := json.Unmarshal(body, &v); err != nil {
					t.Fatalf("decode board_project JSON: %v", err)
				}
				if v.SelectedProj != "proj01" || len(v.Tickets) == 0 || v.Tickets[0].Ticket.Project != "proj01" {
					t.Fatalf("board_project SelectedProj=%q len(Tickets)=%d, want proj01 rows", v.SelectedProj, len(v.Tickets))
				}
			},
		},
		{
			name: "board_search",
			path: "/v1/ui/board?q=latency",
			check: func(t *testing.T, body []byte) {
				var v struct {
					Query   string `json:"Query"`
					Tickets []any  `json:"Tickets"`
				}
				if err := json.Unmarshal(body, &v); err != nil {
					t.Fatalf("decode board_search JSON: %v", err)
				}
				if v.Query != "latency" || len(v.Tickets) == 0 {
					t.Fatalf("board_search Query=%q len(Tickets)=%d, want latency matches", v.Query, len(v.Tickets))
				}
			},
		},
		{
			name: "ticket_detail",
			path: "/v1/ui/tickets/" + sampleTicket.ID,
			check: func(t *testing.T, body []byte) {
				var v struct {
					Ticket struct {
						ID string `json:"id"`
					} `json:"Ticket"`
				}
				if err := json.Unmarshal(body, &v); err != nil {
					t.Fatalf("decode ticket_detail JSON: %v", err)
				}
				if v.Ticket.ID != sampleTicket.ID {
					t.Fatalf("ticket_detail Ticket.ID=%q, want %q", v.Ticket.ID, sampleTicket.ID)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runtime.GC()
			const attempts = 3
			var best time.Duration
			var lastHdr string
			var lastBytes int

			for attempt := 0; attempt < attempts; attempt++ {
				req := httptest.NewRequest(http.MethodGet, tc.path, nil)
				rec := httptest.NewRecorder()

				start := time.Now()
				handler.ServeHTTP(rec, req)
				elapsed := time.Since(start)

				if rec.Code != http.StatusOK {
					t.Fatalf("GET %s status = %d, want 200 (body=%q)", tc.path, rec.Code, rec.Body.String())
				}

				hdr := rec.Header().Get("Server-Timing")
				if hdr == "" {
					t.Fatalf("GET %s missing Server-Timing header", tc.path)
				}
				for _, metric := range []string{"db;dur=", "render;dur=", "total;dur="} {
					if !strings.Contains(hdr, metric) {
						t.Fatalf("GET %s Server-Timing %q missing %q", tc.path, hdr, metric)
					}
				}

				tc.check(t, rec.Body.Bytes())

				if attempt == 0 || elapsed < best {
					best = elapsed
				}
				lastHdr = hdr
				lastBytes = rec.Body.Len()
			}

			if best >= latencyBudget {
				t.Fatalf("GET %s best of %d took %v, exceeds %v budget (Server-Timing: %s)", tc.path, attempts, best, latencyBudget, lastHdr)
			}

			t.Logf("GET %s: best=%v (%s, %d bytes)", tc.path, best, lastHdr, lastBytes)
		})
	}
}

// BenchmarkWebBoard1000Tickets benchmarks GET / on a 1,000-ticket, 3,000-comment hub.
func BenchmarkWebBoard1000Tickets(b *testing.B) {
	srv, _ := seedLargeHub(b)
	handler := srv.Handler()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/v1/ui/board", nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("GET /v1/ui/board status = %d", rec.Code)
		}
	}
}

// BenchmarkWebTicketDetail benchmarks GET /v1/ui/tickets/<id> on a 1,000-ticket, 3,000-comment hub.
func BenchmarkWebTicketDetail(b *testing.B) {
	srv, sampleTicket := seedLargeHub(b)
	handler := srv.Handler()
	path := "/v1/ui/tickets/" + sampleTicket.ID

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			b.Fatalf("GET %s status = %d", path, rec.Code)
		}
	}
}

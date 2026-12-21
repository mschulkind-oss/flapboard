package cli

import (
	"bytes"
	"encoding/json"
	"io"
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
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// fakeUpdateHub records requests and answers /changes with the configured mode.
type fakeUpdateHub struct {
	mu       sync.Mutex
	calls    []string
	bodies   []map[string]any
	changes  string // "ok", "plain404", "json404"
	failPost bool
}

func (f *fakeUpdateHub) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.bodies = append(f.bodies, m)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/changes"):
			switch f.changes {
			case "plain404":
				http.NotFound(w, r)
			case "json404":
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"code":"not_found","error":"ticket not found"}`))
			default:
				_, _ = w.Write([]byte(`{"display_id":"P-1","status":"in_progress","comment_id":"c1"}`))
			}
		case strings.HasSuffix(r.URL.Path, "/comments"):
			if f.failPost {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"code":"comment_failed","error":"nope"}`))
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"c1"}`))
		default:
			_, _ = w.Write([]byte(`{"display_id":"P-1","status":"in_progress"}`))
		}
	})
}

func runUpdate(t *testing.T, f *fakeUpdateHub, args ...string) (int, string, string) {
	t.Helper()
	ts := httptest.NewServer(f.handler())
	defer ts.Close()
	var out, errb bytes.Buffer
	full := append([]string{"update", "P-1"}, args...)
	full = append(full, "--url", ts.URL, "--token", "tok", "--as", "p/agent")
	rc := Run(full, strings.NewReader("   \n"), &out, &errb)
	return rc, out.String(), errb.String()
}

func TestUpdateCompositeSendsOneChangesRequest(t *testing.T) {
	for _, args := range [][]string{
		{"--status", "in_progress", "--comment", "starting"},
		{"--priority", "high", "--comment", "bump"},
	} {
		f := &fakeUpdateHub{}
		rc, out, errOut := runUpdate(t, f, append(args, "--json")...)
		if rc != 0 {
			t.Fatalf("%v: rc=%d err=%s", args, rc, errOut)
		}
		if len(f.calls) != 1 || f.calls[0] != "POST /v1/tickets/P-1/changes" {
			t.Fatalf("%v: calls = %v", args, f.calls)
		}
		if f.bodies[0]["comment"] == nil {
			t.Fatalf("comment missing from body: %v", f.bodies[0])
		}
		if !strings.Contains(out, `"comment_id"`) {
			t.Fatalf("--json lost comment_id: %s", out)
		}
	}
}

func TestUpdateCommentOnlyAndBlankCommentKeepTodaysPath(t *testing.T) {
	f := &fakeUpdateHub{}
	if rc, _, e := runUpdate(t, f, "--comment", "note"); rc != 0 {
		t.Fatal(e)
	}
	if strings.Join(f.calls, ",") != "POST /v1/tickets/P-1/comments,PATCH /v1/tickets/P-1" {
		t.Fatalf("comment-only calls = %v", f.calls)
	}

	f = &fakeUpdateHub{}
	if rc, _, e := runUpdate(t, f, "--status", "in_progress", "--comment", "   "); rc != 0 {
		t.Fatal(e)
	}
	if strings.Join(f.calls, ",") != "PATCH /v1/tickets/P-1" {
		t.Fatalf("blank comment calls = %v", f.calls)
	}

	f = &fakeUpdateHub{}
	if rc, _, e := runUpdate(t, f, "--status", "in_progress", "--comment-file", "-"); rc != 0 {
		t.Fatal(e)
	}
	if strings.Join(f.calls, ",") != "PATCH /v1/tickets/P-1" {
		t.Fatalf("whitespace comment-file calls = %v", f.calls)
	}
}

func TestUpdateCompositeFallsBackOnPlain404(t *testing.T) {
	f := &fakeUpdateHub{changes: "plain404"}
	rc, _, errOut := runUpdate(t, f, "--status", "in_progress", "--comment", "x")
	if rc != 0 {
		t.Fatalf("rc=%d err=%s", rc, errOut)
	}
	want := "POST /v1/tickets/P-1/changes,POST /v1/tickets/P-1/comments,PATCH /v1/tickets/P-1"
	if strings.Join(f.calls, ",") != want {
		t.Fatalf("calls = %v", f.calls)
	}
	if !strings.Contains(errOut, "does not support composite updates") {
		t.Fatalf("missing stderr note: %q", errOut)
	}

	// A failed comment in the fallback skips the PATCH.
	f = &fakeUpdateHub{changes: "plain404", failPost: true}
	if rc, _, _ := runUpdate(t, f, "--status", "in_progress", "--comment", "x"); rc == 0 {
		t.Fatal("want failure")
	}
	if strings.Join(f.calls, ",") != "POST /v1/tickets/P-1/changes,POST /v1/tickets/P-1/comments" {
		t.Fatalf("calls = %v", f.calls)
	}

	// A structured 404 is a real error, not version skew.
	f = &fakeUpdateHub{changes: "json404"}
	if rc, _, _ := runUpdate(t, f, "--status", "in_progress", "--comment", "x"); rc == 0 {
		t.Fatal("want failure on structured 404")
	}
	if len(f.calls) != 1 {
		t.Fatalf("structured 404 fell back: %v", f.calls)
	}
}

func sseEvent(seq int64, typ, batchID string, more bool) string {
	ev := map[string]any{"epoch": "E", "seq": seq, "type": typ, "actor": "p/agent", "payload": map[string]any{}}
	if batchID != "" {
		ev["payload"] = map[string]any{"batch": map[string]any{"id": batchID, "index": 0, "size": 2}}
	}
	if more {
		ev["batch_more"] = true
	}
	b, _ := json.Marshal(ev)
	return "id: E:" + itoa64(seq) + "\nevent: " + typ + "\ndata: " + string(b) + "\n\n"
}

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func consumeOnce(t *testing.T, stream string, batch *watchBatch, excluded map[string]struct{}) (string, string, bool) {
	t.Helper()
	var out bytes.Buffer
	cursor := ""
	printed := false
	if _, err := consumeSSEStreamBatch(strings.NewReader(stream), watchRender{asJSON: true}, true, excluded, &cursor, &printed, &out, nil, batch); err != nil {
		t.Fatal(err)
	}
	return out.String(), cursor, printed
}

func TestWatchOnceBatchPrintsBothEvents(t *testing.T) {
	b := &watchBatch{}
	out, cursor, _ := consumeOnce(t, sseEvent(5, "comment.created", "T:c1", true)+sseEvent(6, "ticket.status_changed", "T:c1", false)+sseEvent(7, "comment.created", "", false), b, nil)
	if strings.Count(out, "\n") != 2 || cursor != "E:6" || b.open != "" {
		t.Fatalf("out=%q cursor=%q open=%q", out, cursor, b.open)
	}

	// Without batch_more, today's rule: exit after the first event.
	b = &watchBatch{}
	out, _, _ = consumeOnce(t, sseEvent(5, "comment.created", "", false)+sseEvent(6, "comment.created", "", false), b, nil)
	if strings.Count(out, "\n") != 1 {
		t.Fatalf("out=%q", out)
	}
}

func TestWatchOnceBatchClosers(t *testing.T) {
	// A keepalive closes an open batch.
	b := &watchBatch{}
	out, _, _ := consumeOnce(t, sseEvent(5, "comment.created", "T:c1", true)+": keepalive\n\n"+sseEvent(9, "comment.created", "", false), b, nil)
	if strings.Count(out, "\n") != 1 || b.open != "" {
		t.Fatalf("out=%q", out)
	}
	// Another event closes it unprinted and does not advance the cursor.
	b = &watchBatch{}
	out, cursor, _ := consumeOnce(t, sseEvent(5, "comment.created", "T:c1", true)+sseEvent(9, "comment.created", "", false), b, nil)
	if strings.Count(out, "\n") != 1 || cursor != "E:5" {
		t.Fatalf("out=%q cursor=%q", out, cursor)
	}
	// A resync frame while open follows today's rule.
	b = &watchBatch{}
	out, cursor, _ = consumeOnce(t, sseEvent(5, "comment.created", "T:c1", true)+"event: resync_required\ndata: {\"epoch\":\"F\",\"head_seq\":3}\n\n"+sseEvent(6, "ticket.status_changed", "T:c1", false), b, nil)
	if strings.Count(out, "\n") != 2 || cursor != "F:3" || strings.Contains(out, "status_changed") {
		t.Fatalf("out=%q cursor=%q", out, cursor)
	}
	// A stream end leaves the batch open for the reconnect, which finishes it.
	b = &watchBatch{}
	_, cursor, printed := consumeOnce(t, sseEvent(5, "comment.created", "T:c1", true), b, nil)
	if b.open != "T:c1" || !printed || cursor != "E:5" {
		t.Fatalf("open=%q printed=%v cursor=%q", b.open, printed, cursor)
	}
	out, _, _ = consumeOnce(t, sseEvent(6, "ticket.status_changed", "T:c1", false)+sseEvent(7, "comment.created", "", false), b, nil)
	if strings.Count(out, "\n") != 1 || b.open != "" {
		t.Fatalf("reconnect out=%q", out)
	}
}

func TestWatchOnceExcludedBatchEvents(t *testing.T) {
	ex := map[string]struct{}{"p/agent": {}}
	// An excluded first event opens no batch: the run keeps reading past a keepalive.
	b := &watchBatch{}
	stream := sseEvent(5, "comment.created", "T:c1", true) + ": keepalive\n\n"
	out, _, printed := consumeOnce(t, stream, b, ex)
	if out != "" || printed || b.open != "" {
		t.Fatalf("out=%q printed=%v open=%q", out, printed, b.open)
	}
}

// End to end: a real hub, `flapboard update --status --comment`, and a
// `watch --once --json` that receives both events in one run, live and resumed.
func TestUpdateCompositeOneWatchWakeIntegration(t *testing.T) {
	t.Setenv("FLAPBOARD_URL", "")
	dir := t.TempDir()
	token := "fb_test_secret_token"
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: token}},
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
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	srv, err := server.New(h, server.Options{HeartbeatInterval: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	for _, p := range []string{"proj", "watcher"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: p, DisplayName: p}); err != nil {
			t.Fatal(err)
		}
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "proj", Kind: "bug", Title: "Wake once", Actor: "proj/agent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.UpdateTicket(tk.ID, hub.UpdateTicketInput{AddWatchers: []string{"project:watcher"}, Actor: "proj/agent"}); err != nil {
		t.Fatal(err)
	}
	head, _ := h.Index().HeadSeq()
	cursor := h.Epoch() + ":" + itoa64(head)

	watch := func(extra ...string) chan string {
		done := make(chan string, 1)
		go func() {
			var out, errb bytes.Buffer
			args := append([]string{"watch", "--for", "watcher", "--once", "--json", "--skip-pending", "--url", ts.URL, "--token", token}, extra...)
			Run(args, strings.NewReader(""), &out, &errb)
			done <- out.String()
		}()
		return done
	}
	live := watch("--since", cursor)
	time.Sleep(300 * time.Millisecond)

	var out, errb bytes.Buffer
	if rc := Run([]string{"update", tk.ID, "--status", "in_progress", "--comment", "starting", "--as", "proj/agent", "--url", ts.URL, "--token", token}, strings.NewReader(""), &out, &errb); rc != 0 {
		t.Fatalf("update rc=%d err=%s", rc, errb.String())
	}

	check := func(name string, ch chan string) {
		t.Helper()
		select {
		case got := <-ch:
			lines := strings.Split(strings.TrimSpace(got), "\n")
			// Actionable default: the informational in_progress hop wakes no pure watcher; the comment still does.
			if len(lines) != 1 || !strings.Contains(lines[0], "comment.created") {
				t.Fatalf("%s watch printed %q", name, got)
			}
		case <-time.After(15 * time.Second):
			t.Fatalf("%s watch did not exit", name)
		}
	}
	check("live", live)
	check("resumed", watch("--since", cursor))
}

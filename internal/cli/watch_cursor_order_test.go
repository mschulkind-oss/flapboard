package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// fakeAttentionHub serves GET /v1/attention with fixed items. Like the real daemon, it keeps only
// items with LatestSeq > after_seq when after_seq is sent, dropping seq-0 items in that case.
func fakeAttentionHub(t *testing.T, epoch string, items []model.AttentionItem) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/attention" {
			http.NotFound(w, r)
			return
		}
		out := []model.AttentionItem{}
		raw := r.URL.Query().Get("after_seq")
		after, hasAfter := int64(0), raw != ""
		if hasAfter {
			if i := strings.LastIndex(raw, ":"); i >= 0 {
				raw = raw[i+1:]
			}
			after, _ = strconv.ParseInt(raw, 10, 64)
		}
		for _, it := range items {
			if !hasAfter || it.LatestSeq > after {
				out = append(out, it)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": out, "epoch": epoch})
	}))
	t.Cleanup(ts.Close)
	return ts
}

func runCursorOnce(t *testing.T, baseURL, path string) []watchedEvent {
	t.Helper()
	cur, err := loadWatchCursor(path, true)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	cfg := watchConfig{
		client:      &apiClient{baseURL: baseURL, http: &http.Client{}},
		forProjects: []string{"tillr"},
		query:       url.Values{},
		once:        true,
		asJSON:      true,
		stderr:      io.Discard,
		cursor:      cur,
	}
	if cur.state.Epoch != "" || cur.state.Seq > 0 {
		cfg.afterEpoch, cfg.afterSeq, cfg.hasAfterSeq = cur.state.Epoch, cur.state.Seq, true
		cfg.cursorResumed = true
	}
	if err := watchStream(context.Background(), cfg, &out); err != nil {
		t.Fatalf("watchStream: %v", err)
	}
	var evs []watchedEvent
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		evs = append(evs, parseWatchedEvent(t, line))
	}
	return evs
}

// TestWatchCursorEmitsBatchInSeqOrderWithoutSkipping: the server orders attention by reason and
// waiting time, not seq, so a batch 9-then-7 above a saved cursor of 5 must emit both in ascending order.
func TestWatchCursorEmitsBatchInSeqOrderWithoutSkipping(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	if err := (&watchCursor{path: path, state: watchCursorState{Epoch: "e1", Seq: 5, SeenZeroSeq: []string{}}}).write(); err != nil {
		t.Fatal(err)
	}
	ts := fakeAttentionHub(t, "e1", []model.AttentionItem{
		{TicketID: "TILLR-9", Reason: "targeted_ticket", LatestSeq: 9},
		{TicketID: "TILLR-7", Reason: "targeted_ticket", LatestSeq: 7},
	})
	evs := runCursorOnce(t, ts.URL, path)
	if len(evs) != 2 || evs[0].Seq != 7 || evs[1].Seq != 9 {
		t.Fatalf("emitted %+v, want seq 7 then 9", evs)
	}
	if st := readWatchState(t, path); st.Seq != 5 || st.SeenPending["TILLR-7:targeted_ticket"] != 7 || st.SeenPending["TILLR-9:targeted_ticket"] != 9 {
		t.Fatalf("persisted state = %+v, want seq=5 and seen_pending 7,9", st)
	}
}

// TestWatchCursorPendingSnapshotDoesNotSkipUnseenSSEEvent: emitting a pending snapshot at seq 7 must
// not advance the SSE stream cursor past an unprocessed matching SSE event at seq 6.
func TestWatchCursorPendingSnapshotDoesNotSkipUnseenSSEEvent(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	if err := (&watchCursor{path: path, state: watchCursorState{Epoch: "e1", Seq: 5, SeenZeroSeq: []string{}}}).write(); err != nil {
		t.Fatal(err)
	}
	var seenSince string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/attention":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"epoch": "e1",
				"items": []model.AttentionItem{{TicketID: "TILLR-7", Reason: "targeted_ticket", LatestSeq: 7}},
			})
		case "/v1/events":
			seenSince = r.URL.Query().Get("since")
			w.Header().Set("Content-Type", "text/event-stream")
			ev, _ := json.Marshal(model.Event{Epoch: "e1", Seq: 6, Type: "ticket.updated", TicketID: "TILLR-6", DisplayID: "TILLR-6"})
			_, _ = fmt.Fprintf(w, "id: e1:6\nevent: message\ndata: %s\n\n", ev)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	runOnce := func() []watchedEvent {
		cur, err := loadWatchCursor(path, true)
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		cfg := watchConfig{
			client:      &apiClient{baseURL: ts.URL, http: &http.Client{}},
			forProjects: []string{"tillr"},
			query:       url.Values{},
			once:        true,
			asJSON:      true,
			stderr:      io.Discard,
			cursor:      cur,
			since:       cur.sinceCursor(),
		}
		if cur.state.Epoch != "" || cur.state.Seq > 0 {
			cfg.afterEpoch, cfg.afterSeq, cfg.hasAfterSeq = cur.state.Epoch, cur.state.Seq, true
			cfg.cursorResumed = true
		}
		if err := watchStream(context.Background(), cfg, &out); err != nil {
			t.Fatalf("watchStream: %v", err)
		}
		var evs []watchedEvent
		for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			if line != "" {
				evs = append(evs, parseWatchedEvent(t, line))
			}
		}
		return evs
	}

	first := runOnce()
	if len(first) != 1 || first[0].TicketID != "TILLR-7" || first[0].Seq != 7 {
		t.Fatalf("first run = %+v, want pending TILLR-7 seq 7", first)
	}
	if st := readWatchState(t, path); st.Seq != 5 {
		t.Fatalf("after pending snapshot, SSE seq = %d, want 5", st.Seq)
	}

	second := runOnce()
	if seenSince != "e1:5" {
		t.Fatalf("second run requested since=%q, want e1:5", seenSince)
	}
	if len(second) != 1 || second[0].TicketID != "TILLR-6" || second[0].Seq != 6 {
		t.Fatalf("second run = %+v, want SSE TILLR-6 seq 6", second)
	}
	if st := readWatchState(t, path); st.Seq != 6 {
		t.Fatalf("after SSE seq 6, SSE seq = %d, want 6", st.Seq)
	}
}

// TestWatchCursorSameEpochChangeBetweenAttentionReads: when a ticket is acknowledged or updated
// between the filtered and unfiltered attention reads in the same epoch, the later unfiltered
// response is authoritative (no stale acked item, no duplicate old seq).
func TestWatchCursorSameEpochChangeBetweenAttentionReads(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	if err := (&watchCursor{path: path, state: watchCursorState{Epoch: "e1", Seq: 5, SeenZeroSeq: []string{}}}).write(); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/attention" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("after_seq") != "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"epoch": "e1",
				"items": []model.AttentionItem{
					{TicketID: "TILLR-7", Reason: "targeted_ticket", LatestSeq: 7},
					{TicketID: "TILLR-8", Reason: "targeted_ticket", LatestSeq: 8},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"epoch": "e1",
			"items": []model.AttentionItem{
				{TicketID: "TILLR-8", Reason: "targeted_ticket", LatestSeq: 9},
			},
		})
	}))
	defer ts.Close()

	evs := runCursorOnce(t, ts.URL, path)
	if len(evs) != 1 || evs[0].TicketID != "TILLR-8" || evs[0].Seq != 9 {
		t.Fatalf("emitted %+v, want only authoritative TILLR-8 seq 9", evs)
	}
}

// TestWatchCursorDeliversUnseenZeroSeqAlongsideAfterSeq: when after_seq is sent, the daemon drops
// seq-0 items, so a cursor-file watch must still deliver an unseen seq-0 item next to new seq>0 items.
func TestWatchCursorDeliversUnseenZeroSeqAlongsideAfterSeq(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	if err := (&watchCursor{path: path, state: watchCursorState{Epoch: "e1", Seq: 5, SeenZeroSeq: []string{}}}).write(); err != nil {
		t.Fatal(err)
	}
	ts := fakeAttentionHub(t, "e1", []model.AttentionItem{
		{TicketID: "TILLR-2", Reason: "targeted_ticket", LatestSeq: 0},
		{TicketID: "TILLR-8", Reason: "targeted_ticket", LatestSeq: 8},
	})
	evs := runCursorOnce(t, ts.URL, path)
	if len(evs) != 2 {
		t.Fatalf("emitted %+v, want the seq-0 item and the seq-8 item", evs)
	}
	if evs[0].TicketID != "TILLR-2" || evs[1].TicketID != "TILLR-8" {
		t.Fatalf("emitted %+v", evs)
	}
}

// failingWriter simulates stdout failing before an event is written.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, fmt.Errorf("broken pipe") }

// TestWatchCursorSSENotPersistedWhenOutputFails: progress is recorded only after the event is written,
// so a failed write must not advance the saved sequence past an event that was never emitted.
func TestWatchCursorSSENotPersistedWhenOutputFails(t *testing.T) {
	t.Parallel()
	ev, err := json.Marshal(model.Event{Epoch: "e1", Seq: 7, Type: "ticket.created", DisplayID: "TILLR-7"})
	if err != nil {
		t.Fatal(err)
	}
	body := "id: e1:7\nevent: message\ndata: " + string(ev) + "\n\n"
	cursor := "e1:5"
	var observed []int64
	_, werr := consumeSSEStream(strings.NewReader(body), true, false, nil, &cursor, new(bool), failingWriter{},
		func(_ string, seq int64) error { observed = append(observed, seq); return nil })
	if werr == nil {
		t.Fatalf("consumeSSEStream returned no error for a failed write")
	}
	if len(observed) != 0 {
		t.Fatalf("cursor observed %v before the event was written", observed)
	}
}

func readWatchState(t *testing.T, path string) watchCursorState {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var st watchCursorState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("cursor file %q: %v", raw, err)
	}
	return st
}

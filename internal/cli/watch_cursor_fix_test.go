package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// attentionHubWithEpochs serves /v1/attention, answering the nth request with epochs[n-1] (the last epoch
// repeats). It filters by after_seq like the daemon: seq-0 items are dropped whenever after_seq is sent.
func attentionHubWithEpochs(t *testing.T, epochs []string, items []model.AttentionItem) *httptest.Server {
	t.Helper()
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		epoch := epochs[len(epochs)-1]
		if n-1 < len(epochs) {
			epoch = epochs[n-1]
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

// TestWatchCursorExplicitAfterSeqKeepsCutoff: an explicit --after-seq with --cursor-file must not
// emit seq-0 items or positive-seq items at or below the explicit cutoff.
func TestWatchCursorExplicitAfterSeqKeepsCutoff(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	ts := attentionHubWithEpochs(t, []string{"e1"}, []model.AttentionItem{
		{TicketID: "TILLR-2", Reason: "targeted_ticket", LatestSeq: 0},
		{TicketID: "TILLR-3", Reason: "targeted_ticket", LatestSeq: 2},
		{TicketID: "TILLR-4", Reason: "targeted_ticket", LatestSeq: 4},
	})
	var out, errOut bytes.Buffer
	rc := Run([]string{"watch", "--for", "tillr", "--once", "--json", "--after-seq", "e1:3", "--cursor-file", path, "--url", ts.URL, "--token", "t"}, strings.NewReader(""), &out, &errOut)
	if rc != 0 {
		t.Fatalf("rc=%d: %s", rc, errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("emitted %q, want only seq 4", out.String())
	}
	if ev := parseWatchedEvent(t, lines[0]); ev.TicketID != "TILLR-4" {
		t.Fatalf("emitted %+v, want TILLR-4", ev)
	}
}

// TestWatchCursorRejectsEpochChangeBetweenReads: when the hub rotates between the filtered and the
// unfiltered attention reads, neither list is merged against one cursor; the watch re-reads and delivers
// only the new epoch's items, and the saved cursor ends in the new epoch.
func TestWatchCursorRejectsEpochChangeBetweenReads(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	if err := os.WriteFile(path, []byte(`{"epoch":"e1","seq":5,"seen_zero_seq":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ts := attentionHubWithEpochs(t, []string{"e1", "e2"}, []model.AttentionItem{
		{TicketID: "TILLR-9", Reason: "targeted_ticket", LatestSeq: 9},
	})
	var out, errOut bytes.Buffer
	rc := Run([]string{"watch", "--for", "tillr", "--once", "--json", "--cursor-file", path, "--url", ts.URL, "--token", "t"}, strings.NewReader(""), &out, &errOut)
	if rc != 0 {
		t.Fatalf("rc=%d: %s", rc, errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("emitted %q, want exactly one item", out.String())
	}
	if ev := parseWatchedEvent(t, lines[0]); ev.TicketID != "TILLR-9" || ev.Epoch != "e2" {
		t.Fatalf("emitted %+v, want TILLR-9 in epoch e2", ev)
	}
	if st := readWatchState(t, path); st.Epoch != "e2" || st.Seq != 0 || st.SeenPending["TILLR-9:targeted_ticket"] != 9 {
		t.Fatalf("persisted %+v, want epoch e2 seq 0 seen_pending[TILLR-9:targeted_ticket]=9", st)
	}
}

// TestWatchCursorSSEResyncDoesNotPersist: a resync_required notice moves the live reconnect position
// to the hub head, but the saved delivery cursor adopts only the new epoch at seq 0. It must not jump
// to the hub head, or pending items never emitted in the new epoch would be suppressed on the next run.
func TestWatchCursorSSEResyncDoesNotPersist(t *testing.T) {
	t.Parallel()
	body := "event: resync_required\ndata: {\"epoch\":\"e2\",\"head_seq\":50}\n\n"
	cursor := "e1:5"
	var calls []int64
	var out bytes.Buffer
	_, werr := consumeSSEStream(strings.NewReader(body), true, true, nil, &cursor, new(bool), &out,
		func(_ string, seq int64) error { calls = append(calls, seq); return nil })
	if werr != nil {
		t.Fatalf("consumeSSEStream: %v", werr)
	}
	if len(calls) != 1 || calls[0] != 0 {
		t.Fatalf("resync saved-cursor observations = %v, want a single seq 0 epoch adoption", calls)
	}
	if cursor != "e2:50" {
		t.Fatalf("live reconnect cursor = %q, want e2:50", cursor)
	}
}

// TestWatchCursorSSEResyncRotationReDeliversPending: end to end, a run that saw a rotation notice
// over SSE adopts the new epoch at seq 0 (not the head), so the next run re-delivers the new
// epoch's positive-seq pending items.
func TestWatchCursorSSEResyncRotationReDeliversPending(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	if err := os.WriteFile(path, []byte(`{"epoch":"e1","seq":5,"seen_zero_seq":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cur, err := loadWatchCursor(path, true)
	if err != nil {
		t.Fatal(err)
	}
	cursor := "e1:5"
	body := "event: resync_required\ndata: {\"epoch\":\"e2\",\"head_seq\":50}\n\n"
	if _, werr := consumeSSEStream(strings.NewReader(body), true, true, nil, &cursor, new(bool), &bytes.Buffer{},
		func(epoch string, seq int64) error { cur.observe(epoch, seq); return cur.persist() }); werr != nil {
		t.Fatal(werr)
	}
	if got := readWatchState(t, path); got.Epoch != "e2" || got.Seq != 0 {
		t.Fatalf("resync left saved cursor at %+v, want epoch e2 seq 0", got)
	}
	ts := attentionHubWithEpochs(t, []string{"e2"}, []model.AttentionItem{
		{TicketID: "TILLR-9", Reason: "targeted_ticket", LatestSeq: 9},
	})
	var out, errOut bytes.Buffer
	if rc := Run([]string{"watch", "--for", "tillr", "--once", "--json", "--cursor-file", path, "--url", ts.URL, "--token", "t"}, strings.NewReader(""), &out, &errOut); rc != 0 {
		t.Fatalf("rc=%d: %s", rc, errOut.String())
	}
	if ev := parseWatchedEvent(t, strings.TrimSpace(out.String())); ev.TicketID != "TILLR-9" {
		t.Fatalf("emitted %+v, want TILLR-9", ev)
	}
}

// TestWatchCursorWriteFailureFailsOnce: an unwritable --cursor-file must not let --once report success
// without saving the delivered progress.
func TestWatchCursorWriteFailureFailsOnce(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "no-such-dir", "cursor.json")
	ts := attentionHubWithEpochs(t, []string{"e1"}, []model.AttentionItem{
		{TicketID: "TILLR-2", Reason: "targeted_ticket", LatestSeq: 2},
	})
	var out, errOut bytes.Buffer
	rc := Run([]string{"watch", "--for", "tillr", "--once", "--json", "--cursor-file", missing, "--url", ts.URL, "--token", "t"}, strings.NewReader(""), &out, &errOut)
	if rc == 0 {
		t.Fatalf("watch --once reported success with an unwritable cursor file; out=%q", out.String())
	}
	if !strings.Contains(errOut.String(), "cursor-file") {
		t.Fatalf("stderr %q does not name the cursor write failure", errOut.String())
	}
}

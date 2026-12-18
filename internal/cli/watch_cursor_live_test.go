package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// TestWatchCursorLiveOnlyRotationAdoptsNewEpoch: a live-only watch (--skip-pending, no attention
// catch-up) that streams an event from a new hub epoch must move the saved cursor to that epoch.
// Otherwise the saved epoch A cursor keeps triggering resync on every --once run after rotation.
func TestWatchCursorLiveOnlyRotationAdoptsNewEpoch(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "cursor.json")
	if err := (&watchCursor{path: path, state: watchCursorState{Epoch: "e1", Seq: 5, SeenZeroSeq: []string{}}}).write(); err != nil {
		t.Fatal(err)
	}
	ev, err := json.Marshal(model.Event{Epoch: "e2", Seq: 9, Type: "ticket.created", DisplayID: "TILLR-9"})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/events" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "id: e2:9\nevent: message\ndata: %s\n\n", ev)
	}))
	t.Cleanup(ts.Close)

	var out, errOut bytes.Buffer
	rc := Run([]string{"watch", "--for", "tillr", "--skip-pending", "--once", "--json", "--cursor-file", path, "--url", ts.URL, "--token", "t"}, strings.NewReader(""), &out, &errOut)
	if rc != 0 {
		t.Fatalf("rc=%d: %s", rc, errOut.String())
	}
	if st := readWatchState(t, path); st.Epoch != "e2" || st.Seq != 9 {
		t.Fatalf("persisted %+v, want epoch e2 seq 9", st)
	}
	// A second live-only run must now resume from e2:9 and not see a stale e1 cursor.
	cur, err := loadWatchCursor(path, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := cur.sinceCursor(); got != "e2:9" {
		t.Fatalf("resume cursor = %q, want e2:9", got)
	}
}

// TestWatchWithoutCursorFileKeepsServerOrder: ordinary watch (no --cursor-file) must keep the
// daemon's attention order rather than re-sorting by seq.
func TestWatchWithoutCursorFileKeepsServerOrder(t *testing.T) {
	t.Parallel()
	ts := fakeAttentionHub(t, "e1", []model.AttentionItem{
		{TicketID: "TILLR-9", Reason: "targeted_ticket", LatestSeq: 9},
		{TicketID: "TILLR-7", Reason: "targeted_ticket", LatestSeq: 7},
	})
	var out, errOut bytes.Buffer
	rc := Run([]string{"watch", "--for", "tillr", "--once", "--json", "--url", ts.URL, "--token", "t"}, strings.NewReader(""), &out, &errOut)
	if rc != 0 {
		t.Fatalf("rc=%d: %s", rc, errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) < 2 {
		t.Fatalf("emitted %q, want two items", out.String())
	}
	if a, b := parseWatchedEvent(t, lines[0]), parseWatchedEvent(t, lines[1]); a.TicketID != "TILLR-9" || b.TicketID != "TILLR-7" {
		t.Fatalf("order = %s then %s, want server order TILLR-9 then TILLR-7", a.TicketID, b.TicketID)
	}
}

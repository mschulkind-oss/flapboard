package cli

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

type watchCursorFixture struct {
	ts     *httptest.Server
	token  string
	h      *hub.Hub
	cursor string
}

func newWatchCursorFixture(t *testing.T) watchCursorFixture {
	t.Helper()
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.yaml")
	var initOut, initErr bytes.Buffer
	if rc := Run([]string{"init", "--config", cfgPath, "--store", filepath.Join(tmp, "store"), "--db", filepath.Join(tmp, "flapboard.db")}, strings.NewReader(""), &initOut, &initErr); rc != 0 {
		t.Fatalf("init failed: %s", initErr.String())
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := cfg.ResolveTokens()
	if err != nil || len(tokens) == 0 {
		t.Fatalf("tokens: %v", err)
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
	t.Cleanup(func() { _ = h.Close() })
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "tillr", Actor: "project:tillr/agent"}); err != nil {
		t.Fatal(err)
	}
	return watchCursorFixture{ts: ts, token: tokens[0], h: h, cursor: filepath.Join(tmp, "watch-cursor.json")}
}

func (f watchCursorFixture) file(t *testing.T) watchCursorState {
	t.Helper()
	raw, err := os.ReadFile(f.cursor)
	if err != nil {
		t.Fatalf("read cursor file: %v", err)
	}
	var st watchCursorState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("cursor file %q: %v", raw, err)
	}
	return st
}

// once runs `watch --for tillr --once --json --cursor-file` and returns stdout and stderr.
func (f watchCursorFixture) once(t *testing.T) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	rc := Run([]string{"watch", "--for", "tillr", "--once", "--json", "--cursor-file", f.cursor, "--url", f.ts.URL, "--token", f.token}, strings.NewReader(""), &out, &errOut)
	return out.String(), errOut.String(), rc
}

type watchedEvent struct {
	Type     string `json:"type"`
	Seq      int64  `json:"seq"`
	Epoch    string `json:"epoch"`
	TicketID string `json:"ticket_id"`
	Reason   string `json:"reason"`
}

func parseWatchedEvent(t *testing.T, out string) watchedEvent {
	t.Helper()
	var ev watchedEvent
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &ev); err != nil {
		t.Fatalf("unmarshal watch output %q: %v", out, err)
	}
	return ev
}

// TestWatchCursorFileSuppressesSeqZeroPendingOnRerun: a seq-0 pending item delivered once is not re-emitted on a second --once run.
func TestWatchCursorFileSuppressesSeqZeroPendingOnRerun(t *testing.T) {
	f := newWatchCursorFixture(t)
	tk, _, err := f.h.CreateTicket(hub.CreateTicketInput{Project: "tillr", Kind: "bug", Title: "cursor seq zero", Actor: "project:other/agent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.h.Reindex(); err != nil {
		t.Fatal(err)
	}

	out, errOut, rc := f.once(t)
	if rc != 0 {
		t.Fatalf("first run rc=%d: %s", rc, errOut)
	}
	first := parseWatchedEvent(t, out)
	if first.Type != "attention.pending" || first.Seq != 0 || first.TicketID != tk.ID {
		t.Fatalf("first run emitted %+v, want seq-0 attention for %s", first, tk.ID)
	}
	st := f.file(t)
	wantKey := tk.ID + ":" + first.Reason
	if len(st.SeenZeroSeq) != 1 || st.SeenZeroSeq[0] != wantKey || st.Seq != 0 {
		t.Fatalf("cursor after first run = %+v, want seen [%s] seq 0", st, wantKey)
	}

	// Second run must not re-emit the seq-0 item; it waits for a live event instead.
	var out2, errOut2 bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run([]string{"watch", "--for", "tillr", "--once", "--json", "--cursor-file", f.cursor, "--url", f.ts.URL, "--token", f.token}, strings.NewReader(""), &out2, &errOut2)
	}()
	time.Sleep(250 * time.Millisecond)
	if _, _, _, err := f.h.AddComment(tk.ID, hub.AddCommentInput{Body: "wake the watcher", Actor: "project:other/agent"}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	select {
	case rc := <-done:
		if rc != 0 {
			t.Fatalf("second run rc=%d: %s", rc, errOut2.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("second run did not wake on live comment")
	}
	if strings.Contains(out2.String(), "attention.pending") {
		t.Fatalf("second run re-emitted seq-0 pending item: %q", out2.String())
	}
	if !strings.Contains(out2.String(), "comment.created") {
		t.Fatalf("second run should emit the live comment, got %q", out2.String())
	}
	if st := f.file(t); st.Seq == 0 {
		t.Fatalf("cursor seq did not advance after live event: %+v", st)
	}
}

// TestWatchCursorFileEmitsOfflineFiledTicket: a ticket filed while offline (seq > 0) is delivered on reconnect,
// and the already-delivered seq-0 item is not.
func TestWatchCursorFileEmitsOfflineFiledTicket(t *testing.T) {
	f := newWatchCursorFixture(t)
	tk1, _, err := f.h.CreateTicket(hub.CreateTicketInput{Project: "tillr", Kind: "bug", Title: "old reindexed", Actor: "project:other/agent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.h.Reindex(); err != nil {
		t.Fatal(err)
	}
	out, errOut, rc := f.once(t)
	if rc != 0 || parseWatchedEvent(t, out).TicketID != tk1.ID {
		t.Fatalf("first run rc=%d out=%q err=%q", rc, out, errOut)
	}

	tk2, _, err := f.h.CreateTicket(hub.CreateTicketInput{Project: "tillr", Kind: "bug", Title: "filed while offline", Actor: "project:other/agent"})
	if err != nil {
		t.Fatal(err)
	}
	out, errOut, rc = f.once(t)
	if rc != 0 {
		t.Fatalf("reconnect run rc=%d: %s", rc, errOut)
	}
	ev := parseWatchedEvent(t, out)
	if ev.TicketID != tk2.ID || ev.Seq <= 0 {
		t.Fatalf("reconnect emitted %+v, want live-seq attention for %s", ev, tk2.ID)
	}
	if st := f.file(t); st.SeenPending[tk2.ID+":"+ev.Reason] != ev.Seq || st.Seq != 0 {
		t.Fatalf("cursor state = %+v, want seen_pending[%s:%s]=%d and SSE seq=0", st, tk2.ID, ev.Reason, ev.Seq)
	}
}

// TestWatchCursorFileEpochRotationResetsState: a cursor from a previous hub epoch is reset to seq 0 with
// its seen seq-zero items cleared, so a post-reindex item is re-delivered once in the new epoch.
func TestWatchCursorFileEpochRotationResetsState(t *testing.T) {
	f := newWatchCursorFixture(t)
	tk, _, err := f.h.CreateTicket(hub.CreateTicketInput{Project: "tillr", Kind: "bug", Title: "rotated epoch", Actor: "project:other/agent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.h.Reindex(); err != nil {
		t.Fatal(err)
	}
	probe, _, rc := func() (string, string, int) {
		var out, errOut bytes.Buffer
		rc := Run([]string{"watch", "--for", "tillr", "--once", "--json", "--url", f.ts.URL, "--token", f.token}, strings.NewReader(""), &out, &errOut)
		return out.String(), errOut.String(), rc
	}()
	if rc != 0 {
		t.Fatalf("probe rc=%d", rc)
	}
	reason := parseWatchedEvent(t, probe).Reason

	stale := watchCursorState{Epoch: "stale-epoch", Seq: 145, SeenZeroSeq: []string{tk.ID + ":" + reason}}
	raw, _ := json.Marshal(stale)
	if err := os.WriteFile(f.cursor, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	out, errOut, rc := f.once(t)
	if rc != 0 {
		t.Fatalf("rotated run rc=%d: %s", rc, errOut)
	}
	ev := parseWatchedEvent(t, out)
	if ev.TicketID != tk.ID || ev.Epoch != f.h.Epoch() {
		t.Fatalf("rotated run emitted %+v, want %s in epoch %s", ev, tk.ID, f.h.Epoch())
	}
	if !strings.Contains(errOut, "epoch rotated") {
		t.Fatalf("expected epoch rotation notice, got %q", errOut)
	}
	st := f.file(t)
	if st.Epoch != f.h.Epoch() || st.Seq != 0 || len(st.SeenZeroSeq) != 1 || st.SeenZeroSeq[0] != tk.ID+":"+reason {
		t.Fatalf("cursor after rotation = %+v", st)
	}
}

// TestWatchCursorFileIgnoredWhenSinceExplicit: an explicit --since bypasses the stored cursor for resume.
func TestWatchCursorFileIgnoredWhenSinceExplicit(t *testing.T) {
	f := newWatchCursorFixture(t)
	if _, _, err := f.h.CreateTicket(hub.CreateTicketInput{Project: "tillr", Kind: "bug", Title: "explicit since", Actor: "project:other/agent"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.cursor, []byte(`{"epoch":"","seq":0,"seen_zero_seq":["X:targeted_ticket"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	rc := Run([]string{"watch", "--for", "tillr", "--once", "--json", "--since", "0", "--cursor-file", f.cursor, "--url", f.ts.URL, "--token", f.token}, strings.NewReader(""), &out, &errOut)
	if rc != 0 {
		t.Fatalf("rc=%d: %s", rc, errOut.String())
	}
	if ev := parseWatchedEvent(t, out.String()); ev.Type != "attention.pending" {
		t.Fatalf("explicit --since run emitted %+v", ev)
	}
}

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// collectSSEFrames drains ch until the stream closes and returns every frame, failing if it never closes.
func collectSSEFrames(t *testing.T, ch <-chan sseFrame) []sseFrame {
	t.Helper()
	var frames []sseFrame
	timeout := time.After(5 * time.Second)
	for {
		select {
		case f, ok := <-ch:
			if !ok {
				return frames
			}
			frames = append(frames, f)
		case <-timeout:
			t.Fatalf("stream did not close; frames so far %+v", frames)
		}
	}
}

// assertFailClosedFrames checks that no frame carries the raw hub epoch or a global sequence id, and that
// every resync_required frame carries the fail-closed epoch with head_seq 0.
func assertFailClosedFrames(t *testing.T, frames []sseFrame, rawEpoch string) {
	t.Helper()
	for _, f := range frames {
		if strings.Contains(f.data, rawEpoch) || strings.Contains(f.id, rawEpoch) {
			t.Fatalf("frame leaks raw hub epoch %q: %+v", rawEpoch, f)
		}
		if f.id != "" {
			t.Fatalf("fail-closed stream emitted a sequence id: %+v", f)
		}
		if f.event != "resync_required" {
			t.Fatalf("fail-closed stream emitted non-resync frame: %+v", f)
		}
		var body struct {
			Epoch   string `json:"epoch"`
			HeadSeq int64  `json:"head_seq"`
		}
		if err := json.Unmarshal([]byte(f.data), &body); err != nil {
			t.Fatalf("resync data %q: %v", f.data, err)
		}
		if body.Epoch != failClosedEpoch || body.HeadSeq != 0 {
			t.Fatalf("resync epoch=%q head_seq=%d, want %q and 0", body.Epoch, body.HeadSeq, failClosedEpoch)
		}
	}
}

// TestEventsCatalogErrStaleCursorsGetFailClosedEpoch: with the catalog unreadable at connection time, an
// audience caller presenting a stale since cursor or Last-Event-ID receives only fail-closed resync frames.
func TestEventsCatalogErrStaleCursorsGetFailClosedEpoch(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	breakProjectCatalog(t, h)
	raw := h.Epoch()
	for _, tc := range []struct {
		name string
		ch   <-chan sseFrame
	}{
		{"since raw epoch", openProjectedEvents(t, ts, provPartnerTok, "", "since="+raw+":3")},
		{"since other epoch", openProjectedEvents(t, ts, provPartnerTok, "", "since=stale-epoch:1")},
		{"Last-Event-ID raw epoch", openProjectedEventsLEID(t, ts, provPartnerTok, "", raw+":2")},
	} {
		frames := collectSSEFrames(t, tc.ch)
		if len(frames) != 1 {
			t.Fatalf("%s: frames=%+v, want exactly one resync frame", tc.name, frames)
		}
		assertFailClosedFrames(t, frames, raw)
	}
}

// TestEventsCatalogErrAfterSubscribeFailClosedEpoch: a catalog break between Subscribe and the replay gate
// closes a non-audience stream presenting a stale cursor with no raw-epoch or global-sequence frame.
func TestEventsCatalogErrAfterSubscribeFailClosedEpoch(t *testing.T) {
	t.Parallel()
	ts, h, srv, _ := nonAudienceFixture(t)
	srv.sseAfterSubscribe = breakCatalogRoot(t, h)
	t.Cleanup(func() { srv.sseAfterSubscribe = nil })
	frames := collectSSEFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", fmt.Sprintf("since=%s:2", h.Epoch())))
	assertFailClosedFrames(t, frames, h.Epoch())
	if len(frames) != 1 {
		t.Fatalf("frames=%+v, want exactly one resync frame", frames)
	}
}

// TestEventsProjectedCatalogErrLoadErrFailClosedEpoch: the projected stream's LoadErr path, reached after the
// connection gate selected an audience view, emits no raw-epoch frame for a stale cursor.
func TestEventsProjectedCatalogErrLoadErrFailClosedEpoch(t *testing.T) {
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	broken := false
	projectedAttemptHook = func() {
		if !broken {
			broken = true
			breakProjectCatalog(t, h)
		}
	}
	t.Cleanup(func() { projectedAttemptHook = nil })
	frames := collectSSEFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", fmt.Sprintf("since=%s:2", h.Epoch())))
	if !broken {
		t.Fatalf("catalog was never broken inside projectedEventLog")
	}
	assertFailClosedFrames(t, frames, h.Epoch())
}

// TestCatalogErrSurfacesAgreeOnFailClosedEpoch: with the catalog unreadable, /v1/health, /v1/attention and a
// stale-cursor /v1/events resync all report the same fail-closed epoch and never the raw hub epoch.
func TestCatalogErrSurfacesAgreeOnFailClosedEpoch(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	breakProjectCatalog(t, h)
	raw := h.Epoch()
	client := ts.Client()

	_, hb := doReq(t, client, http.MethodGet, ts.URL+"/v1/health", provPartnerTok, "", "", nil)
	health := decodeJSONMap(t, hb)
	_, ab := doReq(t, client, http.MethodGet, ts.URL+"/v1/attention?for=beta&after_seq="+raw+":1", provPartnerTok, "", "", nil)
	attention := decodeJSONMap(t, ab)
	frames := collectSSEFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "since="+raw+":1"))
	if len(frames) != 1 {
		t.Fatalf("events frames=%+v, want one resync frame", frames)
	}
	var resync struct {
		Epoch   string `json:"epoch"`
		HeadSeq int64  `json:"head_seq"`
	}
	if err := json.Unmarshal([]byte(frames[0].data), &resync); err != nil {
		t.Fatalf("resync data %q: %v", frames[0].data, err)
	}

	for name, epoch := range map[string]any{"health": health["epoch"], "attention": attention["epoch"], "events": resync.Epoch} {
		if epoch != failClosedEpoch {
			t.Fatalf("%s epoch=%v, want fail-closed %q", name, epoch, failClosedEpoch)
		}
		if strings.Contains(fmt.Sprint(epoch), raw) {
			t.Fatalf("%s epoch %v discloses raw epoch %q", name, epoch, raw)
		}
	}
	if health["head_seq"] != float64(0) || resync.HeadSeq != 0 {
		t.Fatalf("head_seq health=%v resync=%d, want 0", health["head_seq"], resync.HeadSeq)
	}
	if items, _ := attention["items"].([]any); len(items) != 0 {
		t.Fatalf("attention items with catalog unreadable: %v", attention["items"])
	}
}

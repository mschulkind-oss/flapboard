package cli

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"time"
)

// sseHeartbeatInterval mirrors the hub's default SSE keepalive cadence (server.Options.HeartbeatInterval).
const sseHeartbeatInterval = 20 * time.Second

// watchIdleTimeout is the longest a watch stream may stay silent, keepalive comments included, before it is
// presumed dead (half-open TCP after a hub restart or laptop sleep) and reconnected. Three missed heartbeats.
// It is a variable so tests can shorten it.
var watchIdleTimeout = 3 * sseHeartbeatInterval

// watchTCPKeepAlive is the TCP-level probe interval on watch connections, so the kernel also surfaces dead peers.
const watchTCPKeepAlive = 15 * time.Second

// watchOnceResumeNote is appended to `flapboard watch --help`.
const watchOnceResumeNote = `Re-arming --once: each --once invocation exits after its first event. To avoid missing events
between invocations, pass the last event you received as --since <epoch>:<seq> (its "epoch" and "seq"
fields, shown as the leading cursor in text output) on the next invocation.`

// watchDelegatedTriageNote is appended after watchOnceResumeNote in `flapboard watch --help`.
const watchDelegatedTriageNote = `Delegated triage:
  - Start the primary watcher with --cursor-file <path> from turn 1 to avoid stateless-to-cursor-file repeat wakes.
  - Short-lived worker (no live stream): run 'flapboard defer <ID> --revision <token> --ttl <dur>' before re-arming (no --skip-pending or premature ack); if the worker dies without handling it, TTL expiry re-emits attention.pending.
  - Live-stream delegate (secondary/design session): run 'flapboard watch --ticket <ID> --grace <dur> --once --json' (never a second broad --for stream).`

// newWatchHTTPClient returns an HTTP client whose dialer enables TCP keepalive.
func newWatchHTTPClient() *http.Client {
	var tr *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = dt.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: watchTCPKeepAlive}).DialContext
	return &http.Client{Transport: tr}
}

// idleWatchdog cancels a request when no bytes arrive for timeout. Every successful read through reader kicks it.
type idleWatchdog struct {
	timeout time.Duration
	timer   *time.Timer
	cancel  context.CancelFunc
	fired   atomic.Bool
}

// newIdleWatchdog returns a child context that is cancelled once timeout elapses without a kick.
func newIdleWatchdog(parent context.Context, timeout time.Duration) (context.Context, *idleWatchdog) {
	ctx, cancel := context.WithCancel(parent)
	w := &idleWatchdog{timeout: timeout, cancel: cancel}
	w.timer = time.AfterFunc(timeout, func() {
		w.fired.Store(true)
		cancel()
	})
	return ctx, w
}

func (w *idleWatchdog) kick() { w.timer.Reset(w.timeout) }

// stop disarms the watchdog and releases its context.
func (w *idleWatchdog) stop() {
	w.timer.Stop()
	w.cancel()
}

// reader wraps r so that each read that returns data re-arms the deadline.
func (w *idleWatchdog) reader(r io.Reader) io.Reader { return kickReader{r: r, w: w} }

type kickReader struct {
	r io.Reader
	w *idleWatchdog
}

func (k kickReader) Read(p []byte) (int, error) {
	n, err := k.r.Read(p)
	if n > 0 {
		k.w.kick()
	}
	return n, err
}

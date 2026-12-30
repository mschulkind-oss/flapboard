package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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

// openWatch opens a streaming GET and returns its response; cancel ends it.
func openWatch(t *testing.T, client *http.Client, ctx context.Context, url, tok string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// TestSecondaryTicketWatchSuppressesPrimaryStream covers D-SW2 over HTTP: while a ticket-scoped
// stream owned by alpha is open (owner=alpha, from an alpha-bound token), a comment on that ticket is
// not delivered to alpha's --for stream, and the same comment still reaches the secondary.
func TestSecondaryTicketWatchSuppressesPrimaryStream(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	sec := watchStream{"/v1/events?ticket=" + tid + "&owner=alpha&grace=0s", "tok-alpha"}
	if primaryDelivers(t, ts, admin, "/v1/events?for=alpha", tid, sec) {
		t.Fatal("primary --for stream received an event suppressed by the secondary")
	}
}

// TestTicketWatchGraceParsing covers the grace= parameter: absent uses the default, a non-negative
// duration is accepted, and a malformed or negative value is refused with 400 before subscribing.
func TestTicketWatchGraceParsing(t *testing.T) {
	ts, tok, _ := newTestServer(t, false)
	client := ts.Client()
	st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", tok, "admin", "", map[string]any{"slug": "proj-a"})
	if st != http.StatusCreated {
		t.Fatalf("adopt status=%d body=%s", st, raw)
	}
	for _, bad := range []string{"nope", "-1s", "", "%20", "%20%20", "%ZZ", "%2", "1s%ZZ", "1s;foo=bar"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		resp := openWatch(t, client, ctx, ts.URL+"/v1/events?ticket=PROJ-1&owner=proj-a&grace="+bad, tok)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("grace=%s status=%d, want 400", bad, resp.StatusCode)
		}
		_ = resp.Body.Close()
		cancel()
	}
}

// watchServer starts a server with a hub admin token plus alpha- and beta-bound agent tokens, and
// adopts alpha and beta.
func watchServer(t *testing.T) (*httptest.Server, *hub.Hub, string) {
	t.Helper()
	return watchServerWith(t, false)
}

// watchServerWith is watchServer with the trusted-proxy actor/scope header seam set by trust. It also
// adds a multi-project token bound to alpha and beta, which has no single owner.
func watchServerWith(t *testing.T, trust bool) (*httptest.Server, *hub.Hub, string) {
	t.Helper()
	dir := t.TempDir()
	admin := "fb_test_secret_token"
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens: []config.TokenEntry{
			{Name: "test", Value: admin},
			{Name: "alpha-agent", Value: "tok-alpha", Project: "alpha"},
			{Name: "beta-agent", Value: "tok-beta", Project: "beta"},
			{Name: "multi-agent", Value: "tok-multi", Projects: []string{"alpha", "beta"}},
		},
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
	for _, slug := range []string{"alpha", "beta"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, Actor: "test"}); err != nil {
			t.Fatalf("AdoptProject(%s): %v", slug, err)
		}
	}
	srv, err := New(h, Options{TrustActorHeader: trust, HeartbeatInterval: 5 * time.Second, WebDist: spaFixture})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, h, admin
}

// watchTicket files a ticket in project as the admin and returns its canonical ID.
func watchTicket(t *testing.T, ts *httptest.Server, admin, project string) string {
	t.Helper()
	st, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", admin, "human:matt", "", map[string]any{
		"project": project, "kind": "bug", "title": "Watched " + project,
	})
	if st != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", st, raw)
	}
	return decodeJSONMap(t, raw)["id"].(string)
}

type watchStream struct{ url, tok string }

// primaryDelivers opens primaryURL as the admin plus any secondaries, posts a comment on tid, and
// reports whether the primary stream received an event for tid within a short window.
func primaryDelivers(t *testing.T, ts *httptest.Server, admin, primaryURL, tid string, secs ...watchStream) bool {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := ts.Client()
	primary := openWatch(t, client, ctx, ts.URL+primaryURL, admin)
	defer func() { _ = primary.Body.Close() }()
	for _, s := range secs {
		sec := openWatch(t, client, ctx, ts.URL+s.url, s.tok)
		defer func() { _ = sec.Body.Close() }()
	}
	time.Sleep(250 * time.Millisecond)
	if st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/comments", admin, "human:matt", "", map[string]any{"body": "ping"}); st != http.StatusCreated {
		t.Fatalf("comment status=%d body=%s", st, raw)
	}
	done := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(primary.Body)
		for sc.Scan() {
			// Match only the comment itself: a released secondary's bubble-up (attention.pending) also names tid.
			if line := sc.Text(); strings.HasPrefix(line, "data:") && strings.Contains(line, tid) && strings.Contains(line, `"type":"comment.created"`) {
				done <- true
				return
			}
		}
		done <- false
	}()
	select {
	case got := <-done:
		return got
	case <-time.After(2 * time.Second):
		return false
	}
}

// TestSecondarySpoofedOwnerDoesNotSuppress: beta cannot name alpha as owner, so the alpha primary
// still receives an alpha comment.
func TestSecondarySpoofedOwnerDoesNotSuppress(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	if !primaryDelivers(t, ts, admin, "/v1/events?for=alpha", tid,
		watchStream{"/v1/events?ticket=" + tid + "&owner=alpha&grace=0s", "tok-beta"}) {
		t.Fatal("spoofed owner=alpha suppressed the alpha primary")
	}
}

// TestSecondaryHiddenTicketDoesNotSuppress: beta cannot read alpha's ticket, so its secondary
// neither registers nor suppresses the alpha primary.
func TestSecondaryHiddenTicketDoesNotSuppress(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	if !primaryDelivers(t, ts, admin, "/v1/events?for=alpha", tid,
		watchStream{"/v1/events?ticket=" + tid + "&owner=beta&grace=0s", "tok-beta"}) {
		t.Fatal("unreadable ticket registered and suppressed the alpha primary")
	}
}

// TestSecondaryInferredOwnerSuppresses: a single-bound alpha caller with a ticket-only query infers
// alpha, so the alpha primary no longer receives the comment while the secondary is open.
func TestSecondaryInferredOwnerSuppresses(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	if primaryDelivers(t, ts, admin, "/v1/events?for=alpha", tid,
		watchStream{"/v1/events?ticket=" + tid + "&grace=0s", "tok-alpha"}) {
		t.Fatal("inferred alpha owner did not suppress the alpha primary")
	}
}

// TestSecondaryMultiTicketSuppressesEach: every readable ticket of a multi-ticket secondary suppresses.
func TestSecondaryMultiTicketSuppressesEach(t *testing.T) {
	ts, _, admin := watchServer(t)
	t1 := watchTicket(t, ts, admin, "alpha")
	t2 := watchTicket(t, ts, admin, "alpha")
	sec := watchStream{"/v1/events?ticket=" + t1 + "&ticket=" + t2 + "&owner=alpha&grace=0s", "tok-alpha"}
	if primaryDelivers(t, ts, admin, "/v1/events?for=alpha", t1, sec) {
		t.Fatal("first ticket of multi-ticket secondary was not suppressed")
	}
	if primaryDelivers(t, ts, admin, "/v1/events?for=alpha", t2, sec) {
		t.Fatal("second ticket of multi-ticket secondary was not suppressed")
	}
}

// TestSecondaryMovedAliasCanonicalizes: a secondary naming a moved-from ID registers its current
// canonical ID in the destination project.
func TestSecondaryMovedAliasCanonicalizes(t *testing.T) {
	ts, h, admin := watchServer(t)
	oldID := watchTicket(t, ts, admin, "alpha")
	_, moved, err := h.MoveTicket(oldID, hub.MoveTicketInput{TargetProject: "beta", Actor: "test"})
	if err != nil {
		t.Fatalf("MoveTicket: %v", err)
	}
	if primaryDelivers(t, ts, admin, "/v1/events?for=beta", moved.ID,
		watchStream{"/v1/events?ticket=" + oldID + "&owner=beta&grace=0s", "tok-beta"}) {
		t.Fatal("moved-alias secondary did not suppress the beta primary")
	}
}

// TestSecondaryAllEventsBypassesSuppression: all_events=true|1 keeps the primary informed while a
// secondary is open; absent or unknown values keep the old suppression.
func TestSecondaryAllEventsBypassesSuppression(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	sec := watchStream{"/v1/events?ticket=" + tid + "&owner=alpha&grace=0s", "tok-alpha"}
	for _, v := range []string{"true", "1"} {
		if !primaryDelivers(t, ts, admin, "/v1/events?for=alpha&all_events="+v, tid, sec) {
			t.Fatalf("all_events=%s primary did not receive the comment", v)
		}
	}
	for _, v := range []string{"false", "maybe"} {
		if primaryDelivers(t, ts, admin, "/v1/events?for=alpha&all_events="+v, tid, sec) {
			t.Fatalf("all_events=%s bypassed suppression", v)
		}
	}
}

// TestSecondaryGraceValidation: a malformed or negative grace is refused on every ticket-less or
// ticket stream, before any registration.
func TestSecondaryGraceValidation(t *testing.T) {
	ts, _, admin := watchServer(t)
	for _, q := range []string{
		"/v1/events?grace=-1s",
		"/v1/events?ticket=X-1&grace=nope",
		"/v1/events?grace=",
		"/v1/events?grace=%20",
		"/v1/events?grace=%20%20%20",
		"/v1/events?grace=0s&grace=nope",
		"/v1/events?grace=0s&grace=",
		"/v1/events?grace=&grace=0s",
		"/v1/events?grace=1s&grace=-1s",
		"/v1/events?grace=%ZZ",
		"/v1/events?grace=%2",
		"/v1/events?grace=1s%ZZ",
		"/v1/events?%67race=%ZZ",
		"/v1/events?grace",
		"/v1/events?grace=1s;foo=bar",
		"/v1/events?grace=1s&grace=%ZZ",
		"/v1/events?grace=%ZZ&grace=1s",
	} {
		st, raw := doReq(t, ts.Client(), http.MethodGet, ts.URL+q, admin, "", "", nil)
		if st != http.StatusBadRequest || !strings.Contains(string(raw), "invalid_grace") {
			t.Fatalf("%s: status=%d body=%s, want 400 invalid_grace", q, st, raw)
		}
	}
}

// TestSecondaryGraceAbsentOrValidAccepted: an absent grace key and valid non-negative durations open the
// stream (200), so only supplied malformed values are refused.
func TestSecondaryGraceAbsentOrValidAccepted(t *testing.T) {
	ts, _, admin := watchServer(t)
	for _, q := range []string{"/v1/events", "/v1/events?grace=0s", "/v1/events?grace=5s", "/v1/events?grace=0&grace=2s", "/v1/events?other=%ZZ", "/v1/events?grace=0s&other=%ZZ"} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		resp := openWatch(t, ts.Client(), ctx, ts.URL+q, admin)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status=%d, want 200", q, resp.StatusCode)
		}
		_ = resp.Body.Close()
		cancel()
	}
}

// TestSecondaryDisconnectBubblesUp: once the secondary disconnects and grace lapses, the primary
// receives the comment again.
func TestSecondaryDisconnectBubblesUp(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	ctx, cancel := context.WithCancel(context.Background())
	sec := openWatch(t, ts.Client(), ctx, ts.URL+"/v1/events?ticket="+tid+"&owner=alpha&grace=0s", "tok-alpha")
	time.Sleep(100 * time.Millisecond)
	cancel()
	_ = sec.Body.Close()
	time.Sleep(100 * time.Millisecond)
	if !primaryDelivers(t, ts, admin, "/v1/events?for=alpha", tid) {
		t.Fatal("primary did not receive the comment after the secondary disconnected")
	}
}

// TestSecondaryUnboundOwnerRefusedForUnrestrictedToken: the admin token is bound to no project and no
// scope, so no scope or binding authorizes its explicit owner=alpha claim. The claim is refused and the
// secondary keeps plain read-only ticket watch, so the alpha primary still receives the alpha comment.
func TestSecondaryUnboundOwnerRefusedForUnrestrictedToken(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	if !primaryDelivers(t, ts, admin, "/v1/events?for=alpha", tid,
		watchStream{"/v1/events?ticket=" + tid + "&owner=alpha&grace=0s", admin}) {
		t.Fatal("unrestricted admin owner=alpha suppressed the alpha primary")
	}
}

// TestSecondaryGraceValidatedOnCatalogFailure: with the catalog unreadable, a malformed or negative
// grace= is still refused with 400 invalid_grace rather than opening a fail-closed SSE stream.
func TestSecondaryGraceValidatedOnCatalogFailure(t *testing.T) {
	ts, h, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	breakCatalogRoot(t, h)()
	for _, q := range []string{
		"/v1/events?ticket=" + tid + "&owner=alpha&grace=nope",
		"/v1/events?ticket=" + tid + "&owner=alpha&grace=-1s",
		"/v1/events?ticket=" + tid + "&grace=-1s",
		"/v1/events?grace=nope",
		"/v1/events?grace=",
		"/v1/events?ticket=" + tid + "&owner=alpha&grace=%20",
		"/v1/events?grace=1s&grace=nope",
		"/v1/events?grace=%ZZ",
		"/v1/events?grace=%2",
		"/v1/events?grace=1s%ZZ",
		"/v1/events?%67race=%ZZ",
		"/v1/events?grace",
		"/v1/events?grace=1s;foo=bar",
		"/v1/events?grace=1s&grace=%ZZ",
		"/v1/events?grace=%ZZ&grace=1s",
	} {
		st, raw := doReq(t, ts.Client(), http.MethodGet, ts.URL+q, admin, "", "", nil)
		if st != http.StatusBadRequest || !strings.Contains(string(raw), "invalid_grace") {
			t.Fatalf("%s on catalog failure: status=%d body=%s, want 400 invalid_grace", q, st, raw)
		}
	}
}

// secondaryWithHeadersDelivers opens an alpha --for primary as the admin, then a ticket-only secondary
// authenticated by secTok with extra request headers, posts a comment on tid, and reports whether the
// primary received it. false means the secondary suppressed the primary.
func secondaryWithHeadersDelivers(t *testing.T, ts *httptest.Server, admin, tid, secTok string, hdr map[string]string) bool {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := ts.Client()
	primary := openWatch(t, client, ctx, ts.URL+"/v1/events?for=alpha", admin)
	defer func() { _ = primary.Body.Close() }()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?ticket="+tid+"&grace=0s", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+secTok)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	sec, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sec.Body.Close() }()
	if sec.StatusCode != http.StatusOK {
		t.Fatalf("secondary status=%d, want 200", sec.StatusCode)
	}
	time.Sleep(250 * time.Millisecond)
	watchPostComment(t, ts, admin, tid, "ping")
	done := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(primary.Body)
		for sc.Scan() {
			if line := sc.Text(); strings.HasPrefix(line, "data:") && strings.Contains(line, tid) && strings.Contains(line, `"type":"comment.created"`) {
				done <- true
				return
			}
		}
		done <- false
	}()
	select {
	case got := <-done:
		return got
	case <-time.After(2 * time.Second):
		return false
	}
}

// TestLegacyInferenceFromTrustedScope: a ticket-only query with no owner= or X-Caller-Project infers the
// owner from the trusted X-Scope-Project (under --trust-actor-header) on an unbound token, so alpha
// suppresses the alpha primary. The inference is independent of any single-binding fallback.
func TestLegacyInferenceFromTrustedScope(t *testing.T) {
	ts, _, admin := watchServerWith(t, true)
	tid := watchTicket(t, ts, admin, "alpha")
	if secondaryWithHeadersDelivers(t, ts, admin, tid, admin, map[string]string{"X-Scope-Project": "alpha"}) {
		t.Fatal("trusted scope alpha did not infer the owner and suppress the alpha primary")
	}
}

// TestLegacyScopeIgnoredWithoutTrust: without --trust-actor-header the same X-Scope-Project is not
// trusted, so an unbound token infers no owner and the alpha primary still receives the comment.
func TestLegacyScopeIgnoredWithoutTrust(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	if !secondaryWithHeadersDelivers(t, ts, admin, tid, admin, map[string]string{"X-Scope-Project": "alpha"}) {
		t.Fatal("untrusted X-Scope-Project registered a secondary and suppressed the alpha primary")
	}
}

// TestLegacyUntrustedActorDoesNotInfer: an unrestricted token's self-asserted project X-Actor is
// informational, so no owner is inferred and the alpha primary still receives the comment.
func TestLegacyUntrustedActorDoesNotInfer(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	if !secondaryWithHeadersDelivers(t, ts, admin, tid, admin, map[string]string{"X-Actor": "project:alpha/agent"}) {
		t.Fatal("untrusted X-Actor inferred an owner and suppressed the alpha primary")
	}
}

// TestLegacyAmbiguousMultiProjectTokenDoesNotInfer: a multi-project token bound to alpha and beta has
// no single owner without scope or actor, so its ticket-only secondary does not suppress alpha.
func TestLegacyAmbiguousMultiProjectTokenDoesNotInfer(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	if !secondaryWithHeadersDelivers(t, ts, admin, tid, "tok-multi", nil) {
		t.Fatal("ambiguous multi-project token inferred an owner and suppressed the alpha primary")
	}
}

// TestLegacyTrustedActorInfers: under TrustActorHeader an unbound token's ticket-only secondary with a
// trusted project X-Actor (and no X-Scope-Project) infers alpha, so the alpha primary is suppressed.
func TestLegacyTrustedActorInfers(t *testing.T) {
	ts, _, admin := watchServerWith(t, true)
	tid := watchTicket(t, ts, admin, "alpha")
	if secondaryWithHeadersDelivers(t, ts, admin, tid, admin, map[string]string{"X-Actor": "project:alpha/agent"}) {
		t.Fatal("trusted project actor did not infer the owner and suppress the alpha primary")
	}
}

// TestLegacyMultiProjectActorInfers: a multi-project bound token's ticket-only secondary with a validated
// project X-Actor in its bound set (and no X-Scope-Project) infers alpha, so the alpha primary is suppressed.
func TestLegacyMultiProjectActorInfers(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	if secondaryWithHeadersDelivers(t, ts, admin, tid, "tok-multi", map[string]string{"X-Actor": "project:alpha/agent"}) {
		t.Fatal("validated multi-project actor did not infer the owner and suppress the alpha primary")
	}
}

// TestLegacyTrustedNonProjectActorDoesNotInfer: a trusted non-project X-Actor (human:matt) on an unbound
// token names no owning project, so the alpha primary still receives the comment.
func TestLegacyTrustedNonProjectActorDoesNotInfer(t *testing.T) {
	ts, _, admin := watchServerWith(t, true)
	tid := watchTicket(t, ts, admin, "alpha")
	if !secondaryWithHeadersDelivers(t, ts, admin, tid, admin, map[string]string{"X-Actor": "human:matt"}) {
		t.Fatal("trusted non-project actor registered a secondary and suppressed the alpha primary")
	}
}

// watchPostComment posts a plain comment on tid as the admin.
func watchPostComment(t *testing.T, ts *httptest.Server, admin, tid, body string) {
	t.Helper()
	if st, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/comments", admin, "human:matt", "", map[string]any{"body": body}); st != http.StatusCreated {
		t.Fatalf("comment status=%d body=%s", st, raw)
	}
}

// collectData reads SSE data lines from body for d and returns them.
func collectData(body io.Reader, d time.Duration) []string {
	var mu sync.Mutex
	var out []string
	go func() {
		sc := bufio.NewScanner(body)
		for sc.Scan() {
			if line := sc.Text(); strings.HasPrefix(line, "data:") {
				mu.Lock()
				out = append(out, line)
				mu.Unlock()
			}
		}
	}()
	time.Sleep(d)
	mu.Lock()
	defer mu.Unlock()
	return append([]string(nil), out...)
}

// collectDataUntil is collectData that returns early once done reports true on the lines so far, and
// otherwise returns after max. It polls so a slow stream is not cut short by a fixed sleep.
func collectDataUntil(body io.Reader, max time.Duration, done func([]string) bool) []string {
	var mu sync.Mutex
	var out []string
	go func() {
		sc := bufio.NewScanner(body)
		for sc.Scan() {
			if line := sc.Text(); strings.HasPrefix(line, "data:") {
				mu.Lock()
				out = append(out, line)
				mu.Unlock()
			}
		}
	}()
	snapshot := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), out...)
	}
	deadline := time.Now().Add(max)
	for time.Now().Before(deadline) {
		if done(snapshot()) {
			// Settle briefly so a duplicate frame that follows the first would still be counted.
			time.Sleep(200 * time.Millisecond)
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return snapshot()
}

// watchFrame decodes one "data:" line of an SSE stream into its event fields; ok is false for other lines.
func watchFrame(line string) (map[string]any, bool) {
	if !strings.HasPrefix(line, "data:") {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &m); err != nil {
		return nil, false
	}
	return m, true
}

// frameIs reports whether frame is an event of type typ on ticket tid.
func frameIs(frame map[string]any, tid, typ string) bool {
	return frame["ticket_id"] == tid && frame["type"] == typ
}

// TestSecondaryXCallerProjectSpoofDoesNotSuppress: a beta-bound token naming alpha via X-Caller-Project
// is refused as an owner, so the alpha primary keeps receiving alpha's comment.
func TestSecondaryXCallerProjectSpoofDoesNotSuppress(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?ticket="+tid+"&grace=0s", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer tok-beta")
	req.Header.Set("X-Caller-Project", "alpha")
	sec, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sec.Body.Close() }()
	if !primaryDelivers(t, ts, admin, "/v1/events?for=alpha", tid) {
		t.Fatal("X-Caller-Project spoof by beta suppressed the alpha primary")
	}
}

// TestSecondaryOrdinaryBubbleUpTargetsOwner: a disconnect with an un-acked comment bubbles one
// unpersisted attention.pending (Seq 0, for_project=alpha, no comment body) to the alpha --for stream
// only; the beta stream receives nothing for that ticket.
func TestSecondaryOrdinaryBubbleUpTargetsOwner(t *testing.T) {
	ts, _, admin := watchServer(t)
	tid := watchTicket(t, ts, admin, "alpha")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := ts.Client()
	alphaPrimary := openWatch(t, client, ctx, ts.URL+"/v1/events?for=alpha", admin)
	defer func() { _ = alphaPrimary.Body.Close() }()
	betaPrimary := openWatch(t, client, ctx, ts.URL+"/v1/events?for=beta", admin)
	defer func() { _ = betaPrimary.Body.Close() }()
	secCtx, secCancel := context.WithCancel(context.Background())
	sec := openWatch(t, client, secCtx, ts.URL+"/v1/events?ticket="+tid+"&owner=alpha&grace=0s", "tok-alpha")
	time.Sleep(150 * time.Millisecond)
	watchPostComment(t, ts, admin, tid, "needs-ack")
	secCancel()
	_ = sec.Body.Close()
	alphaLines := collectData(alphaPrimary.Body, 800*time.Millisecond)
	betaLines := collectData(betaPrimary.Body, 0)
	found := 0
	for _, line := range alphaLines {
		f, ok := watchFrame(line)
		if !ok || f["type"] != hub.AttentionPendingEventType || f["ticket_id"] != tid {
			continue
		}
		found++
		if seq, _ := f["seq"].(float64); seq != 0 {
			t.Fatalf("attention.pending carried seq=%v, want 0 (unpersisted)", seq)
		}
		if p, _ := f["payload"].(map[string]any); p["for_project"] != "alpha" {
			t.Fatalf("attention.pending for_project=%v, want alpha", p["for_project"])
		}
		if strings.Contains(line, "needs-ack") {
			t.Fatalf("attention.pending leaked the comment body: %s", line)
		}
	}
	if found != 1 {
		t.Fatalf("alpha primary got %d attention.pending for %s, want 1; lines=%v", found, tid, alphaLines)
	}
	for _, line := range betaLines {
		if strings.Contains(line, tid) {
			t.Fatalf("beta --for stream received alpha ticket event: %s", line)
		}
	}
}

// TestSecondaryProjectedSuppressesAndAdvances: an audience-view caller bound to alpha opens a
// secondary on t1 (owner inferred from its bound project). On a projected primary, the t1 comment is
// withheld live, a later alpha event on t2 still arrives with its projected sequence, and a replay
// from the start still carries the held t1 comment (suppression is live-only).
func TestSecondaryProjectedSuppressesAndAdvances(t *testing.T) {
	ts, h := newMixedRoleServer(t)
	t1, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "secondary", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	t2, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "other", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := ts.Client()
	primary := openWatch(t, client, ctx, ts.URL+"/v1/events?for=alpha", projectedMixedTok)
	defer func() { _ = primary.Body.Close() }()
	sec := openWatch(t, client, ctx, ts.URL+"/v1/events?ticket="+t1.ID+"&grace=0s", projectedMixedTok)
	defer func() { _ = sec.Body.Close() }()
	time.Sleep(150 * time.Millisecond)
	watchPostComment(t, ts, provAdminTok, t1.ID, "held-t1")
	watchPostComment(t, ts, provAdminTok, t2.ID, "open-t2")
	var liveT2Seq float64
	for _, line := range collectData(primary.Body, 2*time.Second) {
		f, ok := watchFrame(line)
		if !ok {
			continue
		}
		if frameIs(f, t1.ID, "comment.created") {
			t.Fatalf("projected primary received suppressed t1 comment: %s", line)
		}
		if frameIs(f, t2.ID, "comment.created") {
			liveT2Seq, _ = f["seq"].(float64)
		}
	}
	if liveT2Seq == 0 {
		t.Fatal("projected primary did not receive the t2 comment after suppression")
	}
	// Replay parity: a cursor-less-start replay of the same projected stream includes the held t1 comment.
	rctx, rcancel := context.WithCancel(context.Background())
	defer rcancel()
	replay := openWatch(t, client, rctx, ts.URL+"/v1/events?for=alpha&since=0", projectedMixedTok)
	defer func() { _ = replay.Body.Close() }()
	sawHeld := false
	for _, line := range collectData(replay.Body, 800*time.Millisecond) {
		if f, ok := watchFrame(line); ok && frameIs(f, t1.ID, "comment.created") {
			sawHeld = true
		}
	}
	if !sawHeld {
		t.Fatal("projected replay dropped the held t1 comment; suppression must be live-only")
	}
}

// TestSecondaryProjectedDisconnectBubblesAttentionPending: after an audience-view secondary closes
// with an un-acked reply on t1, the projected alpha primary receives one unpersisted attention.pending
// with Seq 0, for_project=alpha, and no comment body.
func TestSecondaryProjectedDisconnectBubblesAttentionPending(t *testing.T) {
	ts, h := newMixedRoleServer(t)
	t1, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "secondary", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := ts.Client()
	primary := openWatch(t, client, ctx, ts.URL+"/v1/events?for=alpha", projectedMixedTok)
	defer func() { _ = primary.Body.Close() }()
	secCtx, secCancel := context.WithCancel(context.Background())
	sec := openWatch(t, client, secCtx, ts.URL+"/v1/events?ticket="+t1.ID+"&grace=0s", projectedMixedTok)
	time.Sleep(150 * time.Millisecond)
	watchPostComment(t, ts, provAdminTok, t1.ID, "needs-ack")
	secCancel()
	_ = sec.Body.Close()
	found := 0
	for _, line := range collectData(primary.Body, 800*time.Millisecond) {
		f, ok := watchFrame(line)
		if !ok || f["type"] != hub.AttentionPendingEventType || f["ticket_id"] != t1.ID {
			continue
		}
		found++
		if seq, _ := f["seq"].(float64); seq != 0 {
			t.Fatalf("projected attention.pending carried seq=%v, want 0", seq)
		}
		if p, _ := f["payload"].(map[string]any); p["for_project"] != "alpha" {
			t.Fatalf("projected attention.pending for_project=%v, want alpha", p["for_project"])
		}
		if strings.Contains(line, "needs-ack") {
			t.Fatalf("projected attention.pending leaked the comment body: %s", line)
		}
	}
	if found != 1 {
		t.Fatalf("projected alpha primary got %d attention.pending for %s, want 1", found, t1.ID)
	}
}

// watchSSEFrame is one SSE event block: its id line (empty when absent) and its data line.
type watchSSEFrame struct{ id, data string }

// frameIsPending reports whether a collected frame is an attention.pending event on ticket tid.
func frameIsPending(f watchSSEFrame, tid string) bool {
	m, ok := watchFrame(f.data)
	return ok && frameIs(m, tid, hub.AttentionPendingEventType)
}

// frameHasTicket reports whether a collected frame's payload names ticket tid.
func frameHasTicket(f watchSSEFrame, tid string) bool {
	m, ok := watchFrame(f.data)
	return ok && m["ticket_id"] == tid
}

// watchCollector reads SSE frames continuously from its body until the body closes.
type watchCollector struct {
	mu     sync.Mutex
	frames []watchSSEFrame
	notify chan struct{}
}

// startWatchCollector begins reading body in the background; frames are visible as they arrive.
func startWatchCollector(body io.Reader) *watchCollector {
	c := &watchCollector{notify: make(chan struct{}, 1)}
	go func() {
		sc := bufio.NewScanner(body)
		var cur watchSSEFrame
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "id:"):
				cur.id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
			case strings.HasPrefix(line, "data:"):
				cur.data = line
			case line == "":
				if cur.data != "" {
					c.mu.Lock()
					c.frames = append(c.frames, cur)
					c.mu.Unlock()
					select {
					case c.notify <- struct{}{}:
					default:
					}
				}
				cur = watchSSEFrame{}
			}
		}
	}()
	return c
}

// snapshot returns the frames read so far.
func (c *watchCollector) snapshot() []watchSSEFrame {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]watchSSEFrame(nil), c.frames...)
}

// waitFor blocks until a frame satisfying pred has been read or timeout elapses.
func (c *watchCollector) waitFor(pred func(watchSSEFrame) bool, timeout time.Duration) bool {
	deadline := time.After(timeout)
	for {
		for _, f := range c.snapshot() {
			if pred(f) {
				return true
			}
		}
		select {
		case <-c.notify:
		case <-deadline:
			return false
		}
	}
}

// collectWatchFrames reads SSE event blocks from body for d, keeping each block's id line.
func collectWatchFrames(body io.Reader, d time.Duration) []watchSSEFrame {
	var mu sync.Mutex
	var out []watchSSEFrame
	go func() {
		sc := bufio.NewScanner(body)
		var cur watchSSEFrame
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "id:"):
				cur.id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
			case strings.HasPrefix(line, "data:"):
				cur.data = line
			case line == "":
				if cur.data != "" {
					mu.Lock()
					out = append(out, cur)
					mu.Unlock()
				}
				cur = watchSSEFrame{}
			}
		}
	}()
	time.Sleep(d)
	mu.Lock()
	defer mu.Unlock()
	return append([]watchSSEFrame(nil), out...)
}

// TestProjectedCursorParityAcrossSecondaryWatch: a held (suppressed live) t1 comment still takes a
// projected sequence. The live t2 frame's id matches its replayed sequence, the held t1 comment sits
// immediately before it in replay, and a reconnect from that cursor continues with no gap.
func TestProjectedCursorParityAcrossSecondaryWatch(t *testing.T) {
	ts, h := newMixedRoleServer(t)
	t1, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "secondary", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	t2, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "other", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := ts.Client()
	primary := openWatch(t, client, ctx, ts.URL+"/v1/events?for=alpha", projectedMixedTok)
	live := startWatchCollector(primary.Body)
	sec := openWatch(t, client, ctx, ts.URL+"/v1/events?ticket="+t1.ID+"&grace=0s", projectedMixedTok)
	defer func() { _ = sec.Body.Close() }()
	time.Sleep(150 * time.Millisecond)
	watchPostComment(t, ts, provAdminTok, t1.ID, "held-1")
	watchPostComment(t, ts, provAdminTok, t2.ID, "A")
	if !live.waitFor(func(f watchSSEFrame) bool {
		m, ok := watchFrame(f.data)
		return ok && frameIs(m, t2.ID, "comment.created")
	}, 5*time.Second) {
		_ = primary.Body.Close()
		t.Fatal("projected primary got no live id for t2")
	}
	var cursorA string
	for _, f := range live.snapshot() {
		m, ok := watchFrame(f.data)
		if !ok {
			continue
		}
		if frameIs(m, t1.ID, "comment.created") {
			t.Fatalf("projected primary received suppressed t1 comment live: %s", f.data)
		}
		if frameIs(m, t2.ID, "comment.created") {
			cursorA = f.id
		}
	}
	_ = primary.Body.Close()
	if cursorA == "" {
		t.Fatal("projected primary got no live id for t2")
	}
	seqA := cursorSeq(t, cursorA)
	watchPostComment(t, ts, provAdminTok, t1.ID, "held-2")
	watchPostComment(t, ts, provAdminTok, t2.ID, "B")
	// Reconnect from the live cursor of A: replay carries held-2 and B with consecutive sequences.
	rctx, rcancel := context.WithCancel(context.Background())
	defer rcancel()
	replay := openWatch(t, client, rctx, ts.URL+"/v1/events?for=alpha&since="+cursorA, projectedMixedTok)
	defer func() { _ = replay.Body.Close() }()
	var seqs []float64
	for _, f := range collectWatchFrames(replay.Body, 800*time.Millisecond) {
		m, ok := watchFrame(f.data)
		if !ok {
			continue
		}
		s, _ := m["seq"].(float64)
		seqs = append(seqs, s)
		if frameIs(m, t1.ID, "comment.created") && s != float64(seqA+1) {
			t.Fatalf("held-2 replayed at seq %v, want %d", s, seqA+1)
		}
		if frameIs(m, t2.ID, "comment.created") && s != float64(seqA+2) {
			t.Fatalf("B replayed at seq %v, want %d (gap after live cursor)", s, seqA+2)
		}
	}
	if len(seqs) != 2 {
		t.Fatalf("reconnect from %s replayed seqs %v, want exactly held-2 and B", cursorA, seqs)
	}
	// Replay from the start: held-1 sits right before A, so the live sequence of A is counted.
	fromStart := openWatch(t, client, rctx, ts.URL+"/v1/events?for=alpha&since=0", projectedMixedTok)
	defer func() { _ = fromStart.Body.Close() }()
	sawHeld1 := false
	for _, f := range collectWatchFrames(fromStart.Body, 800*time.Millisecond) {
		m, ok := watchFrame(f.data)
		if s, _ := m["seq"].(float64); ok && frameIs(m, t1.ID, "comment.created") && s == float64(seqA-1) {
			sawHeld1 = true
		}
	}
	if !sawHeld1 {
		t.Fatal("replay from start dropped held-1")
	}
}

// cursorSeq returns the sequence part of an "<epoch>:<seq>" cursor.
func cursorSeq(t *testing.T, cursor string) int64 {
	t.Helper()
	i := strings.LastIndex(cursor, ":")
	if i < 0 {
		t.Fatalf("malformed cursor %q", cursor)
	}
	var n int64
	if _, err := fmt.Sscanf(cursor[i+1:], "%d", &n); err != nil {
		t.Fatalf("cursor %q: %v", cursor, err)
	}
	return n
}

// TestProjectedBubbleUpOmitsCursorAndIsolatesProject: the projected attention.pending frame carries no
// id line (it cannot advance the reconnect cursor), and a projected stream for another project
// (for=beta) receives no alpha bubble-up. The beta stream is read continuously from before the
// disconnect, and the assertion waits for a later beta-created ticket on that same stream so a leaked
// bubble-up would have arrived before it.
func TestProjectedBubbleUpOmitsCursorAndIsolatesProject(t *testing.T) {
	ts, h := newMixedRoleServer(t)
	t1, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "secondary", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := ts.Client()
	primary := openWatch(t, client, ctx, ts.URL+"/v1/events?for=alpha", projectedMixedTok)
	defer func() { _ = primary.Body.Close() }()
	alpha := startWatchCollector(primary.Body)
	// The beta observer uses the unbound partner token, an audience member of beta (not its owner, and
	// not bound to alpha), so the stream runs through streamProjectedEvents. It must receive beta's
	// sentinel with a projected cursor and must never receive alpha's bubble-up.
	betaPrimary := openWatch(t, client, ctx, ts.URL+"/v1/events?for=beta", provPartnerTok)
	defer func() { _ = betaPrimary.Body.Close() }()
	beta := startWatchCollector(betaPrimary.Body)
	secCtx, secCancel := context.WithCancel(context.Background())
	sec := openWatch(t, client, secCtx, ts.URL+"/v1/events?ticket="+t1.ID+"&grace=0s", projectedMixedTok)
	time.Sleep(150 * time.Millisecond)
	watchPostComment(t, ts, provAdminTok, t1.ID, "needs-ack")
	secCancel()
	_ = sec.Body.Close()
	if !alpha.waitFor(func(f watchSSEFrame) bool { return frameIsPending(f, t1.ID) }, 5*time.Second) {
		t.Fatalf("alpha projected primary never received attention.pending for %s", t1.ID)
	}
	found := 0
	for _, f := range alpha.snapshot() {
		if !frameIsPending(f, t1.ID) {
			continue
		}
		found++
		if f.id != "" {
			t.Fatalf("attention.pending frame carried id %q; bubble-up must not advance the cursor", f.id)
		}
	}
	if found != 1 {
		t.Fatalf("alpha projected primary got %d attention.pending, want 1", found)
	}
	// The unbound partner reads only public beta tickets; the seed does not persist beta's visibility.
	bf, err := os.OpenFile(filepath.Join(h.Store().Root(), "beta", "project.yaml"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open beta project.yaml: %v", err)
	}
	if _, err := bf.WriteString("visibility: public\n"); err != nil {
		t.Fatalf("write beta visibility: %v", err)
	}
	if err := bf.Close(); err != nil {
		t.Fatalf("close beta project.yaml: %v", err)
	}
	sentinel, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "sentinel", Actor: "project:beta/agent"})
	if err != nil {
		t.Fatalf("CreateTicket sentinel: %v", err)
	}
	watchPostComment(t, ts, provAdminTok, sentinel.ID, "sentinel")
	if !beta.waitFor(func(f watchSSEFrame) bool { return frameHasTicket(f, sentinel.ID) }, 5*time.Second) {
		t.Fatalf("beta stream never delivered sentinel %s; isolation result is not established", sentinel.ID)
	}
	sentinelSeen := false
	for _, f := range beta.snapshot() {
		if frameHasTicket(f, sentinel.ID) {
			sentinelSeen = true
			if !strings.Contains(f.id, "-p") || !strings.Contains(f.id, ":") {
				t.Fatalf("projected beta sentinel frame has non-projected cursor %q", f.id)
			}
		}
	}
	if !sentinelSeen {
		t.Fatalf("beta sentinel %s not found in snapshot", sentinel.ID)
	}
	for _, f := range beta.snapshot() {
		if frameHasTicket(f, t1.ID) {
			t.Fatalf("projected beta stream received alpha ticket frame: %s", f.data)
		}
	}
}

// openWatchHdr is openWatch with extra request headers (trusted-proxy actor and scope seams).
func openWatchHdr(t *testing.T, client *http.Client, ctx context.Context, url, tok string, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// allEventsCommentFrames opens primaryURL as primaryTok (with hdr), opens an optional alpha-token secondary
// on tid, posts a comment on tid as actor, and returns the comment.created frames for tid the primary received.
func allEventsCommentFrames(t *testing.T, ts *httptest.Server, admin, primaryURL, primaryTok, tid, actor string, hdr map[string]string, sec *watchStream) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := ts.Client()
	primary := openWatchHdr(t, client, ctx, ts.URL+primaryURL, primaryTok, hdr)
	defer func() { _ = primary.Body.Close() }()
	if sec != nil {
		s := openWatch(t, client, ctx, ts.URL+sec.url, sec.tok)
		defer func() { _ = s.Body.Close() }()
	}
	time.Sleep(250 * time.Millisecond)
	if st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/comments", admin, actor, "", map[string]any{"body": "ping"}); st != http.StatusCreated {
		t.Fatalf("comment status=%d body=%s", st, raw)
	}
	var out []map[string]any
	for _, line := range collectData(primary.Body, 800*time.Millisecond) {
		if f, ok := watchFrame(line); ok && frameIs(f, tid, "comment.created") {
			out = append(out, f)
		}
	}
	return out
}

// TestAllEventsSecondaryKeepsExplicitFilters: all_events=true with a connected secondary lifts only the
// D-SW2 live suppression. Explicit ?type=, ?kind= and ?status= still filter the primary, and the matching
// control of each filter still delivers.
func TestAllEventsSecondaryKeepsExplicitFilters(t *testing.T) {
	ts, h, admin := watchServerWith(t, true)
	tid := watchTicket(t, ts, admin, "alpha")
	tk, _, err := h.GetTicket(tid, "")
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	sec := &watchStream{"/v1/events?ticket=" + tid + "&owner=alpha&grace=0s", "tok-alpha"}
	cases := []struct {
		query string
		want  bool
	}{
		{"all_events=true&type=comment.created", true},
		{"all_events=true&type=ticket.created", false},
		{"all_events=1&kind=bug", true},
		{"all_events=1&kind=task", false},
		{"all_events=true&status=" + tk.Status, true},
		{"all_events=true&status=no-such-status", false},
	}
	for _, c := range cases {
		got := len(allEventsCommentFrames(t, ts, admin, "/v1/events?for=alpha&"+c.query, admin, tid, "human:matt", nil, sec)) > 0
		if got != c.want {
			t.Fatalf("%s: delivered=%v, want %v", c.query, got, c.want)
		}
	}
}

// TestAllEventsSecondarySelfExclusion: all_events=true keeps self-actor exclusion. A comment authored by
// the primary's own project is withheld unless include_self=true.
func TestAllEventsSecondarySelfExclusion(t *testing.T) {
	ts, _, admin := watchServerWith(t, true)
	tid := watchTicket(t, ts, admin, "alpha")
	sec := &watchStream{"/v1/events?ticket=" + tid + "&owner=alpha&grace=0s", "tok-alpha"}
	if n := len(allEventsCommentFrames(t, ts, admin, "/v1/events?for=alpha&all_events=true", admin, tid, "project:alpha/agent", nil, sec)); n != 0 {
		t.Fatalf("all_events=true delivered %d self-authored comments without include_self", n)
	}
	if n := len(allEventsCommentFrames(t, ts, admin, "/v1/events?for=alpha&all_events=true&include_self=true", admin, tid, "project:alpha/agent", nil, sec)); n != 1 {
		t.Fatalf("all_events=true&include_self=true delivered %d self-authored comments, want 1", n)
	}
}

// TestAllEventsKeepsGate1Quarantine: a quarantined external ticket never reaches an all_events=true --for
// stream, while an ordinary ticket filed during the same stream does.
func TestAllEventsKeepsGate1Quarantine(t *testing.T) {
	ts, h, admin := watchServerWith(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	primary := openWatch(t, ts.Client(), ctx, ts.URL+"/v1/events?for=alpha&all_events=true&type=ticket.created", admin)
	defer func() { _ = primary.Body.Close() }()
	time.Sleep(150 * time.Millisecond)
	q, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "alpha", Actor: "github-sync",
		Ref:  model.ExternalRef{Adapter: "github", Key: "o/a#77", Kind: "issue", URL: "https://github.com/o/a/issues/77"},
		Kind: "bug", Title: "Quarantined external", Body: "untrusted",
		Provenance: "github:o/a", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic,
		SourceRef: "o/a#77", LifecycleState: model.LifecycleQuarantined,
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	ok := watchTicket(t, ts, admin, "alpha")
	var sawQ, sawOK bool
	for _, line := range collectData(primary.Body, 800*time.Millisecond) {
		f, isFrame := watchFrame(line)
		if !isFrame {
			continue
		}
		sawQ = sawQ || f["ticket_id"] == q.ID
		sawOK = sawOK || f["ticket_id"] == ok
	}
	if sawQ {
		t.Fatalf("all_events=true delivered quarantined ticket %s", q.ID)
	}
	if !sawOK {
		t.Fatal("control ticket.created did not reach the all_events=true stream")
	}
}

// TestAllEventsSecondaryTrustedScopeIsolation: under trusted X-Scope-Project, an all_events=true --for=alpha
// stream scoped to beta never receives alpha's comment, while the alpha-scoped control does.
func TestAllEventsSecondaryTrustedScopeIsolation(t *testing.T) {
	ts, _, admin := watchServerWith(t, true)
	tid := watchTicket(t, ts, admin, "alpha")
	sec := &watchStream{"/v1/events?ticket=" + tid + "&owner=alpha&grace=0s", "tok-alpha"}
	beta := allEventsCommentFrames(t, ts, admin, "/v1/events?for=alpha&all_events=true", admin, tid, "human:matt",
		map[string]string{"X-Scope-Project": "beta"}, sec)
	if len(beta) != 0 {
		t.Fatalf("beta-scoped all_events stream received alpha comment: %v", beta)
	}
	alpha := allEventsCommentFrames(t, ts, admin, "/v1/events?for=alpha&all_events=true", admin, tid, "human:matt",
		map[string]string{"X-Scope-Project": "alpha"}, sec)
	if len(alpha) != 1 {
		t.Fatalf("alpha-scoped all_events control got %d comments, want 1", len(alpha))
	}
}

// TestAllEventsSecondaryReadGateHides: all_events=true does not bypass the read gate. A ticket:read
// forbid on alpha hides the secondary's ticket and the comment from the alpha primary; the un-forbidden
// control delivers it.
func TestAllEventsSecondaryReadGateHides(t *testing.T) {
	ts, h, admin := watchServerWith(t, true)
	tid := watchTicket(t, ts, admin, "alpha")
	sec := &watchStream{"/v1/events?ticket=" + tid + "&owner=alpha&grace=0s", "tok-alpha"}
	if n := len(allEventsCommentFrames(t, ts, admin, "/v1/events?for=alpha&all_events=true", "tok-alpha", tid, "human:matt", nil, sec)); n != 1 {
		t.Fatalf("control all_events=true alpha-token stream got %d comments, want 1", n)
	}
	if _, err := h.Store().UpdateProject("alpha", func(p *model.Project) error {
		if p.Policy == nil {
			p.Policy = &model.PolicyConfig{}
		}
		p.Policy.Rules = append(p.Policy.Rules, model.PolicyRule{ID: "alpha-no-ticket-read", Actions: []string{"ticket:read"}, Effect: "forbid", Reason: "test"})
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject(alpha): %v", err)
	}
	if n := len(allEventsCommentFrames(t, ts, admin, "/v1/events?for=alpha&all_events=true", "tok-alpha", tid, "human:matt", nil, sec)); n != 0 {
		t.Fatalf("read-gate forbid did not hide the comment under all_events=true: %d", n)
	}
}

// TestAllEventsProjectedKeepsSanitization: on an audience-view projected stream, all_events=true still
// lifts suppression but delivers the held comment in the same sanitized shape as a plain stream.
func TestAllEventsProjectedKeepsSanitization(t *testing.T) {
	ts, h := newMixedRoleServer(t)
	t1, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "secondary", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	sec := &watchStream{"/v1/events?ticket=" + t1.ID + "&grace=0s", projectedMixedTok}
	plain := allEventsCommentFramesProjected(t, ts, "/v1/events?for=alpha", t1.ID, nil)
	open := allEventsCommentFramesProjected(t, ts, "/v1/events?for=alpha&all_events=true", t1.ID, sec)
	if len(plain) != 1 || len(open) != 1 {
		t.Fatalf("projected comment counts plain=%d all_events=%d, want 1 and 1", len(plain), len(open))
	}
	if fmt.Sprint(sortedKeys(plain[0])) != fmt.Sprint(sortedKeys(open[0])) {
		t.Fatalf("projected all_events frame keys %v differ from plain %v", sortedKeys(open[0]), sortedKeys(plain[0]))
	}
}

// allEventsCommentFramesProjected is allEventsCommentFrames for an audience-view projected caller.
func allEventsCommentFramesProjected(t *testing.T, ts *httptest.Server, primaryURL, tid string, sec *watchStream) []map[string]any {
	t.Helper()
	return allEventsCommentFrames(t, ts, provAdminTok, primaryURL, projectedMixedTok, tid, "human:matt", nil, sec)
}

// sortedKeys returns the keys of m in sorted order.
func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// bubbleUpPending runs one secondary on tid as tok, posts a comment as admin, optionally applies hide
// after the comment is suppressed and before the secondary disconnects, and returns how many
// attention.pending frames for tid the primary receives.
func bubbleUpPending(t *testing.T, ts *httptest.Server, h *hub.Hub, admin, primaryURL, tok, tid string, hide bool) int {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := ts.Client()
	primary := openWatch(t, client, ctx, ts.URL+primaryURL, tok)
	defer func() { _ = primary.Body.Close() }()
	secCtx, secCancel := context.WithCancel(context.Background())
	sec := openWatch(t, client, secCtx, ts.URL+"/v1/events?ticket="+tid+"&grace=0s", tok)
	time.Sleep(150 * time.Millisecond)
	watchPostComment(t, ts, admin, tid, "needs-ack")
	if hide {
		if _, err := h.Store().UpdateProject("alpha", func(p *model.Project) error {
			if p.Policy == nil {
				p.Policy = &model.PolicyConfig{}
			}
			p.Policy.Rules = append(p.Policy.Rules, model.PolicyRule{ID: "alpha-no-ticket-read", Actions: []string{"ticket:read"}, Effect: "forbid", Reason: "test"})
			return nil
		}); err != nil {
			t.Fatalf("UpdateProject(alpha): %v", err)
		}
	}
	secCancel()
	_ = sec.Body.Close()
	// A readable control waits for its frame (bounded, so a loaded machine cannot miss it under a fixed
	// window); a withheld case must prove absence over a full quiet window.
	window := 800 * time.Millisecond
	if !hide {
		window = 10 * time.Second
	}
	n := 0
	for _, line := range collectDataUntil(primary.Body, window, func(lines []string) bool {
		return !hide && slices.ContainsFunc(lines, func(l string) bool { return frameIsPending(watchSSEFrame{data: l}, tid) })
	}) {
		if frameIsPending(watchSSEFrame{data: line}, tid) {
			n++
			if strings.Contains(line, "needs-ack") {
				t.Fatalf("attention.pending leaked the comment body: %s", line)
			}
		}
	}
	return n
}

// TestAttentionPendingWithheldWhenUnreadable: an unpersisted attention.pending (Seq 0) bubble-up is
// delivered to the owner's ordinary stream while the ticket is readable and withheld once a ticket:read
// forbid hides it before the secondary disconnects.
func TestAttentionPendingWithheldWhenUnreadable(t *testing.T) {
	ts, h, admin := watchServerWith(t, true)
	tid := watchTicket(t, ts, admin, "alpha")
	if n := bubbleUpPending(t, ts, h, admin, "/v1/events?for=alpha", "tok-alpha", tid, false); n != 1 {
		t.Fatalf("readable control got %d attention.pending, want 1", n)
	}
	tid2 := watchTicket(t, ts, admin, "alpha")
	if n := bubbleUpPending(t, ts, h, admin, "/v1/events?for=alpha&all_events=true", "tok-alpha", tid2, true); n != 0 {
		t.Fatalf("unreadable ticket got %d attention.pending on ordinary stream, want 0", n)
	}
}

// TestAttentionPendingProjectedWithheldWhenUnreadable: the same withholding holds on a projected stream.
func TestAttentionPendingProjectedWithheldWhenUnreadable(t *testing.T) {
	ts, h := newMixedRoleServer(t)
	t1, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "secondary", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if n := bubbleUpPending(t, ts, h, provAdminTok, "/v1/events?for=alpha", projectedMixedTok, t1.ID, false); n != 1 {
		t.Fatalf("projected readable control got %d attention.pending, want 1", n)
	}
	t2, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "secondary2", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if n := bubbleUpPending(t, ts, h, provAdminTok, "/v1/events?for=alpha&all_events=true", projectedMixedTok, t2.ID, true); n != 0 {
		t.Fatalf("projected unreadable ticket got %d attention.pending, want 0", n)
	}
}

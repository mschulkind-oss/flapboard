package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"
)

// browserMutation sends a JSON write as a signed-in browser: the host-admin human cookie, no
// Authorization header, and the Fetch Metadata the browser attaches to a same-origin request.
func browserMutation(t *testing.T, base, method, path string, cookie *http.Cookie, sfs string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, err := http.NewRequest(method, base+path, bytes.NewReader(b))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if sfs != "" {
		req.Header.Set("Sec-Fetch-Site", sfs)
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	return resp.StatusCode, out
}

// TestNeedsYouBrowserSessionWrites proves the Needs You browser writes (record a response, set or
// clear human_rank and priority) authenticate through the human session, not only bearer tokens.
func TestNeedsYouBrowserSessionWrites(t *testing.T) {
	t.Parallel()
	ts, _, srv := newBindingTestServerSrv(t, nil)
	id := fileRequestAs(t, ts, "tok-rep", "alpha", "session write", nil)
	cookie := &http.Cookie{Name: humanSessionCookieName, Value: srv.signHumanSessionCookie(time.Now())}
	base := ts.URL

	// Without any credential the write is still refused.
	if code, _ := browserMutation(t, base, http.MethodPatch, "/v1/tickets/"+id, nil, "same-origin", map[string]any{"priority": "high"}); code != http.StatusUnauthorized {
		t.Fatalf("anonymous PATCH = %d, want 401", code)
	}
	// A cross-site browser write with the cookie fails the CSRF guard.
	if code, _ := browserMutation(t, base, http.MethodPatch, "/v1/tickets/"+id, cookie, "cross-site", map[string]any{"priority": "high"}); code != http.StatusForbidden {
		t.Fatalf("cross-site PATCH = %d, want 403", code)
	}

	if code, out := browserMutation(t, base, http.MethodPatch, "/v1/tickets/"+id, cookie, "same-origin", map[string]any{"human_rank": 3}); code != http.StatusOK {
		t.Fatalf("session set rank = %d: %v", code, out)
	}
	if code, out := browserMutation(t, base, http.MethodPatch, "/v1/tickets/"+id, cookie, "same-origin", map[string]any{"priority": "high"}); code != http.StatusOK {
		t.Fatalf("session set priority = %d: %v", code, out)
	}
	if code, out := browserMutation(t, base, http.MethodPatch, "/v1/tickets/"+id, cookie, "same-origin", map[string]any{"human_rank": nil}); code != http.StatusOK {
		t.Fatalf("session clear rank = %d: %v", code, out)
	}
	if code, out := browserMutation(t, base, http.MethodPost, "/v1/tickets/"+id+"/responses", cookie, "same-origin", map[string]any{"body": "done", "outcome": "answered", "respondent": "human"}); code < 200 || code >= 300 {
		t.Fatalf("session record response = %d: %v", code, out)
	}
	// The browser's own actor is server-derived; a self-asserted X-Actor cannot pose as someone else.
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/tickets/"+id+"/responses", bytes.NewReader([]byte(`{"body":"x","outcome":"answered","respondent":"human"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("X-Actor", "someone-else")
	req.AddCookie(cookie)
	if resp, err := http.DefaultClient.Do(req); err != nil {
		t.Fatalf("spoofed actor: %v", err)
	} else {
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			t.Fatalf("spoofed-actor response = %d", resp.StatusCode)
		}
	}

	// A plain browser comment is admitted through the human session, attributed to "human", and
	// leaves the request open with no response sidecar.
	openID := fileRequestAs(t, ts, "tok-rep", "alpha", "comment target", nil)
	commentPath := "/v1/tickets/" + openID + "/comments"
	if code, _ := browserMutation(t, base, http.MethodPost, commentPath, nil, "same-origin", map[string]any{"body": "anon"}); code != http.StatusUnauthorized {
		t.Fatalf("anonymous comment = %d, want 401", code)
	}
	if code, _ := browserMutation(t, base, http.MethodPost, commentPath, cookie, "cross-site", map[string]any{"body": "x-site"}); code != http.StatusForbidden {
		t.Fatalf("cross-site comment = %d, want 403", code)
	}
	req, _ = http.NewRequest(http.MethodPost, base+commentPath, bytes.NewReader([]byte(`{"body":"plain note"}`)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("X-Actor", "someone-else")
	req.AddCookie(cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("session comment: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		t.Fatalf("session comment = %d: %s", resp.StatusCode, raw)
	}
	if !bytes.Contains(raw, []byte(`"human"`)) || bytes.Contains(raw, []byte("someone-else")) {
		t.Fatalf("session comment actor not server-derived human: %s", raw)
	}
	if code, out := doBindingReq(t, ts, http.MethodGet, "/v1/tickets/"+openID, "tok-rep", "participant:rep", nil); code != http.StatusOK || out["status"] != "open" {
		t.Fatalf("ticket after plain comment = %d status %v, want open", code, out["status"])
	} else if _, has := out["latest_outcome"]; has {
		t.Fatalf("plain comment must not set latest_outcome: %v", out["latest_outcome"])
	}

	// Bearer writes keep working unchanged.
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-maint", "participant:maint", map[string]any{"human_rank": 5}); code != http.StatusOK {
		t.Fatalf("bearer set rank = %d: %v", code, out)
	}
}

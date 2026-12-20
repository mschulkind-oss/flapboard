package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// postReleaseEvent posts one version marker with the given bearer token and actor.
func postReleaseEvent(t *testing.T, url, token, actor string, body string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url+"/v1/release-events", bytes.NewReader([]byte(body)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /v1/release-events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

// TestReleaseEventRouteRecordsOptInEventsAndRefuses proves the route records tag.created and
// release.published as ticketless events reached only by a filter that names the type, and returns
// the documented codes for scope, body, and adoption refusals.
func TestReleaseEventRouteRecordsOptInEventsAndRefuses(t *testing.T) {
	t.Parallel()
	ts, srv, _, idx := newPolicyTestServerIndexed(t, false)
	srv.tokens = append(srv.tokens, config.ResolvedToken{
		Name:     "alpha-only",
		Value:    "tok-alpha",
		Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleMaintainer}},
	})
	rev := "6666666666666666666666666666666666666666"

	status, raw := postReleaseEvent(t, ts.URL, "tok-alpha", "project:alpha",
		`{"type":"tag.created","project":"alpha","repository":"o/r","tag":"v1.4.0","revision":"`+rev+`"}`)
	if status != http.StatusCreated {
		t.Fatalf("tag: status = %d body=%s, want 201", status, raw)
	}
	var ev model.Event
	if err := json.Unmarshal(raw, &ev); err != nil || ev.Type != index.TagCreatedEventType || ev.TicketID != "" {
		t.Fatalf("event = %s (%v), want project-level tag.created", raw, err)
	}
	if status, _ := postReleaseEvent(t, ts.URL, "tok-alpha", "project:alpha",
		`{"type":"release.published","project":"alpha","repository":"o/r","tag":"v1.4.0","name":"1.4","url":"https://e.com/r","prerelease":true}`); status != http.StatusCreated {
		t.Fatalf("release: status = %d, want 201", status)
	}

	// Typed filters see only their own type; an untyped filter sees neither.
	rel, err := idx.EventsSince(0, index.EventFilter{Types: []string{index.ReleasePublishedEventType}})
	if err != nil || len(rel) != 1 {
		t.Fatalf("release replay = %d events (%v), want 1", len(rel), err)
	}
	tags, err := idx.EventsSince(0, index.EventFilter{Types: []string{index.TagCreatedEventType}})
	if err != nil || len(tags) != 1 {
		t.Fatalf("tag replay = %d events (%v), want 1", len(tags), err)
	}
	if all, _ := idx.EventsSince(0, index.EventFilter{ForProjects: []string{"alpha"}}); len(all) != 0 {
		t.Fatalf("default duty filter received %d version events, want 0", len(all))
	}

	refusals := []struct {
		name, body, token string
		want              int
		code              string
	}{
		{"bound token, other project", `{"type":"tag.created","project":"beta","repository":"o/r","tag":"v1","revision":"` + rev + `"}`, "tok-alpha", http.StatusForbidden, "project_out_of_scope"},
		{"explicit null url on tag", `{"type":"tag.created","project":"alpha","repository":"o/r","tag":"v2","revision":"` + rev + `","url":null}`, "tok-alpha", http.StatusBadRequest, "invalid_release_event"},
		{"explicit null prerelease on tag", `{"type":"tag.created","project":"alpha","repository":"o/r","tag":"v2","revision":"` + rev + `","prerelease":null}`, "tok-alpha", http.StatusBadRequest, "invalid_release_event"},
		{"explicit empty name on tag", `{"type":"tag.created","project":"alpha","repository":"o/r","tag":"v2","revision":"` + rev + `","name":""}`, "tok-alpha", http.StatusBadRequest, "invalid_release_event"},
		{"explicit false prerelease on tag", `{"type":"tag.created","project":"alpha","repository":"o/r","tag":"v2","revision":"` + rev + `","prerelease":false}`, "tok-alpha", http.StatusBadRequest, "invalid_release_event"},
		{"wrong JSON type", `{"type":"release.published","project":"alpha","repository":"o/r","tag":"v2","prerelease":"yes"}`, "tok-alpha", http.StatusBadRequest, "invalid_json"},
		{"malformed JSON", `{"type":`, "tok-alpha", http.StatusBadRequest, "invalid_json"},
		{"unadopted project", `{"type":"tag.created","project":"ghost","repository":"o/r","tag":"v1","revision":"` + rev + `"}`, "tok-alpha", http.StatusForbidden, "project_out_of_scope"},
		{"inbox", `{"type":"tag.created","project":"inbox","repository":"o/r","tag":"v1","revision":"` + rev + `"}`, "tok-alpha", http.StatusForbidden, "project_out_of_scope"},
	}
	// The hub admin token is unbound, so an unadopted project reaches the adoption check (404) and
	// inbox is refused (400) instead of failing scope.
	if status, raw := postReleaseEvent(t, ts.URL, "tok-hub", "project:alpha",
		`{"type":"tag.created","project":"ghost","repository":"o/r","tag":"v1","revision":"`+rev+`"}`); status != http.StatusNotFound {
		t.Fatalf("unadopted project: status = %d body=%s, want 404", status, raw)
	}
	if status, raw := postReleaseEvent(t, ts.URL, "tok-hub", "project:alpha",
		`{"type":"tag.created","project":"inbox","repository":"o/r","tag":"v1","revision":"`+rev+`"}`); status != http.StatusBadRequest {
		t.Fatalf("inbox: status = %d body=%s, want 400", status, raw)
	}
	for _, c := range refusals {
		status, raw := postReleaseEvent(t, ts.URL, c.token, "project:alpha", c.body)
		if status != c.want {
			t.Fatalf("%s: status = %d body=%s, want %d", c.name, status, raw, c.want)
		}
		var e struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(raw, &e); err == nil && e.Error.Code != "" && e.Error.Code != c.code {
			t.Fatalf("%s: code = %q, want %q", c.name, e.Error.Code, c.code)
		}
	}
}

// TestReleaseEventLiveStreamDeliversOnlyToTypedSubscribers proves a live release.published reaches a
// subscriber that names the type and never reaches an untyped default stream.
func TestReleaseEventLiveStreamDeliversOnlyToTypedSubscribers(t *testing.T) {
	t.Parallel()
	ts, _, _, _ := newPolicyTestServerIndexed(t, false)
	typed := openEventStream(t, ts, "tok-hub", "since=0&type=release.published")
	untyped := openEventStream(t, ts, "tok-hub", "since=0")
	rev := "7777777777777777777777777777777777777777"
	if status, raw := postReleaseEvent(t, ts.URL, "tok-hub", "project:alpha",
		`{"type":"tag.created","project":"alpha","repository":"o/r","tag":"v9","revision":"`+rev+`"}`); status != http.StatusCreated {
		t.Fatalf("tag: status = %d body=%s", status, raw)
	}
	if status, raw := postReleaseEvent(t, ts.URL, "tok-hub", "project:alpha",
		`{"type":"release.published","project":"alpha","repository":"o/r","tag":"v9"}`); status != http.StatusCreated {
		t.Fatalf("release: status = %d body=%s", status, raw)
	}
	got := collectUntil(t, typed, "release.published")
	if anyContains(got, "tag.created") {
		t.Fatalf("release-typed stream received tag.created: %+v", got)
	}
	if status, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", "tok-hub", "project:alpha", "", map[string]any{"project": "alpha", "kind": "task", "title": "after release"}); status != http.StatusCreated {
		t.Fatalf("ticket: status = %d body=%s, want 201", status, raw)
	}
	// Drain the untyped stream for a fixed window: it must never carry the release.
	window := time.After(500 * time.Millisecond)
	sawTicket := false
	for drained := false; !drained; {
		select {
		case m, ok := <-untyped:
			if !ok {
				drained = true
				break
			}
			if strings.Contains(m.data, "release.published") {
				t.Fatalf("untyped stream received release.published: %+v", m)
			}
			if strings.Contains(m.data, "ticket.created") {
				sawTicket = true
			}
		case <-window:
			drained = true
		}
	}
	if !sawTicket {
		t.Fatal("untyped stream must still receive a later ticket.created")
	}
}

// TestReleaseEventRouteRefusesUnboundScopeAndPolicy proves a ScopeProject mismatch and a policy
// denial both refuse the route before recording anything.
func TestReleaseEventRouteRefusesUnboundScopeAndPolicy(t *testing.T) {
	t.Parallel()
	ts, srv, _, idx := newPolicyTestServerIndexed(t, true)
	srv.tokens = append(srv.tokens, config.ResolvedToken{
		Name:     "viewer-only",
		Value:    "tok-viewer",
		Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleViewer}},
	})
	rev := "8888888888888888888888888888888888888888"
	body := `{"type":"tag.created","project":"alpha","repository":"o/r","tag":"v1","revision":"` + rev + `"}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/release-events", bytes.NewReader([]byte(body)))
	req.Header.Set("Authorization", "Bearer tok-hub")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Scope-Project", "beta")
	req.Header.Set("X-Actor", "project:alpha")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("scoped POST: %v", err)
	}
	if resp.StatusCode != http.StatusForbidden {
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		t.Fatalf("scope mismatch: status = %d, want 403 body=%s", resp.StatusCode, raw)
	}
	_ = resp.Body.Close()
	if status, raw := postReleaseEvent(t, ts.URL, "tok-viewer", "project:alpha", body); status != http.StatusForbidden {
		t.Fatalf("viewer: status = %d body=%s, want 403", status, raw)
	}
	if rows, _ := idx.EventsSince(0, index.EventFilter{Types: []string{index.TagCreatedEventType}}); len(rows) != 0 {
		t.Fatalf("refused posts recorded %d tag.created events", len(rows))
	}
}

package server

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func compositeFixture(t *testing.T) (string, string, *hub.Hub, string) {
	t.Helper()
	ts, token, h := newTestServer(t, false)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "proj", DisplayName: "proj"}); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "proj", Kind: "bug", Title: "Batch", Actor: "proj/agent"})
	if err != nil {
		t.Fatal(err)
	}
	return ts.URL, token, h, tk.ID
}

func TestTicketChangesRoute(t *testing.T) {
	t.Parallel()
	base, token, h, id := compositeFixture(t)
	c := http.DefaultClient
	url := base + "/v1/tickets/" + id + "/changes"

	code, body := doReq(t, c, http.MethodPost, url, token, "proj/agent", "", map[string]any{"status": "in_progress", "comment": "starting"})
	if code != http.StatusOK {
		t.Fatalf("happy path %d: %s", code, body)
	}
	var resp map[string]any
	_ = json.Unmarshal(body, &resp)
	if resp["comment_id"] != "c1" || resp["status"] != "in_progress" {
		t.Fatalf("response = %v", resp)
	}

	cases := []struct {
		name    string
		payload any
		status  int
		code    string
	}{
		{"blank comment", map[string]any{"status": "open", "comment": "  "}, 400, "comment_failed"},
		{"no update field", map[string]any{"comment": "x"}, 400, "invalid_request"},
		{"wrong type", map[string]any{"status": 123, "comment": "x"}, 400, "invalid_json"},
		{"reserved key", map[string]any{"status": "open", "comment": "x", "request": map[string]any{}}, 400, "reserved_key"},
	}
	for _, tc := range cases {
		code, body := doReq(t, c, http.MethodPost, url, token, "proj/agent", "", tc.payload)
		var e map[string]any
		_ = json.Unmarshal(body, &e)
		if code != tc.status || !strings.Contains(string(body), tc.code) {
			t.Fatalf("%s: %d %s", tc.name, code, body)
		}
	}
	// None of the rejected requests wrote a comment.
	_, comments, _ := h.GetTicket(id, "")
	if len(comments) != 1 {
		t.Fatalf("comments = %d, want 1", len(comments))
	}

	code, body = doReq(t, c, http.MethodPost, base+"/v1/tickets/PROJ-999/changes", token, "proj/agent", "", map[string]any{"status": "open", "comment": "x"})
	if code != http.StatusNotFound || !strings.Contains(string(body), "not_found") {
		t.Fatalf("missing ticket: %d %s", code, body)
	}

	// An invalid status posts the comment (as POST then a failed PATCH does) and reports the update error.
	code, body = doReq(t, c, http.MethodPost, url, token, "proj/agent", "", map[string]any{"status": "bogus", "comment": "kept"})
	if code != http.StatusBadRequest || !strings.Contains(string(body), "update_failed") {
		t.Fatalf("invalid status: %d %s", code, body)
	}
	_, comments, _ = h.GetTicket(id, "")
	if len(comments) != 2 {
		t.Fatalf("comments after failed update = %d, want 2", len(comments))
	}
}

type batchFrame struct {
	comment string
	name    string
	data    map[string]any
}

func readFrames(t *testing.T, sc *bufio.Scanner, n int) []batchFrame {
	t.Helper()
	var out []batchFrame
	var cur batchFrame
	for len(out) < n && sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, ":"):
			out = append(out, batchFrame{comment: strings.TrimSpace(strings.TrimPrefix(line, ":"))})
		case strings.HasPrefix(line, "event:"):
			cur.name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			_ = json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &cur.data)
		case line == "" && cur.name != "":
			out = append(out, cur)
			cur = batchFrame{}
		}
	}
	if len(out) < n {
		t.Fatalf("got %d frames, want %d: %+v", len(out), n, out)
	}
	return out
}

func openEvents(t *testing.T, ctx context.Context, base, token, query string) *bufio.Scanner {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/events"+query, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return bufio.NewScanner(resp.Body)
}

func TestEventsStreamMarksBatchMore(t *testing.T) {
	t.Parallel()
	base, token, h, id := compositeFixture(t)
	head, _ := h.Index().HeadSeq()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Live: subscribe with a cursor (so the stream emits its end-of-replay keepalive first).
	all := openEvents(t, ctx, base, token, "?since="+h.Epoch()+":"+itoa(head))
	statusOnly := openEvents(t, ctx, base, token, "?since="+h.Epoch()+":"+itoa(head)+"&type=ticket.status_changed")
	if f := readFrames(t, all, 1); f[0].comment != "keepalive" {
		t.Fatalf("want end-of-replay keepalive, got %+v", f)
	}
	if f := readFrames(t, statusOnly, 1); f[0].comment != "keepalive" {
		t.Fatalf("want end-of-replay keepalive, got %+v", f)
	}

	if _, _, err := h.UpdateTicketWithComment(id, hub.UpdateWithCommentInput{
		Update:  hub.UpdateTicketInput{Status: strPtr("in_progress"), Actor: "proj/agent"},
		Comment: "go",
	}); err != nil {
		t.Fatal(err)
	}
	f := readFrames(t, all, 2)
	if f[0].name != "comment.created" || f[0].data["batch_more"] != true {
		t.Fatalf("first live frame = %+v", f[0])
	}
	if f[1].name != "ticket.status_changed" || f[1].data["batch_more"] != nil {
		t.Fatalf("second live frame = %+v", f[1])
	}
	if p, _ := f[1].data["payload"].(map[string]any); p["batch"] == nil {
		t.Fatalf("payload.batch missing: %+v", f[1].data)
	}
	// A filter that keeps one event of the batch delivers it without batch_more.
	g := readFrames(t, statusOnly, 1)
	if g[0].name != "ticket.status_changed" || g[0].data["batch_more"] != nil {
		t.Fatalf("filtered frame = %+v", g[0])
	}

	// Replay from before the batch: both events, batch_more on the first, then the keepalive.
	replay := openEvents(t, ctx, base, token, "?since="+h.Epoch()+":"+itoa(head))
	r := readFrames(t, replay, 3)
	if r[0].name != "comment.created" || r[0].data["batch_more"] != true || r[1].data["batch_more"] != nil || r[2].comment != "keepalive" {
		t.Fatalf("replay frames = %+v", r)
	}
	// Replay starting between the two events delivers the second without batch_more.
	mid := openEvents(t, ctx, base, token, "?since="+h.Epoch()+":"+itoa(head+1))
	m := readFrames(t, mid, 2)
	if m[0].name != "ticket.status_changed" || m[0].data["batch_more"] != nil || m[1].comment != "keepalive" {
		t.Fatalf("mid replay frames = %+v", m)
	}
}

func TestBatchRunsGroupsConsecutiveBatchEvents(t *testing.T) {
	t.Parallel()
	b := func(id string) model.Event {
		return model.Event{Payload: map[string]any{"batch": map[string]any{"id": id}}}
	}
	runs := batchRuns([]model.Event{{}, b("A:c1"), b("A:c1"), {}, b("B:c1")})
	if len(runs) != 4 || len(runs[1]) != 2 {
		t.Fatalf("runs = %+v", runs)
	}
}

func strPtr(s string) *string { return &s }

func itoa(n int64) string {
	return strings.TrimSpace(strings.Replace(jsonNum(n), "\n", "", -1))
}

func jsonNum(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

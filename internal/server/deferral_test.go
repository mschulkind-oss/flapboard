package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestDeferHTTPValidationVisibilityAndSSEExpiry(t *testing.T) {
	ts, token, h := newTestServer(t, true)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "alpha", Actor: "human"}); err != nil {
		t.Fatalf("adopt alpha: %v", err)
	}
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "beta", Actor: "human"}); err != nil {
		t.Fatalf("adopt beta: %v", err)
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "alpha",
		Title:   "Triage handoff ticket",
		Kind:    "bug",
		Actor:   "project:beta/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}

	doJSON := func(method, path, actor string, body any) (int, string) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, ts.URL+path, rdr)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if actor != "" {
			req.Header.Set("X-Actor", actor)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(raw)
	}

	// Fetch attention and verify additive revision token is populated.
	code, body := doJSON(http.MethodGet, "/v1/attention?for=alpha", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention status=%d body=%s", code, body)
	}
	var attResp struct {
		Items         []model.AttentionItem `json:"items"`
		DeferredCount int                   `json:"deferred_count"`
	}
	if err := json.Unmarshal([]byte(body), &attResp); err != nil {
		t.Fatalf("decode attention: %v", err)
	}
	if len(attResp.Items) != 1 || attResp.Items[0].Revision == "" || attResp.DeferredCount != 0 {
		t.Fatalf("unexpected attention response: %+v", attResp)
	}
	rev := attResp.Items[0].Revision

	// Validation errors: missing actor, non-project actor, bad revision, bad TTL.
	if c, b := doJSON(http.MethodPost, "/v1/tickets/"+tk.ID+"/defer", "", map[string]any{"revision": rev}); c != http.StatusBadRequest || !strings.Contains(b, "missing_actor") {
		t.Fatalf("expected 400 missing_actor, got %d %s", c, b)
	}
	if c, b := doJSON(http.MethodPost, "/v1/tickets/"+tk.ID+"/defer", "human:matt", map[string]any{"revision": rev}); c != http.StatusBadRequest || !strings.Contains(b, "invalid_actor") {
		t.Fatalf("expected 400 invalid_actor, got %d %s", c, b)
	}
	if c, b := doJSON(http.MethodPost, "/v1/tickets/"+tk.ID+"/defer", "project:alpha/agent", map[string]any{"revision": "bad"}); c != http.StatusBadRequest || !strings.Contains(b, "invalid_revision") {
		t.Fatalf("expected 400 invalid_revision, got %d %s", c, b)
	}
	for _, badTTL := range []string{"", "0s", "-5s", "48h", "nope"} {
		if c, b := doJSON(http.MethodPost, "/v1/tickets/"+tk.ID+"/defer", "project:alpha/agent", map[string]any{"revision": rev, "ttl": badTTL}); c != http.StatusBadRequest || !strings.Contains(b, "invalid_ttl") {
			t.Fatalf("ttl=%q: expected 400 invalid_ttl, got %d %s", badTTL, c, b)
		}
	}

	// Defer with default TTL, then verify hidden + deferred_count=1 and visible with include_deferred=1.
	if c, b := doJSON(http.MethodPost, "/v1/tickets/"+tk.ID+"/defer", "project:alpha/agent", map[string]any{"revision": rev}); c != http.StatusOK || !strings.Contains(b, `"deferred":true`) {
		t.Fatalf("expected 200 deferred:true, got %d %s", c, b)
	}
	_, hiddenBody := doJSON(http.MethodGet, "/v1/attention?for=alpha", "", nil)
	attResp = struct {
		Items         []model.AttentionItem `json:"items"`
		DeferredCount int                   `json:"deferred_count"`
	}{}
	if err := json.Unmarshal([]byte(hiddenBody), &attResp); err != nil {
		t.Fatalf("decode hidden attention: %v", err)
	}
	if len(attResp.Items) != 0 || attResp.DeferredCount != 1 {
		t.Fatalf("expected 0 items and deferred_count=1, got %+v", attResp)
	}
	_, incBody := doJSON(http.MethodGet, "/v1/attention?for=alpha&include_deferred=1", "", nil)
	attResp = struct {
		Items         []model.AttentionItem `json:"items"`
		DeferredCount int                   `json:"deferred_count"`
	}{}
	if err := json.Unmarshal([]byte(incBody), &attResp); err != nil {
		t.Fatalf("decode include_deferred attention: %v", err)
	}
	if len(attResp.Items) != 1 || attResp.Items[0].Deferral == nil || attResp.Items[0].Deferral.Revision != rev {
		t.Fatalf("expected deferred item metadata, got %+v", attResp)
	}

	// DELETE /defer cancels idempotently.
	if c, b := doJSON(http.MethodDelete, "/v1/tickets/"+tk.ID+"/defer", "project:alpha/agent", nil); c != http.StatusOK || !strings.Contains(b, `"cancelled":true`) {
		t.Fatalf("expected cancelled:true, got %d %s", c, b)
	}
	if c, b := doJSON(http.MethodDelete, "/v1/tickets/"+tk.ID+"/defer", "project:alpha/agent", nil); c != http.StatusOK || !strings.Contains(b, `"cancelled":false`) {
		t.Fatalf("expected cancelled:false, got %d %s", c, b)
	}

	// Live SSE delivery on short TTL expiry: must omit SSE `id:` line and carry deferral_expired:true.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sseReq, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?for=alpha", nil)
	if err != nil {
		t.Fatalf("new SSE req: %v", err)
	}
	sseReq.Header.Set("Authorization", "Bearer "+token)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE connect: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()

	// Defer for 80ms after stream is connected.
	if c, b := doJSON(http.MethodPost, "/v1/tickets/"+tk.ID+"/defer", "project:alpha/agent", map[string]any{"revision": rev, "ttl": "80ms"}); c != http.StatusOK {
		t.Fatalf("short defer failed: %d %s", c, b)
	}

	sc := bufio.NewScanner(sseResp.Body)
	var curID, curEvent, curData string
	gotExpiry := false
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if curEvent == hub.AttentionPendingEventType && strings.Contains(curData, `"deferral_expired":true`) {
				if curID != "" {
					t.Fatalf("live attention.pending must omit SSE id: line, got id=%q", curID)
				}
				if !strings.Contains(curData, `"revision":"`) {
					t.Fatalf("live expiry attention.pending must carry revision, got %s", curData)
				}
				gotExpiry = true
				break
			}
			curID, curEvent, curData = "", "", ""
			continue
		}
		switch {
		case strings.HasPrefix(line, "id:"):
			curID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "event:"):
			curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			curData = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		}
	}
	if !gotExpiry {
		t.Fatalf("did not receive live attention.pending expiry frame (err=%v)", sc.Err())
	}

	// A legacy attention decoder knows neither revision nor deferral fields.
	// It still sees the server-filtered list and can recover by sequence alone.
	legacyItems := func(body string) []struct {
		TicketID string `json:"ticket_id"`
		Seq      int64  `json:"latest_seq"`
	} {
		t.Helper()
		var response struct {
			Items []struct {
				TicketID string `json:"ticket_id"`
				Seq      int64  `json:"latest_seq"`
			} `json:"items"`
		}
		if err := json.Unmarshal([]byte(body), &response); err != nil {
			t.Fatalf("decode legacy attention: %v", err)
		}
		return response.Items
	}
	before := legacyItems(body)
	if len(before) != 1 || len(legacyItems(hiddenBody)) != 0 {
		t.Fatal("legacy decoder did not observe server-side suppression")
	}
	code, recovered := doJSON(http.MethodGet, "/v1/attention?for=alpha", "", nil)
	after := legacyItems(recovered)
	if code != http.StatusOK || len(after) != 1 || after[0].TicketID != tk.ID || after[0].Seq <= before[0].Seq {
		t.Fatalf("legacy expiry recovery: status=%d before=%+v after=%+v", code, before, after)
	}

	// Mutating ticket makes old rev return 409 revision_changed.
	if _, _, _, err := h.AddComment(tk.ID, hub.AddCommentInput{Body: "newer", Actor: "project:beta/agent"}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if c, b := doJSON(http.MethodPost, "/v1/tickets/"+tk.ID+"/defer", "project:alpha/agent", map[string]any{"revision": rev}); c != http.StatusConflict || !strings.Contains(b, "revision_changed") {
		t.Fatalf("expected 409 revision_changed, got %d %s", c, b)
	}
}

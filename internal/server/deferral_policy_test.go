package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestDeferPolicyCrossProjectOversizedStaleAndClear(t *testing.T) {
	ts, token, h := newTestServer(t, true)
	for _, slug := range []string{"alpha", "beta"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, Actor: "human"}); err != nil {
			t.Fatalf("adopt %s: %v", slug, err)
		}
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "Policy ticket", Kind: "bug", Actor: "human"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	var doScoped func(method, path, actor, scope string, raw []byte) (int, string)
	do := func(method, path, actor string, raw []byte) (int, string) {
		return doScoped(method, path, actor, "", raw)
	}
	doScoped = func(method, path, actor, scope string, raw []byte) (int, string) {
		t.Helper()
		var rdr io.Reader
		if raw != nil {
			rdr = bytes.NewReader(raw)
		}
		req, err := http.NewRequest(method, ts.URL+path, rdr)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if actor != "" {
			req.Header.Set("X-Actor", actor)
		}
		if scope != "" {
			req.Header.Set("X-Scope-Project", scope)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	attention := func() (rev string, n int) {
		_, body := do(http.MethodGet, "/v1/attention?for=alpha", "", nil)
		var out struct {
			Items []model.AttentionItem `json:"items"`
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil || len(out.Items) == 0 {
			t.Fatalf("attention: err=%v body=%s", err, body)
		}
		return out.Items[0].Revision, len(out.Items)
	}
	rev, _ := attention()

	// Cross-project actor cannot defer alpha's duty: indistinguishable 404.
	if c, b := doScoped(http.MethodPost, "/v1/tickets/"+tk.ID+"/defer", "project:beta/agent", "beta", []byte(`{"revision":"`+rev+`"}`)); c != http.StatusNotFound {
		t.Fatalf("cross-project defer: want 404, got %d %s", c, b)
	}
	if c, b := doScoped(http.MethodDelete, "/v1/tickets/"+tk.ID+"/defer", "project:beta/agent", "beta", nil); c != http.StatusNotFound {
		t.Fatalf("cross-project cancel: want 404, got %d %s", c, b)
	}

	// Oversized body is rejected before decoding.
	big := []byte(`{"revision":"` + strings.Repeat("a", 70<<10) + `"}`)
	if c, b := do(http.MethodPost, "/v1/tickets/"+tk.ID+"/defer", "project:alpha/agent", big); c != http.StatusBadRequest || !strings.Contains(b, "invalid_body") {
		t.Fatalf("oversized: want 400 invalid_body, got %d %s", c, b)
	}

	// Stale revision explains the current token.
	_, _, _, err = h.AddComment(tk.ID, hub.AddCommentInput{Body: "newer", Actor: "project:beta/agent"})
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	newRev, _ := attention()
	if c, b := do(http.MethodPost, "/v1/tickets/"+tk.ID+"/defer", "project:alpha/agent", []byte(`{"revision":"`+rev+`"}`)); c != http.StatusConflict || !strings.Contains(b, "revision_changed") || !strings.Contains(b, "current revision is "+tk.ID+"~") {
		t.Fatalf("stale: want 409 revision_changed with current token, got %d %s", c, b)
	}

	// Clear attention, then defer reports no_pending_attention.
	if _, err := h.AckTicket(tk.ID, "project:alpha/agent", "alpha"); err != nil {
		t.Fatalf("AckTicket: %v", err)
	}
	if c, b := do(http.MethodPost, "/v1/tickets/"+tk.ID+"/defer", "project:alpha/agent", []byte(`{"revision":"`+newRev+`"}`)); c != http.StatusOK || !strings.Contains(b, `"reason":"no_pending_attention"`) || !strings.Contains(b, `"deferred":false`) {
		t.Fatalf("clear: want 200 no_pending_attention, got %d %s", c, b)
	}
}

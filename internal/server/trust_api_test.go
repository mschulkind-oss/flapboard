package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func trustBody(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return out
}

func postTrust(t *testing.T, ts *httptest.Server, path, token, body string, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	return resp
}

func getTrust(t *testing.T, ts *httptest.Server, path, token string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return resp
}

func TestTrustChangeRoutesAttributionAndRefusals(t *testing.T) {
	t.Parallel()
	ts, srv, h := newPolicyTestServer(t, true)
	srv.tokens = append(srv.tokens,
		config.ResolvedToken{Name: "trust-alpha", Value: "tok-trust", Kind: "project", Projects: []string{"alpha"}, TrustChanger: true},
		config.ResolvedToken{Name: "trust-hub", Value: "tok-trust-hub", TrustChanger: true},
	)
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "bug", Title: "Trust me", Actor: "test", Body: "body"})
	if err != nil {
		t.Fatal(err)
	}
	_, c, _, err := h.AddComment(tk.ID, hub.AddCommentInput{Body: "reply", Actor: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	ticketPath := fmt.Sprintf("/v1/tickets/%s/trust", tk.ID)
	commentPath := fmt.Sprintf("/v1/tickets/%s/comments/%s/trust", tk.ID, c.ID)
	good := `{"trust":"peer","reason":"reviewed"}`

	// Plain hub-admin bearer tokens are not trust changers, so the change uses a trust_changer token.
	// Caller-supplied attribution is ignored; the server-derived principal is recorded.
	resp := postTrust(t, ts, ticketPath, "tok-trust-hub", `{"trust":"peer","reason":"reviewed","actor":"mallory","actor_kind":"rule","rule_id":"x","source_ref":"evil"}`, map[string]string{"X-Actor": "mallory"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hub ticket trust status = %d", resp.StatusCode)
	}
	out := trustBody(t, resp)
	rec := out["trust_change"].(map[string]any)
	if rec["actor"] == "mallory" || rec["actor"] == "" {
		t.Fatalf("caller-supplied actor was recorded: %v", rec)
	}
	if rec["actor_kind"] == "rule" || (rec["rule_id"] != nil && rec["rule_id"] != "") {
		t.Fatalf("caller-supplied rule attribution was recorded: %v", rec)
	}

	// Unchanged trust is refused as trust_unchanged.
	if r := postTrust(t, ts, ticketPath, "tok-trust-hub", good, nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("no-op trust status = %d, want 400", r.StatusCode)
	}

	// Validation: bad trust, empty reason.
	if r := postTrust(t, ts, ticketPath, "tok-trust-hub", `{"trust":"bogus","reason":"x"}`, nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid trust status = %d, want 400", r.StatusCode)
	}
	if r := postTrust(t, ts, ticketPath, "tok-trust-hub", `{"trust":"trusted","reason":"  "}`, nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("empty reason status = %d, want 400", r.StatusCode)
	}

	// Unauthorized callers: no credentials, and a bound agent without trust_changer.
	if r := postTrust(t, ts, ticketPath, "", good, nil); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous status = %d, want 401", r.StatusCode)
	}
	if r := postTrust(t, ts, ticketPath, "tok-alpha", good, nil); r.StatusCode != http.StatusForbidden {
		t.Fatalf("non-trust_changer status = %d, want 403", r.StatusCode)
	}

	// A trust_changer agent may change comment trust within its project.
	if r := postTrust(t, ts, commentPath, "tok-trust", good, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("trust_changer comment status = %d, want 200", r.StatusCode)
	}
	// Malformed comment id.
	if r := postTrust(t, ts, fmt.Sprintf("/v1/tickets/%s/comments/zz/trust", tk.ID), "tok-trust-hub", good, nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed cid status = %d, want 400", r.StatusCode)
	}

	// History: GET returns both changes, a comment filter narrows to the comment, and an empty list is [].
	hist := trustBody(t, getTrust(t, ts, fmt.Sprintf("/v1/tickets/%s/trust-history", tk.ID), "tok-hub"))
	if entries, _ := hist["entries"].([]any); len(entries) != 2 {
		t.Fatalf("ticket history entries = %v, want 2", hist["entries"])
	}
	cHist := trustBody(t, getTrust(t, ts, fmt.Sprintf("/v1/tickets/%s/trust-history?comment=%s", tk.ID, c.ID), "tok-hub"))
	if entries, _ := cHist["entries"].([]any); len(entries) != 1 {
		t.Fatalf("comment history entries = %v, want 1", cHist["entries"])
	}
	if r := getTrust(t, ts, fmt.Sprintf("/v1/tickets/%s/trust-history?comment=zz", tk.ID), "tok-hub"); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed history cid status = %d, want 400", r.StatusCode)
	}
}

func TestTrustHistoryOutOfScopeIsNotFound(t *testing.T) {
	t.Parallel()
	ts, srv, h := newPolicyTestServer(t, true)
	srv.tokens = append(srv.tokens, config.ResolvedToken{Name: "beta-only", Value: "tok-beta", Kind: "project", Projects: []string{"beta"}})
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "bug", Title: "Alpha only", Actor: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if r := getTrust(t, ts, fmt.Sprintf("/v1/tickets/%s/trust-history", tk.ID), "tok-beta"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("out-of-scope history status = %d, want 404", r.StatusCode)
	}
	if r := postTrust(t, ts, fmt.Sprintf("/v1/tickets/%s/trust", tk.ID), "tok-beta", `{"trust":"peer","reason":"x"}`, nil); r.StatusCode != http.StatusNotFound {
		t.Fatalf("out-of-scope trust status = %d, want 404", r.StatusCode)
	}
}

func TestTrustChangeSurvivesDeleteDBReindex(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	open := func() *hub.Hub {
		st, err := store.NewMarkdownStore(storeDir)
		if err != nil {
			t.Fatal(err)
		}
		idx, err := index.Open(dbPath + "?_synchronous=OFF")
		if err != nil {
			t.Fatal(err)
		}
		cfg := &config.Config{StoreDir: storeDir, DBPath: dbPath, Tokens: []config.TokenEntry{{Name: "hub", Value: "tok-hub", TrustChanger: true}}}
		h, err := hub.New(cfg, st, idx)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	h := open()
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "alpha", Actor: "test"}); err != nil {
		t.Fatal(err)
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "bug", Title: "Round trip", Actor: "test"})
	if err != nil {
		t.Fatal(err)
	}
	_, c, _, err := h.AddComment(tk.ID, hub.AddCommentInput{Body: "reply", Actor: "bob"})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(h, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	if r := postTrust(t, ts, fmt.Sprintf("/v1/tickets/%s/trust", tk.ID), "tok-hub", `{"trust":"trusted","reason":"ok"}`, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("ticket trust status = %d", r.StatusCode)
	}
	if r := postTrust(t, ts, fmt.Sprintf("/v1/tickets/%s/comments/%s/trust", tk.ID, c.ID), "tok-hub", `{"trust":"peer","reason":"ok"}`, nil); r.StatusCode != http.StatusOK {
		t.Fatalf("comment trust status = %d", r.StatusCode)
	}
	before, err := h.ListTrustHistory(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	ts.Close()
	if err := os.Remove(dbPath); err != nil {
		t.Fatal(err)
	}

	h2 := open()
	defer func() { _ = h2.Close() }()
	if _, _, err := h2.Reindex(); err != nil {
		t.Fatal(err)
	}
	after, err := h2.ListTrustHistory(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 2 || len(after) != len(before) {
		t.Fatalf("history before=%d after=%d, want 2 both", len(before), len(after))
	}
	for i := range before {
		if before[i].ID != after[i].ID || before[i].NewTrust != after[i].NewTrust || before[i].Actor != after[i].Actor {
			t.Fatalf("entry %d changed across reindex: %+v vs %+v", i, before[i], after[i])
		}
	}
	got, _, err := h2.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Trust != model.TrustTrusted {
		t.Fatalf("ticket trust after reindex = %q, want trusted", got.Trust)
	}
}

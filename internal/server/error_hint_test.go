package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestWriteErrorHintAdditive(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	writeErrorHint(rec, http.StatusUnauthorized, "unauthorized", "bad token", "flapboard doctor --client")
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["code"] != "unauthorized" || body["error"] != "bad token" || body["hint"] != "flapboard doctor --client" {
		t.Fatalf("body = %v", body)
	}
	rec = httptest.NewRecorder()
	writeErrorHint(rec, http.StatusForbidden, "x", "y", "")
	body = map[string]string{}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if _, ok := body["hint"]; ok {
		t.Fatalf("empty hint must be omitted: %v", body)
	}
}

func TestHintFieldOnLiveErrorResponses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	token := "fb_hint_test_token"
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: token}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })

	srv, err := New(h, Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Read-only refusal carries the additive hint and keeps code/error.
	status, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "a", "", map[string]any{"kind": "bug", "title": "x"})
	body := decodeJSONMap(t, raw)
	if status != http.StatusForbidden || body["code"] != "read_only" || body["error"] == nil || body["hint"] == nil || body["hint"] == "" {
		t.Fatalf("read-only status=%d body=%s", status, raw)
	}

	// Bad token refusal carries a hint too.
	status, raw = doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/projects", "fb_wrong", "", "", nil)
	body = decodeJSONMap(t, raw)
	if status != http.StatusUnauthorized || body["code"] != "unauthorized" || body["hint"] == nil {
		t.Fatalf("unauthorized status=%d body=%s", status, raw)
	}
}

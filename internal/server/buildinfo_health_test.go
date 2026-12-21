package server

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
)

func TestHealthIncludesBuildInfo(t *testing.T) {
	t.Parallel()
	ts, _, _ := newTestServerWithWebAuth(t, config.WebAuthConfig{}, false)

	code, body, _ := uiGet(t, ts.Client(), ts.URL+"/v1/health", "", "")
	if code != http.StatusOK {
		t.Fatalf("GET /v1/health status = %d, want 200: %s", code, body)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("decode /v1/health: %v", err)
	}
	for _, key := range []string{"status", "epoch", "head_seq", "store_mode", "version", "commit", "dirty", "build_time", "web_bundle"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("GET /v1/health missing key %q in %s", key, body)
		}
	}
	if payload["version"] == "" || payload["commit"] == "" || payload["web_bundle"] == "" {
		t.Fatalf("expected non-empty version/commit/web_bundle, got %v", payload)
	}
}

func TestUIAPIBoardIncludesSidebarBuild(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServerWithWebAuth(t, config.WebAuthConfig{}, false)
	seedUIProject(t, ts, token, "acme")

	code, body, _ := uiGet(t, ts.Client(), ts.URL+"/v1/ui/board", "", "")
	if code != http.StatusOK {
		t.Fatalf("GET /v1/ui/board status = %d: %s", code, body)
	}
	var view struct {
		Sidebar struct {
			Build *struct {
				Version       string `json:"version"`
				Commit        string `json:"commit"`
				Dirty         bool   `json:"dirty"`
				BuildTime     string `json:"build_time"`
				WebBundleHash string `json:"web_bundle"`
			} `json:"Build"`
		} `json:"Sidebar"`
	}
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatalf("decode /v1/ui/board: %v", err)
	}
	if view.Sidebar.Build == nil {
		t.Fatalf("expected Sidebar.Build to be populated")
	}
	if view.Sidebar.Build.Version == "" || view.Sidebar.Build.Commit == "" || view.Sidebar.Build.WebBundleHash == "" {
		t.Fatalf("Sidebar.Build fields incomplete: %+v", view.Sidebar.Build)
	}
}

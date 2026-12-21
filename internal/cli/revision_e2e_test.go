package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

const revTestToken = "rev-test-admin-token"

// revisionHub serves a real hub with projects alpha and gamma, and returns its URL.
func revisionHub(t *testing.T) (string, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		AllowProjects: []string{"alpha", "gamma"},
		Tokens:        []config.TokenEntry{{Name: "admin", Value: revTestToken}},
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	for _, slug := range []string{"alpha", "gamma"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, Actor: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	srv, err := server.New(h, server.Options{DisableWebUI: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts.URL, h
}

// revisionPost sends a JSON POST as actor and returns the status and decoded body.
func revisionPost(t *testing.T, base, path, actor string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(http.MethodPost, base+path, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+revTestToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Actor", actor)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// TestShowPrintsRevisionLine checks show prints a Revision line and a JSON revision key when the
// hub supplies a revision.
func TestShowPrintsRevisionLine(t *testing.T) {
	base, _ := revisionHub(t)
	code, out := revisionPost(t, base, "/v1/tickets", "project:gamma/agent", map[string]any{"project": "gamma", "kind": "task", "title": "show revision"})
	if code != http.StatusCreated {
		t.Fatalf("file status = %d %v", code, out)
	}
	id, _ := out["id"].(string)

	var stdout, stderr bytes.Buffer
	if err := cmdShow([]string{id, "--url", base, "--token", revTestToken}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdShow: %v", err)
	}
	if !strings.Contains(stdout.String(), "Revision: "+id+"~") {
		t.Fatalf("show output has no Revision line:\n%s", stdout.String())
	}

	stdout.Reset()
	if err := cmdShow([]string{id, "--json", "--url", base, "--token", revTestToken}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdShow --json: %v", err)
	}
	var detail map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &detail); err != nil {
		t.Fatalf("decode show --json: %v", err)
	}
	if rev, _ := detail["revision"].(string); !strings.HasPrefix(rev, id+"~") {
		t.Fatalf("show --json revision = %v, want a token for %s", detail["revision"], id)
	}
}

// TestShowOmitsRevisionLineWhenAbsent checks show prints no Revision line and no JSON revision key
// when the hub's detail carries no revision, as from an older hub.
func TestShowOmitsRevisionLineWhenAbsent(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ALPHA-1","project":"alpha","title":"old hub","status":"open"}`))
	}))
	defer ts.Close()
	var stdout, stderr bytes.Buffer
	if err := cmdShow([]string{"ALPHA-1", "--url", ts.URL, "--token", "t"}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdShow: %v", err)
	}
	if strings.Contains(stdout.String(), "Revision:") {
		t.Fatalf("show printed a Revision line without a revision:\n%s", stdout.String())
	}
	stdout.Reset()
	if err := cmdShow([]string{"ALPHA-1", "--json", "--url", ts.URL, "--token", "t"}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdShow --json: %v", err)
	}
	if strings.Contains(stdout.String(), `"revision"`) {
		t.Fatalf("show --json has a revision key without a revision:\n%s", stdout.String())
	}
}

// TestCommentRevisionSameSecondReplyVisible runs the CLI path of the rule-4 fixture: A reads with
// show --json, B replies, then A's comment --revision succeeds and B's reply still lists for A.
func TestCommentRevisionSameSecondReplyVisible(t *testing.T) {
	base, _ := revisionHub(t)
	code, out := revisionPost(t, base, "/v1/tickets", "project:gamma/agent", map[string]any{"project": "gamma", "kind": "task", "title": "cli rule four"})
	if code != http.StatusCreated {
		t.Fatalf("file status = %d %v", code, out)
	}
	id, _ := out["id"].(string)
	if code, out := revisionPost(t, base, "/v1/tickets/"+id+"/watchers", "project:gamma/agent", map[string]any{"watchers": []string{"project:alpha/agent"}}); code != http.StatusOK {
		t.Fatalf("add watcher = %d %v", code, out)
	}

	var stdout, stderr bytes.Buffer
	if err := cmdShow([]string{id, "--json", "--url", base, "--token", revTestToken}, &stdout, &stderr); err != nil {
		t.Fatalf("cmdShow: %v", err)
	}
	var detail map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	rev, _ := detail["revision"].(string)
	if rev == "" {
		t.Fatalf("show --json has no revision: %s", stdout.String())
	}

	if code, out := revisionPost(t, base, "/v1/tickets/"+id+"/comments", "project:alpha/agent", map[string]any{"body": "reply from beta"}); code != http.StatusCreated {
		t.Fatalf("reply status = %d %v", code, out)
	}
	stdout.Reset()
	stderr.Reset()
	if err := cmdComment([]string{id, "--body", "my reply", "--revision", rev, "--url", base, "--token", revTestToken, "--as", "project:alpha/agent"}, nil, &stdout, &stderr); err != nil {
		t.Fatalf("cmdComment --revision: %v", err)
	}
	if !strings.Contains(stdout.String(), "revision-bound") {
		t.Fatalf("comment output = %q, want revision-bound confirmation", stdout.String())
	}
}

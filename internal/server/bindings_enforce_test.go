package server

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// newBindingTestServer builds a hub with legacy and binding tokens on project alpha and beta.
func newBindingTestServer(t *testing.T, logOut io.Writer) (*httptest.Server, *hub.Hub) {
	t.Helper()
	ts, h, _ := newBindingTestServerSrv(t, logOut)
	return ts, h
}

// newBindingTestServerSrv is newBindingTestServer that also returns the *Server, so a test can mint
// host-admin human session cookies with signHumanSessionCookie.
func newBindingTestServerSrv(t *testing.T, logOut io.Writer) (*httptest.Server, *hub.Hub, *Server) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(filepath.Join(dir, "flapboard.db") + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	cfg := &config.Config{
		AllowProjects: []string{"alpha", "beta"},
		Tokens: []config.TokenEntry{
			{Name: "alpha-agent", Value: "tok-alpha", Project: "alpha"},
			{Name: "rep", Value: "tok-rep", Bindings: []model.ProjectBinding{{Project: "alpha", Role: "reporter"}}},
			{Name: "maint", Value: "tok-maint", Bindings: []model.ProjectBinding{{Project: "alpha", Role: "maintainer"}}},
			{Name: "view", Value: "tok-view", Bindings: []model.ProjectBinding{{Project: "alpha", Role: "viewer"}}},
		},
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
	opts := Options{}
	if logOut != nil {
		opts.Logger = slog.New(slog.NewTextHandler(logOut, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	srv, err := New(h, opts)
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, h, srv
}

func doBindingReq(t *testing.T, ts *httptest.Server, method, path, token, actor string, body any) (int, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, ts.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func fileAlpha(t *testing.T, ts *httptest.Server, token, actor string) (int, string) {
	t.Helper()
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets", token, actor, map[string]any{
		"project": "alpha", "kind": "task", "title": "binding test ticket",
	})
	id, _ := out["id"].(string)
	return code, id
}

func TestBindingRolesEnforcedOnWriteRoutes(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)

	// Viewer cannot file.
	if code, _ := fileAlpha(t, ts, "tok-view", ""); code != http.StatusForbidden {
		t.Fatalf("viewer file status = %d, want 403", code)
	}
	// Reporter may file and comment, but not update.
	code, id := fileAlpha(t, ts, "tok-rep", "")
	if code != http.StatusCreated {
		t.Fatalf("reporter file status = %d, want 201", code)
	}
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/comments", "tok-rep", "", map[string]any{"body": "hi"}); code != http.StatusCreated {
		t.Fatalf("reporter comment status = %d, want 201", code)
	}
	code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-rep", "", map[string]any{"priority": "high"})
	if code != http.StatusForbidden || out["code"] != "policy_denied" {
		t.Fatalf("reporter update = %d %v, want 403 policy_denied", code, out["code"])
	}
	// Maintainer may update.
	if code, _ := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+id, "tok-maint", "", map[string]any{"priority": "high"}); code != http.StatusOK {
		t.Fatalf("maintainer update status = %d, want 200", code)
	}
}

func TestBindingMissingTicketReturns404BeforePolicy(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	// Viewer has no ticket:update, but a missing ticket must still be a 404, not a policy denial.
	code, _ := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/ALPHA-999", "tok-view", "", map[string]any{"priority": "high"})
	if code != http.StatusNotFound {
		t.Fatalf("missing ticket status = %d, want 404", code)
	}
}

func TestBindingXActorNeverWidensAuthority(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	// A reporter claiming to be the maintainer participant or a foreign project is rejected.
	for _, actor := range []string{"participant:maint", "project:beta/agent", "jail:other"} {
		if code, _ := fileAlpha(t, ts, "tok-rep", actor); code != http.StatusForbidden {
			t.Fatalf("reporter with X-Actor %q status = %d, want 403", actor, code)
		}
	}
	// Viewer claiming to be the reporter participant still cannot file.
	if code, _ := fileAlpha(t, ts, "tok-view", "participant:rep"); code != http.StatusForbidden {
		t.Fatalf("viewer spoofing reporter status = %d, want 403", code)
	}
	// The token's own participant identity and bound project are accepted as informational actors.
	if code, _ := fileAlpha(t, ts, "tok-rep", "participant:rep"); code != http.StatusCreated {
		t.Fatalf("reporter with own participant actor status = %d, want 201", code)
	}
	if code, _ := fileAlpha(t, ts, "tok-rep", "project:alpha/agent"); code != http.StatusCreated {
		t.Fatalf("reporter with bound project actor status = %d, want 201", code)
	}
}

func TestBindingAuditLogRecordsParticipantAndBinding(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	ts, _ := newBindingTestServer(t, &logs)
	// X-Actor is spoofed as a different project; authority and audit must follow the participant.
	if code, _ := fileAlpha(t, ts, "tok-rep", "project:alpha/agent"); code != http.StatusCreated {
		t.Fatalf("file status = %d, want 201", code)
	}
	line := logs.String()
	if !strings.Contains(line, "participant=participant:rep") {
		t.Fatalf("audit log missing authoritative participant: %s", line)
	}
	if !strings.Contains(line, "binding=alpha:reporter") {
		t.Fatalf("audit log missing deciding binding: %s", line)
	}
	if !strings.Contains(line, "actor=project:alpha/agent") {
		t.Fatalf("audit log should keep informational actor separate: %s", line)
	}
}

func TestLegacyTokenBehaviorPreserved(t *testing.T) {
	t.Parallel()
	ts, _ := newBindingTestServer(t, nil)
	// Legacy project token synthesizes its actor and still files in its own project without policy gating.
	if code, _ := fileAlpha(t, ts, "tok-alpha", ""); code != http.StatusCreated {
		t.Fatalf("legacy file status = %d, want 201", code)
	}
	// Legacy token remains bound to alpha.
	code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/tickets", "tok-alpha", "", map[string]any{
		"project": "beta", "kind": "task", "title": "out of scope",
	})
	if code != http.StatusForbidden {
		t.Fatalf("legacy cross-project file status = %d, want 403", code)
	}
}

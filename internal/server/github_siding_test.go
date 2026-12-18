package server

import (
	"context"
	"encoding/json"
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
	ghsync "github.com/mschulkind-oss/flapboard/internal/sync/github"
)

func TestGitHubPerSidingOptIn(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	const tok = "test-siding-tok"
	cfgYAML := "bind_addr: 127.0.0.1:8311\nstore_dir: " + filepath.Join(dir, "store") +
		"\ndb_path: " + filepath.Join(dir, "flapboard.db") +
		"\ntokens:\n  - name: test\n    value: " + tok + "\ngithub_upstream:\n  sidings: [ext-lib]\n"
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "ext-lib", Type: model.BoardTypeExternal, Repo: "owner/ext-lib", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "other-lib", Type: model.BoardTypeExternal, Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	otherTk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "other-lib", Kind: "bug", Title: "Other bug", Actor: "project:tillr/agent"})
	if err != nil {
		t.Fatal(err)
	}

	runner := fakeServerGHRunner{fn: func(args ...string) ([]byte, error) {
		switch {
		case len(args) == 1 && args[0] == "--version":
			return []byte("gh version 2.60.0\n"), nil
		case len(args) >= 2 && args[0] == "auth" && args[1] == "status":
			return []byte("github.com\n  Logged in to github.com account octocat (keyring)\n"), nil
		default:
			return nil, io.EOF
		}
	}}
	h.SetIssueCreator(hub.CreateIssueFunc(func(ctx context.Context, repo, title, body string) (hub.IssueResult, error) {
		return hub.IssueResult{}, io.EOF
	}))
	srv, err := New(h, Options{ConfigPath: cfgPath, GitHubRunner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	statusFor := func(query string) ghsync.GitHubStatus {
		t.Helper()
		code, raw := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/github/status"+query, tok, "", "", nil)
		if code != http.StatusOK {
			t.Fatalf("GET status%s = %d: %s", query, code, raw)
		}
		var out ghsync.GitHubStatus
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := statusFor("?siding=ext-lib"); !got.UpstreamEnabled || !got.Ready || got.Siding != "ext-lib" {
		t.Fatalf("ext-lib status = %+v, want ready", got)
	}
	if got := statusFor("?siding=other-lib"); got.UpstreamEnabled || got.Ready {
		t.Fatalf("other-lib status = %+v, want not ready (siding isolation)", got)
	}
	if got := statusFor(""); got.UpstreamEnabled || got.Ready {
		t.Fatalf("global status = %+v, want not ready without legacy enabled", got)
	}
	if got := statusFor("?siding=ext-lib"); len(got.EnabledSidings) != 1 || got.EnabledSidings[0] != "ext-lib" {
		t.Fatalf("enabled_sidings = %v", got.EnabledSidings)
	}

	code, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+otherTk.ID+"/upstream", tok, "human:matt", "", map[string]any{"approved_by": "human:matt"})
	if code != http.StatusForbidden {
		t.Fatalf("POST /upstream on non-opted siding = %d, want 403: %s", code, raw)
	}

	// Ticket pages evaluate per-siding opt-in for the viewed ticket's siding.
	extTk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "ext-lib", Kind: "bug", Title: "Ext bug", Actor: "project:tillr/agent"})
	if err != nil {
		t.Fatal(err)
	}
	pageFor := func(id string) string {
		t.Helper()
		resp, err := http.Get(ts.URL + "/tickets/" + id)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	opted := pageFor(extTk.DisplayID())
	if !strings.Contains(opted, ">Create via gh</button>") || strings.Contains(opted, "flapboard github enable --siding ext-lib") {
		t.Fatalf("opted-in siding ticket should offer Create via gh")
	}
	if strings.Contains(opted, "Enable GitHub Upstream Feedback") || strings.Contains(opted, "/ui/github/enable") {
		t.Fatalf("ticket page must not offer a Web UI github enable form")
	}
	notOpted := pageFor(otherTk.DisplayID())
	if strings.Contains(notOpted, ">Create via gh</button>") {
		t.Fatalf("non-opted siding ticket must not offer Create via gh")
	}
	for _, want := range []string{"flapboard github enable --siding other-lib", "Manual per-ticket filing only", `data-status-url="/v1/github/status?siding=other-lib"`, "Re-check"} {
		if !strings.Contains(notOpted, want) {
			t.Fatalf("non-opted siding ticket page missing %q", want)
		}
	}
}

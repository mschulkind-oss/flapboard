package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

const (
	prTestHeadA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	prTestHeadB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// prCLIHub starts a hub, server, and httptest listener with a "proj" project and an agent token.
func prCLIHub(t *testing.T) (*hub.Hub, *server.Server, *httptest.Server) {
	t.Helper()
	tmp := t.TempDir()
	storeDir := filepath.Join(tmp, "store")
	dbPath := filepath.Join(tmp, "flapboard.db")
	cfgPath := filepath.Join(tmp, "config.yaml")
	if err := os.WriteFile(cfgPath, []byte("bind_addr: 127.0.0.1:0\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(dbPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(&config.Config{
		StoreDir: storeDir,
		DBPath:   dbPath,
		Tokens:   []config.TokenEntry{{Name: "agent", Value: "agent-tok"}},
	}, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	srv, err := server.New(h, server.Options{DisableWebUI: true, ConfigPath: cfgPath})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "proj", DisplayName: "Proj", IDPrefix: "PROJ", Actor: "human"}); err != nil {
		t.Fatalf("adopt proj: %v", err)
	}
	return h, srv, ts
}

func prTestPR(key, head string) hub.ExternalTicketInput {
	num := key[strings.LastIndex(key, "#")+1:]
	return hub.ExternalTicketInput{
		Project: "proj",
		Actor:   "human",
		Ref: model.ExternalRef{Adapter: "github", Key: key, Kind: "pr", State: "open",
			URL: "https://github.com/" + strings.Replace(key, "#", "/pull/", 1), HeadSHA: head, CISHA: head,
			Direction: model.PRDirectionOutgoing},
		Kind:        "pr",
		Title:       "PR " + num,
		Provenance:  "github:o/r",
		Trust:       model.TrustUntrusted,
		Sensitivity: model.SensitivityPublic,
		SourceRef:   key,
		Context:     map[string]string{"ci_status": "success"},
	}
}

// runPR runs flapboard with args against the test hub and returns rc, stdout, stderr.
func runPR(ts string, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	full := append(append([]string{}, args...), "--url", ts, "--token", "agent-tok", "--as", "agent")
	rc := Run(full, strings.NewReader(""), &out, &errOut)
	return rc, out.String(), errOut.String()
}

func TestCLIShowPRFieldsAndSourceRef(t *testing.T) {
	h, _, ts := prCLIHub(t)
	tk, _, _, err := h.UpsertExternalTicket(prTestPR("o/r#7", prTestHeadA))
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	if _, _, err := h.ImportExternalComment(tk.ID, hub.ExternalCommentInput{
		Actor: "human", Author: "github:reviewer", Body: "nit: rename this",
		ExternalID: "pr-comment:1", Provenance: "github:o/r", Trust: model.TrustUntrusted,
		Sensitivity: model.SensitivityPublic, SourceRef: "internal/x.go:42", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("ImportExternalComment: %v", err)
	}

	var showOut, showErr bytes.Buffer
	if rc := Run([]string{"show", tk.ID, "--url", ts.URL, "--token", "agent-tok"}, strings.NewReader(""), &showOut, &showErr); rc != 0 {
		t.Fatalf("show rc=%d stderr=%s", rc, showErr.String())
	}
	out := showOut.String()
	for _, want := range []string{"outgoing", "direction: outgoing", "ci_status: success", "external_state: open", "head: aaaaaaa", "internal/x.go:42"} {
		if !strings.Contains(out, want) {
			t.Errorf("show output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, prTestHeadA) {
		t.Errorf("show should print a short head_sha, not the full SHA:\n%s", out)
	}
}

func TestCLIPRTrackAndProposeActions(t *testing.T) {
	h, srv, ts := prCLIHub(t)
	srv.SetPRFetcher(hub.PRFetchFunc(func(_ context.Context, repo string, number int) (hub.ExternalTicketInput, error) {
		return prTestPR(repo+"#"+strconv.Itoa(number), prTestHeadA), nil
	}))

	rc, out, errOut := runPR(ts.URL, "pr", "track", "https://github.com/o/r/pull/9", "--project", "proj", "--direction", "outgoing")
	if rc != 0 {
		t.Fatalf("pr track rc=%d stderr=%s", rc, errOut)
	}
	tk, _, err := h.GetTicket("PROJ-1", "")
	if err != nil {
		t.Fatalf("tracked ticket missing: %v (out=%s)", err, out)
	}

	rc, out, errOut = runPR(ts.URL, "pr", "review", tk.ID, "--head-sha", prTestHeadA, "--event", "APPROVE", "--body", "lgtm")
	if rc != 0 || !strings.Contains(out, "pending_approval") {
		t.Fatalf("pr review rc=%d out=%s err=%s", rc, out, errOut)
	}
	rc, out, errOut = runPR(ts.URL, "pr", "close", tk.ID, "--head-sha", prTestHeadA)
	if rc != 0 || !strings.Contains(out, "pending_approval") {
		t.Fatalf("pr close rc=%d out=%s err=%s", rc, out, errOut)
	}
	rc, out, errOut = runPR(ts.URL, "pr", "approve-ci", tk.ID, "--head-sha", prTestHeadA)
	if rc != 0 || !strings.Contains(out, "pending_approval") {
		t.Fatalf("pr approve-ci rc=%d out=%s err=%s", rc, out, errOut)
	}
	rc, out, errOut = runPR(ts.URL, "pr", "merge", tk.ID, "--head-sha", prTestHeadA, "--method", "squash")
	if rc != 0 || !strings.Contains(out, "pending_approval") {
		t.Fatalf("pr merge rc=%d out=%s err=%s", rc, out, errOut)
	}
	rc, out, errOut = runPR(ts.URL, "pr", "create", tk.ID, "--repo", "o/r", "--base", "main", "--head", "feat", "--title", "Feat")
	if rc != 0 || !strings.Contains(out, "pending_approval") {
		t.Fatalf("pr create rc=%d out=%s err=%s", rc, out, errOut)
	}

	// A stale head is rejected by the server with 409 head_sha_changed.
	rc, _, errOut = runPR(ts.URL, "pr", "merge", tk.ID, "--head-sha", prTestHeadB)
	if rc == 0 || !strings.Contains(errOut, "head_sha_changed") {
		t.Fatalf("stale merge rc=%d stderr=%s, want non-zero with head_sha_changed", rc, errOut)
	}
	// Unknown subcommands are an error, not a silent no-op.
	if rc, _, _ := runPR(ts.URL, "pr", "bogus", tk.ID); rc == 0 {
		t.Fatalf("unknown pr subcommand exited 0")
	}
}

func TestE2EForcePushWakesWatchAndInvalidatesOutboxMerge409(t *testing.T) {
	h, _, ts := prCLIHub(t)
	tk, _, _, err := h.UpsertExternalTicket(prTestPR("o/r#11", prTestHeadA))
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	rc, out, errOut := runPR(ts.URL, "pr", "merge", tk.ID, "--head-sha", prTestHeadA, "--json")
	if rc != 0 {
		t.Fatalf("queue merge rc=%d out=%s err=%s", rc, out, errOut)
	}
	var queued model.PRAction
	if err := json.Unmarshal([]byte(out), &queued); err != nil {
		t.Fatalf("decode queued action: %v (%s)", err, out)
	}

	// Start the watcher from the beginning of the log so the force-push event cannot be missed.
	done := make(chan struct{})
	var watchOut, watchErr bytes.Buffer
	go func() {
		defer close(done)
		Run([]string{"watch", "--url", ts.URL, "--token", "agent-tok", "--all", "--ticket", tk.ID,
			"--type", "ticket.updated", "--since", "0", "--once", "--json"}, strings.NewReader(""), &watchOut, &watchErr)
	}()

	// Force-push: the PR head moves to B.
	if _, _, _, err := h.UpsertExternalTicket(prTestPR("o/r#11", prTestHeadB)); err != nil {
		t.Fatalf("force-push upsert: %v", err)
	}
	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatalf("watch did not wake on force-push")
	}
	if !strings.Contains(watchOut.String(), "head_sha_changed") {
		t.Fatalf("watch output missing reason head_sha_changed: %s (stderr=%s)", watchOut.String(), watchErr.String())
	}

	// The queued merge is staled by the head move; approving it is refused with 409 head_sha_changed.
	if _, _, err := h.ApprovePRAction(context.Background(), queued.ID, hub.ApprovePRActionInput{Actor: "human"}); !errors.Is(err, hub.ErrStaleHeadSHA) {
		t.Fatalf("approve stale merge err=%v, want ErrStaleHeadSHA", err)
	}
	// A new merge pinned to the old head is also refused over the API.
	rc, _, errOut = runPR(ts.URL, "pr", "merge", tk.ID, "--head-sha", prTestHeadA)
	if rc == 0 || !strings.Contains(errOut, "head_sha_changed") {
		t.Fatalf("stale merge rc=%d stderr=%s, want head_sha_changed", rc, errOut)
	}
}

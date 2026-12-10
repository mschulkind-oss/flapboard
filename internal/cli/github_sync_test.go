package cli

import (
	"bytes"
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestExternalBannerAndVisibilityBadges(t *testing.T) {
	if got := externalBanner(nil); got != "" {
		t.Fatalf("nil ref banner = %q", got)
	}
	got := externalBanner(&model.ExternalRef{Adapter: "github", Key: "o/r#42", Kind: "issue", URL: "https://g/42"})
	if !strings.HasPrefix(got, "[EXTERNAL: github o/r#42]") || !strings.Contains(got, "https://g/42") {
		t.Fatalf("banner = %q", got)
	}
	cases := []struct {
		c        model.Comment
		external bool
		want     string
	}{
		{model.Comment{}, false, ""},
		{model.Comment{}, true, "[INTERNAL]"},
		{model.Comment{Visibility: "internal"}, true, "[INTERNAL]"},
		{model.Comment{Visibility: "public"}, true, "[PUBLIC]"},
		{model.Comment{Visibility: "public", ExternalState: "published"}, true, "[PUBLIC · PUBLISHED]"},
		{model.Comment{Visibility: "public", ExternalState: "pending_approval"}, true, "[PUBLIC · PENDING APPROVAL]"},
	}
	for _, tc := range cases {
		if got := commentVisibilityBadge(tc.c, tc.external); got != tc.want {
			t.Errorf("badge(%+v, %v) = %q, want %q", tc.c, tc.external, got, tc.want)
		}
	}
}

func TestShowRendersExternalBannerAndCommentBadges(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "db"), Tokens: []config.TokenEntry{{Name: "t", Value: "tok"}}}
	st, _ := store.NewMarkdownStore(cfg.StoreDir)
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "proj", DisplayName: "proj"}); err != nil {
		t.Fatal(err)
	}
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "proj", Actor: "github-sync", Title: "Crash",
		Ref: model.ExternalRef{Adapter: "github", Key: "o/r#7", Kind: "issue", URL: "https://g/7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.ImportExternalComment(tk.ID, hub.ExternalCommentInput{Actor: "github-sync", Author: "github:al", Body: "hello", ExternalID: "5"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := h.AddComment(tk.ID, hub.AddCommentInput{Actor: "project:proj/agent", Body: "secret triage"}); err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(h, server.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	var out, errb bytes.Buffer
	if rc := Run([]string{"show", tk.ID, "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &out, &errb); rc != 0 {
		t.Fatalf("show rc=%d err=%s", rc, errb.String())
	}
	s := out.String()
	for _, want := range []string{"[EXTERNAL: github o/r#7]", "[PUBLIC · PUBLISHED]", "[INTERNAL]"} {
		if !strings.Contains(s, want) {
			t.Errorf("show output missing %q:\n%s", want, s)
		}
	}
	// A local ticket shows no external banner or visibility prefixes.
	local, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "proj", Kind: "bug", Title: "local", Actor: "a/agent"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, _ = h.AddComment(local.ID, hub.AddCommentInput{Actor: "a/agent", Body: "note"})
	out.Reset()
	if rc := Run([]string{"show", local.ID, "--url", ts.URL, "--token", "tok"}, strings.NewReader(""), &out, &errb); rc != 0 {
		t.Fatalf("show local rc=%d", rc)
	}
	if strings.Contains(out.String(), "[EXTERNAL") || strings.Contains(out.String(), "[INTERNAL]") {
		t.Fatalf("local ticket got external markers:\n%s", out.String())
	}
}

type countingRunner struct{ n atomic.Int32 }

func (c *countingRunner) Run(context.Context, ...string) ([]byte, error) {
	c.n.Add(1)
	return nil, context.Canceled
}

func TestStartGitHubSyncSkippedUnderReadOnly(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "db")}
	st, _ := store.NewMarkdownStore(cfg.StoreDir)
	idx, _ := index.Open(cfg.DBPath)
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "proj", DisplayName: "proj"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateProject("proj", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{GitHub: &model.GitHubSyncConfig{Enabled: true, Repo: "o/r", Issues: true}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ro := &countingRunner{}
	if startGitHubSync(ctx, h, true, ro, &bytes.Buffer{}) {
		t.Fatal("poller started under --read-only")
	}
	time.Sleep(100 * time.Millisecond)
	if ro.n.Load() != 0 {
		t.Fatalf("gh invoked %d times under --read-only", ro.n.Load())
	}

	rw := &countingRunner{}
	if !startGitHubSync(ctx, h, false, rw, &bytes.Buffer{}) {
		t.Fatal("poller not started in read-write mode")
	}
	deadline := time.Now().Add(5 * time.Second)
	for rw.n.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if rw.n.Load() == 0 {
		t.Fatal("read-write poller never invoked gh")
	}
}

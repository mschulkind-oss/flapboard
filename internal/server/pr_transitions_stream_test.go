package server

import (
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

func hubExternalInput(project string, ref model.ExternalRef, ctx map[string]string) hub.ExternalTicketInput {
	return hub.ExternalTicketInput{
		Project: project, Actor: "github-sync", Kind: "pr", Title: "PR #3",
		Ref: ref, Context: ctx,
	}
}

// TestPRTransitionsReachEventStream drives a PR refresh through the hub and checks that the
// subscriber-visible ticket.updated event over GET /v1/events names the failed check, the
// requested changes, and the merge, on the existing event type.
func TestPRTransitionsReachEventStream(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	if _, err := h.Store().UpdateProject("alpha", func(p *model.Project) error {
		p.Sync = &model.ProjectSyncConfig{GitHub: &model.GitHubSyncConfig{Enabled: true, Repo: "o/r", PullRequests: true}}
		return nil
	}); err != nil {
		t.Fatalf("enable PR sync: %v", err)
	}
	ref := func(state string) model.ExternalRef {
		return model.ExternalRef{Adapter: "github", Key: "o/r#3", Kind: "pr", State: state,
			HeadSHA: "s1", CISHA: "s1", Direction: model.PRDirectionOutgoing}
	}
	ciBase, _ := json.Marshal(map[string]any{"sha": "s1", "checks": map[string]string{"check_run:build": "pending"}})
	in := hubExternalInput("alpha", ref("open"), map[string]string{"ci_checks": string(ciBase), "pr_reviews": "{}"})
	if _, _, _, err := h.UpsertExternalTicket(in); err != nil {
		t.Fatalf("create PR ticket: %v", err)
	}

	ciNow, _ := json.Marshal(map[string]any{"sha": "s1", "checks": map[string]string{"check_run:build": "failure"}})
	in = hubExternalInput("alpha", ref("merged"), map[string]string{
		"ci_checks":  string(ciNow),
		"pr_reviews": `{"github:alice":"CHANGES_REQUESTED@77"}`,
	})
	if _, _, _, err := h.UpsertExternalTicket(in); err != nil {
		t.Fatalf("refresh PR ticket: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?since=0", nil)
	req.Header.Set("Authorization", "Bearer tok-alpha")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /v1/events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	stream := string(raw)
	for _, want := range []string{`"ci_check_failed"`, `"review_changes_requested"`, `"pr_merged"`, `"pr_transitions"`} {
		if !strings.Contains(stream, want) {
			t.Fatalf("event stream missing %s: %q", want, stream)
		}
	}
	if strings.Contains(stream, `"ci_check_passed"`) || strings.Contains(stream, `"pr_closed"`) {
		t.Fatalf("event stream reported an unexpected transition: %q", stream)
	}
	if !strings.Contains(stream, "ticket.updated") {
		t.Fatalf("expected ticket.updated on the stream: %q", stream)
	}
}

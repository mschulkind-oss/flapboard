package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// hideSelfRule makes the alpha-bound caller's own identity undiscoverable, so a requester or
// recorder naming that caller is withheld from the caller's own write response.
func hideSelfRule(h *hub.Hub, principal string) {
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "hide-self", Principals: []string{principal}, Projects: []string{"alpha"},
		Actions: []string{"project:discover"}, Effect: "deny",
	})
}

// fileHiddenRequest files a request on alpha whose requester and watcher are project:beta, which
// the alpha-scoped viewer cannot read.
func fileHiddenRequest(t *testing.T, h *hub.Hub, title string) model.Ticket {
	t.Helper()
	tk, _, err := h.FileRequest(hub.FileRequestInput{
		Ticket:    hub.CreateTicketInput{Project: "alpha", Kind: "question", Title: title, Actor: "test"},
		Type:      "decision",
		Principal: "project:beta",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	return tk
}

// assertNoHiddenIdentity fails when the body names the hidden project anywhere.
func assertNoHiddenIdentity(t *testing.T, label string, out any) {
	t.Helper()
	if strings.Contains(fmt.Sprint(out), "project:beta") {
		t.Fatalf("%s leaks hidden project:beta: %v", label, out)
	}
}

func TestHiddenRequesterRedactedOnPostRequest(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	hideSelfRule(h, "project:alpha")
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-alpha", "", map[string]any{
		"project": "alpha", "kind": "question", "title": "self hidden", "type": "decision",
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /v1/requests = %d %v", code, out)
	}
	req, _ := out["request"].(map[string]any)
	if req == nil || req["requester"] != "" || req["type"] != "decision" || req["latest_outcome"] != "" {
		t.Fatalf("request block = %v, want requester withheld with type kept", out["request"])
	}
	if out["title"] != "self hidden" || out["kind"] != "question" || out["status"] != "open" {
		t.Fatalf("ordinary fields changed: %v", out)
	}
}

func TestHiddenRecorderRedactedOnPostResponse(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	tk := fileHiddenRequest(t, h, "respond target")
	hideSelfRule(h, "project:alpha")
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+tk.ID+"/responses", "tok-alpha", "", map[string]any{
		"body": "answer", "outcome": "answered", "respondent": "human:owner",
	})
	if code != http.StatusCreated {
		t.Fatalf("POST responses = %d %v", code, out)
	}
	resp, _ := out["response"].(map[string]any)
	if resp == nil || resp["recorder"] != "" || resp["outcome"] != "answered" || resp["respondent"] != "human:owner" {
		t.Fatalf("response block = %v, want recorder withheld with outcome and respondent kept", out["response"])
	}
	if out["body"] != "answer" {
		t.Fatalf("comment body changed: %v", out)
	}
	assertNoHiddenIdentity(t, "POST responses", out)
	// The canonical record keeps the recorder.
	stored, _, err := h.GetTicket(tk.ID, "")
	if err != nil || stored.Request == nil || stored.Request.Requester != "project:beta" {
		t.Fatalf("stored request = %+v, err %v", stored.Request, err)
	}
}

func TestHiddenRecorderRedactedOnCommentPatch(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	tk := fileHiddenRequest(t, h, "patch target")
	_, c, _, err := h.RecordResponse(tk.ID, hub.RecordResponseInput{
		Comment:    hub.AddCommentInput{Body: "original", Actor: "test"},
		Outcome:    "answered",
		Respondent: "human:owner",
		Principal:  "project:beta",
	})
	if err != nil {
		t.Fatalf("RecordResponse: %v", err)
	}
	path := "/v1/tickets/" + tk.ID + "/comments/" + c.ID

	code, out := doBindingReq(t, ts, http.MethodPatch, path, "tok-maint", "", map[string]any{"body": "edited"})
	if code != http.StatusOK {
		t.Fatalf("PATCH edit = %d %v", code, out)
	}
	if out["body"] != "edited" {
		t.Fatalf("edit not applied: %v", out)
	}
	resp, _ := out["response"].(map[string]any)
	if resp == nil || resp["recorder"] != "" || resp["outcome"] != "answered" || resp["respondent"] != "human:owner" {
		t.Fatalf("PATCH edit response block = %v, want recorder withheld", out["response"])
	}
	assertNoHiddenIdentity(t, "PATCH edit", out)

	code, out = doBindingReq(t, ts, http.MethodPatch, path, "tok-maint", "", map[string]any{"resolved": true})
	if code != http.StatusOK {
		t.Fatalf("PATCH resolve = %d %v", code, out)
	}
	if out["body"] != "edited" || out["resolved"] != true {
		t.Fatalf("resolve changed ordinary fields: %v", out)
	}
	resp, _ = out["response"].(map[string]any)
	if resp == nil || resp["recorder"] != "" || resp["outcome"] != "answered" {
		t.Fatalf("PATCH resolve response block = %v, want recorder withheld", out["response"])
	}
	assertNoHiddenIdentity(t, "PATCH resolve", out)
}

func TestHiddenRequesterStaysOutOfEventStream(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	fileHiddenRequest(t, h, "stream target")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?since=0", nil)
	req.Header.Set("Authorization", "Bearer tok-alpha")
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /v1/events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	// Bound only the body read: the stream never ends on its own, so cut it after a short window
	// once headers have arrived (headers may be slow under -race load).
	readTimer := time.AfterFunc(500*time.Millisecond, cancel)
	defer readTimer.Stop()
	raw, _ := io.ReadAll(resp.Body)
	stream := string(raw)
	if !strings.Contains(stream, "stream target") && !strings.Contains(stream, "ALPHA-") {
		t.Fatalf("event stream delivered no alpha events: %q", stream)
	}
	if strings.Contains(stream, "project:beta") {
		t.Fatalf("SSE stream leaks hidden project:beta: %q", stream)
	}
}

func TestHiddenRequesterRedactedOnUpstream(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "alpha", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject(alpha): %v", err)
	}
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "ext-lib", Type: model.BoardTypeExternal, Repo: "owner/ext-lib", DisplayName: "ext-lib", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject(ext-lib): %v", err)
	}
	h.Config().GitHubUpstream.Sidings = []string{"ext-lib"}
	h.SetIssueCreator(hub.CreateIssueFunc(func(_ context.Context, repo, title, body string) (hub.IssueResult, error) {
		return hub.IssueResult{Number: 7, URL: "https://github.com/" + repo + "/issues/7", Key: repo + "#7"}, nil
	}))
	tk, _, err := h.FileRequest(hub.FileRequestInput{
		Ticket:    hub.CreateTicketInput{Project: "ext-lib", Kind: "bug", Title: "upstream target", Actor: "test"},
		Type:      "decision",
		Principal: "project:beta",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	// The browser session viewer cannot discover project:beta, so the hidden requester is withheld.
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "hide-beta", Principals: []string{"human:cookie"}, Projects: []string{"beta"},
		Actions: []string{"project:discover"}, Effect: "deny",
	})
	humanClient := mintHumanSessionClient(t, ts, srv)
	body, _ := json.Marshal(map[string]any{"approved_by": "human:matt"})
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tickets/"+tk.ID+"/upstream", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := humanClient.Do(req)
	if err != nil {
		t.Fatalf("POST upstream: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST upstream = %d %v", resp.StatusCode, out)
	}
	ticket, _ := out["ticket"].(map[string]any)
	if ticket == nil {
		ticket = out
	}
	req2, _ := ticket["request"].(map[string]any)
	if req2 == nil || req2["requester"] != "" || req2["type"] != "decision" {
		t.Fatalf("upstream ticket request = %v, want requester withheld with type kept", ticket["request"])
	}
	if ticket["title"] != "upstream target" {
		t.Fatalf("upstream changed title: %v", ticket)
	}
	assertNoHiddenIdentity(t, "POST upstream", out)
}

func TestHiddenRequesterRedactedOnTrackPRAndMaterialize(t *testing.T) {
	t.Parallel()
	h, srv, ts := newOutboxGateTestServer(t)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "ext-lib", Type: model.BoardTypeExternal, Repo: "owner/ext-lib", DisplayName: "ext-lib", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject(ext-lib): %v", err)
	}
	h.Config().GitHubUpstream.Sidings = []string{"ext-lib"}
	h.SetIssueCreator(hub.CreateIssueFunc(func(_ context.Context, repo, title, body string) (hub.IssueResult, error) {
		return hub.IssueResult{Number: 7, URL: "https://github.com/" + repo + "/issues/7", Key: repo + "#7"}, nil
	}))
	srv.SetPRFetcher(hub.PRFetchFunc(func(_ context.Context, repo string, number int) (hub.ExternalTicketInput, error) {
		return hub.ExternalTicketInput{
			Project: "ext-lib",
			Actor:   "test",
			Ref:     model.ExternalRef{Adapter: "github", Kind: "pr", Key: fmt.Sprintf("%s#%d", repo, number), URL: fmt.Sprintf("https://github.com/%s/pull/%d", repo, number)},
			Kind:    "pr",
			Title:   "tracked pr",
		}, nil
	}))
	tk, _, err := h.FileRequest(hub.FileRequestInput{
		Ticket:    hub.CreateTicketInput{Project: "ext-lib", Kind: "bug", Title: "tracked target", Actor: "test"},
		Type:      "decision",
		Principal: "project:beta",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "hide-beta", Projects: []string{"beta"},
		Actions: []string{"project:discover"}, Effect: "deny",
	})
	humanClient := mintHumanSessionClient(t, ts, srv)
	post := func(path string, body map[string]any) (int, map[string]any) {
		t.Helper()
		b, _ := json.Marshal(body)
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		resp, err := humanClient.Do(req)
		if err != nil {
			t.Fatalf("POST %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	// Upstreaming gives the request ticket the owner/ext-lib#7 GitHub ref that tracking matches.
	if code, out := post("/v1/tickets/"+tk.ID+"/upstream", map[string]any{"approved_by": "human:matt"}); code != http.StatusOK {
		t.Fatalf("POST upstream = %d %v", code, out)
	}
	b, _ := json.Marshal(map[string]any{"url": "https://github.com/owner/ext-lib/pull/7", "project": "ext-lib", "direction": "outgoing"})
	treq, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/prs/track", bytes.NewReader(b))
	treq.Header.Set("Content-Type", "application/json")
	treq.Header.Set("Authorization", "Bearer agent-tok")
	treq.Header.Set("X-Actor", "agent")
	tresp, err := ts.Client().Do(treq)
	if err != nil {
		t.Fatalf("POST /v1/prs/track: %v", err)
	}
	defer func() { _ = tresp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(tresp.Body).Decode(&out)
	if tresp.StatusCode != http.StatusOK && tresp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/prs/track = %d %v", tresp.StatusCode, out)
	}
	ticket, _ := out["ticket"].(map[string]any)
	req, _ := ticket["request"].(map[string]any)
	if req == nil || req["requester"] != "" || req["type"] != "decision" {
		t.Fatalf("tracked ticket request = %v, want requester withheld with type kept", ticket["request"])
	}
	assertNoHiddenIdentity(t, "POST /v1/prs/track", out)
}

func TestHiddenRequesterRedactedOnMaterializeExisting(t *testing.T) {
	t.Parallel()
	const adminTok = "fb_admin_unscoped"
	ts, h := newScopedTestServer(t, []config.TokenEntry{{Name: "admin", Value: adminTok}})
	seedRoadmapFixture(t, ts, ts.URL, adminTok)
	snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{
		RepoKey: "alpha-feature", Title: "Alpha feature", Section: "Now",
		Visibility: "public", SyncedAt: time.Now().UTC().Truncate(time.Second),
	}}}
	if code, body := doReq(t, ts.Client(), "POST", ts.URL+"/v1/projects/alpha/roadmap/sync", adminTok, "human:admin", "", snap); code != http.StatusOK {
		t.Fatalf("sync: status=%d body=%s", code, body)
	}
	mat := map[string]any{"repo_key": "alpha-feature"}
	code, body := doReq(t, ts.Client(), "POST", ts.URL+"/v1/projects/alpha/roadmap/materialize", adminTok, "project:alpha/agent", "", mat)
	if code != http.StatusCreated {
		t.Fatalf("materialize: status=%d body=%s", code, body)
	}
	// Give the materialized roadmap ticket a request record on disk, then reindex so reads see it.
	dirs, err := filepath.Glob(filepath.Join(h.Config().StoreDir, "alpha", "ALPHA-*"))
	if err != nil || len(dirs) != 1 {
		t.Fatalf("ticket dirs = %v, err %v; want one", dirs, err)
	}
	if err := os.WriteFile(filepath.Join(dirs[0], "request.yaml"), []byte("type: decision\nrequester: project:beta\nfiled_at: 2026-01-01T00:00:00Z\n"), 0o600); err != nil {
		t.Fatalf("write request.yaml: %v", err)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "hide-beta", Projects: []string{"beta"}, Actions: []string{"project:discover"}, Effect: "deny",
	})
	code, body = doReq(t, ts.Client(), "POST", ts.URL+"/v1/projects/alpha/roadmap/materialize", adminTok, "project:alpha/agent", "", mat)
	if code != http.StatusOK {
		t.Fatalf("re-materialize: status=%d body=%s", code, body)
	}
	out := decodeJSONMap(t, body)
	ticket, _ := out["ticket"].(map[string]any)
	req, _ := ticket["request"].(map[string]any)
	if req == nil || req["requester"] != "" || req["type"] != "decision" {
		t.Fatalf("materialized request = %v, want requester withheld with type kept", ticket["request"])
	}
	if strings.Contains(string(body), "project:beta") {
		t.Fatalf("materialize leaks hidden project:beta: %s", string(body))
	}
}

func TestHiddenRequesterRedactedOnResponseTicketBlock(t *testing.T) {
	t.Parallel()
	ts, h := newBindingTestServer(t, nil)
	tk := fileHiddenRequest(t, h, "ticket block target")
	hideSelfRule(h, "project:alpha")
	for _, keepOpen := range []bool{false, true} {
		code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+tk.ID+"/responses", "tok-alpha", "", map[string]any{
			"body": "answer", "outcome": "answered", "respondent": "human:owner", "keep_open": keepOpen,
		})
		if code != http.StatusCreated {
			t.Fatalf("POST responses keep_open=%v = %d %v", keepOpen, code, out)
		}
		assertNoHiddenIdentity(t, "POST responses ticket block", out)
		if _, ok := out["ticket"].(map[string]any); !ok {
			t.Fatalf("response missing ticket block: %v", out)
		}
	}
}

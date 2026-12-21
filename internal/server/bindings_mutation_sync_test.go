package server

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

const (
	tokAdmin  = "tok-admin"
	tokMixAB  = "tok-mix-ab"
	tokMixBA  = "tok-mix-ba"
	tokLegacy = "tok-legacy"
	tokBothAB = "tok-both-ab"
	tokBothBA = "tok-both-ba"
)

// newMutationPolicyServer builds a hub with alpha and beta adopted, binding tokens for each
// role on alpha, mixed-project tokens in both binding orders, a legacy alpha token, an unscoped
// admin token, and a bridge "link" that maps alpha and beta to themselves.
func newMutationPolicyServer(t *testing.T, logOut io.Writer, rules []model.PolicyRule) (*httptest.Server, *Server, *hub.Hub) {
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
		Policy:        model.PolicyConfig{Rules: rules},
		Tokens: []config.TokenEntry{
			{Name: "admin", Value: tokAdmin},
			{Name: "alpha-agent", Value: tokLegacy, Project: "alpha"},
			{Name: "rep", Value: "tok-rep", Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleReporter}}},
			{Name: "maint", Value: "tok-maint", Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleMaintainer}}},
			{Name: "view", Value: "tok-view", Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleViewer}}},
			{Name: "mix-ab", Value: tokMixAB, Bindings: []model.ProjectBinding{
				{Project: "alpha", Role: model.RoleMaintainer}, {Project: "beta", Role: model.RoleReporter}}},
			{Name: "mix-ba", Value: tokMixBA, Bindings: []model.ProjectBinding{
				{Project: "beta", Role: model.RoleReporter}, {Project: "alpha", Role: model.RoleMaintainer}}},
			{Name: "both-ab", Value: tokBothAB, Bindings: []model.ProjectBinding{
				{Project: "alpha", Role: model.RoleMaintainer}, {Project: "beta", Role: model.RoleMaintainer}}},
			{Name: "both-ba", Value: tokBothBA, Bindings: []model.ProjectBinding{
				{Project: "beta", Role: model.RoleMaintainer}, {Project: "alpha", Role: model.RoleMaintainer}}},
		},
		Bridges: []config.BridgeConfig{{
			Name:         "link",
			RemoteURL:    "http://peer.invalid",
			Token:        "x",
			Direction:    model.BridgeDirectionPush,
			TrustMode:    model.BridgeTrustSame,
			Projects:     []string{"alpha", "beta"},
			Visibilities: []string{model.VisibilityPublic},
		}},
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
	srv.SetPRFetcher(hub.PRFetchFunc(func(_ context.Context, repo string, number int) (hub.ExternalTicketInput, error) {
		return hub.ExternalTicketInput{
			Project: "alpha", Actor: "human",
			Ref: model.ExternalRef{Adapter: "github", Key: repo + "#" + strconv.Itoa(number), Kind: "pr", State: "open",
				URL: "https://github.com/" + repo + "/pull/" + strconv.Itoa(number), HeadSHA: strings.Repeat("a", 40), Direction: model.PRDirectionOutgoing},
			Kind: "pr", Title: "Tracked PR", Provenance: "github:" + repo,
			Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: repo + "#" + strconv.Itoa(number),
		}, nil
	}))
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, srv, h
}

// fileMutationTicket files a ticket in project through the given token and returns its ID.
func fileMutationTicket(t *testing.T, ts *httptest.Server, token, project string) string {
	t.Helper()
	actor := ""
	if token == tokAdmin {
		actor = "human:admin"
	}
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets", token, actor, map[string]any{
		"project": project, "kind": "task", "title": "mutation policy ticket",
	})
	if code != http.StatusCreated {
		t.Fatalf("file %s ticket status = %d %v, want 201", project, code, out)
	}
	id, _ := out["id"].(string)
	return id
}

// mutationCall describes one newly enforced ticket mutation route.
type mutationCall struct {
	name   string
	method string
	path   func(id string) string
	body   any
}

var ticketMutationRoutes = []mutationCall{
	{"add watchers", http.MethodPost, func(id string) string { return "/v1/tickets/" + id + "/watchers" }, map[string]any{"watchers": []string{"someone"}}},
	{"remove watchers", http.MethodDelete, func(id string) string { return "/v1/tickets/" + id + "/watchers?watcher=someone" }, nil},
	{"ack", http.MethodPost, func(id string) string { return "/v1/tickets/" + id + "/ack" }, nil},
	{"ack-revision", http.MethodPost, func(id string) string { return "/v1/tickets/" + id + "/ack-revision" }, map[string]any{"revision": "x"}},
	{"pr-action", http.MethodPost, func(id string) string { return "/v1/tickets/" + id + "/pr-actions" }, map[string]any{"type": "merge", "head_sha": strings.Repeat("a", 40)}},
}

func TestTicketMutationRoutesEnforceUpdatePerRole(t *testing.T) {
	t.Parallel()
	ts, _, _ := newMutationPolicyServer(t, nil, nil)
	id := fileMutationTicket(t, ts, "tok-rep", "alpha")
	for _, rt := range ticketMutationRoutes {
		t.Run(rt.name, func(t *testing.T) {
			for _, tok := range []string{"tok-view", "tok-rep"} {
				code, out := doBindingReq(t, ts, rt.method, rt.path(id), tok, "", rt.body)
				if code != http.StatusForbidden || out["code"] != "policy_denied" {
					t.Fatalf("%s denied status = %d code = %v, want 403 policy_denied", tok, code, out["code"])
				}
			}
			code, _ := doBindingReq(t, ts, rt.method, rt.path(id), "tok-maint", "", rt.body)
			if code == http.StatusForbidden || code == http.StatusNotFound {
				t.Fatalf("maintainer status = %d, want allowed", code)
			}
		})
	}
}

func TestTicketMutationRoutesExplicitRestrictions(t *testing.T) {
	t.Parallel()
	forbid := []model.PolicyRule{{ID: "no-maint-update", Principals: []string{"binding:alpha:maintainer"}, Actions: []string{"ticket:update"}, Effect: "forbid"}}
	ts, _, _ := newMutationPolicyServer(t, nil, forbid)
	id := fileMutationTicket(t, ts, "tok-rep", "alpha")
	for _, rt := range ticketMutationRoutes {
		code, out := doBindingReq(t, ts, rt.method, rt.path(id), "tok-maint", "", rt.body)
		if code != http.StatusForbidden || out["code"] != "policy_denied" {
			t.Fatalf("%s forbid status = %d code = %v, want 403 policy_denied", rt.name, code, out["code"])
		}
	}

	review := []model.PolicyRule{{ID: "review-maint-update", Principals: []string{"binding:alpha:maintainer"}, Actions: []string{"ticket:update"}, Effect: "require_human"}}
	ts2, _, _ := newMutationPolicyServer(t, nil, review)
	id2 := fileMutationTicket(t, ts2, "tok-rep", "alpha")
	for _, rt := range ticketMutationRoutes {
		code, out := doBindingReq(t, ts2, rt.method, rt.path(id2), "tok-maint", "", rt.body)
		if code != http.StatusForbidden || out["code"] != "human_approval_required" {
			t.Fatalf("%s require_human status = %d code = %v, want 403 human_approval_required", rt.name, code, out["code"])
		}
	}
}

func TestTicketMutationRoutesMissingTicketReturns404(t *testing.T) {
	t.Parallel()
	ts, _, _ := newMutationPolicyServer(t, nil, nil)
	for _, rt := range ticketMutationRoutes {
		for _, tok := range []string{"tok-view", "tok-maint"} {
			code, _ := doBindingReq(t, ts, rt.method, rt.path("ALPHA-999"), tok, "", rt.body)
			if code != http.StatusNotFound {
				t.Fatalf("%s missing ticket with %s status = %d, want 404", rt.name, tok, code)
			}
		}
	}
}

func TestTicketMutationRoutesLegacyTokenUnchanged(t *testing.T) {
	t.Parallel()
	ts, _, _ := newMutationPolicyServer(t, nil, nil)
	id := fileMutationTicket(t, ts, tokLegacy, "alpha")
	for _, rt := range ticketMutationRoutes {
		if rt.name == "pr-action" {
			continue
		}
		body := rt.body
		if rt.name == "ack-revision" {
			// Read a live token first, so the ack is classified against the ticket's current state.
			_, detail := doBindingReq(t, ts, http.MethodGet, "/v1/tickets/"+id, tokLegacy, "", nil)
			body = map[string]any{"revision": detail["revision"]}
		}
		if code, _ := doBindingReq(t, ts, rt.method, rt.path(id), tokLegacy, "", body); code != http.StatusOK {
			t.Fatalf("legacy %s status = %d, want 200", rt.name, code)
		}
	}
}

func TestTicketMutationRoutesCrossProjectRoleNeverAuthorizes(t *testing.T) {
	t.Parallel()
	ts, _, _ := newMutationPolicyServer(t, nil, nil)
	alphaID := fileMutationTicket(t, ts, "tok-rep", "alpha")
	betaID := fileMutationTicket(t, ts, tokAdmin, "beta")
	for _, rt := range ticketMutationRoutes {
		// alpha:maintainer must not authorize beta, in either binding order.
		codeAB, outAB := doBindingReq(t, ts, rt.method, rt.path(betaID), tokMixAB, "", rt.body)
		codeBA, outBA := doBindingReq(t, ts, rt.method, rt.path(betaID), tokMixBA, "", rt.body)
		if codeAB != http.StatusForbidden || codeBA != http.StatusForbidden {
			t.Fatalf("%s on beta: ab=%d ba=%d, want both 403", rt.name, codeAB, codeBA)
		}
		if outAB["code"] != "policy_denied" || outBA["code"] != outAB["code"] {
			t.Fatalf("%s on beta codes differ by binding order: ab=%v ba=%v", rt.name, outAB["code"], outBA["code"])
		}
		// Both orders are allowed on alpha through the maintainer binding.
		if code, _ := doBindingReq(t, ts, rt.method, rt.path(alphaID), tokMixAB, "", rt.body); code == http.StatusForbidden || code == http.StatusNotFound {
			t.Fatalf("%s on alpha with mix-ab status = %d, want allowed", rt.name, code)
		}
		if code, _ := doBindingReq(t, ts, rt.method, rt.path(alphaID), tokMixBA, "", rt.body); code == http.StatusForbidden || code == http.StatusNotFound {
			t.Fatalf("%s on alpha with mix-ba status = %d, want allowed", rt.name, code)
		}
	}
	// Track PR into beta is refused for the same reason, in both orders.
	for _, tok := range []string{tokMixAB, tokMixBA} {
		code, out := doBindingReq(t, ts, http.MethodPost, "/v1/prs/track", tok, "", map[string]any{
			"url": "https://github.com/o/r/pull/1", "project": "beta", "direction": "incoming"})
		if code != http.StatusForbidden || out["code"] != "policy_denied" {
			t.Fatalf("track into beta with %s = %d %v, want 403 policy_denied", tok, code, out["code"])
		}
	}
}

func TestTrackPRAndMaterializeEnforcePolicy(t *testing.T) {
	t.Parallel()
	ts, _, _ := newMutationPolicyServer(t, nil, nil)
	trackBody := map[string]any{"url": "https://github.com/o/r/pull/7", "project": "alpha", "direction": "incoming"}
	if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/prs/track", "tok-view", "", trackBody); code != http.StatusForbidden || out["code"] != "policy_denied" {
		t.Fatalf("viewer track = %d %v, want 403 policy_denied", code, out["code"])
	}
	if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/prs/track", "tok-rep", "", trackBody); code != http.StatusForbidden || out["code"] != "policy_denied" {
		t.Fatalf("reporter track = %d %v, want 403 policy_denied", code, out["code"])
	}
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/prs/track", "tok-maint", "", trackBody); code != http.StatusCreated {
		t.Fatalf("maintainer track = %d, want 201", code)
	}

	// Roadmap entry to materialize, synced by the maintainer binding.
	snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{
		RepoKey: "alpha-feature", Title: "Alpha feature", Section: "Now",
		Visibility: "public", SyncedAt: time.Now().UTC().Truncate(time.Second),
	}}}
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/projects/alpha/roadmap/sync", "tok-maint", "", snap); code != http.StatusOK {
		t.Fatalf("maintainer roadmap sync = %d, want 200", code)
	}
	mat := map[string]any{"repo_key": "alpha-feature"}
	if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/projects/alpha/roadmap/materialize", "tok-view", "", mat); code != http.StatusForbidden || out["code"] != "policy_denied" {
		t.Fatalf("viewer materialize = %d %v, want 403 policy_denied", code, out["code"])
	}
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/projects/alpha/roadmap/materialize", "tok-rep", "", mat); code != http.StatusCreated {
		t.Fatalf("reporter materialize = %d, want 201", code)
	}
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/projects/alpha/roadmap/materialize", "tok-maint", "", map[string]any{"repo_key": "missing"}); code != http.StatusNotFound {
		t.Fatalf("materialize missing entry = %d, want 404", code)
	}
}

// findRequestLine returns the most recent structured request log line for the given path.
func findRequestLine(t *testing.T, logs string, path string) string {
	t.Helper()
	lines := strings.Split(logs, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.Contains(lines[i], "path="+path+" ") {
			return lines[i]
		}
	}
	t.Fatalf("no request log line for %s in:\n%s", path, logs)
	return ""
}

func TestSyncAuditRecordsParticipantAndBinding(t *testing.T) {
	t.Parallel()
	bridgeAllow := []model.PolicyRule{{ID: "bridge-maint", Principals: []string{"binding:alpha:maintainer"}, Actions: []string{"bridge:sync"}, Effect: "allow"}}
	var logs bytes.Buffer
	ts, _, _ := newMutationPolicyServer(t, &logs, bridgeAllow)
	const spoof = "project:alpha/agent"

	snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: "t", Visibility: "public", SyncedAt: time.Now().UTC().Truncate(time.Second)}}}
	docs := model.DocsSnapshot{Project: "alpha", ContentHash: "h", SyncedAt: time.Now().UTC().Truncate(time.Second),
		Docs: []model.DocEntry{{RepoPath: "docs/a.md", Title: "A", Visibility: "public", ContentHash: "h"}}}
	bridge := model.BridgeSyncPayload{Bridge: "link", Tickets: []model.BridgeTicketPayload{{RemoteID: "r1", Project: "alpha", Title: "bridged"}}}

	// Allowed bridge sync: the maintainer binding is granted bridge:sync by an explicit rule
	// (the built-in default is deny for binding principals). X-Actor is spoofed and must stay informational.
	if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/bridges/link/sync", "tok-maint", spoof, bridge); code != http.StatusOK {
		t.Fatalf("maintainer bridge sync = %d %v, want 200", code, out)
	}
	line := findRequestLine(t, logs.String(), "/v1/bridges/link/sync")
	if !strings.Contains(line, "participant=participant:maint") || !strings.Contains(line, "binding=alpha:maintainer") || !strings.Contains(line, "actor="+spoof) {
		t.Fatalf("allowed bridge sync audit = %s", line)
	}

	// Roadmap and doc sync: the maintainer pair grants roadmap:sync and doc:sync on alpha.
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/projects/alpha/roadmap/sync", "tok-maint", spoof, snap); code != http.StatusOK {
		t.Fatalf("maintainer roadmap sync = %d, want 200", code)
	}
	line = findRequestLine(t, logs.String(), "/v1/projects/alpha/roadmap/sync")
	if !strings.Contains(line, "participant=participant:maint") || !strings.Contains(line, "binding=alpha:maintainer") {
		t.Fatalf("allowed roadmap sync audit = %s", line)
	}
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/projects/alpha/docs/sync", "tok-maint", spoof, docs); code != http.StatusOK {
		t.Fatalf("maintainer docs sync = %d, want 200", code)
	}
	line = findRequestLine(t, logs.String(), "/v1/projects/alpha/docs/sync")
	if !strings.Contains(line, "participant=participant:maint") || !strings.Contains(line, "binding=alpha:maintainer") {
		t.Fatalf("allowed docs sync audit = %s", line)
	}
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/projects/alpha/roadmap/sync", "tok-rep", spoof, snap); code != http.StatusForbidden {
		t.Fatalf("reporter roadmap sync = %d, want 403", code)
	}
	line = findRequestLine(t, logs.String(), "/v1/projects/alpha/roadmap/sync")
	if !strings.Contains(line, "participant=participant:rep") || strings.Contains(line, "binding=") {
		t.Fatalf("denied roadmap sync audit = %s", line)
	}
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/projects/alpha/docs/sync", "tok-view", spoof, docs); code != http.StatusForbidden {
		t.Fatalf("viewer docs sync = %d, want 403", code)
	}
	line = findRequestLine(t, logs.String(), "/v1/projects/alpha/docs/sync")
	if !strings.Contains(line, "participant=participant:view") || strings.Contains(line, "binding=") {
		t.Fatalf("denied docs sync audit = %s", line)
	}
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/bridges/link/sync", "tok-view", spoof, bridge); code != http.StatusForbidden {
		t.Fatalf("viewer bridge sync = %d, want 403", code)
	}
	line = findRequestLine(t, logs.String(), "/v1/bridges/link/sync")
	if !strings.Contains(line, "participant=participant:view") || strings.Contains(line, "binding=") {
		t.Fatalf("denied bridge sync audit = %s", line)
	}
}

func TestLegacySyncTokenUnchangedByAudit(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	ts, _, _ := newMutationPolicyServer(t, &logs, nil)
	snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "k", Title: "t", Visibility: "public", SyncedAt: time.Now().UTC().Truncate(time.Second)}}}
	if code, _ := doBindingReq(t, ts, http.MethodPost, "/v1/projects/alpha/roadmap/sync", tokLegacy, "", snap); code != http.StatusOK {
		t.Fatalf("legacy roadmap sync = %d, want 200", code)
	}
	line := findRequestLine(t, logs.String(), "/v1/projects/alpha/roadmap/sync")
	if strings.Contains(line, "participant=") || strings.Contains(line, "binding=") {
		t.Fatalf("legacy sync should not record binding audit: %s", line)
	}
}

// TestAckRevisionRouteAcknowledgesReadRevision checks the revision-bound ack route: a token read
// from GET is accepted and returns an ack object; a malformed token is rejected with nothing
// written; an unknown ticket is a plain 404.
func TestAckRevisionRouteAcknowledgesReadRevision(t *testing.T) {
	t.Parallel()
	ts, _, _ := newMutationPolicyServer(t, nil, nil)
	id := fileMutationTicket(t, ts, tokLegacy, "alpha")
	code, detail := doBindingReq(t, ts, http.MethodGet, "/v1/tickets/"+id, tokLegacy, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200", code)
	}
	rev, _ := detail["revision"].(string)
	if rev == "" {
		t.Fatalf("GET ticket has no revision key: %v", detail)
	}
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/ack-revision", tokLegacy, "", map[string]any{"revision": rev})
	if code != http.StatusOK {
		t.Fatalf("ack-revision status = %d, body %v, want 200", code, out)
	}
	if _, ok := out["ack"].(map[string]any); !ok {
		t.Fatalf("ack-revision response has no ack object: %v", out)
	}
	code, out = doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/ack-revision", tokLegacy, "", map[string]any{"revision": "not-a-token"})
	if code != http.StatusBadRequest || out["code"] != "invalid_revision" {
		t.Fatalf("malformed revision status = %d code = %v, want 400 invalid_revision", code, out["code"])
	}
	code, _ = doBindingReq(t, ts, http.MethodPost, "/v1/tickets/ALPHA-999/ack-revision", tokLegacy, "", map[string]any{"revision": rev})
	if code != http.StatusNotFound {
		t.Fatalf("missing ticket status = %d, want 404", code)
	}
}

package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// seedRoadmapFixture adopts alpha (personal, public) and beta (work boundary, public) and
// syncs one public roadmap entry into beta.
func seedRoadmapFixture(t *testing.T, ts interface{ Client() *http.Client }, url, adminTok string) {
	t.Helper()
	client := ts.Client()
	for _, body := range []map[string]any{
		{"slug": "alpha", "boundary": "personal", "visibility": "public"},
		{"slug": "beta", "boundary": "work", "visibility": "public"},
	} {
		code, raw := doReq(t, client, "POST", url+"/v1/projects", adminTok, "human:admin", "", body)
		if code != http.StatusCreated {
			t.Fatalf("adopt %v: status=%d body=%s", body["slug"], code, raw)
		}
	}
}

func TestCompartmentHTTP(t *testing.T) {
	const (
		adminTok = "fb_admin_unscoped"
		alphaTok = "fb_alpha_scoped"
	)
	ts, h := newScopedTestServer(t, []config.TokenEntry{
		{Name: "admin", Value: adminTok},
		{Name: "alpha-jail", Value: alphaTok, Project: "alpha"},
	})
	client := ts.Client()
	seedRoadmapFixture(t, ts, ts.URL, adminTok)
	if _, err := h.Store().GetProject("beta"); err != nil {
		t.Fatalf("beta missing: %v", err)
	}
	code, body := doReq(t, client, "POST", ts.URL+"/v1/tickets", adminTok, "human:admin", "", map[string]any{
		"project": "beta", "kind": "task", "title": "zebra compartment secret",
	})
	if code != http.StatusCreated {
		t.Fatalf("create beta ticket: status=%d body=%s", code, body)
	}
	betaTicket := decodeJSONMap(t, body)["id"].(string)

	// Cross-compartment caller: beta is a work-boundary project, alpha's token is personal.
	code, body = doReq(t, client, "GET", ts.URL+"/v1/tickets/"+betaTicket, alphaTok, "", "", nil)
	if code == http.StatusOK {
		t.Fatalf("cross-compartment ticket read leaked: %s", body)
	}
	for _, path := range []string{"/v1/projects/beta/roadmap", "/v1/projects/beta/docs", "/v1/projects/beta/docs/README.md"} {
		code, body = doReq(t, client, "GET", ts.URL+path, alphaTok, "", "", nil)
		if code != http.StatusNotFound {
			t.Fatalf("GET %s as alpha: status=%d body=%s, want 404", path, code, body)
		}
		if strings.Contains(string(body), "beta") {
			t.Fatalf("GET %s leaked project name: %s", path, body)
		}
	}

	// Zero existence leakage: search and project listing omit beta's hits and slug.
	code, body = doReq(t, client, "GET", ts.URL+"/v1/search?q=zebra", alphaTok, "", "", nil)
	if code != http.StatusOK || strings.Contains(string(body), betaTicket) {
		t.Fatalf("search leaked beta hit: status=%d body=%s", code, body)
	}
	code, body = doReq(t, client, "GET", ts.URL+"/v1/projects", alphaTok, "", "", nil)
	if code != http.StatusOK || strings.Contains(string(body), `"beta"`) {
		t.Fatalf("project listing leaked beta: status=%d body=%s", code, body)
	}
}

func TestRoadmapSyncAPI(t *testing.T) {
	const adminTok = "fb_admin_unscoped"
	ts, _ := newScopedTestServer(t, []config.TokenEntry{{Name: "admin", Value: adminTok}})
	client := ts.Client()
	seedRoadmapFixture(t, ts, ts.URL, adminTok)

	snap := model.RoadmapSnapshot{
		Entries: []model.RoadmapEntry{{
			RepoKey: "alpha-feature", Title: "Alpha feature", Section: "Now",
			Visibility: "public", SyncedAt: time.Now().UTC().Truncate(time.Second),
		}},
	}
	code, body := doReq(t, client, "POST", ts.URL+"/v1/projects/alpha/roadmap/sync", adminTok, "human:admin", "", snap)
	if code != http.StatusOK {
		t.Fatalf("first sync: status=%d body=%s", code, body)
	}
	first := decodeJSONMap(t, body)
	if first["no_op"] == true {
		t.Fatalf("first sync reported no-op: %s", body)
	}

	code, body = doReq(t, client, "POST", ts.URL+"/v1/projects/alpha/roadmap/sync", adminTok, "human:admin", "", snap)
	if code != http.StatusOK {
		t.Fatalf("identical sync: status=%d body=%s", code, body)
	}
	if decodeJSONMap(t, body)["no_op"] != true {
		t.Fatalf("identical sync was not a no-op: %s", body)
	}

	// Payload above 1 MiB is rejected with 413.
	huge := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{
		RepoKey: "big", Title: "big", Body: strings.Repeat("x", model.MaxSnapshotBytes+1),
	}}}
	code, body = doReq(t, client, "POST", ts.URL+"/v1/projects/alpha/roadmap/sync", adminTok, "human:admin", "", huge)
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized sync: status=%d body=%s, want 413", code, body)
	}

	// Materialize once: first call creates (201), second returns the same ticket (200).
	mat := map[string]any{"repo_key": "alpha-feature"}
	code, body = doReq(t, client, "POST", ts.URL+"/v1/projects/alpha/roadmap/materialize", adminTok, "project:alpha/agent", "", mat)
	if code != http.StatusCreated {
		t.Fatalf("first materialize: status=%d body=%s", code, body)
	}
	id := decodeJSONMap(t, body)["ticket"].(map[string]any)["id"]
	code, body = doReq(t, client, "POST", ts.URL+"/v1/projects/alpha/roadmap/materialize", adminTok, "project:alpha/agent", "", mat)
	if code != http.StatusOK {
		t.Fatalf("second materialize: status=%d body=%s", code, body)
	}
	if again := decodeJSONMap(t, body)["ticket"].(map[string]any)["id"]; again != id {
		t.Fatalf("materialize created a second ticket: %v vs %v", again, id)
	}
}

// TestCompartmentWebUIHidesDeniedProjects checks that the read-only Web UI applies the same
// isolation as the API: a token bound to alpha must not see beta tickets on the board, in
// search, or on the ticket detail page (which must return the uniform 404).
func TestCompartmentWebUIHidesDeniedProjects(t *testing.T) {
	ts, _, h := newPolicyTestServer(t, false)
	beta, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "zebra compartment secret", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}
	_, missingBody := getReadSurface(t, ts, "tok-alpha", "/tickets/NOPE-999")
	for _, path := range []string{"/", "/?q=zebra", "/tickets/" + beta.ID} {
		code, body := getReadSurface(t, ts, "tok-alpha", path)
		if strings.Contains(body, "zebra compartment secret") || strings.Contains(body, beta.ID) {
			t.Fatalf("GET %s as alpha leaked beta ticket (status=%d)", path, code)
		}
		if path == "/tickets/"+beta.ID && (code != http.StatusNotFound || body != missingBody) {
			t.Fatalf("GET %s as alpha = %d %q, want uniform 404 matching missing ticket %q", path, code, body, missingBody)
		}
	}
}

// TestWebRoadmapRoutesIsolation checks GET /roadmap and GET /projects/{slug}/roadmap: a
// principal without access to beta gets the same 404 as for a missing project, and beta's
// entries, titles, and slug never appear in the aggregate page or sidebar.
func TestWebRoadmapRoutesIsolation(t *testing.T) {
	ts, _, h := newPolicyTestServer(t, false)
	if _, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-public", Title: "Beta public roadmap", Section: "Now", Visibility: "public"},
		{RepoKey: "beta-secret", Title: "Zebra hidden plan", Section: "Now", Visibility: "private"},
	}}); err != nil {
		t.Fatalf("SyncRoadmap beta: %v", err)
	}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "alpha-public", Title: "Alpha public roadmap", Section: "Now", Visibility: "public"},
	}}); err != nil {
		t.Fatalf("SyncRoadmap alpha: %v", err)
	}

	// Alpha-bound token: disallowed project and missing project share one 404 body.
	code, missing := getReadSurface(t, ts, "tok-alpha", "/projects/nosuch/roadmap")
	if code != http.StatusNotFound {
		t.Fatalf("missing project status = %d, want 404", code)
	}
	code, denied := getReadSurface(t, ts, "tok-alpha", "/projects/beta/roadmap")
	if code != http.StatusNotFound || denied != missing {
		t.Fatalf("disallowed project = %d %q, want uniform 404 %q", code, denied, missing)
	}
	code, body := getReadSurface(t, ts, "tok-alpha", "/roadmap")
	if code != http.StatusOK {
		t.Fatalf("GET /roadmap as alpha status = %d", code)
	}
	for _, leak := range []string{"Beta public roadmap", "Zebra hidden plan", "/projects/beta", "?project=beta"} {
		if strings.Contains(body, leak) {
			t.Fatalf("GET /roadmap as alpha leaked %q", leak)
		}
	}
	if !strings.Contains(body, "Alpha public roadmap") {
		t.Fatalf("GET /roadmap as alpha omitted its own public entry")
	}
	code, body = getReadSurface(t, ts, "tok-alpha", "/projects/alpha/roadmap")
	if code != http.StatusOK || !strings.Contains(body, "Alpha public roadmap") {
		t.Fatalf("GET /projects/alpha/roadmap as alpha = %d, want 200 with own entry", code)
	}

	// Multi-project token sees beta; its page must match the API's per-item visibility.
	code, body = getReadSurface(t, ts, "tok-multi", "/projects/beta/roadmap")
	if code != http.StatusOK || !strings.Contains(body, "Beta public roadmap") {
		t.Fatalf("GET /projects/beta/roadmap as multi = %d, want 200 with public entry", code)
	}
	apiCode, apiBody := doReq(t, ts.Client(), "GET", ts.URL+"/v1/projects/beta/roadmap", "tok-multi", "", "", nil)
	if apiCode != http.StatusOK {
		t.Fatalf("API beta roadmap as multi = %d", apiCode)
	}
	apiShowsSecret := strings.Contains(string(apiBody), "Zebra hidden plan")
	if strings.Contains(body, "Zebra hidden plan") != apiShowsSecret {
		t.Fatalf("web and API disagree on private entry visibility (api shows=%v)", apiShowsSecret)
	}
}

// TestWebRoadmapMaterializedLinkAndBoardSeparation checks that materialized roadmap tickets are
// linked from the Roadmap tab but stay out of the default board.
func TestWebRoadmapMaterializedLinkAndBoardSeparation(t *testing.T) {
	ts, _, h := newPolicyTestServer(t, false)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "alpha-feature", Title: "Quokka roadmap feature", Section: "Now", Visibility: "public"},
	}}); err != nil {
		t.Fatalf("SyncRoadmap: %v", err)
	}
	tk, _, err := h.MaterializeRoadmapEntry(hub.MaterializeRoadmapInput{Project: "alpha", RepoKey: "alpha-feature", Actor: "test"})
	if err != nil {
		t.Fatalf("MaterializeRoadmapEntry: %v", err)
	}
	_, body := getReadSurface(t, ts, "tok-hub", "/projects/alpha/roadmap")
	if !strings.Contains(body, `href="/tickets/`+tk.ID+`"`) {
		t.Fatalf("roadmap tab missing materialized ticket link %s", tk.ID)
	}
	if !strings.Contains(body, "Quokka roadmap feature") {
		t.Fatalf("roadmap tab missing synced entry title")
	}
	_, board := getReadSurface(t, ts, "tok-hub", "/?project=alpha")
	if strings.Contains(board, tk.ID) {
		t.Fatalf("kind:roadmap ticket %s leaked onto the default board", tk.ID)
	}
	_, all := getReadSurface(t, ts, "tok-hub", "/roadmap")
	if !strings.Contains(all, "Roadmap") || !strings.Contains(all, "Quokka roadmap feature") {
		t.Fatalf("aggregate /roadmap missing alpha entry")
	}
}

// TestWebRoadmapOriginatingTicketsFiltered checks that originating ticket refs the reader cannot
// read are omitted from the Roadmap tab, leaving no link or ID behind.
func TestWebRoadmapOriginatingTicketsFiltered(t *testing.T) {
	ts, _, h := newPolicyTestServer(t, false)
	hidden, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "hidden origin", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{
		RepoKey: "alpha-origin", Title: "Origin entry", Section: "Now", Visibility: "public",
		OriginatingTickets: []string{hidden.ID},
	}}}); err != nil {
		t.Fatalf("SyncRoadmap: %v", err)
	}
	code, body := getReadSurface(t, ts, "tok-alpha", "/projects/alpha/roadmap")
	if code != http.StatusOK || !strings.Contains(body, "Origin entry") {
		t.Fatalf("alpha roadmap = %d, want 200 with entry", code)
	}
	if strings.Contains(body, hidden.ID) {
		t.Fatalf("roadmap leaked hidden originating ticket %s", hidden.ID)
	}
}

// TestCharterReadWithoutDiscovery pins tg-5c c1: a public charter is readable by a caller that
// cannot discover the project, and reading it never lists or counts the project.
// charterTestTokens: admin is unscoped; reader is an unbound hub token that the policy below
// hides from beta's discovery, roadmap and ticket reads while leaving charter reads to sharing.yaml.
const (
	charterAdminTok  = "fb_admin_unscoped"
	charterReaderTok = "fb_reader_undiscoverable"
	charterAlphaTok  = "fb_alpha_scoped"
	charterDeniedTok = "fb_denied_charter"
)

func newCharterServer(t *testing.T, webUI bool) (*httptest.Server, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens: []config.TokenEntry{
			{Name: "admin", Value: charterAdminTok},
			{Name: "reader", Value: charterReaderTok},
			{Name: "alpha-jail", Value: charterAlphaTok, Project: "alpha"},
			{Name: "denied", Value: charterDeniedTok},
		},
		Policy: model.PolicyConfig{Rules: []model.PolicyRule{{
			ID:         "hide-beta-from-reader",
			Principals: []string{"hub:reader"},
			Actions:    []string{policy.ActionProjectDiscover, policy.ActionRoadmapRead, policy.ActionTicketRead},
			Projects:   []string{"beta"},
			Effect:     "forbid",
			Reason:     "undiscoverable",
		}, {
			ID:         "deny-charter-and-sync-for-denied",
			Principals: []string{"hub:denied"},
			Actions:    []string{policy.ActionCharterRead, policy.ActionDocSync},
			Projects:   []string{"beta"},
			Effect:     "forbid",
			Reason:     "quarantined",
		}}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	srv, err := New(h, Options{DisableWebUI: !webUI, HeartbeatInterval: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, h
}

func writeCharterSharing(t *testing.T, h *hub.Hub, project, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.Store().Root(), project, store.SharingFileName), []byte(content), 0o644); err != nil {
		t.Fatalf("write sharing.yaml: %v", err)
	}
}

// TestCharterReadWithoutDiscovery: one undiscoverable caller reads the public charter while the
// roadmap is 404 and beta stays absent from project listing, search and the Web sidebar.
func TestCharterReadWithoutDiscovery(t *testing.T) {
	ts, h := newCharterServer(t, true)
	client := ts.Client()
	seedRoadmapFixture(t, ts, ts.URL, charterAdminTok)
	writeCharterSharing(t, h, "beta", "charter:\n  visibility: public\n")
	charterPath := ts.URL + "/v1/projects/beta/charter"
	code, body := doReq(t, client, "PUT", charterPath, charterAdminTok, "human:admin", "", map[string]any{
		"title": "Beta charter", "body": "# Beta\nshared text",
	})
	if code != http.StatusOK {
		t.Fatalf("publish charter: status=%d body=%s", code, body)
	}
	beta, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "zebra undiscoverable", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}

	code, body = doReq(t, client, "GET", charterPath, charterReaderTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("reader read charter: status=%d body=%s, want 200", code, body)
	}
	wantKeys := []string{"body", "content_hash", "published_at", "published_by", "title"}
	gotKeys := make([]string, 0, len(decodeJSONMap(t, body)))
	for k := range decodeJSONMap(t, body) {
		gotKeys = append(gotKeys, k)
	}
	slices.Sort(gotKeys)
	if !slices.Equal(gotKeys, wantKeys) {
		t.Fatalf("charter response keys = %v, want exactly %v", gotKeys, wantKeys)
	}

	code, body = doReq(t, client, "GET", ts.URL+"/v1/projects/beta/roadmap", charterReaderTok, "", "", nil)
	if code != http.StatusNotFound {
		t.Fatalf("reader roadmap read: status=%d body=%s, want 404", code, body)
	}
	code, body = doReq(t, client, "GET", ts.URL+"/v1/projects", charterReaderTok, "", "", nil)
	if code != http.StatusOK || strings.Contains(string(body), `"beta"`) {
		t.Fatalf("project listing leaked beta after charter read: status=%d body=%s", code, body)
	}
	code, body = doReq(t, client, "GET", ts.URL+"/v1/search?q=zebra", charterReaderTok, "", "", nil)
	if code != http.StatusOK || strings.Contains(string(body), beta.ID) {
		t.Fatalf("search counted beta after charter read: status=%d body=%s", code, body)
	}
	for _, path := range []string{"/", "/roadmap"} {
		code, page := getReadSurface(t, ts, charterReaderTok, path)
		if code != http.StatusOK || strings.Contains(page, "beta") {
			t.Fatalf("web %s leaked beta after charter read: status=%d", path, code)
		}
	}
}

// TestCharterDisclosureFromSharingOnly: every non-served case returns the same 404 bytes as the
// narrowed-token 404, publishing never edits sharing.yaml or widens disclosure, and publishing
// needs doc:sync.
func TestCharterDisclosureFromSharingOnly(t *testing.T) {
	ts, h := newCharterServer(t, false)
	client := ts.Client()
	seedRoadmapFixture(t, ts, ts.URL, charterAdminTok)
	charterPath := ts.URL + "/v1/projects/beta/charter"
	sharingPath := filepath.Join(h.Store().Root(), "beta", store.SharingFileName)
	chartPath := filepath.Join(h.Store().Root(), "beta", "snapshots", "charter.json")
	writeCharterSharing(t, h, "beta", "charter:\n  visibility: public\n")
	if code, body := doReq(t, client, "PUT", charterPath, charterAdminTok, "human:admin", "", map[string]any{"title": "B", "body": "one"}); code != http.StatusOK {
		t.Fatalf("publish charter: status=%d body=%s", code, body)
	}

	// Reference 404: a token narrowed to alpha is refused before sharing.yaml is read.
	code, narrowed := doReq(t, client, "GET", charterPath, charterAlphaTok, "", "", nil)
	if code != http.StatusNotFound {
		t.Fatalf("narrowed read: status=%d body=%s, want 404", code, narrowed)
	}
	assert404 := func(name string) {
		t.Helper()
		code, body := doReq(t, client, "GET", charterPath, charterReaderTok, "", "", nil)
		if code != http.StatusNotFound || !bytes.Equal(body, narrowed) {
			t.Fatalf("%s: status=%d body=%s, want shared 404 %s", name, code, body, narrowed)
		}
	}

	// Policy denial: the denied caller reaches the policy check and gets the same bytes.
	code, denied := doReq(t, client, "GET", charterPath, charterDeniedTok, "", "", nil)
	if code != http.StatusNotFound || !bytes.Equal(denied, narrowed) {
		t.Fatalf("policy denial: status=%d body=%s, want shared 404 %s", code, denied, narrowed)
	}
	writeCharterSharing(t, h, "beta", "roadmap_source: not-a-repo\n")
	assert404("missing charter block")
	writeCharterSharing(t, h, "beta", "charter: [unterminated\n")
	assert404("malformed sharing.yaml")
	writeCharterSharing(t, h, "beta", "charter:\n  visibility: public\n")
	if err := os.Remove(chartPath); err != nil {
		t.Fatalf("remove charter.json: %v", err)
	}
	assert404("missing charter file")

	// Publishing leaves sharing.yaml unchanged and cannot make a private charter readable.
	writeCharterSharing(t, h, "beta", "charter:\n  visibility: private\n")
	sharingBefore, err := os.ReadFile(sharingPath)
	if err != nil {
		t.Fatalf("read sharing.yaml: %v", err)
	}
	if code, body := doReq(t, client, "PUT", charterPath, charterAdminTok, "human:admin", "", map[string]any{"title": "B", "body": "two"}); code != http.StatusOK {
		t.Fatalf("publish private charter: status=%d body=%s", code, body)
	}
	if after, _ := os.ReadFile(sharingPath); !bytes.Equal(sharingBefore, after) {
		t.Fatalf("publish changed sharing.yaml")
	}
	code, body := doReq(t, client, "GET", charterPath, charterDeniedTok, "", "", nil)
	if code != http.StatusNotFound || !bytes.Equal(body, narrowed) {
		t.Fatalf("private charter after publish: status=%d body=%s", code, body)
	}

	// Publishing needs doc:sync: a discoverable caller without it gets 403; an undiscoverable one 404.
	writeCharterSharing(t, h, "beta", "charter:\n  visibility: public\n")
	if code, body := doReq(t, client, "PUT", charterPath, charterDeniedTok, "", "", map[string]any{"title": "x", "body": "y"}); code != http.StatusForbidden {
		t.Fatalf("publish without doc:sync: status=%d body=%s, want 403", code, body)
	}
	if code, body := doReq(t, client, "PUT", charterPath, charterAlphaTok, "", "", map[string]any{"title": "x", "body": "y"}); code != http.StatusNotFound {
		t.Fatalf("undiscoverable publish: status=%d body=%s, want 404", code, body)
	}

	// Reindex leaves the served charter unchanged.
	before, _ := os.ReadFile(chartPath)
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	if after, _ := os.ReadFile(chartPath); !bytes.Equal(before, after) {
		t.Fatalf("reindex changed charter.json")
	}
	code, body = doReq(t, client, "GET", charterPath, charterReaderTok, "", "", nil)
	if code != http.StatusOK || !bytes.Contains(body, []byte(`"title":"B"`)) {
		t.Fatalf("served charter after reindex: status=%d body=%s", code, body)
	}
}

// TestCharterPublishRefusalsAndNoOp pins the publish rules: invalid-charter refusals that leave
// charter.json byte-identical, and an identical republish as a no-op.
func TestCharterPublishRefusalsAndNoOp(t *testing.T) {
	ts, h := newCharterServer(t, false)
	client := ts.Client()
	seedRoadmapFixture(t, ts, ts.URL, charterAdminTok)
	chartPath := filepath.Join(h.Store().Root(), "alpha", "snapshots", "charter.json")
	charterURL := ts.URL + "/v1/projects/alpha/charter"

	code, body := doReq(t, client, "PUT", charterURL, charterAdminTok, "human:admin", "", map[string]any{"title": "A", "body": "one"})
	if code != http.StatusOK {
		t.Fatalf("first publish: status=%d body=%s", code, body)
	}
	before, err := os.ReadFile(chartPath)
	if err != nil {
		t.Fatalf("read charter.json: %v", err)
	}

	code, body = doReq(t, client, "PUT", charterURL, charterAdminTok, "human:admin", "", map[string]any{"title": "A", "body": "one"})
	if code != http.StatusOK || !strings.Contains(string(body), `"no_op":true`) {
		t.Fatalf("identical republish: status=%d body=%s, want no_op", code, body)
	}
	if after, _ := os.ReadFile(chartPath); !bytes.Equal(before, after) {
		t.Fatalf("no-op publish rewrote charter.json")
	}

	for _, payload := range []map[string]any{
		{"title": "a\u0000b", "body": "two"},
		{"title": "A", "body": ""},
	} {
		code, body = doReq(t, client, "PUT", charterURL, charterAdminTok, "human:admin", "", payload)
		if code != http.StatusBadRequest || !strings.Contains(string(body), "invalid_charter") {
			t.Fatalf("publish %v: status=%d body=%s, want 400 invalid_charter", payload, code, body)
		}
		if after, _ := os.ReadFile(chartPath); !bytes.Equal(before, after) {
			t.Fatalf("refused publish %v changed charter.json", payload)
		}
	}
}

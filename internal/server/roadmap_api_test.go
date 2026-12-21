package server

import (
	"bytes"
	"encoding/json"
	"errors"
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
	"github.com/mschulkind-oss/flapboard/internal/web"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	beta, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "zebra compartment secret", Kind: "task", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket beta: %v", err)
	}
	_, missingBody := getReadSurface(t, ts, "tok-alpha", "/v1/ui/tickets/NOPE-999")
	for _, path := range []string{"/v1/ui/board", "/v1/ui/board?q=zebra", "/v1/ui/tickets/" + beta.ID} {
		code, body := getReadSurface(t, ts, "tok-alpha", path)
		if strings.Contains(body, "zebra compartment secret") || strings.Contains(body, beta.ID) {
			t.Fatalf("GET %s as alpha leaked beta ticket (status=%d)", path, code)
		}
		if path == "/v1/ui/tickets/"+beta.ID && (code != http.StatusNotFound || body != missingBody) {
			t.Fatalf("GET %s as alpha = %d %q, want uniform 404 matching missing ticket %q", path, code, body, missingBody)
		}
	}
}

// getRoadmapView fetches a /v1/ui/roadmap path and decodes web.RoadmapData on 200.
func getRoadmapView(t *testing.T, ts *httptest.Server, token, path string) (int, string, web.RoadmapData) {
	t.Helper()
	code, body := getReadSurface(t, ts, token, path)
	var view web.RoadmapData
	if code == http.StatusOK {
		if err := json.Unmarshal([]byte(body), &view); err != nil {
			t.Fatalf("decode GET %s: %v", path, err)
		}
	}
	return code, body, view
}

// roadmapEntryTitles lists every entry title across a roadmap view's sections.
func roadmapEntryTitles(view web.RoadmapData) []string {
	var titles []string
	for _, sec := range view.Sections {
		for _, e := range sec.Entries {
			titles = append(titles, e.Title)
		}
	}
	return titles
}

// TestWebRoadmapRoutesIsolation checks /v1/ui/roadmap, including ?project={slug}: a
// principal without access to beta gets the same 404 as for a missing project, and beta's
// entries and titles never appear in the aggregate view.
func TestWebRoadmapRoutesIsolation(t *testing.T) {
	t.Parallel()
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
	missingCode, missing := getReadSurface(t, ts, "tok-alpha", "/v1/ui/roadmap?project=nosuch")
	if missingCode != http.StatusNotFound {
		t.Fatalf("missing project status = %d, want 404", missingCode)
	}
	code, denied := getReadSurface(t, ts, "tok-alpha", "/v1/ui/roadmap?project=beta")
	if code != http.StatusNotFound || denied != missing {
		t.Fatalf("disallowed project = %d %q, want uniform 404 %q", code, denied, missing)
	}
	code, body, all := getRoadmapView(t, ts, "tok-alpha", "/v1/ui/roadmap")
	if code != http.StatusOK {
		t.Fatalf("GET /v1/ui/roadmap as alpha status = %d", code)
	}
	for _, leak := range []string{"Beta public roadmap", "Zebra hidden plan", `"beta"`} {
		if strings.Contains(body, leak) {
			t.Fatalf("GET /v1/ui/roadmap as alpha leaked %q", leak)
		}
	}
	if titles := roadmapEntryTitles(all); !slices.Contains(titles, "Alpha public roadmap") {
		t.Fatalf("GET /v1/ui/roadmap as alpha titles = %v, want own public entry", titles)
	}
	code, _, own := getRoadmapView(t, ts, "tok-alpha", "/v1/ui/roadmap?project=alpha")
	if code != http.StatusOK || !slices.Contains(roadmapEntryTitles(own), "Alpha public roadmap") {
		t.Fatalf("GET /v1/ui/roadmap?project=alpha as alpha = %d, want 200 with own entry", code)
	}

	// Multi-project token sees beta; its view must match the API's per-item visibility.
	code, body, beta := getRoadmapView(t, ts, "tok-multi", "/v1/ui/roadmap?project=beta")
	if code != http.StatusOK || !slices.Contains(roadmapEntryTitles(beta), "Beta public roadmap") {
		t.Fatalf("GET /v1/ui/roadmap?project=beta as multi = %d, want 200 with public entry", code)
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
	t.Parallel()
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
	_, _, view := getRoadmapView(t, ts, "tok-hub", "/v1/ui/roadmap?project=alpha")
	linked := false
	for _, sec := range view.Sections {
		for _, e := range sec.Entries {
			if e.TicketID == tk.ID && e.Title == "Quokka roadmap feature" {
				linked = true
			}
		}
	}
	if !linked {
		t.Fatalf("roadmap view missing synced entry %q linked to ticket %s", "Quokka roadmap feature", tk.ID)
	}
	boardCode, boardBody := getReadSurface(t, ts, "tok-hub", "/v1/ui/board?project=alpha")
	if boardCode != http.StatusOK {
		t.Fatalf("GET /v1/ui/board?project=alpha = %d", boardCode)
	}
	var board web.BoardData
	if err := json.Unmarshal([]byte(boardBody), &board); err != nil {
		t.Fatalf("decode board: %v", err)
	}
	for _, row := range board.Tickets {
		if row.DisplayID == tk.ID {
			t.Fatalf("kind:roadmap ticket %s leaked onto the default board", tk.ID)
		}
	}
	code, _, all := getRoadmapView(t, ts, "tok-hub", "/v1/ui/roadmap")
	if code != http.StatusOK || !slices.Contains(roadmapEntryTitles(all), "Quokka roadmap feature") {
		t.Fatalf("aggregate /v1/ui/roadmap missing alpha entry")
	}
}

// TestWebRoadmapOriginatingTicketsFiltered checks that originating ticket refs the reader cannot
// read are omitted from the Roadmap tab, leaving no link or ID behind.
func TestWebRoadmapOriginatingTicketsFiltered(t *testing.T) {
	t.Parallel()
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
	code, body := getReadSurface(t, ts, "tok-alpha", "/v1/ui/roadmap?project=alpha")
	if code != http.StatusOK {
		t.Fatalf("alpha roadmap = %d, want 200", code)
	}
	var view web.RoadmapData
	if err := json.Unmarshal([]byte(body), &view); err != nil {
		t.Fatalf("decode /v1/ui/roadmap: %v", err)
	}
	var found *web.RoadmapEntryView
	for _, sec := range view.Sections {
		for i := range sec.Entries {
			if sec.Entries[i].Title == "Origin entry" {
				found = &sec.Entries[i]
			}
		}
	}
	if found == nil {
		t.Fatalf("alpha roadmap missing Origin entry: %s", body)
	}
	if slices.Contains(found.OriginatingTicketIDs, hidden.ID) || len(found.OriginatingTicketIDs) != 0 {
		t.Fatalf("roadmap leaked or kept hidden originating ticket %s: %v", hidden.ID, found.OriginatingTicketIDs)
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
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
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
	t.Parallel()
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
	for _, path := range []string{"/v1/ui/board", "/v1/ui/roadmap"} {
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
	t.Parallel()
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
	t.Parallel()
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

const (
	provAdminTok = "fb_prov_admin"
	// provScopedTok scopes ScopeProject to alpha while its project list also covers beta: it owns
	// alpha only and must not see beta's audience records.
	provScopedTok = "fb_prov_scoped"
	// provPartnerTok is a bridge token named partner with no project list: its principal is
	// bridge:partner, a non-owner that matches the partners audience of partnerSharing.
	provPartnerTok = "fb_prov_partner"
)

const provSharing = `repositories: [acme/beta]
roadmap_source: acme/beta
roadmap_audiences:
  - name: partners
    principals: [hub:partner]
  - name: fast
    principals: [hub:fast]
    maintainer_updates: true
`

// newProvenanceServer trusts X-Scope-Project, so the scoped caller's ScopeProject is alpha while its
// project list also covers beta.
func newProvenanceServer(t *testing.T) (*httptest.Server, *hub.Hub) {
	t.Helper()
	return newProvenanceServerWith(t, model.PolicyConfig{}, provSharing)
}

// newProvenanceServerWith builds the provenance fixture with the given hub policy and beta sharing.
func newProvenanceServerWith(t *testing.T, pol model.PolicyConfig, sharing string) (*httptest.Server, *hub.Hub) {
	t.Helper()
	ts, h, _ := newProvenanceServerSrv(t, pol, sharing)
	return ts, h
}

// newProvenanceServerSrv is newProvenanceServerWith that also returns the Server, so a test can set
// its sseAfterSubscribe seam.
func newProvenanceServerSrv(t *testing.T, pol model.PolicyConfig, sharing string) (*httptest.Server, *hub.Hub, *Server) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Policy:   pol,
		Tokens: []config.TokenEntry{
			{Name: "admin", Value: provAdminTok},
			{Name: "scoped", Value: provScopedTok, Projects: []string{"alpha", "beta"}},
			{Name: "partner", Kind: "bridge", Value: provPartnerTok},
		},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	srv, err := New(h, Options{DisableWebUI: true, HeartbeatInterval: 50 * time.Millisecond, TrustActorHeader: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	seedRoadmapFixture(t, ts, ts.URL, provAdminTok)
	writeCharterSharing(t, h, "beta", sharing)
	return ts, h, srv
}

// TestRollbackReadyListing: rollback_ready needs a covering forbid rule for every audience and a
// parseable sharing.yaml; a rule missing project:discover does not count.
func TestRollbackReadyListing(t *testing.T) {
	t.Parallel()
	forbid := func(actions []string, principal string) model.PolicyRule {
		return model.PolicyRule{Effect: "forbid", Actions: actions, Principals: []string{principal}}
	}
	full := []string{"project:discover", "roadmap:read", "ticket:read"}
	partial := []string{"roadmap:read", "ticket:read"}
	cases := []struct {
		name    string
		pol     model.PolicyConfig
		sharing string
		want    bool
	}{
		{"no rules", model.PolicyConfig{}, provSharing, false},
		{"roadmap and ticket only", model.PolicyConfig{Rules: []model.PolicyRule{forbid(partial, "hub:partner"), forbid(partial, "hub:fast")}}, provSharing, false},
		{"every audience covered", model.PolicyConfig{Rules: []model.PolicyRule{forbid(full, "hub:partner"), forbid(full, "hub:fast")}}, provSharing, true},
		{"one audience uncovered", model.PolicyConfig{Rules: []model.PolicyRule{forbid(full, "hub:partner")}}, provSharing, false},
		{"unparseable sharing", model.PolicyConfig{Rules: []model.PolicyRule{forbid(full, "hub:partner"), forbid(full, "hub:fast")}}, "roadmap_audiences: x\n", false},
	}
	for _, c := range cases {
		ts, _ := newProvenanceServerWith(t, c.pol, c.sharing)
		code, body := doReq(t, ts.Client(), "GET", ts.URL+"/v1/projects/beta/roadmap/versions", provAdminTok, "human:admin", "", nil)
		if code != http.StatusOK {
			t.Fatalf("%s: listing status=%d body=%s", c.name, code, body)
		}
		got := decodeJSONMap(t, body)["rollback_ready"]
		if got != c.want {
			t.Errorf("%s: rollback_ready=%v, want %v (body=%s)", c.name, got, c.want, body)
		}
	}
}

// TestRefreshNonMatchingIsNotFound: a non-owner caller whose principal does not match the named
// audience gets the shared 404 from refresh, and an owner may refresh.
func TestRefreshNonMatchingIsNotFound(t *testing.T) {
	t.Parallel()
	ts, _ := newProvenanceServer(t)
	client := ts.Client()
	code, body := doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/versions/partners/refresh", provScopedTok, "", "alpha", nil)
	if code != http.StatusNotFound {
		t.Fatalf("non-matching refresh: status=%d body=%s, want 404", code, body)
	}
	code, body = doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/versions/partners/refresh", provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK {
		t.Fatalf("owner refresh: status=%d body=%s", code, body)
	}
}

// TestAudienceRecordsOwnerOnly: non-owner callers get no audience names, hashes or records from the
// listing, publish and verification routes. The built-in roadmap:sync default refuses every non-owner
// before the owner check runs, so the route assertions accept the shared 403 or 404. The owner check
// itself is pinned by TestRequireOwnerPrincipalForbids, which calls the gate that all three routes use.
func TestAudienceRecordsOwnerOnly(t *testing.T) {
	t.Parallel()
	// Grant the two non-owner principals discovery, roadmap reads and roadmap:sync through policy,
	// so authorizeSync passes and only the owner guard can refuse the audience routes.
	partnerID := policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID
	scopedID := policy.PrincipalFromToken(config.ResolvedToken{Name: "scoped", Projects: []string{"alpha", "beta"}}, "alpha").ID
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "roadmap:sync", "ticket:read"},
		Principals:   []string{partnerID, scopedID},
		Projects:     []string{"beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, provSharing)
	// The adopt API ignores visibility and boundary, so set beta public in its work boundary here;
	// otherwise the built-in fail-closed private rule denies discovery before the owner guard.
	if _, err := h.Store().UpdateProject("beta", func(p *model.Project) error {
		p.Visibility = model.VisibilityPublic
		p.Boundary = "work"
		return nil
	}); err != nil {
		t.Fatalf("set beta public: %v", err)
	}
	client := ts.Client()
	base := ts.URL + "/v1/projects/beta/roadmap"

	snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{
		RepoKey: "beta-feature", Title: "Beta feature", Section: "Now",
		Visibility: "public", SyncedAt: time.Now().UTC().Truncate(time.Second),
	}}}
	code, body := doReq(t, client, "POST", base+"/sync", provAdminTok, "human:admin", "", snap)
	if code != http.StatusOK {
		t.Fatalf("owner sync: status=%d body=%s, want 200", code, body)
	}
	code, body = doReq(t, client, "POST", base+"/versions/partners", provAdminTok, "human:admin", "", map[string]any{"entries": []any{}})
	if code != http.StatusOK {
		t.Fatalf("owner publish: status=%d body=%s", code, body)
	}
	code, body = doReq(t, client, "GET", base+"/versions", provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"partners"`) {
		t.Fatalf("owner listing: status=%d body=%s", code, body)
	}

	// The owner predicate itself must refuse the bridge and the alpha-scoped caller for beta.
	bridge := policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "")
	if policy.IsOwnerPrincipal(bridge, "beta") {
		t.Fatalf("bridge principal scoped to beta must not be an owner without a maintainer binding")
	}
	scoped := policy.PrincipalFromToken(config.ResolvedToken{Name: "scoped", Projects: []string{"alpha", "beta"}}, "alpha")
	if policy.IsOwnerPrincipal(scoped, "beta") {
		t.Fatalf("alpha-scoped principal must not own beta")
	}

	// The built-in sync-owner-only default denies roadmap:sync to a non-owner even with an allow
	// grant, so the partner's sync must be refused and must not change the stored snapshot.
	code, body = doReq(t, client, "POST", base+"/sync", provPartnerTok, "", "", snap)
	if code != http.StatusForbidden {
		t.Fatalf("granted partner sync: status=%d body=%s, want 403", code, body)
	}

	checks := []struct {
		method, path string
		payload      any
	}{
		{"GET", "/versions", nil},
		{"POST", "/versions/partners", map[string]any{"entries": []any{}}},
		{"POST", "/verification", map[string]any{"audience": "partners", "status": "failed", "reason": "x"}},
	}
	for _, c := range checks {
		code, body = doReq(t, client, c.method, base+c.path, provPartnerTok, "", "", c.payload)
		if code != http.StatusForbidden {
			t.Fatalf("%s %s as granted non-owner bridge: status=%d body=%s, want 403", c.method, c.path, code, body)
		}
		if strings.Contains(string(body), "partners") || strings.Contains(string(body), "hash") {
			t.Fatalf("%s %s leaked audience records: %s", c.method, c.path, body)
		}
		// Scope is checked separately: a scoped non-owner must still be refused with no records.
		code, body = doReq(t, client, c.method, base+c.path, provScopedTok, "", "alpha", c.payload)
		if code != http.StatusForbidden && code != http.StatusNotFound {
			t.Fatalf("%s %s as scoped non-owner: status=%d body=%s, want 403 or 404", c.method, c.path, code, body)
		}
		if strings.Contains(string(body), "partners") || strings.Contains(string(body), "hash") {
			t.Fatalf("%s %s leaked audience records: %s", c.method, c.path, body)
		}
	}
}

// TestRequireOwnerPrincipalForbids: the owner gate that the listing, publish and verification routes
// call answers 403 with no records for a non-owner, and lets an owner through.
func TestRequireOwnerPrincipalForbids(t *testing.T) {
	t.Parallel()
	_, h := newProvenanceServerWith(t, model.PolicyConfig{}, provSharing)
	srv, err := New(h, Options{DisableWebUI: true, TrustActorHeader: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	for _, c := range []struct {
		name string
		req  func() *http.Request
		want bool
	}{
		{"bridge partner", func() *http.Request {
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set("Authorization", "Bearer "+provPartnerTok)
			return r
		}, false},
		{"scoped alpha for beta", func() *http.Request {
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set("Authorization", "Bearer "+provScopedTok)
			r.Header.Set("X-Scope-Project", "alpha")
			return r
		}, false},
		{"admin", func() *http.Request {
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set("Authorization", "Bearer "+provAdminTok)
			r.Header.Set("X-Actor", "human:admin")
			return r
		}, true},
	} {
		w := httptest.NewRecorder()
		got := srv.requireOwnerPrincipal(w, c.req(), "beta")
		if got != c.want {
			t.Errorf("%s: requireOwnerPrincipal=%v, want %v", c.name, got, c.want)
		}
		if !got && (w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "partners")) {
			t.Errorf("%s: status=%d body=%s, want 403 with no records", c.name, w.Code, w.Body.String())
		}
	}
}

// TestAudienceVersionStaleAndUnknownAudience: verifying a superseded hash is 409 stale_version,
// an audience without sharing is a 404, and a sync with a mismatched source_repo is 409.
func TestAudienceVersionStaleAndUnknownAudience(t *testing.T) {
	t.Parallel()
	ts, h := newProvenanceServer(t)
	client := ts.Client()
	base := ts.URL + "/v1/projects/beta/roadmap"

	publish := func(title string) string {
		t.Helper()
		code, body := doReq(t, client, "POST", base+"/versions/partners", provAdminTok, "human:admin", "", map[string]any{
			"entries": []any{map[string]any{"repo_key": "k", "title": title}},
		})
		if code != http.StatusOK {
			t.Fatalf("publish %s: status=%d body=%s", title, code, body)
		}
		return decodeJSONMap(t, body)["content_hash"].(string)
	}
	hashA := publish("A")
	if _, err := h.ApproveAudienceVersion("beta", "partners", hashA, "human:admin"); err != nil {
		t.Fatal(err)
	}
	hashB := publish("B")
	if _, err := h.ApproveAudienceVersion("beta", "partners", hashB, "human:admin"); err != nil {
		t.Fatal(err)
	}

	code, body := doReq(t, client, "POST", base+"/verification", provAdminTok, "human:admin", "", map[string]any{
		"audience": "partners", "content_hash": hashA, "status": "verified",
	})
	if code != http.StatusConflict || !strings.Contains(string(body), "stale_version") {
		t.Fatalf("verify superseded hash: status=%d body=%s, want 409 stale_version", code, body)
	}
	code, body = doReq(t, client, "POST", base+"/verification", provAdminTok, "human:admin", "", map[string]any{
		"audience": "partners", "content_hash": hashB, "status": "verified",
	})
	if code != http.StatusOK {
		t.Fatalf("verify approved hash: status=%d body=%s", code, body)
	}

	code, body = doReq(t, client, "POST", ts.URL+"/v1/projects/alpha/roadmap/versions/partners", provAdminTok, "human:admin", "", map[string]any{"entries": []any{}})
	if code != http.StatusNotFound {
		t.Fatalf("publish to project without sharing: status=%d body=%s, want 404", code, body)
	}

	code, body = doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/sync", provAdminTok, "human:admin", "", map[string]any{
		"entries": []any{}, "source_repo": "   ",
	})
	if code != http.StatusConflict || !strings.Contains(string(body), "roadmap_source_mismatch") {
		t.Fatalf("whitespace source_repo sync: status=%d body=%s, want 409", code, body)
	}
}

// TestRefreshMatchingCallerWithoutDiscovery: a non-owner whose first matching audience is the named
// audience may refresh it even when project:discover is forbidden to it; other audiences stay 404.
func TestRefreshMatchingCallerWithoutDiscovery(t *testing.T) {
	t.Parallel()
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n  - name: fast\n    principals: [hub:fast]\n    maintainer_updates: true\n"
	pol := model.PolicyConfig{Rules: []model.PolicyRule{{Effect: "forbid", Actions: []string{"project:discover"}, Principals: []string{"bridge:partner"}}}}
	ts, _ := newProvenanceServerWith(t, pol, partnerSharing)
	client := ts.Client()
	code, body := doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/versions/partners/refresh", provPartnerTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("matching refresh without discovery: status=%d body=%s, want 200", code, body)
	}
	code, body = doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/versions/fast/refresh", provPartnerTok, "", "", nil)
	if code != http.StatusNotFound {
		t.Fatalf("non-first audience refresh: status=%d body=%s, want 404", code, body)
	}
}

// TestIdenticalPendingPublishKeepsApprovalURL: an identical pending publish still returns the
// approval_url, so a retry after a lost response can recover the approval link.
func TestIdenticalPendingPublishKeepsApprovalURL(t *testing.T) {
	t.Parallel()
	ts, _ := newProvenanceServer(t)
	client := ts.Client()
	payload := map[string]any{"entries": []any{map[string]any{"repo_key": "k", "title": "same"}}}
	url := ts.URL + "/v1/projects/beta/roadmap/versions/partners"
	for i := 0; i < 2; i++ {
		code, body := doReq(t, client, "POST", url, provAdminTok, "human:admin", "", payload)
		if code != http.StatusOK {
			t.Fatalf("publish %d: status=%d body=%s", i, code, body)
		}
		m := decodeJSONMap(t, body)
		if m["pending"] != true || m["approval_url"] != "/projects/beta/roadmap#audience-partners" {
			t.Fatalf("publish %d: pending=%v approval_url=%v, want pending with approval URL", i, m["pending"], m["approval_url"])
		}
	}
}

// TestAudienceViewListsPublicOnly: an audience member with no approved version gets the audience
// view (state unavailable, no publication, approval or verification) and only public entries, while
// the owner keeps the source response with no view object.
func TestAudienceViewListsPublicOnly(t *testing.T) {
	t.Parallel()
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	partnerID := policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read"},
		Principals:   []string{partnerID},
		Projects:     []string{"beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, partnerSharing)
	if _, err := h.Store().UpdateProject("beta", func(p *model.Project) error {
		p.Visibility = model.VisibilityPublic
		p.Boundary = "work"
		return nil
	}); err != nil {
		t.Fatalf("set beta public: %v", err)
	}
	client := ts.Client()

	code, body := doReq(t, client, "GET", ts.URL+"/v1/projects/beta/roadmap", provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK {
		t.Fatalf("owner roadmap: status=%d body=%s", code, body)
	}
	if _, ok := decodeJSONMap(t, body)["view"]; ok {
		t.Fatalf("owner response carries a view object: %s", body)
	}

	code, body = doReq(t, client, "GET", ts.URL+"/v1/projects/beta/roadmap", provPartnerTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("partner roadmap: status=%d body=%s", code, body)
	}
	m := decodeJSONMap(t, body)
	view, ok := m["view"].(map[string]any)
	if !ok {
		t.Fatalf("partner response has no view object: %s", body)
	}
	if view["kind"] != "audience" || view["state"] != "unavailable" || view["audience"] != "partners" {
		t.Fatalf("partner view = %v, want audience/unavailable/partners", view)
	}
	for _, k := range []string{"publication", "approval", "verification"} {
		if _, has := view[k]; has {
			t.Fatalf("unavailable view carries %q: %v", k, view)
		}
	}
	entries, _ := m["entries"].([]any)
	for _, raw := range entries {
		e, _ := json.Marshal(raw)
		var entry map[string]any
		_ = json.Unmarshal(e, &entry)
		if vis, _ := entry["visibility"].(string); vis != "" && vis != "public" {
			t.Fatalf("audience member sees non-public entry: %s", e)
		}
	}
}

// TestAudienceApprovedViewPrivateOnlySyncStable: with an approved and verified version served, the
// audience view exposes exactly the allowlisted view fields, and a private-only source sync leaves the
// response byte-identical (content_hash and synced_at included).
func TestAudienceApprovedViewPrivateOnlySyncStable(t *testing.T) {
	t.Parallel()
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	partnerID := policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read"},
		Principals:   []string{partnerID},
		Projects:     []string{"beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, partnerSharing)
	if _, err := h.Store().UpdateProject("beta", func(p *model.Project) error {
		p.Visibility = model.VisibilityPublic
		return nil
	}); err != nil {
		t.Fatalf("set beta public: %v", err)
	}
	client := ts.Client()
	base := ts.URL + "/v1/projects/beta/roadmap"
	now := time.Now().UTC().Truncate(time.Second)
	if code, body := doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/sync", provAdminTok, "human:admin", "", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-public", Title: "Public", Section: "Now", Visibility: "public", SyncedAt: now},
	}}); code != http.StatusOK {
		t.Fatalf("public sync: status=%d body=%s", code, body)
	}
	code, body := doReq(t, client, "POST", base+"/versions/partners", provAdminTok, "human:admin", "", map[string]any{
		"entries": []any{map[string]any{"repo_key": "k", "title": "Approved"}},
	})
	if code != http.StatusOK {
		t.Fatalf("publish: status=%d body=%s", code, body)
	}
	hash := decodeJSONMap(t, body)["content_hash"].(string)
	if _, err := h.ApproveAudienceVersion("beta", "partners", hash, "human:admin"); err != nil {
		t.Fatal(err)
	}
	if code, body := doReq(t, client, "POST", base+"/verification", provAdminTok, "human:admin", "", map[string]any{
		"audience": "partners", "content_hash": hash, "status": "verified",
	}); code != http.StatusOK {
		t.Fatalf("verify: status=%d body=%s", code, body)
	}

	_, before := doReq(t, client, "GET", base, provPartnerTok, "", "", nil)
	view, ok := decodeJSONMap(t, before)["view"].(map[string]any)
	if !ok || view["state"] != "served" {
		t.Fatalf("partner view not served: %s", before)
	}
	allowed := map[string]bool{"kind": true, "audience": true, "state": true, "publication": true, "approval": true, "verification": true}
	for k := range view {
		if !allowed[k] {
			t.Fatalf("view carries non-allowlisted field %q: %s", k, before)
		}
	}
	for _, k := range []string{"publication", "approval", "verification"} {
		if _, has := view[k]; !has {
			t.Fatalf("served view missing %q: %s", k, before)
		}
	}

	m := decodeJSONMap(t, before)
	pub, _ := view["publication"].(map[string]any)
	publishedAt, _ := pub["published_at"].(string)
	if publishedAt == "" || publishedAt == "0001-01-01T00:00:00Z" {
		t.Fatalf("served view has no publication.published_at: %s", before)
	}
	if m["synced_at"] != publishedAt {
		t.Fatalf("top-level synced_at=%v, want publication.published_at %s", m["synced_at"], publishedAt)
	}
	sawApproved, sawPublic := false, false
	for _, raw := range m["entries"].([]any) {
		e := raw.(map[string]any)
		switch e["title"] {
		case "Approved":
			sawApproved = true
			if e["synced_at"] != publishedAt {
				t.Fatalf("approved entry synced_at=%v, want %s", e["synced_at"], publishedAt)
			}
		case "Public":
			sawPublic = true
			if e["synced_at"] != "0001-01-01T00:00:00Z" {
				t.Fatalf("public source entry synced_at=%v, want zero", e["synced_at"])
			}
		}
	}
	if !sawApproved || !sawPublic {
		t.Fatalf("served entries missing approved or public source entry: %s", before)
	}
	if code, body := doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/sync", provAdminTok, "human:admin", "", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-public", Title: "Public", Section: "Now", Visibility: "public", SyncedAt: now.Add(time.Hour)},
		{RepoKey: "beta-secret", Title: "Secret", Section: "Now", Visibility: "private", SyncedAt: now.Add(time.Hour)},
	}}); code != http.StatusOK {
		t.Fatalf("private sync: status=%d body=%s", code, body)
	}
	_, after := doReq(t, client, "GET", base, provPartnerTok, "", "", nil)
	if string(before) != string(after) {
		t.Fatalf("private-only sync changed the served audience response:\nbefore=%s\nafter=%s", before, after)
	}
}

// TestAudienceDependencyPatchHonorsProjectHint: a key that exists in two projects, one of them hiding
// it from the audience member, is refused as a dependency of a public unmaterialized target, and the
// refused PATCH materializes neither the target nor the dependency.
func TestAudienceDependencyPatchHonorsProjectHint(t *testing.T) {
	t.Parallel()
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	partnerID := policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read", "ticket:update"},
		Principals:   []string{partnerID},
		Projects:     []string{"alpha", "beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, partnerSharing)
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := h.SyncRoadmap("alpha", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-hidden", Title: "Other", Section: "Now", Visibility: "public", SyncedAt: now},
	}}); err != nil {
		t.Fatalf("alpha sync: %v", err)
	}
	if code, body := doReq(t, ts.Client(), "POST", ts.URL+"/v1/projects/beta/roadmap/sync", provAdminTok, "human:admin", "", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-public", Title: "Public", Section: "Now", Visibility: "public", SyncedAt: now},
		{RepoKey: "beta-hidden", Title: "Hidden", Section: "Now", Visibility: "peers", SyncedAt: now},
	}}); code != http.StatusOK {
		t.Fatalf("beta sync: status=%d body=%s", code, body)
	}
	code, body := doReq(t, ts.Client(), "PATCH", ts.URL+"/v1/tickets/beta-public", provPartnerTok, "partner", "", map[string]any{
		"add_depends_on": []string{"beta-hidden"},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("PATCH depending on withheld key: status=%d body=%s, want 400", code, body)
	}
	if _, _, err := h.GetTicket("beta-public", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("refused PATCH materialized the target: err=%v", err)
	}
	if _, _, err := h.GetTicket("beta-hidden", ""); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("refused PATCH materialized the withheld dependency: err=%v", err)
	}
}

// TestAudienceWithheldWriteLooksMissing: a partner that matches the audience cannot watch or
// depend on a hidden roadmap key, and the refusal is byte-identical to a key that does not exist.
func TestAudienceWithheldWriteLooksMissing(t *testing.T) {
	t.Parallel()
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read", "ticket:comment", "ticket:update", "ticket:file"},
		Principals:   []string{policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID},
		Projects:     []string{"beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	ts, _ := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, partnerSharing)
	client := ts.Client()
	snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-hidden", Title: "Hidden", Section: "Now", Visibility: "peers", SyncedAt: time.Now().UTC().Truncate(time.Second)},
		{RepoKey: "beta-public", Title: "Public", Section: "Now", Visibility: "public", SyncedAt: time.Now().UTC().Truncate(time.Second)},
	}}
	if code, body := doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/sync", provAdminTok, "human:admin", "", snap); code != http.StatusOK {
		t.Fatalf("sync: status=%d body=%s", code, body)
	}
	watch := func(key string) (int, []byte) {
		return doReq(t, client, "POST", ts.URL+"/v1/tickets/"+key+"/watchers", provPartnerTok, "partner", "", map[string]any{"watchers": []string{"partner"}})
	}
	hCode, hBody := watch("beta-hidden")
	mCode, mBody := watch("beta-missing")
	if hCode != mCode || string(hBody) != string(mBody) {
		t.Fatalf("withheld watch differs from missing: hidden=%d %s missing=%d %s", hCode, hBody, mCode, mBody)
	}
	if hCode != http.StatusNotFound {
		t.Fatalf("withheld watch status=%d body=%s, want 404", hCode, hBody)
	}
	dCode, dBody := doReq(t, client, "POST", ts.URL+"/v1/tickets", provPartnerTok, "partner", "", map[string]any{
		"project": "beta", "kind": "task", "title": "dep", "depends_on": []string{"beta-hidden"},
	})
	if dCode == http.StatusCreated || dCode == http.StatusOK {
		t.Fatalf("create depending on withheld key succeeded: %s", dBody)
	}
}

// TestAudienceSearchMixedProjectsFollowsD9: an audience principal searching across projects gets
// every rank 0, hits in updated_at then id order (descending), and the limit applied after
// ordering, so a limited page is a prefix of the unlimited page.
func TestAudienceSearchMixedProjectsFollowsD9(t *testing.T) {
	t.Parallel()
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	partnerID := policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read"},
		Principals:   []string{partnerID},
		Projects:     []string{"alpha", "beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, partnerSharing)
	for _, p := range []string{"alpha", "beta"} {
		if _, err := h.Store().UpdateProject(p, func(pr *model.Project) error {
			pr.Visibility = model.VisibilityPublic
			return nil
		}); err != nil {
			t.Fatalf("set %s public: %v", p, err)
		}
		for i := 0; i < 3; i++ {
			if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: p, Title: "zebra " + p, Kind: "task", Actor: "human:admin"}); err != nil {
				t.Fatalf("create ticket in %s: %v", p, err)
			}
		}
	}
	client := ts.Client()
	ids := func(path string) ([]string, []map[string]any) {
		t.Helper()
		code, body := doReq(t, client, "GET", ts.URL+path, provPartnerTok, "", "", nil)
		if code != http.StatusOK {
			t.Fatalf("GET %s: status=%d body=%s", path, code, body)
		}
		raw, _ := decodeJSONMap(t, body)["results"].([]any)
		var out []string
		var maps []map[string]any
		for _, r := range raw {
			m, _ := r.(map[string]any)
			maps = append(maps, m)
			out = append(out, m["id"].(string))
		}
		return out, maps
	}
	all, maps := ids("/v1/search?q=zebra")
	if len(all) < 4 {
		t.Fatalf("unlimited search returned %d hits, want >= 4 across projects", len(all))
	}
	for _, m := range maps {
		if rank, _ := m["rank"].(float64); rank != 0 {
			t.Fatalf("audience search rank = %v, want 0: %v", rank, m)
		}
	}
	limited, _ := ids("/v1/search?q=zebra&limit=2")
	if len(limited) != 2 || limited[0] != all[0] || limited[1] != all[1] {
		t.Fatalf("limit=2 page = %v, want prefix of %v", limited, all)
	}
}

// TestAudiencePrivateOnlySyncKeepsViewStable: a sync that adds only non-public entries leaves an
// audience member's roadmap response byte-identical, including content_hash and synced_at.
func TestAudiencePrivateOnlySyncKeepsViewStable(t *testing.T) {
	t.Parallel()
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read"},
		Principals:   []string{policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID},
		Projects:     []string{"beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, partnerSharing)
	if _, err := h.Store().UpdateProject("beta", func(p *model.Project) error {
		p.Visibility = model.VisibilityPublic
		return nil
	}); err != nil {
		t.Fatalf("set beta public: %v", err)
	}
	client := ts.Client()
	now := time.Now().UTC().Truncate(time.Second)
	publicOnly := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-public", Title: "Public", Section: "Now", Visibility: "public", SyncedAt: now},
	}}
	if code, body := doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/sync", provAdminTok, "human:admin", "", publicOnly); code != http.StatusOK {
		t.Fatalf("public sync: status=%d body=%s", code, body)
	}
	_, before := doReq(t, client, "GET", ts.URL+"/v1/projects/beta/roadmap", provPartnerTok, "", "", nil)

	withPrivate := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-public", Title: "Public", Section: "Now", Visibility: "public", SyncedAt: now.Add(time.Hour)},
		{RepoKey: "beta-secret", Title: "Secret", Section: "Now", Visibility: "private", SyncedAt: now.Add(time.Hour)},
		{RepoKey: "beta-peers", Title: "Peers", Section: "Next", Visibility: "peers", SyncedAt: now.Add(time.Hour)},
	}}
	if code, body := doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/sync", provAdminTok, "human:admin", "", withPrivate); code != http.StatusOK {
		t.Fatalf("private sync: status=%d body=%s", code, body)
	}
	_, after := doReq(t, client, "GET", ts.URL+"/v1/projects/beta/roadmap", provPartnerTok, "", "", nil)
	if string(before) != string(after) {
		t.Fatalf("private-only sync changed the audience response:\nbefore=%s\nafter=%s", before, after)
	}
}

// TestAudienceEventReadableWithholding: roadmap-bearing events reach an audience member only when the
// ticket loads, is allowed, and every carried key is public; a gate with loadErr receives nothing.
func TestAudienceEventReadableWithholding(t *testing.T) {
	t.Parallel()
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read"},
		Principals:   []string{policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID},
		Projects:     []string{"beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, partnerSharing)
	if _, err := h.Store().UpdateProject("beta", func(p *model.Project) error {
		p.Visibility = model.VisibilityPublic
		return nil
	}); err != nil {
		t.Fatalf("set beta public: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-public", Title: "Public", Section: "Now", Visibility: "public", SyncedAt: now},
		{RepoKey: "beta-hidden", Title: "Hidden", Section: "Now", Visibility: "peers", SyncedAt: now},
	}}
	if code, body := doReq(t, ts.Client(), "POST", ts.URL+"/v1/projects/beta/roadmap/sync", provAdminTok, "human:admin", "", snap); code != http.StatusOK {
		t.Fatalf("sync: status=%d body=%s", code, body)
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "Public task", Kind: "task", Actor: "human:admin"})
	if err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	srv, err := New(h, Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	g := srv.buildReadGate(policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, ""), nil)

	base := func(payload map[string]any, sourceRef string) model.Event {
		return model.Event{Project: "beta", TicketID: tk.ID, Type: "roadmap.key_vanished", SourceRef: sourceRef, Payload: payload}
	}
	cases := []struct {
		name string
		ev   model.Event
		want bool
	}{
		{"public source ref", base(nil, "beta-public"), true},
		{"withheld source ref", base(nil, "beta-hidden"), false},
		{"withheld payload key", base(map[string]any{"old_key": "beta-hidden"}, ""), false},
		{"explicitly empty payload key", base(map[string]any{"new_key": ""}, ""), false},
		{"non-string payload key", base(map[string]any{"old_key": 7}, ""), false},
		{"ticket no longer loads", model.Event{Project: "beta", TicketID: "beta-99999", Type: "roadmap.key_vanished", SourceRef: "beta-public"}, false},
	}
	for _, c := range cases {
		if got := srv.eventReadable(g, c.ev); got != c.want {
			t.Fatalf("%s: eventReadable=%v, want %v", c.name, got, c.want)
		}
	}

	failed := srv.buildReadGate(policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, ""), nil)
	failed.loadErr = true
	if srv.eventReadable(failed, model.Event{Type: "ticket.created"}) {
		t.Fatalf("loadErr gate received a projectless event")
	}
	if srv.eventReadable(failed, model.Event{Project: "beta", TicketID: tk.ID, Type: "ticket.updated"}) {
		t.Fatalf("loadErr gate received a ticket event")
	}

	if !g.anyProjectHasAudienceSharing() || !g.anyAudienceView() {
		t.Fatalf("audience partner gate reports no audience sharing")
	}
}

// TestAnyProjectHasAudienceSharingFalseWithoutAudience: a project with no roadmap audiences gives no
// audience principal, so the helper stays false for it.
func TestAnyProjectHasAudienceSharingFalseWithoutAudience(t *testing.T) {
	t.Parallel()
	grant := model.PolicyRule{Effect: "allow", Actions: []string{"project:discover"}, Principals: []string{"*"}}
	_, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, "repositories: [acme/beta]\nroadmap_source: acme/beta\n")
	srv, err := New(h, Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	g := srv.buildReadGate(policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, ""), nil)
	if g.anyProjectHasAudienceSharing() {
		t.Fatalf("project without audiences reported audience sharing")
	}
}

// TestAdminSearchKeepsBM25Order: a caller with no audience view gets BM25 ranks and the hub's own order.
func TestAdminSearchKeepsBM25Order(t *testing.T) {
	t.Parallel()
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{}, partnerSharing)
	for i := 0; i < 3; i++ {
		if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "zebra " + strings.Repeat("zebra ", i), Kind: "task", Actor: "human:admin"}); err != nil {
			t.Fatalf("create ticket: %v", err)
		}
	}
	code, body := doReq(t, ts.Client(), "GET", ts.URL+"/v1/search?q=zebra", provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK {
		t.Fatalf("admin search: status=%d body=%s", code, body)
	}
	raw, _ := decodeJSONMap(t, body)["results"].([]any)
	if len(raw) == 0 {
		t.Fatalf("admin search returned no hits: %s", body)
	}
	var sawRank bool
	for _, r := range raw {
		if m, _ := r.(map[string]any); m != nil {
			if rank, _ := m["rank"].(float64); rank != 0 {
				sawRank = true
			}
		}
	}
	if !sawRank {
		t.Fatalf("non-audience search carries no BM25 rank: %s", body)
	}
}

// TestAudienceWithheldBindingClearsRebind: a public entry bound to a ticket the partner cannot read
// shows no binding and no needs_rebind flag, and its content_hash matches an entry with no binding.
func TestAudienceWithheldBindingClearsRebind(t *testing.T) {
	t.Parallel()
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read"},
		Principals:   []string{policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID},
		Projects:     []string{"beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, partnerSharing)
	if _, err := h.Store().UpdateProject("beta", func(p *model.Project) error {
		p.Visibility = model.VisibilityPublic
		return nil
	}); err != nil {
		t.Fatalf("set beta public: %v", err)
	}
	client := ts.Client()
	now := time.Now().UTC().Truncate(time.Second)
	bound := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-public", Title: "Public", Section: "Now", Visibility: "public", SyncedAt: now,
			MaterializedTicket: "beta-hidden-7", NeedsRebind: true},
	}}
	if code, body := doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/sync", provAdminTok, "human:admin", "", bound); code != http.StatusOK {
		t.Fatalf("bound sync: status=%d body=%s", code, body)
	}
	if err := h.Index().SetRoadmapNeedsRebind("beta", "beta-public", true); err != nil {
		t.Fatalf("flag rebind: %v", err)
	}
	_, withBinding := doReq(t, client, "GET", ts.URL+"/v1/projects/beta/roadmap", provPartnerTok, "", "", nil)
	if strings.Contains(string(withBinding), "beta-hidden-7") || strings.Contains(string(withBinding), `"needs_rebind":true`) {
		t.Fatalf("partner response discloses withheld binding: %s", withBinding)
	}

	plain := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-public", Title: "Public", Section: "Now", Visibility: "public", SyncedAt: now.Add(time.Hour)},
	}}
	if code, body := doReq(t, client, "POST", ts.URL+"/v1/projects/beta/roadmap/sync", provAdminTok, "human:admin", "", plain); code != http.StatusOK {
		t.Fatalf("plain sync: status=%d body=%s", code, body)
	}
	if err := h.Index().SetRoadmapNeedsRebind("beta", "beta-public", false); err != nil {
		t.Fatalf("clear rebind: %v", err)
	}
	_, without := doReq(t, client, "GET", ts.URL+"/v1/projects/beta/roadmap", provPartnerTok, "", "", nil)
	hb := decodeJSONMap(t, withBinding)["content_hash"]
	hp := decodeJSONMap(t, without)["content_hash"]
	if hb != hp {
		t.Fatalf("withheld binding changes content_hash: with=%v without=%v", hb, hp)
	}
}

// postKeyed sends a JSON POST carrying an Idempotency-Key header.
func postKeyed(t *testing.T, client *http.Client, url, token, actor, key string, payload any) (int, []byte) {
	t.Helper()
	b, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Actor", actor)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, buf.Bytes()
}

// TestAudienceCreateReplayWithheld: an audience principal that replays an Idempotency-Key whose
// stored ticket lives in a project it cannot read gets the same 404 as a missing ticket, and the
// withheld ticket's title is never serialized.
func TestAudienceCreateReplayWithheld(t *testing.T) {
	t.Parallel()
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read", "ticket:file"},
		Principals:   []string{policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID},
		Projects:     []string{"beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	ts, _ := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, partnerSharing)
	client := ts.Client()
	const key = "tg5e-replay-withheld"
	if code, body := postKeyed(t, client, ts.URL+"/v1/tickets", provAdminTok, "human:admin", key,
		map[string]any{"project": "alpha", "kind": "task", "title": "secret alpha ticket"}); code != http.StatusCreated {
		t.Fatalf("admin create: status=%d body=%s", code, body)
	}
	code, body := postKeyed(t, client, ts.URL+"/v1/tickets", provPartnerTok, "partner", key,
		map[string]any{"project": "beta", "kind": "task", "title": "partner ticket"})
	if code != http.StatusNotFound {
		t.Fatalf("audience replay status=%d body=%s, want 404", code, body)
	}
	if strings.Contains(string(body), "secret alpha ticket") {
		t.Fatalf("audience replay leaked withheld ticket: %s", body)
	}
}

// TestAudienceWithheldWriteDuplicateKeyScoped: a bare roadmap key shared by two projects is ambiguous
// without a project scope. A PATCH by an audience member on that key must look like a missing target
// and must not materialize the withheld entry in either project.
func TestAudienceWithheldWriteDuplicateKeyScoped(t *testing.T) {
	t.Parallel()
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read", "ticket:update"},
		Principals:   []string{policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID},
		Projects:     []string{"beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, partnerSharing)
	client := ts.Client()
	now := time.Now().UTC().Truncate(time.Second)
	for _, p := range []struct {
		slug, vis string
	}{{"alpha", "public"}, {"beta", "peers"}} {
		snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
			{RepoKey: "shared", Title: "Shared", Section: "Now", Visibility: p.vis, SyncedAt: now},
		}}
		if code, body := doReq(t, client, "POST", ts.URL+"/v1/projects/"+p.slug+"/roadmap/sync", provAdminTok, "human:admin", "", snap); code != http.StatusOK {
			t.Fatalf("sync %s: status=%d body=%s", p.slug, code, body)
		}
	}
	code, body := doReq(t, client, "PATCH", ts.URL+"/v1/tickets/shared", provPartnerTok, "partner", "",
		map[string]any{"add_watchers": []string{"partner"}})
	mCode, mBody := doReq(t, client, "PATCH", ts.URL+"/v1/tickets/beta-missing", provPartnerTok, "partner", "",
		map[string]any{"add_watchers": []string{"partner"}})
	if code != mCode || string(body) != string(mBody) {
		t.Fatalf("duplicate-key PATCH differs from missing: shared=%d %s missing=%d %s", code, body, mCode, mBody)
	}
	if code != http.StatusNotFound {
		t.Fatalf("duplicate-key PATCH status=%d body=%s, want 404", code, body)
	}
	for _, p := range []string{"alpha", "beta"} {
		if _, _, err := h.GetTicket("shared", p); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("PATCH materialized withheld ticket in %s: err=%v", p, err)
		}
	}
}

// TestAudienceWithheldMoveLooksMissing: an audience caller with ticket:move permission cannot move
// a withheld roadmap ticket; the response matches a missing ticket and no move occurs.
func TestAudienceWithheldMoveLooksMissing(t *testing.T) {
	t.Parallel()
	partnerID := policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read", "ticket:move"},
		Principals:   []string{partnerID},
		Projects:     []string{"alpha", "beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	partnerSharing := "repositories: [acme/beta]\nroadmap_source: acme/beta\nroadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
	ts, h := newProvenanceServerWith(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, partnerSharing)
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "beta-hidden", Title: "Hidden", Section: "Now", Visibility: "peers", SyncedAt: now},
	}}); err != nil {
		t.Fatalf("beta sync: %v", err)
	}
	tk, _, err := h.MaterializeRoadmapEntry(hub.MaterializeRoadmapInput{Project: "beta", RepoKey: "beta-hidden", Actor: "human:admin"})
	if err != nil {
		t.Fatalf("materialize: %v", err)
	}
	client := ts.Client()
	wCode, wBody := doReq(t, client, "POST", ts.URL+"/v1/tickets/"+tk.ID+"/move", provPartnerTok, "partner", "", map[string]any{"project": "alpha"})
	mCode, mBody := doReq(t, client, "POST", ts.URL+"/v1/tickets/BETA-9999/move", provPartnerTok, "partner", "", map[string]any{"project": "alpha"})
	if wCode != http.StatusNotFound || wCode != mCode || string(wBody) != string(mBody) {
		t.Fatalf("withheld move differs from missing: withheld=%d %s missing=%d %s", wCode, wBody, mCode, mBody)
	}
	got, _, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatalf("GetTicket after refused move: %v", err)
	}
	if got.Project != "beta" {
		t.Fatalf("ticket moved despite withholding: project=%q, want beta", got.Project)
	}
}

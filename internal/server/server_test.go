package server

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
	"github.com/mschulkind-oss/flapboard/internal/store"
	ghsync "github.com/mschulkind-oss/flapboard/internal/sync/github"
	"github.com/mschulkind-oss/flapboard/internal/web"
)

func doReq(t *testing.T, client *http.Client, method, url, token, actor, scope string, payload any) (int, []byte) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %T: %v", payload, err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatalf("NewRequest %s %s: %v", method, url, err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	if scope != "" {
		req.Header.Set("X-Scope-Project", scope)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body %s %s: %v", method, url, err)
	}
	return resp.StatusCode, raw
}

func decodeJSONMap(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal json (%s): %v", raw, err)
	}
	return out
}

func newTestServer(t *testing.T, trustProxy bool) (*httptest.Server, string, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	token := "fb_test_secret_token"
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: token}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	srv, err := New(h, Options{
		TrustActorHeader:  trustProxy,
		HeartbeatInterval: 5 * time.Second,
		WebDist:           spaFixture,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, token, h
}

func TestAPIAuthScopeSSEAndWebUI(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServer(t, true)
	client := ts.Client()

	// Unauthenticated /v1/tickets fails with 401.
	resp, err := client.Get(ts.URL + "/v1/tickets")
	if err != nil {
		t.Fatalf("GET /v1/tickets: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}

	// Write without X-Actor fails with 400.
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tickets", strings.NewReader(`{"project":"tillr","title":"hi"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("POST without actor: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}

	// Adopt projects before creating tickets in them.
	for _, slug := range []string{"tillr", "swarf"} {
		status, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", token, "admin/agent", "", map[string]any{
			"slug": slug,
		})
		if status != http.StatusCreated {
			t.Fatalf("adopt %s status = %d: %s", slug, status, raw)
		}
	}

	// Create tickets in two projects.
	create := func(project, title string) map[string]any {
		body, _ := json.Marshal(map[string]any{
			"project": project,
			"kind":    "bug",
			"title":   title,
			"body":    "Body for " + title,
		})
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/v1/tickets", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Actor", "consumer/agent")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("POST /v1/tickets: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusCreated {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("create status = %d: %s", resp.StatusCode, b)
		}
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return out
	}

	tk1 := create("tillr", "SSE reconnect drops events")
	tk2 := create("swarf", "Sync hook timeout")

	// Trusted-proxy X-Scope-Project isolation: accessing swarf ticket with tillr scope returns 404.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/tickets/"+tk2["id"].(string), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Scope-Project", "tillr")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("scoped GET: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-project scoped GET status = %d, want 404", resp.StatusCode)
	}

	// Forgiving lookup on display_id works.
	req, _ = http.NewRequest(http.MethodGet, ts.URL+"/v1/tickets/"+tk1["display_id"].(string), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("GET by display_id: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET by display_id status = %d, want 200", resp.StatusCode)
	}

	// SSE stream replays events with since=0 and scoped to tillr.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?since=0", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Scope-Project", "tillr")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	sc := bufio.NewScanner(resp.Body)
	var sawEvent string
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") {
			sawEvent = strings.TrimPrefix(line, "data: ")
			break
		}
	}
	if !strings.Contains(sawEvent, `"ticket_id":"TILLR-1"`) {
		t.Fatalf("expected TILLR-1 SSE event, got %q", sawEvent)
	}

	// Embedded read-only Web UI renders the board and ticket view models.
	for _, path := range []string{"/v1/ui/board", "/v1/ui/tickets/" + tk1["display_id"].(string)} {
		resp, err := client.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || len(b) == 0 {
			t.Fatalf("GET %s status=%d len=%d", path, resp.StatusCode, len(b))
		}
		if path == "/v1/ui/board" {
			found := false
			tickets, _ := decodeJSONMap(t, b)["Tickets"].([]any)
			for _, tk := range tickets {
				// DisplayID is the canonical ID plus the title slug, so match the ID as a whole prefix.
				if tm, _ := tk.(map[string]any); strings.HasPrefix(fmt.Sprint(tm["DisplayID"]), "TILLR-1-") {
					found = true
				}
			}
			if !found {
				t.Fatalf("board view model Tickets[].DisplayID missing TILLR-1")
			}
		}
	}
}

func TestProjectsInboxAdoptAndMove(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServer(t, true)
	client := ts.Client()

	// Filing to an unadopted project returns 404 project_not_adopted.
	status, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", token, "consumer/agent", "", map[string]any{
		"project": "polyclav",
		"title":   "Should fail before adopt",
	})
	if status != http.StatusNotFound {
		t.Fatalf("create in unadopted project status = %d, want 404 (%s)", status, raw)
	}
	if got := decodeJSONMap(t, raw)["code"]; got != "project_not_adopted" {
		t.Fatalf("code = %v, want project_not_adopted", got)
	}

	// Filing with no project goes into built-in inbox holding queue (INBOX-1, INBOX-2).
	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", token, "consumer/agent", "", map[string]any{
		"kind":  "feature",
		"title": "Polyclav MIDI routing",
		"body":  "Add @polyclav MIDI router",
	})
	if status != http.StatusCreated {
		t.Fatalf("create inbox ticket 1 status = %d: %s", status, raw)
	}
	inbox1 := decodeJSONMap(t, raw)
	if inbox1["id"] != "INBOX-1" || inbox1["project"] != "inbox" {
		t.Fatalf("unexpected inbox ticket 1: %+v", inbox1)
	}
	aliases1, ok := inbox1["aliases"].([]any)
	if !ok || len(aliases1) != 0 {
		t.Fatalf("expected non-nil empty aliases on new ticket, got %#v", inbox1["aliases"])
	}

	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", token, "consumer/agent", "", map[string]any{
		"kind":  "bug",
		"title": "Unrelated swarf sync glitch",
		"body":  "Needs manual triage",
	})
	if status != http.StatusCreated {
		t.Fatalf("create inbox ticket 2 status = %d: %s", status, raw)
	}
	inbox2 := decodeJSONMap(t, raw)
	if inbox2["id"] != "INBOX-2" {
		t.Fatalf("unexpected inbox ticket 2: %+v", inbox2)
	}

	// Adopting without X-Actor returns 400.
	status, _ = doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", token, "", "", map[string]any{
		"slug": "polyclav",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("adopt without actor status = %d, want 400", status)
	}

	// Scoped adopt for a different slug returns 403 project_out_of_scope.
	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", token, "triage/agent", "tillr", map[string]any{
		"slug": "polyclav",
	})
	if status != http.StatusForbidden {
		t.Fatalf("cross-scope adopt status = %d, want 403 (%s)", status, raw)
	}
	if got := decodeJSONMap(t, raw)["code"]; got != "project_out_of_scope" {
		t.Fatalf("code = %v, want project_out_of_scope", got)
	}

	// Adopt polyclav with from_inbox="MIDI": moves INBOX-1 -> POLYCLAV-1 and returns 201.
	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", token, "triage/agent", "", map[string]any{
		"slug":         "polyclav",
		"display_name": "Polyclav",
		"description":  "Polyphonic MIDI workstation",
		"kinds":        []string{"bug", "feature"},
		"from_inbox":   "MIDI",
	})
	if status != http.StatusCreated {
		t.Fatalf("adopt polyclav status = %d: %s", status, raw)
	}
	adoptResp := decodeJSONMap(t, raw)
	projObj, ok := adoptResp["project"].(map[string]any)
	if !ok || projObj["slug"] != "polyclav" {
		t.Fatalf("unexpected adopted project payload: %+v", adoptResp)
	}
	movedSlice, ok := adoptResp["moved"].([]any)
	if !ok || len(movedSlice) != 1 {
		t.Fatalf("expected 1 moved ticket, got %+v", adoptResp["moved"])
	}
	movedTk := movedSlice[0].(map[string]any)
	if movedTk["id"] != "POLYCLAV-1" || movedTk["project"] != "polyclav" {
		t.Fatalf("unexpected moved ticket: %+v", movedTk)
	}
	movedAliases, ok := movedTk["aliases"].([]any)
	if !ok || len(movedAliases) != 1 || movedAliases[0] != "INBOX-1" {
		t.Fatalf("expected aliases=[INBOX-1], got %#v", movedTk["aliases"])
	}

	// Re-adopting polyclav returns 409 project_exists.
	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", token, "triage/agent", "", map[string]any{
		"slug": "polyclav",
	})
	if status != http.StatusConflict {
		t.Fatalf("duplicate adopt status = %d, want 409 (%s)", status, raw)
	}
	if got := decodeJSONMap(t, raw)["code"]; got != "project_exists" {
		t.Fatalf("code = %v, want project_exists", got)
	}

	// Adopt swarf as well (no from_inbox).
	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", token, "triage/agent", "", map[string]any{
		"slug": "swarf",
	})
	if status != http.StatusCreated {
		t.Fatalf("adopt swarf status = %d: %s", status, raw)
	}

	// GET /v1/projects lists inbox + adopted projects with counts.
	status, raw = doReq(t, client, http.MethodGet, ts.URL+"/v1/projects", token, "", "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/projects status = %d: %s", status, raw)
	}
	listResp := decodeJSONMap(t, raw)
	projectsSlice, ok := listResp["projects"].([]any)
	if !ok || len(projectsSlice) != 3 {
		t.Fatalf("expected 3 projects (inbox, polyclav, swarf), got %+v", listResp["projects"])
	}
	countsBySlug := map[string][2]int{}
	for _, item := range projectsSlice {
		m := item.(map[string]any)
		slug := m["slug"].(string)
		countsBySlug[slug] = [2]int{int(m["open_count"].(float64)), int(m["total_count"].(float64))}
	}
	if countsBySlug["inbox"] != [2]int{1, 1} {
		t.Fatalf("inbox counts = %v, want [1 1]", countsBySlug["inbox"])
	}
	if countsBySlug["polyclav"] != [2]int{1, 1} {
		t.Fatalf("polyclav counts = %v, want [1 1]", countsBySlug["polyclav"])
	}
	if countsBySlug["swarf"] != [2]int{0, 0} {
		t.Fatalf("swarf counts = %v, want [0 0]", countsBySlug["swarf"])
	}

	// Scoped GET /v1/projects filters strictly to scope.
	status, raw = doReq(t, client, http.MethodGet, ts.URL+"/v1/projects", token, "", "polyclav", nil)
	if status != http.StatusOK {
		t.Fatalf("scoped GET /v1/projects status = %d: %s", status, raw)
	}
	scopedProjs := decodeJSONMap(t, raw)["projects"].([]any)
	if len(scopedProjs) != 1 || scopedProjs[0].(map[string]any)["slug"] != "polyclav" {
		t.Fatalf("unexpected scoped projects: %+v", scopedProjs)
	}

	// Web board for polyclav uses per-project kinds from project.yaml (bug, feature only).
	status, boardRaw := doReq(t, client, http.MethodGet, ts.URL+"/v1/ui/board?project=polyclav", "", "", "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/ui/board?project=polyclav status = %d", status)
	}
	boardKinds, _ := decodeJSONMap(t, boardRaw)["Kinds"].([]any)
	if !slices.Contains(boardKinds, any("feature")) || slices.Contains(boardKinds, any("idea")) {
		t.Fatalf("expected polyclav custom kinds in board view model, got %v", boardKinds)
	}

	// Move to unadopted project returns 404 project_not_adopted.
	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/INBOX-2/move", token, "triage/agent", "", map[string]any{
		"project": "nope",
	})
	if status != http.StatusNotFound || decodeJSONMap(t, raw)["code"] != "project_not_adopted" {
		t.Fatalf("move to unadopted status=%d body=%s", status, raw)
	}

	// Move missing ticket returns 404 not_found.
	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/NOPE-99/move", token, "triage/agent", "", map[string]any{
		"project": "swarf",
	})
	if status != http.StatusNotFound || decodeJSONMap(t, raw)["code"] != "not_found" {
		t.Fatalf("move missing ticket status=%d body=%s", status, raw)
	}

	// Move INBOX-2 -> swarf (SWARF-1) and verify API + Web UI alias resolution.
	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/INBOX-2/move", token, "triage/agent", "", map[string]any{
		"project": "swarf",
	})
	if status != http.StatusOK {
		t.Fatalf("POST /v1/tickets/INBOX-2/move status = %d: %s", status, raw)
	}
	moveResp := decodeJSONMap(t, raw)
	if moveResp["from_id"] != "INBOX-2" {
		t.Fatalf("from_id = %v, want INBOX-2", moveResp["from_id"])
	}
	swarfTk := moveResp["ticket"].(map[string]any)
	if swarfTk["id"] != "SWARF-1" || swarfTk["project"] != "swarf" {
		t.Fatalf("moved ticket = %+v", swarfTk)
	}
	swarfAliases := swarfTk["aliases"].([]any)
	if len(swarfAliases) != 1 || swarfAliases[0] != "INBOX-2" {
		t.Fatalf("expected aliases=[INBOX-2], got %#v", swarfTk["aliases"])
	}

	// GET /v1/tickets/<old_id> resolves via alias.
	status, raw = doReq(t, client, http.MethodGet, ts.URL+"/v1/tickets/INBOX-2", token, "", "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/tickets/INBOX-2 status = %d: %s", status, raw)
	}
	detail := decodeJSONMap(t, raw)
	if detail["id"] != "SWARF-1" {
		t.Fatalf("GET /v1/tickets/INBOX-2 resolved id = %v, want SWARF-1", detail["id"])
	}

	// GET /tickets/<old_id> resolves via alias and renders Formerly: <old_id>.
	webView := decodeJSONMap(t, getUIRaw(t, client, ts.URL+"/v1/ui/tickets/INBOX-2", ""))
	if disp, _ := webView["DisplayID"].(string); !strings.HasPrefix(disp, "SWARF-1") {
		t.Fatalf("ticket view DisplayID = %v, want SWARF-1", webView["DisplayID"])
	}
	aliasesView, _ := webView["Ticket"].(map[string]any)
	if aliases, _ := aliasesView["aliases"].([]any); len(aliases) != 1 || aliases[0] != "INBOX-2" {
		t.Fatalf("ticket view Ticket.aliases = %v, want [INBOX-2]", aliasesView["aliases"])
	}
}

func TestServerBranchingThreadsAndProjectMetadata(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServer(t, false)
	client := ts.Client()

	// Adopt project with searchable metadata.
	status, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", token, "project:yolo-jail/agent", "", map[string]any{
		"slug":         "yolo-jail",
		"display_name": "Yolo Jail",
		"description":  "Podman sandbox runner",
		"repo":         "github.com/mschulkind-oss/yolo-jail",
		"keywords":     []string{"sandbox", "containers"},
		"metadata":     map[string]string{"owner": "platform"},
	})
	if status != http.StatusCreated {
		t.Fatalf("POST /v1/projects status=%d body=%s", status, raw)
	}

	// Enrich project metadata via PATCH /v1/projects/{slug}.
	status, raw = doReq(t, client, http.MethodPatch, ts.URL+"/v1/projects/yolo-jail", token, "project:yolo-jail/agent", "", map[string]any{
		"add_keywords": []string{"loopholes"},
		"set_metadata": map[string]string{"lang": "go"},
	})
	if status != http.StatusOK {
		t.Fatalf("PATCH /v1/projects/yolo-jail status=%d body=%s", status, raw)
	}

	// Search projects via GET /v1/projects?q=...
	status, raw = doReq(t, client, http.MethodGet, ts.URL+"/v1/projects?q=loopholes+platform", token, "", "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/projects?q=... status=%d body=%s", status, raw)
	}
	projs := decodeJSONMap(t, raw)["projects"].([]any)
	if len(projs) != 1 || projs[0].(map[string]any)["slug"] != "yolo-jail" {
		t.Fatalf("expected only yolo-jail, got %+v", projs)
	}

	// File a discussion ticket and create an arbitrary-depth thread.
	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", token, "project:flapboard/agent", "", map[string]any{
		"project": "yolo-jail",
		"kind":    "discussion",
		"title":   "Generic HTTP loophole contract",
		"body":    "Let's compare Option A and Option B.",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST /v1/tickets status=%d body=%s", status, raw)
	}
	tkID := decodeJSONMap(t, raw)["id"].(string)

	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tkID+"/comments", token, "a", "", map[string]any{
		"body": "Root comment on Option A",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST comment c1 status=%d body=%s", status, raw)
	}
	c1 := decodeJSONMap(t, raw)
	if c1["id"] != "c1" {
		t.Fatalf("c1 = %+v", c1)
	}

	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tkID+"/comments", token, "b", "", map[string]any{
		"body":      "Reply to c1",
		"parent_id": "c1",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST comment c2 status=%d body=%s", status, raw)
	}
	c2 := decodeJSONMap(t, raw)
	if c2["id"] != "c2" || c2["parent_id"] != "c1" {
		t.Fatalf("c2 = %+v", c2)
	}

	status, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tkID+"/comments", token, "a", "", map[string]any{
		"body":      "Deep reply to c2",
		"parent_id": "c2",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST comment c3 status=%d body=%s", status, raw)
	}

	// Resolve c2, then verify Web UI renders nested threads + RESOLVED badge.
	status, raw = doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+tkID+"/comments/c2", token, "b", "", map[string]any{
		"resolved": true,
	})
	if status != http.StatusOK {
		t.Fatalf("PATCH comment c2 resolve status=%d body=%s", status, raw)
	}
	if decodeJSONMap(t, raw)["resolved"] != true {
		t.Fatalf("expected resolved=true: %s", raw)
	}

	// Markup-only checks (comment-children, comment-resolved, the events script URL) are owned by the
	// frontend/src/pages/TicketPage.test.tsx ("renders deep threads with a capped visible depth");
	// the view model carries the comment text and its resolved state.
	viewRaw := getUIRaw(t, client, ts.URL+"/v1/ui/tickets/"+tkID, "")
	c2node := findCommentNode(t, decodeJSONMap(t, viewRaw)["CommentTree"], "c2")
	if c2node == nil {
		t.Fatalf("CommentTree has no c2 node: %s", viewRaw)
	}
	if c2node["resolved"] != true || c2node["resolved_by"] != "b" {
		t.Errorf("c2 resolved=%v resolved_by=%v, want true by b", c2node["resolved"], c2node["resolved_by"])
	}
	children, _ := c2node["Children"].([]any)
	if len(children) != 1 {
		t.Fatalf("c2 has %d children, want the nested c3 reply", len(children))
	}
	if c3, _ := children[0].(map[string]any); c3["Comment"].(map[string]any)["id"] != "c3" || c3["BodyHTML"] == nil {
		t.Errorf("nested reply = %v, want comment c3", c3)
	}
	if body, _ := json.Marshal(children); !strings.Contains(string(body), "Deep reply to c2") {
		t.Errorf("nested reply body missing from CommentTree: %s", body)
	}

	// Reopen c2.
	status, raw = doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+tkID+"/comments/c2", token, "a", "", map[string]any{
		"resolved": false,
	})
	if status != http.StatusOK {
		t.Fatalf("PATCH comment c2 reopen status=%d body=%s", status, raw)
	}
	if decodeJSONMap(t, raw)["resolved"] == true {
		t.Fatalf("expected resolved=false: %s", raw)
	}
}

func TestServerVerboseLogging(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	token := "fb_super_secret_do_not_log"
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: token}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	srv, err := New(h, Options{Logger: logger, Verbose: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// 200 OK request
	status, _ := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/projects?q=test", token, "", "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/projects status = %d", status)
	}
	// 404 request with actor
	status, _ = doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/tickets/NOPE-99", token, "debug/agent", "", nil)
	if status != http.StatusNotFound {
		t.Fatalf("GET missing ticket status = %d", status)
	}

	logged := logBuf.String()
	for _, want := range []string{"path=/v1/projects", `query="q=test"`, "status=200", "path=/v1/tickets/NOPE-99", "status=404", "actor=debug/agent", "error_body="} {
		if !strings.Contains(logged, want) {
			t.Errorf("log output missing %q:\n%s", want, logged)
		}
	}
	if strings.Contains(logged, token) {
		t.Fatalf("log output leaked bearer token:\n%s", logged)
	}
}

func TestServerReadOnlyMode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	token := "fb_ro_test_token"
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: token}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	srv, err := New(h, Options{ReadOnly: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	// GET succeeds
	status, _ := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/projects", token, "", "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/projects in read-only mode status = %d", status)
	}
	// POST is refused with 403 read_only
	status, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "a", "", map[string]any{
		"kind": "bug", "title": "Should fail",
	})
	if status != http.StatusForbidden || decodeJSONMap(t, raw)["code"] != "read_only" {
		t.Fatalf("POST /v1/tickets in read-only mode status=%d body=%s", status, raw)
	}
}

func TestWebCSSETagAndCacheControl(t *testing.T) {
	t.Parallel()
	newServerWithDevMode := func(devMode bool) *httptest.Server {
		t.Helper()
		dir := t.TempDir()
		cfg := &config.Config{
			StoreDir: filepath.Join(dir, "store"),
			DBPath:   filepath.Join(dir, "flapboard.db"),
			Tokens:   []config.TokenEntry{{Name: "test", Value: "fb_css_test"}},
		}
		st, err := store.NewMarkdownStore(cfg.StoreDir)
		if err != nil {
			t.Fatalf("NewMarkdownStore: %v", err)
		}
		idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
		if err != nil {
			t.Fatalf("index.Open: %v", err)
		}
		h, err := hub.New(cfg, st, idx)
		if err != nil {
			t.Fatalf("hub.New: %v", err)
		}
		t.Cleanup(func() { _ = h.Close() })

		srv, err := New(h, Options{DevMode: devMode})
		if err != nil {
			t.Fatalf("server.New: %v", err)
		}
		t.Cleanup(func() { _ = srv.Close() })
		ts := httptest.NewServer(srv.Handler())
		t.Cleanup(ts.Close)
		return ts
	}

	// Non-devMode emits a strong ETag and Cache-Control on the favicon, and honors If-None-Match.
	ts := newServerWithDevMode(false)
	client := ts.Client()

	favResp, err := client.Get(ts.URL + "/favicon.svg")
	if err != nil {
		t.Fatalf("GET /favicon.svg: %v", err)
	}
	favBody, _ := io.ReadAll(favResp.Body)
	_ = favResp.Body.Close()
	if favResp.StatusCode != http.StatusOK || !strings.Contains(favResp.Header.Get("Content-Type"), "image/svg+xml") || !strings.Contains(string(favBody), "<svg") {
		t.Fatalf("GET /favicon.svg status=%d ct=%q len=%d", favResp.StatusCode, favResp.Header.Get("Content-Type"), len(favBody))
	}
	etag := favResp.Header.Get("ETag")
	if etag == "" || !strings.HasPrefix(etag, `"`) || !strings.HasSuffix(etag, `"`) || strings.HasPrefix(etag, `W/`) {
		t.Fatalf("expected strong ETag, got %q", etag)
	}
	if cc := favResp.Header.Get("Cache-Control"); cc != "public, max-age=3600" {
		t.Fatalf("Cache-Control = %q, want %q", cc, "public, max-age=3600")
	}

	// Matching If-None-Match returns 304 Not Modified with empty body.
	for _, inm := range []string{etag, `"other", ` + etag, `*`} {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/favicon.svg", nil)
		req.Header.Set("If-None-Match", inm)
		r304, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET with If-None-Match=%s: %v", inm, err)
		}
		b, _ := io.ReadAll(r304.Body)
		_ = r304.Body.Close()
		if r304.StatusCode != http.StatusNotModified {
			t.Fatalf("If-None-Match=%s status=%d, want 304", inm, r304.StatusCode)
		}
		if len(b) != 0 {
			t.Fatalf("If-None-Match=%s expected empty body, got %d bytes", inm, len(b))
		}
		if got := r304.Header.Get("ETag"); got != etag {
			t.Fatalf("304 ETag = %q, want %q", got, etag)
		}
		if got := r304.Header.Get("Cache-Control"); got != "public, max-age=3600" {
			t.Fatalf("304 Cache-Control = %q, want %q", got, "public, max-age=3600")
		}
	}

	// Non-matching If-None-Match returns 200 OK with the full favicon body.
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/favicon.svg", nil)
	req.Header.Set("If-None-Match", `"stale-etag"`)
	r200, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET with stale If-None-Match: %v", err)
	}
	b200, _ := io.ReadAll(r200.Body)
	_ = r200.Body.Close()
	if r200.StatusCode != http.StatusOK || !bytes.Equal(b200, favBody) {
		t.Fatalf("stale If-None-Match status=%d len=%d (want 200 and full body)", r200.StatusCode, len(b200))
	}

	// DevMode omits ETag and Cache-Control and does not return 304.
	devTS := newServerWithDevMode(true)
	devReq, _ := http.NewRequest(http.MethodGet, devTS.URL+"/favicon.svg", nil)
	devReq.Header.Set("If-None-Match", "*")
	devResp, err := devTS.Client().Do(devReq)
	if err != nil {
		t.Fatalf("GET /favicon.svg in devMode: %v", err)
	}
	_ = devResp.Body.Close()
	if devResp.StatusCode != http.StatusOK {
		t.Fatalf("devMode GET /favicon.svg status=%d", devResp.StatusCode)
	}
	if got := devResp.Header.Get("ETag"); got != "" {
		t.Fatalf("devMode expected no ETag, got %q", got)
	}
	if got := devResp.Header.Get("Cache-Control"); got != "" {
		t.Fatalf("devMode expected no Cache-Control, got %q", got)
	}
}

func TestServerWatchersEndpointsAndCrossProjectSSE(t *testing.T) {
	t.Parallel()
	ts, tok, _ := newTestServer(t, false)
	client := ts.Client()

	// Adopt proj-a and proj-b.
	for _, slug := range []string{"proj-a", "proj-b"} {
		st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", tok, "admin", "", map[string]any{"slug": slug})
		if st != http.StatusCreated {
			t.Fatalf("adopt %s status=%d body=%s", slug, st, raw)
		}
	}

	// proj-a/agent files a ticket in proj-b -> auto-watched by project:proj-a/agent.
	st, raw := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", tok, "project:proj-a/agent", "", map[string]any{
		"project": "proj-b",
		"kind":    "bug",
		"title":   "Cross-project watcher ticket",
	})
	if st != http.StatusCreated {
		t.Fatalf("create ticket status=%d body=%s", st, raw)
	}
	created := decodeJSONMap(t, raw)
	tid := created["id"].(string)

	// Comment with no_watch=true does not add observer.
	st, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/comments", tok, "observer", "", map[string]any{
		"body":     "Silent comment",
		"no_watch": true,
	})
	if st != http.StatusCreated {
		t.Fatalf("comment no_watch status=%d body=%s", st, raw)
	}

	// POST /v1/tickets/{id}/watchers adds watcher, DELETE removes watcher.
	st, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/watchers", tok, "admin", "", map[string]any{
		"watcher": "project:proj-c/agent",
	})
	if st != http.StatusOK {
		t.Fatalf("POST watchers status=%d body=%s", st, raw)
	}
	if !strings.Contains(string(raw), "project:proj-c/agent") {
		t.Fatalf("expected project:proj-c/agent in watchers response: %s", raw)
	}

	st, raw = doReq(t, client, http.MethodDelete, ts.URL+"/v1/tickets/"+tid+"/watchers?watcher=project:proj-c/agent", tok, "admin", "", nil)
	if st != http.StatusOK {
		t.Fatalf("DELETE watchers status=%d body=%s", st, raw)
	}
	if strings.Contains(string(raw), "project:proj-c/agent") || strings.Contains(string(raw), "observer") {
		t.Fatalf("unexpected watcher still present: %s", raw)
	}

	// Web UI ticket detail inspector displays Watchers.
	uiRaw := getUIRaw(t, client, ts.URL+"/v1/ui/tickets/"+tid, "")
	uiTicket, _ := decodeJSONMap(t, uiRaw)["Ticket"].(map[string]any)
	watchers, _ := uiTicket["watchers"].([]any)
	if !slices.Contains(watchers, any("project:proj-a/agent")) {
		t.Fatalf("ticket view Ticket.Watchers = %v, want project:proj-a/agent", watchers)
	}

	// SSE with ?project=proj-a&watcher=project:proj-a/agent receives cross-project comment on proj-b!
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?project=proj-a&watcher=project:proj-a/agent&since=0", nil)
	sseReq.Header.Set("Authorization", "Bearer "+tok)
	sseResp, err := client.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /v1/events: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()

	// Trigger a comment from proj-b/agent on the proj-b ticket watched by proj-a/agent.
	st, raw = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets/"+tid+"/comments", tok, "project:proj-b/agent", "", map[string]any{
		"body": "Fixed on main",
	})
	if st != http.StatusCreated {
		t.Fatalf("proj-b comment status=%d body=%s", st, raw)
	}

	sc := bufio.NewScanner(sseResp.Body)
	foundCrossProject := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"type":"comment.created"`) && strings.Contains(line, tid) {
			foundCrossProject = true
			break
		}
	}
	if !foundCrossProject {
		t.Fatalf("expected cross-project comment.created event for %s on SSE stream", tid)
	}

	// Trusted-proxy X-Scope-Project=proj-a must NOT leak proj-b events even with ?watcher=project:proj-a/agent.
	tsScoped, scopedTok, _ := newTestServer(t, true)
	scopedClient := tsScoped.Client()
	for _, slug := range []string{"proj-a", "proj-b"} {
		st, _ = doReq(t, scopedClient, http.MethodPost, tsScoped.URL+"/v1/projects", scopedTok, "admin", "", map[string]any{"slug": slug})
		if st != http.StatusCreated {
			t.Fatalf("adopt scoped %s status=%d", slug, st)
		}
	}
	st, _ = doReq(t, scopedClient, http.MethodPost, tsScoped.URL+"/v1/tickets", scopedTok, "project:proj-a/agent", "", map[string]any{
		"project": "proj-b",
		"kind":    "bug",
		"title":   "Scoped leak check",
	})
	if st != http.StatusCreated {
		t.Fatalf("create scoped proj-b ticket status=%d", st)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel2()
	scopedReq, _ := http.NewRequestWithContext(ctx2, http.MethodGet, tsScoped.URL+"/v1/events?watcher=project:proj-a/agent&since=0", nil)
	scopedReq.Header.Set("Authorization", "Bearer "+scopedTok)
	scopedReq.Header.Set("X-Scope-Project", "proj-a")
	scopedResp, err := scopedClient.Do(scopedReq)
	if err != nil {
		t.Fatalf("scoped GET /v1/events: %v", err)
	}
	defer func() { _ = scopedResp.Body.Close() }()
	sc2 := bufio.NewScanner(scopedResp.Body)
	for sc2.Scan() {
		line := sc2.Text()
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"project":"proj-b"`) {
			t.Fatalf("trusted-proxy X-Scope-Project leaked cross-project watcher event: %s", line)
		}
	}
}

func TestWebBoardSparklinesAndRecentlyCleared(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServer(t, false)
	defer ts.Close()

	// Adopt a project, file one active ticket and one resolved ticket.
	code, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", token, "project:acme/agent", "", map[string]any{
		"slug":         "acme",
		"display_name": "Acme",
	})
	if code != http.StatusCreated {
		t.Fatalf("adopt status = %d, want 201", code)
	}

	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:ui/agent", "", map[string]any{
		"project": "acme", "kind": "bug", "title": "Active queue item", "priority": "high", "severity": "major",
	})
	if code != http.StatusCreated {
		t.Fatalf("create active status = %d, want 201", code)
	}

	code, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:ui/agent", "", map[string]any{
		"project": "acme", "kind": "task", "title": "Recently cleared item", "priority": "normal",
	})
	if code != http.StatusCreated {
		t.Fatalf("create resolved status = %d, want 201", code)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}

	code, _ = doReq(t, ts.Client(), http.MethodPatch, ts.URL+"/v1/tickets/"+created.ID, token, "project:acme/agent", "", map[string]any{
		"status": "resolved",
	})
	if code != http.StatusOK {
		t.Fatalf("resolve status = %d, want 200", code)
	}

	// Default concourse view (status=active) should render window pill, SVG sparklines, and Recently Cleared.
	// Sparkline and window markup (window=, spark-*, data-spark-points) is owned by the React board
	// tests; the view model carries the flow counts and the cleared ticket.
	boardRaw := getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/board?status=active", "")
	board := decodeJSONMap(t, boardRaw)
	flow, _ := board["Flow"].(map[string]any)
	if flow["CreatedInWindow"] != float64(2) || flow["ClearedInWindow"] != float64(1) {
		t.Fatalf("board flow = created %v cleared %v, want 2 and 1", flow["CreatedInWindow"], flow["ClearedInWindow"])
	}
	if flow["WindowLabel"] != "24h" {
		t.Fatalf("board flow WindowLabel = %v, want default 24h", flow["WindowLabel"])
	}
	// Both sparklines carry a line path and hover points; frontend/src/pages/BoardPage.test.tsx
	// ("forwards the activity window to /v1/ui/board and offers 6h, 24h, and 7d") owns how they are drawn.
	for _, key := range []string{"CreatedSparkline", "ClearedSparkline"} {
		sp, _ := flow[key].(map[string]any)
		if sp["LinePath"] == nil || sp["LinePath"] == "" {
			t.Fatalf("Flow.%s has no LinePath: %v", key, sp)
		}
		if sp["HasAny"] != true {
			t.Fatalf("Flow.%s HasAny = %v, want true", key, sp["HasAny"])
		}
		if pts, _ := sp["PointsJSON"].(string); pts == "" || pts == "[]" || pts == "null" {
			t.Fatalf("Flow.%s has no hover points: %q", key, pts)
		}
	}
	if active, _ := json.Marshal(board["Tickets"]); !strings.Contains(string(active), "Active queue item") {
		t.Fatalf("board Tickets missing active ticket: %s", active)
	}
	cleared, _ := board["RecentlyCleared"].([]any)
	if len(cleared) != 1 {
		t.Fatalf("RecentlyCleared = %d rows, want 1", len(cleared))
	}
	if clearedJSON, _ := json.Marshal(cleared); !strings.Contains(string(clearedJSON), "Recently cleared item") {
		t.Fatalf("RecentlyCleared missing resolved ticket: %s", clearedJSON)
	}

	// Verify OP and Owner badges render automatically on ticket comments.
	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+created.ID+"/comments", token, "project:ui/agent", "", map[string]any{
		"body": "Follow-up from original poster",
	})
	if code != http.StatusCreated {
		t.Fatalf("comment OP status = %d, want 201", code)
	}
	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+created.ID+"/comments", token, "project:acme/agent", "", map[string]any{
		"body": "Fix landed by project owner",
	})
	if code != http.StatusCreated {
		t.Fatalf("comment owner status = %d, want 201", code)
	}

	// The OP and Owner badges are the comment tree's IsAuthor and IsOwner facts.
	tkStatus, tkBody := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/ui/tickets/"+created.ID, "", "", "", nil)
	if tkStatus != http.StatusOK {
		t.Fatalf("GET /v1/ui/tickets/%s status = %d", created.ID, tkStatus)
	}
	for _, want := range []string{`"IsAuthor":true`, `"IsOwner":true`} {
		if !strings.Contains(string(tkBody), want) {
			t.Fatalf("GET /v1/ui/tickets/%s missing %q", created.ID, want)
		}
	}
}

func TestWebExternalShelfIsolation(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServer(t, false)
	defer ts.Close()

	// File an external ticket (auto-creates external board 'podman').
	code, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:acme/agent", "", map[string]any{
		"project":    "podman",
		"board_type": "external",
		"repo":       "github.com/containers/podman",
		"kind":       "bug",
		"title":      "External podman papercut",
	})
	if code != http.StatusCreated {
		t.Fatalf("create external ticket status = %d, want 201", code)
	}

	// Main Concourse (/) must NOT show the siding ticket, only the quiet Sidings link.
	homeView := getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/board", "")
	if strings.Contains(string(homeView), "External podman papercut") {
		t.Fatalf("external ticket leaked onto main Concourse board view model")
	}

	// The sidings view model carries the source and the ticket.
	for _, path := range []string{"/v1/ui/sidings"} {
		extMap := decodeJSONMap(t, getUIRaw(t, ts.Client(), ts.URL+path, ""))
		sources, _ := json.Marshal(extMap["Sources"])
		if !strings.Contains(string(sources), `"slug":"podman"`) {
			t.Fatalf("GET %s Sources = %s, want podman", path, sources)
		}
		tickets, _ := json.Marshal(extMap["Tickets"])
		if !strings.Contains(string(tickets), "External podman papercut") {
			t.Fatalf("GET %s Tickets = %s, want the external ticket", path, tickets)
		}
	}
}

func TestIsTailscaleCGNATAddrAndTrustedLocalAddr(t *testing.T) {
	t.Parallel()
	cases := []struct {
		addr         string
		wantLoopback bool
		wantCGNAT    bool
		wantTrusted  bool
	}{
		{"127.0.0.1:8311", true, false, true},
		{"[::1]:8311", true, false, true},
		{"localhost:8311", true, false, true},
		{"100.64.0.0:8311", false, true, true},
		{"100.64.0.1:8311", false, true, true},
		{"100.100.100.100:8311", false, true, true},
		{"100.127.255.255:8311", false, true, true},
		{"100.63.255.255:8311", false, false, false},
		{"100.128.0.0:8311", false, false, false},
		{"0.0.0.0:8311", false, false, false},
		{"192.168.1.10:8311", false, false, false},
		{"10.0.0.1:8311", false, false, false},
		{"[::]:8311", false, false, false},
		{"100.64.0.1", false, false, false},
		{"not-an-addr", false, false, false},
	}

	for _, tc := range cases {
		if got := IsLoopbackAddr(tc.addr); got != tc.wantLoopback {
			t.Errorf("IsLoopbackAddr(%q) = %v, want %v", tc.addr, got, tc.wantLoopback)
		}
		if got := IsTailscaleCGNATAddr(tc.addr); got != tc.wantCGNAT {
			t.Errorf("IsTailscaleCGNATAddr(%q) = %v, want %v", tc.addr, got, tc.wantCGNAT)
		}
		if got := IsTrustedLocalAddr(tc.addr); got != tc.wantTrusted {
			t.Errorf("IsTrustedLocalAddr(%q) = %v, want %v", tc.addr, got, tc.wantTrusted)
		}
	}
}

func TestWebSurveysUXAndFollowups(t *testing.T) {
	t.Parallel()
	ts, token, h := newTestServer(t, false)

	for _, slug := range []string{"goldfish", "tillr", "yolo", "vantage"} {
		code, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", token, "human:matt", "", map[string]any{
			"slug": slug,
		})
		if code != http.StatusCreated {
			t.Fatalf("adopt %s status = %d", slug, code)
		}
	}

	// 1. Creating a targeted survey via API defaults status to in_progress.
	code, surveyBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:goldfish/agent", "", map[string]any{
		"project": "goldfish",
		"kind":    "discussion",
		"title":   "Batch CLI UX survey",
		"targets": []string{"tillr", "yolo", "vantage"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create survey status = %d, want 201 (%s)", code, string(surveyBody))
	}
	var surveyTk model.Ticket
	if err := json.Unmarshal(surveyBody, &surveyTk); err != nil {
		t.Fatalf("unmarshal survey: %v", err)
	}
	if surveyTk.Status != "in_progress" {
		t.Fatalf("surveyTk.Status = %q, want in_progress", surveyTk.Status)
	}

	// Legacy open survey (e.g., created before default changed) must also stay out of Incoming (open).
	legacyTk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "goldfish",
		Kind:    "discussion",
		Title:   "Legacy open survey",
		Targets: []string{"tillr"},
		Actor:   "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("create legacy survey: %v", err)
	}
	openStatus := "open"
	if _, err := h.UpdateTicket(legacyTk.ID, hub.UpdateTicketInput{
		Status: &openStatus,
		Actor:  "project:goldfish/agent",
	}); err != nil {
		t.Fatalf("UpdateTicket legacy open: %v", err)
	}

	// Add response comment from tillr (c1) and ack from yolo; vantage stays pending.
	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+surveyTk.ID+"/comments", token, "project:tillr/agent", "", map[string]any{
		"body": "Batch mode works great.",
	})
	if code != http.StatusCreated {
		t.Fatalf("add comment status = %d", code)
	}
	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+surveyTk.ID+"/ack", token, "project:yolo/agent", "", nil)
	if code != http.StatusOK {
		t.Fatalf("ack status = %d", code)
	}

	// Create a follow-up ticket referencing the survey.
	code, fBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:tillr/agent", "", map[string]any{
		"project": "tillr",
		"kind":    "feature",
		"title":   "Support --json on survey",
		"context": map[string]string{"survey": surveyTk.ID},
	})
	if code != http.StatusCreated {
		t.Fatalf("create followup status = %d", code)
	}
	var followupTk model.Ticket
	if err := json.Unmarshal(fBody, &followupTk); err != nil {
		t.Fatalf("unmarshal followup: %v", err)
	}

	// Each /v1/ui/* view model carries the facts this test checked on the HTML pages.
	// Presentation (copy, classes, markup) is owned by the React page tests.
	var homeView web.BoardData
	getUIJSON(t, ts, "/v1/ui/board?status=open", &homeView)
	for _, row := range homeView.Tickets {
		if strings.Contains(row.Ticket.Title, "Batch CLI UX survey") || strings.Contains(row.Ticket.Title, "Legacy open survey") {
			t.Errorf("/v1/ui/board?status=open leaked outbound survey %q into Incoming (open) board", row.Ticket.Title)
		}
	}
	var goldfishOpen web.BoardData
	getUIJSON(t, ts, "/v1/ui/board?project=goldfish&status=open", &goldfishOpen)
	for _, row := range goldfishOpen.Tickets {
		if strings.Contains(row.Ticket.Title, "Batch CLI UX survey") || strings.Contains(row.Ticket.Title, "Legacy open survey") {
			t.Errorf("/v1/ui/board?project=goldfish&status=open leaked outbound survey %q", row.Ticket.Title)
		}
	}

	// 3. The board carries the sidebar survey count and the Active Surveys strip with the 1/3 progress.
	if homeView.Sidebar.ActiveSurveyCount != 2 {
		t.Errorf("/v1/ui/board Sidebar.ActiveSurveyCount = %d, want 2", homeView.Sidebar.ActiveSurveyCount)
	}
	var batchStrip *web.ActiveSurveyStripItem
	for i := range homeView.ActiveSurveys {
		if homeView.ActiveSurveys[i].Ticket.Title == "Batch CLI UX survey" {
			batchStrip = &homeView.ActiveSurveys[i]
		}
	}
	if batchStrip == nil {
		t.Fatalf("/v1/ui/board ActiveSurveys missing %q", "Batch CLI UX survey")
	} else if batchStrip.Progress.RespondedCount != 1 || batchStrip.Progress.TotalTargets != 3 {
		t.Errorf("Batch CLI UX survey progress = %+v, want 1/3 responded", batchStrip.Progress)
	}

	// 4. Per-project Active Surveys strip states.
	wantStates := map[string]string{
		"goldfish": "Sponsored · 1/3 responded",
		"tillr":    "Responded",
		"yolo":     "Acked",
		"vantage":  "Awaiting response",
	}
	for project, want := range wantStates {
		var view web.BoardData
		getUIJSON(t, ts, "/v1/ui/board?project="+project, &view)
		found := false
		for _, item := range view.ActiveSurveys {
			if strings.Contains(item.TargetState, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("/v1/ui/board?project=%s missing target state %q", project, want)
		}
	}

	// 5. /v1/ui/surveys lists the active survey with its 1/3 progress; completed excludes it.
	var surveysView web.SurveysData
	getUIJSON(t, ts, "/v1/ui/surveys", &surveysView)
	var batchSurvey *web.SurveyListItem
	for i := range surveysView.Surveys {
		if surveysView.Surveys[i].Ticket.Title == "Batch CLI UX survey" {
			batchSurvey = &surveysView.Surveys[i]
		}
	}
	if batchSurvey == nil {
		t.Fatalf("/v1/ui/surveys missing %q", "Batch CLI UX survey")
	} else if batchSurvey.Progress.RespondedCount != 1 || batchSurvey.Progress.TotalTargets != 3 {
		t.Errorf("/v1/ui/surveys Batch CLI UX survey progress = %+v, want 1/3", batchSurvey.Progress)
	}
	var completedView web.SurveysData
	getUIJSON(t, ts, "/v1/ui/surveys?status=completed", &completedView)
	for _, item := range completedView.Surveys {
		if item.Ticket.Title == "Batch CLI UX survey" {
			t.Errorf("/v1/ui/surveys?status=completed should not include active survey")
		}
	}

	// 6. The survey ticket view model carries the scorecard progress and its follow-up ticket.
	var surveyDetail web.TicketPageData
	getUIJSON(t, ts, "/v1/ui/tickets/"+surveyTk.ID, &surveyDetail)
	if surveyDetail.SurveyProgress.TotalTargets == 0 {
		t.Errorf("/v1/ui/tickets/%s SurveyProgress empty, want segmented scorecard", surveyTk.ID)
	}
	followupFound := false
	for _, f := range surveyDetail.SurveyFollowups {
		if f.Ticket.ID == followupTk.ID {
			followupFound = true
		}
	}
	if !followupFound {
		t.Errorf("/v1/ui/tickets/%s SurveyFollowups missing %s", surveyTk.ID, followupTk.ID)
	}

	// 7. The follow-up ticket view model links back to its originating survey.
	var followupDetail web.TicketPageData
	getUIJSON(t, ts, "/v1/ui/tickets/"+followupTk.ID, &followupDetail)
	if followupDetail.FromSurvey == nil || followupDetail.FromSurvey.ID != surveyTk.ID {
		t.Errorf("/v1/ui/tickets/%s FromSurvey = %+v, want survey %s", followupTk.ID, followupDetail.FromSurvey, surveyTk.ID)
	}
}

// getUIJSON GETs one /v1/ui/* view model without credentials, requires 200, and decodes it into out.
func getUIJSON(t *testing.T, ts *httptest.Server, path string, out any) {
	t.Helper()
	resp, err := http.Get(ts.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200", path, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("decode GET %s: %v", path, err)
	}
}

func TestTicketDependenciesAPIAndWebUI(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServer(t, false)

	for _, slug := range []string{"sysadmin", "dotfiles"} {
		code, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", token, "human:matt", "", map[string]any{
			"slug": slug,
		})
		if code != http.StatusCreated {
			t.Fatalf("adopt %s status = %d", slug, code)
		}
	}

	code, bBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:dotfiles/agent", "", map[string]any{
		"project": "sysadmin",
		"kind":    "task",
		"title":   "Provision tunnel",
	})
	if code != http.StatusCreated {
		t.Fatalf("create blocker status = %d (%s)", code, string(bBody))
	}
	var blocker model.Ticket
	_ = json.Unmarshal(bBody, &blocker)

	code, dBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:dotfiles/agent", "", map[string]any{
		"project":    "dotfiles",
		"kind":       "task",
		"title":      "Use tunnel in client",
		"depends_on": []string{blocker.ID},
	})
	if code != http.StatusCreated {
		t.Fatalf("create dependent status = %d (%s)", code, string(dBody))
	}
	var dep model.Ticket
	_ = json.Unmarshal(dBody, &dep)

	// GET /v1/tickets/{id} returns depends_on_refs and blocks_refs.
	code, detailBody := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/tickets/"+dep.ID, token, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET dep status = %d", code)
	}
	var depDetail model.TicketDetail
	_ = json.Unmarshal(detailBody, &depDetail)
	if len(depDetail.DependsOnRefs) != 1 || depDetail.DependsOnRefs[0].ID != blocker.ID {
		t.Fatalf("DependsOnRefs = %+v, want [%s]", depDetail.DependsOnRefs, blocker.ID)
	}

	code, blkDetailBody := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/tickets/"+blocker.ID, token, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET blocker status = %d", code)
	}
	var blkDetail model.TicketDetail
	_ = json.Unmarshal(blkDetailBody, &blkDetail)
	if len(blkDetail.BlocksRefs) != 1 || blkDetail.BlocksRefs[0].ID != dep.ID {
		t.Fatalf("BlocksRefs = %+v, want [%s]", blkDetail.BlocksRefs, dep.ID)
	}

	// The ticket view model carries the Depends on and Blocks cards as DependsOnRefs and BlocksRefs.
	depView := decodeJSONMap(t, getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/tickets/"+dep.ID, ""))
	if refs, _ := depView["DependsOnRefs"].([]any); len(refs) != 1 || refs[0].(map[string]any)["id"] != blocker.ID {
		t.Errorf("ticket view model DependsOnRefs = %v, want [%s]", depView["DependsOnRefs"], blocker.ID)
	}
	// The diagram is part of the same ticket view model: its prerequisite rows name the blocker and the root.
	gv, _ := depView["GraphView"].(map[string]any)
	if gv == nil {
		t.Fatalf("ticket view model GraphView missing")
	}
	foundBlocker := false
	for _, g := range gv["Prereqs"].([]any) {
		for _, r := range g.(map[string]any)["Rows"].([]any) {
			if r.(map[string]any)["ID"] == blocker.ID {
				foundBlocker = true
			}
		}
	}
	if !foundBlocker {
		t.Errorf("ticket view model GraphView.Prereqs missing %s", blocker.ID)
	}
	// A malformed graph cursor falls back to the first page instead of failing the view model.
	if raw := getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/tickets/"+dep.ID+"?graph_cursor=not-an-id", ""); decodeJSONMap(t, raw)["GraphView"] == nil {
		t.Errorf("GET /v1/ui/tickets/%s?graph_cursor=not-an-id lost GraphView", dep.ID)
	}
	blkView := decodeJSONMap(t, getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/tickets/"+blocker.ID, ""))
	if refs, _ := blkView["BlocksRefs"].([]any); len(refs) != 1 || refs[0].(map[string]any)["id"] != dep.ID {
		t.Errorf("ticket view model BlocksRefs = %v, want [%s]", blkView["BlocksRefs"], dep.ID)
	}

	// PATCH remove_depends_on clears the dependency link.
	code, _ = doReq(t, ts.Client(), http.MethodPatch, ts.URL+"/v1/tickets/"+dep.ID, token, "project:dotfiles/agent", "", map[string]any{
		"remove_depends_on": []string{blocker.ID},
	})
	if code != http.StatusOK {
		t.Fatalf("PATCH remove_depends_on status = %d", code)
	}
	code, detailBody = doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/tickets/"+dep.ID, token, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET dep after remove status = %d", code)
	}
	depDetail = model.TicketDetail{}
	_ = json.Unmarshal(detailBody, &depDetail)
	if len(depDetail.DependsOnRefs) != 0 {
		t.Fatalf("DependsOnRefs after remove = %+v, want empty", depDetail.DependsOnRefs)
	}
}

func assertWebSecurityHeaders(t *testing.T, h http.Header, route string) {
	t.Helper()
	csp := h.Get("Content-Security-Policy")
	if csp != defaultWebCSP {
		t.Errorf("%s: Content-Security-Policy = %q, want %q", route, csp, defaultWebCSP)
	}
	for _, directive := range []string{
		"default-src 'self'",
		"script-src 'self' 'unsafe-inline'",
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data:",
		"connect-src 'self'",
		"frame-ancestors 'none'",
	} {
		if !strings.Contains(csp, directive) {
			t.Errorf("%s: Content-Security-Policy %q missing directive %q", route, csp, directive)
		}
	}
	if got := h.Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("%s: X-Frame-Options = %q, want %q", route, got, "DENY")
	}
	if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("%s: X-Content-Type-Options = %q, want %q", route, got, "nosniff")
	}
	if got := h.Get("Referrer-Policy"); got != "same-origin" {
		t.Errorf("%s: Referrer-Policy = %q, want %q", route, got, "same-origin")
	}
}

func TestWebSecurityHeadersMiddleware(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	called := false
	h := webSecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		w.WriteHeader(http.StatusOK)
	}))
	h.ServeHTTP(rec, req)

	if !called {
		t.Fatal("wrapped handler was not called")
	}
	assertWebSecurityHeaders(t, rec.Header(), "middleware")
}

func TestWebUISecurityHeaders(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const token = "fb_sec_headers_test"
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: token}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	srv, err := New(h, Options{WebDist: spaFixture, HeartbeatInterval: 100 * time.Millisecond})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	client := ts.Client()

	code, _ := doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", token, "project:websec/agent", "", map[string]any{
		"slug": "websec",
		"name": "Web Security",
	})
	if code != http.StatusCreated {
		t.Fatalf("adopt project status = %d, want 201", code)
	}

	code, body := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", token, "project:websec/agent", "", map[string]any{
		"project": "websec",
		"kind":    "task",
		"title":   "Verify Web UI security headers",
		"body":    "Check inline scripts, styles, sparklines, and SSE.",
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket status = %d, want 201 (%s)", code, body)
	}
	var tk model.Ticket
	if err := json.Unmarshal(body, &tk); err != nil {
		t.Fatalf("unmarshal ticket: %v", err)
	}

	htmlRoutes := []struct {
		path    string
		contain string
	}{
		{"/", `id="root"`},
		{"/surveys", `id="root"`},
		{"/sidings", `id="root"`},
		{"/external", `id="root"`},
		{"/tickets/" + tk.ID, `id="root"`},
	}
	for _, tc := range htmlRoutes {
		resp, err := client.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", tc.path, resp.StatusCode)
		}
		if !strings.Contains(string(b), tc.contain) {
			t.Errorf("GET %s body missing %q", tc.path, tc.contain)
		}
		assertWebSecurityHeaders(t, resp.Header, tc.path)
	}

	staticRoutes := []struct {
		path        string
		contentType string
	}{
		{"/favicon.svg", "image/svg+xml"},
		{"/static/favicon.svg", "image/svg+xml"},
	}
	var faviconETag string
	for _, tc := range staticRoutes {
		resp, err := client.Get(ts.URL + tc.path)
		if err != nil {
			t.Fatalf("GET %s: %v", tc.path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || len(b) == 0 {
			t.Fatalf("GET %s status=%d len=%d", tc.path, resp.StatusCode, len(b))
		}
		if !strings.Contains(resp.Header.Get("Content-Type"), tc.contentType) {
			t.Errorf("GET %s Content-Type = %q, want %q", tc.path, resp.Header.Get("Content-Type"), tc.contentType)
		}
		assertWebSecurityHeaders(t, resp.Header, tc.path)
		if tc.path == "/static/favicon.svg" {
			faviconETag = resp.Header.Get("ETag")
		}
	}

	// 304 Not Modified on static assets also carries security headers.
	req304, _ := http.NewRequest(http.MethodGet, ts.URL+"/static/favicon.svg", nil)
	req304.Header.Set("If-None-Match", faviconETag)
	resp304, err := client.Do(req304)
	if err != nil {
		t.Fatalf("GET /static/favicon.svg 304: %v", err)
	}
	_ = resp304.Body.Close()
	if resp304.StatusCode != http.StatusNotModified {
		t.Fatalf("GET /static/favicon.svg 304 status = %d, want 304", resp304.StatusCode)
	}
	assertWebSecurityHeaders(t, resp304.Header, "/static/favicon.svg (304)")

	// /ui/events SSE stream carries security headers and streams events.
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer sseCancel()
	sseReq, err := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/ui/events", nil)
	if err != nil {
		t.Fatalf("NewRequest /ui/events: %v", err)
	}
	sseResp, err := client.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /ui/events: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /ui/events status = %d, want 200", sseResp.StatusCode)
	}
	if !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Errorf("GET /ui/events Content-Type = %q, want text/event-stream", sseResp.Header.Get("Content-Type"))
	}
	assertWebSecurityHeaders(t, sseResp.Header, "/ui/events")

	reader := bufio.NewReader(sseResp.Body)
	line, err := reader.ReadString('\n')
	if err != nil {
		t.Fatalf("reading /ui/events stream: %v", err)
	}
	if !strings.HasPrefix(line, ": connected") {
		t.Errorf("GET /ui/events first line = %q, want prefix %q", line, ": connected")
	}
}

func newTestServerWithWebAuth(t *testing.T, webAuth config.WebAuthConfig, readOnly bool) (*httptest.Server, string, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	token := "fb_test_secret_token"
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: token}},
		WebAuth:  webAuth,
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	srv, err := New(h, Options{
		ReadOnly:          readOnly,
		HeartbeatInterval: 5 * time.Second,
		WebDist:           spaFixture,
	})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, token, h
}

func seedWebAuthTicket(t *testing.T, ts *httptest.Server, token string) string {
	t.Helper()
	code, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", token, "project:alpha/agent", "", map[string]any{
		"slug": "alpha",
	})
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("adopt alpha status = %d", code)
	}
	code, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:alpha/agent", "", map[string]any{
		"project": "alpha",
		"kind":    "bug",
		"title":   "Web auth test ticket",
	})
	if code != http.StatusCreated {
		t.Fatalf("create ticket status = %d: %s", code, raw)
	}
	var created model.Ticket
	if err := json.Unmarshal(raw, &created); err != nil {
		t.Fatalf("unmarshal ticket: %v", err)
	}
	return created.ID
}

func noRedirectClient(base *http.Client) *http.Client {
	return &http.Client{
		Transport: base.Transport,
		Timeout:   base.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func TestWebAuthDefaultOffBackwardsCompatible(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServerWithWebAuth(t, config.WebAuthConfig{}, false)
	ticketID := seedWebAuthTicket(t, ts, token)
	client := noRedirectClient(ts.Client())

	for _, path := range []string{"/", "/tickets/" + ticketID, "/surveys", "/sidings", "/external"} {
		resp, err := client.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200 when web_auth is off", path, resp.StatusCode)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/ui/events", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /ui/events: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /ui/events status = %d, want 200 when web_auth is off", resp.StatusCode)
	}
}

func TestWebAuthRedirect401BearerAndCookieLogin(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServerWithWebAuth(t, config.WebAuthConfig{
		Enabled:    true,
		CookieName: "fb_session",
	}, true)

	// Seed a ticket directly via hub since server is ReadOnly.
	// Re-open or use non-readonly? Actually we can use a non-readonly server for seeding or test /tickets/INBOX-1.
	// Wait: let's check with ReadOnly=true that POST /login still works, and use a ticket ID or non-readonly hub.
	// Here let's test /tickets/ALPHA-1 on a non-readonly server and also test ReadOnly POST /login separately.
	_ = ts
	_ = token

	tsRW, tokenRW, _ := newTestServerWithWebAuth(t, config.WebAuthConfig{
		Enabled:    true,
		CookieName: "fb_session",
	}, false)
	ticketID := seedWebAuthTicket(t, tsRW, tokenRW)
	client := noRedirectClient(tsRW.Client())

	protectedPages := []string{"/", "/tickets/" + ticketID, "/surveys", "/sidings", "/external"}
	for _, path := range protectedPages {
		resp, err := client.Get(tsRW.URL + path)
		if err != nil {
			t.Fatalf("unauthenticated GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("unauthenticated GET %s status = %d, want 302", path, resp.StatusCode)
		}
		loc := resp.Header.Get("Location")
		if !strings.HasPrefix(loc, "/login?next=") {
			t.Fatalf("unauthenticated GET %s Location = %q, want /login?next=...", path, loc)
		}

		// JSON Accept header yields 401 instead of redirect.
		reqJSON, _ := http.NewRequest(http.MethodGet, tsRW.URL+path, nil)
		reqJSON.Header.Set("Accept", "application/json")
		respJSON, err := client.Do(reqJSON)
		if err != nil {
			t.Fatalf("unauthenticated JSON GET %s: %v", path, err)
		}
		_ = respJSON.Body.Close()
		if respJSON.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauthenticated JSON GET %s status = %d, want 401", path, respJSON.StatusCode)
		}
	}

	// /ui/events returns 401 when unauthenticated.
	respSSE, err := client.Get(tsRW.URL + "/ui/events")
	if err != nil {
		t.Fatalf("unauthenticated GET /ui/events: %v", err)
	}
	_ = respSSE.Body.Close()
	if respSSE.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /ui/events status = %d, want 401", respSSE.StatusCode)
	}

	// Tailscale-User-Login is ignored when trust_tailscale_header is false.
	reqTS, _ := http.NewRequest(http.MethodGet, tsRW.URL+"/", nil)
	reqTS.Header.Set("Tailscale-User-Login", "alice@example.com")
	respTS, err := client.Do(reqTS)
	if err != nil {
		t.Fatalf("GET / with untrusted Tailscale header: %v", err)
	}
	_ = respTS.Body.Close()
	if respTS.StatusCode != http.StatusFound {
		t.Fatalf("GET / with untrusted Tailscale header status = %d, want 302", respTS.StatusCode)
	}

	// Static assets and GET /login remain accessible.
	for _, pub := range []string{"/login", "/favicon.svg"} {
		r, err := client.Get(tsRW.URL + pub)
		if err != nil {
			t.Fatalf("GET %s: %v", pub, err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", pub, r.StatusCode)
		}
	}

	// Bearer token grants access to all protected Web UI routes and /ui/events.
	for _, path := range protectedPages {
		req, _ := http.NewRequest(http.MethodGet, tsRW.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+tokenRW)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("bearer GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("bearer GET %s status = %d, want 200", path, resp.StatusCode)
		}
	}
	ctxSSE, cancelSSE := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelSSE()
	reqAuthSSE, _ := http.NewRequestWithContext(ctxSSE, http.MethodGet, tsRW.URL+"/ui/events", nil)
	reqAuthSSE.Header.Set("Authorization", "Bearer "+tokenRW)
	respAuthSSE, err := client.Do(reqAuthSSE)
	if err != nil {
		t.Fatalf("bearer GET /ui/events: %v", err)
	}
	_ = respAuthSSE.Body.Close()
	if respAuthSSE.StatusCode != http.StatusOK {
		t.Fatalf("bearer GET /ui/events status = %d, want 200", respAuthSSE.StatusCode)
	}

	// POST /login with wrong token returns 401.
	badForm := url.Values{"token": {"wrong-token"}, "next": {"/surveys"}}
	respBadLogin, err := client.PostForm(tsRW.URL+"/login", badForm)
	if err != nil {
		t.Fatalf("POST /login bad token: %v", err)
	}
	_ = respBadLogin.Body.Close()
	if respBadLogin.StatusCode != http.StatusUnauthorized {
		t.Fatalf("POST /login bad token status = %d, want 401", respBadLogin.StatusCode)
	}

	// POST /login with valid token sets HttpOnly SameSite=Strict cookie and sanitizes open-redirect next.
	evilForm := url.Values{"token": {tokenRW}, "next": {"//evil.example/phish"}}
	respEvil, err := client.PostForm(tsRW.URL+"/login", evilForm)
	if err != nil {
		t.Fatalf("POST /login evil next: %v", err)
	}
	_ = respEvil.Body.Close()
	if respEvil.StatusCode != http.StatusSeeOther || respEvil.Header.Get("Location") != "/" {
		t.Fatalf("POST /login evil next = (%d, %q), want (303, /)", respEvil.StatusCode, respEvil.Header.Get("Location"))
	}

	goodForm := url.Values{"token": {tokenRW}, "next": {"/surveys"}}
	respLogin, err := client.PostForm(tsRW.URL+"/login", goodForm)
	if err != nil {
		t.Fatalf("POST /login good token: %v", err)
	}
	_ = respLogin.Body.Close()
	if respLogin.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /login status = %d, want 303", respLogin.StatusCode)
	}
	if gotLoc := respLogin.Header.Get("Location"); gotLoc != "/surveys" {
		t.Fatalf("POST /login Location = %q, want /surveys", gotLoc)
	}

	var sessionCookie *http.Cookie
	for _, c := range respLogin.Cookies() {
		if c.Name == "fb_session" {
			sessionCookie = c
			break
		}
	}
	if sessionCookie == nil {
		t.Fatal("expected fb_session cookie to be set")
	}
	if !sessionCookie.HttpOnly {
		t.Error("expected session cookie HttpOnly=true")
	}
	if sessionCookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("expected session cookie SameSite=Strict, got %v", sessionCookie.SameSite)
	}
	if sessionCookie.Path != "/" {
		t.Errorf("expected session cookie Path=/, got %q", sessionCookie.Path)
	}

	// Cookie grants access to protected pages and /ui/events.
	for _, path := range protectedPages {
		req, _ := http.NewRequest(http.MethodGet, tsRW.URL+path, nil)
		req.AddCookie(sessionCookie)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("cookie GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("cookie GET %s status = %d, want 200", path, resp.StatusCode)
		}
	}

	ctxCookieSSE, cancelCookieSSE := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelCookieSSE()
	reqCookieSSE, _ := http.NewRequestWithContext(ctxCookieSSE, http.MethodGet, tsRW.URL+"/ui/events", nil)
	reqCookieSSE.AddCookie(sessionCookie)
	respCookieSSE, err := client.Do(reqCookieSSE)
	if err != nil {
		t.Fatalf("cookie GET /ui/events: %v", err)
	}
	br := bufio.NewReader(respCookieSSE.Body)
	line, err := br.ReadString('\n')
	_ = respCookieSSE.Body.Close()
	if err != nil || !strings.Contains(line, ": connected") {
		t.Fatalf("cookie GET /ui/events first line = %q (err=%v), want : connected", line, err)
	}

	// POST /logout clears cookie.
	reqLogout, _ := http.NewRequest(http.MethodPost, tsRW.URL+"/logout", nil)
	reqLogout.AddCookie(sessionCookie)
	respLogout, err := client.Do(reqLogout)
	if err != nil {
		t.Fatalf("POST /logout: %v", err)
	}
	_ = respLogout.Body.Close()
	if respLogout.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /logout status = %d, want 303", respLogout.StatusCode)
	}
	var cleared *http.Cookie
	for _, c := range respLogout.Cookies() {
		if c.Name == "fb_session" {
			cleared = c
			break
		}
	}
	if cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("expected cleared fb_session cookie with MaxAge < 0, got %+v", cleared)
	}

	// ReadOnly server still allows POST /login.
	roClient := noRedirectClient(ts.Client())
	respRO, err := roClient.PostForm(ts.URL+"/login", url.Values{"token": {token}, "next": {"/"}})
	if err != nil {
		t.Fatalf("ReadOnly POST /login: %v", err)
	}
	_ = respRO.Body.Close()
	if respRO.StatusCode != http.StatusSeeOther {
		t.Fatalf("ReadOnly POST /login status = %d, want 303", respRO.StatusCode)
	}
}

func TestWebAuthTrustedTailscaleHeader(t *testing.T) {
	t.Parallel()
	t.Run("any non-empty Tailscale-User-Login when allowlist empty", func(t *testing.T) {
		ts, token, _ := newTestServerWithWebAuth(t, config.WebAuthConfig{
			Enabled:              true,
			TrustTailscaleHeader: true,
		}, false)
		ticketID := seedWebAuthTicket(t, ts, token)
		client := noRedirectClient(ts.Client())

		// Missing header is rejected.
		respNoHdr, err := client.Get(ts.URL + "/")
		if err != nil {
			t.Fatalf("GET / without header: %v", err)
		}
		_ = respNoHdr.Body.Close()
		if respNoHdr.StatusCode != http.StatusFound {
			t.Fatalf("GET / without header status = %d, want 302", respNoHdr.StatusCode)
		}

		// With Tailscale-User-Login header, Web UI routes and /ui/events succeed.
		for _, path := range []string{"/", "/tickets/" + ticketID, "/surveys", "/sidings", "/external"} {
			req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
			req.Header.Set("Tailscale-User-Login", "alice@example.com")
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("Tailscale GET %s: %v", path, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("Tailscale GET %s status = %d, want 200", path, resp.StatusCode)
			}
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		reqSSE, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/ui/events", nil)
		reqSSE.Header.Set("Tailscale-User-Login", "alice@example.com")
		respSSE, err := client.Do(reqSSE)
		if err != nil {
			t.Fatalf("Tailscale GET /ui/events: %v", err)
		}
		_ = respSSE.Body.Close()
		if respSSE.StatusCode != http.StatusOK {
			t.Fatalf("Tailscale GET /ui/events status = %d, want 200", respSSE.StatusCode)
		}
	})

	t.Run("restricted by tailscale_allowed_users", func(t *testing.T) {
		ts, _, _ := newTestServerWithWebAuth(t, config.WebAuthConfig{
			Enabled:               true,
			TrustTailscaleHeader:  true,
			TailscaleAllowedUsers: []string{"alice@example.com"},
		}, false)
		client := noRedirectClient(ts.Client())

		// Disallowed user is rejected.
		reqBob, _ := http.NewRequest(http.MethodGet, ts.URL+"/", nil)
		reqBob.Header.Set("Tailscale-User-Login", "bob@example.com")
		respBob, err := client.Do(reqBob)
		if err != nil {
			t.Fatalf("GET / bob: %v", err)
		}
		_ = respBob.Body.Close()
		if respBob.StatusCode != http.StatusFound {
			t.Fatalf("GET / bob status = %d, want 302", respBob.StatusCode)
		}

		// Allowed user (case-insensitive) succeeds.
		reqAlice, _ := http.NewRequest(http.MethodGet, ts.URL+"/", nil)
		reqAlice.Header.Set("Tailscale-User-Login", "ALICE@example.com")
		respAlice, err := client.Do(reqAlice)
		if err != nil {
			t.Fatalf("GET / alice: %v", err)
		}
		_ = respAlice.Body.Close()
		if respAlice.StatusCode != http.StatusOK {
			t.Fatalf("GET / alice status = %d, want 200", respAlice.StatusCode)
		}
	})
}

func TestHostAllowlistHTTP(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	token := "fb_test_host_allowlist"
	cfg := &config.Config{
		BindAddr:     "127.0.0.1:8311",
		BindAddrs:    []string{"127.0.0.1:8311", "100.64.10.20:8311"},
		ClientURL:    "https://flapboard.tail123.ts.net",
		AllowedHosts: []string{"board.internal", "proxy.internal:8443"},
		StoreDir:     filepath.Join(dir, "store"),
		DBPath:       filepath.Join(dir, "flapboard.db"),
		Tokens:       []config.TokenEntry{{Name: "test", Value: token}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })

	srv, err := New(h, Options{WebDist: spaFixture, HeartbeatInterval: 5 * time.Second})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	sendWithHost := func(path, host, bearer string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Host = host
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("Do(%s, Host=%q): %v", path, host, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, string(body)
	}

	allowedHosts := []string{
		"localhost:8311",
		"127.0.0.1:8311",
		"[::1]:8311",
		"100.64.10.20:8311",
		"flapboard.tail123.ts.net",
		"board.internal",
		"board.internal:8080",
		"proxy.internal:8443",
	}
	for _, host := range allowedHosts {
		if code, body := sendWithHost("/v1/health", host, ""); code != http.StatusOK {
			t.Errorf("GET /v1/health Host=%q status=%d body=%s, want 200", host, code, body)
		}
		if code, body := sendWithHost("/", host, ""); code != http.StatusOK {
			t.Errorf("GET / Host=%q status=%d body=%s, want 200", host, code, body)
		}
		if code, body := sendWithHost("/v1/tickets", host, token); code != http.StatusOK {
			t.Errorf("GET /v1/tickets Host=%q status=%d body=%s, want 200", host, code, body)
		}
	}

	rejectedHosts := []string{
		"evil.com",
		"evil.com:8311",
		"localhost.evil.com",
		"proxy.internal",
		"proxy.internal:9999",
		"example.com",
	}
	for _, host := range rejectedHosts {
		for _, path := range []string{"/v1/health", "/", "/v1/tickets"} {
			bearer := ""
			if path == "/v1/tickets" {
				bearer = token
			}
			code, body := sendWithHost(path, host, bearer)
			if code != http.StatusForbidden {
				t.Errorf("GET %s Host=%q status=%d body=%s, want 403", path, host, code, body)
			}
			if !strings.Contains(body, "forbidden_host") {
				t.Errorf("GET %s Host=%q body=%q missing forbidden_host", path, host, body)
			}
		}
	}
}

func newScopedTestServer(t *testing.T, tokens []config.TokenEntry) (*httptest.Server, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   tokens,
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
	srv, err := New(h, Options{DisableWebUI: true, HeartbeatInterval: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, h
}

func TestScopedTokenSingleProject(t *testing.T) {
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

	// Unscoped admin token adopts alpha and beta and creates tickets in both.
	for _, slug := range []string{"alpha", "beta"} {
		code, body := doReq(t, client, "POST", ts.URL+"/v1/projects", adminTok, "human:admin", "", map[string]any{"slug": slug})
		if code != http.StatusCreated {
			t.Fatalf("adopt %s: status=%d body=%s", slug, code, body)
		}
	}
	code, body := doReq(t, client, "POST", ts.URL+"/v1/tickets", adminTok, "human:admin", "", map[string]any{
		"project": "beta",
		"kind":    "bug",
		"title":   "shared search keyword beta",
		"targets": []string{"alpha", "beta"},
	})
	if code != http.StatusCreated {
		t.Fatalf("admin create beta ticket: status=%d body=%s", code, body)
	}

	// Single-project token defaults actor and project when omitted.
	code, body = doReq(t, client, "POST", ts.URL+"/v1/tickets", alphaTok, "", "", map[string]any{
		"kind":  "task",
		"title": "shared search keyword alpha",
	})
	if code != http.StatusCreated {
		t.Fatalf("alpha default create: status=%d body=%s", code, body)
	}
	created := decodeJSONMap(t, body)
	if created["project"] != "alpha" {
		t.Fatalf("created project = %v, want alpha", created["project"])
	}
	if created["reporter"] != "project:alpha/agent" {
		t.Fatalf("created reporter = %v, want project:alpha/agent", created["reporter"])
	}

	// Cross-project or non-project X-Actor is rejected with 403.
	for _, badActor := range []string{"project:beta/agent", "human:alice"} {
		code, _ = doReq(t, client, "POST", ts.URL+"/v1/tickets", alphaTok, badActor, "", map[string]any{
			"project": "alpha",
			"kind":    "task",
			"title":   "should fail",
		})
		if code != http.StatusForbidden {
			t.Errorf("X-Actor=%q status=%d, want 403", badActor, code)
		}
	}

	// Cross-project write / move / query are rejected.
	code, _ = doReq(t, client, "POST", ts.URL+"/v1/tickets", alphaTok, "project:alpha/agent", "", map[string]any{
		"project": "beta",
		"kind":    "bug",
		"title":   "cross project write",
	})
	if code != http.StatusForbidden {
		t.Errorf("cross-project create status=%d, want 403", code)
	}
	code, _ = doReq(t, client, "POST", ts.URL+"/v1/tickets/ALPHA-1/move", alphaTok, "project:alpha/agent", "", map[string]any{
		"project": "beta",
	})
	if code != http.StatusForbidden {
		t.Errorf("cross-project move status=%d, want 403", code)
	}
	code, _ = doReq(t, client, "PATCH", ts.URL+"/v1/tickets/BETA-1", alphaTok, "project:alpha/agent", "", map[string]any{
		"status": "triaged",
	})
	if code != http.StatusNotFound {
		t.Errorf("cross-project patch status=%d, want 404", code)
	}
	code, _ = doReq(t, client, "POST", ts.URL+"/v1/tickets/BETA-1/comments", alphaTok, "project:alpha/agent", "", map[string]any{
		"body": "nope",
	})
	if code != http.StatusNotFound {
		t.Errorf("cross-project comment status=%d, want 404", code)
	}

	// List projects, tickets, and search are restricted to alpha.
	code, body = doReq(t, client, "GET", ts.URL+"/v1/projects", alphaTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/projects: status=%d body=%s", code, body)
	}
	projs := decodeJSONMap(t, body)["projects"].([]any)
	if len(projs) != 1 || projs[0].(map[string]any)["slug"] != "alpha" {
		t.Fatalf("scoped projects = %v, want only alpha", projs)
	}

	code, body = doReq(t, client, "GET", ts.URL+"/v1/tickets", alphaTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/tickets: status=%d body=%s", code, body)
	}
	tickets := decodeJSONMap(t, body)["tickets"].([]any)
	if len(tickets) != 1 || tickets[0].(map[string]any)["project"] != "alpha" {
		t.Fatalf("scoped tickets = %v, want only alpha", tickets)
	}

	code, _ = doReq(t, client, "GET", ts.URL+"/v1/tickets?project=beta", alphaTok, "", "", nil)
	if code != http.StatusForbidden {
		t.Errorf("GET /v1/tickets?project=beta status=%d, want 403", code)
	}

	// Attention: omitted ?for defaults to alpha; ?for=beta is 403.
	code, body = doReq(t, client, "GET", ts.URL+"/v1/attention", alphaTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention: status=%d body=%s", code, body)
	}
	code, _ = doReq(t, client, "GET", ts.URL+"/v1/attention?for=beta", alphaTok, "", "", nil)
	if code != http.StatusForbidden {
		t.Errorf("GET /v1/attention?for=beta status=%d, want 403", code)
	}

	// Watch / events: ?for=beta is 403; SSE replay only includes alpha events.
	code, _ = doReq(t, client, "GET", ts.URL+"/v1/events?for=beta", alphaTok, "", "", nil)
	if code != http.StatusForbidden {
		t.Errorf("GET /v1/events?for=beta status=%d, want 403", code)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/v1/events?since="+h.Epoch()+":0&watcher=human:admin", nil)
	req.Header.Set("Authorization", "Bearer "+alphaTok)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("SSE /v1/events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE /v1/events status=%d, want 200", resp.StatusCode)
	}
	sc := bufio.NewScanner(resp.Body)
	seenAlpha := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data: ") {
			var ev model.Event
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err == nil {
				if ev.Project != "alpha" {
					t.Fatalf("SSE leaked non-alpha event: %+v", ev)
				}
				seenAlpha = true
				break
			}
		}
	}
	if !seenAlpha {
		t.Fatal("expected at least one alpha event from SSE replay")
	}
}

func TestScopedTokenMultiProject(t *testing.T) {
	t.Parallel()
	const (
		adminTok = "fb_admin_multi"
		multiTok = "fb_multi_scoped"
	)
	ts, _ := newScopedTestServer(t, []config.TokenEntry{
		{Name: "admin", Value: adminTok},
		{Name: "ab-jail", Value: multiTok, Projects: []string{"alpha", "beta"}},
	})
	client := ts.Client()

	for _, slug := range []string{"alpha", "beta", "gamma"} {
		code, body := doReq(t, client, "POST", ts.URL+"/v1/projects", adminTok, "human:admin", "", map[string]any{"slug": slug})
		if code != http.StatusCreated {
			t.Fatalf("adopt %s: status=%d body=%s", slug, code, body)
		}
		code, body = doReq(t, client, "POST", ts.URL+"/v1/tickets", adminTok, "human:admin", "", map[string]any{
			"project": slug,
			"kind":    "bug",
			"title":   "ticket in " + slug,
		})
		if code != http.StatusCreated {
			t.Fatalf("create %s ticket: status=%d body=%s", slug, code, body)
		}
	}

	// Read endpoints work without X-Actor and only return alpha + beta.
	code, body := doReq(t, client, "GET", ts.URL+"/v1/tickets", multiTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/tickets: status=%d body=%s", code, body)
	}
	tickets := decodeJSONMap(t, body)["tickets"].([]any)
	if len(tickets) != 2 {
		t.Fatalf("len(tickets) = %d, want 2 (alpha + beta)", len(tickets))
	}
	for _, raw := range tickets {
		if p := raw.(map[string]any)["project"]; p != "alpha" && p != "beta" {
			t.Fatalf("unexpected project %v in multi-scoped list", p)
		}
	}

	// Gamma queries and item access are forbidden.
	code, _ = doReq(t, client, "GET", ts.URL+"/v1/tickets?project=gamma", multiTok, "", "", nil)
	if code != http.StatusForbidden {
		t.Errorf("GET /v1/tickets?project=gamma status=%d, want 403", code)
	}
	code, _ = doReq(t, client, "GET", ts.URL+"/v1/tickets/GAMMA-1", multiTok, "", "", nil)
	if code != http.StatusNotFound {
		t.Errorf("GET /v1/tickets/GAMMA-1 status=%d, want 404", code)
	}
	code, _ = doReq(t, client, "GET", ts.URL+"/v1/attention?for=gamma", multiTok, "", "", nil)
	if code != http.StatusForbidden {
		t.Errorf("GET /v1/attention?for=gamma status=%d, want 403", code)
	}

	// Write without X-Actor on multi-project token returns 400 missing_actor.
	code, _ = doReq(t, client, "POST", ts.URL+"/v1/tickets", multiTok, "", "", map[string]any{
		"project": "alpha",
		"kind":    "task",
		"title":   "missing actor",
	})
	if code != http.StatusBadRequest {
		t.Errorf("multi-project write without X-Actor status=%d, want 400", code)
	}

	// Write without project on multi-project token cannot fall back to inbox (403).
	code, _ = doReq(t, client, "POST", ts.URL+"/v1/tickets", multiTok, "project:alpha/agent", "", map[string]any{
		"kind":  "task",
		"title": "no project",
	})
	if code != http.StatusForbidden {
		t.Errorf("multi-project write without project status=%d, want 403", code)
	}

	// Write with X-Actor in bound set and target in bound set succeeds.
	code, _ = doReq(t, client, "POST", ts.URL+"/v1/tickets", multiTok, "project:alpha/agent", "", map[string]any{
		"project": "beta",
		"kind":    "task",
		"title":   "cross-bound write",
	})
	if code != http.StatusCreated {
		t.Errorf("multi-project write alpha->beta status=%d, want 201", code)
	}

	// Write with X-Actor outside bound set fails with 403.
	code, _ = doReq(t, client, "POST", ts.URL+"/v1/tickets", multiTok, "project:gamma/agent", "", map[string]any{
		"project": "alpha",
		"kind":    "task",
		"title":   "bad actor",
	})
	if code != http.StatusForbidden {
		t.Errorf("multi-project write with gamma actor status=%d, want 403", code)
	}

	// Move between bound projects (alpha -> beta) succeeds; out-of-scope source or target fails with 403.
	code, body = doReq(t, client, "POST", ts.URL+"/v1/tickets/ALPHA-1/move", multiTok, "project:alpha/agent", "", map[string]any{
		"project": "beta",
	})
	if code != http.StatusOK {
		t.Fatalf("multi-project move alpha->beta status=%d body=%s, want 200", code, body)
	}
	moved := decodeJSONMap(t, body)["ticket"].(map[string]any)
	if moved["project"] != "beta" {
		t.Errorf("moved ticket project = %v, want beta", moved["project"])
	}
	code, _ = doReq(t, client, "POST", ts.URL+"/v1/tickets/BETA-1/move", multiTok, "project:alpha/agent", "", map[string]any{
		"project": "gamma",
	})
	if code != http.StatusForbidden {
		t.Errorf("multi-project move beta->gamma status=%d, want 403", code)
	}
	code, _ = doReq(t, client, "POST", ts.URL+"/v1/tickets/GAMMA-1/move", multiTok, "project:alpha/agent", "", map[string]any{
		"project": "alpha",
	})
	if code != http.StatusForbidden {
		t.Errorf("multi-project move gamma->alpha status=%d, want 403", code)
	}
}

func TestScopedTokenAllowCrossProjectFile(t *testing.T) {
	t.Parallel()
	const (
		adminTok       = "fb_admin_cross"
		alphaCrossTok  = "fb_alpha_cross"
		alphaStrictTok = "fb_alpha_strict"
		multiCrossTok  = "fb_multi_cross"
	)
	ts, _ := newScopedTestServer(t, []config.TokenEntry{
		{Name: "admin", Value: adminTok},
		{Name: "alpha-cross", Value: alphaCrossTok, Project: "alpha", AllowCrossProjectFile: true},
		{Name: "alpha-strict", Value: alphaStrictTok, Project: "alpha"},
		{Name: "multi-cross", Value: multiCrossTok, Projects: []string{"alpha", "beta"}, AllowCrossProjectFile: true},
	})
	client := ts.Client()

	for _, slug := range []string{"alpha", "beta", "gamma"} {
		code, body := doReq(t, client, "POST", ts.URL+"/v1/projects", adminTok, "human:admin", "", map[string]any{"slug": slug})
		if code != http.StatusCreated {
			t.Fatalf("adopt %s: status=%d body=%s", slug, code, body)
		}
	}

	// Default (allow_cross_project_file: false) still rejects cross-project POST /v1/tickets.
	for _, payload := range []map[string]any{
		{"project": "beta", "kind": "bug", "title": "strict beta"},
		{"project": "inbox", "kind": "bug", "title": "strict inbox"},
		{"project": "git", "board_type": "external", "kind": "bug", "title": "strict siding"},
	} {
		code, _ := doReq(t, client, "POST", ts.URL+"/v1/tickets", alphaStrictTok, "project:alpha/agent", "", payload)
		if code != http.StatusForbidden {
			t.Errorf("strict token cross-project create %v status=%d, want 403", payload["project"], code)
		}
	}

	// Opted-in single-project token can file into adopted project, inbox, and siding.
	code, body := doReq(t, client, "POST", ts.URL+"/v1/tickets", alphaCrossTok, "project:alpha/agent", "", map[string]any{
		"project": "beta",
		"kind":    "bug",
		"title":   "cross filed beta ticket",
	})
	if code != http.StatusCreated {
		t.Fatalf("cross create beta: status=%d body=%s", code, body)
	}
	betaTicket := decodeJSONMap(t, body)
	if betaTicket["project"] != "beta" || betaTicket["reporter"] != "project:alpha/agent" {
		t.Fatalf("betaTicket = %v, want project=beta reporter=project:alpha/agent", betaTicket)
	}
	betaID := betaTicket["id"].(string)

	// Omitted X-Actor on single-project token still defaults to project:alpha/agent even for cross-project filing.
	code, body = doReq(t, client, "POST", ts.URL+"/v1/tickets", alphaCrossTok, "", "", map[string]any{
		"project": "inbox",
		"kind":    "idea",
		"title":   "cross filed inbox ticket",
	})
	if code != http.StatusCreated {
		t.Fatalf("cross create inbox: status=%d body=%s", code, body)
	}
	inboxTicket := decodeJSONMap(t, body)
	if inboxTicket["project"] != "inbox" || inboxTicket["reporter"] != "project:alpha/agent" {
		t.Fatalf("inboxTicket = %v, want project=inbox reporter=project:alpha/agent", inboxTicket)
	}

	code, body = doReq(t, client, "POST", ts.URL+"/v1/tickets", alphaCrossTok, "project:alpha/agent", "", map[string]any{
		"project":    "git",
		"board_type": "external",
		"kind":       "bug",
		"title":      "cross filed siding ticket",
	})
	if code != http.StatusCreated {
		t.Fatalf("cross create siding: status=%d body=%s", code, body)
	}
	sidingTicket := decodeJSONMap(t, body)
	if sidingTicket["project"] != "git" || sidingTicket["reporter"] != "project:alpha/agent" {
		t.Fatalf("sidingTicket = %v, want project=git reporter=project:alpha/agent", sidingTicket)
	}

	// Omitted project on single-project token still defaults to alpha.
	code, body = doReq(t, client, "POST", ts.URL+"/v1/tickets", alphaCrossTok, "", "", map[string]any{
		"kind":  "task",
		"title": "alpha local ticket",
	})
	if code != http.StatusCreated {
		t.Fatalf("alpha default create: status=%d body=%s", code, body)
	}
	alphaTicket := decodeJSONMap(t, body)
	if alphaTicket["project"] != "alpha" {
		t.Fatalf("alphaTicket project = %v, want alpha", alphaTicket["project"])
	}
	alphaID := alphaTicket["id"].(string)

	// Strict X-Actor enforcement still holds.
	for _, badActor := range []string{"project:beta/agent", "human:alice"} {
		code, _ = doReq(t, client, "POST", ts.URL+"/v1/tickets", alphaCrossTok, badActor, "", map[string]any{
			"project": "beta",
			"kind":    "bug",
			"title":   "spoofed actor",
		})
		if code != http.StatusForbidden {
			t.Errorf("X-Actor=%q status=%d, want 403", badActor, code)
		}
	}

	// Strict read/list/search/show/watch/attention/update/move/comment/adopt isolation holds.
	if code, _ := doReq(t, client, "GET", ts.URL+"/v1/tickets/"+betaID, alphaCrossTok, "", "", nil); code != http.StatusNotFound {
		t.Errorf("GET foreign ticket status=%d, want 404", code)
	}
	if code, _ := doReq(t, client, "GET", ts.URL+"/v1/tickets?project=beta", alphaCrossTok, "", "", nil); code != http.StatusForbidden {
		t.Errorf("GET /v1/tickets?project=beta status=%d, want 403", code)
	}
	if code, _ := doReq(t, client, "GET", ts.URL+"/v1/search?q=cross&project=beta", alphaCrossTok, "", "", nil); code != http.StatusForbidden {
		t.Errorf("GET /v1/search?project=beta status=%d, want 403", code)
	}
	if code, _ := doReq(t, client, "GET", ts.URL+"/v1/attention?for=beta", alphaCrossTok, "", "", nil); code != http.StatusForbidden {
		t.Errorf("GET /v1/attention?for=beta status=%d, want 403", code)
	}
	if code, _ := doReq(t, client, "GET", ts.URL+"/v1/events?project=beta", alphaCrossTok, "", "", nil); code != http.StatusForbidden {
		t.Errorf("GET /v1/events?project=beta status=%d, want 403", code)
	}
	if code, _ := doReq(t, client, "PATCH", ts.URL+"/v1/tickets/"+betaID, alphaCrossTok, "project:alpha/agent", "", map[string]any{"status": "triaged"}); code != http.StatusNotFound {
		t.Errorf("PATCH foreign ticket status=%d, want 404", code)
	}
	if code, _ := doReq(t, client, "POST", ts.URL+"/v1/tickets/"+betaID+"/comments", alphaCrossTok, "project:alpha/agent", "", map[string]any{"body": "nope"}); code != http.StatusNotFound {
		t.Errorf("POST foreign comment status=%d, want 404", code)
	}
	if code, _ := doReq(t, client, "POST", ts.URL+"/v1/tickets/"+alphaID+"/move", alphaCrossTok, "project:alpha/agent", "", map[string]any{"project": "beta"}); code != http.StatusForbidden {
		t.Errorf("move alpha->beta status=%d, want 403", code)
	}
	if code, _ := doReq(t, client, "POST", ts.URL+"/v1/projects", alphaCrossTok, "project:alpha/agent", "", map[string]any{"slug": "delta"}); code != http.StatusForbidden {
		t.Errorf("adopt foreign project status=%d, want 403", code)
	}
	code, body = doReq(t, client, "GET", ts.URL+"/v1/tickets", alphaCrossTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/tickets status=%d body=%s", code, body)
	}
	listed := decodeJSONMap(t, body)["tickets"].([]any)
	if len(listed) != 1 || listed[0].(map[string]any)["project"] != "alpha" {
		t.Fatalf("GET /v1/tickets = %v, want only alpha ticket", listed)
	}

	// Multi-project token with allow_cross_project_file: true can file into gamma and inbox,
	// while still enforcing X-Actor and read isolation.
	code, body = doReq(t, client, "POST", ts.URL+"/v1/tickets", multiCrossTok, "project:alpha/agent", "", map[string]any{
		"project": "gamma",
		"kind":    "bug",
		"title":   "multi cross gamma",
	})
	if code != http.StatusCreated {
		t.Fatalf("multi cross create gamma: status=%d body=%s", code, body)
	}
	gammaID := decodeJSONMap(t, body)["id"].(string)

	code, body = doReq(t, client, "POST", ts.URL+"/v1/tickets", multiCrossTok, "project:beta/agent", "", map[string]any{
		"kind":  "idea",
		"title": "multi cross omitted project goes to inbox",
	})
	if code != http.StatusCreated {
		t.Fatalf("multi cross create omitted project: status=%d body=%s", code, body)
	}
	if got := decodeJSONMap(t, body)["project"]; got != "inbox" {
		t.Fatalf("multi cross omitted project = %v, want inbox", got)
	}

	if code, _ := doReq(t, client, "POST", ts.URL+"/v1/tickets", multiCrossTok, "project:gamma/agent", "", map[string]any{
		"project": "gamma",
		"kind":    "bug",
		"title":   "bad actor",
	}); code != http.StatusForbidden {
		t.Errorf("multi cross bad actor status=%d, want 403", code)
	}
	if code, _ := doReq(t, client, "GET", ts.URL+"/v1/tickets/"+gammaID, multiCrossTok, "", "", nil); code != http.StatusNotFound {
		t.Errorf("GET foreign gamma ticket with multi token status=%d, want 404", code)
	}
}

func TestScopedTokenAllowCrossProjectFileRespectsAllowProjects(t *testing.T) {
	t.Parallel()
	const (
		adminTok      = "fb_admin_allow"
		alphaCrossTok = "fb_alpha_allow"
	)
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir:      filepath.Join(dir, "store"),
		DBPath:        filepath.Join(dir, "flapboard.db"),
		AllowProjects: []string{"alpha", "beta"},
		Tokens: []config.TokenEntry{
			{Name: "admin", Value: adminTok},
			{Name: "alpha-cross", Value: alphaCrossTok, Project: "alpha", AllowCrossProjectFile: true},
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
	srv, err := New(h, Options{DisableWebUI: true})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	client := ts.Client()

	for _, slug := range []string{"alpha", "beta"} {
		if code, body := doReq(t, client, "POST", ts.URL+"/v1/projects", adminTok, "human:admin", "", map[string]any{"slug": slug}); code != http.StatusCreated {
			t.Fatalf("adopt %s: status=%d body=%s", slug, code, body)
		}
	}

	// Project in allow_projects succeeds.
	if code, body := doReq(t, client, "POST", ts.URL+"/v1/tickets", alphaCrossTok, "project:alpha/agent", "", map[string]any{
		"project": "beta",
		"kind":    "bug",
		"title":   "allowed cross project",
	}); code != http.StatusCreated {
		t.Fatalf("allowed cross project status=%d body=%s", code, body)
	}

	// Project outside allow_projects is still rejected by ValidateProject.
	if code, _ := doReq(t, client, "POST", ts.URL+"/v1/tickets", alphaCrossTok, "project:alpha/agent", "", map[string]any{
		"project": "gamma",
		"kind":    "bug",
		"title":   "disallowed cross project",
	}); code != http.StatusBadRequest {
		t.Errorf("disallowed cross project status=%d, want 400", code)
	}
}

type mockGHRunner struct {
	fn func(ctx context.Context, args ...string) ([]byte, error)
}

func (m mockGHRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	return m.fn(ctx, args...)
}

func TestServerCommentVisibilityAndOutbox(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   []config.TokenEntry{{Name: "test", Value: "test-tok"}},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
		Slug:  "flap",
		Actor: "human",
	}); err != nil {
		t.Fatal(err)
	}

	localTk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "flap",
		Kind:    "bug",
		Title:   "Local ticket",
		Actor:   "human",
	})
	if err != nil {
		t.Fatal(err)
	}

	ghTk, err := st.CreateTicket(model.Ticket{
		Project:  "flap",
		Kind:     "bug",
		Title:    "GitHub synced bug",
		Status:   "open",
		Priority: "normal",
		Reporter: "github:octocat",
		ExternalRef: &model.ExternalRef{
			Adapter: ghsync.Adapter,
			Key:     "acme/flap#42",
			Kind:    "issue",
			URL:     "https://github.com/acme/flap/issues/42",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := idx.UpsertTicketAndEvent(ghTk, model.Event{
		Type:      "ticket.created",
		Project:   ghTk.Project,
		TicketID:  ghTk.ID,
		DisplayID: ghTk.DisplayID(),
		Status:    ghTk.Status,
		Kind:      ghTk.Kind,
		Actor:     "github-sync",
	}, ""); err != nil {
		t.Fatal(err)
	}

	var ghCalls [][]string
	var ghErr error
	var ghOut string
	pub := &ghsync.Publisher{
		Runner: mockGHRunner{
			fn: func(ctx context.Context, args ...string) ([]byte, error) {
				ghCalls = append(ghCalls, args)
				if ghErr != nil {
					return nil, ghErr
				}
				return []byte(ghOut), nil
			},
		},
	}
	h.SetCommentPublisher(hub.PublishCommentFunc(func(ctx context.Context, ref model.ExternalRef, body string) (hub.ExternalPublishResult, error) {
		res, err := pub.PublishComment(ctx, ref, body)
		if err != nil {
			return hub.ExternalPublishResult{}, err
		}
		return hub.ExternalPublishResult{
			ExternalID:  res.ExternalID,
			ExternalURL: res.ExternalURL,
		}, nil
	}))

	srv, err := New(h, Options{TrustActorHeader: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Disable automatic redirect following so we can assert 303 See Other (and carry human session cookie for /ui/outbox/*).
	noRedirectClient := mintHumanSessionClient(t, ts, srv)

	// 1. Default visibility is internal (even on GitHub tickets).
	code, body := doReq(t, noRedirectClient, "POST", ts.URL+"/v1/tickets/"+ghTk.ID+"/comments", "test-tok", "project:flap/agent", "", map[string]any{
		"body": "Internal triage note",
	})
	if code != http.StatusCreated {
		t.Fatalf("default comment status=%d body=%s, want 201", code, body)
	}
	var cInternal model.Comment
	if err := json.Unmarshal(body, &cInternal); err != nil {
		t.Fatal(err)
	}
	if cInternal.EffectiveVisibility() != model.VisibilityInternal {
		t.Errorf("default visibility=%q, want internal", cInternal.Visibility)
	}

	// 2. Public visibility on non-GitHub ticket returns HTTP 400.
	code, body = doReq(t, noRedirectClient, "POST", ts.URL+"/v1/tickets/"+localTk.ID+"/comments", "test-tok", "project:flap/agent", "", map[string]any{
		"body":       "Should fail",
		"visibility": "public",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("public comment on local ticket status=%d body=%s, want 400", code, body)
	}

	// 3. Public visibility on GitHub ticket queues pending_approval.
	code, body = doReq(t, noRedirectClient, "POST", ts.URL+"/v1/tickets/"+ghTk.ID+"/comments", "test-tok", "project:flap/agent", "", map[string]any{
		"body":       "Draft public reply 1",
		"visibility": "public",
	})
	if code != http.StatusCreated {
		t.Fatalf("public comment 1 status=%d body=%s, want 201", code, body)
	}
	var c1 model.Comment
	if err := json.Unmarshal(body, &c1); err != nil {
		t.Fatal(err)
	}
	if c1.Visibility != model.VisibilityPublic || c1.ExternalState != model.ExternalStatePendingApproval {
		t.Fatalf("c1 visibility/state = %q/%q, want public/pending_approval", c1.Visibility, c1.ExternalState)
	}

	// Add two more pending comments for Edit & Post and Reject tests.
	code, body = doReq(t, noRedirectClient, "POST", ts.URL+"/v1/tickets/"+ghTk.ID+"/comments", "test-tok", "project:flap/agent", "", map[string]any{
		"body":       "Draft public reply 2",
		"visibility": "public",
	})
	if code != http.StatusCreated {
		t.Fatalf("public comment 2 status=%d body=%s, want 201", code, body)
	}
	var c2 model.Comment
	_ = json.Unmarshal(body, &c2)

	code, body = doReq(t, noRedirectClient, "POST", ts.URL+"/v1/tickets/"+ghTk.ID+"/comments", "test-tok", "project:flap/agent", "", map[string]any{
		"body":       "Draft public reply 3",
		"visibility": "public",
	})
	if code != http.StatusCreated {
		t.Fatalf("public comment 3 status=%d body=%s, want 201", code, body)
	}
	var c3 model.Comment
	_ = json.Unmarshal(body, &c3)

	// 4. GET /v1/ui/outbox lists all 3 pending public comments, and /v1/ui/tickets/{id} shows inline controls.
	code, outboxBody := doReq(t, noRedirectClient, "GET", ts.URL+"/v1/ui/outbox", "", "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/ui/outbox status=%d, want 200", code)
	}
	var outboxView web.OutboxData
	if err := json.Unmarshal(outboxBody, &outboxView); err != nil {
		t.Fatalf("decode /v1/ui/outbox: %v", err)
	}
	bodies, keys := map[string]bool{}, map[string]bool{}
	for _, it := range outboxView.Items {
		bodies[it.Comment.Body] = true
		keys[it.ExternalKey] = true
	}
	for _, want := range []string{"Draft public reply 1", "Draft public reply 2", "Draft public reply 3"} {
		if !bodies[want] {
			t.Errorf("GET /v1/ui/outbox Items missing comment body %q", want)
		}
	}
	if !keys["acme/flap#42"] {
		t.Errorf("GET /v1/ui/outbox Items missing ExternalKey acme/flap#42")
	}
	code, ticketBody := doReq(t, noRedirectClient, "GET", ts.URL+"/v1/ui/tickets/"+ghTk.DisplayID(), "", "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/ui/tickets/%s status=%d, want 200", ghTk.DisplayID(), code)
	}
	var ticketPage web.TicketPageData
	if err := json.Unmarshal(ticketBody, &ticketPage); err != nil {
		t.Fatalf("decode /v1/ui/tickets/%s: %v", ghTk.DisplayID(), err)
	}
	c1Node := findRenderedCommentNode(ticketPage.CommentTree, c1.ID)
	if c1Node == nil {
		t.Errorf("GET /v1/ui/tickets/%s CommentTree missing pending comment %s", ghTk.DisplayID(), c1.ID)
	} else if !c1Node.IsOutboxActionable {
		t.Errorf("GET /v1/ui/tickets/%s CommentTree node %s IsOutboxActionable = false, want true (inline approval)", ghTk.DisplayID(), c1.ID)
	}

	// 5. Approve & Post c1 via mocked gh runner -> 303 See Other, canonical Markdown + SQLite updated.
	ghOut = "https://github.com/acme/flap/issues/42#issuecomment-999111\n"
	resp, err := noRedirectClient.PostForm(ts.URL+"/ui/outbox/"+ghTk.DisplayID()+"/"+c1.ID+"/approve", url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/outbox" {
		t.Fatalf("approve c1 status=%d location=%q, want 303 /outbox", resp.StatusCode, resp.Header.Get("Location"))
	}
	if len(ghCalls) != 1 {
		t.Fatalf("ghCalls len=%d, want 1", len(ghCalls))
	}

	// Verify canonical Markdown persistence of external_id, external_url, approved_by.
	bundles, err := st.LoadAll()
	if err != nil {
		t.Fatal(err)
	}
	var diskC1 model.Comment
	for _, b := range bundles {
		if b.Ticket.ID == ghTk.ID {
			for _, c := range b.Comments {
				if c.ID == c1.ID {
					diskC1 = c
				}
			}
		}
	}
	if diskC1.ExternalState != model.ExternalStatePublished ||
		diskC1.ExternalID != "999111" ||
		diskC1.ExternalURL != "https://github.com/acme/flap/issues/42#issuecomment-999111" ||
		diskC1.ApprovedBy != "human" {
		t.Fatalf("canonical Markdown c1 = %+v", diskC1)
	}

	// 6. Double-approve conflict returns 409 Conflict.
	resp, err = noRedirectClient.PostForm(ts.URL+"/ui/outbox/"+ghTk.DisplayID()+"/"+c1.ID+"/approve", url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("double-approve c1 status=%d, want 409", resp.StatusCode)
	}

	// 7. Edit & Post c2 with custom body + redirect=/tickets/<id>.
	ghOut = "https://github.com/acme/flap/issues/42#issuecomment-999222\n"
	resp, err = noRedirectClient.PostForm(ts.URL+"/ui/outbox/"+ghTk.DisplayID()+"/"+c2.ID+"/approve", url.Values{
		"body":     {"Edited public reply 2"},
		"redirect": {"/tickets/" + ghTk.DisplayID()},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/tickets/"+ghTk.DisplayID() {
		t.Fatalf("edit & post c2 status=%d location=%q, want 303 /tickets/%s", resp.StatusCode, resp.Header.Get("Location"), ghTk.DisplayID())
	}
	idxC2, err := idx.GetComment(ghTk.ID, c2.ID)
	if err != nil {
		t.Fatal(err)
	}
	if idxC2.Body != "Edited public reply 2" || idxC2.ExternalState != model.ExternalStatePublished || idxC2.ExternalID != "999222" {
		t.Fatalf("SQLite c2 after edit&post = %+v", idxC2)
	}

	// 8. Reject c3 -> 303 See Other, converts to internal/rejected without deleting body.
	resp, err = noRedirectClient.PostForm(ts.URL+"/ui/outbox/"+ghTk.DisplayID()+"/"+c3.ID+"/reject", url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("reject c3 status=%d, want 303", resp.StatusCode)
	}
	idxC3, err := idx.GetComment(ghTk.ID, c3.ID)
	if err != nil {
		t.Fatal(err)
	}
	if idxC3.Visibility != model.VisibilityInternal || idxC3.ExternalState != model.ExternalStateRejected || idxC3.Body != "Draft public reply 3" {
		t.Fatalf("SQLite c3 after reject = %+v", idxC3)
	}
}

func TestServerOutboxReadOnlyEnforcement(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
		Slug:  "flap",
		Actor: "human",
	}); err != nil {
		t.Fatal(err)
	}

	ghTk, err := st.CreateTicket(model.Ticket{
		Project:  "flap",
		Kind:     "bug",
		Title:    "Read-only outbox ticket",
		Status:   "open",
		Priority: "normal",
		Reporter: "github:octocat",
		ExternalRef: &model.ExternalRef{
			Adapter: ghsync.Adapter,
			Key:     "acme/flap#7",
			Kind:    "issue",
			URL:     "https://github.com/acme/flap/issues/7",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := idx.UpsertTicketAndEvent(ghTk, model.Event{
		Type:      "ticket.created",
		Project:   ghTk.Project,
		TicketID:  ghTk.ID,
		DisplayID: ghTk.DisplayID(),
		Status:    ghTk.Status,
		Kind:      ghTk.Kind,
		Actor:     "github-sync",
	}, ""); err != nil {
		t.Fatal(err)
	}
	_, c1, _, err := h.AddComment(ghTk.ID, hub.AddCommentInput{
		Body:       "Pending in read-only",
		Visibility: model.VisibilityPublic,
		Actor:      "project:flap/agent",
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := h.ProposePRAction(context.Background(), hub.ProposePRActionInput{
		TicketID: ghTk.ID,
		Type:     model.PRActionReply,
		HeadSHA:  strings.Repeat("a", 40),
		Body:     "Pending PR reply in read-only",
		Actor:    "project:flap/agent",
	}); err != nil {
		t.Fatalf("ProposePRAction: %v", err)
	}

	srv, err := New(h, Options{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// POST /ui/outbox/.../approve and /reject return 403 Forbidden under --read-only.
	resp, err := http.PostForm(ts.URL+"/ui/outbox/"+ghTk.DisplayID()+"/"+c1.ID+"/approve", url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only approve status=%d, want 403", resp.StatusCode)
	}

	resp, err = http.PostForm(ts.URL+"/ui/outbox/"+ghTk.DisplayID()+"/"+c1.ID+"/reject", url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only reject status=%d, want 403", resp.StatusCode)
	}

	// GET /v1/ui/outbox and GET /v1/ui/tickets/{id} report read-only state on the page and its PR actions.
	code, outboxBody := doReq(t, ts.Client(), "GET", ts.URL+"/v1/ui/outbox", "", "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/ui/outbox read-only status=%d, want 200", code)
	}
	var outboxView web.OutboxData
	if err := json.Unmarshal(outboxBody, &outboxView); err != nil {
		t.Fatalf("decode /v1/ui/outbox: %v", err)
	}
	if !outboxView.ReadOnly {
		t.Error("GET /v1/ui/outbox ReadOnly = false, want true")
	}
	if len(outboxView.PRActions) == 0 {
		t.Fatal("GET /v1/ui/outbox PRActions empty, want the pending PR action")
	}
	for _, a := range outboxView.PRActions {
		if !a.ReadOnly {
			t.Errorf("GET /v1/ui/outbox PRActions[%s].ReadOnly = false, want true", a.ID)
		}
	}

	code, ticketBody := doReq(t, ts.Client(), "GET", ts.URL+"/v1/ui/tickets/"+ghTk.DisplayID(), "", "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/ui/tickets read-only status=%d, want 200", code)
	}
	var ticketPage web.TicketPageData
	if err := json.Unmarshal(ticketBody, &ticketPage); err != nil {
		t.Fatalf("decode /v1/ui/tickets/%s: %v", ghTk.DisplayID(), err)
	}
	if !ticketPage.ReadOnly {
		t.Error("GET /v1/ui/tickets ReadOnly = false, want true")
	}
	if len(ticketPage.PRActions) == 0 {
		t.Fatal("GET /v1/ui/tickets PRActions empty, want the pending PR action")
	}
	for _, a := range ticketPage.PRActions {
		if !a.ReadOnly {
			t.Errorf("GET /v1/ui/tickets PRActions[%s].ReadOnly = false, want true", a.ID)
		}
	}
}

type fakeServerGHRunner struct {
	fn func(args ...string) ([]byte, error)
}

func (f fakeServerGHRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	return f.fn(args...)
}

func TestGitHubStatusAndUpstreamEndpoints(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	const tok = "test-upstream-tok"
	const scopedTok = "test-scoped-agent-tok"

	cfgYAML := "bind_addr: 127.0.0.1:8311\nstore_dir: " + storeDir + "\ndb_path: " + dbPath + "\ntokens:\n  - name: test\n    value: " + tok + "\n  - name: agent\n    value: " + scopedTok + "\n    projects:\n      - ext-lib\n"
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
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "managed-app", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "ext-lib", Type: model.BoardTypeExternal, Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	managedTk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "managed-app", Kind: "bug", Title: "Managed bug", Actor: "human"})
	if err != nil {
		t.Fatal(err)
	}
	sidingTk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "ext-lib", Kind: "bug", Title: "Siding bug", Body: "Repro details", Actor: "project:tillr/agent"})
	if err != nil {
		t.Fatal(err)
	}

	runner := fakeServerGHRunner{fn: func(args ...string) ([]byte, error) {
		switch {
		case len(args) == 1 && args[0] == "--version":
			return []byte("gh version 2.60.0\n"), nil
		case len(args) >= 2 && args[0] == "auth" && args[1] == "status":
			return []byte("github.com\n  Logged in to github.com account octocat (keyring)\n"), nil
		case len(args) >= 2 && args[0] == "issue" && args[1] == "create":
			return []byte("https://github.com/owner/ext-lib/issues/99\n"), nil
		default:
			return nil, io.EOF
		}
	}}
	pub := &ghsync.Publisher{Runner: runner}
	h.SetIssueCreator(hub.CreateIssueFunc(func(ctx context.Context, repo, title, body string) (hub.IssueResult, error) {
		res, err := pub.CreateIssue(ctx, repo, title, body)
		if err != nil {
			return hub.IssueResult{}, err
		}
		return hub.IssueResult{Number: res.Number, URL: res.URL, Key: res.Key}, nil
	}))

	// 1. Read-only server: GET /v1/github/status still runs read-only probes; mutations return 403.
	srvRO, err := New(h, Options{ReadOnly: true, DevMode: true, ConfigPath: cfgPath, GitHubRunner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srvRO.Close() }()
	tsRO := httptest.NewServer(srvRO.Handler())
	defer tsRO.Close()

	code, raw := doReq(t, tsRO.Client(), http.MethodGet, tsRO.URL+"/v1/github/status", tok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/github/status (read-only) = %d: %s", code, raw)
	}
	var roSt ghsync.GitHubStatus
	if err := json.Unmarshal(raw, &roSt); err != nil {
		t.Fatal(err)
	}
	if !roSt.GHInstalled || !roSt.GHAuthenticated || roSt.GHUser != "octocat" || !roSt.ReadOnly || roSt.Ready {
		t.Fatalf("roSt = %+v", roSt)
	}

	code, _ = doReq(t, tsRO.Client(), http.MethodPost, tsRO.URL+"/v1/tickets/"+sidingTk.ID+"/upstream", tok, "human:matt", "", map[string]any{"approved_by": "human:matt"})
	if code != http.StatusForbidden {
		t.Fatalf("read-only POST /upstream = %d, want 403", code)
	}
	roResp, err := tsRO.Client().PostForm(tsRO.URL+"/ui/github/enable", url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	_ = roResp.Body.Close()
	if roResp.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only POST /ui/github/enable = %d, want 403", roResp.StatusCode)
	}

	// 2. Read-write server.
	srv, err := New(h, Options{ConfigPath: cfgPath, GitHubRunner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	noRedirect := mintHumanSessionClient(t, ts, srv)

	// POST /v1/tickets/{id}/upstream rejects when github_upstream.enabled == false.
	code, _ = doReq(t, noRedirect, http.MethodPost, ts.URL+"/v1/tickets/"+sidingTk.ID+"/upstream", tok, "human:matt", "", map[string]any{"repo": "owner/ext-lib", "approved_by": "human:matt"})
	if code != http.StatusForbidden {
		t.Fatalf("disabled POST /upstream = %d, want 403", code)
	}

	// POST /ui/github/enable enables in config.yaml and updates in-memory server/hub config.
	enResp, err := noRedirect.PostForm(ts.URL+"/ui/github/enable", url.Values{"redirect": {"/sidings"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = enResp.Body.Close()
	if enResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /ui/github/enable status = %d, want 303", enResp.StatusCode)
	}
	code, raw = doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/github/status", tok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/github/status after enable = %d: %s", code, raw)
	}
	var rwSt ghsync.GitHubStatus
	if err := json.Unmarshal(raw, &rwSt); err != nil {
		t.Fatal(err)
	}
	if !rwSt.UpstreamEnabled || !rwSt.Ready {
		t.Fatalf("status after enable = %+v, want ready=true", rwSt)
	}

	// POST /ui/sidings/{slug}/repo persists repo to project.yaml.
	repoResp, err := noRedirect.PostForm(ts.URL+"/ui/sidings/ext-lib/repo", url.Values{"repo": {"owner/ext-lib"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = repoResp.Body.Close()
	if repoResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /ui/sidings/ext-lib/repo status = %d, want 303", repoResp.StatusCode)
	}
	proj, err := st.GetProject("ext-lib")
	if err != nil || proj.Repo != "owner/ext-lib" {
		t.Fatalf("siding proj after repo update = %+v, err=%v", proj, err)
	}

	// Reject agent actor on POST /v1/tickets/{id}/upstream (even if approved_by is spoofed in body).
	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+sidingTk.ID+"/upstream", tok, "project:ext-lib/agent", "", map[string]any{})
	if code != http.StatusForbidden {
		t.Fatalf("agent actor POST /upstream = %d, want 403", code)
	}
	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+sidingTk.ID+"/upstream", tok, "project:ext-lib/agent", "", map[string]any{"approved_by": "human:matt"})
	if code != http.StatusForbidden {
		t.Fatalf("agent actor with body approved_by POST /upstream = %d, want 403", code)
	}
	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+sidingTk.ID+"/upstream", scopedTok, "", "", map[string]any{"approved_by": "human:matt"})
	if code != http.StatusForbidden {
		t.Fatalf("project-scoped token with body approved_by POST /upstream = %d, want 403", code)
	}

	// Reject non-siding ticket.
	code, _ = doReq(t, noRedirect, http.MethodPost, ts.URL+"/v1/tickets/"+managedTk.ID+"/upstream", tok, "human:matt", "", map[string]any{"repo": "owner/ext-lib", "approved_by": "human:matt"})
	if code != http.StatusBadRequest {
		t.Fatalf("non-siding POST /upstream = %d, want 400", code)
	}

	// Success on siding ticket (uses project repo from project.yaml).
	code, raw = doReq(t, noRedirect, http.MethodPost, ts.URL+"/v1/tickets/"+sidingTk.ID+"/upstream", tok, "human:matt", "", map[string]any{"approved_by": "human:matt"})
	if code != http.StatusOK {
		t.Fatalf("success POST /upstream = %d: %s", code, raw)
	}
	var upOut struct {
		Ticket  model.Ticket  `json:"ticket"`
		Comment model.Comment `json:"comment"`
	}
	if err := json.Unmarshal(raw, &upOut); err != nil {
		t.Fatal(err)
	}
	if upOut.Ticket.Status != "upstreamed" || upOut.Ticket.ExternalRef == nil || upOut.Ticket.ExternalRef.Key != "owner/ext-lib#99" {
		t.Fatalf("upstreamed ticket = %+v", upOut.Ticket)
	}
	if upOut.Comment.Visibility != model.VisibilityPublic || upOut.Comment.ExternalState != model.ExternalStatePublished || upOut.Comment.ApprovedBy != "human:matt" {
		t.Fatalf("audit comment = %+v", upOut.Comment)
	}

	// Already-upstreamed conflict returns 409.
	code, _ = doReq(t, noRedirect, http.MethodPost, ts.URL+"/v1/tickets/"+sidingTk.ID+"/upstream", tok, "human:matt", "", map[string]any{"approved_by": "human:matt"})
	if code != http.StatusConflict {
		t.Fatalf("duplicate POST /upstream = %d, want 409", code)
	}
}

func TestWebUIUpstreamHappyPathAndEndToEndSubmission(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")

	cfgYAML := "bind_addr: 127.0.0.1:8311\nstore_dir: " + storeDir + "\ndb_path: " + dbPath + "\n"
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
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "ext-lib", Type: model.BoardTypeExternal, Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	sidingTk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "ext-lib",
		Kind:    "bug",
		Title:   "Crash on empty config",
		Body:    "Repro: run with empty config.",
		Actor:   "project:tillr/agent",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := h.AddComment(sidingTk.ID, hub.AddCommentInput{
		Actor:      "project:tillr/agent",
		Visibility: model.VisibilityInternal,
		Body:       "INTERNAL_AGENT_TRACE",
	}); err != nil {
		t.Fatal(err)
	}

	ghInstalled := false
	ghAuthed := false
	var createdRepo, createdTitle, createdBody string
	runner := fakeServerGHRunner{fn: func(args ...string) ([]byte, error) {
		switch {
		case len(args) == 1 && args[0] == "--version":
			if !ghInstalled {
				return nil, io.EOF
			}
			return []byte("gh version 2.60.0\n"), nil
		case len(args) >= 2 && args[0] == "auth" && args[1] == "status":
			if !ghAuthed {
				return nil, io.EOF
			}
			return []byte("github.com\n  Logged in to github.com account octocat (keyring)\n"), nil
		case len(args) >= 2 && args[0] == "issue" && args[1] == "create":
			for i := 0; i < len(args)-1; i++ {
				switch args[i] {
				case "--repo":
					createdRepo = args[i+1]
				case "--title":
					createdTitle = args[i+1]
				case "--body":
					createdBody = args[i+1]
				}
			}
			return []byte("https://github.com/owner/ext-lib/issues/77\n"), nil
		default:
			return nil, io.EOF
		}
	}}
	pub := &ghsync.Publisher{Runner: runner}
	h.SetIssueCreator(hub.CreateIssueFunc(func(ctx context.Context, repo, title, body string) (hub.IssueResult, error) {
		res, err := pub.CreateIssue(ctx, repo, title, body)
		if err != nil {
			return hub.IssueResult{}, err
		}
		return hub.IssueResult{Number: res.Number, URL: res.URL, Key: res.Key}, nil
	}))

	srv, err := New(h, Options{ConfigPath: cfgPath, GitHubRunner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Unlinked siding ticket: the view model marks it as a siding with no upstream link yet.
	ticketView := decodeJSONMap(t, getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/tickets/"+sidingTk.DisplayID(), ""))
	if ticketView["IsSidingTicket"] != true || ticketView["SidingRepo"] != "" {
		t.Fatalf("siding ticket view IsSidingTicket=%v SidingRepo=%v, want true and empty", ticketView["IsSidingTicket"], ticketView["SidingRepo"])
	}
	if ticketView["ShowFileOnGitHubPanel"] != true {
		t.Fatalf("siding ticket view ShowFileOnGitHubPanel = %v, want true", ticketView["ShowFileOnGitHubPanel"])
	}

	// The sidings view model carries the GitHub status and the sidings still missing a repo.
	sidingView := func() map[string]any {
		t.Helper()
		gh, _ := decodeJSONMap(t, getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/sidings", ""))["GitHubStatus"].(map[string]any)
		return gh
	}
	// Rung 1: gh missing -> gh_installed is false, and ext-lib is listed as missing its repo.
	rung1 := decodeJSONMap(t, getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/sidings", ""))
	if gh, _ := rung1["GitHubStatus"].(map[string]any); gh["gh_installed"] != false {
		t.Fatalf("rung 1 gh_installed = %v, want false", gh["gh_installed"])
	}
	missing, _ := rung1["MissingRepoSidings"].([]any)
	foundExt := false
	for _, m := range missing {
		if mm, _ := m.(map[string]any); mm["slug"] == "ext-lib" {
			foundExt = true
		}
	}
	if !foundExt {
		t.Fatalf("rung 1 MissingRepoSidings = %v, want ext-lib", missing)
	}
	if fb, _ := rung1["FallbackIssueURL"].(string); fb != "" {
		t.Fatalf("rung 1 FallbackIssueURL = %q, want empty (no siding repo, so the fallback link is disabled)", fb)
	}

	// Rung 2: gh installed, not authenticated.
	ghInstalled = true
	if gh := sidingView(); gh["gh_installed"] != true || gh["gh_authenticated"] != false {
		t.Fatalf("rung 2 status = %v, want installed and unauthenticated", gh)
	}

	// Rung 3: gh authenticated, github_upstream.enabled == false.
	ghAuthed = true
	if gh := sidingView(); gh["gh_authenticated"] != true || gh["upstream_enabled"] != false {
		t.Fatalf("rung 3 status = %v, want authenticated and upstream disabled", gh)
	}

	// Read-only server on Rung 3 & Rung 4 disables mutations.
	srvRO, err := New(h, Options{ReadOnly: true, ConfigPath: cfgPath, GitHubRunner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srvRO.Close() }()
	tsRO := httptest.NewServer(srvRO.Handler())
	defer tsRO.Close()

	roView := decodeJSONMap(t, getUIRaw(t, tsRO.Client(), tsRO.URL+"/v1/ui/tickets/"+sidingTk.DisplayID(), ""))
	if roView["ReadOnly"] != true {
		t.Fatalf("read-only ticket view ReadOnly = %v, want true", roView["ReadOnly"])
	}
	if roView["ShowFileOnGitHubPanel"] != true {
		t.Fatalf("read-only ticket view ShowFileOnGitHubPanel = %v, want true", roView["ShowFileOnGitHubPanel"])
	}

	// Enable github_upstream via UI form.
	noRedirect := mintHumanSessionClient(t, ts, srv)
	enResp, err := noRedirect.PostForm(ts.URL+"/ui/github/enable", url.Values{"redirect": {"/sidings"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = enResp.Body.Close()
	if enResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /ui/github/enable = %d, want 303", enResp.StatusCode)
	}

	// Rung 4: ready == true, but siding missing repo.
	rung4 := decodeJSONMap(t, getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/sidings", ""))
	if gh, _ := rung4["GitHubStatus"].(map[string]any); gh["ready"] != true {
		t.Fatalf("rung 4 ready = %v, want true", gh["ready"])
	}
	rung4Missing, _ := rung4["MissingRepoSidings"].([]any)
	rung4Found := false
	for _, m := range rung4Missing {
		if mm, _ := m.(map[string]any); mm["slug"] == "ext-lib" {
			rung4Found = true
		}
	}
	if !rung4Found {
		t.Fatalf("rung 4 MissingRepoSidings = %v, want ext-lib", rung4Missing)
	}

	// Set siding repo via UI form.
	repoResp, err := noRedirect.PostForm(ts.URL+"/ui/sidings/ext-lib/repo", url.Values{"repo": {"owner/ext-lib"}, "redirect": {"/tickets/" + sidingTk.DisplayID()}})
	if err != nil {
		t.Fatal(err)
	}
	_ = repoResp.Body.Close()
	if repoResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /ui/sidings/ext-lib/repo = %d, want 303", repoResp.StatusCode)
	}

	// The ticket view now carries the repo, and the upstream preview excludes internal comments.
	revView := decodeJSONMap(t, getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/tickets/"+sidingTk.DisplayID(), ""))
	if revView["SidingRepo"] != "owner/ext-lib" {
		t.Fatalf("SidingRepo = %v, want owner/ext-lib", revView["SidingRepo"])
	}
	if revView["CanReviewUpstream"] != true {
		t.Fatalf("CanReviewUpstream = %v, want true (Create via gh offered)", revView["CanReviewUpstream"])
	}
	preview, _ := revView["UpstreamBody"].(string)
	if strings.Contains(preview, "INTERNAL_AGENT_TRACE") {
		t.Fatalf("preview body unexpectedly includes internal comment: %s", preview)
	}
	if !strings.Contains(preview, "Repro: run with empty config.") {
		t.Fatalf("preview body missing ticket body: %s", preview)
	}

	// Read-only server disables Create via gh: the view reports ReadOnly.
	roRevView := decodeJSONMap(t, getUIRaw(t, tsRO.Client(), tsRO.URL+"/v1/ui/tickets/"+sidingTk.DisplayID(), ""))
	if roRevView["ReadOnly"] != true {
		t.Fatalf("read-only ticket view ReadOnly = %v, want true", roRevView["ReadOnly"])
	}

	// End-to-end UI form submission to POST /v1/tickets/{id}/upstream.
	subResp, err := noRedirect.PostForm(ts.URL+"/v1/tickets/"+sidingTk.DisplayID()+"/upstream", url.Values{
		"repo":        {"owner/ext-lib"},
		"title":       {"Edited title: Crash on empty config"},
		"body":        {"Edited body without internal notes"},
		"approved_by": {"human"},
		"redirect":    {"/tickets/" + sidingTk.DisplayID()},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = subResp.Body.Close()
	if subResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("form POST /v1/tickets/{id}/upstream = %d, want 303", subResp.StatusCode)
	}
	if createdRepo != "owner/ext-lib" || createdTitle != "Edited title: Crash on empty config" || createdBody != "Edited body without internal notes" {
		t.Fatalf("gh issue create args = (%q, %q, %q)", createdRepo, createdTitle, createdBody)
	}

	// Post-submission ticket view carries the GitHub issue link and the sync tip facts.
	afterRaw := getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/tickets/"+sidingTk.DisplayID(), "")
	if !strings.Contains(string(afterRaw), `https://github.com/owner/ext-lib/issues/77`) {
		t.Fatalf("post-submission ticket view missing issue URL")
	}
	afterView := decodeJSONMap(t, afterRaw)
	if tk, _ := afterView["Ticket"].(map[string]any); tk == nil {
		t.Fatalf("post-submission view has no Ticket")
	} else if ref, _ := tk["external_ref"].(map[string]any); ref == nil || ref["key"] != "owner/ext-lib#77" || ref["url"] != "https://github.com/owner/ext-lib/issues/77" {
		t.Fatalf("post-submission Ticket.external_ref = %v, want key owner/ext-lib#77 and issue URL", tk["external_ref"])
	}
	if afterView["ShowUpstreamSyncTip"] != true {
		t.Fatalf("post-submission ShowUpstreamSyncTip = %v, want true", afterView["ShowUpstreamSyncTip"])
	}
	if afterView["CanReviewUpstream"] != false {
		t.Fatalf("post-submission CanReviewUpstream = %v, want false (review form gone)", afterView["CanReviewUpstream"])
	}
}

func TestWebUISendFeedbackAndSelfFeedbackIsolation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	storeDir := filepath.Join(dir, "store")
	dbPath := filepath.Join(dir, "flapboard.db")
	cfgYAML := "bind_addr: 127.0.0.1:0\nstore_dir: " + storeDir + "\ndb_path: " + dbPath + "\n"
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}

	st, err := store.NewMarkdownStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(dbPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatal(err)
	}

	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	// Adopt a managed "flapboard" project to verify isolation from "flapboard-feedback" siding.
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
		Slug:        "flapboard",
		DisplayName: "Flapboard Managed",
		Type:        model.BoardTypeManaged,
		Actor:       "human",
	}); err != nil {
		t.Fatal(err)
	}
	managedTk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "flapboard",
		Kind:    "task",
		Title:   "Internal managed task",
		Actor:   "human",
	})
	if err != nil {
		t.Fatal(err)
	}

	var createdRepo, createdTitle, createdBody string
	runner := fakeServerGHRunner{
		fn: func(args ...string) ([]byte, error) {
			switch {
			case len(args) == 1 && args[0] == "--version":
				return []byte("gh version 2.60.0\n"), nil
			case len(args) >= 2 && args[0] == "auth" && args[1] == "status":
				return []byte("Logged in to github.com account octocat (keyring)\n"), nil
			case len(args) >= 2 && args[0] == "issue" && args[1] == "create":
				for i := 0; i < len(args)-1; i++ {
					switch args[i] {
					case "--repo":
						createdRepo = args[i+1]
					case "--title":
						createdTitle = args[i+1]
					case "--body":
						createdBody = args[i+1]
					}
				}
				return []byte("https://github.com/mschulkind-oss/flapboard/issues/321\n"), nil
			default:
				return nil, io.EOF
			}
		},
	}
	pub := &ghsync.Publisher{Runner: runner}
	h.SetIssueCreator(hub.CreateIssueFunc(func(ctx context.Context, repo, title, body string) (hub.IssueResult, error) {
		res, err := pub.CreateIssue(ctx, repo, title, body)
		if err != nil {
			return hub.IssueResult{}, err
		}
		return hub.IssueResult{Number: res.Number, URL: res.URL, Key: res.Key}, nil
	}))

	srv, err := New(h, Options{
		ConfigPath:   cfgPath,
		GitHubRunner: runner,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	getUI := func(path string, out any) {
		t.Helper()
		resp, err := ts.Client().Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			t.Fatalf("GET %s = %d: %s", path, resp.StatusCode, string(b))
		}
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			t.Fatalf("decode GET %s: %v", path, err)
		}
	}

	// 1. /v1/ui/feedback when ready == false: target repo and fallback issue URL, no submit composer.
	var unreadyView web.FeedbackData
	getUI("/v1/ui/feedback", &unreadyView)
	if unreadyView.TargetRepo != "mschulkind-oss/flapboard" {
		t.Fatalf("unready /v1/ui/feedback TargetRepo = %q, want mschulkind-oss/flapboard", unreadyView.TargetRepo)
	}
	if unreadyView.GitHubStatus == nil || unreadyView.GitHubStatus.Ready {
		t.Fatalf("unready /v1/ui/feedback GitHubStatus = %+v, want not ready", unreadyView.GitHubStatus)
	}
	if unreadyView.FallbackIssueURL != "https://github.com/mschulkind-oss/flapboard/issues/new" {
		t.Fatalf("unready /v1/ui/feedback FallbackIssueURL = %q", unreadyView.FallbackIssueURL)
	}

	// 3. Enable github_upstream via UI form -> GET /feedback shows ready == true composer.
	noRedirect := mintHumanSessionClient(t, ts, srv)
	enResp, err := noRedirect.PostForm(ts.URL+"/ui/github/enable", url.Values{"redirect": {"/feedback"}})
	if err != nil {
		t.Fatal(err)
	}
	_ = enResp.Body.Close()
	if enResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /ui/github/enable = %d, want 303", enResp.StatusCode)
	}

	// 2. Enabling upstream makes the feedback view ready.
	var readyView web.FeedbackData
	getUI("/v1/ui/feedback", &readyView)
	if readyView.GitHubStatus == nil || !readyView.GitHubStatus.Ready {
		t.Fatalf("ready /v1/ui/feedback GitHubStatus = %+v, want ready", readyView.GitHubStatus)
	}

	// 4. Submit feedback via POST /ui/feedback -> files in flapboard-feedback siding & upstreams in one click.
	subResp, err := noRedirect.PostForm(ts.URL+"/ui/feedback", url.Values{
		"title":       {"Feedback: improve /feedback"},
		"kind":        {"idea"},
		"body":        {"Works great from the concourse!"},
		"approved_by": {"human"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = subResp.Body.Close()
	if subResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /ui/feedback = %d, want 303", subResp.StatusCode)
	}
	loc := subResp.Header.Get("Location")
	if !strings.HasPrefix(loc, "/tickets/FLAPBOARD-FEEDBACK-") {
		t.Fatalf("redirect location = %q, want /tickets/FLAPBOARD-FEEDBACK-*", loc)
	}
	if createdRepo != "mschulkind-oss/flapboard" || createdTitle != "Feedback: improve /feedback" || createdBody != "Works great from the concourse!" {
		t.Fatalf("gh issue create args = (%q, %q, %q)", createdRepo, createdTitle, createdBody)
	}

	// Verify flapboard-feedback siding is isolated from adopted "flapboard" managed project.
	fbProj, err := st.GetProject("flapboard-feedback")
	if err != nil {
		t.Fatalf("GetProject(flapboard-feedback): %v", err)
	}
	if fbProj.EffectiveType() != model.BoardTypeExternal || fbProj.Repo != "mschulkind-oss/flapboard" {
		t.Fatalf("flapboard-feedback proj = %+v, want external with mschulkind-oss/flapboard", fbProj)
	}
	managedProj, err := st.GetProject("flapboard")
	if err != nil || managedProj.EffectiveType() != model.BoardTypeManaged {
		t.Fatalf("managed flapboard project was altered: %+v, err=%v", managedProj, err)
	}
	managedAfter, _, err := h.GetTicket(managedTk.ID, "")
	if err != nil || managedAfter.ExternalRef != nil || managedAfter.Project != "flapboard" {
		t.Fatalf("managed ticket altered: %+v, err=%v", managedAfter, err)
	}

	// 5. allow_self_feedback: false disables /ui/feedback and hides Approve & Submit on /feedback.
	f := false
	h.SetConfig(&config.Config{
		BindAddr: "127.0.0.1:0",
		StoreDir: storeDir,
		DBPath:   dbPath,
		GitHubUpstream: config.GitHubUpstreamConfig{
			Enabled:           true,
			AllowSelfFeedback: &f,
		},
	})
	var disabledView web.FeedbackData
	getUI("/v1/ui/feedback", &disabledView)
	if disabledView.AllowSelfFeedback {
		t.Fatalf("allow_self_feedback=false /v1/ui/feedback AllowSelfFeedback = true, want false")
	}
	if disabledView.FallbackIssueURL == "" {
		t.Fatalf("allow_self_feedback=false /v1/ui/feedback should still offer GitHub browser fallback")
	}
	disResp, err := noRedirect.PostForm(ts.URL+"/ui/feedback", url.Values{
		"title": {"Should be rejected"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = disResp.Body.Close()
	if disResp.StatusCode != http.StatusForbidden {
		t.Fatalf("POST /ui/feedback with allow_self_feedback=false = %d, want 403", disResp.StatusCode)
	}
}

func TestAttentionAfterSeqEpochReset(t *testing.T) {
	t.Parallel()
	ts, token, h := newTestServer(t, false)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "tillr", Actor: "project:tillr/agent"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "tillr", Kind: "bug", Title: "pending", Actor: "project:other/agent"}); err != nil {
		t.Fatal(err)
	}
	head, _ := h.HeadSeq()
	get := func(after string) map[string]any {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/attention?for=tillr&after_seq="+after, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("status %d: %s", resp.StatusCode, raw)
		}
		return decodeJSONMap(t, raw)
	}
	n := func(m map[string]any) int { return len(m["items"].([]any)) }

	// Bare cursor beyond head: epoch reset, pending items kept; epoch is reported.
	m := get("145")
	if n(m) != 1 || m["epoch"] != h.Epoch() {
		t.Fatalf("bare 145: %v", m)
	}
	// Epoch mismatch: kept even when seq is within head.
	if m := get(fmt.Sprintf("old-epoch:%d", head)); n(m) != 1 {
		t.Fatalf("mismatch: %v", m)
	}
	// Matching epoch and seq at head: filtered as before.
	if m := get(fmt.Sprintf("%s:%d", h.Epoch(), head)); n(m) != 0 {
		t.Fatalf("matching epoch: %v", m)
	}
	// Bare cursor at head: filtered as before.
	if m := get(fmt.Sprintf("%d", head)); n(m) != 0 {
		t.Fatalf("bare head: %v", m)
	}
}

func TestEventsBareSinceBeyondHeadReplaysNewEpoch(t *testing.T) {
	t.Parallel()
	ts, token, h := newTestServer(t, false)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "tillr", Actor: "project:tillr/agent"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "tillr", Kind: "bug", Title: "new epoch", Actor: "project:other/agent"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?since=145", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	sc := bufio.NewScanner(resp.Body)
	var sawResync, sawReplay bool
	for sc.Scan() {
		line := sc.Text()
		if line == "event: resync_required" {
			sawResync = true
		}
		if strings.HasPrefix(line, "id: ") {
			sawReplay = true
		}
		if sawResync && sawReplay {
			return
		}
	}
	t.Fatalf("resync=%v replay=%v err=%v", sawResync, sawReplay, sc.Err())
}

func TestTicketPageProjectMentionsAndHoverMetadata(t *testing.T) {
	t.Parallel()
	ts, token, _ := newTestServer(t, false)
	for _, slug := range []string{"tillr", "yolo-jail"} {
		code, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", token, "human:matt", "", map[string]any{
			"slug": slug, "description": "desc of " + slug, "repo": "github.com/o/" + slug, "topics": []string{"loop"},
		})
		if code != http.StatusCreated {
			t.Fatalf("adopt %s status = %d", slug, code)
		}
	}
	code, body := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:tillr/agent", "", map[string]any{
		"project": "yolo-jail", "kind": "task", "title": "Mentions", "body": "cc @tillr and @nobody, `@tillr` in code, a@tillr.io",
	})
	if code != http.StatusCreated {
		t.Fatalf("create status = %d (%s)", code, body)
	}
	var tk model.Ticket
	_ = json.Unmarshal(body, &tk)
	code, b := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+tk.ID+"/comments", token, "project:yolo-jail/agent", "", map[string]any{
		"body": "hi", "to": []string{"TILLR"},
	})
	if code != http.StatusCreated {
		t.Fatalf("comment status = %d (%s)", code, b)
	}
	// Mention anchors, role badges, and the no-link/no-linkify checks are markup-only and are owned by
	// frontend/src/pages/TicketPage.test.tsx ("links a directory-known project reporter to its board
	// with a hover card"). The view model carries the project directory the page links against.
	view := decodeJSONMap(t, getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/tickets/"+tk.ID, ""))
	page, _ := view["ProjectDirectoryJSON"].(string)
	for _, want := range []string{
		`"description":"desc of tillr"`,
		`"type":"Concourse"`,
		`"open_count"`,
		`"topics":["loop"]`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("ticket view project directory missing %q", want)
		}
	}
	// Body mentions link to the known project only: the code span and the email stay unlinked.
	bodyHTML, _ := view["BodyHTML"].(string)
	if !strings.Contains(bodyHTML, `data-project-slug="tillr"`) {
		t.Error("ticket body mention of @tillr was not linked")
	}
	if strings.Contains(bodyHTML, `data-project-slug="nobody"`) {
		t.Error("unknown slug in ticket body was linked")
	}
	if n := strings.Count(bodyHTML, `link-mention project-ref" href="/?project=tillr"`); n != 1 {
		t.Errorf("ticket body mention links = %d, want 1 (code span and email must not linkify)", n)
	}
	// The comment view carries the author link and the @target pill, both linked to their projects.
	nodes, _ := view["CommentTree"].([]any)
	if len(nodes) != 1 {
		t.Fatalf("CommentTree has %d roots, want 1", len(nodes))
	}
	node, _ := nodes[0].(map[string]any)
	if author, _ := node["AuthorHTML"].(string); !strings.Contains(author, `data-actor="project:yolo-jail/agent"`) {
		t.Errorf("comment AuthorHTML = %q, want the yolo-jail actor link", author)
	}
	to, _ := node["ToHTML"].([]any)
	if len(to) != 1 {
		t.Fatalf("comment ToHTML has %d pills, want 1", len(to))
	}
	if pill, _ := to[0].(string); !strings.Contains(pill, `href="/?project=tillr"`) || !strings.Contains(pill, `data-project-slug="tillr"`) {
		t.Errorf("comment ToHTML pill = %q, want a link to the tillr project", pill)
	}
}

func TestAttentionAfterSeqZeroFiltersZeroSeqItems(t *testing.T) {
	t.Parallel()
	ts, token, h := newTestServer(t, false)

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "tillr", Actor: "project:tillr/agent"}); err != nil {
		t.Fatalf("adopt tillr: %v", err)
	}
	t1, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "tillr",
		Kind:    "bug",
		Title:   "Old reindexed ticket",
		Actor:   "project:other/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket t1: %v", err)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	t2, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "tillr",
		Kind:    "bug",
		Title:   "Fresh ticket after reindex",
		Actor:   "project:other/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket t2: %v", err)
	}

	// Default /v1/attention without after_seq returns both t1 (latest_seq=0) and t2 (latest_seq>0).
	code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/attention?for=tillr", token, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention status = %d: %s", code, body)
	}
	var res struct {
		Items []model.AttentionItem `json:"items"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("unmarshal attention: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("default attention items = %d, want 2 (%+v)", len(res.Items), res.Items)
	}

	// Explicit ?after_seq=0 filters out t1 (latest_seq=0) while keeping t2 (latest_seq>0).
	code, body = doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/attention?for=tillr&after_seq=0", token, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/attention?after_seq=0 status = %d: %s", code, body)
	}
	res.Items = nil
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("unmarshal attention after_seq=0: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].TicketID != t2.ID || res.Items[0].TicketID == t1.ID {
		t.Fatalf("after_seq=0 items = %+v, want only %s", res.Items, t2.ID)
	}
}

func TestWebSurveysWontfixIsCompleted(t *testing.T) {
	t.Parallel()
	ts, token, h := newTestServer(t, false)

	for _, slug := range []string{"goldfish", "tillr"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, Actor: "project:" + slug + "/agent"}); err != nil {
			t.Fatalf("adopt %s: %v", slug, err)
		}
	}
	tk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "goldfish",
		Kind:    "question",
		Title:   "Survey marked wontfix",
		Targets: []string{"tillr"},
		Actor:   "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	wontfix := "wontfix"
	if _, err := h.UpdateTicket(tk.ID, hub.UpdateTicketInput{
		Status: &wontfix,
		Actor:  "project:goldfish/agent",
	}); err != nil {
		t.Fatalf("UpdateTicket wontfix: %v", err)
	}

	activeIDs := uiSurveyDisplayIDs(t, ts, token, "status=active")
	if slices.Contains(activeIDs, tk.DisplayID()) {
		t.Fatalf("wontfix survey %s should not appear in /v1/ui/surveys?status=active: %v", tk.DisplayID(), activeIDs)
	}

	completedIDs := uiSurveyDisplayIDs(t, ts, token, "status=completed")
	if !slices.Contains(completedIDs, tk.DisplayID()) {
		t.Fatalf("wontfix survey %s should appear in /v1/ui/surveys?status=completed: %v", tk.DisplayID(), completedIDs)
	}
}

// uiSurveyDisplayIDs decodes GET /v1/ui/surveys?query into web.SurveysData and returns the display
// ID of each listed survey.
func uiSurveyDisplayIDs(t *testing.T, ts *httptest.Server, token, query string) []string {
	t.Helper()
	var data web.SurveysData
	if err := json.Unmarshal(getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/surveys?"+query, token), &data); err != nil {
		t.Fatalf("decode /v1/ui/surveys?%s: %v", query, err)
	}
	ids := make([]string, 0, len(data.Surveys))
	for _, s := range data.Surveys {
		ids = append(ids, s.DisplayID)
	}
	return ids
}

func TestSurveyLifecycleHTTPAPI(t *testing.T) {
	t.Parallel()
	ts, token, h := newTestServer(t, false)

	for _, slug := range []string{"goldfish", "alpha", "beta", "gamma"} {
		code, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", token, "human:matt", "", map[string]any{
			"slug": slug,
		})
		if code != http.StatusCreated {
			t.Fatalf("adopt %s status = %d", slug, code)
		}
	}

	hasAttentionKind := func(project, ticketID, kind string) bool {
		t.Helper()
		code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/attention?for="+project, token, "", "", nil)
		if code != http.StatusOK {
			t.Fatalf("GET /v1/attention?for=%s status = %d: %s", project, code, body)
		}
		var res struct {
			Items []model.AttentionItem `json:"items"`
		}
		if err := json.Unmarshal(body, &res); err != nil {
			t.Fatalf("unmarshal attention: %v", err)
		}
		for _, item := range res.Items {
			if item.TicketID == ticketID && item.Reason == kind {
				return true
			}
		}
		return false
	}

	// 1. Backwards-compatible legacy POST /v1/tickets payload omits new fields.
	code, legacyBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:goldfish/agent", "", map[string]any{
		"project": "goldfish",
		"kind":    "discussion",
		"title":   "Legacy survey",
		"targets": []string{"alpha"},
	})
	if code != http.StatusCreated {
		t.Fatalf("legacy POST /v1/tickets status = %d: %s", code, legacyBody)
	}
	var legacyMap map[string]any
	if err := json.Unmarshal(legacyBody, &legacyMap); err != nil {
		t.Fatalf("unmarshal legacy: %v", err)
	}
	for _, key := range []string{"draft", "excluded_targets", "follow_up_of", "survey_pinged_at", "target_pinged_at"} {
		if _, exists := legacyMap[key]; exists {
			t.Fatalf("legacy response should omit %q, got %v", key, legacyMap)
		}
	}
	legacyID, _ := legacyMap["id"].(string)

	// 2. Additive POST /v1/tickets with draft, excluded_targets, and follow_up_of.
	code, draftBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:goldfish/agent", "", map[string]any{
		"project":          "goldfish",
		"kind":             "discussion",
		"title":            "Lifecycle survey",
		"targets":          []string{"alpha", "beta", "gamma"},
		"excluded_targets": []string{"Project:Gamma/agent"},
		"follow_up_of":     strings.ToLower(legacyID),
		"draft":            true,
	})
	if code != http.StatusCreated {
		t.Fatalf("draft POST /v1/tickets status = %d: %s", code, draftBody)
	}
	var draftTk model.Ticket
	if err := json.Unmarshal(draftBody, &draftTk); err != nil {
		t.Fatalf("unmarshal draft: %v", err)
	}
	if !draftTk.Draft || draftTk.FollowUpOf != legacyID || !slices.Equal(draftTk.ExcludedTargets, []string{"gamma"}) {
		t.Fatalf("draftTk = %+v", draftTk)
	}
	if hasAttentionKind("alpha", draftTk.ID, "survey_requested") || hasAttentionKind("beta", draftTk.ID, "survey_requested") {
		t.Fatalf("draft survey should not wake targets")
	}

	// 3. Backwards-compatible PATCH /v1/tickets/{id} without new fields.
	code, _ = doReq(t, ts.Client(), http.MethodPatch, ts.URL+"/v1/tickets/"+legacyID, token, "project:goldfish/agent", "", map[string]any{
		"priority": "high",
	})
	if code != http.StatusOK {
		t.Fatalf("legacy PATCH status = %d", code)
	}

	// 4. Publish draft survey via PATCH.
	code, pubBody := doReq(t, ts.Client(), http.MethodPatch, ts.URL+"/v1/tickets/"+draftTk.ID, token, "project:goldfish/agent", "", map[string]any{
		"draft": false,
	})
	if code != http.StatusOK {
		t.Fatalf("publish PATCH status = %d: %s", code, pubBody)
	}
	if !hasAttentionKind("alpha", draftTk.ID, "survey_requested") || !hasAttentionKind("beta", draftTk.ID, "survey_requested") {
		t.Fatalf("published survey should wake alpha and beta")
	}
	if hasAttentionKind("gamma", draftTk.ID, "survey_requested") {
		t.Fatalf("excluded gamma should not wake")
	}

	// 5. Alpha responds, then pause and resume: only pending beta wakes.
	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+draftTk.ID+"/comments", token, "project:alpha/agent", "", map[string]any{
		"body": "alpha reply",
	})
	if code != http.StatusCreated {
		t.Fatalf("alpha comment status = %d", code)
	}
	code, _ = doReq(t, ts.Client(), http.MethodPatch, ts.URL+"/v1/tickets/"+draftTk.ID, token, "project:goldfish/agent", "", map[string]any{
		"status": "paused",
	})
	if code != http.StatusOK {
		t.Fatalf("pause PATCH status = %d", code)
	}
	if hasAttentionKind("beta", draftTk.ID, "survey_requested") {
		t.Fatalf("paused survey should suppress beta")
	}
	code, _ = doReq(t, ts.Client(), http.MethodPatch, ts.URL+"/v1/tickets/"+draftTk.ID, token, "project:goldfish/agent", "", map[string]any{
		"status": "in_progress",
	})
	if code != http.StatusOK {
		t.Fatalf("resume PATCH status = %d", code)
	}
	if hasAttentionKind("alpha", draftTk.ID, "survey_requested") {
		t.Fatalf("resume should not re-wake alpha")
	}
	if !hasAttentionKind("beta", draftTk.ID, "survey_requested") {
		t.Fatalf("resume should wake pending beta")
	}

	// 6. Reping selected target alpha, then ack and reping all.
	code, repingSelBody := doReq(t, ts.Client(), http.MethodPatch, ts.URL+"/v1/tickets/"+draftTk.ID, token, "project:goldfish/agent", "", map[string]any{
		"reping_targets": []string{"alpha"},
	})
	if code != http.StatusOK {
		t.Fatalf("reping_targets PATCH status = %d: %s", code, repingSelBody)
	}
	if !hasAttentionKind("alpha", draftTk.ID, "survey_requested") {
		t.Fatalf("reping_targets should wake alpha")
	}
	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets/"+draftTk.ID+"/ack", token, "project:alpha/agent", "", nil)
	if code != http.StatusOK {
		t.Fatalf("ack status = %d", code)
	}
	code, repingAllBody := doReq(t, ts.Client(), http.MethodPatch, ts.URL+"/v1/tickets/"+draftTk.ID, token, "project:goldfish/agent", "", map[string]any{
		"reping": true,
	})
	if code != http.StatusOK {
		t.Fatalf("reping PATCH status = %d: %s", code, repingAllBody)
	}
	if !hasAttentionKind("alpha", draftTk.ID, "survey_requested") {
		t.Fatalf("reping all should wake alpha")
	}

	// 7. Skip beta and unskip gamma, then verify GET detail & reindex round-trip.
	code, _ = doReq(t, ts.Client(), http.MethodPatch, ts.URL+"/v1/tickets/"+draftTk.ID, token, "project:goldfish/agent", "", map[string]any{
		"add_excluded_targets":    []string{"beta"},
		"remove_excluded_targets": []string{"gamma"},
	})
	if code != http.StatusOK {
		t.Fatalf("skip/unskip PATCH status = %d", code)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	code, detailBody := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/tickets/"+draftTk.ID, token, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET detail status = %d: %s", code, detailBody)
	}
	var detail model.TicketDetail
	if err := json.Unmarshal(detailBody, &detail); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if !slices.Equal(detail.ExcludedTargets, []string{"beta"}) || detail.FollowUpOf != legacyID || detail.SurveyPingedAt == nil || detail.TargetPingedAt["alpha"].IsZero() {
		t.Fatalf("detail after reindex = %+v", detail.Ticket)
	}
	if detail.SurveyStatus == nil || !slices.Equal(detail.SurveyStatus.Skipped, []string{"beta"}) {
		t.Fatalf("SurveyStatus = %+v, want Skipped=[beta]", detail.SurveyStatus)
	}
}

func TestWebSurveysPausedDraftAndActiveStrip(t *testing.T) {
	t.Parallel()
	ts, token, h := newTestServer(t, false)

	for _, slug := range []string{"goldfish", "alpha", "beta", "gamma"} {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, Actor: "project:" + slug + "/agent"}); err != nil {
			t.Fatalf("adopt %s: %v", slug, err)
		}
	}

	activeTk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "goldfish",
		Kind:    "question",
		Title:   "Active survey",
		Targets: []string{"alpha", "beta"},
		Actor:   "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket active: %v", err)
	}

	pausedTk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "goldfish",
		Kind:    "question",
		Title:   "Paused survey",
		Targets: []string{"alpha", "beta"},
		Actor:   "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket paused: %v", err)
	}
	pausedStatus := "paused"
	if _, err := h.UpdateTicket(pausedTk.ID, hub.UpdateTicketInput{
		Status: &pausedStatus,
		Actor:  "project:goldfish/agent",
	}); err != nil {
		t.Fatalf("UpdateTicket paused: %v", err)
	}

	draftTk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project:         "goldfish",
		Kind:            "question",
		Title:           "Draft survey",
		Targets:         []string{"alpha", "gamma"},
		ExcludedTargets: []string{"gamma"},
		Draft:           true,
		Actor:           "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket draft: %v", err)
	}

	doneTk, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "goldfish",
		Kind:    "question",
		Title:   "Completed survey",
		Targets: []string{"alpha"},
		Actor:   "project:goldfish/agent",
	})
	if err != nil {
		t.Fatalf("CreateTicket completed: %v", err)
	}
	resolvedStatus := "resolved"
	if _, err := h.UpdateTicket(doneTk.ID, hub.UpdateTicketInput{
		Status: &resolvedStatus,
		Actor:  "project:goldfish/agent",
	}); err != nil {
		t.Fatalf("UpdateTicket resolved: %v", err)
	}

	getView := func(path string, out any) {
		t.Helper()
		code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+path, token, "", "", nil)
		if code != http.StatusOK {
			t.Fatalf("GET %s status = %d: %s", path, code, body)
		}
		if err := json.Unmarshal(body, out); err != nil {
			t.Fatalf("decode GET %s: %v", path, err)
		}
	}
	surveyIDs := func(view web.SurveysData) map[string]bool {
		ids := map[string]bool{}
		for _, item := range view.Surveys {
			ids[item.DisplayID] = true
		}
		return ids
	}

	// 1. The board's Active Surveys strip and sidebar count exclude paused, draft, and completed.
	var indexView web.BoardData
	getView("/v1/ui/board", &indexView)
	if indexView.Sidebar.ActiveSurveyCount != 1 {
		t.Errorf("/v1/ui/board Sidebar.ActiveSurveyCount = %d, want 1", indexView.Sidebar.ActiveSurveyCount)
	}
	stripIDs := map[string]bool{}
	for _, item := range indexView.ActiveSurveys {
		stripIDs[item.DisplayID] = true
	}
	if !stripIDs[activeTk.DisplayID()] {
		t.Errorf("/v1/ui/board ActiveSurveys missing %s", activeTk.DisplayID())
	}
	for _, excluded := range []string{pausedTk.DisplayID(), draftTk.DisplayID(), doneTk.DisplayID()} {
		if stripIDs[excluded] {
			t.Errorf("/v1/ui/board ActiveSurveys should not contain %s", excluded)
		}
	}

	// 2. status=active lists only the active survey, with accurate per-status counts.
	var activeView web.SurveysData
	getView("/v1/ui/surveys?status=active", &activeView)
	activeIDs := surveyIDs(activeView)
	if !activeIDs[activeTk.DisplayID()] {
		t.Errorf("/v1/ui/surveys?status=active missing %s", activeTk.DisplayID())
	}
	for _, excluded := range []string{pausedTk.DisplayID(), draftTk.DisplayID(), doneTk.DisplayID()} {
		if activeIDs[excluded] {
			t.Errorf("/v1/ui/surveys?status=active should not contain %s", excluded)
		}
	}
	if activeView.ActiveCount != 1 || activeView.PausedCount != 2 || activeView.CompletedCount != 1 || activeView.AllCount != 4 {
		t.Errorf("/v1/ui/surveys?status=active counts = active %d paused %d completed %d all %d, want 1/2/1/4",
			activeView.ActiveCount, activeView.PausedCount, activeView.CompletedCount, activeView.AllCount)
	}

	// 3. status=paused lists paused and draft surveys; the draft carries its skipped target.
	var pausedView web.SurveysData
	getView("/v1/ui/surveys?status=paused", &pausedView)
	pausedIDs := surveyIDs(pausedView)
	for _, want := range []string{pausedTk.DisplayID(), draftTk.DisplayID()} {
		if !pausedIDs[want] {
			t.Errorf("/v1/ui/surveys?status=paused missing %s", want)
		}
	}
	for _, excluded := range []string{activeTk.DisplayID(), doneTk.DisplayID()} {
		if pausedIDs[excluded] {
			t.Errorf("/v1/ui/surveys?status=paused should not contain %s", excluded)
		}
	}
	for _, item := range pausedView.Surveys {
		if item.DisplayID == draftTk.DisplayID() && (item.SurveyStatus == nil || !slices.Contains(item.SurveyStatus.Skipped, "gamma")) {
			t.Errorf("/v1/ui/surveys?status=paused %s SurveyStatus.Skipped should include gamma: %+v", draftTk.DisplayID(), item.SurveyStatus)
		}
	}

	// 4. status=completed lists only the completed survey.
	var completedView web.SurveysData
	getView("/v1/ui/surveys?status=completed", &completedView)
	completedIDs := surveyIDs(completedView)
	if !completedIDs[doneTk.DisplayID()] {
		t.Errorf("/v1/ui/surveys?status=completed missing %s", doneTk.DisplayID())
	}
	for _, excluded := range []string{activeTk.DisplayID(), pausedTk.DisplayID(), draftTk.DisplayID()} {
		if completedIDs[excluded] {
			t.Errorf("/v1/ui/surveys?status=completed should not contain %s", excluded)
		}
	}

	// 5. status=all lists all 4 surveys.
	var allView web.SurveysData
	getView("/v1/ui/surveys?status=all", &allView)
	allIDs := surveyIDs(allView)
	for _, want := range []string{activeTk.DisplayID(), pausedTk.DisplayID(), draftTk.DisplayID(), doneTk.DisplayID()} {
		if !allIDs[want] {
			t.Errorf("/v1/ui/surveys?status=all missing %s", want)
		}
	}
}

func TestWebBoardPrioritySeverityLabelFilters(t *testing.T) {
	t.Parallel()
	ts, _, h := newTestServer(t, false)

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "alpha", DisplayName: "Alpha", Actor: "human"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "alpha", Kind: "bug", Title: "Urgent auth issue", Body: "body",
		Priority: "high", Severity: "major", Labels: []string{"security"}, Actor: "project:alpha/agent",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "alpha", Kind: "bug", Title: "Cosmetic tweak", Body: "body",
		Priority: "low", Severity: "papercut", Labels: []string{"ui"}, Actor: "project:alpha/agent",
	}); err != nil {
		t.Fatal(err)
	}

	raw := getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/board?priority=high&severity=major&label=security", "")
	board := decodeJSONMap(t, raw)
	rows, _ := json.Marshal(board["Tickets"])
	if !strings.Contains(string(rows), "Urgent auth issue") {
		t.Errorf("filtered board Tickets missing Urgent auth issue: %s", rows)
	}
	if strings.Contains(string(raw), "Cosmetic tweak") {
		t.Errorf("filtered board response should exclude Cosmetic tweak: %s", raw)
	}
	for key, want := range map[string]string{"SelectedPriority": "high", "SelectedSeverity": "major", "SelectedLabel": "security"} {
		if board[key] != want {
			t.Errorf("board %s = %v, want %q", key, board[key], want)
		}
	}
}

func TestGate1QuarantineExclusionAndWebBadges(t *testing.T) {
	t.Parallel()
	ts, tok, h := newTestServer(t, false)
	client := ts.Client()

	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "proj-a", DisplayName: "Proj A"}); err != nil {
		t.Fatal(err)
	}
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project:        "proj-a",
		Actor:          "github-sync",
		Ref:            model.ExternalRef{Adapter: "github", Key: "o/r#9", Kind: "issue", URL: "https://github.com/o/r/issues/9"},
		Kind:           "bug",
		Title:          "Quarantined external bug",
		Body:           "untrusted body",
		Provenance:     "github:o/r",
		Trust:          model.TrustUntrusted,
		Sensitivity:    model.SensitivityPublic,
		SourceRef:      "o/r#9",
		LifecycleState: model.LifecycleQuarantined,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. /v1/attention?for=proj-a must exclude quarantined tickets.
	st, raw := doReq(t, client, http.MethodGet, ts.URL+"/v1/attention?for=proj-a", tok, "project:proj-a/agent", "", nil)
	if st != http.StatusOK {
		t.Fatalf("GET /v1/attention status=%d body=%s", st, raw)
	}
	var attResp struct {
		Items []model.AttentionItem `json:"items"`
	}
	if err := json.Unmarshal([]byte(raw), &attResp); err != nil {
		t.Fatal(err)
	}
	if len(attResp.Items) != 0 {
		t.Fatalf("expected quarantined ticket excluded from /v1/attention, got %+v", attResp.Items)
	}

	// 2. /v1/events?for=proj-a&since=0 must exclude quarantined ticket events.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?for=proj-a&since=0", nil)
	sseReq.Header.Set("Authorization", "Bearer "+tok)
	sseResp, err := client.Do(sseReq)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("SSE request: %v", err)
	}
	if sseResp != nil {
		bodyBytes, _ := io.ReadAll(sseResp.Body)
		_ = sseResp.Body.Close()
		if strings.Contains(string(bodyBytes), tk.ID) {
			t.Fatalf("SSE /v1/events?for=proj-a leaked quarantined ticket event:\n%s", string(bodyBytes))
		}
	}

	// 3. Web UI board and ticket detail surface provenance/trust/sensitivity/quarantine badges.
	// Badge text (QUARANTINED, CSS classes) is markup-only and owned by
	// frontend/src/pages/TicketPage.test.tsx ("marks quarantined tickets"); the
	// view models carry the trust, sensitivity, lifecycle, and provenance values.
	boardView := decodeJSONMap(t, getUIRaw(t, client, ts.URL+"/v1/ui/board", ""))
	rows, _ := boardView["Tickets"].([]any)
	found := false
	for _, r := range rows {
		row, _ := r.(map[string]any)
		if row["DisplayID"] != tk.DisplayID() {
			continue
		}
		found = true
		checkQuarantinedFields(t, "board row", row["Ticket"])
	}
	if !found {
		t.Fatalf("board view missing quarantined ticket %s", tk.DisplayID())
	}
	ticketBadgeView := decodeJSONMap(t, getUIRaw(t, client, ts.URL+"/v1/ui/tickets/"+tk.DisplayID(), ""))
	checkQuarantinedFields(t, "ticket view", ticketBadgeView["Ticket"])
}

// checkQuarantinedFields asserts the trust, sensitivity, lifecycle and provenance of the
// quarantined test ticket on a JSON ticket object (the intended ticket, not a whole response).
func checkQuarantinedFields(t *testing.T, where string, v any) {
	t.Helper()
	tk, _ := v.(map[string]any)
	if tk["trust"] != "untrusted" || tk["sensitivity"] != "public" || tk["lifecycle_state"] != "quarantined" {
		t.Errorf("%s trust/sensitivity/lifecycle = %v/%v/%v, want untrusted/public/quarantined", where, tk["trust"], tk["sensitivity"], tk["lifecycle_state"])
	}
	if tk["provenance"] != "github:o/r" {
		t.Errorf("%s provenance = %v, want github:o/r", where, tk["provenance"])
	}
}

func TestWebUISecurityHeaders_OptInExternalImages(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		WebImages: config.WebImagesConfig{
			AllowedHosts: []string{
				"github.com",
				"*.githubusercontent.com",
				"dependabot-badges.githubapp.com",
			},
		},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = h.Close() }()

	srv, err := New(h, Options{HumanToken: "human_test_tok"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil)
	srv.Handler().ServeHTTP(rec, req)

	csp := rec.Header().Get("Content-Security-Policy")
	want := "img-src 'self' data: https://github.com https://*.githubusercontent.com https://dependabot-badges.githubapp.com;"
	if !strings.Contains(csp, want) {
		t.Fatalf("Content-Security-Policy = %q, want substring %q", csp, want)
	}
}

func TestWebBrandNewHubRootShowsFirstRunCard(t *testing.T) {
	t.Parallel()
	ts, _, _ := newTestServer(t, false)
	defer ts.Close()

	// First-run card and Clear filters markup are owned by frontend/src/pages/BoardPage.test.tsx
	// ("loads /v1/ui/board and renders dispatch rows and the live status"); the board view
	// model reports an empty hub with the default active status and no filter.
	board := decodeJSONMap(t, getUIRaw(t, ts.Client(), ts.URL+"/v1/ui/board", ""))
	if board["TotalCount"] != float64(0) || board["SelectedStatus"] != "active" {
		t.Fatalf("brand-new hub board TotalCount=%v SelectedStatus=%v, want 0 and active", board["TotalCount"], board["SelectedStatus"])
	}
	if rows, _ := board["Tickets"].([]any); len(rows) != 0 {
		t.Fatalf("brand-new hub board has %d rows, want 0", len(rows))
	}
	if projects, _ := board["Sidebar"].(map[string]any); len(projects) == 0 {
		t.Fatalf("brand-new hub board sidebar missing")
	} else if adopted, _ := projects["AdoptedProjects"].([]any); len(adopted) != 0 {
		t.Fatalf("brand-new hub board AdoptedProjects = %d, want 0", len(adopted))
	}
}

func TestRoadmapMaterializationTokenScope(t *testing.T) {
	t.Parallel()
	const admin = "roadmap-admin"
	const multi = "roadmap-multi"
	ts, h := newScopedTestServer(t, []config.TokenEntry{{Name: "admin", Value: admin}, {Name: "multi", Value: multi, Projects: []string{"alpha", "beta"}, AllowCrossProjectFile: true}})
	client := ts.Client()
	for _, project := range []string{"alpha", "beta", "gamma"} {
		if code, body := doReq(t, client, "POST", ts.URL+"/v1/projects", admin, "human:admin", "", map[string]any{"slug": project}); code != http.StatusCreated {
			t.Fatalf("adopt: %d %s", code, body)
		}
		_, err := h.SyncRoadmap(project, model.RoadmapSnapshot{ContentHash: "first", Entries: []model.RoadmapEntry{{RoadmapPath: "roadmap.md", Section: "Now", Title: "Item", DocPath: project + ".md"}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, project := range []string{"gamma", ""} {
		payload := map[string]any{"kind": "task", "title": "bad dependency", "depends_on": []string{"gamma:gamma.md"}}
		if project != "" {
			payload["project"] = project
		}
		if code, body := doReq(t, client, "POST", ts.URL+"/v1/tickets", multi, "project:alpha/agent", "", payload); code == http.StatusCreated {
			t.Fatalf("unauthorized dependency: %d %s", code, body)
		}
	}
	for _, endpoint := range []string{"watchers", "comments"} {
		payload := map[string]any{"watcher": "project:alpha/agent", "body": "hello"}
		if code, body := doReq(t, client, "POST", ts.URL+"/v1/tickets/gamma:gamma.md/"+endpoint, multi, "project:alpha/agent", "", payload); code == http.StatusOK || code == http.StatusCreated {
			t.Fatalf("unauthorized %s: %d %s", endpoint, code, body)
		}
	}
	if code, body := doReq(t, client, "POST", ts.URL+"/v1/tickets/alpha:alpha.md/comments", multi, "project:alpha/agent", "", map[string]any{"body": "hello"}); code != http.StatusCreated {
		t.Fatalf("authorized comment: %d %s", code, body)
	}
	if code, body := doReq(t, client, "POST", ts.URL+"/v1/tickets/beta:beta.md/watchers", multi, "project:alpha/agent", "", map[string]any{"watcher": "project:alpha/agent"}); code != http.StatusOK {
		t.Fatalf("authorized watch: %d %s", code, body)
	}
}

// TestWebHandlersPopulateUnifiedSidebarAndAvailability checks that every HTML route renders the
// shared sidebar when healthy, and that once the backing index queries fail every route still answers
// 200 while the shared sidebar flags each failed metric as unavailable (never a silent 0).
func TestWebHandlersPopulateUnifiedSidebarAndAvailability(t *testing.T) {
	t.Parallel()
	collectionRoutes := []string{"/v1/ui/board", "/v1/ui/surveys", "/v1/ui/outbox", "/v1/ui/sidings", "/v1/ui/roadmap", "/v1/ui/feedback"}

	ts, token, h := newTestServer(t, false)
	defer ts.Close()
	code, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", token, "project:acme/agent", "", map[string]any{
		"slug": "acme", "display_name": "Acme",
	})
	if code != http.StatusCreated {
		t.Fatalf("adopt status = %d, want 201", code)
	}
	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", token, "project:podman/agent", "", map[string]any{
		"slug": "podman", "display_name": "Podman", "type": "external",
	})
	if code != http.StatusCreated {
		t.Fatalf("adopt external status = %d, want 201", code)
	}
	code, _ = doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:podman/agent", "", map[string]any{
		"project": "podman", "kind": "bug", "title": "Sidebar siding item", "priority": "normal",
	})
	if code != http.StatusCreated {
		t.Fatalf("create external status = %d, want 201", code)
	}
	code, raw := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:ui/agent", "", map[string]any{
		"project": "acme", "kind": "bug", "title": "Sidebar count item", "priority": "high", "severity": "major", "targets": []string{"acme"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201", code)
	}
	var created struct {
		DisplayID string `json:"display_id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.DisplayID == "" {
		t.Fatalf("decode created ticket: %v (%s)", err, raw)
	}

	// Give every shared sidebar aggregate a nonzero value. In particular, a measured zero in the
	// outbox or roadmap field would let an accidentally dropped field look healthy in an HTTP test.
	ghTicket, err := h.Store().CreateTicket(model.Ticket{
		Project:  "acme",
		Kind:     "bug",
		Title:    "Sidebar outbox item",
		Status:   "open",
		Priority: "normal",
		Reporter: "github:octocat",
		ExternalRef: &model.ExternalRef{
			Adapter: ghsync.Adapter,
			Key:     "acme/acme#1",
			Kind:    "issue",
			URL:     "https://github.com/acme/acme/issues/1",
		},
	})
	if err != nil {
		t.Fatalf("create sidebar GitHub ticket: %v", err)
	}
	if _, err := h.Index().UpsertTicketAndEvent(ghTicket, model.Event{
		Type:      "ticket.created",
		Project:   ghTicket.Project,
		TicketID:  ghTicket.ID,
		DisplayID: ghTicket.DisplayID(),
		Status:    ghTicket.Status,
		Kind:      ghTicket.Kind,
		Actor:     "test",
	}, ""); err != nil {
		t.Fatalf("index sidebar GitHub ticket: %v", err)
	}
	if _, _, _, err := h.AddComment(ghTicket.ID, hub.AddCommentInput{
		Body:       "Public sidebar outbox item",
		Visibility: model.VisibilityPublic,
		Actor:      "human",
	}); err != nil {
		t.Fatalf("create sidebar outbox comment: %v", err)
	}
	if _, err := h.SyncRoadmap("acme", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{
		RepoKey:    "sidebar-roadmap",
		Title:      "Sidebar roadmap item",
		Section:    "Now",
		Visibility: model.VisibilityPublic,
	}}}); err != nil {
		t.Fatalf("sync sidebar roadmap: %v", err)
	}
	// Sidebar and page availability facts are asserted on the /v1/ui/* view models. The React
	// pages own how counts and "no data" states are presented.
	uiView := func(path string, out any) {
		t.Helper()
		if err := json.Unmarshal(getUIRaw(t, ts.Client(), ts.URL+path, token), out); err != nil {
			t.Fatalf("decode GET %s: %v", path, err)
		}
	}
	type sidebarView struct {
		Sidebar web.SidebarData
	}

	// Healthy: every view carries the same fully populated sidebar. All five aggregate fields are
	// deliberately nonzero so this catches routes that rebuild, overwrite, or drop any one of them.
	ticketRoute := "/v1/ui/tickets/" + created.DisplayID
	allRoutes := append(append([]string(nil), collectionRoutes...), ticketRoute)
	assertHealthySidebar := func(path string) {
		t.Helper()
		var v sidebarView
		uiView(path, &v)
		sb := v.Sidebar
		if sb.OpenUnavailable || sb.ActiveSurveyUnavailable || sb.OutboxUnavailable || sb.RoadmapUnavailable || sb.ExternalUnavailable || sb.OutgoingUnavailable {
			t.Fatalf("healthy GET %s flagged a sidebar metric unavailable: %+v", path, sb)
		}
		if sb.AllOpenCount <= 0 || sb.ActiveSurveyCount <= 0 || sb.OutboxCount <= 0 || sb.RoadmapCount <= 0 || sb.ExternalSummary.OpenCount <= 0 {
			t.Fatalf("healthy GET %s sidebar counts = %+v, want nonzero measured counts", path, sb)
		}
	}
	for _, path := range allRoutes {
		assertHealthySidebar(path)
	}

	// Healthy sidebar: no flag set, measured open count, and the Inbox rail item populated.
	srv, err := New(h, Options{HeartbeatInterval: 5 * time.Second})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	healthy, _ := srv.buildUnifiedSidebar(httptest.NewRequest(http.MethodGet, "/", nil), "")
	if healthy.OpenUnavailable || healthy.OutgoingUnavailable || healthy.ActiveSurveyUnavailable || healthy.OutboxUnavailable || healthy.RoadmapUnavailable || healthy.ExternalUnavailable {
		t.Fatalf("healthy sidebar flagged a metric unavailable: %+v", healthy)
	}
	if healthy.AllOpenCount == 0 {
		t.Fatalf("healthy AllOpenCount = %d, want nonzero", healthy.AllOpenCount)
	}
	if healthy.InboxItem == nil {
		t.Fatalf("healthy sidebar missing InboxItem")
	}

	// Failure in a shared sidebar query: removing roadmap entries leaves every view's primary data
	// readable, but all seven views must preserve RoadmapUnavailable on their SidebarData instead of
	// reporting a measured zero.
	db, err := sql.Open("sqlite", h.Config().DBPath)
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if _, err := db.Exec(`DROP TABLE roadmap_entries`); err != nil {
		_ = db.Close()
		t.Fatalf("drop roadmap entries table: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close test db: %v", err)
	}
	for _, path := range allRoutes {
		var v sidebarView
		uiView(path, &v)
		if !v.Sidebar.RoadmapUnavailable {
			t.Fatalf("degraded sidebar GET %s RoadmapUnavailable = false, want true", path)
		}
	}

	// Failure in comment-backed aggregates: remove the comments table so secondary outbox and
	// comment-count queries fail. Collection views still return 200 and retain their sidebar
	// availability flags (ticket loading is tested after comments are restored below).
	db, err = sql.Open("sqlite", h.Config().DBPath)
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if _, err := db.Exec(`DROP TABLE comments`); err != nil {
		_ = db.Close()
		t.Fatalf("drop comments table: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close test db: %v", err)
	}
	for _, path := range collectionRoutes {
		var v sidebarView
		uiView(path, &v)
		if !v.Sidebar.OutboxUnavailable {
			t.Fatalf("degraded GET %s OutboxUnavailable = false, want true", path)
		}
	}

	degraded, _ := srv.buildUnifiedSidebar(httptest.NewRequest(http.MethodGet, "/", nil), "")
	if !degraded.OutboxUnavailable || !degraded.RoadmapUnavailable {
		t.Fatal("degraded sidebar did not retain failed outbox and roadmap availability flags")
	}
	if degraded.OpenUnavailable || degraded.OutgoingUnavailable || degraded.ActiveSurveyUnavailable || degraded.ExternalUnavailable {
		t.Fatalf("unrelated sidebar queries were incorrectly marked unavailable: %+v", degraded)
	}

	// Restore comments for ticket loading, then remove the secondary dependency table. The ticket
	// route must record that failure on TicketPageData without rebuilding or dropping its sidebar.
	db, err = sql.Open("sqlite", h.Config().DBPath)
	if err != nil {
		t.Fatalf("reopen test db: %v", err)
	}
	commentsDDL := `CREATE TABLE comments (
		id TEXT NOT NULL, ticket_id TEXT NOT NULL, parent_id TEXT NOT NULL DEFAULT '', author TEXT NOT NULL,
		to_json TEXT NOT NULL DEFAULT '[]', body TEXT NOT NULL, resolved INTEGER NOT NULL DEFAULT 0,
		resolved_by TEXT NOT NULL DEFAULT '', resolved_at TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL,
		visibility TEXT NOT NULL DEFAULT 'internal', external_state TEXT NOT NULL DEFAULT '', external_id TEXT NOT NULL DEFAULT '',
		external_url TEXT NOT NULL DEFAULT '', approved_by TEXT NOT NULL DEFAULT '', provenance TEXT NOT NULL DEFAULT '',
		trust TEXT NOT NULL DEFAULT '', sensitivity TEXT NOT NULL DEFAULT '', source_ref TEXT NOT NULL DEFAULT '',
		lifecycle_state TEXT NOT NULL DEFAULT '', edit_history_json TEXT NOT NULL DEFAULT '[]', close_issue INTEGER NOT NULL DEFAULT 0,
		response_json TEXT NOT NULL DEFAULT '', seen_through TEXT NOT NULL DEFAULT '', revision TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (ticket_id, id))`
	if _, err := db.Exec(commentsDDL); err != nil {
		_ = db.Close()
		t.Fatalf("restore comments table: %v", err)
	}
	if _, err := db.Exec(`DROP TABLE ticket_dependencies`); err != nil {
		_ = db.Close()
		t.Fatalf("drop dependency table: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close test db: %v", err)
	}
	var ticketView web.TicketPageData
	uiView(ticketRoute, &ticketView)
	if !ticketView.DependenciesUnavailable || ticketView.Sidebar.OpenUnavailable {
		t.Fatalf("degraded GET %s = dependencies unavailable %v, sidebar %+v; want dependency unavailability with preserved sidebar", ticketRoute, ticketView.DependenciesUnavailable, ticketView.Sidebar)
	}

	// Roadmap and feedback each have a page-level aggregate independent of the shared outbox count.
	db, err = sql.Open("sqlite", h.Config().DBPath)
	if err != nil {
		t.Fatalf("reopen aggregate test db: %v", err)
	}
	if _, err := db.Exec(`DROP TABLE project_docs`); err != nil {
		_ = db.Close()
		t.Fatalf("drop project docs table: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close aggregate test db: %v", err)
	}
	var roadmapView web.RoadmapData
	uiView("/v1/ui/roadmap", &roadmapView)
	if !roadmapView.DocsUnavailable {
		t.Fatalf("degraded roadmap DocsUnavailable = false, want page-level docs unavailability")
	}

	db, err = sql.Open("sqlite", h.Config().DBPath)
	if err != nil {
		t.Fatalf("reopen feedback test db: %v", err)
	}
	if _, err := db.Exec(`DROP TABLE projects`); err != nil {
		_ = db.Close()
		t.Fatalf("drop projects table: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close feedback test db: %v", err)
	}
	var feedbackView web.FeedbackData
	uiView("/v1/ui/feedback", &feedbackView)
	if !feedbackView.SummaryUnavailable {
		t.Fatalf("degraded feedback SummaryUnavailable = false, want page-level summary unavailability")
	}
}

// webGet issues a GET with optional cookie and trusted-proxy scope headers and returns status and body.
func webGet(t *testing.T, ts *httptest.Server, path, cookie, scope string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	if err != nil {
		t.Fatalf("NewRequest %s: %v", path, err)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: "flapboard_web_token", Value: cookie})
	}
	if scope != "" {
		req.Header.Set("X-Scope-Project", scope)
	}
	client := ts.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

// TestWebPolicyWiringHidesDeniedTicketsAndScope exercises the Board, Ticket Detail, and Roadmap
// routes under a project-scoped login cookie, a trusted-proxy scope header, and the local viewer.
func TestWebPolicyWiringHidesDeniedTicketsAndScope(t *testing.T) {
	t.Parallel()
	ts, srv, h := newPolicyTestServer(t, true)

	alphaTk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "ALPHA visible probe", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket(alpha): %v", err)
	}
	betaTk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "BETA hidden probe", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket(beta): %v", err)
	}
	// A ticket moved from alpha into beta leaves its alpha ID behind as a moved-from alias.
	movedTk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "MOVED probe", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket(moved): %v", err)
	}
	if _, _, err := h.MoveTicket(movedTk.ID, hub.MoveTicketInput{TargetProject: "beta", Actor: "test"}); err != nil {
		t.Fatalf("MoveTicket: %v", err)
	}

	const scopedCookie = "tok-alpha" // alpha-agent token, project alpha only

	// Ticket Detail: an allowed ticket renders; a hidden ticket shares the uniform 404.
	if code, body := webGet(t, ts, "/v1/ui/tickets/"+alphaTk.ID, scopedCookie, ""); code != http.StatusOK || !strings.Contains(body, "ALPHA visible probe") {
		t.Fatalf("scoped GET own ticket = %d, want 200 with title", code)
	}
	hiddenCode, hiddenBody := webGet(t, ts, "/v1/ui/tickets/"+betaTk.ID, scopedCookie, "")
	missingCode, missingBody := webGet(t, ts, "/v1/ui/tickets/ALPHA-999999", scopedCookie, "")
	if hiddenCode != http.StatusNotFound || missingCode != http.StatusNotFound {
		t.Fatalf("hidden ticket = %d, missing = %d, want both 404", hiddenCode, missingCode)
	}
	if strings.Contains(hiddenBody, "BETA hidden probe") || strings.Contains(hiddenBody, "beta") {
		t.Fatalf("hidden ticket 404 body leaks ticket or project: %q", hiddenBody)
	}
	if hiddenBody != missingBody {
		t.Fatalf("hidden and missing 404 bodies differ: %q vs %q", hiddenBody, missingBody)
	}

	// The moved-from alpha alias resolves to a beta ticket the reader cannot see: uniform 404.
	if code, body := webGet(t, ts, "/v1/ui/tickets/"+movedTk.ID, scopedCookie, ""); code != http.StatusNotFound || strings.Contains(body, "MOVED probe") {
		t.Fatalf("moved-from alias GET = %d, want uniform 404 without title", code)
	}

	// Board: the scoped reader sees only alpha rows and never the beta title or project.
	if code, body := webGet(t, ts, "/v1/ui/board", scopedCookie, ""); code != http.StatusOK || strings.Contains(body, "BETA hidden probe") || !strings.Contains(body, "ALPHA visible probe") {
		t.Fatalf("scoped board = %d, want alpha rows only", code)
	}
	if _, body := webGet(t, ts, "/v1/ui/board?project=beta", scopedCookie, ""); strings.Contains(body, "BETA hidden probe") {
		t.Fatalf("scoped board filtered to hidden project leaks beta title")
	}

	// Roadmap: a hidden project is 404 for the named route and absent from the aggregate page.
	if code, _ := webGet(t, ts, "/v1/ui/roadmap?project=beta", scopedCookie, ""); code != http.StatusNotFound {
		t.Fatalf("scoped GET hidden project roadmap = %d, want 404", code)
	}

	// Trusted-proxy X-Scope-Project cannot widen an anonymous or scoped reader beyond its scope.
	if code, body := webGet(t, ts, "/v1/ui/tickets/"+betaTk.ID, "", "alpha"); code != http.StatusNotFound || strings.Contains(body, "BETA hidden probe") {
		t.Fatalf("trusted scope alpha reading beta ticket = %d, want 404", code)
	}
	if code, body := webGet(t, ts, "/v1/ui/tickets/"+alphaTk.ID, "", "beta"); code != http.StatusNotFound || strings.Contains(body, "ALPHA visible probe") {
		t.Fatalf("trusted scope beta reading alpha ticket = %d, want 404", code)
	}
	if code, body := webGet(t, ts, "/v1/ui/board", "", "alpha"); code != http.StatusOK || !strings.Contains(body, "ALPHA visible probe") || strings.Contains(body, "BETA hidden probe") {
		t.Fatalf("trusted scope alpha board = %d, want alpha rows only", code)
	}
	if code, _ := webGet(t, ts, "/v1/ui/roadmap?project=beta", "", "alpha"); code != http.StatusNotFound {
		t.Fatalf("trusted scope alpha hidden roadmap = %d, want 404", code)
	}

	// Local viewer (no cookie, no scope header, web auth disabled) keeps full access.
	if code, body := webGet(t, ts, "/v1/ui/tickets/"+betaTk.ID, "", ""); code != http.StatusOK || !strings.Contains(body, "BETA hidden probe") {
		t.Fatalf("local viewer GET beta ticket = %d, want 200", code)
	}

	// A verified host-human session remains a HumanPrincipal and evaluates attribute-based rules;
	// ordinary tasks stay readable while the explicitly forbidden beta bug is uniformly hidden.
	betaBug, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "bug", Title: "BETA human-forbidden bug", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket(beta bug): %v", err)
	}
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "human-beta-no-bugs", Projects: []string{"beta"}, Actions: []string{policy.ActionTicketRead}, Kinds: []string{"bug"}, Effect: "forbid",
	})
	human := mintHumanSessionClient(t, ts, srv)
	getHuman := func(path string) (int, string) {
		t.Helper()
		resp, err := human.Get(ts.URL + path)
		if err != nil {
			t.Fatalf("human GET %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read human GET %s: %v", path, err)
		}
		return resp.StatusCode, string(raw)
	}
	if code, body := getHuman("/v1/ui/tickets/" + betaTk.ID); code != http.StatusOK || !strings.Contains(body, "BETA hidden probe") {
		t.Fatalf("human GET beta task = %d, want authorized 200", code)
	}
	if code, body := getHuman("/v1/ui/tickets/" + betaBug.ID); code != http.StatusNotFound || strings.Contains(body, "BETA human-forbidden bug") {
		t.Fatalf("human GET forbidden beta bug = %d, want uniform 404", code)
	}
}

// TestWebPolicyLoginCookieStaysScoped signs in through POST /login with a narrow scoped token and
// proves the resulting cookie reads Board, Ticket Detail, and Roadmap under that token's scope only.
func TestWebPolicyLoginCookieStaysScoped(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir:      filepath.Join(dir, "store"),
		DBPath:        filepath.Join(dir, "flapboard.db"),
		AllowProjects: []string{"alpha", "beta"},
		Tokens:        []config.TokenEntry{{Name: "alpha-agent", Value: "tok-alpha", Project: "alpha"}},
		WebAuth:       config.WebAuthConfig{Enabled: true, CookieName: "flapboard_web_token"},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath + "?_synchronous=OFF")
	if err != nil {
		t.Fatalf("index.Open: %v", err)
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
	betaTk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "LOGIN beta probe", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket(beta): %v", err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "LOGIN beta survey", Targets: []string{"alpha"}, Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket(beta survey): %v", err)
	}
	srv, err := New(h, Options{HeartbeatInterval: 5 * time.Second})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	client := noRedirectClient(ts.Client())
	resp, err := client.PostForm(ts.URL+"/login", url.Values{"token": {"tok-alpha"}, "next": {"/"}})
	if err != nil {
		t.Fatalf("POST /login: %v", err)
	}
	_ = resp.Body.Close()
	var cookie string
	for _, c := range resp.Cookies() {
		if c.Name == "flapboard_web_token" {
			cookie = c.Value
		}
	}
	if cookie == "" {
		t.Fatalf("POST /login set no session cookie (status %d)", resp.StatusCode)
	}
	if code, body := webGet(t, ts, "/v1/ui/tickets/"+betaTk.ID, cookie, ""); code != http.StatusNotFound || strings.Contains(body, "LOGIN beta probe") {
		t.Fatalf("login-scoped beta ticket = %d, want uniform 404", code)
	}
	for _, path := range []string{"/v1/ui/board", "/v1/ui/surveys?status=all", "/v1/ui/outbox", "/v1/ui/sidings", "/v1/ui/feedback"} {
		code, body := webGet(t, ts, path, cookie, "")
		if code != http.StatusOK || strings.Contains(body, "LOGIN beta probe") || strings.Contains(body, "LOGIN beta survey") {
			t.Fatalf("login-scoped GET %s = %d and leaks beta data", path, code)
		}
	}
	streamCtx, streamCancel := context.WithCancel(context.Background())
	defer streamCancel()
	streamReq, err := http.NewRequestWithContext(streamCtx, http.MethodGet, ts.URL+"/ui/events?ticket="+betaTk.ID, nil)
	if err != nil {
		t.Fatalf("NewRequest /ui/events: %v", err)
	}
	streamReq.AddCookie(&http.Cookie{Name: "flapboard_web_token", Value: cookie})
	streamResp, err := ts.Client().Do(streamReq)
	if err != nil {
		t.Fatalf("GET /ui/events: %v", err)
	}
	streamLines := make(chan string, 8)
	go func() {
		defer close(streamLines)
		scanner := bufio.NewScanner(streamResp.Body)
		for scanner.Scan() {
			streamLines <- scanner.Text()
		}
	}()
	if line := <-streamLines; line != ": connected" {
		t.Fatalf("login-scoped /ui/events first line = %q, want connected marker", line)
	}
	updated := "LOGIN beta event after auth"
	if _, err := h.UpdateTicket(betaTk.ID, hub.UpdateTicketInput{Title: &updated, Actor: "test"}); err != nil {
		t.Fatalf("UpdateTicket(beta): %v", err)
	}
	streamDeadline := time.After(300 * time.Millisecond)
	for {
		select {
		case line := <-streamLines:
			if strings.HasPrefix(line, "data:") {
				t.Fatalf("login-scoped /ui/events leaked hidden event: %q", line)
			}
		case <-streamDeadline:
			goto streamDone
		}
	}
streamDone:
	streamCancel()
	_ = streamResp.Body.Close()

	if code, _ := webGet(t, ts, "/v1/ui/roadmap", cookie, ""); code != http.StatusOK {
		t.Fatalf("login-scoped /v1/ui/roadmap = %d, want 200", code)
	}
	if code, _ := webGet(t, ts, "/v1/ui/roadmap?project=beta", cookie, ""); code != http.StatusNotFound {
		t.Fatalf("login-scoped beta roadmap = %d, want 404", code)
	}
}

// TestWebSidebarCountsExcludeUnreadableProjects proves the Board sidebar counts never include a
// discoverable project whose ticket:read is forbidden for the reader, even though it stays listed.
func TestWebSidebarCountsExcludeUnreadableProjects(t *testing.T) {
	t.Parallel()
	ts, srv, h := newPolicyTestServer(t, true)
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "SIDE alpha", Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket(alpha): %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "SIDE beta", Actor: "test"}); err != nil {
			t.Fatalf("CreateTicket(beta): %v", err)
		}
	}
	if _, err := h.Store().UpdateProject("beta", func(p *model.Project) error {
		p.Policy.Rules = append(p.Policy.Rules, model.PolicyRule{ID: "beta-no-read", Actions: []string{policy.ActionTicketRead}, Effect: "forbid", Reason: "test"})
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject(beta): %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/v1/ui/board", nil)
	gate := srv.newWebReadGateForRequest(req)
	sb, _ := srv.buildUnifiedSidebarFor(req, "", gate, srv.newWebAggregates(gate))
	var sawBeta bool
	for _, p := range sb.AdoptedProjects {
		if p.Slug == "beta" {
			sawBeta = true
		}
		if p.Slug == "beta" && (p.TotalCount != 0 || p.OpenCount != 0) {
			t.Fatalf("beta sidebar counts = open %d total %d, want 0/0 for unreadable project", p.OpenCount, p.TotalCount)
		}
	}
	if !sawBeta {
		t.Fatalf("discoverable beta project missing from sidebar")
	}
	if sb.AllTotalCount != 1 {
		t.Fatalf("AllTotalCount = %d, want 1 (alpha only)", sb.AllTotalCount)
	}

	// A discoverable project denied ticket:read is still in project navigation, but selecting it
	// must render exactly like a nonexistent project and disclose none of its project detail.
	if _, err := h.Store().UpdateProject("beta", func(p *model.Project) error {
		p.DisplayName = "BETA PRIVATE DISPLAY"
		p.Description = "BETA PRIVATE DESCRIPTION"
		p.Repo = "secret-owner/private-repo"
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject(beta metadata): %v", err)
	}
	deniedStatus, deniedBody := webGet(t, ts, "/v1/ui/board?project=beta", "", "")
	missingStatus, missingBody := webGet(t, ts, "/v1/ui/board?project=not-a-project", "", "")
	if deniedStatus != missingStatus || deniedStatus != http.StatusOK {
		t.Fatalf("denied project board = %d, missing = %d, want both 200", deniedStatus, missingStatus)
	}
	if deniedBody != missingBody {
		t.Fatalf("discoverable but unreadable project response differs from nonexistent project")
	}
	for _, secret := range []string{"BETA PRIVATE DISPLAY", "BETA PRIVATE DESCRIPTION", "secret-owner/private-repo"} {
		if strings.Contains(deniedBody, secret) {
			t.Fatalf("denied project metadata leaked %q", secret)
		}
	}
}

// TestWebRoadmapIgnoresTicketReadDenial verifies that a discoverable project remains a roadmap
// source when ticket:read is denied: roadmap policy alone controls RoadmapCount and roadmap rows.
func TestWebRoadmapIgnoresTicketReadDenial(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, true)
	if _, err := h.SyncRoadmap("beta", model.RoadmapSnapshot{ContentHash: "web-roadmap", Entries: []model.RoadmapEntry{
		{RoadmapPath: "roadmap.md", Section: "Now", Title: "BETA ROADMAP VISIBLE", DocPath: "beta.md", Visibility: "public"},
		{RoadmapPath: "roadmap.md", Section: "Later", Title: "BETA ROADMAP SECOND", DocPath: "beta.md", Visibility: "public"},
	}}); err != nil {
		t.Fatalf("SyncRoadmap(beta): %v", err)
	}
	if _, err := h.Store().UpdateProject("beta", func(p *model.Project) error {
		p.Visibility = model.VisibilityPublic
		p.Policy = &model.PolicyConfig{Rules: []model.PolicyRule{{
			ID: "no-beta-ticket-read", Actions: []string{policy.ActionTicketRead}, Effect: "forbid", Reason: "roadmap independent",
		}}}
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject(beta): %v", err)
	}

	for _, path := range []string{"/v1/ui/board", "/v1/ui/roadmap", "/v1/ui/roadmap?project=beta"} {
		code, body := webGet(t, ts, path, "", "")
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, code)
		}
		if path == "/v1/ui/board" {
			var board web.BoardData
			if err := json.Unmarshal([]byte(body), &board); err != nil || board.Sidebar.RoadmapCount != 2 {
				t.Fatalf("Sidebar RoadmapCount missing readable entries on %s: count=%d err=%v", path, board.Sidebar.RoadmapCount, err)
			}
			continue
		}
		for _, title := range []string{"BETA ROADMAP VISIBLE", "BETA ROADMAP SECOND"} {
			if !strings.Contains(body, title) {
				t.Fatalf("GET %s omitted %q", path, title)
			}
		}
	}
}

// TestRemainingWebPagesStayWithinExplicitScope covers the second Web UI group with both login
// cookies and trusted-proxy scopes. It also seeds a real siding ticket, pending reply, and PR action
// so Outbox and External must make policy decisions rather than merely hiding an empty fixture.
func TestRemainingWebPagesStayWithinExplicitScope(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, true)
	if _, err := h.UpdateProject("beta", hub.UpdateProjectInput{
		Type:  stringPtrForTest(model.BoardTypeExternal),
		Repo:  stringPtrForTest("secret-owner/private-siding"),
		Actor: "test",
	}); err != nil {
		t.Fatalf("UpdateProject(beta): %v", err)
	}
	betaPR, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "beta", Actor: "test",
		Ref: model.ExternalRef{Adapter: "github", Key: "secret/pr#41", Kind: "pr", State: "open",
			URL: "https://github.com/secret/pr/pull/41", HeadSHA: strings.Repeat("b", 40)},
		Kind: "pr", Title: "BETA REMAINING SECRET PR", Provenance: "github:secret/pr",
		Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: "secret/pr#41",
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket(beta): %v", err)
	}
	if _, _, _, err := h.AddComment(betaPR.ID, hub.AddCommentInput{
		Body: "BETA SECRET OUTBOX COMMENT", Visibility: model.VisibilityPublic, Actor: "agent",
	}); err != nil {
		t.Fatalf("AddComment(beta): %v", err)
	}
	if _, _, err := h.ProposePRAction(context.Background(), hub.ProposePRActionInput{
		TicketID: betaPR.ID, Type: "reply", HeadSHA: strings.Repeat("b", 40), Body: "BETA SECRET PR ACTION", Actor: "agent",
	}); err != nil {
		t.Fatalf("ProposePRAction(beta): %v", err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "alpha", Kind: "task", Title: "ALPHA SURVEY TARGETS", Targets: []string{"beta"}, Actor: "test",
	}); err != nil {
		t.Fatalf("CreateTicket(alpha survey): %v", err)
	}

	for _, auth := range []struct {
		name, cookie, scope string
	}{
		{name: "login-cookie", cookie: "tok-alpha"},
		{name: "trusted-proxy", scope: "alpha"},
	} {
		for _, path := range []string{"/v1/ui/surveys?status=all", "/v1/ui/outbox", "/v1/ui/sidings", "/v1/ui/sidings?source=beta", "/v1/ui/feedback"} {
			code, body := webGet(t, ts, path, auth.cookie, auth.scope)
			if code != http.StatusOK {
				t.Fatalf("%s GET %s = %d, want 200", auth.name, path, code)
			}
			for _, secret := range []string{"BETA REMAINING SECRET PR", "BETA SECRET OUTBOX COMMENT", "BETA SECRET PR ACTION", "secret-owner/private-siding"} {
				if strings.Contains(body, secret) {
					t.Fatalf("%s GET %s leaked %q", auth.name, path, secret)
				}
			}
		}
		_, surveys := webGet(t, ts, "/v1/ui/surveys?status=all", auth.cookie, auth.scope)
		if !strings.Contains(surveys, "ALPHA SURVEY TARGETS") {
			t.Fatalf("%s survey targets missing the allowed alpha survey", auth.name)
		}
	}
}

// TestRemainingWebPagesUseConditionalTicketRead verifies the conditional Go path at the HTTP
// surface: discoverable siding metadata remains visible, while denied tickets, comments, PR cards,
// and survey counts do not. A matching allowed alpha ticket is the positive control.
func TestRemainingWebPagesUseConditionalTicketRead(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, true)
	if _, err := h.UpdateProject("beta", hub.UpdateProjectInput{
		Type:  stringPtrForTest(model.BoardTypeExternal),
		Repo:  stringPtrForTest("owner/discoverable-beta"),
		Actor: "test",
	}); err != nil {
		t.Fatalf("UpdateProject(beta): %v", err)
	}
	makePR := func(project, title, key, sha string) model.Ticket {
		t.Helper()
		tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
			Project: project, Actor: "test",
			Ref: model.ExternalRef{Adapter: "github", Key: key, Kind: "pr", State: "open",
				URL: "https://github.com/" + strings.Replace(key, "#", "/pull/", 1), HeadSHA: sha},
			Kind: "pr", Title: title, Provenance: "github:" + strings.Split(key, "#")[0],
			Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic, SourceRef: key,
		})
		if err != nil {
			t.Fatalf("UpsertExternalTicket(%s): %v", project, err)
		}
		return tk
	}
	alphaPR := makePR("alpha", "ALPHA CONDITIONAL VISIBLE PR", "alpha/pr#1", strings.Repeat("a", 40))
	betaPR := makePR("beta", "BETA CONDITIONAL HIDDEN PR", "beta/pr#2", strings.Repeat("b", 40))
	for _, item := range []struct {
		tk      model.Ticket
		body    string
		action  string
		headSHA string
	}{
		{tk: alphaPR, body: "ALPHA CONDITIONAL VISIBLE COMMENT", action: "ALPHA CONDITIONAL VISIBLE ACTION", headSHA: strings.Repeat("a", 40)},
		{tk: betaPR, body: "BETA CONDITIONAL HIDDEN COMMENT", action: "BETA CONDITIONAL HIDDEN ACTION", headSHA: strings.Repeat("b", 40)},
	} {
		if _, _, _, err := h.AddComment(item.tk.ID, hub.AddCommentInput{Body: item.body, Visibility: model.VisibilityPublic, Actor: "agent"}); err != nil {
			t.Fatalf("AddComment(%s): %v", item.tk.ID, err)
		}
		if _, _, err := h.ProposePRAction(context.Background(), hub.ProposePRActionInput{
			TicketID: item.tk.ID, Type: "reply", HeadSHA: item.headSHA, Body: item.action, Actor: "agent",
		}); err != nil {
			t.Fatalf("ProposePRAction(%s): %v", item.tk.ID, err)
		}
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "ALPHA CONDITIONAL SURVEY", Targets: []string{"beta"}, Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket(alpha task survey): %v", err)
	}
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "bug", Title: "ALPHA FORBIDDEN BUG SURVEY", Targets: []string{"beta"}, Actor: "test"}); err != nil {
		t.Fatalf("CreateTicket(alpha bug survey): %v", err)
	}
	h.Config().Policy.Rules = append(h.Config().Policy.Rules,
		model.PolicyRule{ID: "conditional-beta-pr", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Projects: []string{"beta"}, Kinds: []string{"pr"}, Effect: "forbid"},
		model.PolicyRule{ID: "conditional-alpha-bug", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Projects: []string{"alpha"}, Kinds: []string{"bug"}, Effect: "forbid"},
	)

	for _, path := range []string{"/v1/ui/sidings", "/v1/ui/feedback"} {
		code, body := webGet(t, ts, path, "tok-multi", "")
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", path, code)
		}
		if path != "/v1/ui/feedback" && !strings.Contains(body, "owner/discoverable-beta") {
			t.Fatalf("GET %s dropped discoverable siding metadata", path)
		}
		if strings.Contains(body, "BETA CONDITIONAL HIDDEN PR") {
			t.Fatalf("GET %s leaked conditionally forbidden siding ticket", path)
		}
	}
	code, surveys := webGet(t, ts, "/v1/ui/surveys?status=all", "tok-multi", "")
	if code != http.StatusOK || !strings.Contains(surveys, "ALPHA CONDITIONAL SURVEY") || strings.Contains(surveys, "ALPHA FORBIDDEN BUG SURVEY") {
		t.Fatalf("conditional surveys = %d with wrong rows", code)
	}
	var surveyView web.SurveysData
	if err := json.Unmarshal([]byte(surveys), &surveyView); err != nil || surveyView.AllCount != 1 || surveyView.ActiveCount != 1 {
		t.Fatalf("conditional survey counts included forbidden tickets: all=%d active=%d err=%v", surveyView.AllCount, surveyView.ActiveCount, err)
	}
	code, outbox := webGet(t, ts, "/v1/ui/outbox", "tok-multi", "")
	if code != http.StatusOK {
		t.Fatalf("GET /outbox = %d, want 200", code)
	}
	for _, visible := range []string{"ALPHA CONDITIONAL VISIBLE COMMENT", "ALPHA CONDITIONAL VISIBLE ACTION"} {
		if !strings.Contains(outbox, visible) {
			t.Fatalf("conditional /outbox omitted allowed item %q", visible)
		}
	}
	for _, hidden := range []string{"BETA CONDITIONAL HIDDEN COMMENT", "BETA CONDITIONAL HIDDEN ACTION", "BETA CONDITIONAL HIDDEN PR"} {
		if strings.Contains(outbox, hidden) {
			t.Fatalf("conditional /outbox leaked %q", hidden)
		}
	}
	var outboxView web.OutboxData
	if err := json.Unmarshal([]byte(outbox), &outboxView); err != nil || len(outboxView.PRActions) != 1 {
		t.Fatalf("conditional /outbox PR action count included a forbidden card: %d err=%v", len(outboxView.PRActions), err)
	}

	// A uniform ticket:read denial must make selecting the discoverable siding indistinguishable from
	// selecting a nonexistent one. Discovery still keeps beta in the general source list, but the
	// selected view must not retain its repository metadata or a distinct selection marker.
	// Keep the unrelated alpha-only conditional rule. candidateProjects must remain conservative
	// in that situation, but authoritative siding selection must still recognize beta's uniform deny.
	h.Config().Policy.Rules = slices.DeleteFunc(h.Config().Policy.Rules, func(rule model.PolicyRule) bool {
		return rule.ID == "conditional-beta-pr"
	})
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "uniform-beta-ticket-denial", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Projects: []string{"beta"}, Effect: "forbid",
	})
	for _, route := range []string{"/sidings"} {
		_, denied := webGet(t, ts, "/v1/ui"+route+"?source=beta", "tok-multi", "")
		_, missing := webGet(t, ts, "/v1/ui"+route+"?source=missing", "tok-multi", "")
		if denied != missing {
			n := 0
			for n < len(denied) && n < len(missing) && denied[n] == missing[n] {
				n++
			}
			start := max(0, n-80)
			deniedEnd := min(len(denied), n+160)
			missingEnd := min(len(missing), n+160)
			t.Fatalf("%s denied and nonexistent siding selections differ at %d:\ndenied: %q\nmissing: %q", route, n, denied[start:deniedEnd], missing[start:missingEnd])
		}
		var deniedView web.ExternalData
		if err := json.Unmarshal([]byte(denied), &deniedView); err != nil {
			t.Fatalf("decode %s denied selection: %v", route, err)
		}
		if deniedView.SelectedSidingRepo != "" || deniedView.SelectedSource != "" {
			t.Fatalf("%s denied siding selection retained repo %q / source %q", route, deniedView.SelectedSidingRepo, deniedView.SelectedSource)
		}
	}
}

func TestOutboxBridgePayloadHonorsConditionalTicketRead(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, true)
	h.Config().Bridges = append(h.Config().Bridges, config.BridgeConfig{
		Name: "conditional-link", RemoteURL: "http://unused.invalid", Token: "x",
		Direction: model.BridgeDirectionPush, TrustMode: model.BridgeTrustCross,
		Projects: []string{"alpha"}, Visibilities: []string{model.VisibilityPublic},
	})
	if _, err := h.Store().UpdateProject("alpha", func(p *model.Project) error {
		p.Visibility = model.VisibilityPublic
		return nil
	}); err != nil {
		t.Fatalf("publicize alpha: %v", err)
	}
	publicTicket(t, h, "alpha", "BRIDGE CONDITIONAL PAYLOAD")
	if _, err := h.BridgeSync(context.Background(), "conditional-link"); err != nil {
		t.Fatalf("BridgeSync: %v", err)
	}
	item := pendingBridgeItemFor(t, h, "conditional-link")
	if len(item.Payload.Tickets) != 1 {
		t.Fatalf("held payload tickets = %d, want 1", len(item.Payload.Tickets))
	}

	code, view, _ := webGetOutboxView(t, ts, "tok-alpha", "")
	if code != http.StatusOK || len(view.BridgeOutboxItems) != 1 {
		t.Fatalf("visible bridge payload = %d, bridge items = %d, want 1", code, len(view.BridgeOutboxItems))
	}

	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "forbid-alpha-task-bridge", Principals: []string{"project:alpha"},
		Actions: []string{policy.ActionTicketRead}, Projects: []string{"alpha"},
		Kinds: []string{"task"}, Effect: "forbid",
	})
	code, view, body := webGetOutboxView(t, ts, "tok-alpha", "")
	if code != http.StatusOK {
		t.Fatalf("denied bridge payload GET = %d, want 200", code)
	}
	if len(view.BridgeOutboxItems) != 0 {
		t.Fatalf("conditionally denied bridge payload still lists %d items, want 0", len(view.BridgeOutboxItems))
	}
	for _, secret := range []string{item.ID, "conditional-link"} {
		if strings.Contains(body, secret) {
			t.Fatalf("conditionally denied bridge payload leaked %q", secret)
		}
	}
}

func TestWebFeedbackHidesUndiscoverableLocalSidingMetadata(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, true)
	h.Config().AllowProjects = append(h.Config().AllowProjects, hub.SelfFeedbackProject)
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
		Slug: hub.SelfFeedbackProject, Type: model.BoardTypeExternal,
		Repo: hub.SelfFeedbackRepo, Actor: "test",
	}); err != nil {
		t.Fatalf("AdoptProject(self feedback): %v", err)
	}
	if _, err := h.Store().UpdateProject(hub.SelfFeedbackProject, func(p *model.Project) error {
		p.Kinds = []string{"feedback-secret-kind"}
		p.Visibility = model.VisibilityPublic
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject(self feedback): %v", err)
	}

	for _, auth := range []struct {
		name, cookie, scope string
	}{
		{name: "login-cookie", cookie: "tok-alpha"},
		{name: "trusted-proxy", scope: "alpha"},
	} {
		code, body := webGet(t, ts, "/v1/ui/feedback", auth.cookie, auth.scope)
		if code != http.StatusOK {
			t.Fatalf("%s GET /v1/ui/feedback = %d, want 200", auth.name, code)
		}
		for _, secret := range []string{hub.SelfFeedbackProject, "feedback-secret-kind"} {
			if strings.Contains(body, secret) {
				t.Fatalf("%s GET /v1/ui/feedback leaked local siding metadata %q", auth.name, secret)
			}
		}
		var fb web.FeedbackData
		if err := json.Unmarshal([]byte(body), &fb); err != nil {
			t.Fatalf("%s decode /v1/ui/feedback: %v", auth.name, err)
		}
		if fb.TargetRepo != hub.SelfFeedbackRepo || fb.FallbackIssueURL == "" {
			t.Fatalf("%s /v1/ui/feedback dropped the public GitHub fallback: repo %q url %q", auth.name, fb.TargetRepo, fb.FallbackIssueURL)
		}
	}
}

func TestWebEventReadableRejectsMovedFromAliasFromHiddenProject(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, true)
	created, _, err := h.CreateTicket(hub.CreateTicketInput{
		Project: "beta", Kind: "task", Title: "event alias probe", Actor: "test",
	})
	if err != nil {
		t.Fatalf("CreateTicket(beta): %v", err)
	}
	oldID := created.ID
	_, moved, err := h.MoveTicket(oldID, hub.MoveTicketInput{TargetProject: "alpha", Actor: "test"})
	if err != nil {
		t.Fatalf("MoveTicket(beta->alpha): %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/ui/events", nil)
	req.Header.Set("Authorization", "Bearer tok-alpha")
	gate := srv.newWebReadGateForRequest(req)
	readable := model.Event{Project: "alpha", TicketID: moved.ID, DisplayID: moved.DisplayID()}
	if !srv.webEventReadable(gate, readable) {
		t.Fatalf("canonical destination event was rejected: %+v", readable)
	}
	for _, ev := range []model.Event{
		{Project: "alpha", TicketID: oldID, DisplayID: moved.DisplayID()},
		{Project: "alpha", TicketID: moved.ID, DisplayID: oldID},
	} {
		if srv.webEventReadable(gate, ev) {
			t.Fatalf("event exposed moved-from alias %q: %+v", oldID, ev)
		}
	}
}

// TestWebEventsPolicyRevocationStopsDelivery rechecks policy for every live item on the same SSE
// connection, and suppresses an initially unreadable ticket filter without closing the stream.
func TestWebEventsPolicyRevocationStopsDelivery(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, true)
	alpha, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "SSE POLICY VISIBLE", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket(alpha): %v", err)
	}
	beta, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "SSE POLICY HIDDEN", Actor: "test"})
	if err != nil {
		t.Fatalf("CreateTicket(beta): %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	open := func(path, cookie, scope string) (*http.Response, <-chan string) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+path, nil)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "flapboard_web_token", Value: cookie})
		}
		if scope != "" {
			req.Header.Set("X-Scope-Project", scope)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		lines := make(chan string, 32)
		go func() {
			defer close(lines)
			sc := bufio.NewScanner(resp.Body)
			for sc.Scan() {
				lines <- sc.Text()
			}
		}()
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp, lines
	}
	waitLine := func(lines <-chan string, want string) []string {
		t.Helper()
		deadline := time.After(5 * time.Second)
		var seen []string
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("stream closed waiting for %q; saw %q", want, seen)
				}
				seen = append(seen, line)
				if strings.Contains(line, want) {
					return seen
				}
			case <-deadline:
				t.Fatalf("timed out waiting for %q; saw %q", want, seen)
			}
		}
	}

	resp, live := open("/ui/events", "tok-alpha", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /ui/events = %d, want 200", resp.StatusCode)
	}
	waitLine(live, ": connected")
	first := "SSE before revoke"
	if _, err := h.UpdateTicket(alpha.ID, hub.UpdateTicketInput{Title: &first, Actor: "test"}); err != nil {
		t.Fatalf("UpdateTicket before revoke: %v", err)
	}
	waitLine(live, alpha.ID)

	resp, hidden := open("/ui/events?ticket="+beta.ID, "tok-alpha", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hidden filter GET /ui/events = %d, want 200", resp.StatusCode)
	}
	waitLine(hidden, ": connected")
	resp, proxyHidden := open("/ui/events?ticket="+beta.ID, "", "alpha")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("trusted-proxy hidden filter GET /ui/events = %d, want 200", resp.StatusCode)
	}
	waitLine(proxyHidden, ": connected")

	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "midstream-alpha-revoke", Principals: []string{"project:alpha"}, Actions: []string{policy.ActionTicketRead}, Projects: []string{"alpha"}, Effect: "forbid",
	})
	second := "SSE after revoke"
	if _, err := h.UpdateTicket(alpha.ID, hub.UpdateTicketInput{Title: &second, Actor: "test"}); err != nil {
		t.Fatalf("UpdateTicket after revoke: %v", err)
	}
	hiddenTitle := "SSE hidden beta"
	if _, err := h.UpdateTicket(beta.ID, hub.UpdateTicketInput{Title: &hiddenTitle, Actor: "test"}); err != nil {
		t.Fatalf("UpdateTicket hidden beta: %v", err)
	}
	for _, stream := range []struct {
		name  string
		lines <-chan string
	}{{"live", live}, {"hidden-filter", hidden}, {"trusted-proxy-hidden-filter", proxyHidden}} {
		deadline := time.After(500 * time.Millisecond)
		for draining := true; draining; {
			select {
			case line := <-stream.lines:
				if strings.HasPrefix(line, "data:") && (strings.Contains(line, alpha.ID) || strings.Contains(line, beta.ID)) {
					t.Fatalf("%s delivered a revoked event: %q", stream.name, line)
				}
			case <-deadline:
				draining = false
			}
		}
	}
}

func TestOutboxConditionalRoadmapsDoNotConsumeGateTicketCap(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, true)
	gate, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "alpha", Actor: "test", Kind: "task", Title: "CAP VISIBLE GATE TICKET",
		Ref:        model.ExternalRef{Adapter: "github", Key: "cap/issue#1", Kind: "issue", State: "open", URL: "https://example.test/1"},
		Provenance: "github:cap/issue", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic,
		LifecycleState: "quarantined",
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket(gate): %v", err)
	}
	for i := 0; i < 205; i++ {
		created, err := h.Store().CreateTicket(model.Ticket{
			Project: "alpha", Kind: model.KindRoadmap, Title: fmt.Sprintf("ROADMAP CAP %03d", i),
			Status: "open", Priority: "normal", Reporter: "test", SourceRef: fmt.Sprintf("roadmap.md#item-%d", i),
		})
		if err != nil {
			t.Fatalf("Store.CreateTicket(roadmap %d): %v", i, err)
		}
		if _, err := h.Index().UpsertTicketAndEvent(created, model.Event{
			Type: "ticket.created", Project: created.Project, TicketID: created.ID, DisplayID: created.DisplayID(), Status: created.Status, Kind: created.Kind,
		}, ""); err != nil {
			t.Fatalf("Index.UpsertTicketAndEvent(roadmap %d): %v", i, err)
		}
	}
	// A conditional kind rule forces the Go path. Roadmap rows are outside the Outbox population;
	// they must be removed before the 200-ticket Outbox cap is applied.
	h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
		ID: "conditional-outbox-cap", Actions: []string{policy.ActionTicketRead}, Kinds: []string{"bug"}, Effect: "forbid",
	})
	code, view, body := webGetOutboxView(t, ts, "tok-alpha", "")
	gateListed := false
	for _, q := range view.QuarantinedItems {
		gateListed = gateListed || q.Ticket.Title == gate.Title
	}
	if code != http.StatusOK || !gateListed {
		t.Fatalf("conditional /v1/ui/outbox cap = %d, gate ticket omitted", code)
	}
	if strings.Contains(body, "ROADMAP CAP 204") {
		t.Fatal("conditional /v1/ui/outbox rendered a roadmap ticket")
	}
}

// TestOutboxPendingDecisionsSurviveTicketCapAndCountInSidebar pins two regressions: a gate ticket
// older than 200 newer tickets must stay listed (selection happens before any limit), and the
// sidebar Outbox count must cover every pending decision, not only outgoing comments. Publishing a
// reply afterwards must not hide the gate ticket again.
func TestOutboxPendingDecisionsSurviveTicketCapAndCountInSidebar(t *testing.T) {
	t.Parallel()
	for _, conditional := range []bool{false, true} {
		name := "fast-path"
		if conditional {
			name = "conditional-path"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ts, _, h := newPolicyTestServer(t, true)
			gate, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
				Project: "alpha", Actor: "test", Kind: "task", Title: "PENDING GATE BEYOND CAP",
				Ref:        model.ExternalRef{Adapter: "github", Key: "pending/issue#1", Kind: "issue", State: "open", URL: "https://example.test/pending-1"},
				Provenance: "github:pending/issue", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic,
				LifecycleState: "quarantined",
			})
			if err != nil {
				t.Fatalf("UpsertExternalTicket(gate): %v", err)
			}
			// Newer ordinary tickets push the gate ticket out of the 200 most recently updated rows.
			for i := 0; i < 205; i++ {
				created, err := h.Store().CreateTicket(model.Ticket{
					Project: "alpha", Kind: "task", Title: fmt.Sprintf("NEWER TASK %03d", i),
					Status: "open", Priority: "normal", Reporter: "test",
				})
				if err != nil {
					t.Fatalf("Store.CreateTicket(task %d): %v", i, err)
				}
				if _, err := h.Index().UpsertTicketAndEvent(created, model.Event{
					Type: "ticket.created", Project: created.Project, TicketID: created.ID, DisplayID: created.DisplayID(), Status: created.Status, Kind: created.Kind,
				}, ""); err != nil {
					t.Fatalf("Index.UpsertTicketAndEvent(task %d): %v", i, err)
				}
			}
			if conditional {
				h.Config().Policy.Rules = append(h.Config().Policy.Rules, model.PolicyRule{
					ID: "conditional-pending-cap", Actions: []string{policy.ActionTicketRead}, Kinds: []string{"bug"}, Effect: "forbid",
				})
			}
			requireGate := func(view web.OutboxData, wantCount int) {
				t.Helper()
				listed := false
				for _, q := range view.QuarantinedItems {
					listed = listed || q.Ticket.ID == gate.ID
				}
				if !listed {
					t.Fatalf("gate ticket %s hidden by the ticket cap", gate.ID)
				}
				if view.Sidebar.OutboxCount != wantCount || view.TotalPending != wantCount {
					t.Fatalf("OutboxCount = %d, TotalPending = %d, want %d", view.Sidebar.OutboxCount, view.TotalPending, wantCount)
				}
			}
			code, view, _ := webGetOutboxView(t, ts, "tok-alpha", "")
			if code != http.StatusOK {
				t.Fatalf("GET /v1/ui/outbox = %d, want 200", code)
			}
			requireGate(view, 1)

			parent, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
				Project: "alpha", Actor: "test", Kind: "task", Title: "REPLY PARENT",
				Ref:        model.ExternalRef{Adapter: "github", Key: "pending/issue#2", Kind: "issue", State: "open", URL: "https://example.test/pending-2"},
				Provenance: "github:pending/issue", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic,
			})
			if err != nil {
				t.Fatalf("UpsertExternalTicket(parent): %v", err)
			}
			_, reply, _, err := h.AddComment(parent.ID, hub.AddCommentInput{Body: "published reply", Visibility: model.VisibilityPublic, Actor: "agent"})
			if err != nil {
				t.Fatalf("AddComment: %v", err)
			}
			listsReply := func(v web.OutboxData) bool {
				for _, it := range v.Items {
					if it.Comment.ID == reply.ID {
						return true
					}
				}
				return false
			}
			code, view, _ = webGetOutboxView(t, ts, "tok-alpha", "")
			if code != http.StatusOK {
				t.Fatalf("GET /v1/ui/outbox after reply = %d, want 200", code)
			}
			requireGate(view, 2)
			if !listsReply(view) {
				t.Fatalf("queued reply %s not listed as pending", reply.ID)
			}

			// Publish the reply through the approval path. It must leave the pending set, and the gate
			// ticket that was hidden by the cap must stay visible with the count back to one.
			h.SetCommentPublisher(hub.PublishCommentFunc(func(_ context.Context, _ model.ExternalRef, _ string) (hub.ExternalPublishResult, error) {
				return hub.ExternalPublishResult{ExternalID: "1", ExternalURL: "https://example.test/pending-2#1"}, nil
			}))
			if _, _, err := h.ApproveOutboxComment(context.Background(), parent.ID, reply.ID, hub.ApproveOutboxCommentInput{Actor: "human"}); err != nil {
				t.Fatalf("ApproveOutboxComment: %v", err)
			}
			code, view, _ = webGetOutboxView(t, ts, "tok-alpha", "")
			if code != http.StatusOK {
				t.Fatalf("GET /v1/ui/outbox after approve = %d, want 200", code)
			}
			requireGate(view, 1)
			if listsReply(view) {
				t.Fatalf("published reply %s still listed as pending", reply.ID)
			}
		})
	}
}

func TestWebOutboxReadFailureIsUnavailableNotEmpty(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, true)
	created, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "alpha", Actor: "test", Kind: "task", Title: "OUTBOX FAILED PARENT",
		Ref:        model.ExternalRef{Adapter: "github", Key: "failure/issue#1", Kind: "issue", State: "open", URL: "https://example.test/failure"},
		Provenance: "github:failure/issue", Trust: model.TrustUntrusted, Sensitivity: model.SensitivityPublic,
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	if _, _, _, err := h.AddComment(created.ID, hub.AddCommentInput{Body: "pending body", Visibility: model.VisibilityPublic, Actor: "agent"}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/outbox", nil)
	req.AddCookie(&http.Cookie{Name: "flapboard_web_token", Value: "tok-alpha"})
	gate := srv.newWebReadGateForRequest(req)
	wa := srv.newWebAggregates(gate)
	if err := h.Index().Close(); err != nil {
		t.Fatalf("close index: %v", err)
	}
	_, _, readErr := srv.webOutboxCommentsChecked(wa)
	if readErr == nil {
		t.Fatal("outbox comment read failure was reported as an empty collection")
	}
	sidebar, _ := srv.buildUnifiedSidebarFor(req, "", gate, wa)
	if !sidebar.OutboxUnavailable {
		t.Fatal("sidebar OutboxUnavailable did not retain the failed read")
	}
}

func TestWebOutboxScopedReaderHidesHubPolicyProposal(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, true)
	proposal, err := h.CreatePolicyProposal(hub.CreatePolicyProposalInput{
		Title:      "HUB WIDE SECRET PROPOSAL",
		Rationale:  "not visible to a project-scoped reader",
		ProposedBy: "agent",
		Changes:    map[string]any{"default": "secret"},
	})
	if err != nil {
		t.Fatalf("CreatePolicyProposal: %v", err)
	}

	for _, auth := range []struct{ name, cookie, scope string }{
		{name: "login-cookie", cookie: "tok-alpha"},
		{name: "trusted-proxy", scope: "alpha"},
	} {
		code, scopedView, body := webGetOutboxView(t, ts, auth.cookie, auth.scope)
		if code != http.StatusOK {
			t.Fatalf("%s GET /v1/ui/outbox = %d, want 200", auth.name, code)
		}
		if len(scopedView.PolicyProposals) != 0 {
			t.Fatalf("%s /v1/ui/outbox PolicyProposals = %d, want 0", auth.name, len(scopedView.PolicyProposals))
		}
		if strings.Contains(body, proposal.Title) || strings.Contains(body, proposal.ID) {
			t.Fatalf("%s /v1/ui/outbox leaked hub-level proposal %q", auth.name, proposal.ID)
		}
	}

	code, view, _ := webGetOutboxView(t, ts, "", "")
	proposalListed := false
	for _, p := range view.PolicyProposals {
		proposalListed = proposalListed || p.Proposal.Title == proposal.Title
	}
	if code != http.StatusOK || !proposalListed {
		t.Fatalf("unscoped local GET /v1/ui/outbox = %d, want hub proposal visible", code)
	}
}

func TestWebSurveysReadFailureIsNotRenderedAsEmpty(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, true)
	if err := h.Index().Close(); err != nil {
		t.Fatalf("close index: %v", err)
	}
	code, body := webGet(t, ts, "/v1/ui/surveys", "tok-alpha", "")
	if code < http.StatusInternalServerError {
		t.Fatalf("GET /v1/ui/surveys after read failure = %d %q, want unavailable response rather than measured empty", code, body)
	}
}

func TestVisibleEnabledSidingsUsesConfiguredDiscovery(t *testing.T) {
	t.Parallel()
	_, srv, h := newPolicyTestServer(t, true)
	h.Config().GitHubUpstream.Sidings = []string{"alpha", "beta"}
	if _, err := h.Store().UpdateProject("beta", func(p *model.Project) error {
		p.Visibility = model.VisibilityPublic
		p.Policy = &model.PolicyConfig{Rules: []model.PolicyRule{{
			ID: "beta-undiscoverable", Actions: []string{policy.ActionProjectDiscover}, Effect: "forbid",
		}}}
		return nil
	}); err != nil {
		t.Fatalf("UpdateProject(beta): %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/sidings", nil)
	req.AddCookie(&http.Cookie{Name: "flapboard_web_token", Value: "tok-multi"})
	wa := srv.newWebAggregates(srv.newWebReadGateForRequest(req))
	got := srv.visibleEnabledSidings(wa)
	if !slices.Equal(got, []string{"alpha"}) {
		t.Fatalf("visible enabled sidings = %v, want [alpha]", got)
	}
}

func stringPtrForTest(v string) *string { return &v }

// newRequestBoundaryServer builds alpha and beta with a legacy alpha token, an alpha reporter, an alpha
// maintainer, an alpha viewer and a participant bound only to beta. rules are the hub policy rules.
func newRequestBoundaryServer(t *testing.T, logOut io.Writer, rules []model.PolicyRule) (*httptest.Server, *Server, *hub.Hub) {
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
			{Name: "alpha-agent", Value: "tok-alpha", Project: "alpha"},
			{Name: "rep", Value: "tok-rep", Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleReporter}}},
			{Name: "maint", Value: "tok-maint", Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleMaintainer}}},
			{Name: "view", Value: "tok-view", Bindings: []model.ProjectBinding{{Project: "alpha", Role: model.RoleViewer}}},
			{Name: "beta-only", Value: "tok-beta-only", Bindings: []model.ProjectBinding{{Project: "beta", Role: model.RoleReporter}}},
			{Name: "beta-view", Value: "tok-beta-view", Bindings: []model.ProjectBinding{{Project: "beta", Role: model.RoleViewer}}},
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
	return ts, srv, h
}

// fileBoundaryRequest files a request on alpha through token and returns its ID.
func fileBoundaryRequest(t *testing.T, ts *httptest.Server, token, title string) string {
	t.Helper()
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", token, "", map[string]any{
		"project": "alpha", "kind": "question", "title": title, "type": "decision",
	})
	if code != http.StatusCreated {
		t.Fatalf("file request as %s = %d %v, want 201", token, code, out)
	}
	id, _ := out["id"].(string)
	return id
}

// expectDenied asserts that the request is refused with a 403 policy_denied response.
func expectDenied(t *testing.T, label string, ts *httptest.Server, method, path, token string, body any) {
	t.Helper()
	code, out := doBindingReq(t, ts, method, path, token, "", body)
	if code != http.StatusForbidden || out["code"] != "policy_denied" {
		t.Errorf("%s = %d %v, want 403 policy_denied", label, code, out)
	}
}

// TestRequestBoundaryRefusesOtherRequesterAndNonRequestWrites: a reporter bound to alpha, with no
// ticket:update, is refused on another requester's request for every write route, and on its own
// request for every PATCH key outside the request fields and every comment, watcher, ack and PR route.
func TestRequestBoundaryRefusesOtherRequesterAndNonRequestWrites(t *testing.T) {
	t.Parallel()
	ts, _, _ := newRequestBoundaryServer(t, nil, nil)

	// Another requester: the maintainer filed this request, so the reporter is not its requester.
	other := fileBoundaryRequest(t, ts, "tok-maint", "maintainer request")
	expectDenied(t, "reporter PATCH other request title", ts, http.MethodPatch, "/v1/tickets/"+other, "tok-rep", map[string]any{"title": "hijack"})
	// Same-project move is refused by the policy before the store is touched (the reporter is not bound to beta).
	expectDenied(t, "reporter move other request", ts, http.MethodPost, "/v1/tickets/"+other+"/move", "tok-rep", map[string]any{"project": "alpha"})

	// Own request: the reporter is the requester, so request fields pass but nothing else does.
	own := fileBoundaryRequest(t, ts, "tok-rep", "reporter request")
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+own, "tok-rep", "", map[string]any{"title": "own rename"}); code != http.StatusOK {
		t.Fatalf("own request title PATCH = %d %v, want 200", code, out)
	}
	for _, body := range []map[string]any{
		{"remove_watchers": []string{"human:x"}},
		{"add_excluded_targets": []string{"ALPHA-1"}},
		{"remove_excluded_targets": []string{"ALPHA-1"}},
		{"add_depends_on": []string{"ALPHA-1"}},
		{"remove_depends_on": []string{"ALPHA-1"}},
		{"add_watchers": nil},
		{"follow_up_of": nil},
		{"draft": false},
		{"reping": false},
		{"title": "mixed", "add_depends_on": []string{"ALPHA-1"}},
	} {
		expectDenied(t, fmt.Sprintf("own request PATCH %v", body), ts, http.MethodPatch, "/v1/tickets/"+own, "tok-rep", body)
	}
	expectDenied(t, "own request move", ts, http.MethodPost, "/v1/tickets/"+own+"/move", "tok-rep", map[string]any{"project": "alpha"})

	code, cm := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+own+"/comments", "tok-rep", "", map[string]any{"body": "my note"})
	if code != http.StatusCreated {
		t.Fatalf("reporter comment = %d %v, want 201", code, cm)
	}
	cid, _ := cm["id"].(string)
	for _, body := range []map[string]any{{"body": "edited"}, {"resolved": true}, {"close_issue": true}} {
		expectDenied(t, fmt.Sprintf("comment PATCH %v", body), ts, http.MethodPatch, "/v1/tickets/"+own+"/comments/"+cid, "tok-rep", body)
	}
	expectDenied(t, "watcher add", ts, http.MethodPost, "/v1/tickets/"+own+"/watchers", "tok-rep", map[string]any{"watchers": []string{"human:x"}})
	expectDenied(t, "watcher remove", ts, http.MethodDelete, "/v1/tickets/"+own+"/watchers", "tok-rep", map[string]any{"watchers": []string{"human:x"}})
	expectDenied(t, "acknowledgment", ts, http.MethodPost, "/v1/tickets/"+own+"/ack", "tok-rep", nil)
	expectDenied(t, "PR action", ts, http.MethodPost, "/v1/tickets/"+own+"/pr-actions", "tok-rep", map[string]any{"type": "review"})
}

// TestRequestBoundaryMaintainFallbackNeedsBoundRequester: a matching requester with no reporter or
// maintainer pair on the ticket's project is refused on request fields even with an allow rule for
// request:maintain, and a non-binding requester is not evaluated against request:maintain at all.
func TestRequestBoundaryMaintainFallbackNeedsBoundRequester(t *testing.T) {
	t.Parallel()
	rules := []model.PolicyRule{{ID: "beta-maintain", Principals: []string{"participant:beta-only"}, Actions: []string{"request:maintain"}, Effect: "allow"}}
	ts, _, h := newRequestBoundaryServer(t, nil, rules)
	// beta-view is a viewer on beta: bound to the ticket's project but not a reporter/maintainer pair.
	tk, _, err := h.FileRequest(hub.FileRequestInput{
		Ticket:    hub.CreateTicketInput{Project: "beta", Kind: "question", Title: "beta-view request", Actor: "test"},
		Type:      "decision",
		Principal: "participant:beta-view",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	expectDenied(t, "no-pair requester PATCH with request:maintain allow", ts, http.MethodPatch, "/v1/tickets/"+tk.ID, "tok-beta-view", map[string]any{"title": "renamed"})

	// A non-binding requester (project-kind legacy token) takes the unchanged ticket:update path: no
	// request:maintain decision is evaluated, so the request-field PATCH is not refused by the fallback.
	legacy := fileBoundaryRequest(t, ts, "tok-alpha", "legacy request")
	if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+legacy, "tok-alpha", "", map[string]any{"title": "legacy renamed"}); code != http.StatusOK {
		t.Fatalf("non-binding requester PATCH = %d %v, want 200", code, out)
	}
}

// TestRequestBoundaryTicketUpdateAllowKeepsAnyField: a participant with no pair on the ticket's project
// still PATCHes every field, including non-request keys, when an explicit ticket:update allow names it.
func TestRequestBoundaryTicketUpdateAllowKeepsAnyField(t *testing.T) {
	t.Parallel()
	rules := []model.PolicyRule{{ID: "beta-view-update", Principals: []string{"participant:beta-view"}, Actions: []string{"ticket:update"}, Effect: "allow"}}
	ts, _, h := newRequestBoundaryServer(t, nil, rules)
	_, dep := fileAlpha(t, ts, "tok-maint", "")
	tk, _, err := h.FileRequest(hub.FileRequestInput{
		Ticket:    hub.CreateTicketInput{Project: "beta", Kind: "question", Title: "allowed request", Actor: "test"},
		Type:      "decision",
		Principal: "participant:beta-view",
	})
	if err != nil {
		t.Fatalf("FileRequest: %v", err)
	}
	for _, body := range []map[string]any{{"title": "renamed"}, {"add_depends_on": []string{dep}}} {
		if code, out := doBindingReq(t, ts, http.MethodPatch, "/v1/tickets/"+tk.ID, "tok-beta-view", "", body); code != http.StatusOK {
			t.Fatalf("allowed participant PATCH %v = %d %v, want 200", body, code, out)
		}
	}
}

// TestRequestMaintainRefusalRecordsOneDecision: each refused PATCH records exactly one audit decision
// and writes one 403. The helper is called directly with its own audit slot.
func TestRequestMaintainRefusalRecordsOneDecision(t *testing.T) {
	t.Parallel()
	denyRep := []model.PolicyRule{{ID: "rep-no-update", Principals: []string{"participant:rep"}, Actions: []string{"ticket:update"}, Effect: "deny"}}
	allowMaint := []model.PolicyRule{{ID: "beta-maintain", Principals: []string{"participant:beta-view"}, Actions: []string{"request:maintain"}, Effect: "allow"}}
	cases := []struct {
		name      string
		rules     []model.PolicyRule
		project   string // project the request is filed on
		requester string // ID the request is filed under
		token     string
	}{
		{"other requester", nil, "alpha", "participant:maint", "tok-rep"},
		{"deny carried to request:maintain", denyRep, "alpha", "participant:rep", "tok-rep"},
		{"no pair with allow rule", allowMaint, "beta", "participant:beta-view", "tok-beta-view"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts, srv, h := newRequestBoundaryServer(t, nil, c.rules)
			_ = ts
			tk, _, err := h.FileRequest(hub.FileRequestInput{
				Ticket:    hub.CreateTicketInput{Project: c.project, Kind: "question", Title: "refused", Actor: "test"},
				Type:      "decision",
				Principal: c.requester,
			})
			if err != nil {
				t.Fatalf("FileRequest: %v", err)
			}
			rec := httptest.NewRecorder()
			slot := &auditSlot{}
			r := httptest.NewRequest(http.MethodPatch, "/v1/tickets/"+tk.ID, nil)
			r.Header.Set("Authorization", "Bearer "+c.token)
			r = r.WithContext(context.WithValue(r.Context(), auditSlotKey{}, slot))
			ok := srv.enforceUpdateTicketPolicy(rec, r, tk.ID, map[string]json.RawMessage{"title": json.RawMessage(`"x"`)})
			if ok || rec.Code != http.StatusForbidden {
				t.Fatalf("refused PATCH = ok %v status %d, want refused 403", ok, rec.Code)
			}
			if slot.decisions != 1 {
				t.Fatalf("audit decisions = %d, want exactly 1", slot.decisions)
			}
		})
	}
}

// TestGrantedResponseLeavesGateDecisionsUnchanged: recording a granted response changes no require_human,
// outbox (reply/publish) or policy approval decision for any caller, and a public response is refused with 400.
func TestGrantedResponseLeavesGateDecisionsUnchanged(t *testing.T) {
	t.Parallel()
	rules := []model.PolicyRule{{ID: "maint-reply-human", Principals: []string{"participant:maint"}, Actions: []string{"gate:reply"}, Effect: "require_human"}}
	ts, srv, _ := newRequestBoundaryServer(t, nil, rules)
	code, out := doBindingReq(t, ts, http.MethodPost, "/v1/requests", "tok-rep", "", map[string]any{
		"project": "alpha", "kind": "question", "title": "approve it", "type": "approval",
	})
	if code != http.StatusCreated {
		t.Fatalf("file approval request = %d %v", code, out)
	}
	id, _ := out["id"].(string)
	res := policy.Resource{Project: "alpha", TicketID: id}
	principalFor := func(token string) policy.Principal {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		return srv.principalFromRequest(r)
	}
	principals := []policy.Principal{policy.HumanPrincipal(), principalFor("tok-maint"), principalFor("tok-rep")}
	actions := []string{policy.ActionGateReply, policy.ActionGatePublish, policy.ActionPolicyApprove, policy.ActionTicketUpdate, policy.ActionRequestMaintain}
	snapshot := func() map[string]policy.Decision {
		out := map[string]policy.Decision{}
		for _, p := range principals {
			for _, a := range actions {
				out[p.ID+" "+a] = srv.policyEngine().Evaluate(context.Background(), policy.Request{Principal: p, Action: a, Resource: res})
			}
		}
		return out
	}
	before := snapshot()
	sawRequireHuman := false
	for _, d := range before {
		if d.Effect == policy.EffectRequireHuman {
			sawRequireHuman = true
		}
	}
	if !sawRequireHuman {
		t.Fatalf("fixture has no require_human decision to protect")
	}

	if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/responses", "tok-maint", "", map[string]any{
		"body": "public", "outcome": "granted", "respondent": "human:owner", "visibility": "public",
	}); code != http.StatusBadRequest {
		t.Fatalf("public response = %d %v, want 400", code, out)
	}
	if code, out := doBindingReq(t, ts, http.MethodPost, "/v1/tickets/"+id+"/responses", "tok-maint", "", map[string]any{
		"body": "yes", "outcome": "granted", "respondent": "human:owner",
	}); code != http.StatusCreated {
		t.Fatalf("granted response = %d %v, want 201", code, out)
	}
	after := snapshot()
	if !reflect.DeepEqual(before, after) {
		for k := range before {
			if !reflect.DeepEqual(before[k], after[k]) {
				t.Errorf("decision %q changed by granted response: before %+v after %+v", k, before[k], after[k])
			}
		}
	}
}

func TestDependencyDeclarationPrincipalComesFromTokenNotActor(t *testing.T) {
	t.Parallel()
	ts, token, h := newTestServer(t, false)
	code, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", token, "human:matt", "", map[string]any{"slug": "dotfiles"})
	if code != http.StatusCreated {
		t.Fatalf("adopt status = %d", code)
	}
	code, aBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:dotfiles/agent", "", map[string]any{
		"project": "dotfiles", "kind": "task", "title": "a",
	})
	if code != http.StatusCreated {
		t.Fatalf("create a status = %d", code)
	}
	var a model.Ticket
	_ = json.Unmarshal(aBody, &a)

	code, bBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:dotfiles/agent", "", map[string]any{
		"project": "dotfiles", "kind": "task", "title": "b", "depends_on": []string{a.ID},
	})
	if code != http.StatusCreated {
		t.Fatalf("create b status = %d (%s)", code, string(bBody))
	}
	var b model.Ticket
	_ = json.Unmarshal(bBody, &b)

	raw, _, err := h.Store().GetTicket(b.ID)
	if err != nil {
		t.Fatalf("store GetTicket: %v", err)
	}
	if len(raw.DependencyDeclarations) != 1 {
		t.Fatalf("want 1 declaration, got %+v", raw.DependencyDeclarations)
	}
	d := raw.DependencyDeclarations[0]
	if d.Actor != "project:dotfiles/agent" || d.Project != "dotfiles" {
		t.Fatalf("declaration attribution = %+v", d)
	}
	if d.Principal != "hub:test" {
		t.Fatalf("principal must be token-derived, not X-Actor: %+v", d)
	}
	if bytes.Contains(bBody, []byte("dependency_declarations")) || bytes.Contains(bBody, []byte("principal")) {
		t.Fatalf("declarations leaked into ticket JSON: %s", bBody)
	}
}

func TestDependencyPatchPrincipalComesFromTokenNotActor(t *testing.T) {
	t.Parallel()
	ts, token, h := newTestServer(t, false)
	code, _ := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/projects", token, "human:matt", "", map[string]any{"slug": "dotfiles"})
	if code != http.StatusCreated {
		t.Fatalf("adopt status = %d", code)
	}
	code, aBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:dotfiles/agent", "", map[string]any{
		"project": "dotfiles", "kind": "task", "title": "a",
	})
	if code != http.StatusCreated {
		t.Fatalf("create a status = %d", code)
	}
	var a model.Ticket
	_ = json.Unmarshal(aBody, &a)
	code, bBody := doReq(t, ts.Client(), http.MethodPost, ts.URL+"/v1/tickets", token, "project:dotfiles/agent", "", map[string]any{
		"project": "dotfiles", "kind": "task", "title": "b",
	})
	if code != http.StatusCreated {
		t.Fatalf("create b status = %d", code)
	}
	var b model.Ticket
	_ = json.Unmarshal(bBody, &b)

	code, patchBody := doReq(t, ts.Client(), http.MethodPatch, ts.URL+"/v1/tickets/"+b.ID, token, "project:dotfiles/reviewer", "", map[string]any{
		"add_depends_on": []string{a.ID},
	})
	if code != http.StatusOK {
		t.Fatalf("patch status = %d (%s)", code, string(patchBody))
	}
	raw, _, err := h.Store().GetTicket(b.ID)
	if err != nil {
		t.Fatalf("store GetTicket: %v", err)
	}
	if len(raw.DependencyDeclarations) != 1 {
		t.Fatalf("want 1 declaration, got %+v", raw.DependencyDeclarations)
	}
	d := raw.DependencyDeclarations[0]
	if d.Actor != "project:dotfiles/reviewer" || d.Project != "dotfiles" || d.Principal != "hub:test" {
		t.Fatalf("PATCH declaration attribution = %+v", d)
	}
	if bytes.Contains(patchBody, []byte("dependency_declarations")) || bytes.Contains(patchBody, []byte("principal")) {
		t.Fatalf("declarations leaked into PATCH JSON: %s", patchBody)
	}
}

func tg7cDeclFor(t *testing.T, h *hub.Hub, id, target string) model.DependencyDeclaration {
	t.Helper()
	raw, _, err := h.Store().GetTicket(id)
	if err != nil {
		t.Fatalf("store GetTicket %s: %v", id, err)
	}
	for _, d := range raw.DependencyDeclarations {
		if d.Target == target {
			return d
		}
	}
	t.Fatalf("no declaration for %s on %s: %+v", target, id, raw.DependencyDeclarations)
	return model.DependencyDeclaration{}
}

func TestDependencyHTTPExactPrincipalAndActorAcrossTokenKinds(t *testing.T) {
	t.Parallel()
	const (
		adminTok = "fb_admin_unscoped"
		boundTok = "fb_bound_participant"
		alphaTok = "fb_alpha_scoped"
	)
	ts, h := newScopedTestServer(t, []config.TokenEntry{
		{Name: "admin", Value: adminTok},
		{Name: "bound", Value: boundTok, Bindings: []model.ProjectBinding{{Project: "dotfiles", Role: "maintainer"}}},
		{Name: "alpha-jail", Value: alphaTok, Project: "alpha"},
	})
	client := ts.Client()
	for _, slug := range []string{"dotfiles", "alpha"} {
		code, body := doReq(t, client, http.MethodPost, ts.URL+"/v1/projects", adminTok, "human:admin", "", map[string]any{"slug": slug})
		if code != http.StatusCreated {
			t.Fatalf("adopt %s: %d %s", slug, code, body)
		}
	}
	code, aBody := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", adminTok, "project:dotfiles/agent", "", map[string]any{"project": "dotfiles", "kind": "task", "title": "a"})
	if code != http.StatusCreated {
		t.Fatalf("create a: %d %s", code, aBody)
	}
	var a model.Ticket
	_ = json.Unmarshal(aBody, &a)
	code, xBody := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", adminTok, "project:alpha/agent", "", map[string]any{"project": "alpha", "kind": "task", "title": "x"})
	if code != http.StatusCreated {
		t.Fatalf("create x: %d %s", code, xBody)
	}
	var x model.Ticket
	_ = json.Unmarshal(xBody, &x)

	// Unscoped token with a cross-project X-Actor: hub principal, sent actor.
	code, body := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", adminTok, "project:alpha/agent", "", map[string]any{"project": "dotfiles", "kind": "task", "title": "admin dep", "depends_on": []string{a.ID}})
	if code != http.StatusCreated {
		t.Fatalf("admin create: %d %s", code, body)
	}
	var adminTk model.Ticket
	_ = json.Unmarshal(body, &adminTk)
	if d := tg7cDeclFor(t, h, adminTk.ID, a.ID); d.Principal != "hub:admin" || d.Actor != "project:alpha/agent" || d.Project != "dotfiles" {
		t.Fatalf("unscoped create declaration = %+v", d)
	}

	// Binding token with a bound-project X-Actor: participant principal, sent actor.
	code, boundBody := doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", boundTok, "project:dotfiles/agent", "", map[string]any{"project": "dotfiles", "kind": "task", "title": "bound dep", "depends_on": []string{a.ID}})
	if code != http.StatusCreated {
		t.Fatalf("bound create: %d %s", code, boundBody)
	}
	var boundTk model.Ticket
	_ = json.Unmarshal(boundBody, &boundTk)
	if d := tg7cDeclFor(t, h, boundTk.ID, a.ID); d.Principal != "participant:bound" || d.Actor != "project:dotfiles/agent" {
		t.Fatalf("bound create declaration = %+v (boundTk=%s adminTk=%s body=%s)", d, boundTk.ID, adminTk.ID, boundBody)
	}

	// Binding token write omitting X-Actor: the server fills the actor, the principal is the token's participant.
	code, body = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", boundTok, "", "", map[string]any{"project": "dotfiles", "kind": "task", "title": "bound no-actor dep", "depends_on": []string{a.ID}})
	if code != http.StatusCreated {
		t.Fatalf("bound no-actor create: %d %s", code, body)
	}
	var boundNoActor model.Ticket
	_ = json.Unmarshal(body, &boundNoActor)
	if d := tg7cDeclFor(t, h, boundNoActor.ID, a.ID); d.Principal != "participant:bound" || d.Actor != "participant:bound" {
		t.Fatalf("bound no-actor declaration = %+v", d)
	}

	// Binding token PATCH: principal from token, actor sent.
	code, body = doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+adminTk.ID, boundTok, "project:dotfiles/agent", "", map[string]any{"remove_depends_on": []string{a.ID}})
	if code != http.StatusOK {
		t.Fatalf("bound remove: %d %s", code, body)
	}
	code, body = doReq(t, client, http.MethodPatch, ts.URL+"/v1/tickets/"+adminTk.ID, boundTok, "project:dotfiles/agent", "", map[string]any{"add_depends_on": []string{a.ID}})
	if code != http.StatusOK {
		t.Fatalf("bound patch add: %d %s", code, body)
	}
	if d := tg7cDeclFor(t, h, adminTk.ID, a.ID); d.Principal != "participant:bound" || d.Actor != "project:dotfiles/agent" {
		t.Fatalf("bound PATCH declaration = %+v", d)
	}

	// Single-project scoped token omitting X-Actor: server fills the actor, principal is the token's project.
	code, body = doReq(t, client, http.MethodPost, ts.URL+"/v1/tickets", alphaTok, "", "", map[string]any{"project": "alpha", "kind": "task", "title": "alpha dep", "depends_on": []string{x.ID}})
	if code != http.StatusCreated {
		t.Fatalf("scoped create: %d %s", code, body)
	}
	var alphaTk model.Ticket
	_ = json.Unmarshal(body, &alphaTk)
	if d := tg7cDeclFor(t, h, alphaTk.ID, x.ID); d.Principal != "project:alpha" || d.Actor != "project:alpha/agent" {
		t.Fatalf("scoped create declaration = %+v", d)
	}

	// POST /v1/requests: requester principal is the token's, the declaration follows the same rule.
	code, body = doReq(t, client, http.MethodPost, ts.URL+"/v1/requests", adminTok, "project:dotfiles/agent", "", map[string]any{"project": "dotfiles", "kind": "question", "title": "req", "type": "decision", "depends_on": []string{a.ID}})
	if code != http.StatusCreated {
		t.Fatalf("request create: %d %s", code, body)
	}
	var reqTk model.Ticket
	_ = json.Unmarshal(body, &reqTk)
	if d := tg7cDeclFor(t, h, reqTk.ID, a.ID); d.Principal != "hub:admin" || d.Actor != "project:dotfiles/agent" {
		t.Fatalf("request declaration = %+v", d)
	}
	for _, b := range [][]byte{body, boundBody} {
		if bytes.Contains(b, []byte("dependency_declarations")) || bytes.Contains(b, []byte(`"principal"`)) {
			t.Fatalf("declarations leaked into JSON: %s", b)
		}
	}
}

// TestTicketPageGraphExpansionHidesInaccessibleNeighbours checks that the ticket page's one-level
// expansion (TG-10) never discloses a hidden neighbour, whether reached through a visible prerequisite
// or requested directly as graph_expand.
func TestTicketPageGraphExpansionHidesInaccessibleNeighbours(t *testing.T) {
	t.Parallel()
	ts, _, h := newPolicyTestServer(t, false)
	hiddenBase, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Title: "hidden base", Kind: "task", Actor: "test"})
	visible, _, _ := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "visible mid", Kind: "task", Actor: "test", DependsOn: []string{hiddenBase.ID}})
	root, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Title: "root", Kind: "task", Actor: "test", DependsOn: []string{visible.ID}})
	if err != nil {
		t.Fatalf("CreateTicket root: %v", err)
	}
	get := func(path string) (int, []byte) {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
		req.Header.Set("Authorization", "Bearer tok-alpha")
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(resp.Body)
		return resp.StatusCode, buf.Bytes()
	}
	// GraphView.ExpandID and RefreshHref echo the caller's own graph_expand value back; the leak check ignores those echoes and looks at everything else.
	disclosed := func(body []byte, id string) bool {
		var p web.TicketPageData
		if err := json.Unmarshal(body, &p); err != nil {
			t.Fatalf("decode /v1/ui/tickets: %v", err)
		}
		if p.GraphView != nil {
			p.GraphView.ExpandID = ""
			p.GraphView.RefreshHref = ""
		}
		b, _ := json.Marshal(p)
		return bytes.Contains(b, []byte(id))
	}
	code, body := get("/v1/ui/tickets/" + root.ID + "?graph_expand=" + visible.ID)
	if code != http.StatusOK {
		t.Fatalf("expanded page status = %d", code)
	}
	if disclosed(body, hiddenBase.ID) {
		t.Fatalf("hidden neighbour %s disclosed through one-level expansion", hiddenBase.ID)
	}
	// The visible neighbour's only prerequisite is hidden: the expansion is open and honestly partial, not empty.
	var page web.TicketPageData
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("decode /v1/ui/tickets/%s: %v", root.ID, err)
	}
	var expanded *web.TicketGraphRow
	if page.GraphView != nil {
		for gi := range page.GraphView.Prereqs {
			for ri := range page.GraphView.Prereqs[gi].Rows {
				if row := &page.GraphView.Prereqs[gi].Rows[ri]; row.ID == visible.ID {
					expanded = row
				}
			}
		}
	}
	if expanded == nil || !expanded.Expanded || !expanded.SubPartial {
		t.Fatalf("expansion of visible neighbour missing or not reported as partial: %+v", expanded)
	}
	code, body = get("/v1/ui/tickets/" + root.ID + "?graph_expand=" + hiddenBase.ID)
	if code != http.StatusOK {
		t.Fatalf("hidden expand status = %d", code)
	}
	if disclosed(body, hiddenBase.ID) {
		t.Fatalf("hidden ticket %s disclosed by graph_expand", hiddenBase.ID)
	}
}

// newWebRoadmapApprovalFixture builds a Web-enabled server with consumers partner (an audience member)
// and outsider (not in the audience). Project demo has a public and a private source entry and one
// pending partners version. It returns the server, the test server, the hub and the pending hash.
func newWebRoadmapApprovalFixture(t *testing.T) (*Server, *httptest.Server, *hub.Hub, string) {
	t.Helper()
	srv, ts := newConsumerTestServer(t, []config.ConsumerConfig{
		// Unbound consumers: a consumer bound to demo's project list would count as its owner.
		{Name: "partner"},
		{Name: "outsider"},
	})
	h := srv.hub
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "demo", Actor: "test"}); err != nil {
		t.Fatalf("AdoptProject(demo): %v", err)
	}
	writeCharterSharing(t, h, "demo", "repositories: [acme/demo]\nroadmap_source: acme/demo\nroadmap_audiences:\n  - name: partners\n    principals: [human:partner]\n")
	if _, err := h.SyncRoadmap("demo", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "src-pub", Title: "Source public item", Section: "Now", Visibility: "public"},
		{RepoKey: "src-priv", Title: "Source secret item", Section: "Now", Visibility: "private"},
	}}); err != nil {
		t.Fatalf("SyncRoadmap: %v", err)
	}
	res, err := h.PublishAudienceVersion("demo", "partners", model.RoadmapSnapshot{Entries: []model.RoadmapEntry{
		{RepoKey: "ver", Title: "Pending plan", Section: "Next", Visibility: "public"},
		{RepoKey: "ver2", Title: "Second plan", Section: "Next", Visibility: "public"},
	}}, "test")
	if err != nil {
		t.Fatalf("PublishAudienceVersion: %v", err)
	}
	return srv, ts, h, res.ContentHash
}

// pendingAudienceHash returns the pending content hash for demo/partners, or "" when none is pending.
func pendingAudienceHash(t *testing.T, h *hub.Hub) string {
	t.Helper()
	listing, err := h.AudienceVersionListing("demo")
	if err != nil {
		t.Fatalf("AudienceVersionListing: %v", err)
	}
	for _, aud := range listing.Audiences {
		if aud.Name == "partners" && aud.Pending != nil {
			return aud.Pending.Publication.ContentHash
		}
	}
	return ""
}

// approvedAudienceHash returns the approved content hash for demo/partners, or "" when none is approved.
func approvedAudienceHash(t *testing.T, h *hub.Hub) string {
	t.Helper()
	recs, err := h.Store().LoadServableAudienceRecords("demo", "partners")
	if err != nil {
		t.Fatalf("LoadServableAudienceRecords: %v", err)
	}
	if recs.Approved == nil {
		return ""
	}
	return recs.Approved.Publication.ContentHash
}

// pageBody reads a response body and closes it.
func pageBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	var b strings.Builder
	if _, err := io.Copy(&b, resp.Body); err != nil {
		t.Fatalf("read body: %v", err)
	}
	return b.String()
}

// postApprove submits the approval form with the given client, headers and hash.
func postApprove(t *testing.T, ts *httptest.Server, c *http.Client, hdr map[string]string, hash string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/ui/roadmap/demo/versions/partners/approve", strings.NewReader(url.Values{"content_hash": {hash}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("POST approve: %v", err)
	}
	_ = resp.Body.Close()
	return resp
}

// TestWebRoadmapApproveHostAdminOnly (c1): only a host-administrator session approves, a cross-origin
// form is refused, and a stale hash gets 409 while the pending version stays. A successful approval
// writes approved.json and removes the pending version.
func TestWebRoadmapApproveHostAdminOnly(t *testing.T) {
	t.Parallel()
	srv, ts, h, hash := newWebRoadmapApprovalFixture(t)
	refused := func(resp *http.Response) bool {
		return resp.StatusCode >= 400 && resp.StatusCode < 500
	}
	if resp := postApprove(t, ts, ts.Client(), map[string]string{"Authorization": "Bearer agent-tok"}, hash); !refused(resp) {
		t.Fatalf("agent token approve status=%d, want 4xx", resp.StatusCode)
	}
	if resp := postApprove(t, ts, ts.Client(), nil, hash); !refused(resp) {
		t.Fatalf("anonymous approve status=%d, want 4xx", resp.StatusCode)
	}
	partner := mintConsumerClient(t, ts, srv, "partner")
	if resp := postApprove(t, ts, partner, nil, hash); !refused(resp) {
		t.Fatalf("consumer human session approve status=%d, want 4xx", resp.StatusCode)
	}
	admin := mintHumanSessionClient(t, ts, srv)
	if resp := postApprove(t, ts, admin, map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"}, hash); !refused(resp) {
		t.Fatalf("cross-origin approve status=%d, want 4xx", resp.StatusCode)
	}
	if got := approvedAudienceHash(t, h); got != "" {
		t.Fatalf("refused approvals wrote approved.json with hash %s", got)
	}
	if got := pendingAudienceHash(t, h); got != hash {
		t.Fatalf("refused approvals changed pending hash: got %q want %q", got, hash)
	}

	if resp := postApprove(t, ts, admin, nil, "sha256:stale"); resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale hash status=%d, want 409", resp.StatusCode)
	}
	if got := approvedAudienceHash(t, h); got != "" {
		t.Fatalf("stale approval wrote approved.json")
	}
	if got := pendingAudienceHash(t, h); got != hash {
		t.Fatalf("stale approval removed or changed pending version: got %q want %q", got, hash)
	}

	resp := postApprove(t, ts, admin, nil, hash)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/projects/demo/roadmap" {
		t.Fatalf("admin approval status=%d location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if got := approvedAudienceHash(t, h); got != hash {
		t.Fatalf("admin approval approved hash %q, want %q", got, hash)
	}
	if got := pendingAudienceHash(t, h); got != "" {
		t.Fatalf("admin approval left pending version %q", got)
	}
}

// roadmapProjectView GETs /v1/ui/roadmap?project={slug} as client and decodes the selected section
// with the sidebar roadmap count. The HTML page presents the same model; assertions read the model.
func roadmapProjectView(t *testing.T, client *http.Client, base, slug string) (web.RoadmapSection, int) {
	t.Helper()
	resp, err := client.Get(base + "/v1/ui/roadmap?project=" + slug)
	if err != nil {
		t.Fatalf("GET /v1/ui/roadmap?project=%s: %v", slug, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/ui/roadmap?project=%s status=%d", slug, resp.StatusCode)
	}
	var view web.RoadmapData
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil {
		t.Fatalf("decode roadmap view: %v", err)
	}
	for _, sec := range view.Sections {
		if sec.Slug == slug {
			return sec, view.Sidebar.RoadmapCount
		}
	}
	t.Fatalf("roadmap view for %s has no section", slug)
	return web.RoadmapSection{}, 0
}

// roadmapEntryTitleSet returns the entry titles of one decoded roadmap section.
func roadmapEntryTitleSet(sec web.RoadmapSection) []string {
	titles := make([]string, 0, len(sec.Entries))
	for _, e := range sec.Entries {
		titles = append(titles, e.Title)
	}
	return titles
}

// TestWebRoadmapSelectedViewAudienceMember (c2): an audience member's roadmap view and sidebar count
// show exactly the approved audience view, its projected hash and publication metadata, and no
// verification reason; a non-member sees only the public source view.
func TestWebRoadmapSelectedViewAudienceMember(t *testing.T) {
	t.Parallel()
	srv, ts, h, hash := newWebRoadmapApprovalFixture(t)
	admin := mintHumanSessionClient(t, ts, srv)
	if resp := postApprove(t, ts, admin, nil, hash); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("approve status=%d", resp.StatusCode)
	}
	if _, err := h.RecordRoadmapVerification("demo", "partners", hash, model.VerificationVerified, ""); err != nil {
		t.Fatalf("RecordRoadmapVerification: %v", err)
	}

	partner := mintConsumerClient(t, ts, srv, "partner")
	sec, count := roadmapProjectView(t, partner, ts.URL, "demo")
	if !strings.Contains(sec.ViewLabel, "partners") {
		t.Fatalf("partner view label = %q", sec.ViewLabel)
	}
	titles := roadmapEntryTitleSet(sec)
	for _, want := range []string{"Source public item", "Pending plan", "Second plan"} {
		if !slices.Contains(titles, want) {
			t.Fatalf("partner view lacks entry %q: %v", want, titles)
		}
	}
	if slices.Contains(titles, "Source secret item") {
		t.Fatal("partner view shows a private source entry")
	}
	if sec.Verification.Status != model.VerificationVerified {
		t.Fatalf("partner verification = %q, want verified", sec.Verification.Status)
	}
	if count != 3 {
		t.Fatalf("partner sidebar count = %d, want the selected view count of 3", count)
	}

	// The projected hash and publication time are exposed as publication metadata.
	recs, err := h.Store().LoadServableAudienceRecords("demo", "partners")
	if err != nil || recs.Approved == nil {
		t.Fatalf("load approved version: %v", err)
	}
	indexed, err := h.Index().ListRoadmapEntries("demo")
	if err != nil {
		t.Fatalf("ListRoadmapEntries: %v", err)
	}
	var rows []model.RoadmapEntry
	for _, e := range indexed {
		if e.Visibility == "public" {
			e.SyncedAt = time.Time{}
			rows = append(rows, e)
		}
	}
	for _, e := range recs.Approved.Snapshot.Entries {
		e.SyncedAt = recs.Approved.Publication.PublishedAt
		rows = append(rows, e)
	}
	projected, err := h.RoadmapEntriesHash(rows)
	if err != nil {
		t.Fatalf("RoadmapEntriesHash: %v", err)
	}
	if sec.ContentHash != projected {
		t.Fatalf("partner content hash = %q, want projected %q", sec.ContentHash, projected)
	}
	if !sec.PublishedAt.Equal(recs.Approved.Publication.PublishedAt) {
		t.Fatalf("partner publication time = %v, want %v", sec.PublishedAt, recs.Approved.Publication.PublishedAt)
	}

	// A failed verification keeps the view honest and never exposes the hub's reason.
	failHash := approvedAudienceHash(t, h)
	if _, err := h.RecordRoadmapVerification("demo", "partners", failHash, model.VerificationFailed, "secret-reason-xyz"); err != nil {
		t.Fatalf("RecordRoadmapVerification failed: %v", err)
	}
	failSec, _ := roadmapProjectView(t, partner, ts.URL, "demo")
	failJSON, _ := json.Marshal(failSec)
	if strings.Contains(string(failJSON), "secret-reason-xyz") {
		t.Fatal("audience view discloses the verification reason")
	}
	if !strings.Contains(failSec.ViewLabel, "verification failed") {
		t.Fatalf("audience view label = %q, want verification-failed label", failSec.ViewLabel)
	}

	outsider := mintConsumerClient(t, ts, srv, "outsider")
	outSec, outCount := roadmapProjectView(t, outsider, ts.URL, "demo")
	outTitles := roadmapEntryTitleSet(outSec)
	if slices.Contains(outTitles, "Pending plan") || strings.Contains(outSec.ViewLabel, "partners") {
		t.Fatal("non-member view shows the audience view or its served entries")
	}
	if outCount != 2 {
		t.Fatalf("non-member sidebar count = %d, want the source view count of 2", outCount)
	}
}

// TestWebRoadmapPendingCardsOwnerOnly: an owner's host-admin session sees the pending card; an
// authenticated non-owner gets a roadmap view without the card or the pending hash.
func TestWebRoadmapPendingCardsOwnerOnly(t *testing.T) {
	t.Parallel()
	srv, ts, _, hash := newWebRoadmapApprovalFixture(t)
	admin := mintHumanSessionClient(t, ts, srv)
	sec, _ := roadmapProjectView(t, admin, ts.URL, "demo")
	foundCard := false
	for _, c := range sec.AudienceCards {
		if c.Audience == "partners" && c.ContentHash == hash {
			foundCard = true
		}
	}
	if !foundCard {
		t.Fatalf("admin roadmap view lacks pending card for partners with hash %s", hash)
	}

	partner := mintConsumerClient(t, ts, srv, "partner")
	pSec, _ := roadmapProjectView(t, partner, ts.URL, "demo")
	if !slices.Contains(roadmapEntryTitleSet(pSec), "Source public item") {
		t.Fatal("partner roadmap view did not render the source entry")
	}
	pJSON, _ := json.Marshal(pSec)
	if len(pSec.AudienceCards) != 0 || strings.Contains(string(pJSON), hash) {
		t.Fatal("non-owner view shows pending card or pending hash")
	}

	anon, err := ts.Client().Get(ts.URL + "/v1/ui/roadmap?project=demo")
	if err != nil {
		t.Fatalf("GET anon roadmap: %v", err)
	}
	anonBody := pageBody(t, anon)
	if strings.Contains(anonBody, hash) {
		t.Fatal("anonymous view leaked pending hash")
	}
}

// getUIRaw GETs one /v1/ui/* route and returns the raw JSON body; it fails the test on non-200.
func getUIRaw(t *testing.T, client *http.Client, url, token string) []byte {
	t.Helper()
	status, raw := doReq(t, client, http.MethodGet, url, token, "", "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET %s status = %d: %s", url, status, raw)
	}
	return raw
}

// findCommentNode returns the CommentTree node whose comment has the given ID, searching depth-first.
func findCommentNode(t *testing.T, tree any, id string) map[string]any {
	t.Helper()
	nodes, _ := tree.([]any)
	for _, n := range nodes {
		node, _ := n.(map[string]any)
		comment, _ := node["Comment"].(map[string]any)
		if comment["id"] == id {
			return mergeCommentNode(node, comment)
		}
		if found := findCommentNode(t, node["Children"], id); found != nil {
			return found
		}
	}
	return nil
}

// mergeCommentNode flattens a rendered comment node so its comment fields sit beside its view fields.
func mergeCommentNode(node, comment map[string]any) map[string]any {
	out := make(map[string]any, len(comment)+len(node))
	for k, v := range comment {
		out[k] = v
	}
	for k, v := range node {
		out[k] = v
	}
	return out
}

// findCommentNode returns the rendered comment node with the given ID, or nil.
func findRenderedCommentNode(nodes []*web.RenderedCommentNode, id string) *web.RenderedCommentNode {
	for _, n := range nodes {
		if n.Comment.ID == id {
			return n
		}
		if found := findRenderedCommentNode(n.Children, id); found != nil {
			return found
		}
	}
	return nil
}

// sseEventFrames returns the parsed SSE id/event/data frames read from GET /v1/events until the marker.
type sseFrame struct{ id, event, data string }

func openProjectedEvents(t *testing.T, ts *httptest.Server, token, actor, query string) <-chan sseFrame {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?"+query, nil)
	if err != nil {
		t.Fatalf("NewRequest events: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if actor != "" {
		req.Header.Set("X-Actor", actor)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /v1/events: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		t.Fatalf("GET /v1/events status=%d, want 200", resp.StatusCode)
	}
	ch := make(chan sseFrame, 256)
	go func() {
		defer close(ch)
		defer func() { _ = resp.Body.Close() }()
		sc := bufio.NewScanner(resp.Body)
		var cur sseFrame
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if cur.event != "" || cur.data != "" || cur.id != "" {
					ch <- cur
				}
				cur = sseFrame{}
			case strings.HasPrefix(line, "id: "):
				cur.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				cur.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				cur.data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	return ch
}

// readProjectedFrames collects frames until one carries marker in its data, failing on timeout.
func readProjectedFrames(t *testing.T, ch <-chan sseFrame, marker string) []sseFrame {
	t.Helper()
	// Full parallel -race package runs need more than 5s to deliver the marker frame; the budget only bounds
	// a hang, the assertions are unchanged.
	timeout := time.After(20 * time.Second)
	var got []sseFrame
	for {
		select {
		case f, ok := <-ch:
			if !ok {
				t.Fatalf("stream closed before %q; got %+v", marker, got)
			}
			got = append(got, f)
			if strings.Contains(f.data, marker) {
				return got
			}
		case <-timeout:
			t.Fatalf("timed out waiting for %q; got %+v", marker, got)
		}
	}
}

// TestEventsAudienceStreamProjectsSeqAndHidesGlobals: the partner audience caller sees projected seqs
// 1..n with the projected epoch on every frame and resync_required, never the global epoch or sequences.
func TestEventsAudienceStreamProjectsSeqAndHidesGlobals(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	global := h.Epoch()

	ch := openProjectedEvents(t, ts, provPartnerTok, "", "since=0")
	frames := readProjectedFrames(t, ch, last)
	var seqs []string
	for _, f := range frames {
		if strings.Contains(f.data, `"epoch":"`+global+`"`) || strings.HasPrefix(f.id, global+":") {
			t.Fatalf("audience frame leaked global epoch %q: %+v", global, f)
		}
		if f.id != "" {
			seqs = append(seqs, f.id)
		}
	}
	if len(seqs) == 0 {
		t.Fatalf("audience stream emitted no projected ids: %+v", frames)
	}
	for i, id := range seqs {
		if !strings.Contains(id, "-p") || !strings.HasSuffix(id, ":"+strconv.Itoa(i+1)) {
			t.Fatalf("frame %d id=%q, want projected seq %d", i, id, i+1)
		}
	}

	code, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", provPartnerTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/health: %d", code)
	}
	health := decodeJSONMap(t, body)
	if health["epoch"] != strings.Split(seqs[0], ":")[0] {
		t.Fatalf("health epoch %v does not match projected stream epoch in %q", health["epoch"], seqs[0])
	}
	if health["head_seq"] != float64(len(seqs)) {
		t.Fatalf("health head_seq=%v, stream delivered %d projected frames", health["head_seq"], len(seqs))
	}
}

// TestEventsOwnerKeepsGlobalStream: a hub owner's stream keeps the global epoch and global sequences.
func TestEventsOwnerKeepsGlobalStream(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	ch := openProjectedEvents(t, ts, provAdminTok, "human:admin", "since=0")
	frames := readProjectedFrames(t, ch, last)
	for _, f := range frames {
		if f.id != "" && !strings.HasPrefix(f.id, h.Epoch()+":") {
			t.Fatalf("owner frame id=%q, want global epoch %q", f.id, h.Epoch())
		}
	}
}

// TestEventsAudienceFailsClosedOnCatalogLoadErr: with the catalog unreadable, the audience stream closes
// without emitting any event frame, and only resync_required carrying no global head.
func TestEventsAudienceFailsClosedOnCatalogLoadErr(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	breakProjectCatalog(t, h)
	ch := openProjectedEvents(t, ts, provPartnerTok, "", "since=0")
	for f := range ch {
		if f.event != "resync_required" {
			t.Fatalf("catalog-unreadable stream emitted frame %+v", f)
		}
		if strings.Contains(f.data, h.Epoch()) {
			t.Fatalf("resync leaked global epoch: %s", f.data)
		}
	}
}

// TestEventsAudienceLiveSeqMatchesHealthAndClosesOnModeSwitch: a live append reaches the audience stream
// with the projected seq that /v1/health reports as head_seq, and removing the audience closes the stream.
func TestEventsAudienceLiveSeqMatchesHealthAndClosesOnModeSwitch(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	ch := openProjectedEvents(t, ts, provPartnerTok, "", "since=0")
	readProjectedFrames(t, ch, "third beta ticket")

	tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "live beta ticket", Actor: "project:alpha/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	frames := readProjectedFrames(t, ch, tk.ID)
	live := frames[len(frames)-1]
	_, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", provPartnerTok, "", "", nil)
	health := decodeJSONMap(t, body)
	wantID := fmt.Sprintf("%v:%v", health["epoch"], health["head_seq"])
	if live.id != wantID {
		t.Fatalf("live id=%q, health epoch:head_seq=%q", live.id, wantID)
	}

	writeCharterSharing(t, h, "beta", projectedNoAudienceSharing)
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "after switch", Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("CreateTicket after switch: %v", err)
	}
	for f := range ch {
		if strings.Contains(f.data, "after switch") {
			t.Fatalf("audience stream delivered an event after the audience was removed: %+v", f)
		}
	}
}

// readUntilResync collects frames up to and including the first resync_required frame, failing on timeout.
func readUntilResync(t *testing.T, ch <-chan sseFrame) []sseFrame {
	t.Helper()
	timeout := time.After(5 * time.Second)
	var got []sseFrame
	for {
		select {
		case f, ok := <-ch:
			if !ok {
				t.Fatalf("stream closed before resync_required; got %+v", got)
			}
			got = append(got, f)
			if f.event == "resync_required" {
				return got
			}
		case <-timeout:
			t.Fatalf("timed out waiting for resync_required; got %+v", got)
		}
	}
}

// resyncFrameOf returns the decoded payload of the first resync_required frame, failing if none is present.
func resyncFrameOf(t *testing.T, frames []sseFrame) map[string]any {
	t.Helper()
	for _, f := range frames {
		if f.event == "resync_required" {
			return decodeJSONMap(t, []byte(f.data))
		}
	}
	t.Fatalf("no resync_required frame in %+v", frames)
	return nil
}

// TestEventsAudienceStaleGlobalCursorResyncsProjectedHead: a raw hub-epoch cursor from the global space
// resyncs the audience stream into the projected space, reporting the projected head and never global values.
func TestEventsAudienceStaleGlobalCursorResyncsProjectedHead(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	global := h.Epoch()

	_, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", provPartnerTok, "", "", nil)
	health := decodeJSONMap(t, body)
	ch := openProjectedEvents(t, ts, provPartnerTok, "", "since="+global+":1")
	frames := readUntilResync(t, ch)
	res := resyncFrameOf(t, frames)
	if res["epoch"] != health["epoch"] || res["head_seq"] != health["head_seq"] {
		t.Fatalf("resync=%v, want projected health epoch/head %v/%v", res, health["epoch"], health["head_seq"])
	}
	for _, f := range frames {
		if strings.Contains(f.data, `"epoch":"`+global+`"`) || strings.HasPrefix(f.id, global+":") {
			t.Fatalf("audience frame leaked global epoch %q: %+v", global, f)
		}
	}
}

// TestEventsAudienceCatalogLoadErrStaleCursorResyncsZeroHead: with the catalog unreadable at connection
// start, a stale cursor gets resync_required with head_seq 0, the stream delivers no events, and it closes.
func TestEventsAudienceCatalogLoadErrStaleCursorResyncsZeroHead(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	global := h.Epoch()
	breakProjectCatalog(t, h)
	ch := openProjectedEvents(t, ts, provPartnerTok, "", "since="+global+":3")
	var frames []sseFrame
	for f := range ch {
		frames = append(frames, f)
	}
	res := resyncFrameOf(t, frames)
	if res["head_seq"] != float64(0) {
		t.Fatalf("catalog-unreadable resync head_seq=%v, want 0", res["head_seq"])
	}
	for _, f := range frames {
		if f.event != "resync_required" {
			t.Fatalf("catalog-unreadable stream emitted frame %+v", f)
		}
	}
}

// TestEventsAudienceReindexResyncsOldProjectedCursor: after a reindex, a projected cursor from before the
// reindex resyncs into the new projected epoch and the stream replays the readable events.
func TestEventsAudienceReindexResyncsOldProjectedCursor(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	frames := readProjectedFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "since=0"), last)
	var oldCursor string
	for _, f := range frames {
		if strings.Contains(f.data, last) {
			oldCursor = f.id
		}
	}
	if oldCursor == "" {
		t.Fatalf("no projected cursor for %q in %+v", last, frames)
	}
	if _, _, err := h.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}

	_, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", provPartnerTok, "", "", nil)
	health := decodeJSONMap(t, body)
	ch := openProjectedEvents(t, ts, provPartnerTok, "", "since="+oldCursor)
	reFrames := readUntilResync(t, ch)
	res := resyncFrameOf(t, reFrames)
	if res["epoch"] != health["epoch"] {
		t.Fatalf("post-reindex resync epoch=%v, want projected health epoch %v", res["epoch"], health["epoch"])
	}
	if res["epoch"] == strings.Split(oldCursor, ":")[0] {
		t.Fatalf("post-reindex projected epoch unchanged: %q", oldCursor)
	}
}

// TestEventsAudienceModeRoundTripResyncsOldCursor: leaving audience mode (observed by /v1/health) and
// returning bumps the projected epoch, so a cursor from before the switch resyncs instead of resuming.
func TestEventsAudienceModeRoundTripResyncsOldCursor(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	frames := readProjectedFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "since=0"), last)
	var oldCursor string
	for _, f := range frames {
		if strings.Contains(f.data, last) {
			oldCursor = f.id
		}
	}

	writeCharterSharing(t, h, "beta", projectedNoAudienceSharing)
	doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", provPartnerTok, "", "", nil)
	writeCharterSharing(t, h, "beta", projectedPartnerSharing)

	ch := openProjectedEvents(t, ts, provPartnerTok, "", "since="+oldCursor)
	reFrames := readUntilResync(t, ch)
	res := resyncFrameOf(t, reFrames)
	if res["epoch"] == strings.Split(oldCursor, ":")[0] {
		t.Fatalf("mode round-trip kept projected epoch %q; want resync", oldCursor)
	}
}

// TestEventsNonAudienceStreamClosesOnLiveAudienceEntry: a partner stream open in global mode closes cleanly
// when an audience appears, and the event filed after entry is never delivered with a global sequence.
func TestEventsNonAudienceStreamClosesOnLiveAudienceEntry(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	writeCharterSharing(t, h, "beta", projectedNoAudienceSharing)
	ch := openProjectedEvents(t, ts, provPartnerTok, "", "since=0")
	readProjectedFrames(t, ch, last)

	writeCharterSharing(t, h, "beta", projectedPartnerSharing)
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "beta", Kind: "task", Title: "after audience entry", Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	timeout := time.After(5 * time.Second)
	for {
		select {
		case f, ok := <-ch:
			if !ok {
				return
			}
			if strings.Contains(f.data, "after audience entry") || strings.HasPrefix(f.id, h.Epoch()+":") {
				t.Fatalf("non-audience stream delivered global frame after audience entry: %+v", f)
			}
		case <-timeout:
			t.Fatalf("stream did not close after audience entry")
		}
	}
}

// openProjectedEventsLEID is openProjectedEvents with an explicit Last-Event-ID header instead of since=.
func openProjectedEventsLEID(t *testing.T, ts *httptest.Server, token, query, leid string) <-chan sseFrame {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/v1/events?"+query, nil)
	if err != nil {
		t.Fatalf("NewRequest events: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Last-Event-ID", leid)
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /v1/events: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		t.Fatalf("GET /v1/events status=%d, want 200", resp.StatusCode)
	}
	ch := make(chan sseFrame, 256)
	go func() {
		defer close(ch)
		defer func() { _ = resp.Body.Close() }()
		sc := bufio.NewScanner(resp.Body)
		var cur sseFrame
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if cur.event != "" || cur.data != "" || cur.id != "" {
					ch <- cur
				}
				cur = sseFrame{}
			case strings.HasPrefix(line, "id: "):
				cur.id = strings.TrimPrefix(line, "id: ")
			case strings.HasPrefix(line, "event: "):
				cur.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				cur.data = strings.TrimPrefix(line, "data: ")
			}
		}
	}()
	return ch
}

// projSeqOf returns the sequence part of a projected "<epoch>:<seq>" SSE id.
func projSeqOf(t *testing.T, id string) int64 {
	t.Helper()
	i := strings.LastIndex(id, ":")
	if i < 0 {
		t.Fatalf("id %q has no sequence", id)
	}
	n, err := strconv.ParseInt(id[i+1:], 10, 64)
	if err != nil {
		t.Fatalf("id %q: %v", id, err)
	}
	return n
}

// healthOf returns GET /v1/health decoded for the token.
func healthOf(t *testing.T, ts *httptest.Server, token string) map[string]any {
	t.Helper()
	_, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/health", token, "", "", nil)
	return decodeJSONMap(t, body)
}

// TestEventsAudienceLastEventIDResumesAfterCursor: resuming with Last-Event-ID from the first projected
// frame replays only the later readable events in the same projected epoch, with no resync.
func TestEventsAudienceLastEventIDResumesAfterCursor(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	frames := readProjectedFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "since=0"), last)
	var first string
	for _, f := range frames {
		if f.id != "" {
			first = f.id
			break
		}
	}
	if first == "" {
		t.Fatalf("no projected frames in %+v", frames)
	}
	resumed := readProjectedFrames(t, openProjectedEventsLEID(t, ts, provPartnerTok, "", first), last)
	for _, f := range resumed {
		if f.event == "resync_required" {
			t.Fatalf("Last-Event-ID %q resynced: %+v", first, resumed)
		}
		if f.id != "" && projSeqOf(t, f.id) <= projSeqOf(t, first) {
			t.Fatalf("resumed stream replayed seq %q at or before cursor %q", f.id, first)
		}
		if f.id != "" && !strings.HasPrefix(f.id, strings.Split(first, ":")[0]+":") {
			t.Fatalf("resumed frame %q left the projected epoch of %q", f.id, first)
		}
	}
}

// TestEventsAudienceAboveHeadCursorResyncsProjectedHead: a cursor beyond the projected head (projected or
// bare) resyncs with the projected head, never the global HeadSeq, and replays the readable events.
func TestEventsAudienceAboveHeadCursorResyncsProjectedHead(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	seedBetaTickets(t, h)
	health := healthOf(t, ts, provPartnerTok)
	projEpoch := health["epoch"].(string)
	headProj := health["head_seq"]
	if headProj == float64(0) || h.Epoch() == projEpoch {
		t.Fatalf("unexpected health %v", health)
	}
	for _, q := range []string{"since=" + projEpoch + ":99", "since=99"} {
		frames := readUntilResync(t, openProjectedEvents(t, ts, provPartnerTok, "", q))
		res := resyncFrameOf(t, frames)
		if res["epoch"] != projEpoch || res["head_seq"] != headProj {
			t.Fatalf("%s: resync=%v, want projected %v/%v", q, res, projEpoch, headProj)
		}
		for _, f := range frames {
			if strings.Contains(f.data, `"head_seq":99`) || strings.Contains(f.data, `"epoch":"`+h.Epoch()+`"`) {
				t.Fatalf("%s leaked global values: %+v", q, f)
			}
		}
	}
}

// TestEventsAudienceAttentionEpochMatchesStream: the projected stream epoch equals the epoch that
// /v1/health and /v1/attention report to the same audience caller.
func TestEventsAudienceAttentionEpochMatchesStream(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	frames := readProjectedFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "since=0"), last)
	streamEpoch := strings.Split(frames[len(frames)-1].id, ":")[0]
	health := healthOf(t, ts, provPartnerTok)
	_, body := doReq(t, ts.Client(), http.MethodGet, ts.URL+"/v1/attention?for=beta", provPartnerTok, "", "", nil)
	att := decodeJSONMap(t, body)
	if health["epoch"] != streamEpoch || att["epoch"] != streamEpoch {
		t.Fatalf("stream epoch %q, health %v, attention %v", streamEpoch, health["epoch"], att["epoch"])
	}
	if strings.Contains(string(body), `"epoch":"`+h.Epoch()+`"`) {
		t.Fatalf("attention leaked global epoch: %s", body)
	}
}

// TestEventsAudienceFilteredStreamUsesCallerWideSeq: a ?project= filtered audience stream carries the
// same caller-wide projected epoch and sequence numbers as the unfiltered stream and /v1/health.
func TestEventsAudienceFilteredStreamUsesCallerWideSeq(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	frames := readProjectedFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "project=beta&since=0"), last)
	health := healthOf(t, ts, provPartnerTok)
	var lastID string
	for _, f := range frames {
		if f.id != "" {
			lastID = f.id
		}
	}
	if lastID != fmt.Sprintf("%v:%v", health["epoch"], health["head_seq"]) {
		t.Fatalf("filtered last id %q, health %v:%v", lastID, health["epoch"], health["head_seq"])
	}
}

// TestEventsOwnerGlobalSeqAndResyncHead: a hub owner keeps the global epoch, global sequence ids, and
// the global head in resync_required.
func TestEventsOwnerGlobalSeqAndResyncHead(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	frames := readProjectedFrames(t, openProjectedEvents(t, ts, provAdminTok, "human:admin", "since=0"), last)
	health := healthOf(t, ts, provAdminTok)
	if health["epoch"] != h.Epoch() {
		t.Fatalf("owner health epoch=%v, want global %q", health["epoch"], h.Epoch())
	}
	var lastID string
	for _, f := range frames {
		if f.id != "" {
			lastID = f.id
		}
	}
	if lastID != fmt.Sprintf("%s:%v", h.Epoch(), health["head_seq"]) {
		t.Fatalf("owner last id %q, want global %s:%v", lastID, h.Epoch(), health["head_seq"])
	}
	res := resyncFrameOf(t, readUntilResync(t, openProjectedEvents(t, ts, provAdminTok, "human:admin", "since=bogus-epoch:1")))
	if res["epoch"] != h.Epoch() || res["head_seq"] != health["head_seq"] {
		t.Fatalf("owner resync=%v, want global %s/%v", res, h.Epoch(), health["head_seq"])
	}
}

// TestEventsNonOwnerNonAudienceKeepsGlobalSeq: an authenticated non-owner whose project has no audience
// sharing keeps the global epoch and global sequence ids.
func TestEventsNonOwnerNonAudienceKeepsGlobalSeq(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	writeCharterSharing(t, h, "beta", projectedNoAudienceSharing)
	frames := readProjectedFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "since=0"), last)
	health := healthOf(t, ts, provPartnerTok)
	if health["epoch"] != h.Epoch() {
		t.Fatalf("non-audience health epoch=%v, want global %q", health["epoch"], h.Epoch())
	}
	var lastID string
	for _, f := range frames {
		if f.id != "" {
			lastID = f.id
			if !strings.HasPrefix(f.id, h.Epoch()+":") {
				t.Fatalf("non-audience frame %q not in global epoch", f.id)
			}
		}
	}
	if lastID != fmt.Sprintf("%s:%v", h.Epoch(), health["head_seq"]) {
		t.Fatalf("non-audience last id %q, health %v", lastID, health["head_seq"])
	}
}

// TestEventsAudienceOpenStreamCatalogLoadErrCloses: a catalog that becomes unreadable while an audience
// stream is open closes the stream on its next live event; no later frame is delivered.
func TestEventsAudienceOpenStreamCatalogLoadErrCloses(t *testing.T) {
	t.Parallel()
	ts, h := setupProjectedFixture(t)
	last := seedBetaTickets(t, h)
	ch := openProjectedEvents(t, ts, provPartnerTok, "", "since=0")
	readProjectedFrames(t, ch, last)
	// Corrupt beta's project.yaml so the catalog fails to load, then file in alpha so a live event
	// reaches the open stream and its live gate observes the load error.
	path := filepath.Join(h.Store().Root(), "beta", "project.yaml")
	if err := os.WriteFile(path, []byte("visibility: [unterminated\n"), 0o644); err != nil {
		t.Fatalf("corrupt project.yaml: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "alpha after catalog failure", Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("CreateTicket alpha: %v", err)
	}
	timeout := time.After(5 * time.Second)
	for {
		select {
		case f, ok := <-ch:
			if !ok {
				return
			}
			if f.event != "resync_required" {
				t.Fatalf("open stream delivered frame after catalog failure: %+v", f)
			}
			if strings.Contains(f.data, h.Epoch()) {
				t.Fatalf("resync leaked global epoch: %+v", f)
			}
		case <-timeout:
			t.Fatalf("open audience stream did not close after catalog failure")
		}
	}
}

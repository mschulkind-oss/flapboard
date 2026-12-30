package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
	"github.com/mschulkind-oss/flapboard/internal/web"
)

// newBridgeTestServer builds a hub with the given tokens, consumers, and bridges. Bridges are
// set on the live config so their names and allowlists are exactly what the test declares.
func newBridgeTestServer(t *testing.T, tokens []config.TokenEntry, consumers []config.ConsumerConfig, bridges []config.BridgeConfig) (*Server, *httptest.Server, *hub.Hub) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir: filepath.Join(dir, "store"),
		DBPath:   filepath.Join(dir, "flapboard.db"),
		Tokens:   tokens,
		WebAuth:  config.WebAuthConfig{Consumers: consumers},
		Bridges:  bridges,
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
	srv, err := New(h, Options{HeartbeatInterval: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("server.New: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts, h
}

func adoptBridgeProjects(t *testing.T, h *hub.Hub, slugs ...string) {
	t.Helper()
	for _, slug := range slugs {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slug, Actor: "test"}); err != nil {
			t.Fatalf("AdoptProject(%s): %v", slug, err)
		}
		publicizeBridgeProject(t, h, slug)
	}
}

// publicizeBridgeProject sets project visibility to public so its tickets are bridge-eligible.
// The hub exposes no visibility input, so this writes the canonical project file directly.
func publicizeBridgeProject(t *testing.T, h *hub.Hub, slug string) {
	t.Helper()
	st, err := store.NewMarkdownStore(h.Config().StoreDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, err := st.UpdateProject(slug, func(p *model.Project) error {
		p.Visibility = model.VisibilityPublic
		return nil
	}); err != nil {
		t.Fatalf("publicize %s: %v", slug, err)
	}
}

func publicTicket(t *testing.T, h *hub.Hub, project, title string) {
	t.Helper()
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: project, Kind: "task", Title: title, Actor: "alice"}); err != nil {
		t.Fatalf("CreateTicket(%s): %v", title, err)
	}
}

func TestBridgeAPIAuthAndAllowlists(t *testing.T) {
	t.Parallel()
	const (
		adminTok  = "fb_admin_unscoped"
		peerTok   = "fb_bridge_demo"
		otherTok  = "fb_bridge_other"
		bridgeNm  = "link"
		payloadOK = `{"bridge":"link","tickets":[]}`
	)
	_, ts, h := newBridgeTestServer(t, []config.TokenEntry{
		{Name: "admin", Value: adminTok},
		{Name: "peer", Value: peerTok, Kind: "bridge", Project: "demo"},
		{Name: "other", Value: otherTok, Kind: "bridge", Project: "other"},
	}, nil, []config.BridgeConfig{{
		Name:         bridgeNm,
		RemoteURL:    "http://peer.invalid",
		Token:        "x",
		Direction:    model.BridgeDirectionPush,
		TrustMode:    model.BridgeTrustSame,
		Projects:     []string{"demo"},
		Visibilities: []string{model.VisibilityPublic},
	}})
	adoptBridgeProjects(t, h, "demo", "other")
	client := ts.Client()
	syncURL := ts.URL + "/v1/bridges/" + bridgeNm + "/sync"
	exportURL := ts.URL + "/v1/bridges/" + bridgeNm + "/export?project=demo"

	post := func(url, tok string, body string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		_, _ = io.ReadAll(resp.Body)
		return resp.StatusCode
	}
	get := func(url, tok string) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		_, _ = io.ReadAll(resp.Body)
		return resp.StatusCode
	}

	if code := post(syncURL, "", payloadOK); code != http.StatusUnauthorized {
		t.Fatalf("anonymous sync = %d, want 401", code)
	}
	if code := get(exportURL, ""); code != http.StatusUnauthorized {
		t.Fatalf("anonymous export = %d, want 401", code)
	}
	if code := post(ts.URL+"/v1/bridges/nope/sync", peerTok, `{`); code != http.StatusNotFound {
		t.Fatalf("unknown bridge sync = %d, want 404 before JSON decode", code)
	}
	if code := post(syncURL, otherTok, `{`); code != http.StatusNotFound {
		t.Fatalf("unauthorized configured bridge sync = %d, want 404 before JSON decode", code)
	}
	if code := post(syncURL, peerTok, `{`); code != http.StatusBadRequest {
		t.Fatalf("authorized configured bridge bad JSON = %d, want 400", code)
	}
	if code := post(syncURL, peerTok, payloadOK); code != http.StatusOK {
		t.Fatalf("in-allowlist bridge sync = %d, want 200", code)
	}
	if code := post(syncURL, otherTok, `{"bridge":"link","tickets":[{"remote_id":"x","project":"demo","title":"t"}]}`); code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("out-of-scope sync = %d, want 403 or 404", code)
	}
	if code := get(exportURL, peerTok); code != http.StatusOK {
		t.Fatalf("in-allowlist export = %d, want 200", code)
	}
	// A token bound to demo is refused for other by the token-scope layer (403 project_out_of_scope).
	if code := get(ts.URL+"/v1/bridges/"+bridgeNm+"/export?project=other", peerTok); code != http.StatusForbidden {
		t.Fatalf("bound token export of other = %d, want 403", code)
	}
	// An unscoped hub token reaches the bridge allowlist, which refuses a non-allowlisted project.
	if code := get(ts.URL+"/v1/bridges/"+bridgeNm+"/export?project=other", adminTok); code != http.StatusNotFound {
		t.Fatalf("export of non-allowlisted project = %d, want 404", code)
	}
	if code := get(exportURL+"&since=yesterday", peerTok); code != http.StatusBadRequest {
		t.Fatalf("bad since = %d, want 400", code)
	}
	if code := get(exportURL, otherTok); code == http.StatusOK {
		t.Fatalf("out-of-scope export leaked with status 200")
	}
	if code := get(exportURL, adminTok); code != http.StatusOK {
		t.Fatalf("hub admin export = %d, want 200", code)
	}
}

// TestBridgeAPITwoHubRoundTrip pushes a public ticket from hub A to hub B over real HTTP and
// checks that B applies the payload under its own trust mode, not the sender's.
func TestBridgeAPITwoHubRoundTrip(t *testing.T) {
	t.Parallel()
	const peerTok = "fb_bridge_from_a"
	bridge := func(remote, trust string) []config.BridgeConfig {
		return []config.BridgeConfig{{
			Name:         "link",
			RemoteURL:    remote,
			Token:        peerTok,
			Direction:    model.BridgeDirectionPush,
			TrustMode:    trust,
			Projects:     []string{"demo"},
			Visibilities: []string{model.VisibilityPublic},
		}}
	}

	// Receiver B trusts cross_trust locally, while A (the sender) claims same_trust.
	_, tsB, hB := newBridgeTestServer(t, []config.TokenEntry{
		{Name: "a", Value: peerTok, Kind: "bridge", Project: "demo"},
	}, nil, bridge("http://unused.invalid", model.BridgeTrustCross))
	adoptBridgeProjects(t, hB, "demo")

	srvA, _, hA := newBridgeTestServer(t, nil, nil, bridge(tsB.URL, model.BridgeTrustSame))
	adoptBridgeProjects(t, hA, "demo")
	hA.SetBridgeTransport(&hub.HTTPBridgeTransport{Client: tsB.Client()})
	publicTicket(t, hA, "demo", "Crosses the wire")

	res, err := hA.BridgeSync(context.Background(), "link")
	if err != nil {
		t.Fatalf("BridgeSync: %v", err)
	}
	if res.Direction != model.BridgeDirectionPush {
		t.Fatalf("direction = %q", res.Direction)
	}
	_ = srvA

	tickets, err := hB.ListTickets(index.ListFilter{Projects: []string{"demo"}})
	if err != nil {
		t.Fatal(err)
	}
	var got *model.Ticket
	for i := range tickets {
		if strings.Contains(tickets[i].Title, "Crosses the wire") {
			got = &tickets[i]
		}
	}
	if got == nil {
		t.Fatalf("ticket did not arrive on receiver; tickets=%d", len(tickets))
	}
	if got.Trust != model.TrustUntrusted || got.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("receiver trusted sender-asserted mode: trust=%q lifecycle=%q", got.Trust, got.LifecycleState)
	}
}

// TestBridgeAPIExportRoundTrip exports from hub A over HTTP and reads the payload back.
func TestBridgeAPIExportRoundTrip(t *testing.T) {
	t.Parallel()
	const peerTok = "fb_bridge_export"
	_, tsA, hA := newBridgeTestServer(t, []config.TokenEntry{
		{Name: "b", Value: peerTok, Kind: "bridge", Project: "demo"},
	}, nil, []config.BridgeConfig{{
		Name: "link", RemoteURL: "http://unused.invalid", Token: peerTok,
		Projects: []string{"demo"}, Visibilities: []string{model.VisibilityPublic},
	}})
	adoptBridgeProjects(t, hA, "demo")
	publicTicket(t, hA, "demo", "Exported ticket")

	req, _ := http.NewRequest(http.MethodGet, tsA.URL+"/v1/bridges/link/export?project=demo", nil)
	req.Header.Set("Authorization", "Bearer "+peerTok)
	resp, err := tsA.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("export status = %d", resp.StatusCode)
	}
	var payload model.BridgeSyncPayload
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Tickets) != 1 || payload.Tickets[0].Title != "Exported ticket" {
		t.Fatalf("export payload = %+v", payload.Tickets)
	}
}

// holdCrossTrustItem creates one pending cross_trust outbox item for project under bridge name.
func holdCrossTrustItem(t *testing.T, h *hub.Hub, name, project, title string) {
	t.Helper()
	cfg := h.Config()
	cfg.Bridges = append(cfg.Bridges, config.BridgeConfig{
		Name: name, RemoteURL: "http://unused.invalid", Token: "x",
		Direction: model.BridgeDirectionPush, TrustMode: model.BridgeTrustCross,
		Projects: []string{project}, Visibilities: []string{model.VisibilityPublic},
	})
	publicizeBridgeProject(t, h, project)
	publicTicket(t, h, project, title)
	if _, err := h.BridgeSync(context.Background(), name); err != nil {
		t.Fatalf("BridgeSync(%s): %v", name, err)
	}
}

func pendingBridgeItemFor(t *testing.T, h *hub.Hub, name string) model.BridgeOutboxItem {
	t.Helper()
	items, err := h.ListBridgeOutbox(model.BridgeOutboxPending)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Bridge == name {
			return it
		}
	}
	t.Fatalf("no pending bridge item for %s", name)
	return model.BridgeOutboxItem{}
}

func TestBridgeOutboxApprovalIsHostAdminOnly(t *testing.T) {
	t.Parallel()
	srv, ts := newScopedConsumerOutboxFixture(t)
	holdCrossTrustItem(t, srv.hub, "demolink", "demo", "Held for admin")
	item := pendingBridgeItemFor(t, srv.hub, "demolink")

	consumer := mintConsumerClient(t, ts, srv, "hayley")
	for _, action := range []string{"approve", "reject"} {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/ui/outbox/bridge/"+item.ID+"/"+action, nil)
		resp, err := consumer.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("consumer %s = %d, want 403", action, resp.StatusCode)
		}
	}
	still := pendingBridgeItemFor(t, srv.hub, "demolink")
	if still.Status != model.BridgeOutboxPending {
		t.Fatalf("consumer changed item status to %q", still.Status)
	}

	anon := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/ui/outbox/bridge/"+item.ID+"/reject", nil)
	resp, err := anon.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusFound {
		t.Fatalf("anonymous reject = %d, want auth refusal", resp.StatusCode)
	}
	if pendingBridgeItemFor(t, srv.hub, "demolink").Status != model.BridgeOutboxPending {
		t.Fatal("anonymous reject changed item status")
	}

	admin := mintHumanSessionClient(t, ts, srv)
	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/ui/outbox/bridge/"+item.ID+"/reject", nil)
	resp, err = admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	items, _ := srv.hub.ListBridgeOutbox(model.BridgeOutboxRejected)
	found := false
	for _, it := range items {
		found = found || it.ID == item.ID
	}
	if !found {
		t.Fatalf("admin reject did not mark item rejected (status=%d)", resp.StatusCode)
	}
}

func TestOutboxRendersBridgeCardsHostAdminOnly(t *testing.T) {
	t.Parallel()
	srv, ts := newScopedConsumerOutboxFixture(t)
	holdCrossTrustItem(t, srv.hub, "demolink", "demo", "Demo bridge card")
	holdCrossTrustItem(t, srv.hub, "otherlink", "other", "Other bridge card")
	demoItem := pendingBridgeItemFor(t, srv.hub, "demolink")
	otherItem := pendingBridgeItemFor(t, srv.hub, "otherlink")

	bridgeIDs := func(view web.OutboxData) []string {
		ids := make([]string, 0, len(view.BridgeOutboxItems))
		for _, it := range view.BridgeOutboxItems {
			ids = append(ids, it.Item.ID)
		}
		return ids
	}

	admin := mintHumanSessionClient(t, ts, srv)
	adminView := getOutboxView(t, admin, ts)
	adminIDs := bridgeIDs(adminView)
	if !adminView.HumanAuthenticated || adminView.ReadOnly {
		t.Fatal("admin /v1/ui/outbox should offer bridge approve/reject controls (HumanAuthenticated and not ReadOnly)")
	}
	for _, id := range []string{demoItem.ID, otherItem.ID} {
		if !slices.Contains(adminIDs, id) {
			t.Fatalf("admin /v1/ui/outbox missing bridge item %s: %v", id, adminIDs)
		}
	}

	consumer := mintConsumerClient(t, ts, srv, "hayley")
	consumerView := getOutboxView(t, consumer, ts)
	consumerIDs := bridgeIDs(consumerView)
	if slices.Contains(consumerIDs, otherItem.ID) {
		t.Fatal("consumer /v1/ui/outbox leaked an out-of-scope bridge item")
	}
	if !slices.Contains(consumerIDs, demoItem.ID) {
		t.Fatal("consumer /v1/ui/outbox should show the in-scope bridge card")
	}
	if strings.Contains(outboxItemsJSON(t, consumerView), "Other bridge card") {
		t.Fatal("consumer /v1/ui/outbox leaked the out-of-scope bridge title")
	}
	if consumerView.HumanAuthenticated && !consumerView.ReadOnly {
		t.Fatal("consumer /v1/ui/outbox must not offer bridge approve/reject controls")
	}
}

// pushInternalCommentAcrossHubs sends one ticket with an internal comment from a
// same_trust sender (A) to a receiver (B) whose local trust_mode is receiverTrust,
// and returns the comments B stored on the received ticket.
func pushInternalCommentAcrossHubs(t *testing.T, receiverTrust string) []model.Comment {
	t.Helper()
	const peerTok = "fb_bridge_comments"
	bridge := func(remote, trust string) []config.BridgeConfig {
		return []config.BridgeConfig{{
			Name:         "link",
			RemoteURL:    remote,
			Token:        peerTok,
			Direction:    model.BridgeDirectionPush,
			TrustMode:    trust,
			Projects:     []string{"demo"},
			Visibilities: []string{model.VisibilityPublic, model.VisibilityInternal},
		}}
	}
	_, tsB, hB := newBridgeTestServer(t, []config.TokenEntry{
		{Name: "a", Value: peerTok, Kind: "bridge", Project: "demo"},
	}, nil, bridge("http://unused.invalid", receiverTrust))
	adoptBridgeProjects(t, hB, "demo")

	_, _, hA := newBridgeTestServer(t, nil, nil, bridge(tsB.URL, model.BridgeTrustSame))
	adoptBridgeProjects(t, hA, "demo")
	hA.SetBridgeTransport(&hub.HTTPBridgeTransport{Client: tsB.Client()})
	tk, _, err := hA.CreateTicket(hub.CreateTicketInput{Project: "demo", Kind: "task", Title: "Commented", Actor: "alice"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if _, _, _, err := hA.AddComment(tk.ID, hub.AddCommentInput{Body: "internal note", Actor: "alice", Visibility: model.VisibilityInternal}); err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if _, err := hA.BridgeSync(context.Background(), "link"); err != nil {
		t.Fatalf("BridgeSync: %v", err)
	}

	tickets, err := hB.ListTickets(index.ListFilter{Projects: []string{"demo"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, rt := range tickets {
		if !strings.Contains(rt.Title, "Commented") {
			continue
		}
		_, comments, err := hB.GetTicket(rt.ID, "")
		if err != nil {
			t.Fatal(err)
		}
		return comments
	}
	t.Fatalf("received ticket not found; tickets=%d", len(tickets))
	return nil
}

func TestBridgeAPICrossTrustReceiverSkipsInternalComment(t *testing.T) {
	t.Parallel()
	comments := pushInternalCommentAcrossHubs(t, model.BridgeTrustCross)
	for _, c := range comments {
		if strings.Contains(c.Body, "internal note") {
			t.Fatalf("cross_trust receiver admitted internal comment: %+v", c)
		}
	}
}

func TestBridgeAPISameTrustReceiverKeepsInternalComment(t *testing.T) {
	t.Parallel()
	comments := pushInternalCommentAcrossHubs(t, model.BridgeTrustSame)
	for _, c := range comments {
		if strings.Contains(c.Body, "internal note") {
			if c.Visibility != model.VisibilityInternal {
				t.Fatalf("imported comment visibility = %q, want internal", c.Visibility)
			}
			return
		}
	}
	t.Fatalf("same_trust receiver dropped internal comment; comments=%+v", comments)
}

func TestBridgeOutboxApprovalRevalidatesAfterAllowlistTightened(t *testing.T) {
	t.Parallel()
	srv, ts := newScopedConsumerOutboxFixture(t)
	holdCrossTrustItem(t, srv.hub, "demolink", "demo", "Staged before tightening")
	item := pendingBridgeItemFor(t, srv.hub, "demolink")

	// The operator narrows the bridge's visibility allowlist after the item was staged.
	cfg := srv.hub.Config()
	for i := range cfg.Bridges {
		if cfg.Bridges[i].Name == "demolink" {
			cfg.Bridges[i].Visibilities = []string{model.VisibilityPeers}
		}
	}

	admin := mintHumanSessionClient(t, ts, srv)
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/ui/outbox/bridge/"+item.ID+"/approve", nil)
	resp, err := admin.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("admin approve = %d, want 303 redirect to /outbox", resp.StatusCode)
	}

	items, err := srv.hub.ListBridgeOutbox(model.BridgeOutboxFailed)
	if err != nil {
		t.Fatal(err)
	}
	var got *model.BridgeOutboxItem
	for i := range items {
		if items[i].ID == item.ID {
			got = &items[i]
		}
	}
	if got == nil {
		t.Fatalf("approval after tightening did not record item %s as failed", item.ID)
	}
	if got.LastError == "" || !strings.Contains(got.LastError, "no longer permitted") {
		t.Fatalf("last_error = %q, want a clear no-longer-permitted error", got.LastError)
	}
}

package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

type fakeBridgeTransport struct {
	mu      sync.Mutex
	syncs   []model.BridgeSyncPayload
	exports map[string]model.BridgeSyncPayload
	err     error
}

func (f *fakeBridgeTransport) Sync(_ context.Context, _ config.BridgeConfig, p model.BridgeSyncPayload) (model.BridgeApplyResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return model.BridgeApplyResult{}, f.err
	}
	f.syncs = append(f.syncs, p)
	return model.BridgeApplyResult{}, nil
}

// lastSyncTickets reports how many tickets the most recent Sync carried; safe to
// call from any goroutine. Each sync exports the full allowlisted set.
func (f *fakeBridgeTransport) lastSyncTickets() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.syncs) == 0 {
		return 0
	}
	return len(f.syncs[len(f.syncs)-1].Tickets)
}

func (f *fakeBridgeTransport) Export(_ context.Context, _ config.BridgeConfig, project string, _ time.Time) (model.BridgeSyncPayload, error) {
	return f.exports[project], nil
}

// newBridgeTestHub builds a hub with a public project "proj" and one bridge "peer".
func newBridgeTestHub(t *testing.T, trust, direction string, visibilities, tags []string) (*Hub, *store.MarkdownStore, *fakeBridgeTransport) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "flapboard.db")}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(AdoptProjectInput{Slug: "proj", DisplayName: "proj"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateProject("proj", func(p *model.Project) error {
		p.Visibility = model.VisibilityPublic
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	cfg.Bridges = []config.BridgeConfig{{
		Name:         "peer",
		RemoteURL:    "http://peer.invalid",
		Token:        "secret",
		Direction:    direction,
		TrustMode:    trust,
		Projects:     []string{"proj"},
		Visibilities: visibilities,
		Tags:         tags,
	}}
	fake := &fakeBridgeTransport{exports: map[string]model.BridgeSyncPayload{}}
	h.SetBridgeTransport(fake)
	return h, st, fake
}

func mustCreateTicket(t *testing.T, h *Hub, in CreateTicketInput) model.Ticket {
	t.Helper()
	in.Project = "proj"
	if in.Kind == "" {
		in.Kind = "bug"
	}
	in.Actor = "alice"
	tk, _, err := h.CreateTicket(in)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

var bridgePublicVis = []string{model.VisibilityPublic}

func TestBridgeSameTrustPushSendsEligibleTicketsAndComments(t *testing.T) {
	h, _, fake := newBridgeTestHub(t, model.BridgeTrustSame, model.BridgeDirectionPush, []string{model.VisibilityPublic, model.VisibilityPeers}, nil)
	pub := mustCreateTicket(t, h, CreateTicketInput{Title: "Public work"})
	mustCreateTicket(t, h, CreateTicketInput{Title: "Draft work", Draft: true})
	if _, _, _, err := h.AddComment(pub.ID, AddCommentInput{Body: "internal note", Actor: "alice"}); err != nil {
		t.Fatal(err)
	}

	res, err := h.BridgeSync(context.Background(), "peer")
	if err != nil {
		t.Fatal(err)
	}
	if res.Sent != 1 || res.Held != 0 {
		t.Fatalf("result = %+v, want Sent=1 Held=0", res)
	}
	if len(fake.syncs) != 1 {
		t.Fatalf("syncs = %d, want 1", len(fake.syncs))
	}
	got := fake.syncs[0]
	if len(got.Tickets) != 1 || got.Tickets[0].Title != "Public work" {
		t.Fatalf("tickets = %+v, want only Public work (draft excluded)", got.Tickets)
	}
	if got.Tickets[0].Project != "proj" || len(got.Tickets[0].Comments) != 1 {
		t.Fatalf("ticket = %+v, want proj with 1 comment (internal allowed on same_trust)", got.Tickets[0])
	}
}

func TestBridgeCrossTrustPushHoldsWithoutSending(t *testing.T) {
	h, _, fake := newBridgeTestHub(t, model.BridgeTrustCross, model.BridgeDirectionPush, bridgePublicVis, nil)
	pub := mustCreateTicket(t, h, CreateTicketInput{Title: "Outbound"})
	if _, _, _, err := h.AddComment(pub.ID, AddCommentInput{Body: "internal only", Actor: "alice"}); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		res, err := h.BridgeSync(context.Background(), "peer")
		if err != nil {
			t.Fatal(err)
		}
		if res.Sent != 0 {
			t.Fatalf("cross_trust sent = %d before approval", res.Sent)
		}
	}
	if len(fake.syncs) != 0 {
		t.Fatalf("bytes sent before approval: %d syncs", len(fake.syncs))
	}
	items, err := h.ListBridgeOutbox("")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("outbox items = %d, want 1 (identical payload deduplicated)", len(items))
	}
	item := items[0]
	if item.Status != model.BridgeOutboxPending || item.Bridge != "peer" || item.PayloadHash == "" {
		t.Fatalf("item = %+v, want pending peer item with hash", item)
	}
	if len(item.Payload.Tickets) != 1 || len(item.Payload.Tickets[0].Comments) != 0 {
		t.Fatalf("payload = %+v, want public-only ticket with no internal comment", item.Payload)
	}

	approved, err := h.ApproveBridgeOutboxItem(context.Background(), item.ID, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if approved.Status != model.BridgeOutboxPublished || approved.ReviewedBy != "admin" {
		t.Fatalf("approved = %+v, want published by admin", approved)
	}
	if len(fake.syncs) != 1 {
		t.Fatalf("syncs after approve = %d, want 1", len(fake.syncs))
	}

	// Re-syncing the unchanged payload must not hold it again.
	if _, err := h.BridgeSync(context.Background(), "peer"); err != nil {
		t.Fatal(err)
	}
	if items, _ := h.ListBridgeOutbox(""); len(items) != 1 {
		t.Fatalf("outbox items after re-sync = %d, want 1", len(items))
	}
}

func TestBridgeCrossTrustRejectSendsNothing(t *testing.T) {
	h, _, fake := newBridgeTestHub(t, model.BridgeTrustCross, model.BridgeDirectionPush, bridgePublicVis, nil)
	mustCreateTicket(t, h, CreateTicketInput{Title: "Reject me"})
	if _, err := h.BridgeSync(context.Background(), "peer"); err != nil {
		t.Fatal(err)
	}
	items, _ := h.ListBridgeOutbox(model.BridgeOutboxPending)
	if len(items) != 1 {
		t.Fatalf("pending = %d, want 1", len(items))
	}
	rejected, err := h.RejectBridgeOutboxItem(items[0].ID, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if rejected.Status != model.BridgeOutboxRejected {
		t.Fatalf("status = %q, want rejected", rejected.Status)
	}
	if _, err := h.ApproveBridgeOutboxItem(context.Background(), rejected.ID, "admin"); err == nil {
		t.Fatal("approving a rejected item must fail")
	}
	if len(fake.syncs) != 0 {
		t.Fatalf("rejected item sent %d payloads", len(fake.syncs))
	}
}

func TestBridgeCrossTrustInboundIsQuarantined(t *testing.T) {
	h, _, _ := newBridgeTestHub(t, model.BridgeTrustCross, model.BridgeDirectionPull, bridgePublicVis, nil)
	payload := model.BridgeSyncPayload{Bridge: "peer", Tickets: []model.BridgeTicketPayload{{
		RemoteID:   "TILLR-9",
		Project:    "proj",
		Kind:       "bug",
		Title:      "Remote report",
		Visibility: model.VisibilityPublic,
		Comments:   []model.BridgeCommentPayload{{RemoteID: "c1", Author: "bob", Body: "hello", Visibility: model.VisibilityPublic, CreatedAt: time.Now()}},
	}}}
	res, err := h.ApplyBridgePayload("peer", payload)
	if err != nil {
		t.Fatal(err)
	}
	if res.TicketsCreated != 1 || res.CommentsAdded != 1 {
		t.Fatalf("result = %+v, want 1 ticket and 1 comment created", res)
	}
	tk, err := h.index.FindTicketByExternalRef("bridge:peer", "proj/TILLR-9")
	if err != nil {
		t.Fatal(err)
	}
	if tk.Trust != model.TrustUntrusted || tk.LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("ticket trust=%q lifecycle=%q, want untrusted/quarantined", tk.Trust, tk.LifecycleState)
	}
	_, comments, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 1 || comments[0].LifecycleState != model.LifecycleQuarantined {
		t.Fatalf("comments = %+v, want one quarantined comment", comments)
	}

	again, err := h.ApplyBridgePayload("peer", payload)
	if err != nil {
		t.Fatal(err)
	}
	if again.TicketsCreated != 0 || again.CommentsAdded != 0 {
		t.Fatalf("re-apply = %+v, want idempotent", again)
	}
}

func TestBridgeSameTrustInboundAdmittedAndLocalWins(t *testing.T) {
	h, _, _ := newBridgeTestHub(t, model.BridgeTrustSame, model.BridgeDirectionPull, []string{model.VisibilityPublic, model.VisibilityPeers}, nil)
	payload := func(title string) model.BridgeSyncPayload {
		return model.BridgeSyncPayload{Bridge: "peer", Tickets: []model.BridgeTicketPayload{{
			RemoteID: "TILLR-3", Project: "proj", Kind: "bug", Title: title, Visibility: model.VisibilityPeers,
		}}}
	}
	if _, err := h.ApplyBridgePayload("peer", payload("Original")); err != nil {
		t.Fatal(err)
	}
	tk, err := h.index.FindTicketByExternalRef("bridge:peer", "proj/TILLR-3")
	if err != nil {
		t.Fatal(err)
	}
	if tk.Trust != model.TrustPeer || tk.LifecycleState != model.LifecycleAdmitted {
		t.Fatalf("trust=%q lifecycle=%q, want peer/admitted", tk.Trust, tk.LifecycleState)
	}
	if _, err := h.UpdateTicket(tk.ID, UpdateTicketInput{Title: strPtr("Local title"), Actor: "alice"}); err != nil {
		t.Fatal(err)
	}
	res, err := h.ApplyBridgePayload("peer", payload("Remote changed"))
	if err != nil {
		t.Fatal(err)
	}
	if res.TicketsCreated != 0 {
		t.Fatalf("created = %d, want existing ticket matched", res.TicketsCreated)
	}
	after, _, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if after.Title != "Local title" {
		t.Fatalf("title = %q, want local title to win", after.Title)
	}
}

func TestBridgeEchoLoopPrevention(t *testing.T) {
	h, _, _ := newBridgeTestHub(t, model.BridgeTrustSame, model.BridgeDirectionBidirectional, []string{model.VisibilityPublic, model.VisibilityPeers}, nil)
	inbound := model.BridgeSyncPayload{Bridge: "peer", Tickets: []model.BridgeTicketPayload{{
		RemoteID: "R-1", Project: "proj", Kind: "bug", Title: "From peer", Visibility: model.VisibilityPublic,
		Comments: []model.BridgeCommentPayload{{RemoteID: "c1", Author: "bob", Body: "peer words", Visibility: model.VisibilityPublic, CreatedAt: time.Now()}},
	}}}
	if _, err := h.ApplyBridgePayload("peer", inbound); err != nil {
		t.Fatal(err)
	}
	tk, err := h.index.FindTicketByExternalRef("bridge:peer", "proj/R-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := h.AddComment(tk.ID, AddCommentInput{Body: "local reply", Actor: "alice"}); err != nil {
		t.Fatal(err)
	}

	payload, err := h.ExportBridgePayload("peer", "", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(payload.Tickets) != 1 {
		t.Fatalf("tickets = %+v, want only the origin reply carrier", payload.Tickets)
	}
	carrier := payload.Tickets[0]
	if carrier.OriginTicketID != "R-1" || carrier.Title != "" {
		t.Fatalf("carrier = %+v, want origin reply without re-created ticket fields", carrier)
	}
	if len(carrier.Comments) != 1 || carrier.Comments[0].Body != "local reply" {
		t.Fatalf("comments = %+v, want only the local reply (imported comment must not echo)", carrier.Comments)
	}
}

func TestBridgeTagAndVisibilityAllowlists(t *testing.T) {
	h, _, _ := newBridgeTestHub(t, model.BridgeTrustSame, model.BridgeDirectionPush, []string{model.VisibilityPeers}, []string{"Release"})
	mustCreateTicket(t, h, CreateTicketInput{Title: "Tagged", Labels: []string{"release"}})
	mustCreateTicket(t, h, CreateTicketInput{Title: "Untagged", Labels: []string{"misc"}})
	payload, err := h.ExportBridgePayload("peer", "", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(payload.Tickets) != 0 {
		t.Fatalf("public project exported under peers-only visibilities: %+v", payload.Tickets)
	}

	h2, _, _ := newBridgeTestHub(t, model.BridgeTrustSame, model.BridgeDirectionPush, []string{model.VisibilityPublic}, []string{"Release"})
	mustCreateTicket(t, h2, CreateTicketInput{Title: "Tagged", Labels: []string{"release"}})
	mustCreateTicket(t, h2, CreateTicketInput{Title: "Untagged", Labels: []string{"misc"}})
	payload, err = h2.ExportBridgePayload("peer", "", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(payload.Tickets) != 1 || payload.Tickets[0].Title != "Tagged" {
		t.Fatalf("tickets = %+v, want only case-insensitively tagged ticket", payload.Tickets)
	}
	if _, err := h2.ExportBridgePayload("peer", "other", time.Time{}); err == nil {
		t.Fatal("project outside the allowlist must be rejected")
	}
}

func TestHTTPBridgeTransportAuthAndRoutes(t *testing.T) {
	var sawSync, sawExport bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/bridges/peer/sync":
			sawSync = true
			var p model.BridgeSyncPayload
			if err := json.NewDecoder(r.Body).Decode(&p); err != nil || p.Bridge != "" && p.Bridge != "peer" {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(model.BridgeApplyResult{Bridge: "peer", TicketsCreated: 1})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/bridges/peer/export":
			sawExport = true
			if r.URL.Query().Get("project") != "proj" {
				http.Error(w, "bad project", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(model.BridgeSyncPayload{Bridge: "peer"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b := config.BridgeConfig{Name: "peer", RemoteURL: srv.URL + "/", Token: "tok"}
	tr := &HTTPBridgeTransport{}
	res, err := tr.Sync(context.Background(), b, model.BridgeSyncPayload{Bridge: "peer"})
	if err != nil || res.TicketsCreated != 1 || !sawSync {
		t.Fatalf("sync res=%+v err=%v sawSync=%v", res, err, sawSync)
	}
	if _, err := tr.Export(context.Background(), b, "proj", time.Time{}); err != nil || !sawExport {
		t.Fatalf("export err=%v sawExport=%v", err, sawExport)
	}
	bad := b
	bad.Token = "nope"
	if _, err := tr.Export(context.Background(), bad, "proj", time.Time{}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("bad token err = %v, want 401", err)
	}
}

func strPtr(s string) *string { return &s }

// inboundCommentPayload is a remote ticket carrying one comment per visibility tier.
func inboundCommentPayload(ticketVis string) model.BridgeSyncPayload {
	cs := func(id, vis string) model.BridgeCommentPayload {
		return model.BridgeCommentPayload{RemoteID: id, Author: "bob", Body: "body " + id, Visibility: vis}
	}
	return model.BridgeSyncPayload{Bridge: "peer", Tickets: []model.BridgeTicketPayload{{
		RemoteID: "TILLR-9", Project: "proj", Kind: "bug", Title: "Remote", Visibility: ticketVis,
		Comments: []model.BridgeCommentPayload{
			cs("c-public", "public"),
			cs("c-internal", "internal"),
			cs("c-empty", ""),
			cs("c-private", "private"),
			cs("c-unknown", "secret"),
		},
	}}}
}

func importedCommentVisibility(t *testing.T, h *Hub) map[string]string {
	t.Helper()
	tk, err := h.index.FindTicketByExternalRef("bridge:peer", "proj/TILLR-9")
	if err != nil {
		t.Fatal(err)
	}
	_, comments, err := h.GetTicket(tk.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, c := range comments {
		if strings.HasPrefix(c.ExternalID, "bridge:peer:") {
			out[c.ExternalID[strings.LastIndex(c.ExternalID, "/")+1:]] = c.Visibility
		}
	}
	return out
}

func TestBridgeCrossTrustInboundCommentsPublicOnly(t *testing.T) {
	h, _, _ := newBridgeTestHub(t, model.BridgeTrustCross, model.BridgeDirectionPull, bridgePublicVis, nil)
	res, err := h.ApplyBridgePayload("peer", inboundCommentPayload(model.VisibilityPublic))
	if err != nil {
		t.Fatal(err)
	}
	got := importedCommentVisibility(t, h)
	if len(got) != 1 || got["c-public"] != model.VisibilityPublic {
		t.Fatalf("cross_trust imported = %v, want only c-public as public", got)
	}
	if res.CommentsAdded != 1 || res.Skipped != 4 {
		t.Fatalf("result = %+v, want CommentsAdded=1 Skipped=4", res)
	}
}

func TestBridgeSameTrustInboundCommentsPreserveInternal(t *testing.T) {
	h, _, _ := newBridgeTestHub(t, model.BridgeTrustSame, model.BridgeDirectionPull, []string{model.VisibilityPublic, model.VisibilityPeers}, nil)
	res, err := h.ApplyBridgePayload("peer", inboundCommentPayload(model.VisibilityPublic))
	if err != nil {
		t.Fatal(err)
	}
	got := importedCommentVisibility(t, h)
	want := map[string]string{
		"c-public":   model.VisibilityPublic,
		"c-internal": model.VisibilityInternal,
		"c-empty":    model.VisibilityInternal,
	}
	if len(got) != len(want) {
		t.Fatalf("same_trust imported = %v, want %v", got, want)
	}
	for id, vis := range want {
		if got[id] != vis {
			t.Fatalf("comment %s visibility = %q, want %q", id, got[id], vis)
		}
	}
	if res.CommentsAdded != 3 || res.Skipped != 2 {
		t.Fatalf("result = %+v, want CommentsAdded=3 Skipped=2", res)
	}
}

func TestBridgeCommentEligibleSkipsPrivateSensitivity(t *testing.T) {
	c := model.Comment{Body: "x", Visibility: model.VisibilityInternal, Sensitivity: model.SensitivityPrivate}
	if bridgeCommentEligible(model.BridgeTrustSame, c, time.Time{}) {
		t.Fatal("private-sensitivity internal comment must not leave on same_trust")
	}
	c.Visibility = model.VisibilityPublic
	if bridgeCommentEligible(model.BridgeTrustCross, c, time.Time{}) {
		t.Fatal("private-sensitivity public comment must not leave on cross_trust")
	}
	c.Sensitivity = model.SensitivityPublic
	if !bridgeCommentEligible(model.BridgeTrustCross, c, time.Time{}) {
		t.Fatal("public comment without private sensitivity must remain eligible")
	}
}

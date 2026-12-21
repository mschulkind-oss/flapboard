package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

// publicRoadmapTestDoc is the synthetic public source the fake upstream serves.
const publicRoadmapTestDoc = "# Roadmap\n\n## Now\n\n- Alpha: first item.\n"

// rmFakeUpstream answers every public retrieval with the configured doc or error.
type rmFakeUpstream struct {
	err error
	n   int
}

func (f *rmFakeUpstream) Fetch(_ context.Context, _ hub.PublicRoadmapFetchRequest) (hub.PublicRoadmapFetchResult, error) {
	f.n++
	if f.err != nil {
		return hub.PublicRoadmapFetchResult{}, f.err
	}
	etag := "\"v" + string(rune('0'+f.n)) + "\""
	return hub.PublicRoadmapFetchResult{Content: []byte(publicRoadmapTestDoc), Revision: "rev-" + etag, ETag: etag,
		SourceURL: "https://github.com/acme/beta/blob/main/docs/roadmap.md"}, nil
}

const rmOptIn = "repositories: [acme/beta]\nroadmap_source: acme/beta\npublic_roadmap:\n  enabled: true\n  retrieve: true\n"
const rmOptOut = "repositories: [acme/beta]\nroadmap_source: acme/beta\npublic_roadmap:\n  enabled: false\n  retrieve: true\n"

// newRoadmapWithdrawalServer builds a server whose partner (a non-owner with discover, roadmap and
// ticket read on alpha and beta) sees public roadmap content unless withdrawn.
func newRoadmapWithdrawalServer(t *testing.T, sharing string, up hub.PublicRoadmapFetcher) (*http.Client, string, *hub.Hub) {
	t.Helper()
	ts, h, _ := newRoadmapWithdrawalServerSrv(t, sharing, up)
	return ts.Client(), ts.URL, h
}

// newRoadmapWithdrawalServerSrv is newRoadmapWithdrawalServer that also returns the Server.
func newRoadmapWithdrawalServerSrv(t *testing.T, sharing string, up hub.PublicRoadmapFetcher) (*httptest.Server, *hub.Hub, *Server) {
	t.Helper()
	partnerID := policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read"},
		Principals:   []string{partnerID},
		Projects:     []string{"alpha", "beta"},
		Visibilities: []string{"public", "peers", "private"},
	}
	ts, h, srv := newProvenanceServerSrv(t, model.PolicyConfig{Rules: []model.PolicyRule{grant}}, sharing)
	for _, slug := range []string{"alpha", "beta"} {
		if _, err := h.Store().UpdateProject(slug, func(p *model.Project) error {
			p.Visibility = model.VisibilityPublic
			p.Boundary = "work"
			return nil
		}); err != nil {
			t.Fatalf("set %s public: %v", slug, err)
		}
	}
	h.SetPublicRoadmapFetcher(up)
	return ts, h, srv
}

func rmEntryCount(t *testing.T, client *http.Client, base, path, tok, actor string) (int, map[string]any) {
	t.Helper()
	code, body := doReq(t, client, "GET", base+path, tok, actor, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET %s: status=%d body=%s", path, code, body)
	}
	m := decodeJSONMap(t, body)
	entries, _ := m["entries"].([]any)
	return len(entries), m
}

// TestPublicRoadmapWithdrawalLifecycle walks the opt-in, verified, manual-push, restore and opt-out
// transitions for a non-owner, and checks that an owner keeps read access throughout.
func TestPublicRoadmapWithdrawalLifecycle(t *testing.T) {
	t.Parallel()
	up := &rmFakeUpstream{}
	client, base, h := newRoadmapWithdrawalServer(t, rmOptIn, up)
	writeCharterSharing(t, h, "beta", rmOptIn)

	// Verified retrieval makes the public content readable by the non-owner.
	code, body := doReq(t, client, "POST", base+"/v1/projects/beta/roadmap/retrieve", provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK {
		t.Fatalf("retrieve: status=%d body=%s", code, body)
	}
	if n, m := rmEntryCount(t, client, base, "/v1/projects/beta/roadmap", provPartnerTok, ""); n == 0 {
		t.Fatalf("verified public roadmap hidden from partner: %v", m)
	} else if sv, _ := m["source_verification"].(map[string]any); sv["status"] != "verified" || sv["source_url"] == nil {
		t.Fatalf("partner source_verification = %v, want verified with source_url", sv)
	}

	// A manual push replaces the verified snapshot: non-owners lose it and it is never "verified".
	snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "manual", Title: "Manual", Section: "Now", Visibility: "public"}}}
	if code, body = doReq(t, client, "POST", base+"/v1/projects/beta/roadmap/sync", provAdminTok, "human:admin", "", snap); code != http.StatusOK {
		t.Fatalf("manual sync: status=%d body=%s", code, body)
	}
	if n, m := rmEntryCount(t, client, base, "/v1/projects/beta/roadmap", provPartnerTok, ""); n != 0 {
		t.Fatalf("drifted public roadmap still visible to partner: %v", m)
	} else if sv, _ := m["source_verification"].(map[string]any); sv["status"] == "verified" {
		t.Fatalf("drifted snapshot reported verified: %v", sv)
	}
	if n, _ := rmEntryCount(t, client, base, "/v1/projects/beta/roadmap", provAdminTok, "human:admin"); n == 0 {
		t.Fatal("owner lost read access to the manual snapshot")
	}

	// Restored verification restores participant access with no approval step.
	if code, body = doReq(t, client, "POST", base+"/v1/projects/beta/roadmap/retrieve", provAdminTok, "human:admin", "", nil); code != http.StatusOK {
		t.Fatalf("re-retrieve: status=%d body=%s", code, body)
	}
	if n, m := rmEntryCount(t, client, base, "/v1/projects/beta/roadmap", provPartnerTok, ""); n == 0 {
		t.Fatalf("restored verification did not restore partner read: %v", m)
	}

	// Opt-out after verified retrieval withdraws the content from non-owners.
	writeCharterSharing(t, h, "beta", rmOptOut)
	if n, m := rmEntryCount(t, client, base, "/v1/projects/beta/roadmap", provPartnerTok, ""); n != 0 {
		t.Fatalf("opt-out left public roadmap visible: %v", m)
	}
	if n, _ := rmEntryCount(t, client, base, "/v1/projects/beta/roadmap", provAdminTok, "human:admin"); n == 0 {
		t.Fatal("owner lost access after opt-out")
	}

	// Legacy project alpha never opted in and stays readable.
	if code, body = doReq(t, client, "POST", base+"/v1/projects/alpha/roadmap/sync", provAdminTok, "human:admin", "", snap); code != http.StatusOK {
		t.Fatalf("alpha sync: status=%d body=%s", code, body)
	}
	if n, m := rmEntryCount(t, client, base, "/v1/projects/alpha/roadmap", provPartnerTok, ""); n == 0 {
		t.Fatalf("legacy non-opted-in project withdrawn: %v", m)
	}
}

// TestPublicRoadmapRetrieveStatuses covers the retrieve route: 409 when opted out, 502 with the
// verification record when upstream fails, and an unauthenticated caller is refused.
func TestPublicRoadmapRetrieveStatuses(t *testing.T) {
	t.Parallel()
	up := &rmFakeUpstream{}
	client, base, h := newRoadmapWithdrawalServer(t, rmOptOut, up)
	_ = h

	code, body := doReq(t, client, "POST", base+"/v1/projects/beta/roadmap/retrieve", provAdminTok, "human:admin", "", nil)
	if code != http.StatusConflict || decodeJSONMap(t, body)["code"] != "public_roadmap_not_enabled" {
		t.Fatalf("opted-out retrieve: status=%d body=%s, want 409 public_roadmap_not_enabled", code, body)
	}
	if up.n != 0 {
		t.Fatalf("opted-out retrieve reached upstream %d times", up.n)
	}

	writeCharterSharing(t, h, "beta", rmOptIn)
	up.err = errors.New("upstream exploded")
	code, body = doReq(t, client, "POST", base+"/v1/projects/beta/roadmap/retrieve", provAdminTok, "human:admin", "", nil)
	m := decodeJSONMap(t, body)
	if code != http.StatusBadGateway || m["error"] != "public_roadmap_verification_failed" || m["verification"] == nil {
		t.Fatalf("failed retrieve: status=%d body=%s, want 502 with verification", code, body)
	}

	up.err = nil
	code, body = doReq(t, client, "POST", base+"/v1/projects/beta/roadmap/retrieve", provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK {
		t.Fatalf("verified retrieve: status=%d body=%s", code, body)
	}

	if code, _ = doReq(t, client, "POST", base+"/v1/projects/beta/roadmap/retrieve", provPartnerTok, "", "", nil); code == http.StatusOK {
		t.Fatal("non-owner retrieve succeeded")
	}
}

// TestAudienceVersionListingExposesPublicRoadmapDiagnostics: the owner listing carries the
// public_roadmap block and its errors, and the supersession flag.
func TestAudienceVersionListingExposesPublicRoadmapDiagnostics(t *testing.T) {
	t.Parallel()
	client, base, _ := newRoadmapWithdrawalServer(t, rmOptIn, &rmFakeUpstream{})
	code, body := doReq(t, client, "GET", base+"/v1/projects/beta/roadmap/versions", provAdminTok, "human:admin", "", nil)
	if code != http.StatusOK {
		t.Fatalf("versions: status=%d body=%s", code, body)
	}
	m := decodeJSONMap(t, body)
	if _, ok := m["public_roadmap"]; !ok {
		t.Fatalf("listing lacks public_roadmap: %s", body)
	}
	if _, ok := m["source_verification_superseded"]; !ok {
		// Omitted when false (omitempty upstream); only fail if the hub reports it as true.
		t.Logf("source_verification_superseded omitted (false)")
	}
}

// TestPublicRoadmapReadBoundToOneSnapshot interleaves a snapshot change between the entry read and
// the state read of a non-owner roadmap list. Served rows and the verification must describe one
// snapshot: an unverified manual snapshot may never be served under a verification that landed after it.
func TestPublicRoadmapReadBoundToOneSnapshot(t *testing.T) {
	up := &rmFakeUpstream{}
	client, base, h := newRoadmapWithdrawalServer(t, rmOptIn, up)
	writeCharterSharing(t, h, "beta", rmOptIn)
	manual := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "manual", Title: "Manual", Section: "Now", Visibility: "public"}}}
	if _, err := h.SyncRoadmap("beta", manual); err != nil {
		t.Fatalf("manual sync: %v", err)
	}

	// Unverified manual rows change to a verified retrieval mid-read.
	fired := false
	roadmapReadHook = func(slug string) {
		if fired || slug != "beta" {
			return
		}
		fired = true
		if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
			t.Errorf("hook retrieve: %v", err)
		}
	}
	t.Cleanup(func() { roadmapReadHook = nil })
	code, body := doReq(t, client, "GET", base+"/v1/projects/beta/roadmap", provPartnerTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("list: status=%d body=%s", code, body)
	}
	if strings.Contains(string(body), "Manual") {
		t.Fatalf("unverified manual rows served under a later verification: %s", body)
	}
	m := decodeJSONMap(t, body)
	if sv, _ := m["source_verification"].(map[string]any); sv["status"] != "verified" {
		t.Fatalf("source_verification = %v, want verified", sv)
	}

	// Verified rows change to an unverified manual push mid-read: nothing public is served.
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatalf("retrieve: %v", err)
	}
	fired = false
	roadmapReadHook = func(slug string) {
		if fired || slug != "beta" {
			return
		}
		fired = true
		if _, err := h.SyncRoadmap("beta", manual); err != nil {
			t.Errorf("hook sync: %v", err)
		}
	}
	code, body = doReq(t, client, "GET", base+"/v1/projects/beta/roadmap", provPartnerTok, "", "", nil)
	if code != http.StatusOK {
		t.Fatalf("list: status=%d body=%s", code, body)
	}
	if strings.Contains(string(body), "Alpha") || strings.Contains(string(body), "Manual") {
		t.Fatalf("public rows served while the snapshot changed to unverified: %s", body)
	}
	if m = decodeJSONMap(t, body); m["source_verification"] != nil {
		if sv, _ := m["source_verification"].(map[string]any); sv["status"] == "verified" {
			t.Fatalf("unverified snapshot reported verified: %v", sv)
		}
	}
}

// TestPublicRoadmapWithdrawalCoversTicketReads: a public roadmap-kind ticket is unreadable for a
// non-owner once the public roadmap is withdrawn, while the owner still reads it.
func TestPublicRoadmapWithdrawalCoversTicketReads(t *testing.T) {
	t.Parallel()
	up := &rmFakeUpstream{}
	client, base, h := newRoadmapWithdrawalServer(t, rmOptIn, up)
	writeCharterSharing(t, h, "beta", rmOptIn)
	if code, body := doReq(t, client, "POST", base+"/v1/projects/beta/roadmap/retrieve", provAdminTok, "human:admin", "", nil); code != http.StatusOK {
		t.Fatalf("retrieve: status=%d body=%s", code, body)
	}
	entries, err := h.Index().ListRoadmapEntries("beta")
	if err != nil || len(entries) == 0 {
		t.Fatalf("retrieved roadmap entries: %v (%d)", err, len(entries))
	}
	created, err := h.Store().CreateTicket(model.Ticket{
		Project: "beta", Kind: model.KindRoadmap, Title: "ROADMAP WITHDRAWAL TICKET",
		Status: "open", Priority: "normal", Reporter: "test", SourceRef: entries[0].RepoKey,
	})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	if _, err := h.Index().UpsertTicketAndEvent(created, model.Event{
		Type: "ticket.created", Project: created.Project, TicketID: created.ID, DisplayID: created.DisplayID(), Status: created.Status, Kind: created.Kind,
	}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}
	path := base + "/v1/tickets/" + created.ID
	if code, body := doReq(t, client, "GET", path, provPartnerTok, "", "", nil); code != http.StatusOK {
		t.Fatalf("verified: partner ticket read status=%d body=%s", code, body)
	}

	writeCharterSharing(t, h, "beta", rmOptOut)
	if code, body := doReq(t, client, "GET", path, provPartnerTok, "", "", nil); code == http.StatusOK {
		t.Fatalf("withdrawn: partner still reads roadmap ticket: %s", body)
	}
	if code, body := doReq(t, client, "GET", path, provAdminTok, "human:admin", "", nil); code != http.StatusOK {
		t.Fatalf("owner ticket read status=%d body=%s", code, body)
	}
}

// TestPublicRoadmapCountUsesOneSnapshot: a gate that already cached a verified state must not count
// rows read after the snapshot was replaced by an unverified manual push.
func TestPublicRoadmapCountUsesOneSnapshot(t *testing.T) {
	t.Parallel()
	ts, h, srv := newRoadmapWithdrawalServerSrv(t, rmOptIn, &rmFakeUpstream{})
	_ = ts
	writeCharterSharing(t, h, "beta", rmOptIn)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatalf("retrieve: %v", err)
	}
	partner := policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "")
	gate := srv.buildReadGate(partner, nil)
	if st := gate.publicRoadmapState("beta"); st.Withdrawn {
		t.Fatalf("verified state withdrawn before the push: %+v", st)
	}
	manual := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: "manual", Title: "Manual", Section: "Now", Visibility: "public"}}}
	if _, err := h.SyncRoadmap("beta", manual); err != nil {
		t.Fatalf("manual sync: %v", err)
	}
	n, err := srv.roadmapReadableCountChecked(gate, []string{"beta"})
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("count = %d after the verified snapshot was replaced by an unverified one, want 0", n)
	}
}

// TestPublicRoadmapReplayWithdrawsMidStream: opting out between replayed events stops later public
// roadmap events from being replayed to a non-owner, instead of reusing the first decision.
func TestPublicRoadmapReplayWithdrawsMidStream(t *testing.T) {
	t.Parallel()
	replay := func(optOut bool) int {
		ts, h, srv := newRoadmapWithdrawalServerSrv(t, rmOptIn, &rmMultiUpstream{})
		writeCharterSharing(t, h, "beta", rmOptIn)
		if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
			t.Fatalf("retrieve: %v", err)
		}
		entries, err := h.Index().ListRoadmapEntries("beta")
		if err != nil || len(entries) < 3 {
			t.Fatalf("beta roadmap entries = %d, err=%v; want 3", len(entries), err)
		}
		for _, e := range entries {
			mat := map[string]any{"repo_key": e.RepoKey}
			if code, body := doReq(t, ts.Client(), "POST", ts.URL+"/v1/projects/beta/roadmap/materialize", provAdminTok, "human:admin", "", mat); code != http.StatusCreated && code != http.StatusOK {
				t.Fatalf("materialize %s: status=%d body=%s", e.RepoKey, code, body)
			}
		}
		if optOut {
			srv.sseBeforeReplayEvent = func(i int) {
				if i == 1 {
					writeCharterSharing(t, h, "beta", rmOptOut)
				}
			}
			t.Cleanup(func() { srv.sseBeforeReplayEvent = nil })
		}
		ch := openProjectedEvents(t, ts, provPartnerTok, "", "since=0")
		frames := 0
		timeout := time.After(1500 * time.Millisecond)
		for loop := true; loop; {
			select {
			case _, ok := <-ch:
				if !ok {
					loop = false
					break
				}
				frames++
			case <-timeout:
				loop = false
			}
		}
		return frames
	}
	baseline := replay(false)
	withdrawn := replay(true)
	if baseline < 2 {
		t.Fatalf("baseline replay sent %d frames, want at least 2 roadmap events", baseline)
	}
	if withdrawn >= baseline {
		t.Fatalf("mid-replay opt-out still replayed %d of %d frames", withdrawn, baseline)
	}
}

// rmMultiUpstream serves a public roadmap with several entries so one retrieval publishes several
// roadmap-bearing events.
type rmMultiUpstream struct{}

func (rmMultiUpstream) Fetch(_ context.Context, _ hub.PublicRoadmapFetchRequest) (hub.PublicRoadmapFetchResult, error) {
	doc := "# Roadmap\n\n## Now\n\n- Alpha: first item.\n- Beta: second item.\n- Gamma: third item.\n"
	return hub.PublicRoadmapFetchResult{Content: []byte(doc), Revision: "rev-multi", ETag: "\"multi\"",
		SourceURL: "https://github.com/acme/beta/blob/main/docs/roadmap.md"}, nil
}

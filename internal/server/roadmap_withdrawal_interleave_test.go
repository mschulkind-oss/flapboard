package server

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

// rmAudOptIn and rmAudOptOut make the partner bridge a roadmap audience member, so its event stream
// is projected. Opting out keeps the audience, so only the public roadmap withdrawal changes.
const rmAudOptIn = rmOptIn + "roadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"
const rmAudOptOut = rmOptOut + "roadmap_audiences:\n  - name: partners\n    principals: [bridge:partner]\n"

// TestPublicRoadmapProjectedReplayWithdrawsMidStream: in projected (audience) mode, opting out after the
// first replayed event stops the replay, so no later withdrawn roadmap event reaches the caller.
func TestPublicRoadmapProjectedReplayWithdrawsMidStream(t *testing.T) {
	t.Parallel()
	replay := func(optOut bool) int {
		ts, h, srv := newRoadmapWithdrawalServerSrv(t, rmAudOptIn, &rmMultiUpstream{})
		writeCharterSharing(t, h, "beta", rmAudOptIn)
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
					writeCharterSharing(t, h, "beta", rmAudOptOut)
				}
			}
			t.Cleanup(func() { srv.sseBeforeReplayEvent = nil })
		}
		ch := openProjectedEvents(t, ts, provPartnerTok, "", "since=0")
		frames := 0
		timeout := time.After(1500 * time.Millisecond)
		for loop := true; loop; {
			select {
			case f, ok := <-ch:
				if !ok {
					loop = false
					break
				}
				if optOut && strings.Contains(f.data, "Gamma") {
					t.Fatalf("withdrawn roadmap event replayed after opt-out: %+v", f)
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
		t.Fatalf("baseline projected replay sent %d frames, want at least 2", baseline)
	}
	if withdrawn >= baseline {
		t.Fatalf("mid-replay opt-out still replayed %d of %d frames", withdrawn, baseline)
	}
}

// newMaterializeInterleaveServer is a non-owner partner that may file tickets and read roadmap entries,
// over beta with the given sharing, with one verified public roadmap entry materialized on demand.
func newMaterializeInterleaveServer(t *testing.T, sharing string) (*http.Client, string, *hub.Hub, *Server, []string) {
	t.Helper()
	partnerID := policy.PrincipalFromToken(config.ResolvedToken{Name: "partner", Kind: "bridge"}, "").ID
	grant := model.PolicyRule{
		Effect:       "allow",
		Actions:      []string{"project:discover", "roadmap:read", "ticket:read", "ticket:file"},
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
	h.SetPublicRoadmapFetcher(&rmMultiUpstream{})
	writeCharterSharing(t, h, "beta", sharing)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err != nil {
		t.Fatalf("retrieve: %v", err)
	}
	entries, err := h.Index().ListRoadmapEntries("beta")
	if err != nil || len(entries) == 0 {
		t.Fatalf("beta roadmap entries = %d, err=%v", len(entries), err)
	}
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, e.RepoKey)
	}
	return ts.Client(), ts.URL, h, srv, keys
}

// TestRoadmapMaterializeRefusesInterleavedChange: a sync that replaces the key with unverified content,
// or an opt-out, between authorization and materialization yields a refusal, not the new content.
func TestRoadmapMaterializeRefusesInterleavedChange(t *testing.T) {
	t.Parallel()
	const replacedTitle = "Replaced unverified title"
	for _, tc := range []struct {
		name    string
		sharing string
		change  func(t *testing.T, h *hub.Hub, key string)
	}{
		{"source-sync-replaces-key", rmOptIn, func(t *testing.T, h *hub.Hub, key string) {
			snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: key, Title: replacedTitle, Section: "Now", Visibility: "public", Body: "unverified"}}}
			if _, err := h.SyncRoadmap("beta", snap); err != nil {
				t.Fatalf("replacing sync: %v", err)
			}
		}},
		{"source-opt-out", rmOptIn, func(t *testing.T, h *hub.Hub, key string) {
			writeCharterSharing(t, h, "beta", rmOptOut)
		}},
		{"audience-sync-replaces-key", rmAudOptIn, func(t *testing.T, h *hub.Hub, key string) {
			snap := model.RoadmapSnapshot{Entries: []model.RoadmapEntry{{RepoKey: key, Title: replacedTitle, Section: "Now", Visibility: "public", Body: "unverified"}}}
			if _, err := h.SyncRoadmap("beta", snap); err != nil {
				t.Fatalf("replacing sync: %v", err)
			}
		}},
		{"audience-opt-out", rmAudOptIn, func(t *testing.T, h *hub.Hub, key string) {
			writeCharterSharing(t, h, "beta", rmAudOptOut)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, base, h, srv, keys := newMaterializeInterleaveServer(t, tc.sharing)
			key := keys[0]
			// Without an interleaving the same request on a second key materializes, so the refusal below
			// is caused by the change, not by a policy that denies the partner outright.
			if code, body := doReq(t, client, "POST", base+"/v1/projects/beta/roadmap/materialize", provPartnerTok, "bridge:partner", "", map[string]any{"repo_key": keys[1]}); code != http.StatusCreated && code != http.StatusOK {
				t.Fatalf("baseline materialize: status=%d body=%s", code, body)
			}
			srv.roadmapMaterializeHook = func() { tc.change(t, h, key) }
			t.Cleanup(func() { srv.roadmapMaterializeHook = nil })
			mat := map[string]any{"repo_key": key}
			code, body := doReq(t, client, "POST", base+"/v1/projects/beta/roadmap/materialize", provPartnerTok, "bridge:partner", "", mat)
			if code == http.StatusCreated || code == http.StatusOK {
				t.Fatalf("interleaved materialize served content: status=%d body=%s", code, body)
			}
			if strings.Contains(string(body), replacedTitle) {
				t.Fatalf("refusal leaked replaced content: %s", body)
			}
		})
	}
}

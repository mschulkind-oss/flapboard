package hub

import (
	"context"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// TestRetrievePublicRoadmapRevokedDuringFetchIsNotOverwritten: a manual revocation that lands while
// the upstream fetch is in flight must block the verified write, so the revoked record survives.
func TestRetrievePublicRoadmapRevokedDuringFetchIsNotOverwritten(t *testing.T) {
	var st *store.MarkdownStore
	var revokeOnce bool
	up := &fakeUpstream{respond: func(int) (PublicRoadmapFetchResult, error) {
		if !revokeOnce {
			revokeOnce = true
			rec := model.RoadmapVerificationRecord{Status: model.VerificationFailed, Reason: "revoked", PublicManaged: true}
			_ = st.SaveSourceVerification("beta", rec)
		}
		return ok200(`"v1"`), nil
	}}
	var h *Hub
	h, st = retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	if _, err := h.RetrievePublicRoadmap(context.Background(), "beta"); err == nil {
		t.Fatal("retrieval succeeded despite revocation during fetch")
	}
	rec, err := st.LoadSourceVerification("beta")
	if err != nil || rec == nil || rec.Status != model.VerificationFailed {
		t.Fatalf("revoked record was overwritten: rec=%+v err=%v", rec, err)
	}
}

// TestRetrievePublicRoadmapCancelledLeaderStillCompletes: the shared flight runs detached from the
// leader's context, so a cancelled leader does not fail the fetch for coalesced followers.
func TestRetrievePublicRoadmapCancelledLeaderStillCompletes(t *testing.T) {
	up := &fakeUpstream{respond: func(int) (PublicRoadmapFetchResult, error) { return ok200(`"v1"`), nil }}
	h, _ := retrieveHub(t, publicRoadmapSharing(true, "main"), up)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.RetrievePublicRoadmap(ctx, "beta"); err != nil {
		t.Fatalf("cancelled leader failed the shared retrieval: %v", err)
	}
	if up.count() != 1 {
		t.Fatalf("upstream calls = %d, want 1", up.count())
	}
}

package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// nonAudienceFixture is the projected fixture with beta public, its partner audience removed (the
// partner is a non-audience caller), and the Server exposed for the sseAfterSubscribe seam.
func nonAudienceFixture(t *testing.T) (*httptest.Server, *hub.Hub, *Server, string) {
	t.Helper()
	ts, h, srv := newProvenanceServerSrv(t, model.PolicyConfig{Rules: []model.PolicyRule{projectedPartnerGrant()}}, projectedPartnerSharing)
	last := seedBetaTickets(t, h)
	writeCharterSharing(t, h, "beta", projectedNoAudienceSharing)
	return ts, h, srv, last
}

// breakCatalogRoot makes the store root unreadable so the catalog load fails (ListProjects returns an
// error only when the root itself cannot be read). Restored at cleanup.
func breakCatalogRoot(t *testing.T, h *hub.Hub) func() {
	t.Helper()
	root := h.Store().Root()
	saved := root + ".saved"
	return func() {
		_ = os.Rename(root, saved)
		_ = os.WriteFile(root, []byte("not a directory"), 0o644)
		t.Cleanup(func() {
			_ = os.Remove(root)
			_ = os.Rename(saved, root)
		})
	}
}

// assertNoDataFrames drains ch until it closes and fails on any frame: a fail-closed stream must
// close cleanly without a global head, replay, or global-seq frame.
func assertNoDataFrames(t *testing.T, ch <-chan sseFrame) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case f, ok := <-ch:
			if !ok {
				return
			}
			t.Fatalf("fail-closed non-audience stream emitted frame %+v", f)
		case <-timeout:
			t.Fatalf("non-audience stream did not close")
		}
	}
}

// TestEventsNonAudienceCatalogErrAfterSubscribeEmitsNothing: a catalog load error that appears between
// Subscribe and the replay gate closes the non-audience stream without any replay or global frame.
func TestEventsNonAudienceCatalogErrAfterSubscribeEmitsNothing(t *testing.T) {
	t.Parallel()
	ts, h, srv, _ := nonAudienceFixture(t)
	breakRoot := breakCatalogRoot(t, h)
	srv.sseAfterSubscribe = breakRoot
	t.Cleanup(func() { srv.sseAfterSubscribe = nil })
	assertNoDataFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "since=0"))
}

// TestEventsNonAudienceEntryAfterSubscribeEmitsNothing: an audience view that appears between Subscribe
// and the replay gate closes the non-audience stream without any replay or global frame.
func TestEventsNonAudienceEntryAfterSubscribeEmitsNothing(t *testing.T) {
	t.Parallel()
	ts, h, srv, _ := nonAudienceFixture(t)
	path := filepath.Join(h.Store().Root(), "beta", store.SharingFileName)
	srv.sseAfterSubscribe = func() {
		_ = os.WriteFile(path, []byte(projectedPartnerSharing), 0o644)
	}
	t.Cleanup(func() { srv.sseAfterSubscribe = nil })
	assertNoDataFrames(t, openProjectedEvents(t, ts, provPartnerTok, "", "since=0"))
}

// TestEventsNonAudienceOpenStreamCatalogLoadErrSuppressesGlobalSeq: a non-audience stream already open
// whose live gate hits a catalog load error emits no global-seq frame and closes for reconnect.
func TestEventsNonAudienceOpenStreamCatalogLoadErrSuppressesGlobalSeq(t *testing.T) {
	t.Parallel()
	ts, h, srv, last := nonAudienceFixture(t)
	ch := openProjectedEvents(t, ts, provPartnerTok, "", "since=0")
	readProjectedFrames(t, ch, last)

	// The catalog breaks inside the live gate of the next event, so that gate sees loadErr.
	srv.sseBeforeLiveGate = breakCatalogRoot(t, h)
	t.Cleanup(func() { srv.sseBeforeLiveGate = nil })
	if _, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "alpha", Kind: "task", Title: "alpha after non-audience catalog failure", Actor: "project:alpha/agent"}); err != nil {
		t.Fatalf("CreateTicket alpha: %v", err)
	}
	assertNoDataFrames(t, ch)
}

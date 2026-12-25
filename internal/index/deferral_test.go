package index

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

type deferFixture struct {
	idx *Index
	tk  model.Ticket
	t0  time.Time
}

func newDeferFixture(t *testing.T) *deferFixture {
	t.Helper()
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	tk := model.Ticket{ID: "ALPHA-1", Project: "alpha", Kind: "bug", Priority: "normal", Slug: "t", Status: "open", Title: "triage", Reporter: "project:beta/agent", CreatedAt: base, UpdatedAt: base}
	return openDeferFixture(t, filepath.Join(t.TempDir(), "flapboard.db"), tk)
}

// openDeferFixture opens an index at dbPath, registers the alpha/beta projects, and seeds tk.
func openDeferFixture(t *testing.T, dbPath string, tk model.Ticket) *deferFixture {
	t.Helper()
	idx, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	for _, slug := range []string{"alpha", "beta"} {
		if err := idx.UpsertProject(model.Project{Slug: slug, DisplayName: slug, IDPrefix: model.ProjectPrefix(slug), CreatedAt: tk.CreatedAt, UpdatedAt: tk.CreatedAt}); err != nil {
			t.Fatalf("UpsertProject: %v", err)
		}
	}
	if _, err := idx.UpsertTicketAndEvent(tk, model.Event{Type: "ticket.created", Project: "alpha", TicketID: tk.ID, Actor: "r"}, ""); err != nil {
		t.Fatalf("UpsertTicketAndEvent: %v", err)
	}
	return &deferFixture{idx: idx, tk: tk, t0: tk.UpdatedAt}
}

func (f *deferFixture) current(t *testing.T) (time.Time, int) {
	t.Helper()
	cur, _, err := f.idx.GetTicket(f.tk.ID)
	if err != nil {
		t.Fatalf("GetTicket: %v", err)
	}
	counts, err := f.idx.CommentCounts()
	if err != nil {
		t.Fatalf("CommentCounts: %v", err)
	}
	return cur.UpdatedAt, counts[f.tk.ID]
}

func (f *deferFixture) defer_(t *testing.T, project string) (model.AttentionDeferral, bool) {
	t.Helper()
	at, n := f.current(t)
	def, ok, err := f.idx.UpsertAttentionDeferral(project, f.tk.ID, "rev", at, n, at.Add(time.Minute), at.Add(6*time.Minute))
	if err != nil {
		t.Fatalf("UpsertAttentionDeferral: %v", err)
	}
	return def, ok
}

func (f *deferFixture) rowCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.idx.db.QueryRow(`SELECT COUNT(*) FROM attention_deferrals`).Scan(&n); err != nil {
		t.Fatalf("count deferrals: %v", err)
	}
	return n
}

func (f *deferFixture) alphaPending(t *testing.T, opts AttentionOptions) AttentionListResult {
	t.Helper()
	res, err := f.idx.ListAttentionWithOptions([]string{"alpha"}, opts)
	if err != nil {
		t.Fatalf("ListAttentionWithOptions: %v", err)
	}
	return res
}

func TestDeferralCoversAndCountsCoveredItems(t *testing.T) {
	f := newDeferFixture(t)
	if got := f.alphaPending(t, AttentionOptions{Now: f.t0.Add(time.Second)}); len(got.Items) != 1 {
		t.Fatalf("expected 1 pending item before defer, got %+v", got)
	}
	if _, ok := f.defer_(t, "alpha"); !ok {
		t.Fatal("expected deferral to match current revision")
	}
	now := f.t0.Add(time.Second)
	res := f.alphaPending(t, AttentionOptions{Now: now})
	if len(res.Items) != 0 || res.DeferredCount != 1 {
		t.Fatalf("default view: items=%d deferred_count=%d, want 0/1", len(res.Items), res.DeferredCount)
	}
	res = f.alphaPending(t, AttentionOptions{Now: now, IncludeDeferred: true})
	if len(res.Items) != 1 || res.Items[0].Deferral == nil || res.Items[0].Deferral.Revision != "rev" {
		t.Fatalf("include_deferred view: %+v", res)
	}
	if res.DeferredCount != 0 {
		t.Fatalf("include_deferred should not count retained items, got %d", res.DeferredCount)
	}
	// Expired by time: coverage ends at expires_at.
	res = f.alphaPending(t, AttentionOptions{Now: f.t0.Add(7 * time.Minute)})
	if len(res.Items) != 1 || res.DeferredCount != 0 {
		t.Fatalf("expired coverage should re-surface item, got %+v", res)
	}
}

func TestDeferralUpsertMatchedFalseDoesNotReplaceNewerRow(t *testing.T) {
	f := newDeferFixture(t)
	first, ok := f.defer_(t, "alpha")
	if !ok {
		t.Fatal("first upsert should match")
	}
	stale := f.t0.Add(-time.Hour)
	if _, ok, err := f.idx.UpsertAttentionDeferral("alpha", f.tk.ID, "stale", stale, 0, stale, stale.Add(time.Minute)); err != nil || ok {
		t.Fatalf("stale upsert: ok=%v err=%v, want matched=false", ok, err)
	}
	var gen uint64
	var rev string
	if err := f.idx.db.QueryRow(`SELECT gen, revision FROM attention_deferrals WHERE project='alpha' AND ticket_id=?`, f.tk.ID).Scan(&gen, &rev); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if gen != first.Gen || rev != "rev" {
		t.Fatalf("stale upsert replaced row: gen=%d rev=%q, want gen=%d rev=rev", gen, rev, first.Gen)
	}
	second, ok := f.defer_(t, "alpha")
	if !ok || second.Gen <= first.Gen {
		t.Fatalf("renewal gen=%d (ok=%v) must exceed %d", second.Gen, ok, first.Gen)
	}
}

func TestDeferralProjectIsolation(t *testing.T) {
	f := newDeferFixture(t)
	f.defer_(t, "alpha")
	if ok, err := f.idx.DeleteAttentionDeferral("beta", f.tk.ID); err != nil || ok {
		t.Fatalf("beta delete of alpha deferral: ok=%v err=%v", ok, err)
	}
	if f.rowCount(t) != 1 {
		t.Fatal("cross-project delete removed alpha's deferral")
	}
	res := f.alphaPending(t, AttentionOptions{Now: f.t0.Add(time.Second)})
	if res.DeferredCount != 1 {
		t.Fatalf("alpha deferral should still count, got %d", res.DeferredCount)
	}
	if ok, err := f.idx.DeleteAttentionDeferral("ALPHA", f.tk.ID); err != nil || !ok {
		t.Fatalf("alpha delete (case-insensitive project): ok=%v err=%v", ok, err)
	}
}

func TestDeferralExpiryClaimsGenerationOnce(t *testing.T) {
	f := newDeferFixture(t)
	d, _ := f.defer_(t, "alpha")
	before, err := f.idx.HeadSeq()
	if err != nil {
		t.Fatalf("HeadSeq: %v", err)
	}
	stale := d
	stale.Gen = d.Gen + 99
	if _, expired, err := f.idx.ExpireAttentionDeferral(stale, expiryEvent(d)); err != nil || expired {
		t.Fatalf("wrong-gen claim: expired=%v err=%v", expired, err)
	}
	ev, expired, err := f.idx.ExpireAttentionDeferral(d, expiryEvent(d))
	if err != nil || !expired {
		t.Fatalf("expiry claim: expired=%v err=%v", expired, err)
	}
	if ev.Seq <= before || ev.Type != model.AttentionDeferralExpiredEventType {
		t.Fatalf("expiry event seq=%d before=%d type=%s", ev.Seq, before, ev.Type)
	}
	if _, expired, err := f.idx.ExpireAttentionDeferral(d, expiryEvent(d)); err != nil || expired {
		t.Fatalf("second claim of same gen must not fire: expired=%v err=%v", expired, err)
	}
	if f.rowCount(t) != 0 {
		t.Fatal("expired row not deleted")
	}
	after, err := f.idx.HeadSeq()
	if err != nil || after != ev.Seq {
		t.Fatalf("HeadSeq=%d err=%v, want %d", after, err, ev.Seq)
	}
}

func expiryEvent(d model.AttentionDeferral) model.Event {
	return model.Event{
		Type:     model.AttentionDeferralExpiredEventType,
		Project:  d.Project,
		TicketID: d.TicketID,
		Actor:    "flapboard",
		Payload:  map[string]any{"for_project": d.Project, "revision": d.Revision},
	}
}

func TestDeferralInvalidatedByRelevantMutations(t *testing.T) {
	f := newDeferFixture(t)

	// Pure ack by another project must not invalidate alpha's deferral.
	f.defer_(t, "alpha")
	beta := model.Event{Type: "ticket.acked", Project: "alpha", TicketID: f.tk.ID, Actor: "beta", Payload: map[string]any{"acked_by": "beta"}}
	if _, err := f.idx.UpsertTicketAndEvent(f.tk, beta, ""); err != nil {
		t.Fatalf("beta ack: %v", err)
	}
	if f.rowCount(t) != 1 {
		t.Fatal("unrelated ack invalidated deferral")
	}

	// Watcher bookkeeping must not invalidate either.
	w := model.Event{Type: "ticket.watchers_changed", Project: "alpha", TicketID: f.tk.ID, Actor: "beta"}
	if _, err := f.idx.UpsertTicketAndEvent(f.tk, w, ""); err != nil {
		t.Fatalf("watchers_changed: %v", err)
	}
	if f.rowCount(t) != 1 {
		t.Fatal("watcher bookkeeping invalidated deferral")
	}

	// A comment is a newer relevant revision and must delete the row in the same transaction.
	c := model.Comment{ID: "c1", TicketID: f.tk.ID, Author: "alpha", Body: "reply", CreatedAt: f.t0.Add(2 * time.Second)}
	if _, err := f.idx.AddCommentAndEvent(f.tk, c, model.Event{Type: "comment.added", Project: "alpha", TicketID: f.tk.ID, Actor: "alpha"}, ""); err != nil {
		t.Fatalf("AddCommentAndEvent: %v", err)
	}
	if f.rowCount(t) != 0 {
		t.Fatal("comment did not invalidate deferral")
	}

	// Ack by the deferring project clears its own deferral (acknowledgement path).
	f.defer_(t, "alpha")
	ack := model.Event{Type: "ticket.acked", Project: "alpha", TicketID: f.tk.ID, Actor: "alpha", Payload: map[string]any{"acked_by": "alpha"}}
	if _, err := f.idx.UpsertTicketAndEvent(f.tk, ack, ""); err != nil {
		t.Fatalf("alpha ack: %v", err)
	}
	if f.rowCount(t) != 0 {
		t.Fatal("acknowledgement did not cancel own deferral")
	}
}

func TestDeferralRebuildClearsRows(t *testing.T) {
	f := newDeferFixture(t)
	f.defer_(t, "alpha")
	if _, _, err := f.idx.Rebuild(nil, nil); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if f.rowCount(t) != 0 {
		t.Fatal("Rebuild did not clear attention_deferrals")
	}
}

func TestDeferralInvalidatedInsideEventBatch(t *testing.T) {
	f := newDeferFixture(t)
	f.defer_(t, "alpha")
	b := f.idx.BeginEventBatch()
	c := model.Comment{ID: "c1", TicketID: f.tk.ID, Author: "alpha", Body: "reply", CreatedAt: f.t0.Add(2 * time.Second)}
	if _, err := b.AddCommentAndEvent(f.tk, c, model.Event{Type: "comment.added", Project: "alpha", TicketID: f.tk.ID, Actor: "alpha"}, ""); err != nil {
		b.Release()
		t.Fatalf("batch comment: %v", err)
	}
	b.Release()
	if f.rowCount(t) != 0 {
		t.Fatal("batched comment did not invalidate deferral")
	}
}

// TestDeferralExpiryAdvancesProjectCursorAndStaysOutOfReplay proves that expiry advances only the
// affected project's attention cursor (LatestSeq) for both a direct item and an audience-projected
// item, and that the persisted expiry event never reaches an ordinary --for replay.
func TestDeferralExpiryAdvancesProjectCursorAndStaysOutOfReplay(t *testing.T) {
	f := newDeferFixture(t)
	// Audience-projected item for beta: a targeted comment from alpha's ticket.
	c := model.Comment{ID: "c1", TicketID: f.tk.ID, Author: "project:alpha/agent", To: []string{"beta"}, Body: "for beta", CreatedAt: f.t0.Add(time.Second)}
	cur := f.tk
	cur.UpdatedAt = c.CreatedAt
	commentEv, err := f.idx.AddCommentAndEvent(cur, c, model.Event{Type: "comment.created", Project: "alpha", TicketID: f.tk.ID, Actor: "project:alpha/agent", Payload: map[string]any{"to": []string{"beta"}}}, "")
	if err != nil {
		t.Fatalf("AddCommentAndEvent: %v", err)
	}
	now := f.t0.Add(2 * time.Second)
	alphaBefore := f.alphaPending(t, AttentionOptions{Now: now})
	betaBefore, err := f.idx.ListAttentionWithOptions([]string{"beta"}, AttentionOptions{Now: now})
	if err != nil {
		t.Fatalf("beta list: %v", err)
	}
	if len(alphaBefore.Items) != 1 || len(betaBefore.Items) != 1 {
		t.Fatalf("expected one direct alpha and one audience beta item, got alpha=%+v beta=%+v", alphaBefore, betaBefore)
	}
	origAlphaSeq, origBetaSeq := alphaBefore.Items[0].LatestSeq, betaBefore.Items[0].LatestSeq
	if origBetaSeq < commentEv.Seq {
		t.Fatalf("beta seq %d should reflect comment seq %d", origBetaSeq, commentEv.Seq)
	}

	d, ok := f.defer_(t, "alpha")
	if !ok {
		t.Fatal("deferral should match current revision")
	}
	before, err := f.idx.HeadSeq()
	if err != nil {
		t.Fatalf("HeadSeq: %v", err)
	}
	ev, expired, err := f.idx.ExpireAttentionDeferral(d, expiryEvent(d))
	if err != nil || !expired {
		t.Fatalf("expiry: expired=%v err=%v", expired, err)
	}

	alphaAfter := f.alphaPending(t, AttentionOptions{Now: now})
	if len(alphaAfter.Items) != 1 || alphaAfter.Items[0].LatestSeq != ev.Seq || ev.Seq <= origAlphaSeq {
		t.Fatalf("alpha cursor must advance to expiry seq %d (orig %d): %+v", ev.Seq, origAlphaSeq, alphaAfter)
	}
	betaAfter, err := f.idx.ListAttentionWithOptions([]string{"beta"}, AttentionOptions{Now: now})
	if err != nil || len(betaAfter.Items) != 1 || betaAfter.Items[0].LatestSeq != origBetaSeq {
		t.Fatalf("beta cursor must stay %d: %+v err=%v", origBetaSeq, betaAfter, err)
	}

	// Ordinary --for replay (no explicit Types) must not surface the expiry event for either project.
	for _, p := range []string{"alpha", "beta"} {
		evs, err := f.idx.EventsSince(before, EventFilter{ForProjects: []string{p}})
		if err != nil {
			t.Fatalf("EventsSince(%s): %v", p, err)
		}
		for _, got := range evs {
			if got.Type == model.AttentionDeferralExpiredEventType {
				t.Fatalf("ordinary %s replay leaked expiry event: %+v", p, got)
			}
		}
	}
}

// TestDeferralProjectedSequenceDoesNotLeakAcrossProjects checks that a deferral held by beta for
// an audience-projected item does not move alpha's direct cursor, and vice versa.
func TestDeferralProjectedSequenceDoesNotLeakAcrossProjects(t *testing.T) {
	f := newDeferFixture(t)
	c := model.Comment{ID: "c1", TicketID: f.tk.ID, Author: "project:alpha/agent", To: []string{"beta"}, Body: "for beta", CreatedAt: f.t0.Add(time.Second)}
	cur := f.tk
	cur.UpdatedAt = c.CreatedAt
	if _, err := f.idx.AddCommentAndEvent(cur, c, model.Event{Type: "comment.created", Project: "alpha", TicketID: f.tk.ID, Actor: "project:alpha/agent", Payload: map[string]any{"to": []string{"beta"}}}, ""); err != nil {
		t.Fatalf("AddCommentAndEvent: %v", err)
	}
	now := f.t0.Add(2 * time.Second)
	betaBefore, err := f.idx.ListAttentionWithOptions([]string{"beta"}, AttentionOptions{Now: now})
	if err != nil || len(betaBefore.Items) != 1 {
		t.Fatalf("beta before: %+v err=%v", betaBefore, err)
	}
	alphaBefore := f.alphaPending(t, AttentionOptions{Now: now})
	if len(alphaBefore.Items) != 1 {
		t.Fatalf("alpha before: %+v", alphaBefore)
	}

	// Beta defers its audience item; alpha's direct cursor must not move.
	at, n := f.current(t)
	bd, ok, err := f.idx.UpsertAttentionDeferral("beta", f.tk.ID, "rev", at, n, at.Add(time.Minute), at.Add(6*time.Minute))
	if err != nil || !ok {
		t.Fatalf("beta defer: ok=%v err=%v", ok, err)
	}
	alphaMid := f.alphaPending(t, AttentionOptions{Now: now})
	if len(alphaMid.Items) != 1 || alphaMid.Items[0].LatestSeq != alphaBefore.Items[0].LatestSeq || alphaMid.DeferredCount != 0 {
		t.Fatalf("beta deferral leaked into alpha view: %+v", alphaMid)
	}
	betaMid, err := f.idx.ListAttentionWithOptions([]string{"beta"}, AttentionOptions{Now: now})
	if err != nil || len(betaMid.Items) != 0 || betaMid.DeferredCount != 1 {
		t.Fatalf("beta deferral should hide its own item: %+v err=%v", betaMid, err)
	}

	// Expiring beta's deferral advances only beta's cursor.
	alphaSeq := alphaMid.Items[0].LatestSeq
	ev, expired, err := f.idx.ExpireAttentionDeferral(bd, expiryEvent(bd))
	if err != nil || !expired {
		t.Fatalf("beta expiry: expired=%v err=%v", expired, err)
	}
	betaAfter, err := f.idx.ListAttentionWithOptions([]string{"beta"}, AttentionOptions{Now: now})
	if err != nil || len(betaAfter.Items) != 1 || betaAfter.Items[0].LatestSeq != ev.Seq {
		t.Fatalf("beta cursor must advance to %d: %+v err=%v", ev.Seq, betaAfter, err)
	}
	alphaAfter := f.alphaPending(t, AttentionOptions{Now: now})
	if len(alphaAfter.Items) != 1 || alphaAfter.Items[0].LatestSeq != alphaSeq {
		t.Fatalf("beta expiry moved alpha cursor from %d: %+v", alphaSeq, alphaAfter)
	}
}

// TestDeferralLeavesCanonicalMarkdownUnchanged proves deferral writes, expiry, invalidation, and a
// clean reindex never touch canonical ticket Markdown under the store directory. The index lives
// inside the hashed store directory and is seeded from the ticket the store actually wrote.
func TestDeferralLeavesCanonicalMarkdownUnchanged(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewMarkdownStore(dir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	for _, slug := range []string{"alpha", "beta"} {
		if _, err := st.AdoptProject(model.Project{Slug: slug}); err != nil {
			t.Fatalf("AdoptProject: %v", err)
		}
	}
	created, err := st.CreateTicket(model.Ticket{Project: "alpha", Kind: "bug", Title: "canon", Reporter: "project:beta/agent"})
	if err != nil {
		t.Fatalf("CreateTicket: %v", err)
	}
	f := openDeferFixture(t, filepath.Join(dir, "flapboard.db"), created)
	before := treeDigest(t, dir)

	d, ok := f.defer_(t, "alpha")
	if !ok {
		t.Fatal("deferral should match")
	}
	if _, expired, err := f.idx.ExpireAttentionDeferral(d, expiryEvent(d)); err != nil || !expired {
		t.Fatalf("expiry: expired=%v err=%v", expired, err)
	}
	f.defer_(t, "alpha")
	c := model.Comment{ID: "c1", TicketID: f.tk.ID, Author: "alpha", Body: "reply", CreatedAt: f.t0.Add(2 * time.Second)}
	if _, err := f.idx.AddCommentAndEvent(f.tk, c, model.Event{Type: "comment.added", Project: "alpha", TicketID: f.tk.ID, Actor: "alpha"}, ""); err != nil {
		t.Fatalf("AddCommentAndEvent: %v", err)
	}
	if _, _, err := f.idx.Rebuild(nil, nil); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if after := treeDigest(t, dir); after != before {
		t.Fatalf("canonical markdown changed: before=%s after=%s", before, after)
	}
}

func treeDigest(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err != nil || de.IsDir() {
			return err
		}
		if strings.HasPrefix(de.Name(), "flapboard.db") {
			return nil // SQLite ephemeral files are excluded from the canonical digest.
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		h.Write([]byte(rel))
		h.Write([]byte{0})
		h.Write(b)
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

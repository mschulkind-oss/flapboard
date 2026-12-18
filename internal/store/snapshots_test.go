package store

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestSnapshotStoreRoundTripAndEmpty(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}

	if _, err := st.LoadRoadmapSnapshot("alpha"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LoadRoadmapSnapshot missing = %v, want ErrNotFound", err)
	}
	if _, err := st.LoadDocsSnapshot("alpha"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LoadDocsSnapshot missing = %v, want ErrNotFound", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	rsnap := model.RoadmapSnapshot{
		Project:     "alpha",
		ContentHash: "sha256:abc",
		SyncedAt:    now,
		Entries: []model.RoadmapEntry{
			{
				RepoKey:    "docs/design/foo.md",
				Title:      "Foo design",
				DocPath:    "docs/design/foo.md",
				Visibility: model.VisibilityPublic,
			},
		},
	}
	if err := st.SaveRoadmapSnapshot("alpha", rsnap); err != nil {
		t.Fatalf("SaveRoadmapSnapshot: %v", err)
	}

	// Verify canonical location under <store>/<project>/snapshots/
	if _, err := os.Stat(filepath.Join(dir, "alpha", "snapshots", "roadmap.json")); err != nil {
		t.Fatalf("expected canonical roadmap.json: %v", err)
	}

	gotR, err := st.LoadRoadmapSnapshot("alpha")
	if err != nil {
		t.Fatalf("LoadRoadmapSnapshot: %v", err)
	}
	if gotR.ContentHash != "sha256:abc" || len(gotR.Entries) != 1 || gotR.Entries[0].RepoKey != "docs/design/foo.md" {
		t.Fatalf("LoadRoadmapSnapshot = %+v", gotR)
	}

	// Empty snapshot round-trip clears entries cleanly.
	emptyR := model.RoadmapSnapshot{Project: "alpha", ContentHash: "sha256:empty", SyncedAt: now}
	if err := st.SaveRoadmapSnapshot("alpha", emptyR); err != nil {
		t.Fatalf("SaveRoadmapSnapshot empty: %v", err)
	}
	gotEmpty, err := st.LoadRoadmapSnapshot("alpha")
	if err != nil || len(gotEmpty.Entries) != 0 || gotEmpty.ContentHash != "sha256:empty" {
		t.Fatalf("LoadRoadmapSnapshot empty = %+v err=%v", gotEmpty, err)
	}

	// Docs snapshot round-trip.
	dsnap := model.DocsSnapshot{
		Project:     "alpha",
		ContentHash: "sha256:docs1",
		SyncedAt:    now,
		Docs: []model.DocEntry{
			{RepoPath: "docs/guides/start.md", Title: "Start", Visibility: model.VisibilityPeers},
		},
	}
	if err := st.SaveDocsSnapshot("alpha", dsnap); err != nil {
		t.Fatalf("SaveDocsSnapshot: %v", err)
	}
	gotD, err := st.LoadDocsSnapshot("alpha")
	if err != nil || len(gotD.Docs) != 1 || gotD.Docs[0].RepoPath != "docs/guides/start.md" {
		t.Fatalf("LoadDocsSnapshot = %+v err=%v", gotD, err)
	}
}

func TestSnapshotStoreSizeCap(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}

	oversized := strings.Repeat("x", model.MaxSnapshotBytes+1)
	rsnap := model.RoadmapSnapshot{
		Project: "alpha",
		Entries: []model.RoadmapEntry{
			{RepoKey: "docs/roadmap.md#now/big", Title: oversized},
		},
	}
	if err := st.SaveRoadmapSnapshot("alpha", rsnap); !errors.Is(err, ErrSnapshotTooLarge) {
		t.Fatalf("SaveRoadmapSnapshot oversized = %v, want ErrSnapshotTooLarge", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "alpha", "snapshots", "roadmap.json")); !os.IsNotExist(err) {
		t.Fatalf("roadmap.json should not exist after ErrSnapshotTooLarge, stat err = %v", err)
	}

	dsnap := model.DocsSnapshot{
		Project: "alpha",
		Docs: []model.DocEntry{
			{RepoPath: "docs/big.md", Title: "Big", Body: oversized},
		},
	}
	if err := st.SaveDocsSnapshot("alpha", dsnap); !errors.Is(err, ErrSnapshotTooLarge) {
		t.Fatalf("SaveDocsSnapshot oversized = %v, want ErrSnapshotTooLarge", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "alpha", "snapshots", "docs.json")); !os.IsNotExist(err) {
		t.Fatalf("docs.json should not exist after ErrSnapshotTooLarge, stat err = %v", err)
	}
}

func TestSnapshotStoreAdoptedProjectChecks(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, project := range []string{"unadopted", model.InboxProject} {
		if err := st.SaveRoadmapSnapshot(project, model.RoadmapSnapshot{}); !errors.Is(err, ErrProjectNotAdopted) {
			t.Errorf("SaveRoadmapSnapshot(%q) = %v, want ErrProjectNotAdopted", project, err)
		}
		if _, err := st.LoadRoadmapSnapshot(project); !errors.Is(err, ErrProjectNotAdopted) {
			t.Errorf("LoadRoadmapSnapshot(%q) = %v, want ErrProjectNotAdopted", project, err)
		}
		if err := st.SaveDocsSnapshot(project, model.DocsSnapshot{}); !errors.Is(err, ErrProjectNotAdopted) {
			t.Errorf("SaveDocsSnapshot(%q) = %v, want ErrProjectNotAdopted", project, err)
		}
		if _, err := st.LoadDocsSnapshot(project); !errors.Is(err, ErrProjectNotAdopted) {
			t.Errorf("LoadDocsSnapshot(%q) = %v, want ErrProjectNotAdopted", project, err)
		}
	}

	for _, badSlug := range []string{"", "Invalid_Slug", "../escape"} {
		if err := st.SaveRoadmapSnapshot(badSlug, model.RoadmapSnapshot{}); err == nil || !strings.Contains(err.Error(), "invalid project slug") {
			t.Errorf("SaveRoadmapSnapshot(%q) = %v, want invalid project slug error", badSlug, err)
		}
		if _, err := st.LoadRoadmapSnapshot(badSlug); err == nil || !strings.Contains(err.Error(), "invalid project slug") {
			t.Errorf("LoadRoadmapSnapshot(%q) = %v, want invalid project slug error", badSlug, err)
		}
		if err := st.SaveDocsSnapshot(badSlug, model.DocsSnapshot{}); err == nil || !strings.Contains(err.Error(), "invalid project slug") {
			t.Errorf("SaveDocsSnapshot(%q) = %v, want invalid project slug error", badSlug, err)
		}
		if _, err := st.LoadDocsSnapshot(badSlug); err == nil || !strings.Contains(err.Error(), "invalid project slug") {
			t.Errorf("LoadDocsSnapshot(%q) = %v, want invalid project slug error", badSlug, err)
		}
	}
}

func TestAudienceRecordsWriteRulesAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LoadAudienceRecords("alpha", "../x"); err == nil {
		t.Fatal("bad audience name must be refused before disk access")
	}
	if err := st.SaveCharter("alpha", model.Charter{Title: "t", Body: "b", ContentHash: "h"}); err != nil {
		t.Fatal(err)
	}
	if c, err := st.LoadCharter("alpha"); err != nil || c.Title != "t" {
		t.Fatalf("charter round-trip: %v %+v", err, c)
	}
	snap := model.RoadmapSnapshot{ContentHash: "rh", SourceRepo: "acme/app", SourceRevision: "abc"}
	if err := st.SaveRoadmapSnapshot("alpha", snap); err != nil {
		t.Fatal(err)
	}
	got, err := st.LoadRoadmapSnapshot("alpha")
	if err != nil || got.SourceRepo != "acme/app" || got.SourceRevision != "abc" {
		t.Fatalf("snapshot provenance round-trip: %v %+v", err, got)
	}

	now := time.Now().UTC()
	v := model.AudienceVersion{Publication: model.AudiencePublication{ContentHash: "A"}}
	if _, err := st.ApproveAudienceVersion("alpha", "fam", "A", model.AudienceApproval{ContentHash: "A", Basis: model.ApprovalBasisHuman}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("approve without pending = %v, want ErrStaleVersion", err)
	}
	if err := st.SavePendingAudienceVersion("alpha", "fam", v); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApproveAudienceVersion("alpha", "fam", "other", model.AudienceApproval{}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("approve wrong hash = %v, want ErrStaleVersion", err)
	}
	if _, err := st.ApproveAudienceVersion("alpha", "fam", "A", model.AudienceApproval{ContentHash: "A", ApprovedAt: now, Basis: model.ApprovalBasisHuman}); err != nil {
		t.Fatal(err)
	}
	recs, err := st.LoadAudienceRecords("alpha", "fam")
	if err != nil || recs.Approved == nil || recs.Pending != nil {
		t.Fatalf("approve must write approved and remove pending: %v %+v", err, recs)
	}

	if err := st.RecordAudienceVerification("alpha", "fam", model.RoadmapVerificationRecord{Status: model.VerificationVerified, ContentHash: "B"}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("verify wrong hash = %v, want ErrStaleVersion", err)
	}
	if err := st.RecordAudienceVerification("alpha", "other", model.RoadmapVerificationRecord{ContentHash: "A"}); !errors.Is(err, ErrNoApprovedVersion) {
		t.Fatalf("verify unapproved = %v, want ErrNoApprovedVersion", err)
	}
	if err := st.RecordAudienceVerification("alpha", "fam", model.RoadmapVerificationRecord{Status: model.VerificationVerified, ContentHash: "A"}); err != nil {
		t.Fatal(err)
	}

	added, err := st.AddAudienceReviewCause("alpha", "fam", model.ReviewCauseSourceChanged, now)
	if err != nil || !added {
		t.Fatalf("first cause: %v %v", added, err)
	}
	added, err = st.AddAudienceReviewCause("alpha", "fam", model.ReviewCauseSourceChanged, now.Add(time.Hour))
	if err != nil || added {
		t.Fatalf("repeated cause must write nothing: %v %v", added, err)
	}
	if err := st.ClearAudienceReview("alpha", "fam"); err != nil {
		t.Fatal(err)
	}
}

func TestAudienceFilesIsolatedAndVerificationBoundToApprovedHash(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	// A bad audience name is refused before the adoption check touches disk.
	if _, err := st.LoadAudienceRecords("unadopted", "../x"); err == nil || errors.Is(err, ErrProjectNotAdopted) {
		t.Fatalf("bad audience on unadopted project = %v, want audience error before disk access", err)
	}

	if err := st.SaveRoadmapSnapshot("alpha", model.RoadmapSnapshot{ContentHash: "rh"}); err != nil {
		t.Fatal(err)
	}
	snaps := filepath.Join(dir, "alpha", "snapshots")
	fam := filepath.Join(snaps, "audiences", "fam")
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(snaps, name))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return b
	}
	famRead := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(fam, name))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		return b
	}

	if err := st.SavePendingAudienceVersion("alpha", "fam", model.AudienceVersion{Publication: model.AudiencePublication{ContentHash: "A"}}); err != nil {
		t.Fatal(err)
	}
	pendingBefore := famRead("pending.json")

	// Stale and missing approval attempts leave every file byte-identical.
	if _, err := st.ApproveAudienceVersion("alpha", "fam", "B", model.AudienceApproval{Basis: model.ApprovalBasisHuman}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("stale approve = %v, want ErrStaleVersion", err)
	}
	if !bytes.Equal(famRead("pending.json"), pendingBefore) || famRead("approved.json") != nil {
		t.Fatal("stale approval changed audience files")
	}
	if _, err := st.ApproveAudienceVersion("alpha", "other", "A", model.AudienceApproval{Basis: model.ApprovalBasisHuman}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("missing pending approve = %v, want ErrStaleVersion", err)
	}

	// A caller-supplied approval hash is replaced by the checked publication hash.
	if _, err := st.ApproveAudienceVersion("alpha", "fam", "A", model.AudienceApproval{ContentHash: "B", Basis: model.ApprovalBasisHuman}); err != nil {
		t.Fatal(err)
	}
	recs, err := st.LoadAudienceRecords("alpha", "fam")
	if err != nil || recs.Approved == nil || recs.Approved.Approval == nil || recs.Approved.Approval.ContentHash != "A" || recs.Pending != nil {
		t.Fatalf("approval must bind to the checked hash: %v %+v", err, recs)
	}

	// A verification for A succeeds and leaves approved.json and roadmap.json untouched.
	approvedBefore := famRead("approved.json")
	roadmapBefore := read("roadmap.json")
	if err := st.RecordAudienceVerification("alpha", "fam", model.RoadmapVerificationRecord{Status: model.VerificationVerified, ContentHash: "A"}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(famRead("approved.json"), approvedBefore) || !bytes.Equal(read("roadmap.json"), roadmapBefore) {
		t.Fatal("verification rewrote approved.json or roadmap.json")
	}

	// A direct publish whose approval names another hash is refused and writes nothing.
	bad := model.AudienceVersion{Publication: model.AudiencePublication{ContentHash: "C"}, Approval: &model.AudienceApproval{ContentHash: "D"}}
	if err := st.SaveApprovedAudienceVersion("alpha", "fam", bad); err == nil {
		t.Fatal("mismatched direct approval must be refused")
	}
	if !bytes.Equal(famRead("approved.json"), approvedBefore) {
		t.Fatal("refused direct approval changed approved.json")
	}

	// A maintainer_updates publish of B replaces A; verification for A is then refused.
	good := model.AudienceVersion{Publication: model.AudiencePublication{ContentHash: "B"}, Approval: &model.AudienceApproval{ContentHash: "B", Basis: model.ApprovalBasisMaintainerUpdates}}
	if err := st.SaveApprovedAudienceVersion("alpha", "fam", good); err != nil {
		t.Fatal(err)
	}
	verBefore := famRead("verification.json")
	if err := st.RecordAudienceVerification("alpha", "fam", model.RoadmapVerificationRecord{Status: model.VerificationVerified, ContentHash: "A"}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("verify for replaced A = %v, want ErrStaleVersion", err)
	}
	if !bytes.Equal(famRead("verification.json"), verBefore) {
		t.Fatal("refused verification changed verification.json")
	}

	// A repeated review cause leaves review.json byte-identical.
	if _, err := st.AddAudienceReviewCause("alpha", "fam", model.ReviewCauseSourceChanged, time.Now()); err != nil {
		t.Fatal(err)
	}
	reviewBefore := famRead("review.json")
	if added, err := st.AddAudienceReviewCause("alpha", "fam", model.ReviewCauseSourceChanged, time.Now().Add(time.Hour)); err != nil || added {
		t.Fatalf("repeated cause = %v %v", added, err)
	}
	if !bytes.Equal(famRead("review.json"), reviewBefore) {
		t.Fatal("repeated review cause rewrote review.json")
	}
}

func TestEmptyHashesNeverVerifyOrApprove(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	fam := filepath.Join(dir, "alpha", "snapshots", "audiences", "fam")
	// Publication with an empty hash and approval with an empty hash must not be saved.
	empty := model.AudienceVersion{Approval: &model.AudienceApproval{ContentHash: ""}}
	if err := st.SaveApprovedAudienceVersion("alpha", "fam", empty); err == nil {
		t.Fatal("empty-hash approved version accepted")
	}
	if _, err := os.Stat(filepath.Join(fam, "approved.json")); !os.IsNotExist(err) {
		t.Fatalf("approved.json written for empty hash: %v", err)
	}
	if err := st.SavePendingAudienceVersion("alpha", "fam", model.AudienceVersion{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApproveAudienceVersion("alpha", "fam", "", model.AudienceApproval{}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("approve with empty hash = %v, want ErrStaleVersion", err)
	}
	if _, err := os.Stat(filepath.Join(fam, "approved.json")); !os.IsNotExist(err) {
		t.Fatalf("approved.json written by empty-hash approve: %v", err)
	}
	// Seed a valid approval, then verify with an empty hash: refused, file unchanged.
	if err := st.SavePendingAudienceVersion("alpha", "fam", model.AudienceVersion{Publication: model.AudiencePublication{ContentHash: "A"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApproveAudienceVersion("alpha", "fam", "A", model.AudienceApproval{}); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(fam, "approved.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RecordAudienceVerification("alpha", "fam", model.RoadmapVerificationRecord{Status: model.VerificationVerified}); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("verify with empty hash = %v, want ErrStaleVersion", err)
	}
	if _, err := os.Stat(filepath.Join(fam, "verification.json")); !os.IsNotExist(err) {
		t.Fatalf("verification.json written for empty hash: %v", err)
	}
	after, err := os.ReadFile(filepath.Join(fam, "approved.json"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("approved.json changed: %v", err)
	}
}

func TestLoadServableAudienceRecordsReadsOnlyApprovedAndVerification(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}

	// Missing files return nil fields without error.
	recs, err := st.LoadServableAudienceRecords("alpha", "fam")
	if err != nil || recs.Approved != nil || recs.Verification != nil || recs.Pending != nil || recs.Review != nil {
		t.Fatalf("missing files: %v %+v", err, recs)
	}

	// Malformed pending.json and review.json must not affect the servable read.
	fam := filepath.Join(dir, "alpha", "snapshots", "audiences", "fam")
	if err := os.MkdirAll(fam, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fam, "pending.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fam, "review.json"), []byte("[]"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveApprovedAudienceVersion("alpha", "fam", model.AudienceVersion{Publication: model.AudiencePublication{ContentHash: "A"}, Approval: &model.AudienceApproval{ContentHash: "A", Basis: model.ApprovalBasisHuman}}); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordAudienceVerification("alpha", "fam", model.RoadmapVerificationRecord{Status: model.VerificationVerified, ContentHash: "A"}); err != nil {
		t.Fatal(err)
	}
	recs, err = st.LoadServableAudienceRecords("alpha", "fam")
	if err != nil || recs.Approved == nil || recs.Verification == nil || recs.Pending != nil || recs.Review != nil {
		t.Fatalf("servable read must ignore pending/review: %v %+v", err, recs)
	}
	// The full loader still rejects the malformed pending.json, confirming the split.
	if _, err := st.LoadAudienceRecords("alpha", "fam"); err == nil {
		t.Fatal("LoadAudienceRecords must still reject malformed pending.json")
	}
}

func TestLoadServableAudienceRecordsRejectsMalformedAndInvalid(t *testing.T) {
	dir := t.TempDir()
	st, err := NewMarkdownStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AdoptProject(model.Project{Slug: "alpha"}); err != nil {
		t.Fatal(err)
	}
	fam := filepath.Join(dir, "alpha", "snapshots", "audiences", "fam")
	if err := os.MkdirAll(fam, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := st.LoadServableAudienceRecords("alpha", "../x"); err == nil {
		t.Fatal("bad audience name must be refused")
	}
	if _, err := st.LoadServableAudienceRecords("../p", "fam"); err == nil || !strings.Contains(err.Error(), "invalid project slug") {
		t.Fatalf("invalid project slug = %v, want invalid project slug error", err)
	}
	if _, err := st.LoadServableAudienceRecords("unadopted", "../x"); err == nil || errors.Is(err, ErrProjectNotAdopted) {
		t.Fatalf("bad audience on unadopted project = %v, want audience error", err)
	}
	if _, err := st.LoadServableAudienceRecords("unadopted", "fam"); !errors.Is(err, ErrProjectNotAdopted) {
		t.Fatalf("unadopted project = %v, want ErrProjectNotAdopted", err)
	}

	for _, name := range []string{"approved.json", "verification.json"} {
		if err := os.WriteFile(filepath.Join(fam, name), []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := st.LoadServableAudienceRecords("alpha", "fam"); err == nil {
			t.Fatalf("malformed %s must return an error", name)
		}
		if err := os.Remove(filepath.Join(fam, name)); err != nil {
			t.Fatal(err)
		}
	}
}

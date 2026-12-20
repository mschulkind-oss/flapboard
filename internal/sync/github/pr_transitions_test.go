package github

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

func TestCIStatusAndReviewDecisionBaselines(t *testing.T) {
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/commits/sha9/check-runs": func([]string) ([]byte, error) {
			return ok(`"cr"`, "", `{"check_runs":[{"name":"build","status":"completed","conclusion":"failure"},{"name":"lint","status":"completed","conclusion":"success"},{"name":"docs","status":"in_progress","conclusion":null}]}`), nil
		},
		"repos/o/r/commits/sha9/status": func([]string) ([]byte, error) {
			return ok(`"st"`, "", `{"state":"failure","total_count":2,"statuses":[{"context":"ci/legacy","state":"error"},{"context":"ci/ok","state":"success"}]}`), nil
		},
		"repos/o/r/pulls/9/reviews": func([]string) ([]byte, error) {
			return ok(`"rv"`, "", `[{"id":11,"state":"CHANGES_REQUESTED","user":{"login":"alice"}},{"id":12,"state":"APPROVED","user":{"login":"bob"}},{"id":13,"state":"COMMENTED","user":{"login":"carol"}},{"id":14,"state":"DISMISSED","user":{"login":"bob"}}]`), nil
		},
	}}
	s := &Syncer{Runner: r}
	ci, checks, err := s.ciStatus(context.Background(), "o/r", "sha9", nil)
	if err != nil {
		t.Fatalf("ciStatus: %v", err)
	}
	if ci != "failure" {
		t.Fatalf("ci roll-up = %q, want failure", ci)
	}
	want := map[string]string{
		"check_run:build":  "failure",
		"check_run:lint":   "success",
		"check_run:docs":   "pending",
		"status:ci/legacy": "failure",
		"status:ci/ok":     "success",
	}
	if len(checks) != len(want) {
		t.Fatalf("checks = %v, want %v", checks, want)
	}
	for k, v := range want {
		if checks[k] != v {
			t.Fatalf("checks[%s] = %q, want %q (all: %v)", k, checks[k], v, checks)
		}
	}

	dec, reviews, err := s.reviewDecision(context.Background(), "o/r", 9, nil)
	if err != nil {
		t.Fatalf("reviewDecision: %v", err)
	}
	if dec != "changes_requested" {
		t.Fatalf("decision = %q, want changes_requested", dec)
	}
	wantRev := map[string]string{"github:alice": "CHANGES_REQUESTED@11"}
	if len(reviews) != len(wantRev) || reviews["github:alice"] != wantRev["github:alice"] {
		t.Fatalf("reviews = %v, want %v", reviews, wantRev)
	}
}

// TestRunDueTrackedPREmitsPRTransitions drives the tracked poller on a PR with no sync setting and
// checks that the resulting ticket.updated names the failed check, the requested changes, and the merge.
func TestRunDueTrackedPREmitsPRTransitions(t *testing.T) {
	dir := t.TempDir()
	cfg := &config.Config{StoreDir: filepath.Join(dir, "store"), DBPath: filepath.Join(dir, "db")}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Close() })
	if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "backplane", DisplayName: "backplane"}); err != nil {
		t.Fatal(err)
	}

	baseCI, _ := json.Marshal(map[string]any{"sha": "sha2", "checks": map[string]string{"check_run:build": "pending"}})
	ref := model.ExternalRef{Adapter: Adapter, Key: "o/r#42", URL: "https://github.com/o/r/pull/42", Kind: "pr",
		State: "open", HeadSHA: "sha2", Direction: model.PRDirectionOutgoing}
	tk, _, _, err := h.UpsertExternalTicket(hub.ExternalTicketInput{
		Project: "backplane", Actor: "matt", Ref: ref, Kind: "task", Title: "Track PR 42",
		Provenance: "github:o/r", Trust: model.TrustTrusted,
		Context: map[string]string{"ci_checks": string(baseCI), "pr_reviews": "{}"},
	})
	if err != nil {
		t.Fatalf("UpsertExternalTicket: %v", err)
	}
	evs, err := idx.EventsSince(0, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var seqBefore int64
	if len(evs) > 0 {
		seqBefore = evs[len(evs)-1].Seq
	}

	merged := false
	r := &fakeRunner{resp: map[string]func([]string) ([]byte, error){
		"repos/o/r/pulls/42/reviews": func([]string) ([]byte, error) {
			return ok(`"rv42"`, "", `[{"id":902,"state":"CHANGES_REQUESTED","body":"fix it","html_url":"https://github.com/o/r/pull/42#r902","user":{"login":"reviewer"},"submitted_at":"2026-12-20T10:00:00Z"}]`), nil
		},
		"repos/o/r/pulls/42/comments": func([]string) ([]byte, error) { return ok(`"c"`, "", `[]`), nil },
		"repos/o/r/issues/42/comments": func([]string) ([]byte, error) {
			return ok(`"ic"`, "", `[]`), nil
		},
		"repos/o/r/pulls/42": func([]string) ([]byte, error) {
			state, mergedAt := "open", "null"
			if merged {
				state, mergedAt = "closed", `"2026-12-20T11:00:00Z"`
			}
			return ok(`"pr"`, "", `{"number":42,"updated_at":"2026-12-20T11:00:00Z","title":"Track PR 42","body":"d","state":"`+state+`","draft":false,"merged_at":`+mergedAt+`,"html_url":"https://github.com/o/r/pull/42","user":{"login":"matt"},"labels":[],"created_at":"2026-12-20T09:00:00Z","head":{"ref":"fix","sha":"sha2"},"base":{"ref":"main"}}`), nil
		},
		"repos/o/r/commits/sha2/check-runs": func([]string) ([]byte, error) {
			return ok(`"cr"`, "", `{"check_runs":[{"name":"build","status":"completed","conclusion":"failure"}]}`), nil
		},
		"repos/o/r/commits/sha2/status": func([]string) ([]byte, error) {
			return ok(`"st"`, "", `{"state":"failure","total_count":0,"statuses":[]}`), nil
		},
	}}
	clock := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	s := &Syncer{Hub: h, Runner: r, Now: func() time.Time { return clock }}
	warned := map[string]string{}
	s.runDue(context.Background(), warned)

	evs, err = idx.EventsSince(seqBefore, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]any
	for _, ev := range evs {
		if ev.Type != "ticket.updated" || ev.TicketID != tk.ID {
			continue
		}
		raw, _ := json.Marshal(ev.Payload["pr_transitions"])
		_ = json.Unmarshal(raw, &got)
	}
	if len(got) != 2 || got[0]["type"] != "ci_check_failed" || got[1]["type"] != "review_changes_requested" {
		t.Fatalf("pr_transitions = %v, want ci_check_failed then review_changes_requested", got)
	}
	if got[1]["reviewer"] != "github:reviewer" {
		t.Fatalf("reviewer = %v", got[1]["reviewer"])
	}

	// Merge on the next poll: the tracked pass reports pr_merged with the ticket still non-terminal.
	merged = true
	clock = clock.Add(24 * time.Hour) // past the tracked PR's poll interval
	s.runDue(context.Background(), warned)
	evs, err = idx.EventsSince(seqBefore, index.EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var sawMerged bool
	for _, ev := range evs {
		raw, _ := json.Marshal(ev.Payload["pr_transitions"])
		if ev.Type == "ticket.updated" && ev.TicketID == tk.ID && containsType(raw, "pr_merged") {
			sawMerged = true
		}
	}
	if !sawMerged {
		t.Fatal("expected a pr_merged transition on the next poll")
	}
}

func containsType(raw []byte, typ string) bool {
	var xs []map[string]any
	_ = json.Unmarshal(raw, &xs)
	for _, x := range xs {
		if x["type"] == typ {
			return true
		}
	}
	return false
}

package hub

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestPRTransitionsTable(t *testing.T) {
	ci := func(sha string, checks map[string]string) string {
		return mustJSON(t, map[string]any{"sha": sha, "checks": checks})
	}
	rv := func(m map[string]string) string { return mustJSON(t, m) }
	cases := []struct {
		name     string
		oldCtx   map[string]string
		oldState string
		newCtx   map[string]string
		newState string
		want     []map[string]any
	}{
		{
			name:   "same sha pending to failure",
			oldCtx: map[string]string{"ci_checks": ci("s1", map[string]string{"check_run:test": "pending"})},
			newCtx: map[string]string{"ci_checks": ci("s1", map[string]string{"check_run:test": "failure"})},
			want: []map[string]any{{"type": "ci_check_failed", "check": "test", "source": "check_run",
				"head_sha": "s1", "previous": "pending"}},
		},
		{
			name:   "unchanged check emits nothing",
			oldCtx: map[string]string{"ci_checks": ci("s1", map[string]string{"status:lint": "failure"})},
			newCtx: map[string]string{"ci_checks": ci("s1", map[string]string{"status:lint": "failure"})},
		},
		{
			name:   "new head sha reports every settled check",
			oldCtx: map[string]string{"ci_checks": ci("s1", map[string]string{"check_run:a": "failure"})},
			newCtx: map[string]string{"ci_checks": ci("s2", map[string]string{"check_run:a": "success", "check_run:b": "pending"})},
			want: []map[string]any{{"type": "ci_check_passed", "check": "a", "source": "check_run",
				"head_sha": "s2", "previous": ""}},
		},
		{
			name:   "missing stored baseline is silent",
			newCtx: map[string]string{"ci_checks": ci("s1", map[string]string{"check_run:a": "failure"})},
		},
		{
			name:   "review with newer id",
			oldCtx: map[string]string{"pr_reviews": rv(map[string]string{"github:alice": "APPROVED@5"})},
			newCtx: map[string]string{"pr_reviews": rv(map[string]string{"github:alice": "CHANGES_REQUESTED@9"})},
			want:   []map[string]any{{"type": "review_changes_requested", "reviewer": "github:alice", "review_id": int64(9)}},
		},
		{
			name:   "review with older id is not reported",
			oldCtx: map[string]string{"pr_reviews": rv(map[string]string{"github:alice": "CHANGES_REQUESTED@9"})},
			newCtx: map[string]string{"pr_reviews": rv(map[string]string{"github:alice": "APPROVED@4"})},
		},
		{
			name:   "new reviewer approves",
			oldCtx: map[string]string{"pr_reviews": rv(map[string]string{})},
			newCtx: map[string]string{"pr_reviews": rv(map[string]string{"github:bob": "APPROVED@3"})},
			want:   []map[string]any{{"type": "review_approved", "reviewer": "github:bob", "review_id": int64(3)}},
		},
		{
			name:   "dismissed reviewer is not a transition",
			oldCtx: map[string]string{"pr_reviews": rv(map[string]string{"github:alice": "CHANGES_REQUESTED@9"})},
			newCtx: map[string]string{"pr_reviews": rv(map[string]string{})},
		},
		{
			name:     "open to merged",
			oldState: "open",
			newState: "merged",
			want:     []map[string]any{{"type": "pr_merged", "previous_state": "open"}},
		},
		{
			name:     "open to closed",
			oldState: "open",
			newState: "closed",
			want:     []map[string]any{{"type": "pr_closed", "previous_state": "open"}},
		},
		{
			name:     "closed to open is not reported",
			oldState: "closed",
			newState: "open",
		},
		{
			name:     "empty stored state is not reported",
			oldState: "",
			newState: "merged",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := prTransitions(tc.oldCtx, tc.oldState, tc.newCtx, tc.newState)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("prTransitions() = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(b)
}

func TestRefreshExternalTicketEmitsPRTransitionsOnce(t *testing.T) {
	h := newSyncHub(t, true)
	ref := func(state string) model.ExternalRef {
		return model.ExternalRef{Adapter: "github", Key: "o/r#7", Kind: "pr", State: state,
			HeadSHA: "s1", CISHA: "s1", Direction: model.PRDirectionOutgoing}
	}
	base := ExternalTicketInput{
		Project: "proj", Actor: "github-sync", Kind: "pr", Title: "PR #7",
		Ref: ref("open"),
		Context: map[string]string{
			"ci_checks":  mustJSON(t, map[string]any{"sha": "s1", "checks": map[string]string{"check_run:test": "pending"}}),
			"pr_reviews": mustJSON(t, map[string]string{}),
		},
	}
	if _, created, _, err := h.UpsertExternalTicket(base); err != nil || !created {
		t.Fatalf("create: created=%v err=%v", created, err)
	}
	sub, err := h.Subscribe(context.Background(), index.EventFilter{}, "", 0, false)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Cancel()

	sample := base
	sample.Ref = ref("merged")
	sample.Context = map[string]string{
		"ci_checks":  mustJSON(t, map[string]any{"sha": "s1", "checks": map[string]string{"check_run:test": "failure"}}),
		"pr_reviews": mustJSON(t, map[string]string{"github:alice": "CHANGES_REQUESTED@42"}),
	}
	if _, _, changed, err := h.UpsertExternalTicket(sample); err != nil || !changed {
		t.Fatalf("refresh: changed=%v err=%v", changed, err)
	}
	ev := waitTicketUpdated(t, sub.Live, "")
	got, _ := ev.Payload["pr_transitions"].([]map[string]any)
	if len(got) != 3 {
		t.Fatalf("pr_transitions = %#v, want 3 entries (ci failure, review, merge)", ev.Payload["pr_transitions"])
	}
	if got[0]["type"] != "ci_check_failed" || got[1]["type"] != "review_changes_requested" || got[2]["type"] != "pr_merged" {
		t.Fatalf("pr_transitions order = %#v", got)
	}

	// An identical refresh reports nothing: the baselines are now canonical.
	if _, _, changed, err := h.UpsertExternalTicket(sample); err != nil || changed {
		t.Fatalf("identical refresh: changed=%v err=%v, want no write", changed, err)
	}
	select {
	case extra := <-sub.Live:
		if extra.Type == "ticket.updated" {
			t.Fatalf("identical refresh emitted %#v", extra.Payload)
		}
	case <-time.After(200 * time.Millisecond):
	}
}

func TestRefreshExternalTicketKeepsCanonicalBaselineWhenLookupOmitted(t *testing.T) {
	h := newSyncHub(t, true)
	ci := mustJSON(t, map[string]any{"sha": "s1", "checks": map[string]string{"check_run:test": "failure"}})
	in := ExternalTicketInput{
		Project: "proj", Actor: "github-sync", Kind: "pr", Title: "PR #8",
		Ref:     model.ExternalRef{Adapter: "github", Key: "o/r#8", Kind: "pr", State: "open", HeadSHA: "s1", Direction: model.PRDirectionOutgoing},
		Context: map[string]string{"ci_checks": ci},
	}
	if _, _, _, err := h.UpsertExternalTicket(in); err != nil {
		t.Fatalf("create: %v", err)
	}
	// A later sample whose CI lookup failed omits ci_checks; the stored baseline must survive.
	in.Ref.SyncedAt = "2026-12-20T00:00:00Z"
	in.Context = map[string]string{"review_decision": "review_required"}
	tk, _, _, err := h.UpsertExternalTicket(in)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if tk.Context["ci_checks"] != ci {
		t.Fatalf("ci_checks = %q, want stored baseline %q", tk.Context["ci_checks"], ci)
	}
}

func waitTicketUpdated(t *testing.T, live <-chan model.Event, _ string) model.Event {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-live:
			if ev.Type == "ticket.updated" {
				return ev
			}
		case <-deadline:
			t.Fatalf("no ticket.updated event")
		}
	}
}

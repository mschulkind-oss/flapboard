//go:build !bridge_only

package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/mschulkind-oss/flapboard/internal/index"
)

func TestActionRequestCLILifecycle(t *testing.T) {
	base, h := revisionHub(t)
	run := func(t *testing.T, actor string, args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		args = append(args, "--url", base, "--token", revTestToken)
		if actor != "" {
			args = append(args, "--as", actor)
		}
		if rc := Run(args, strings.NewReader(""), &out, &errOut); rc != 0 {
			t.Fatalf("%v: exit %d: %s", args, rc, &errOut)
		}
		return strings.TrimSpace(out.String())
	}
	events := func(t *testing.T) (string, int64) {
		t.Helper()
		s, err := h.Subscribe(t.Context(), index.EventFilter{}, "", 0, false)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Cancel()
		return s.Epoch, s.HeadSeq
	}
	assertEvents := func(t *testing.T, epoch string, seq int64, want, absent []string) {
		t.Helper()
		s, err := h.Subscribe(t.Context(), index.EventFilter{}, epoch, seq, true)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Cancel()
		found := map[string]bool{}
		for _, e := range s.Replay {
			found[e.Type] = true
		}
		for _, kind := range want {
			if !found[kind] {
				t.Errorf("missing %s in %v", kind, found)
			}
		}
		for _, kind := range absent {
			if found[kind] {
				t.Errorf("unexpected %s in %v", kind, found)
			}
		}
	}
	rankedAfter := run(t, revActorX, "file", "--project", "gamma", "--request", "action", "--title", "Ranked later", "--body", "Please respond", "--priority", "high", "--human-rank", "5")
	for _, tc := range []struct{ kind, outcome, status string }{
		{"action", "completed", "resolved"}, {"action", "declined", "wontfix"},
		{"approval", "refused", "wontfix"}, {"approval", "changes_requested", "open"},
	} {
		t.Run(tc.outcome, func(t *testing.T) {
			id := run(t, revActorX, "file", "--project", "gamma", "--request", tc.kind, "--title", tc.outcome, "--body", "Please respond", "--priority", "high", "--human-rank", "2")
			dep := run(t, revActorX, "file", "--project", "gamma", "--title", "Wait for "+tc.outcome, "--body", "Dependent")
			run(t, revActorX, "update", dep, "--depends-on", id)
			if tc.status == "resolved" {
				multi := run(t, revActorX, "file", "--project", "gamma", "--title", "Wait for two actions", "--body", "Dependent")
				run(t, revActorX, "update", multi, "--depends-on", id, "--depends-on", rankedAfter)
			}
			for _, flags := range [][]string{nil, {"--project", "gamma"}} {
				out := run(t, "", append([]string{"attention", "--human", "--json"}, flags...)...)
				var queue struct {
					NeedsYou []struct {
						DisplayID string `json:"display_id"`
						Priority  string `json:"priority"`
						HumanRank *int   `json:"human_rank"`
						SelfFiled bool   `json:"self_filed"`
					} `json:"needs_you"`
				}
				if err := json.Unmarshal([]byte(out), &queue); err != nil {
					t.Fatal(err)
				}
				position, later := -1, -1
				for i, row := range queue.NeedsYou {
					switch row.DisplayID {
					case id:
						position = i
						if row.Priority != "high" || row.HumanRank == nil || *row.HumanRank != 2 || !row.SelfFiled {
							t.Fatalf("wrong queue row: %s", out)
						}
					case rankedAfter:
						later = i
					}
				}
				if position < 0 || later <= position {
					t.Fatalf("wrong queue order: %s", out)
				}
			}
			epoch, seq := events(t)
			run(t, "human:owner", "comment", id, "--body", "Response", "--response", tc.outcome, "--respondent", "human:owner")
			ticket, _, err := h.GetTicket(id, "")
			if err != nil || ticket.Status != tc.status {
				t.Fatalf("%s: status %q, error %v", id, ticket.Status, err)
			}
			want := []string{"ticket.response_recorded"}
			var absent []string
			if tc.status != "open" {
				want = append(want, "ticket.status_changed")
			}
			if tc.status == "resolved" {
				want = append(want, "ticket.dependency_resolved", "ticket.all_dependencies_resolved")
			} else {
				absent = append(absent, "ticket.dependency_resolved", "ticket.all_dependencies_resolved")
			}
			if tc.status == "wontfix" {
				want = append(want, "ticket.dependency_declined")
			} else if tc.status == "open" {
				absent = append(absent, "ticket.status_changed", "ticket.dependency_declined", "ticket.dependency_unfulfilled")
			}
			assertEvents(t, epoch, seq, want, absent)
			if tc.status != "resolved" {
				return
			}
			epoch, seq = events(t)
			run(t, "human:owner", "update", id, "--priority", "urgent", "--human-rank", "1")
			assertEvents(t, epoch, seq, nil, []string{"ticket.response_recorded", "ticket.dependency_resolved", "ticket.all_dependencies_resolved", "ticket.dependency_unfulfilled", "ticket.dependency_declined"})
			epoch, seq = events(t)
			run(t, "human:owner", "update", id, "--status", "open")
			assertEvents(t, epoch, seq, []string{"ticket.dependency_unfulfilled"}, []string{"ticket.response_recorded"})
			if out := run(t, "", "attention", "--human", "--project", "gamma"); !strings.Contains(out, id) {
				t.Fatalf("reopened %s missing from queue: %s", id, out)
			}
		})
	}
}

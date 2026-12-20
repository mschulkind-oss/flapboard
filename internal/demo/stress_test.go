package demo

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

func TestSeedStressDimensions(t *testing.T) {
	h := openTestHub(t)
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	if err := SeedStressAt(h, now); err != nil {
		t.Fatalf("SeedStressAt: %v", err)
	}

	projects, err := h.Store().ListProjects()
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	if len(projects) < StressLineCount {
		t.Fatalf("projects = %d, want >= %d", len(projects), StressLineCount)
	}

	tickets, err := h.ListTickets(index.ListFilter{})
	if err != nil {
		t.Fatalf("ListTickets: %v", err)
	}
	if len(tickets) < 171 {
		t.Fatalf("tickets = %d, want >= 171", len(tickets))
	}

	// Waiting projects: distinct reporter lines with open work filed into another line.
	waiting := map[string]bool{}
	priorities := map[string]bool{}
	severities := map[string]bool{}
	labelled, plain := 0, 0
	for _, tk := range tickets {
		priorities[tk.Priority] = true
		if tk.Severity != "" {
			severities[tk.Severity] = true
		}
		if len(tk.Labels) > 0 {
			labelled++
		}
		if tk.Severity == "" && len(tk.Labels) == 0 {
			plain++
		}
		if src, ok := strings.CutPrefix(tk.Reporter, "project:"); ok {
			src, _, _ = strings.Cut(src, "/")
			if src != tk.Project && isActive(tk.Status) {
				waiting[src] = true
			}
		}
	}
	if len(waiting) < 20 {
		t.Fatalf("waiting projects = %d, want >= 20", len(waiting))
	}
	fs, err := h.FlowStats("", "")
	if err != nil {
		t.Fatalf("FlowStats: %v", err)
	}
	if len(fs.WaitingMost) < 20 {
		t.Fatalf("FlowStats.WaitingMost = %d entries, want >= 20", len(fs.WaitingMost))
	}
	for _, p := range []string{"urgent", "high", "normal", "low"} {
		if !priorities[p] {
			t.Errorf("missing priority %q", p)
		}
	}
	for _, s := range []string{"blocker", "major", "minor"} {
		if !severities[s] {
			t.Errorf("missing severity %q", s)
		}
	}
	if labelled == 0 || plain == 0 {
		t.Fatalf("labelled=%d plain=%d, want both nonzero", labelled, plain)
	}

	// Branching comment threads on a mix of tickets, including a reply.
	threaded := 0
	for _, tk := range tickets {
		_, comments, err := h.Store().GetTicket(tk.ID)
		if err != nil {
			t.Fatalf("GetTicket %s: %v", tk.ID, err)
		}
		for _, c := range comments {
			if c.ParentID != "" {
				threaded++
				break
			}
		}
	}
	if threaded == 0 {
		t.Fatal("no threaded replies seeded")
	}

	surveys, err := h.ListSurveys(nil, 0)
	if err != nil {
		t.Fatalf("ListSurveys: %v", err)
	}
	if len(surveys) < 3 {
		t.Fatalf("surveys = %d, want >= 3", len(surveys))
	}
	states := map[string]bool{}
	for _, sv := range surveys {
		_, comments, err := h.Store().GetTicket(sv.ID)
		if err != nil {
			t.Fatalf("GetTicket survey %s: %v", sv.ID, err)
		}
		ss := model.ComputeSurveyStatus(sv, comments)
		if ss == nil {
			t.Fatalf("survey %s has no survey status", sv.ID)
		}
		if len(ss.Responded) > 0 {
			states["responded"] = true
		}
		if len(ss.Skipped) > 0 {
			states["skipped"] = true
		}
		if len(ss.Pending) > 0 {
			states["pending"] = true
		}
	}
	for _, want := range []string{"responded", "skipped", "pending"} {
		if !states[want] {
			t.Errorf("survey response state %q not seeded", want)
		}
	}

	proposals, err := h.Store().ListPolicyProposals("")
	if err != nil {
		t.Fatalf("ListPolicyProposals: %v", err)
	}
	if len(proposals) < 5 {
		t.Fatalf("pending proposals = %d, want >= 5", len(proposals))
	}

	// Roadmap entries and registered docs on at least two lines.
	withRoadmap, withDocs := 0, 0
	for _, line := range stressLineNames[:2] {
		snap, err := h.Store().LoadRoadmapSnapshot(line)
		if err != nil {
			t.Fatalf("LoadRoadmapSnapshot %s: %v", line, err)
		}
		if len(snap.Entries) > 0 {
			withRoadmap++
		}
		docs, err := h.Store().LoadDocsSnapshot(line)
		if err != nil {
			t.Fatalf("LoadDocsSnapshot %s: %v", line, err)
		}
		if len(docs.Docs) > 0 {
			withDocs++
		}
	}
	if withRoadmap < 2 || withDocs < 2 {
		t.Fatalf("roadmap lines = %d, docs lines = %d, want >= 2 each", withRoadmap, withDocs)
	}

	// Siding boards normalize to external on the wire; expect both kinds, with and
	// without a repo.
	external, withRepo := 0, 0
	for _, p := range projects {
		if p.EffectiveType() == model.BoardTypeExternal {
			external++
			if p.Repo != "" {
				withRepo++
			}
		}
	}
	if external < 4 || withRepo == external {
		t.Fatalf("external=%d withRepo=%d, want >=4 external boards with at least one missing repo", external, withRepo)
	}
}

func isActive(status string) bool {
	switch status {
	case "open", "triaged", "in_progress", "needs_info":
		return true
	}
	return false
}

// stressFingerprint lists the ticket identity and timing fields that must be stable
// across two seeds at the same reference time.
func stressFingerprint(t *testing.T, h interface {
	ListTickets(index.ListFilter) ([]model.Ticket, error)
}) []string {
	t.Helper()
	tickets, err := h.ListTickets(index.ListFilter{})
	if err != nil {
		t.Fatalf("ListTickets: %v", err)
	}
	out := make([]string, 0, len(tickets))
	for _, tk := range tickets {
		out = append(out, fmt.Sprintf("%s|%s|%s|%s|%s|%s", tk.ID, tk.Project, tk.Title, tk.Status, tk.Priority, tk.CreatedAt.UTC().Format(time.RFC3339)))
	}
	slices.Sort(out)
	return out
}

func TestSeedStressDeterministicAndReindexRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	first := openTestHub(t)
	if err := SeedStressAt(first, now); err != nil {
		t.Fatalf("SeedStressAt first: %v", err)
	}
	second := openTestHub(t)
	if err := SeedStressAt(second, now); err != nil {
		t.Fatalf("SeedStressAt second: %v", err)
	}
	a := stressFingerprint(t, first)
	b := stressFingerprint(t, second)
	if !slices.Equal(a, b) {
		for i := 0; i < len(a) && i < len(b); i++ {
			if a[i] != b[i] {
				t.Fatalf("stress seed not deterministic: first diff at %d:\n a=%s\n b=%s", i, a[i], b[i])
			}
		}
		t.Fatalf("stress seed not deterministic: lengths %d vs %d", len(a), len(b))
	}

	// Reindex round-trip keeps the same ticket set.
	if _, _, err := first.Reindex(); err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	if c := stressFingerprint(t, first); !slices.Equal(a, c) {
		t.Fatalf("ticket set changed after reindex")
	}
}

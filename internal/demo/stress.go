package demo

import (
	"fmt"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// stressLineNames are the fictional managed lines of the fleet stress fixture.
var stressLineNames = []string{
	"atlas", "basalt", "cinder", "delta", "ember", "fjord", "granite", "harrier",
	"indigo", "juniper", "kestrel", "lumen", "meridian", "nimbus", "onyx", "pylon",
	"quarry", "relay", "sable", "tundra", "umber", "vector", "willow", "xenon",
	"yarrow", "zephyr", "alder", "birch", "cobalt", "dune", "eddy", "falcon",
	"gale", "hollow", "iris", "quill", "rook",
}

const (
	stressTicketsPerLine = 5
	stressWaitingSources = 24
)

// stressExternalLines are external feedback boards; both carry a repo.
var stressExternalLines = []struct{ slug, prefix, repo string }{
	{"osprey-feedback", "OSPR", "https://github.com/example-fleet/osprey"},
	{"marlin-feedback", "MARL", "https://github.com/example-fleet/marlin"},
}

// stressSidingLines are siding boards; one has a repo and one deliberately does not.
var stressSidingLines = []struct{ slug, prefix, repo string }{
	{"sidecar-siding", "SIDE", "https://github.com/example-fleet/sidecar"},
	{"backwater-siding", "BACK", ""},
}

var (
	stressKinds      = []string{"bug", "feature", "task", "question", "idea"}
	stressStatuses   = []string{"open", "triaged", "in_progress", "needs_info", "resolved"}
	stressPriorities = []string{"urgent", "high", "normal", "low"}
	stressSeverities = []string{"blocker", "major", "minor", ""}
	stressLabels     = []string{"latency", "auth", "billing", "search", "onboarding", "docs", "retries"}
)

// StressLineCount is the number of adopted lines the stress profile creates.
const StressLineCount = 40

// SeedStress populates h with the deterministic fleet stress fixture anchored to the
// current UTC time.
func SeedStress(h *hub.Hub) error {
	return SeedStressAt(h, time.Now().UTC().Truncate(time.Second))
}

// SeedStressAt populates h with a deterministic, fully fictional fleet of 40 lines,
// 171+ tickets, 20+ waiting projects, comment threads, surveys, siding and external
// work, pending approvals, and roadmap/doc content, anchored to now. It runs
// Hub.Reindex() at the end so SQLite matches disk.
func SeedStressAt(h *hub.Hub, now time.Time) error {
	now = now.UTC().Truncate(time.Second)

	managed := stressLineNames
	for _, name := range managed {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
			Slug:        name,
			DisplayName: strings.ToUpper(name[:1]) + name[1:],
			IDPrefix:    strings.ToUpper(name[:4]),
			Description: "Fictional fleet line " + name,
			Metadata:    map[string]string{"fleet": "stress", "tier": stressTier(name)},
			Actor:       "demo-seeder",
		}); err != nil {
			return fmt.Errorf("adopt %s: %w", name, err)
		}
	}
	for _, x := range stressExternalLines {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
			Slug: x.slug, Type: model.BoardTypeExternal, DisplayName: x.slug,
			IDPrefix: x.prefix, Repo: x.repo, Actor: "demo-seeder",
		}); err != nil {
			return fmt.Errorf("adopt %s: %w", x.slug, err)
		}
	}
	for _, x := range stressSidingLines {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
			Slug: x.slug, Type: model.BoardTypeSiding, DisplayName: x.slug,
			IDPrefix: x.prefix, Repo: x.repo, Actor: "demo-seeder",
		}); err != nil {
			return fmt.Errorf("adopt %s: %w", x.slug, err)
		}
	}

	st := h.Store()
	// Per-line tickets: a rotation over kinds, statuses, priorities, severities and
	// labels. Every fifth ticket is plain (no severity, labels, or comments).
	for li, line := range managed {
		for j := 0; j < stressTicketsPerLine; j++ {
			n := li*stressTicketsPerLine + j
			plain := j == stressTicketsPerLine-1
			in := hub.CreateTicketInput{
				Project:  line,
				Kind:     stressKinds[n%len(stressKinds)],
				Title:    fmt.Sprintf("%s workstream %d: %s", line, j+1, stressTitles[n%len(stressTitles)]),
				Body:     fmt.Sprintf("Fictional fleet work item %d on the %s line.", n+1, line),
				Priority: stressPriorities[n%len(stressPriorities)],
				Actor:    "fleet-owner-" + line,
			}
			if !plain {
				in.Severity = stressSeverities[n%len(stressSeverities)]
				in.Labels = []string{stressLabels[n%len(stressLabels)], stressLabels[(n+3)%len(stressLabels)]}
			}
			created, _, err := h.CreateTicket(in)
			if err != nil {
				return fmt.Errorf("create stress ticket %d (%s): %w", n, line, err)
			}
			if err := applyStressState(h, st, created.ID, stressStatuses[n%len(stressStatuses)], now, n, !plain); err != nil {
				return err
			}
		}
	}

	// Cross-line waiting work: distinct source lines file open tickets into other lines.
	for i := 0; i < stressWaitingSources; i++ {
		src := managed[i]
		dst := managed[(i+7)%len(managed)]
		created, _, err := h.CreateTicket(hub.CreateTicketInput{
			Project:  dst,
			Kind:     "task",
			Title:    fmt.Sprintf("Waiting on %s for shared %s contract", dst, stressTitles[i%len(stressTitles)]),
			Body:     "Filed from another line; the source line is waiting on this change.",
			Priority: "normal",
			Actor:    "project:" + src + "/agent",
		})
		if err != nil {
			return fmt.Errorf("create waiting ticket %d: %w", i, err)
		}
		if err := st.SetTicketTimestamps(created.ID, now.Add(-time.Duration(30+i)*time.Hour), now.Add(-time.Duration(i+1)*time.Hour)); err != nil {
			return fmt.Errorf("timestamp waiting ticket %s: %w", created.ID, err)
		}
	}

	// External and siding work.
	for _, x := range append(append([]struct{ slug, prefix, repo string }{}, stressExternalLines...), stressSidingLines...) {
		for k := 0; k < 3; k++ {
			created, _, err := h.CreateTicket(hub.CreateTicketInput{
				Project:  x.slug,
				Kind:     "feature",
				Title:    fmt.Sprintf("%s request %d: %s", x.slug, k+1, stressTitles[k]),
				Body:     "Fictional feedback received through the external board.",
				Priority: stressPriorities[k%len(stressPriorities)],
				Severity: stressSeverities[k%len(stressSeverities)],
				Actor:    "external-reporter-" + x.slug,
			})
			if err != nil {
				return fmt.Errorf("create %s ticket %d: %w", x.slug, k, err)
			}
			if err := st.SetTicketTimestamps(created.ID, now.Add(-time.Duration(50+k)*time.Hour), now.Add(-time.Duration(k+2)*time.Hour)); err != nil {
				return fmt.Errorf("timestamp %s ticket %s: %w", x.slug, created.ID, err)
			}
		}
	}

	// Active surveys with multiple target lines.
	for s := 0; s < 3; s++ {
		owner := managed[s]
		targets := []string{managed[(s+10)%len(managed)], managed[(s+11)%len(managed)], managed[(s+12)%len(managed)]}
		survey, _, err := h.CreateTicket(hub.CreateTicketInput{
			Project: owner,
			Kind:    "discussion",
			Title:   fmt.Sprintf("Survey %d: align on %s rollout windows", s+1, stressLabels[s]),
			Body:    "Fictional cross-line survey.",
			Targets: targets,
			Actor:   "project:" + owner + "/agent",
		})
		if err != nil {
			return fmt.Errorf("create survey %d: %w", s, err)
		}
		if err := st.SetTicketTimestamps(survey.ID, now.Add(-time.Duration(40+s)*time.Hour), now.Add(-time.Duration(3+s)*time.Hour)); err != nil {
			return fmt.Errorf("timestamp survey %s: %w", survey.ID, err)
		}
		// Mixed response states: the first target answers (responded), the second is
		// skipped via an excluded target, and the third stays pending.
		if _, _, _, err := h.AddComment(survey.ID, hub.AddCommentInput{Body: "Fictional survey response.", Actor: "project:" + targets[0] + "/agent"}); err != nil {
			return fmt.Errorf("survey response on %s: %w", survey.ID, err)
		}
		if _, err := h.UpdateTicket(survey.ID, hub.UpdateTicketInput{AddExcludedTargets: []string{targets[1]}, Actor: "project:" + owner + "/agent"}); err != nil {
			return fmt.Errorf("skip target on survey %s: %w", survey.ID, err)
		}
	}

	// Pending approvals for the outbox.
	for p := 0; p < 6; p++ {
		if _, err := h.CreatePolicyProposal(hub.CreatePolicyProposalInput{
			Project:    managed[p*3],
			Title:      fmt.Sprintf("Raise %s retry ceiling", managed[p*3]),
			Rationale:  "Fictional proposal awaiting operator approval.",
			ProposedBy: "project:" + managed[p*3] + "/agent",
			Changes:    map[string]any{"retries": p + 3},
		}); err != nil {
			return fmt.Errorf("create policy proposal %d: %w", p, err)
		}
	}

	// Roadmap entries and registered docs on two lines.
	for r, line := range []string{managed[0], managed[1]} {
		var entries []model.RoadmapEntry
		for e := 0; e < 4; e++ {
			entries = append(entries, model.RoadmapEntry{
				RoadmapPath: "docs/roadmap.md",
				Section:     []string{"Now", "Next", "Later", "Now"}[e],
				Title:       fmt.Sprintf("%s milestone %d", line, e+1),
				Visibility:  model.VisibilityPublic,
			})
		}
		if _, err := h.SyncRoadmap(line, model.RoadmapSnapshot{
			ContentHash: fmt.Sprintf("stress-roadmap-%d", r),
			SyncedAt:    now,
			Entries:     entries,
		}); err != nil {
			return fmt.Errorf("sync roadmap %s: %w", line, err)
		}
		if _, err := h.SyncDocs(line, model.DocsSnapshot{
			ContentHash: fmt.Sprintf("stress-docs-%d", r),
			SyncedAt:    now,
			Docs: []model.DocEntry{
				{RepoPath: "docs/guides/intro.md", Title: "Intro", Visibility: model.VisibilityPublic},
				{RepoPath: "docs/guides/operations.md", Title: "Operations"},
			},
		}); err != nil {
			return fmt.Errorf("sync docs %s: %w", line, err)
		}
	}

	if _, _, err := h.Reindex(); err != nil {
		return fmt.Errorf("reindex after stress seed: %w", err)
	}
	return nil
}

// applyStressState sets a non-default status, deterministic timestamps, and (for
// rich tickets) a branching comment thread with one resolved reply.
func applyStressState(h *hub.Hub, st interface {
	SetTicketTimestamps(id string, created, updated time.Time) error
	SetCommentTimestamps(ticketID, commentID string, created time.Time, resolved *time.Time) error
}, id, status string, now time.Time, n int, rich bool) error {
	if status != "open" {
		s := status
		if _, err := h.UpdateTicket(id, hub.UpdateTicketInput{Status: &s, Actor: "triage-lead"}); err != nil {
			return fmt.Errorf("update stress ticket %s: %w", id, err)
		}
	}
	if rich && n%2 == 0 {
		_, root, _, err := h.AddComment(id, hub.AddCommentInput{Body: "Fictional root comment.", Actor: "reviewer-a"})
		if err != nil {
			return fmt.Errorf("root comment on %s: %w", id, err)
		}
		_, reply, _, err := h.AddComment(id, hub.AddCommentInput{Body: "Fictional reply.", ParentID: root.ID, Actor: "reviewer-b"})
		if err != nil {
			return fmt.Errorf("reply on %s: %w", id, err)
		}
		if err := st.SetCommentTimestamps(id, root.ID, now.Add(-time.Duration(20+n%7)*time.Hour), nil); err != nil {
			return fmt.Errorf("timestamp comment on %s: %w", id, err)
		}
		if err := st.SetCommentTimestamps(id, reply.ID, now.Add(-time.Duration(2+n%5)*time.Hour), nil); err != nil {
			return fmt.Errorf("timestamp reply on %s: %w", id, err)
		}
	}
	created := now.Add(-time.Duration(24+n%160) * time.Hour)
	updated := now.Add(-time.Duration(1+n%40) * time.Hour)
	if err := st.SetTicketTimestamps(id, created, updated); err != nil {
		return fmt.Errorf("timestamp stress ticket %s: %w", id, err)
	}
	return nil
}

// stressTitles are long multi-word fictional titles used across the stress fixture.
var stressTitles = []string{
	"Tighten p99 latency budget on the batched ingest path during regional failover",
	"Reconcile duplicate webhook deliveries after the retry queue is drained",
	"Document the rollback sequence for the settlement reconciliation job",
	"Investigate intermittent 503 responses from the search index warmup",
	"Add guardrails for oversized onboarding payloads before the schema check",
	"Rename the legacy billing export columns without breaking downstream consumers",
	"Evaluate backoff jitter for cross-line sync when the upstream throttles",
	"Track stale ownership on roadmap entries that no longer have a source doc",
}

func stressTier(name string) string {
	if len(name)%2 == 0 {
		return "p1"
	}
	return "p2"
}

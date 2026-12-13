package demo

import (
	"fmt"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/model"
)

// ProjectSlugs lists the 5 fictional projects created by Seed in deterministic order.
var ProjectSlugs = []string{
	"acme-api",
	"orbit-ui",
	"beacon-cli",
	"harbor-sync",
	"prism-docs",
}

type demoProject struct {
	Slug        string
	DisplayName string
	IDPrefix    string
	Description string
	Repo        string
	Keywords    []string
	Metadata    map[string]string
}

type demoComment struct {
	ParentIndex int // -1 for root comment, otherwise 0-based index into this ticket's Comments slice
	Author      string
	Body        string
	Age         time.Duration
	Resolved    bool
	ResolvedBy  string
	ResolvedAge time.Duration
}

type demoTicket struct {
	Project          string // empty means file into inbox first
	MoveTo           string // if non-empty, move from initial Project to MoveTo after creation
	Kind             string
	Title            string
	Body             string
	Status           string
	ProposedPriority string
	Priority         string // if different from ProposedPriority, applied via UpdateTicket
	ProposedSeverity string
	Severity         string // if different from ProposedSeverity, applied via UpdateTicket
	Labels           []string
	Reporter         string
	Context          map[string]string
	CreatedAge       time.Duration
	UpdatedAge       time.Duration
	Comments         []demoComment
}

// Seed populates h with a deterministic, 100% fictional development and screenshot dataset
// anchored to the current UTC time.
func Seed(h *hub.Hub) error {
	return SeedAt(h, time.Now().UTC().Truncate(time.Second))
}

// SeedAt populates h with the fictional demo dataset using now as the reference timestamp
// for staggered CreatedAt/UpdatedAt values, then runs Hub.Reindex() so SQLite matches disk.
func SeedAt(h *hub.Hub, now time.Time) error {
	now = now.UTC().Truncate(time.Second)

	for _, p := range demoProjects() {
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{
			Slug:        p.Slug,
			DisplayName: p.DisplayName,
			Description: p.Description,
			IDPrefix:    p.IDPrefix,
			Repo:        p.Repo,
			Keywords:    p.Keywords,
			Metadata:    p.Metadata,
			Actor:       "demo-seeder",
		}); err != nil {
			return fmt.Errorf("adopt %s: %w", p.Slug, err)
		}
	}

	st := h.Store()
	for i, spec := range demoTickets() {
		initPriority := spec.ProposedPriority
		if initPriority == "" {
			initPriority = spec.Priority
		}
		initSeverity := spec.ProposedSeverity
		if initSeverity == "" {
			initSeverity = spec.Severity
		}

		created, _, err := h.CreateTicket(hub.CreateTicketInput{
			Project:  spec.Project,
			Kind:     spec.Kind,
			Title:    spec.Title,
			Body:     spec.Body,
			Priority: initPriority,
			Severity: initSeverity,
			Labels:   spec.Labels,
			Context:  spec.Context,
			Actor:    spec.Reporter,
		})
		if err != nil {
			return fmt.Errorf("create demo ticket %d (%s): %w", i, spec.Title, err)
		}

		ticketID := created.ID
		if spec.MoveTo != "" {
			_, moved, err := h.MoveTicket(ticketID, hub.MoveTicketInput{
				TargetProject: spec.MoveTo,
				Actor:         "triage-bot",
			})
			if err != nil {
				return fmt.Errorf("move demo ticket %s -> %s: %w", ticketID, spec.MoveTo, err)
			}
			ticketID = moved.ID
		}

		var upd hub.UpdateTicketInput
		needsUpdate := false
		if spec.Status != "" && spec.Status != "open" {
			s := spec.Status
			upd.Status = &s
			needsUpdate = true
		}
		if spec.Priority != "" && spec.Priority != initPriority {
			p := spec.Priority
			upd.Priority = &p
			needsUpdate = true
		}
		if spec.Severity != "" && spec.Severity != initSeverity {
			sv := spec.Severity
			upd.Severity = &sv
			needsUpdate = true
		}
		if needsUpdate {
			upd.Actor = "triage-lead"
			if _, err := h.UpdateTicket(ticketID, upd); err != nil {
				return fmt.Errorf("update demo ticket %s: %w", ticketID, err)
			}
		}

		commentIDs := make([]string, len(spec.Comments))
		for ci, cs := range spec.Comments {
			parentID := ""
			if cs.ParentIndex >= 0 {
				parentID = commentIDs[cs.ParentIndex]
			}
			_, comment, _, err := h.AddComment(ticketID, hub.AddCommentInput{
				Body:     cs.Body,
				ParentID: parentID,
				Actor:    cs.Author,
			})
			if err != nil {
				return fmt.Errorf("add comment %d on %s: %w", ci, ticketID, err)
			}
			commentIDs[ci] = comment.ID

			if cs.Resolved {
				resolver := cs.ResolvedBy
				if resolver == "" {
					resolver = cs.Author
				}
				if _, _, err := h.SetCommentResolved(ticketID, comment.ID, hub.ResolveCommentInput{
					Resolved: true,
					Actor:    resolver,
				}); err != nil {
					return fmt.Errorf("resolve comment %s on %s: %w", comment.ID, ticketID, err)
				}
			}

			cTime := now.Add(-cs.Age)
			var rTime *time.Time
			if cs.Resolved {
				rt := now.Add(-cs.ResolvedAge)
				rTime = &rt
			}
			if err := st.SetCommentTimestamps(ticketID, comment.ID, cTime, rTime); err != nil {
				return fmt.Errorf("timestamp comment %s on %s: %w", comment.ID, ticketID, err)
			}
		}

		if err := st.SetTicketTimestamps(ticketID, now.Add(-spec.CreatedAge), now.Add(-spec.UpdatedAge)); err != nil {
			return fmt.Errorf("timestamp ticket %s: %w", ticketID, err)
		}
	}

	if _, _, err := h.Reindex(); err != nil {
		return fmt.Errorf("reindex after demo seed: %w", err)
	}
	return nil
}

func demoProjects() []demoProject {
	return []demoProject{
		{
			Slug:        "acme-api",
			DisplayName: "Acme API",
			IDPrefix:    "ACME",
			Description: "Core REST & GraphQL gateway, rate limiting, and webhook delivery",
			Repo:        "https://github.com/acme-corp/acme-api",
			Keywords:    []string{"api", "gateway", "webhooks", "rate-limit", "auth"},
			Metadata:    map[string]string{"team": "platform", "tier": "p0", "lang": "go"},
		},
		{
			Slug:        "orbit-ui",
			DisplayName: "Orbit UI",
			IDPrefix:    "ORBIT",
			Description: "Design system, dashboard shell, and real-time telemetry views",
			Repo:        "https://github.com/acme-corp/orbit-ui",
			Keywords:    []string{"frontend", "design-system", "dashboard", "accessibility"},
			Metadata:    map[string]string{"team": "product", "tier": "p1", "lang": "typescript"},
		},
		{
			Slug:        "beacon-cli",
			DisplayName: "Beacon CLI",
			IDPrefix:    "BEACON",
			Description: "Developer CLI for deployments, log tailing, and local tunnels",
			Repo:        "https://github.com/acme-corp/beacon-cli",
			Keywords:    []string{"cli", "deploy", "tunnels", "dx"},
			Metadata:    map[string]string{"team": "dx", "tier": "p1", "lang": "go"},
		},
		{
			Slug:        "harbor-sync",
			DisplayName: "Harbor Sync",
			IDPrefix:    "HARBOR",
			Description: "Background replication worker and object-store sync pipelines",
			Repo:        "https://github.com/acme-corp/harbor-sync",
			Keywords:    []string{"replication", "worker", "storage", "queue"},
			Metadata:    map[string]string{"team": "infra", "tier": "p0", "lang": "rust"},
		},
		{
			Slug:        "prism-docs",
			DisplayName: "Prism Docs",
			IDPrefix:    "PRISM",
			Description: "Developer documentation portal, OpenAPI explorer, and guides",
			Repo:        "https://github.com/acme-corp/prism-docs",
			Keywords:    []string{"docs", "openapi", "search", "guides"},
			Metadata:    map[string]string{"team": "devrel", "tier": "p2", "lang": "markdown"},
		},
	}
}

func demoTickets() []demoTicket {
	return []demoTicket{
		// acme-api
		{
			Project:          "acme-api",
			Kind:             "bug",
			Title:            "Webhook delivery retries drop signature header on 307 redirect",
			Body:             "When a customer endpoint responds with `307 Temporary Redirect`, our outbound webhook client follows the redirect without re-attaching `X-Acme-Signature`, causing downstream verification failures.",
			Status:           "in_progress",
			ProposedPriority: "high",
			Priority:         "urgent",
			ProposedSeverity: "major",
			Severity:         "blocker",
			Labels:           []string{"webhooks", "retries", "production"},
			Reporter:         "project:orbit-ui/telemetry-agent",
			Context:          map[string]string{"branch": "fix/webhook-redirect-sig", "file": "internal/webhooks/deliver.go"},
			CreatedAge:       96 * time.Hour,
			UpdatedAge:       18 * time.Minute,
			Comments: []demoComment{
				{
					ParentIndex: -1,
					Author:      "mira-chen",
					Body:        "Reproduced in staging: `http.Client` strips custom auth/signature headers when redirecting across subdomains unless `CheckRedirect` copies them explicitly.",
					Age:         72 * time.Hour,
				},
				{
					ParentIndex: 0,
					Author:      "project:orbit-ui/telemetry-agent",
					Body:        "Confirmed we saw a spike of `401 Invalid Signature` responses from three webhook consumers right after their ingress migration.",
					Age:         50 * time.Hour,
				},
				{
					ParentIndex: 1,
					Author:      "dev-oncall",
					Body:        "Should we allow redirects at all for signed webhooks, or only within the same registered host?",
					Age:         26 * time.Hour,
				},
				{
					ParentIndex: 0,
					Author:      "sec-reviewer",
					Body:        "Do not forward `X-Acme-Signature` to a different host without explicit opt-in; same-host redirects only.",
					Age:         48 * time.Hour,
					Resolved:    true,
					ResolvedBy:  "mira-chen",
					ResolvedAge: 24 * time.Hour,
				},
			},
		},
		{
			Project:          "acme-api",
			Kind:             "feature",
			Title:            "Expose IETF RateLimit-Reset header on 429 responses",
			Body:             "Clients using the SDK retry loop want standard `RateLimit-Remaining` and `RateLimit-Reset` headers alongside `Retry-After`.",
			Status:           "triaged",
			ProposedPriority: "high",
			Priority:         "high",
			ProposedSeverity: "minor",
			Severity:         "minor",
			Labels:           []string{"rate-limit", "headers"},
			Reporter:         "elena-vance",
			Context:          map[string]string{"doc": "docs/design/rate-limiting.md"},
			CreatedAge:       74 * time.Hour,
			UpdatedAge:       6 * time.Hour,
			Comments: []demoComment{
				{
					ParentIndex: -1,
					Author:      "elena-vance",
					Body:        "Draft-08 uses delta-seconds for `RateLimit-Reset`, which matches our token bucket window.",
					Age:         40 * time.Hour,
				},
				{
					ParentIndex: 0,
					Author:      "mira-chen",
					Body:        "Agreed — let's keep `X-RateLimit-*` for one minor release as a deprecation bridge.",
					Age:         6 * time.Hour,
				},
			},
		},
		{
			Project:          "acme-api",
			Kind:             "task",
			Title:            "Rotate staging mTLS client certificates before Q4",
			Body:             "Current staging leaf certs expire in 14 days. Generate new CA-signed client bundles and update Vault secrets.",
			Status:           "resolved",
			ProposedPriority: "normal",
			Priority:         "normal",
			ProposedSeverity: "minor",
			Severity:         "minor",
			Labels:           []string{"tls", "maintenance"},
			Reporter:         "ops-bot",
			CreatedAge:       168 * time.Hour,
			UpdatedAge:       36 * time.Hour,
			Comments: []demoComment{
				{
					ParentIndex: -1,
					Author:      "carlos-reyes",
					Body:        "Rotated all 6 staging workers and verified mutual TLS handshake against `staging-gw-01`.",
					Age:         36 * time.Hour,
					Resolved:    true,
					ResolvedBy:  "ops-bot",
					ResolvedAge: 36 * time.Hour,
				},
			},
		},
		{
			Project:          "acme-api",
			Kind:             "question",
			Title:            "Should deprecated pagination cursors remain in GraphQL SDL?",
			Body:             "Prism Docs is auto-generating GraphQL reference pages from the introspected SDL and surfacing legacy `offsetCursor` fields.",
			Status:           "open",
			ProposedPriority: "low",
			Priority:         "low",
			ProposedSeverity: "papercut",
			Severity:         "papercut",
			Labels:           []string{"graphql", "schema"},
			Reporter:         "project:prism-docs/openapi-bot",
			CreatedAge:       30 * time.Hour,
			UpdatedAge:       11 * time.Hour,
			Comments: []demoComment{
				{
					ParentIndex: -1,
					Author:      "mira-chen",
					Body:        "They are still used by v1 mobile clients, so we should keep them with `@deprecated(reason: \"Use afterCursor\")`.",
					Age:         11 * time.Hour,
				},
			},
		},

		// orbit-ui
		{
			Project:          "orbit-ui",
			Kind:             "bug",
			Title:            "Focus trap escapes modal dialog when pressing Shift+Tab on Safari",
			Body:             "Keyboard-only users can tab backwards out of the confirmation modal into the underlying navigation rail on macOS Safari 18.",
			Status:           "open",
			ProposedPriority: "urgent",
			Priority:         "urgent",
			ProposedSeverity: "blocker",
			Severity:         "blocker",
			Labels:           []string{"accessibility", "keyboard", "modals"},
			Reporter:         "qa-runner",
			Context:          map[string]string{"file": "src/components/Modal/FocusTrap.tsx"},
			CreatedAge:       14 * time.Hour,
			UpdatedAge:       45 * time.Minute,
			Comments: []demoComment{
				{
					ParentIndex: -1,
					Author:      "sara-patel",
					Body:        "Safari skips `<button>` elements without `tabindex=\"0\"` when `document.activeElement` is the dialog container.",
					Age:         4 * time.Hour,
				},
				{
					ParentIndex: 0,
					Author:      "liam-okafor",
					Body:        "Adding a sentinel `span` at the start/end of the portal fixed this in the popover component.",
					Age:         45 * time.Minute,
				},
			},
		},
		{
			Project:          "orbit-ui",
			Kind:             "feature",
			Title:            "Add high-contrast status badge palette for colorblind operators",
			Body:             "CLI and web operators requested distinct shapes/borders alongside color for `blocker`, `urgent`, and `resolved` badges.",
			Status:           "in_progress",
			ProposedPriority: "normal",
			Priority:         "high",
			ProposedSeverity: "major",
			Severity:         "major",
			Labels:           []string{"theming", "tokens"},
			Reporter:         "project:beacon-cli/dx-agent",
			CreatedAge:       88 * time.Hour,
			UpdatedAge:       3 * time.Hour,
			Comments: []demoComment{
				{
					ParentIndex: -1,
					Author:      "sara-patel",
					Body:        "Updated `--badge-urgent-border` and added a 1.5px solid outline in light mode.",
					Age:         5 * time.Hour,
					Resolved:    true,
					ResolvedBy:  "project:beacon-cli/dx-agent",
					ResolvedAge: 3 * time.Hour,
				},
			},
		},
		{
			Project:          "orbit-ui",
			Kind:             "idea",
			Title:            "Support vim-style j/k keyboard navigation on board rows",
			Body:             "Allow navigating ticket rows with `j`/`k` and opening the selected ticket with `Enter`.",
			Status:           "open",
			ProposedPriority: "low",
			Priority:         "low",
			ProposedSeverity: "papercut",
			Severity:         "papercut",
			Labels:           []string{"dx", "shortcuts"},
			Reporter:         "liam-okafor",
			CreatedAge:       120 * time.Hour,
			UpdatedAge:       120 * time.Hour,
		},
		{
			Project:          "orbit-ui",
			Kind:             "bug",
			Title:            "Sparkline tooltip clips at right edge of narrow viewports",
			Body:             "Hovering the rightmost data point in a 375px viewport clips half the tooltip text outside the card.",
			Status:           "resolved",
			ProposedPriority: "high",
			Priority:         "normal",
			ProposedSeverity: "major",
			Severity:         "minor",
			Labels:           []string{"charts", "safari"},
			Reporter:         "elena-vance",
			CreatedAge:       140 * time.Hour,
			UpdatedAge:       48 * time.Hour,
			Comments: []demoComment{
				{
					ParentIndex: -1,
					Author:      "liam-okafor",
					Body:        "Switched tooltip placement to `flip()` + `shift({ padding: 8 })`.",
					Age:         48 * time.Hour,
					Resolved:    true,
					ResolvedBy:  "elena-vance",
					ResolvedAge: 48 * time.Hour,
				},
			},
		},

		// beacon-cli
		{
			Project:          "beacon-cli",
			Kind:             "bug",
			Title:            "Local tunnel reconnect loop hangs after laptop sleep",
			Body:             "After waking from sleep, `beacon tunnel` logs `reconnecting...` indefinitely instead of resetting the QUIC session.",
			Status:           "triaged",
			ProposedPriority: "high",
			Priority:         "high",
			ProposedSeverity: "major",
			Severity:         "major",
			Labels:           []string{"tunnels", "reconnect"},
			Reporter:         "project:harbor-sync/ci-agent",
			Context:          map[string]string{"file": "cmd/beacon/tunnel.go"},
			CreatedAge:       60 * time.Hour,
			UpdatedAge:       2 * time.Hour,
			Comments: []demoComment{
				{
					ParentIndex: -1,
					Author:      "dev-oncall",
					Body:        "The backoff timer uses monotonic clock, which pauses during sleep on macOS; we need a read deadline on the control stream.",
					Age:         20 * time.Hour,
				},
				{
					ParentIndex: 0,
					Author:      "project:harbor-sync/ci-agent",
					Body:        "Adding a 10s ping/pong heartbeat would also catch half-open NAT mappings.",
					Age:         2 * time.Hour,
				},
			},
		},
		{
			Project:          "beacon-cli",
			Kind:             "feature",
			Title:            "Generate zsh and fish shell completions from command tree",
			Body:             "Add `beacon completion [bash|zsh|fish]` so developers can wire up tab completion in dotfiles.",
			Status:           "resolved",
			ProposedPriority: "normal",
			Priority:         "normal",
			ProposedSeverity: "minor",
			Severity:         "minor",
			Labels:           []string{"completions", "zsh"},
			Reporter:         "carlos-reyes",
			CreatedAge:       190 * time.Hour,
			UpdatedAge:       70 * time.Hour,
		},
		{
			Project:          "beacon-cli",
			Kind:             "discussion",
			Title:            "RFC: Consolidate .beaconrc and ~/.config/beacon/config.toml",
			Body:             "Supporting both JSON `.beaconrc` and TOML user config leads to confusing precedence rules. Should we standardize on TOML?",
			Status:           "open",
			ProposedPriority: "normal",
			Priority:         "normal",
			ProposedSeverity: "papercut",
			Severity:         "papercut",
			Labels:           []string{"config", "rfc"},
			Reporter:         "mira-chen",
			CreatedAge:       52 * time.Hour,
			UpdatedAge:       9 * time.Hour,
			Comments: []demoComment{
				{
					ParentIndex: -1,
					Author:      "carlos-reyes",
					Body:        "+1 on TOML everywhere with a one-release deprecation warning for `.beaconrc`.",
					Age:         18 * time.Hour,
				},
				{
					ParentIndex: 0,
					Author:      "mira-chen",
					Body:        "We can ship `beacon config migrate` to convert existing `.beaconrc` files automatically.",
					Age:         9 * time.Hour,
					Resolved:    true,
					ResolvedBy:  "mira-chen",
					ResolvedAge: 9 * time.Hour,
				},
			},
		},

		// harbor-sync
		{
			Project:          "harbor-sync",
			Kind:             "bug",
			Title:            "Backpressure stall when S3 multipart upload returns 503 SlowDown",
			Body:             "When upstream object storage throttles part uploads, worker permits are held across exponential backoff, starving smaller buckets.",
			Status:           "in_progress",
			ProposedPriority: "urgent",
			Priority:         "urgent",
			ProposedSeverity: "blocker",
			Severity:         "blocker",
			Labels:           []string{"replication", "backpressure", "s3"},
			Reporter:         "ops-bot",
			Context:          map[string]string{"file": "crates/harbor-worker/src/multipart.rs"},
			CreatedAge:       38 * time.Hour,
			UpdatedAge:       25 * time.Minute,
			Comments: []demoComment{
				{
					ParentIndex: -1,
					Author:      "nina-kovacs",
					Body:        "Moving permit acquisition inside the per-attempt retry closure so sleeping tasks yield capacity to healthy buckets.",
					Age:         8 * time.Hour,
				},
				{
					ParentIndex: 0,
					Author:      "ops-bot",
					Body:        "Canary cluster `us-east-2` shows zero queue stalls after 2 hours on the patch branch.",
					Age:         25 * time.Minute,
				},
			},
		},
		{
			Project:          "harbor-sync",
			Kind:             "task",
			Title:            "Emit per-bucket replication lag histogram to Prometheus",
			Body:             "Track `harbor_replication_lag_seconds` with bucket labels capped to configured tenant tier.",
			Status:           "triaged",
			ProposedPriority: "high",
			Priority:         "high",
			ProposedSeverity: "major",
			Severity:         "major",
			Labels:           []string{"metrics", "prometheus"},
			Reporter:         "nina-kovacs",
			CreatedAge:       46 * time.Hour,
			UpdatedAge:       15 * time.Hour,
		},
		{
			Project:          "harbor-sync",
			Kind:             "idea",
			Title:            "Verify BLAKE3 chunk checksums during cold-tier compaction",
			Body:             "Optional integrity pass when merging small segments into cold-tier archives.",
			Status:           "resolved",
			ProposedPriority: "low",
			Priority:         "low",
			ProposedSeverity: "papercut",
			Severity:         "papercut",
			Labels:           []string{"checksums"},
			Reporter:         "project:acme-api/platform-agent",
			CreatedAge:       210 * time.Hour,
			UpdatedAge:       95 * time.Hour,
		},

		// prism-docs
		{
			Project:          "prism-docs",
			Kind:             "task",
			Title:            "Document webhook signature rotation window in API reference",
			Body:             "Explain the 24-hour dual-signing window when rotating webhook secrets in the Acme API dashboard.",
			Status:           "open",
			ProposedPriority: "normal",
			Priority:         "normal",
			ProposedSeverity: "minor",
			Severity:         "minor",
			Labels:           []string{"openapi", "webhooks"},
			Reporter:         "project:acme-api/release-bot",
			CreatedAge:       22 * time.Hour,
			UpdatedAge:       22 * time.Hour,
		},
		{
			Project:          "prism-docs",
			Kind:             "bug",
			Title:            "Search modal input loses focus on mobile viewport resize",
			Body:             "Opening the virtual keyboard on iOS triggers a resize event that re-mounts the search overlay.",
			Status:           "resolved",
			ProposedPriority: "normal",
			Priority:         "low",
			ProposedSeverity: "minor",
			Severity:         "papercut",
			Labels:           []string{"search", "mobile"},
			Reporter:         "sara-patel",
			CreatedAge:       110 * time.Hour,
			UpdatedAge:       64 * time.Hour,
		},
		{
			Project:          "prism-docs",
			Kind:             "question",
			Title:            "Should v1 migration guides stay in top-level nav after v2 GA?",
			Body:             "Checking whether we should move v1 migration guides under an Archive dropdown once v2.0 ships.",
			Status:           "triaged",
			ProposedPriority: "normal",
			Priority:         "normal",
			ProposedSeverity: "minor",
			Severity:         "minor",
			Labels:           []string{"versioning", "guides"},
			Reporter:         "liam-okafor",
			CreatedAge:       19 * time.Hour,
			UpdatedAge:       7 * time.Hour,
		},

		// Filed to inbox then moved to acme-api (demonstrates alias preservation)
		{
			Project:          "",
			MoveTo:           "acme-api",
			Kind:             "bug",
			Title:            "Idempotency-Key header treated as case-sensitive in middleware",
			Body:             "Clients sending `idempotency-key` in lowercase hit duplicate execution when proxied through older HTTP/1.1 clients.",
			Status:           "triaged",
			ProposedPriority: "normal",
			Priority:         "high",
			ProposedSeverity: "minor",
			Severity:         "major",
			Labels:           []string{"http", "idempotency"},
			Reporter:         "dev-oncall",
			CreatedAge:       32 * time.Hour,
			UpdatedAge:       5 * time.Hour,
		},

		// Untriaged ticket waiting in inbox siding
		{
			Project:          "",
			Kind:             "idea",
			Title:            "Provide shared OpenTelemetry trace ID header across all services",
			Body:             "Standardize `traceparent` propagation between Beacon CLI, Acme API, and Harbor Sync workers.",
			Status:           "open",
			ProposedPriority: "normal",
			Priority:         "normal",
			ProposedSeverity: "minor",
			Severity:         "minor",
			Labels:           []string{"observability", "tracing"},
			Reporter:         "qa-runner",
			CreatedAge:       10 * time.Hour,
			UpdatedAge:       10 * time.Hour,
		},
		{
			Project:          "beacon-cli",
			Kind:             "pr",
			Title:            "feat(cli): add --json output to beacon status",
			Body:             "Adds structured JSON output and schema tests for `beacon status --json`.",
			Status:           "open",
			ProposedPriority: "normal",
			Priority:         "normal",
			ProposedSeverity: "minor",
			Severity:         "minor",
			Labels:           []string{"pr", "cli"},
			Reporter:         "github:contributor",
			CreatedAge:       6 * time.Hour,
			UpdatedAge:       2 * time.Hour,
		},
	}
}

// VerifyDefaultKindsCovered is a compile-time/test helper returning all kinds present in demoTickets.
func SeededKinds() []string {
	seen := make(map[string]bool)
	var out []string
	for _, t := range demoTickets() {
		if !seen[t.Kind] {
			seen[t.Kind] = true
			out = append(out, t.Kind)
		}
	}
	return out
}

// Ensure model.DefaultKinds is referenced so any future kind additions are easy to audit.
var _ = model.DefaultKinds

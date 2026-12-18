---
title: Policy enforcement and ticket dependency graphs
status: accepted
stage: DECIDED
planning-actions: none
next: Land policy and sharing checks before graph exposure.
depends-on:
  - ./ticket-dependency-graphs.md
---

# Policy enforcement and ticket dependency graphs

**Status:** 2026-12-18. Implementation authorized. Use the [graph design](ticket-dependency-graphs.md), [action defaults](policy-and-external-lifecycle.md#authorize-actions-not-awareness) and [sharing rules](scoped-docs-and-roadmaps.md#public-sources-and-approved-private-versions). Designer note (owner may overturn): `tg-1a` is split into five surface-focused tasks (`tg-1a`, `tg-1b`, `tg-1c`, `tg-1d`, `tg-1e`) so each fits a single `build` seat cleanly — Web UI enforcement is split across `tg-1c` (discovery/candidate split and aggregate helpers), `tg-1d` (board, ticket detail, and roadmap handlers), and `tg-1e` (surveys, outbox, sidings/external, feedback, `/ui/events`, and `webVisibleProjects` removal). Designer note (owner may overturn): `tg-9` is likewise split into five parts (`tg-9` records, `tg-9b` hub and index, `tg-9c` policy action, `tg-9d` HTTP server, `tg-9e` CLI and docs) after a build run reported the single task as larger than one seat; the [request contract](ticket-dependency-graphs.md#recording-requests-and-responses) is unchanged. Designer note (owner may overturn), 2026-12-18: `tg-5` is split by layer into seven tasks (`tg-5`, `tg-5b` … `tg-5g`) after its build seat reported the single task exceeded it. The split divides the build, and `tg-6` now follows `tg-5g`. The same answer also amends the settled [mechanism](scoped-docs-and-roadmaps.md#charters-repositories-and-approved-audience-versions) in three designer decisions (owner may overturn), recorded in that subsection and [D8](scoped-docs-and-roadmaps.md#9-decision-ledger): the charter `content_hash` changes from SHA-256 of `title` + `body` to `"sha256:"` plus the hex SHA-256 of `title`, one NUL byte and `body`; a charter publish whose `title` contains NUL or whose `body` is empty is refused with `400 invalid_charter`; and a sync's `source_repo` counts as sent when its raw value is non-empty, so a whitespace-only value is checked and refused. Everything else in the mechanism is unchanged. Designer note (owner may overturn), 2026-12-18: `tg-7` is split by layer into four tasks (`tg-7` model types and pure resolver/pairing/collapse helpers, `tg-7b` store ID reservations and locked dependency graph seams, `tg-7c` hub validation, declaration attribution and HTTP principal wiring, `tg-7d` SQLite index schema, shared row recomputation, damaged-graph inspection and reference docs) after its build seat reported the single task exceeded it; `tg-8` now follows `tg-7d`, and [TG-D10](ticket-dependency-graphs.md#validation-store-scans-and-legacy-loop-retention) settles the exact net-new cycle check, legacy self-loop retention and store scan boundaries. Designer note (owner may overturn), 2026-12-18: `tg-5e` is split into three parts (`tg-5e` audience roadmap view selection, `eventReadable` filtering, metadata projection and D9 search ranking; `tg-5h` D10 per-caller projected event sequence engine, `GET /v1/health` and `GET /v1/attention`; `tg-5i` D10 projected `GET /v1/events` SSE streaming and end-to-end cursor parity) after a `build` run reported the combined task exceeded one seat; `tg-5f` follows `tg-5e` directly (it does not depend on `tg-5h` or `tg-5i`). The [D8–D10 sharing contract](scoped-docs-and-roadmaps.md#charters-repositories-and-approved-audience-versions) is unchanged. Designer note (owner may overturn), 2026-12-18: [TG-D11](ticket-dependency-graphs.md#reading-the-graph-through-the-api-and-cli) and [TG-D12](ticket-dependency-graphs.md#fulfillment-events-and-lifecycle-subscriptions) settle the exact graph read route, pagination/cursor contract, `recorded`/`unknown`/`withheld` attribution check, fulfillment-based downstream events, canonical `<ticket dir>/subscriptions.yaml` sidecar, transition-to-event mapping, and `ticket:subscribe` policy action; `tg-8` is split into five tasks (`tg-8` model types/helpers, store subscription sidecar and `ticket:subscribe` policy action; `tg-8b` SQLite schema v22, index queries, `EventFilter` and additive `ListAttentionWithBlockerFilter` (leaving existing `ListAttention` untouched); `tg-8c` all hub status-change publishers (`UpdateTicket`, `reconcileMaterializedRoadmapDiff`, `DeclineQuarantinedTicket`/`DeclineBuildTicket` via `transitionLifecycle`, `UpstreamTicket`) landed atomically with server SSE/attention redaction, `unfulfilled_blockers` projection (including legacy pre-snapshot events), and `handleAttention`'s `gate.idReadable` wiring so no internal snapshot, unredacted subscriber list, or hidden-blocker `dependency_declined` reason is ever exposed on an intermediate commit; `tg-8d` HTTP graph read and subscription routes plus attribution redaction; `tg-8e` CLI commands, command registry and reference docs) so each fits a single `build` seat cleanly, and `tg-10` now follows `tg-8e`.

**Needs your ruling:** None.

## Build boundaries

Use synthetic fixtures, not live services. Do not publish, migrate live data or alter host configuration. Keep older clients, routes and YAML working. Preserve canonical Markdown before derived SQLite and event updates. Every task starts with failing behavioral tests and ends with targeted tests and the repository gate. Keep shared Go cache settings. Read the linked design before coding. Recheck current symbols rather than relying on line numbers.

Fences list exact repository-relative files, including planned new files, not directories or globs. Delivery classification must inspect the task and current tree rather than copy the fence. If additional files are necessary, stop and report the required fence correction before writing them.

## Tasks

### Task tg-1a: Apply read and discovery decisions to existing surfaces

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 1 of 5 — primitives and policy/explain surface):** Build the visibility resolution, authoritative request/web principal derivation, `readGate` evaluator/sanitizer, `GET /v1/policy/explain` gating, and allowlist-aware SQLite/Hub aggregation primitives that `tg-1b` (existing HTTP/SSE API routes), `tg-1c` (Web UI discovery/candidate split and aggregate helpers), `tg-1d` (board, ticket detail, and roadmap Web UI handlers), `tg-1e` (surveys, outbox, sidings/external, feedback, and `/ui/events`), and `dr-4` (new roadmap/docs routes) all call. Do not implement new roadmap routes here; no separate export endpoint exists today (all JSON/HTML ticket, search, project, and event representations are covered across `tg-1a`–`tg-1e`).
- **Designer decisions (owner may overturn):**
  - **Additive `Project.Visibility`:** Add optional `Visibility string` (`yaml:"visibility,omitempty" json:"visibility,omitempty"`) on `model.Project` with `(p Project) EffectiveVisibility() string` returning `NormalizeVisibility(p.Visibility)` when set, else `p.Docs.EffectiveDefaultVisibility()` when `p.Docs != nil && strings.TrimSpace(p.Docs.DefaultVisibility) != ""`, else failing closed to `model.VisibilityPrivate` ([OQ-DR1](scoped-docs-and-roadmaps.md#OQ-DR1)). Unconfigured projects and `inbox` remain fail-closed `private` for cross-project callers while hub-level principals (`HumanPrincipal`, unscoped `PrincipalHub`, `PrincipalPoller`) and owning projects retain access.
  - **Composition with explicit token narrowing:** Effective read/discovery access is the strict intersection of explicit token/proxy narrowing (`boundProjects` / `X-Scope-Project`) AND `policy.Engine.Evaluate`. Explicit token scopes (`TokenEntry.Project` / `TokenEntry.Projects` / `X-Scope-Project`) never expand; explicit `forbid`/`deny` rules can restrict any principal further (`deny > require_human > allow`).
  - **Authoritative Web principal derivation (`webReadContext`):** Add a single resolver in `internal/server/policy_api.go` returning `(policy.Principal, []string)` (principal + explicit bound projects) in strict priority order:
    1. Explicit `Authorization` header (non-empty): if `Authorization: Bearer <tok>` matches via `config.MatchTokenScope` -> `policy.PrincipalFromToken(tok, trustedScope)` with `bound` narrowed by `tok.Projects` and trusted `X-Scope-Project`; if invalid or unmatched, return `policy.AnonymousPrincipal()` without falling through to cookies, Tailscale, or local auth.
    2. Valid web login cookie (`r.Cookie(s.webAuthCookieName())`, set by `POST /login`) matched via `config.MatchTokenScope` -> `policy.PrincipalFromToken(tok, trustedScope)` with `tok.Projects` bound — **never** promoted to `policy.HumanPrincipal()`. An absent or stale cookie establishes no identity or scope and falls through.
    3. Valid host human session cookie (`hasValidHumanSession(r)`) -> `policy.HumanPrincipal()` (narrowed to `X-Scope-Project` if `TrustActorHeader` is true and the header is set; `HumanPrincipal()` with `IsHuman: true` is produced **only** by this branch).
    4. Allowlisted `Tailscale-User-Login` when `WebAuth.Enabled && WebAuth.TrustTailscaleHeader` -> non-human viewer `policy.Principal{ID: "tailscale:" + login, Kind: policy.PrincipalHub, ScopeProject: trustedScope, IsHuman: false}` with `bound` from `trustedScope` if set.
    5. When `!s.webAuthEnabled()`: if `s.opts.TrustActorHeader` and `X-Scope-Project` is set, return `policy.Principal{ID: "project:" + sp, Kind: policy.PrincipalProject, Projects: []string{sp}, ScopeProject: sp, IsHuman: false}` with `bound = []string{sp}`; otherwise return local host viewer `policy.Principal{ID: "web:local", Kind: policy.PrincipalHub, IsHuman: false}` with `bound = nil`.
    6. Otherwise -> `policy.AnonymousPrincipal()`.
- **Change:**
  - `internal/model/model.go`: add `Project.Visibility` (`yaml:"visibility,omitempty" json:"visibility,omitempty"`) and `(p Project) EffectiveVisibility() string`.
  - `internal/policy/policy.go`: verify `Engine.Evaluate` / `evalReadDiscover` handles `ActionProjectDiscover` and `ActionTicketRead` with full `Resource` fields (`Project`, `TargetBoundary`, `Visibility`, `AudienceTags`, `TicketID`, `Kind`, `Provenance`, `Trust`, `Sensitivity`, `SourceRef`) and add any helper needed for conditional per-ticket rule detection.
  - `internal/index/index.go` & `internal/hub/hub.go`:
    - Add `(*Hub).ResolveTicketVisibility(t model.Ticket) (visibility string, audienceTags []string)`: for `t.Kind == model.KindRoadmap && t.SourceRef != ""`, resolve `(entry.Visibility, entry.AudienceTags)` via `h.index.GetRoadmapEntry(t.Project, t.SourceRef)` falling back to `proj.Docs.EffectiveVisibilityForPath(...)` (stripping `#...` fragment or using `proj.Docs.Roadmap`), failing closed to `model.VisibilityPrivate`; for all other tickets, return `(proj.EffectiveVisibility(), nil)`.
    - Add allowlist-scoped query methods (keeping existing methods as thin wrappers for backwards compatibility) so callers filter **before** counting or applying `LIMIT`:
      - `FlowStatsForProjects(project string, allowed []string, window string)` (empty stats if `project != ""` is outside `allowed`; global view sums only `allowed` projects and omits denied projects from `WaitingMost`)
      - `OutgoingCountsForProjects(allowed []string)` (filters **both** reporter project `project:<slug>` **and** target ticket `t.project` to `allowed` before summing)
      - `ExternalSummaryForProjects(allowed []string)` (counts only `allowed` external boards and tickets)
      - `ActiveSurveyCountForProjects(allowed []string)` (counts only surveys whose `t.project` is in `allowed`)
      - `ListSurveysForProjects(statuses []string, allowed []string, limit int)` (filters `t.project IN allowed` before `LIMIT`)
      - `ListSurveyFollowupsForProjects(surveyID string, allowed []string)` (filters followup tickets to `allowed`)
      - `ListOutboxCommentsForProjects(allowed []string)` (filters outbox comments via `t.project IN allowed`)
  - `internal/server/policy_api.go`:
    - Add `webReadContext(r)`, `newReadGateForRequest(r)`, `newWebReadGateForRequest(r)`, and `readGate` holding a fresh `policy.Engine`, `Principal`, `bound []string`, and loaded project map.
    - Implement `allowsProjectDiscover(slug string) bool` (`bound` intersection + `policy.ActionProjectDiscover` with `TargetBoundary` and `Visibility`), `allowsProjectRead(slug string) bool`, `candidateProjects(s *Server, requested []string) (allowed []string, hasConditional bool, ok bool)` (coarse SQL prefilter retaining any project discoverable and readable at project level or having conditional per-ticket `Docs.Rules` / `PolicyRule` read access), and authoritative per-ticket `allowsTicket(t model.Ticket) bool` (requiring both `allowsProjectDiscover(t.Project)` AND `policy.ActionTicketRead` with full `policy.Resource` using `t.Provenance` / `t.ExternalRef`, `t.EffectiveTrust()`, `t.EffectiveSensitivity()`, `t.SourceRef`, and `Hub.ResolveTicketVisibility(t)`).
    - Implement non-mutating `sanitizeTicket(t model.Ticket) model.Ticket` (cloning slices/maps before stripping unreadable cross-project refs from `DependsOn`, `Aliases`, `Targets`, `ExcludedTargets`, `TargetPingedAt`, `FollowUpOf`, `Context["survey"]`, `Watchers`, and `AckedBy`; resolve IDs via `GetTicket` first and fall back to parsed project prefix / custom `IDPrefix` lookup) and `sanitizeEvent(ev model.Event) model.Event` (cloning `Payload`/slices before stripping unreadable `Targets`, `Watchers`, and cross-project IDs/slugs in `Payload` such as `from_id`, `old_id`, `from_project`, `old_project`, `depends_on`, `targets`, `ticket_id`, so concurrent pub/sub subscribers never race).
    - Update `handlePolicyExplain`: accept optional query params `visibility`, `boundary` / `target_boundary`, and `audience_tags` / `audience`; when `ticket=` is supplied, load the ticket and enforce `readGate.allowsTicket(t)` first (returning uniform `404 not_found` with the caller's requested ID string on denial or out-of-scope, never `403` and never echoing canonical ID or project), then populate `policy.Resource` using the exact same helper as `readGate`.
- **Tests first:** Write failing unit tests in `model_test.go`, `policy_test.go`, `index_test.go`, `hub_test.go`, and `policy_api_test.go` covering:
  1. `Project.EffectiveVisibility()` fail-closed defaults and `Hub.ResolveTicketVisibility` for ordinary and `kind: roadmap` tickets.
  2. Explicit compartment `allow` vs `forbid` rules (`deny > allow`), same-compartment `peers`/`public`, and fail-closed omitted visibility for both `ActionProjectDiscover` and `ActionTicketRead`.
  3. All seven `*ForProjects` index/hub methods (specifically proving `OutgoingCountsForProjects` excludes tickets filed into denied target projects, `FlowStatsForProjects` excludes denied projects from totals and `WaitingMost`, and `ListSurveysForProjects` filters before `LIMIT`).
  4. All six `webReadContext` branches (proving an invalid explicit `Authorization` header returns `AnonymousPrincipal()` without fallback, a valid scoped token in `POST /login`'s cookie carries bearer limits and never escalates to `HumanPrincipal`, a stale login cookie does not displace a valid human session, and `!WebAuth.Enabled` + `TrustActorHeader` + `X-Scope-Project` stays strictly scoped).
  5. `sanitizeTicket`, `sanitizeEvent` (non-mutating clone safety), and `GET /v1/policy/explain?ticket=` (`404` on hidden tickets/aliases; exact agreement with `readGate` on allowed tickets).
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`.
- **Criteria:**
  - **c1:** `Project.EffectiveVisibility()`, `Hub.ResolveTicketVisibility`, all seven `*ForProjects` index/hub methods, `readGate` (`allowsProjectDiscover`, `allowsTicket`, `candidateProjects`, `sanitizeTicket`, `sanitizeEvent`), and `GET /v1/policy/explain?ticket=` enforce fail-closed compartment and visibility policy before aggregation/pagination with zero hidden-reference leakage.
  - **c2:** `webReadContext` preserves explicit token/proxy narrowing (never elevating login cookies or trusted proxy headers to `HumanPrincipal`), retains normal local/human access, and passes unit tests across all auth modes and `allow`/`forbid` policy rules.

### Task tg-1b: Enforce read and discovery policy on existing HTTP and SSE API surfaces

- **After:** tg-1a
- **Seat:** build
- **Waits on questions:** none
- **Change:** Wire `tg-1a`'s `readGate` (`newReadGateForRequest` / `newWebReadGateForRequest` where `requireAuthOrWebSession` is used) into every existing `/v1/*` HTTP and SSE read handler in `internal/server/server.go` without widening token scopes:
  - `GET /v1/projects` (`handleListProjects`): filter both `ListProjectSummaries` and `SearchProjectSummaries` (`?q=`) through `allowsProjectDiscover` before returning.
  - `GET /v1/tickets` (`handleListTickets`) and `GET /v1/search` (`handleSearch`): narrow `ListFilter.Projects` via `candidateProjects`, apply authoritative per-ticket `allowsTicket` **before** applying `limit` (when conditional per-ticket rules exist on any candidate project, fetch without premature SQL `LIMIT` and slice to `limit` after `allowsTicket`), and apply `sanitizeTicket` to every returned `Ticket` / `SearchResult.Ticket`.
  - `GET /v1/tickets/{id}` (`handleGetTicket`): replace the multi-project `403` scope check on read with uniform `404 not_found` (`fmt.Sprintf("ticket %q not found", id)`) whenever a ticket or moved-from alias is out of `bound` or fails `allowsTicket` (eliminating the `403`/`404` existence and alias oracle; update `TestScopedTokenMultiProject`'s `GET /v1/tickets/GAMMA-1` expectation from `403` to `404` while keeping `403` for explicit out-of-scope `?project=`, `?for=`, and write/move targets). Filter `DependsOnRefs` and `BlocksRefs` by per-ticket `allowsTicket` and sanitize the embedded `Ticket` via `sanitizeTicket`.
  - `GET /v1/attention` (`handleAttention`): filter `ListAttention` results by resolving each item's ticket and requiring `allowsTicket(t)` so cross-project watcher, `@mention`, survey-target, topic-subscriber, or reporter references in restricted projects never leak.
  - `GET /v1/events` (`handleEvents`): construct a fresh `readGate` (fresh `policyEngine()`) on replay AND re-evaluate on every live event so policy/visibility revocations take effect mid-stream without reconnect. Evaluate `allowsTicket` when `ev.TicketID != ""` (falling back to `allowsProjectRead` / `allowsProjectDiscover` for project-level events), and apply `sanitizeEvent(ev)` before `writeSSEEvent`.
  - `GET /v1/github/status` (`handleGitHubStatus`): use `newWebReadGateForRequest` (since the route uses `requireAuthOrWebSession`), filter `EnabledSidings` via `allowsProjectDiscover`, and return `404 not_found` if `?siding=<slug>` names an undiscoverable project.
  - `GET /v1/outbox/pr-actions` (`handleListPRActions` in `internal/server/pr_actions.go`): evaluate `newReadGateForRequest` (which handles both bearer tokens and human sessions under `requireAuthOrHumanSession`) and filter each PR action by resolving its ticket and requiring `allowsTicket(t)` so restricted/hidden tickets never leak through PR action listings.
  - `GET /v1/policy/rules` (`handlePolicyRules`): keep `403` when explicit `?project=<slug>` is outside `bound` (preserving `TestPolicyRulesEndpointVisibility`), and return empty rules without revealing hidden projects when `?project=<slug>` fails `allowsProjectDiscover`.
- **Tests first:** Write failing HTTP and SSE tests in `internal/server/policy_api_test.go`, `internal/server/server_test.go`, and `internal/server/pr_actions_test.go` covering:
  1. Cross-compartment links (`depends_on`, `blocks`, `aliases`, `targets`, `excluded_targets`, `follow_up_of`, `context["survey"]`) stripped from `GET /v1/tickets/{id}`, `GET /v1/tickets`, and `GET /v1/search`.
  2. Moved-ticket alias lookups returning uniform `404` for both single-project and multi-project tokens (no `403`/`404` oracle, no canonical ID or destination project leaked).
  3. Filtering on `GET /v1/projects` (including `?q=`), `GET /v1/attention` (cross-project watcher/`@mention`/survey/topic/reporter items), `GET /v1/outbox/pr-actions` (actions on denied/cross-compartment tickets omitted), and `GET /v1/github/status` (`EnabledSidings` and `?siding=<denied>`).
  4. Pre-pagination filtering with `limit` on `GET /v1/tickets` and `GET /v1/search` (readable items beyond denied ones still fill the requested page size).
  5. Mid-stream `/v1/events` revocation (policy update while stream is open stops delivery of subsequent events) and `ev.Payload` sanitization (e.g. `from_id` on moved tickets).
  6. Explicit compartment `allow` vs `forbid` rules (e.g. unscoped `jail` token granted `work -> oss` read with a narrower `forbid` rule) and proof that existing narrower token scopes never expand.
- **Fences:** `internal/server/server.go`, `internal/server/server_test.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/server/pr_actions.go`, `internal/server/pr_actions_test.go`.
- **Criteria:**
  - **c1:** All existing `/v1/*` HTTP and SSE read/discovery endpoints agree with `GET /v1/policy/explain`; hidden identifiers, links, moved aliases, attention items, sidings, and event payloads cannot reveal restricted work, and pagination counts only permitted items.
  - **c2:** Mid-stream `/v1/events` revocation works, authorized hub/human/scoped callers retain access, and narrower token scopes never expand.

### Task tg-1c: Enforce read and discovery policy on existing Web UI surfaces, aggregates, and `/ui/events`

- **After:** tg-1b
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 3 of 5 — Web UI discovery/candidate split and fast-path/conditional aggregate helpers):** Build `readGate.discoverableProjects()`, tighten `readGate.ticketIDReadable()` against moved-from aliases from undiscoverable projects, and implement the request-scoped `webAggregates` helper (`s.newWebAggregates(gate)`) in a dedicated `internal/server/web_aggregates.go` with full unit test coverage. Do not wire existing Web UI handlers in `internal/server/server.go` or delete `webVisibleProjects` yet (`tg-1d` and `tg-1e` wire the handlers and retire `webVisibleProjects` so each task stays cleanly within a single `build` seat).
- **Designer decisions (owner may overturn; see [TG-D3](ticket-dependency-graphs.md#existing-resources-and-web-readers)):**
  - **Two distinct project sets replacing `webVisibleProjects`:**
    1. **Discoverable projects (`gate.discoverableProjects()`):** Sorted, always non-nil slice of projects in `gate.projects` passing `gate.allowsProjectDiscover(slug)` (enforcing `gate.loadErr` fail-closed and `gate.bound` intersection). Drives project-discovery surfaces (sidebar project list, filter dropdowns, `/sidings`/`/external` source lists and `MissingRepoSidings`, `GitHubStatus.EnabledSidings`, `/roadmap` project visibility) and `roadmapCount()` (`s.roadmapReadableCount(gate, discoverable)`) — because `RoadmapCount` is governed by `policy.ActionProjectDiscover` + per-entry `policy.ActionRoadmapRead` (`gate.itemAllowed(policy.ActionRoadmapRead, slug, e.Visibility, e.AudienceTags)`), **never** `policy.ActionTicketRead`.
    2. **Ticket-read candidates (`allowed, hasConditional, ok := gate.candidateProjects(nil)`):** Drives all `policy.ActionTicketRead` row queries and ticket aggregates (failing closed to empty slices and zeroed aggregates when `!ok`).
  - **Fast-path SQL vs. conditional Go recomputation in `webAggregates` (keeps `internal/index` decoupled from `internal/policy`):**
    - `s.newWebAggregates(gate *readGate) *webAggregates` captures `discoverable := gate.discoverableProjects()` and `allowed, hasConditional, ok := gate.candidateProjects(nil)`, and lazily loads `permitted []model.Ticket` at most once per request when `hasConditional && ok && len(allowed) > 0` via `s.hub.ListTickets(index.ListFilter{Projects: allowed})` (with `Limit: 0` so SQL `LIMIT` never truncates before policy evaluation) filtered through `gate.allowsTicket(tk)`.
    - When `!hasConditional`: delegate directly to the allowlist-scoped `*ForProjects(allowed)` hub/index primitives (`FlowStatsForProjects`, `OutgoingCountsForProjects`, `ExternalSummaryForProjects`, `ActiveSurveyCountForProjects`, `ListSurveysForProjects`, `ListSurveyFollowupsForProjects`, `ListOutboxCommentsForProjects`), passing empty non-nil `[]string{}` (or returning empty/zero values) when `!ok`. For `projectSummaries(all)`, retain projects in `discoverable` and zero `OpenCount`/`TotalCount` for any discoverable project absent from `allowed` (or when `!ok`).
    - When `hasConditional`: recompute ticket aggregates in Go over `permitted` inside `internal/server/web_aggregates.go`, matching `internal/index` semantics field-for-field:
      - `projectSummaries(all []model.ProjectSummary) []model.ProjectSummary`: retain projects in `discoverable` and recompute `OpenCount` (status not in `resolved`, `closed`, `wontfix`, matching `Index.ListProjectSummaries`) and `TotalCount` from `permitted`.
      - `flowStats(project, window string) index.FlowStats`: initialize `WindowKey`/`WindowLabel`/`BucketUnit`/`CreatedBuckets`/`ClearedBuckets`/`BucketTimes` identically to `Index.FlowStatsForProjects` (`6h` = 12×30m `"30m"`, `24h` = 24×1h `"hr"` aligned to `now.UTC().Truncate(bucketDur).Add(bucketDur)`, `7d` = 7×24h `"day"` aligned to next UTC midnight). If `!ok`, explicit `project != ""` is outside `allowed`, or `project == ""` with `len(allowed) == 0`, return that zeroed `index.FlowStats` (identical to a nonexistent project, zero existence oracle). Otherwise scope `permitted` to `project` (or exclude `model.BoardTypeExternal` boards when `project == ""`) and compute `Total`, `Open`, `Triaged`, `InProgress`, `NeedsInfo`, `Resolved` (`resolved`/`upstreamed`), `Closed`, `Wontfix` (`wontfix`/`dismissed`), `InboxOpen`, `HighUrgent` (active `high`/`urgent`), `BugOpen` (active `kind == "bug"`), `CreatedInWindow`/`CreatedBuckets` (by `CreatedAt` in `[windowStart, windowEnd)`), `ClearedInWindow`/`ClearedBuckets` (by `UpdatedAt` in `[windowStart, windowEnd)` for `resolved`/`upstreamed`/`closed`), and `WaitingMost` (`index.ProjectWaitStat` for cross-project lowercased `project:<src>` reporters with `src != strings.ToLower(t.Project)` and `slices.Contains(allowed, src)`, keeping entries with `OpenWaiting > 0` sorted by `OpenWaiting DESC, Project ASC`, matching `Index.FlowStatsForProjects`).
      - `outgoingCounts() map[string][2]int`: over `permitted`, count tickets with lowercased `project:<src>` reporter (stripping optional `/agent`) where `src != strings.ToLower(t.Project)` and `slices.Contains(allowed, src)` (`[0]` open for `open`/`triaged`/`in_progress`/`needs_info`, `[1]` total).
      - `externalSummary() model.ExternalSummary`: `SourceCount` counts projects in `allowed` with `EffectiveType() == model.BoardTypeExternal` plus `1` when `model.InboxProject` is in `allowed` and has at least one ticket in `permitted`; `OpenCount` (excluding `upstreamed`, `resolved`, `dismissed`, `closed`, `wontfix`) and `TotalCount` sum permitted tickets in those external boards and `inbox`.
      - `surveys(statuses []string, limit int) []model.Ticket` & `activeSurveyCount() int`: derive from `permitted` non-external tickets with `len(tk.Targets) > 0` (filtering by `statuses` when non-empty, sorted by `UpdatedAt DESC, ID DESC` matching `Index.ListSurveysForProjects`, avoiding SQL `LIMIT 200` truncating before `allowsTicket`), compute `activeSurveyCount` counting non-draft tickets in active managed statuses (`open`/`triaged`/`in_progress`/`needs_info`, i.e., excluding `Draft`, `paused`, and `model.IsTerminalStatusForType(model.BoardTypeManaged, tk.Status)`), apply `limit` (defaulting to `200` when `limit <= 0`) only after filtering, and sanitize via `gate.sanitizeTicket(tk)`.
      - `outboxComments() ([]model.Comment, map[string]model.Ticket)` & `outboxCount() int`: fetch via `s.hub.ListOutboxCommentsForProjects("", allowed)` (when `ok && len(allowed) > 0`) and filter each comment by `gate.allowsTicket(parentTicket)` (caching `GetTicket` per `TicketID`), sanitizing comments via `gate.sanitizeComment(c)` and tickets via `gate.sanitizeTicket(tk)`.
      - `surveyFollowups(surveyID string) []model.Ticket`: call `s.hub.ListSurveyFollowupsForProjects(surveyID, allowed)` (when `ok && len(allowed) > 0`), filter via `gate.allowsTicket(fu)`, and sanitize via `gate.sanitizeTicket(fu)`.
      - `roadmapCount() int`: return `s.roadmapReadableCount(gate, discoverable)` (independent of `ActionTicketRead`).
- **Change:**
  - `internal/server/policy_api.go`:
    - Add `(g *readGate) discoverableProjects() []string` (sorted, non-nil, respecting `g.loadErr` and `g.bound`).
    - Tighten `(g *readGate) ticketIDReadable(id string) bool` so that it parses `_, prefix, _, perr := model.ParseTicketID(id)` and requires `perr == nil && g.prefixReadable(prefix)` alongside `GetTicket` succeeding and `g.allowsTicket(t)` (rejecting moved-from aliases whose old prefix belongs to an undiscoverable project, matching `handlePolicyExplain`).
  - `internal/server/web_aggregates.go`:
    - Add `webAggregates` and `(s *Server) newWebAggregates(gate *readGate) *webAggregates` implementing `projectSummaries`, `flowStats`, `outgoingCounts`, `externalSummary`, `surveys`, `activeSurveyCount`, `outboxComments`, `outboxCount`, `surveyFollowups`, and `roadmapCount`.
- **Tests first:** Write failing unit tests in `internal/server/policy_api_test.go` and `internal/server/web_aggregates_test.go` covering:
  1. `discoverableProjects()` (sorted non-nil, `loadErr` fail-closed, `bound` intersection, discoverable-but-not-ticket-readable project retained) and `ticketIDReadable()` rejecting moved-from aliases from undiscoverable projects while accepting readable canonical/slugged/alias IDs.
  2. Fast-path vs. conditional parity across all ticket aggregate helpers (`projectSummaries`, `flowStats`/`WaitingMost`, `outgoingCounts`, `externalSummary`, `surveys`/`activeSurveyCount`, `outboxComments`/`outboxCount`, plus `surveyFollowups`): covering uniform project rules, conditional `allow` where `allowsProjectRead` is false yet matching tickets are allowed, conditional `forbid` where `allowsProjectRead` is true yet matching tickets are forbidden (including local/human viewers with attribute rules), denied explicit `?project=`, denied target project in `outgoingCounts`/`WaitingMost`, and pre-limit survey filtering. Do not assert `roadmapCount` under conditional `ticket:read` rules.
  3. Separate `ActionRoadmapRead` test for `roadmapCount()` proving a discoverable project whose `ActionTicketRead` is denied or conditionally restricted still contributes its `ActionRoadmapRead`-permitted roadmap entries, while entries denied by `ActionRoadmapRead` or in undiscoverable projects are excluded.
- **Fences:** `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/server/web_aggregates.go`, `internal/server/web_aggregates_test.go`.
- **Criteria:**
  - **c1:** `discoverableProjects()`, moved-alias-safe `ticketIDReadable()`, and all `webAggregates` ticket-aggregate helpers match `internal/index` semantics field-for-field on both the fast path (`!hasConditional`) and conditional Go path (`hasConditional`), failing closed on error and neither dropping conditionally allowed tickets nor counting conditionally forbidden tickets.
  - **c2:** `webAggregates.roadmapCount()` evaluates `policy.ActionProjectDiscover` + per-entry `policy.ActionRoadmapRead` independently of `policy.ActionTicketRead`, with unit tests covering uniform, conditional `ticket:read` `allow`/`forbid`, and `ActionRoadmapRead` cases.

### Task tg-1d: Wire read and discovery policy into Board, Ticket Detail, and Roadmap Web UI handlers

- **After:** tg-1c
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 4 of 5 — Board, Ticket Detail, and Roadmap Web UI handlers):** Wire `tg-1c`'s `s.newWebAggregates(gate)` (`discoverable` / `allowed` / `hasConditional`) into `handleWebBoard` (`GET /{$}`), `handleWebTicket` (`GET /tickets/{id}`), and `handleWebRoadmap` (`GET /roadmap` and `GET /projects/{slug}/roadmap`) in `internal/server/server.go`. Keep `webVisibleProjects` temporarily until `tg-1e` switches the remaining handlers and deletes it.
- **Change:**
  - `GET /{$}` (`handleWebBoard` in `internal/server/server.go`):
    - Build `wa := s.newWebAggregates(gate)`.
    - Narrow main rows, `recentlyCleared`, and `filedByRows` via `wa.allowed` + per-ticket `gate.allowsTicket` (omitting premature SQL `Limit` when `wa.hasConditional` and slicing to the page cap `200`/`12` after `allowsTicket`) + `gate.sanitizeTicket`.
    - When `?project=<slug>` is outside `wa.discoverable` / `wa.allowed`, behave identically to a nonexistent project: empty rows, empty `filedByRows`, zeroed `FlowOverview` with empty `WaitingProjects`, and `s.hub.AllowedKinds("")` defaults (zero existence oracle).
    - Compute `FlowOverview` via `wa.flowStats(proj, window)`, `ActiveSurveys` strip via `wa.surveys([]string{"open", "triaged", "in_progress", "needs_info"}, 50)` (excluding drafts/paused/terminal) and `Sidebar.ActiveSurveyCount` via `wa.activeSurveyCount()`, `Sidebar.OutboxCount` via `wa.outboxCount()`, `ExternalSummary` via `wa.externalSummary()`, sidebar `OutgoingCounts` via `wa.outgoingCounts()`, and `Sidebar.RoadmapCount` via `wa.roadmapCount()`.
    - Filter sidebar `ListProjectSummaries` via `wa.projectSummaries(allSummaries)` (excluding `model.BoardTypeExternal`) and filter project dropdowns (`projects`) by `wa.discoverable`.
  - `GET /tickets/{id}` (`handleWebTicket` in `internal/server/server.go`):
    - Return uniform `404` when `!gate.ticketIDReadable(r.PathValue("id"))` (including out-of-scope, denied, or hidden-origin moved-from aliases).
    - Filter `DependsOnRefs`/`BlocksRefs`, `wa.surveyFollowups(t.ID)`, and `fromSurvey` (`t.Context["survey"]`) through `allowsTicket`/`ticketIDReadable`; sanitize `Ticket`, `fromSurvey`, and `followups` via `gate.sanitizeTicket` and rendered `comments` via `gate.sanitizeComment`.
    - Compute sidebar summaries via `wa.projectSummaries(allSummaries)`, `OutgoingCounts` via `wa.outgoingCounts()`, `ActiveSurveyCount` via `wa.activeSurveyCount()`, and `OutboxCount` via `wa.outboxCount()`, and filter `ghStatus.EnabledSidings` by `wa.discoverable`.
  - `GET /roadmap` and `GET /projects/{slug}/roadmap` (`handleWebRoadmap` in `internal/server/server.go`):
    - Switch project gating, sidebar summaries, and `Sidebar.RoadmapCount` from `webVisibleProjects` to `wa.discoverable`, `wa.projectSummaries(allSummaries)`, and `wa.roadmapCount()` so discoverable projects with `ActionRoadmapRead`-permitted entries are not hidden by `ActionTicketRead` denial or conditional `ticket:read` rules.
- **Tests first:** Write failing Web UI tests in `internal/server/server_test.go` and `internal/web/embed_test.go` covering:
  1. Signing into `POST /login` with a narrow scoped token (`tok-alpha`) and visiting `/`, `/tickets/{id}`, `/roadmap`, and `/projects/{slug}/roadmap` — proving zero elevation to `HumanPrincipal` and zero hidden-project leakage.
  2. `WebAuth.Enabled == false` with `TrustActorHeader == true` and `X-Scope-Project: alpha` (no `Authorization` header) — proving strict scoping to `alpha` across `/`, `/tickets/{id}`, and `/roadmap`.
  3. Normal local host use (`WebAuth.Enabled == false`, no `X-Scope-Project`) and host human session cookie retaining full Web UI access.
  4. Board `FlowOverview` / `WaitingProjects` / `?project=<denied>`, `filedByRows`, `OutgoingCounts` target-project filtering, `ActiveSurveys`, `ExternalSummary`, `ActiveSurveyCount`, `OutboxCount`, and conditional `ticket:read` (`allow` + `forbid`) aggregate accuracy on `/` (do not assert `RoadmapCount` under conditional `ticket:read`).
  5. Separate `ActionRoadmapRead` coverage for `Sidebar.RoadmapCount` on `/` and `/roadmap` / `/projects/{slug}/roadmap` when a discoverable project's `ActionTicketRead` is denied or conditionally restricted.
  6. `/tickets/{id}` filtering `followups`, `fromSurvey`, `DependsOnRefs`/`BlocksRefs`, sanitizing comments/tickets, filtering `GitHubStatus.EnabledSidings`, and returning uniform `404` on moved aliases from hidden projects.
- **Fences:** `internal/server/server.go`, `internal/server/server_test.go`, `internal/server/web_aggregates.go`, `internal/web/embed.go`, `internal/web/embed_test.go`.
- **Criteria:**
  - **c1:** `/`, `/tickets/{id}`, `/roadmap`, and `/projects/{slug}/roadmap` enforce `project:discover`, `ticket:read` (uniform and conditional), and `roadmap:read` (`Sidebar.RoadmapCount` and `/roadmap`) with zero existence oracles, zero hidden-reference leakage, and uniform `404` on denied tickets and moved-from aliases.
  - **c2:** Scoped `POST /login` cookies and trusted-proxy `X-Scope-Project` requests cannot expand scope or elevate to `HumanPrincipal`, while authorized local/human sessions retain full Web UI access (including projects with attribute-based rules).

### Task tg-1e: Wire read and discovery policy into Surveys, Outbox, Sidings, Feedback, and `/ui/events`, and retire `webVisibleProjects`

- **After:** tg-1d
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 5 of 5 — Surveys, Outbox, Sidings, Feedback, `/ui/events`, and `webVisibleProjects` cleanup):** Wire `tg-1c`'s `s.newWebAggregates(gate)` into `handleWebSurveys`, `handleWebOutbox`, `handleWebExternal`, `handleWebFeedback`, and `handleWebEvents` in `internal/server/server.go`, and delete the retired `(*Server).webVisibleProjects` helper from `internal/server/server.go` once zero callers remain. Note: the legacy `(*Server).outboxCount` and `(*Server).outboxCountFor` helpers in `internal/server/server.go` were already removed when the unified sidebar landed; do **not** remove `(*webAggregates).outboxCount()` in `internal/server/web_aggregates.go` (it is the new `tg-1c` aggregate helper used by `buildUnifiedSidebarFor`).
- **Change:**
  - `GET /surveys` (`handleWebSurveys` in `internal/server/server.go`):
    - Fetch surveys via `wa.surveys(nil, 200)` (which applies `allowsTicket` before counting/slicing and sanitizes `Targets`/`ExcludedTargets` via `gate.sanitizeTicket`) **before** computing `ActiveCount`, `PausedCount`, `CompletedCount`, and `AllCount`.
    - Build the sidebar via `s.buildUnifiedSidebarFor(r, "", gate, wa)` (preserving honest-absence availability flags while computing sidebar summaries via `wa.projectSummaries(allSummaries)` excluding `model.BoardTypeExternal`, `OutgoingCounts`, `ActiveSurveyCount`, `OutboxCount`, `RoadmapCount`, and `ExternalSummary` through `wa`).
  - `GET /outbox` (`handleWebOutbox` in `internal/server/server.go` & `internal/server/pr_actions.go`):
    - Fetch comments via `wa.outboxComments()` (sanitizing comments via `gate.sanitizeComment` and tickets via `gate.sanitizeTicket`).
    - Narrow Gate 1/3/5/6 `ListTickets` via `wa.allowed` (omitting premature SQL `Limit` when `wa.hasConditional`) + `gate.allowsTicket` + `gate.sanitizeTicket`.
    - Keep `openPRActionCardsChecked("")` filtered through `gate.ticketIDReadable(card.TicketID)` before computing `totalPending` and rendering `PRActions`, keep `ListPolicyProposals` filtered via `gate.proposalReadable(p.Project)`, and keep `bridgeOutboxVisible`.
    - Populate `summaryBySlug` from `wa.projectSummaries(allSummaries)` and build the sidebar via `s.buildUnifiedSidebarFor(r, "", gate, wa)` (preserving honest-absence availability flags).
  - `GET /sidings` and `GET /external` (`handleWebExternal` in `internal/server/server.go`):
    - Filter external project summaries (`sources`) and `MissingRepoSidings` via `wa.projectSummaries(allSummaries)` (which restricts to `wa.discoverable` and recomputes/zeroes `OpenCount`/`TotalCount`), narrow ticket list/search via `wa.allowed` + `gate.allowsTicket` (omitting premature SQL `Limit` when `wa.hasConditional`) + `gate.sanitizeTicket`, build the sidebar via `s.buildUnifiedSidebarFor(r, "", gate, wa)` (deriving `ExternalSummary`, `ActiveSurveyCount`, and availability flags from `extSidebar` / `wa`), filter `ghStatus.EnabledSidings` by `wa.discoverable`, and treat an unreadable `?source=<slug>` identically to a nonexistent siding (empty rows, no repo metadata or `FallbackIssueURL` leaked).
  - `GET /feedback` (`handleWebFeedback` in `internal/server/server.go`):
    - Build the sidebar via `s.buildUnifiedSidebarFor(r, "", gate, wa)` (computing sidebar summaries, `OutgoingCounts`, `ActiveSurveyCount`, `OutboxCount`, and `ExternalSummary` through `wa` with honest-absence availability flags), and filter `ghStatus.EnabledSidings` by `wa.discoverable`.
  - `GET /ui/events` (`handleWebEvents` in `internal/server/server.go`):
    - Derive caller context via `gate := s.newWebReadGateForRequest(r)`.
    - If `?ticket=<id>` is supplied and `!gate.ticketIDReadable(tid)`, suppress events without leaking existence (keep the SSE stream open with heartbeats but deliver zero `change` events).
    - On every live event, re-evaluate with a fresh `live := s.newWebReadGateForRequest(r)` and `s.eventReadable(live, ev)` (plus `live.ticketIDReadable(tid)` when `?ticket=<id>` is set) for mid-stream revocation before emitting `change` (`type`, `ticket_id`, `display_id`).
  - Switch `(*Server).buildUnifiedSidebar` to delegate to `(*Server).buildUnifiedSidebarFor` (keeping existing callers in `internal/server/server_test.go` working) and delete the retired `(*Server).webVisibleProjects` helper from `internal/server/server.go`. Keep `(*webAggregates).outboxCount()` in `internal/server/web_aggregates.go` intact.
- **Tests first:** Write failing Web UI and SSE tests in `internal/server/server_test.go`, `internal/server/pr_actions_test.go`, and `internal/web/sse_test.go` covering:
  1. Signing into `POST /login` with a narrow scoped token (`tok-alpha`) and `!WebAuth.Enabled && TrustActorHeader` with `X-Scope-Project: alpha` across `/surveys`, `/outbox`, `/sidings`, `/external`, `/feedback`, and `/ui/events`.
  2. `/surveys` pre-count filtering (`ActiveCount`/`PausedCount`/`CompletedCount`/`AllCount`) under both uniform and conditional `ticket:read` rules, and sanitized survey targets.
  3. `/outbox` comment, gate-ticket, PR action card, proposal, and `TotalPending` isolation under both uniform and conditional `ticket:read` rules.
  4. `/sidings` and `/external` source list, `MissingRepoSidings`, `GitHubStatus.EnabledSidings`, `?source=<denied>` (zero repo metadata leaked), and `ExternalSummary` isolation; `/feedback` sidebar, `GitHubStatus.EnabledSidings`, and `ExternalSummary` isolation.
  5. `/ui/events` filtering (`ticket_id`/`display_id` never leaked for denied projects; `?ticket=<denied>` suppressed) and mid-stream revocation when policy tightens while the stream is open.
- **Fences:** `internal/server/server.go`, `internal/server/server_test.go`, `internal/server/pr_actions.go`, `internal/server/pr_actions_test.go`, `internal/web/sse_test.go`.
- **Criteria:**
  - **c1:** `/surveys`, `/outbox` (including PR action cards and `TotalPending`), `/sidings`, `/external`, `/feedback`, and `/ui/events` agree with policy read/discovery decisions under both uniform and conditional `ticket:read` rules and never reveal restricted projects, sidings, identifiers, or counts; `(*Server).webVisibleProjects` is removed from `internal/server/server.go` with zero remaining callers (while preserving `(*webAggregates).outboxCount()` in `internal/server/web_aggregates.go`).
  - **c2:** Scoped `POST /login` cookies and trusted-proxy `X-Scope-Project` requests cannot expand scope across the remaining Web UI pages or `/ui/events`, and mid-stream `/ui/events` policy revocation stops delivery without reconnect.

### Task tg-2: Preserve independently approved project and role pairs

- **After:** tg-1e
- **Seat:** build
- **Waits on questions:** none
- **Designer decisions (owner may overturn; see [D-PE7](policy-and-external-lifecycle.md#approved-project-role-bindings)):**
  - **Role vocabulary:** Three canonical roles in `internal/model/model.go`: `RoleViewer = "viewer"`, `RoleReporter = "reporter"`, `RoleMaintainer = "maintainer"`. Unknown or empty roles fail closed with no silent fallback. No role grants human-only authority (`IsHuman` remains `false` for all tokens) or `bridge:sync`.
  - **Additive `ticket:comment` action:** Add `policy.ActionTicketComment = "ticket:comment"` (normalizing `"comment"` and `"ticket:comment"` in `NormalizeAction`) so `reporter` can comment on tickets in bound projects without receiving `ticket:update`; legacy non-binding authenticated principals keep default `EffectAllow` for `ticket:comment`.
  - **Declarative config, approval, and two-phase rollout:** Approved `(project, role)` pairs are configured on `tokens:` entries in host-only `config.yaml` (`0600`) via an additive `bindings:` list (`[]model.ProjectBinding` with `yaml:"project"` and `yaml:"role"`). Day 1 approval uses direct host-operator edits to `config.yaml` or human-approved `/outbox` `PolicyProposal`s (never self-applied, no new launcher wire contract, no authority inferred from Git, working directories, or `X-Actor`). Legacy `project`/`projects` tokens without `bindings:` behave unchanged. If a `TokenEntry` sets both legacy `project`/`projects` and `bindings:`, the `tg-2` daemon applies the legacy list strictly as a narrowing project cap (retaining only bindings whose `project` is in the legacy list and rejecting an empty intersection in `ValidateTokens()`). **Two-phase rollout rule:** because pre-`tg-2` daemons silently ignore unknown `bindings:` fields under `yaml.Unmarshal` (decoding `bindings:`-only tokens as unscoped and ignoring `viewer`/`reporter` caps on combined entries), deploy the `tg-2`+ daemon first with `config.yaml` free of `bindings:`, enable `bindings:` only after pre-`tg-2` rollback is retired, and remove/revoke all `bindings:` entries before any emergency rollback to pre-`tg-2`; document this rule in `docs/reference/policy-bindings.md`.
  - **Stable participant identity (no first-project identity):** Tokens carrying `bindings:` derive `Kind: policy.PrincipalParticipant` (`"participant"`) and `ID: "participant:" + tok.Name` (preserving `jail:<jail>`, `poller:<name>`, and `bridge:<name>` when `tok.Jail`/`tok.Kind` explicitly sets those kinds). `ValidateTokens()` requires a non-empty token `Name` whenever `bindings:` is configured.
  - **Independent per-pair evaluation & combination:** For principals with `len(Bindings) > 0`, `Engine.Evaluate` canonicalizes and deduplicates `Bindings` sorted by `(Project ASC, Role ASC)` (narrowing to `ScopeProject` when set) and evaluates each pair `(b.Project, b.Role)` independently:
    - Direct grants apply only when `res.Project == b.Project`:
      - `viewer`: `project:discover`, `ticket:read`, `doc:read`, `roadmap:read`.
      - `reporter`: `viewer` actions + `ticket:file`, `ticket:comment`, `policy:propose`.
      - `maintainer`: `reporter` actions + `ticket:update`, `ticket:move`, `roadmap:sync`, `doc:sync`, `gate:triage`, `gate:publish`, and built-in gate checks (`gate:admit`, `gate:build`, `gate:reply`, `gate:close_external`, `gate:pr_*`, preserving all `require_human`/trust/kind rules).
    - Missing permission on one pair produces neither grant nor veto.
    - Cross-project disclosure (`res.Project != b.Project` for `project:discover`, `ticket:read`, `doc:read`, `roadmap:read`) evaluates each pair's project boundary independently against `targetBound` and `res.Visibility` (`peers`/`public` only; non-bound `private`/omitted targets fail closed via `default:visibility-private` even if a compartment allow rule matched).
    - Explicit `PolicyRule`/`FilingRule` selectors gain additive `binding:<project>:<role>` (matches only when `b.Project == <project>`, `b.Role == <role>`, **and** `res.Project == b.Project`) and `role:<role>` (matches only when `b.Role == <role>` **and** `res.Project == b.Project`), ensuring neither selector can ever apply one project's role to a different target project.
    - Strict final precedence: explicit `deny`/`forbid` (and built-in gate denials) > fail-closed non-bound private disclosure > `require_human` > combined grants (`allow`) > default-deny missing grant (`Origin: "default"`, distinct from explicit prohibition).
- **Change:**
  - `internal/model/model.go`:
    - Add role constants `RoleViewer`, `RoleReporter`, `RoleMaintainer`, struct `ProjectBinding{Project, Role}` (`yaml:"project" json:"project"`, `yaml:"role" json:"role"`), `(b ProjectBinding) Key() string` (`"<project>:<role>"`), `NormalizeBindingRole(raw string) (string, bool)`, and `NormalizeProjectBindings(in []ProjectBinding) ([]ProjectBinding, error)` (validating slugs via `ValidateProjectSlug` and roles via `NormalizeBindingRole`, deduplicating, and sorting by `(Project ASC, Role ASC)`).
  - `internal/config/config.go`:
    - Add `Bindings []model.ProjectBinding` (`yaml:"bindings,omitempty"`) to `TokenEntry` and `Bindings []model.ProjectBinding` to `ResolvedToken`.
    - Update `TokenEntry.Scoped()`, `TokenEntry.BoundProjects()`, `TokenEntry.NormalizedBindings()`, `Config.ValidateTokens()`, and `Config.ResolveTokenScopes()` so bindings are validated (requiring non-empty `Name`, valid project slugs + `allow_projects` membership, and valid canonical roles), narrowed by legacy `project`/`projects` if both are present (rejecting empty intersection), sorted canonically, and projected into `ResolvedToken.Projects` (unique sorted slugs) alongside `ResolvedToken.Bindings`. Keep legacy tokens without `bindings:` unchanged.
  - `internal/policy/policy.go`:
    - Add `PrincipalParticipant PrincipalKind = "participant"`, `ActionTicketComment = "ticket:comment"` (updating `NormalizeAction` for `"comment"`/`"ticket:comment"`), `Principal.Bindings []model.ProjectBinding` (`json:"bindings,omitempty"`), `RuleMatch.Binding string` (`json:"binding,omitempty"`), `Decision.Participant string` (`json:"participant,omitempty"`), and `Decision.RelevantBinding *model.ProjectBinding` (`json:"relevant_binding,omitempty"`).
    - Update `PrincipalFromToken` to populate canonical `Bindings` and sorted `Projects`, narrow active `Bindings` by `trustedScopeProject` when set, and assign `Kind: PrincipalParticipant`, `ID: "participant:" + name` (unless explicit `poller`/`bridge`/`jail` kind) so bindings tokens never use first-project identity (`bound[0]`).
    - Implement independent per-pair evaluation in `Engine.Evaluate` for principals with `Bindings`, populate `Decision.Participant` (`req.Principal.ID`), `Decision.RelevantBinding`, and `RuleMatch.Binding` deterministically, add target-scoped `binding:<project>:<role>` and `role:<role>` matching in `principalSelectorMatchesWithBoundaries`, and update `Engine.RulesForPrincipal` / `ruleVisibleToPrincipal` to filter rules accurately per binding without leaking other participants' or hidden projects' rules. Preserve existing behavior for legacy non-binding principals.
  - `internal/server/policy_api.go` & `internal/server/server.go`:
    - Carry resolved `Bindings` and `TokenName` in `tokenScope` (`requireAuth` / `enforceTokenScope`). For bindings tokens, accept `X-Actor` matching `participant:<name>` (or `jail:<jail>`) as well as bound `project:<slug>[/...]` actors, and when `X-Actor` is omitted synthesize the authoritative participant ID rather than `project:<bound[0]>/agent`. Never use `X-Actor` to choose or widen authorization.
    - Ensure `tokenReadContext` derives canonical sorted bounds and passes `tok.Bindings` through `PrincipalFromToken` (narrowed by trusted `X-Scope-Project`, failing closed to `AnonymousPrincipal(), []string{}` if out of bounds).
    - Add `enforceActionPolicy(w, r, action, res) (policy.Decision, bool)` in `internal/server/policy_api.go` and invoke it on write handlers (`handleCreateTicket` -> `ticket:file`, `handleAddComment` -> `ticket:comment`, `handleUpdateTicket` / `handleUpdateComment` / `handleAdoptProject` / `handleUpdateProject` -> `ticket:update`, `handleMoveTicket` -> `ticket:move` on both source and destination projects; only after resolving non-empty target project so missing tickets still return `404`). Return `403` (`human_approval_required` or `policy_denied`) on denial with clear rationale.
    - Attach a request-scoped audit slot in `loggingMiddleware` so structured request logs record authoritative `participant` (`Principal.ID`) and, when a policy decision applies, `binding` (`RelevantBinding.Key()`) separately from informational `actor` (`X-Actor`).
  - `internal/cli/policy.go`:
    - Update `cmdPolicyExplain` and `cmdPolicyRules` text output to display `bindings` on `Principal`, `participant` and `binding` (`RelevantBinding`) on `Decision`, and `[binding=...]` on `MatchedRules` (JSON payloads automatically include the new fields via `policy.Principal` and `policy.Decision`).
  - `docs/reference/policy-bindings.md`:
    - Document approved `(project, role)` bindings configuration in `config.yaml`, the `viewer` / `reporter` / `maintainer` permission matrix, interaction with legacy `project`/`projects` (including the two-phase rollout rule requiring `tg-2`+ daemon deployment before enabling `bindings:` and removal/revocation of all `bindings:` tokens before any pre-`tg-2` rollback), target-scoped `binding:`/`role:` rule selectors, approval workflow via host edits and `/outbox` proposals, and `flapboard policy explain` / audit output examples.
- **Tests first:** Write failing tests across `internal/model/model_test.go`, `internal/config/config_test.go`, `internal/policy/policy_test.go`, `internal/server/policy_api_test.go`, `internal/server/server_test.go`, and `internal/cli/policy_test.go` covering:
  1. Role/binding normalization and validation (valid canonical roles, unknown role rejected fail-closed, duplicate deduplication, canonical sorting, empty token name rejected when `bindings` is set, legacy `project`/`projects` narrowing cap + disjoint rejection).
  2. Reversing binding order (`[(alpha, maintainer), (beta, reporter)]` vs `[(beta, reporter), (alpha, maintainer)]`) producing identical `Principal.ID` (`participant:<name>`), `Principal.Bindings`, `Decision`, `RelevantBinding`, and `MatchedRules`.
  3. Mixing `maintainer` on `alpha` and `reporter` on `beta` (proving `ticket:update`/`ticket:move`/`roadmap:sync` allowed on `alpha` via `alpha:maintainer`, `ticket:file`/`ticket:comment`/`ticket:read` allowed on `beta` via `beta:reporter`, and `ticket:update`/`ticket:move`/`roadmap:sync` denied on `beta` — never combining `alpha`'s `maintainer` with `beta`, including when an explicit `allow` rule on `beta` selects `binding:alpha:maintainer` or `role:maintainer`).
  4. Removing one pair (`(beta, reporter)`, leaving only `(alpha, maintainer)`): revokes all direct binding grants on `beta` (`ticket:file`, `ticket:comment`, `policy:propose`, and `project:discover`/`ticket:read` when `beta` has `private`/default visibility, plus HTTP token-scoped reads since `beta` is no longer in `BoundProjects()`) while preserving `alpha:maintainer` on `alpha`; separately, in direct `Engine.Evaluate`, verify that when unbound `beta` shares a compartment with `alpha` and has `peers` or `public` visibility, `alpha` still grants only same-compartment read/discover on `beta` (never `ticket:file`/`ticket:comment`/`ticket:update` and never `private` reads). Also verify combining two pairs on the same project (`(alpha, viewer)` + `(alpha, maintainer)`) proves missing grant on `viewer` does not veto `maintainer`.
  5. Explicit prohibition (`forbid` rule, `Origin: "config.yaml"` / `"project.yaml:..."`) vs missing grant (`Origin: "default"`), human-only actions (`policy:approve`, `github:enable`, `github:upstream`, `gate:reply` -> `require_human`, `Allowed: false`), cross-project disclosure independence (non-bound private target denied; asymmetric compartment direction), and trusted `X-Scope-Project` narrowing.
  6. Legacy `project`/`projects` tokens (single- and multi-project, `allow_cross_project_file`) retaining existing behavior unchanged.
  7. HTTP API enforcement (`POST /v1/tickets`, `POST /v1/tickets/{id}/comments`, `PATCH /v1/tickets/{id}`, `POST /v1/tickets/{id}/move`), `X-Actor` spoofing rejected/ignored for authority, audit log recording authoritative `participant` and `binding`, and `GET /v1/policy/explain` / `flapboard policy explain` reporting `participant` and `relevant_binding` (never `bound[0]` or `X-Actor`).
- **Fences:** `internal/config/config.go`, `internal/config/config_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/cli/policy.go`, `internal/cli/policy_test.go`, `internal/model/model.go`, `internal/model/model_test.go`, `docs/reference/policy-bindings.md`.
- **Criteria:**
  - **c1:** Authorization is independent of ordering and never combines one project's role with another project. Explicit restrictions and legacy scopes remain effective.
  - **c2:** Audit and explanation identify the participant and relevant binding, not the first project or an actor assertion.

### Task tg-3: Apply configurable action defaults to external contributions

- **After:** tg-2
- **Seat:** build
- **Waits on questions:** none
- **Designer decisions (owner may overturn; see [D-PE8](policy-and-external-lifecycle.md#action-default-settings-and-defect-verification)):** That section is the spec. It settles the three gaps the first build attempt reported:
  - **Consideration needs no new lifecycle state.** The existing `inbound_received → triaging` path is taken when `gate:admit` allows, and `→ quarantined` stays for configured holds. The `.sm` change is rationale text only.
  - **Defect evidence lives in a hub-recorded record.** It is a `defect-verification.md` sidecar in the ticket directory, read from the canonical store. Older binaries never read or rewrite it, so it survives rollback. Only tokens the operator marks `defect_verifier: true` may write it. A write is refused when the contribution author is unknown or is listed in that token's `external_identities`.
  - **The configuration keys are named.** They are `consider`, `repair` and `design`. The hub sets them under `policy.external_defaults` in `config.yaml`. A project sets them in its `<store>/<slug>/external-defaults.yaml` sidecar, never in `project.yaml`, which older binaries re-marshal.
- **Change:**
  - `internal/model/model.go`: Add `ExternalActionDefaults{Consider, Repair, Design}` (`yaml`/`json` `consider`, `repair`, `design`, all `omitempty`) and `PolicyConfig.ExternalDefaults *ExternalActionDefaults` (`external_defaults,omitempty`). Add value constants with their defaults: `allow`/`hold`, `verified`/`label`/`ask`, `ask`/`allow`. Add `Project.ExternalDefaults *ExternalActionDefaults` and `Project.ExternalDefaultsErr string`, both tagged `yaml:"-" json:"-"`. Add `DefectVerification{ExpectedBehavior, Reproduction, VerifiedBy, VerifiedAt}` (`yaml`/`json` `expected_behavior`, `reproduction`, `verified_by`, `verified_at`). Do not add a field to `model.Ticket`.
  - `internal/store/store.go`: Add `GetDefectVerification`, `SetDefectVerification` and `ClearDefectVerification` for `<ticket-dir>/defect-verification.md`. Writes take the store mutex and use `writeFileAtomic`, and clearing removes the file. An absent file returns `nil`, and a malformed file returns an error. `readTicketDir` and `marshalTicketMarkdown` stay unchanged. `readProjectYAML` also reads `<store>/<slug>/external-defaults.yaml` into `Project.ExternalDefaults`. A malformed sidecar sets `ExternalDefaultsErr` and never fails the project read. `UpdateProject` never writes the sidecar.
  - `internal/config/config.go`:
    - Reject unknown `policy.external_defaults` values when loading `config.yaml`.
    - Add `TokenEntry.DefectVerifier bool` (`yaml:"defect_verifier,omitempty"`) and `TokenEntry.ExternalIdentities []string` (`yaml:"external_identities,omitempty"`), and carry both onto `ResolvedToken`.
    - Validate that each identity is lowercased `<adapter>:<login>`.
  - `internal/policy/policy.go`:
    - Add `ActionGateDesign = "gate:design"` (with `"design"` in `NormalizeAction`) and `Resource.DefectVerified`.
    - Resolve each setting in the order project sidecar (`Origin` `external-defaults.yaml:<slug>`), hub, default.
    - An invalid sidecar value yields `invalid-setting:external_defaults.<key>`, and a set `ExternalDefaultsErr` yields `invalid-setting:external-defaults.yaml`.
    - A non-nil `proj.Policy.ExternalDefaults` (the keys misplaced in `project.yaml`) yields `invalid-setting:project.yaml:external_defaults`.
    - All three cases return `require_human`.
    - Implement the `gate:admit`, `gate:build` and `gate:design` built-ins with the rule IDs and effects in the spec table.
    - Add `gate:design` to the `maintainer` grants in `roleAllowsAction`.
    - Extend `EffectiveDefaults` and the `RulesForPrincipal` setting rows.
    - Leave the publication and `gate:pr_*` built-ins unchanged.
  - `internal/hub/external.go`:
    - Intake admits on an `allow` decision (`admitted`, keeping `trust: untrusted`) and quarantines otherwise.
    - The quarantine refresh path and `PromoteQuarantinedTrustedTickets` promote only on a `trusted-author:` winning rule.
    - Add `RecordDefectVerification`, `ClearDefectVerification` and `DefectVerification`. They write and read the sidecar through the store before emitting `ticket.defect_verified` and `ticket.defect_verification_cleared`. They apply the spec's independence checks in order: refused principal kinds, then a token without `defect_verifier`, then a missing contribution author key (only GitHub tickets have one, `github:<context.author>`; `reporter` is never used), then an author key listed in `external_identities`. Sync refresh, comment import and bridge apply never touch the sidecar.
  - `internal/server/policy_api.go`:
    - Add the `POST` and `DELETE /v1/tickets/{id}/defect-verification` handler. It uses bearer auth and checks token scope plus `enforceActionPolicy(gate:triage)`, sets `verified_by` from `principalFromRequest`, and passes the matched `config.ResolvedToken` to the hub. Refusals return `409 verification_not_independent`, except a missing `defect_verifier`, which returns `403 policy_denied`.
    - Explain fills `defect_verified` from the canonical record when `ticket` is given, and from the query only otherwise.
  - `internal/server/server.go`: Register the two routes and nothing else.
  - `internal/cli/policy.go`: Add `flapboard policy verify-defect <ticket> --expected <text> --reproduction <text> [--clear] [--json]`. Show `defect_verified` in `policy explain` output and `external_defaults` in `policy rules` output.
  - `docs/design/external-lifecycle.sm`: Rewrite the rationale text only, for the machine, `quarantined`, `ingest`, `admit` and `inbound`. Then run `statemap check docs/design/external-lifecycle.sm` and `statemap gen --go --check --out internal/lifecycle/lifecycle.go docs/design/external-lifecycle.sm`. Regenerate `internal/lifecycle/lifecycle.go` only if the check reports drift. Do not add or change states, events, transitions, guards or `IngestInput` fields.
  - `docs/reference/policy-action-defaults.md`: Document the settings table, rule IDs, the verification command and route, and the upgrade and rollback notes from the spec.
  - Not in this task: wiring `triage_complete` into the hub, a separate design-approval card, and Web UI display of the record. The hub executes no repository work.
- **Tests first:** Compare a bug label alone, an independently verified regression, ambiguous behavior, feature assessment, proposed design, roadmap edit, publication and project overrides against identical untrusted input. Concretely:
  1. On identical untrusted GitHub input, `gate:admit` allows by default and an intake test shows the result is `admitted` with no `/outbox` card and visible to `watch --for`. Under `consider: hold`, an explicit admit `PolicyRule`, or an explicit `lifecycle_state`, the item is `quarantined`.
  2. An existing `quarantined` ticket stays held after refresh under `consider: allow`, and is promoted once its author is added to `trusted_authors`.
  3. A `bug` with no record gets `gate:build` `deny` (`default:gate3-unverified`, with a remedy), as does ambiguous behavior with no record. After `verify-defect` by a `defect_verifier` token, it gets `allow` (`verified-defect:bug`).
     - A `poller` or `bridge` token gets `409`, and a token without `defect_verifier` gets `403`.
     - A verifier token whose `external_identities` contains `github:<context.author>` gets `409`, even though its principal differs from the ticket `reporter` (the sync actor).
     - An untrusted ticket with no author key gets `409`. Cover a GitHub ticket with an empty `context.author`, and a cross-trust bridge ticket admitted by a human whose `reporter` is `bridge:<name>` and whose payload carried a `Reporter`.
     - Neither sync nor import ever creates the record.
     - `repair: label` restores kind-only `allow`, and `repair: ask` yields `require_human`.
  4. A `feature` gets `gate:triage` `allow` (read-only assessment), and `gate:build` and `gate:design` `require_human` (the design case covers both a proposed design and a roadmap edit). A verified record does not change `gate:design`.
  5. The decisions for `gate:publish`, `gate:reply` and `gate:close_external` are identical with and without admission and verification.
  6. A project value overrides a hub value, which overrides the default, each reporting the right `Origin`. An unknown `config.yaml` value fails to load. An unknown or malformed sidecar value, or a `policy.external_defaults` map placed in `project.yaml`, yields `invalid-setting:…` `require_human`, and the malformed case still lists the project.

     An `UpdateProject` metadata write leaves `external-defaults.yaml` byte-identical and writes no `external_defaults` into `project.yaml`. A `config.yaml` `github_upstream` edit (`editGitHubUpstream`) keeps `policy.external_defaults`, `defect_verifier` and `external_identities`.
  7. `flapboard policy explain --ticket` and `GET /v1/policy/explain` agree with intake and with the recorded verification. The query `defect_verified` is ignored when `ticket` is given.
  8. The record survives ticket update, comment, lifecycle transition, external refresh, move, slug rename and `reindex`. A `ticket.md` rewritten through the pre-tg-3 `model.Ticket` shape (simulated by writing the ticket with `marshalTicketMarkdown` alone) leaves `defect-verification.md` byte-identical.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/store/store.go`, `internal/store/store_test.go`, `internal/hub/external.go`, `internal/hub/external_test.go`, `internal/hub/outbox_gates.go`, `internal/server/server.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/server/outbox_gates.go`, `internal/server/outbox_gates_test.go`, `internal/cli/policy.go`, `internal/cli/policy_test.go`, `internal/lifecycle/lifecycle.go`, `internal/lifecycle/lifecycle_test.go`, `docs/design/external-lifecycle.sm`, `docs/reference/policy-action-defaults.md`.
- **Criteria:**
  - **c1:** Consideration is allowed without routine admission; only verified defects default to scoped repair and tests. Features require human judgment before design or writes. Each publication action remains independent.
  - **c2:** Hub and project overrides can change defaults without code changes. Explain and actual outcomes agree. Legacy holds and existing human-only safeguards work.

### Task tg-4: Record attributable ticket and comment trust changes

- **After:** tg-3
- **Seat:** build
- **Waits on questions:** none
- **Change:** Add durable per-item trust history and policy-checked changes for authorized users, agents and named rules. Keep provenance independent. Emit filtered events and expose history through existing ticket surfaces. Preserve old writers or explicitly gate new metadata until compatible.
- **Tests first:** Cover a bot rule, unrelated commenter, concurrent edits, replay, reindex and unauthorized changes.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/store/store.go`, `internal/store/store_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/ticket.html`, `docs/reference/ticket-trust.md`.
- **Criteria:**
  - **c1:** Prior and new trust, authenticated actor or rule, reason, time and source survive reindex. A reply, admission or fix never silently promotes trust.
  - **c2:** Changes notify only eligible subscribers and do not transfer authority to other contributions.

### Task tg-5: Serve independent charters and approved roadmap versions

- **After:** tg-2, item-scoped-docs-and-roadmaps-dr-4
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 1 of 7 — types, `sharing.yaml` loading and canonical record files):** Build only the Change below. It adds the model types, the read-only `sharing.yaml` loader and the store files that later parts call; it changes no route, served response, policy decision, Web page or CLI verb. Parts `tg-5b` (policy helpers), `tg-5c` (charter), `tg-5d` (sync provenance and owner audience-version API), `tg-5e` (audience view on API, search and events), `tg-5f` (Web page and approval) and `tg-5g` (CLI verbs and guide) build the rest. The whole feature is specified in [Charters, repositories and approved audience versions](scoped-docs-and-roadmaps.md#charters-repositories-and-approved-audience-versions) ([D8](scoped-docs-and-roadmaps.md#9-decision-ledger)); every part builds that mechanism as amended there by this split's three designer decisions (the charter hash framing, the charter publish refusals and raw-value `source_repo` presence; see the status note).
- **Designer decisions (owner may overturn):** That subsection settles the six gaps the first build attempt reported. Each part below names the gaps it builds:
  1. **Schema:** keys `repositories`, `roadmap_source`, `charter` (`visibility`, `audience`) and ordered `roadmap_audiences` (`name`, `principals`, `maintainer_updates`) in a separate `<store>/<project>/sharing.yaml` that only the hub administrator edits and no binary writes, so `MarkdownStore.UpdateProject` (which re-marshals `project.yaml`) and older binaries after a rollback cannot erase them; a missing file means today's behavior and an unparseable one fails closed to public-only views for non-owners; additive `source_repo` / `source_revision` on `model.RoadmapSnapshot`, excluded from `content_hash`, with `409 roadmap_source_mismatch` only when a sync sends a non-empty `source_repo` that does not match an effective source; syncs without `source_repo` are accepted as today. `charter.audience` holds audience tags; `roadmap_audiences[].principals` holds policy principal selectors. *(Part 1 types and loader; `tg-5d` sync check.)*
  2. **Storage:** `<store>/<project>/snapshots/charter.json`, `snapshots/roadmap.verification.json`, and per audience `snapshots/audiences/<name>/{pending,approved,verification,review}.json`, each written atomically and never rewriting another; an audience `verification.json` carries the caller-supplied `content_hash` of the approved version it checked, is written only while that hash is still the approved one (`409 stale_version` otherwise), and is read as unrecorded once a different version is approved; no SQLite schema change. *(Part 1.)*
  3. **Audience and view selection:** audiences match with the existing policy principal selectors through one exported `internal/policy` helper; owner principals get the source view, the first matching audience gets public source entries plus its servable approved version, and everyone else keeps today's per-entry view. *(`tg-5b` helper; `tg-5e` selection.)*
  4. **Approval:** host-admin human only, via `POST /ui/roadmap/{slug}/versions/{audience}/approve` (`requireHumanApproval` + CSRF, `409 stale_version` on a changed hash); `maintainer_updates: true` is the administrator's standing authorization. *(`tg-5f`.)*
  5. **Disallowed fallback:** never `peers`/`private` source entries, another audience's version, pending content, or a version whose own verification failed; `readGate.allowsTicket` denies non-public `kind: roadmap` tickets to audience-matched principals so search, counts and links follow, and `Server.eventReadable` withholds whole roadmap-bearing events (roadmap kind, `roadmap.*` type or a `SourceRef`) from them unless the ticket loads, is allowed, and every carried source key resolves to a public entry — closing its project-level fallback for tickets that no longer load. *(`tg-5e`.)*
  6. **Routes and CLI:** the tables in that subsection; the versions listing, publish and verification routes need the owner-principal check (`policy.IsOwnerPrincipal`, built on `isHubLevelPrincipal` and `principalOwnsProject` with `ScopeProject` taking precedence over `Projects`) in addition to `authorizeSync`, so a policy grant of `roadmap:sync` alone never exposes audience records; including `charter:read` (`policy.ActionCharterRead`) with no discovery prerequisite, and new top-level `charter` and `roadmap-version` verbs; `flapboard roadmap` dispatch is unchanged apart from optional `sync --repo/--revision` flags, so `help`, `-h` and `--help` still print usage, `sync` still syncs, and every other first argument, including `version` and `verify`, is still listed as a project slug. *(`tg-5b`, `tg-5c`, `tg-5d`, `tg-5g`.)*
- **Part 1 designer decisions (owner may overturn):**
  - **Location.** The types live in `internal/model` and the loader in `internal/store/sharing.go`. No `sharing.yaml` type, parser or resolver goes in `internal/config`, which holds hub `config.yaml` only.
  - **Repository normalization.** `model.NormalizeRepoRef(raw)` returns `model.NormalizeGitHubRepo(raw)` when that is non-empty. Otherwise it returns the trimmed, lowercased value with any trailing `/` and `.git` removed, so a non-GitHub repository still takes part in matching ("normalized with `model.NormalizeGitHubRepo` where it applies"). An empty or all-space value returns `""`. Effective repositories, `roadmap_source` and a sync's `source_repo` all use this one function.
  - **The roadmap source is resolved in four ordered steps.** These are the only steps, and the resolver must keep "omitted" and "invalid" apart. A resolver that only normalizes `roadmap_source` and falls through to `repo` when the result is empty is wrong: `roadmap_source: not-a-repo` with `repo: owner/repo` would then resolve to `owner/repo`.
    1. Let `src = strings.TrimSpace(roadmap_source)`. If `src` is non-empty, the value is *set*. When `NormalizeRepoRef(src)` is one of the effective repositories, return it. Otherwise return no source with `invalid = true`, whatever `repo` or `repositories` hold. The step never falls through.
    2. Otherwise, if `NormalizeRepoRef(repo)` is non-empty, return it.
    3. Otherwise, if there is exactly one effective repository, return it.
    4. Otherwise return no source with `invalid = false`.
  - **Charter hash.** `content_hash` is `"sha256:" + hex(sha256(title + "\x00" + body))`: lowercase hex over the UTF-8 title, one NUL byte, then the UTF-8 body. This is the algorithm the governing design states in [Charters, repositories and approved audience versions](scoped-docs-and-roadmaps.md#charters-repositories-and-approved-audience-versions), subsection 2. The framing is unambiguous only because a title never contains NUL: the first NUL byte in the hashed input always ends the title, so no title/body boundary shift (title `ab` with body `c` against title `a` with body `bc`, or title `a` with body `b\x00c` against title `a\x00b` with body `c`) can collide into a false no-op. JSON lets a client send an escaped `\u0000`, so the guarantee is enforced, not assumed: add `(Charter).Validate() error`, which returns the new `model.ErrCharterTitleNUL` when `strings.ContainsRune(Title, 0)`. The body may contain NUL. `tg-5c` calls `Validate` before hashing or writing. Part 1 test 5 pins the pairs and the refusal.
  - **`maintainer_updates` publish removes `pending.json`.** After writing `approved.json`, such a publish removes any `pending.json`, as approval does. A stale pending version can then never be approved over newer approved content.
- **Change:**
  - `internal/model/model.go`:
    - Add `SourceRepo string` (`json:"source_repo,omitempty"`) and `SourceRevision string` (`json:"source_revision,omitempty"`) to `RoadmapSnapshot`.
    - Add `NormalizeRepoRef(raw string) string` as decided above.
    - Add `SharingConfig{Repositories []string; RoadmapSource string; Charter *SharingCharter; RoadmapAudiences []RoadmapAudience}`, `SharingCharter{Visibility string; Audience []string}` and `RoadmapAudience{Name string; Principals []string; MaintainerUpdates bool}`. Their `yaml` and `json` tags are `repositories`, `roadmap_source`, `charter`, `roadmap_audiences`, `visibility`, `audience`, `name`, `principals` and `maintainer_updates`, all `omitempty` except `name`.
    - Add these methods. All are pure and safe on a `nil` receiver:
      - `(*SharingConfig).EffectiveRepositories(repo string) []string`: `repo` first, then `repositories`, each passed through `NormalizeRepoRef`, dropping empty values and duplicates in order.
      - `(*SharingConfig).EffectiveRoadmapSource(repo string) (source string, invalid bool)`: the four steps above.
      - `(*SharingConfig).AudienceErrors() []string`: names that fail `ValidAudienceName`, duplicate names and entries with empty `principals`, one message each.
    - Add `ValidAudienceName(name string) bool`, matching `^[a-z0-9][a-z0-9_-]*$`.
    - Add the record types with the design's JSON field names:
      - `Charter{Title, Body, ContentHash, PublishedAt, PublishedBy, SourceRepo, SourceRevision}`, with `(Charter).ComputeHash() string` and `(Charter).Validate() error` (returns `ErrCharterTitleNUL` for a title containing NUL), plus the sentinel `var ErrCharterTitleNUL = errors.New("charter title contains NUL")`.
      - `AudiencePublication{ContentHash, PublishedAt, PublishedBy, SourceRepo, SourceRevision, SourceContentHash}`.
      - `AudienceApproval{ContentHash, ApprovedAt, ApprovedBy, Basis}`, with constants `ApprovalBasisHuman = "human"` and `ApprovalBasisMaintainerUpdates = "maintainer_updates"`.
      - `AudienceVersion{Snapshot RoadmapSnapshot; Publication AudiencePublication; Approval *AudienceApproval}`, the shape of both `pending.json` and `approved.json`.
      - `RoadmapVerificationRecord{Status, VerifiedAt *time.Time, Reason, ContentHash}`, with constants `VerificationVerified = "verified"` and `VerificationFailed = "failed"`.
      - `RoadmapReview{RequestedAt time.Time; Causes []string}`, with constants `ReviewCauseSourceChanged = "source_changed"` and `ReviewCauseRefreshRequested = "refresh_requested"`.
    - Do not add a field to `model.Project`.
  - `internal/store/sharing.go` (new): Add `SharingFileName = "sharing.yaml"` and `(*MarkdownStore).LoadSharing(project string) (*model.SharingConfig, error)`. It validates the slug and reads the file with `gopkg.in/yaml.v3`. A missing file returns `(nil, nil)`. A read error, YAML syntax error or type error returns an error wrapping the exported `ErrSharingInvalid`. An invalid `roadmap_source` is not a load error. The package has no function that writes `sharing.yaml`.
  - `internal/store/snapshots.go`: Add the record files beside `SaveRoadmapSnapshot`. Every write takes `s.mu`, calls `ensureAdoptedLocked`, creates the directory and uses `writeFileAtomic`. Every function that takes an audience rejects a name failing `model.ValidAudienceName` before it builds a path. Export `ErrStaleVersion` and `ErrNoApprovedVersion`.
    - Charter: `SaveCharter` and `LoadCharter`. A missing file returns `ErrNotFound`.
    - Source verification: `SaveSourceVerification` and `LoadSourceVerification`, for `snapshots/roadmap.verification.json`. A missing file returns `(nil, nil)`.
    - `LoadAudienceRecords(project, audience) (AudienceRecords, error)`. `AudienceRecords` holds `Pending`, `Approved`, `Verification` and `Review` pointers. Missing files are `nil` and a malformed file is an error.
    - `SavePendingAudienceVersion`.
    - `SaveApprovedAudienceVersion`, which writes `approved.json` and then removes `pending.json`.
    - `ApproveAudienceVersion(project, audience, contentHash string, approval model.AudienceApproval) (model.AudienceVersion, error)`. It returns `ErrStaleVersion` when `pending.json` is missing or its `publication.content_hash` differs. Otherwise it writes `approved.json` and then removes `pending.json`.
    - `RecordAudienceVerification(project, audience string, rec model.RoadmapVerificationRecord) error`. It returns `ErrNoApprovedVersion` without `approved.json`, and `ErrStaleVersion` when `rec.ContentHash` differs from `approval.content_hash`. It writes nothing in either case.
    - `AddAudienceReviewCause(project, audience, cause string, now time.Time) (added bool, err error)`. It keeps the first `requested_at`, and a cause already present writes nothing.
    - `ClearAudienceReview`.
  - Not in this part: `internal/policy`, `internal/hub`, `internal/server`, `internal/cli`, `internal/web`, `internal/config`.
- **Tests first:**
  1. Effective repositories and source, as a table:
     - `repo` only yields that repo.
     - `repo` plus `repositories` with a duplicate in another spelling (`https://github.com/Acme/App.git`) is de-duplicated.
     - A non-GitHub repository is kept.
     - A valid `roadmap_source` wins over `repo`.
     - **`roadmap_source: not-a-repo` with `repo: owner/repo` set returns `("", true)`.**
     - `roadmap_source: github.com/acme/other`, not in the list, with `repo` set returns `("", true)`.
     - An all-space `roadmap_source` is treated as omitted.
     - No `repo` and one repository returns that repository.
     - No `repo` and two repositories returns `("", false)`.
     - A `nil` config returns `repo`.
  2. `AudienceErrors` reports a bad name, a duplicate name and empty `principals`.
  3. `LoadSharing` returns `(nil, nil)` for a missing file, and `ErrSharingInvalid` for a YAML syntax error and for a wrong type (`roadmap_audiences: "x"`). `UpdateProject` and `AdoptProject` leave an existing `sharing.yaml` byte-identical.
  4. A roadmap snapshot round-trips `source_repo` and `source_revision`.
  5. Charter round-trip and hash stability. `(Charter).ComputeHash()` equals `"sha256:"` plus the hex SHA-256 of `title`, a NUL byte and `body`, and the title `ab` with body `c` hashes differently from the title `a` with body `bc`. `Validate` returns `ErrCharterTitleNUL` for the title `a\x00b` and nil for the title `a` with body `b\x00c`.
  6. Approval with a stale or missing pending hash returns `ErrStaleVersion` and leaves every file byte-identical. Approval writes `approved.json` and removes `pending.json`.
  7. Verification:
     - Returns `ErrNoApprovedVersion` and `ErrStaleVersion` without writing.
     - A result for version A after version B is approved returns `ErrStaleVersion`.
     - A successful write leaves `approved.json`, `pending.json` and `roadmap.json` byte-identical.
  8. A repeated review cause writes nothing.
  9. An audience name `../x` is refused before any disk access.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/store/sharing.go`, `internal/store/sharing_test.go`, `internal/store/snapshots.go`, `internal/store/snapshots_test.go`.
- **Criteria:**
  - **c1:** Every audience, charter and verification record is written atomically to its own file, no write rewrites another, and a verification result is recorded only against the approved hash it checked.
  - **c2:** A missing `sharing.yaml` changes nothing, an unparseable one is an error rather than an empty configuration, no code path writes it, and a set but invalid `roadmap_source` resolves to no roadmap source even when `repo` is set.

### Task tg-5b: Policy helpers for charters, owners and audiences

- **After:** tg-5
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 2 of 7 — `internal/policy` only):** Add the action and pure helpers that `tg-5c` through `tg-5f` call. No server or hub code changes.
- **Change:** In `internal/policy/policy.go`:
  - **New read action.** Add `ActionCharterRead = "charter:read"`, and map `"charter"`, `"charter_read"` and `"read_charter"` to it in `NormalizeAction`. Treat it exactly like `ActionDocRead` everywhere that action is listed today: the `viewer` list in `roleAllowsAction`, `isReadDiscoverAction`, and the default-evaluation case that sends `ActionDocRead` to `evalReadDiscover`. Nothing makes `charter:read` depend on `project:discover`, and nothing makes the other reads depend on `charter:read`.
  - **`IsOwnerPrincipal(p Principal, slug string) bool`.** It returns true in three cases:
    - `isHubLevelPrincipal(p)`;
    - `principalOwnsProject(p, slug)`, keeping its `ScopeProject`-first precedence;
    - `p.Bindings` (a `[]model.ProjectBinding`) contains `model.ProjectBinding{Project: slug, Role: model.RoleMaintainer}` while `p.ScopeProject` is empty or equals `slug`.
  - **`(*Engine).PrincipalMatchesSelectors(p Principal, project string, selectors []string) bool`.** Empty `selectors` match nobody. Otherwise a selector matches in either of two cases. These are the two checks `evalPolicyRule` applies to `PolicyRule.Principals`:
    - `principalSelectorMatchesWithBoundaries(sel, p, e.principalBoundaries(p))` returns `true` (it returns a `bool`);
    - the second result of `bindingSelectorMatch(sel, p, project)` is `true`. That function returns `(string, bool)`: the `string` is the matched binding key, which this helper ignores, written as `_, ok := bindingSelectorMatch(sel, p, project)`.
  - **`(*Engine).AudienceForbidCovered(project string, selectors []string) bool`.** This is the design's structural covering-rule check over the hub policy rules and the project's `Policy.Rules` (nil-safe). A rule covers the audience when all of the following hold:
    - `NormalizeEffect(rule.Effect)` returns `(EffectDeny, true)`. It returns `(Effect, bool)`, and `forbid` and `deny` both map to `EffectDeny`.
    - The normalized `actions` contain `*`, or all of `project:discover`, `roadmap:read` and `ticket:read`.
    - `projects` is empty or matches the project.
    - `principals` contains `*` or every selector, compared lowercased and trimmed.
    - `boundaries`, `visibilities`, `audience_tags`, `kinds`, `provenances`, `trusts` and `authors` are all empty.

    Empty `selectors` return true, because that audience matches nobody.
- **Tests first:**
  - `IsOwnerPrincipal`:
    - True for an admin human, an unscoped hub token and a poller.
    - True for `ScopeProject` equal to the project, and for a `maintainer` binding with an empty or matching scope.
    - False for `ScopeProject` set to another project while `Projects` contains this one, and for a `reporter` binding.
    - False for a consumer human and an anonymous principal.
  - `PrincipalMatchesSelectors` agrees with `Evaluate` on a `PolicyRule` carrying the same selector for `*`, an exact ID, `<kind>:*`, `project:<slug>`, `boundary:<b>`, `binding:<project>:<role>` and `role:<role>`.
  - `AudienceForbidCovered`:
    - False for a rule forbidding only `roadmap:read` and `ticket:read`.
    - True once `project:discover` is added, and true with `*`.
    - False with any narrowing list set, and false when one selector is missing.
    - Counts both a hub rule and a project rule.
  - `charter:read`:
    - Allowed by a `viewer` binding on its own project.
    - Allowed or denied by visibility exactly like `doc:read` for an unbound principal.
    - Denied by a `forbid` rule naming it.
    - Evaluated without consulting `project:discover`.
- **Fences:** `internal/policy/policy.go`, `internal/policy/policy_test.go`.
- **Criteria:**
  - **c1:** Ownership, audience matching and rollback coverage are each decided by one exported pure helper that reuses the existing selector and ownership functions.
  - **c2:** `charter:read` is evaluated like `doc:read` and never requires or grants discovery.

### Task tg-5c: Publish and read charters

- **After:** tg-5b
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 3 of 7 — charter end to end):** Build gap 6's charter rows: hub, the two `/v1` routes, the `charter` CLI verb and its command-index entry.
- **Designer decisions (owner may overturn):**
  - A charter read honors explicit token narrowing. When the gate's `loadErr` is set, or `bound` is non-nil and lacks the project, the read returns the shared 404, because explicit token scopes never expand ([tg-1a](#task-tg-1a-apply-read-and-discovery-decisions-to-existing-surfaces)).
  - `published_by` is the authoritative `principalFromRequest(r).ID`, never `X-Actor`.
  - A publish with an empty body (`Body == ""`), or with a title containing NUL (including one sent as the JSON escape `\u0000`), returns `400 invalid_charter`. Nothing is hashed or written. The two refusals are distinct causes under one sentinel: only the NUL-title refusal wraps `model.ErrCharterTitleNUL`, which the model reserves for a title containing NUL.
  - Publishing emits no event.
- **Change:**
  - `internal/hub/roadmap.go`: Add `(*Hub).ProjectSharing(project) (*model.SharingConfig, error)` (delegating to `store.LoadSharing`; later parts use it too), `(*Hub).GetCharter(project) (model.Charter, error)`, and `(*Hub).PublishCharter(project string, in PublishCharterInput) (model.Charter, bool, error)` with `PublishCharterInput{Title, Body, SourceRepo, SourceRevision, PublishedBy}`. Add the exported sentinel `var ErrInvalidCharter = errors.New("invalid charter")`. `PublishCharter` builds the `model.Charter` and, before computing the hash or touching the store, checks in this order:
    1. When `Validate` returns an error (only `model.ErrCharterTitleNUL` today), return `fmt.Errorf("%w: %w", ErrInvalidCharter, err)`, so `errors.Is` matches both sentinels.
    2. When `in.Body == ""`, return `fmt.Errorf("%w: empty body", ErrInvalidCharter)`. This error does not wrap `model.ErrCharterTitleNUL`, because the title is not at fault.

    An identical `content_hash` returns the stored charter with `noOp = true` and does not rewrite it.
  - `internal/server/roadmap_api.go`:
    - Add `handleGetCharter`. It returns `writeNotFoundItem` in each of these cases: the project is missing, `LoadSharing` errors, there is no `charter` block, `charter.json` is missing, or the narrowing above applies. Otherwise it calls `g.eng.Evaluate(r.Context(), policy.Request{Principal: g.principal, Action: policy.ActionCharterRead, Resource: …})` and uses the returned `Decision.Allowed`. The resource is `Resource{Project, TargetBoundary: proj.EffectiveBoundary(), Visibility: model.NormalizeVisibility(charter.visibility), AudienceTags: charter.audience}`. It does not call `visibleProject` or `itemAllowed`, because both require discovery. A denial returns the shared 404, and success writes only the `model.Charter` record.
    - Add `handlePublishCharter`. It calls `authorizeSync(w, r, slug, policy.ActionDocSync)`, decodes `{title, body, source_repo, source_revision}` through `decodeSnapshotBody`, and returns `{project, content_hash, published_at, no_op}`. It maps `hub.ErrInvalidCharter` to `400 invalid_charter`.
  - `internal/server/server.go`: Register `GET` and `PUT /v1/projects/{slug}/charter` with `requireAuth`.
  - `internal/cli/charter.go` (new): Add `cmdCharter`. No argument, `help`, `-h` and `--help` print usage. It has two subcommands:
    - `show <project> [--json]`.
    - `publish --project <slug> [--root .] [--file docs/charter.md] [--repo] [--revision]`. The title is the first `# ` heading, or else the file's base name, and the body is the whole file.

    Both use the existing client (`newClientWithStderr`, `doJSON`).
  - `internal/cli/cli.go`: Add `case "charter"`.
  - `internal/cli/docs.go`: Add a command-index entry.
- **Tests first:**
  - A `public` charter is readable by a principal that cannot discover the private project, while the project stays absent from `GET /v1/projects`, search and Web sidebar counts.
  - These cases return a byte-identical shared 404: denied, missing block, missing file, unparseable `sharing.yaml`, a narrowed token.
  - The response carries only the charter record's keys.
  - Publishing needs `doc:sync`: a consumer gets 403, and an undiscoverable project gets 404.
  - An identical republish is a no-op that leaves `charter.json` byte-identical.
  - A `PUT` whose JSON title is `"a\u0000b"` returns `400 invalid_charter` and leaves any existing `charter.json` byte-identical.
  - A `PUT` with a NUL-free title and an empty body returns `400 invalid_charter` and leaves any existing `charter.json` byte-identical.
  - At the hub, the NUL-title error satisfies both `errors.Is(err, hub.ErrInvalidCharter)` and `errors.Is(err, model.ErrCharterTitleNUL)`. The empty-body error satisfies `errors.Is(err, hub.ErrInvalidCharter)` and not `errors.Is(err, model.ErrCharterTitleNUL)`.
  - Reindex leaves the served charter unchanged.
  - The CLI `show` and `publish` commands work against an `httptest` hub.
  - `flapboard charter` prints usage, and `flapboard docs --json` lists `charter`.
- **Fences:** `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`, `internal/server/roadmap_api.go`, `internal/server/roadmap_api_test.go`, `internal/server/server.go`, `internal/cli/charter.go`, `internal/cli/charter_test.go`, `internal/cli/cli.go`, `internal/cli/docs.go`.
- **Criteria:**
  - **c1:** A charter can be shared without roadmap access or discovery, and reading it never lists or counts the project.
  - **c2:** Disclosure comes only from `sharing.yaml`; publishing never widens it.

### Task tg-5d: Record roadmap provenance and serve the owner audience-version API

- **After:** tg-5c
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 4 of 7 — hub and owner `/v1` routes):** Build these pieces:
  - the sync source check;
  - the coalesced review duty;
  - publish, verification, refresh and the owner listing;
  - the hub helpers that `tg-5e` and `tg-5f` call.

  View selection is not part of this task.
- **Designer decisions (owner may overturn):**
  - **Unparseable `sharing.yaml`.** A sync carrying a non-empty `source_repo` is refused with `409 roadmap_source_mismatch`, because no effective source can be established. A sync without `source_repo` is accepted as today.
  - **Review causes are written before the snapshot.** On a sync that changes `content_hash`, `source_changed` is added before the snapshot write. A failed write therefore leaves at most a spurious review request, and the retry re-adds it idempotently.
  - **Malformed audiences.** Publishing to an audience listed in `AudienceErrors` returns `409 audience_invalid`.
  - **Refresh.** A refresh by a non-owner is allowed only when the named audience is the caller's first matching audience. Any other caller gets the shared 404.
  - **Approval URL.** The `approval_url` in a pending publish result is `/projects/<slug>/roadmap#audience-<name>`.
- **Change:**
  - `internal/hub/roadmap.go`:
    - `SyncRoadmap`: Before any write, when `snap.SourceRepo != ""`, run the source check. Presence is judged on the raw value, not the trimmed one: a whitespace-only `source_repo` is sent, normalizes to `""` through `model.NormalizeRepoRef`, matches no effective source and is refused in step 3. Only an empty or absent `source_repo` skips the check. Run it using `proj` from the function's existing `h.store.GetProject(project)` call:
      1. Call `sharing, err := h.ProjectSharing(project)`. On an error, return the new `ErrRoadmapSourceMismatch`.
      2. Call `source, invalid := sharing.EffectiveRoadmapSource(proj.Repo)`. This is the two-result resolver from [tg-5](#task-tg-5-serve-independent-charters-and-approved-roadmap-versions). Its receiver is nil-safe, so a missing `sharing.yaml` resolves from `repo` alone.
      3. Return `ErrRoadmapSourceMismatch` when `invalid` is true, when `source == ""`, or when `model.NormalizeRepoRef(snap.SourceRepo) != source`. Compare against `source` only, never against `invalid`.

      A refused sync changes nothing. The hash stays `computeSnapshotHash(entries)`, so a new revision with unchanged entries is still a no-op. For each valid audience that has an `approved.json`, add `source_changed` via `AddAudienceReviewCause`.
    - Add `RoadmapEntriesHash(entries []model.RoadmapEntry) (string, error)`. It returns `""` for an empty slice and `computeSnapshotHash(entries)` otherwise.
    - Add `PublishAudienceVersion(project, audience string, snap model.RoadmapSnapshot, publishedBy string) (PublishAudienceResult, error)`. `publishedBy` becomes the publication's `published_by`, and `snap.SourceRepo` and `snap.SourceRevision` become its `source_repo` and `source_revision`. It normalizes entries with `model.AssignRoadmapRepoKeys`, which returns `([]RoadmapEntry, []string)` (keep the entries and return the warnings in the result), and sets each entry's `synced_at` to `published_at`. `source_content_hash` is the first result of `Index().GetSnapshotHash(project, "roadmap")`, which returns `(hash, syncedAt, err)`; on an error it is `""`. It writes `pending.json`, or under `maintainer_updates` it calls `SaveApprovedAudienceVersion` with basis `maintainer_updates`. It then clears `review.json`. When the hash equals the record it would replace, it returns a no-op.
    - Add `ApproveAudienceVersion`, wrapping the store call with basis `human`.
    - Add `RecordRoadmapVerification(project, audience, contentHash, status, reason string) (model.RoadmapVerificationRecord, error)`. It accepts only `verified` or `failed` (`reason` only with `failed`), and the hub stamps `verified_at`. An empty audience writes the source record. It takes no actor: a verification record has only `status`, `verified_at`, `reason` and `content_hash`, and recording one never writes `published_by` or any other publication field.
    - Add `RequestAudienceRefresh`.
    - Add `AudienceVersionListing`, which returns:
      - effective repositories and roadmap source;
      - `roadmap_source_invalid`, `sharing_errors` and `audience_errors`;
      - per audience: name, principals, `maintainer_updates`, and the pending, approved, verification and review records, with `superseded` set when the verification hash differs from the approved hash;
      - the source verification record.
  - `internal/server/roadmap_api.go`:
    - Map `ErrRoadmapSourceMismatch` to `409 roadmap_source_mismatch`, `store.ErrStaleVersion` to `409 stale_version`, and `store.ErrNoApprovedVersion` to `409 no_approved_version`.
    - Add `requireOwnerPrincipal(w, r, slug) bool`, which calls `policy.IsOwnerPrincipal(s.principalFromRequest(r), slug)` and writes `403 forbidden` with no records.
    - Add the listing, publish and verification handlers. Each runs `authorizeSync(…, policy.ActionRoadmapSync)` and then `requireOwnerPrincipal`.
    - The listing adds `rollback_ready` and `rollback_uncovered`, computed with `g.eng.AudienceForbidCovered` for every audience with non-empty `principals`. `rollback_ready` is false whenever `sharing.yaml` does not parse.
    - Add the refresh handler, which uses `g.eng.PrincipalMatchesSelectors` for non-owners.
    - The publish handler passes `s.principalFromRequest(r).ID` to `PublishAudienceVersion` as `publishedBy`. The verification handler passes only the slug and the request's `audience`, `content_hash`, `status` and `reason` to `RecordRoadmapVerification`. It sets no `published_by`, and it never writes a publication record.
  - `internal/server/server.go`: Register `GET /v1/projects/{slug}/roadmap/versions`, `POST …/roadmap/versions/{audience}`, `POST …/roadmap/versions/{audience}/refresh` and `POST …/roadmap/verification` with `requireAuth`.
- **Tests first:**
  - A non-owner granted `roadmap:sync` by a policy rule gets 403 with no audience names or hashes from the listing, publish and verification routes. So does a principal whose `ScopeProject` is another project while `Projects` contains this one.
  - A mismatched `source_repo` gets 409 and leaves `roadmap.json` byte-identical.
  - A sync whose `source_repo` is `"   "` (three spaces) gets `409 roadmap_source_mismatch` and leaves `roadmap.json` byte-identical, on a project whose effective roadmap source is set and on one with none.
  - Old clients without `source_repo` sync as today, both on a project with no repository and on one whose `roadmap_source` is invalid.
  - A no-op sync with a new revision returns `no_op` and leaves `roadmap.json` byte-identical.
  - Verification leaves the publication records byte-identical.
  - For a version-A result after version B is approved (approved through `ApproveAudienceVersion` in the test), the route returns `409 stale_version`.
  - A `verified` and a `failed` record for an old hash are both listed as `superseded`.
  - Review coalescing: two source syncs produce one record with one cause; a refresh adds the second cause; a publish clears the record.
  - A `maintainer_updates` publish writes `approved.json` with basis `maintainer_updates`.
  - `rollback_ready`:
    - False for a rule forbidding only `roadmap:read` and `ticket:read`.
    - True once every audience has a covering rule that also forbids `project:discover`.
    - False with an unparseable `sharing.yaml`.
  - A non-matching refresh gets 404.
- **Fences:** `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`, `internal/server/roadmap_api.go`, `internal/server/roadmap_api_test.go`, `internal/server/server.go`.
- **Criteria:**
  - **c1:** Only owner principals see or change audience records, and a roadmap source check applies only to syncs that send `source_repo`.
  - **c2:** Verification never rewrites publication history, and a result applies only to the approved hash it checked.

### Task tg-5e: Select the audience view on the API, search and events

- **After:** tg-5d
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 1 of 3 of `tg-5e` — view selection, `eventReadable`, metadata projection and D9 search ranking):** Build view selection, gap 5's disallowed fallback, `eventReadable` roadmap-event filtering (and `loadErr` fail-closed), audience-safe metadata projection on `GET /v1/projects/{slug}/roadmap`, and D9 search ranking on `handleSearch` plus the search branches of `handleWebBoard` and `handleWebExternal`. Do not implement D10 per-caller event sequence projection here (`tg-5h` builds the D10 projection engine plus `GET /v1/health` and `GET /v1/attention`; `tg-5i` wires D10 into `GET /v1/events`). The Web roadmap page and sidebar `RoadmapCount` are not part of this task (`tg-5f`).
- **Designer decisions (owner may overturn):**
  - **One view per request.** The view is computed once per `(readGate, project)` and cached on the gate, so every caller in one request sees the same selection.
  - **Source view responses stay unchanged.** For a source view, `handleListRoadmap` omits the `view` object, so owners and principals that match no audience keep today's response byte for byte.
  - **Entry order.** In an audience view, public source entries come first, followed by the approved version's entries.
  - **View metadata on non-served states.** Under an audience view, `view` carries `kind`, `audience` (omitted when empty, e.g. unparseable `sharing.yaml`), and `state`; the projected `publication`, `approval`, and `verification` objects are included **only** when `state == "served"` (omitted when `state` is `"unavailable"` or `"verification_failed"`, matching [HTTP routes and CLI](scoped-docs-and-roadmaps.md#charters-repositories-and-approved-audience-versions)).
  - **Search order ([D9](scoped-docs-and-roadmaps.md#audience-search-order), from an operator retry request).** When `gate.anyAudienceView()` is true (decided before filtering, across all projects in `g.projects`), search hits carry `rank: 0` and are sorted by `updated_at` descending, then `id` descending. BM25 scores and the order they produce depend on hidden tickets, so they are not served to that caller.
- **Change:**
  - `internal/server/policy_api.go`:
    - **`roadmapView`.** Add a `roadmapView` type with these fields:
      - `kind`: `"source"` or `"audience"`;
      - `audience`;
      - `version`: `*model.AudienceVersion`, set only when servable;
      - `verification`: `*model.RoadmapVerificationRecord`, bound to the approved hash;
      - `state`: `"served"`, `"unavailable"`, or `"verification_failed"`.
    - **`(*readGate).roadmapViewFor(slug)`.** Cache per-slug results on `readGate` and apply the design's rules in order:
      1. An owner (`policy.IsOwnerPrincipal(g.principal, slug)`) gets the source view.
      2. A `g.srv.hub.ProjectSharing(slug)` error gives an audience view (`state: "unavailable"`, no version) for every non-owner.
      3. A `nil` sharing configuration gives the source view.
      4. The first audience matched through `g.eng.PrincipalMatchesSelectors(g.principal, slug, aud.Principals)` gives an audience view. A malformed audience is never servable (`state: "unavailable"`). Load approved and verification records via `g.srv.hub.Store().LoadServableAudienceRecords(slug, aud.Name)` (do not edit `internal/store`; a malformed `pending.json` or `review.json` must not break a servable view). A version is servable exactly as the design defines it (`Approved != nil`, approval hash equals publication hash, and no `failed` verification bound to the approved hash; if verification failed for the approved hash, set `state: "verification_failed"` and `version: nil`).
      5. Anyone else gets the source view.
    - **`(*readGate).anyAudienceView()` and `(*readGate).anyProjectHasAudienceSharing()`.** `anyAudienceView` reports whether `roadmapViewFor` returns `kind == "audience"` for any slug in `g.projects`. `anyProjectHasAudienceSharing` reports whether any slug in `g.projects` fails `g.srv.hub.ProjectSharing(slug)` or returns a non-nil `model.SharingConfig` with `len(RoadmapAudiences) > 0` (`tg-5h` calls it for anonymous `GET /v1/health`).
    - **`allowsTicket`.** Under an audience view on `t.Project`, it denies `t.Kind == model.KindRoadmap` unless the first result of `g.srv.hub.ResolveTicketVisibility(t)` is `model.VisibilityPublic`. That function returns `(visibility string, audience []string)`.
    - **`eventReadable`.** Return `false` immediately when `g.loadErr` is true (including for projectless events). Then apply the design's roadmap-bearing event rule before the existing logic: under an audience view on `ev.Project`, for a roadmap-bearing event (`ev.Kind == model.KindRoadmap`, `strings.HasPrefix(ev.Type, "roadmap.")`, or `ev.SourceRef != ""`), the ticket must load via `s.hub.GetTicket(ev.TicketID, "")`, `g.allowsTicket(t)` must allow it, and every carried key (`ev.SourceRef` and the payload values `source_ref`, `old_key`, `new_key`, `suspected_new_key`) must resolve through `s.hub.Index().GetRoadmapEntry(ev.Project, key)` to an entry whose `model.NormalizeVisibility(entry.Visibility)` is `model.VisibilityPublic`. That function returns `(model.RoadmapEntry, error)`, and an error counts as not public. Otherwise it returns `false`.
  - `internal/server/roadmap_api.go`:
    - **`itemAllowed`.** For `policy.ActionRoadmapRead` under an audience view on `slug`, it also requires `model.NormalizeVisibility(visibility) == model.VisibilityPublic`.
    - **`handleListRoadmap`.** Serve the selected view with the [audience-safe metadata](scoped-docs-and-roadmaps.md#audience-safe-metadata) projection:
      - For a source view, keep today's response unchanged (omit `view`).
      - For an audience view, list readable public source entries (each with the zero `SyncedAt`) followed by the servable approved version's entries (when `state == "served"`).
      - The top-level `content_hash` is `s.hub.RoadmapEntriesHash` over the exact projected slice.
      - The top-level `synced_at` is the approved version's `Publication.PublishedAt` when `state == "served"`, or the zero `time.Time` otherwise.
      - The `view` object holds only the allowlisted fields (`kind`, `audience`, `state`, and only when `state == "served"` the projected `publication`, `approval`, and `verification`).
  - `internal/server/server.go`:
    - **Search for audience callers (D9).** When `gate.anyAudienceView()` is true (evaluated before filtering), `handleSearch` and the search branches of `handleWebBoard` and `handleWebExternal` apply the [search ranking rule](scoped-docs-and-roadmaps.md#audience-search-order):
      1. Call `SearchTickets` with `Limit: 0`.
      2. Drop hits `allowsTicket` denies.
      3. Set each `model.SearchResult.Rank` to `0`.
      4. Stable-sort by `UpdatedAt` descending, then `ID` descending.
      5. Apply the request limit or page cap last.

      When `gate.anyAudienceView()` is false, the code takes today's path unchanged. Do not modify `handleWebRoadmap` or `roadmapReadableCountChecked` (owned by `tg-5f`), and do not edit `internal/index` or `internal/store`.
- **Tests first:**
  - **Opposing directions.** An owner and an audience member read the same project.
  - **Disallowed fallback.** The audience member gets no version in each of these cases:
    - the version is missing, or only pending;
    - the approval hash differs from the publication hash;
    - verification failed for the approved hash (`state: "verification_failed"`, `view.verification` omitted);
    - the audience is malformed;
    - `sharing.yaml` is unparseable.
    Also confirm a malformed `pending.json` or `review.json` does not prevent a valid `approved.json` from being served (`LoadServableAudienceRecords`).
  - **Changed disclosure.** Adding an audience hides `peers` source entries and their `kind: roadmap` tickets from its members in search, counts, links and events.
  - **Search statistics.** Set up an audience member, a visible public ticket and a hidden `peers` `kind: roadmap` ticket that both match the query, in two projects:
    - Adding more hidden tickets that contain the query terms (non-public `kind: roadmap` tickets, or tickets in a project the member cannot read) leaves the member's `GET /v1/search` response byte-identical. This holds with `kind=roadmap`, with a `limit` smaller than the hit count, and when the search is narrowed to a project that has no audience.
    - Every hit has `rank` `0` and the hits are in `updated_at` order.
    - In the same setup, an owner and a principal with no audience view get BM25 `rank` values and BM25 order, equal to `Hub.SearchTickets` filtered by `allowsTicket`.
  - **Roadmap events.** `roadmap.key_vanished` and `roadmap.rename_suspected` for a non-public key are withheld by `eventReadable`, both live and on replay, including after the ticket stops loading; `eventReadable` also returns `false` when `gate.loadErr` is true (including for projectless events).
  - **Unchanged response.**
    - A private-only source sync leaves an audience member's response byte-identical.
    - That response keeps every key today's response has.
    - Owners and principals that match no audience get today's response unchanged.
  - **Display-only version keys.** Materialize, watch and comment on audience-version keys return the shared 404.
  - **Rollback.** Under a covering rule with `sharing.yaml` removed, an audience member gets the following:
    - the shared 404 from `GET /v1/projects/{slug}/roadmap`, with no `content_hash` or `synced_at`;
    - the shared 404 from the roadmap entry route;
    - no listing of the project;
    - no roadmap entry, `kind: roadmap` ticket or roadmap-bearing event, including for entries whose visibility came from frontmatter.
  - **Reindex.** Reindex leaves every served view unchanged.
- **Fences:** `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/server/roadmap_api.go`, `internal/server/roadmap_api_test.go`, `internal/server/server.go`, `internal/server/server_test.go`.
- **Criteria:**
  - **c1:** Approved private views never reveal a more detailed version through roadmap reads, metadata projection (`content_hash`, `synced_at`, allowlisted `view`), search (including hit rank, order and limit truncation), ticket/count/link reads, or roadmap-bearing event filtering (`eventReadable`, including `gate.loadErr` fail-closed).
  - **c2:** Projects without audiences, owners and non-audience principals see today's responses unchanged. A principal with an audience view on any project (`gate.anyAudienceView()`) is an audience principal, and that principal's search follows the D9 search ranking rule.

### Task tg-5h: Project per-caller event sequences for health and attention (D10 Part 1)

- **After:** tg-5e
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 2 of 3 of `tg-5e` — D10 projection engine, `GET /v1/health` and `GET /v1/attention`):** Build the in-memory per-caller projected event sequence engine ([D10](scoped-docs-and-roadmaps.md#audience-event-sequences)) in a new `internal/server/projected_seq.go` file and wire it into `handleHealth` and `handleAttention`. Do not modify `handleEvents` here (`tg-5i` wires `handleEvents` on top of the tested helpers from this task), and do not edit `internal/index`.
- **Designer decisions (owner may overturn; see [D10](scoped-docs-and-roadmaps.md#audience-event-sequences)):**
  - **Dedicated projection file.** Place `projectedSeqState`, `projectedLog`, `projectedCallerKey`, `projectedEventLog`, `invalidateProjectedSeq`, and `checkProjectedStreamMode` in `internal/server/projected_seq.go` (new) with unit tests in `internal/server/projected_seq_test.go` (new).
  - **Projected sequence and epoch space ([D10](scoped-docs-and-roadmaps.md#audience-event-sequences)).** `projEpoch` is `<curEpoch>-p<projBootID>-<gen>` (no `:`, so `model.Event.Cursor()` and `parseSince` work unchanged), tracked in memory on `Server` per canonical `(principal, bound)` identity with `projectedSeqMu` held across the entire `projectedEventLog` call (`s.hub.Epoch()`, fresh `buildReadGate`, `EventsSince(0)`, `eventReadable`, and `s.projectedSeq` update) plus a bounded epoch-stability retry loop (up to 8 attempts, re-checking `s.hub.Epoch() == curEpoch` after `EventsSince` and after `eventReadable` before touching `s.projectedSeq`, failing closed with a non-nil error on retry exhaustion) so concurrent projection calls serialize without resurrecting stale readability snapshots and concurrent `Index.Rebuild` never produces a torn `(oldEpoch, 0)` pair on the projected path. `gen` stays constant across append-only updates and hidden events, and increments on any non-append-only readability mutation (middle/tail shrinkage or retroactive insertion before a previously readable event) or return after any sequence-bearing request or live SSE mode check observed non-audience mode and marked `invalidated = true`.
- **Change:**
  - `internal/server/projected_seq.go` (new):
    - Define `projectedSeqState` (`{baseEpoch string; gen uint64; readableSeqs []int64; invalidated bool}`) and `projectedLog` (`{BaseEpoch string; Epoch string; VisibleHead int64; LastGlobalSeq int64; Readable []model.Event; ProjectedSeqByGlobal map[int64]int64; LatestProjectedSeq map[string]int64; Gate *readGate; LoadErr bool; NotProjected bool}`).
    - Define `projectedCallerKey(p policy.Principal, bound []string) string` keyed canonically by `p.Kind`, `p.ID`, `p.ScopeProject`, `p.Jail`, `p.TokenName`, `p.IsHuman`, sorted `p.Projects`, sorted `p.Bindings`, and `bound` distinguishing `nil` from non-nil (including empty non-nil vs `nil`).
    - Implement `(s *Server) projectedEventLog(p policy.Principal, bound []string, allowAnonSharing bool) (projectedLog, error)` holding `s.projectedSeqMu` across the **entire** call, lazily initializing random hex `s.projBootID` (containing no `:`) and `s.projectedSeq`, declaring `var lastGate *readGate`, and running a bounded epoch-stability retry loop (up to 8 attempts):
      1. Capture `curEpoch := s.hub.Epoch()`, build a fresh `snapGate := s.buildReadGate(p, bound)`, and set `lastGate = snapGate`.
      2. If `snapGate.loadErr`, return `projectedLog{BaseEpoch: curEpoch, Gate: snapGate, LoadErr: true}, nil` without modifying `s.projectedSeq[callerKey]`.
      3. Let `useProjected := snapGate.anyAudienceView() || (allowAnonSharing && snapGate.principal.Kind == policy.PrincipalAnonymous && snapGate.anyProjectHasAudienceSharing())`. If `!useProjected`, mark `st.invalidated = true` on any existing `s.projectedSeq[callerKey]` entry whose `baseEpoch == curEpoch` and return `projectedLog{BaseEpoch: curEpoch, Gate: snapGate, NotProjected: true}, nil` without calling `EventsSince`.
      4. Read `events, err := s.hub.Index().EventsSince(0, index.EventFilter{})`. If `err != nil`, return `projectedLog{BaseEpoch: s.hub.Epoch(), Gate: snapGate}, err` without modifying `s.projectedSeq[callerKey]`. Immediately verify `if s.hub.Epoch() != curEpoch { continue }` so post-rebuild rows are never filtered against a pre-rebuild `curEpoch`. Iterate `events` with `ev.Epoch == curEpoch` in ascending global `Seq` order, track `lastGlobalSeq` across all persisted events in `curEpoch`, and collect `curGlobalSeqs` and matching events for each event where `s.eventReadable(snapGate, ev)` is true. Verify `if s.hub.Epoch() != curEpoch { continue }` again after the `eventReadable` loop before touching `s.projectedSeq[callerKey]`.
      5. Update `st := s.projectedSeq[callerKey]`: if `st == nil || st.baseEpoch != curEpoch`, initialize `{baseEpoch: curEpoch, gen: 1, readableSeqs: curGlobalSeqs}`; else if `!st.invalidated && len(curGlobalSeqs) >= len(st.readableSeqs) && slices.Equal(curGlobalSeqs[:len(st.readableSeqs)], st.readableSeqs)`, keep `st.gen` unchanged and set `st.readableSeqs = curGlobalSeqs`; else increment `st.gen++`, clear `st.invalidated = false`, and set `st.readableSeqs = curGlobalSeqs`.
      6. Compute `projEpoch := fmt.Sprintf("%s-p%s-%d", curEpoch, s.projBootID, st.gen)`, stamp each readable event with `Epoch: projEpoch` and projected `Seq: 1..visibleHead`, populate `ProjectedSeqByGlobal[ev.Seq] = pseq` and `LatestProjectedSeq[ev.TicketID] = pseq` (when `ev.TicketID != ""`), and return `projectedLog` alongside `Gate: snapGate`, `nil`.
      7. If the retry loop terminates without a stable epoch (exhausted by continuous concurrent rebuilds), return `projectedLog{BaseEpoch: s.hub.Epoch(), Gate: lastGate}, errors.New("event epoch unstable during rebuild")` without modifying `s.projectedSeq[callerKey]`.
    - Implement `(s *Server) invalidateProjectedSeq(p policy.Principal, bound []string)` (taking `s.projectedSeqMu` and marking any existing `s.projectedSeq[callerKey]` entry whose `baseEpoch == s.hub.Epoch()` as `invalidated = true`) and `(s *Server) checkProjectedStreamMode(p policy.Principal, bound []string) bool` (taking `s.projectedSeqMu`, building a fresh `live := s.buildReadGate(p, bound)`, returning `false` on `live.loadErr` without touching `st`, marking `st.invalidated = true` and returning `false` on `!live.anyAudienceView()`, and returning `true` otherwise without calling `EventsSince`) for `tg-5i`.
  - `internal/server/server.go`:
    - Add `projectedSeqMu sync.Mutex`, `projBootID string`, and `projectedSeq map[string]*projectedSeqState` to `Server`.
    - **`handleHealth` ([D10](scoped-docs-and-roadmaps.md#audience-event-sequences)).** Accept `r *http.Request`, keep the route unauthenticated and keep its `{"status", "epoch", "head_seq", "store_mode"}` shape, derive `p, bound := s.apiReadContext(r)`, and call `log, err := s.projectedEventLog(p, bound, true)`:
      1. When `log.LoadErr` is true, emit `epoch: log.BaseEpoch, head_seq: 0` for every caller.
      2. Otherwise, when `!log.NotProjected`, emit `epoch: log.Epoch, head_seq: log.VisibleHead` (`epoch: log.BaseEpoch, head_seq: 0` on `err != nil`).
      3. Otherwise (`log.NotProjected`), emit `headSeq, _ := s.hub.HeadSeq()` and `epoch: s.hub.Epoch()` unchanged.
    - **`handleAttention` ([D10](scoped-docs-and-roadmaps.md#audience-event-sequences)).** Keep its `{"items": items, "epoch": ...}` response envelope unchanged (no `head_seq` key). Derive `p, bound := s.apiReadContext(r)` and call `log, err := s.projectedEventLog(p, bound, false)`: if `log.LoadErr`, return `{"items": []model.AttentionItem{}, "epoch": log.BaseEpoch}`; otherwise filter `forProjs` and `items` with `log.Gate`. When `!log.NotProjected`, set every surviving `items[i].LatestSeq = log.LatestProjectedSeq[items[i].TicketID]` (`0` on `err != nil`) before evaluating `after_seq`, compare `err != nil || (afterEpoch != "" && afterEpoch != log.Epoch) || afterSeq > log.VisibleHead` (instead of `curEpoch` and `s.hub.HeadSeq()`) to reset `afterSeq = 0` and `hasAfterSeq = false`, filter `it.LatestSeq > afterSeq` on the projected `LatestSeq`, and write `"epoch": log.Epoch` (`log.BaseEpoch` on `err != nil`). When `log.NotProjected`, keep today's `log.BaseEpoch` and `s.hub.HeadSeq()` path unchanged.
- **Tests first:** Write failing tests in `internal/server/projected_seq_test.go` (new) and `internal/server/server_test.go` covering:
  - **Projection state machine.** Emit visible event 1, hidden non-public roadmap events (`ticket.created`, `roadmap.rename_suspected`, `roadmap.key_vanished`), then visible event 2:
    - `projEpoch` stays constant and `VisibleHead` advances `1 -> 2` with zero `projEpoch` or `seq` change from hidden events.
    - Same-epoch shrinkage (earlier readable public roadmap event `A` stops being readable) and retroactive insertion before a previously readable event both increment `gen` (`projEpoch1 -> projEpoch2`).
    - Mode round-trip: observing non-audience mode through `projectedEventLog` (`NotProjected`), `invalidateProjectedSeq`, or `checkProjectedStreamMode` sets `invalidated = true`, so returning to audience mode bumps `gen`.
    - Canonical caller key distinguishes `nil` vs empty non-nil `bound` and ignores slice order of `Principal.Projects` / `Principal.Bindings`.
    - Concurrent `projectedEventLog` calls across readability shrinkage serialize under `projectedSeqMu` so every post-shrinkage caller observes the same single `projEpoch2` (never resurrecting the pre-shrinkage list at a higher generation).
    - A concurrent `Index.Rebuild` racing with a projected `projectedEventLog` call triggers the bounded epoch-stability retry so callers observe the post-rebuild epoch rather than a torn `(oldBaseEpoch, 0)` pair.
  - **`GET /v1/health`.**
    - Audience member receives `epoch: projEpoch, head_seq: visibleHead` unaffected by hidden events.
    - Unauthenticated caller (`policy.PrincipalAnonymous`) receives its projected `(projEpoch, head_seq)` (`0` under default-deny) whenever any project has `roadmap_audiences` or an unparseable `sharing.yaml`, and keeps global `(epoch, head_seq)` on hubs with no audience sharing.
    - When `gate.loadErr` is true (simulated `ListProjects` failure), every caller (including owners) receives `head_seq: 0`.
    - When `!gate.loadErr`, hub-level owners and authenticated principals with `!gate.anyAudienceView()` keep global `(epoch, head_seq)`; a principal owning one project while matching an audience on another has `anyAudienceView() == true` and receives projected `(projEpoch, visibleHead)`.
  - **`GET /v1/attention`.**
    - Response keeps its `{"items": ..., "epoch": projEpoch}` envelope (no `head_seq` key) with projected `latest_seq` matching `GET /v1/health`'s `projEpoch`.
    - Probing `?after_seq=2` when `visibleHead == 1` and global `HeadSeq > 2` resets the stale cursor and returns all readable pending items with projected `latest_seq`, matching a run with zero hidden events.
    - After earlier readable event `A` vanishes and `B` shifts to projected `seq = 1`, calling `GET /v1/attention?after_seq=<projEpoch1>:1` resets the stale cursor and returns `B` with projected `latest_seq` and `"epoch": projEpoch2`.
    - `gate.loadErr` returns empty `items` and `log.BaseEpoch`; owners and non-audience principals keep today's global `epoch`/`latest_seq`/`after_seq` behavior.
- **Fences:** `internal/server/projected_seq.go`, `internal/server/projected_seq_test.go`, `internal/server/server.go`, `internal/server/server_test.go`.
- **Criteria:**
  - **c1:** `projectedEventLog` serializes per-caller projection under `projectedSeqMu`, bumps `gen` on non-append-only readability mutations and observed mode switches, and retries across concurrent `Index.Rebuild` (failing closed on exhaustion); `GET /v1/health` and `GET /v1/attention` never reveal hidden events or global sequences to audience callers (or anonymous `/v1/health` callers on hubs with audience sharing) and fail closed on `gate.loadErr`.
  - **c2:** When `!gate.loadErr`, hub-level owners, authenticated principals with `!gate.anyAudienceView()`, and unauthenticated `GET /v1/health` probes on hubs with no audience sharing see today's responses unchanged; a principal with `gate.anyAudienceView()` (even when owning another project) uses the caller-wide projected sequence space across `/v1/health` and `/v1/attention`.

### Task tg-5i: Project per-caller event sequences on `GET /v1/events` SSE streaming (D10 Part 2)

- **After:** tg-5h
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 3 of 3 of `tg-5e` — D10 `GET /v1/events` SSE streaming and end-to-end cursor parity):** Wire `tg-5h`'s `projectedEventLog`, `invalidateProjectedSeq`, and `checkProjectedStreamMode` into `handleEvents` (putting the projected SSE stream loop in `streamProjectedEvents` inside `internal/server/projected_seq.go`) and verify end-to-end `(projEpoch, seq)` parity across `GET /v1/events`, `GET /v1/health`, and `GET /v1/attention`. `handleWebEvents` stays unchanged (continues routing through `eventReadable` with no sequence or cursor fields). Do not edit `internal/index`.
- **Change:**
  - `internal/server/server.go` and `internal/server/projected_seq.go`:
    - **`handleEvents` ([D10](scoped-docs-and-roadmaps.md#audience-event-sequences)).** Derive `p, bound := s.apiReadContext(r)` and `gate := s.buildReadGate(p, bound)`:
      - When `gate.loadErr` is true at connection start, do not subscribe or enter the live loop: capture `curEpoch := s.hub.Epoch()`, write the SSE headers (`200 OK`), emit `event: resync_required` with `{"epoch": curEpoch, "head_seq": 0}` if `hasSince && ((sinceEpoch != "" && sinceEpoch != curEpoch) || sinceSeq > 0)`, flush, and return immediately so the request delivers zero events even if the catalog later recovers.
      - When `!gate.loadErr && !gate.anyAudienceView()`, call `s.invalidateProjectedSeq(p, bound)` and call `sub, err := s.hub.Subscribe(r.Context(), ef, sinceEpoch, sinceSeq, hasSince)` (`defer sub.Cancel()`). Immediately after `Subscribe` succeeds and **before** writing SSE headers, `resync_required`, or `sub.Replay`, rebuild `replayGate := s.buildReadGate(p, bound)`:
        - If `replayGate.loadErr`, write SSE headers (`200 OK`), emit `event: resync_required` with `{"epoch": sub.Epoch, "head_seq": 0}` only if `hasSince && ((sinceEpoch != "" && sinceEpoch != sub.Epoch) || sinceSeq > 0)`, flush, and return immediately with zero delivered events (never emitting `sub.HeadSeq` or `sub.Replay`).
        - If `replayGate.anyAudienceView()`, write SSE headers (`200 OK`), flush, and return cleanly without emitting `sub.HeadSeq` or any global-seq `sub.Replay` frame so the client reconnects in projected audience mode.
        - Otherwise, call `s.invalidateProjectedSeq(p, bound)`, write SSE headers (`200 OK`), emit `event: resync_required` with `{"epoch": sub.Epoch, "head_seq": sub.HeadSeq}` when `sub.ResyncRequired`, replay `sub.Replay` filtered and sanitized with `replayGate` (reusing `replayGate` instead of rebuilding an unchecked gate), and flush.
        In its live loop, on each `ev` from `sub.Live`, rebuild `live := s.buildReadGate(p, bound)`: if `live.loadErr || live.anyAudienceView()`, return cleanly so the client reconnects rather than failing open or observing a global `seq`, and otherwise call `s.invalidateProjectedSeq(p, bound)` and deliver when `s.eventReadable(live, ev)`.
      - When `!gate.loadErr && gate.anyAudienceView()`, delegate to `s.streamProjectedEvents(...)` in `internal/server/projected_seq.go`:
        1. When `len(ef.ForProjects) > 0`, expand `ef.ForTopics` via `s.hub.Index().SubscribedTopics(ef.ForProjects)` (deduplicated, matching `Hub.Subscribe`).
        2. Subscribe first to the unfiltered live bus via `s.hub.Subscribe(r.Context(), index.EventFilter{}, "", 0, false)` (`defer sub.Cancel()`).
        3. Call `log, err := s.projectedEventLog(p, bound, false)`:
           - If `log.LoadErr`, write SSE headers (`200 OK`), emit `event: resync_required` with `{"epoch": log.BaseEpoch, "head_seq": 0}` if `hasSince && ((sinceEpoch != "" && sinceEpoch != log.BaseEpoch) || sinceSeq > 0)`, flush, and return immediately with zero delivered events.
           - If `log.NotProjected`, write SSE headers (`200 OK`), flush, and return cleanly so the client reconnects in non-audience mode.
           - If `err != nil`, return `500 subscribe_failed`.
           - Otherwise set `curEpoch := log.BaseEpoch`, `streamEpoch := log.Epoch`, `visibleHead := log.VisibleHead`, `lastGlobalSeq := log.LastGlobalSeq`, `readable := log.Readable`.
        4. Guard replay and `resyncRequired` strictly on `hasSince` (matching `Hub.Subscribe`): when `!hasSince`, set `resyncRequired = false` and `replay = nil` (no historical replay; wait only for live events after `lastGlobalSeq`). When `hasSince` is true, evaluate `since` / `Last-Event-ID` strictly against `(streamEpoch, visibleHead)`: when `sinceEpoch != "" && sinceEpoch != streamEpoch`, set `resyncRequired = true` with no replay; else when `sinceSeq > visibleHead` (bare or matching `streamEpoch`), set `resyncRequired = true` and replay all events in `readable` matching `ef.Matches(ev)`; else replay events in `readable` with projected `ev.Seq > sinceSeq` matching `ef.Matches(ev)`.
        5. Write SSE headers, emit `event: resync_required` with `{"epoch": streamEpoch, "head_seq": visibleHead}` when `resyncRequired`, write replayed frames with `writeSSEEvent(w, log.Gate.sanitizeEvent(ev))` (preserving `Epoch: streamEpoch` and projected `ev.Seq` in both `id: <streamEpoch>:<seq>` and JSON `epoch`/`seq`), and flush.
        6. In the live loop, on each `ev` from `sub.Live`:
           - If `ev.Seq == 0` (unpersisted live events such as `project.adopted`, `project.updated`, `policy.proposal.*`, `store.reindexed`): if `ev.Epoch != "" && ev.Epoch != curEpoch && ev.Epoch == s.hub.Epoch()`, advance `curEpoch = ev.Epoch` and reset `lastGlobalSeq = 0`; if `!ef.Matches(ev)`, call `if !s.checkProjectedStreamMode(p, bound) { return }` (which marks `st.invalidated = true` under `projectedSeqMu` when `!live.anyAudienceView()`) and skip; otherwise call `logNow, err := s.projectedEventLog(p, bound, false)`; if `err != nil || logNow.LoadErr || logNow.NotProjected`, return cleanly; if `logNow.BaseEpoch != curEpoch`, advance `curEpoch = logNow.BaseEpoch` and reset `lastGlobalSeq = 0`; if `!s.eventReadable(logNow.Gate, ev)`, skip; if `logNow.Epoch != streamEpoch`, emit `event: resync_required` with `{"epoch": logNow.Epoch, "head_seq": logNow.VisibleHead}` and set `streamEpoch = logNow.Epoch`; emit `out := logNow.Gate.sanitizeEvent(ev); out.Epoch = logNow.Epoch; out.Seq = 0; writeSSEEvent(w, out)` and flush.
           - If `ev.Seq > 0` (persisted live events): if `ev.Epoch != curEpoch`, on a stale pre-reindex event (`ev.Epoch != s.hub.Epoch()`) call `if !s.checkProjectedStreamMode(p, bound) { return }` and skip, and otherwise advance `curEpoch = ev.Epoch` and reset `lastGlobalSeq = 0`; else if `ev.Seq <= lastGlobalSeq` (already-counted event queued between `Subscribe` and `EventsSince`), call `if !s.checkProjectedStreamMode(p, bound) { return }` and skip; set `lastGlobalSeq = ev.Seq`; if `!ef.Matches(ev)`, call `if !s.checkProjectedStreamMode(p, bound) { return }` (which marks `st.invalidated = true` under `projectedSeqMu` when `!live.anyAudienceView()`) and skip; otherwise call `logNow, err := s.projectedEventLog(p, bound, false)`; if `err != nil || logNow.LoadErr || logNow.NotProjected || logNow.BaseEpoch != ev.Epoch`, return cleanly so the client reconnects; look up `evProjectedSeq, ok := logNow.ProjectedSeqByGlobal[ev.Seq]`; if `!ok`, skip; if `logNow.Epoch != streamEpoch` (fires on any reindex or any same-epoch non-append-only readability change, including shrinkage on a filtered stream even when `evProjectedSeq` exceeds the previously emitted sequence), emit `event: resync_required` with `{"epoch": logNow.Epoch, "head_seq": logNow.VisibleHead}` first and set `streamEpoch = logNow.Epoch`; then emit `out := logNow.Gate.sanitizeEvent(ev); out.Epoch = logNow.Epoch; out.Seq = evProjectedSeq; writeSSEEvent(w, out)` and flush.
    - **`handleWebEvents`.** Continues routing through `eventReadable` with no sequence or cursor fields added.
- **Tests first:** Write failing SSE tests in `internal/server/server_test.go` covering:
  - Emit visible event 1, hidden non-public roadmap events (`ticket.created`, `roadmap.rename_suspected`, `roadmap.key_vanished`), then visible event 2:
    - `GET /v1/events` without `since`/`Last-Event-ID` (`!hasSince`) performs no historical replay (matching `Hub.Subscribe`), while live delivery and replay via `?since=` / `Last-Event-ID` emit visible events 1 and 2 with a constant `projEpoch` (matching `GET /v1/health` and `GET /v1/attention`), consecutive projected `seq` (`1`, `2`), and SSE `id: <projEpoch>:1`, `id: <projEpoch>:2`, with zero `projEpoch` or `seq` change from hidden events; filtered streams (`?project=` / `?for=`, including `SubscribedTopics` expansion) carry the same caller-wide projected `(projEpoch, seq)` cursors.
  - Same-epoch readability shrinkage:
    - On an open project-filtered stream (`?project=alpha`) that emitted `A` at `(<projEpoch1>, 1)` followed by a readable non-matching event `B` in project `beta` (taking `2`), making `A` unreadable and publishing matching event `C` bumps the caller's projected epoch to `projEpoch2`, emits `event: resync_required` with `{"epoch": projEpoch2, "head_seq": 2}` before `C` (even though `C`'s recomputed `seq` is `2 > 1`), and emits `C` with `(projEpoch2, 2)` matching `GET /v1/health`, `GET /v1/attention`, and `GET /v1/events` replay.
    - Reconnecting to `GET /v1/events` with `A`'s cursor `?since=<projEpoch1>:1` (or `Last-Event-ID: <projEpoch1>:1`) after `A` vanishes and `B` becomes projected `seq = 1` emits `event: resync_required` with `{"epoch": projEpoch2, "head_seq": visibleHead}` rather than treating the old cursor as valid and silently skipping `B`.
  - Mode round-trip on SSE: letting an open project-filtered audience SSE stream observe source mode and close on a non-matching event (`checkProjectedStreamMode`), then switching back to audience mode, bumps `projEpoch` so reconnecting with the pre-switch cursor triggers `resync_required`.
  - Stale / above-head cursors: `?since=old-epoch:1`, raw hub `curEpoch:1`, `?since=2`, or `?since=<projEpoch>:2` when `visibleHead == 1` and global `HeadSeq > 2` emits `event: resync_required` with `{"epoch": projEpoch, "head_seq": 1}` (never global `HeadSeq`), and `sinceSeq > visibleHead` (bare or matching `projEpoch`) replays matching readable events with projected `(projEpoch, seq)`.
  - Catalog load failures and mid-stream mode transitions:
    - `gate.loadErr` at connection start emits `resync_required` with `head_seq: 0` only if `since` is stale, delivers zero events, and closes immediately (never emitting a later event if the catalog recovers).
    - In the non-audience branch, `replayGate.loadErr` or `replayGate.anyAudienceView()` after `Subscribe` (before writing `resync_required` or `sub.Replay`) suppresses `sub.HeadSeq` and global-seq `sub.Replay` frames (failing closed with `head_seq: 0` on `loadErr`, or closing cleanly to force projected reconnect on `anyAudienceView`).
    - Mid-stream `live.loadErr` on an open projected stream closes cleanly rather than skipping and later drifting.
  - Unpersisted live events (`ev.Seq == 0`) preserve `Seq: 0` with `Epoch: logNow.Epoch` and emit `resync_required` if `logNow.Epoch != streamEpoch`.
  - Preservation for non-audience callers: when `!gate.loadErr`, hub-level owners and authenticated principals with `!gate.anyAudienceView()` keep today's global `epoch`, `seq`, `resync_required` `head_seq`, and replay behavior unchanged; a principal owning one project while matching an audience on another receives projected sequences even when filtered to its owned project.
- **Fences:** `internal/server/projected_seq.go`, `internal/server/server.go`, `internal/server/server_test.go`.
- **Criteria:**
  - **c1:** `GET /v1/events` never reveals hidden events or global sequences (SSE `id:`, JSON `epoch`/`seq`, `resync_required` `epoch`/`head_seq`) to audience callers, keeps live and replayed cursors identical to `GET /v1/health` and `GET /v1/attention` across append-only updates, same-epoch shrinkage, mode switches, and reindex, and fails closed on catalog load errors (`gate.loadErr`, `replayGate.loadErr`, `live.loadErr`).
  - **c2:** When `!gate.loadErr`, hub-level owners and authenticated principals with `!gate.anyAudienceView()` keep today's global SSE behavior unchanged; any non-audience stream whose post-`Subscribe` or live gate hits `loadErr` or enters `anyAudienceView()` suppresses global-seq frames and closes cleanly for reconnect.

### Task tg-5f: Show the selected view and approve versions on the Web roadmap page

- **After:** tg-5e
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 6 of 7 — Web):** Build the Web side of gaps 4 and 5:
  - the selected view and its projected metadata on `/roadmap` and `/projects/{slug}/roadmap`;
  - the sidebar `RoadmapCount`;
  - the owner's pending-version cards;
  - the approval route.
- **Designer decision (owner may overturn):** `approved_by` is `human:browser`. That is the value `handleUpstreamTicket` assigns when only an admin human session is present.
- **Change:**
  - All `tg-5e` view-selection helpers (`(*readGate).roadmapViewFor`, `roadmapView`, `viewSource`/`viewAudience`/`viewStateServed`, `(*readGate).projectEntryLinks`, and `(*readGate).itemAllowed`'s public-only audience filter) and `tg-5d` hub/store helpers (`(*Hub).RoadmapEntriesHash`, `(*Hub).AudienceVersionListing`, `(*Hub).ApproveAudienceVersion`, `(*MarkdownStore).LoadSourceVerification`, `store.ErrStaleVersion`) are already on trunk; do not modify `internal/server/policy_api.go` or `internal/server/roadmap_api.go`. `tg-5f` does not depend on `tg-5h` or `tg-5i`.
  - `internal/server/server.go`:
    - **`handleWebRoadmap`.** It renders each project's `gate.roadmapViewFor(slug)` view. Under an audience view (`view.kind == viewAudience`), entries are the source entries allowed by `gate.itemAllowed(policy.ActionRoadmapRead, ...)` (already public-only) followed by `view.version.Snapshot.Entries` when `view.state == viewStateServed && view.version != nil`; `ContentHash` comes from `s.hub.RoadmapEntriesHash` over the projected entry slice (matching `handleListRoadmap`: public source entries with zero `SyncedAt`, served version entries with `SyncedAt = view.version.Publication.PublishedAt`, and `gate.projectEntryLinks` applied) rather than `GetSnapshotHash`; `PublishedAt` is `view.version.Publication.PublishedAt` when `view.state == viewStateServed` (zero otherwise); and `Verification` carries only `Status` and `VerifiedAt` from `view.verification` when `view.state == viewStateServed && view.verification != nil` (never `Reason`, zero when not served). Under a source view (`view.kind == viewSource`), source metadata continues to come from `GetSnapshotHash` and `Verification` loads `s.hub.Store().LoadSourceVerification(slug)` when recorded. Owners (`policy.IsOwnerPrincipal(gate.principal, slug)`) with `s.hasAdminHumanSession(r)` load pending versions via `s.hub.AudienceVersionListing(slug)` and get one card per audience with a pending version, showing its hash, `published_at` and an approve form that carries `content_hash` (keeping the project section visible on `/roadmap` when pending cards exist).
    - **`roadmapReadableCountChecked`.** It counts each visible project's `gate.roadmapViewFor(slug)` view: source entries passing `gate.itemAllowed(policy.ActionRoadmapRead, ...)` (already public-only under an audience view) plus `len(view.version.Snapshot.Entries)` when `view.kind == viewAudience && view.state == viewStateServed && view.version != nil`.
    - **Approval route.** Register `humanGatedWebRoute("POST /ui/roadmap/{slug}/versions/{audience}/approve", s.handleWebRoadmapApprove)` (which enforces `hasAdminHumanSession` and same-origin CSRF via `requireHumanApproval`). The handler calls `s.hub.ApproveAudienceVersion(slug, audience, contentHash, "human:browser")`, returns `409` with a stale-version message on `errors.Is(err, store.ErrStaleVersion)`, and otherwise redirects to `/projects/{slug}/roadmap`.
  - `internal/web/embed.go`: Add the owner audience cards and the view label to the roadmap view model.
  - `internal/web/templates/roadmap.html`: Render the cards with `id="audience-<name>"` and the view label.
- **Tests first:**
  - Approval is refused for a consumer human, an agent token and a cross-origin form post.
  - A stale hash gets 409 and leaves `pending.json`.
  - Approval writes `approved.json` and removes `pending.json`.
  - An audience member's page shows only the selected view, its projected metadata and a matching count.
  - An owner sees pending cards; a non-owner sees none.
- **Fences:** `internal/server/server.go`, `internal/server/server_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/roadmap.html`.
- **Criteria:**
  - **c1:** Only the host administrator approves, and approval of a changed version is refused.
  - **c2:** The Web page and its counts show exactly the selected view.

### Task tg-5g: Add the `roadmap-version` CLI, sync provenance flags and the sharing guide

- **After:** tg-5d
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 7 of 7 — CLI and guide):** Build gap 6's CLI rows and write [`docs/reference/roadmap-sharing.md`](../reference/roadmap-sharing.md).
- **Change:**
  - `internal/cli/roadmap.go`: Add `--repo` and `--revision` to `cmdRoadmapSync`. They set `SourceRepo` and `SourceRevision` only when given. A `409 roadmap_source_mismatch` prints the effective-source remedy. `cmdRoadmap` dispatch is unchanged.
  - `internal/cli/roadmap_version.go` (new): Add `cmdRoadmapVersion` with `list`, `publish`, `request-refresh` and `verify`, exactly as in the design's command table. `publish` parses the file with `parseRoadmapMarkdown` and prints the approval URL when the result is pending.
  - `internal/cli/cli.go`: Add `case "roadmap-version"`.
  - `internal/cli/docs.go`: Add a command-index entry.
  - `docs/reference/roadmap-sharing.md`: Cover the `sharing.yaml` keys, charter publish and read, roadmap source and provenance, publish, approval, verification and refresh workflows over the CLI and API, the owner listing, and the rollback procedure with its covering-rule example.
- **Tests first:**
  - `flapboard roadmap`, `help`, `-h` and `--help` print the roadmap usage.
  - `flapboard roadmap sync` still syncs.
  - `flapboard roadmap version` and `flapboard roadmap verify` list projects of those names.
  - The sync flags send fields only when given.
  - Each `roadmap-version` subcommand works against an `httptest` hub.
  - `flapboard docs --json` lists `roadmap-version`.
- **Fences:** `internal/cli/roadmap.go`, `internal/cli/roadmap_test.go`, `internal/cli/roadmap_version.go`, `internal/cli/roadmap_version_test.go`, `internal/cli/cli.go`, `internal/cli/docs.go`, `docs/reference/roadmap-sharing.md`.
- **Criteria:**
  - **c1:** No existing `flapboard roadmap` invocation changes meaning.
  - **c2:** The guide documents every workflow, and the rollback procedure, that `tg-5` through `tg-5g` ship.

### Task tg-6: Retrieve opted-in public roadmaps without a checkout

- **After:** tg-5g
- **Seat:** build
- **Waits on questions:** none
- **Change:** Connect public-only retrieval of the selected source to normal sync, without independent probing, private credentials, local checkout or new scheduler. Coalesce refresh requests. Keep overlays and linked private files separate. Document enablement and verification failures.
- **Tests first:** Use synthetic upstreams for opt-out, unchanged revision, private conversion, transient failure and restored access.
- **Fences:** `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/roadmap-sharing.md`.
- **Criteria:**
  - **c1:** Public content is transparent across participants only while public handling is enabled and the source remains verifiably public. No private fallback or duplicate polling.
  - **c2:** Verification timestamps, source links and failure state are honest; quiet time alone does not trigger regeneration.

### Task tg-7: Preserve an acyclic graph of attributable ticket dependencies

- **After:** tg-2
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 1 of 4 — model types, declaration pairing/pruning, TG-D9 resolver and link collapse):** Build the pure model types and dependency-resolution/collapse helpers that `tg-7b` (`internal/store`), `tg-7c` (`internal/hub`, `internal/server`), and `tg-7d` (`internal/index`, reference docs) all share. Do not touch `store`, `hub`, `index`, or `server` in this part.
- **Designer decisions (owner may overturn; see [TG-D4](ticket-dependency-graphs.md#record-each-declaration-beside-its-link), [TG-D9](ticket-dependency-graphs.md#resolve-references-the-same-way-everywhere) and [TG-D10](ticket-dependency-graphs.md#validation-store-scans-and-legacy-loop-retention)):** Each link's declaration is an entry in an additive `dependency_declarations` frontmatter list with `target`, `project`, `principal`, `actor` and `declared_at`. `target` equals the paired `depends_on` string byte-for-byte. Declarations stay out of ticket JSON (`json:"-"`) because `(*readGate).sanitizeTicket` in `internal/server/policy_api.go` redacts a fixed list of reference fields and `tg-8` exposes attribution through policy-filtered graph reads. One pure resolver (`DependencyResolver`) implements TG-D9 (canonical ID first, then single alias holder; zero holders is `dangling`, two or more distinct holders is `ambiguous`), and one pure function (`ComputeDependencyLinks`) computes a dependent's collapsed link set for live indexing and reindex, retaining a row for every distinct projected target including dangling/ambiguous references and legacy one-edge self-loops (`depends_on_id == ticket_id`) without silently filtering `selfID`.
- **Change:**
  - `internal/model/model.go`:
    - Add `DependencyDeclaration{Target, Project, Principal, Actor string; DeclaredAt time.Time}` with YAML and JSON keys `target`, `project`, `principal`, `actor` (`omitempty`) and `declared_at`.
    - Add `Ticket.DependencyDeclarations []DependencyDeclaration` with `` `yaml:"dependency_declarations,omitempty" json:"-"` `` so tickets without declarations round-trip with no new YAML key and declarations never leak into ticket JSON.
    - Add attribution constants `AttributionRecorded = "recorded"`, `AttributionUnknown = "unknown"`, `AttributionWithheld = "withheld"`, and resolution type `DependencyResolution` with constants `ResolutionResolved = "resolved"`, `ResolutionDangling = "dangling"`, `ResolutionAmbiguous = "ambiguous"`.
    - Add `PairedDependencyLink{Target, Attribution string; Declaration *DependencyDeclaration}` and `PairDependencyDeclarations(dependsOn []string, decls []DependencyDeclaration) []PairedDependencyLink`: pairs each `dependsOn` entry with the **first** declaration in `decls` whose `Target == entry` (exact string match); ignores duplicate-target declarations and orphan declarations whose `Target` is not in `dependsOn`; returns `AttributionRecorded` with a copy of the declaration or `AttributionUnknown` with `nil`.
    - Add `PruneDependencyDeclarations(dependsOn []string, decls []DependencyDeclaration) []DependencyDeclaration`: keeps at most the first declaration per exact `Target` present in `dependsOn`, dropping orphans and duplicate-target entries; returns `nil` when empty so `omitempty` omits the key.
    - Add `DependencyTicketNode{ID string; Aliases []string}`, `DependencyResolver`, and `NewDependencyResolver(nodes []DependencyTicketNode) *DependencyResolver`:
      - Indexes each node's canonical ID (`ParseTicketID` canonical form when parseable, else trimmed `ID`; skip empty) in a canonical set.
      - Indexes each non-empty alias (trimmed, canonicalized via `ParseTicketID` when parseable, else trimmed) to the set of distinct holding ticket IDs (deduplicating repeated aliases on the same ticket so one ticket listing an alias twice is still a single holder).
      - `(r *DependencyResolver) Resolve(raw string) (targetID string, status DependencyResolution, key string)`: trims `raw` (returning `("", ResolutionDangling, "")` if empty); sets `key` to `ParseTicketID`'s canonical form if parseable, else the trimmed string; returns `(key, ResolutionResolved, key)` if `key` is a canonical ID, else `(holders[0], ResolutionResolved, key)` if `len(holders) == 1`, else `("", ResolutionAmbiguous, key)` if `len(holders) >= 2`, else `("", ResolutionDangling, key)`.
    - Add `ResolvedDependencyLink{DependsOnID string; Resolution DependencyResolution; Attribution string; Declaration *DependencyDeclaration}` and `ComputeDependencyLinks(dependsOn []string, decls []DependencyDeclaration, resolver *DependencyResolver) []ResolvedDependencyLink`:
      - Pairs raw entries via `PairDependencyDeclarations(dependsOn, decls)`, skips empty/whitespace-only entries, resolves each via `resolver.Resolve` (treating a `nil` resolver as empty), and uses `targetID` when `ResolutionResolved` or `key` when `ResolutionDangling`/`ResolutionAmbiguous` as `DependsOnID`.
      - Does **not** filter out `DependsOnID == selfID` (preserving legacy one-edge self-loops for reindex and inspection).
      - Collapses multiple entries that produce the same `DependsOnID` into one link (preserving first-seen order): adopts a declaration if the collapsed entry had none, otherwise keeps the declaration with the earlier `DeclaredAt` (`newDecl.DeclaredAt.Before(curDecl.DeclaredAt)`), breaking ties in favor of the entry appearing earlier in `dependsOn`.
- **Tests first:** Write failing unit tests in `internal/model/model_test.go` covering:
  - YAML round-trip of `Ticket.DependencyDeclarations` with `omitempty` (a ticket without declarations emits no `dependency_declarations` key) and JSON marshaling omitting `DependencyDeclarations`.
  - `PairDependencyDeclarations` and `PruneDependencyDeclarations` for exact-string matching, unknown attribution, orphan declarations, and duplicate declarations sharing a `target` (first in list order pairs, rest ignored/pruned).
  - `DependencyResolver` for canonical ID precedence over alias holders, single alias holder (including slugged/lowercase inputs and repeated alias on one ticket), dangling reference, unparseable raw reference, and two-holder ambiguous alias.
  - `ComputeDependencyLinks` for collapsing multiple references to one target (earliest `declared_at` wins, tie goes to `depends_on` order, undeclared reference does not overwrite a declared one), dangling and ambiguous rows using canonical/trimmed keys, and retention of a legacy self-reference (`A-1` depending on `A-1`, including when named by both `A-1` and an alias of `A-1` collapsing to one row).
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`.
- **Criteria:**
  - **c1:** `DependencyDeclaration` and `Ticket.DependencyDeclarations` round-trip cleanly in YAML with `omitempty` and stay absent from ticket JSON.
  - **c2:** `PairDependencyDeclarations`, `PruneDependencyDeclarations`, `DependencyResolver`, and `ComputeDependencyLinks` enforce TG-D4, TG-D9, and TG-D10 rules (including exact pairing, canonical-then-single-alias resolution, earliest-`declared_at` collapse, and retention of every distinct projected edge including legacy self-loops).

### Task tg-7b: Reserve referenced IDs and expose the locked store dependency graph

- **After:** tg-7
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 2 of 4 — store sequence reservations, locked TG-D9 graph and checked create/update seams):** Implement ID reservation skipping in `nextSequenceLocked` (covering creates and moves without building the dependency graph), plus the locked `DependencyGraph` snapshot and checked create/update seams that `tg-7c` calls. Do not add a move-time dependency graph check and do not modify `hub`, `index`, or `server`.
- **Designer decisions (owner may overturn; see [TG-D9](ticket-dependency-graphs.md#resolve-references-the-same-way-everywhere) and [TG-D10](ticket-dependency-graphs.md#validation-store-scans-and-legacy-loop-retention)):** Separate **allocation reservation** from **dependency-graph validation**. `nextSequenceLocked` reserves all directory names in `projDir` (preserving `tg-9`'s orphan-directory guarantee) plus every moved-from alias and `depends_on` ID matching `wantPrefix` across readable `ticket.md` files, and still skips reserved numbers even when `projDir` does not yet exist (`fs.ErrNotExist`). `MoveTicketIf` and ordinary `CreateTicket` only call `nextSequenceLocked` and never construct or consult `DependencyGraph`. `DependencyGraph` is built only by `CreateTicketChecked`, `UpdateTicketChecked`, and `ResolveDependencyRef`; its scan mirrors `LoadAll`'s ticket-membership rule (skipping whenever `if _, err := os.Stat(ticketPath); err != nil { continue }` for `ticketPath := filepath.Join(tDir, "ticket.md")`), decodes only `ticket.md` via `readTicketMarkdown(ticketPath)` (never passing `tDir`, and never reading comments or `request.yaml`), keys canonical IDs by decoded `t.ID` (so an empty directory without `ticket.md` is never a resolvable ticket), and fails closed if any statted `ticket.md` fails to decode.
- **Change:**
  - `internal/store/store.go` and `internal/store/move_graph.go` (optional new file):
    - Add `reservedSeqsLocked(wantPrefix string) (map[int]bool, error)`: walks project dirs in `s.root` (skipping non-dirs and `.`-prefixed names; empty map if `s.root` does not exist) and ticket dirs in each project (skipping non-dirs and `.`-prefixed names); for each `tDir`, sets `ticketPath := filepath.Join(tDir, "ticket.md")`, skips with `if _, err := os.Stat(ticketPath); err != nil { continue }`, decodes with `readTicketMarkdown(ticketPath)` (skipping unreadable `ticket.md` files so ordinary creates and moves are not blocked by an unrelated corrupt file), and records `num` in `reserved` for every `Aliases` and `DependsOn` entry where `model.ParseTicketID(strings.TrimSpace(entry))` succeeds with `prefix == wantPrefix`.
    - Update `nextSequenceLocked(projDir, wantPrefix string) (int, error)` (used by `CreateTicket`, `CreateTicketChecked`, and `MoveTicketIf`): compute `maxSeq` from parseable directory names in `projDir` matching `wantPrefix` (`maxSeq = 0` when `os.ReadDir(projDir)` returns `fs.ErrNotExist` instead of returning `1` early), call `reservedSeqsLocked(wantPrefix)`, and increment `candidate := maxSeq + 1` while `reserved[candidate]` is true.
    - Add `DependencyGraph` with:
      - `Resolve(raw string) (targetID string, status model.DependencyResolution, key string)` delegating to `model.DependencyResolver`;
      - `HasPath(fromID, wantID string) bool` doing a visited-set BFS/DFS over resolved outgoing links keyed by canonicalized ticket ID (terminating cleanly on pre-existing legacy cycles and diamond paths; returning `true` when `fromID == wantID` or `wantID` is reachable from `fromID`).
    - Add `loadDependencyGraphLocked() (*DependencyGraph, error)`: walks project and ticket dirs with the same skip rules as `LoadAll` (`if _, err := os.Stat(ticketPath); err != nil { continue }` where `ticketPath := filepath.Join(tDir, "ticket.md")`), decodes each with `readTicketMarkdown(ticketPath)` and **returns the error immediately** if any statted `ticket.md` fails to decode; builds `model.NewDependencyResolver` from every decoded ticket's `(tk.ID, tk.Aliases)` and builds the resolved outgoing adjacency map for `HasPath`.
    - Add `(*MarkdownStore).ResolveDependencyRef(raw string) (string, model.DependencyResolution, string, error)`: acquires `s.mu`, calls `g, err := s.loadDependencyGraphLocked()` (returning `"", model.ResolutionDangling, "", err` on error), then binds `targetID, status, key := g.Resolve(raw)` and returns `targetID, status, key, nil` (used by `tg-7c`'s pre-lock `planDependencies`).
    - Add `(*MarkdownStore).CreateTicketChecked(t model.Ticket, check func(g *DependencyGraph, t *model.Ticket) error) (model.Ticket, error)`: shares `CreateTicket`'s validation and allocation under `s.mu`, loads `g, err := s.loadDependencyGraphLocked()` (returning `model.Ticket{}, err` on error) **before** creating `projDir` or `ticketDir` or writing files, allocates `t.ID` via `nextSequenceLocked(projDir, prefix)` and populates `t`'s defaults (`Slug`, `Status`, `Priority`, `CreatedAt`, `UpdatedAt`), runs `check(g, &t)` (if non-nil) **before** `os.MkdirAll(projDir, 0o755)` and `os.MkdirAll(ticketDir, 0o755)` so any refusal leaves zero disk artifacts, then creates `projDir`/`ticketDir`, writes `request.yaml` (if `t.Request != nil`) and `ticket.md` atomically (keeping `markdownWriteFault`), and reloads `attachRequestRecord`. Keep `CreateTicket(t)` untouched in behavior (does not build `DependencyGraph`).
    - Add `(*MarkdownStore).UpdateTicketChecked(id string, mutate func(g *DependencyGraph, t *model.Ticket) error) (model.Ticket, error)`: under `s.mu`, loads `g, err := s.loadDependencyGraphLocked()` (returning `model.Ticket{}, err` on error) and calls `s.updateTicketLocked(id, func(t *model.Ticket) error { return mutate(g, t) })`. Keep `UpdateTicket(id, mutate)` untouched in behavior (does not build `DependencyGraph`).
    - Verify `MoveTicketIf` keeps `t.DependencyDeclarations` untouched on the moved ticket, leaves dependents' `depends_on` files untouched, allocates via `nextSequenceLocked`, and does not build or check `DependencyGraph`.
- **Tests first:** Write failing unit tests in `internal/store/store_test.go` covering:
  - Moving the highest-numbered ticket out of a project and creating a new ticket (or moving another ticket in) skips the moved-from alias ID.
  - A dangling `depends_on` naming the next sequence number (including when the target project directory does not exist yet) causes `nextSequenceLocked` to skip it, while an empty directory without `ticket.md` still reserves its sequence number without becoming a resolvable ticket in `DependencyGraph` (an alias holder for that ID resolves to the holder, matching `LoadAll`).
  - `DependencyGraph.Resolve` (canonical, single alias, dangling, ambiguous) and `HasPath` (direct, multi-hop, diamond without false loop, pre-existing legacy cycle termination without hang).
  - Unreadable `ticket.md` (malformed YAML): `CreateTicketChecked`, `UpdateTicketChecked`, and `ResolveDependencyRef` fail closed with an error without creating `projDir`/`ticketDir` or mutating disk, while ordinary `CreateTicket` and `MoveTicketIf` succeed; a broken/looping symlink `ticket.md` (stat error) is skipped just like `LoadAll`; malformed comments or `request.yaml` in an unrelated ticket do not fail `loadDependencyGraphLocked`.
  - `MoveTicketIf` preserves `DependencyDeclarations` on the moved ticket and leaves dependents' `ticket.md` untouched.
- **Fences:** `internal/store/store.go`, `internal/store/store_test.go`, `internal/store/move_graph.go` (optional new file).
- **Criteria:**
  - **c1:** `nextSequenceLocked` skips numbers held as moved-from aliases or named in any readable ticket's `depends_on` (including for not-yet-created project dirs and alongside empty/orphan dir reservations), and neither `MoveTicketIf` nor ordinary `CreateTicket` constructs `DependencyGraph`.
  - **c2:** `DependencyGraph`, `ResolveDependencyRef`, `CreateTicketChecked`, and `UpdateTicketChecked` enforce TG-D9 resolution and `LoadAll`-parity live-ticket membership under `s.mu`, failing closed on unreadable `ticket.md` files and leaving no disk side effects on refusal.

### Task tg-7c: Validate ticket dependencies and record link declarations in hub and HTTP writes

- **After:** tg-7b
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 3 of 4 — hub dependency validation, declaration writes and HTTP principal wiring):** Wire `tg-7`'s model helpers and `tg-7b`'s locked store seams into `internal/hub` and `internal/server` so creates and updates validate the dependency DAG atomically under `s.mu` and record attributable declarations in canonical `ticket.md`. Do not modify `internal/index` in this part (`tg-7d` updates SQLite indexing and reindex).
- **Designer decisions (owner may overturn; see [TG-D4](ticket-dependency-graphs.md#record-each-declaration-beside-its-link), [TG-D9](ticket-dependency-graphs.md#resolve-references-the-same-way-everywhere) and [TG-D10](ticket-dependency-graphs.md#validation-store-scans-and-legacy-loop-retention)):** Pre-lock `planDependencies` uses `h.store.ResolveDependencyRef` rather than `h.index.GetTicket`, so ambiguous aliases are refused as missing before any self-link check or roadmap materialization. Ordinary creates (zero non-empty `DependsOn` entries) call `h.store.CreateTicket`, ordinary/status-only updates (zero non-empty `AddDependsOn` and `RemoveDependsOn` entries) call `h.store.UpdateTicket`, and `moveTicket` runs no dependency graph check. Every `UpdateTicket` prunes orphan and duplicate-target declarations in memory via `model.PruneDependencyDeclarations`. Checked dependency writes apply adds then removes, then check `g.HasPath(targetID, t.ID)` only for net-new resolved targets remaining in the proposed final link set, printing only `t.ID` and the caller-sent target reference on cycle refusal. `Principal` comes strictly from the bearer token (`s.principalFromRequest(r).ID`), never `X-Actor`; an empty hub `Principal` omits declarations (`unknown` attribution) rather than copying `in.Actor`.
- **Change:**
  - `internal/hub/hub.go`:
    - Add `Principal string` to `CreateTicketInput` and `UpdateTicketInput`. In `FileRequest`, default `in.Ticket.Principal = in.Principal` when `strings.TrimSpace(in.Ticket.Principal) == ""`.
    - Update `plannedDependency`, `planDependencies`, and `resolveDependencyIDs`:
      - Change `plannedDependency` from `{ticket model.Ticket; project, key string}` to `{raw, project, key string}` so every planned entry preserves the caller-sent `raw` token (non-roadmap entries have empty `project`/`key`; roadmap entries carry `project: rmProj, key: rmEntry.RepoKey`). Keep `planDependencies(selfID, defaultProject, scopeProject string, scopeProjects []string, raw []string) ([]plannedDependency, error)`'s signature so `UpdateTicket`'s unmaterialized-roadmap pre-check (`if _, err := h.planDependencies(...); err != nil`) transitions cleanly.
      - In `planDependencies`, split comma-separated raw entries and trim whitespace, dropping empty parts. For each non-empty token `part`, call `targetID, status, _, err := h.store.ResolveDependencyRef(part)` (never `h.index.GetTicket`):
        - On `err != nil`: return `err`.
        - On `model.ResolutionAmbiguous`: return `fmt.Errorf("dependency ticket %q not found", part)`.
        - On `model.ResolutionResolved`: if `selfID != "" && targetID == selfID`, return `fmt.Errorf("ticket %s cannot depend on itself", selfID)`; append `plannedDependency{raw: part}`.
        - On `model.ResolutionDangling`: check `h.index.FindRoadmapEntry(defaultProject, part)` with existing scope, self-repo-key, already-materialized self-ID, and `MaxBodyBytes` checks; if `ErrNotFound`, return `fmt.Errorf("dependency ticket %q not found", part)`; otherwise append `plannedDependency{raw: part, project: rmProj, key: rmEntry.RepoKey}`.
      - Add `type preparedDependency struct { raw, lookup string }` and change `resolveDependencyIDs`'s return type from `([]string, error)` to `([]preparedDependency, error)` (removing its pre-lock `seen[tk.ID]` deduplication so locked `g.Resolve` handles deduplication and preserves every caller-sent `raw` string): for each `dep` in `pending`, if `dep.key != ""` materialize via `h.MaterializeRoadmapEntry` and append `preparedDependency{raw: dep.raw, lookup: tk.ID}`; otherwise append `preparedDependency{raw: dep.raw, lookup: dep.raw}`. Transition both callers (`createTicket` and `UpdateTicket`, the only callers of `resolveDependencyIDs`) to consume `[]preparedDependency` as below.
    - Update `createTicket`:
      - Parse non-empty tokens from `in.DependsOn`. If none, call `h.store.CreateTicket(...)` (ordinary create path, never builds `DependencyGraph`).
      - If non-empty, call `addItems, err := h.resolveDependencyIDs("", in.Project, in.ScopeProject, in.ScopeProjects, in.Actor, in.DependsOn)` and call `h.store.CreateTicketChecked(...)` (with `DependsOn: nil` on the initial `model.Ticket` template): inside the locked callback, iterate `for _, item := range addItems`, resolving each `item.lookup` via `g.Resolve`; refuse `Dangling`/`Ambiguous` as `fmt.Errorf("dependency ticket %q not found", item.raw)` and `targetID == t.ID` as `fmt.Errorf("ticket %s cannot depend on itself", t.ID)`; deduplicate by resolved `targetID` (appending `targetID` to `t.DependsOn` and, when `strings.TrimSpace(in.Principal) != ""`, appending `model.DependencyDeclaration{Target: targetID, Project: t.Project, Principal: strings.TrimSpace(in.Principal), Actor: in.Actor, DeclaredAt: t.CreatedAt}`); run the cycle check `g.HasPath(targetID, t.ID)` over each added target (reporting `t.ID` and `item.raw` if true).
    - Update `UpdateTicket`:
      - Parse non-empty comma-split trimmed tokens into `addTokens` (from `in.AddDependsOn`) and `removeTokens` (from `in.RemoveDependsOn`), removing the existing pre-lock `h.index.GetTicket` loop for `in.RemoveDependsOn`.
      - When both `addTokens` and `removeTokens` are empty, call `h.store.UpdateTicket(...)` (never builds `DependencyGraph`, so status changes never consult the graph) and prune `t.DependencyDeclarations = model.PruneDependencyDeclarations(t.DependsOn, t.DependencyDeclarations)` inside the mutate callback.
      - When either is non-empty, call `addItems, derr := h.resolveDependencyIDs(existing.ID, existing.Project, in.ScopeProject, nil, in.Actor, in.AddDependsOn)` when `len(addTokens) > 0`, and call `h.store.UpdateTicketChecked(...)`: inside the locked callback:
        1. Snapshot `preResolved` from `t.DependsOn` via `g.Resolve`.
        2. Apply adds: iterate `for _, item := range addItems`, resolving each `item.lookup` via `g.Resolve`; refuse `Dangling`/`Ambiguous` as `fmt.Errorf("dependency ticket %q not found", item.raw)` and `targetID == t.ID` as `fmt.Errorf("ticket %s cannot depend on itself", t.ID)`. If an existing entry in `t.DependsOn` already resolves to `targetID`, treat as a no-op keeping the existing entry and declaration. Otherwise append `targetID` to `t.DependsOn`, record a declaration (if `strings.TrimSpace(in.Principal) != ""`, with `Target: targetID`, `Project: t.Project`, `Principal: strings.TrimSpace(in.Principal)`, `Actor: in.Actor`, `DeclaredAt: now`), and record `addedTargets[targetID] = item.raw`.
        3. Apply removes: for each `raw` in `removeTokens`, resolve `rmTarget, rmStatus, rmKey := g.Resolve(raw)`. If `rmStatus == model.ResolutionResolved`, remove every entry in `t.DependsOn` that resolves to `rmTarget`. Otherwise (`Dangling` or `Ambiguous`), remove every non-resolved entry in `t.DependsOn` whose normalized key equals `rmKey`.
        4. Prune `t.DependencyDeclarations = model.PruneDependencyDeclarations(t.DependsOn, t.DependencyDeclarations)` (dropping declarations for removed entries plus any orphans or duplicate-target entries).
        5. Compute `finalResolved` from the remaining `t.DependsOn`. For each `targetID` appended in step 2 that is present in `finalResolved` and absent from `preResolved`, if `g.HasPath(targetID, t.ID)`, return `fmt.Errorf("adding dependency %q on %s would create a dependency cycle", addedTargets[targetID], t.ID)`.
    - Keep `moveTicket` free of any dependency graph check.
  - `internal/server/server.go`:
    - In `createTicketInput` (shared by `handleCreateTicket` and `handleCreateRequest`), set `Principal: s.principalFromRequest(r).ID`.
    - In `handleUpdateTicket`, set `Principal: s.principalFromRequest(r).ID`.
    - Do not derive `Principal` from `X-Actor`; `requireActor` reads `X-Actor` only as informational `Actor`.
- **Tests first:** Write failing tests in `internal/hub/hub_test.go` and `internal/server/server_test.go` (reading canonical declarations from `store.GetTicket` or returned tickets, since `tg-7d` updates SQLite index storage) covering:
  - Concurrent opposing `UpdateTicket` link writes (exactly one succeeds, no cycle written), direct and multi-hop cycle refusal, batch add+remove of a target that already depends on `self` succeeding without false cycle refusal, cycle refusal via an alias printing the caller-sent alias and dependent ID without disclosing intermediate hidden nodes or resolved move destinations, diamond graph allowed, and repairing a legacy loop (including a one-edge self-loop) while keeping unrelated edits working.
  - Ambiguous alias held by two tickets (including one where the dependent itself holds the alias): refused as missing (not self), removable by its exact canonical key, and never triggers roadmap materialization for sibling tokens.
  - Ordinary `CreateTicket` (no `DependsOn`), status-only `UpdateTicket` (no dependency edits), and `MoveTicket` succeeding even when an unrelated ticket's `ticket.md` is unreadable, while a checked dependency write fails closed.
  - Declaration attribution: stable across moves of both dependent and target, no-op re-add (including via alias) preserving original declaration, remove+re-add by a different principal recording new attribution, removal via alias dropping all references to that target and their declarations, orphan/duplicate declaration pruned on next hub write, hub write with empty `Principal` writing no declaration (`unknown`), and `ticket.md` without declarations round-tripping unchanged.
  - HTTP `POST /v1/tickets`, `POST /v1/requests`, and `PATCH /v1/tickets/{id}`: unscoped token with cross-project `X-Actor` records `hub:<name>` as `principal` and sent value as `actor`; jail-less binding token with bound-project `X-Actor` records `participant:<name>` as `principal` and sent value as `actor`; binding token and single-project scoped token omitting `X-Actor` record token-derived `principal` and server-filled `actor`; declarations stay absent from ticket JSON responses.
- **Fences:** `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/server/server.go`, `internal/server/server_test.go`.
- **Criteria:**
  - **c1:** No single or concurrent combination of creates or updates introduces a cycle, self-link, or link to a missing or ambiguous target; batch add+remove validates only net-new links in the proposed final set; refusals disclose only the dependent ID and caller-sent target; ordinary creates, non-dependency updates, and moves never consult `DependencyGraph`.
  - **c2:** Canonical declarations record copied declaring `project`, token-derived `principal` (never `X-Actor`, omitting declaration when empty), and informational effective `X-Actor` as `actor`; declarations remain stable across moves, survive no-op re-adds, drop on removal/prune, and stay absent from ticket JSON.

### Task tg-7d: Index attributable dependency links, recompute moves and reindex, and document the contract

- **After:** tg-7c
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 4 of 4 — SQLite schema, shared per-dependent row writer, move/reindex parity, graph inspection and reference docs):** Persist raw declarations and per-link attribution in SQLite, unify live indexing, move recomputation and two-pass `Rebuild` behind `model.ComputeDependencyLinks`, expose damaged-graph inspection, and document the full contract in `docs/reference/ticket-dependencies.md`.
- **Designer decisions (owner may overturn; see [TG-D4](ticket-dependency-graphs.md#record-each-declaration-beside-its-link), [TG-D9](ticket-dependency-graphs.md#resolve-references-the-same-way-everywhere) and [TG-D10](ticket-dependency-graphs.md#validation-store-scans-and-legacy-loop-retention)):** Bump `targetSchemaVersion` from `"20"` to `"21"`. Store raw declarations in `tickets.dependency_declarations_json` and nullable attribution columns on `ticket_dependencies` (`NULL` for unknown). Replace `MoveTicketAndEvent`'s `UPDATE ticket_dependencies SET depends_on_id = ...` with per-dependent recomputation via the same helper used by `upsertTicketTx` and `Rebuild`. `Rebuild` runs in two passes (all tickets/aliases first, then all `ticket_dependencies` rows) so results are independent of file order, never deletes or repairs canonical links, and retains a row for every distinct projected edge including dangling/ambiguous targets and legacy one-edge and multi-edge loops.
- **Change:**
  - `internal/index/index.go` and `internal/index/retarget.go` (optional new file):
    - Bump `targetSchemaVersion` from `"20"` to `"21"` (updating the existing `schema_version` assertions in `internal/index/index_test.go`).
    - Add `dependency_declarations_json TEXT NOT NULL DEFAULT '[]'` to `tickets` beside `depends_on_json`. Update `upsertTicketTx` (via `upsertTicketRowTx`), `scanTicket` (scanning and unmarshaling `dependency_declarations_json` into `t.DependencyDeclarations`, alongside `request_json` or via `hydrateTicketJSON`), and every `SELECT` query feeding `scanTicket` so indexed `model.Ticket` values round-trip `DependencyDeclarations`.
    - Add nullable `declared_project TEXT`, `declared_principal TEXT`, `declared_actor TEXT`, `declared_at TEXT` columns to `ticket_dependencies` (using SQL `NULL` for unknown attribution; `time.RFC3339Nano` UTC string for `declared_at` when recorded).
    - Implement `loadDependencyResolverTx(tx *sql.Tx) (*model.DependencyResolver, error)` reading `SELECT id, aliases_json FROM tickets` (never `ticket_aliases`, which holds only one holder per alias).
    - Implement the one shared writer `replaceTicketDependenciesTx(tx *sql.Tx, ticketID string, dependsOn []string, decls []model.DependencyDeclaration, resolver *model.DependencyResolver) error`: deletes `ticket_dependencies WHERE ticket_id = ?`, calls `model.ComputeDependencyLinks(dependsOn, decls, resolver)`, and inserts every returned link (every distinct projected target: resolved targets, legacy one-edge self-loops, multi-edge loops, and dangling/ambiguous targets under their canonical or trimmed raw key) with its attribution columns or `NULL`s.
    - Split `upsertTicketRowTx(tx *sql.Tx, t model.Ticket) error` (writing `tickets` and `ticket_aliases`) from `upsertTicketTx(tx *sql.Tx, t model.Ticket) error` (which calls `upsertTicketRowTx`, loads `resolver`, and calls `replaceTicketDependenciesTx`).
    - Update `MoveTicketAndEvent(oldID string, moved model.Ticket, comments []model.Comment, ev model.Event)`:
      - Remove `UPDATE ticket_dependencies SET depends_on_id = ? WHERE depends_on_id = ?`.
      - Collect affected dependent IDs (`id != oldID && id != moved.ID`): every ticket with an existing `ticket_dependencies` row having `depends_on_id = oldID` (covering both direct `oldID` references and multi-hop moved alias references) OR whose `depends_on_json` contains an entry normalizing to `oldID` or `moved.ID`.
      - Delete `oldID`'s rows (`tickets`, `tickets_fts`, `comments`, `ticket_aliases`, `ticket_dependencies WHERE ticket_id = oldID`), upsert `moved` via `upsertTicketRowTx`, insert `comments`, rebuild FTS, load `resolver` once via `loadDependencyResolverTx`, and call `replaceTicketDependenciesTx` for `moved` and for each affected dependent using that dependent's stored `depends_on_json` and `dependency_declarations_json` (never copying or merging declarations from existing `ticket_dependencies` rows).
    - Update `Rebuild(projects, bundles)`: Pass 1 writes projects, every bundle's `upsertTicketRowTx`, comments, and FTS; Pass 2 builds one `model.DependencyResolver` across all loaded bundles and calls `replaceTicketDependenciesTx` for every bundle. Never deletes or modifies canonical links or declarations.
    - Add an inspection method on `*Index` (e.g., `InspectDependencyGraph() (DependencyGraphInspection, error)`) returning:
      - dangling/ambiguous links (`ticket_dependencies` rows whose `depends_on_id` matches no `tickets.id`);
      - cyclic links/edges (including both one-edge self-loops `ticket_id == depends_on_id` and multi-edge cycles in `ticket_dependencies`),
      so damaged legacy stores are explicitly flagged as inspectable after `Rebuild` without failing reindex.
  - `docs/reference/ticket-dependencies.md` (new file):
    - Document the canonical `depends_on` and `dependency_declarations` frontmatter shape, attribution states (`recorded`, `unknown`, and `tg-8`'s `withheld`), the TG-D9 resolver (canonical precedence, single-alias resolution, dangling and ambiguous references), non-reused sequence ID allocation, multi-reference collapse (earliest `declared_at`, tie to `depends_on` order), cycle validation and error scope, damaged-data inspection and repair on reindex, and rollback behavior with pre-tg-7 daemons.
- **Tests first:** Write failing tests in `internal/index/index_test.go` covering:
  - Schema v21 migration/init, `dependency_declarations_json` round-trip through `scanTicket`, and `ticket_dependencies` attribution columns (`recorded` values vs. SQL `NULL` for `unknown`).
  - Live `UpsertTicketAndEvent` + `MoveTicketAndEvent` vs. `Rebuild` exact row-for-row parity across: single move, multi-hop move (`A-1 -> B-1 -> C-1` with a dependent still naming `A-1`), a dependent naming both a moved ticket's old ID and new ID collapsing to one row with the earliest `declared_at` (and tie-breaking by `depends_on` order), a legacy store where moving a ticket turns a reference ambiguous (row becomes dangling under `oldID` without crashing), duplicate declarations pairing only the first, and file-order independence during `Rebuild`.
  - Damaged legacy store after `Rebuild`: dangling target row, ambiguous alias row, one-edge self-loop row (`A-1 -> A-1`, including collapsed canonical+alias self-loop), and multi-edge cycle rows (`A-1 -> B-2 -> A-1`) are all preserved in `ticket_dependencies` and reported by `InspectDependencyGraph` without failing `Rebuild` or deleting canonical links.
- **Fences:** `internal/index/index.go`, `internal/index/index_test.go`, `internal/index/retarget.go` (optional new file), `docs/reference/ticket-dependencies.md` (new file). Tests for `retarget.go` go in `internal/index/index_test.go`.
- **Criteria:**
  - **c1:** Live indexing, `MoveTicketAndEvent`, and two-pass `Rebuild` produce identical `ticket_dependencies` rows and attribution (including multi-hop moves, collapsed multi-references, dangling/ambiguous rows, and legacy one-edge and multi-edge loops), and damaged data remains inspectable and repairable after reindex.
  - **c2:** `docs/reference/ticket-dependencies.md` accurately documents the shipped TG-D4, TG-D9, and TG-D10 contracts and rollback behavior.

### Task tg-8: Expose graph facts and lifecycle subscriptions to agents

- **After:** tg-7d
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 1 of 5 — model types/helpers, canonical subscription sidecar, and `ticket:subscribe` policy action):** Build the pure fulfillment and lifecycle-transition helpers, `TicketGraph` / `LifecycleSubscription` data types, atomic `<ticket dir>/subscriptions.yaml` store persistence, and `policy.ActionTicketSubscribe` action that `tg-8b` (index), `tg-8c` (hub publishing + server SSE/attention redaction and projection), `tg-8d` (HTTP graph & subscription routes), and `tg-8e` (CLI/docs) build on. Do not modify `index`, `hub`, `server`, or `cli` in this part.
- **Designer decisions (owner may overturn; see [TG-D11](ticket-dependency-graphs.md#reading-the-graph-through-the-api-and-cli) and [TG-D12](ticket-dependency-graphs.md#fulfillment-events-and-lifecycle-subscriptions)):** Fulfillment is classified into five states (`fulfilled`, `declined`, `unconfirmed`, `outstanding`, `unknown`), treating a `resolved` human request whose `latest_outcome` fails `RequestFulfilled` as `unconfirmed`. Lifecycle subscriptions live in an atomic write-replace sidecar `<ticket dir>/subscriptions.yaml` beside `ticket.md` (not frontmatter, not `project.yaml`, and not reusing `Project.Topics`), so older daemons ignore and preserve them and `MoveTicketIf` moves them with the ticket directory; `TicketBundle.Subscriptions` carries them for `LoadAll` while keeping them out of `model.Ticket` JSON. `policy.ActionTicketSubscribe = "ticket:subscribe"` is granted by `reporter` and `maintainer` bindings on the subscriber's own project (`viewer` stays read-only), with default allow in `evalBuiltin` for authenticated non-binding principals.
- **Change:**
  - `internal/model/model.go`:
    - Add fulfillment constants (`FulfillmentFulfilled = "fulfilled"`, `FulfillmentDeclined = "declined"`, `FulfillmentUnconfirmed = "unconfirmed"`, `FulfillmentOutstanding = "outstanding"`, `FulfillmentUnknown = "unknown"`) and pure helpers `StatusFulfillment(status string, req *HumanRequest) string` and `DependencyFulfillment(t Ticket) string`:
      - `status == "resolved"` -> `FulfillmentUnconfirmed` when `req != nil && !RequestFulfilled(req.Type, req.LatestOutcome)`, else `FulfillmentFulfilled`;
      - `status == "wontfix" || status == "dismissed"` -> `FulfillmentDeclined`;
      - `status == "closed" || status == "upstreamed"` -> `FulfillmentUnconfirmed`;
      - known non-terminal status (`open`, `triaged`, `in_progress`, `needs_info`, `paused`) -> `FulfillmentOutstanding`;
      - empty or unknown -> `FulfillmentUnknown`.
    - Add canonical lifecycle-transition constants (`TransitionStarted = "started"`, `TransitionPaused = "paused"`, `TransitionDeclined = "declined"`, `TransitionFulfilled = "fulfilled"`, `TransitionReopened = "reopened"`, `TransitionClosed = "closed"`, `TransitionAll = "all"`):
      - `NormalizeLifecycleTransition(raw string) (string, error)`: trims/lowercases and maps aliases (`start`/`starting` -> `started`, `pause`/`pausing` -> `paused`, `decline`/`declining` -> `declined`, `fulfill`/`fulfilling` -> `fulfilled`, `reopen`/`reopening` -> `reopened`, `close`/`closing` -> `closed`, `*` -> `all`), returning an error for any unknown name.
      - `NormalizeLifecycleTransitions(raw []string) ([]string, error)`: requires non-empty input, normalizes each entry, collapses to `[]string{TransitionAll}` if `TransitionAll` is present, otherwise returns sorted unique canonical names.
      - `ClassifyLifecycleTransitions(oldStatus, newStatus string, oldReq, newReq *HumanRequest) []string`: returns `nil` when `oldStatus == newStatus`; otherwise collects every transition whose category was newly entered from outside it (`reopened` when `IsTerminalStatus(oldStatus) && !IsTerminalStatus(newStatus)`, `started` when `oldStatus != "in_progress" && newStatus == "in_progress"`, `paused` when `oldStatus != "paused" && newStatus == "paused"`, `declined` when `StatusFulfillment(oldStatus, oldReq) != FulfillmentDeclined && StatusFulfillment(newStatus, newReq) == FulfillmentDeclined`, `fulfilled` when `StatusFulfillment(oldStatus, oldReq) != FulfillmentFulfilled && StatusFulfillment(newStatus, newReq) == FulfillmentFulfilled`, `closed` when `oldStatus != "closed" && oldStatus != "upstreamed" && (newStatus == "closed" || newStatus == "upstreamed")`), sorted uniquely. Note that `wontfix -> dismissed` does not re-fire `declined` and `closed -> upstreamed` does not re-fire `closed`, while both still match `all` via `statusChanged == true`.
      - `LifecycleSubscriptionMatches(subscribed []string, fired []string, statusChanged bool) bool`: returns `true` when `statusChanged` and `subscribed` contains `TransitionAll`, or when `subscribed` intersects `fired`.
    - Add `LifecycleSubscription{Project string; Transitions []string; Subscriber string; CreatedAt, UpdatedAt time.Time}` with YAML and JSON keys `project`, `transitions`, `subscriber` (`omitempty`), `created_at`, `updated_at`.
    - Add TG-D11 graph response types: `GraphAttribution{State, Project, Principal, Actor string; DeclaredAt *time.Time}`, `GraphNode`, `GraphEdge`, `GraphDeclinedPrerequisite`, `GraphIssue`, `GraphPagination`, and `TicketGraph` with the exact JSON field names settled in [TG-D11](ticket-dependency-graphs.md#reading-the-graph-through-the-api-and-cli).
  - `internal/store/store.go`:
    - Add `Subscriptions []model.LifecycleSubscription` to `TicketBundle`.
    - Add unexported sidecar wrapper `subscriptionsFile{Subscriptions []model.LifecycleSubscription}` (`yaml:"subscriptions"`) and helpers `readSubscriptionsRecord(ticketDir string) ([]model.LifecycleSubscription, error)` (missing `subscriptions.yaml` -> `nil, nil`; malformed YAML -> read error; returns entries sorted by `Project ASC`) and `writeSubscriptionsRecord(ticketDir string, subs []model.LifecycleSubscription) error` (removes `subscriptions.yaml` when `len(subs) == 0`, otherwise writes atomically via `writeFileAtomic`).
    - Populate `TicketBundle.Subscriptions` in `LoadAll` (skipping directories without `ticket.md`, preserving orphan-directory safety). Do **not** read `subscriptions.yaml` inside `loadDependencyGraphLocked` (keeping TG-D10's scan boundary intact) and do **not** attach subscriptions to `model.Ticket`.
    - Add exported store methods under `s.mu`:
      - `ListLifecycleSubscriptions(id string) (string, []model.LifecycleSubscription, error)` (resolves `id` via `findTicketDirLocked` + `readTicketMarkdown` for canonical `ticketID`, reads `subscriptions.yaml`);
      - `SetLifecycleSubscription(id string, sub model.LifecycleSubscription) (string, model.LifecycleSubscription, error)` (validates normalized `sub.Project != ""` and `!= model.InboxProject` and `NormalizeLifecycleTransitions`, resolves ticket directory, upserts entry for `sub.Project` preserving `CreatedAt` on update and bumping `UpdatedAt`, writes `subscriptions.yaml` atomically without touching `ticket.md`);
      - `RemoveLifecycleSubscription(id, project string) (string, bool, error)` (resolves ticket directory, removes matching project entry if present, writes/deletes `subscriptions.yaml` atomically, returns `removed bool` idempotently).
  - `internal/policy/policy.go`:
    - Add `ActionTicketSubscribe = "ticket:subscribe"` and map `"subscribe"`, `"ticket:subscribe"`, `"lifecycle:subscribe"` in `NormalizeAction`.
    - Add `ActionTicketSubscribe` to the `reporter` list in `roleAllowsAction` (`maintainer` inherits it; `viewer` does not).
    - Add `ActionTicketSubscribe` to the default-allow `case` in `evalBuiltin` (for authenticated non-binding principals, matching `ActionTicketComment` / `ActionTicketUpdate`).
  - `docs/reference/policy-bindings.md`: document `ticket:subscribe` under the `reporter` / `maintainer` role table (evaluated against the subscriber's own project alongside `ticket:read` on the target ticket).
- **Tests first:** Write failing unit tests in `internal/model/model_test.go`, `internal/store/store_test.go`, and `internal/policy/policy_test.go` covering:
  - `StatusFulfillment` / `DependencyFulfillment` across all managed and external statuses plus resolved human requests (fulfilled vs. unfulfilled legacy resolution).
  - `NormalizeLifecycleTransitions` (aliases, deduplication, `all` collapse, empty/unknown rejection) and `ClassifyLifecycleTransitions` (single transitions, `resolved -> in_progress` firing `[reopened, started]`, `open -> closed` firing `[closed]` and not `fulfilled`, `wontfix -> dismissed` firing `[]` yet matching `all`, `closed -> upstreamed` firing `[]` yet matching `all`, `open -> triaged` firing `[]` yet matching `all`).
  - Store `SetLifecycleSubscription`, `ListLifecycleSubscriptions`, `RemoveLifecycleSubscription`, idempotent upsert/delete, `ticket.md` unchanged (no `depends_on` or mtime rewrite), survival across `UpdateTicket` and `MoveTicketIf`, `LoadAll` populating `TicketBundle.Subscriptions` while skipping orphan directories without `ticket.md`, and `loadDependencyGraphLocked` ignoring a malformed `subscriptions.yaml`.
  - `Engine.Evaluate` for `ActionTicketSubscribe`: `reporter` and `maintainer` bindings on the subscriber project allow; `viewer` binding and bindings on other projects deny; explicit `deny` and `require_human` rules constrain eligible principals; non-binding authenticated principals receive built-in allow; aliases normalize cleanly.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/store/store.go`, `internal/store/store_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `docs/reference/policy-bindings.md`.
- **Criteria:**
  - **c1:** Fulfillment classification, transition normalization/classification, and `policy.ActionTicketSubscribe` (`reporter`/`maintainer` only on subscriber project; `viewer` denied) satisfy TG-D12 unit tests.
  - **c2:** Canonical `<ticket dir>/subscriptions.yaml` writes atomically without modifying `ticket.md` or `depends_on`, survives ticket updates and moves, loads in `LoadAll` without exposing subscriber lists on `model.Ticket` JSON, and never blocks `loadDependencyGraphLocked`.

### Task tg-8b: Add schema v22 subscription indexing, graph queries, and blocker-filtered attention

- **After:** tg-8
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 2 of 5 — `internal/index` only):** Persist `ticket_lifecycle_subscriptions` in SQLite schema v22, add indexed neighbor+attribution queries for `tg-8d`, wire `lifecycle_subscribers` into `EventFilter.Matches`, and add the new additive `ListAttentionWithBlockerFilter` method with fulfillment-accurate dependency reasons and exact event-time `lifecycle_transition` catch-up while keeping the existing `ListAttention` path **untouched**. Do **not** modify `internal/hub`, `internal/server`, or `internal/cli` in this part — `Hub` event publishing (`unfulfilled_blockers`, `lifecycle_subscribers`, `ticket.dependency_declined`, `ticket.dependency_unfulfilled`) and activating the new attention classifier on `/v1/attention` both land together with `internal/server` projection/redaction and `gate.idReadable` blocker filtering in `tg-8c` so no unredacted payload key or hidden-blocker `dependency_declined` attention item is ever exposed on an intermediate commit.
- **Designer decisions (owner may overturn; see [TG-D11](ticket-dependency-graphs.md#reading-the-graph-through-the-api-and-cli) and [TG-D12](ticket-dependency-graphs.md#fulfillment-events-and-lifecycle-subscriptions)):** Bump `targetSchemaVersion` from `"21"` to `"22"` adding `ticket_lifecycle_subscriptions(ticket_id, project, transitions_json, subscriber, created_at, updated_at)` (and dropping it in the schema reset list). Keep `internal/index` decoupled from `internal/policy` by passing an optional `visibleBlocker func(string) bool` callback into `ListAttentionWithBlockerFilter`, and leave existing `ListAttention` untouched during `tg-8b` so `/v1/attention` does not emit state-derived `dependency_declined` from hidden blockers before `tg-8c` wires `gate.idReadable`. Require exact event-time subscription eligibility (`model.CanonicalProject(ev.Actor) != p` matching default `watch --for`'s `!IncludeSelf` rule, `p` present in the `ticket.status_changed` event's `payload.lifecycle_subscribers` snapshot, AND still matching `sub.Transitions`) for `lifecycle_transition` attention catch-up so neither self-authored transitions nor replacing a subscription's transition list produce spurious attention items.
- **Change:**
  - `internal/index/index.go`:
    - Bump `targetSchemaVersion` from `"21"` to `"22"` (updating the two `schema_version` assertions in `internal/index/index_test.go`) and add `DROP TABLE IF EXISTS ticket_lifecycle_subscriptions` to the schema reset slice in `initSchema`.
    - Add `ticket_lifecycle_subscriptions` table (`PRIMARY KEY (ticket_id, project)`, index `idx_ticket_lifecycle_subs_project (project, ticket_id)`). Clear and repopulate it in `Rebuild` from `b.Subscriptions`; retarget `UPDATE ticket_lifecycle_subscriptions SET ticket_id = ? WHERE ticket_id = ?` inside `MoveTicketAndEvent`.
    - Add index methods:
      - `UpsertLifecycleSubscription(ticketID string, sub model.LifecycleSubscription) error`, `DeleteLifecycleSubscription(ticketID, project string) error`, `ListLifecycleSubscriptions(ticketID string) ([]model.LifecycleSubscription, error)`, and `LifecycleSubscribersForTransitions(ticketID string, fired []string, statusChanged bool) ([]string, error)` (returns sorted unique project slugs whose stored transitions match via `model.LifecycleSubscriptionMatches`).
      - `DependencyEdgesForTickets(ticketIDs []string) ([]IndexedDependencyEdge, error)` (returning `(ticket_id, depends_on_id, declared_project, declared_principal, declared_actor, declared_at)` for both `WHERE ticket_id IN (...)` and `WHERE depends_on_id IN (...)`, including dangling/ambiguous rows) plus `TicketsByIDs(ids []string) (map[string]model.Ticket, error)` so `tg-8d`'s graph builder can load visible nodes, visible neighbor counts, crossing edges, attribution, and bounded upstream walks without N+1 queries.
    - Update `EventFilter.Matches`: when `len(f.ForProjects) > 0` and `ev.Type == "ticket.status_changed"`, match if `slicesIntersects(f.ForProjects, payloadStringSlice(ev.Payload, "lifecycle_subscribers"))` (after existing quarantine and `!f.IncludeSelf` checks).
    - Add `ListAttentionWithBlockerFilter(projects []string, includeResolved bool, visibleBlocker func(string) bool) ([]model.AttentionItem, error)` while leaving existing `ListAttention(projects, includeResolved)` **completely untouched** in `tg-8b` (so existing `handleAttention` continues running the pre-`tg-8` behavior unchanged until `tg-8c` wires `gate.idReadable` and converts `ListAttention` into a thin wrapper):
      - Extend `ListAttentionWithBlockerFilter`'s candidate ticket selection to include tickets in `ticket_lifecycle_subscriptions WHERE project IN (...)`.
      - Use a `LEFT JOIN tickets b ON b.id = d.depends_on_id` per-dependent row map loading `(depends_on_id, exists, b.status, b.updated_at, b.request_json)` so alias-resolved rows, dangling rows, and human-request fulfillment are all exact.
      - Load `ticket.dependency_unfulfilled` (capturing `blocker_id` and timestamp) and `ticket.status_changed` (capturing timestamp, actor, `payload.transitions`, and `payload.lifecycle_subscribers`) events for candidate tickets.
      - Evaluate step `2c` using `model.StatusFulfillment` strictly over blocker rows where `visibleBlocker == nil || visibleBlocker(row.DependsOnID)`: `allFulfilled` is true only when every visible `ticket_dependencies` row exists and classifies as `FulfillmentFulfilled`; emit `dependency_declined` (if any visible declined row updated after watermark), else `all_dependencies_resolved` / `dependency_resolved` (if any visible fulfilled row updated after watermark), else `dependency_unfulfilled` (if a `ticket.dependency_unfulfilled` event after watermark carries a non-empty `blocker_id` permitted by `visibleBlocker` — failing closed on missing/empty `blocker_id` — and `!allFulfilled`). Ignoring hidden blocker rows before computing step `2c` ensures hidden prerequisites neither flip `all_dependencies_resolved` to `dependency_resolved` nor mask steps `3`/`4` on the same ticket.
      - Add exact event-time lifecycle-subscription attention check **before** the `paused`/terminal early return: for non-draft, non-quarantined tickets where `p` currently holds a subscription `sub`, emit `lifecycle_transition` strictly when a `ticket.status_changed` event exists for `t` with `ev.Timestamp.After(watermark)` such that `model.CanonicalProject(ev.Actor) != p` (matching default `watch --for <p>`'s `!IncludeSelf` rule), `slices.Contains(evLifecycleSubscribers, p)` (exact event-time eligibility, matching SSE), **and** `model.LifecycleSubscriptionMatches(sub.Transitions, evTransitions, true)` (still subscribed to that transition). Never infer a transition from `t.Status` and `t.UpdatedAt`.
      - Rank `dependency_declined`, `dependency_unfulfilled`, and `lifecycle_transition` in `reasonRank`.
- **Tests first:** Write failing unit tests in `internal/index/index_test.go` covering:
  - Schema v22 init/migration, live upsert/delete/move vs. `Rebuild` parity for `ticket_lifecycle_subscriptions`, and `DependencyEdgesForTickets` / `TicketsByIDs`.
  - `EventFilter.Matches` for `ticket.status_changed` with `lifecycle_subscribers` (including `paused`, quarantine exclusion, and `!IncludeSelf`).
  - `ListAttentionWithBlockerFilter`: `dependency_declined`, `dependency_resolved`, `all_dependencies_resolved` (including unfulfilled resolved human request blocking `all_dependencies_resolved`, and `visibleBlocker` excluding hidden siblings before computing `allFulfilled` and allowing fallback to steps `3`/`4`), `dependency_unfulfilled` (filtered by `visibleBlocker`), and exact event-time `lifecycle_transition` (proving: (a) a title-only edit never triggers `lifecycle_transition`; (b) a self-authored transition where `model.CanonicalProject(ev.Actor) == p` is suppressed just like default `watch --for <p>`; (c) a project subscribed only to `paused` when `reopened` occurred does NOT receive `lifecycle_transition` after replacing its subscription with `reopened`, because it was absent from that event's `lifecycle_subscribers`; (d) unsubscribing or narrowing transitions drops the item; (e) after `Rebuild` clears `events`, canonical subscriptions survive for subsequent transitions while state-derived `dependency_declined`/`dependency_resolved`/`all_dependencies_resolved` remain computable without fabricating pre-rebuild `lifecycle_transition` items); plus verifying `ListAttention` itself remains unchanged on this commit.
- **Fences:** `internal/index/index.go`, `internal/index/index_test.go`.
- **Criteria:**
  - **c1:** Schema v22 `ticket_lifecycle_subscriptions`, `DependencyEdgesForTickets`, `TicketsByIDs`, and `EventFilter.Matches` have exact live, move, and `Rebuild` parity without touching `Hub` event publishing or existing `ListAttention`.
  - **c2:** `ListAttentionWithBlockerFilter` evaluates fulfillment strictly over `visibleBlocker`-permitted rows and enforces exact event-time `lifecycle_subscribers` eligibility for `lifecycle_transition` catch-up without false positives on non-status edits or subscription replacements.

### Task tg-8c: Publish fulfillment/lifecycle events atomically with server SSE/attention redaction and projection

- **After:** tg-8b
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 3 of 5 — all `internal/hub` status-change publishers + `internal/server` SSE/attention protections landed together):** Replace terminal-equals-fulfilled event publishing and enrich `ticket.status_changed` across **every** hub status-mutation path (`internal/hub/hub.go`, `internal/hub/roadmap.go`, `internal/hub/outbox_gates.go`), add `Hub` lifecycle-subscription CRUD and graph pass-through helpers, and in the **same commit** wire `internal/server` SSE/attention redaction, per-viewer `unfulfilled_blockers` projection (including honest handling of legacy pre-snapshot events), and `handleAttention`'s `gate.idReadable` blocker filter (converting `idx.ListAttention` into a thin wrapper now that `/v1/attention` uses `ListAttentionWithBlockerFilter`). Do not add the new HTTP `/graph` or `/subscriptions` routes yet (`tg-8d` adds them).
- **Designer decisions (owner may overturn; see [TG-D12](ticket-dependency-graphs.md#fulfillment-events-and-lifecycle-subscriptions)):** Keep existing `ticket.dependency_resolved` and `ticket.all_dependencies_resolved` event names only for `fulfilled` transitions; emit `ticket.dependency_declined` on `declined` and `ticket.dependency_unfulfilled` when fulfillment is withdrawn; emit no dependency fulfillment event on `open -> closed` or `open -> upstreamed`. Store an explicit non-nil slice snapshot `unfulfilled_blockers` (JSON `[]` when zero siblings remain) on every new fulfillment event in `Hub`, and in the exact same task have `readGate`: (a) when `unfulfilled_blockers` is present as a non-nil slice, project `ticket.dependency_resolved` vs. `ticket.all_dependencies_resolved` and `payload["all_resolved"]` strictly over viewer-readable entries, delete `unfulfilled_blockers`, and set `payload["scope"] = "visible_only"`; (b) when `unfulfilled_blockers` is absent or non-slice (legacy pre-snapshot event), normalize to `ticket.dependency_resolved`, delete `all_resolved` and `unfulfilled_blockers`, and set `payload["scope"] = "visible_only"` and `payload["snapshot_unavailable"] = true` (neither falsely promoting a visible open sibling nor leaking a hidden sibling). Have `handleEvents` expand and re-check `?type=` after projection, register `lifecycle_subscribers` in `eventPayloadRefs` as `refProject`, require `blocker_id`/`blocker_display_id`/`blocker_status` on all four `ticket.dependency_*` event types and fail closed in `eventReadable` whenever `blocker_id` is missing/empty or `!g.idReadable(blockerID)`, and wire `handleAttention` to `ListAttentionWithBlockerFilter(..., gate.idReadable)`.
- **Change:**
  - `internal/index/index.go`:
    - Now that `handleAttention` switches to `ListAttentionWithBlockerFilter(..., gate.idReadable)` in this same commit, replace the legacy `ListAttention` body with a thin wrapper calling `idx.ListAttentionWithBlockerFilter(projects, includeResolved, nil)` so there is no duplicate pre-`tg-8` code left behind.
  - `internal/hub/hub.go`:
    - Add `ListAttentionWithBlockerFilter(projects []string, includeResolved bool, visibleBlocker func(string) bool) ([]model.AttentionItem, error)` delegating to `h.index.ListAttentionWithBlockerFilter`.
    - Extract two shared `Hub` helpers (removing `notifyDependentsUnblocked` completely):
      - `enrichStatusChangePayload(payload map[string]any, updated model.Ticket, oldStatus string, oldReq *model.HumanRequest)`: computes `fired := model.ClassifyLifecycleTransitions(oldStatus, updated.Status, oldReq, updated.Request)`, `oldFul := model.StatusFulfillment(oldStatus, oldReq)`, `newFul := model.DependencyFulfillment(updated)`; sets `payload["transitions"] = fired`, `payload["fulfillment"] = newFul`, `payload["previous_fulfillment"] = oldFul`; when `!updated.Draft`, queries `h.index.LifecycleSubscribersForTransitions(updated.ID, fired, true)` and, if non-empty, sets `payload["lifecycle_subscribers"] = subs` (even when `updated.Status == "paused"`).
      - `notifyDependentsFulfillmentChanged(updated model.Ticket, oldFul, newFul, actor string)`:
        - Only runs when `oldFul != newFul` and (`newFul == FulfillmentFulfilled` || `newFul == FulfillmentDeclined` || `oldFul == FulfillmentFulfilled`).
        - For each non-terminal direct dependent from `h.index.DependentTickets(updated.ID)`:
          - When `newFul == FulfillmentFulfilled`: inspect all `ticket_dependencies` rows of `dep` (via index, never raw `dep.DependsOn`); initialize `unfulfilledBlockers := make([]string, 0)` (explicit non-nil slice so JSON always marshals `[]`, never `null`/omitted), append every row's `depends_on_id` that does not resolve to an existing ticket with `DependencyFulfillment == FulfillmentFulfilled`, and set `allFulfilled := len(unfulfilledBlockers) == 0`; emit `ticket.all_dependencies_resolved` or `ticket.dependency_resolved` with `blocker_id`, `blocker_display_id`, `blocker_status`, `all_resolved: allFulfilled`, `fulfillment: newFul`, `previous_fulfillment: oldFul`, and internal snapshot `unfulfilled_blockers: unfulfilledBlockers`.
          - When `newFul == FulfillmentDeclined`: emit `ticket.dependency_declined` with `blocker_id: updated.ID`, `blocker_display_id: updated.DisplayID()`, `blocker_status: updated.Status`, `all_resolved: false`, `fulfillment: newFul`, `previous_fulfillment: oldFul`.
          - When `oldFul == FulfillmentFulfilled` (and `newFul != FulfillmentDeclined`): emit `ticket.dependency_unfulfilled` with `blocker_id: updated.ID`, `blocker_display_id: updated.DisplayID()`, `blocker_status: updated.Status`, `all_resolved: false`, `fulfillment: newFul`, `previous_fulfillment: oldFul`.
    - Call `enrichStatusChangePayload` and `notifyDependentsFulfillmentChanged` in:
      - `UpdateTicket` (capturing `oldReq := existing.Request` alongside `oldStatus`);
      - `UpstreamTicket` (capturing `oldStatus := existing.Status` and `oldReq := existing.Request`; when `updated.Status != oldStatus`, after publishing `ticket.upstreamed`, append and publish a companion enriched `ticket.status_changed` event with `from`/`to` plus `enrichStatusChangePayload` and call `notifyDependentsFulfillmentChanged(updated, oldFul, newFul, approvedBy)`).
    - Add hub methods:
      - `SetLifecycleSubscription(ticketID, project string, transitions []string, principal string) (string, model.LifecycleSubscription, error)` (validates adopted non-`inbox` project via `h.store.GetProject`, writes canonical sidecar first via `h.store.SetLifecycleSubscription`, then updates SQLite via `h.index.UpsertLifecycleSubscription`);
      - `RemoveLifecycleSubscription(ticketID, project string) (string, bool, error)` (canonical store first, then SQLite);
      - `ListLifecycleSubscriptions(ticketID string) (string, []model.LifecycleSubscription, error)`;
      - Pass-through graph data helpers (`DependencyEdgesForTickets`, `TicketsByIDs`) for `tg-8d`.
  - `internal/hub/roadmap.go`:
    - In `(*Hub).reconcileMaterializedRoadmapDiff`'s updated-entry loop (~line 795): capture `oldReq := tk.Request`; when `updated.Status != oldStatus`, call `h.enrichStatusChangePayload(payload, updated, oldStatus, oldReq)` before `UpsertTicketAndEvent`, and replace the `notifyDependentsUnblocked` call (~line 818) with `h.notifyDependentsFulfillmentChanged(updated, oldFul, newFul, "system")`.
    - In `(*Hub).reconcileMaterializedRoadmapDiff`'s vanished-entry loop (~line 896): capture `oldReq := tk.Request`; when `updated.Status != oldStatus`, call `h.enrichStatusChangePayload(payload, updated, oldStatus, oldReq)` before `UpsertTicketAndEvent` and call `h.notifyDependentsFulfillmentChanged(updated, oldFul, newFul, "system")` after publishing `statusEv` (so a previously `resolved` roadmap ticket vanishing to `needs_info` emits `reopened` to subscribers and `ticket.dependency_unfulfilled` to dependents).
  - `internal/hub/outbox_gates.go`:
    - In `(*Hub).transitionLifecycle` (~line 231, used by `DeclineQuarantinedTicket` and `DeclineBuildTicket`): capture `oldStatus := existing.Status` and `oldReq := existing.Request`; after publishing `eventType` (`ticket.declined`), when `updated.Status != oldStatus`, append and publish a companion enriched `ticket.status_changed` event (`from`, `to`, plus `h.enrichStatusChangePayload`) and call `h.notifyDependentsFulfillmentChanged(updated, oldFul, newFul, actor)`.
  - `internal/server/policy_api.go`:
    - Add `"lifecycle_subscribers": refProject` to `eventPayloadRefs`.
    - Update `(*Server).eventReadable(g, ev)`: for `ticket.dependency_resolved`, `ticket.all_dependencies_resolved`, `ticket.dependency_declined`, and `ticket.dependency_unfulfilled`, extract `blockerID := strings.TrimSpace(...)` from `ev.Payload["blocker_id"]` and return `false` if `blockerID == "" || !g.idReadable(blockerID)` (failing closed on missing/empty `blocker_id` rather than relying on `refReadable`'s empty-string pass-through).
    - Update `(*readGate).sanitizeEvent(ev)` (calling a helper `projectDependencyEvent`):
      - For `ticket.dependency_resolved` and `ticket.all_dependencies_resolved`: check whether `ev.Payload["unfulfilled_blockers"]` is present and holds a non-nil slice (`[]string` or `[]any`, explicitly distinguishing `[]` from absent/`nil`):
        - If snapshot present: filter entries through `g.refReadable(refTicket, id)` to compute `visibleAllResolved := len(visibleUnfulfilled) == 0`; set `ev.Type = "ticket.all_dependencies_resolved"` if `visibleAllResolved` else `"ticket.dependency_resolved"`, set `ev.Payload["all_resolved"] = visibleAllResolved`, set `ev.Payload["scope"] = "visible_only"`, and delete `"unfulfilled_blockers"`.
        - If snapshot absent (legacy pre-snapshot persisted event): normalize `ev.Type = "ticket.dependency_resolved"`, delete `"all_resolved"` and `"unfulfilled_blockers"`, and set `ev.Payload["scope"] = "visible_only"` and `ev.Payload["snapshot_unavailable"] = true`.
      - For `ticket.dependency_declined` and `ticket.dependency_unfulfilled`: set `ev.Payload["scope"] = "visible_only"` and delete `"unfulfilled_blockers"` if present.
  - `internal/server/server.go`:
    - Update `handleEvents`: when `ef.Types` names `"ticket.dependency_resolved"` or `"ticket.all_dependencies_resolved"`, remember the caller's original `requestedTypes` and pass both types into `ef.Types` for subscription/replay; after `sanitizeEvent` projects `ev.Type`, skip `ev` if `len(requestedTypes) > 0 && !slices.Contains(requestedTypes, ev.Type)`.
    - Update `handleAttention`: call `s.hub.ListAttentionWithBlockerFilter(forProjs, incResolved, gate.idReadable)` so hidden prerequisites are excluded before dependency attention classification and never mask non-dependency reasons.
- **Tests first:** Write failing tests in `internal/hub/hub_test.go`, `internal/hub/roadmap_test.go`, `internal/server/policy_api_test.go`, and `internal/server/server_test.go` covering:
  - Hub fulfillment events: declining (`wontfix`/`dismissed`) emits `ticket.dependency_declined` (never `dependency_resolved` or `all_dependencies_resolved`) and never alters downstream status; closing/upstreaming (`open -> closed`, `open -> upstreamed`) emits no fulfillment success event; fulfilling the last outstanding prerequisite emits `ticket.all_dependencies_resolved` with explicit empty `[]` `unfulfilled_blockers` only when no sibling is dangling, declined, unconfirmed, or outstanding (and populates `unfulfilled_blockers` when siblings remain unfulfilled); reopening a fulfilled prerequisite emits `ticket.dependency_unfulfilled`; an independently completed (`resolved`) dependent receives no event; shared prerequisite notifies each direct dependent once without duplication.
  - All status-change publishers: `UpdateTicket`, `reconcileMaterializedRoadmapDiff` updates (including status change to `resolved` / `wontfix` and vanished key to `needs_info` in `roadmap_test.go`), `DeclineQuarantinedTicket` / `DeclineBuildTicket` (via `transitionLifecycle`), and `UpstreamTicket` all emit enriched `ticket.status_changed` (`transitions`, `fulfillment`, `previous_fulfillment`, `lifecycle_subscribers`, including `paused`) and run `notifyDependentsFulfillmentChanged`; `resolved -> in_progress` emits one event listing `[reopened, started]`.
  - End-to-end SSE and attention non-disclosure:
    - triggering blocker hidden (or missing/empty `blocker_id`) -> all four `ticket.dependency_*` events suppressed (fail closed) on live and replay;
    - visible blocker fulfills while a hidden sibling prerequisite is still `open` -> restricted viewer receives `ticket.all_dependencies_resolved` (`all_resolved: true`, `scope: "visible_only"`, with NO `unfulfilled_blockers` key on the wire) on both live and replay (including with `?type=ticket.all_dependencies_resolved`) and `all_dependencies_resolved` in `/v1/attention`, identical to when no hidden sibling exists, while an unrestricted hub viewer receives `ticket.dependency_resolved` (`all_resolved: false`);
    - visible sibling still `open` at `seq=10` and later fulfills at `seq=20` -> replaying from `since=0` still delivers `seq=10` as `ticket.dependency_resolved` (`all_resolved: false`) and `seq=20` as `ticket.all_dependencies_resolved` (`all_resolved: true`);
    - legacy pre-snapshot replay (persisted `ticket.dependency_resolved` or `ticket.all_dependencies_resolved` event lacking `unfulfilled_blockers`) -> normalizes to `ticket.dependency_resolved` with `all_resolved` omitted, `scope: "visible_only"`, and `snapshot_unavailable: true` (never falsely promoted to `ticket.all_dependencies_resolved` when a visible sibling was open, and never leaking a hidden sibling);
    - `lifecycle_subscribers` strips undiscoverable co-subscribers on `/v1/events` and revokes delivery immediately when target ticket read access is removed.
- **Fences:** `internal/index/index.go`, `internal/index/index_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`, `internal/hub/outbox_gates.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/server/server.go`, `internal/server/server_test.go`.
- **Criteria:**
  - **c1:** No rejection, unconfirmed close/upstream, or unfulfilled legacy-resolved human request announces fulfillment; every hub status-mutation path (`UpdateTicket`, `reconcileMaterializedRoadmapDiff` updates/removals, `DeclineQuarantinedTicket`/`DeclineBuildTicket` via `transitionLifecycle`, `UpstreamTicket`) emits enriched `ticket.status_changed` for eligible subscribers and exact direct-dependent fulfillment events without altering downstream statuses or creating dependencies.
  - **c2:** Neither `unfulfilled_blockers` nor hidden blockers or undiscoverable co-subscribers are ever exposed on `/v1/events` (live, replay, legacy pre-snapshot replay, or `?type=`-filtered) or `/v1/attention`.

### Task tg-8d: Serve policy-filtered graph reads and lifecycle subscription HTTP routes

- **After:** tg-8c
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 4 of 5 — HTTP `/graph` and `/subscriptions` routes):** Implement `GET /v1/tickets/{id}/graph`, `GET/PUT/DELETE /v1/tickets/{id}/subscriptions`, edge attribution (`recorded`/`unknown`/`withheld`), and bounded visible-only declined-path propagation. Do not edit CLI or docs in this part.
- **Designer decisions (owner may overturn; see [TG-D11](ticket-dependency-graphs.md#reading-the-graph-through-the-api-and-cli) and [TG-D12](ticket-dependency-graphs.md#fulfillment-events-and-lifecycle-subscriptions)):** All graph reads and subscription lookups use `readGate.ticketIDReadable` and return uniform `404 not_found` on denial. Edge attribution is `unknown` when undeclared, `recorded` only when `refReadable(refProject, d.Project) && refReadable(refActor, d.Principal) && refReadable(refActor, d.Actor)` all succeed, and all-or-nothing `withheld` (all four declaration fields omitted) when any check fails. Upstream declined-path propagation walks only `allowsTicket`-permitted nodes, stops at `fulfilled` nodes, and is bounded at 500 visible nodes and depth 32.
- **Change:**
  - `internal/server/policy_api.go`:
    - Add `(*readGate).redactGraphAttribution(decl *model.DependencyDeclaration) model.GraphAttribution`: returns `{State: model.AttributionUnknown}` when `decl == nil`; `{State: model.AttributionRecorded, Project, Principal, Actor, DeclaredAt}` when `g.refReadable(refProject, decl.Project) && g.refReadable(refActor, decl.Principal) && g.refReadable(refActor, decl.Actor)`; otherwise `{State: model.AttributionWithheld}` with all declaration fields zero/omitted.
    - Add `(*readGate).redactLifecycleSubscription(sub model.LifecycleSubscription) model.LifecycleSubscription`: copies `sub` and blanks `Subscriber` when `!g.refReadable(refActor, sub.Subscriber)`.
  - `internal/server/graph_api.go` (new file) and `internal/server/server.go`:
    - Register routes in `registerRoutes`:
      - `GET /v1/tickets/{id}/graph` (`requireAuth`)
      - `GET /v1/tickets/{id}/subscriptions` (`requireAuth`)
      - `PUT /v1/tickets/{id}/subscriptions` (`requireAuth`)
      - `DELETE /v1/tickets/{id}/subscriptions` (`requireAuth`)
    - Implement `handleGetTicketGraph` (using a server helper `buildTicketGraph(gate *readGate, rawID, direction string, limit int, cursor string)` so `tg-10` can reuse it with `newWebReadGateForRequest`):
      - Parse and validate `direction` (`both`|`upstream`|`downstream`, default `both`, else `400 invalid_direction`), `limit` (`1..100`, default `100`, else `400 invalid_limit`), and `cursor` (empty or parseable canonical ticket ID via `model.ParseTicketID` without slug, else `400 invalid_cursor`).
      - Check `gate.ticketIDReadable(rawID)` and load canonical root ticket; uniform `404 not_found` (`fmt.Sprintf("ticket %q not found", rawID)`) on miss/denial.
      - Load root's direct edges via `s.hub.DependencyEdgesForTickets`, filter to visible tickets (`gate.allowsTicket`) per requested `direction`, deduplicate neighbor IDs, sort lexicographically (`id ASC`), apply `id > cursor`, slice to `limit` setting `pagination.has_more` and `pagination.next_cursor`.
      - Compute visible-only `upstream_count`, `downstream_count`, `upstream_expanded`, `downstream_expanded` for each returned node, apply `gate.redactRequest(srcTicket)` to each source `model.Ticket` before constructing its `GraphNode` and copy the returned ticket's `Request` into the node, collect deduplicated visible edges between returned nodes (including any legacy self-loop on root when `cursor == ""`) with `gate.redactGraphAttribution`, and sort edges by `(from ASC, to ASC)`.
      - Run the bounded visible-only upstream walk from `root.ID` (max 500 visible visited nodes, max depth 32): stop propagating problems past any `FulfillmentFulfilled` node; deduplicate diamond paths while tracking the active DFS stack to report visible `cycle` issues; record `dangling_reference` issues only when `gate.prefixReadable` permits the dangling key's project prefix; collect deduplicated `declined_prerequisites` sorted by `(depth ASC, id ASC)`.
      - Set `scope: "visible_only"`, `upstream_scan_complete`, `incomplete_reasons` (sorted unique subset of `"paginated"`, `"collapsed_neighbors"`, `"traversal_limit"`, `"dangling_reference"`, `"cycle"`), and `complete`.
    - Implement `handleListSubscriptions`, `handlePutSubscription`, and `handleDeleteSubscription`:
      - `GET`: check `gate.ticketIDReadable(rawID)` -> uniform `404`, return visible subscriptions (`gate.allowsProjectDiscover(sub.Project)`) passed through `gate.redactLifecycleSubscription`, sorted by `project ASC`.
      - `PUT` / `DELETE`: `requireActor` -> decode/validate body/query (`transitions` non-empty & valid on `PUT`, else `400 invalid_transitions`) -> `gate.ticketIDReadable(rawID)` (`404 not_found`) -> resolve `project` (explicit, else `scopeProject(r)`, else `model.CanonicalProject(actor)`; reject empty or `inbox` with `400 invalid_project`) -> check explicit `boundProjects(r)` (`403 scope_denied`) -> `enforceActionPolicy(w, r, policy.ActionTicketSubscribe, policy.Resource{Project: subProject, TicketID: t.ID})` -> call `s.hub.SetLifecycleSubscription` (passing `s.principalFromRequest(r).ID`) / `RemoveLifecycleSubscription` -> return `200 OK` with redacted subscription / `{ticket_id, project, removed}`.
- **Tests first:** Write failing HTTP tests in `internal/server/policy_api_test.go` and `internal/server/server_test.go` covering:
  - `GET /v1/tickets/{id}/graph`: isolated ticket (`complete: true`), 1-level expansion distinguishing collapsed neighbors from empty plans, pagination across >100 (or `limit=2`) visible neighbors in stable `id ASC` order with `cursor` continuation, diamond graph deduplication (shared prerequisite once, no false cycle), crossing link between returned neighbors, deep declined prerequisite propagation stopping at a fulfilled ticket (and reappearing on reopen, while expanding the fulfilled ticket still shows its own declined prerequisite), hidden intermediate never bridging two visible tickets or leaking via counts/issues/cursors, damaged legacy dangling (discoverable prefix flagged, hidden prefix omitted) and cycle (terminates and flags `cycle`), and uniform `404` on unreadable root or moved-from alias.
  - Link attribution on `GET /v1/tickets/{id}/graph`: `recorded` when project/principal/actor all readable; `unknown` when undeclared; all-or-nothing `withheld` (no `project`, `principal`, `actor`, or `declared_at`) when any one of declaring `project` (e.g. moved from hidden project), `principal` (`project:hidden`), or `actor` (`project:hidden/agent`) is unreadable — never `unknown`.
  - Lifecycle subscriptions over HTTP: eligible `reporter`/`maintainer` subscribing to individual transitions and `all` on a readable cross-project ticket without adding `depends_on`; `viewer` refused `403`; unreadable target ticket returns uniform `404`; out-of-bounds subscriber project returns `403`; `GET /subscriptions` filters undiscoverable subscribers and redacts unreadable `subscriber` principals; replacing a subscription's transition list from `paused` to `reopened` does not retroactively surface an earlier `reopened` event in `/v1/attention`.
- **Fences:** `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/server/graph_api.go` (new file), `internal/server/server.go`, `internal/server/server_test.go`.
- **Criteria:**
  - **c1:** `GET /v1/tickets/{id}/graph` is bounded (`<= 100` visible neighbors/page, bounded upstream scan), deduplicated, honest about incompleteness (`scope: "visible_only"`, `complete`, `incomplete_reasons`), stops problem propagation at fulfilled boundaries, and distinguishes `recorded`, `unknown`, and all-or-nothing `withheld` attribution without disclosing hidden nodes or inferred links.
  - **c2:** Eligible subscribers can manage lifecycle subscriptions on readable tickets via `GET/PUT/DELETE /v1/tickets/{id}/subscriptions` without creating dependencies, with hidden subscribers/principals redacted and exact event-time catch-up parity.

### Task tg-8e: Add CLI graph and subscription commands and document the contracts

- **After:** tg-8d
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 5 of 5 — CLI commands, Goldfish registry, and reference docs):** Expose `tg-8d`'s routes in the CLI and update `docs/reference/ticket-dependencies.md` to document the shipped graph read, fulfillment event, attribution `withheld`, and lifecycle subscription contracts.
- **Change:**
  - `internal/cli/cli.go` and `internal/cli/docs.go`:
    - Register `graph`, `subscribe`, and `unsubscribe` in `Run` dispatch, usage text, and `commandRegistry` (`internal/cli/docs.go`, keeping `flapboard docs` / `flapboard __schema` discovery tests green).
    - Implement `cmdGraph`: `flapboard graph <id> [--direction both|upstream|downstream] [--limit 1..100] [--cursor <id>] [--json]` calling `GET /v1/tickets/{id}/graph`. Pass raw JSON through on `--json`. In text mode, render root summary, `Scope: visible_only`, completeness/incomplete reasons, upstream/downstream neighbors with status/fulfillment/counts, edges with `recorded`/`unknown`/`withheld` attribution, `declined_prerequisites`, `issues`, and a copyable `--cursor` continuation hint when `pagination.has_more` is true. Map a plain `404` (empty error code) via `dedicatedRouteSkewError`.
    - Implement `cmdSubscribe` (and `unsubscribe` alias): `flapboard subscribe <id> [--project <slug>] [--on <t1,t2|all>] [--list] [--remove] [--json]`, defaulting `--project` from `FLAPBOARD_PROJECT` / `model.CanonicalProject(FLAPBOARD_ACTOR)` when omitted, calling `GET`/`PUT`/`DELETE /v1/tickets/{id}/subscriptions`. Reject missing `--on` on subscribe before making a request; map plain `404` (empty error code) via `dedicatedRouteSkewError` without ever falling back to `watchers` or `depends_on`.
  - `docs/reference/ticket-dependencies.md`:
    - Update the attribution table to document shipped `withheld` behavior (exact three-field `readGate` check and all-or-nothing omission).
    - Document the five-state fulfillment table, downstream dependency events (`ticket.dependency_resolved`, `ticket.all_dependencies_resolved`, `ticket.dependency_declined`, `ticket.dependency_unfulfilled`) and attention reasons, hidden-blocker suppression and visible-only `all_resolved` projection, `GET /v1/tickets/{id}/graph` query params/pagination/schema, canonical `<ticket dir>/subscriptions.yaml` sidecar (schema v22, rollback/move/reindex, and exact event catch-up vs. post-rebuild current-state refresh), `ticket:subscribe` policy action, `GET/PUT/DELETE /v1/tickets/{id}/subscriptions`, and `flapboard graph` / `subscribe` / `unsubscribe` CLI usage and version-skew behavior.
- **Tests first:** Write failing tests in `internal/cli/cli_test.go` covering:
  - `flapboard graph` text and `--json` output (including `recorded`, `unknown`, `withheld` attribution labels, declined paths, collapsed/incomplete notices, and `--cursor` continuation hint) plus plain-`404` version-skew error.
  - `flapboard subscribe` (`--on`, `--list`, `--remove`) and `flapboard unsubscribe` end-to-end against a test server, missing `--on` client-side refusal, and plain-`404` version-skew error confirming zero fallback requests to `/watchers` or `/v1/tickets/{id}`.
  - Goldfish command registry parity tests (`docs` / `__schema` / `--help`).
- **Fences:** `internal/cli/cli.go`, `internal/cli/docs.go`, `internal/cli/cli_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** Agents can inspect bounded, policy-filtered dependency graphs (`flapboard graph`) and manage lifecycle subscriptions (`flapboard subscribe` / `unsubscribe`) from the CLI in text and `--json` modes, with plain-`404` version-skew reporting and no unsafe fallback.
  - **c2:** `docs/reference/ticket-dependencies.md` accurately documents the shipped TG-D11 and TG-D12 contracts, routes, CLI flags, events, and rollback behavior.

### Task tg-9: Support human requests as ordinary tickets

- **After:** tg-2
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 1 of 5: model types and canonical record files):** Build the request and response data types, their validators, the derived `latest_outcome`, and the store's write-once record files. Later parts build on this: `tg-9b` (hub entry points, `resolved` guard and index), `tg-9c` (the `request:maintain` policy action), `tg-9d` (HTTP routes, `PATCH` fallback and redaction) and `tg-9e` (CLI and reference docs). This part adds no route, hub entry point, policy action or index column.
- **Designer decisions (owner may overturn; see [TG-D5 to TG-D8](ticket-dependency-graphs.md#recording-requests-and-responses)):** A request is an ordinary ticket with a write-once `request.yaml` record. A response is an ordinary comment with a write-once `responses/<comment ULID>.yaml` record. Both are written only through two dedicated routes (`tg-9d`). `latest_outcome` is derived from the response on the highest comment sequence number and guards `resolved` (`tg-9b`). `request:maintain` is a fallback after `ticket:update` refuses, only on ticket `PATCH`, only for a matching binding requester, and only when every body key is a request field; only a qualifying pair grants it (`tg-9c`, `tg-9d`). Designer note (owner may overturn): the work is split into five parts so each fits one `build` seat, after a build run reported the single task as larger than one seat. The design contract is unchanged.
- **Change:** Build the record half of [Recording requests and responses](ticket-dependency-graphs.md#recording-requests-and-responses).
  - `internal/model/model.go`:
    - Add `HumanRequest{Type, Requester string; FiledAt time.Time; LatestOutcome string}` with YAML keys `type`, `requester`, `filed_at` and JSON keys `type`, `requester`, `filed_at`, `latest_outcome`. `LatestOutcome` is `yaml:"-"`: it is derived, never written.
    - Add `RequestResponse{Outcome, Respondent, Recorder string}` with YAML and JSON keys `outcome`, `respondent`, `recorder`.
    - Add constants for the request types (`decision`, `approval`) and outcomes (`answered`, `granted`, `refused`, `changes_requested`). Add `ValidateRequestType(string) error` and `ValidateResponseOutcome(requestType, outcome string) error` implementing the outcome-per-type table. Add `RequestFulfilled(requestType, latestOutcome string) bool`: `answered` fulfills a decision, `granted` fulfills an approval, nothing else fulfills.
    - Add `LatestRequestOutcome(comments []Comment) string`: the `Response.Outcome` of the comment with a non-nil `Response` and the highest `ParseCommentSeq` number, or `""` when none. Never compare `CreatedAt`.
    - Add optional fields `Ticket.Request *HumanRequest` (`json:"request,omitempty" yaml:"-"`) and `Comment.Response *RequestResponse` (`json:"response,omitempty" yaml:"-"`), so they are never written into `ticket.md` or comment frontmatter.
  - `internal/store/store.go`, writes:
    - In `CreateTicket`, when `t.Request != nil`, write `<ticket dir>/request.yaml` by temp file and rename (`writeFileAtomic`) after creating the ticket directory and before writing `ticket.md`, under the same mutex hold. Do not overwrite an existing `request.yaml`.
    - In `AddCommentRecord`, generate the comment's ULID once, before any write. When `tmpl.Response != nil`, first check the canonical record under the mutex: return an error before any write when the ticket directory has no `request.yaml`, or when `model.ValidateResponseOutcome` rejects the outcome for that record's type. Then write `<ticket dir>/responses/<ULID>.yaml` atomically before the comment file. Use the same ULID in the `<timestamp>-<comment ID>-<ULID>.md` file name, replacing today's inline `ulid.Make()` call. The hub (`tg-9b`) checks the same conditions first for a clear error, but this store check is the one that holds under concurrent writers.
    - No store method rewrites or deletes either record file.
  - `internal/store/store.go`, reads:
    - Add two path-keyed helpers, so attachment never depends on which decoder a method used:
      - `attachRequestRecord(ticketDir string, t *model.Ticket) error` reads `<ticketDir>/request.yaml` when present and sets `t.Request`. It sets `Request.LatestOutcome` from file names alone: it lists `comments/`, splits each name as `<timestamp>-<comment ID>-<ULID>.md` (the same three-part split `SetCommentTimestamps` uses), keeps the names whose ULID has a `responses/<ULID>.yaml`, and reads the outcome from the record of the name with the highest `model.ParseCommentSeq` comment ID. It never parses comment Markdown and never compares `CreatedAt`.
      - `attachResponseRecord(commentPath string, c *model.Comment) error` takes the ULID from the comment's own file name and, when `<ticket dir>/responses/<ULID>.yaml` exists, sets `c.Response`. A file name without three parts has no ULID and gets no record. Attachment is by the file the comment was read from, never by comment ID.
      - A record that fails to parse is a read error, as a malformed `ticket.md` is today. A response file whose ULID matches no comment file name is ignored. Keep `readTicketMarkdown` and `readCommentMarkdown` as pure decoders; the internal alias scan in `findTicketDirLocked` needs no records.
    - Call the helpers on every ticket and comment an exported store method returns. These are every such method in the tree today, including the ones that decode Markdown directly instead of going through `readTicketDir`:
      - `internal/store/store.go`: `readTicketDir` (which covers `GetTicket`, `LoadAll` and `AckTicket`), `CreateTicket`, `MoveTicketIf` (and `MoveTicket`, which delegates to it), `UpdateTicket` through `updateTicketLocked`, `AddCommentRecord` (and `AddComment`, `AddCommentWithWatch` and `AddCommentWithOptions`, which delegate to it), `SetCommentResolved` and `UpdateComment`;
      - `internal/store/roadmap_recovery.go`: `UpdateRoadmapTicket` is covered through `updateTicketLocked`; `RecoverRoadmapSync` decodes with `readTicketMarkdown` and must call `attachRequestRecord` on each ticket it returns that did not come from `updateTicketLocked`.
    - In `updateTicketLocked`, attach the request (with `LatestOutcome`) to the ticket *before* calling `mutate`, so `tg-9b`'s `resolved` guard reads canonical state under the store lock.
    - In `AddCommentRecord`, attach the request to the returned ticket *after* the comment file is written, not from the `readTicketDir` call at the start. The hub indexes this returned ticket (`AddCommentAndEvent` in `internal/hub/hub.go`), so a `LatestOutcome` computed before the write would put the previous outcome into SQLite. Attach the new comment's response from its own file path.
    - In `SetCommentResolved` and `UpdateComment`, attach the ticket's request and the target comment's response (from the target's file path) to the values returned. Because the fields are `yaml:"-"`, no Markdown write is affected.
    - Keep these unchanged: `LoadAll` skipping directories without `ticket.md`; `nextSequenceLocked` counting every ticket directory, so an orphan's ticket ID is never reused; `MoveTicketIf` renaming the whole ticket directory, so the records travel; `SetCommentTimestamps` keeping the `<comment ID>-<ULID>.md` suffix when it renames.
- **Tests first:**
  - validators accept exactly the outcome-per-type table and reject unknown types and outcomes;
  - `LatestRequestOutcome` orders by comment sequence, including two responses with the same `CreatedAt` second and a later `c10` after `c9`;
  - `RequestFulfilled` is false for `refused` and `changes_requested` approvals and true for an `answered` decision;
  - `ticket.md` and comment files written for a ticket with `Request` and a comment with `Response` contain none of the record keys, and the record files are written before the Markdown (simulate a failing Markdown write and find the orphan record but no `ticket.md` or comment file);
  - an orphan `request.yaml` (no `ticket.md`) is skipped by `LoadAll`, and the next created ticket takes a new sequence number rather than that directory's ID;
  - an orphan response record whose ULID matches no comment file is ignored, and a later ordinary comment that takes the same `cN` stays unattached;
  - records survive `MoveTicketIf`, `SetCommentTimestamps`, a `ticket.md` rewrite through `UpdateTicket` and a comment rewrite through edit or resolve;
  - one table test over every method listed above: on a request ticket with a response comment, each returned ticket carries `request` with `latest_outcome`, and each returned comment that has a record carries `response`. This includes `SetCommentResolved`, `UpdateComment`, `AckTicket`, `UpdateRoadmapTicket` and `RecoverRoadmapSync` (the roadmap cases on a `kind: roadmap` ticket given a request record directly on disk);
  - `UpdateTicket`'s `mutate` callback sees `Request.LatestOutcome`;
  - `AddCommentRecord` with a `granted` response after an earlier `refused` one returns a ticket whose `latest_outcome` is `granted`;
  - `AddCommentRecord` with a response on a ticket without `request.yaml`, or with an outcome the request type does not allow, returns an error and writes neither a record nor a comment file;
  - `latest_outcome` reads `refused` on a request whose `ticket.md` already says `resolved` (written without a fulfilling response, as an older daemon could).
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/store/store.go`, `internal/store/store_test.go`, `internal/store/roadmap_recovery.go`, `internal/store/roadmap_recovery_test.go`.
- **Criteria:**
  - **c1:** Request and response records are written once, before the Markdown they belong to, and attach only by ticket directory and comment ULID. They survive moves, restamps and rewrites that do not know them, and orphans never attach to another ticket or comment.
  - **c2:** `latest_outcome` is derived on every read from the response with the highest comment sequence number, never stored and never ordered by creation time.

### Task tg-9b: File and answer human requests through the hub, with the fulfillment guard

- **After:** tg-9
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 2 of 5: hub entry points, `resolved` guard and index):** Uses `tg-9`'s types and store records. Adds no HTTP route; `tg-9d` calls these entry points.
- **Designer decisions (owner may overturn):** The hub takes the recording principal as an explicit input string, never from `Actor`. The guard is a hub sentinel error so the server can map it to `409 request_unfulfilled`.
- **Change:**
  - `internal/hub/hub.go`:
    - Add `FileRequest(in FileRequestInput) (model.Ticket, bool, error)` with `FileRequestInput{Ticket CreateTicketInput; Type, Principal string}`. It rejects an empty `Principal`, an invalid `Type` and an `inbox` (or empty, which defaults to `inbox`) project, then goes through the same validation, idempotency, indexing and events as `CreateTicket`, with `Request{Type, Requester: Principal, FiledAt: now}` set on the ticket handed to the store. Share the body of `CreateTicket` through an unexported helper rather than duplicating it.
    - Add `RecordResponse(id string, in RecordResponseInput) (model.Ticket, model.Comment, bool, error)` with `RecordResponseInput{Comment AddCommentInput; Outcome, Respondent, Principal string}`. It rejects an empty `Principal`, an empty `Respondent`, a ticket without a request record, an outcome that does not match the request type, and `public` visibility; an empty visibility becomes `internal`. It then goes through the same path as `AddComment`, with `Response{Outcome, Respondent, Recorder: Principal}` on the comment template. Share the body of `AddComment` through an unexported helper.
    - In `UpdateTicket`, when the update sets status to `resolved` on a ticket whose canonical `Request` is non-nil and `model.RequestFulfilled(Request.Type, Request.LatestOutcome)` is false, return an error wrapping a new exported `ErrRequestUnfulfilled`. The message names the latest outcome, or says none exists, and says to record a fulfilling response first. Evaluate it inside the store mutation, from the ticket `tg-9`'s `updateTicketLocked` passes to `mutate`. Recording a response never changes status.
    - Event payloads carry no `request` or `response` blocks and no `requester` or `recorder`: add none of them to `model.Event.Payload`.
  - `internal/index/index.go`: add `request_json TEXT NOT NULL DEFAULT ''` to `tickets` and `response_json TEXT NOT NULL DEFAULT ''` to `comments`. Write them from the ticket's `Request` (including the derived `latest_outcome`) and each comment's `Response` whenever the hub indexes them, and from `LoadAll` bundles on reindex. Decode them on every ticket and comment read, so list, show and search return the blocks. Bump `targetSchemaVersion` by one from its current value.
  - `internal/server/server_test.go`: update `TestWebHandlersPopulateUnifiedSidebarAndAvailability` so restoring the dropped `comments` table matches the updated schema (add `response_json TEXT NOT NULL DEFAULT ''` to `commentsDDL`, or capture the table's `CREATE TABLE` SQL from `sqlite_master` before `DROP TABLE comments` and replay it on restore so future schema additions do not drift).
- **Tests first:**
  - a feature ticket depending on two request tickets through ordinary `depends_on` (multiple gates);
  - failed QA: an approval answered `changes_requested`, then repair tickets added as ordinary prerequisites, then a `granted` response that lets the request resolve;
  - a `refused` approval cannot resolve (`ErrRequestUnfulfilled`), while an `answered` decision whose body says “no” can;
  - `FileRequest` rejections: `inbox`, invalid type, empty principal; `RecordResponse` rejections: no request record, mismatched outcome, `public` visibility, empty respondent, empty principal;
  - `requester` and `recorder` set from `Principal` even when `Actor` differs;
  - event payloads for filing, responding and status changes carry no request or response data;
  - `GetTicket` and `ListTickets` return `request` with `latest_outcome`, and comments return `response`, before and after `reindex`; orphan records stay absent after `reindex`.
- **Fences:** `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server_test.go`.
- **Criteria:**
  - **c1:** Human requests and responses are ordinary tickets and comments created through the existing validation, indexing and events, with `requester` and `recorder` taken from the supplied principal and kept out of event payloads.
  - **c2:** No request becomes `resolved` on a tg-9 daemon without a fulfilling latest outcome, and recording a response never changes status.

### Task tg-9c: Add the `request:maintain` policy action

- **After:** tg-2
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 3 of 5: policy engine only):** Independent of `tg-9` and `tg-9b`. Adds the action to the engine and documents it. No server code calls it until `tg-9d`.
- **Change:**
  - `internal/policy/policy.go`:
    - Add `ActionRequestMaintain = "request:maintain"` (alias `maintain_request` in `NormalizeAction`) and `Resource.Requester string`.
    - Add the action to the `reporter` list in `roleAllowsAction`; `maintainer` inherits it.
    - In `Evaluate` step 4b (per-pair grants), skip a pair for this action unless `res.Requester` is non-empty and equals `req.Principal.ID`.
    - In `Evaluate` step 1, when the action is `request:maintain`, drop every configured rule match whose effect is `allow`, whatever actions it names (`request:maintain`, `ticket:update` or `*`). `evalBuiltin` returns no match for an unknown action, and binding principals get no built-in allow.
    - Add an eligibility gate in `Evaluate` for `request:maintain`, after step 4b and before step 6 conflict resolution. A request is **eligible** only when step 4b produced a pair grant for it, that is, the principal holds a `reporter` or `maintainer` pair on `res.Project` and `res.Requester` is non-empty and equals `req.Principal.ID`. An ineligible request returns `Effect: deny`, `Allowed: false`, origin `default`, with a rationale naming the missing pair or requester match, and keeps the collected `MatchedRules` for explain. This holds whatever else matched, including a `require_human` rule for a principal with `IsHuman` set, which step 6 would otherwise allow. An eligible request goes through step 6 unchanged: a winning `deny` refuses it, and a winning `require_human` refuses it when `IsHuman` is false and allows it when `IsHuman` is true, as for every other action.
    - In `evalPolicyRule` action matching, let a `deny` or `require_human` rule naming `ticket:update` also match `request:maintain`. `allow` rules and pair grants for `ticket:update` do not carry over.
    - A response never sets `IsHuman` and is never read by `Evaluate`.
  - `docs/reference/policy-bindings.md`: list the new action, its requester condition, the request-field condition and the fallback-after-refusal order (both enforced by `tg-9d`'s server helper), the `deny` and `require_human` carry-over from `ticket:update`, that no `allow` rule or built-in default grants it, and the eligibility gate that refuses it before rule effects are weighed.
- **Tests first:** In direct `Engine.Evaluate`, `request:maintain` is allowed only for an eligible request: a `reporter` or `maintainer` pair on `res.Project` and a non-empty `Resource.Requester` equal to the principal ID. It is refused with an empty or different requester, with no pair, with only a `viewer` pair, or with a pair on another project, even when a configured `allow` rule names `request:maintain`, `ticket:update` or `*`, and even when a configured `require_human` rule matches a principal with `IsHuman` set. An eligible request is still refused by a matching `deny` rule (naming either action), and by a `require_human` rule (naming either action) when `IsHuman` is false, and allowed by that rule when `IsHuman` is true. `maintain_request` normalizes to the action. Existing `ticket:update` decisions are unchanged.
- **Fences:** `internal/policy/policy.go`, `internal/policy/policy_test.go`, `docs/reference/policy-bindings.md`.
- **Criteria:**
  - **c1:** `request:maintain` is granted only by a qualifying pair on the ticket's project for the matching requester; no `allow` rule, built-in default or `require_human` match grants it otherwise.
  - **c2:** `deny` and `require_human` rules naming `ticket:update` constrain `request:maintain`, and every existing decision is unchanged.

### Task tg-9d: Serve request routes, the request-scope fallback and identity redaction

- **After:** tg-9b, tg-9c
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 4 of 5: HTTP server):** Wires `tg-9b`'s hub entry points and `tg-9c`'s policy action into the server.
- **Change:**
  - `internal/server/server.go`:
    - Register `POST /v1/requests` (policy `ticket:file`, body: the ordinary create body plus `type`) and `POST /v1/tickets/{id}/responses` (policy `ticket:comment`, body: the ordinary comment body plus `outcome` and `respondent`). Pass `s.principalFromRequest(r).ID` to `FileRequest` and `RecordResponse` as `Principal`. Reject a body carrying `requester` or `recorder` with `400`.
    - Have `POST /v1/tickets` and `POST /v1/tickets/{id}/comments` reject a body containing `request`, `response`, `requester` or `recorder` with `400` naming the dedicated route. Detect the keys by top-level presence before decoding.
    - Map `hub.ErrRequestUnfulfilled` to `409` with error code `request_unfulfilled` and the hub's message.
    - In `handleUpdateTicket`, read the body once and collect its top-level keys (by presence, including `null` values) before decoding `updateTicketReq`, and call the new helper below in place of `enforceTicketPolicy`.
  - `internal/server/policy_api.go`:
    - Add a helper used only by `handleUpdateTicket`. It first evaluates `ticket:update` on the ticket's resource, as `enforceTicketPolicy` does today. A non-binding caller and an allowed decision return exactly as today.
    - When `ticket:update` is not allowed, it evaluates `request:maintain` (with `Resource.Requester` set to the ticket's `requester`) only when both hold: the caller is a binding principal (the `len(p.Bindings) > 0 || p.Kind == policy.PrincipalParticipant` test in `enforceActionPolicy`) whose `ID` equals the ticket's `requester`; and every top-level body key is a request field: `title`, `slug`, `body`, `status`, `priority`, `severity`, `add_labels`, `remove_labels`, `add_topics` or `remove_topics`.
    - It records one audit decision and, on refusal, writes one `403` through `writeActionDenied`: the `request:maintain` decision when the fallback ran, otherwise the `ticket:update` decision. The first evaluation must not write a response.
    - Do not change `enforceTicketPolicy`. Its other `ticket:update` callers keep their check on request tickets: `handleUpdateComment`, `handleAddWatchers`, `handleRemoveWatchers` and `handleAckTicket` in `internal/server/server.go`, and `handleProposePRAction` in `internal/server/pr_actions.go`.
    - Add two narrow `readGate` methods, `redactRequest(t model.Ticket) model.Ticket` and `redactResponse(c model.Comment) model.Comment`. Each copies the `Request` or `Response` block (never mutating the shared pointer) and blanks `Requester` or `Recorder` when `refReadable(refActor, …)` is false. They leave `respondent`, the outcome fields and every other ticket or comment field as they are. `(*readGate).sanitizeTicket` and `(*readGate).sanitizeComment` call them, so the read routes that already sanitize need no other change.
  - Write responses (designer decision, owner may overturn): every handler that writes a `model.Ticket` or `model.Comment` struct as JSON passes it through the narrow methods, using `s.newReadGateForRequest(r)`, before `writeJSON`. Only the new blocks are redacted on these routes, so no existing write response changes for tickets without records. These are every such site in the tree today, besides the read routes that already call `sanitizeTicket` or `sanitizeComment`:
    - `handleUpdateComment` in `internal/server/server.go`: the comment from both the edit (`EditComment`) and resolve (`SetCommentResolved`) branches, which tg-9's store returns with `Response` attached;
    - `handleUpstreamTicket` in `internal/server/server.go`: the `ticket` and `comment` it returns, since an existing request ticket can be upstreamed;
    - `handleTrackPR` in `internal/server/pr_actions.go` and `handleMaterializeRoadmap` in `internal/server/roadmap_api.go`: the returned `ticket`, which can be an existing ticket;
    - `handleAddComment` and `handleWebFeedbackSubmit` in `internal/server/server.go`: they only return new comments and tickets without records, but pass them through as well so a later change cannot leak;
    - the two new routes: `POST /v1/requests` returns `ticketResponse(created)` plus a `request` key holding the redacted block, and `POST /v1/tickets/{id}/responses` returns the redacted comment.
  - `ticketResponse` in `internal/server/server.go` builds an explicit field map, so the routes that use it (ticket create, update, watchers, move and acknowledgement) never emit `request`. Leave it unchanged: list and show return the block through the sanitized read routes.
- **Tests first:**
  - filing and answering through the new routes; `400` for `request`, `response`, `requester` or `recorder` on the ordinary routes, and for caller-supplied `requester` or `recorder` on the dedicated routes; `400` for a `public` response; `409 request_unfulfilled` on `resolved` without a fulfilling response;
  - a `granted` response leaves `require_human`, outbox approval and policy approval unchanged;
  - a reporter-bound requester editing title, body, labels and status of its own request, but receiving `403` on another requester's request and on `move`;
  - the same requester receiving `403` on a ticket `PATCH` whose body adds or removes watchers, excluded targets or dependencies, or sets `follow_up_of`, `draft` or `reping`, even when it also carries request fields or the extra key is `null`;
  - the same requester receiving `403` on comment `PATCH` (edit, resolve and `close_issue`), watcher, acknowledgement and PR-action routes;
  - a maintainer-bound requester whose `ticket:update` is refused by an explicit `deny` or `require_human` rule also refused on a request-field-only `PATCH`;
  - a matching requester with no `reporter` or `maintainer` pair on the ticket's project refused on a request-field-only `PATCH` even when a configured `allow` rule names only `request:maintain` for it;
  - a participant with no pair on the ticket's project but a configured `allow` rule that names its principal ID for `ticket:update` still able to `PATCH` any field of a request ticket, as today;
  - a non-binding caller whose ID matches `requester` still taking the unchanged `ticket:update` path;
  - exactly one audit decision and one response per refused `PATCH`;
  - `requester` and `recorder` naming `project:<hidden>` blanked for a viewer who cannot discover that project, and absent from `/v1/events` payloads. Cover `GET /v1/tickets`, `GET /v1/tickets/{id}`, both new routes, comment `PATCH` (edit and resolve), `handleUpstreamTicket`, `handleTrackPR` and `handleMaterializeRoadmap` on an existing request ticket. Check that the other fields of those write responses are unchanged.
- **Fences:** `internal/server/server.go`, `internal/server/policy_api.go`, `internal/server/pr_actions.go`, `internal/server/roadmap_api.go`, `internal/server/server_test.go`.
- **Criteria:**
  - **c1:** Human requests can be filed, answered and managed over HTTP only within the authorized request scope, and no caller loses or gains any other write right.
  - **c2:** Recording a conversation does not grant permission to publish or perform human-only actions, and hidden principal IDs are withheld.

### Task tg-9e: File and answer human requests from the CLI, and document the flow

- **After:** tg-9d
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 5 of 5: CLI and reference docs):** Uses `tg-9d`'s routes.
- **Change:**
  - `internal/cli/cli.go`: add `file --request decision|approval` (calls `POST /v1/requests`) and `comment --response <outcome> --respondent <name>` (calls `POST /v1/tickets/{id}/responses`). `--respondent` is required with `--response`. Map a plain `404` with no error code from either route to a version-skew error with an upgrade hint, as `flapboard attention` does. Never retry on the ordinary routes. Show the request type, and its `latest_outcome` when set, in `list` and `show` text output, and the response outcome and respondent on comments in `show`. Pass the blocks through `--json` unchanged. Show the `409 request_unfulfilled` message as returned.
  - `docs/reference/human-requests.md` (new file): document the flow, routes, CLI flags, record files, the `resolved` guard, request scope, redaction and rollback behavior, linking the design section rather than restating its rationale.
- **Tests first:** CLI version-skew error on a plain `404` from a stub server for both flags, with no request sent to the ordinary routes; `--response` without `--respondent` refused before any request; `list` and `show` text marking request tickets with their type; `--json` carrying `request` and `response` blocks.
- **Fences:** `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/human-requests.md` (new file).
- **Criteria:**
  - **c1:** Human requests appear in the person's ordinary project queue marked with their type, and the CLI files and answers them only through the dedicated routes.
  - **c2:** An older daemon is reported as version skew with an upgrade hint, and nothing is written through the ordinary routes.

### Task tg-10: Display an interactive dependency diagram on tickets

- **After:** tg-8e, tg-9e
- **Seat:** build
- **Waits on questions:** none
- **Change:** Extend the embedded ticket view using the same scoped graph data as the CLI. Group by project, expand and collapse contributions, navigate dependencies and dependents, show link attribution, highlight active work and declined paths. Retain a keyboard-accessible linked list and disk/embedded parity.
- **Tests first:** Render the export example, isolated ticket, shared prerequisite, inaccessible nodes, long graph and partial read failure. Verify browser behavior at narrow and wide widths.
- **Fences:** `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/ticket.html`, `internal/web/static/style.css`, `internal/server/server.go`, `internal/server/server_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** An interactive diagram rooted at any ticket exposes actual statuses and ownership without invented phases, scheduling or percentages.
  - **c2:** Accessible list and diagram agree with the agent view and remain usable with hidden, partial and stale results.

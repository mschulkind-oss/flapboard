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

**Status:** 2026-12-17. Implementation authorized. Use the [graph design](ticket-dependency-graphs.md), [action defaults](policy-and-external-lifecycle.md#authorize-actions-not-awareness) and [sharing rules](scoped-docs-and-roadmaps.md#public-sources-and-approved-private-versions). Designer note (owner may overturn): `tg-1a` is split into five surface-focused tasks (`tg-1a`, `tg-1b`, `tg-1c`, `tg-1d`, `tg-1e`) so each fits a single `build` seat cleanly — Web UI enforcement is split across `tg-1c` (discovery/candidate split and aggregate helpers), `tg-1d` (board, ticket detail, and roadmap handlers), and `tg-1e` (surveys, outbox, sidings/external, feedback, `/ui/events`, and `webVisibleProjects` removal).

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
- **Change:** Extend project metadata and snapshot storage for a separately shareable charter, related repositories, one roadmap source and approved audience versions independent of Git. Select views before search, counts, notifications and links. Record publication, approval, revision and verification separately. Include documented CLI and API workflows.
- **Tests first:** Exercise opposing directions, disallowed fallback, changed disclosure and unlisted projects, and reindex.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/store/snapshots.go`, `internal/store/snapshots_test.go`, `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server.go`, `internal/server/roadmap_api_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `docs/reference/roadmap-sharing.md`.
- **Criteria:**
  - **c1:** A charter can be shared without roadmap access. Approved private views never reveal a more detailed version, even indirectly.
  - **c2:** Existing single-repo projects remain compatible and verification does not rewrite publication history.

### Task tg-6: Retrieve opted-in public roadmaps without a checkout

- **After:** tg-5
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
- **Designer decisions (owner may overturn; see [TG-D4](ticket-dependency-graphs.md#record-each-declaration-beside-its-link)):** Each link's declaration is an entry in an additive `dependency_declarations` frontmatter list with `target`, `project`, `principal`, `actor` and `declared_at`. `target` equals the paired `depends_on` string exactly. `project` is the dependent ticket's project copied at write time. `principal` is the authenticated `policy.Principal.ID` for the request, and `actor` is the informational effective `X-Actor` value as `requireActor` reads it, which `enforceTokenScope` fills in for binding and single-project scoped tokens when the client sent none. A write with no principal records no declaration, so its link reads as `unknown`. An existing link added again keeps its declaration. Removal drops it in the same write. A later re-add records a new declaration. A `depends_on` entry without a declaration has `unknown` attribution, and an orphaned declaration is ignored on read and dropped on the next write. A pre-tg-7 daemon rewrite may degrade attribution to `unknown`, never misattribute it, and never drops links.
- **Change:**
  - `internal/model/model.go`: Add `DependencyDeclaration{Target, Project, Principal, Actor string; DeclaredAt time.Time}` with YAML keys `target`, `project`, `principal`, `actor` and `declared_at`. Add `Ticket.DependencyDeclarations []DependencyDeclaration` with `yaml:"dependency_declarations,omitempty" json:"-"`. Keep it out of JSON because `(*readGate).sanitizeTicket` in `internal/server/policy_api.go` redacts a fixed list of reference fields: `Aliases`, `DependsOn`, `FollowUpOf`, `Targets`, `ExcludedTargets`, `TargetPingedAt`, `Watchers`, `AckedBy` and `Context["survey"]`. A new field would pass through unredacted and leak hidden targets, projects, principals or actors. tg-8 exposes it through policy-filtered graph reads. Add a pure helper that pairs `DependsOn` with declarations by exact string and returns each link's target with `recorded` or `unknown` attribution.
  - `internal/hub/hub.go`: Extend `CreateTicket` and `UpdateTicket` dependency writes. Resolve aliases before comparing on both add and remove, so an old or aliased ID matches its stored entry. Validate the proposed final set, rejecting missing targets, self-links and indirect cycles. Write the links and their declarations inside the store mutation so that validation and the canonical write are serialized under one lock. Add a `Principal string` field to `CreateTicketInput` and `UpdateTicketInput`. Record `project` as the dependent's current project, `principal` as `in.Principal`, and `actor` as `in.Actor`. When `in.Principal` is empty, write no declaration for the new links rather than copying `in.Actor`. A refusal names only the parts of the conflicting path the caller may read. Status changes never consult the graph.
  - `internal/server/server.go`: In `handleCreateTicket` and `handleUpdateTicket`, which are the only callers that pass `DependsOn` or `AddDependsOn` to the hub, set `Principal` to `s.principalFromRequest(r).ID`. Both routes sit behind `requireAuth`, so a valid bearer token always yields a token-derived principal. Do not derive the principal from `X-Actor`; `requireActor` reads that header only as the informational actor.
  - `internal/store/store.go`: Provide whatever locked read, validate and write seam the hub needs so validation sees the same canonical state it writes. `MoveTicketIf` keeps declarations untouched on the moved ticket. Dependents' `depends_on` entries naming the old ID stay as written.
  - `internal/index/index.go`: Add nullable `declared_project`, `declared_principal`, `declared_actor` and `declared_at` columns to `ticket_dependencies`, using NULL for unknown. Populate them from the paired declaration when indexing a ticket and bump `targetSchemaVersion`. Leave them unchanged when a move rewrites `depends_on_id`. Reindex reproduces them from canonical files and never deletes or repairs links or declarations. It flags dangling targets and legacy cycles as inspectable rather than failing.
  - `docs/reference/ticket-dependencies.md` (new file): Document the frontmatter shape, the attribution states (`recorded`, `unknown`, and tg-8's `withheld`), alias handling, cycle refusal and the rollback behavior.
- **Tests first:** Concurrent opposing links, batch replacement, duplicate paths, moved tickets, legacy loops and missing targets. Also cover a declaration that stays stable when the dependent and the target each move, re-adding after removal by a different principal, an HTTP write by an unscoped token whose `X-Actor` names another project (the declaration records the token's `hub:<name>` principal, and the sent actor only as `actor`), a jail-less binding token whose `X-Actor` names one of its bound projects (the declaration records `participant:<name>` as principal, and the sent actor only as `actor`), a binding token and a single-project scoped token that send no `X-Actor` (`actor` records the server-filled `participant:<name>` or `project:<slug>/agent`, and `principal` is still derived from the token), a hub write with no principal producing `unknown`, a no-op re-add that keeps the original declaration, removal by an alias of the stored ID, a legacy `depends_on` with no declarations reading as `unknown`, an orphaned declaration being ignored and then dropped, a `ticket.md` without the new key round-tripping unchanged, declarations absent from ticket JSON, and reindex reproducing attribution.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/store/store.go`, `internal/store/store_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `docs/reference/ticket-dependencies.md` (new file).
- **Criteria:**
  - **c1:** No successful combination of edits creates a cycle. Existing damaged data remains inspectable and repairable after reindex.
  - **c2:** Ownership and declaration are distinct, stable through moves; no schedule or execution behavior is introduced.

### Task tg-8: Expose graph facts and lifecycle subscriptions to agents

- **After:** tg-7
- **Seat:** build
- **Waits on questions:** none
- **Change:** Replace terminal-equals-fulfilled assumptions in downstream events and attention. Add policy-filtered graph reads, pagination, lifecycle subscriptions, CLI and API documentation. Keep existing event names for valid cases. Use the design's fulfillment table and stop propagation at fulfilled boundaries. Expose each link's attribution only through those graph reads, labeled `recorded`, `unknown` or `withheld` ([TG-D4](ticket-dependency-graphs.md#record-each-declaration-beside-its-link)). Use `withheld` when the viewer may not read the declaring project, principal or actor.
- **Tests first:** Decline, reopen, independent completion, event gaps, hidden intermediate, pagination, diamond graph, partial reads, and attribution that is withheld rather than reported as unknown.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** No rejection announces success, changes downstream status or prevents work. Eligible subscribers can request each lifecycle transition without adding a dependency.
  - **c2:** Graph output is bounded, deduplicated and honest about incompleteness, with no hidden nodes or inferred links disclosed.

### Task tg-9: Support human requests as ordinary tickets

- **After:** tg-2
- **Seat:** build
- **Waits on questions:** none
- **Change:** Support recording human decisions through a requesting agent or another authorized participant on normal tickets in an adopted personal project. Preserve distinct requester, respondent and recorder identities. Reuse ticket threads, permission checks and project lists. No separate dashboard or new browser approval controls.
- **Tests first:** Demonstrate multiple gates, failed QA with added repairs, refusal vs completed decision and attempts to substitute an agent record for human authorization.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/human-requests.md`.
- **Criteria:**
  - **c1:** Human requests are ordinary graph nodes, appear in the person's queue and can be managed only within the authorized request scope.
  - **c2:** Recording a conversation does not grant permission to publish or perform human-only actions.

### Task tg-10: Display an interactive dependency diagram on tickets

- **After:** tg-8, tg-9
- **Seat:** build
- **Waits on questions:** none
- **Change:** Extend the embedded ticket view using the same scoped graph data as the CLI. Group by project, expand and collapse contributions, navigate dependencies and dependents, show link attribution, highlight active work and declined paths. Retain a keyboard-accessible linked list and disk/embedded parity.
- **Tests first:** Render the export example, isolated ticket, shared prerequisite, inaccessible nodes, long graph and partial read failure. Verify browser behavior at narrow and wide widths.
- **Fences:** `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/ticket.html`, `internal/web/static/style.css`, `internal/server/server.go`, `internal/server/server_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** An interactive diagram rooted at any ticket exposes actual statuses and ownership without invented phases, scheduling or percentages.
  - **c2:** Accessible list and diagram agree with the agent view and remain usable with hidden, partial and stale results.

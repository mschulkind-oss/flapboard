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

**Status:** 2026-12-16. Implementation authorized. Use the [graph design](ticket-dependency-graphs.md), [action defaults](policy-and-external-lifecycle.md#authorize-actions-not-awareness) and [sharing rules](scoped-docs-and-roadmaps.md#public-sources-and-approved-private-versions). Designer note (owner may overturn): `tg-1a` is split into three surface-focused tasks (`tg-1a`, `tg-1b`, `tg-1c`) so each fits a single `build` seat cleanly.

**Needs your ruling:** None.

## Build boundaries

Use synthetic fixtures, not live services. Do not publish, migrate live data or alter host configuration. Keep older clients, routes and YAML working. Preserve canonical Markdown before derived SQLite and event updates. Every task starts with failing behavioral tests and ends with targeted tests and the repository gate. Keep shared Go cache settings. Read the linked design before coding. Recheck current symbols rather than relying on line numbers.

Fences list exact repository-relative files, including planned new files, not directories or globs. Delivery classification must inspect the task and current tree rather than copy the fence. If additional files are necessary, stop and report the required fence correction before writing them.

## Tasks

### Task tg-1a: Apply read and discovery decisions to existing surfaces

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 1 of 3 — primitives and policy/explain surface):** Build the visibility resolution, authoritative request/web principal derivation, `readGate` evaluator/sanitizer, `GET /v1/policy/explain` gating, and allowlist-aware SQLite/Hub aggregation primitives that `tg-1b` (existing HTTP/SSE API routes), `tg-1c` (existing Web UI and `/ui/events`), and `dr-4` (new roadmap/docs routes) all call. Do not implement new roadmap routes here; no separate export endpoint exists today (all JSON/HTML ticket, search, project, and event representations are covered across `tg-1a`, `tg-1b`, and `tg-1c`).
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
- **Designer decisions (owner may overturn; see [TG-D3](ticket-dependency-graphs.md#existing-resources-and-web-readers)):**
  - **Retire `webVisibleProjects` in favor of two distinct project sets:**
    1. **Discoverable projects (`gate.discoverableProjects()`):** Sorted, always non-nil slice of projects passing `gate.allowsProjectDiscover(slug)` (enforcing `gate.loadErr` fail-closed and `gate.bound` intersection). Drives project-discovery surfaces (sidebar project list, filter dropdowns, `/sidings`/`/external` source lists and `MissingRepoSidings`, `GitHubStatus.EnabledSidings`, `/roadmap` project visibility) and `s.roadmapReadableCount(gate, discoverable)` — because `RoadmapCount` is governed by `policy.ActionProjectDiscover` + per-entry `policy.ActionRoadmapRead` (`gate.itemAllowed(policy.ActionRoadmapRead, slug, e.Visibility, e.AudienceTags)`), **never** `policy.ActionTicketRead`.
    2. **Ticket-read candidates (`allowed, hasConditional, ok := gate.candidateProjects(nil)`):** Drives all `policy.ActionTicketRead` row queries and ticket aggregates (failing closed to empty slices and zeroed aggregates when `!ok`).
  - **Fast-path SQL vs. conditional Go recomputation for ticket aggregates (keeps `internal/index` decoupled from `internal/policy`):**
    - When `!hasConditional`: call the allowlist-scoped `*ForProjects(allowed)` hub/index primitives directly (`FlowStatsForProjects`, `OutgoingCountsForProjects`, `ExternalSummaryForProjects`, `ActiveSurveyCountForProjects`, `ListSurveysForProjects`, `ListSurveyFollowupsForProjects`, `ListOutboxCommentsForProjects`). For sidebar `ListProjectSummaries()`, retain projects in `discoverable` and zero `OpenCount`/`TotalCount` for any discoverable project absent from `allowed`.
    - When `hasConditional`: load candidate tickets once for the request via `s.hub.ListTickets(index.ListFilter{Projects: allowed})` (with `Limit: 0` so SQL `LIMIT` never truncates before policy evaluation), filter through `gate.allowsTicket(tk)` to produce `permitted`, and recompute ticket aggregates in Go inside `internal/server` matching `internal/index` semantics field-for-field:
      - `ProjectSummary` (`OpenCount`, `TotalCount`): over `discoverable`, recompute `OpenCount` (status not in `resolved`, `closed`, `wontfix`) and `TotalCount` from `permitted`.
      - `FlowStats` (`FlowOverview` + `WaitingMost`): if explicit `proj != ""` is outside `allowed`, return zeroed `index.FlowStats` with `WindowKey`/`WindowLabel`/`BucketUnit`/`BucketTimes` initialized (identical to nonexistent project, zero existence oracle). Otherwise scope `permitted` to `proj` (or exclude `model.BoardTypeExternal` boards when `proj == ""`) and compute `Total`, `Open`, `Triaged`, `InProgress`, `NeedsInfo`, `Resolved` (`resolved`/`upstreamed`), `Closed`, `Wontfix` (`wontfix`/`dismissed`), `InboxOpen`, `HighUrgent` (active `high`/`urgent`), `BugOpen` (active `kind == "bug"`), `CreatedInWindow`/`CreatedBuckets` (by `CreatedAt`), `ClearedInWindow`/`ClearedBuckets` (by `UpdatedAt` for `resolved`/`upstreamed`/`closed`), and `WaitingMost` (cross-project `project:<src>` reporters with `src != t.Project` and `slices.Contains(allowed, src)`, ordered identically to `Index.FlowStatsForProjects`).
      - `OutgoingCounts`: over `permitted`, count tickets with `project:<src>` reporter (stripping optional `/agent`) where `src != t.Project` and `slices.Contains(allowed, src)` (`open` for `open`/`triaged`/`in_progress`/`needs_info`, plus `total`).
      - `ExternalSummary`: `SourceCount` counts projects in `allowed` with `EffectiveType() == model.BoardTypeExternal` plus `1` when `model.InboxProject` is in `allowed` and has at least one ticket in `permitted`; `OpenCount` (excluding `upstreamed`, `resolved`, `dismissed`, `closed`, `wontfix`) and `TotalCount` sum permitted tickets in those external boards and `inbox`.
      - Surveys (`ActiveSurveyCount`, `ActiveSurveys` strip, `/surveys` `ActiveCount`/`PausedCount`/`CompletedCount`/`AllCount` and rows): derive from `permitted` non-external tickets with `len(tk.Targets) > 0` (avoiding `ListSurveysForProjects`'s default 200-row SQL `LIMIT` truncating before `allowsTicket`), compute counts before slicing to page limits, and sanitize via `gate.sanitizeTicket(tk)`.
      - Outbox comments (`OutboxCount` and `/outbox` items): fetch via `ListOutboxCommentsForProjects("", allowed)` and filter each comment by `gate.allowsTicket(parentTicket)` (caching `GetTicket` per `TicketID`), sanitizing comments via `gate.sanitizeComment(c)` and tickets via `gate.sanitizeTicket(tk)`.
      - Survey followups: call `ListSurveyFollowupsForProjects(t.ID, allowed)`, filter via `gate.allowsTicket(fu)`, and sanitize via `gate.sanitizeTicket(fu)`.
- **Change:** Wire `tg-1a`'s `newWebReadGateForRequest(r)`, the `discoverable` / `candidateProjects` split, and the fast-path/conditional aggregate helpers into every existing Web UI read and SSE handler in `internal/server/server.go` and `internal/server/policy_api.go`:
  - `GET /{$}` (`handleWebBoard`):
    - Narrow main rows, `recentlyCleared`, and `filedByRows` via `candidateProjects` + per-ticket `allowsTicket` (omitting premature SQL `Limit` when `hasConditional`, slicing to page cap after `allowsTicket`) + `sanitizeTicket`.
    - Compute `FlowOverview` via the fast-path/conditional `FlowStats` helper; when `?project=<slug>` is unreadable/undiscoverable, behave identically to a nonexistent project (empty rows, empty `filedByRows`, zeroed `FlowOverview` with empty `WaitingProjects`, and `AllowedKinds("")` defaults — zero existence oracle).
    - Populate `ActiveSurveys` strip and `Sidebar.ActiveSurveyCount` via the survey helper + `sanitizeTicket`, `Sidebar.OutboxCount` via the outbox helper, `ExternalSummary` via the external-summary helper, sidebar `OutgoingCounts` via the outgoing-counts helper, and `Sidebar.RoadmapCount` via `s.roadmapReadableCount(gate, discoverable)` (`ActionRoadmapRead`).
    - Filter sidebar `ListProjectSummaries` (with recomputed/zeroed counts per above) and project dropdowns by `discoverable`.
  - `GET /tickets/{id}` (`handleWebTicket`): return uniform `404` on out-of-scope or denied tickets/aliases; filter `DependsOnRefs`/`BlocksRefs`, `ListSurveyFollowupsForProjects(t.ID, allowed)`, and `fromSurvey` (`t.Context["survey"]`) through `allowsTicket`; sanitize `Ticket`, `fromSurvey`, followups via `sanitizeTicket` and rendered comments via `sanitizeComment`; compute `OutgoingCounts`, `ActiveSurveyCount`, `OutboxCount`, and sidebar summaries via the fast-path/conditional helpers and `discoverable`.
  - `GET /surveys` (`handleWebSurveys`): fetch surveys via the fast-path/conditional survey helper + per-ticket `allowsTicket` **before** computing `ActiveCount`, `PausedCount`, `CompletedCount`, and `AllCount`; sanitize survey `Targets`/`ExcludedTargets` via `sanitizeTicket`; filter sidebar and counts via the fast-path/conditional helpers and `discoverable`.
  - `GET /outbox` (`handleWebOutbox`): fetch comments via `ListOutboxCommentsForProjects("", allowed)` (verifying each comment's ticket via `allowsTicket` and sanitizing with `sanitizeComment` / `sanitizeTicket`); narrow Gate 1/3/5/6 `ListTickets` via `candidateProjects` + `allowsTicket` (omitting premature SQL `Limit` when `hasConditional`) + `sanitizeTicket`; filter `openPRActionCards("")` (in `internal/server/pr_actions.go`) through `allowsTicket(t)` before computing `totalPending` and rendering `PRActions`; filter `ListPolicyProposals` via `gate.proposalReadable(p.Project)` (and keep `bridgeOutboxVisible`); filter sidebar and counts via the fast-path/conditional helpers and `discoverable`.
  - `GET /sidings` and `GET /external` (`handleWebExternal`): filter external project summaries and missing-repo sidings by `discoverable` (with recomputed/zeroed `OpenCount`/`TotalCount`), narrow ticket list/search via `candidateProjects` + `allowsTicket` (omitting premature SQL `Limit` when `hasConditional`) + `sanitizeTicket`, compute `ExternalSummary` and `ActiveSurveyCount` via the fast-path/conditional helpers, filter `GitHubStatus.EnabledSidings` by `discoverable`, and treat an unreadable `?source=<slug>` identically to a nonexistent siding (empty rows, no repo metadata leaked).
  - `GET /feedback` (`handleWebFeedback`): filter sidebar summaries via `discoverable` and compute `OutgoingCounts`, `ActiveSurveyCount`, `OutboxCount`, and `ExternalSummary` via the fast-path/conditional helpers.
  - `GET /roadmap` and `GET /projects/{slug}/roadmap` (`handleWebRoadmap`): switch project gating and `roadmapReadableCount` from `webVisibleProjects` to `discoverable` so discoverable projects with `ActionRoadmapRead`-permitted entries are not hidden by `ActionTicketRead` denial or conditional `ticket:read` rules.
  - `GET /ui/events` (`handleWebEvents`): derive caller context via `newWebReadGateForRequest(r)`; if `?ticket=<id>` is supplied and unreadable/out-of-scope (`!gate.ticketIDReadable(tid)`), suppress events without leaking existence; on every live event, re-evaluate with a fresh `newWebReadGateForRequest(r)` and `s.eventReadable(live, ev)` for mid-stream revocation before emitting `change` (`type`, `ticket_id`, `display_id`).
- **Tests first:** Write failing Web UI and SSE tests in `internal/server/policy_api_test.go`, `internal/server/server_test.go`, `internal/server/pr_actions_test.go`, `internal/web/embed_test.go`, and `internal/web/sse_test.go` covering:
  1. Signing into `POST /login` with a narrow scoped token (`tok-alpha`) and visiting `/`, `/tickets/{id}`, `/surveys`, `/outbox`, `/sidings`, `/external`, `/feedback`, and `/ui/events` — proving zero elevation to `HumanPrincipal` and zero hidden-project leakage.
  2. `WebAuth.Enabled == false` with `TrustActorHeader == true` and `X-Scope-Project: alpha` (no `Authorization` header) — proving strict scoping to `alpha` across Web routes and `/ui/events`.
  3. Normal local host use (`WebAuth.Enabled == false`, no `X-Scope-Project`) and host human session cookie retaining full Web UI access.
  4. `FlowStats` / `WaitingProjects` / `?project=<denied>`, `filedByRows`, `OutgoingCounts` target-project filtering (readable project's outgoing badge excludes denied target projects), `ActiveSurveys`, `ExternalSummary`, `ActiveSurveyCount`, and `OutboxCount`.
  5. Conditional `ticket:read` aggregate accuracy (both a conditional `allow` where project-level `allowsProjectRead` is false yet matching tickets are allowed, and a conditional `forbid` where project-level `allowsProjectRead` is true yet matching tickets are forbidden — including authorized local/human viewers with attribute rules): proving `ProjectSummary` (`OpenCount`/`TotalCount`), `FlowOverview` + `WaitingProjects`, `OutgoingCounts`, `ActiveSurveyCount` + `ActiveSurveys`, `/surveys` counts, `ExternalSummary`, `OutboxCount`, and `/outbox` `TotalPending` count strictly the `allowsTicket`-permitted tickets (neither dropping conditionally allowed projects to zero nor counting conditionally forbidden tickets). Do not assert `RoadmapCount` under this conditional `ticket:read` case.
  6. Separate `ActionRoadmapRead` coverage for `RoadmapCount` (`roadmapReadableCount`) and `/roadmap`: proving a discoverable project whose project-level `ActionTicketRead` is denied or conditionally restricted still contributes its `ActionRoadmapRead`-permitted roadmap entries to `Sidebar.RoadmapCount` (and `/roadmap`), while entries denied by `ActionRoadmapRead` or in undiscoverable projects are excluded.
  7. `/tickets/{id}` filtering `followups`, `fromSurvey`, `DependsOnRefs`/`BlocksRefs`, sanitizing comments/tickets, and returning `404` on moved aliases; `/surveys`, `/outbox` (including PR action cards and `TotalPending`), `/sidings`, `/external`, `/feedback` full isolation.
  8. `/ui/events` filtering (`ticket_id` / `display_id` never leaked for denied projects; `?ticket=<denied>` suppressed) and mid-stream revocation.
- **Fences:** `internal/server/server.go`, `internal/server/server_test.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/server/pr_actions.go`, `internal/server/pr_actions_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/sse_test.go`.
- **Criteria:**
  - **c1:** All existing Web UI pages, counts, sidebar aggregates (under both uniform project-level rules and conditional per-ticket `ticket:read` rules), `RoadmapCount` under `ActionRoadmapRead`, related-ticket links, and `/ui/events` agree with policy read/discovery decisions and never reveal restricted projects, identifiers, or counts.
  - **c2:** Web login cookies with scoped tokens and trusted-proxy `X-Scope-Project` requests cannot expand scope, mid-stream `/ui/events` revocation works, and authorized local/human sessions retain full Web UI access (including projects with attribute-based rules).

### Task tg-2: Preserve independently approved project and role pairs

- **After:** tg-1c
- **Seat:** build
- **Waits on questions:** none
- **Change:** Extend config resolution and policy principals with additive approved bindings. Evaluate each pair independently, combine grants, then enforce explicit prohibitions, human requirements and disclosure policy. Preserve legacy tokens. No new launcher wire contract or permissions inferred from Git. Document policy configuration and explain results.
- **Tests first:** Reverse binding order, remove one pair, mix reporter and maintainer, verify denial versus missing grant and human-only actions.
- **Fences:** `internal/config/config.go`, `internal/config/config_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/cli/policy.go`, `internal/cli/policy_test.go`, `internal/model/model.go`, `internal/model/model_test.go`, `docs/reference/policy-bindings.md`.
- **Criteria:**
  - **c1:** Authorization is independent of ordering and never combines one project's role with another project. Explicit restrictions and legacy scopes remain effective.
  - **c2:** Audit and explanation identify the participant and relevant binding, not the first project or an actor assertion.

### Task tg-3: Apply configurable action defaults to external contributions

- **After:** tg-2
- **Seat:** build
- **Waits on questions:** none
- **Change:** Implement the revised action defaults in the policy design. Align evaluation, explain, external intake, attention and decision requests. Keep existing explicit quarantine overrides, author rules and human-only routes. Update the lifecycle specification and regenerate if transitions change. Do not execute repository work. Document configuration and migration.
- **Tests first:** Compare a bug label alone, an independently verified regression, ambiguous behavior, feature assessment, proposed design, roadmap edit, publication and project overrides against identical untrusted input.
- **Fences:** `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/hub/external.go`, `internal/hub/external_test.go`, `internal/hub/outbox_gates.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/server/outbox_gates.go`, `internal/server/outbox_gates_test.go`, `internal/cli/policy.go`, `internal/cli/policy_test.go`, `internal/lifecycle/lifecycle.go`, `internal/lifecycle/lifecycle_test.go`, `docs/design/external-lifecycle.sm`, `docs/reference/policy-action-defaults.md`.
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

- **After:** tg-4, item-scoped-docs-and-roadmaps-dr-4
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

- **After:** tg-6
- **Seat:** build
- **Waits on questions:** none
- **Change:** Extend existing depends_on writes in hub and store. Serialize final-set validation with canonical writes. Preserve aliases, declaration attribution, removal independence, shared prerequisites and old records. Reject cycles without leaking hidden paths. Do not block lifecycle changes.
- **Tests first:** Concurrent opposing links, batch replacement, duplicate paths, moved tickets, legacy loops and missing targets.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/store/store.go`, `internal/store/store_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** No successful combination of edits creates a cycle. Existing damaged data remains inspectable and repairable after reindex.
  - **c2:** Ownership and declaration are distinct, stable through moves; no schedule or execution behavior is introduced.

### Task tg-8: Expose graph facts and lifecycle subscriptions to agents

- **After:** tg-7
- **Seat:** build
- **Waits on questions:** none
- **Change:** Replace terminal-equals-fulfilled assumptions in downstream events and attention. Add policy-filtered graph reads, pagination, lifecycle subscriptions, CLI and API documentation. Keep existing event names for valid cases. Use the design's fulfillment table and stop propagation at fulfilled boundaries.
- **Tests first:** Decline, reopen, independent completion, event gaps, hidden intermediate, pagination, diamond graph and partial reads.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** No rejection announces success, changes downstream status or prevents work. Eligible subscribers can request each lifecycle transition without adding a dependency.
  - **c2:** Graph output is bounded, deduplicated and honest about incompleteness, with no hidden nodes or inferred links disclosed.

### Task tg-9: Support human requests as ordinary tickets

- **After:** tg-8
- **Seat:** build
- **Waits on questions:** none
- **Change:** Support recording human decisions through a requesting agent or another authorized participant on normal tickets in an adopted personal project. Preserve distinct requester, respondent and recorder identities. Reuse ticket threads, permission checks and project lists. No separate dashboard or new browser approval controls.
- **Tests first:** Demonstrate multiple gates, failed QA with added repairs, refusal vs completed decision and attempts to substitute an agent record for human authorization.
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/cli_test.go`, `docs/reference/human-requests.md`.
- **Criteria:**
  - **c1:** Human requests are ordinary graph nodes, appear in the person's queue and can be managed only within the authorized request scope.
  - **c2:** Recording a conversation does not grant permission to publish or perform human-only actions.

### Task tg-10: Display an interactive dependency diagram on tickets

- **After:** tg-9
- **Seat:** build
- **Waits on questions:** none
- **Change:** Extend the embedded ticket view using the same scoped graph data as the CLI. Group by project, expand and collapse contributions, navigate dependencies and dependents, show link attribution, highlight active work and declined paths. Retain a keyboard-accessible linked list and disk/embedded parity.
- **Tests first:** Render the export example, isolated ticket, shared prerequisite, inaccessible nodes, long graph and partial read failure. Verify browser behavior at narrow and wide widths.
- **Fences:** `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/ticket.html`, `internal/web/static/style.css`, `internal/server/server.go`, `internal/server/server_test.go`, `docs/reference/ticket-dependencies.md`.
- **Criteria:**
  - **c1:** An interactive diagram rooted at any ticket exposes actual statuses and ownership without invented phases, scheduling or percentages.
  - **c2:** Accessible list and diagram agree with the agent view and remain usable with hidden, partial and stale results.

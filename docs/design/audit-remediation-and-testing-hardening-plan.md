---
title: "Static-Audit Remediation and Systemic Testing Hardening — Build Plan"
status: accepted
stage: DECIDED
planning-actions: none
updated: 2026-12-30
next: "Dispatch Wave 1 (ar-1, ar-2, ar-5, ar-7, ar-11) on the 5-lane AGY drain; Wave 2 and Wave 3 unlock automatically as dependencies land."
depends-on:
  - audit-remediation-and-testing-hardening.md
tags: [plan, security, reliability, testing, ci]
summary: "Twelve fenced, parallelizable build tasks closing all 32 static-audit blockers, priority majors, and 5 Whys systemic testing gates."
---

# Static-Audit Remediation and Systemic Testing Hardening — Build Plan

**Status:** 2026-12-29. Settled build plan implementing `AR-D1`–`AR-D7` from [`audit-remediation-and-testing-hardening.md`](audit-remediation-and-testing-hardening.md). Structured into three waves so all 5 AGY drain lanes stay saturated with minimal file overlap.

> **Precedence.** Keep changes strictly inside each task's owned paths. Write failing tests first for every bug fix where practical, run fast targeted tests during development, and let the landing gate run full checks. Preserve additive client/server skew compatibility and canonical-Markdown-before-SQLite write ordering throughout.

## Wave Map

| Wave | Tasks | Primary paths |
| :--- | :--- | :--- |
| Wave 1 (parallel, 5 lanes) | `ar-1`, `ar-2`, `ar-5`, `ar-7`, `ar-11` | `store`/`config`, `policy`/`model`, `index`, `web`/`frontend/src`, release/CI/tools/scripts |
| Wave 2 (disjoint packages) | `ar-3`, `ar-6`, `ar-8`, `ar-9`, `ar-10` | `server` routes, `hub`, `frontend` CSS/E2E, `cli`, `sync/github` |
| Wave 3 | `ar-4`, `ar-12` | `server` unified write/idempotency/sanitizer, `android/` + `android.yml` |

## Tasks

### Task ar-1: Harden store and config boundaries, atomicity, and unknown-YAML preservation

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `MarkdownStore.getProjectLocked` validates `slug` with `model.ValidateProjectSlug` and verifies `filepath.Rel(s.root, projFile)` stays inside `s.root`; `GitHubOrgConfig.Validate()` validates and lowercases `FallbackProject`.
  - **c2:** `Config.ValidateTokens()` and `ResolveTokenScopes()` enforce a closed `ValidTokenKind` enum (`""`, `"project"`, `"jail"`, `"poller"`, `"bridge"`, `"proxy"`) so typos fail closed instead of becoming unscoped bearer tokens.
  - **c3:** `EnsureHumanToken` fsyncs its temp file and avoids TOCTOU overwrites; `editGitHubUpstream` serializes concurrent updates under a mutex and clears stale YAML node children/aliases.
  - **c4:** `UpdateTicketWithJudgments` detects in-place slice/map/pointer mutations (deep copy or serialized byte comparison) and removes newly created sidecars on rollback; `MoveTicketIf` stages rewritten files with rollback on error and propagates non-`ErrNotExist` `comments/` read errors; `ChangeCommentTrust` attaches `Request`/`Response` and propagates non-`ErrNotExist` comment errors; `UpdatePolicyProposal`, `UpdateBridgeOutboxItem`, and `UpdatePRAction` lock `ID` against mutation and fail/report corrupt YAML.
  - **c5:** Unknown YAML fields are preserved across read-modify-write for `comments/*.md`, `project.yaml`, `subscriptions.yaml`, and policy/outbox/PR-action sidecars, backed by a table-driven round-trip test plus traversal, invalid-kind, and fault-injection tests.

**Primary paths:** `internal/store/`, `internal/config/`.

### Task ar-2: Fix policy algebra, model slug/tree edge cases, and add Config-to-Policy Cartesian matrix

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `policy.Principal` carries sticky `BindingEnforced bool` so narrowing or invalidating `Bindings` never flips `isBindingPrincipal` to `false`; `principalFromToken()` uses an exhaustive `switch kind` defaulting to `AnonymousPrincipal()`.
  - **c2:** `IsOwnerPrincipal` never treats `viewer`/`reporter` participants, consumers, or bridges as project owners; `trustChangeBindingOK` enforces `ScopeProject` and `Projects` for non-binding project-scoped tokens; `projectVisibleToPrincipal` honors `ScopeProject` and `len(Projects) == 0`; `isExternalUntrusted` covers `email:*` and bare `github`; `kind: proxy` matches bare-slug and `boundary:*` selectors; `evalBuiltin` denies `PrincipalConsumer` and `PrincipalBridge` on write actions.
  - **c3:** `roadmapTicketRe` matches digit-leading project slug segments (`3D-PRINTING-14`, `2FA-SERVICE-2`); `ProjectDocsConfig.EffectiveVisibilityForPath` normalizes paths and rule patterns (rejecting leading `/`, `./`, `\`); `BuildCommentTree` guards against `ParentID` cycles and normalizes case; `NormalizeGitHubRepo` handles `.git/`, uppercase `.GIT`, and rejects `..` traversal.
  - **c4:** A new `internal/policy/principal_pipeline_test.go` drives real `config.Config` -> `ValidateTokens()` -> `ResolveTokenScopes()` -> `PrincipalFromToken()` / `PrincipalFromProxy()` / `ConsumerHumanPrincipal()` across the token-kind, binding, `Projects`, `TrustChanger`, and `X-Scope-Project` matrix without hand-built `Principal{}` literals.

**Primary paths:** `internal/policy/`, `internal/model/`.

### Task ar-5: Fix SQLite index event persistence, SearchTickets deadlock, FTS5 crashes, and rebuild parity

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `MoveTicketAndEvent` routes through shared `commitEventTx` (stamping `Epoch`, provenance/lifecycle, and `appendEventTx`) and `Index.publish` enforces `Seq > 0 && Epoch != ""` for persisted events.
  - **c2:** `ListTickets` splits out `listTicketsLocked` so `SearchTickets` with empty `ftsQuery` never recursively acquires `idx.mu.RLock()`; `FlowStatsForProjects`, `CommentCounts*`, `OutgoingCountsForProjects`, and `*PRAction` hold `idx.mu.RLock()`; `ListProjectSummaries` excludes `upstreamed`/`dismissed` from `OpenCount`; `FlowStatsForProjects` filters `kind != 'roadmap'` consistently.
  - **c3:** `formatFTS5Query` tracks explicit `closed bool` for quotes (fixing `"""` and `"a""`) and quotes keyword-prefix tokens (`AND*`, `OR*`, `NOT*`, `NEAR*`), backed by a deterministic grammar-combination test against SQLite FTS5.
  - **c4:** `initSchema()` rotates `meta.epoch` whenever `curVersion != targetSchemaVersion`; `Rebuild` accepts or preserves full snapshot tables (`pr_actions`, `roadmap_entries`, `project_docs`, `snapshot_state`) and passes a `-race` concurrency deadlock test (`SearchTickets("")` + writers) and a `sqlite_master` all-table rebuild-parity test.

**Primary paths:** `internal/index/`.

### Task ar-7: Fix Web UI live SSE (`event: change`), XSS URL sinks, Sidings/Surveys/Outbox contracts, and Go-to-TS golden tests

- **After:** none
- **Seat:** tricky
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add `SafeWebURL` (`http`/`https` only) in `internal/web/links.go` and enforce it on `vantage_url` (`ResolveLinkContext` / `VantageProjectURL`), `LinkContext.DocURL`, and `RepoWebURL`; update `renderExternalImgChip` in `internal/web/images.go` to reject protocol-relative `//` URLs instead of exempting all `/`-prefixed sources; add `safeExternalHref` in `frontend/src/api/safeUrl.ts` and apply it at every external `<a href>` sink (`TicketPage`, `UpstreamFiling`, `DispatchTable`, `RoadmapPage`, `SidingsPage`, plus the new `PRActionCard.ExternalURL` link added to `OutboxPage` in c3) with hostile-scheme tests in Go and Vitest.
  - **c2:** `LIVE_EVENT_TYPES` in `frontend/src/api/sseProtocol.ts` includes `'change'` (the named frame emitted by `Server.handleWebEvents` on `GET /ui/events` in `internal/server/server.go`) plus the missing backend event types (`ticket.judgment_requested`, `ticket.build_deferred`, `ticket.judgment_decided`, `ticket.merged`, `ticket.triage_completed`, `attention.deferral_expired`); `SharedEventStream.takeLease()` resets status to `'CONNECTING'` before broadcasting; bfcache `pagehide` (`event.persisted`) suspends and re-elects on `pageshow`; `AppShell` stops fabricating green `● LIVE` when no live status is published.
  - **c3:** No Go handler changes are required for status filtering — `handleWebExternal` and `handleWebSurveys` in `internal/server/server.go` already default empty `status` to `"open"` / `"active"`, accept literal `?status=all`, and echo `SelectedStatus`. Update `SidingsPage.tsx` so `"All"` sends `{ status: 'all' }` and active `aria-pressed` reconciles against effective status (`filters.status || view.SelectedStatus || 'open'`), and update `SurveysPage.tsx` `STATUS_TABS` so `"All"` uses `value: 'all'` (`?status=all`). In `OutboxPage.tsx`: key Gate 5/6 comment rows (`OutboxData.Items`) by `${c.Ticket.id}-${c.Comment.id}`; render `OutboxProposalItem` `Proposal.rationale` and `ChangesJSON`; render `PRActionCard` payload details (`Body`, `Title`, `Repo`, `BaseBranch`, `HeadBranch`, `ReviewEvent`, `MergeMethod`), internal `/tickets/${card.DisplayID}` link, and `safeExternalHref(card.ExternalURL)` external link; surface all 6 `OutboxData` `*Unavailable` flags (`CommentsUnavailable`, `TicketsUnavailable`, `ProposalsUnavailable`, `BridgeUnavailable`, `PRActionsUnavailable`, `JudgmentRequestsUnavailable`); and keep action buttons disabled until the post-action reload settles by making `useLiveView`/`useUIView` `reload` awaitable (`() => Promise<void>`) or passing reload-in-flight state to `OutboxPage`.
  - **c4:** `RoadmapPage.tsx` treats empty or Go zero-time `time.Time` strings (`0001-01-01...`) on `RoadmapSection.PublishedAt` and `RoadmapAudienceCard.PublishedAt` as `'no data'` / unset; `BoardPage.tsx` includes `project: ''` in the `Clear` button's `onFiltersChange(...)` call, syncs `searchDraft` with `filters.q` via `useEffect`, and renders `Recently Cleared` only when `statusKey === 'active'` (with consistent empty-board copy); `DependencyGraph.tsx` maps real Flapboard statuses from `internal/model/model.go` (`open`, `triaged`, `in_progress`, `needs_info`, `paused`, `resolved`, `closed`, `wontfix`, `upstreamed`, `dismissed`) in `statusTone` and guards both `flatten()` and recursive `GraphItem` rendering with per-branch ancestor-ID cycle checks (handling shallow-copied `{ ...k, relation: n.relation }` nodes without hiding legitimate shared DAG descendants); `RenderExternal` in `internal/web/embed.go` calls `enrichBoardRowDisplay(data.Tickets)`; `frontend/src/api/types.ts` exports a `GitHubStatus` interface (plus nested `RateLimitState`/`PollerState`) matching Go `githubsync.GitHubStatus` (`internal/sync/github/github.go`) and `RateLimitState` (`internal/sync/github/budget.go`), replacing the bogus `{ Configured?, Message? }` stub on `SidingsView.GitHubStatus` and reconciling duplicate partial definitions in `frontend/src/pages/uiTypes.ts` (`GitHubStatusView`), `frontend/src/components/UpstreamFiling.tsx` (`GitHubStatusData`), and `frontend/src/pages/SidingsPage.tsx` (`SidingsWireView`).
  - **c5:** Add Go-generated golden JSON fixtures under `internal/web/testdata/view-models/*.json` (generated/verified via `Renderer.WithViewSink` in an `internal/web/` test covering `BoardData`, `ExternalData`, `SurveysData`, `RoadmapData`, `OutboxData`, `FeedbackData`, and `TicketPageData`), consume those shared fixtures in Vitest page/contract tests under `frontend/src/`, and add a real `/ui/events` `event: change` SSE frame contract test in `internal/server/ui_contract_test.go`.

**Primary paths:** `internal/web/`, `frontend/src/`, `internal/server/ui_contract_test.go` (new test file only).

### Task ar-11: Fix release ldflags version stamping, PEP 427/440 wheels, CI/release workflow gates, and dev HMR proxy

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `.goreleaser.yaml`, `.github/workflows/release.yml`, `.github/workflows/release-request.yml`, and `tools/build-wheels/main.go` all stamp `internal/buildinfo.{version,commit,dirty,buildTime}` (plus `-trimpath`), verified by a new built-binary `cmd/flapboard/version_stamp_test.go` and a `prepare-target` version exec check.
  - **c2:** `tools/build-wheels` normalizes SemVer prereleases via `semverToPEP440` with `tools/build-wheels/main_test.go` verifying PEP 427 filenames, `METADATA`, `RECORD`, and real binary execution; `release-request.yml` validates built wheels pre-tag.
  - **c3:** `tools/release-gate/gate.go` requires `"Linux (Playwright e2e)"` (with a YAML contract test against `.github/workflows/ci.yml`) and handles GitHub's 1,000-run `workflow_dispatch` pagination cap cleanly.
  - **c4:** `.github/workflows/ci.yml` adds a `validate` SHA job depended on by `check`/`e2e`/`macos`, sets `fetch-depth: 0` so `skew_fixture_test.go` passes on push/PR, and runs `go test -race -tags bridge_only ./...`; `release.yml` adds `curl -f`, rerun guards on `update-homebrew`/`dispatch-publish`, and executes changelog/writer gates from `${GITHUB_SHA}` (verified by a workflow policy test); `hero-screenshots.yml` replaces the broken `shot-scraper` YAML JS with Playwright capture.
  - **c5:** `scripts/verify-bridge-only.sh` asserts the exact unknown-flag diagnostic (`flag provided but not defined: -all-events`) with a failing runtime-error stub test and real-binary test; `tools/writer-gate/main.go` rejects unexpected positional arguments (`fs.NArg() != 0`); `Justfile` `check-ci` runs `node --test scripts/*.test.mjs` with an orphan-test check; `tools/gate/checks_test.go` verifies `go-{check,heavy}.json` `reads` coverage; `.waykeeper.toml`, `Justfile dev`, `Procfile`, and `frontend/vite.config.ts` route `$PORT` to Vite HMR while Go binds an internal backend port.

**Primary paths:** `.goreleaser.yaml`, `.github/workflows/`, `cmd/flapboard/`, `tools/`, `scripts/`, `Justfile`, `Procfile`, `.waykeeper.toml`, `frontend/vite.config.ts`, `internal/store/skew_fixture_test.go`.

### Task ar-3: Add declarative server route registry, CSRF/human-gate on feedback and siding repo, logout, and scope enforcement

- **After:** ar-1
- **Seat:** tricky
- **Waits on questions:** none
- **Criteria:**
  - **c1:** All HTTP routes in `internal/server/server.go` (`registerRoutes`: API and Web UI routes) and `internal/server/ui_api.go` (`registerUIAPIRoutes` and `registerUIMutationRoutes`) register through a single declarative `routeSpec` registry (e.g. `internal/server/routes.go`) declaring pattern, auth tier (`public`, `requireAuth`, `requireAdminAuth`, `requireBearerOrAdminHumanSession`, `requireAuthOrHumanSession`, `requireAuthOrWebSession`, `requireHumanApproval`, web public, web protected, web human-gated, UI read, UI human-gated JSON), human-gate/CSRF flag, scope class, and policy action while preserving conditional registration for `!s.opts.DisableWebUI` and `s.webAuthEnabled()`. Enforce with an AST test (`go/parser`) rejecting raw `.Handle(` / `.HandleFunc(` calls on the server mux outside the registry registrar.
  - **c2:** Register `POST /ui/feedback`, `POST /v1/ui/feedback`, `POST /ui/sidings/{slug}/repo`, and `POST /v1/ui/sidings/{slug}/repo` as human-gated web / JSON-mutation routes (`requireWebAuth` + `requireHumanApproval`, enforcing host-admin human cookie + `checkSameOriginCSRF`); in `handleWebFeedbackSubmit`, enforce `s.scopeProject(r)` against `hub.SelfFeedbackProject` (returning `404` on mismatch), derive the approving actor from the authenticated human session (`s.outboxHumanActor(r)`) instead of trusting caller-supplied `approved_by`, and sanitize the JSON response ticket through `s.newWebReadGateForRequest(r).sanitizeTicket`; in `handleWebSidingRepo`, enforce `s.newWebReadGateForRequest(r).allowsProjectDiscover(slug)` (returning `404` on mismatch) and pass `ScopeProject: s.scopeProject(r)` and `Actor: s.outboxHumanActor(r)` to `s.hub.UpdateProject`. Guard `POST /v1/admin/reindex` (`handleReindex`) with `requireAdminAuth` requiring a valid unscoped hub bearer token (`p := s.principalFromRequest(r)`: `p.Kind == policy.PrincipalHub && !p.BindingEnforced && len(p.Projects) == 0 && p.ScopeProject == "" && len(s.boundProjects(r)) == 0 && s.scopeProject(r) == ""`), returning `403` for scoped, binding, proxy, bridge, poller, or jail tokens. Update `handleWebLogout` (`POST /logout`) to expire every cookie returned by a shared `s.allSessionCookieNames()` helper containing both `s.webAuthCookieName()` (default `config.DefaultWebAuthCookieName` = `"flapboard_web_token"`) and `humanSessionCookieName` (`"flapboard_human_session"`).
  - **c3:** In `handleAdoptProject` (`internal/server/server.go`), when `strings.TrimSpace(req.FromInbox) != ""`, enforce `inbox` scope (reject when `s.scopeProject(r) != "" && s.scopeProject(r) != model.InboxProject` or `len(bound) > 0 && !slices.Contains(bound, model.InboxProject)`) and `enforceActionPolicy(w, r, policy.ActionTicketMove, policy.Resource{Project: model.InboxProject})`, and filter/sanitize `moved` tickets through `movedGate.allowsTicket(t)` + `movedGate.sanitizeTicket(t)` (replacing bare `movedGate.deriveTicket(t)`). In `handleCreatePolicyProposal` (`internal/server/outbox_gates.go`), enforce `bound := s.boundProjects(r)` (when `len(bound) > 0`, require non-empty `project` within `bound` with `403 project_out_of_scope` otherwise, preserving `404` when `scope != ""` and `project != scope`) and `enforceActionPolicy(w, r, policy.ActionPolicyPropose, policy.Resource{Project: project})`. Across Web Outbox and human-gated web mutations, match `judgment_api.go`'s `newWebReadGateForRequest(r)` + `s.scopeProject(r)` confinement: `handleWebOutboxApprove` / `handleWebOutboxReject` (`server.go`, check `gate.ticketIDReadable(ticketID)` -> `404`); `handleWebOutboxAdmit` / `handleWebOutboxDecline` / `handleWebOutboxApproveBuild` / `handleWebOutboxDeclineBuild` / `handleWebOutboxSkip` (`outbox_gates.go`, check `gate.ticketIDReadable(ticketID)` -> `404` and pass `s.scopeProject(r)` instead of `""`); `handleWebOutboxProposalApprove` / `handleWebOutboxProposalReject` (`outbox_gates.go`, check `s.hub.Store().GetPolicyProposal(pid)` against `gate.proposalReadable(prop.Project)` and reject hub-wide `prop.Project == ""` when `gate.bound != nil` / `s.scopeProject(r) != ""` -> `404`); `handleWebPRActionApprove` / `handleWebPRActionReject` (`pr_actions.go`, check `s.hub.Store().GetPRAction(id)` via `gate.ticketIDReadable(action.TicketID)` -> `404`); `handleWebOutboxBridgeApprove` / `handleWebOutboxBridgeReject` (`bridge_api.go`, check `s.hub.Store().GetBridgeOutboxItem(id)` via `s.bridgeOutboxVisible(gate, item)` -> `404`); `handleWebRoadmapApprove` (`server.go`, check `gate.allowsProjectDiscover(slug)` -> `404`); and `handleWebGitHubEnable` (`server.go`, reject project-scoped requests where `s.scopeProject(r) != ""` with `403`). In `subscriptionProject` (`internal/server/subscription_api.go`), enforce `if scope := s.scopeProject(r); scope != "" && project != scope` (closing the multi-project token bypass where `boundProjects(r)` returns full `ts.bound` instead of the narrowed `X-Scope-Project`). In `handleBridgeSync` (`internal/server/bridge_api.go`), authorize the caller against the bridge's configured allowlisted local projects before decoding/reporting payload or allowlist errors so unconfigured bridges (`404`), bad JSON (`400`), unmapped remote projects, and empty `{"tickets":[]}` payloads cannot enumerate bridge names or allowlists; empty-ticket payloads require at least one discoverable + `policy.ActionBridgeSync`-authorized allowlisted local project on that bridge. In `handleListRoadmap` (`internal/server/roadmap_api.go`), apply `g.projectEntryLinks(out[i])` to every returned entry in the source-view branch (`view.kind != viewAudience`, stripping unreadable `MaterializedTicket`, `OriginatingTickets`, and `NeedsRebind`); in `handleMaterializeRoadmap` (`internal/server/roadmap_api.go`), require `fresh.allowsTicket(t)` (`writeNotFoundItem(w)` when denied) and apply `fresh.sanitizeTicket(t)` (replacing bare `fresh.redactRequest(t)`) in the source-view branch.
  - **c4:** A Route Security-Matrix test (`internal/server/routes_test.go`) iterates over registered `routeSpec` entries (covering both `/ui/*` and `/v1/ui/*` routes) verifying unauthenticated `401` (or login redirect for HTML browser pages), CSRF `403` on human-gated mutations, non-admin `403` on `POST /v1/admin/reindex`, `POST /logout` clearing all `allSessionCookieNames()` cookies, and `X-Scope-Project` isolation across c2/c3 endpoints.

**Primary paths:** `internal/server/{server,routes,ui_api,human_auth,outbox_gates,pr_actions,bridge_api,subscription_api,roadmap_api}.go` and corresponding tests.

### Task ar-6: Fix Hub core concurrency, duty wakes, lifecycle normalization, Gate 1 PR actions, and bridge/roadmap races

- **After:** ar-1, ar-2, ar-5
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `dutyProjectsForStatus` adds bare `t.Project` for `RoleOwner` (fixing reopen wakes), backed by an exhaustive `ActionableFor` role-matrix test.
  - **c2:** `busMu` (`sync.RWMutex`) guards `pubsub` `Sub`/`TryPub`/`Unsub`/`Shutdown` so `Hub.Close()` cannot deadlock; `AddComment`/`RecordResponse` use `LookupIdempotencyRecord` checking `ticket_id` with in-flight duplicate reservation; `Hub.New()` unifies onto `h.Reindex()` / `Rebuild(StoreSnapshot)` with a 0-ticket hub restart parity test.
  - **c3:** `judgment.go` and `pr_actions.go` normalize `model.LifecycleAdmitted -> lifecycle.StateTriaging` centrally (fixing 409 crashes on auto-admitted tickets), backed by real-intake-to-judgment tests without `setLifecycle` cheats; `ProposePRAction` and `ApprovePRAction` fail closed on Gate 1 `quarantined`/`declined` tickets.
  - **c4:** `TrackPRByURL` verifies `existing.Project == targetProject` (and `ScopeProject`); `ApproveBridgeOutboxItem` locks on canonical `item.ID` and `RejectBridgeOutboxItem` shares that lock; `revalidateBridgePayload` re-fetches live local tickets for all staged items (not just reply carriers).
  - **c5:** `transitionLifecycle` executes `lifecycle.Step` inside `store.UpdateTicket`; `applyPublicRoadmap` shares 304's opt-out/revocation/tuple-drift guards and `RetrievePublicRoadmap` ignores single-caller context cancellation for withdrawal; `SyncDocs` holds a mutex, `EditComment` holds the outbox lock, `MergeTicket` prevents concurrent cycles and emits fulfillment notifications, and `UpdateTicketWithComment` uses `prep.updated.ID` on unmaterialized roadmap entries — all backed by `-race` concurrency tests.

**Primary paths:** `internal/hub/`.

### Task ar-8: Fix CSS specificity/collisions and build deterministic seed-before-serve Playwright E2E suite

- **After:** ar-7
- **Seat:** tricky
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `.ds-shell a` and `.ds-shell a.btn` use `:where(...)` in `tokens.css` so `.btn-primary`, `.btn-muted`, `.ds-dp-external`, `.project-ref`, and `.comment-id` win cleanly; `TicketPage.css` removes the global `.sp-*` dark-hex collision and restores `display: table` on `.survey-metrics`; mobile `DenseTable` retains readable column widths inside its horizontal scroll container.
  - **c2:** `css-hygiene.test.ts` fails on (a) unscoped top-level bare `.class` definitions outside `@media` appearing in more than one `.css` file — permitting ancestor/contextual mentions (e.g. `.ds-shell a.*`), container-scoped overrides (e.g. `.outbox-edit-details .btn`, `.concourse-page > .ds-page-head`, `.active-survey-main .ds-dp-canon`), and `@media` responsive overrides (e.g. `shell.css`/`dispatch.css` `@media (max-width: 860px)` rules) — after consolidating the existing bare cross-file duplicates (`.sp-responded`/`.sp-acked`/`.sp-pending`, `.band-title`, `.outbox-gate-empty`/`.outbox-safety-strip`/`.outbox-disabled-reason`/`.outbox-effect`, `.ds-health`/`.ds-waiting`/`.ds-filter-chips`/`.ds-chip`) into a single owning stylesheet or container-scoped override without altering effective computed styles; (b) hardcoded `#hex`, `rgb(...)`, and `rgba(...)` color literals (including `var(--..., #fallback)`) in `.css` files outside `design-system/tokens.css`, moving existing literals into semantic tokens in `tokens.css`; (c) unconditional (non-`@media`) `display: flex|grid|block` — and any `display: flex|grid` regardless of `@media` — on HTML table selectors (`table`, `thead`, `tbody`, `tfoot`, `tr`, `td`, `th`) or table classes (`.dense-table`, `.ds-dispatch`, `.ds-health`, `.survey-metrics`), explicitly keeping the intentional `@media (max-width: 860px)` `display: block` stacked-card reflow on `.ds-dispatch` in `dispatch.css`; and (d) dynamic `<a href={...}>` expressions that bypass `safeExternalHref(...)` / `safeLinkHref(...)` and are not static `#` fragments, single-slash `/` app-relative paths (rejecting protocol-relative `//`), or fixed `https://` origin templates, guarding the remaining dynamic sinks in `MarkdownView.tsx` (`MentionLink`, Markdown links) and `ProjectCard.tsx` (`ProjectCardLink`).
  - **c3:** `frontend/e2e/start-server.sh` starts a temporary seed hub on a separate ephemeral port, completes all seeding against it, shuts it down cleanly (`kill` + `wait`), and only *then* serves on the E2E port (`$port`). Preserve existing `seed-demo` resolved tickets (`ACME-3`, `ORBIT-4`, `BEACON-2`, `HARBOR-3`, `PRISM-2`), the existing `flapboard survey` ticket, and existing `Needs You` ticket IDs (`ACME-7..9`, `BEACON-5..13`) by appending any additional tickets after the `Needs You` block (or in `orbit-ui`/`harbor-sync`/`prism-docs`). Seed the missing fixtures without `sharing.yaml` or git checkouts: (a) published and unpublished (zero-`PublishedAt`) roadmaps by writing canonical `.e2e-store/store/acme-api/snapshots/roadmap.json` (`synced_at: "$seed_at"`, non-empty `content_hash`, public entry) and `.e2e-store/store/beacon-cli/snapshots/roadmap.json` (`synced_at: "0001-01-01T00:00:00Z"`, non-empty `content_hash`, public entry) and triggering remote `./flapboard reindex --url "$seed_url" --token "$tok"` (`POST /v1/admin/reindex` -> `Hub.Reindex` -> `LoadRoadmapSnapshot`/`UpsertRoadmapSnapshot`, which preserves both `synced_at` timestamps verbatim — do not use offline `--config` reindex, which skips roadmap snapshots); (b) pending policy proposal via `curl` `POST /v1/policy/proposals` (`Authorization: Bearer $tok`, `X-Actor: e2e`, `{"project":"acme-api","title":...,"rationale":...,"changes":...}`); and (c) two Gate 5/6 replies sharing `c1` on two distinct tickets by attaching canonical `external_ref` (`adapter: github`, `kind: issue`, `key`, `url`, `state: open`) to two appended tickets, running remote `./flapboard reindex --url "$seed_url" --token "$tok"`, and adding each ticket's first `--public` comment via `flapboard comment <ID> --public` (or writing canonical `c1` comments with `visibility: public`, `external_state: pending_approval` and reindexing via `--url`).
  - **c4:** `frontend/playwright.config.ts` separates read-only/visual specs (`visual-baselines.spec.ts` and read-only view/ticket assertions) from mutating specs (`needs-you.spec.ts` and isolated live-SSE post-reconcile mutating specs) via Playwright project ordering (`dependencies`) or isolated stores so `Date.now()` and Needs-You mutations never contaminate `visual-baselines.spec.ts`; `auditRenderedPage` includes `.ds-sidebar` in its text-contrast/font root selector (`.ds-topbar, .ds-sidebar, header, main`); E2E covers `/sidings` and `/surveys` status tabs, Board `Clear`/`Resolved`, survey scorecard table, populated `/roadmap` (zero `0001-01-01`), two-ticket `c1` outbox independence, and post-reconcile live `event: change` delivery.

**Primary paths:** `frontend/src/design-system/*.css`, `frontend/src/pages/*.css`, `frontend/src/components/*.css`, `frontend/src/components/{MarkdownView,ProjectCard}.tsx`, `frontend/src/api/safeUrl.ts`, `frontend/src/design-system/css-hygiene.test.ts`, `frontend/e2e/`, `frontend/playwright.config.ts`.

### Task ar-9: Unify CLI flag parsing, Goldfish contract matrix, discovery parity, and watch/SSE client hardening

- **After:** ar-1
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Shared `parseCommandFlags` (built on `parseVariadicFlags`) replaces ad-hoc parsing in `search`, `github`, `policy`, `trust`, `pr`, and `merge`, rejecting unexpected positionals and supporting interspersed flags.
  - **c2:** `cmdComment` checks `--revision`+`--edit` before returning; `ack --revision ""` fails closed via `fs.Visit`; `unwatch` works in `FLAPBOARD_AUTH=proxy` mode without `FLAPBOARD_ACTOR`; `roadmap-version request-refresh`/`verify` honor `--json` and `list` honors `--project`; `docs sync` rejects empty `--path ""` and refuses zero-match globs; `--type siding` normalizes to `external` on the wire.
  - **c3:** `commandRegistry <-> Run()` bijection test covers `merge`, `branch-event`, and `release-event`; `docs.go` splits `--all-events` text into `!bridge_only` so `-tags bridge_only` builds leak zero banned flags.
  - **c4:** `watch --cursor-file` + `--after-seq`/`--since` never regresses saved `seq` to `0`; `consumeSSEStreamBatch` checks `sc.Err()` and resets `event:`/`id:` on blank lines; `watchStream` retries on attention `io.ReadAll` errors and advances `afterEpoch`/`afterSeq` across reconnects; `watch_liveness.go` closes idle connections on exit and fixes the `idleWatchdog` `kick()`/`stop()` race.
  - **c5:** Goldfish CLI contract matrix (JSON honesty, dead flags, extra positionals, interspersed flags, proxy auth, older-hub wire skew), SSE fuzz/error tests, and stateful `--for` reconnect tests pass under `-race`.

**Primary paths:** `internal/cli/`.

### Task ar-10: Fix GitHub Sync CI starvation, ExecRunner timeout, status parsing, pagination, and quota/cache bounds

- **After:** ar-1
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `syncPulls` runs its throttled CI/review re-check loop even when `/pulls` returns `200 OK`, verified by a multi-PR active-repo test where PR `#1` is unchanged while PR `#2` updates.
  - **c2:** `ExecRunner.Run` enforces a per-command timeout even when parent `ctx` has no deadline; `isStaleSHAError` and `pagesWithETags` parse structured HTTP status codes instead of matching `"409"`/`"304"` inside CLI args, verified against PR `#304`/`#409` with a fidelity `ghFakeRunner` matching `ExecRunner`'s exact error wrapper.
  - **c3:** `ciStatus` and `reviewDecision` paginate beyond 100 items without dropping page 2+ failures/reviews; `syncPullReviewBodies` avoids redundant uncached fetches.
  - **c4:** `Governor.after` clears/ignores healthy `304` `exit status 1` so `LastError` is never overwritten; `Governor.before` keeps `conditionalFloor <= paidFloor` across small Search limits (property-tested); `syncPRSearch` uses ETag caching on repeat cycles; `projectState.bodies`/`etags`/`prSeen` evict closed PRs and superseded SHAs under a churn-bounded scale test.

**Primary paths:** `internal/sync/github/`.

### Task ar-4: Unify server ticket-write loader, principal-scoped idempotency, provenance, and reflection-enforced exhaustive sanitizer

- **After:** ar-2, ar-3, ar-6
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** A single `loadTicketForWrite` helper fixes `trust_api.go`'s short-circuit empty-`200` bug and eliminates `403` vs `404` existence oracles across `enforceTicketPolicy`, `enforceUpdateTicketPolicy`, `enforceTicketMovePolicy`, and `composite.go`, backed by a Uniform-404 write oracle test comparing `{missing, cross-project, forbidden-compartment}`.
  - **c2:** A single `addCommentInput` constructor propagates token `Provenance` and `Trust` across `handleAddComment`, `handleAddCommentRevision`, `handleAddResponse`, and `handleAddResponseRevision`.
  - **c3:** `Idempotency-Key` is namespaced by authoritative principal + target project, and both `handleCreateTicket` and `handleCreateRequest` enforce unconditional `!gate.allowsTicket(created)` on replay; `GET /v1/policy/explain` and `GET /v1/policy/rules` enforce discoverability and `X-Scope-Project`.
  - **c4:** `sanitizeTicket`, `sanitizeEvent`, `graph_api.go`, and `merge_api.go` redact `DuplicateOf`, `Reporter`, `Event.Actor`, and `ticket.merged` payload refs; `internal/server/sanitize_exhaustive_test.go` uses reflection over `model.Ticket`, `model.Comment`, and `model.Event` with a hidden-project canary check to fail whenever any new field is unclassified.

**Primary paths:** `internal/server/{server,trust_api,composite,policy_api,merge_api,graph_api}.go` and corresponding tests.

### Task ar-12: Harden Android companion app P0/P1 security, API 34+ crashes, outbox/SSE, and add fatal Lint + Robolectric CI gate

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `flapboard://pair` opens an explicit confirmation UI instead of silently overwriting credentials and syncing; global `usesCleartextTraffic="true"` is replaced by a scoped `network_security_config.xml`.
  - **c2:** `QuickCaptureTileService` uses `PendingIntent` (`TileServiceCompat.startActivityAndCollapse`) on API 34+; `AndroidManifest.xml` declares `<queries>` for `android.speech.RecognitionService` and `android:dataExtractionRules` excluding credentials XML; `CredentialStore` recovers gracefully from Keystore corruption instead of crash-looping.
  - **c3:** `FlapboardApiClient` handles malformed URLs/headers and non-JSON 2xx responses without uncaught `IllegalArgumentException`/`SerializationException`; `OutboxSyncWorker` implements atomic Room `QUEUED -> SENDING` claim + startup recovery, batch `PAUSED_AUTH`, `ExistingWorkPolicy.KEEP`, `OutboxEngine.computeBackoffSeconds`, and `withContext(Dispatchers.IO)`.
  - **c4:** `ForegroundSseClient` and `ThreadScreen` share an app-scoped `OkHttpClient`, persist `<epoch>:<seq>` cursor, handle `resync_required`, back off on clean EOF, cancel blocking calls on coroutine cancellation, respect `repeatOnLifecycle(STARTED)`, and track moved-ticket canonical IDs/aliases.
  - **c5:** `android/app/build.gradle.kts` enables fatal Android Lint and Kotlin `-Werror`, adds Robolectric + Room-testing + WorkManager-testing + `MockWebServer` + headless Compose UI tests exercising `:app` (deep-link confirmation, SDK 33–35 `TileService`, Keystore recovery, outbox concurrency/401, SSE EOF/resync/cancel), and `.github/workflows/android.yml` runs `:app:lintDebug` alongside tests and APK assembly.

**Primary paths:** `android/`, `.github/workflows/android.yml`.

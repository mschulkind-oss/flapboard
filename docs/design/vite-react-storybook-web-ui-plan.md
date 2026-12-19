---
title: "Implementation Plan — Vite + React + Storybook Web UI & Design System"
status: accepted
stage: DECIDED
planning-actions: none
next: "Cut over in eight parts that each land green: fe-7 frees /v1/ui/* from the templates, fe-7b to fe-7d move server tests to /v1/ui/* JSON, fe-9 relocates frontend build caches out of node_modules and wires storybook-build into check-ci (in parallel), fe-7e closes the React gaps after fe-9 (alongside fe-7 to fe-7d), fe-7d also records the legacy density baseline, fe-7f serves the SPA shell, fe-7g verifies 56/56 against that baseline after fe-7f and fe-9, and fe-7h then retires the templates."
depends-on:
  - ./vite-react-storybook-web-ui.md
tags: [plan, web-ui, frontend, design-system, storybook]
summary: "Build plan for migrating Flapboard's Web UI to a Vantage-style Vite + React + TypeScript SPA with a formal DESIGN.md design system and Storybook audit workbench."
---

# Implementation Plan — Vite + React + Storybook Web UI & Design System

Parent design: [`docs/design/vite-react-storybook-web-ui.md`](vite-react-storybook-web-ui.md).

## Tasks

### Task fe-1: Scaffold Vantage-style Vite + React workspace, Go embed package, Justfile, Procfile, and CI

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Change:** Set up a root npm workspace (`package.json`, `package-lock.json`) containing `frontend/` (Vite + React 19 + TypeScript + React Router + Vitest + Testing Library + ESLint + Prettier). Add `web/embed.go` (`//go:embed all:dist` exporting `Dist()` and `IndexHTML()`) and `web/dist/.gitkeep` while gitignoring `web/dist/*` (except `.gitkeep`) and `frontend/dist/`. Mirror `mschulkind-oss/vantage`'s `Justfile` recipes (`setup`, `web-sync`, `build`, `build-bin`, `install`, `deploy`, `dev` via `overmind` + `Procfile`, `storybook`, `storybook-build`, `check-ci`). Leave `release` untouched: fe-8 owns release changes. `just dev` keeps its `[port | host:port | host port]` arguments and `.dev-store/` seeding (design D-FE6), and update `.github/workflows/ci.yml` to run `npm ci`, `just build`, and `just check-ci` without breaking Go-only `pack.toml` builds.
- **Tests first:** Add `web/embed_test.go` verifying `web.Dist()` and graceful handling when `index.html` is absent, plus a baseline Vitest smoke test in `frontend/src/App.test.tsx`.
- **Fences:** `package.json`, `package-lock.json`, `.gitignore`, `Procfile`, `Justfile`, `.github/workflows/ci.yml`, `web/embed.go`, `web/embed_test.go`, `web/dist/.gitkeep`, `frontend/package.json`, `frontend/tsconfig.json`, `frontend/tsconfig.app.json`, `frontend/tsconfig.node.json`, `frontend/vite.config.ts`, `frontend/eslint.config.js`, `frontend/index.html`, `frontend/src/main.tsx`, `frontend/src/App.tsx`, `frontend/src/App.test.tsx`, `frontend/src/test/setup.ts`.
- **Criteria:**
  - **c1:** `just web-sync`, `just build`, `just build-bin`, and `just check-ci` all pass cleanly; `web/dist/` remains untracked by git (`git status` clean after `just build`).
  - **c2:** `go build ./cmd/flapboard` still succeeds even when `web/dist/` contains only `.gitkeep` (preserving `yolo pack` builds without npm).

### Task fe-2: Build DESIGN.md, Design System primitives, and Storybook audit workbench

- **After:** fe-1
- **Seat:** build
- **Waits on questions:** none
- **Change:** Author `DESIGN.md` defining Flapboard's formal design system (Softened Dark and Warm Limestone Light tokens, contrast floors, typography, tabular numerals, explicit `px` column widths under `table-layout: fixed`, badge taxonomy, honest absence `no data` vs `—`, and empty-state patterns). Implement `frontend/src/design-system/tokens.css` and reusable React primitives (`AppShell`, `Band`, `DenseTable`, `StateCluster`, `Badge`, `ReplyPill`, `BarInline`, `CmdCopy`, `HonestValue`, `EmptyState`, `Notice`, `Disclosure`, `SplitFlapTicker`). Configure Storybook (`@storybook/react-vite`) in `frontend/.storybook/` with a Dark/Light theme toolbar decorator and viewport presets (`1280×800`, `1440×900`, `1920×1080`, `390×844`), and write comprehensive `.stories.tsx` files for every primitive covering normal, long/wrapped, clipped, `no data`, `—`, and narrow states.
- **Tests first:** Add Vitest component tests for `DenseTable`, `StateCluster`, `HonestValue`, `CmdCopy`, and `AppShell` (theme persistence + sidebar line filter), and verify `just storybook-build` succeeds with zero warnings or errors.
- **Fences:** `DESIGN.md`, `package.json`, `package-lock.json`, `frontend/package.json`, `frontend/.storybook/main.ts`, `frontend/.storybook/preview.tsx`, `frontend/.storybook/storybook.lock`, `frontend/src/design-system/tokens.css`, `frontend/src/design-system/index.ts`, `frontend/src/design-system/AppShell.tsx`, `frontend/src/design-system/AppShell.stories.tsx`, `frontend/src/design-system/Band.tsx`, `frontend/src/design-system/Band.stories.tsx`, `frontend/src/design-system/DenseTable.tsx`, `frontend/src/design-system/DenseTable.stories.tsx`, `frontend/src/design-system/StateCluster.tsx`, `frontend/src/design-system/StateCluster.stories.tsx`, `frontend/src/design-system/Primitives.tsx`, `frontend/src/design-system/Primitives.stories.tsx`, `frontend/src/design-system/SplitFlapTicker.tsx`, `frontend/src/design-system/SplitFlapTicker.stories.tsx`, `frontend/src/design-system/design-system.test.tsx`.
- **Criteria:**
  - **c1:** `just storybook-build` compiles cleanly and every primitive in `DESIGN.md` has interactive Storybook stories supporting Dark/Light switching and all 4 operator viewport presets.
  - **c2:** All design-system unit tests pass and enforce honest absence (`no data` vs `—` vs `0`), explicit table column widths, and clipboard copy behavior.

### Task fe-3: Expose additive JSON view-model API under /v1/ui/* for all seven Web UI views

- **After:** fe-1
- **Seat:** build
- **Waits on questions:** none
- **Change:** Add read-only JSON view-model endpoints in `internal/server/ui_api.go` (`GET /v1/ui/board`, `GET /v1/ui/tickets/{id}`, `GET /v1/ui/sidings`, `GET /v1/ui/surveys`, `GET /v1/ui/outbox`, `GET /v1/ui/roadmap`, `GET /v1/ui/feedback`) returning the exact server-computed structs already built for the Web UI (respecting bearer auth, `X-Scope-Project` isolation, read-only mode, and browser session cookie status). Ensure existing `/ui/*` POST mutation handlers also return structured JSON when the client sends `Accept: application/json`, while keeping existing HTML form redirects intact for backwards compatibility.
- **Tests first:** Write `internal/server/ui_api_test.go` covering all 7 `/v1/ui/*` endpoints, `X-Scope-Project` cross-project `404` isolation, read-only/unauthenticated flags, and JSON mutation responses.
- **Fences:** `internal/server/server.go`, `internal/server/ui_api.go`, `internal/server/ui_api_test.go`, `internal/server/web_aggregates.go`.
- **Criteria:**
  - **c1:** All 7 `/v1/ui/*` endpoints return typed JSON with identical scoping, auth, and honest-absence flags as the existing server view models.
  - **c2:** All existing `/v1/*` API, SSE, and `/ui/*` HTML routes remain 100% backwards-compatible.

### Task fe-4: Build Concourse Board (/) and Sidings (/sidings) React pages with live SSE and Storybook stories

- **After:** fe-2, fe-3
- **Seat:** build
- **Waits on questions:** none
- **Change:** Implement typed API + SSE (`/v1/events`) client hooks in `frontend/src/api/` with reconnect backoff and `LIVE`/`RECONNECTING` state. Build `BoardPage` (`/`) with split-flap ticker, time-windowed health table + sparklines, waiting-on-other-lines panel, instant filter/search bar, dense dispatch table, and recently cleared section. Build `SidingsPage` (`/sidings` and `/external` alias) with summary table, GitHub upstream disclosure, controls bar, dense sidings table, and copyable starter commands. Add full page-level Storybook stories for both pages (populated, filtered, empty, dark, light).
- **Tests first:** Add Vitest + Testing Library tests for `BoardPage`, `SidingsPage`, and the SSE hook (reconnect + live refresh).
- **Fences:** `frontend/src/api/client.ts`, `frontend/src/api/types.ts`, `frontend/src/api/sse.ts`, `frontend/src/api/sse.test.ts`, `frontend/src/pages/BoardPage.tsx`, `frontend/src/pages/BoardPage.stories.tsx`, `frontend/src/pages/BoardPage.test.tsx`, `frontend/src/pages/SidingsPage.tsx`, `frontend/src/pages/SidingsPage.stories.tsx`, `frontend/src/pages/SidingsPage.test.tsx`.
- **Criteria:**
  - **c1:** `/` and `/sidings` render live data from `/v1/ui/board` and `/v1/ui/sidings`, update automatically on `/v1/events` SSE messages, and support URL-synced filtering and search.
  - **c2:** Both pages have Storybook stories and pass all Vitest tests and `just storybook-build`.

### Task fe-5: Build Ticket Detail (/tickets/:id) React page with branching discussions, dependency graph, and Storybook stories

- **After:** fe-2, fe-3
- **Seat:** build
- **Waits on questions:** none
- **Change:** Implement `TicketPage` (`/tickets/:id`) with the sticky Ticket Info inspector (metadata, trust/provenance, aliases, labels/topics, external GitHub link), rendered Markdown body with clickable `@project` mention hover cards, branching comment thread tree (arbitrary depth with capped indentation, resolve/reopen badges, internal vs public indicators), quiet ticket-scoped GitHub upstream filing panel for Siding tickets, and an interactive ticket dependency graph panel (grouped by project, expandable/collapsible nodes, keyboard-accessible fallback list). Add comprehensive Storybook stories covering active, linked, quarantined, deep-threaded, siding, and multi-project dependency-graph tickets.
- **Tests first:** Add Vitest tests for `TicketPage` covering thread rendering, `@project` hover cards, dependency graph expand/collapse + accessible list parity, and 404/error states.
- **Fences:** `frontend/src/pages/TicketPage.tsx`, `frontend/src/pages/TicketPage.stories.tsx`, `frontend/src/pages/TicketPage.test.tsx`, `frontend/src/components/CommentThread.tsx`, `frontend/src/components/DependencyGraph.tsx`, `frontend/src/components/DependencyGraph.stories.tsx`, `frontend/src/components/MarkdownView.tsx`.
- **Criteria:**
  - **c1:** `/tickets/:id` provides full parity with the Go ticket view plus an interactive, keyboard-accessible dependency graph component.
  - **c2:** Storybook stories and Vitest tests cover normal, deep-nested, siding, and inaccessible/partial dependency states.

### Task fe-6: Build Outbox (/outbox), Surveys (/surveys), Roadmap (/roadmap), and Feedback (/feedback) React pages with Storybook stories

- **After:** fe-2, fe-3
- **Seat:** build
- **Waits on questions:** none
- **Change:** Implement `OutboxPage` (`/outbox`, 6-gate summary table with explicit `px` widths, session/safety table with copyable `flapboard auth browser`, and inline approve/edit/reject actions for all gates), `SurveysPage` (`/surveys`, dense progress bars without ellipsis clipping, response tables, and lifecycle status), `RoadmapPage` (`/roadmap`, compartment-scoped roadmaps, charters, and registered docs viewer), and `FeedbackPage` (`/feedback`, composer + delivery status table + upstream disclosure). Add Storybook page stories for all four pages (populated, locked/read-only, and empty states).
- **Tests first:** Add Vitest tests covering Outbox gate rendering + locked vs unlocked approval actions, Surveys progress display, Roadmap doc selection, and Feedback delivery status + submission.
- **Fences:** `frontend/src/pages/OutboxPage.tsx`, `frontend/src/pages/OutboxPage.stories.tsx`, `frontend/src/pages/OutboxPage.test.tsx`, `frontend/src/pages/SurveysPage.tsx`, `frontend/src/pages/SurveysPage.stories.tsx`, `frontend/src/pages/SurveysPage.test.tsx`, `frontend/src/pages/RoadmapPage.tsx`, `frontend/src/pages/RoadmapPage.stories.tsx`, `frontend/src/pages/RoadmapPage.test.tsx`, `frontend/src/pages/FeedbackPage.tsx`, `frontend/src/pages/FeedbackPage.stories.tsx`, `frontend/src/pages/FeedbackPage.test.tsx`, `frontend/src/App.tsx`.
- **Criteria:**
  - **c1:** All four pages render live data, preserve read-only/locked human-auth safety guarantees (never mutating host `config.yaml`), and pass Vitest tests.
  - **c2:** All four pages have interactive Storybook stories verified by `just storybook-build`.

### Task fe-7: Cut over Go server to embedded React SPA, retire legacy Go html/template files, and verify 56/56 density & overflow checks

- **After:** fe-4, fe-5, fe-6
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 1 of 8: free the `/v1/ui/*` view models from `html/template` and carry `Server-Timing`):** The first build attempt stopped because the cutover was too much for one pass. Cutting the browser routes over to the SPA broke about 45 server tests that assert legacy HTML. The `/v1/ui/*` routes also still depend on the templates, because `internal/server/ui_api.go` runs the HTML handlers with a view sink and every `Render*` method loads its template before it reaches the sink. The work is therefore split into eight parts that each land green, in this order: this part frees the JSON path from the templates; `fe-7b`, `fe-7c` and `fe-7d` move the server tests that read legacy HTML over to `/v1/ui/*` JSON while the HTML routes still exist; `fe-7e` closes the React gaps that would make the cutover a regression; `fe-7d` also captures the legacy pages' density baseline; `fe-7f` serves the SPA shell at the browser routes; `fe-7g` retargets the density script and proves 56/56 with 0px overflow, meeting or beating that baseline; and only then does `fe-7h` delete the templates and their Go code, as [design §3](vite-react-storybook-web-ui.md#3-what-done-looks-like) item 5 requires. This part changes no route and no HTML output.
- **Designer decisions for the split (owner may overturn; ledger [D-FE7 to D-FE10](vite-react-storybook-web-ui.md#4-decision-ledger)):**
  1. The seven page handlers (`handleWebBoard`, `handleWebTicket`, `handleWebExternal`, `handleWebSurveys`, `handleWebOutbox`, `handleWebRoadmap`, `handleWebFeedback`) stay as the `/v1/ui/*` view-model builders, and `Renderer.Render*` stays as their view-model step. Nobody splits the handlers into new builder functions. That split is what the first attempt could not finish, and the existing sink already separates view preparation from HTML.
  2. Tests move to `/v1/ui/*` before the cutover, not with it. A test fact that lives in the view model is asserted on the JSON field. A check on markup only (CSS classes, tab or heading copy, button labels, inline script URLs) is dropped, because the React page's Vitest tests own presentation now.
  3. The SPA shell is read from an injectable `fs.FS` (`Options.WebDist`, defaulting to `web.Dist()`), so server tests never depend on whether `just web-sync` has run.
- **Change:**
  - `internal/web/embed.go`: in each of `RenderBoard`, `RenderExternal`, `RenderSurveys`, `RenderRoadmap`, `RenderOutbox`, `RenderFeedback` and `RenderTicketDetail`, move the `r.loadTemplate(...)` call below the view-model preparation and the `if r.sink != nil { r.sink(...); return nil }` branch. With a sink set, a `Render*` call no longer touches templates. Without one, the HTML output is unchanged.
  - `internal/server/ui_api.go`, `serveUIView`: after the handler returns, copy the `Server-Timing` header from `rec.header` to `w` (when present) before `writeJSON` or `writeError`. Today only four page handlers set that header: `handleWebBoard`, `handleWebTicket`, `handleWebSurveys` and `handleWebOutbox`. So `/v1/ui/board`, `/v1/ui/tickets/{id}`, `/v1/ui/surveys` and `/v1/ui/outbox` then report the same `db`, `render` and `total` timings their HTML pages do. `/v1/ui/sidings`, `/v1/ui/roadmap` and `/v1/ui/feedback` carry no `Server-Timing`, as their HTML pages carry none today. This part adds no timing instrumentation to `handleWebExternal`, `handleWebRoadmap` or `handleWebFeedback` (designer decision `D-FE8`; the owner may overturn it).
  - **The `web.perf` log on the JSON path.** `handleWebBoard` and `handleWebTicket` call `s.logWebPerf(…, buf.Len())`, where `buf` is the HTML render buffer. Under a sink nothing is written into `buf`, so the logged `bytes` would be `0`. Also, the handler logs before `serveUIView` has serialized any JSON. The logged size must describe the response the client actually received. These changes do that (designer decision `D-FE8`; the owner may overturn it):
    - `internal/server/ui_api.go`: add a context key, `uiPerfKey`, whose value is a `*pendingWebPerf` holding the arguments of one `logWebPerf` call. `serveUIView` puts an empty one in the request context next to the sink.
    - `internal/server/server.go`: add `func (s *Server) recordWebPerf(r *http.Request, route, query string, dbCounts, dbList, dbFlow, dbProjects, render, total time.Duration, rows, respBytes int)`. When `r`'s context carries a `*pendingWebPerf`, it stores the arguments there and logs nothing. Otherwise it calls `logWebPerf` unchanged. The two handlers call `recordWebPerf(r, …)` instead of `logWebPerf(…)`, so the HTML routes log exactly as before.
    - `serveUIView`: on the success path, write the JSON through a small byte-counting `http.ResponseWriter` wrapper around `w`, passed to the existing `writeJSON`. Then, if the pending record was filled, call `logWebPerf` with its stored fields and `respBytes` set to the counted JSON body length. Error responses (status 400 or higher) log nothing, as today the handlers return before logging on errors. The `route` labels stay `/` and `/tickets/{id}`, so existing log queries keep working.
  - Move the timing tests to the JSON routes, which carry the same handler work:
    - `internal/server/server_timing_test.go`: `TestWebServerTimingHeaders`, `TestWebPerfLoggingVerboseAndSlow` and `TestWebSurveysServerTimingHeader` request `/v1/ui/board`, `/v1/ui/board?project=…`, `/v1/ui/tickets/{id}` and `/v1/ui/surveys` instead of `/`, `/?project=…`, `/tickets/{id}` and `/surveys`.
    - `internal/server/scale_test.go`, `TestScaleSpotCheck`: probes `/v1/ui/board` (with the same `project`, `q` and `status` query strings), `/v1/ui/tickets/{id}` and `/v1/ui/surveys`.
    - `docs/reference/scale-spot-check-harness.md`: name the new probe routes.
- **Tests first:** In `TestWebPerfLoggingVerboseAndSlow`, switch the verbose requests to `/v1/ui/board?project=tillr&status=open` and `/v1/ui/tickets/{id}`, read each response body, and assert that each record's `bytes` equals `len(body)` for its request. Keep `assertWebPerfFields` as it is, including `bytes > 0`, and keep the expected `route` values `/` and `/tickets/{id}`. Run it before the `recordWebPerf` change and watch it fail on `bytes = 0`. Then add `internal/web/view_sink_test.go`. It writes a malformed template (the text `{{`, an unclosed action) at `<dir>/templates/<name>` for each of `board.html`, `external.html`, `surveys.html`, `roadmap.html`, `outbox.html`, `feedback.html` and `ticket.html` in a `t.TempDir()`. It then builds `NewRenderer(true, dir)`. In dev mode, `loadTemplate` reads the on-disk file first and falls back to the embedded templates only when that file is missing. With a malformed file present, any template load returns a parse error instead of silently parsing the embedded copy. An empty directory would not prove anything, because every load would fall back to the embedded templates and succeed. The test wraps the renderer with `WithViewSink` and asserts that each of the seven `Render*` methods returns `nil` and hands the sink a value of the expected type (`BoardData`, `ExternalData`, `SurveysData`, `RoadmapData`, `OutboxData`, `FeedbackData`, `TicketPageData`). Run this test before changing `embed.go` and watch it fail on the parse error. It passes once the sink branch runs ahead of the template load. Add a case to `internal/server/ui_api_test.go` asserting that `GET /v1/ui/board`, `GET /v1/ui/tickets/{id}`, `GET /v1/ui/surveys` and `GET /v1/ui/outbox` each answer with a `Server-Timing` header that parses with `db`, `render` and `total`, and that `GET /v1/ui/sidings`, `GET /v1/ui/roadmap` and `GET /v1/ui/feedback` answer with no `Server-Timing` header, matching their HTML pages.
- **Fences:** `internal/web/embed.go`, `internal/web/view_sink_test.go`, `internal/server/ui_api.go`, `internal/server/ui_api_test.go`, `internal/server/server.go`, `internal/server/server_timing_test.go`, `internal/server/scale_test.go`, `docs/reference/scale-spot-check-harness.md`.
- **Criteria:**
  - **c1:** All seven `/v1/ui/*` views render through the sink without loading a template (the malformed-template fixture in `view_sink_test.go` passes). The four views whose page handlers set `Server-Timing` (board, ticket, surveys, outbox) carry it on `/v1/ui/*`; the other three (sidings, roadmap, feedback) carry none, as before. The HTML routes are byte-for-byte unchanged.
  - **c2:** The three server timing tests and `TestScaleSpotCheck` measure `/v1/ui/*`. On `/v1/ui/board` and `/v1/ui/tickets/{id}`, the `web.perf` record's `bytes` equals the JSON body length. The HTML routes still log their HTML buffer length. Because this part touches no `frontend/` files, lane verification (build and review) requires `just lint-ci`, `go test -race ./internal/web ./internal/server`, `just scale-check 10k`, and `go build ./cmd/flapboard`; the full `just check-ci` gate (repo-wide `go test -race ./...` and `just frontend-check`) is deferred to the writable `go-heavy` landing gate (`tools/gate/checks/go-heavy.json`) and CI (`.github/workflows/ci.yml`) ([D-FE11](vite-react-storybook-web-ui.md#4-decision-ledger)).

### Task fe-7b: Move board, ticket and sidings server tests from legacy HTML to `/v1/ui/*` JSON

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 2 of 8):** Test-only. The HTML routes still exist, so every rewritten test must pass on the current tree. No production file changes.
- **Change:** Rewrite each test below so it fetches the matching JSON view instead of the HTML page, keeping its setup and its non-page requests. The route mapping is: `/` and `/?…` → `/v1/ui/board?…`; `/tickets/{id}` → `/v1/ui/tickets/{id}`; `/sidings` and `/external` → `/v1/ui/sidings`. Decode into the `internal/web` view type (`web.BoardData`, `web.TicketPageData`, `web.ExternalData`; their JSON keys are the Go field names, for example `Tickets[].DisplayID`) or into `map[string]any`. Each body-substring check becomes either a field assertion or nothing:
  - Facts that are in the view model become field assertions. Examples: ticket IDs in `BoardData.Tickets[].DisplayID`; `Ticket.Watchers`; `DependsOnRefs` and `BlocksRefs`; `Flow.CreatedInWindow` and `Flow.ClearedInWindow`; `RecentlyCleared`; `CommentTree[]`; `Ticket.LifecycleState`, `Trust`, `Sensitivity` and `Provenance`; `SelectedPriority`, `SelectedSeverity` and `SelectedLabel`; `ExternalData.Sources` and `Tickets`; `GitHubStatus`, `MissingRepoSidings`, `ShowFileOnGitHubPanel`, `UpstreamBody`, `FallbackIssueURL` and `Ticket.ExternalRef`; the `BodyHTML`, `ToHTML`, `AuthorHTML` and `ProjectDirectoryJSON` fragments.
  - Leak checks ("body must not contain X") stay leak checks on the raw JSON body.
  - Uniform-404 checks that compared two whole HTML bodies compare the two JSON bodies and statuses instead. `/v1/ui/*` maps every 404 to the same `not_found` JSON.
  - Markup-only checks are deleted, each with a one-line comment naming the React test that owns the presentation. These are CSS classes (`comment-children`, `spark-*`, `role-*`, `active-filters-bar`, `ext-state-*`), the `id="first-run"` card, the `/ui/events?ticket=` script URL, `href="/sidings"`, headings and button copy.
  - Tests: `internal/server/server_test.go`: `TestAPIAuthScopeSSEAndWebUI` (its page portion; the `/static/style.css` fetch stays until `fe-7h`), `TestProjectsInboxAdoptAndMove`, `TestServerBranchingThreadsAndProjectMetadata`, `TestServerWatchersEndpointsAndCrossProjectSSE`, `TestWebBoardSparklinesAndRecentlyCleared`, `TestWebExternalShelfIsolation`, `TestTicketDependenciesAPIAndWebUI`, `TestTicketPageProjectMentionsAndHoverMetadata`, `TestWebBoardPrioritySeverityLabelFilters`, `TestGate1QuarantineExclusionAndWebBadges`, `TestWebBrandNewHubRootShowsFirstRunCard` (asserts the empty-hub view model: no projects and no tickets), `TestWebUIUpstreamHappyPathAndEndToEndSubmission` (its GET checks only; its POSTs are unchanged), `TestWebPolicyWiringHidesDeniedTicketsAndScope`, `TestWebSidebarCountsExcludeUnreadableProjects`. `internal/server/github_siding_test.go`: `TestGitHubPerSidingOptIn`. `internal/server/roadmap_api_test.go`: `TestCompartmentWebUIHidesDeniedProjects`. `internal/server/perf_test.go`: `TestWebScale1000Tickets` (drop its `Flapboard` title check), `BenchmarkWebBoard1000Tickets` and `BenchmarkWebTicketDetail`.
- **Tests first:** This part is the tests. Run `go test ./internal/server/ -run '<the names above>'` before and after each file. Every listed test passes on the current tree.
- **Fences:** `internal/server/server_test.go`, `internal/server/github_siding_test.go`, `internal/server/roadmap_api_test.go`, `internal/server/perf_test.go`.
- **Criteria:**
  - **c1:** No listed test requests `/`, `/?…`, `/tickets/{id}`, `/sidings` or `/external`, and each still asserts every view-model fact it asserted before.
  - **c2:** No production file changed. Lane verification runs `just lint-ci` and targeted `go test -race ./internal/server -run '<modified test regex>'`; package-wide `go test -race ./internal/server` and full `just check-ci` are verified by the `go-check` / `go-heavy` landing gates (`tools/gate/checks/go-heavy.json`) and CI (`.github/workflows/ci.yml`) ([D-FE11](vite-react-storybook-web-ui.md#4-decision-ledger)).

### Task fe-7c: Move outbox server tests from legacy HTML to `/v1/ui/outbox` JSON

- **After:** fe-7b
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 3 of 8):** Test-only, under the same rules as `fe-7b`. The route mapping is `/outbox` → `/v1/ui/outbox` (`web.OutboxData`). A ticket page fetched inside an outbox test maps to `/v1/ui/tickets/{id}`.
- **Change:** Rewrite these tests:
  - `internal/server/server_test.go`:
    - `TestServerCommentVisibilityAndOutbox`: `Items[].Comment.Body` and `ExternalKey`. Drop the banner and button checks.
    - `TestServerOutboxReadOnlyEnforcement`: `ReadOnly` is `true`, and `PRActions[].ReadOnly` is `true`.
    - `TestOutboxBridgePayloadHonorsConditionalTicketRead`: the length of `BridgeOutboxItems`.
    - `TestOutboxConditionalRoadmapsDoNotConsumeGateTicketCap`: `QuarantinedItems`.
    - `TestWebOutboxScopedReaderHidesHubPolicyProposal`: `PolicyProposals`.
  - `internal/server/consumer_outbox_test.go`: replace the `getOutboxHTML` helper with a `getOutboxView` that decodes `web.OutboxData`. Rewrite `TestConsumerOutboxIsScopedToBoundProjects` on `Items`.
  - `internal/server/outbox_gates_test.go`:
    - `TestOutboxGatesLifecycleEditableDraftsAndProposals`: draft bodies, proposal ID and title, and `EditHistory`.
    - `TestOutboxDraftProposedCloseIssueAndOverride`: `CanCloseIssue` and `Ticket.ExternalRef.State`.
    - `TestOutboxGate1ExcludesTerminalTickets`: `QuarantinedItems`.
  - `internal/server/human_auth_test.go`: `TestHumanAuthCodeExchangeRollingCookieAndCSRF` and `TestHumanGatesRejectAgentTokensAndTailscaleHeader` only check status and cookies on `GET /outbox`, so they stay on the page route until `fe-7f`.
- **Tests first:** This part is the tests. Every listed test passes on the current tree.
- **Fences:** `internal/server/server_test.go`, `internal/server/consumer_outbox_test.go`, `internal/server/outbox_gates_test.go`.
- **Criteria:**
  - **c1:** No listed test reads `/outbox` HTML, and each still asserts every view-model fact it asserted before.
  - **c2:** No production file changed. Lane verification runs `just lint-ci` and targeted `go test -race ./internal/server -run '<modified test regex>'`; package-wide `go test -race ./internal/server` and full `just check-ci` are verified by the `go-check` / `go-heavy` landing gates (`tools/gate/checks/go-heavy.json`) and CI (`.github/workflows/ci.yml`) ([D-FE11](vite-react-storybook-web-ui.md#4-decision-ledger)).

### Task fe-7d: Move surveys, roadmap, feedback and cross-page server tests from legacy HTML to `/v1/ui/*` JSON

- **After:** fe-7c
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 4 of 8):** Test-only, under the same rules as `fe-7b`, plus capturing the legacy density baseline that `fe-7g` gates against. The route mapping is: `/surveys?…` → `/v1/ui/surveys?…` (`web.SurveysData`); `/roadmap` → `/v1/ui/roadmap`; `/projects/{slug}/roadmap` → `/v1/ui/roadmap?project={slug}` (`web.RoadmapData`); `/feedback` → `/v1/ui/feedback` (`web.FeedbackData`). Board, ticket, sidings and outbox pages map as in `fe-7b` and `fe-7c`.
- **Change:** Rewrite these tests:
  - `internal/server/server_test.go`:
    - `TestWebSurveysUXAndFollowups`: `ActiveSurveys`, `TargetState`, `SurveysData.Surveys`, `SurveyFollowups` and `FromSurvey`.
    - `TestWebUISendFeedbackAndSelfFeedbackIsolation`: `TargetRepo`, `GitHubStatus`, `AllowSelfFeedback` and `FallbackIssueURL`. Its POSTs are unchanged.
    - `TestWebSurveysWontfixIsCompleted`.
    - `TestWebSurveysPausedDraftAndActiveStrip`: `ActiveSurveys`, `Sidebar.ActiveSurveyCount`, the `SurveysData` counts and `SurveyStatus`.
    - `TestWebHandlersPopulateUnifiedSidebarAndAvailability`: assert `Sidebar.*Count`, `Sidebar.*Unavailable` and each page's `*Unavailable` flags on all seven `/v1/ui/*` views. Delete its dev probe templates and its `DevWebDir` setup.
    - `TestWebPolicyLoginCookieStaysScoped`: leak and status checks on the seven `/v1/ui/*` views. The `/ui/events?ticket=` request is unchanged.
    - `TestWebRoadmapIgnoresTicketReadDenial`: `Sidebar.RoadmapCount` and `Sections[].Entries[].Title`.
    - `TestRemainingWebPagesStayWithinExplicitScope`: `SelectedSource` replaces the `name="source"` input check.
    - `TestRemainingWebPagesUseConditionalTicketRead`: request `/v1/ui/surveys?status=all`. `SurveysData.AllCount == 1` and `SurveysData.ActiveCount == 1` replace the two tab-count checks (`All` and `Active`), so both survey counts stay asserted. On `/v1/ui/outbox`, `len(OutboxData.PRActions) == 1` replaces the `PR Actions (1)` heading check. The visible and hidden title, comment and action-body checks become checks on the JSON body.
    - `TestWebFeedbackHidesUndiscoverableLocalSidingMetadata`.
    - `TestWebSurveysReadFailureIsNotRenderedAsEmpty`: asserts the `/v1/ui/surveys` status is at least 500. The SPA shell cannot report a read failure, so the page route is no longer the place to check it.
  - `internal/server/human_auth_test.go`, `TestWebUIHumanAuthStatusBadge`: `Sidebar.HumanAuthenticated` and `HumanAuthOrigin` on each view.
  - `internal/server/roadmap_api_test.go`:
    - `TestWebRoadmapRoutesIsolation`: compare JSON 404s.
    - `TestWebRoadmapMaterializedLinkAndBoardSeparation`: `RoadmapEntryView.TicketID` and `BoardData.Tickets`.
    - `TestWebRoadmapOriginatingTicketsFiltered`: `OriginatingTicketIDs`.
    - `TestCharterReadWithoutDiscovery`.
  - `internal/server/bridge_api_test.go`, `TestOutboxRendersBridgeCardsHostAdminOnly`: it still reads the `/outbox` page through the `getOutboxHTML` helper, because `fe-7c` left that helper in place for this one caller outside its fence. Switch it to `getOutboxView` and assert on `BridgeOutboxItems[].Item.ID`: the host admin sees both bridge items, and the scoped consumer sees the in-scope item but neither the out-of-scope item's ID nor its title. Keep the control checks that the page asserted through its `/ui/outbox/bridge/` forms. The template renders those forms only when `HumanAuthenticated` is true and `ReadOnly` is false, so assert that gate holds for the admin view and fails for the consumer view.
  - `internal/server/consumer_outbox_test.go`: delete the `getOutboxHTML` helper once it has no callers.
  - `internal/cli/cli_test.go`. These are the only Go tests outside `internal/server/` and `internal/web/` that GET a legacy page. The script and workflow callers outside Go are handled in `fe-7g` and `fe-7f`. Both tests start a real `server.New` behind `httptest`, with web auth off, so the `/v1/ui/*` requests need no token, just as the page requests needed none today.
    - `TestCLISurveyTargetingWakeScorecardAndWebUI`: replace `GET /tickets/TILLR-1` and its three HTML strings (`Survey Scorecard`, `Responded`, `Acked (no feedback)`) with `GET /v1/ui/tickets/TILLR-1`. Assert status `200`, then decode `web.TicketPageData`. Keep the scorecard meaning by asserting:
      - `SurveyStatus` is non-nil (this is what drives the template's Survey Scorecard section);
      - `SurveyStatus.Responded` is the set `{alpha, gamma}`, `SurveyStatus.Acked` is `[beta]`, and `SurveyStatus.Pending` is empty;
      - `SurveyProgress.RespondedCount == 2` and `SurveyProgress.AckedCount == 1`.

      These match the `flapboard show` scorecard the test already checks: `2 responded · 1 acked · 0 pending`.
    - `TestCLISurveyDraftAndPublish`: replace `GET /surveys?status=active` with `GET /v1/ui/surveys?status=active`. Assert status `200`, decode `web.SurveysData`, and assert that no `Surveys[]` entry has `Ticket.id == "TILLR-1"` while the survey is a draft. A negative check against the SPA shell or a 503 body would pass vacuously, so add a positive control. After the test's existing `survey publish` step succeeds, repeat the same request and assert that `Surveys[]` now contains `Ticket.id == "TILLR-1"`.
  - **Capture the legacy density baseline ([D-FE10](vite-react-storybook-web-ui.md#4-decision-ledger)).** This is the last part before the cutover, so the post-pass-2 template pages are still served.
    1. Build the Go binary with `go build -trimpath -o flapboard ./cmd/flapboard` (legacy template pages do not read `web/dist/`, so this works even when `frontend/node_modules` is mounted read-only).
    2. Seed a fresh store with `go run ./cmd/flapboard seed-demo --config <dir>/config.yaml --init-if-missing` and serve it on a free port.
    3. Run the unchanged `node scripts/web-ui-density-metrics.mjs --base-url http://127.0.0.1:<port> --out-json scripts/web-ui-density-baseline.json`.
    4. Commit that report. It must list seven routes, including one `/tickets/…` path, and 56 measurements.

    If no Chromium binary is available in the lane, report a `tooling` obstacle naming the missing binary.
- **Tests first:** This part is the tests. Every listed test passes on the current tree.
- **Fences:** `internal/server/server_test.go`, `internal/server/human_auth_test.go`, `internal/server/roadmap_api_test.go`, `internal/server/bridge_api_test.go`, `internal/server/consumer_outbox_test.go`, `internal/cli/cli_test.go`, `scripts/web-ui-density-baseline.json`.
- **Criteria:**
  - **c1:** Outside the status, header and cookie tests that `fe-7f` owns, no test in `internal/server/` or `internal/cli/` asserts on a legacy page body. The two CLI survey tests assert the scorecard and the draft exclusion on `/v1/ui/*` JSON, and the draft test includes its post-publish positive control.
  - **c2:** No production file changed. Lane verification runs `just lint-ci` and targeted `go test -race ./internal/server -run '<modified server test regex>'` plus `go test -race ./internal/cli -run '<modified cli test regex>'`; package-wide `-race` suites and full `just check-ci` are verified by the `go-check` / `go-heavy` landing gates (`tools/gate/checks/go-heavy.json`) and CI (`.github/workflows/ci.yml`) ([D-FE11](vite-react-storybook-web-ui.md#4-decision-ledger)).
  - **c3:** `scripts/web-ui-density-baseline.json` holds 56 legacy-page measurements across seven routes, two themes and four viewports.

### Task fe-7e: Close the React gaps that block the cutover

- **After:** fe-4, fe-5, fe-6, fe-9
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 5 of 8):** Frontend only. It runs after `fe-9` alongside `fe-7` to `fe-7d`. The shipped bundle has four gaps that would make serving it at the browser routes a regression, and that also make the density check impossible:
  1. `frontend/src/main.tsx` never imports `design-system/tokens.css`. Only `.storybook/preview.tsx` does, so the app bundle has none of the `.ds-shell`, `.ds-main` or `.dense-table` styles.
  2. `BoardPage` and `SidingsPage` render a bare `main.ds-page` with no `AppShell`. They have no sidebar, no theme toggle and no `data-theme`, so the light theme can never apply.
  3. Board and Sidings title cells are plain text, so an operator cannot open a ticket from the board.
  4. `App.tsx` has no route for the legacy `/projects/{slug}/roadmap` URL, which falls through to the "Not found" placeholder.
  5. Only Board and Sidings mark their loading state with `aria-busy="true"`. The loading branches of `RoadmapPage`, `SurveysPage`, `OutboxPage`, `FeedbackPage` and `TicketPage` render `<p role="status">Loading …</p>` with no `aria-busy`. So nothing in the DOM tells an automated reader, or assistive technology, that those five pages are still waiting for their view.
- **Change:**
  - `frontend/src/main.tsx`: `import './design-system/tokens.css'`.
  - `frontend/src/pages/BoardPage.tsx` and `frontend/src/pages/SidingsPage.tsx`: wrap the loaded, loading and error states in `<AppShell lines={NAV_LINES}>` (from `./nav`), the way `SurveysRoute` does.
  - Render the `title` column of `DISPATCH_COLUMNS`, `CLEARED_COLUMNS` and the Sidings ticket table as a React Router `<Link to={`/tickets/${r.DisplayID || r.Ticket.id}`}>`.
  - `frontend/src/App.tsx`: add `<Route path="/projects/:slug/roadmap">`. `frontend/src/pages/RoadmapPage.tsx`: have `RoadmapRoute` read the `slug` route parameter when `?project=` is absent.
  - Update the Board and Sidings stories if their decorators double-wrap the shell.
  - `frontend/src/pages/RoadmapPage.tsx`, `SurveysPage.tsx`, `OutboxPage.tsx`, `FeedbackPage.tsx` and `TicketPage.tsx`: add `aria-busy="true"` to the loading `<p role="status">`. After this, every page marks its pending state the same way, and the busy element is gone once the view has loaded or failed.
- **Tests first:**
  - Vitest, in `BoardPage.test.tsx` and `SidingsPage.test.tsx`: the page renders inside `.ds-shell[data-theme]`, and a row's title is a link to `/tickets/<DisplayID>`.
  - `App.test.tsx`: `/projects/alpha/roadmap` requests `/v1/ui/roadmap?project=alpha`.
  - `App.test.tsx`: reads the `main.tsx` source and asserts it imports `./design-system/tokens.css`.
  - Vitest, in the page tests for Roadmap, Surveys, Outbox, Feedback and Ticket: while the `/v1/ui/*` fetch is pending, the page contains an `[aria-busy="true"]` element. Once the fetch resolves, it contains none.
- **Fences:** `frontend/src/main.tsx`, `frontend/src/App.tsx`, `frontend/src/App.test.tsx`, `frontend/src/pages/BoardPage.tsx`, `frontend/src/pages/BoardPage.test.tsx`, `frontend/src/pages/BoardPage.stories.tsx`, `frontend/src/pages/SidingsPage.tsx`, `frontend/src/pages/SidingsPage.test.tsx`, `frontend/src/pages/SidingsPage.stories.tsx`, `frontend/src/pages/RoadmapPage.tsx`, `frontend/src/pages/RoadmapPage.test.tsx`, `frontend/src/pages/SurveysPage.tsx`, `frontend/src/pages/SurveysPage.test.tsx`, `frontend/src/pages/OutboxPage.tsx`, `frontend/src/pages/OutboxPage.test.tsx`, `frontend/src/pages/FeedbackPage.tsx`, `frontend/src/pages/FeedbackPage.test.tsx`, `frontend/src/pages/TicketPage.tsx`, `frontend/src/pages/TicketPage.test.tsx`.
- **Criteria:**
  - **c1:** The built bundle's CSS contains the `.dense-table` and `.ds-shell` rules. Every one of the seven pages renders inside a themed `AppShell` (or `TicketShell` for the ticket page), and board and sidings rows link to their tickets. Every page's loading state, and only that state, carries `aria-busy="true"`.
  - **c2:** In the lane (after `fe-9` moves frontend build caches to `frontend/.tmp/` and wires `storybook-build` into `check-ci`), `just frontend-check` passes (this part changes only `frontend/src/` and touches no Go files, so it runs the frontend half of `just check-ci` rather than the Go test suite), and `just storybook-build` passes when Storybook cache storage is writable. Full `just check-ci` (including repo-wide `go test -race ./...`, `just frontend-check`, and `just storybook-build`) is enforced by the writable `go-heavy` landing gate (`tools/gate/checks/go-heavy.json`) and CI (`.github/workflows/ci.yml`) ([D-FE11](vite-react-storybook-web-ui.md#4-decision-ledger)).

### Task fe-7f: Serve the embedded SPA shell at the browser routes

- **After:** fe-7d, fe-7e
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 6 of 8):** The route cutover. A first attempt showed that swapping the page handlers for one `handleSPA` in the route table compiles and vets cleanly. Its only failures were the legacy-HTML tests that `fe-7b` to `fe-7d` move first. Templates, `Renderer` HTML code and `/static/style.css` stay until `fe-7h`.
- **Change:**
  - `internal/server/server.go`:
    - Add `Options.WebDist fs.FS`. `New` stores `opts.WebDist`, or `web.Dist()` when it is nil, on the `Server`.
    - Inside the existing `!s.opts.DisableWebUI` block, register `handleSPA` with `protectedWebRoute(..., false)` for `GET /{$}`, `/tickets/{id}`, `/sidings`, `/external`, `/surveys`, `/outbox`, `/roadmap`, `/projects/{slug}/roadmap` and `/feedback`, in place of the seven page handlers. This keeps `requireWebAuth`, the loopback redirect, the sliding human-session cookie and `webSecurityHeaders` exactly as before.
    - Register `webRoute("GET /assets/{path...}", s.handleSPAAsset)`.
    - Add no catch-all `GET /` pattern, so an unknown path, and every unknown `/v1/*` path, keeps answering the 404 it answers today.
    - Leave the `POST /ui/*` routes, `/ui/events`, `/auth/human`, `/login`, `/logout`, `/favicon.svg` and `/v1/ui/*` unchanged.
  - `internal/server/web_spa.go`:
    - `handleSPA` reads `index.html` from the stored `fs.FS` and serves it with `Content-Type: text/html; charset=utf-8` and `Cache-Control: no-cache`. The body is identical for every path and ticket ID, so the shell never reveals whether a ticket exists. The React page learns that from `/v1/ui/tickets/{id}`.
    - When `index.html` is missing (`errors.Is(err, fs.ErrNotExist)`), it answers `503` with `Cache-Control: no-store` and a short HTML notice naming `just web-sync` and `just build`. Any other read error is `500`.
    - `handleSPAAsset` serves `assets/<path>` from the same `fs.FS` with `Cache-Control: public, max-age=31536000, immutable`. It answers `404` for a missing file or a directory path, so it never lists a directory.
  - Tests that still read page routes for status, headers or cookies, all in `internal/server/`:
    - `newTestServer` and `newTestServerWithWebAuth` pass `WebDist: spaFixture`, a `fstest.MapFS` holding a small `index.html` with `<div id="root"></div>` and a `<script type="module" src="/assets/app.js">`, plus `assets/app.js`. Any other test that constructs `New` and expects a page `200` passes the fixture too.
    - `TestWebUISecurityHeaders`: `<svg` and `<script>` body checks become `id="root"`.
    - `TestWebUISecurityHeaders_OptInExternalImages`, `TestWebAuthDefaultOffBackwardsCompatible`, `TestWebAuthRedirect401BearerAndCookieLogin`, `TestWebAuthTrustedTailscaleHeader` and `TestHostAllowlistHTTP` are kept, fixing only what the fixture changes.
    - `human_auth_test.go`: `TestHumanAuthCodeExchangeRollingCookieAndCSRF`, `TestHumanGatesRejectAgentTokensAndTailscaleHeader` and `TestCanonicalLocalhostOptionGatesRedirect`.
    - `ui_api_test.go`: `TestUIAPIWebAuthOffCredentialFreeParity` and `TestUIAPIWebAuthOnParity`. Auth refusals must still match between page and API. An authorized page request now always gets the `200` shell, so compare refusal outcomes only.
  - `.github/workflows/hero-screenshots.yml`. After the cutover, the "Build flapboard and seed fictional demo hub" step would build with a bare `go build` and no bundle, so `/` would answer `503` and the hero shots would show the notice. Its "Capture dark and light hero screenshots" step would also set `data-theme` and `data-theme-pref` on `<html>`, which the SPA ignores, because `AppShell` keeps the theme in its own state, scopes `data-theme` to `.ds-shell`, and reads `localStorage['flapboard-theme']` only on mount. This part changes the workflow as follows (designer decision `D-FE9`; the owner may overturn it):
    - **Bundle.** Before the build step, add the same setup `ci.yml` uses: `actions/setup-node@v4` with `node-version: 24` and `cache: npm`, then `extractions/setup-just@v2`, then a step running `npm ci`. In the build step, run `just web-sync` before `go build`, then fail the job with `::error::` when `web/dist/index.html` is missing, the way `release-request.yml` does. `just web-sync` skips with a warning when `npm` is absent, so this check is what keeps a bundle-less build from being screenshotted silently. The `go build`, `init`, `serve` and `scripts/seed-demo.sh` lines stay as they are.
    - **Theme.** Replace each `--javascript` value with a script that returns a Promise. Every `shot-scraper` run starts a fresh browser with empty `localStorage`, so `AppShell` opens in `dark`. The script:
      1. polls every 100 ms, for up to 10 s, until `.ds-shell[data-theme]` exists and no `[aria-busy="true"]` remains;
      2. if `.ds-shell`'s `data-theme` differs from the wanted theme, clicks the shell's own toggle, `.ds-topbar button[aria-pressed]`;
      3. waits two animation frames;
      4. resolves only when `.ds-shell`'s `data-theme` equals the wanted theme.

      If any of that fails or times out, the Promise rejects, so `shot-scraper` exits non-zero and the job fails rather than committing a wrong-theme or loading-state image. Drop the `#theme-label` lines, since that element was in the templates only. Keep `--width 1440 --height 900` and the output paths.
    - **Triggers.** Add `frontend/**` and `web/**` to the `push.paths` list, so a change to the React pages refreshes the hero images the way template changes did. Keep the `internal/web/**` and `internal/server/**` entries.
- **Tests first:** In `internal/server/web_spa_test.go`:
  - Each of the nine page patterns returns the fixture shell with `200` and the security headers.
  - `/tickets/does-not-exist` returns the same bytes as an existing ticket.
  - `GET /assets/app.js` returns `200` with the immutable cache header. `GET /assets/missing.js` and `GET /assets/` return `404`.
  - `WebDist: fstest.MapFS{}` makes every page route return `503`, with a body naming `just web-sync`.
  - `GET /v1/does-not-exist` returns the same status and body as on the base commit, never the shell.
  - With web auth on, an anonymous page request is still refused, the same way it was before.
  - `DisableWebUI: true` registers none of the routes.
- **Workflow check:** GitHub Actions cannot run in the lane, so verify the workflow change by hand:
  1. Parse `hero-screenshots.yml` as YAML, and run `actionlint` on it if that binary is installed.
  2. When `shot-scraper` is available, run the build step's commands and both capture commands locally against a seeded hub on port 8319, and confirm that the dark image and the light image differ.
  3. If `shot-scraper` is not available, say so in the commit body, and name a `workflow_dispatch` run of "Hero Screenshots" after landing as the check a human must make.
- **Fences:** `internal/server/server.go`, `internal/server/web_spa.go`, `internal/server/web_spa_test.go`, `internal/server/server_test.go`, `internal/server/human_auth_test.go`, `internal/server/ui_api_test.go`, `.github/workflows/hero-screenshots.yml`.
- **Criteria:**
  - **c1:** All nine browser page patterns serve the embedded SPA shell behind unchanged auth and security headers, `/assets/*` serves the bundle, and a missing bundle answers `503` naming `just web-sync`.
  - **c2:** Lane verification runs `just lint-ci`, targeted `go test -race ./internal/server -run '<modified SPA/auth/UI test regex>'`, and `go build ./cmd/flapboard` without `web/dist/index.html` present (and repeats the targeted `-run` test and `go build ./cmd/flapboard` after `just web-sync` when the lane has writable frontend build storage or after `fe-9` lands). Package-wide `go test -race ./internal/server` and full `just check-ci` without `web/dist/index.html` are verified by the `go-check` / `go-heavy` landing gates (`tools/gate/checks/go-heavy.json`), and with `web/dist/index.html` present after `just build` (which runs `just web-sync`) by CI (`.github/workflows/ci.yml`) ([D-FE11](vite-react-storybook-web-ui.md#4-decision-ledger)).
  - **c3:** `hero-screenshots.yml` builds the bundle before `go build`, fails without `web/dist/index.html`, and sets each hero theme through the SPA's own toggle after the board view has loaded. It fails the job instead of capturing a 503 notice, a loading shell or the wrong theme.

### Task fe-7g: Retarget the density script to the SPA and verify 56/56 with 0px overflow against the legacy baseline

- **After:** fe-7f, fe-9
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 7 of 8):** This part runs before the templates are deleted. Design [§3 item 5](vite-react-storybook-web-ui.md#3-what-done-looks-like) retires them only once the parity and density checks are green, and `fe-7h` waits on this part. `scripts/web-ui-density-metrics.mjs` was written for the template pages and can't measure the SPA:
  - It finds the ticket route by scraping `href="/tickets/…"` from the raw HTML of `/`. The SPA shell has none, so the script silently drops the ticket route and measures 48 combinations, not 56.
  - It sets the theme on `<html>` under `flapboard.theme`, but the SPA reads `flapboard-theme` and scopes `data-theme` to its shell.
  - Its row, title, sidebar and main selectors name template classes.
  - It always exits 0, and `--baseline` only prints deltas.

  **First attempt (2026-12-19).** A build attempt rewrote the script to the earlier version of this block. Its `node --test` tests passed and `just build` passed, but the live run against the seeded hub passed 12 of 56 checks. The designer amended this block on the run's report and a reading of the tree. Three of the failure classes trace to gaps in the block rather than in the SPA:
  1. **Navigate-then-reload race.** The block had the script navigate, write `localStorage`, reset its tracker and then reload. Requests and load events from the first document can reach the tracker after the reset, so they are charged to the reloaded page. The run showed board and outbox timing out on a `/v1/ui/` request that never finished, and the ticket page reporting a 404 on `/v1/ui/tickets/ACME-1-webhook-delivery-retries-drop` while `curl` got 200 for the same path. That evidence fits the race but doesn't prove it. The change below removes the reload and scopes readiness to one document. It also records what is needed to isolate a failure if one remains.
  2. **Zero-row baseline entries.** In `scripts/web-ui-density-baseline.json`, 24 of the 56 entries have `total_primary_rows: 0` and `median_row_height_px: 0`. These are the ticket, surveys and roadmap pages at every viewport and theme, where the template probe's row selectors matched nothing. Read literally, "`median_row_height_px` at most the baseline" demands 0 px on those pages, so any SPA page that renders a row fails. The reverse also holds: a page that renders no rows has a median of 0 and passes every "at most" check.
  3. **No diagnostics.** The run reported counts but not causes. It also measured pages that never became ready, so their row counts describe the loading state. A headless DOM dump of `/` had no `.dense-table`, although `BoardPage` renders one through `DenseTable` once its view loads.

  One class is a real SPA regression. `.ds-shell` in `frontend/src/design-system/tokens.css` has a fixed `200px` sidebar column at every width. The template layout collapses instead: in `internal/web/static/style.css`, `@media (max-width: 860px)` gives `.app-shell` one column and puts `.sidebar` above the main canvas with its sections wrapped into rows. At 390×844 the SPA's main column is therefore about 190 px wide. That is the likely source of the measured 13.8% main gutter (baseline 6.2%), and it may cause some of the narrow-viewport overflow. The other layout misses need re-measuring once the probe waits on the right document: board 762 px and surveys 82 px overflow at 390×844, zero rows on board and sidings, and 5 rows on feedback against a baseline of 6.
- **Change** (`scripts/web-ui-density-metrics.mjs`):
  - **Route discovery:**
    - When `--baseline` is given, take the ticket path from the baseline report's `routes` entry that starts with `/tickets/`, so both runs measure the same ticket.
    - Otherwise, `GET <base>/v1/ui/board` with the same auth headers and take the first `Tickets[].DisplayID`.
    - With no ticket either way, exit 1 naming the fix: seed the store with `flapboard seed-demo`. Never drop a route silently.
  - **Theme:** for each route and theme:
    - Set the theme before the page's scripts run, with no reload (designer decision; the owner may overturn it). When the theme loop starts a theme, call `Page.addScriptToEvaluateOnNewDocument` with a script that sets `localStorage['flapboard-theme']` to that theme. Remove the previous theme's script with `Page.removeScriptToEvaluateOnNewDocument` and the identifier the add call returned. `AppShell` reads the key on mount, so each combination needs exactly one `Page.navigate`. Do not navigate, write the key and reload.
    - Wait for the page's view to load, with a 10 s limit. A DOM check alone can pass on a loading shell, so readiness has two halves (designer decision; the owner may overturn it):
      1. **Network.** Add a persistent `on(method, fn)` listener to `CDPClient`; it has only the one-shot `waitForEvent` today. Call `Network.enable` for every run, not only when `--token` is set. Take the `loaderId` from the result of that combination's `Page.navigate`. Track only the `GET` requests whose `Network.requestWillBeSent` carries that `loaderId` and whose URL path starts with `/v1/ui/`. Ignore events for every other request, so nothing from an earlier document is counted. Use `Network.responseReceived` for each tracked request's status, and `Network.loadingFinished` / `Network.loadingFailed` for its end. A `loadingFailed` with `canceled: true` ends the request without failing it, because the page aborted a superseded fetch. The network half is ready when at least one tracked request has finished with 200 and none is still pending. A tracked response other than 200, or a failed load that wasn't canceled, fails the check and names the URL and status.
      2. **DOM.** No `[aria-busy="true"]` element remains, which `fe-7e` makes true of every page's loading state, and a `[data-theme]` element exists. Evaluate this only once the network half has seen a tracked request, so it reads the new document.

      When both halves hold, wait two animation frames for React to commit, then probe.
    - The probe reads the theme from the first `[data-theme]` element. If it doesn't match the requested theme, the wait times out, or a `/v1/ui/` request fails, that check fails.
  - **Selectors:**
    - rows: `.dense-table tbody tr`, with `.comment-thread .comment` as the ticket-page fallback;
    - title cells: the `td` whose index matches the `col[data-col="title"]` column, or `td.title-cell`;
    - title text: `td a, td`;
    - main: `main.ds-main, main.ds-page, main`;
    - sidebar: `nav.ds-sidebar`, with lines `nav.ds-sidebar a`;
    - metric cells: `td, dd, .ds-num`.
    - Overflow stays `documentElement.scrollWidth - clientWidth`.
  - **Diagnostics:** each failure must say why it failed, so that a remaining failure can be fixed or handed on without another blind run.
    - **Ticket pre-flight.** Before launching Chromium, `GET <base>/v1/ui/tickets/<id>` for the chosen ticket path, with the same auth headers. If it isn't 200, exit 1 naming the path and status.
    - **Failing response.** For a tracked response other than 200, record its URL and status, the request headers it was sent with (with the values of `Authorization` and `Cookie` replaced by `<redacted>`), and the first 300 characters of its body from `Network.getResponseBody`.
    - **Timeout.** List each pending tracked URL with the milliseconds since its `requestWillBeSent`. Then fetch the same URL directly from Node with the same headers, and record that fetch's status, elapsed milliseconds and `Server-Timing` header.
    - **Overflow.** When `overflow_px > 0`, record `overflow_culprit`: the tag, `id` and class list of the element whose right edge reaches furthest past `clientWidth`. Skip elements that have an ancestor whose computed `overflow-x` is `auto`, `scroll`, `hidden` or `clip`.
    - **Missing rows.** When a ready page has no primary rows but its baseline entry has some, record the first 200 characters of the main element's text.
  - **Meets-or-beats gate ([D-FE10](vite-react-storybook-web-ui.md#4-decision-ledger)):** add `--fail-on-regression`, which requires `--baseline`. For every route×viewport×theme key in the baseline:
    - `visible_rows_above_fold` must be at least the baseline value;
    - `median_row_height_px` must be at most the baseline value;
    - `main_gutter_pct` must be at most the baseline value.

    A metric that is `null` in the baseline is skipped. A metric that is `null` in the new run where the baseline has a number fails, as does a baseline key with no new row.

    Rows are gated only where the template probe found rows (designer decision; the owner may overturn it):
    - When the baseline entry has `total_primary_rows: 0`, skip `visible_rows_above_fold` and `median_row_height_px` for that key and gate `main_gutter_pct` only. This covers the 24 ticket, surveys and roadmap entries.
    - When the baseline entry has `total_primary_rows > 0` and the new run finds no primary rows, the check fails with "no primary rows". An empty page's 0 px median must not pass the row-height check.

    The new run records `total_primary_rows` under the same name as the baseline.
  - **Narrow-viewport shell** (`frontend/src/design-system/tokens.css`). Add an `@media (max-width: 860px)` rule that mirrors the template layout:
    - `.ds-shell` gets `grid-template-columns: minmax(0, 1fr)`. `AppShell` already renders the topbar, then `nav.ds-sidebar`, then `main.ds-main`, so the sidebar stacks above the main canvas.
    - `.ds-sidebar` swaps its right border for a bottom border.
    - `.ds-sidebar ul` becomes `display: flex; flex-wrap: wrap; gap: var(--s-1) var(--s-3)`, so the nav takes a few short lines instead of one line per link and doesn't push rows below the fold.

    `.ds-main` keeps its `var(--s-3)` (12 px) padding, which already matches the template's `.main-canvas` at 640 px and below. Check `TicketShell.css`'s own `@media (max-width: 720px)` rule against the ticket page's narrow-viewport results, and change it only if those results regress.
  - **Exit status:** print `N/M checks passed`, listing each failing combination with its reason. Exit 1 when the number of results isn't routes × viewports × themes, or any check overflows, fails its theme or wait, or (with `--fail-on-regression`) regresses against the baseline.
- **Tests first:** Make the script's pure parts importable: argument parsing, route-list building, the baseline comparison and the pass/fail summary. Do this behind `if (import.meta.url === pathToFileURL(process.argv[1]).href) main()`. Add `scripts/web-ui-density-metrics.test.mjs`, run with `node --test`, covering:
  - discovery returns seven routes from a board JSON with a ticket, and refuses a board without one;
  - with a baseline report, discovery uses the baseline's ticket path;
  - the summary fails on a short result count, any `overflow_px > 0`, or a theme mismatch;
  - the readiness tracker (a pure function over a list of recorded network events and a `loaderId`) is not ready with no `/v1/ui/` request or with one still pending. It is ready once all have finished and at least one finished with 200. It reports a failure for a non-200 or a failed load. It ignores requests that carry another `loaderId`, including one left pending, and treats a `canceled: true` failure as finished rather than failed;
  - the comparison fails on each of the three regressions and on a missing key, and passes on equal values;
  - for a baseline entry with `total_primary_rows: 0`, the comparison passes a new row with a non-zero `median_row_height_px` and still fails a worse `main_gutter_pct`. For a baseline entry with rows, it fails a new row with `total_primary_rows: 0`.
- **Verification:**
  1. Run `just build`.
  2. Seed a fresh store with `go run ./cmd/flapboard seed-demo --config <dir>/config.yaml --init-if-missing` and serve it on a free port.
  3. Run `node scripts/web-ui-density-metrics.mjs --base-url http://127.0.0.1:<port> --baseline scripts/web-ui-density-baseline.json --fail-on-regression --out-json "$YOLO_DURABLE_DIR/density-fe-7g.json"`.
  4. Quote its `56/56 checks passed` line in the commit body.

  If no Chromium binary is available in the lane, report a `tooling` obstacle naming the missing binary rather than weakening the check. If a page regresses against the baseline, fix the React page or design-system CSS that causes it inside this part's fences. Use its `overflow_culprit` or missing-rows text to find the cause. Never edit the baseline file.

  If a failure remains whose cause is outside these fences, stop and report `OBSTACLE: definition` quoting the recorded diagnostics. Examples are a ticket pre-flight that isn't 200, or a direct fetch that also takes longer than 10 s, which puts the delay in `internal/server/`. Report the diagnostics rather than a bare failure count.
- **Fences:** `scripts/web-ui-density-metrics.mjs`, `scripts/web-ui-density-metrics.test.mjs`, `frontend/src/design-system/`, `frontend/src/pages/`, `frontend/src/components/`.
- **Criteria:**
  - **c1:** The script discovers all seven routes and applies each theme through the SPA's own `flapboard-theme` key before the page's scripts run, with no reload. It measures a page only after every `/v1/ui/` request from that navigation's document has finished, at least one with 200, and no `[aria-busy="true"]` remains. It exits non-zero on any shortfall, overflow, theme mismatch, or (with `--fail-on-regression`) baseline regression under the zero-row rule above. Every failure carries the diagnostics listed above. Its `node --test` tests pass.
  - **c2:** Against a hub serving the embedded bundle over the seeded demo store, the script reports `56/56` route×viewport×theme checks passed. The checks show `0px` overflow, and every combination meets or beats `scripts/web-ui-density-baseline.json` on the gated metrics, with rows gated only where the baseline found rows. At 390×844 the SPA shell is one column with the sidebar above the main canvas. In the lane (after `fe-9` moves frontend build caches to `frontend/.tmp/` and wires `storybook-build` into `check-ci`), `just frontend-check`, `just web-sync`, and `node --test scripts/web-ui-density-metrics.test.mjs` pass, and `just storybook-build` passes when Storybook cache storage is writable. Full `just check-ci` (including repo-wide `go test -race ./...`, `just frontend-check`, and `just storybook-build`) is enforced by the writable `go-heavy` landing gate (`tools/gate/checks/go-heavy.json`) and CI (`.github/workflows/ci.yml`) ([D-FE11](vite-react-storybook-web-ui.md#4-decision-ledger)).

### Task fe-7h: Retire the Go templates, their CSS, and their Go code and tests

- **After:** fe-7g
- **Seat:** build
- **Waits on questions:** none
- **Scope (Part 8 of 8):** Deletion, plus the one anti-rot test that globbed the templates and the `AGENTS.md` description. It runs only after `fe-7f` (parity at every browser route) and `fe-7g` (density 56/56 against the legacy baseline) are green, as design [§3 item 5](vite-react-storybook-web-ui.md#3-what-done-looks-like) requires.
- **Change:**
  - Delete `internal/web/templates/*.html` (seven files) and `internal/web/static/style.css`. Keep `internal/web/static/favicon.svg`.
  - `internal/web/embed.go`:
    - Narrow `//go:embed` to `static/favicon.svg`.
    - Delete these template-only pieces:
      - the `Renderer.funcs` field (declared as a `template.FuncMap`);
      - its `template.FuncMap{...}` initializer in `NewRenderer`;
      - the `Renderer.cache` field and the `templateCache` type;
      - `loadTemplate`;
      - the template preloading in `NewRenderer`;
      - `ReadCSS`.
    - Each `Render*` method keeps its view-model preparation and sink call. When `r.sink == nil`, it returns the exported `ErrHTMLRenderingRetired` instead of executing a template. After the cutover, only `/v1/ui/*` calls these methods, and it always sets a sink.
    - Delete `FormatCountOrAbsence`, `FormatOptionalCount`, `FormatOptionalText` and `BoardData.HasActiveFilter`, which only templates used. Then delete every unexported helper that `staticcheck` (`U1000`) reports unused.
  - `internal/server/server.go`:
    - Delete `handleWebCSS` and the `GET /static/style.css` route. Only the deleted templates linked it, and no CLI or skewed client fetches it.
    - Delete `startDevWatcher` and `devAssetKind`, and stop starting the watcher in `New`. Vite HMR now does frontend live reload.
    - Keep `--dev`, `--dev-web-dir` (which still locates `static/favicon.svg` for `ReadFavicon`) and `/ui/events`.
  - `internal/cli/cli.go`: change only the `--dev-web-dir` help text, so the flag stays accepted.
  - Delete the `internal/web` tests that render HTML or read `style.css`:
    - `board_perf_test.go`, `bridge_outbox_test.go`, `github_badges_test.go`, `happy_path_empty_states_test.go`, `sse_test.go` and `ticket_inspector_test.go`;
    - in `embed_test.go`, every test except two:
      - Keep `TestRenderMarkdown_ExternalImages` whole.
      - Keep `TestSidebarActiveVsAllLinesPartition`, but trim it. Keep its `PartitionSidebarProjects` assertions (flat at 10 or fewer lines; 8 top and 4 other at 12; the selected quiet line promoted first; ranking by open incoming plus outgoing) and its `BuildSidebar` assertion (`TopProjects`, `OtherProjects` and the promoted first slug). Delete its two `RenderBoard`/`renderToString` blocks (the partitioned and unpartitioned sidebar markup checks) and its loop over `embeddedFS.ReadFile("templates/…")`.
      - The trimmed test must not call `renderToString`. That helper is defined in `happy_path_empty_states_test.go`, which this part deletes. Delete the `css*` helpers in `embed_test.go` (`cssBlockBody`, `cssMediaBody`, `cssStripComments`, `lastBoundary`, `cssBraceBody`, `cssDeclaredTokens`) along with their only callers, so `staticcheck` reports no unused test helper, and drop any import left unused;
    - in `pr_actions_test.go`, every test except `TestNewPRActionCardTerminalActionsNeverStale`.

    Keep `links_test.go` and `view_sink_test.go`.
  - `internal/server/server_test.go`:
    - Delete `TestWebEvents_DevModeLiveReload`.
    - Delete the style.css half of `TestWebCSSETagAndCacheControl`, keeping the favicon half.
    - Drop the `/static/style.css` fetches in `TestAPIAuthScopeSSEAndWebUI`, `TestWebUISecurityHeaders` and `TestWebAuthRedirect401BearerAndCookieLogin`.
  - `internal/cli/hints_test.go`: rename `TestHintsFromWebTemplatesResolveAgainstLiveCLI` to `TestHintsFromWebUIResolveAgainstLiveCLI`.
    - It walks `../../frontend/src` for `*.tsx` files, skipping `*.test.tsx` and `*.stories.tsx`.
    - It does not pass raw TSX to `extractFlapboardHints`. That extractor was written for HTML template source: it does not stop at a single quote, and it reads the `"` before ` />` as an opening quote. Raw `export const AUTH_COMMAND = 'flapboard auth browser'` in `frontend/src/pages/OutboxPage.tsx` would yield the tokens `auth` and `browser'`, and `verifyHints` would reject `browser'` as an unknown `auth` action. Raw `<CmdCopy command="flapboard serve" />` in `frontend/src/components/CommentThread.tsx` would yield the single token `serve /`.
    - Instead, a new test helper in `hints_test.go`, `tsxHintSources(src string) []string`, returns the text inside each JS string literal or JSX text run that contains `flapboard `. It collects these four shapes: single-quoted literals `'…'` on one line, double-quoted literals `"…"` on one line, template literals `` `…` `` (which may span lines), and JSX text between `>` and `<` on one line with no `{` or `}`. In each returned string, every `${…}` interpolation becomes the placeholder `x`, just as `templateActionRe` turns `{{…}}` into `x`. The delimiters are not part of the returned text, so no quote or backtick reaches the extractor. This helper is a designer decision; the owner may overturn it. `extractFlapboardHints` and `verifyHints` stay unchanged, so the CLI-error and doctor hint tests are untouched.
    - For each file, the test joins that file's `tsxHintSources` with newlines, runs `extractFlapboardHints` on the result, and calls `verifyHints` when any hint comes back.
    - It fails when no file yields a hint, so the anti-rot coverage of the copyable CLI commands carries over to the React pages.
  - `internal/cli/hints_test.go`, new `TestTSXHintSourcesStripDelimiters`: feeds `tsxHintSources` then `extractFlapboardHints` the five shapes the React sources use today, and asserts the exact tokens for each:
    - `'flapboard auth browser'` gives `[auth browser]`;
    - `<CmdCopy command="flapboard serve" />` gives `[serve]`;
    - `` `flapboard github enable --siding ${project}` `` gives `[github enable --siding x]`;
    - `<code>flapboard serve</code>` gives `[serve]`;
    - `` `flapboard file --siding ${slug} --kind idea --title "<what you need>"` `` gives `[file --siding x --kind idea --title]`.
  - `docs/reference/happy-path-onboarding-and-goldfish/anti-rot-verification.md`: replace the Web UI template source, the `TestHintsFromWebTemplatesResolveAgainstLiveCLI` entry point and the "Not a rendered-template scanner" note with the React source scan, `tsxHintSources` and the two renamed or new tests.
  - `AGENTS.md`: replace the `internal/web/` `html/template` description and the `--dev` template live-reload note (lines 19, 30 and 38 today). The new text covers:
    - the Vite + React SPA in `frontend/`;
    - the embed in `web/`;
    - the view models served from `internal/web` via `/v1/ui/*`;
    - `just dev` as `overmind` running `air` and Vite HMR.
- **Tests first:**
  1. Write `TestTSXHintSourcesStripDelimiters` first. As a check that it is a real guard, confirm the single-quote case fails when the raw line goes straight to `extractFlapboardHints` (`browser'`). Then add `tsxHintSources`, rename and retarget the hints test, and watch both pass against the React sources while the templates still exist.
  2. Then delete.

  `view_sink_test.go` (from `fe-7`) must still pass. Its malformed-template fixture may be dropped once `loadTemplate` is gone. `Render*` without a sink must return `ErrHTMLRenderingRetired`.
- **Fences:** `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/pr_actions_test.go`, `internal/web/view_sink_test.go`, `internal/web/board_perf_test.go`, `internal/web/bridge_outbox_test.go`, `internal/web/github_badges_test.go`, `internal/web/happy_path_empty_states_test.go`, `internal/web/sse_test.go`, `internal/web/ticket_inspector_test.go`, `internal/web/static/style.css`, `internal/web/templates/board.html`, `internal/web/templates/external.html`, `internal/web/templates/feedback.html`, `internal/web/templates/outbox.html`, `internal/web/templates/roadmap.html`, `internal/web/templates/surveys.html`, `internal/web/templates/ticket.html`, `internal/server/server.go`, `internal/server/server_test.go`, `internal/cli/cli.go`, `internal/cli/hints_test.go`, `docs/reference/happy-path-onboarding-and-goldfish/anti-rot-verification.md`, `AGENTS.md`.
- **Criteria:**
  - **c1:** `internal/web/templates/` and `internal/web/static/style.css` are gone, nothing in the Go tree imports `html/template` for page rendering, and `/v1/ui/*` still serves all seven views.
  - **c2:** Lane verification runs `just lint-ci`, `go test -race ./internal/web ./internal/server ./internal/cli` (including the retargeted hints test and `TestTSXHintSourcesStripDelimiters`), and `go build ./cmd/flapboard`; full `just check-ci` is verified by the writable `go-heavy` landing gate (`tools/gate/checks/go-heavy.json`) and CI (`.github/workflows/ci.yml`) ([D-FE11](vite-react-storybook-web-ui.md#4-decision-ledger)). `AGENTS.md` and `anti-rot-verification.md` describe the SPA frontend and its hint scan.

### Task fe-8: Release tags carry the bundle through a CI-minted tag-only commit

- **After:** fe-1
- **Seat:** tricky
- **Waits on questions:** none
- **Change:** Implement design [§2.5](vite-react-storybook-web-ui.md#25-release-tags-carry-the-bundle) and [D-FE5](vite-react-storybook-web-ui.md#4-decision-ledger). In `release-request.yml`, the read-only `prepare-target` job sets up Node, runs `npm ci` and `just web-sync` at the frozen SHA `S`, refuses when `web/dist/index.html` is absent, and uploads `web/dist/` as an artifact. `tag-and-release` downloads it and builds a scratch index from `S`'s tree (`GIT_INDEX_FILE` set to a temp path, `git read-tree S`, then `git add -f web/dist`). It creates `T` with `git commit-tree "$(git write-tree)" -p S`, creates the annotated `vX.Y.Z` tag at `T`, and pushes only the tag. Add `scripts/release-tag-matches.sh <tag-or-ref> <sha>`, which implements the shape predicate: exactly one parent, equal to `S`, with a non-empty diff confined to `web/dist/`, or `T == S` for resuming a pre-change tag. Replace the exact-SHA tag checks in `release-request.yml` (tag-state and resume), `release.yml`, and `publish.yml` with that script. In `Justfile`'s `release` recipe, keep the no-argument interface and `sha` input semantics unchanged, and update the existing-tag preflight (`Justfile:241–254`) to fetch `refs/tags/v$v` read-only with `--no-tags` into `FETCH_HEAD` and validate it via `scripts/release-tag-matches.sh FETCH_HEAD "$sha"` instead of `[ "$tagged" = "$sha" ]`, so retrying `just release` after tag creation reaches the existing tag-only resume path while non-matching tags still refuse with the existing `[Unreleased]` guidance. Update `docs/reference/release-process.md` to describe the tag-only commit and resume preflight.
- **Tests first:** Add `scripts/release-tag-matches_test.sh` (or a Go test under `tools/release-gate/` if it calls the script) that builds throwaway repos. It must pass a tag-only commit adding only `web/dist/`, and pass a pre-change tag at `S` itself. It must refuse a tag whose parent isn't `S`, a merge commit, a commit that also changes a path outside `web/dist/`, and a commit with an empty diff over `S`. Also add a regression test exercising `just release` (with a stubbed `gh` on `PATH` and a bare local `origin` remote) when `vX.Y.Z` already exists on `origin` as a `web/dist/`-only bundle tag commit `T` on `HEAD`, proving `just release` accepts the retry and dispatches `release-request.yml` with `sha=HEAD`, while refusing a tag pointing at a non-matching commit.
- **Fences:** `.github/workflows/release-request.yml`, `.github/workflows/release.yml`, `.github/workflows/publish.yml`, `scripts/release-tag-matches.sh`, `scripts/release-tag-matches_test.sh`, `docs/reference/release-process.md`, `Justfile`.
- **Criteria:**
  - **c1:** The predicate script's tests cover every pass and refuse case listed above, and they run in `just check-ci`.
  - **c2:** The release workflows build the bundle only in a `contents: read` job, push no branch ref, and accept a tag-only commit everywhere they previously required the tag to equal `S`.
  - **c3:** `just release` keeps its no-argument interface, and its regression test proves that retrying `just release` after a `web/dist/`-only bundle tag exists on `origin` passes local preflight and dispatches `release-request.yml` to the existing tag-only resume path (while refusing non-matching tags).

### Task fe-9: Relocate frontend build caches out of `node_modules/` and wire `storybook-build` into `check-ci`

- **After:** fe-2
- **Seat:** build
- **Waits on questions:** none
- **Scope:** Implement [D-FE11](vite-react-storybook-web-ui.md#4-decision-ledger) so frontend typechecking and builds succeed in lanes whose `frontend/node_modules` mount is read-only, and so governing design [§2.4](vite-react-storybook-web-ui.md#24-build-dev-test-and-release-contract)'s `just storybook-build` requirement has a required, enforced CI and landing-gate venue.
- **Change:**
  - `frontend/tsconfig.app.json`: change `"tsBuildInfoFile"` from `"./node_modules/.tmp/tsconfig.app.tsbuildinfo"` to `"./.tmp/tsconfig.app.tsbuildinfo"`.
  - `frontend/tsconfig.node.json`: change `"tsBuildInfoFile"` from `"./node_modules/.tmp/tsconfig.node.tsbuildinfo"` to `"./.tmp/tsconfig.node.tsbuildinfo"`.
  - `frontend/vite.config.ts`: add `cacheDir: '.tmp/vite'` so Vite writes its cache inside the writable worktree instead of `frontend/node_modules/.vite`.
  - `frontend/.storybook/main.ts`: in `viteFinal`, merge `cacheDir: '.tmp/storybook-vite'` alongside `build: { chunkSizeWarningLimit: 2000 }`.
  - `frontend/eslint.config.js`: add `'.tmp'` to the top-level `ignores` array (`['dist', 'storybook-static', 'node_modules', '.tmp']`) so `eslint .` never lints cached files under `frontend/.tmp/`.
  - `.gitignore`: add `frontend/.tmp/` next to `frontend/dist/` and `frontend/storybook-static/` so `git status` stays clean after frontend checks and builds.
  - `Justfile`:
    - In `storybook-build`, install workspace dependencies when `node_modules/.bin/storybook` is absent (`if [ ! -x node_modules/.bin/storybook ]; then npm ci; fi`), matching `frontend-check`'s guard.
    - Change `check-ci: lint-ci test frontend-check` to `check-ci: lint-ci test frontend-check storybook-build`. Because `tools/gate/checks/go-heavy.json` executes `["just", "check-ci"]` and `.github/workflows/ci.yml` executes `just check-ci`, this enforces `just storybook-build` in both the landing gate and CI with a single source of truth.
- **Tests first:** Before editing, confirm `frontend/tsconfig.app.json` and `frontend/tsconfig.node.json` point `tsBuildInfoFile` under `./node_modules/.tmp/` and `Justfile`'s `check-ci` omits `storybook-build`. After editing, remove any stale `frontend/.tmp/` (and `frontend/node_modules/.tmp/` when writable), run `just frontend-check`, and confirm `frontend/.tmp/tsconfig.app.tsbuildinfo` and `frontend/.tmp/tsconfig.node.tsbuildinfo` are written inside `frontend/.tmp/` while `git status --short` remains clean.
- **Fences:** `frontend/tsconfig.app.json`, `frontend/tsconfig.node.json`, `frontend/vite.config.ts`, `frontend/.storybook/main.ts`, `frontend/eslint.config.js`, `.gitignore`, `Justfile`.
- **Criteria:**
  - **c1:** `frontend/tsconfig.app.json` and `frontend/tsconfig.node.json` write `tsBuildInfoFile` under `./.tmp/`, `frontend/vite.config.ts` and `frontend/.storybook/main.ts` set `cacheDir` under `.tmp/`, `frontend/eslint.config.js` ignores `.tmp`, and `.gitignore` ignores `frontend/.tmp/`. `just frontend-check` writes no build-info files under `frontend/node_modules/` and leaves `git status --short` clean.
  - **c2:** `Justfile`'s `check-ci` runs `lint-ci`, `test`, `frontend-check`, and `storybook-build`. In the lane, `just lint-ci` and `just frontend-check` pass (and `just storybook-build` passes when Storybook cache storage is writable); full `just check-ci` (including `storybook-build`) passes in the writable `go-heavy` landing gate (`tools/gate/checks/go-heavy.json`) and CI (`.github/workflows/ci.yml`).

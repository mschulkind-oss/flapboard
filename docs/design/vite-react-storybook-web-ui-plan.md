---
title: "Implementation Plan — Vite + React + Storybook Web UI & Design System"
status: accepted
stage: DECIDED
planning-actions: none
next: Build fe-1 scaffold first, then fe-2 (Design System + Storybook), fe-3 (/v1/ui/* API), and fe-8 (release tags carry the bundle) in parallel.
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
- **Change:** Wire `internal/server/` to serve static assets and SPA `index.html` fallback from `web.Dist()` for `/`, `/tickets/*`, `/sidings`, `/external`, `/surveys`, `/outbox`, `/roadmap`, `/feedback` (returning a clear `503` notice naming `just web-sync` when `web/dist/index.html` is absent). Retire legacy `internal/web/templates/*.html` and old template-only renderer code in `internal/web/` while keeping any shared URL/link helpers needed by server tests. Update `scripts/web-ui-density-metrics.mjs` and `AGENTS.md` to reflect the Vantage-style Vite + React + Storybook frontend, and verify all 56 route×viewport×theme checks pass with `0px` overflow.
- **Tests first:** Update `internal/server/` Web UI route tests to verify SPA asset serving, fallback routing, missing-bundle `503` behavior, and `/v1/*` JSON 404 isolation; run `just check-ci`, `just storybook-build`, and `scripts/web-ui-density-metrics.mjs`.
- **Fences:** `internal/server/server.go`, `internal/server/server_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/board_perf_test.go`, `internal/web/static/style.css`, `internal/web/templates/board.html`, `internal/web/templates/external.html`, `internal/web/templates/feedback.html`, `internal/web/templates/outbox.html`, `internal/web/templates/roadmap.html`, `internal/web/templates/surveys.html`, `internal/web/templates/ticket.html`, `scripts/web-ui-density-metrics.mjs`, `AGENTS.md`.
- **Criteria:**
  - **c1:** All 7 browser routes serve the embedded Vite + React SPA cleanly, `just check-ci` and `just storybook-build` pass, and legacy Go templates are removed.
  - **c2:** `scripts/web-ui-density-metrics.mjs` reports `0px` overflow across all 56 route×viewport×theme combinations and meets or beats the dense operator layout invariants.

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

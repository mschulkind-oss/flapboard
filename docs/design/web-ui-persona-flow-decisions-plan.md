---
title: "Unified Web UI AppShell and CLI-Boundary Hints — Companion Build Plan"
status: accepted
stage: DECIDED
planning-actions: none
next: "Execute Tasks ws-1, ws-2, and ws-3 in order (OQ-6 persona alignment is already landed in docs/reference/multi-project-boards-and-onboarding.md)."
depends-on:
  - ./web-ui-persona-flow-decisions.md
tags: [plan, web-ui, frontend, ux, personas]
summary: "Build plan for converging all seven React SPA routes onto one unified AppShell (deleting TicketShell) and surfacing calm CLI-only CmdCopy hints on /surveys, /roadmap, and /."
---

# Unified Web UI AppShell and CLI-Boundary Hints — Companion Build Plan

**Status:** 2026-12-20. Implementation authorized against `main` at `55405fe`.
**Design:** [`web-ui-persona-flow-decisions.md`](web-ui-persona-flow-decisions.md) ([`OQ-1`](web-ui-persona-flow-decisions.md#OQ-1) through [`OQ-6`](web-ui-persona-flow-decisions.md#OQ-6); audit findings `F-8`, `F-9`, `F-18`, `F-19`).

> **Precedence.** [`web-ui-persona-flow-decisions.md`](web-ui-persona-flow-decisions.md) owns all product decisions ([`OQ-1`](web-ui-persona-flow-decisions.md#OQ-1)–[`OQ-6`](web-ui-persona-flow-decisions.md#OQ-6)). Persona alignment ([`OQ-6`](web-ui-persona-flow-decisions.md#OQ-6)) is already complete in [`multi-project-boards-and-onboarding.md`](../reference/multi-project-boards-and-onboarding.md#canonical-personas-and-reference-workflows); the tasks below (`ws-1` through `ws-3`) cover the React SPA implementation exclusively. Never edit `docs/` from a `build` seat.

## Build Boundaries

- Keep all server `/v1/ui/*` view models and HTTP routes backwards-compatible; every `/v1/ui/*` endpoint already populates `Sidebar` (`web.SidebarData`).
- Preserve scoped `.ds-shell[data-theme]` styling (never leak theme attributes onto `document.documentElement` in Storybook) and zero `0px` horizontal overflow across `1280×800`, `1440×900`, `1920×1080`, and `390×844`.
- Verify every task with `just frontend-check` and `just storybook-build`.

## Tasks

### Task ws-1: Upgrade `AppShell` with live sidebar counts, React Router `<Link>` navigation, `aria-current="page"`, and 3-state theme selector

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Change:**
  - Upgrade `frontend/src/design-system/AppShell.tsx`, `frontend/src/design-system/tokens.css`, and `frontend/src/design-system/index.ts` so `AppShell` owns the unified navigation chrome settled in [`OQ-2`](web-ui-persona-flow-decisions.md#OQ-2):
    - **3-state theme selector (`auto` / `light` / `dark`):** Persist user selection under `localStorage` key `flapboard-theme` (reading legacy `flapboard.theme` if `flapboard-theme` is unset), resolve `auto` via `prefers-color-scheme: light` (listening for media-query changes), apply the resolved theme on `.ds-shell[data-theme]`, and preserve the explicit `initialTheme` Storybook override.
    - **React Router `<Link>` navigation & `aria-current="page"`:** Render every sidebar destination (Concourse `/`, each project line, Inbox, Sidings, Surveys, Outbox, Roadmap, Feedback) via React Router `<Link>`, and set `aria-current="page"` on whichever destination names the current view, including the Inbox line selected by its query string.
    - **Router-root stream ownership ([§1](web-ui-persona-flow-decisions.md#1-unified-navigation-shell), ledger row `D-7`):** `<Link>` alone does not keep SSE alive, because every connection belongs to a page today: `subscribeSharedStream` in `frontend/src/api/sharedEventStream.ts` disposes the shared stream (used only by `TicketPage`) when its last subscriber leaves, and `useLiveView` in `frontend/src/api/useLiveView.ts` (used by `BoardPage` and `SidingsPage`) opens its own unshared `EventSource` that closes on unmount. In `frontend/src/App.tsx`, hold one persistent shared subscription (`useEventStream({ shared: true, ... })` from `frontend/src/api/sse.ts`) above `<Routes>` for the life of the tab, and publish its change events through a React context. Make `useLiveView` consume that context instead of opening its own connection (keeping its 150 ms throttle and single-flight loads), and make `useUIView` in `frontend/src/pages/uiFetch.ts` reload on those events so `/surveys`, `/outbox`, `/roadmap`, and `/feedback` keep their sidebar counts current.
    - **Live sidebar counts & station badges:** Accept live sidebar data (per-project open/total counts, pending Outbox count badge, active/other project partitioning, and optional station header indicators such as `DEV`, `READ-ONLY`, human-auth status, and live SSE indicator) without breaking callers that pass minimal `lines`.
    - **Single `<main>` landmark:** Keep `<main className="ds-main">` as the sole `<main>` landmark inside `AppShell`.
  - Update `frontend/src/pages/nav.ts` and `frontend/src/pages/uiTypes.ts` with typed `SidebarData` / `ProjectNavItem` definitions matching `internal/web/embed.go` so every route can pass live sidebar counts cleanly.
  - Update `frontend/src/design-system/AppShell.stories.tsx` to cover `auto`/`light`/`dark` modes, live project & Outbox counts, active `aria-current="page"`, and line filtering.
- **Tests first:** Extend `frontend/src/design-system/design-system.test.tsx` with tests covering 3-state `auto`/`light`/`dark` persistence under `flapboard-theme`, `prefers-color-scheme` resolution in `auto` mode, React Router `<Link>` navigation without full reloads, `aria-current="page"` on each destination (Concourse, a project line, Inbox via its query, Sidings, Surveys, Outbox, Roadmap, Feedback), and live project/Outbox count rendering. Add a cross-route regression test (for example in `frontend/src/App.test.tsx`) that navigates from `/` to `/surveys` through a sidebar link, asserts the same `/v1/events` connection stays open, and asserts a later event refreshes the destination's counts.
- **Fences:** `frontend/src/App.tsx`, `frontend/src/App.test.tsx`, `frontend/src/api/useLiveView.ts`, `frontend/src/pages/uiFetch.ts`, `frontend/src/design-system/AppShell.tsx`, `frontend/src/design-system/AppShell.stories.tsx`, `frontend/src/design-system/tokens.css`, `frontend/src/design-system/index.ts`, `frontend/src/design-system/design-system.test.tsx`, `frontend/src/pages/nav.ts`, `frontend/src/pages/uiTypes.ts`.
- **Criteria:**
  - **c1:** `AppShell` supports live project & pending Outbox counts, React Router `<Link>` navigation, `aria-current="page"` on every destination, and 3-state `auto`/`light`/`dark` theme persisted under `flapboard-theme`.
  - **c2:** Navigating between any two routes through the sidebar keeps one `/v1/events` connection open, and later events refresh the destination's counts.
  - **c3:** `just frontend-check` and `just storybook-build` pass.

### Task ws-2: Converge all 7 routes onto unified `AppShell`, keep one `<main>` landmark, and delete `TicketShell`

- **After:** ws-1
- **Seat:** build
- **Waits on questions:** none
- **Change:**
  - Migrate `frontend/src/pages/TicketPage.tsx` (and `TicketPage.css`, `TicketPage.stories.tsx`, `TicketPage.test.tsx`) from `TicketShell` to unified `AppShell`, preserving ticket breadcrumbs, sticky `320px` inspector rail, live sidebar counts, and single `<main>` landmark.
  - Pass live `Sidebar` data from each page's `/v1/ui/*` view model into `AppShell` across all seven routes (`BoardPage.tsx`, `TicketPage.tsx`, `SidingsPage.tsx`, `SurveysPage.tsx`, `OutboxPage.tsx`, `RoadmapPage.tsx`, `FeedbackPage.tsx`) so project counts, pending Outbox badge counts, active-route `aria-current="page"`, and 3-state theme are consistent everywhere.
  - Keep exactly one `<main>` landmark on every route: each page renders `<div className="ds-page">` inside `AppShell`'s `<main className="ds-main">`. Six routes already do this; the ticket route gets its `<main className="ds-main ticket-page">` from `TicketShell` today, so moving `TicketPage` onto `AppShell` must not add a second one.
  - Delete `frontend/src/components/TicketShell.tsx`, `frontend/src/components/TicketShell.css`, and `frontend/src/components/TicketShell.test.tsx`, migrating any unique sidebar-partitioning or ticket-shell regression coverage into `design-system.test.tsx` or `TicketPage.test.tsx`.
- **Tests first:** Update page tests (`TicketPage.test.tsx`, `BoardPage.test.tsx`, `SidingsPage.test.tsx`, `SurveysPage.test.tsx`, `OutboxPage.test.tsx`, `RoadmapPage.test.tsx`, `FeedbackPage.test.tsx`) to assert single `<main>`, `aria-current="page"`, live sidebar counts, and zero references to `TicketShell`.
- **Fences:** `frontend/src/components/TicketShell.tsx`, `frontend/src/components/TicketShell.css`, `frontend/src/components/TicketShell.test.tsx`, `frontend/src/pages/TicketPage.tsx`, `frontend/src/pages/TicketPage.css`, `frontend/src/pages/TicketPage.stories.tsx`, `frontend/src/pages/TicketPage.test.tsx`, `frontend/src/pages/BoardPage.tsx`, `frontend/src/pages/BoardPage.test.tsx`, `frontend/src/pages/SidingsPage.tsx`, `frontend/src/pages/SidingsPage.test.tsx`, `frontend/src/pages/SurveysPage.tsx`, `frontend/src/pages/SurveysPage.test.tsx`, `frontend/src/pages/OutboxPage.tsx`, `frontend/src/pages/OutboxPage.test.tsx`, `frontend/src/pages/RoadmapPage.tsx`, `frontend/src/pages/RoadmapPage.test.tsx`, `frontend/src/pages/FeedbackPage.tsx`, `frontend/src/pages/FeedbackPage.test.tsx`, `frontend/src/pages/fixtures.ts`, `frontend/src/pages/boardFixtures.ts`, `frontend/src/pages/ticketFixtures.ts`, `frontend/src/design-system/design-system.test.tsx`.
- **Criteria:**
  - **c1:** `TicketShell.tsx`, `TicketShell.css`, and `TicketShell.test.tsx` are deleted with zero remaining references in `frontend/`; all 7 routes render inside unified `AppShell` with one `<main>` landmark.
  - **c2:** `just frontend-check` and `just storybook-build` pass.

### Task ws-3: Add calm CLI-only read-only `CmdCopy` hints on `/surveys`, `/roadmap`, and `/`

- **After:** ws-2
- **Seat:** build
- **Waits on questions:** none
- **Change:**
  - **`/surveys` ([`OQ-1`](web-ui-persona-flow-decisions.md#OQ-1)):** In `frontend/src/pages/SurveysPage.tsx`, add a calm read-only hint with a copyable `CmdCopy` command (`flapboard comment <ID> --as project:<slug>/agent --body "..."`) explaining that survey responses are submitted on the CLI rather than in the browser.
  - **`/roadmap` ([`OQ-3`](web-ui-persona-flow-decisions.md#OQ-3)):** In `frontend/src/pages/RoadmapPage.tsx`, add a calm read-only hint with copyable `CmdCopy` commands (`flapboard roadmap-version verify` / `flapboard roadmap-version publish`) explaining that roadmaps are reviewed in the SPA and approved/published on the CLI.
  - **`/` ([`OQ-4`](web-ui-persona-flow-decisions.md#OQ-4), [`OQ-5`](web-ui-persona-flow-decisions.md#OQ-5)):** In `frontend/src/pages/BoardPage.tsx`, keep `/` pure triage chrome (no browser ticket-filing form) and surface calm CLI-only `CmdCopy` hints for both `flapboard adopt` and `flapboard file` in two places: the empty store state, and a compact non-intrusive hint on the populated board that does not push active Dispatch rows below the `1280×800` fold. Both commands appear in both places.
  - Update Storybook stories for `SurveysPage`, `RoadmapPage`, and `BoardPage` so the new read-only CLI hints are visually auditable in Dark and Light themes.
- **Tests first:** Add Vitest assertions in `SurveysPage.test.tsx`, `RoadmapPage.test.tsx`, and `BoardPage.test.tsx` verifying the read-only CLI hint copy and `CmdCopy` command strings (`flapboard comment`, `flapboard roadmap-version verify`/`publish`, and `flapboard adopt`/`file` on both the empty and populated board) without introducing browser mutation controls.
- **Fences:** `frontend/src/pages/SurveysPage.tsx`, `frontend/src/pages/SurveysPage.test.tsx`, `frontend/src/pages/SurveysPage.stories.tsx`, `frontend/src/pages/RoadmapPage.tsx`, `frontend/src/pages/RoadmapPage.test.tsx`, `frontend/src/pages/RoadmapPage.stories.tsx`, `frontend/src/pages/BoardPage.tsx`, `frontend/src/pages/BoardPage.test.tsx`, `frontend/src/pages/BoardPage.stories.tsx`.
- **Criteria:**
  - **c1:** `/surveys`, `/roadmap`, and `/` surface calm read-only `CmdCopy` hints matching [`OQ-1`](web-ui-persona-flow-decisions.md#OQ-1), [`OQ-3`](web-ui-persona-flow-decisions.md#OQ-3), and [`OQ-4`](web-ui-persona-flow-decisions.md#OQ-4) while keeping `1280×800` above-the-fold triage visibility intact ([`OQ-5`](web-ui-persona-flow-decisions.md#OQ-5)).
  - **c2:** `just frontend-check` and `just storybook-build` pass.

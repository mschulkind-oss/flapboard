---
title: "Dense Operator Web UI: Shipped SPA Pages and Navigation Shells"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 356de6f
covers:
  - frontend/src/App.tsx
  - frontend/src/design-system/AppShell.tsx
  - frontend/src/design-system/Band.tsx
  - frontend/src/design-system/DenseTable.tsx
  - frontend/src/design-system/SplitFlapTicker.tsx
  - frontend/src/design-system/tokens.css
  - frontend/src/components/TicketShell.tsx
  - frontend/src/components/TicketShell.css
  - frontend/src/pages/BoardPage.tsx
  - frontend/src/pages/TicketPage.tsx
  - frontend/src/pages/TicketPage.css
  - frontend/src/pages/SidingsPage.tsx
  - frontend/src/pages/SurveysPage.tsx
  - frontend/src/pages/OutboxPage.tsx
  - frontend/src/pages/RoadmapPage.tsx
  - frontend/src/pages/FeedbackPage.tsx
tags: [web-ui, react, spa, pages, shells, dense-table]
summary: "Exact shipped shell architecture, responsive breakpoints, DenseTable column schemas, deletion passes, and browser-vs-CLI boundaries across all seven React SPA pages."
---

# Dense Operator Web UI: Shipped SPA Pages and Navigation Shells

**Status:** Verified 2026-12-19 against `356de6f`.

All seven Flapboard Web UI pages are implemented as React 19 routes in `frontend/src/App.tsx` backed by `frontend/src/design-system/`. Six routes render inside `AppShell`; `/tickets/:id` currently renders inside `TicketShell` pending the shell convergence settled in [`web-ui-persona-flow-decisions.md`](../../design/web-ui-persona-flow-decisions.md).

## Navigation Shells, Theme Persistence, and Breakpoints

- **`AppShell` (`frontend/src/design-system/AppShell.tsx`):** Used by `/`, `/sidings` (`/external`), `/surveys`, `/outbox`, `/roadmap` (`/projects/:slug/roadmap`), and `/feedback`. Renders a topbar with a two-state Dark/Light toggle (`flapboard-theme` in `localStorage`, defaulting to `dark`), a filterable `200px` sidebar (`Filter lines` input), and a single `<main className="ds-main">`. Theme is scoped to `.ds-shell[data-theme]` rather than `document.documentElement`.
- **`TicketShell` (`frontend/src/components/TicketShell.tsx`):** Used by `/tickets/:id`. Provides Go-parity station chrome: breadcrumb trail, `DEV` and `READ-ONLY` pills, human-auth indicator, live SSE badge, `Station Lines` rail with per-project counts and active/other partitioning, and a three-state `AUTO` / `LIGHT` / `DARK` toggle reading `flapboard-theme` (with legacy `flapboard.theme` fallback) and following `prefers-color-scheme: light` in `auto` mode.
- **Responsive collapse:**
  - `<= 860px` (`frontend/src/design-system/tokens.css`): `AppShell` collapses to a single column with the sidebar above `.ds-main`, wrapped navigation links, and fluid `100%` tables.
  - `<= 900px` (`frontend/src/pages/TicketPage.css`): Ticket detail's `minmax(0, 1fr) 320px` two-column layout stacks into a single column with a static inspector.
  - `<= 720px` (`frontend/src/components/TicketShell.css`): `TicketShell` stacks its sidebar rail above the ticket main column.

## `DenseTable` Contract

`DenseTable` (`frontend/src/design-system/DenseTable.tsx`) requires an explicit pixel `width` on every column descriptor, emits a `<colgroup>` with matching `<col style="width: Npx">` entries, sets `table-layout: fixed` with total table width equal to the sum of column widths (`maxWidth: 100%`), and wraps the table in a horizontal-overflow-safe container. Regular cells clip with an ellipsis (`white-space: nowrap; text-overflow: ellipsis`); `wrap={true}` enables `overflow-wrap: anywhere` so long tokens never widen the page.

## Per-Page Shipped Contracts

### Concourse Board — `/` (`BoardPage.tsx`)

- **Shell & top chrome:** `AppShell`, 32-cell `SplitFlapTicker`, live SSE status indicator, and a compact filter bar (`search`, `project`, `status`, `kind`, `window`) with removable active-filter chips (`activeFilterChips`).
- **Bands:** `Flow health` (fixed-width table: `Measure`, `Value`, `Trend`), `Waiting on other lines`, `Dispatch` (`DenseTable`), and `Recently cleared` (`DenseTable`).
- **Deletion pass:** `Recently cleared` intentionally omits `Kind`, `Age / Updated`, and `Priority` so cleared rows stay compact.
- **Empty & onboarding states:** Separates a brand-new empty store (offering copyable `flapboard adopt` and `flapboard file` commands via `CmdCopy`) from filtered-empty views (offering filter clear). General ticket filing and project adoption stay CLI-only.

### Ticket Detail — `/tickets/:id` (`TicketPage.tsx`)

- **Shell & layout:** `TicketShell` with a `minmax(0, 1fr) 320px` grid; the `320px` right-hand inspector is sticky (`top: 12px`, `max-height: calc(100vh - 24px)`, internally scrollable) above `900px`.
- **Main column order:** Decluttered ticket header (ID, kind, status, title), PR metadata/action cards when present, Description (`MarkdownView`), optional upstream sync snippet with `CmdCopy`, Survey Scorecard (`RESPONDED`, `ACKED`, `PENDING`, `SKIPPED`, `PROGRESS`, rendering `no data` at `0` targets), promoted Dependencies band (`DependencyGraph`), and threaded Discussion (`CommentThread`).
- **Inspector rail:** Metadata `<dl>` (`Project`, `Kind`, `Status`, `Priority`, `Severity`, `Reporter`, `Trust`, `Provenance`, `Sensitivity`, `Created`, `Updated`, `Formerly`, `Topics`, `Labels`, `Watchers`, `External`), collapsible Relationships & Context table (`REL`, `ID`, `STATUS`, `TITLE`; omitted when empty, deduplicating `FromSurvey` from raw context keys), and quiet collapsed `File on GitHub…` composer (`UpstreamFiling.tsx`) on eligible Siding tickets.
- **Mutations:** Inline PR actions, comment outbox approvals, and Siding upstream filing respect `--read-only` and `requireHumanApproval`; upstream GitHub sync configuration remains CLI/config-only.

### Sidings — `/sidings` and `/external` (`SidingsPage.tsx`)

- **Shell & bands:** `AppShell`, summary definition list (`HonestValue` with `no data` fallback), GitHub-upstream disclosure, missing-repo warning notice with copyable onboarding command, filter bar (`search`, `source`, `status`), `Sidings` `DenseTable` (with per-siding `CmdCopy` starter commands), and `Siding tickets` `DenseTable`.
- **Empty states & boundaries:** Empty sidings state includes copyable onboarding commands; empty filtered tickets offers filter reset. Browser actions are limited to filtering and opening links; host upstream opt-in and repo setup stay on CLI copy snippets.

### Fleet Surveys — `/surveys` (`SurveysPage.tsx`)

- **Shell & chrome:** `AppShell` with `<div className="ds-page">` (single `<main>` landmark), partial-data and `--read-only` notices, and React Router `<Link>` lifecycle tabs (`Active`, `Paused`, `Completed`, `All`) with `aria-current="page"`.
- **Body:** Survey list items linking each title to `/tickets/:id`, status badge, sponsor slug, `SegmentedBar` (rendering `no targets yet` when `TotalTargets === 0`), preview targets, and a collapsed `<details>` response table (`State`, `Targets`, rendering `—` for empty buckets).
- **Boundaries:** Strictly read-only in the browser; survey responses remain CLI-only.

### Pending External Outbox — `/outbox` (`OutboxPage.tsx`)

- **Shell & bands:** `AppShell`, status header (locked/unlocked and writable/read-only badges, pending count), auth/read-only/action notices, `Session & Safety` `DenseTable`, `6-Gate Summary` `DenseTable` (`Jump` shows `—` when a gate has `0` pending), followed by per-gate approval bands (`PR Actions`, `Gate 1: Inbound Admit`, `Gate 3: Build Approval`, `Gate 5/6: Replies & Issue Close`, `Bridge Outbox`, `Policy Change Proposals`).
- **Mutations:** Human-authenticated, writable sessions submit JSON `POST /v1/ui/outbox/*` actions (including editable reply body and close-issue checkbox); locked or `--read-only` sessions disable controls and display copyable `flapboard auth browser` / host commands without mutating `config.yaml`.

### Roadmap & Docs — `/roadmap` and `/projects/:slug/roadmap` (`RoadmapPage.tsx`)

- **Shell & bands:** `AppShell`, `ProjectPicker` linking visible projects to `/projects/:slug/roadmap`, read-only and partial-data notices, and per-project sections pairing a two-column `<dl>` (`Published`, `Content hash`, `Verification` — strictly separate, never age-derived staleness), roadmap entries list, and a `Registered docs` band with selectable doc buttons and `<article aria-label="Document viewer">` displaying indexed document bodies (or an explicit missing-body notice).
- **Boundaries:** Strictly read-only in the browser; roadmap verification and publishing remain CLI-only.

### Send Feedback — `/feedback` (`FeedbackPage.tsx`)

- **Shell & bands:** `AppShell`, notices for `--read-only`, missing feedback project, disabled self-feedback, and readiness errors, `Composer` form (seeded from `title`, `body`, `kind` query parameters), `Delivery status` `DenseTable`, `External work` `DenseTable`, and a collapsed GitHub issue fallback disclosure naming `flapboard feedback --title "…"`.
- **Mutations:** Submits JSON `POST /v1/ui/feedback` only when writable, self-feedback is enabled, and the feedback project is visible; disables inputs and submit otherwise.

## Verified Implementation Asymmetries

The following live differences at `356de6f` are tracked for follow-up rather than hidden:

- **Dual navigation shells (`AppShell` vs. `TicketShell`):** Six routes use `AppShell` (two-state Dark/Light toggle, static nav links without live counts or `aria-current`) while `/tickets/:id` uses `TicketShell` (three-state `auto`/`light`/`dark` toggle, live counts, Station Lines rail). Settled convergence (delete `TicketShell`, upgrade `AppShell`) lives in [`web-ui-persona-flow-decisions.md`](../../design/web-ui-persona-flow-decisions.md).
- **Nested `<main>` element on `OutboxPage`:** `BoardPage`, `SidingsPage`, `SurveysPage`, `RoadmapPage`, and `FeedbackPage` all render `<div className="ds-page">` inside `AppShell`'s `<main>`, while `OutboxPage` still renders an inner `<main className="outbox-page">` (tracked alongside shell convergence).
- **Non-`DenseTable` lists on `/surveys`, `/outbox`, and `/roadmap`:** `/surveys` renders per-survey list items with an expandable response table, `/outbox` places `Session & Safety` and `6-Gate Summary` tables above per-gate `<ul>` items, and `/roadmap` renders entries as a `<ul>` rather than a `DenseTable`.

## Current Values

Verified at `356de6f`. This table owns SPA routes, shell/theme keys, CSS breakpoints, and shipped `DenseTable` pixel column widths for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| SPA browser routes (9 + wildcard) | `/`, `/tickets/:id`, `/sidings`, `/external`, `/surveys`, `/outbox`, `/roadmap`, `/projects/:slug/roadmap`, `/feedback`, `*` | `frontend/src/App.tsx` |
| Theme `localStorage` keys | `flapboard-theme` (`AppShell`: `dark` \| `light`; `TicketShell`: `auto` \| `light` \| `dark`, legacy read/write fallback `flapboard.theme`) | `AppShell.tsx`, `TicketShell.tsx` |
| Responsive breakpoints | `860px` (`AppShell` 1-col + fluid tables), `900px` (`TicketPage` inspector stack), `720px` (`TicketShell` rail stack) | `tokens.css`, `TicketPage.css`, `TicketShell.css` |
| Board `Flow health` widths (px) | `Measure` 200, `Value` 120, `Trend` 160 | `BoardPage.tsx` |
| Board `Dispatch` `DenseTable` widths (px) | `ID` 120, `Title` 340, `Project` 120, `Kind` 90, `Status` 120, `Age / Updated` 130, `Priority` 90 | `BoardPage.tsx` |
| Board `Recently cleared` `DenseTable` widths (px) | `ID` 120, `Title` 340, `Project` 120, `Status` 120 | `BoardPage.tsx` |
| Sidings `Sidings` `DenseTable` widths (px) | `Siding` 160, `Name` 240, `Open` 90, `Total` 90, `Repo` 220, `Starter` 260 | `SidingsPage.tsx` |
| Sidings `Siding tickets` `DenseTable` widths (px) | `ID` 120, `Title` 360, `Siding` 140, `Status` 120, `Kind` 90 | `SidingsPage.tsx` |
| Outbox `Session & Safety` `DenseTable` widths (px) | `Session & Safety` 180, `State` 140, `Detail` 560 | `OutboxPage.tsx` |
| Outbox `6-Gate Summary` `DenseTable` widths (px) | `Gate` 260, `Pending` 90, `Jump` 90 | `OutboxPage.tsx` |
| Feedback `Delivery status` & `External work` widths (px) | `Item` 200, `Status` 320; `Sources` 160, `Open` 160, `Total` 160 | `FeedbackPage.tsx` |
| Ticket sticky inspector rail | `320px` wide, `top: 12px`, `max-height: calc(100vh - 24px)` | `TicketPage.css` |

## Where the Code Lives

| Component | Files |
| :--- | :--- |
| Router and navigation data | `frontend/src/App.tsx`, `frontend/src/pages/nav.ts`, `frontend/src/pages/uiFetch.ts`, `frontend/src/pages/uiTypes.ts` |
| Design-system shells and primitives | `frontend/src/design-system/` (`AppShell.tsx`, `Band.tsx`, `DenseTable.tsx`, `Primitives.tsx`, `StateCluster.tsx`, `SplitFlapTicker.tsx`, `tokens.css`) |
| Ticket-specific shell and panels | `frontend/src/components/` (`TicketShell.tsx`, `TicketShell.css`, `CommentThread.tsx`, `DependencyGraph.tsx`, `MarkdownView.tsx`, `UpstreamFiling.tsx`) |
| Seven SPA page components | `frontend/src/pages/` (`BoardPage.tsx`, `TicketPage.tsx`, `SidingsPage.tsx`, `SurveysPage.tsx`, `OutboxPage.tsx`, `RoadmapPage.tsx`, `FeedbackPage.tsx`) |

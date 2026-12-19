---
title: "Dense Operator Web UI Architecture and Persona Contracts"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 356de6f
covers:
  - DESIGN.md
  - internal/web/embed.go
  - internal/server/ui_api.go
  - internal/server/server.go
  - internal/server/human_auth.go
  - internal/server/policy_api.go
  - internal/server/web_spa.go
  - frontend/src/App.tsx
  - frontend/src/design-system/tokens.css
  - frontend/src/design-system/AppShell.tsx
  - frontend/src/design-system/DenseTable.tsx
  - frontend/src/design-system/Primitives.tsx
  - frontend/src/components/TicketShell.tsx
  - frontend/src/pages/BoardPage.tsx
  - frontend/src/pages/TicketPage.tsx
  - frontend/src/pages/SidingsPage.tsx
  - frontend/src/pages/SurveysPage.tsx
  - frontend/src/pages/OutboxPage.tsx
  - frontend/src/pages/RoadmapPage.tsx
  - frontend/src/pages/FeedbackPage.tsx
  - scripts/web-ui-density-metrics.mjs
  - scripts/web-ui-density-baseline.json
tags: [web-ui, dense-operator, personas, design-system, verification]
summary: "Reference constellation for Flapboard's dense station-concourse Web UI: canonical four-persona cast, above-the-fold decision matrix, pure/effectful view-model honest-absence split, shipped React SPA pages, and 56-check viewport/theme density verification."
---

# Dense Operator Web UI Architecture and Persona Contracts

**Status:** Verified 2026-12-19 against `356de6f`.

Flapboard's seven Web UI pages operate as a dense station-concourse console anchored around four canonical personas, honest absence (`no data`, `—`, or a real `0`), explicit-width tables, dual themes (Softened Dark and Warm Limestone Light), and host-safe mutation boundaries. The original Go `html/template` pages and embedded stylesheet were retired (`b5846ed`) and replaced by a Vite + React 19 + TypeScript single-page application in `frontend/` backed by JSON view models served from `/v1/ui/*` and verified across 56 route × viewport × theme combinations.

## System Spine

```mermaid
flowchart LR
    store["Canonical Markdown +<br/>Ephemeral SQLite"] --> srv["internal/server<br/>(ui_api.go, server.go)"]
    srv -->|capture secondary errors| vm["internal/web/embed.go<br/>(WithViewSink + *Unavailable)"]
    vm -->|GET /v1/ui/* JSON| spa["React SPA<br/>(frontend/src/pages/*)"]
    srv -->|GET /ui/events SSE| spa
    spa -->|POST /v1/ui/* gated| gate["readOnlyMiddleware +<br/>requireHumanApproval"]
    ds["DESIGN.md +<br/>frontend/src/design-system"] --> spa
    spa -.->|56 checks: 7x4x2| probe["scripts/web-ui-density-metrics.mjs<br/>+ baseline JSON"]
```

Effectful store and SQLite reads stay inside `internal/server/`, which captures secondary aggregate errors into `*Unavailable` booleans instead of turning failures into silent zeros. `internal/web/embed.go` prepares and enriches view models and passes them to `serveUIView` via `Renderer.WithViewSink`. The React SPA renders those models through the shared primitives documented in [`DESIGN.md`](../../../DESIGN.md), while `scripts/web-ui-density-metrics.mjs` verifies rendered overflow, theme parity, and density metrics against `scripts/web-ui-density-baseline.json`.

## Shared Vocabulary

- **Operate mode:** High-density console presentation for daily operational triage, paired with localized **Read-mode islands** for Markdown prose (ticket descriptions, comments, and outbox previews) and bounded form/document panels.
- **Above the fold:** Visible inside a `1280×800` desktop viewport without scrolling, matching the primary operator acceptance gate across all seven routes.
- **Honest absence:** Distinguishing three states explicitly: an unknown or failed metric (`no data`), an inapplicable or unset cell (`—`), and a genuine measured zero (`0`). Never rendering an unavailable metric as `0`.
- **Concourse, Lines, Sidings, and Outbox:** Flapboard's station-concourse vocabulary for the multi-project board (`/`), adopted managed projects (`/?project=<slug>`), external-feedback shelves (`/sidings`, alias `/external`), and the human-gated approval queue (`/outbox`).
- **`DenseTable`:** The design-system table primitive (`frontend/src/design-system/DenseTable.tsx`) enforcing explicit pixel `<colgroup>` widths under `table-layout: fixed` with ellipsis clipping or explicit wrap mode.
- **Softened Dark and Warm Limestone Light:** Flapboard's two CSS token themes (`:root` and `[data-theme='light']` in `frontend/src/design-system/tokens.css`), whose contrast floors and palette hex values are owned by [`DESIGN.md`](../../../DESIGN.md).

## Canonical Personas and Above-the-Fold Matrix

Every Web UI layout decision serves one canonical four-persona cast. Other UX documents — including [`web-ui-persona-flow-decisions.md`](../../design/web-ui-persona-flow-decisions.md) — anchor to these definitions.

### Persona Definitions

1. **Maya — Fleet Operator (cross-workspace triage):** Runs 4–20 adopted workspaces and agent sandboxes on one hub. Opens Flapboard several times an hour to spot bottlenecks, cross-line waits, unresponded fleet surveys, and siding friction. Needs compact cross-line telemetry and active dispatch rows immediately visible without scrolling.
2. **Sam — Project Maintainer (single-line owner):** Works inside one adopted line (`/?project=<slug>`). Triages incoming bugs and features, inspects full ticket context (proposed vs. accepted priority/severity, PR CI status, dependencies, threaded discussion), tracks survey responses, and prepares upstream GitHub filing from sidings.
3. **Priya — Host Human Approver (irreversible-action gatekeeper):** Holds the host-signed `v1` browser session cookie. Enters `/outbox` or inline controls on `/tickets/:id` to approve or reject Gate 1 inbound admission, Gate 3 build approval, Gate 5/6 outbound public GitHub replies and closes, SHA-pinned PR actions, `cross_trust` bridge pushes, and policy proposals. Cannot afford ambiguity about target repository, provenance/trust, stale head SHA, or exact outbound body.
4. **Derek — Scoped Consumer / Read-Only Reader (`v2` consumer or `--read-only` viewer):** Inspects permitted roadmaps, registered docs, verification status, and ticket progress without host admin privileges. Needs honest publication and verification state with zero dead controls or cross-compartment leaks.

### Persona-to-Page Decision Matrix

| Page | Route(s) | Primary persona(s) | Secondary persona(s) | Primary above-the-fold decision (`1280×800`) |
| :--- | :--- | :--- | :--- | :--- |
| Board | `/`, `/?project=<slug>` | Maya (Fleet), Sam (Line) | Derek (Reader) | Assess flow health and cross-line waits, filter or search, and scan active dispatch rows. |
| Ticket Detail | `/tickets/:id` | Sam (Maintainer), Priya (Approver) | Maya, Derek | Read ticket identity, status/priority/trust, description start, blocking PR/Outbox gates, dependencies, and inspector metadata. |
| Sidings | `/sidings`, `/external` | Maya (Fleet), Sam (Maintainer) | Priya (Upstream) | See which external tools have open friction, check GitHub upstream/repo readiness, and scan siding rows. |
| Surveys | `/surveys` | Maya (Fleet), Sam (Maintainer) | Derek (Reader) | Compare response completion across active, paused, and completed surveys and jump to target tickets. |
| Outbox | `/outbox` | Priya (Approver) | Sam (Maintainer), Derek (`v2` viewer) | Verify session lock and read-only state, see pending counts by gate, and inspect or act on pending approvals. |
| Roadmap & Docs | `/roadmap`, `/projects/:slug/roadmap` | Derek (Reader), Maya (Fleet) | Sam (Maintainer) | Confirm publication timestamp, snapshot hash, and verification state separately, then scan roadmap entries and registered docs. |
| Feedback | `/feedback` | Priya (Approver), Sam (Maintainer) | Maya (Fleet) | Confirm target repository, siding, and host `gh` readiness alongside the feedback composer and submit control. |

## Cross-Cutting Invariants

1. **Explicit-width tabular density:** Dense views use fixed-width `DenseTable` columns with tabular numerals (`.ds-num`) and single-fact cells rather than stretched card stacks or middle-dot metric runs.
2. **Pure vs. effectful honest-absence split:** `internal/server/` captures every secondary aggregate/index read error into `*Unavailable` flags on `internal/web/` view models; the React SPA renders unknown metrics as `no data`, inapplicable fields as `—`, and genuine zeros as `0`.
3. **Deletion pass before polish:** Redundant or constant columns (such as `Kind`, `Age / Updated`, and `Priority` on Board's Recently Cleared table) and duplicate chrome are removed before adding visual ornament.
4. **Dual-theme token discipline:** Every surface, border, text, and status token resolves cleanly in Softened Dark (`:root`) and Warm Limestone Light (`[data-theme='light']`), with contrast floors enforced in [`DESIGN.md`](../../../DESIGN.md).
5. **Host-safe auth, read-only, and scoping boundaries:** `--read-only` rejects mutations with HTTP `403 read_only`; human-gated writes require an admin `v1` human session plus same-origin CSRF; `v2` named consumers and `X-Scope-Project` callers never see out-of-scope counts or cross-compartment rows; and the Web UI never mutates host `config.yaml`.
6. **Multi-viewport and dual-theme proof:** Every route is verified across `1280×800`, `1440×900`, `1920×1080`, and `390×844` in both Dark and Light themes with `0px` horizontal overflow.

## Constellation Map

Each child document owns one reader question and one disjoint `Current values` table.

| Page | Question it answers | Owns `Current values` for |
| :--- | :--- | :--- |
| [`view-models-and-honest-absence.md`](./view-models-and-honest-absence.md) | How do `/v1/ui/*` handlers, `internal/web` view models, auth/scope gates, and React primitives enforce honest absence? | `/v1/ui/*` GET/POST routes, `ErrHTMLRenderingRetired`, `*Unavailable` flag sets, `HonestValue` mapping, SPA fallback statuses |
| [`pages-and-shells.md`](./pages-and-shells.md) | What shells, columns, deletion passes, and mutation boundaries are shipped on each of the seven React SPA routes today? | SPA routes, `AppShell` vs `TicketShell` theme keys, CSS breakpoints, per-page `DenseTable` px column widths |
| [`density-and-viewport-verification.md`](./density-and-viewport-verification.md) | How do CI checks, Storybook presets, and the 56-check CDP probe verify density, overflow, and themes? | Probe route keys, viewports, themes, 56-check and regression gate rules, unit test count, CI commands |

## Briefing a Designer Without Source Code

- **Adding a metric or secondary aggregate to a Web UI page:** Read this `README.md` and [`view-models-and-honest-absence.md`](./view-models-and-honest-absence.md).
- **Changing page layout, navigation shells, columns, or browser vs. CLI write boundaries:** Read this `README.md`, [`pages-and-shells.md`](./pages-and-shells.md), and the active convergence plan in [`web-ui-persona-flow-decisions.md`](../../design/web-ui-persona-flow-decisions.md).
- **Changing tokens, contrast ratios, or Storybook primitive stories:** Read [`DESIGN.md`](../../../DESIGN.md) and [`density-and-viewport-verification.md`](./density-and-viewport-verification.md).
- **Changing viewport gates, overflow rules, or density baselines:** Read [`density-and-viewport-verification.md`](./density-and-viewport-verification.md).

## What This System Is Not

- **Not Go `html/template` pages or `internal/web/static/style.css`:** Those templates and stylesheet were retired in `b5846ed`. Calling `Renderer.Render*` without a sink intentionally returns `ErrHTMLRenderingRetired`.
- **Not the owner of hex palettes or primitive Storybook specs:** [`DESIGN.md`](../../../DESIGN.md) owns surface/text contrast measurements, badge tone mappings, and Storybook story requirements.
- **Not yet converged onto one shell on `/tickets/:id`:** At `356de6f`, six routes use `AppShell` while `/tickets/:id` still uses `TicketShell`. Shell unification (deleting `TicketShell`) and adding CLI-only command hints on `/surveys` and `/roadmap` are accepted follow-up work in [`web-ui-persona-flow-decisions.md`](../../design/web-ui-persona-flow-decisions.md).

## Why It Is This Way

Decisions `D-UI1`–`D-UI11` were originally settled by the operator and designer for the dense-operator overhaul and carried forward (with documented adaptations) through the React SPA cutover. The owner may overturn any row.

| ID | Decision | Shipped evolution at `356de6f` |
| :--- | :--- | :--- |
| D-UI1 | Unify navigation shell, topbar, sidebar, and theme toggle across all seven routes. | Six routes share `AppShell`; `/tickets/:id` retains `TicketShell` until [`web-ui-persona-flow-decisions.md`](../../design/web-ui-persona-flow-decisions.md) lands. |
| D-UI1b | Keep full-width operator canvas and compact filterable sidebar lines. | `AppShell` provides a filterable `200px` sidebar and fluid `.ds-main`; `TicketShell` keeps Go-parity line rail partitioning (`PartitionSidebarProjects`). |
| D-UI2 | Codify the seven dense-operator rules as shared design tokens and primitives across Dark and Light themes. | Implemented in `frontend/src/design-system/` and [`DESIGN.md`](../../../DESIGN.md); `DenseTable` enforces fixed px `<colgroup>` widths. |
| D-UI3 | Split effectful query error capture in `internal/server/` from pure honest-absence formatting (`no data`, `—`, `0`). | Shipped across `buildUnifiedSidebarFor`, all seven `/v1/ui/*` handlers, `*Unavailable` flags in `internal/web/embed.go`, and `HonestValue` in React. |
| D-UI4 / D-UI4b | Overhaul Concourse Board (`/`) around Flow health, Waiting, Dispatch, and Recently Cleared with deletion of constant columns and single-fact cells. | Shipped in `BoardPage.tsx` with fixed-width `DenseTable` (`Age / Updated` column, active filter chips, separate first-run vs filtered empty states). |
| D-UI5 | Overhaul Ticket Detail (`/tickets/:id`) with scroll-contained sticky inspector, bounded prose, Dependencies visibility, compact Survey Scorecard, and preserved inline Outbox/PR gates. | Shipped in `TicketPage.tsx` (`320px` sticky inspector, decluttered header, promoted Dependencies, copyable sync snippet, inline PR/Outbox actions). |
| D-UI6 | Overhaul Sidings (`/sidings`, `/external`) around summary counts, GitHub upstream disclosure, and siding/ticket tables with honest absence. | Shipped in `SidingsPage.tsx` with per-siding `CmdCopy` starter commands, copyable empty-state and missing-repo onboarding hints. |
| D-UI7 | Overhaul Fleet Surveys (`/surveys`) around lifecycle tabs, linked survey titles, progress visibility, and zero-target honest absence. | Shipped in `SurveysPage.tsx` with router tabs, linked titles, single `<main>`, `no targets yet` guard, and collapsible response tables (card-list layout remains; see [`pages-and-shells.md`](./pages-and-shells.md#verified-implementation-asymmetries)). |
| D-UI8 | Overhaul Outbox (`/outbox`) around Session & Safety status, 6-Gate Summary, and per-gate approval controls preserving every POST route, human-auth, CSRF, and `--read-only` invariant. | Shipped in `OutboxPage.tsx` backed by `POST /v1/ui/outbox/*` JSON routes (above-the-fold ordering follow-up tracked in [`web-ui-persona-flow-decisions.md`](../../design/web-ui-persona-flow-decisions.md)). |
| D-UI9 | Overhaul Roadmap & Docs (`/roadmap`, `/projects/:slug/roadmap`) with strictly separated publication and verification metadata, project picker, and readable docs. | Shipped in `RoadmapPage.tsx` with `<dl>` publication/verification strip, `ProjectPicker`, and `DocsViewer` rendering indexed doc bodies. |
| D-UI10 | Overhaul Feedback (`/feedback`) with composer, Delivery Status table, and honest readiness notices without host config mutation. | Shipped in `FeedbackPage.tsx` with `DenseTable` Delivery Status and External Work tables, missing-project notice, and GitHub fallback disclosure. |
| D-UI11 | Verify dual-viewport and dual-theme conformance with deterministic automated tests plus a rendered browser geometry probe. | Shipped via `just frontend-check`, `just storybook-build`, `scripts/web-ui-density-metrics.mjs` (56/56 checks against `scripts/web-ui-density-baseline.json`), and `scripts/web-ui-density-metrics.test.mjs` (40 tests). |

**Reads with:** [`DESIGN.md`](../../../DESIGN.md) (tokens, contrast floors, Storybook primitive specs), [`web-ui-persona-flow-decisions.md`](../../design/web-ui-persona-flow-decisions.md) (active shell-convergence and CLI-boundary decisions), [`vite-react-storybook-web-ui.md`](../../design/vite-react-storybook-web-ui.md) (SPA packaging, `web/dist`, and release-tag bundle architecture), [`happy-path-onboarding-and-goldfish/README.md`](../happy-path-onboarding-and-goldfish/README.md) (empty states and refusal notices), [`sidings-upstream-github-feedback/README.md`](../sidings-upstream-github-feedback/README.md) (quiet Siding GitHub filing and `/feedback`), [`survey-pause-and-lifecycle.md`](../survey-pause-and-lifecycle.md) (`/surveys` lifecycle tabs and progress math), and [`roadmap-sharing.md`](../roadmap-sharing.md) (publication vs. verification separation).

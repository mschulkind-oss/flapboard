---
title: "Web UI Parity Recovery — Delivery 1 Contract, Reference, Stress Fixture, and CSS Hygiene"
status: accepted
stage: DECIDED
owner: mschulkind
tags: [design, web-ui, frontend, design-system, testing]
summary: "Settles the revised DESIGN.md two-table-family and Solari departure ticker contracts and splits Web UI Parity Recovery Delivery 1 into four independently landable parts."
next: "Build parts css-hygiene (§4), stress-fixture (§5), parity-contract (§7), and reference-renders (§6, after stress-fixture)"
---

# Web UI Parity Recovery — Delivery 1 Contract, Reference, Stress Fixture, and CSS Hygiene

**Status:** 2026-12-20. Design settled against `e9384a7`; zero open questions. Not built.

> **In short.** The React SPA cutover (`b5846ed`) kept Flapboard's backend view-model API (`/v1/ui/*`) and routing, but replaced the Concourse board's visual hierarchy, Solari departure display, paired health/waiting instruments, and narrative dispatch rows with a fixed-width spreadsheet and a counts-only ticker ([`web-ui-parity-recovery-audit.md`](../audits/web-ui-parity-recovery-audit.md)). This design settles the amended `DESIGN.md` contract — keeping `DenseTable` for rectangular matrices while introducing `DispatchTable` for narrative ticket queues, and restoring the Solari departure display sourced from `view.TickerTickets` — and splits Roadmap #1 (Delivery 1) into four independently landable parts: `css-hygiene`, `stress-fixture`, `reference-renders`, and `parity-contract`.

**Why it matters.** Delivery 1 stalled on a definition conflict because [`DESIGN.md` §4](../../DESIGN.md#4-tables-explicit-widths) declares `DenseTable` the only dense table and forbids non-fixed-width columns in dense operator views, while `frontend/e2e/views.spec.ts` asserts the degraded counts-only ticker. Neither constraint is an owner ruling, and neither is mandated by `D-FE4` ([`vite-react-storybook-web-ui.md`](vite-react-storybook-web-ui.md), which keeps `tokens.css` and `DESIGN.md` as the source of truth) or `D-UI2` ([`dense-operator-web-ui/README.md`](../reference/dense-operator-web-ui/README.md), which records shared primitives and fixed widths for `DenseTable` itself, both retained here). Settling the revised `DESIGN.md` contract here unblocks Delivery 1 and locks in an automated failing-contract guardrail before Delivery 2 rebuilds the board.

**Needs your ruling:** None (0 open questions). This design preserves the standing ruling that the Vite + React SPA replaces retired Go HTML templates ([`operating-principles.md`](../operating-principles.md)) and preserves all six owner rulings ([`OQ-1`](web-ui-persona-flow-decisions.md#decision-ledger)–[`OQ-6`](web-ui-persona-flow-decisions.md#decision-ledger)) in [`web-ui-persona-flow-decisions.md`](web-ui-persona-flow-decisions.md) (CLI-only survey responses, unified `AppShell`, CLI-only roadmap approvals, CLI-only general ticket filing, `1280×800` above-the-fold layout gate, and the canonical four-persona cast). Every row in the [Decision Ledger](#9-decision-ledger) is the designer's decision or comes from the filed operator request (`docs/roadmap.md` #1), and the owner may overturn any of them.

**Reads with:** [`web-ui-parity-recovery-audit.md`](../audits/web-ui-parity-recovery-audit.md) (full audit and four-delivery recovery roadmap), [`web-ui-persona-flow-decisions.md`](web-ui-persona-flow-decisions.md) (owner rulings [`OQ-1`](web-ui-persona-flow-decisions.md#decision-ledger)–[`OQ-6`](web-ui-persona-flow-decisions.md#decision-ledger) preserved intact), [`vite-react-storybook-web-ui.md`](vite-react-storybook-web-ui.md) (SPA build/embed architecture preserved intact), [`dense-operator-web-ui/pages-and-shells.md`](../reference/dense-operator-web-ui/pages-and-shells.md) (current shipped SPA contracts).

---

## 1. What exists today

Verified facts at `e9384a7`:

- **Git references:** `d8cb34f` (`d8cb34fdd4d4b812348170d1c29583586ad92e83`) is the last commit whose live browser routes served the Go `html/template` renderer before cutover `c56580c`. `b5846ed^` (`3815993ba54482847b3cc45559dd0d351222275b`) holds the identical retired templates and `internal/web/embed_test.go`, including `TestBoardDenseLayoutAndDeletionPass` (lines 1591–1655).
- **[`DESIGN.md` §4](../../DESIGN.md#4-tables-explicit-widths) (`Tables: explicit widths`):** Declares `DenseTable` (`frontend/src/design-system/DenseTable.tsx`) the only dense table, requires an explicit pixel `width` on every column via `<colgroup>` under `table-layout: fixed`, clips cells with ellipsis by default, and forbids auto-width tables in dense operator views. `frontend/src/design-system/design-system.test.tsx` (`DenseTable` suite, `emits an explicit px width for every column via colgroup under fixed layout`) enforces that rule on `DenseTable`.
- **Current Concourse board (`frontend/src/pages/BoardPage.tsx`):**
  - Synthesizes a counts-only string `` `${view.TotalCount} tickets · ${flow.ActiveCount} active` `` and passes it to `SplitFlapTicker` (`frontend/src/design-system/SplitFlapTicker.tsx`), ignoring `view.TickerTickets` (`frontend/src/api/types.ts`).
  - `frontend/e2e/views.spec.ts` (`split-flap ticker` suite, `renders mechanical split-flap cells matching live counts / ${theme}`) hardcodes that exact counts-only string, exact character count, and `trailingSpaces === 0`.
  - Renders `Dispatch` as a seven-column fixed-width `DenseTable` (`ID`, `Title`, `Project`, `Kind`, `Status`, `Age / Updated`, `Priority`), printing slugged `DisplayID` in a 120px clipped cell instead of canonical `Ticket.id`, and ignoring `severity`, `labels`, `topics`, `CommentCount`, `ReporterDisplay`, `Snippet`, `SurveyResponded`/`SurveyTotal`, and `ExternalShortRef`.
- **Existing CSS hygiene defects:**
  - `frontend/src/design-system/tokens.css` defines `.ds-frame` (and `.ds-frame code`) and `.ds-mono`, neither of which is referenced anywhere in `frontend/src/**/*.{ts,tsx}`.
  - `frontend/src/components/UpstreamFiling.css` references `var(--ds-border, #ccc)`, but `--ds-border` is undefined in `frontend/src/**/*.css` (the canonical border token in `tokens.css` is `--border`).
- **Existing demo seeder and capture tooling:**
  - `internal/demo/seed.go` (`demo.Seed`, `demo.SeedAt`) adopts 5 fictional projects (`ProjectSlugs`: `acme-api`, `orbit-ui`, `beacon-cli`, `harbor-sync`, `prism-docs`) and ~20 tickets. `flapboard seed-demo` (`cmdSeedDemo` in `internal/cli/cli.go`) accepts `--config`, `--store-dir`, `--db-path`, and `--init-if-missing` and calls `demo.Seed(h)` (which supplies `time.Now()`), with no profile or timestamp override flag. No durable fleet-scale stress fixture exists in the repository.
  - `scripts/web-ui-density-metrics.mjs` probes 7 routes × 4 viewports × 2 themes via headless Chromium CDP and supports `--screenshots-dir`, but no script or committed reference set captures matched dark/light renders from `d8cb34f`.

---

## 2. Settled `DESIGN.md` contract changes

This section settles the design-system revisions that `parity-contract` ([§7](#7-part-parity-contract)) writes into `DESIGN.md` and that Delivery 2 implements. It revises the exclusive fixed-width-only table rule in [`DESIGN.md` §4](../../DESIGN.md#4-tables-explicit-widths) and [`DESIGN.md` §9](../../DESIGN.md#9-anti-patterns) (while retaining fixed-width `DenseTable` under `D-UI2` and keeping `tokens.css` and `DESIGN.md` as the source of truth under `D-FE4`) and replaces the counts-only ticker assertion in `frontend/e2e/views.spec.ts`, without altering any owner ruling ([`OQ-1`](web-ui-persona-flow-decisions.md#decision-ledger)–[`OQ-6`](web-ui-persona-flow-decisions.md#decision-ledger)) or the SPA architecture (`D-FE1`–`D-FE11`).

### 2.1 Two table families: `DenseTable` and `DispatchTable`

Every dense operator table uses one of two explicit primitives; unstructured ad-hoc auto-width tables remain disallowed:

| Family | Use case | Column sizing & wrapping | Mobile (`<= 860px`) |
| :--- | :--- | :--- | :--- |
| **`DenseTable`** (existing, retained) | Rectangular numerical/status matrices (Flow Health, Outbox gate summary, Feedback delivery status, Surveys fleet comparison, Roadmap docs/entries) | Every column declares an explicit pixel `width` emitted as `<colgroup>` under `table-layout: fixed`; single-line ellipsis default, or `wrap` (`data-wrap="true"`) with `overflow-wrap: anywhere`; `.ds-num` tabular numerals | Scrolls safely or collapses cleanly with `0px` horizontal page overflow |
| **`DispatchTable`** (new contract; implemented in Delivery 2) | Narrative ticket queues (`/` Dispatch, `/` Recently Cleared, `/` Outgoing, `/sidings` Siding tickets) | Compact metadata tracks (`ID`, optional `LINE`/`TARGET LINE`, `STATE`, `UPDATED`, `REPORTER`) plus one flexible remaining-width narrative track (`DISPATCH` / `FRICTION & REPRO`) supporting bounded 2-line titles and conditional inline metadata (`labels`, `topics`, `reply-pill`, `severity`/external/trust flags, search snippets) without reserving blank vertical space on plain tickets | Reflows each logical row into a compact readable stacking order rather than squeezing 6–7 desktop columns into a `390px` viewport |

### 2.2 Role-specific typography and canonical IDs

- **Canonical ticket IDs:** Visible ticket identifiers always render canonical `Ticket.id` (e.g., `ACME-14`) in `--mono`, strong weight, and warm amber text (`--amber-ink`, never raw `--amber`), linking to `/tickets/<DisplayID>` (using `DisplayID || Ticket.id` for the URL only). Full slugged `DisplayID` strings are never displayed as the visible ID cell.
- **Dispatch titles:** Primary foreground ink (`--text`), readable sans weight, bounded up to two lines on narrow tracks rather than single-line clipped into a fixed pixel column.
- **Metadata & numerals:** Secondary ink (`--text-secondary`) for headers and quiet metadata; `--muted` strictly for `no data` / `—` annotations (meeting 3:1 floor, never body text on dark panels); tabular numerals (`.ds-num`) for all counts, percentages, and ages.

### 2.3 Semantic badge taxonomy

Status, priority/urgency, severity, and directional counts carry distinct visual treatments and text labels (never color alone):

- **Lifecycle status (`STATE` cluster):** Distinct status badge (`open`, `triaged`, `in_progress`, `needs_info`, `paused`, `resolved`, `closed`, `wontfix`) paired with quieter kind text (`bug`, `feature`, `task`, etc.).
- **Exceptional priority / urgency:** Rendered inline in the `STATE` cluster **only when non-normal** (`urgent`, `high`, `low`). Ordinary `normal` priority is omitted rather than repeated in a dedicated column.
- **Severity & conditional dispatch flags:** `blocker` / `major` / `minor` severity, survey progress, external short ref, CI/trust/quarantine/sensitivity indicators render inline inside the `DISPATCH` cell **only when present** — plain tickets never reserve blank flag or reply rows.
- **Inline replies:** Nonzero `CommentCount` renders as an inline speech-bubble/pill inside the `DISPATCH` cell (e.g., `3 replies` accessible title); zero-reply rows render no empty reply placeholder in the dispatch row.
- **Directional line counts (sidebar):** Green `↓` incoming open count and blue `↑` outgoing count with accessible labels; total counts remain secondary or in expanded details and are never mislabeled as outgoing.

### 2.4 Solari departure display (`SplitFlapTicker`)

- **`SplitFlapTicker`** (`frontend/src/design-system/SplitFlapTicker.tsx`) remains the mechanical character-cell building block (uppercase fixed-width split-flap cells with accessible text independent of decorative cells).
- **Concourse departure display (Delivery 2):** Full-width mechanical housing sourced from `view.TickerTickets` (not a synthetic counts string), displaying canonical ID, lifecycle state, and title as a link to the displayed ticket, with a live lamp, item counter (`N/M`), `Next` and `Pause/Play` controls, fixed character cells allocated to available housing width (so trailing blank mechanical flaps are valid housing behavior, not a defect), staggered flip respecting `prefers-reduced-motion`, and canonical-ID selection preserved across SSE refreshes. Overall board counts live in Flow Health and status segments, not in the departure ticker.

### 2.5 Concourse board composition & preserved rulings

- **Shell:** Single unified `AppShell` ([`OQ-2`](web-ui-persona-flow-decisions.md#decision-ledger)) with full station topbar (brand, contextual breadcrumbs, `DEV`/`READ-ONLY`, identity/auth state, Feedback, 3-state `auto`/`light`/`dark` Theme, Docs, `● LIVE` SSE indicator) and grouped sidebar (`CONCOURSE`, `LINES` with `↓`/`↑` counts and collapsed quiet lines, `SIDINGS`, mobile drawer/disclosure so navigation never pushes primary content below the first mobile screen).
- **Paired instruments (`>= 1100px`, ~`1.45fr 1fr`, stacked below):** Left = 4-row `Flow Health` (`Waiting`, `In Transit`, `Friction`, `Cleared`, `6h`/`24h`/`7d` window selector, all-time cleared ratio/mix bar, `160×32` sparklines honoring server dimensions without adding overlapping friction counts). Right = bounded `Waiting on Other Lines` clickable chips (linking to `/?project=<slug>#outgoing`, capped at 2–3 rows with `+N more` disclosure) plus active surveys strip (or selected-project incoming/outgoing summary on single-project views).
- **Segmented filter bar:** Directly above the Dispatch Board heading: counted status segments, instant URL-synced search with clear action, kind selector, contextual project selection, forwarding `priority`, `severity`, `topic`, and `label` through `/v1/ui/board`, with clickable row chips toggling filters without dropping unrelated query parameters.
- **Dispatch Board:** `DispatchTable` with `ID`, `LINE` (omitted on single-project incoming views; `TARGET LINE` on single-project outgoing views), `STATE`, `DISPATCH`, `UPDATED`, `REPORTER`, table legend, `Recently Cleared` (using the same row vocabulary with `CLEARED` column), and single-project `Outgoing` section.
- **Preserved constraints:** Survey responses ([`OQ-1`](web-ui-persona-flow-decisions.md#decision-ledger)), roadmap version approvals ([`OQ-3`](web-ui-persona-flow-decisions.md#decision-ledger)), and general ticket filing ([`OQ-4`](web-ui-persona-flow-decisions.md#decision-ledger)) remain CLI-only with copyable `CmdCopy` commands. `1280×800` remains the primary above-the-fold acceptance viewport ([`OQ-5`](web-ui-persona-flow-decisions.md#decision-ledger)), and the four canonical personas ([`OQ-6`](web-ui-persona-flow-decisions.md#decision-ledger)) remain unchanged.

---

## 3. Delivery 1 split into four parts

The filed request bundles four distinct behaviors that could each land even if the others never shipped (flaw **F5**). Delivery 1 is therefore split into four required parts with disjoint file ownership:

| Part | Follows | Delivers | Primary paths |
| :--- | :--- | :--- | :--- |
| `css-hygiene` | *(none)* | Bidirectional CSS↔TSX & `var(--token)` Vitest hygiene test + fix `.ds-frame`, `.ds-mono`, `var(--ds-border)` | `frontend/src/design-system/tokens.css`, `frontend/src/components/UpstreamFiling.css`, `frontend/src/design-system/css-hygiene.test.ts` |
| `stress-fixture` | *(none)* | Deterministic 40-line / 171+-ticket fleet stress seeder + CLI `--profile` and `--at` flags + unit tests | `internal/demo/stress.go`, `internal/demo/stress_test.go`, `internal/cli/cli.go` |
| `reference-renders` | `stress-fixture` | Reproducible `d8cb34f` vs HEAD Chromium CDP capture script + committed `d8cb34f` dark/light reference renders & manifest | `scripts/capture-parity-reference.mjs`, `scripts/capture-parity-reference.test.mjs`, `docs/audits/web-ui-parity-reference/` |
| `parity-contract` | *(none)* | `DESIGN.md` amendment ([§2](#2-settled-designmd-contract-changes)), recovered `TestBoardDenseLayoutAndDeletionPass` & board parity tests as CI-green expected-failure (`it.fails` / `test.fail`) contracts, amended `DenseTable` and Playwright ticker tests | `DESIGN.md`, `frontend/src/design-system/design-system.test.tsx`, `frontend/src/pages/BoardPage.parity.test.tsx`, `frontend/e2e/views.spec.ts` |

`css-hygiene`, `stress-fixture`, and `parity-contract` can land in any order; `reference-renders` runs after `stress-fixture` so it captures both the standard demo store and the committed fleet stress fixture.

---

## 4. Part `css-hygiene`

- **Fix existing defects:**
  1. Remove the unused `.ds-frame` (and `.ds-frame code`) and `.ds-mono` rules from `frontend/src/design-system/tokens.css`.
  2. Replace `var(--ds-border, #ccc)` in `frontend/src/components/UpstreamFiling.css` with `var(--border)`.
- **Static Vitest hygiene test (`frontend/src/design-system/css-hygiene.test.ts`):**
  1. **CSS → TSX (no dead classes):** Check every `.ds-*` class selector defined in `frontend/src/design-system/tokens.css` and every class selector defined in colocated component/page CSS files under `frontend/src/` (outside `tokens.css`), and fail if any selector is unreferenced in non-test `frontend/src/**/*.{ts,tsx}` files.
  2. **TSX → CSS (no undefined classes):** Parse statically declared class names from `className` attributes in non-test `frontend/src/**/*.{ts,tsx}` files and fail if any class name has no matching selector in `frontend/src/**/*.css` (documenting a narrow, audited allowlist only if a genuine non-styled test/landmark hook exists in HEAD; never allowlist a missing design-system style).
  3. **Custom property hygiene (`var(--*)`):** Parse every `var(--<name>...)` in `frontend/src/**/*.css` and fail if `--<name>:` is not defined in `frontend/src/**/*.css`.
- **Verification:** `just frontend-check` and `just storybook-build` pass green.

---

## 5. Part `stress-fixture`

- **Seeder API (`internal/demo/stress.go`):** Export `SeedStress(h *hub.Hub) error` (wall-clock wrapper calling `SeedStressAt(h, time.Now().UTC().Truncate(time.Second))`, mirroring `Seed`) and `SeedStressAt(h *hub.Hub, now time.Time) error` (fixed-timestamp deterministic seeder, mirroring `SeedAt` in `internal/demo/seed.go`). Anchor all timestamps in `SeedStressAt` deterministically to `now.UTC().Truncate(time.Second)` using 100% fictional project names and content, ending with `h.Reindex()`.
- **Required populated dimensions:**
  - **≥ 40 adopted project lines** (spanning high-traffic active lines, quiet/zero-open lines to exercise sidebar partitioning, and external/siding lines).
  - **≥ 171 tickets** across those lines, including long canonical slugs and long multi-word titles, plain tickets (no severity, no labels, zero comments), and rich tickets.
  - **≥ 20 waiting projects** (projects that have open tickets filed against other lines so `Flow.WaitingProjects` contains ≥ 20 entries).
  - **Mixed priorities and severities:** `urgent`, `high`, `normal`, `low`; `blocker`, `major`, `minor`, plus unset severity.
  - **Labels, topics, and branching comment threads** (nonzero `CommentCount` on a mix of tickets).
  - **Active surveys** with multiple target projects and mixed response states (`responded`, `acknowledged`, `pending`, `skipped`).
  - **External / siding work** with both repo-configured and missing-repo siding projects.
  - **Pending outbox approvals** (≥ 5 actionable pending items across gates so `/outbox` has 3–5+ rows above the fold at `1280×800`).
  - **Populated roadmap entries and registered docs** on at least two projects so `/roadmap` renders nonzero content.
- **CLI surface (`internal/cli/cli.go`):** Add two additive flags to `cmdSeedDemo` (`flapboard seed-demo`):
  1. `--profile <demo|stress>` (default `"demo"`). Unknown profiles exit non-zero with an actionable error.
  2. `--at <RFC3339>` (default `""`). When omitted, `cmdSeedDemo` calls `demo.Seed(h)` (or `demo.SeedStress(h)` for `stress`), preserving the current `time.Now()` default. When provided, `cmdSeedDemo` parses the timestamp via `time.Parse(time.RFC3339, ...)` and calls `demo.SeedAt(h, at)` or `demo.SeedStressAt(h, at)`, exiting non-zero on invalid syntax.
  Existing `flapboard seed-demo` calls without `--profile` or `--at` remain byte-for-byte compatible.
- **Tests (`internal/demo/stress_test.go` and `internal/cli/`):** Assert every minimum dimension above, deterministic output across two runs at the same `now`, clean `Hub.Reindex()` round-trip, and CLI `--profile stress`, `--at <RFC3339>`, and invalid-profile/invalid-timestamp rejection.
- **Verification:** `go test -race ./internal/demo ./internal/cli` and `just lint-ci`.

---

## 6. Part `reference-renders`

Follows `stress-fixture`.

- **Capture script (`scripts/capture-parity-reference.mjs`):**
  1. Exports `d8cb34f` read-only via `git archive d8cb34f` into a temporary build directory (never mutating git refs, worktrees, or the current branch) and builds a temporary `d8cb34f` binary alongside the current HEAD binary.
  2. Seeds two canonical stores with HEAD at a fixed deterministic RFC 3339 timestamp using the `--profile` and `--at` flags added by `stress-fixture` ([§5](#5-part-stress-fixture)): `demo` (`flapboard seed-demo --profile demo --at <RFC3339>`) and `stress` (`flapboard seed-demo --profile stress --at <RFC3339>`). Copies each store into two isolated temp directories so `d8cb34f` and HEAD never share a store or SQLite DB, running each binary's own `reindex` before `serve --read-only` on ephemeral `127.0.0.1` ports. If `d8cb34f` cannot parse any newer canonical YAML file (e.g., newer roadmap/sharing or outbox records), the script logs the compatibility delta in `manifest.json` and ensures the core 7 routes render cleanly without silent failures.
  3. Drives headless Chromium via CDP (reusing the browser discovery pattern from `scripts/web-ui-density-metrics.mjs`) with deterministic viewport, reduced motion, and explicit dark/light theme selection (`<html data-theme>` / localStorage key appropriate to each renderer).
  4. Writes PNGs and a machine-readable `manifest.json` (`ref_sha`, `head_sha`, `seed_time`, `fixture`, `route`, `viewport`, `theme`, `file`, `width`, `height`, `notes`).
- **Committed reference assets (`docs/audits/web-ui-parity-reference/`):**
  - Commit `manifest.json` and the **`d8cb34f` reference PNGs** for:
    - Standard `demo` fixture: all 7 routes (`/`, `/tickets/<id>`, `/sidings`, `/surveys`, `/outbox`, `/roadmap`, `/feedback`) in **dark** and **light** at `1440×900` (14 PNGs).
    - Fleet `stress` fixture: `/` (Concourse board) in **dark** and **light** at `1440×900`, `1280×800`, and `390×844` (6 PNGs).
  - Do **not** commit HEAD screenshots under `docs/audits/web-ui-parity-reference/` (the script supports `--out-head <dir>` for side-by-side local/PR comparison in `tmp/`, avoiding trunk PNG churn on unrelated changes).
  - Do **not** modify `scripts/web-ui-density-baseline.json` in Delivery 1 (density gate hardening belongs to Delivery 4).
- **Unit test (`scripts/capture-parity-reference.test.mjs`):** `node:test` coverage for argument parsing, route/viewport matrix construction, and manifest serialization (no browser launch required in unit tests).
- **Verification:** Run the capture script end-to-end to generate the committed `d8cb34f` reference set, verify `node --test scripts/capture-parity-reference.test.mjs`, and verify `just lint-ci`.

---

## 7. Part `parity-contract`

- **Amend `DESIGN.md`:** Apply every contract revision settled in [§2](#2-settled-designmd-contract-changes) (two table families `DenseTable` + `DispatchTable`, role-specific typography and canonical IDs, semantic badge taxonomy, Solari departure display contract, Concourse board composition, responsive mobile reflow, and updated anti-patterns).
- **Recover `TestBoardDenseLayoutAndDeletionPass` & Layer 1 board parity assertions (`frontend/src/pages/BoardPage.parity.test.tsx`):**
  - Port the deleted layout/content assertions from `b5846ed^:internal/web/embed_test.go:1591-1655` plus the [audit §8](../audits/web-ui-parity-recovery-audit.md#8-verification-that-would-actually-have-caught-this) Layer 1 board assertions into Vitest using **`it.fails(...)`** (so `just check-ci` / `vitest run` remains green on `main` while proving each assertion currently fails against HEAD and automatically turning red the moment Delivery 2 satisfies it, forcing Delivery 2 to promote `it.fails` → `it`):
    1. Single-project filtered board renders `ID`, `STATE`, `DISPATCH` headers (no separate `Kind` or `Priority` columns), omits `LINE` on incoming rows, renders `TARGET LINE` on outgoing rows, renders `CLEARED` on Recently Cleared, and renders a table legend.
    2. Unfiltered all-lines board renders the `LINE` column and renders no middle-dot (` · `) metadata soup inside dispatch rows.
    3. Rows with `Severity` render inline dispatch flags; plain rows without severity or comments render neither empty flag containers nor reply pills.
    4. Rows with `CommentCount > 0` render an inline reply count (e.g., `3 replies`) inside the `DISPATCH` cell.
    5. Visible ID cell renders canonical `Ticket.id` (never slugged `DisplayID`), while the ticket link targets `/tickets/<DisplayID>`.
    6. Solari departure display renders a ticket from `view.TickerTickets` (canonical ID, status, title) with `Next` and `Pause` controls rather than a synthetic counts string.
    7. `Flow Health` renders all four states (`Waiting`, `In Transit`, `Friction`, `Cleared`), and `Waiting on Other Lines` renders clickable project chips targeting `/?project=<slug>#outgoing`.
    8. Sidebar renders distinct incoming and outgoing project counts when outgoing work is nonzero.
- **Amend contradictory tests:**
  - `frontend/src/design-system/design-system.test.tsx`: Keep the `DenseTable` fixed-width `colgroup` test (since `DenseTable` remains the fixed-width rectangular table family) and clarify its suite/test description so it explicitly scopes fixed-width `colgroup` behavior to the rectangular `DenseTable` family rather than all operator tables.
  - `frontend/e2e/views.spec.ts` (`split-flap ticker` suite): Remove the assertions that freeze the degraded counts-only ticker (`${TotalCount} tickets · ${ActiveCount} active`, `totalCells === expectedText.length`, and `trailingSpaces === 0`), retaining the genuine mechanical-housing geometry/style assertions (visible border, uniform-height non-overlapping split-flap cells with gradient and border, non-empty accessible label), and add a Playwright **`test.fail(...)`** test asserting the Delivery 2 departure-ticker contract (`view.TickerTickets` ticket content plus `Next` and `Pause` controls). Keep the `live SSE updates board table and split-flap ticker without page reload` test passing.
- **Verification:** `just frontend-check` and `just storybook-build` pass green (plus `just e2e` where Playwright container execution is available, or verified in CI's Playwright job per `TF-9`).

---

## 8. What done looks like

1. `css-hygiene`: `.ds-frame`, `.ds-mono`, and `var(--ds-border)` defects are fixed, and `frontend/src/design-system/css-hygiene.test.ts` passes under `just frontend-check`.
2. `stress-fixture`: `internal/demo.SeedStressAt` and `flapboard seed-demo --profile stress --at <RFC3339>` produce a deterministic ≥40-line, ≥171-ticket, ≥20-waiting-project store with surveys, sidings, pending outbox approvals, and roadmap docs, verified by `go test -race ./internal/demo ./internal/cli`.
3. `reference-renders`: `scripts/capture-parity-reference.mjs` reproducibly builds `d8cb34f` via `git archive` and captures matched dark/light views, and `docs/audits/web-ui-parity-reference/` holds the committed `d8cb34f` PNG set and `manifest.json`.
4. `parity-contract`: `DESIGN.md` documents both `DenseTable` and `DispatchTable`, the semantic badge taxonomy, role-specific typography, Solari departure display, board composition, and mobile reflow; `BoardPage.parity.test.tsx` encodes the recovered `b5846ed^` assertions via `it.fails`; and `views.spec.ts` no longer freezes the counts-only ticker while `just check-ci` stays green.

---

## 9. Decision Ledger

All rows below are the designer's decisions or derive from the filed operator request (`docs/roadmap.md` #1), settled 2026-12-20. None is an owner ruling; the owner may overturn any of them. Owner rulings [`OQ-1`](web-ui-persona-flow-decisions.md#decision-ledger)–[`OQ-6`](web-ui-persona-flow-decisions.md#decision-ledger) ([`web-ui-persona-flow-decisions.md`](web-ui-persona-flow-decisions.md)) and standing rulings ([`operating-principles.md`](../operating-principles.md)) remain unchanged.

| ID | Decision | Rejected alternatives | Source |
| :--- | :--- | :--- | :--- |
| <a id="PR-1"></a>[PR-1](#PR-1) | Split Delivery 1 into four required parts (`css-hygiene`, `stress-fixture`, `reference-renders` following `stress-fixture`, `parity-contract`) | One monolithic commit covering Go seeding, historical `d8cb34f` capture, CSS hygiene, `DESIGN.md`, Vitest, and Playwright | Designer (flaw F5) |
| <a id="PR-2"></a>[PR-2](#PR-2) | Keep `DenseTable` for rectangular matrices (preserving `D-UI2`) and add `DispatchTable` as the second table family in [`DESIGN.md` §4](../../DESIGN.md#4-tables-explicit-widths), lifting the exclusive fixed-width-only rule in [`DESIGN.md` §4](../../DESIGN.md#4-tables-explicit-widths) and [`DESIGN.md` §9](../../DESIGN.md#9-anti-patterns) for narrative queues | Relaxing `DenseTable` into an unconstrained auto-width table; keeping fixed pixel widths on ticket titles | Operator request / Designer |
| <a id="PR-3"></a>[PR-3](#PR-3) | Restore the Concourse Solari departure display sourced from `view.TickerTickets` with `Next`/`Pause` controls while keeping `SplitFlapTicker` as the mechanical cell renderer primitive; remove counts-only and zero-trailing-space lock-in from `frontend/e2e/views.spec.ts` | Keeping the counts-only ticker; deleting `SplitFlapTicker` | Operator request / Designer |
| <a id="PR-4"></a>[PR-4](#PR-4) | Encode the recovered `TestBoardDenseLayoutAndDeletionPass` and Layer 1 board parity assertions as Vitest `it.fails(...)` and Playwright `test.fail(...)` in Delivery 1 | Committing red failing tests that break `just check-ci` on `main`; deferring parity tests until after Delivery 2 | Designer |
| <a id="PR-5"></a>[PR-5](#PR-5) | Implement the fleet stress fixture as deterministic Go code (`internal/demo.SeedStressAt`) exposed via additive `flapboard seed-demo --profile <demo\|stress> --at <RFC3339>` | Shell-only seeding script (slow, non-deterministic timestamps); replacing the 5-project `demo` fixture (would break existing density/E2E expectations) | Designer |
| <a id="PR-6"></a>[PR-6](#PR-6) | Build `d8cb34f` via read-only `git archive` into a temp directory and commit only the `d8cb34f` reference PNGs + `manifest.json` under `docs/audits/web-ui-parity-reference/` (HEAD comparisons written on-demand to an untracked output dir) | Checking out `d8cb34f` in-place or creating git worktrees; committing HEAD PNGs that churn on every UI commit | Designer |
| <a id="PR-7"></a>[PR-7](#PR-7) | Fix `.ds-frame`, `.ds-mono`, and `var(--ds-border)` by removing the two dead rules in `tokens.css` and pointing `UpstreamFiling.css` to `var(--border)`, guarded by `css-hygiene.test.ts` | Adding synthetic usages of `.ds-frame`/`.ds-mono` or aliasing `--ds-border` | Operator request / Designer |

---
title: "Every Flapboard Web UI page must read like a dense station concourse, not stretched cards"
status: accepted
stage: DECIDED
next: "Build the remaining ui-8 task in dense-operator-web-ui-plan.md"
depends-on:
  - ./founding.md
  - ./surveys-ux.md
  - ./scoped-docs-and-roadmaps.md
---

# Every Flapboard Web UI page must read like a dense station concourse, not stretched cards

**Status:** 2026-12-17. Settled from the operator's dense-UI overhaul request and audited against live templates at `9dec35a`. The companion build plan is accepted: no design or planning questions remain, and the task dependency graph is the build authority. Build status is tracked in the decision ledger: `ui-1`–`ui-7b` have landed (`997040e`, `889761a`), while `ui-8` (cross-page verification contract suite, viewport script, and template/CSS conformance fixes surfaced by it) remains. The design stays at `DECIDED` until that build graph is complete.

> **In short.** Flapboard's seven Web UI pages share a strong split-flap station identity, but their layouts currently behave like stacked marketing cards with middle-dot metadata soup, unbounded `1fr` whitespace deserts on wide monitors, inconsistent sidebars, and silent `0` fallbacks for unavailable metrics. Overhauling all seven pages around four concrete personas and seven strict `dense-operator-ui` rules turns every route into a single-screen, tabular `Operate`-mode console without abandoning the Softened Dark / Warm Limestone Light themes or read-only safety invariants.

**Why it matters.** At `1280×800`, the Concourse board spends its entire above-the-fold viewport on stacked banners and 4 stretched metric cards before showing the first ticket row; at `>= 1440px`, sparse Outbox, Survey, and Roadmap cards stretch across more than 1,100px of empty horizontal space; and silently discarding SQLite errors in [`server.go`](../../internal/server/server.go) renders failed counts as `0`, making a broken index indistinguishable from an empty queue.

**The shape.** One unified navigation shell and shared dense-table/band CSS primitive layer in [`style.css`](../../internal/web/static/style.css), pure honest-absence view-model formatting in [`embed.go`](../../internal/web/embed.go), seven persona-anchored page refactors under `internal/web/templates/`, and a dual-viewport + theme verification suite.

**Cost.** Replaces the current card-stack markup across all seven templates, updates the rendered HTML snapshot in [`board_perf_test.go`](../../internal/web/board_perf_test.go), and adds explicit absence flags to view-model structs. Zero HTTP routes, form actions, CLI flags, YAML schemas, or read-only/auth invariants break.

**Start at [§2](#2-four-personas-anchor-what-belongs-above-the-fold-on-all-seven-pages)** — the persona-to-page decision matrix. Every per-page layout and deletion choice in [§4](#4-per-page-dense-operator-audit-and-target-specifications) falls out of it.

**Needs your ruling:** None. All decisions in [§7](#7-decision-ledger) are operator-requested or designer-settled and may be overturned by the owner. Planning is complete; implementers should not reopen `D-UI1`–`D-UI11` or replace the accepted persona/page contracts with new layout proposals.

**Reads with:** [`dense-operator-web-ui-plan.md`](./dense-operator-web-ui-plan.md) (completed companion build plan with tasks `ui-1`–`ui-8`), [`surveys-ux.md`](./surveys-ux.md) (existing survey semantics and segmented progress bar contract), [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md) (compartment isolation and roadmap verification states).

---

## 1. Visual identity, surface mode, and non-negotiable invariants

Flapboard's Web UI is an **Operate-mode** tool (`impeccable` Operate mode) with localized **Read-mode** islands strictly inside Markdown prose (ticket descriptions, comment bodies, and outbox previews, capped at `65–75ch`). Refinement preserves identity; this overhaul refines the existing station-concourse aesthetic rather than replacing it:

- **Earned familiarity over novelty.** Standard navigation rail + topbar, crisp 1px structural dividers, native `<details>` disclosures instead of gratuitous modals, consistent interactive states (default, hover, focus, active, disabled, error), and `150–250ms` state-only transitions (honoring `prefers-reduced-motion: reduce`).
- **Dual-theme token discipline.** Preserve both **Softened Dark** (`:root` in [`style.css`](../../internal/web/static/style.css)) and **Warm Limestone Light** (`[data-theme="light"]` in [`style.css`](../../internal/web/static/style.css)), with restrained semantic accents reserved for state, selection, and primary actions. Fix all undeclared CSS variable references in [`style.css`](../../internal/web/static/style.css) (`--text-muted` at `:2782`/`:2792`, `--surface` at `:2960`/`:2999`, `--font-mono` at `:2997`, `--ok` at `:3639`, `--warn` at `:3640`, and `--btn-ink` at `:799`) so neither theme falls back to unstyled browser defaults or mismatched hardcoded hex values.
- **Typography.** One monospace family (`--mono`) with `font-variant-numeric: tabular-nums` for IDs, counts, dates, hashes, and column headers; one system sans family (`--sans`) on a fixed `rem` scale (`1.125–1.2` ratio, never fluid `clamp()` headings) for titles, controls, and prose.
- **Station-concourse identity preserved.** Keep the mechanical split-flap `FLAPBOARD` logo, live SSE indicator (`LIVE` / `RECONNECTING`), Solari departure ticker (compact single-line height), and railroad vocabulary (`Concourse`, `Lines`, `Sidings`, `Outbox`, `Inbox`).
- **Read-only, auth, and no-host-config-mutation invariants.** Every human-gated POST route (`requireHumanApproval` + same-origin CSRF in [`human_auth.go`](../../internal/server/human_auth.go)) and `--read-only` middleware guard in [`server.go`](../../internal/server/server.go) remains intact. Read-only mode and locked browser sessions continue to disable mutation controls and surface copyable host CLI commands (`flapboard serve`, `flapboard auth browser`). Named consumer (`v2`) sessions never gain host-admin approval actions or cross-compartment counts.
- **Zero third-party frontend lock-in.** Pure Go `html/template` + embedded CSS + minimal vanilla JS, preserving `//go:embed` single-binary compilation and `--dev` live disk reload.

---

## 2. Four personas anchor what belongs above the fold on all seven pages

Every layout decision across the seven templates serves one of four concrete personas (harmonized with [`user-stories-first-time-and-boards.md`](./user-stories-first-time-and-boards.md)). **Above the fold** means visible inside a `1280×800` desktop viewport (`54px` topbar leaving `746px` of vertical canvas height) with zero scrolling.

### 2.1 Persona definitions

1. **Maya — Fleet Operator (cross-workspace triage).** Runs 4–20 adopted workspaces and coding-agent sandboxes on one Flapboard hub. Opens Flapboard several times an hour to spot bottlenecks, cross-line waits, unresponded fleet surveys, and siding friction. Needs compact cross-line telemetry plus the top active ticket rows immediately visible without scrolling.
2. **Sam — Project Maintainer (single-line owner).** Works inside one adopted line (`/?project=<slug>`). Triages incoming bugs and features, inspects full ticket context (proposed vs. accepted priority/severity, PR CI status, dependencies, threaded discussion), replies to surveys, and files upstream GitHub issues from sidings.
3. **Priya — Host Human Approver (irreversible-action gatekeeper).** Holds the host-signed `v1` browser session cookie. Enters `/outbox` or inline approval controls on `/tickets/{id}` to approve or reject Gate 1 inbound admission, Gate 3 build approval, Gate 5/6 outbound public GitHub replies and closes, SHA-pinned PR actions, `cross_trust` bridge pushes, and policy proposals. Cannot afford ambiguity about target repo, provenance/trust, stale head SHA, or exact outbound body.
4. **Derek — Scoped Consumer / Read-Only Reader (`v2` consumer or `--read-only` viewer).** Inspects permitted roadmaps, published docs, verification status, and ticket progress without host admin privileges. Needs honest publication/verification state and calm, clutter-free read views with zero broken or dead controls.

### 2.2 Persona-to-page decision matrix

| Page template | Route(s) | Primary persona(s) | Secondary persona(s) | Primary above-the-fold decision (`1280×800`) |
| :--- | :--- | :--- | :--- | :--- |
| [`board.html`](../../internal/web/templates/board.html) | `GET /`, `GET /?project=<slug>` | Maya (Fleet), Sam (Line) | Derek (Reader) | Assess flow health + cross-line waits + active surveys, filter/search, and scan the first 6–8 active dispatch rows. |
| [`ticket.html`](../../internal/web/templates/ticket.html) | `GET /tickets/{id}` | Sam (Maintainer), Priya (Approver) | Maya, Derek | Read ticket identity, status/priority/trust, description start, any blocking PR/Outbox gate, and key inspector metadata side by side. |
| [`external.html`](../../internal/web/templates/external.html) | `GET /sidings`, `GET /external` | Maya (Fleet), Sam (Maintainer) | Priya (Upstream) | See which external tools have open friction, confirm GitHub upstream/repo readiness, and scan the first 8–10 siding rows. |
| [`surveys.html`](../../internal/web/templates/surveys.html) | `GET /surveys` | Maya (Fleet), Sam (Maintainer) | Derek (Reader) | Compare response completion (`Responded`, `Acked`, `Pending`, `Skipped`) across active/paused/completed surveys at a glance and jump to laggards. |
| [`outbox.html`](../../internal/web/templates/outbox.html) | `GET /outbox` | Priya (Approver) | Sam (Maintainer), Derek (`v2` scoped viewer) | Verify session lock / read-only state, see pending counts by gate, and inspect + act on the first 3–5 pending approval rows immediately. |
| [`roadmap.html`](../../internal/web/templates/roadmap.html) | `GET /roadmap`, `GET /projects/{slug}/roadmap` | Derek (Reader), Maya (Fleet) | Sam (Maintainer) | Confirm publication timestamp, snapshot hash, and verification state separately, then scan aligned roadmap entries and readable docs. |
| [`feedback.html`](../../internal/web/templates/feedback.html) | `GET /feedback` | Priya (Approver), Sam (Maintainer) | Maya (Fleet) | Confirm target repo, siding, and `gh` readiness alongside the complete title/kind/body composer and submit button without scrolling. |

---

## 3. Shared dense-operator primitives and cross-page contracts

Before per-page refactors, five systemic defects across all seven templates must be fixed once in the shared shell, CSS primitives, and view-model layer.

### 3.1 One consistent navigation shell across all seven pages

Today, sidebar navigation drifts across pages:

- [`board.html`](../../internal/web/templates/board.html) lists `All Lines`, `Surveys`, `Roadmap & Docs`, `Outbox`, `Inbox`, adopted `Lines`, and `Sidings`.
- [`outbox.html`](../../internal/web/templates/outbox.html), [`surveys.html`](../../internal/web/templates/surveys.html), and [`ticket.html`](../../internal/web/templates/ticket.html) omit `Roadmap & Docs` and `Sidings`.
- [`external.html`](../../internal/web/templates/external.html) omits `Roadmap & Docs`, `Outbox`, and `Inbox`.
- [`feedback.html`](../../internal/web/templates/feedback.html) omits `Roadmap & Docs`, `Inbox`, and adopted `Lines`.
- [`roadmap.html`](../../internal/web/templates/roadmap.html) omits the brand SVG icon, `Surveys`, `Outbox`, `Inbox`, `Sidings`, `↓in / ↑out` counts, and even the `#theme-toggle` click script (making the theme button a dead control on `/roadmap`).

**Contract (Designer-settled, `D-UI1`):** All seven templates render the exact same canonical topbar and sidebar navigation order (`Concourse`: `All Lines`, `Surveys`, `Roadmap & Docs`, `Outbox`, conditional `Inbox`, `Sidings`; followed by `Lines (N)` for adopted projects, or `Sidings (N)` as the secondary section on `/sidings`) and include the shared theme-toggle script. Every page uses `.main-canvas` directly (eliminating the competing `.main-content` `720px` cap that only [`feedback.html`](../../internal/web/templates/feedback.html) uses).

### 3.2 Seven `dense-operator-ui` rules codified as CSS primitives

Every rule from `dense-operator-ui` maps to a reusable primitive in [`style.css`](../../internal/web/static/style.css) (Designer-settled, `D-UI2`):

1. **Rule 1 — Compact tables with shrink-to-fit metadata tracks, full-width operator canvas, never stretched cards.**
   - Keep `.main-canvas` **full-width** (`width: 100%`, zero `max-width: 1440px` dead side gutters on desktop/ultrawide monitors) so high-density dispatch and sidings tables use the full viewport width cleanly; bound only prose/form/empty-state blocks (`max-width: 72ch` / `640px`) and keep sparse summary panels from stretching via `band-pair-wide` / fixed `72px` bars.
   - Provide `.dense-table` with explicit shrink-to-fit (`width: 1%; white-space: nowrap;` / fixed `px`) tracks for IDs, compact state/tag clusters, counts, dates, and `64–88px` bars, and `width: 100%` reserved strictly for the primary title column so titles stay on one crisp line (~28px row height) instead of wrapping under bloated percentage-width metadata columns.
   - Standardize all inline progress/mix bars (`.bar-inline`) to `width: 72px` (`64–88px` envelope), `height: 6px`, rounded pill track. Replace the `140px` `.flow-bar` and unbounded `100%` `.survey-progress-bar` inside list rows with `.bar-inline`.
2. **Rule 2 — Single fact per aligned tabular-numeral column.**
   - Provide `.num-col` (`font-family: var(--mono); font-variant-numeric: tabular-nums; text-align: right; white-space: nowrap;`) and `.code-col` (`font-family: var(--mono); white-space: nowrap;`).
   - Ban middle-dot metadata soup (`foo · bar · baz`) inside table rows, metric summaries, and card subheaders. Middle dots remain permitted solely in HTML `<title>` strings and non-tabular breadcrumbs where not joining metrics.
3. **Rule 3 — Dedicated column header directly above every metric column.**
   - Every metric, count, progress bar, timestamp, and categorical badge in a table or summary grid gets its own `<th>` or aligned `.dense-head` cell directly above its column (`text-transform: uppercase; font-family: var(--mono); font-size: 0.68rem; letter-spacing: 0.04em; color: var(--muted)`), right-aligned over `.num-col` values and left-aligned over text/code columns.
   - Replace every combined slash-header (`ID / LINE`, `STATUS / META`, `ID / SOURCE`) with separate dedicated column headers (`ID`, `LINE`, `STATUS`, `KIND`, `PRIO`, etc.).
4. **Rule 4 — Side-by-side desktop bands above the fold (`>= 1100px`).**
   - Provide `.band-pair` (`display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 12px; align-items: start;`) and asymmetric `.band-pair-wide` (`minmax(0, 1.45fr) minmax(0, 1fr)`) activated at `@media (min-width: 1100px)`, collapsing cleanly to 1 column below `1100px`.
   - Reduce vertical canvas padding and inter-band gaps on desktop (`padding: 14px 20px 28px; gap: 14px;` down from `24px 32px 40px` and `32px` gap) so primary decision rows sit comfortably inside `1280×800`.
5. **Rule 5 — Deletion pass before polish.**
   - Remove decorative eyebrow labels, redundant topbar page subtitles that duplicate `<h1>`, nested `.card` wrappers inside `.band` sections, repeated counts across sidebar + banner + band-head + tab + section-head, and constant columns (promote any constant filter value — such as a selected project or siding — into the section heading and hide that redundant column).
6. **Rule 6 — Honest absence (`no data` or legend-defined `—`, never `0`).**
   - Define the exact data-absence contract in [§3.3](#33-honest-absence-contract-and-pure-vs-effectful-split) below.
   - Provide `.val-absent` (`color: var(--muted); font-style: normal;`) for `—` and `.val-nodata` (`font-family: var(--mono); font-size: 0.72rem; color: var(--muted);`) for `no data`, plus a compact `.table-legend` footnote (`— = not set or not applicable; no data = metric unavailable`) whenever a table uses `—`.
7. **Rule 7 — Dual-viewport verification contract.**
   - Define explicit responsive breakpoints in [`style.css`](../../internal/web/static/style.css): wide desktop (`>= 1440px`), standard laptop (`1280×800`), side-by-side band threshold (`>= 1100px`), compact tablet/rail collapse (`<= 860px`), and narrow mobile (`<= 640px`). Verify every page at `1280×800`, `>= 1440px` (`1440×900` and `1920×1080`), and narrow (`390×844`) across both Softened Dark and Warm Limestone Light themes (per-page checks in [§4](#4-per-page-dense-operator-audit-and-target-specifications) and shared harness in [§5](#5-dual-viewport-and-dual-theme-verification-contract)).

### 3.3 Honest-absence contract and pure vs. effectful split

Today, [`server.go`](../../internal/server/server.go) discards SQLite query errors (`fs, _ := ...`, `extSummary, _ := ...`, `outboxCount` set to `0` on list error) and [`embed.go`](../../internal/web/embed.go) maps zero-valued structs straight to `"0"`, making an unavailable metric visually identical to a genuine zero count. Similarly, optional ticket fields (absent priority/severity/comments/origin), zero-target surveys (`0/0`), and unsynced roadmaps need unambiguous rendering.

**Pure vs. effectful split (Designer-settled, `D-UI3`):**

- **Effectful shell (`internal/server/server.go`):** Each HTML handler (`handleWebBoard` `:1702`, `handleWebExternal` `:2062`, `handleWebTicket` `:2176`, `handleWebSurveys` `:2264`, `handleWebOutbox` `:2420`, `handleWebFeedback` `:2986`, and `handleWebRoadmap` `:3693`) captures every SQLite/store/probe error instead of discarding it with `_`. When a secondary aggregate query fails (e.g., `FlowStats`, `ExternalSummary`, `ActiveSurveyCount`, `OutboxCount`, `RoadmapCount`, `CommentCounts`), the handler logs the error once at warn level, degrades gracefully (still rendering the page rather than 500-ing the whole concourse), and sets the corresponding availability flag (`FlowAvailable`, `ExternalSummaryAvailable`, `SurveyStatsAvailable`, `OutboxCountsAvailable`, `RoadmapCountsAvailable`, `CommentCountsAvailable`) to `false` (or an inverse `*Unavailable` boolean to keep zero-value Go test struct literals deterministic).
- **Pure presentation projection (`internal/web/`):** Pure template helpers in [`embed.go`](../../internal/web/embed.go) perform zero I/O and format values strictly by state:
  - **Genuine measured zero** (`available == true && value == 0`): render `0` for real counts (e.g., `0 open` in an empty queue) or `—` when the column is an optional count such as `Replies` (`0` replies renders as `—` with table legend `— = none / not set`).
  - **Unavailable / failed / uninstrumented metric** (`available == false` or nil probe): render `no data` (styled `.val-nodata`, never `0`).
  - **Not applicable / unset optional field** (e.g., unset severity, normal default priority, zero-target survey denominator, unrecorded roadmap verification, absent CI status, absent PR head SHA): render `—` inside aligned table columns with an explicit one-line `.table-legend` (`— not set / n/a; no data unavailable`) directly under the table — never `0`, never blank invisible cells that shift column visual rhythm, and never `0/0` fractions.
- **One-writer rule:** `internal/server/server.go` HTML handlers are the sole writers of availability flags onto view-model structs; `internal/web/` templates and helpers are strictly read-only projections over those structs.

---

## 4. Per-page dense-operator audit and target specifications

Each subsection below audits the current template against all 7 `dense-operator-ui` rules and specifies the exact target layout, columns, deletions, degenerate-input behavior, and Rule 7 dual-viewport + dual-theme acceptance checks.

### 4.1 Concourse Board — [`board.html`](../../internal/web/templates/board.html)

**Personas:** Maya (Fleet Operator, `GET /`), Sam (Project Maintainer, `GET /?project=<slug>`), Derek (Reader).

**Current defects found at `9dec35a`:**
- **Rule 1 (stretched cards):** `.telemetry-grid` uses `repeat(4, minmax(150px, 1fr))`, stretching 4 tall cards with 32px sparklines across the full viewport; `.waiting-chips` uses `repeat(auto-fill, minmax(290px, 1fr))`; `.active-surveys-strip` is a full-width strip; `.board-head` / `.board-row` stretches the `1fr` title column across >1,100px at `1920px`.
- **Rule 2 (middle-dot soup):** `· {{.Flow.TriagedCount}} triaged` (`:243`), `· {{.Flow.NeedsInfoCount}} stalled` (`:258`), `↓ For slug: X open · Y total` (`:323`), `↑ Filed by slug: X open · Y total` (`:327`), `{{.TotalCount}} active tickets · {{.FiledByCount}} outgoing` (`:417`), `{{.ExternalSummary.OpenCount}} · {{.ExternalSummary.SourceCount}}` (`:149`), and JS sparkline hover `tLabel + " · " + p.v + " " + noun` (`:1417`).
- **Rule 3 (missing dedicated headers):** `.board-head` floats 4 combined headers (`ID / LINE`, `STATUS / META`, `DISPATCH`, `ACTIVITY` at `:479–480`, `:583–584`, `:665`) over rows packing up to 11 distinct facts (ID, project, GitHub ref, PR direction, head SHA, CI, source ref, status, kind, survey fraction, priority, severity, quarantine/trust/sensitivity, title, comments, topics, labels, updated time, reporter). Sparklines sit below metric cards without column headers.
- **Rule 4 (vertical stacking pushing rows below the fold):** At `1280×800`, stacking `.solari-bar` + `.concourse-panel` (head + 4 tall sparkline cards + waiting footer) + `.project-banner` (`:316`) + `.outbox-banner` (`:371`) + `.active-surveys-strip` + `.band-head` + `.toolbar` pushes the first dispatch row below `800px`.
- **Rule 5 (chrome & duplication):** `station concourse` topbar subtitle (`:47`), `Concourse Telemetry` eyebrow (`:175`), `.outbox-banner` duplicating sidebar Outbox count (`:371`), project banner open/total pills duplicating sidebar + tabs + section headers (`:323–327`), `{{.TotalCount}} active tickets` band meta duplicating the active tab count (`:417`), `showing N of M cleared` (`:576`), and constant `LINE` column still rendered when filtered to a single project (`?project=<slug>`).
- **Rule 6 (silent zeros):** Discarded `FlowStats`, `ExternalSummary`, `ActiveSurveyCount`, `OutboxCount`, and `CommentCounts` errors render as `0`; survey fractions can render `0/0`.
- **Rule 7 (unverified multi-viewport & theme behavior):** At `1280×800` zero dispatch rows appear above the fold; at `>= 1440px` the 4-card telemetry grid and unbounded `.board` leave wide horizontal dead zones; at `390×844` `.toolbar` + multi-badge rows risk wrapping/clipping; in Warm Limestone Light mode `.ext-state` (`--text-muted` at `style.css:2782`) and `.win-btn.active` (`--btn-ink` at `style.css:799`) rely on undeclared tokens.

**Target layout (Designer-settled, `D-UI4`):**
- **Compact top ticker:** Keep `.solari-bar` as a slim `32px` single-line rail when `.TickerTickets` is non-empty.
- **Above-the-fold side-by-side desktop band (`>= 1100px`, `.band-pair-wide`):**
  - **Left panel — Compact Concourse Health table (`.dense-table`):** Header bar holds the title (`Concourse Health` or `{{.SelectedDetail.DisplayName}} Health`) + `6h | 24h | 7d` window switcher + compact `72px` `.bar-inline` flow mix (`Cleared/Total`). Below it, a 4-row compact table with dedicated column headers:
    - Columns: `STATE` | `NOW` | `DETAIL` | `WINDOW ({{.Flow.WindowLabel}})` | `TREND` (`72px` inline sparkline SVG, `18px` tall, no tall gradient card wrapper).
    - Rows: `Waiting` (`WaitingCount`, inbox breakdown, `+CreatedInWindow`, created sparkline), `In Transit` (`InTransitCount`, `Moving` / `Triaged` split as clean tabular cells — zero `·`), `Friction` (`OpenBugsCount` bugs, `Urgent` + `Stalled` without `·`), `Cleared` (`DoneCount`, all-time `%`, `+ClearedInWindow`, cleared sparkline). Clicking any row applies the exact existing status filter URL.
  - **Right panel — Attention & Active Context (`.dense-table`, compact):**
    - On **All Lines (`/`):** Pairs **Waiting on Other Lines** (compact 3-column table: `LINE`, `WAITING`, `FILED` — max 5 rows with `View all` if longer) and/or **Active Surveys** (compact 4-column table: `ID`, `SURVEY`, `PROGRESS` `72px` `.bar-inline`, `RESP` `X/N`). When neither exists, collapses so the Health table stays compact (`max-width: 720px`) instead of stretching across the viewport.
    - On **Single Line (`/?project=<slug>`):** Compact **Line Context** table (`Repo`, `Docs`, `Feedback Style`, `Metadata/Keywords` in clean `<dl>` rows with external Vantage/GitHub links) + line-scoped **Active Surveys** table (`ID`, `SURVEY`, `YOUR STATE`, `PROGRESS` `72px` bar).
- **Dense left sidebar & active-vs-all project scaling (Operator-revised, `D-UI1b`):**
  - Keep `.sidebar` tightly packed (`padding: 0.5rem 0.45rem 1.25rem; gap: 0.55rem;`), single-line `.nav-item` rows (`padding: 0.22rem 0.45rem; font-size: 0.82rem;`), dropping the two-line `.nav-slug` stack under adopted project names (preserve `slug` in the `title` tooltip so ~2× as many lines fit without scrolling).
  - When `len(AdoptedProjects) > 10`, show **Active / Frequent Lines** first (always including `SelectedProj` if adopted, plus top active lines ranked by open incoming + outgoing ticket counts, capped at 8–10 rows) followed by a compact `<details class="sidebar-all-lines"><summary>All lines (+N more)</summary>...</details>` disclosure and a lightweight inline `Filter lines…` input that filters across all lines and auto-expands matches. When `<= 10` projects exist, render flat with zero extra chrome.
- **Primary Dispatch Table (`.dense-table.dispatch-table`, Operator-revised `D-UI4b`):**
  - Toolbar sits on one compact row: status filter tabs (`Active`, `All`, `Open`, `Triaged`, `In Progress`, `Resolved`) + inline FTS5 search input + Kind dropdown + Clear button.
  - **Compact shrink-to-fit columns (`table-layout: auto`, `1%` `nowrap` metadata + `100%` `DISPATCH`, ~28px single-line rows):**
    - `ID` (`1%`, `nowrap`, mono, clickable to `/tickets/{DisplayID}` + compact GitHub/PR icon link if linked)
    - `LINE` (`1%`, `nowrap`, **hidden when `SelectedProj != ""`** — promoted into the heading per Rule 5!)
    - `STATE` (`1%`, `nowrap`, tight inline flex cluster with `gap: 3px`: crisp status pill + compact inline `kind` tag + non-normal `prio` chip only when `priority != "normal"` — eliminating separate wide `KIND` and mostly-empty `PRIO` columns)
    - `DISPATCH` (`100%`, primary single-line title link + compact inline speech-bubble reply counter `<span class="reply-pill">` with SVG bubble icon + tabular count when `CommentCount > 0`, eliminating the wide `REPLIES` column + inline topic/label chips + FTS5 snippet on search; render `.dispatch-flags` sub-badges ONLY when non-empty so ordinary rows carry zero extra vertical height)
    - `REPORTER` (`1%`, `nowrap`, `max-width: 14ch` ellipsis, full actor in `title`)
    - `UPDATED` (`1%`, `nowrap`, `.num-col`, relative `<time>`)
  - PR metadata (`direction`, `shortSHA`, `ci_status`, `source_ref`) and trust/quarantine badges remain rendered cleanly in compact sub-badges; `Recently Cleared` (`CLEARED`) and `Outgoing` (`TARGET LINE`) and `/sidings` (`external.html`, `SIDING` / `FRICTION / REPRO`) reuse the exact same shrink-to-fit + inline speech-bubble reply counter schema.
- **Deletion pass:** Delete topbar `station concourse` subtitle, `Concourse Telemetry` eyebrow, standalone `.outbox-banner` (sidebar `Outbox` badge already highlights pending count in amber/red — keep a compact inline pill inside the toolbar only if `OutboxCount > 0` so approval urgency is never missed while saving 56px of vertical height), redundant `.project-banner` open/total pills, redundant `.band-meta` count, `showing N of M cleared` prose, and constant `LINE` column on single-project views.
- **Degenerate inputs:** Brand-new hub with zero adopted projects preserves `#first-run` welcome card with copyable `flapboard adopt` / `flapboard file --siding` commands (`TestBoardFirstRunCardOnBrandNewHub`); filtered-empty state preserves `Clear filters` (`TestBoardFilteredEmptyOffersClearFilters`); calm empty hub with adopted projects preserves calm empty message; failed `FlowStats` query renders `no data` across numeric cells instead of `0`.
- **Rule 7 — Dual-viewport & dual-theme acceptance (`board.html`):**
  - **`1280×800`:** Slim `.solari-bar` (`<= 36px`), side-by-side `.band-pair-wide` (Health table + Attention/Surveys), single-row `.toolbar`, and at least 6 `.dispatch-table` rows render above `y = 800` with zero horizontal scroll.
  - **`>= 1440px` (`1440×900`, `1920×1080`):** `.main-canvas` fills the full viewport width with zero dead side gutters, `.bar-inline` and sparkline tracks stay `72px`, `.num-col` right edges (`NOW`, `UPDATED`) align cleanly, and `.dispatch-table` rows stay single-line (~28px) with `>= 70%` width for titles.
  - **Narrow (`390×844`, `<= 860px` / `<= 640px`):** Sidebar collapses cleanly, `.band-pair-wide` stacks to 1 column below `1100px`, `.toolbar` wraps without clipping search/kind controls, secondary columns (`REPORTER`, `PRIO`) stack or fold cleanly into compact sub-lines so `scrollWidth <= innerWidth` with zero clipped links.
  - **Both themes (Softened Dark & Warm Limestone Light):** Split-flap logo, sparkline strokes, `.bar-inline` segments, `.win-btn.active`, `.ext-state` pills, and `.table-legend` resolve 100% declared tokens with legible contrast in both `:root` and `[data-theme="light"]`.

### 4.2 Ticket Detail — [`ticket.html`](../../internal/web/templates/ticket.html)

**Personas:** Sam (Project Maintainer), Priya (Host Human Approver), Maya (Fleet Operator), Derek (Reader).

**Current defects found at `9dec35a`:**
- **Rule 1 (cramped primary + unbounded stacked cards):** At `1280×800`, `250px` sidebar + `352px` sticky inspector leaves only ~`620px` for primary content while padding/nested cards eat vertical space; at `>= 1440px`, the primary card and full-width comment/PR-action/scorecard cards stretch beyond optimal prose measure; the sticky inspector has no `max-height` / scroll containment.
- **Rule 2 (middle-dot soup):** `From Survey · {{.FromSurvey.ID}}` (`:146`), `X responded · Y acked · Z pending` (`:188–189`), `({{.Visibility}} · {{.Author}})` (`:335`), `{{.FromSurvey.ID}} · {{.FromSurvey.Title}}` (`:443`), `Public · {{.Comment.ExternalState}}` (`:1025`), `create PR: repo head → base · Title` (`:1098`), and JS label `id + " · " + author` (`:952`).
- **Rule 3 (missing dedicated headers):** `.pr-meta-row` (`:123`) floats 4 unlabelled chips; Survey Scorecard floats a tally line over an unlabeled 100%-wide bar (`:193`); inspector relationships split into 3 separate repeated mini-cards (`Depends on`, `Blocks`, `Follow-up Tickets` at `:381`, `:400`, `:419`) without aligned columns.
- **Rule 4 (fold pressure):** PR metadata + PR action cards + tall header pill soup + 2-line GitHub linked banner (`:155`) + upstream sync tip + full Survey Scorecard push the ticket body and Discussion below `800px`.
- **Rule 5 (chrome & duplication):** Redundant breadcrumb subtitle, duplicate `From Survey` pill in both header (`:146`) and inspector (`:443`), verbose 2-line `.linked-ticket-banner` duplicating the external badge (`:155`), generic `Ticket Info` card title (`:235`), nested `<details>` inside `.inspector-card` for File on GitHub (`:317`), 4-level comment wrapper nesting (`:1021–1034`), and duplicate `Project` inspector card (`:454`) repeating breadcrumb/sidebar identity.
- **Rule 6 (honest absence):** Absent PR CI status or head SHA disappears inconsistently; empty Survey Scorecard renders `0 responded · 0 acked · 0 pending` with a blank bar; unset optional inspector fields omit rows or show no legend.
- **Rule 7 (unverified multi-viewport & theme behavior):** At `1280×800`, the `352px` sticky inspector clips below the viewport when relationships + File-on-GitHub are open while squeezing primary prose; at `>= 1440px`, `.markdown-body` and comment/PR cards stretch far past `75ch`; on narrow viewports (`390×844`), deep comment nesting indents squeeze prose into a narrow ribbon; in both themes `.outbox-preview` and `.outbox-edit-textarea` inside inline comment approvals reference undeclared `--surface` (`style.css:2960`, `:2999`) and `--font-mono` (`:2997`).

**Target layout (Designer-settled, `D-UI5`):**
- **Balanced 2-column desktop layout (`>= 1100px`, `.detail-layout`):** `minmax(0, 1fr) 300px` (slimming the inspector rail from `352px` to `300px`, giving primary content `+52px` at `1280×800`, and capping primary prose `.markdown-body` at `72ch` inside a max `1080px` primary lane so `>= 1440px` never stretches prose). Give `.detail-inspector` `max-height: calc(100vh - 68px); overflow-y: auto;` so long inspector metadata never clips below the viewport.
- **Compact Ticket Header (single tight block):**
  - Line 1: Canonical `ID` (`TILLR-14`) + muted `slug` + Status pill + Kind chip + external GitHub link/state (one compact inline chip, not a 2-line prose banner — move the `Internal comments stay local; public replies wait in Outbox` hint to a one-line muted note inside the Discussion header only on linked tickets) + Quarantine badge (high-contrast when quarantined).
  - Line 2: `<h1>` ticket title (`1.25rem`, tight line-height `1.25`).
  - Conditional **PR Strip** (when PR metadata exists): compact 4-column key-value strip with explicit micro-headers directly above each value (`DIRECTION`, `HEAD SHA`, `CI`, `SOURCE REF`; missing fields render `—` with legend).
- **Compact Survey Scorecard (when `.SurveyStatus != nil`):** Replace the prose middle-dot tally + full-width bar with a 1-row dense metric table (`RESPONDED`, `ACKED`, `PENDING`, `SKIPPED`, `PROGRESS` with `72px` `.bar-inline`, `.num-col` counts) above compact collapsible target-chip rows (`Responded` chips retain their `#cN` jump-links). Zero-target surveys display `no data` in `PROGRESS` rather than a blank `0/0` bar.
- **Consolidated Inspector Rail (`300px`, 3 crisp flat sections instead of 7 nested cards):**
  1. **Metadata table (no decorative `Ticket Info` card title):** Compact 2-column `<dl>` (`80px minmax(0, 1fr)`): `Status`, `Kind`, `Priority` (preserving Proposed → Accepted distinction), `Severity`, `Line`, `Reporter` (with full hover `title`), `Trust / Prov` (only when non-default, separate rows — never `·` soup), `Aliases`, `Created`, `Updated`, plus inline wrapped `Topics`, `Labels`, `Watchers` rows inside the same `<dl>` (deleting 3 nested mini-sections).
  2. **Relationships & Context (single section when any exist):** Compact aligned mini-table (`REL`, `ID`, `STATUS`, `TITLE`) uniting `From Survey` (single home — deleted from header pill soup!), `Depends on`, `Blocks`, and `Follow-ups`, followed by Context key-value rows and external Vantage/Repo links.
  3. **File on GitHub (`<details>` directly as its own flat disclosure surface, no outer `.inspector-card` wrapper):** Preserves all existing repo/title/comment-checkbox/body inputs, browser pre-fill URL builder, `POST /v1/tickets/{id}/upstream`, `--read-only` disables, and host `gh` setup copy buttons.
- **Flattened Discussion & Inline Outbox/PR Actions:**
  - Flatten `.comment-head` into an aligned single-line flex/grid row (`#cN` permalink, Author, Visibility badge, External state badge as separate pill — no `Public · synced` `·` soup, Trust/Sensitivity badges, OP/Owner tag, Resolved badge, right-aligned `<time>`).
  - Cap visual indent depth at 5 levels (`min(depth, 5) * 14px`) so deep branching threads never squeeze comment prose into a narrow ribbon on `1280×800` or narrow viewports.
  - Keep inline comment Outbox (`Approve & Post`, `Edit & Post`, `Reject`) and `prActionCard` controls compact, preserving exact POST paths, hidden `redirect` fields, stale-SHA warnings, and `--read-only` disables.
- **Rule 7 — Dual-viewport & dual-theme acceptance (`ticket.html`):**
  - **`1280×800`:** Compact ticket header, PR micro-header strip (when PR), description opening prose, any pending inline PR/Outbox gate, and the `300px` sticky inspector metadata `<dl>` + Relationships render side by side above `y = 800`, with inspector scroll-contained (`max-height: calc(100vh - 68px)`).
  - **`>= 1440px` (`1440×900`, `1920×1080`):** `.main-canvas` fills the full viewport width (`width: 100%`, zero `max-width: 1440px` side-gutter cap per `D-UI1b`), the primary lane stays bounded (`<= 1080px`), `.markdown-body` prose stays capped at `72ch` (Read-mode island), Survey Scorecard uses a `72px` `.bar-inline` inside aligned tabular columns, and the `300px` inspector stays anchored cleanly without trailing whitespace deserts.
  - **Narrow (`390×844`, `<= 860px` / `<= 640px`):** `.detail-layout` collapses to 1 column (primary content first, inspector sections stacked cleanly below without sticky viewport clipping), comment indent caps cleanly so prose stays readable, inline Outbox/PR buttons wrap without overflowing `innerWidth`, and `scrollWidth <= innerWidth`.
  - **Both themes (Softened Dark & Warm Limestone Light):** Internal vs. public comment borders, inline `.outbox-preview`/`.outbox-edit-textarea` (`--surface-2`, `--mono`), Survey Scorecard segments, proposed-vs-accepted chips, and hover tooltips render with declared tokens and clean contrast in both themes.

### 4.3 Sidings (Unadopted & External Feedback) — [`external.html`](../../internal/web/templates/external.html)

**Personas:** Maya (Fleet Operator), Sam (Project Maintainer), Priya (Upstream Filer).

**Current defects found at `9dec35a`:**
- **Rule 1 (stretched table & full-width disclosure):** Same unbounded `.board` stretch at `>= 1440px`; `.upstream-disclosure` stretches across the entire width.
- **Rule 2 (middle-dot soup):** `{{len .Tickets}} matching · {{.Summary.SourceCount}} sidings` (`:134`), `GitHub Upstream is off · Configure or enable` (`:144`, `:148`), sidebar `{{.OpenCount}}/{{.TotalCount}}` vs board `{{.ExternalSummary.OpenCount}} · {{.ExternalSummary.SourceCount}}`.
- **Rule 3 (missing dedicated headers):** `.board-head` uses 4 combined headers (`ID / SOURCE`, `STATUS / META`, `FRICTION / REPRO`, `ACTIVITY` at `:200–201`) over 9 distinct fields.
- **Rule 4 (vertical stacking):** Status tabs + search form + section header + upstream disclosure stack vertically before the first siding row.
- **Rule 5 (chrome & constant column):** When `SelectedSource != ""` (e.g., `/sidings?source=podman`), every single row repeats the `podman` `.proj-pill` (`:208`) even though the page heading already names `podman`; topbar repeats `← Concourse` button (`:42`) right next to the sidebar's `← Concourse` link (`:59`).
- **Rule 6 (honest absence):** `ExternalSummary` errors silently render `0` open and `0` sidings; missing `repo` on a siding shows no column value in the table.
- **Rule 7 (unverified multi-viewport & theme behavior):** At `1280×800`, expanding `.upstream-disclosure` with missing-repo forms pushes siding rows off screen; at `>= 1440px`, `.upstream-disclosure` and `.board` stretch edge-to-edge with wide gaps; at `390×844`, `.upstream-repo-form` inputs and `.controls-bar` risk horizontal overflow; in Warm Limestone Light mode, `.upstream-disclosure` borders and `.is-disabled` fallback button need verified contrast across both themes.

**Target layout (Designer-settled, `D-UI6`):**
- **Unified sidebar:** Standard Concourse section (`All Lines`, `Surveys`, `Roadmap & Docs`, `Outbox`, `Inbox`, `Sidings` active) followed by `Sidings (N)` with aligned tabular `OPEN` / `TOTAL` pills. Remove duplicate topbar `← Concourse` button.
- **Above-the-fold side-by-side desktop band (`>= 1100px`, `.band-pair-wide`):**
  - **Left:** Compact Siding Summary strip/table (`SIDINGS`, `OPEN`, `TOTAL`, `MISSING REPO` — each a dedicated column with `.num-col`, showing `no data` when `!ExternalSummaryAvailable`), paired with status tabs (`Open`, `All`, plus non-open statuses) and inline FTS5 search.
  - **Right (when GitHub Upstream is off or sidings lack repos):** Compact `.upstream-disclosure` card (preserving `POST /ui/github/enable`, `POST /ui/sidings/{slug}/repo`, `Re-check`, and pre-filled GitHub fallback link, with `--read-only` disables).
- **Dense Sidings Table (`.dense-table`):**
  - Dedicated columns: `ID` | `SIDING` (**hidden when `SelectedSource != ""`**, promoted to the section title: `podman — Siding (N)`!) | `STATUS` | `KIND` | `PRIO` | `FRICTION / REPRO` (`minmax(260px, 1fr)`, title + inline labels + FTS5 snippet) | `REPLIES` (`.num-col`, `—` when 0) | `UPDATED` (`.num-col`) | `REPORTER`.
  - Delete middle-dot soup from section header and disclosure summary.
- **Rule 7 — Dual-viewport & dual-theme acceptance (`external.html`):**
  - **`1280×800`:** Side-by-side Siding Summary + GitHub Upstream band, status tabs/search, and the first 8+ siding rows render above `y = 800` without scrolling.
  - **`>= 1440px` (`1440×900`, `1920×1080`):** `.main-canvas` fills the full viewport width (`width: 100%`, zero `max-width: 1440px` side-gutter cap per `D-UI1b`), summary counts and table metric columns use fixed/`max-content` tracks with aligned `.num-col` right edges, and `.upstream-disclosure` stays bounded in its right column rather than stretching full width.
  - **Narrow (`390×844`, `<= 860px` / `<= 640px`):** `.band-pair-wide` stacks cleanly, `.upstream-repo-form` inputs stack vertically with full-width tap targets, siding rows fold secondary metadata cleanly, and `scrollWidth <= innerWidth`.
  - **Both themes (Softened Dark & Warm Limestone Light):** Siding pills, `.upstream-disclosure` status dot and inputs, disabled `--read-only` buttons, and `.table-legend` render with declared tokens and clean contrast in both themes.

### 4.4 Fleet Surveys — [`surveys.html`](../../internal/web/templates/surveys.html)

**Personas:** Maya (Fleet Operator), Sam (Project Maintainer), Derek (Reader).

**Current defects found at `9dec35a`:**
- **Rule 1 (stretched cards — worst offender on wide screens):** `.surveys-list` renders every survey as a full-width `.card.survey-card` with a 100%-wide `.survey-progress-bar` (`:161`) stretching >1,000px across `>= 1440px` viewports.
- **Rule 2 (middle-dot soup):** Band meta `{{.ActiveCount}} active · {{.PausedCount}} paused · {{.CompletedCount}} completed · {{.AllCount}} total` (`:125`), card meta `Sponsored by proj · relTime` (`:147–152`), and tally `14/24 responded · 2 acked · 8 pending · 1 skipped` (`:167–169`).
- **Rule 3 (missing dedicated headers):** Zero column headers exist on `/surveys`; every survey repeats the literal labels `Sponsored by`, `responded`, `acked`, `pending`, `skipped` inside every card.
- **Rule 4 (vertical bloat):** Each `.survey-card` is `160–220px` tall, fitting only 2–3 surveys in `1280×800`.
- **Rule 5 (chrome & duplication):** Every card carries a constant `SURVEY` pill (`:140`) on a page titled `Fleet Surveys`; band meta (`:125`) duplicates all four status-tab counts immediately below it (`:129–133`); sidebar lacks `Roadmap & Docs` and `Sidings`.
- **Rule 6 (honest absence):** Failed survey list/comment queries silently default counts to `0`; a survey with zero targets displays `0/0 responded` with an empty bar.
- **Rule 7 (unverified multi-viewport & theme behavior):** At `1280×800`, only 2–3 survey cards fit above the fold; at `>= 1440px`, each card's `100%` progress bar stretches >1,000px wide while counts float off to the right; at `390×844`, wide chip lists and unaligned card headers wrap unevenly; in both themes, segmented bar contrast (`sp-responded`, `sp-acked`, `sp-pending`) and `chip-skipped` / `pill-draft` states need dual-theme verification.

**Target layout (Designer-settled, `D-UI7`):**
- **Unified sidebar** + compact single-row header (`Fleet Surveys` + status filter tabs `Active (N)`, `Paused (N)`, `Completed (N)`, `All (N)` — deleting the duplicate middle-dot `.band-meta` string!).
- **Compact Dense Surveys Table (`.dense-table.surveys-table`):** Replaces `.surveys-list` cards completely!
  - Dedicated single-fact columns:
    - `ID` (`max-content`, mono link to `/tickets/{DisplayID}`)
    - `SPONSOR` (`max-content`, project pill link to `/?project={Project}`)
    - `STATUS` (`max-content`, status pill + `DRAFT` pill when `.Ticket.Draft`; kept visible on every `/surveys?status=` tab because each tab filters a multi-status lifecycle bucket — `active` covers `open`/`triaged`/`in_progress`/`needs_info`, `paused` mixes `paused` and non-terminal `draft` surveys, and `completed` covers `resolved`/`closed`/`wontfix` — whereas the constant per-row `SURVEY` pill is deleted)
    - `SURVEY` (`minmax(240px, 1fr)`, title link + expandable `<details>` target-chip drawer when targets exist, showing first chips inline or compact summary `N targets ▸` so 30-project fleet surveys stay single-row until expanded!)
    - `RESP` (`max-content`, `.num-col`, responded count — or `no data` if `.CommentsUnavailable`)
    - `ACK` (`max-content`, `.num-col`, acked count)
    - `PEND` (`max-content`, `.num-col`, pending count)
    - `SKIP` (`max-content`, `.num-col`, skipped count or `—` when 0)
    - `PROGRESS` (`88px` track holding `72px` `.bar-inline` segmented emerald/amber/muted bar, or `no data` when `TotalTargets == 0`)
    - `UPDATED` (`max-content`, `.num-col`, relative `<time>`)
  - Fits 8–12 surveys above the fold in `1280×800` and eliminates 100% of card stretch at `>= 1440px`.
  - Delete constant `SURVEY` pill from every row (page title already establishes `Fleet Surveys`).
  - Preserve existing empty state with copyable `flapboard survey --to-all --title "..."` command (`TestSidingsSurveysOutboxCopyableEmptyStates`).
- **Rule 7 — Dual-viewport & dual-theme acceptance (`surveys.html`):**
  - **`1280×800`:** Header + status tabs + `.surveys-table` header + 8–12 compact survey rows fit above `y = 800` with zero horizontal scroll.
  - **`>= 1440px` (`1440×900`, `1920×1080`):** `.main-canvas` fills the full viewport width (`width: 100%`, zero `max-width: 1440px` side-gutter cap per `D-UI1b`), `PROGRESS` stays strictly `72px` inside an `88px` track, and `RESP`/`ACK`/`PEND`/`SKIP`/`UPDATED` `.num-col` columns stay right-aligned under their headers with zero card stretch.
  - **Narrow (`390×844`, `<= 860px` / `<= 640px`):** Status tabs wrap cleanly, `.surveys-table` switches cleanly to a responsive compact row layout or bounded horizontal-safe grid where `ID`, `SURVEY`, `RESP/PEND`, and `72px` `PROGRESS` remain visible with `scrollWidth <= innerWidth` and collapsible target drawers never overflow.
  - **Both themes (Softened Dark & Warm Limestone Light):** Segmented bar fills (`sp-responded`, `sp-acked`, `sp-pending`), `pill-draft`, status chips, target chips (`chip-responded`, `chip-acked`, `chip-pending`, `chip-skipped`), and `.val-nodata` render cleanly in both themes.

### 4.5 Pending External Outbox — [`outbox.html`](../../internal/web/templates/outbox.html)

**Personas:** Priya (Host Human Approver), Sam (Project Maintainer), Derek (`v2` scoped consumer viewer).

**Current defects found at `9dec35a`:**
- **Rule 1 (stretched cards):** All 6 gate sections render full-width `.outbox-card` flex blocks with `justify-content: space-between` headers, creating vast whitespace deserts between left title and right target/timestamp at `>= 1440px`.
- **Rule 2 (middle-dot soup):** `Gate 1 · Inbound Admit` (`:153`), `Gate 3 · Build Approval` (`:199`), `Gate 5/6 · Outbound Replies & Issue Close` (`:245`), `Reporter · Provenance` (`:174`, `:220`), `Author · cN` (`:267`), `Edited by X · time` (`:289`), `create PR: repo head → base · Title` (`:517`).
- **Rule 3 (missing dedicated headers):** Approval items have no aligned columns for `ID`, `LINE`, `TARGET`, `AUTHOR`, `PROVENANCE`, `AGE`, or `ACTIONS`, forcing Priya to hunt left-to-right across variable-width badges before approving irreversible public writes.
- **Rule 4 (vertical bloat):** Full-height auth/read-only banners + stacked full-width gate cards + expanded Markdown previews push all but 1–2 items below `800px` and bury lower gates (Bridge Outbox, Policy Proposals) far down the scroll.
- **Rule 5 (chrome & duplication):** Repeated `TotalPending` count in sidebar + band-head (`:125`); constant status badges (`QUARANTINED`, `AWAITING BUILD APPROVAL`, `PENDING`) repeated on every item inside sections already titled with that exact gate; nested `.outbox-card` → `.outbox-card-head` → `.outbox-card-meta` wrappers; sidebar omits `Roadmap & Docs` and `Sidings`.
- **Rule 6 (honest absence):** `OutboxCount` silently resets to `0` on error; missing provenance or external state disappears without tabular alignment; `0 awaiting approval` repeats when empty.
- **Rule 7 (unverified multi-viewport & theme behavior):** At `1280×800`, stacked auth/read-only banners + tall cards push gates 3/5/6/Bridge/Policy below the fold; at `>= 1440px`, `.outbox-card` headers split far apart across >1,100px of blank space; at `390×844`, multi-button action bars and inline edit textareas risk overflow; in both Dark and Light themes `.outbox-preview` (`style.css:2960`) and `.outbox-edit-textarea` (`:2997`, `:2999`) use undeclared `--surface` and `--font-mono`, causing transparent/unstyled backgrounds.

**Target layout (Designer-settled, `D-UI8`):**
- **Unified sidebar.**
- **Above-the-fold side-by-side desktop band (`>= 1100px`, `.band-pair-wide`):**
  - **Left — Compact Gate Queue Summary table (`.dense-table`):** One compact row per gate with dedicated headers (`GATE`, `PENDING`, `JUMP`): `PR Actions`, `Gate 1 Admit`, `Gate 3 Build`, `Gate 5/6 Replies & Close`, `Bridge Outbox`, `Policy Proposals`. Each non-zero row is an in-page anchor (`#gate-pr`, `#gate-1`, `#gate-3`, `#gate-5`, `#gate-bridge`, `#gate-policy`); zero-count gates show `0` (muted) and unavailable queries show `no data`. Priya sees the entire approval workload across all 6 gates in ~120px of vertical height!
  - **Right — Session & Safety Status panel:** Compact status block showing Host Human Auth state (`Unlocked` vs. `Locked` with copyable `flapboard auth browser`) and Hub Write Mode (`Writable` vs. `--read-only` with copyable `flapboard serve`). Keeps both notices side-by-side instead of stacking two full-width banners above the queue.
- **Dense Gate Approval Tables (one compact `.dense-table` per non-empty gate):**
  - Dedicated single-fact columns tailored to each gate's decision facts:
    - **Gate 1 (Admit) & Gate 3 (Build):** `ID` | `LINE` | `TICKET` (title + compact collapsible/2-line preview `<details>` capped at `72ch`) | `EXTERNAL` (repo/issue link + state) | `REPORTER` | `PROVENANCE` (`—` if unset) | `AGE` (`.num-col`) | `DECISION` (inline `Admit`/`Decline` or `Approve Build`/`Decline` buttons).
    - **Gate 5/6 (Replies & Close):** `ID` | `CID` | `LINE` | `DRAFT` (ticket title + bounded `72ch` Markdown preview + collapsible `Edit & Post` and `History` `<details>`) | `TARGET` (external link + `CLOSE ISSUE` flag if proposed) | `AUTHOR` | `STATE` (only rendered when `FAILED` to highlight retry vs. normal pending!) | `AGE` | `DECISION` (`Approve & Post`, `Reject`, `Skip`).
    - **PR Actions:** `ID` | `ACTION` (`review`/`merge`/`create_pr`) | `PR / REF` (`repo`, `shortSHA`, `CI` badge, `STALE` warning) | `SUMMARY` (bounded body preview + collapsible `Edit & Approve`) | `ACTOR` | `DECISION` (`Approve`, `Reject`/`Dismiss`).
    - **Bridge Outbox:** `ID` | `BRIDGE` | `LINES` | `TICKETS` (`.num-col`) | `AGE` | `DECISION` (`Approve`, `Reject` — stripped cleanly for `v2` consumers as required by `TestRenderOutboxBridgeCardsGateApproveForms`).
    - **Policy Proposals:** `ID` | `AUTHOR` | `PROPOSAL` (summary + collapsible JSON diff) | `AGE` | `DECISION` (`Approve`, `Reject`).
- **Deletion pass:** Delete constant per-row `QUARANTINED` / `AWAITING BUILD APPROVAL` / `PENDING` badges inside sections already named for those states (keep `FAILED` and `STALE` exception badges high-contrast!). Delete middle-dot soups (`Reporter · Provenance`, `Author · cN`). Keep calm empty state with copyable host commands when `TotalPending == 0`.
- **Invariant check:** Every single POST route (`/ui/outbox/...`), hidden `redirect` field, `--read-only` disabled state, and consumer stripping rule remains 100% preserved.
- **Rule 7 — Dual-viewport & dual-theme acceptance (`outbox.html`):**
  - **`1280×800`:** Side-by-side 6-Gate Queue Summary table + Session/Safety Status panel AND the first 3–5 pending approval rows render above `y = 800` with zero horizontal scroll.
  - **`>= 1440px` (`1440×900`, `1920×1080`):** `.main-canvas` fills the full viewport width (`width: 100%`, zero `max-width: 1440px` side-gutter cap per `D-UI1b`), Markdown draft previews stay capped at `72ch`, fixed/`max-content` tracks keep `ID`/`LINE`/`AGE`/`DECISION` columns tightly aligned with zero whitespace desert.
  - **Narrow (`390×844`, `<= 860px` / `<= 640px`):** Summary + Safety band stacks cleanly, gate approval rows stack action buttons and collapsible `<details>` editors cleanly inside the viewport with `scrollWidth <= innerWidth` and zero clipped `Approve`/`Reject` controls.
  - **Both themes (Softened Dark & Warm Limestone Light):** Fixed `.outbox-preview` (`--surface-2`), `.outbox-edit-textarea` (`--surface-2`, `--mono`), high-contrast `FAILED` and `STALE` badges, disabled `--read-only` / locked-auth controls, and `.table-legend` render cleanly in both themes.

### 4.6 Roadmap & Docs — [`roadmap.html`](../../internal/web/templates/roadmap.html)

**Personas:** Derek (Scoped Consumer / Reader), Maya (Fleet Operator), Sam (Project Maintainer).

**Current defects found at `9dec35a`:**
- **Rule 1 (unstructured stretched lists):** Entries and Docs render as unaligned `<ul>` bullets with inline pills floating inside full-width `.card.roadmap-section` articles (`:105–130`), creating jagged horizontal sprawl at `>= 1440px`.
- **Rule 2 (crammed inline runs):** Entry `<li>` concatenates title + section pill + status pill + visibility pill + ticket ID + origin links on one unaligned wrapped line; Doc `<li>` concatenates path + title + visibility pill.
- **Rule 3 (missing dedicated headers):** Zero column headers over Entries or Docs; Publication `<dl>` and Verification `<p>` float loosely in the section header.
- **Rule 4 (vertical sprawl):** Each project section stacks Header → Publication → Verification → Entries list → Docs list vertically, pushing Docs below the fold even for a single project.
- **Rule 5 (chrome, missing nav, and live bugs):** Sidebar misses `Surveys`, `Outbox`, `Inbox`, `Sidings`, SVG icons, and line `↓in / ↑out` counts; page lacks the `#theme-toggle` `<script>` so the theme button does nothing; empty state hardcodes `flapboard projects show alpha` (`:119`) regardless of the actual project slug!
- **Rule 6 (honest absence):** Unsynced lines show `not synced` (good!) and unrecorded verification shows `Verification unrecorded` (good — must keep publication and verification strictly separate per [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md) and `TestRenderRoadmapShowsEntriesDocsAndSeparateStatus`!), while missing section/status/ticket/origin fields vanish inconsistently instead of showing `—` with a table legend.
- **Rule 7 (unverified multi-viewport & theme behavior):** Theme toggle is completely broken on `/roadmap` (missing `#theme-toggle` click script), so Warm Limestone Light / Softened Dark switching cannot even be triggered from this route; `.verify-verified` and `.verify-failed` (`style.css:3639–3640`) reference undeclared `--ok` and `--warn`; at `1280×800`, Docs are pushed below the fold; at `>= 1440px`, unaligned `<ul>` bullets sprawl across the screen; at `390×844`, long `RepoPath` code tokens can force horizontal overflow.

**Target layout (Designer-settled, `D-UI9`):**
- **Unified sidebar** (with active `Roadmap & Docs` item, full Concourse links, adopted `Lines` linking to `/projects/{slug}/roadmap` on roadmap routes, and working `#theme-toggle` script!).
- **Compact Project Section Header (single-row metadata table / strip):**
  - Left: Line display name link + `slug`.
  - Right: Aligned publication & verification metadata strip with explicit micro-headers (`PUBLISHED`: timestamp or `not synced`; `SNAPSHOT`: short hash or `—`; `VERIFICATION`: `Verified` + time / `Verification check failed` with `role="alert"` and reason / `Verification unrecorded` — preserving exact separation and CSS classes `verify-verified`, `verify-failed`, `verify-unrecorded` without deriving staleness from age!).
- **Side-by-side desktop band (`>= 1100px`, `.band-pair-wide`):**
  - **Left (`1.45fr`) — Roadmap Entries (`.dense-table`):** Dedicated columns: `ENTRY` (`minmax(200px, 1fr)`, linked to `/tickets/{TicketID}` when materialized) | `SECTION` (`max-content`, `—` if empty) | `STATUS` (`max-content`, status pill or `—`) | `VISIBILITY` (`max-content`, `pill-visibility-*`) | `TICKET` (`max-content`, mono ID or `—`) | `ORIGIN` (`max-content`, `from ID` links or `—`).
  - **Right (`1fr`) — Readable Docs (`.dense-table`):** Dedicated columns: `PATH` (`max-content`, mono `RepoPath` with `overflow-wrap: anywhere` on narrow viewports) | `TITLE` (`minmax(120px, 1fr)`, `—` if empty) | `VISIBILITY` (`max-content`, `pill-visibility-*`).
  - On aggregate `/roadmap` with multiple lines, each line renders cleanly in this paired band so both Entries and Docs are visible above the fold at `1280×800`.
- **Bug fixes in scope:** Replace hardcoded `alpha` in empty state (`:119`) with `{{.Slug}}` (`flapboard projects show {{.Slug}}`) and wire `#theme-toggle` JS.
- **Rule 7 — Dual-viewport & dual-theme acceptance (`roadmap.html`):**
  - **`1280×800`:** Project header with separate Publication + Verification strip AND both side-by-side Entries + Docs `.dense-table` panels render above `y = 800` with zero horizontal scroll.
  - **`>= 1440px` (`1440×900`, `1920×1080`):** `.main-canvas` fills the full viewport width (`width: 100%`, zero `max-width: 1440px` side-gutter cap per `D-UI1b`), Entries and Docs columns stay aligned under explicit headers with fixed/`max-content` tracks for `SECTION`/`STATUS`/`VISIBILITY`/`TICKET`/`ORIGIN`/`PATH` and zero sprawling bullet lists.
  - **Narrow (`390×844`, `<= 860px` / `<= 640px`):** `.band-pair-wide` stacks Entries above Docs, Publication/Verification strip wraps cleanly, long `RepoPath` values wrap without overflowing, and `scrollWidth <= innerWidth`.
  - **Both themes (Softened Dark & Warm Limestone Light):** `#theme-toggle` actively cycles `AUTO` / `LIGHT` / `DARK` on `/roadmap` and `/projects/{slug}/roadmap`; `.verify-verified` (`--green`), `.verify-failed` (`--red` + `role="alert"`), `.verify-unrecorded`, and `.pill-visibility-*` render with declared tokens and clean contrast in both themes.

### 4.7 Send Feedback — [`feedback.html`](../../internal/web/templates/feedback.html)

**Personas:** Priya (Host Human Approver), Sam (Project Maintainer), Maya (Fleet Operator).

**Current defects found at `9dec35a`:**
- **Rule 1 (isolated width convention):** Only page using `.main-content` (`:100`, `max-width: 720px`) instead of `.main-canvas`, creating an inconsistent left-rail transition compared to every other route.
- **Rule 2 (middle-dot soup):** `Target: owner/repo · Siding: flapboard` (`:103`), `In-hub self-feedback is off · Use GitHub fallback` (`:112`), `GitHub Upstream is off · Configure or enable` (`:131`), sidebar `{{.ExternalSummary.OpenCount}} · {{.ExternalSummary.SourceCount}}` (`:88`).
- **Rule 3 (missing structured status headers):** Target repo, siding, self-feedback toggle, and `gh` readiness are buried in prose paragraphs inside a collapsed `<details>` or concatenated in a header subtitle.
- **Rule 4 (vertical stacking):** Section header + optional GitHub disclosure + tall composer card (`rows="8"` textarea) can push the `Approve & Submit` button below `800px` when the disclosure is open.
- **Rule 5 (chrome & duplication):** Topbar duplicates `← Concourse` and `Sidings` buttons (`:41–42`) right next to the sidebar links (`:55`, `:81`); sidebar omits `Roadmap & Docs`, `Inbox`, and adopted `Lines`; `Target: {{.TargetRepo}}` is repeated in the section header (`:103`), the card header (`:160`), and the submit button (`:184`).
- **Rule 6 (honest absence):** When `GitHubStatus` is nil or `GHUser` is empty, status should render explicit `no data` / `not authenticated` in the Delivery Status panel rather than disappearing silently.
- **Rule 7 (unverified multi-viewport & theme behavior):** At `1280×800`, opening the upstream disclosure pushes the `Approve & Submit` action below the fold; at `>= 1440px`, `.main-content` creates an isolated narrow column that breaks shell alignment with the rest of Flapboard; at `390×844`, the topbar's duplicate buttons plus form action row crowd narrow viewports; in Warm Limestone Light mode, form inputs, disabled `--read-only` submit button, and status check badges need verified dual-theme contrast.

**Target layout (Designer-settled, `D-UI10`):**
- **Unified sidebar** (remove duplicate topbar `← Concourse` and `Sidings` buttons) and unified `.main-canvas`.
- **Above-the-fold side-by-side desktop band (`>= 1100px`, `.band-pair-wide` capped at `1040px`):**
  - **Left (`1.45fr`) — Compact Feedback Composer (`.dense-panel`):** Title + Kind placed on one compact 2-column row (`minmax(0, 1fr) 160px`), Markdown Body (`rows="7"`, resizable), and action bar (`Approve & Submit to {{.TargetRepo}}` + live-updating `Open pre-filled issue on GitHub` fallback link). Fits cleanly inside `1280×800` with zero scroll!
  - **Right (`1fr`) — Delivery Status & Readiness table (`.dense-table`):** Dedicated `CHECK` | `STATUS` rows: `Target Repo` (`{{.TargetRepo}}`), `Local Siding` (`{{.FeedbackProject}}`), `Self-Feedback` (`enabled` / `disabled`), `Host gh CLI` (`installed` / `missing` / `no data`), `GitHub Auth` (`@user` / `not authenticated` / `no data`), `Upstream Opt-In` (`enabled` / `off` + inline `Enable` button or `--read-only` host command + `Re-check` button).
- **Deletion pass:** Delete redundant `Target:` string from the section header and composer header (the Delivery Status table + Submit button own it once), delete middle-dot subtitles, and delete duplicate topbar navigation buttons.
- **Rule 7 — Dual-viewport & dual-theme acceptance (`feedback.html`):**
  - **`1280×800`:** Complete Composer (Title, Kind, Body textarea, `Approve & Submit`, and GitHub fallback link) AND the entire Delivery Status & Readiness table (`CHECK` | `STATUS`) render side by side above `y = 800` with zero scrolling.
  - **`>= 1440px` (`1440×900`, `1920×1080`):** Unified `.main-canvas` matches every other route while `.band-pair-wide` stays capped (`<= 1040px`) so form fields and the 2-column Delivery Status table never stretch into wide empty bands.
  - **Narrow (`390×844`, `<= 860px` / `<= 640px`):** `.band-pair-wide` stacks Composer and Delivery Status vertically, the Title + Kind row collapses to 1 column at `<= 640px`, submit/fallback buttons wrap cleanly, and `scrollWidth <= innerWidth`.
  - **Both themes (Softened Dark & Warm Limestone Light):** Form inputs, `<select>`, `<textarea>`, `.val-nodata` readiness cells, primary submit button, and `--read-only` disabled states render with declared tokens and clean contrast in both themes.

---

## 5. Dual-viewport and dual-theme verification contract

Rule 7 (`dense-operator-ui`) forbids eyeballing a single desktop width. Because this repository has no Playwright/Chromium dependency in `go.mod` or `Justfile`, verification splits into two complementary layers (Designer-settled, `D-UI11`):

### 5.1 Deterministic Go CI contract tests (`just check-ci`, zero browser dependency)

A dedicated Go test suite in `internal/web/dense_ui_contract_test.go` runs in every `just check-fast` / `just check-ci` invocation and fails loudly on regressions:

1. **CSS primitive & breakpoint contract:** Parses embedded [`style.css`](../../internal/web/static/style.css) and asserts:
   - Explicit breakpoints exist for `1100px` (`.band-pair` / `.band-pair-wide` activation), `860px` (rail collapse), and `640px` (narrow forms), plus full-width `.main-canvas` (`width: 100%`, zero `max-width: 1440px` side-gutter cap per [§3.2](#32-seven-dense-operator-ui-rules-codified-as-css-primitives) Rule 1 and `D-UI1b`).
   - All inline bar widths (`.bar-inline`, `.survey-progress-compact`) sit strictly within `64px–88px`.
   - Every numeric column class (`.num-col`, `.tabular-nums`) declares `font-variant-numeric: tabular-nums`.
   - Every static `var(--...)` referenced in [`style.css`](../../internal/web/static/style.css) (excluding JS-driven per-element animation properties `--flap-delay` and `--flap-dur` that declare explicit fallbacks, plus theme-agnostic spacing/font tokens) is defined in `:root`, and every color/surface/semantic token overridden in `[data-theme="light"]` resolves cleanly — eliminating undeclared token bugs (`--surface`, `--text-muted`, `--font-mono`, `--ok`, `--warn`, `--btn-ink`) forever.
2. **Per-page structural & dense-UI rules contract:** Renders all 7 templates with representative populated, sparse, empty, read-only, and unavailable-metric fixtures and parses the HTML DOM (`golang.org/x/net/html` or strict Go HTML tokenizer) to assert:
   - Canonical sidebar links (`All Lines`, `Surveys`, `Roadmap & Docs`, `Outbox`, `Sidings`) and working `#theme-toggle` script exist on all 7 pages.
   - Zero middle-dot metadata soup (`·` or `&middot;`) inside `<td>`, `.dense-cell`, `.metric-period`, or `.survey-tally`.
   - Every `<table>` / `.dense-table` has matching header (`<th>`) and cell (`<td>`) column counts with non-empty column headers directly above every metric column, forbidding combined multi-fact slash headers (`ID / LINE`, `STATUS / META`, `ID / SOURCE`) while permitting single-column labels (`FRICTION / REPRO`, `PR / REF`).
   - Constant columns (`LINE` on single-project `board.html`, `SIDING` on single-source `external.html`) are omitted when filtered to a single constant value, and constant per-row `SURVEY` pills are omitted on `surveys.html` (where `STATUS` remains visible because every `/surveys?status=` tab is a multi-status lifecycle bucket).
   - Honest absence: when availability is `false`, rendered metric cells output `no data` and never `"0"`; zero-denominator flow/survey fractions never render `"0/0"`; optional unset cells output `—` alongside a `.table-legend` explaining `—` on every page whose tables render `—`.
   - All security, read-only, CSRF, and consumer-isolation assertions remain green.

### 5.2 Dual-viewport & dual-theme rendered browser verification (`scripts/verify-web-ui-viewports.sh`)

To measure real rendered geometry, truncation, alignment, and above-the-fold fit across viewports, the plan ships an opt-in local/operator verification script (`scripts/verify-web-ui-viewports.sh`) that starts `flapboard serve --read-only` against a seeded demo store (`flapboard seed-demo`) and drives the zero-dependency CDP collector [`scripts/web-ui-density-metrics.mjs`](../../scripts/web-ui-density-metrics.mjs) across all 7 routes:

- **Viewports:**
  - `1280×800` (standard laptop — asserts primary decision rows and key context render strictly within the viewport (`rect.top >= 0 && rect.bottom <= vh`, i.e. `<= 800`, with zero below-the-fold tolerance in `scripts/web-ui-density-metrics.mjs`) per each page's Rule 7 check in [§4](#4-per-page-dense-operator-audit-and-target-specifications), including `visible_rows_above_fold >= 6` on `/`)
  - `1440×900` and `1920×1080` (wide desktop — asserts full-width `.main-canvas` without dead side gutters, zero stretched card whitespace deserts, aligned `.num-col` right edges)
  - `390×844` (narrow mobile — asserts `document.documentElement.scrollWidth <= window.innerWidth`, zero clipped interactive controls, readable stacked rows)
- **Themes:** Softened Dark (`data-theme="dark"`) and Warm Limestone Light (`data-theme="light"`), checking computed background/foreground contrast, working `#theme-toggle` transitions on all 7 routes, and zero transparent/missing token fallbacks.
- **Failure behavior:** If no headless browser binary (`chromium` / `google-chrome`) or `node` runtime is installed in the environment, the script exits cleanly (`0`) with a clear setup hint rather than breaking headless Go CI; when present, any horizontal overflow (`scrollWidth > innerWidth`), missing route/viewport/theme measurement, or above-the-fold miss exits non-zero and saves PNG screenshots to a temporary directory for visual inspection.

---

## 6. What done looks like

An operator opening a running hub after all tasks in [`dense-operator-web-ui-plan.md`](./dense-operator-web-ui-plan.md) land observes:

1. **Identical navigation and working theme switch on every route:** Clicking between `/`, `/?project=<slug>`, `/tickets/{id}`, `/sidings`, `/surveys`, `/outbox`, `/roadmap`, and `/feedback` keeps the exact same sidebar structure and lets `AUTO / LIGHT / DARK` switch immediately on every page (including `/roadmap`).
2. **Primary decisions visible without scrolling at `1280×800`:**
   - `/` shows the side-by-side Health + Waiting/Surveys band and at least 6 dispatch rows above the fold.
   - `/tickets/{id}` shows the compact header, ticket body start, any active PR/Outbox gate, and key inspector metadata above the fold.
   - `/sidings` shows the side-by-side Siding Summary + GitHub Upstream band and the first 8+ siding rows above the fold.
   - `/surveys` shows 8+ tabular survey rows with `72px` inline bars above the fold.
   - `/outbox` shows the 6-gate summary table beside session/read-only status and the first pending approval rows above the fold.
   - `/roadmap` shows publication/verification status plus Entries and Docs tables side by side above the fold.
   - `/feedback` shows the full composer + Submit button beside the Delivery Status table above the fold.
3. **Zero whitespace deserts at `>= 1440px` and zero overflow at `390×844`:** Every table uses shrink-to-fit / `max-content` tracks for metrics on a full-width `.main-canvas` (keeping prose/form/empty-state blocks bounded), with right-aligned `tabular-nums` under explicit column headers, zero `foo · bar · baz` metric strings, and clean narrow collapse across both Dark and Light themes.
4. **Honest absence under degraded queries:** Injecting a failed aggregate query renders `no data` instead of `0`; unset optional columns render `—` with an explicit table legend; zero-target surveys never show `0/0`.
5. **All Go verification gates green:** `just check-ci` passes cleanly, including the new `internal/web/dense_ui_contract_test.go` suite and updated board snapshot/template tests.

---

## 7. Decision Ledger

All rows below record operator-requested or designer-settled choices (none are owner rulings unless explicitly quoted); the owner may overturn any row.

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D-UI1 | Unify topbar, canonical sidebar navigation order, `.main-canvas` container, and working theme-toggle JS across all 7 Web UI templates (designer-settled from operator request). | 2026-12-17 | [§3.1](#31-one-consistent-navigation-shell-across-all-seven-pages) | Yes (`997040e`, `889761a`) |
| D-UI1b | Full-width `.main-canvas` (`width: 100%`, zero `max-width: 1440px` side gutters) and compact single-line sidebar with active/top vs. collapsible `All lines` partitioning (`> 10` projects) + inline `Filter lines…` search (operator-revised). | 2026-12-17 | [§3.2](#32-seven-dense-operator-ui-rules-codified-as-css-primitives), [§4.1](#41-concourse-board--boardhtml) | Yes (`889761a`) |
| D-UI2 | Codify all 7 `dense-operator-ui` rules as reusable CSS primitives in `style.css`: `.dense-table` with shrink-to-fit / `max-content` tracks, `72px` `.bar-inline`, `.num-col` `tabular-nums`, `.band-pair` / `.band-pair-wide` at `>= 1100px`, and zero undeclared CSS tokens across Dark + Light themes (operator request + designer-settled). | 2026-12-17 | [§3.2](#32-seven-dense-operator-ui-rules-codified-as-css-primitives) | Yes (`486407d`, `889761a`) |
| D-UI3 | Split effectful query error capture in `internal/server/server.go` from pure honest-absence formatting in `internal/web`: failed/uninstrumented metrics render `no data` (never `0`), and unset/non-applicable table cells render `—` with an explicit `.table-legend` (operator request + designer-settled). | 2026-12-17 | [§3.3](#33-honest-absence-contract-and-pure-vs-effectful-split) | Yes (`047c349`) |
| D-UI4 | Overhaul `board.html` with a `>= 1100px` side-by-side Health + Waiting/Surveys band, single-fact aligned dispatch columns, deletion of duplicate banners/counts/subtitles, and explicit Rule 7 dual-viewport/dual-theme checks (designer-settled). | 2026-12-17 | [§4.1](#41-concourse-board--boardhtml) | Yes (`b5af231`, `141c251`; fold-density, `0/0`, and legend conformance fixes scoped to `ui-8`) |
| D-UI4b | Compact `board.html` and `external.html` tables to `table-layout: auto` with `1%` shrink-to-fit metadata tracks + `100%` title column, combined `STATE` cluster (`status` + `kind` + non-normal `prio`), inline speech-bubble `.reply-pill`, and conditional `.dispatch-flags` (operator-revised). | 2026-12-17 | [§4.1](#41-concourse-board--boardhtml) | Yes (`889761a`) |
| D-UI5 | Overhaul `ticket.html` with a `300px` scroll-contained sticky inspector, `72ch`-bounded prose, single-home `From Survey` inside a consolidated Relationships table, compact tabular Survey Scorecard, flattened comment headers with capped indent depth, inline Outbox/PR action preservation, and explicit Rule 7 dual-viewport/dual-theme checks (designer-settled). | 2026-12-17 | [§4.2](#42-ticket-detail--tickethtml) | Yes (`0004b16`) |
| D-UI6 | Overhaul `external.html` with side-by-side Siding Summary + GitHub Upstream band, single-fact aligned columns, hidden constant `SIDING` column when filtered to one source, and explicit Rule 7 dual-viewport/dual-theme checks (designer-settled). | 2026-12-17 | [§4.3](#43-sidings-unadopted--external-feedback--externalhtml) | Yes (`6fae05d`, `889761a`) |
| D-UI7 | Replace stretched `.survey-card` stack in `surveys.html` with a dense tabular Surveys view (`ID`, `SPONSOR`, `STATUS`, `SURVEY` + collapsible targets, `RESP`, `ACK`, `PEND`, `SKIP`, `72px` `PROGRESS`, `UPDATED`; `STATUS` stays visible across multi-status lifecycle tabs while constant `SURVEY` pills and `.band-meta` middle-dot summaries are deleted) and explicit Rule 7 dual-viewport/dual-theme checks (designer-settled). | 2026-12-17 | [§4.4](#44-fleet-surveys--surveyshtml) | Yes (`997040e`; `0/0` `RESP` guard scoped to `ui-8`) |
| D-UI8 | Overhaul `outbox.html` with a side-by-side 6-Gate Summary table + Session/Safety panel above compact per-gate approval tables, deleting constant per-row gate badges while preserving every POST route, CSRF/human-auth gate, consumer strip, `--read-only` guard, and explicit Rule 7 dual-viewport/dual-theme checks (designer-settled). | 2026-12-17 | [§4.5](#45-pending-external-outbox--outboxhtml) | Yes (`52ffb8e`, `74d2452`; summary `.table-legend` scoped to `ui-8`) |
| D-UI9 | Overhaul `roadmap.html` with unified sidebar + theme JS, separated Publication/Verification header strip, side-by-side Entries + Docs dense tables, fix the hardcoded `alpha` empty-state slug bug, and enforce explicit Rule 7 dual-viewport/dual-theme checks (designer-settled). | 2026-12-17 | [§4.6](#46-roadmap--docs--roadmaphtml) | Yes (`997040e`) |
| D-UI10 | Overhaul `feedback.html` onto `.main-canvas` with a side-by-side Composer + Delivery Status table fitting the full form and Submit button above the fold at `1280×800`, with explicit Rule 7 dual-viewport/dual-theme checks (designer-settled). | 2026-12-17 | [§4.7](#47-send-feedback--feedbackhtml) | Yes (`997040e`) |
| D-UI11 | Verify dual-viewport (`1280×800`, `>= 1440px`, narrow) and dual-theme (Dark + Light) conformance via deterministic Go DOM/CSS contract tests in `just check-ci` plus an opt-in headless browser geometry script `scripts/verify-web-ui-viewports.sh` (designer-settled). | 2026-12-17 | [§5](#5-dual-viewport-and-dual-theme-verification-contract) | No |

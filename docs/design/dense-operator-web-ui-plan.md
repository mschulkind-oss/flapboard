---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
next: "Execute the remaining Task ui-8; ui-1 through ui-7b have landed"
depends-on:
  - ./dense-operator-web-ui.md
---

# Dense Operator Web UI & Per-Page Persona Overhaul — Companion Build Plan

**Status:** 2026-12-17. Completed against the tree, written against `9dec35a`.
**Design:** [`dense-operator-web-ui.md`](./dense-operator-web-ui.md).

> **Precedence.** [`dense-operator-web-ui.md`](./dense-operator-web-ui.md) owns all behavioral and UX decisions (`D-UI1`–`D-UI11`). The tree wins on cosmetic fact; this plan is advice and is the first thing to be wrong. Never twist the code to match the plan.
>
> **Stop and report; do not commit** if a predicted red test fails to fail, a named file is dirty with unrelated work, a named symbol is missing, the fix requires files outside the task's fence, or an unrelated gate fails.

---

## Map

| Path | Change |
| :--- | :--- |
| [`internal/web/static/style.css`](../../internal/web/static/style.css) | Fix undeclared `--text-muted`, `--surface`, `--font-mono`, `--ok`, `--warn`, and `--btn-ink` token references; unify `.main-canvas` (full-width `width: 100%` per `D-UI1b` / `ui-7b`); add `.dense-table`, `.num-col`, `.code-col`, `.bar-inline` (`72px`), `.band-pair` / `.band-pair-wide` (`>= 1100px`), `.val-absent`, `.val-nodata`, `.table-legend`, and per-page dense table and responsive rules |
| [`internal/web/embed.go`](../../internal/web/embed.go) | Add pure honest-absence helpers (`FormatCountOrAbsence`, `FormatOptionalCount`, `FormatOptionalText`), add availability flags to `SidebarData` (`~L63`), `FlowOverview` (`~L203`), `BoardData` (`~L238`), `ExternalData` (`~L301`), `FeedbackData` (`~L320`), `SurveysData` (`~L413`), `RoadmapData` (`~L470`), `OutboxData` (`~L517`), and `TicketPageData` (`~L682`), and register shared template funcs / optional shell partial in `NewRenderer` (`~L749`) |
| [`internal/server/server.go`](../../internal/server/server.go) | Extract one shared unified-sidebar builder used by all 7 HTML handlers (`handleWebBoard` `~L1702`, `handleWebExternal` `~L2062`, `handleWebTicket` `~L2176`, `handleWebSurveys` `~L2264`, `handleWebOutbox` `~L2420`, `handleWebFeedback` `~L2986`, and `handleWebRoadmap` `~L3693`); capture secondary SQLite/store query errors instead of discarding with `_` and set availability flags |
| [`internal/web/templates/board.html`](../../internal/web/templates/board.html) | Side-by-side Health + Waiting/Surveys band at `>= 1100px`, single-fact dispatch tables (`ID`, conditional `LINE`, `STATUS`, `KIND`, `PRIO`, `DISPATCH`, `REPLIES`, `UPDATED`, `REPORTER`), deletion pass, honest-absence cells |
| [`internal/web/templates/ticket.html`](../../internal/web/templates/ticket.html) | Unified sidebar, `300px` scroll-contained sticky inspector, `72ch` prose cap, compact PR micro-header strip, tabular Survey Scorecard, consolidated Relationships table (single-home `From Survey`), flattened comments with depth cap |
| [`internal/web/templates/external.html`](../../internal/web/templates/external.html) | Unified sidebar, side-by-side Siding Summary + GitHub Upstream band, single-fact dense sidings table hiding constant `SIDING` column when filtered |
| [`internal/web/templates/outbox.html`](../../internal/web/templates/outbox.html) | Unified sidebar, side-by-side 6-Gate Summary table + Session/Safety panel, dense per-gate approval tables preserving all POST routes, CSRF/human-auth gates, consumer stripping, and `--read-only` disables |
| [`internal/web/templates/surveys.html`](../../internal/web/templates/surveys.html) | Unified sidebar, replace stretched `.survey-card` stack with `.dense-table.surveys-table` (`72px` inline progress bar, dedicated count columns, collapsible targets drawer) |
| [`internal/web/templates/roadmap.html`](../../internal/web/templates/roadmap.html) | Unified sidebar + working `#theme-toggle` JS, compact separated Publication/Verification header strip, side-by-side Entries + Docs `.dense-table` band, fix hardcoded `alpha` slug in empty state (`~L119`) |
| [`internal/web/templates/feedback.html`](../../internal/web/templates/feedback.html) | Unified sidebar + `.main-canvas`, side-by-side Feedback Composer + Delivery Status `.dense-table` fitting submit action above `1280×800` fold |
| [`internal/web/embed_test.go`](../../internal/web/embed_test.go) | Update template rendering assertions for refactored tables and add CSS primitive, honest-absence, and per-page dense-table tests |
| [`internal/web/board_perf_test.go`](../../internal/web/board_perf_test.go) | Update `TestRenderBoardOutput` SHA-256 snapshot after `board.html` overhaul while keeping `TestBoardTemplateBindsRepeatedFields` green |
| [`internal/web/ticket_inspector_test.go`](../../internal/web/ticket_inspector_test.go) | Update inspector assertions for consolidated flat sections while preserving proposed-vs-accepted and short-actor hover tests |
| [`internal/web/github_badges_test.go`](../../internal/web/github_badges_test.go) | Preserve GitHub badge and clickable filter chip tests against new table markup |
| [`internal/web/pr_actions_test.go`](../../internal/web/pr_actions_test.go) | Preserve PR metadata, stale notice, and edit/approve/reject assertions against dense PR rows |
| [`internal/web/bridge_outbox_test.go`](../../internal/web/bridge_outbox_test.go) | Preserve Bridge Outbox gate and `v2` consumer action-stripping assertions |
| [`internal/server/server_test.go`](../../internal/server/server_test.go) | Add HTTP tests verifying unified sidebar population and degraded query honest-absence flags across all 7 HTML routes; update `/surveys` HTML assertions in `TestWebSurveysUXAndFollowups` and `TestWebSurveysPausedDraftAndActiveStrip` for the dense tabular layout |
| `internal/web/dense_ui_contract_test.go` | **new** — deterministic Go CSS token parity, breakpoint, bar-width, DOM column-header, zero-middle-dot-soup, constant-column omission, and honest-absence contract tests across all 7 templates |
| [`scripts/web-ui-density-metrics.mjs`](../../scripts/web-ui-density-metrics.mjs) | Tighten `aboveFoldRows` from `rect.bottom <= vh + 8` to strict `rect.bottom <= vh` so `visible_rows_above_fold` strictly measures rows fitting within `y <= 800` at `1280×800` |
| `scripts/verify-web-ui-viewports.sh` | **new** — opt-in headless browser geometry & screenshot verifier at `1280×800`, `1440×900`, `1920×1080`, and `390×844` in Softened Dark and Warm Limestone Light |

---

## Reuse

- **Template renderer & caching ([`internal/web/embed.go`](../../internal/web/embed.go)):** Reuse `NewRenderer` (`~L749`), `template.FuncMap` (`~L754–L828`), `(*Renderer).BuildSidebar` (`~L831`), `BuildSurveyProgress` (`~L349`), and `NewPRActionCard` (`~L564`). Keep shared partials (if extracted, e.g., `sidebar.html` or `define` blocks parsed alongside each page) loaded both via `//go:embed` and `--dev` disk reload (`TestRenderer_ReloadsTemplatesFromDiskInDevMode`).
- **Board template binding pattern ([`internal/web/templates/board.html`](../../internal/web/templates/board.html)):** Keep top-of-template bindings (`{{ $filterURLs := .FilterURLs }}`, `{{ $selectedProj := .SelectedProj }}`, etc.) and `{{ $ticket := .Ticket }}` inside loops — [`board_perf_test.go`](../../internal/web/board_perf_test.go) (`TestBoardTemplateBindsRepeatedFields`) mechanically enforces this.
- **Empty-state & read-only recovery helpers ([`internal/web/happy_path_empty_states_test.go`](../../internal/web/happy_path_empty_states_test.go)):** Reuse `.cmd-copy`, `.copy-cmd`, `#first-run`, `.clear-filters`, and host recovery copy (`flapboard serve`, `flapboard auth browser`, `flapboard adopt`, `flapboard survey --to-all`) so existing Goldfish/onboarding contracts stay green.
- **SSE & logo scripts ([`internal/web/sse_test.go`](../../internal/web/sse_test.go), [`internal/web/embed_test.go`](../../internal/web/embed_test.go)):** Preserve `BroadcastChannel` lease logic, `/ui/events` fallback, `pagehide`/`unload` cleanup, and `.logo` / `.flap` wiggle animation with `prefers-reduced-motion`.
- **Server web fixtures ([`internal/server/server_test.go`](../../internal/server/server_test.go), [`internal/server/roadmap_api_test.go`](../../internal/server/roadmap_api_test.go), [`internal/server/outbox_gates_test.go`](../../internal/server/outbox_gates_test.go)):** Reuse existing `httptest.Server` + temporary hub fixtures when testing handler error degradation and unified sidebar population.

---

## House Style & Traps

- **Trap (`handleWebRoadmap` location):** `handleWebRoadmap` lives in [`internal/server/server.go`](../../internal/server/server.go) (`~L3693`), **not** in `internal/server/roadmap_api.go` (which contains only JSON roadmap/docs API handlers). All 7 HTML page handlers are in `internal/server/server.go`.
- **Constraint (`TestBoardTemplateBindsRepeatedFields`):** Never introduce repeated `.Ticket.`, `$.FilterURLs`, or `$.Selected` reflective chains inside [`board.html`](../../internal/web/templates/board.html) loops; bind once to `$ticket` / `$filterURLs` / `$selected*`.
- **Constraint (`TestRenderBoardOutput` SHA-256 snapshot):** [`board_perf_test.go`](../../internal/web/board_perf_test.go) pins a SHA-256 digest of rendered [`board.html`](../../internal/web/templates/board.html). In `ui-3`, verify the rendered HTML is correct and update the pinned digest intentionally; do not disable the test.
- **Constraint (preserve every POST route, CSRF, human-auth, and `--read-only` guard):** Do not rename any `action="/ui/..."` or `action="/v1/..."` path, hidden input (`approved_by`, `redirect`, `source`, `status`), or `{{if $.ReadOnly}} disabled{{end}}` attribute. Never expose host-admin approval forms to `v2` consumer sessions.
- **Constraint (zero third-party CSS/JS dependencies):** Keep everything inside embedded `internal/web/static/style.css` and `internal/web/templates/*.html`. Do not add `package.json`, Node build steps, or Playwright Go dependencies.
- **Trap (undeclared CSS variables in [`style.css`](../../internal/web/static/style.css)):** At `9dec35a`, `--text-muted` (`:2782`, `:2792`) and `--surface` (`:2960`, `:2999`) have no fallback at all, while `--btn-ink` (`:799`), `--font-mono` (`:2997`), `--ok` (`:3639`), and `--warn` (`:3640`) rely on inline hex/font fallbacks. Meanwhile `--flap-delay` (`:208`) and `--flap-dur` (`:212`, `:216`) are JS-driven per-flap animation custom properties with explicit defaults (`0ms`, `280ms`). Replace the six undeclared static tokens with declared theme tokens in `ui-1`, and allowlist only `--flap-delay` / `--flap-dur` in the token parity test.
- **Trap (roadmap verification vs. publication separation):** [`embed_test.go`](../../internal/web/embed_test.go) (`TestRenderRoadmapShowsEntriesDocsAndSeparateStatus`, `TestRenderRoadmapNormalizesUnverifiedStatus`) requires publication timestamp/hash and verification state (`verify-verified`, `verify-failed`, `verify-unrecorded`) to stay strictly separate with zero age-derived staleness wording.
- **Trap (`--dev` reload with shared partials):** If `ui-1` or `ui-2` introduces a shared template partial file (e.g., `internal/web/templates/_shell.html`), verify `Renderer` parses it in both embedded and `--dev` disk modes so `TestRenderer_ReloadsTemplatesFromDiskInDevMode` stays green.

---

Fences list exact repository-relative files, including planned new files, not directories or globs. Delivery classification must inspect the task and current tree rather than copy the fence. If additional files are necessary, stop and report the required fence correction before writing them.

## Tasks

### Task ui-1: Dense Operator CSS Primitives, Token Parity, and Responsive Breakpoints

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Preserve Softened Dark (`:root`) and Warm Limestone Light (`[data-theme="light"]`) palettes, split-flap logo tokens, and `prefers-reduced-motion` guard ([`§1`](./dense-operator-web-ui.md#1-visual-identity-surface-mode-and-non-negotiable-invariants)).
  - Cap `.main-canvas` content width at `max-width: 1440px` and tighten desktop canvas padding (`14px 20px 28px`) and inter-band gap (`14px`) so primary decision rows fit above the fold at `1280×800` ([`§3.2`](./dense-operator-web-ui.md#32-seven-dense-operator-ui-rules-codified-as-css-primitives)).
  - Add reusable primitives: `.dense-table` (explicit fixed/`max-content` metric tracks, crisp uppercase monospace headers), `.num-col` (`tabular-nums`, right-aligned), `.code-col`, `.bar-inline` (`width: 72px; height: 6px;`), `.band-pair` and `.band-pair-wide` (`minmax(0, 1.45fr) minmax(0, 1fr)`) activated at `@media (min-width: 1100px)`, `.val-absent`, `.val-nodata`, and `.table-legend`.
  - Fix undeclared static token references (`--text-muted` -> `--muted`, `--surface` -> `--surface-2`, `--font-mono` -> `--mono`, `--ok` -> `--green`, `--warn` -> `--red`, and declare `--btn-ink` in `:root` + `[data-theme="light"]`) so every static `var(--...)` resolves in both themes.
- **Preconditions:** Worktree clean; `internal/web/static/style.css` and `internal/web/embed_test.go` match the map above.
- **Tests first:** Add `TestDenseOperatorCSSPrimitivesAndTokenParity` in [`internal/web/embed_test.go`](../../internal/web/embed_test.go) reading embedded `static/style.css` and asserting:
  1. Every `var(--token)` referenced in `style.css` (except JS-driven animation properties `--flap-delay` and `--flap-dur`) is declared in `:root`, and zero `--surface`, `--text-muted`, `--font-mono`, `--ok`, or `--warn` references remain.
  2. `.dense-table`, `.num-col` (with `tabular-nums`), `.bar-inline` (width between `64px` and `88px`), `.band-pair` / `.band-pair-wide` under `@media (min-width: 1100px)`, `.val-absent`, `.val-nodata`, `.table-legend`, and `.main-canvas` `max-width: 1440px` all exist, alongside `@media (max-width: 860px)` and `@media (max-width: 640px)` breakpoints.
  - Red command: `go test -timeout 60s -run TestDenseOperatorCSSPrimitivesAndTokenParity ./internal/web/...`
- **Change:**
  - `internal/web/static/style.css`: replace `--text-muted` (`:2782`, `:2792`), `--surface` (`:2960`, `:2999`), `--font-mono` (`:2997`), `--ok` (`:3639`), and `--warn` (`:3640`) with declared canonical tokens; declare `--btn-ink` in `:root` and `[data-theme="light"]`; update `.main-canvas` max-width/padding/gap and retire `.main-content` divergence; add dense-operator primitive classes and explicit `@media (min-width: 1100px)`, `@media (max-width: 860px)`, `@media (max-width: 640px)` rules while keeping existing page selectors working until Tasks `ui-3`–`ui-7` land.
- **Gates:**
  - `go test -timeout 60s ./internal/web/...`
  - `just check-fast`
- **Fences:** `internal/web/static/style.css`, `internal/web/embed_test.go` (tier-3 reminder).
- **Commit message:** `feat(web): add dense operator CSS primitives and fix theme token parity`
- **Report:** Paste the red test output, the green test + `just check-fast` output, and any cosmetic line drift encountered.
- **Criteria:**
  - **c1:** `style.css` defines `.dense-table`, `.num-col`, `.bar-inline` (`72px`), `.band-pair` / `.band-pair-wide` (`>= 1100px`), `.val-absent`, `.val-nodata`, `.table-legend`, bounded `<= 1440px` `.main-canvas`, and `860px` / `640px` responsive breakpoints.
  - **c2:** Zero undeclared static `var(--...)` references remain in `style.css`, and both Softened Dark and Warm Limestone Light token sets pass `TestDenseOperatorCSSPrimitivesAndTokenParity`.

### Task ui-2: Honest-Absence View-Model Plumbing and Unified Sidebar Data

- **After:** ui-1
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Pure vs. effectful split ([`§3.3`](./dense-operator-web-ui.md#33-honest-absence-contract-and-pure-vs-effectful-split)): all 7 HTML handlers in `internal/server/server.go` (`handleWebBoard` `~L1702`, `handleWebExternal` `~L2062`, `handleWebTicket` `~L2176`, `handleWebSurveys` `~L2264`, `handleWebOutbox` `~L2420`, `handleWebFeedback` `~L2986`, and `handleWebRoadmap` `~L3693`) capture secondary aggregate/index errors (never discard with `_`), log once at warn level, degrade without returning 500, and record availability onto view-model structs.
  - Pure helpers in `internal/web/embed.go` format unavailable metrics as `no data` (never `0`) and unset optional cells as `—`.
  - Every HTML route populates the full unified `SidebarData` (`AllOpenCount`, `ActiveSurveyCount`, `RoadmapCount`, `OutboxCount`, `ExternalSummary`, `InboxItem`, `AdoptedProjects`, plus availability flags) via one shared server helper in `internal/server/server.go` so sidebar counts never drift or drop on `/outbox`, `/surveys`, `/sidings`, `/roadmap`, `/feedback`, or `/tickets/{id}`.
- **Preconditions:** `ui-1` landed; `internal/web/embed.go` and `internal/server/server.go` match the map above (`handleWebRoadmap` at `internal/server/server.go:~L3693`).
- **Tests first:**
  1. Add `TestHonestAbsenceFormattingHelpers` in `internal/web/embed_test.go` asserting `FormatCountOrAbsence(0, true) == "0"`, `FormatCountOrAbsence(0, false) == "no data"`, `FormatOptionalCount(0, true) == "—"`, `FormatOptionalCount(0, false) == "no data"`, `FormatOptionalCount(3, true) == "3"`, and `FormatOptionalText("") == "—"`.
  2. Add `TestWebHandlersPopulateUnifiedSidebarAndAvailability` in `internal/server/server_test.go` exercising `GET /`, `/surveys`, `/outbox`, `/sidings`, `/roadmap`, `/feedback`, and `/tickets/{id}` to confirm unified sidebar data is populated on every route.
  - Red command: `go test -timeout 60s -run 'Test(HonestAbsenceFormattingHelpers|WebHandlersPopulateUnifiedSidebarAndAvailability)' ./internal/web/... ./internal/server/...`
- **Change:**
  - `internal/web/embed.go`: add inverse `*Unavailable bool` flags (or equivalent helper methods so zero-value Go test literals remain deterministic while `Unavailable: true` reliably formats `no data`) on `SidebarData`, `FlowOverview`, `BoardData`, `ExternalData`, `SurveysData`, `OutboxData`, `RoadmapData`, `FeedbackData`, and `TicketPageData`. Add pure `FormatCountOrAbsence`, `FormatOptionalCount`, `FormatOptionalText` helpers and register `fmtCount`, `fmtOptCount`, `fmtOpt` in `NewRenderer` (`~L749`).
  - `internal/server/server.go`: extract one shared `s.buildUnifiedSidebar(...)` helper called by all 7 HTML handlers (`handleWebBoard`, `handleWebExternal`, `handleWebTicket`, `handleWebSurveys`, `handleWebOutbox`, `handleWebFeedback`, `handleWebRoadmap`); check and log errors from `FlowStats`, `ExternalSummary`, `ActiveSurveyCount`, `OutboxCount`, `RoadmapCount`, and `CommentCountsForTickets` and set unavailability flags on failure.
- **Gates:**
  - `go test -timeout 60s ./internal/web/... ./internal/server/...`
  - `just check-fast`
- **Fences:** `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/server/server.go`, `internal/server/server_test.go` (tier-3 reminder).
- **Commit message:** `feat(web): wire honest-absence availability flags and unified sidebar data`
- **Report:** Paste the red test output, the green test + `just check-fast` output, and any cosmetic line drift encountered.
- **Criteria:**
  - **c1:** All 7 HTML handlers in `internal/server/server.go` (including `handleWebRoadmap`) populate unified sidebar counts via one shared helper and record query failures onto view-model availability flags instead of silently zeroing them.
  - **c2:** Pure formatting helpers in `internal/web/embed.go` render unavailable metrics as `no data` and unset optional cells as `—` with passing unit and HTTP tests.

### Task ui-3: Concourse Board Dense Overhaul (`board.html`)

- **After:** ui-2
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Implement [`§4.1`](./dense-operator-web-ui.md#41-concourse-board--boardhtml) (`D-UI4`): slim `32px` `.solari-bar`, side-by-side `>= 1100px` `.band-pair-wide` pairing the 4-row compact Concourse Health `.dense-table` (`STATE`, `NOW`, `DETAIL`, `WINDOW`, `TREND` with `72px` inline sparkline + `72px` flow mix `.bar-inline`) with compact Waiting-on-Other-Lines / Active-Surveys (All Lines) or Line-Context / Active-Surveys (Single Line).
  - Replace the 4-header `.board` with single-fact `.dense-table.dispatch-table`: `ID`, `LINE` (omitted when `SelectedProj != ""` and promoted to heading), `STATUS`, `KIND`, `PRIO`, `DISPATCH`, `REPLIES`, `UPDATED`, `REPORTER`, plus `.table-legend`. Reuse the schema for Recently Cleared (`CLEARED`) and Outgoing (`TARGET LINE`).
  - Deletion pass: remove topbar `station concourse` subtitle, `Concourse Telemetry` eyebrow, standalone `.outbox-banner` (keep compact toolbar pill if `OutboxCount > 0`), redundant project open/total pills, duplicate `.band-meta` count, `showing N of M cleared`, and all middle-dot soups (including JS sparkline readout `board.html:1417`).
  - Preserve `#first-run`, `.clear-filters`, clickable filter chips, GitHub/PR badges, BroadcastChannel SSE, Solari ticker JS, top-of-template `$filterURLs`/`$selected*`/`$ticket` bindings, and Rule 7 responsive behavior across `1280×800`, `>= 1440px`, and narrow (`<= 860px` / `<= 640px`) in both themes.
- **Preconditions:** `ui-2` landed; `internal/web/templates/board.html` and `internal/web/board_perf_test.go` match the map.
- **Tests first:** Add `TestBoardDenseLayoutAndDeletionPass` in `internal/web/embed_test.go` asserting:
  1. Rendered `board.html` on All Lines has dedicated headers (`ID`, `LINE`, `STATUS`, `KIND`, `PRIO`, `DISPATCH`, `REPLIES`, `UPDATED`, `REPORTER`), `.band-pair-wide`, `.table-legend`, and zero `ID / LINE` or `STATUS / META` combined headers.
  2. Rendered `board.html` on a single line (`SelectedProj: "tillr"`) omits the constant `LINE` column header/cells.
  3. Unavailable `FlowStats` renders `no data` instead of `0`.
  - Red command: `go test -timeout 60s -run TestBoardDenseLayoutAndDeletionPass ./internal/web/...`
- **Change:**
  - `internal/web/templates/board.html`: refactor into unified sidebar + side-by-side Health/Context band + single-fact dispatch tables; keep template variable bindings compliant with `TestBoardTemplateBindsRepeatedFields`.
  - `internal/web/static/style.css`: add `.dispatch-table`, compact sparkline/health-table, and narrow-viewport fold rules.
  - `internal/web/board_perf_test.go`: update `TestRenderBoardOutput` SHA-256 snapshot to the verified new output.
  - `internal/web/embed_test.go`, `internal/web/github_badges_test.go`, `internal/web/pr_actions_test.go`: update structural assertions tied to removed `.outbox-banner` or old 4-col `.board-head` while preserving all behavioral checks.
- **Gates:**
  - `go test -timeout 60s ./internal/web/...`
  - `just check-fast`
- **Fences:** `internal/web/templates/board.html`, `internal/web/static/style.css`, `internal/web/embed.go`, `internal/web/board_perf_test.go`, `internal/web/embed_test.go`, `internal/web/github_badges_test.go`, `internal/web/pr_actions_test.go` (tier-3 reminder).
- **Commit message:** `feat(web): overhaul concourse board with side-by-side health band and dense dispatch table`
- **Report:** Paste the red test output, the green test + `just check-fast` output, and the updated `TestRenderBoardOutput` digest.
- **Criteria:**
  - **c1:** `board.html` renders the `>= 1100px` side-by-side Health + Context band and single-fact dispatch columns with zero middle-dot metadata soup and hidden `LINE` column on single-project views.
  - **c2:** `TestBoardDenseLayoutAndDeletionPass`, `TestBoardTemplateBindsRepeatedFields`, `TestRenderBoardOutput`, `TestRenderedWebUISSEScript`, and empty-state/badge tests all pass.

### Task ui-4: Ticket Detail Dense Overhaul (`ticket.html`)

- **After:** ui-2
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Implement [`§4.2`](./dense-operator-web-ui.md#42-ticket-detail--tickethtml) (`D-UI5`): unified sidebar, `minmax(0, 1fr) 300px` `.detail-layout` at `>= 1100px` with scroll-contained sticky `.detail-inspector` (`max-height: calc(100vh - 68px); overflow-y: auto`) and `72ch`-bounded `.markdown-body` prose.
  - Compact ticket header: single tight ID/slug/status/kind/external/quarantine line + title; replace verbose 2-line `.linked-ticket-banner` with compact inline external chip + one-line muted Outbox note in Discussion header on linked tickets; give `.pr-meta-row` explicit micro-headers (`DIRECTION`, `HEAD SHA`, `CI`, `SOURCE REF`) with `—` for absent fields.
  - Replace Survey Scorecard middle-dot tally + full-width bar with a 1-row dense metric table (`RESPONDED`, `ACKED`, `PENDING`, `SKIPPED`, `PROGRESS` `72px` `.bar-inline`; `no data` when 0 targets) above `#cN` jump-link chips.
  - Consolidate 7 inspector cards into 3 flat sections: flat Metadata `<dl>` (merging Topics/Labels/Watchers rows, deleting `Ticket Info` eyebrow and duplicate `Project` card), single Relationships & Context `.dense-table` (`REL`, `ID`, `STATUS`, `TITLE` — single home for `From Survey`, deleted from header), and flat File-on-GitHub `<details>` without outer card nesting.
  - Flatten `.comment-head` (zero `Public · state` middle-dot soup), cap thread indent depth visually at 5 levels, and preserve all inline Outbox/PR action forms, CSRF/read-only disables, project hover tooltip, SSE scripts, and Rule 7 narrow collapse / dual-theme rendering.
- **Preconditions:** `ui-2` landed; `internal/web/templates/ticket.html` and `internal/web/ticket_inspector_test.go` match the map.
- **Tests first:** Add `TestTicketDetailDenseLayoutAndConsolidatedInspector` in `internal/web/ticket_inspector_test.go` asserting:
  1. Unified sidebar includes `Roadmap & Docs` and `Sidings`.
  2. `From Survey` renders once (inside Relationships table, not duplicated in `.detail-id-row`).
  3. Survey Scorecard renders dedicated column headers (`RESPONDED`, `ACKED`, `PENDING`, `SKIPPED`, `PROGRESS`) with `.bar-inline` and zero `responded · acked · pending` middle-dot soup; zero-target survey renders `no data`.
  4. Comment headers render visibility and external state as separate pills without `·` soup.
  - Red command: `go test -timeout 60s -run TestTicketDetailDenseLayoutAndConsolidatedInspector ./internal/web/...`
- **Change:**
  - `internal/web/templates/ticket.html`, `internal/web/static/style.css`, `internal/web/embed.go`: refactor ticket header, PR micro-headers, tabular Survey Scorecard, 3-section inspector rail, flattened comments with capped indent depth, narrow-viewport collapse, and unified sidebar.
  - `internal/web/ticket_inspector_test.go`, `internal/web/pr_actions_test.go`, `internal/web/github_badges_test.go`, `internal/web/embed_test.go`: rewrite structural selectors to the new dense markup while preserving proposed-vs-accepted, short-actor hover title, inline comment `source_ref`, PR stale notice, and read-only assertions.
- **Gates:**
  - `go test -timeout 60s ./internal/web/...`
  - `just check-fast`
- **Fences:** `internal/web/templates/ticket.html`, `internal/web/static/style.css`, `internal/web/embed.go`, `internal/web/ticket_inspector_test.go`, `internal/web/pr_actions_test.go`, `internal/web/github_badges_test.go`, `internal/web/embed_test.go` (tier-3 reminder).
- **Commit message:** `feat(web): overhaul ticket detail with compact inspector, tabular scorecard, and flattened comments`
- **Report:** Paste the red test output, the green test + `just check-fast` output, and any cosmetic line drift encountered.
- **Criteria:**
  - **c1:** `ticket.html` renders the `300px` scroll-contained inspector, consolidated Relationships table with single-home `From Survey`, tabular Survey Scorecard, explicit PR micro-headers, and flattened comments without middle-dot soup.
  - **c2:** All ticket inspector, PR action, GitHub badge, SSE, and read-only tests pass.

### Task ui-5: Sidings Dense Overhaul (`external.html`)

- **After:** ui-2
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Implement [`§4.3`](./dense-operator-web-ui.md#43-sidings-unadopted--external-feedback--externalhtml) (`D-UI6`): unified Concourse sidebar + `Sidings (N)` section, delete duplicate topbar `← Concourse` button.
  - Above-the-fold `>= 1100px` `.band-pair-wide`: Left compact Siding Summary `.dense-table` (`SIDINGS`, `OPEN`, `TOTAL`, `MISSING REPO` with `.num-col` and `no data` fallback) + status tabs + FTS5 search; Right conditional GitHub Upstream / missing-repo setup disclosure preserving `POST /ui/github/enable`, `POST /ui/sidings/{slug}/repo`, `Re-check`, fallback URL, and `--read-only` disables.
  - Single-fact `.dense-table`: `ID`, `SIDING` (omitted when `SelectedSource != ""` and promoted into heading), `STATUS`, `KIND`, `PRIO`, `FRICTION / REPRO`, `REPLIES` (`—` when 0), `UPDATED`, `REPORTER`, plus `.table-legend` and narrow-viewport `.upstream-repo-form` stack rules.
- **Preconditions:** `ui-2` landed; `internal/web/templates/external.html` matches the map.
- **Tests first:** Add `TestSidingsDenseTableAndConstantColumnOmission` in `internal/web/embed_test.go` asserting:
  1. `/sidings` (unfiltered) renders dedicated single-fact headers (`ID`, `SIDING`, `STATUS`, `KIND`, `PRIO`, `FRICTION / REPRO`, `REPLIES`, `UPDATED`, `REPORTER`) and unified sidebar links (`Roadmap & Docs`, `Outbox`).
  2. `/sidings?source=podman` omits the constant `SIDING` column and promotes `podman` into the heading.
  3. Unavailable `ExternalSummary` renders `no data` instead of `0`.
  - Red command: `go test -timeout 60s -run TestSidingsDenseTableAndConstantColumnOmission ./internal/web/...`
- **Change:**
  - `internal/web/templates/external.html`, `internal/web/static/style.css`: apply unified sidebar, side-by-side summary + upstream band, dense sidings table, and narrow-viewport form stacking; delete middle-dot soups in section header and disclosure summary.
  - `internal/web/embed_test.go`: update `TestRenderExternalAndTicketUpstreamHappyPath` if any class changed, keeping all `gh` install/auth/enable/repo/read-only assertions intact.
- **Gates:**
  - `go test -timeout 60s ./internal/web/...`
  - `just check-fast`
- **Fences:** `internal/web/templates/external.html`, `internal/web/static/style.css`, `internal/web/embed_test.go` (tier-3 reminder).
- **Commit message:** `feat(web): overhaul sidings view with side-by-side summary band and dense table`
- **Report:** Paste the red test output, the green test + `just check-fast` output, and any cosmetic line drift encountered.
- **Criteria:**
  - **c1:** `external.html` uses the unified sidebar, side-by-side summary + upstream setup band, single-fact columns, and omits the constant `SIDING` column when filtered to one source.
  - **c2:** `TestSidingsDenseTableAndConstantColumnOmission`, `TestRenderExternalAndTicketUpstreamHappyPath`, and empty-state tests pass.

### Task ui-6: Outbox Approval Console Dense Overhaul (`outbox.html`)

- **After:** ui-2
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Implement [`§4.5`](./dense-operator-web-ui.md#45-pending-external-outbox--outboxhtml) (`D-UI8`): unified sidebar, above-the-fold `>= 1100px` `.band-pair-wide` pairing the 6-Gate Queue Summary `.dense-table` (`GATE`, `PENDING`, `JUMP`) with the compact Session & Safety Status panel (`Human Auth` unlocked/locked + `Write Mode` writable/`--read-only` with copyable host commands).
  - Replace full-width `.outbox-card` stacks with compact per-gate `.dense-table` sections (PR Actions, Gate 1 Admit, Gate 3 Build, Gate 5/6 Replies & Close, Bridge Outbox, Policy Proposals) using dedicated single-fact columns, `72ch`-bounded collapsible Markdown previews/editors, and high-contrast exception badges (`FAILED`, `STALE`) while deleting constant per-row `QUARANTINED`/`AWAITING BUILD APPROVAL`/`PENDING` badges and middle-dot soups (`Reporter · Provenance`, `Author · cN`).
  - Preserve 100% of existing POST action URLs, hidden inputs (`redirect`), `--read-only` disable guards, `v2` consumer Bridge Outbox action stripping, empty-state copy, and Rule 7 narrow action-bar wrapping.
- **Preconditions:** `ui-2` landed; `internal/web/templates/outbox.html` matches the map.
- **Tests first:** Add `TestOutboxDenseGateSummaryAndTables` in `internal/web/embed_test.go` asserting:
  1. Rendered `/outbox` includes unified sidebar links (`Roadmap & Docs`, `Sidings`), the 6-Gate Summary table with dedicated `GATE` / `PENDING` headers, and side-by-side `.band-pair-wide` with auth/read-only status.
  2. Gate 1/3/5/6, Bridge, Policy, and PR tables render dedicated column headers without `Reporter · Provenance` or `Author · c1` middle-dot soup and without constant per-row `QUARANTINED` badge repetition.
  3. All 13 POST form actions and `--read-only` / `v2` consumer guards remain intact.
  - Red command: `go test -timeout 60s -run TestOutboxDenseGateSummaryAndTables ./internal/web/...`
- **Change:**
  - `internal/web/templates/outbox.html`, `internal/web/static/style.css`: refactor into unified sidebar, side-by-side summary + safety band, and compact per-gate `.dense-table` layouts including `prActionCard` row template and narrow stacking rules.
  - `internal/web/embed_test.go`, `internal/web/bridge_outbox_test.go`, `internal/web/pr_actions_test.go`: update markup assertions to the dense table structure without relaxing any security, stale-SHA, or read-only check.
- **Gates:**
  - `go test -timeout 60s ./internal/web/... ./internal/server/... -run 'Test.*(Outbox|Bridge|PRAction|Consumer)'`
  - `just check-fast`
- **Fences:** `internal/web/templates/outbox.html`, `internal/web/static/style.css`, `internal/web/embed_test.go`, `internal/web/bridge_outbox_test.go`, `internal/web/pr_actions_test.go` (tier-3 reminder).
- **Commit message:** `feat(web): overhaul outbox console with gate summary band and dense approval tables`
- **Report:** Paste the red test output, the green test + `just check-fast` output, and any cosmetic line drift encountered.
- **Criteria:**
  - **c1:** `outbox.html` renders the side-by-side 6-Gate Summary + Session/Safety band and compact per-gate approval tables with zero middle-dot metadata soup or constant gate-badge repetition.
  - **c2:** All Outbox, Bridge Outbox (`v2` consumer stripping), PR Action stale/edit/dismiss, and `--read-only` tests pass.

### Task ui-7: Surveys, Roadmap & Docs, and Feedback Dense Overhaul (`surveys.html`, `roadmap.html`, `feedback.html`)

- **After:** ui-2
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - **Surveys ([`§4.4`](./dense-operator-web-ui.md#44-fleet-surveys--surveyshtml), `D-UI7`):** Unified sidebar; delete redundant middle-dot `.band-meta` and constant per-row `SURVEY` pill; replace `.surveys-list` cards with `.dense-table.surveys-table` (`ID`, `SPONSOR`, `STATUS` — kept visible on every `/surveys?status=` tab because each tab filters a multi-status lifecycle bucket, e.g. `paused` mixes `paused` and non-terminal `draft` surveys — `SURVEY` + collapsible target-chip drawer, `RESP` — or `no data` when `.CommentsUnavailable` — `ACK`, `PEND`, `SKIP`, `PROGRESS` `72px` `.bar-inline` or `no data` when 0 targets, `UPDATED`).
  - **Roadmap & Docs ([`§4.6`](./dense-operator-web-ui.md#46-roadmap--docs--roadmaphtml), `D-UI9`):** Unified sidebar + working `#theme-toggle` JS + brand SVG icon; compact single-row Publication/Verification header strip preserving exact `verify-verified` / `verify-failed` / `verify-unrecorded` separation and zero age-derived staleness wording; side-by-side `>= 1100px` `.band-pair-wide` with Entries `.dense-table` (`ENTRY`, `SECTION`, `STATUS`, `VISIBILITY`, `TICKET`, `ORIGIN`) and Docs `.dense-table` (`PATH`, `TITLE`, `VISIBILITY`, wrapping long paths cleanly on narrow viewports); fix hardcoded `alpha` in empty state (`roadmap.html:119`) to `{{.Slug}}`.
  - **Feedback ([`§4.7`](./dense-operator-web-ui.md#47-send-feedback--feedbackhtml), `D-UI10`):** Unified sidebar (delete duplicate topbar `← Concourse` / `Sidings` buttons), switch `.main-content` to `.main-canvas`, add side-by-side `>= 1100px` `.band-pair-wide` (capped at `1040px`) pairing the compact Feedback Composer (`Title` + `Kind` row collapsing at `<= 640px`, `Body`, `Approve & Submit` + live GitHub fallback link) with a dedicated Delivery Status `.dense-table` (`CHECK` | `STATUS`, honest `no data` when `GitHubStatus == nil`).
- **Preconditions:** `ui-2` landed; `surveys.html`, `roadmap.html`, `feedback.html` match the map.
- **Tests first:** Add `TestSurveysRoadmapFeedbackDenseTables` in `internal/web/embed_test.go` asserting:
  1. `surveys.html` renders `.surveys-table` with dedicated `RESP`/`ACK`/`PEND`/`SKIP`/`PROGRESS`/`UPDATED` headers, `.bar-inline`, zero `responded · acked · pending` soup, and `no data` for 0-target surveys.
  2. `roadmap.html` includes full unified sidebar, `#theme-toggle` click handler JS, separate Publication + Verification strip, side-by-side Entries & Docs `.dense-table`, and uses actual `.Slug` (never hardcoded `alpha`) in empty state.
  3. `feedback.html` uses `.main-canvas`, `.band-pair-wide`, Delivery Status `.dense-table`, and omits duplicate topbar `← Concourse`/`Sidings` links.
  - Red command: `go test -timeout 60s -run TestSurveysRoadmapFeedbackDenseTables ./internal/web/...`
- **Change:**
  - `internal/web/templates/surveys.html`, `internal/web/templates/roadmap.html`, `internal/web/templates/feedback.html`, `internal/web/static/style.css`: apply the three page overhauls and their Rule 7 narrow-viewport collapse rules.
  - `internal/web/embed_test.go`: update `TestRenderSurveysAndTicketScorecard`, `TestSurveysVerticalAlignmentMarkupAndCSS`, `TestRenderSurveysPausedDraftAndSkipped`, and `TestRenderRoadmapShowsEntriesDocsAndSeparateStatus` for the new dense table markup while preserving every behavioral and status-separation invariant.
  - `internal/server/server_test.go`: update only the `/surveys` HTML assertions in `TestWebSurveysUXAndFollowups` (replace the removed prose tally checks `<strong>1/3</strong> responded`, `<strong>1</strong> acked`, `<strong>1</strong> pending` with dense `.surveys-table` header/count and `.bar-inline` progress assertions, leaving the `/` and `/tickets/{id}` sections untouched) and `TestWebSurveysPausedDraftAndActiveStrip` (replace the deleted `.band-meta` middle-dot string `1 active · 2 paused · 1 completed · 4 total` with assertions on the four status-tab counts `Active 1`, `Paused 2`, `Completed 1`, `All 4` while preserving the `status-paused`, `pill-draft`, and `chip-skipped` assertions on `/surveys?status=paused`).
- **Gates:**
  - `go test -timeout 60s ./internal/web/... ./internal/server/... -run 'Test.*(Survey|Roadmap|Feedback)'`
  - `just check-fast`
- **Fences:** `internal/web/templates/surveys.html`, `internal/web/templates/roadmap.html`, `internal/web/templates/feedback.html`, `internal/web/static/style.css`, `internal/web/embed_test.go`, `internal/server/server_test.go` (tier-3 reminder).
- **Commit message:** `feat(web): overhaul surveys, roadmap, and feedback pages with dense tables and unified shell`
- **Report:** Paste the red test output, the green test + `just check-fast` output, and any cosmetic line drift encountered.
- **Criteria:**
  - **c1:** `surveys.html` replaces stretched cards with a dense tabular view (`72px` inline bars, dedicated count headers, collapsible targets), and both `internal/web/embed_test.go` and the `/surveys` HTTP assertions in `internal/server/server_test.go` pass against the dense markup.
  - **c2:** `roadmap.html` restores unified sidebar + working theme JS, renders side-by-side Entries/Docs tables with separated verification status, and fixes the hardcoded `alpha` slug bug.
  - **c3:** `feedback.html` uses `.main-canvas` with side-by-side Composer + Delivery Status table fitting above the `1280×800` fold.

### Task ui-7b: Operator Density Polish — Full-Width Canvas, Compact Single-Line Sidebar with Active-vs-All Collapse, and Hyper-Dense Dispatch/Sidings Tables

- **After:** ui-3, ui-5, ui-7
- **Seat:** tricky
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Implement operator revisions `D-UI1b` and `D-UI4b` from [`dense-operator-web-ui.md`](./dense-operator-web-ui.md):
    1. **Full-width `.main-canvas` (zero dead side gutters):** Remove `max-width: 1440px` and `margin: 0 auto` from `.main-canvas` in `internal/web/static/style.css` so the operator concourse fills the full viewport width cleanly (`width: 100%; padding: 12px 18px 24px;`). Keep prose/empty-state/form blocks bounded (`72ch` / `640px`) and keep `.bar-inline` / sparklines at `72px`.
    2. **Dense single-line left sidebar + Active/Frequent vs. All Lines collapse (`> 10` projects):**
       - Tighten `.sidebar` (`padding: 0.5rem 0.45rem 1.25rem; gap: 0.55rem;`), `.sidebar-section { gap: 1px; }`, and `.nav-item` (`padding: 0.22rem 0.45rem; font-size: 0.82rem; border-radius: 4px; gap: 0.35rem;`).
       - Replace the 2-line `.nav-name-stack` + `.nav-slug` vertical stack on adopted project rows across all 7 templates with a crisp single-line `.nav-name` (preserving `{{.Slug}}` in the `title` tooltip so rows are ~24px tall instead of ~44px).
       - In `SidebarData` (`internal/web/embed.go`), add pure helper partitioning when `len(AdoptedProjects) > 10`: `TopProjects` (always includes `SelectedProj` if adopted, plus top active lines ranked by `OpenCount + OutgoingOpenCount`, capped to 8–10 rows) and `OtherProjects` (the quiet remainder). Across all 7 templates, when `OtherProjects` is non-empty, render `TopProjects` first, followed by a compact `<details class="sidebar-all-lines"><summary>All lines (+{{len .Sidebar.OtherProjects}} more)</summary>...</details>` and a lightweight inline `<input type="search" class="sidebar-filter" placeholder="Filter lines…">` with tiny vanilla JS that filters both lists and auto-opens `<details>` on query. When `len(AdoptedProjects) <= 10`, render flat without extra chrome.
    3. **Hyper-compact Dispatch (`board.html`) & Sidings (`external.html`) tables — ~2× more tickets visible:**
       - Switch `.dispatch-table` (Dispatch, Recently Cleared, Outgoing) and `.sidings-table` from bloated percentage-width columns (`id 13%`..`reporter 10%`) to `table-layout: auto` with shrink-to-fit (`width: 1%; white-space: nowrap;`) metadata tracks and `width: 100%` primary `DISPATCH` / `FRICTION / REPRO` title column, with tight `padding: 0.22rem 0.45rem`.
       - Collapse `STATUS` + `KIND` + non-normal `PRIO` into ONE tight shrink-to-fit `STATE` column (`display: inline-flex; align-items: center; gap: 3px; white-space: nowrap;` rendering status pill + compact kind tag + priority chip only when `priority != "normal"`), eliminating the wide `KIND` and mostly-empty `PRIO` columns.
       - Remove the wide `REPLIES` column and restore the compact inline speech-bubble reply counter (`<span class="reply-pill" title="{{.CommentCount}} replies">` with a crisp `12px` inline speech-bubble SVG + tabular count, rendered only when `CommentCount > 0`) right inside the `DISPATCH` / `FRICTION / REPRO` cell.
       - Render `<span class="dispatch-flags">` ONLY when at least one sub-badge (survey, severity, quarantine, trust, sensitivity) is present so ordinary rows have zero blank extra line height.
- **Preconditions:** Tasks `ui-3`, `ui-5`, and `ui-7` landed.
- **Tests first:** Update `internal/web/embed_test.go` (`TestDenseOperatorCSSPrimitivesAndTokenParity`, `TestBoardDenseLayoutAndDeletionPass`, `TestSidingsDenseTableAndConstantColumnOmission`) and add `TestSidebarActiveVsAllLinesPartition` covering `<= 10` flat vs `> 10` partitioned sidebar (including selected quiet project promotion) and inline `.reply-pill` rendering; run `go test -timeout 60s ./internal/web/...` and observe red before editing CSS/templates.
- **Change:**
  - `internal/web/static/style.css`: remove `.main-canvas` `max-width: 1440px; margin: 0 auto;`, tighten `.sidebar` / `.nav-item` / `.sidebar-all-lines` / `.sidebar-filter`, switch `.dispatch-table` and `.sidings-table` to shrink-to-fit `1%` metadata + `100%` title + `.state-cluster` + `.reply-pill`.
  - `internal/web/embed.go`: add pure `TopProjects` / `OtherProjects` sidebar partitioning helper (`PartitionSidebarProjects`) and wire into `SidebarData`.
  - `internal/web/templates/board.html`, `internal/web/templates/external.html`, `internal/web/templates/ticket.html`, `internal/web/templates/surveys.html`, `internal/web/templates/outbox.html`, `internal/web/templates/roadmap.html`, `internal/web/templates/feedback.html`: single-line compact sidebar + `OtherProjects` disclosure + inline filter; compact `STATE` cluster + inline `.reply-pill` + conditional `.dispatch-flags` on `board.html` and `external.html`.
  - `internal/web/embed_test.go`, `internal/web/board_perf_test.go`: update tests and board render snapshot for the revised full-width, dense-sidebar, shrink-to-fit compact dispatch/sidings markup.
- **Gates:**
  - `go test -timeout 60s ./internal/web/... ./internal/server/...`
  - `just check-fast`
- **Fences:** `internal/web/static/style.css`, `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/board_perf_test.go`, `internal/web/templates/board.html`, `internal/web/templates/external.html`, `internal/web/templates/ticket.html`, `internal/web/templates/surveys.html`, `internal/web/templates/outbox.html`, `internal/web/templates/roadmap.html`, `internal/web/templates/feedback.html` (tier-3 reminder).
- **Commit message:** `feat(web): remove side gutters, tighten sidebar with active-vs-all collapse, and compact dispatch rows`
- **Report:** Paste red test output, green `go test` + `just check-fast` output, and confirm row/column count reduction on `board.html` and `external.html`.
- **Criteria:**
  - **c1:** `.main-canvas` has no `max-width: 1440px` side-gutter cap and fills the viewport cleanly while prose/empty-state blocks stay bounded.
  - **c2:** All 7 templates render compact single-line sidebar rows (no 2-line `.nav-slug` stack) and partition `> 10` adopted projects into active/top lines + collapsible `<details class="sidebar-all-lines">` with inline `Filter lines…` search (flat when `<= 10`).
  - **c3:** `board.html` and `external.html` use shrink-to-fit `1%` metadata tracks + `100%` title column, compact `STATE` cluster (eliminating separate `KIND` and `PRIO` columns), inline speech-bubble `.reply-pill` (eliminating the wide `REPLIES` column), and conditional `.dispatch-flags` with all web/server tests passing.

### Task ui-8: Dual-Viewport & Dual-Theme Contract Tests and Verification Script

- **After:** ui-3, ui-4, ui-5, ui-6, ui-7, ui-7b
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Implement [`§5`](./dense-operator-web-ui.md#5-dual-viewport-and-dual-theme-verification-contract) (`D-UI11`), verify every per-page Rule 7 check in [`§4`](./dense-operator-web-ui.md#4-per-page-dense-operator-audit-and-target-specifications), and fix the concrete template/CSS conformance gaps caught by the new suite rather than landing red or weakening the contract:
    1. **Deterministic Go DOM/CSS contract test suite (`internal/web/dense_ui_contract_test.go`):** runs in `just check-ci` without any browser binary, asserting across all 7 pages: unified dense single-line sidebar + working `#theme-toggle` script, Dark + Light CSS variable completeness (allowing only JS-driven `--flap-delay` / `--flap-dur` and theme-agnostic spacing/font tokens), explicit `1100px`/`860px`/`640px` breakpoints and full-width `.main-canvas` (`width: 100%`, zero `max-width: 1440px` gutter cap), `64–88px` inline bars, `tabular-nums` on `.num-col`, matching `<th>`/`<td>` counts on every `.dense-table`, no combined multi-fact slash headers (`ID / LINE`, `STATUS / META`, `ID / SOURCE` — single-column labels `FRICTION / REPRO` and `PR / REF` remain valid), inline `.reply-pill` on dispatch/sidings rows (no wide `REPLIES` column), zero middle-dot metadata soup inside `<td>` or metric containers, constant column omission on filtered views, zero `0/0` fractions, and honest `no data` / `—` + `.table-legend` rendering.
    2. **Opt-in headless browser geometry verification script (`scripts/verify-web-ui-viewports.sh`) and strict fold measurement (`scripts/web-ui-density-metrics.mjs`):**
       - Tighten `aboveFoldRows` in `scripts/web-ui-density-metrics.mjs` from `rect.bottom <= vh + 8` to strict `rect.bottom <= vh` (`rect.top >= 0 && rect.top < vh && rect.bottom <= vh`) so `visible_rows_above_fold` strictly counts only rows whose bottom edge sits at or above `y = vh` (`y <= 800` at `1280×800`) without an `8px` below-the-fold tolerance.
       - `scripts/verify-web-ui-viewports.sh` seeds a temporary demo store (`flapboard seed-demo`), launches `flapboard serve --read-only`, and drives `scripts/web-ui-density-metrics.mjs` across all 7 routes (`/`, `/tickets/{id}`, `/sidings`, `/surveys`, `/outbox`, `/roadmap`, `/feedback`) at `1280×800`, `1440×900`, `1920×1080`, and `390×844` in both Softened Dark and Warm Limestone Light themes (asserting complete route × viewport × theme coverage, zero horizontal overflow, and `visible_rows_above_fold >= 6` on `/` at `1280×800`; exiting `0` with clear setup hints when Chromium/Chrome or Node is absent).
    3. **Template & CSS conformance fixes revealed by the contract suite and viewport verifier (in scope for this task):**
       - **Eliminate `0/0` fractions (`board.html`, `surveys.html`):**
         - `internal/web/templates/board.html`: in `.flow-bar-wrap`, when `.Flow.TotalCount == 0` (and not `.FlowUnavailable`), render `<span class="val-nodata">no data</span>` instead of `0/0 cleared` and omit the empty `.flow-bar`; in `.active-surveys-strip` (`.survey-frac-text`), when `.Progress.TotalTargets == 0`, render `<span class="val-nodata">no data</span>` instead of `0/0`.
         - `internal/web/templates/surveys.html`: in the `RESP` `<td>`, guard `eq .Progress.TotalTargets 0` identically to `PROGRESS` (`{{if or $.CommentsUnavailable (eq .Progress.TotalTargets 0)}}<span class="val-nodata">no data</span>{{else}}{{.Progress.RespondedCount}}/{{.Progress.TotalTargets}}{{end}}`) so zero-target surveys never emit `0/0`.
       - **Always pair `val-absent` (`—`) tables with `.table-legend` (`board.html`, `outbox.html`) and align `line-context-table` (`board.html`):**
         - `internal/web/templates/board.html`: render a compact `<div class="table-legend">` directly beneath `health-table` (e.g. `— = no trend data`, `no data = metric unavailable`) so empty-board renders displaying `—` in `health-table` always include a `.table-legend`. Give `line-context-table` (when `.SelectedDetail != nil`) an explicit `<thead>` (`DIRECTION` | `OPEN` | `TOTAL` with `.num-col`) and separate `OPEN`/`TOTAL` cells with zero `open · total` middle-dot soup.
         - `internal/web/templates/outbox.html`: render a compact `<p class="table-legend">` directly beneath `.band-pair-wide.outbox-band` (e.g. `— = none pending or not applicable`, `no data = metric unavailable`) so `gate-summary-table` and `safety-table` always carry a `.table-legend` even when all gate queues are empty.
       - **Meet `>= 6` visible dispatch rows strictly above the fold (`rect.bottom <= 800`) on `/` at `1280×800` (`board.html`, `style.css`):**
         - Compact vertical chrome above `.dispatch-table tbody` on the Concourse board so at least 6 dispatch rows sit strictly within `y <= 800` (`visible_rows_above_fold >= 6` under strict `rect.bottom <= vh`) at `1280×800` on `flapboard seed-demo` in both Dark and Light themes: tighten `.solari-bar` (`<= 34px` height), `.main-canvas` / `.band` vertical spacing, `.concourse-panel-head`, `.health-table th/td` padding, `.concourse-context-body` / `.waiting-chips` / `.active-surveys-strip` spacing (keeping the right context panel compact so it does not push `.band-pair-wide` taller than `health-table`), and keep the Dispatch heading + `.toolbar` compact on a single row at `1280px` width without wrapping.
         - Update the pinned SHA-256 digest in `internal/web/board_perf_test.go` (`TestRenderBoardOutput`) to match the verified `board.html` output while keeping `TestBoardTemplateBindsRepeatedFields` green (do not introduce `.Ticket.`, `$.FilterURLs`, or `$.Selected` reflective chains).
- **Preconditions:** Tasks `ui-3` through `ui-7b` all landed.
- **Tests first:** Write `internal/web/dense_ui_contract_test.go` and `scripts/verify-web-ui-viewports.sh` (after tightening `aboveFoldRows` to `rect.bottom <= vh` in `scripts/web-ui-density-metrics.mjs`) covering all 7 templates and CSS/viewport invariants; run `go test -timeout 60s -run TestDenseOperatorUIContract ./internal/web/...` (and `scripts/verify-web-ui-viewports.sh` if Chromium + Node are present) to confirm the conformance gaps fail red before applying the template/CSS fixes.
- **Change:**
  - `internal/web/dense_ui_contract_test.go` (new): comprehensive Go HTML + CSS contract suite covering all 7 dense-operator-ui rules across all 7 pages.
  - `scripts/web-ui-density-metrics.mjs`: tighten `aboveFoldRows` from `rect.bottom <= vh + 8` to strict `rect.bottom <= vh` so `visible_rows_above_fold` strictly enforces `y <= 800` at `1280×800`.
  - `scripts/verify-web-ui-viewports.sh` (new, `chmod +x`): seeds temporary store, launches `flapboard serve --read-only`, runs dual-viewport/dual-theme geometry & coverage checks across all 7 routes via `scripts/web-ui-density-metrics.mjs` if Chromium + Node are available (or prints clean skip/setup instructions), and tears down the temporary server cleanly on `EXIT`.
  - `internal/web/templates/board.html`, `internal/web/templates/surveys.html`, `internal/web/templates/outbox.html`, `internal/web/static/style.css`: apply the `0/0` guards, `.table-legend` footnotes, `line-context-table` header/cell cleanup, and `1280×800` board fold-density tightening specified above.
  - `internal/web/board_perf_test.go`: update `TestRenderBoardOutput` SHA-256 snapshot after `board.html` changes.
  - `internal/web/embed_test.go`: update any existing test assertion affected by the template/CSS fixes, if needed.
- **Gates:**
  - `go test -timeout 60s -run TestDenseOperatorUIContract ./internal/web/...`
  - `go test -timeout 60s ./internal/web/...`
  - `sh -n scripts/verify-web-ui-viewports.sh`
  - `scripts/verify-web-ui-viewports.sh`
  - `just check-ci`
- **Fences:** `internal/web/dense_ui_contract_test.go`, `scripts/web-ui-density-metrics.mjs`, `scripts/verify-web-ui-viewports.sh`, `internal/web/templates/board.html`, `internal/web/templates/surveys.html`, `internal/web/templates/outbox.html`, `internal/web/static/style.css`, `internal/web/board_perf_test.go`, `internal/web/embed_test.go` (tier-3 reminder).
- **Commit message:** `test(web): add dense operator UI contract suite, viewport script, and template conformance fixes`
- **Report:** Paste the `TestDenseOperatorUIContract`, `sh -n`, `scripts/verify-web-ui-viewports.sh` (or skip message if Chromium/Node is absent), updated `TestRenderBoardOutput` digest, and `just check-ci` outputs.
- **Criteria:**
  - **c1:** `internal/web/dense_ui_contract_test.go` enforces all 7 `dense-operator-ui` rules and Dark + Light CSS token parity across all 7 templates inside `just check-ci`, with zero `0/0` fractions on `board.html`/`surveys.html`, `.table-legend` paired with every table rendering `—` on `board.html`/`outbox.html`, and `line-context-table` using dedicated header columns without middle-dot soup.
  - **c2:** `scripts/web-ui-density-metrics.mjs` enforces strict `rect.bottom <= vh` for `visible_rows_above_fold`, and `scripts/verify-web-ui-viewports.sh` passes shell syntax validation and verifies all 7 pages at `1280×800`, `1440×900`, `1920×1080`, and `390×844` across Dark and Light themes against a seeded demo store — including `visible_rows_above_fold >= 6` (strictly `<= 800`) on `/` at `1280×800` and zero horizontal overflow (exiting cleanly with instructions if no browser binary is installed).
  - **c3:** `TestRenderBoardOutput` (updated SHA-256 snapshot), `TestBoardTemplateBindsRepeatedFields`, and `just check-ci` all pass cleanly.

---

## Ships with

- **Unit & contract tests:**
  - `TestDenseOperatorCSSPrimitivesAndTokenParity` (`ui-1`), `TestHonestAbsenceFormattingHelpers` + `TestWebHandlersPopulateUnifiedSidebarAndAvailability` (`ui-2`), `TestBoardDenseLayoutAndDeletionPass` (`ui-3`), `TestTicketDetailDenseLayoutAndConsolidatedInspector` (`ui-4`), `TestSidingsDenseTableAndConstantColumnOmission` (`ui-5`), `TestOutboxDenseGateSummaryAndTables` (`ui-6`), `TestSurveysRoadmapFeedbackDenseTables` (`ui-7`), and `TestDenseOperatorUIContract` (`ui-8`).
- **Tests that will break and must be rewritten to the new dense markup (never reverted to cards):**
  - `TestRenderBoardOutput` in [`internal/web/board_perf_test.go`](../../internal/web/board_perf_test.go) (SHA-256 snapshot update in `ui-3`).
  - `TestSurveysVerticalAlignmentMarkupAndCSS` and card-class assertions in [`internal/web/embed_test.go`](../../internal/web/embed_test.go), plus the `/surveys` prose-tally and deleted `.band-meta` middle-dot assertions in `TestWebSurveysUXAndFollowups` and `TestWebSurveysPausedDraftAndActiveStrip` in [`internal/server/server_test.go`](../../internal/server/server_test.go) (`ui-7`).
  - Any old `.board-head` / `.inspector-card` / `.outbox-card` selector assertions in [`internal/web/ticket_inspector_test.go`](../../internal/web/ticket_inspector_test.go), [`internal/web/github_badges_test.go`](../../internal/web/github_badges_test.go), [`internal/web/pr_actions_test.go`](../../internal/web/pr_actions_test.go), and [`internal/web/bridge_outbox_test.go`](../../internal/web/bridge_outbox_test.go).
- **Operational & script surface:** `scripts/verify-web-ui-viewports.sh` for repeatable dual-viewport/dual-theme visual checks against `flapboard seed-demo`.
- **Cheap and yours:**
  - Whether shared sidebar/topbar markup is extracted into an embedded `_shell.html` partial parsed by `Renderer` or kept inline per template (advice: extract `_shell.html` in `ui-1`/`ui-2` so sidebar drift becomes mechanically impossible, making sure `--dev` reload re-parses it).
  - Exact HTML `<table>` vs. semantic ARIA CSS-grid `role="table"` for clickable row navigation on `board.html` (advice: real `<table>` everywhere; `tr[data-href]` handles row click navigation cleanly).
  - Exact `ch` / `px` widths of individual fixed columns within the design's `64–88px` bar and full-width `.main-canvas` constraints.

## Don't

- Don't edit `internal/server/roadmap_api.go` for HTML sidebar plumbing — `handleWebRoadmap` lives in `internal/server/server.go:3693`.
- Don't add Playwright, Puppeteer, Node, Tailwind, or any npm/JS build toolchain to the repository (`//go:embed` single-binary builds must remain zero-Node).
- Don't render genuine measured `0` counts (e.g., `0 open` on an active queue with a healthy DB) as `no data`; reserve `no data` strictly for unavailable/failed/uninstrumented metrics and zero-denominator progress bars.
- Don't merge roadmap Publication (`PublishedAt`, `ContentHash`) and Verification (`verify-verified`/`verify-failed`/`verify-unrecorded`) or add age-derived "stale" copy ([`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md) forbids it).
- Don't drop `BroadcastChannel` SSE leader leases, logo wiggle reduced-motion guards, or any `--read-only` / `requireHumanApproval` / `v2` consumer guard.

## Verification Commands

```bash
go test -timeout 60s ./internal/web/...
go test -timeout 60s ./internal/server/...
just check-fast
just check-ci
sh -n scripts/verify-web-ui-viewports.sh
```

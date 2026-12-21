---
title: "Dense Operator Web UI: Density, Viewport, and Theme Verification"
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: 7281d25
covers:
  - scripts/web-ui-density-metrics.mjs
  - scripts/web-ui-density-baseline.json
  - scripts/web-ui-density-baseline-stress.json
  - scripts/web-ui-density-metrics.test.mjs
  - frontend/.storybook/preview.tsx
  - frontend/src/design-system/design-system.test.tsx
  - Justfile
  - tools/gate/checks/go-heavy.json
tags: [web-ui, density, viewports, themes, storybook, verification]
summary: "How Flapboard verifies all seven Web UI routes across four viewports and two themes using automated CI checks, Storybook presets, and the 56-check Chromium CDP density probe with principal-work-surface geometry budgets on demo and stress fixtures."
---

# Dense Operator Web UI: Density, Viewport, and Theme Verification

**Status:** Measured 2026-12-20 against base `7281d25`. The probe's budgets were not all met at that base; see [Current Values](#current-values).

Flapboard enforces multi-viewport and dual-theme conformance through two complementary layers: deterministic CI checks (`just frontend-check`, `just storybook-build`, and Node unit tests) that run without a browser, and a zero-dependency Chromium CDP collector (`scripts/web-ui-density-metrics.mjs`) that measures real rendered geometry across all 56 route × viewport × theme combinations. Chromium is never run by `just check-ci`.

## Layer 1: Deterministic CI and Storybook Workbench

- **Frontend check (`just frontend-check`):** Runs `npm run check -w frontend` (Prettier formatting check, ESLint, TypeScript `tsc -b`, Vitest component and page suites across `frontend/src/design-system/` and `frontend/src/pages/`, and production Vite build).
- **Storybook audit workbench (`just storybook` / `just storybook-build`):** Exposes every design-system primitive and page story with a Dark/Light theme toolbar decorator and four operator viewport presets (`desktop1280`, `desktop1440`, `desktop1920`, `mobile390`) in `frontend/.storybook/preview.tsx`. `just check-ci` (`Justfile` and `tools/gate/checks/go-heavy.json`) executes `lint-ci`, `test`, `frontend-check`, and `storybook-build`.
- **Density collector unit suite (`scripts/web-ui-density-metrics.test.mjs`):** Runs 57 `node:test` cases without spawning Chromium. They cover ticket-path discovery, readiness waits, overflow and theme-mismatch rejection, duplicate/missing combination checks, the explicit `ROUTE_SURFACE_SELECTORS` map, every [§11.3](../../design/web-ui-parity-recovery.md#113-part-density-gates--principal-work-surface-geometry-and-density-gates) numeric budget boundary (pass and fail), and the baseline anti-gaming checks, including the audit's synthetic 1-column / 0-title-width / 0-fact candidate, which must fail `compareToBaseline`.

## Layer 2: Rendered Chromium CDP Density Probe

`scripts/web-ui-density-metrics.mjs` drives headless Chromium over raw CDP against a running `flapboard serve --read-only` instance seeded with `flapboard seed-demo`:

```bash
# demo fixture (default), against the demo baseline
node scripts/web-ui-density-metrics.mjs \
  --base-url http://127.0.0.1:<port> --token "" --fixture demo \
  --baseline scripts/web-ui-density-baseline.json \
  --fail-on-regression --geometry-gates \
  --out-json /tmp/metrics.json --screenshots-dir /tmp/shots

# stress fixture, against the stress baseline
flapboard seed-demo --profile stress --at 2026-12-20T12:00:00Z
node scripts/web-ui-density-metrics.mjs \
  --base-url http://127.0.0.1:<port> --token "" --fixture stress \
  --baseline scripts/web-ui-density-baseline-stress.json \
  --fail-on-regression --geometry-gates --out-json /tmp/metrics-stress.json
```

`--fixture` accepts `demo` or `stress` and is recorded in the report. `--token ""` is needed when `FLAPBOARD_TOKEN` in the environment belongs to a different identity than the server. `--geometry-gates` is implied by `--fail-on-regression`.

### Principal Work Surfaces (`ROUTE_SURFACE_SELECTORS`)

Each route measures only its own principal work surface, never a generic `.dense-table tbody tr` lookup:

| Route | Rows counted (`total_primary_rows` / `visible_rows_above_fold`) |
| :--- | :--- |
| `board` | `:scope > tbody > tr` of `table.ds-dispatch` with `aria-label="Dispatch tickets"` |
| `ticket` | `.comment-thread .comment` |
| `sidings` | `:scope > tbody > tr` of `table.ds-dispatch` with `aria-label="Siding tickets"` |
| `surveys` | `:scope > tbody > tr` of `table.dense-table` whose `:scope > caption` is `Fleet surveys` |
| `outbox` | `li.outbox-row` |
| `roadmap` | `:scope > tbody > tr` of `table.dense-table` whose caption starts with `Roadmap entries for ` or `Registered docs for ` |
| `feedback` | `:scope > tbody > tr` of `table.dense-table` whose caption is `Delivery status` |

Row selection is scoped to the matched table's direct body rows, so nested response tables (for example the expandable survey responses) never inflate the count. The probe also measures a required primary region per route (`primary_region_visible`).

### Route Selection and Readiness Protocol

1. **Seven routes, no silent drops:** Probes `board` (`/`), `ticket` (reusing the `/tickets/...` route recorded in `--baseline` when provided, or discovering the first `DisplayID` from `/v1/ui/board`), `sidings`, `surveys`, `outbox`, `roadmap`, and `feedback`. If neither baseline nor board yields a ticket path, the probe throws rather than silently measuring fewer routes.
2. **Pre-load theme injection:** Sets `localStorage["flapboard-theme"]` to `dark` or `light` before document scripts execute, avoiding mid-navigation reloads.
3. **Document-scoped readiness (`READY_TIMEOUT_MS`):** Waits until every `GET /v1/ui/` request issued by the measured document finishes with at least one `200`, zero pending or failed requests remain, no `[aria-busy="true"]` placeholder is present, and a `[data-theme]` element matches the requested theme. A `/v1/ui/` request that starts during the measurement discards that row with an explicit "readiness changed during the probe" error. Discarded rows are never gated as passes.

### Pass/Fail and Baseline Regression Gates

Every run enforces these hard gates automatically:

- Exact combination count (`56` for 7 routes × 4 viewports × 2 themes) with every `(route, viewport, theme)` present once and zero duplicates.
- Zero readiness or runtime errors.
- Rendered `[data-theme]` matches the requested theme on every check.
- `overflow_px === 0` on every check; each failure names the overflowing element.

With `--fail-on-regression --baseline <file>`, each `(route, viewport, theme)` is compared against the baseline:

- **`main_gutter_pct`** (`<=`), **`visible_rows_above_fold`** (`>=`), and **`median_row_height_px`** (`<=`) where the baseline had `total_primary_rows > 0`.
- **Zero-row guard:** a candidate with zero rows where the baseline had rows fails.
- **Anti-gaming:** `distinct_facts_above_fold >= floor(0.85 × baseline)`; on desktop `board` and `sidings`, `table_cols >= 5` and `title_col_width_pct >= baseline − 2.0`. The audit's 1-column, 0-title-width, 0-fact candidate fails these.

With `--geometry-gates` (or `--fail-on-regression`), the [§11.3](../../design/web-ui-parity-recovery.md#113-part-density-gates--principal-work-surface-geometry-and-density-gates) numeric budgets apply (`evaluateGeometryGates`):

| Gate | Budget |
| :--- | :--- |
| Board first-row Y (desktop) | `first_row_y <= 540` at 1280×800, 1440×900, 1920×1080 |
| Title-column share (desktop) | `title_col_width_pct >= 35 / 42 / 50` at 1280 / 1440 / 1920 for `board` and `sidings` |
| Paired instruments (`>= 1280px`) | `board`, `sidings`, `feedback`: `instruments_paired`; board `instruments_height_px <= 320` |
| Above-the-fold rows at 1280×800 (`stress` only) | `board >= 3`, `outbox >= 3`, `sidings`, `surveys`, `roadmap >= 1` |
| Ticket dependency graph (1280×800) | `dep_graph_rect.top` in `[0, 800)` and `width >= 400`, when rendered |
| Mobile readability (390×844, all routes) | `overflow_px === 0`; `main_top_y <= 120`; board/sidings `title_cell_width_px >= 240`, `title_font_size_px >= 12`, `first_row_y <= 1200`; visible controls `min_control_height_px >= 28`; `nav_toggle_height_px >= 32` |

Additional metrics (`chrome_area_pct`, `first_row_y`, `table_cols`, `title_col_width_pct`, `avg_title_chars`, `pct_titles_wrapped_or_clipped`, `visible_text_chars_above_fold`, `distinct_facts_above_fold`, `empty_dash_cell_pct`, and sidebar counts/heights) are reported in `--out-json` for diagnosis.

## What This Page Does Not Cover

- **Retired Go-template contract tests and shell wrapper:** The earlier design planned `internal/web/dense_ui_contract_test.go` and `scripts/verify-web-ui-viewports.sh` against Go `html/template` files and `internal/web/static/style.css`. Both were superseded during the SPA cutover by Vitest component/page suites, `just storybook-build`, and `scripts/web-ui-density-metrics.mjs` + `scripts/web-ui-density-metrics.test.mjs`.
- **Go unit and race suites:** Backend Go checks are owned by `Justfile` (`check-fast`, `check-ci`) and [`scale-spot-check-harness.md`](../scale-spot-check-harness.md).

## Current Values

Measured at base `7281d25`. This table owns density probe constants, viewport/theme matrices, baseline gates, and verification recipes for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Default probed route keys (7) | `board` (`/`), `ticket` (dynamic; baseline `/tickets/ACME-1-webhook-delivery-retries-drop`), `sidings`, `surveys`, `outbox`, `roadmap`, `feedback` | `ROUTE_KEYS`, `buildRoutes`, `ROUTE_SURFACE_SELECTORS` (`scripts/web-ui-density-metrics.mjs`) |
| Default probed viewports (4) | `1280x800`, `1440x900`, `1920x1080`, `390x844` | `DEFAULT_VIEWPORTS` (`scripts/web-ui-density-metrics.mjs`) |
| Default probed themes (2) | `dark`, `light` (injected into `localStorage["flapboard-theme"]`) | `THEME_STORAGE_KEY`, `parseArgs` (`scripts/web-ui-density-metrics.mjs`) |
| Fixtures (2) | `demo` (default; 5 projects, 20 tickets seeded) and `stress` (`seed-demo --profile stress --at 2026-12-20T12:00:00Z`; 41 projects, 224 tickets) | `--fixture`, `scripts/web-ui-density-baseline.json`, `scripts/web-ui-density-baseline-stress.json` |
| Default total check matrix | `56` (`7 routes × 4 viewports × 2 themes`); each baseline holds `56` measurements | `scripts/web-ui-density-metrics.mjs`, both baseline files |
| Readiness timeout | `10000` ms (`READY_TIMEOUT_MS`) | `scripts/web-ui-density-metrics.mjs` |
| Hard gate conditions | Exact combination count, zero errors, theme match, `overflow_px === 0` | `scripts/web-ui-density-metrics.mjs` |
| Regression-gated metrics (`--fail-on-regression`) | `visible_rows_above_fold` (`>=`), `median_row_height_px` (`<=`), `main_gutter_pct` (`<=`), `distinct_facts_above_fold` (`>= floor(0.85 ×)`), desktop board/sidings `table_cols >= 5` and `title_col_width_pct >= base − 2.0` | `GATED`, `compareToBaseline` |
| Geometry budgets (`--geometry-gates`) | See the gate table above | `evaluateGeometryGates`, `DESKTOP_BUDGET_VIEWPORTS`, `MOBILE_VIEWPORT` |
| Collector unit test suite | `57` `node:test` cases (`node --test scripts/web-ui-density-metrics.test.mjs`) | `scripts/web-ui-density-metrics.test.mjs` |
| Storybook viewport presets (4) | `desktop1280` (`1280×800`), `desktop1440` (`1440×900`, default), `desktop1920` (`1920×1080`), `mobile390` (`390×844`) | `frontend/.storybook/preview.tsx`, [`DESIGN.md`](../../../DESIGN.md) |
| CI verification recipes | `just frontend-check`, `just storybook-build`, `just check-ci` (`lint-ci test frontend-check storybook-build`); Chromium probe is not in CI | `Justfile`, `tools/gate/checks/go-heavy.json` |

### Measured Budget Status at `7281d25`

Both baselines are self-consistent (zero `compareToBaseline` regressions when compared to themselves). Against the geometry budgets, the current base fails these checks, which the probe reports as `FAIL` rather than suppressing:

| Fixture | Failing budgets (count of checks) |
| :--- | :--- |
| `demo` | board `first_row_y` 715 > 540 (6); board `instruments_height_px` 337 > 320 (6); mobile board overflow 276px (2); mobile `min_control_height_px` 23.6 < 28 (14); mobile `nav_toggle_height_px` 28 < 32 (14); mobile `main_top_y` 154 > 120 (4) |
| `stress` | the `demo` failures above, plus board `visible_rows_above_fold` 1 < 3 (2); sidings `title_col_width_pct` 29.9 / 39.5 below 35 / 42 (4); roadmap `visible_rows_above_fold` 0 < 1 (2); mobile ticket overflow 59px (2) |

These are product defects in the rendered SPA, not probe errors. They are tracked as outside work rather than by relaxing any budget.

## Where the Code Lives

| Component | Files |
| :--- | :--- |
| CDP density collector, baselines, and unit tests | `scripts/web-ui-density-metrics.mjs`, `scripts/web-ui-density-baseline.json`, `scripts/web-ui-density-baseline-stress.json`, `scripts/web-ui-density-metrics.test.mjs` |
| Storybook viewport and theme configuration | `frontend/.storybook/preview.tsx`, `frontend/src/design-system/*.stories.tsx`, `frontend/src/pages/*.stories.tsx` |
| Frontend Vitest suites | `frontend/src/design-system/design-system.test.tsx`, `frontend/src/pages/*Page.test.tsx` |
| CI and landing-gate definitions | `Justfile`, `tools/gate/checks/go-heavy.json` |

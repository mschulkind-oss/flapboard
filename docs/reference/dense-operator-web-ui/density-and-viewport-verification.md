---
title: "Dense Operator Web UI: Density, Viewport, and Theme Verification"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 356de6f
covers:
  - scripts/web-ui-density-metrics.mjs
  - scripts/web-ui-density-baseline.json
  - scripts/web-ui-density-metrics.test.mjs
  - frontend/.storybook/preview.tsx
  - frontend/src/design-system/design-system.test.tsx
  - Justfile
  - tools/gate/checks/go-heavy.json
tags: [web-ui, density, viewports, themes, storybook, verification]
summary: "How Flapboard verifies all seven Web UI routes across four viewports and two themes using automated CI checks, Storybook presets, and the 56-check Chromium CDP density probe."
---

# Dense Operator Web UI: Density, Viewport, and Theme Verification

**Status:** Verified 2026-12-19 against `356de6f`.

Flapboard enforces multi-viewport and dual-theme conformance through two complementary layers: deterministic CI checks (`just frontend-check`, `just storybook-build`, and Node unit tests) that run without a browser, and a zero-dependency Chromium CDP collector (`scripts/web-ui-density-metrics.mjs`) that measures real rendered geometry across all 56 route × viewport × theme combinations.

## Layer 1: Deterministic CI and Storybook Workbench

- **Frontend check (`just frontend-check`):** Runs `npm run check -w frontend` (Prettier formatting check, ESLint, TypeScript `tsc -b`, Vitest component and page suites across `frontend/src/design-system/` and `frontend/src/pages/`, and production Vite build).
- **Storybook audit workbench (`just storybook` / `just storybook-build`):** Exposes every design-system primitive and page story with a Dark/Light theme toolbar decorator and four operator viewport presets (`desktop1280`, `desktop1440`, `desktop1920`, `mobile390`) in `frontend/.storybook/preview.tsx`. `just check-ci` (`Justfile` and `tools/gate/checks/go-heavy.json`) executes `lint-ci`, `test`, `frontend-check`, and `storybook-build`.
- **Density collector unit suite (`scripts/web-ui-density-metrics.test.mjs`):** Runs 40 `node:test` cases verifying ticket-path discovery, document-scoped readiness waits, overflow and theme-mismatch rejection, duplicate/missing combination checks, baseline comparison math, and timeout diagnostics without spawning Chromium.

## Layer 2: Rendered Chromium CDP Density Probe

`scripts/web-ui-density-metrics.mjs` drives headless Chromium over raw CDP against a running `flapboard serve --read-only` instance seeded with `flapboard seed-demo`:

```bash
node scripts/web-ui-density-metrics.mjs \
  --base-url http://127.0.0.1:<port> \
  --baseline scripts/web-ui-density-baseline.json \
  --fail-on-regression \
  --out-json /tmp/metrics.json \
  --screenshots-dir /tmp/shots
```

### Route Selection and Readiness Protocol

1. **Seven routes, no silent drops:** Probes `board` (`/`), `ticket` (reusing the `/tickets/...` route recorded in `--baseline` when provided, or discovering the first `DisplayID` from `/v1/ui/board`), `sidings` (`/sidings`), `surveys` (`/surveys`), `outbox` (`/outbox`), `roadmap` (`/roadmap`), and `feedback` (`/feedback`). If neither baseline nor board yields a ticket path, the probe throws rather than silently measuring fewer routes.
2. **Pre-load theme injection:** Sets `localStorage["flapboard-theme"]` to `dark` or `light` before document scripts execute, avoiding mid-navigation reloads.
3. **Document-scoped readiness (`READY_TIMEOUT_MS`):** Waits until every `GET /v1/ui/` request issued by the measured document finishes with at least one `200`, zero pending or failed requests remain, no `[aria-busy="true"]` loading placeholder is present, and a `[data-theme]` element matches the requested theme.

### Pass/Fail and Baseline Regression Gates

Every run enforces five hard gates automatically:

- Exact combination count (`56` for the default 7 routes × 4 viewports × 2 themes) with every `(route, viewport, theme)` present once and zero duplicates.
- Zero readiness or runtime errors.
- Rendered `[data-theme]` matches the requested theme on every check.
- `overflow_px === 0` (`document.documentElement.scrollWidth <= window.innerWidth`) on every check.
- Every failure records its explicit cause (including the overflowing element selector when overflow occurs).

When `--fail-on-regression --baseline scripts/web-ui-density-baseline.json` is passed, the probe additionally gates three density metrics per `(route, viewport, theme)`:

- **`main_gutter_pct`:** Must be `<=` baseline on all 56 checks.
- **`visible_rows_above_fold`:** Must be `>=` baseline wherever the baseline had `total_primary_rows > 0`.
- **`median_row_height_px`:** Must be `<=` baseline wherever the baseline had `total_primary_rows > 0`.
- **Zero-row guard:** Where the baseline recorded primary rows (`total_primary_rows > 0`), a candidate run returning zero rows fails immediately. Where the baseline recorded `total_primary_rows: 0` (24 of 56 entries: `ticket`, `surveys`, `roadmap`), only `main_gutter_pct` is baseline-gated.

Additional metrics (`chrome_area_pct`, `first_row_y`, `table_cols`, `title_col_width_pct`, `avg_title_chars`, `pct_titles_wrapped_or_clipped`, `visible_text_chars_above_fold`, `distinct_facts_above_fold`, `empty_dash_cell_pct`, and sidebar row counts/heights) are reported in `--out-json` for visual diagnosis without acting as hard regression gates.

## What This Page Does Not Cover

- **Retired Go-template contract tests and shell wrapper:** The earlier design planned `internal/web/dense_ui_contract_test.go` and `scripts/verify-web-ui-viewports.sh` against Go `html/template` files and `internal/web/static/style.css`. Both were superseded during the SPA cutover by Vitest component/page suites, `just storybook-build`, and `scripts/web-ui-density-metrics.mjs` + `scripts/web-ui-density-metrics.test.mjs`.
- **Go unit and race suites:** Backend Go checks are owned by `Justfile` (`check-fast`, `check-ci`) and [`scale-spot-check-harness.md`](../scale-spot-check-harness.md).

## Current Values

Verified at `356de6f`. This table owns density probe constants, viewport/theme matrices, baseline gates, and verification recipes for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Default probed route keys (7) | `board` (`/`), `ticket` (dynamic; baseline `/tickets/ACME-1-webhook-delivery-retries-drop`), `sidings` (`/sidings`), `surveys` (`/surveys`), `outbox` (`/outbox`), `roadmap` (`/roadmap`), `feedback` (`/feedback`) | `ROUTE_KEYS`, `buildRoutes` (`scripts/web-ui-density-metrics.mjs`), `scripts/web-ui-density-baseline.json` |
| Default probed viewports (4) | `1280x800`, `1440x900`, `1920x1080`, `390x844` | `DEFAULT_VIEWPORTS` (`scripts/web-ui-density-metrics.mjs`) |
| Default probed themes (2) | `dark`, `light` (injected into `localStorage["flapboard-theme"]`) | `THEME_STORAGE_KEY`, `parseArgs` (`scripts/web-ui-density-metrics.mjs`) |
| Default total check matrix | `56` (`7 routes × 4 viewports × 2 themes`); baseline holds `56` measurements | `scripts/web-ui-density-metrics.mjs`, `scripts/web-ui-density-baseline.json` |
| Readiness timeout | `10000` ms (`READY_TIMEOUT_MS`) | `scripts/web-ui-density-metrics.mjs` |
| Hard gate conditions | Exact combination count, zero errors, theme match, `overflow_px === 0` | `scripts/web-ui-density-metrics.mjs` |
| Optional regression-gated metrics (`--fail-on-regression`) | `visible_rows_above_fold` (`>=`), `median_row_height_px` (`<=`), `main_gutter_pct` (`<=`); row metrics gated only when baseline `total_primary_rows > 0` | `scripts/web-ui-density-metrics.mjs` |
| Collector unit test suite | `40` `node:test` cases (`node --test scripts/web-ui-density-metrics.test.mjs`) | `scripts/web-ui-density-metrics.test.mjs` |
| Storybook viewport presets (4) | `desktop1280` (`1280×800`), `desktop1440` (`1440×900`, default), `desktop1920` (`1920×1080`), `mobile390` (`390×844`) | `frontend/.storybook/preview.tsx`, [`DESIGN.md`](../../../DESIGN.md) |
| CI verification recipes | `just frontend-check`, `just storybook-build`, `just check-ci` (`lint-ci test frontend-check storybook-build`) | `Justfile`, `tools/gate/checks/go-heavy.json` |

## Where the Code Lives

| Component | Files |
| :--- | :--- |
| CDP density collector, baseline, and unit tests | `scripts/web-ui-density-metrics.mjs`, `scripts/web-ui-density-baseline.json`, `scripts/web-ui-density-metrics.test.mjs` |
| Storybook viewport and theme configuration | `frontend/.storybook/preview.tsx`, `frontend/src/design-system/*.stories.tsx`, `frontend/src/pages/*.stories.tsx` |
| Frontend Vitest suites | `frontend/src/design-system/design-system.test.tsx`, `frontend/src/pages/*Page.test.tsx` |
| CI and landing-gate definitions | `Justfile`, `tools/gate/checks/go-heavy.json` |

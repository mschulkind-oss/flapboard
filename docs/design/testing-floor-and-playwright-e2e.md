---
status: accepted
stage: DECIDED
owner: mschulkind
next: "Build part e2e (§3), part coverage (§4) and part mutate (§5); each lands on its own"
---

# Playwright Real-Browser Checks in CI, Plus `coverage` and `mutate` Recipes

**Status:** 2026-12-20. Design settled against `a16c95b`; zero open questions. Not built.

> **In short.** Roadmap item 6 (`FLAPBOARD-49-add-playwright-e2e-and-testing-floor`) asks for three things that can each ship alone, so it is split (flaw F5). Part `e2e` adds a Playwright suite that drives headless Chromium over four views in both themes, runs it through one `just e2e` recipe inside a pinned Playwright container image, and runs that recipe as its own CI job. Part `coverage` adds a `just coverage` recipe that fails when total Go statement coverage is below a threshold that defaults to 70%. Part `mutate` adds a report-only `just mutate` recipe built on `go-mutesting`. Neither recipe joins `just check-ci`, the landing gate or CI, because the request places them only in the `Justfile`.

**Why it matters.** Every Web UI test today runs in jsdom, which computes no layout and here applies no stylesheets, so a CSS or theme regression such as the default-purple visited links fixed in `1987015` can pass `just frontend-check`. The only real-browser check, the Chromium density probe, is run by hand and is not in CI ([density and viewport verification](../reference/dense-operator-web-ui/density-and-viewport-verification.md)).

**Needs your ruling:** None. The build seat asked which mutation tool, what coverage scope and enforcement, and what the "portfolio testing floor" contains on 2026-12-20. The request words and the portfolio guidance answer all three, and the rest is ordinary engineering. Every row in the [Decision Ledger](#7-decision-ledger) is the designer's reading or comes from the operator request, and the owner may overturn any of them.

**Reads with:** [density and viewport verification](../reference/dense-operator-web-ui/density-and-viewport-verification.md) (the hand-run CDP probe, its routes, themes and overflow rule), [pages and shells](../reference/dense-operator-web-ui/pages-and-shells.md) (the shipped SPA routes and the `AppShell`).

---

## 1. What exists today

Terms used here:

- **jsdom:** the JavaScript imitation of a browser document that Vitest uses in `frontend/` (`environment` in `frontend/vite.config.ts`). It runs scripts but does no layout and no painting, and the Vitest setting `css: false` there keeps component stylesheets from being applied at all.
- **Visual snapshot:** a PNG screenshot that Playwright compares pixel by pixel against a committed baseline image (`toHaveScreenshot`). A difference beyond the tolerance fails the test.
- **Contrast ratio:** the WCAG 2.2 ratio `(L1 + 0.05) / (L2 + 0.05)` between the relative luminance of the lighter color `L1` and the darker color `L2` ([WCAG 2.2, contrast ratio](https://www.w3.org/TR/WCAG22/#dfn-contrast-ratio)).
- **Contrast floor:** the minimum ratio a text element must meet. This design uses WCAG 2.2 level AA ([success criterion 1.4.3](https://www.w3.org/TR/WCAG22/#contrast-minimum)): 4.5:1 for normal text and 3:1 for large text (at least 24 CSS px, or at least 18.66 CSS px with `font-weight` 700 or more).
- **Statement coverage:** the share of Go statements executed by `go test`, as `go tool cover -func` reports on its final `total:` line.
- **Mutation testing:** a tool changes one small piece of production code at a time (a *mutant*, such as flipping `<` to `<=`), runs the tests, and counts the mutants the tests fail to catch. Surviving mutants point at weak assertions.
- **Portfolio testing floor** (designer's reading of the request title): the two recipes the request names, `coverage` and `mutate`. The portfolio guidance names mutation testing as a technique but defines no other floor content (`agent-friendly-stacks` skill, "High-Leverage Verification Techniques"), so nothing else is added.

Facts at `a16c95b`:

- `frontend/package.json` has no Playwright dependency, and the tree has no `playwright.config.*` and no `*.spec.ts` file.
- Vitest finds tests by its default include pattern, which matches `*.spec.ts` as well as `*.test.tsx`. `frontend/vite.config.ts` sets no `include` or `exclude`.
- The SPA routes live in `frontend/src/App.tsx`. The board is `/` (`BoardPage`, `aria-label="Concourse board"`), ticket detail is `/tickets/:id` (`TicketPage`), and the outbox is `/outbox` (`OutboxRoute` / `OutboxPage`, `aria-label="Outbox"`). The dependency graph is not a route: `TicketPage` renders the `DependencyGraph` component (`frontend/src/components/DependencyGraph.tsx`, root `section.dependency-graph` with `data-testid="dependency-graph"`) inside its `Dependencies` band, populated from `DependsOnRefs` and `BlocksRefs`.
- The theme is read from `localStorage["flapboard-theme"]` (`THEME_STORAGE_KEY` in `frontend/src/design-system/AppShell.tsx`) and applied to `.ds-shell[data-theme]` — never to `document.documentElement`. Dark tokens live on `:root` and light overrides live on `[data-theme='light']` in `frontend/src/design-system/tokens.css`, where `.ds-shell` also sets `font-family: var(--sans)` (while `body` only sets `margin: 0`).
- The split-flap brand is the `.ds-logo` link (`aria-label="Flapboard — Concourse"`) holding `.ds-brand-icon` and the nine `BRAND_LETTERS` tiles (`span.ds-flap`), in `frontend/src/design-system/AppShell.tsx`.
- `frontend/src/design-system/tokens.css` styles `:where(a, a:visited)` and `.ds-shell a, .ds-shell a:visited` so a visited link keeps its unvisited color.
- Both font stacks in `tokens.css` (`--sans`, `--mono`) are system font stacks, so glyph rendering depends on the fonts the machine has installed.
- `flapboard seed-demo` builds a fictional store (`5` projects, `20` tickets) with no dependency edges and no queued outbox actions; `/outbox` still renders its `Session & Safety` and `6-Gate Summary` sections against that store (accounting for the `8` primary rows recorded in `scripts/web-ui-density-baseline.json`). `seed-demo` stamps records with the wall clock and has no fixed-time flag. When `--init-if-missing` initializes a new config via `config.Init` (`internal/config/config.go`), the generated bearer token value is written to the sibling `token` file and referenced by `tokens[].file` in `config.yaml`. `flapboard update <id> --depends-on <id>` adds an edge over HTTP (`internal/cli/cli.go`); `update` takes `--url` and `--token` (or `FLAPBOARD_TOKEN_FILE`, not `--config`), and `flapboard serve` defaults to writable mode (omitting `--read-only`).
- The SQLite driver is the pure-Go `modernc.org/sqlite` (`go.mod`), so `CGO_ENABLED=0 go build` yields a static Linux binary.
- `.github/workflows/ci.yml` has a `check` job (`just build`, then `just check-ci`) and a `macos` job. The landing gate's heavy check runs `just check-ci` with `budget_ms: 300000` (`tools/gate/checks/go-heavy.json`).
- `just fuzz` already exercises the critical parsers and gates; no `coverage` or `mutate` recipe exists.

## 2. The three parts

Each part can land if the others never ship, so the request is split (flaw F5).

| Part | Delivers | Touches |
| :--- | :--- | :--- |
| `e2e` | Playwright suite, `just e2e`, and an `e2e` CI job | `frontend/` (config, `e2e/`, `package.json`, Vitest exclude), root `package-lock.json`, `Justfile`, `.github/workflows/ci.yml`, `.gitignore` |
| `coverage` | `just coverage threshold="70"` | `Justfile`, `.gitignore` |
| `mutate` | Report-only `just mutate` | `Justfile` |

All three parts edit `Justfile` in separate recipes, so they merge without overlap.

## 3. Part `e2e`

### 3.1 Files and dependency

- `frontend/playwright.config.ts` and specs under `frontend/e2e/*.spec.ts`. `@playwright/test` is an exact-pinned devDependency of `frontend/package.json`.
- Add `exclude: [...configDefaults.exclude, 'e2e/**']` (importing `configDefaults` from `vitest/config`) to the `test` block of `frontend/vite.config.ts` so Vitest never collects the Playwright specs. The specs and config must pass `npm run check -w frontend` (`eslint .` already lints all `**/*.{ts,tsx}` under `frontend/`).
- `retries: 0` and `forbidOnly: true` in the config. A test that passes only on retry is a defect.

### 3.2 One environment for local runs and CI

Visual snapshots of system-font text differ between machines, so the suite runs in exactly one environment: the official image `mcr.microsoft.com/playwright:v<X.Y.Z>-noble`, where `<X.Y.Z>` equals the pinned `@playwright/test` version.

- `just e2e *args` builds `./flapboard` with `CGO_ENABLED=0` after `web-ensure`, then runs `podman run --rm` on that image with the repository mounted, executing `npx playwright test {{args}}` in `frontend/`. `just e2e --update-snapshots` writes new baselines through the same path. There is no second, host-browser path.
- Playwright's `webServer` starts the server inside the container: it seeds a throwaway store under a gitignored repository directory (`.e2e-store/`, wiped at start) with `flapboard seed-demo --config .e2e-store/config.yaml --init-if-missing`, starts `flapboard serve --config .e2e-store/config.yaml` (writable, omitting `--read-only`) on a loopback port, and then adds dependency edges with `flapboard update <id> --url <url> --token <token> --depends-on <id>` (reading the generated bearer token from the sibling `.e2e-store/token` file written by `config.Init` and referenced by `tokens[].file` in `.e2e-store/config.yaml`, or passing `FLAPBOARD_TOKEN_FILE=.e2e-store/token`) so that one ticket has at least one `depends_on` edge and at least one `blocks` edge. `seed-demo` itself is not changed.
- CI adds a separate job `e2e` on `ubuntu-latest` in `.github/workflows/ci.yml`: checkout (same ref rules as `check`), `setup-go`, `setup-node`, `setup-just`, `npm ci`, `just build`, `just e2e`. On failure it uploads `frontend/playwright-report/` and `frontend/test-results/` as an artifact. `just e2e` is not added to `check-ci` or the landing gate.

### 3.3 Matrix

- **Views:** board (`/`), ticket detail (`/tickets/<id>` for the ticket that has edges), dependency graph (`[data-testid="dependency-graph"]` on that ticket page), and outbox (`/outbox`).
- **Themes:** `light` and `dark`, set with `page.addInitScript` writing `localStorage["flapboard-theme"]` before any page script runs. Each test first asserts that `.ds-shell[data-theme]` shows the requested theme.
- **Viewports:** every check runs at 1440×900 (the Storybook default preset). The overflow check also runs at 390×844 (the mobile preset), without snapshots there.
- **Readiness:** wait until the view's `/v1/ui/` request has answered and no `[aria-busy="true"]` element remains, as the density probe does.

### 3.4 Assertions per view and theme

1. **Computed styles of buttons and inputs.** Every visible `button` and text or search `input` (including `input[type="search"]`, `select`, and `textarea`) inside `.ds-shell` uses `.ds-shell`'s computed `font-family`, and its `background-color`, `color`, and `border-color` equal the values its design-token rules resolve to in that theme. The test reads token values from `getComputedStyle(document.querySelector('.ds-shell'))` (where `data-theme` is applied, so `[data-theme='light']` overrides take effect — never `document.documentElement` and never hard-coded hex values), and fails if any control shows the browser default face (`buttonface` or `field` system colors).
2. **`:visited` links.** Chromium's `getComputedStyle` reports the unvisited style for visited links to protect history, so the test cannot read the visited color directly. Instead it clicks a ticket link from the board, goes back, takes an element screenshot of that link, and samples the text pixels. The sampled color must match the same theme's unvisited link color (`--blue` resolved on `.ds-shell`, per `.ds-shell a, .ds-shell a:visited` in `tokens.css`) and must not be the browser default visited color `rgb(85, 26, 139)`.
3. **Contrast floors.** Every visible text element in the top bar and `main` that is not `disabled` and not `aria-hidden` meets the [contrast floor](#1-what-exists-today) against its effective background, found by compositing background colors up the ancestor chain. A failure names the element's selector, both colors, and the ratio.
4. **Layout and overflow.** `document.documentElement.scrollWidth <= document.documentElement.clientWidth` at both viewports (matching `scripts/web-ui-density-metrics.mjs`). At 1440×900 the `[data-testid="dependency-graph"]` element's box lies inside the `main.ds-main` column.
5. **Brand.** `.ds-logo` is visible with `aria-label="Flapboard — Concourse"`, `.ds-brand-icon` has a non-zero box, and the `.ds-flap` brand tiles read `FLAPBOARD` in order.
6. **Visual snapshots.** One full-page `toHaveScreenshot` per view and theme, plus one element snapshot of `[data-testid="dependency-graph"]` per theme, at Playwright's default tolerances. Before capture the test freezes the page clock with `page.clock`, keeps Playwright's default of disabled animations, and masks elements that show wall-clock times, relative ages, or generated IDs. Baselines are committed under `frontend/e2e/` and produced only by `just e2e --update-snapshots`.

### 3.5 Done

`just e2e` passes twice in a row with no retries, and the CI `e2e` job runs it. A deliberate break — such as removing both `.ds-shell a, .ds-shell a:visited` and `:where(a, a:visited)` from `frontend/src/design-system/tokens.css` so visited links fall back to browser-default purple `rgb(85, 26, 139)` — makes `just e2e` fail; the builder runs that check once, reverts it, and states the result in the commit body.

## 4. Part `coverage`

- `just coverage threshold="70"` runs `go test -race -covermode=atomic -coverprofile=coverage.out ./...`, then reads the `total:` line of `go tool cover -func=coverage.out`. `-race` matches `just test`, and `-race` requires atomic mode.
- It prints the total and the threshold. It exits non-zero when the total is below the threshold and zero otherwise. `coverage.out` is added to `.gitignore`.
- Scope is Go only. Frontend (Vitest) coverage would need a new coverage-provider dependency that the request does not ask for.
- The recipe is not added to `check-ci`, the landing gate or CI. If today's total is below 70%, the recipe fails as written: the builder reports the measured total in the commit body and does not lower the default or write tests to raise the total.
- Done: `just coverage` prints the total and exits according to the rule above, and `just coverage 0` (passing the positional `threshold` parameter as `0`) exits zero.

## 5. Part `mutate`

- Tool: [`go-mutesting`](https://github.com/avito-tech/go-mutesting), the Go mutation tool the portfolio's `agent-friendly-stacks` guidance names. The recipe runs it with `go run <pinned-tool-package>@<pinned-version>`, so `go.mod` does not change.
- The request also names [`gremlins`](https://github.com/go-gremlins/gremlins). The recipe ships exactly one tool. `gremlins` replaces `go-mutesting` only if `go-mutesting` cannot install or run under this repository's Go toolchain, and then the commit body quotes the error.
- `just mutate *pkgs` defaults to `./internal/model/... ./internal/policy/... ./internal/lifecycle/...`: the ID and topic parsers, the policy engine, and the generated lifecycle state machine. The portfolio guidance aims mutation runs at "critical parsers, state machines, and gates", and these packages are small enough to finish in a local run. A caller may pass other packages.
- The recipe is report-only. It prints the tool's mutation score and survivors and fails only when the tool itself fails, because the request names no score threshold. It is not added to `check-ci`, the landing gate or CI.
- Done: `just mutate` completes on the default packages and prints a score, and the commit body records that score and the run time.

## 6. What done looks like

- `e2e`: [§3.5](#35-done).
- `coverage`: the last bullet of [§4](#4-part-coverage).
- `mutate`: the last bullet of [§5](#5-part-mutate).
- All parts: `just check-ci` still passes, and no jsdom test is removed or weakened.

## 7. Decision Ledger

All rows are the designer's decisions or the operator's request, settled 2026-12-20. The owner may overturn any of them.

| ID | Decision | Rejected alternatives | Source |
| :--- | :--- | :--- | :--- |
| <a id="TF-1"></a>[TF-1](#TF-1) | Split into parts `e2e`, `coverage` and `mutate`, each landing alone | One item covering all three | Designer (flaw F5) |
| <a id="TF-2"></a>[TF-2](#TF-2) | "Portfolio testing floor" means the `coverage` and `mutate` recipes the request names, and nothing more | Adding property tests, fuzz targets or frontend coverage (not asked) | Operator request; designer's reading |
| <a id="TF-3"></a>[TF-3](#TF-3) | Coverage is Go statement coverage over `./...` with `-race`, gated by a `threshold` parameter defaulting to 70 | Vitest coverage (new dependency); per-package thresholds (not asked) | Operator request ("70% default threshold"); designer |
| <a id="TF-4"></a>[TF-4](#TF-4) | `coverage` and `mutate` live only in the `Justfile`, outside `check-ci`, the gate and CI; a sub-70% total is reported, not fixed | Enforcing coverage in CI (the request wires only the Playwright recipe into CI); lowering the default | Operator request ("recipes in Justfile"); designer |
| <a id="TF-5"></a>[TF-5](#TF-5) | `go-mutesting` is the one mutation tool; `gremlins` only if `go-mutesting` cannot install or run, with the error quoted | Shipping both; choosing `gremlins` first | Portfolio `agent-friendly-stacks` guidance; designer |
| <a id="TF-6"></a>[TF-6](#TF-6) | `mutate` is report-only and defaults to `internal/model`, `internal/policy` and `internal/lifecycle` | A score threshold (none requested); whole-module default (too slow to run locally) | Designer |
| <a id="TF-7"></a>[TF-7](#TF-7) | Run Playwright only inside the pinned `mcr.microsoft.com/playwright` image via `podman`, locally and in CI | Host browsers (system-font snapshots differ by machine); a second host-browser path (two sources of truth) | Designer |
| <a id="TF-8"></a>[TF-8](#TF-8) | E2E data is `seed-demo` in a throwaway store plus dependency edges added through `flapboard update --depends-on` | Changing `seed-demo` (not asked); hand-written fixture JSON (would skip the real server) | Designer |
| <a id="TF-9"></a>[TF-9](#TF-9) | E2E runs as its own CI job, not inside `check-ci` or the landing gate | Adding it to `check-ci` (would load the 300 s heavy gate budget) | Operator request ("into … ci.yml"); designer |
| <a id="TF-10"></a>[TF-10](#TF-10) | Contrast floor is WCAG 2.2 AA (4.5:1 normal, 3:1 large text) | AAA (7:1; stricter than the request's "floor") | Designer |
| <a id="TF-11"></a>[TF-11](#TF-11) | Check `:visited` by clicking a link, going back and sampling screenshot pixels | `getComputedStyle` (Chromium hides visited state) | Designer |
| <a id="TF-12"></a>[TF-12](#TF-12) | Views are `/`, `/tickets/<id>`, the `DependencyGraph` element on that page, and `/outbox`; all at 1440×900, with overflow also at 390×844 | All seven routes and four viewports (not asked; the density probe covers them by hand) | Operator request; designer |

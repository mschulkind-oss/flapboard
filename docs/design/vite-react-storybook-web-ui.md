---
title: "Vite + React + Storybook Web UI & Design System"
status: accepted
stage: DECIDED
next: Scaffold Vite + React workspace, build DESIGN.md + Storybook, and migrate Web UI pages.
tags: [design, web-ui, frontend, design-system, storybook]
summary: "Replace embedded Go html/template pages with a Vantage-style Vite + React + TypeScript SPA embedded via web/dist, backed by a formal DESIGN.md design system and Storybook audit workbench."
---

# Vite + React + Storybook Web UI & Design System

**Stage:** DECIDED — accepted by owner; ready for immediate implementation at the top of the build queue.
**Needs your ruling:** None (0 open questions).

## 1. Why replace Go `html/template` with a Vantage-style Vite + React + Storybook frontend

Flapboard's Web UI started as read-only Go `html/template` pages to keep single-binary builds trivial. That worked for a static status board, but Flapboard now needs genuinely dynamic operator workflows (live SSE table updates, interactive ticket dependency graphs, instant filtering, rich branching discussions, inline outbox approvals, and a formally auditable design system).

Copying [`mschulkind-oss/vantage`](https://github.com/mschulkind-oss/vantage)'s exact Go + Vite + `just` packaging pattern eliminates every build downside of a JS frontend:

1. **Zero `dist/` churn on `main`:** `web/dist/` is gitignored except for `web/dist/.gitkeep`. `web/embed.go` uses `//go:embed all:dist`, so a Go-only checkout or `yolo pack` CLI build always compiles cleanly without `npm`.
2. **Invisible through `just`:** `just web-sync` builds `frontend/dist` into `web/dist/`. `just build` runs `web-sync` then `build-bin`; `just build-bin` auto-runs `web-sync` whenever `web/dist/index.html` is absent. `just install` and `just deploy` inherit the fresh bundle automatically.
3. **Zero-friction live reload (`just dev`):** `overmind start` runs `air` (Go backend) alongside `vite` (frontend HMR), with Vite proxying `/v1/*` and `/ui/*` to the Go backend.
4. **Clean `go install ...@latest` releases (`just release <version>`):** Uses `git commit-tree` plumbing against a scratch index to attach `web/dist/` only to the release tag commit (`v<version>`), keeping `main` clean while ensuring `go install` embeds the production bundle.
5. **First-class Design System & Storybook (`just storybook`):** Every primitive, token, theme (Softened Dark + Warm Limestone Light), table variant, badge, empty state, and full page is documented in `DESIGN.md` and interactively auditable in Storybook across all viewports.

## 2. Architecture & Component Boundaries

### 2.1 Repository Layout

- `frontend/` — Vite + React 19 + TypeScript workspace:
  - `src/design-system/` — Canonical CSS tokens (`tokens.css` for Softened Dark & Warm Limestone Light) and reusable React primitives (`AppShell`, `Band`, `DenseTable`, `StateCluster`, `Badge`, `ReplyPill`, `BarInline`, `CmdCopy`, `HonestValue`, `EmptyState`, `Notice`, `Disclosure`, `SplitFlapTicker`).
  - `src/design-system/**/*.stories.tsx` — Storybook stories covering every primitive in normal, wrapped, clipped, `no data`, `—`, dark, light, and narrow/wide states.
  - `src/api/` — Typed fetch + SSE (`/v1/events`) client against Flapboard's HTTP API.
  - `src/pages/` — SPA routes matching Flapboard's existing URLs (`/`, `/tickets/:id`, `/sidings`, `/surveys`, `/outbox`, `/roadmap`, `/feedback`) plus page-level Storybook stories.
  - `.storybook/` — Storybook (React + Vite) configuration with Dark/Light theme toolbar decorator and operator viewport presets (`1280×800`, `1440×900`, `1920×1080`, `390×844`).
- `web/` — Thin Go package (`web/embed.go`) exporting `Dist() fs.FS` and `IndexHTML() ([]byte, error)` from `//go:embed all:dist` with `web/dist/.gitkeep` tracked and `web/dist/*` gitignored.
- `DESIGN.md` — Canonical human- and agent-readable design system reference (tokens, contrast floors, typography, `.dense-table` explicit-width rules under `table-layout: fixed`, badge taxonomy, honest absence `no data` vs `—`, and anti-patterns).
- `Procfile` — Two-process `overmind` dev loop (`backend` via `air`, `frontend` via `vite`).

### 2.2 Pure vs. Effectful Split & One-Writer Rules

- **Server (`internal/server/`):** Single authoritative owner of canonical store reads, policy/scope filtering (`X-Scope-Project`, bearer auth, host-signed browser session cookies), and mutations. Exposes additive JSON view-model endpoints under `/v1/ui/*` (`GET /v1/ui/board`, `GET /v1/ui/tickets/{id}`, `GET /v1/ui/sidings`, `GET /v1/ui/surveys`, `GET /v1/ui/outbox`, `GET /v1/ui/roadmap`, `GET /v1/ui/feedback`) alongside existing `/v1/*` API and `/ui/*` POST mutation routes.
- **Client (`frontend/`):** Pure render and local view-state (filters, theme preference in `localStorage`, sidebar collapse, graph expand/collapse) over server JSON + SSE events. Never mutates host `config.yaml`; host-only operations always show calm copyable CLI commands (`CmdCopy`).
- **Safe Client/Server Transitions:** All `/v1/*` CLI/API routes, `/v1/events` SSE stream, and existing browser URLs (`/`, `/tickets/{id}`, `/sidings`, `/external`, `/surveys`, `/outbox`, `/roadmap`, `/feedback`) remain backwards-compatible. Unknown SPA GET paths under those routes serve `web/dist/index.html`; unknown `/v1/*` paths continue returning JSON `404`.

### 2.3 Failure & Degenerate States

- **Missing `web/dist/index.html` (Go-only checkout or `yolo pack` CLI build):** `internal/server/` returns a clear `503 Service Unavailable` (or plain HTML notice) naming `just web-sync` / `just build` — never panics, and CLI commands (`flapboard file`, `list`, `watch`, `serve --disable-web-ui`) work identically.
- **Missing `npm` during `just web-sync`:** Warns and exits `0` without erasing any existing `web/dist/`, matching Vantage.
- **SSE disconnect:** `EventSource` reconnects with bounded backoff, flips the top-bar status dot from `LIVE` to `RECONNECTING`, and refreshes the active view on reconnect.
- **Auth / read-only / scoped proxy:** Unauthenticated browser sessions see the same read-only concourse with locked approval notices and copyable `flapboard auth browser` command; `401`/`403`/`404` responses render explicit, calm empty/refusal states rather than blank screens.
- **Honest absence:** Unavailable metrics render `no data`; inapplicable cells render `—`; zero renders `0`.

### 2.4 Build, Dev, Test, and Release Contract

- `just setup` — `go mod download` + `npm ci` (inside `frontend/` or root npm workspace).
- `just web-sync` — builds `frontend/dist` and mirrors into `web/dist/` (keeping `.gitkeep`).
- `just build` — `just web-sync` + `just build-bin`.
- `just build-bin` — auto-runs `just web-sync` if `web/dist/index.html` is missing, then builds `./flapboard`.
- `just install` / `just deploy` — depends on `web-sync` so the host daemon always embeds the latest UI.
- `just dev` — runs `overmind start` with `Procfile` (Go `air` + Vite HMR).
- `just storybook` — starts Storybook dev server (`npm run storybook -w frontend`).
- `just storybook-build` — builds static Storybook (`npm run build-storybook -w frontend`) to verify every story compiles cleanly in CI/gate.
- `just check-ci` — runs Go checks (`gofmt`, `go vet`, `staticcheck`, `go test`) **plus** frontend checks (`format:check`, `lint`, `tsc -b`, `vitest run`, `vite build`).
- `just release <version>` — runs `just web-sync`, writes a tag-only commit containing `web/dist/` via `git commit-tree` against a scratch index, tags `v<version>`, and pushes the tag without touching `main`.

## 3. What Done Looks Like

1. `just build`, `just check-ci`, `just dev`, and `just storybook` all work out of the box with zero manual frontend steps.
2. `DESIGN.md` exists and every design-system primitive + every Flapboard page has interactive Storybook stories runnable via `just storybook` (with Dark/Light switcher and 4 operator viewport presets) and verified via `just storybook-build`.
3. All 7 Flapboard Web UI routes (`/`, `/tickets/:id`, `/sidings`, `/surveys`, `/outbox`, `/roadmap`, `/feedback`) run as a React + TypeScript SPA backed by `/v1/ui/*` + `/v1/events` SSE with full feature parity and live updates.
4. `scripts/web-ui-density-metrics.mjs` passes **56/56** route×viewport×theme checks with **`0px` horizontal overflow** and meets or beats our post-pass-2 density scorecard.
5. Legacy `internal/web/templates/*.html` are retired once parity and density checks are green, and `web/dist/` remains untracked on `main`.

## 4. Decision Ledger

| ID | Decision | Rationale |
|---|---|---|
| D-FE1 | Copy `mschulkind-oss/vantage`'s Go + Vite + `just` + gitignored `web/dist` + tag-only `just release` pattern | Eliminates `dist/` churn on `main`, preserves `go install ...@latest`, and makes frontend builds invisible through `just`. |
| D-FE2 | Stack: Vite + React 19 + TypeScript + Vitest + Storybook (`@storybook/react-vite`) | Matches Vantage's exact frontend stack (React 19 + Vite + TS + Vitest) and gives first-class Storybook support for auditing the design system. |
| D-FE3 | Prioritize at Milestone 0 (top of `docs/tillr/roadmap.md`) and retire legacy Go-template `ui-8` | Avoids spending any more tokens maintaining Go `html/template` pages that are being replaced immediately. |
| D-FE4 | Keep CSS design tokens (`tokens.css` for Softened Dark + Warm Limestone Light) and `DESIGN.md` as the single source of truth | Preserves Flapboard's proven dense split-flap concourse identity while making every primitive auditable in Storybook. |

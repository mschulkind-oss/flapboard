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
**Revised 2026-12-18:** [§2.4](#24-build-dev-test-and-release-contract) and [§2.5](#25-release-tags-carry-the-bundle) now fit Vantage's dist-on-the-tag idea into Flapboard's existing CHANGELOG-driven release gate ([release process](../reference/release-process.md)) instead of replacing it. The tag-only commit is created in CI, `just release` keeps its current no-argument behavior while its preflight recognizes valid bundle tags for resume ([D-FE5](#4-decision-ledger)), and `just dev` keeps its current arguments and demo store ([D-FE6](#4-decision-ledger)).

## 1. Why replace Go `html/template` with a Vantage-style Vite + React + Storybook frontend

Flapboard's Web UI started as read-only Go `html/template` pages to keep single-binary builds trivial. That worked for a static status board, but Flapboard now needs genuinely dynamic operator workflows (live SSE table updates, interactive ticket dependency graphs, instant filtering, rich branching discussions, inline outbox approvals, and a formally auditable design system).

Copying [`mschulkind-oss/vantage`](https://github.com/mschulkind-oss/vantage)'s exact Go + Vite + `just` packaging pattern eliminates every build downside of a JS frontend:

1. **Zero `dist/` churn on `main`:** `web/dist/` is gitignored except for `web/dist/.gitkeep`. `web/embed.go` uses `//go:embed all:dist`, so a Go-only checkout or `yolo pack` CLI build always compiles cleanly without `npm`.
2. **Invisible through `just`:** `just web-sync` builds `frontend/dist` into `web/dist/`. `just build` runs `web-sync` then `build-bin`; `just build-bin` auto-runs `web-sync` whenever `web/dist/index.html` is absent. `just install` and `just deploy` inherit the fresh bundle automatically.
3. **Zero-friction live reload (`just dev`):** `overmind start` runs `air` (Go backend) alongside `vite` (frontend HMR), with Vite proxying `/v1/*` and `/ui/*` to the Go backend.
4. **Clean `go install ...@latest` releases (unchanged `just release` interface):** The release tag points at a *tag-only commit*: a commit that sits on no branch, whose only parent is the CI-proven `main` commit, and whose only addition is `web/dist/`. Release CI builds it with `git commit-tree` against a scratch index. `main` stays clean, while `go install`, GoReleaser, and the Homebrew source tarball all embed the production bundle ([§2.5](#25-release-tags-carry-the-bundle)).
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
- `just dev [port | host:port | host port]` — keeps today's arguments (default bind `0.0.0.0:8312`) and today's seeding of the fictional `.dev-store/` when it's missing. It then runs `overmind start` with `Procfile` (Go `air` on that bind, plus Vite HMR proxying to it). `just dev-ro` serves the embedded `web/dist/` and runs `web-sync` first when `index.html` is absent.
- `just storybook` — starts Storybook dev server (`npm run storybook -w frontend`).
- `just storybook-build` — builds static Storybook (`npm run build-storybook -w frontend`) to verify every story compiles cleanly in CI/gate.
- `just check-ci` — runs Go checks (`gofmt`, `go vet`, `staticcheck`, `go test`) **plus** frontend checks (`format:check`, `lint`, `tsc -b`, `vitest run`, `vite build`).
- `just release` — keeps its no-argument interface, reads the version from `CHANGELOG.md`, and dispatches `release-request.yml` for the exact clean `HEAD` on `origin/main`. It never builds the bundle or creates a tag locally; release CI does both ([§2.5](#25-release-tags-carry-the-bundle)). When `origin` already has `refs/tags/vX.Y.Z`, its local preflight fetches the tag read-only into `FETCH_HEAD` and checks it with `scripts/release-tag-matches.sh` so retrying `just release` after tag creation reaches `release-request.yml`'s tag-only resume path instead of refusing on `$tagged != $sha`.

### 2.5 Release Tags Carry the Bundle

Flapboard already has a release gate ([release process](../reference/release-process.md)). `release-request.yml` proves CI is green for one exact `main` SHA (call it `S`). Its `tag-and-release` job tags `S`, and `release.yml` refuses any tag that doesn't resolve to `S`. Vantage's local `just release <version>`, which mints the tag commit itself, would bypass that proof, so Flapboard doesn't copy it. The bundle goes onto the tag in CI instead:

1. **Build without credentials:** the read-only `prepare-target` job (`contents: read`) checks out `S`, runs `npm ci` and `just web-sync`, and uploads `web/dist/` as a workflow artifact. npm install scripts never run in a job that holds publication credentials.
2. **Mint the tag-only commit:** `tag-and-release` downloads the artifact. Against a scratch index seeded from `S`'s tree, it adds `web/dist/` and creates commit `T` with `git commit-tree -p S`. It then creates the annotated tag `vX.Y.Z` at `T` and pushes only the tag. No branch ref changes.
3. **Verify by shape, not identity:** every "tag resolves to the requested SHA" check becomes one shared predicate, `scripts/release-tag-matches.sh <tag-or-ref> <S>`. That covers `just release`'s local preflight (`Justfile`, fetching `refs/tags/vX.Y.Z` into `FETCH_HEAD` with `--no-tags` when `origin` already has the tag), `release-request.yml` (both the tag-state check and the tag-only resume), `release.yml`, and `publish.yml`. The predicate passes when the tagged commit `T` has exactly one parent, that parent is `S`, and `git diff --name-only S T` is non-empty and lists only paths under `web/dist/`. It also passes when `T` equals `S`, but only for resuming a tag created before this change. A fresh tag is always minted as a tag-only commit. Everything is still pinned to `S`: the `sha` input passed between workflows remains `S`, and `release.yml` still reads `CHANGELOG.md` from `S`.
4. **Downstream consumers need no Node:** GoReleaser, the Homebrew formula (which builds from the tag tarball with Go alone), the wheels, and `go install …@vX.Y.Z` all build from `T`, so `//go:embed all:dist` picks up the bundle.
5. **Failure states:** if the bundle build fails, `prepare-target` fails, so the run creates no tag and no release, and the existing "never rerun after tag creation" rule is unaffected. If the artifact is missing or empty (no `index.html`), `tag-and-release` refuses before tagging. If publication fails after the tag is pushed, retrying `just release` from `S` passes the local preflight via `scripts/release-tag-matches.sh` and reaches `release-request.yml`'s existing tag-only resume path.

## 3. What Done Looks Like

1. `just build`, `just check-ci`, `just dev`, and `just storybook` all work out of the box with zero manual frontend steps.
2. `DESIGN.md` exists and every design-system primitive + every Flapboard page has interactive Storybook stories runnable via `just storybook` (with Dark/Light switcher and 4 operator viewport presets) and verified via `just storybook-build`.
3. All 7 Flapboard Web UI routes (`/`, `/tickets/:id`, `/sidings`, `/surveys`, `/outbox`, `/roadmap`, `/feedback`) run as a React + TypeScript SPA backed by `/v1/ui/*` + `/v1/events` SSE with full feature parity and live updates.
4. `scripts/web-ui-density-metrics.mjs` passes **56/56** route×viewport×theme checks with **`0px` horizontal overflow** and meets or beats our post-pass-2 density scorecard.
5. Legacy `internal/web/templates/*.html` are retired once parity and density checks are green, and `web/dist/` remains untracked on `main`.
6. A release cut with the argument-free `just release` produces a tag at a tag-only commit whose parent is the proven `main` SHA, retrying `just release` after tag creation reaches the existing tag-only resume path, and `go install github.com/mschulkind-oss/flapboard/cmd/flapboard@v<version>` serves the React UI with no Node toolchain present.

## 4. Decision Ledger

| ID | Decision | Rationale |
|---|---|---|
| D-FE1 | Copy `mschulkind-oss/vantage`'s Go + Vite + `just` + gitignored `web/dist` + tag-only `just release` pattern | Eliminates `dist/` churn on `main`, preserves `go install ...@latest`, and makes frontend builds invisible through `just`. |
| D-FE2 | Stack: Vite + React 19 + TypeScript + Vitest + Storybook (`@storybook/react-vite`) | Matches Vantage's exact frontend stack (React 19 + Vite + TS + Vitest) and gives first-class Storybook support for auditing the design system. |
| D-FE3 | Prioritize at Milestone 0 (top of `docs/tillr/roadmap.md`) and retire legacy Go-template `ui-8` | Avoids spending any more tokens maintaining Go `html/template` pages that are being replaced immediately. |
| D-FE4 | Keep CSS design tokens (`tokens.css` for Softened Dark + Warm Limestone Light) and `DESIGN.md` as the single source of truth | Preserves Flapboard's proven dense split-flap concourse identity while making every primitive auditable in Storybook. |
| D-FE5 | Mint the `web/dist/` tag-only commit inside `release-request.yml`. The bundle is built in the read-only `prepare-target` job and committed with `git commit-tree -p <proven SHA>`. `just release` keeps its no-argument interface, and every tag check — including `just release`'s local preflight (`Justfile`) — accepts "only parent is the proven SHA, diff confined to `web/dist/`" (or `T == S` for pre-change tags) via `scripts/release-tag-matches.sh`. | Vantage's local `just release <version>` would bypass Flapboard's exact-commit CI proof and its CI-only tagging ([release process](../reference/release-process.md)). Doing the tagging in CI keeps that proof while still putting the bundle in `go install` builds, GoReleaser builds, and Homebrew source tarballs, keeps npm out of the job that holds credentials, and preserves retrying `just release` after tag creation to reach the tag-only resume path. |
| D-FE6 | `just dev` keeps its current `[port \| host:port \| host port]` arguments and its `.dev-store/` seeding, and gains `overmind` + Vite only as a second process | The current dev loop and its fictional demo store are what contributors and agents already rely on (`just dev`, `just dev-reset`). Switching to `overmind` shouldn't change how they invoke it. |

---
title: "Dense Operator Web UI: View Models, Scoping, and Honest Absence"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 356de6f
covers:
  - internal/web/embed.go
  - internal/server/ui_api.go
  - internal/server/server.go
  - internal/server/human_auth.go
  - internal/server/policy_api.go
  - internal/server/web_spa.go
  - frontend/src/design-system/Primitives.tsx
  - frontend/src/design-system/StateCluster.tsx
  - frontend/src/design-system/tokens.css
tags: [web-ui, view-models, honest-absence, auth, scoping]
summary: "How Flapboard separates effectful store/SQLite reads and error capture in internal/server from pure view models in internal/web and honest-absence React primitives."
---

# Dense Operator Web UI: View Models, Scoping, and Honest Absence

**Status:** Verified 2026-12-19 against `356de6f`.

Flapboard keeps effectful queries, access control, and error capture inside `internal/server/`, prepares enriched Go view models in `internal/web/embed.go`, serves them as JSON over `/v1/ui/*`, and projects them in React through explicit honest-absence primitives so failed reads never impersonate zero counts.

## Pure vs. Effectful Split

```mermaid
flowchart LR
    req["Browser GET /v1/ui/*"] --> auth["requireUIWebAuth +<br/>newWebReadGateForRequest"]
    auth --> handler["handleWeb* handler<br/>(internal/server/server.go)"]
    handler -->|secondary error -> warn + *Unavailable=true| prep["Renderer.Render*<br/>(internal/web/embed.go)"]
    prep -->|WithViewSink| enc["serveUIView<br/>(internal/server/ui_api.go)"]
    enc -->|JSON + Server-Timing| react["HonestValue / ReplyPill /<br/>BarInline / StateCluster"]
```

### View-Model Sink and Retired HTML Rendering

`internal/web/embed.go` defines the seven view-model structs (`BoardData`, `TicketPageData`, `ExternalData`, `SurveysData`, `OutboxData`, `RoadmapData`, `FeedbackData`) plus `SidebarData`. Rather than loading Go templates, each `Renderer.Render*` method stamps `DevMode` and `ReadOnly`, runs pure presentation enrichment (such as `buildBoardFilterURLs`, `enrichBoardRowDisplay`, `BuildSparkline`, `BuildSurveyProgress`, `NewPRActionCard`, `buildTicketGraphView`, and Goldmark `RenderMarkdown`), and invokes `Renderer.sink(data)`.

- `Renderer.WithViewSink(fn)` shallow-copies the renderer with a per-request capture closure attached via `uiViewSinkKey` (`internal/server/ui_api.go`).
- Calling any `Render*` method with `sink == nil` returns `ErrHTMLRenderingRetired` (`"web: HTML rendering is retired; use the /v1/ui/* view models"`).
- `serveUIView` (`internal/server/ui_api.go`) runs the page handler into a buffered `uiCapture` writer, forwards `Server-Timing` headers, maps `>= 400` statuses into structured JSON error bodies (`not_found`, `forbidden`, `ui_view_failed`), encodes the captured view model as JSON, and emits the deferred `web.perf` log with the encoded JSON byte length.
- All browser navigation routes (`/`, `/tickets/{id}`, `/sidings`, `/external`, `/surveys`, `/outbox`, `/roadmap`, `/projects/{slug}/roadmap`, `/feedback`) serve the same embedded SPA shell (`web/dist/index.html`) via `internal/server/web_spa.go`, returning HTTP `503` when the bundle is missing and `500` when unreadable. Because `/tickets/{id}` always serves the identical shell, ticket existence is never leaked by HTML routing; `GET /v1/ui/tickets/{id}` enforces the uniform JSON `404`.

### Effectful Error Capture (`*Unavailable` Flags)

Every `*Unavailable` boolean uses inverse semantics so a zero-valued Go struct literal represents a healthy read while `true` marks a degraded secondary aggregate.

- **Unified sidebar (`buildUnifiedSidebarFor` in `internal/server/server.go`):** Captures failures from project summaries, outgoing counts, active survey counts, outbox comments, roadmap counts, and external summaries into `SidebarData.*Unavailable` and logs once via `warnSidebar` rather than substituting `0`.
- **Per-page degradation:** Secondary queries inside `handleWebBoard`, `handleWebTicket`, `handleWebExternal`, `handleWebSurveys`, `handleWebOutbox`, `handleWebRoadmap`, and `handleWebFeedback` degrade gracefully by setting their corresponding `*Unavailable` fields instead of failing the whole page with `500` (primary list failure on `/v1/ui/surveys` still returns `503` honestly when no model can be built).

## Auth, Read-Only, and Compartment Scoping

- **Web read authentication (`requireUIWebAuth`):** Wraps every `GET /v1/ui/*` route with `requireWebAuth(..., true)` (returning `401` JSON when unauthorized) and refreshes sliding human session cookies on valid `GET` requests.
- **Compartment read gate (`webReadContext` + `newWebReadGateForRequest` in `internal/server/policy_api.go`):** Resolves caller identity in strict order: explicit bearer token, configured-token cookie, host human or named-consumer session cookie, Tailscale identity, then local/anonymous. Under `--trust-actor-header`, `X-Scope-Project` narrows both admin and consumer principals, failing closed to anonymous when out of bounds. Hidden projects, counts, and rows are omitted, and hidden tickets return uniform `404`.
- **Named consumer (`v2`) vs. host admin (`v1`) sessions (`internal/server/human_auth.go`):** `v1` cookies represent host-admin human approval sessions; `v2` cookies represent shared-read named consumers bounded by project/boundary allowlists (`internal/config/config.go`), failing closed if the configured consumer disappears.
- **Mutation guards:** `readOnlyMiddleware` (`internal/server/server.go`) rejects non-`GET`/`HEAD`/`OPTIONS` mutations under `--read-only` with HTTP `403 read_only` (exempting `/login` and `/logout` when web auth is enabled), and `Renderer.Render*` stamps `ReadOnly` onto every view model and `PRActionCard`. Human-gated `POST /v1/ui/*` mutations pass through `requireHumanApproval`, which requires a `v1` admin session and same-origin CSRF and returns `403 human_approval_required` JSON on failure.

## Frontend Honest-Absence Projection

Four primitives in `frontend/src/design-system/` translate view-model values and `*Unavailable` flags into consistent operator output, styled with `.ds-absent` (italic muted text in `frontend/src/design-system/tokens.css`):

- **`HonestValue` (`Primitives.tsx`):** Single source of truth for cell rendering — `inapplicable` renders `—`, `null` / `undefined` / `""` renders `no data`, and `0` or non-empty text renders literally.
- **`ReplyPill` (`Primitives.tsx`):** Renders `no data` when `null`/`undefined`, `1 reply` for `1`, and `N replies` (including `0 replies`) for measured integers.
- **`BarInline` (`Primitives.tsx`):** Renders `no data` with no bar when unknown, and an empty meter labelled `0` for a genuine zero.
- **`StateCluster` (`StateCluster.tsx`):** Delegates lifecycle state counts to `HonestValue` so unknown counts render `no data` and real zeros render `0`.

## What This Page Does Not Cover

- Per-page layouts, shells, and `DenseTable` column definitions (owned by [`pages-and-shells.md`](./pages-and-shells.md)).
- Contrast ratios, surface palettes, and Storybook story catalogs (owned by [`DESIGN.md`](../../../DESIGN.md)).
- Underlying ticket policy evaluation rules and consumer configuration syntax (see [`policy-bindings.md`](../policy-bindings.md) and [`roadmap-sharing.md`](../roadmap-sharing.md)).

## Current Values

Verified at `356de6f`. This table owns `/v1/ui/*` endpoints, `*Unavailable` flag surfaces, honest-absence mappings, and SPA shell error codes for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| View-model `GET` endpoints (7) | `/v1/ui/board`, `/v1/ui/tickets/{id}`, `/v1/ui/sidings`, `/v1/ui/surveys`, `/v1/ui/outbox`, `/v1/ui/roadmap` (`?project=` sets `slug`), `/v1/ui/feedback` | `registerUIAPIRoutes` (`internal/server/ui_api.go`) |
| Human-gated `POST` endpoints (14) | `/v1/ui/outbox/{ticket}/{cid}/{approve,reject}`, `/v1/ui/outbox/tickets/{id}/{admit,decline,approve-build,decline-build,skip}`, `/v1/ui/outbox/proposals/{pid}/{approve,reject}`, `/v1/ui/outbox/pr-actions/{id}/{approve,reject}`, `/v1/ui/outbox/bridge/{id}/{approve,reject}`, `/v1/ui/github/enable` | `registerUIMutationRoutes` (`internal/server/ui_api.go`) |
| Open web-authenticated `POST` endpoints (2) | `/v1/ui/feedback`, `/v1/ui/sidings/{slug}/repo` | `registerUIMutationRoutes` (`internal/server/ui_api.go`) |
| Retired HTML sentinel error | `ErrHTMLRenderingRetired` (`"web: HTML rendering is retired; use the /v1/ui/* view models"`) | `internal/web/embed.go` |
| Missing / unreadable SPA shell statuses | HTTP `503` (missing `web/dist/index.html`), HTTP `500` (unreadable bundle) | `internal/server/web_spa.go` |
| `SidebarData` unavailability flags (6) | `OpenUnavailable`, `ActiveSurveyUnavailable`, `OutboxUnavailable`, `RoadmapUnavailable`, `OutgoingUnavailable`, `ExternalUnavailable` | `SidebarData` (`internal/web/embed.go`) |
| Page view-model unavailability groups | `BoardData` (6 flags), `ExternalData` (4), `FeedbackData` (2), `SurveysData` (`CommentsUnavailable`), `RoadmapData` (4 page + per-section flags), `OutboxData` (5), `TicketPageData` / `TicketRenderOptions` (summary, outgoing, follow-ups, from-survey, dependency, PR, graph, graph-expansion) | `internal/web/embed.go` |
| `HonestValue` output mapping | `inapplicable` → `—`; `null` / `undefined` / `""` → `no data`; `0` → `0`; text → literal | `HonestValue` (`frontend/src/design-system/Primitives.tsx`) |

## Where the Code Lives

| Component | Package / directory and symbols |
| :--- | :--- |
| View-model structs, sink, and pure helpers | `internal/web` (`embed.go`: `Renderer.WithViewSink`, `ErrHTMLRenderingRetired`, `BuildSidebar`, `PartitionSidebarProjects`, `BuildSparkline`, `BuildSurveyProgress`, `NewPRActionCard`, `buildTicketGraphView`) |
| `/v1/ui/*` JSON wrapper and route table | `internal/server` (`ui_api.go`: `serveUIView`, `requireUIWebAuth`, `registerUIAPIRoutes`, `registerUIMutationRoutes`) |
| Effectful handlers and error capture | `internal/server` (`server.go`: `buildUnifiedSidebarFor`, `handleWebBoard`, `handleWebTicket`, `handleWebExternal`, `handleWebSurveys`, `handleWebOutbox`, `handleWebRoadmap`, `handleWebFeedback`) |
| Auth, scoping, and SPA shell serving | `internal/server` (`human_auth.go`, `policy_api.go`, `web_spa.go`) |
| Frontend honest-absence primitives | `frontend/src/design-system` (`Primitives.tsx`, `StateCluster.tsx`, `tokens.css`) |

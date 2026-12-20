---
title: "Ticket Dependency Graphs: Graph Reads and Ticket Diagram"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 356de6f
covers:
  - internal/model/model.go
  - internal/server/graph_api.go
  - internal/server/policy_api.go
  - internal/server/server.go
  - internal/web/embed.go
  - internal/cli/cli.go
  - frontend/src/pages/TicketPage.tsx
  - frontend/src/components/DependencyGraph.tsx
tags: [dependencies, graph, api, cli, web-ui, spa]
summary: "Policy-filtered GET /v1/tickets/{id}/graph reads, keyset pagination, three-state edge attribution, flapboard graph CLI, server /v1/ui/tickets/{id} GraphView, and the React SPA TicketPage diagram."
---

# Ticket Dependency Graphs: Graph Reads and Ticket Diagram

**Status:** Verified 2026-12-19 against `356de6f`.

Agents and browsers inspect a ticket's dependency neighborhood through one policy-filtered graph builder (`buildTicketGraph` in `internal/server/graph_api.go`). Every read starts from one anchor ticket, paginates visible immediate neighbors in canonical ticket-ID order, redacts attribution all-or-nothing, and reports completeness honestly without computing percentages, deadlines, or execution schedules.

## Graph Read Route (`GET /v1/tickets/{id}/graph`)

`GET /v1/tickets/{id}/graph` requires authentication and resolves `{id}` (canonical ID, `<ID>-<slug>`, or moved-from alias) through `readGate.ticketIDReadable`. Missing, out-of-scope, or hidden roots return uniform `404 not_found` with no existence or alias oracle; internal graph-load errors return `500 graph_failed`.

Query parameters:

- `direction`: `both` (default), `upstream` (prerequisites), or `downstream` (dependents). Invalid values return `400 invalid_direction`.
- `limit`: direct visible neighbors per page, `1..100` (default `100`). Invalid or out-of-range values return `400 invalid_limit`.
- `cursor`: optional canonical ticket ID from a previous page's `pagination.next_cursor`. Continuation returns deduplicated visible immediate neighbors sorting lexicographically after `cursor` (`id > cursor`, ordered by `id ASC`). Malformed or non-canonical cursors return `400 invalid_cursor`.

Because `next_cursor` is always the last visible neighbor ID on the page, pagination never leaks hidden ticket IDs and stays stable across concurrent edits.

## Response Shape (`TicketGraph`)

`GET /v1/tickets/{id}/graph` returns `model.TicketGraph` (re-indented verbatim by `flapboard graph --json`):

- **Top-level fields:** `root_id`, `scope` (always `"visible_only"` so every response states it covers visible work without acting as a hidden-ticket existence oracle), `complete`, `incomplete_reasons`, `upstream_scan_complete`, `nodes`, `edges`, `declined_prerequisites`, `issues`, and `pagination` (`direction`, `limit`, `has_more`, and `next_cursor` when `has_more` is true).
- **`nodes`:** Anchor first (`is_root: true`), followed by at most `limit` deduplicated visible immediate neighbors in canonical `id ASC` order. Each node carries `id`, `display_id`, `project`, `title`, `kind`, `status`, optional `duplicate_of`, `fulfillment`, `upstream_count`, `downstream_count`, `upstream_expanded`, `downstream_expanded`, and optional `request` (redacted by the same read-gate rule as `GET /v1/tickets/{id}`). Neighbor counts count visible neighbors only.
- **`edges`:** Deduplicated visible links whose endpoints both appear in `nodes`, oriented from prerequisite (`from`) to dependent (`to`), sorted by `(from ASC, to ASC)`. Visible crossing links between two returned neighbors are included without adding nodes. Any legacy self-loop on the anchor appears on the first page (`cursor == ""`).
- **`declined_prerequisites`:** Deduplicated visible prerequisites with fulfillment `declined` reachable upstream from `root_id`, sorted by `(depth ASC, id ASC)`.
  - `depth` is the shortest visible hop count from `root_id` via [breadth-first search (BFS)](https://en.wikipedia.org/wiki/Breadth-first_search). Hidden tickets are never traversed and consume no walk budget.
  - The walk is not limited to the current page, so a declined prerequisite transitively upstream of a neighbor on another page still appears.
  - The walk never expands through a `fulfilled` prerequisite: the fulfilled ticket is admitted as a node, and declined or damaged tickets behind it do not propagate through it.
  - Diamond paths deduplicate without triggering a cycle issue.
  - The upstream walk stops at configured bounds (node, depth, and scanned-row caps in [Current Values](#current-values)).
- **`issues`:** Visible damaged-graph facts encountered on the anchor or during the visible upstream walk:
  - `dangling_reference` (`from` key, `to` dependent ID), emitted only when `readGate.prefixReadable` permits the dangling key's project prefix; unreadable prefixes are omitted silently.
  - `cycle` (`from` prerequisite ID, `to` dependent ID), emitted only across visible edges.

Only visible tickets appear anywhere in the response. A hidden neighbor is skipped silently: it is not counted, not listed, and not reported in `issues` or `incomplete_reasons`.

## Link Attribution

Each edge carries an `attribution` object whose `state` is computed by `readGate.redactGraphAttribution` (`internal/server/policy_api.go`):

| Viewer state | Condition | Returned fields |
| :--- | :--- | :--- |
| `recorded` | Link has a stored declaration and the viewer passes all three checks: `project` as a project reference, `principal` as an actor reference, and `actor` as an actor reference. | `state`, `project`, `principal`, `actor` (omitted if empty), `declared_at` |
| `unknown` | Link has no stored declaration. Identical for every viewer. | `state` only |
| `withheld` | Link has a stored declaration, but the viewer fails at least one of the three checks above. | `state` only (all four declaration fields omitted all-or-nothing) |

`withheld` is a viewer-facing label only and is never stored. `unknown` never stands in for `withheld`.

## Completeness Semantics

`complete` is `true` only when `incomplete_reasons` is empty. `incomplete_reasons` contains the sorted, deduplicated subset of:

- `paginated`: some visible neighbor falls before or after the current page (`has_more` is true, or `cursor` was supplied and at least one visible neighbor sorts at or before `cursor`). The server does not verify whether a caller actually fetched earlier pages.
- `collapsed_neighbors`: at least one returned node has visible neighbors in a requested direction that are not expanded.
- `traversal_limit`: the upstream walk hit its node, depth, or scanned-row bound (`upstream_scan_complete` is `false` in this exact case).
- `cycle` or `dangling_reference`: at least one matching visible damaged-graph fact appears in `issues`.

Continuation ending (`has_more: false`) does not imply `complete: true`: `collapsed_neighbors`, `traversal_limit`, and non-empty `issues` each keep `complete: false` on the final page.

## CLI Surface (`flapboard graph`)

`flapboard graph <id> [--direction both|upstream|downstream] [--limit 1..100] [--cursor <id>] [--json]` calls `GET /v1/tickets/{id}/graph` (defaulting to `direction=both&limit=100` and validating `--direction` and `--limit` locally before sending a request).

- `--json` prints the `TicketGraph` JSON re-indented verbatim.
- Text output prints the root, `Scope: visible_only`, `Complete: yes` or `Complete: no (<reasons>)`, `Upstream scan: limited` when `upstream_scan_complete` is `false`, nodes, edges with attribution labels, declined prerequisites, issues, and—when `has_more` is true—a copyable `flapboard graph <root> --direction <d> --limit <n> --cursor <next>` continuation command.
- **Version skew:** A plain `404` with no server error code reports client/server version skew with an upgrade hint (`GET /v1/tickets/<id>/graph returned 404 (client/server version skew): upgrade the flapboard hub server ...`) and never falls back to `watchers`, `depends_on`, or `GET /v1/tickets/{id}`. Coded errors pass through unchanged.

## Ticket Page Diagram: Server `GraphView` vs. React SPA

Two layers exist in the repository today following the React single-page app (SPA) migration that retired Go `html/template` pages:

### Server View-Model Layer (`GET /v1/ui/tickets/{id}`)

`handleUITicket` (`internal/server/server.go`) and `internal/web/embed.go` still populate `TicketPageData.GraphView` (`*TicketGraphView`) alongside direct `DependsOnRefs` and `BlocksRefs`:

- Calls the same policy-filtered `buildTicketGraph` read as `GET /v1/tickets/{id}/graph` with `direction=both`.
- Accepts `?graph_expand=<canonical ID>` to expand one level of a direct neighbor in place (reporting hidden or non-adjacent targets without echoing their IDs) and `?graph_cursor=<canonical ID>` for pagination (falling back to the first page on malformed cursors).
- Populates project-grouped entries, `Attribution:` strings (`recorded`, `unknown`, `withheld`), fulfillment and active/declined/human-request flags, single-occurrence deduplication, `ALSO A DEPENDENT` cycle markers, `SELECTED` markers, `Partial view` / `No visible prerequisites or dependents` states, and stale-notice fields when a graph read fails.

### Verified Implementation Asymmetry in the React SPA

Browser navigations to `/tickets/{id}` are served by `handleSPA` (`internal/server/server.go`) and rendered by `TicketPage` (`frontend/src/pages/TicketPage.tsx`) using `DependencyGraph` (`frontend/src/components/DependencyGraph.tsx`):

- `TicketPage` fetches `/v1/ui/tickets/${encodeURIComponent(id)}` without reading or forwarding `graph_cursor` or `graph_expand` from the browser URL.
- The TypeScript `TicketView` interface mirrors `DependsOnRefs`, `BlocksRefs`, and `DependenciesUnavailable`, but does **not** declare or consume `GraphView`.
- `TicketPage` passes only `view.DependsOnRefs` and `view.BlocksRefs` (mapped via `toGraphNodes`) into `DependencyGraph`.
- `DependencyGraph` renders a project-grouped, keyboard-navigable (`ArrowUp`/`ArrowDown`, `Enter`/`Space`) interactive list with an assistive-technology mirror, an empty state (`No dependencies or blocked tickets.`), and an unavailable banner (`Dependency data is unavailable for this ticket. Relationships below may be incomplete.`).
- Consequently, the React SPA currently does **not** expose `GraphView`'s edge attribution (`recorded`/`unknown`/`withheld`), fulfillment flags, transitively upstream `declined_prerequisites`, `issues` / `ALSO A DEPENDENT` cycle flags, `Partial view` pagination controls, or `Show links` one-level expansion. Callers needing full TG-D11 graph detail today read `GET /v1/tickets/{id}/graph` or run `flapboard graph <id>`.

## What This Page Does Not Cover

- Read-gate principal resolution and Web aggregate counts live in [`read-gate-and-web-aggregates.md`](./read-gate-and-web-aggregates.md).
- Canonical `depends_on` storage, declarations, resolution, and cycle validation live in [`links-resolution-and-cycles.md`](./links-resolution-and-cycles.md).
- Fulfillment classification, dependency events, attention, and lifecycle subscriptions live in [`fulfillment-events-and-subscriptions.md`](./fulfillment-events-and-subscriptions.md).

## Current Values

Verified at `e9384a7`. This table owns graph API query bounds, BFS limits, error codes, and viewer attribution/completeness constants for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Graph read route | `GET /v1/tickets/{id}/graph` | `registerRoutes` (`internal/server/server.go`) |
| `direction` values (default) | `both` (default), `upstream`, `downstream` | `handleGetTicketGraph` (`internal/server/graph_api.go`) |
| `limit` bounds (default) | `1..100` (default `100`) | `graphDefaultLimit`, `graphMaxLimit` (`internal/server/graph_api.go`) |
| Upstream BFS bounds | max depth `32`, max visible upstream nodes `500`, max scanned dependency rows `5000` | `internal/server/graph_api.go` |
| Graph scope constant | `scope: "visible_only"` | `buildTicketGraph` (`internal/server/graph_api.go`) |
| Graph HTTP error codes | `400 invalid_direction`, `400 invalid_limit`, `400 invalid_cursor`, `404 not_found`, `500 graph_failed` | `handleGetTicketGraph` (`internal/server/graph_api.go`) |
| Viewer attribution states | `recorded`, `unknown`, `withheld` | `readGate.redactGraphAttribution` (`internal/server/policy_api.go`) |
| `incomplete_reasons` vocabulary | `paginated`, `collapsed_neighbors`, `traversal_limit`, `cycle`, `dangling_reference` | `buildTicketGraph` (`internal/server/graph_api.go`) |
| Server UI ticket route & query params | `GET /v1/ui/tickets/{id}` (`?graph_expand=`, `?graph_cursor=`, populated into `TicketPageData.GraphView`) | `internal/server/server.go`, `internal/web/embed.go` |
| React SPA ticket route & diagram props | `/tickets/:id` (`TicketPage` passes `DependsOnRefs`, `BlocksRefs`, `DependenciesUnavailable` to `DependencyGraph`) | `frontend/src/pages/TicketPage.tsx`, `frontend/src/components/DependencyGraph.tsx` |

## Where the Code Lives

| Component | Package and symbols |
| :--- | :--- |
| Graph wire types | `internal/model/model.go` (`TicketGraph`, `GraphNode`, `GraphEdge`, `GraphAttribution`, `GraphDeclinedPrerequisite`, `GraphIssue`, `GraphPagination`) |
| Graph builder, pagination, and HTTP handler | `internal/server/graph_api.go` (`buildTicketGraph`, `handleGetTicketGraph`), `internal/server/policy_api.go` (`redactGraphAttribution`) |
| Server ticket UI view model | `internal/web/embed.go` (`TicketPageData`, `TicketGraphView`) |
| CLI graph client | `internal/cli/cli.go` (`cmdGraph`) |
| React SPA ticket diagram | `frontend/src/pages/TicketPage.tsx` (`TicketView`, `TicketPage`), `frontend/src/components/DependencyGraph.tsx` (`DependencyGraph`) |

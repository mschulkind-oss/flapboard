---
title: "Scoped Docs & Roadmaps: Audience Search Ranking, Event Filtering, and Projected Sequences"
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: e9384a7
covers:
  - internal/server/projected_seq.go
  - internal/server/policy_api.go
  - internal/server/server.go
tags: [audiences, search, sse, events, sequences, isolation]
summary: "How Flapboard eliminates corpus-wide BM25 search leaks, hidden roadmap event leaks, global sequence counter side-channels, and catalog-error epoch leaks for audience-scoped callers."
---

# Scoped Docs & Roadmaps: Audience Search Ranking, Event Filtering, and Projected Sequences

**Status:** Verified 2026-12-20 against `e9384a7`.

Filtering hidden rows out of HTTP responses is insufficient when a caller holds an audience view on any project: SQLite FTS5 BM25 scores depend on hidden corpus statistics, fallback event delivery can expose vanished roadmap keys, and hub-wide `events.seq` counters reveal how many hidden events occurred between two visible ones. Flapboard closes all four side-channels in `internal/server` without changing wire shapes or adding per-caller tables to `internal/index`.

## Audience-Safe Search Ranking (D9)

When `readGate.anyAudienceView()` holds for **any** project in the caller's catalog (including the fail-closed public-only view produced by an unparseable `sharing.yaml`), every search surface (`GET /v1/search` and the search paths of `handleWebBoard` and `handleWebExternal`) switches off FTS5 BM25 ranking inside `searchForGate`:

1. Query `Index.SearchTickets` with SQL `Limit: 0` so no BM25-ordered cut happens before authorization.
2. Drop every hit denied by `gate.allowsTicket(res.Ticket)`.
3. Zero `Rank` (`0`) on every surviving hit, preserving the existing JSON schema.
4. Sort surviving hits deterministically by `updated_at` descending, then `id` descending (`ListTickets` order).
5. Apply the caller's limit or page cap last.

Triggering on *any* audience view across the catalog — rather than only the searched project — prevents a caller from measuring corpus-wide `tickets_fts` document frequencies by querying a different project. Owners and callers with no audience view keep existing BM25 `rank` values and ordering unchanged.

## Roadmap-Bearing Event Filtering

`Server.eventReadable` guards live SSE delivery, historical replay, and Web event streams uniformly:

- **Catalog failure:** Returns `false` unconditionally whenever `gate.loadErr` is true, including for projectless events.
- **Audience-matched roadmap events:** For an audience-matched principal on `ev.Project`, any roadmap-bearing event (`ev.Kind == "roadmap"`, `ev.Type` prefixed with `roadmap.`, or non-empty `ev.SourceRef`) is delivered only when its ticket loads, `allowsTicket` permits it, and every carried source key (`ev.SourceRef` plus payload keys `source_ref`, `old_key`, `new_key`, `suspected_new_key`) resolves via `Index.GetRoadmapEntry` to a `public` entry. Otherwise the whole event is withheld rather than sanitized or routed through the project-read fallback — withholding `roadmap.key_vanished` for non-public keys automatically.
- **Public-roadmap withdrawal:** When `gate.publicRoadmapWithdrawn(ev.Project)` holds for a non-owner, roadmap-bearing events are similarly withheld unless every carried source key resolves to an authorized non-public entry.

## Per-Caller Projected Event Sequence Space (D10)

When `anyAudienceView()` holds (or when an unauthenticated `PrincipalAnonymous` caller probes `GET /v1/health` on a hub where any project configures `roadmap_audiences` or has an unparseable `sharing.yaml`), `Server.projectedEventLog` projects the current hub epoch's readable persisted events into a per-caller cursor space `(projEpoch, 1..visibleHead)`:

```mermaid
flowchart LR
    req["/v1/events, /v1/attention, or /v1/health"] --> lock["Acquire projectedSeqMu"]
    lock --> loop["Bounded epoch-stability loop:<br/>Epoch -> buildReadGate -> EventsSince(0) -> eventReadable"]
    loop -->|"loadErr"| fc["Return catalog-unavailable<br/>(head_seq: 0 / empty items)"]
    loop -->|"!useProjected"| inv["Mark caller state invalidated;<br/>use global epoch & seq"]
    loop -->|"useProjected"| diff{"Readable global seqs<br/>append-only prefix?"}
    diff -->|"yes (same hub epoch)"| keep["Keep gen; assign seq 1..visibleHead"]
    diff -->|"no / shrunk / mode flip"| bump["Increment gen; replace prefix;<br/>projEpoch forces resync_required"]
```

- **Serialization and rebuild safety:** `Server` holds `projectedSeqMu` across the entire `projectedEventLog` call and retries up to the bounded attempt limit if `s.hub.Epoch()` changes during `EventsSince` or `eventReadable` (preventing concurrent calls from resurrecting stale snapshots or exposing torn `(oldEpoch, 0)` pairs during `Index.Rebuild`). Exhausting retries fails closed with an error without modifying caller state.
- **Caller identity and generation stability:** State is keyed in memory by canonical `(principal, bound)` identity (`projectedCallerKey`, distinguishing `nil` vs. non-nil `bound`) with a per-server random `projBootID`. Projected epochs format as `<curEpoch>-p<projBootID>-<gen>` (no `:`, keeping `<epoch>:<seq>` cursor parsing unchanged). Hidden events never alter `readableSeqs` or `gen`; any non-append-only readability mutation (middle/tail shrinkage, retroactive insertion) or observed return from non-audience mode (`invalidated = true`) increments `gen`.
- **Parity across all three sequence surfaces:**
  - **`GET /v1/events` (`handleEvents`):** Projected requests subscribe via `Hub.SubscribeGroups` with an empty `index.EventFilter{}` (which also excludes opt-in `branch.updated` events so audience readers never see repository branch/revision metadata or sequence shifts), evaluate `since`/`Last-Event-ID` strictly against `(streamEpoch, visibleHead)`, skip historical replay when `!hasSince`, re-check visibility per replayed event before emitting coalesced batches (`writeSSEBatch`), and call `projectedEventLog` for matching live events (using `checkProjectedStreamMode` on non-matching events to detect mode exits). Any `logNow.Epoch != streamEpoch` emits `resync_required` once ahead of the group's surviving events; unpersisted events preserve `Seq: 0`. Non-audience streams re-check a fresh `replayGate` after `Hub.SubscribeGroups` before emitting `resync_required` or replay, closing cleanly if the caller entered audience mode.
  - **`GET /v1/attention` (`handleAttention`):** Keeps its `{"items", "epoch"}` envelope (no `head_seq`), rewrites each surviving `AttentionItem.LatestSeq` to its projected sequence before `after_seq` comparison, and resets stale cursors against `(log.Epoch, log.VisibleHead)`.
  - **`GET /v1/health` (`handleHealth`):** Stays unauthenticated for liveness probes while returning `(log.Epoch, log.VisibleHead)` for audience callers and for anonymous callers on hubs with audience sharing (returning `0` under default-deny policy so stripping credentials cannot expose hub `head_seq`).
  - **`GET /ui/events` (`handleWebEvents`):** Emits only `{type, ticket_id, display_id}` with no sequence fields, relying on `eventReadable`.

## Fail-Closed Catalog-Error Cursor (D12)

Whenever project catalog loading fails (`gate.loadErr`, `replayGate.loadErr`, or `projectedEventLog` `LoadErr`), the server cannot tell whether the caller selects an audience view. Every sequence-bearing surface therefore withholds both the hub UUID epoch and any global sequence and emits the single fixed opaque epoch `catalog-unavailable`:

- **`GET /v1/events`:** Emits `event: resync_required` with `{"epoch": "catalog-unavailable", "head_seq": 0}` only when `hasSince` is stale against `(catalog-unavailable, 0)`, flushes, and returns with zero events without subscribing.
- **`GET /v1/attention`:** Returns `{"items": [], "epoch": "catalog-unavailable"}`.
- **`GET /v1/health`:** Returns `epoch: "catalog-unavailable", head_seq: 0` for every caller.

> [!WARNING]
> **Never replace `catalog-unavailable` with an empty string or the raw hub epoch.** `flapboard watch` ignores empty resync epochs, and emitting the raw hub epoch leaks global cursor identity on catalog outages.

## What This Part Is Not

- Not a SQLite schema or `internal/index` feature: all sequence projection lives in memory inside `internal/server`.
- Not a change to non-audience callers on healthy catalogs: hub-level owners, authenticated non-audience callers, and unauthenticated `/v1/health` probes on hubs without audience sharing keep global `epoch`, `seq`, `head_seq`, and BM25 ranking unchanged.
- Not durable across server restarts: `projBootID` regenerates per `Server` instance, forcing a clean `resync_required` after restart.

## What a Designer Can Change Here

- Adjust `projectedMaxAttempts` if large-store rebuild contention ever needs a different retry ceiling.
- Add new sequence-bearing endpoints only by routing them through `projectedEventLog` and handling `failClosedEpoch` on `LoadErr`.

## Current Values

Verified at `e9384a7`.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Fail-closed catalog-error epoch | `"catalog-unavailable"` (paired with `head_seq: 0` on health/SSE, empty `items` on attention) | `failClosedEpoch` (`internal/server`) |
| Epoch-stability retry budget | `8` attempts (no sleep; fails closed on exhaustion) | `projectedMaxAttempts` (`internal/server`) |
| Projected epoch format | `<curEpoch>-p<projBootID>-<gen>` (disjoint from hub UUID, contains no `:`) | `projectedEventLog` (`internal/server`) |
| Audience search fallback sort | `Rank = 0`, ordered by `updated_at DESC, id DESC` (SQL `Limit: 0`, caller limit applied last) | `searchForGate` (`internal/server`) |
| Sequence-bearing endpoints | `GET /v1/events`, `GET /v1/attention`, `GET /v1/health` | `Server` (`internal/server`) |

## Where the Code Lives

| Component | Package & Key Symbols |
| :--- | :--- |
| Projected sequence engine & fail-closed epoch | `internal/server` (`projectedEventLog`, `checkProjectedStreamMode`, `invalidateProjectedSeq`, `projectedCallerKey`, `failClosedEpoch`) |
| Audience event & withdrawal filtering | `internal/server` (`eventReadable`, `roadmapEventNonPublic`, `roadmapEventPublic`, `readGate.anyAudienceView`) |
| Audience-safe search & sequence handlers | `internal/server` (`searchForGate`, `handleSearch`, `handleEvents`, `handleAttention`, `handleHealth`) |

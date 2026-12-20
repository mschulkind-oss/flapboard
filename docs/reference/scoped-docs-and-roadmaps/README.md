---
title: "Scoped Docs, Roadmaps, Compartments, and Cross-Hub Bridges"
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: e9384a7
covers:
  - internal/model/model.go
  - internal/model/roadmap_parse.go
  - internal/config/config.go
  - internal/policy/policy.go
  - internal/store/snapshots.go
  - internal/store/sharing.go
  - internal/store/bridge_outbox.go
  - internal/index/index.go
  - internal/hub/roadmap.go
  - internal/hub/public_roadmap.go
  - internal/hub/bridge.go
  - internal/hub/bridge_sync.go
  - internal/sync/github/github.go
  - internal/server/policy_api.go
  - internal/server/roadmap_api.go
  - internal/server/projected_seq.go
  - internal/server/bridge_api.go
  - internal/server/human_auth.go
  - internal/server/web_aggregates.go
  - internal/server/server.go
  - internal/web/embed.go
  - internal/cli/roadmap.go
  - internal/cli/roadmap_version.go
  - internal/cli/charter.go
  - internal/cli/docs.go
  - internal/cli/policy.go
  - frontend/src/pages/RoadmapPage.tsx
  - frontend/src/pages/OutboxPage.tsx
tags: [compartments, visibility, roadmap, docs, sharing, bridges, consumers, policy]
summary: "Reference constellation for Flapboard's compartment isolation, fail-closed visibility, network-first roadmap/docs sync, charters and audience-versioned sharing, public GitHub roadmap retrieval, projected event/search isolation, named human consumers, and bounded cross-hub bridges."
---

# Scoped Docs, Roadmaps, Compartments, and Cross-Hub Bridges

**Status:** Verified 2026-12-20 against `e9384a7`.

Flapboard lets projects on a single-operator hub share roadmaps, charters, and registered Markdown documentation across workspace boundaries without writing Flapboard IDs into repositories or leaking private data across trust compartments. Projects push snapshots over HTTP (or opt into unauthenticated GitHub retrieval), `internal/policy` gates discovery and reads deterministically by compartment and fail-closed visibility, audience views and projected search/event spaces prevent metadata side-channels, and separate hubs connect only through administrator-configured bounded bridges.

## System Spine

```mermaid
flowchart LR
    repo["Repo Checkout / Public GitHub"] -->|"roadmap sync / docs sync / retrieve"| hub["Flapboard Hub<br/>(roadmapMu + canonical snapshots)"]
    hub --> store["Canonical Files<br/>(project.yaml, sharing.yaml, snapshots/)"]
    store --> idx["Ephemeral SQLite Index<br/>(roadmap_entries, project_docs)"]
    caller["Agent, Consumer, or Bridge"] --> gate["readGate + internal/policy<br/>(compartment, visibility, audience view)"]
    gate -->|"source or audience view"| views["API, CLI, React SPA (/roadmap)<br/>& Projected Search/SSE"]
    caller -->|"watch / comment / depends_on"| mat["Lazy Materialize<br/>(kind: roadmap ticket)"]
    hub <-->|"HTTP + .bridge_outbox / Gate 1"| peer["Peer Flapboard Hub<br/>(bridge:<name>)"]
```

## Principles

- **P1. Network-first sync over HTTP.** Projects may run on different machines or jails from the hub. Roadmap and doc syncing always crosses Flapboard's HTTP API (`roadmap sync`, `docs sync`, or unauthenticated GitHub retrieval); the hub never assumes local filesystem access to a project checkout.
- **P2. Zero Flapboard IDs in tracked repositories.** Repositories own their Markdown. Flapboard never writes ticket IDs, annotations, or sync markers back into any repository checkout.
- **P3. Lazy materialization.** Synced roadmap entries live on the dedicated Roadmap surface without creating ticket-board clutter. An entry materializes into a `kind: roadmap` ticket only on the first interaction (`watch`, `comment`, `depends_on`, or explicit materialize).
- **P4. Deterministic item/tag-level visibility.** Access control uses explicit compartment boundaries, fail-closed visibility tiers, and administrator-configured audience versions evaluated by `internal/policy` and `readGate` — never on-the-fly LLM redaction or summarization.
- **P5. Bounded instance-to-instance bridging.** Separate hubs connect through an administrator-configured, policy-governed `bridge:<name>` link over HTTP rather than open federation.

## Shared Vocabulary

- **Compartment** *(coined here)*: A named trust boundary (`oss`, `personal`, `family`, `work`, or a hub-defined custom slug) assigned to each adopted project via `boundary` in `project.yaml`. Not a per-user ACL or Git branch; it is the coarse isolation domain `internal/policy` checks before any cross-project discovery or read succeeds.
- **Fail-closed visibility** *(coined here)*: Three-tier disclosure classification (`public`, `peers`, `private`) applied to projects, synced roadmap entries, synced docs, and charters. Omitted or unrecognized visibility resolves to `private`; not the comment-level `internal`/`public` flag used for GitHub replies.
- **Repo key** *(coined here)*: A deterministic `source_ref` derived solely from repository-native paths or headings (`doc_path`, or `(roadmap_path, section_slug, normalized_item_slug)`). Never a `<PROJECT>-<N>` ticket ID and never written back into a repository.
- **Lazy materialization** *(coined here)*: Promoting one synced roadmap entry into a `kind: roadmap` ticket on first interaction (`watch`, `comment`, `depends_on`, or explicit materialize). Not eager ticket creation during sync.
- **Charter:** One hub-stored Markdown document explaining what work belongs to a project, published and read independently of project discovery and roadmaps. Not a roadmap entry or synced doc.
- **Audience** *(coined here)*: A named, ordered group of principal selectors declared in `sharing.yaml` that receives a curated roadmap instead of the project's raw source roadmap. Distinct from per-entry `audience_tags` labels.
- **Audience version** *(coined here)*: A precomputed roadmap snapshot published for one audience and served only after approval. Flapboard never generates or edits its text.
- **Source view** *(coined here)*: A project's synced source roadmap filtered per entry by `roadmap:read` policy and public-withdrawal state.
- **Owner principal** *(coined here)*: A hub-level principal, a principal owning the project (`ScopeProject` taking precedence over `Projects`), or a principal holding a `maintainer` binding on that project with empty or matching `ScopeProject` (`policy.IsOwnerPrincipal`).
- **Bounded bridge** *(coined here)*: An administrator-configured HTTP link between two hubs that replicates only allowlisted projects, visibilities, and tags under an explicit trust mode. Not open federation.

## Cross-Cutting Invariants

1. **Canonical files precede ephemeral indexing.** Snapshots, verification records, charters, audience versions, and cross-trust bridge outbox items write atomically under hub/store locks before SQLite updates or event publication, and survive `flapboard reindex`.
2. **Non-existence `404` and zero side-channel leakage.** Disallowed projects, tickets, roadmap entries, docs, and charters return the same `404` as missing items and are omitted from counts, search, SSE, and attention; audience views additionally project metadata, search ranking, and event sequences.
3. **One-writer state ownership:**

| State | Sole writer | Notes |
| :--- | :--- | :--- |
| Synced roadmap & doc snapshots | Owning project sync token or hub public retrieval | Written under `roadmapMu`; repos are never mutated |
| Materialized `kind: roadmap` ticket | Hub coordinator (`internal/hub`) | Created lazily on first interaction; reconciled on sync |
| Compartment, consumer, bridge, and `sharing.yaml` policy | Hub administrator (config / sidecar files) | Flapboard binaries never write `sharing.yaml` |
| Audience approvals and `cross_trust` bridge outbox decisions | Host administrator (`v1` human session) | Named `v2` consumers and agents cannot approve |

## Constellation Map

Each child page answers one architectural question and owns one disjoint `Current values` table.

| Page | Question it answers | Owns `Current values` for |
| :--- | :--- | :--- |
| [`compartments-and-visibility.md`](./compartments-and-visibility.md) | How do compartments, fail-closed visibility, and `readGate` isolate projects, tickets, docs, search, counts, and SSE? | Boundary/visibility defaults, policy action names, `policy explain` read/discover flags |
| [`snapshot-sync-and-materialization.md`](./snapshot-sync-and-materialization.md) | How do network-first roadmap/docs sync, repo keys, rename/vanish reconciliation, lazy materialization, and the Roadmap SPA tab work? | Snapshot size cap, Jaccard threshold, SQLite schema version, snapshot paths/modes, wake events, CLI/SPA routes |
| [`charters-audiences-and-public-retrieval.md`](./charters-audiences-and-public-retrieval.md) | How do `sharing.yaml`, charters, approved audience versions, and checkout-free public GitHub retrieval with fail-closed withdrawal work? | Sharing/audience/charter file paths, fetcher timeout/redirect/body caps, poll cadence, sharing error codes and CLI verbs |
| [`audience-isolation-search-and-events.md`](./audience-isolation-search-and-events.md) | How do search ranking, event filtering, per-caller projected event sequences, and the fail-closed catalog-error cursor prevent metadata and sequence side-channels? | `failClosedEpoch`, epoch-stability retry budget, projected epoch format, affected sequence routes |
| [`consumers-and-bridges.md`](./consumers-and-bridges.md) | How do named human consumers and bounded cross-hub bridges share views and sync allowlisted tickets without granting admin authority or leaking across trust boundaries? | Human `v1`/`v2` cookie formats/TTLs, human-code TTL, bridge defaults/poll/debounce/timeout, `.bridge_outbox` paths/statuses |

## Briefing a Designer Without Source Code

- **Changing compartment rules, visibility defaults, or read/discover enforcement:** Read this page and [`compartments-and-visibility.md`](./compartments-and-visibility.md).
- **Changing roadmap/doc parsing, repo-key matching, lazy materialization, or `/roadmap` UI:** Read this page and [`snapshot-sync-and-materialization.md`](./snapshot-sync-and-materialization.md).
- **Changing charters, `sharing.yaml`, audience versions, or public GitHub retrieval/withdrawal:** Read this page, [`charters-audiences-and-public-retrieval.md`](./charters-audiences-and-public-retrieval.md), and [`../roadmap-sharing.md`](../roadmap-sharing.md).
- **Changing search ordering, SSE replay, `/v1/health`, or `/v1/attention` isolation:** Read this page and [`audience-isolation-search-and-events.md`](./audience-isolation-search-and-events.md).
- **Changing named human browser access or cross-hub bridge syncing:** Read this page and [`consumers-and-bridges.md`](./consumers-and-bridges.md).

## What This System Is Not

- Not an open multi-tenant server or global federation protocol: every hub has one administrator who configures compartments, consumers, `sharing.yaml`, and explicit bridges.
- Not an LLM-driven redactor, summarizer, or roadmap author: disclosure is purely rule- and approval-driven, and audience versions are authored externally.
- Not a two-way repository writer: Flapboard never commits or edits files inside a Git checkout.
- Not a substitute for GitHub issue/PR polling or Siding upstream filing (see [`../github-sync.md`](../github-sync.md) and [`../sidings-upstream-github-feedback/README.md`](../sidings-upstream-github-feedback/README.md)).

## Why It's This Way

Forward-facing rulings retained so future refactors do not undo deliberate isolation or lifecycle constraints.

| ID | Ruling | Why not the obvious alternative |
| :--- | :--- | :--- |
| OQ-DR1 | Configure visibility via `project.yaml` sidecar rules plus optional doc frontmatter, strictly failing closed to `private` when omitted | Inline visibility markup clutters repository roadmaps, and failing open on missing metadata would leak private projects on adoption |
| OQ-DR2 | Auto-sync allowlisted projects on `same_trust` bridges while gating `cross_trust` bridges in `/outbox` on both sides | Blocking personal/family mirrors in `/outbox` adds needless friction, while auto-syncing across trust domains would leak work/personal data silently |
| OQ-DR3 | Move vanished materialized roadmap tickets to `needs_info` and wake the owning watcher rather than auto-closing or calling an LLM | Flapboard stays LLM-free and cannot distinguish shipped vs. dropped items from a deleted bullet alone |
| D9 | Audience-view search drops BM25 rank (`rank: 0`) and sorts visible hits by `updated_at DESC, id DESC` after filtering | FTS5 BM25 scores and SQL `LIMIT` cuts depend on corpus-wide term frequencies that include hidden tickets |
| D10 | Audience callers receive a per-caller projected `(projEpoch, 1..visibleHead)` sequence space across `/v1/events`, `/v1/attention`, and `/v1/health` | Exposing global `events.seq` or `head_seq` reveals hidden event counts; omitting sequence fields breaks incremental `watch` replay |
| D12 | Catalog-error paths emit the fixed opaque epoch `catalog-unavailable` with `head_seq: 0` (empty `items` on attention) instead of the raw hub epoch | On catalog failure the server cannot tell whether the caller selects an audience view, so emitting the hub UUID epoch would leak global cursor state |

**Reads with:** [`../roadmap-sharing.md`](../roadmap-sharing.md) (operator runbook for `sharing.yaml`, charters, public retrieval, and pre-`tg-5`/`tg-6` rollbacks), [`../dense-operator-web-ui/README.md`](../dense-operator-web-ui/README.md) (`RoadmapPage` and `OutboxPage` SPA contracts), [`../github-pr-lifecycle.md`](../github-pr-lifecycle.md) (PR lifecycle sharing the policy engine), [`../happy-path-onboarding-and-goldfish/README.md`](../happy-path-onboarding-and-goldfish/README.md) (`flapboard docs` discovery coexisting with `docs sync`), [`../../design/policy-and-external-lifecycle.md`](../../design/policy-and-external-lifecycle.md) (policy engine foundation), and [`../../design/ticket-dependency-graphs.md`](../../design/ticket-dependency-graphs.md) (dependency links respecting read/discover boundaries).

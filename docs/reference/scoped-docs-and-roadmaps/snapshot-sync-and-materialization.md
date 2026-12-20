---
title: "Scoped Docs & Roadmaps: Snapshot Sync, Repo Keys, and Lazy Materialization"
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: e9384a7
covers:
  - internal/model/model.go
  - internal/model/roadmap_parse.go
  - internal/store/snapshots.go
  - internal/index/index.go
  - internal/hub/roadmap.go
  - internal/hub/hub.go
  - internal/server/roadmap_api.go
  - internal/cli/roadmap.go
  - internal/cli/docs.go
  - internal/web/embed.go
  - frontend/src/pages/RoadmapPage.tsx
tags: [roadmap, docs, sync, snapshots, materialization, spa]
summary: "How Flapboard parses repo roadmaps and docs, syncs snapshots over HTTP with hub-side sidecar visibility, diffs repo keys for rename/vanish drift, lazily materializes kind: roadmap tickets, and renders the React Roadmap tab."
---

# Scoped Docs & Roadmaps: Snapshot Sync, Repo Keys, and Lazy Materialization

**Status:** Verified 2026-12-20 against `e9384a7`.

Projects push their roadmaps and registered Markdown docs into Flapboard over HTTP without ever letting Flapboard write back into a repository checkout. The hub stores normalized snapshots canonically under `<store>/<project>/snapshots/`, indexes them in SQLite outside the default ticket queue, detects renames and vanished entries with a pure snapshot diff, and creates a `kind: roadmap` ticket lazily only when someone watches, comments on, depends on, or explicitly materializes an entry.

## Checkout Parsing and Hub-Side Sidecar Resolution

Parsing and sidecar visibility resolution split cleanly across the HTTP boundary because `<store>/<project>/project.yaml` lives on the hub while checkouts live on arbitrary workstations or jails:

- **Shared zero-filesystem roadmap parser (`model.ParseRoadmapMarkdown`):** Skips fenced code blocks, H1 titles, and non-list prose. H2 headings set `section` (resetting `milestone`); H3 headings under an H2 set the default `milestone`. Each top-level unordered or ordered list item becomes one `RoadmapEntry` preserving continuation lines in `body`:
  - A leading local `.md` Markdown link (`[Title](path.md)`) populates `title` and resolves `doc_path` relative to `roadmap_path` (`model.NormalizeRepoPath`, rejecting repo-root escapes); external URLs and non-`.md` targets keep `doc_path` empty.
  - Leading bold text (`**Title.**`) or the first sentence/line provides `title` when no leading link is present.
  - Leading `[x]`/`[X]` checkboxes set `status: "resolved"`; optional inline `[status: ..., priority: ..., milestone: ...]` overrides fields when valid; canonical `<PREFIX>-<N>` IDs anywhere in the item populate deduplicated `originating_tickets`.
  - When invoked from the CLI (`flapboard roadmap sync`), doc-backed entries whose local `doc_path` exists under `--root` also parse that file's optional YAML frontmatter; otherwise `visibility` is left empty so the hub applies `project.yaml` sidecar rules.
- **Doc discovery and frontmatter (`flapboard docs sync`):** Walks `--path` targets (defaulting to recursive `docs/**/*.md` excluding `docs/roadmap.md`), rejects paths escaping `--root`, strips optional leading YAML frontmatter (`title`, `visibility`, `audience`), fails closed to `private` on unknown non-empty `visibility`, derives the most restrictive visibility tier (`private` < `peers` < `public`) if `visibility` is omitted and `audience` names tiers, and computes a per-doc SHA-256 `content_hash` over raw file bytes.
- **Hub-side sidecar visibility & hash idempotency (`Hub.SyncRoadmap`, `Hub.SyncDocs`):** The CLI sends an empty top-level `content_hash`. Under `Hub.roadmapMu`, the hub resolves `Project.Docs.EffectiveVisibilityForPath` (using `doc_path` or `roadmap_path` for roadmap entries, and `repo_path` for docs) whenever incoming `visibility` is empty, inherits rule `audience` tags when empty, preserves explicit frontmatter `visibility`, assigns deterministic repo keys, and hashes the post-sidecar normalized entries. Matching snapshot hashes return `200 OK` with `no_op: true` without rewriting disk or emitting events; changing a `project.yaml` rule takes effect on the next sync without editing repo files.

## Pure Snapshot Diff, Stable Repo Keys, and Drift Reconciliation

`Hub.DiffRoadmapSnapshots` computes `(added, updated, removed, suspected_renames)` purely from the previous and incoming entry slices without disk or SQLite I/O:

- **Doc-backed keys (preferred):** Entries with a non-empty `doc_path` key by that normalized repo-relative path, so rewording a roadmap bullet never breaks watchers or dependencies.
- **Heading-backed keys:** Standalone entries key by `(roadmap_path, section_slug, normalized_item_slug)`. Duplicate keys within one section receive deterministic ordinal suffixes (`-2`, `-3`, …) and emit a non-fatal sync warning (`model.AssignRoadmapRepoKeys`).
- **Rename drift (`roadmap.rename_suspected`):** When a sync removes a heading-backed key and adds a new heading-backed key in the same `roadmap_path` and `section_slug` with title-token Jaccard similarity at or above the rename threshold, `reconcileMaterializedRoadmapDiff` marks the materialized ticket's context (`needs_rebind=true`, `suspected_new_key=<newKey>`) and publishes `roadmap.rename_suspected` so the owning watcher can rebind it.
- **Vanished keys (`roadmap.key_vanished`):** When a materialized entry disappears without a rename match, the hub moves its ticket to `needs_info`, records `vanished_at` in ticket context, and emits `ticket.status_changed`/`ticket.updated` plus `roadmap.key_vanished` so the owning project's watcher can verify whether it shipped or was dropped. Syncing an empty roadmap clears unmaterialized entries while preserving materialized tickets; if the key later reappears, reconciliation clears `vanished_at` and resumes updating the existing ticket.

> [!WARNING]
> **Ordinary `SyncRoadmap` pushes always set `PublicRetrieved = false` and never touch `roadmap.verification.json`.** Pushing local content cannot spoof public GitHub retrieval or clear a failed public-source verification check (see [`charters-audiences-and-public-retrieval.md`](./charters-audiences-and-public-retrieval.md)).

## Lazy Materialization and Queue Separation

Unmaterialized roadmap entries create zero tickets during sync. Four surfaces lazily materialize an entry under `Hub.roadmapMu` into a single `kind: roadmap` ticket bound via `SourceRef = repo_key`:

1. **Explicit endpoint:** `POST /v1/projects/{slug}/roadmap/materialize` (`{"repo_key": "..."}`), returning `201` on creation and `200` on reuse. An authorized-entry check returns `409 roadmap_entry_changed` if a concurrent sync changed the entry under the caller.
2. **Watch:** `Hub.WatchRoadmapEntry` materializes the entry and adds the watcher via `UpdateTicket`.
3. **Comment:** `Hub.CommentOnRoadmapEntry` (and `AddComment` targeting `<project>:<repo_key>`) materializes or rebinds before appending the comment.
4. **Dependencies:** Ticket creation and `depends_on` updates recognize repo keys and materialize on demand before recording the dependency edge.

Materialization writes canonical `ticket.md` before updating SQLite bindings (`SetRoadmapEntryMaterialized`), and subsequent syncs recover partially committed canonical tickets automatically. Default board and list SQL queries exclude `kind = 'roadmap'` (matching Surveys) so planning entries never pollute the default ticket queue.

## CLI Coexistence and React SPA Roadmap Tab

- **CLI verbs:** `flapboard roadmap sync` pushes local roadmaps (and `--retrieve` triggers checkout-free public retrieval); `flapboard roadmap <project>` lists synced entries; `flapboard docs sync` pushes registered Markdown docs while bare `flapboard docs` (`--output json|table`, `--json`) remains Goldfish Level 2 command discovery (see [`../happy-path-onboarding-and-goldfish/cli-discovery.md`](../happy-path-onboarding-and-goldfish/cli-discovery.md)). Missing roadmap files or HTTP failures (`401`/`403`/`404`/`413`) exit non-zero without touching checkout files.
- **Web UI (React SPA):** Go HTML templates and `style.css` are retired (`RenderRoadmap` in `internal/web` hands `RoadmapData` to a JSON sink and returns `ErrHTMLRenderingRetired` without one). `/roadmap` and `/projects/:slug/roadmap` render `RoadmapPage` (`frontend/src/pages/RoadmapPage.tsx`) backed by `GET /v1/ui/roadmap[?project=<slug>]`. The page displays the project picker, copyable CLI workflow hints (`flapboard roadmap-version verify`/`publish` and per-section `flapboard roadmap sync --project <slug>` on empty sections), separate publication metadata (`PublishedAt`, `ContentHash`) and verification state (`Verification` status, timestamp, reason, and verified source link — never inferring staleness from elapsed time), synced entries with materialized ticket links, and a read-only registered docs viewer.

## What This Part Is Not

- Not a two-way repository syncer: Flapboard never writes IDs, frontmatter, or markers into repo files.
- Not an automatic issue closer: vanished keys move to `needs_info` for watcher verification rather than auto-resolving.
- Not an interactive Web editor or approval console: `RoadmapPage` is read-only; pending audience-version approvals use the host-admin route documented in [`charters-audiences-and-public-retrieval.md`](./charters-audiences-and-public-retrieval.md).

## What a Designer Can Change Here

- Tune roadmap Markdown parsing rules in `model.ParseRoadmapMarkdown` (shared automatically by CLI and hub retrieval).
- Tune the heading-rename Jaccard similarity threshold or tokenizer in `internal/hub`.
- Evolve the React `RoadmapPage` presentation over the `web.RoadmapData` view model while preserving separate publication vs. verification display.

## Current Values

Verified at `e9384a7`.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Max snapshot payload | `1 MiB` (`1024 * 1024` bytes; HTTP `413 payload_too_large` / `store.ErrSnapshotTooLarge`) | `MaxSnapshotBytes` (`internal/model`) |
| Rename Jaccard threshold | `>= 0.5` (heading-backed entries in same `roadmap_path` and `section_slug`) | `DiffRoadmapSnapshots` (`internal/hub`) |
| Ephemeral SQLite schema version | `"23"` (tables `roadmap_entries`, `project_docs`, `snapshot_state`) | `targetSchemaVersion` (`internal/index`) |
| Canonical snapshot paths & modes | `<store>/<project>/snapshots/roadmap.json`, `docs.json` (dir `0755`, file `0644`, atomic temp+rename) | `SaveRoadmapSnapshot`, `SaveDocsSnapshot` (`internal/store`) |
| Duplicate heading-key suffix | `-2`, `-3`, … with non-fatal sync warning | `AssignRoadmapRepoKeys` (`internal/model`) |
| Vanished materialized ticket status | `needs_info` with context `vanished_at` (RFC 3339 UTC) | `reconcileMaterializedRoadmapDiff` (`internal/hub`) |
| Drift wake event types | `roadmap.rename_suspected`, `roadmap.key_vanished` | `reconcileMaterializedRoadmapDiff` (`internal/hub`) |
| Default CLI roadmap / docs paths | `docs/roadmap.md` (`roadmap sync`) / `docs` excluding `docs/roadmap.md` (`docs sync`) | `cmdRoadmapSync`, `cmdDocsSync` (`internal/cli`) |
| Sync, read, & SPA routes | `POST /v1/projects/{slug}/{roadmap,docs}/sync`, `GET /v1/projects/{slug}/{roadmap,docs,docs/{path...}}`, `POST /v1/projects/{slug}/roadmap/materialize`, `GET /v1/ui/roadmap` | `Server` (`internal/server`) |

## Where the Code Lives

| Component | Package & Key Symbols |
| :--- | :--- |
| Snapshot models & shared parser | `internal/model` (`RoadmapSnapshot`, `RoadmapEntry`, `DocsSnapshot`, `DocEntry`, `ParseRoadmapMarkdown`, `AssignRoadmapRepoKeys`, `KindRoadmap`) |
| Canonical snapshot persistence | `internal/store` (`SaveRoadmapSnapshot`, `LoadRoadmapSnapshot`, `SaveDocsSnapshot`, `LoadDocsSnapshot`) |
| Ephemeral snapshot index & queue filter | `internal/index` (`UpsertRoadmapSnapshot`, `UpsertDocsSnapshot`, `GetSnapshotHash`, `ListRoadmapEntries`, `SetRoadmapEntryMaterialized`) |
| Diff, sync, & lazy materialization | `internal/hub` (`DiffRoadmapSnapshots`, `SyncRoadmap`, `SyncDocs`, `MaterializeRoadmapEntry`, `WatchRoadmapEntry`, `CommentOnRoadmapEntry`) |
| HTTP & UI view-model handlers | `internal/server` (`handleSyncRoadmap`, `handleListRoadmap`, `handleMaterializeRoadmap`, `handleWebRoadmap`), `internal/web` (`RoadmapData`, `RoadmapSection`, `RoadmapVerification`) |
| CLI & React SPA | `internal/cli` (`cmdRoadmap`, `cmdDocsSync`), `frontend/src/pages/RoadmapPage.tsx` |

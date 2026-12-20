---
title: "Ticket Dependency Graphs: Links, Resolution, and Cycles"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 356de6f
covers:
  - internal/model/model.go
  - internal/store/store.go
  - internal/store/move_graph.go
  - internal/index/index.go
  - internal/index/retarget.go
  - internal/hub/hub.go
  - internal/server/policy_api.go
  - internal/server/server.go
tags: [dependencies, resolution, cycles, declarations, store, sqlite]
summary: "Canonical depends_on and dependency_declarations frontmatter, single-resolver reference resolution, sequence reservations, two-pass SQLite indexing, net-new cycle validation, legacy loop retention, and rollback semantics."
---

# Ticket Dependency Graphs: Links, Resolution, and Cycles

**Status:** Verified 2026-12-19 against `356de6f`.

Each dependent ticket owns its canonical `depends_on` list and optional paired `dependency_declarations` in `ticket.md` frontmatter. One pure resolver and one per-dependent row builder serve hub validation, live indexing, moves, and two-pass `Rebuild`, keeping references stable across ticket moves while preventing new cycles and preserving legacy damaged links for inspection and repair.

## Canonical Data and Link Declarations

A dependent ticket's `depends_on` list is canonical; each entry is the reference string as written (for example `TILLR-4` or an older moved-from alias). Each link may carry a paired entry in `dependency_declarations` in the same `ticket.md` frontmatter:

```yaml
depends_on: [TILLR-4]
dependency_declarations:
  - target: TILLR-4        # byte-for-byte the depends_on entry it describes
    project: tillr         # dependent's project when the link was added
    principal: participant:qa-bot
    actor: participant:qa-bot
    declared_at: 2026-12-18T10:00:00Z
```

`Ticket.DependencyDeclarations` is tagged `json:"-"` so declarations never appear in ordinary ticket JSON; viewer-facing graph reads expose redacted attribution separately (see [`graph-reads-and-ticket-diagram.md`](./graph-reads-and-ticket-diagram.md#link-attribution)).

Stored attribution has two states:

| Stored attribution | Meaning |
| :--- | :--- |
| `recorded` | A declaration pairs with the `depends_on` entry, carrying `project`, `principal`, `actor`, and `declared_at`. |
| `unknown` | No declaration pairs with the entry (links written before `dependency_declarations`, by hand, or by an older daemon). |

Provenance and pairing rules:

- **Principal vs. actor:** `project` is copied from the dependent ticket's project at write time and never changes if either endpoint later moves. `principal` is derived strictly from request credentials via `principalFromRequest` (`internal/server/policy_api.go`), never from a request body or `X-Actor`. `actor` stores the effective `X-Actor` string (client-sent or server-defaulted for bound/scoped tokens) as informational context only. A hub write with an empty `principal` records no declaration, leaving the link `unknown`.
- **Exact pairing and pruning:** A declaration pairs with the `depends_on` entry whose string equals `target` byte-for-byte. If two declarations share a `target`, the first in list order pairs and the rest are orphans. Orphan declarations are ignored on read, never shown as links, and dropped on the next hub update that reaches the store (`PruneDependencyDeclarations`, with or without dependency edits). Creates and moves do not prune.
- **Atomic step-lock writes:** Adding a link that already exists after alias resolution is a no-op and keeps the original declaration. Removing a link removes its paired declaration in the same atomic `ticket.md` replacement under `MarkdownStore.mu`. Re-adding it later writes a fresh declaration. Reindex never invents, repairs, or deletes declarations or links.

## Reference Resolution and Sequence Reservations

One pure resolver (`DependencyResolver` in `internal/model`) serves hub validation, live indexing, moves, and reindex. A raw reference is normalized to a **key**:

- If the trimmed reference parses via `ParseTicketID` (any letter case for the prefix, optional `-<slug>` suffix), its key is the canonical ID (for example `tillr-4` and `TILLR-4-sse-reconnect` both key to `TILLR-4`).
- Otherwise its key is the trimmed raw string with case preserved, matching a canonical ID or alias only when byte-identical.

Resolution order for a key:

1. If the key equals a ticket's canonical ID, it resolves to that ticket.
2. Otherwise, if exactly one distinct ticket holds the key as a moved-from alias, it resolves to that ticket.
3. Otherwise it is **dangling** (zero holders) or **ambiguous** (two or more distinct alias holders, treated as dangling).

Ordinary lookups such as `flapboard show` keep their existing single-holder `ticket_aliases` behavior; dependency resolution reads each ticket's stored `aliases_json` so ambiguity is never masked.

**Sequence allocation (`nextSequenceLocked` in `internal/store`):** Allocation starts above every parseable ticket-ID directory name in the target project directory (including empty and orphan directories), then skips every number held as a moved-from alias or named in any `depends_on` across readable `ticket.md` files in all projects. In a healthy store, an ID named by an existing reference is never re-issued to a new or moved ticket, and a move writes no `depends_on` entries and therefore never adds a link.

> [!NOTE]
> The allocation reservation scan skips stat errors and unreadable or malformed `ticket.md` files. An alias or `depends_on` entry that exists only in a damaged `ticket.md` is not reserved by `nextSequenceLocked`, so sequence allocation makes no unconditional reservation promise for damaged Markdown. Checked dependency writes fail closed on statted unreadable `ticket.md` files instead (see [Store Scans](#store-scans)).

## Index Rows and Collapse Rules

The ephemeral [SQLite](https://www.sqlite.org/) index stores each ticket's raw `depends_on_json` and `dependency_declarations_json` alongside projected rows in `ticket_dependencies`:

- Columns: `ticket_id`, `depends_on_id` (resolved canonical ID, or the normalized key for a dangling/ambiguous reference), and nullable attribution columns `declared_project`, `declared_principal`, `declared_actor`, `declared_at` (`NULL` for `unknown`).
- **Set replacement, never patching:** One pure function (`ComputeDependencyLinks` in `internal/model`) computes all rows for a dependent from its raw references, declarations, and resolver:
  - Live upsert replaces the written ticket's rows and recomputes every dependent naming any of its current or prior IDs/aliases.
  - `MoveTicketAndEvent` recomputes the moved ticket and every dependent naming the old ID, the new ID, or any alias of either.
  - `Rebuild` runs in two passes: pass one loads all tickets and aliases; pass two computes every dependent's rows against the complete resolver so results are independent of file order.
- **Multi-reference collapse:** When multiple raw references on one dependent resolve to the same target (for example an old alias and current ID in hand-edited Markdown), they collapse to one row carrying the paired declaration with the earliest `declared_at` (ties go to `depends_on` list order). An unattributed reference contributes no attribution, so the row is `unknown` only when none of the collapsing references has a declaration. Removing a target removes every reference resolving to that target and its paired declaration; removing a dangling or ambiguous reference matches its normalized key.

## Cycle Validation and Legacy Loop Retention

Hub writes (`CreateTicketChecked`, `UpdateTicketChecked`, and pre-lock `planDependencies` in `internal/hub`) validate the proposed final link set:

- **Net-new reachability:** Adds apply first, then removals, to form the proposed final link set. Reachability (`HasPath(target, ticketID)`) runs only from net-new resolved targets remaining in that final set (targets not already resolved in the pre-mutation `depends_on`). A target added and removed in the same write is not rejected, and pre-existing legacy loops do not block repairs or unrelated valid edits.
- **Pre-lock resolution:** `planDependencies` resolves non-roadmap tokens through `MarkdownStore.ResolveDependencyRef` rather than the single-holder index table, so an ambiguous alias is refused as `dependency ticket "<ref>" not found` before self-link checks or roadmap materialization.
- **Error scoping (no disclosure):**
  - Self-link refusal prints `ticket <ID> cannot depend on itself` (canonical ID only, except when the dependent is an unmaterialized roadmap ticket, where `<ID>` is its qualified roadmap key `<project>:<repo key>`).
  - Cycle refusal prints `adding dependency "<target>" on <ID> would create a dependency cycle`, naming only the dependent's canonical ID and the caller-sent target string—never intermediate nodes or a different resolved canonical ID.
- **Legacy loop retention and inspection:** `ComputeDependencyLinks` retains one row for every distinct projected edge `(ticket_id, depends_on_id)`, including legacy one-edge self-loops (`depends_on_id == ticket_id`), multi-edge cycles, and dangling/ambiguous keys. `InspectDependencyGraph` (`internal/index/retarget.go`) classifies stored rows into `Dangling`, `Ambiguous`, `Stale` (non-canonical target that now resolves), and `Cyclic` (including one-edge self-loops) without mutating any data. Repairs happen through ordinary canonical updates that remove the offending `depends_on` entry.

## Store Scans

- **Resolver membership (`loadDependencyGraphLocked` in `internal/store/move_graph.go`):** Matches `LoadAll`'s ticket-membership rule by calling `os.Stat` on `<ticket dir>/ticket.md`. Missing files and `os.Stat` errors (such as broken symlinks) are skipped, so empty or orphan directories are never resolvable tickets. Each statted `ticket.md` is decoded via `readTicketMarkdown` and keyed by its decoded ID rather than directory name. The dependency scan never reads `comments/`, `request.yaml`, or `subscriptions.yaml`.
- **Unchecked vs. checked writes:** Moves, creates with no outgoing links, and updates with no dependency adds or removes never build the dependency graph and skip unreadable `ticket.md` files during reservation scans. `CreateTicketChecked`, `UpdateTicketChecked`, and `ResolveDependencyRef` build the dependency graph under `MarkdownStore.mu` and fail closed if any statted `ticket.md` fails to decode or if the store root or a project directory cannot be read, aborting before creating any directory or modifying any file.

## Rollback

- **Additive frontmatter:** Older binaries ignore `dependency_declarations` and preserve every `depends_on` link. A pre-declaration daemon that rewrites a ticket drops `dependency_declarations`, degrading only that ticket's links to `unknown` attribution without ever dropping links or misattributing them.
- **Ephemeral SQLite reset:** Opening a database whose `schema_version` differs from the binary drops and recreates ephemeral tables (including event history and idempotency records) and rebuilds `ticket_dependencies` and attribution from canonical Markdown.
- **Legacy damaged links:** Dangling, ambiguous, and looping rows remain inspectable across rebuilds and are never silently deleted.

## What This Page Does Not Cover

- Read-gate disclosure checks and Web aggregates live in [`read-gate-and-web-aggregates.md`](./read-gate-and-web-aggregates.md).
- Viewer-facing graph reads (`GET /v1/tickets/{id}/graph`), `withheld` attribution, and the ticket diagram live in [`graph-reads-and-ticket-diagram.md`](./graph-reads-and-ticket-diagram.md).
- Fulfillment classification, dependency events, attention, and lifecycle subscriptions live in [`fulfillment-events-and-subscriptions.md`](./fulfillment-events-and-subscriptions.md).

## Current Values

Verified at `e9384a7`. This table owns link-declaration fields, stored attribution labels, cycle/self refusal formats, and store file modes for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Frontmatter declaration key & JSON behavior | `dependency_declarations,omitempty` (`json:"-"`) | `Ticket.DependencyDeclarations` (`internal/model/model.go`) |
| Declaration fields | `target`, `project`, `principal`, `actor`, `declared_at` | `DependencyDeclaration` (`internal/model/model.go`) |
| Stored attribution states | `recorded`, `unknown` (`withheld` is viewer-only, never stored) | `ComputeDependencyLinks` (`internal/model/model.go`) |
| Self-link refusal format | `ticket %s cannot depend on itself` | `planDependencies`, `UpdateTicket` (`internal/hub/hub.go`) |
| Cycle refusal format | `adding dependency %q on %s would create a dependency cycle` | `CreateTicket`, `UpdateTicket` (`internal/hub/hub.go`) |
| Ambiguous/missing target refusal format | `dependency ticket %q not found` | `planDependencies` (`internal/hub/hub.go`) |
| Index table & composite primary key | `ticket_dependencies(ticket_id, depends_on_id, declared_project, declared_principal, declared_actor, declared_at)` | `internal/index/index.go` |
| Canonical file mode / store directory mode | `0o644` (atomic temp + sync + rename) / `0o755` | `internal/store/store.go` |
| Max ticket/comment body size | `256 KiB` (`262144` bytes) | `MaxBodyBytes` (`internal/model/model.go`) |

## Where the Code Lives

| Component | Package and symbols |
| :--- | :--- |
| Declarations, resolver, and row collapse | `internal/model/model.go` (`DependencyDeclaration`, `PruneDependencyDeclarations`, `DependencyResolver`, `ComputeDependencyLinks`) |
| Store graph scan and ID reservations | `internal/store/move_graph.go` (`loadDependencyGraphLocked`, `ResolveDependencyRef`), `internal/store/store.go` (`nextSequenceLocked`, `CreateTicketChecked`, `UpdateTicketChecked`) |
| Hub planning, cycle checks, and write attribution | `internal/hub/hub.go` (`planDependencies`, `CreateTicket`, `UpdateTicket`) |
| Index recomputation and damaged-graph inspection | `internal/index/index.go`, `internal/index/retarget.go` (`InspectDependencyGraph`) |

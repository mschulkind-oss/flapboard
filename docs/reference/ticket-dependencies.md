# Ticket dependencies: shipped contracts

This reference describes the dependency-link behavior that ships today. It covers how links are attributed (TG-D4), how references resolve and how rows are derived (TG-D9), how cycles are validated and legacy loops are kept (TG-D10), and what a rollback does. The design rationale lives in [ticket-dependency-graphs.md](../design/ticket-dependency-graphs.md#decision-ledger).

## Canonical data

A dependent ticket's `depends_on` list is canonical. Each entry is the reference as written, such as `TILLR-4` or an old alias.

Each link may have a paired declaration in the same ticket's `ticket.md` frontmatter, under `dependency_declarations`:

```yaml
depends_on: [TILLR-4]
dependency_declarations:
  - target: TILLR-4        # byte-for-byte the depends_on entry it describes
    project: tillr         # dependent's project when the link was added
    principal: participant:qa-bot
    actor: participant:qa-bot
    declared_at: 2026-12-18T10:00:00Z
```

Declarations are never part of ticket JSON. The stored attribution of each link is one of:

| Stored attribution | Meaning |
| :--- | :--- |
| `recorded` | A declaration pairs with the entry. It carries project, principal, actor and time. |
| `unknown` | No declaration pairs with the entry. Older or hand-written links are unknown. |

`withheld` is planned for tg-8. It is not a shipped value: no stored row or current read or CLI output carries it. tg-8 will add viewer-facing labels that filter these stored values by policy; until then, the index and the store expose only `recorded` and `unknown`.

Provenance:

- **Principal** is the authenticated principal of the write. The ticket handlers derive it with `principalFromRequest` (`internal/server/policy_api.go`): the bearer token's principal, or the authenticated human session's principal. A caller-supplied field never sets it.
- **Actor** is informational and never decides attribution. It is the effective `X-Actor` of the request: the client-sent value, or, when the caller omits it, the value the server middleware fills in (`internal/server/server.go`). Bound tokens default to their `participant:<name>`, and single-project tokens to `project:<project>/agent`. The declaration stores this effective actor, separately from the principal.
- A write with no principal records no declaration. Those links stay `unknown`.

Pairing rules:

- A declaration pairs with the entry whose string equals its `target` exactly.
- If two declarations share a `target`, the first in list order pairs. The rest are orphans.
- An orphan, or a declaration with no matching entry, is ignored on read and is never shown as a link. The next ticket update (a hub update that reaches the store, with or without dependency changes) drops it. Creates and moves do not prune.
- Reindex never invents, repairs or deletes declarations, and it never deletes links.

Writes keep declarations in step with links:

- Adding a link that already exists after alias resolution changes nothing and keeps the original declaration.
- Removing a link removes its declaration in the same write.
- Re-adding a removed link creates a new declaration with new attribution.

## Reference resolution (TG-D9)

One resolver serves hub validation, live indexing and reindex. A reference is first normalized to a **key**:

- If the trimmed reference parses as a ticket ID, its key is the canonical ID. Parsing takes an ID prefix in any letter case and an optional `-<slug>` suffix: `tillr-4` and `TILLR-4-sse-reconnect` both key to `TILLR-4`.
- If it does not parse, its key is the trimmed string, with its case unchanged. Such a key can match a canonical ID or alias only when it is already byte-identical to one, so `foo` and `FOO` are different keys.

Then the key resolves:

1. If the key equals a ticket's canonical ID, it resolves to that ticket.
2. Otherwise, if exactly one ticket holds the key as a moved-from alias, it resolves to that ticket.
3. Otherwise it is **dangling**, if no ticket holds it, or **ambiguous**, if two or more tickets hold it as an alias. An ambiguous reference is treated as dangling.

The key is also the stored `depends_on_id` of a dangling or ambiguous row, so those rows carry the canonical ID or the trimmed raw string, as above.

The index resolves aliases from each ticket's stored `aliases_json`, because the `ticket_aliases` table keeps only one holder per alias. Ordinary lookups such as `show` are unchanged.

Sequence allocation starts above every number that parses as a directory name in the target project directory, including empty and orphan directories. It then skips every number held as a moved-from alias or named in any `depends_on` across readable `ticket.md` files in all projects. In a healthy store, an ID named by an existing reference is therefore never handed to a new or moved ticket. A move writes no `depends_on` entries and never adds a link.

This guarantee is qualified for damaged Markdown. The reservation scan skips stat errors and unreadable or malformed `ticket.md` files. An alias or `depends_on` entry present only in a damaged `ticket.md` is not reserved by that scan, so a new ticket can take that number. Checked writes fail closed on such files instead (see Store scans). Sequence allocation makes no unconditional promise for damaged Markdown.

## Index rows (`ticket_dependencies`)

Schema version 21 stores, for each projected link:

- `ticket_id` and `depends_on_id`: the dependent and the resolved target, or the key of a dangling or ambiguous reference.
- `declared_project`, `declared_principal`, `declared_actor` and `declared_at`: nullable. They are `NULL` for an `unknown` link.

The index keeps each ticket's raw `depends_on_json` and `dependency_declarations_json`. It never copies declarations from existing rows. Every write path uses the same per-dependent computation:

- **Live upsert** and **`MoveTicketAndEvent`** replace the affected dependent's rows as a set. A write recomputes the written ticket and every dependent that names one of its IDs or aliases, including aliases it held before the write. A move recomputes the moved ticket and every dependent that names the old ID, the new ID, or any alias of either. It does not patch rows.
- **`Rebuild`** is two-pass. Pass one loads every ticket and alias. Pass two computes each dependent's rows against one resolver. The result does not depend on file order.

Collapse rules:

- Several references to one target produce one row. The row carries the paired declaration with the earliest `declared_at`. Ties go to the reference listed first in `depends_on`.
- A reference with no declaration adds no attribution. The row reads `unknown` only if none of its references has a declaration.

## Cycles and legacy loops (TG-D10)

Hub writes validate the proposed final link set:

- Adds apply first, then removes.
- Reachability is checked only from net-new resolved targets that remain in the final set. A target added and removed in the same write is not a cycle.
- Pre-existing legacy loops do not block repairs or unrelated valid edits.
- Self-links are refused when added. Removing a legacy self-link is supported.
- A self-link refusal is `ticket <ID> cannot depend on itself`. It names only the dependent's canonical ID and does not echo the caller's target string. One exception: when the dependent is an unmaterialized roadmap ticket, the update's self-ID is its qualified roadmap key (`<project>:<repo key>`), so the refusal names that qualified key instead of a canonical ID (`internal/hub/hub.go`, `planDependencies`).
- A cycle refusal is `adding dependency <target> on <ID> would create a dependency cycle`. It names only the dependent's canonical ID and the caller-sent target string. It never names intermediate nodes or a different resolved ID.
- Roadmap planning resolves through the same resolver, so an ambiguous alias is refused as missing.

Reindex keeps legacy loops as inspectable rows:

- A one-edge self-loop (`depends_on_id == ticket_id`) keeps its row.
- Multi-edge cycles and dangling or ambiguous targets keep rows too.
- Two references that project to the same target, including a self-loop named by both canonical ID and alias, collapse to one row.

`InspectDependencyGraph` classifies stored rows into `Dangling`, `Ambiguous`, `Stale` and `Cyclic` lists, without changing any data. `Stale` rows hold a non-canonical target that now resolves. `Cyclic` rows lie on a loop, including one-edge self-loops. Repair happens through canonical writes: a hub write that removes the offending entry from `depends_on` breaks the loop.

## Store scans

- **Resolver membership.** The TG-D9 dependency graph (`loadDependencyGraphLocked`, used by `ResolveDependencyRef` and checked writes) matches `LoadAll`'s ticket membership. A ticket directory counts only when `os.Stat` on its `ticket.md` succeeds. Missing `ticket.md` files, and any other `os.Stat` error such as a dangling or broken symlink, are skipped. Empty and orphan directories are never resolvable.
- **Keying.** Each statted `ticket.md` is decoded with `readTicketMarkdown` and keyed by its decoded ID, not by the directory name.
- **Sidecars.** The dependency scan never reads `comments/` or `request.yaml`. A malformed comment or request sidecar, in any ticket, does not fail a dependency scan. Those files stay with bundle loading in `LoadAll`.
- **Sequence allocation.** `nextSequenceLocked` counts every directory name in the target project directory that parses as a ticket ID, including empty and orphan directories. A project directory that does not exist yet contributes nothing. Reservations come from `aliases` and `depends_on` in readable `ticket.md` files across all projects. They are gathered independently of the dependency graph, and stat errors and unreadable `ticket.md` files are skipped.
- **Unchecked paths.** Moves, creates with no outgoing links, and updates with no dependency changes never build the dependency graph. They skip unreadable `ticket.md` files during reservation scans.
- **Checked writes and pre-lock resolution.** `CreateTicketChecked` (creates with outgoing links), `UpdateTicketChecked` (updates with dependency adds or removes), and `ResolveDependencyRef` (called by planning before the lock) build the graph under the store mutex. They fail closed only when a statted `ticket.md` cannot be read or decoded, or when the store root or a project directory cannot be read. Missing files, `os.Stat` errors such as broken symlinks, and malformed sidecars do not fail closed. A refused or failed checked write aborts before it creates any project or ticket directory or modifies any file.

## Rollback

- **Index.** The index is ephemeral. Opening a database whose `schema_version` differs from the binary's drops and recreates its ephemeral tables. That includes event history and idempotency records, which are not rebuilt from Markdown. Canonical `ticket.md` files and comments survive, and the dependency rows and attribution are recomputed from them. A v20 binary opening a v21 index therefore resets the index and rebuilds from Markdown. Rolling forward again repeats the same reset.
- **Legacy rows.** Preservation of dangling, ambiguous and looping rows applies to v21 rebuilds. A pre-tg-7 index has no attribution columns and is reset on open, so it is not preserved row for row.
- **Declarations.** `dependency_declarations` is an additive key. Older binaries ignore it and keep every link.
- **Pre-tg-7 rewrites.** A daemon older than tg-7 that rewrites a ticket drops its declaration list. That ticket's links fall back to `unknown` attribution. Links are never dropped and never attributed to the wrong declarer.
- **Legacy data.** Dangling, ambiguous and looping links from older data are preserved and reported by inspection, not deleted.

# Ticket dependencies: shipped contracts

This reference describes the dependency-link behavior that ships today. It covers how links are attributed (TG-D4), how references resolve and how rows are derived (TG-D9), how cycles are validated and legacy loops are kept (TG-D10), the policy-filtered graph read and the `graph` command (TG-D11), lifecycle subscriptions and their attention and event contract (TG-D12), and what a rollback does. The design rationale lives in [ticket-dependency-graphs.md](../design/ticket-dependency-graphs.md#decision-ledger).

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

Stored attribution is only `recorded` or `unknown`. Viewer-facing graph reads (TG-D11, below) add a third label, `withheld`, when policy hides a recorded declaration from the viewer. `withheld` is never stored.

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

Schema version 22 stores, for each projected link:

- `ticket_id` and `depends_on_id`: the dependent and the resolved target, or the key of a dangling or ambiguous reference.
- `declared_project`, `declared_principal`, `declared_actor` and `declared_at`: nullable. They are `NULL` for an `unknown` link.

The index keeps each ticket's raw `depends_on_json` and `dependency_declarations_json`. It never copies declarations from existing rows. Every write path uses the same per-dependent computation:

- **Live upsert** and **`MoveTicketAndEvent`** replace the affected dependent's rows as a set. A write recomputes the written ticket and every dependent that names one of its IDs or aliases, including aliases it held before the write. A move recomputes the moved ticket and every dependent that names the old ID, the new ID, or any alias of either. It does not patch rows.
- **`Rebuild`** is two-pass. Pass one loads every ticket and alias. Pass two computes each dependent's rows against one resolver. The result does not depend on file order.

Collapse rules:

- Several references to one target produce one row. The row carries the paired declaration with the earliest `declared_at`. Ties go to the reference listed first in `depends_on`.
- A reference with no declaration adds no attribution. The row reads `unknown` only if none of its references has a declaration.

## Graph reads (TG-D11)

`GET /v1/tickets/{id}/graph` returns one ticket's policy-filtered dependency neighborhood. `flapboard graph <id>` is its client. The CLI sends `direction`, `limit` and `cursor` as query parameters, with the defaults `both` and `100`, and adds no other fields.

Query parameters:

- `direction`: `both` (default), `upstream` (prerequisites) or `downstream` (dependents). Any other value is `invalid_direction` (400).
- `limit`: direct neighbors per page, 1 to 100 (default 100). Any other value is `invalid_limit` (400). The CLI refuses it before sending a request.
- `cursor`: a canonical ticket ID from a previous page. Only neighbors that sort after it are returned. A malformed cursor is `invalid_cursor` (400).

Response (the JSON that `flapboard graph --json` prints, re-indented):

- `root_id`, `scope` (always `visible_only`), `complete`, `incomplete_reasons`, `upstream_scan_complete`.
- `nodes`: each has `id`, `display_id`, `project`, `title`, `kind`, `status`, `fulfillment`, `upstream_count`, `downstream_count`, `upstream_expanded`, `downstream_expanded`, and `is_root` (present on the root only). `request` is present only when the viewer can read the ticket's human request; it is redacted by the same policy gate as `GET /v1/tickets/{id}`, so a hidden or unreadable request is omitted entirely.
- `edges`: each `{from, to, attribution}`. `from` is the prerequisite and `to` the dependent. `attribution.state` is `recorded`, `unknown` or `withheld`. Only `recorded` carries `project`, `principal`, `actor` and `declared_at`.
- `declined_prerequisites`: visible prerequisites whose fulfillment is `declined`, each with a `depth`. The list is not limited to the current page: it covers every declined prerequisite the upstream walk admits, so a declined prerequisite that is transitively upstream of a neighbor on another page can appear here.
  - `depth` is the shortest visible hop count from the root (BFS). Hidden tickets are not traversed, so a path through a hidden ticket does not count.
  - The walk never continues through a `fulfilled` prerequisite: such a prerequisite is admitted as a node but not expanded, so declined or damaged tickets behind it are not reported.
- `issues`: visible damaged-graph facts, `cycle` or `dangling_reference`, each with `from` and `to`.
- `pagination`: `direction`, `limit`, `has_more` and `next_cursor`. `next_cursor` is set only when `has_more` is true.

Only visible tickets appear. A hidden neighbor is skipped silently: it is not counted, not listed, and not reported in an issue or incomplete reason.

Attribution (`attribution.state`):

| State | When the viewer sees it |
| :--- | :--- |
| `recorded` | The link has a declaration and the viewer passes every check in `readGate.redactGraphAttribution` (`internal/server/policy_api.go`): `project` is checked as a project reference, and `principal` and `actor` are each checked as an actor reference. |
| `unknown` | The link has no declaration. This is the same for every viewer. |
| `withheld` | The link has a declaration, but the viewer fails one of the three checks above. The whole declaration is withheld: no field of it is returned, not even the ones the viewer could read. |

`withheld` is a viewer-facing label only. It is never stored (see Canonical data).

Completeness:

- `complete` is `true` only when `incomplete_reasons` is empty.
- `incomplete_reasons` lists the sorted, de-duplicated reasons that make the response partial:
  - `paginated`: some visible neighbor was omitted before or after the current page. That is the case when `has_more` is true (neighbors follow the page), or when a cursor was given and some visible neighbor sorts at or before it (neighbors precede the page). `paginated` does not show that earlier pages were delivered to the client: the cursor is any syntactically valid canonical ticket ID, and the server does not check it against an earlier response.
  - `collapsed_neighbors`: a node in the response has neighbors in a requested direction that are not expanded.
  - `traversal_limit`: the upstream walk stopped at one of its bounds (500 upstream nodes, depth 32, or 5000 scanned dependency rows). Upstream results are partial.
  - `cycle` or `dangling_reference`: a visible damaged-graph fact was found. The kind is the reason and the matching entry is in `issues`.
- `upstream_scan_complete` is `false` exactly when `traversal_limit` is reported. Since `traversal_limit` is itself a reason, that case always has `complete` `false`.
- A page can be incomplete with `has_more` `false`. Continuation can end while the response is still partial: `collapsed_neighbors`, `traversal_limit`, and a non-empty `issues` each keep `complete` `false` on the last page.
- A continuation page with no visible neighbor at or before its cursor does not carry `paginated`, and can be `complete`. That statement covers only the visible neighbors in that response. Reaching `has_more` `false` does not establish graph completeness, because the cursor is not verified and the other reasons (`collapsed_neighbors`, `traversal_limit`, `cycle`, `dangling_reference`) are reported separately.

The text output of `flapboard graph` prints the root, `Scope: visible_only`, `Complete: yes` or `Complete: no (<reasons>)`, a line `Upstream scan: limited` when `upstream_scan_complete` is `false`, the nodes, the edges with their attribution labels, declined prerequisites, issues, and, when `has_more` is `true`, a `More neighbors:` line with the copyable `flapboard graph <root> --direction <d> --limit <n> --cursor <next>` command.

Version skew: a plain `404` with no error code from the graph route means the hub predates TG-D11. The CLI reports `GET /v1/tickets/<id>/graph returned 404 (client/server version skew): upgrade the flapboard hub server ...`. It does not fall back to `watchers`, `depends_on` or the ticket route. An error body with an error code is returned unchanged.

## Ticket page diagram (TG-10)

`GET /tickets/{id}` embeds a dependency diagram built from the same policy-filtered `buildTicketGraph` read as `GET /v1/tickets/{id}/graph`, with `direction=both`. Each project group expands and collapses (`<details>`), and that one structure is also the accessible linked list, so the diagram and list cannot disagree. Rows show ticket, owner project, actual status, fulfillment, and `Attribution:` (`recorded` with the readable actor and project, `unknown`, or `withheld`). Active (`in_progress`), declined, and human-request rows carry text flags, not only color.

- Each ticket appears once on the page: a shared or declined ticket is listed in its project group and not repeated under `Declined paths`. A legacy cycle is flagged `ALSO A DEPENDENT` on that one entry.
- `Show links` expands one level of a direct link in place (`?graph_expand=<canonical ID>`). The selected ticket stays marked `SELECTED`. A hidden or non-adjacent `graph_expand` is reported without echoing its ID.
- Continue a paginated graph with `?graph_cursor=<canonical ID>` (the `next_cursor` of the previous page). A malformed cursor falls back to the first page.
- A failed graph read renders a stale notice and a refresh link, never an empty plan; the ticket context stays visible.
- A partial read says `Partial view`; a complete empty read says `No visible prerequisites or dependents`.

## Fulfillment (TG-D12)

Every ticket has one of five fulfillment states, derived from its status and, for a `resolved` human request, its `latest_outcome`:

| Status | Fulfillment |
| :--- | :--- |
| `resolved` with a fulfilling outcome, or a `resolved` ticket with no request | `fulfilled` |
| `resolved` whose request is not fulfilled (a decision not `answered`, or an approval not `granted`) | `unconfirmed` |
| `wontfix`, `dismissed` | `declined` |
| `closed`, `upstreamed` | `unconfirmed` |
| `open`, `triaged`, `in_progress`, `needs_info`, `paused` | `outstanding` |
| any other status | `unknown` |

Only `fulfilled` satisfies a prerequisite. Dependency events and the graph's `declined_prerequisites` use this classifier, not the terminal-status check.

## Dependency events and attention (TG-D12)

When a ticket's fulfillment changes, the hub notifies its direct, non-terminal dependents. The notification never changes a dependent's status or its dependency rows. Terminal dependents (by their project's board type) are skipped.

| Blocker change | Event for each direct dependent |
| :--- | :--- |
| to `fulfilled` (from any other state) | `ticket.all_dependencies_resolved` when every direct prerequisite of that dependent is `fulfilled`, else `ticket.dependency_resolved` |
| to `declined` (from any other state) | `ticket.dependency_declined` |
| from `fulfilled` to `outstanding`, `unconfirmed` or `unknown` | `ticket.dependency_unfulfilled` |

A change between two non-fulfilled, non-declined states (for example `declined` to `outstanding`) emits nothing.

Payload keys, shared by all four events: `blocker_id`, `blocker_display_id`, `blocker_status`, `all_resolved`, `fulfillment`, `previous_fulfillment`. The `all_resolved` value is `true` only for `ticket.all_dependencies_resolved`. Only the two resolution events, `ticket.dependency_resolved` and `ticket.all_dependencies_resolved`, also store an internal `unfulfilled_blockers` snapshot. It lists the direct prerequisites of that dependent whose ticket could not be loaded or whose fulfillment was not `fulfilled` when the event was produced, deduplicated, and is explicitly `[]` when none remain. If reading the dependent's dependency edges fails, the producer skips the resolution event for that dependent. `ticket.dependency_declined` and `ticket.dependency_unfulfilled` never carry the snapshot and always have `all_resolved: false`. The server removes `unfulfilled_blockers` before delivery for every event type and never sends it (see Visibility).

Status changes carry lifecycle data. `ticket.status_changed` has `transitions`, `fulfillment`, `previous_fulfillment`, and, when subscribers exist, `lifecycle_subscribers` (the subscribing project slugs at event time).

Attention reasons for a dependent, evaluated from the visible blocker rows only:

- `dependency_declined` (highest precedence among dependency reasons),
- `all_dependencies_resolved` and `dependency_resolved`,
- `dependency_unfulfilled`, from a `ticket.dependency_unfulfilled` event after the watermark.

Hidden blockers are excluded before any of these is computed, so a hidden sibling never makes a dependent look complete or incomplete.

Lifecycle attention (`lifecycle_transition`) is only an exact event-time catch-up. It is emitted for a project `p` when a non-self `ticket.status_changed` event after `p`'s watermark meets all three conditions:

- it was not authored by `p`;
- it lists `p` in its `lifecycle_subscribers`;
- it still matches `p`'s current subscription through the transitions it fired. Unsubscribing or narrowing a subscription clears the interest. Title, body and label edits never count as transitions.

Visibility:

- A dependency event is delivered only when `blocker_id` is present and readable by the viewer. Otherwise it is suppressed, so no hidden prerequisite is revealed through an event.
- `lifecycle_subscribers` on `ticket.status_changed` is filtered per viewer before delivery: project slugs the viewer cannot read are stripped, so undiscoverable subscriber projects are not revealed. Live delivery and replay both apply this projection, and both recheck the ticket's readability against the viewer's current scope.
- On the wire, `ticket.dependency_resolved` and `ticket.all_dependencies_resolved` are projected over the viewer-readable entries of `unfulfilled_blockers`. If no readable entry is unfulfilled the event is `ticket.all_dependencies_resolved` with `all_resolved: true`; otherwise it is `ticket.dependency_resolved` with `all_resolved: false`. The snapshot is removed before delivery.
- Every projected dependency event has `scope: "visible_only"`.
- The legacy normalization applies to both resolution event types, `ticket.dependency_resolved` and `ticket.all_dependencies_resolved`, whenever the stored event has no usable `unfulfilled_blockers` snapshot (written before the snapshot existed). Such an event is delivered as `ticket.dependency_resolved` with `all_resolved` omitted and `snapshot_unavailable: true`, even when the original type was `ticket.all_dependencies_resolved`. The viewer must refresh completeness from `GET /v1/tickets/{id}/graph`. `ticket.dependency_declined` and `ticket.dependency_unfulfilled` keep their own types and are never renamed.
- Filtering by `?type=` is applied after projection, so asking for one of the two resolution types never reveals the other's hidden state.

## Lifecycle subscriptions (TG-D12)

A project can subscribe to one ticket's lifecycle transitions. The subscription is stored only in the ticket's `subscriptions.yaml` sidecar, beside `ticket.md`, sorted by project. It never touches `ticket.md`, `depends_on`, or the project's topics. The sidecar is removed when its last entry goes, and a move renames the whole ticket directory, so the sidecar moves with it.

Routes, all under `/v1/tickets/{id}/subscriptions`:

- `GET` returns `{ticket_id, subscriptions}`, sorted by project. It omits any subscription whose subscriber project the viewer cannot discover, so hidden subscriber projects are not counted or listed. Each returned entry has `project`, `transitions`, `subscriber` (blank when the viewer cannot read it), `created_at` and `updated_at`.
- `PUT` with JSON `{project, transitions}` creates or replaces the project's subscription and returns `{ticket_id, subscription}`. It never creates a dependency.
- `DELETE` removes one project's subscription. It takes the project as `?project=` or as a JSON body, and returns `{ticket_id, project, removed}`. `removed` is `false` when there was no subscription.

The subscribing project is the request's `project`. If it is blank, the server uses the request scope, then the actor's project, and returns the resolved project in its response. The server refuses the inbox as a subscriber with `invalid_project` (400).

Transitions are `started`, `paused`, `declined`, `fulfilled`, `reopened`, `closed`, or `all`. Aliases such as `start` or `fulfill` are accepted. An unknown transition is `invalid_transitions` (400). `all` matches any status change. Each named transition fires only when the status enters its category from outside it. The categories map to the status change as follows (`model.ClassifyLifecycleTransitions`):

- `started`: the status becomes `in_progress` from any other status.
- `paused`: the status becomes `paused` from any other status.
- `declined`: the status fulfillment becomes `declined` (`wontfix` or `dismissed`) from a different fulfillment.
- `fulfilled`: the status fulfillment becomes `fulfilled` from a different fulfillment (for example `resolved` with a confirmed request outcome).
- `reopened`: the status leaves a terminal status for a non-terminal one.
- `closed`: the status becomes `closed` or `upstreamed` from a status other than `closed` and `upstreamed`. Moving between those two does not fire it.

Policy: management uses the `ticket:subscribe` action. Its aliases `subscribe` and `lifecycle:subscribe` normalize to it. The reporter and maintainer roles are granted it on their own project, and an explicit deny or human-approval rule can override it. Reading the ticket also requires read access to it.

CLI:

- `flapboard subscribe <id> --on <t1,t2|all> [--project <slug>] [--json]` sends `PUT`. `--on` is required; its absence is refused before any request.
- `flapboard subscribe <id> --list [--json]` sends `GET`.
- `flapboard subscribe <id> --remove [--project <slug>] [--json]` sends `DELETE`. `flapboard unsubscribe <id> [--project <slug>] [--json]` is the same `DELETE`.
- `--project` defaults to `FLAPBOARD_PROJECT`, then to the actor's project. The text confirmation names the project the server returned, which can differ when the server defaults it from scope.
- A plain `404` with no error code is reported as version skew, naming the route. The CLI never falls back to `watchers`, `depends_on` or the ticket route.

Catch-up and recovery:

- While the ephemeral event log is intact, the attention catch-up for a project (`flapboard watch --for <project>`) reports `lifecycle_transition` and dependency items from events after the watermark, using each event's recorded eligibility.
- The event log is ephemeral. Opening an index whose schema version differs from the binary's drops and recreates its tables, including the event log. An empty index is then rebuilt from Markdown and sidecars, so subscriptions survive, but historical transitions are not reconstructed from ticket state.
- A rebuild assigns a new index epoch. An event stream that reconnects against a stale epoch receives `resync_required`. Clients must then refresh current state with `GET /v1/tickets/{id}/graph` or `GET /v1/tickets/{id}`. State-derived dependency attention still evaluates from canonical blocker states.

Rollback:

- An older binary ignores `subscriptions.yaml` and never shows, delivers or rewrites a subscription, so a rollback loses no subscriptions.
- The SQLite table `ticket_lifecycle_subscriptions` is schema version 22. It is ephemeral and rebuilt from the sidecars whenever the index is rebuilt.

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

- **Index.** The index is ephemeral. Opening a database whose `schema_version` differs from the binary's drops and recreates its ephemeral tables. That includes event history and idempotency records, which are not rebuilt from Markdown. Canonical `ticket.md` files and comments survive, and the dependency rows and attribution are recomputed from them. A v21 binary opening a v22 index therefore resets the index and rebuilds from Markdown. Rolling forward again repeats the same reset.
- **Legacy rows.** Preservation of dangling, ambiguous and looping rows applies to v21 and later rebuilds. A pre-tg-7 index has no attribution columns and is reset on open, so it is not preserved row for row.
- **Declarations.** `dependency_declarations` is an additive key. Older binaries ignore it and keep every link.
- **Pre-tg-7 rewrites.** A daemon older than tg-7 that rewrites a ticket drops its declaration list. That ticket's links fall back to `unknown` attribution. Links are never dropped and never attributed to the wrong declarer.
- **Legacy data.** Dangling, ambiguous and looping links from older data are preserved and reported by inspection, not deleted.

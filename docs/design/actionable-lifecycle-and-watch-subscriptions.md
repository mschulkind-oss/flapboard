---
title: Actionable Lifecycle Stages and Per-Ticket Watch Subscriptions
status: accepted
stage: DECIDED
created: 2026-12-21
updated: 2026-12-21
next: Implement lifecycle actionable_for metadata, additive watcher_rules subscriptions, watched_closed attention reason, and actionable-by-default flapboard watch --for filtering.
---

# Actionable Lifecycle Stages and Per-Ticket Watch Subscriptions

## Problem

Today every ticket status transition (`open -> triaged`, `triaged -> in_progress`, `in_progress -> paused`) and metadata edit emits a watch event to every actor in `watchers` (which always includes the filing project). In multi-repo agent fleets this causes roughly 10x more session wakes than actionable events:

1. Owning agents flip `open -> triaged` to clear `incoming_open` from their `attention` queue.
2. `flapboard watch --for <filer>` immediately wakes the filing agent's session just to report `"triaged"`, transmitting no actionable work.
3. At the same time, richer states (`triaged`, `in_progress`, `paused`) remain useful to humans scanning the Web UI board as "signs of life" — especially as Flapboard tickets bridge into `tillr` queues.

We need zero-config quiet defaults that require no complicated policy files and no flags for agents to remember, while never dropping real comments and still letting an agent subscribe to extra state transitions on a specific ticket when it cares.

## Settled Decisions

### D-AL1 — Lifecycle stages declare `actionable_for` roles

Every status in a board lifecycle (`internal/model` `BoardType` status definitions in `builtinBoardTypes`) declares an `actionable_for` set of roles drawn from `owner | filer | human` (or empty `[]` for purely informational or unowned stages):

#### `managed` board type (default)

| Status | `actionable_for` | Default wake target on transition |
| :--- | :--- | :--- |
| `open` | `[owner]` | Owning project (`incoming_open`) |
| `triaged` | `[]` | None (human / orchestrator sign of life) |
| `in_progress` | `[]` | None (human / orchestrator sign of life) |
| `paused` | `[]` | None |
| `needs_info` | `[filer]` | Filing project (`needs_info_waiting`) |
| `resolved`, `wontfix`, `closed` | `[filer]` | Filing project and existing watchers (`watched_closed`) |
| *(future human-gated stages)* | `[human]` | Human "Needs You" surfaces, not agents |

#### `external` board type (aliases `siding`, `sidings`)

| Status | `actionable_for` | Default wake target on transition |
| :--- | :--- | :--- |
| `open` | `[]` | None (unowned external/siding shelf; no local owning agent to wake on status transitions) |
| `upstreamed`, `resolved`, `dismissed` | `[filer]` | Filing project and existing watchers (`watched_closed`) |

*Designer decision (2026-12-21, overturnable by the owner):* `external` `open` is `[]` rather than `[owner]` because external/siding boards represent unowned feedback shelves ([`board-types-and-external-feedback.md`](./board-types-and-external-feedback.md)) with no local owning agent responsible for triage; an explicitly claimed `watch --for <slug>` still receives `ticket.created` under `D-AL3` rule 1 and comments under `D-AL2`. `external` terminal statuses (`upstreamed`, `resolved`, `dismissed`) map to `[filer]` rather than `[]` because external boards have no noisy intermediate stages, `Hub.UpstreamTicket` already publishes `ticket.status_changed` to `upstreamed` for ticket watchers, `isTerminalAttentionStatus` in `internal/index/index.go` already treats all five built-in terminal statuses uniformly, and making `resolved` silently differ across board types would drop terminal outcomes for filing agents unless they remembered `--watch-on`. Unknown board types, unknown statuses, and statuses belonging to a different board type (such as `ActionableFor("external", "triaged")` or `ActionableFor("managed", "upstreamed")`) return no roles.

Future customizable lifecycles (per board type or ticket kind) inherit the same `actionable_for` field on each stage definition.

### D-AL2 — All comments continue to wake watchers by default

To prevent false negatives on important discussion, **every `comment.created` event on a watched ticket continues to wake watchers by default** (Jira-style: filing or commenting makes you a watcher and delivers all subsequent comments, excluding your own actor via `--exclude-actor`). We do not suppress third-party peer comments by default.

### D-AL3 — Unify `flapboard watch --for <slug>` default with actionable events

By default, `flapboard watch --for <slug>` delivers an event only when at least one of the following holds:

1. **Ticket creation (`ticket.created`):** `<slug>` is the owning project (or an explicitly targeted/surveyed project).
2. **Comments (`comment.created`):** `<slug>` is the owning project, a watcher, or explicitly mentioned/targeted.
3. **Actionable status transition (`ticket.status_changed`):** the destination status's `actionable_for` includes a role held by `<slug>` on that ticket (`owner` when `ticket.Project == slug`; `filer` when `ticket.Reporter` belongs to `slug`, or `slug` is in `watchers` for built-in terminal states whose `actionable_for` includes `filer` — managed `resolved | wontfix | closed` and external `upstreamed | resolved | dismissed`).
4. **Per-ticket subscription match (`D-AL4`):** `<slug>` opted into that status or event type on this ticket via `watcher_rules`.
5. **Non-ticket opt-in streams:** explicit `--type` filters (e.g. `branch.updated`, `tag.created`, `release.published`) continue to work unchanged.

Metadata-only `ticket.updated` edits (priority, labels, watchers) and informational status hops (`open -> triaged`, `triaged -> in_progress`, `in_progress -> paused`) do **not** wake `<slug>` by default unless matched by `D-AL4` or `--all-events`.

Add `--all-events` (and HTTP query param `all_events=true`) to `flapboard watch` for callers that explicitly want the unfiltered firehose.

Add a new attention reason **`watched_closed`** in `internal/index` so when a watched/filed ticket transitions to a terminal status whose `actionable_for` includes `filer` (managed `resolved`, `wontfix`, `closed`; external `upstreamed`, `resolved`, `dismissed`), `flapboard attention --for <slug>` surfaces it and `flapboard ack` clears it — keeping `watch --for` and `attention --for` aligned as one source of truth.

*Designer decision (2026-12-21, overturnable by the owner):* To keep `watched_closed` stable across later metadata edits and `flapboard reindex`, record an optional canonical terminal-transition timestamp (for example `terminal_changed_at`, `omitempty`) in `ticket.md` frontmatter, written only on an actual transition into a terminal status and preserved across priority, label, watcher, comment, or acknowledgement rewrites; legacy terminal tickets lacking the field do not produce synthetic historical wakes. Keep the existing `--actionable` flag on `flapboard watch` as a backwards-compatible spelling: in project-duty mode (`--for`, including inferred duty scope) the server-side actionable default applies with no second client-side filter (`--all-events` wins if both are passed), while non-duty scopes retain the existing `watchEventActionable` client-side filter in `internal/cli/cli.go`.

### D-AL4 — Per-ticket `watcher_rules` subscriptions (additive YAML)

Agents should not be forced to choose between the global firehose (`--all-events`) and the prescribed lifecycle defaults. Allow per-ticket opt-in subscriptions stored additively in `ticket.md` frontmatter alongside existing `watchers:`:

```yaml
watchers:
  - project:flapboard/agent
watcher_rules:
  project:flapboard/agent:
    states: [in_progress, paused]
    metadata: false
```

- **Safe client/server compatibility and bridge rollout:** `watchers:` remains a flat `[]string`, and both `watcher_rules` and the terminal-transition timestamp are strictly optional (`omitempty`) so older binaries read tickets without error. *Designer decision (2026-12-21, overturnable by the owner):* Because `parseTicketMarkdown` and `marshalTicketMarkdown` in `internal/store/store.go` currently unmarshal and marshal via the typed `model.Ticket` struct, pre-bridge writers drop unknown YAML frontmatter keys on rewrite. Roll this out across a two-stage bridge: first release and deploy a bridge binary whose ticket Markdown writer preserves unknown frontmatter keys across ordinary ticket rewrites without emitting `watcher_rules`, the terminal-transition timestamp, or the new flags; only enable feature binaries to emit those fields after every permitted store writer is bridge-or-newer, and stop any rollback at the bridge release while either field is present.
- **CLI & HTTP surface:**
  - `flapboard file ... --watch-on <state>[,<state>...]` (repeatable or comma-separated)
  - `flapboard update <ID> --watch-on <state>...` / `--unwatch-on <state>...`
  - `PATCH /v1/tickets/{id}` accepts additive `watch_on` / `unwatch_on` fields scoped to the calling actor (or explicit watcher).
- **Reindex safety:** `watcher_rules` lives in canonical `ticket.md` frontmatter and is indexed into SQLite during `flapboard reindex`.

## Acceptance Criteria

1. `internal/model` defines `ActionableFor(boardType, status)` returning the settled roles (`owner`, `filer`, `human`, or empty) with unit tests covering every built-in `managed` and `external` (and `siding`/`sidings` alias) status.
2. `flapboard watch --for <filer>` does **not** wake when the owning project moves a ticket `open -> triaged` or `triaged -> in_progress` or changes priority/labels, unless `--all-events` is passed or `<filer>` subscribed via `watcher_rules`.
3. `flapboard watch --for <filer>` **does** wake on `needs_info`, terminal closures (`resolved`, `wontfix`, `closed` on `managed` boards; `upstreamed`, `resolved`, `dismissed` on `external` boards), and **every** `comment.created` from another actor.
4. `flapboard attention --for <filer>` surfaces `watched_closed` when a watched/filed ticket reaches a terminal status, and `flapboard ack` clears it.
5. Per-ticket `--watch-on in_progress` persists in `ticket.md` `watcher_rules`, survives `flapboard reindex`, and causes `flapboard watch --for <actor>` to wake on `triaged -> in_progress` for that ticket only while keeping other tickets quiet.
6. Backwards compatibility: existing `ticket.md` files without `watcher_rules` and older clients that do not send `all_events` or `watch_on` continue to work without error; bridge-or-newer store writers preserve unknown frontmatter keys (`watcher_rules` and the terminal-transition timestamp) across ordinary ticket rewrites, and feature activation requires every permitted store writer to be bridge-or-newer before emitting either field.

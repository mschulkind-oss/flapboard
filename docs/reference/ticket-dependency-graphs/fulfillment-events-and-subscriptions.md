---
title: "Ticket Dependency Graphs: Fulfillment, Events, and Lifecycle Subscriptions"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 356de6f
covers:
  - internal/model/model.go
  - internal/policy/policy.go
  - internal/store/store.go
  - internal/index/index.go
  - internal/hub/hub.go
  - internal/hub/roadmap.go
  - internal/server/policy_api.go
  - internal/server/subscription_api.go
  - internal/server/server.go
  - internal/cli/cli.go
tags: [dependencies, fulfillment, events, attention, subscriptions, sse]
summary: "Five-state prerequisite fulfillment classification, blocker-filtered dependency events and attention, canonical subscriptions.yaml lifecycle subscriptions, ticket:subscribe policy, and watch catch-up recovery."
---

# Ticket Dependency Graphs: Fulfillment, Events, and Lifecycle Subscriptions

**Status:** Verified 2026-12-19 against `356de6f`.

Prerequisite notifications track outcome fulfillment rather than generic terminal status. When a prerequisite's fulfillment changes, Flapboard notifies direct non-terminal dependents without modifying their status, projects per-viewer completeness so hidden siblings are never disclosed, and lets any adopted non-`inbox` project subscribe to specific lifecycle transitions on a readable ticket without creating a dependency.

## Five-State Fulfillment Classifier

Every ticket has one of five fulfillment states (`internal/model/model.go`), derived purely from its status and—for a `resolved` human request—its derived `latest_outcome` (`RequestFulfilled`):

| Status and request state | Fulfillment |
| :--- | :--- |
| `resolved` with a fulfilling outcome (`answered` for decision, `granted` for approval), or `resolved` with no request | `fulfilled` |
| `resolved` whose request is not fulfilled (for example resolved under an older daemon without a fulfilling response) | `unconfirmed` |
| `wontfix`, `dismissed` | `declined` |
| `closed`, `upstreamed` | `unconfirmed` |
| `open`, `triaged`, `in_progress`, `needs_info`, `paused` | `outstanding` |
| Any other status, or missing/dangling/ambiguous reference | `unknown` |

Only `fulfilled` satisfies a prerequisite. Dependency events, attention evaluation, and upstream `declined_prerequisites` all use this classifier rather than terminal-status checks.

## Direct-Dependent Fulfillment Events and Visibility Projection

When a non-draft ticket's status changes (`oldStatus != newStatus`) across any hub status-mutation path—`Hub.UpdateTicket`, `reconcileMaterializedRoadmapDiff` (updates and vanished-key removals in `internal/hub/roadmap.go`), `DeclineQuarantinedTicket` / `DeclineBuildTicket` via `transitionLifecycle`, or `UpstreamTicket`—the hub notifies each direct, non-terminal dependent from collapsed `ticket_dependencies` rows (skipping terminal dependents by board type and never duplicating notices across aliases or diamond paths):

| Prerequisite fulfillment change | Event emitted for each direct dependent |
| :--- | :--- |
| Non-`fulfilled` -> `fulfilled` | `ticket.all_dependencies_resolved` when every direct prerequisite resolves to a `fulfilled` ticket, else `ticket.dependency_resolved` |
| Non-`declined` -> `declined` | `ticket.dependency_declined` (never a resolution event) |
| `fulfilled` -> `outstanding`, `unconfirmed`, or `unknown` | `ticket.dependency_unfulfilled` |
| Between two non-`fulfilled`, non-`declined` states (such as `open -> closed` or `declined -> outstanding`) | No dependency event |

Payload and snapshot contract:

- **Shared payload keys:** `blocker_id`, `blocker_display_id`, `blocker_status`, `all_resolved`, `fulfillment`, and `previous_fulfillment`. `all_resolved` is `true` only on `ticket.all_dependencies_resolved`.
- **Internal `unfulfilled_blockers` snapshot:** Stored only on `ticket.dependency_resolved` and `ticket.all_dependencies_resolved` as an explicit non-nil deduplicated slice of direct prerequisite targets that could not load or were not `fulfilled` when the event was produced (explicitly `[]` when zero remain). If reading the dependent's dependency rows fails, the hub skips the resolution event for that dependent. `ticket.dependency_declined` and `ticket.dependency_unfulfilled` never carry the snapshot and always carry `all_resolved: false`.
- **Per-viewer delivery and replay projection (`internal/server/policy_api.go`):**
  - `Server.eventReadable` suppresses all four `ticket.dependency_*` events unless `blocker_id` is non-empty and readable by the viewer (`idReadable(blockerID)`).
  - Before writing to the wire, `readGate` strips `unfulfilled_blockers` on every event type and sets `scope: "visible_only"`.
  - For `ticket.dependency_resolved` and `ticket.all_dependencies_resolved` carrying an explicit `unfulfilled_blockers` slice, `readGate` filters the slice through `refReadable(refTicket, id)` and sets `ev.Type` and `all_resolved` solely from whether zero readable entries remain. A hidden unfulfilled sibling therefore cannot flip a viewer's event type and leak its existence.
  - For legacy pre-snapshot resolution events lacking a usable `unfulfilled_blockers` slice (including stored `ticket.all_dependencies_resolved`), `readGate` normalizes the event to `ticket.dependency_resolved`, omits `all_resolved`, and attaches `snapshot_unavailable: true` so the client refreshes completeness from `GET /v1/tickets/{id}/graph`. `ticket.dependency_declined` and `ticket.dependency_unfulfilled` are never renamed.
  - `GET /v1/events` expands `?type=` queries naming either resolution event and re-applies the caller's `?type=` filter **after** per-viewer projection so type filtering cannot probe hidden siblings.

## Blocker-Filtered Attention

`handleAttention` (`internal/server/server.go`) passes `gate.idReadable` into `Index.ListAttentionWithBlockerFilter` (`internal/index/index.go`) so hidden prerequisite rows and `ticket.dependency_unfulfilled` events naming an unreadable `blocker_id` are excluded before dependency attention evaluates.

Visible dependency reasons evaluate in this precedence order:

1. `dependency_declined`
2. `all_dependencies_resolved` or `dependency_resolved`
3. `dependency_unfulfilled` (event-backed from `ticket.dependency_unfulfilled` after the project's watermark)

## Lifecycle Subscriptions

An adopted non-`inbox` project can subscribe to lifecycle transitions of any readable ticket without creating a dependency or editing `ticket.md`, `depends_on`, `watchers`, or `project.yaml` topics.

### Canonical Sidecar and Ephemeral Table

Subscriptions live in an atomic write-replace sidecar `<ticket dir>/subscriptions.yaml` sorted by project slug (removed when its last entry is deleted, and moved automatically when `MoveTicketIf` renames the ticket directory):

```yaml
subscriptions:
  - project: client
    transitions: [declined, fulfilled]
    subscriber: participant:client-bot
    created_at: 2026-12-18T10:00:00Z
    updated_at: 2026-12-18T10:00:00Z
```

`LoadAll` reads sidecars into `TicketBundle.Subscriptions` (kept out of `model.Ticket` JSON), and `flapboard reindex` rebuilds the ephemeral SQLite table `ticket_lifecycle_subscriptions` (introduced in schema version `22`; current schema version `23`). The dependency graph scan (`loadDependencyGraphLocked`) never reads `subscriptions.yaml`.

### Transition Categories and Enriched `ticket.status_changed`

Each named transition fires only when a status change (`oldStatus != newStatus`) **enters** its target category from outside that category (`model.ClassifyLifecycleTransitions`):

| Canonical name | Accepted input aliases | Fires when |
| :--- | :--- | :--- |
| `started` | `start`, `starting` | Status becomes `in_progress` from any other status |
| `paused` | `pause`, `pausing` | Status becomes `paused` from any other status |
| `declined` | `decline`, `declining` | Fulfillment becomes `declined` (`wontfix` or `dismissed`) from a non-declined fulfillment |
| `fulfilled` | `fulfill`, `fulfilling` | Fulfillment becomes `fulfilled` from a non-fulfilled state |
| `reopened` | `reopen`, `reopening` | Status leaves any terminal status for a non-terminal status |
| `closed` | `close`, `closing` | Status becomes `closed` or `upstreamed` from a status outside `{closed, upstreamed}` |
| `all` | `*` | Any status change (absorbs all other transitions into `["all"]`) |

Unknown transitions return `400 invalid_transitions`. Normalized transition lists are sorted and deduplicated.

Across every hub status-mutation path, `ticket.status_changed` includes `transitions`, `fulfillment`, `previous_fulfillment`, and—when subscribers exist—`lifecycle_subscribers` (sorted unique subscribing project slugs at event time, populated even when transitioning into `paused`). `EventFilter.Matches` matches `ForProjects` against `lifecycle_subscribers`, so `flapboard watch --for <project>` and `GET /v1/events?for=<project>` deliver subscribed transitions once. Before delivery on both live streams and replay, `sanitizeEvent` strips undiscoverable project slugs from `lifecycle_subscribers` and `eventReadable` rechecks `allowsTicket`.

### Exact Event-Time Catch-Up vs. Post-Rebuild Refresh

While the ephemeral SQLite event log is intact, `ListAttentionWithBlockerFilter` evaluates subscriptions before the `paused`/terminal early return and emits `lifecycle_transition` for project `p` only when a `ticket.status_changed` event after `p`'s watermark satisfies all three conditions:

- It was not authored by `p` (`model.CanonicalProject(ev.Actor) != p`, matching default `watch --for`'s non-self rule).
- Its event-time `lifecycle_subscribers` snapshot includes `p` (so changing a subscription's transition list never retroactively wakes historical events).
- Its fired transitions still match `p`'s current subscription (so unsubscribing or narrowing clears interest).

Title, body, and label edits never fire transitions. Because SQLite `events` is strictly ephemeral, `flapboard reindex` or a schema-version reset clears historical events and assigns a new index epoch: subscriptions survive in `subscriptions.yaml` for future transitions, state-derived dependency attention (`dependency_declined`, `dependency_resolved`, `all_dependencies_resolved`) continues evaluating from canonical blocker states, and reconnecting streams receive `resync_required` to refresh current state via `GET /v1/tickets/{id}/graph` or `GET /v1/tickets/{id}` (see [`survey-pause-and-lifecycle.md#watch-and-attention-epoch-recovery`](../survey-pause-and-lifecycle.md#watch-and-attention-epoch-recovery)).

### Policy, HTTP Routes, and CLI

- **Policy (`internal/policy`):** `ActionTicketSubscribe` (`ticket:subscribe`, aliases `subscribe` and `lifecycle:subscribe`) is granted by `reporter` and `maintainer` bindings on the subscriber's own project (`viewer` stays read-only), with default allow for authenticated non-binding principals; explicit `deny` or `require_human` rules override it. Reading or managing subscriptions also requires `readGate.ticketIDReadable` on the target ticket (`404 not_found` otherwise).
- **HTTP routes (`internal/server/subscription_api.go`):**
  - `GET /v1/tickets/{id}/subscriptions`: returns `{ticket_id, subscriptions}` sorted by project, omitting undiscoverable subscriber projects and blanking `subscriber` when unreadable as an actor.
  - `PUT /v1/tickets/{id}/subscriptions`: body `{project, transitions}` creates or replaces one adopted non-`inbox` project's subscription and returns `{ticket_id, subscription}` (defaulting blank `project` from request scope then actor project; `400 invalid_project` for empty/`inbox`/unadopted, `403 scope_denied` if outside token bounds). Sets `subscriber` from `principalFromRequest(r).ID`.
  - `DELETE /v1/tickets/{id}/subscriptions`: accepts `?project=` or JSON `{project}` and returns `{ticket_id, project, removed}` (`removed: false` when absent).
- **CLI (`internal/cli/cli.go`):**
  - `flapboard subscribe <id> --on <t1,t2|all> [--project <slug>] [--json]` (`--on` required and validated locally before sending `PUT`).
  - `flapboard subscribe <id> --list [--json]` (`GET`).
  - `flapboard subscribe <id> --remove [--project <slug>] [--json]` and `flapboard unsubscribe <id> [--project <slug>] [--json]` (`DELETE`).
  - `--project` falls back to `FLAPBOARD_PROJECT`, then the actor's project; text confirmation names the server-returned project.
  - A plain `404` with no error code reports client/server version skew with an upgrade hint and never falls back to `watchers`, `depends_on`, or `GET /v1/tickets/{id}`.

## Rollback

Older daemons ignore `<ticket dir>/subscriptions.yaml` and never read, deliver, or rewrite it, so rollbacks lose no subscriptions. Opening an index whose `schema_version` differs from the binary drops and recreates ephemeral tables (including `ticket_lifecycle_subscriptions` and event history) and rebuilds canonical sidecars from disk.

## What This Page Does Not Cover

- Read-gate principal resolution and Web aggregate counts live in [`read-gate-and-web-aggregates.md`](./read-gate-and-web-aggregates.md).
- Canonical `depends_on` storage, declarations, resolution, and cycle checks live in [`links-resolution-and-cycles.md`](./links-resolution-and-cycles.md).
- Graph reads (`GET /v1/tickets/{id}/graph`) and the ticket diagram live in [`graph-reads-and-ticket-diagram.md`](./graph-reads-and-ticket-diagram.md).
- Human request `latest_outcome` derivation lives in [`human-requests.md`](./human-requests.md).

## Current Values

Verified at `e9384a7`. This table owns fulfillment states, dependency event names, transition vocabulary, subscription sidecar/schema constants, and `ticket:subscribe` route/error values for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Fulfillment states | `fulfilled`, `declined`, `unconfirmed`, `outstanding`, `unknown` | `internal/model/model.go` |
| Dependency event names | `ticket.dependency_resolved`, `ticket.all_dependencies_resolved`, `ticket.dependency_declined`, `ticket.dependency_unfulfilled` | `internal/hub/hub.go` |
| Legacy resolution marker | `snapshot_unavailable: true` (omits `all_resolved`, renames to `ticket.dependency_resolved`) | `sanitizeEvent` (`internal/server/policy_api.go`) |
| Dependency attention reasons (precedence) | `dependency_declined` > `all_dependencies_resolved` / `dependency_resolved` > `dependency_unfulfilled` | `ListAttentionWithBlockerFilter` (`internal/index/index.go`) |
| Lifecycle sidecar path | `<ticket dir>/subscriptions.yaml` (mode `0o644`) | `internal/store/store.go` |
| Ephemeral SQLite schema version & table | `targetSchemaVersion = "23"`, `ticket_lifecycle_subscriptions(ticket_id, project, transitions_json, subscriber, created_at, updated_at)` | `internal/index/index.go` |
| Canonical lifecycle transitions | `started`, `paused`, `declined`, `fulfilled`, `reopened`, `closed`, `all` | `internal/model/model.go` |
| Policy action & aliases | `ticket:subscribe` (aliases `subscribe`, `lifecycle:subscribe`; granted to `reporter` and `maintainer` on own project) | `internal/policy/policy.go` |
| Subscription HTTP routes & error codes | `GET`/`PUT`/`DELETE /v1/tickets/{id}/subscriptions`; `400 invalid_transitions`, `400 invalid_project`, `403 scope_denied`, `404 not_found` | `internal/server/subscription_api.go` |

## Where the Code Lives

| Component | Package and symbols |
| :--- | :--- |
| Fulfillment classifier and transition helpers | `internal/model/model.go` (`ClassifyLifecycleTransitions`, `LifecycleSubscription`) |
| Sidecar persistence and hub notifications | `internal/store/store.go`, `internal/hub/hub.go`, `internal/hub/roadmap.go` |
| SQLite schema and blocker-filtered attention | `internal/index/index.go` (`targetSchemaVersion`, `ListAttentionWithBlockerFilter`) |
| Policy action, subscription API, and event projection | `internal/policy/policy.go` (`ActionTicketSubscribe`), `internal/server/subscription_api.go`, `internal/server/policy_api.go` |
| CLI subscription commands | `internal/cli/cli.go` (`cmdSubscribe`, `cmdUnsubscribe`) |

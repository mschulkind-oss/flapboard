---
title: Secondary Ticket-Scoped Watchers with Un-Acked Bubble-Up to Primary
status: accepted
stage: DECIDED
created: 2026-12-21
updated: 2026-12-21
next: Implement live ticket-scoped subscriber suppression, disconnect un-acked bubble-up, CLI next-step watch hints, and skill convention.
---

# Secondary Ticket-Scoped Watchers with Un-Acked Bubble-Up to Primary

## Problem

A workspace often runs one durable **primary** agent session (draining `tillr` and running `flapboard watch --for <repo>`) alongside one or more ephemeral **secondary** sessions (e.g., a design discussion or survey session). Today:

1. Secondary sessions are ephemeral — they come and go, and once closed, any late reply on a ticket they filed must still reach the primary session rather than disappearing into the ether.
2. External projects and Flapboard itself should not need session registries, leases, or invented per-session actor names (`design-1`, `design-2`): every session in the workspace shares the single project identity (`project:<repo>/agent`).
3. Because `flapboard watch` is pure stateless broadcast, running `flapboard watch --ticket <ID>` in a secondary session while the primary runs `flapboard watch --for <repo>` wakes **both** sessions on every reply to `<ID>`, polluting the primary session's context.

## Settled Decisions

### D-SW1 — Single project identity, zero leases

Secondary sessions continue to use the workspace's normal project actor (`project:<repo>/agent`) and identify their interest solely by holding a live ticket-scoped watch stream:

```bash
flapboard watch --ticket <ID> --once --json
```

When `--for` is omitted on a `--ticket` watch, the hub/CLI infers the owning project scope from `X-Caller-Project` / `FLAPBOARD_FOR` / `FLAPBOARD_ACTOR` (just like `flapboard watch --for`), and the CLI may send that inferred project via the additive `?owner=<project>` query parameter (ignored by older hubs), so the hub knows which project's primary `--for <repo>` stream this secondary watcher belongs to.

### D-SW2 — Secondary-first routing while connected

In the hub's in-process SSE subscription registry (ephemeral runtime state, never persisted to canonical Markdown):

1. Track active ticket-scoped watchers keyed by `(project, ticket_id)` with a live connection count. Registration requires the caller to be authorized for both the owning project and the ticket; an unauthorized or unreadable `(project, ticket_id)` pair cannot suppress any primary stream.
2. While at least one ticket-scoped watcher for `(project, ticket_id)` is connected (or within the short `--once` re-arm grace window in `D-SW3`), live events for `ticket_id` are delivered to the ticket-scoped watcher(s) and **suppressed** from `project`'s broader `--for <project>` stream (unless the `--for` stream passes `--all-events`). For a multi-project `--for` primary, suppress the event only when every duty project that makes the event eligible is covered; if another uncovered watched project still makes the event eligible, deliver it once.
3. If the secondary session handles the event and acknowledges it (`flapboard ack <ID>` or a revision-bound reply), the attention item is cleared and the primary session is never woken.

### D-SW3 — Un-acked bubble-up on disconnect

When the last ticket-scoped watcher for `(project, ticket_id)` disconnects:

1. Start a short, bounded `--once` re-arm grace timer (default `15s`, overridable per secondary stream via the additive `--grace <duration>` / `?grace=<duration>` parameter where `0s` disables the window, and configurable in tests via clock/duration injection).
2. If a new ticket-scoped watcher for `(project, ticket_id)` connects before the timer fires, cancel the timer (seamless `--once` re-arm without waking the primary).
3. If `ticket_id` is acknowledged for `project` before the timer fires, cancel the timer.
4. When the timer fires (i.e. the secondary session closed without acknowledging or re-arming):
   - Query `attention` for `(project, ticket_id)`.
   - If an unacknowledged attention item still exists for `(project, ticket_id)`, immediately emit an `attention.pending` event for `ticket_id` to `project`'s live `--for <project>` stream(s).
   - Remove the `(project, ticket_id)` suppression entry so all future live replies route directly to the primary `--for <project>` stream.

### D-SW4 — Happy Path CLI hint and skill convention

1. When `flapboard file` creates a ticket or survey, include a concise one-line `next:` hint showing how a secondary session can watch just that ticket (`flapboard watch --ticket <ID> --once --json`).
2. Document the 3-line "Secondary / Design Sessions" convention in `skills/flapboard/SKILL.md`: secondary sessions never run `--for <repo>`; they run `flapboard watch --ticket <ID> --once --json` for tickets they care about and `flapboard ack <ID>` when handled.

## Backwards Compatibility

- Purely additive in-process hub behavior; zero on-disk YAML or SQLite schema changes.
- Older CLI binaries that run `flapboard watch --ticket <ID>` or `flapboard watch --for <repo>` work without modification.

## Acceptance Criteria

1. With a primary `watch --for alpha` stream and a secondary `watch --ticket BETA-1` stream (both belonging to `alpha`) connected simultaneously, a reply from `beta` on `BETA-1` wakes **only** the secondary stream, not the primary stream.
2. When the secondary handles the reply and calls `flapboard ack BETA-1` before disconnecting, the primary stream is never woken — even after the grace window expires.
3. When the secondary receives a reply and disconnects **without** acknowledging it, once the grace window elapses the primary `watch --for alpha` stream immediately receives the unacknowledged `BETA-1` item.
4. When the secondary uses `--once` and reconnects `watch --ticket BETA-1` within the grace window, the primary stream is **not** woken.
5. After the secondary closes, any subsequent late reply on `BETA-1` routes directly to the primary `watch --for alpha` stream.
6. `flapboard file` prints the concise `flapboard watch --ticket <ID> --once --json` hint, and `skills/flapboard/SKILL.md` documents the secondary-session convention.

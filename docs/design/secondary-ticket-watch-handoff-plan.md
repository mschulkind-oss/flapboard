---
title: "Secondary Ticket-Scoped Watchers with Un-Acked Bubble-Up to Primary — Companion Build Plan"
status: accepted
stage: DECIDED
planning-actions: none
next: "Build sw-registry, sw-handoff, sw-http, sw-cli, and sw-docs in dependency order, then run sw-verify"
depends-on:
  - secondary-ticket-watch-handoff.md
tags: [plan, watch, attention, sse, handoff, compatibility]
summary: "Build plan for runtime ticket-watcher suppression, disconnect handoff, CLI hints, and secondary-session conventions."
---

# Secondary Ticket-Scoped Watchers with Un-Acked Bubble-Up to Primary — Companion Build Plan

**Status:** 2026-12-21. Planned against the accepted, decided design at `e36c4b3baa9b2bbafd8683e4aa6e5106eaf9b1d0`. The design is authoritative; this plan is the implementation breakdown, not a new decision record. Preserve D-SW1–D-SW4 exactly. If a named helper moves, follow the current house style without reopening a settled behavior. Stop rather than adding canonical state, a session registry, or per-session actor identity.

## Map

| Task | Primary paths |
| :--- | :--- |
| `sw-registry` | `internal/index/index.go`, `internal/hub/hub.go`, focused hub/index tests, optionally `internal/hub/ticket_watch.go` |
| `sw-handoff` | `internal/hub/hub.go`, `internal/hub/ticket_watch.go`, focused hub tests |
| `sw-http` | `internal/server/server.go`, `internal/server/projected_seq.go`, focused server SSE tests |
| `sw-cli` | `internal/cli/cli.go`, `internal/cli/docs.go`, focused CLI tests |
| `sw-docs` | `skills/flapboard/SKILL.md`, focused skill/reference tests |
| `sw-verify` | focused cross-package SSE/CLI tests and the documentation check above |

## Reuse and house style

- The secondary-watcher registry is process-local `Hub` state. It is protected independently of `busMu`; it is not written to `ticket.md`, `project.yaml`, or SQLite and is recreated empty on every hub restart.
- Key runtime ownership only as `(project, canonical ticket_id)`. Use the normal project identity and canonical/alias ticket resolution; never invent, persist, or infer a session/connection actor.
- Keep the existing event bus and SSE authorization pipeline. Standard `EventFilter.Matches`, read gates, quarantine handling, audience projection, and actor exclusions remain authoritative. Suppression is an additional live-routing decision for a broader project-duty stream, not a replacement policy layer.
- Track subscriptions, not process identity. A `--ticket` filter plus its authorized owning project identifies a secondary stream; a `--for` stream without a ticket filter identifies the primary stream. Multiple primary or secondary streams and multiple `--for` values must remain safe.
- Treat the 15-second `--once` seam as a bounded runtime timer injected/configured for tests. Cancellation and callback execution must be idempotent under reconnect, disconnect, acknowledgement, and hub close races.
- Bubble-up is an unpersisted, live `attention.pending` notification built from the existing project/ticket attention evaluation. It is not inserted into the events table and must not change the SQLite schema or event epoch sequence.
- Use the normal acknowledgement paths as the cancellation signal. A revision-bound reply acknowledges what it read through the existing store path; an ordinary comment without a revision token does not gain acknowledgement semantics.
- Keep `--all-events` additive. It bypasses only this secondary-first suppression; it does not bypass explicit filters, scope, read visibility, quarantine, actor exclusion, or audience projection.
- CLI output changes are human-output only. `--json` responses retain their current shape except for the new watch event itself; the file hint must not be written into the API response or canonical ticket.

## Tasks

### Task sw-registry: Register ticket-scoped subscriptions and suppress covered primary live delivery

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add a concurrency-safe, process-local hub registry keyed by normalized project and canonical ticket ID. Each entry tracks the live connection count plus the in-progress grace timer/generation. Constructing a subscription with ticket scope increments every authorized `(project, ticket)` pair; its cancellation, context exit, or Hub close decrements exactly once.
  - **c2:** Resolve aliases to canonical ticket IDs before registration. A caller can subscribe to several ticket IDs or projects, but one broken alias, malformed ID, unreadable ticket, or out-of-scope project cannot create a partial registry entry or suppress another subscriber's route.
  - **c3:** A live event whose canonical `TicketID` has an active or grace-window secondary entry is withheld from that project's broader `--for` subscription. The same event still reaches matching ticket-scoped subscriptions. For a multi-project primary, suppress only covered project duties; if another watched project still makes the event eligible, that primary receives it once.
  - **c4:** Add `AllEvents` to `index.EventFilter` as a transport-neutral routing flag. It bypasses only D-SW2 suppression for a broad `--for` stream. Exact project/ticket/status/kind/type filters, self exclusion, quarantine, scoped/audience reads, and every other existing `Matches` predicate retain their present behavior.
  - **c5:** Registration affects live delivery only. Existing replay/catch-up stays chronological and gapless; a secondary that connects after an event is committed does not rewrite or remove replay for another stream. Empty groups and batch boundaries remain unchanged.
  - **c6:** Direct `Hub.Subscribe` and `Hub.SubscribeGroups`, normal server subscriptions, and hub shutdown follow one idempotent release path. Unit/race tests cover duplicate cancellation, simultaneous connect/disconnect, multiple connections for the same pair, multi-project delivery, `AllEvents`, aliases, batch coalescing, and no cross-ticket leakage.
- **Tests first:** Add focused index/hub routing tests before implementation. Run only the new `TicketWatch|SecondaryWatch|Suppress.*Primary|WatchAllEvents` names and observe the pre-implementation red failure.
- **Gate:** `go test -race ./internal/index ./internal/hub -run 'TicketWatch|SecondaryWatch|Suppress.*Primary|WatchAllEvents'`.
- **Fence:** no timer handoff, acknowledgement hook, route, or CLI behavior yet; no on-disk or SQLite state.

### Task sw-handoff: Bubble up unacknowledged attention after the last secondary disconnects

- **After:** sw-registry
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** When the last live secondary for `(project, ticket)` disconnects, start one bounded grace timer using a default of 15 seconds. Provide an injectable duration/timer seam so unit tests advance without sleeping. A replacement ticket watcher connected before expiry cancels the timer and keeps seamless suppression.
  - **c2:** Expiry atomically claims the registry entry after checking that it still has zero connections and the timer generation is current. Then query the existing attention evaluation for exactly that project and ticket. If an item remains, publish one unpersisted `attention.pending` event carrying the authoritative ticket/display ID, responsible `for_project`, reason, and current attention metadata. If none remains, wake no primary stream.
  - **c3:** Remove the suppression entry after the expiry claim, whether or not a pending item exists. The synthetic event reaches connected eligible primary `--for` streams but is not inserted into SQLite, replayed from the event log, or assigned a fabricated positive sequence. Audience projection and normal read sanitization continue to apply before any bytes are sent.
  - **c4:** Successful `Hub.AckTicket` and `Hub.AckTicketRevision` operations cancel a pending grace timer for the actor's canonical project/ticket pair after the canonical/indexed acknowledgement succeeds. A successful revision-bound `AddCommentRevision` reply performs the same cancellation because it records the read through the existing revision path. Plain comments, failed writes, and unrelated-project acknowledgements do not cancel the pair.
  - **c5:** If acknowledgement races the callback, at most one path may claim handoff: an acknowledged pair emits no bubble-up, and a replacement watcher cancels a pending callback. If a callback already won the claim immediately before a new connection, the new connection is a new post-grace watcher and does not retroactively suppress the emitted wake.
  - **c6:** Hub tests cover: ack before disconnect; ack during grace; revision-bound reply; re-arm before expiry; expiry with pending attention; expiry after clear/no item; late replacement; multiple secondary connections; timer-generation staleness; callback/ack race; and Hub close. No test may rely on a real 15-second sleep.
- **Tests first:** Add deterministic timer/race tests against the new registry seam before connecting acknowledgement paths; run only those names red.
- **Gate:** `go test -race ./internal/hub -run 'SecondaryWatch|TicketWatchHandoff|BubbleUp|WatchGrace'`.
- **Fence:** no HTTP/CLI inference and no change to acknowledgement wire contracts or canonical attention calculation.

### Task sw-http: Resolve secondary scope safely across normal and projected SSE

- **After:** sw-registry, sw-handoff
- **Seat:** build
- **Dependency rationale:** `sw-registry` establishes the secondary ownership and suppression decision, while `sw-handoff` supplies the timer callback and synthetic `attention.pending` notification. HTTP delivery and its disconnect-triggered server test therefore must not start before both prerequisites exist.
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `GET /v1/events` accepts additive `all_events=true` and `1`, maps it to `EventFilter.AllEvents`, and leaves absent/false/unknown values at the old behavior. The parameter is independent of `type`, `ticket`, `project`, and `for` and cannot weaken any authorization gate.
  - **c2:** For a ticket-scoped request without explicit `--for`, infer the single owning project from the existing request identity in this order: validated `X-Caller-Project`/proxy scope, an effective bound/scope project, then the canonical project part of the authenticated actor. A non-project identity or ambiguous/unbound identity is not registered as a secondary; it retains the old read-only ticket watch rather than suppressing an unrelated primary.
  - **c3:** Canonicalize ticket aliases and verify every `(project, ticket)` registration through the existing scope/read gate before subscribing. The registry key is never derived from the ticket's board/project alone. Cross-project, hidden, malformed, or otherwise unreadable pairs produce the same 4xx/filtered behavior as the existing events endpoint and cannot suppress any stream.
  - **c4:** Register secondary ownership through one Hub subscription descriptor in both the ordinary SSE path and `streamProjectedEvents`; the projected path must subscribe/register before calculating its log and still relay every required global event for projected sequence accounting. Applying the secondary routing decision must not hide sequence progression, convert an ordinary event into a replay gap, or reveal an unsanitized audience event.
  - **c5:** The in-memory bubble-up event follows the same ordinary/projected handling as other unpersisted control events: `Seq: 0`, live-only, read-gated, sanitized, and directed by its authoritative `for_project` instead of a client-provided target. `--all-events` suppresses only the D-SW2 live duplicate path.
  - **c6:** Server tests cover old ticket-only queries with inferred proxy/project identity, explicit `for`, aliases, primary/secondary simultaneous streams, all-events escape, unknown/false values, multi-ticket streams, replay parity, audience projection, hidden/invalid tickets, scope isolation, and one secondary disconnect followed by bubble-up. No HTTP response shape or route is renamed.
- **Tests first:** Add request-capture and SSE tests for `all_events`, inference, and suppression before handler/transport changes; run those names red.
- **Gate:** `go test -race ./internal/server -run 'SecondaryWatch|TicketWatch|WatchAllEvents|BubbleUp'`.
- **Fence:** no canonical writer, index schema, acknowledgement wire, CLI, or UI change.

### Task sw-cli: Infer ticket ownership, preserve old watch behavior, and add escape/hints

- **After:** sw-http
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** A `watch --ticket <ID>` with no `--for` infers the owning project from `FLAPBOARD_FOR` first, then `FLAPBOARD_ACTOR`'s canonical project, and otherwise leaves the old authentication/client error behavior intact. This inferred association is sent with the SSE request, but the ticket-only watch does not start the broad `--for` attention catch-up or change to multi-ticket/project semantics.
  - **c2:** Explicit `--for` with `--ticket` remains ticket-scoped for routing and registration. An explicit `--project`, `--watcher`, or `--topic` stream without a ticket filter is not silently promoted to a secondary watcher. Multiple repeatable ticket values and comma-separated IDs retain the current filter shape.
  - **c3:** Add `--all-events` to watch help and `docs.go`. It sends `all_events=true` only on a broad `--for` stream (with or without `--once`); older hubs ignore the additive query and the CLI makes no fallback or endpoint retry. In all other scopes it is a documented no-op transport flag or refused clearly, never a second client-side filter.
  - **c4:** On successful non-JSON `flapboard file`, print the existing display ID followed by exactly one concise line of the form `next: flapboard watch --ticket <display_id> --once --json`. Apply the same human-output hint to successful non-JSON `flapboard survey`. `--json` and failure output remain byte/shape compatible and contain no hint line.
  - **c5:** CLI tests prove exact query/header/body shapes for ticket-only inference, explicit/inferred project mismatch, old ticket-only requests, `--all-events`, `--once` re-arm, multi-ticket filters, file/survey text hints, JSON silence, and failure silence. Preserve cursor, `--after-seq`, `--include-self`, `--exclude-actor`, actionable filtering, and batch behavior.
  - **c6:** The old-hub compatibility fixture proves `--ticket` still streams against a hub without handoff routing, and a new client adds no canonical mutation request or fallback when `all_events` is ignored.
- **Tests first:** Add CLI request-capture/hint tests before parser or output changes; run only the new names red.
- **Gate:** `go test -race ./internal/cli -run 'SecondaryWatch|TicketWatch|WatchAllEvents|File.*WatchHint|Survey.*WatchHint'`.
- **Fence:** no server-routing policy changes and no change to file/survey HTTP payloads or JSON responses.

### Task sw-docs: Document the secondary/design-session convention

- **After:** none
- **Seat:** docs
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add a concise three-line **Secondary / Design Sessions** section to `skills/flapboard/SKILL.md`: use the same project identity; never run the broad `--for` stream; run `flapboard watch --ticket <ID> --once --json` and `flapboard ack <ID>` when handled.
  - **c2:** Keep the convention adjacent to the existing independent watcher/re-arm guidance so it is not interpreted as a replacement for the one durable primary loop. Use the command spelling from D-SW4 exactly and do not introduce a lease, session actor, or registration command.
  - **c3:** Focused documentation checks find the section, all three operational statements, and no contradictory instruction elsewhere in the skill that tells secondary sessions to start `watch --for`.
- **Tests first:** Add or extend the focused skill/document test to require the three statements and run it red before editing the skill.
- **Gate:** `go test ./...` is not required for a docs-only task; run the narrow root/skill check that validates the Flapboard skill and Markdown references, plus a textual assertion for the exact commands if that check does not encode this content.
- **Fence:** only `skills/flapboard/SKILL.md`; do not broaden command documentation beyond the primary reference and the CLI task.

### Task sw-verify: Prove the complete handoff and skew-safe behavior

- **After:** sw-handoff, sw-http, sw-cli, sw-docs
- **Seat:** verify
- **Waits on questions:** none
- **Criteria:**
  - **c1:** An end-to-end hub/server test connects `watch --for alpha` and `watch --ticket BETA-1` with the same alpha identity, then writes a reply from beta to `BETA-1`. Only the secondary receives the live event; the primary receives nothing until/unless handoff fires.
  - **c2:** Deterministically prove acknowledgement (`ack` and revision-bound reply) before/during grace prevents the bubble-up, while a disconnect without acknowledgement emits one `attention.pending` for alpha after the injected timer and removes suppression.
  - **c3:** Prove a `--once` secondary re-arm before expiry cancels the timer and wakes no primary. After expiry, a later `BETA-1` event routes directly to the primary; the old secondary event stream and another ticket do not retain suppression.
  - **c4:** Prove `--all-events` lets the primary receive the live duplicate while the secondary remains connected, but does not bypass ticket/project/type filters, self exclusion, scope/read gates, quarantine, or audience sanitization. Multi-`--for` receives at most one copy and only from an unsuppressed eligible duty.
  - **c5:** Prove ordinary and projected/audience SSE, live and replay, batch boundaries, hub restart (empty runtime registry), and old clients that send only `ticket` continue to function. No on-disk YAML or SQLite schema differs; `flapboard reindex` is not required for the feature and canonical round trips remain unchanged.
  - **c6:** Verify file/survey human hints and skill wording, then run formatting on changed Go files, the focused race gates above, `git diff --check`, and the repository's changed-Markdown/skill checks. Do not substitute a whole-module `go-heavy` run for the named focused proof on this unproved base.
- **Tests first:** The cross-layer scenarios are executable tests, not manual-only acceptance checks.
- **Gate:** `gofmt -w` on changed Go files; `go test -race ./internal/index ./internal/hub ./internal/server ./internal/cli -run 'TicketWatch|SecondaryWatch|BubbleUp|WatchGrace|WatchAllEvents|WatchHint'`; then the narrowly named skill/docs check and `git diff --check`.
- **Fence:** failures outside the touched watch-routing, acknowledgement, SSE, CLI, and skill paths are reported as trunk/tooling obstacles rather than repaired in this item.

## Delivery checks

- The primary project stream is suppressed only for live events on tickets with a connected or grace-window secondary owned by that same duty project.
- The runtime registry is ephemeral, bounded by live subscriptions, and emptied by Hub close/restart; no canonical Markdown, project file, or SQLite migration is added.
- Ack/revision acknowledgement is the only existing write path that cancels an unacked handoff timer; ordinary comments and passive watcher/ack events do not invent acknowledgement semantics.
- Reconnect-before-expiry, expiry-without-attention, and expiry-with-attention are mutually exclusive timer outcomes; each test is deterministic and race-safe.
- `all_events` is an additive suppression escape hatch only. It cannot grant cross-project or hidden-ticket access.
- Older ticket-only and project-duty clients keep their request/response shapes and continue to stream; an old hub remains usable with the additive new query/human hints.
- `git diff --check` is clean and the only committed path for this plan item is `docs/design/secondary-ticket-watch-handoff-plan.md`.

## Definition of done

Acceptance Criteria 1–6 are executable: secondary-only live routing, acknowledgement-safe silence, disconnect bubble-up, seamless `--once` re-arm, direct primary routing after handoff, and concise file/skill guidance. The implementation uses one project identity and no session leases; all timing and routing state dies with the Hub process, all existing read/scope rules remain intact, and no canonical or SQLite recovery path is required.

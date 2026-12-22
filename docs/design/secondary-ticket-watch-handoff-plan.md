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

**Status:** 2026-12-21. Planned against the accepted, decided design (`secondary-ticket-watch-handoff.md`) and reconciled against trunk commit `1bb8b61` (`feat(watch): suppress duplicate primary delivery for secondary ticket watches`). Commit `1bb8b61` already landed an initial end-to-end implementation on trunk (`internal/hub/ticket_watch.go`, `EventFilter.AllEvents`, `GET /v1/events` `owner=`/`grace=`/`all_events=`, `cmdWatch` `--grace`/`--all-events`/owner inference, `cmdFile` stderr hint, and `skills/flapboard/SKILL.md`). The remaining build tasks therefore **preserve and harden the `1bb8b61` trunk baseline in place** inside a **writable build-stage worktree** rather than rebuilding from a pre-registry hub, overwriting `1bb8b61` with an incompatible subscription-hook design, or attempting edits from a read-only review/take-in worktree. The design is authoritative; this plan is the implementation breakdown (reconciled by the design seat to answer `conflict-run-item-secondary-ticket-watch-handoff-sw-registry-a4-n2`, subject to owner override). Preserve D-SW1–D-SW4 exactly. Stop rather than adding canonical state, a session registry, or per-session actor identity.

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

- The secondary-watcher registry is process-local `Hub` state (`Hub.tw` in `internal/hub/ticket_watch.go`, landed in `1bb8b61`). It is protected by its own `sync.Mutex` independently of `busMu` (and never held across `h.index` locks); it is not written to `ticket.md`, `project.yaml`, or SQLite and is recreated empty on every hub restart.
- Preserve the trunk lease seam landed in `1bb8b61`: `Hub.OpenTicketWatch(project string, ticketIDs []string, grace time.Duration) func()` owns registration and idempotent release/grace-window arming, and `Hub.TicketWatchSuppresses(f index.EventFilter, ev model.Event) bool` owns the live suppression decision for both `Hub.SubscribeGroups` and `Server.streamProjectedEvents`. Do not replace this API with implicit registration inside `Hub.Subscribe` / `Hub.SubscribeGroups` or revert `1bb8b61`'s grace-window, ack-cancellation, or SSE wiring.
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
- **Trunk baseline (`1bb8b61`):** Trunk already ships `internal/hub/ticket_watch.go` (`ticketWatchRegistry`, `Hub.OpenTicketWatch`, `Hub.TicketWatchSuppresses`, `DefaultTicketWatchGrace`, `AttentionPendingEventType`, grace timers, ack/revision cancellation), `EventFilter.AllEvents` in `internal/index/index.go`, and live suppression calls in `Hub.SubscribeGroups` and `Server.streamProjectedEvents`. Reconcile in place on top of `1bb8b61`; **do not apply a pre-`1bb8b61` candidate wholesale or remove/regress `1bb8b61`'s grace-window, ack-cancellation, or SSE behavior.**
- **Execution prerequisite:** Reconciliation must run on the `build` seat in a **writable build-stage worktree** (the prior run encountered `Read-only file system` when updating the regression test and probing write access under `internal/hub/`). If the assigned worktree returns `Read-only file system` or otherwise denies writes to `internal/hub/` or `internal/index/`, do not apply a stale candidate or re-raise a design conflict; stop without modifying refs and report `OBSTACLE: tooling` (naming the command, `Read-only file system` evidence, and blocked path) so the lane is re-staged on a writable `build` worktree (or repaired by `mechanic`).
- **Criteria:**
  - **c1:** Preserve the concurrency-safe, process-local `ticketWatchRegistry` (`internal/hub/ticket_watch.go`) and explicit `Hub.OpenTicketWatch(project, ticketIDs, grace) func()` lease API keyed by normalized project and canonical ticket ID (`conns`, `gen`, `timer`). Do not move registration into `Hub.Subscribe` / `Hub.SubscribeGroups`. Verify that duplicate release calls decrement once, multiple concurrent connections for the same pair keep `conns > 0` without arming a grace timer until the last connection releases, and `Hub.Close()` shuts down the registry idempotently.
  - **c2:** Preserve `ticketWatchKeys` alias canonicalization via `h.index.GetTicket` (which resolves `ticket_aliases`) and its skip-invalid-ID behavior (`TestTicketWatchRegistryIgnoresBadAndUnknownIDs`): malformed, unknown, or duplicate IDs never create entries in `tw.entries`, while valid canonical IDs and moved-from aliases (e.g. a ticket moved via `MoveTicket` and registered under its prior alias) resolve to canonical `t.ID` and suppress primary live delivery for that canonical ticket.
  - **c3:** Fix multi-project primary partial-duty suppression in `Hub.TicketWatchSuppresses(f index.EventFilter, ev model.Event) bool` (`internal/hub/ticket_watch.go`). In `1bb8b61`, a multi-project primary (`len(f.ForProjects) > 1`) is suppressed only when *every* project in `f.ForProjects` is registered, which leaks events when the uncovered projects did not make `ev` eligible. Tighten `TicketWatchSuppresses` so that when some projects in `f.ForProjects` are covered and others are uncovered, it releases `tw.mu` before touching `h.index` (avoiding `tw.mu` -> `index.mu` lock nesting), builds a reduced copy of `f` containing only the uncovered `ForProjects` (with `ForTopics` recomputed from `h.index.SubscribedTopics(uncovered)` when `len(f.ForTopics) > 0`), and suppresses `ev` unless `reduced.Matches(ev)` is true. When an uncovered watched project still makes `ev` eligible, that primary receives `ev` once; when only covered project duties matched `ev`, it is suppressed. Keep `TicketWatchSuppresses(f, ev)` compatible with both `Hub.SubscribeGroups` and `Server.streamProjectedEvents`, and update `TestSecondaryWatchMultiProjectPrimaryGetsCopyFromUnsuppressedDuty` to prove both the eligible-uncovered and ineligible-uncovered cases.
  - **c4:** Preserve `EventFilter.AllEvents` in `internal/index/index.go` as a transport-neutral routing flag that bypasses only D-SW2 suppression on broad `--for` streams. Exact project/ticket/status/kind/type filters, self exclusion, quarantine, scoped/audience reads, and every other `EventFilter.Matches` predicate retain their present behavior.
  - **c5:** Verify live-only semantics and batch preservation: `Hub.SubscribeGroups` replay (`hasSince=true`) stays chronological and gapless even while a secondary is registered, and composite multi-event batches preserve batch boundaries for surviving events while dropping all-suppressed groups without emitting empty groups.
  - **c6:** Extend `internal/hub/ticket_watch_test.go` (and focused `internal/index` tests if needed) under `-race` to cover the remaining registry proof points while keeping every existing `1bb8b61` test passing: partial-duty multi-project suppression (covered-only suppressed vs uncovered-eligible delivered once), moved-from ticket alias registration, direct `Hub.Subscribe` suppression and `AllEvents`, replay parity while a secondary is connected, composite batch coalescing (partial and all-suppressed groups), multiple concurrent connections and simultaneous connect/disconnect for the same pair, and no cross-ticket or cross-project leakage.
- **Tests first:** In a writable build-stage worktree (verifying write access before editing; if read-only, stop with `OBSTACLE: tooling` per the execution prerequisite above), add failing regression tests in `internal/hub/ticket_watch_test.go` for partial-duty multi-project suppression (where only the covered project makes `ev` eligible) and the missing alias/replay/batch/multi-connection cases before modifying `TicketWatchSuppresses`; observe the pre-fix red failure, then implement and pass.
- **Gate:** `go test -race ./internal/index ./internal/hub -run 'TicketWatch|SecondaryWatch|Suppress.*Primary|WatchAllEvents'`.
- **Fence:** preserve `1bb8b61`'s grace-window, ack-cancellation, server, and CLI behavior intact; scope code changes in this task to `internal/hub/ticket_watch.go`, `internal/hub/ticket_watch_test.go` (and `internal/index/` only if needed); no on-disk or SQLite state.

### Task sw-handoff: Bubble up unacknowledged attention after the last secondary disconnects

- **After:** sw-registry
- **Seat:** build
- **Waits on questions:** none
- **Trunk baseline (`1bb8b61`):** Trunk already ships `DefaultTicketWatchGrace`, injectable `tw.after`, `releaseTicketWatch`, `expireTicketWatch`, `publishTicketBubbleUp`, and `cancelTicketWatchGrace` wired into `Hub.AckTicket`, `Hub.AckTicketRevision`, and `Hub.addComment` (`in.Revision != ""`), with initial unit tests in `internal/hub/ticket_watch_test.go`. Reconcile in place and close remaining edge-case and race test gaps without regressing `1bb8b61`.
- **Criteria:**
  - **c1:** Preserve the bounded grace timer (`DefaultTicketWatchGrace = 15s`, injectable `tw.after` seam, `grace <= 0` immediate expiry) armed when the last live secondary for `(project, ticket)` disconnects, and cancelled when a replacement secondary connects before expiry.
  - **c2:** Preserve atomic generation-checked claim in `expireTicketWatch` followed by querying `h.ListAttention([]string{k.project}, false)` for `k.ticket` and publishing one unpersisted `AttentionPendingEventType` (`attention.pending`, `Seq: 0`) event with authoritative `for_project`, `reason`, and attention metadata when an item remains, or emitting nothing when none remains.
  - **c3:** Preserve entry removal on expiry claim whether or not attention remains, and confirm synthetic `attention.pending` events are never inserted into SQLite or replayed from the event log.
  - **c4:** Preserve grace cancellation from `Hub.AckTicket`, `Hub.AckTicketRevision`, and revision-bound `Hub.addComment` (`in.Revision != ""`), and verify that plain comments (without `Revision`), failed writes, and unrelated-project acknowledgements do not cancel the pair's grace window.
  - **c5:** Verify under `-race` that acknowledgement racing expiry claims handoff at most once (an acknowledged pair emits no bubble-up; a replacement watcher arriving after a callback already claimed expiry starts a fresh post-grace registration without retroactively suppressing the emitted wake).
  - **c6:** Extend `internal/hub/ticket_watch_test.go` to cover every remaining handoff edge case deterministically without sleeping: ack *before* disconnect; expiry after attention cleared / no pending item; plain comment does not cancel grace; unrelated-project ack does not cancel grace; late replacement after expiry claim; multiple secondary connections releasing 1-of-2 then 2-of-2; and concurrent ack/expiry race.
- **Tests first:** Add the missing deterministic handoff edge/race tests in `internal/hub/ticket_watch_test.go`, fix any edge-case bug they expose, and verify green under `-race`.
- **Gate:** `go test -race ./internal/hub -run 'SecondaryWatch|TicketWatchHandoff|BubbleUp|WatchGrace'`.
- **Fence:** no HTTP/CLI changes and no change to acknowledgement wire contracts or canonical attention calculation.

### Task sw-http: Resolve secondary scope safely across normal and projected SSE

- **After:** sw-registry, sw-handoff
- **Seat:** build
- **Dependency rationale:** `sw-registry` reconciles the secondary registry and multi-project suppression decision, while `sw-handoff` verifies the timer callback and `attention.pending` notification. HTTP authorization/inference hardening and disconnect-triggered server tests therefore follow both prerequisites.
- **Waits on questions:** none
- **Trunk baseline (`1bb8b61`):** Trunk already ships `all_events`, `owner`, and `grace` parsing in `internal/server/server.go` (`handleEvents`, `ticketWatchOwner`, `ticketWatchGrace`), `defer s.hub.OpenTicketWatch(owner, ef.Tickets, grace)()` before `streamProjectedEvents` / `SubscribeGroups`, and `s.hub.TicketWatchSuppresses(ef, ev)` in `internal/server/projected_seq.go`. However, `1bb8b61`'s `ticketWatchOwner` trusts arbitrary `?owner=` without checking request scope/bindings or ticket readability and does not infer an owner from scope/actor for older ticket-only clients. Reconcile and harden `handleEvents` in place.
- **Criteria:**
  - **c1:** Preserve additive `all_events=true` / `1` and `grace=<non-negative duration>` on `GET /v1/events` (`400 invalid_grace` on negative/malformed `grace`), leaving absent/false/unknown `all_events` values at the old behavior without weakening any authorization gate.
  - **c2:** Harden owning-project resolution for ticket-scoped secondary streams (`len(ef.Tickets) > 0 && len(ef.ForProjects) == 0`): accept an explicit `?owner=` or `X-Caller-Project` only when authorized by the request's scope/bindings (`s.scopeProject(r)`, `s.boundProjects(r)` — an unauthorized or out-of-scope `owner` must never suppress another project's primary stream). When neither `?owner=` nor `X-Caller-Project` is set (e.g. an older CLI sending only `?ticket=<ID>`), infer a single owning project from `s.scopeProject(r)`, a single bound project, or `model.CanonicalProject` of the authenticated actor. A non-project or ambiguous/unbound identity is not registered as a secondary and retains plain read-only ticket watch behavior.
  - **c3:** Canonicalize ticket aliases and filter `ef.Tickets` through the existing scope and read gate (`gate`, `s.eventReadable` / ticket read check) before calling `s.hub.OpenTicketWatch`. Cross-project, hidden, compartmented, malformed, or otherwise unreadable tickets must never be registered in `Hub.tw` or suppress any primary stream.
  - **c4:** Keep `OpenTicketWatch` registration ahead of both ordinary `SubscribeGroups` and `streamProjectedEvents` so projected/audience streams register before reading their log and still relay every required global event for projected sequence accounting without hiding sequence progression, creating replay gaps, or leaking unsanitized events.
  - **c5:** Verify that unpersisted `attention.pending` bubble-up events (`Seq: 0`) traverse both ordinary and projected SSE through the normal read gate, sanitization, and `for_project` targeting, and that `--all-events` bypasses only D-SW2 live suppression.
  - **c6:** Extend `internal/server/ticket_watch_test.go` to cover: spoofed/out-of-scope `?owner=` non-suppression, unreadable/hidden ticket non-suppression, old ticket-only query with inferred scope/actor identity, moved-from ticket alias, `all_events=1`/`true`/false/unknown, multi-ticket streams, replay parity, projected/audience SSE, and secondary disconnect followed by HTTP `attention.pending` bubble-up. No HTTP route or existing response shape is renamed.
- **Tests first:** Add failing server SSE tests for spoofed `?owner=`, hidden/unreadable ticket non-suppression, and old ticket-only actor/scope inference before hardening `handleEvents`; observe red, then implement and pass.
- **Gate:** `go test -race ./internal/server -run 'SecondaryWatch|TicketWatch|WatchAllEvents|BubbleUp'`.
- **Fence:** no canonical writer, index schema, acknowledgement wire, CLI, or UI change.

### Task sw-cli: Infer ticket ownership, preserve old watch behavior, and add escape/hints

- **After:** sw-http
- **Seat:** build
- **Waits on questions:** none
- **Trunk baseline (`1bb8b61`):** Trunk already ships `--all-events`, `--grace`, secondary `owner=` inference (`FLAPBOARD_FOR` then `FLAPBOARD_ACTOR`) in `cmdWatch`, stderr `next: flapboard watch --ticket <display_id> --once --json` in `cmdFile`, and initial tests in `internal/cli/ticket_watch_test.go`. Reconcile in place to close the remaining CLI/docs/survey gaps without regressing `1bb8b61`.
- **Criteria:**
  - **c1:** Preserve `cmdWatch` secondary inference (`--ticket <ID>` with no `--for` infers `owner` from `FLAPBOARD_FOR` first, then `FLAPBOARD_ACTOR`, sends `owner=` and optional `grace=` without adding `for=` or triggering broad `--for` attention catch-up).
  - **c2:** Preserve explicit `--for` with `--ticket`, keep `--project`/`--watcher`/`--topic` streams without `--ticket` from being promoted to secondary watchers, and preserve repeatable/comma-separated `--ticket` filters.
  - **c3:** Document `--all-events` and `--grace` in `internal/cli/docs.go` (matching the live `cmdWatch` flag definitions). Send `all_events=1` on broad `--for` streams (and either make `--all-events` a documented no-op or refuse it clearly on non-`--for` streams rather than adding client-side filtering); older hubs ignore additive `owner`, `grace`, and `all_events` queries with no fallback or retry.
  - **c4:** Preserve the stderr `next: flapboard watch --ticket <display_id> --once --json` hint on successful non-JSON `cmdFile`, and add the matching stderr hint to successful non-JSON `cmdSurvey` (while keeping stdout, `--json`, and failure paths byte/shape compatible and quiet).
  - **c5:** Extend `internal/cli/ticket_watch_test.go` to cover `cmdSurvey` text/JSON/failure hint behavior, `docs.go` flag documentation parity, multi-ticket filters, explicit `--for` + `--ticket`, `--all-events` scope handling, and preservation of cursor/`--after-seq`/`--include-self`/`--actionable`.
  - **c6:** Prove via test fixture that `--ticket` continues to stream against an older hub that ignores `owner`, `grace`, and `all_events` without extra requests or fallbacks.
- **Tests first:** Add failing CLI tests for `cmdSurvey` stderr hint and `internal/cli/docs.go` `--all-events`/`--grace` coverage before editing `cmdSurvey`/`docs.go`; observe red, then implement and pass.
- **Gate:** `go test -race ./internal/cli -run 'SecondaryWatch|TicketWatch|WatchAllEvents|File.*WatchHint|Survey.*WatchHint'`.
- **Fence:** no server-routing policy changes and no change to file/survey HTTP payloads or JSON responses.

### Task sw-docs: Document the secondary/design-session convention

- **After:** none
- **Seat:** docs
- **Waits on questions:** none
- **Trunk baseline (`9ff9f02`, `1bb8b61`):** Already landed in `skills/flapboard/SKILL.md` (`9ff9f02` added the 3-line **Secondary / Design Sessions** convention; `1bb8b61` added the grace-window / `attention.pending` / `--all-events` follow-up sentence). Keep this block for plan traceability.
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
- **Reconciliation note (D-AL3):** `EventFilter.AllEvents` also skips the shipped D-AL3 actionable-event defaults in `internal/index/actionable_match.go` (`if f.AllEvents { return false, false }`). This is intended and preserved: `all_events=true` on a broad `--for` stream opts into every event type, not only actionable ones. The flag still bypasses no explicit filter, self-exclusion, Gate 1 quarantine, or read gate. The `AllEvents` comment in `internal/index/index.go` was updated to say so.
- Older ticket-only and project-duty clients keep their request/response shapes and continue to stream; an old hub remains usable with the additive new query/human hints.
- `git diff --check` is clean across changed files.

## Definition of done

Acceptance Criteria 1–6 are executable: secondary-only live routing, acknowledgement-safe silence, disconnect bubble-up, seamless `--once` re-arm, direct primary routing after handoff, and concise file/skill guidance. The implementation uses one project identity and no session leases; all timing and routing state dies with the Hub process, all existing read/scope rules remain intact, and no canonical or SQLite recovery path is required.

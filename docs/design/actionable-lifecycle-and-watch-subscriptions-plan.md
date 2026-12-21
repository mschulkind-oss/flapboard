---
title: Actionable Lifecycle Stages and Per-Ticket Watch Subscriptions — Companion Build Plan
status: accepted
stage: DECIDED
planning-actions: none
next: Release Task al-bridge before al-canonical, build the remaining tasks in dependency order, then run al-verify
depends-on:
  - actionable-lifecycle-and-watch-subscriptions.md
tags: [plan, lifecycle, watch, attention, subscriptions, compatibility]
summary: Build plan for actionable lifecycle defaults, terminal watched attention, and additive per-ticket watcher rules.
---

# Actionable Lifecycle Stages and Per-Ticket Watch Subscriptions — Companion Build Plan

**Status:** 2026-12-21. Planned against the accepted, decided design. The design is the authority; this plan is the implementation breakdown, not a new decision record. If a named path or helper has moved, preserve the settled behavior and use the current house style rather than reopening a design choice. Stop rather than weakening the compatibility, visibility, or canonical-Markdown invariants.

## Map

| Task | Primary paths |
| :--- | :--- |
| `al-model` | `internal/model/model.go`, focused model tests |
| `al-bridge` | `internal/store/store.go`, focused store tests, pack/release rollout checks |
| `al-canonical` | `internal/model/model.go`, `internal/store/store.go`, `internal/hub/hub.go`, focused store/hub tests |
| `al-index` | `internal/index/index.go`, focused index/reindex tests |
| `al-watch` | `internal/index/index.go`, `internal/hub/hub.go`, event/SSE tests |
| `al-attention` | `internal/index/index.go`, model reason documentation and focused attention tests |
| `al-wire` | `internal/server/server.go`, `internal/server/composite.go`, focused server tests |
| `al-cli` | `internal/cli/cli.go`, `internal/cli/docs.go`, focused CLI tests |
| `al-verify` | focused end-to-end tests and documentation checks across the paths above |

## Reuse and house style

- Treat `ticket.md` as the only canonical source for `watcher_rules` and the timestamp of the latest terminal transition. They are optional frontmatter fields; do not replace the flat `watchers` list, introduce a sidecar, or treat SQLite as authoritative.
- Ship this on two sides of a bridge: bridge binaries learn to round-trip unknown ticket frontmatter, including `watcher_rules` and the terminal-transition timestamp, but do not yet emit those fields or expose the new flags; feature binaries may emit and consume them only after every permitted store writer has been upgraded to the bridge. Deployment/rollback remains on the bridge binary or newer; rollback to a genuinely pre-bridge writer is forbidden while either field is present. This restriction is part of the compatibility contract, not a guarantee that an arbitrary old typed YAML decoder preserves unknown keys.
- Preserve the established store mutex and write order: validate and mutate under the store lock, atomically rename canonical Markdown, then update SQLite and publish. A failed validation or canonical write emits no event.
- Reuse existing status validation against `model.LookupBoardType`, the canonical actor/project normalization helpers, and the store's atomic Markdown writer. Reject unknown states rather than silently recording ineffective rules.
- Keep the existing per-ticket lifecycle-transition subscription sidecar and `lifecycle_subscribers` event snapshot separate. That mechanism subscribes to semantic transition names such as `started` and `closed`; `watcher_rules.states` subscribes to concrete destination status values such as `in_progress` and `paused`.
- Reuse event-time snapshots: a status-change event must carry the recipients selected by that transition so replay, reconnect, and filtering do not depend on later canonical edits. Never make `EventFilter.Matches` query the live index.
- Reuse existing project-duty matching, compartment/scope checks, watcher/target normalization, revision-aware acknowledgement, and SSE replay behavior. New filtering is additive and must continue to hide quarantined or unreadable tickets.
- Keep `--actionable` as a backwards-compatible CLI spelling. In project-duty mode (`--for`, including the command's inferred duty scope), the decided server-side actionable behavior is the default and the flag adds no second client-side filter; in every other watch scope, retain the flag's existing client-side filtering semantics. `--all-events` is the explicit escape hatch in project-duty mode; it must not be a fallback or server-side requirement for older clients.
- Explicit actor identity remains authoritative from the request/auth context. `watch_on` and `unwatch_on` may name states, not arbitrary principals; an “explicit watcher” must be resolved and authorized by existing ticket-update policy, not accepted as attribution from raw JSON.

## Tasks

### Task al-model: Define role metadata and watcher-rule semantics

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Extend the lifecycle description used by `model.BoardType` so every stage can carry `actionable_for`, preserving the current public status arrays and exposing a representation suitable for future custom board types. Managed `open` has `owner`; `needs_info` has `filer`; terminal `resolved`, `wontfix`, and `closed` have `filer`; `triaged`, `in_progress`, and `paused` are empty. External board stages (`external` and aliases `siding`/`sidings`) map `open` to empty (`[]`, unowned external shelf) and terminal `upstreamed`, `resolved`, and `dismissed` to `filer` (matching D-AL1).
  - **c2:** Add `ActionableFor(boardType, status)` and role constants for `owner`, `filer`, and `human`. It returns a fresh, deterministic slice, recognizes the managed/external aliases through `LookupBoardType`, and returns no roles for an unknown board type, unknown status, or status belonging to another board type. Unit tests cover every built-in `managed` and `external` status plus aliases (`""`, `siding`, `sidings`), cross-board and unknown inputs, and slice mutation isolation.
  - **c3:** Add a `WatcherRule` model and optional `Ticket.WatcherRules` map with YAML/JSON tags matching the design. The rule supports `states` and `metadata`; normalization deduplicates/lowercases state values, rejects blank/unknown values, and preserves a stable order. A zero rule remains omittable and does not force an empty `watcher_rules` block. Also add an optional canonical terminal-transition timestamp (for example `terminal_changed_at`) that is omitted for non-terminal and legacy-unmigrated tickets but is never derived from a later metadata edit.
  - **c4:** Add pure helpers for rule matching and terminal-transition detection: a rule matches a destination state or metadata-only update, while a real transition into a terminal destination supplies the transition timestamp and an unchanged terminal status does not. Tests prove a rule is ticket-local and neither helper mutates the ticket or another rule.
- **Tests first:** Add focused model tests for `ActionableFor` and watcher-rule validation/matching; run only those names before implementation.
- **Gate:** `go test -race ./internal/model -run 'ActionableFor|WatcherRule|WatchOn'`.
- **Fence:** no canonical writer, index, HTTP, or CLI change.

### Task al-bridge: Release unknown-frontmatter preservation before feature rollout

- **After:** al-model
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** In a release carried independently of the feature fields, make the ticket Markdown writer preserve unknown frontmatter keys and their original YAML values through every ordinary ticket rewrite, including comment, acknowledgement, update, move, slug rename, and merge paths. Known fields still use the established validation and canonical serialization; the preservation seam cannot make an unknown field authoritative to another code path.
  - **c2:** Add a skew fixture built from the immediately pre-bridge binary and the new bridge binary. The pre-bridge binary is run only against a disposable copy and proves the concrete loss that makes rollback unsafe; the test then runs the same ordinary rewrites with the bridge binary and proves `watcher_rules` plus the dedicated terminal-transition field survive exactly. The test must not depend on a mock decoder or on the feature model itself.
  - **c3:** Require the deployment/pack check to inventory every permitted ticket writer and identify the minimum writer as bridge-or-newer before enabling the feature release. Record the release gate and rollback rule in operator/release documentation: the feature release exits non-zero while any admitted writer lacks the bridge capability; after either new field is present, rollback stops at the bridge release and must not run the saved pre-bridge writer. A bridge binary deliberately exposes no `watch_on`, `unwatch_on`, or `all_events` behavior, so the rollout can preserve data without partially activating the feature.
- **Tests first:** Start with a fixture containing unknown frontmatter, run the pre-bridge binary rewrite red to demonstrate the hazard, then add bridge preservation and rollout-gate tests.
- **Gate:** `go test -race ./internal/store -run 'UnknownFrontmatter|BridgeWriter|PreBridge'`, plus the pack/release check that names the bridge floor.
- **Fence:** no `watcher_rules` feature semantics, HTTP, watch filtering, or attention behavior; this is a data-preserving bridge release.

### Task al-canonical: Persist watcher rules through canonical ticket writes

- **After:** al-bridge
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Canonical `ticket.md` round-trips `watcher_rules` in the exact additive map shape from D-AL4 while leaving the existing flat `watchers:` list unchanged. Tickets without the field retain byte-equivalent model behavior and omit it on rewrite when empty. The terminal-transition field is set only by an actual terminal status transition; later priority, labels, watcher, comment, acknowledgement, or other metadata writes preserve it.
  - **c2:** Extend create and update hub inputs to accept watch-on state additions and removals for one resolved subscriber. File-time rules apply to the authoritative filing actor; update-time rules apply to the calling actor unless an authorized explicit watcher is supported by the existing watcher policy. No request field may become actor attribution.
  - **c3:** Validate all `watch_on`/`unwatch_on` states for the ticket's effective board type under the store mutex immediately before mutation. Preserve unrelated rules and metadata settings; remove an empty rule entry; deduplicate states; make no-op updates idempotent; and refuse malformed or unknown state values before writing anything.
  - **c4:** Ordinary create/update, comment, acknowledgement, move, slug rename, merge, and reindex scan paths preserve both optional fields. Reuse the released unknown-frontmatter preservation seam from `al-bridge`; every permitted writer is bridge-or-newer before this task is enabled. Canonical Markdown is written before index/event work, and a failed store validation or write leaves no index or SSE effect.
  - **c5:** Store and hub tests cover file-time persistence, add/remove semantics, multiple subscribers, move/rename preservation, malformed state rejection, no-op behavior, terminal metadata-edit stability, and ordinary rewrites. The bridge skew suite remains a release prerequisite rather than a same-release substitute. These tests also assert that `watch_on` alone is not equivalent to silently editing `watchers`.
- **Tests first:** Start with focused store/hub round-trip and mutation tests, including a pre-implementation red run for missing fields/APIs.
- **Gate:** `go test -race ./internal/model ./internal/store ./internal/hub -run 'WatcherRule|WatchOn|WatchSubscription'`.
- **Fence:** do not add event filtering or HTTP yet.

### Task al-index: Index watcher rules losslessly and snapshot event eligibility

- **After:** al-canonical
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Bump the ephemeral SQLite schema as required by the then-current version and add a normalized `watcher_rules_json` projection to tickets, plus any covering relation/index needed by the attention and event paths. Do not create a second canonical record or move rule state to a lifecycle-subscription sidecar/table.
  - **c2:** Every insert, live upsert, full reindex, rebuild, move, and ticket scan hydrates the complete rule map and the canonical terminal-transition timestamp. `flapboard reindex` recreates both exactly from `ticket.md`; move and alias lookup continue to resolve the destination ticket and its same values.
  - **c3:** Add a pure/helper index projection that computes destination-state and metadata rule matches for subscribers on a given ticket. The lookup is deterministic, deduplicates projects, and handles absent, empty, malformed, and legacy-null JSON fail-closed without affecting unrelated ticket visibility. Terminal attention reads the dedicated transition timestamp, never recomputes it from `ticket.updated_at` or an ephemeral event row.
  - **c4:** Add parity tests for live update versus delete/rebuild/reindex, schema migration, move, absent legacy tickets, malformed canonical YAML refusal, and per-ticket isolation. They prove a metadata-only rewrite/reindex cannot change terminal attention eligibility, and an ordinary ticket without rules serializes/indexes exactly as before.
- **Tests first:** Add focused schema/reindex/move parity tests before the projection changes.
- **Gate:** `go test -race ./internal/index -run 'WatcherRule|WatchOn|WatchSubscription|Reindex.*Watch'`.
- **Fence:** no policy, route, or CLI behavior; canonical writes remain owned by `al-canonical`.

### Task al-watch: Apply actionable defaults to project-duty watch filtering

- **After:** al-index
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add `AllEvents`/`all_events` to the event filter. In default `ForProjects` mode, `ticket.created` wakes an owner or explicit target; `comment.created` keeps today's owner/watcher/target/mention delivery and every comment from another actor remains eligible; the existing self-actor and quarantine rules stay authoritative.
  - **c2:** For `ticket.status_changed`, the hub derives the default eligible projects from `ActionableFor`: owner for `owner`, filing project for `filer`, and human-only roles are not treated as agent project delivery. Terminal states use filer eligibility plus existing terminal watchers as D-AL3 specifies. Snapshot that recipient set into the indexed event payload as additive data.
  - **c3:** For each status change, additionally snapshot concrete-state `watcher_rules` matches (after visibility/scope filtering) and allow those projects through even when the destination stage is informational. Metadata-only `ticket.updated` events are delivered in default project-duty mode only to a matching `metadata: true` rule; watcher-list acknowledgements and other passive bookkeeping remain suppressed under existing rules.
  - **c4:** `AllEvents` bypasses only the new actionable/default narrowing. It does not bypass explicit status/kind/type, scope, compartment, quarantine, actor-exclusion, or read-visibility filters. Explicit `--type` continues to opt into exact non-ticket event types (`branch.updated`, `tag.created`, `release.published`) and combines safely with project-duty filtering.
  - **c5:** Replay and live SSE use the same `EventFilter` decision, including batched events and reconnects. Filter tests cover `open -> triaged`, `triaged -> in_progress`, `in_progress -> paused`, `needs_info`, all terminal states, metadata edits, comments, all-events, explicit type filters, rule matches on one ticket, and self-actor suppression.
  - **c6:** Event payload additions are minimal additive project lists; they contain no ticket body or private comment body and do not change the stored event type. Existing unscoped and explicit-project streams remain compatible unless they are specifically using `ForProjects` actionable defaults.
- **Tests first:** Add index event-filter tests and hub snapshot tests first, including a run that demonstrates the current noisy `ForProjects` behavior fails the new expectation.
- **Gate:** `go test -race ./internal/index ./internal/hub ./internal/server -run 'ActionableWatch|WatchEvent|AllEvents|InformationalStatus|WatcherRule'`.
- **Fence:** `watched_closed` attention is owned by the next task; no CLI flag changes.

### Task al-attention: Surface and acknowledge watched terminal tickets

- **After:** al-index
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add attention reason `watched_closed` for a ticket in a built-in terminal status whose `actionable_for` includes `filer` (`resolved`, `wontfix`, or `closed` on `managed` boards; `upstreamed`, `resolved`, or `dismissed` on `external` boards) when the duty project is the filer or an existing watcher and its dedicated canonical terminal-transition timestamp is after its normal per-project watermark. The predicate never uses general `updated_at`, so a priority, labels, watchers, comment, or acknowledgement write cannot recreate an already-cleared closure. Unrelated projects, owners that are neither filer nor watcher, and transitions before the watermark do not qualify. A legacy terminal ticket with no timestamp gets no synthetic historical wake; a later real terminal status transition stamps the field and is handled normally.
  - **c2:** Evaluate `watched_closed` before the existing terminal-ticket early return in both direct attention evaluation and the blocker-aware attention path. Expand the candidate query/covering-index predicate to include terminal rows that can qualify; do not require `include_resolved` to surface this new reason. Persist and index the timestamp with the same canonical-before-SQLite ordering as ticket status.
  - **c3:** Ack/revision acknowledgement behavior already updates the project's canonical watermark; add regression coverage proving `flapboard ack` clears `watched_closed`, revision-less acknowledgement continues to clear it, and a later non-terminal-to-terminal transition surfaces it again without touching another project's watermark. Explicitly test that a post-ack metadata edit, delete/reindex cycle, and ordinary bridge-writer rewrite do not resurface it.
  - **c4:** Terminal events and `watched_closed` attention agree on filer/watcher eligibility. A comment on a terminal ticket still follows the established explicit-comment attention precedence and must not be hidden by the new terminal rule.
- **Tests first:** Add direct and blocker-aware index tests before implementation for managed (`resolved`, `wontfix`, `closed`) and external (`upstreamed`, `resolved`, `dismissed`) terminal statuses, filer/watcher eligibility, acknowledgement clearing, and query-plan/candidate inclusion.
- **Gate:** `go test -race ./internal/index ./internal/hub -run 'WatchedClosed|Attention.*Terminal|Terminal.*Attention'`.
- **Fence:** do not alter unrelated unresolved-comment, dependency, survey, or lifecycle-subscription attention ordering.

### Task al-wire: Add additive HTTP contracts for all-events and watcher rules

- **After:** al-watch, al-attention
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `GET /v1/events` accepts additive `all_events=true` (and `1`) and maps it to `EventFilter.AllEvents`; unknown/false values retain the default. Scope, authentication, trusted-proxy project isolation, and read gates run before delivery and remain unchanged.
  - **c2:** Ticket creation accepts `watch_on`; ticket PATCH and the composite changes route accept `watch_on` and `unwatch_on`. The fields use the existing bounded JSON parser and are included in the combined update's “at least one field” and partial request-maintain policy accounting where applicable.
  - **c3:** Handlers validate the authoritative target actor/project before calling the hub, resolve an explicitly named watcher only through existing update policy, and return structured `400 invalid_json`/`update_failed`/`create_failed` errors for malformed states. A failed or denied subscription edit writes nothing and emits no event.
  - **c4:** Ticket JSON exposes normalized `watcher_rules` additively to authorized readers. Existing clients ignore absent/new fields, old clients sending no fields retain current behavior, and no API route or response name is removed or renamed.
  - **c5:** Server tests cover `all_events`, false/invalid values, old request bodies, file/update/composite subscription writes, explicit watcher authorization, invalid states, read scope, and replay/live filtering parity. They also prove a requester cannot spoof another actor's subscription through JSON.
- **Tests first:** Add route and SSE filter tests before request structs/handlers are changed; run only the new test-name set red.
- **Gate:** `go test -race ./internal/server -run 'WatcherRule|WatchOn|AllEvents|ActionableWatch|WatchedClosed'`.
- **Fence:** no UI route or frontend change is required.

### Task al-cli: Make actionable watch quiet by default and expose subscription flags

- **After:** al-wire
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Project-duty `flapboard watch` sends no `all_events` query parameter by default, sends `all_events=true` for `--all-events`, and receives the hub's actionable default for ticket traffic. In that scope, keep `--actionable` as a compatibility no-op (it must not apply the old client predicate to a rule-matched event); `--all-events` wins if both are supplied. In every other scope, including `--project`, `--watcher`, `--ticket`, or `--all` without a duty scope, `--actionable` retains the exact existing filtering behavior, including passive ack and `open -> in_progress` suppression.
  - **c2:** Add repeatable/comma-separated `--watch-on` to `file`, and repeatable/comma-separated `--watch-on` and `--unwatch-on` to `update`. Parse/normalize states client-side, but retain server-side authority; map file-time values to the create `watch_on` field and update values to PATCH/composite `watch_on`/`unwatch_on` without adding a fallback request.
  - **c3:** The `--for` default, the scoped `--actionable` compatibility rule, `--all-events`, and subscription flags are documented in command help, `docs.go`, shell/schema discovery, and examples. Old hubs that ignore `all_events` cannot offer the new filtering, but the CLI must not silently switch endpoints; dedicated subscription fields remain additive and structured hub errors remain visible.
  - **c4:** CLI tests capture exact query/body shapes and verify no unrequested key is sent; cover comma/repeat input, invalid state, old JSON bodies, `--all-events`, `--actionable` inside and outside project-duty mode, comments/terminal wake, metadata suppression, and one-ticket rule isolation in an end-to-end `file` + `watch` path. Regression fixtures for `--project`, `--watcher`, `--ticket`, and `--all` without a duty scope must prove the existing `--actionable` predicate still drops passive acks/in-progress bounces exactly as before.
- **Tests first:** Add CLI parser/request-capture tests first and run their names before implementation.
- **Gate:** `go test -race ./internal/cli -run 'ActionableWatch|AllEvents|WatchOn|UnwatchOn|WatcherRule'`.
- **Fence:** preserve all existing watch cursors, attention catch-up, `--include-self`, `--exclude-actor`, and batch semantics.

### Task al-verify: Prove the settled lifecycle, round trip, and compatibility contract

- **After:** al-bridge, al-canonical, al-index, al-watch, al-attention, al-wire, al-cli
- **Seat:** verify
- **Waits on questions:** none
- **Criteria:**
  - **c1:** End-to-end, create two tickets with separate owners/filers and prove `watch --for` suppresses `open -> triaged`, `triaged -> in_progress`, `in_progress -> paused`, and priority/label metadata by default; proves comments and `needs_info`/terminal transitions wake the prescribed role; and proves `--all-events` restores each suppressed event.
  - **c2:** End-to-end, add `--watch-on in_progress` to one ticket, verify the rule in canonical `ticket.md`, delete/reopen the SQLite index, run reindex, then prove only that ticket wakes on the destination state while another ticket remains quiet. Add/remove the rule and assert idempotent canonical output and no cross-ticket leakage.
  - **c3:** Verify a filed or watched ticket's `watched_closed` attention for `resolved`, `wontfix`, and `closed` (and external `upstreamed` and `dismissed`), including a watcher path, then acknowledge it and prove both attention and a resumed `watch --for` catch-up clear it. Reclose after a new unacknowledged transition and prove it can surface again.
  - **c4:** Version-skew/security tests prove tickets without `watcher_rules` and requests without `all_events`/`watch_on` work unchanged; old-client responses are ignored compatibly; explicit rule fields cannot spoof actors or cross project scope; and `--all-events` does not bypass any authorization/read gate. Exercise the actual bridge/pre-bridge binaries: the bridge preserves populated rules and the terminal timestamp through ordinary rewrites and move; the saved pre-bridge binary fixture demonstrates why feature activation/rollback is refused unless every writer is bridge-or-newer. Exercise the rollout/pack gate with both a mixed-writer inventory and an all-bridge inventory, proving only the latter enables the feature. Run non-duty regression coverage that proves legacy `--actionable` filtering remains unchanged outside project-duty mode.
  - **c5:** Review SSE/indexed event payloads for compartment safety and body omission. Compare live and replay filtering, then run `gofmt -w` on changed Go files, focused race tests from the task gates, `git diff --check`, and changed-Markdown validation. Do not run the known-red whole-module `go-heavy` gate as a pre-commit substitute; leave unrelated repository-wide regression work to landing.
- **Tests first:** The integration criteria are executable tests, not manual checks.
- **Gate:** `go test -race ./internal/model ./internal/store ./internal/index ./internal/hub ./internal/server ./internal/cli -run 'ActionableFor|WatcherRule|WatchOn|UnwatchOn|AllEvents|ActionableWatch|WatchedClosed'`, followed by any narrowly named cases omitted by that expression; `git diff --check` and the repository Markdown checker on the changed plan.
- **Fence:** implementation fixes may touch only a preceding task's listed surfaces. Report unrelated named failures as trunk/tooling obstacles rather than changing them here.

## Delivery checks

- The `ActionableFor` table and status-specific behavior exactly match D-AL1; no human role is silently converted into an agent wake.
- Every `comment.created` remains wake-eligible by existing watcher/owner/target rules and every self-actor exclusion remains intact.
- `watch --for` is actionable by default; the escape hatch is `--all-events`/`all_events=true`, not a hidden type-specific fallback.
- `watcher_rules` is canonical, optional, normalized, independently indexed, and never replaces `watchers` or the existing semantic lifecycle-subscription sidecar. Its deployment is gated by a separately released, verified forward-preserving writer bridge; pre-bridge rollback is explicitly forbidden once populated fields exist.
- `watched_closed` is derived from canonical ticket/ack state plus a dedicated terminal-transition timestamp, is unaffected by later metadata edits, and is rebuilt losslessly after reindex.
- `--actionable` is a no-op only inside the new project-duty default; its established filtering in every other watch scope remains covered by regression tests.
- `git diff --check` is clean and this companion plan is the only changed path.

## Definition of done

Acceptance Criteria 1–6 are executable: lifecycle role metadata is complete; default watch delivery is quiet for informational transitions and metadata while preserving comments/actionable/terminal wakes; watched terminal tickets surface in attention and clear on ack without metadata edits resurfacing them; per-ticket rules persist and reindex; and skew-safe requests without the new fields continue to behave as before. The bridge rollout and restricted rollback are executable, no canonical path stores the rules only in SQLite, and no filtering path bypasses project scope or visibility.

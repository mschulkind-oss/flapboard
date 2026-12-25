---
title: "Delegated Triage Defers One Revision at a Time — Companion Build Plan"
status: accepted
stage: DECIDED
planning-actions: none
next: "Build and verify dt-model, dt-index, dt-hub, dt-wire, dt-cli, and dt-docs in dependency order, then run dt-verify"
depends-on:
  - delegated-triage-handoff.md
tags: [plan, attention, watch, defer, sse, recovery, compatibility]
summary: "Implementation plan for revision-scoped delegated-triage attention deferrals, automatic expiry recovery, and operator handoff guidance."
---

# Delegated Triage Defers One Revision at a Time — Companion Build Plan

**Status:** 2026-12-25. Planned against the accepted, decided design [`delegated-triage-handoff.md`](delegated-triage-handoff.md). The design is authoritative; this plan is the implementation breakdown, not a new decision record. The base commit `ef7b0c87f7e07a850dc3bd865563f1dbe8239e4e` already carries the end-to-end implementation and its focused tests, so later build work must reconcile with that baseline rather than recreate it or weaken its settled compatibility and concurrency contracts.

## Map

| Task | Primary paths |
| :--- | :--- |
| `dt-model` | `internal/model/deferral.go`, `internal/model/revision.go`, focused model tests |
| `dt-index` | `internal/index/deferral.go`, `internal/index/index.go`, `internal/index/event_batch.go`, focused index tests |
| `dt-hub` | `internal/hub/deferral.go`, `internal/hub/hub.go`, `internal/hub/composite.go`, `internal/hub/ticket_watch.go`, focused hub tests |
| `dt-wire` | `internal/server/deferral.go`, `internal/server/server.go`, `internal/server/projected_seq.go`, focused server tests |
| `dt-cli` | `internal/cli/defer.go`, `internal/cli/cli.go`, `internal/cli/docs.go`, focused CLI tests |
| `dt-docs` | `internal/cli/watch_liveness.go`, `skills/flapboard/`, focused watch-help/skill tests |
| `dt-verify` | focused model/index/hub/server/CLI integration and documentation checks |

## Reuse and house style

- A deferral is ephemeral and belongs to one normalized project plus one canonical ticket ID. It is never stored in `ticket.md`, comments, `project.yaml`, or another canonical sidecar.
- Reuse the opaque `TicketRevision` representation and its existing parser/classifier. A revision for another ticket, a future `read_at`, or a comment number above the ticket's state is invalid; stale-but-shape-valid revisions return a conflict with the current token.
- Keep effect-free decisions in `internal/model`. `DeferralCoversTicket` must independently require an unexpired TTL, exact `updated_at`, exact maximum comment number, and no newer relevant event sequence.
- SQLite owns persisted ephemeral rows and event advances; the Hub owns timer callbacks and an independent leaf `deferralRegistry`. `def.mu` is never held across Index, Store, or pub/sub calls and never nests inside `index.mu`, `eventMu`, or `store.mu`.
- Preserve canonical-first mutation order. Deferrals may be created, invalidated, cancelled, and expired only through the Index/Hub seams; a failed or denied canonical ticket mutation must not create a false wake.
- Catch-up suppression is server-side and applies only to `/v1/attention`. Live SSE for a newer revision, another ticket, or an unrelated project must continue immediately.
- Expiry is a recovery operation, not an acknowledgement. It atomically removes the active generation, advances the project's attention sequence with `attention.deferral_expired`, and emits one live-only `attention.pending` carrying `deferral_expired: true`.
- Keep all API and payload additions additive. A new CLI must fail closed on a plain older-hub `404`; it must never fall back to `ack`, `--skip-pending`, or client-only suppression.

## Tasks

### Task dt-model: Define revision-bound deferral validation and coverage

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add `AttentionDeferral`, additive attention-deferral visibility metadata, `AttentionDeferralExpiredEventType`, `DefaultDeferralTTL` (`5m`), and `MaxDeferralTTL` (`24h`) in `internal/model` without adding canonical YAML/JSON persistence.
  - **c2:** `ParseDeferralTTL` selects `5m` only for an omitted value and rejects explicit blank/whitespace, malformed, non-positive, and greater-than-`24h` durations with `ErrInvalidDeferralTTL`.
  - **c3:** `DeferralCoversTicket` is pure and returns true only while `now < expires_at`, `updated_at` is equal, the highest comment number is equal, and `latestRelevantSeq <= deferredSeq`; any one changed term invalidates coverage immediately.
  - **c4:** Preserve `ParseTicketRevision`, `ClassifyTicketRevision`, and `MaxCommentNumber` as the source of revision semantics. A stale exact-token classification remains distinguishable from malformed input so the Hub can return `409 revision_changed` with a current token.
  - **c5:** Focused model tests cover omitted/default TTL, every invalid TTL class, the `24h` boundary, and each independent coverage predicate under earlier, equal, and newer values.
- **Gate:** `go test -race ./internal/model -run 'DeferralTTL|DeferralCoversTicket|TicketRevision'`.
- **Fence:** no SQLite schema, Hub timer, route, or CLI behavior.

### Task dt-index: Persist, invalidate, and recover ephemeral deferrals atomically

- **After:** dt-model
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Create the additive `attention_deferrals` table with primary key `(project, ticket_id)` and the revision, sequence, timestamps, and generation columns from the design. Store only lowercased normalized project slugs and canonical ticket IDs; the table is ephemeral and `Rebuild`/`reindex` clears all rows.
  - **c2:** `ListAttentionWithOptions` applies the pure deferral predicate after normal candidate and visibility evaluation. Covered items are omitted by default and counted in `deferred_count`; `include_deferred=1` retains them with additive deferral metadata. Hidden tickets never leak through the count or metadata.
  - **c3:** Deferral creation re-verifies the ticket revision and binds the row to the current relevant event sequence under `eventMu` and the index mutex. A monotonic generation makes stale timer callbacks harmless, and a concurrent change returns `matched=false` without replacing a newer row.
  - **c4:** Every relevant ticket mutation transaction deletes invalidated deferrals in the same atomic operation, including ticket upsert, comment, move, event append, and composite batch paths. Pure acknowledgement/watcher bookkeeping that cannot change the read revision does not incorrectly invalidate a still-pending deferral.
  - **c5:** Expiry claims exactly one matching `(project, ticket_id, gen)`, re-checks revision and pending attention, deletes the row, and inserts `attention.deferral_expired` so the affected project's `LatestSeq` advances. The event remains suppressed from ordinary `--for` replay because the Hub supplies the single live-only wake.
  - **c6:** Index tests prove coverage, project-isolated invalidation, generation claims, event-sequence advancement, direct/audience projected sequence behavior, clean reindex, and no canonical Markdown changes.
- **Gate:** `go test -race ./internal/index -run 'Deferral|Attention.*Deferred|DeferralExpired'`.
- **Fence:** no HTTP policy or operator-facing command; canonical store writes remain unchanged.

### Task dt-hub: Coordinate create, cancellation, timer expiry, and restart recovery

- **After:** dt-index
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Implement `Hub.DeferTicketAttention` as revision/TTL validation, scoped ticket resolution, current-attention lookup, and atomic persisted upsert. Return `deferred: false` with `no_pending_attention` when the ticket is already clear; return the authoritative stale-token conflict otherwise.
  - **c2:** Maintain one generation-checked `time.AfterFunc` entry per `(project, ticket)` in a process-local `deferralRegistry`. Its mutex is a leaf lock, callback claims are idempotent, renewal stops the old timer, and Hub close stops timers without deleting persisted rows.
  - **c3:** On expiry, atomically claim the persisted generation and publish one live-only `attention.pending` (`Seq: 0`) with revision, `deferred_revision`, and `deferral_expired: true` only when attention remains. Expiry after successful acknowledgement, a terminal status, or another invalidating mutation emits nothing extra.
  - **c4:** Cancel an active deferral explicitly and after worker success. Revision-bound acknowledgement, ordinary acknowledgement, revision-bound comment, and a transition that clears attention cancel by the owning project without replaying phantom `attention.deferral_expired` events; ordinary ticket comments without accepted revision semantics do not invent acknowledgement.
  - **c5:** Rehydrate persisted deferrals at Hub startup: expire overdue rows immediately, arm remaining TTL for valid rows, and preserve per-project wake visibility for disconnected or cursor-advanced watchers. Stop and clear timer entries when reindex rotates the epoch.
  - **c6:** Preserve composition with secondary `watch --ticket --grace`: neither registry suppresses or deadlocks the other, a newer revision invalidates only the relevant deferral, and unrelated tickets wake immediately.
  - **c7:** Deterministic Hub tests use an injectable clock/timer to cover renew, cancel, expiry, generation races, same-second revision change, dependency invalidation, acknowledgement paths, restart, reindex, and concurrent secondary-watch behavior without sleeping.
- **Gate:** `go test -race ./internal/hub -run 'DeferTicket|Deferral|TicketWatch.*Deferr'`.
- **Fence:** expose no route or CLI syntax and do not move canonical attention or acknowledgement state into the Hub registry.

### Task dt-wire: Expose scoped additive routes, attention visibility, and projected expiry delivery

- **After:** dt-hub
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Register authenticated `POST` and `DELETE /v1/tickets/{id}/defer`. Require a canonical project actor, ticket scope/read resolution, and `ActionTicketUpdate`; cross-project and hidden IDs remain indistinguishable `404`s and project A can never defer project B's duty.
  - **c2:** Bound and decode POST JSON, map malformed revision to `400 invalid_revision`, invalid TTL to `400 invalid_ttl`, stale revision to `409 revision_changed` with the current-token explanation, and already-clear attention to `200 {"deferred":false,"reason":"no_pending_attention"}`. DELETE is idempotent and reports `cancelled: true|false`.
  - **c3:** `GET /v1/attention?include_deferred=1` exposes normalized deferral metadata additively and `deferred_count` only for readable covered items. The default response omits covered items and leaves existing clients unchanged.
  - **c4:** Add `revision` additively to catch-up and live `attention.pending` output. Route live expiry through ordinary direct and projected/audience SSE sanitization, while its persisted `attention.deferral_expired` event advances replay sequence without becoming a default replay notification.
  - **c5:** Server tests cover actor and policy failures, malformed/oversized bodies, stale revisions, include-deferred visibility, cancellation idempotence, scope isolation, and one live expiry wake with no SSE `id:` on the synthetic notification.
  - **c6:** Preserve `--type attention.deferral_expired` visibility as an additive exact event-filter choice without exposing the event to unauthorized or wrong-project audiences.
- **Gate:** `go test -race ./internal/server -run 'Defer|Deferral|Projected.*Deferr|Attention.*Expired'`.
- **Fence:** no CLI implementation and no canonical or UI model change beyond additive JSON fields.

### Task dt-cli: Add the safe defer command and attention visibility flag

- **After:** dt-wire
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add `flapboard defer <id> --revision <token> [--ttl <duration>] [--as project:<slug>/agent]` and `--cancel`, with exactly one ticket ID and mutually exclusive cancellation/revision/TTL input. Support text and unchanged JSON response modes and document the `5m` default/`24h` maximum in command usage.
  - **c2:** The new command uses only the dedicated defer routes. A bare `404` from an older hub becomes `dedicatedRouteSkewError` saying nothing was written; there is no fallback to acknowledgement, `--skip-pending`, or client-side suppression.
  - **c3:** Add `--include-deferred` to `flapboard attention` and additive `revision` handling in watch/attention output. Existing old-hub responses and old CLI behavior remain accepted.
  - **c4:** Preserve watch cursors, event/batch ordering, existing attention catch-up, and every unrelated request body. CLI tests cover validation, route shapes, old-hub skew, text/JSON output, and delegated crash recovery through an actual HTTP test hub.
- **Gate:** `go test -race ./internal/cli -run 'Defer|DelegatedTriage'`.
- **Fence:** no Hub/server policy behavior and no change to acknowledgement, `--skip-pending`, or existing watch filtering semantics.

### Task dt-docs: Teach the safe delegated-triage handoff sequence

- **After:** dt-cli
- **Seat:** docs
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Keep `flapboard watch --help`'s existing `Re-arming --once:` text and append concise guidance for turn-1 `--cursor-file`, defer by revision/TTL, and the live-stream `watch --ticket --grace` alternative.
  - **c2:** Update `skills/flapboard/SKILL.md` and its command reference to distinguish the short-lived-worker flow from the secondary live-stream flow. The skill tells operators to start the primary cursor file on turn 1, defer only the read revision before re-arming, never use premature `ack`/`--skip-pending`, and use a live ticket watcher with grace when the delegate holds a stream.
  - **c3:** Preserve the skill's exact `#### Secondary / Design Sessions` ordering and literal convention phrases, and keep `SKILL.md` at or below 8,192 bytes.
  - **c4:** No documentation may suggest that a deferral is durable canonical state or that it suppresses live SSE. It must name expiry recovery and the short-lived worker's successful acknowledgement path accurately.
  - **c5:** Focused documentation tests cover watch-help text, references, byte size, and the secondary-session convention.
- **Gate:** `go test -race ./internal/cli -run 'WatchHelp'`; run the focused root skill/convention test and a byte-count check for `skills/flapboard/SKILL.md`.
- **Fence:** `internal/cli/watch_liveness.go` and `skills/flapboard/` only; do not broaden command behavior or canonical/write contracts.

### Task dt-verify: Prove deferral recovery, compatibility, and isolation end to end

- **After:** dt-model, dt-index, dt-hub, dt-wire, dt-cli, dt-docs
- **Seat:** verify
- **Waits on questions:** none
- **Criteria:**
  - **c1:** A primary `watch --for` wakes on a pending item with revision R, defers R, and can immediately re-arm across stateless, `--since`, `--after-seq`, and `--cursor-file` modes without a duplicate wake for that revision; other tickets still wake normally.
  - **c2:** A comment, body/status update, same-second update, or dependency resolution creates a newer relevant revision and invalidates the deferral immediately. The new event wakes live watchers and no stale timer can later hide or duplicate the new attention.
  - **c3:** Worker success through revision-aware or ordinary acknowledgement/comment/status paths cancels the deferral and produces zero expiry wake and zero phantom replay. A dead worker instead produces both a live `attention.pending` expiry notification and an advanced persisted per-project sequence for offline or cursor-advanced recovery.
  - **c4:** Hub restart expires overdue rows and re-arms remaining TTLs; reindex clears deferrals, stops in-process timers, and surfaces pending attention after the epoch rotation. Shutdown stops callbacks without mutating canonical state or persisted recovery rows.
  - **c5:** Direct and projected/audience SSE, expiry replay boundaries, multi-project isolation, policy/scope checks, hidden-ticket `deferred_count`, and exact `attention.deferral_expired` filtering work across HTTP boundaries. No Project A deferral affects Project B's sequence or suppression.
  - **c6:** New client/old hub fails closed on the dedicated routes' plain `404`; old client/new hub ignores additive fields and still honors server-side catch-up suppression/expiry. No YAML, Markdown, route name, or old response field is removed or changed incompatibly.
  - **c7:** Run focused race tests for the named packages, the CLI/skill contract checks, `git diff --check`, and Markdown/plan validation. Report failures outside the touched deferral/watch paths as trunk or tooling obstacles rather than changing unrelated code.
- **Gate:** `go test -race ./internal/model ./internal/index ./internal/hub ./internal/server ./internal/cli -run 'Deferral|Deferr|DelegatedTriage|WatchHelp'`; then `tillr-item sync --check-plan docs/design/delegated-triage-handoff-plan.md --root . --json`, the focused skill/convention checks, and `git diff --check`.
- **Fence:** verification may repair only a preceding task's listed surfaces; it may not broaden into general watch, attention, policy, or canonical-store work.

## Delivery checks

- Exactly one active revision-scoped deferral exists per `(project, canonical ticket_id)`, and every newer relevant revision invalidates it immediately.
- Deferral state is strictly ephemeral, survives ordinary Hub restart in SQLite, is cleared by reindex, and never mutates acknowledgement watermarks or canonical ticket files.
- Catch-up omission, persisted expiry sequence advance, and the live-only wake compose so connected, disconnected, cursor-advanced, and restarted watchers all recover without duplicate post-ack replay.
- Expiry, cancellation, newer-revision invalidation, explicit DELETE, and timer-generation races are all idempotent and project-isolated.
- The CLI fails closed against older hubs and the operator docs distinguish non-streaming deferral from the independent live secondary-stream convention.
- `git diff --check` is clean and this companion plan is the only changed path in its documentation-only delivery.

## Definition of done

The decided behavior is executable at the model, ephemeral index, Hub timer, HTTP/SSE, and CLI documentation boundaries: one revision can be deferred without hiding unrelated or newer work; successful work cancels silently; a crashed worker recovers through TTL expiry; Hub restarts preserve bounded recovery; reindex is fail-safe; project isolation and version skew remain intact; and the skill/watch help teach the safe handoff sequence.

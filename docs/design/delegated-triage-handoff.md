---
title: "Delegated triage defers one revision at a time — and recovers automatically when a worker dies"
status: accepted
stage: DECIDED
date: 2026-12-25
next: "Complete — delegated-triage docs (SKILL.md, watch --help) and revision-scoped attention deferrals (FLAPBOARD-42) implemented"
---

# Delegated triage defers one revision at a time — and recovers automatically when a worker dies

**Status:** 2026-12-25. Design settled and implemented against `0900ff8`; zero open questions.

> **In short.** A parent `watch --for` loop can hand an `incoming_open` (or any pending attention) ticket to a short-lived worker and immediately re-arm by recording a TTL-bounded, revision-scoped **attention deferral** in ephemeral SQLite instead of using `--skip-pending` or premature `ack`. If the worker handles and acknowledges the ticket, the deferral cancels silently; if any newer revision or other ticket arrives, the parent wakes immediately; if the worker dies without handling it, expiry bumps the project's attention sequence and re-emits `attention.pending` so even a disconnected or `--cursor-file` watcher recovers automatically.

**Why it matters.** Without a revision-scoped deferral, a parent watcher delegating triage to a non-streaming worker faces a bad trade-off: re-arming without `--cursor-file` loops immediately on the unacknowledged item, while re-arming with `--cursor-file`, `--after-seq`, `--skip-pending`, or premature `ack` hides the ticket if the worker crashes (`FLAPBOARD-42`, roadmap item 3 in [roadmap.md](../roadmap.md); requested by `project:tillr/agent`).

**The shape.** Pure revision and deferral predicates in `internal/model`, an ephemeral `attention_deferrals` table and `attention.deferral_expired` event in `internal/index`, a timer-backed deferral registry in `internal/hub`, additive `POST`/`DELETE /v1/tickets/{id}/defer` routes and `/v1/attention` visibility in `internal/server`, a `flapboard defer` command in `internal/cli`, and concise handoff sequences in [SKILL.md](../../skills/flapboard/SKILL.md) and `flapboard watch --help`.

**Cost.** One ephemeral SQLite table, one ephemeral event type, two dedicated HTTP routes, additive fields on `/v1/attention` and `attention.pending`, one CLI subcommand, and updated watch documentation. Zero canonical Markdown or YAML changes.

**Start at [§3](#3-revision-scoped-deferred-wake)** — the deferral model, expiry recovery, and cursor interaction.

**Needs your ruling:** None. Every row in the [Decision Ledger](#8-decision-ledger) is the designer's or from operator request `FLAPBOARD-42` (`project:tillr/agent`), settled by Flapboard's [operating principles](../operating-principles.md) and shipped revision/watch contracts; the owner may overturn any of them.

**Reads with:** [secondary-ticket-watch-handoff.md](secondary-ticket-watch-handoff.md) (live-stream secondary suppression and grace bubble-up), [revision-bound-attention-ack.md](revision-bound-attention-ack.md) (the opaque `TicketRevision` token reused here), [agent-attention-and-duty.md](../reference/agent-attention-and-duty.md) (attention evaluation and watch filtering).

---

## 1. Two delegation modes and what breaks without deferral

Workspaces run one durable primary watcher (`flapboard watch --for <slug> --cursor-file <path> --once --json`) and delegate ticket triage in two distinct ways:

1. **Live-stream delegate:** a secondary or design session holds `flapboard watch --ticket <ID> --grace <dur> --once --json`. While connected and during `--grace` (default `15s`), [ticket_watch.go](../../internal/hub/ticket_watch.go) suppresses live events for `(project, ticket)` on the primary `--for` stream and emits a live-only `Seq: 0` `attention.pending` event if the secondary disconnects without acknowledging.
2. **Short-lived worker without a live stream:** the parent wakes on an `incoming_open` (or other pending) item, spawns a short-lived worker that reads, triages, comments/updates, and runs `ack --revision`, then exits. The parent wants to re-arm `watch --for <slug>` immediately so it stays awake for other tickets and for any follow-up reply on the delegated ticket.

Two concrete hazards motivated `FLAPBOARD-42`:

- **Stateless-to-cursor-file repeat wake.** `loadWatchCursor` in [cli.go](../../internal/cli/cli.go) treats a missing `--cursor-file` as an empty cursor. Starting turn 1 stateless and introducing `--cursor-file <path>` on turn 2 has no record of turn 1's delivered items, so `/v1/attention` catch-up immediately repeats the unacknowledged turn-1 notice.
- **No crash-safe deferral for non-streaming workers.** Without `--cursor-file` (or with `--since` alone), re-arming immediately repeats the delegated item from `/v1/attention`. With `--cursor-file` or `--after-seq`, `watchCursor.suppresses` remembers `SeenPending["<ID>:<reason>"] = LatestSeq` (or `SeenZeroSeq` for `Seq == 0`) forever within the hub's epoch, so a dead worker's ticket never wakes the parent again. Passing `--skip-pending` skips unrelated pending tickets, and calling `ack` prematurely writes canonical `acked_by` state that permanently hides the ticket if the worker crashes.

```mermaid
sequenceDiagram
    participant P as Parent watcher (watch --for)
    participant H as Flapboard Hub (SQLite + timers)
    participant W as Short-lived triage worker

    P->>H: watch --for tillr --cursor-file ... --once --json
    H-->>P: attention.pending (TILLR-42, revision R, seq 50)
    P->>H: POST /v1/tickets/TILLR-42/defer (revision R, ttl 5m)
    H-->>P: 200 deferred true, expires_at T+5m
    P->>W: Spawn worker(TILLR-42, R)
    P->>H: Re-arm watch --for tillr --cursor-file ... --once --json
    Note over H: /v1/attention suppresses (tillr, TILLR-42) while at R and before T+5m
    alt Worker succeeds
        W->>H: ack --revision R (or update status out of open)
        Note over H: Deletes deferral row and cancels timer
    else Newer revision arrives
        Note over H: Deletes deferral row and live SSE wakes parent immediately
    else Worker crashes and TTL expires at T+5m
        Note over H: Atomic tx deletes deferral and inserts attention.deferral_expired (seq 53)
        H-->>P: Live attention.pending (Seq 0, deferral_expired true)
        Note over P: If parent was offline, next /v1/attention sees LatestSeq 53 above cursor
    end
```

---

## 2. Documented delegated-triage handoff sequences

Part 1 of `FLAPBOARD-42` updates two operator-facing surfaces without changing existing behavior:

### 2.1 `skills/flapboard/SKILL.md`

Section 5 of [SKILL.md](../../skills/flapboard/SKILL.md) documents the full delegated-triage handoff sequence alongside the primary loop and secondary-session guidance (with extended examples in [commands-and-conventions.md](../../skills/flapboard/references/commands-and-conventions.md)):

1. **Primary watcher from turn 1:** start the primary loop with `--cursor-file <path>` on turn 1 (`flapboard watch --for <slug> --cursor-file <path> --once --json`) so subsequent turns never suffer a stateless-to-cursor-file repeat wake.
2. **Short-lived worker (no live stream):** before re-arming, defer the specific revision with `flapboard defer <ID> --revision <token> --ttl <dur> --as project:<for_project>/agent`, then immediately re-arm the primary watcher without `--skip-pending` or premature `ack`.
3. **Live-stream delegate (secondary/design session):** keep `#### Secondary / Design Sessions` immediately after `#### Independent watcher loop`, naming `flapboard watch --ticket <ID> --grace <dur> --once --json` when a delegate holds a live stream (`--grace` sets the `--once` re-arm bubble-up window, default `15s`).

**Hard constraints on [SKILL.md](../../skills/flapboard/SKILL.md):**

- [briefing_test.go](../../briefing_test.go) enforces an **8,192-byte** hard cap on [SKILL.md](../../skills/flapboard/SKILL.md).
- [skill_secondary_convention_test.go](../../skill_secondary_convention_test.go) requires the exact heading `#### Secondary / Design Sessions` after `#### Independent watcher loop`, the four literal phrases (`same project identity`, `never run the broad \`--for\` stream`, `flapboard watch --ticket <ID> --once --json`, `flapboard ack <ID>`), and no line mentioning both `secondary` and `watch --for` without `never`.

### 2.2 `flapboard watch --help`

`cmdWatch` ([watch_liveness.go](../../internal/cli/watch_liveness.go) / [cli.go](../../internal/cli/cli.go)) preserves `Re-arming --once:` verbatim and appends a concise `Delegated triage:` note covering turn-1 `--cursor-file`, `flapboard defer <ID> --revision <token> --ttl <dur>`, and `flapboard watch --ticket <ID> --grace <dur> --once --json`.

---

## 3. Revision-scoped deferred wake

### 3.1 Definitions

- **Attention deferral** *(coined here)*: an ephemeral, TTL-bounded record for one `(project, canonical ticket_id)` bound to a specific [TicketRevision](../../internal/model/revision.go) (`updated_at`, `comment_num`) and ticket event sequence (`deferred_seq`). While active and matching, it omits `(project, ticket_id)` from `/v1/attention` catch-up without mutating canonical Markdown or suppressing live SSE events.
- **Deferral expiry wake** *(coined here)*: the atomic recovery action when an active deferral reaches `expires_at` while the ticket still has unacknowledged attention for `project` at the deferred revision. It persists an ephemeral `attention.deferral_expired` event (advancing that project's `LatestSeq` for the ticket) and publishes one live-only `attention.pending` event (`Seq: 0`).
- **Revision** (defined in [revision-bound-attention-ack.md](revision-bound-attention-ack.md)): `<ticket ID>~<updated_at RFC3339Nano>~c<highest comment number>~<read_at RFC3339Nano>`.

### 3.2 State ownership and the one-writer rule

Deferral state is strictly **ephemeral** (never written to `ticket.md` or `comments/*.md`). It has two coordinated layers, each with a single writer:

1. **Ephemeral SQLite table `attention_deferrals` in `flapboard.db` — written only by `Index` (`internal/index`), called only through `Hub` (`internal/hub`):**
   - Primary key: `(project, ticket_id)` where `project` is the lowercased canonical project slug and `ticket_id` is the canonical ticket ID.
   - Columns: `project`, `ticket_id`, `revision`, `updated_at`, `comment_num`, `deferred_seq`, `deferred_at`, `expires_at`, `gen`.
   - Strictly ephemeral: cleared on `flapboard reindex`. Losing deferrals on reindex is fail-safe: the epoch rotates and `/v1/attention` surfaces every unacknowledged ticket immediately.
   - Additive schema: created via `CREATE TABLE IF NOT EXISTS attention_deferrals (...)` during index open, so rolling back to an older hub binary that opens the same `flapboard.db` is harmless.
2. **In-process timer registry `deferralRegistry` — written only by `Hub` (`internal/hub`) under its own leaf mutex `def.mu`:**
   - Tracks one `time.AfterFunc` timer (injectable fake timer in tests) and `gen uint64` per `(project, ticket_id)`.
   - **Lock-ordering invariant:** `def.mu` is never held across any `Index`, `Store`, or pub/sub call, and never nests inside `index.mu`, `eventMu`, or `store.mu`.
3. **Canonical store (`MarkdownStore`):** never reads or writes deferral state.

### 3.3 Pure decision logic vs. effectful shell

Pure classification and eligibility rules live in `internal/model`:

- **Token parsing and classification:** `model.ParseTicketRevision`, `model.ClassifyTicketRevision`, and `model.MaxCommentNumber` ([revision.go](../../internal/model/revision.go)).
- **TTL validation (`model.ParseDeferralTTL`):** default **`5m`** (`DefaultDeferralTTL`), maximum **`24h`** (`MaxDeferralTTL`). Rejects explicit empty/whitespace `""`, malformed Go durations, `ttl <= 0`, and `ttl > 24h` with `model.ErrInvalidDeferralTTL` (`400 invalid_ttl`).
- **Deferral match predicate (`model.DeferralCoversTicket`):**

  ```text
  DeferralCoversTicket ==
      now.Before(d.ExpiresAt)
      AND updatedAt.Equal(d.UpdatedAt)
      AND maxCommentNum == d.CommentNum
      AND latestRelevantSeq <= d.DeferredSeq
  ```

  Any single false term means the deferral no longer covers the ticket: `/v1/attention` surfaces the item immediately even if a background timer has not yet fired.

### 3.4 Lifecycle: create, suppress, invalidate, cancel, and expire

- **Create / Renew (`Hub.DeferTicketAttention`, `POST /v1/tickets/{id}/defer`):** validates `revision` and `ttl`, classifies `revision` against canonical ticket + comments (`400 invalid_revision` or `409 revision_changed` carrying current revision), verifies `(project, ticket_id)` currently has open attention (`200 {"deferred": false, "reason": "no_pending_attention"}` if already clear), atomically re-verifies revision and inserts the row under `eventMu` with monotonic `gen`, then arms the in-process timer.
- **Suppress (`/v1/attention` only — never live SSE):** `ListAttentionWithOptions` checks `DeferralCoversTicket`; default omits covered items and counts them in `deferred_count` (after read gates), while `include_deferred=1` retains them with `deferral` metadata. Live SSE is never suppressed so newer revisions and other tickets wake immediately.
- **Invalidate:** SQLite mutations (`UpsertTicketAndEvent`, `AddCommentAndEvent`, `MoveTicketAndEvent`, `AppendEvent`, `CommitBatchPair`) delete invalidated deferrals inside the same transaction; `Hub` stops matching in-process timers after commit.
- **Cancel (`DELETE /v1/tickets/{id}/defer`):** deletes `(project, ticket_id)`, stops its timer, and returns `200 {"cancelled": true|false}`.
- **Expire (`Hub.expireDeferral`):** atomically claims `(project, ticket_id, gen)` in SQLite, re-verifies the ticket is still at the deferred revision/sequence, inserts `attention.deferral_expired` (advancing per-project `LatestSeq` in both direct and audience-projected modes while suppressed from default `--for` SSE replay), and publishes one live-only `attention.pending` (`Seq: 0`, `deferral_expired: true`, `deferred_revision`, `revision`).

### 3.5 Hub restart, reindex, and composition with secondary `--ticket` watches

- **Hub restart:** `Hub.rehydrateDeferrals` expires overdue persisted rows immediately (advancing `LatestSeq` for reconnecting watchers) and arms remaining-TTL timers for unexpired rows.
- **Hub `flapboard reindex`:** clears `attention_deferrals` and in-process timers and rotates `epoch`.
- **Hub shutdown:** stops in-process timers cleanly without deleting persisted SQLite rows.
- **Composition with secondary `watch --ticket --grace`:** independent and deadlock-free.

---

## 4. Wire and CLI surface

- **Additive `revision`:** `model.AttentionItem.Revision` and `watch --json` `attention.pending` (catch-up, live expiry, and secondary bubble-up) carry `"revision": "<token>"`.
- **Routes:** `POST /v1/tickets/{id}/defer` and `DELETE /v1/tickets/{id}/defer` behind `requireAuth`, `requireActor`, canonical project actor check (`400 invalid_actor`), `checkTicketInScope`, and `ActionTicketUpdate` policy enforcement.
- **Visibility:** `GET /v1/attention?include_deferred=1`, additive `deferred_count` (gated by read visibility), `flapboard attention --include-deferred`, and `--type attention.deferral_expired`.
- **CLI:** `flapboard defer <id> --revision <token> [--ttl <duration>]` and `flapboard defer <id> --cancel`, failing closed on plain-404 hub skew via `dedicatedRouteSkewError`.

---

## 5. Backwards compatibility and skew matrix

| Client | Hub | Behavior |
| :--- | :--- | :--- |
| Old CLI | New hub | Existing `watch`, `attention`, `show`, `ack`, `comment` ignore additive `revision`, `deferred_count`, and `deferral_expired` fields. Old `watch --for` automatically honors server-side deferral suppression and receives live `attention.pending` on expiry. |
| New CLI `watch` / `attention` | Old hub | Old hub ignores `?include_deferred=1`. `watch` behaves identically to before. |
| New CLI `flapboard defer` | Old hub | Old hub returns plain `404` (no error code); CLI fails closed via `dedicatedRouteSkewError` ("nothing was written"). Zero fallback to `ack` or `--skip-pending`. |
| Hub upgrade / rollback | Shared store | Zero canonical Markdown or YAML changes. `attention_deferrals` is an additive table in ephemeral `flapboard.db` ignored by older hubs and cleanly cleared on `flapboard reindex`. |

---

## 6. Forbidden behaviors

1. Never persist deferral state in canonical Markdown or mutate `acked_by` / `seen_comments` on `defer`.
2. Never suppress live SSE events for newer revisions or unrelated tickets because of an attention deferral.
3. Never silently fall back to `ack`, `--skip-pending`, or client-only deferral when the hub lacks `/v1/tickets/{id}/defer`.
4. Never let Project A's deferral or expiry suppress or raise Project B's `LatestSeq` on a shared ticket, or leak unreadable tickets via `deferred_count` or `attention.deferral_expired`.
5. Never hold `def.mu` while acquiring `index.mu`, `eventMu`, or `store.mu` (or vice versa).
6. Never exceed 8,192 bytes in [SKILL.md](../../skills/flapboard/SKILL.md) or break [skill_secondary_convention_test.go](../../skill_secondary_convention_test.go).

---

## 7. Verification criteria

Verified via real HTTP/SSE/CLI boundaries under `go test -race` and `-tags bridge_only`:

1. Handoff docs & help (`SKILL.md` ≤ 8,192 bytes, secondary convention tests, `watch --help` tests).
2. Immediate re-arm without duplicate wakes across stateless, `--since`, `--after-seq`, and `--cursor-file`.
3. Unrelated ticket wakes immediately while deferred ticket remains suppressed until TTL.
4. Newer revision (comment, status/body update including same-second, dependency resolution) invalidates deferral and wakes immediately.
5. Worker crash recovery emits live `attention.pending` (`deferral_expired: true`) AND advances per-project `LatestSeq` for disconnected / cursor-advanced / post-reindex `Seq == 0` watchers.
6. Worker success (`ack`, `ack --revision`, `comment --revision`, status transition out of `open`) cancels deferral with zero extra wakes and zero phantom SSE replays.
7. Hub restart rehydrates remaining TTL and fires overdue rows immediately; `flapboard reindex` clears deferrals cleanly.
8. Validation, scope, project isolation, `--include-deferred` visibility, and plain-404 version-skew refusal.

---

## 8. Decision Ledger

All rows below are designer decisions or settled from operator request `FLAPBOARD-42` (`project:tillr/agent`); none is an owner ruling, and the owner may overturn any of them.

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D-DT1 | Document turn-1 `--cursor-file`, `flapboard defer --revision --ttl`, and live-stream secondary `watch --ticket --grace` in `SKILL.md` (within its 8,192-byte budget) and `flapboard watch --help` (operator request `FLAPBOARD-42`). | 2026-12-25 | [§2](#2-documented-delegated-triage-handoff-sequences) | Built |
| D-DT2 | Store revision-scoped deferrals in an ephemeral SQLite table (`attention_deferrals`) with in-process timers rehydrated on hub startup — never in canonical Markdown — so deferrals survive hub restarts, clear cleanly on `reindex`, and preserve rollback compatibility (designer). | 2026-12-25 | [§3.2](#32-state-ownership-and-the-one-writer-rule) | Built |
| D-DT3 | Reuse the opaque `TicketRevision` token (`FLAPBOARD-32`) plus `deferred_seq` for exact revision matching (catching same-second updates and dependency resolutions); add additive `revision` to `AttentionItem` and `attention.pending` (designer). | 2026-12-25 | [§3.3](#33-pure-decision-logic-vs-effectful-shell), [§4](#4-wire-and-cli-surface) | Built |
| D-DT4 | On expiry, atomically delete the deferral and insert an ephemeral `attention.deferral_expired` event (per-project `LatestSeq` bump, filtered from default `--for` SSE replay) followed by one live-only `attention.pending` (`Seq: 0`, `deferral_expired: true`) so both live and cursor-advanced/offline watchers recover with zero phantom replays after ack (designer). | 2026-12-25 | [§3.4](#34-lifecycle-create-suppress-invalidate-cancel-and-expire) | Built |
| D-DT5 | Expose dedicated additive routes `POST`/`DELETE /v1/tickets/{id}/defer` and CLI `flapboard defer <ID> --revision <token> [--ttl <dur>]` / `--cancel` (default TTL `5m`, max `24h`, `409 revision_changed` on stale revision, `200 deferred: false` when already clear, plain-404 skew refusal via `dedicatedRouteSkewError`) (designer). | 2026-12-25 | [§4](#4-wire-and-cli-surface) | Built |
| D-DT6 | Ship operator visibility in the same change via `GET /v1/attention?include_deferred=1`, additive `deferred_count`, `flapboard attention --include-deferred`, and `--type attention.deferral_expired` (designer). | 2026-12-25 | [§4](#4-wire-and-cli-surface) | Built |

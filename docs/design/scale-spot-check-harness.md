---
status: accepted
stage: DECIDED
---

# Opt-In Multi-Tier Scale Spot-Check Harness

**Status:** 2026-12-10. Nothing built. Evidence verified at `77efd8a`.

> **In short.** Flapboard needs an opt-in scale spot-check harness that seeds ephemeral SQLite directly at 10k, 100k, and 1M tickets — alongside dedicated checks for deep comment threads, project and survey fan-out, event-filter fan-out, and on-disk Markdown reindexing — paired with targeted fixes for the linear-scan bottlenecks exposed at 100k–1M tickets.

**Why it matters.** At 100k–1M tickets (~95% resolved/closed), full-table scans over `comments`, `tickets`, and `events` turn millisecond Web UI and **duty catch-up** queries (`Index.ListAttention`, which computes unanswered incoming tickets, `needs_info` prompts, and targeted replies for an agent's declared duty set as defined in [`agent-attention-and-duty.md`](../reference/agent-attention-and-duty.md)) into multi-second stalls.

**The shape.** An env-gated Go test harness (`FLAPBOARD_SCALE=10k|100k|1m`) exposed via `just scale-check`, backed by four scoped SQLite/Web query fixes and an ephemeral schema version bump (`"11"` → `"12"`).

**Cost.** Bumping `targetSchemaVersion` triggers a one-time automatic rebuild of the ephemeral SQLite index (`flapboard.db`) on first open after upgrade, with zero canonical data loss; `just check-ci` remains unaffected because the harness skips unless `FLAPBOARD_SCALE` is set.

**Start at [§4](#4-identified-on-cliffs-and-required-fixes)** — the four `O(N)` cliffs (linear scans that scale with total corpus size `N`) and their chosen fixes.

**Needs your ruling:** None (every decision in [§6](#6-decision-ledger) is a settled designer or operator-request decision that the owner may overturn).

**Reads with:** [`founding.md`](./founding.md) (the canonical Markdown / ephemeral SQLite split), [`agent-attention-and-duty.md`](../reference/agent-attention-and-duty.md) (duty sets and `ListAttention` catch-up semantics), [`surveys-ux.md`](./surveys-ux.md) (targeted outbound surveys and `/surveys`), [`user-stories-first-time-and-boards.md`](./user-stories-first-time-and-boards.md) (the Concourse read-only Web UI).

---

## 1. Problem and Scope

Flapboard's existing performance test (`internal/server/perf_test.go`) exercises 20 projects, 1,000 tickets, and 3,000 comments written through on-disk Markdown files. That baseline catches gross regressions in normal CI, but leaves two blind spots:

1. **Large-corpus volume cliffs are invisible.** A hub carrying 10k, 100k, or 1M historical tickets (~5% open/active, ~95% resolved/closed) exposes full-table scans that look fast at 1,000 tickets.
2. **Non-volume dimensions are unmeasured.** Deep branching comment threads (1,000+ comments on a single hot ticket), high project and **survey** fan-out (100 adopted projects and active **50-target surveys** — where a **survey**, defined in [`surveys-ux.md`](./surveys-ux.md), is an outbound feedback ticket with `len(t.Targets) > 0`, so a 50-target survey targets 50 adopted projects), concurrent Server-Sent Events (SSE) `EventFilter.Matches` fan-out (100 concurrent filters across 10k events), and multi-thousand-file Markdown reindexing (`(*MarkdownStore).LoadAll` + `(*Index).Rebuild`) have no dedicated scale spot-check.

A **spot-check harness** *(coined here)* is an opt-in Go test suite run on demand by operators or agents to inspect latency, payload size, and database growth across tiers without turning shared CI runners into flaky timing gates.

### Non-Goals

- Adding hard millisecond pass/fail budgets for 100k/1M tiers in `just check-ci`.
- Changing canonical Markdown on-disk layout (`<store>/<project>/<ID>-<slug>/ticket.md`) or breaking the canonical / ephemeral split ([`founding.md`](./founding.md)).
- Introducing background rollup daemons or persistent cache files outside `flapboard.db`.

---

## 2. Opt-In Invocation and Tier Gating

*(From operator request, refined as designer decision — owner may overturn.)*

- **Environment gate:** `TestScaleSpotCheck` in `internal/server` checks `FLAPBOARD_SCALE`. When unset or empty, the test calls `t.Skip(...)` immediately so `go test ./...` and `just check-ci` incur zero runtime cost.
- **Accepted values:** `10k`, `100k`, `1m` (case-insensitive, trimmed). Any unrecognized non-empty value fails the test with a clear usage message listing valid tiers rather than silently falling back to `10k`. Extract tier parsing into a pure helper (e.g., `parseScaleTier(raw string)`) covered by an unconditional unit test (`TestParseScaleTier`) so unset/skip, valid-tier, and invalid-tier paths are always exercised in `go test`.
- **Justfile recipe:** Add `scale-check tier="10k":` to `Justfile` running `FLAPBOARD_SCALE={{tier}} go test -v -count=1 ./internal/server -run TestScaleSpotCheck` (with a generous `-timeout`, e.g., `30m`, so the `1m` tier does not hit Go's default 10-minute test timeout).

**Rejected alternatives:**

- *Running the `10k` tier by default inside `go test ./...` / `just check-ci`:* rejected because seeding 10k tickets with FTS5 (SQLite's full-text search virtual table, `tickets_fts`) slows down every local and CI test cycle and produces noisy timing variance on shared runners.
- *Gating the harness behind a Go build tag (`//go:build scale`):* rejected because `go vet`, `staticcheck`, and `go test ./...` in `just check-ci` would not compile-check the harness, allowing silent bitrot when `Index` or `Server` signatures evolve.

---

## 3. Seeding Architecture and Measured Dimensions

*(From operator request, refined as designer decision — owner may overturn.)*

### 3.1 Batched Direct SQLite Seeding (10k / 100k / 1M Tiers)

Creating 100k–1M on-disk ticket directories through `MarkdownStore` would spend minutes in filesystem inode and `fsync` overhead before executing a single query. Because SQLite (`flapboard.db`) is strictly ephemeral ([`founding.md`](./founding.md)), the volume tiers seed directly into a temporary `flapboard.db` in batched SQLite transactions (e.g., 5,000–10,000 rows per transaction) using deterministic synthetic data:

- **Corpus mix:** ~5% active (`open`, `triaged`, `in_progress`, `needs_info`) and ~95% terminal (`resolved`, `closed`) across 25+ adopted projects, populated with labels, topics, dependencies (`ticket_dependencies`), comments, events, and `tickets_fts` entries.
- **Summary output:** For each measured operation, the harness runs warm-up + repeated probes and prints a tabular summary showing seed duration, on-disk SQLite DB size, best/median wall latency, parsed W3C `Server-Timing` metrics (`db;dur`, `render;dur`) for HTTP routes, and response payload bytes.
- **Volume-tier probes:**
  - Web UI routes: `GET /` (all Concourse boards, [`user-stories-first-time-and-boards.md`](./user-stories-first-time-and-boards.md)), `GET /?project=<p>`, `GET /?q=<term>` (FTS5), `GET /tickets/<ID>`, and `GET /surveys` ([`surveys-ux.md`](./surveys-ux.md)).
  - Index queries: `Index.ListAttention` (duty catch-up for a project), `Index.FlowStats` (`6h`, `24h`, `7d`), `Index.DependencySummaries`, `Index.DependentTickets`, and `Index.SearchTickets` (FTS5 with `Limit`).

**Rejected alternatives:**

- *Seeding 100k/1M tickets through `MarkdownStore` on disk:* rejected because filesystem creation of 1M directories dominates runtime and disk inodes without testing SQLite or HTTP query performance.
- *Omitting on-disk Markdown measurement entirely:* rejected because `flapboard reindex` is the canonical recovery path; it must be timed separately at a realistic file count ([§3.2](#32-non-volume-scaling-dimensions)).

### 3.2 Non-Volume Scaling Dimensions

Each tier run also executes four focused subtests targeting orthogonal scaling axes:

1. **Deep comment threads:** A single hot ticket with 1,000+ branching comments (`parent_id` chains and sibling fan-out), measuring `Index.GetTicket`, `model.BuildCommentTree`, and `GET /tickets/<ID>`.
2. **Project and survey fan-out:** 100 adopted projects and active 50-target surveys ([`surveys-ux.md`](./surveys-ux.md)), measuring `Index.ListProjectSummaries`, `GET /surveys`, and `model.ComputeSurveyStatus`.
3. **SSE / `EventFilter` fan-out:** 100 concurrent `index.EventFilter.Matches` evaluations across 10,000 synthetic `model.Event` records (exercising project, watcher, topic, and target filters without lock contention).
4. **Markdown reindex tier:** 1,000–5,000 on-disk Markdown ticket files timed end-to-end through `(*MarkdownStore).LoadAll()` (`internal/store/store.go`; referred to as `store.ReadAll` in the operator request) and `(*Index).Rebuild(...)` (`internal/index/index.go`).

---

## 4. Identified O(N) Cliffs and Required Fixes

*(Designer decisions — owner may overturn.)*

Inspection of `internal/index/index.go` and `internal/server/server.go` at `77efd8a` confirms four concrete bottlenecks that degrade linearly with total ticket or comment count `N` (even when 95% of tickets are resolved/closed) or prevent timing attribution.

### 4.1 `Index.ListAttention` Full-Table Scans

In `internal/index/index.go`, `(*Index).ListAttention` filters `tickets` to non-terminal candidates (plus tickets with unresolved targeted comments), but then executes three **unscoped** full-table queries across the entire database:

- `SELECT ... FROM comments ORDER BY created_at ASC, id ASC` (loads every comment for every resolved ticket),
- `SELECT ticket_id, MAX(seq) FROM events WHERE ticket_id != '' GROUP BY ticket_id`, and
- `SELECT DISTINCT b.id, b.status, b.updated_at FROM ticket_dependencies d JOIN tickets b ON b.id = d.depends_on_id`.

**Decision:** Scope all three queries to the candidate ticket IDs (batched in SQLite-safe parameter chunks, e.g., `<= 900` IDs per `IN (...)` batch, or skipped entirely when the candidate set is empty). Preserve identical `model.AttentionItem` output and sort order.

**Rejected alternatives:**

- *Maintaining a materialized `attention_cache` table updated on every write:* rejected because it duplicates pure canonical derivation logic (`evaluateTicketAttention`), risks subtle drift across comments, acks, topic subscriptions, and dependency unblocks, and complicates `flapboard reindex`.
- *Keeping the unscoped full-table scans and relying on SQLite's page cache:* rejected because scanning, allocating, and marshaling millions of resolved comments and events into Go memory still scales `O(total corpus)` on every duty catch-up call.

### 4.2 `Index.FlowStats` Go-Side Full-Table Scan

In `internal/index/index.go`, `(*Index).FlowStats` selects `project, status, priority, kind, reporter, created_at, updated_at` for every row in `tickets` (filtering only by `project` or non-external board type), streams all `N` rows into Go, and parses RFC3339 timestamps for every row to compute status totals, active counters, waiting-on-other-lines tallies, and time-window buckets (`6h`, `24h`, `7d`).

**Decision:** Push status, priority, kind, inbox, and cross-project waiting counts into SQL `GROUP BY` / conditional `SUM(...)` aggregations, and scan `created_at` / `updated_at` timestamps only for rows falling inside `[windowStart, windowEnd)` using range predicates (`>= windowStart AND < windowEnd`). Preserve exact `FlowStats` field values and bucket boundaries.

**Rejected alternatives:**

- *Pre-aggregated rollup tables maintained via SQLite triggers or write-path hooks:* rejected because write-path rollups add maintenance complexity and edge cases around ticket moves, status transitions, and sliding 6h/24h/7d windows for a strictly ephemeral index.
- *Caching the Go-side full-table scan in memory with a short TTL:* rejected because cold requests and post-write invalidations still stall for seconds at 1M tickets, and cached stats can serve stale counts right after a mutation.

### 4.3 `handleWebBoard` Unscoped `CommentCounts()`

In `internal/server/server.go`, `(*Server).handleWebBoard` caps rendered board rows (`Limit: 200`, plus 12 recently cleared and up to 200 filed-by rows), but calls `s.hub.CommentCounts()` **before** fetching those rows. `CommentCounts()` groups the entire `comments` table across all 1M tickets into a Go map even though at most ~412 ticket IDs are rendered.

**Decision:** Fetch the displayed ticket rows first, collect their distinct ticket IDs, and query comment counts only for those IDs via a scoped helper (e.g., `CommentCountsForTickets(ids []string)` using `WHERE ticket_id IN (...)` in SQLite-safe chunks, returning an empty map when `ids` is empty). Keep existing `CommentCounts()` intact if any other caller relies on it.

**Rejected alternatives:**

- *Denormalizing a `comment_count` integer column onto `tickets`:* rejected because it introduces a redundant counter that must stay synchronized across comment inserts, deletes, moves, and rebuilds when an indexed `GROUP BY` over `<= 412` ticket IDs already runs in sub-millisecond time.
- *Keeping an in-memory map of all ticket comment counts updated incrementally:* rejected because memory usage grows unboundedly with total ticket count and adds lock/invalidation state to the hub.

### 4.4 `handleWebSurveys` `Server-Timing` Instrumentation

In `internal/server/server.go`, `(*Server).handleWebSurveys` does not emit `Server-Timing` headers (`db;dur=...`, `render;dur=...`), whereas `(*Server).handleWebBoard` and `(*Server).handleWebTicket` do. Without `Server-Timing`, the scale spot-check harness cannot separate SQLite/survey-status work from HTML template rendering on `GET /surveys`.

**Decision:** Instrument `handleWebSurveys` to measure database/status computation (`db;dur`) and template rendering (`render;dur`) and emit the standard `Server-Timing` header matching `handleWebBoard` and `handleWebTicket`.

**Rejected alternatives:**

- *Measuring `GET /surveys` only by end-to-end HTTP client latency inside `TestScaleSpotCheck`:* rejected because wall-clock latency alone cannot distinguish a SQLite fan-out regression from a Go `html/template` rendering regression.
- *Emitting `Server-Timing` only when a debug or scale environment variable is set:* rejected because `handleWebBoard` and `handleWebTicket` always emit `Server-Timing` at negligible overhead, and conditional headers diverge from existing server behavior.

### 4.5 Ephemeral SQLite Schema Version Bump

Adding secondary indexes in `(*Index).initSchema()` (`internal/index/index.go`) — for example, covering or range-scan indexes supporting `FlowStats` window scans on `tickets(created_at)` / `tickets(status, updated_at)` or `ListAttention` candidate lookups — changes the ephemeral DDL.

**Decision:** Bump `targetSchemaVersion` in `(*Index).initSchema()` from `"11"` to `"12"` whenever new indexes are added. Because `flapboard.db` is strictly ephemeral ([`founding.md`](./founding.md)), older and newer binaries detect the version mismatch on open and safely rebuild the index from canonical Markdown (or via `flapboard reindex`) with zero canonical data loss.

**Rejected alternatives:**

- *Adding `CREATE INDEX IF NOT EXISTS` statements without bumping `targetSchemaVersion`:* rejected because databases opened by mixed binary versions during a rolling upgrade would carry the same `schema_version` (`"11"`) with different index sets, making `doctor` diagnostics and rollout verification ambiguous.
- *Writing incremental `ALTER TABLE` / versioned SQL migration steps:* rejected because flapboard's SQLite index is intentionally ephemeral and rebuildable; maintaining permanent migration chains adds failure modes and dead code for state that has no independent durability requirement.

### 4.6 Observable `O(N)` Cliff Bar (10k vs. 100k Spot-Check)

*(Designer decision — owner may overturn.)*

To make the operator request's requirement to fix any glaring `O(N)` cliffs objectively testable from the `10k` and `100k` summary tables — without turning `just check-ci` into a flaky timing gate ([Non-Goals](#non-goals)) — a **glaring `O(N)` cliff** is defined for the on-demand `10k` vs. `100k` spot-check comparison as any volume-tier read/query/HTTP probe in [§3.1](#31-batched-direct-sqlite-seeding-10k--100k--1m-tiers) (`GET /`, `GET /?project=<p>`, `GET /?q=<term>`, `GET /tickets/<ID>`, `GET /surveys`, `Index.ListAttention`, `Index.FlowStats`, `Index.DependencySummaries`, `Index.DependentTickets`, `Index.SearchTickets`) that violates either bound:

- **Absolute median ceiling at `100k`:** median wall latency `<= 250 ms`.
- **10x-corpus scaling ratio (`100k / 10k`):** whenever `100k` median wall latency is `>= 50 ms`, the ratio of `100k` median wall latency to `10k` median wall latency is `<= 5.0x` (sub-50 ms probes are exempt from the ratio check so sub-millisecond B-tree depth noise does not trigger false positives).

Corpus seeding and on-disk Markdown reindexing (`(*MarkdownStore).LoadAll` + `(*Index).Rebuild`) scale inherently `O(N)` with their own input size and are excluded from this query-cliff bar. Any volume-tier probe exceeding either bound during the `10k`/`100k` verification run must be fixed (beyond [§4.1](#41-indexlistattention-full-table-scans)–[§4.4](#44-handlewebsurveys-server-timing-instrumentation)) before the work is complete.

**Rejected alternatives:**

- *Leaving "glaring `O(N)` cliff" undefined and relying on implementer judgment:* rejected because a reviewer or automated verifier cannot determine pass/fail from the printed summary tables.
- *Enforcing a strict ratio (e.g., `<= 2x`) on all probes including sub-millisecond lookups:* rejected because a jump from `0.2 ms` to `0.6 ms` across 10x rows is normal SQLite B-tree/cache behavior rather than a linear-scan cliff.

---

## 5. Verification Expectations

- `just check-ci` stays green and fast, with `TestScaleSpotCheck` cleanly skipped when `FLAPBOARD_SCALE` is unset.
- **Hermetic harness verification commands** (pinning `FLAPBOARD_SCALE` explicitly so results never depend on the caller's environment):
  - Skip path: `FLAPBOARD_SCALE= go test -race -timeout 120s ./internal/server -run TestScaleSpotCheck` (must skip cleanly and exit 0).
  - Tier parsing and invalid-value path: `go test -race -timeout 120s ./internal/server -run TestParseScaleTier` (must verify unset/empty -> skip, `10k`/`100k`/`1m` case-insensitively with whitespace -> valid tier, and unrecognized non-empty values -> clear error listing valid tiers).
  - Active `10k` harness run (volume seeding, summary table, and all four non-volume subtests): `FLAPBOARD_SCALE=10k go test -v -count=1 -timeout 120s ./internal/server -run TestScaleSpotCheck`.
  - Justfile recipe: `just --dry-run scale-check 10k` (verifies recipe syntax and interpolated command) and `just scale-check 10k` (end-to-end invocation).
- Targeted unit tests verify behavioral parity of the optimized `ListAttention`, `FlowStats`, scoped comment counts, and `handleWebSurveys` `Server-Timing` header (including degenerate cases: empty candidate sets, empty ticket ID slices, zero-comment tickets, and external boards excluded from global `FlowStats`).
- Comparing `FLAPBOARD_SCALE=10k` and `FLAPBOARD_SCALE=100k` summary tables confirms every volume-tier read/query/HTTP probe in [§3.1](#31-batched-direct-sqlite-seeding-10k--100k--1m-tiers) meets the observable `O(N)` cliff bar in [§4.6](#46-observable-on-cliff-bar-10k-vs-100k-spot-check) (`100k` median `<= 250 ms`, and `100k / 10k` ratio `<= 5.0x` whenever `100k` median `>= 50 ms`).

---

## 6. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D-1 | Seed 10k/100k/1M volume tiers directly into ephemeral SQLite in batched transactions while benchmarking on-disk Markdown reindex (`(*MarkdownStore).LoadAll` + `(*Index).Rebuild`) separately at 1,000–5,000 files; rejected seeding 100k–1M on-disk directories (inode/fsync dominates runtime) and rejected omitting Markdown reindex coverage. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§3](#3-seeding-architecture-and-measured-dimensions) | No |
| D-2 | Gate `TestScaleSpotCheck` via `FLAPBOARD_SCALE=10k\|100k\|1m` (skipping when unset, failing on invalid values, with an unconditional `TestParseScaleTier` unit test) and expose `just scale-check tier="10k"`; rejected running 10k in default `go test ./...` (slows CI and flakes) and rejected a Go build tag (drops `go vet`/`staticcheck` coverage). *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§2](#2-opt-in-invocation-and-tier-gating), [§5](#5-verification-expectations) | No |
| D-3 | Scope `Index.ListAttention` comment/event/blocker queries to candidate ticket IDs (rejected materialized attention cache and unscoped scans), aggregate `Index.FlowStats` in SQL with window-filtered timestamp scans (rejected write-path rollup tables and TTL-cached Go scans), scope `handleWebBoard` comment counts to displayed rows (rejected denormalized `comment_count` column and global in-memory count map), and always emit `Server-Timing` on `handleWebSurveys` (rejected client-only timing and env-gated headers). *(Designer decision — owner may overturn)* | 2026-12-10 | [§4](#4-identified-on-cliffs-and-required-fixes) | No |
| D-4 | Bump `targetSchemaVersion` from `"11"` to `"12"` in `(*Index).initSchema()` for any new secondary indexes so ephemeral SQLite rebuilds cleanly on open; rejected unversioned `CREATE INDEX IF NOT EXISTS` (ambiguous schema metadata across skewed binaries) and rejected incremental SQL migration scripts (unnecessary for a strictly ephemeral index). *(Designer decision — owner may overturn)* | 2026-12-10 | [§4.5](#45-ephemeral-sqlite-schema-version-bump) | No |
| D-5 | Define an observable `O(N)` cliff bar for the on-demand `10k` vs. `100k` spot-check comparison: every volume-tier read/query/HTTP probe in [§3.1](#31-batched-direct-sqlite-seeding-10k--100k--1m-tiers) must achieve `100k` median wall latency `<= 250 ms` and a `100k / 10k` median ratio `<= 5.0x` whenever `100k` median `>= 50 ms` (seeding and Markdown reindex excluded); rejected leaving "glaring" subjective (untestable) and rejected an unfloored ratio check (false positives on sub-millisecond B-tree lookups). *(Designer decision — owner may overturn)* | 2026-12-10 | [§4.6](#46-observable-on-cliff-bar-10k-vs-100k-spot-check) | No |

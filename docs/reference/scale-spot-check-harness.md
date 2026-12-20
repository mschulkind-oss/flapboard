---
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: b1e3f61
covers:
  - internal/server/scale_test.go
  - internal/server/cputime_unix_test.go
  - internal/server/cputime_other_test.go
  - internal/server/server.go
  - internal/index/index.go
  - internal/hub/hub.go
  - Justfile
tags:
  - scale
  - performance
  - sqlite
  - testing
---

# Opt-In Multi-Tier Scale Spot-Check Harness

**Status:** Verified 2026-12-20 against `b1e3f61`.

Flapboard provides an opt-in Go scale spot-check harness (`TestScaleSpotCheck`, invoked via `just scale-check`) that seeds ephemeral SQLite directly at `10k`, `100k`, and `1m` tickets alongside four non-volume scaling subtests (deep comment threads, project and survey fan-out, concurrent Server-Sent Events (SSE) event-filter fan-out, and on-disk Markdown reindexing), paired with scoped SQLite/Web queries and covering indexes that keep duty catch-up, flow metrics, and Concourse board/survey rendering off linear full-table scans.

| Component | Lives in |
| :--- | :--- |
| Tier parser, volume seeding, probes, and non-volume subtests | `internal/server/scale_test.go` (`parseScaleTier`, `TestParseScaleTier`, `seedScaleIndex`, `TestScaleSpotCheck`, `formatScaleTable`, `TestFormatScaleTableCPUColumns`); per-run process CPU time (`processCPUTime`) in `internal/server/cputime_unix_test.go` (`TestProcessCPUTimeAdvances`) and `internal/server/cputime_other_test.go` (non-unix stub) |
| Opt-in `just` recipe | `Justfile` (`scale-check`) |
| Continuous integration (CI) 1,000-ticket Markdown performance baseline | `internal/server/perf_test.go` (`seedLargeHub`, `TestWebScale1000Tickets`, `writeTicketMD`) |
| Ephemeral schema, covering/partial indexes, scoped attention, cached/windowed flow stats, scoped comment counts | `internal/index/index.go` (`initSchema`, `attentionTicketsQuery`, `ListAttention`, `FlowStats`, `statusCounts`, `reporterCounts`, `CommentCountsForTickets`, `Rebuild`) |
| Hub comment-count delegation | `internal/hub/hub.go` (`CommentCountsForTickets`, `CommentCounts`) |
| Scoped board comment counts and `Server-Timing` instrumentation | `internal/server/server.go` (`handleWebBoard`, `fillCommentCounts`, `handleWebTicket`, `handleWebSurveys`, `formatServerTiming`) |
| Canonical Markdown directory layout and full reindex loader | `internal/store/store.go` (`CreateTicket`, `LoadAll`) |

**Reads with:** [`founding.md`](../design/founding.md) (canonical Markdown / ephemeral SQLite split), [`agent-attention-and-duty.md`](./agent-attention-and-duty.md) (duty sets and `ListAttention` catch-up semantics), [`survey-pause-and-lifecycle.md`](./survey-pause-and-lifecycle.md) (survey data model and `/surveys` lifecycle tabs), [`surveys-ux.md`](../design/surveys-ux.md) (targeted outbound surveys and `/surveys`), [`multi-project-boards-and-onboarding.md`](./multi-project-boards-and-onboarding.md) (the Concourse multi-project Web UI board and default active statuses).

---

## Vocabulary

- **Spot-check harness** *(coined here)*: An opt-in Go test suite run on demand by operators or agents to inspect latency, payload size, and database growth across tiers without turning shared CI runners into flaky timing gates.
- **Canonical Markdown and ephemeral SQLite:** `ticket.md` files with [YAML](https://yaml.org/spec/1.2.2/) frontmatter written atomically under `<store>/<project>/<ID>-<slug>/ticket.md` by `MarkdownStore` (`internal/store/store.go`) as the single source of truth, paired with the rebuildable [SQLite](https://www.sqlite.org/) index (`flapboard.db`) managed by `Index` (`internal/index/index.go`) and defined in [`founding.md`](../design/founding.md).
- **FTS5:** SQLite's [Full-Text Search 5](https://www.sqlite.org/fts5.html) virtual table engine (`tickets_fts` in `internal/index/index.go`).
- **RFC 3339:** The Internet date and time timestamp format defined in [RFC 3339](https://datatracker.ietf.org/doc/html/rfc3339) (`time.RFC3339` in Go), stored as UTC text in `created_at` and `updated_at` so lexical SQL comparisons match chronological order.
- **Server-Timing:** The World Wide Web Consortium (W3C) [Server Timing](https://www.w3.org/TR/server-timing/) HTTP response header (`db;dur=...`, `render;dur=...`, `total;dur=...`) formatted by `formatServerTiming` (`internal/server/server.go`).
- **Server-Sent Events (SSE):** The HTTP event-streaming protocol defined by the [WHATWG HTML Server-Sent Events specification](https://html.spec.whatwg.org/multipage/server-sent-events.html), whose live filter matching is exercised by `index.EventFilter.Matches` (`internal/index/index.go`).
- **WAL:** SQLite's [Write-Ahead Logging](https://www.sqlite.org/wal.html) journal mode (`flapboard.db-wal`), whose size is summed with `flapboard.db` in volume-tier output.
- **Duty project and attention queue (`ListAttention`):** Defined in [`agent-attention-and-duty.md#vocabulary`](./agent-attention-and-duty.md#vocabulary); `Index.ListAttention` (`internal/index/index.go`) derives unanswered incoming tickets, `needs_info` prompts, targeted replies, and survey wakes for an agent's declared duty projects.
- **Survey (targeted survey):** A ticket with non-empty `targets` (`model.Ticket` in `internal/model/model.go`) requesting responses from adopted projects, defined in [`survey-pause-and-lifecycle.md#vocabulary`](./survey-pause-and-lifecycle.md#vocabulary).
- **Concourse:** Flapboard's read-only multi-project Web UI board served at `/` by `handleWebBoard` (`internal/server/server.go`), documented in [`multi-project-boards-and-onboarding.md`](./multi-project-boards-and-onboarding.md).
- **`O(N)` cliff:** A linear-scan bottleneck whose latency scales with total corpus size `N` (including terminal `resolved`/`closed` rows) rather than the active or displayed subset; for `10k` vs. `100k` spot-check comparison, the observable bar is `100k` median wall latency `<= 250 ms` and a `100k / 10k` median ratio `<= 5.0x` whenever `100k` median is `>= 50 ms`.

---

## Invariants

- **Opt-in execution with unconditional compilation and parser coverage.** `TestScaleSpotCheck` (`internal/server/scale_test.go`) has no Go build tag (verified via `rg -n '^//go:build|^// \+build' internal/server/scale_test.go`, 0 matches), so `go vet`, `staticcheck`, and `go test ./...` always compile-check it, while calling `t.Skipf` immediately when `FLAPBOARD_SCALE` is unset or whitespace-only. Unrecognized non-empty values fail fast with an error listing all valid tiers (`10k`, `100k`, `1m`), and `TestParseScaleTier` tests unset, valid, and invalid inputs unconditionally. Neither `just check-ci` nor any gate check enables `FLAPBOARD_SCALE` (verified across `Justfile` and `tools/gate/` via `rg -n 'FLAPBOARD_SCALE' Justfile tools/gate`: 1 match, exclusively in the opt-in `scale-check` recipe in `Justfile`, and 0 matches under `tools/gate/`).
- **Diagnostic-only timing output.** `TestScaleSpotCheck` prints tabular latency, `Server-Timing`, and payload-byte measurements and logs a `CLIFF?` diagnostic line when a `>= 100k` volume probe's median exceeds `250 ms`; it never fails CI on wall-clock timing variance (verified in `internal/server/scale_test.go` via `rg -n 'CLIFF\?|t\.Fatal|t\.Error' internal/server/scale_test.go`: 42 matches, consisting of 41 functional/error/count checks (including the two `t.Fatalf` calls in `TestFormatScaleTableCPUColumns`) and 1 `t.Logf("CLIFF? ...")` diagnostic line, with 0 timing-based test failures). The CPU columns (`cpu_best`, `cpu_median`) are diagnostic only: they never fail a test and do not change the `CLIFF?` line or the D-5 wall-clock bar. `TestProcessCPUTimeAdvances` lives in `cputime_unix_test.go`, so `scale_test.go` itself still carries no build tag.
- **Canonical Markdown layout preserved; volume tier stays ephemeral-only.** Canonical storage remains `<store>/<project>/<ID>-<slug>/ticket.md` (verified in `internal/store/store.go` via `rg -n 'ticketDir :=|t\.DisplayID\(\)|ticket\.md|LoadAll scans|ReadDir\(s\.root\)|readTicketDir' internal/store/store.go`: `CreateTicket` writes `filepath.Join(s.root, t.Project, t.DisplayID(), "ticket.md")` and `LoadAll` reads `<project>/<ticketdir>/ticket.md` for reindexing). In `internal/server/scale_test.go`, `seedScaleIndex` and the `volume` subtest seed directly into ephemeral SQLite without calling `MarkdownStore` ticket creation (verified across `internal/server/scale_test.go` via `rg -n 'MarkdownStore|\.CreateTicket\(' internal/server/scale_test.go`: 5 matches — the `newScaleHub` fixture setup plus `h.CreateTicket` in the separate `deep_comments` and `project_survey_fanout` subtests, with 0 calls in `seedScaleIndex` or `volume`).
- **No background rollup daemons or persistent cache files outside `flapboard.db`.** All query optimizations rely on SQLite secondary indexes, scoped queries, and an in-memory aggregate cache keyed on SQLite's `total_changes()` and `PRAGMA data_version` inside `Index`. Verified across non-test Go source in `internal/index/` via `rg -n --glob '*.go' --glob '!**/*_test.go' 'os\.WriteFile|os\.Create\(|os\.OpenFile|time\.NewTicker|go func' internal/index` (0 matches; `Index.Open` creates only `filepath.Dir(dbPath)` with `os.MkdirAll` and opens `dbPath` via `sql.Open("sqlite", dbPath)`), and across `internal/index internal/hub internal/server internal/store` with the same command (4 non-test matches total: 1 SSE event-filtering goroutine in `internal/hub/hub.go`, 2 heartbeat tickers and 1 dev-asset watcher goroutine in `internal/server/server.go`, and 0 rollup daemons or external cache file writers).
- **Ephemeral schema rebuild on index Data Definition Language (DDL) changes.** `(*Index).initSchema()` (`internal/index/index.go`) checks `meta.schema_version` against `targetSchemaVersion` and drops/recreates ephemeral SQLite tables on mismatch so rolling upgrades never carry ambiguous index sets under a shared schema version.

---

## Opt-In Invocation and Tier Gating

`parseScaleTier(raw string)` (`internal/server/scale_test.go`) trims whitespace and lowercases `FLAPBOARD_SCALE`:

- **Empty (`""`):** returns `skip = true`; `TestScaleSpotCheck` calls `t.Skipf`.
- **`10k`, `100k`, `1m`:** returns `10_000`, `100_000`, or `1_000_000` tickets with `skip = false`.
- **Any other non-empty value:** returns an error naming the invalid value and listing `10k`, `100k`, and `1m` without falling back.

`Justfile` exposes the opt-in entry point:

```sh
just scale-check       # defaults to 10k
just scale-check 100k
just scale-check 1m
```

The recipe runs `FLAPBOARD_SCALE={{tier}} go test -v -count=1 -timeout 30m ./internal/server -run TestScaleSpotCheck`. Normal CI retains the lighter canonical-Markdown baseline in `internal/server/perf_test.go` (`TestWebScale1000Tickets`, seeding 20 projects, 1,000 tickets, and 3,000 comments through on-disk Markdown files and reindexing).

---

## Seeding Architecture and Measured Dimensions

### Batched direct SQLite seeding (`volume` subtest)

`seedScaleIndex` (`internal/server/scale_test.go`) upserts 25 adopted projects (`proj01`–`proj25`) and bulk-loads `n` synthetic tickets directly into a temporary `flapboard.db` using `PRAGMA synchronous=OFF` in transactions of `5,000` rows:

- **Corpus mix:** 5% active (`i % 20 == 0`, cycling `open`, `triaged`, `in_progress`, `needs_info`) and 95% terminal (`resolved`, `closed`), spaced evenly across the preceding 365 days with UTC [RFC 3339](https://datatracker.ietf.org/doc/html/rfc3339) timestamps, `["scale"]` labels, cross-project `project:<slug>/agent` reporters (`i % 7 == 0`), comments (`i % 5 == 0`), [FTS5](#vocabulary) rows in `tickets_fts`, `events` rows, and `ticket_dependencies` edges (`i > 0 && i % 10 == 0`).
- **Measurement:** `scaleMeasure` executes one warm-up call followed by `5` timed runs, sorting durations to report `best` and `median`; each timed run also records process CPU time (user+sys from `getrusage(RUSAGE_SELF)`, whole process including GC and probe goroutines), reported as `cpu_best`/`cpu_median` after `median` (`-` where unavailable), and `markdown_reindex` reports the same `cpu_best`/`cpu_median` pair after each step's wall time (with one sample per step the two values are equal); parsing `db;dur` and `render;dur` from W3C [Server-Timing](#vocabulary) headers via `serverTimingRe`, and recording response payload bytes. Before the table, the subtest logs seed duration and combined `flapboard.db` + [WAL](#vocabulary) (`flapboard.db-wal`) size in MiB.
- **Volume-tier probes (14 total):**
  - HTTP Web UI view routes (the `/v1/ui/*` JSON view models the React SPA reads): `GET /v1/ui/board`, `GET /v1/ui/board?project=proj01`, `GET /v1/ui/board?q=latency`, `GET /v1/ui/tickets/<ID>`, `GET /v1/ui/surveys`.
  - Direct `Index` queries: `Index.ListAttention` (`proj01`), `Index.FlowStats` (`6h`, `24h`, `7d`), `Index.ListProjectSummaries`, `Index.OutgoingCounts`, `Index.DependencySummaries`, `Index.DependentTickets`, and `Index.SearchTickets` (`"latency"`, `Limit: 50`).

### Non-volume scaling subtests

Every `TestScaleSpotCheck` run executes four orthogonal subtests in addition to `volume`:

1. **`deep_comments`:** Creates 1 adopted project (`deep`), 1 ticket, and 1,200 branching comments (`parent_id` chains on `i % 3 == 1` and sibling fan-out on `i % 3 == 2`) via `Hub.AddComment`, measuring `Index.GetTicket` (via `Hub.GetTicket`), `model.BuildCommentTree`, and `GET /v1/ui/tickets/<ID>` (`5` runs after warm-up).
2. **`project_survey_fanout`:** Adopts 100 projects (`fan001`–`fan100`) and creates 5 active 50-target [surveys](#vocabulary), measuring `Index.ListProjectSummaries`, `GET /v1/ui/surveys`, and `model.ComputeSurveyStatus` across all 5 surveys (`5` runs after warm-up).
3. **`event_filter_fanout`:** Runs 100 concurrent goroutines evaluating `index.EventFilter.Matches` (`Projects`, `Watchers`, `Topics`, and `ForProjects` filters) over 10,000 synthetic `model.Event` records (`3` runs after warm-up) and asserts exact match counts.
4. **`markdown_reindex`:** Writes 2,000 canonical `ticket.md` files across 10 projects (`md00`–`md09`) using `writeTicketMD` (`internal/server/perf_test.go`), times `(*MarkdownStore).LoadAll()` (`internal/store/store.go`) and `(*Index).Rebuild(...)` (`internal/index/index.go`), and asserts all 2,000 tickets are reindexed.

---

## Query Optimizations, Schema Indexes, and Instrumentation

### Scoped `Index.ListAttention` (`internal/index/index.go`)

- **Candidate prefilter (`attentionTicketsQuery`):** When `includeResolved` is `false`, active tickets are narrowed in SQL using `INDEXED BY idx_tickets_attention_cand` across the duty project's relations (`project`, `reporter`, `targets_json`, `watchers_json`, `title`, `body`, `comments.author` via `idx_comments_author`, and subscribed `topics_json`), unioned with unresolved targeted comments (`idx_comments_open_targeted`). The resulting candidate IDs are materialized as `cand CROSS JOIN tickets ON tickets.id = cand.cid` so SQLite seeks `tickets` by primary key rather than performing a full table scan (verified by `TestListAttentionQueryPlanAvoidsTicketsFullScan` in `internal/index/index_test.go`).
- **Chunked secondary lookups:** `ListAttention` loads comments, latest `events.seq`, and `ticket_dependencies` blocker status/updated timestamps only for `candidateIDs`, batched via `chunkStrings(candidateIDs, sqlInChunk)` (`900` IDs per `IN (...)` query). When `candidateIDs` is empty, `chunkStrings` yields no chunks and all three queries are skipped.

### Aggregated and window-bounded `Index.FlowStats` (`internal/index/index.go`)

- **Write-stamped SQL aggregates:** Status totals come from `idx.statusCounts()` (`SELECT project, status, COUNT(*) FROM tickets WHERE kind != 'roadmap' GROUP BY project, status`) and cross-project "Waiting on Other Lines" counts come from `idx.reporterCounts()` (indexed by `idx_tickets_reporter_norm`). Both cache their small grouped results in memory keyed on `aggStampLocked()` (`total_changes()` + `PRAGMA data_version`), invalidating immediately on any write while avoiding redundant full-corpus `GROUP BY` scans across back-to-back board/survey/flow reads. In global view (`project == ""`), external boards (`BoardTypeExternal`) are excluded from totals, active tallies, windows, and waiting stats.
- **Active conditional `SUM`:** `InboxOpen`, `HighUrgent`, and `BugOpen` run as one conditional-`SUM` query over `tickets INDEXED BY idx_tickets_active` restricted to active statuses (`open`, `triaged`, `in_progress`, `needs_info`).
- **Window-bounded timestamp scans:** Created and cleared bucket queries filter `created_at >= ? AND created_at < ?` (using `idx_tickets_created`) and `status IN ('resolved','upstreamed','closed') AND updated_at >= ? AND updated_at < ?` (using `idx_tickets_status_updated`) with UTC [RFC 3339](#vocabulary) bounds, parsing only in-window rows into `6h` (12 × 30m), `24h` (24 × 1h), or `7d` (7 × 1d) buckets.

### Scoped Web board comment counts (`internal/server/server.go`, `internal/index/index.go`)

`(*Server).handleWebBoard` fetches the displayed ticket rows first (main board capped at `200`, recently cleared capped at `12`, filed-by rows capped at `200`) and then calls `s.fillCommentCounts(out)`. `fillCommentCounts` deduplicates the displayed ticket IDs and queries `s.hub.CommentCountsForTickets(ids)` → `(*Index).CommentCountsForTickets(ids)`, which executes `SELECT ticket_id, COUNT(*) FROM comments WHERE ticket_id IN (...) GROUP BY ticket_id` in `sqlInChunk` (`900`) batches and returns an empty map when `ids` is empty. Unscoped `CommentCounts()` remains available for callers needing whole-corpus counts.

### `Server-Timing` instrumentation (`internal/server/server.go`)

`handleWebBoard`, `handleWebTicket`, and `handleWebSurveys` all time database/status work (`dbDur`) and `html/template` rendering (`renderDur`) separately and set the `Server-Timing` response header via `formatServerTiming(dbDur, renderDur, totalDur)` (`db;dur=%.2f, render;dur=%.2f, total;dur=%.2f`).

### Ephemeral SQLite secondary indexes (`internal/index/index.go`)

`(*Index).initSchema()` maintains covering and partial indexes supporting board listings, flow stats, attention prefiltering, surveys, comments, events, and dependency reverse lookups (verified by `TestCoveringIndexesAndQueryPlans` in `internal/index/index_test.go`), including `idx_tickets_proj_status_updated`, `idx_tickets_updated`, `idx_tickets_proj_status`, `idx_tickets_active`, `idx_tickets_attention_cand`, `idx_tickets_created`, `idx_tickets_surveys`, `idx_tickets_reporter_norm`, `idx_tickets_status_updated`, `idx_comments_ticket_id`, `idx_comments_author`, `idx_comments_open_targeted`, `idx_events_project_seq`, `idx_events_ticket_seq`, and `idx_ticket_deps_target`.

---

## Current Values

Verified at `b1e3f61`.

| Setting / Constant | Value | Where |
| :--- | :--- | :--- |
| Scale tier env var | `FLAPBOARD_SCALE` (`""` skip; `10k`, `100k`, `1m`) | `scaleEnv`, `parseScaleTier` (`internal/server/scale_test.go`) |
| `just` recipe and timeout | `just scale-check [tier="10k"]`, `-timeout 30m` | `Justfile` (`scale-check`) |
| Volume-tier project count and SQLite seed batch | `25` projects (`proj01`–`proj25`), `5,000` rows per transaction | `TestScaleSpotCheck`, `seedScaleIndex` (`internal/server/scale_test.go`) |
| Volume-tier corpus mix | `5%` active (`open`, `triaged`, `in_progress`, `needs_info`), `95%` terminal (`resolved`, `closed`) | `seedScaleIndex` (`internal/server/scale_test.go`) |
| Probe repetitions | `1` warm-up + `5` timed runs (`3` runs for `event_filter_fanout`) | `scaleMeasure`, `TestScaleSpotCheck` (`internal/server/scale_test.go`) |
| Diagnostic `O(N)` cliff ceiling (`>= 100k`) | Median `> 250 ms` logs `CLIFF?`; `100k / 10k` bar `<= 5.0x` when `100k` median `>= 50 ms` | `TestScaleSpotCheck` (`internal/server/scale_test.go`) |
| Non-volume subtest sizes | `1,200` comments (`deep_comments`); `100` projects / `5 × 50`-target surveys (`project_survey_fanout`); `100` filters × `10,000` events (`event_filter_fanout`); `2,000` files across `10` projects (`markdown_reindex`) | `TestScaleSpotCheck` (`internal/server/scale_test.go`) |
| CI Markdown baseline (`perf_test.go`) | `20` projects, `1,000` tickets, `3,000` comments | `internal/server/perf_test.go` |
| SQLite `IN (...)` batch size | `900` (`sqlInChunk`) | `internal/index/index.go` |
| Web board row caps | `200` main rows, `12` recently cleared, `200` filed-by rows | `handleWebBoard` (`internal/server/server.go`) |
| `FlowStats` windows | `6h` (`12 × 30m`), `24h` (`24 × 1h`, default), `7d` (`7 × 1d`) | `FlowStats` (`internal/index/index.go`) |
| CPU time source | `getrusage(RUSAGE_SELF)` user+sys per timed run; `-` on non-unix | `processCPUTime` (`internal/server/cputime_unix_test.go`) |
| Ephemeral SQLite schema version | `"19"` (`targetSchemaVersion`) | `initSchema` (`internal/index/index.go`) |

---

## Settled Design Decisions

All decisions below originated from operator request or designer decisions and may be overturned by the owner.

| ID | Decision | Settled | Verified in |
| :--- | :--- | :--- | :--- |
| <a id="D-1"></a>[D-1](#D-1) | Seed `10k`/`100k`/`1m` volume tiers directly into ephemeral SQLite in batched transactions while timing on-disk Markdown reindexing (`(*MarkdownStore).LoadAll` + `(*Index).Rebuild`) in a dedicated subtest rather than creating 100k–1M on-disk directories or omitting Markdown reindex coverage | 2026-12-10 | [Seeding Architecture and Measured Dimensions](#seeding-architecture-and-measured-dimensions) (`seedScaleIndex`, `TestScaleSpotCheck` in `internal/server/scale_test.go`) |
| <a id="D-2"></a>[D-2](#D-2) | Gate `TestScaleSpotCheck` via `FLAPBOARD_SCALE=10k\|100k\|1m` (skipping when unset, failing fast on invalid values, with unconditional `TestParseScaleTier` coverage) and expose `just scale-check`, rather than running `10k` in default CI or hiding the harness behind a Go build tag | 2026-12-10 | [Invariants](#invariants), [Opt-In Invocation and Tier Gating](#opt-in-invocation-and-tier-gating) (`parseScaleTier`, `TestParseScaleTier`, `TestScaleSpotCheck` in `internal/server/scale_test.go`; `scale-check` in `Justfile`) |
| <a id="D-3"></a>[D-3](#D-3) | Scope `Index.ListAttention` comment/event/blocker queries to candidate ticket IDs, aggregate `Index.FlowStats` in SQL with window-bounded timestamp scans, scope `handleWebBoard` comment counts to displayed rows via `CommentCountsForTickets`, and always emit `Server-Timing` on `handleWebSurveys` | 2026-12-10 | [Query Optimizations, Schema Indexes, and Instrumentation](#query-optimizations-schema-indexes-and-instrumentation) (`ListAttention`, `FlowStats`, `CommentCountsForTickets` in `internal/index/index.go`; `handleWebBoard`, `fillCommentCounts`, `handleWebSurveys` in `internal/server/server.go`) |
| <a id="D-4"></a>[D-4](#D-4) | Bump `targetSchemaVersion` in `(*Index).initSchema()` whenever secondary indexes are added (originally `"11"` → `"12"`, currently `"19"`) so ephemeral SQLite rebuilds cleanly on open rather than running unversioned DDL or incremental SQL migrations | 2026-12-10 | [Invariants](#invariants), [Ephemeral SQLite secondary indexes (`internal/index/index.go`)](#ephemeral-sqlite-secondary-indexes-internalindexindexgo) (`initSchema` in `internal/index/index.go`) |
| <a id="D-5"></a>[D-5](#D-5) | Define an observable `O(N)` cliff bar for on-demand `10k` vs. `100k` volume-tier comparison (`100k` median `<= 250 ms`, and `100k / 10k` ratio `<= 5.0x` whenever `100k` median `>= 50 ms`, excluding seeding and Markdown reindex) | 2026-12-10 | [Vocabulary](#vocabulary), [Current Values](#current-values) (`TestScaleSpotCheck` in `internal/server/scale_test.go`) |
| <a id="D-6"></a>[D-6](#D-6) | Report per-run process CPU time (`getrusage(RUSAGE_SELF)` user+sys) as diagnostic `cpu_best`/`cpu_median` columns beside wall time; the D-5 bar and `CLIFF?` stay wall-clock | 2026-12-20 | [VC-2](../design/verification-cpu-cost.md#VC-2), [VC-3](../design/verification-cpu-cost.md#VC-3) (`processCPUTime` in `internal/server/cputime_unix_test.go`, `formatScaleTable` and `scaleMeasure` in `internal/server/scale_test.go`) |

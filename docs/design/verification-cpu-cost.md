---
status: accepted
stage: DECIDED
owner: mschulkind
next: "Build part cpu-measure (§3) and part fast-cpu (§4); each lands on its own"
---

# Measure CPU Time in the Scale Spot-Check Harness and Cut Duplicate Work from `just check-fast`

**Status:** 2026-12-25. Design settled against `49cfa79` (amended 2026-12-21 for [Section 4a](#4a-test-only-parallelization-and-sqlite-setup-under-vc-4)/[VC-8](#VC-8) and 2026-12-25 for [VC-5](#VC-5) against `0900ff8`); zero open questions. Part `cpu-measure` landed (`4b51c66`); part `fast-cpu` not yet built.

> **In short.** Roadmap item 1 ("Keep verification affordable") asks for two things that can each ship alone. Part `cpu-measure` adds CPU-time columns next to the wall-clock columns that the scale spot-check harness already prints. The columns are diagnostic and never fail a test. Part `fast-cpu` lowers the CPU cost of `just check-fast` by removing only work that another step of the same recipe already does on the same build variant, and records CPU and elapsed time before and after. This design names no cut in advance. If no cut passes that test, `Justfile` stays as it is and a single documentation commit records the baseline measurements and ruled-out cuts under [§4](#4-part-fast-cpu) of this document. Neither part drops a check, a test, a package, a flag such as `-race`, or a vet or staticcheck analyzer, and neither raises a budget, timeout or latency bar.

**Why it matters.** The fast gate check (`tools/gate/checks/go-check.json`, tier `fast`, `budget_ms: 300000`) runs `just check-fast` on every lane. The harness reports elapsed time only, so nobody can tell whether a slow probe is busy on the CPU or waiting (operator request, [`docs/roadmap.md`](../roadmap.md)).

**Needs your ruling:** None. The request already forbids the two trade-offs that would need an owner ruling: dropping coverage and raising limits. Choosing a measurement method and a cut inside those bounds is ordinary engineering. Every row in the [Decision Ledger](#6-decision-ledger) is the designer's or comes from the operator request, and the owner may overturn any of them.

**Reads with:** [`scale-spot-check-harness.md`](../reference/scale-spot-check-harness.md) (the harness, its probes, and its wall-clock bar D-5).

**Build plan:** [`verification-cpu-cost-plan.md`](verification-cpu-cost-plan.md) (Task cm-1 for part `cpu-measure`, Task fc-1 for part `fast-cpu`).

---

## 1. What exists today

Terms used here:

- **Elapsed time (wall time):** time on the clock between the start and end of a piece of work, measured today with `time.Now` and `time.Since`.
- **CPU time:** time the operating system charged to the process for running its code (user time) plus running kernel code for it (system time). On a multi-core machine CPU time can exceed elapsed time, and a process waiting on input or output uses elapsed time without CPU time.
- **Fast checks:** the `fast` tier of this repository's gate, which is the single check `go-check`. It runs `just check-fast`.
- **Build variant:** one combination of build tags under which Go selects source files. `go vet ./...` with no flags uses the default variant. `go test -race` adds the `race` build tag, so it selects files with `//go:build race` and skips files with `//go:build !race`.
- **Coverage** (designer's reading of the request): the set of checks, packages, tests, test sizes, build tags and test flags (`-race`, `-short`), `go vet` analyzers and `staticcheck` checks that `just check-fast` runs, counted per build variant. Vetting a file under the default variant does not cover a file that only the `race` variant compiles.
- **Limits** (designer's reading of the request): every time budget or threshold, namely the gate's `budget_ms`, any `-timeout`, `scaleLatencyBudget` (`internal/server/perf_budget_norace_test.go`, `internal/server/perf_budget_race_test.go`), and the D-5 cliff bar in the harness reference.

Facts at `49cfa79`:

- `scaleMeasure` in `internal/server/scale_test.go` runs one warm-up call and then times each run with `time.Since`. `logScaleTable` prints `best`, `median`, `db_ms`, `render_ms` and `bytes`. Probes run in the test process: HTTP probes call `ServeHTTP` on an `httptest.NewRecorder`, so the server's work is charged to the same process.
- No code in the tree reads process CPU time.
- `just check-fast` runs `lint-ci` (gofmt, `go vet ./...`, `staticcheck ./...`, two `statemap` checks, and four shell tests as of `0900ff8`: `scripts/test-changelog-section.sh`, `scripts/release-tag-matches_test.sh`, `scripts/verify-bridge-only_test.sh`, and `scripts/testing-floor-recipes_test.sh`, up from two at `49cfa79`) and then `go test -short -race ./...`.
- `go test` runs a subset of `go vet` analyzers on each package before testing it unless `-vet=off` is given. `go vet ./...` in `lint-ci` runs the full default analyzer set, but only under the default variant. `internal/server` has `perf_budget_norace_test.go` (`//go:build !race`) and `perf_budget_race_test.go` (`//go:build race`). `go list -f '{{.TestGoFiles}}' ./internal/server` lists only the first, and `go list -race -f '{{.TestGoFiles}}' ./internal/server` lists only the second. So the vet step inside `go test -race` is the fast check's only vet pass over `perf_budget_race_test.go`, and it does not purely repeat `lint-ci`.

## 2. The two parts

Each part can land if the other never ships, so the request is split (flaw F5).

| Part | Delivers | Touches |
| :--- | :--- | :--- |
| `cpu-measure` | CPU-time columns in the scale spot-check tables | `internal/server/scale_test.go`, one new helper file, `docs/reference/scale-spot-check-harness.md` |
| `fast-cpu` | Lower CPU cost for `just check-fast` with the same coverage and limits, or a recorded baseline with ruled-out cuts if no allowed cut beats run-to-run noise | `Justfile` (`check-fast` recipe only) when a cut passes; otherwise `docs/design/verification-cpu-cost.md` (`### Recorded check-fast baseline` under [§4](#4-part-fast-cpu)) |

Both parts must preserve the search and board rendering improvements. In today's tree those are:

- **Search:** `9d05f5e` (one FTS scan for search snippets), guarded by `TestSearchSnippetsPlanScansMatchesOnce` in `internal/index/index_test.go`.
- **Board rendering:** D-3 of the harness reference (board comment counts limited to displayed rows), guarded by `TestCommentCountsForTicketsScoped`, and `c2199ac` (`/v1/ui` views rendered without loading templates), guarded by `TestViewSinkRendersEveryView` and `TestWebServerTimingHeaders`. The older template optimization `10b8d3e` went away when `b5846ed` retired the Go templates, so no code from it remains to preserve.

"Preserve" means that neither part edits the code or the tests above, and that the harness keeps every existing probe.

## 3. Part `cpu-measure`

- **Source.** Read process CPU time with `syscall.Getrusage(syscall.RUSAGE_SELF, …)` and add user time and system time. Take one reading just before and one just after each timed run in `scaleMeasure`, next to the existing `time.Now` and `time.Since` calls. The difference is that run's CPU time.
- **Scope of a reading.** The reading covers the whole process, including garbage collection and goroutines started by the probe. That is what the harness should show, because probes run in-process. `TestScaleSpotCheck` runs its subtests one after another, so no other test's work is mixed in.
- **Portability.** Put the reading in a small helper file with build constraint `//go:build unix`, and add a stub for other platforms that reports "unavailable". When CPU time is unavailable the table prints `-`, the same way `db_ms` and `render_ms` print `-` when there is no `Server-Timing` header. `scale_test.go` itself keeps no build tag (invariant in the harness reference).
- **Output.** Add `cpu_best` and `cpu_median` columns after `median` in `logScaleTable`, sorted and chosen the same way as the wall columns. Report the same pair for the timed steps in `deep_comments`, `event_filter_fanout` and `markdown_reindex` wherever those steps print a wall time.
- **Diagnostic only.** CPU columns never fail a test. The `CLIFF?` line and the D-5 bar stay wall-clock only and do not change.
- **Test.** A unit test runs a busy loop through the helper and asserts that the CPU reading is positive on unix. A second test asserts that `logScaleTable` prints `-` for an unavailable reading. Both tests run without `FLAPBOARD_SCALE`, as `TestParseScaleTier` does.
- **Docs.** Update `docs/reference/scale-spot-check-harness.md` in the same commit: the Measurement bullet, Current Values, and a new settled-decision row recording this mechanism as the designer's.

## 4. Part `fast-cpu`

- **Allowed cuts.** Only remove work that another step of the same `check-fast` run already does on the same build variant. Never remove a check, test, package, analyzer, build tag or test flag, never shrink a test, never drop a build variant from any check, and never raise a limit ([§1](#1-what-exists-today)).
- **No named cut.** This design does not settle a cut in advance. `go test -vet=off` is ruled out: the vet step it turns off is the only vet pass over files that only the `race` variant compiles ([§1](#1-what-exists-today)). Pairing it with a new `go vet -race ./...` pass would add a full vet run to save a partial one.
- **Proof for any cut.** The builder first measures the baseline (see Measurement), then takes a cut only if they can name the step that already does the same work on the same build variant. They compare `go list` output with and without `-race` for any cut that touches vet or build steps. The commit body shows the coverage list in [§1](#1-what-exists-today) is unchanged.
- **Out of scope.** `just test` and `just check-ci` stay as they are. The request names fast checks only, and `just test` can be run on its own with no vet step before it, so it keeps the vet step built into `go test`.
- **Measurement.** Run `just check-fast` three times before the change and three times after, with a warm build cache and the test cache bypassed (`GOFLAGS=-count=1`). Time each run with the bash `time` keyword, which reports elapsed, user and system time and includes child processes. Put the median elapsed time and the median user+sys CPU time for before and after in the commit body. This is a measurement for the commit record, not a new test, so the commit body states why it has no test (repository rule for untestable changes).
- **If nothing helps (amended 2026-12-25, designer's revision; owner may overturn).** If no allowed cut reduces median user+sys CPU time beyond run-to-run noise, the builder does not weaken a check to get a result and does not make an empty commit. They leave `Justfile` unchanged and land one documentation commit appending a `### Recorded check-fast baseline` subsection to the end of this section ([§4](#4-part-fast-cpu)), leaving frontmatter `status`/`stage` and all other sections untouched. That subsection records: the base commit SHA and measurement date, the `GOFLAGS` value and warm-cache/`-count=1` conditions, the three raw `elapsed / user / sys` timings with their medians (`median elapsed`, `median user+sys`), and a table of every candidate cut evaluated (including timed candidate medians, if any) with the reason each was ruled out. That recorded-baseline commit is an accepted outcome of this design, not a question for the owner: the request already forbids every cut that drops coverage or raises a limit, and landing the baseline in this document satisfies the repository's `git-lean` one-commit landing contract while keeping the evidence durable in git.

## 4a. Test-only parallelization and SQLite setup under VC-4

The 2026-12-21 filed request to cut `-race` wall-clock runtime inside `internal/server/*_test.go` names two independent behaviors — parallel test scheduling and fast test-only SQLite setup — that can each land even if the other never ships, so it is split into two parts under flaw F5 (`parallel-tests` and `fast-sqlite`):

- **Relation to [VC-4](#VC-4) (revised 2026-12-21).** Neither part removes duplicated work: `t.Parallel()` changes scheduling, and `PRAGMA synchronous = OFF` omits OS `fsync` durability work on ephemeral `t.TempDir()` test databases. Both preserve [VC-4](#VC-4)'s coverage and limits invariant (no dropped `-race` flag, no removed or shrunk tests or assertions, and no raised budgets or timeouts). [VC-4](#VC-4) is therefore revised so its duplicate-work-only rule applies to `fast-cpu` (`Justfile`), while [VC-8](#VC-8) permits these two test-only runtime changes inside `internal/server/*_test.go` (designer's revision; the owner may overturn it).
- **Part `parallel-tests` — isolated `t.Parallel()` boundary.** Top-level `t.TempDir()`-backed tests in `internal/server/*_test.go` may call `t.Parallel()` whenever they share no mutable package-level state, including tests that configure hooks on their own per-test `*Server` instance (`srv.sseAfterSubscribe`, `srv.sseBeforeLiveGate`, `srv.sseBeforeReplayEvent`, `srv.roadmapMaterializeHook`) and tests that only read package-level hooks or bounds. Tests that mutate package-level variables (`projectedAttemptHook`, `roadmapReadHook`, `graphMaxUpstreamNodes`, `graphMaxScannedEdges`, `cpuSink`) and tests that assert wall-clock latency budgets or measure whole-process `getrusage(RUSAGE_SELF)` (`TestWebScale1000Tickets` in `perf_test.go`, `TestScaleSpotCheck` in `scale_test.go`, `TestProcessCPUTimeAdvances` in `cputime_unix_test.go`) must stay sequential so Go's `testing` package runs them and their cleanup to completion before unblocking any `t.Parallel()` test. This part works with or without `fast-sqlite`.
- **Part `fast-sqlite` — test-only `PRAGMA synchronous = OFF` without a private `internal/index` seam.** `index.Open(dbPath)` (`internal/index/index.go`) keeps `Index.db` unexported and runs `os.MkdirAll(filepath.Dir(dbPath), 0o755)` for non-`:memory:` paths. Adding a test-only PRAGMA hook to `internal/index` is rejected (`tests-use-consumer-interfaces`). Instead, `internal/server` test helpers pass a plain filesystem path with a `modernc.org/sqlite` query parameter — `cfg.DBPath + "?_synchronous=OFF"` (with no `file:` URI prefix) — to `index.Open` while keeping `cfg.DBPath` itself as the plain path. `modernc.org/sqlite` strips the query parameter on plain paths before `sqlite3_open_v2`, so `filepath.Dir` targets the temp directory without creating a `file:` directory, the on-disk file stays at `cfg.DBPath` (preserving direct `sql.Open("sqlite", h.Config().DBPath)` test checks), and `PRAGMA synchronous = OFF` applies to the single pooled connection (`SetMaxOpenConns(1)`) without being overwritten by `index.Open`'s WAL/busy_timeout/foreign_keys/cache_size PRAGMAs. `perf_test.go` (`seedLargeHub`) and `scale_test.go` (`newScaleHub`) keep plain `index.Open(cfg.DBPath)` so latency and scale measurements continue running with production SQLite PRAGMAs. This part works on sequential or parallel tests without requiring `parallel-tests`.

## 5. What done looks like

- `cpu-measure`: `just scale-check` prints CPU columns next to wall columns, the new helper tests pass in `go test ./internal/server`, and the harness reference describes the columns.
- `fast-cpu`: `just check-fast` runs the same checks and tests under the same build variants as before, with lower median CPU time shown in the commit body; or `Justfile` is unchanged and a single commit appends `### Recorded check-fast baseline` to [§4](#4-part-fast-cpu) of this document with the measured baseline and ruled-out cuts.
- Both: `TestSearchSnippetsPlanScansMatchesOnce`, `TestCommentCountsForTicketsScoped`, `TestViewSinkRendersEveryView` and `TestWebServerTimingHeaders` are unchanged and pass, and no budget, timeout or bar has moved.

## 6. Decision Ledger

All rows are the designer's decisions or the operator's request, settled 2026-12-20 (`VC-4` revised and `VC-8` added 2026-12-21; `VC-5` revised 2026-12-25). The owner may overturn any of them.

| ID | Decision | Rejected alternatives | Source |
| :--- | :--- | :--- | :--- |
| <a id="VC-1"></a>[VC-1](#VC-1) | Split the request into `cpu-measure` and `fast-cpu`, each landing alone | One item covering both | Designer (flaw F5) |
| <a id="VC-2"></a>[VC-2](#VC-2) | Measure CPU as the `getrusage(RUSAGE_SELF)` user+sys difference across each timed run | Per-goroutine timing (Go has none); `runtime/metrics` CPU estimates (approximate); profiling with `pprof` (heavier, not a number per run) | Designer |
| <a id="VC-3"></a>[VC-3](#VC-3) | CPU columns are diagnostic only; the D-5 wall bar and `CLIFF?` line stay unchanged | A CPU-based failure threshold (would add a limit and a flaky gate) | Designer |
| <a id="VC-4"></a>[VC-4](#VC-4) | Read "coverage" and "limits" as listed in [§1](#1-what-exists-today): never drop `-race`, remove or shrink tests or assertions, or raise a budget or timeout. For `fast-cpu` (`Justfile`), allow only cuts that remove duplicated work; for test-runtime changes in `*_test.go`, test-only parallel scheduling and ephemeral `t.TempDir()` SQLite `PRAGMA synchronous = OFF` are also permitted under [VC-8](#VC-8) (revised 2026-12-21 so test-only scheduling and ephemeral-DB durability changes do not contradict the `fast-cpu` duplicate-work clause) | Dropping `-race`; shrinking tests; moving packages to the heavy tier (each drops coverage or changes tier membership); applying `fast-cpu`'s duplicate-work-only clause to test-only scheduling or ephemeral test SQLite setup | Operator request ("without dropping coverage or raising limits"); designer's reading and 2026-12-21 revision (owner may overturn) |
| <a id="VC-5"></a>[VC-5](#VC-5) | Name no cut in advance; a cut must remove work already done on the same build variant, and finding none is landed as a single baseline-record commit appending `### Recorded check-fast baseline` to [§4](#4-part-fast-cpu) of this document with `Justfile` unchanged, not escalated and not an empty commit (revised 2026-12-20 after a check showed the `race` variant is vetted only inside `go test -race`; revised 2026-12-25 so the no-cut outcome produces a durable, non-empty commit under the `git-lean` charter) | `go test -vet=off` in `check-fast` (drops vet of `race`-only files); adding `go vet -race ./...` to replace it (adds work); changing `just test` or `check-ci` (outside fast checks); leaving the tree clean with no commit (unlandable under `git-lean`) or making an empty commit | Designer (2026-12-25 revision; owner may overturn) |
| <a id="VC-6"></a>[VC-6](#VC-6) | Measure fast-check cost with the bash `time` keyword, 3 runs before and after, warm build cache, `GOFLAGS=-count=1`, medians in the commit body | A permanent timing test (would add a limit); GNU `time` (may not be installed) | Designer |
| <a id="VC-7"></a>[VC-7](#VC-7) | "Preserve" means no edits to the search and board code and tests named in [§2](#2-the-two-parts), and no probe removed | Re-measuring the old template optimization `10b8d3e` (its code was retired in `b5846ed`) | Designer |
| <a id="VC-8"></a>[VC-8](#VC-8) | Split the `internal/server` test-runtime request into two independent parts (flaw F5): `parallel-tests` (add `t.Parallel()` to isolated `t.TempDir()`-backed `internal/server/*_test.go` tests, keeping package-global mutators and latency/`RUSAGE_SELF` tests sequential) and `fast-sqlite` (apply `PRAGMA synchronous = OFF` inside `internal/server` test helpers via plain-path `modernc.org/sqlite` DSN `cfg.DBPath + "?_synchronous=OFF"` passed to `index.Open`, leaving `perf_test.go` and `scale_test.go` on plain `index.Open(cfg.DBPath)`) | One combined item covering both (violates flaw F5); adding a test-only PRAGMA seam to `internal/index` (breaks `tests-use-consumer-interfaces`); `file:` URI DSNs (causes `filepath.Dir` in `index.Open` to create a spurious `file:` directory); parallelizing package-global mutators or budget/`RUSAGE_SELF` tests (races or flakes) | Designer (2026-12-21, answering filed request; owner may overturn) |

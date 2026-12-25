---
title: "CPU Time in the Scale Spot-Check Harness and Duplicate-Work Cuts in `just check-fast` — Companion Build Plan"
status: accepted
stage: DECIDED
planning-actions: none
next: "Build Task cm-1 (CPU columns) and Task fc-1 (check-fast measurement and cut), in either order; each lands alone"
depends-on:
  - ./verification-cpu-cost.md
tags: [plan, testing, performance, gate]
summary: "Build plan for the cpu-measure and fast-cpu parts of verification-cpu-cost.md: CPU-time columns via getrusage in the scale harness, and a measured, coverage-preserving check-fast cut or a reported baseline."
---

# CPU Time in the Scale Spot-Check Harness and Duplicate-Work Cuts in `just check-fast` — Companion Build Plan

**Status:** 2026-12-25. Completed against the tree, written against `1557509` and rechecked at `8c3719b`, `b1e3f61`, and `0900ff8` (`cm-1` landed in `4b51c66`; `fc-1` amended 2026-12-25 so the [VC-5](verification-cpu-cost.md#VC-5) no-cut outcome lands as a single baseline-record commit in `docs/design/verification-cpu-cost.md`; `check-fast` is at `Justfile:310` and `tools/gate/checks/go-check.json` has `budget_ms: 300000`).
**Design:** [`verification-cpu-cost.md`](verification-cpu-cost.md) (parts `cpu-measure` [§3](verification-cpu-cost.md#3-part-cpu-measure) and `fast-cpu` [§4](verification-cpu-cost.md#4-part-fast-cpu), ledger [VC-1](verification-cpu-cost.md#VC-1)–[VC-8](verification-cpu-cost.md#VC-8); [Section 4a](verification-cpu-cost.md#4a-test-only-parallelization-and-sqlite-setup-under-vc-4) / [VC-8](verification-cpu-cost.md#VC-8) covers the separate split `internal/server` test-runtime parts `parallel-tests` and `fast-sqlite` and does not change tasks `cm-1` or `fc-1` below).

> **Precedence.** The design wins on behavior. The tree wins on fact, for cosmetic drift only (a moved line, a renamed helper with the same role): follow the tree and say so in the report and the commit. This plan is advice and is the first thing to be wrong. Never twist the code to match the plan.
>
> **Stop and report, do not commit**, when: a new test does not fail the way the task predicts; a file the task names is dirty with someone else's work; a symbol the task names is gone; the change needs a file outside the task's fence; or a gate fails outside the task's scope. One exception: in fc-1, a cut that would need a file outside the fence (such as `lint-ci`) is not a stop. Record it as a ruled-out cut in the baseline record (and in the report) as that task says.

## Map

| Path | Task | Change |
| :--- | :--- | :--- |
| `internal/server/cputime_unix_test.go` | cm-1 | new, `//go:build unix`: `processCPUTime()` via `syscall.Getrusage`, plus `TestProcessCPUTimeAdvances` |
| `internal/server/cputime_other_test.go` | cm-1 | new, `//go:build !unix`: `processCPUTime()` stub returning `0, false` |
| `internal/server/scale_test.go` | cm-1 | `scaleRow` CPU fields; CPU readings in `scaleMeasure`; `formatScaleTable` split from `logScaleTable`; CPU text in `markdown_reindex`; `TestFormatScaleTableCPUColumns` |
| `docs/reference/scale-spot-check-harness.md` | cm-1 | Measurement bullet, Invariants count, Current Values row, new decision row `D-6`, `covers`, verified stamp |
| `Justfile` (`check-fast` recipe only) | fc-1 | outcome (a): only if a cut passes the proof in fc-1; otherwise unchanged |
| `docs/design/verification-cpu-cost.md` (`§4` baseline subsection only) | fc-1 | outcome (b): only if no cut passes the proof in fc-1; append `### Recorded check-fast baseline` with timings and ruled-out cuts |

## Reuse

- `syscall.Getrusage(syscall.RUSAGE_SELF, &ru)` with `ru.Utime.Nano() + ru.Stime.Nano()`. Checked at `1557509`: it compiles under `go vet` for every `unix` GOOS (linux, darwin, freebsd, netbsd, openbsd, dragonfly, solaris, illumos, aix, android). No `golang.org/x/sys` dependency is needed.
- Build-tag pair to mirror: `internal/server/perf_budget_norace_test.go` / `perf_budget_race_test.go` (same package, one constant or function per variant).
- `TestParseScaleTier` (`internal/server/scale_test.go:44`) is the shape for a harness test that runs without `FLAPBOARD_SCALE`.
- `serverTimingRe` handling in `scaleMeasure` already sets `"-"` for missing values. Use the same `"-"` text for unavailable CPU.

## House style

- Helpers live in `_test.go` files. The harness is test code, and keeping the reading out of production code means the `flapboard` binary gains nothing. **Constraint:** keep `scale_test.go` free of any build tag (harness reference, Invariants, first bullet).
- `gofmt` is enforced by `lint-ci`; run `just format`.

## Traps

- **`GOFLAGS` is already set** in this environment (`GOFLAGS=-trimpath`). `GOFLAGS=-count=1` *replaces* it, which changes build action IDs, misses the warm build cache, and inflates every run. Always use `GOFLAGS="$GOFLAGS -count=1"`, and use the same value for the warm-up, the before runs, and the after runs.
- **CPU columns sort independently.** "Sorted and chosen the same way as the wall columns" means sorting the CPU slice on its own: `cpu_best` is the lowest CPU reading, not the CPU of the fastest wall run.
- **The CPU reading covers the whole process.** That is settled ([VC-2](verification-cpu-cost.md#VC-2)). Do not filter out GC or other goroutines.
- **`event_filter_fanout` uses 100 goroutines**, so CPU can exceed wall time there. That is correct output, not a bug.
- **`go test -vet=…` is tempting for fc-1 and is ruled out.** `go list -f '{{.TestGoFiles}}' ./internal/server` lists `perf_budget_norace_test.go`, and `go list -race …` lists `perf_budget_race_test.go` (rechecked at `1557509`). The vet step inside `go test -race` is the only vet pass over race-only files, so turning it off, or narrowing its analyzer list, drops coverage ([VC-5](verification-cpu-cost.md#VC-5)).
- **`time` writes to the shell's stderr.** Wrap it in `{ …; } 2>>file` and silence the recipe inside the braces, or the timing line gets mixed with recipe output.

## Tasks

### Task cm-1: Add CPU-time columns to the scale spot-check harness

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `just scale-check` tables print `cpu_best` and `cpu_median` after `median`; unavailable readings print `-`.
  - **c2:** `markdown_reindex` prints `cpu_best=` and `cpu_median=` after each of its two wall times (`LoadAll=` and `Rebuild=`). With one sample per step the two values are equal; `-` for both when unavailable.
  - **c3:** `TestProcessCPUTimeAdvances` and `TestFormatScaleTableCPUColumns` pass under `go test -race ./internal/server` without `FLAPBOARD_SCALE`.
  - **c4:** The `CLIFF?` line, the `250*time.Millisecond` threshold, every probe, and the tests named under *Fences* are unchanged.
  - **c5:** `docs/reference/scale-spot-check-harness.md` describes the columns and records `D-6`.

**Settled (do not re-open):**

- Source: `getrusage(RUSAGE_SELF)` user+sys, read just before and just after each timed run, next to the existing `time.Now`/`time.Since` ([VC-2](verification-cpu-cost.md#VC-2)).
- Helper in its own file with `//go:build unix`, and a stub for other platforms that reports unavailable. Unavailable prints `-`.
- Columns `cpu_best` and `cpu_median` go after `median`. The same reporting applies to `deep_comments`, `event_filter_fanout` and `markdown_reindex` wherever they print a wall time.
- Diagnostic only. CPU never fails a test; `CLIFF?` and D-5 stay wall-clock ([VC-3](verification-cpu-cost.md#VC-3)).

**Preconditions:** `git status --short internal/server docs/reference/scale-spot-check-harness.md` is empty. If it is not, stop and report.

**Tests first.** Create `internal/server/cputime_unix_test.go` holding only the test below. `processCPUTime` does not exist yet, so the package fails to compile:

```go
//go:build unix

package server

import (
	"testing"
	"time"
)

var cpuSink uint64

func TestProcessCPUTimeAdvances(t *testing.T) {
	before, ok := processCPUTime()
	if !ok {
		t.Fatal("processCPUTime unavailable on a unix platform")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		for i := uint64(0); i < 1_000_000; i++ {
			cpuSink += i * 2654435761
		}
		after, ok := processCPUTime()
		if !ok {
			t.Fatal("processCPUTime became unavailable")
		}
		if after-before >= 10*time.Millisecond {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("CPU time advanced only %v after 5s of busy loop", after-before)
		}
	}
}
```

Add to `internal/server/scale_test.go`, after `TestParseScaleTier`:

```go
func TestFormatScaleTableCPUColumns(t *testing.T) {
	rows := []scaleRow{
		{name: "with-cpu", best: 2 * time.Millisecond, median: 3 * time.Millisecond,
			cpuBest: 4 * time.Millisecond, cpuMedian: 5 * time.Millisecond, cpuOK: true,
			db: "-", render: "-", bytes: 7},
		{name: "no-cpu", best: time.Millisecond, median: time.Millisecond, db: "-", render: "-"},
	}
	lines := strings.Split(strings.TrimSpace(formatScaleTable("title", rows)), "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d lines, want 4:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	want := [][]string{
		{"title"},
		{"probe", "best", "median", "cpu_best", "cpu_median", "db_ms", "render_ms", "bytes"},
		{"with-cpu", "2ms", "3ms", "4ms", "5ms", "-", "-", "7"},
		{"no-cpu", "1ms", "1ms", "-", "-", "-", "-", "0"},
	}
	for i, w := range want {
		if got := strings.Fields(lines[i]); strings.Join(got, "|") != strings.Join(w, "|") {
			t.Fatalf("line %d = %q, want fields %q", i, lines[i], w)
		}
	}
}
```

Red: `go test -race -run 'TestProcessCPUTimeAdvances|TestFormatScaleTableCPUColumns' ./internal/server` fails to compile with `undefined: processCPUTime`, `undefined: formatScaleTable`, and unknown fields `cpuBest`/`cpuMedian`/`cpuOK`. Any other failure: stop and report.

**Change:**

- `cputime_unix_test.go`: `func processCPUTime() (time.Duration, bool)`, returning user+sys from `syscall.Getrusage`, and `false` on error.
- `cputime_other_test.go` (new, `//go:build !unix`, `package server`): the same signature returning `0, false`.
- `scale_test.go`:
  - `scaleRow` (~`:78`): add `cpuBest, cpuMedian time.Duration` and `cpuOK bool`.
  - `scaleMeasure` (~`:89`): take a CPU reading before and after each `fn()` call in the timed loop (not the warm-up). Collect deltas into a second slice. `cpuOK` is true only if every reading succeeded. Sort the slice and pick index `0` and `len/2`, as for `durs`.
  - `formatScaleTable(title string, rows []scaleRow) string` (new): today's body of `logScaleTable` (~`:111`) with two `%12s` columns after `median`, filled with `cpuCell(r.cpuBest, r.cpuOK)` and `cpuCell(r.cpuMedian, r.cpuOK)`. `logScaleTable` becomes `t.Helper(); t.Log(formatScaleTable(title, rows))`. The leading `"\n"` in today's format string stays (the test trims it).
  - `markdown_reindex` (~`:486`–`:505`): take CPU readings around `st.LoadAll()` and `idx.Rebuild(...)` and extend the existing `t.Logf` to print the same `cpu_best`/`cpu_median` pair as the tables for each step, exactly:
    `markdown reindex %d files: LoadAll=%v cpu_best=%s cpu_median=%s Rebuild=%v cpu_best=%s cpu_median=%s`.
    Each step runs once, so it has one CPU sample, and `cpu_best` and `cpu_median` are both that sample. Print both anyway: the design requires the pair wherever a wall time is printed ([§3](verification-cpu-cost.md#3-part-cpu-measure)). Print `-` for both when a reading is unavailable. Put the cell text in a small helper, `cpuCell(d time.Duration, ok bool) string` (`d.String()` when `ok`, else `"-"`), and use it from `formatScaleTable` too, so the two outputs cannot drift. `cpuCell` does not round: the table's wall columns print unrounded, and `markdown_reindex` passes `d.Round(time.Millisecond)`, matching the rounded wall values beside it.
  - `deep_comments`, `project_survey_fanout` and `event_filter_fanout` already go through `scaleMeasure`/`logScaleTable` and need no edit.
- `docs/reference/scale-spot-check-harness.md`:
  - `covers`: add `internal/server/cputime_unix_test.go` and `internal/server/cputime_other_test.go`.
  - Component table, first row: add `processCPUTime` and the two new files.
  - Measurement bullet (Seeding Architecture): add that each timed run also records process CPU time (user+sys from `getrusage(RUSAGE_SELF)`, whole process, including GC and probe goroutines), reported as `cpu_best`/`cpu_median`, `-` where unavailable; `markdown_reindex` reports the same `cpu_best`/`cpu_median` pair after each step's wall time, and with one sample per step the two values are equal.
  - Invariants, "Diagnostic-only timing output": say CPU columns are diagnostic only, and rerun the quoted `rg -n 'CLIFF\?|t\.Fatal|t\.Error' internal/server/scale_test.go` command and update its count (40 at `1557509`; the new test adds `t.Fatalf` calls). Note that `TestProcessCPUTimeAdvances` lives in `cputime_unix_test.go`, so `scale_test.go` itself still carries no build tag.
  - Current Values: add a row "CPU time source | `getrusage(RUSAGE_SELF)` user+sys per timed run; `-` on non-unix | `processCPUTime` (`internal/server/cputime_unix_test.go`)".
  - Settled Design Decisions: add `D-6`, "Report per-run process CPU time (`getrusage(RUSAGE_SELF)` user+sys) as diagnostic `cpu_best`/`cpu_median` columns beside wall time; the D-5 bar and `CLIFF?` stay wall-clock", settled 2026-12-20, source designer ([VC-2](../design/verification-cpu-cost.md#VC-2), [VC-3](../design/verification-cpu-cost.md#VC-3)).
  - Status line and `verified`/`verified_commit`: restamp to the build date and the parent commit you verified against.

**Gates:**

- `go test -race -run 'TestProcessCPUTimeAdvances|TestFormatScaleTableCPUColumns|TestParseScaleTier' ./internal/server` (green).
- `GOOS=windows go vet ./internal/server` and `GOOS=darwin go vet ./internal/server` (both stub and unix files compile).
- `just scale-check 10k` and paste the four tables and the `markdown reindex` line. Every row shows numeric CPU columns on Linux. This is the integration check; no unit test covers the full wiring.
- `go test -race -run 'TestSearchSnippetsPlanScansMatchesOnce|TestCommentCountsForTicketsScoped' ./internal/index` and `go test -race -run 'TestViewSinkRendersEveryView|TestWebServerTimingHeaders' ./internal/server ./internal/web` (preserved tests, unchanged).
- `just check-fast` once before the commit.

**Fences:**

- Touch only the four paths for cm-1 in the Map. Tier 3 (relies on you): check with `git diff --stat` before committing.
- Do not edit `internal/index/`, `internal/web/`, `internal/server/server.go`, or the four preserved tests ([VC-7](verification-cpu-cost.md#VC-7)).
- Do not touch `CLIFF?`, `250*time.Millisecond`, `scaleLatencyBudget`, `-timeout 30m`, or the probe list.

**Commit message:**

```text
test(server): report per-run CPU time in the scale spot-check harness

scaleMeasure now reads process CPU time (getrusage RUSAGE_SELF,
user+sys) around each timed run and logScaleTable prints cpu_best and
cpu_median after the wall columns; markdown_reindex prints the same
cpu_best/cpu_median pair after each wall time (one sample per step, so
the two are equal). Non-unix platforms print "-". The columns are
diagnostic only: the CLIFF? line and the D-5 wall-clock bar are
unchanged. The harness reference records the mechanism as D-6.
```

**Report:** the red command and its compile errors; the green gate output; the `just scale-check 10k` tables; any drift the tree forced.

### Task fc-1: Measure `just check-fast` and cut only duplicated work, or report the baseline

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Either (a) `Justfile` `check-fast` changes, with lower median user+sys CPU than the baseline beyond run-to-run spread, the same checks, packages, tests, build tags, flags, analyzers and limits, and the before/after medians plus the coverage proof in the commit body; or (b) `Justfile` is unchanged and a single non-empty documentation commit appends `### Recorded check-fast baseline` to [§4](verification-cpu-cost.md#4-part-fast-cpu) of `docs/design/verification-cpu-cost.md` with the base commit SHA, measurement date, `GOFLAGS`, the three raw `elapsed / user / sys` timings, the baseline medians (`elapsed` and `user+sys`), and every candidate cut evaluated with its measurements (if timed) and rejection reason. Outcome (b) is an accepted landing commit ([VC-5](verification-cpu-cost.md#VC-5)); do not make an empty commit.
  - **c2:** `just check-fast` stays green, and `lint-ci`, `test`, `check-ci` and `tools/gate/checks/*.json` are unchanged.

This task does not wait on cm-1: either part lands even if the other never ships ([VC-1](verification-cpu-cost.md#VC-1)), and the two tasks touch disjoint files. What matters is that the before and after runs share one base. Take the baseline and the after runs on the same base commit, with or without cm-1 in it (the after runs add only your cut), and name that base commit in the commit body. If cm-1 lands between your before and after runs, rebase and take the baseline again.

**Settled (do not re-open):**

- A cut may only remove work that another step of the same `check-fast` run already does on the same build variant. Never remove a check, test, package, analyzer, build tag or test flag; never shrink a test; never raise a limit (`budget_ms: 300000` in `tools/gate/checks/go-check.json`, any `-timeout`, `scaleLatencyBudget`, D-5).
- `go test -vet=off` is ruled out. Adding `go vet -race ./...` to replace it is ruled out.
- `just test` and `just check-ci` stay as they are.
- A cut that needs `lint-ci` edited is out of scope (shared with `check-ci`); record it as a ruled-out cut in the `§4` baseline record (and in the report), not as a question.
- Outcome (b) (no cut beats baseline beyond run-to-run spread) lands as one documentation commit appending `### Recorded check-fast baseline` to [§4](verification-cpu-cost.md#4-part-fast-cpu) of `docs/design/verification-cpu-cost.md`, leaving `Justfile`, frontmatter `status`/`stage`, and all other sections untouched ([VC-5](verification-cpu-cost.md#VC-5)).
- Measurement: three runs before and three after, warm build cache, test cache bypassed, bash `time` keyword, medians of elapsed and user+sys ([VC-6](verification-cpu-cost.md#VC-6)). No timing test.

**Preconditions:** `git status --short Justfile docs/design/verification-cpu-cost.md` is empty. `command -v statemap staticcheck` finds both (`lint-ci` needs them). If `just check-fast` fails on the unmodified tree, stop and report it as a trunk failure; do not fix it here.

**Measure.** Keep results under `$YOLO_DURABLE_DIR/verification-cpu-cost/`, never `/tmp`. Save the script below as `$YOLO_DURABLE_DIR/verification-cpu-cost/measure.sh` and run it from the worktree root as a separate process: `bash "$YOLO_DURABLE_DIR/verification-cpu-cost/measure.sh" before`, and later the same command with `after`. It runs one untimed warm-up and three timed runs. It keeps each run's full output in its own log, checks every exit status (warm-up included), and exits non-zero **before** computing any median if a run fails.

```bash
#!/usr/bin/env bash
# Usage: measure.sh before|after   (run from the worktree root)
set -uo pipefail                      # no -e: each exit status is checked by hand below
label="${1:?usage: measure.sh before|after}"
dir="$YOLO_DURABLE_DIR/verification-cpu-cost"
mkdir -p "$dir"
out="$dir/$label.txt"                 # one "elapsed user sys" line per timed run
: > "$out"
export GOFLAGS="${GOFLAGS:-} -count=1"   # keep -trimpath; see Traps
export TIMEFORMAT='%R %U %S'             # elapsed user sys, seconds

for run in warmup 1 2 3; do
  log="$dir/$label-$run.log"          # full stdout+stderr of this run, kept
  if [ "$run" = warmup ]; then
    just check-fast >"$log" 2>&1
    rc=$?
  else
    { time just check-fast >"$log" 2>&1; } 2>>"$out"
    rc=$?                             # `time` returns the timed command's status
  fi
  if [ "$rc" -ne 0 ]; then
    echo "check-fast $label run '$run' FAILED (exit $rc): all timings void, no medians computed." >&2
    echo "Full output: $log" >&2
    echo "--- failing recipe and test lines ---" >&2
    rg -n '^(error: Recipe|FAIL|--- FAIL|panic:)|\.go:[0-9]+:[0-9]+:' "$log" >&2 || true
    echo "--- last 40 lines ---" >&2
    tail -n 40 "$log" >&2
    exit 1
  fi
done

lines=$(wc -l < "$out")
if [ "$lines" -ne 3 ]; then
  echo "expected 3 timing lines in $out, found $lines: timings void" >&2
  exit 1
fi
awk '{print $1}'      "$out" | sort -n | awk 'NR==2{print "median elapsed  (s):", $1}'
awk '{print $2 + $3}' "$out" | sort -n | awk 'NR==2{print "median user+sys (s):", $1}'
```

If the script exits non-zero, the run's numbers are void: do not compute or report medians by hand. Identify the failed check from the printed lines and the kept log. `lint-ci` is a shebang recipe, so `just` does not echo its steps; the failing step shows as its tool's own output (a `gofmt` file list, a `file.go:line:col:` diagnostic from `go vet` or `staticcheck`, a `statemap` error, or a shell test message), followed by just's ``error: Recipe `lint-ci` failed`` line. A `go test` failure shows as `--- FAIL`/`FAIL` lines followed by ``error: Recipe `check-fast` failed``. If the failure is on the unmodified tree, stop and report it as a trunk failure (Preconditions). If it is on your cut, the cut is wrong: revert it.

**Find a cut (where the judgement is).** For each candidate, name the step that already does the same work on the same build variant. For any candidate touching vet or build steps, paste `go list -f '{{.ImportPath}} {{.TestGoFiles}} {{.XTestGoFiles}}' ./...` with and without `-race` to show nothing that variant compiles loses a pass. Already ruled out at `1557509`, so do not spend time on them:

| Candidate | Why it fails the test |
| :--- | :--- |
| `go test -vet=off` | Settled out ([VC-5](verification-cpu-cost.md#VC-5)); the only vet pass over race-only files |
| `go test -vet=<narrower list>` | Same reason: any dropped analyzer stops vetting race-only files |
| `go vet -race ./...` in place of `go test` vet | Adds a full vet run to save a partial one ([VC-5](verification-cpu-cost.md#VC-5)) |
| Dropping `go vet ./...` from `lint-ci` because `go test` vets | `go test` runs only a subset of analyzers; the full set would be lost on the default variant |
| Dropping `staticcheck` or either `statemap` step | Removes a check; different work from `go vet` |
| Running steps in parallel | Cuts elapsed time, not CPU; not a duplicate-work removal |
| Dropping `-race` or `-short`, or moving packages to `go-heavy` | Drops coverage or changes tier membership ([VC-4](verification-cpu-cost.md#VC-4)) |

`lint-ci` is shared with `check-ci`. A change inside `lint-ci` changes `check-ci` too, which is out of scope. Any cut goes in the `check-fast` recipe body only. If the only viable cut needs `lint-ci` edited, that cut is out of scope ([§4](verification-cpu-cost.md#4-part-fast-cpu), [VC-5](verification-cpu-cost.md#VC-5)): do not ask for a ruling. Leave `Justfile` unchanged, and list the cut with that reason in `### Recorded check-fast baseline` under [§4](verification-cpu-cost.md#4-part-fast-cpu) of `docs/design/verification-cpu-cost.md` (and in the report).

Accept a cut only if the after-median user+sys is lower than the before-median beyond run-to-run noise (the spread of the three baseline runs). A lower median inside baseline spread is not a result; revert `Justfile` and take outcome (b) (record the baseline and the candidate's timings as no improvement).

**Change:**

- **Outcome (a) — a cut passes:** edit `Justfile`, `check-fast` recipe (~`:310`), and no other file.
- **Outcome (b) — no cut passes:** leave `Justfile` unchanged and append `### Recorded check-fast baseline` at the end of `## 4. Part fast-cpu` (immediately before `## 4a.`) in `docs/design/verification-cpu-cost.md`, leaving frontmatter `status`/`stage` and all other sections untouched. Include:
  - Base commit SHA and measurement date
  - Command and measurement conditions (`just check-fast`, warm build cache, `GOFLAGS` value with `-count=1`, bash `time`)
  - The three raw `elapsed`, `user`, `sys`, and `user+sys` seconds plus `median elapsed` and `median user+sys`
  - A table of every candidate cut evaluated (including timed candidate medians, if any) with the reason each was ruled out

**Gates:**

- **Outcome (a):** `just check-fast` green; the measurement block above for `after.txt`; `go list` comparison pasted for any vet or build cut; `git diff --stat` touches only `Justfile`.
- **Outcome (b):** all four baseline runs (`warmup`, `1`, `2`, `3`) exited `0` (confirming `just check-fast` is green on the unmodified tree); `git diff -- Justfile` is empty; `git diff --stat` touches only `docs/design/verification-cpu-cost.md`.

**Fences:**

- **Outcome (a):** `Justfile` `check-fast` recipe only.
- **Outcome (b):** `docs/design/verification-cpu-cost.md` (`### Recorded check-fast baseline` under `§4`) only; `Justfile` unchanged.
- Never edit `lint-ci`, `test`, `check-ci`, `tools/gate/checks/*.json`, or any Go/test file.

**Commit message (outcome (a) — a cut lands):**

```text
chore(just): <one-line description of the removed duplicate work> in check-fast

<Which step already does the removed work, on which build variant.>

Coverage unchanged: same checks (gofmt, go vet, staticcheck, statemap
check/gen, four shell tests, go test -short -race), packages, tests,
build tags, analyzers, and limits. <go list comparison summary.>

Measured with bash `time`, 3 runs each, warm build cache,
GOFLAGS="-trimpath -count=1", before and after both on base <sha>:
  before: median elapsed <s>, median user+sys <s>
  after:  median elapsed <s>, median user+sys <s>

No new test: this is a measurement for the record, not a behavior
change; a timing test would add a limit (VC-6). A human can rerun the
measurement block in docs/design/verification-cpu-cost-plan.md.
```

**Commit message (outcome (b) — no cut passes; baseline recorded):**

```text
docs(design): record check-fast CPU baseline and ruled-out cuts

Measured `just check-fast` on base <sha> with bash `time`, 3 runs,
warm build cache, GOFLAGS="<value>":
  baseline: median elapsed <s>, median user+sys <s>

No allowed duplicate-work cut reduced median user+sys CPU beyond
run-to-run spread without dropping coverage or editing lint-ci.
Left Justfile unchanged per VC-5 and recorded the baseline timings
and evaluated candidates under §4 of docs/design/verification-cpu-cost.md.
```

**Report:** the raw `before.txt`/`after.txt` lines and medians; for outcome (a), the cut and its proof; for outcome (b), the recorded baseline summary and every candidate tried with its reason.

## Ships with

- **Unit tests (cm-1):** `TestProcessCPUTimeAdvances` (reading advances under a busy loop on unix), `TestFormatScaleTableCPUColumns` (header order, numeric CPU cells, `-` when unavailable).
- **Integration (cm-1):** `just scale-check 10k` by hand, tables pasted in the report. The harness is opt-in by design (D-2), so no gate runs it.
- **Tests that must not change:** `TestSearchSnippetsPlanScansMatchesOnce`, `TestCommentCountsForTicketsScoped`, `TestViewSinkRendersEveryView`, `TestWebServerTimingHeaders`, `TestParseScaleTier`.
- **Docs:** `docs/reference/scale-spot-check-harness.md` (cm-1, listed above). After both tasks land, set `stage: BUILT` on [`verification-cpu-cost.md`](verification-cpu-cost.md) and this plan, and update roadmap item 6 in `docs/roadmap.md`.
- **No `CHANGELOG.md` entry:** the harness and `check-fast` are developer tooling, not product behavior (cheap call; add one under `[Unreleased]` only if a reviewer asks).

## Don't

- Don't add a CPU threshold or a `CLIFF?`-style CPU line. It would add a limit and a flaky gate ([VC-3](verification-cpu-cost.md#VC-3)).
- Don't use `runtime/metrics` CPU estimates or `pprof`. Both were rejected in [VC-2](verification-cpu-cost.md#VC-2).
- Don't add CPU to the `volume` seed log line. The design names the timed probe steps and the three non-volume subtests only.
- Don't put the helper in a non-test file. It would compile into the shipped binary for no reader.
- Don't weaken a check to get a lower number in fc-1. No cut is an accepted outcome.

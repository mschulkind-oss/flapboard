---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
next: "Execute Task cs-1 against internal/cli/cli.go and internal/cli/cli_test.go"
depends-on:
  - ./cli-siding-filter-alias.md
---

# Siding Filter Alias (`--siding`) for `flapboard list` and `flapboard search` — Companion Build Plan

**Status:** 2026-12-11. Ready to build against `072faa2`.

> **Precedence.** [`cli-siding-filter-alias.md`](./cli-siding-filter-alias.md) owns all behavioral decisions, invariants, and scope boundaries (decisions D-CS1 through D-CS3). The tree wins on cosmetic fact; this plan is advice and is the first thing to be wrong. Stop and report (do not commit) if a predicted red test fails to fail, a named file is dirty with unrelated work, a named symbol is gone, the fix needs a file outside the fence, or an unrelated gate fails.

---

## 1. Scope and Acceptance Criteria

This plan implements [`cli-siding-filter-alias.md`](./cli-siding-filter-alias.md) in a single self-contained slice:

1. Add repeatable `--siding` flag to `cmdList` and `cmdSearch` in [`internal/cli/cli.go`](../../internal/cli/cli.go) as an alias for `--project`, documented in `--help`.
2. Reject passing both `--project` and `--siding` in `cmdList` and `cmdSearch` with a clear usage error before any HTTP call.
3. Add unit tests in [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) covering `list --siding`, `search --siding`, mutual-exclusion rejection on both subcommands, and `--help` output, and verify `just check-fast` passes.

---

## 2. File Map and Existing Code to Reuse

All paths are relative to the repository root (verified at `072faa2`):

```text
internal/cli/cli.go       # cmdList (~L1890), cmdSearch (~L1939): add repeatable --siding flag, conflict check, pass to buildFilterQuery
internal/cli/cli_test.go  # Add unit tests covering list --siding, search --siding, conflict errors, and --help output
```

### Reuse and Traps

- **Reuse `stringSlice` (`internal/cli/cli.go:43`):** Both `cmdList` (`~L1900`) and `cmdSearch` (`~L1950`) already bind `--project` via `var projects stringSlice` and `fs.Var(&projects, "project", "project filter (repeatable)")`. Declare a separate `var sidings stringSlice` and `fs.Var(&sidings, "siding", "siding filter, alias for --project (repeatable; mutually exclusive with --project)")` so mutual exclusion is trivially detected with `len(projects) > 0 && len(sidings) > 0`.
- **Reuse `buildFilterQuery` (`internal/cli/cli.go:3264`):** No signature change is needed. When `len(sidings) > 0`, pass `sidings` as the first argument (`projects`) to `buildFilterQuery(...)`.
- **Reuse `cmdFile` error phrasing (`internal/cli/cli.go:1158-1160`):** `cmdFile` returns `errors.New("cannot pass both --project and --siding/--external")`; in `cmdList` and `cmdSearch` return `errors.New("cannot pass both --project and --siding")`.
- **Reuse `TestCLIExternalBoardWorkflow` fixture pattern (`internal/cli/cli_test.go:990-1030`):** Creates a temporary hub + `httptest.Server`, files siding tickets (`podman`, `yeet`), and invokes `Run(...)` directly. Follow this pattern (or add a dedicated `TestCLISidingFilterAlias` test function) for fast, isolated coverage.
- **Trap (`cmdSearch` positional query extraction):** `cmdSearch` (`internal/cli/cli.go:1940`) calls `extractLeadingPositional(args)` before `fs.Parse(flagArgs)`. Test both `search "Slirp" --siding podman` and `search --siding podman "Slirp"` to confirm both orderings work.
- **Trap (`--help` exit code in `flag.ContinueOnError`):** `Run([]string{"list", "--help"}, ...)` writes flag usage to `stderr` (via `fs.SetOutput(stderr)`) and returns `flag.ErrHelp` (handled by `Run`). Check `stderr` for `--siding` when verifying `--help` output.

---

## Tasks

### Task cs-1: Add `--siding` alias to `flapboard list` and `flapboard search` with mutual-exclusion check and unit tests

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - `flapboard list --siding <source>` and `flapboard search --siding <source>` filter identically to `--project <source>` (repeatable, forwarding to the `project` query parameter).
  - Passing both `--project` and `--siding` on either `list` or `search` returns a clear usage error (`cannot pass both --project and --siding`) and exits non-zero before any HTTP call.
  - Both `list --help` and `search --help` document `--siding`.
  - `watch --for` filtering (`FLAPBOARD-2`) and HTTP/server code are untouched.
- **Preconditions:** Worktree clean on the lane branch; `cmdList` (`internal/cli/cli.go:1890`) and `cmdSearch` (`internal/cli/cli.go:1939`) match the map above.
- **Tests first:** Add `TestCLISidingFilterAlias` in [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) covering:
  1. `list --siding podman` returns `PODMAN-1` and excludes `YEET-1` and managed project tickets (matching `list --project podman`).
  2. Repeatable `list --siding podman --siding yeet` returns both `PODMAN-1` and `YEET-1`.
  3. `search "Slirp" --siding podman` and `search --siding podman "Slirp"` both return `PODMAN-1` and exclude non-matching boards (matching `search --project podman`).
  4. `list --project app --siding podman` and `search "Slirp" --project app --siding podman` both exit non-zero and print a clear error mentioning `--project` and `--siding`.
  5. `list --help` and `search --help` both include `--siding` in their output.
  - Red command: `go test -timeout 60s -run TestCLISidingFilterAlias ./internal/cli/...` (fails with `flag provided but not defined: -siding`).
- **Change:**
  - `internal/cli/cli.go` (`cmdList`, `~L1900-L1915`): add `var sidings stringSlice` and `fs.Var(&sidings, "siding", "siding filter, alias for --project (repeatable; mutually exclusive with --project)")`; after `fs.Parse`, check `if len(projects) > 0 && len(sidings) > 0 { return errors.New("cannot pass both --project and --siding") }`; pass `sidings` instead of `projects` to `buildFilterQuery` when `len(sidings) > 0`.
  - `internal/cli/cli.go` (`cmdSearch`, `~L1950-L1965`): same `sidings` flag registration, conflict check, and `buildFilterQuery` argument selection.
- **Gates:**
  - `go test -timeout 60s -run TestCLISidingFilterAlias ./internal/cli/...`
  - `go test -timeout 60s ./internal/cli/...`
  - `just check-fast`
- **Fences:** Touch only `internal/cli/cli.go` and `internal/cli/cli_test.go` (tier-3 reminder; do not edit server, hub, index, model, or `watch` code).
- **Commit message:** `feat(cli): add --siding alias to list and search`
- **Report:** Paste the red test output, the green targeted test + `just check-fast` output, and any cosmetic line drift encountered.
- **Criteria:**
  - **c1:** `flapboard list --siding <source>` and `flapboard search --siding <source>` filter to that siding/project identically to `--project <source>` (including repeatable `--siding`).
  - **c2:** Passing both `--project` and `--siding` on either `list` or `search` returns a clear usage error (`cannot pass both --project and --siding`) and exits non-zero.
  - **c3:** `flapboard list --help` and `flapboard search --help` both document `--siding`.
  - **c4:** Unit tests in `internal/cli/cli_test.go` cover `list --siding`, `search --siding`, conflict rejection on both commands, and `--help` output, and `just check-fast` passes.

---

## Ships with

- **Unit tests:** `TestCLISidingFilterAlias` in [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) exercising `list --siding`, repeatable `--siding`, `search --siding` (both query-first and flag-first), `--project` + `--siding` conflict errors on `list` and `search`, and `--help` output on `list` and `search`.
- **CLI help:** Automatic via `flag.FlagSet` registration on `cmdList` and `cmdSearch`.
- **Cheap and yours:** Whether to extract a small local helper (e.g. `resolveProjectOrSiding(projects, sidings []string) ([]string, error)`) or inline the 4-line check in `cmdList` and `cmdSearch`.

## Don't

- Don't modify `cmdWatch` or `--for` filtering (explicitly out of scope; tracked under `FLAPBOARD-2`).
- Don't modify `internal/server/` or add a new HTTP query parameter (breaks client/server skew compatibility and is unnecessary).
- Don't add `--external` to `list` or `search` (not requested by `FLAPBOARD-15`).

## Verification Commands

```bash
go test -timeout 60s -run TestCLISidingFilterAlias ./internal/cli/...
go test -timeout 60s ./internal/cli/...
just check-fast
```

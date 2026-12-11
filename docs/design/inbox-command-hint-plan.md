---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
next: "Execute Task ih-1 against internal/cli/cli.go, internal/cli/cli_test.go, and briefing/flapboard.md"
depends-on:
  - ./inbox-command-hint.md
---

# Targeted `flapboard inbox` Unknown-Command Hint and Briefing Alignment — Companion Build Plan

**Status:** 2026-12-11. Ready to build against `e2b5bef`.

> **Precedence.** [`inbox-command-hint.md`](./inbox-command-hint.md) owns all behavioral decisions, invariants, and scope boundaries (decisions D-IH1 through D-IH3). The tree wins on cosmetic fact; this plan is advice and is the first thing to be wrong. Stop and report (do not commit) if a predicted red test fails to fail, a named file is dirty with unrelated work, a named symbol is gone, the fix needs a file outside the fence, or an unrelated gate fails.

---

## 1. Scope and Acceptance Criteria

This plan implements [`inbox-command-hint.md`](./inbox-command-hint.md) in a single self-contained slice:

1. Add a targeted `case "inbox":` branch in `Run` in [`internal/cli/cli.go`](../../internal/cli/cli.go) that writes a concise suggestion to `stderr` pointing to `flapboard attention --for <slug>` and `flapboard list --project inbox` (without calling `printUsage(stderr)`) and returns exit code `2`.
2. Update the check-in bullet in [`briefing/flapboard.md`](../../briefing/flapboard.md) so it explicitly names `flapboard attention --for <slug>` alongside checking the untargeted `inbox` holding queue.
3. Add a unit test in [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) covering `flapboard inbox` (bare and with trailing flags) and verify `just check-ci` passes.

---

## 2. File Map and Existing Code to Reuse

All paths are relative to the repository root (verified at `e2b5bef`):

```text
internal/cli/cli.go       # Run (~L112-L120): add case "inbox": printing targeted hint to stderr and returning 2 (no printUsage dump)
internal/cli/cli_test.go  # Add TestInboxCommandHint alongside TestSingularProjectHint (~L2692-L2708)
briefing/flapboard.md     # Final check-in bullet (~L11): clarify flapboard attention --for <slug> vs inbox holding queue
```

### Reuse and Traps

- **Mirror `TestSingularProjectHint` in [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) (~L2692):** Tests `Run` directly with `strings.NewReader("")` and `bytes.Buffer` for `stdout`/`stderr`, zero network or temp-dir setup, asserting exit code `2` and expected `stderr` substrings.
- **Trap (do not copy `printUsage(stderr)` from `case "project":`):** `case "project":` (`cli.go` ~L112-L115) calls `printUsage(stderr)`, which dumps ~30 lines of full CLI help. `case "inbox":` must **not** call `printUsage(stderr)` (decision D-IH3); assert in `TestInboxCommandHint` that `stderr` does not contain `Host / admin commands:` and that `stdout` is empty.
- **Trap (Markdown check on `briefing/flapboard.md`):** Repository rules require `uvx vantage-check briefing/flapboard.md` to pass on any changed Markdown file.

---

## Tasks

### Task ih-1: Add `case "inbox":` hint in `Run`, clarify `briefing/flapboard.md`, and add unit test

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - `flapboard inbox` (with or without extra args such as `--for <slug>` or `--json`) writes a targeted hint to `stderr` pointing to `flapboard attention --for <slug>` (for pending attention) and `flapboard list --project inbox` (for the untargeted holding queue), leaves `stdout` empty, does **not** dump full `printUsage` help, and returns exit code `2`.
  - Do not add an actual `inbox` subcommand that aliases `attention` or `list`.
  - `briefing/flapboard.md` explicitly names `flapboard attention --for <slug>` alongside checking the `inbox` holding queue.
- **Preconditions:** Worktree clean on the lane branch; `Run` in `internal/cli/cli.go` (~L112-L120), `TestSingularProjectHint` in `internal/cli/cli_test.go` (~L2692-L2708), and bullet 7 of `briefing/flapboard.md` (~L11) match the map above.
- **Tests first:** Add `TestInboxCommandHint` in [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) right after `TestSingularProjectHint`:
  - Exercise `{"inbox"}`, `{"inbox", "--for", "tillr"}`, and `{"inbox", "--json"}`.
  - Assert `rc == 2`, `stdout.Len() == 0`, `stderr` contains `unknown command "inbox"`, `flapboard attention --for <slug>`, and `flapboard list --project inbox`, and `stderr` does **not** contain `Host / admin commands:`.
  - Red command: `go test -timeout 60s -run TestInboxCommandHint ./internal/cli/...` (fails because `inbox` hits `default:` and dumps full usage without either targeted command).
- **Change:**
  - `internal/cli/cli.go` (`Run`, ~L112-L120): add `case "inbox":` right after `case "project":`, writing the targeted message to `stderr` (naming `unknown command "inbox"`, `flapboard attention --for <slug>`, and `flapboard list --project inbox`) and returning `2` without calling `printUsage(stderr)`.
  - `briefing/flapboard.md` (final bullet, ~L11): replace `drain \`inbox\`` with wording that explicitly names `flapboard attention --for <slug>` (draining pending attention) alongside checking the untargeted `inbox` holding queue (`flapboard list --project inbox`).
- **Gates:**
  - `go test -timeout 60s -run TestInboxCommandHint ./internal/cli/...`
  - `go test -timeout 60s ./internal/cli/...`
  - `uvx vantage-check briefing/flapboard.md`
  - `just check-ci`
- **Fences:** Touch only `internal/cli/cli.go`, `internal/cli/cli_test.go`, and `briefing/flapboard.md` (tier-3 reminder; do not edit server, hub, index, model, or other CLI subcommands).
- **Commit message:** `feat(cli): add targeted inbox command hint and clarify briefing`
- **Report:** Paste the red test output, the green targeted test + `uvx vantage-check briefing/flapboard.md` + `just check-ci` output, and any cosmetic line drift encountered.
- **Criteria:**
  - **c1:** Running `flapboard inbox` (bare or with trailing args) exits `2`, leaves `stdout` empty, and prints a targeted suggestion to `stderr` pointing to `flapboard attention --for <slug>` and `flapboard list --project inbox` without dumping full usage help.
  - **c2:** `briefing/flapboard.md` clarifies draining pending attention (`flapboard attention --for <slug>`) vs checking the untargeted `inbox` holding queue (`flapboard list --project inbox`) and passes `uvx vantage-check briefing/flapboard.md`.
  - **c3:** Unit test `TestInboxCommandHint` in `internal/cli/cli_test.go` covers `flapboard inbox` and `just check-ci` passes.

---

## Ships with

- **Unit tests:** `TestInboxCommandHint` in [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) exercising `inbox`, `inbox --for tillr`, and `inbox --json`, asserting exit code `2`, empty `stdout`, targeted `stderr` commands, and absence of the full usage dump.
- **Agent briefing:** Updated check-in bullet in [`briefing/flapboard.md`](../../briefing/flapboard.md), verified with `uvx vantage-check briefing/flapboard.md`.
- **Cheap and yours:** Exact phrasing and line layout of the two-to-three-line `stderr` hint, provided it contains `unknown command "inbox"`, `flapboard attention --for <slug>`, and `flapboard list --project inbox` and does not dump `printUsage(stderr)`.

## Don't

- Don't implement an `inbox` subcommand or alias `attention` (explicitly out of scope in `FLAPBOARD-3`).
- Don't call `printUsage(stderr)` in `case "inbox":` (defeats the goal of avoiding a full help dump).
- Don't modify `case "project":` or other CLI subcommands.

## Verification Commands

```bash
go test -timeout 60s -run TestInboxCommandHint ./internal/cli/...
go test -timeout 60s ./internal/cli/...
uvx vantage-check briefing/flapboard.md
just check-ci
```

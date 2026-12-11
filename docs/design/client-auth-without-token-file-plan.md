---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
next: "Execute Task ca-1 against internal/cli/cli.go and internal/cli/cli_test.go"
depends-on:
  - ./client-auth-without-token-file.md
---

# Host/Jail Client Auth Without Mounted Token Files — Companion Build Plan

**Status:** 2026-12-11. Ready to build against `ee2b5e5`.

> **Precedence.** [`client-auth-without-token-file.md`](./client-auth-without-token-file.md) owns all behavioral decisions, invariants, and scope boundaries (decisions D-CA1 through D-CA4). The tree wins on cosmetic fact; this plan is advice and is the first thing to be wrong. Stop and report (do not commit) if a predicted red test fails to fail, a named file is dirty with unrelated work, a named symbol is gone, the fix needs a file outside the fence, or an unrelated gate fails.

---

## 1. Scope and Acceptance Criteria

This plan implements [`client-auth-without-token-file.md`](./client-auth-without-token-file.md) in a single self-contained slice:

1. Extract a shared client auth-resolution helper in [`internal/cli/cli.go`](../../internal/cli/cli.go) used by both `newClient` and `doctorClientChecks`, supporting explicit `FLAPBOARD_AUTH=proxy` mode (skipping local token lookups and omitting the `Authorization` header; rejecting unknown `FLAPBOARD_AUTH` values).
2. Fall back cleanly when `FLAPBOARD_TOKEN_FILE` is missing (`os.ErrNotExist`) or empty after trimming: check `<config-dir>/token` then `config.yaml` `tokens` (`ResolveTokens()`), emit one concise warning to `stderr` (never `stdout`, never echoing the token secret), fail fast on non-`ErrNotExist` read errors, and return an actionable error mentioning `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy` when no fallback token exists and `FLAPBOARD_AUTH != proxy`.
3. Update `doctorClientChecks` so `FLAPBOARD_AUTH=proxy` passes `token` (`"proxy mode (FLAPBOARD_AUTH=proxy)"`) and `auth` (`"ok (<N> projects, proxy auth)"`) when `GET /v1/projects` succeeds without an `Authorization` header, and keeps fallback warnings on `stderr` so `--json` remains valid JSON.
4. Add unit/CLI tests in [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) covering implicit host config, missing `FLAPBOARD_TOKEN_FILE` fallback, actionable no-token errors, non-`ErrNotExist` failure, and `FLAPBOARD_AUTH=proxy` (including `doctor --client`), and verify `just check-fast` passes.

---

## 2. File Map and Existing Code to Reuse

All paths are relative to the repository root (verified at `ee2b5e5`):

```text
internal/cli/cli.go       # cmdDoctor (~L872), doctorClientChecks (~L941-L1069), newClient (~L3104-L3150), plus shared auth-resolution helper
internal/cli/cli_test.go  # Add unit/CLI tests covering implicit host config, missing FLAPBOARD_TOKEN_FILE fallback, and FLAPBOARD_AUTH=proxy (including doctor --client)
```

### Reuse and Traps

- **Reuse `config.DefaultConfigPath()` and `(*config.Config).ResolveTokens()` (`internal/config/config.go:155,533`):** Load `config.yaml` tokens through `ResolveTokens()` rather than hand-parsing `cfg.Tokens`. In `doctorClientChecks`, `cfg` is already loaded by `cmdDoctor` (`~L832`); reuse it when non-nil instead of re-loading from disk.
- **Reuse existing `Authorization` header guards (`internal/cli/cli.go:1013, 2869, 2960, 3176`):** Every outbound request path (`doctorClientChecks`, `watch` attention catch-up, `watch` SSE stream, and `apiClient.doJSON`) already skips setting `Authorization` when the token string is empty. Leaving `apiClient.token == ""` in `FLAPBOARD_AUTH=proxy` mode omits the header everywhere automatically.
- **Reuse `doctorTestHub`, `runDoctorJSON`, and `checkByName` (`internal/cli/cli_test.go:2295-2338`):** Use these helpers for `doctor --client --json` assertions. For proxy-auth tests, spin up a local `httptest.Server` whose `/v1/projects` handler asserts `r.Header.Get("Authorization") == ""` and returns `200 OK` with `{"projects":[{"slug":"a"},{"slug":"b"}]}` (since `doctorTestHub` requires `Bearer <token>`).
- **Trap (`stderr` plumbing in `newClient` and `doctorClientChecks`):** Today neither `newClient(baseURL, token, actor string)` (`cli.go:3104`, 20 callers in `cli.go` and 5 direct callers in `cli_test.go` at lines 1428, 2094, 2111, 2121, 2130) nor `doctorClientChecks` (`cli.go:941`, 1 caller at `cli.go:873`) takes `stderr io.Writer`. Writing fallback warnings to `os.Stderr` would bypass the `stderr` buffer in `Run(args, stdin, &out, &errBuf)` tests. Pass `stderr io.Writer` to `doctorClientChecks` and add `newClientWithStderr(baseURL, token, actor string, stderr io.Writer)` (routing `cmd*` callers through it and keeping `newClient` delegating with `os.Stderr` so existing direct test callers stay intact).
- **Trap (ambient container env vars in tests):** Sandboxed containers may have `FLAPBOARD_TOKEN_FILE` or `FLAPBOARD_AUTH` set in the environment. Explicitly reset `t.Setenv("FLAPBOARD_AUTH", "")`, `t.Setenv("FLAPBOARD_TOKEN", "")`, `t.Setenv("FLAPBOARD_TOKEN_FILE", "")`, and `t.Setenv("XDG_CONFIG_HOME", t.TempDir())` in every new test case.
- **Trap (`--json` stdout cleanliness):** Fallback warnings must go strictly to `stderr` (never `stdout`) so `flapboard doctor --client --json` emits valid JSON.
- **Trap (pure decision vs. effectful shell):** Separate auth-mode parsing and token-source selection from filesystem reads and `stderr` writes so `newClient` and `doctorClientChecks` share one resolution path and cannot drift.

---

## Tasks

### Task ca-1: Implement `FLAPBOARD_AUTH=proxy`, missing `FLAPBOARD_TOKEN_FILE` fallback, and CLI/doctor tests

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - `FLAPBOARD_AUTH` is trimmed and lowercased: `""` or `"token"` uses standard bearer-token mode; `"proxy"` skips `FLAPBOARD_TOKEN_FILE`, `<config-dir>/token`, and `config.yaml` token lookups and omits the `Authorization` header (even if `FLAPBOARD_TOKEN_FILE` points to a missing path); any other value fails fast naming the invalid value and valid values (`token`, `proxy`).
  - In token mode, precedence is: `--token` → `FLAPBOARD_TOKEN` → `FLAPBOARD_TOKEN_FILE` → `<config-dir>/token` → first non-empty token from `config.yaml` `ResolveTokens()`.
  - When `FLAPBOARD_TOKEN_FILE` fails with `errors.Is(err, os.ErrNotExist)` (or is empty after trimming), fall back to `<config-dir>/token` then `config.yaml` `tokens`. If a fallback token is found, emit one concise warning line to `stderr` naming the missing path and fallback source (never echoing the secret). If no fallback token exists, return an actionable error mentioning `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy`.
  - Non-`ErrNotExist` errors on `FLAPBOARD_TOKEN_FILE` (such as permission denied or reading a directory) fail fast without falling back.
  - When `--token`, `FLAPBOARD_TOKEN`, and `FLAPBOARD_TOKEN_FILE` are all unset, silently check `<config-dir>/token` then `config.yaml` `tokens`: `newClient` preserves empty-token construction if none exist; `doctorClientChecks` fails `token` and `auth` with the actionable error mentioning `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy`.
  - In `doctor --client` with `FLAPBOARD_AUTH=proxy`, `token` passes with `"proxy mode (FLAPBOARD_AUTH=proxy)"` and `auth` sends `GET /v1/projects` with no `Authorization` header, passing with `"ok (<N> projects, proxy auth)"` on `200 OK` + valid projects JSON and failing on `401`/`403`/non-200/network/JSON errors.
  - Never echo a raw bearer token in `stdout`, `stderr`, or `--json` output; never write warnings to `stdout`.
- **Preconditions:** Worktree clean on the lane branch; `cmdDoctor` (`cli.go:815`), `doctorClientChecks` (`cli.go:941`), and `newClient` (`cli.go:3104`) match the map above.
- **Tests first:** Add `TestClientAuthResolution` in [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) covering:
  1. Implicit host config: no token env vars set, token resolved silently (empty `stderr`) from `~/.config/flapboard/token` and from `config.yaml` `tokens` (`ResolveTokens()`), verified via both a client command (`projects`) and `doctor --client --json`.
  2. Missing `FLAPBOARD_TOKEN_FILE` fallback: `FLAPBOARD_TOKEN_FILE` set to a nonexistent path falls back to `~/.config/flapboard/token` (and separately to `config.yaml` `tokens` when default token file is absent), succeeds in both `projects` and `doctor --client --json`, emits a concise warning on `stderr` naming the missing path and fallback source, does not echo the token secret, and keeps `doctor --json` stdout valid JSON.
  3. Missing `FLAPBOARD_TOKEN_FILE` with no fallback token: fails in both `projects` and `doctor --client --json` with an error mentioning `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy`.
  4. Non-`ErrNotExist` error on `FLAPBOARD_TOKEN_FILE` (e.g. a directory path): fails fast without falling back even when `~/.config/flapboard/token` exists.
  5. `FLAPBOARD_AUTH=proxy` (and `" PROXY "`): skips local token files (including a missing `FLAPBOARD_TOKEN_FILE`), sends no `Authorization` header on `projects` and `doctor --client --json`, passes `doctor` with `token` detail `"proxy mode (FLAPBOARD_AUTH=proxy)"` and `auth` detail `"ok (2 projects, proxy auth)"` on `200 OK`, and fails `auth` on `401`.
  6. Invalid `FLAPBOARD_AUTH` (e.g. `"bogus"`): fails fast naming `"bogus"`, `"token"`, and `"proxy"`.
  - Red command: `go test -timeout 60s -run TestClientAuthResolution ./internal/cli/...` (fails because `FLAPBOARD_AUTH=proxy` is ignored and missing `FLAPBOARD_TOKEN_FILE` returns `no such file or directory` immediately).
- **Change:**
  - `internal/cli/cli.go`: add a shared auth-resolution helper (pure auth-mode parser + precedence resolver returning token, source, proxy flag, optional warning string, and error).
  - `internal/cli/cli.go` (`newClient`, `~L3104-L3150`, plus `newClientWithStderr` and `cmd*` call sites): call the shared helper, write any fallback warning to `stderr`, and leave `apiClient.token == ""` in proxy mode.
  - `internal/cli/cli.go` (`cmdDoctor` `~L872`, `doctorClientChecks` `~L941-L1069`): pass `stderr` into `doctorClientChecks`, replace inline token lookup with the shared helper, write any fallback warning to `stderr`, allow `auth` check to run without a token in proxy mode with `"ok (%d projects, proxy auth)"` detail, and surface the actionable error when no token is available in token mode.
- **Gates:**
  - `go test -timeout 60s -run TestClientAuthResolution ./internal/cli/...`
  - `go test -timeout 60s -run "TestDoctorClientModes|TestNewClientURLResolution" ./internal/cli/...`
  - `go test -timeout 60s ./internal/cli/...`
  - `just check-fast`
- **Fences:** Touch only `internal/cli/cli.go` and `internal/cli/cli_test.go` (tier-3 reminder; do not edit server, hub, config schema, index, model, or web UI files).
- **Commit message:** `feat(cli): support FLAPBOARD_AUTH=proxy and missing FLAPBOARD_TOKEN_FILE fallback`
- **Report:** Paste the red test output, the green targeted tests + `just check-fast` output, and any cosmetic line drift encountered.
- **Criteria:**
  - **c1:** `FLAPBOARD_AUTH=proxy` in `newClient` and `flapboard doctor --client` skips local token files, omits the `Authorization` header, and reports `doctor --client` healthy when `GET /v1/projects` returns `200 OK`; invalid `FLAPBOARD_AUTH` values fail fast.
  - **c2:** Missing (or empty) `FLAPBOARD_TOKEN_FILE` falls back to `<config-dir>/token` then `config.yaml` `tokens` with one concise `stderr` warning (never leaking the token or polluting `stdout`); non-`ErrNotExist` errors fail fast; missing fallback in non-proxy mode returns an actionable error mentioning `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy`.
  - **c3:** Implicit host config (`~/.config/flapboard/token` and `config.yaml` `tokens`) authenticates cleanly without warnings in both client commands and `doctor --client`.
  - **c4:** Unit/CLI tests in `internal/cli/cli_test.go` cover all modes above and `just check-fast` passes.

---

## Ships with

- **Unit/CLI tests:** `TestClientAuthResolution` in [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) exercising implicit host config, missing `FLAPBOARD_TOKEN_FILE` fallback (`token` file and `config.yaml` `tokens`), no-fallback actionable error, non-`ErrNotExist` error, `FLAPBOARD_AUTH=proxy` (`projects` + `doctor --client --json` `200` and `401`), and invalid `FLAPBOARD_AUTH`.
- **Error and warning text:** Concise single-line `stderr` fallback warning (no token secret) and actionable no-token error naming `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy`.
- **Cheap and yours:** Exact struct/function names for the internal auth-resolution helper and exact wording of the single-line `stderr` warning, provided it names the missing `FLAPBOARD_TOKEN_FILE` path and fallback source without echoing the token.

## Don't

- Don't modify `internal/server/`, HTTP routes, or `config.yaml` schema (out of scope; breaks client/server skew compatibility and is unnecessary).
- Don't add a new CLI flag for proxy auth mode (`FLAPBOARD_AUTH=proxy` is the sole control surface per D-CA1).
- Don't fall back on permission denied (`EACCES`) or other non-`ErrNotExist` read errors on `FLAPBOARD_TOKEN_FILE` (per D-CA2).
- Don't write fallback warnings to `stdout` (breaks `--json` callers).

## Verification Commands

```bash
go test -timeout 60s -run TestClientAuthResolution ./internal/cli/...
go test -timeout 60s -run "TestDoctorClientModes|TestNewClientURLResolution" ./internal/cli/...
go test -timeout 60s ./internal/cli/...
just check-fast
```

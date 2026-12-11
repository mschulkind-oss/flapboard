---
status: accepted
stage: DECIDED
owner: mschulkind
---

# Host/Jail Client Auth Without Mounted Token Files (`FLAPBOARD_AUTH=proxy` and Missing `FLAPBOARD_TOKEN_FILE` Fallback)

**Status:** 2026-12-11. Design settled against `14a28c6`; zero open questions.

> **In short.** `flapboard` clients support an explicit `FLAPBOARD_AUTH=proxy` mode that skips local token files and omits the `Authorization` header for a host-side reverse proxy. When `FLAPBOARD_TOKEN_FILE` points to a missing path, clients fall back to `~/.config/flapboard/token` or `config.yaml` tokens with a stderr warning instead of failing immediately.

**Why it matters.** A sandboxed container can reach the hub through a host-side HTTP proxy without any token file mounted inside the container. Conversely, `FLAPBOARD_TOKEN_FILE=/ctx/flapboard-token` can leak into a host shell (such as a `host-self` container setup that runs in the host namespace without `/ctx` mounted). Today, every CLI command and `flapboard doctor --client` fail immediately with `open /ctx/flapboard-token: no such file or directory`, even when `~/.config/flapboard/token` or `config.yaml` tokens are readable (`FLAPBOARD-16`).

**The shape.** Extract a pure client auth-resolution decision shared by `newClient` and `doctorClientChecks` in `internal/cli/cli.go`. Support `FLAPBOARD_AUTH=proxy`, missing-file fallback for `FLAPBOARD_TOKEN_FILE`, and actionable errors when no token is available.

**Cost.** Client-side CLI changes only (`internal/cli/cli.go` and `internal/cli/cli_test.go`). Existing hub HTTP routes, server auth middleware, and on-disk config formats stay unchanged and compatible across skewed client and server versions.

**Start at [§2](#2-client-auth-resolution)** — the auth mode rules, token fallback precedence, and `flapboard doctor --client` checks.

**Needs your ruling:** None.

**Reads with:** [`client-doctor-and-watch-actor-scope.md`](./client-doctor-and-watch-actor-scope.md) (client-mode `flapboard doctor` check sequence), [`founding.md`](./founding.md) (hub bearer authentication and reverse-proxy actor/scope headers).

---

## 1. Problem and Goal

In `internal/cli/cli.go`, both `newClient` and `doctorClientChecks` read `FLAPBOARD_TOKEN_FILE` before checking `~/.config/flapboard/token`. When `FLAPBOARD_TOKEN_FILE` is set to a path that does not exist, both return `read FLAPBOARD_TOKEN_FILE <path>: open <path>: no such file or directory` immediately. Neither falls back to `~/.config/flapboard/token` or `config.yaml` tokens.

In addition, neither `newClient` nor `doctorClientChecks` recognizes proxy-injected authentication. A client talking to a host-side HTTP proxy that attaches `Authorization: Bearer ...` on the host has no local token file. Today, `flapboard doctor --client` fails both its `token` and `auth` checks when no local token is present.

The goal is to:

1. Support explicit `FLAPBOARD_AUTH=proxy` mode in `newClient` and `flapboard doctor --client`.
2. Fall back cleanly when `FLAPBOARD_TOKEN_FILE` does not exist (`os.IsNotExist`), printing a concise warning to `stderr`.
3. Return an actionable error naming `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy` when `FLAPBOARD_TOKEN_FILE` is missing and no fallback token exists.

---

## 2. Client Auth Resolution

*(From operator request `FLAPBOARD-16`, refined as designer decisions — owner may overturn.)*

### 2.1 Pure Decision vs. Effectful Shell

Separate auth-mode parsing and source-precedence logic from filesystem reads, `stderr` warnings, and HTTP calls. A shared helper resolves client auth inputs for both `newClient` and `doctorClientChecks` so the two paths never drift.

Concurrency does not arise: CLI commands and `flapboard doctor --client` are single-shot synchronous invocations with no shared mutable state.

### 2.2 `FLAPBOARD_AUTH` Modes

Read `FLAPBOARD_AUTH` from the environment, trimmed of whitespace and lowercased.

- **`""` (default) or `"token"`:** Standard bearer-token mode. Resolve a bearer token using the precedence in [§2.3](#23-token-precedence-and-missing-file-fallback).
- **`"proxy"`:** Explicit proxy-auth mode.
  - Skip `FLAPBOARD_TOKEN_FILE`, `<config-dir>/token` (`~/.config/flapboard/token`), and `config.yaml` token lookups.
  - Leave `apiClient.token` empty so HTTP requests omit the `Authorization` header and let the host-side proxy inject it.
  - Do not fail when `FLAPBOARD_TOKEN_FILE` is unset or points to a missing path.
- **Any other value:** Fail fast with a clear error naming the invalid value and the valid values (`token`, `proxy`).

### 2.3 Token Precedence and Missing-File Fallback

When `FLAPBOARD_AUTH` is `""` or `"token"`, resolve the bearer token in this order:

1. Explicit `--token` flag.
2. `FLAPBOARD_TOKEN` environment variable.
3. `FLAPBOARD_TOKEN_FILE` environment variable (file contents trimmed of whitespace).
4. Default token file: `<config-dir>/token` (default `~/.config/flapboard/token`, or sibling `token` next to `--config` in `doctor`).
5. `config.yaml` `tokens` entries: load `config.yaml` from `--config` (in `doctor`) or `config.DefaultConfigPath()` and take the first non-empty token returned by `(*config.Config).ResolveTokens()`.

**Missing `FLAPBOARD_TOKEN_FILE` behavior:**

- If `FLAPBOARD_TOKEN_FILE` is set and `os.ReadFile` fails with `errors.Is(err, os.ErrNotExist)`:
  - Do not fail immediately.
  - Try step 4 (`<config-dir>/token`), then step 5 (`config.yaml` `tokens`).
  - If a fallback token is found, use it and emit a single-line warning to `stderr`. The warning names the missing `FLAPBOARD_TOKEN_FILE` path and the fallback source used, and never echoes the token secret.
  - If neither fallback yields a non-empty token, return an actionable error mentioning `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy`.
- If `FLAPBOARD_TOKEN_FILE` fails with any other error (such as permission denied or a directory read error), return that file error immediately without falling back.
- If `FLAPBOARD_TOKEN_FILE` exists and is readable but empty after trimming whitespace, treat it as missing and run the same fallback sequence.

**Implicit host config (no `FLAPBOARD_TOKEN_FILE` set):**

- If `--token`, `FLAPBOARD_TOKEN`, and `FLAPBOARD_TOKEN_FILE` are all unset, try step 4 (`<config-dir>/token`) and then step 5 (`config.yaml` `tokens`) silently without a warning.
- In `newClient`, if neither step 4 nor step 5 yields a token, preserve existing behavior and construct an `apiClient` with an empty token (so unauthenticated or proxy setups without `FLAPBOARD_TOKEN_FILE` do not break).
- In `doctorClientChecks`, if no token is found in token mode, fail the `token` and `auth` checks with the same actionable error mentioning `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy`.

### 2.4 `flapboard doctor --client` Behavior

Update `doctorClientChecks` (`internal/cli/cli.go`) to use the shared auth resolution:

- **In `FLAPBOARD_AUTH=proxy` mode:**
  - `token` check passes (`ok: true`) with detail `"proxy mode (FLAPBOARD_AUTH=proxy)"`.
  - `auth` check sends `GET <client_url>/v1/projects` with no `Authorization` header (timeout `5s`).
  - `auth` check passes on HTTP `200 OK` with valid `{"projects": [...]}` JSON, reporting `"ok (<N> projects, proxy auth)"`.
  - `auth` check fails on HTTP `401`, `403`, any other non-200 status, network error, or invalid JSON.
- **In missing-`FLAPBOARD_TOKEN_FILE` fallback mode:**
  - `token` check passes (`ok: true`) with a detail identifying the fallback source (for example, `"from token file (fallback)"` or `"from config.yaml (fallback)"`) and writes the concise fallback warning to `stderr` (never `stdout`, so `--json` output remains valid JSON).
  - `auth` check sends `GET <client_url>/v1/projects` with the resolved bearer token.
- **Forbidden behavior:** Never echo a raw bearer token in `stdout`, `stderr`, or `--json` output. Never write warnings to `stdout`.

### 2.5 Observable Outcomes (What Done Looks Like)

- With `FLAPBOARD_AUTH=proxy` and no local token file, client commands omit the `Authorization` header and `flapboard doctor --client` reports both `token` and `auth` healthy when `GET /v1/projects` returns `200 OK`.
- With `FLAPBOARD_TOKEN_FILE` pointing to a nonexistent path and a readable `~/.config/flapboard/token` or `config.yaml` token, client commands and `flapboard doctor --client` succeed and print one concise warning to `stderr`.
- With `FLAPBOARD_TOKEN_FILE` pointing to a nonexistent path, no fallback token, and `FLAPBOARD_AUTH != proxy`, client commands and `flapboard doctor --client` fail with an error mentioning `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy`.
- With no token environment variables set and only host config (`~/.config/flapboard/token` or `config.yaml` tokens), client commands and `flapboard doctor --client` authenticate cleanly without warnings.

---

## 3. Non-Goals

- **No hub server or HTTP API changes:** The server's bearer auth middleware and `--trust-actor-header` reverse-proxy mode ([`founding.md`](./founding.md)) already exist and remain unchanged.
- **No new CLI flags for auth mode:** Proxy mode is controlled solely via `FLAPBOARD_AUTH=proxy` as specified in `FLAPBOARD-16`.
- **No changes to `config.yaml` schema:** Existing `tokens` entries (`file` or inline `value`) are read via `(*config.Config).ResolveTokens()`.

---

## 4. Alternatives Considered

- **Auto-detect proxy mode whenever no local token is found:** Rejected because a missing token on a normal host should fail loudly in `doctor --client` rather than silently assuming a proxy will inject credentials. Explicit `FLAPBOARD_AUTH=proxy` keeps intent clear.
- **Silently fall back when `FLAPBOARD_TOKEN_FILE` is missing:** Rejected because a stale `FLAPBOARD_TOKEN_FILE` environment variable is a configuration smell that operators should notice via a concise `stderr` warning.
- **Fall back on permission errors (`EACCES`) for `FLAPBOARD_TOKEN_FILE`:** Rejected because a permission error means the configured file exists and is misconfigured; failing fast prevents masking real filesystem permission bugs.

---

## 5. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D-CA1 | Support `FLAPBOARD_AUTH=proxy` (trimmed, case-insensitive; default `""`/`"token"`, reject unknown values) in `newClient` and `doctorClientChecks`, skipping local token lookups and omitting the `Authorization` header. *(From operator request FLAPBOARD-16 / designer decision — owner may overturn)* | 2026-12-11 | [§2.2](#22-flapboard_auth-modes) | No |
| D-CA2 | When `FLAPBOARD_TOKEN_FILE` is missing (`os.ErrNotExist`) or empty and neither `--token` nor `FLAPBOARD_TOKEN` is set, fall back to `<config-dir>/token` then `config.yaml` `tokens` (`ResolveTokens()`), printing one concise warning to `stderr`; fail fast on non-NotExist read errors. *(From operator request FLAPBOARD-16 / designer decision — owner may overturn)* | 2026-12-11 | [§2.3](#23-token-precedence-and-missing-file-fallback) | No |
| D-CA3 | When `FLAPBOARD_TOKEN_FILE` is missing, no fallback token exists, and `FLAPBOARD_AUTH != proxy`, return an actionable error mentioning `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy`. *(From operator request FLAPBOARD-16 / designer decision — owner may overturn)* | 2026-12-11 | [§2.3](#23-token-precedence-and-missing-file-fallback) | No |
| D-CA4 | In `flapboard doctor --client`, treat `FLAPBOARD_AUTH=proxy` as healthy when `GET /v1/projects` returns `200 OK` without a local token, and keep all fallback warnings on `stderr` so `--json` output stays valid JSON. *(From operator request FLAPBOARD-16 / designer decision — owner may overturn)* | 2026-12-11 | [§2.4](#24-flapboard-doctor---client-behavior) | No |

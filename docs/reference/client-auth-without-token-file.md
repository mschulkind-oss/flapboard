---
status: accepted
stage: CURRENT
verified: 2026-12-11
verified_commit: a0ba49f
covers:
  - internal/cli/cli.go
tags: [cli, auth, proxy, doctor]
---

# Host and Jail Client Authentication

**Status:** Verified 2026-12-11 against `a0ba49f`.

`flapboard` CLI commands and `flapboard doctor --client` share one client authentication resolver supporting both direct bearer-token hosts and sandboxed containers that reach the hub through a host-side reverse proxy without mounted token files. Explicit proxy mode (`FLAPBOARD_AUTH=proxy`) skips local token files and omits the `Authorization` header; in bearer-token mode, a missing or empty `FLAPBOARD_TOKEN_FILE` falls back to host configuration with a `stderr` warning instead of failing immediately.

| Component | Lives in |
| :--- | :--- |
| Auth mode parser and token resolver | `internal/cli` (`parseClientAuthMode`, `resolveClientAuth`, `clientAuthResolution`) |
| Client constructor and `stderr` plumbing | `internal/cli` (`newClient`, `newClientWithStderr`, `apiClient`) |
| Client-mode health and auth diagnostics | `internal/cli` (`doctorClientChecks`) |
| Config path and `config.yaml` token resolution | `internal/config` (`DefaultConfigPath`, `(*Config).ResolveTokens`) |

**Reads with:** [`client-doctor-and-watch-actor-scope.md`](./client-doctor-and-watch-actor-scope.md) (client-mode `flapboard doctor` check sequence and `watch` actor scope inference), [`founding.md`](../design/founding.md) (hub bearer authentication and `--trust-actor-header` reverse-proxy handling).

---

## Invariants

- **Single shared resolver.** Both `newClientWithStderr` and `doctorClientChecks` call `resolveClientAuth` in `internal/cli` so normal CLI commands and `flapboard doctor --client` never drift in mode parsing, precedence, or fallback behavior.
- **Explicit proxy opt-in.** `parseClientAuthMode` in `internal/cli/cli.go` enables proxy mode only when `FLAPBOARD_AUTH` trims and lowercases to `"proxy"`. Unknown `FLAPBOARD_AUTH` values fail fast rather than silently defaulting.

  > [!WARNING]
  > Do not auto-detect proxy mode when no local token is found. On a normal host, a missing token must fail loudly in `flapboard doctor --client` rather than silently assuming a reverse proxy will inject credentials.

- **Fail-fast on non-`ErrNotExist` token file errors.** In `resolveClientAuth` (`internal/cli/cli.go`), missing (`os.ErrNotExist`) or whitespace-empty `FLAPBOARD_TOKEN_FILE` paths trigger host-config fallback; any other `os.ReadFile` error (such as permission denied or a directory path) fails immediately without falling back.

  > [!WARNING]
  > Do not fall back on permission errors (`EACCES`) or other non-`ErrNotExist` read failures for `FLAPBOARD_TOKEN_FILE`. Those errors mean the configured path exists and is misconfigured; falling back would mask real filesystem permission bugs.

- **Loud fallback on stale `FLAPBOARD_TOKEN_FILE`.** Whenever a missing or empty `FLAPBOARD_TOKEN_FILE` falls back to a host token, `resolveClientAuth` populates `clientAuthResolution.warning` and `newClientWithStderr` / `doctorClientChecks` write that single concise warning line to `stderr` naming the missing path and the fallback source.

  > [!WARNING]
  > Do not make missing-`FLAPBOARD_TOKEN_FILE` fallback silent. A stale `FLAPBOARD_TOKEN_FILE` leaked into a host shell is a configuration smell that operators need to see.

- **Secret and stream hygiene.** `resolveClientAuth` stores only source labels and file paths in `clientAuthResolution.source` and `clientAuthResolution.warning`, and `newClientWithStderr` and `doctorClientChecks` write `authRes.warning` exclusively to their `stderr` writer so machine-readable `--json` output on `stdout` stays valid JSON. Verified across `internal/cli/cli.go` via `rg -n 'authRes\.token|\.token\b' internal/cli/cli.go`: every reference to a resolved token is an empty-string check, assignment to `apiClient.token`, or `req.Header.Set("Authorization", "Bearer "+...)`, with zero references passing a token to `fmt`, `stdout`, `stderr`, or JSON encoders.
- **Single-shot synchronous execution.** `resolveClientAuth`, `newClientWithStderr`, and `doctorClientChecks` in `internal/cli/cli.go` run synchronously per invocation, building a fresh `clientAuthResolution` value and `apiClient` struct from flags, environment variables, and loaded config. Verified across `internal/cli/` via `rg -n '^var ' internal/cli/`: only `Version`, `githubProbeRunner`, and `preflightStopwords` exist as package-level variables, with zero shared mutable auth state across invocations.

---

## Auth Modes and Token Resolution

### Auth mode selection

`parseClientAuthMode` reads `FLAPBOARD_AUTH` from the environment, trims whitespace, and lowercases the value:

- **Token mode (default, `""` or `"token"`):** Resolves a bearer token through the precedence chain below.
- **Proxy mode (`"proxy"`):** Skips `FLAPBOARD_TOKEN_FILE`, `<config-dir>/token`, and `config.yaml` token lookups, leaves `apiClient.token` empty, and does not fail if `FLAPBOARD_TOKEN_FILE` is unset or points to a nonexistent path. Every `Authorization` header site in `internal/cli/cli.go` (verified via `rg -n 'Authorization' internal/cli/cli.go`: `doctorClientChecks`, `watch` attention/SSE requests, and `(*apiClient).doJSON`) guards `req.Header.Set("Authorization", ...)` on a non-empty token string, omitting the header when empty so a host-side reverse proxy can inject credentials.
- **Any other value:** Fails fast with an error naming the invalid value and the valid values (`token`, `proxy`).

### Token mode precedence

When running in token mode, `resolveClientAuth` checks sources in order and stops at the first non-empty trimmed token:

1. Explicit `--token` flag.
2. `FLAPBOARD_TOKEN` environment variable.
3. `FLAPBOARD_TOKEN_FILE` environment variable (file contents trimmed of whitespace).
4. Default token file: sibling `token` file next to the active config path (`--config` in `doctor`, otherwise `config.DefaultConfigPath()`).
5. `config.yaml` `tokens` entries: first non-empty trimmed token returned by `(*config.Config).ResolveTokens()`.

`newClientWithStderr` loads `config.yaml` from `config.DefaultConfigPath()` once and reuses it for both `ClientURL` resolution and `ResolveTokens()`. `doctorClientChecks` reuses the `*config.Config` already loaded by `cmdDoctor`.

### Failure and fallback behavior

- **Missing or empty `FLAPBOARD_TOKEN_FILE`:** If `os.ReadFile` fails with `errors.Is(err, os.ErrNotExist)` or the file contains only whitespace, `resolveClientAuth` continues to step 4 (`<config-dir>/token`) and step 5 (`config.yaml` `tokens`).
  - If a fallback token is found, it is used and a single-line warning naming the missing path and fallback source is written to `stderr`.
  - If neither fallback yields a token, resolution fails with an actionable error naming `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy`.
- **Other `FLAPBOARD_TOKEN_FILE` read errors:** Returned immediately as `read FLAPBOARD_TOKEN_FILE <path>: <err>` with no fallback.
- **Implicit host config (`--token`, `FLAPBOARD_TOKEN`, and `FLAPBOARD_TOKEN_FILE` all unset):** Steps 4 and 5 run silently with no warning. If neither yields a token:
  - Normal CLI commands (`newClientWithStderr`, `requireToken: false`) construct an `apiClient` with an empty token, preserving unauthenticated or proxy setups that do not set `FLAPBOARD_TOKEN_FILE`.
  - `flapboard doctor --client` (`doctorClientChecks`, `requireToken: true`) fails both its `token` and `auth` checks with the actionable no-token error naming `FLAPBOARD_TOKEN_FILE`, `~/.config/flapboard/token`, and `FLAPBOARD_AUTH=proxy`.

---

## Client-Mode Doctor Checks

`doctorClientChecks` in `internal/cli` passes `requireToken: true` and its `stderr` writer into `resolveClientAuth`:

- **Proxy mode (`FLAPBOARD_AUTH=proxy`):**
  - The `token` check passes, reporting proxy mode.
  - The `auth` check sends `GET <client_url>/v1/projects` with no `Authorization` header, bounded by a short single-digit-second HTTP timeout so a wedged hub surfaces as a failure rather than a hang.
  - The `auth` check passes on HTTP `200 OK` with a valid `{"projects": [...]}` JSON body, reporting the project count and proxy auth. It fails on HTTP `401`, `403`, any other non-200 status, network error, or invalid JSON.
- **Missing-`FLAPBOARD_TOKEN_FILE` fallback:**
  - The `token` check passes with a detail naming the fallback source and emits the warning to `stderr` (never `stdout`).
  - The `auth` check sends `GET <client_url>/v1/projects` with `Authorization: Bearer <token>`.

`newClientWithStderr` and `doctorClientChecks` accept an `io.Writer` for `stderr` so CLI subcommands and in-process tests capture fallback warnings without touching `stdout`. `newClient` remains a thin wrapper delegating to `newClientWithStderr` with `os.Stderr`.

---

## Scope Boundaries

- **No hub server or HTTP API changes:** Server-side bearer auth middleware and `--trust-actor-header` reverse-proxy handling live in `internal/server` and are unchanged by client auth resolution (verified via `rg -n 'FLAPBOARD_AUTH|parseClientAuthMode|resolveClientAuth' internal/server`, 0 matches).
- **No CLI flag for auth mode:** Proxy mode is controlled exclusively via `FLAPBOARD_AUTH=proxy` in `parseClientAuthMode` (`internal/cli/cli.go`); no auth-mode CLI flag is registered (verified across `internal/cli/` via `rg -n 'fs\.\w+\("auth' internal/cli/`, 0 matches).
- **No `config.yaml` schema changes:** Host config tokens continue to use the existing `tokens` entries resolved by `(*config.Config).ResolveTokens()` (verified via `rg -n 'FLAPBOARD_AUTH|parseClientAuthMode|resolveClientAuth' internal/config`, 0 matches).

---

## Current Values

Verified at `a0ba49f`. The prose above explains what each setting is for; this table is the only place exact constants, env var names, paths, and status strings are stated.

| Setting | Value | Defined in |
| :--- | :--- | :--- |
| Auth mode env var | `FLAPBOARD_AUTH` (`""` or `"token"`, `"proxy"`) | `internal/cli` (`parseClientAuthMode`) |
| Token env vars | `FLAPBOARD_TOKEN`, `FLAPBOARD_TOKEN_FILE` | `internal/cli` (`resolveClientAuth`) |
| Default config / token path | `config.DefaultConfigPath()` sibling `token` (`~/.config/flapboard/token`) | `internal/config`, `internal/cli` |
| CLI HTTP client timeout | `30s` | `internal/cli` (`newClientWithStderr`) |
| `doctor --client` HTTP timeout | `5s` | `internal/cli` (`doctorClientChecks`) |
| `doctor` `token` detail (proxy) | `"proxy mode (FLAPBOARD_AUTH=proxy)"` | `internal/cli` (`resolveClientAuth`) |
| `doctor` `token` detail (fallback) | `"from token file (fallback)"`, `"from config.yaml (fallback)"` | `internal/cli` (`resolveClientAuth`) |
| `doctor` `auth` detail (proxy) | `"ok (<N> projects, proxy auth)"` | `internal/cli` (`doctorClientChecks`) |
| `doctor` `auth` probe endpoint | `GET /v1/projects` | `internal/cli` (`doctorClientChecks`) |

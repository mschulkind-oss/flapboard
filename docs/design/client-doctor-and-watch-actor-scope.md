---
status: accepted
stage: DECIDED
---

# Client-Only `flapboard doctor` and `watch` Actor Scope Inference

**Status:** 2026-12-10. Nothing built. Evidence verified at `fcbafaa`.

> **In short.** `flapboard doctor` should auto-detect client-only hosts and verify remote hub connectivity and authentication without touching a local store or SQLite database, and `flapboard watch` should infer its default `--for` duty scope from `FLAPBOARD_ACTOR` when no explicit scope is supplied.

**Why it matters.** On client-only hosts (such as agent workspaces connecting to a remote hub via `FLAPBOARD_URL` or a `client_url`-only `config.yaml`), running `flapboard doctor` currently fails on missing local `store`, server `tokens`, and `bind_addr` checks and creates an unwanted local `flapboard.db` (`FLAPBOARD-24`). Similarly, agents with `FLAPBOARD_ACTOR=project:<slug>/agent` already set in their environment must redundantly pass `--for <slug>` to `flapboard watch`.

**The shape.** Add `--client`, `--server`, `--url`, `--token`, and `--json` flags to `cmdDoctor` with a pure mode-detection step separating client checks from server checks, and add a `model.CanonicalProject(os.Getenv("FLAPBOARD_ACTOR"))` fallback to `cmdWatch` when no explicit watch scope is provided.

**Cost.** Additive CLI flags and JSON output on `cmdDoctor` plus one fallback branch in `cmdWatch`; existing server-mode human output, HTTP endpoints, and on-disk formats remain unchanged and backwards-compatible across skewed client/server versions.

**Start at [§2](#2-client-only-flapboard-doctor)** — the pure mode-detection rule, client check sequence, and `--json` output contract.

**Needs your ruling:** None (every decision in [§5](#5-decision-ledger) is a settled operator-request or designer decision that the owner may overturn).

**Reads with:** [`founding.md`](./founding.md) (local-first hub architecture and canonical/ephemeral split), [`agent-attention-and-duty.md`](../reference/agent-attention-and-duty.md) (`--for` duty sets and `watch` catch-up semantics).

---

## 1. Problem and Scope

In `internal/cli/cli.go`, `cmdDoctor` currently accepts only `--config` and unconditionally runs local hub host checks: `config.Load`, `cfg.StoreDir`, `cfg.ResolveTokens`, `index.Open(cfg.DBPath)` (which creates `flapboard.db` on disk if absent), and `checkBindAddr`. On a client-only host where no local hub runs, every host check fails and `index.Open` leaves behind an empty SQLite database.

Separately, in `internal/cli/cli.go`, `cmdWatch` computes `dutyProjs := parseForProjects(forProjs)` (reading `--for` or `FLAPBOARD_FOR`) and returns an error whenever none of `--all`, `--for`/`FLAPBOARD_FOR`, `--project`, `--watcher`, `--topic`, or `--ticket` is provided — even when `FLAPBOARD_ACTOR` already identifies a project-scoped agent (e.g., `project:yolo-mac/agent`), which `model.CanonicalProject` in `internal/model/model.go` already knows how to parse.

### Goals and Non-Goals

**Goals:**

- Allow `flapboard doctor` to diagnose client-only hosts accurately via auto-detection or `--client`, without inspecting `store`, server `tokens`, `bind_addr`, or creating/opening `flapboard.db`.
- Preserve full local hub diagnostics in server mode (default on hub hosts, or forced via `--server`).
- Provide consistent `--json` output (`ok`, `mode`, `checks`) in both client and server modes.
- Infer `cmdWatch` `--for` duty scope from `FLAPBOARD_ACTOR` via `model.CanonicalProject` when no explicit scope is given.

**Non-Goals:**

- Modifying any HTTP server endpoint (`GET /v1/health` and `GET /v1/projects` already exist as `(*Server).handleHealth` and `(*Server).handleListProjects` in `internal/server/server.go`).
- Changing `config.yaml` schema or adding new required fields (`config.Config` in `internal/config/config.go` already defines `ClientURL` and `StoreDir`).
- Changing `cmdAttention` or other client subcommands beyond `cmdDoctor` and `cmdWatch`.

---

## 2. Client-Only `flapboard doctor`

*(From operator request `FLAPBOARD-24`, refined as designer decisions — owner may overturn.)*

### 2.1 CLI Surface

Extend `cmdDoctor` (`internal/cli/cli.go`) with five additive flags alongside existing `--config`:

| Flag | Type | Default | Purpose |
| :--- | :--- | :--- | :--- |
| `--client` | `bool` | `false` | Force remote hub client checks |
| `--server` | `bool` | `false` | Force local hub server checks |
| `--url` | `string` | `""` | Override remote hub URL (client mode) |
| `--token` | `string` | `""` | Override bearer token (client mode) |
| `--json` | `bool` | `false` | Emit structured JSON check summary |

### 2.2 Pure Mode Detection

Separate the mode choice (pure decision) from running diagnostic I/O (effectful shell). Given parsed flags (`forceClient`, `forceServer`, `flagURL`), environment (`envURL := strings.TrimSpace(os.Getenv("FLAPBOARD_URL"))`), and optionally loaded config (`cfg`, if present):

1. If `forceClient && forceServer`, return a flag error immediately (`--client and --server are mutually exclusive`) before running any checks or writing check output.
2. If `forceServer`, select **server** mode.
3. If `forceClient`, select **client** mode.
4. Otherwise (auto-detect):
   - If `strings.TrimSpace(flagURL) != ""` or `envURL != ""`, select **client** mode.
   - Else if `cfg != nil && strings.TrimSpace(cfg.ClientURL) != "" && strings.TrimSpace(cfg.StoreDir) == ""`, select **client** mode.
   - Otherwise, select **server** mode.

**Degenerate config handling:**

- When client mode is already determined by `--client`, `--url`, or `FLAPBOARD_URL` and no explicit `--config` path was passed, a missing default `config.yaml` (`os.IsNotExist`) is **not** a failure; the `config` check succeeds with detail `"default (not found)"`.
- If an explicit `--config <path>` does not exist, or if an existing config file fails to read or parse as YAML, the `config` check fails with the underlying error.
- When neither `--client`, `--url`, nor `FLAPBOARD_URL` is set and the default `config.yaml` is missing, mode defaults to **server** and `config` fails as today.

**Rejected alternatives:**

- *Requiring `--client` explicitly on every client-only host:* rejected because `flapboard doctor` would still fail by default on hosts configured with `FLAPBOARD_URL` or a `client_url`-only `config.yaml`, leaving the reported `FLAPBOARD-24` failure unfixed.
- *Auto-selecting client mode whenever `cfg.ClientURL != ""` even if `cfg.StoreDir != ""`:* rejected because a hub host may also configure `client_url` for local CLI convenience while still expecting `flapboard doctor` to validate its local store, SQLite/FTS5 index, and `bind_addr`.
- *Letting `--client` silently override `--server` (or vice versa) when both are passed:* rejected because conflicting explicit flags should fail fast with an error rather than silently ignoring one flag.

### 2.3 Client-Mode Check Sequence

In client mode, `cmdDoctor` must **not** stat `cfg.StoreDir`, resolve server `cfg.Tokens`, inspect token file permissions, open or create `cfg.DBPath` (`flapboard.db`), or probe `bind_addr`. Instead, it executes five ordered checks using an HTTP client with a `5s` timeout:

1. **`config`:** Reports `"loaded"` (or loaded path) when `config.Load` succeeded, `"default (not found)"` when optional default config is absent, or `ok: false` on explicit missing path / read / YAML parse error.
2. **`client_url`:** Resolves the remote hub URL in precedence order `--url` → `FLAPBOARD_URL` → `cfg.ClientURL` → `"http://" + config.DefaultBindAddr`, trimmed of whitespace and trailing `/`. Fails if empty or unparseable via `url.ParseRequestURI` (or missing scheme/host).
3. **`token`:** Resolves the bearer token in precedence order `--token` → `FLAPBOARD_TOKEN` → `FLAPBOARD_TOKEN_FILE` (read failure marks the check failed with the file error) → optional `<config-dir>/token` file fallback matching `newClient` in `internal/cli/cli.go`. Fails if no non-empty token is found. Detail reports only the token source (e.g., `"from --token"`, `"from FLAPBOARD_TOKEN"`, `"from FLAPBOARD_TOKEN_FILE"`, `"from token file"`) and never echoes the raw secret.
4. **`health`:** Sends `GET <client_url>/v1/health` (timeout `5s`). Passes on HTTP `200 OK` with a readable JSON body (reporting `epoch` when present, e.g., `"200 OK (epoch=<epoch>)"`, or `"200 OK"`). Fails on network error, non-200 status, or unreadable/invalid JSON. Skipped with `ok: false` if `client_url` failed.
5. **`auth`:** Sends `GET <client_url>/v1/projects` with `Authorization: Bearer <token>` (timeout `5s`). Passes on HTTP `200 OK` with valid `{"projects": [...]}` JSON, reporting `"ok (<N> projects)"`. Fails cleanly on missing token (e.g., `"no bearer token available"`), HTTP `401`/`403`/non-200 status, network error, or invalid JSON.

Concurrency does not arise: `cmdDoctor` is a single-shot synchronous CLI invocation with no shared mutable state.

**Rejected alternatives:**

- *Running local store/SQLite checks as non-fatal warnings in client mode:* rejected because `index.Open` creates an empty `flapboard.db` file on disk as a side effect, violating the client-only invariant that no local database is opened or created.
- *Checking only `/v1/health` and omitting `/v1/projects`:* rejected because `(*Server).handleHealth` is intentionally unauthenticated, so an invalid or revoked bearer token would falsely pass `doctor`.

### 2.4 Output Contract (Text and `--json`)

- **Text mode (default, `--json=false`):** Preserves the existing line format (`✓ %-14s %s\n` for passing checks, `✗ %-14s %v\n` for failing checks) in both server and client modes.
- **JSON mode (`--json=true`):** Suppresses the `✓`/`✗` text lines and writes a single indented JSON document to `stdout` in both server and client modes:
  ```json
  {
    "ok": true,
    "mode": "client",
    "checks": [
      {"name": "config", "ok": true, "detail": "loaded"},
      {"name": "client_url", "ok": true, "detail": "http://127.0.0.1:8311"},
      {"name": "token", "ok": true, "detail": "from FLAPBOARD_TOKEN"},
      {"name": "health", "ok": true, "detail": "200 OK (epoch=abc123)"},
      {"name": "auth", "ok": true, "detail": "ok (3 projects)"}
    ]
  }
  ```
  - `ok` (`bool`): `true` iff every check in `checks` succeeded.
  - `mode` (`string`): `"client"` or `"server"` (additive field).
  - `checks` (`[]doctorCheck`, always a JSON array, never `null`): ordered list of `{name, ok, detail}` objects, where `detail` holds the error string when `ok` is `false`.
- **Exit status:** Returns `nil` (exit `0`) when `ok` is `true`, and returns `errors.New("doctor found issues")` (exit `1`) when `ok` is `false`, after writing all checks (text or JSON).

**Rejected alternatives:**

- *Supporting `--json` only in client mode:* rejected because automation calling `flapboard doctor --json` needs a consistent schema across both hub hosts and client-only hosts.
- *Keying `checks` as a JSON object (`{"health": {...}}`) instead of an ordered slice:* rejected because it breaks the requested `checks: [{name, ok, detail}]` schema and drops deterministic check ordering.
- *Omitting the top-level `mode` field:* rejected because `mode` is strictly additive (consumers reading only `ok` and `checks` are unaffected) while allowing scripts and diagnostics to assert which mode ran.

---

## 3. Default `watch` Scope Inference from `FLAPBOARD_ACTOR`

*(From operator request `FLAPBOARD-24`, refined as designer decision — owner may overturn.)*

In `cmdWatch` (`internal/cli/cli.go`), scope resolution remains a pure step before constructing the API client:

1. Compute `dutyProjs := parseForProjects(forProjs)` (which already checks `--for` and falls back to `FLAPBOARD_FOR`).
2. Check whether any explicit scope was provided: `*all || len(dutyProjs) > 0 || len(projects) > 0 || len(watchers) > 0 || len(topics) > 0 || len(tickets) > 0`.
3. Only when **none** of those explicit scopes is provided:
   - Evaluate `inferred := model.CanonicalProject(os.Getenv("FLAPBOARD_ACTOR"))`.
   - If `inferred != ""`, set `dutyProjs = []string{inferred}` (identical to passing `--for <inferred>`).
   - If `inferred == ""` (env var unset, blank, or non-project actor such as `human:matt`), return the existing error verbatim: `watch requires a scope: pass --for <project>, --project, --watcher, --topic, --ticket, or --all`.

**Rejected alternatives:**

- *Always appending `FLAPBOARD_ACTOR`'s project to `dutyProjs` even when `--project`, `--topic`, `--ticket`, `--watcher`, or `--all` is set:* rejected because it would silently inject `--for` duty semantics (and self-echo suppression) into explicitly scoped watches.
- *Mapping `FLAPBOARD_ACTOR` to `--project` instead of `--for` (`dutyProjs`):* rejected because agent workspaces expect duty catch-up via `/v1/attention`, cross-project thread delivery, and self-echo suppression ([`agent-attention-and-duty.md`](../reference/agent-attention-and-duty.md)).
- *Treating non-project `FLAPBOARD_ACTOR` values (e.g., `human:matt`) as project slugs:* rejected because `model.CanonicalProject` intentionally returns `""` for non-project actors, ensuring humans without a project scope still receive the clear scope error.

---

## 4. Verification Expectations

- Unit tests in `internal/cli/cli_test.go` cover `cmdDoctor` in client mode triggered via (a) `client_url`-only `config.yaml` with empty `store_dir`, (b) `FLAPBOARD_URL`, and (c) `--client` against an `httptest.Server` hub, verifying:
  - all five checks pass in both text and `--json` modes;
  - no `flapboard.db` is created on disk;
  - bad bearer token fails `auth` cleanly (`ok: false`);
  - unreachable hub fails `health` cleanly (`ok: false`);
  - `--client` + `--server` returns a flag error.
- Unit tests in `internal/cli/cli_test.go` cover `cmdWatch` scope inference from `FLAPBOARD_ACTOR` (project actor infers `--for <slug>`, non-project or empty actor still returns `watch requires a scope: ...`, and explicit scopes override `FLAPBOARD_ACTOR`).
- `just check-ci` passes cleanly.

---

## 5. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| `D-1` | Auto-detect `cmdDoctor` client mode when `--client`, `--url`, `FLAPBOARD_URL`, or (`cfg.ClientURL != ""` with `cfg.StoreDir == ""`) is present unless `--server` is passed; reject `--client` + `--server` with a flag error. Rejected requiring `--client` explicitly on every client host (leaves `FLAPBOARD-24` broken), rejected triggering client mode whenever `cfg.ClientURL != ""` on hub hosts with a local `StoreDir`, and rejected silently letting one conflicting flag win. *(From operator request `FLAPBOARD-24`; designer specified `--url` trigger and mutual-exclusion error — owner may overturn.)* | 2026-12-10 | [§2.2](#22-pure-mode-detection) | No |
| `D-2` | In client mode, skip `store`, server `tokens`, `bind_addr`, and SQLite (`flapboard.db`) completely and run five checks (`config`, `client_url`, `token`, `health` via `GET /v1/health`, `auth` via authenticated `GET /v1/projects`) with a `5s` HTTP timeout and redacted token details. Rejected running local checks as warnings (creates `flapboard.db` on disk) and rejected probing only unauthenticated `/v1/health` (misses invalid tokens). *(From operator request `FLAPBOARD-24`; designer specified `5s` timeout and token redaction — owner may overturn.)* | 2026-12-10 | [§2.3](#23-client-mode-check-sequence) | No |
| `D-3` | Add `--json` to `cmdDoctor` emitting `{"ok": bool, "mode": "client"\|"server", "checks": [{"name", "ok", "detail"}]}` in both modes while preserving existing human output unchanged. Rejected client-only `--json` (breaks uniform scripting across host types), rejected a check-name map instead of an ordered array (breaks requested schema and ordering), and rejected omitting additive `mode`. *(From operator request `FLAPBOARD-24`; designer added additive `mode` field — owner may overturn.)* | 2026-12-10 | [§2.4](#24-output-contract-text-and---json) | No |
| `D-4` | In `cmdWatch`, fall back to `dutyProjs = []string{model.CanonicalProject(os.Getenv("FLAPBOARD_ACTOR"))}` only when no explicit scope (`--all`, `--for`/`FLAPBOARD_FOR`, `--project`, `--watcher`, `--topic`, `--ticket`) is given; keep the existing scope error when still empty. Rejected merging `FLAPBOARD_ACTOR` with explicit scopes (alters explicit filters), rejected mapping to `--project` instead of `--for` (loses duty catch-up and self-echo suppression), and rejected accepting non-project actors. *(From operator request `FLAPBOARD-24` — owner may overturn.)* | 2026-12-10 | [§3](#3-default-watch-scope-inference-from-flapboard_actor) | No |

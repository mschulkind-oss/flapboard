---
title: "Client-Only `flapboard doctor` and `watch` Actor Scope Inference"
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: e9384a7
covers:
  - internal/cli/cli.go
  - internal/model/model.go
tags: [cli, doctor, watch, actor, scope]
summary: "Client-only mode detection, remote health/auth diagnostics, and JSON output for flapboard doctor, plus FLAPBOARD_ACTOR duty-scope inference in flapboard watch."
---

# Client-Only `flapboard doctor` and `watch` Actor Scope Inference

**Status:** Verified 2026-12-20 against `e9384a7`.

`flapboard doctor` auto-detects client-only hosts and verifies remote hub connectivity and authentication without inspecting a local store or opening `flapboard.db`, while preserving full local host diagnostics in server mode and a shared `--json` schema across both modes. Separately, `flapboard watch` infers its default `--for` duty scope from `FLAPBOARD_ACTOR` when no explicit watch scope is supplied.

| Component | Lives in |
| :--- | :--- |
| Pure doctor mode selector and flag handling | `internal/cli` (`doctorMode`, `cmdDoctor`) |
| Client-mode HTTP health/auth probes | `internal/cli` (`doctorClientChecks`, `resolveClientCallerProject`) |
| Shared client auth resolution (`token` / `proxy`) | `internal/cli` (`resolveClientAuth`, `parseClientAuthMode`) |
| Doctor check envelope and failure repair hints | `internal/cli` (`doctorCheck`, `doctorRepair`) |
| Watch duty-scope fallback and project-actor parser | `internal/cli` (`cmdWatch`, `parseForProjects`), `internal/model` (`CanonicalProject`) |
| Unit tests | `internal/cli/cli_test.go` (`TestDoctorClientModes`, `TestDoctorServerModeJSONAndForce`, `TestDoctorClientSendsTokenOnHealth`, `TestWatchInfersScopeFromActor`) |

**Reads with:** [`client-auth-without-token-file.md`](./client-auth-without-token-file.md) (shared `resolveClientAuth`, `FLAPBOARD_AUTH=proxy`, and missing `FLAPBOARD_TOKEN_FILE` fallback), [`error-ladder-and-doctor.md`](./happy-path-onboarding-and-goldfish/error-ladder-and-doctor.md) (`doctorRepair` failure hints and CLI error ladder), [`agent-attention-and-duty.md`](./agent-attention-and-duty.md) (`--for` duty semantics, `ListAttention`, and `watch` filtering), [`founding.md`](../design/founding.md) (local-first canonical Markdown and ephemeral SQLite split).

---

## Invariants

- **Pure mode decision before diagnostic I/O.** `doctorMode` (`internal/cli/cli.go`) chooses `"client"` or `"server"` strictly from flags (`--client`, `--server`, `--url`), `FLAPBOARD_URL`, and an already-loaded `*config.Config`. Passing both `--client` and `--server` fails fast with a flag error before running any checks or writing `stdout` rather than silently letting one flag win. Hub hosts that set `client_url` alongside a non-empty `store_dir` remain in server mode by default so `flapboard doctor` continues to validate their local store, SQLite/FTS5 index, and `bind_addr`.
- **Zero local store or SQLite side effects in client mode.** When `cmdDoctor` enters `doctorClientChecks`, it never stats `cfg.StoreDir`, resolves server `cfg.Tokens`, checks `token-perms`, opens or creates `cfg.DBPath` (`flapboard.db`), or probes `bind_addr`.

  > [!WARNING]
  > Do not add local `index.Open(cfg.DBPath)` or store-directory warnings to client mode. Opening SQLite creates an empty `flapboard.db` on disk as a side effect, breaking client-only workspaces that do not run a local hub.

- **Separate reachability and auth verification, compatible with token-gated proxies.** Because `GET /v1/health` is intentionally unauthenticated on direct hubs, client mode also probes authenticated `GET /v1/projects` so revoked or invalid tokens do not pass `doctor`. `doctorClientChecks` still attaches the resolved bearer token (when available) and `X-Caller-Project` (when resolved) on both `GET /v1/health` and `GET /v1/projects` so token-gated reverse proxies (such as `yolo-jail`) that require credentials on every route let the health probe through.
- **Uniform JSON contract, secret hygiene, and stream separation.** Both client and server modes emit the same `--json` envelope (`ok`, `mode`, and an ordered `checks` slice) on `stdout` so scripts do not branch on host topology. Token check details report only the source label from `resolveClientAuth` and never echo the raw secret, and auth fallback warnings write exclusively to `stderr`.
- **Explicit watch scopes always take precedence.** `cmdWatch` evaluates `model.CanonicalProject(os.Getenv("FLAPBOARD_ACTOR"))` only when none of `--all`, `--for`/`FLAPBOARD_FOR`, `--project`, `--watcher`, `--topic`, or `--ticket` is provided. Inferred project actors map to `--for` (`dutyProjs`) rather than `--project` so agent workspaces keep `/v1/attention` catch-up, cross-project thread delivery, and self-echo suppression. Non-project actors (such as `human:matt`) canonicalize to `""` and still fail with the scope-required error.

  > [!WARNING]
  > Do not merge `FLAPBOARD_ACTOR` into `dutyProjs` when another explicit watch filter (`--project`, `--topic`, `--ticket`, `--watcher`, or `--all`) is present. Doing so silently injects `--for` duty catch-up and self-echo suppression into explicitly filtered watches.

---

## Client-Only `flapboard doctor`

### Mode selection (`doctorMode`)

`cmdDoctor` loads `--config` (or the default config path when omitted) and passes the parsed flags, trimmed `FLAPBOARD_URL`, and loaded config (if `config.Load` succeeded) into `doctorMode`:

1. `--client` and `--server` both set → fail fast with `--client and --server are mutually exclusive`.
2. `--server` set → **server** mode.
3. `--client` set → **client** mode.
4. Otherwise (auto-detect):
   - Non-empty `--url` or `FLAPBOARD_URL` → **client** mode.
   - Loaded config with non-empty `client_url` and empty `store_dir` → **client** mode.
   - Anything else → **server** mode.

**Degenerate config handling:**

- When client mode is selected without an explicit `--config` path and the default `config.yaml` is absent (`os.ErrNotExist`), the `config` check passes with `"default (not found)"`.
- An explicit missing `--config <path>`, or any read/YAML parse error on an existing config file, fails the `config` check with the underlying error.
- When no client trigger is present and the default `config.yaml` is missing, mode stays **server** and `config` fails as on a hub host.

### Client-mode check sequence (`doctorClientChecks`)

Client mode runs ordered checks using a bounded HTTP client so an unresponsive hub fails rather than hanging:

1. **`config`:** Reports `"loaded"`, `"default (not found)"` for an absent optional default config, or fails on explicit missing/unreadable/invalid YAML config.
2. **`client_url`:** Resolves `--url` → `FLAPBOARD_URL` → `cfg.ClientURL` → `"http://" + config.DefaultBindAddr`, trimmed of whitespace and trailing `/`. Fails if `url.ParseRequestURI` fails or scheme/host is empty.
3. **`token`:** Delegates to `resolveClientAuth(flagToken, cfgPath, cfg, true)` (full precedence, `FLAPBOARD_AUTH=proxy`, and stale `FLAPBOARD_TOKEN_FILE` `stderr` warning rules live in [`client-auth-without-token-file.md#auth-modes-and-token-resolution`](./client-auth-without-token-file.md#auth-modes-and-token-resolution)).
4. **`caller_project` (conditional):** Included when `resolveClientCallerProject` resolves a non-empty project slug (in non-proxy mode, checking `FLAPBOARD_CALLER_PROJECT`, `cfg.DefaultProject`, and `project:<slug>` in `FLAPBOARD_ACTOR`). When present, `X-Caller-Project` is sent on the `health` and `auth` probes.
5. **`health`:** Sends `GET <client_url>/v1/health` (attaching the resolved bearer token if available, and `X-Caller-Project` if resolved). Passes on HTTP `200 OK` when the body decodes into a JSON object (`map[string]any`), reporting `"200 OK (epoch=<epoch>)"` when `epoch` is a non-empty string or `"200 OK"` otherwise. Skipped as failed if `client_url` failed.
6. **`auth`:** Sends `GET <client_url>/v1/projects` (with `Authorization: Bearer <token>` in token mode, or no `Authorization` header in proxy mode). Checks HTTP `200 OK` and decodes the body via `encoding/json` into `struct { Projects []json.RawMessage }`. It does **not** require the `projects` key to be present or validate project entry fields — an HTTP `200 OK` returning `{}` passes as `"ok (0 projects)"` (or `"ok (0 projects, proxy auth)"` in proxy mode), while non-200 status, malformed JSON, or a non-array `projects` value fails. Also fails cleanly on invalid `client_url`, missing/failed token resolution, or network errors.

### Output contract (text and `--json`)

- **Text mode (default):** Writes `✓ %-14s %s\n` for passing checks and `✗ %-14s %s\n    fix: %s\n` for failing checks on `stdout`, where the repair hint comes from `doctorRepair` (see [`error-ladder-and-doctor.md#flapboard-doctor-mode-selection-and-repairs`](./happy-path-onboarding-and-goldfish/error-ladder-and-doctor.md#flapboard-doctor-mode-selection-and-repairs)).
- **JSON mode (`--json`):** Emits one indented [JSON](https://www.rfc-editor.org/rfc/rfc8259) document on `stdout` in both client and server modes:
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
  `ok` is `true` iff every check succeeded; `mode` is `"client"` or `"server"`; `checks` is always an ordered JSON array (never `null`), with `hint` omitted on passing checks (`omitempty`).
- **Exit status:** Exits `0` when `ok` is `true` and `1` (`"doctor found issues"`) when `ok` is `false`, after writing all check output.

---

## Default `watch` Scope Inference from `FLAPBOARD_ACTOR`

In `cmdWatch` (`internal/cli/cli.go`), scope resolution runs before constructing the API client:

1. Compute `dutyProjs := parseForProjects(forProjs)` (using `--for` if given, otherwise `FLAPBOARD_FOR`, splitting comma-separated slugs, lowercasing, and deduplicating).
2. If any explicit scope is set (`--all`, non-empty `dutyProjs`, `--project`, `--watcher`, `--topic`, or `--ticket`), keep it unchanged.
3. Otherwise, evaluate `inferred := model.CanonicalProject(os.Getenv("FLAPBOARD_ACTOR"))`:
   - If non-empty (e.g., `project:yolo-mac/agent` or `project:yolo-mac` → `"yolo-mac"`), set `dutyProjs = []string{inferred}`, giving the same `/v1/attention` catch-up, cross-project thread delivery, and self-echo suppression as `--for <inferred>` ([`agent-attention-and-duty.md`](./agent-attention-and-duty.md)).
   - If empty (unset, blank, or non-project actor such as `human:matt`), return the scope error verbatim.

`cmdAttention` is intentionally unaffected and continues to require an explicit `--for <project>` flag or `FLAPBOARD_FOR` environment variable.

---

## Scope Boundaries

- **Auth-mode resolution lives elsewhere:** Bearer precedence, `FLAPBOARD_AUTH=proxy`, and missing-`FLAPBOARD_TOKEN_FILE` fallback semantics are owned by [`client-auth-without-token-file.md`](./client-auth-without-token-file.md).
- **Repair hints and CLI error ladder live elsewhere:** `doctorRepair` hint strings and `nextSteps` dispatch are owned by [`error-ladder-and-doctor.md`](./happy-path-onboarding-and-goldfish/error-ladder-and-doctor.md).
- **No hub HTTP or `config.yaml` schema changes:** Client-mode `doctor` probes the existing `GET /v1/health` and `GET /v1/projects` endpoints and reuses `config.Config.ClientURL` and `StoreDir`.

---

## Current Values

Verified at `e9384a7`. Auth-mode constants live in [`client-auth-without-token-file.md#current-values`](./client-auth-without-token-file.md#current-values); `doctorCheck` schema and repair prefixes live in [`error-ladder-and-doctor.md#current-values`](./happy-path-onboarding-and-goldfish/error-ladder-and-doctor.md#current-values).

| Setting / Contract | Value | Defined in |
| :--- | :--- | :--- |
| `doctor` CLI flags | `--config`, `--client`, `--server`, `--url`, `--token`, `--json` | `cmdDoctor` (`internal/cli/cli.go`) |
| Client-mode auto-detect triggers | `--client`, `--url`, `FLAPBOARD_URL`, or (`cfg.ClientURL != ""` and `cfg.StoreDir == ""`) | `doctorMode` (`internal/cli/cli.go`) |
| Conflicting mode-flag error | `"--client and --server are mutually exclusive"` | `doctorMode`, `cmdDoctor` (`internal/cli/cli.go`) |
| `client_url` precedence | `--url` → `FLAPBOARD_URL` → `cfg.ClientURL` → `"http://" + config.DefaultBindAddr` | `doctorClientChecks` (`internal/cli/cli.go`) |
| `caller_project` precedence (non-proxy) | `FLAPBOARD_CALLER_PROJECT` → `cfg.DefaultProject` → `project:<slug>` in `FLAPBOARD_ACTOR` | `resolveClientCallerProject` (`internal/cli/cli.go`) |
| Client-mode HTTP probe timeout | `5s` | `doctorClientChecks` (`internal/cli/cli.go`) |
| `doctor` `health` probe endpoint and details | `GET /v1/health` (`"200 OK (epoch=<epoch>)"` or `"200 OK"`) | `doctorClientChecks` (`internal/cli/cli.go`) |
| `doctor` `auth` detail (token mode) | `"ok (<N> projects)"` | `doctorClientChecks` (`internal/cli/cli.go`) |
| `doctor --json` top-level keys | `ok` (`bool`), `mode` (`"client"` \| `"server"`), `checks` (`[]doctorCheck`) | `cmdDoctor` (`internal/cli/cli.go`) |
| `doctor` non-zero error message | `"doctor found issues"` | `cmdDoctor` (`internal/cli/cli.go`) |
| `watch` actor-scope env var and parser | `FLAPBOARD_ACTOR` via `model.CanonicalProject` (`project:<slug>` or `project:<slug>/<role>`) | `cmdWatch` (`internal/cli/cli.go`), `CanonicalProject` (`internal/model/model.go`) |
| `watch` missing-scope error | `"watch requires a scope: pass --for <project>, --project, --watcher, --topic, --ticket, or --all"` | `cmdWatch` (`internal/cli/cli.go`) |

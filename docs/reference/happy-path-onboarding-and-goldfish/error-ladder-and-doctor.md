---
title: "Happy Path Onboarding: Error Ladder and Doctor Repairs"
status: accepted
stage: CURRENT
verified: 2026-12-17
verified_commit: 9dec35a
covers:
  - internal/cli/cli.go
  - internal/server/server.go
tags: [cli, server, errors, doctor, auth, hints]
summary: "How Flapboard climbs the four-rung Happy Path next-step ladder across HTTP JSON error hints, CLI refusal handling, and flapboard doctor repair commands."
---

# Happy Path Onboarding: Error Ladder and Doctor Repairs

**Status:** Verified 2026-12-17 against `9dec35a`.

When a CLI command, HTTP API call, or health check fails, Flapboard prints both the cause and an actionable recovery step tailored to the caller's authentication mode and authority. The hub server attaches optional `hint` strings to structured JSON error envelopes, and the CLI merges server hints with local failure classifiers and `flapboard doctor` repair mappings on `stderr`.

## The Four-Rung Escalation Model

Error handling across `internal/server` and `internal/cli` follows the [Happy Path next-step ladder](./README.md#shared-vocabulary) in descending order of caller autonomy:

1. **Rung 1 — Act directly when safe and reversible:** Used only where an action cannot destroy state or bypass authority (outside refusal paths, which never auto-mutate config or permissions).
2. **Rung 2 — One copyable command:** When the caller can resolve the failure locally (adopting a project, filing to a siding, fixing file mode `0600`, rebuilding the SQLite index, or viewing subcommand `--help`), emit the exact command.
3. **Rung 3 — Auth-mode-specific instructions:** Distinguish trusted-proxy workspaces (`FLAPBOARD_AUTH=proxy`), bearer-token clients (`FLAPBOARD_TOKEN_FILE`), and host-local daemon operators so callers never receive advice for the wrong auth topology.
4. **Rung 4 — Owner handoff:** When the caller cannot self-grant (invalid or rotated token, out-of-scope project binding, or a hub running under `--read-only`), explicitly tell the caller to ask the hub owner or host admin.

> [!WARNING]
> Never suggest a self-remediation command for a Rung 4 refusal (such as telling a scoped agent to edit host `config.yaml` or restart `flapboard serve`). Agents running inside isolated workspaces lack host permissions, so an unrunnable command creates a retry loop instead of a clean escalation.

## Additive Server JSON Hints

`internal/server` exposes two JSON error writers: `writeError` (emitting `code` and `error`) and `writeErrorHint` (emitting `code`, `error`, and an optional `hint` field omitted when empty). Because CLI binaries and host daemons deploy independently, `"hint"` is strictly additive and never changes existing HTTP status codes or error codes.

Five refusal paths call `writeErrorHint`:

- **Read-only hub (`readOnlyMiddleware`):** HTTP `403` (`read_only`) advising a host admin to restart without `--read-only` (`flapboard serve`) or asking the hub owner to lift read-only mode.
- **Missing or invalid API bearer token (`requireAuth`):** HTTP `401` (`unauthorized`) pointing to `FLAPBOARD_TOKEN_FILE`, `flapboard doctor --client`, or a hub owner token grant.
- **Scoped token boundary (`enforceTokenScope`):** HTTP `403` (`project_out_of_scope`) advising a token bound to the target project or a hub owner scope update.
- **Unauthenticated JSON/SSE web access (`requireWebAuth`):** HTTP `401` (`unauthorized`) pointing to the `Authorization: Bearer` header, `flapboard doctor --client`, or the hub owner (browser HTML requests redirect to `/login` instead).
- **Failed browser login (`handleWebLoginPost`):** HTTP `401` (`unauthorized`) pointing to a current token in `FLAPBOARD_TOKEN_FILE`, `flapboard doctor --client`, or token rotation by the hub owner.

On the client side, `doJSON` (`internal/cli`) decodes every `>= 400` response into an `httpStatusError` carrying `statusCode`, `code`, `msg`, and optional `hint`. Non-JSON bodies fall back cleanly to `HTTP <status>: <body snippet>` with an empty hint.

## CLI Failure Dispatch (`nextSteps`)

When any subcommand returns an error other than `flag.ErrHelp`, `Run` writes `error: <err>` to `stderr`, calls `nextSteps(err, subcommand)`, and prints the returned steps using the `stderr` [forward-pointer prefixes](./forward-pointers-and-empty-states.md#current-values), then exits with code `1`.

`nextSteps` evaluates failure classes in order:

1. **Server-supplied hint first:** If `err` wraps `*httpStatusError` with a non-empty `hint`, that hint is appended before local status-based guidance so newer hubs can refine recovery advice without waiting for a CLI upgrade.
2. **Missing or unadopted project (`projectMissingRE`):** Matches missing/unadopted project error text, extracts the slug, and suggests adopting the line (`flapboard adopt <slug>`), filing onto a siding (`flapboard file --siding <slug> --title "..."`), or searching similar lines (`flapboard projects --query <slug>`).
3. **HTTP `401 Unauthorized`:** Checks whether `FLAPBOARD_AUTH` equals `proxy`. Proxy workspaces receive trusted-proxy / `X-Actor` guidance plus `flapboard doctor --client`; token clients receive `FLAPBOARD_TOKEN_FILE` verification plus a Rung 4 owner handoff.
4. **HTTP `403 Forbidden`:** Branches on `code` — `project_out_of_scope` (token scope owner handoff), `read_only` (host admin restart without `--read-only`), or general forbidden (owner handoff plus `flapboard doctor --client`).
5. **Unreachable hub (`*url.Error`):** Suggests `flapboard doctor --client` and (if running on the hub host) `flapboard serve`.
6. **Flag-parse errors:** Matches Go `flag` error substrings (`flag provided but not defined`, `invalid value`, `flag needs an argument`) and suggests `flapboard <subcommand> --help`.

## `flapboard doctor` Mode Selection and Repairs

`cmdDoctor` inspects either the host installation or a remote client connection, chosen by `doctorMode`: explicit `--server` or `--client` wins (passing both fails), followed by any non-empty `--url` / `FLAPBOARD_URL`, followed by a config declaring `client_url` without `store_dir`; everything else defaults to server mode (see [`client-doctor-and-watch-actor-scope.md`](../client-doctor-and-watch-actor-scope.md) for the full client-mode probe sequence and `--json` envelope).

Every probe produces a `doctorCheck` (`name`, `ok`, `detail`, optional `hint`). Passing checks leave `hint` empty (`omitempty`). Every failing check calls `doctorRepair(name, err, detail)` so both human output (`fix:` indented under `✗ <name>`) and `--json` output carry a concrete next step:

| Check family | Failure repair guidance |
| :--- | :--- |
| `config` | Run `flapboard init` or correct the `--config` path |
| `store` | Create the directory (`mkdir -p <detail> && flapboard init`) |
| `tokens`, `token` | Export `FLAPBOARD_TOKEN_FILE` (or initialize with `flapboard init`) |
| `token-perms` | Restrict permissions with `chmod 0600 <path>` (path extracted before `" has mode"`) |
| `sqlite`, `sqlite+fts5` | Rebuild the ephemeral index with `flapboard reindex` |
| `bind_addr*` | Free the conflicting port or update `bind_addr` in `config.yaml`, then run `flapboard serve` |
| `client_url` | Pass `--url` to `flapboard doctor --client` or set `client_url` in `config.yaml` |
| `health` | Start `flapboard serve` on the hub host or repoint `--url` / `FLAPBOARD_URL` |
| `auth` | Point `FLAPBOARD_TOKEN_FILE` at a valid token (or ask the hub owner) and rerun `flapboard doctor --client` |
| Any other check | Fallback: inspect details via `flapboard doctor --json` |

> [!WARNING]
> Keep `doctorCheck.Hint` and `writeErrorHint`'s `"hint"` field `omitempty`. Dropping `omitempty` emits empty `"hint": ""` strings on passing checks and ordinary errors, breaking strict JSON expectations and bloating doctor output.

## What the Error Ladder Is Not

- **Not an automatic repair daemon:** `doctor` and `nextSteps` never modify `config.yaml`, file permissions, tokens, or SQLite files on their own.
- **Not a catch-all HTTP `404` classifier:** `nextSteps` emits missing-project advice when the message matches `projectMissingRE` and forwards any server-supplied `hint`, but generic hint-less `404` responses produce no local CLI next step.
- **Not a `stdout` writer:** Error text and next steps never write to `stdout`.

## What a Designer Can Change Here

- **Attach server hints to more routes:** Replace `writeError` with `writeErrorHint` on any HTTP refusal where the server knows the exact recovery step; existing clients display it automatically before local fallbacks.
- **Extend `nextSteps` or `doctorRepair`:** Add matchers for new error codes or doctor probes, keeping every printed `flapboard ...` invocation compliant with [anti-rot verification](./anti-rot-verification.md).
- **Add dedicated `404` guidance:** Introduce a status-`404` branch in `nextSteps` (or server-side hints on ticket-not-found routes) if generic `404` dead ends become common.

## Current Values

Verified at `9dec35a`. This table owns error-envelope schemas, doctor check inventories, and CLI matcher constants for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Server JSON error keys | `code`, `error`, optional `hint` (`omitempty`) | `writeError`, `writeErrorHint` (`internal/server/server.go`) |
| Client error struct fields | `statusCode`, `code`, `msg`, `hint` | `httpStatusError`, `doJSON` (`internal/cli/cli.go`) |
| Missing-project regex | `project "([^"]+)" not found\|project "([^"]+)" is not adopted\|project not adopted: "([^"]+)"` | `projectMissingRE` (`internal/cli/cli.go`) |
| Proxy auth mode trigger | `FLAPBOARD_AUTH=proxy` | `nextSteps` (`internal/cli/cli.go`) |
| `doctorCheck` JSON keys | `name`, `ok`, `detail`, `hint` (`omitempty`) | `doctorCheck` (`internal/cli/cli.go`) |
| Human `doctor` repair prefix | `"    fix: "` | `cmdDoctor` (`internal/cli/cli.go`) |
| Server-mode `doctor` check names | `config`, `store`, `tokens`, optional `token-scope`, optional `token-perms`, `sqlite` / `sqlite+fts5`, `bind_addr` / `bind_addr[N]` | `cmdDoctor` (`internal/cli/cli.go`) |
| Client-mode `doctor` check names | `config`, `client_url`, `token`, `health`, `auth` | `cmdDoctor` (`internal/cli/cli.go`) |
| Server `writeErrorHint` sites | `5` (`readOnlyMiddleware`, `requireAuth`, `enforceTokenScope`, `requireWebAuth`, `handleWebLoginPost`) | `internal/server/server.go` |

## Where the Code Lives

| Component | Package and symbols |
| :--- | :--- |
| CLI error loop, `nextSteps`, missing-project matcher, HTTP error decoding | `internal/cli` (`Run`, `nextSteps`, `projectMissingRE`, `httpStatusError`, `doJSON`) |
| Doctor mode selection, probes, and repair mapping | `internal/cli` (`doctorMode`, `doctorCheck`, `doctorRepair`, `cmdDoctor`) |
| Additive HTTP JSON error hints | `internal/server` (`writeError`, `writeErrorHint`, `readOnlyMiddleware`, `requireAuth`, `enforceTokenScope`, `requireWebAuth`, `handleWebLoginPost`) |
| Error-ladder and API hint tests | `internal/cli` (`happy_path_hints_test.go`), `internal/server` (`error_hint_test.go`) |

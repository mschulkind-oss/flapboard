---
status: accepted
stage: BUILT
owner: mschulkind
planning-actions: none
depends-on:
  - ./happy-path-onboarding-and-goldfish.md
---

# Happy Path Onboarding & Goldfish Level 2 Conformance — Companion Build Plan

**Status:** 2026-12-16. Built and verified on main (hp-1: 640fbf0, hp-2: 3c27a03, hp-3: 6d4277c, hp-4: cccbf96).

> **Precedence.** [`happy-path-onboarding-and-goldfish.md`](./happy-path-onboarding-and-goldfish.md) owns all behavioral decisions (`D-HP1`–`D-HP4`). Every CLI, route, and JSON addition must remain additive and backwards-compatible (`AGENTS.md`).

---

## 1. Scope and Build Order

1. **`hp-1`:** Goldfish Level 1–2 conformance (`Usage:` and `Examples:` in `--help`, `flapboard docs [--output json]` + `flapboard __schema`, and `goldfish.json`).
2. **`hp-2`:** CLI Happy Path error/refusal ladder, `doctor` repair commands, and additive JSON `hint` field on API errors.
3. **`hp-3`:** Script-safe CLI success forward-pointers (`init`, `adopt`, `move`) and actionable empty states (`list`, `search`, `projects`, `surveys`).
4. **`hp-4`:** Web UI first-run Concourse card, 1-click **Clear filters**, click-to-copy pre-filled empty states across Sidings/Surveys/Outbox/Roadmap, `--read-only`/auth refusal clarity, and automated anti-rot hint verification tests.

---

## Tasks

### Task hp-1: Goldfish Level 1–2 CLI conformance (`--help`, `docs`, `__schema`, `goldfish.json`)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Update `flapboard --help` in `internal/cli/cli.go` to include a conventional `Usage: flapboard <command> [flags]` header, curated daily commands in task order, an `Examples:` section with at least 2 concrete runnable commands, and a pointer to `flapboard docs`.
  - Add read-only, zero-side-effect `flapboard docs [--output json | --json]` and `flapboard __schema` subcommands generated from the live command registry so they cannot drift.
  - Add `goldfish.json` at repo root scaffolding Level 3 probes and verify `goldfish check` passes Level 1, Level 2, and `--good-citizen` with zero failures.
- **Tests first:** Unit tests in `internal/cli/cli_test.go` covering `--help` (`Usage:`, `Examples:`, zero ANSI when piped, zero side effects in isolated `HOME`/cwd), `docs`, `docs --output json`, and `__schema` valid JSON output.
- **Criteria:**
  - **c1:** `flapboard --help` exits 0 with a `Usage:` header, an `Examples:` section containing at least two runnable invocations, a pointer to `flapboard docs`, no ANSI escapes when piped, and zero filesystem side effects.
  - **c2:** `flapboard docs`, `flapboard docs --output json`, and `flapboard __schema` exit 0 with live command metadata (valid JSON in JSON/schema modes) and zero side effects.
  - **c3:** `goldfish.json` is added and CLI tests verify all Level 1–2 discovery contracts cleanly (`just check-ci` passes).
- **Gates:** `just check-ci`

### Task hp-2: CLI Happy Path error/refusal ladder, `doctor` repair commands, and JSON `hint`

- **After:** hp-1
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Audit failure and refusal paths in `internal/cli/cli.go` and `internal/server/server.go`:
    - `project "<slug>" not found`: print exact next steps for adopting (`flapboard adopt <slug>`), filing to a siding (`flapboard file --siding <slug> ...`), or searching projects (`flapboard projects --query <slug>`).
    - Hub unreachable / `401` / `403` / `404` / missing token: inspect active auth mode (`FLAPBOARD_AUTH=proxy` vs `FLAPBOARD_TOKEN_FILE`) and print the exact next command (`flapboard doctor`, `flapboard serve`, or host-admin policy/config owner handoff for Rung 4).
    - `flapboard doctor`: every failing check (`token-perms`, `health`, `auth`, `store`) prints the concrete repair command (e.g. `chmod 0600 <path>`, `flapboard serve`).
  - Add an optional, additive `hint` field (`json:"hint,omitempty"`) to structured JSON error responses so callers and agents receive actionable next steps without breaking existing JSON consumers.
- **Tests first:** Unit/HTTP tests in `internal/cli/cli_test.go` and `internal/server/server_test.go` asserting every audited error/refusal path includes a concrete next step and preserves backwards-compatible JSON error shapes.
- **Criteria:**
  - **c1:** Missing-project, auth (`401`/`403`), unreachable-hub, and invalid-flag errors in `internal/cli/cli.go` each print a concrete, context-aware next step (command or owner handoff).
  - **c2:** Every failing check in `flapboard doctor` includes a concrete repair command in both human and `--json` output.
  - **c3:** API JSON error responses include an additive `hint` field (`omitempty`) where applicable without breaking existing error fields, and `just check-ci` passes.
- **Gates:** `just check-ci`

### Task hp-3: Script-safe CLI success forward-pointers and actionable empty states

- **After:** hp-2
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Add concise forward-pointer next steps after successful setup/lifecycle commands (`init` -> `flapboard serve` / `flapboard doctor` / Web UI URL; `adopt <slug>` -> `flapboard list --for <slug>` / `flapboard watch --for <slug> --once --json`; `move` -> `flapboard show <NEW-ID>`).
  - Keep `stdout` strictly machine-clean when `--json` is set or for script-consumed ID outputs (`flapboard file` continues printing only `<ID>-<slug>` on `stdout`; any human hint goes to `stderr` or stays suppressed under `--json`).
  - Upgrade empty human-table outputs for `list`, `search`, `projects`, and `surveys` to distinguish *no data yet* vs. *filter matched zero* and print a concrete next command (e.g. `flapboard list --all`, `flapboard file --siding <source> ...`, `flapboard adopt <slug>`).
- **Tests first:** CLI tests in `internal/cli/cli_test.go` verifying forward pointers on `init`/`adopt`/`move`, actionable empty states on `list`/`search`/`projects`/`surveys`, and strict `--json` / `file` stdout cleanliness.
- **Criteria:**
  - **c1:** `flapboard init`, `flapboard adopt <slug>`, and `flapboard move` emit concrete next-step pointers without breaking `--json` or machine-parsed `stdout`.
  - **c2:** Empty human outputs for `list`, `search`, `projects`, and `surveys` include a concrete next command pre-filled with known context (such as `--project` or `--all`).
  - **c3:** `flapboard file` stdout and all `--json` modes remain strictly machine-clean with zero prose pollution, and `just check-ci` passes.
- **Gates:** `just check-ci`

### Task hp-4: Web UI Happy Path onboarding, copyable empty states, and anti-rot hint tests

- **After:** hp-3
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - `internal/web/templates/board.html` & `internal/web/embed.go`:
    - When `len(AdoptedProjects) == 0` and no active filter is set, render a calm, auto-vanishing first-run Concourse card explaining self-adoption + Sidings with click-to-copy starter commands (`flapboard adopt <slug>`, `flapboard file --siding <tool> ...`).
    - When filters are active and 0 tickets match, render a 1-click **Clear filters** link/button right inside the empty state.
  - `internal/web/templates/external.html`, `surveys.html`, `outbox.html`, and `style.css`:
    - Add click-to-copy buttons on empty-state CLI snippets, pre-filling the selected siding/project slug whenever known, and distinguish *"Outbox is clear"* from *"No approval gates active yet"*.
    - Clarify `--read-only` and unauthenticated human-auth disabled controls with calm, explicit reasons and exact host commands (`flapboard auth browser` or serving without `--read-only`), never mutating host config from the browser.
  - Anti-rot verification (`internal/cli/hints_test.go` + `internal/web/embed_test.go`):
    - Add automated Go tests that extract every `flapboard <subcommand> ...` command hint from CLI errors, `doctor`, and rendered Web UI empty states and assert every subcommand and flag resolves against the live CLI.
- **Tests first:** Template, server, and CLI hint-resolution tests in `internal/web/embed_test.go`, `internal/server/server_test.go`, and `internal/cli/hints_test.go`.
- **Criteria:**
  - **c1:** `/` distinguishes a brand-new hub (`0` adopted projects, calm copyable first-run card) from a filtered-empty view (1-click `Clear filters` action), styled cleanly in Dark and Light themes without alarm banners.
  - **c2:** Empty states on `/sidings`, `/surveys`, and `/outbox` include click-to-copy pre-filled commands and clear next-step copy, and `--read-only`/human-auth disabled states explain why with exact host commands.
  - **c3:** Automated anti-rot tests extract and verify all `flapboard ...` hints across CLI errors, `doctor`, and Web UI templates against the live CLI subcommands/flags, and `just check-ci` passes.
- **Gates:** `just check-ci`

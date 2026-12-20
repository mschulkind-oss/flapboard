---
title: "Happy Path Onboarding and Goldfish Level 2 Conformance"
status: accepted
stage: CURRENT
verified: 2026-12-17
verified_commit: 9dec35a
covers:
  - goldfish.json
  - internal/cli/cli.go
  - internal/cli/docs.go
  - internal/cli/forward_pointers.go
  - internal/cli/hints_test.go
  - internal/server/server.go
  - internal/server/human_auth.go
  - internal/web/embed.go
  - internal/web/static/style.css
  - internal/web/templates/board.html
  - internal/web/templates/external.html
  - internal/web/templates/surveys.html
  - internal/web/templates/outbox.html
  - internal/web/templates/roadmap.html
tags: [cli, web, onboarding, goldfish, hints]
summary: "Reference constellation for Flapboard's self-teaching CLI discovery, next-step error/doctor ladder, script-safe forward pointers, calm Web UI onboarding, and automated anti-rot hint verification."
---

# Happy Path Onboarding and Goldfish Level 2 Conformance

**Status:** Verified 2026-12-17 against `9dec35a`.

Flapboard eliminates dead ends across agent CLI workflows and human Web UI views through five coupled mechanisms: Goldfish Level 1–2 self-teaching CLI discovery, a context-aware Happy Path error and `doctor` repair ladder backed by additive API JSON hints, script-safe `stderr` forward pointers and empty states, calm copy-ready Web UI onboarding and refusal surfaces, and automated Go anti-rot tests that validate printed `flapboard` commands against the live CLI.

## System Spine

```mermaid
flowchart LR
    caller["Agent or Operator"] --> disc["CLI Discovery<br/>(--help, docs, __schema)"]
    caller --> cli["CLI Lifecycle & Queries<br/>(init, adopt, move, list, search)"]
    caller --> webui["Embedded Web UI<br/>(/, /sidings, /surveys, /outbox)"]

    cli -->|stdout: machine-clean| out["IDs, JSON, Exports"]
    cli -->|stderr: human-only| fp["Forward Pointers &<br/>Empty States"]
    cli -->|HTTP request| srv["Hub Server<br/>(writeErrorHint, middleware)"]

    srv -->|401 / 403 + hint| err["CLI Error Ladder &<br/>doctor Repairs (stderr)"]
    webui -->|ReadOnly / HumanAuth| ref["Calm Refusal Notices &<br/>Copyable Host Commands"]

    err -.->|extracted hints| antirot["Anti-Rot Hint Tests<br/>(hints_test.go)"]
    webui -.->|template hints| antirot
    antirot -->|live --help & registry| disc
```

## Shared Vocabulary

- **Goldfish Level 1–2 discovery:** Self-teaching CLI conventions requiring a conventional `Usage:` header and runnable `Examples:` in `--help` (Level 1), plus zero-side-effect, [JSON](https://www.rfc-editor.org/rfc/rfc8259) machine-readable command discovery via `docs --output json` and `__schema` alongside a root probe manifest (Level 2). Not a runtime integration probe suite (which Level 3 owns).
- **ANSI escape codes:** Terminal color and cursor control sequences ([ANSI escape codes](https://en.wikipedia.org/wiki/ANSI_escape_code)), excluded from discovery output so piped agent reads contain plain text only.
- **Happy Path next-step ladder** *(coined here)*: Four-step escalation order for every CLI refusal, `doctor` failure, or empty state: act directly when safe and reversible; emit one copy-ready command; emit auth-mode-specific instructions (`FLAPBOARD_AUTH=proxy` vs bearer token vs host daemon); or hand off to the human owner when the caller cannot self-grant. Not automatic state mutation.
- **Rung 4 owner handoff** *(coined here)*: An explicit refusal message telling an agent or client that resolution requires host-admin action (issuing or rotating a token, widening token scope, or restarting without `--read-only`) rather than suggesting a command the caller lacks authority to run.
- **Forward pointer** *(coined here)*: A concise `stderr` suggestion printed after a human-mode lifecycle command or empty query so the caller sees the natural next command without altering `stdout`. Not part of any machine-parsed output contract.
- **Concourse:** Flapboard's multi-project Web UI board served at `/` (documented in [`multi-project-boards-and-onboarding.md`](../multi-project-boards-and-onboarding.md)). Not the external-feedback Sidings shelf.
- **Siding:** An external feedback shelf holding friction for projects the operator does not own (documented in [`sidings-upstream-github-feedback/README.md`](../sidings-upstream-github-feedback/README.md)). Not an adopted managed line.
- **Outbox:** The human-gated approval queue at `/outbox` for external admissions, build approvals, outbound replies, policy proposals, PR actions, and bridge exports.
- **Anti-rot hint verification** *(coined here)*: Automated Go tests that extract every `flapboard <subcommand> ...` snippet from CLI errors, `doctor` repairs, and Web UI templates and validate each subcommand, action word, and `--flag` against the live CLI. Not an end-to-end execution of suggested commands.

## Cross-Cutting Invariants

1. **Single live command registry with zero side effects.** Discovery (`--help`, `docs`, `__schema`) reads one in-process registry, writes zero ANSI escape codes when piped, and touches neither `HOME` nor the working directory.
2. **Strict `stdout` / `stderr` stream separation.** Machine-consumed outputs (`--json`, `flapboard file` IDs, `init` exports, `move` mappings) stay on `stdout`; every error next step, forward pointer, and empty-state suggestion writes exclusively to `stderr` and is suppressed under `--json`.
3. **Additive, version-skew-safe error wire format.** Server error JSON adds an optional `hint` field (`omitempty`) alongside existing `code` and `error` keys, preserving backwards compatibility when CLI binaries and the hub daemon run different releases.
4. **Calm, non-mutating Web UI onboarding (`Operate` mode).** Web empty states and disabled controls use auto-vanishing contextual cards, click-to-copy CLI commands, and explicit host-admin instructions — never modal tours, alarm banners, or browser-driven host config mutation.
5. **Closed mechanical feedback loop.** Printed hints in CLI error helpers, `doctor` repairs, and Web templates are continuously checked against the live CLI during `go test`, turning hint drift into a test failure.

## Constellation Map

Each child document owns one reader question and one disjoint `Current values` table.

| Page | Question it answers | Owns `Current values` for |
| :--- | :--- | :--- |
| [`cli-discovery.md`](./cli-discovery.md) | How do `--help`, `docs`, `__schema`, `goldfish.json`, and targeted unknown-command hints (`project`, `inbox`) expose CLI guidance safely? | Schema version, reserved commands, registry counts, `--output` modes, Goldfish manifest, targeted unknown-command hint behavior |
| [`error-ladder-and-doctor.md`](./error-ladder-and-doctor.md) | How do API `hint` fields, CLI `nextSteps`, and `doctor` repairs guide recovery across auth and scope modes? | JSON error keys, `doctorCheck` schema and repair prefix, missing-project matcher, doctor check names |
| [`forward-pointers-and-empty-states.md`](./forward-pointers-and-empty-states.md) | How do lifecycle successes and empty CLI queries suggest next commands without polluting `stdout`? | `stderr` pointer prefixes, forward-pointer command set, empty-state filter inputs |
| [`web-onboarding-and-refusals.md`](./web-onboarding-and-refusals.md) | How does the Web UI handle brand-new hubs, filtered empties, copyable commands, and `--read-only`/human-auth refusals? | `HasActiveFilter` defaults, CSS/DOM copy hooks, read-only bypasses, human-auth cookie and refusal codes |
| [`anti-rot-verification.md`](./anti-rot-verification.md) | How do Go tests extract and validate printed `flapboard` hints against the live CLI, and what remains uncovered? | `actionDispatchers`, extractor/flag regexes, placeholder token, stop delimiters, test suite counts |

## Briefing a Designer Without Source Code

To reason about a proposed change using only this constellation:

- **Adding or renaming a CLI command or flag:** Read this `README.md`, [`cli-discovery.md`](./cli-discovery.md), and [`anti-rot-verification.md`](./anti-rot-verification.md).
- **Changing auth refusals, API error shapes, or `doctor` probes:** Read this `README.md`, [`error-ladder-and-doctor.md`](./error-ladder-and-doctor.md), and [`anti-rot-verification.md`](./anti-rot-verification.md).
- **Changing CLI output streams or empty-query behavior:** Read this `README.md` and [`forward-pointers-and-empty-states.md`](./forward-pointers-and-empty-states.md).
- **Changing Web UI empty states, click-to-copy snippets, or read-only/human-auth gates:** Read this `README.md`, [`web-onboarding-and-refusals.md`](./web-onboarding-and-refusals.md), and [`anti-rot-verification.md`](./anti-rot-verification.md).

## Owning Packages

| Package / Root Asset | Role in Onboarding | Entry Point Back-Pointer |
| :--- | :--- | :--- |
| `internal/cli` | `--help`, `docs`/`__schema`, `nextSteps`, `doctor`, forward pointers, anti-rot tests | `internal/cli/cli.go`, `docs.go`, `forward_pointers.go`, `hints_test.go` |
| `internal/server` | Additive JSON `hint` writer, `--read-only` middleware, human-approval gate | `internal/server/server.go`, `human_auth.go` |
| `internal/web` | `BoardData.HasActiveFilter`, embedded templates, onboarding/copy CSS | `internal/web/embed.go` |
| Repository root | External Goldfish discovery manifest | `goldfish.json` |

**Reads with:** [`agent-attention-and-duty.md`](../agent-attention-and-duty.md) (project-scoped attention queue referenced by the `flapboard inbox` unknown-command hint), [`client-auth-without-token-file.md`](../client-auth-without-token-file.md) (`FLAPBOARD_AUTH=proxy` vs bearer token resolution and client-mode `doctor`), [`per-project-auth-migration.md`](../per-project-auth-migration.md) (per-project token scoping and migration), [`sidings-upstream-github-feedback/README.md`](../sidings-upstream-github-feedback/README.md) (quiet per-ticket Siding GitHub filing, host-configured per-siding `gh` opt-in, and `/feedback`), [`multi-project-boards-and-onboarding.md`](../multi-project-boards-and-onboarding.md) (explicit project adoption, Concourse active-by-default board, and first-time onboarding), [`scoped-docs-and-roadmaps/snapshot-sync-and-materialization.md`](../scoped-docs-and-roadmaps/snapshot-sync-and-materialization.md) (repository docs sync coexisting with `flapboard docs` discovery).

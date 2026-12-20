---
title: "Happy Path Onboarding: CLI Discovery"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 54a8ca9
covers:
  - goldfish.json
  - internal/cli/cli.go
  - internal/cli/docs.go
  - briefing/flapboard.md
tags: [cli, goldfish, discovery, schema, hints]
summary: "How Flapboard implements Goldfish Level 1–2 self-teaching CLI discovery via --help, flapboard docs, flapboard __schema, goldfish.json, and targeted unknown-command hints without side effects."
---

# Happy Path Onboarding: CLI Discovery

**Status:** Verified 2026-12-19 against `54a8ca9`.

Flapboard's CLI discovery surface lets an operator or agent learn every subcommand and runnable starter invocation directly from the binary without opening external documentation or mutating local state. A single in-process command registry feeds both human table output and machine-readable JSON discovery, while automated tests keep root `--help` aligned with that registry.

## Root Help Contract

`printUsage` in `internal/cli` serves `help`, `--help`, and `-h` on `stdout` with exit code `0`. Invoking `flapboard` with no arguments prints the same usage text to `stderr` and exits with code `2`.

The root help text follows a fixed four-part layout so both humans and Goldfish Level 1 parsers locate key blocks predictably:

1. **Conventional usage header:** Opens with a product summary line followed by a literal `Usage: flapboard <command> [flags]` line.
2. **Task-ordered command groups:** Splits commands into host/admin setup verbs and client daily-workflow verbs (noting the standard `FLAPBOARD_URL`, `FLAPBOARD_TOKEN`, and `FLAPBOARD_ACTOR` client environment variables).
3. **Runnable examples block:** Includes an `Examples:` section with concrete, side-effect-clear starter invocations (`init`, `doctor`, and JSON discovery).
4. **Full-index pointer:** Closes by directing readers to `flapboard docs` for the complete command index.

All discovery commands omit [ANSI escape codes](./README.md#shared-vocabulary) when piped and perform zero filesystem writes in `HOME` or the working directory.

## Live Registry and Dual-Mode Discovery

`commandRegistry` in `internal/cli` is the single source of truth for command discovery metadata. Each `commandDoc` entry records a subcommand name, task group (`Host / admin`, `Client`, or `Discovery`), one-line summary, and starter example invocations.

Two zero-side-effect meta-commands expose that registry:

- **`flapboard docs` (`cmdDocs`):** Defaults to human-readable grouped table output on `stdout`, opening with a pointer to `flapboard docs --output json`. Passing `--output json` or the `--json` shorthand emits the indented CLI Schema v1 document via `writeCommandDocsJSON`.
- **`flapboard __schema` (`cmdSchema`):** Accepts no positional arguments and delegates to `writeCommandDocsJSON`, guaranteeing byte-for-byte parity between `flapboard __schema` and `flapboard docs --output json`.

`commandDocsDocument` copies `commandRegistry` into a `docsOutput` root object containing the schema version, binary name, build-injected `Version`, description, reserved meta-commands list, and full command array.

### CLI Schema v1 Wire Shape

Both `flapboard docs --output json` (or `--json`) and `flapboard __schema` emit this JSON root envelope on `stdout`:

```json
{
  "schemaVersion": 1,
  "name": "flapboard",
  "version": "<build version>",
  "description": "local-first cross-agent ticketing & feedback hub",
  "reservedMetaCommands": ["docs", "__schema"],
  "commands": [
    {
      "name": "init",
      "group": "Host / admin",
      "summary": "Initialize config, private Markdown store, and bearer token",
      "examples": ["flapboard init"]
    }
  ]
}
```

### Aliases and Targeted Unknown-Command Hints

`Run` recognizes discovery and convenience aliases (`help` / `--help` / `-h`, `version` / `--version` / `-v`, and `mute` as an alias for `unwatch`) and intercepts two common caller mistakes before falling through to the generic unknown-command handler:

- **Singular `flapboard project` (`case "project":`):** Prints `unknown command "project" — did you mean "flapboard projects"?` to `stderr`, appends full `printUsage(stderr)` help, and exits with code `2`.
- **Targeted `flapboard inbox` hint (`case "inbox":`):** Intercepts any invocation whose subcommand is `inbox` regardless of trailing flags or positional arguments (`--for <slug>`, `--json`, `--help`, etc.) with zero config, store, or hub I/O. It leaves `stdout` empty, exits with code `2`, omits `printUsage(stderr)` so a 30-line help dump does not push the replacement commands out of view, and prints a concise `stderr` suggestion distinguishing the two queues cold callers conflate:
  - `flapboard attention --for <slug>` — check pending unanswered attention for your project(s) (see [`agent-attention-and-duty.md`](../agent-attention-and-duty.md)).
  - `flapboard list --project inbox` — list tickets in the untargeted `inbox` holding queue.

`inbox` is intentionally **not** a working subcommand or alias: because `inbox` is already the built-in untargeted holding-queue project (`--project inbox`), aliasing `flapboard inbox` to `attention` or `list` would deepen the naming collision between project-scoped attention and the holding queue.

For always-loaded agent guidance, [`briefing/flapboard.md`](../../../briefing/flapboard.md) (trimmed to stay within the pack briefing byte budget) directs sessions to load the `flapboard` skill to drain `inbox`/attention and keep `flapboard watch --for <slug> --once --json` running, while [`skills/flapboard/SKILL.md`](../../../skills/flapboard/SKILL.md) spells out `flapboard list --project inbox --status open` (holding queue) and `flapboard attention --for <slug>` (pending attention) separately.

### Input Rejection and Failure Modes

Both `cmdDocs` and `cmdSchema` use `flag.ContinueOnError` directed to `stderr` and fail loudly on unexpected inputs:

- In `cmdDocs`, a leading `sync` argument dispatches to `cmdDocsSync`; any other positional argument returns an explicit error (`docs takes no positional arguments`), and `cmdSchema` rejects every positional argument (`__schema takes no positional arguments`), preventing silent misinterpretation.
- Any `--output` value other than `table` or `json` returns an error naming the supported values.

> [!WARNING]
> Do not add a subcommand to `Run` in `internal/cli` without adding it to both `commandRegistry` (`internal/cli/docs.go`) and `printUsage` (`internal/cli/cli.go`). `TestHelpUsageExamplesPointerAndNoSideEffects` enforces that every registered command appears in root `--help`, and [anti-rot verification](./anti-rot-verification.md) validates all printed hints against `commandRegistry`.

## Root Goldfish Manifest

`goldfish.json` at the repository root declares how an external Goldfish checker discovers Flapboard's CLI schema (`__schema`) and scaffolds the Level 3 runtime probe array as an empty list. Keeping the manifest pointed at `__schema` ensures external discovery tools consume the same live `docsOutput` document as agents invoking `flapboard docs --output json`.

## What CLI Discovery Is Not

- **Not a flag-level JSON schema:** `docsOutput` lists commands, groups, summaries, and example strings; individual subcommand flag definitions remain owned by each command's `flag.FlagSet` (`flapboard <cmd> --help`).
- **Not a scoped repository-docs sync command (bare `flapboard docs`):** Bare `flapboard docs` (and `--output json` / `--json`) is strictly side-effect-free CLI self-discovery; only the explicit `flapboard docs sync` sub-action dispatches to `cmdDocsSync` to push registered project Markdown documentation (see [`scoped-docs-and-roadmaps/snapshot-sync-and-materialization.md`](../scoped-docs-and-roadmaps/snapshot-sync-and-materialization.md)).
- **Not a Level 3 runtime probe runner:** `goldfish.json` carries an empty `probes` array, and the repository's Go test suite validates Level 1–2 contracts in-process rather than invoking an external `goldfish` binary.

## What a Designer Can Change Here

- **Add or reclassify subcommands:** Append or move entries in `commandRegistry` and mirror the change in `printUsage`; `docs`, `__schema`, and `--help` parity tests update automatically.
- **Extend `docsOutput` additively:** Add optional fields to `commandDoc` or `docsOutput` (for example, per-command flag metadata) while keeping existing CLI Schema v1 keys intact for skewed clients.
- **Populate Level 3 probes:** Add non-destructive runtime probes to `goldfish.json` once external Level 3 checks are scheduled in CI.

## Current Values

Verified at `54a8ca9`. This table owns all discovery schema constants, registry counts, targeted unknown-command hint behavior, and manifest values for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| CLI discovery schema version | `schemaVersion: 1` | `commandDocsDocument` (`internal/cli/docs.go`) |
| Root `docsOutput` metadata | `name: "flapboard"`, `version: Version`, `description: "local-first cross-agent ticketing & feedback hub"` | `commandDocsDocument` (`internal/cli/docs.go`) |
| Reserved meta-commands | `["docs", "__schema"]` | `commandDocsDocument` (`internal/cli/docs.go`) |
| `commandRegistry` size & groups | `34` total (`8` Host / admin, `23` Client, `3` Discovery) | `commandRegistry` (`internal/cli/docs.go`) |
| `flapboard docs --output` modes | `table` (default), `json` (alias: `--json`) | `cmdDocs` (`internal/cli/docs.go`) |
| JSON indentation | Two spaces (`enc.SetIndent("", "  ")`) with trailing newline | `writeCommandDocsJSON` (`internal/cli/docs.go`) |
| Root `--help` examples count | `3` (`init`, `doctor`, `docs --output json`) | `printUsage` (`internal/cli/cli.go`) |
| Root Goldfish manifest | `{"discovery_args": ["__schema"], "probes": []}` | `goldfish.json` |
| No-arg exit code vs `--help` exit code | `2` (usage on `stderr`) vs `0` (usage on `stdout`) | `Run` (`internal/cli/cli.go`) |
| Targeted unknown-command hints | `project` (`stderr` + `printUsage`, exit `2`); `inbox` (`stderr` only, omits `printUsage`, ignores trailing args, zero I/O, exit `2`) | `Run` (`internal/cli/cli.go`) |

## Where the Code Lives

| Component | Package and symbols |
| :--- | :--- |
| Root `--help` layout and CLI entry dispatch | `internal/cli` (`Run`, `printUsage`, `Version`) |
| Live command registry and CLI Schema v1 emitters | `internal/cli` (`commandDoc`, `docsOutput`, `commandRegistry`, `commandDocsDocument`, `writeCommandDocsJSON`, `cmdDocs`, `cmdSchema`) |
| External Goldfish discovery manifest | Repository root (`goldfish.json`) |
| Agent briefing and check-in skill | [`briefing/flapboard.md`](../../../briefing/flapboard.md), [`skills/flapboard/SKILL.md`](../../../skills/flapboard/SKILL.md) |
| Discovery parity, unknown-command hint, and zero-side-effect tests | `internal/cli` (`TestRootHelpListsAllSubcommands`, `TestHelpUsageExamplesPointerAndNoSideEffects`, `TestDocsAndSchemaJSONAreLiveAndSideEffectFree`, `TestSingularProjectHint`, `TestInboxCommandHint`) |

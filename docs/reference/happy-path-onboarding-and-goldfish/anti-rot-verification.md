---
title: "Happy Path Onboarding: Anti-Rot Hint Verification"
status: accepted
stage: CURRENT
verified: 2026-12-17
verified_commit: 9dec35a
covers:
  - internal/cli/hints_test.go
  - internal/cli/cli_test.go
  - internal/cli/happy_path_hints_test.go
  - internal/cli/forward_pointers_test.go
  - internal/web/happy_path_empty_states_test.go
  - internal/server/error_hint_test.go
tags: [cli, web, testing, hints, anti-rot]
summary: "How Flapboard's automated Go tests extract printed flapboard commands from CLI error helpers, doctor repairs, and Web UI templates and validate subcommands, actions, and flags against the live CLI."
---

# Happy Path Onboarding: Anti-Rot Hint Verification

**Status:** Verified 2026-12-17 against `9dec35a`.

Printed CLI hints rot quietly whenever a flag is renamed or a subcommand splits into actions. Flapboard closes that loop mechanically inside `go test`: `internal/cli/hints_test.go` extracts every `flapboard <subcommand> ...` snippet from CLI error helpers, `doctor` repair strings, and Web UI templates and validates each subcommand, action word, and `--flag` directly against the live in-process CLI.

## Hint Extraction Pipeline (`extractFlapboardHints`)

```mermaid
flowchart LR
    src["CLI nextSteps / doctorRepair /<br/>Web templates (*.html)"] --> ext["extractFlapboardHints<br/>(template placeholders, quotes, HTML entities)"]
    ext --> reg["commandRegistry check<br/>(hint[0])"]
    reg --> act["actionDispatchers check<br/>(hint[1] for multi-action verbs)"]
    act --> help["liveFlagsFor<br/>(in-process Run(..., --help) in TempDir HOME)"]
    help --> cmp["Union parent + action flags<br/>reject unknown --flags"]
```

`extractFlapboardHints(text)` parses both plain CLI hint strings and raw Go HTML template source into argument token slices (`[][]string`):

1. **Template-action neutralization:** Replaces every Go template action (`templateActionRe`) with a bare placeholder token so dynamic slugs or titles do not introduce bogus flags or split tokens.
2. **Mention scanning:** Finds every `flapboard ` prefix (`flapboardMentionRe`) and lexes the following characters into space/tab-delimited tokens.
3. **Quote and HTML-entity preservation:** Tracks quoted strings delimited by either literal `"` or `&quot;` so multi-word flag values (`--title "..."`) stay one token, and decodes HTML entities (`&lt;`, `&gt;`, `&quot;`) per flushed token via `html.UnescapeString`.
4. **Stop boundaries:** Terminates a hint at newline/carriage-return, HTML tags (`<`, `>`), backticks, parentheses (prose asides), or an unquoted `"` immediately preceding `>` (closing an HTML attribute such as `data-copy="..."`).

Tokens are dropped only when a mention yields zero arguments. `TestExtractFlapboardHintsKeepsTrailingFlags` guards against premature truncation on HTML-escaped placeholders (`&lt;...&gt;`, `&quot;`), Go template actions, `<code>` wrappers, and trailing flags (`--siding`, `--kind`, `--title`, `--as`, `--meta`, `--to-all`).

## Live CLI Validation Pipeline (`verifyHints` and `liveFlagsFor`)

`verifyHints(t, source, hints)` checks every extracted hint slice against the live CLI without spawning external binaries:

1. **Non-empty extraction guard:** Fails immediately if a scanned source yields zero hints, preventing silent regex regressions from passing vacuously.
2. **Subcommand resolution:** Verifies `hint[0]` exists in `commandRegistry` (`internal/cli/docs.go`).
3. **Multi-action dispatch resolution:** When `hint[0]` is a key in `actionDispatchers` and `hint[1]` is a bare word (not flag-prefixed), verifies `hint[1]` is a registered action for that command and extends the command path to `[hint[0], hint[1]]`. For non-dispatcher commands, bare words are treated as positional arguments.
4. **Isolated live `--help` inspection (`liveFlagsFor`):** Sets `HOME` to `t.TempDir()`, invokes `Run(append(path, "--help"))` in-process, asserts exit code `0`, seeds accepted flags with `help` and `h`, and parses every flag line emitted by `flag.PrintDefaults` (`helpFlagRe`). Results are cached per command path for the test run.
5. **Flag verification:** Unions the parent command's flags and (when applicable) the action's flags, then strips leading `-` prefixes and `=value` suffixes from every flag-like token (`-...`) in the hint. Any flag absent from live `--help` fails the test.

> [!WARNING]
> When adding a new multi-action command (`flapboard <cmd> <action>`) or referencing one in any CLI hint or Web template, update both `commandRegistry` (`internal/cli/docs.go`) and `actionDispatchers` (`internal/cli/hints_test.go`) in the same commit. Without an `actionDispatchers` entry, `verifyHints` treats the action word as a positional argument and fails to validate the action's flags against live `--help`.

## Test Coverage Matrix

Six test files lock the five onboarding mechanisms together across packages:

| Test file | Verified invariants |
| :--- | :--- |
| `internal/cli/hints_test.go` | Extracts and live-validates hints from `nextSteps` (missing project, unreachable hub, bad flag, `401`, `403 read_only`, `403` generic), all `doctorRepair` branches plus fallback, and every `internal/web/templates/*.html` file; regression-tests HTML-entity and trailing-flag extraction |
| `internal/cli/cli_test.go` | Verifies root `--help` (`Usage:`, `Examples:`, `docs` pointer, zero ANSI, zero side effects, registry parity), singular `project` / `inbox` targeted hints, and live `docs` / `docs --output json` / `__schema` parity |
| `internal/cli/happy_path_hints_test.go` | Verifies missing-project variants, `401` proxy vs token guidance, `403` scope/read-only owner handoffs, server `hint` precedence in `doJSON`, and `doctor` human `fix:` + `--json` `hint` output |
| `internal/cli/forward_pointers_test.go` | Verifies `init`/`adopt`/`move` `stderr` pointers, `list`/`search`/`projects`/`survey` empty states (and absence of `--all`), `--json` silence, and machine-clean `flapboard file` `stdout` |
| `internal/web/happy_path_empty_states_test.go` | Verifies Concourse first-run vs filtered-empty vs calm empty states, Sidings/Surveys/Outbox copyable snippets, and `--read-only` / unauthenticated refusal copy |
| `internal/server/error_hint_test.go` | Verifies `writeErrorHint` additive inclusion, empty-hint omission, and live `401` / `403 read_only` HTTP JSON hint payloads |

## What Anti-Rot Verification Is Not

- **Not a positional-argument validator:** `verifyHints` checks subcommands, registered `actionDispatchers` words, and `--flag` names; it does not check positional argument counts, ordering, or value formats.
- **Not a rendered-template scanner:** `TestHintsFromWebTemplatesResolveAgainstLiveCLI` reads raw `internal/web/templates/*.html` source with template actions replaced by a placeholder rather than inspecting rendered HTML for every template branch.
- **Not exhaustive over non-template assets or other Go strings:** It does not scan JavaScript, CSS, Markdown docs, `forward_pointers.go` helpers (which are asserted by `forward_pointers_test.go` instead), or arbitrary Go error strings outside `nextSteps` and `doctorRepair`.
- **Not an external `goldfish` binary check:** `go test` exercises all Level 1–2 discovery contracts directly in Go without requiring an external `goldfish` binary on `PATH`.

## What a Designer Can Change Here

- **Scan forward-pointer outputs too:** Add a `TestHintsFromForwardPointersResolveAgainstLiveCLI` case in `hints_test.go` covering `listEmptyState`, `searchEmptyState`, and `projectsEmptyState` so forward-pointer helpers share the same live-CLI check.
- **Register new action dispatchers:** Add any new multi-verb subcommand to `actionDispatchers` so sub-action flags are resolved automatically.
- **Validate rendered template branches:** Feed rendered output from `RenderBoard`, `RenderExternal`, `RenderSurveys`, `RenderOutbox`, and `RenderRoadmap` into `extractFlapboardHints` to catch malformed template-interpolated commands.

## Current Values

Verified at `9dec35a`. This table owns anti-rot test regexes, dispatcher tables, extractor constants, and suite counts for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Mention scan regex | ``flapboard[ \t]+`` | `flapboardMentionRe` (`internal/cli/hints_test.go`) |
| Go template placeholder regex & token | ``\{\{[^}]*\}\}`` → `"x"` | `templateActionRe`, `extractFlapboardHints` (`internal/cli/hints_test.go`) |
| `--help` flag extraction regex | ``(?m)^\s+-{1,2}([A-Za-z0-9][A-Za-z0-9-]*)`` | `helpFlagRe` (`internal/cli/hints_test.go`) |
| Always-accepted universal flags | `help`, `h` | `liveFlagsFor` (`internal/cli/hints_test.go`) |
| Hint stop delimiters | `\n`, `\r`, `<`, `>`, `(`, `)`, `` ` ``, unquoted `"` before `>` | `extractFlapboardHints` (`internal/cli/hints_test.go`) |
| Multi-action `actionDispatchers` | `auth` (`browser`), `github` (`status`, `enable`, `disable`), `policy` (`explain`, `rules`), `projects` (`show`, `update`), `pr` (`track`, `review`, `merge`, `close`, `approve-ci`, `create`) | `actionDispatchers` (`internal/cli/hints_test.go`) |
| Onboarding test counts | `hints_test.go` (`4`), `happy_path_hints_test.go` (`8`), `forward_pointers_test.go` (`5`), `happy_path_empty_states_test.go` (`5`), `error_hint_test.go` (`2`), `cli_test.go` (`5` discovery/hint tests) | Respective `*_test.go` files |

## Where the Code Lives

| Component | Package and symbols |
| :--- | :--- |
| Hint extractor, action dispatcher map, and live CLI validator | `internal/cli` (`flapboardMentionRe`, `templateActionRe`, `helpFlagRe`, `extractFlapboardHints`, `actionDispatchers`, `liveFlagsFor`, `verifyHints`) |
| Anti-rot test entry points | `internal/cli` (`TestHintsFromCLIErrorsResolveAgainstLiveCLI`, `TestHintsFromDoctorResolveAgainstLiveCLI`, `TestHintsFromWebTemplatesResolveAgainstLiveCLI`, `TestExtractFlapboardHintsKeepsTrailingFlags`) |
| Companion onboarding test suites | `internal/cli` (`cli_test.go`, `happy_path_hints_test.go`, `forward_pointers_test.go`), `internal/web` (`happy_path_empty_states_test.go`), `internal/server` (`error_hint_test.go`) |

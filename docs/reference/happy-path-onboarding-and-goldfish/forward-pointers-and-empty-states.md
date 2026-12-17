---
title: "Happy Path Onboarding: Forward Pointers and Empty States"
status: accepted
stage: CURRENT
verified: 2026-12-17
verified_commit: 9dec35a
covers:
  - internal/cli/forward_pointers.go
  - internal/cli/cli.go
tags: [cli, onboarding, stdout, stderr, empty-states]
summary: "How Flapboard guides operators and agents after lifecycle successes and empty CLI queries on stderr while keeping stdout strictly machine-clean."
---

# Happy Path Onboarding: Forward Pointers and Empty States

**Status:** Verified 2026-12-17 against `9dec35a`.

Successful setup commands and zero-hit queries are natural stopping points where new operators and agents stall. Flapboard prints concise, pre-filled next commands on `stderr` whenever a lifecycle verb succeeds or a human query returns zero rows, while keeping `stdout` byte-for-byte clean for shell pipelines and `--json` callers.

## Stream Discipline (`stdout` vs `stderr`)

All [forward pointers](./README.md#shared-vocabulary) and empty-state suggestions flow through two helpers in `internal/cli`:

- **`writeForwardPointers(w, steps...)`:** Writes the first step prefixed with `next:` and each additional step prefixed with `or:` to `stderr`. Passing zero steps writes nothing.
- **`writeEmptyState(w, msg, steps...)`:** Writes a one-line human explanation followed by `writeForwardPointers` to `stderr`. Callers flush any `stdout` table writer before calling `writeEmptyState` so advice always renders below the table header rather than interleaved above it.

Every `--json` branch returns immediately after encoding JSON to `stdout`, before any forward pointer or empty-state helper executes.

> [!WARNING]
> Never write forward pointers, empty-state advice, or error hints to `stdout`. Downstream scripts parse bare `<display_id>` lines from `flapboard file`, `export` lines from `flapboard init`, `<from> -> <new>` mappings from `flapboard move`, and JSON documents from every `--json` flag; prose on `stdout` breaks both shell pipelines and agent JSON decoders.

## Lifecycle Success Forward Pointers

Human-mode setup and movement commands preserve their existing `stdout` contract and emit concrete follow-up commands on `stderr`:

| Command | Preserved `stdout` | `stderr` forward pointers (suppressed under `--json`) |
| :--- | :--- | :--- |
| `flapboard init` | Initialized config/store/db/token paths and `export FLAPBOARD_URL` / `FLAPBOARD_TOKEN` lines | `flapboard serve` (with Web UI URL), `flapboard doctor`, `flapboard adopt <slug>` |
| `flapboard adopt <slug>` | `Adopted <slug> (prefix <PREFIX>)` and moved inbox IDs | `flapboard list --project <slug>`, `flapboard watch --for <slug> --once --json` |
| `flapboard move <id> --to <slug>` | `<from_id> -> <display_id>` | `flapboard show <display_id>` |
| `flapboard file ...` | Single `<display_id>` line only | Zero forward pointers (only slug-normalization notes and duplicate-check preflight warnings on `stderr`) |

## Actionable CLI Empty States

Empty-result handlers distinguish **no data yet** from **filters matched zero rows**, and every emitted command changes the query rather than repeating the empty one:

### `flapboard list` (`listHasFilters`, `listEmptyState`, `browseListCommand`)

`listHasFilters` reports whether any narrowing filter (projects, statuses, kinds, labels, topics, reporter, board type, or updated-since timestamp) is active:

- **Unfiltered (`filtered == false`):** Reports no tickets in the hub yet; points to `flapboard projects` and `flapboard file --project <slug> --title "..."`.
- **Filtered with `--status`:** Reports no matching tickets; emits `browseListCommand(projects)` (`flapboard list`, preserving `--project <first>` if supplied, with status dropped).
- **Filtered by `--project` without `--status`:** Reports no matching tickets; suggests filing directly into that first project (`flapboard file --project <first> --title "..."`) or browsing the full hub (`flapboard list`).
- **Any other filter combination:** Reports no matching tickets; suggests unfiltered `flapboard list`.

> [!WARNING]
> Never emit `flapboard list --all` in an empty-state hint. Unfiltered `flapboard list` already returns every status, and `--all` cannot be combined with `--status`. `browseListCommand` enforces this by stripping status filters instead of appending `--all`.

### `flapboard search` (`searchEmptyState`)

- **Unfiltered query:** Reports `no results for "<query>"` and suggests `flapboard list`.
- **Filtered query:** Reports `no results for "<query>"` and suggests rerunning `flapboard search "<query>"` without the extra filters, or falling back to `flapboard list`.

### `flapboard projects` (`projectsEmptyState`)

Normalizes `boardType` by trimming whitespace, then branches in priority order:

- **Non-empty `--query`:** Reports `no projects match "<query>"`; suggests `flapboard projects` (preserving `--type <bt>` when set) and `flapboard adopt <slug>`.
- **External/siding board type (`external` or `siding`):** Reports `no <bt> boards yet`; suggests `flapboard file --siding <source> --title "..."` and `flapboard projects`.
- **Default (unfiltered):** Reports `no projects adopted yet`; suggests `flapboard adopt <slug>`.

### `flapboard survey` (zero matching targets)

When a newly created survey resolves zero targets in human mode, `cmdSurvey` prints `(no matching targets)` on `stdout` and writes `stderr` pointers to `flapboard projects` and a targeted `flapboard survey --to <slug> --title "<title>"` invocation.

## What Forward Pointers Are Not

- **Not a machine-parseable `stdout` contract:** Callers must never rely on `next:` or `or:` lines in scripts; `--json` suppresses them intentionally.
- **Not emitted on non-empty queries:** Once `list`, `search`, `projects`, or `survey` returns data, no empty-state advice prints.
- **Not a replacement for error handling:** Failure paths belong to the [error ladder](./error-ladder-and-doctor.md), even though both share the `next:` / `or:` `stderr` prefixes.

## What a Designer Can Change Here

- **Add pointers to additional lifecycle verbs:** Call `writeForwardPointers(stderr, ...)` after the `stdout` write and after the `--json` early return in any human-mode command.
- **Tune empty-state broadening rules:** Adjust `listEmptyState`, `searchEmptyState`, or `projectsEmptyState` so newly added filter flags suggest the smallest useful broadening step rather than dropping all context.

## Current Values

Verified at `9dec35a`. This table owns `stderr` forward-pointer formatting and CLI empty-state classification inputs for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| First `stderr` pointer prefix | `"next: "` | `writeForwardPointers` (`internal/cli/forward_pointers.go`) |
| Subsequent `stderr` pointer prefix | `"  or: "` | `writeForwardPointers` (`internal/cli/forward_pointers.go`) |
| Lifecycle verbs emitting forward pointers | `init`, `adopt`, `move` (`file` intentionally emits none) | `cmdInit`, `cmdAdopt`, `cmdMove`, `cmdFile` (`internal/cli/cli.go`) |
| Empty-state query verbs | `list`, `search`, `projects`, `survey` (zero resolved targets) | `internal/cli/cli.go`, `internal/cli/forward_pointers.go` |
| `listHasFilters` narrowing inputs | `projects`, `statuses`, `kinds`, `labels`, `topics`, `reporter`, `boardType`, `updatedSince` | `listHasFilters` (`internal/cli/forward_pointers.go`) |
| Siding board-type matches in `projectsEmptyState` | `"external"`, `"siding"` (after `strings.TrimSpace`) | `projectsEmptyState` (`internal/cli/forward_pointers.go`) |

## Where the Code Lives

| Component | Package and symbols |
| :--- | :--- |
| Pointer writers and empty-state classifiers | `internal/cli` (`writeForwardPointers`, `writeEmptyState`, `browseListCommand`, `listHasFilters`, `listEmptyState`, `searchEmptyState`, `projectsEmptyState`) |
| Lifecycle and query callers | `internal/cli` (`cmdInit`, `cmdAdopt`, `cmdMove`, `cmdFile`, `cmdList`, `cmdSearch`, `cmdProjects`, `cmdSurvey`) |
| Forward-pointer and stdout-cleanliness tests | `internal/cli` (`forward_pointers_test.go`) |

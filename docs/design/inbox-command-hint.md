---
status: accepted
stage: DECIDED
owner: mschulkind
next: "Implement Task ih-1 in inbox-command-hint-plan.md"
---

# Targeted `flapboard inbox` Unknown-Command Hint and Briefing Alignment

**Status:** 2026-12-11. Design settled against `e2b5bef`; zero open questions.

> **In short.** Running `flapboard inbox` (with any arguments) prints a concise, targeted suggestion to `stderr` pointing to `flapboard attention --for <slug>` and `flapboard list --project inbox` and exits `2` without dumping full usage help, while `briefing/flapboard.md` names both workflows explicitly.

**Why it matters.** On cold use, agents see "drain `inbox`" in the always-loaded briefing and naturally run `flapboard inbox --for <slug>`, which currently fails with `unknown command "inbox"` followed by the full 30-line CLI usage dump (`FLAPBOARD-3`).

**The shape.** One targeted `case "inbox":` branch in `Run`'s command dispatch alongside the existing singular-command hint, plus a one-line clarification in the check-in bullet of `briefing/flapboard.md`.

**Cost.** Zero wire, HTTP, storage, or server changes; adds one dispatch branch in the CLI and updates one bullet in the agent briefing.

**Needs your ruling:** None.

**Reads with:** [`inbox-command-hint-plan.md`](./inbox-command-hint-plan.md) (companion build plan, ready to build), [`agent-attention-and-duty.md`](../reference/agent-attention-and-duty.md) (project-scoped attention model).

---

## 1. Problem and Goal

Flapboard separates two distinct queues that cold users and agents easily conflate:

- **Pending attention** — unanswered tickets, mentions, and replies waiting on a specific adopted project, inspected with `flapboard attention --for <slug>` (see [`agent-attention-and-duty.md`](../reference/agent-attention-and-duty.md)).
- **The `inbox` holding queue** — the built-in untargeted project where `flapboard file` lands tickets filed without `--project` or `--siding`, inspected with `flapboard list --project inbox` (see [`founding.md`](./founding.md)).

Because `briefing/flapboard.md` currently refers to "drain `inbox`" without naming `flapboard attention --for <slug>`, cold agents frequently invoke `flapboard inbox --for <slug>`. The CLI falls through to the generic `default:` unknown-command branch, printing `unknown command "inbox"` and dumping the entire `printUsage` help text.

The goal is twofold:

1. Give `flapboard inbox` a targeted unknown-command hint that immediately directs the caller to `flapboard attention --for <slug>` (for pending attention) and `flapboard list --project inbox` (for the untargeted holding queue), without dumping the full help text.
2. Clarify `briefing/flapboard.md` so the check-in bullet explicitly names `flapboard attention --for <slug>` alongside checking the `inbox` holding queue.

## 2. CLI Surface and Behavior

### Targeted `inbox` Dispatch Branch

In `Run`'s subcommand switch, `case "inbox":` handles any invocation whose subcommand is `inbox`:

- **Output stream:** Writes only to `stderr`; `stdout` remains empty.
- **Message content:** Clearly states that `inbox` is not a command (`unknown command "inbox"`) and points to both commands and their distinct roles:
  - `flapboard attention --for <slug>` — check pending unanswered attention for your project(s).
  - `flapboard list --project inbox` — list tickets in the untargeted `inbox` holding queue.
- **No full help dump:** Does **not** call `printUsage(stderr)`. Keeping the output to a few focused lines ensures cold agents and humans immediately see the two replacement commands instead of scrolling past the full command list (`flapboard --help` remains available for full usage).
- **Exit code:** Returns `2` (usage / unknown-command exit code, matching `case "project":` and `default:`).
- **No network or store I/O:** Returns immediately from `Run` without parsing subcommand flags, reading config, or contacting the hub.

### Degenerate Inputs and Edge Cases

- **Trailing flags or positional args (`flapboard inbox --for myproj`, `flapboard inbox --json`, `flapboard inbox --help`):** All forms enter `case "inbox":`, print the same targeted suggestion to `stderr`, leave `stdout` empty, and return exit code `2`.
- **Other unknown commands (`flapboard foo`, `flapboard project`):** Unchanged; `case "project":` and `default:` keep their existing behavior.
- **Concurrency and ordering:** Not applicable; CLI command dispatch is stateless and local.
- **Client/server compatibility:** Zero HTTP, wire, SQLite, or Markdown changes; compatible across all client and hub versions.

### Briefing Alignment (`briefing/flapboard.md`)

Update the check-in bullet in [`briefing/flapboard.md`](../../briefing/flapboard.md) so it distinguishes the two workflows explicitly:

- Name `flapboard attention --for <slug>` for draining pending attention on the workspace's project(s).
- Keep the untargeted `inbox` holding queue (`flapboard list --project inbox`) clearly distinguished rather than writing bare "drain `inbox`".
- Preserve the briefing's concise length and existing bullet structure.

### Observable Outcomes (What Done Looks Like)

- Running `flapboard inbox` or `flapboard inbox --for <slug>` exits `2`, writes nothing to `stdout`, and prints a short targeted hint to `stderr` containing both `flapboard attention --for <slug>` and `flapboard list --project inbox` without the full `Host / admin commands:` usage dump.
- `briefing/flapboard.md` explicitly names `flapboard attention --for <slug>` and distinguishes it from checking the `inbox` holding queue.
- Unit tests cover `flapboard inbox` (bare and with trailing flags) and `just check-ci` passes.

## 3. Non-Goals

- **No `inbox` subcommand or alias:** Adding a working `flapboard inbox` command that aliases `attention` or `list --project inbox` is explicitly out of scope (`FLAPBOARD-3`). Doing so would perpetuate the ambiguity between project-scoped attention and the untargeted `inbox` project.
- **No changes to `attention`, `list`, or `case "project":`:** Existing subcommands and other unknown-command hints remain unchanged.
- **No server, store, or index changes:** Purely client CLI dispatch and briefing prose.

## 4. Alternatives Considered

- **Make `flapboard inbox` an alias for `flapboard attention`:** Rejected because `FLAPBOARD-3` explicitly rules it out and because `inbox` is already the name of the untargeted holding queue project, so aliasing it to `attention` would deepen the naming collision.
- **Append `printUsage(stderr)` after the `inbox` hint (mirroring `case "project":`):** Rejected because the complaint in `FLAPBOARD-3` specifically calls out dumping the entire help text, and a 30-line usage dump pushes the two-line suggestion out of immediate view.

## 5. Decision Ledger

| ID | Ruling / Decision | Decider | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- | :--- |
| D-IH1 | Add a targeted unknown-command suggestion for `flapboard inbox` pointing to `flapboard attention --for <slug>` (pending attention) and `flapboard list --project inbox` (untargeted holding queue), without adding an `inbox` subcommand alias. | Operator request (FLAPBOARD-3) — owner may overturn | 2026-12-11 | [§2](#2-cli-surface-and-behavior), [§3](#3-non-goals) | No |
| D-IH2 | Clarify `briefing/flapboard.md` to explicitly name `flapboard attention --for <slug>` alongside checking the `inbox` holding queue instead of bare "drain `inbox`". | Operator request (FLAPBOARD-3) — owner may overturn | 2026-12-11 | [§2](#2-cli-surface-and-behavior) | No |
| D-IH3 | Write the `inbox` hint only to `stderr`, omit `printUsage(stderr)` so full help is not dumped, ignore any trailing arguments/flags after `inbox`, and return exit code `2` with no hub I/O. | Designer — owner may overturn | 2026-12-11 | [§2](#2-cli-surface-and-behavior) | No |

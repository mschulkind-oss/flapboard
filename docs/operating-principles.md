# Flapboard Operating Principles

This document records the rules that govern how Flapboard is built and changed. It does not restate the [charter](charter.md) or the [design decisions](design/founding.md); it names the rules that a change must respect.

## Adopted General Principles

Portfolio-wide principles live in the user-level agent configuration and the OSS playbook, outside this repository. This repository adopts only the principles below, each stated as an inline rule with its test and its canonical source.

- **Safe client/server transitions.** Every wire, HTTP route, CLI flag, and on-disk YAML change is additive and backwards-compatible across skewed versions.
  - *Test:* can an older CLI and the current hub, or the current CLI and an older hub, still exchange this change without failing?
  - *Canonical:* [AGENTS.md, Architecture & Invariants](../AGENTS.md).

## Project Invariants

- **Canonical Markdown, ephemeral SQLite.** Markdown with YAML frontmatter is the source of truth; `flapboard.db` must always be rebuildable with `flapboard reindex` without data loss. ([AGENTS.md](../AGENTS.md); [founding.md §5.2](design/founding.md))
- **Write ordering.** Acquire the store mutex and atomically write canonical Markdown before updating SQLite or publishing to the pub/sub bus. ([AGENTS.md](../AGENTS.md))
- **Canonical IDs.** Tickets carry sequential `<PROJECT>-<N>` IDs; lookups resolve strictly by canonical ID, and moved-from IDs remain in `aliases`. ([AGENTS.md](../AGENTS.md); [founding.md §5.3](design/founding.md))
- **Explicit adoption.** Filing never creates a project. Untargeted filing lands in `inbox`. ([AGENTS.md](../AGENTS.md))
- **Trusted-proxy isolation.** With `--trust-actor-header`, `X-Scope-Project` isolation returns `404` on cross-project access. ([AGENTS.md](../AGENTS.md))
- **Embedded SPA build.** `web/dist/` is mirrored from `frontend/` and only `web/dist/.gitkeep` is tracked. ([AGENTS.md](../AGENTS.md))

## Trade-Off Tie-Breakers

When two good options conflict, prefer the one that:

1. Keeps canonical data readable and recoverable from disk over the one that is faster to query.
2. Keeps existing CLI binaries and hubs working across a version skew over the one that is cleaner.
3. Keeps Flapboard out of target repositories over the one that is more convenient to file from.
4. Adds an adapter seam over a built-in integration, as the "composable by default" goal in [founding.md §2](design/founding.md) requires.

These tie-breakers are drawn from [founding.md §2](design/founding.md) and the invariants above; they do not settle any question the owner has not already decided.

## Standing Rulings

Each ruling below is already settled in the repository record, which dates it. None is a new owner decision.

- **No implicit project creation** (2026-12-06; settled as [Decided] in [founding.md §5.2](design/founding.md), document `updated: 2026-12-06`). *Enforced by:* `flapboard adopt` and the `project.yaml` requirement in the store.
- **Ticket lookups resolve by canonical ID** (2026-12-06; settled as [Decided] in the Ticket ID Scheme of [founding.md](design/founding.md), document `updated: 2026-12-06`). *Enforced by:* the `<ID>` prefix resolver in the CLI and HTTP handlers.
- **Hub and CLI version skew is bridged additively** (2026-12-09; stated in the [AGENTS.md](../AGENTS.md) Architecture & Invariants section, added in commit `109f6e3`). *Enforced by:* the alias pairs in the bridge releases (for example `--siding` and `--external`).

Rulings that the owner has not yet made are not recorded here. Adding a portfolio principle to the Adopted General Principles section is an owner decision.

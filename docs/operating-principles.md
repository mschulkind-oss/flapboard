# Flapboard Operating Principles

These principles govern how Flapboard is designed, changed, verified, and operated. General principles link to their single-source cards; Flapboard-specific invariants, tie-breakers, and dated rulings stay local with explicit enforcement notes.

## Adopted General Principles

| Principle | One-line rule & sharp test | Canonical card |
| :--- | :--- | :--- |
| `principle-zero` | Fix recurring violations structurally, never "remember next time." **Sharp test:** *Does this fix remove a decision someone has to remember, or does it add one?* | [principle-zero](https://github.com/mschulkind-oss/matt-craft/blob/main/skills/engineering-principles/references/principle-zero.md) |
| `truthful-observable-state` | Missing data is not zero, and a check that did not run is not a pass. **Sharp test:** *Can every number or badge on this surface be traced back to a specific recorded event — and does a gap in the record show up as a gap, rather than as a good result?* | [truthful-observable-state](https://github.com/mschulkind-oss/matt-craft/blob/main/skills/engineering-principles/references/truthful-observable-state.md) |
| `human-operable-automation` | Automation uses the same supported interfaces a human does; there is no agent-only side channel. **Sharp test:** *Delete the agent. Can a human still perform this exact operation, and inspect the result, through a documented interface?* | [human-operable-automation](https://github.com/mschulkind-oss/matt-craft/blob/main/skills/engineering-principles/references/human-operable-automation.md) |
| `scoped-autonomy` | Authority is explicit, dated, and bounded; silence is never a default. **Sharp test:** *If this choice is wrong, who finds out — and how much has to be undone?* | [scoped-autonomy](https://github.com/mschulkind-oss/matt-craft/blob/main/skills/engineering-principles/references/scoped-autonomy.md) |
| `authority-not-approval` | Classify operations as mechanical, delegated, or owner-only; no actor judges its own work. **Sharp test:** *If this request goes to the owner, does the owner contribute judgment or information — or only keystrokes?* | [authority-not-approval](https://github.com/mschulkind-oss/matt-craft/blob/main/skills/engineering-principles/references/authority-not-approval.md) |
| `gate-placement` | Put confirmation and scope gates only where authority changes hands; delete theatre and guard the real boundary. **Sharp test:** *Could the actor reaching this gate already perform the guarded action by another trivial path?* | [gate-placement](https://github.com/mschulkind-oss/matt-craft/blob/main/skills/engineering-principles/references/gate-placement.md) |
| `happy-path-principle` | Never dead-end a user: every failure, refusal, empty state, and success names the concrete next step. **Sharp test:** *Can the user act on this message right now, without doing any research, and reach what they originally asked for?* | [happy-path-principle](https://github.com/mschulkind-oss/matt-craft/blob/main/skills/engineering-principles/references/happy-path-principle.md) |
| `typed-references-not-strings` | Validate cross-component references as typed values and fail closed at the first decidable gate. **Sharp test:** *If someone mistypes a target name by one letter, does the system fail loudly with an actionable error, or silently skip it?* | [typed-references-not-strings](https://github.com/mschulkind-oss/matt-craft/blob/main/skills/engineering-principles/references/typed-references-not-strings.md) |
| `tests-use-consumer-interfaces` | Tests drive the boundary real callers use, not a private seam invented for the test. **Sharp test:** *Does this test call the same entry point and pass the same data a real consumer passes?* | [tests-use-consumer-interfaces](https://github.com/mschulkind-oss/matt-craft/blob/main/skills/engineering-principles/references/tests-use-consumer-interfaces.md) |
| `visibility-with-behavior` | Ship every mechanism alongside the surface that lets an operator watch it work and watch it fail. **Sharp test:** *Can the operator watch this mechanism work, and watch it fail, from outside the program — in the change that introduces it?* | [visibility-with-behavior](https://github.com/mschulkind-oss/matt-craft/blob/main/skills/engineering-principles/references/visibility-with-behavior.md) |

## Flapboard-Specific Invariants

1. **Canonical-first write ordering.** Acquire the store mutex and atomically write canonical Markdown/YAML (`temp file + rename`) *before* updating SQLite or publishing to the SSE pub/sub bus.
   - **Enforced by:** `internal/store`, `internal/hub`, and `flapboard reindex` round-trip tests.
2. **Additive, skew-safe client/server transitions.** Because CLI binaries (rolled across workspaces) and the host hub daemon deploy independently, every wire, HTTP route, CLI flag, and on-disk YAML change must remain additive and backwards-compatible across bridge releases (old and new names/routes accepted; YAML remains readable on rollback).
   - **Enforced by:** Code review, `AGENTS.md` operating principle, and bridge compatibility tests in `internal/cli` and `internal/server`.
3. **Explicit project adoption and `inbox` fallback.** Projects exist only when explicitly adopted via `<store>/<project>/project.yaml` (`flapboard adopt`); filing never auto-creates projects. Untargeted filings land in `inbox`, and `flapboard move` reassigns a sequential ID while preserving prior IDs in `aliases`.
   - **Enforced by:** `internal/store` adoption checks and `internal/model` alias resolution tests.
4. **Strict scope and compartment isolation.** Cross-project access under scoped proxy tokens fails closed with `404` on collection, search, SSE, and item-addressed routes. Representing multiple projects never transfers permissions between them.
   - **Enforced by:** `internal/server` trusted-proxy scoping tests and `internal/policy`.
5. **Permissioned, filtered external bridges.** External intake (such as GitHub issues/PRs) enters quarantined under Gate 1 until admitted by policy or the operator; outbound public actions require explicit authorization and `head_sha` pinning through `/outbox`.
   - **Enforced by:** `internal/policy`, `internal/sync/github`, and `internal/server` `/outbox` routes.
6. **Zero-footprint target repositories.** All canonical tickets, comments, IDs, and queues live in Flapboard's own host store, never in managed Git repositories unless explicitly opted in.
   - **Enforced by:** `internal/store` path resolution and pack/workspace conventions.

## Trade-Off Tie-Breakers

When two valid engineering goals conflict, apply these tie-breakers in order:

- **Durability and human readability** over raw write throughput.
- **Fail-closed trust and scope isolation** over convenience.
- **Cross-version skew compatibility** over immediate cleanup of deprecated aliases.
- **Real-boundary and real-browser verification** over mock-only or jsdom-only checks.

## Standing Rulings

- **2026-12-20 — Self-filing is permitted for human-gated and cross-boundary DAG tickets; design OQs stay in tracked repo docs.** Human-gated tasks live on the owning project's own line as `decision | approval | action` requests (never on a personal `human` line), with orchestrator links kept strictly in the orchestrator's machine-local store.
  - **Enforced by:** [human-gated-dag-and-bridge.md](design/human-gated-dag-and-bridge.md).
- **2026-12-20 — Single human operator, one canonical hub.** Multi-machine setups connect to one canonical hub rather than replicating canonical stores. Multi-human team workflows belong in upstream trackers, not Flapboard.
  - **Enforced by:** [charter.md](charter.md) and single-store `internal/hub` architecture.
- **2026-12-20 — Auto-poll all tracked GitHub PRs without allowlists.** Any ticket tracking a GitHub PR is automatically polled for lifecycle events without requiring a separate allowlist step (`d232636`).
  - **Enforced by:** `internal/sync/github` (`runDueTrackedPRs` / `syncTrackedPR`) and `Index.ListTicketsByExternalRef` tests.
- **2026-12-19 — Vite + React SPA replaces retired Go HTML templates.** `/v1/ui/*` serves JSON view models built by `internal/web`, rendered by the SPA in `frontend/` and embedded via `web/dist/`.
  - **Enforced by:** `internal/web` returning `ErrHTMLRenderingRetired` when no sink is set, plus `frontend/` CI checks.
- **2026-12-13 — Stateless git/branch signals stay ephemeral watch events.** Commits and ref advances never create tickets; they flow as ephemeral events on `flapboard watch` for opt-in subscribers.
  - **Enforced by:** `POST /v1/branch-events`, `branch.updated` filtering in `flapboard watch`, and `internal/server` tests.

# Flapboard roadmap

Last reconciled December 20, 2026. Read top to bottom for priority, not delivery dates. Fix missing approvals first, then protect project information before sharing it. A change verified locally is not necessarily available on a running hub.

## Approvals and project visibility

1. [Keep each approved role tied to its project](design/policy-and-external-lifecycle.md). Representing several projects must not transfer permissions between them. Permission to speak for a project is separate from permission to share its data.
2. [Authorize actions on external reports](design/policy-and-external-lifecycle-plan.md). Allow investigation without routine admission. Make scoped fixes for independently reproduced bugs configurable, and require approval before substantial feature work. Record who changed ticket or comment trust, what changed and why. Admission, trust and publication remain separate decisions.

## GitHub, notifications and maintenance

3. [Acknowledge only what the reader saw](design/revision-bound-attention-ack.md). Test a reply arriving between reading and acknowledging a thread. Neither an acknowledgment nor a response should hide the unseen reply.
4. [Notify subscribers of releases and tags](design/release-and-tag-watch-events.md) so they can follow upstream versions without tracking every commit. Settled as `tag.created` and `release.published` watch events split into two items: callers post them (`flapboard release-event`), and the hub polls GitHub for projects that set `sync.github.releases: true`.
5. [Keep verification affordable](reference/scale-spot-check-harness.md). Preserve the search improvement and locally verified board rendering improvement. Measure CPU time separately from elapsed time and reduce the cost of fast checks without dropping coverage or raising limits. Settled in [verification-cpu-cost.md](design/verification-cpu-cost.md) as two parts that ship separately; build plan in [verification-cpu-cost-plan.md](design/verification-cpu-cost-plan.md).
6. **Emit GitHub-driven push/ref-update watch events and opt-in untrusted watch filtering.** Building on shipped `POST /v1/branch-events`, emit stateless `git.push` / branch ref-update pass-through events on `flapboard watch` without creating tickets when tracked default branches advance, and consider an explicit opt-in watch flag (e.g., `--include-untrusted`) for quarantined GitHub items so triage runners do not have to poll.

## Cross-project DAG

7. **Design human-gated DAG tasks, revisit no-self-filing, and define the orchestrator bridge.** Define how human-gated / human-interrupt tasks are represented in the cross-project DAG, whether and how to relax the no-self-filing rule without leaking internal execution clutter or violating ephemerality, and Flapboard's side of the orchestrator bridge contract. Blocked on the execution orchestrator adopting its own four-doc project spine.

## Outstanding follow-through

These are follow-ups, not instructions to deploy, approve a change or merge a pull request.

8. [Confirm the participant contract with consumers](design/policy-and-external-lifecycle.md) (proxy identity shipped in [per-token-proxy-scope.md](design/per-token-proxy-scope.md)). Follow through on the authority work above with an agreed integration contract and independent revocation checks. The original proposal for jail-specific headers is superseded.

## Recently shipped

- **Four-doc project spine** (`4579a9e`). Finalized [charter.md](charter.md), [operating-principles.md](operating-principles.md), [glossary.md](glossary.md), and reconciled [roadmap.md](roadmap.md) with the 1-line `Docs:` pointer in `AGENTS.md`.
- [Portfolio testing floor and Playwright real-browser E2E suite](design/testing-floor-and-playwright-e2e.md) (`7d2a44d`, `02735df`, `2e61402`, `966ef61`, `68953dd`). Added `just coverage` (70% threshold), report-only `just mutate`, `frontend/playwright.config.ts`, real-browser behavioral and invariant Playwright tests via `just e2e`, and the `Linux (Playwright e2e)` CI job.

- [Branch-change watch events without tickets](design/branch-change-watch-events.md). Added `POST /v1/branch-events`, `flapboard branch-event`, and default watch-stream filtering so `branch.updated` events reach opt-in `--type branch.updated` watchers without creating tickets.
- [Permission-filtered inbox routing suggestions](design/inbox-routing-suggestions-filter.md) (`c976bed`). Added `GET /v1/projects?can_file=true` backed by the shared `judgeFiling` predicate and CLI preflight filtering with old-hub compatibility warning.

- [Unified Web UI AppShell & CLI action boundaries](design/web-ui-persona-flow-decisions.md) (`edeefe0`, `634cd29`, `7ce8b80`). Converged all seven SPA routes onto one unified `AppShell` (deleting `TicketShell`), kept router-root SSE alive across sidebar clicks, added calm read-only `CmdCopy` hints on `/surveys`, `/roadmap`, and `/`, and aligned the four canonical operator personas.

- [Dense Operator Web UI Architecture and Persona Contracts](reference/dense-operator-web-ui/README.md) (`b5846ed`, `3686be4`, `71fc597`). Graduated the dense station-concourse Web UI design onto the shipped seven-page React SPA backed by `/v1/ui/*` honest-absence view models, explicit-width `DenseTable` primitives, canonical four-persona above-the-fold contracts, and the 56-check Chromium CDP density and overflow probe; shell convergence (`AppShell` replacing `TicketShell`) and CLI-only hints continue under item 1 above.
- [Targeted `flapboard inbox` unknown-command hint](reference/happy-path-onboarding-and-goldfish/cli-discovery.md#aliases-and-targeted-unknown-command-hints) (`b27da95`, `413e38c`). Directs `flapboard inbox` invocations to `flapboard attention --for <slug>` and `flapboard list --project inbox` on `stderr` (exit `2`, omitting full usage help), aligned with the trimmed pack briefing and `flapboard` skill.
- [Vite + React + Storybook Web UI & Design System](design/vite-react-storybook-web-ui.md) (`3686be4`, `b5846ed`). Replaced embedded Go `html/template` pages with a React 19 + TypeScript SPA backed by `DESIGN.md`, Storybook, and 56/56 `0px`-overflow dual-viewport density checks.
- [Scoped docs, public roadmaps, and sharing](design/scoped-docs-and-roadmaps.md) (`4caff24`..`deefc53`, [roadmap sharing guide](reference/roadmap-sharing.md)). Shipped compartment visibility, named readers, bounded hub bridges, CLI `roadmap`/`docs`/`policy explain` views, and unauthenticated public roadmap retrieval with fail-closed withdrawal.
- [Ticket dependency graphs and human requests](design/ticket-dependency-graphs.md) (`tg-1`..`tg-10`). Shipped link declarations, move-safe links, cycle prevention, fulfillment notifications, human-request records, and the interactive `DependencyGraph` in the Web UI.
- [Per-token proxy identity](design/per-token-proxy-scope.md) (`2a0b6fa`, `76f6234`). Shipped `kind: proxy` bearer tokens, `X-Caller-Project` workspace identity with leading-dot normalization, and `[http_proxy.inject_headers]` in `loopholes/flapboard/loophole.toml`.
- [Siding filter alias (`--siding`) for `flapboard list` and `flapboard search`](reference/cli-siding-filter-alias.md) (`14a28c6`). Shipped repeatable `--siding` filtering on `list` and `search` mapped client-side to the existing `project` query parameter, with fail-fast mutual exclusion against `--project`.
- [Quiet, ticket-scoped GitHub filing on Siding tickets](reference/sidings-upstream-github-feedback/README.md) (`41cdf43`, `9177603`, `9dc2b2a`). Shipped the collapsed `File on GitHub…` composer with live-updating `Open pre-filled in GitHub ↗` browser filing, per-siding `github_upstream.sidings` opt-in (`flapboard github enable --siding <slug>`), and copyable host commands in place of Web UI host-config mutation on ticket pages.

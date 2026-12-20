# Flapboard roadmap

Last reconciled December 19, 2026. Read top to bottom for priority, not delivery dates. Fix missing approvals first, then protect project information before sharing it. A change verified locally is not necessarily available on a running hub.

## Approvals and project visibility

1. **Show every pending Outbox approval.** Terminal tickets no longer need admission, but the [admission list](../internal/server/server.go#L2335) still checks only the latest 200 tickets. Select eligible tickets before limiting results. Make the [sidebar count](../internal/server/server.go#L2399) include all pending decisions, not just outgoing comments. Verify that publishing a reply cannot make a previously hidden admission appear.
2. [Keep each approved role tied to its project](design/policy-and-external-lifecycle.md). Representing several projects must not transfer permissions between them. Permission to speak for a project is separate from permission to share its data.
3. [Authorize actions on external reports](design/policy-and-external-lifecycle-plan.md). Allow investigation without routine admission. Make scoped fixes for independently reproduced bugs configurable, and require approval before substantial feature work. Record who changed ticket or comment trust, what changed and why. Admission, trust and publication remain separate decisions.

## GitHub, notifications and maintenance

4. **Acknowledge only what the reader saw** (`FLAPBOARD-32-revision-bound-attention-ack`). Test a reply arriving between reading and acknowledging a thread. Neither an acknowledgment nor a response should hide the unseen reply.
5. [Document independent watcher use](../skills/flapboard/SKILL.md). Dead SSE stream detection with TCP keepalive and an idle deadline has landed (`d3af6e2`). Show how to handle a notice, acknowledge it and resume without replay. Verify [cancellation](../internal/cli/cli_test.go#L513) independently of the locally tested fix for file-change notifications.
6. **Restrict inbox routing before adding escalation** (`FLAPBOARD-19-inbox-tiered-auto-router-and-ntfy-escalation`). Suggest only destinations available to the sender before introducing timed notifications.
7. **Notify subscribers of releases and tags** so they can follow upstream versions without tracking every commit.
8. **Pre-fill and copy-enable the `/roadmap` empty-entries CLI snippet.** The [roadmap page](../frontend/src/pages/RoadmapPage.tsx) empty state should pre-fill each section's project slug and provide a copyable `CmdCopy` snippet rather than a hardcoded example.
9. [Keep verification affordable](reference/scale-spot-check-harness.md). Preserve the search improvement and locally verified board rendering improvement. Measure CPU time separately from elapsed time and reduce the cost of fast checks without dropping coverage or raising limits.

## Outstanding ticket follow-through

These are follow-ups, not instructions to deploy, approve a change or merge a pull request.

10. [Confirm the participant contract with consumers](design/policy-and-external-lifecycle.md) (`FLAPBOARD-30-host-proxy-trusted-jail-metadata`; proxy identity shipped in [per-token-proxy-scope.md](design/per-token-proxy-scope.md)). Follow through on the authority work above with an agreed integration contract and independent revocation checks. The original proposal for jail-specific headers is superseded.
11. **Notify watchers of branch changes** (`FLAPBOARD-27-event-driven-git-push-watch-stream`). A consumer has an alternative source. Send repository, branch and old/new revisions as events without creating tickets. Evaluate separate opt-in notification of untrusted issue activity without changing default filtering.

## Recently shipped

- [Unified Web UI AppShell & CLI action boundaries](design/web-ui-persona-flow-decisions.md) (`edeefe0`, `634cd29`, `7ce8b80`). Converged all seven SPA routes onto one unified `AppShell` (deleting `TicketShell`), kept router-root SSE alive across sidebar clicks, added calm read-only `CmdCopy` hints on `/surveys`, `/roadmap`, and `/`, and aligned the four canonical operator personas.

- [Dense Operator Web UI Architecture and Persona Contracts](reference/dense-operator-web-ui/README.md) (`b5846ed`, `3686be4`, `71fc597`). Graduated the dense station-concourse Web UI design onto the shipped seven-page React SPA backed by `/v1/ui/*` honest-absence view models, explicit-width `DenseTable` primitives, canonical four-persona above-the-fold contracts, and the 56-check Chromium CDP density and overflow probe; shell convergence (`AppShell` replacing `TicketShell`) and CLI-only hints continue under item 1 above.
- [Targeted `flapboard inbox` unknown-command hint](reference/happy-path-onboarding-and-goldfish/cli-discovery.md#aliases-and-targeted-unknown-command-hints) (`b27da95`, `413e38c`). Directs `flapboard inbox` invocations to `flapboard attention --for <slug>` and `flapboard list --project inbox` on `stderr` (exit `2`, omitting full usage help), aligned with the trimmed pack briefing and `flapboard` skill.
- [Vite + React + Storybook Web UI & Design System](design/vite-react-storybook-web-ui.md) (`3686be4`, `b5846ed`). Replaced embedded Go `html/template` pages with a React 19 + TypeScript SPA backed by `DESIGN.md`, Storybook, and 56/56 `0px`-overflow dual-viewport density checks.
- [Scoped docs, public roadmaps, and sharing](design/scoped-docs-and-roadmaps.md) (`4caff24`..`deefc53`, [roadmap sharing guide](reference/roadmap-sharing.md)). Shipped compartment visibility, named readers, bounded hub bridges, CLI `roadmap`/`docs`/`policy explain` views, and unauthenticated public roadmap retrieval with fail-closed withdrawal.
- [Ticket dependency graphs and human requests](design/ticket-dependency-graphs.md) (`tg-1`..`tg-10`). Shipped link declarations, move-safe links, cycle prevention, fulfillment notifications, human-request records, and the interactive `DependencyGraph` in the Web UI.
- [Per-token proxy identity](design/per-token-proxy-scope.md) (`2a0b6fa`, `76f6234`). Shipped `kind: proxy` bearer tokens, `X-Caller-Project` workspace identity with leading-dot normalization, and `[http_proxy.inject_headers]` in `loopholes/flapboard/loophole.toml`.
- [Siding filter alias (`--siding`) for `flapboard list` and `flapboard search`](reference/cli-siding-filter-alias.md) (`14a28c6`). Shipped repeatable `--siding` filtering on `list` and `search` mapped client-side to the existing `project` query parameter, with fail-fast mutual exclusion against `--project`.
- [Quiet, ticket-scoped GitHub filing on Siding tickets](reference/sidings-upstream-github-feedback/README.md) (`41cdf43`, `9177603`, `9dc2b2a`). Shipped the collapsed `File on GitHub…` composer with live-updating `Open pre-filled in GitHub ↗` browser filing, per-siding `github_upstream.sidings` opt-in (`flapboard github enable --siding <slug>`), and copyable host commands in place of Web UI host-config mutation on ticket pages.

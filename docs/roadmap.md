# Flapboard roadmap

Last reconciled December 18, 2026. Read top to bottom for priority, not delivery dates. Fix missing approvals first, then protect project information before sharing it. A change verified locally is not necessarily available on a running hub.

## Approvals and project visibility

1. [Settle Web UI shell convergence and browser-action boundaries](design/web-ui-persona-flow-decisions.md). Rule the six open questions from the [post-cutover React SPA audit](audits/web-ui-persona-flow-audit.md) (unified `AppShell`, CLI-vs-browser actions for surveys/roadmaps/filing, `1280×800` fold gate, and canonical personas) so shell convergence can land.
2. **Show every pending Outbox approval.** Terminal tickets no longer need admission, but the [admission list](../internal/server/server.go#L2335) still checks only the latest 200 tickets. Select eligible tickets before limiting results. Make the [sidebar count](../internal/server/server.go#L2399) include all pending decisions, not just outgoing comments. Verify that publishing a reply cannot make a previously hidden admission appear.
2. [Enforce project visibility everywhere](design/ticket-dependency-graphs-plan.md). Compartment read and discover enforcement across v1 read/list/search/policy, comments, attention, rules, `/v1/events` replay/live delivery, and Web UI board/detail/counts has landed (`0b49ac8`..`8e7bc24`). Remaining work: check aliases and revoked access before exposing cross-project dependency links.
3. [Keep each approved role tied to its project](design/policy-and-external-lifecycle.md). Representing several projects must not transfer permissions between them. Permission to speak for a project is separate from permission to share its data.
4. [Authorize actions on external reports](design/policy-and-external-lifecycle-plan.md). Allow investigation without routine admission. Make scoped fixes for independently reproduced bugs configurable, and require approval before substantial feature work. Record who changed ticket or comment trust, what changed and why. Admission, trust and publication remain separate decisions.

## Shared planning and dependencies

5. [Expose roadmaps and documentation through authenticated requests](design/scoped-docs-and-roadmaps-plan.md). Snapshot storage and comparison, authenticated roadmap/docs sync APIs, compartment read/discover enforcement (`0b49ac8`..`8e7bc24`), ticket creation on demand, recovery after interrupted updates, lazy materialization, rename-drift catch-up, and vanished-key wake (`0af9949`) have landed. Apply the remaining cross-project visibility rules before adding CLI clients.
6. [Share charters independently of roadmap views](design/scoped-docs-and-roadmaps.md). Give each audience an approved view of priorities, progress and dependencies. Let projects select one public roadmap source without requiring a checkout. Withdraw the public view when public access cannot be verified.
7. [Add named readers, limited sharing between hubs, and web and command-line views](design/scoped-docs-and-roadmaps-plan.md). Named human consumer sessions (`d2526d4`), bounded bridge sync/export and outbox approval (`3d77ea3`, `21b69ed`, `95a3f6e`), and the per-project Roadmap and Docs Web UI tab (`1fe1aca`) have landed. Remaining work: CLI views (`dr-7`: `roadmap sync`, `docs sync`, `roadmap <project>`, `policy explain --action read`).
8. [Make ticket dependencies reliable](design/ticket-dependency-graphs.md). Record who declared each prerequisite, preserve links across moves and prevent cycles. Notify dependents when the requested outcome is fulfilled. A rejection must leave the broken plan visible.
9. [Show human requests and an interactive dependency diagram](design/ticket-dependency-graphs-plan.md). Distinguish who asked, answered and recorded the answer. Show actual outcomes, not an execution order. Verify keyboard navigation and narrow and wide layouts in a real browser before release.

## GitHub, notifications and maintenance

10. **Acknowledge only what the reader saw** (`FLAPBOARD-32-revision-bound-attention-ack`). Test a reply arriving between reading and acknowledging a thread. Neither an acknowledgment nor a response should hide the unseen reply.
11. [Document independent watcher use](../skills/flapboard/SKILL.md). Dead SSE stream detection with TCP keepalive and an idle deadline has landed (`d3af6e2`). Show how to handle a notice, acknowledge it and resume without replay. Verify [cancellation](../internal/cli/cli_test.go#L513) independently of the locally tested fix for file-change notifications.
12. **Restrict inbox routing before adding escalation** (`FLAPBOARD-19-inbox-tiered-auto-router-and-ntfy-escalation`). Suggest only destinations available to the sender before introducing timed notifications.
13. **Notify subscribers of releases and tags** so they can follow upstream versions without tracking every commit.
15. **Pre-fill and copy-enable the `/roadmap` empty-entries CLI snippet.** The [roadmap page](../frontend/src/pages/RoadmapPage.tsx) empty state should pre-fill each section's project slug and provide a copyable `CmdCopy` snippet rather than a hardcoded example.
15. [Keep verification affordable](reference/scale-spot-check-harness.md). Preserve the search improvement and locally verified board rendering improvement. Measure CPU time separately from elapsed time and reduce the cost of fast checks without dropping coverage or raising limits.

## Outstanding ticket follow-through

These are follow-ups, not instructions to deploy, approve a change or merge a pull request.

16. [Confirm the participant contract with consumers](design/policy-and-external-lifecycle.md) (`FLAPBOARD-30-host-proxy-trusted-jail-metadata`; proxy identity settled in [per-token-proxy-scope.md](design/per-token-proxy-scope.md)). Follow through on the authority work above with an agreed integration contract and independent revocation checks. The original proposal for jail-specific headers is superseded.
17. **Notify watchers of branch changes** (`FLAPBOARD-27-event-driven-git-push-watch-stream`). A consumer has an alternative source. Send repository, branch and old/new revisions as events without creating tickets. Evaluate separate opt-in notification of untrusted issue activity without changing default filtering.

## Recently shipped

- [Quiet, ticket-scoped GitHub filing on Siding tickets](reference/sidings-upstream-github-feedback/README.md) (`41cdf43`, `9177603`, `9dc2b2a`). Shipped the collapsed `File on GitHub…` composer with live-updating `Open pre-filled in GitHub ↗` browser filing, per-siding `github_upstream.sidings` opt-in (`flapboard github enable --siding <slug>`), and copyable host commands in place of Web UI host-config mutation on ticket pages.

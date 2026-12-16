# Flapboard roadmap

Last reconciled December 16, 2026. Read top to bottom for priority, not delivery dates. Quiet ticket-scoped Siding filing comes first, then missing approvals and project visibility before sharing information across projects. A change verified locally is not necessarily available on a running hub.

## Siding upstream filing UX

1. [Quiet, ticket-scoped GitHub filing on Siding tickets](design/siding-github-filing.md) ([build plan](design/siding-github-filing-plan.md)). Remove the uninvited amber `GITHUB UPSTREAM` banner from Siding ticket pages, replace it with a quiet `File on GitHub…` trigger whose primary action is **Open pre-filled in GitHub ↗** (normalizing full GitHub URLs in `PrefilledIssueURL`), scope optional direct `gh` filing per siding (`flapboard github enable --siding <slug>`), and show calm host/agent instructions instead of mutating host `config.yaml` from a Web UI button.

## Happy Path onboarding and Goldfish conformance

2. [Happy Path onboarding and Goldfish Level 2 conformance](design/happy-path-onboarding-and-goldfish.md) ([build plan](design/happy-path-onboarding-and-goldfish-plan.md)). Pass Goldfish L1–L2 CLI discovery (`Usage:`, `Examples:`, `docs --output json`, `__schema`, `goldfish.json`), climb the Happy Path next-step ladder across CLI errors, `doctor`, successes, and empty states, upgrade Web UI first-run & copyable empty states, and verify every printed hint against the live CLI in automated tests.

## Approvals and project visibility

2. **Show every pending Outbox approval.** Terminal tickets no longer need admission, but the [admission list](../internal/server/server.go#L2335) still checks only the latest 200 tickets. Select eligible tickets before limiting results. Make the [sidebar count](../internal/server/server.go#L2399) include all pending decisions, not just outgoing comments. Verify that publishing a reply cannot make a previously hidden admission appear.
2. [Enforce project visibility everywhere](design/ticket-dependency-graphs-plan.md). The policy engine exists. Apply it before returning individual records, search results, totals, related links and live or replayed events. Check aliases and revoked access before exposing cross-project links.
3. [Keep each approved role tied to its project](design/policy-and-external-lifecycle.md). Representing several projects must not transfer permissions between them. Permission to speak for a project is separate from permission to share its data.
4. [Authorize actions on external reports](design/policy-and-external-lifecycle-plan.md). Allow investigation without routine admission. Make scoped fixes for independently reproduced bugs configurable, and require approval before substantial feature work. Record who changed ticket or comment trust, what changed and why. Admission, trust and publication remain separate decisions.

## Shared planning and dependencies

5. [Expose roadmaps and documentation through authenticated requests](design/scoped-docs-and-roadmaps-plan.md). Snapshot storage and comparison provide the foundation. Ticket creation on demand and recovery after interrupted updates have passed local checks. Apply the same visibility rules to synchronization and reading before adding clients.
6. [Share charters independently of roadmap views](design/scoped-docs-and-roadmaps.md). Give each audience an approved view of priorities, progress and dependencies. Let projects select one public roadmap source without requiring a checkout. Withdraw the public view when public access cannot be verified.
7. [Add named readers, limited sharing between hubs, and web and command-line views](design/scoped-docs-and-roadmaps-plan.md). Verify what a single reader can see before extending access to another hub.
8. [Make ticket dependencies reliable](design/ticket-dependency-graphs.md). Record who declared each prerequisite, preserve links across moves and prevent cycles. Notify dependents when the requested outcome is fulfilled. A rejection must leave the broken plan visible.
9. [Show human requests and an interactive dependency diagram](design/ticket-dependency-graphs-plan.md). Distinguish who asked, answered and recorded the answer. Show actual outcomes, not an execution order. Verify keyboard navigation and narrow and wide layouts in a real browser before release.

## GitHub, notifications and maintenance

10. [Finish GitHub pull request reviews](design/github-pr-lifecycle-plan.md). Build on revision tracking, discovery and policy checks. Connect the server, web Outbox and command line, then verify that a decision applies only to the revision reviewed.
11. **Acknowledge only what the reader saw** (`FLAPBOARD-32-revision-bound-attention-ack`). Test a reply arriving between reading and acknowledging a thread. Neither an acknowledgment nor a response should hide the unseen reply.
12. [Document independent watcher use](../skills/flapboard/SKILL.md). Show how to handle a notice, acknowledge it and resume without replay. Verify [cancellation](../internal/cli/cli_test.go#L513) independently of the locally tested fix for file-change notifications.
13. **Restrict inbox routing before adding escalation** (`FLAPBOARD-19-inbox-tiered-auto-router-and-ntfy-escalation`). Suggest only destinations available to the sender before introducing timed notifications.
14. **Notify subscribers of releases and tags** so they can follow upstream versions without tracking every commit.
15. [Keep verification affordable](reference/scale-spot-check-harness.md). Preserve the search improvement and locally verified board rendering improvement. Measure CPU time separately from elapsed time and reduce the cost of fast checks without dropping coverage or raising limits.

## Outstanding ticket follow-through

These are follow-ups, not instructions to deploy, approve a change or merge a pull request.

16. [Verify the fetched proxy pack](../README.md#2-wire-into-yolo-jail-workspaces-pack) (`FLAPBOARD-31-pack-proxy-docs-mismatch`). A migration depends on this. Use a verified launcher and pinned fetched pack in a disposable workspace without an installed client, source checkout or old connection settings. Confirm shell and agent requests both reach the test hub through the proxy.
17. **Confirm inbox adoption on a compatible hub** (`FLAPBOARD-29-adopt-from-inbox-substring-match`). Incorrect moves renumber tickets. Verify that explicit addresses still work and unrelated repository imports stay in the inbox before recommending automatic adoption again.
18. [Confirm the participant contract with consumers](design/policy-and-external-lifecycle.md) (`FLAPBOARD-30-host-proxy-trusted-jail-metadata`). Follow through on the authority work above with an agreed integration contract and independent revocation checks. The original proposal for jail-specific headers is superseded.
19. **Notify watchers of branch changes** (`FLAPBOARD-27-event-driven-git-push-watch-stream`). A consumer has an alternative source. Send repository, branch and old/new revisions as events without creating tickets. Evaluate separate opt-in notification of untrusted issue activity without changing default filtering.
20. [Review artifact upload v4 to v7](https://github.com/mschulkind-oss/flapboard/pull/7) (`FLAPBOARD-24-chore-deps-bump-actions-upload`). Check that the package publishing workflow still produces the expected wheel bundle before changing the reader.
21. [Review artifact download v4 to v8](https://github.com/mschulkind-oss/flapboard/pull/6) (`FLAPBOARD-25-chore-deps-bump-actions-download`). Test with the upload change and verify extracted paths and contents before any publication.
22. [Review setup-uv v5 to v7](https://github.com/mschulkind-oss/flapboard/pull/10) (`FLAPBOARD-26-chore-deps-bump-astral-sh`). Verify tool selection and a dry run of package preparation against those downloaded files.
23. [Review GoReleaser action v6 to v7](https://github.com/mschulkind-oss/flapboard/pull/9) (`FLAPBOARD-22-chore-deps-bump-goreleaser`). Check release inputs and compare a nonpublishing build's artifacts independently of the Python workflow.
24. [Review setup-python v5 to v7](https://github.com/mschulkind-oss/flapboard/pull/8) (`FLAPBOARD-23-chore-deps-bump-actions-setup`). Verify screenshot generation last because it does not block package publishing.

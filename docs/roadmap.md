# Flapboard roadmap

Read from top to bottom for relative priority. This is not a schedule. A fix in source can still have outstanding delivery checks.

## Project visibility, then shared planning

1. [Enforce compartment boundaries](design/scoped-docs-and-roadmaps.md#31-compartments-and-read--discover-policy) before exposing relationships across projects. Apply read and discovery decisions to individual items, search, counts, links and live events.
2. [Keep project and role approvals paired](design/policy-and-external-lifecycle.md) so one participant can represent several projects without gaining another project's permissions. Keep authority to speak separate from permission to share.
3. [Share charters and roadmap views](design/scoped-docs-and-roadmaps.md) so each audience can understand project scope, priorities and dependencies without access to private plans.
4. [Show ticket dependency graphs and human participation](design/ticket-dependency-graphs.md) once readers can safely explore the links. Show actual statuses, not a proposed execution order.

## Previously planned work

5. [Complete transactional GitHub pull request handling](design/github-pr-lifecycle.md) to keep review and publication decisions tied to the revision a human saw.
6. [Document watcher behavior](../skills/flapboard/SKILL.md) so consumers can run the provider independently, handle a notice, acknowledge it and resume watching without replaying it forever.
7. [Support named human participants and bounded sharing between hubs](design/scoped-docs-and-roadmaps.md#32-single-admin-family-access-and-bounded-bridging) after single-hub visibility is reliable.
8. **Tiered inbox routing and escalation** (`FLAPBOARD-19`): restrict suggested destinations to those permitted for the sender before introducing timed notifications.
9. **Release and tag notifications:** let subscribers react to upstream version changes without tracking every commit.

## Outstanding ticket follow-through

These are follow-ups, not instructions to deploy, approve a change or merge a pull request.

10. [Verify the fetched proxy pack](../README.md#2-wire-into-yolo-jail-workspaces-pack) (`FLAPBOARD-31-pack-proxy-docs-mismatch`). A migration depends on this. Use a verified launcher and pinned fetched pack in a disposable workspace without an installed client, source checkout or old connection settings. Confirm shell and agent requests both reach the test hub through the proxy.
11. **Confirm inbox adoption on a compatible hub** (`FLAPBOARD-29-adopt-from-inbox-substring-match`). Incorrect moves renumber tickets. Verify that explicit addresses still work and unrelated repository imports stay in the inbox before recommending automatic adoption again.
12. [Confirm the participant contract with consumers](design/policy-and-external-lifecycle.md) (`FLAPBOARD-30-host-proxy-trusted-jail-metadata`). Follow through on the authority work above with an agreed integration contract and independent revocation checks. The original proposal for jail-specific headers is superseded.
13. **Notify watchers of branch changes** (`FLAPBOARD-27-event-driven-git-push-watch-stream`). A consumer has an alternative source. Send repository, branch and old/new revisions as events without creating tickets. Evaluate separate opt-in notification of untrusted issue activity without changing default filtering.
14. [Review artifact upload v4 to v7](https://github.com/mschulkind-oss/flapboard/pull/7) (`FLAPBOARD-24-chore-deps-bump-actions-upload`). Check that the package publishing workflow still produces the expected wheel bundle before changing the reader.
15. [Review artifact download v4 to v8](https://github.com/mschulkind-oss/flapboard/pull/6) (`FLAPBOARD-25-chore-deps-bump-actions-download`). Test with the upload change and verify extracted paths and contents before any publication.
16. [Review setup-uv v5 to v7](https://github.com/mschulkind-oss/flapboard/pull/10) (`FLAPBOARD-26-chore-deps-bump-astral-sh`). Verify tool selection and a dry run of package preparation against those downloaded files.
17. [Review GoReleaser action v6 to v7](https://github.com/mschulkind-oss/flapboard/pull/9) (`FLAPBOARD-22-chore-deps-bump-goreleaser`). Check release inputs and compare a nonpublishing build's artifacts independently of the Python workflow.
18. [Review setup-python v5 to v7](https://github.com/mschulkind-oss/flapboard/pull/8) (`FLAPBOARD-23-chore-deps-bump-actions-setup`). Verify screenshot generation last because it does not block package publishing.

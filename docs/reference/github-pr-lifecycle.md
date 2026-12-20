---
status: accepted
stage: CURRENT
verified: 2026-12-16
verified_commit: 65a5953
covers:
  - docs/design/external-lifecycle.sm
  - internal/lifecycle/lifecycle.go
  - internal/model/model.go
  - internal/config/config.go
  - internal/store/pr_actions.go
  - internal/index/index.go
  - internal/policy/policy.go
  - internal/hub/external.go
  - internal/hub/outbox_gates.go
  - internal/hub/pr_actions.go
  - internal/hub/pr_track.go
  - internal/sync/github/github.go
  - internal/sync/github/budget.go
  - internal/sync/github/pr_mutations.go
  - internal/server/pr_actions.go
  - internal/server/server.go
  - internal/web/embed.go
  - internal/web/templates/outbox.html
  - internal/web/templates/ticket.html
  - internal/web/templates/board.html
  - internal/cli/pr.go
  - internal/cli/cli.go
tags: [github, pr, lifecycle, outbox, policy]
---

# GitHub Pull Request Lifecycle and SHA-Pinned Outbox Gates

**Status:** Verified 2026-12-16 against `65a5953`.

Flapboard tracks incoming, outgoing, and review-requested GitHub Pull Requests (PRs) as one `kind: pr` lifecycle with PR-attached continuous integration (CI) status, inline code-review comment mirroring, `head_sha`-pinned `/outbox` human gates, and `statemap`-verified transitions, while leaving code review, `pr-triage`, and branch pushes decoupled in workspace agents or `tillr`.

| Component | Lives in |
| :--- | :--- |
| Verified PR state machine | [`external-lifecycle.sm`](../design/external-lifecycle.sm), `internal/lifecycle` |
| Data model and discovery config | `internal/model` (`ExternalRef`, `PRAction`, `DefaultKinds`), `internal/config` (`GitHubPRDiscoveryConfig`) |
| Canonical store and ephemeral index | `internal/store` (`CreatePRAction`, `StalePendingPRActions`), `internal/index` (`RebuildPRActions`) |
| Policy gates | `internal/policy` (`ActionGatePR*`, `Engine.Evaluate`) |
| Hub orchestration and URL tracking | `internal/hub` (`ProposePRAction`, `ApprovePRAction`, `RejectPRAction`, `TrackPRByURL`, `refreshExternalTicket`) |
| GitHub polling, rate-limit budget, and mutations | `internal/sync/github` (`Syncer`, `Governor`, `Publisher` / `hub.PRMutator`) |
| HTTP API, Web UI, and CLI | `internal/server` (`handleProposePRAction`, `handleTrackPR`), `internal/web` (`PRActionCard`), `internal/cli` (`cmdPR`) |

**Reads with:** [`github-sync.md`](./github-sync.md) (shared polling, live-quota `Governor`, org discovery, Gate 1 quarantine, comment `/outbox`), [`external-lifecycle.sm`](../design/external-lifecycle.sm) (verified state machine), [`policy-and-external-lifecycle.md`](../design/policy-and-external-lifecycle.md) (policy engine and host-only human auth), [`scoped-docs-and-roadmaps/compartments-and-visibility.md`](./scoped-docs-and-roadmaps/compartments-and-visibility.md) (compartment boundaries).

---

## Principles

- **P1. Decoupled execution.** Flapboard wakes project watchers on PR creation, new commits (`head_sha` change), CI transitions, and review comments. It never invokes `tillr` or runs code reviews itself.
- **P2. One PR entity across three directions.** `incoming` PRs (to your repos), `outgoing` PRs (authored by you on other repos), and `review_requested` PRs (assigned to you for review) share one `kind: pr` ticket shape and lifecycle.
- **P3. CI is strictly PR-attached.** GitHub Commit Statuses and Check Runs already surface both GitHub Actions and CircleCI on PR heads. Flapboard tracks `ci_status` on the PR ticket and wakes watchers on state changes instead of creating noisy tickets per CI run.
- **P4. SHA-pinned `/outbox` mutations.** Every outbound PR action (`Review`, `Merge`, `Close`, `Approve CI`, `Reply`, `Create PR`) is agent-proposed and pinned to the reviewed `head_sha`. A force-push invalidates stale proposals before a human can accidentally approve unreviewed code.
- **P5. Pluggable external-adapter seam.** GitHub (personal and Enterprise) ships first; future adapters (such as work Jira) plug into the same external-ref and `/outbox` contract without changing core lifecycle rules.

---

## Vocabulary

- **PR direction (`incoming` | `outgoing` | `review_requested`):** Classification stored on `ExternalRef.Direction` (`internal/model`) recording why Flapboard tracks a PR — targeting an adopted or org-discovered repo (`incoming`), authored by the authenticated user elsewhere (`outgoing`), or requesting their review (`review_requested`). Not a separate ticket `kind`; all three share `kind: pr`.
- **`head_sha` pinning** *(coined here)*: Binding a proposed outbound PR mutation (`PRAction.HeadSHA`) to the exact [Git](https://git-scm.com/book/en/v2/Git-Internals-Git-Objects) commit SHA the agent reviewed so any newer push invalidates pending proposals (`status: stale`) and rejects approval with a conflict. Does not lock internal ticket comments; `create_pr` is unpinned (`PRAction.IsSHAPinned` is false) because no remote PR head exists yet.
- **PR-attached CI** *(coined here)*: Rollup of [GitHub Check Runs](https://docs.github.com/en/rest/checks/runs) and [GitHub Commit Statuses](https://docs.github.com/en/rest/commits/statuses) (Actions, CircleCI, and other checks) stored on the PR ticket's `ci_status` and `ci_sha` metadata rather than as standalone CI-run tickets.
- **`PRAction`:** A structured outbound PR mutation (`model.PRAction` in `internal/model`) proposed by an agent or CLI user, persisted canonically as YAML under `.pr_actions/`, indexed in ephemeral [SQLite](https://www.sqlite.org/), and executed by the host `/outbox` executor on human approval.
- **`source_ref`:** A compact location pointer on mirrored tickets and comments (`Ticket.SourceRef`, `Comment.SourceRef` in `internal/model`): `<path>:<line>` (falling back to `<path>` or `<repo>#<number>`) for inline diff comments, and `<owner>/<repo>#<number>` for review bodies and PR tickets.
- **Gate 1 quarantine and `/outbox` human auth:** Defined in [`github-sync.md#gate-1-admission-and-provenance`](./github-sync.md#gate-1-admission-and-provenance) and [`github-sync.md#outbound-public-replies-and-outbox`](./github-sync.md#outbound-public-replies-and-outbox).

---

## Invariants

- **Canonical-first persistence and rebuildability.** `Hub.ProposePRAction`, `Hub.ApprovePRAction`, `Hub.RejectPRAction`, and `Hub.refreshExternalTicket` (`internal/hub`) acquire the store mutex and atomically write canonical `ticket.md` or `PA-<N>.yaml` files before updating SQLite and publishing to the in-process bus. `Hub.Reindex` rebuilds `pr_actions` solely from canonical YAML (`MarkdownStore.ListPRActions` -> `Index.RebuildPRActions`).
- **One-writer ownership:**

| State | Sole writer | Notes |
| :--- | :--- | :--- |
| `head_sha`, `ci_sha`, `ci_status`, `review_decision`, `pr_draft`, mirrored inline comments and review bodies | `internal/sync/github` via `Hub.UpsertExternalTicket` / `Hub.ImportExternalComment` | Populated from GitHub REST responses; never edited by agents |
| `PRAction` proposals (`pending_approval`) | Project agents / CLI via `Hub.ProposePRAction` | Invalidated to `stale` automatically on `head_sha` change |
| `PRAction` execution (`published` / `failed` / `rejected`) | Host `/outbox` executor via `humanGatedWebRoute` | Guarded by human session cookie, same-origin CSRF, and per-action outbox lock |

- **Double-checked `head_sha` pinning.** Flapboard verifies `head_sha` at proposal time, automatically stales pending SHA-pinned actions when a poll detects a new `head_sha` (`MarkdownStore.StalePendingPRActions`), re-checks `action.HeadSHA == ticket.ExternalRef.HeadSHA` under the outbox lock during approval, and passes `commit_id` (`SubmitReview`) or `sha` (`MergePR`) to GitHub's REST API so concurrent force-pushes fail atomically (`hub.ErrStaleHeadSHA`).
- **Draft and CI merge guards.** Both proposal and approval reject `merge` on draft PRs (`hub.ErrDraftPRMerge`). Proposal also rejects `merge` when `ci_status` is non-empty and not `success` unless explicitly overridden.
- **Additive backwards-compatible serialization.** PR fields on `ExternalRef`, `Comment.SourceRef`, and `PolicyConfig` carry `omitempty` [YAML](https://yaml.org/spec/1.2.2/) and [JSON](https://www.rfc-editor.org/rfc/rfc8259) tags; existing PR tickets populate `head_sha` on the next poll without manual migration.

---

## PR Directions, Discovery, and Inline Sync

All tracked PRs carry `kind: pr` (included in `model.DefaultKinds`) and classify their origin via `ExternalRef.Direction`:

| Direction | Discovery source | Default routing |
| :--- | :--- | :--- |
| `incoming` | Repo `/pulls` polling on adopted repos (`pull_requests: true`) or org-discovered repos (`github_sync.orgs`) | Matched adopted project (`repo:` slug), else `fallback_project` / `inbox` |
| `outgoing` | Allowlisted `search/issues` (`author:@me`), `flapboard pr track`, or approved `create_pr` outbox action | Configured `outgoing_project` (default `inbox`), explicit project, or owning ticket project |
| `review_requested` | Allowlisted `search/issues` (`review-requested:@me`) or `flapboard pr track --direction review_requested` | Configured `review_requested_project` (default `inbox`) or explicit project |

- **Allowlisted search discovery (`GitHubPRDiscoveryConfig` in `internal/config`, `Syncer.syncPRSearch` in `internal/sync/github`):** Active only when enabled and `allowlist` is non-empty (`*`, `<org>/*`, or `<org>/<repo>`). Controls *new* PR discovery only. Search queries run under `Governor`'s separate Search resource quota (`resourceSearch`), honoring full `Retry-After` and quota-reset windows up to the governor pause ceiling without dropping state (see [`github-sync.md#rate-limit-budget`](./github-sync.md#rate-limit-budget)). Each matching hit hydrates full PR details via `repos/{owner}/{repo}/pulls/{number}`.
- **Automatic tracked PR polling (`Syncer.runDueTrackedPRs`, `Syncer.syncTrackedPR` in `internal/sync/github`):** Every non-terminal ticket with a GitHub PR `external_ref` (whether created via approved `create_pr` outbox actions, `flapboard pr track`, or prior discovery) is automatically polled for `head_sha`, `ci_status`, `review_decision`, `pr_draft`, `open`/`merged`/`closed` state, issue comments, inline review comments, and review bodies — regardless of `github_sync.pr_discovery.allowlist` or project-level `sync.github` settings. Repos already polled for PRs by project or org sync are skipped here to avoid double-polling.
- **One-off URL tracking (`Hub.TrackPRByURL` in `internal/hub`):** Parses any `http`/`https` GitHub PR URL (`ParseGitHubPRURL`), fetches it through the `hub.PRFetcher` seam (`Syncer.FetchPR`), and upserts it into the target project (default `inbox`; `UpsertExternalTicket` defaults an omitted direction to `incoming`, while `flapboard pr track` defaults to `outgoing`).
- **PR-attached CI and review decision (`prChecks`, `ciStatus`, `reviewDecision` in `internal/sync/github`):** Evaluated for open PRs by combining Check Runs and Commit Statuses (`failure` > `pending` > `success` > `none`) and walking reviews chronologically per reviewer (`changes_requested` > `approved` > `review_required`). API lookup errors retain prior values rather than guessing.
- **Inline review comments and review bodies (`syncPullReviewComments`, `syncPullReviewBodies` in `internal/sync/github`):** Diff-line comments poll `repos/{repo}/pulls/comments` in ascending creation order with a short overlap watermark to avoid dropping comments across clock skew, recording `<path>:<line>` in `Comment.SourceRef` and deduplicating by `ExternalID`. Top-level review bodies poll open PR reviews and skip empty bodies. Both inherit Gate 1 provenance and author-trust rules.

> [!WARNING]
> **Never enable conditional `ETag` pagination across ascending comment endpoints or GitHub Search API queries.** `Syncer.pagesWithETags(..., conditional=true)` is sound only for `sort=updated&direction=desc` repo listings; enabling it on ascending `pulls/comments` streams or `search/issues` silently drops newly appended items.

---

## Transactional Lifecycle and Structured Outbox Actions

`docs/design/external-lifecycle.sm` (`subsystem pr_lifecycle`) defines the verified PR states and transitions, compiled to `internal/lifecycle` via `statemap gen --go`:

```mermaid
stateDiagram-v2
    [*] --> inbound_received: "Synced external PR"
    inbound_received --> quarantined: "ingest (untrusted)"
    inbound_received --> triaging: "ingest (trusted)"
    quarantined --> triaging: "admit (human)"
    quarantined --> declined: "decline (human)"
    triaging --> review_ready: "pr_evaluate (CI ok, not draft)"
    triaging --> waiting_author: "pr_evaluate (failing, draft, or changes)"
    triaging --> outbox_pending: "pr_propose_action"
    review_ready --> outbox_pending: "pr_propose_action"
    waiting_author --> outbox_pending: "pr_propose_action"
    outbox_pending --> waiting_author: "head_sha_changed"
    review_ready --> waiting_author: "head_sha_changed"
    waiting_author --> triaging: "head_sha_changed"
    outbox_pending --> triaging: "pr_approve_action (keeps active)"
    outbox_pending --> cleared: "pr_approve_action (merge / close)"
    outbox_pending --> review_ready: "pr_reject_action"
```

> [!WARNING]
> **Regenerate `internal/lifecycle/lifecycle.go` in the same commit as any edit to [`external-lifecycle.sm`](../design/external-lifecycle.sm).** CI runs `statemap check` and `statemap gen --go --check` and fails on drift.

### Pure Core, Effectful Shell, and Mutation Execution

- **Pure core (`internal/lifecycle`, `internal/policy`, `hubLifecycleHandlers` in `internal/hub`):** Validates transitions, guards, and policy gates without invoking `gh` or SQLite; illegal transitions return `hub.ErrOutboxConflict`.
- **Poll refresh (`Hub.refreshExternalTicket` in `internal/hub`):** Compares `ExternalRef` ignoring `SyncedAt` so idle polls are no-ops. On `head_sha` change, writes `ticket.md`, stales pending SHA-pinned actions, and emits `ticket.updated` (`reason: head_sha_changed`) to wake project watchers.
- **Proposal, approval, and rejection (`Hub.ProposePRAction`, `Hub.ApprovePRAction`, `Hub.RejectPRAction` in `internal/hub`):** Proposals persist as `pending_approval` and advance active tickets to `outbox_pending`. Approval acquires the per-action outbox lock, re-verifies `head_sha` (and draft state on `merge`), invokes `hub.PRMutator` (`Publisher` in `internal/sync/github`) under a bounded publish timeout so a hung `gh` subprocess fails promptly, and maps GitHub `409` / head-modified responses to `stale` (`hub.ErrStaleHeadSHA`). Successful `create_pr` actions link the new PR URL and key back onto the ticket (`kind: pr`, `direction: outgoing`). Rejection accepts `pending_approval` or `stale` and returns `outbox_pending` tickets to `review_ready` once no pending actions remain.

| Action type | SHA-pinned | GitHub operation (`Publisher` in `internal/sync/github`) |
| :--- | :--- | :--- |
| `reply` | Yes | Posts a PR comment via `Publisher.PublishComment` (`gh pr comment`) |
| `review` | Yes | Posts `POST repos/{repo}/pulls/{n}/reviews` pinned to `commit_id` (`COMMENT`, `APPROVE`, or `REQUEST_CHANGES`) |
| `merge` | Yes | Calls `PUT repos/{repo}/pulls/{n}/merge` pinned to `sha` (`squash`, `merge`, or `rebase`) |
| `close` | Yes | Closes the PR via `gh pr close` |
| `approve_ci` | Yes | Lists `action_required` workflow runs for `head_sha` and approves each via GitHub Actions API |
| `create_pr` | No | Runs `gh pr create` for an already-pushed branch and returns the new PR URL and number |

- **Policy gates (`internal/policy`):** `ActionGatePRReview`, `ActionGatePRMerge`, `ActionGatePRClose`, `ActionGatePRApproveCI`, and `ActionGatePRCreate` all default to `EffectRequireHuman` (`deny > require_human > allow`; anonymous principals denied). `PolicyConfig.AutoPostNonApprovingCommentsOrgs` (`internal/model`) is an opt-in allowlist (`<org>` or `<org>/<repo>`) permitting non-approving comments (`ActionGateReply` on PRs and `COMMENT`/`REQUEST_CHANGES` reviews) without human approval; `APPROVE`, `merge`, `close`, `approve_ci`, and `create_pr` never bypass the human gate.
- **Operational surface:**
  - **HTTP API (`internal/server`):** `POST /v1/tickets/{id}/pr-actions` proposes actions, `GET /v1/outbox/pr-actions` lists scoped outbox actions, `POST /v1/prs/track` tracks a PR by URL (enforcing `X-Scope-Project` and token bindings), and `POST /ui/outbox/pr-actions/{id}/approve|reject` executes human-gated decisions behind `humanGatedWebRoute`. See `writePRActionError` for error mappings.
  - **Web UI (`internal/web`):** `/outbox` and `/tickets/{id}` render `PRActionCard`s with abbreviated commit SHA, direction, CI status, optional inline body edit, and an explicit stale-SHA banner whenever `status == stale` or `action.HeadSHA != ticket.ExternalRef.HeadSHA`. Board and ticket views show PR direction, abbreviated SHA, CI status, and per-comment `source_ref`.
  - **CLI (`internal/cli`):** `flapboard pr` exposes `track`, `review`, `merge`, `close`, `approve-ci`, and `create` with `--json` and standard auth flags (run `flapboard pr --help` for full flag syntax); `flapboard show` renders PR direction, abbreviated head SHA, CI status, external state, and inline comment `source_ref`s.

> [!WARNING]
> **Never auto-retry failed `Merge` or `Create PR` calls.** Any non-stale `PRMutator` error transitions the action to `status: failed` with the verbatim GitHub error in `PRAction.Error` and emits `pr_action.failed`; recovery requires explicit human action.

> [!WARNING]
> **Never execute `gh pr merge`, `gh pr review --approve`, or `gh pr create` without human `/outbox` approval** (or an explicit project policy rule opting out of human approval).

---

## What This Does Not Cover

- **Code review, `pr-triage`, and git pushes (P1):** Flapboard never runs `tillr`, executes code reviews, or pushes Git branches; workspace agents push feature branches through their own `git` broker and propose `create_pr` to gate only `gh pr create`.
- **Standalone CI-run tickets (P3):** CI transitions update `ci_status` on the PR ticket and wake watchers; Flapboard never creates per-run CI tickets.
- **Unpinned mutations or silent retries:** Non-`create_pr` mutations without a matching `head_sha` are rejected, and failed mutations never retry automatically.
- **Shipped vs. unwired seams at `65a5953`:**
  - `PolicyConfig.AutoPostNonApprovingCommentsOrgs` is evaluated by `internal/policy` (`Engine.Evaluate`), but `Hub.ProposePRAction` currently queues every proposed `PRAction` as `pending_approval` without auto-publishing; all execution runs through the human-gated `/outbox` approval route.
  - `Hub.refreshExternalTicket` stales pending SHA-pinned actions and emits `ticket.updated` (`reason: head_sha_changed`) directly without invoking `EventHeadShaChanged` on `ticket.LifecycleState` (which currently transitions through `ProposePRAction`, `ApprovePRAction`, and `RejectPRAction`).
  - `Ticket.Context["pr_draft"]` is enforced on merge proposal and approval but is not rendered as a standalone Web UI badge; CLI public PR replies use `flapboard comment --public` rather than a separate `flapboard pr reply` subcommand (the `reply` action type remains available via the HTTP API and `PRMutator.ReplyPR`).

---

## Current Values

Verified at `65a5953`. The prose above explains what each setting is for; this table is the only place exact values are stated.

| Setting / Constant | Value | Defined in |
| :--- | :--- | :--- |
| `DefaultKinds` | `bug`, `feature`, `idea`, `question`, `task`, `discussion`, `pr` | `internal/model` |
| `PRAction` types / statuses | `reply`, `review`, `merge`, `close`, `approve_ci`, `create_pr` / `pending_approval`, `published`, `failed`, `rejected`, `stale` | `internal/model` |
| Canonical `PRAction` path and file mode | `<store>/.pr_actions/PA-<N>.yaml`, mode `0o644` | `internal/store` |
| Ephemeral SQLite `targetSchemaVersion` | `"19"` | `internal/index` |
| PR discovery / org discovery poll defaults | `60s` (`DefaultGitHubOrgPollInterval`) / `15m` (`DefaultGitHubOrgDiscoveryInterval`) | `internal/config` |
| GitHub pagination size / inline comment watermark overlap | `per_page=100` / `1m` overlap | `internal/sync/github` |
| Rate-limit pause ceiling (`maxPause`) | `65m` | `internal/sync/github` (`budget.go`) |
| Outbox mutation publish timeout (`outboxPublishTimeout`) | `30s` | `internal/hub` |
| Default `merge_method` / `review_event` | `"squash"` / `"COMMENT"` | `internal/hub` |
| API body limits (`propose` / `track`) | `64 KiB` / `16 KiB` | `internal/server` |
| Short SHA display length (`ShortSHA`) | `7` characters | `internal/web` |
| Stale SHA / missing human auth HTTP errors | `409 Conflict` (`head_sha_changed`) / `403 Forbidden` (`human_approval_required`) | `internal/server` |

---

## Why It's This Way

Forward-facing rulings retained so future refactors do not accidentally undo deliberate constraints.

| ID | Ruling | Why not the obvious alternative |
| :--- | :--- | :--- |
| OQ-PR1 | Scope `outgoing` and `review_requested` search discovery by an explicit org/repo allowlist (`config.yaml`, optional `*`), plus `flapboard pr track <url>` | Unscoped global `author:@me` / `review-requested:@me` polling burns GitHub's tight Search API quota and mixes personal and work repos across hubs |
| OQ-PR2 | Require human `/outbox` approval for all outbound PR mutations by default, with opt-in `auto_post_non_approving_comments_orgs` restricted to non-approving comments | Agents must never approve or merge code unilaterally; allowing opt-in internal comment posting keeps low-risk feedback fast without weakening merge/approval gates |
| OQ-PR3 | Agents push branches via their own `git` broker; `/outbox` gates only `gh pr create` | Coupling Git push credentials into the Flapboard host hub widens the hub's blast radius and duplicates workspace `git` broker policy |
| D4 | Honor full GitHub `Retry-After` / quota-reset windows via the live-quota `Governor` (up to `maxPause`) instead of a shorter fixed retry cap | Retrying before GitHub's stated reset time extends rate-limit lockouts and starves interactive `gh` users sharing the same token |

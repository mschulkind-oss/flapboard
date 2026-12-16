---
status: accepted
stage: DECIDED
next: "Implement GitHub PR discovery, inline review sync, head_sha pinning, and /outbox PR gates per settled rulings OQ-PR1, OQ-PR2, and OQ-PR3"
---

# Tracking every GitHub PR through one SHA-pinned lifecycle without coupling Flapboard to tillr

**Status:** 2026-12-13. Settled; nothing built yet. Grounded at `b145747`.

> **In short.** Flapboard models incoming, outgoing, and review-requested GitHub PRs as one `kind: pr` transactional lifecycle with `head_sha`-pinned `/outbox` human gates, while leaving code review, `pr-triage`, and fix execution decoupled in repo agents or `tillr`.

**Why it matters.** Today PRs are polled only per-adopted-repo, inline review threads are missed, and there is no way to track outgoing PRs or review requests across personal and work repos with safe, SHA-pinned human gates.

**The shape.** Three discovery modes (`incoming`, `outgoing`, `review_requested`) feed one `statemap`-verified PR lifecycle (extending [`external-lifecycle.sm`](./external-lifecycle.sm)) with PR-attached CI (Actions + CircleCI), inline review sync, and SHA-pinned `/outbox` actions.

**Cost.** Extends `internal/sync/github`, [`external-lifecycle.sm`](./external-lifecycle.sm), and `/outbox` with PR-specific payloads and `head_sha` conflict checks; adds no direct dependency on `tillr`.

**Start at [§4](#4-transactional-pr-lifecycle-and-head_sha-pinning)** — the PR state machine and SHA-pinned `/outbox` gates.

**Settled rulings:** [OQ-PR1](#OQ-PR1), [OQ-PR2](#OQ-PR2), [OQ-PR3](#OQ-PR3) (see [Decision Ledger](#9-decision-ledger)).

**Reads with:** [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md) (shared compartment and boundary model), [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md) (existing policy engine and `/outbox`), [`external-lifecycle.sm`](./external-lifecycle.sm) (existing state machine), [`../roadmap.md`](../roadmap.md) (priority and sequencing).

---

## 1. Verdict and Core Principles

Flapboard and `tillr` remain strictly independent. Flapboard owns **PR discovery, provenance, transactional state tracking, and `/outbox` human gates**; whichever agent or orchestrator watches a project owns running `pr-triage`, reviewing diffs, and pushing commits.

- **P1. Decoupled execution.** Flapboard wakes project watchers on PR creation, new commits (`head_sha` change), CI transitions, and review comments. It never invokes `tillr` or runs code reviews itself.
- **P2. One PR entity across three directions.** `incoming` PRs (to your repos), `outgoing` PRs (authored by you on other repos), and `review_requested` PRs (assigned to you for review) share one `kind: pr` ticket shape and lifecycle.
- **P3. CI is strictly PR-attached.** GitHub Commit Statuses and Check Runs already surface both GitHub Actions and CircleCI on PR heads. Flapboard tracks `ci_status` on the PR ticket and wakes watchers on state changes instead of creating noisy tickets per CI run.
- **P4. SHA-pinned `/outbox` mutations.** Every outbound PR action (`Review`, `Merge`, `Close`, `Approve CI`, `Reply`, `Create PR`) is agent-proposed and pinned to the reviewed `head_sha`. A force-push invalidates stale proposals before a human can accidentally approve unreviewed code.
- **P5. Pluggable external-adapter seam.** GitHub (personal and Enterprise) ships first; future adapters (such as work Jira) plug into the same external-ref and `/outbox` contract without changing core lifecycle rules.

## 2. Vocabulary, Current State, and Gap

### 2.1 Vocabulary and Boundary Exclusions

- **PR direction** (`incoming` | `outgoing` | `review_requested`): Classifies why Flapboard is tracking a PR (authored by someone else targeting your adopted repo, authored by you elsewhere, or requesting your review). It is **not** a separate ticket `kind`; all three share `kind: pr`.
- **`head_sha` pinning** *(coined here)*: Binding every proposed outbound PR mutation (`Review`, `Merge`, `Close`, `Approve CI`) to the exact Git commit SHA the agent reviewed, so any subsequent push invalidates the proposal with `409 head_sha_changed`. It is **not** an optimistic lock on ticket prose comments.
- **PR-attached CI** *(coined here)*: Rollup of GitHub Check Runs and Commit Statuses (including GitHub Actions and CircleCI) stored on the PR ticket's `ci_status` and `ci_sha` fields. It is **not** a standalone CI-run ticket stream.

### 2.2 Current State and Gap

Flapboard's `internal/sync/github` already polls `repos/{owner}/{repo}/pulls?state=all`, computes `ci_status` and `review_decision`, tracks `ExternalRef.State` (`open` | `closed` | `merged`), and routes outbound issue comments through `/outbox` under [`external-lifecycle.sm`](./external-lifecycle.sm).

Four gaps prevent end-to-end PR workflows:

1. **No `outgoing` or `review_requested` discovery:** Only PRs on adopted repos with `pull_requests: true` are synced; PRs you open elsewhere or review requests routed to a dedicated review workspace are invisible.
2. **Missing inline code-review threads:** Syncing `issues/comments` misses `pulls/{n}/comments` (diff-line comments) and `pulls/{n}/reviews` bodies.
3. **No `head_sha` pinning:** `ExternalRef` does not persist `head_sha`, so new commits or force-pushes do not invalidate stale `/outbox` proposals or explicitly signal a re-review cycle.
4. **No PR mutation gates in `/outbox`:** `/outbox` supports issue comments and issue close, not `Create PR`, `Submit Review` (`APPROVE` / `REQUEST_CHANGES` / `COMMENT`), `Merge` (squash/merge/rebase), `Close PR`, or fork `Approve CI`.

## 3. Three PR Directions and Routing

| Direction | Discovery source | Default routing | Typical trust / gate |
| :--- | :--- | :--- | :--- |
| `incoming` | `repos/{owner}/{repo}/pulls` (and `/issues`) on adopted repos or org-discovered repos ([OQ-PR1](#OQ-PR1)) | Matched adopted project (`repo:` URL/slug), else `inbox` | Untrusted unless `trusted_authors`; `Merge`/`Reply` gated |
| `outgoing` | `author:@me` search within the configured allowlist, `flapboard pr track <url>`, or `/outbox` `Create PR` | Owning project or siding | Self-authored; `Create PR` / public replies policy-gated |
| `review_requested` | `review-requested:@me` search scoped by the explicit org/repo allowlist ([OQ-PR1](#OQ-PR1)) | Configured target project (e.g., `code-review`) | Routes straight to review workspace; `Submit Review` gated |

Discovery for `outgoing` and `review_requested` PRs is scoped by an explicit org/repo allowlist in `config.yaml` (with optional `*` wildcard per host), plus `flapboard pr track <url>` for one-offs. Org-wide discovery polls `GET /orgs/{org}/repos` on a `15m` interval with `ETag` conditional requests so newly created repositories (for example across `mschulkind-oss/*`) are picked up automatically for both issues and PRs without per-repo config. Personal and work GitHub identities remain isolated on their respective hubs (using each host's `gh` broker/token and compartment rules from [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md)).

## 4. Transactional PR Lifecycle and `head_sha` Pinning

```mermaid
stateDiagram-v2
    [*] --> Quarantined: "Untrusted incoming PR"
    [*] --> Active: "Trusted / outgoing / review_requested"
    Quarantined --> Active: "Human Admit (Gate 1)"
    Quarantined --> Declined: "Human Decline"
    Active --> ReviewReady: "ci_status=success & not draft"
    Active --> WaitingAuthor: "ci_status=failure or changes_requested"
    WaitingAuthor --> Active: "New head_sha pushed (wakes watcher)"
    ReviewReady --> OutboxPending: "Agent proposes Review / Merge / Close / Reply"
    OutboxPending --> WaitingAuthor: "head_sha changed -> 409 stale (wakes watcher)"
    OutboxPending --> Active: "Human approves Reply / Review"
    OutboxPending --> Cleared: "Human approves Merge or Close"
```

### 4.1 Pure Lifecycle vs. Effectful GitHub Shell and One-Writer Ownership

- **Pure decision core:** `internal/lifecycle` (generated from [`external-lifecycle.sm`](./external-lifecycle.sm)) and `internal/policy` evaluate state transitions, `proposed_head_sha == current_head_sha` eligibility, and gate requirements without calling `gh` or SQLite.
- **Effectful shell:** `internal/sync/github` polls GitHub, and the `/outbox` executor runs `gh` mutations only after human approval (or explicit policy allow) and persists canonical Markdown before updating SQLite.

| State | Sole Writer | Notes |
| :--- | :--- | :--- |
| `head_sha`, `ci_sha`, `ci_status`, `review_decision`, mirrored inline comments | `internal/sync/github` | Populated from GitHub poll responses; never edited by agents |
| `/outbox` PR mutation proposals (`pending_approval`) | Project agents / CLI | Created via API/CLI; invalidated automatically when `head_sha` changes |
| `/outbox` mutation execution (`published` / `failed` / `rejected`) | Host `/outbox` executor | Runs only on valid human auth cookie (`human.token`) or explicit policy rule |

### 4.2 Inline Review Threads and `head_sha` Tracking

- **Synced review data:** `internal/sync/github` polls `pulls/{n}/comments` and `pulls/{n}/reviews` alongside `issues/comments` (`100` comments/page), storing `source_ref` (e.g., `path/to/file.go:42`) on mirrored comments and waking project watchers on new entries.
- **`head_sha` & `ci_sha`:** `ExternalRef` persists `head_sha` and `ci_sha`. When a poll sees `head_sha` change, Flapboard updates the ticket, emits `ticket.updated` (`reason: head_sha_changed`) to wake the watcher, and marks any pending SHA-pinned `/outbox` actions stale (`409 head_sha_changed`).

### 4.3 Structured `/outbox` PR Actions

Agents propose PR actions directly on the ticket (via CLI/API), which appear in `/outbox` for one-click approval or in-place editing:

- **Reply / Inline Comment:** Drafts a reply (optionally tied to a review thread ID).
- **Submit Review:** `COMMENT`, `APPROVE`, or `REQUEST_CHANGES` with optional body, pinned to `head_sha`.
- **Merge PR:** Strategy (`squash` | `merge` | `rebase`) + `head_sha`, blocked if `ci_status != success` unless explicitly overridden. Passed to GitHub's merge API `sha` parameter so GitHub rejects races atomically.
- **Close PR / Approve Fork CI:** Explicit `/outbox` buttons with `head_sha` verification.
- **Create PR (outgoing):** Agent-drafted title, body, base/head branches; the workspace agent pushes the feature branch via its own `git` broker, while `/outbox` gates only `gh pr create` on approval and links the resulting PR URL/number to the ticket ([OQ-PR3](#OQ-PR3)).
- **Default gate preset:** All outbound PR actions (`Reply`, `Submit Review`, `Merge`, `Close PR`, `Approve CI`, `Create PR`) require human `/outbox` approval by default, with an opt-in policy preset to auto-post non-approving comments on configured internal orgs ([OQ-PR2](#OQ-PR2)).

## 5. Edge Cases, Failure Modes, Concurrency, and Defaults

- **Poll cadence & rate limits:** Default `60s` poll interval per repo syncer (`15m` for org repo enumeration via `GET /orgs/{org}/repos`); uses conditional `ETag` requests and honors full `Retry-After` / quota-reset windows via the live-quota `Governor` (`internal/sync/github/budget.go`, capped at `maxPause` = `65m` so a bogus reset header cannot park the poller indefinitely; see [`github-sync.md`](../reference/github-sync.md#rate-limit-budget)) without dropping state. *(Designer reconciliation replacing the earlier `15m` cap to match the shipped `Governor`; owner may overturn.)*
- **Concurrent force-push vs. human click:** Both Flapboard's pre-check (`proposed_head_sha == current_head_sha`) and GitHub's `sha` parameter on `PUT /pulls/{n}/merge` reject stale merges with `409 head_sha_changed`; the human sees a clear stale notice and the watcher is re-woken.
- **Non-idempotent API failures:** Failed `Merge` or `Create PR` calls transition the outbox item to `failed` with the verbatim GitHub error and never auto-retry without human action.
- **Draft PRs:** Synced with `pr_draft: true`; agents may inspect them, but `Merge` proposals are disallowed while `pr_draft` is true.
- **Existing tickets:** Existing GitHub PR tickets without `head_sha` populate `head_sha` on the next sync poll with no migration required.
- **Forbidden behavior:** Flapboard must never execute `gh pr merge`, `gh pr review --approve`, or `gh pr create` without either an explicit human `/outbox` approval or an explicit project policy rule opting out of human approval.

## 6. Alternatives Considered

| Alternative | Verdict |
| :--- | :--- |
| Embed `pr-triage` / `tillr` execution inside Flapboard | Rejected — couples Flapboard to `tillr` and violates single-responsibility ([§1](#1-verdict-and-core-principles), P1). |
| Create a Flapboard ticket for every CircleCI / Actions run | Rejected — floods the board; PR-attached `ci_status` covers CircleCI via GitHub statuses ([§1](#1-verdict-and-core-principles), P3). |
| Unpinned `/outbox` Merge button (merges whatever is on `HEAD`) | Rejected — a force-push between agent review and human click could merge unreviewed code ([§4.3](#43-structured-outbox-pr-actions)). |

## 7. Risks and Mitigations

| Risk | Mitigation |
| :--- | :--- |
| GitHub Search API rate limits on `author:@me` / `review-requested:@me` | Scope search queries by configured org/repo allowlist ([OQ-PR1](#OQ-PR1)) and poll with conditional headers + backoff ([§5](#5-edge-cases-failure-modes-concurrency-and-defaults)). |
| Inline review comment storm from noisy bots | Reuse Gate 1 quarantine / author filtering so bot chatter does not spam `attention`. |
| Stale `/outbox` merge after force-push | Enforce `head_sha` equality locally and via GitHub's `sha` merge parameter ([§4.3](#43-structured-outbox-pr-actions)). |

## 8. What Done Looks Like

- `flapboard show <id>` displays `direction` (`incoming` | `outgoing` | `review_requested`), short `head_sha`, `ci_status`, `external_state` (`open` | `closed` | `merged`), and inline review comments with `path:line` `source_ref`s.
- Pushing a new commit to a tracked PR wakes the project's `flapboard watch` loop with `reason: head_sha_changed`, and clicking a previously queued `/outbox` Merge or Review returns `409 head_sha_changed` instead of mutating the new commit.
- Both GitHub Actions and CircleCI checks roll up into the PR ticket's `ci_status` without spawning standalone CI tickets.

## 9. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D1 | Decouple Flapboard (PR lifecycle + `/outbox` gates) from repo agents / `tillr` (code review + fixes) | 2026-12-11 | [§1](#1-verdict-and-core-principles) | — |
| D2 | Unify `incoming`, `outgoing`, and `review_requested` under one `kind: pr` lifecycle | 2026-12-11 | [§3](#3-three-pr-directions-and-routing) | — |
| D3 | Keep CI strictly PR-attached (covering Actions + CircleCI via GitHub statuses) | 2026-12-11 | [§1](#1-verdict-and-core-principles) | — |
| <a id="OQ-PR1"></a>[OQ-PR1](#OQ-PR1) | Explicit org/repo allowlist in `config.yaml` (with optional `*` wildcard per host), plus `flapboard pr track <url>` for one-offs | 2026-12-13 | [§3](#3-three-pr-directions-and-routing) | — |
| <a id="OQ-PR2"></a>[OQ-PR2](#OQ-PR2) | Human-gate all outbound PR actions by default, with an opt-in policy preset to auto-post non-approving comments on configured internal orgs | 2026-12-13 | [§4.3](#43-structured-outbox-pr-actions) | — |
| <a id="OQ-PR3"></a>[OQ-PR3](#OQ-PR3) | Agent pushes the feature branch via its own `git` broker; `/outbox` gates only `gh pr create` | 2026-12-13 | [§4.3](#43-structured-outbox-pr-actions) | — |
| D4 | Align PR discovery rate-limit backoff with the shipped live-quota `Governor` (`maxPause = 65m` ceiling, honoring full `Retry-After` / reset windows; designer reconciliation with [`github-sync.md`](../reference/github-sync.md#rate-limit-budget), owner may overturn) | 2026-12-16 | [§5](#5-edge-cases-failure-modes-concurrency-and-defaults) | — |

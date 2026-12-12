---
status: in-review
stage: DESIGN
next: "Rule OQ-PR1, OQ-PR2, and OQ-PR3 to finalize PR discovery scope, work-org approval presets, and Create PR branch gating"
---

# Transactional GitHub PR Lifecycle and External Adapter Seam

**Status:** 2026-12-11. Nothing built. Grounded at `b145747`.

> **In short.** Flapboard models incoming, outgoing, and review-requested GitHub PRs as one `kind: pr` transactional lifecycle with `head_sha`-pinned `/outbox` human gates, while leaving code review, `pr-triage`, and fix execution decoupled in repo agents or `tillr`.

**Why it matters.** Today PRs are polled only per-adopted-repo, inline review threads are missed, and there is no way to track outgoing PRs or review requests across personal and work repos with safe, SHA-pinned human gates.

**The shape.** Three discovery modes (`incoming`, `outgoing`, `review_requested`) feed one `statemap`-verified PR lifecycle (extending [`external-lifecycle.sm`](./external-lifecycle.sm)) with PR-attached CI (Actions + CircleCI), inline review sync, and SHA-pinned `/outbox` actions.

**Cost.** Extends `internal/sync/github`, [`external-lifecycle.sm`](./external-lifecycle.sm), and `/outbox` with PR-specific payloads and `head_sha` conflict checks; adds no direct dependency on `tillr`.

**Start at [§4](#4-transactional-pr-lifecycle-and-head_sha-pinning)** — the PR state machine and SHA-pinned `/outbox` gates.

**Needs your ruling:** [OQ-PR1](#OQ-PR1), [OQ-PR2](#OQ-PR2), [OQ-PR3](#OQ-PR3).

**Reads with:** [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md) (shared compartment and boundary model), [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md) (existing policy engine and `/outbox`), [`external-lifecycle.sm`](./external-lifecycle.sm) (existing state machine), [`../roadmap.md`](../roadmap.md) (priority and sequencing).

---

## 1. Verdict and Core Principles

Flapboard and `tillr` remain strictly independent. Flapboard owns **PR discovery, provenance, transactional state tracking, and `/outbox` human gates**; whichever agent or orchestrator watches a project owns running `pr-triage`, reviewing diffs, and pushing commits.

- **P1. Decoupled execution.** Flapboard wakes project watchers on PR creation, new commits (`head_sha` change), CI transitions, and review comments. It never invokes `tillr` or runs code reviews itself.
- **P2. One PR entity across three directions.** `incoming` PRs (to your repos), `outgoing` PRs (authored by you on other repos), and `review_requested` PRs (assigned to you for review) share one `kind: pr` ticket shape and lifecycle.
- **P3. CI is strictly PR-attached.** GitHub Commit Statuses and Check Runs already surface both GitHub Actions and CircleCI on PR heads. Flapboard tracks `ci_status` on the PR ticket and wakes watchers on state changes instead of creating noisy tickets per CI run.
- **P4. SHA-pinned `/outbox` mutations.** Every outbound PR action (`Review`, `Merge`, `Close`, `Approve CI`, `Reply`, `Create PR`) is agent-proposed and pinned to the reviewed `head_sha`. A force-push invalidates stale proposals before a human can accidentally approve unreviewed code.
- **P5. Pluggable external-adapter seam.** GitHub (personal and Enterprise) ships first; future adapters (such as work Jira) plug into the same external-ref and `/outbox` contract without changing core lifecycle rules.

## 2. Current State and Gap

Flapboard's `internal/sync/github` already polls `repos/{owner}/{repo}/pulls?state=all`, computes `ci_status` and `review_decision`, tracks `ExternalRef.State` (`open` | `closed` | `merged`), and routes outbound issue comments through `/outbox` under [`external-lifecycle.sm`](./external-lifecycle.sm).

Four gaps prevent end-to-end PR workflows:

1. **No `outgoing` or `review_requested` discovery:** Only PRs on adopted repos with `pull_requests: true` are synced; PRs you open elsewhere or review requests routed to a dedicated review workspace are invisible.
2. **Missing inline code-review threads:** Syncing `issues/comments` misses `pulls/{n}/comments` (diff-line comments) and `pulls/{n}/reviews` bodies.
3. **No `head_sha` pinning:** `ExternalRef` does not persist `head_sha`, so new commits or force-pushes do not invalidate stale `/outbox` proposals or explicitly signal a re-review cycle.
4. **No PR mutation gates in `/outbox`:** `/outbox` supports issue comments and issue close, not `Create PR`, `Submit Review` (`APPROVE` / `REQUEST_CHANGES` / `COMMENT`), `Merge` (squash/merge/rebase), `Close PR`, or fork `Approve CI`.

## 3. Three PR Directions and Routing

| Direction | Discovery source | Default routing | Typical trust / gate |
| :--- | :--- | :--- | :--- |
| `incoming` | `repos/{owner}/{repo}/pulls` on adopted repos | Owning adopted project | Untrusted unless `trusted_authors`; `Merge`/`Reply` gated |
| `outgoing` | `author:@me` search, `flapboard pr track <url>`, or `/outbox` `Create PR` | Owning project or siding | Self-authored; `Create PR` / public replies policy-gated |
| `review_requested` | `review-requested:@me` search across configured scope | Configured target project (e.g., `code-review`) | Routes straight to review workspace; `Submit Review` gated |

Personal and work GitHub identities remain isolated on their respective hubs (using each host's `gh` broker/token and compartment rules from [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md)).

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

### 4.1 Inline Review Threads and `head_sha` Tracking

- **Synced review data:** `internal/sync/github` polls `pulls/{n}/comments` and `pulls/{n}/reviews` alongside `issues/comments`, storing `source_ref` (e.g., `path/to/file.go:42`) on mirrored comments and waking project watchers on new entries.
- **`head_sha` & `ci_sha`:** `ExternalRef` (or PR context) persists `head_sha` and `ci_sha`. When a poll sees `head_sha` change, Flapboard updates the ticket, emits `ticket.updated` (`reason: head_sha_changed`) to wake the watcher, and invalidates any pending SHA-pinned `/outbox` actions.

### 4.2 Structured `/outbox` PR Actions

Agents propose PR actions directly on the ticket (via CLI/API), which appear in `/outbox` for one-click approval or in-place editing:

- **Reply / Inline Comment:** Drafts a reply (optionally tied to a review thread ID).
- **Submit Review:** `COMMENT`, `APPROVE`, or `REQUEST_CHANGES` with optional body, pinned to `head_sha`.
- **Merge PR:** Strategy (`squash` | `merge` | `rebase`) + `head_sha`, blocked if `ci_status != success` unless explicitly overridden. Passed to GitHub's merge API `sha` parameter so GitHub rejects races atomically.
- **Close PR / Approve Fork CI:** Explicit `/outbox` buttons with `head_sha` verification.
- **Create PR (outgoing):** Agent-drafted title, body, base/head branches; executes `gh pr create` on approval and links the resulting PR URL/number to the ticket.

## 5. Edge Cases, Failure Modes, Concurrency, and Defaults

- **Poll cadence & rate limits:** Default `60s` poll interval per syncer; uses conditional `ETag` requests and honors `Retry-After` / secondary rate-limit backoff without dropping state.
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
| Unpinned `/outbox` Merge button (merges whatever is on `HEAD`) | Rejected — a force-push between agent review and human click could merge unreviewed code ([§4.2](#42-structured-outbox-pr-actions)). |

## 7. Risks and Mitigations

| Risk | Mitigation |
| :--- | :--- |
| GitHub Search API rate limits on `author:@me` / `review-requested:@me` | Scope search queries by configured org/repo allowlist ([OQ-PR1](#OQ-PR1)) and poll with conditional headers + backoff ([§5](#5-edge-cases-failure-modes-concurrency-and-defaults)). |
| Inline review comment storm from noisy bots | Reuse Gate 1 quarantine / author filtering so bot chatter does not spam `attention`. |
| Stale `/outbox` merge after force-push | Enforce `head_sha` equality locally and via GitHub's `sha` merge parameter ([§4.2](#42-structured-outbox-pr-actions)). |

## 8. Open Questions and Decision Ledger

### Open Questions

1. 💬 **OQ-PR1: How should `review_requested` and `outgoing` PR discovery be scoped?**

   <!-- vantage: question id=OQ-PR1 leaning="Explicit org/repo allowlist in config.yaml (with optional wildcard per host) so personal and work hubs never accidentally pull unrelated repos." -->

   _Leaning:_ Explicit org/repo allowlist in `config.yaml` (with optional wildcard per host) so personal and work hubs never accidentally pull unrelated repos.

   **Answer:**
   > _(empty — fill in when decided)_

2. 💬 **OQ-PR2: What should the default `/outbox` gate preset be for internal work-org PRs?**

   <!-- vantage: question id=OQ-PR2 leaning="Keep all outbound PR mutations (Reply, Review, Merge, Close) human-gated by default, with an opt-in preset to auto-post non-approving comments on internal work repos." -->

   _Leaning:_ Keep all outbound PR mutations (`Reply`, `Review`, `Merge`, `Close`) human-gated by default, with an opt-in preset to auto-post non-approving comments on internal work repos.

   **Answer:**
   > _(empty — fill in when decided)_

3. 💬 **OQ-PR3: For outgoing `Create PR` proposals, should `/outbox` gate only PR creation or branch push too?**

   <!-- vantage: question id=OQ-PR3 leaning="Agent pushes the feature branch (or prepares a local ref) and /outbox gates gh pr create, keeping git credentials in the repo's broker." -->

   _Leaning:_ Agent pushes the feature branch (or prepares a local ref) and `/outbox` gates `gh pr create`, keeping git credentials in the repo's broker.

   **Answer:**
   > _(empty — fill in when decided)_

### Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D1 | Decouple Flapboard (PR lifecycle + `/outbox` gates) from repo agents / `tillr` (code review + fixes) | 2026-12-11 | [§1](#1-verdict-and-core-principles) | — |
| D2 | Unify `incoming`, `outgoing`, and `review_requested` under one `kind: pr` lifecycle | 2026-12-11 | [§3](#3-three-pr-directions-and-routing) | — |
| D3 | Keep CI strictly PR-attached (covering Actions + CircleCI via GitHub statuses) | 2026-12-11 | [§1](#1-verdict-and-core-principles) | — |

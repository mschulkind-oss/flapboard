---
status: accepted
stage: DECIDED
owner: mschulkind
---

# Opt-In Two-Way GitHub Issues & Pull Requests Sync

**Status:** 2026-12-10. Phase 1 built (`f57a80f`, `187ab4e`, `08a7edf`); Phase 2 designed, not yet built. Evidence verified at `c9d46de`.

> **In short.** Flapboard adds opt-in, host-side GitHub Issues and Pull Requests sync so internal agent triage and external contributor threads share one board while preventing accidental public posts.

**Why it matters.** External Issues and PRs currently live outside Flapboard. Unifying them into opted-in projects lets agents triage incoming work and draft public replies through existing watch and duty workflows without holding GitHub write credentials.

**The shape.** Per-project opt-in config in `project.yaml`, internal-by-default comment visibility, an ephemeral SQLite schema bump (`"11"` → `"12"`), an injectable `gh` CLI inbound poller and outbound publisher (`internal/sync/github/`), explicit CLI/Web UI `[EXTERNAL]` and `[INTERNAL]`/`[PUBLIC]` guardrails, and a human-in-the-loop Web UI approval outbox for `--public` replies.

**Cost.** Bumping `targetSchemaVersion` triggers a one-time rebuild of the ephemeral SQLite database (`flapboard.db`) on first open after upgrade, with zero canonical Markdown data loss. Phase 2 adds loopback Web UI POST routes for outbox approval and rejection (disabled under `--read-only` and `--disable-web-ui`).

**Start at [§2](#2-data-model-and-configuration)** for canonical Markdown and SQLite changes, [§3](#3-inbound-poller-architecture) for the host-side `gh` poller, and [§5](#5-phase-2-outbound---public-comment-outbox-approval-gate-and-gh-publishing) for the Phase 2 approval outbox and `gh` publisher.

**Needs your ruling:** None (every decision in [§7](#7-decision-ledger) is a settled designer or operator-request decision that the owner may overturn).

**Reads with:** [`github-sync-plan.md`](./github-sync-plan.md) (companion Phase 2 build plan), [`founding.md`](./founding.md) (canonical Markdown / ephemeral SQLite split), [`agent-attention-and-duty.md`](./agent-attention-and-duty.md) (duty catch-up and watch semantics), [`user-stories-first-time-and-boards.md`](./user-stories-first-time-and-boards.md) (Concourse Web UI).

---

## 1. Problem, Goals, and Core Invariants

Flapboard coordinates cross-workspace internal tickets cleanly, while external GitHub Issues and Pull Requests remain separate on GitHub. This design brings external Issues and PRs into opted-in Flapboard projects under four invariants:

1. **GitHub-sourced tickets only:** Sync applies exclusively to tickets with `external_ref.adapter == "github"`. Local Flapboard tickets never publish to GitHub.
2. **Host-side credentials only:** Sync runs inside the host daemon using existing host `gh` CLI authentication. Jailed workspace agents never receive GitHub write tokens for Flapboard sync.
3. **Internal-by-default visibility:** Comments on GitHub-sourced tickets default to `visibility: internal` and stay off GitHub unless explicitly marked public.
4. **Human approval gate for outbound posts (Phase 2):** Agent-authored public replies enter an outbox with `external_state: pending_approval` and publish to GitHub only after a human approves them in the host Web UI.

### Non-Goals

- Syncing non-GitHub trackers (Forgejo, Jira) in Phase 1.
- Publishing outbound comments, reviews, or status changes to GitHub in Phase 1 (deferred to Phases 2 and 3).

---

## 2. Data Model and Configuration

*(From operator request, refined as designer decision — owner may overturn.)*

### 2.1 Per-Project Opt-In Configuration

`model.Project` (`internal/model/model.go`) gains an optional `Sync *ProjectSyncConfig` field (`yaml:"sync,omitempty" json:"sync,omitempty"`), containing `GitHub *GitHubSyncConfig` with:

- `Enabled bool` (`yaml:"enabled,omitempty" json:"enabled,omitempty"`)
- `Repo string` (`yaml:"repo,omitempty" json:"repo,omitempty"` — defaults to `project.repo` when empty)
- `Issues bool` (`yaml:"issues,omitempty" json:"issues,omitempty"`)
- `PullRequests bool` (`yaml:"pull_requests,omitempty" json:"pull_requests,omitempty"`)
- `PollInterval string` (`yaml:"poll_interval,omitempty" json:"poll_interval,omitempty"` — Go duration string, default `"60s"`)
- `RequireHumanApproval *bool` (`yaml:"require_human_approval,omitempty" json:"require_human_approval,omitempty"` — defaults to `true` when omitted)

In `<store>/<project>/project.yaml`:

```yaml
sync:
  github:
    enabled: true
    repo: mschulkind-oss/flapboard
    issues: true
    pull_requests: true
    poll_interval: 60s
    require_human_approval: true
```

**Rejected alternatives:**

- *Auto-enabling GitHub sync for any project that sets `project.repo`:* rejected because `project.repo` is already used as searchable metadata and link context for projects that do not want external GitHub traffic imported.
- *Configuring GitHub sync only in host `config.yaml`:* rejected because project configuration canonically lives in `<store>/<project>/project.yaml` alongside `kinds`, `repo`, and `topics`, keeping project sync settings portable with the store.

### 2.2 `ExternalRef` and `Comment` Visibility Fields

- `model.ExternalRef` (`internal/model/model.go`) already carries `Adapter`, `Key`, `URL`, `ETag`, and `SyncedAt`. Phase 1 adds `Kind string` (`yaml:"kind,omitempty" json:"kind,omitempty"`) with values `"issue"` or `"pr"`.
- `model.Comment` (`internal/model/model.go`) adds five optional fields:
  - `Visibility string` (`yaml:"visibility,omitempty" json:"visibility,omitempty"` — `"internal"` when empty, or `"public"`)
  - `ExternalState string` (`yaml:"external_state,omitempty" json:"external_state,omitempty"` — `""`, `"pending_approval"`, `"published"`, `"rejected"`, or `"failed"`)
  - `ExternalID string` (`yaml:"external_id,omitempty" json:"external_id,omitempty"` — GitHub comment ID)
  - `ExternalURL string` (`yaml:"external_url,omitempty" json:"external_url,omitempty"` — GitHub comment permalink)
  - `ApprovedBy string` (`yaml:"approved_by,omitempty" json:"approved_by,omitempty"` — human actor who approved publication)

A helper `Comment.EffectiveVisibility()` returns `"internal"` when `Visibility` is empty so existing on-disk comments remain valid and older binaries can still read canonical files cleanly.

**Rejected alternatives:**

- *Defaulting comments on GitHub tickets to `visibility: public`:* rejected because a single unguarded agent reply would leak internal triage or security notes to a public repository.
- *Tracking comment visibility and external IDs only in SQLite:* rejected because SQLite is ephemeral ([`founding.md`](./founding.md)); rebuilding via `flapboard reindex` would lose visibility and deduplication state.

### 2.3 Automatic `kind: pr` Permission

When a project enables GitHub PR sync (`p.Sync != nil && p.Sync.GitHub != nil && p.Sync.GitHub.Enabled && p.Sync.GitHub.PullRequests`), `(*Hub).allowedKindsFor` (`internal/hub/hub.go`) appends `"pr"` to the project's allowed kinds if not already present.

**Rejected alternatives:**

- *Adding `"pr"` to `model.DefaultKinds` globally:* rejected because local projects without GitHub PR sync should keep the existing six default kinds (`bug`, `feature`, `idea`, `question`, `task`, `discussion`).
- *Requiring operators to manually add `pr` to `kinds:` in `project.yaml`:* rejected because enabling `pull_requests: true` already declares intent to sync PRs, and forgetting the second edit would cause every inbound PR to fail validation.

### 2.4 Canonical Markdown Persistence

`marshalCommentMarkdown` and `readCommentMarkdown` (`internal/store/store.go`) serialize and parse the five new `model.Comment` fields in YAML frontmatter using `omitempty` so ordinary internal comments omit empty external fields. `MarkdownStore` persists `Project.Sync` in `project.yaml` and `ExternalRef.Kind` in `ticket.md` through the existing atomic temp-file-and-rename write path.

**Rejected alternatives:**

- *Always writing `visibility: internal` and empty `external_*` keys into every comment file:* rejected because it creates noisy diffs across all non-GitHub tickets and increases file churn during rewrites.
- *Storing synced external comments in a separate `external_comments/` directory:* rejected because external and internal comments participate in the same chronological and branching discussion thread (`parent_id`) and SQLite FTS5 full-text search index.

### 2.5 Ephemeral SQLite Schema Bump

`(*Index).initSchema` (`internal/index/index.go`) adds `visibility`, `external_state`, `external_id`, `external_url`, and `approved_by` columns to the `comments` table (with `visibility TEXT NOT NULL DEFAULT 'internal'`), adds `sync_json TEXT NOT NULL DEFAULT '{}'` to `projects`, and bumps `targetSchemaVersion` from `"11"` to `"12"`. Because `initSchema` drops and recreates tables whenever `curVersion != targetSchemaVersion`, opening an existing `flapboard.db` at version 11 automatically recreates the schema and triggers a clean reindex from canonical Markdown.

**Rejected alternatives:**

- *Running incremental `ALTER TABLE` SQL migrations instead of bumping `targetSchemaVersion`:* rejected because `flapboard.db` is strictly ephemeral ([`founding.md`](./founding.md)); maintaining permanent migration chains adds failure modes and dead code for rebuildable index state.
- *Packing comment visibility and external sync fields into an untyped JSON blob column without bumping `targetSchemaVersion`:* rejected because explicit columns allow direct SQL filtering and `external_id` deduplication lookups, and bumping `targetSchemaVersion` prevents silent schema skew across binary versions.

---

## 3. Inbound Poller Architecture

*(From operator request, refined as designer decision — owner may overturn.)*

### 3.1 Injectable `gh` Runner

Package `internal/sync/github` defines a `Syncer` backed by an injectable `Runner` interface (defaulting to `exec.CommandContext(ctx, "gh", ...)`) so unit tests run completely offline without invoking a live `gh` binary or network.

**Rejected alternatives:**

- *Calling the GitHub REST/GraphQL API directly with `net/http` and a separate token in Flapboard config:* rejected because it duplicates GitHub credential storage and rotation instead of reusing the host's authenticated `gh` CLI session.
- *Calling `exec.CommandContext(ctx, "gh", ...)` directly without a `Runner` interface:* rejected because unit tests would require fake `PATH` executables or live network access instead of deterministic in-process mocks.
- *Accepting inbound GitHub webhooks in `flapboard serve`:* rejected because webhooks require exposing the loopback host daemon to the public internet or maintaining an external tunnel, whereas outbound polling works behind NAT with no inbound surface.

### 3.2 Poller Lifecycle, ETag Caching, and Concurrency

`cmdServe` (`internal/cli/cli.go`) starts the background poller goroutine only in read-write mode and skips it under `--read-only`. The host daemon is the sole inbound sync writer; every ticket or comment mutation goes through `Hub` and `MarkdownStore` atomic writes before updating SQLite and publishing events. On each cycle, the poller:

- Reloads opted-in projects so newly configured `project.yaml` files take effect without restarting the daemon. Projects with both `sync.github.repo` and `project.repo` empty, with invalid or non-positive `poll_interval`, or with both `issues` and `pull_requests` disabled are logged and skipped without interrupting other projects.
- Sends conditional `gh api` requests using `If-None-Match` with the last cached HTTP `ETag` per endpoint so `304 Not Modified` responses consume zero GitHub rate-limit quota.
- Serializes poll runs per project (no overlapping cycles for the same project), honors context cancellation on shutdown, and on `gh api` errors logs the failure, keeps the cached `ETag`, and retries on the next `poll_interval` tick (default `60s`).

**Rejected alternatives:**

- *Polling without `If-None-Match` / `ETag` conditional requests:* rejected because unconditional minute-interval polling burns GitHub API rate-limit quota and repeatedly downloads unchanged Issue and PR payloads.
- *Spawning an independent uncoordinated goroutine per poll tick:* rejected because a slow `gh api` call could overlap the next tick and race on ticket or comment creation.

### 3.3 Inbound Issue, PR, and Comment Mapping

| GitHub Object | Flapboard `kind` | `external_ref` & `context` Metadata |
|---|---|---|
| GitHub Issue (`#42`) | Mapped from labels (`bug`, `feature`, `question`; default `discussion`) | `external_ref`: `adapter: "github"`, `key: "owner/repo#42"`, `url`, `kind: "issue"`; `context`: author login, labels |
| GitHub Pull Request (`#43`) | `pr` | `external_ref`: `adapter: "github"`, `key: "owner/repo#43"`, `url`, `kind: "pr"`; `context`: `pr_head`, `pr_base`, `pr_draft`, `ci_status`, `review_decision` |

- **Ticket matching:** Inbound Issues and PRs match existing tickets in the project by `external_ref.adapter == "github"` and `external_ref.key == "owner/repo#<number>"`. New items file a ticket via the hub; existing items update `external_ref` and `context` fields without overwriting internal notes.
- **Comment deduplication:** New external comments are written into canonical Markdown with `visibility: public`, `external_state: published`, `external_id`, and `external_url`. Before adding a comment, the poller checks existing comments on the ticket by `external_id` so repeated polls are idempotent.

**Rejected alternatives:**

- *Deduplicating external comments by body text and timestamp:* rejected because edited comments or identical short replies (such as "LGTM") produce false matches or duplicates, whereas GitHub's `external_id` is stable and unique.
- *Overwriting the ticket body and status unconditionally on every poll:* rejected because local triage state (`in_progress`, `triaged`, internal labels) would be clobbered before Phase 3 bidirectional state sync is designed.

---

## 4. Safety and UX Guardrails

*(From operator request, refined as designer decision — owner may overturn.)*

- **CLI (`cmdShow` in `internal/cli/cli.go`):**
  - Displays an `[EXTERNAL: github <key>]` banner on tickets with `external_ref.adapter == "github"`.
  - Prefixes comments on external tickets with `[INTERNAL]` or `[PUBLIC]` (and publication state when present, such as `[PUBLIC · PUBLISHED]` or `[PUBLIC · PENDING APPROVAL]`).
- **Web UI (`internal/web/templates/board.html` and `internal/web/templates/ticket.html`):**
  - Renders a GitHub Issue or PR badge (e.g., `GITHUB #42` / `GITHUB PR #43`) on board rows and ticket headers.
  - Styles internal notes with a warm amber tint and explicit "Internal note" label (Zendesk-style), visually distinct from crisp-bordered public comments.

**Rejected alternatives:**

- *Differentiating internal and public comments in the CLI and Web UI by color alone:* rejected because piped CLI output, logs, and color-vision-deficient readers lose the distinction without explicit `[INTERNAL]` / `[PUBLIC]` text prefixes and badges.
- *Hiding internal comments from the default `flapboard show` view:* rejected because agents rely on `flapboard show` to read prior internal triage notes before deciding next actions.

---

## 5. Phase 2: Outbound `--public` Comment Outbox, Approval Gate, and `gh` Publishing

*(From operator request, refined as designer decision — owner may overturn.)*

Phase 2 enables agents and operators to draft outbound replies on GitHub-sourced tickets while preserving the core safety invariant: local tickets never publish externally, comments default to `internal`, and public replies require explicit human approval in the host Web UI before `gh` writes to GitHub.

### 5.1 CLI and API `--public` Visibility Guardrails

- **HTTP API (`POST /v1/tickets/{id}/comments`):**
  - Accepts an optional `visibility` JSON field (`"internal"` or `"public"`). Omitting `visibility` or passing `""` always resolves to `"internal"` so older CLI binaries remain backwards-compatible.
  - Any value other than `""`, `"internal"`, or `"public"` returns HTTP `400 Bad Request`.
  - When `visibility == "public"` on any ticket where `external_ref.adapter != "github"` (local tickets or non-GitHub external refs), the hub rejects the write with HTTP `400 Bad Request` before touching disk.
  - When `visibility == "public"` on a GitHub-sourced ticket (`external_ref.adapter == "github"`):
    - If the project's `sync.github.require_human_approval` is `true` (the default when omitted or when `sync.github` is unset), the hub persists the comment in canonical Markdown with `visibility: public` and `external_state: pending_approval`, updates SQLite + FTS5, emits a `comment.created` event, and returns HTTP `201 Created`.
    - If `sync.github.require_human_approval` is explicitly `false` and the hub has a configured GitHub publisher, the hub persists the comment as `pending_approval` first and immediately invokes the publisher; on success it transitions the comment to `external_state: published` (recording `external_id` and `external_url`), and on publisher failure it transitions the comment to `external_state: failed` and returns an error so the draft is preserved in the outbox rather than lost.
- **CLI (`flapboard comment`):**
  - Adds a `--public` boolean flag. When omitted, `visibility` is not sent (server defaults to `"internal"`). When passed, the CLI sends `"visibility": "public"`.
  - On non-`--json` output, when the created comment returns `external_state == "pending_approval"`, the CLI prints an explicit notice stating that the comment is queued for human approval in the Flapboard Web UI (`/outbox`).

**Rejected alternatives:**

- *Allowing `--public` on local tickets as a no-op or warning:* rejected because silently accepting `--public` on a non-GitHub ticket hides caller mistakes and blurs the boundary between local-only and externally synced work.
- *Publishing directly from the CLI process using a workspace `gh` binary:* rejected because jailed workspaces do not hold GitHub write credentials ([§1](#1-problem-goals-and-core-invariants)); all outbound GitHub writes must execute in the host daemon.

### 5.2 Host `gh` Publisher and Deduplication

Package `internal/sync/github` adds an outbound `PublishComment` method (and a narrow `CommentPublisher` interface consumed by `Hub` / `Server`) backed by the same injectable `Runner` interface used by the inbound poller ([§3.1](#31-injectable-gh-runner)):

- **Target parsing:** Parses `external_ref.key` (`"owner/repo#<number>"`) and validates `owner/repo` and positive integer `<number>` before invoking `gh`. Rejects empty or whitespace-only comment bodies.
- **Command dispatch:**
  - For `external_ref.kind == "pr"`: invokes `gh pr comment <number> --repo <owner/repo> --body <body>`.
  - For `external_ref.kind == "issue"` (or empty fallback): invokes `gh issue comment <number> --repo <owner/repo> --body <body>`.
- **Result extraction:** Captures the comment permalink printed by `gh` on stdout as `external_url` (trimmed). Extracts the numeric comment ID from the `#issuecomment-<id>` URL fragment as `external_id` so the next inbound poll cycle ([§3.3](#33-inbound-issue-pr-and-comment-mapping)) deduplicates the published comment by `external_id` without creating a duplicate local comment.
- **No automatic retries:** Because `gh issue/pr comment` is not idempotent, a failed publish is never retried automatically; it transitions to `external_state: failed` so a human can inspect and explicitly retry or convert to internal.

**Rejected alternatives:**

- *Automatically retrying failed `gh` publish calls with backoff:* rejected because a timeout after GitHub accepts the POST would post duplicate public comments on an external issue or PR.
- *Calling a second `gh api` lookup to fetch `external_id` after `gh issue/pr comment`:* rejected because `gh issue/pr comment` already returns the `#issuecomment-<id>` permalink on stdout, avoiding a second network round-trip and extra mock surface.

### 5.3 Outbox State Machine, Concurrency, and Failure Paths

Every outbound public comment follows a strict state machine persisted in canonical Markdown before updating SQLite and publishing SSE events:

| State (`visibility` / `external_state`) | Allowed Transitions | Trigger |
| :--- | :--- | :--- |
| `public` / `pending_approval` | `public` / `published`; `public` / `failed`; `internal` / `rejected` | Human clicks Approve/Edit & Post, publish fails, or human clicks Reject |
| `public` / `failed` | `public` / `published`; `internal` / `rejected` | Human retries Approve/Edit & Post or converts to internal via Reject |
| `public` / `published` | Terminal (no further outbox transitions) | Published to GitHub with `external_id`, `external_url`, `approved_by` |
| `internal` / `rejected` | Terminal (remains a normal internal comment) | Preserves full body as internal note; never published to GitHub |

- **One-writer and concurrency guard:** `Hub` maintains an in-flight lock keyed by `<ticketID>/<commentID>` during outbound approval. If a second approve or reject request arrives for the same comment while a `gh` publish is in flight, it fails immediately with `409 Conflict` rather than risking a double-post. Approving or rejecting a comment that is already `published`, `rejected`, or `internal` also returns `409 Conflict`.
- **Approve & Post / Edit & Post ordering:**
  1. Validate the ticket is GitHub-sourced, the comment is in `pending_approval` (or `failed`), and acquire the per-comment in-flight lock.
  2. If an edited `body` is provided, validate it is non-empty and within `model.MaxBodyBytes`.
  3. Execute the host `gh` publisher with a bounded timeout (default `30s`).
  4. On `gh` error: atomically write the comment (retaining any edited body) with `external_state: failed` to canonical Markdown, update SQLite + FTS5, emit an event, release the lock, and return an error (`502 Bad Gateway` or redirect with error feedback).
  5. On `gh` success: atomically write the final `body`, `visibility: public`, `external_state: published`, `external_id`, `external_url`, and `approved_by` (from `X-Actor` when present, defaulting to `"human"` for direct loopback Web UI approvals) to canonical Markdown, update SQLite + FTS5 via `UpdateCommentAndEvent`, emit a `comment.published` event, and release the lock.
- **Reject (Convert to Internal) ordering:** Atomically rewrites the comment in canonical Markdown to `visibility: internal`, `external_state: rejected` (preserving the full body so no agent drafting work is lost), updates SQLite + FTS5 via `UpdateCommentAndEvent`, and emits a `comment.rejected` event.

**Rejected alternatives:**

- *Deleting the comment file on Reject:* rejected because agent drafts often contain useful triage context; converting to `visibility: internal` with `external_state: rejected` preserves the work safely inside Flapboard.
- *Updating canonical Markdown to `published` before calling `gh`:* rejected because a `gh` failure would leave canonical Markdown falsely claiming the comment is live on GitHub.

### 5.4 Web UI Outbox and `--read-only` Enforcement

All Web UI outbox routes are registered inside the existing `!s.opts.DisableWebUI` guard (which disables the Web UI on non-loopback binds unless `--dev` or `--read-only`):

- **`GET /outbox` (`internal/web/templates/outbox.html`):** Lists all comments with `visibility == "public"` and `external_state` in `("pending_approval", "failed")`, ordered oldest-first (FIFO). Each card shows:
  - Ticket display ID (linking to `/tickets/{id}`), project, and target GitHub `owner/repo#<number>` (with Issue/PR badge and external link).
  - Comment author, relative timestamp, current state badge (`PENDING APPROVAL` or `FAILED`), and rendered Markdown preview.
  - Three form actions:
    - **Approve & Post** → `POST /ui/outbox/{ticket}/{cid}/approve`
    - **Edit & Post** → inline/expandable textarea prefilled with raw Markdown `body`, submitting to `POST /ui/outbox/{ticket}/{cid}/approve`
    - **Reject (Convert to Internal)** → `POST /ui/outbox/{ticket}/{cid}/reject`
- **Board and ticket visibility:**
  - `GET /` (`board.html`) displays a prominent **Pending External Outbox** banner/nav badge showing the pending count and linking to `/outbox` whenever at least one comment awaits approval.
  - `GET /tickets/{id}` (`ticket.html`) renders an inline Pending External Outbox action bar on any `pending_approval` (or `failed`) comment on that ticket, offering the same Approve & Post, Edit & Post, and Reject forms.
- **Post-action redirects:** Successful `POST /ui/outbox/{ticket}/{cid}/approve` and `POST /ui/outbox/{ticket}/{cid}/reject` redirect (`303 See Other`) back to `/outbox` (or a safe relative `redirect` form field such as `/tickets/{id}` when submitted from the ticket page).
- **`--read-only` enforcement:**
  - `readOnlyMiddleware` refuses all non-GET/HEAD/OPTIONS requests (including both `/ui/outbox/...` POST routes) with HTTP `403 Forbidden` (`read_only`).
  - Templates receive `ReadOnly` from `Server` and render Approve & Post, Edit & Post, and Reject controls with `disabled` attributes and a clear read-only notice so operators never mistake a read-only preview for an active publishing console.

**Rejected alternatives:**

- *Exposing approval only on `/tickets/{id}` with no central `/outbox` queue:* rejected because operators triaging multiple GitHub repositories need one consolidated queue to clear pending outbound replies without opening each ticket individually.
- *Hiding the outbox completely under `--read-only`:* rejected because read-only previews should still let operators inspect pending drafts while clearly disabling mutating actions.

---

## 6. Phased Rollout

1. **Phase 1 (Built — `f57a80f`, `187ab4e`, `08a7edf`) — Inbound Sync and Internal Triage:** Implements [§2](#2-data-model-and-configuration)–[§4](#4-safety-and-ux-guardrails) with offline unit tests covering config parsing, store/index round-trip, mocked `gh` inbound Issue and PR sync, and comment deduplication.
2. **Phase 2 (Next — this design update, planned in [`github-sync-plan.md`](./github-sync-plan.md)) — Outbox and Human-in-the-Loop Publishing:** Implements [§5](#5-phase-2-outbound---public-comment-outbox-approval-gate-and-gh-publishing): `flapboard comment --public` drafting (rejected on non-GitHub tickets), Web UI Outbox approval queue (`Approve & Post`, `Edit & Post`, `Reject` disabled under `--read-only`), and host-side `gh` publishing with `external_id`/`external_url`/`approved_by` persistence and unit tests. Done looks like `flapboard comment <gh-ticket> --public` queuing a `pending_approval` comment (and erroring on local tickets), `/outbox` and `/tickets/{id}` displaying the pending draft with Approve/Edit/Reject controls disabled under `--read-only`, and approving invoking the injectable `gh` runner and recording `published` metadata in canonical Markdown.
3. **Phase 3 (Future) — PR Review Actions and State Sync:** Optional human-approved label, close/reopen, and PR review submission (`APPROVE` / `REQUEST_CHANGES`).

**Rejected alternatives:**

- *Shipping inbound sync and outbound `gh` publishing together in a single release:* rejected because inbound sync delivers immediate triage value with zero write risk to GitHub, while the Web UI approval outbox warrants dedicated review and testing in Phase 2.

---

## 7. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D-GS1 | Configure GitHub sync opt-in per project under `sync.github` in `project.yaml` (`enabled`, `repo`, `issues`, `pull_requests`, `poll_interval`, `require_human_approval`); rejected auto-enabling from `project.repo` and rejected host-only `config.yaml` placement. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§2.1](#21-per-project-opt-in-configuration) | Yes |
| D-GS2 | Extend `model.ExternalRef` with `Kind` (`issue` \| `pr`, alongside existing `URL`) and `model.Comment` with `Visibility` (default `"internal"`), `ExternalState`, `ExternalID`, `ExternalURL`, and `ApprovedBy`; rejected defaulting to public visibility and rejected SQLite-only storage. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§2.2](#22-externalref-and-comment-visibility-fields) | Yes |
| D-GS3 | Automatically permit `kind: pr` in `(*Hub).allowedKindsFor` when GitHub PR sync is enabled for a project; rejected adding `"pr"` to global `model.DefaultKinds` and rejected requiring manual `kinds:` edits. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§2.3](#23-automatic-kind-pr-permission) | Yes |
| D-GS4 | Persist new comment fields in canonical Markdown frontmatter with `omitempty` via `marshalCommentMarkdown` / `readCommentMarkdown`; rejected emitting empty keys on local comments and rejected a separate `external_comments/` directory. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§2.4](#24-canonical-markdown-persistence) | Yes |
| D-GS5 | Add explicit comment visibility/external columns and `projects.sync_json` in `(*Index).initSchema` and bump `targetSchemaVersion` from `"11"` to `"12"` for clean ephemeral rebuild; rejected incremental `ALTER TABLE` migrations and rejected untyped JSON blobs without a version bump. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§2.5](#25-ephemeral-sqlite-schema-bump) | Yes |
| D-GS6 | Implement `internal/sync/github.Syncer` over an injectable `Runner` interface defaulting to `exec.CommandContext(ctx, "gh", ...)`; rejected direct GitHub HTTP token management, rejected unmocked `exec.CommandContext` calls, and rejected inbound webhooks. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§3.1](#31-injectable-gh-runner) | Yes |
| D-GS7 | Wire the poller loop into `cmdServe` (skipped under `--read-only`) with `If-None-Match` / `ETag` caching, serialized per-project cycles, and log-and-retry error handling; rejected unconditional polling and rejected overlapping per-project poll goroutines. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§3.2](#32-poller-lifecycle-etag-caching-and-concurrency) | Yes |
| D-GS8 | Match inbound Issues/PRs by `external_ref.adapter` + `external_ref.key`, map PR metadata into ticket `Context`, and deduplicate external comments by `external_id`; rejected body/timestamp deduplication and rejected overwriting local triage status on poll. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§3.3](#33-inbound-issue-pr-and-comment-mapping) | Yes |
| D-GS9 | Display `[EXTERNAL: github <key>]` banners and `[INTERNAL]`/`[PUBLIC]` prefixes in `cmdShow`, plus GitHub badges and Zendesk-style tinted internal notes in `board.html` and `ticket.html`; rejected color-only cues and rejected hiding internal notes from `show`. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§4](#4-safety-and-ux-guardrails) | Yes |
| D-GS10 | Ship inbound sync and guardrails in Phase 1 ahead of Phase 2 outbox publishing and Phase 3 PR review/state sync; rejected bundling outbound GitHub writes into Phase 1. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§6](#6-phased-rollout) | Partial (Phase 1) |
| D-GS11 | Add `--public` to `flapboard comment` and `visibility` (`internal` \| `public`, default `internal`) to `POST /v1/tickets/{id}/comments`, rejecting `visibility == "public"` with HTTP 400 on tickets where `external_ref.adapter != "github"` and queuing `external_state: pending_approval` when `require_human_approval` is true; rejected no-op `--public` on local tickets and rejected CLI-side `gh` publishing. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§5.1](#51-cli-and-api---public-visibility-guardrails) | No |
| D-GS12 | Publish approved comments via the host's injectable `github.Runner` using `gh issue comment` / `gh pr comment`, parsing `external_url` and `#issuecomment-<id>` as `external_id` with zero automatic retries; rejected automatic retries and rejected a second `gh api` lookup. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§5.2](#52-host-gh-publisher-and-deduplication) | No |
| D-GS13 | Guard outbound comment approval with a per-comment in-flight lock (`409 Conflict` on concurrent or already-settled actions), write `published` or `failed` to canonical Markdown only after `gh` returns, and convert rejected drafts to `visibility: internal`, `external_state: rejected` without deleting content; rejected deleting drafts on reject and rejected marking `published` before `gh` succeeds. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§5.3](#53-outbox-state-machine-concurrency-and-failure-paths) | No |
| D-GS14 | Serve `GET /outbox` plus pending outbox banners/inline panels on `/` and `/tickets/{id}` with `POST /ui/outbox/{ticket}/{cid}/approve` (optional edited `body`) and `POST /ui/outbox/{ticket}/{cid}/reject`, enforcing `403` and disabled UI controls under `--read-only`; rejected ticket-only approval with no central queue and rejected hiding the outbox completely in `--read-only` mode. *(From operator request, refined as designer decision — owner may overturn)* | 2026-12-10 | [§5.4](#54-web-ui-outbox-and---read-only-enforcement) | No |

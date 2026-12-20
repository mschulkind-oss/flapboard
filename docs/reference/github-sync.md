---
status: accepted
stage: CURRENT
verified: 2026-12-13
verified_commit: c5eddaf
covers:
  - internal/model/model.go
  - internal/config/config.go
  - internal/sync/github/
  - internal/hub/
  - internal/policy/
  - internal/server/
  - internal/web/
  - internal/cli/
tags:
  - github
  - sync
  - outbox
  - policy
---

# GitHub Issue and PR Sync and Outbox Publishing

This document describes Flapboard's shipped GitHub synchronization, org-wide repository discovery, Gate 1 author-trust admission, and human-gated `/outbox` publishing as implemented at `c5eddaf`.

**Reads with:** [`github-pr-lifecycle.md`](./github-pr-lifecycle.md) (PR directions, allowlisted PR discovery, inline review sync, `head_sha` pinning, and structured `/outbox` PR actions), [`sidings-upstream-github-feedback/README.md`](./sidings-upstream-github-feedback/README.md) (quiet per-ticket Siding GitHub filing, per-siding opt-in, and self-feedback).

## Architecture Overview

GitHub sync connects Flapboard projects to GitHub repositories through `internal/sync/github` (`Syncer`, `Publisher`, `Runner`), `internal/hub`, and `internal/policy`:

- **Canonical storage:** Linked tickets carry `external_ref` (`ExternalRef` in `internal/model`: `adapter`, `kind` `"issue"` or `"pr"`, `key` `"owner/repo#number"`, `url`, `etag`, `state`, `synced_at`, plus PR-specific `head_sha`, `ci_sha`, and `direction` documented in [`github-pr-lifecycle.md`](./github-pr-lifecycle.md)).
- **Actor representation:** Synced GitHub authors are stored as `github:<login>` in `ticket.reporter` and `comment.author`.
- **Single-writer loop:** Polling and discovery run inside `flapboard serve` via `gh` CLI (`Runner` seam in `internal/sync/github`) unless `--read-only` is passed.
- **ETag caching:** `Syncer` sends `If-None-Match` on issue/PR and comment polls and treats HTTP `304 Not Modified` as a no-op without burning primary GitHub rate limits. See [Rate-limit budget](#rate-limit-budget) for how the poller stays under the hourly quota with no configuration.

## Rate-limit budget

GitHub allows an authenticated user 5,000 core requests per hour (Search has its own, much smaller quota). The quota is shared by everything that user does: the poller, their own `gh`, other agents, CI watchers. The poller stays far under it with no configuration:

- **Live quota, never guessed.** `Governor` (`internal/sync/github/budget.go`) reads `x-ratelimit-limit`, `-remaining`, `-reset` and `-resource` from every response, per resource (`core`, `search`).
- **Pause until reset.** HTTP 429, or 403 with `Retry-After` or `x-ratelimit-remaining: 0`, pauses all requests for that resource until the reset time (at most 65 minutes) without touching the network. An error message that says "rate limit exceeded" with no headers pauses for 5 minutes. (Before this, the hourly limit's 403 carried no `Retry-After`, was treated as an ordinary error, and was retried every poll interval for hours.)
- **Reserve for other users.** "Paid" requests (anything without `If-None-Match`) stop when less than 20% of the limit remains. Conditional requests, which cost nothing when GitHub answers 304, continue until fewer than 25 remain.
- **Pay only for change.** The issues and pulls listings are sorted by `updated_at` and use ETags, so a 304 proves nothing changed. The comment endpoints (their `since=` watermark makes ETags useless) are fetched only when a listing changed, plus a 30-minute sweep. A PR whose `updated_at` is unchanged costs no calls. Open-PR CI and review rechecks are throttled (2 minutes while CI runs, 30 minutes once it settles) and use conditional requests with the cached body.
- **Idle repos slow down.** Each quiet cycle adds one poll interval, up to 5 minutes; any activity resets to the configured interval (`adaptiveInterval`).
- **Cached status probe.** The web UI's `gh --version` and `gh auth status` probe is cached for 5 minutes once `gh` is installed and authenticated (a missing or unauthenticated `gh` is re-probed on every load so a fix shows at once), because `gh auth status` itself calls the API.
- **Logged.** Each pause writes one `PAUSED <resource> until <time>` line with the HTTP status, whether the length came from headers or was guessed, remaining/limit/reset, and the start of GitHub's response; the end writes one `RESUMED` line; and every 5 minutes a `budget:` line gives requests in the last hour, quota left, and idle-repo count. A limit GitHub describes without a reset time pauses for a guessed 5 minutes, doubling on each repeat up to 65 minutes, and resets after any success.
- **Visible.** `flapboard github status` and `GET /v1/github/status` report `rate_limit` (remaining, limit, reset time, paid and free requests in the last hour, and any pause with its reason).

Capacity check (`TestFiftyRepoOrgStaysFarUnderTheHourlyQuota`): 50 repos with three open PRs each spend about 700 paid requests once at start-up, then about 200 paid requests (4% of the quota) plus about 2,100 free conditional requests per hour.

## Inbound Polling and Org-Wide Discovery

### Per-Project Sync (`sync.github`)

Each adopted project (`project.yaml`) can declare `sync.github`:
- `repo`: `"owner/repo"` (or derived from `project.yaml` `repo` field).
- `poll_interval`: Go duration string (defaults to `DefaultGitHubPollInterval`, `60s`).
- `issues` / `pull_requests`: booleans controlling whether issues and PRs are synced.
- `releases`: boolean, default `false`. When `true`, the poller lists the repository's published releases and tags and records a `release.published` or `tag.created` event for each marker it has not seen before (see the Release and Tag Markers section below). A project can enable `releases` alone; with `issues`, `pull_requests`, and `releases` all false the config is rejected.
- `labels`: optional label filter.
- `trusted_authors`: optional per-project GitHub login allowlist for Gate 1 auto-admission (`policy.trusted_authors` at hub level also applies).

### Org-Wide Auto-Discovery (`github_sync.orgs`)

Hub config (`config.yaml`) supports `GitHubOrgSyncConfig` (`github_sync.orgs`), disabled when empty:
- Periodically discovers repositories in each enabled `GitHubOrgConfig` (`DefaultGitHubOrgDiscoveryInterval`, `15m`; `DefaultGitHubOrgPollInterval`, `60s`), skipping archived repos unless `include_archived: true`.
- Matches discovered repos to adopted projects by normalized `owner/repo`, or routes unmatched repos to `fallback_project` when configured.

### Release and Tag Markers (`sync.github.releases`)

With `releases: true`, each poll lists every page of `repos/{repo}/releases` and `repos/{repo}/tags` (`per_page=100`, conditional requests per page). The hub records:

- `tag.created` for each tag name not seen before, with `repository` set to `owner/repo` and `revision` from the tag's commit SHA.
- `release.published` for each published (non-draft) release not seen before, with `repository`, `tag`, `name`, `url`, and `prerelease`, and no `revision`. Releases are recorded oldest to newest.

Seen tags and release IDs are grow-only per project, so deleting a release or tag never re-announces an existing marker. A draft is announced once it is published. The first complete listing after the hub starts, after `releases` is turned on, or after the effective repository changes is silent and logs one `baseline` line: versions created while the hub was not polling are not announced. A listing that fails part way writes nothing and is retried in full on the next poll. Events are recorded through the same path as `POST /v1/release-events` with `source: "github"`.

## Gate 1 Admission and Provenance

External GitHub items enter with `provenance: "github"`, `trust: "untrusted"`, and `sensitivity: "public"` (or `"trusted"` when admitted via `policy.trusted_authors`):

- **Trusted authors:** If `github:<login>` matches hub `policy.trusted_authors` (or project `trusted_authors`), the ticket is admitted immediately.
- **Quarantine by default:** Other external items enter `lifecycle_state: "quarantined"`. Quarantined tickets are hidden from `watch --for` and `attention` until a human admits them in `/outbox` (`/ui/outbox/tickets/{id}/admit` or `/decline`).
- **Re-sync promotion:** Adding a login to `trusted_authors` promotes matching quarantined tickets on the next sync refresh.

## Outbound Public Replies and `/outbox`

Comments carry `Visibility` (`VisibilityInternal = "internal"` by default, or `VisibilityPublic = "public"`) and `ExternalState` (`pending_approval`, `published`, `rejected`, `failed`), plus `DraftEdits` audit history:

- **Internal by default:** `flapboard comment` and internal replies default to `visibility: "internal"` and never leave Flapboard.
- **Public draft queue:** Drafting a public reply (`flapboard comment <id> --public ...`) sets `visibility: "public"` and `external_state: "pending_approval"` without calling GitHub, and prints a notice pointing the human to `/outbox`.
- **Human-only approval:** Approving, editing-and-approving, or rejecting in `/outbox` (`/ui/outbox/{id}/{cid}/approve`, `/reject`) requires a human browser session (`human_auth` cookie or trusted Tailscale header). Agents cannot approve their own outbound GitHub writes. `/outbox` also gates structured SHA-pinned `PRAction` mutations (`/ui/outbox/pr-actions/{id}/approve`, `/reject`); see [`github-pr-lifecycle.md`](./github-pr-lifecycle.md).
- **Publish & optional close:** `Publisher.PublishComment` posts the approved body via `gh` and optionally closes the linked GitHub issue when requested (`close_on_publish` policy/opt-in), recording `external_id`, `external_url`, and `external_state: "published"`.

## Current Values

| Setting / Constant | Value | Where |
| :--- | :--- | :--- |
| `DefaultGitHubPollInterval` | `60s` | `internal/model` |
| `DefaultGitHubOrgDiscoveryInterval` | `15m` | `internal/config` |
| `DefaultGitHubOrgPollInterval` | `60s` (floor; idle repos back off to 5m) | `internal/config` |
| Default comment visibility | `"internal"` (`VisibilityInternal`) | `internal/model` |
| Outbox external states | `pending_approval`, `published`, `rejected`, `failed` | `internal/model` |

## Settled Design Decisions

| ID | Decision | Settled |
| :--- | :--- | :--- |
| <a id="D-GS1"></a>[D-GS1](#D-GS1) | Store external link metadata in `ticket.external_ref` (`adapter`, `kind`, `key`, `url`, `etag`, `state`, `synced_at`) | 2026-12-10 |
| <a id="D-GS2"></a>[D-GS2](#D-GS2) | Prefix synced GitHub authors as `github:<login>` | 2026-12-10 |
| <a id="D-GS3"></a>[D-GS3](#D-GS3) | Run GitHub polling inside `flapboard serve` unless `--read-only` is set | 2026-12-10 |
| <a id="D-GS4"></a>[D-GS4](#D-GS4) | Use `gh` CLI behind a `Runner` interface (`internal/sync/github`) for GitHub API calls | 2026-12-10 |
| <a id="D-GS5"></a>[D-GS5](#D-GS5) | Cache `ETag` per resource and skip updates on HTTP `304 Not Modified` | 2026-12-10 |
| <a id="D-GS6"></a>[D-GS6](#D-GS6) | Default `poll_interval` to `60s` | 2026-12-10 |
| <a id="D-GS7"></a>[D-GS7](#D-GS7) | Comments default to `visibility: internal`; outbound GitHub replies require `visibility: public` | 2026-12-10 |
| <a id="D-GS8"></a>[D-GS8](#D-GS8) | Drafted public replies enter `external_state: pending_approval` in `/outbox` | 2026-12-10 |
| <a id="D-GS9"></a>[D-GS9](#D-GS9) | Preserve edit history (`draft_edits`) on `/outbox` draft revisions | 2026-12-10 |
| <a id="D-GS10"></a>[D-GS10](#D-GS10) | Gate `/outbox` approvals behind human browser auth (`human_auth` / Tailscale) | 2026-12-10 |
| <a id="D-GS11"></a>[D-GS11](#D-GS11) | Support optional issue close alongside comment publish (`close_on_publish`) | 2026-12-10 |
| <a id="D-GS12"></a>[D-GS12](#D-GS12) | Record `external_id` and `external_url` on published comments for idempotency | 2026-12-10 |
| <a id="D-GS13"></a>[D-GS13](#D-GS13) | Surface `failed` publish state in `/outbox` for human retry without losing draft text | 2026-12-10 |
| <a id="D-GS14"></a>[D-GS14](#D-GS14) | Support org-wide repo discovery (`github_sync.orgs`) and `trusted_authors` auto-admission | 2026-12-11 |

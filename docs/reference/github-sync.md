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

## Architecture Overview

GitHub sync connects Flapboard projects to GitHub repositories through `internal/sync/github` (`Syncer`, `Publisher`, `Runner`), `internal/hub`, and `internal/policy`:

- **Canonical storage:** Linked tickets carry `external_ref` (`ExternalRef` in `internal/model`: `adapter`, `kind` `"issue"` or `"pr"`, `key` `"owner/repo#number"`, `url`, `etag`, `state`, `synced_at`).
- **Actor representation:** Synced GitHub authors are stored as `github:<login>` in `ticket.reporter` and `comment.author`.
- **Single-writer loop:** Polling and discovery run inside `flapboard serve` via `gh` CLI (`Runner` seam in `internal/sync/github`) unless `--read-only` is passed.
- **ETag caching:** `Syncer` sends `If-None-Match` on issue/PR and comment polls and treats HTTP `304 Not Modified` as a no-op without burning primary GitHub rate limits.

## Inbound Polling and Org-Wide Discovery

### Per-Project Sync (`sync.github`)

Each adopted project (`project.yaml`) can declare `sync.github`:
- `repo`: `"owner/repo"` (or derived from `project.yaml` `repo` field).
- `poll_interval`: Go duration string (defaults to `DefaultGitHubPollInterval`, `60s`).
- `issues` / `pull_requests`: booleans controlling whether issues and PRs are synced.
- `labels`: optional label filter.
- `trusted_authors`: optional per-project GitHub login allowlist for Gate 1 auto-admission (`policy.trusted_authors` at hub level also applies).

### Org-Wide Auto-Discovery (`github_sync.orgs`)

Hub config (`config.yaml`) supports `GitHubOrgSyncConfig` (`github_sync.orgs`), disabled when empty:
- Periodically discovers repositories in each enabled `GitHubOrgConfig` (`DefaultGitHubOrgDiscoveryInterval`, `15m`; `DefaultGitHubOrgPollInterval`, `60s`), skipping archived repos unless `include_archived: true`.
- Matches discovered repos to adopted projects by normalized `owner/repo`, or routes unmatched repos to `fallback_project` when configured.

## Gate 1 Admission and Provenance

External GitHub items enter with `provenance: "github"`, `trust: "untrusted"`, and `sensitivity: "public"` (or `"trusted"` when admitted via `policy.trusted_authors`):

- **Trusted authors:** If `github:<login>` matches hub `policy.trusted_authors` (or project `trusted_authors`), the ticket is admitted immediately.
- **Quarantine by default:** Other external items enter `lifecycle_state: "quarantined"`. Quarantined tickets are hidden from `watch --for` and `attention` until a human admits them in `/outbox` (`/ui/outbox/tickets/{id}/admit` or `/decline`).
- **Re-sync promotion:** Adding a login to `trusted_authors` promotes matching quarantined tickets on the next sync refresh.

## Outbound Public Replies and `/outbox`

Comments carry `Visibility` (`VisibilityInternal = "internal"` by default, or `VisibilityPublic = "public"`) and `ExternalState` (`pending_approval`, `published`, `rejected`, `failed`), plus `DraftEdits` audit history:

- **Internal by default:** `flapboard comment` and internal replies default to `visibility: "internal"` and never leave Flapboard.
- **Public draft queue:** Drafting a public reply (`flapboard comment <id> --public ...`) sets `visibility: "public"` and `external_state: "pending_approval"` without calling GitHub, and prints a notice pointing the human to `/outbox`.
- **Human-only approval:** Approving, editing-and-approving, or rejecting in `/outbox` (`/ui/outbox/{id}/{cid}/approve`, `/reject`) requires a human browser session (`human_auth` cookie or trusted Tailscale header). Agents cannot approve their own outbound GitHub writes.
- **Publish & optional close:** `Publisher.PublishComment` posts the approved body via `gh` and optionally closes the linked GitHub issue when requested (`close_on_publish` policy/opt-in), recording `external_id`, `external_url`, and `external_state: "published"`.

## Current Values

| Setting / Constant | Value | Where |
| :--- | :--- | :--- |
| `DefaultGitHubPollInterval` | `60s` | `internal/model` |
| `DefaultGitHubOrgDiscoveryInterval` | `15m` | `internal/config` |
| `DefaultGitHubOrgPollInterval` | `60s` | `internal/config` |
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

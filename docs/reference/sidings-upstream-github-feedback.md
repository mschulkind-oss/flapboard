---
status: accepted
stage: CURRENT
verified: 2026-12-13
verified_commit: c5eddaf
covers:
  - internal/config/config.go
  - internal/sync/github/github.go
  - internal/hub/hub.go
  - internal/server/
  - internal/web/
  - internal/cli/
tags:
  - sidings
  - github
  - upstream
  - feedback
---

# Sidings Upstream GitHub Creation and Self-Feedback

This document describes Flapboard's shipped opt-in upstream GitHub issue creation from Sidings tickets and the `/feedback` / `flapboard feedback` self-feedback flow as implemented at `c5eddaf`.

## Opt-In Configuration (`github_upstream`)

Upstream GitHub issue creation is controlled by `GitHubUpstreamConfig` (`github_upstream` in `config.yaml`):

- `enabled`: boolean, defaults to `false` (opt-in only; agents never auto-post to GitHub).
- `allow_self_feedback`: `*bool` (`EffectiveAllowSelfFeedback()` defaults to `true`), controlling whether `/feedback` and `/ui/feedback` accept one-click submissions to `mschulkind-oss/flapboard`.
- `EnableGitHubUpstream` in `internal/config` atomically sets `github_upstream.enabled: true` in `config.yaml` while preserving existing YAML comments and sibling fields such as `allow_self_feedback` (also exposed via `POST /ui/github/enable`).

## Readiness Probe (`GET /v1/github/status`)

`GET /v1/github/status` (and the shared Web UI readiness helper) evaluates the live `gh` CLI state without mutating config:

- Reports whether `gh` is installed, authenticated (`GHUser`), and whether `github_upstream.enabled` is `true`.
- When `github_upstream.enabled` is `false` or `gh` is unauthenticated, the Web UI (`/sidings`, `/tickets/{id}`, and `/feedback`) presents a Happy Path setup rung (one-click `POST /ui/github/enable` when `gh` is ready, or a `gh auth login` hint + `Re-check` button) alongside a pre-filled browser fallback link.

## Upstream Issue Creation from Sidings

- **Siding repo binding:** Each siding project can bind its target `owner/repo` via `project.yaml` or `POST /ui/sidings/{project}/repo`.
- **Human-gated creation:** `POST /v1/tickets/{id}/upstream` requires human browser auth (`human_auth` / Tailscale) and `github_upstream.enabled: true` (otherwise returns `ErrUpstreamDisabled`). It creates a GitHub issue on the siding's `owner/repo`, writes `ticket.external_ref` on the Flapboard ticket, and redirects back to the ticket detail page.
- **Zero-dead-end fallback:** `PrefilledIssueURL(repo, title, body)` in `internal/sync/github` builds a `https://github.com/<owner>/<repo>/issues/new` URL with pre-filled `title` and `body` query parameters whenever direct upstreaming is disabled or unavailable.

## Self-Feedback (`/feedback` and `flapboard feedback`)

- **Web UI (`/feedback`, `POST /ui/feedback`):** Linked from the board header (`Send Feedback`). When `github_upstream.enabled` and `allow_self_feedback` are `true`, submits a ticket into the `flapboard-feedback` siding and immediately upstreams it to `mschulkind-oss/flapboard` in one click. When disabled, offers the onboarding rung and `PrefilledIssueURL` browser fallback.
- **CLI (`flapboard feedback`):** Files feedback locally into `flapboard-feedback` (adopting the siding if needed) and prints both the `/feedback` Web UI URL and the `PrefilledIssueURL` fallback so agents and terminal users always have a working path.

## Current Values

| Setting / Constant | Value | Where |
| :--- | :--- | :--- |
| `github_upstream.enabled` default | `false` | `GitHubUpstreamConfig` (`internal/config`) |
| `github_upstream.allow_self_feedback` default | `true` | `EffectiveAllowSelfFeedback` (`internal/config`) |
| Self-feedback target repo | `mschulkind-oss/flapboard` | `internal/server`, `internal/cli` |
| Self-feedback siding slug | `flapboard-feedback` | `internal/server`, `internal/cli` |

## Settled Design Decisions

| ID | Decision | Settled |
| :--- | :--- | :--- |
| <a id="D-UF1"></a>[D-UF1](#D-UF1) | Gate upstream GitHub issue creation behind opt-in `github_upstream.enabled` (default `false`) and human browser auth | 2026-12-10 |
| <a id="D-UF2"></a>[D-UF2](#D-UF2) | Expose live `gh` + config readiness via `GET /v1/github/status` and one-click `POST /ui/github/enable` | 2026-12-10 |
| <a id="D-UF3"></a>[D-UF3](#D-UF3) | Provide `PrefilledIssueURL` zero-dead-end browser fallback whenever direct upstreaming is disabled or unauthenticated | 2026-12-10 |
| <a id="D-UF4"></a>[D-UF4](#D-UF4) | Bind siding `owner/repo` inline from `/sidings` and `/tickets/{id}` via `POST /ui/sidings/{project}/repo` | 2026-12-10 |
| <a id="D-UF5"></a>[D-UF5](#D-UF5) | Provide `/feedback` and `flapboard feedback` targeting `flapboard-feedback` -> `mschulkind-oss/flapboard` | 2026-12-10 |
| <a id="D-UF6"></a>[D-UF6](#D-UF6) | Allow disabling self-feedback submission via `github_upstream.allow_self_feedback: false` | 2026-12-10 |

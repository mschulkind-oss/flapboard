---
title: "Sidings GitHub Filing: Host Readiness and Opt-In"
status: accepted
stage: CURRENT
verified: 2026-12-17
verified_commit: e5562fd
covers:
  - internal/config/config.go
  - internal/sync/github/github.go
  - internal/server/server.go
  - internal/cli/cli.go
  - internal/web/templates/ticket.html
  - internal/web/templates/external.html
  - internal/web/templates/feedback.html
tags: [sidings, github, readiness, configuration]
summary: "How Flapboard observes host GitHub CLI readiness, caches it per server instance, and scopes direct filing opt-in by Siding."
---

# Sidings GitHub Filing: Host Readiness and Opt-In

**Status:** Verified 2026-12-17 against `e5562fd`.

Host readiness answers one operational question without changing state: can this hub use its installed `gh` identity for direct issue creation, and is that creation enabled for the requested Siding? `GitHubUpstreamConfig` owns the policy, `githubsync.ProbeStatus` observes the executable and authentication, and `Server` turns those inputs into one request- and UI-facing status.

## Configuration Model

`github_upstream` separates opt-in from the distinct policy for Flapboard self-feedback:

- `enabled` is the legacy global switch. It opts every Siding in and remains readable and writable by older binaries.
- `sidings` is the additive per-project switch. `IsSidingEnabled` trims and lowercases the requested slug, then compares normalized entries. Global opt-in wins when both forms are present.
- `allow_self_feedback` governs the dedicated Flapboard feedback destination, not generic Siding filing. Its effective default and the Web route's stricter use of global opt-in are described in [`self-feedback.md`](./self-feedback.md).

An empty per-siding list is not a host failure. It means the direct action remains unavailable for ordinary Sidings until the host operator opts one in; the browser filing path remains independent.

## Host CLI Control Surface

The host-facing commands deliberately mutate capability outside ticket pages:

- `flapboard github enable --siding <slug>` validates the project slug and appends it to `github_upstream.sidings` without changing global `enabled`.
- `flapboard github disable --siding <slug>` removes all matching normalized entries and removes the key when the list becomes empty.
- Bare `flapboard github enable` and `flapboard github disable` retain legacy global behavior and leave the `sidings` list and sibling keys alone.
- `flapboard github status` can inspect the local host or query a hub; without a remote query it evaluates legacy global readiness because it has no siding flag.

`EnableGitHubUpstream*` and `DisableGitHubUpstream*` are the sole config helpers. They preserve YAML comments and sibling settings, write a temporary file, and rename it atomically with owner-only permissions. The legacy `POST /ui/github/enable` bridge still invokes the global helper for the Sidings shelf and feedback page; ticket pages do not render that form.

## Readiness Probe

`GET /v1/github/status` is available to bearer clients or an authenticated Web session. A `?siding=<slug>` request lowercases the slug and applies project discovery scope before probing; a hidden or out-of-scope Siding is reported as absent rather than disclosed.

`githubsync.ProbeStatus` runs the host `gh` in two stages:

1. A version command establishes whether the executable is installed and produces an OS-specific installation hint on failure.
2. An auth-status command establishes authentication and extracts the active login when possible; failure produces the login repair hint.

The result is ready only when installation, authentication, and the applicable opt-in are all true. `read_only` is included in the response but is not part of the `gh` readiness equation. The ticket UI uses it separately to disable only direct creation.

`GitHubStatus` also carries the requested siding, discoverable opted-in sidings, and the shared poller's live rate-limit state. That diagnostic state is additive: a readiness response remains useful when the polling quota has not yet been observed.

## Per-Server Cache

The readiness cache is an instance field on `Server`, named `ghProbe`, and therefore stores **one cache entry per server instance**, not process-wide state. The entry records the last probe time, derived opt-in state, read-only state, and status. Concurrent requests serialize access to that entry with its mutex.

A healthy result is reused when it is still within the TTL and the derived `(enabled, readOnly)` pair matches. The cache key intentionally does not include the siding name; two different sidings that derive the same opt-in boolean share the host-level `gh` observation. The response still sets the requested siding and discoverable `enabled_sidings` after the probe.

Only healthy installed-and-authenticated results are cached. A missing or unauthenticated `gh` is probed again on the next page load or **Re-check**, so completing installation or authentication is visible without waiting for the TTL. Read-only changes invalidate the healthy entry even though they do not change the underlying `gh` processes.

## UI Readiness Contract

A Siding ticket passes its project slug to `probeGitHubStatus`. The resulting view has three direct-action states:

- **Ready:** the composer renders **Create via gh**, optionally naming the active GitHub login.
- **Unready:** the composer renders one copyable next step—install, authenticate, or enable this siding—and a per-siding **Re-check** control.
- **Status unavailable:** the direct branch is omitted safely; the browser action remains the primary fallback.

The Sidings shelf and self-feedback page probe global readiness because they present older global bridge controls as well as the browser fallback. Their setup disclosures stay collapsed and are not the ticket-scoped composer described in [`ticket-github-filing.md`](./ticket-github-filing.md).

## Failure and Scope Semantics

Project discovery is enforced before a siding name enters the status response. That preserves the server's trusted-proxy and token scope boundaries while still returning a useful readiness shape to authorized callers.

A status probe reports current host configuration; it does not reserve creation capacity, acquire the ticket lock, or authorize a later write. `POST /v1/tickets/{id}/upstream` repeats opt-in and eligibility checks in `Hub.UpstreamTicket`, so a stale or forged readiness result cannot create an issue.

Readiness is deliberately separate from background GitHub sync. Per-siding `github_upstream` opt-in enables a manual one-off filing path and does not install a poller, schedule API work, or modify `sync.github`.

## What This Page Does Not Cover

- The ticket's pre-filled URL composition and comment selection belong to [`ticket-github-filing.md`](./ticket-github-filing.md).
- Human-session and CSRF authorization for direct creation is also owned by the ticket-filing page.
- The feedback page's legacy requirement for global `enabled` belongs to [`self-feedback.md`](./self-feedback.md).
- GitHub polling quotas and the separate `Governor` belong to [`github-sync.md`](../github-sync.md).

## Current values

Verified at `e5562fd`. The prose explains how these values are used; exact defaults are owned here.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Global direct-filing opt-in default | `false` | `GitHubUpstreamConfig` (`internal/config`) |
| Per-siding opt-in default | empty `sidings` list (`omitempty`) | `GitHubUpstreamConfig` (`internal/config`) |
| Healthy readiness cache TTL | `5m` | `ghProbeTTL` (`internal/server`) |
| Cache cardinality | one entry per `Server` instance | `Server.ghProbe` (`internal/server`) |
| Config rewrite mode | `0600`, atomic temp-file + rename | `EnableGitHubUpstream*` / `DisableGitHubUpstream*` (`internal/config`) |
| Readiness route | `GET /v1/github/status[?siding=<slug>]` | `handleGitHubStatus` (`internal/server`) |

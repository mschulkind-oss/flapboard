---
title: "Sidings Upstream GitHub Filing and Self-Feedback"
status: accepted
stage: CURRENT
verified: 2026-12-17
verified_commit: e5562fd
covers:
  - internal/model/model.go
  - internal/config/config.go
  - internal/sync/github/github.go
  - internal/hub/hub.go
  - internal/store/store.go
  - internal/server/server.go
  - internal/server/human_auth.go
  - internal/web/embed.go
  - internal/web/templates/ticket.html
  - internal/web/templates/external.html
  - internal/web/templates/feedback.html
  - internal/web/static/style.css
  - internal/cli/cli.go
tags: [sidings, github, upstream, feedback]
summary: "Reference constellation for quiet Siding-ticket GitHub filing, host readiness and opt-in, direct issue persistence, and Flapboard self-feedback."
---

# Sidings Upstream GitHub Filing and Self-Feedback

**Status:** Verified 2026-12-17 against `e5562fd`.

Flapboard gives an operator two ways to send an open, unlinked Siding ticket upstream to GitHub: open a pre-filled issue in the browser, or create one through the host's `gh` CLI and link it back. The dedicated Flapboard self-feedback flow is separate: its Web route can create and upstream a new local feedback ticket, while its CLI command files locally and returns links. Reading a Siding ticket remains quiet: filing controls stay collapsed until the operator asks for them, and ticket pages never rewrite host configuration.

## System Spine

```mermaid
flowchart LR
    ticket["Open, unlinked Siding ticket"] --> composer["Collapsed File on GitHub composer"]
    composer --> browser["Pre-filled browser URL"]
    composer --> route["POST /v1/tickets/{id}/upstream"]
    route -->|admin human| hub["Hub.UpstreamTicket: lock + eligibility"]
    hub --> gh["gh issue create"]
    gh --> disk["Canonical Markdown writes"]
    disk --> index["SQLite + SSE event"]
    webFeedback["POST /ui/feedback"] --> webLocal["Create feedback Siding ticket"]
    webLocal --> hub
    cliFeedback["flapboard feedback"] --> cliLocal["Create local feedback ticket"]
    cliLocal --> browser
```

The browser path has no Flapboard server write. The ticket direct-creation route crosses an explicit admin-human gate before `Hub.UpstreamTicket` acquires the ticket lock, checks opt-in and eligibility, and calls the injected issue creator once; it persists the result canonically before updating the ephemeral index. Web self-feedback reaches the same hub primitive under its separate auth and global opt-in contract. CLI self-feedback stops after local filing and prints a browser fallback instead of invoking host `gh`.

## Shared Vocabulary

- **Siding:** An external-feedback board, stored as `project.yaml` type `external`, that represents feedback about a project the operator does not own. It is not a managed Concourse board and is also reachable through the legacy `/external` route.
- **Pre-filled browser filing:** A GitHub `issues/new` URL assembled from an editable repository, title, body, and selected comments. It requires neither host `gh` setup nor Flapboard authentication to complete the final GitHub submission.
- **Ticket direct `gh` filing:** A host-side `gh issue create` call made after the ordinary ticket route's readiness, admin-human, and hub eligibility gates pass. A successful call is linked back to that canonical Siding ticket.
- **Per-siding opt-in:** Membership of a normalized project slug in `github_upstream.sidings`. Legacy global opt-in covers every siding and remains accepted for version-skew compatibility.
- **Host readiness:** The combination of an installed and authenticated host `gh` binary plus the applicable upstream opt-in. Read-only mode is observable but does not disable the browser path.
- **Self-feedback:** The dedicated `flapboard-feedback` Siding and its `mschulkind-oss/flapboard` destination, exposed through `/feedback` and `flapboard feedback`.

## Cross-Cutting Invariants

1. **Quiet by default.** Open, unlinked Siding tickets expose a collapsed **`File on GitHub…`** control in the inspector. Managed, closed, upstreamed, or already-linked tickets do not expose it.
2. **Browser filing is primary and zero-setup.** The pre-filled link stays editable and usable under `--read-only`; it creates no Flapboard state and does not require a host config write.
3. **Direct filing is ticket-scoped.** Host config enables a specific siding, while a request still names one ticket and one resulting issue. Direct filing never starts background GitHub sync.
4. **Canonical Markdown is authoritative.** `Hub.UpstreamTicket` writes the linked ticket and public audit comment to Markdown before SQLite indexing or SSE publication. A later index failure is recoverable by `flapboard reindex`.
5. **Compatibility surfaces stay additive.** Global `github_upstream.enabled`, bare `github enable|disable`, the global Web enable route, and `/external` coexist with the newer siding-scoped surfaces.
6. **Remote creation is not a transaction with local persistence.** The process makes one remote creation attempt. If a subsequent local write fails, the remote issue may already exist; callers must not blindly retry.

## Constellation Map

| Page | Question it answers | Owns `Current values` for |
| :--- | :--- | :--- |
| [`host-readiness-and-opt-in.md`](./host-readiness-and-opt-in.md) | How is host `gh` readiness observed, cached, scoped, and enabled? | Upstream config defaults, cache behavior, probe wire fields |
| [`ticket-github-filing.md`](./ticket-github-filing.md) | How does one Siding ticket become a browser draft or a persisted upstream issue? | Request limits, creation timeout, normalization and error boundaries |
| [`self-feedback.md`](./self-feedback.md) | How do the dedicated Web and CLI feedback paths differ from ordinary ticket filing? | Self-feedback project, repository, default kind, and policy default |

## Briefing a Designer Without Source Code

- **Changing ticket UI or read-only behavior:** Read this page and [`ticket-github-filing.md`](./ticket-github-filing.md).
- **Changing `gh` setup, cache, or per-siding configuration:** Read [`host-readiness-and-opt-in.md`](./host-readiness-and-opt-in.md), then the ticket page for its caller behavior.
- **Changing authentication or persistence after a remote issue exists:** Read [`ticket-github-filing.md`](./ticket-github-filing.md), especially the human gate and failure windows.
- **Changing `/feedback` or `flapboard feedback`:** Read [`self-feedback.md`](./self-feedback.md); do not assume ordinary ticket routes and self-feedback share an auth boundary.

## What This System Is Not

- It is not two-way GitHub polling, Gate 1 quarantine, or the `/outbox` approval system described by [`github-sync.md`](../github-sync.md) and [`github-pr-lifecycle.md`](../github-pr-lifecycle.md).
- It does not auto-post agents' tickets to GitHub. The ticket upstream route requires an admin human session, and the browser path completes only when the operator submits in GitHub. The separate `POST /ui/feedback` route can create an issue under ordinary authenticated Web access plus its own self-feedback and global opt-in checks; `flapboard feedback` itself only files locally and returns links.
- It does not make managed Concourse tickets upstream-eligible.
- It does not turn Siding read-only preparation into host config mutation.

## Why It Is This Way

| ID | Decision |
| :--- | :--- |
| D-UF1 | Ordinary ticket direct creation remains opt-in and admin-human-gated so agents never silently publish externally; the distinct Web self-feedback route retains its own documented policy and auth boundary. |
| D-UF2 | Live readiness remains queryable while the global Web enable route stays available during version skew. |
| D-UF3 | A pre-filled browser link remains the zero-dead-end fallback when host creation is unavailable. |
| D-UF4 | A siding can bind an `owner/repo` on the Sidings shelf without making every ticket mutation rewrite project metadata. |
| D-UF5 | Flapboard has a dedicated self-feedback destination and both Web and CLI entry points. |
| D-UF6 | The host may disable self-feedback submission independently of generic Siding filing. |
| D-SGF1 | Ticket reading remains quiet; filing is disclosed in the ticket inspector rather than announced inline. |
| D-SGF2 | Browser filing remains the primary, editable, zero-setup action. |
| D-SGF3 | Direct `gh` filing is opted in per siding on the host rather than changed by a ticket-page button. |

**Reads with:** [`board-types-and-external-feedback.md`](../../design/board-types-and-external-feedback.md) (Siding model), [`github-sync.md`](../github-sync.md) (separate polling flow), and [`github-pr-lifecycle.md`](../github-pr-lifecycle.md) (separate PR/outbox flow).

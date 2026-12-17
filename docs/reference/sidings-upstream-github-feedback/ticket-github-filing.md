---
title: "Sidings GitHub Filing: One Ticket from Composer to Link"
status: accepted
stage: CURRENT
verified: 2026-12-17
verified_commit: e5562fd
covers:
  - internal/model/model.go
  - internal/sync/github/github.go
  - internal/hub/hub.go
  - internal/store/
  - internal/server/server.go
  - internal/server/human_auth.go
  - internal/web/embed.go
  - internal/web/templates/ticket.html
  - internal/web/static/style.css
tags: [sidings, github, tickets, filing]
summary: "How one open Siding ticket is prepared in a quiet browser composer or directly created through gh and persisted as an upstream link."
---

# Sidings GitHub Filing: One Ticket from Composer to Link

**Status:** Verified 2026-12-17 against `e5562fd`.

A Siding ticket may cross into GitHub by either of two operator-controlled paths. The browser path constructs a live new-issue URL and sends nothing through Flapboard. The direct path submits the same editable ticket draft to `POST /v1/tickets/{id}/upstream`, where an admin-human gate, per-ticket lock, host `gh`, and canonical persistence turn it into a linked `upstreamed` ticket.

## Eligibility and Quiet Disclosure

`RenderTicketDetail` receives a `ShowFileOnGitHubPanel` decision for an open, unlinked Siding ticket only. The condition excludes managed Concourse projects, closed tickets, tickets with an external reference, and other non-eligible states. `handleWebTicket` probes readiness with the ticket's project so the direct branch reflects that one Siding.

Eligible tickets render `<details id="file-on-github">` in the Ticket Info inspector. Its summary is **`File on GitHub…`** and the details start collapsed. There is no inline setup alarm between the ticket body and Discussion.

## Browser Composer

The composer stores editable inputs for target repository, title, selected comments, and body inside `#fog-panel`. It pre-fills the repository from the Siding's normalized project metadata and the title/body from the ticket. Public selected comments may be folded into the draft; internal notes are excluded by default.

Client-side normalization mirrors the browser normalizer in `internal/sync/github`: it accepts a bare repository, a GitHub host/path, HTTP(S) GitHub URLs, and trailing slash or `.git` forms. The composed **`Open pre-filled in GitHub ↗`** link targets GitHub's `issues/new` route with encoded title and body query parameters. Edits update the link on every relevant input event.

This path has several important properties:

- It does not submit the surrounding form and does not call a Flapboard upstream route.
- It performs no config write, project write, ticket write, or server-side `gh` invocation.
- It remains editable and active under `--read-only`.
- Invalid or empty target input removes the link destination and exposes a plain inline repair hint rather than silently opening an unusable draft.

Repository strings enter at different edges, so the normalizers are intentionally not identical. `githubsync.NormalizeGitHubRepo` preserves owner/repository casing for browser URLs. `model.NormalizeGitHubRepo` accepts the additional SSH clone spellings, lowercases the direct-filing destination, and runs before `Hub.UpstreamTicket` validates a `repo` input. The Siding shelf's repository-binding route remains stricter and accepts bare `owner/repo`.

## Direct Creation Gate

`POST /v1/tickets/{id}/upstream` accepts form data from the composer or JSON. The form shares the composer's hidden human approval and safe redirect fields; a JSON preference returns the updated ticket and audit comment, while an ordinary browser form receives a same-site ticket redirect.

The route is registered behind `requireHumanApproval`. That wrapper requires an admin host human-session cookie and same-origin CSRF. A Tailscale identity, read-only Web Auth cookie, consumer identity, bearer token, or project-scoped token is not a substitute. The middleware returns the dedicated human-approval refusal before the handler can mutate state.

Inside the handler, defense-in-depth checks reject bound token scopes and explicit non-human actors. Approval identity resolves from the request, an allowed human actor header, or the admin browser session. Ticket lookup then applies the caller's project scope, so a hidden or cross-project ticket remains absent.

A ready browser control is only a hint, not the authorization decision. The hub independently evaluates opt-in and eligibility after acquiring the per-ticket creation lock.

## Hub Execution Spine

`Hub.UpstreamTicket` advances one request in this order:

```mermaid
sequenceDiagram
    participant HTTP as Server handler
    participant Hub
    participant Creator as IssueCreator
    participant Store as MarkdownStore
    participant Index as SQLite
    participant Bus as SSE bus
    HTTP->>Hub: UpstreamTicket(ticket, repo, title, body, approver)
    Hub->>Hub: resolve ticket and acquire upstream:<id> lock
    Hub->>Hub: verify no link, per-siding opt-in, external board, repo/title
    Hub->>Creator: CreateIssue (one bounded attempt)
    Creator-->>Hub: GitHub issue URL, number, key
    Hub->>Store: UpdateTicket(external_ref + upstreamed)
    Store-->>Hub: atomic canonical ticket write
    Hub->>Store: AddCommentRecord(public audit comment)
    Store-->>Hub: atomic canonical comment write
    Hub->>Index: AddCommentAndEvent(ticket.upstreamed)
    Hub->>Bus: TryPub(ticket.upstreamed)
    Hub-->>HTTP: ticket + audit comment
```

The lock is process-local and keyed to the canonical ticket ID. A concurrent second request is a conflict, but the lock is not a durable distributed lease. The hub re-reads the ticket after taking the lock and refuses any existing external reference.

Eligibility requires the ticket's Siding to be enabled by legacy global or per-siding config. The dedicated self-feedback Siding also has its own allow-policy. Managed boards cannot call this path successfully. A missing request repository falls back to `project.yaml`; a missing request title/body falls back to the ticket.

The injected `IssueCreator` runs `gh issue create` with explicit repository, title, and body. It is called once under a request-bounded context; this flow has no automatic retry. The created issue URL is normalized into the external reference key and number.

## Canonical Persistence and Events

A successful remote call is recorded in two separate atomic Markdown writes:

1. `MarkdownStore.UpdateTicket` writes `ticket.md` with the GitHub external reference and `status: upstreamed`.
2. `MarkdownStore.AddCommentRecord` writes a separate public, published audit comment that names the external link and approver.

Only after both writes does the hub update SQLite and append `ticket.upstreamed`; then it publishes the event without blocking on subscribers. Therefore the Markdown store remains the source of truth, and an index-only failure can be repaired from disk.

> [!WARNING]
> Remote creation and the two Markdown writes are separate operations, not one transaction. If the remote call succeeds and the first local write fails, retrying may create a duplicate GitHub issue. If the audit-comment write fails, the ticket can be linked without its audit comment. If SQLite fails after both disk writes, run `flapboard reindex` rather than recreating the issue.

## Read-Only and Failure Semantics

The browser link is active under `--read-only`. The direct submit button is disabled, because direct filing changes both local canonical state and the remote tracker. A server not running in read-only mode still enforces the same human and per-siding gates.

The API classifies malformed input, ineligible boards, disabled opt-in, duplicate links, and remote `gh` failure at distinct response boundaries. Local persistence failures from `Hub.UpstreamTicket`, however, fall through `handleUpstreamTicket`'s default branch and return `400 bad_request`, just like unclassified bad input; they do not have a separate persistence refusal class. Treat the error context and the remote/local failure window described above as recovery evidence, and inspect the created issue plus canonical ticket before retrying rather than assuming every `400` left GitHub untouched.

## What This Page Does Not Cover

- Host readiness caching and `github status` are owned by [`host-readiness-and-opt-in.md`](./host-readiness-and-opt-in.md).
- The self-feedback Web route has a different auth and policy boundary described in [`self-feedback.md`](./self-feedback.md).
- GitHub polling, inbound comments, quarantine, and PR tracking belong to [`github-sync.md`](../github-sync.md) and [`github-pr-lifecycle.md`](../github-pr-lifecycle.md).

## Current values

Verified at `e5562fd`. Exact limits and wire values are owned here; behavioral reasons stay above.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Remote creation attempt bound | `outboxPublishTimeout = 30s` | `internal/hub` |
| Upstream JSON request cap | `256 KiB` | `handleUpstreamTicket` (`internal/server`) |
| Siding repository-binding JSON cap | `16 KiB` | `handleWebSidingRepo` (`internal/server`) |
| Upstreamed ticket status | `upstreamed` | `Hub.UpstreamTicket` (`internal/hub`) |
| Audit event | `ticket.upstreamed` | `Hub.UpstreamTicket` (`internal/hub`) |
| Upstream lock key | `upstream:<canonical ticket ID>` | `Hub.UpstreamTicket` (`internal/hub`) |
| Direct-filing route | `POST /v1/tickets/{id}/upstream` | `registerRoutes` (`internal/server`) |

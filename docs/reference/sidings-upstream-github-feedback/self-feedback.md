---
title: "Sidings GitHub Filing: Flapboard Self-Feedback"
status: accepted
stage: CURRENT
verified: 2026-12-17
verified_commit: e5562fd
covers:
  - internal/hub/hub.go
  - internal/config/config.go
  - internal/server/server.go
  - internal/server/human_auth.go
  - internal/cli/cli.go
  - internal/web/embed.go
  - internal/web/templates/feedback.html
  - internal/web/static/style.css
tags: [sidings, github, feedback, cli]
summary: "How Flapboard's dedicated self-feedback Siding composes Web, CLI, local filing, browser fallback, and host-side direct issue creation."
---

# Sidings GitHub Filing: Flapboard Self-Feedback

**Status:** Verified 2026-12-17 against `e5562fd`.

Flapboard self-feedback is a dedicated Siding flow for reporting problems with Flapboard itself. It composes the normal canonical ticket writer and upstream primitives, but it is not an alias for ordinary ticket-scoped filing: the Web submit route, CLI command, opt-in check, and default actor have their own compatibility contracts.

## Destination and Local Record

The hub owns the self-feedback project and repository constants. The local Siding is adopted as an external board on demand by filing, and Web submission resolves allowed kinds for that destination. Whether a submission reaches GitHub, the local canonical ticket remains useful for review and later browser filing.

Both entry points use the Siding's repository to build the same pre-filled browser fallback. The fallback is a recovery path, not evidence that a GitHub issue already exists.
It can remain useful after a failed direct submission because the operator still controls the final GitHub action.

- `GET /feedback` renders a composer plus delivery status.
- `flapboard feedback` creates the local ticket through the normal ticket API and prints a review URL plus pre-filled GitHub URL.

The CLI intentionally does not call `/upstream` in the filing request. Agents and terminal users therefore get a local record and two explicit next paths without requiring host `gh` readiness or claiming a human browser approval happened.

## Web Page

The feedback page keeps its setup state quiet in a collapsed disclosure and always retains the pre-filled GitHub link. When self-feedback policy is disabled, the page says that in-hub submission is off, omits **Approve & Submit**, and continues to offer browser filing. The Delivery Status table separately reports the target, local Siding, self-feedback policy, host `gh`, authentication, and upstream opt-in.

The Web composer accepts title, kind, and Markdown body. On a direct submission, the handler first validates the independent self-feedback policy and legacy global opt-in, then parses the form or JSON. A missing kind uses the page default; a missing title is refused. A missing actor is assigned the compatibility default only after explicit non-human actors are rejected.

Submission creates a local external-board ticket and then calls `Hub.UpstreamTicket` in the same request. The hub therefore re-applies per-siding eligibility and self-feedback policy before running the remote creation and canonical link writes described in [`ticket-github-filing.md`](./ticket-github-filing.md).

## Distinct Auth Boundary

`POST /ui/feedback` is registered as a protected Web route, behind `requireWebAuth`; it is not registered behind `requireHumanApproval`. It accepts the ordinary Web UI credential boundary and does not run the direct ticket route's admin-session plus same-origin CSRF gate.

That difference is an implemented compatibility asymmetry, not a permission to generalize it. The route still rejects an explicit non-human `approved_by` or actor header through `isHumanActor`, and an absent actor becomes the string `human`. In contrast, `POST /v1/tickets/{id}/upstream` requires an admin human session even when its request carries a human-looking field.

`POST /ui/github/enable`, which may appear on the feedback page when global readiness is missing, is independently behind the stricter human-gated Web route. Read-only mode replaces the mutation control with a copyable host command.

## Global Opt-In Bridge

The one-click feedback route checks legacy `github_upstream.enabled` directly. Listing only `flapboard-feedback` in `github_upstream.sidings` does enable ordinary per-ticket upstreaming of a feedback ticket, but it does not enable `POST /ui/feedback`'s combined create-and-upstream action.

This deliberate bridge remains backward compatible with older global-config readers and older feedback page behavior. The UI wording and readiness probe therefore use global readiness on the feedback page, whereas the ticket composer can display per-Siding readiness. A maintainer changing one must re-check the other rather than assuming they share one predicate.

## CLI Entry Point

`flapboard feedback` requires a title and accepts an optional body, body file, kind, priority, severity, idempotency key, and machine JSON mode. It sends a normal `POST /v1/tickets` payload with the dedicated project, external board type, and target repository.

Human-readable output contains the filed display ID, a local review URL, and a pre-filled GitHub fallback URL. JSON output adds the same navigation destinations to the ticket response. Neither output claims that an upstream GitHub issue was created.

A later operator may open the local ticket and use the ordinary ticket composer. Per-siding opt-in can then authorize direct `gh` filing when the dedicated policy allows self-feedback.

## Readiness and Failure Paths

If policy is off, Web and hub submission refuse direct self-feedback, while browser filing remains available. If global opt-in or host `gh` readiness is missing, the Web page exposes the appropriate setup disclosure and browser fallback instead of a dead-end submit button.

Read-only mode disables the direct Web submit control and the global enable mutation. It does not disable composing text or opening the pre-filled GitHub URL. The CLI remains a local filing path to a writable remote hub; it is separate from the Web server's local read-only option.

A combined Web submission first creates the local ticket and then attempts direct upstreaming. If the remote or link step fails, the handler returns that failure; it does not roll back the already-created local ticket. The returned error and the local Siding therefore remain useful recovery evidence rather than pretending the request was atomic.

## What This Page Does Not Cover

- The canonical two-write sequence and remote/local partial-write warning belong to [`ticket-github-filing.md`](./ticket-github-filing.md).
- Cache behavior and per-Siding readiness belong to [`host-readiness-and-opt-in.md`](./host-readiness-and-opt-in.md).
- Two-way issue sync and `/outbox` approvals are separate mechanisms in [`github-sync.md`](../github-sync.md) and [`github-pr-lifecycle.md`](../github-pr-lifecycle.md).

## Verified Implementation Asymmetries

- The Web feedback submit route uses ordinary Web auth rather than the admin-human gate on direct ticket upstreaming.
- A Siding-only `flapboard-feedback` opt-in does not satisfy the feedback submit route's legacy global check.
- The local `github status` command evaluates global readiness and has no `--siding` option.
- A failed Web upstreaming step does not delete the local self-feedback ticket created earlier in the request.

## Current values

Verified at `e5562fd`. The exact self-feedback contract values are owned here.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Dedicated Siding | `flapboard-feedback` | `SelfFeedbackProject` (`internal/hub`) |
| Upstream destination | `mschulkind-oss/flapboard` | `SelfFeedbackRepo` (`internal/hub`) |
| Policy default | `allow_self_feedback` effective `true` when absent | `EffectiveAllowSelfFeedback` (`internal/config`) |
| Web/CLI default kind | `idea` | Feedback handlers (`internal/server`, `internal/cli`) |
| Web/CLI feedback request route | `POST /ui/feedback` / `POST /v1/tickets` | `internal/server`, `internal/cli` |
| Upstream Web JSON body cap | `256 KiB` | `handleWebFeedbackSubmit` (`internal/server`) |

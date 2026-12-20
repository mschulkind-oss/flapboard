---
title: "Ticket Dependency Graphs: Read Gate and Web Aggregates"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 356de6f
covers:
  - internal/model/model.go
  - internal/policy/policy.go
  - internal/index/index.go
  - internal/hub/hub.go
  - internal/server/policy_api.go
  - internal/server/web_aggregates.go
  - internal/server/server.go
  - internal/server/pr_actions.go
tags: [policy, visibility, compartments, read-gate, web-aggregates]
summary: "How Flapboard resolves fail-closed project and ticket visibility, derives authoritative Web and API principals, sanitizes cross-project references, and computes policy-filtered Web aggregates."
---

# Ticket Dependency Graphs: Read Gate and Web Aggregates

**Status:** Verified 2026-12-19 against `356de6f`.

Before exposing cross-project dependency graphs or new notifications, Flapboard enforces one fail-closed read and discovery gate across every existing API, SSE, and Web UI surface. Reading a ticket requires both project discovery and ticket read permission, and Web aggregates keep `internal/index` decoupled from `internal/policy` by choosing between allowlist-scoped SQL queries and per-ticket Go recomputation based on whether conditional per-ticket rules apply.

## Disclosure Inputs

Project visibility and ticket visibility fail closed to `private` when omitted or invalid:

- **Project visibility (`Project.EffectiveVisibility` in `internal/model`):** Uses explicit `project.yaml` `visibility` when valid, otherwise falls back to `docs.default_visibility`, otherwise returns `private`.
- **Ticket visibility (`Hub.ResolveTicketVisibility` in `internal/hub`):** Ordinary tickets inherit their owning project's `EffectiveVisibility()` with no audience tags. Tickets with `kind: roadmap` and a non-empty `source_ref` resolve `(visibility, audience_tags)` from the indexed roadmap entry, falling back to the project's `docs` path rule and failing closed to `private`.
- **Evaluation inputs:** Discovery evaluates `project:discover` against the candidate project's compartment (`boundary`) and visibility. Ticket reads evaluate `ticket:read` against the ticket's current owner after alias resolution, passing full provenance, trust, sensitivity, source reference, visibility, and audience tags into `policy.Engine.Evaluate`. Showing a ticket requires both `project:discover` and `ticket:read`; a compartment grant alone never discloses a `private` resource.

## Authoritative Web Principal Derivation

`webReadContext` (`internal/server/policy_api.go`) resolves `(policy.Principal, boundProjects)` in strict priority order and never retries a denial under a fallback identity:

1. **Explicit `Authorization` header:** When non-empty, a matching bearer token produces `policy.PrincipalFromToken(tok, trustedScope)` narrowed by the token's projects and trusted `X-Scope-Project`. An invalid or unmatched header returns `policy.AnonymousPrincipal()` immediately without falling through to cookies, Tailscale, or local auth.
2. **Valid Web login cookie:** A configured `POST /login` cookie matching a token carries that token's exact principal and project bounds and is never promoted to `policy.HumanPrincipal()`. An absent or stale cookie establishes no identity or scope and falls through.
3. **Valid host human session cookie:** Produces `policy.HumanPrincipal()` (`IsHuman: true`, narrowed to trusted `X-Scope-Project` when set). Only this branch supplies host-administrator human authority.
4. **Allowlisted Tailscale login:** When Web auth and `trust_tailscale_header` are enabled, produces a non-human hub reader (`tailscale:<login>`, `IsHuman: false`), narrowed by trusted `X-Scope-Project` if set.
5. **Auth-disabled local access:** When Web auth is disabled, a trusted `X-Scope-Project` produces a scoped project principal (`project:<slug>`); otherwise produces a non-human local host viewer (`web:local`, `IsHuman: false`).
6. **Fallback:** `policy.AnonymousPrincipal()`.

Effective access is always the strict intersection of explicit token/proxy project bounds and `policy.Engine.Evaluate`. Token bounds never expand; explicit `deny` / `forbid` rules can further restrict any principal.

## Request Read Gate and Sanitization

`readGate` (`internal/server/policy_api.go`) captures one fresh `policy.Engine`, principal, explicit bounds, and loaded project catalog per request. If loading the project catalog fails, every gate check fails closed.

- **Two distinct project lists:**
  - `discoverableProjects()` returns the sorted, non-nil list of projects passing `allowsProjectDiscover(slug)` (used by project listings, sidebars, filter dropdowns, external source lists, and roadmap discovery).
  - `candidateProjects(requested)` returns `(allowed, hasConditional, ok)` identifying projects eligible for `ticket:read` SQL prefiltering and flagging whether any candidate project has conditional per-ticket rules (`docs.rules` or policy rules that depend on per-ticket attributes).
- **Uniform `404` anti-oracle:** `ticketIDReadable` and `handleGetTicket` return uniform `404 not_found` naming only the caller's requested ID whenever a ticket or moved-from alias is missing, out of scope, belongs to an undiscoverable project, or fails `allowsTicket`. `GET /v1/policy/explain?ticket=<id>` applies the same gate first so it agrees with every read endpoint without leaking existence.
- **Pre-pagination filtering:** `GET /v1/tickets` and `GET /v1/search` evaluate `allowsTicket` before applying `limit`, fetching without premature SQL truncation when `hasConditional` is true so readable tickets behind denied ones still fill the page.
- **Non-mutating sanitization:**
  - `sanitizeTicket` clones slices and maps before stripping unreadable cross-project IDs and slugs from `DependsOn`, `Aliases`, `Targets`, `ExcludedTargets`, `TargetPingedAt`, `FollowUpOf`, `Context["survey"]`, `Watchers`, `AckedBy`, and `Request.Requester` (resolving via ticket lookup and falling back to `prefixReadable` for custom ID prefixes).
  - `sanitizeEvent` clones event payloads and slices before filtering `Targets`, `Watchers`, cross-project payload IDs/slugs (such as `from_id`, `old_project`, `lifecycle_subscribers`), and projecting dependency events so concurrent subscribers never race.
  - `GET /v1/events` re-evaluates a fresh `readGate` on replay and on every live event so policy or visibility revocations take effect mid-stream without reconnect.

## Web Aggregates: Fast Path vs. Conditional Go Recomputation

`webAggregates` (`internal/server/web_aggregates.go`) separates discovery surfaces from ticket-read aggregates while keeping `internal/index` free of policy imports:

- **Fast path (`hasConditional == false`):** Delegates directly to seven allowlist-scoped `*ForProjects(allowed)` index/hub primitives so filtering runs before `COUNT` or `LIMIT` in SQL. Project summaries keep all `discoverableProjects()` and zero `OpenCount`/`TotalCount` for any discoverable project outside `allowed`.
- **Conditional path (`hasConditional == true`):** Loads candidate tickets once per request without a SQL `LIMIT`, filters them through `gate.allowsTicket(tk)`, and recomputes project summaries, flow stats (`WaitingMost` included), outgoing counts, external summaries, active survey counts and lists, outbox comments, and survey follow-ups in Go with field-for-field parity against the SQL queries.
- **Roadmap sidebar count (`roadmapCount`):** Always iterates over `discoverableProjects()` and counts entries permitted by `roadmap:read` (`roadmapReadableCountChecked`), independent of `ticket:read`. A viewer permitted to discover a project and read its roadmap therefore sees a nonzero roadmap count even when `ticket:read` denies its tickets.

## What This Page Does Not Cover

- Dependency link storage, resolution, and cycle validation live in [`links-resolution-and-cycles.md`](./links-resolution-and-cycles.md).
- Graph read pagination, edge attribution, and ticket-page diagram rendering live in [`graph-reads-and-ticket-diagram.md`](./graph-reads-and-ticket-diagram.md).
- Per-viewer SSE dependency event projection and blocker-filtered attention live in [`fulfillment-events-and-subscriptions.md`](./fulfillment-events-and-subscriptions.md).
- Approved `(project, role)` token bindings live in [`policy-bindings.md`](../policy-bindings.md).

## Current Values

Verified at `e9384a7`. This table owns visibility defaults, Web auth precedence, and read-gate aggregate primitives for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Default project and ticket visibility | `private` (fail closed when omitted or invalid) | `Project.EffectiveVisibility` (`internal/model`), `Hub.ResolveTicketVisibility` (`internal/hub`) |
| `webReadContext` auth precedence | `Authorization` bearer > login cookie > human session > Tailscale > auth-disabled local/scoped > anonymous | `webReadContext` (`internal/server/policy_api.go`) |
| Uniform read-denial status and error code | `404` (`not_found`) | `handleGetTicket`, `handlePolicyExplain` (`internal/server`) |
| Allowlist-scoped SQL aggregate primitives | `FlowStatsForProjects`, `OutgoingCountsForProjects`, `ExternalSummaryForProjects`, `ActiveSurveyCountForProjects`, `ListSurveysForProjects`, `ListSurveyFollowupsForProjects`, `ListOutboxCommentsForProjects` | `internal/index/index.go`, `internal/hub/hub.go` |
| Roadmap sidebar count action | `project:discover` + per-entry `roadmap:read` (independent of `ticket:read`) | `webAggregates.roadmapCount` (`internal/server/web_aggregates.go`) |

## Where the Code Lives

| Component | Package and symbols |
| :--- | :--- |
| Project and ticket visibility resolution | `internal/model` (`Project.EffectiveVisibility`), `internal/hub` (`ResolveTicketVisibility`) |
| Auth resolution, read gate, and sanitization | `internal/server/policy_api.go` (`webReadContext`, `readGate`, `allowsProjectDiscover`, `allowsTicket`, `candidateProjects`, `discoverableProjects`, `prefixReadable`, `ticketIDReadable`, `sanitizeTicket`, `sanitizeEvent`) |
| Fast-path and conditional Web aggregates | `internal/server/web_aggregates.go` (`webAggregates`), `internal/index/index.go` (`*ForProjects` methods) |
| HTTP/SSE and PR-action read-gate wiring | `internal/server/server.go`, `internal/server/pr_actions.go` |

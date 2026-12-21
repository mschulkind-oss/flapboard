---
title: "Hub Triage Completion, Gate 3 Outcome Routing, and Agent Human-Judgment Requests"
status: accepted
stage: DECIDED
owner: mschulkind
next: "Split under F5 into two items: part `triage-routing` (§3) then part `human-judgment` (§4, follows `triage-routing`), each passing targeted unit and integration tests"
tags: [policy, external-lifecycle, gate3, outbox, triage]
---

# Hub Triage Completion, Gate 3 Outcome Routing, and Agent Human-Judgment Requests

**Status:** 2026-12-21. Design settled against `8920db9`; zero open questions. Not built.

> **In short.** Wire the hub to consume `triage_complete` by evaluating canonical `gate:build` policy (`allow` -> `building`, `require_human` -> `awaiting_build_approval`, `deny` -> stay in investigation), and add a host-cookie-approved `/outbox` judgment-request channel for `build` (`gate:build`) and `design` (`gate:design`) so agents can escalate unclear defects and design proposals without collapsing design approval into build authority or violating host-only human auth.

**Why it matters.** Roadmap item 6 asks to wire `triage_complete`, route Gate 3 outcomes, and let an agent request human judgment ([`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md)). Today, `gate:build`, `gate:design`, and independent defect verification are shipped, and `/outbox` renders Gate 3 cards for tickets in `awaiting_build_approval`, but no hub route or CLI verb calls `triage_complete` and no host-gated mechanism lets an agent request human judgment for an unverified defect or a design proposal.

**The shape.** Two independently deliverable parts split under F5: part `triage-routing` adds canonical Gate 3 routing (`POST /v1/tickets/{id}/triage-complete`, `flapboard policy triage-complete`) with zero schema, state-machine, or frontend changes; part `human-judgment` follows it with ticket-scoped `<ticket-dir>/judgment-requests.yaml` sidecars, an ephemeral SQLite `judgment_requests` index table, `policy.Resource.DesignApproved`, three additive state-machine transitions in [`external-lifecycle.sm`](./external-lifecycle.sm), host-cookie `/outbox` approve/defer/decline routes, and React `/outbox` cards.

**Start at [§2](#2-the-two-parts)** for the split boundary, then [§3](#3-part-triage-routing-hub-triage_complete-and-gate-3-outcome-routing) and [§4](#4-part-human-judgment-agent-human-judgment-requests-in-outbox).

**Needs your ruling:** None. Standing rulings ([D-PE1](../reference/policy-and-external-lifecycle.md#7-decision-ledger), [D-PE2](../reference/policy-and-external-lifecycle.md#7-decision-ledger), [D-PE4](../reference/policy-and-external-lifecycle.md#7-decision-ledger), [D-PE5](../reference/policy-and-external-lifecycle.md#7-decision-ledger), [D-PE8](../reference/policy-and-external-lifecycle.md#7-decision-ledger), [`human-requests.md`](../reference/ticket-dependency-graphs/human-requests.md), and [`operating-principles.md`](../operating-principles.md)) prune every product and security boundary. Every mechanism, wire name, storage layout, and UI choice in the [Decision Ledger](#7-decision-ledger) is a designer decision the owner may overturn.

**Reads with:** [`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md) (shipped host-only human auth, action defaults, and Gate 1–6 policy), [`policy-action-defaults.md`](../reference/policy-action-defaults.md) (`consider`/`repair`/`design` settings and `defect-verification.md`), [`policy-bindings.md`](../reference/policy-bindings.md) (`maintainer` role and `gate:triage`), [`human-requests.md`](../reference/ticket-dependency-graphs/human-requests.md) (why `POST /v1/requests` never satisfies human-gated `/outbox` authority), [`external-lifecycle.sm`](./external-lifecycle.sm) (verified `statemap` lifecycle).

---

## 1. What exists today

Terms used here:

- **Gate 3 routing** *(defined in [`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md#4-verified-6-gate-external-ticket-lifecycle-statemap))*: moving an admitted external ticket out of read-only investigation (`triaging` or `admitted`) based on the hub's `gate:build` policy evaluation (`allow`, `require_human`, or `deny`).
- **Judgment request** *(coined here)*: a canonical, ticket-scoped request filed by an authorized agent asking the host human operator in `/outbox` to approve, defer, or decline one specific gated action (`build` for `gate:build`, or `design` for `gate:design`) on an external or untrusted ticket. Distinct from general ticket [human requests](../reference/ticket-dependency-graphs/human-requests.md) (`POST /v1/requests`), which are bearer-token-recorded Q&A tickets that never grant `/outbox` or `require_human` authority.

Facts verified in the tree at `8920db9`:

- **State machine ([`external-lifecycle.sm`](./external-lifecycle.sm), [`internal/lifecycle/lifecycle.go`](../../internal/lifecycle/lifecycle.go)):** Declares 11 states (`inbound_received`, `quarantined`, `triaging`, `awaiting_build_approval`, `building`, `awaiting_outbox`, `cleared`, `declined`, `review_ready`, `waiting_author`, `outbox_pending`) and `EventTriageComplete` (`triage_complete`) with `TriageCompleteInput{TicketID, Kind, AutoBuild}` and two transitions from `triaging`: `-> building` (`IsAutoBuildAllowed`) and `-> awaiting_build_approval` (`RequiresBuildApproval`). Gate 3 human transitions are `awaiting_build_approval --approve_build--> building` and `awaiting_build_approval --decline--> declined`. `Justfile` enforces `statemap check` and `statemap gen --go --check`.
- **Hub lifecycle wiring ([`internal/hub/outbox_gates.go`](../../internal/hub/outbox_gates.go), [`internal/hub/external.go`](../../internal/hub/external.go)):** `hubLifecycleHandlers` implements all `triage_complete` guards and effects, and `(*Hub).transitionLifecycle` atomically updates `Ticket.LifecycleState` (and terminal status on `declined`) via `store.UpdateTicket` before `index.UpsertTicketAndEvent`. `ApproveBuildTicket` and `DeclineBuildTicket` are live, while zero non-test call sites invoke `EventTriageComplete`. Importantly, `resolveExternalLifecycleState` and `PromoteQuarantinedTrustedTickets` write `model.LifecycleAdmitted` (`"admitted"`) on auto-admitted or promoted external tickets, and `""` on trusted external tickets (`trust != untrusted`), whereas `Hub.AdmitTicket` writes `"triaging"`.
- **Policy engine ([`internal/policy/policy.go`](../../internal/policy/policy.go), [`internal/server/policy_api.go`](../../internal/server/policy_api.go)):** `ActionGateTriage` (`gate:triage`), `ActionGateBuild` (`gate:build`), and `ActionGateDesign` (`gate:design`) are shipped. For untrusted external tickets, `ActionGateBuild` returns `EffectAllow` (`verified-defect:<kind>` when `repair: verified` and canonical `defect-verification.md` exists, or `auto-build-kind:<kind>` when `repair: label`), `EffectRequireHuman` (`default:gate3-repair-ask`, `default:gate3-build-approval`, or `invalid-setting:*`), or `EffectDeny` (`default:gate3-unverified` when `repair: verified` without verification, or an explicit `deny` rule). `ActionGateDesign` returns `EffectAllow` (`default:design-allow` or `default:design-internal`) or `EffectRequireHuman` (`default:design-ask` or `invalid-setting:*`); `DefectVerified` never changes `ActionGateDesign`. `handlePolicyExplain` builds `policy.Resource` via `readGate.ticketResource` plus `t.Context["author"]` and `hub.GetDefectVerification(t.ID)`. `roleAllowsAction` grants `gate:triage`, `gate:build`, and `gate:design` to `maintainer` bindings only (never `viewer` or `reporter`).
- **Outbox & Web UI ([`internal/server/server.go`](../../internal/server/server.go), [`internal/server/outbox_gates.go`](../../internal/server/outbox_gates.go), [`internal/server/ui_api.go`](../../internal/server/ui_api.go), [`internal/web/embed.go`](../../internal/web/embed.go), [`frontend/src/pages/OutboxPage.tsx`](../../frontend/src/pages/OutboxPage.tsx)):** `outboxSelectionFor` queries `outboxGateLifecycleStates` (`quarantined`, `awaiting_build_approval`, `awaiting_outbox`) via `ListTickets` before any cap and filters with `gate.allowsTicket`. Gate 3 cards in `web.OutboxData.BuildApprovalItems` render **Approve Build** and **Decline** against `/v1/ui/outbox/tickets/{id}/approve-build` and `/decline-build` (and legacy `/ui/outbox/...`), all guarded by `requireWebAuth`, `requireHumanApproval` (host-only `flapboard_human_session` cookie), and CSRF checks.
- **General human requests ([`human-requests.md`](../reference/ticket-dependency-graphs/human-requests.md)):** `POST /v1/requests` (`decision`/`approval`) and `POST /v1/tickets/{id}/responses` are bearer-token-authenticated and explicitly never set `Principal.IsHuman`, satisfy `require_human`, or approve `/outbox` items.
- **CLI ([`internal/cli/policy.go`](../../internal/cli/policy.go), [`internal/cli/cli.go`](../../internal/cli/cli.go)):** `cmdPolicy` dispatches `explain`, `rules`, and `verify-defect`. `dedicatedRouteSkewError` turns a bare `404` (empty JSON error code) from an older hub into an actionable upgrade hint.

## 2. The two parts

The saved request asks for two behaviors that each deliver standalone value if the other never shipped (request flaw F5), so it splits into two sequential required build items ([D-TJ1](#7-decision-ledger)):

1. **Part `triage-routing` ([§3](#3-part-triage-routing-hub-triage_complete-and-gate-3-outcome-routing)):** Wire the hub to consume `triage_complete`, evaluate canonical `gate:build`, route `allow -> building`, `require_human -> awaiting_build_approval`, and keep `deny` in investigation without transitioning, exposed via `POST /v1/tickets/{id}/triage-complete` and `flapboard policy triage-complete`. Touches Go backend, CLI, and reference docs only — zero changes to [`external-lifecycle.sm`](./external-lifecycle.sm), SQLite schema, sidecar files, or `frontend/`. Tickets routed to `awaiting_build_approval` immediately appear on the existing `/outbox` Gate 3 card.
2. **Part `human-judgment` ([§4](#4-part-human-judgment-agent-human-judgment-requests-in-outbox), follows `triage-routing`):** Let an authorized agent submit an explicit human-judgment request for `build` (`gate:build`) or `design` (`gate:design`), persisted in canonical `<ticket-dir>/judgment-requests.yaml` and indexed in an ephemeral SQLite `judgment_requests` table, with `policy.Resource.DesignApproved`, three additive transitions in [`external-lifecycle.sm`](./external-lifecycle.sm), agent JSON routes + `flapboard policy request-judgment`, host-cookie `/outbox` approve/defer/decline routes, and React `/outbox` UI cards. Follows `triage-routing` so both items serialize cleanly on shared files (`internal/hub/outbox_gates.go`, `internal/server/policy_api.go`, `internal/cli/policy.go`, and reference docs).

Attributable per-item trust-change history (the other unshipped clause of Roadmap item 6) is outside this request and stays separate.

## 3. Part `triage-routing`: hub `triage_complete` and Gate 3 outcome routing

### 3.1 Pure decision vs. effectful shell

Keep the Gate 3 routing decision pure and separate from the effectful hub write ([D-TJ2](#7-decision-ledger)):

1. **Lifecycle eligibility (pure):** Inspect `existing.LifecycleState` and `existing.Status`:
   - Refuse with `ErrOutboxConflict` (`409 lifecycle_conflict`) if `model.IsTerminalStatus(existing.Status)` is true.
   - Normalize `existing.LifecycleState` to the state-machine start state:
     - `"triaging"` -> eligible (`lifecycle.StateTriaging`).
     - `"admitted"` (`model.LifecycleAdmitted`, written by `consider: allow` intake and `trusted_authors` promotion) -> eligible, normalized to `lifecycle.StateTriaging` for `lifecycle.Step`, while keeping `"admitted"` as `from_lifecycle` in the emitted event payload and HTTP response so observable state stays truthful ([D-TJ3](#7-decision-ledger)).
     - `""` **only** when `existing.ExternalRef != nil` (a trusted external ticket whose intake left `LifecycleState == ""`) -> eligible, normalized to `lifecycle.StateTriaging`, with `from_lifecycle: ""`.
     - `"quarantined"` -> **refuse** with `ErrOutboxConflict` (`409 lifecycle_conflict`). `triage_complete` must never bypass Gate 1 quarantine.
     - Any other state (`awaiting_build_approval`, `building`, `awaiting_outbox`, `cleared`, `declined`, `review_ready`, `waiting_author`, `outbox_pending`), or `""` when `existing.ExternalRef == nil` (a plain internal ticket with no external lifecycle) -> **refuse** with `ErrOutboxConflict` (`409 lifecycle_conflict`).
2. **Canonical policy evaluation (pure):** Build `policy.Resource` strictly from the ticket's canonical attributes using the same mapping as `handlePolicyExplain` (`Project`, `TargetBoundary`, `Visibility`, `AudienceTags`, `TicketID`, `Kind`, `Provenance`, `Trust`, `Sensitivity`, `SourceRef`, `GitHubAuthor = strings.TrimSpace(t.Context["author"])`, and `DefectVerified = (dv != nil)` from canonical `defect-verification.md`). Evaluate `policy.ActionGateBuild` (`gate:build`) with the caller's authoritative principal.
   - The caller **never** supplies `auto_build`, `kind`, `defect_verified`, `trust`, or `author` to `triage_complete` ([D-TJ2](#7-decision-ledger)). Existing update surfaces (`cmdUpdate`, `PATCH /v1/tickets/{id}` / `updateTicketReq`, and `Hub.UpdateTicket` / `UpdateTicketInput`) do not mutate `kind`, and `triage_complete` does not add kind reclassification either; it evaluates the ticket's canonical stored `Kind` (with `verify-defect` or a human-judgment request in [§4](#4-part-human-judgment-agent-human-judgment-requests-in-outbox) as the path when an unverified or unclear report cannot auto-route).
   - A malformed `defect-verification.md` returns an error and fails closed; it is never treated as absent or verified ([D-PE8](../reference/policy-and-external-lifecycle.md#7-decision-ledger)).
3. **Outcome mapping (pure, keyed strictly on `dec.Effect`, never `dec.Allowed`):**
   - `policy.EffectAllow` -> `lifecycle.Step(ctx, lifecycle.StateTriaging, lifecycle.EventTriageComplete, lifecycle.TriageCompleteInput{TicketID: existing.ID, Kind: existing.Kind, AutoBuild: true}, hubLifecycleHandlers{})` (returning `(lifecycle.TransitionResult, error)`) -> `building`.
   - `policy.EffectRequireHuman` -> `lifecycle.Step(ctx, lifecycle.StateTriaging, lifecycle.EventTriageComplete, lifecycle.TriageCompleteInput{TicketID: existing.ID, Kind: existing.Kind, AutoBuild: false}, hubLifecycleHandlers{})` (returning `(lifecycle.TransitionResult, error)`) -> `awaiting_build_approval`.
   - `policy.EffectDeny` -> **no transition**; ticket stays in investigation (`admitted` or `triaging`), no canonical write occurs, no event is emitted, and no `/outbox` card is created ([D-PE4](../reference/policy-and-external-lifecycle.md#7-decision-ledger), [D-PE8](../reference/policy-and-external-lifecycle.md#7-decision-ledger)).
   - Keying on `dec.Effect` rather than `dec.Allowed` guarantees that even when a host human session invokes `triage_complete`, a `require_human` decision still routes to `awaiting_build_approval` rather than silently skipping the explicit Gate 3 approval step.

### 3.2 One writer, concurrency, and write ordering

- **One writer:** `(*Hub).CompleteTriage` in `internal/hub/outbox_gates.go` is the sole writer for `triage_complete` transitions.
- **Canonical-first write ordering & race prevention:** On `EffectAllow` or `EffectRequireHuman`, `CompleteTriage` enters `store.UpdateTicket(existing.ID, ...)` under `MarkdownStore`'s mutex and **re-checks** inside the callback that `t.LifecycleState == existing.LifecycleState` and `!model.IsTerminalStatus(t.Status)`. If a concurrent `triage_complete`, `Decline`, or status update already mutated the ticket, the callback aborts with `ErrOutboxConflict` (`409 lifecycle_conflict`), preventing duplicate transitions or double events. Only after canonical `ticket.md` commits atomically (`temp file + rename`) does the hub call `index.UpsertTicketAndEvent`.
- **Event emitted:** `ticket.triage_completed` with `LifecycleState: updated.LifecycleState` and payload keys `from_lifecycle` (actual prior string), `to_lifecycle` (`"building"` or `"awaiting_build_approval"`), `lifecycle_event` (`"triage_complete"`), `policy_effect` (`"allow"` or `"require_human"`), `matched_rules` (`[]string` of matched rule IDs), and `origin` (`decision.Origin`).
- **Failure paths:**
  - Canonical write error: neither SQLite nor SSE changes; error returned to caller.
  - Index write error after canonical commit: return wrapped error advising `flapboard reindex`, matching `transitionLifecycle`.
  - `EffectDeny`: returns typed `ErrTriageDenied` carrying the unchanged `Ticket` and `Decision`; nothing is written to disk, SQLite, or SSE.

### 3.3 HTTP route

`POST /v1/tickets/{id}/triage-complete`, behind `requireAuth` (bearer token or host human session).

- **Request body:** Empty body or `{}` (capped at 4 KiB). Decode with `DisallowUnknownFields()` when non-empty so malformed JSON or unknown fields (such as a caller-supplied `auto_build` or `kind`) fail closed with `400 invalid_json`.
- **Validation order (mirrors `POST /v1/tickets/{id}/defect-verification`):**
  1. Resolve authoritative principal (`principalFromRequest`) and actor.
  2. Resolve ticket via `GetTicket` + `checkTicketInScope` + cross-project scope isolation; unknown or out-of-scope tickets return `404 not_found`.
  3. Check `policy.ActionGateTriage` (`gate:triage`) via `enforceActionPolicy`; missing grant (e.g., `viewer` or `reporter` binding) returns `403 policy_denied`.
  4. Invoke `Hub.CompleteTriage`.
- **Responses ([D-TJ4](#7-decision-ledger)):**
  - `200 OK` (on `allow` -> `building` or `require_human` -> `awaiting_build_approval`): `{"ticket": <sanitized Ticket>, "decision": <policy.Decision>, "from_lifecycle": "<prior>", "to_lifecycle": "<next>", "lifecycle_event": "triage_complete"}`.
  - `409 Conflict` with `code: "triage_denied"` (on `EffectDeny`, such as `default:gate3-unverified`): `{"code": "triage_denied", "error": "<decision.Rationale>", "hint": "<decision.Remedy>", "decision": <policy.Decision>, "ticket": <sanitized Ticket>}`. Using `409` (rather than `200` or `403`) distinguishes "ticket evidence/state keeps it in investigation" from "caller lacks `gate:triage` authority" (`403`) while guaranteeing automation scripts never mistake a denied triage for a queued build.
  - `409 Conflict` with `code: "lifecycle_conflict"` when the ticket is `quarantined`, already in `awaiting_build_approval`/`building`/etc., terminal, or a non-external ticket.

### 3.4 CLI surface

`flapboard policy triage-complete <ticket> [--ticket <id>] [--as <actor>] [--json] [--url <url>] [--token <token>]` in `internal/cli/policy.go` (matching `cmdPolicyVerifyDefect` argument parsing, updating `cmdPolicy` usage and unknown-subcommand help text):

- Posts `{}` to `POST /v1/tickets/{id}/triage-complete`.
- On a bare `404` (no JSON `code`), invokes `dedicatedRouteSkewError` so the caller gets an explicit upgrade hint and nothing is written.
- On `200`: `--json` prints the response JSON; text output prints `<display_id>`, `from_lifecycle -> to_lifecycle`, winning rule/origin, and the concrete next step (either authorized for build or waiting for Gate 3 human approval in `/outbox`).
- On `409 triage_denied`: exits non-zero; `--json` prints the structured error payload including `decision`; text output prints rationale and remedy (`verify-defect` or request human judgment).

## 4. Part `human-judgment`: agent human-judgment requests in `/outbox`

### 4.1 Authority boundary and requestable actions

- **Host-only human approval (`D-PE1`):** Because `POST /v1/requests` responses are bearer-token-recorded and never satisfy `require_human` or `/outbox` authority ([`human-requests.md`](../reference/ticket-dependency-graphs/human-requests.md#scope-redaction-and-authority-boundary)), human judgment that authorizes `gate:build` or `gate:design` lives in `/outbox` behind `requireWebAuth`, `requireHumanApproval` (`flapboard_human_session` cookie), and same-origin CSRF guards ([D-TJ5](#7-decision-ledger)).
- **Two requestable actions (`model.JudgmentAction`):**
  - `build` (`gate:build`): asks the human to authorize scoped repair/build on an external or untrusted ticket (covering unverified defects where intended behavior is unclear, non-GitHub untrusted tickets lacking a `contributionAuthorKey`, and features/discussions needing build approval).
  - `design` (`gate:design`): asks the human to authorize drafting a design document or adding roadmap work on behalf of the ticket. Approving `design` **never** transitions the ticket to `building` and **never** satisfies `gate:build`, `gate:publish`, `gate:reply`, or `gate:close_external` ([D-PE4](../reference/policy-and-external-lifecycle.md#7-decision-ledger): *"Ask for the specific action: permission to explore is not permission to build"*).
  - Any other `action` value is rejected fail-closed (`400 invalid_judgment_request`). Non-authorizing Q&A that does not cross a policy gate continues using ordinary ticket comments or `POST /v1/requests --request decision`.

### 4.2 Canonical sidecar and ephemeral SQLite index

- **Canonical location ([D-TJ6](#7-decision-ledger)):** `<store>/<project>/<ID>-<slug>/judgment-requests.yaml`, holding a YAML list of `model.JudgmentRequest` records ordered oldest-first by sequential per-ticket `id` (`JR-1`, `JR-2`, ...; IDs are never reused):
  ```yaml
  - id: JR-1
    action: build # or design
    status: pending # pending | approved | deferred | declined
    requester: participant:worker # hub-set from principalFromRequest
    summary: "Intended behavior for empty query is unclear."
    recommendation: "Return 400 invalid_query and add handler tests."
    requested_at: "2026-12-21T12:00:00Z"
    decided_by: "human" # hub-set on resolution; omitted while pending
    decided_at: "2026-12-21T12:15:00Z" # omitted while pending
    decision_note: "Approved — return 400." # optional human note
  ```
- **Why a ticket-directory sidecar, not `ticket.md` frontmatter or a store-root folder:**
  - `ticket.md` is re-marshaled through `model.Ticket` on every write, so older binaries would erase unknown frontmatter keys. Older binaries read only `ticket.md` and `comments/*.md` and never touch sibling files in `<ticket-dir>/`.
  - `MoveTicketIf` and slug renames `os.Rename` the whole `<ticket-dir>/`, moving judgment history atomically with the ticket and avoiding stale ticket IDs.
  - Per-ticket reads (`GetJudgmentRequests(ticketID)`) for `policy explain` and `CompleteTriage` are `O(1)` direct file reads.
  - A malformed `judgment-requests.yaml` returns an error and fails closed; it is never treated as absent.
  - GitHub sync refresh, comment import, and bridge apply never write or clear `judgment-requests.yaml`, and bridge sync payloads omit it.
- **Ephemeral SQLite index (`internal/index`):**
  - Additive table `judgment_requests(ticket_id TEXT, id TEXT, project TEXT, action TEXT, status TEXT, requester TEXT, summary TEXT, recommendation TEXT, requested_at TEXT, decided_by TEXT, decided_at TEXT, decision_note TEXT, PRIMARY KEY (ticket_id, id))` with partial index `idx_judgment_requests_pending ON judgment_requests(project, requested_at) WHERE status = 'pending'`.
  - Rebuilt completely from `<ticket-dir>/judgment-requests.yaml` during `flapboard reindex`, and updated atomically in SQLite on `MoveTicketIf` when a ticket's ID or project changes.
  - `Index.ListPendingJudgmentRequests(projects []string)` queries `WHERE status = 'pending'` ordered `requested_at ASC, ticket_id ASC, id ASC` **before any limit**, preserving the queue-starvation invariant in [`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md#3-data-provenance-trust-and-sensitivity-layer).

### 4.3 Verified state-machine additions ([`external-lifecycle.sm`](./external-lifecycle.sm))

Add zero new states (all 11 existing states stay unchanged so canonical `ticket.md` files stay valid across version skew) and three additive transitions in [`external-lifecycle.sm`](./external-lifecycle.sm), regenerating [`internal/lifecycle/lifecycle.go`](../../internal/lifecycle/lifecycle.go) via `statemap gen --go` in the same commit ([D-TJ7](#7-decision-ledger)):

1. `event request_judgment` (`input { TicketID string, RequestID string, Requester string }`, `output { NextState string }`):
   - `from triaging on request_judgment -> awaiting_build_approval` (`effect QueueBuildJudgment`, `actor agent`) — taken for `action == "build"`.
   - `action == "design"` does **not** transition to `awaiting_build_approval` (keeps `lifecycle_state` in `triaging`/`admitted`), ensuring neither an older hub nor `/approve-build` can ever mistake a design request for build approval.
2. `event defer_build` (`input { TicketID string, HumanActor string, Reason string }`, `output { NextState string }`):
   - `from awaiting_build_approval on defer_build -> triaging` (`witness "build_deferred"`, `effect DeferBuildToTriage`, `actor human`) — lets a human defer a Gate 3 build proposal (whether queued via `triage_complete` or `request_judgment`) back to investigation without declining or suppressing the external source ([D-PE4](../reference/policy-and-external-lifecycle.md#7-decision-ledger)). The progress witness `witness "build_deferred"` satisfies `statemap check` (`SM003`) and `statemap check --liveness` (`SM010`) on the `triaging -> awaiting_build_approval -> triaging` cycle by recording that every return to `triaging` requires an explicit human deferral decision, matching the existing `pr_action_executed` and `pr_action_rejected` witnesses in `pr_lifecycle`.
3. `from triaging on decline -> declined` (`effect DeclineTriaging`, `actor human`) — lets a human decline a pending `design` judgment request whose ticket is in `triaging` (normalizing `admitted` or external `""` to `triaging`, setting status `wontfix`/`closed`).

### 4.4 Submission rules, policy integration, and human resolution

- **One writer:** `(*Hub).CreateJudgmentRequest` and `(*Hub).DecideJudgmentRequest` (plus `(*Hub).DeferBuildTicket` for Gate 3 deferral) in `internal/hub/outbox_gates.go`. All canonical writes run under `MarkdownStore.mu` with `writeFileAtomic` before SQLite updates and SSE events.
- **Submission checks (`CreateJudgmentRequest`), in order:**
  1. **Principal check:** Caller must pass `policy.ActionGateTriage` (`gate:triage`), and principal kind must not be `poller`, `bridge`, `anonymous`, or `consumer` (`403 policy_denied`), preventing automated pollers from flooding `/outbox`.
  2. **Input validation:** `action` must be `"build"` or `"design"` (`400 invalid_judgment_request`); trimmed `summary` required and `<= model.MaxBodyBytes`; trimmed `recommendation` optional and `<= model.MaxBodyBytes`. Raw request body cap is `12*model.MaxBodyBytes + 4096` (matching `defect-verification`), decoded with `DisallowUnknownFields()`.
  3. **Ticket eligibility:** Must satisfy the same investigation eligibility as [§3.1](#31-pure-decision-vs-effectful-shell) (`triaging`, `admitted`, or external `""`; not `quarantined`; not terminal; not plain internal non-external), else `409 lifecycle_conflict`.
  4. **Explicit policy check (pure):** Evaluate the target gate (`gate:build` for `build`, `gate:design` for `design`) from canonical ticket attributes (including `DefectVerified` and `DesignApproved`):
     - If `dec.Effect == policy.EffectAllow`, refuse with `409 judgment_not_needed` naming the winning rule (for `build`, advise `flapboard policy triage-complete`; for `design`, note design is already permitted). If `action == "design"` and an approved `design` judgment already exists, return `409 judgment_already_approved`.
     - If `dec.Effect == policy.EffectDeny` and any winning `deny` rule is an **explicit** rule (not the built-in `default:gate3-unverified`), refuse with `403 policy_denied` naming that rule so explicit operator prohibitions cannot be bypassed by escalation ([D-TJ8](#7-decision-ledger)). Built-in `default:gate3-unverified` **is** allowed to submit a `build` judgment request.
  5. **Single-pending guard (inside store lock):** If any entry in `judgment-requests.yaml` has `status == "pending"`, refuse with `409 judgment_request_pending` naming the pending `JR-<N>` ID and action.
  6. **Atomic commit:** Allocate `JR-<max+1>`, set `requester = principal.ID`, append `status: pending`, atomically write `judgment-requests.yaml`, and (for `action == "build"`) atomically update `ticket.md` `lifecycle_state` to `awaiting_build_approval` via `EventRequestJudgment` while re-verifying ticket state inside the store lock. Update SQLite and emit `ticket.judgment_requested` carrying `{request_id, action, requester, from_lifecycle, to_lifecycle}` (omitting summary/recommendation text from the event payload, matching `ticket.defect_verified`).
- **Policy recognition of approved design (`internal/policy`, [D-TJ9](#7-decision-ledger)):**
  - Add `DesignApproved bool` (`json:"design_approved,omitempty"`) to `policy.Resource`.
  - In `Engine.Evaluate` for `ActionGateDesign` on untrusted external items: validate `externalSetting(res.Project, "design")` first (malformed settings still fail closed); if `res.DesignApproved` is true, return `RuleMatch{ID: "human-approved:design", Origin: "judgment-request", Effect: EffectAllow, Reason: "design work on this untrusted external item was explicitly approved by a human"}`. Explicit `deny` rules still win (`deny > require_human > allow`), and `DesignApproved` never affects `ActionGateBuild` or any publication gate.
  - In `handlePolicyExplain`: when `?ticket=<id>` is supplied, populate `res.DesignApproved` strictly from canonical `Hub.HasApprovedDesignJudgment(t.ID)` and ignore any `?design_approved=` query parameter; without a ticket, accept optional `?design_approved=true|false` (`400` on malformed boolean), mirroring `defect_verified`.
- **Human resolution (`DecideJudgmentRequest`, host-cookie `/outbox` only):**
  - Requires `status == "pending"` inside the store lock (`409` `ErrOutboxConflict` if already decided, preventing double-clicks/races).
  - Sets `decided_by` (from `outboxHumanActor(r)`), `decided_at`, and trimmed `decision_note` (`<= model.MaxBodyBytes`), writes `judgment-requests.yaml` atomically, applies the lifecycle transition when applicable, updates SQLite, and emits `ticket.judgment_decided` carrying `{request_id, action, outcome, decided_by, from_lifecycle, to_lifecycle}`:
    - **`approve` on `build`:** transitions `awaiting_build_approval -> building` (`EventApproveBuild`), also emitting `ticket.build_approved`.
    - **`approve` on `design`:** keeps `lifecycle_state` unchanged (`triaging`/`admitted`); `DesignApproved` becomes true on canonical read.
    - **`defer` on `build`:** transitions `awaiting_build_approval -> triaging` (`EventDeferBuild`); ticket status stays open.
    - **`defer` on `design`:** keeps `lifecycle_state` unchanged and ticket status open.
    - **`decline` on `build` or `design`:** transitions `awaiting_build_approval -> declined` or `triaging -> declined` (`EventDecline`), setting status to `wontfix` (or `closed`) and emitting `ticket.declined`.
  - Existing `ApproveBuildTicket` and `DeclineBuildTicket` (called by `/approve-build` and `/decline-build`) also resolve any pending `build` judgment request on the ticket to `approved` or `declined` inside the same flow so no orphan pending request remains.

### 4.5 HTTP routes, `/outbox` Web UI, and CLI

- **Agent JSON routes (`requireAuth`):**
  - `POST /v1/tickets/{id}/judgment-requests` -> `201 Created` `{"judgment_request": ..., "ticket": ...}` (redacting `requester` through `readGate` when unreadable).
  - `GET /v1/tickets/{id}/judgment-requests` -> `200 OK` `{"judgment_requests": [...]}` (`404` on unknown or out-of-scope ticket).
- **Host-cookie human `/outbox` routes (`requireWebAuth` + `requireHumanApproval` + CSRF guard; legacy `/ui/...` and SPA JSON `/v1/ui/...` mirrors):**
  - `POST /{ui,v1/ui}/outbox/tickets/{id}/judgment/{rid}/approve` (optional form fields `note`, `redirect`)
  - `POST /{ui,v1/ui}/outbox/tickets/{id}/judgment/{rid}/defer` (optional form fields `note` / `reason`, `redirect`)
  - `POST /{ui,v1/ui}/outbox/tickets/{id}/judgment/{rid}/decline` (optional form fields `reason` / `note`, `redirect`)
  - `POST /{ui,v1/ui}/outbox/tickets/{id}/defer-build` (optional form fields `reason`, `redirect` — allows deferring any Gate 3 `awaiting_build_approval` ticket back to `triaging`)
- **Outbox view model (`internal/server/server.go`, `internal/web/embed.go`) & React UI (`frontend/src/pages/OutboxPage.tsx`, `uiTypes.ts`):**
  - `outboxSelection` loads pending judgment requests via `Hub.ListPendingJudgmentRequests(wa.allowed)` before any cap, filters with `gate.allowsTicket`, attaches a pending `build` request onto the ticket's existing `BuildApprovalItems` `OutboxGateTicket` (new optional `JudgmentRequest *model.JudgmentRequest` field, avoiding duplicate cards for the same ticket), and collects pending `design` requests into `DesignJudgmentItems []web.OutboxGateTicket` (counted in `TotalPending` and the sidebar badge, with `JudgmentRequestsUnavailable bool` on query error).
  - On `OutboxPage.tsx`:
    - Gate 3 · Build Approval cards display the attached `JudgmentRequest` (action badge `BUILD`, requester, summary, recommendation) when present and expose **Approve Build**, **Defer**, and **Decline** (pointing at `/v1/ui/outbox/tickets/{id}/judgment/{rid}/{approve,defer,decline}` when `JudgmentRequest` is present, or `/approve-build`, `/defer-build`, `/decline-build` when absent).
    - A dedicated **Design Judgment** section renders `DesignJudgmentItems` with action badge `DESIGN`, requester, summary, recommendation, explicit copy stating that approving design authorizes design/roadmap work only and never build, and buttons **Approve Design**, **Defer**, and **Decline** (never **Approve Build**).
    - All buttons honor `HumanAuthenticated && !ReadOnly` and the existing single-flight busy state.
- **CLI (`internal/cli/policy.go`):**
  - `flapboard policy request-judgment <ticket> --action build|design --summary <text> [--recommendation <text>] [--ticket <id>] [--as <actor>] [--json] [--url <url>] [--token <token>]`.
  - Validates `--action` and non-empty `--summary` locally before sending the HTTP request, calls `dedicatedRouteSkewError` on bare `404`, and prints the created `JR-<N>` ID, action, and `/outbox` next step (or JSON under `--json`).
  - `flapboard policy explain` gains optional `--design-approved` for hypothetical queries without `--ticket`, matching `--defect-verified`.
  - Update the `default:gate3-unverified` remedy string in [`internal/policy/policy.go`](../../internal/policy/policy.go) to name `flapboard policy request-judgment` alongside `flapboard policy verify-defect`.

## 5. Version skew and rollback

| Client | Hub | Behavior |
| :--- | :--- | :--- |
| Newer CLI (`triage-complete` / `request-judgment`) | Older hub | Bare `404` -> CLI exits non-zero with `dedicatedRouteSkewError` upgrade hint; nothing written. |
| Older CLI | Newer hub | Unaffected; `ticket.md` frontmatter schema is unchanged and uses only existing `lifecycle_state` values. |
| Older hub (after rollback) | Canonical store written by newer hub | `ticket.md` (`building`, `awaiting_build_approval`, `triaging`) remains valid. `judgment-requests.yaml` is untouched by older binaries and survives ticket edits and moves. Pending `design` requests stayed in `triaging`/`admitted`, so an older hub never shows them as **Approve Build**. Extra `judgment_requests` SQLite table is ignored by older binaries and rebuilt by `flapboard reindex` on re-upgrade. |

Deploy the hub before workspace CLIs that invoke `triage-complete` or `request-judgment` ([`AGENTS.md`](../../AGENTS.md)). No bridge release or SQLite purge is needed on rollback for either part.

## 6. Build items and what done looks like

Split under F5 into two sequential required build items. Each item lands with unit and integration tests in the same commit and passes `uvx vantage-check` on every changed Markdown file:

### Item 1: `triage-routing` ([§3](#3-part-triage-routing-hub-triage_complete-and-gate-3-outcome-routing))

- **Hub (`internal/hub`):** `Hub.CompleteTriage`, `TriageCompleteResult`, `ErrTriageDenied`, `admitted`/`""`-on-external normalization, canonical-first write ordering with in-lock re-check against concurrent state races, and `ticket.triage_completed` event emission. Unit tests covering: verified defect -> `building`; `repair: label` bug -> `building`; feature / `repair: ask` -> `awaiting_build_approval`; unverified bug (`repair: verified`) -> `ErrTriageDenied` with zero disk write, zero event, and zero `/outbox` entry; malformed `defect-verification.md` fails closed; `quarantined`, `building`, `awaiting_build_approval`, terminal status, and plain internal tickets -> `ErrOutboxConflict`; concurrent `CompleteTriage` race lets exactly one succeed; host-human caller on `require_human` still routes to `awaiting_build_approval`.
- **Server (`internal/server`):** `POST /v1/tickets/{id}/triage-complete` with scope isolation (`404`), `gate:triage` enforcement (`403` for `viewer`/`reporter` bindings), `DisallowUnknownFields` (`400` on caller-supplied `auto_build`/`kind`), `200` with ticket+decision+transition, and `409 triage_denied` / `409 lifecycle_conflict`. Integration test confirming a routed `require_human` ticket appears in `GET /v1/ui/outbox` `BuildApprovalItems` and completes via `/v1/ui/outbox/tickets/{id}/approve-build`.
- **CLI & docs (`internal/cli`, `docs/reference/`):** `flapboard policy triage-complete` with text/`--json` output and bare-`404` skew error; unit/integration tests against an `httptest` hub; update [`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md) and [`policy-bindings.md`](../reference/policy-bindings.md) to document the shipped `triage-complete` route and CLI (keeping human judgment and trust history honestly marked unshipped).

### Item 2: `human-judgment` ([§4](#4-part-human-judgment-agent-human-judgment-requests-in-outbox), follows `triage-routing`)

- **Model, store & index (`internal/model`, `internal/store`, `internal/index`):** `JudgmentAction`, `JudgmentStatus`, `JudgmentRequest`, `<ticket-dir>/judgment-requests.yaml` atomic sidecar API, move/older-binary survival test (mirroring `TestDefectVerificationSidecarSurvivesTicketWrites`), and ephemeral `judgment_requests` SQLite table + `flapboard reindex` round-trip + pre-limit `ListPendingJudgmentRequests` query test.
- **State machine & policy (`docs/design/external-lifecycle.sm`, `internal/lifecycle`, `internal/policy`):** Add `request_judgment`, `defer_build` (with `witness "build_deferred"`), and `triaging + decline` transitions, regenerate `internal/lifecycle/lifecycle.go` (passing `statemap check`, `statemap check --liveness`, and `statemap gen --go --check`), add `policy.Resource.DesignApproved` and `human-approved:design` rule (verifying `DesignApproved` never grants `gate:build` or publication gates, explicit `deny` still wins, and malformed settings still fail closed), and update the `default:gate3-unverified` remedy text.
- **Hub & server (`internal/hub`, `internal/server`, `internal/web`):** `CreateJudgmentRequest`, `DecideJudgmentRequest`, `DeferBuildTicket`, `ListPendingJudgmentRequests`, `HasApprovedDesignJudgment`; agent routes `POST`/`GET /v1/tickets/{id}/judgment-requests` (testing `poller`/`bridge` refusal, `judgment_not_needed`, explicit-`deny` refusal, `default:gate3-unverified` allowed, single-pending `409`, redaction, and scope `404`); host-cookie `/outbox` routes (`approve`, `defer`, `decline`, `defer-build`) refusing bearer-only requests with `403 human_approval_required`; `handlePolicyExplain` canonical `design_approved` + hypothetical `?design_approved=`; `outboxSelectionFor` and `outboxPageData` wiring.
- **CLI, React UI & docs (`internal/cli`, `frontend/`, `docs/reference/`):** `flapboard policy request-judgment` + `policy explain --design-approved` + bare-`404` skew test; `OutboxPage.tsx` Gate 3 attached request + **Defer** + **Design Judgment** section with Vitest (`OutboxPage.test.tsx`) verifying `Approve Design` never posts to `approve-build`, read-only/unauthenticated disabling, and honest rendering; update [`docs/reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md), [`policy-action-defaults.md`](../reference/policy-action-defaults.md), and [`policy-bindings.md`](../reference/policy-bindings.md).

## 7. Decision Ledger

| ID | Ruling / Decision | Decider | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- | :--- |
| D-TJ1 | Split the filed request under F5 into two sequential required items: `triage-routing` (backend + CLI) followed by `human-judgment` (sidecar + index + statemap + policy + `/outbox` API/UI + CLI). | Designer (owner may overturn) | 2026-12-21 | [§2](#2-the-two-parts) | No |
| D-TJ2 | `POST /v1/tickets/{id}/triage-complete` never accepts caller-supplied `auto_build`, `kind`, or trust overrides; the hub evaluates canonical `gate:build` from stored ticket attributes and `defect-verification.md`, routing strictly on `dec.Effect` (`allow` -> `building`, `require_human` -> `awaiting_build_approval`, `deny` -> stay in investigation). | Designer (owner may overturn) | 2026-12-21 | [§3.1](#31-pure-decision-vs-effectful-shell) | No |
| D-TJ3 | `CompleteTriage` accepts `admitted` (written by `consider: allow` intake and `trusted_authors` promotion) and `""` on `ExternalRef != nil` tickets as synonyms of `triaging` for `lifecycle.Step`, while recording the real prior `LifecycleState` in `from_lifecycle` and refusing `quarantined` (`409`). | Designer (owner may overturn) | 2026-12-21 | [§3.1](#31-pure-decision-vs-effectful-shell) | No |
| D-TJ4 | Return `409 triage_denied` (with full `decision`, rationale, and remedy, and zero canonical write or event) when `gate:build` returns `EffectDeny`, distinguishing investigation holds from caller permission refusals (`403 policy_denied`) and successful transitions (`200`). | Designer (owner may overturn) | 2026-12-21 | [§3.3](#33-http-route) | No |
| D-TJ5 | Gate `build` and `design` human-judgment resolution through host-only `flapboard_human_session` cookie routes in `/outbox`, never through bearer-token `POST /v1/requests` responses; keep non-gate Q&A on comments and `POST /v1/requests`. | Constrained by Owner ([D-PE1](../reference/policy-and-external-lifecycle.md#7-decision-ledger), 2026-12-11; [D-PE4](../reference/policy-and-external-lifecycle.md#7-decision-ledger), 2026-12-14); mechanism by Designer (owner may overturn) | 2026-12-21 | [§4.1](#41-authority-boundary-and-requestable-actions) | No |
| D-TJ6 | Store judgment requests canonically in `<ticket-dir>/judgment-requests.yaml` (move-safe and untouched by older binaries) and mirror them into an ephemeral SQLite `judgment_requests` table rebuilt by `flapboard reindex` for pre-limit `/outbox` listing. | Designer (owner may overturn) | 2026-12-21 | [§4.2](#42-canonical-sidecar-and-ephemeral-sqlite-index) | No |
| D-TJ7 | Keep the 11 states in [`external-lifecycle.sm`](./external-lifecycle.sm) unchanged and add three transitions (`request_judgment` for `build`, `defer_build` returning `awaiting_build_approval -> triaging` with progress witness `witness "build_deferred"` for `statemap` cycle checks `SM003`/`SM010`, and `triaging + decline -> declined`); keep `design` judgment requests out of `awaiting_build_approval` so neither older hubs nor `/approve-build` can promote a design request into `building`. | Designer (owner may overturn) | 2026-12-21 | [§4.3](#43-verified-state-machine-additions-external-lifecyclesm) | No |
| D-TJ8 | Allow `build` judgment escalation when blocked by built-in `default:gate3-unverified`, refuse escalation when an explicit `PolicyRule` denies the action (`403`) or the gate already allows (`409 judgment_not_needed`), enforce at most one pending judgment request per ticket (`409`), and refuse `poller`/`bridge`/`anonymous`/`consumer` principals. | Designer (owner may overturn) | 2026-12-21 | [§4.4](#44-submission-rules-policy-integration-and-human-resolution) | No |
| D-TJ9 | Add `policy.Resource.DesignApproved` populated strictly from canonical approved `design` judgment records (with `?design_approved=` allowed only on hypothetical ticketless `policy explain`), granting `human-approved:design` for `gate:design` only and never affecting `gate:build` or publication gates. | Designer (owner may overturn) | 2026-12-21 | [§4.4](#44-submission-rules-policy-integration-and-human-resolution) | No |

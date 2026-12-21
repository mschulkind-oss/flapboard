---
title: "Hub Triage Completion, Gate 3 Outcome Routing, and Agent Human-Judgment Requests — Companion Build Plan"
status: accepted
stage: DECIDED
planning-actions: none
next: "Execute triage-routing (tr-1 through tr-3) first; then execute human-judgment (hj-1 through hj-6) and finish with Task vf-1"
depends-on:
  - triage-complete-and-human-judgment.md
tags: [plan, policy, external-lifecycle, gate3, outbox, triage]
summary: "Build plan for policy-driven triage completion followed by canonical, host-gated agent judgment requests in /outbox."
---

# Hub Triage Completion, Gate 3 Outcome Routing, and Agent Human-Judgment Requests — Companion Build Plan

**Status:** 2026-12-21. Implementation authorized against the decided design.
**Design:** [`triage-complete-and-human-judgment.md`](triage-complete-and-human-judgment.md), especially parts `triage-routing` ([§3](triage-complete-and-human-judgment.md#3-part-triage-routing-hub-triage_complete-and-gate-3-outcome-routing)) and `human-judgment` ([§4](triage-complete-and-human-judgment.md#4-part-human-judgment-agent-human-judgment-requests-in-outbox)).

> **Precedence.** The design owns all behavior, wire names, authority boundaries, storage choices, and compatibility rules. The current tree owns file locations and helper shapes; cosmetic drift may move implementation, but must not reopen a decision. Keep Part 1 independently shippable, and do not start Part 2 until Part 1's HTTP route, CLI, tests, and reference documentation pass together.

## Build Boundaries

- Part `triage-routing` is backend + CLI + reference docs only. It changes neither canonical schemas nor [`external-lifecycle.sm`](./external-lifecycle.sm), adds no SQLite table, and leaves `frontend/` untouched.
- Part `human-judgment` is additive and follows `triage-routing`. Keep `judgment-requests.yaml` outside typed `ticket.md` frontmatter, preserve the 11 existing lifecycle states, and keep `design` requests out of `awaiting_build_approval`.
- Canonical Markdown is always written under the store mutex before SQLite and SSE updates. A denied decision or failed canonical write must not emit an index event or pub/sub notification.
- `gate:build` is routed strictly on `Decision.Effect`, not `Decision.Allowed`; a host human's `require_human` decision still queues explicit Gate 3 approval.
- Human judgment resolution remains host-cookie-only. Bearer-token requests and general `POST /v1/requests` responses never satisfy the `/outbox` human gate.
- Preserve version skew: new CLI verbs detect a bare older-hub `404`; old binaries must ignore and preserve `judgment-requests.yaml`; do not require a bridge route or frontmatter value that old binaries reject.

## Task Map

| Task | Part | Delivers |
| :--- | :--- | :--- |
| `tr-1` | `triage-routing` | Pure routing decision, sole hub writer, canonical-first transition, and event |
| `tr-2` | `triage-routing` | Scoped HTTP route and existing-outbox integration |
| `tr-3` | `triage-routing` | CLI verb and shipped reference-doc updates |
| `hj-1` | `human-judgment` | Judgment model and canonical ticket sidecar |
| `hj-2` | `human-judgment` | Ephemeral SQLite projection and reindex/move parity |
| `hj-3` | `human-judgment` | Statemap transitions and design-approval policy |
| `hj-4` | `human-judgment` | Hub submission/resolution writers and lifecycle/event integration |
| `hj-5` | `human-judgment` | Agent routes, host-cookie outbox routes, and outbox view model |
| `hj-6` | `human-judgment` | CLI, React cards, and shipped reference-doc updates |
| `vf-1` | both | Combined compatibility and verification pass |

## Current-tree anchors

- The lifecycle already declares `triage_complete`, `IsAutoBuildAllowed`, and `RequiresBuildApproval`; Part 1 must wire those existing generated transitions rather than modify or regenerate the machine.
- Canonical Gate 3 evaluation currently has its reusable resource shape in `internal/server/policy_api.go`'s ticket-backed policy explain. Factor a shared pure resource builder if needed so hub triage and explain cannot drift; caller-supplied request attributes must never enter that mapping.
- Existing Gate 3 outbox selection is in `internal/server/server.go`, with `web.OutboxData.BuildApprovalItems` and the React page in `frontend/src/pages/OutboxPage.tsx`. Extend these additively; do not replace their established cap, authorization, or single-flight behavior.
- The index is currently schema version `25`. Task hj-2 must update every schema-version expectation, rebuild migration behavior, and live-move transaction in the same change; treating the table as independently created would leave clean open/reindex tests inconsistent.
- Reuse the sidecar survival coverage in `internal/store/store_test.go` and the Gate 3 host-cookie coverage in `internal/server/outbox_gates_test.go` as regression anchors. New judgment APIs should add focused tests beside those surfaces rather than weakening the existing tests.

## Tasks

### Task tr-1: Build canonical Gate 3 triage-routing in the hub

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Change:** Add the triage outcome result and denial/conflict types in `internal/hub/outbox_gates.go`; make `(*Hub).CompleteTriage` the only writer for `triage_complete`.
  - Load the authoritative ticket, canonical `defect-verification.md`, and caller principal; derive `policy.Resource` exactly like `handlePolicyExplain` and evaluate `policy.ActionGateBuild`.
  - Normalize eligible `triaging`, `admitted`, and external `""` lifecycle values to `lifecycle.StateTriaging` only for `lifecycle.Step`. Preserve the actual prior value as `from_lifecycle`. Refuse terminal tickets, quarantined or other progressed lifecycle values, and plain internal tickets with `ErrOutboxConflict`.
  - Route `EffectAllow` through `EventTriageComplete` with `AutoBuild: true`, route `EffectRequireHuman` with `AutoBuild: false`, and return `ErrTriageDenied` without any write or event for `EffectDeny`.
  - For a transitioning outcome, use `store.UpdateTicket` and re-check the current lifecycle/status inside its mutex callback. Commit `ticket.md` first; only then call `index.UpsertTicketAndEvent` for `ticket.triage_completed` with minimal transition and policy metadata. Match the existing reindex hint on post-canonical index failure.
- **Tests first:** Add focused `internal/hub` tests before the implementation for `allow`, `require_human`, `deny`, malformed verification, lifecycle eligibility, authoritative principal behavior, and the in-lock race. The race test must prove exactly one of two competing completions succeeds.
- **Fences:** `internal/hub/outbox_gates.go`, new or existing focused hub test files, and only existing model/policy/store/index seams needed by the behavior.
- **Criteria:**
  - **c1:** Verified defects and `repair: label` bugs route to `building`; `repair: ask`/feature outcomes route to `awaiting_build_approval`; `EffectDeny` writes neither disk nor event and leaves the ticket in investigation.
  - **c2:** A malformed defect-verification sidecar fails closed; quarantined, progressed, terminal, and plain-internal tickets return `ErrOutboxConflict`.
  - **c3:** A host-human principal receiving `require_human` still routes to `awaiting_build_approval`, and a concurrent completion emits at most one event.
  - **c4:** Focused `go test` for the added hub cases passes with `-race`.

### Task tr-2: Expose triage completion through the scoped HTTP route

- **After:** tr-1
- **Seat:** build
- **Waits on questions:** none
- **Change:** Register `POST /v1/tickets/{id}/triage-complete` in `internal/server` and invoke it through `requireAuth`.
  - Resolve the authoritative principal and ticket scope before policy; unknown or cross-project tickets remain `404`. Enforce `gate:triage` before calling `Hub.CompleteTriage`, so viewer/reporter callers receive `403 policy_denied`.
  - Accept an empty body or `{}` only, capped at 4 KiB, and use `DisallowUnknownFields`; reject caller-supplied `auto_build`, `kind`, trust, or other fields with `400 invalid_json`.
  - Return `200` with sanitized ticket, decision, and truthful from/to transition fields. Map `ErrTriageDenied` to `409 triage_denied` with rationale, remedy, decision, and sanitized ticket; map eligibility/race errors to `409 lifecycle_conflict`.
- **Tests first:** Add server tests for route scope isolation, `gate:triage` denial, unknown JSON fields, all three policy outcomes, and error mappings. Add an integration assertion that a `require_human` response appears in `GET /v1/ui/outbox` under `BuildApprovalItems` and can still complete through the existing approve-build route.
- **Fences:** `internal/server/server.go`, `internal/server/policy_api.go` or a narrowly owned route file, focused route/integration tests, and `internal/server/outbox_gates.go` only if route registration uses that file.
- **Criteria:**
  - **c1:** The route returns the settled `200` and `409` shapes and never accepts policy overrides from JSON.
  - **c2:** Out-of-scope and denied callers cannot distinguish hidden tickets, and existing `/v1/ui/outbox` approval behavior remains intact.
  - **c3:** Focused `go test -race ./internal/server` cases for triage completion and outbox integration pass.

### Task tr-3: Add `flapboard policy triage-complete` and document Part 1

- **After:** tr-2
- **Seat:** build
- **Waits on questions:** none
- **Change:** Extend `internal/cli/policy.go` and its usage with `flapboard policy triage-complete <ticket> [--ticket <id>] [--as <actor>] [--json] [--url <url>] [--token <token>]`.
  - Validate exactly one ticket ID, post `{}`, translate a bare older-hub `404` with `dedicatedRouteSkewError`, and print JSON unchanged under `--json`.
  - Text output names the ticket, real lifecycle transition, winning rule/origin, and concrete next step. A `409 triage_denied` exits non-zero and prints the rationale/remedy instead of being reported as a successful queue.
  - Update `docs/reference/policy-and-external-lifecycle.md` and `policy-bindings.md` to mark Part 1 shipped, including route, CLI, `gate:triage` authority, `gate:build` outcome mapping, and zero-write denial behavior. Keep trust history and human judgment honestly marked unshipped until Part 2 lands.
- **Tests first:** Add CLI parser/output tests and an `httptest` case for success, structured denial, and bare-`404` skew behavior before implementation.
- **Fences:** `internal/cli/policy.go`, focused `internal/cli` tests, `docs/reference/policy-and-external-lifecycle.md`, and `docs/reference/policy-bindings.md`.
- **Criteria:**
  - **c1:** Positional/flag ticket selection, text/JSON output, denied exit, and older-hub skew hints match the design.
  - **c2:** Reference docs describe only the actually shipped `triage-routing` behavior and do not claim judgment requests are available.
  - **c3:** Focused CLI tests pass; changed Markdown passes `uvx vantage-check`.

### Task hj-1: Add the judgment-request model and canonical sidecar store

- **After:** tr-3
- **Seat:** build
- **Waits on questions:** none
- **Change:** Add `model.JudgmentAction`, `model.JudgmentStatus`, and `model.JudgmentRequest` with the exact YAML/JSON fields and validation constraints in [design §4.2](triage-complete-and-human-judgment.md#42-canonical-sidecar-and-ephemeral-sqlite-index). Summary is required and both summary/recommendation are bounded by `model.MaxBodyBytes`.
  - Implement store read/append/resolve APIs for `<ticket-dir>/judgment-requests.yaml`. Records are oldest-first, IDs are sequential per ticket (`JR-1`, …), the file is atomically written, malformed YAML fails closed, and an absent file is an empty list.
  - Do not add the sidecar to `ticket.md`; ensure normal updates, slug renames, and `MoveTicketIf` preserve it by moving the containing directory unchanged.
- **Tests first:** Add model validation and store round-trip tests, including malformed sidecar, no ID reuse, ticket move, and survival across an older-style ticket rewrite path (parallel to the defect-verification sidecar survival test).
- **Fences:** `internal/model`, `internal/store`, their focused tests, and the existing ticket-bundle/move seams used to carry the sidecar during canonical scans.
- **Criteria:**
  - **c1:** Canonical records round-trip with sequential stable IDs, terminal resolution fields, and deterministic oldest-first order.
  - **c2:** Unknown action/status or oversized/blank text fails closed; malformed files return an error rather than an empty history.
  - **c3:** Ticket writes and moves preserve the sidecar, including old-binary-style rewrites that do not know it.
  - **c4:** Focused `go test -race` for `internal/model` and `internal/store` judgment cases passes.

### Task hj-2: Project judgment requests into the ephemeral SQLite index

- **After:** hj-1
- **Seat:** build
- **Waits on questions:** none
- **Change:** Extend `store.TicketBundle`/`LoadAll` to carry canonical judgment records and bump the ephemeral index schema as required by the current schema version. Add `judgment_requests` with the designed columns and pending partial index.
  - Rebuild it fully during `Index.Rebuild`; support live upsert/decision updates and rekey the table atomically when `MoveTicketIf` changes project or canonical ID.
  - Add `ListPendingJudgmentRequests(projects []string)` using `status = 'pending'`, oldest requested time first (then ticket ID and request ID), with no limit applied before filtering or ordering.
- **Tests first:** Add index tests for sidecar rebuild parity, live resolution, move rekeying, and a pending queue larger than the outbox cap to prove selection happens before any UI limit.
- **Fences:** `internal/store` bundle loading, `internal/index/index.go` and focused index tests, plus hub move integration only where live index rekeying requires it.
- **Criteria:**
  - **c1:** Delete-and-reindex restores every judgment row from canonical Markdown-equivalent sidecars.
  - **c2:** Live create, resolve, and move operations equal post-reindex state; no foreign-key cascade or stale old ID remains.
  - **c3:** Pending listing is deterministic, project-scoped, and not starved by an earlier cap.
  - **c4:** Focused `go test -race ./internal/index` cases pass.

### Task hj-3: Add additive lifecycle transitions and design-approval policy

- **After:** hj-1
- **Seat:** build
- **Waits on questions:** none
- **Change:** Update [`external-lifecycle.sm`](./external-lifecycle.sm) with `request_judgment`, `defer_build` (carrying `witness "build_deferred"` on `from awaiting_build_approval on defer_build -> triaging` to satisfy `statemap` cycle checks `SM003`/`SM010`), and the `triaging + decline -> declined` transition from [design §4.3](triage-complete-and-human-judgment.md#43-verified-state-machine-additions-external-lifecyclesm). Add only those transitions; keep all 11 existing states unchanged.
  - Add the required handler inputs/outputs and regenerate `internal/lifecycle/lifecycle.go` with the repository's statemap tooling. Implement the generated handlers in `hubLifecycleHandlers` without moving design requests into `awaiting_build_approval`.
  - Add `policy.Resource.DesignApproved` (preserving it in `normalizeResource`), `(*Hub).HasApprovedDesignJudgment` in `internal/hub/outbox_gates.go` (reading canonical `store.GetJudgmentRequests`), and the ticketless `design_approved` explain input. For ticket-backed explain, populate `DesignApproved` canonically from `Hub.HasApprovedDesignJudgment`; for `gate:design` only, return `human-approved:design` when an approved design judgment exists, after explicit deny/require-human precedence and external-setting validation. Never let `DesignApproved` affect `gate:build` or publication gates.
  - Update the Gate 3 unverified remedy to name `flapboard policy request-judgment` alongside `verify-defect`.
- **Tests first:** Add lifecycle transition tests and policy tests covering explicit deny precedence, malformed external settings, approved design only, no build authority, and canonical ticket-backed versus hypothetical explain input.
- **Fences:** `docs/design/external-lifecycle.sm`, generated `internal/lifecycle/lifecycle.go`, `internal/lifecycle` tests, `internal/hub/outbox_gates.go`, `internal/policy`, `internal/server/policy_api.go`, and their focused tests.
- **Criteria:**
  - **c1:** `statemap check`, `statemap check --liveness`, and `statemap gen --go --check` pass, with `witness "build_deferred"` on `defer_build` and exactly the three designed additive transition effects.
  - **c2:** Build requests can enter `awaiting_build_approval`; design requests do not; deferral returns Gate 3 to `triaging`; decline from triage is terminal.
  - **c3:** `DesignApproved` grants `gate:design` only and cannot override explicit `deny`, malformed settings, `gate:build`, reply, publish, or close authority.
  - **c4:** Focused lifecycle, policy, and explain tests pass with `-race`.

### Task hj-4: Implement judgment submission and human resolution writers in the hub

- **After:** hj-2, hj-3
- **Seat:** build
- **Waits on questions:** none
- **Change:** Add `CreateJudgmentRequest`, `DecideJudgmentRequest`, `ListPendingJudgmentRequests`, and `DeferBuildTicket` in `internal/hub/outbox_gates.go` (reusing `HasApprovedDesignJudgment` from `hj-3`).
  - Submission validates principal kind and `gate:triage`, action/text bounds, investigation eligibility, and target-gate policy in the settled order. Refuse already-allowed actions, explicit deny rules, and an existing pending request; permit the built-in unverified-defect denial to escalate.
  - Under the store lock, allocate a request, atomically write the sidecar, and for `build` only commit the lifecycle transition. Re-check ticket state and pending status inside the lock. Then update SQLite and publish `ticket.judgment_requested` without summary/recommendation text.
  - Resolution must require `pending`, record authoritative human attribution/note/time, apply the approve/defer/decline transition for that action, then update SQLite and publish minimal `ticket.judgment_decided` plus the established approval/decline event. Existing approve-build and decline-build flows must resolve a matching pending build request in the same operation, preventing orphan requests.
- **Tests first:** Add hub tests for each allowed/refused submission branch, single-pending race, action-specific lifecycle outcomes, exact authoritative attribution, no-write policy refusals, canonical-before-index fault behavior, and existing approve/decline integration.
- **Fences:** `internal/hub/outbox_gates.go`, hub/store/index writer seams used by the new APIs, and focused hub tests.
- **Criteria:**
  - **c1:** Poller/bridge/anonymous/consumer principals, explicit denies, already-needed/no-need cases, ineligible lifecycle values, and a second pending request fail with the designed typed outcomes and no partial canonical write.
  - **c2:** Approved build reaches `building`; deferred build returns to `triaging`; declined build/design reaches `declined`; approved/deferred design leaves investigation lifecycle unchanged but an approved design is recognized by policy.
  - **c3:** Existing approve/decline handlers cannot leave a pending request, races decide or create at most once, and events contain no restricted free text.
  - **c4:** Focused `go test -race ./internal/hub` judgment cases pass.

### Task hj-5: Wire agent JSON and host-only outbox routes plus view models

- **After:** hj-4
- **Seat:** build
- **Waits on questions:** none
- **Change:** Add additive `POST` and `GET /v1/tickets/{id}/judgment-requests` under bearer/human `requireAuth` semantics, with scope isolation and sanitized responses in `internal/server`.
  - Add host-cookie `/{ui,v1/ui}/outbox/tickets/{id}/judgment/{rid}/{approve,defer,decline}` and `/defer-build` routes. Require `requireWebAuth`, `requireHumanApproval`, same-origin CSRF, and writable mode. Bearer-only resolution must return `403 human_approval_required`.
  - Add pending build request details to the existing Gate 3 `OutboxGateTicket` without duplicating its card. Add a separate `DesignJudgmentItems` collection, count it in `TotalPending`/sidebar badges, and expose `JudgmentRequestsUnavailable` rather than rendering `0` on query failure. Query pending requests before any cap and filter each ticket with the existing read gate.
  - Preserve legacy route mirrors and existing approve-build/decline-build contracts; extend the view model additively so older clients can continue reading it.
- **Tests first:** Add route tests for `poller`/bridge refusal, no-need/explicit-deny/pending errors, scope `404`, requester redaction, strict host-cookie authorization, CSRF, readonly mode, and single-card collection behavior. Add an integration test for agent submission followed by `/outbox` human resolution.
- **Fences:** `internal/server/policy_api.go`, `internal/server/outbox_gates.go`, `internal/server/server.go`, `internal/server/ui_api.go`, `internal/web`, and focused server/web tests.
- **Criteria:**
  - **c1:** Agent request creation/listing and all host resolution routes return the settled status/error shapes without leaking hidden text or principals.
  - **c2:** A build request augments, rather than duplicates, its Gate 3 card; design requests render in their own collection and count honestly; query failure is unavailable, not zero.
  - **c3:** Bearer-only or cross-origin resolution fails, while a host session can approve, defer, or decline exactly once.
  - **c4:** Focused `go test -race ./internal/server ./internal/web` cases pass.

### Task hj-6: Finish CLI, React outbox controls, and Part 2 reference docs

- **After:** hj-5
- **Seat:** build
- **Waits on questions:** none
- **Change:** Extend `internal/cli/policy.go` with `policy request-judgment` and hypothetical `policy explain --design-approved`.
  - Locally validate `build|design`, required summary, positional/flag ID, and recommendation; post the JSON request, use `dedicatedRouteSkewError` on a bare `404`, and print the created `JR-N` and `/outbox` next step or JSON.
  - In `frontend/src/pages/OutboxPage.tsx` and typed UI data, attach judgment details to Gate 3 cards and add **Defer**. Add a distinct **Design Judgment** section and **Approve Design** action whose copy explicitly says design/roadmap authority never grants build authority. Route actions to the judgment endpoints when a request is attached and existing endpoints when it is not; preserve single-flight state and disable all controls unless human-authenticated and writable.
  - Update `docs/reference/policy-and-external-lifecycle.md`, `policy-action-defaults.md`, and `policy-bindings.md` for the shipped sidecar, policy rule, routes, CLI, outbox authority, and deferral behavior.
- **Tests first:** Add CLI `httptest` cases for validation, success, API errors, and skew. Extend `OutboxPage.test.tsx` to prove build/design cards choose the correct endpoint, `Approve Design` never calls `approve-build`, and unauthenticated/read-only controls are disabled. Add stories covering attached build and standalone design judgments.
- **Fences:** `internal/cli/policy.go`, focused CLI tests, `frontend/src/pages/OutboxPage.tsx`, `frontend/src/pages/OutboxPage.test.tsx`, its stories/types/styles as needed, and the three named reference documents.
- **Criteria:**
  - **c1:** CLI request creation and `--design-approved` explain behavior match the design, including older-hub skew diagnostics.
  - **c2:** Gate 3 and design judgment UI present action-specific copy and endpoints; no design action posts to an existing build-approval route.
  - **c3:** Focused CLI tests, `just frontend-check`, and `just storybook-build` pass; changed Markdown passes `uvx vantage-check`.

### Task vf-1: Verify combined parts, compatibility, and honest documentation

- **After:** tr-3, hj-6
- **Seat:** verify
- **Waits on questions:** none
- **Change:** Join and inspect the two parts as one candidate without broadening scope. Verify these end-to-end paths:
  1. admitted or external-empty ticket -> canonical `gate:build` -> `building` or existing Gate 3 `/outbox` card;
  2. unverified defect -> judgment request -> pending request -> host approval -> build;
  3. feature/design proposal -> design request -> host design approval -> `gate:design` allow but `gate:build` unchanged;
  4. defer and decline action-specific lifecycle routing;
  5. ticket move and `flapboard reindex` preserve and reproduce judgment state;
  6. older-hub/newer-CLI bare `404` handling, and older-binary survival of the sidecar.
  - Run the task-owned focused race tests plus `statemap check`, generated-code check, `just frontend-check`, `just storybook-build`, and `uvx vantage-check` on every changed Markdown file. Leave repository-wide regression execution to the landing gate unless the build actually touches code outside the focused package graph.
  - Review all payloads and event redaction, confirm no restricted summary/recommendation/decision text is published, and compare shipped docs to the routes, flags, state transitions, and storage that exist.
- **Fences:** verification only; production edits are allowed only to correct failures within a preceding task's fences.
- **Criteria:**
  - **c1:** All six combined paths produce the documented state, response, index, UI, and event results.
  - **c2:** Deleting the ephemeral database and reindexing reconstructs the same pending/decided request state; moves preserve history and no old IDs remain indexed.
  - **c3:** All named targeted checks pass, no deny/refusal path writes canonical or index state, and no API/CLI path accidentally grants host-human authority from a bearer token.

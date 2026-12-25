---
title: "Ticket Dependency Graphs: Human Requests and Responses"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 356de6f
covers:
  - internal/model/model.go
  - internal/policy/policy.go
  - internal/store/store.go
  - internal/index/index.go
  - internal/hub/hub.go
  - internal/hub/bridge.go
  - internal/server/server.go
  - internal/server/policy_api.go
  - internal/cli/cli.go
tags: [human-requests, responses, policy, fulfillment, sidecars]
summary: "Write-once human request and response records, dedicated HTTP routes, fulfillment-guarded resolution, shipped request:maintain fallback, redaction, CLI flags, and rollback behavior."
---

# Ticket Dependency Graphs: Human Requests and Responses

**Status:** Verified 2026-12-19 against `356de6f`.

A human request is an ordinary ticket in an adopted non-`inbox` project paired with a write-once `request.yaml` record asking a person for a **decision** or **approval**. Answers are ordinary internal comments paired with write-once response records keyed by each comment's [ULID](https://github.com/ulid/spec). Requests participate directly in dependency graphs without adding a new ticket kind, dashboard, or human-authority bypass.

## End-to-End Flow

1. **File the request** in an adopted managed project (not `inbox`, and not `--siding`/`--external`):

   ```sh
   flapboard file --project tillr --kind task --title "Approve v2 cutover" \
     --request approval --body-file cutover.md
   ```

   `--request decision` or `--request approval` calls `POST /v1/requests` and skips the ordinary pre-file duplicate check.
2. **Inspect the person's ordinary project queue:** `flapboard list --project <slug>` marks request tickets with `[request: approval, no response yet]` or `[request: approval, latest: granted]`, and `flapboard show <id>` prints a `Request:` line and `[response: <outcome> by <respondent>]` on response comments. `--json` passes `request` and `response` blocks through unchanged.
3. **Record the human's answer** under the recording agent's identity:

   ```sh
   flapboard comment TILLR-42 --response granted --respondent matt --body "Approved after review."
   ```

   `--response` calls `POST /v1/tickets/{id}/responses`. `--respondent` is required (non-empty) and validated locally before any HTTP call; `--respondent` alone without `--response` is refused. `--edit`, `--public`, and `--close-issue` cannot combine with `--response`.
4. **Resolve once fulfilled:** Recording a response never changes ticket status. Setting `status: resolved` succeeds only when `latest_outcome` fulfills the request (`answered` for `decision`, `granted` for `approval`); otherwise the hub returns `409 request_unfulfilled`. Other statuses (including `wontfix` after a refusal) are unrestricted, and a later `refused` or `changes_requested` response does not automatically reopen an already-resolved ticket.

## Record Files, Write Ordering, and Lifecycle

Each record is written once atomically and never rewritten:

- **`<ticket dir>/request.yaml`:** Contains `type` (`decision` or `approval`), hub-set `requester` (authenticated principal ID from `principalFromRequest`), and `filed_at`. The request type is fixed on filing so an approval cannot be downgraded to a decision after a refusal.
- **`<ticket dir>/responses/<comment ULID>.yaml`:** Contains `outcome`, required free-text `respondent` (the recorder's statement of who answered, not an authenticated identity), and hub-set `recorder` (authenticated principal ID). The comment `author` remains the display actor.

Valid outcomes by request type:

| Request type | Allowed outcomes | Fulfills `resolved`? |
| :--- | :--- | :--- |
| `decision` | `answered` | Yes (`answered`, including a "no" decision) |
| `approval` | `granted`, `refused`, `changes_requested` | Only `granted` |

Persistence and lifecycle guarantees:

- **Write-before-Markdown ordering:** Under `MarkdownStore.mu`, the hub writes `request.yaml` before `ticket.md` and `responses/<ULID>.yaml` before the `<timestamp>-<comment ID>-<ULID>.md` comment file. A crash between the two writes leaves an orphan sidecar and no ticket or comment, so a failed write never produces an ordinary ticket or comment that was meant to be a request or response.
- **Orphan safety:** `LoadAll` and `readTicketDir` ignore `request.yaml` in any directory without `ticket.md` and ignore any response YAML whose ULID matches no comment file. Because every daemon counts every ticket directory when allocating the next sequence number and generates a fresh ULID per comment file, orphan records never attach to unrelated tickets or comments.
- **`latest_outcome` derivation:** Never persisted in YAML; derived on every read from the response belonging to the comment with the **highest parsed comment sequence number** (`c7` beats `c6`), never creation timestamps (which truncate to whole seconds).
- **Moves, reindex, and bridges:** Moving a ticket renames the entire ticket directory, preserving `request.yaml`, `responses/`, and comment sequence numbers and ULIDs. `flapboard reindex` rebuilds request and response blocks from disk. Bridge sync payloads (`BridgeTicketPayload`, `BridgeCommentPayload` in `internal/model/model.go` and `internal/hub/bridge.go`) intentionally omit request and response records; a bridged copy is an ordinary ticket.

## Dedicated Routes and Reserved Keys

Requests and responses are written exclusively through two dedicated routes:

| Route | Purpose | Policy action |
| :--- | :--- | :--- |
| `POST /v1/requests` | Ordinary ticket-create body plus `type` | `ticket:file` |
| `POST /v1/tickets/{id}/responses` | Ordinary comment body plus `outcome` and `respondent` | `ticket:comment` |

Guardrails enforced before decoding or writing:

- Ordinary create (`POST /v1/tickets`) and comment (`POST /v1/tickets/{id}/comments`) routes reject any body containing top-level keys `request`, `response`, `requester`, or `recorder` with `400 reserved_key` naming the dedicated route.
- Both dedicated routes also reject caller-supplied reserved keys (`requester`, `recorder`, `request`, `response`) with `400 reserved_key` because `requester` and `recorder` are strictly hub-owned.
- Filing a request in `inbox` (or empty project) returns `400 create_failed`.
- Recording a response on a ticket without `request.yaml`, or with non-internal visibility (such as `public`), returns `400 response_failed`.

## Request Maintenance (`request:maintain`)

The `request:maintain` policy action (`internal/policy/policy.go`) and its HTTP fallback in `enforceUpdateTicketPolicy` (`internal/server/policy_api.go`) let an authorized requester keep their own request current without blanket write access to the recipient's project:

- **Fallback-only evaluation on one route:** `PATCH /v1/tickets/{id}` evaluates `ticket:update` first. Only when `ticket:update` refuses does `enforceUpdateTicketPolicy` fall back to `request:maintain`, and only when all of these hold:
  - The ticket has a non-empty `requester` and the caller is a binding principal whose principal ID equals `ticket.Request.Requester`.
  - The JSON request body has at least one top-level key and **every** present top-level key (tested by key presence, even if `null` or empty) is one of the ten request fields: `title`, `slug`, `body`, `status`, `priority`, `severity`, `add_labels`, `remove_labels`, `add_topics`, `remove_topics`.
- **No leakage to other keys or routes:** Any other key (such as `add_depends_on`, `add_watchers`, `add_excluded_targets`, `follow_up_of`, `draft`, `reping`, or `reping_targets`) skips the fallback so the `ticket:update` refusal stands for the entire request. Comment edits/resolution, watcher changes, acknowledgments, PR actions, and moves never evaluate `request:maintain`. Non-binding principals keep their existing `ticket:update` checks unchanged.
- **Eligibility and rule precedence:** Only a `reporter` or `maintainer` binding pair on the ticket's project with `principal.ID == Resource.Requester` passes the eligibility gate (`internal/policy/policy.go`). Without both, `request:maintain` is denied before weighing rule effects (even if a `require_human` rule matched a human principal). No configured `allow` rule (`request:maintain`, `ticket:update`, or `*`) and no built-in default grants it. Explicit `deny` and `require_human` rules naming `request:maintain`, `ticket:update`, or `*` constrain eligible callers identically to `ticket:update`, so a requester never bypasses an explicit restriction. Exactly one audit decision is recorded per request.

## Scope, Redaction, and Authority Boundary

- **Identity redaction:** Every API response carrying a `request` or `response` block—including list, show, graph nodes, and write routes returning a ticket or comment—passes through `readGate`, which copies the block and blanks `requester` or `recorder` whenever the viewer cannot read that principal as an actor. Because every stored record carries both identities, an empty value in JSON means withheld. `respondent` is free text like the comment body and is not blanked.
- **Never grants human authority:** Recording a human response never sets `Principal.IsHuman`, never satisfies `require_human`, never approves an `/outbox` item or policy proposal, never sets `approved_by`, and never enters a public publish queue (responses are always internal).

## Version Skew and Rollback

- **Older daemon routes:** An older daemon lacks `POST /v1/requests` and `POST /v1/tickets/{id}/responses`, returns a plain `404` with no error code, and writes nothing. The CLI reports client/server version skew with an upgrade hint (`...; nothing was written`) and never falls back to ordinary create or comment routes.
- **Older daemon storage:** Older daemons read only `ticket.md` and `comments/*.md` and ignore and never rewrite `request.yaml` or `responses/*.yaml`. Rolling back and forward loses zero request data. Because `latest_outcome` is derived on read, a request marked `resolved` under an older daemon without a fulfilling response remains visible with its real (possibly empty) `latest_outcome` and classifies as `unconfirmed` fulfillment rather than `fulfilled`.

## Bridge Wire Contract: Derived Fields and Response Events

- **Derived ticket fields:** Ticket responses (`GET /v1/tickets/{id}`, list, write routes, and graph nodes) carry `self_filed` and `all_dependencies_fulfilled`, both derived server-side. `self_filed` is true when the canonical requester's project (or the reporter's, when no requester project applies) equals the ticket's project, and is computed before request redaction. `all_dependencies_fulfilled` is true only when every direct prerequisite is `fulfilled`; an empty set is true. `wontfix` is not fulfilled. A dangling, ambiguous, load-failed, or non-fulfilled prerequisite makes it false. Prerequisites the viewer cannot read still count, but their IDs, counts, and statuses are never disclosed.
- **Graph nodes:** Each node carries the same `human_rank` (when set), `self_filed`, and `all_dependencies_fulfilled` as the ticket route, so a graph read and a ticket read agree for one viewer.
- **`ticket.response_recorded` payload:** Emitted once per recorded response, before any `ticket.status_changed`. Payload keys: `ticket_id`, `display_id`, `project`, `request_type`, `outcome`, `comment_id`, and the resulting `status`. It carries no orchestrator, run, item, or lane fields.
- **Additive compatibility:** Both derived fields are additive. Older clients decode tickets and graphs that include them and ignore unknown keys.

## What This Page Does Not Cover

- Read-gate principal derivation lives in [`read-gate-and-web-aggregates.md`](./read-gate-and-web-aggregates.md).
- Five-state fulfillment classification and downstream events when a request resolves live in [`fulfillment-events-and-subscriptions.md`](./fulfillment-events-and-subscriptions.md).
- Approved `(project, role)` token bindings live in [`policy-bindings.md`](../policy-bindings.md).

## Current Values

Verified at `e9384a7`. This table owns human-request file paths, outcome enums, routes, error codes, and `request:maintain` constants for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Request and response sidecar paths | `<ticket dir>/request.yaml`, `<ticket dir>/responses/<comment ULID>.yaml` | `internal/store/store.go` |
| Request types & fulfilling outcomes | `decision` (`answered`); `approval` (`granted`, plus non-fulfilling `refused`, `changes_requested`) | `RequestFulfilled` (`internal/model/model.go`) |
| Dedicated write routes | `POST /v1/requests`, `POST /v1/tickets/{id}/responses` | `registerRoutes` (`internal/server/server.go`) |
| Reserved top-level body keys | `request`, `response`, `requester`, `recorder` -> `400 reserved_key` | `rejectReservedKeys` (`internal/server/server.go`) |
| Unfulfilled resolution refusal | `409` (`request_unfulfilled`) | `ErrRequestUnfulfilled` (`internal/hub/hub.go`, `internal/server/server.go`) |
| `request:maintain` policy action & alias | `request:maintain` (alias `maintain_request`; eligible only for `reporter`/`maintainer` pair matching `requester`) | `internal/policy/policy.go` |
| `request:maintain` allowed `PATCH` fields | `title`, `slug`, `body`, `status`, `priority`, `severity`, `add_labels`, `remove_labels`, `add_topics`, `remove_topics` | `requestMaintainFields` (`internal/server/policy_api.go`) |
| Response visibility constraint | `internal` only (`public` rejected with `400 response_failed`) | `Hub.RecordResponse` (`internal/hub/hub.go`), `internal/server/server.go` |

## Where the Code Lives

| Component | Package and symbols |
| :--- | :--- |
| Request/response structs and fulfillment check | `internal/model/model.go` (`HumanRequest`, `RequestResponse`, `RequestFulfilled`) |
| Write-once sidecars and `latest_outcome` derivation | `internal/store/store.go` (`attachRequestRecord`, `attachResponseRecord`) |
| Filing, response recording, and fulfillment guard | `internal/hub/hub.go` (`FileRequest`, `RecordResponse`, `UpdateTicket`, `ErrRequestUnfulfilled`), `internal/hub/bridge.go` |
| `request:maintain` policy action and HTTP fallback | `internal/policy/policy.go` (`ActionRequestMaintain`), `internal/server/policy_api.go` (`enforceUpdateTicketPolicy`, `requestMaintainFields`) |
| Dedicated routes, reserved-key checks, and redaction | `internal/server/server.go` (`rejectReservedKeys`, `handleCreateRequest`, `handleCreateResponse`), `internal/server/policy_api.go` |
| CLI flags and version-skew handling | `internal/cli/cli.go` (`cmdFile`, `cmdComment`, `cmdList`, `cmdShow`) |

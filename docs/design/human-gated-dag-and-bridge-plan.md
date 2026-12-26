---
title: "Implementation plan — human-gated DAG tasks and the orchestrator bridge"
status: accepted
stage: DECIDED
planning-actions: none
updated: 2026-12-26
summary: "Current-tree build plan for action requests, atomic response transitions, human_rank ordering, the cross-project Needs You queue, additive bridge contracts, CLI parity, and Playwright coverage."
next: "Build hgd-model, then ship hgd-atomic and hgd-events before the independent queue, bridge, CLI, and Web UI tasks; finish with hgd-verify."
depends-on:
  - human-gated-dag-and-bridge.md
tags: [plan, human-requests, dag, needs-you, bridge, cli, web-ui, compatibility]
---

# Implementation plan — human-gated DAG tasks and the orchestrator bridge

Parent design: [`human-gated-dag-and-bridge.md`](human-gated-dag-and-bridge.md).

**Status:** 2026-12-25. Planned against `67ba89f61845628b3e77a6ce69e7af8d95831c12` and reconciled against trunk `c281ad7b6c9c08317d78fd4df4401e7a32a476ee`, where `RequestTypeAction`/`DecideRequestTransition` (`6e63096`) and canonical `model.Ticket.HumanRank` plus `internal/store` bridge-preservation tests (`c281ad7`) are already in the tree while `internal/index/index.go` (`targetSchemaVersion = "28"`), `internal/hub/hub.go`, and `internal/server/` do not yet index or mutate `human_rank`. The derived SQLite `human_rank` index, hub mutation, policy, and HTTP create/PATCH wiring therefore live in `hgd-queue-api` so `hgd-queue-api` and downstream tasks do not depend on `hgd-rank`. The design is already `DECIDED`; this plan maps its rulings onto the current code and introduces no new policy choice. Current `decision`/`approval` requests, canonical sidecars, `ticket.md` preservation, dependency visibility, and the Vite/React UI are existing seams to extend, not systems to replace.

## Current-tree map

| Surface | Existing seam at this base | Planned extension |
| :--- | :--- | :--- |
| Request vocabulary and records | `HumanRequest`, `RequestResponse`, `ValidateRequestType`, `ValidateResponseOutcome`, and `RequestFulfilled` in `internal/model/model.go`; `request.yaml` and `responses/<ULID>.yaml` in `internal/store/store.go` | Add `action`, `completed`, and `declined`; retain the sidecar paths and write-once behavior |
| Atomic human response | `Hub.RecordResponse` calls the store's `addCommentRecord`; `internal/store/store.go` already writes the response sidecar, comment Markdown, then `ticket.md` under `MarkdownStore.mu` | Let that one locked operation apply the pure response transition to `ticket.md` before it returns |
| Ticket ordering | `Ticket.Priority` is canonical in `internal/model/ticket_type.go`; `internal/index/index.go` stores `priority` and projects sort active work | Add optional canonical `human_rank *int64` and a nullable indexed projection; priority remains the primary key |
| Queue and read projection | `GET /v1/attention`, `GET /v1/tickets`, `parseListFilter`, and `ListAttentionWithBlockerFilter` exist in `internal/server/server.go` and `internal/index/index.go`; `/v1/ui/board` is the only Concourse/project view model | Add one shared request-queue selector, with global and `?project=` scope, used by API, CLI, and `BoardData` |
| Bridge JSON/SSE | `ticketResponse`, graph reads, `model.Event`, and read-gate event sanitation are in `internal/server/server.go`, `internal/server/graph_api.go`, and `internal/server/policy_api.go` | Add derived `self_filed` and `all_dependencies_fulfilled`, plus `ticket.response_recorded`, through existing redaction and scope checks |
| CLI | `cmdFile`, `cmdComment`, `cmdList`, `cmdAttention`, and update helpers already live in `internal/cli/cli.go` | Extend request/outcome flags, `--keep-open`, `--requests`, `--self-filed`, `attention --human`, and rank editing |
| Web UI | `/v1/ui/board` and `/v1/ui/tickets/{id}` feed `frontend/src/pages/BoardPage.tsx` and `TicketPage.tsx`; Playwright lives in `frontend/e2e/` | Add one reusable **Needs You** strip, rank controls, type-specific response actions, and light/dark E2E coverage |

## Contract and compatibility rules

- **Canonical storage:** `human_rank` is optional `int64` frontmatter in each ticket's `ticket.md`, represented as `*int64` in `model.Ticket` so `0` is distinct from absent. `0` and negative values are valid integers and sort naturally; only JSON integer overflow or a non-integer is invalid. A missing key remains missing on rewrite. Clearing it is an explicit JSON `null`.
- **Bridge storage:** the base already has `UnknownFrontmatter` plus the `bridge_only` ticket model. `human_rank` must be a modeled field in the full binary and remain an unknown preserved YAML node in the bridge build. Every normal rewrite, move, rename, comment, merge, acknowledgement, and reindex path preserves it. The bridge build does not need to interpret or emit rank controls before the feature release.
- **Request YAML:** the sidecar keeps the existing shape and gains only the enum value `type: action`. Do not rename keys and do not copy the request into `ticket.md`. Existing `decision` and `approval` files remain valid with no migration. A response keeps `outcome`, `respondent`, and hub-owned `recorder` in `responses/<ULID>.yaml`.
- **JSON additions:** ticket and graph-node projections add `human_rank` only when present, `self_filed` as a boolean, and `all_dependencies_fulfilled` as a boolean. The existing `request` block gains `type: action`; no old field changes type or disappears. Compute sensitive identity-derived values before read redaction, but never let a redacted `requester` or `reporter` become the source of truth.
- **Status response contract:** `POST /v1/tickets/{id}/responses` and `/response-revision` accept additive `keep_open: bool` (default `false`). The one response write records the response and comment; unless `keep_open` is true, fulfilling outcomes resolve, declining outcomes become `wontfix`, and `changes_requested` remains `open`. A new hub applies those defaults even when an existing client omits the additive field; an older hub retains its existing response-only behavior until upgraded, and newer clients never fall back to a second status write. Plain Web UI `Comment` on a request ticket does not call `/responses`; it calls `POST /v1/tickets/{id}/comments` wired with `requireBearerOrAdminHumanSession` in `hgd-ui-strip` (host-admin cookie, same-origin CSRF, server-derived `X-Actor: human`; like `PATCH /v1/tickets/{id}`, the generic route middleware admits any ticket allowed by `checkTicketInScope` and `policy.ActionTicketComment`, while the SPA renders `Comment` only in request-ticket controls) so it records an ordinary comment without writing a response sidecar or altering `latest_outcome` or ticket status (`HGD-D6`).
- **Ordering:** open request tickets sort by `priority` (`urgent`, `high`, `normal`, `low`), then by present `human_rank` ascending, then by `created_at` ascending, then by canonical ID as a deterministic final tie-breaker. Unranked tickets follow all ranked tickets only inside the same priority bucket. Queue results must use this one helper everywhere.
- **Visibility:** queue selection, derived graph fields, and SSE use the existing read gate, trusted-proxy project scope, and actor/request redaction. Compute `all_dependencies_fulfilled` on the server from the ticket's complete canonical direct-dependency set before graph/event redaction: every direct prerequisite must resolve unambiguously to a readable-or-hidden ticket that classifies `fulfilled`; an unfulfilled, dangling, ambiguous, or unknown prerequisite makes it `false`, while an actually empty direct-dependency set makes it `true`. Expose only the aggregate boolean on an otherwise readable ticket/graph node; never expose hidden prerequisite IDs, counts, statuses, or payload snapshots. Do not reuse the visible-only graph neighbor list or event projection to compute this canonical predicate, because doing so would turn a hidden unfulfilled prerequisite into a false `true`.
- **Skew behavior:** older hubs return their existing plain `404` for unknown flags/routes; the CLI reports the established version-skew hint and never falls back to an ordinary unguarded write. Older readers ignore new JSON keys and SSE event types. New readers accept all old request/response values. A pre-bridge writer is not an allowed writer after canonical `human_rank` appears; bridge-or-newer writers preserve the key without interpreting it.

## Tasks

### Task hgd-model: Add the third request type and pure transition semantics

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add `RequestTypeAction`, `OutcomeCompleted`, and `OutcomeDeclined` in `internal/model/model.go`. Extend `ValidateRequestType`, `ValidateResponseOutcome`, and `RequestFulfilled` so `completed` fulfills an `action`, `declined` is valid but non-fulfilling, and every mismatched `(type, outcome)` pair remains invalid.
  - **c2:** Add a pure `DecideRequestTransition(requestType, outcome string, keepOpen bool) (newStatus string, changed bool, err error)` helper in `internal/model/model.go`: `answered`, `granted`, and `completed` return `resolved`; `refused` and `declined` return `wontfix`; `changes_requested` or `keepOpen` returns no change. Validate the pair before evaluating `keepOpen`, so `--keep-open` cannot bless an invalid outcome.
  - **c3:** Add table tests in `internal/model/model_test.go` for all 6 valid outcomes, all cross-type mismatches, unknown types/outcomes, `keepOpen`, and fulfillment classification. Keep the existing request YAML/JSON tags byte-compatible for the old values.
  - **c4:** Extend the current request-fulfillment tests and reference tests without changing dependency event vocabulary or ticket statuses.
- **Tests first:** Add the model table and a focused `DecideRequestTransition` test; run that test set before implementation and confirm the missing action/vocabulary cases fail.
- **Gate:** `go test -race ./internal/model -run 'Request|ActionResponse|DecideRequestTransition|DependencyFulfillment'`.
- **Fence:** `internal/model/model.go` and `internal/model/model_test.go` only; no persistence, HTTP, or CLI behavior.

### Task hgd-atomic: Make response plus status one canonical store transaction

- **After:** hgd-model
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Extend the store comment operation in `internal/store/store.go` (currently `AddCommentRecord`/`addCommentRecord`) with an additive option or callback that receives the loaded ticket and response and returns the requested status transition. Keep the whole operation under the existing `MarkdownStore.mu` from response validation through all writes.
  - **c2:** Preserve the established write order: atomically write `responses/<ULID>.yaml`, atomically write the comment Markdown, then atomically rewrite `ticket.md` with `latest_outcome` still derived on reload. Apply `status` and `updated_at` in that last canonical rewrite. `ticket.md` receives no persisted `request` or `latest_outcome`.
  - **c3:** Extend `hub.RecordResponseInput` and `Hub.RecordResponse` in `internal/hub/hub.go` with `KeepOpen bool`. The hub validates the pure transition before the store call; the store repeats outcome validation against the canonical `request.yaml` while locked and applies the computed destination status. Reopening remains a separate ordinary `UpdateTicket` status edit.
  - **c4:** Retain orphan-safety and fault behavior. If the response or comment write fails, `ticket.md` is not advanced. A failure after the response sidecar leaves an ignored orphan exactly as today. A concurrent second response is serialized; its higher comment sequence remains the source of `latest_outcome`.
  - **c5:** Add focused cases in `internal/store/store_test.go` and `internal/hub/hub_test.go` for action completion/decline, decision/approval fulfillment, refusal, `changes_requested`, `keep_open`, a non-request ticket, invalid pairs, two consecutive responses, and injected comment/ticket write failures. Reuse the existing fault-injection paths instead of introducing a parallel write mechanism.
- **Tests first:** Add action completion and failure-order tests before changing the store operation; run only their names red.
- **Gate:** `go test -race ./internal/model ./internal/store ./internal/hub -run 'ActionRequest|AtomicResponse|ResponseTransition|KeepOpen'`.
- **Fence:** no HTTP request shape, new event, queue, or UI change. The existing hub response method may now expose the requested resulting ticket to internal callers.

### Task hgd-events: Ship the atomic response HTTP contract and additive event

- **After:** hgd-atomic
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Extend `addResponseReq` and both `handleAddResponse` and `handleAddResponseRevision` in `internal/server/server.go` with `keep_open,omitempty`. Return the response comment as today; also add `ticket` with the updated canonical ticket (through `ticketResponse`) and `resulting_status` only when a transition occurred. Existing comment-only fields and status codes remain unchanged.
  - **c2:** Publish `ticket.response_recorded` after the canonical store transaction and before/alongside the existing `ticket.status_changed` path. Its payload is exactly additive: `ticket_id`, `display_id`, `project`, `request_type`, `outcome`, `comment_id`, and resulting `status`. Keep the event's top-level ticket/project/status fields consistent with the standard event shape and do not include comment or ticket bodies.
  - **c3:** Reuse `internal/index/event_batch.go` where needed so the response/comment, status update, and any dependency events are indexed as one ordered operation and no failure before canonical write can publish. The status transition must call the existing fulfillment notifier, including `ticket.dependency_resolved` / `ticket.all_dependencies_resolved`, `ticket.dependency_declined`, and reopening's `ticket.dependency_unfulfilled` behavior.
  - **c4:** Keep the non-request, invalid outcome, internal-only, reserved-key, scope, and policy checks in force. Add `ticket.response_recorded` to no whitelist that bypasses read-gate filtering; it is visible only when the ticket is visible.
  - **c5:** Extend `internal/server/request_routes_test.go`, `internal/server/request_redaction_test.go`, and focused hub/index event tests. Cover ordinary and revision-bound response routes, `keep_open`, status/result payload, double response ordering, redaction, trusted-proxy scope, SSE/replay delivery, and no publication on a denied or failed write.
- **Tests first:** Add route and event tests for `keep_open` and `ticket.response_recorded` before wiring the handler and hub event path.
- **Gate:** `go test -race ./internal/hub ./internal/index ./internal/server -run 'ActionRequest|ResponseTransition|ResponseRecorded|KeepOpen'`.
- **Fence:** no queue selector or UI; event enrichment remains orthogonal to request filing, search, and list filters.

### Task hgd-rank: Persist and index human rank additively

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add `HumanRank *int64` to the full `model.Ticket` in `internal/model/ticket_type.go` with `yaml:"human_rank,omitempty" json:"human_rank,omitempty"`. Do not add it to the `bridge_only` struct; verify `UnknownFrontmatter` preserves an already-written scalar through ordinary rewrites in `internal/store` bridge tests.
- **Tests first:** Add a canonical `human_rank: 0` preservation test and bridge-preservation test before adding the field.
- **Gate:** `go test -race ./internal/model ./internal/store -run 'HumanRank|Bridge.*Rank'`.
- **Fence:** canonical `model.Ticket.HumanRank` (`internal/model/ticket_type.go`) and `internal/store` / `bridge_only` preservation tests (`internal/store/human_rank_test.go`, `internal/store/human_rank_bridge_test.go`) are already present in the tree at `c281ad7`. The derived SQLite `human_rank` index (`targetSchemaVersion` bump, `upsertTicketRowTx`, `scanTicket`, `Rebuild`, move/delete), hub `CreateTicketInput`/`UpdateTicketInput`, `requestMaintainFields`, and HTTP create/PATCH/composite validation belong to `hgd-queue-api`, so `hgd-queue-api` and downstream tasks do not depend on `hgd-rank`.

### Task hgd-queue-api: Build one ordered Needs You selector and expose it additively

- **After:** hgd-model
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Complete the derived SQLite `human_rank` index projection in `internal/index/index.go`: bump `targetSchemaVersion` from `"28"` to `"29"` and add a nullable `human_rank INTEGER` column to the `tickets` table DDL. Update `upsertTicketRowTx`, `scanTicket` (using `sql.NullInt64` so `NULL` maps to `nil` while `0` and negative integers map to `*int64`), and every full-ticket `SELECT` projection (`GetTicket` direct + alias fallback, `ListTicketsByExternalRef`, `listTicketsLocked`, `SearchTickets`, `attentionTicketsQuery`, `ListSurveysForProjects`, `ListSurveyFollowupsForProjects`, `DependentTickets`, `GetRoadmapTicketBySourceRef`, `ticketsByIDsLocked`, plus the new Needs You query). Keep live upserts, full `Rebuild` (`flapboard reindex`), `moveTicketAndEvent`, and deletes consistent so SQLite remains strictly derived from canonical `ticket.md`.
  - **c2:** Wire canonical `human_rank` create/update and policy checks across `internal/hub/hub.go`, `internal/server/policy_api.go`, `internal/server/server.go`, and `internal/server/composite.go`: add optional `HumanRank *int64` to `hub.CreateTicketInput` (applied in `createTicket` for both `CreateTicket` and `FileRequest`), add explicit set/clear rank fields to `hub.UpdateTicketInput` (distinguishing omitted no-op, explicit clear to `nil`, and integer values including `0` and negatives), and include those fields in `updateTicket`'s `ruleOnly` check so rank-only edits are not misclassified as watcher-rule-only. Add `"human_rank": true` to `requestMaintainFields` in `internal/server/policy_api.go` so `request:maintain`-eligible requesters may change rank while unrelated callers retain `ticket:update`. Extend `createTicketReq` (embedded by `createRequestReq`), `updateTicketReq` (embedded by `ticketChangesReq`), and `updateTicketReq.hasField()` with strict optional `human_rank` decoding: accept only exact JSON integers in `int64` range (plus JSON `null` to clear on update, or omit for no change; on create, omitted or `null` leaves rank unset); reject arrays, objects, floats, booleans, strings, and out-of-range integers with `400` without coercion. Emit `"human_rank"` in `ticketResponse` only when `t.HumanRank != nil`.
  - **c3:** Add a shared human-request filter in `internal/index/index.go` and `internal/hub/hub.go` that returns only tickets with `request.yaml` (`request_json != ''`), status `open`, and a non-draft canonical ticket. Reuse a pure ordering helper for `priority` (`urgent`, `high`, `normal`, `low`), then present `human_rank` ascending (`0` and negative values sort naturally; unranked tickets follow all ranked tickets only inside the same priority bucket), then `created_at` ascending, then canonical `id` ascending. Support an optional project scope and do not special-case `inbox` records that should not exist.
  - **c4:** Extend `GET /v1/attention` (`handleAttention` in `internal/server/server.go`) with additive `human=true|1` (and an optional `project` filter). When `human` is present, return `needs_you` tickets selected by the shared helper (serialized via `ticketResponse` after request redaction) instead of requiring `?for=`; ordinary attention query behavior and its `items` response remain unchanged. Plain `GET /v1/attention` with neither `human` nor `for` (and no scope/bound project) retains the current `400 missing_for` validation.
  - **c5:** Extend `GET /v1/tickets`, `parseListFilter`, and `index.ListFilter` with `requests=true|1` and `self_filed=true|1`. `requests` selects the same open request set and uses the same ordering helper; `self_filed` is valid only with `requests` (reject `self_filed` without `requests` with `400`) and filters after canonical identities have been read but before response redaction. Old list requests and omitted flags keep their behavior.
  - **c6:** Compute `self_filed` in a model/hub helper using `model.CanonicalProject`: `true` when the canonical project extracted from `Request.Requester`, or otherwise `Ticket.Reporter`, equals `Ticket.Project`; `false` when neither identity has a project. Keep this derivation additive and stable across request redaction.
  - **c7:** Apply `readGate` (`internal/server/policy_api.go`), `X-Scope-Project`, and token `boundProjects` to the collection before pagination so hidden tickets cannot consume `limit`. Cross-project human access is a collection of all individually readable tickets, never an authorization bypass.
  - **c8:** Add focused `internal/index`, `internal/hub`, and `internal/server` tests covering: nullable `human_rank` SQLite upsert/scan/`Rebuild` parity (absent, `0`, negative, set/clear, move preservation, legacy rows), hub/HTTP create & PATCH/composite rank set/clear/no-op, `request:maintain` vs `ticket:update` policy, malformed JSON rank rejection (floats, booleans, strings, arrays, objects, int64 overflow), priority/rank order, unranked fallback within each priority bucket, created-time and ID ties, global/project scope, request-only filtering, `self_filed` identity forms and guard, drafts, `inbox`, terminal responses, read-gate/scope limit safety, and unchanged legacy query bodies.
- **Tests first:** Add a nullable `human_rank` index/`Rebuild` parity test, strict JSON `human_rank` set/clear/reject cases, and queue ordering/scope tests before implementing the index, hub, and server changes.
- **Gate:** `go test -race ./internal/index ./internal/hub ./internal/server -run 'HumanRank|NeedsYou|HumanAttention|RequestsFilter|SelfFiled'`.
- **Fence:** no CLI command changes and no Web UI presentation; canonical `model.Ticket.HumanRank` and `internal/store` bridge preservation already exist on trunk, so this task finishes the derived SQLite index, hub/HTTP rank mutation wiring, and shared Needs You queue JSON contract usable by both CLI and Web UI.

### Task hgd-bridge-contract: Add derived ticket/graph JSON and response SSE to the bridge

- **After:** hgd-events, hgd-queue-api
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Extend the centralized `ticketResponse` projection in `internal/server/server.go` (which already emits `human_rank` when present after `hgd-queue-api`) to add `self_filed` and attach a server-derived `all_dependencies_fulfilled` result computed from the complete canonical direct-dependency set. Ensure list, show, create-request, update, board rows' nested tickets, and graph nodes receive the same `human_rank`, `self_filed`, and `all_dependencies_fulfilled` values rather than each route inventing a projection.
  - **c2:** Extend `model.TicketGraph`/graph-node assembly in `internal/model/model.go` and `internal/server/graph_api.go` with the same boolean. A hub/index helper must load and resolve every collapsed direct prerequisite row before applying graph read redaction, classify each loaded ticket with `model.DependencyFulfillment`, and return `true` only when the set is non-voidly all `fulfilled` (the empty canonical set is explicitly `true`). Dangling, ambiguous, load-failed, and every other non-`fulfilled` classification force `false`; never derive it from the visible neighbor subset or event-time `all_resolved`, and never treat `wontfix` as fulfilled. The response serializer may expose the aggregate only for tickets already admitted by the read gate; hidden dependency IDs, counts, statuses, and existence remain absent, and graph depth/limit continues to control only which nodes are rendered, not the predicate's correctness.
  - **c3:** Keep request and response redaction in `internal/server/policy_api.go` authoritative. A withheld `requester` or `recorder` stays blank while `self_filed` remains a deterministic boolean; no orchestrator identity, run, item, or lane field is introduced anywhere in Flapboard canonical state or payloads.
  - **c4:** Document the response event's wire payload in the existing reference coverage and add skew tests: an old-shaped ticket/request still decodes, unknown JSON/SSE fields are ignored by old client fixtures, a plain 404 remains a skew signal, and no ordinary route is retried as a fallback.
  - **c5:** Add server/graph tests for empty dependencies, all fulfilled, one outstanding, one declined, a hidden unfulfilled prerequisite that forces the aggregate `false` while its ID/count/status are absent from the payload, action request fulfillment, and self-filed true/false. Add SSE tests that the new event coexists with, rather than replaces, `ticket.status_changed` and dependency events.
- **Tests first:** Add the graph projection and skew fixtures before adding response fields.
- **Gate:** `go test -race ./internal/model ./internal/hub ./internal/server -run 'AllDependenciesFulfilled|SelfFiled|ResponseRecorded|Graph.*Fulfillment|Bridge.*Human'`.
- **Fence:** do not add an orchestrator implementation, local-link table, bridge daemon, or any machine-local identifier to this repository's canonical or HTTP model.

### Task hgd-cli: Add request, queue, and rank parity to the CLI

- **After:** hgd-events, hgd-queue-api
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Update `cmdFile`, its help, and tests in `internal/cli/cli.go` and `internal/cli/*request*_test.go` so `--request action` is accepted and the existing managed-project-only/dedicated-route skew behavior remains. Update request summaries and `list`/`show` text to display `action` and its latest outcome without parallel lifecycle wording.
  - **c2:** Update `cmdComment` with `--response completed|declined` and `--keep-open`. Send `keep_open: true` only when the flag is present/true to both `/responses` and `/response-revision`; reject `--keep-open` without `--response`, and retain the respondent and incompatible-flag checks.
  - **c3:** Add `flapboard attention --human [--project <slug>]` using `GET /v1/attention?human=1`; do not require `--for`. Keep the existing `--for` mode and `--include-resolved` semantics unchanged. Add `flapboard list --requests [--self-filed]` using the additive list query and print the same priority/rank ordering as the human endpoint.
  - **c4:** Add `flapboard update <id> --human-rank <integer>` and `--clear-human-rank` to `cmdUpdate`; reject using both. Send only one of `human_rank: <integer>` or `human_rank: null`. Add `--human-rank <integer>` to `cmdFile` for both ordinary tickets and `--request`, omit the JSON key when the flag is absent, and leave `human_rank` empty unless the caller sets it.
  - **c5:** Extend CLI docs/help in `internal/cli/docs.go`, command listing/help examples, and focused CLI request-capture tests. Plain 404 for the response, attention, or list extension follows the established dedicated-route/version-skew error and never falls back to a write or another endpoint. JSON mode passes the additive fields through.
  - **c6:** Verify exact URL query/body shapes, no extra `keep_open`/`human_rank` key when omitted, invalid flag combinations, action outcomes, queue order, `--self-filed` guard, and old ordinary file/comment/list/update calls.
- **Tests first:** Add request-capture cases for action, keep-open, human attention, and rank before flag implementation.
- **Gate:** `go test -race ./internal/cli -run 'ActionRequest|KeepOpen|HumanAttention|Requests|SelfFiled|HumanRank'`.
- **Fence:** no client-side reordering or authorization bypass. The server owns selection, visibility, and final order.

### Task hgd-ui-model: Add the Needs You view model and response/rank API client

- **After:** hgd-queue-api, hgd-bridge-contract
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Extend `internal/web/embed.go`'s `BoardData` with `NeedsYou []BoardRow` and queue availability/error fields. Populate it in `internal/server/server.go`'s `handleWebBoard` from the shared selector: all readable projects on the unscoped Concourse and only the selected project's requests on `/?project=<slug>`.
  - **c2:** Add request details needed by `frontend/src/api/types.ts` and the board/ticket TypeScript mirrors: `request` (`type`, redacted `requester`, `filed_at`, `latest_outcome`), `human_rank`, `self_filed`, and `all_dependencies_fulfilled`. Keep PascalCase view-model fields and snake_case nested model fields exactly as the current `/v1/ui/*` serializer produces them.
  - **c3:** Add typed client calls in `frontend/src/api/client.ts` for recording a response and for changing priority, setting rank, and clearing rank through the ticket's existing dedicated/API update routes. CSRF, human authentication, read-only state, and server errors follow the existing page mutation patterns rather than bypassing the server.
  - **c4:** Extend `internal/server/ui_api_test.go` and Vitest fixtures/types so the global and project-scoped `NeedsYou` slices are ordered, redacted, self-filed, rank-aware, and identical to the API selector. Existing pages without request tickets retain an empty or honest-unavailable strip without changing the rest of the board.
- **Tests first:** Add `/v1/ui/board` view-model tests and a typed client request-shape test before adding fields.
- **Gate:** `go test -race ./internal/server -run 'UI.*NeedsYou|NeedsYou.*UI|HumanRank'`, then `npm --prefix frontend test -- --run` for the new API/type tests.
- **Fence:** presentation components and Playwright-owned interaction are in the next task; this task produces tested JSON/view-model and client capabilities only.

### Task hgd-ui-strip: Render Needs You, calm self-filed state, and type-specific actions

- **After:** hgd-ui-model, hgd-cli
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Add a reusable component under `frontend/src/components/` for the **Needs You** strip. Render it near the top of `frontend/src/pages/BoardPage.tsx` on both the global Concourse and project-filtered page. Queue rows show request type, status, priority, rank/creation fallback, display ID, title, and a muted `self-filed` badge; they do not reinterpret request outcomes as ticket states.
  - **c2:** Add one-click response controls on `frontend/src/pages/TicketPage.tsx`: `Answer & Resolve` for `decision`, `Approve` for `approval`, and `Mark Done` for `action` as the primary action; `Refuse` and `Won't Do` are type-appropriate declining actions; approval also exposes `Request Changes` — all posting to `POST /v1/tickets/{id}/responses` (`recordResponse`). `Comment` remains available without closing by posting a plain comment (no response sidecar, no `latest_outcome` or status change) to `POST /v1/tickets/{id}/comments`: swap `POST /v1/tickets/{id}/comments` in `internal/server/server.go` (`registerRoutes`) from `s.requireAuth` to `s.requireBearerOrAdminHumanSession` (matching `PATCH /v1/tickets/{id}` and `POST /v1/tickets/{id}/responses` — host-admin human session cookie, same-origin CSRF, server-derived `X-Actor: human`, global read-only mode, `checkTicketInScope`, and `policy.ActionTicketComment` intact, bearer auth unchanged; do not add a request-sidecar or `403 not_request_ticket` gate inside `handleAddComment`, as the generic route permits host-admin human-session comments on any policy-admitted ticket while the SPA exposes the `Comment` control only on request tickets in `TicketPage.tsx`), add a typed comment helper (e.g. `addComment`) in `frontend/src/api/client.ts`, and wire the request-panel `Comment` control to call it and refresh the ticket view while leaving the ticket `open`. Read-only or unauthenticated views (`ReadOnly` true or `HumanAuthenticated` false) show honest disabled/absent controls without presenting an action as successful.
  - **c3:** Add priority and rank controls beside each queue item: an existing-priority selector plus a numeric rank setter and clear affordance, all calling the typed update API and refreshing the shared queue. Changing priority can move an item between priority buckets; changing rank reorders only within its current bucket. Ticket lists and headers reuse the same calm self-filed marker.
  - **c4:** Refresh the board and ticket views through the existing `frontend/src/api/useLiveView.ts` and live-event hooks for `ticket.response_recorded`, ticket status changes, and reopen events. A successful response resolves into an updated view rather than duplicating local lifecycle state.
  - **c5:** Add server session coverage in `internal/server/needs_you_session_test.go` (`TestNeedsYouBrowserSessionWrites`) proving `POST /v1/tickets/{id}/comments` accepts host-admin human sessions (same-origin CSRF, server-derived `human` actor replacing spoofed `X-Actor`, records a plain comment with no response sidecar and leaves the ticket `open`; no `403 not_request_ticket` refusal is required), rejects anonymous (`401`) and cross-site (`403`) requests, and keeps bearer auth unchanged. Add client, component, and page Vitest/Testing Library coverage in `frontend/src/api/client.test.ts`, `frontend/src/components/*.test.tsx`, `frontend/src/pages/BoardPage.test.tsx`, and `frontend/src/pages/TicketPage.test.tsx` for absent/empty/error queues, all three request types, response and plain-comment payloads (including `Comment` recording a comment while keeping the ticket open), priority moves between buckets, rank updates within a bucket, self-filed, hidden/redacted identity, read-only/locked state, and live refresh. Add stories/fixtures for light and dark populated/empty/error states where existing page stories are maintained.
- **Tests first:** Add the `POST /v1/tickets/{id}/comments` human-session server test case and component tests for the action-label matrix, plain `Comment` flow, and queue ordering before implementation.
- **Gate:** `go test -race ./internal/server -run 'TestNeedsYouBrowserSessionWrites'`, `npm --prefix frontend test -- --run NeedsYou` (plus the named `client`, `BoardPage`, and `TicketPage` tests), `npm --prefix frontend run typecheck`, and `npm --prefix frontend run lint`.
- **Fence:** Go changes are restricted to wiring `POST /v1/tickets/{id}/comments` through `s.requireBearerOrAdminHumanSession` in `internal/server/server.go` and its test coverage in `internal/server/needs_you_session_test.go`; all other changes stay in `frontend/` using existing tokens and design-system components, with no template, CSS global reset, or unrelated Web UI layout rework.

### Task hgd-e2e: Prove the complete human queue in Playwright

- **After:** hgd-ui-strip
- **Seat:** test-write
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Extend `frontend/e2e/start-server.sh` to seed open `decision`, `approval`, and `action` requests across at least two projects, with one self-filed request and controlled priorities/ranks (pass explicit `--body` and redirect stdin `< /dev/null` on `flapboard file` calls so the non-TTY Playwright `webServer` never blocks waiting for EOF). Keep the existing demo seed stable; add only the deterministic fixtures needed by the human-flow tests. Update `frontend/playwright.config.ts` `use.baseURL` to `localhost` (keeping the API health check `webServer.url` on `127.0.0.1`) so host-scoped human-session cookies match the server's loopback-IP-to-`localhost` redirect.
  - **c2:** Add `frontend/e2e/needs-you.spec.ts` covering both `light` and `dark`: global Concourse strip, `/?project=<slug>` scoped strip, exact priority/rank order (with `created_at` then canonical ID string tie-breaking as defined by the server selector), calm self-filed badge, missing/unranked fallback, and the absence of another project's request on the scoped page.
  - **c3:** Exercise real browser flows for each action matrix: complete/answer/approve resolves, Refuse/Won't Do becomes `wontfix`, Request Changes remains open, Comment remains open, and an already-resolved action can be reopened via `PATCH /v1/tickets/{id}` (`{"status":"open"}`, since reopening is an ordinary status update with no dedicated Web UI button) and verified in the browser to return to **Needs You** as `open`. Assert the visible ordinary status and response action, not an invented request state machine.
  - **c4:** Exercise a priority change and assert the item moves to the correct priority bucket, then exercise rank set/clear and assert stable order within that bucket after a reload. Capture console/page/HTTP errors and assert no horizontal overflow at the existing desktop and mobile E2E viewports. Fix the unstyled-control gap left by `hgd-ui-strip` (`6f69579`) so populated request queues satisfy `frontend/e2e/views.spec.ts` without weakening any invariant, contrast check, or visual baseline: style `Set rank` and `Clear rank` in `frontend/src/components/NeedsYou.tsx` (`RowControls`) and the response/comment `<button>` elements in `frontend/src/components/RequestPanel.tsx` using the existing design-system `.btn` classes from `frontend/src/design-system/tokens.css` (`.btn` / `.btn-muted` for neutral controls, `.btn-primary` for primary actions, `.btn-reject` for declining actions), style the rank `<input type="number">` with the shared `--panel`/`--text`/`--border-strong` control tokens (in `tokens.css` or `NeedsYou.css`, with a compact width that avoids mobile overflow), and ensure `.needs-you-self` is defined in a stylesheet imported by `frontend/src/design-system/DispatchTable.tsx` (such as `frontend/src/design-system/dispatch.css` or `tokens.css`) so no route can report an orphaned class.
  - **c5:** Run `npm --prefix frontend run check` for the styling changes, then run through the repository's pinned Playwright path (`just e2e`, which runs `web-sync`, builds `./flapboard`, and executes Playwright inside the pinned container); do not use an unpinned host browser. Both `e2e/needs-you.spec.ts` and the full existing E2E suite (`e2e/ticket-page.spec.ts`, `e2e/views.spec.ts`, and `e2e/visual-baselines.spec.ts`) must pass in light and dark themes with zero regressions.
- **Tests first:** The new Playwright spec is the reproduction and must fail before the UI/API is present; the failing `views.spec.ts` unstyled-button invariant on the seeded board pages is the reproduction for the `NeedsYou`/`RequestPanel` control styling fix.
- **Gate:** `npm --prefix frontend run check`, `just e2e e2e/needs-you.spec.ts`, and `just e2e`.
- **Fence:** changes only `frontend/e2e/`, `frontend/playwright.config.ts`, the deterministic E2E seed/fixtures, and the targeted design-system control styling fixes in `frontend/src/components/NeedsYou.tsx`, `frontend/src/components/NeedsYou.css`, `frontend/src/components/RequestPanel.tsx`, `frontend/src/components/RequestPanel.css`, `frontend/src/design-system/tokens.css`, and `frontend/src/design-system/dispatch.css` needed so populated `NeedsYouStrip` and `RequestPanel` controls pass existing `views.spec.ts` button, theme-token, contrast, and orphan-class invariants; do not alter production API/store/UI behavior or weaken any `views.spec.ts` or visual-baseline check.

### Task hgd-verify: Verify the four surfaces, skew contract, and plan

- **After:** hgd-events, hgd-queue-api, hgd-bridge-contract, hgd-cli, hgd-ui-model, hgd-ui-strip, hgd-e2e
- **Seat:** verify
- **Waits on questions:** none
- **Criteria:**
  - **c1:** Run an end-to-end hub/CLI scenario: self-file an `action` request, verify it appears in global and project Needs You at the expected priority/rank, record `completed` from CLI, and prove `resolved` plus `ticket.response_recorded`, `ticket.status_changed`, and dependency resolution events. Repeat `declined`/`refused` for `wontfix` without fulfillment and `changes_requested` for an open request.
  - **c2:** Run reindex/rollback compatibility checks: create action sidecars, response sidecars, and `human_rank` in canonical state; delete/rebuild SQLite; prove identical reads and ordering. Run an ordinary rewrite with the actual `bridge_only` build and prove unknown `human_rank` survives. Run a skew fixture proving old clients ignore the additive JSON/SSE fields and old hubs receive no unsafe fallback write.
  - **c3:** Prove reopening emits `ticket.dependency_unfulfilled` and returns an `action` request to Needs You. Prove a metadata-only rank/priority edit does not forge a response or fulfillment event, and a queue item is hidden by scope exactly like the corresponding API ticket and graph.
  - **c4:** Run the targeted race gates from all preceding tasks, the new Playwright spec plus the existing E2E route suite, `npm --prefix frontend run check`, `git diff --check`, and `go build ./cmd/flapboard`. Run only targeted/named checks for documented unrelated failures; do not use a known-red whole-module `go-heavy` run as a substitute for focused reproduction.
  - **c5:** Verify the final companion plan itself with `tillr-item sync --check-plan docs/design/human-gated-dag-and-bridge-plan.md --root . --json` and `uvx vantage-check docs/design/human-gated-dag-and-bridge-plan.md`. Fix every finding. Confirm `git diff` changes only intended task paths and no item-directive comment is added, edited, removed, or relied on.
- **Tests first:** The integration criteria are executable tests and fixtures, not manual-only acceptance.
- **Gate:** focused race commands named in prior tasks; `npm --prefix frontend run check`; pinned Needs You Playwright; `git diff --check`; plan checks above.
- **Fence:** verification fixes may touch only a preceding task's listed surfaces. Report unrelated named trunk/tooling failures instead of expanding scope.

## Delivery checks

- **Four settled surfaces are complete:**
  1. action requests and atomic response/status transition;
  2. rank-aware global/project Needs You queue and canonical `human_rank`;
  3. orchestrator-agnostic additive JSON/SSE bridge; and
  4. CLI plus Web UI/Playwright parity.
- **One lifecycle vocabulary:** ordinary `open`, `resolved`, and `wontfix` remain the visible ticket states. Request types and outcomes are annotations and actions, never a second status machine.
- **Small landings:** model, persistence, HTTP/event, rank, queue API, bridge projection, CLI, view model, React strip/actions, and E2E are independently reviewable tasks with focused gates.
- **Canonical first:** no new SQLite authority is introduced. Request/response sidecars and `ticket.md` (including `human_rank`) remain rebuildable source of truth; unknown-frontmatter preservation is the rollback bridge.
- **Security skew:** every additive collection/event honors current read gates and project scope; no old-client or old-hub compatibility path writes through an unguarded fallback or carries external orchestrator IDs.
- **Docs are valid:** the plan uses the accepted companion schema and passes both store-free plan validation and `uvx vantage-check`.

## Definition of done

An operator can file an `action` request on its owning project, see it in the global and project **Needs You** strips in stable priority/rank order, mark it done or decline it from either browser or CLI, and watch the existing dependency lifecycle react. `human_rank` survives all canonical rewrites and reindex. `decision`/`approval` clients remain readable and writable across skew, the Flapboard bridge exposes only additive orchestrator-agnostic fields/events, and Playwright proves the strip and response matrix in Light and Dark themes.

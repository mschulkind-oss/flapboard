---
title: "Human-Gated DAG Tasks, Self-Filing Boundaries, and Flapboard's Side of the Tillr Bridge"
status: draft
stage: DESIGN
owner: mschulkind
next: "Rule OQ-HG1, OQ-HG2, and OQ-HG3 before finalizing the design and splitting build work"
tags: [dag, human-requests, policy, self-filing, tillr-bridge]
vantage:
  status-chip: true
design-audit:
  content-sha256: "39b8fdab05158f487b5fe9e6ada2efc232c4b4c0ef2eae617b0c05fe21d95ceb"
  open-oqs:
    - OQ-HG1
    - OQ-HG2
    - OQ-HG3
---

# Human-Gated DAG Tasks, Self-Filing Boundaries, and Flapboard's Side of the Tillr Bridge

**Status:** 2026-12-20. Nothing built. Evidence verified at Flapboard `7e53783` and delivered Tillr design snapshot `e244d681d4` (2026-12-17). Drafted in response to a filed-request conflict on Roadmap #9 (`FLAPBOARD-48-human-gated-dag-tasks-and-self-filing`) because all three axes ask for unsettled product, security, and boundary decisions.

> **In short.** Flapboard already ships cross-project DAG links, write-once human-request records, lifecycle subscriptions, and host-only `/outbox` human gates — but leaves three product boundaries open: whether DAG human tasks can require host-verified human authority, whether projects may self-file boundary-crossing DAG nodes without leaking internal execution clutter, and what Flapboard's generic side of the Tillr bridge contract should expose.

**Needs your ruling:** [OQ-HG1](#OQ-HG1) (representation and authority of human-gated DAG tasks), [OQ-HG2](#OQ-HG2) (whether and how to relax the no-self-filing convention), and [OQ-HG3](#OQ-HG3) (Flapboard's side of the Tillr bridge contract).

**Reads with:** [`ticket-dependency-graphs.md`](./ticket-dependency-graphs.md) (shipped DAG links, `TG-D5`–`TG-D8` human-request records, and `TG-D11`–`TG-D12` graph reads and subscriptions), [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md) (host-only `flapboard_human_session` human gates), [`human-requests.md`](../reference/human-requests.md) (shipped human-request routes and sidecar files), [`ticket-dependencies.md`](../reference/ticket-dependencies.md) (shipped graph, fulfillment, and subscription contracts), [`charter.md`](../charter.md) (`tillr` boundary exclusion), [`operating-principles.md`](../operating-principles.md) (canonical-Markdown / ephemeral-SQLite invariant and standing rulings).

---

## 1. What exists today

Each fact below was verified directly in Flapboard at `7e53783` and in the delivered Tillr snapshot at `e244d681d4` (`2026-12-17`).

### 1.1 Shipped human requests vs. host-only human gates

Flapboard ships two separate human-interaction mechanisms that currently do not intersect:

1. **DAG-capable human requests (`TG-D5`–`TG-D8`).** Defined in [`ticket-dependency-graphs.md`](./ticket-dependency-graphs.md#human-decisions-and-tests-are-ordinary-work) and documented in [`human-requests.md`](../reference/human-requests.md):
   - Any ticket in an adopted non-`inbox` project may be filed via `POST /v1/requests` ([`internal/server/server.go`](../../internal/server/server.go#L1464-L1495), `flapboard file --request decision|approval`), writing a write-once `<ticket dir>/request.yaml` sidecar (`type`, hub-set `requester` principal ID, `filed_at`) before `ticket.md` ([`internal/store/store.go`](../../internal/store/store.go#L1471-L1494)).
   - Answers are recorded via `POST /v1/tickets/{id}/responses` ([`internal/server/server.go`](../../internal/server/server.go#L1897-L1935), `flapboard comment --response ... --respondent ...`), writing a write-once `<ticket dir>/responses/<ULID>.yaml` sidecar (`outcome`: `answered` for `decision`, or `granted` / `refused` / `changes_requested` for `approval`; free-text `respondent`; hub-set `recorder` principal ID) before the comment file ([`internal/store/store.go`](../../internal/store/store.go#L1496-L1513)).
   - `latest_outcome` is derived on read from the highest comment sequence number (`model.LatestRequestOutcome` in [`internal/model/model.go`](../../internal/model/model.go#L1824-L1870)). Resolving a request ticket without a fulfilling outcome returns `409 request_unfulfilled` (`TG-D6`).
   - `policy.ActionRequestMaintain` (`"request:maintain"` in [`internal/policy/policy.go`](../../internal/policy/policy.go#L262-L275)) lets a binding requester maintain their own request's core fields without gaining control of the target project or the request's `depends_on` list (`TG-D7`).
   - **Critical authority boundary (`TG-D8`):** A recorded response is strictly *evidence in the graph, never human authority*. It never sets `IsHuman: true`, never satisfies a `require_human` policy decision, has no `/outbox` or browser approval control, and `Hub.RecordResponse` ([`internal/hub/hub.go`](../../internal/hub/hub.go#L67-L115)) emits an ordinary `comment.created` event whose payload omits the `response` block.
2. **Host-only human-gated `/outbox` actions.** Defined in [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md#2-host-only-human-authentication):
   - Fourteen human-gated `POST /v1/ui/outbox/...` and `/v1/ui/github/enable` routes require a valid `flapboard_human_session` cookie plus same-origin CSRF verification (`403 human_approval_required` otherwise).
   - No bearer token, proxy scope header (`X-Scope-Project`), or `Tailscale-User-Login` header may ever satisfy a human-gated action.
   - None of these `/outbox` items are represented as general DAG human-interrupt tickets.

### 1.2 The no-self-filing convention (not enforced in code)

- **No code in `internal/` enforces a no-self-filing rule.** `enforceCreateScope` and `judgeFiling` ([`internal/server/server.go`](../../internal/server/server.go#L1344-L1408)) check token project bounds and `policy.ActionTicketFile` (`"ticket:file"`) against the destination project, never comparing `CanonicalProject(actor)` against the destination project.
- **Where the rule lives:** [`briefing/flapboard.md`](../../briefing/flapboard.md#L3) states verbatim: ``flapboard` is for **cross-workspace communication and external dependencies** only—put work for a repo your session owns in that repo's docs and `tillr`, never self-file.` [`charter.md`](../charter.md#the-cross-project-feedback-cycle) similarly frames filing as asking an owning tool across lines, and [`charter.md`](../charter.md#what-stays-out) plus [`glossary.md`](../glossary.md#boundary-exclusions) establish that Flapboard is not an execution queue.
- **Storage and ephemerality invariant:** [`operating-principles.md`](../operating-principles.md#project-invariants) and [`founding.md`](./founding.md#52-data-model-and-ephemerality--source-of-truth-split) settle that canonical state in Local Mode is plain YAML-frontmatter Markdown on disk and `flapboard.db` is strictly ephemeral and rebuildable via `flapboard reindex`. Standing ruling **No implicit project creation** (2026-12-06) requires every target project (other than `inbox`) to be explicitly adopted via `project.yaml`.

### 1.3 Shipped DAG, watch, and Tillr bridge state

- **Flapboard's shipped cross-project DAG and event surface:**
  - `GET /v1/tickets/{id}/graph` ([`internal/server/graph_api.go`](../../internal/server/graph_api.go#L414-L451), `model.TicketGraph` in [`internal/model/model.go`](../../internal/model/model.go#L2530-L2538)) returns policy-filtered (`scope: "visible_only"`) paginated neighborhoods, five-state fulfillment (`fulfilled`, `declined`, `unconfirmed`, `outstanding`, `unknown`), `request` blocks, edge attribution (`recorded` / `unknown` / `withheld`), and visible declined paths.
  - `GET` / `PUT` / `DELETE /v1/tickets/{id}/subscriptions` ([`internal/server/subscription_api.go`](../../internal/server/subscription_api.go#L57-L136)) manage canonical `<ticket dir>/subscriptions.yaml` sidecars for transitions `started`, `paused`, `declined`, `fulfilled`, `reopened`, `closed`, and `all` (`TG-D12`).
  - `GET /v1/events` ([`internal/server/server.go`](../../internal/server/server.go#L2211-L2330)) and `GET /v1/attention` ([`internal/server/server.go`](../../internal/server/server.go#L2024-L2118)) deliver gapless SSE replay (`since=<epoch>:<seq>`) and attention catch-up, including `ticket.dependency_resolved`, `ticket.all_dependencies_resolved`, `ticket.dependency_declined`, `ticket.dependency_unfulfilled`, enriched `ticket.status_changed`, and `event: resync_required` (`{epoch, head_seq}` in [`internal/server/projected_seq.go`](../../internal/server/projected_seq.go#L210-L217)) whenever SQLite is rebuilt.
  - `Idempotency-Key` deduplicates retried ticket/request and comment/response creates via the ephemeral SQLite `idempotency_keys` table ([`internal/index/index.go`](../../internal/index/index.go#L604-L608)), which is cleared on `flapboard reindex`. `Ticket.Context` (`map[string]string`) is writable on create (`CreateTicketInput.Context` in [`internal/hub/hub.go`](../../internal/hub/hub.go#L186-L210)) and not mutable through `PATCH /v1/tickets/{id}` (`updateTicketReq` in [`internal/server/server.go`](../../internal/server/server.go#L1578-L1598)).
- **Tillr's delivered snapshot (`e244d681d4`, `2026-12-17`) and prerequisite status:**
  - `FLAPBOARD-47` (the four-doc project spine) already landed on Flapboard trunk at `7e53783`, though [`docs/roadmap.md`](../roadmap.md#project-spine-and-cross-project-dag) still lists it as in progress.
  - Tillr's delivered roadmap notes that core `tools/tillr-bridge/` (`etb1`–`etb5`: tracker-agnostic 6-operation CLI/JSON adapter contract `ticket.adapter.*`, inbound intake, durable outbox lifecycle sync, and `external_ticket_links`) is shipped, with `etb6` (`tillr-bridge-flapboard`) remaining; the `external-ticket-bridge.md` design text itself is not included in the delivered snapshot.
  - Neither `TILLR-287` nor `TILLR-288-connect-flapboard-dag-and-human-gates` appears in the `2026-12-17` Tillr snapshot.

---

## 2. Why this request cannot be built without owner rulings

The saved request words ask to:

- Define how human-gated / human-interrupt tasks are represented in the cross-project DAG.
- Decide whether and how to relax the no-self-filing rule without leaking internal execution clutter or violating ephemerality.
- Define Flapboard's side of the Tillr bridge contract (`TILLR-288-connect-flapboard-dag-and-human-gates`).

```mermaid
flowchart LR
    subgraph Tillr["Tillr (Downstream Execution Queue)"]
        TItem["Internal Lanes & Retries\n(ephemeral execution state)"]
        TLinks["external_ticket_links\n(adapter correlation)"]
        TAdapter["tillr-bridge-flapboard\n(CLI / HTTP / SSE consumer)"]
        TItem --> TAdapter
        TLinks --> TAdapter
    end

    subgraph Flapboard["Flapboard (Canonical Markdown + Ephemeral SQLite)"]
        DAG["Cross-Project DAG\n(ticket.md + depends_on)"]
        HReq["Human Request Sidecars\n(request.yaml + responses/*.yaml)"]
        Outbox["Host-Only /outbox\n(flapboard_human_session + CSRF)"]
        SSE["HTTP API & SSE Watch\n(/v1/requests, /graph, /subscriptions, /events)"]
        DAG --> SSE
        HReq --> SSE
        Outbox -. "OQ-HG1: verified_human?" .-> HReq
    end

    TAdapter <-->|"OQ-HG3: generic /v1/* + response events\nvs. canonical origin_key?"| SSE
    TAdapter -. "OQ-HG2: self-file boundary nodes only?" .-> DAG
```

Three unresolved product and architecture boundaries — plus two request-level facts — prevent moving straight to implementation:

1. **Human authority vs. observational graph evidence ([OQ-HG1](#OQ-HG1)).** Today's `request.yaml` mechanism (`TG-D5`–`TG-D8`) is explicitly non-authoritative: any authorized agent can record a response, and there is no `/outbox` control. Conversely, host-only `/outbox` gates ([`policy-and-external-lifecycle.md` §2](./policy-and-external-lifecycle.md#2-host-only-human-authentication)) enforce `flapboard_human_session` + CSRF but are not DAG nodes. Whether human-gated DAG tasks require verified host human sessions, reuse agent-recorded `request.yaml`, or add a new request type is an owner security and UX call.
2. **Self-filing boundary and dual ephemerality risk ([OQ-HG2](#OQ-HG2)).** Relaxing [`briefing/flapboard.md`](../../briefing/flapboard.md#L3)'s "never self-file" rule solves a real DAG problem (a project needing a human-interrupt task or a shared milestone node that downstream projects `depends_on`), but risks two distinct failures:
   - **Execution clutter:** mirroring transient `tillr` lanes, retries, or internal subtasks into permanent canonical Markdown files pollutes the concourse board and violates [`charter.md`](../charter.md#what-stays-out).
   - **Storage ephemerality violation:** trying to hide self-filed execution tasks by storing them only in SQLite would violate the canonical-Markdown / ephemeral-SQLite invariant ([`operating-principles.md`](../operating-principles.md#project-invariants)).
3. **Bridge seam ownership and `TILLR-288` visibility ([OQ-HG3](#OQ-HG3)).** [`operating-principles.md`](../operating-principles.md#trade-off-tie-breakers) Tie-Breaker #4 prefers an adapter seam over a built-in integration, and `TILLR-288` is not yet in the delivered Tillr snapshot. Flapboard still needs an owner ruling on whether its side of the contract stays strictly generic on shipped `/v1/*` routes, adds generic response-outcome event signaling, or also adds a canonical dedup/correlation key surviving `flapboard reindex`.

---

## 3. Open Questions

1. 💬 **OQ-HG1: How should human-gated / human-interrupt tasks be represented and fulfilled in the cross-project DAG?**

   A downstream pipeline (such as `tillr` running work for Repo A) hits a step only the human operator can clear — approving a cutover, answering a blocking product question, or signing off on hands-on QA — and Repo B's ticket depends on that step in Flapboard's DAG. Today Flapboard has `request.yaml` human requests (`POST /v1/requests`, `POST /v1/tickets/{id}/responses`), which join `depends_on` and `GET /v1/tickets/{id}/graph` but accept agent-recorded answers with no `/outbox` control (`TG-D8`), and `/outbox` gates, which enforce host `flapboard_human_session` + CSRF but are not DAG tickets. That leaves a security and UX choice about what "human-gated" means on a DAG node.

   - **A — Extend shipped `request.yaml` with an additive `authority: recorded | verified_human` field (defaulting to `recorded`) and surface `verified_human` requests in `/outbox`.** Conversational decisions and agent-relayed QA keep today's `POST /v1/tickets/{id}/responses` flow unchanged. A `verified_human` request rejects bearer-token response writes (`403 human_approval_required`) and is fulfilled only through a host `flapboard_human_session` + CSRF action in `/outbox`, writing the same canonical `responses/<ULID>.yaml` sidecar (with the verified human principal as `recorder`) and unblocking `status: resolved` and downstream fulfillment events.
   - **B — Keep shipped `request.yaml` (`TG-D5`–`TG-D8`) unchanged as the sole DAG human-task representation, with no `verified_human` mode or `/outbox` surface.** Every human-interrupt DAG node is an ordinary `decision` or `approval` request in an adopted project's queue; agents record the human's answer via `POST /v1/tickets/{id}/responses`, and host-only `/outbox` authority remains exclusively on external-publication, policy, and bridge gates.
   - **C — Add a distinct `human_interrupt` request type (or dedicated ticket kind) that always routes to `/outbox` and requires host `flapboard_human_session` fulfillment.** Separates blocking pipeline interrupts from conversational `decision` / `approval` requests at the type level, at the cost of a third request type and distinct CLI/UI flows.

   <!-- vantage: question id=OQ-HG1 leaning="A — extend shipped request.yaml with additive authority: recorded | verified_human (default recorded) and surface verified_human requests in /outbox so low-friction conversational decisions stay agent-recordable while genuine human gates enforce host flapboard_human_session + CSRF." -->

   _Leaning:_ A — extend shipped `request.yaml` with additive `authority: recorded | verified_human` (default `recorded`) and surface `verified_human` requests in `/outbox`. It reuses the entire shipped DAG, sidecar, and fulfillment-guard stack without introducing a parallel node type, keeps older `request.yaml` files backwards-compatible, and preserves [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md#2-host-only-human-authentication)'s zero-agent-bypass rule when a gate truly requires host human authority.

   **Answer:**

   > _(empty — fill in when decided)_

2. 💬 **OQ-HG2: Should the no-self-filing convention be relaxed, and what boundary keeps internal execution clutter out of Flapboard?**

   A workspace (or its `tillr` bridge) owns an outcome that crosses a boundary — either a human-interrupt task waiting on the operator, or a milestone that another project's ticket needs to link in `depends_on` or subscribe to. Today [`briefing/flapboard.md`](../../briefing/flapboard.md#L3) says "never self-file", while the hub enforces no self-filing check in code. Keeping the blanket ban blocks self-owned DAG anchors and human gates; lifting it unconditionally risks mirroring transient `tillr` lanes into permanent canonical Markdown files, while storing them only in SQLite would break the canonical-Markdown invariant.

   - **A — Relax by convention for boundary-crossing nodes only (human requests and cross-project DAG anchors), keeping ordinary internal execution in repo docs and `tillr`.** Update [`briefing/flapboard.md`](../../briefing/flapboard.md#L3) and [`skills/flapboard/SKILL.md`](../../skills/flapboard/SKILL.md) to allow self-filing strictly when a ticket is a human request (`--request`) or an outcome referenced across projects via `depends_on` / lifecycle subscriptions. All tickets remain ordinary canonical Markdown files with no new storage class and no hub hard-ban.
   - **B — Relax for boundary-crossing nodes with an additive canonical marker (for example `execution_anchor: true` in `ticket.md` frontmatter, or a reserved scope field) filtered out of default concourse triage views unless opted in.** Same boundary rule as Option A, plus a canonical filter so bridged DAG anchors participate in `GET /v1/tickets/{id}/graph` and events without crowding default board lists; fully rebuildable from Markdown via `flapboard reindex`.
   - **C — Keep "never self-file" strict for managed project lines; file all human-interrupt tasks into a dedicated human-owned adopted project (such as `human` or `operator`) and require the consuming project to file cross-project asks.** Preserves the rule that no workspace ever files into its own project line; human queues collect in the person's project ([`ticket-dependency-graphs.md`](./ticket-dependency-graphs.md#human-decisions-and-tests-are-ordinary-work)), and a project never creates its own DAG anchors without a consumer.

   <!-- vantage: question id=OQ-HG2 leaning="A — relax by convention for boundary-crossing nodes only (human requests and cross-project DAG anchors), keeping internal execution lanes in repo docs and tillr and keeping every Flapboard ticket canonical Markdown." -->

   _Leaning:_ A — relax by convention for boundary-crossing nodes only (human requests and cross-project DAG anchors), keeping internal execution lanes in repo docs and `tillr` and keeping every Flapboard ticket canonical Markdown. It removes the artificial block on self-owned DAG anchors and human gates with zero new storage classes, preserves the canonical-Markdown / ephemeral-SQLite invariant, and avoids building a hidden-ticket filter before real concourse clutter is observed.

   **Answer:**

   > _(empty — fill in when decided)_

3. 💬 **OQ-HG3: What should Flapboard's side of the Tillr bridge contract expose beyond today's shipped HTTP/SSE/CLI surface?**

   Tillr's `tools/tillr-bridge/` (`etb1`–`etb5` shipped in snapshot `e244d681d4`, with `etb6` `tillr-bridge-flapboard` remaining and `TILLR-288` not yet delivered) tracks external item mappings in its own `external_ticket_links` table and talks to trackers through an adapter seam. To connect Tillr's DAG and human gates to Flapboard, the adapter must file/link tickets, react promptly to human responses (`answered`, `granted`, `refused`, `changes_requested`) and dependency fulfillment transitions, and recover cleanly after `flapboard reindex` resets SQLite's ephemeral `events` and `idempotency_keys` tables (`resync_required`). Today `POST /v1/tickets/{id}/responses` emits only `comment.created` with no outcome in the event payload (`TG-D5`), and Flapboard has no canonical dedup key or Tillr-specific routes.

   - **A — Keep Flapboard strictly tracker-generic on shipped `/v1/*` routes, and add only generic redacted response-outcome signaling (`ticket.request_responded` event or additive `request_outcome` payload field on `comment.created`).** Tillr's adapter owns all item-to-ticket mapping (`external_ticket_links`), subscribes to `GET /v1/events` (handling `resync_required` by refreshing via `GET /v1/tickets/{id}` and `GET /v1/tickets/{id}/graph`), and reacts immediately to human-gate grants, refusals, and `changes_requested` without polling every comment. Zero Tillr concepts enter Flapboard.
   - **B — Same as Option A, plus an additive generic canonical `origin_key` (or `external_correlation`) field in `ticket.md` frontmatter, indexed in SQLite and queryable via `GET /v1/tickets?origin_key=...`.** Still tracker-generic (no Tillr-specific schema), and lets any downstream bridge deduplicate creates idempotently even across a `flapboard reindex` or a crash between Flapboard's write and Tillr recording `external_ticket_links`.
   - **C — Freeze Flapboard's HTTP/SSE surface as-is for the Tillr bridge.** `tillr-bridge-flapboard` consumes only shipped routes (`POST /v1/tickets`, `POST /v1/requests`, `PATCH /v1/tickets/{id}`, `GET /v1/tickets/{id}/graph`, `/v1/tickets/{id}/subscriptions`, `GET /v1/attention`, `GET /v1/events`), re-fetching `GET /v1/tickets/{id}` on `comment.created` when watching a request ticket and refreshing full state on `resync_required`. Zero Flapboard server changes for the bridge.

   <!-- vantage: question id=OQ-HG3 leaning="A — keep Flapboard strictly tracker-generic on shipped /v1/* routes and add only generic redacted response-outcome signaling so downstream bridges react to human-gate outcomes without polling every comment and without coupling Flapboard to Tillr." -->

   _Leaning:_ A — keep Flapboard strictly tracker-generic on shipped `/v1/*` routes and add only generic redacted response-outcome signaling (`ticket.request_responded` or additive outcome on `comment.created`). It honors [`operating-principles.md`](../operating-principles.md#trade-off-tie-breakers) Tie-Breaker #4 (adapter seam over built-in integration), closes the one real event-stream blind spot for human-gate refusals and `changes_requested`, and leaves durable bridge correlation where Tillr already stores it (`external_ticket_links`).

   **Answer:**

   > _(empty — fill in when decided)_

---

## 4. Constraints, ownership boundaries, and post-ruling build split

The notes below record standing invariants and designer observations (the owner may overturn any designer observation) that will govern the settled specification once [OQ-HG1](#OQ-HG1), [OQ-HG2](#OQ-HG2), and [OQ-HG3](#OQ-HG3) are ruled.

### 4.1 Hard invariants that prune every option

These are already settled in the repository record and are not reopened here:

- **Canonical Markdown, ephemeral SQLite** ([`operating-principles.md`](../operating-principles.md#project-invariants), [`founding.md`](./founding.md#52-data-model-and-ephemerality--source-of-truth-split)): every durable ticket, dependency link, request/response record, and lifecycle subscription lives in canonical files under `<store>/<project>/<ID>-<slug>/` written atomically under the store mutex before updating SQLite or publishing to pub/sub. Deleting `flapboard.db` and running `flapboard reindex` loses only transient event history, watch cursors, and short-term `idempotency_keys`.
- **No implicit project creation** (standing ruling 2026-12-06, [`operating-principles.md`](../operating-principles.md#standing-rulings)): every managed or human project must be explicitly adopted via `project.yaml`; `POST /v1/requests` continues refusing `inbox`.
- **Host-only human authority** ([`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md#2-host-only-human-authentication)): no bearer token, proxy scope header, or `Tailscale-User-Login` header may satisfy a host-verified human gate.
- **Dependencies never widen access** ([`ticket-dependency-graphs.md`](./ticket-dependency-graphs.md#a-dependency-never-widens-access)): graph reads, dependency fulfillment events, response events, and subscriptions stay strictly policy-filtered (`scope: "visible_only"`), with `requester` and `recorder` redacted through the read gate's actor check.
- **Safe client/server version skew** (standing ruling 2026-12-09, [`AGENTS.md`](../../AGENTS.md)): every wire field, event type, CLI flag, and canonical YAML key is additive; older hubs ignore new sidecar keys or answer new dedicated routes with a plain `404` without silent fallback, and rollbacks lose no canonical request or link data.

### 4.2 Pure vs. effectful split and one-writer rules (designer observation, owner may overturn)

When rulings land and the settled spec is written, every state mutation will preserve strict ownership:

- **One writer per store:** Flapboard's hub (`internal/hub` + `internal/store`, serialized under the store mutex) is the sole writer of `<ticket dir>/ticket.md`, `request.yaml`, `responses/<ULID>.yaml`, and `subscriptions.yaml`. Tillr's bridge adapter is the sole writer of Tillr's `external_ticket_links` and queue items, communicating with Flapboard strictly over HTTP/SSE/CLI.
- **Pure decision vs. effectful shell:**
  - *Pure:* request-authority eligibility, outcome validation (`model.ValidateResponseOutcome`), fulfillment classification (`model.StatusFulfillment` / `model.DependencyFulfillment`), read-gate redaction of response/graph payloads, and bridge event-to-action mapping.
  - *Effectful shell:* HTTP/CSRF/session enforcement (`internal/server`), atomic canonical sidecar and Markdown writes (`internal/store`), SQLite projection and pub/sub broadcast (`internal/index` + `internal/hub`), and Tillr's outbound/inbound adapter loops.
- **Failure and rebuild recovery:** If SQLite is deleted or rebuilt (`event: resync_required` with `{epoch, head_seq}`), any connected bridge treats its previous `<epoch>:<seq>` cursor and `Idempotency-Key` history as expired and reconciles active linked tickets from canonical state via `GET /v1/tickets/{id}` and `GET /v1/tickets/{id}/graph`.

### 4.3 Request audit and post-ruling build split (designer observation, owner may overturn)

- **Multi-behavior split (request flaw F5):** Once [OQ-HG1](#OQ-HG1), [OQ-HG2](#OQ-HG2), and [OQ-HG3](#OQ-HG3) are answered, the three axes have independent verification surfaces and should land as separate build items:
  1. **Human-gated DAG task changes** (if [OQ-HG1](#OQ-HG1) selects Option A or C: additive `request.yaml` authority field or type, `/outbox` human-session approval route + SPA view model, and fulfillment/policy tests).
  2. **Self-filing convention and docs** (if [OQ-HG2](#OQ-HG2) selects Option A or C: updates to [`briefing/flapboard.md`](../../briefing/flapboard.md), [`skills/flapboard/SKILL.md`](../../skills/flapboard/SKILL.md), and reference docs; if Option B, additive canonical frontmatter filter + CLI/Web filter tests).
  3. **Flapboard bridge contract primitives and reference spec** (if [OQ-HG3](#OQ-HG3) selects Option A or B: redacted response-outcome event emission and optional canonical `origin_key` indexing/querying, plus a versioned reference doc for `TILLR-288` consumers).
- **Upstream sync note (request flaw F2):** Because `FLAPBOARD-47` is already landed at `7e53783` while `TILLR-287` and `TILLR-288-connect-flapboard-dag-and-human-gates` are absent from Tillr's `2026-12-17` snapshot (`e244d681d4`), the settled bridge specification should be cross-checked against `TILLR-288` once Tillr refreshes its delivered snapshot.
- **What done looks like (after rulings):**
  - An operator or downstream bridge can create a human-gated DAG ticket, link it into a cross-project `depends_on` graph, observe its fulfillment or refusal over `GET /v1/events` and `GET /v1/tickets/{id}/graph`, and verify that host-only human authority (if selected in [OQ-HG1](#OQ-HG1)) rejects every non-human caller with `403 human_approval_required`.
  - Agent briefing and skill docs state the exact self-filing boundary settled in [OQ-HG2](#OQ-HG2) with zero contradiction against [`charter.md`](../charter.md) or [`operating-principles.md`](../operating-principles.md).
  - Deleting `flapboard.db` and running `flapboard reindex` preserves every canonical DAG link, human request, response record, and subscription, and a reconnecting bridge receives `resync_required` and reconciles cleanly from `GET /v1/tickets/{id}` and `GET /v1/tickets/{id}/graph`.

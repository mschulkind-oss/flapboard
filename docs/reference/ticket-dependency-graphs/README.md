---
title: "Ticket Dependency Graphs and Human Requests"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 356de6f
covers:
  - internal/model/model.go
  - internal/policy/policy.go
  - internal/store/store.go
  - internal/store/move_graph.go
  - internal/index/index.go
  - internal/index/retarget.go
  - internal/hub/hub.go
  - internal/hub/roadmap.go
  - internal/server/server.go
  - internal/server/policy_api.go
  - internal/server/web_aggregates.go
  - internal/server/graph_api.go
  - internal/server/subscription_api.go
  - internal/web/embed.go
  - internal/cli/cli.go
  - frontend/src/pages/TicketPage.tsx
  - frontend/src/components/DependencyGraph.tsx
tags: [dependencies, graph, fulfillment, subscriptions, human-requests, policy]
summary: "Reference constellation for Flapboard's policy-filtered ticket dependency graphs, move-safe link resolution and attribution, five-state fulfillment notifications, lifecycle subscriptions, and human request/response records."
---

# Ticket Dependency Graphs and Human Requests

**Status:** Verified 2026-12-19 against `356de6f`.

Any readable ticket in Flapboard can anchor a cross-project dependency graph describing which outcomes depend on which prerequisites, including ordinary tickets marked as human decisions or approvals. Links describe outcome relationships, never a schedule: Flapboard does not assign start dates, dispatch agents, compute percent complete, or mutate a dependent ticket's status when a prerequisite changes. Every read, aggregate, graph traversal, event, and attention item passes through the same fail-closed visibility gate so a dependency never widens access.

## System Spine

```mermaid
flowchart LR
    caller["Agent, CLI, or Browser"] --> api["HTTP API & SPA<br/>(policy_api, graph_api, subscription_api)"]
    api --> gate["readGate & webAggregates<br/>(project:discover + ticket:read)"]
    api --> hub["Hub Coordinator<br/>(planDependencies, fulfillment, requests)"]
    hub --> store["Canonical MarkdownStore<br/>(ticket.md, request.yaml,<br/>responses/, subscriptions.yaml)"]
    store --> idx["Ephemeral SQLite Index<br/>(schema v23, two-pass Rebuild)"]
    hub --> bus["In-Process SSE Bus<br/>(per-viewer projection)"]
    gate --> idx
    gate --> bus
    api --> ui["/v1/ui/tickets/{id} & React SPA<br/>(TicketPage, DependencyGraph)"]
```

Every write acquires `MarkdownStore.mu` and atomically writes canonical files (`ticket.md` frontmatter or write-once/sidecar [YAML](https://yaml.org/spec/1.2.2/) files) before updating the rebuildable [SQLite](https://www.sqlite.org/) index and publishing to the [Server-Sent Events (SSE)](https://html.spec.whatwg.org/multipage/server-sent-events.html) bus. Every read surface—HTTP API, SSE replay and live delivery, attention catch-up, CLI commands, and Web UI aggregates—evaluates `readGate` against the caller's authoritative principal and explicit token scope.

## Shared Vocabulary

- **Directed acyclic graph (DAG):** A [directed graph with no directed cycles](https://en.wikipedia.org/wiki/Directed_acyclic_graph). In Flapboard, edges point from prerequisite (`from`) to dependent (`to`); hub writes reject new cycles and self-links while preserving legacy damaged edges for inspection and repair.
- **Reference and resolver:** A raw `depends_on` string as stored in `ticket.md`, resolved through one pure `DependencyResolver` (`internal/model`) that prefers canonical IDs, then a unique moved-from alias, and classifies zero or multiple alias holders as **dangling** or **ambiguous**.
- **Link declaration** *(coined here)*: A frontmatter record in `dependency_declarations` beside `depends_on` naming who added one link (`target`, declaring `project`, authenticated `principal`, informational effective `actor`, and `declared_at`). Stored attribution is `recorded` or `unknown`; viewer-facing graph reads add all-or-nothing `withheld` when policy hides any attribution field.
- **Principal vs. actor:** A **principal** is the authenticated identity derived strictly from credentials (`participant:<name>`, `project:<slug>`, `jail:<name>`, `hub:<name>`, or verified host human session). An **actor** is the effective `X-Actor` header string kept as informational context only; it never substitutes for the principal.
- **Fulfillment state** *(coined here)*: Five-state classification (`fulfilled`, `declined`, `unconfirmed`, `outstanding`, `unknown`) derived purely from a prerequisite's status and, for `resolved` human requests, its `latest_outcome`. Only `fulfilled` satisfies a prerequisite.
- **Lifecycle subscription** *(coined here)*: An opt-in record in `<ticket dir>/subscriptions.yaml` letting an adopted non-`inbox` project receive `ticket.status_changed` notices for selected status-category entries (`started`, `paused`, `declined`, `fulfilled`, `reopened`, `closed`, or `all`) without creating a dependency or touching `ticket.md`.
- **Human request and response record** *(coined here)*: An ordinary ticket paired with a write-once `<ticket dir>/request.yaml` (`decision` or `approval`, hub-set `requester`, `filed_at`) and ordinary internal comments paired with write-once `<ticket dir>/responses/<comment ULID>.yaml` (`outcome`, free-text `respondent`, hub-set `recorder`). A [ULID](https://github.com/ulid/spec) is a unique sortable identifier embedded in each comment file name.
- **Read gate (`readGate`) and compartment:** Policy-enforced visibility checks evaluating `project:discover` and `ticket:read` against each project's configured compartment (`boundary`) and fail-closed `private` default, intersecting with explicit token or proxy project bounds (see [Compartments and Visibility](../scoped-docs-and-roadmaps/compartments-and-visibility.md)).

## Cross-Cutting Invariants

1. **Outcomes, not a schedule.** Flapboard records what outcomes depend on what prerequisites. It never schedules work, dispatches agents, imposes deadlines, infers percent complete, or automatically changes a dependent ticket's status when a prerequisite changes.
2. **A dependency never widens access.** Every ticket read, graph walk, edge attribution, declined-path walk, aggregate count, attention item, and SSE event enforces `readGate`. Hidden tickets and projects are omitted silently or return uniform `404 not_found` with zero existence or alias oracle.
3. **Canonical Markdown and sidecars are authoritative; SQLite is strictly ephemeral.** `depends_on`, `dependency_declarations`, `request.yaml`, `responses/<ULID>.yaml`, and `subscriptions.yaml` live under the ticket directory and travel with directory renames on `move`. `flapboard reindex` rebuilds all dependency, subscription, and request rows from disk without inventing, repairing, or silently deleting links.
4. **One resolver and one row computation everywhere.** Hub validation, live indexing, moves, and two-pass `Rebuild` share `DependencyResolver` and `ComputeDependencyLinks`, so live state and rebuilt state always agree regardless of file order.
5. **Additive, version-skew-safe wire and disk contracts.** `dependency_declarations` is an additive frontmatter key; `request.yaml`, `responses/`, and `subscriptions.yaml` are sidecars ignored by older daemons. Dedicated write and read routes (`POST /v1/requests`, `POST /v1/tickets/{id}/responses`, `GET /v1/tickets/{id}/graph`, `/v1/tickets/{id}/subscriptions`) return plain `404` on older daemons, and the CLI reports version skew without falling back to ordinary routes.
6. **Responses are evidence, never human authorization.** Recording a human response never changes ticket status, never satisfies `require_human`, never approves an `/outbox` item or policy proposal, and never writes a public comment.

## Constellation Map

Each child page answers one reader question and owns one disjoint `Current Values` table.

| Page | Question it answers | Owns `Current Values` for |
| :--- | :--- | :--- |
| [`read-gate-and-web-aggregates.md`](./read-gate-and-web-aggregates.md) | How do `readGate`, `webReadContext`, and `webAggregates` enforce compartment visibility without leaking hidden tickets or counts? | Visibility defaults, 6-level Web auth precedence, `*ForProjects` aggregate primitives, uniform `404` contract |
| [`links-resolution-and-cycles.md`](./links-resolution-and-cycles.md) | How are dependency links declared, resolved across moves, cycle-checked, scanned, and preserved on rollback? | Frontmatter declaration schema, stored attribution labels, cycle/self refusal messages, file modes, `ticket_dependencies` schema |
| [`graph-reads-and-ticket-diagram.md`](./graph-reads-and-ticket-diagram.md) | How do `GET /v1/tickets/{id}/graph`, `flapboard graph`, `/v1/ui/tickets/{id}`, and the React SPA ticket diagram expose visible plans? | Graph route query bounds, BFS traversal limits, attribution states, `incomplete_reasons`, SPA vs server `GraphView` boundary |
| [`fulfillment-events-and-subscriptions.md`](./fulfillment-events-and-subscriptions.md) | How do five-state fulfillment, blocker-filtered events/attention, and lifecycle subscriptions notify participants without leaking hidden siblings? | Five fulfillment states, dependency event names, transition categories and aliases, `subscriptions.yaml` schema, SQLite `targetSchemaVersion`, `ticket:subscribe` action |
| [`human-requests.md`](./human-requests.md) | How are human decisions and approvals filed, answered, fulfillment-guarded, maintained via `request:maintain`, and redacted? | Request/response sidecar paths, outcome enums, dedicated routes and error codes, `request:maintain` field set and alias |

## Briefing a Designer Without Source Code

- **Changing compartment visibility, read policy, or Web sidebar/board counts:** Read this page and [`read-gate-and-web-aggregates.md`](./read-gate-and-web-aggregates.md).
- **Changing `depends_on` storage, ID allocation, move semantics, or cycle validation:** Read this page and [`links-resolution-and-cycles.md`](./links-resolution-and-cycles.md).
- **Changing graph pagination, edge attribution redaction, `flapboard graph`, or wiring the React SPA to `GraphView`:** Read this page and [`graph-reads-and-ticket-diagram.md`](./graph-reads-and-ticket-diagram.md).
- **Changing fulfillment classification, `ticket.dependency_*` events, attention catch-up, or lifecycle subscriptions:** Read this page and [`fulfillment-events-and-subscriptions.md`](./fulfillment-events-and-subscriptions.md).
- **Changing human decision/approval workflows, `409 request_unfulfilled`, or `request:maintain`:** Read this page and [`human-requests.md`](./human-requests.md).

## What This System Is Not

- **Not a workflow engine or scheduler:** Dependencies never gate status changes, start child tasks, compute completion percentages, or infer execution order.
- **Not a separate delivery entity:** Ordinary tickets carry dependencies and grow plans without changing kind or creating a second lifecycle.
- **Not a substitute for host human authorization:** Human requests record conversation outcomes as graph evidence; host-admin approval for `/outbox`, `require_human`, and external publishing remains governed by [`policy-bindings.md`](../policy-bindings.md) and [`github-pr-lifecycle.md`](../github-pr-lifecycle.md).
- **Not yet full `GraphView` rendering in the React SPA:** `/v1/ui/tickets/{id}` builds and returns `GraphView`, but the React `TicketPage` currently passes only direct `DependsOnRefs`/`BlocksRefs` to `DependencyGraph` (see [`graph-reads-and-ticket-diagram.md#verified-implementation-asymmetry-in-the-react-spa`](./graph-reads-and-ticket-diagram.md#verified-implementation-asymmetry-in-the-react-spa)).

## Why It Is This Way

All twelve decisions below (`TG-D1` through `TG-D12`) were settled as designer decisions (owner may overturn) during the build and are preserved here so future refactors do not undo deliberate constraints.

| ID | Decision | Verified in |
| :--- | :--- | :--- |
| `TG-D1` | Project discovery and current-owner ticket reads evaluate target compartment boundaries against a fail-closed `private` default, honoring additive project `visibility` and roadmap-entry visibility/audience tags; reading a ticket requires both checks. | [`read-gate-and-web-aggregates.md`](./read-gate-and-web-aggregates.md) |
| `TG-D2` | Web reads follow one strict six-level precedence (`Authorization` bearer, valid login cookie, human session, allowlisted Tailscale, auth-disabled local/scoped, anonymous); stale login cookies establish no identity and never displace a verified human session, and only a host human session supplies human authority. | [`read-gate-and-web-aggregates.md`](./read-gate-and-web-aggregates.md) |
| `TG-D3` | Project discovery surfaces (including `RoadmapCount` under `roadmap:read`) stay separate from `ticket:read` aggregates; ticket aggregates use allowlist-scoped SQL `*ForProjects` on the fast path and recompute in Go over `allowsTicket`-permitted rows in `internal/server` whenever conditional per-ticket rules apply, keeping `internal/index` decoupled from `internal/policy`. | [`read-gate-and-web-aggregates.md`](./read-gate-and-web-aggregates.md) |
| `TG-D4` | Store each link's declaration in an additive `dependency_declarations` frontmatter list written atomically with `depends_on` (not in a sidecar and never in ticket JSON), using authenticated `principal` separately from informational `actor`; an older daemon rewrite degrades attribution to `unknown` without ever dropping links. | [`links-resolution-and-cycles.md`](./links-resolution-and-cycles.md) |
| `TG-D5` | Mark human requests with write-once `<ticket dir>/request.yaml` and responses with write-once `<ticket dir>/responses/<comment ULID>.yaml` keyed by comment ULID rather than a new kind or frontmatter, so older daemons ignore and preserve records across rollbacks; redact `requester` and `recorder` via the read gate's actor check. | [`human-requests.md`](./human-requests.md) |
| `TG-D6` | Recording a response never changes status; setting `status: resolved` on a request returns `409 request_unfulfilled` unless `latest_outcome` (derived on read from the highest comment sequence number, never creation timestamps) is `answered` for a decision or `granted` for an approval. | [`human-requests.md`](./human-requests.md) |
| `TG-D7` | `request:maintain` is a fallback evaluated only on `PATCH /v1/tickets/{id}` after `ticket:update` refuses, only for a binding principal matching the ticket's `requester` with a qualifying `reporter`/`maintainer` pair on the project, and only when every body key is one of ten request fields; `allow` rules never grant it, while `deny`/`require_human` rules naming `ticket:update` constrain it. | [`human-requests.md`](./human-requests.md) |
| `TG-D8` | Requests and responses are written only through `POST /v1/requests` and `POST /v1/tickets/{id}/responses`, writing record files before Markdown; ordinary routes reject reserved keys with `400 reserved_key`, older daemons return plain `404` reported as version skew without fallback, and responses are always internal and never grant human authority. | [`human-requests.md`](./human-requests.md) |
| `TG-D9` | One `DependencyResolver` (canonical ID, then unique alias holder; else dangling/ambiguous) and one `ComputeDependencyLinks` function serve validation, live indexing, moves, and two-pass `Rebuild`; sequence allocation skips IDs held as moved-from aliases or named in `depends_on`, and multi-reference links collapse by earliest `declared_at`. | [`links-resolution-and-cycles.md`](./links-resolution-and-cycles.md) |
| `TG-D10` | Cycle validation checks reachability only from net-new resolved targets remaining after removals and prints only the dependent canonical ID and caller-sent target string; reindex retains legacy one-edge self-loops and multi-edge cycles for `InspectDependencyGraph`; dependency graph scans match `LoadAll` (`os.Stat` on `ticket.md` only) separately from sequence reservations, failing closed on unreadable `ticket.md` only during checked writes. | [`links-resolution-and-cycles.md`](./links-resolution-and-cycles.md) |
| `TG-D11` | `GET /v1/tickets/{id}/graph` and `flapboard graph` serve policy-filtered, keyset-paginated one-level neighborhoods with `scope: "visible_only"`, bounded visible-only upstream `declined_prerequisites` (stopping at `fulfilled`), visible `issues`, completeness reasons, and three-state edge attribution (`recorded`, `unknown`, all-or-nothing `withheld`). | [`graph-reads-and-ticket-diagram.md`](./graph-reads-and-ticket-diagram.md) |
| `TG-D12` | Replace terminal-equals-fulfilled with the five-state fulfillment classifier, emit `ticket.dependency_declined` and `ticket.dependency_unfulfilled` alongside fulfillment-gated `ticket.dependency_resolved` / `ticket.all_dependencies_resolved`, project resolution events per viewer over an internal `unfulfilled_blockers` snapshot (normalizing pre-snapshot events with `snapshot_unavailable: true`), filter attention blockers via `ListAttentionWithBlockerFilter`, and store opt-in lifecycle subscriptions in `<ticket dir>/subscriptions.yaml` (added in SQLite v22, currently v23) authorized by `ticket:subscribe`. | [`fulfillment-events-and-subscriptions.md`](./fulfillment-events-and-subscriptions.md) |

## Owning Packages

| Package | Role |
| :--- | :--- |
| `internal/model` | `DependencyDeclaration`, `DependencyResolver`, `ComputeDependencyLinks`, `TicketGraph`, five-state fulfillment, `HumanRequest`, `RequestResponse`, `LifecycleSubscription`, transition normalization and classification |
| `internal/policy` | `ActionProjectDiscover`, `ActionTicketRead`, `ActionTicketSubscribe`, `ActionRequestMaintain`, role grants and precedence |
| `internal/store` | Atomic `ticket.md` writes, `nextSequenceLocked` reservations, `loadDependencyGraphLocked`, `request.yaml`, `responses/<ULID>.yaml`, `subscriptions.yaml` |
| `internal/index` | Ephemeral SQLite schema v23 (`ticket_dependencies`, `ticket_lifecycle_subscriptions`), two-pass `Rebuild`, `InspectDependencyGraph`, `*ForProjects` aggregates, `ListAttentionWithBlockerFilter` |
| `internal/hub` | `planDependencies`, cycle checks, declaration attribution, fulfillment notifications across status-mutation paths, request filing/responses/fulfillment guard, subscription writes |
| `internal/server` | `webReadContext`, `readGate`, `webAggregates`, `/v1/tickets/{id}/graph`, `/v1/tickets/{id}/subscriptions`, `/v1/requests`, `/v1/tickets/{id}/responses`, `enforceUpdateTicketPolicy`, SSE projection, `/v1/ui/tickets/{id}` |
| `internal/web` | `TicketPageData`, `TicketGraphView`, `buildTicketGraph` view-model formatting |
| `internal/cli` | `graph`, `subscribe`, `unsubscribe`, `file --request`, `comment --response --respondent`, version-skew `404` reporting |
| `frontend/src` | React SPA `TicketPage` and `DependencyGraph` component |

**Reads with:** [`policy-bindings.md`](../policy-bindings.md) (approved `(project, role)` pairs and `request:maintain` role rules), [`agent-attention-and-duty.md`](../agent-attention-and-duty.md) (project-duty attention and watermark model), [`survey-pause-and-lifecycle.md`](../survey-pause-and-lifecycle.md) (watch epoch recovery and `resync_required`), [`scoped-docs-and-roadmaps/README.md`](../scoped-docs-and-roadmaps/README.md) (compartments, visibility tiers, and roadmap sharing), [`policy-and-external-lifecycle.md`](../../design/policy-and-external-lifecycle.md) (policy engine foundation and unshipped trust-history design).

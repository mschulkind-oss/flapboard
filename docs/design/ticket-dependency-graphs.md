---
title: Ticket dependencies describe outcomes, not a schedule
status: accepted
stage: DECIDED
next: Implement the graph after policy enforcement and disclosure checks.
summary: Any ticket can anchor a cross-project dependency diagram that includes human work.
---

# Ticket dependencies describe outcomes, not a schedule

**Status:** 2026-12-18. Flapboard already shows direct dependencies. The interactive graph, fulfillment rules and link declaration record below are decided, not yet shipped.

**Needs your ruling:** None. Implementation authorized; the diagram remains in scope.

**Reads with:** [Implementation notes](ticket-dependency-graphs-plan.md) and [project visibility](scoped-docs-and-roadmaps.md).

## A ticket is the outcome at the end of its own plan

A client team needs an export feature. The storage team agrees to supply a snapshot. Later it discovers that producing the snapshot needs a format decision and two pieces of work. It adds prerequisites to its existing ticket. The client team's link still points to the same promise.

An arrow points **from a required outcome to the outcome that needs it**. For example, the export ticket declares that it needs the snapshot, so the arrow points from snapshot to export. Follow arrows backward from any ticket to read its plan.

```mermaid
flowchart TD
    subgraph Storage
        schema["Agree on snapshot format"] --> writer["Write snapshot"]
        schema --> reader["Verify snapshot reader"]
        writer --> snapshot["Provide snapshot"]
        reader --> snapshot
    end
    subgraph Client
        ui["Build export controls"] --> preview["Provide test build"]
        snapshot --> preview
        preview --> ship["Deliver export feature"]
    end
    subgraph Human
        qa["Try export and report acceptance"]
    end
    preview --> qa
    qa --> ship
```

The client can start the controls before the format is agreed. The human can discuss test cases before there is a build. Even if all the prerequisites are fulfilled, the client team still reports whether it delivered the feature.

This is a **directed acyclic graph (DAG)**: arrows have a direction, and following them can never bring you back to the starting ticket. That ordering describes what outcomes depend on, not when people should start or finish. Flapboard does not schedule work, dispatch agents, retry jobs, impose deadlines or gate status changes on the graph.

## Approaches

- **Separate delivery records** would allow competing drafts of a plan without filing tickets. They would also require a second identity, history and set of permissions for the same outcome.
- **A special delivery kind or explicit plan switch** would make deliveries easy to list, but require someone to decide when a bug or feature becomes a delivery.
- **Chosen: ordinary tickets and dependencies.** No conversion, second lifecycle or membership list. A small ticket can grow a plan without changing kind. The trade-off is intentional: a large graph alone does not identify a formally committed initiative.

## Each owner declares what their ticket needs

The owner of the dependent ticket controls its prerequisite list. The owner of the prerequisite controls how to deliver it. A request to another project does not bind that project to accept, prioritize or execute it. Filing permission alone does not grant ongoing control of someone else's plan.

Record the declaring project and the authenticated principal for each new link, separately from the current owners of its endpoints. The principal is the identity the server derives from the request's credentials. The request's effective actor may be kept alongside it as informational context, but it never stands in for the principal. That actor is the `X-Actor` value the write handler reads, whether the client sent it or the server filled it in ([details](#record-each-declaration-beside-its-link)). After a move, the new owner controls future edits; the original declaration remains attributable. Show unknown attribution on older links rather than guessing. The same prerequisite may serve many plans. Removing one link neither deletes the ticket nor changes any other plan.

### Record each declaration beside its link

These are designer decisions the owner may overturn ([TG-D4](#decision-ledger)). A **declaration** is the record of who added one link: the project that owned the dependent ticket when the link was added, the authenticated principal that made the write, the request's effective actor, and when.

- **Where it lives.** Store declarations in the dependent ticket's `ticket.md` frontmatter as an additive `dependency_declarations` list next to the unchanged `depends_on` list. Each entry has `target`, `project`, `principal`, `actor` and `declared_at`. `target` is byte-for-byte the `depends_on` entry it describes. The link and its declaration are written in one atomic file replacement, under the same store lock that validates the final link set.
- **Which project and identity.** `project` is the dependent ticket's project at the moment of the write. It is copied, never looked up later, so moving either endpoint leaves it unchanged. `principal` is the authenticated identity: the ID of the policy principal the server derives from the request's bearer token, such as `participant:<name>`, `project:<slug>`, `jail:<name>` or `hub:<name>`. For binding tokens, it is the same identity that tg-2 audit logs record as `participant`. `actor` is the effective `X-Actor` value the write handler reads through `requireActor`. That is the value the client sent or, when the client sent none, the default `enforceTokenScope` fills in: `participant:<name>` for binding tokens and `project:<slug>/agent` for single-project scoped tokens. For any other token, `requireActor` refuses a write without `X-Actor`. `actor` is kept as informational context only. The server checks `X-Actor` against scope only for scoped and binding tokens, a binding token may also name its jail, and an unscoped token can assert any value. So `actor` never stands in for `principal`. If a hub caller supplies no principal, the hub writes no declaration and the link reads as `unknown`; it never copies `actor` into `principal`. None of these fields grants future control: the current owner of the dependent ticket edits its list.
- **Add, re-add and remove.** Adding a link that already exists after alias resolution changes nothing and keeps the original declaration. Removing a link removes its declaration in the same write. Adding it again later is a new declaration with new attribution. If the hub rewrites a `depends_on` entry, for example to a current canonical ID, it rewrites the paired `target` in the same write.
- **Unknown attribution.** A `depends_on` entry with no paired declaration has unknown attribution. This covers links written before this change, by hand or by an older daemon. A declaration with no matching `depends_on` entry is ignored on read and dropped on the next hub write of that ticket. It is never shown as a link. Reindex never invents, repairs or deletes declarations.
- **Older binaries.** Older binaries ignore the unknown key when reading, so they keep every link. A pre-tg-7 daemon that rewrites a ticket drops the list, so that ticket's links fall back to unknown attribution. They are never attributed to the wrong declarer. This is how declarations meet the [compatibility rule](#a-dependency-never-widens-access): a rollback can lose attribution but never links. A separate sidecar file would survive older writers, but it was rejected. It cannot be replaced atomically with `ticket.md`, and an older daemon that removed and then re-added a link would leave the old attribution attached to the new link.
- **Who can read it.** Declarations stay out of existing ticket JSON until graph reads apply the same visibility checks to the target, the declaring project, the principal and the actor. Ticket JSON is redacted by a fixed list of reference fields, and a new field is not on that list, so exposing it there would leak hidden references. Graph reads and the CLI label each link's attribution as `recorded` (with project, principal, actor and time), `unknown` (no declaration) or `withheld` (a declaration exists, but the viewer may not read its project or identity). `unknown` never stands in for `withheld`.

Agents may split, replace or rearrange their own work without a plan approval step. If two teams need different integration criteria, each can add its own acceptance ticket after the shared outcome. No project needs to expose its internal task list.

### Keep plans editable without introducing loops

Resolve old IDs and aliases before comparing tickets. Adding an existing link or removing an absent one has no effect. Check the proposed final set of links, including removals, as one change. Reject missing targets, self-links and indirect loops before writing. Serialize validation with the canonical write so simultaneous opposite links cannot both succeed. A refusal leaves the old links intact and identifies the conflicting path only to the extent permitted.

Existing files or older writers can contain dangling links or loops. Stop traversal at a missing target or a repeated path, flag the affected visible plan as incomplete and permit repairs. A shared prerequisite reached by two paths is one ticket, not a loop. Never silently delete links during reindex.

## Human decisions and tests are ordinary work

A requester can file a decision, review, hands-on test or acceptance ticket in an adopted project representing a person. Include the question or criteria, relevant materials and the requested outcome. Connect each ticket at the point where its outcome matters. A feature can have none, one or several. The person's ordinary project list collects their work across requesters.

The requesting agent can bring up the ticket in conversation and record the human's response under the agent's own identity. The record distinguishes who requested the work, who responded and who recorded it. Give an authorized requester permission to maintain that request, not blanket control of the person's project. Another authorized agent can work from the same queue. No personal agent or new browser controls are required.

If testing finds defects, record the feedback, keep acceptance outstanding and add repair tickets before the next test. If the human declines approval, record the refusal rather than marking approval fulfilled. A ticket asking for a **decision** can be fulfilled by a “no”; one asking for **permission** cannot. An agent's report never substitutes for a separately required human authorization, such as approval to publish externally.

## Show what is known without inventing a status

The owner reports the ticket's lifecycle status. The graph reports relationships and observable facts. If alignment is the work, file “Agree on snapshot format” and show its real status. Do not infer “blocked on alignment” from prose or inactivity.

The following defaults govern how a prerequisite's status appears to its dependents:

| Prerequisite | What its dependent sees |
| :--- | :--- |
| `resolved` | Fulfilled. The owner reports that the requested outcome exists. |
| `wontfix` or `dismissed` | Declined. Keep the link and flag the affected path for repair. |
| `closed` or `upstreamed` without evidence of fulfillment | Finished without confirmed delivery. Do not announce success. The owner can clarify the outcome or the dependent can revise its plan. |
| Open, active, paused or reopened | Outstanding. Show the actual status. Reopening withdraws earlier fulfillment. |
| Unknown or unavailable | No claim of fulfillment. Respect visibility limits below. |

A ticket with no prerequisites has none outstanding. That does not mean it has started. A ticket with every prerequisite fulfilled is not automatically complete. Show a rejected prerequisite along the outstanding paths to the selected ticket, even several levels deep. Stop propagating problems at a fulfilled ticket: if storage delivered another way, the client can rely on that outcome. Expanding storage's own plan still shows what happened. Never rewrite downstream statuses.

## The diagram is part of the first release

Open the graph at any readable ticket, including a ticket with no links. Show its prerequisites and let readers follow dependents to see what relies on it. Keep the selected outcome identifiable while navigating. Label nodes with ticket, owner and actual status. Group by project, expand or collapse a contribution, and let readers inspect who declared a link. Preserve crossing links and show a shared ticket once, even when different groups need it.

Readers can highlight active work, outstanding human requests and declined paths without relying on color alone. Keep a keyboard-accessible linked list with the same facts. Agents can read the same nodes, links, owners, statuses and completeness information as structured data through the API and CLI. Neither surface infers a percentage, predicted finish or execution order. Detailed metrics and dedicated dashboards can follow separately.

**Loading rule:** start with the selected ticket and its immediate neighbors. Expand one level at a time, with at most 100 visible neighbors per page in stable ticket-ID order. Offer continuation for more. Distinguish collapsed or partially loaded work from an empty plan. Never report a whole-plan result from a partial traversal. If a read fails, keep the last visible context marked stale and offer refresh.

## Notifications inform participants without directing them

A connected project can subscribe to any lifecycle transition of a readable ticket, including starting, pausing, declining, fulfilling and reopening. Select individual transitions or all of them. Subscribing does not create a dependency. A dependency is on the ticket's outcome, never on a transient status. If another project needs an intermediate outcome, give that outcome a ticket.

Notify direct dependents when fulfillment changes or a prerequisite is declined. Announce that all requirements are fulfilled only when the last outstanding requirement is satisfied. A rejection must never generate that announcement. A shared prerequisite may affect several tickets; identify each affected relationship without duplicating notices merely because several paths reach it. A notice invites inspection, never an automatic transition.

Use existing watch and catch-up behavior. Recheck current state after a gap or an index rebuild rather than assuming missed events meant success. Repeated delivery of an event does not represent a second decision. Preserve existing direct ticket links, watch clients and event names for their valid cases; add new information without requiring simultaneous upgrades.

## A dependency never widens access

Do not release cross-project graphs or new notifications until the same visibility checks cover every way to read them. Existing direct links are not proof of that coverage.

Apply the [read and discovery rules](scoped-docs-and-roadmaps.md#31-compartments-and-read--discover-policy) before exposing tickets, link attribution, paths, notifications or counts. Do not connect two visible tickets through a hidden one or reveal a hidden project's existence through a placeholder. If the viewer may know a requirement exists but not its contents, show only the permitted fact. Otherwise describe results as covering visible work only. Recheck access on delivery and replay, including after ownership changes.

Keep tickets and durable relationship facts in canonical Markdown. SQLite remains a rebuildable index. Existing `depends_on` lists remain readable; older records need no conversion. New metadata must survive supported older writers or remain disabled until a compatible rollout. If indexing fails after a canonical write, recover from the recorded links rather than accepting a second conflicting edit against stale data.

### Existing resources and web readers

These are designer decisions the owner may overturn. They apply to [existing read surfaces](ticket-dependency-graphs-plan.md#task-tg-1a-apply-read-and-discovery-decisions-to-existing-surfaces) before graph exposure.

**Disclosure inputs.** Evaluate discovery against the candidate project and ticket reads against the current owner after alias resolution. Use each project's effective boundary. Projects and ordinary tickets default fail-closed to the [private default](scoped-docs-and-roadmaps.md#OQ-DR1) with no audience tags unless an additive project `visibility` (or roadmap entry visibility and audience tags for `kind: roadmap` tickets) is configured. A compartment grant alone cannot disclose a private resource. Showing a ticket requires both project discovery and ticket read permission.

**Web reads.** An explicit authorization header requires a valid bearer. Without that header, a valid web token cookie carries the same limits as its bearer. A stale cookie establishes no identity or scope and cannot block a verified human session. Only that session supplies human authority. Accepted Tailscale logins and auth-disabled local access supply non-human hub identities for reads only. Preserve trusted scope restrictions throughout; never retry a policy denial under another identity.

**Web aggregates.** Separate project discovery from ticket-read aggregation. Project listings, dropdowns, external source lists, and `RoadmapCount` iterate over discoverable projects (`project:discover`), with `RoadmapCount` evaluating `roadmap:read` per roadmap entry rather than `ticket:read`. Ticket-read aggregates (sidebar project open/total counts, flow stats and `WaitingMost`, outgoing counts, active survey counts and lists, external summaries, and outbox counts) use allowlist-scoped SQL aggregates on the fast path when no candidate project has conditional per-ticket rules (`hasConditional == false`), and fall back to recomputing those aggregates in Go inside `internal/server` over `allowsTicket`-permitted rows whenever any candidate project has conditional per-ticket rules (`hasConditional == true`). Keeping policy evaluation in Go preserves the pure-policy / SQLite-index boundary while ensuring neither conditionally allowed tickets drop to zero nor conditionally forbidden tickets leak into counts.

## What a working version must demonstrate

Use the export example to verify that the client can start early, storage can expand its contribution without rewiring the client, and the human request appears in the person's queue. Decline one deep prerequisite, deliver by another route, then reopen the snapshot. The diagram, agent output and notifications must agree on each change without altering any other ticket's lifecycle.

Repeat with a shared prerequisite, a moved ticket, concurrent opposite links, a restricted viewer and an index rebuild. Verify that every visible link retains its meaning and that no hidden work or human authority is disclosed or granted by the graph.

## Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| TG-D1 | Designer decision, owner may overturn: project discovery and current-owner ticket reads use the target boundary and fail-closed private default (honoring additive project `visibility` and roadmap entry visibility/audience tags when set). Require both checks for tickets. | 2026-12-16 | [Disclosure inputs](#existing-resources-and-web-readers) | — |
| TG-D2 | Designer decision, owner may overturn: enforce bearer and valid cookie scopes; stale cookies do not displace verified human sessions. Trusted Tailscale and auth-disabled web readers use non-human hub identities. | 2026-12-15 | [Web reads](#existing-resources-and-web-readers) | — |
| TG-D3 | Designer decision, owner may overturn: separate `project:discover` surfaces (including `RoadmapCount` evaluated per entry under `roadmap:read`) from `ticket:read` aggregates; use allowlist-scoped SQL `*ForProjects` aggregates when no candidate project has conditional per-ticket rules, and recompute ticket aggregates in Go over `allowsTicket`-permitted rows in `internal/server` when conditional rules apply. | 2026-12-17 | [Web aggregates](#existing-resources-and-web-readers) | — |
| TG-D4 | Designer decision, owner may overturn: store each link's declaration (`target`, declaring `project` copied at write time, authenticated `principal` ID from the request's bearer token, informational effective `X-Actor` (client-sent or server-filled) as `actor`, `declared_at`) in an additive `dependency_declarations` frontmatter list. Write it atomically with `depends_on`. Re-adding after removal is a new declaration; adding an existing link keeps the original. Links without a declaration are `unknown`, and an attribution the viewer may not read is `withheld`. Declarations stay out of ticket JSON until policy-filtered graph reads expose them. A pre-tg-7 daemon rewrite can degrade attribution to `unknown` but never drops links. A sidecar file was rejected, and so was treating `X-Actor` as authenticated. | 2026-12-18 | [Record each declaration beside its link](#record-each-declaration-beside-its-link) | — |

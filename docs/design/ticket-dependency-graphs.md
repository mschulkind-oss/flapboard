---
title: Ticket dependencies describe outcomes, not a schedule
status: accepted
stage: DECIDED
next: Implement the graph after policy enforcement and disclosure checks.
summary: Any ticket can anchor a cross-project dependency diagram that includes human work.
---

# Ticket dependencies describe outcomes, not a schedule

**Status:** 2026-12-18. Flapboard already shows direct dependencies. The interactive graph, fulfillment rules, link declaration record and human-request records below are decided, not yet shipped.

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

### Resolve references the same way everywhere

These are designer decisions the owner may overturn ([TG-D9](#decision-ledger)). They keep a reference's meaning fixed after it is written, so that live writes and reindex produce the same links and the same attribution.

- **One resolver.** A `depends_on` entry is a **reference**: the string as written. It resolves to the ticket whose canonical ID equals it. Otherwise it resolves to the one ticket that holds it as a moved-from alias. If no ticket matches, it is **dangling**. If no ticket has that canonical ID and two or more tickets hold it as an alias, it is **ambiguous** and treated like a dangling reference. Ambiguity can only come from stores written before this change or by an older daemon. The hub's link validation, live indexing and reindex all use this rule. The index finds alias holders from each ticket's stored aliases (`tickets.aliases_json`), because the `ticket_aliases` table keeps one holder per alias. General ticket lookups such as `show` keep their current behavior.
- **IDs that references can name are never handed out again.** When the store picks the next sequence number for a create or a move destination, it starts where it does today and skips any number already in use. A number is in use if some ticket in the store holds that ID as a moved-from alias, or names it in `depends_on`. So moving the highest-numbered ticket out of a project no longer frees its ID for the next ticket. A new ID therefore has no references and no alias holders. Allocation alone never makes an existing reference start pointing at a ticket, so no existing ticket gains a link *into* a new or moved ticket. The only links that can appear are the ones a ticket declares in its own `depends_on`, and only `CreateTicket` and `UpdateTicket` write those. Both are validated. A create may declare outgoing links. They resolve against the store as it was before the new ID was allocated, and each is refused if its target is missing, ambiguous, or the new ticket itself. Nothing points at the new ticket yet, so its outgoing links cannot close a loop; the hub still runs the same check over the proposed set. A move writes no `depends_on` entries. It only turns canonical references to the old ID into alias references to the same ticket, or, in legacy ambiguous data, makes a reference ambiguous and drops a link. A move therefore never adds a link and needs no graph check.
- **Rows are derived per dependent, never patched.** The index stores each ticket's raw declaration list beside its raw `depends_on` list, so it can rebuild a dependent's links without reading `ticket.md`. A dependent's link rows are always replaced as a set. One function computes them from that dependent's raw references, its declarations and the resolver, and live indexing and reindex both call it. Reindex calls it only after every ticket and alias has been loaded, so the result does not depend on file order. When a move changes what the old ID means, the index recomputes every dependent that names the old ID or has a row pointing at it. It never copies declarations from existing rows. A dangling or ambiguous reference keeps a row under the reference's canonical form, or under the trimmed raw string if it does not parse, and that row counts as a dangling target.
- **Several references to one target.** A dependent has one link per resolved target. If two of its references resolve to the same ticket, for example an old ID and its current ID, the link carries the paired declaration with the earliest `declared_at`. A tie goes to the reference listed first in `depends_on`. A reference with no declaration adds no attribution, so the link reads `unknown` only when none of its references has a declaration. Hub writes never create this shape, because adding a link that already exists after alias resolution changes nothing. It only appears in hand-edited files or older data. Removing a link removes every reference that resolves to that target, along with their declarations. A dangling or ambiguous reference is removed when the removal names it exactly, compared in canonical form.
- **Duplicate declarations.** A declaration pairs with the reference whose string equals its `target` exactly. If two declarations share one `target`, the first in list order pairs and the rest are orphans: ignored on read and dropped on the next hub write.

### Validation, store scans and legacy loop retention

These are designer decisions the owner may overturn ([TG-D10](#decision-ledger)). They settle the exact boundaries between pre-lock planning, store scanning, allocation reservations and legacy-loop indexing.

- **Net-new cycle check and error scope.** Dependency writes apply adds and removes first to form the proposed final link set, then check reachability only from net-new resolved targets that remain in that final set (targets resolved in the proposed final set that were not resolved targets of the ticket's pre-mutation `depends_on`). A target added and removed in the same write adds no link and is not rejected as a cycle, and pre-existing legacy loops do not block repairs or unrelated valid edits. Cycle refusals name only the dependent ticket's canonical ID and the caller-sent target reference — never intermediate nodes and never a different resolved canonical ID — so a refusal never discloses hidden tickets or move destinations. Pre-lock roadmap planning resolves non-roadmap tokens through the store's TG-D9 resolver rather than the single-holder `ticket_aliases` index, so an ambiguous alias is always refused as missing before any self-link check or roadmap materialization.
- **Legacy loop retention.** After applying the TG-D9 resolution and multi-reference collapse rules, the shared per-dependent row computation retains a row for every distinct projected target (`(ticket_id, depends_on_id)`), including legacy one-edge self-loops (`depends_on_id == ticket_id`) as well as multi-edge cycles and dangling or ambiguous targets. Two references that project to the same target (including a legacy self-loop named by both canonical ID and old alias) still collapse to one row carrying the earliest `declared_at`, with ties going to `depends_on` order. Reindex preserves every distinct looping link as an inspectable row rather than dropping direct self-references; hub writes still refuse adding self-links.
- **Resolver membership vs. allocation reservations.** The store's TG-D9 resolver includes only ticket directories whose `ticket.md` passes `os.Stat` (skipping missing files and stat errors, matching `LoadAll`'s ticket-membership test) and decodes via `readTicketMarkdown` on that `ticket.md` file path, keyed by the decoded `ticket.md` ID; comments and `request.yaml` are not read by the dependency scan and remain bundle-load concerns of `readTicketDir` / `LoadAll`. Empty or orphan directories without `ticket.md` are never resolvable tickets, so the store and index resolvers agree on alias resolution when an empty directory shares an alias's ID. Sequence allocation (`nextSequenceLocked`) still counts every directory name in the target project directory (including empty/orphan directories) and gathers ID reservations (`aliases` and `depends_on` from readable `ticket.md` files) independently of the dependency graph. Moves, ordinary creates with no outgoing links, and updates with no dependency changes never build the dependency graph and skip unreadable `ticket.md` files during reservation scans. Checked dependency writes (creates with outgoing links and updates with dependency adds or removes) build the dependency graph under the store mutex and fail closed if any statted `ticket.md` fails to decode.

## Human decisions and tests are ordinary work

A requester can file a decision, review, hands-on test or acceptance ticket in an adopted project representing a person. Include the question or criteria, relevant materials and the requested outcome. Connect each ticket at the point where its outcome matters. A feature can have none, one or several. The person's ordinary project list collects their work across requesters.

The requesting agent can bring up the ticket in conversation and record the human's response under the agent's own identity. The record distinguishes who requested the work, who responded and who recorded it. Give an authorized requester permission to maintain that request, not blanket control of the person's project. Another authorized agent can work from the same queue. No personal agent or new browser controls are required.

If testing finds defects, record the feedback, keep acceptance outstanding and add repair tickets before the next test. If the human declines approval, record the refusal rather than marking approval fulfilled. A ticket asking for a **decision** can be fulfilled by a “no”; one asking for **permission** cannot. An agent's report never substitutes for a separately required human authorization, such as approval to publish externally.

### Recording requests and responses

These are designer decisions the owner may overturn ([TG-D5 to TG-D8](#decision-ledger)). They give [tasks tg-9 to tg-9e](ticket-dependency-graphs-plan.md#task-tg-9-support-human-requests-as-ordinary-tickets) a concrete on-disk and wire contract.

- A **human request** is an ordinary ticket with a request record.
- A **response** is an ordinary comment with a response record.
- A **record file** is a small YAML file the hub writes once, beside the ticket's canonical Markdown, and never rewrites.
- A **principal ID** is the authenticated identity the server derives from the caller's credentials, as in [Record each declaration beside its link](#record-each-declaration-beside-its-link): for example `participant:<name>` for a binding token. It never comes from a request body or the informational `X-Actor` header.
- A **binding principal** is a caller authorized through approved `(project, role)` pairs: principal kind `participant`, or a principal that carries bindings. The server already uses this test before evaluating write policy. Every other caller (legacy project tokens, hub tokens, verified human sessions) is a **non-binding principal**. This section leaves their write checks unchanged.

**Marking the ask.** No new kind is added, and no project-level "personal" marker is needed. Any ticket in an adopted project other than `inbox` may have a request record at `<ticket dir>/request.yaml`:

```yaml
type: approval            # decision | approval
requester: participant:qa-bot
filed_at: 2026-12-18T10:00:00Z
```

- `type: decision` asks the person to choose. Any recorded answer, including “no”, fulfills it.
- `type: approval` covers permission, review, hands-on test and acceptance. Only a recorded grant fulfills it.
- The hub sets `requester` to the filer's principal ID, whatever the principal kind. The type is fixed once filed, so nobody can switch an approval to a decision after hearing “no”.
- Title, body and kind stay ordinary. The question, criteria, materials and requested outcome go in the body.

**Recording a response.** Each response comment has a record at `<ticket dir>/responses/<comment ULID>.yaml`.

The store already names every new comment file `<timestamp>-<comment ID>-<ULID>.md`. A **ULID** (Universally Unique Lexicographically Sortable Identifier) is a random identifier the store generates fresh for each comment file. The record takes the ULID from its comment's file name. A comment ID such as `c3` can be reused after a failed write, but a ULID never is, so a record can only attach to the one comment file written for it:

```yaml
outcome: granted          # decision: answered | approval: granted, refused, changes_requested
respondent: matt          # the person who answered, as named by the recorder
recorder: participant:qa-bot
```

- The comment `author` stays the display actor it is today. `recorder` is the hub-set principal ID of the caller.
- `respondent` is required free text. It is the recorder's statement of who answered, not an authenticated identity.
- `outcome` must match the request type:
  - a decision takes `answered`;
  - an approval takes `granted`, `refused` or `changes_requested`.
- Use `changes_requested` for failed QA. Acceptance stays outstanding, and repair tickets join the plan as ordinary prerequisites.

So the three identities live in three places: `requester` in the request record, and `respondent` and `recorder` in each response record. API and CLI JSON add these as `request` on the ticket and `response` on the comment. The ticket's `request` also carries a derived `latest_outcome`: the outcome of the response whose comment has the highest comment sequence number (`c7` is later than `c6`), or empty when none exists.

The store allocates comment sequence numbers under its mutex, one more than the highest existing number, so two live comments on a ticket never share one. Moves keep them. Creation times are not used for ordering: the store truncates them to whole seconds, so a grant and a refusal recorded in the same second could tie.

**Who can read the identities.** The `request` and `response` blocks pass through the existing read gate. `requester` and `recorder` are principal IDs, so the gate blanks each one the viewer may not read as an actor. This is the same check that blanks a comment author naming a hidden project. The redaction applies to every API response that carries a block, not only to list and show. That includes the write routes that return a ticket or comment struct, such as a comment edit or resolve. A record always has both fields, so an empty value in JSON means withheld. `respondent` is free text, like the comment body. Event payloads do not carry the blocks in this task.

**Why record files, not frontmatter.** [Link declarations](#record-each-declaration-beside-its-link) live in frontmatter because each must change in the same write as its paired `depends_on` entry. A request or response record never changes after it is written, and it pairs with a whole ticket or comment, not with an entry in a list. A separate file therefore survives every older writer, which frontmatter would not: an older daemon that rewrote `ticket.md` would drop the request type and so lift the fulfillment guard.

**Dedicated routes, so older daemons write nothing.** Requests and responses are written only through two new routes:

- `POST /v1/requests`: the ordinary ticket-create body plus `type`.
- `POST /v1/tickets/{id}/responses`: the ordinary comment body plus `outcome` and `respondent`.

An older daemon has neither route and answers with a plain `404` (no error code) and writes nothing. The CLI reports that `404` as client/server version skew with an upgrade hint, following the existing `flapboard attention` precedent. It never falls back to the ordinary create or comment routes.

On a tg-9 daemon, the ordinary routes reject a body containing `request`, `response`, `requester` or `recorder` with a `400` naming the dedicated route. The dedicated routes also reject a caller-supplied `requester` or `recorder`. The hub also rejects these:

- a request in `inbox`;
- a response on a ticket without a request record;
- `public` visibility on a response.

**Write ordering and older writers.** Under the store mutex, the hub writes each record file atomically (temp file and rename) *before* the `ticket.md` or comment file it belongs to.

- A crash between the two leaves an orphan record and no ticket or comment. So a failed write never yields an ordinary ticket or comment that was meant to be a request or response.
- Readers ignore a request record in a directory without `ticket.md`; full scans already skip such directories. Every daemon, old or new, counts every ticket directory when allocating the next ticket sequence, including one without `ticket.md`. So the orphan's ticket ID is never given to another ticket, and its record can never attach to an unrelated one.
- Readers ignore a response record whose ULID matches no comment file name. A later comment, even one that takes the same `cN` under an older daemon, gets a fresh ULID and so never picks up the orphan.
- Older daemons read only `ticket.md` and `comments/*.md`. They ignore the record files and never rewrite them.
- Comment edits, resolution and moves rewrite comment files in place. Restamping a comment's creation time renames only the timestamp prefix and keeps the `<comment ID>-<ULID>.md` suffix. So each comment's ULID and sequence number stay fixed. A move renames the whole ticket directory, so the records travel with it.
- Rolling back to an older daemon and forward again therefore loses no canonical request data.
- `flapboard reindex` on a tg-9 daemon rebuilds both records from the files.
- Bridge sync and export do not carry the record files in this task. A bridged copy is an ordinary ticket.

**Fulfillment guard.** Recording a response never changes the ticket's status; the owner or requester still reports it. A tg-9 daemon refuses a change to `resolved` on a request ticket unless `latest_outcome` is `answered` for a decision or `granted` for an approval. The refusal is a `409` with error code `request_unfulfilled`. It names the latest outcome, or says that none exists, and says to record a response first. Every other status, including `wontfix` after a refusal, is unrestricted. A later `refused` or `changes_requested` does not reopen a resolved ticket automatically.

An older daemon does not run this guard. Because `latest_outcome` is derived on read from the surviving records, a request resolved under an older daemon without a fulfilling response stays visible as such. It is never reported as granted.

**Request scope.** A new policy action, `request:maintain`, lets a requester keep their own request current. It applies to binding principals only, on one route, for a fixed set of fields.

- `PATCH /v1/tickets/{id}` first evaluates `ticket:update` exactly as today. If that allows the write, nothing changes. `request:maintain` is a fallback, never a replacement: it is evaluated only when `ticket:update` did not allow the write and both of these hold:
  - the caller is a binding principal whose principal ID equals the ticket's `requester`;
  - every top-level key in the request body is a **request field**: `title`, `slug`, `body`, `status`, `priority`, `severity`, `add_labels`, `remove_labels`, `add_topics` or `remove_topics`.
- A body with any other key gets no fallback, so the `ticket:update` decision stands for the whole request, exactly as today. That covers `add_watchers`, `remove_watchers`, `add_excluded_targets`, `remove_excluded_targets`, `add_depends_on`, `remove_depends_on`, `follow_up_of`, `draft`, `reping`, `reping_targets`, and any key added later. The test is by key presence, so a key sent as `null` or empty still counts. A requester without `ticket:update` therefore cannot change watchers, survey targets or the request's prerequisites through this route. Prerequisites stay with the ticket's owner, as in [Each owner declares what their ticket needs](#each-owner-declares-what-their-ticket-needs).
- Every other route keeps its current check on request tickets, with no substitution. That includes:
  - comment edits and resolution (`PATCH /v1/tickets/{id}/comments/{cid}`, which can also close a linked GitHub issue);
  - adding and removing watchers;
  - acknowledgement;
  - PR action proposals;
  - moves.
- Every other caller gets the `ticket:update` decision exactly as today. That includes a non-binding principal whose ID happens to equal the `requester`. Non-binding principals keep their current write checks, with no narrowing and no widening. Their `requester` value is attribution only.
- Because the fallback runs only after a refusal, no caller who can update a ticket today loses that ability. That includes a participant whose update right comes from a configured `allow` rule rather than a pair.
- Only a pair grants `request:maintain`. `reporter` and `maintainer` binding pairs grant it on their own project only, and only when the ticket's `requester` equals the caller's principal ID. In practice this matters for `reporter` pairs, since `maintainer` pairs already hold `ticket:update`. There is no built-in default for the action, and a configured `allow` rule never grants it, whether the rule names `request:maintain`, `ticket:update` or every action (`*`). The policy engine checks this eligibility before weighing rule effects. A request without a qualifying pair and a matching requester is refused whatever else matched, including a `require_human` rule for a verified human. A requester without a qualifying pair on the ticket's project is therefore refused.
- Configured `deny` and `require_human` rules apply to the action like any other. A `deny` or `require_human` rule whose actions name `ticket:update` also matches `request:maintain`. For an eligible caller, a `deny` refuses and a `require_human` refuses unless the caller is a verified human, as for every other action. A `require_human` rule refuses the update only when the caller is not a verified human, so the fallback is refused for the same reason. So when an explicit rule refused the update, a requester never gets around it.
- Scope is therefore one requester, one ticket, one project and the request fields. It does not cover moves, project routes, other requesters' tickets, or the record files, which no route edits.
- Filing through `POST /v1/requests` evaluates `ticket:file`. Recording through `POST /v1/tickets/{id}/responses` evaluates `ticket:comment`, so another authorized participant can work from the same queue.

**Recording never grants human authority.** A response is evidence in the graph, not an authorization.

- It never sets a principal's human flag or satisfies a `require_human` decision.
- It never approves an outbox item or policy proposal, and never sets `approved_by`.
- No policy decision reads it.
- Response comments are always internal, so a recorded conversation never enters a publish queue.

**Queue.** The person's queue is their project's ordinary list. Text output marks request tickets with their type. There is no separate dashboard and no new browser control.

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
| TG-D5 | Designer decision, owner may overturn: mark a human request with a write-once request record at `<ticket dir>/request.yaml` (`type: decision \| approval`, hub-set `requester` principal ID, `filed_at`) instead of a new kind, project marker or ticket frontmatter field. Record answers as ordinary comments, each with a write-once response record at `<ticket dir>/responses/<comment ULID>.yaml`, keyed by the never-reused ULID in the comment's file name (`outcome`, free-text `respondent`, hub-set `recorder`). Older daemons ignore and never rewrite these files, so rollback loses no request data. JSON exposes the records as `request` and `response` blocks, with `requester` and `recorder` blanked by the read gate's actor check. | 2026-12-18 | [Recording requests and responses](#recording-requests-and-responses) | — |
| TG-D6 | Designer decision, owner may overturn: recording never changes status. A tg-9 daemon refuses `resolved` on a request unless the derived `latest_outcome` (the response on the highest comment sequence number, never a creation-time comparison) is `answered` (decision) or `granted` (approval), returning `409 request_unfulfilled`. `latest_outcome` is derived on read, so a request resolved under an older daemon without a fulfilling response is never shown as granted. | 2026-12-18 | [Fulfillment guard](#recording-requests-and-responses) | — |
| TG-D7 | Designer decision, owner may overturn: new action `request:maintain`, granted by `reporter` and `maintainer` pairs on their own project only when the ticket's `requester` equals the caller's principal ID. Only `PATCH /v1/tickets/{id}` evaluates it, as a fallback after `ticket:update` refuses, only for a binding principal whose ID matches, and only when every body key is a request field (`title`, `slug`, `body`, `status`, `priority`, `severity`, label and topic changes). Any other key, including watcher, survey-target and dependency changes, leaves the `ticket:update` decision standing for the whole request. Comment `PATCH`, watcher, acknowledgement, PR-action and move routes are unchanged. Configured `allow` rules and built-in defaults never grant `request:maintain`. The engine refuses it without a qualifying pair and matching requester before weighing rule effects, so no `require_human` match can allow it either. `deny` and `require_human` rules naming `ticket:update` also match it. Every other caller, including a matching non-binding principal, keeps today's `ticket:update` check. | 2026-12-18 | [Request scope](#recording-requests-and-responses) | — |
| TG-D8 | Designer decision, owner may overturn: requests and responses are written only through new routes `POST /v1/requests` and `POST /v1/tickets/{id}/responses`. Older daemons answer a plain `404` and write nothing, and the CLI reports version skew without fallback. Ordinary create and comment routes reject request and response fields with `400`. Record files are written before the Markdown they belong to. Responses never satisfy `require_human`, approve outbox or policy items, or feed any policy decision, and they are always internal. | 2026-12-18 | [Recording requests and responses](#recording-requests-and-responses) | — |
| TG-D9 | Designer decision, owner may overturn: one resolver for links (canonical ID, then a single alias holder; no match is dangling and two or more holders is ambiguous, treated as dangling). Store sequence allocation skips any number held as a moved-from alias or named in any `depends_on`, so allocation never points an existing reference at a new or moved ticket. Outgoing links that a create declares go through the same validation as updates. A move writes no links and needs no graph check. The index stores each ticket's raw declarations (`tickets.dependency_declarations_json`) and recomputes a dependent's rows as a set with one function shared with reindex. It never patches or merges rows. When several references resolve to one target, the link carries the earliest `declared_at`, with ties going to the first reference in `depends_on` order. Rejected: keeping only the collapsed row, which cannot re-attribute after a meaning change, and checking the move graph before and after the move, where the two checks disagree. | 2026-12-18 | [Resolve references the same way everywhere](#resolve-references-the-same-way-everywhere) | — |
| TG-D10 | Designer decision, owner may overturn: cycle validation walks only net-new resolved targets remaining in the proposed final link set after applying removals, and cycle refusals print only the dependent ticket ID and the caller-sent target string; pre-lock roadmap planning uses the store's TG-D9 resolver rather than the single-holder `ticket_aliases` index; after TG-D9 resolution and multi-reference collapse, the shared row computation retains a row for every distinct projected edge `(ticket_id, depends_on_id)`, including legacy one-edge self-loops (`depends_on_id == ticket_id`) alongside multi-edge loops and dangling or ambiguous targets; store resolver membership matches `LoadAll`'s `os.Stat(ticket.md)` test using decoded `ticket.md` IDs (excluding empty/orphan directories and never reading comments or `request.yaml`), while sequence allocation gathers ID reservations separately so moves, ordinary creates without links, and non-dependency updates never build the dependency graph and proceed past an unrelated unreadable `ticket.md`, whereas checked dependency writes fail closed on unreadable `ticket.md` files. | 2026-12-18 | [Validation, store scans and legacy loop retention](#validation-store-scans-and-legacy-loop-retention) | — |

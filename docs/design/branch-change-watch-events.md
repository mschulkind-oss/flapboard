---
status: accepted
stage: DECIDED
owner: mschulkind
next: "Build the items in §5 under go test -race ./internal/index ./internal/hub ./internal/server ./internal/cli"
---

# Branch-Change Events for Watchers, Without Tickets

**Status:** 2026-12-20. Design settled against `49cfa79`; zero open questions. Not built. Revised the same day to add the hub rollback step, pin the route's check order, exclude audience-mode streams, correct the event's JSON fields, record that unscoped type-filtered watches still receive `store.reindexed`, validate the project slug before any lookup, check `Server.scopeProject` separately from `Server.boundProjects`, and tie the rollback purge to the stopped hub's effective database and store paths (including `serve` overrides).

> **In short.** A caller posts a branch change (project, repository, branch, old revision, new revision) to a new route, `POST /v1/branch-events`, or through a new CLI verb, `flapboard branch-event`. The hub writes one `branch.updated` event to the events log and publishes it on the live bus. It writes no ticket and no Markdown. Watchers receive the event only when they ask for it by type (for example `flapboard watch --project tillr --type branch.updated`). Every subscription that does not name the type, including `watch --for`, `watch --all`, and the Web UI stream, filters exactly as it does today. Older clients that do not pass `--type branch.updated` never see it.

**Why it matters.** Roadmap item 8 asks Flapboard to tell watchers that a branch moved, with the repository, branch, and old and new revisions, without creating a ticket per push (operator request).

**The shape.** One new event type, one new write route, one new CLI verb, and one new rule in `EventFilter.Matches`. No new watch flag, no new query parameter, no new policy action, and no on-disk format change.

**Needs your ruling:** None. The request words, the repository's backwards-compatibility rule in [`AGENTS.md`](../../AGENTS.md), and existing precedents in the tree settle every choice. Every row in the [Decision Ledger](#6-decision-ledger) is the designer's or the operator's, and the owner may overturn any of them.

**Reads with:** [`founding.md` §5.3](founding.md) (event log and watch filters), [`agent-attention-and-duty.md`](../reference/agent-attention-and-duty.md) (how `watch --for` filters events), [`policy-bindings.md`](../reference/policy-bindings.md) (write-route actions).

---

## 1. What exists today

Terms used here:

- **Branch change:** one move of a named branch in a repository from an old revision to a new revision. A revision is a full commit hash.
- **Indexed event:** an event written to the SQLite `events` table, which gives it a `seq` and the current `epoch`, and then published on the live bus. Watchers can replay indexed events with `--since`.
- **Project-level event:** an event whose `project` is set and whose `ticket_id` is empty.

Facts this design relies on, checked at `49cfa79`:

- No route, verb, or event type carries branch or revision changes today.
- The `events` table (`internal/index/index.go`) declares `ticket_id`, `display_id`, `status`, and `kind` as `NOT NULL` text. Project-level events already exist: the hub publishes `project.adopted` on the live bus with `Project` set and no `TicketID`.
- `EventFilter.Matches` (`internal/index/index.go`) already holds back some types unless the caller names them: under `--for`, `ticket.acked` and `ticket.watchers_changed` arrive only when `Types` is non-empty. This design applies the same idea to one new type, for every subscription.
- `Server.eventReadable` (`internal/server/policy_api.go`) admits a project-level event when the reader may discover and read that project (`allowsProjectDiscover` and `allowsProjectRead`). It needs no change for the new type.
- `flapboard watch` already has a repeatable `--type` flag, sent as the `type` query parameter and read into `EventFilter.Types`.
- `POST /v1/tickets` limits a bound token to its bound projects in `Server.enforceCreateScope`, then checks policy through `enforceActionPolicy`. `POST /v1/projects` and `PATCH /v1/projects/{slug}` check `ticket:update` on the project ([`policy-bindings.md`](../reference/policy-bindings.md#enforcement)).

Roadmap item 8 names `FLAPBOARD-27-event-driven-git-push-watch-stream`. On the hub, `FLAPBOARD-27` is a different, resolved ticket (`FLAPBOARD-27-watch-after-seq`), and no hub ticket carries the `event-driven-git-push-watch-stream` slug. This design takes its scope from the request words and the roadmap sentence, not from a ticket thread.

The roadmap sentence also says to "evaluate separate opt-in notification of untrusted issue activity". The request does not ask for that, so this design does not cover it.

## 2. Wire contract

### 2.1 The event

| Field | Value |
| :--- | :--- |
| `type` | `branch.updated` |
| `project` | The adopted project the branch belongs to. |
| `actor` | The caller, resolved the same way as every other write route. |
| `ticket_id` | Empty string. `model.Event` serializes it without `omitempty`, so JSON carries `"ticket_id": ""`. |
| `display_id`, `status`, `kind` | Empty, and absent from JSON: `model.Event` tags them `omitempty`. |
| `payload.repository` | The repository as the caller names it, trimmed, 1 to 512 bytes. The hub stores it as given and does not parse it, so a GitHub URL, an `owner/name` pair, or a local path all work. |
| `payload.branch` | The branch name, without any `refs/heads/` prefix. |
| `payload.old_revision` | The full revision before the change: 40 or 64 lowercase hex characters. All zeros means the branch was created. |
| `payload.new_revision` | The full revision after the change, in the same form. All zeros means the branch was deleted. |

`seq`, `epoch`, and `timestamp` behave as for every indexed event.

### 2.2 The route

`POST /v1/branch-events`, behind the same bearer authentication as every `/v1/*` write. Body:

```json
{"project": "tillr", "repository": "github.com/example/tillr", "branch": "main",
 "old_revision": "<40 or 64 hex>", "new_revision": "<40 or 64 hex>"}
```

The hub validates in this order and stops at the first failure:

1. Project slug. `project` is required. The server trims and lowercases it, then requires `model.ValidateProjectSlug` to pass (lowercase alphanumeric segments starting with a letter, joined by single hyphens). A failure returns `400 invalid_branch_event` naming `project`. Every later step uses the normalized slug. This check must come before any use of the value, because `MarkdownStore.getProjectLocked` joins the slug straight into `<store>/<slug>/project.yaml` and returns whatever YAML it finds there: without a valid slug, a successful lookup would not prove the named project is adopted. `normalizeCreateTicket` sets the same precedent for tickets, validating with `model.ValidateProjectSlug` before `createTicketLocked` calls `getProjectLocked`.
2. Scope. Check the effective single-project scope and the token's bound projects separately, with no `allowCrossProjectFile` exception (a project's branches are that project's own data): if `Server.scopeProject(r)` is non-empty, `project` must equal it; and if `Server.boundProjects(r)` is non-empty, it must contain `project`. Checking `Server.scopeProject` separately is required because when a multi-project bound token is further narrowed by a trusted `X-Scope-Project` header, `enforceTokenScope` records the full token list in `tokenScope.bound` and the narrower header in `tokenScope.scopeProject`, and `Server.boundProjects` returns `tokenScope.bound` first. Either failure returns `403 project_out_of_scope`.
3. Policy. `enforceActionPolicy` checks `ticket:update` on the project, as the project write routes do. A denial returns its usual `403 policy_denied` (or `403 human_approval_required`). A principal with no bindings that is neither a participant nor a proxy passes this step, as on every route that calls `enforceActionPolicy`.
4. Body. `repository`, `branch`, `old_revision`, and `new_revision` are all required. The hub trims `repository` (requiring 1 to 512 bytes), trims and lowercases the revisions, and trims `branch` before stripping one leading `refs/heads/`. It refuses an empty `branch` after stripping, any other branch value that starts with `refs/` (tags are roadmap item 5, not this one), a revision that is not 40 or 64 hex characters, two revisions of different lengths, two all-zero revisions, and an old revision equal to the new one. Each failure returns `400 invalid_branch_event` with a message that names the field.
5. Project. `inbox` is refused with `400 invalid_branch_event`, because the holding queue owns no repository; the explicit check is needed because `MarkdownStore.GetProject` returns the built-in inbox metadata without an error. For any other slug the hub method calls `MarkdownStore.GetProject` with the slug validated in step 1, and `store.ErrProjectNotAdopted` maps to `404 project_not_adopted`, the code `POST /v1/tickets` uses. The policy engine does not check adoption, so this step is what guarantees the `404`. Because policy runs first, a caller the policy denies gets its `403` before any adoption answer, the same order `POST /v1/tickets` uses (`enforceCreateScope` before `Hub.CreateTicket`). That order also keeps a denied caller from probing which projects are adopted.

Success returns `201` with the indexed event as JSON, including its `seq` and `epoch`.

## 3. Hub behavior

A new hub method takes the validated input and writes one `branch.updated` event through `Index.AppendEvent` (which inserts into `events` and publishes on the bus under the index's event lock, keeping publication order aligned with `events.seq`). It writes nothing under the store.

Before the write, the method normalizes (trims and lowercases) and validates the slug itself with `model.ValidateProjectSlug` (so a caller other than the route cannot skip [§2.2](#22-the-route) step 1), applies the [§2.2](#22-the-route) step 4 body checks and `inbox` refusal, then confirms the project is adopted with `MarkdownStore.GetProject` and returns `store.ErrProjectNotAdopted` unchanged when it is not ([§2.2](#22-the-route) step 5).

The event has no canonical record, by design. The events log is already ephemeral: a rebuild (`Index.Rebuild`, which runs `DELETE FROM events`) rotates the epoch. A branch event lost that way is not lost data, because the repository itself still holds the branch head. This keeps the canonical/ephemeral rule in [`AGENTS.md`](../../AGENTS.md) intact: no ticket, comment, or project state depends on the event.

Attention is computed from tickets, so a branch event never creates an attention item, never moves an acknowledgment, and never wakes `watch --for` through the pending-attention catch-up.

### 3.1 Default filtering stays unchanged

`EventFilter.Matches` gains one rule, placed after the two scope checks at the top of the function and before every other rule: an event of type `branch.updated` matches only when `Types` contains `branch.updated`.

So:

- `flapboard watch --all`, `--project`, `--watcher`, `--topic`, `--ticket`, `--for`, and the Web UI SSE stream receive no branch events and otherwise behave as before.
- `flapboard watch --type branch.updated --project tillr` receives `tillr`'s branch events and nothing else.
- `--type` is not a scope. `cmdWatch` refuses a watch with no `--for`, `--project`, `--watcher`, `--topic`, `--ticket`, or `--all` unless it can infer a duty project from `FLAPBOARD_ACTOR`, in which case the watch becomes `--for <that project>`. So a bare `flapboard watch --type branch.updated` either fails before connecting or behaves like the `--for` case below. This design does not change that rule.
- An unscoped `flapboard watch --all --type branch.updated` receives every readable project's branch events and, as today, `store.reindexed`. `EventFilter.Matches` passes that control event to any subscription with no `Projects`, `Watchers`, `Topics`, or `ForProjects` filter before it looks at `Types`, and the server's `typeRequested` re-checks only dependency fulfillment events. This design leaves that bypass alone; a watcher that wants branch events only adds `--project`.
- `flapboard watch --for tillr --type branch.updated` receives `tillr`'s branch events, minus the ones the caller's own duty projects posted, under the existing self-echo rule. `--include-self` brings those back.
- Scope still wins: `ScopeProject` and `ScopeProjects` drop another project's branch events even when the type is named, and `Server.eventReadable` still applies project read access per event.
- Audience-mode streams never deliver branch events, even with `?type=branch.updated`. When the read gate has an audience view (`readGate.anyAudienceView`), `GET /v1/events` goes through `Server.streamProjectedEvents`. That path reads its replay log with `Index.EventsSince(0, index.EventFilter{})` (in `Server.projectedEventLog`) and subscribes to live groups with `Hub.SubscribeGroups` and an empty filter. Both run `EventFilter.Matches` with no `Types`, so the new rule drops branch events there before the caller's own filter is applied. This is deliberate: an audience reader sees a project through its shared roadmap, and a branch event would show that reader repository names and revisions, which [scoped docs and roadmaps](scoped-docs-and-roadmaps.md) keeps from audiences. Because the projected log never contains branch events, they also never shift an audience reader's projected `seq` numbering.
- `--status` and `--kind` never match a branch event, because those fields are empty.

## 4. Client behavior

### 4.1 Posting a change

`flapboard branch-event --project <slug> --repository <repo> --branch <name> --old-revision <rev> --new-revision <rev> [--as <actor>] [--json]` posts to the route. `--project` is required: unlike `flapboard file`, the verb never falls back to `inbox`. It prints one line naming the project, branch, the first 12 characters of each revision, and the event's `<epoch>:<seq>` cursor. With `--json` it prints the event. A git `post-receive` or `reference-transaction` hook, a CI step, or a git broker can call it. Wiring any of them is outside this design.

When the hub answers the route with a `404` that has no JSON error code, the hub predates this route. The CLI then exits non-zero with a message saying the hub needs upgrading for branch events, following the precedent `TestAttention404VersionSkewError` covers. A `404 project_not_adopted` keeps its own message.

### 4.2 Watching

No flag changes. In text output, the default line and the `--compact` line (`formatCompactEvent`) name the repository and branch in place of the empty ticket ID, for example `github.com/example/tillr main · branch.updated 1a2b3c4d5e6f..9f8e7d6c5b4a by project:tillr/agent (seq 42)`. `--json` prints the event unchanged.

### 4.3 Version skew

| Client | Hub | Result |
| :--- | :--- | :--- |
| Older, default flags | Newer | The client does not name `branch.updated`, so it never receives one. Its streams are unchanged. |
| Older, with `--type branch.updated` typed by hand | Newer | Receives the events as generic NDJSON or as a generic text line. |
| Newer | Older | A scoped `watch --project <slug> --type branch.updated`, or an unscoped `watch --all --type branch.updated`, connects and receives no branch event, because the older hub never emits that type. The `--all` form can still receive `store.reindexed`, exactly as on the newer hub ([§3.1](#31-default-filtering-stays-unchanged)). `branch-event` gets the version-skew message from [§4.1](#41-posting-a-change). |
| Newer | Older, after a rollback | See [§4.4](#44-rolling-the-hub-back). |

Rolling a client back needs nothing: clients store no branch events.

### 4.4 Rolling the hub back

Branch events are rows in the `events` table of `flapboard.db`. That table outlives a restart: `Index.Open` keeps the epoch stored in the `meta` table, so a restarted hub keeps its events and its `seq` numbering. An older hub binary has no [§3.1](#31-default-filtering-stays-unchanged) rule. If it served a database that still held `branch.updated` rows, it could replay them to any eligible watcher—one whose `since` cursor either matches the stored epoch and precedes the row, or is a bare `<seq>` (preceding the row at or below the head, or above the head and reset to `0`), and whose `EventFilter.Matches` and `Server.eventReadable` checks admit the event's project—including default watchers that pass no `--type`. That would break both "keep default filtering unchanged" and compatibility with older consumers.

So rolling the hub back to a build without this change has one required step: stop the newer hub, purge its effective SQLite database locally, then start the older binary. `cmdServe` (`internal/cli/cli.go`) loads `--config` (or `config.DefaultConfigPath()` when omitted) and then applies `--db-path` and `--store-dir` overrides after loading the config, so the effective database is the `--db-path` override when passed to `flapboard serve`, or `db_path` from that config file otherwise. (If the hub ran with `--db-path :memory:`, nothing survives stopping and no purge step is needed.)

Purge the stopped hub's effective database using either of two local procedures before starting the older binary:

1. **Remove the effective database files (preferred):**

```sh
rm -f <effective db_path> <effective db_path>-wal <effective db_path>-shm
```

This works regardless of whether `flapboard serve` used `--db-path` / `--store-dir` overrides or whether `FLAPBOARD_URL` is set. When the older binary starts, `index.Open` creates a fresh database with a fresh epoch and an empty `events` table, and `hub.New` sees `TicketCount() == 0` and automatically rebuilds projects, tickets, comments, FTS5, dependencies, lifecycle subscriptions, and PR actions from canonical Markdown.

2. **Or run local-mode `flapboard reindex`:**

```sh
flapboard reindex --config <config matching the stopped hub's effective db_path and store_dir>
```

Pass `--config` and no `--url`. `cmdReindex` sends `POST /v1/admin/reindex` to a hub whenever `--url` is given, or whenever `--config` is empty and `FLAPBOARD_URL` is set, and a stopped hub cannot answer that. An explicit `--config` selects local mode even when `FLAPBOARD_URL` is set: it loads that config, opens its `DBPath` with `index.Open`, and calls `Index.Rebuild`. Unlike `cmdServe`, `cmdReindex` accepts no `--db-path` or `--store-dir` flags and opens only the `DBPath` and `StoreDir` from `--config`. If the stopped hub ran with a `--db-path` override, running `flapboard reindex --config` with the hub's original config file would reindex a different database and leave `branch.updated` rows in the database the older hub will serve; if it ran with a `--store-dir` override, reindexing with the original config would clear the right database's event rows but rebuild the index from the wrong canonical store. Either way, the config passed here must resolve to the stopped hub's effective `db_path` and `store_dir`. `Index.Rebuild` deletes every event row and rotates the epoch, in the older binary and the newer one alike, so either binary can run the step.

What a watcher sees after either purge depends on the cursor it presents, exactly as after any reindex:

- A cursor qualified with the old epoch (`<epoch>:<seq>`) gets `resync_required` and continues from the new epoch.
- A bare `<seq>` cursor beyond the new head gets `resync_required` and a replay from `0` (the bare-cursor rule in `Hub.SubscribeGroups`). A bare cursor at or below the new head replays from that `seq` without a resync.
- A watcher with no cursor gets no replay and no resync; it receives live events only.

In every case the replay comes from a fresh or rebuilt log, which holds no `branch.updated` row, so no branch event reaches any watcher of the older hub. The guarantee rests on the deleted rows, not on any watcher receiving `resync_required`. The rollback never fails without the step; it only exposes retained branch events, so the step is a required part of the procedure, not an optional cleanup. Ticket, comment, and project state is rebuilt automatically from canonical Markdown. Because `Index.Rebuild` clears `pr_actions`, `roadmap_entries`, `project_docs`, and `snapshot_state` (and local `cmdReindex` does not repopulate them, while `hub.New` repopulates `pr_actions` only when `TicketCount() == 0` and does not reload `roadmap_entries` or `project_docs`), hubs serving cached roadmap or docs snapshots—or PR actions after a local `cmdReindex`—should trigger an authenticated remote reindex after starting the older binary by running `flapboard reindex --url <restarted hub URL>` (or bare `flapboard reindex` with no `--config` when `FLAPBOARD_URL` already targets the restarted hub, since without `--url` or `FLAPBOARD_URL`, `cmdReindex` runs in local mode and calls `Index.Rebuild` instead of `POST /v1/admin/reindex` / `Hub.Reindex`).

## 5. Build items

Every item lands with its tests in the same commit, and the whole set passes `go test -race ./internal/index ./internal/hub ./internal/server ./internal/cli`.

1. **Filter rule** (`internal/index`). Add the [§3.1](#31-default-filtering-stays-unchanged) rule. Unit tests: a `branch.updated` event is dropped by an empty filter, by `Projects`, `Watchers`, `Topics`, and `ForProjects` filters without `Types`, and by a `Types` filter naming only other types. It is kept when `Types` names it, alone and together with `Projects` or `ForProjects`. It is dropped when `ScopeProject` names another project, even with `Types`. A `store.reindexed` event still matches an unscoped filter whose `Types` is `[branch.updated]`, and does not match one that also sets `Projects`. Existing `Matches` tests still pass unchanged.
2. **Hub method** (`internal/hub`). Validation and the indexed write from [§2.2](#22-the-route) and [§3](#3-hub-behavior). Unit tests: each refusal in [§2.2](#22-the-route) steps 1, 4, and 5, including slugs such as `../other`, `Tillr/x`, and `a//b`, which the method refuses before `MarkdownStore.GetProject` runs. A valid input produces one indexed event with a `seq` and the current epoch, and the store and ticket count are unchanged. After a reindex no `branch.updated` row remains in the events log (the guarantee [§4.4](#44-rolling-the-hub-back) relies on). An unadopted project returns `store.ErrProjectNotAdopted`.
3. **Route** (`internal/server`). `POST /v1/branch-events` with the [§2.2](#22-the-route) authorization order. Integration tests over `httptest`: `201` with the event; a subscriber with `?type=branch.updated` receives it live and on replay with `since`; a subscriber with no `type` receives no branch event and still receives a `ticket.created` posted afterwards; an audience-mode subscriber with `?type=branch.updated` receives no branch event, live or on replay, and its projected `seq` numbering is the same with and without branch events in the log; a token bound to another project gets `403 project_out_of_scope`; a trusted-proxy `X-Scope-Project` for another project gets the same refusal; a multi-project bound token narrowed by trusted `X-Scope-Project` to one of its bound projects gets `403 project_out_of_scope` when posting for another of its bound projects; an unadopted project gets `404 project_not_adopted` from an unbound host token and `403 policy_denied` from a policy-bound principal without a binding for it; `inbox` gets `400`.
4. **CLI** (`internal/cli`). The `branch-event` verb, its help text, the text-line rendering in [§4.2](#42-watching), and the version-skew message in [§4.1](#41-posting-a-change). Tests: the verb posts the expected body; `refs/heads/main` reaches the hub as `main`; a bare-`404` hub produces the upgrade message; `formatCompactEvent` renders a `branch.updated` event as in [§4.2](#42-watching); `watch --type branch.updated --project <slug> --once --json` against a test hub exits on the first branch event (the `--project` keeps `store.reindexed` out, per [§3.1](#31-default-filtering-stays-unchanged)).
5. **Reference docs.** Add the new type, the rule, and the [§4.4](#44-rolling-the-hub-back) rollback step to [`agent-attention-and-duty.md`](../reference/agent-attention-and-duty.md#watch-event-filtering-watch---for) and the route and action to [`policy-bindings.md`](../reference/policy-bindings.md#enforcement), and check each with `uvx vantage-check`.

## 6. Decision Ledger

| ID | Decision | Source |
| :--- | :--- | :--- |
| <a id="D-BE1"></a>[D-BE1](#D-BE1) | Branch changes become indexed events of one new type, `branch.updated`, with no ticket and no canonical record. | Operator request ("without creating tickets"); type name and payload keys are the designer's. |
| <a id="D-BE2"></a>[D-BE2](#D-BE2) | Callers push branch changes in through `POST /v1/branch-events` and `flapboard branch-event`. The hub does not poll GitHub or accept webhooks for them. | Designer's. It keeps the core independent of any forge and needs no inbound public endpoint. |
| <a id="D-BE3"></a>[D-BE3](#D-BE3) | The events log holds the event. A rebuild drops it; watchers recover through the existing cursor rules (`resync_required` for an old-epoch cursor or a bare cursor past the head). | Designer's, following the existing ephemeral events log. |
| <a id="D-BE4"></a>[D-BE4](#D-BE4) | `branch.updated` reaches only subscriptions whose `type` filter names it, and never an audience-mode stream. No new flag or query parameter. | Operator request ("keep default filtering unchanged", "preserve backwards compatibility"); mechanism is the designer's, after the `ticket.acked` precedent. |
| <a id="D-BE5"></a>[D-BE5](#D-BE5) | Posting checks, in order: the project is a valid slug (`model.ValidateProjectSlug`), the request's scope allows it (`Server.scopeProject`, when non-empty, equals it, and `Server.boundProjects`, when non-empty, includes it, with no cross-project exception), `ticket:update` policy on the project, the body, then `inbox` refusal and adoption through `MarkdownStore.GetProject`. No new policy action. | Designer's, after the project write routes in `policy-bindings.md`. A new action would be denied to every existing role until roles change. |
| <a id="D-BE6"></a>[D-BE6](#D-BE6) | Only branches. `refs/tags/` and other non-branch refs are refused. | Designer's. Release and tag notification is roadmap item 5. |
| <a id="D-BE7"></a>[D-BE7](#D-BE7) | Tests run under `go test -race`, with unit tests per package and `httptest` integration tests for the route and stream. | Operator request ("Add unit + integration tests under go test -race"). |
| <a id="D-BE8"></a>[D-BE8](#D-BE8) | Rolling the hub back to a build without this change requires stopping the newer hub and purging its effective SQLite database (accounting for any `--db-path` / `--store-dir` overrides passed to `flapboard serve`) before the older binary serves—either by removing `<effective db_path>` and its `-wal`/`-shm` sidecars or by running local-mode `flapboard reindex --config <cfg>` (no `--url`) with a config resolving to those effective paths—so retained `branch.updated` rows never reach default watchers. The guarantee is the deleted rows; `resync_required` reaches only watchers whose cursor triggers it. | Designer's, from the operator request's "keep default filtering unchanged" and "preserve backwards compatibility". Added after check runs found that an older hub would replay retained rows and that `cmdReindex` ignores `cmdServe`'s `--db-path` / `--store-dir` overrides. |

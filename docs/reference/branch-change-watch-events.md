---
title: "Branch-Change Watch Events Without Tickets"
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: d1fc513
covers:
  - internal/index/index.go
  - internal/hub/branch_events.go
  - internal/server/branch_events.go
  - internal/server/server.go
  - internal/cli/branch_event.go
  - internal/cli/cli.go
tags:
  - watch
  - events
  - branches
  - cli
  - api
summary: "Ephemeral branch.updated events posted via POST /v1/branch-events and flapboard branch-event, opt-in watch filtering, and hub rollback procedure."
---

# Branch-Change Watch Events Without Tickets

**Status:** Verified 2026-12-20 against `d1fc513` (implementation shipped in `b89e762`).

Flapboard lets callers notify watchers that a repository branch moved without creating a ticket or writing canonical Markdown. Callers post a branch change to `POST /v1/branch-events` (or via `flapboard branch-event`), and the hub appends one `branch.updated` event to the ephemeral SQLite `events` table and publishes it on the live pub/sub bus. Only watchers that explicitly request `branch.updated` via `--type` receive it; all default streams (`watch --for`, `watch --all`, Web UI [Server-Sent Events (SSE)](https://html.spec.whatwg.org/multipage/server-sent-events.html), and audience-mode streams) remain unchanged.

| Component | Lives in |
| :--- | :--- |
| Event constant and opt-in filter rule | [`internal/index/index.go`](../../internal/index/index.go) (`BranchUpdatedEventType`, `EventFilter.Matches`) |
| Payload validation and indexed append | [`internal/hub/branch_events.go`](../../internal/hub/branch_events.go) (`ErrInvalidBranchEvent`, `BranchChangeInput`, `Hub.RecordBranchChange`) |
| HTTP route and authorization order | [`internal/server/server.go`](../../internal/server/server.go), [`internal/server/branch_events.go`](../../internal/server/branch_events.go) (`Server.handleBranchEvent`) |
| CLI posting verb and watch rendering | [`internal/cli/branch_event.go`](../../internal/cli/branch_event.go) (`cmdBranchEvent`), [`internal/cli/cli.go`](../../internal/cli/cli.go) (`branchOrDisplayID`, `formatCompactEvent`) |
| Tests | [`internal/index/branch_filter_test.go`](../../internal/index/branch_filter_test.go), [`internal/hub/branch_events_test.go`](../../internal/hub/branch_events_test.go), [`internal/server/branch_events_test.go`](../../internal/server/branch_events_test.go), [`internal/cli/branch_event_test.go`](../../internal/cli/branch_event_test.go) |

**Reads with:** [`founding.md`](../design/founding.md) (canonical Markdown / ephemeral SQLite split), [`agent-attention-and-duty.md`](./agent-attention-and-duty.md) (`watch --for` and attention queue), [`policy-bindings.md`](./policy-bindings.md) (write-route actions), [`audience-isolation-search-and-events.md`](./scoped-docs-and-roadmaps/audience-isolation-search-and-events.md) (audience-mode event isolation).

---

## Vocabulary

- **Branch change** *(coined here)*: One move of a named branch in a repository from an old full commit hash ([SHA-1 or SHA-256](https://git-scm.com/docs/hash-function-transition/)) to a new one. All zeros in `old_revision` marks creation; all zeros in `new_revision` marks deletion.
- **Indexed event** *(coined here)*: An event appended to the ephemeral [SQLite](https://www.sqlite.org/) `events` table via `Index.AppendEvent`, assigning a monotonic `seq` and the current `epoch` before live pub/sub delivery so `--since` replay matches live order.
- **Project-level event** *(coined here)*: An event whose `project` is set and whose `ticket_id` is empty (same shape as `project.adopted`).
- **Duty project and attention queue:** Defined in [`agent-attention-and-duty.md`](./agent-attention-and-duty.md#vocabulary).

---

## Invariants

- **Ephemeral only.** `Hub.RecordBranchChange` writes only through `Index.AppendEvent` and touches nothing in `MarkdownStore`. An index rebuild (`Index.Rebuild`) drops retained branch events without data loss because the Git repository holds branch heads, preserving the canonical/ephemeral rule in [`AGENTS.md`](../../AGENTS.md).
- **Opt-in delivery everywhere.** `EventFilter.Matches` drops `branch.updated` unless `EventFilter.Types` explicitly includes it. Default `watch`, Web UI SSE, and audience-mode streams never receive branch events, and branch events never create attention items or shift `acked_by`.
- **Slug, scope, and policy precede body and adoption.** Validating `project` before store access prevents path traversal into `<store>/<slug>/project.yaml`; checking `scopeProject` separately from `boundProjects` enforces trusted `X-Scope-Project` narrowing with no cross-project exception; running policy before `MarkdownStore.GetProject` prevents denied callers from probing adopted projects.
- **Branches only, never `inbox`.** One leading `refs/heads/` is stripped; other `refs/` values (including tags) and `inbox` are rejected.
- **Hub rollback requires purging retained events.**

  > [!WARNING]
  > An older hub binary lacks the `branch.updated` rule in `EventFilter.Matches` and would replay retained `branch.updated` rows to default watchers. Stop the newer hub and purge its effective SQLite database before starting an older binary (see [Rolling the Hub Back](#rolling-the-hub-back)).

---

## Wire Contract, Filtering, and CLI

### Event shape and `POST /v1/branch-events`

`POST /v1/branch-events` (behind `Server.requireAuth`) accepts JSON with `project`, `repository`, `branch`, `old_revision`, and `new_revision`, and returns `201 Created` with the indexed `model.Event` (`type: "branch.updated"`, `"ticket_id": ""`, omitted `display_id`/`status`/`kind`, and `payload` carrying the normalized `repository`, `branch`, `old_revision`, and `new_revision`).

`Server.handleBranchEvent` enforces five ordered checks, stopping at the first failure:

1. **Project slug:** Trim, lowercase, and validate with `model.ValidateProjectSlug` (repeated inside `Hub.RecordBranchChange` for direct callers).
2. **Scope:** Enforce `Server.scopeProject(r)` and `Server.boundProjects(r)` separately, with no `allowCrossProjectFile` exception.
3. **Policy:** Evaluate `ticket:update` on the target project via `Server.enforceActionPolicy` (matching the project write routes in [`policy-bindings.md`](./policy-bindings.md#enforcement)).
4. **Body:** Require non-empty `repository` within the size cap; trim `branch`, strip one `refs/heads/`, and reject empty or remaining `refs/` values; trim and lowercase equal-length 40- or 64-hex revisions that are neither equal nor both all-zero.
5. **Adoption:** Reject `inbox`, then verify adoption via `MarkdownStore.GetProject`.

### Watch filtering and stream isolation

`EventFilter.Matches` checks `branch.updated` immediately after `ScopeProject` / `ScopeProjects` and before `store.reindexed`:

- **Opt-in streams:** `watch --project <slug> --type branch.updated` delivers only `<slug>`'s branch events. `watch --for <slug> --type branch.updated` applies existing self-echo suppression (`--include-self` restores self-authored events). `--type` alone is not a scope.
- **`--all --type branch.updated`:** Delivers readable projects' branch events plus `store.reindexed`, because `store.reindexed` bypasses `Types` when all project/watcher/topic/duty filters are empty. Pass `--project` to exclude `store.reindexed`.
- **Audience-mode streams:** `Server.streamProjectedEvents` reads `Server.projectedEventLog` and subscribes with an empty `EventFilter`, so `branch.updated` is dropped before projection—hiding repository names and revisions from audiences and leaving projected `seq` numbering unchanged.
- **Read policy and ticket fields:** `Server.eventReadable` still enforces project discover/read per event; `--status` and `--kind` never match because both fields are empty.

### CLI surface

- **Posting:** `flapboard branch-event` requires `--project` (never falls back to `inbox`), `--repository`, `--branch`, `--old-revision`, and `--new-revision`, plus optional `--as`, `--url`, `--token`, and `--json`. Default output prints `branch <branch> <project> in <repository>: <old12>..<new12> recorded at <epoch>:<seq>`. A bare HTTP `404` with no JSON error code returns the old-hub upgrade error; `404 project_not_adopted` preserves the hub error.
- **Watching:** Uses the existing `--type branch.updated` flag. Default text lines substitute `<repository> <branch>` via `branchOrDisplayID`; `--compact` renders `<repository> <branch> · branch.updated <old12>..<new12> by <actor> (seq <seq>)`; `--json` prints the raw event.

---

## Version Skew and Hub Rollback

| Client | Hub | Result |
| :--- | :--- | :--- |
| Older, default flags | Newer | Never requests `branch.updated`; streams are unchanged. |
| Older, `--type branch.updated` | Newer | Receives branch events as generic NDJSON or generic text lines. |
| Newer | Older | Watch connects and sees no branch events (`--all` still sees `store.reindexed`); `branch-event` returns the hub-upgrade error on bare `404`. |
| Newer | Older, after rollback | Requires the purge step below. Clients need no rollback cleanup. |

### Rolling the Hub Back

Because SQLite `events` outlives restarts, rolling back to a hub build without the `EventFilter.Matches` rule requires stopping the newer hub and purging its effective SQLite database locally before starting the older binary. `cmdServe` ([`internal/cli/cli.go`](../../internal/cli/cli.go)) resolves `db_path` and `store_dir` from `--config` (defaulting to `config.DefaultConfigPath()`) and then applies any `--db-path` and `--store-dir` overrides. Hubs run with `--db-path :memory:` retain nothing after stopping and need no purge.

Run one of these local procedures while the hub is stopped:

1. **Remove the effective database files (preferred).** This deletes the **entire** ephemeral SQLite database—including all retained events unrelated to branch changes, cached roadmap/docs snapshots, and PR actions—while leaving canonical Markdown untouched. On startup the older binary creates a fresh database with a new epoch, and `hub.New` rebuilds projects, tickets, comments, FTS5, dependencies, lifecycle subscriptions, and PR actions from Markdown (`TicketCount() == 0`):

   ```sh
   # Set DB_PATH to the stopped hub's effective db_path (--db-path override if used, else db_path in config.yaml).
   DB_PATH=/var/lib/flapboard/flapboard.db
   rm -f "$DB_PATH" "${DB_PATH}-wal" "${DB_PATH}-shm"
   ```

2. **Or run local-mode `flapboard reindex`.** Pass `--config` and omit `--url` so `cmdReindex` runs locally even when `FLAPBOARD_URL` is set (`Index.Rebuild` deletes every event row and rotates the epoch in both older and newer binaries). Because `cmdReindex` takes no `--db-path` or `--store-dir` overrides, `CONFIG_PATH` must resolve to the stopped hub's exact effective `db_path` and `store_dir`:

   ```sh
   # Set CONFIG_PATH to a config file matching the stopped hub's effective db_path and store_dir.
   CONFIG_PATH=/etc/flapboard/config.yaml
   flapboard reindex --config "$CONFIG_PATH"
   ```

Reconnecting watchers follow standard post-reindex cursor rules (old-epoch cursors and bare cursors past the new head receive `resync_required`; bare cursors at or below the new head replay from `seq`; cursorless watchers get live events only) against a log with zero `branch.updated` rows. If the restarted older hub serves cached roadmap/docs snapshots—or PR actions after local `cmdReindex`, which clears `pr_actions`, `roadmap_entries`, `project_docs`, and `snapshot_state` without repopulating them—run an authenticated remote reindex once the older binary is up:

```sh
HUB_URL=http://127.0.0.1:8080
flapboard reindex --url "$HUB_URL"
```

---

## Scope Boundaries

Out of scope here: forge polling, inbound webhooks, Git hook / CI / broker wiring, non-branch refs such as `refs/tags/` (release/tag notifications are tracked on [`docs/roadmap.md`](../roadmap.md)), untrusted issue activity notifications, and canonical Markdown persistence.

---

## Current Values

Verified at `d1fc513`.

| Setting | Value | Defined in |
| :--- | :--- | :--- |
| Event type | `"branch.updated"` (`BranchUpdatedEventType`) | [`internal/index/index.go`](../../internal/index/index.go) |
| HTTP route & body cap | `POST /v1/branch-events`, `model.MaxBodyBytes + 32*1024` | [`internal/server/server.go`](../../internal/server/server.go), [`internal/server/branch_events.go`](../../internal/server/branch_events.go) |
| Policy action | `policy.ActionTicketUpdate` (`"ticket:update"`) | [`internal/server/branch_events.go`](../../internal/server/branch_events.go) |
| Repository & revision limits | `repository`: 1–512 bytes (`maxBranchRepositoryBytes`); revisions: 40 or 64 lowercase hex | [`internal/hub/branch_events.go`](../../internal/hub/branch_events.go) |
| HTTP error codes | `400 invalid_json`, `400 invalid_branch_event`, `403 project_out_of_scope`, `403 policy_denied` / `human_approval_required`, `404 project_not_adopted`, `500 branch_event_failed` | [`internal/server/branch_events.go`](../../internal/server/branch_events.go) |
| CLI verb & display truncation | `flapboard branch-event` (`cmdBranchEvent`), 12-char `shortRev` | [`internal/cli/cli.go`](../../internal/cli/cli.go), [`internal/cli/branch_event.go`](../../internal/cli/branch_event.go) |
| Old-hub bare-`404` CLI error | `"this hub predates branch events; upgrade the hub to post branch changes"` | [`internal/cli/branch_event.go`](../../internal/cli/branch_event.go) |
| Verification tests | `TestEventFilterDropsBranchUpdatedUnlessNamed`, `TestRecordBranchChangeAppendsEventWithoutTicket`, `TestRecordBranchChangeRefusals`, `TestBranchEventRouteRecordsEventAndEnforcesScope`, `TestBranchEventCLIRecordsAndRequiresProject` | [`internal/index/branch_filter_test.go`](../../internal/index/branch_filter_test.go), [`internal/hub/branch_events_test.go`](../../internal/hub/branch_events_test.go), [`internal/server/branch_events_test.go`](../../internal/server/branch_events_test.go), [`internal/cli/branch_event_test.go`](../../internal/cli/branch_event_test.go) |

---

## Settled Design Decisions

| ID | Decision |
| :--- | :--- |
| <a id="D-BE1"></a>[D-BE1](#D-BE1) | Emit `branch.updated` as an indexed event with no ticket and no canonical Markdown record. |
| <a id="D-BE2"></a>[D-BE2](#D-BE2) | Push branch changes via `POST /v1/branch-events` and `flapboard branch-event`; do not poll forges or expose webhooks. |
| <a id="D-BE3"></a>[D-BE3](#D-BE3) | Keep branch events ephemeral in SQLite `events`; rebuilds drop them and watchers recover via existing cursor/epoch rules. |
| <a id="D-BE4"></a>[D-BE4](#D-BE4) | Deliver `branch.updated` only when `Types` names it, and never to audience-mode streams, with no new watch flag. |
| <a id="D-BE5"></a>[D-BE5](#D-BE5) | Authorize in order: slug, separate `scopeProject`/`boundProjects` (no cross-project exception), `ticket:update` policy, body, `inbox` refusal / adoption. |
| <a id="D-BE6"></a>[D-BE6](#D-BE6) | Accept branches only (`refs/heads/` stripped); reject `refs/tags/` and other non-branch refs. |
| <a id="D-BE7"></a>[D-BE7](#D-BE7) | Test filter, hub, route, and CLI with unit and `httptest` integration tests under `go test -race`. |
| <a id="D-BE8"></a>[D-BE8](#D-BE8) | Require stopping the newer hub and purging its effective SQLite database before rolling back to an older binary. |

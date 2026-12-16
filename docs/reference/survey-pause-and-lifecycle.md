---
status: accepted
stage: CURRENT
verified: 2026-12-16
verified_commit: 9177603
covers:
  - internal/model/model.go
  - internal/index/index.go
  - internal/hub/hub.go
  - internal/server/server.go
  - internal/web/embed.go
  - internal/web/templates/surveys.html
  - internal/web/static/style.css
  - internal/cli/cli.go
tags:
  - surveys
  - lifecycle
  - paused
  - attention
  - watch
---

# Survey Pause, Multi-Round Lifecycle, and Watch Epoch Recovery

**Status:** Verified 2026-12-16 against `9177603`.

This document describes Flapboard's shipped managed-board `paused` status, additive survey lifecycle fields and reping semantics, `/surveys` Paused tab and `/` Active Surveys strip filtering, `flapboard survey` command-line interface (CLI) lifecycle verbs and creation flags, and `watch` / `/v1/attention` / `/v1/events` epoch-reset recovery.

| Component | Lives in |
| :--- | :--- |
| `BoardTypeManaged`, `Ticket` lifecycle fields, `SurveyStatus`, `ComputeSurveyStatus` | `internal/model/model.go` |
| Ephemeral SQLite schema (`targetSchemaVersion`), `HeadSeq`, `Epoch`, `evaluateTicketAttention`, `attentionTicketsQuery`, `ActiveSurveyCount` | `internal/index/index.go` |
| Canonical-first `CreateTicket`/`UpdateTicket`, `activeEventTargets`, `Epoch`/`HeadSeq`, `Subscribe` resync | `internal/hub/hub.go` |
| `handleCreateTicket`, `handleUpdateTicket`, `ticketResponse`, `parseSince`, `handleAttention`, `handleEvents`, `handleWebSurveys`, `handleWebBoard` | `internal/server/server.go` |
| `SurveysData`, `SurveyProgress`, `BuildSurveyProgress`, `/surveys` template and styles | `internal/web/embed.go`, `internal/web/templates/surveys.html`, `internal/web/static/style.css` |
| `cmdSurvey` (`cmdSurveyPause`, `cmdSurveyResume`, `cmdSurveyPublish`, `cmdSurveySkip`), `parseVariadicFlags`, `cmdWatch` | `internal/cli/cli.go` |

**Reads with:** [`agent-attention-and-duty.md`](./agent-attention-and-duty.md) (project-duty attention queue, `ack` lifecycle, and `watch --for` filtering), [`github-sync.md`](./github-sync.md) (Gate 1 quarantine and admission), [`surveys-ux.md`](../design/surveys-ux.md) (fleet survey Web UI specification and follow-up ticket links).

---

## Vocabulary

- **Managed board (`BoardTypeManaged`):** A Flapboard project board using the managed status set defined in `BoardTypeManaged` (`internal/model/model.go`), distinct from external siding boards (`BoardTypeExternal`).
- **Terminal status:** A status listed in `BoardType.TerminalStatuses` (`resolved`, `closed`, `wontfix` on `BoardTypeManaged` in `internal/model/model.go`), checked with `IsTerminalStatusForType`.
- **Canonical Markdown and ephemeral SQLite:** `ticket.md` files with [YAML](https://yaml.org/spec/1.2.2/) frontmatter written atomically by `MarkdownStore` (`internal/store/store.go`) as the single source of truth, paired with the rebuildable [SQLite](https://www.sqlite.org/) index (`flapboard.db`) managed by `Index` (`internal/index/index.go`).
- **Server-Sent Events (SSE):** The HTTP event-streaming protocol defined by the [WHATWG HTML Server-Sent Events specification](https://html.spec.whatwg.org/multipage/server-sent-events.html), used by `GET /v1/events` (`handleEvents` in `internal/server/server.go`) to push live `model.Event` frames from `Hub`'s in-process publish/subscribe bus (`Hub.Subscribe` in `internal/hub/hub.go`).
- **Survey (targeted survey):** A ticket with non-empty `targets` on `model.Ticket` (`internal/model/model.go`) requesting responses from one or more target projects, summarized by `ComputeSurveyStatus`.
- **Project slug:** A normalized lowercase project identifier validated by `ValidateProjectSlug` (`internal/model/model.go`).
- **Actor, duty project, attention item, and acknowledgment (`ack`):** Defined in [`agent-attention-and-duty.md#vocabulary`](./agent-attention-and-duty.md#vocabulary); `CanonicalProject` (`internal/model/model.go`) normalizes a project actor (`project:<slug>` or `project:<slug>/<role>`) to its lowercase project slug.
- **Quarantined ticket:** An unadmitted external ticket with `lifecycle_state == "quarantined"` (`Ticket.IsQuarantined` in `internal/model/model.go`), defined in [`github-sync.md#gate-1-admission-and-provenance`](./github-sync.md#gate-1-admission-and-provenance).
- **Watermark:** For a [duty project](./agent-attention-and-duty.md#vocabulary) `p` on ticket `t`, the latest timestamp among `t.CreatedAt` (when `p` is the ticket's canonical reporter), each comment authored by `p`, and `t.AckedBy[p]` parsed as `time.RFC3339Nano` ([RFC 3339](https://datatracker.ietf.org/doc/html/rfc3339) nanosecond timestamp), computed in `evaluateTicketAttention` (`internal/index/index.go`).
- **Non-blocking skip:** Recording a target [project slug](#vocabulary) in `excluded_targets` (`model.Ticket` in `internal/model/model.go`) so `ComputeSurveyStatus` classifies it under `Skipped`, `evaluateTicketAttention` (`internal/index/index.go`) omits `survey_requested` for it, and `BuildSurveyProgress` (`internal/web/embed.go`) stores it in `SkippedCount` separately from `TotalTargets` while `targets` keeps the original scope.
- **Reping:** An explicit server-side timestamp update via `PATCH /v1/tickets/{id}` (`reping` or `reping_targets`) in `Hub.UpdateTicket` (`internal/hub/hub.go`) that stamps `survey_pinged_at` or `target_pinged_at[<slug>]` with the current UTC time so non-excluded targets whose [watermark](#vocabulary) precedes that timestamp re-enter the attention queue (see [Resume vs. explicit reping](#resume-vs-explicit-reping)).
- **Active Surveys strip:** The active-surveys summary bar rendered on `/` and `/?project=<slug>` by `handleWebBoard` (`internal/server/server.go`).
- **Epoch and event sequence (`events.seq`):** A [UUID](https://datatracker.ietf.org/doc/html/rfc9562) stored in the SQLite `meta` table (`Index.Epoch` in `internal/index/index.go`) that identifies one ephemeral SQLite lifecycle and regenerates on full rebuild (`flapboard reindex` or schema recreation), paired with the monotonic `events.seq` counter (`Index.HeadSeq`).
- **Cursor:** A stream position token (`<epoch>:<seq>` or bare `<seq>`) parsed by `parseSince` (`internal/server/server.go`) for `GET /v1/attention?after_seq=` and `GET /v1/events?since=` (or the HTTP `Last-Event-ID` header).
- **Variadic flags:** Command-line flags accepted before, between, or after positional arguments by `parseVariadicFlags` (`internal/cli/cli.go`).

---

## Invariants

- **Canonical-first persistence and additive serialization.** `Hub.CreateTicket` and `Hub.UpdateTicket` (`internal/hub/hub.go`) persist `ticket.md` through `MarkdownStore` (`internal/store/store.go`) before updating ephemeral SQLite (`internal/index/index.go`) and publishing to the [SSE](#vocabulary) bus. All five survey lifecycle fields (`excluded_targets`, `follow_up_of`, `draft`, `survey_pinged_at`, `target_pinged_at`) carry Go `omitempty` [YAML](https://yaml.org/spec/1.2.2/) and [JSON](https://www.rfc-editor.org/rfc/rfc8259) struct tags (`model.Ticket` in `internal/model/model.go`) — standard Go serialization tags that omit zero-valued fields — and `Index.Reindex` (`internal/index/index.go`, invoked by `flapboard reindex`) reconstructs SQLite columns from canonical Markdown.
- **`paused` is active; `wontfix` is terminal.** On `BoardTypeManaged` (`internal/model/model.go`), `Statuses` is `[open, triaged, in_progress, needs_info, paused, resolved, closed, wontfix]` and `TerminalStatuses` is `[resolved, closed, wontfix]`, so `IsValidStatusForType("managed", "paused")` returns `true` and `IsTerminalStatusForType("managed", "paused")` returns `false`.
- **Drafts suppress attention and event fan-out; paused tickets keep direct mentions live.** In `internal/index/index.go`, `evaluateTicketAttention` returns `(model.AttentionItem{}, false)` immediately when `t.Draft || t.IsQuarantined()` before any attention rule executes, while the `t.Status == "paused"` guard returns `(model.AttentionItem{}, false)` immediately after `targeted_comment` and before the remaining 8 routine and survey `return makeItem(...)` sites (verified across `internal/index/` via `rg -n 'return makeItem|return model\.AttentionItem|t\.Draft|t\.Status == "paused"' internal/index/index.go`, 17 matches, and `rg -n 'evaluateTicketAttention' internal/index/`, 3 matches establishing `Index.ListAttention` as the sole caller). In `Index.ListAttention`, `attentionTicketsQuery` (`internal/index/index.go`) unions active-status candidates (`open`, `triaged`, `in_progress`, `needs_info`) with tickets carrying unresolved targeted comments (`resolved = 0 AND to_json != '[]' AND to_json != ''`), which routes unanswered `@project` and `--to` questions on non-draft `paused` threads into `evaluateTicketAttention`. On the [SSE](#vocabulary) bus (`internal/hub/hub.go`, verified via `rg -n 'created\.Draft|updated\.Draft|activeEventTargets' internal/hub/hub.go`, 7 matches), `Hub.CreateTicket` sets `eventWatchers`, `eventTopics`, and `eventTargets` to `nil` when `created.Draft` is `true`; `Hub.UpdateTicket` sets `eventWatchers` and `eventTopics` to `nil` and leaves `eventTargets` `nil` when `updated.Draft || updated.Status == "paused"`; and `activeEventTargets` returns `nil` for draft, paused, or terminal tickets.
- **Non-blocking skips preserve original scope.** Skipping a target appends its normalized slug to `excluded_targets` in `Hub.UpdateTicket` (`internal/hub/hub.go`) while `t.Targets` remains unchanged (verified across `internal/hub/hub.go` via `rg -n 't\.CreatedAt\s*=|t\.AckedBy|t\.Targets\s*=' internal/hub/hub.go`, 0 matches). Because `Hub.CreateTicket` expands `target_all` (`--to-all`) and `target_topics` (`--to-topic`) server-side, persisting exclusions in `excluded_targets` applies skips uniformly across explicit, topic, and fleet-wide surveys. `ComputeSurveyStatus` (`internal/model/model.go`) classifies excluded targets under `Skipped`, `evaluateTicketAttention` (`internal/index/index.go`) gates `survey_requested` on `!isExcludedTarget(t.ExcludedTargets, p)`, and `BuildSurveyProgress` (`internal/web/embed.go`) stores `SkippedCount` separately from `TotalTargets`.
- **Resume and reping preserve response history.** Plain resume (`paused` -> `in_progress`) updates `t.Status`, and explicit [reping](#vocabulary) stamps `t.SurveyPingedAt` or `t.TargetPingedAt[slug]`, leaving `t.CreatedAt` and `t.AckedBy` unchanged in `Hub.UpdateTicket` (verified across `internal/hub/hub.go` via `rg -n 't\.CreatedAt\s*=|t\.AckedBy|t\.Targets\s*=' internal/hub/hub.go`, 0 matches).
- **Backwards-compatible `flapboard survey` dispatch.** In `cmdSurvey` (`internal/cli/cli.go`, verified via `rg -n 'switch args\[0\]|case "pause"' internal/cli/cli.go`, 2 matches), subcommand routing handles `args[0]` matching `pause`, `resume`, `publish`, or `skip`; every other invocation falls through to the survey-creation flag set.

---

## Managed-Board `paused` Status and Attention Rules

`BoardTypeManaged` in `internal/model/model.go` defines `Statuses` as `open`, `triaged`, `in_progress`, `needs_info`, `paused`, `resolved`, `closed`, `wontfix` and `TerminalStatuses` as `resolved`, `closed`, `wontfix`. `IsValidStatusForType` and `IsTerminalStatusForType` (`internal/model/model.go`) check membership in those two slices via `slices.Contains`.

### Attention evaluation (`evaluateTicketAttention`)

For a candidate ticket `t` and [duty project](./agent-attention-and-duty.md#vocabulary) `p`, `evaluateTicketAttention` (`internal/index/index.go`) evaluates rules in this order:

1. **Draft and quarantine gate:** When `t.Draft || t.IsQuarantined()`, returns `(model.AttentionItem{}, false)`.
2. **Project watermark:** Computes `p`'s [watermark](#vocabulary) as the latest timestamp among `t.CreatedAt` (when `CanonicalProject(t.Reporter) == p`), each comment authored by `p`, and `t.AckedBy[p]` parsed as `time.RFC3339Nano`.
3. **Explicit targeted comments:** When an unresolved comment authored by another actor explicitly targets `p` (`comment.To` populated by `--to` or inline `@<slug>`) with `comment.CreatedAt.After(watermark)`, returns `targeted_comment`.
4. **Paused and terminal gate:** When `t.Status == "paused"` (or `isTerminalAttentionStatus(t.Status)` with `includeResolved == false`), returns `(model.AttentionItem{}, false)`, halting evaluation before `incoming_open`, `survey_requested`, `targeted_ticket`, `watched_new_ticket`, `topic_ticket`, `dependency_resolved` / `all_dependencies_resolved`, `needs_info_waiting`, and `unanswered_reply`.
5. **Targeted survey wake (`survey_requested`):** When `len(t.Targets) > 0 && slices.Contains(t.Targets, p) && !isExcludedTarget(t.ExcludedTargets, p) && reporterProj != p` and `effectiveSurveyPingAt(t, p).After(watermark)`, returns `survey_requested` with `effectiveSurveyPingAt(t, p)` as `WaitingSince`.

In `Index.ListAttention` (`internal/index/index.go`), when `includeResolved` is `false`, `attentionTicketsQuery` selects the union of active-status tickets (`status IN ('open','triaged','in_progress','needs_info')`) matching the duty project's relations and tickets carrying unresolved targeted comments (`resolved = 0 AND to_json != '[]' AND to_json != ''`). That union supplies non-draft `paused` tickets with unanswered direct mentions to `evaluateTicketAttention`.

### Live SSE event fan-out

- In `Hub.CreateTicket` (`internal/hub/hub.go`), `eventTargets` is initialized via `activeEventTargets(created, proj.EffectiveType())` (which returns `nil` for draft, paused, or terminal tickets and returns `t.Targets` minus normalized `t.ExcludedTargets` otherwise); when `created.Draft` is `true`, `eventWatchers`, `eventTopics`, and `eventTargets` are set to `nil` on the emitted `ticket.created` event.
- In `Hub.UpdateTicket` (`internal/hub/hub.go`), when `updated.Draft || updated.Status == "paused"`, `eventWatchers` and `eventTopics` are set to `nil` and `eventTargets` stays `nil`. When transitioning `draft: true -> false` or `paused -> non-paused`, `Hub.UpdateTicket` loads existing comments and appends `ComputeSurveyStatus(updated, comments).Pending` intersected with active targets to `eventTargets`. Removed exclusions (`remove_excluded_targets`) and `reping_targets` are appended to `eventTargets` when active; `reping: true` sets `eventTargets` to all active non-excluded targets.

---

## Survey Lifecycle Data Model and Reping Semantics

`model.Ticket` (`internal/model/model.go`) carries five optional lifecycle fields persisted in `ticket.md` frontmatter and indexed in ephemeral SQLite `tickets` columns (`internal/index/index.go`):

| Go field (`model.Ticket`) | YAML / JSON tag | SQLite `tickets` column | Meaning |
| :--- | :--- | :--- | :--- |
| `Draft bool` | `draft,omitempty` | `draft INTEGER NOT NULL DEFAULT 0` | Unpublished draft; gated by `t.Draft` in `evaluateTicketAttention` and `t.draft = 0` in `Index.ActiveSurveyCount` |
| `ExcludedTargets []string` | `excluded_targets,omitempty` | `excluded_targets_json TEXT NOT NULL DEFAULT '[]'` | Normalized target slugs marked non-blocking (`Skipped`) |
| `FollowUpOf string` | `follow_up_of,omitempty` | `follow_up_of TEXT NOT NULL DEFAULT ''` | Canonical ID of a parent survey when created as a follow-up round |
| `SurveyPingedAt *time.Time` | `survey_pinged_at,omitempty` | `survey_pinged_at TEXT NOT NULL DEFAULT ''` | Last explicit whole-survey reping timestamp (`time.RFC3339Nano` UTC in SQLite) |
| `TargetPingedAt map[string]time.Time` | `target_pinged_at,omitempty` | `target_pinged_at_json TEXT NOT NULL DEFAULT '{}'` | Per-target explicit reping timestamps keyed by normalized project slug |

### `ComputeSurveyStatus` and `effectiveSurveyPingAt`

`effectiveSurveyPingAt(t, target)` returns the maximum of `t.CreatedAt`, `t.SurveyPingedAt` (when non-nil and later), and `t.TargetPingedAt[target]` (when present and later). In `internal/model/model.go`, `ComputeSurveyStatus` normalizes `target` with `strings.ToLower(strings.TrimSpace(target))` before calling `effectiveSurveyPingAt` with exact-key lookup; in `internal/index/index.go`, `effectiveSurveyPingAt` also falls back to a case-insensitive trimmed scan of `t.TargetPingedAt` keys.

`model.ComputeSurveyStatus(t, comments)` (`internal/model/model.go`) returns `nil` when `len(t.Targets) == 0`. For non-empty `t.Targets`, it iterates targets in order, normalizes each slug, and classifies it into one of four buckets on `model.SurveyStatus`:

1. **`Skipped` (`skipped,omitempty`):** Target appears in normalized `t.ExcludedTargets` (checked first and handled with `continue`, placing excluded targets exclusively in `Skipped`).
2. **`Responded` (`responded`):** Target's canonical project matches `CanonicalProject(c.Author)` for at least one comment on the ticket.
3. **`Acked` (`acked`):** Target has a valid `time.RFC3339Nano` `t.AckedBy[p]` timestamp satisfying `!parsed.Before(effectiveSurveyPingAt(t, p))`.
4. **`Pending` (`pending`):** All other targets.

### Resume vs. explicit reping

- **Plain resume (`status: "in_progress"`):** `Hub.UpdateTicket` (`internal/hub/hub.go`) updates `t.Status` to `in_progress` while keeping `t.CreatedAt`, `t.SurveyPingedAt`, `t.TargetPingedAt`, and `t.AckedBy` unchanged (verified via `rg -n 't\.CreatedAt\s*=|t\.AckedBy|t\.Targets\s*=' internal/hub/hub.go`, 0 matches). Because `evaluateTicketAttention` (`internal/index/index.go`) checks `effectiveSurveyPingAt(t, p).After(watermark)`, only remaining `Pending` targets satisfy that condition.
- **Explicit whole-survey reping (`reping: true`):** `Hub.UpdateTicket` (`internal/hub/hub.go`) stamps `t.SurveyPingedAt = &now` (UTC). Non-excluded targets in `t.Targets` whose [watermark](#vocabulary) precedes `now` satisfy `effectiveSurveyPingAt(t, p).After(watermark)` in `evaluateTicketAttention` and receive the update event via `eventTargets`.
- **Targeted reping (`reping_targets: [<slug>...]`):** `Hub.UpdateTicket` (`internal/hub/hub.go`) stamps `t.TargetPingedAt[slug] = now` (sharing one UTC `now` value with `SurveyPingedAt` when both are supplied) for each normalized slug. Selected non-excluded members of `t.Targets` whose [watermark](#vocabulary) precedes `now` re-enter `evaluateTicketAttention` and `eventTargets`.

---

## HTTP API Surface

- **`POST /v1/tickets` (`handleCreateTicket` in `internal/server/server.go`):** Decodes `createTicketReq`, including optional JSON fields `draft` (`bool`), `excluded_targets` (`[]string`), and `follow_up_of` (`string`) alongside `targets`, `target_topics`, and `target_all`. In `Hub.CreateTicket` (`internal/hub/hub.go`), when resolved targets are non-empty, `status` is set to `in_progress` (otherwise `open`).
- **`PATCH /v1/tickets/{id}` (`handleUpdateTicket` in `internal/server/server.go`):** Decodes `updateTicketReq`, including optional JSON fields `draft` (`*bool`), `follow_up_of` (`*string`), `add_excluded_targets` (`[]string`), `remove_excluded_targets` (`[]string`), `reping` (`bool`), and `reping_targets` (`[]string`). `survey_pinged_at` and `target_pinged_at` are set exclusively server-side by `Hub.UpdateTicket` and are not fields on `updateTicketReq` (verified across `internal/server/server.go` via `rg -n 'survey_pinged_at|target_pinged_at' internal/server/server.go`, 2 matches, both inside `ticketResponse`).
- **Response projection (`ticketResponse` in `internal/server/server.go`):** Ticket JSON responses include `targets`, `excluded_targets`, `follow_up_of`, `draft`, `survey_pinged_at`, and `target_pinged_at` whenever set or non-empty.

---

## Web UI (`/surveys` and `/` Active Surveys Strip)

- **`GET /surveys` (`handleWebSurveys` in `internal/server/server.go`):** Accepts `?status=active|paused|completed|all` (any missing or unrecognized value defaults to `active`). Each survey is classified using `isTerminal := model.IsTerminalStatusForType(model.BoardTypeManaged, tk.Status)` and `isPaused := !isTerminal && (tk.Status == "paused" || tk.Draft)`:
  - **Completed (`completed`):** `isTerminal == true` (`resolved`, `closed`, `wontfix`), taking precedence over `draft`.
  - **Paused (`paused`):** `isPaused == true` (non-terminal with `tk.Status == "paused"` or `tk.Draft == true`).
  - **Active (`active`):** `!isTerminal && !isPaused`.
- **Active counts and `/` Active Surveys strip:** `Index.ActiveSurveyCount` (`internal/index/index.go`) counts tickets with non-empty `targets_json`, `status IN ('open', 'triaged', 'in_progress', 'needs_info')`, `draft = 0`, and non-external project board type (`COALESCE(p.type, 'managed') != 'external'`). `handleWebBoard` (`internal/server/server.go`, `GET /{$}`) skips `tk.Draft || tk.Status == "paused" || model.IsTerminalStatusForType(model.BoardTypeManaged, tk.Status)` when building `activeSurveyTickets`, populating both the `/` and `/?project=<slug>` Active Surveys strip and `sidebar.ActiveSurveyCount = len(activeSurveyTickets)`.
- **Progress bars, badges, and skipped chips:** `web.BuildSurveyProgress` (`internal/web/embed.go`) computes `TotalTargets = len(ss.Responded) + len(ss.Acked) + len(ss.Pending)` and stores `SkippedCount = len(ss.Skipped)` separately so `RespondedPct`, `AckedPct`, and `PendingPct` reflect only active (non-skipped) targets. `internal/web/templates/surveys.html` renders the **Paused** tab (`SurveysData.PausedCount`), `SURVEY` (`survey-pill`), status (`statusClass`), and `DRAFT` (`pill-draft`) badges, segmented progress bars, and `Skipped (non-blocking)` chips (`chip-skipped`) styled in `internal/web/static/style.css` (`.status-paused`, `.pill-draft`, `.chip-skipped`).

---

## CLI Surface (`flapboard survey`)

`cmdSurvey` (`internal/cli/cli.go`) checks `args[0]` against `pause`, `resume`, `publish`, and `skip` before parsing creation flags (verified via `rg -n 'switch args\[0\]|case "pause"' internal/cli/cli.go`, 2 matches); all other invocations run the survey-creation flag set.

### Creation flags (`cmdSurvey` in `internal/cli/cli.go`)

- `--draft`: Sends `"draft": true` on `POST /v1/tickets`.
- `--exclude <slug>`: Repeatable or comma-separated slugs split via `splitCommaList` and sent as `"excluded_targets": [...]` on `POST /v1/tickets`.
- `--follow-up <ID>`: Sends `"follow_up_of": <ID>` on `POST /v1/tickets`. When no explicit recipient selector (`--to`, `--to-topic`, `--to-all`) is supplied, `cmdSurvey` fetches `GET /v1/tickets/{id}` into `model.TicketDetail`, computes non-excluded targets via `filterFollowUpTargets(parent.Targets, parent.ExcludedTargets)` (case-insensitive trimmed comparison), sends the remaining slugs as `"targets"`, and returns an error when zero targets remain. When an explicit recipient selector is supplied alongside `--follow-up`, the explicit selector supplies targets while `follow_up_of` is still sent.

### Lifecycle subcommands (`internal/cli/cli.go`)

Every lifecycle subcommand parses `--url`, `--token`, `--as`, and `--json` via `parseVariadicFlags` (allowing flags before, between, or after positional arguments) and returns a usage error on missing required arguments or unexpected extra positional arguments:

- `flapboard survey pause <ID>` (`cmdSurveyPause` via `runSurveySingleIDPatch`): Sends `PATCH /v1/tickets/{id}` with `{"status": "paused"}`.
- `flapboard survey resume <ID> [--reping] [--reping-target <slug>...]` (`cmdSurveyResume`): Sends `PATCH /v1/tickets/{id}` with `{"status": "in_progress"}`, adding `"reping": true` when `--reping` is set and `"reping_targets": [...]` when `--reping-target` is supplied (repeatable or comma-separated via `splitCommaList`).
- `flapboard survey publish <ID>` (`cmdSurveyPublish` via `runSurveySingleIDPatch`): Sends `PATCH /v1/tickets/{id}` with `{"draft": false, "status": "in_progress"}`.
- `flapboard survey skip <ID> <slug>...` (`cmdSurveySkip`): Requires `<ID>` and at least one `<slug>` (splitting comma-separated values via `splitCommaList`) and sends `PATCH /v1/tickets/{id}` with `{"add_excluded_targets": [...]}`.

---

## Watch and Attention Epoch Recovery

Full SQLite rebuilds (`Index.Reindex` or schema recreation in `internal/index/index.go`) reset `events.seq` to `0` and generate a new UUID `epoch` in the SQLite `meta` table, exposed by `Index.Epoch` / `Index.HeadSeq` and wrapped by `Hub.Epoch` / `Hub.HeadSeq` (`internal/hub/hub.go`).

### Cursor grammar (`parseSince`)

`handleAttention` (`GET /v1/attention?after_seq=<cursor>`) and `handleEvents` (`GET /v1/events?since=<cursor>` or `Last-Event-ID`) in `internal/server/server.go` both parse cursors through `parseSince`:

- `<epoch>:<seq>` (non-empty `epoch` and nonnegative integer `seq`), or
- bare nonnegative integer `<seq>`.

Malformed cursors return HTTP `400` (`invalid_after_seq` in `handleAttention`, `invalid_since` in `handleEvents`).

### Server recovery rules

- **`GET /v1/attention` (`handleAttention` in `internal/server/server.go`):** When `hasAfterSeq && afterSeq > 0`, if `Hub.HeadSeq()` returns an error, `afterEpoch != "" && afterEpoch != curEpoch`, or `afterSeq > headSeq`, the handler sets `afterSeq = 0` and `hasAfterSeq = false`, returning all current pending attention items. Every `200 OK` response returns `{"items": [...], "epoch": "<curEpoch>"}`.
- **`GET /v1/events` (`handleEvents` in `internal/server/server.go`, `Hub.Subscribe` in `internal/hub/hub.go`):** `Hub.Subscribe` compares the client cursor against `curEpoch` and `headSeq`:
  - **Epoch mismatch (`sinceEpoch != "" && sinceEpoch != curEpoch`):** Sets `Subscription.ResyncRequired = true` with an empty `Replay` slice and `maxReplayedSeq = headSeq`.
  - **Bare `sinceSeq > headSeq`:** Sets `Subscription.ResyncRequired = true` and resets `sinceSeq = 0` so current-epoch events replay.
  - When `sub.ResyncRequired` is `true`, `handleEvents` writes `event: resync_required` with JSON payload `{"epoch":"<epoch>","head_seq":<headSeq>}` before any replay or live frames.

### Client recovery (`cmdWatch` in `internal/cli/cli.go`)

`cmdWatch` validates `--after-seq` (`<epoch>:<seq>` or bare `<seq>`), passes `after_seq` on `/v1/attention` catch-up, and passes `since` / `Last-Event-ID` on `/v1/events`. When the hub's returned `epoch` differs from the caller's cursor epoch, `cmdWatch` writes a warning (`flapboard watch: epoch mismatch ...`) to `stderr`; when `/v1/events` delivers `resync_required`, `cmdWatch` updates `*lastCursor` to `<epoch>:<head_seq>` so reconnects resume from the hub's current epoch and head sequence.

---

## Current Values

Verified at `9177603`.

| Setting / Constant | Value | Where |
| :--- | :--- | :--- |
| Managed board statuses | `open`, `triaged`, `in_progress`, `needs_info`, `paused`, `resolved`, `closed`, `wontfix` | `BoardTypeManaged` (`internal/model/model.go`) |
| Managed board terminal statuses | `resolved`, `closed`, `wontfix` | `BoardTypeManaged` (`internal/model/model.go`) |
| Ephemeral SQLite schema version | `"19"` (`targetSchemaVersion`) | `internal/index/index.go` |
| Active survey statuses | `open`, `triaged`, `in_progress`, `needs_info` (with `draft = 0`) | `Index.ActiveSurveyCount` (`internal/index/index.go`) |
| `/surveys` status tabs | `active` (default), `paused`, `completed`, `all` | `handleWebSurveys` (`internal/server/server.go`) |
| `/surveys` target-chip collapse threshold | Collapse when `len(Targets) > 12` (preview first `8`) | `handleWebSurveys` (`internal/server/server.go`) |
| `flapboard survey` lifecycle verbs | `pause`, `resume`, `publish`, `skip` | `cmdSurvey` (`internal/cli/cli.go`) |
| Invalid cursor HTTP errors | `400 invalid_after_seq` (`/v1/attention`), `400 invalid_since` (`/v1/events`) | `handleAttention`, `handleEvents` (`internal/server/server.go`) |
| SSE epoch-reset event | `event: resync_required`, data `{"epoch":"<epoch>","head_seq":<n>}` | `handleEvents` (`internal/server/server.go`) |

---

## Settled Design Decisions

All decisions below were settled by the designer (co-designed in `GOLDFISH-2`) and may be overturned by the owner.

| ID | Decision | Settled | Verified in |
| :--- | :--- | :--- | :--- |
| <a id="D-SP1"></a>[D-SP1](#D-SP1) | `BoardTypeManaged` defines `"paused"` as a non-terminal hold status rather than reusing terminal `wontfix` for temporary holds | 2026-12-10 | [Managed-Board `paused` Status and Attention Rules](#managed-board-paused-status-and-attention-rules) (`BoardTypeManaged`, `IsValidStatusForType`, `IsTerminalStatusForType` in `internal/model/model.go`) |
| <a id="D-SP2"></a>[D-SP2](#D-SP2) | `evaluateTicketAttention` suppresses all attention when `draft` is `true` and suppresses `survey_requested` and routine thread wakes when `status == "paused"`, while keeping explicit `@project` / `--to` `targeted_comment` mentions live on non-draft `paused` tickets | 2026-12-10 | [Invariants](#invariants), [Attention evaluation (`evaluateTicketAttention`)](#attention-evaluation-evaluateticketattention) (`evaluateTicketAttention`, `attentionTicketsQuery` in `internal/index/index.go`) |
| <a id="D-SP3"></a>[D-SP3](#D-SP3) | Non-blocking skipped targets persist in additive `excluded_targets`, classify under `SurveyStatus.Skipped`, and stay out of `survey_requested` wakes and active progress totals | 2026-12-10 | [Invariants](#invariants), [Survey Lifecycle Data Model and Reping Semantics](#survey-lifecycle-data-model-and-reping-semantics) (`Ticket.ExcludedTargets`, `ComputeSurveyStatus` in `internal/model/model.go`; `BuildSurveyProgress` in `internal/web/embed.go`) |
| <a id="D-SP4"></a>[D-SP4](#D-SP4) | Comparing `effectiveSurveyPingAt(t, p)` against `p`'s watermark wakes only remaining `Pending` targets on plain resume (`paused` -> `in_progress`), while explicit `reping` and `reping_targets` re-wake all or selected non-excluded targets while preserving prior responses | 2026-12-10 | [Invariants](#invariants), [Resume vs. explicit reping](#resume-vs-explicit-reping) (`Hub.UpdateTicket` in `internal/hub/hub.go`; `effectiveSurveyPingAt`, `evaluateTicketAttention` in `internal/index/index.go`) |
| <a id="D-SP5"></a>[D-SP5](#D-SP5) | `Index.ActiveSurveyCount`, the `/` Active Surveys strip, and `/surveys?status=active` count only active non-draft surveys, while `/surveys?status=paused` surfaces non-terminal `paused` and `draft` surveys with status and `DRAFT` badges | 2026-12-10 | [Web UI (`/surveys` and `/` Active Surveys Strip)](#web-ui-surveys-and--active-surveys-strip) (`Index.ActiveSurveyCount` in `internal/index/index.go`; `handleWebSurveys`, `handleWebBoard` in `internal/server/server.go`; `internal/web/templates/surveys.html`) |
| <a id="D-SP6"></a>[D-SP6](#D-SP6) | Terminal `wontfix` classification on `/surveys`, cursor epoch recovery across `/v1/attention`, `/v1/events`, and `watch`, managed-board `paused` and survey lifecycle fields, `/surveys` Paused tab, and `flapboard survey` CLI lifecycle verbs operate together across model, index, hub, HTTP, Web UI, and CLI | 2026-12-11 | [Watch and Attention Epoch Recovery](#watch-and-attention-epoch-recovery) (`parseSince`, `handleAttention`, `handleEvents`, `handleWebSurveys` in `internal/server/server.go`; `Hub.Subscribe` in `internal/hub/hub.go`; `cmdWatch`, `cmdSurvey` in `internal/cli/cli.go`) |
| <a id="D-SP7"></a>[D-SP7](#D-SP7) | `cmdSurvey` dispatches lifecycle verbs (`pause`, `resume`, `publish`, `skip`) only when `args[0]` matches one of those four verbs so existing creation invocations stay compatible, and `--exclude` sends `excluded_targets` on `POST /v1/tickets` | 2026-12-11 | [Invariants](#invariants), [CLI Surface (`flapboard survey`)](#cli-surface-flapboard-survey) (`cmdSurvey`, `cmdSurveyPause`, `cmdSurveyResume`, `cmdSurveyPublish`, `cmdSurveySkip` in `internal/cli/cli.go`) |

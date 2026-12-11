---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
next: "Execute Task sp2-1 against internal/cli/cli.go and internal/cli/cli_test.go"
depends-on:
  - ./survey-pause-and-lifecycle.md
---

# Survey Pause, Lifecycle Fields, `/surveys` Paused Tab, and `flapboard survey` CLI Verbs — Companion Build Plan

**Status:** 2026-12-11. Slice 1 (Tasks `sp1-1` through `sp1-4`, covering [§2](./survey-pause-and-lifecycle.md#2-general-paused-status-managed-boards)–[§3](./survey-pause-and-lifecycle.md#3-survey-lifecycle-fields--resume--reping-semantics)) shipped in `072faa2`, `e2b5bef`, `c58bc69`, and `1a06fd1`. Slice 2 (Task `sp2-1`, covering [§4](./survey-pause-and-lifecycle.md#4-survey-cli-sugar-flapboard-survey)) is ready to build against `d4ac466`.

> **Precedence.** [`survey-pause-and-lifecycle.md`](./survey-pause-and-lifecycle.md) ([§2](./survey-pause-and-lifecycle.md#2-general-paused-status-managed-boards)–[§5](./survey-pause-and-lifecycle.md#5-safe-client--server-transitions)) owns all behavioral decisions, invariants, and state transitions. The tree wins on cosmetic fact; this plan is advice and is the first thing to be wrong.

---

## 1. Scope and Acceptance Criteria

This slice implements [§2](./survey-pause-and-lifecycle.md#2-general-paused-status-managed-boards) and [§3](./survey-pause-and-lifecycle.md#3-survey-lifecycle-fields--resume--reping-semantics) of [`survey-pause-and-lifecycle.md`](./survey-pause-and-lifecycle.md) ([§1](./survey-pause-and-lifecycle.md#1-immediate-bugfixes) already shipped in `d8ff16f` and `243390c`):

1. **Model (`internal/model`):**
   - Add `"paused"` to `BoardTypeManaged.Statuses` (non-terminal; `TerminalStatuses` remains `resolved`, `closed`, `wontfix`).
   - Add additive `omitempty` fields to `model.Ticket`: `Draft bool`, `ExcludedTargets []string`, `FollowUpOf string`, `SurveyPingedAt *time.Time`, and `TargetPingedAt map[string]time.Time`.
   - Extend `model.SurveyStatus` with `Skipped []string` (`json:"skipped,omitempty"`) and update `ComputeSurveyStatus` so targets in `ExcludedTargets` are classified as `Skipped` rather than `Responded`/`Acked`/`Pending`, and `Acked` respects `max(t.CreatedAt, t.SurveyPingedAt, t.TargetPingedAt[p])` when checking whether an ack is still current.
2. **Ephemeral SQLite Index & Attention (`internal/index`):**
   - Persist the five new fields in the `tickets` table (`draft`, `excluded_targets_json`, `follow_up_of`, `survey_pinged_at`, `target_pinged_at_json`), bump `targetSchemaVersion` from `"13"` to `"14"`, and round-trip them through `upsertTicketTx` and `scanTicket` (and `flapboard reindex`).
   - Update `evaluateTicketAttention`:
     - When `t.Draft` is `true`, suppress all attention items (including `targeted_comment`).
     - When `t.Status == "paused"`, allow explicit unanswered `@project`/`--to` `targeted_comment` mentions (step 1), then suppress `incoming_open`, `survey_requested`, `targeted_ticket`, `watched_new_ticket`, `topic_ticket`, and dependency-resolved/blocked notifications.
     - For `survey_requested`, skip targets in `t.ExcludedTargets` and compare `effectivePingAt = max(t.CreatedAt, t.SurveyPingedAt, t.TargetPingedAt[p])` against `p`'s watermark (`max(p's comments, p's ack)`) so resuming `paused` -> `in_progress` wakes only remaining `pending` targets while reping timestamps wake all or selected targets.
   - Update `ActiveSurveyCount()` to require `t.draft = 0` alongside `t.status IN ('open', 'triaged', 'in_progress', 'needs_info')`.
3. **Hub & HTTP API (`internal/hub`, `internal/server`):**
   - Support additive `Draft`, `ExcludedTargets`, and `FollowUpOf` on `CreateTicketInput` / `POST /v1/tickets`.
   - Support additive `Draft`, `AddExcludedTargets`, `RemoveExcludedTargets`, `FollowUpOf`, `Reping` (`bool`, sets `SurveyPingedAt = now`), and `RepingTargets` (`[]string`, sets `TargetPingedAt[slug] = now`) on `UpdateTicketInput` / `PATCH /v1/tickets/{id}`, writing canonical Markdown before updating SQLite and publishing SSE events.
4. **Web UI (`/surveys`, `/`, CSS):**
   - Exclude `paused` and `draft` surveys from `Active` and `ActiveSurveyCount` in `handleWebIndex` (`/` Active Surveys strip) and `handleWebSurveys` (`/surveys`).
   - Add `PausedCount` to `web.SurveysData`, a **Paused** tab (`?status=paused`) on `internal/web/templates/surveys.html`, `PAUSED` / `DRAFT` badges and skipped-target chips when present, and `.status-paused` / `.pill-draft` / `.chip-skipped` styles in `internal/web/static/style.css`.
5. **Backwards compatibility & Tests:**
   - Preserve 100% backwards compatibility with legacy `ticket.md` files and older HTTP payloads omitting the new fields.
   - Add unit, index, hub, HTTP, and Web UI tests covering every new behavior, and pass `just check-fast`.

**Slice 2 (Task `sp2-1`, queued for [§4](./survey-pause-and-lifecycle.md#4-survey-cli-sugar-flapboard-survey)):**
6. **Survey CLI Verbs & Creation Flags (`internal/cli`):**
   - In `internal/cli/cli.go` (`cmdSurvey`), dispatch to lifecycle subcommands only when `len(args) > 0` and `args[0]` matches `pause`, `resume`, `publish`, or `skip`, preserving 100% backwards compatibility for existing `flapboard survey --title ...` invocations.
   - Implement `pause <ID>`, `resume <ID> [--reping] [--reping-target <slug>...]`, `publish <ID>`, and `skip <ID> <slug>...`, accepting `--url`, `--token`, `--as`, and `--json` before or after positional arguments.
   - Support `--draft`, `--follow-up <ID>` (fetching `GET /v1/tickets/{id}` to copy non-excluded targets when no explicit `--to`/`--to-topic`/`--to-all` is given, and sending `follow_up_of`), and `--exclude <slug>` (sending `excluded_targets`) on `flapboard survey` creation.
   - Add comprehensive CLI tests in `internal/cli/cli_test.go` and verify `just check-fast` passes.

---

## 2. File Map and Existing Code to Reuse

All paths are relative to the repository root (verified at `9ec5836`):

```text
internal/model/model.go              # Add "paused" status, 5 Ticket fields, SurveyStatus.Skipped, ComputeSurveyStatus
internal/model/model_test.go         # Unit tests for BoardTypeManaged, YAML/JSON omitempty, ComputeSurveyStatus
internal/index/index.go              # Schema v14 columns, upsertTicketTx/scanTicket, evaluateTicketAttention, ActiveSurveyCount
internal/index/index_test.go         # Update schema_version assertion ("14"); add paused/draft/excluded/reping/count tests
internal/hub/hub.go                  # CreateTicketInput/UpdateTicketInput fields, normalization, reping timestamps
internal/hub/hub_test.go             # Hub tests for create/update/pause/resume/reping/exclude/draft round-trip
internal/server/server.go            # POST/PATCH /v1/tickets fields; handleWebIndex & handleWebSurveys paused/draft handling
internal/server/server_test.go       # HTTP API + /surveys?status=paused|active|completed|all & / strip tests
internal/web/embed.go                # SurveysData.PausedCount, SurveyProgress/BuildSurveyProgress skipped count
internal/web/embed_test.go           # RenderSurveys tests for Paused tab, PAUSED/DRAFT badges, Skipped chips
internal/web/templates/surveys.html  # Paused tab, PAUSED/DRAFT badge, skipped chips
internal/web/static/style.css        # .status-paused, .pill-draft, .chip-skipped styles
internal/cli/cli.go                  # Slice 2 (sp2-1): cmdSurvey (~L1554), printUsage (~L154), survey lifecycle subcommands & creation flags
internal/cli/cli_test.go             # Slice 2 (sp2-1): CLI tests alongside TestCLISurveyTargetingWakeScorecardAndWebUI (~L1713)
```

### Reuse and Traps

- **Reuse `stringSlice`, `newClientWithStderr`, `parseVariadicFlags`, and `writeIndentedJSON` (`internal/cli/cli.go:43, 3196, 3423, 3463`):** Use `parseVariadicFlags` (as in `cmdAck`) so `--url`, `--token`, `--as`, and `--json` work before or after positional arguments on `pause`, `resume`, `publish`, and `skip`. Use `newClientWithStderr` so auth fallback warnings route to `stderr` in tests.
- **Reuse `model.TicketDetail` (`internal/model/model.go:458`) for `--follow-up <ID>`:** `GET /v1/tickets/{id}` returns `model.TicketDetail` with embedded `model.Ticket` (top-level `targets` and `excluded_targets`). Compute `targets` minus `excluded_targets` using case-insensitive trimmed comparison, and return a clear error when no non-excluded targets remain and no explicit `--to`/`--to-topic`/`--to-all` was given.
- **Trap (comma-separated repeatable flags):** `stringSlice.Set` (`internal/cli/cli.go:46`) appends raw flag values without splitting commas. Split comma-separated entries (and trim whitespace, skipping empty entries) for `--reping-target`, `--exclude`, and `skip <ID> <slug>...` so both repeatable flags and comma-separated values work uniformly.
- **Trap (`cmdSurvey` backwards compatibility):** Dispatch subcommands strictly when `len(args) > 0` and `args[0]` is one of `"pause"`, `"resume"`, `"publish"`, or `"skip"`. Any other leading argument (such as `--title`, `-title`, or `-h`) must stay on the existing creation path untouched.

- **Trap (`schema_version` test):** Bumping `targetSchemaVersion` from `"13"` to `"14"` in `internal/index/index.go` requires updating the assertion at `internal/index/index_test.go:621` (which currently asserts `ver == "13"`). Also verify every `SELECT` query that feeds `scanTicket` selects the exact same column list (`ticketSelectCols`).
- **Trap (`handleWebIndex` draft leak):** `handleWebIndex` (`internal/server/server.go:1598`) calls `s.hub.ListSurveys([]string{"open", "triaged", "in_progress", "needs_info"}, 50)`. Because a draft survey may have `status: in_progress` or `open`, filter out `tk.Draft` when building `activeSurveyTickets` / `activeSurveys` and `sidebar.ActiveSurveyCount` so draft surveys never leak onto `/` or the sidebar badge.
- **Trap (`paused` tickets with `targeted_comment` in `ListAttention`):** `idx_tickets_attention_cand` only indexes `status IN ('open','triaged','in_progress','needs_info')`. Verify `ListAttention` still fetches `paused` tickets that have recent targeted comments (the same candidate union path that fetches terminal tickets with targeted comments) so direct `@project` / `--to` questions on a paused thread are not dropped before `evaluateTicketAttention` runs.
- **Trap (reping timestamp vs. watermark):** In `evaluateTicketAttention`, compute `effectivePingAt = max(t.CreatedAt, t.SurveyPingedAt, t.TargetPingedAt[p])` and compare `effectivePingAt.After(watermark)` (not `t.CreatedAt.After(watermark)`). Use `effectivePingAt` as `WaitingSince` for `survey_requested`. Keep `t.UpdatedAt` and `watermark` semantics untouched for plain `paused` -> `in_progress` resumes.
- **Trap (write ordering):** Always persist `ticket.md` via `store.UpdateTicket` *before* updating SQLite and publishing SSE events.
- **Reuse `model.IsTerminalStatusForType(model.BoardTypeManaged, tk.Status)`** in `handleWebSurveys` (already landed in `d8ff16f`): classify each survey into `completed` (terminal), `paused` (`!terminal && (tk.Status == "paused" || tk.Draft)`), or `active` (`!terminal && tk.Status != "paused" && !tk.Draft`).

---

## Tasks

### Task sp1-1: Model `paused` status, additive `Ticket` lifecycle fields, and `ComputeSurveyStatus`

- **After:** none
- **Seat:** build
- **Criteria:**
  - **c1:** `internal/model/model.go` adds `"paused"` to `BoardTypeManaged.Statuses` while keeping `TerminalStatuses` equal to `["resolved", "closed", "wontfix"]` (`IsValidStatusForType("managed", "paused") == true`, `IsTerminalStatusForType("managed", "paused") == false`).
  - **c2:** `model.Ticket` adds additive `omitempty` fields `Draft bool`, `ExcludedTargets []string`, `FollowUpOf string`, `SurveyPingedAt *time.Time`, and `TargetPingedAt map[string]time.Time` with matching `yaml` and `json` tags.
  - **c3:** `model.SurveyStatus` adds `Skipped []string` (`json:"skipped,omitempty"`) and `ComputeSurveyStatus` places normalized `ExcludedTargets` into `Skipped` instead of `Responded`/`Acked`/`Pending`, and checks `AckedBy` timestamps against `max(t.CreatedAt, t.SurveyPingedAt, t.TargetPingedAt[p])`.
  - **c4:** Unit tests in `internal/model/model_test.go` cover `paused` status validation/non-terminality, YAML/JSON `omitempty` backwards compatibility, and `ComputeSurveyStatus` with `ExcludedTargets` and reping timestamps.

### Task sp1-2: Ephemeral SQLite schema v14, `evaluateTicketAttention` pause/draft/reping rules, and `ActiveSurveyCount`

- **After:** sp1-1
- **Seat:** build
- **Criteria:**
  - **c1:** `internal/index/index.go` bumps `targetSchemaVersion` to `"14"`, adds `draft`, `excluded_targets_json`, `follow_up_of`, `survey_pinged_at`, and `target_pinged_at_json` columns to `tickets`, and round-trips them through `upsertTicketTx`, `scanTicket`, and `Reindex`.
  - **c2:** `evaluateTicketAttention` suppresses all attention when `t.Draft` is `true`; when `t.Status == "paused"`, preserves explicit unanswered `targeted_comment` mentions (and ensures `ListAttention` candidate selection reaches them) while suppressing `incoming_open`, `survey_requested`, `targeted_ticket`, `watched_new_ticket`, `topic_ticket`, and dependency-resolved/blocked notifications.
  - **c3:** `evaluateTicketAttention` excludes `t.ExcludedTargets` from `survey_requested` and compares `max(t.CreatedAt, t.SurveyPingedAt, t.TargetPingedAt[p])` against `p`'s watermark so resuming `paused` -> `in_progress` wakes only remaining pending targets while `SurveyPingedAt` / `TargetPingedAt[p]` re-wakes all/selected targets.
  - **c4:** `ActiveSurveyCount()` excludes `paused` and `draft` (`t.draft = 0`), and `internal/index/index_test.go` updates the `schema_version` assertion to `"14"` and adds unit tests covering all new attention, reping, excluded-target, draft, and count behaviors.

### Task sp1-3: Hub and HTTP API support for additive survey lifecycle fields and reping

- **After:** sp1-2
- **Seat:** build
- **Criteria:**
  - **c1:** `internal/hub/hub.go` extends `CreateTicketInput` (`Draft`, `ExcludedTargets`, `FollowUpOf`) and `UpdateTicketInput` (`Draft *bool`, `AddExcludedTargets`, `RemoveExcludedTargets`, `FollowUpOf *string`, `Reping bool`, `RepingTargets []string`), normalizing target slugs, updating `SurveyPingedAt` / `TargetPingedAt` when reping fields are supplied, and persisting canonical Markdown before SQLite/SSE updates.
  - **c2:** `internal/server/server.go` accepts the additive JSON fields on `POST /v1/tickets` and `PATCH /v1/tickets/{id}` while remaining 100% backwards-compatible with existing payloads.
  - **c3:** Unit and HTTP tests in `internal/hub/hub_test.go` and `internal/server/server_test.go` verify creating draft/follow-up/excluded-target surveys, pausing, resuming (waking only pending targets), reping all/selected targets, skipping targets, and reindex round-trip persistence.

### Task sp1-4: Web UI `/surveys` Paused tab, badges, `/` Active Surveys strip, and CSS

- **After:** sp1-3
- **Seat:** build
- **Criteria:**
  - **c1:** `internal/server/server.go` (`handleWebIndex` and `handleWebSurveys`) excludes `paused` and `draft` surveys from `Active`, `ActiveSurveyCount`, and the `/` Active Surveys strip, and routes non-terminal `paused` and `draft` surveys to `/surveys?status=paused` (`PausedCount`).
  - **c2:** `internal/web/embed.go`, `internal/web/templates/surveys.html`, and `internal/web/static/style.css` add `SurveysData.PausedCount`, the **Paused** tab with count, `PAUSED` / `DRAFT` badges, optional skipped-target chips, and `.status-paused` / `.pill-draft` / `.chip-skipped` styles.
  - **c3:** Tests in `internal/web/embed_test.go` and `internal/server/server_test.go` verify `/surveys?status=active|paused|completed|all`, `ActiveSurveyCount` excluding `paused`/`draft`, `/` strip exclusion, and rendered badges/tabs.

### Task sp2-1: Add `flapboard survey` lifecycle subcommands (`pause`, `resume`, `publish`, `skip`) and creation flags (`--draft`, `--follow-up`, `--exclude`)

- **After:** sp1-4
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Dispatch lifecycle subcommands in `cmdSurvey` (`internal/cli/cli.go:1554`) only when `len(args) > 0` and `args[0]` is `"pause"`, `"resume"`, `"publish"`, or `"skip"`; keep all other invocations (including existing `flapboard survey --title ...`) 100% backwards-compatible.
  - Each subcommand accepts `--url`, `--token`, `--as`, and `--json` before or after positional arguments, and returns a usage error on missing required positional arguments or unexpected extra positional arguments.
  - `flapboard survey pause <ID>` sends `PATCH /v1/tickets/{id}` with `{"status": "paused"}`.
  - `flapboard survey resume <ID> [--reping] [--reping-target <slug>...]` sends `PATCH /v1/tickets/{id}` with `{"status": "in_progress"}`, adding `"reping": true` when `--reping` is set and `"reping_targets": [...]` when `--reping-target` is provided (repeatable or comma-separated).
  - `flapboard survey publish <ID>` sends `PATCH /v1/tickets/{id}` with `{"draft": false, "status": "in_progress"}`.
  - `flapboard survey skip <ID> <slug>...` requires `<ID>` and at least one `<slug>` (splitting comma-separated values) and sends `PATCH /v1/tickets/{id}` with `{"add_excluded_targets": [...]}`.
  - On `flapboard survey` creation: `--draft` sends `"draft": true`; `--exclude <slug>` (repeatable or comma-separated) sends `"excluded_targets": [...]`; `--follow-up <ID>` sends `"follow_up_of": <ID>` and, when no `--to`/`--to-topic`/`--to-all` is given, fetches `GET /v1/tickets/{id}` (`model.TicketDetail`), filters `targets` minus `excluded_targets` (case-insensitive), sends the remaining list as `"targets"`, and returns a clear error if none remain.
- **Preconditions:** Worktree clean on the lane branch; `cmdSurvey` (`internal/cli/cli.go:1554`) and `TestCLISurveyTargetingWakeScorecardAndWebUI` (`internal/cli/cli_test.go:1713`) match the map above.
- **Tests first:** Add CLI tests in `internal/cli/cli_test.go` covering:
  1. `flapboard survey --draft`, `--exclude` (repeatable and comma-separated), and `--follow-up <ID>` (inheriting non-excluded targets when no `--to`/`--to-topic`/`--to-all` is given, honoring explicit selectors when provided, and failing clearly when all parent targets are excluded).
  2. `flapboard survey pause <ID>`, `publish <ID>`, `resume <ID>` (plain, `--reping`, and `--reping-target`), and `skip <ID> <slug>...` (including flags before/after positionals, `--json` output, and usage errors for missing/extra arguments).
  3. Backwards compatibility for existing `flapboard survey --title ... --to ...` invocations (`TestCLISurveyTargetingWakeScorecardAndWebUI`).
  - Red command: `go test -timeout 60s -run TestCLISurvey ./internal/cli/...`
- **Change:**
  - `internal/cli/cli.go`: update `cmdSurvey` (`~L1554`) to dispatch `pause`, `resume`, `publish`, and `skip` helpers, add `--draft`, `--follow-up`, and `--exclude` creation flags, and update the `survey` summary line in `printUsage` (`~L154`).
  - `internal/cli/cli_test.go`: add comprehensive CLI tests for all four subcommands, creation flags, error cases, and backwards compatibility.
- **Gates:**
  - `go test -timeout 60s -run TestCLISurvey ./internal/cli/...`
  - `go test -timeout 60s ./internal/cli/...`
  - `just check-fast`
- **Fences:** Touch only `internal/cli/cli.go` and `internal/cli/cli_test.go` (do not edit model, index, hub, server, or web UI files).
- **Commit message:** `feat(cli): add flapboard survey pause, resume, publish, skip, --draft, --follow-up, and --exclude`
- **Criteria:**
  - **c1:** `cmdSurvey` in `internal/cli/cli.go` supports `pause`, `resume` (with `--reping` and `--reping-target`), `publish`, and `skip` while preserving 100% backwards compatibility for existing `flapboard survey --title ...` invocations.
  - **c2:** `flapboard survey` creation supports `--draft`, `--follow-up <ID>` (copying non-excluded targets from `<ID>` when no `--to`/`--to-topic`/`--to-all` is given and setting `follow_up_of`), and `--exclude <slug>` (sending `excluded_targets`).
  - **c3:** Comprehensive CLI tests in `internal/cli/cli_test.go` cover all subcommands, creation flags, error paths, and backwards compatibility, and `just check-fast` passes.

---

## 3. Verification Commands

Run targeted package tests during implementation and `just check-fast` before landing:

```bash
go test -timeout 60s ./internal/model/... ./internal/index/... ./internal/hub/... ./internal/server/... ./internal/web/... ./internal/cli/...
just check-fast
```

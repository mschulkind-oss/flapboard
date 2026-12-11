---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
depends-on:
  - ./survey-pause-and-lifecycle.md
---

# Survey Pause, Lifecycle Fields, and `/surveys` Paused Tab — Companion Build Plan

**Status:** 2026-12-11. Completed against `9ec5836` (Tasks `sp1-1` through `sp1-4` shipped in `072faa2`, `e2b5bef`, `c58bc69`, and `1a06fd1`).

> **Precedence.** [`survey-pause-and-lifecycle.md`](./survey-pause-and-lifecycle.md) ([§2](./survey-pause-and-lifecycle.md#2-general-paused-status-managed-boards), [§3](./survey-pause-and-lifecycle.md#3-survey-lifecycle-fields--resume--reping-semantics), [§5](./survey-pause-and-lifecycle.md#5-safe-client--server-transitions)) owns all behavioral decisions, invariants, and state transitions. The tree wins on cosmetic fact; this plan is advice and is the first thing to be wrong.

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

**Out of scope for this slice:** `flapboard survey` CLI subcommands (`pause`, `resume`, `publish`, `skip`, `--draft`, `--follow-up`, `--exclude`) in [§4](./survey-pause-and-lifecycle.md#4-survey-cli-sugar-flapboard-survey).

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
```

### Reuse and Traps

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

---

## 3. Verification Commands

Run targeted package tests during implementation and `just check-fast` before landing:

```bash
go test -timeout 60s ./internal/model/... ./internal/index/... ./internal/hub/... ./internal/server/... ./internal/web/...
just check-fast
```

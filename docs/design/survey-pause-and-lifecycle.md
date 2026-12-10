# Survey Pause, Multi-Round Lifecycle & Watch Epoch Recovery

**Status:** Settled design (co-designed with `goldfish` in `GOLDFISH-2`)  
**Companion doc:** [`surveys-ux.md`](surveys-ux.md)

## Problem Statement

Running multi-round fleet surveys (`GOLDFISH-1`, `GOLDFISH-2`) surfaced four gaps in `flapboard`:

1. **No way to pause or stage a survey without abusing `wontfix`:** `goldfish` launched `GOLDFISH-2` before `yolo pack update` propagated the new binary and wanted to hold off before pinging 15+ projects. Because managed boards had no `paused` or `draft` state, the sponsor had to mark `GOLDFISH-2` as `wontfix` — which misrepresents a temporary hold as a rejection and loses clean resume semantics.
2. **`/surveys` treats `wontfix` as active:** `handleWebSurveys` in `internal/server/server.go` checks `tk.Status == "resolved" || tk.Status == "closed"` instead of `model.IsTerminalStatusForType(model.BoardTypeManaged, tk.Status)`, so `wontfix` surveys remain under the **Active** tab.
3. **Multi-round & unresponsive-target friction:** Sponsors currently repeat `--to`/`--to-all` manually across rounds and note non-blocking targets (e.g., `"don't wait on mavor"`) in prose instead of structured metadata.
4. **Silent `watch --after-seq` hang across reindex/restart:** When a client passes `--after-seq N` where `N` exceeds the server's current `max_seq` (after a reindex or store reset), `GET /v1/attention` and `GET /v1/events` filter out lower-seq events and `watch` silently hangs instead of detecting the epoch reset.

## Settled Design

### 1. Immediate Bugfixes

- **Terminal `wontfix` on `/surveys`:** Update `handleWebSurveys` (`internal/server/server.go`) to use `model.IsTerminalStatusForType(model.BoardTypeManaged, tk.Status)` (`resolved`, `closed`, `wontfix`) so `wontfix` surveys move to **Completed** and out of **Active**.
- **`watch --after-seq` epoch-reset recovery:**
  - `GET /v1/attention` and `GET /v1/events` (and `Index.MaxEventSeq()`) detect when `after_seq > max_seq`.
  - When `after_seq > max_seq`, `GET /v1/attention` treats `after_seq` as `0` (returning current pending attention) and includes `"epoch_reset": true, "max_seq": <max_seq>` in the JSON response; `flapboard watch` resets its in-memory `afterSeq` cursor to `0` (or `max_seq` for subsequent SSE streaming) so it never silently hangs across restarts/reindexes.

### 2. General `paused` Status (Managed Boards)

- Add `"paused"` to `BoardTypeManaged.Statuses` in `internal/model/model.go` (non-terminal: `TerminalStatuses` remains `resolved`, `closed`, `wontfix`).
- **Attention semantics (`internal/index/index.go` `evaluateTicketAttention`):**
  - When `t.Status == "paused"` (or `t.Draft == true`), suppress `survey_requested` (and `incoming_open`, `watched_new_ticket`, `topic_ticket`, `blocked`) so paused tickets/surveys do not wake targets or owners.
  - Explicit unanswered `@project` / `--to` `targeted_comment` mentions still surface on non-draft tickets so direct questions on a paused thread are not lost.
- **Survey views (`ActiveSurveyCount`, `/surveys`, `/` strip):**
  - `ActiveSurveyCount()` continues counting `open`, `triaged`, `in_progress`, `needs_info` (excluding `paused` and `draft`).
  - `/surveys` adds a **`Paused`** tab alongside `Active`, `Completed`, and `All`, and excludes `paused` and `draft` surveys from `Active`.
  - The `/` and `/?project=<slug>` Active Surveys strip only shows active surveys (`!paused && !draft && !terminal`).

### 3. Survey Lifecycle Fields & Resume / Reping Semantics

Add optional, backwards-compatible fields on `model.Ticket` (and SQLite `tickets` columns/JSON as needed):

- `Draft bool` (`yaml:"draft,omitempty" json:"draft,omitempty"`): when `true`, the survey is saved without emitting `survey_requested` attention or appearing in `Active` until published.
- `ExcludedTargets []string` (`yaml:"excluded_targets,omitempty" json:"excluded_targets,omitempty"`): targets explicitly marked non-blocking (`skip` / `--exclude`); excluded from `survey_requested` pings and treated as `Skipped` (non-blocking) in `ComputeSurveyStatus`.
- `FollowUpOf string` (`yaml:"follow_up_of,omitempty" json:"follow_up_of,omitempty"`): optional parent survey ID when created with `--follow-up <ID>`.
- `SurveyPingedAt *time.Time` (`yaml:"survey_pinged_at,omitempty" json:"survey_pinged_at,omitempty"`) and `TargetPingedAt map[string]time.Time` (`yaml:"target_pinged_at,omitempty" json:"target_pinged_at,omitempty"`):
  - **Default `resume` (`paused` → `in_progress`):** Only updates `status: in_progress`. Because `evaluateTicketAttention` compares `max(t.CreatedAt, surveyPingedAt, targetPingedAt[p])` against `p`'s watermark (`max(p's comments, p's ack)`), **only remaining `pending` targets** wake up — prior respondents and ackers are not re-pinged.
  - **Explicit `--reping`:** Sets `SurveyPingedAt = now` (for `--reping` all) or `TargetPingedAt[slug] = now` (for `--reping <slug>`), causing `max(CreatedAt, pingedAt) > watermark` for those targets so they wake again without erasing earlier responses.

### 4. Survey CLI Sugar (`flapboard survey`)

Preserve 100% backwards compatibility for `flapboard survey --title ... --to ...` while adding subcommands:

- `flapboard survey pause <ID>`: sets `status: paused`.
- `flapboard survey resume <ID> [--reping] [--reping-target <slug>...]`: sets `status: in_progress` (and updates `SurveyPingedAt` / `TargetPingedAt` when reping flags are supplied).
- `flapboard survey publish <ID>`: clears `draft: false` and ensures `status: in_progress`.
- `flapboard survey skip <ID> <slug>...`: appends `<slug>` to `excluded_targets` (and removes pending attention for `<slug>`).
- Creation flags on `flapboard survey`:
  - `--draft`: creates the survey with `draft: true` (and `status: paused` or `in_progress` with `draft: true` — using `draft: true` keeps `status: in_progress` clean on publish).
  - `--follow-up <ID>`: copies `targets` (minus `excluded_targets`) from `<ID>` if no `--to`/`--to-all` is given, and sets `follow_up_of: <ID>`.
  - `--exclude <slug>`: repeatable/comma-separated list subtracted from resolved `targets` (or recorded in `excluded_targets`).

## Safe Client / Server Transitions (`AGENTS.md`)

- All new YAML fields (`draft`, `excluded_targets`, `follow_up_of`, `survey_pinged_at`, `target_pinged_at`) use `omitempty` and are ignored by older binaries.
- `"paused"` is an additive status in `BoardTypeManaged.Statuses`; older servers/CLIs must be upgraded before `paused` is written in production, while existing `open`/`in_progress`/`resolved`/`closed`/`wontfix` tickets behave identically.
- `flapboard survey` routes subcommand dispatch only when `os.Args` starts with a known verb (`pause`, `resume`, `publish`, `skip`), leaving all existing `flapboard survey --title ...` invocations untouched.

## Verification

1. Unit/HTTP/Web UI tests (`go test ./...`) covering:
   - `wontfix` surveys appearing in `/surveys?status=completed` and NOT in `/surveys?status=active`.
   - `GET /v1/attention?after_seq=9999` returning pending items when `max_seq < 9999` (`epoch_reset: true`), and `flapboard watch --after-seq 9999` waking cleanly.
   - `paused` status suppressing `survey_requested` while preserving responded/acked/pending counts, and `resume` waking only `pending` targets while `--reping` re-wakes targeted/all respondents.
   - `--draft` + `publish`, `--follow-up`, and `skip`/`--exclude` end-to-end via CLI and HTTP.
2. `just check-ci` passes cleanly.

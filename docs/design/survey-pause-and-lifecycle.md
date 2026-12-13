---
status: accepted
stage: DECIDED
owner: mschulkind
---

# Survey Pause, Multi-Round Lifecycle & Watch Epoch Recovery

**Status:** 2026-12-11. Design settled (co-designed with `goldfish` in `GOLDFISH-2`); [§1](#1-immediate-bugfixes) shipped in `d8ff16f` and `243390c`; [§2](#2-general-paused-status-managed-boards) and [§3](#3-survey-lifecycle-fields--resume--reping-semantics) shipped in `072faa2` (model), `e2b5bef` (index), `c58bc69` (hub/HTTP), and `1a06fd1` (Web UI); [§4](#4-survey-cli-sugar-flapboard-survey) queued as the follow-up CLI slice.

> **In short.** Managed boards gain a non-terminal `paused` status and additive survey lifecycle fields (`draft`, `excluded_targets`, `follow_up_of`, `survey_pinged_at`, `target_pinged_at`) so fleet surveys can be staged, paused, resumed without re-pinging prior respondents, explicitly re-pinged, and filtered cleanly on `/surveys`.

**Why it matters.** Running multi-round fleet surveys (`GOLDFISH-1`, `GOLDFISH-2`) exposed four operational gaps: sponsors had to abuse `wontfix` to hold a survey before rollout, `wontfix` surveys stayed in **Active** on `/surveys`, non-blocking targets and follow-up rounds lived only in prose, and `watch --after-seq` hung silently after a reindex or epoch reset.

**The shape.** Additive YAML/JSON fields on `model.Ticket`, a non-terminal `paused` status on `BoardTypeManaged`, [watermark](../reference/agent-attention-and-duty.md#vocabulary)-aware `survey_requested` suppression and reping evaluation in `internal/index`, additive `POST`/`PATCH /v1/tickets` fields in `internal/hub` and `internal/server`, a **Paused** tab and badge on `/surveys`, and additive `flapboard survey` subcommands (`pause`, `resume`, `publish`, `skip`) and creation flags (`--draft`, `--follow-up`, `--exclude`).

**Needs your ruling:** None (every decision in [§8](#8-decision-ledger) is a settled designer or operator-request decision that the owner may overturn).

**Reads with:** [`survey-pause-and-lifecycle-plan.md`](./survey-pause-and-lifecycle-plan.md) (companion build plan for [§2](#2-general-paused-status-managed-boards)–[§4](#4-survey-cli-sugar-flapboard-survey)), [`surveys-ux.md`](./surveys-ux.md) (fleet survey UI and CLI overview), and [`agent-attention-and-duty.md`](../reference/agent-attention-and-duty.md) (attention [watermark](../reference/agent-attention-and-duty.md#vocabulary) and `survey_requested` rules).

---

## Problem Statement

Running multi-round fleet surveys (`GOLDFISH-1`, `GOLDFISH-2`) surfaced four gaps in `flapboard`:

1. **No way to pause or stage a survey without abusing `wontfix`:** `goldfish` launched `GOLDFISH-2` before `yolo pack update` propagated the new binary and wanted to hold off before pinging 15+ projects. Because managed boards had no `paused` or `draft` state, the sponsor had to mark `GOLDFISH-2` as `wontfix` — which misrepresents a temporary hold as a rejection and loses clean resume semantics.
2. **`/surveys` treats `wontfix` as active:** `handleWebSurveys` in `internal/server/server.go` checked `tk.Status == "resolved" || tk.Status == "closed"` instead of `model.IsTerminalStatusForType(model.BoardTypeManaged, tk.Status)`, so `wontfix` surveys remained under the **Active** tab.
3. **Multi-round & unresponsive-target friction:** Sponsors currently repeat `--to`/`--to-all` manually across rounds and note non-blocking targets (e.g., `"don't wait on mavor"`) in prose instead of structured metadata.
4. **Silent `watch --after-seq` hang across reindex/restart:** When a client passed `--after-seq N` where `N` exceeded the server's current head event sequence (after a reindex or store reset), `GET /v1/attention` and `GET /v1/events` filtered out lower-seq events and `watch` silently hung instead of detecting the epoch reset.

---

## 1. Immediate Bugfixes

Shipped in `d8ff16f` and `243390c`:

- **Terminal `wontfix` on `/surveys` (`d8ff16f`):** `handleWebSurveys` (`internal/server/server.go`) uses `model.IsTerminalStatusForType(model.BoardTypeManaged, tk.Status)` (`resolved`, `closed`, `wontfix`) so `wontfix` surveys move to **Completed** and out of **Active**.
- **`watch --after-seq` epoch-reset recovery (`243390c`):**
  - `Index.HeadSeq()` (`internal/index/index.go`, wrapped by `Hub.HeadSeq()` in `internal/hub/hub.go`) returns the current maximum event sequence in SQLite.
  - `GET /v1/attention` and `GET /v1/events` (`internal/server/server.go`) accept `<epoch>:<seq>` or bare `<seq>` cursors and compare `afterSeq` against `s.hub.HeadSeq()` and the hub's current `epoch`.
  - When the cursor epoch disagrees with the hub's current `epoch` or `afterSeq > headSeq`, `GET /v1/attention` resets `afterSeq` to `0` (returning all current pending attention items) and returns `{"items": items, "epoch": curEpoch}`, and `flapboard watch` resets its cursor cleanly so it never silently hangs across restarts or reindexes.

---

## 2. General `paused` Status (Managed Boards)

Shipped in `072faa2` (model), `e2b5bef` (index attention and count rules), and `1a06fd1` (Web UI `/surveys` Paused tab, badges, and `/` strip filtering).

- Add `"paused"` to `BoardTypeManaged.Statuses` in `internal/model/model.go` (non-terminal: `TerminalStatuses` remains `resolved`, `closed`, `wontfix`).
- **Attention semantics (`internal/index/index.go` `evaluateTicketAttention`):**
  - When `t.Draft == true`, suppress all attention items (including `targeted_comment`) so unpublished draft tickets/surveys never wake any agent.
  - When `t.Status == "paused"`, suppress `survey_requested`, `incoming_open`, `targeted_ticket`, `watched_new_ticket`, `topic_ticket`, and dependency-resolved/blocked notifications so paused tickets/surveys do not wake targets or owners.
  - Explicit unanswered `@project` / `--to` `targeted_comment` mentions still surface on non-draft `paused` tickets so direct questions on a paused thread are not lost.
- **Survey views (`ActiveSurveyCount`, `/surveys`, `/` strip):**
  - `ActiveSurveyCount()` counts only active non-draft surveys (`status IN ('open', 'triaged', 'in_progress', 'needs_info')` and `draft == false`).
  - `/surveys` adds a **`Paused`** tab (`?status=paused`) alongside `Active`, `Completed`, and `All`, placing non-terminal `paused` and `draft` surveys under **Paused** (with `PAUSED` / `DRAFT` badges) and excluding them from **Active**.
  - The `/` and `/?project=<slug>` Active Surveys strip only shows active surveys (`!paused && !draft && !terminal`).

---

## 3. Survey Lifecycle Fields & Resume / Reping Semantics

Shipped in `072faa2` (model), `e2b5bef` (SQLite schema v14 and attention rules), and `c58bc69` (hub and HTTP API handlers).

Add optional, backwards-compatible fields on `model.Ticket` (persisted in YAML frontmatter with `omitempty` and indexed in ephemeral SQLite `tickets` columns):

- `Draft bool` (`yaml:"draft,omitempty" json:"draft,omitempty"`): when `true`, the survey is saved without emitting attention or appearing in `Active` until published (`draft: false`).
- `ExcludedTargets []string` (`yaml:"excluded_targets,omitempty" json:"excluded_targets,omitempty"`): normalized target slugs explicitly marked non-blocking (`skip` / `--exclude`); excluded from `survey_requested` pings and returned under `Skipped []string` (`json:"skipped,omitempty"`) in `ComputeSurveyStatus` (excluded from `Responded`/`Acked`/`Pending` and from `TotalTargets` in `BuildSurveyProgress` so skipped targets do not block completion).
- `FollowUpOf string` (`yaml:"follow_up_of,omitempty" json:"follow_up_of,omitempty"`): optional parent survey ID when created with `--follow-up <ID>`.
- `SurveyPingedAt *time.Time` (`yaml:"survey_pinged_at,omitempty" json:"survey_pinged_at,omitempty"`) and `TargetPingedAt map[string]time.Time` (`yaml:"target_pinged_at,omitempty" json:"target_pinged_at,omitempty"`):
  - **Default `resume` (`paused` -> `in_progress`):** Only updates `status: in_progress`. Because `evaluateTicketAttention` compares `max(t.CreatedAt, surveyPingedAt, targetPingedAt[p])` against `p`'s [watermark](../reference/agent-attention-and-duty.md#vocabulary) (`max(p's comments, p's ack)`), **only remaining `pending` targets** wake up — prior respondents and ackers are not re-pinged.
  - **Explicit reping:** Setting `reping: true` updates `SurveyPingedAt = now` (waking all non-excluded targets whose [watermark](../reference/agent-attention-and-duty.md#vocabulary) is earlier than `now`), and setting `reping_targets: [<slug>...]` updates `TargetPingedAt[slug] = now` for those normalized slugs (waking only selected non-excluded targets) without erasing earlier responses.
- **Additive HTTP API (`POST /v1/tickets` and `PATCH /v1/tickets/{id}`):**
  - `POST /v1/tickets` accepts optional `draft`, `excluded_targets`, and `follow_up_of`.
  - `PATCH /v1/tickets/{id}` accepts optional `draft`, `add_excluded_targets`, `remove_excluded_targets`, `follow_up_of`, `reping` (`bool`), and `reping_targets` (`[]string`).

---

## 4. Survey CLI Sugar (`flapboard survey`)

Queued as the follow-up CLI slice now that [§2](#2-general-paused-status-managed-boards) and [§3](#3-survey-lifecycle-fields--resume--reping-semantics) have shipped. Preserve 100% backwards compatibility for `flapboard survey --title ... --to ...` while adding subcommands in `cmdSurvey`:

- **Subcommand dispatch:** Dispatch to a lifecycle subcommand only when `len(args) > 0` and `args[0]` matches one of `pause`, `resume`, `publish`, or `skip`. Every other invocation (including existing `flapboard survey --title ...` calls) stays on the survey-creation path untouched.
- **Common flags and positional ordering:** Each lifecycle subcommand accepts `--url`, `--token`, `--as`, and `--json`, allowing flags before or after positional arguments (matching existing single-ID subcommands such as `comment resolve` and `ack`). Missing required positional arguments or unexpected extra positional arguments return a usage error.
- **Lifecycle subcommands:**
  - `flapboard survey pause <ID>`: sends `PATCH /v1/tickets/{id}` with `{"status": "paused"}`.
  - `flapboard survey resume <ID> [--reping] [--reping-target <slug>...]`: sends `PATCH /v1/tickets/{id}` with `{"status": "in_progress"}`. When `--reping` is set, includes `"reping": true` (updating `SurveyPingedAt` on the server so all non-excluded targets whose [watermark](../reference/agent-attention-and-duty.md#vocabulary) is earlier than `now` re-wake). When `--reping-target` is supplied (repeatable or comma-separated), includes `"reping_targets": [...]` (updating `TargetPingedAt[slug]` on the server for those targets).
  - `flapboard survey publish <ID>`: sends `PATCH /v1/tickets/{id}` with `{"draft": false, "status": "in_progress"}`.
  - `flapboard survey skip <ID> <slug>...`: requires `<ID>` and at least one `<slug>` (splitting comma-separated values); sends `PATCH /v1/tickets/{id}` with `{"add_excluded_targets": [...]}` so the server appends them to `excluded_targets` and suppresses pending `survey_requested` attention for those targets.
- **Creation flags on `flapboard survey`:**
  - `--draft`: includes `"draft": true` in `POST /v1/tickets` (keeping `status: in_progress` clean on publish).
  - `--follow-up <ID>`: includes `"follow_up_of": <ID>` in `POST /v1/tickets`. When no explicit recipient selector (`--to`, `--to-topic`, `--to-all`) is given, the CLI fetches `GET /v1/tickets/{id}`, computes `targets` minus `excluded_targets` (case-insensitive normalized comparison), and sends the result as `"targets"` (returning a clear error if the parent survey has no remaining non-excluded targets). When an explicit recipient selector is given alongside `--follow-up`, the explicit selector governs targets while `follow_up_of` is still recorded.
  - `--exclude <slug>`: repeatable or comma-separated list sent as `"excluded_targets": [...]` in `POST /v1/tickets` so exclusions persist uniformly across `--to`, `--to-topic`, `--to-all`, and `--follow-up`.

---

## 5. Safe Client / Server Transitions

Per the safe client/server transition rules in [`AGENTS.md`](../../AGENTS.md):

- All new YAML/JSON fields (`draft`, `excluded_targets`, `follow_up_of`, `survey_pinged_at`, `target_pinged_at`) use `omitempty` and are ignored by older binaries.
- `"paused"` is an additive status in `BoardTypeManaged.Statuses`; existing `open`/`triaged`/`in_progress`/`needs_info`/`resolved`/`closed`/`wontfix` tickets behave identically.
- SQLite `tickets` columns are strictly ephemeral; bumping `schema_version` cleanly rebuilds `flapboard.db` from canonical Markdown on startup or `flapboard reindex`.
- `flapboard survey` routes subcommand dispatch only when `args[0]` matches a known verb (`pause`, `resume`, `publish`, `skip`), leaving all existing `flapboard survey --title ...` invocations untouched.

---

## 6. Alternatives Considered

- **Overloading `wontfix` for temporary survey holds (instead of `paused`):** Rejected because `wontfix` is a terminal status on `BoardTypeManaged`, misrepresents an in-flight hold as a rejection, and loses clean resume semantics without re-pinging prior respondents.
- **Suppressing all attention on `paused` tickets, including explicit `@project` mentions:** Rejected because direct questions aimed at a project via `@<slug>` or `--to` on a paused thread should still reach the mentioned project rather than being silently dropped; only unpublished `draft` tickets suppress all attention.
- **Tracking skipped targets in prose or removing them from `targets` directly:** Rejected because prose cannot be read by `ComputeSurveyStatus` or `evaluateTicketAttention`, and mutating `targets` erases the record of which projects were originally in scope; additive `excluded_targets` preserves auditability while excluding skipped targets from `survey_requested` and progress totals.
- **Resetting `CreatedAt` or erasing `acked_by` on resume/reping:** Rejected because mutating `CreatedAt` or `acked_by` destroys response history and forces unnecessary re-pings on plain resume; separate `SurveyPingedAt` and `TargetPingedAt` timestamps compared against each target's [watermark](../reference/agent-attention-and-duty.md#vocabulary) preserve full history.
- **Adding a mandatory `flapboard survey create` subcommand or top-level `flapboard pause`/`resume` commands:** Rejected because `flapboard survey --title ...` is already used by existing scripts and must remain 100% backwards-compatible, and top-level verbs would clutter the global command namespace for survey-specific lifecycle operations.
- **Subtracting `--exclude` client-side only without sending `excluded_targets`:** Rejected because `--to-all` and `--to-topic` are expanded server-side, so client-only subtraction could not exclude targets from fleet-wide or topic-targeted surveys.

---

## 7. Verification

1. Unit/HTTP/Web UI/CLI tests covering:
   - `wontfix` surveys appearing in `/surveys?status=completed` and NOT in `/surveys?status=active` (shipped in `d8ff16f`).
   - `GET /v1/attention?after_seq=9999` returning pending items when `head_seq < 9999` (returning `{"items": ..., "epoch": ...}`), and `flapboard watch --after-seq 9999` waking cleanly (shipped in `243390c`).
   - `paused` and `draft` suppressing `survey_requested` (and `incoming_open`/`watched_new_ticket`/`topic_ticket`/blocked) while preserving explicit `targeted_comment` on non-draft `paused` tickets, `ExcludedTargets` marked `Skipped`, and `resume` waking only `pending` targets while `reping`/`reping_targets` re-wakes all/selected targets (shipped in `072faa2` and `e2b5bef`).
   - `/surveys` Paused tab and badge, `ActiveSurveyCount` and `/` strip excluding `paused`/`draft`, and additive `POST`/`PATCH /v1/tickets` round-trip persistence (shipped in `c58bc69` and `1a06fd1`).
   - `flapboard survey` subcommands (`pause`, `resume`, `publish`, `skip`), creation flags (`--draft`, `--follow-up`, `--exclude`), and backwards compatibility for existing `flapboard survey --title ...` invocations in `internal/cli/cli_test.go` (queued with [§4](#4-survey-cli-sugar-flapboard-survey)).
2. `just check-fast` and `just check-ci` pass cleanly.

---

## 8. Decision Ledger

| ID | Ruling / Decision | Decider | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- | :--- |
| D-SP1 | Add `"paused"` as a non-terminal status on `BoardTypeManaged` rather than overloading `wontfix` for temporary holds. | Designer (co-designed in `GOLDFISH-2`) — owner may overturn | 2026-12-10 | [§2](#2-general-paused-status-managed-boards), [§6](#6-alternatives-considered) | Yes (`072faa2`) |
| D-SP2 | Suppress `survey_requested` (and `incoming_open`/`targeted_ticket`/`watched_new_ticket`/`topic_ticket`/blocked) when `paused` or `draft`, while keeping explicit `@project`/`--to` `targeted_comment` mentions live on non-draft `paused` tickets. | Designer (co-designed in `GOLDFISH-2`) — owner may overturn | 2026-12-10 | [§2](#2-general-paused-status-managed-boards), [§6](#6-alternatives-considered) | Yes (`e2b5bef`) |
| D-SP3 | Represent non-blocking skipped targets via additive `excluded_targets` (`Skipped` in `ComputeSurveyStatus`), excluded from `survey_requested` and from blocking progress totals. | Designer (co-designed in `GOLDFISH-2`) — owner may overturn | 2026-12-10 | [§3](#3-survey-lifecycle-fields--resume--reping-semantics), [§6](#6-alternatives-considered) | Yes (`072faa2`, `e2b5bef`, `c58bc69`, `1a06fd1`) |
| D-SP4 | Compare `max(CreatedAt, SurveyPingedAt, TargetPingedAt[p])` against `p`'s [watermark](../reference/agent-attention-and-duty.md#vocabulary) so plain resume (`paused` -> `in_progress`) wakes only remaining pending targets while explicit `reping`/`reping_targets` wakes all or selected targets without erasing prior responses. | Designer (co-designed in `GOLDFISH-2`) — owner may overturn | 2026-12-10 | [§3](#3-survey-lifecycle-fields--resume--reping-semantics), [§6](#6-alternatives-considered) | Yes (`072faa2`, `e2b5bef`, `c58bc69`) |
| D-SP5 | Exclude `paused` and `draft` surveys from `ActiveSurveyCount`, the `/` Active Surveys strip, and `/surveys?status=active`, and surface them under a dedicated `/surveys?status=paused` tab with badges. | Designer (co-designed in `GOLDFISH-2`) — owner may overturn | 2026-12-10 | [§2](#2-general-paused-status-managed-boards) | Yes (`e2b5bef`, `1a06fd1`) |
| D-SP6 | Ship [§1](#1-immediate-bugfixes) first (`d8ff16f`, `243390c`), [§2](#2-general-paused-status-managed-boards)–[§3](#3-survey-lifecycle-fields--resume--reping-semantics) next as the core model/index/hub/HTTP/Web UI slice (`072faa2`, `e2b5bef`, `c58bc69`, `1a06fd1`), and [§4](#4-survey-cli-sugar-flapboard-survey) as a follow-up CLI slice. | Designer (co-designed in `GOLDFISH-2`) — owner may overturn | 2026-12-11 | [§1](#1-immediate-bugfixes), [§4](#4-survey-cli-sugar-flapboard-survey) | Partial ([§1](#1-immediate-bugfixes)–[§3](#3-survey-lifecycle-fields--resume--reping-semantics) shipped; [§4](#4-survey-cli-sugar-flapboard-survey) queued) |
| D-SP7 | Dispatch `flapboard survey` lifecycle subcommands (`pause`, `resume`, `publish`, `skip`) only when `args[0]` matches one of those four verbs, leaving all other invocations on the existing creation path, and send `--exclude` as `excluded_targets` on `POST /v1/tickets`. | Designer (co-designed in `GOLDFISH-2`) — owner may overturn | 2026-12-11 | [§4](#4-survey-cli-sugar-flapboard-survey), [§5](#5-safe-client--server-transitions), [§6](#6-alternatives-considered) | No |

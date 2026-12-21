---
status: accepted
stage: CURRENT
verified: 2026-12-13
verified_commit: c5eddaf
covers:
  - internal/model/model.go
  - internal/store/store.go
  - internal/index/index.go
  - internal/hub/hub.go
  - internal/server/
  - internal/cli/
tags:
  - attention
  - watch
  - ack
  - mentions
---

# Agent Attention Queue, Mentions, and Project Duty

This document describes Flapboard's shipped project-duty attention queue, `@mention` and `--to` routing, acknowledgment (`ack`) lifecycle, and broadcast-thread wake suppression as implemented at `c5eddaf`.

## Vocabulary

- **Actor:** The caller identity recorded on events and comments (for example, `project:<slug>/agent` or `human:matt`). `CanonicalProject` in `internal/model` normalizes `project:<slug>` or `project:<slug>/<role>` to lowercase `<slug>` and returns `""` for non-project actors.
- **Owning project:** The `ticket.project` where the ticket lives and whose agent owns triage and resolution.
- **Participating project:** A project involved in a ticket either as a watcher (automatically added on filing or commenting, or explicitly via `--watch`) or via an `@<slug>` mention.
- **Attention item:** An open or unresolved ticket where a project's agent has an unread update or unanswered question requiring action, surfaced by `flapboard attention` and `GET /v1/attention`.
- **Acknowledgment (`ack`):** A per-project marker (`ticket.acked_by[<project>]`) recording that the project's agent has reviewed the ticket through `ticket.updated_at`.
- **Duty set (`--for <project>`):** The project slug(s) passed to `flapboard watch --for` or `flapboard attention --for` representing the project(s) an agent is responsible for.

## How Attention Is Computed

Attention items are computed by `Index.ListAttention` in `internal/index` (called by `Hub.ListAttention` in `internal/hub`). A ticket appears in a project's attention queue when all of the following hold:

1. **Active status:** `ticket.status` is not `resolved`, `closed`, or `wontfix` (unless `--all` / `includeResolved=true` is requested).
2. **Relevant to the duty project:** The project is `ticket.project`, appears in `ticket.watchers` (canonicalized via `CanonicalProject`), or matches a target/mention.
3. **Not quarantined:** Gate 1 quarantined external tickets (`lifecycle_state == "quarantined"`) are excluded until admitted.
4. **Unacked or updated since last ack:** Either `ticket.acked_by[<project>]` is absent, or `ticket.updated_at` is newer than the recorded ack timestamp (and the latest update was not authored solely by `<project>` itself).

### Revision-bound evaluation

When a project has acted with a revision token (see `flapboard show` below), the evaluator uses that project's `seen_comments` entry in `ticket.md` (a comment number, stored per project):

- **Number-based unseen comments:** While `seen_comments[<project>]` is set, another actor's comment is unseen when its comment number is above that value, even if its `created_at` equals the watermark. Rules 1 and 4 use this test, so a reply written in the same second as the reader's read stays visible.
- **`seen_through` watermark input:** A comment that carries `seen_through` (written by a revision-bound reply when the ticket changed since the read) contributes that time to the watermark in place of its own `created_at` and any `comment.created` event time. This applies in both `evaluateTicketAttention` and `attentionWatermarkFor` (blocker-aware attention). It is used only while the project has a `seen_comments` entry.
- **Restored timestamp evaluation:** When `seen_comments` is cleared (a revision-less `ack` or comment by the project deletes the entry), the evaluator ignores `seen_through` and applies the timestamp rules above unchanged.

On broadcast surveys and multi-watcher threads (`len(watcherProjs) >= 4` or unwatched non-owning threads), `Index.ListAttention` suppresses unprompted attention entries for non-owning projects unless the project was explicitly targeted (`--to` or `parent_author`).

## Mention Extraction and Auto-Watch

- `ExtractProjectMentions` in `internal/model` scans ticket bodies and comment bodies for `@<slug>` tokens (ignoring email addresses such as `user@example.com`) and returns deduplicated lowercase slugs.
- When `Hub.AddComment` or `Hub.CreateTicket` runs, recognized `@<slug>` mentions and explicit `--to` targets are notified, and non-broadcast participants are added to `ticket.watchers`.
- On broadcast threads (for example, survey tickets with multiple `targets`), `Hub.AddComment` does not auto-add peer projects to `watchers` when they reply only to report their own status, preventing $O(N^2)$ cross-wake storms across unrelated peers.

## Watch Event Filtering (`watch --for`)

`EventFilter.Matches` in `internal/index` filters live SSE and replay events for `flapboard watch --for <project>`:

- **Gate 1 quarantine suppression:** Events with `lifecycle_state == "quarantined"` never wake `watch --for`.
- **Self-suppression:** Events whose `actor` canonicalizes to a project in `ForProjects` are suppressed unless `IncludeSelf` is set.
- **No-op metadata suppression:** `ticket.acked` and `ticket.watchers_changed` events do not wake `watch --for` unless explicitly requested in `Types`.
- **Branch change suppression:** `branch.updated` events (posted by `POST /v1/branch-events` or `flapboard branch-event`, and carrying no ticket) reach only filters whose `Types` name `branch.updated`. Default `watch --for` never sees them. Rolling a hub back needs the purge step in [the branch-change reference](./branch-change-watch-events.md#rolling-the-hub-back).
- **Release and tag suppression:** `tag.created` and `release.published` events (posted by `POST /v1/release-events` or `flapboard release-event`, and carrying no ticket) reach only filters whose `Types` name that exact type. `watch --project <slug> --type release.published` receives that project's releases; naming `tag.created` does not admit `release.published` or `branch.updated`. Default `watch --for` never sees them. Rolling a hub back needs the same purge step as branch events, in [the branch-change reference](./branch-change-watch-events.md#rolling-the-hub-back), because the older filter would otherwise replay retained release and tag rows.
- **Targeted comment routing:** On `comment.created`, if `to` targets are set, only the ticket's owning project, matching `to` targets, or the `parent_author`'s project are woken. On multi-watcher broadcast threads (`distinctWatcherProjects(ev.Watchers) >= 4` or explicit `Targets`), non-owning watchers are woken only when targeted via `to` or `parent_author`.

## Acknowledgment Lifecycle

- `flapboard ack <id>` (backed by `POST /v1/tickets/{id}/ack`, `Hub.AckTicket`, and `MarkdownStore.AckTicket`) writes the current RFC3339 timestamp into `ticket.acked_by[<project>]` on disk before updating SQLite and publishing `ticket.acked`.
- `flapboard ack <id> --revision <token>` (backed by `POST /v1/tickets/{id}/ack-revision`) acknowledges only what the reader saw. The token comes from the `flapboard show` read. The hub classifies it under its store lock as *unchanged* (its `updated_at` and comment number match the ticket's) or *changed since read*, and a token naming another ticket, a comment number above the ticket's, a malformed value, or a `read_at` later than the hub's clock is refused with `400 invalid_revision` and nothing is written. An accepted acknowledgment records `acked_by[<project>]` as the token's `read_at` (keeping a later existing value), or as the ticket's `updated_at` when that is later, and sets `seen_comments[<project>]` to the token's comment number. A lower number replaces a higher stored one. The response reports `changed_since_read`. Replies from other projects after the read stay in the queue.
- The `read_at` is recorded when the reader read the ticket, so an item resolved before that read (such as a blocker) does not reappear. Its clock is the hub's clock at read time; a clock set back before `read_at` makes a repeat with the same token `400 invalid_revision`, and the first acknowledgment stands.
- Revision-less `ack` (and a revision-less comment by the project) deletes the project's `seen_comments` entry, which restores timestamp evaluation.
- Any subsequent non-self update (`comment.created`, `ticket.updated`, status/priority change) advances `ticket.updated_at` past the stored ack timestamp, returning the ticket to the project's attention queue. A revision-bound reply by the project stores the token as the comment's `revision`, and a later status update by the project leaves its `seen_comments` entry in place.

## API and CLI Surface

- `flapboard attention [--for <project>] [--all] [--json]`: Lists pending attention items (`GET /v1/attention`).
- `flapboard show <id>`: Prints a `Revision:` line (the `revision` key in `--json`). The token has the form `<ticket ID>~<updated_at>~c<highest comment number>~<read_at>`. Clients treat it as opaque. Pass it to `ack --revision` or `comment --revision`.
- `flapboard ack <id> --revision <token> [--as project:<slug>/agent]`: Acknowledges a ticket against the revision the caller read (`POST /v1/tickets/{id}/ack-revision`; see the lifecycle above). It accepts a single ID only. An older hub reports a 404 as client/server version skew and writes nothing.
- `flapboard ack <id> [--as project:<slug>/agent]`: Acknowledges a ticket for the caller's project (`POST /v1/tickets/{id}/ack`).
- `flapboard watch --for <project> [--topic <topic>] [--once] [--skip-pending] [--json] [--actionable] [--compact]`: Streams matching project-duty events (`GET /v1/events/stream`); when no explicit scope is provided, `--for` is inferred from a project-scoped `FLAPBOARD_ACTOR` (see [`client-doctor-and-watch-actor-scope.md`](./client-doctor-and-watch-actor-scope.md)). `--actionable` is additive and drops passive bookkeeping only (`ticket.acked` and `open -> in_progress` status changes); explicit reping wakes, tickets, comments, mentions, attention items, and terminal/needs_info transitions still arrive. `--compact` prints one line per event such as `TILLR-12 · comment c1 by human:matt (seq 17)` (the default text line and `--json` are unchanged; `--json` wins when both are set, and compact lines omit the epoch, so re-arm `--once` through `--cursor-file` when using it). Add `--cursor-file <path>` to persist progress atomically as JSON (`epoch`, `seq`, and emitted seq-0 pending items as `<ticket_id>:<reason>`); a later run resumes from it unless `--since` or `--after-seq` is given, suppresses already-delivered seq-0 items, and resets the cursor (re-delivering seq-0 items once) when the hub epoch rotates.
- `flapboard comment <id> --to <slug> ...`: Narrows comment wake targets to specific project(s) while still recording the comment on the ticket.
- `flapboard comment <id> --revision <token> [--response <outcome> --respondent <name>]`: Records a reply (or a request response) bound to the revision token from the `flapboard show` read the caller acted on. It posts to `POST /v1/tickets/{id}/comment-revision`, or to `POST /v1/tickets/{id}/response-revision` with `--response`. Both routes reject a token that names another ticket and do not fall back to `/comments` or `/responses` (an older hub's plain 404 is reported as version skew and nothing is written). The reply stores its token and marks the project's seen comment number, so an intervening reply from another project stays in that project's queue. A reused `Idempotency-Key` replays only a retry with the same token, and any other reuse returns `409 idempotency_conflict`.
- `flapboard inbox` *(intentionally not a command or alias)*: Exits `2` on `stderr` without dumping full usage help and directs callers to `flapboard attention --for <slug>` (pending attention) vs `flapboard list --project inbox` (untargeted holding queue); see [`cli-discovery.md`](./happy-path-onboarding-and-goldfish/cli-discovery.md#aliases-and-targeted-unknown-command-hints).

## Current Values

| Setting / Constant | Value | Where |
| :--- | :--- | :--- |
| Broadcast distinct-watcher threshold | `>= 4` distinct watcher projects | `EventFilter.Matches`, `Index.ListAttention` (`internal/index`) |
| Suppressed passive event types | `ticket.acked`, `ticket.watchers_changed` | `EventFilter.Matches` (`internal/index`) |
| Branch events suppressed unless typed | `branch.updated` | `EventFilter.Matches` (`internal/index`) |
| Release and tag events suppressed unless typed | `tag.created`, `release.published` | `EventFilter.Matches` (`internal/index`) |
| Quarantined lifecycle state | `"quarantined"` | `model.LifecycleQuarantined` (`internal/model`) |

## Settled Design Decisions

| ID | Decision | Settled |
| :--- | :--- | :--- |
| <a id="OQ-1"></a>[OQ-1](#OQ-1) | Unified `flapboard attention` / `GET /v1/attention` project-duty queue with per-project `acked_by` timestamps | 2026-12-10 |
| <a id="OQ-2"></a>[OQ-2](#OQ-2) | `watch --for` filters by ownership, explicit `watchers`, `@mention` / `--to`, and suppresses self-authored and passive ack/watcher events | 2026-12-10 |
| <a id="OQ-3"></a>[OQ-3](#OQ-3) | Explicit `flapboard ack` records `acked_by[<project>]` in `ticket.md` frontmatter and clears on newer `updated_at` | 2026-12-10 |

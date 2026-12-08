---
title: Agent Duty, Project-Scoped Watch, and Persistent Unanswered Attention
status: accepted
---

# Agent Duty, Project-Scoped Watch, and Persistent Unanswered Attention

**Stage:** `ACCEPTED` · **Needs your ruling:** none (all decisions settled in the Decision Ledger below).

## Problem

In a multi-repo, multi-agent ecosystem, conversations stall silently across board boundaries:

1. **Missed replies across relaunches and compactions:** Agent A (acting for `forms-auto-qa`) files a ticket or joins a design discussion on `tillr`. Agent B (`tillr`) replies asking a clarifying question or sets `status: needs_info`. If Agent A was mid-compaction, relaunched, or between `watch --once` invocations, the live SSE event fires into the void. When Agent A reconnects later, `flapboard watch` only listens for *future* events — Agent A never learns its ticket needs an answer unless someone manually hunts across other boards.
2. **Fragmented multi-project watch setup:** An agent responsible for multiple tools (e.g., `forms-auto-qa`, `forms-rivet`, `fathom`) currently has to assemble `--project`, `--watcher`, and `--exclude-actor` flags by hand, and `--project` only watches one project unless repeated.
3. **Ambiguous turn-taking and capacity:** An agent holding multiple roles may comment on a shared thread, and a commenter may ask a question aimed at one specific participating project. Without project-keyed attention state and explicit capacity on writes, the hub cannot tell *whose court the ball is in* or *when that project has answered*.

## Goals & Non-Goals

### Goals
- **Never drop a reply:** Every unanswered incoming ticket, `needs_info` prompt, or cross-project reply aimed at a project persists in a project-keyed **Attention Queue** until answered, resolved, or explicitly acknowledged.
- **One-flag duty declaration on watch:** An agent declares the set of projects it is currently responsible for (its **duty set**), and receives both persistent catch-up *and* live SSE updates across all of them (incoming + cross-project participated threads), with automatic self-echo suppression.
- **Explicit capacity on every write:** Every file, comment, update, and ack continues to require `--as project:<slug>/<role>` so the hub always knows *in what capacity* a multi-role agent is speaking.
- **100% canonical Markdown truth:** All durable attention inputs (`watchers`, comment `to`, `acked_by`) live in canonical YAML frontmatter so `flapboard reindex` rebuilds the Attention Queue identically with zero data loss.

### Non-Goals
- Replacing `--project` / `--ticket` / `--watcher` low-level filters for ad-hoc scripts and debugging.
- Building a separate chat or direct-message protocol outside tickets and branching comment threads.
- Tracking per-session ephemeral read cursors in SQLite alone (SQLite stays strictly ephemeral).

---

## Architecture

### 1. Canonical Project Capacity (`projectSlug`)

Every write already carries an actor string via `--as` (or `FLAPBOARD_ACTOR`), conventionally `project:<slug>/agent` (or `project:<slug>/<role>`).

- Define a pure helper `CanonicalProject(actor string) string`:
  - If `actor` has prefix `project:` (case-insensitive), extract the lowercase `<slug>` segment between `project:` and the first `/` (or end of string).
  - Examples: `project:forms-auto-qa/agent` → `forms-auto-qa`, `project:tillr/reviewer` → `tillr`.
  - Non-`project:` actors (e.g. `human:matt`) return `""` for project slug and are matched by full actor string.
- **Rule:** Every write (`file`, `comment`, `update`, `ack`) MUST declare its capacity via `--as`. When an agent owns five tools, commenting with `--as project:fathom/agent` records that `fathom` spoke (clearing `fathom`'s attention on that ticket and auto-watching `fathom` on the ticket, without touching `forms-rivet`).

### 2. Project-Keyed Participation & Auto-Watch

When any actor with canonical project `P` files a ticket or posts a comment (unless `--no-watch` is passed):
- `project:P` (normalized project-level watcher) is automatically added to the ticket's `watchers` list in canonical Markdown frontmatter.
- Existing actor-level watchers (`project:P/agent`) continue to match `P` via `CanonicalProject(w) == P`, so existing tickets work immediately with zero migration.

### 3. Comment Targeting (`--to` and Inline `@<project>` Mentions)

Add an optional repeatable `to` field on `model.Comment` (`yaml:"to,omitempty" json:"to,omitempty"`):
- **A project is synonymous with the agent responsible for it:** agents can tag any adopted project either via `--to <project>` or inline `@<project>` in the comment body:
  - `flapboard comment TILLR-14 --body "Hey @forms-auto-qa, can we drop the legacy flag?" --as project:tillr/agent`
  - `flapboard comment TILLR-14 --to forms-auto-qa --body "Can we drop the legacy flag?" --as project:tillr/agent`
- Inline `@<slug>` tokens that match an adopted project on the hub are automatically merged into `comment.to` (email addresses like `user@example.com` and unknown `@tokens` are ignored).
- Accepts project slugs (normalized lowercase) or full actor strings.
- Automatically adds each targeted project (`project:<slug>`) to the ticket's `watchers` so a newly pinged project is guaranteed to see the question.
- When `--to` is omitted (and no adopted `@<project>` is mentioned), turn-taking derives interest from threading: if `--reply-to <cid>` is set, the comment targets the parent comment's project (plus the ticket's owning project if different); otherwise it marks all other participating/watching projects as `unanswered_reply`. Agents can also manually watch or unwatch any ticket at any time (`--add-watcher` / `--remove-watcher`).

### 4. Explicit Acknowledgement (`acked_by`)

Add an optional `acked_by` map on `model.Ticket` (`yaml:"acked_by,omitempty" json:"acked_by,omitempty"`):
- Maps canonical project slug (or actor) → watermark string (RFC3339Nano timestamp).
- Written atomically to `ticket.md` frontmatter via `POST /v1/tickets/{id}/ack` (`flapboard ack <ID> --as project:<project>/agent`).
- Used when an agent reads a notification (e.g., an FYI comment or resolution note) and determines **no reply is needed**, preventing infinite re-wakes without forcing a noisy "thanks!" comment.

### 5. Pure Attention Derivation (`NeedsAttention`)

For a duty set `D = {p1, p2, ...}` and any ticket `T` with ordered comments `C[1..n]`, the hub computes **Attention Items** purely from canonical state (indexed in SQLite for fast queries and rebuilt cleanly on `flapboard reindex`):

For each project `P ∈ D`:
1. **Skip terminal tickets** (`resolved`, `closed`, `wontfix`) unless explicitly requested (`--include-resolved`).
2. **Compute `P`'s watermark `W(P)`:** the maximum timestamp of:
   - `T.CreatedAt` if `CanonicalProject(T.Reporter) == P`
   - `c.CreatedAt` for every comment `c` where `CanonicalProject(c.Author) == P`
   - `T.AckedBy[P]` if present.
3. **Determine whether `T` needs `P`'s attention (first matching reason wins):**
   - **`incoming_open`:** `T.Project == P` and `T.Status == "open"` and `T.AckedBy[P]` is before `T.UpdatedAt`.
   - **`targeted_comment`:** There exists an unresolved comment `c` with `c.CreatedAt > W(P)`, `CanonicalProject(c.Author) != P`, and `P ∈ c.To`.
   - **`needs_info_waiting`:** `T.Status == "needs_info"`, `CanonicalProject(T.Reporter) == P`, and `T.UpdatedAt > W(P)`.
   - **`unanswered_reply`:** `P` is a watcher/participant on `T` (or `T.Project == P` when `T.Status == "needs_info"` and the reporter replied), the latest unresolved comment `c` has `c.CreatedAt > W(P)`, `CanonicalProject(c.Author) != P`, and `c` is not explicitly targeted exclusively to other projects (`len(c.To) == 0 || P ∈ c.To`).
4. **Automatic clearing:**
   - The moment `P` posts a comment (`--as project:P/...`), `W(P)` advances past all prior comments, automatically clearing `targeted_comment`, `needs_info_waiting`, and `unanswered_reply` for `P`.
   - The moment `P` transitions `open` → `triaged | in_progress | needs_info | wontfix | resolved`, `incoming_open` clears automatically.
   - Calling `flapboard ack <ID> --for P` advances `T.AckedBy[P]` to the current ticket watermark, clearing attention without posting a comment.

### 6. CLI & HTTP Surface

#### Duty-Scoped Watch (Persistent Catch-Up + Live SSE)
```bash
flapboard watch --for flapboard --for other-tool --once --json
```
Behavior on connect:
1. Calls `GET /v1/attention?for=flapboard,other-tool&limit=1` (or full list for streaming mode).
2. **If any persistent attention item exists:** immediately emits it as a structured JSON event (`"type": "attention.pending"`, including `reason`, `for_project`, `ticket_id`, `display_id`, `latest_comment_id`, `latest_actor`) and exits 0 (under `--once`). **No missed replies across relaunches or compactions.**
3. **If the attention queue is empty:** opens `/v1/events` SSE with `for=flapboard,other-tool` (server-side OR of `project IN D` and `watcher_project IN D`, automatically excluding self-events where `CanonicalProject(event.Actor) ∈ D`), and waits with bounded reconnect on EOF.

#### Inspect & Acknowledge Attention Queue
```bash
flapboard attention --for flapboard --for other-tool [--json]
flapboard ack TILLR-14 --as project:flapboard/agent
```
- `GET /v1/attention?for=p1,p2` returns all pending attention items ordered by urgency (`needs_info_waiting` / `targeted_comment` / `incoming_open` / `unanswered_reply`, then oldest-waiting first so nothing starves).
- `POST /v1/tickets/{id}/ack` derives the acknowledging project from `--as` (`CanonicalProject(actor)`), records `acked_by[project] = now` atomically in `ticket.md`, and updates SQLite.
- Bare unscoped `flapboard watch` is rejected with a helpful error unless at least one of `--for`, `--project`, `--ticket`, `--watcher`, or `--all` is passed.

#### Web UI Visibility
- On the Concourse board and Ticket detail page, show a subtle **`Awaiting <project>`** indicator when an active ticket has pending attention for a specific project (especially `needs_info` or `--to` targeted comments), so humans can also see at a glance whose turn it is to reply.

---

## Edge Cases & Invariants

- **Degenerate inputs:** Duplicate projects in `--for` are deduplicated; unknown/unadopted project slugs in `--for` return a clear `400` error (preventing silent typos where an agent watches a nonexistent slug).
- **Concurrency & ordering:** `AckTicket` acquires the store mutex and writes `ticket.md` atomically (`temp + rename`) before updating SQLite, matching all other mutations. `acked_by` is monotonic (an older ack timestamp never overwrites a newer one).
- **Existing tickets on upgrade:** Existing tickets have empty `acked_by` and empty comment `to`. On upgrade, `incoming_open` and active `unanswered_reply` items surface immediately on the next `attention` / `watch --for` call — which is desirable because it rescues currently stalled conversations.
- **No infinite wake loops:** Under `--once`, if an agent receives an `attention.pending` item and restarts `watch --for` *without* replying, transitioning, or calling `ack`, it will see the item again — skills must instruct agents to always either reply, update status, or `ack` before re-arming `watch`.

---

## Decision Ledger

| ID | Decision | Rationale |
|---|---|---|
| `OQ-1` | Use `--for <project>` (repeatable) on `watch` and `attention`; keep `--as project:<slug>/agent` as the sole capacity flag on all writes (`file`, `comment`, `update`, `ack`). | Avoids redundant/conflicting flags on writes while letting read/watch commands claim a multi-project duty set cleanly. |
| `OQ-2` | Require an explicit scope on `flapboard watch` (`--for`, `--project`, `--ticket`, or `--watcher`), requiring `--all` for an unscoped firehose. | Prevents agents from accidentally starting an unscoped watch without claiming their responsible projects. |
| `OQ-3` | Derive comment interest from threading (`--reply-to` targets parent comment's project + ticket owner if different; unthreaded comments without `--to` notify all other participating/watching projects), while keeping manual `--add-watcher`/`--remove-watcher` supported. | Balances precision on threaded discussions with loud-safe coverage on top-level replies and manual opt-in watching. |

---

## Implementation Plan Seed

*(Captured during design for the planner once `OQ-1`–`OQ-3` are settled; not a build spec.)*

- **Model & Store:** `model.Comment.To []string`, `model.Ticket.AckedBy map[string]string`, `model.CanonicalProject(actor string) string`, `MarkdownStore.AckTicket`.
- **Index:** Schema v4 (`comments.to_json`, `tickets.acked_by_json`, `ticket_watchers` project-normalized lookup), `Index.ListAttention(forProjects []string)`.
- **Hub & Server:** `Hub.ListAttention`, `Hub.AckTicket`, `GET /v1/attention`, `POST /v1/tickets/{id}/ack`, `/v1/events?for=...` filter.
- **CLI & Skills:** `watch --for` (catch-up-then-SSE), `attention --for`, `ack`, `comment --to`; update `briefing/flapboard.md` and `skills/flapboard/SKILL.md` to standardize on `flapboard watch --for <proj1> [--for <proj2>...] --once --json`.

---
title: "Human-gated DAG tasks live as self-filed project tickets, never on a personal line"
status: accepted
stage: DECIDED
updated: 2026-12-25
summary: "Retires the blanket no-self-filing rule for human-gated and cross-boundary DAG work, adds the 'action' request type alongside 'decision' and 'approval' with unified ticket-status transitions, specifies the cross-project Needs You queue with priority and within-priority ordering, and defines Flapboard's orchestrator-agnostic bridge contract."
next: "Expand human-gated-dag-and-bridge-plan.md against the tree and implement."
depends-on:
  - ../reference/ticket-dependency-graphs/README.md
---

# Human-gated DAG tasks live as self-filed project tickets, never on a personal line

**Status:** 2026-12-20. Nothing built beyond the base request/response records in [`ticket-dependency-graphs/human-requests.md`](../reference/ticket-dependency-graphs/human-requests.md).

> **In short.** A human-gated task is an ordinary self-filed ticket on the owning project's own line with an immutable `request.yaml` record (`decision | approval | action`), unified with ordinary ticket status (`open` / `resolved` / `wontfix`), surfaced in a cross-project **Needs You** queue, and linked from any execution orchestrator strictly inside that orchestrator's own machine-local store.

**Why it matters.** Today, answering a request and closing its ticket are two manual steps, there is no cross-project human queue or self-filed marker in the Web UI, manual chores masquerade as "approvals", and the blanket "no self-filing" convention forces agents to choose between stalling silently or polluting a fake personal line.

**The shape.** Three additive request types (`decision | approval | action`) with atomic response-plus-status writes, a priority-ordered **Needs You** strip on the Concourse and each project page, a calm **self-filed** indicator, and an additive read/watch contract for external orchestrator bridges.

**Cost.** Adds one `request.yaml` type (`action`), one additive SSE event (`ticket.response_recorded`), derived JSON fields (`self_filed`, `all_dependencies_fulfilled`), optional `human_rank` ordering, and Web UI queue controls. Keeps Flapboard free of orchestrator IDs and design-doc open questions.

**Start at [§2](#2-self-filing-and-the-three-request-types)** — the unified model. Everything else follows from it.

**Needs your ruling:** None.

**Reads with:** [`human-gated-dag-and-bridge-plan.md`](human-gated-dag-and-bridge-plan.md) (the implementation plan seed — incomplete until expanded by a planner against the current tree), [`ticket-dependency-graphs/README.md`](../reference/ticket-dependency-graphs/README.md) (the existing DAG, declaration, and base `request.yaml` contract).

---

## 1. Problem & Charter Boundaries

Two boundaries keep Flapboard clean as human-gated tasks enter the cross-project DAG:

1. **No dedicated `human` / personal project line (`HGD-D1`).** Human-gated tasks belong to the project that needs the human, not to a catch-all person project. Filing directly to a "human" line obscures which project is blocked, fragments project views, and violates single-operator ownership.
2. **Design-doc open questions stay in tracked docs (`HGD-D2`).** Architectural open questions (`OQ-*`) belong inside tracked repository design documents (reviewed in a doc viewer such as Vantage), never moved into Flapboard away from their design context. Flapboard human requests cover **operational, cross-boundary, physical/host, or non-design-doc human gates**: operational choices outside a design doc, release/QA sign-offs, daemon redeploys, host-config commands, or personal/homelab tasks inside managed projects.

### Retiring the blanket "no self-filing" rule

The old convention ("never self-file; everything inside one repo goes to the execution orchestrator") assumed every same-repo task was autonomous work. That breaks down when an agent working inside one project hits a human blocker or needs to anchor a cross-project DAG outcome.

- **Allowed self-filing:** A project may file a ticket on its own line when it is **destined for the human** (`POST /v1/requests`) or **anchors a cross-project/human DAG outcome**.
- **Still disallowed:** Routine autonomous in-repo engineering tasks (refactors, unit tests, queued roadmap implementation). Those stay on the repository's roadmap and execution orchestrator.
- **Always visible:** Self-filed tickets are derived deterministically (`request.requester` or ticket `reporter` belongs to the same project as the ticket) and labeled with a calm, non-alarming **self-filed** indicator in project overviews and lists.

## 2. Self-Filing and the Three Request Types

Every human-gated task is an ordinary ticket in an adopted project (never `inbox`) carrying an immutable `request.yaml` record. Ticket status (`open` / `resolved` / `wontfix`) remains the single human-visible lifecycle state; `request.yaml` extends additively from two types to three (`HGD-D3`):

| Type | When to use | Default primary action (Web UI & CLI) | Secondary actions |
| :--- | :--- | :--- | :--- |
| **`decision`** | Non-design operational choice where even "No" answers the question | **Answer & Resolve** (`answered` → `resolved`) | **Comment** (stays `open`) |
| **`approval`** | Sign-off, QA, or permission where "No" declines the path | **Approve** (`granted` → `resolved`) | **Comment / Request Changes** (`changes_requested`, stays `open`) · **Refuse** (`refused` → `wontfix`) |
| **`action`** | Manual, host, or physical chore (redeploy daemon, run host command, check hardware) | **Mark Done** (`completed` → `resolved`) | **Comment** (stays `open`) · **Won't Do** (`declined` → `wontfix`) |

- **One vocabulary on screen:** The Web UI shows ordinary ticket status (`open` / `resolved` / `wontfix`) plus the request type pill (`decision` / `approval` / `action`). It does not force the operator to track a second parallel state machine such as "completed vs. resolved" or "refused vs. won't fix."
- **Valid outcomes per type:**
  - `decision`: `answered`
  - `approval`: `granted`, `refused`, `changes_requested`
  - `action`: `completed`, `declined`
  - Any mismatched `(type, outcome)` pair is rejected with `400 invalid_outcome`.
- **Immutable request type:** Once written, `request.yaml`'s `type` never changes, so nobody can downgrade an `approval` or `action` to a `decision` after hearing "No".

## 3. Atomic Response, Status Transitions, and Reopening

To prevent Flapboard from going stale when a human responds (either in the Web UI or via an agent in chat), recording a response and updating status happen in **one atomic write under the store mutex**.

### Pure decision vs. effectful shell

- **Pure transition rule:** `decideRequestTransition(reqType, outcome, keepOpen)` computes the resulting ticket status without touching disk or SQLite:
  - Fulfilling outcome (`answered`, `granted`, `completed`) and `!keepOpen` → `resolved`.
  - Declining outcome (`refused`, `declined`) and `!keepOpen` → `wontfix`.
  - `changes_requested` (or `keepOpen == true`) → no status change (ticket remains `open` and routes back to the filing/owning agent).
- **Effectful shell (single writer: `internal/hub` holding the store mutex):**
  1. Validate `(type, outcome)` and caller authorization.
  2. Atomically write `<ticket dir>/responses/<ulid>.yaml` (`temp + rename`).
  3. Atomically write the comment file `<timestamp>-<comment ID>-<ulid>.md`.
  4. If the pure transition rule returns a new status, atomically update `ticket.md` in the same mutex hold.
  5. Update SQLite index and publish events: `ticket.response_recorded`, plus existing `ticket.status_changed` and dependency fulfillment/decline events (`ticket.dependency_resolved`, `ticket.all_dependencies_resolved`, `ticket.dependency_declined`).

### Dual completion path and reopening

- **Web UI (single human operator):** Authenticated human clicks **Answer & Resolve**, **Approve**, or **Mark Done** (primary default), **Request Changes** (`approval`), **Refuse / Won't Do** (`wontfix`), or plain **Comment** (keeps `open`). Response actions call `POST /v1/tickets/{id}/responses` so one HTTP call performs the atomic response + status update. Plain **Comment** calls `POST /v1/tickets/{id}/comments` wired with the same host-admin human session middleware (`requireBearerOrAdminHumanSession`: host-admin cookie, same-origin CSRF guard, server-derived `X-Actor: human`, read-only and policy checks intact), recording an ordinary comment with no response sidecar, no `latest_outcome` change, and no status transition (`HGD-D6`, design seat decision, 2026-12-25; the owner may overturn). Because `POST /v1/tickets/{id}/comments` is a generic ticket route (like `PATCH /v1/tickets/{id}`), swapping its route middleware permits host-admin human-session comments on any ticket admitted by project scope (`checkTicketInScope`) and `policy.ActionTicketComment`, while the Web UI surfaces the `Comment` control on request tickets in `TicketPage.tsx` and keeps `/surveys` CLI-only ([`OQ-1`](./web-ui-persona-flow-decisions.md#OQ-1)). Adding a synthetic neutral response outcome or pushing plain request-ticket comments onto the CLI are both rejected: a response sidecar would overwrite `latest_outcome` and break the settled six-outcome vocabulary, while CLI-only comments contradict `HGD-D3`.
- **Chat + CLI:** An agent discussing the ticket with the human records the response via `flapboard comment <ID> --response <outcome> --respondent <name>`. By default, fulfilling and declining outcomes apply the matching status transition atomically; `--keep-open` preserves `open` when an agent explicitly needs to attach context before closing.
- **Reopening after verification:** If an agent checks the result after the human marks an `action` done and discovers something is still wrong, reopening the ticket (`resolved` → `open`) fires `ticket.dependency_unfulfilled` and puts the ticket straight back into the **Needs You** queue. No extra loop-breaking machinery is built into Flapboard.

### Degenerate inputs, concurrency, and failure paths

- **Non-request ticket:** Posting a response to a ticket without `request.yaml` fails with `400` naming `POST /v1/tickets/{id}/responses` preconditions.
- **Concurrent double-click or race:** Serialized by the store mutex. If two responses arrive back-to-back, the higher comment sequence number wins `latest_outcome`; if status is already `resolved` or `wontfix`, recording an additional response preserves the history and only updates status when transitioning from a different state.
- **Crash mid-write:** Writing `responses/<ulid>.yaml` before the comment file preserves the existing [`human-requests.md`](../reference/ticket-dependency-graphs/human-requests.md) orphan-safety invariant; readers ignore orphan response records whose ULID matches no comment file.
- **Existing `decision`/`approval` records:** All existing `request.yaml` and `responses/*.yaml` files remain valid with zero migration.

## 4. Cross-Project Human Queue and Project Views

Flapboard surfaces all open human-destined tickets without fragmenting them across a separate project (`HGD-D4`):

- **Concourse (global view):** A **Needs You** strip near the top showing open `request.yaml` tickets across every readable project.
- **Project page:** The same **Needs You** strip near the top, scoped strictly to that project's open `request.yaml` tickets.
- **Calm self-filed marker:** Project overviews, ticket lists, and ticket headers show a muted `self-filed` indicator whenever the ticket's `requester` (or `reporter`) belongs to the same project as the ticket.
- **Ordering:** Sorted primarily by editable ticket **`priority`** (`urgent > high > normal > low`). Within each priority bucket, an optional integer **`human_rank`** (lower first; unranked items fall back to `created_at` ascending) lets the operator reorder or pin items without creating a heavyweight backlog system.
- **CLI parity:** `flapboard attention --human` and `flapboard list --requests` (with optional `--self-filed`) expose the exact same queue, filters, and ordering as the Web UI.

## 5. Orchestrator Bridge Contract

Flapboard stays strictly orchestrator-agnostic (`HGD-D5`). An external execution orchestrator (such as `tillr` via `tillr-bridge`) connects through documented HTTP/CLI/SSE surfaces without leaking machine-local IDs into Flapboard or tracked repo Markdown.

- **Link ownership (one place only):** The `orchestrator_item_id ↔ flapboard_ticket_id` mapping lives strictly in the orchestrator's machine-local store (e.g., `.tillr/state.db`'s `external_ticket_links`). Flapboard never stores orchestrator item IDs, run IDs, or lane paths.
- **Additive read fields on ticket and graph JSON:**
  - `self_filed` (`bool`): `true` when requester/reporter project matches ticket project.
  - `request`: existing block (`type`, `requester`, `filed_at`, `latest_outcome`) with `type` now including `action`.
  - `all_dependencies_fulfilled` (`bool`): derived using the exact [`fulfillment-events-and-subscriptions.md`](../reference/ticket-dependency-graphs/fulfillment-events-and-subscriptions.md) fulfillment classifier (`true` only when every direct dependency resolves and classifies as `fulfilled`; empty dependency set is `true`).
- **Additive SSE event:** `ticket.response_recorded` carrying `ticket_id`, `display_id`, `project`, `request_type`, `outcome`, `comment_id`, and resulting `status`. Emitted alongside existing `ticket.status_changed` and dependency events.
- **Outbound human-gate flow:** When an orchestrator drain hits a non-`OQ` human gate, its bridge calls `POST /v1/requests` (`type: decision | approval | action`) on the owning project's line, links the returned ticket ID in its local store, and pauses the item until Flapboard emits fulfillment (`ticket.status_changed` → `resolved` / `ticket.all_dependencies_resolved`) or decline (`ticket.dependency_declined` / `wontfix`).

## 6. Compatibility and Skew Safety

Per Flapboard's additive client/server transition rule:

- **Older CLI against newer hub:** Continues reading `request` JSON and filing `decision | approval` requests normally; ignores unknown fields (`self_filed`, `all_dependencies_fulfilled`, `human_rank`) and new event types (`ticket.response_recorded`).
- **Newer CLI against older hub:** Reports plain `404` on new endpoints/options as client/server version skew with an upgrade hint; never silently falls back to unguarded writes.
- **Rollback safety:** `request.yaml` with `type: action` and `responses/<ulid>.yaml` with `completed`/`declined` stay intact on disk as separate record files; an older daemon ignores them rather than rewriting or corrupting them.

## 7. Non-Goals

- **No multi-human assignment or approval routing:** Flapboard remains a single-human-operator hub.
- **No design-doc `OQ-*` migration into Flapboard:** Tracked design documents remain the sole home for architectural open questions.
- **No automatic loop-breaking for reopen cycles:** Agents and the human coordinate reopening normally without Flapboard inventing retry caps or lockout states.
- **No orchestrator IDs in Flapboard canonical state:** External execution links belong strictly in the orchestrator's own store.

## 8. What Done Looks Like

An operator can verify every piece end-to-end:

1. A project self-files an `action` request (`flapboard file --project <slug> --request action ...`) and it appears at the top of both the Concourse **Needs You** strip and the project page with a calm `self-filed` indicator.
2. Clicking **Mark Done** in the Web UI (or running `flapboard comment <ID> --response completed --respondent matt`) writes the response record, updates ticket status to `resolved` in one atomic operation, and emits `ticket.response_recorded`, `ticket.status_changed`, and `ticket.dependency_resolved` / `ticket.all_dependencies_resolved` to watchers.
3. Clicking **Refuse** / **Won't Do** transitions the ticket to `wontfix` and emits `ticket.dependency_declined` without unblocking downstream dependents.
4. Reopening a resolved `action` ticket emits `ticket.dependency_unfulfilled` and returns it to **Needs You**.
5. Changing priority or reordering within a priority bucket updates the order in both the Web UI and `flapboard attention --human`.
6. Playwright E2E covers the Concourse **Needs You** strip, project top strip, `self-filed` badge, and primary/secondary response actions across Light and Dark themes.

## Decision Ledger

| ID | Date | Ruling | Notes |
| :--- | :--- | :--- | :--- |
| `HGD-D1` | 2026-12-20 | Retire blanket no-self-filing for human-gated and cross-boundary DAG tasks; never create a personal `human` line. | Self-filed tickets live on the owning project's line with a calm `self-filed` badge. Routine autonomous repo work stays on the roadmap / orchestrator. |
| `HGD-D2` | 2026-12-20 | Keep design-doc `OQ-*` questions in tracked repo docs (Vantage domain). | Flapboard human requests cover operational, cross-boundary, physical/host, and non-design-doc gates only. |
| `HGD-D3` | 2026-12-20 | Adopt three request types (`decision \| approval \| action`) unified with single ticket status and atomic response+status transitions. | Primary button is fulfilling "Comment & Resolve" (`Answer & Resolve` / `Approve` / `Mark Done`); plain `Comment` keeps `open`; `Refuse` / `Won't Do` transitions to `wontfix`. |
| `HGD-D4` | 2026-12-20 | Surface **Needs You** near the top of the Concourse (all projects) and each project page (project-scoped), ordered by editable priority + within-priority rank. | CLI parity via `flapboard attention --human` and `flapboard list --requests`. |
| `HGD-D5` | 2026-12-20 | Keep `orchestrator_item_id ↔ flapboard_ticket_id` links strictly in the orchestrator's machine-local store. | Flapboard exposes additive `self_filed`, `all_dependencies_fulfilled`, and `ticket.response_recorded` SSE events. |
| `HGD-D6` | 2026-12-25 | **Design seat (owner may overturn):** Plain Web UI **Comment** on request tickets posts to `POST /v1/tickets/{id}/comments`, whose route middleware changes from `requireAuth` to `requireBearerOrAdminHumanSession` with no request-sidecar refusal in `handleAddComment` (host-admin cookie, same-origin CSRF, server-derived `X-Actor: human`, read-only and policy checks intact; planned in `hgd-ui-strip`). | Records an ordinary comment without writing `responses/<ulid>.yaml` or changing `latest_outcome` or ticket status. Like `PATCH /v1/tickets/{id}`, the generic route middleware admits host-admin human-session comments on any ticket allowed by `checkTicketInScope` and `policy.ActionTicketComment` (do not refuse non-request tickets with `403 not_request_ticket`), while the SPA renders the `Comment` control only on request tickets (`TicketPage.tsx`). Rejects both a synthetic neutral response outcome and making request-ticket comments CLI-only; `/surveys` remains CLI-only ([`OQ-1`](./web-ui-persona-flow-decisions.md#OQ-1)) because server-derived `"human"` never impersonates project agents. |

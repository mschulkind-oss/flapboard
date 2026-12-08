---
status: accepted
date: 2026-12-08
---

# Board Types & External Feedback

## Problem

Agents regularly hit bugs, papercuts, and workarounds in external tools, open-source libraries, third-party services, and unowned dependencies. Sending upstream issues automatically is too noisy, while filing them into `inbox` or adopting them as regular projects pollutes the main Concourse board, inflates active metrics ("Waiting on Other Lines", open counts), and confuses agents trained to drain `inbox` and watch owned projects.

## Decision

Generalize Flapboard's `Project` (board) model with a data-driven **`BoardType`** (`project.yaml` `type: managed | external`, defaulting to `managed`), while keeping **one** canonical Ticket + Comment + Markdown + SQLite/FTS5 engine underneath. Built-in presets ship today; user-defined `[board_types.<name>]` in `config.yaml` can be layered on later without changing the core data model.

### Built-In Board Types

| Type | Section | Concourse Stats | Allowed Statuses | Terminal Statuses | Auto-Create |
|---|---|---|---|---|---|
| `managed` (default) | `concourse` | Yes | `open`, `triaged`, `in_progress`, `needs_info`, `resolved`, `closed`, `wontfix` | `resolved`, `closed`, `wontfix` | No (`adopt` only) |
| `external` | `external` | No | `open`, `upstreamed`, `resolved`, `dismissed` | `upstreamed`, `resolved`, `dismissed` | Yes (on explicit `--external <source>`) |

### Positive Agent Choice

- **Owned project:** `flapboard file --project <slug> ...` (never auto-creates; untargeted still goes to `inbox`).
- **External / unowned source:** `flapboard file --external <source> ...` (mutually exclusive with `--project`).
  - Refuses if `<source>` already exists as a `managed` project (returns an error instructing the caller to use `--project <source>`).
  - Auto-creates `<store>/<source>/project.yaml` with `type: external` on first report if `<source>` does not exist yet.
  - Agents can discover existing external sources (`flapboard projects --type external`) and search before filing (`flapboard search --type external "..."`) so multiple agents append repros and observations onto existing tickets.
- `flapboard watch --for` and `/v1/attention` only track projects explicitly claimed; `external` boards never wake anyone unless explicitly watched.

### Walled-Off Web UI

- **Concourse (`/`):** Shows only `concourse`-section (`managed`) boards and metrics, plus a single quiet summary link when external boards exist (e.g., `External: 12 open · 4 sources →`) linking to `/external`.
- **External section (`/external`):** Dedicated read-only shelf listing external sources and their tickets, reusing `/tickets/<ID>` for full branching discussions and reproduction reports.

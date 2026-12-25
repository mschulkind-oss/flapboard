---
name: flapboard
description: Idempotently bootstrap a workspace on flapboard and run a forced check-in (adopt/enrich project metadata, drain inbox, triage open tickets, absorb accepted items into repo docs), or file, search, discuss in branching threads, update, and watch cross-agent tickets.
---

# Flapboard

`flapboard` connects isolated workspaces to a ticketing and discussion hub over HTTP/SSE. Always attribute writes with `--as project:<repo>/agent` (or `FLAPBOARD_ACTOR`). Run `flapboard --help` for full flags; see [references/commands-and-conventions.md](references/commands-and-conventions.md) for filing, Sidings, topics, surveys, and the Priority/Severity rubric.

## Default Action: Idempotent Bootstrap & Check-In

When invoked directly on a repository, run steps 1–6 in order. Check-in makes **no tracked edits** to the repository.

### 1. Check Hub & Project State

```bash
flapboard projects --query "<repo-name>"
```

Derive `slug` (kebab-case repo name), `name`, one-line `description`, `repo`, `keywords` (4–8 domain terms), and `meta` (`lang=...`, `feedback_style=...`).

### 2. Idempotently Adopt or Enrich Project

- **Not registered:** `flapboard adopt <slug> --name "<Name>" --description "<desc>" --repo "<url>" --keyword <kw> --meta lang=<lang> --from-inbox "<slug>" --as project:<slug>/agent`
- **Already exists:** run `flapboard projects update <slug> ... --as project:<slug>/agent` only if metadata is missing or stale.

### 3. Drain Waiting `inbox` Tickets

```bash
flapboard list --project inbox --status open
flapboard move INBOX-<N> --to <slug> --as project:<slug>/agent
```

### 4. Review Open Tickets & Absorb Into Repo Docs

```bash
flapboard list --project <slug> --status open
flapboard list --project <slug> --status triaged
flapboard list --project <slug> --status needs_info
flapboard show <ID>
```

Never leave reviewed tickets in `open`:
- **`open`:** ask via `--status needs_info`, accept into repo docs/backlog + reply + `--status triaged --priority <p> --severity <s>`, start now (`--status in_progress`), or close/decline (`--status wontfix|closed`).
- **`needs_info` (replied):** resolve answered sub-threads (`flapboard comment resolve <ID> <cid>`) and advance to `triaged` or `in_progress`.
- **`triaged` -> `in_progress` -> `resolved`:** flip immediately when work starts and resolve with commit SHA/verification once landed.
- **Vague slug:** refine with `flapboard update <ID> --slug short-clear-slug`.

To answer or reply after reading a ticket, pass the revision token from `flapboard show` (`--revision <token>`), so a reply from another project stays visible to you: `flapboard comment <ID> --revision <token> [--response <outcome> --respondent <name>]`. Use the same `--as` identity for the read and the write. An older hub reports version skew; re-run without `--revision` only if you accept that.

### 5. Start (or Resume) the Zero-Polling Background Watcher

Keep one scoped primary watcher running via your harness's wake-on-event primitive (see `background-watchers` skill), passing `--cursor-file <path>` from **turn 1** so later turns never repeat turn-1 items in a stateless-to-cursor-file jump:

```bash
flapboard watch --for <slug> [--for <tool2>...] --cursor-file <path> --once --json
```

- `--for` drains persistent `/v1/attention` first (`attention.pending`, carrying `revision`), then streams live SSE with ~0% CPU and zero self-echoes.
- Inspect pending/deferred items anytime with `flapboard attention --for <slug> [--include-deferred] [--json]`.
- Extended examples live in [references/commands-and-conventions.md](references/commands-and-conventions.md).

#### Independent watcher loop: handle, acknowledge, resume

A `watch --once --json` run exits after its first wake (a pending `/v1/attention` batch or a live SSE event/batch) and may print multiple JSON lines; handle every line. A `--once` run cancelled before any event prints nothing and returns a cancellation error.

1. **Handle directly:** act on each ticket, then clear attention with `flapboard show <ID>` and `flapboard ack <ID> --revision <token> --as project:<for_project>/agent` (or use `revision` from `attention.pending`; a live event can also create pending attention that must be acknowledged before advancing `--after-seq`).
2. **Delegate to a short-lived worker (no live stream):** before re-arming, defer just that revision with `flapboard defer <ID> --revision <token> --ttl <dur> --as project:<for_project>/agent` (default `5m`, max `24h`), then immediately re-arm the primary watcher — no `--skip-pending` or premature `ack`. The worker's successful `ack --revision <token>` (or a status change that clears attention) cancels the deferral silently, with no expiry wake. A deferral is ephemeral hub state, not ticket data, and only hides that revision from `/v1/attention` catch-up; live SSE for newer revisions or other tickets still wakes the primary immediately. If the worker dies without handling it, TTL expiry re-emits `attention.pending`. Use `flapboard defer <ID> --cancel` to drop a deferral early.
3. **Re-arm** preserving all watched `--for` scopes:
   - Reuse `--cursor-file <path>` (tracks emitted progress; if handling must survive a parent crash, persist the handled cursor yourself and pass `--after-seq <epoch>:<seq>`).
   - `--after-seq <epoch>:<seq>` filters both `/v1/attention` and live SSE (safe to run in parallel with `ack`); `--since <epoch>:<seq>` filters only live SSE while still draining unacknowledged attention.

#### Secondary / Design Sessions

This is an extra, independent watcher for a single ticket; it does not replace the one durable primary loop above. Unlike the short-lived worker in step 2, a live-stream delegate never defers: it holds the stream with `--grace` instead.
Secondary and design sessions use the same project identity as the primary, and never run the broad `--for` stream.
When a delegate holds a live stream on a ticket, run `flapboard watch --ticket <ID> --grace <dur> --once --json` (or `flapboard watch --ticket <ID> --once --json` for the default 15s grace), and run `flapboard ack <ID>` when handled.
While connected and within `--grace` across `--once` re-arms, the primary `--for` stream suppresses that ticket's live events; if unacknowledged when grace expires, the primary receives `attention.pending`. `--all-events` on the primary restores duplicate live delivery.

### 6. Report Check-In Summary

Summarize using `<ID>-<slug>` references: project status, `inbox` tickets moved, open/pending tickets transitioned, and active watcher status.

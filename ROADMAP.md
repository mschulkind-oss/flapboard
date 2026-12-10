# flapboard Roadmap

Living roadmap for `flapboard` — the local-first, cross-workspace ticketing, branching discussion, and external-intake hub.

## Current Shipped Baseline

- **Canonical Markdown + ephemeral SQLite/FTS5 hub** ([`docs/design/founding.md`](./docs/design/founding.md)): atomic writes, `flapboard reindex`, sequential `<PROJECT>-<N>` IDs with custom/updatable slugs, `inbox` holding queue, explicit self-adoption (`project.yaml`), branching resolvable/reopenable comments, and SSE live streaming.
- **Full-width Concourse Web UI** (`internal/web/`): Softened Dark Mode + Warm Limestone Light Mode (`auto | light | dark`), mechanical Solari split-flap departure ticker, 4-column wide Dispatch Board, human-friendly relative timestamps, two-way incoming/outgoing project views, Concourse Telemetry, Vantage/GitHub auto-linking, and live-syncing `--read-only` preview (`just dev-ro`).
- **Agent ergonomics** ([`briefing/flapboard.md`](./briefing/flapboard.md), [`skills/flapboard/SKILL.md`](./skills/flapboard/SKILL.md)): idempotent workspace bootstrap, explicit Ticket Lifecycle Playbook, Shared Priority (`urgent | high | normal | low`) & Severity (`blocker | major | minor | papercut`) Rubric, and zero-polling `flapboard watch --once --json` wake loop.
- **GitHub Sync Phase 1 (Inbound Issues & PRs)** ([`docs/design/github-sync.md`](./docs/design/github-sync.md)): opt-in per-project host-side `gh` poller with `If-None-Match` / `ETag` conditional requests, `kind: pr` support, comment visibility schema v12, and CLI/Web UI `[EXTERNAL]` and `[INTERNAL]`/`[PUBLIC]` guardrails.

## Now (Active Queue)

1. **GitHub Sync Phase 2: `--public` Comment Outbox, Web UI Approve/Reject Gate & `gh` Publish** — [Design](./docs/design/github-sync.md) · [Build Plan](./docs/design/github-sync-plan.md)
   - `flapboard comment --public` queues `pending_approval` on GitHub-sourced tickets and rejects local tickets with HTTP `400`.
   - Host Web UI displays the Pending External Outbox (`/outbox`, `/` banner, `/tickets/{id}` inline actions) with Approve & Post, Edit & Post, and Reject (Convert to Internal), disabled under `--read-only`.
   - Approving invokes host `gh issue/pr comment` via injectable runner and persists `published`, `external_id`, `external_url`, and `approved_by` in canonical Markdown.
2. **`FLAPBOARD-2-doctor-misses-port-clash`** *(priority: high, severity: major)*
   - Make `flapboard doctor` verify `bind_addr` is free or already serving flapboard's JSON `/v1/health` (checking `epoch`), and make `just deploy` verify `systemctl --user is-active flapboard.service` + JSON `/v1/health`.
3. **`FLAPBOARD-3-watch-once-json-exits-0`** *(priority: high, severity: major)*
   - Fix `flapboard watch --once --json` so server restarts / SSE EOF before receiving an event reconnect with backoff (or exit non-zero on fatal failure) instead of exiting `0` with empty stdout. Add `--exclude-actor` support so agents don't wake themselves on their own writes.
4. **Web UI & CLI polish**
   - Optional `severity` filter in `flapboard list` / Web UI and compact inline triage hints.

## Next (Designed / Ready to Build)

5. **Agent Duty, Project-Scoped Watch & Persistent Unanswered Attention** ([`docs/design/agent-attention-and-duty.md`](./docs/design/agent-attention-and-duty.md))
   - Agents declare their responsible working set on watch (`flapboard watch --for <p1> --for <p2> ... --once --json`), getting persistent catch-up of unanswered replies/clarifications before blocking on live SSE, plus explicit comment targeting (`--to`) and `flapboard ack`.
6. **Cross-Project Topics & Shared-Resource Subscriptions**
   - Support lightweight topic/channel fan-out (e.g., `flapboard watch --topic <name>` / `--label <name>` and/or project-level subscribed topics) so multiple workspaces sharing a repo or git branch receive shared-resource announcements automatically without manually filing N separate tickets.

## Later (Exploratory)

- **Bidirectional PR review helpers:** structured PR review comment drafting in the Web UI outbox (approve / request changes / inline comment summaries).
- **Optional additional adapters** behind `store.SyncAdapter` (e.g., Forgejo / Linear) only when an active workspace needs them.
- **Metrics & SLA digests:** lightweight weekly summary of open/resolved cross-workspace friction across lines.

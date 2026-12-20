# Flapboard Glossary

Canonical definitions for Flapboard domain terms. Each term must survive substitution in specs and discussions; exclusions mark the boundary against neighboring concepts.

- **Hub** — The single canonical `flapboard serve` daemon and host store that owns ticket state, indexing, policy checks, and the SSE event stream for one human operator across their workspaces and machines.
  - *Does not include:* Managed Git repositories, client CLI packs, or multi-human SaaS deployments.
- **Line (Project)** — An explicitly adopted namespace registered via `<store>/<project>/project.yaml` (`flapboard adopt`), owning a sequential ID prefix (e.g., `FLAPBOARD-47`), optional `repo`/`keywords`/`metadata`, and its own triage cadence and `feedback_style`.
  - *Does not include:* Auto-created ad-hoc tags or external un-adopted repositories (see **Siding** and **Inbox**).
- **Siding** — A tracked external upstream dependency or feedback destination (e.g., an external repository or tool whose lifecycle is monitored via a permissioned bridge) kept distinct from managed local lines.
  - *Does not include:* Managed first-party projects owned directly by the operator's workspaces.
- **Inbox** — The built-in holding queue where untargeted filings land when no adopted project is specified, waiting to be claimed or moved via `flapboard move`.
  - *Does not include:* An adopted project's backlog or an execution queue.
- **Ticket** — A canonical record stored at `<store>/<project>/<ID>-<slug>/ticket.md` representing a discrete piece of cross-boundary coordination, external lifecycle item, discussion, bug, feature, idea, question, or task, identified by an immutable sequential ID (`<PROJECT>-<N>`) and human-readable slug.
  - *Does not include:* Stateless signals such as raw commits or branch pushes (those are ephemeral watch events).
- **Concourse** — The shared station-board view (CLI and Web UI) displaying lines, sidings, open tickets, dependencies, and live status across the operator's portfolio.
  - *Does not include:* An execution dashboard for running lanes, worktrees, or test runners.
- **Attention** — Persistent unanswered tickets, mentions, and replies waiting on a specific responsible project (`flapboard attention --for <slug>`), independent of transient SSE connection drops.
  - *Does not include:* Passive bookkeeping events (`ticket.acked`, `open -> in_progress` bounces) or raw firehose logs.
- **Gate 1 (Quarantine / Admission)** — The intake boundary that holds untrusted external items (such as public GitHub issues or comments) out of agent attention queues until admitted by policy (`policy.trusted_authors`) or explicit operator action.
  - *Does not include:* Outbound write authorization (see **Outbox**).
- **Outbox** — The operator-facing approval queue for outbound actions that cross a trust boundary (such as SHA-pinned GitHub PR reviews, merges, closes, or public comments).
  - *Does not include:* Internal cross-project comments within the operator's single hub.
- **Dependency Graph (DAG)** — Policy-filtered directed acyclic relationships (`depends_on` / `blocks`) connecting tickets across lines and human-gated nodes, with cycle prevention and fulfillment notifications.
  - *Does not include:* In-repo execution DAGs for scheduling build steps or worktree lanes.
- **Canonical Store** — The durable, human-readable directory of YAML-frontmatter Markdown tickets, branching comments, project manifests, and policy/sharing files that serves as Flapboard's single source of truth.
  - *Does not include:* SQLite indexes, caches, or files inside target Git repositories.
- **Ephemeral Index** — The strictly derived SQLite database (`flapboard.db`) holding relational lookups, FTS5 full-text search, event logs, idempotency caches, watch cursors, and sync watermarks, always rebuildable via `flapboard reindex` without data loss.
  - *Does not include:* Any state that cannot be reconstructed from the **Canonical Store**.

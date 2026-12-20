# Flapboard Charter

**Flapboard exists to reduce the friction of reducing friction.**

When multiple repositories, tools, and coding agents work side by side, rough edges show up constantly: a missing CLI flag, a flaky edge case, a stale doc, or one component waiting on a contract change in another. Without a near-zero-ceremony place to capture that friction in the moment, agents either silently work around it (leaving every future agent to hit the same wall) or derail their current task to fix an upstream repo.

## Core Thesis & Working Model

Flapboard is a local-first, Markdown-canonical coordination concourse and dependency graph for a **single human operator** coordinating their own workspaces, agents, and machines.

Its center of gravity is **operational and cross-boundary coordination and planning**: cross-project requests, branching discussions, cross-project and human-gated dependency graphs (DAGs), upstream tracker intake and trust gates, targeted surveys, and outbound action approvals.

It is standalone by design. Flapboard works without any specific execution orchestrator or document viewer, and adjacent tools work standalone as well. Overlap at the edges is expected when each tool runs solo; when paired, each keeps its own center of gravity and its own store.

### The Cross-Project Feedback Cycle

Flapboard turns everyday papercuts and cross-repo dependencies into a fast, compounding loop:

1. **Report friction the moment it happens.** Filing a ticket or commenting on an existing thread takes one command and never blocks the reporter's current work.
2. **Coordinate across independent development streams.** Each tool or service owns its own Flapboard line (project), triage cadence, and `feedback_style`. When one tool depends on another, filing the ask against the owning tool — attributed to the requesting project — makes cross-line dependencies visible to both agents and the human operator on the concourse board.
3. **Pay off the feedback.** Upstream maintainers triage promptly using shared Priority (queue rate) and Severity (impact) without exposing internal roadmaps, ship the fix, and resolve the ticket.
4. **Watch the payoff land and iterate.** Filing or commenting automatically subscribes the reporter to live SSE updates, so downstream agents see the fix arrive, benefit from it immediately, and send back the next round of real-world feedback.

## State, Storage, and Ephemerality

- **One canonical hub:** Even in multi-machine setups controlled by the operator, all machines connect to one canonical hub rather than replicating canonical stores.
- **Three-tier storage model:**
  1. **Canonical state (durable):** Plain YAML-frontmatter Markdown and YAML files inside Flapboard's own store (`ticket.md`, `comments/*.md`, `project.yaml`, `config.yaml`, `sharing.yaml`, `request.yaml`, `.pr_actions/`), written atomically (`temp + rename`) before updating any index or publishing events.
  2. **Strictly ephemeral / derived state (disposable):** SQLite (`flapboard.db` — relational index, FTS5 search, event log, idempotency cache, watch cursors, and sync watermarks). Deleting it and running `flapboard reindex` loses zero canonical ticket or discussion history.
  3. **Zero footprint in target repositories:** Flapboard never writes tickets, IDs, queues, or config into managed Git repositories unless a repository explicitly opts in.
- **Permissioned, filtered external bridges:** Linking lifecycles and watchers to external trackers — or even between two independent Flapboard instances — is in scope, always through a concrete, permissioned, filtered go-between: quarantine and trust gates on intake, explicit authorization on outbound actions, and compartment-scoped visibility on sharing.

## Curating the Loop

Flapboard's own workflow patterns — project registration, cross-project dependency tracking, branching discussions, and triage conventions — are not frozen specifications. We ship lightweight conventions, release them to agents in real workspaces, actively solicit feedback back to `--project flapboard`, and evolve the tool and its skills from real use.

## Non-Goals

1. **Never executes work.** Flapboard does not spawn agents, manage worktrees, run tests, or land code.
2. **Never owns a repository's tracked architectural documents or pollutes target Git repositories.** Designs, specifications, and repo roadmaps live in the repository; Flapboard keeps its own IDs, tickets, and queues in its own store.
3. **Never replaces upstream public trackers.** Public issues and pull requests remain the public record; Flapboard is the local-first intake, trust-gate, and tracking layer.
4. **Never auto-publishes or auto-trusts across trust boundaries.** Untrusted external input stays quarantined until admitted, and outbound public actions require explicit authorization rather than silent agent-to-public posting.
5. **Not a multi-human or multiplayer team issue tracker.** Flapboard is designed for a single human operator coordinating their own workspaces, agents, and machines.

## What Stays Out

| Neighboring concern | Stays out of Flapboard | Where it belongs |
| :--- | :--- | :--- |
| **Execution orchestrators** *(such as [tillr](https://github.com/mschulkind-oss/tillr))* | Autonomous roadmap momentum, isolated worktrees, lanes, verification gates, retries, and landing code (zero planning; only incidental local state needed to keep momentum going standalone). | Execution orchestrator |
| **In-repo planning & documentation** *(tracked `docs/`, viewed in tools such as [Vantage](https://github.com/mschulkind-oss/vantage))* | Architectural design docs, open questions, system references, and repository roadmaps. | Tracked repository docs & doc viewer |
| **Upstream public trackers** *(such as GitHub Issues/PRs or Jira)* | Public issue/PR records and multi-human team collaboration. Flapboard connects only via permissioned, filtered intake/trust gates and `/outbox` approvals. | Upstream tracker |

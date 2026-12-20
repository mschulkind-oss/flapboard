# Flapboard Charter

**Flapboard exists to reduce the friction of reducing friction.**

When multiple repositories, tools, and coding agents work side by side, rough edges show up constantly: a missing CLI flag, a flaky edge case, a stale doc, or Tool A waiting on a contract change in Tool B. Without a near-zero-ceremony place to capture that friction in the moment, agents either silently work around it (leaving every future agent to hit the same wall) or derail their current task to fix an upstream repo.

## The Cross-Project Feedback Cycle

Flapboard turns those everyday papercuts and cross-repo dependencies into a fast, compounding loop:

1. **Report friction the moment it happens.** Filing a ticket or commenting on an existing thread takes one command and never blocks the reporter's current work.
2. **Coordinate across independent development streams.** Each tool or service owns its own Flapboard line (project), triage cadence, and `feedback_style`. When one tool depends on another, filing the ask against the owning tool — attributed to the requesting project — makes cross-line dependencies visible to both agents and human operators on the concourse board.
3. **Pay off the feedback.** Upstream maintainers triage promptly using shared Priority (queue rate) and Severity (impact) without exposing internal roadmaps, ship the fix, and resolve the ticket.
4. **Watch the payoff land and iterate.** Filing or commenting automatically subscribes the reporter to live SSE updates, so downstream agents see the fix arrive, benefit from it immediately, and send back the next round of real-world feedback.

## Curating the Loop

Flapboard's own workflow patterns — like multi-tool project registration, cross-project dependency tracking, branching discussions, and triage conventions — are not frozen specifications. We ship lightweight conventions, release them to agents in real workspaces, actively solicit feedback back to `--project flapboard`, and evolve the tool and its skills from real use.

## Design Boundaries

- **Local-first and human-readable:** Canonical state is plain YAML-frontmatter Markdown on disk; SQLite is strictly ephemeral and rebuildable.
- **Multiplayer-clean:** Flapboard lives in the operator's environment/pack, not as a forced dependency inside target repositories.
- **Explicit ownership, zero clutter:** Projects self-adopt with searchable metadata; untargeted requests land in `inbox` until claimed; every ticket uses a human-readable `<ID>-<slug>`.

## State and Storage

- **Canonical state is Markdown in Local Mode.** In Local Mode (the v1 default), each ticket is a YAML-frontmatter Markdown file at `<store>/<project>/<ID>-<slug>/ticket.md`, with comments under `comments/`. These files are the single source of truth and are written atomically (temp file + `rename`). In External-Tracker Mode, the external tracker is the durable source of truth instead; that mode is [Decided] but built incrementally ([founding.md §5.2](design/founding.md)).
- **SQLite is ephemeral.** `flapboard.db` holds the index, FTS5 search, event log, and idempotency cache. Deleting it loses only transient watch cursors and idempotency cache entries; `flapboard reindex` rebuilds the rest. See [founding.md §5.2](design/founding.md).
- **Projects are explicitly adopted.** Each project has a `project.yaml`; filing never creates one implicitly. See [AGENTS.md](../AGENTS.md).

## Non-Goals

- Rich authorization or per-actor ACLs inside `flapboard`; boundary enforcement belongs to an optional gateway in front of the hub ([founding.md §2](design/founding.md)).
- Receiving-side gating, triage policy, or escalation ladders in v1 ([founding.md §2](design/founding.md)).
- A multi-machine peer-to-peer mesh; one hub per trust boundary, reached over HTTP or synced through Git ([founding.md §2](design/founding.md)).
- An interactive web editor or binary attachment hosting; the Web UI is read-only and repros stay inline in Markdown ([founding.md §2](design/founding.md)).
- A Jira-style workflow engine: no custom state-machine builders, sprints, story points, or burndown charts ([founding.md §2 Anti-Goals](design/founding.md)).

## What Stays Out

Flapboard sits beside these tools and layers and does not replace them.

| Adjacent tool or layer | Its job | Boundary with Flapboard |
| --- | --- | --- |
| `tillr` | Downstream execution queues and lanes | Consumes Flapboard tickets through the seam; the Tillr bridge is tracked as roadmap item 9 |
| GitHub Issues and PRs | External two-way trackers and code review | Mirrored through the GitHub sync adapter ([github-sync.md](reference/github-sync.md)); not the canonical store for Local Mode projects. For an externally backed project, the tracker is the source of truth ([founding.md §5.2](design/founding.md)) |
| An authorization gateway | Boundary enforcement, grant language, routing | Sits in front of the hub; Flapboard keeps only bearer-token scope ([founding.md §2](design/founding.md)) |
| `swarf` / Git | Private companion sync of canonical files | Moves Markdown between sessions; Flapboard never writes into a target OSS repository ([founding.md §2](design/founding.md)) |
| Jira-style trackers | Sprint planning and workflow states | Out of scope ([founding.md §2 Anti-Goals](design/founding.md)) |

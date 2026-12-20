# Flapboard Glossary

Terms used across Flapboard's code and documents. Each entry names its canonical reference. A term not listed here is defined by the document that uses it.

- **Ticket.** A unit of filed friction or work, stored as `ticket.md`, with a canonical `<PROJECT>-<N>` ID and a slug. Canonical source: [founding.md §5.3](design/founding.md).
- **Comment.** A threaded entry on a ticket, stored under `comments/`, with a per-ticket ID (`c1`, `c2`, …) and optional `parent_id`. Canonical source: [founding.md §5.3](design/founding.md).
- **Project.** A named line owned by one tool or team, adopted explicitly through `project.yaml`. Canonical source: [AGENTS.md](../AGENTS.md).
- **Inbox.** The built-in holding queue for untargeted filing. Canonical source: [founding.md §5.2](design/founding.md).
- **Store.** The on-disk directory holding canonical Markdown in Local Mode. Canonical source: [founding.md §5.2](design/founding.md).
- **Hub.** The running `flapboard serve` daemon that owns the store and the index. Canonical source: [founding.md §5.1](design/founding.md).
- **Index.** The ephemeral SQLite database (`flapboard.db`) with FTS5 search and the event log. Canonical source: [founding.md §5.2](design/founding.md).
- **Watch.** A live SSE subscription to filtered ticket events. Canonical source: [founding.md §5.3](design/founding.md).
- **Siding.** A slug-named external-facing project used for upstream feedback, accepted as an alias of `external` during the bridge release. Canonical source: [cli-siding-filter-alias.md](reference/cli-siding-filter-alias.md).
- **Trusted proxy.** A front door that sets `X-Actor` and `X-Scope-Project` headers, enabled by `--trust-actor-header`. Canonical source: [AGENTS.md](../AGENTS.md).
- **Idempotency key.** The optional `Idempotency-Key` header that deduplicates retried writes. Canonical source: [founding.md §5.4](design/founding.md).

## Boundary Exclusions

- **External trackers as the source of truth for Local Mode projects.** Flapboard does not defer to them here: in Local Mode, external trackers such as GitHub Issues are mirrored, not canonical. For an externally backed project, the external tracker is the durable source of truth. See [founding.md §5.2](design/founding.md) and [github-sync.md](reference/github-sync.md).
- **Not an authorization gateway.** Gating and grant language belong to a layer in front of the hub. See [founding.md §2](design/founding.md).
- **Not an execution queue.** Downstream queues such as `tillr` consume tickets; they are not Flapboard terms. See [charter.md](charter.md#what-stays-out).

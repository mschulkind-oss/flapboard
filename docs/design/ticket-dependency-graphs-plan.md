---
title: Ticket dependency graphs implementation notes
status: draft
stage: DESIGN
next: Complete the plan against the current tree after design approval.
depends-on: ticket-dependency-graphs.md
---

# Ticket dependency graphs implementation notes

**Status:** 2026-12-14. Seeded during design, incomplete and not a build handoff. The planner completes this after approval of the [design](ticket-dependency-graphs.md).

**Needs your ruling:** None.

- [Ticket records and board types](../../internal/model/model.go) already distinguish board-specific terminal statuses and carry `depends_on`. Terminal does not imply fulfilled.
- [Hub dependency handling](../../internal/hub/hub.go) resolves IDs, rejects direct self-links and deduplicates. The current downstream notification checks terminal states, including `wontfix`. Check every consumer of both resolution events and the attention query in the [index](../../internal/index/index.go) before changing the meaning of a wake.
- The [ticket view](../../internal/web/templates/ticket.html) already presents direct links. Keep those usable without a diagram. Check the read policy on both ends of a link before returning graph data.
- Verify preservation through old writers, alias moves and reindex before relying on any new persisted fields. The event log alone cannot preserve attribution.

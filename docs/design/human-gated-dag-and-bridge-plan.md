---
title: "Seed plan: human-gated DAG tasks, self-filing, and orchestrator bridge"
status: draft
stage: DESIGN
updated: 2026-12-20
summary: "Companion seed plan for human-gated-dag-and-bridge.md. Incomplete until expanded by a planner against the current tree."
depends-on:
  - human-gated-dag-and-bridge.md
---

# Seed plan: human-gated DAG tasks, self-filing, and orchestrator bridge

**Status:** 2026-12-20 — seeded during design; not a hand-off, and incomplete until expanded by a planner against the current tree.

**Precedence:** [`human-gated-dag-and-bridge.md`](human-gated-dag-and-bridge.md) wins on all behavior and architectural decisions. Do not build directly from this seed.

## Surfaces & Notes Surfaced During Design

1. **Request model & atomic response write path (`internal/model`, `internal/store`, `internal/hub`):**
   - Extend request type validation to accept `action` alongside `decision` and `approval`, and outcomes `completed` and `declined` for `action`.
   - Implement the pure `decideRequestTransition(reqType, outcome, keepOpen)` helper and apply any resulting status change inside the same store mutex hold as writing `responses/<ulid>.yaml` and the comment file.
   - Check how existing `request_routes_test.go` and `request_redaction_test.go` assert `409 request_unfulfilled` and update only where the atomic transition supersedes two-step resolution.

2. **Derived JSON fields & SSE event (`internal/index`, `internal/server`):**
   - Compute `self_filed` (project of `requester` or `reporter` equals ticket `project`) and `all_dependencies_fulfilled` on ticket and graph JSON projections.
   - Emit additive `ticket.response_recorded` on the pub/sub bus and SSE stream.
   - Check `human_rank` storage: decide during planning whether `human_rank` belongs in `ticket.md` frontmatter (canonical, skew-safe) with an indexed column in SQLite.

3. **CLI parity (`internal/cli`):**
   - Extend `flapboard file --request` help/validation for `action` and `flapboard comment --response` for `completed | declined` plus `--keep-open`.
   - Add `flapboard attention --human` and `flapboard list --requests` / `--self-filed` (matching `Needs You` ordering).

4. **Web UI (`internal/web`, `frontend/`):**
   - Add `Needs You` view-model slice to `/v1/ui/board` (all readable projects) and project views (scoped to that project).
   - Render the **Needs You** strip near the top of the Concourse and project pages, calm `self-filed` badge, priority/rank controls, and one-click type-appropriate buttons (**Answer & Resolve**, **Approve**, **Mark Done**, **Comment**, **Refuse / Won't Do**).
   - Add Playwright E2E coverage in `frontend/e2e/` for both Light and Dark themes.

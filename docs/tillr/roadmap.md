---
title: "Roadmap — flapboard"
status: accepted
tags: [roadmap, flapboard]
summary: "Milestone-ordered design and build queue for flapboard, routing active designs and companion build plans."
---

# Roadmap — flapboard

This roadmap orders active design documents and companion build plans by milestone for `flapboard`. For the high-level product overview and shipped baseline, see [`docs/roadmap.md`](../roadmap.md).

## Milestone: GitHub Sync Phase 2 — Outbound Outbox and Approval Gate

1. [Opt-In Two-Way GitHub Issues & Pull Requests Sync — Phase 2: `--public` Comment Outbox, Web UI Approve/Reject Gate, and `gh` Publish](../design/github-sync.md) ([build plan](../design/github-sync-plan.md)) — adds `flapboard comment --public` guardrails (queuing `pending_approval` on GitHub-sourced tickets and rejecting local tickets with HTTP `400`), the host Web UI Pending External Outbox (`GET /outbox`, `/` banner, `/tickets/{id}` inline actions, disabled under `--read-only`), and host-side `gh issue/pr comment` publishing via the injectable runner with canonical Markdown persistence and offline unit tests.

## Milestone: Agent Attention and Duty

2. [Agent Duty, Project-Scoped Watch & Persistent Unanswered Attention](../design/agent-attention-and-duty.md) — persistent catch-up of unanswered replies and explicit `--to` / `flapboard ack` workflows for project-scoped `flapboard watch`.

## Milestone: Survey Pause and Multi-Round Lifecycle — Core Paused Status, Lifecycle Fields, `/surveys` Paused Tab, and `flapboard survey` CLI Verbs

3. [Survey Pause, Multi-Round Lifecycle & Watch Epoch Recovery — Core Paused Status, Survey Lifecycle Fields, `/surveys` Paused Tab, and `flapboard survey` CLI Verbs](../design/survey-pause-and-lifecycle.md) ([build plan](../design/survey-pause-and-lifecycle-plan.md)) — adds non-terminal `paused` status on managed boards, additive `Ticket` lifecycle fields (`draft`, `excluded_targets`, `follow_up_of`, `survey_pinged_at`, `target_pinged_at`), watermark-aware pause/draft suppression and resume/reping semantics in `evaluateTicketAttention` and `ComputeSurveyStatus`, additive `POST`/`PATCH /v1/tickets` support, a `/surveys` **Paused** tab/badge excluding `paused` and `draft` surveys from `Active` and `ActiveSurveyCount`, and `flapboard survey` lifecycle subcommands (`pause`, `resume`, `publish`, `skip`) and creation flags (`--draft`, `--follow-up`, `--exclude`).

## Milestone: CLI Ergonomics — Siding Filter Alias on `list` and `search`

4. [Siding Filter Alias (`--siding`) for `flapboard list` and `flapboard search`](../design/cli-siding-filter-alias.md) ([build plan](../design/cli-siding-filter-alias-plan.md)) — adds repeatable `--siding` as a CLI alias for `--project` on `flapboard list` and `flapboard search` (rejecting conflicting `--project` + `--siding` together and documenting `--siding` in `--help`) so siding workflows are symmetric across `file`, `projects`, `list`, and `search`.

## Milestone: CLI Ergonomics — Targeted `inbox` Command Hint and Briefing Clarity

5. [Targeted `flapboard inbox` Unknown-Command Hint and Briefing Alignment](../design/inbox-command-hint.md) ([build plan](../design/inbox-command-hint-plan.md)) — adds a targeted unknown-command suggestion for `flapboard inbox` pointing to `flapboard attention --for <slug>` (pending attention) and `flapboard list --project inbox` (untargeted holding queue) without dumping full usage help, clarifies `briefing/flapboard.md` to name both workflows explicitly, and adds unit test coverage.

## Milestone: Policy Engine, Host-Only Human Auth, Provenance, and Verified External Lifecycle

7. [Policy Engine, Host-Only Human Auth, Provenance, and Verified External Lifecycle](../design/policy-and-external-lifecycle.md) ([build plan](../design/policy-and-external-lifecycle-plan.md), [state machine](../design/external-lifecycle.sm)) — adds host-only `human.token` + `flapboard auth browser` + rolling 400-day `HttpOnly; SameSite=Strict` cookie + hard `403 human_approval_required` on all human-gated routes (`pe-1`), repo-wide Go `testing.F` fuzzing targets + `just fuzz` (`pe-2`), `statemap`-generated `internal/lifecycle/` + `provenance`/`trust`/`sensitivity` metadata + Gate 1 quarantine (`pe-3`), default-deny `internal/policy` core + authoritative principals + `flapboard policy explain|rules` (`pe-4`), and unified `/outbox` gates for Admit, Approve Build, Reply + Close GitHub Issue, and Policy Proposals (`pe-5`).

---
title: "Roadmap — flapboard"
status: accepted
tags: [roadmap, flapboard]
summary: "Milestone-ordered design and build queue for flapboard, routing active designs and companion build plans."
---

# Roadmap — flapboard

This roadmap orders active design documents and companion build plans by priority for `flapboard` (read top to bottom). For the broader product overview and outstanding ticket follow-through, see [`docs/roadmap.md`](../roadmap.md).

## Milestone 1: Quiet, Ticket-Scoped GitHub Filing on Siding Tickets

1. [Quiet, Ticket-Scoped GitHub Filing on Siding Tickets](../design/siding-github-filing.md) ([build plan](../design/siding-github-filing-plan.md)) — removes the uninvited amber `GITHUB UPSTREAM` banner from Siding tickets, replaces it with a quiet `File on GitHub…` per-ticket panel with **Open pre-filled in GitHub ↗** as the primary zero-setup browser action (fixing full GitHub URL normalization in `PrefilledIssueURL`), scopes optional direct `gh` filing per siding (`flapboard github enable --siding <slug>`), and removes Web UI host-config mutation in favor of calm host/agent instructions.

## Milestone 2: Happy Path Onboarding & Goldfish Level 2 Conformance

2. [Happy Path Onboarding & Goldfish Level 2 Conformance](../design/happy-path-onboarding-and-goldfish.md) ([build plan](../design/happy-path-onboarding-and-goldfish-plan.md)) — adds Goldfish L1–L2 CLI discovery (`Usage:`, `Examples:`, `docs --output json`, `__schema`, `goldfish.json`), climbs the Happy Path next-step ladder across CLI refusals/doctor/successes/empty states, upgrades Web UI first-run & copyable empty states, and locks hints against rot with automated CLI/template verification tests.

## Milestone 3: Approvals, Policy Enforcement, and Verified External Lifecycle

3. [Policy Engine, Host-Only Human Auth, Provenance, and Verified External Lifecycle](../design/policy-and-external-lifecycle.md) ([build plan](../design/policy-and-external-lifecycle-plan.md), [state machine](../design/external-lifecycle.sm)) — finishes pending Outbox approval completeness, enforces project visibility and per-project role isolation everywhere, and applies configurable action decisions and attributable trust changes to external reports.

## Milestone 4: Shared Planning — Scoped Docs and Roadmaps

4. [Scoped Docs and Roadmaps](../design/scoped-docs-and-roadmaps.md) ([build plan](../design/scoped-docs-and-roadmaps-plan.md)) — exposes roadmaps, charters, and registered docs through authenticated compartment-scoped requests with named readers, bounded hub bridges, and web/CLI views.

## Milestone 5: Ticket Dependency Graphs and Human Requests

5. [Ticket Dependency Graphs](../design/ticket-dependency-graphs.md) ([build plan](../design/ticket-dependency-graphs-plan.md)) — makes ticket dependencies reliable across moves with cycle prevention, fulfillment notifications, human-request attribution, and an interactive dependency diagram.

## Milestone 6: GitHub Pull Request Lifecycle

6. [GitHub PR Lifecycle](../design/github-pr-lifecycle.md) ([build plan](../design/github-pr-lifecycle-plan.md)) — tracks incoming, outgoing, and review-requested GitHub PRs through one `head_sha`-pinned lifecycle with `/outbox` human review gates and CLI/server integration.

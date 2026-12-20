---
title: "Roadmap — flapboard"
status: accepted
tags: [roadmap, flapboard]
summary: "Milestone-ordered design and build queue for flapboard, routing active designs and companion build plans."
---

# Roadmap — flapboard

This roadmap orders active design documents and companion build plans by priority for `flapboard` (read top to bottom). For the broader product overview and outstanding ticket follow-through, see [`docs/roadmap.md`](../roadmap.md).

## Milestone 0: Vite + React + Storybook Web UI & Design System

0. [Vite + React + Storybook Web UI & Design System](../design/vite-react-storybook-web-ui.md) ([build plan](../design/vite-react-storybook-web-ui-plan.md)) — replaces embedded Go `html/template` pages with a Vantage-style Vite + React + TypeScript SPA (`web/dist` gitignored on `main`, `just build`/`just dev`/`just release`), a formal `DESIGN.md` design system, and an interactive Storybook (`just storybook`) audit workbench.

## Milestone 1: Approvals, Policy Enforcement, and Verified External Lifecycle

1. [Policy Engine, Host-Only Human Auth, Provenance, and Verified External Lifecycle](../design/policy-and-external-lifecycle.md) ([build plan](../design/policy-and-external-lifecycle-plan.md), [state machine](../design/external-lifecycle.sm)) — finishes pending Outbox approval completeness, enforces project visibility and per-project role isolation everywhere, and applies configurable action decisions and attributable trust changes to external reports.

## Milestone 2: Shared Planning — Scoped Docs and Roadmaps

2. [Scoped Docs and Roadmaps](../design/scoped-docs-and-roadmaps.md) ([build plan](../design/scoped-docs-and-roadmaps-plan.md)) — exposes roadmaps, charters, and registered docs through authenticated compartment-scoped requests with named readers, bounded hub bridges, and web/CLI views (`dr-1` through `dr-6` landed; `dr-7` CLI verbs remain).

## Milestone 3: Ticket Dependency Graphs and Human Requests

3. [Ticket Dependency Graphs](../design/ticket-dependency-graphs.md) ([build plan](../design/ticket-dependency-graphs-plan.md)) — makes ticket dependencies reliable across moves with cycle prevention, fulfillment notifications, human-request attribution, and an interactive dependency diagram.

## Milestone 4: Unified Web UI AppShell and Persona Flow Alignment

4. [Flapboard Web UI stays a read-and-approve board with one unified AppShell](../design/web-ui-persona-flow-decisions.md) ([build plan](../design/web-ui-persona-flow-decisions-plan.md)) — converges all seven React SPA routes onto one unified `AppShell` (live project and pending Outbox counts, `aria-current="page"`, React Router `<Link>` navigation keeping SSE alive, and 3-state `auto`/`light`/`dark` theme under `flapboard-theme`), deletes `TicketShell`, surfaces calm CLI-only `CmdCopy` hints on `/surveys`, `/roadmap`, and `/`, and aligns [`user-stories-first-time-and-boards.md`](../design/user-stories-first-time-and-boards.md) to the canonical four operator personas.

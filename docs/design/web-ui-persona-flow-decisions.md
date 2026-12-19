---
title: "Flapboard Web UI stays a read-and-approve board with one unified AppShell"
status: accepted
stage: DECIDED
next: "Unify AppShell (deleting TicketShell), add CLI command hints on /surveys and /roadmap, and align user-stories personas."
tags: [design, web-ui, ux, personas]
summary: "Settles six post-cutover React SPA product decisions: one unified AppShell with live counts and 3-state theme, CLI-only writes for surveys/roadmaps/ticket filing, 1280x800 above-the-fold acceptance gate, and canonical four-persona alignment."
---

# Flapboard Web UI stays a read-and-approve board with one unified AppShell

**Status:** 2026-12-19. All six rulings accepted; implementation not yet built. Verified against `main` at `5ff5589`.

> **In short.** All seven React SPA routes converge on one unified `AppShell` (deleting `TicketShell`). Browser mutations remain narrowly scoped to `/outbox` (plus existing `/feedback` and siding GitHub filing), while surveys, roadmap approvals, and general ticket filing stay on the CLI with copyable `CmdCopy` hints.

**Why it matters.** Unifying `AppShell` eliminates the cross-route Dark/Light theme split, keeps the live SSE connection open across sidebar clicks, and gives every route live project/outbox counts and `aria-current="page"`. Naming the CLI-only boundaries directly on `/surveys`, `/roadmap`, and `/` removes dead ends without expanding browser actor-impersonation complexity.

**The shape.** One `AppShell` component owning navigation, counts, and theme across all seven routes, backed by a `1280×800` above-the-fold layout gate and one canonical four-persona cast across UX docs.

**Cost.** Deletes `TicketShell` and updates `AppShell` stories and tests. Forecloses browser-side survey responses, roadmap approvals, and general ticket filing until a future host-auth use case justifies them.

**Start at [§1 Unified Navigation Shell](#1-unified-navigation-shell)** — the architecture rules every route follows.

**Needs your ruling:** None (0 open questions).

**Reads with:** [`web-ui-persona-flow-audit.md`](../audits/web-ui-persona-flow-audit.md) (source walkthrough of all seven React SPA routes), [`dense-operator-web-ui/README.md`](../reference/dense-operator-web-ui/README.md) (canonical four-persona definitions and dense-operator contracts), [`user-stories-first-time-and-boards.md`](user-stories-first-time-and-boards.md) (narrative workflows to align to the four operator personas).

---

## 1. Unified Navigation Shell

All seven SPA routes (`/`, `/tickets/:id`, `/sidings`, `/surveys`, `/outbox`, `/roadmap`, `/feedback`) render inside a single unified `AppShell` component, and `TicketShell` is deleted ([OQ-2](#OQ-2)):

- **Live sidebar state:** `AppShell` displays per-project open/total counts and the pending Outbox badge count on every route.
- **Client-side routing:** Sidebar navigation links use React Router `<Link>` components with `aria-current="page"` on the active route so switching pages never drops the `/v1/events` SSE stream.
- **Consistent 3-state theme control:** `AppShell` owns the `auto` / `light` / `dark` selector persisted under `flapboard-theme`, eliminating the Light-on-ticket / Dark-elsewhere split.
- **Single `<main>` landmark:** `AppShell` provides the sole `<main className="ds-main">` landmark; page components render `<div className="ds-page">` inside it.

## 2. Browser Write Boundaries vs. CLI Workflows

Browser mutations remain concentrated in `/outbox` (host-signed human approval sessions), `/feedback` (self-feedback), and siding ticket upstream filing. Three workflows stay CLI-only and explicitly state so in the SPA with copyable `CmdCopy` commands:

- **Survey responses (`/surveys`):** Stay CLI-only ([OQ-1](#OQ-1)). `/surveys` displays a calm read-only hint with a copyable `flapboard comment <ID> --as project:<slug>/agent --body "..."` command instead of a browser response form.
- **Roadmap version approvals (`/roadmap`):** Review in the SPA, approve on the CLI ([OQ-3](#OQ-3)). `/roadmap` displays a copyable `flapboard roadmap-version verify` / `publish` command rather than a browser approval button.
- **General ticket filing (`/`):** Stay CLI-only ([OQ-4](#OQ-4)). The Concourse board keeps pure triage chrome and surfaces copyable `flapboard adopt` / `flapboard file` commands in the empty state and command hints.

### Pure vs. Effectful Split & One-Writer Rules

- **Server (`internal/server/`):** Single authoritative owner of canonical store reads, policy enforcement, and authenticated browser mutations. Host-only configuration (`config.yaml`) is never mutated from the Web UI.
- **Client (`frontend/src/`):** Pure projection of `/v1/ui/*` JSON and `/v1/events` SSE updates plus local view state (`localStorage` theme preference, filter inputs, sidebar collapse). `AppShell` is the single owner of navigation, counts, active-route state, and theme toggling.

## 3. Layout Gate & Canonical Personas

- **Primary above-the-fold acceptance gate (`1280×800`):** Above-the-fold placement—including 3–5 pending Outbox approval rows and prominent Dependencies visibility—is gated at `1280×800` ([OQ-5](#OQ-5)), while `0px` horizontal overflow remains enforced across `1280×800`, `1440×900`, `1920×1080`, and `390×844` in Dark and Light themes.
- **Canonical four-persona cast:** [`dense-operator-web-ui/README.md`](../reference/dense-operator-web-ui/README.md#persona-definitions) defines the canonical four personas—Maya (Fleet Operator), Sam (Project Maintainer), Priya (Host Human Approver), and Derek (Scoped Consumer & Reader)—and [`user-stories-first-time-and-boards.md`](user-stories-first-time-and-boards.md) is aligned to match them ([OQ-6](#OQ-6)).

## 4. What Done Looks Like

1. `TicketShell` is deleted; all seven routes render inside unified `AppShell` with live sidebar counts, `aria-current="page"`, React Router links, and a 3-state `auto`/`light`/`dark` toggle (`just frontend-check` + `just storybook-build` pass).
2. `/surveys`, `/roadmap`, and `/` clearly identify their CLI-only write paths with copyable `CmdCopy` commands.
3. `1280×800` renders Outbox pending approvals and Ticket Dependencies above the fold with `0px` overflow across all 56 route×viewport×theme checks.
4. [`user-stories-first-time-and-boards.md`](user-stories-first-time-and-boards.md) aligns Maya and Priya to [`dense-operator-web-ui/README.md`](../reference/dense-operator-web-ui/README.md#persona-definitions).

---

## Decision Ledger

| ID | Decision | Date | Governing Section |
|---|---|---|---|
| **OQ-1** | **A — Keep survey responses on the CLI.** `/surveys` stays read-only and shows a copyable `flapboard comment` command; avoids browser actor-impersonation complexity. | 2026-12-19 | [§2 Browser Write Boundaries vs. CLI Workflows](#2-browser-write-boundaries-vs-cli-workflows) |
| **OQ-2** | **A — Converge on one unified `AppShell` and delete `TicketShell`.** All seven routes share live counts, `aria-current="page"`, React Router links, and 3-state Auto/Light/Dark theme toggle. | 2026-12-19 | [§1 Unified Navigation Shell](#1-unified-navigation-shell) |
| **OQ-3** | **A — Review roadmaps in the SPA, approve on the CLI.** Keeps browser mutations narrowly scoped to `/outbox` while surfacing copyable CLI approval commands on `/roadmap`. | 2026-12-19 | [§2 Browser Write Boundaries vs. CLI Workflows](#2-browser-write-boundaries-vs-cli-workflows) |
| **OQ-4** | **A — Keep general ticket filing on the CLI.** Preserves workspace attribution and keeps `/` pure triage chrome with copyable `flapboard adopt`/`file` commands. | 2026-12-19 | [§2 Browser Write Boundaries vs. CLI Workflows](#2-browser-write-boundaries-vs-cli-workflows) |
| **OQ-5** | **A — Gate above-the-fold placement at `1280×800`.** Matches [`dense-operator-web-ui/README.md`](../reference/dense-operator-web-ui/README.md) and guarantees 13-inch laptop operators never scroll past static summaries. | 2026-12-19 | [§3 Layout Gate & Canonical Personas](#3-layout-gate--canonical-personas) |
| **OQ-6** | **A — Align user stories to the dense-operator personas.** Maya, Sam, Priya, and Derek from [`dense-operator-web-ui/README.md`](../reference/dense-operator-web-ui/README.md#persona-definitions) are the single canonical cast. | 2026-12-19 | [§3 Layout Gate & Canonical Personas](#3-layout-gate--canonical-personas) |

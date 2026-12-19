---
title: "Should Flapboard's Web UI stay a read-and-approve board, or take on browser writes?"
status: in-review
stage: DESIGN
next: "Rule OQ-1 through OQ-6 so shell convergence and browser-action scope can ship."
tags: [design, web-ui, ux, personas]
summary: "Settles six open product and UX questions surfaced by the post-cutover React SPA audit: unified navigation shell, browser-side survey/roadmap/ticket actions, primary above-the-fold viewport gate, and canonical persona definitions."
---

# Should Flapboard's Web UI stay a read-and-approve board, or take on browser writes?

**Status:** 2026-12-19. Nothing built for the open questions below; the non-controversial audit findings are queued separately. Audited against `main` at `3f3cafa`.

> **In short.** Flapboard's React SPA now serves all seven routes, but the post-cutover audit exposed two diverging navigation shells and four product-boundary questions about which workflows belong in the browser versus the CLI. Settling six rulings unblocks shell convergence and locks the Web UI's write surface.

**Why it matters.** Today, six routes use `AppShell` (no live counts, two-state Light/Dark theme) while `/tickets/:id` uses `TicketShell` (live counts, three-state Auto/Light/Dark), so a user on a light OS with `auto` saved sees Light on ticket pages and Dark everywhere else. Meanwhile, three views (`/surveys`, `/roadmap`, `/`) leave readers unsure whether they are read-only by design or missing controls.

**The shape.** One unified navigation shell across all seven routes, paired with explicit read-only versus browser-mutation boundaries for surveys, roadmaps, and ticket filing, verified against one canonical viewport gate and one canonical persona set.

**Cost.** Converging the shell deletes `TicketShell` and requires updating `AppShell` stories and tests. Keeping surveys, roadmaps, and ticket filing on the CLI forecloses in-browser submission until a future host-auth gate justifies it.

**Start at [Open Questions](#open-questions)** — every ruling lives there with its walkthrough, options, and leaning.

**Needs your ruling:** [OQ-1](#OQ-1), [OQ-2](#OQ-2), [OQ-3](#OQ-3), [OQ-4](#OQ-4), [OQ-5](#OQ-5), [OQ-6](#OQ-6).

**Reads with:** [`web-ui-persona-flow-audit.md`](../audits/web-ui-persona-flow-audit.md) (source walkthrough of all seven React SPA routes), [`dense-operator-web-ui.md`](dense-operator-web-ui.md) (persona definitions and dense-operator contracts), [`user-stories-first-time-and-boards.md`](user-stories-first-time-and-boards.md) (first-time and multi-project narrative workflows).

---

## Scope & Component Boundaries

The post-cutover audit ([`web-ui-persona-flow-audit.md`](../audits/web-ui-persona-flow-audit.md)) separated mechanical UX defects (empty-store onboarding, outbox ordering, ticket header de-cluttering, survey links, roadmap document viewing, feedback notices) from six product decisions that only the owner can settle. The mechanical fixes are already queued for build; this document owns only the six product decisions and the shell-convergence work parked behind them.

### Pure vs. Effectful Split & One-Writer Rules

- **Server (`internal/server/`):** Single authoritative owner of canonical store reads, policy enforcement, and any authenticated browser mutations (such as Outbox approvals). Host-only configuration (`config.yaml`) is never mutated by the Web UI; host-admin tasks always render copyable CLI commands (`CmdCopy`).
- **Client (`frontend/src/`):** Pure projection of `/v1/ui/*` JSON and `/v1/events` SSE updates plus local view state (theme preference in `localStorage`, filter inputs, sidebar collapse). One navigation shell component owns the sidebar, live counts, active-route highlighting (`aria-current="page"`), and theme selector.

### What Done Looks Like

Once all six questions below are ruled:

1. Every route (`/`, `/tickets/:id`, `/sidings`, `/surveys`, `/outbox`, `/roadmap`, `/feedback`) follows the ruled shell, theme, and read-vs-write contract with `0px` horizontal overflow across `1280×800`, `1440×900`, `1920×1080`, and `390×844` in Dark and Light themes.
2. Any workflow kept on the CLI states so plainly on the page and provides a copyable `CmdCopy` command rather than looking like a broken control.
3. [`dense-operator-web-ui.md`](dense-operator-web-ui.md) and [`user-stories-first-time-and-boards.md`](user-stories-first-time-and-boards.md) agree on the canonical persona names and roles.

---

## Open Questions

1. 💬 **OQ-1: Should `/surveys` stay read-only with CLI response instructions, or allow responding in the browser?**

   Sam opens `/surveys` after a cross-project survey pings his repo. He clicks the survey row, sees the progress bar and existing responses, and looks for a way to submit his project's answer. Today `/surveys` shows responses in a collapsed table with no response button and no note saying responses happen through `flapboard comment`, so Sam cannot tell whether browser responses are unimplemented or intentionally CLI-only. That forces a choice between keeping survey responses on the CLI (where agent and project identity are explicit) or adding a browser response action gated by host human authentication.

   - **A — Keep responding on the CLI and say so on `/surveys`.** Sam sees a calm read-only hint with a copyable `flapboard comment <ID> --as project:<slug>/agent --body "..."` command; no new browser write path or project-impersonation UI is needed.
   - **B — Add a browser response form gated like `/outbox`.** Sam (when unlocked via `flapboard auth browser`) can submit a response directly from `/surveys`, at the cost of adding a new authenticated mutation route and choosing which actor/project identity a human browser session submits under.

   <!-- vantage: question id=OQ-1 leaning="A (Keep responding on the CLI) — survey responses are project-attributed agent/maintainer replies and keeping writes on the CLI avoids browser actor-impersonation complexity." -->

   _Leaning:_ A (Keep responding on the CLI) — survey responses are project-attributed agent/maintainer replies and keeping writes on the CLI avoids browser actor-impersonation complexity.

   **Answer:**
   > _(empty — fill in when decided)_

2. 💬 **OQ-2: Should all seven pages converge on one unified navigation shell (`AppShell`), deleting `TicketShell`?**

   Maya triages the board on `/` and clicks a ticket to open `/tickets/:id`. Today six routes render `AppShell` (static links with no pending counts, no `aria-current`, full-page `<a href>` navigation, and a two-state Light/Dark toggle) while `/tickets/:id` renders `TicketShell` (live project and pending counts, `aria-current` on most links, and a three-state Auto/Light/Dark toggle). On a light OS with `auto` saved, Maya sees a Light ticket page and Dark everywhere else, and switching tabs drops the live SSE connection. This forces a choice between folding `TicketShell`'s live counts, router links, and three-state theme control into `AppShell` or intentionally maintaining two distinct shells.

   - **A — Converge on one unified `AppShell` and delete `TicketShell`.** Every route shares the same sidebar with live project/outbox counts, `aria-current="page"`, client-side router links that keep SSE alive, and one consistent Auto/Light/Dark theme toggle.
   - **B — Keep both shells and document why.** Ticket pages keep their richer sidebar while list pages keep the lighter static sidebar, at the cost of ongoing theme/nav divergence and duplicate shell maintenance.

   <!-- vantage: question id=OQ-2 leaning="A (Converge on one unified AppShell) — eliminates the cross-route theme split, keeps SSE connected across nav clicks, and matches the single-shell contract." -->

   _Leaning:_ A (Converge on one unified AppShell) — eliminates the cross-route theme split, keeps SSE connected across nav clicks, and matches the single-shell contract.

   **Answer:**
   > _(empty — fill in when decided)_

3. 💬 **OQ-3: Should `/roadmap` stay review-only in the SPA, or add browser-side roadmap version approval?**

   Sam opens `/roadmap` to inspect a newly synced audience roadmap version before sharing it with downstream consumers. He sees the verification badge and publication metadata, and looks for an Approve or Publish button. Today `/roadmap` has no approval button—the code comments say "Read-only by design", but the page only renders a read-only Notice when the entire hub runs in `--read-only` mode, leaving Sam unsure how to approve a version. That forces a choice between keeping roadmap approval on the CLI (with a copyable command on `/roadmap`) or adding an authenticated browser approval control.

   - **A — Review in the SPA, approve on the CLI.** `/roadmap` explicitly notes that approval happens via CLI and displays a copyable `flapboard roadmap-version verify` / `publish` command; browser write authority remains concentrated in `/outbox`.
   - **B — Add an Outbox-gated browser approval button on `/roadmap`.** Unlocked human sessions can approve/publish roadmap versions directly in the browser, at the cost of extending browser mutation handling beyond `/outbox`.

   <!-- vantage: question id=OQ-3 leaning="A (Review in the SPA, approve on the CLI) — keeps browser mutations narrowly scoped to /outbox while making the CLI approval command one click away." -->

   _Leaning:_ A (Review in the SPA, approve on the CLI) — keeps browser mutations narrowly scoped to /outbox while making the CLI approval command one click away.

   **Answer:**
   > _(empty — fill in when decided)_

4. 💬 **OQ-4: Should general ticket filing stay CLI-only, or should `/` add a browser "File a ticket" form?**

   Maya finishes reviewing the Concourse board on `/` and wants to file a cross-project bug against another repo. She scans the top bar and filter bar for a "New ticket" button. Today the SPA has no general filing form—only `/feedback` (for Flapboard self-feedback) and siding ticket pages (for upstream GitHub filing) have composers—and `/` never tells a human that filing is a CLI workflow. That forces a choice between keeping ticket creation CLI-only (with clear copyable commands) or opening a browser filing form.

   - **A — Keep general filing on the CLI and show copyable commands.** `/` stays a calm, read-focused operator board with a copyable `flapboard file` command in the empty state and help/command drawer; every ticket keeps explicit agent/project attribution from the workspace that filed it.
   - **B — Add a browser "File a ticket" form on `/`.** Humans can file tickets from any browser session without a terminal, at the cost of defining browser-side actor/project authorization and adding form chrome to the highest-density triage view.

   <!-- vantage: question id=OQ-4 leaning="A (Keep general filing on the CLI) — preserves workspace attribution and keeps the Concourse board pure triage chrome." -->

   _Leaning:_ A (Keep general filing on the CLI) — preserves workspace attribution and keeps the Concourse board pure triage chrome.

   **Answer:**
   > _(empty — fill in when decided)_

5. 💬 **OQ-5: Should `1280×800` or `1440×900` be the primary above-the-fold acceptance gate?**

   Priya opens `/outbox` and `/tickets/:id` on a laptop screen to approve pending items and inspect dependencies without scrolling. [`dense-operator-web-ui.md`](dense-operator-web-ui.md#2-four-personas-anchor-what-belongs-above-the-fold-on-all-seven-pages) defines *above the fold* as `1280×800`, while the audit request also asked to verify `1440×900`. Tightening layouts to guarantee 3–5 pending Outbox rows and Dependencies visibility at `1280×800` requires more aggressive header/summary compression than gating at `1440×900`. That forces a choice on which viewport is the hard acceptance gate.

   - **A — Gate above-the-fold placement at `1280×800`.** Every primary table and Outbox approval band fits comfortably on a 13-inch laptop (and has extra breathing room at `1440×900` and `1920×1080`), at the cost of keeping top summaries compact.
   - **B — Gate above-the-fold placement at `1440×900` (and keep `1280×800` overflow-only).** Allows taller summary bands above primary tables on large monitors, at the cost of pushing the first Outbox approval rows below the fold on `1280×800` laptops.

   <!-- vantage: question id=OQ-5 leaning="A (Gate at 1280x800) — matches the dense-operator design doc and guarantees laptop operators never scroll past static summaries." -->

   _Leaning:_ A (Gate at 1280x800) — matches the dense-operator design doc and guarantees laptop operators never scroll past static summaries.

   **Answer:**
   > _(empty — fill in when decided)_

6. 💬 **OQ-6: Which persona definitions are canonical across Flapboard's UX docs?**

   An agent or designer auditing a page reads both [`dense-operator-web-ui.md`](dense-operator-web-ui.md#21-persona-definitions) and [`user-stories-first-time-and-boards.md`](user-stories-first-time-and-boards.md) to check who uses each route. Today the two documents contradict each other: the dense-operator design doc defines Maya as the Fleet Operator and Priya as the Host Human Approver who approves Outbox gates in the browser, whereas the user-stories doc uses Maya as a maintainer filing across four projects and Priya as an upstream maintainer *agent* using the CLI. That forces a choice on which persona set is canonical so future audits and stories do not talk past each other.

   - **A — Align the user-stories doc to the dense-operator design doc's four personas.** Maya (Fleet Operator), Sam (Project Maintainer), Priya (Host Human Approver), and Derek (Scoped Consumer & Reader) become the single canonical cast across all docs.
   - **B — Keep the user-stories cast and update the dense-operator design doc.** Narrative stories stay untouched, while the dense-operator persona matrix and priority weightings are rewritten to match the stories.
   - **C — Keep both separate and rename the overlapping characters in the user-stories doc.** Both documents remain valid without sharing names that mean different roles.

   <!-- vantage: question id=OQ-6 leaning="A (Align user stories to dense-operator personas) — the four weighted operator personas are already confirmed and anchor all seven Web UI routes." -->

   _Leaning:_ A (Align user stories to dense-operator personas) — the four weighted operator personas are already confirmed and anchor all seven Web UI routes.

   **Answer:**
   > _(empty — fill in when decided)_

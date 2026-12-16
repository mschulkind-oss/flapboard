---
title: "Happy Path Onboarding & Goldfish Level 2 Conformance"
status: accepted
stage: DECIDED
owner: mschulkind
next: "Implement hp-1 through hp-4 per companion build plan."
reads-with:
  - ./happy-path-onboarding-and-goldfish-plan.md
  - ./siding-github-filing.md
  - ./user-stories-first-time-and-boards.md
---

# Happy Path Onboarding & Goldfish Level 2 Conformance

**Status:** 2026-12-16 — Settled design brief (`impeccable` `onboard`/`operate` × Happy Path Principle × Goldfish L2 audit). Ready to build.

> **In short.** Eliminate dead ends across both agent CLI interactions and human Web UI views by pairing contextual, copy-ready Happy Path next steps with Goldfish Level 2 self-teaching discovery (`Usage:`, `Examples:`, `docs --output json` / `__schema`) and automated anti-rot hint tests.

## Problem

1. **Goldfish Level 2 audit gaps on `./flapboard` (3/6 L1–L2 passed, 3/3 `--good-citizen` passed):**
   - `l1-help-usage`: `--help` omits a `Usage:` line.
   - `l1-help-examples`: `--help` omits an `Examples:` section with ≥2 concrete runnable invocations.
   - `l2-discovery-json`: no `flapboard docs [--output json]` or `flapboard __schema` machine-readable command discovery surface.
2. **Agent / CLI dead ends:**
   - Unknown/unadopted project errors (`project "<slug>" not found`), auth/hub failures (`401`/`403`/`404`/connection refused), and `flapboard doctor` failures print the problem without the exact repair command or owner handoff.
   - Setup/lifecycle successes (`init`, `adopt`, `move`) and empty queries (`list`, `search`, `projects`, `surveys`) end without pointing forward to the likely next command.
3. **Web UI dead ends:**
   - A brand-new hub (`0` adopted projects) and a filtered-out search on `/` both show the same bare *"No incoming tickets match the current filter"* text, with no first-run guidance and no 1-click **Clear filters** button.
   - Empty states on `/sidings`, `/surveys`, `/outbox`, and upcoming `/roadmap` lack click-to-copy buttons, pre-filled project slugs, or clear "what happens next" explanations.
   - `--read-only` and unauthenticated human-auth refusals need calm, explicit reasons and exact host commands (`flapboard auth browser`, serving without `--read-only`).
4. **Hint rot risk:** No automated test currently verifies that every `flapboard <subcommand> ...` command appearing in CLI error hints, `doctor` output, and Web UI templates actually parses against the live CLI.

## Settled Decisions

### D-HP1: Goldfish Level 2 Self-Teaching CLI Floor
- `flapboard --help` includes a curated `Usage:` header, daily commands in task order, an `Examples:` section with ≥2 runnable commands, and a pointer to `flapboard docs`.
- `flapboard docs [--output json | --json]` and `flapboard __schema` emit the complete command index / machine-readable schema from the live command definitions with zero side effects and zero ANSI escapes when piped.
- Ship `goldfish.json` so `goldfish check ./flapboard --level 2 --good-citizen` passes cleanly.

### D-HP2: Next-Step Ladder on Every CLI Refusal, Doctor Check, Success, and Empty State
- Climb the Happy Path ladder (1: do it when safe/undoable; 2: one copyable command; 3: exact context-specific instructions distinguishing host daemon vs. `FLAPBOARD_AUTH=proxy` vs. `FLAPBOARD_TOKEN_FILE`; 4: name the owner when the caller cannot self-grant).
- **Script-safe separation:** Keep `stdout` strictly machine-clean (`--json`, `flapboard file`'s `<ID>-<slug>`); emit human/agent forward pointers on `stderr` (and structured `hint` fields on JSON error responses).
- **Additive & backwards-compatible:** All new CLI verbs, flags, and JSON `hint` fields are strictly additive (`AGENTS.md` Safe Client/Server Transitions).

### D-HP3: Contextual, Copy-Ready Web UI Onboarding (`Operate` Mode)
- No modal walkthroughs, no forced tours, and no uninvited alarm banners.
- **Concourse (`/`):** Distinguish *0 adopted projects* (calm, auto-vanishing first-run card explaining self-adoption + Sidings with copyable starter commands) from *filtered-empty* (1-click **Clear filters** action).
- **Sidings, Surveys, Outbox, Roadmap:** Every empty state shows what will appear there, why it helps, and a click-to-copy command pre-filled with the known project/siding slug when available.
- **Refusals & read-only:** Every disabled action under `--read-only` or unauthenticated human-auth explains why and provides the exact host command without mutating host config from the browser.

### D-HP4: Mechanical Anti-Rot Hint Verification
- Automated Go tests extract every `flapboard <subcommand> ...` hint from CLI errors, `doctor` output, and Web UI templates and verify that every referenced subcommand and flag resolves against the live CLI.

# Targeted Surveys — UX & Visual Design

**Status:** Settled design (ready for implementation)
**Surface mode:** Operate (`impeccable` Operate-mode principles: earned familiarity, restrained semantic color, tabular data scanability, consistent Concourse component vocabulary)

## Problem Statement

When a project broadcasts a targeted feedback survey via `flapboard survey --to-all ...` (e.g., `GOLDFISH-3-good-citizen-batch-cli-survey`), two UX issues appear on the Concourse Web UI:

1. **Misleading "Incoming" framing:** `flapboard survey` creates the ticket under `project: <sponsor>` with default `status: open`. The Concourse board and sidebar (`↓in · ↑out`) treat every `status: open` ticket on a project as an untriaged *incoming* bug/request waiting on that project — so `goldfish` looks like it has an incoming ticket when it is actually the *sender* of an outbound survey.
2. **Poor discoverability & traceability:** On `/` and `/?project=<slug>`, surveys look identical to ordinary `discussion` tickets. Operators cannot browse all active/completed surveys in one place, cannot see response progress (`14/24 responded`) without opening each ticket, cannot see on a target project's board which surveys are awaiting that project's reply, and cannot trace follow-up tickets back to the survey that surfaced them.

## Design Goals & Anti-Goals

**Goals:**
- Make it immediately obvious — with restrained, native Concourse affordances — that an item is an outbound **Survey**, who sponsored it, and how far along responses are.
- Stop showing outbound surveys as untriaged **Incoming** work on the sponsoring project's board or `↓in` counter.
- Provide a dedicated, browsable **`/surveys`** directory in the Concourse sidebar.
- Surface active surveys targeting a project on that project's board (`/?project=<slug>`) with that project's own response state (`Pending`, `Responded`, `Acked`).
- Link follow-up tickets (`--context survey=<ID>`) bidirectionally with their originating survey.
- Preserve 100% additive backwards compatibility across client/server version skew (`AGENTS.md`).

**Anti-Goals:**
- No new YAML frontmatter schema or breaking API changes — a ticket is a survey iff `len(t.Targets) > 0`.
- No modals, loud banners, or decorative animations; reuse existing Concourse tokens (Softened Dark + Warm Limestone Light), tabular numbers, and `.nav-item` / `.io-pill` / `.chip` primitives.

## UX & Visual Specification

### 1. Survey Lifecycle Semantics (Stop Treating Outbound Surveys as `Incoming`)
- **Default status on creation:** In `Hub.CreateTicket` (`internal/hub/hub.go`), when `len(in.Targets) > 0` and no explicit status was supplied, default `Status` to **`in_progress`** (actively collecting responses) instead of `open`.
  - Existing surveys already stored at `status: open` remain valid and are still recognized everywhere via `len(t.Targets) > 0`.
- **Board & Sidebar counts:**
  - In `Board` rendering (`internal/server/server.go` / `internal/web/embed.go`), exclude active surveys (`len(t.Targets) > 0`) from the 4-column Dispatch Board's `Incoming` (`open`) column so legacy `open` surveys never appear as incoming work for their sponsor.
  - Keep `flapboard attention --for <sponsor>` free of `incoming_open` self-pings (already enforced by `FLAPBOARD-18`).

### 2. Browsable `/surveys` Directory & Concourse Sidebar Navigation
- **Sidebar (`board.html`, `ticket.html`, `external.html`, `surveys.html`):**
  - Under the **Concourse** section, right below `All Lines`, add a **`Surveys`** nav item linking to `/surveys` (using the exact `.nav-item` + `.nav-svg` + `.io-pill` geometry, showing active survey count e.g. `2 active` when > 0).
- **Route `GET /surveys` (`internal/server/server.go`, `internal/web/templates/surveys.html`):**
  - Uses the shared Concourse topbar, sidebar (with `Surveys` marked `.active`), Softened Dark + Warm Limestone Light themes, and live SSE reload.
  - Status filter tabs: `Active` (default: non-terminal surveys), `Completed` (`resolved`/`closed`), `All`.
  - Each survey row/card displays:
    1. Subtle **`SURVEY`** badge (restrained teal/cyan semantic pill matching `.kind-badge` sizing) + canonical `<ID>-<slug>` link to `/tickets/<ID>` + title.
    2. Metadata line: `Sponsored by <project>` (link to `/?project=<sponsor>`) · relative created/updated time · status chip.
    3. **Segmented response progress bar** (6px height, rounded, Softened Dark + Warm Limestone Light safe):
       - Emerald segment = `Responded`
       - Amber segment = `Acked`
       - Muted neutral track = `Pending`
       - Paired with crisp tabular readout: `14/24 responded · 2 acked · 8 pending`.
    4. Compact target-chip summary (up to first 8 chips or expandable `<details>` when > 12 targets so 30-project fleet surveys stay scannable without vertical bloat).
  - Clean empty state explaining how to launch a survey (`flapboard survey --to-all --title "..."`).

### 3. Subtle Active Surveys Strip on `/` and `/?project=<slug>`
- Above the 4-column Dispatch Board (`board.html`), when at least one active survey applies to the current view, render a compact, quiet **Active Surveys** strip (single-line or compact 2-row cards, capped visually with a `View all surveys →` link to `/surveys`):
  - **On `All Lines` (`/`):** Shows active fleet surveys with sponsor badge, title, and compact `X/N` progress bar.
  - **On a specific line (`/?project=<slug>`):** Shows active surveys where `<slug>` is either the **sponsor** (badged `Sponsored · X/N responded`) or a **target** (badged with `<slug>`'s own state: `Awaiting response` / `Responded` / `Acked`).
- **Card badge everywhere:** Whenever a survey appears in search results, `All`, or `Recently Cleared`, display the restrained `SURVEY` pill + `X/N` fraction next to the kind badge.

### 4. Enhanced Survey Scorecard & Bidirectional Follow-Up Links (`ticket.html`)
- **Header identity:** When `SurveyStatus != nil`, display the restrained `SURVEY` pill beside the ticket ID/kind in the ticket header.
- **Scorecard visual upgrade:**
  - Add the 6px segmented progress bar (`Responded` emerald / `Acked` amber / `Pending` muted) right inside `.survey-scorecard` above the breakdown rows.
  - Make each **`Responded`** chip jump directly to that project's first response comment anchor (`#c<N>`) on the ticket page (with tooltip `"Jump to <project>'s response (#cN)"`), while `Acked` and `Pending` chips link to `/?project=<slug>`.
- **Bidirectional survey ↔ follow-up ticket links:**
  - Convention: follow-up tickets filed from a survey carry `--context survey=<SURVEY_ID>` (or `context.survey`).
  - On a **follow-up ticket's** `ticket.html`: render a subtle **`From Survey`** back-link pill in the header / Context inspector linking to `/tickets/<SURVEY_ID>` with its display ID and title.
  - On a **survey's** `ticket.html`: query tickets whose `context_json` references this survey ID (via SQLite index helper `ListSurveyFollowups(surveyID)`) and render a **`Follow-up Tickets (<N>)`** inspector card listing each linked ticket with its status chip and link.

## Verification & Acceptance Criteria
1. Creating a survey via `flapboard survey` defaults to `status: in_progress` (not `open`), and outbound surveys do not appear in the `Incoming` (`open`) column on `/` or `/?project=<sponsor>`.
2. `GET /surveys` renders active/completed/all surveys with segmented progress bars, tabular counts, and responsive Dark + Light theme styling; Concourse sidebar includes the `Surveys` link with active count.
3. `/` and `/?project=<slug>` render the compact Active Surveys strip showing sponsor progress and per-target response state (`Awaiting response` / `Responded` / `Acked`).
4. `ticket.html` renders the `SURVEY` badge, segmented progress bar, `#cN` jump-links on responded chips, and bidirectional `From Survey` / `Follow-up Tickets` links for `--context survey=<ID>`.
5. `just check-ci` passes cleanly with unit/HTTP/Web UI tests covering all new routes, templates, and survey status defaults.

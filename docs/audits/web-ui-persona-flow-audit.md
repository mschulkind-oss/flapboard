# Web UI persona & flow audit (read-only)

- **Status:** Audit for owner review. No fixes are implemented. Every finding below is a recommendation that waits for owner approval.
- **Scope:** The seven React SPA routes under `frontend/src/` at base `32b4f60`: `/`, `/tickets/:id`, `/sidings` (and its alias `/external`), `/surveys`, `/outbox`, `/roadmap` (and `/projects/:slug/roadmap`), `/feedback`. The route table is `frontend/src/App.tsx:23–34`.
- **Governing inputs:** [`docs/reference/dense-operator-web-ui/README.md`](../reference/dense-operator-web-ui/README.md) ([Canonical Personas and Above-the-Fold Matrix](../reference/dense-operator-web-ui/README.md#canonical-personas-and-above-the-fold-matrix) and [Cross-Cutting Invariants](../reference/dense-operator-web-ui/README.md#cross-cutting-invariants), graduated from the original dense-operator design doc); [`docs/reference/multi-project-boards-and-onboarding.md`](../reference/multi-project-boards-and-onboarding.md#canonical-personas-and-reference-workflows) (graduated from the historical `user-stories-first-time-and-boards.md` design doc at `4d0b598`); `DESIGN.md`; the `impeccable` skill in Operate mode (the mode for tools people use daily to get work done) and the `dense-operator-ui` skill rules.
- **Method and limits:** This is a source-based walkthrough. It reads the page components, the shared design-system primitives, and the navigation data. The pages were not rendered for this report. The above-the-fold judgments at `1280×800` and `1440×900` (Dark and Light) are inferred from component order and CSS, not measured. [§7](#7-follow-up) gives the commands for the rendered check.
- **Terms:** *Above the fold* means visible in a `1280×800` window without scrolling, as defined in [Shared Vocabulary](../reference/dense-operator-web-ui/README.md#shared-vocabulary) of the dense-operator Web UI reference. *Honest absence* means a missing value shows as `no data`, `—`, or a real `0`, never a silent `0`. *Dead end* means a state with no visible next step.

## Two input mismatches found before the walkthrough

- **The original design doc's per-page section described the retired templates.** At audit time, the superseded `dense-operator-web-ui` design doc still audited `internal/web/templates/*.html` and pure Go `html/template` + embedded CSS, even though those templates were retired; that reference has since been graduated to the React SPA in [`dense-operator-web-ui/README.md`](../reference/dense-operator-web-ui/README.md) and [`pages-and-shells.md`](../reference/dense-operator-web-ui/pages-and-shells.md). This audit used the four-persona matrix and shared dense-operator invariants as the standard.
- **The personas originally differed between the two documents.** [Persona Definitions](../reference/dense-operator-web-ui/README.md#persona-definitions) calls Maya a Fleet Operator and Priya a Host Human Approver who approves gates in the browser. At audit time (`32b4f60`), the historical `docs/design/user-stories-first-time-and-boards.md` design doc (revision `4d0b598`) cast Maya as a maintainer filing across four projects (story 1) and Priya as an upstream maintainer *agent* who triaged through the CLI while a human watched the board (story 5); that document has since graduated to [`multi-project-boards-and-onboarding.md`](../reference/multi-project-boards-and-onboarding.md#canonical-personas-and-reference-workflows) aligned to the canonical four-persona cast. This audit uses the request's names, which match the dense-operator reference. See owner question Q6 in [§6](#6-owner-decisions-required-not-settled-here).

## 1. Persona walkthrough

### 1.1 Key flows

| Flow | Persona | Route(s) | Can it be finished in the SPA? | Result |
|---|---|---|---|---|
| First-time empty state (no projects, no tickets) | Maya, Sam | `/` | No | The only empty branch is `rows.length === 0`, which shows "No tickets match / Clear the search or filters to see more." (`BoardPage.tsx:218–219`). A fresh store gets filter advice and no `flapboard adopt` or `flapboard file` command. |
| Triage the dispatch list | Maya, Sam | `/` | Yes | Dispatch columns are ID, Title, Project, Kind, Status, Priority (`BoardPage.tsx:45–52`). Rows open the ticket. There is no age or last-update column, so "what is stuck" needs a click per row. |
| Cross-project filing | Maya | `/` | No | The SPA has no general "file a ticket" form. Filing exists only in three narrow places: the feedback composer (files to the feedback project, `FeedbackPage.tsx:123–163`), the "File on GitHub…" panel on siding tickets (`components/UpstreamFiling.tsx:78`), and a copyable starter command per siding (`SidingsPage.tsx:30–32`). The board does not say that filing is a CLI action. |
| Dependency graph inspection | Sam, Priya | `/tickets/:id` | Yes, but buried | The Dependencies band is the last band in the main column, after Discussion (`TicketPage.tsx:878`, `:891`). |
| Survey response / scorecard | Sam, Derek | `/surveys`, `/tickets/:id` | Read only | The survey list shows status, project, a progress bar, and a collapsed Responses table (`SurveysPage.tsx:89–129`). The scorecard is on the ticket page (`TicketPage.tsx:466–467`). There is no response action, and the survey title is not a link to its ticket. |
| Outbox approval | Priya | `/outbox` | Yes when unlocked | When the session is locked, a Notice at the top explains why (`OutboxPage.tsx:184–188`) but points to the Session & Safety table for the command rather than showing it. The buttons beside each item are disabled with no local reason (`:138`, `:144`). |
| Roadmap version review / approval | Sam, Derek | `/roadmap` | Review only | No approval action exists. "Read-only by design" is a code comment (`RoadmapPage.tsx:89`); users see a read-only Notice only in read-only mode (`:96–98`). See Q3. |
| Sidings upstream filing | Sam, Priya | `/sidings`, `/tickets/:id` | Yes | Each siding row has a copyable `flapboard file --siding …` command (`SidingsPage.tsx:50–55`), and siding tickets have the GitHub filing panel. The "No sidings yet" empty state has no command (`:182–183`). |
| Feedback submission | Priya, Sam, Maya | `/feedback` | Yes when enabled | Read-only and "self-feedback off" each get a Notice (`FeedbackPage.tsx:115–118`). A missing feedback project also disables every control (`:43`) but gets no Notice; only a table row says "not available" (`:85`). |

### 1.2 Persona by page

Each cell says whether that persona's main job on that page has an obvious path. "—" means the page is not that persona's job in the [Persona-to-Page Decision Matrix](../reference/dense-operator-web-ui/README.md#persona-to-page-decision-matrix).

| Page | Maya (Fleet Operator) | Sam (Project Maintainer) | Priya (Host Human Approver) | Derek (Scoped Consumer & Reader) |
|---|---|---|---|---|
| `/` | Clear with data (flow health, filters, dispatch). Dead end on a fresh store (F-1). | Clear: project filter, dispatch rows. | — | Clear for reading. Filter state not summarized (F-16). |
| `/tickets/:id` | Clear, but a different shell and theme control (F-8, F-9). | Header crowded (F-7); dependencies buried (F-5). | Approval context present; trust and provenance badges mixed into the header line (F-7). | Clear for reading. |
| `/sidings` | Clear: counts with honest absence, starter commands. | Clear filing command. Empty state has no command (F-10). | Upstream readiness visible; "Missing a repo" gives no fix (F-10). | — |
| `/surveys` | Can compare progress; cannot jump to a laggard's ticket (F-6). | Can read responses; cannot respond in the SPA (Q1). | — | Read only, but titles are not links (F-6). |
| `/outbox` | — | Can see pending items; cannot open their tickets (F-4). | Approval rows sit under two static tables (F-3). | Sees read-only state clearly. |
| `/roadmap` | No project picker (F-13). | No approval action (Q3). | — | Doc list never shows a document (F-2). |
| `/feedback` | Clear composer. | Clear composer. | Readiness shown twice and can disagree (F-12); missing project unexplained (F-11). | — |

## 2. Happy path & friction, per route

**`/` Concourse board** (`pages/BoardPage.tsx`)
- Friction: an empty store and a filter that matches nothing share one message (`:218–219`). A first-time Maya or Sam gets no next step.
- Friction: the Status filter's empty value means "active", not "all" (`:117–131`), and no summary shows which filters are on.
- Positive: "Flow health" is a real table whose caption falls back to `no data` (`:163–165`), and its values use `HonestValue`.

**`/tickets/:id` Ticket detail** (`pages/TicketPage.tsx`, `components/TicketShell.tsx`)
- Friction: this page uses `TicketShell`, not the `AppShell` the other six routes use (`TicketPage.tsx:936`, `:967`). The sidebar, the counts, and the theme control all differ.
- Friction: the header line holds the display ID plus up to nine badges: kind, status, external link, GitHub state, `SURVEY`, `QUARANTINED`, trust, sensitivity, provenance (`:819–844`). This is the "metadata soup" pattern that `dense-operator-ui` rule 2 forbids.
- Friction: Dependencies comes after Discussion (`:878`, `:891`).
- Friction: the upstream sync tip tells the user to edit `project.yaml` in plain `<code>` with no copyable command (`:870–875`), though `CmdCopy` exists.
- Positive: the Inspector is a sticky right column (`:702`) and the page has clear not-found and error states.

**`/sidings` and `/external`** (`pages/SidingsPage.tsx`)
- Friction: "No sidings yet / Adopt a siding to see it here." (`:182–183`) has no command.
- Friction: "Missing a repo: …" (`:129–131`) names the sidings but offers no fix.
- Friction: a filter miss shows "No siding tickets match / Clear the search or filters" (`:196–197`), the same shared-message pattern as the board.
- Positive: the per-siding starter command with a copy button (`:50–55`) is the clearest host-command pattern in the SPA. Summary counts use `HonestValue`, with a `no data` empty state if the summary fails (`:95–111`).

**`/surveys`** (`pages/SurveysPage.tsx`)
- Friction: the survey title is a plain `<h3>` (`:89–91`), not a link to its ticket.
- Friction: status tabs are plain `<a href="?status=…">` links (`:71–72`), so each click reloads the whole page and drops the live event stream.
- Friction: the band title "Surveys (N)" (`:82`) repeats the selected tab's count (`:75`).
- Positive: the progress bar has a text summary, a `role="img"` label, and an honest "no targets yet" (`:23–45`).

**`/outbox`** (`pages/OutboxPage.tsx`)
- Friction: above the first pending item the page stacks the locked and read-only Notices (`:183–195`), the "Session & Safety" table (`:198`), and the "6-Gate Summary" table (`:207`). The first pending band starts at `:216`.
- Friction: each pending count appears in the header (`:180`), the gate table (`:72`), and every band title (`:217`, `:239`, `:261`, `:283`, `:344`, `:366`), but not in the sidebar.
- Friction: items show `DisplayID` and title as plain text (`:224`, `:246`, `:268`, `:290`, `:332`). Priya cannot open the ticket from the item she is about to approve.
- Friction: reject verbs differ: "Decline" (`:251`, `:273`), "Reject (Convert to Internal)" (`:299`), "Reject PR Action" (`:229`), "Reject" (`:356`), "Reject Proposal" (`:378`).
- Positive: locked and read-only states are explicit, and the auth command is copyable (`:93`).

**`/roadmap`** (`pages/RoadmapPage.tsx`)
- Friction: `DocsViewer` (`:18–28`) shows a title, a path, and a visibility badge. No document body or link is ever shown.
- Friction: no project picker. Without `?project=` the page asks `/v1/ui/roadmap` for no project (`:114–118`). A present but empty `?project=` overrides the `:slug` in `/projects/:slug/roadmap`.
- Friction: the publication line runs date, hash, and status together with middle dots (`:39–44`).
- Positive: verification state is a separate colored badge with an `unverified` fallback.

**`/feedback`** (`pages/FeedbackPage.tsx`)
- Friction: external-work counts (Sources, Open, Total) sit in one paragraph (`:173–180`), not a table.
- Friction: readiness shows twice, as the "Upstream" table row (`:79`) and as a badge (`:181`). With no GitHub status loaded, the row says `no data` and the badge says `not ready`.
- Friction: a missing feedback project disables the form with no Notice (`:43`, `:85`).
- Positive: one primary button, "Send feedback" (`:160–162`), and the GitHub fallback link is tucked in a collapsed Disclosure (`:184–199`).

## 3. Visual weight vs. use-case frequency

How often each flow happens, taken from the [Persona Definitions](../reference/dense-operator-web-ui/README.md#persona-definitions) ("several times an hour" for Maya) and the user stories:

- **Daily or hourly:** board triage (`/`), ticket detail (`/tickets/:id`), outbox approval for Priya (`/outbox`).
- **Weekly:** sidings and survey tracking (`/sidings`, `/surveys`).
- **Rare or admin:** feedback (`/feedback`), roadmap review (`/roadmap`).

What the source shows:

- **Board and sidings match their frequency.** Both use the shared `ds-page` and `Band` layout, and their main tables come right after the filters. `DESIGN.md` requires fixed-width `DenseTable` columns at a `13px` base size, which keeps rows short.
- **The outbox inverts its frequency.** Two static tables, plus Notices when locked, come before the approval rows. At `1280×800` (`746px` below the top bar) the first pending item is likely at or below the fold. The reference matrix asks for pending approvals above the fold ([Persona-to-Page Decision Matrix](../reference/dense-operator-web-ui/README.md#persona-to-page-decision-matrix)).
- **The ticket header buries status.** Status is the second of up to ten items on one line, styled like the rest.
- **The feedback composer outweighs its status.** That fits a rare action, but a user with a blocked send needs the reason before the form.
- **Theme emphasis can split across pages.** `TicketShell` can save `auto`, and `AppShell` reads anything other than `light` as `dark` (`AppShell.tsx:20–26`). A user on a light OS who picks Auto sees a Light ticket page and Dark everywhere else.
- **Not measured.** The `1280×800` and `1440×900` checks in Dark and Light were not run. Every placement claim above is an inference from component order.

## 4. Cross-route consistency

- **Two shells.** Six routes use `AppShell`: static nav, two-state Light/Dark button (`AppShell.tsx:63–70`). `/tickets/:id` uses `TicketShell`: per-project counts, pending counts, three-state Auto/Light/Dark (`TicketShell.tsx:170–343`, `:415–422`). Decision `D-UI1` in [`dense-operator-web-ui/README.md`](../reference/dense-operator-web-ui/README.md#why-it-is-this-way) calls for one unified shell.
- **Nav carries no state.** `NAV_LINES` (`pages/nav.ts:4–11`) has no counts. `AppShell` renders plain `<a href>` links with no `aria-current` (`AppShell.tsx:81–85`). `TicketShell` sets `aria-current` on most lines but not on All Lines or Sidings.
- **Nested `<main>`.** `AppShell` renders `<main className="ds-main">` (`AppShell.tsx:88`). Feedback (`:113`), Outbox (`:171`), Surveys (`:57`), and Roadmap (`:94`) each put another `<main>` inside it. Board and Sidings use `<div className="ds-page">`.

## 5. Prioritized findings

Priority key: **P0** confusing or broken flow. **P1** wrong visual weight, or a buried high-frequency path. **P2** polish.

| ID | Pri | Route / component | Finding | Recommended option(s) (not implemented) |
|---|---|---|---|---|
| F-1 | P0 | `/` `BoardPage.tsx:218–219` | A fresh store shows "No tickets match / Clear the search or filters". First-time users get no next step. | (a) Separate "nothing here yet" from "no match", and show `flapboard adopt` and `flapboard file` as copyable commands. (b) Show the filter message only when a filter is on. |
| F-2 | P0 | `/roadmap` `RoadmapPage.tsx:18–28` | The docs list shows metadata only. There is no way to read a document. | (a) Render the body. (b) Link to the repo path. (a) is the larger change. |
| F-3 | P1 | `/outbox` `OutboxPage.tsx:183–216` | Notices and two static tables sit above the approval rows. | (a) Move pending bands above the tables. (b) Collapse Session & Safety to one line unless locked or read-only. |
| F-4 | P1 | `/outbox` `OutboxPage.tsx:224–332` | Pending items do not link to their tickets. | Make `DisplayID` a link to `/tickets/:id`. Leave the approve controls in place. |
| F-5 | P1 | `/tickets/:id` `TicketPage.tsx:878–891` | Dependencies sits below Discussion. | Move it above Discussion, or add a collapsed summary with a count to the Inspector. |
| F-6 | P1 | `/surveys` `SurveysPage.tsx:71–72`, `:89–91` | Titles are not links. Tabs reload the page and drop the live stream. | (a) Link titles to `/tickets/:id`. (b) Use router links for tabs. |
| F-7 | P1 | `/tickets/:id` `TicketPage.tsx:819–844` | Up to nine badges on one line. Status does not stand out. | Keep kind and status in the header. Move trust, sensitivity, provenance, and external state into the Inspector. |
| F-8 | P1 | `AppShell.tsx` vs `TicketShell.tsx` | Two navigation shells with different sidebars and counts. | Converge on one shell. Owner decision, see Q2. |
| F-9 | P1 | `AppShell.tsx:20–26`, `TicketShell.tsx:381` | A saved `auto` theme renders Dark on six pages and follows the OS on the ticket page. | (a) Teach `AppShell` the `auto` value. (b) Drop Auto from `TicketShell`. Tied to Q2. |
| F-10 | P1 | `/sidings` `SidingsPage.tsx:129–131`, `:182–183` | The empty state and the "Missing a repo" Notice give no command. | Add `CmdCopy` lines with the adopt or repo-setting command. |
| F-11 | P1 | `/feedback` `FeedbackPage.tsx:43`, `:85` | A missing feedback project disables the form with no Notice. | Add a Notice with the setting or command that fixes it. |
| F-12 | P2 | `/feedback` `FeedbackPage.tsx:79`, `:173–181` | Counts are inline text. Readiness shows twice and can read `no data` and `not ready` at once. | Put counts in a table. Show readiness once, with honest absence. |
| F-13 | P2 | `/roadmap` `RoadmapPage.tsx:39–44`, `:114–118` | Publication line is middle-dot soup. No project picker. Empty `?project=` overrides `:slug`. | Use a small table or definition list. Add a project list linking to `/projects/:slug/roadmap`. |
| F-14 | P2 | `/outbox` `OutboxPage.tsx:229–378` | Five different reject labels. | One verb per gate type, plus one line explaining the effect. |
| F-15 | P2 | `/outbox` locked state `OutboxPage.tsx:138–144`, `:184–188` | The Notice points to the command instead of showing it, and disabled buttons have no local reason. | Put the `flapboard auth browser` `CmdCopy` in the Notice. |
| F-16 | P2 | `/` `BoardPage.tsx:86–161` | No summary of active filters, and the empty Status value means "active". | Show active filters as removable chips above the table. |
| F-17 | P2 | `/` dispatch `BoardPage.tsx:45–52` | No age or last-update column for spotting stuck work. | Add an age column if the view model carries it. |
| F-18 | P2 | Surveys, Outbox, Roadmap, Feedback | Nested `<main>` inside the shell's `<main>`. | Use `<div className="ds-page">` like Board and Sidings. |
| F-19 | P2 | `pages/nav.ts`, `AppShell.tsx:81–85` | No pending count on Outbox, no `aria-current`, and plain links that reload the page. | Add counts and `aria-current="page"`, and use router links. |
| F-20 | P2 | `/tickets/:id` `TicketPage.tsx:870–875` | Sync tip says to edit `project.yaml` with no copyable text. | Show the YAML snippet or command in `CmdCopy`. |

## 6. Owner decisions required (not settled here)

- **Q1. Survey responses in the SPA.** The request lists "survey response/scorecard". The page shows responses but cannot record one. Options: (a) keep responding on the CLI and say so on the page; (b) add a response action gated like the outbox.
- **Q2. One shell or two.** Options: (a) fold `TicketShell` into `AppShell`; (b) keep both and document why. This decides F-8, F-9, and F-19.
- **Q3. Roadmap approval.** The request lists "roadmap version review/approval". The SPA has no approval action. Options: (a) review in the SPA, approve on the host CLI; (b) add an approval action.
- **Q4. Filing from the board.** Options: (a) keep filing on the CLI and show the command on the board; (b) add a file form, which changes who can create tickets.
- **Q5. Which viewport is the gate.** The design doc sets `1280×800`; the request also names `1440×900`. Confirm which one decides F-3 and F-5.
- **Q6. Which persona set is canonical.** The design doc and the user stories describe Maya and Priya differently (see the mismatch note at the top). Options:
  - (a) the design doc's set;
  - (b) the user-stories set;
  - (c) align the two documents.

## 7. Follow-up

- **Rendered check, not done here.** Measure placement at `1280×800` and `1440×900`, Dark and Light, with the existing collector against a seeded demo store:
  - `flapboard seed-demo --config <dir>/config.yaml --init-if-missing`
  - `flapboard serve --config <dir>/config.yaml --read-only --bind 127.0.0.1:<port>`
  - `node scripts/web-ui-density-metrics.mjs --base-url http://127.0.0.1:<port> --viewports 1280x800,1440x900 --themes dark,light --out-json <dir>/metrics.json --screenshots-dir <dir>/shots`
- **Design doc refresh (completed via graduation).** The original template-era design doc has been graduated to [`dense-operator-web-ui/README.md`](../reference/dense-operator-web-ui/README.md) and [`pages-and-shells.md`](../reference/dense-operator-web-ui/pages-and-shells.md) describing the shipped React SPA.
- **No code changed.** This audit changed no production code, CSS, templates, or tests.

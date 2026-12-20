# Flapboard Web UI: the rewrite lost the product, not just the stylesheet

**Review: `68953dd` against `b5846ed^` (`3815993`) and the pre-SPA UI7b screenshots.**

## Verdict

**Stop patching the current board. Rebuild its presentation layer from the last good Go implementation, in React, as one coherent piece of work. Keep the React application architecture and Go view-model API.**

The owner is right. The current board looks like a wireframe because, structurally, it **is** a wireframe. The rewrite preserved the names of the old UI's components while replacing their contents with much simpler implementations. A component called `SplitFlapTicker` is not necessarily a departure ticker. A table called `Flow health` is not necessarily the old flow instrument. A seven-column table called `Dispatch` is not the old dispatch board.

This isn't a missing stylesheet, a Vite failure, a browser cache problem, or principally a palette problem. The screenshot shows a working application faithfully rendering the much poorer interface its React code specifies.

The good news: **most of the expensive work has already been done.** The old visual design is recoverable from Git, the data is largely still being delivered, and the current routing, SSE, authentication, and component infrastructure are worth keeping. There is no reason to start another framework migration or redesign the backend.

The bad news: the project's definition of parity failed. It measured whether screens loaded, whether rows fit, and whether existing elements had styles. It did not establish that the product survived the migration.

---

## 1. What disappeared

I inspected the owner's `scratch/clip_3814658057.png` and all seven historical route screenshots, including both board themes, in `.yolo/durable/ui-density-after-ui7b/screenshots/`.

The old **light** screenshot is especially important. Comparing only the old dark theme to the current light theme could make this look like a color preference. It isn't. The old light theme has the same strong hierarchy, mechanical character, and legibility as the old dark theme.

| Surface | Before | Current |
|---|---|---|
| Topbar | Brand, station indicators, identity, feedback action, theme, document destination, live connection, contextual breadcrumbs | Brand and three theme buttons with a vast empty middle on the board. Live state displaced into the page. |
| Sidebar | Deliberately grouped navigation, icons, active selection, distinct count badges, green incoming and blue outgoing counts | Flat link lists and grey `114/393` ratios. No visual distinction between incoming work and work filed elsewhere. |
| Departure ticker | Full-width mechanical housing, lamp, animated ticket ID/status/title, link, counter, Next and Pause | Small decorative readout saying `171 TICKETS · 171 ACTIVE`. |
| Flow Health | Compact four-row instrument with meaningful states, counts, explanations, windowed activity, meters and sparklines | Two enormous full-width rows: Created and Cleared. |
| Waiting on Other Lines | Adjacent contextual panel of actionable project pills, with survey progress | A paragraph of repeated `project: N open of M filed` sentences spanning the entire page. |
| Filtering | Counted status segments, prominent active selection, integrated search, kind selector, contextual filters | A row of ordinary labeled form controls detached from the table they operate on. |
| Dispatch | Gold canonical IDs, project chips, coherent status cluster, prominent titles, labels, replies, severity, reporter and age | Flat spreadsheet of truncated slugged IDs, blue truncated titles, raw project/kind strings, thin status outlines and repeated `normal` priorities. |

**The old board displayed fewer rows but substantially more useful information per row.** The new board has confused compactness with density.

The historical screenshots use a small fixture, whereas the owner's live board has 171 active tickets and many projects. Restoring the original composition is necessary, but copying its small-fixture appearance without testing the real scale would repeat the same mistake.

### A measured example

I rendered the actual `BoardContent` and `AppShell` from HEAD in Chromium with the current `tokens.css`, using an in-memory stress fixture with 40 project lines, 21 waiting projects, a long slug and a long ticket title. This is a controlled layout probe, not a measurement of the owner's live data.

| Viewport | First dispatch row Y | Title-column share | Long title clipped? | Page overflow |
|---|---:|---:|---|---:|
| 1920×1080 | 617px | 33.7% | Yes | 0px |
| 1440×900 | 640px | 33.7% | Yes | 0px |
| 1280×800 | 664px | 33.7% | Yes | 0px |
| 390×844 | 1733px | 14.3% | Yes | 0px |

At 390px, the title cell was **49.7px wide**, and the sidebar alone pushed the start of the main content to Y=667px.

All four layouts have zero horizontal overflow.

That is the central problem with the current verification philosophy, demonstrated rather than inferred.

---

## 2. The backend already has the goods

**Yes. The SPA is discarding much of the information that made the old UI valuable.**

`internal/server/ui_api.go:63–98,131` runs the same underlying board handler and JSON-encodes its view model. `internal/web/embed.go:971–982` still prepares the board, enriches rows and hands the result to the view sink. Retirement removed HTML execution, not the rich model.

| Information | Existing source | What React does |
|---|---|---|
| Severity, labels, topics, reporter | `internal/model/model.go:519–549`; `frontend/src/api/types.ts:5–20` | Already typed. Not displayed by the dispatch columns. |
| Comment counts, reporter display, search snippet, survey progress, external short reference | `internal/web/embed.go:698–708,986–991`; `frontend/src/api/types.ts:22–31` | Already largely typed. Ignored by the main board row. |
| Incoming and outgoing project counts | `internal/web/embed.go:34–46,66–92`; `frontend/src/pages/uiTypes.ts:243–250` | `AppShell.tsx:118–137` deliberately selects incoming open and total instead. |
| Four-row health data | `internal/server/server.go:2762–2804`; `frontend/src/api/types.ts:54–80` | React receives the counts, percentages and trends, but `BoardPage.tsx:191–227` renders only Created and Cleared. |
| Departure ticker items | `internal/server/server.go:2743–2745,2828`; `frontend/src/api/types.ts:112` | `BoardPage.tsx:100` synthesizes a count string instead. |
| Active surveys and selected project context | `internal/web/embed.go:304–318`; `internal/server/server.go:2703–2741,2808–2824` | Not represented in the current `BoardView` interface or rendered. |
| Tickets filed by a selected project elsewhere | `internal/server/server.go:2627–2647,2827` | Entire outgoing section missing from React. |
| Priority, severity, topic and label filtering | `internal/server/server.go:2484–2487,2515–2525` | `BoardPage.tsx:328–348` and `api/client.ts:44–50` forward only search, project, status, kind and window. |
| Station state | `internal/web/embed.go:66–92,323–324,972–974` | `AppShell` already has optional station support. The board invokes it without that information at `BoardPage.tsx:381`. |

### I tested whether those fields actually affect React's output

I compiled the current React board and shell in memory, rendered them to static markup, and changed individual fixture fields.

| Change to the input | Resulting markup |
|---|---|
| Add blocker severity, label, topic, 77 comments, reporter and search snippet | **Byte-for-byte identical** |
| Remove all `TickerTickets` | **Byte-for-byte identical** |
| Change `Flow.OpenBugsCount` to 987 | **Byte-for-byte identical** |
| Change a sidebar project's outgoing count to 99 | **Byte-for-byte identical** |
| Change the ticket title — positive control | Changed |
| Change the project's incoming count — positive control | Changed |

This rules out the theory that the missing information is merely invisible because of CSS.

I also independently ran six targeted Go tests, including `TestWebBoardPrioritySeverityLabelFilters`, `TestWebBoardSparklinesAndRecentlyCleared`, `TestWebHandlersPopulateUnifiedSidebarAndAvailability`, `TestWebSidebarCountsExcludeUnreadableProjects`, `TestUIAPIEndpointsReadOnlyViewModels` and `TestViewSinkRendersEveryView`. All passed. They would fail on missing filtered results, missing sparkline data, broken sidebar aggregation, scope leakage, incorrect read-only projection or broken view-sink delivery.

### A few real contract details to fix during recovery

- **Canonical IDs:** `model.Ticket.DisplayID()` intentionally appends the slug (`internal/model/model.go:560–565`). The old template used it for the URL but displayed `Ticket.ID`. The current board prints `DisplayID` in a clipped 120px cell. That is why the screenshot shows fragments like `TILLR-171-vantage-st…`. No CSS adjustment will make this the right identifier.
- **Sparklines:** Go generates 160×32 paths and sends their dimensions (`server.go:2789–2790`, `embed.go:145–158`). React hardcodes a 120×28 viewBox and drops hover points (`pages/viewUtil.tsx:22–39`). The fixture itself generates 120×28 data, concealing the mismatch. Use the supplied dimensions and distinguish a measured flat zero from unavailable data.
- **Counts:** `BoardData.TotalCount` is `len(rows)`, not the fleet-wide total (`server.go:2829`), and the board fetch is capped at 200 (`:2588`). Don't use it to imply a global count. Derive status segment counts from the appropriate flow fields, and make their scope clear. Avoid mechanically copying the old Resolved segment's use of a count that combines resolved and closed.
- **Availability:** Preserve the server's independent unavailable flags. There is also a small backend follow-up: `web_aggregates.go:181–185` currently returns an empty flow shell on query failure while `server.go:2764–2771` declares an unassigned `fsErr`. Correct that error propagation rather than teaching the UI that a failed query means zero.
- **Template-only helpers:** Some former Go methods, such as external badge formatting, aren't serialized methods. Reproduce the presentation from the existing authorized fields or add a small additive display field where genuinely needed. Don't invent a new API to solve the general problem.

---

## 3. How the rewrite got here

### A. The degraded board existed before the templates were deleted

This matters for choosing a recovery strategy.

`1d546d1`, the original React board implementation, already contained:

- The synthetic count ticker.
- The two-row Created/Cleared table.
- Separate stacked waiting and dispatch bands.
- Flat ID, Title, Project, Kind, Status and Priority columns.

The old Go implementation continued to exist alongside that simplified replacement. The browser cutover was `c56580c`. The removal at `b5846ed` was the final retirement, **not the moment the design was lost**.

The cutover plan itself records that, at one point, the SPA entrypoint did not import its own design-system CSS, Board and Sidings lacked the shell, and ticket titles weren't even links (`docs/design/vite-react-storybook-web-ui-plan.md:215–227`). Those omissions were repaired to make the app operational. The structural parity gap was not.

### B. The implementation plan substituted feature names for acceptance criteria

The design promised **full feature parity** before retirement (`docs/design/vite-react-storybook-web-ui.md:87–89`).

But the board implementation task's actual acceptance criteria were live data, SSE updates, URL-synced filters, stories, Vitest and a successful Storybook build (`vite-react-storybook-web-ui-plan.md:60–65`).

There is no requirement there that the ticker rotate through actual tickets, that Friction be visible, that a line show outgoing counts, that a reply count be displayed, that a label be clickable, or that a selected project show outgoing work.

The implementation satisfied the named checklist without preserving the operator's workflow.

### C. The migration deleted the tests that knew what the old UI was

The clearest smoking gun is the retired `internal/web/embed_test.go:1591–1655` at `b5846ed^`.

`TestBoardDenseLayoutAndDeletionPass` explicitly required:

- ID, STATE and DISPATCH columns.
- A target-line column for outgoing tickets.
- Omission of the redundant line column on a single-project board.
- Severity flags.
- Inline reply counts.
- No empty flag or reply rows.
- No separate Kind and Priority columns.

**The new board directly violates several of those requirements.**

The cutover plan moved server tests from rendered HTML to JSON assertions and deleted markup checks on the assumption that React tests owned them (`:124–128`). It subsequently removed most of the old rendering and layout tests (`:397–405`).

The corresponding React tests did not reconstruct that contract.

One concrete example: `internal/server/server_test.go:991–992` says the React activity-window test owns how sparklines are drawn. `frontend/src/pages/BoardPage.test.tsx:96–105` tests the URL, dropdown options and selection. It does not test how a sparkline is drawn.

The result is an ownership gap: the server proves it delivered the data, the client proves it fetched something, and nobody proves the user can see it.

### D. The new design system formalized the wrong abstraction

`DESIGN.md:70–78` mandates fixed pixel widths for **every** dense-table column and ellipsis by default.

The old working design explicitly did the opposite for the dispatch surface. `b5846ed^:internal/web/static/style.css:3838–3907` uses compact metadata columns, a remaining-width title track, and wrapping for the rich dispatch cell.

The present `DenseTable.tsx:30–58` and `tokens.css:165–189` encode an ordinary records table. The mobile rules at `tokens.css:637–675` remove configured widths and squeeze the columns into the available space.

That is perfectly serviceable for a small numerical matrix. It is a poor universal primitive for a ticket triage board.

Other examples:

- The old `.state-cluster` grouped status, kind and exceptional priority for one ticket. The new `StateCluster.tsx` is a list of lifecycle counts. Same name, different job.
- The old Solari display was an interactive ticket browser. The new `SplitFlapTicker.tsx` is a static character renderer.
- `Band` provides a generic bordered section. It does not supply the dashboard's composition, information hierarchy or responsive behavior.

The legacy CSS had 4,157 lines, including detailed page-specific rules for the shell, mechanical display, dispatch, conversations, inspectors, approvals and responsive layouts. The current `tokens.css` has 950 lines plus separate component styles. Line count isn't a quality metric. The relevant difference is that much of the domain-specific visual behavior was never translated.

### E. The density probe positively rewards some regressions

`scripts/web-ui-density-metrics.mjs:236–266` gates only:

1. At least as many visible rows above the fold.
2. No greater median row height.
3. No greater main gutter percentage.

It also checks readiness, theme and overflow. Those are useful checks, but none establish information parity.

I exercised its actual `compareToBaseline` function against the committed 1440×900 dark board baseline. The baseline has six columns, a 44.4% title track, 74 distinct above-fold facts and five visible sidebar lines.

A synthetic candidate with **one column, zero title width, zero distinct facts, zero visible sidebar lines and 29px rows** returned an empty regression list, holding the gated metrics otherwise valid. A positive control reducing visible rows to zero correctly failed.

Additionally, 24 of the 56 committed baseline measurements have zero primary rows. On Ticket, Surveys and Roadmap, those comparisons gate only gutter percentage.

The collector even computes several useful diagnostics that the gate doesn't enforce. Its generic row selector also combines all `.dense-table` rows (`:447–456`), so a secondary table can contribute to the score for a route's principal work surface.

**56/56 means 56 geometric checks passed. It never meant 56 screens achieved parity.**

### F. The latest Playwright suite is useful but now protects part of the regression

`68953dd` improved the situation by testing real browser behavior, live SSE, styling coverage, contrast and navigation. Keep that work.

But look at `frontend/e2e/views.spec.ts:409–461`: it explicitly requires the synthetic counts-only ticker, checks its exact character count, and rejects trailing blank cells. A faithful restoration of the original fixed mechanical display would fail this test.

Likewise:

- Checking that an existing class has a matching CSS rule cannot detect an entire missing component.
- Checking that a table fills 90% of a band cannot detect a badly stretched two-row instrument that should occupy half the screen.
- Checking that a title is present in the DOM cannot detect that all but its first few characters are clipped.
- Checking zero mobile overflow cannot detect the 49.7px title cell demonstrated above.

The previous PNG baselines were reportedly removed because they froze the broken result. That was a baseline-selection failure, not evidence that visual regression testing is useless.

### G. Why the recent fixes feel like baby steps

The recent commits repaired real problems: surface token inheritance (`e0e2425`), brand and controls (`1987015`), live events and full-width tables (`8500bfd`), and missing styles (`68953dd`).

But CSS cannot restore:

- DOM elements the page never creates.
- Fields the page never reads.
- An interaction state machine that was never ported.
- A lost content hierarchy.
- Contextual links and drilldowns that no longer exist.

Making the existing spreadsheet look more polished will produce a more polished spreadsheet. It will not produce Flapboard.

---

## 4. Recommended recovery architecture

### Keep the SPA. Port the proven interface.

There are three possible approaches.

| Approach | Assessment |
|---|---|
| Keep applying individual CSS fixes | Reject. Cannot recover the missing behavior and information architecture. |
| Restore the old Go runtime and maintain two frontends | Reject as the permanent solution. Fast visual rollback in principle, but reintroduces deployment, routing and maintenance duplication and discards useful SPA work. |
| **Translate the old DOM structure and relevant CSS into React domain components** | **Recommended.** Proven design, existing data, no second production renderer, reusable components, retained SPA behavior. |

Use `b5846ed^` as the source reference. For an executable pre-cutover comparison, use **`d8cb34f` (`c56580c^`)** in an isolated reference checkout. I verified that its templates and `style.css` are identical to `3815993`. Simply checking out `b5846ed^` and opening `/` is insufficient: the browser route had already switched to React.

Treat the old templates as an executable design specification. Port their semantic structure, hierarchy, sizing relationships, spacing, conditional rendering, and interaction behavior. Reuse the relevant CSS declarations directly where sensible, mapped onto the current tokens. Do not import the entire old global stylesheet alongside the current one.

### Retain

- React Router and route aliases.
- One shared SSE subscription and live view refresh.
- Existing authenticated and audience-filtered `/v1/ui/*` data.
- Three-state theme preference.
- Markdown, comment, dependency graph and approval components where they work.
- Existing read-only, human approval, CLI-only and unavailable-data boundaries.
- Useful accessibility, contrast, error and interaction tests.

### Change

- `tokens.css` should own tokens and base behavior, not accumulate every page's bespoke layout.
- Introduce shared, domain-specific components for station chrome, segmented controls, paired instruments, ticket state and rich ticket rows.
- Give complex surfaces their own scoped CSS colocated with the component.
- Keep `DenseTable` for genuinely rectangular data. Introduce a `DispatchTable` with a flexible narrative column and compact metadata tracks.
- Amend `DESIGN.md` to document both table families, the semantic badge taxonomy, role-specific typography, board composition and responsive behavior. The existing fixed-width-only rule must not survive unchanged.
- Extend the existing typed view models to expose the fields already available on the wire. Don't duplicate backend aggregations in JavaScript.

Do not spend weeks building a speculative component library before showing a screen. **The first deliverable should be a complete working board, not a gallery of primitives.** Extract common components as that board is built and then reuse them elsewhere.

---

## 5. The board: exact structural recovery

The old visual arrangement was right. Restore this hierarchy:

```text
┌ FLAPBOARD   breadcrumb   mode      identity   Feedback   Theme   Docs   ● LIVE ┐
├──────────────────┬─────────────────────────────────────────────────────────────┤
│ CONCOURSE        │ ● [ID] [STATUS] [DEPARTURE TITLE...........]  3/24 NEXT ▸ II │
│ ▣ All Lines   21 │                                                             │
│   Surveys      3 │ ┌ FLOW HEALTH ─────────────────┐ ┌ WAITING ON OTHER LINES ┐ │
│   Roadmap     11 │ │ 6h [24h] 7d     cleared ▰▰▰ │ │ project 4  project 3   │ │
│   Outbox       2 │ │ Waiting     …      spark     │ │ project 2  +18 more    │ │
│   Inbox        1 │ │ In Transit  …      meter     │ │                        │ │
│                  │ │ Friction    …      meter     │ │ Active surveys  ▰▰░░   │ │
│ LINES      ↓  ↑  │ │ Cleared     …      spark     │ └────────────────────────┘ │
│ tillr     24  7  │ └──────────────────────────────┘                            │
│ yolo-jail 11 23  │                                                             │
│ flapboard  4  3  │ DISPATCH BOARD ──────────────────────────────────────────── │
│ More lines …     │ [Active 21] All Open Triaged In Progress …   Search  Kind   │
│                  │ ID       LINE       STATE         DISPATCH      AGE  WHO    │
│ SIDINGS          │ ACME-14  acme   [OPEN] bug high   Title …       2m   team   │
│   Sidings    4   │                                  labels  💬3  major          │
└──────────────────┴─────────────────────────────────────────────────────────────┘
```

### 5.1 Topbar and sidebar

**Reference:** old `board.html:30–158`, `style.css:139–247,525–655`.  
**Current:** `AppShell.tsx:95–138,197–339`, `tokens.css:379–401,552–675`.

- Restore the station topbar as a compact, purposeful control strip. Keep the existing train and brand. Restore contextual breadcrumbs, DEV/READ-ONLY, human-auth status, feedback action, document destination and live connection.
- Feed the shared shell the station state on every route, rather than making optional props that six routes never supply. Put live state in one predictable location.
- Restore the 240–250px desktop rail, section labels, icons, active row fill and well-defined numerals. Use the existing top/other partition rather than rendering every quiet line at full height.
- Restore green `↓ incoming` and blue `↑ outgoing` counts with explanatory accessible labels. Preserve the later open/total requirement by retaining total information in the expanded line details or a clearly labeled secondary treatment. Don't mislabel a total as outgoing.
- Show all-lines and Sidings counts, and distinguish unavailable data from a genuine zero.
- Keep the current search capability, but collapse quiet lines by default and expand matching groups while filtering.
- On mobile, use a compact navigation disclosure or drawer. Never place forty lines of navigation ahead of the user's work.

### 5.2 Solari departure display

**Reference:** old `board.html:160–172,987–1178`, `style.css:248–524`.  
**Current:** `BoardPage.tsx:100–107`, `SplitFlapTicker.tsx:1–19`.

Turn the present character renderer into a building block inside an actual ticker.

- Source items from `view.TickerTickets`, not a synthetic count.
- Show canonical ID, lifecycle state and title; link to the displayed ticket.
- Restore the full-width housing, lamp, two-face flap treatment, fixed character rhythm, counter, Next and Pause/Play.
- Measure available width and allocate cells on resize. Preserve the visual housing even for short titles. Keep full accessible text independently of decorative cells.
- Restore the old approximately 4.6-second rotation, persisted pause state and staggered flip. Respect reduced motion. Pause while appropriate for keyboard interaction.
- Preserve the selected item by canonical ID through SSE refresh when it still exists; safely handle removal, zero items and one item.
- Keep the overall board counts elsewhere. They are useful; they are not a departure ticker.

### 5.3 Paired health and context instruments

**Reference:** old `board.html:174–350`, `style.css:3648–3653,3772–3829`.  
**Current:** `BoardPage.tsx:191–243`.

Restore the old desktop pairing, approximately `1.45fr 1fr` at 1100px and above. Stack below the breakpoint.

**Left:**

| State | Now | Detail | Window | Trend |
|---|---|---|---|---|
| Waiting | `WaitingCount` | Untriaged, inbox as applicable | `CreatedInWindow` | Amber sparkline |
| In Transit | `InTransitCount` | Moving and triaged | Active now | Blue proportional bar |
| Friction | `OpenBugsCount` | High/urgent and needs-info | Active now | Stalled proportion |
| Cleared | `DoneCount` | All time | `ClearedInWindow` | Green sparkline |

Restore the window selector to this instrument, plus the all-time cleared ratio and compact mix bar. Use aligned tabular numerals. Restore clickable state drilldowns and bucket details from `PointsJSON`.

Do not add overlapping friction metrics together and call them unique tickets.

**Right:**

- Render waiting projects as linked chips targeting the selected project's outgoing section, equivalent to the old `/?project=…#outgoing`.
- Show the open count in the chip and put filed totals in secondary context.
- Bound the initial display for large fleets: two or three rows, then a meaningful `+N more` disclosure. The current 21 repeated sentences should never determine the height of the board.
- Restore the active survey strip, progress and project-specific response state.
- On single-project views, use the existing selected-project details and incoming/outgoing overview.

### 5.4 Segmented filter bar

**Reference:** old `board.html:417–470`.  
**Current:** `BoardPage.tsx:113–189,245–264,328–353`.

- Put filters next to the Dispatch Board heading, immediately above the results.
- Restore counted status segments with an unmistakable selected state.
- Keep instant search and URL synchronization; add a clear search action and useful matching feedback.
- Keep the kind selector, and make project selection an integrated contextual control rather than one of five undifferentiated fields.
- Forward priority, severity, topic and label through the existing API.
- Make project, state, kind, exceptional priority, label, topic and severity chips actionable. Clicking them should toggle the corresponding filter without discarding unrelated query parameters.
- Preserve current active-filter removal, onboarding, filtered-empty and CLI hints.

### 5.5 Dispatch board

**Reference:** old `board.html:472–535,576–699`, `style.css:3838–4002`.  
**Current:** `BoardPage.tsx:33–73`, `DenseTable.tsx:30–58`.

This is the main event. Do not preserve the current column schema.

| Column | Behavior |
|---|---|
| **ID** | Canonical ID, warm amber ink, strong weight, real ticket link. Never the full slug as the visible identifier. |
| **LINE** | Restrained project chip. Omit on a single-project incoming view. Change to TARGET LINE on outgoing rows. |
| **STATE** | One compact group: distinct status treatment, quieter kind, non-normal priority only. |
| **DISPATCH** | Flexible primary track. Readable title in foreground ink, inline labels/topics, reply count, optional search snippet and conditional secondary flags. |
| **UPDATED** | Compact right-aligned relative time with exact timestamp available. |
| **REPORTER** | `ReporterDisplay`, with the fuller authorized description available on demand. |

Restore separate visual semantics for status, urgency and severity. A high-priority ticket must stand out without forcing the reader to scan a distant `high` text column. Bring back survey, external, CI, trust, quarantine and sensitivity indicators where the view warrants them.

Use the old compact metadata/remaining-width title layout as the starting point. Prefer a bounded two-line title to systematic single-line clipping. Keep ordinary rows compact; allocate extra space only when useful information exists. Don't reserve blank metadata lines on plain tickets.

Restore the legend, recently cleared rows using the same row vocabulary, and the outgoing section on project views. Make row navigation convenient while preserving independent links, text selection and keyboard access.

On mobile, reflow each logical row into a compact reading order rather than shrinking seven desktop columns into a 350px table.

---

## 6. The other six routes

Do not treat these as six identical CRUD pages with different headings. The original templates provide a useful specification for each. There are also current improvements worth preserving.

| Route | Recovery work |
|---|---|
| **Ticket** | The current implementation is closest to salvageable. Keep its Markdown, branching discussion, dependency graph, PR actions, upstream handling and sticky inspector. Restore the old integrated ID/status/title/body hierarchy, compact metadata rail, label/watchers treatments, relationship links and visually distinct comment headers. Put breadcrumb and station context in the shared shell. Preserve the newer requirement that dependencies remain prominent at 1280×800; don't bury them under a long body or restore the old narrow graph placement. **Evidence:** old `ticket.html:160–255,327–424`; current `TicketPage.tsx:699–730,845–917,1014–1031`, `TicketPage.css:1–45`. |
| **Sidings** | Pair the compact source summary and missing-repo counts with the upstream readiness disclosure. Restore segmented status filters. Reuse `DispatchTable` with SIDING / STATE / FRICTION & REPRO / UPDATED / REPORTER semantics and omit constant source on a scoped view. Keep the source directory and setup commands, but put the directory in navigation or a disclosure so it doesn't bury the work queue. Preserve `/external`. **Evidence:** old `external.html:152–180,257–280`; current `SidingsPage.tsx:52–80,106–151,199–227`. |
| **Surveys** | Restore the fleet comparison table: sponsor, status, survey, responded, acknowledged, pending, skipped, progress and updated. Keep the current response disclosure and CLI-only response hint. The current vertically repeated list makes comparison unnecessarily difficult even though the counts are typed. Restore counted segmented tabs and a calm actionable empty state. **Evidence:** old `surveys.html:142–174`; current `SurveysPage.tsx:58–137`, `uiTypes.ts:131–159`. |
| **Outbox** | Preserve the newer pending-first ordering. Use compact aligned pending-action rows with clear decision, target, provenance and safety information. Pair the gate summary with session/host-command status where space permits; collapse secondary explanatory content when actionable items exist. One clear empty-state explanation beats six empty bordered sections. Keep all existing human-auth, read-only and rejection safeguards. **Evidence:** old `outbox.html:142–215,229–445`; current `OutboxPage.tsx:409–477`. |
| **Roadmap & Docs** | Restore the compact publication/verification strip and adjacent Entries and Docs tables. Surface section, status, visibility, materialized ticket and authorized origin links; show the selected audience/source view. Keep document selection/reading, project routing and CLI-only version approvals. The Go model still includes `ViewLabel` and conditional `AudienceCards`, absent from the TS section shape. Don't resurrect superseded browser approval behavior. **Evidence:** old `roadmap.html:144–219`; current `RoadmapPage.tsx:40–113`, `uiTypes.ts:162–193`, `embed.go:495–545`. |
| **Feedback** | Restore the paired composer and delivery-status panel, title/kind row, full-width Markdown textarea, deliberate action hierarchy, readiness bar and contextual fallback. Keep current successful-submission, disabled and error handling. Stop stacking the composer, two status tables and fallback as independent full-width sections. **Evidence:** old `feedback.html:133–230`; current `FeedbackPage.tsx:57–90,127–198`. |

Across all seven, retain the later product rulings in `docs/design/web-ui-persona-flow-decisions.md:31–45,54–61`: one shell, continuous SSE, three-state theme, CLI-only survey responses/roadmap approvals/general filing, and the 1280×800 primary acceptance viewport.

---

## 7. Execution plan: four coherent deliveries, not thirty cosmetic tickets

### Delivery 1 — Establish the reference and the failing contract

**Outcome:** everyone agrees on what is being restored before another visual change lands.

1. Run the old renderer from `d8cb34f` beside HEAD against equivalent, isolated copies of the same seeded store.
2. Capture all seven routes in dark and light with the same browser, fonts, viewport and deterministic time. Include a real populated fixture for every route; several historical screenshots show only empty states.
3. Add a second stress fixture modeled on the owner's screenshot: many lines, 171+ tickets, 20+ waiting projects, mixed priorities/severity, long IDs and titles, replies, active surveys, external work and pending approvals.
4. Inventory the old template regions, actions and conditional states. Recover the meaningful assertions from the deleted rendering tests.
5. Write failing React/browser expectations for the missing board regions and interactions. Amend `DESIGN.md` and the contradictory table/ticker tests in the same recovery effort.

Do not make the current broken screenshots the acceptance target.

### Delivery 2 — Restore the complete board and shared shell

**Outcome:** one side-by-side comparison that is unmistakably Flapboard again.

Implement the shell, departure display, paired instruments, controls and dispatch-row hierarchy together. Extend TypeScript projections and filters as needed. Port the relevant old CSS in scoped pieces. Test desktop and mobile during implementation.

**This is the first visual approval checkpoint.** Show the original, current and recovered board side by side, in both themes, at 1280 and 1440, plus the busy-fleet case at 1920 and mobile. Don't declare this delivery finished on the strength of a green build.

Returning a beautiful, complete board is higher leverage than spreading the same effort thinly across seven routes.

### Delivery 3 — Apply the proven visual language across the remaining routes

**Outcome:** no seven-page patchwork.

- **Ticket and Sidings:** share ticket identity, state, labels, replies, external flags and rich row conventions.
- **Surveys and Roadmap:** share true comparison tables, publication strips, progress instruments and drilldowns.
- **Outbox and Feedback:** share paired status/action layouts, action rows, readiness disclosures and command-copy affordances.

Review each pair with populated, empty, unavailable and restricted states. Keep the same shared shell throughout.

### Delivery 4 — Make regression prevention real

**Outcome:** a future rewrite cannot repeat this failure unnoticed.

Run the full fixture and viewport matrix. Review the visual diffs. Fix scale and responsiveness, extract only demonstrated common patterns, remove obsolete styles, and refresh the shipped reference docs from the accepted results.

Assign **one visual owner** for the composition and final cross-route review. Independent implementation work is fine; independent definitions of what looks finished are not.

---

## 8. Verification that would actually have caught this

### Layer 1: semantic parity tests

Test the rendered product using rich, recognizable fixture values.

For the board, require that:

- A specific canonical ID is visible and its link uses the correct ticket destination.
- Label, topic, severity, reporter, comment count, survey progress and exceptional priority visibly survive rendering.
- Changing outgoing counts changes the correct sidebar indicator.
- The four health states, their details and the correct two time series are present.
- A waiting chip takes the operator to that project's outgoing work.
- Selecting a project removes the incoming LINE column and exposes TARGET LINE on outgoing work.
- Every chip filter changes the URL **and** the server request and survives reload.
- Next, Pause, resume and SSE list changes work on actual departure tickets.
- Unknown, zero, hidden, inapplicable and unavailable values remain distinct.

Use the same principle for the other six surfaces. Include positive controls and intentionally remove a field or component once to establish that its test fails.

### Layer 2: route-specific geometry and information density

Retain the existing 56-way matrix, but change what counts as success.

- Identify each route's **principal work surface** explicitly. Count dispatch tickets, survey records or pending approvals, not arbitrary table rows.
- At 1280×800, require meaningful dispatch rows, 3–5 actionable approvals on the populated Outbox fixture, and visible dependency context on the ticket fixture.
- Gate the board's first work-row position with a fixture-specific budget. The existing legacy baseline has the first board row around Y=460px at 1280 and 1440. Use that as a starting reference, not an excuse to delete information.
- Assert desktop health/context pairing, compact meters, bounded waiting content, and usable title allocation. Check whether individual important cells actually clip.
- On mobile, assert access to the primary content within a reasonable first scroll, readable titles and tappable controls. An overflow-free but unreadable table fails.
- Treat row height and count as **guardrails after required content is present**, not independent optimization objectives.
- Give Ticket, Surveys and Roadmap meaningful nonzero fixtures or explicit content-region tests. Don't accept a gutter-only pass as parity.

### Layer 3: reviewed visual baselines

Bring back screenshots correctly.

1. Use the old screenshots and matched-seed old renderer as design references during recovery.
2. Freeze clocks, relative times, fonts, data order, ticker position and motion for captures.
3. Once the recovered screens are visually accepted, establish those as the new approved Playwright baselines.
4. Compare whole pages and critical regions: station chrome, paired instruments, representative rich rows, inspector, approval rows and composer.
5. Publish old/new/diff triptychs on pull requests. Never silently regenerate baselines in the same automated step that claims success.

Allow deliberate improvements over the old renderer. The objective is reviewed continuity, not pixel-perfect preservation of every legacy defect.

### Layer 4: retain behavioral and implementation checks

Keep Vitest, Storybook, real-browser SSE journeys, error monitoring, scope tests, contrast, keyboard access, theme persistence and clipping checks. They test different things.

Change the assertions that hardcode the degraded product: counts-only ticker, exact generic table treatment, and universal blue ticket-title expectations where the recovered hierarchy intentionally differs.

Add full-page Storybook stories **including the real shell**, not just isolated `BoardContent` inside a router (`BoardPage.stories.tsx:6–23`). Include fixtures that resemble actual traffic rather than three convenient tickets.

The acceptance rule should be simple:

> **No page is complete until it carries the required information, supports the required interactions, fits the target viewport, and has been visually reviewed against the agreed reference. A green build establishes none of the last three by itself.**

---

## Final assessment

**P0 — the original parity claim should be considered failed.** The application loads and basic workflows operate, but a substantial part of the operator interface was never ported. The board is missing core information and interactions, not decorative polish.

**P1 — correct the acceptance model before continuing UI work.** The current tests are useful for reliability but insufficient for fidelity, and some actively enforce the wrong result.

**P1 — recover the interface through a reference-driven React port.** Start with the shell and complete board. Reuse the Go models, existing React infrastructure and proven design. Then transfer those patterns to the remaining routes.

The most important instruction for the next implementation pass is this:

**Do not ask an implementer to “improve the styling of the React board.” Ask them to “restore the complete operator experience of `b5846ed^:internal/web/templates/board.html` and its corresponding CSS in the current React application, showing matched-data before/after screenshots and explicitly accounting for every omitted region and interaction.”**

Those are profoundly different assignments. The first is how we got the last several baby steps. The second is how we get Flapboard back.
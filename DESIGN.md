# Flapboard DESIGN.md

Canonical design system for Flapboard's Web UI (`frontend/`). Tokens live in
[`frontend/src/design-system/tokens.css`](./frontend/src/design-system/tokens.css); primitives live in `frontend/src/design-system/`;
every primitive is documented and auditable in Storybook (`just storybook`, static build
via `just storybook-build`). Plan: [`docs/design/vite-react-storybook-web-ui-plan.md`](docs/design/vite-react-storybook-web-ui-plan.md).

## 1. Themes

Two themes, switched with `data-theme` on the root (`<html>` in the app, a frame element in Storybook). `AppShell` scopes its own toggle to `.ds-shell[data-theme]` and never writes the document root.

| Theme | Selector | Character |
|---|---|---|
| Dark — Softened Night Concourse | `:root` (default) | Layered charcoal surfaces; no pure black, no harsh white. |
| Light — Warm Grand Central Limestone | `[data-theme="light"]` | Warm stone and alabaster surfaces; no `#fff`. |

The theme choice persists in `localStorage` under `flapboard-theme` and is restored on load.
The Dark/Light toggle is in the top bar of `AppShell` and in the Storybook toolbar.

### 1.1 Surfaces (elevation ladder)

| Token | Dark | Light | Use |
|---|---|---|---|
| `--surface-0` | `#0a0c10` | `#e8e4dc` | top bar, sidebar |
| `--surface-1` | `#0f1218` | `#f3f0e9` | page canvas (`--bg`) |
| `--surface-2` | `#161b24` | `#faf8f4` | panels, tables (`--panel`) |
| `--surface-3` | `#1e2533` | `#ede9e0` | hover, active, nested controls (`--panel-alt`) |

### 1.2 Text and status

| Token | Dark | Light | Use |
|---|---|---|---|
| `--text` | `#ced6e2` | `#1f242d` | primary text |
| `--text-secondary` | `#98a4b7` | `#485161` | labels, table headers |
| `--muted` | `#6f7c91` | `#697385` | annotations: `no data`, `—` |
| `--amber` | `#eab346` | `#a86800` | amber fills, borders, ticker, bar accents (non-text) |
| `--amber-ink` | `#eab346` | `#8a5600` | amber **text**: warn badges, reply pills, counts |
| `--green` | `#38c172` | `#16794d` | ok / live |
| `--blue` | `#5da6f5` | `#1a5eb5` | info |
| `--red` | `#e86f6f` | `#bf2f2f` | danger / refused |
| `--teal` | `#38d2ba` | `#0c756b` | bar fills |

Borders: `--border` (8% / 10% alpha) and `--border-strong` (14% / 18% alpha).

## 2. Contrast floors

- **Text ≥ 13px (body, table cells, labels): 4.5:1** (WCAG AA).
- **Non-text UI, large text, and annotations (`no data`, `—`): 3:1.**
- Measured on the panel surface (`--surface-2`):

| Token | Dark on panel | Light on panel | Floor met |
|---|---|---|---|
| `--text` | 11.79 | 14.68 | 4.5 |
| `--text-secondary` | 6.85 | 7.54 | 4.5 |
| `--amber-ink` | 5.70+ | 5.80 (panel), 5.02 (on `--amber-dim` reply-pill tint) | 4.5 — use for all amber text |
| `--amber`, `--green`, `--blue`, `--red`, `--teal` | 5.70–9.12 | 3.97–4.26 (amber, not for text), 5.11, 5.98, 5.40, 5.25 | 4.5 for text on dark; light `--amber` is non-text only (fills, borders), never text |
| `--muted` | 4.08 | 4.51 | 3:1 for annotations. Do not use `--muted` for body text in dark panels. |

Amber text uses `--amber-ink` in both themes; the raw `--amber` value is never used for text, regardless of size or weight, because the light value measures below 4.5:1 and 13px bold does not exempt normal text from WCAG AA.

Status is never carried by colour alone: badges and notices also carry a text label and a `data-tone` attribute.

## 3. Typography and numerals

- Sans: `--sans` (system UI stack). Mono: `--mono` for IDs, commands, and code.
- Base size 13px, line-height 1.5. Band titles are 12px uppercase with `0.04em` tracking.
- Numbers in tables and counts use `font-variant-numeric: tabular-nums` (`.ds-num`, right-aligned).
- Spacing rhythm: 4px scale (`--s-1` … `--s-8`).

## 4. Tables: explicit widths

Every dense operator table uses one of two explicit primitives. Unstructured ad-hoc auto-width
tables remain disallowed.

| Family | Primitive | Use | Column sizing | Mobile (`<= 860px`) |
|---|---|---|---|---|
| Rectangular matrix | `DenseTable` | Numerical and status matrices: Flow Health, Outbox gate summary, Feedback delivery status, Surveys fleet comparison, Roadmap docs and entries | Every column **must** declare an explicit `width` in px. The primitive emits a `<colgroup>` with one `<col style="width: Npx">` per column and sets `table-layout: fixed` with the table width equal to the sum of column widths. | Scrolls safely or collapses cleanly, with `0px` horizontal page overflow. |
| Narrative queue | `DispatchTable` | Ticket queues: Dispatch, Recently Cleared, Outgoing, and Siding tickets | Compact metadata tracks (`ID`, optional `LINE` or `TARGET LINE`, `STATE`, `UPDATED`, `REPORTER`) plus one flexible remaining-width narrative track (`DISPATCH` or `FRICTION & REPRO`). Titles wrap to a bounded two lines. Inline metadata (labels, topics, reply pill, severity, external and trust flags, search snippets) appears only when present, so plain tickets reserve no blank vertical space. | Reflows each logical row into a compact stacked layout instead of squeezing 6–7 desktop columns into a `390px` viewport. |

`DenseTable` rules:

- Cells clip with an ellipsis (`overflow: hidden; text-overflow: ellipsis; white-space: nowrap`).
  Only `wrap` tables allow wrapping (`data-wrap="true"`), and wrapped content uses
  `overflow-wrap: anywhere` so it can never widen the page.
- Fixed-width `colgroup` rules apply to the rectangular `DenseTable` family only. They do not
  constrain `DispatchTable`.

### 4.1 Role-specific typography and canonical IDs

- **Visible ticket IDs** always render the canonical `Ticket.id` (for example `ACME-14`) in `--mono`,
  strong weight, and `--amber-ink` (never raw `--amber`). The ID links to `/tickets/<DisplayID>`,
  using `DisplayID || Ticket.id` for the URL only. The full slugged `DisplayID` is never the visible
  ID cell.
- **Dispatch titles** use primary ink (`--text`) in the sans stack, bounded to two lines in the
  narrative track rather than clipped to one line in a fixed pixel column.
- **Metadata and numerals:** headers and quiet metadata use `--text-secondary`. `--muted` is reserved
  for `no data` and `—` annotations. Counts, percentages, and ages use tabular numerals (`.ds-num`).

## 5. Honest absence

Absence is always explicit. The one primitive that decides it is `HonestValue`:

| Input | Render | Meaning |
|---|---|---|
| `inapplicable` | `—` | the field does not apply to this row |
| `null`, `undefined`, `""` | `no data` | the value is unknown |
| `0` | `0` | a real zero |

Rules:

- Never render an unknown count as `0` and never render a real zero as `no data`.
- `ReplyPill` shows `no data` for an unknown reply count and `0 replies` for zero.
- `BarInline` renders no meter for an unknown value; zero is an empty meter labelled `0`.
- `StateCluster` counts follow the same rules as `HonestValue`.

## 6. Primitives and badge taxonomy

| Primitive | File | Purpose |
|---|---|---|
| `AppShell` | `AppShell.tsx` | top bar with Dark/Light toggle (persisted), sidebar with line filter |
| `Band` | `Band.tsx` | titled panel section |
| `DenseTable` | `DenseTable.tsx` | dense table with explicit px widths ([§4](#4-tables-explicit-widths)) |
| `StateCluster` | `StateCluster.tsx` | lifecycle state counts ([§5](#5-honest-absence)) |
| `Badge` | `Primitives.tsx` | taxonomy label: `neutral`, `ok`, `warn`, `danger`, `info` |
| `ReplyPill` | `Primitives.tsx` | discussion reply count |
| `BarInline` | `Primitives.tsx` | proportional bar with a value |
| `CmdCopy` | `Primitives.tsx` | host-only CLI command with copy button (`Copied` / `Copy failed`) |
| `HonestValue` | `Primitives.tsx` | the absence rule ([§5](#5-honest-absence)) |
| `EmptyState` | `Primitives.tsx` | calm empty collection state |
| `Notice` | `Primitives.tsx` | inline status message, tones `info`, `warn`, `danger` |
| `Disclosure` | `Primitives.tsx` | native `details`/`summary` |
| `SplitFlapTicker` | `SplitFlapTicker.tsx` | fixed-width mechanical cells for a status message |
| `DispatchTable` | `DispatchTable.tsx` | narrative ticket queue family ([§4](#4-tables-explicit-widths)) |

### 6.1 Semantic badge taxonomy

Status, priority, severity, and directional counts each have a distinct treatment and a text label.
Colour is never the only signal.

- **Lifecycle status (`STATE` cluster):** a status badge (`open`, `triaged`, `in_progress`,
  `needs_info`, `paused`, `resolved`, `closed`, `wontfix`) paired with quieter kind text (`bug`,
  `feature`, `task`).
- **Exceptional priority:** shown inline in the `STATE` cluster only when non-normal (`urgent`,
  `high`, `low`). `normal` priority is omitted rather than repeated in its own column.
- **Severity and dispatch flags:** `blocker`, `major`, and `minor` severity, survey progress,
  external short refs, and CI, trust, quarantine, or sensitivity indicators render inline in the
  `DISPATCH` cell only when present.
- **Replies:** a nonzero comment count renders as an inline reply pill in the `DISPATCH` cell
  (for example `3 replies`, with an accessible title). Zero replies render no placeholder.
- **Directional line counts (sidebar):** an incoming open count with `↓` (green) and an outgoing
  count with `↑` (blue), each with an accessible label. Totals stay secondary and are never labelled
  as outgoing.

Badge tones map to tokens: `ok` → `--green`, `warn` → `--amber`, `danger` → `--red`, `info` → `--blue`, `neutral` → `--text-secondary`.

## 6.2 Concourse departure display

- `SplitFlapTicker` remains the mechanical cell primitive. Its accessible text is independent of
  the decorative cells.
- The Concourse departure display is a full-width mechanical housing fed by `view.TickerTickets`,
  never by a synthetic counts string. It shows the canonical ID, lifecycle state, and title of a
  departure ticket, linked to that ticket. It also has a live lamp, an item counter (`N/M`), and
  `Next` and `Pause` controls.
- Fixed character cells fill the available housing width. Trailing blank flaps are valid housing
  behaviour, not a defect.
- The flip is staggered and respects `prefers-reduced-motion`. The selected canonical ID survives
  SSE refreshes.
- Overall board counts live in Flow Health and the status segments, not in the departure display.

## 6.3 Concourse board composition

- **Shell:** one `AppShell` with a station topbar (brand, breadcrumbs, `DEV` or `READ-ONLY`, identity,
  Feedback, the `auto`/`light`/`dark` theme control, Docs, and the `● LIVE` indicator) and a grouped
  sidebar (`CONCOURSE`, `LINES` with `↓`/`↑` counts and collapsed quiet lines, `SIDINGS`). On mobile
  the sidebar becomes a drawer or disclosure, so navigation never pushes primary content below the
  first screen.
- **Paired instruments (`>= 1100px`, about `1.45fr 1fr`, stacked below):** on the left, a four-row
  Flow Health (`Waiting`, `In Transit`, `Friction`, `Cleared`) with a `6h`/`24h`/`7d` window
  selector, an all-time cleared ratio, and `160×32` sparklines. On the right, a bounded
  `Waiting on Other Lines` list of chips that link to `/?project=<slug>#outgoing` (two or three rows,
  with `+N more`), plus an active surveys strip.
- **Filter bar:** directly above the Dispatch heading. It has counted status segments, instant
  URL-synced search with a clear action, kind and project selectors, and forwards `priority`,
  `severity`, `topic`, and `label` to `/v1/ui/board`. Clicking a row chip toggles a filter without
  dropping unrelated query parameters.
- **Dispatch Board:** a `DispatchTable` with `ID`, `LINE` (omitted on single-project incoming views,
  `TARGET LINE` on single-project outgoing views), `STATE`, `DISPATCH`, `UPDATED`, and `REPORTER`,
  plus a table legend. `Recently Cleared` uses the same row vocabulary with a `CLEARED` column. A
  single-project view adds an `Outgoing` section.
- **Preserved rulings:** survey responses, roadmap version approvals, and general ticket filing stay
  CLI-only with copyable `CmdCopy` commands. `1280×800` stays the primary above-the-fold viewport,
  and the four canonical personas are unchanged.

## 6.4 Mobile reflow

- At `<= 860px`, a `DispatchTable` row becomes a stacked block: ID and state first, then the title
  (readable and tappable), then inline metadata. The `DenseTable` families keep their own mobile
  rules from [§4](#4-tables-explicit-widths).
- Primary content is reachable within the first scroll. Controls keep tappable targets, and an
  overflow-free layout that leaves titles unreadable does not pass.

## 7. Operator viewport presets

Storybook exposes four viewport presets (defined in [`frontend/.storybook/preview.tsx`](./frontend/.storybook/preview.tsx)):

| Preset | Size |
|---|---|
| `desktop1280` | 1280×800 |
| `desktop1440` | 1440×900 (default) |
| `desktop1920` | 1920×1080 |
| `mobile390` | 390×844 |

Each primitive story must render without overflow at the presets it targets, and the `Narrow` story of each primitive uses `mobile390`.

## 8. Empty states and copy

- Empty collections use `EmptyState` with a short title and one sentence saying what would appear there.
- Read-only or locked actions show a `Notice` and a copyable host command (`CmdCopy`). The UI never mutates host `config.yaml`.

## 9. Anti-patterns

- Auto-width tables in dense views. `DenseTable` columns without a px width.
- Narrative ticket queues squeezed into fixed-width columns. Use `DispatchTable` instead.
- Ticket IDs shown as the slugged `DisplayID`. Show the canonical `Ticket.id`.
- A counts-only departure ticker in place of `view.TickerTickets`.
- Ordinary `normal` priority repeated in its own column, or empty flag or reply containers on
  plain rows.
- Showing `0` for unknown data, or `no data` for real zeros.
- Colour-only status (always pair a tone with a label).
- `#fff` or `#000` surfaces.
- Using `--muted` for body text on the dark panel.
- Stories that exist for only one theme or viewport when the primitive is theme-sensitive.

## 10. Storybook workbench

- Stories live beside primitives as `*.stories.tsx` under `frontend/src/design-system/`.
- Every primitive has stories for normal, light, wrapped or long, clipped, `no data`, `—`, and narrow states where they apply.
- Toolbar: **Theme** (Dark / Light) and **Viewport** (the four presets in [§7](#7-operator-viewport-presets)). The viewport uses Storybook's built-in viewport tool, which resizes the preview iframe itself so CSS media queries see the preset width.
- `just storybook-build` must build with zero errors and no warnings beyond Vite's chunk-size advisory.

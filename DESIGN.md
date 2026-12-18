# Flapboard DESIGN.md

Canonical design system for Flapboard's Web UI (`frontend/`). Tokens live in
`frontend/src/design-system/tokens.css`; primitives live in `frontend/src/design-system/`;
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

- `DenseTable` is the only dense table. Every column **must** declare an explicit `width` in px.
  The primitive emits a `<colgroup>` with one `<col style="width: Npx">` per column and sets
  `table-layout: fixed` with the table width equal to the sum of column widths.
- Cells clip with an ellipsis (`overflow: hidden; text-overflow: ellipsis; white-space: nowrap`).
  Only `wrap` tables allow wrapping (`data-wrap="true"`), and wrapped content uses
  `overflow-wrap: anywhere` so it can never widen the page.
- Auto-width tables are not allowed in the dense operator views.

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
| `DenseTable` | `DenseTable.tsx` | dense table with explicit px widths (§4) |
| `StateCluster` | `StateCluster.tsx` | lifecycle state counts (§5) |
| `Badge` | `Primitives.tsx` | taxonomy label: `neutral`, `ok`, `warn`, `danger`, `info` |
| `ReplyPill` | `Primitives.tsx` | discussion reply count |
| `BarInline` | `Primitives.tsx` | proportional bar with a value |
| `CmdCopy` | `Primitives.tsx` | host-only CLI command with copy button (`Copied` / `Copy failed`) |
| `HonestValue` | `Primitives.tsx` | the absence rule (§5) |
| `EmptyState` | `Primitives.tsx` | calm empty collection state |
| `Notice` | `Primitives.tsx` | inline status message, tones `info`, `warn`, `danger` |
| `Disclosure` | `Primitives.tsx` | native `details`/`summary` |
| `SplitFlapTicker` | `SplitFlapTicker.tsx` | fixed-width mechanical cells for a status message |

Badge tones map to tokens: `ok` → `--green`, `warn` → `--amber`, `danger` → `--red`, `info` → `--blue`, `neutral` → `--text-secondary`.

## 7. Operator viewport presets

Storybook exposes four viewport presets (defined in `frontend/.storybook/preview.tsx`):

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

- Auto-width tables in dense views, or columns without a px width.
- Showing `0` for unknown data, or `no data` for real zeros.
- Colour-only status (always pair a tone with a label).
- `#fff` or `#000` surfaces.
- Using `--muted` for body text on the dark panel.
- Stories that exist for only one theme or viewport when the primitive is theme-sensitive.

## 10. Storybook workbench

- Stories live beside primitives as `*.stories.tsx` under `frontend/src/design-system/`.
- Every primitive has stories for normal, light, wrapped or long, clipped, `no data`, `—`, and narrow states where they apply.
- Toolbar: **Theme** (Dark / Light) and **Viewport** (the four presets in §7). The viewport uses Storybook's built-in viewport tool, which resizes the preview iframe itself so CSS media queries see the preset width.
- `just storybook-build` must build with zero errors and no warnings beyond Vite's chunk-size advisory.

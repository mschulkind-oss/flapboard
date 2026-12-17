---
title: "Happy Path Onboarding: Web UI Onboarding and Refusals"
status: accepted
stage: CURRENT
verified: 2026-12-17
verified_commit: 9dec35a
covers:
  - internal/web/embed.go
  - internal/web/static/style.css
  - internal/web/templates/board.html
  - internal/web/templates/external.html
  - internal/web/templates/surveys.html
  - internal/web/templates/outbox.html
  - internal/web/templates/roadmap.html
  - internal/server/server.go
  - internal/server/human_auth.go
tags: [web, ui, onboarding, read-only, human-auth, empty-states]
summary: "How Flapboard's embedded Web UI renders calm first-run onboarding, 1-click Clear filters, copyable empty states, and --read-only / human-auth refusal notices without browser-side host mutation."
---

# Happy Path Onboarding: Web UI Onboarding and Refusals

**Status:** Verified 2026-12-17 against `9dec35a`.

Flapboard's embedded Web UI follows calm `Operate`-mode onboarding: brand-new hubs show an auto-vanishing first-run card, filtered-out views offer a 1-click reset, empty queues explain what belongs there with click-to-copy CLI commands, and disabled controls under `--read-only` or unauthenticated human sessions explain why and name the exact host command without mutating host state from the browser.

## Concourse Three-Way Empty State

The [Concourse](./README.md#shared-vocabulary) template (`internal/web/templates/board.html`) distinguishes three zero-ticket states using `len(.Sidebar.AdoptedProjects)` and `BoardData.HasActiveFilter()`:

1. **Brand-new hub (`0` adopted projects, `!HasActiveFilter`):** Renders a calm first-run card (`#first-run`, *"Welcome to Flapboard. No lines are adopted yet."*) with click-to-copy starter commands for adopting a line (`flapboard adopt my-project`) and filing onto a [Siding](./README.md#shared-vocabulary) (`flapboard file --siding my-tool --kind bug --title "..."`). The card disappears automatically once any project is adopted or any filter is applied.
2. **Filtered empty (`HasActiveFilter`):** Renders *"No incoming tickets match the current filter."* with a 1-click **Clear filters** link back to `/`.
3. **Adopted hub, unfiltered empty (`> 0` adopted projects, `!HasActiveFilter`):** Renders calm *"No incoming tickets yet."* with neither onboarding chrome nor a redundant reset link.

`BoardData.HasActiveFilter()` returns `true` when any narrowing filter (project, kind, priority, severity, topic, label, search query, or a non-default status) is non-empty after whitespace trimming. The time window (`SelectedWindow`) and baseline `"active"` status do not count as active filters.

> [!WARNING]
> Do not count `SelectedWindow` or the default `"active"` status as an active filter in `BoardData.HasActiveFilter()`. Doing so classifies a fresh hub's default `/` landing view as filtered-empty, hiding the first-run card behind a bogus **Clear filters** button.

## Copyable Empty States Across Tabs

`board.html`, `external.html`, `surveys.html`, and `outbox.html` share a client-side click-to-copy pattern: a `.cmd-copy` flex row pairs a `<code>` snippet with a `.copy-cmd` button carrying `data-copy="..."`. Clicking the button calls [`navigator.clipboard.writeText`](https://developer.mozilla.org/en-US/docs/Web/API/Clipboard/writeText) and swaps the button label to `Copied` on resolve.

- **Sidings (`external.html`):** Filtered empty (active `.Query` or non-open status) renders a 1-click **Clear search** or **Clear filters** link to `/sidings` that preserves `?source=<slug>` when a siding is selected. Unfiltered empty explains that Sidings hold safe, reversible shelf tickets that can be filed upstream from their ticket page, and provides a click-to-copy `flapboard file --siding ...` starter command pre-filled with `.SelectedSource` when selected (falling back to `my-source` in `data-copy`).
- **Surveys (`surveys.html`):** Names the active status filter (when not `all`), explains targeted surveys, offers click-to-copy `flapboard survey --to-all --title "..."`, and displays the single-project `flapboard survey --to <slug> --title "..."` syntax.
- **Outbox (`outbox.html`):** When all seven pending approval queues (`Items`, `QuarantinedItems`, `BuildApprovalItems`, `SkipOutboxItems`, `PolicyProposals`, `BridgeOutboxItems`, `PRActions`) are empty, renders **Outbox is clear.**, summarizes Gate 1, Gate 3, Gate 5/6, and policy change proposals, reassures that gates open only when external work needs a human decision, and offers click-to-copy `flapboard github status`.

## `--read-only` and Human-Auth Refusal Surfaces

Two server-side gates enforce host-only control and pair cleanly with calm `role="status"` Web UI notices:

### Read-Only Enforcement (`readOnlyMiddleware`)

When `flapboard serve --read-only` is active, `readOnlyMiddleware` (`internal/server`) allows `GET`, `HEAD`, and `OPTIONS` requests, plus `POST /login` and `POST /logout` when web auth is enabled. Every other write returns HTTP `403` (`read_only`) with an additive JSON `hint` (see [error ladder](./error-ladder-and-doctor.md#additive-server-json-hints)).

In the Web UI:

- `outbox.html` renders a calm `role="status"` read-only notice with click-to-copy `flapboard serve` and disables approval, rejection, admission, build, and edit buttons (`disabled`).
- `external.html` suppresses repository-edit forms and save controls when `.ReadOnly` is set, pointing host admins to `flapboard github enable`.

### Human-Only Approval Gate (`requireHumanApproval`)

Mutations registered through `humanGatedWebRoute` (Outbox approvals/rejections, admissions, build approvals, policy proposals, PR actions, bridge approvals, and `/ui/github/enable`) plus `POST /v1/tickets/{id}/upstream` pass through `requireHumanApproval` (`internal/server/human_auth.go`):

1. Verifies an admin human session cookie (`hasAdminHumanSession` — named consumer sessions and API bearer tokens do not satisfy human approval).
2. If absent, calls `writeHumanApprovalRequired`:
   - **Browser (`Accept` contains `text/html`):** Returns HTTP `403` HTML (*"Beep boop? Not so fast."*, *"Nothing was changed."*) with a `Cache-Control: no-store` header, a link back to `/outbox`, and the exact dynamic host command `flapboard auth browser --url <origin>` built from `requestOrigin(r)`.
   - **API / non-HTML:** Returns HTTP `403` JSON (`human_approval_required`) naming `flapboard auth browser`.
3. If present, enforces `checkSameOriginCSRF` (returning `403 human_approval_required` on cross-origin requests), refreshes the session cookie, and invokes the handler.

On `/outbox`, an unauthenticated viewer (`.HumanAuthenticated == false`) sees a calm `role="status"` *"Human approval locked"* notice with click-to-copy `flapboard auth browser` before clicking any button.

> [!WARNING]
> Never add a Web UI button that mutates host `config.yaml`, enables GitHub `gh` filing directly from an unauthenticated or read-only browser, or lifts `--read-only`. Host configuration belongs exclusively to host-side CLI commands.

## What Web UI Onboarding Is Not

- **Not a modal walkthrough or alarm banner:** First-run and refusal surfaces stay inline, calm, and styled identically in Dark and Light themes.
- **Not equipped with a Clipboard API fallback:** The shared `.copy-cmd` script relies solely on `navigator.clipboard.writeText`; if the Clipboard API is unavailable (non-secure context) or rejects, no fallback (`execCommand`) or error badge appears.
- **Not yet wired for copyable dynamic commands on `/roadmap` (`roadmap.html`):** The per-project empty-entries line in `internal/web/templates/roadmap.html` currently renders `<span class="cmd-copy"><code>flapboard projects show alpha</code></span>` with a hardcoded `alpha` slug, no `.copy-cmd` button, no `data-copy` attribute, and no clipboard script.
- **Not copy-buttoned on secondary survey syntax:** In `surveys.html`, `flapboard survey --to-all --title "..."` has a `.copy-cmd` button, while the single-line `flapboard survey --to <slug> --title "..."` example is plain inline code.

## What a Designer Can Change Here

- **Complete `/roadmap` empty-state onboarding:** Replace the hardcoded `alpha` slug in `roadmap.html` with the project's `{{.Slug}}` and attach `.copy-cmd` plus the shared clipboard handler.
- **Harden clipboard UX:** Add a rejected-promise fallback (select text or show *"Copy failed"*) in one shared script helper instead of duplicating inline listeners per template.
- **Extend `BoardData.HasActiveFilter`:** Add any new Concourse query filter to `HasActiveFilter()` so filtered-empty views always offer **Clear filters**.

## Current Values

Verified at `9dec35a`. This table owns Web UI filter defaults, onboarding CSS/DOM hooks, read-only bypasses, and human-auth refusal constants for the constellation.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Baseline non-filter board status | `"active"` (ignored along with `SelectedWindow`) | `BoardData.HasActiveFilter` (`internal/web/embed.go`) |
| Fields counted by `HasActiveFilter` | `SelectedProj`, `SelectedKind`, `SelectedPriority`, `SelectedSeverity`, `SelectedTopic`, `SelectedLabel`, `Query`, non-`"active"` `SelectedStatus` | `BoardData.HasActiveFilter` (`internal/web/embed.go`) |
| Onboarding & copy CSS/DOM hooks | `#first-run`, `.first-run-card` (`max-width: 640px`), `.cmd-copy`, `.copy-cmd`, `data-copy`, `.clear-filters`, `.outbox-readonly-notice`, `.upstream-ro-note` | `internal/web/static/style.css`, `board.html`, `external.html`, `surveys.html`, `outbox.html` |
| `readOnlyMiddleware` exempt methods & paths | `GET`, `HEAD`, `OPTIONS`; plus `POST /login` and `POST /logout` when web auth is enabled | `readOnlyMiddleware` (`internal/server/server.go`) |
| Read-only refusal status & code | HTTP `403`, `code: "read_only"` | `readOnlyMiddleware` (`internal/server/server.go`) |
| Human-approval refusal status & code | HTTP `403`, `code: "human_approval_required"` (`Cache-Control: no-store` on HTML) | `writeHumanApprovalRequired`, `requireHumanApproval` (`internal/server/human_auth.go`) |
| Human session cookie & TTL constants | Cookie `flapboard_human_session`, max age `34560000` s (400 days), one-time code TTL `2m`, admin cookie `v1` (consumer `v2`) | `internal/server/human_auth.go` |

## Where the Code Lives

| Component | Package and symbols |
| :--- | :--- |
| Board filter predicate and template renderer | `internal/web` (`BoardData`, `BoardData.HasActiveFilter`, `RoadmapData`, `NewRenderer`, `RenderBoard`, `RenderExternal`, `RenderSurveys`, `RenderOutbox`, `RenderRoadmap`) |
| Onboarding styles and templates | `internal/web/static/style.css`, `internal/web/templates/` (`board.html`, `external.html`, `surveys.html`, `outbox.html`, `roadmap.html`) |
| Read-only and human-approval HTTP gates | `internal/server` (`readOnlyMiddleware`, `humanGatedWebRoute`, `requireHumanApproval`, `writeHumanApprovalRequired`, `checkSameOriginCSRF`, `wantsHTML`) |
| Empty-state and refusal tests | `internal/web` (`happy_path_empty_states_test.go`), `internal/server` (`error_hint_test.go`, `server_test.go`) |

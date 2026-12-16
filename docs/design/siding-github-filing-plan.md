---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
next: "Execute Task sgf-3 (sgf-1 and sgf-2 are implemented in the tree)."
depends-on:
  - ./siding-github-filing.md
---

# Quiet, Ticket-Scoped GitHub Filing on Siding Tickets: Companion Build Plan

**Status:** 2026-12-16. Tasks `sgf-1` and `sgf-2` are implemented in the tree; Task `sgf-3` is ready to build.

> **Precedence.** [`siding-github-filing.md`](./siding-github-filing.md) owns all behavioral decisions (D-SGF1 through D-SGF3). Every wire, CLI, route, and YAML change must remain additive and backwards-compatible across skewed client/server versions (`AGENTS.md`).

---

## 1. Scope and Build Order

1. **`sgf-1` (implemented):** `NormalizeGitHubRepo` and `PrefilledIssueURL` in `internal/sync/github/github.go`, additive `GitHubUpstreamConfig.Sidings` with `IsSidingEnabled`, `EnableGitHubUpstreamSiding`, and `DisableGitHubUpstreamSiding` in `internal/config/config.go`, per-siding `probeGitHubStatus` / `GET /v1/github/status?siding=<slug>` in `internal/server/server.go` and `internal/hub/hub.go`, and `--siding` on `flapboard github enable|disable` in `internal/cli/cli.go`.
2. **`sgf-2` (implemented):** Removed `.upstream-banner` from `internal/web/templates/ticket.html` and added the collapsed-by-default `<details class="fog" id="file-on-github">` trigger and live-updating `Open pre-filled in GitHub ↗` composer in the Ticket Info inspector (`RenderTicketDetail` in `internal/web/embed.go`, `.file-on-github` / `.fog-panel` in `internal/web/static/style.css`).
3. **`sgf-3` (remaining):** Wire `handleWebTicket` in `internal/server/server.go` to pass `t.Project` into `probeGitHubStatus`, remove the remaining inline `{{if .CanReviewUpstream}}` `.upstream-review-card` from `ticket.html`, and add the quiet secondary **"Or create directly via host `gh` and link back to this ticket"** section inside `#fog-panel` (showing `Create via gh` when ready for this siding, or calm copyable host/agent instructions plus `Re-check` querying `/v1/github/status?siding={{.Ticket.Project}}`), with full unit/template/server tests.

## 2. File Map, Reuse, and Traps for `sgf-3`

- **Files to edit in `sgf-3`:**
  - `internal/server/server.go` (`handleWebTicket`): currently calls `s.probeGitHubStatus(r.Context(), "")`; update to `s.probeGitHubStatus(r.Context(), t.Project)` so `GitHubStatus.UpstreamEnabled` and `GitHubStatus.Ready` evaluate per-siding opt-in for the viewed ticket's siding.
  - `internal/hub/hub.go` (`UpstreamTicket`): normalize `repo` via `if norm := model.NormalizeGitHubRepo(repo); norm != "" { repo = norm }` before validating against `upstreamRepoRe` so pasting a full GitHub URL (`https://github.com/owner/repo[.git]`) into `#fog-repo` (or storing one in `project.yaml`) works for `Create via gh` just as it does for `Open pre-filled in GitHub ↗`, while invalid inputs still report the raw value in `invalid target repository %q`.
  - `internal/web/embed.go` (`TicketPageData`, `RenderTicketDetail`): normalize `SidingRepo` via `githubsync.NormalizeGitHubRepo` when valid so `#fog-repo` pre-fills canonical `owner/repo` even when `project.yaml` stores a full GitHub URL (keeping raw trimmed `repo` if invalid); gate direct `gh` readiness inside `#fog-panel` on `isSiding && isOpen && !hasExtRef && ghReady` (do **not** gate on `sidingRepo != ""`, since `#fog-repo` is editable inline and gating on `sidingRepo != ""` would wrongly drop a ready siding into the setup-instructions branch when `project.yaml` has no `repo`).
  - `internal/web/templates/ticket.html`:
    - Remove the inline `{{if .CanReviewUpstream}}` `.upstream-review-card` between the ticket body and Discussion and remove the now-dead `#upstream-body` / `.upstream-comment-toggle` JS handler (lines ~886–909).
    - Render `#fog-panel` as `<form method="post" action="/v1/tickets/{{.DisplayID}}/upstream" class="fog-panel" id="fog-panel">` when `.CanReviewUpstream` is true (keeping `<div class="fog-panel" id="fog-panel">` otherwise), adding `name="repo"` on `#fog-repo` and `name="title"` on `#fog-title` alongside existing `name="body"` on `#fog-body`, plus hidden `approved_by=human` and `redirect=/tickets/{{.DisplayID}}` inside the `.CanReviewUpstream` form (`<a id="fog-open">` stays a plain anchor so primary browser-link filing never submits the form, and any non-submit buttons like `Re-check` or copy buttons use `type="button"`).
    - Inside `#fog-panel` (below `.fog-actions`), add the secondary direct-`gh` section guarded by `{{if .CanReviewUpstream}} ... {{else if .GitHubStatus}} ... {{end}}` (so callers/tests with `GitHubStatus == nil` do not dereference nil or render bogus missing-`gh` instructions): render `<button type="submit">` **`Create via gh`** (mentioning the authenticated GitHub user, marked `disabled` and `data-read-only="true"` under `--read-only`, and disabled by `#fog-panel`'s `update()` whenever `readOnly || !repo`) when ready, or calm copyable host/agent commands (`flapboard github enable --siding {{.Ticket.Project}}`, `gh auth login`, or `{{.GitHubStatus.InstallHint}}` / `brew install gh`) with reassurance (*"Manual per-ticket filing only; does not enable GitHub sync"*) and a `.github-recheck-btn` querying `data-status-url="/v1/github/status?siding={{.Ticket.Project}}"`.
    - Update the existing `.github-recheck-btn` JS handler in `ticket.html` so its `!st.upstream_enabled` message uses `st.siding` (returned by `GET /v1/github/status?siding=<slug>`) to reference per-siding enablement (`flapboard github enable --siding <slug>`) instead of the legacy global `"enable github_upstream"` wording.
  - `internal/web/static/style.css`: style the secondary `gh` section, copyable command snippet, and `Re-check` controls cleanly in both Dark and `[data-theme="light"]` modes (reusing `.btn-quiet`, `.fog-*`, and existing `--text-secondary` / `--code-bg` tokens) without amber alarm styling.
  - `internal/web/embed_test.go` (`TestRenderExternalAndTicketUpstreamHappyPath`, step 2 `ticket_trigger_gh_missing` and step 3), `internal/hub/hub_test.go`, `internal/server/server_test.go` (`TestWebUIUpstreamHappyPathAndEndToEndSubmission` — `/tickets/{id}` assertions only, keeping its `/sidings` rung assertions intact), and `internal/server/github_siding_test.go`: move `"pacman -S github-cli"` from `forbids` to `wants` in `ticket_trigger_gh_missing` (since `#fog-panel` now renders `InstallHint` inside the collapsed panel when `!GHInstalled`, while still forbidding `"GITHUB UPSTREAM"`, `"Setup required"`, `"Enable GitHub Upstream Feedback"`, and `"/ui/github/enable"`), update the old `Review & Submit Upstream` / `Approve & Create GitHub Issue` / `#upstream-body` assertions to match `#fog-panel` + `Create via gh`, add full-URL `UpstreamTicket` normalization coverage, and add per-siding Web UI coverage (opted-in vs non-opted-in siding, ready siding with empty `project.yaml` `repo`, and `--read-only` keeping `Open pre-filled in GitHub ↗` and composer inputs active while disabling `Create via gh`).
- **Traps (do not break):**
  - Do **not** wrap `#fog-panel` in `<form action="/v1/tickets/.../upstream">` when `!CanReviewUpstream` (and always put `type="button"` on `.github-recheck-btn` and any copy buttons) so pressing Enter in `#fog-repo`/`#fog-title` or clicking `Re-check` cannot trigger an unintended `POST` when `gh` is not ready.
  - Do **not** disable `#fog-repo`, `#fog-title`, `#fog-body`, or `.fog-comment-toggle` under `--read-only`: `Open pre-filled in GitHub ↗` must remain fully editable and active in `--read-only` mode; disable **only** the `Create via gh` submit button, and guard `update()` with `data-read-only="true"` so the initial `update()` on page load (or typing a valid repo) cannot re-enable `Create via gh` in `--read-only` mode.
  - Do **not** require `sidingRepo != ""` to show the `Create via gh` section when `ghReady` is true: `#fog-repo` is editable inline inside `#fog-panel`, so a ready siding without a preconfigured `project.yaml` `repo` should still offer `Create via gh` (with `required` / JS validation on `#fog-repo`).
  - Do **not** delete `.upstream-banner-actions`, `.upstream-inline-form`, `.upstream-review-card`, `.upstream-review-head`, `.upstream-review-form`, `.upstream-field`, `.upstream-input`, `.upstream-comment-list`, or `.upstream-comment-opt` from `internal/web/static/style.css`: `external.html` (`/sidings`) and `feedback.html` (`/feedback`) still use them, and `#fog-panel` in `ticket.html` reuses `.upstream-input` and `.upstream-comment-list`.
  - Do **not** remove `POST /ui/github/enable` or `POST /ui/sidings/{slug}/repo` on the server (`internal/server/server.go`): keep them intact for backwards compatibility and existing `/sidings`, `/feedback`, and `internal/server/human_auth_test.go` coverage.
  - Do **not** alter `external_*` subtests in `internal/web/embed_test.go` or `/sidings` / `/feedback` tests in `internal/server/server_test.go`.

---

## Tasks

### Task sgf-1: Normalize GitHub repo URLs and add per-siding `github_upstream.sidings` opt-in

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - `internal/sync/github/github.go`: Add a shared `NormalizeGitHubRepo(raw string) string` helper that accepts `owner/repo`, `github.com/owner/repo`, `https://github.com/owner/repo`, `http://github.com/owner/repo`, and trailing `.git` or `/` and returns canonical `owner/repo` (or `""` if invalid). Use it inside `PrefilledIssueURL` and wherever siding repos are normalized for GitHub links.
  - `internal/config/config.go`: Extend `GitHubUpstreamConfig` additively with `Sidings []string` (`yaml:"sidings,omitempty" json:"sidings,omitempty"`). Add helper `IsSidingEnabled(slug string) bool` returning `true` when `Enabled == true` OR normalized `slug` is in `Sidings`. Add atomic config helpers to enable/disable a single siding without clobbering existing settings.
  - `internal/hub/hub.go` & `internal/server/server.go`: Respect per-siding opt-in when checking upstream readiness (`GitHubStatus` reports `EnabledSidings` and evaluates `Ready` for a requested `?siding=<slug>` when supplied) and when handling `POST /v1/tickets/{id}/upstream`. Preserve backwards compatibility with legacy global `github_upstream.enabled: true`.
  - `internal/cli/cli.go`: Support `flapboard github enable --siding <slug>` and `flapboard github disable --siding <slug>` (keeping bare `flapboard github enable|disable` working).
- **Tests first:** Unit tests in `internal/sync/github/`, `internal/config/`, `internal/hub/`, `internal/server/`, and `internal/cli/` covering URL normalization in `PrefilledIssueURL` (including `https://github.com/badlogic/pi-mono` and `.git` suffix), per-siding enable/disable round-trip, siding isolation (`pi` enabled does not enable `podman`), legacy global `enabled: true` fallback, and CLI `--siding` flags.
- **Criteria:**
  - **c1:** `NormalizeGitHubRepo` and `PrefilledIssueURL` normalize `owner/repo`, `github.com/owner/repo`, `https://github.com/owner/repo`, and `.git`/trailing-slash variants into canonical `owner/repo` and return a valid pre-filled `issues/new` URL.
  - **c2:** `GitHubUpstreamConfig` adds additive `Sidings []string` (`yaml:"sidings,omitempty" json:"sidings,omitempty"`) with `IsSidingEnabled(slug)` honoring either legacy `Enabled: true` or normalized membership in `Sidings`, plus atomic enable/disable helpers.
  - **c3:** `GET /v1/github/status?siding=<slug>`, `POST /v1/tickets/{id}/upstream`, and `flapboard github enable|disable --siding <slug>` enforce per-siding opt-in while remaining 100% backwards-compatible with legacy global `enabled: true` and bare CLI forms.
- **Gates:** `just check-ci`

### Task sgf-2: Replace the inline amber banner with a quiet `File on GitHub…` trigger and primary browser-link composer

- **After:** sgf-1
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Remove the uninvited full-width `.upstream-banner` between the ticket body and Discussion in `internal/web/templates/ticket.html`.
  - On open, unlinked Siding tickets (`isSiding && isOpen && !hasExtRef`), render a quiet secondary **`File on GitHub…`** button in the Ticket Info inspector (using native `<details>` or an accessible toggle button + `aria-expanded` panel, collapsed by default so reading a ticket has zero banner noise).
  - Inside the expanded per-ticket panel, present the composer for this ticket (`Target repo`, `Title`, `Include Comments` checkboxes excluding internal notes by default, `Body`) with **`Open pre-filled in GitHub ↗`** as the primary action.
  - Live-update the `Open pre-filled in GitHub ↗` `href` in client JS whenever repo, title, body, or comment checkboxes change (normalizing `https://github.com/owner/repo[.git]` in JS too). If repo is empty/invalid, show a concise inline hint (`Enter owner/repo to open a pre-filled GitHub issue`) rather than a silently grayed-out button.
  - Works in both normal and `--read-only` modes with zero server mutation.
- **Tests first:** Template & server tests in `internal/web/embed_test.go` and `internal/server/server_test.go` verifying: no uninvited `GITHUB UPSTREAM` / `Setup required` banner on Siding ticket load, `File on GitHub…` trigger present on open unlinked Siding tickets and absent on managed Concourse tickets, `Open pre-filled in GitHub` works when `project.yaml` has a full `https://github.com/owner/repo` URL, and works under `--read-only`.
- **Criteria:**
  - **c1:** Open unlinked Siding ticket pages render no uninvited `GITHUB UPSTREAM` / `Setup required` amber banner between the ticket body and Discussion.
  - **c2:** Open unlinked Siding tickets render a collapsed-by-default quiet `File on GitHub…` trigger (absent on managed Concourse tickets) that opens a per-ticket composer with `Open pre-filled in GitHub ↗` as the primary action.
  - **c3:** The `Open pre-filled in GitHub ↗` link normalizes full GitHub URLs, updates live as repo/title/body/comment checkboxes change, shows a clear inline hint when repo is missing/invalid, and works under `--read-only` with zero server writes.
- **Gates:** `just check-ci`

### Task sgf-3: Secondary direct `gh` section with host/agent instructions (no Web UI config mutation)

- **After:** sgf-2
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - In `internal/server/server.go` (`handleWebTicket`), pass `t.Project` to `s.probeGitHubStatus(r.Context(), t.Project)` (instead of `""`) so `GitHubStatus.UpstreamEnabled` and `GitHubStatus.Ready` reflect per-siding opt-in for the viewed ticket's siding.
  - Remove the remaining inline `{{if .CanReviewUpstream}}` `.upstream-review-card` from between the ticket body and Discussion in `internal/web/templates/ticket.html`, and ensure no `Enable GitHub Upstream Feedback` Web UI submit form/button appears in `ticket.html` so clicking in the browser never silently mutates host `config.yaml`. (Keep `POST /ui/github/enable` route intact on the server for backwards compatibility per Safe Client/Server Transitions.)
  - In `internal/hub/hub.go` (`UpstreamTicket`), normalize `repo` via `model.NormalizeGitHubRepo` when non-empty before `upstreamRepoRe` validation so full GitHub URLs work in `Create via gh`.
  - In `internal/web/embed.go` (`RenderTicketDetail`), normalize `SidingRepo` via `githubsync.NormalizeGitHubRepo` when valid so `#fog-repo` pre-fills canonical `owner/repo` even when `project.yaml` stores a full GitHub URL, and gate direct `gh` readiness on `isSiding && isOpen && !hasExtRef && ghReady` (not `sidingRepo != ""`).
  - Below/beside the primary **`Open pre-filled in GitHub ↗`** action inside the expanded `File on GitHub…` panel (`#fog-panel`), add a quiet secondary section: **Or create directly via host `gh` and link back to this ticket**.
  - When `gh` is installed, authenticated, and enabled for this siding (per `sgf-1`): render **`Create via gh`** (mentioning the authenticated GitHub user, submitting the current `#fog-repo`, `#fog-title`, and `#fog-body` to `POST /v1/tickets/{{.DisplayID}}/upstream`, disabled under `--read-only`).
  - When `gh` is not installed, not authenticated, or not enabled for this siding: render a calm, copyable host/agent instruction (for example `flapboard github enable --siding <slug>`, `gh auth login`, or `brew install gh`) with plain reassurance (*"Manual per-ticket filing only; does not enable GitHub sync"*) and a quiet **Re-check** button querying `/v1/github/status?siding=<slug>`.
  - Style in both Softened Dark and Warm Limestone Light modes in `internal/web/static/style.css` without amber alarm styling.
- **Tests first:** Template & server tests in `internal/web/embed_test.go` and `internal/server/server_test.go` verifying: no `Enable GitHub Upstream Feedback` button or `/ui/github/enable` form in rendered ticket HTML, copyable `flapboard github enable --siding <slug>` instruction shown when siding is not opted in, `Create via gh` shown when siding *is* opted in, and `--read-only` disables `Create via gh` while keeping `Open pre-filled in GitHub` active.
- **Criteria:**
  - **c1:** Rendered ticket HTML contains no `Enable GitHub Upstream Feedback` button or `/ui/github/enable` form (while the server route remains backwards-compatible).
  - **c2:** When `gh` is missing, unauthenticated, or not enabled for the siding, the secondary section shows a calm copyable host/agent command (e.g. `flapboard github enable --siding <slug>`) stating manual per-ticket filing only (no GitHub sync) plus a quiet `Re-check` button querying `/v1/github/status?siding=<slug>`.
  - **c3:** When `gh` is ready and opted in for the siding, the secondary section offers `Create via gh` (disabled under `--read-only`) styled cleanly for both Dark and Light themes without amber alarm styling.
- **Gates:** `just check-ci`

## Verification Commands

- Targeted tests for `sgf-3`: `go test ./internal/hub/... ./internal/web/... ./internal/server/...`
- Full verification gate: `just check-ci`

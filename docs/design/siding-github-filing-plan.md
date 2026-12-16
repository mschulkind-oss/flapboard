---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
next: "Execute Tasks sgf-1 through sgf-3 in order."
depends-on:
  - ./siding-github-filing.md
---

# Quiet, Ticket-Scoped GitHub Filing on Siding Tickets — Companion Build Plan

**Status:** 2026-12-16 — Ready to build against `main`.

> **Precedence.** [`siding-github-filing.md`](./siding-github-filing.md) owns all behavioral decisions (D-SGF1 through D-SGF3). Every wire, CLI, route, and YAML change must remain additive and backwards-compatible across skewed client/server versions (`AGENTS.md`).

---

## 1. Scope and Build Order

1. **`sgf-1`:** Normalize GitHub repo URLs (`https://github.com/owner/repo[.git]` -> `owner/repo`) in `PrefilledIssueURL` & siding repo handling, add additive `github_upstream.sidings` per-siding opt-in in `internal/config/`, wire per-siding readiness in `internal/hub/` & `GET /v1/github/status?siding=<slug>`, and add `--siding` flag to `flapboard github enable|disable`.
2. **`sgf-2`:** Remove the uninvited `.upstream-banner` from `internal/web/templates/ticket.html` and add a quiet **`File on GitHub…`** trigger in the Ticket Info inspector (open, unlinked Siding tickets only) that expands a focused per-ticket panel with **`Open pre-filled in GitHub ↗`** as the primary live-updating browser action (works with zero setup and under `--read-only`).
3. **`sgf-3`:** Remove the Web UI `Enable GitHub Upstream Feedback` host-config-mutation button; add the quiet secondary **"Or post directly via host `gh`"** section showing `Create via gh` when ready for this siding or a calm, copyable host/agent instruction (`flapboard github enable --siding <slug>`) + **Re-check** when not yet enabled, with full unit/template/server tests.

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
  - Remove the `Enable GitHub Upstream Feedback` Web UI submit form/button from `internal/web/templates/ticket.html` so clicking in the browser never silently mutates host `config.yaml`. (Keep `POST /ui/github/enable` route intact on the server for backwards compatibility per Safe Client/Server Transitions.)
  - Below/beside the primary **`Open pre-filled in GitHub ↗`** action inside the expanded `File on GitHub…` panel, add a quiet secondary section: **Or create directly via host `gh` and link back to this ticket**.
  - When `gh` is installed, authenticated, and enabled for this siding (per `sgf-1`): render **`Create via gh`** (mentioning the authenticated GitHub user, disabled under `--read-only`).
  - When `gh` is not installed, not authenticated, or not enabled for this siding: render a calm, copyable host/agent instruction (for example `flapboard github enable --siding <slug>`, `gh auth login`, or `brew install gh`) with plain reassurance (*"Manual per-ticket filing only — does not enable GitHub sync"*) and a quiet **Re-check** button querying `/v1/github/status?siding=<slug>`.
  - Style in both Softened Dark and Warm Limestone Light modes in `internal/web/static/style.css` without amber alarm styling.
- **Tests first:** Template & server tests in `internal/web/embed_test.go` and `internal/server/server_test.go` verifying: no `Enable GitHub Upstream Feedback` button or `/ui/github/enable` form in rendered ticket HTML, copyable `flapboard github enable --siding <slug>` instruction shown when siding is not opted in, `Create via gh` shown when siding *is* opted in, and `--read-only` disables `Create via gh` while keeping `Open pre-filled in GitHub` active.
- **Criteria:**
  - **c1:** Rendered ticket HTML contains no `Enable GitHub Upstream Feedback` button or `/ui/github/enable` form (while the server route remains backwards-compatible).
  - **c2:** When `gh` is missing, unauthenticated, or not enabled for the siding, the secondary section shows a calm copyable host/agent command (e.g. `flapboard github enable --siding <slug>`) stating manual per-ticket filing only (no GitHub sync) plus a quiet `Re-check` button querying `/v1/github/status?siding=<slug>`.
  - **c3:** When `gh` is ready and opted in for the siding, the secondary section offers `Create via gh` (disabled under `--read-only`) styled cleanly for both Dark and Light themes without amber alarm styling.
- **Gates:** `just check-ci`

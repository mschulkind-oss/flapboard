---
title: "Quiet, Ticket-Scoped GitHub Filing on Siding Tickets"
status: accepted
stage: DECIDED
owner: mschulkind
next: "Implement Task sgf-3 per companion build plan (sgf-1 and sgf-2 are implemented)."
reads-with:
  - ./siding-github-filing-plan.md
  - ./board-types-and-external-feedback.md
---

# Quiet, Ticket-Scoped GitHub Filing on Siding Tickets

**Status:** 2026-12-16. Settled design brief (Impeccable `shape`, Operate mode). Tasks `sgf-1` and `sgf-2` are implemented in the tree; Task `sgf-3` remains to build.

> **In short.** Remove the uninvited amber `GITHUB UPSTREAM` setup banner from Siding ticket pages, replace it with a quiet **`File on GitHub…`** trigger that opens a per-ticket composer with **Open pre-filled in GitHub ↗** as the primary zero-setup action, scope optional direct `gh` filing per siding by default, and never mutate host `config.yaml` from a Web UI button.

## Problem

Originally, on every open, unlinked Siding ticket (such as `PI-3` on `pi`), the ticket detail view injected a full-width amber warning banner (`GITHUB UPSTREAM: Setup required before submitting <ID> upstream`) directly between the ticket body and Discussion. Four defects motivated this design:

1. **Uninvited alarm during reading (mostly resolved in `sgf-2`):** Operators opening a Siding ticket to read or triage it were hit with a setup warning even when they had no intention of filing it upstream. `internal/web/templates/ticket.html` now omits `.upstream-banner` and renders a collapsed `<details class="fog" id="file-on-github">` trigger in the Ticket Info inspector, though the inline `{{if .CanReviewUpstream}}` `.upstream-review-card` still renders between the ticket body and Discussion when `gh` is ready and will be folded into `#fog-panel` in `sgf-3`.
2. **Global sync confusion (backend landed in `sgf-1`; Web UI pending `sgf-3`):** The old button label `Enable GitHub Upstream Feedback` and copy `github_upstream.enabled is false` read like flipping on background GitHub syncing across all projects, even though the feature only unlocks a manual one-off `gh issue create` action. Per-siding opt-in (`GitHubUpstreamConfig.IsSidingEnabled`, `EnableGitHubUpstreamSiding`, `DisableGitHubUpstreamSiding`, and `GET /v1/github/status?siding=<slug>`) is now implemented, while `handleWebTicket` in `internal/server/server.go` still calls `s.probeGitHubStatus(r.Context(), "")` instead of passing `t.Project` and `#fog-panel` does not yet render the secondary direct-`gh` section.
3. **Host config mutation from the Web UI (banner form removed in `sgf-2`; instructions pending `sgf-3`):** Clicking the old web button (`POST /ui/github/enable`) silently rewrote host `config.yaml` to flip `github_upstream.enabled: true`, violating the expectation that host capability changes happen via explicit host CLI or agent configuration. `ticket.html` no longer renders the `/ui/github/enable` form; `sgf-3` adds the calm copyable host/agent command snippet and per-siding `Re-check` button inside `#fog-panel`.
4. **Silent pre-filled URL disablement (resolved in `sgf-1` and `sgf-2`):** Previously, `PrefilledIssueURL` only accepted bare `owner/repo`, leaving the pre-filled link disabled when a siding's `project.yaml` stored a full GitHub URL (`https://github.com/owner/repo` or `.git`). `PrefilledIssueURL` in `internal/sync/github/github.go` now calls `NormalizeGitHubRepo(repo)`, and `ticket.html` mirrors that normalization in client JS (`normalizeRepo`).

## Settled Decisions

### D-SGF1: Quiet per-ticket trigger instead of an inline banner

- Remove the uninvited `.upstream-banner` (done in `sgf-2`) and inline `.upstream-review-card` (in `sgf-3`) from between the ticket body and Discussion on `internal/web/templates/ticket.html`.
- On open, unlinked Siding tickets (`isSiding && isOpen && !hasExtRef`), render a quiet secondary action button, **`File on GitHub…`**, in the Ticket Info inspector (and/or ticket action header).
- Clicking **`File on GitHub…`** expands a focused per-ticket composer panel for that single ticket (collapsed by default so reading a ticket has zero banner noise).

### D-SGF2: Open pre-filled in GitHub (browser) is the primary action

- Inside the expanded per-ticket panel:
  - **Target repo** (`owner/repo`, auto-normalizing `https://github.com/owner/repo`, `https://github.com/owner/repo.git`, and `github.com/owner/repo` to `owner/repo`; editable inline if missing or overridden for this ticket).
  - **Title**, **Body**, and **Include Comments** checkboxes (internal notes excluded by default).
  - **Primary button: `Open pre-filled in GitHub ↗`**: dynamically updates its `https://github.com/<owner>/<repo>/issues/new?title=...&body=...` link as the user edits repo, title, body, or comment checkboxes, and opens in a new tab. Works with zero host setup, zero config writes, and even in `--read-only` mode.
  - When `Target repo` is empty or invalid, show a clear inline hint (`Enter owner/repo to open a pre-filled GitHub issue`) instead of a mysteriously disabled button.

### D-SGF3: Per-siding `gh` opt-in by default, host-configured only

- Direct posting via host `gh` (`Create via gh`) is a quiet **secondary** option inside the same per-ticket panel (*"Or post directly via host `gh` and link back to this ticket"*).
- **Per-siding opt-in (`config.yaml`):** Extend `github_upstream` additively with `sidings: []string` (normalized lowercase siding slugs enabled for direct `gh` issue creation). A siding is opted in when `github_upstream.enabled == true` (legacy global opt-in preserved for Safe Client/Server Transitions) **or** its slug is listed in `github_upstream.sidings`.
- **CLI:** `flapboard github enable --siding <slug>` adds `<slug>` to `github_upstream.sidings` (and `flapboard github disable --siding <slug>` removes it); bare `flapboard github enable` / `disable` remain supported for backwards compatibility.
- **No Web UI host-config mutation:** Remove the `Enable GitHub Upstream Feedback` submit button from `ticket.html`. When `gh` is missing, unauthenticated, or not enabled for this siding, show a calm, copyable host/agent instruction snippet (for example `flapboard github enable --siding <slug>`) with plain reassurance (*"Manual per-ticket filing only; does not enable GitHub sync"*) and a quiet **Re-check** button.
- **Backwards compatibility:** Keep existing `POST /ui/github/enable` and `github_upstream.enabled` schema additive and readable by older/newer binaries during bridge releases.

## Scope & Anti-Goals

- **In scope:** Siding ticket detail UI (`internal/web/templates/ticket.html`, `internal/web/embed.go`, `internal/web/static/style.css`), `PrefilledIssueURL` / repo normalization (`internal/sync/github/github.go`), per-siding `github_upstream.sidings` config/hub/API/CLI (`internal/config/`, `internal/hub/`, `internal/server/`, `internal/cli/`).
- **Untouched:** Managed Concourse tickets, two-way `sync.github` / `/outbox` approval flow, and `/feedback` self-feedback.
- **Anti-goals:** No amber warning banners on ticket load, no "sync" wording on one-off filing, and no Web UI button that mutates host `config.yaml`.

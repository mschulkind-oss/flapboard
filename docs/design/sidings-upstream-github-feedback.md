---
status: accepted
stage: DECIDED
owner: mschulkind
---

# Opt-In Sidings-to-GitHub Upstream Feedback & Flapboard Self-Feedback Happy Path

**Status:** 2026-12-10. Design settled; queued for phased implementation.

> **In short.** Flapboard turns **Sidings** (external/unadopted lines) into a zero-dead-end, 100% opt-in, human-gated pipeline for filing upstream GitHub issues to any OSS repository — and dogfoods that exact same pipeline for **"Send Feedback to Flapboard"** (`mschulkind-oss/flapboard`).

**Why it matters.** Agents and users already accumulate clean, deduplicated bug reports and papercuts in Sidings (`--siding <source> --repo owner/repo`), yet getting a Siding ticket onto an upstream GitHub tracker still requires manual copy-pasting or leaving Flapboard. Conversely, automatic outbound posting would be unsafe and noisy. Putting a crisp, human-approved **Review & Submit Upstream** flow on the host Web UI — paired with a Happy Path onboarding banner whenever host `gh` or opt-in config isn't ready — makes upstreaming effortless without ever risking unapproved public posts.

**The shape.** Host-level opt-in `github_upstream` config in `config.yaml`, a live capability probe (`GET /v1/github/status`), a prominent Happy Path setup nudge on `/sidings` and Siding tickets (with instant re-check and pre-filled GitHub browser-URL fallback at every rung), a human-confirmed `POST /v1/tickets/{id}/upstream` endpoint (`gh issue create`), and a first-class **"Send Feedback"** entry point targeting `mschulkind-oss/flapboard`.

**Reads with:** [`github-sync.md`](./github-sync.md) (Phase 1 inbound sync, `internal/sync/github.Runner`, comment visibility/approval fields), [`board-types-and-external-feedback.md`](./board-types-and-external-feedback.md) (Sidings / `external` boards and `upstreamed` status), and [`founding.md`](./founding.md) (canonical Markdown / ephemeral SQLite split).

---

## 1. Core Invariants

1. **100% Opt-In:** Outbound GitHub issue creation is disabled by default (`github_upstream.enabled: false` in `config.yaml`). Nothing ever posts to GitHub unless the host operator explicitly opts in and a human clicks **Approve & Create GitHub Issue** on a specific ticket.
2. **Strictly Human-Gated:** Jailed workspace agents never receive GitHub write tokens and cannot invoke `POST /v1/tickets/{id}/upstream` on their own. Agents file and deduplicate Siding tickets (`--siding <source> --repo owner/repo`); only a human confirming in the host Web UI (or an explicit host-side CLI confirmation) triggers `gh issue create`.
3. **Zero-Dead-End Happy Path:** Every unconfigured state (`gh` missing, `gh` unauthenticated, `github_upstream` not enabled, or Siding missing `repo`) tells the user exactly what is in the way, gives the exact command or 1-click action to fix it, provides a **Re-check** button, and offers a pre-filled `https://github.com/<owner>/<repo>/issues/new?title=...&body=...` browser fallback so the user is never blocked.
4. **Canonical Markdown Source of Truth:** Submitting a Siding ticket upstream updates the ticket's `external_ref` (`adapter: "github"`, `key: "owner/repo#<n>"`, `url`, `kind: "issue"`), transitions its status to `upstreamed`, and appends a `[PUBLIC · PUBLISHED]` audit comment recording `approved_by` and `external_url` before updating SQLite or publishing [Server-Sent Events (SSE)](https://html.spec.whatwg.org/multipage/server-sent-events.html#server-sent-events) notifications (Flapboard's live `/v1/events` stream; see [`founding.md`](./founding.md#append-only-event-log-and-built-in-pubsub-watch-decided)).
5. **Phase 2 Independence:** Reuses `internal/sync/github.Runner` and `model.ExternalRef`/`model.Comment` fields from Phase 1 ([`github-sync.md`](./github-sync.md)) without touching Phase 2's comment outbox, avoiding merge conflicts with concurrent Phase 2 work.

---

## 2. Configuration & Host Capability Probe

### 2.1 Opt-In `github_upstream` Config (`config.yaml`)

`internal/config/config.go` adds an optional `GitHubUpstream` block (`yaml:"github_upstream,omitempty"`):

```yaml
github_upstream:
  enabled: false               # Explicit opt-in required (default: false)
  allow_self_feedback: true    # Allow "Send Feedback to Flapboard" -> mschulkind-oss/flapboard
```

Per-siding target repositories live canonically in `<store>/<siding>/project.yaml` (`repo: owner/repo`), matching existing project metadata. When a ticket is filed with `--siding <source> --repo <owner/repo>`, `project.yaml` stores `repo` if not yet set.

### 2.2 Live Capability Probe (`GET /v1/github/status`)

`GET /v1/github/status` (and an injectable helper on `internal/sync/github`) probes the host environment on demand using `Runner`:

- `gh_installed` (`bool`): whether `gh` is on `PATH` (plus platform-specific install hint when false).
- `gh_authenticated` (`bool`, `gh_user` `string`): result of `gh auth status` (plus exact `gh auth login` command when false).
- `upstream_enabled` (`bool`): whether `github_upstream.enabled` is true in `config.yaml`.
- `ready` (`bool`): `gh_installed && gh_authenticated && upstream_enabled`.
- `read_only` (`bool`): true when the server is running with `--read-only` (in which case mutations are disabled and the UI offers the pre-filled browser fallback).

In `--dev` or `--read-only` mode, the probe still runs read-only checks (`gh --version`, `gh auth status`) so operators previewing the Web UI see accurate setup guidance.

---

## 3. Happy Path Onboarding & Human-Gated Submission Flow

### 3.1 Prominent UI Nudge on `/sidings` and Siding Tickets

When a user visits `/sidings` or any Siding ticket (`/tickets/<ID>` on a `type: external` / `siding` board) and `ready == false`, Flapboard renders a warm, non-intrusive Happy Path banner guiding them up the next-step ladder:

1. **`gh` not installed:** Explains that Flapboard uses the host `gh` CLI (no separate tokens stored in Flapboard), shows the exact platform install command (e.g. `pacman -S github-cli` / `brew install gh` / `apt install gh`), provides a **Re-check** button (`GET /v1/github/status`), and offers **Open pre-filled issue in GitHub** (`https://github.com/<owner>/<repo>/issues/new?title=...&body=...`) as an immediate fallback.
2. **`gh` installed, not authenticated:** Shows `gh auth login` to run in a host terminal, a **Re-check** button, and the pre-filled browser fallback.
3. **`gh` authenticated, `github_upstream.enabled == false`:** Explains the safety guarantee (*"Opt-in only: nothing is ever posted without your explicit review and click on each ticket"*), and offers a **1-click Enable GitHub Upstream Feedback** button (on read-write host Web UI, writing `github_upstream.enabled: true` via config helper, or printing `flapboard github enable` / the 2-line `config.yaml` snippet).
4. **Siding missing `repo`:** Prompts inline to set `owner/repo` (persisted to `<siding>/project.yaml`) before submission.

### 3.2 Human-Gated Upstream Submission (`POST /v1/tickets/{id}/upstream`)

Once `ready == true`, every open Siding ticket with a resolved `owner/repo` (and no existing `external_ref`) displays **Review & Submit Upstream to `<owner>/<repo>`**:

1. **Review & Edit Form:** Pre-fills editable **Target Repo** (`owner/repo`), **Title**, and **Body** (initialized from the ticket body + optionally selected public/repro comments, **excluding** internal-only agent notes by default so nothing private leaks).
2. **Explicit Confirmation:** Clicking **Approve & Create GitHub Issue** submits `POST /v1/tickets/{id}/upstream` (rejected in `--read-only` mode, rejected for non-siding tickets unless explicitly allowed for Flapboard self-feedback, and rejected if `github_upstream.enabled` is false).
3. **Host Execution & Canonical Recording:**
   - Host executes `gh issue create --repo <owner>/<repo> --title ... --body ...` via `internal/sync/github.Runner`.
   - Parses the created GitHub issue URL and number.
   - Atomically records `external_ref` (`adapter: "github"`, `key: "<owner>/<repo>#<num>"`, `url`, `kind: "issue"`), transitions ticket status to `upstreamed`, and appends a `[PUBLIC · PUBLISHED]` comment (`external_state: "published"`, `external_url`, `approved_by`) to the ticket.
4. **Success Next Step:** Shows the clickable GitHub issue badge (`GITHUB #<num>`) linking straight to the live issue, plus a non-blocking tip noting that enabling Phase 1 `sync.github` (`issues: true`) on the project keeps replies synced back into Flapboard.

---

## 4. Dogfooding: "Send Feedback to Flapboard" Happy Path

Flapboard itself is both the host tool and an open-source repository (`mschulkind-oss/flapboard`), and on local hubs `flapboard` is already adopted as a `managed` project rather than a Siding. To make sending feedback about Flapboard itself follow the exact same zero-dead-end Happy Path:

1. **Web UI Entry Point:** Topbar/footer **"Send Feedback"** link opens `/feedback` (a lightweight composer pre-targeted at `mschulkind-oss/flapboard`, or linked directly from `/sidings` and `/`).
   - If `github_upstream.ready == true`, the user previews Title/Body and clicks **Approve & Submit to `mschulkind-oss/flapboard`**, which creates a local record (in a dedicated `flapboard-feedback` siding or directly records the `external_ref`) and opens the GitHub issue on `mschulkind-oss/flapboard` in one click.
   - If `github_upstream.ready == false`, `/feedback` renders the exact same Happy Path setup nudge (install/auth/opt-in + Re-check) *and* a 1-click **"Open pre-filled issue on GitHub"** button so feedback is never lost even on an unconfigured host.
2. **CLI Sugar (`flapboard feedback`):**
   - `flapboard feedback --title "..." --body "..."` files a Siding/feedback ticket (using a dedicated `flapboard-feedback` siding with `repo: mschulkind-oss/flapboard` so it never collides with the adopted `flapboard` managed project), prints the local Web UI review URL (`http://<hub>/tickets/<ID>`) to approve & upstream, and prints the pre-filled GitHub URL fallback.

---

## 5. Phased Implementation Plan

1. **Slice 1 — Config, Capability Probe & Upstream Endpoint:** Add `github_upstream` to `internal/config`, `GET /v1/github/status`, `flapboard github enable` / `status` CLI helper, and `POST /v1/tickets/{id}/upstream` using `internal/sync/github.Runner` with mocked unit/HTTP tests.
2. **Slice 2 — Web UI Happy Path Onboarding & Upstream Review Flow:** Add the setup status banner (with Re-check, 1-click enable, and pre-filled GitHub URL fallback) to `/sidings` and Siding ticket pages, plus the **Review & Submit Upstream** form and `GITHUB #<n>` result state.
3. **Slice 3 — "Send Feedback to Flapboard" (`/feedback` + `flapboard feedback`):** Add the Web UI topbar entry point + `/feedback` composer and `flapboard feedback` CLI command wired onto the same human-gated upstream flow targeting `mschulkind-oss/flapboard`.

---

## 6. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D-UF1 | Require explicit `github_upstream.enabled: true` opt-in in `config.yaml` (default `false`); rejected auto-enabling upstream creation whenever `gh` is authenticated. *(Designer decision — owner may overturn)* | 2026-12-10 | [§2.1](#21-opt-in-github_upstream-config-configyaml) | No |
| D-UF2 | Gate upstream `gh issue create` strictly on human confirmation in the host Web UI (`POST /v1/tickets/{id}/upstream`); agents only file/dedup Siding tickets; rejected granting jailed agents GitHub write tokens or automatic outbound posting. *(Designer decision — owner may overturn)* | 2026-12-10 | [§1](#1-core-invariants), [§3.2](#32-human-gated-upstream-submission-post-v1ticketsidupstream) | No |
| D-UF3 | Drive onboarding via live `GET /v1/github/status` probe with Re-check, 1-click opt-in, and pre-filled GitHub browser URL fallback at every rung (**Happy Path Principle** *(coined here)*: [§1](#1-core-invariants) invariant 3 — every unconfigured state names the blocker, gives the exact fix with Re-check, and offers a pre-filled browser fallback, never a dead-end error); rejected dead-end error banners, startup-only capability checks, and manual copy-paste without a pre-filled browser fallback. *(Designer decision — owner may overturn)* | 2026-12-10 | [§2.2](#22-live-capability-probe-get-v1githubstatus), [§3.1](#31-prominent-ui-nudge-on-sidings-and-siding-tickets) | No |
| D-UF4 | Strip internal-only comments by default in the upstream preview form and record `external_ref` + `status: upstreamed` + `[PUBLIC · PUBLISHED]` audit comment on success; rejected including internal agent notes by default (public-leak risk) and rejected SQLite-only tracking without canonical Markdown `external_ref`/audit records. *(Designer decision — owner may overturn)* | 2026-12-10 | [§3.2](#32-human-gated-upstream-submission-post-v1ticketsidupstream) | No |
| D-UF5 | Route Flapboard self-feedback (`flapboard feedback` / `/feedback`) through a dedicated `flapboard-feedback` siding targeting `mschulkind-oss/flapboard` so it never collides with an adopted `flapboard` managed project; rejected reusing the adopted `flapboard` project slug (namespace collision) and rejected a separate non-Siding feedback pipeline. *(Designer decision — owner may overturn)* | 2026-12-10 | [§4](#4-dogfooding-send-feedback-to-flapboard-happy-path) | No |
| D-UF6 | Keep Slice 1–3 independent of Phase 2's comment outbox while reusing Phase 1 `internal/sync/github.Runner` and `model.ExternalRef`/`model.Comment` fields; rejected coupling upstream issue creation to Phase 2's comment outbox (merge-conflict risk) and rejected a separate GitHub HTTP client/token store instead of reusing `internal/sync/github.Runner`. *(Designer decision — owner may overturn)* | 2026-12-10 | [§1](#1-core-invariants), [§5](#5-phased-implementation-plan) | No |

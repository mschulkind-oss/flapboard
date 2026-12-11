---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
depends-on:
  - ./sidings-upstream-github-feedback.md
---

# Opt-In Sidings-to-GitHub Upstream Feedback & Flapboard Self-Feedback — Companion Build Plan

**Status:** 2026-12-11. Ready to build against [`sidings-upstream-github-feedback.md`](./sidings-upstream-github-feedback.md) (`stage: DECIDED`, decisions D-UF1 through D-UF6).

> **Precedence.** [`sidings-upstream-github-feedback.md`](./sidings-upstream-github-feedback.md) owns all behavioral decisions, invariants, and state transitions. This plan translates the three phased slices into ordered implementation tasks and verification checks without modifying Phase 2's comment outbox.

---

## 1. Scope and Acceptance Criteria

This plan delivers all three slices of [`sidings-upstream-github-feedback.md`](./sidings-upstream-github-feedback.md):

1. **Slice 1 — Opt-In Config, Capability Probe, and Human-Gated Upstream Endpoint:**
   - `github_upstream` config block in `internal/config/config.go` (`enabled: false` by default, `allow_self_feedback: true` by default) plus an atomic `config.yaml` enable helper (`EnableGitHubUpstream`) preserving existing fields.
   - `Hub.CreateTicket` persists `repo` onto an existing siding's `project.yaml` when `--siding <source> --repo <owner/repo>` is passed and `repo` is not yet set.
   - Live host capability probe (`internal/sync/github`) over the existing injectable `Runner` (`gh --version`, `gh auth status`), `Publisher.CreateIssue(ctx, repo, title, body)` (`gh issue create`), and a pre-filled `https://github.com/<owner>/<repo>/issues/new?title=...&body=...` browser fallback URL helper.
   - `GET /v1/github/status`, human-gated `POST /v1/tickets/{id}/upstream` (rejected in `--read-only`, rejected when `github_upstream.enabled` is false, rejected for non-siding tickets unless allowed for self-feedback, and rejected if `external_ref` already exists), `POST /ui/github/enable`, and `flapboard github status|enable` CLI subcommands.
   - On upstream success, `Hub.UpstreamTicket` atomically updates `external_ref` (`adapter: "github"`, `key: "owner/repo#<n>"`, `url`, `kind: "issue"`), transitions status to `upstreamed`, and appends a `[PUBLIC · PUBLISHED]` audit comment (`visibility: public`, `external_state: published`, `external_url`, `approved_by`) in canonical Markdown before SQLite/SSE updates.
2. **Slice 2 — Web UI Happy Path Onboarding & Upstream Review Flow:**
   - 4-rung Happy Path onboarding banner on `/sidings` (`/external`) and Siding `/tickets/{id}` pages whenever `ready == false` (`gh` missing with platform install hint, `gh` unauthenticated with `gh auth login`, `github_upstream.enabled == false` with 1-click Enable button / `flapboard github enable` fallback, or Siding missing `repo` with inline `owner/repo` setter), each with live **Re-check** (`GET /v1/github/status`) and pre-filled GitHub browser fallback URL.
   - **Review & Submit Upstream to `<owner>/<repo>`** form on open Siding tickets without an `external_ref`, pre-filling editable Target Repo, Title, and Body (excluding internal-only comments by default), **Approve & Create GitHub Issue** confirmation, and post-submit `GITHUB #<n>` badge + Phase 1 `sync.github` tip.
3. **Slice 3 — Dogfooding: "Send Feedback to Flapboard" (`/feedback` + `flapboard feedback`):**
   - Topbar/footer **"Send Feedback"** entry point opening `GET /feedback` (`internal/web/templates/feedback.html`) pre-targeted at `mschulkind-oss/flapboard`, reusing the exact Happy Path onboarding + browser fallback when `ready == false`, and submitting through a dedicated `flapboard-feedback` siding when `ready == true` (guarded by `github_upstream.allow_self_feedback`).
   - `flapboard feedback --title "..." --body "..."` CLI command filing into the `flapboard-feedback` siding (`repo: mschulkind-oss/flapboard`) and printing both the local Web UI review URL and the pre-filled GitHub browser fallback URL.

---

## 2. File Map and Existing Code to Reuse

All paths are relative to the repository root:

```text
internal/config/config.go          # Config struct, Load, GitHubUpstreamConfig, atomic enable helper
internal/hub/hub.go                # Hub, CreateTicket (existing siding repo persistence), UpdateProject, UpstreamTicket
internal/sync/github/github.go     # Runner interface, ExecRunner, Publisher, repoRe, Adapter="github"
internal/server/server.go          # Server, Options, readOnlyMiddleware, /v1/github/status, /v1/tickets/{id}/upstream, /ui/github/*, /feedback
internal/web/embed.go              # //go:embed templates/* static/*, ExternalData, TicketPageData, FeedbackData
internal/web/templates/board.html  # Topbar/footer "Send Feedback" link
internal/web/templates/external.html # /sidings Happy Path banner + inline siding repo setter
internal/web/templates/ticket.html # Siding ticket Happy Path banner + Review & Submit Upstream form + GITHUB #<n> badge
internal/web/templates/feedback.html # New template for GET /feedback
internal/web/static/style.css      # Styling for Happy Path banner, review form, and /feedback composer
internal/cli/cli.go                # cmdServe (ConfigPath/Runner wiring), cmdGithub (status|enable), cmdFeedback
```

---

## Tasks

### Task uf-1: `github_upstream` config, atomic enable helper, and Siding `repo` persistence

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `internal/config/config.go` adds `GitHubUpstreamConfig` (`Enabled bool`, `AllowSelfFeedback *bool` defaulting to `true` via `EffectiveAllowSelfFeedback()`) as `GitHubUpstream GitHubUpstreamConfig` (`yaml:"github_upstream,omitempty"`) on `Config`, preserving `enabled: false` default for existing configs.
  - **c2:** `internal/config/config.go` provides an atomic helper (e.g. `EnableGitHubUpstream(configPath string) (*Config, error)`) that loads `config.yaml`, sets `github_upstream.enabled: true`, and writes back via temp-file + rename (`0600`) without clobbering existing fields or comments-unsafe defaults.
  - **c3:** `Hub.CreateTicket` in `internal/hub/hub.go` sets `Repo` on an existing `external`/`siding` project via `UpdateProject` when `existingProj.Repo == ""` and `strings.TrimSpace(in.Repo) != ""`.
  - **c4:** Unit tests in `internal/config/config_test.go` and `internal/hub/hub_test.go` cover `github_upstream` defaults, atomic `EnableGitHubUpstream` round-trip, and `CreateTicket` persisting `repo` onto an existing siding.

### Task uf-2: Host `gh` capability probe, `Publisher.CreateIssue`, and pre-filled GitHub URL helper

- **After:** uf-1
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `internal/sync/github/github.go` adds `ProbeStatus(ctx context.Context, r Runner, upstreamEnabled, readOnly bool) GitHubStatus` checking `gh --version` (`gh_installed`, platform install hint when false) and `gh auth status` (`gh_authenticated`, `gh_user`, `gh auth login` hint when false), computing `ready = gh_installed && gh_authenticated && upstream_enabled`.
  - **c2:** `Publisher` in `internal/sync/github/github.go` implements `CreateIssue(ctx context.Context, repo, title, body string) (IssueResult, error)` validating `repoRe` (`owner/repo`) and non-empty title, invoking `gh issue create --repo <owner/repo> --title <title> --body <body>`, and parsing the created issue URL and issue number without automatic retries.
  - **c3:** `internal/sync/github/github.go` exports `PrefilledIssueURL(repo, title, body string) string` generating `https://github.com/<owner>/<repo>/issues/new?title=...&body=...` (returning `""` if `repo` is invalid) for zero-dead-end browser fallback.
  - **c4:** Offline unit tests in `internal/sync/github/github_test.go` mock `Runner` and verify all probe rungs (`gh` missing, `gh` unauthenticated, authenticated + disabled, ready), `CreateIssue` invocation/parsing/validation, and `PrefilledIssueURL` encoding.

### Task uf-3: Hub upstream coordination, HTTP API/UI endpoints, and `flapboard github` CLI

- **After:** uf-2
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `Hub.UpstreamTicket(ctx, ticketID, in)` in `internal/hub/hub.go` validates `github_upstream.enabled == true`, verifies the ticket is on an `external`/`siding` board (or `flapboard-feedback` when `allow_self_feedback` is true) and has no existing `external_ref`, resolves `owner/repo` from `in.Repo` or the project's `repo`, calls the injected `CreateIssue` publisher, and atomically records `external_ref` (`adapter: "github"`, `key: "<owner>/<repo>#<num>"`, `url`, `kind: "issue"`), `status: "upstreamed"`, and a `[PUBLIC · PUBLISHED]` audit comment (`visibility: public`, `external_state: published`, `external_url`, `approved_by`) in canonical Markdown before SQLite/SSE updates.
  - **c2:** `internal/server/server.go` exposes `GET /v1/github/status` (running read-only `gh` probes even under `--read-only`/`--dev`), `POST /v1/tickets/{id}/upstream` (enforcing `readOnlyMiddleware`, human actor/non-empty `approved_by`, and `github_upstream.enabled`), `POST /ui/github/enable` (invoking `EnableGitHubUpstream` on configured `ConfigPath` and updating server config in memory; `403` under `--read-only`), and `POST /ui/sidings/{slug}/repo` (updating `<siding>/project.yaml` `repo`).
  - **c3:** `internal/cli/cli.go` wires `ConfigPath` and the `github` issue creator into `Server`/`Hub` in `cmdServe` and adds `flapboard github status` and `flapboard github enable` subcommands.
  - **c4:** Unit tests in `internal/hub/hub_test.go`, `internal/server/server_test.go`, and `internal/cli/cli_test.go` cover `GET /v1/github/status`, `POST /v1/tickets/{id}/upstream` (success, already-upstreamed conflict, non-siding rejection, disabled opt-in rejection, `--read-only` `403`), canonical Markdown persistence across `reindex`, and `flapboard github status|enable`.

### Task uf-4: Web UI Happy Path onboarding banner and Review & Submit Upstream flow

- **After:** uf-3
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `internal/web/embed.go`, `internal/web/templates/external.html`, and `internal/web/templates/ticket.html` render the 4-rung Happy Path banner whenever `ready == false` (`gh` missing with install command, `gh` unauthenticated with `gh auth login`, `github_upstream.enabled == false` with 1-click Enable form to `POST /ui/github/enable` or `flapboard github enable` notice under `--read-only`, and inline Siding `repo` setter posting to `POST /ui/sidings/{slug}/repo`), each including a live **Re-check** control (`GET /v1/github/status`) and **Open pre-filled issue in GitHub** fallback link.
  - **c2:** On open Siding tickets with resolved `owner/repo` and no `external_ref` when `ready == true`, `internal/web/templates/ticket.html` renders **Review & Submit Upstream to `<owner>/<repo>`** with editable Target Repo, Title, and Body (initialized from ticket body + optionally selected public/repro comments, excluding `internal` comments by default) and **Approve & Create GitHub Issue** submitting to `POST /v1/tickets/{id}/upstream` (disabled under `--read-only`).
  - **c3:** After submission, `/tickets/{id}` displays the clickable `GITHUB #<num>` badge linking to the live GitHub issue and a non-blocking tip about enabling Phase 1 `sync.github` (`issues: true`) to sync replies back.
  - **c4:** Unit tests in `internal/server/server_test.go` and `internal/web/embed_test.go` verify all 4 Happy Path rungs on `/sidings` and `/tickets/{id}`, default exclusion of internal comments from the preview body, `--read-only` button disabling, and end-to-end UI submission with mocked `Runner`.

### Task uf-5: "Send Feedback to Flapboard" (`/feedback` + `flapboard feedback`)

- **After:** uf-4
- **Seat:** build
- **Waits on questions:** none
- **Criteria:**
  - **c1:** `internal/web/templates/board.html` (and shared nav/footer) adds a **"Send Feedback"** link to `/feedback`; `GET /feedback` (`internal/web/templates/feedback.html`) renders a lightweight composer pre-targeted at `mschulkind-oss/flapboard` (respecting `github_upstream.allow_self_feedback`), showing the Happy Path onboarding banner + 1-click **"Open pre-filled issue on GitHub"** fallback when `ready == false`, and **Approve & Submit to `mschulkind-oss/flapboard`** (`POST /ui/feedback`) when `ready == true`, filing into the dedicated `flapboard-feedback` siding and upstreaming in one click.
  - **c2:** `internal/cli/cli.go` adds `flapboard feedback --title "..." --body "..."` (plus `--kind`) filing a ticket into the `flapboard-feedback` siding with `repo: mschulkind-oss/flapboard` (never colliding with an adopted `flapboard` managed project) and printing both the local Web UI review URL and the pre-filled GitHub browser fallback URL.
  - **c3:** Unit tests in `internal/server/server_test.go` and `internal/cli/cli_test.go` verify `/feedback` when ready vs. unconfigured, `flapboard-feedback` siding isolation from an adopted `flapboard` managed project, `allow_self_feedback: false` handling, and `flapboard feedback` CLI output.

---

## 4. Verification Commands

Run targeted package tests during implementation and the full read-only CI gate before landing:

```bash
go test -timeout 60s ./internal/config/... ./internal/sync/github/... ./internal/hub/... ./internal/server/... ./internal/web/... ./internal/cli/...
just check-ci
```

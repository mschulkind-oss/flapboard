---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
next: "Execute Tasks pe-1 through pe-5 in order"
depends-on:
  - ./policy-and-external-lifecycle.md
  - ./external-lifecycle.sm
---

# Policy Engine, Human Auth, Provenance, and External Lifecycle — Companion Build Plan

**Status:** 2026-12-11 — Ready to build against `main`.

> **Precedence.** [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md) and [`external-lifecycle.sm`](./external-lifecycle.sm) own all behavioral decisions (D-PE1 through D-PE6). Later decisions D-PE7 and D-PE8 build in [tg-2](./ticket-dependency-graphs-plan.md#task-tg-2-preserve-independently-approved-project-and-role-pairs) and [tg-3](./ticket-dependency-graphs-plan.md#task-tg-3-apply-configurable-action-defaults-to-external-contributions) of the ticket dependency graphs plan, not in this plan. Stop and report if a named file is dirty with unrelated work, a predicted red test fails to fail, or an unrelated gate fails.

---

## 1. Scope and Build Order

1. **`pe-1`:** Host-only `human.token` + `flapboard auth browser` + rolling 400-day `HttpOnly; SameSite=Strict` cookie + CSRF guard + hard `403 human_approval_required` on all human-gated routes + unit/server/fuzz tests.
2. **`pe-2`:** Repo-wide Go fuzzing suite (`testing.F` in `model`, `store`, `index`, `server`, `sync/github`) + `just fuzz` recipe in `Justfile`.
3. **`pe-3`:** `statemap gen --go` lifecycle package (`internal/lifecycle/` from `docs/design/external-lifecycle.sm` + `Justfile` drift check in `lint-ci`) + `provenance`/`trust`/`sensitivity`/`source_ref` fields on tickets/comments + Gate 1 quarantine hiding `quarantined` tickets from agent `watch`/`attention`.
4. **`pe-4`:** Pure default-deny policy engine (`internal/policy` with `forbid > require_human > allow`, authoritative principals, $N \times N$ filing rules, GitHub `trusted_authors`, `auto_build_kinds`, `close_on_publish`) + `flapboard policy explain` / `flapboard policy rules` + property/fuzz tests.
5. **`pe-5`:** Unified `/outbox` UI & handlers for Gate 1 Admit, Gate 3 Approve Build / Decline, Gate 5/6 Approve & Post + *"Also close GitHub issue"* checkbox, trust-source onboarding defaults, and `/outbox` policy-proposal review.

---

## Tasks

### Task pe-1: Implement host-only human auth (`human.token`, `flapboard auth browser`, rolling permanent cookie, CSRF guard)

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - `flapboard serve` ensures `<config-dir>/human.token` exists (`0600`, 32 random bytes hex/base64url). Never mount or expose this token in agent APIs.
  - `POST /v1/auth/human-code` accepts `Authorization: Bearer <human.token>` and returns a single-use 2-minute login code + URL (`/auth/human?code=...`).
  - `GET /auth/human?code=...` consumes the code, sets `flapboard_human_session` (`HttpOnly; SameSite=Strict; Path=/; Max-Age=34560000` HMAC-SHA256 signed with `human.token`), and redirects `303` to `/outbox`.
  - Valid `flapboard_human_session` cookies are refreshed (`Max-Age=34560000`) on browser requests so the session never expires in normal use.
  - All human-gated routes (`/ui/outbox/*/approve`, `/ui/outbox/*/reject`, `/ui/github/enable`, `/v1/tickets/*/upstream`) require valid `flapboard_human_session` + same-origin CSRF check (`Sec-Fetch-Site` / `Origin`), returning `403` with `code: "human_approval_required"` when missing (even if an agent bearer token or `Tailscale-User-Login` is sent).
  - `flapboard auth browser` CLI subcommand reads `<config-dir>/human.token`, mints the code, and prints/opens the login URL.
- **Tests first:** Add tests in `internal/server/human_auth_test.go` and `internal/cli/cli_test.go` covering: agent bearer token / `X-Scope-Project` / `Tailscale-User-Login` rejected with `403 human_approval_required`, single-use 2m code exchange, rolling cookie refresh, CSRF rejection, `flapboard auth browser`, and `FuzzHumanSessionCookie`.
- **Gates:**
  - `go test -race ./internal/server/... ./internal/cli/...`
  - `just check-fast`
- **Commit message:** `feat(auth): add host-only human.token, rolling browser cookie, and human-gate enforcement`
- **Criteria:**
  - **c1:** `flapboard serve` ensures `<config-dir>/human.token` (`0600`) exists and `POST /v1/auth/human-code` + `GET /auth/human?code=...` set a rolling 400-day `flapboard_human_session` cookie.
  - **c2:** All human-gated routes enforce `flapboard_human_session` + CSRF check (`403 human_approval_required` otherwise), `flapboard auth browser` works, and `go test -race ./internal/server/... ./internal/cli/...` + `just check-fast` pass.

### Task pe-2: Add repo-wide Go fuzzing targets (`testing.F`) and `just fuzz` recipe

- **After:** pe-1
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Add `Fuzz*` targets in `internal/model`, `internal/store`, `internal/index`, `internal/server`, and `internal/sync/github` covering frontmatter/ID/topic parsing, Markdown round-trips, FTS5 query formatting, HTTP filter/auth parsing, and GitHub webhook/issue payload parsing.
  - Add a `fuzz` recipe in `Justfile` running short fuzz smoke passes across all packages with `Fuzz*` targets (e.g., `-fuzztime=5s`).
  - Ensure all `Fuzz*` targets pass cleanly under `go test -short -race ./...` (seed corpus execution).
- **Tests first:** Add `Fuzz*` tests in each package with valid and adversarial seed corpora; verify `go test -fuzz=... -fuzztime=3s` passes on each.
- **Gates:**
  - `just fuzz`
  - `just check-fast`
- **Commit message:** `test(fuzz): add repo-wide Go fuzz targets and just fuzz recipe`
- **Criteria:**
  - **c1:** `Fuzz*` targets exist in `internal/model`, `internal/store`, `internal/index`, `internal/server`, and `internal/sync/github` and pass `just fuzz`.
  - **c2:** All `Fuzz*` seed corpora pass under `go test -short -race ./...` and `just check-fast`.

### Task pe-3: Generate `internal/lifecycle/` from the external lifecycle state machine and add provenance/trust/sensitivity + Gate 1 quarantine

- **After:** pe-1
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Run `statemap gen --go --out internal/lifecycle docs/design/external-lifecycle.sm` and add `statemap check docs/design/external-lifecycle.sm` + `statemap gen --go --check --out internal/lifecycle docs/design/external-lifecycle.sm` to `Justfile` `lint-ci` (per [`external-lifecycle.sm`](./external-lifecycle.sm)).
  - Add additive `Provenance`, `Trust`, `Sensitivity`, `SourceRef`, and `LifecycleState` fields on `model.Ticket` / `model.Comment` (backwards-compatible YAML/JSON, SQLite index schema bump).
  - Surface provenance/trust/sensitivity badges in CLI (`show`, `list`, `watch --json`) and Web UI.
  - Gate 1 quarantine: `quarantined` tickets are excluded from `flapboard attention` and `flapboard watch --for` until admitted.
- **Tests first:** Add tests in `internal/model`, `internal/index`, `internal/lifecycle`, `internal/server`, and `internal/cli` verifying `statemap` transitions, provenance defaults (`github:*` -> `untrusted`), and quarantine exclusion from `attention`/`watch`.
- **Gates:**
  - `statemap check docs/design/external-lifecycle.sm`
  - `just check-fast`
- **Commit message:** `feat(lifecycle): generate statemap router, add provenance metadata, and enforce Gate 1 quarantine`
- **Criteria:**
  - **c1:** `internal/lifecycle/` is generated from `docs/design/external-lifecycle.sm` via `statemap gen --go` and `Justfile` `lint-ci` enforces `statemap check` + `statemap gen --go --check`.
  - **c2:** `Provenance`, `Trust`, `Sensitivity`, `SourceRef`, and `LifecycleState` are stored/indexed/surfaced, Gate 1 quarantine excludes `quarantined` tickets from `attention`/`watch`, and `just check-fast` passes.

### Task pe-4: Implement `internal/policy` core, authoritative principals, and `flapboard policy explain|rules`

- **After:** pe-3
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Implement pure `internal/policy` evaluator: `(Principal, Action, Resource) -> Decision{Effect, MatchedRules, Origin, Rationale, Remedy}` with `forbid > require_human > allow` default-deny.
  - Derive authoritative `Principal` from token config / proxy auth (never self-asserted `X-Actor` for authorization).
  - Support hub + per-project rules in `config.yaml` / `project.yaml`: $N \times N$ filing rules (defaulting to internal `allow`), `trusted_authors`, `auto_build_kinds` (default `[bug]`), `require_human_approval` (default `true`), `close_on_publish` (default `ask`).
  - Add `GET /v1/policy/explain` and `GET /v1/policy/rules` plus Goldfish-style `flapboard policy explain` and `flapboard policy rules` CLI subcommands.
  - Add `FuzzPolicyEvaluate` and property tests proving `forbid` always wins and no non-human principal can satisfy human-gated actions.
- **Tests first:** Add `internal/policy/policy_test.go` (unit + property + `FuzzPolicyEvaluate`) and CLI/server tests for `policy explain` and `policy rules`.
- **Gates:**
  - `go test -race ./internal/policy/... ./internal/server/... ./internal/cli/...`
  - `just check-fast`
- **Commit message:** `feat(policy): add default-deny policy engine, authoritative principals, and policy explain CLI`
- **Criteria:**
  - **c1:** `internal/policy` implements default-deny `forbid > require_human > allow` evaluation with authoritative principals and hub/project rules (`N x N` filing, `trusted_authors`, `auto_build_kinds`, `require_human_approval`, `close_on_publish`).
  - **c2:** `GET /v1/policy/explain`, `GET /v1/policy/rules`, and `flapboard policy explain|rules` work, `FuzzPolicyEvaluate` + property/server/CLI tests pass, and `just check-fast` passes.

### Task pe-5: Unify `/outbox` gates (Admit, Build Approval, Reply + Close GitHub Issue, Policy Proposals)

- **After:** pe-4
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Extend `/outbox` (protected by `human_approval_required` from `pe-1`) to show and execute:
    1. Gate 1 **Admit** / **Decline** for quarantined external tickets.
    2. Gate 3 **Approve Build** / **Decline** for triaged external `feature`/`discussion`/`idea` tickets.
    3. Gate 5/6 **Approve & Post** with an optional **"Also close GitHub issue"** checkbox (calling `gh issue close` via the injectable runner when checked) and **Skip Outbox** dismissal.
    4. **Policy Change Proposals** submitted by agents for human approval.
  - Keep linked tickets in `awaiting_outbox` until published or explicitly skipped so they never silently clear.
  - Surface explicit trust-source defaults when enabling GitHub sync in `flapboard adopt` / UI.
- **Tests first:** Add tests in `internal/server/server_test.go` and `internal/sync/github/github_test.go` covering Gate 1 admit, Gate 3 build approval, Gate 6 issue close on outbox publish, and human-cookie enforcement on all new `/ui/outbox/*` endpoints.
- **Gates:**
  - `just check-fast`
- **Commit message:** `feat(outbox): unify inbound admit, build approval, GitHub issue close, and policy proposals`
- **Criteria:**
  - **c1:** `/outbox` supports Gate 1 Admit/Decline, Gate 3 Approve Build/Decline, Gate 5/6 Approve & Post with optional "Also close GitHub issue" checkbox + Skip Outbox, and Policy Change Proposals, all protected by `human_approval_required`.
  - **c2:** Linked tickets remain `awaiting_outbox` until published or skipped, trust-source onboarding defaults are surfaced, and `just check-fast` passes.

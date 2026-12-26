---
title: "GitHub-Driven Branch-Change Watch Events and Opt-In Quarantined Watch Filtering"
status: accepted
stage: DECIDED
updated: 2026-12-26
owner: mschulkind
next: "Split into two independent build items (GitHub Syncer default-branch polling via branch.updated and policy-gated --include-untrusted watch delivery) and implement."
tags: [github, watch, events, policy, quarantine]
vantage:
  status-chip: true
design-audit:
  open-oqs: []
---

# GitHub-Driven Branch-Change Watch Events and Opt-In Quarantined Watch Filtering

**Status:** 2026-12-26. Settled (`GB-D1`–`GB-D3`). Evidence verified at `a16c95b`. Ready to split into two independent build items per Section 4.

> **In short.** Flapboard will extend shipped `POST /v1/branch-events` with `Syncer`-polled GitHub default-branch advance events reusing `branch.updated` (`source: "github"`, conditional ETags under `Governor`, silent startup seeding), and add an authorization-gated `--include-untrusted` (`?include_untrusted=1`) flag on `flapboard watch` / `/v1/attention` so authorized triage runners can observe quarantined items without letting ordinary jailed tokens bypass `consider: hold`.

**Reads with:** [`branch-change-watch-events.md`](../reference/branch-change-watch-events.md) (shipped `POST /v1/branch-events`, `branch.updated`, and rollback purge), [`../reference/policy-and-external-lifecycle.md`](../reference/policy-and-external-lifecycle.md) (Gate 1 quarantine and `consider: allow|hold` defaults), [`github-sync.md`](../reference/github-sync.md) (`Syncer` polling loop and `Governor` rate-limit budget), [`policy-action-defaults.md`](../reference/policy-action-defaults.md) (shipped `consider: allow` default and explicit holds), [`agent-attention-and-duty.md`](../reference/agent-attention-and-duty.md) (`watch --for` filtering and attention catch-up).

---

## 1. What exists today

Each fact below was verified in the tree at `a16c95b`.

### 1.1 Shipped push-in branch events (`branch.updated`)

- [`branch-change-watch-events.md`](../reference/branch-change-watch-events.md) shipped caller-pushed branch events with no tickets and no canonical Markdown files:
  - `POST /v1/branch-events` ([`internal/server/branch_events.go`](../../internal/server/branch_events.go)) validates project slug, scope, and `ticket:update` policy, then calls `(*Hub).RecordBranchChange` ([`internal/hub/branch_events.go`](../../internal/hub/branch_events.go)).
  - `RecordBranchChange` appends one ephemeral `branch.updated` event (`index.BranchUpdatedEventType` in [`internal/index/index.go`](../../internal/index/index.go)) with payload keys `repository`, `branch`, `old_revision`, and `new_revision`.
  - `flapboard branch-event` ([`internal/cli/branch_event.go`](../../internal/cli/branch_event.go)) posts to that route, and `branchOrDisplayID` / `formatCompactEvent` ([`internal/cli/cli.go`](../../internal/cli/cli.go)) format `branch.updated` lines on `flapboard watch`.
- `EventFilter.Matches` ([`internal/index/index.go`](../../internal/index/index.go)) suppresses `branch.updated` unless `Types` explicitly contains `branch.updated`, so default `watch --for`, `watch --all`, and audience-mode streams never receive branch events ([`D-BE4`](../reference/branch-change-watch-events.md#D-BE4)).
- [`D-BE2`](../reference/branch-change-watch-events.md#D-BE2) (a designer decision the owner may overturn) explicitly settled that callers push branch changes through `POST /v1/branch-events` and the hub does not poll GitHub or accept webhooks for them.
- [`D-BE8`](../reference/branch-change-watch-events.md#D-BE8) requires purging the stopped hub's effective SQLite database before rolling back to a hub binary that predates `branch.updated`, because older binaries lack the `Types` opt-in gate in `EventFilter.Matches`.

### 1.2 GitHub polling and default-branch metadata

- `Syncer.runDue` ([`internal/sync/github/github.go`](../../internal/sync/github/github.go)) runs inside `flapboard serve` unless `--read-only` is set ([`github-sync.md`](../reference/github-sync.md)). It polls:
  - Adopted projects where `Project.GitHubSyncEnabled()` is true (`sync.github.enabled: true` in `project.yaml`, `model.GitHubSyncConfig` in [`internal/model/model.go`](../../internal/model/model.go), with `DefaultGitHubPollInterval` of `60s` and adaptive backoff up to `5m`).
  - Organizations configured under `github_sync.orgs` in `config.yaml` (`config.GitHubOrgSyncConfig` in [`internal/config/config.go`](../../internal/config/config.go)).
  - Allowlisted PR searches (`runDuePRSearch`) and tracked open PRs (`runDueTrackedPRs`).
- All GitHub API calls go through `gh api` behind `Syncer`'s `Runner` seam and the shared live-quota `Governor` ([`internal/sync/github/budget.go`](../../internal/sync/github/budget.go)), using conditional `If-None-Match` requests (`304 Not Modified` does not spend primary rate limit). Flapboard exposes no inbound GitHub webhook route today.
- `Syncer` currently polls issues, pull requests, comments, check runs, commit statuses, and reviews. It does **not** fetch repository `default_branch` metadata or `/git/ref/heads/*` endpoints.
- `ProjectConfig.DefaultBranch` ([`internal/config/config.go`](../../internal/config/config.go)) is a host `config.yaml` setting currently used only as a fallback ref for public roadmap retrieval ([`internal/hub/public_roadmap.go`](../../internal/hub/public_roadmap.go)), not for branch polling.

### 1.3 Untrusted GitHub items and Gate 1 quarantine

- Since [`D-PE4`](../reference/policy-and-external-lifecycle.md#7-decision-ledger) and [`D-PE8`](../reference/policy-and-external-lifecycle.md#7-decision-ledger) shipped (documented in [`policy-action-defaults.md`](../reference/policy-action-defaults.md)), the built-in default for `policy.external_defaults.consider` is **`allow`**, not `hold`:
  - In `Engine.Evaluate` for `ActionGateAdmit` ([`internal/policy/policy.go`](../../internal/policy/policy.go)), new untrusted external GitHub items receive `EffectAllow` (`default:consider`) and are created with `lifecycle_state: "admitted"` while retaining `trust: "untrusted"` and `provenance: "github:<repo>"`. They already wake `flapboard watch --for` and appear in `flapboard attention` with no new CLI flag.
  - Items enter `lifecycle_state: "quarantined"` (`model.LifecycleQuarantined` in [`internal/model/model.go`](../../internal/model/model.go)) only when an operator explicitly configured `consider: hold` (in hub `config.yaml` or project `<store>/<slug>/external-defaults.yaml`), an explicit `PolicyRule` returned `require_human` or `deny` for `gate:admit`, cross-trust bridge intake quarantined the item, or the item is a legacy held ticket.
- On the watch and attention paths:
  - `EventFilter.Matches` ([`internal/index/index.go`](../../internal/index/index.go)) rejects events with `ev.LifecycleState == model.LifecycleQuarantined` inside the `len(f.ForProjects) > 0` (`watch --for`) branch. Filters without `ForProjects` (such as `watch --project <slug>`) do not check `LifecycleQuarantined` in `EventFilter.Matches`.
  - `evaluateTicketAttention` and `ListAttentionWithBlockerFilter` ([`internal/index/index.go`](../../internal/index/index.go)) exclude quarantined tickets and quarantined lifecycle transitions from `GET /v1/attention`, which `cmdWatch` ([`internal/cli/cli.go`](../../internal/cli/cli.go)) queries for `attention.pending` catch-up on every `watch --for` connect and reconnect unless `--skip-pending` is passed.
  - `Server.handleEvents` ([`internal/server/server.go`](../../internal/server/server.go)) parses `for`, `topic`, `include_self`, `project`, `watcher`, `ticket`, `status`, `kind`, `type`, and `since`. No `include_untrusted` query parameter or `--include-untrusted` flag exists.

---

## 2. Why this request cannot be built without owner rulings

The saved request words ask to:

- Emit stateless `git.push` / branch ref-update pass-through events on `flapboard watch` without creating tickets when tracked default branches advance, building on shipped `POST /v1/branch-events`.
- Add an explicit opt-in watch flag (for example `--include-untrusted`) for quarantined GitHub items so triage runners do not have to poll.
- Preserve safe client/server backwards compatibility ([`AGENTS.md`](../../AGENTS.md)).

Three concrete conflicts and product/security boundaries block building directly from those words:

1. **Reversing [`D-BE2`](../reference/branch-change-watch-events.md#D-BE2) (polling vs webhooks and opt-in scope).** Shipped `POST /v1/branch-events` intentionally excludes GitHub polling and webhooks. Reversing that requires choosing between local-first `Syncer` polling (poll-interval latency, ETag budget) and inbound GitHub webhooks (sub-second latency, new public HTTP attack surface and secret management), plus choosing which repositories are considered "tracked default branches."
2. **Wire event type (`branch.updated` vs `git.push`).** Shipped `POST /v1/branch-events`, `EventFilter.Matches`, and `formatCompactEvent` use `branch.updated` ([`D-BE1`](../reference/branch-change-watch-events.md#D-BE1), [`D-BE4`](../reference/branch-change-watch-events.md#D-BE4)), while the request names `git.push` / branch ref-update events. Introducing a second event type duplicates opt-in filtering, CLI rendering, and rollback purge requirements ([`D-BE8`](../reference/branch-change-watch-events.md#D-BE8)) unless a separate type is intentionally wanted.
3. **Gate 1 quarantine trust boundary under shipped `consider: allow`.** On trunk today, untrusted GitHub items are already delivered to `watch --for` by default (`consider: allow`). Quarantined items exist only under an explicit operator hold (`consider: hold`, a `gate:admit` hold rule, legacy holds, or cross-trust bridge quarantine). Letting any caller pass a client CLI flag (`--include-untrusted`) to receive quarantined events on `watch --for` would let an ordinary jailed agent override an operator's explicit `consider: hold` quarantine unless gated by policy/token authority — or the flag may be unnecessary now that `consider: allow` is shipped.

---

## 3. Open Questions

1. ✅ **OQ-GB1: How should Flapboard detect GitHub default-branch advances, and which repositories opt in?**

   [`D-BE2`](../reference/branch-change-watch-events.md#D-BE2) settled that callers push branch changes to `POST /v1/branch-events` and the hub neither polls GitHub nor accepts webhooks. Detecting GitHub default-branch advances inside the hub reverses that designer decision and determines both network exposure and rate-limit cost.

   - **A — Poll via `Syncer` for repos already under GitHub sync (`sync.github.enabled: true` and `github_sync.orgs`).** Keeps Flapboard local-first with zero inbound webhook endpoint and zero new config keys for synced projects. `Syncer` resolves each repo's `default_branch` and polls `repos/{repo}/git/ref/heads/{branch}` using conditional `If-None-Match` requests under `Governor` on the existing 60s–5m adaptive timer, seeding the initial head SHA silently on startup so restarts never emit spurious events.
   - **B — Poll via `Syncer` only when explicitly opted in (`sync.github.branches: true` or org equivalent).** Same local-first `gh api` + `ETag` + `Governor` mechanism as Option A, but off by default so existing issue/PR pollers spend zero extra requests unless an operator enables branch tracking per project or org.
   - **C — Accept inbound GitHub `push` webhooks (`POST /v1/webhooks/github`), with or without polling fallback.** Delivers sub-second push notifications, at the cost of exposing an inbound HTTP webhook endpoint and managing per-repo or per-org HMAC webhook secrets.
   - **D — Keep [`D-BE2`](../reference/branch-change-watch-events.md#D-BE2) push-only (`POST /v1/branch-events`).** Do not add hub-side GitHub branch polling or webhooks; external workflows (GitHub Actions, local hooks, or scripts) call `POST /v1/branch-events` when branches advance.

   <!-- vantage: question id=OQ-GB1 leaning="A — poll via Syncer for repos already under GitHub sync (sync.github.enabled: true and github_sync.orgs), using conditional ETag requests under Governor with no inbound webhook endpoint and silent startup seeding." -->

   _Leaning:_ A — poll via `Syncer` for repos already under GitHub sync (`sync.github.enabled: true` and `github_sync.orgs`). It stays local-first with no public inbound attack surface, requires no extra configuration for projects already syncing GitHub, and costs zero primary quota on `304 Not Modified` under `Governor`.

   **Answer:**

   > **A (2026-12-26, owner ruling → `GB-D1`).** Poll via `Syncer` for repos already under GitHub sync (`sync.github.enabled: true` and `github_sync.orgs`) using conditional `If-None-Match` ETag requests under `Governor` with silent startup seeding and no inbound webhook endpoint.

2. ✅ **OQ-GB2: Should GitHub-detected default-branch advances reuse `branch.updated` or emit a new `git.push` event type?**

   Shipped `POST /v1/branch-events` emits `branch.updated` ([`D-BE1`](../reference/branch-change-watch-events.md#D-BE1)), which `EventFilter.Matches` suppresses unless `--type branch.updated` is passed ([`D-BE4`](../reference/branch-change-watch-events.md#D-BE4)) and `formatCompactEvent` already renders. The request references `POST /v1/branch-events` while naming `git.push` / branch ref-update events.

   - **A — Reuse `branch.updated` (via `Hub.RecordBranchChange`, with additive payload metadata such as `source: "github"`).** Watchers subscribe with one type (`--type branch.updated`) whether an advance came from GitHub or a local hook, existing text/compact renderers work unchanged, and rollback keeps the single [`D-BE8`](../reference/branch-change-watch-events.md#D-BE8) event-type contract.
   - **B — Emit a new `git.push` event type (opt-in via `--type git.push`, separate from `branch.updated`).** Lets watchers subscribe to GitHub-observed pushes without caller-posted `branch.updated` events, at the cost of a second opt-in rule in `EventFilter.Matches`, a second CLI formatter branch, and a second event type subject to the [`D-BE8`](../reference/branch-change-watch-events.md#D-BE8) rollback purge.

   <!-- vantage: question id=OQ-GB2 leaning="A — reuse branch.updated via Hub.RecordBranchChange with additive payload metadata (source: github) so watchers use one uniform --type branch.updated contract." -->

   _Leaning:_ A — reuse `branch.updated` via `Hub.RecordBranchChange` with additive payload metadata (for example `source: "github"`). One event type avoids splitting watcher subscriptions, formatting, and rollback handling across two synonymous branch-advance types.

   **Answer:**

   > **A (2026-12-26, owner ruling → `GB-D2`).** Reuse `branch.updated` via `Hub.RecordBranchChange` with additive payload metadata (`source: "github"`) so watchers subscribe through one uniform `--type branch.updated` contract.

3. ✅ **OQ-GB3: Should `flapboard watch` add `--include-untrusted` for quarantined GitHub items, and if so, who may use it?**

   Since [`D-PE4`](../reference/policy-and-external-lifecycle.md#7-decision-ledger) and [`D-PE8`](../reference/policy-and-external-lifecycle.md#7-decision-ledger) shipped, the built-in default (`consider: allow`) already admits untrusted GitHub items to `watch --for` and `attention` with `trust: untrusted` intact. Items enter `lifecycle_state: "quarantined"` only when an operator explicitly configured a hold (`consider: hold` or a `gate:admit` hold rule), under legacy holds, or via cross-trust bridge quarantine.

   - **A — Add `--include-untrusted` (`?include_untrusted=1`), gated by authorization.** Default `watch --for` and `/v1/attention` catch-up keep excluding `lifecycle_state == "quarantined"`. Passing `--include-untrusted` includes quarantined items (preserving `trust: untrusted` and `lifecycle_state: quarantined` labels) only for callers authorized by host config or policy (for example a token/policy grant for triage runners), returning `403` to ordinary jailed tokens so they cannot bypass an operator's `consider: hold` quarantine with a CLI flag.
   - **B — Add `--include-untrusted` (`?include_untrusted=1`) as an unconditional client opt-in for any readable project.** Any caller with `ticket:read` on the project may pass `--include-untrusted` on `watch --for` (and `/v1/attention` catch-up) with no extra host token config, treating `consider: hold` strictly as a default-notification filter rather than a read boundary.
   - **C — Do not add `--include-untrusted`; keep `consider: hold` strict and rely on shipped `consider: allow`.** Quarantined items stay out of `watch --for` and `/v1/attention` until human admission in `/outbox`. Triage runners that want live untrusted GitHub items without polling use the shipped `consider: allow` default while `repair: verified` and `design: ask` gate actions.

   <!-- vantage: question id=OQ-GB3 leaning="A — add --include-untrusted (?include_untrusted=1) gated by host/policy authorization so dedicated triage runners can watch quarantined items without polling while ordinary jailed agents cannot bypass an operator's consider: hold quarantine with a CLI flag." -->

   _Leaning:_ A — add `--include-untrusted` (`?include_untrusted=1`) gated by host/policy authorization. It fulfills the triage-runner request for projects that run `consider: hold`, while preventing ordinary jailed agents from overriding an explicit operator hold just by passing a flag. (If `consider: allow` already covers every intended triage runner, Option C avoids adding any new flag or query parameter.)

   **Answer:**

   > **A (2026-12-26, owner ruling → `GB-D3`).** Add `--include-untrusted` (`?include_untrusted=1`) gated by host/policy authorization (`403` for unauthorized tokens) so dedicated triage runners can watch quarantined items without letting ordinary jailed agents bypass an operator's `consider: hold`.

---

## Decision Ledger

| ID | Date | Ruling | Notes |
| :--- | :--- | :--- | :--- |
| `GB-D1` | 2026-12-26 | Poll default branches via `Syncer` for repos already under GitHub sync (`sync.github.enabled: true` and `github_sync.orgs`) using conditional `If-None-Match` ETags under `Governor` with silent startup seeding ([`OQ-GB1`](#OQ-GB1) Option A). | Local-first; zero inbound webhook endpoint; last-seen head SHAs remain strictly ephemeral. |
| `GB-D2` | 2026-12-26 | Reuse `branch.updated` via `Hub.RecordBranchChange` with additive `source: "github"` metadata ([`OQ-GB2`](#OQ-GB2) Option A). | Single `--type branch.updated` contract and existing `D-BE8` rollback handling. |
| `GB-D3` | 2026-12-26 | Add `--include-untrusted` (`?include_untrusted=1`) on `watch` / `/v1/attention` gated by host/policy authorization, returning `403` to unauthorized callers ([`OQ-GB3`](#OQ-GB3) Option A). | Preserves `consider: hold` isolation for ordinary jailed agents while unblocking authorized triage runners. |

---

## 4. Scope, compatibility, and build split (after rulings)

The following notes record designer observations (the owner may overturn any of them) that will guide the settled specification once [OQ-GB1](#OQ-GB1), [OQ-GB2](#OQ-GB2), and [OQ-GB3](#OQ-GB3) are answered:

- **Two independent behaviors (request flaw F5).** GitHub-driven default-branch events ([OQ-GB1](#OQ-GB1), [OQ-GB2](#OQ-GB2)) and opt-in quarantined watch delivery ([OQ-GB3](#OQ-GB3)) share no code path or dependency. If rulings leave both in scope, they should be split into two independent build items so each lands and verifies cleanly on its own.
- **Canonical / ephemeral split.** Regardless of which option wins in [OQ-GB1](#OQ-GB1) and [OQ-GB2](#OQ-GB2), branch-advance events remain ticketless and write no canonical Markdown files ([`AGENTS.md`](../../AGENTS.md)). If `Syncer` polls default branches, last-seen head SHAs belong in ephemeral state (in-memory `Syncer` state seeded silently on first poll, or SQLite metadata), never in canonical `project.yaml`.
- **Safe client/server version skew.** Any new query parameter (such as `?include_untrusted=1`) or config field must be additive so older hubs ignore unknown query parameters/YAML keys and older clients keep receiving today's default watch stream without quarantined or branch-advance events. Any new event type introduced under [OQ-GB2](#OQ-GB2) Option B must carry the same rollback-purge requirement as [`D-BE8`](../reference/branch-change-watch-events.md#D-BE8).
- **Audience streams stay isolated.** Audience-mode streams (`streamProjectedEvents` in [`internal/server/projected_seq.go`](../../internal/server/projected_seq.go)) must continue excluding both branch events ([`D-BE4`](../reference/branch-change-watch-events.md#D-BE4)) and quarantined external items.

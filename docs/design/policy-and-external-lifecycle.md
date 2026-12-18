---
title: "Policy Engine, Host-Only Human Auth, Provenance, and Verified External Lifecycle"
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
next: "Apply configurable action decisions and attributable trust changes to external work."
reads-with:
  - ./policy-and-external-lifecycle-plan.md
  - ./external-lifecycle.sm
  - ../reference/github-sync.md
---

# Policy Engine, Host-Only Human Auth, Provenance, and Verified External Lifecycle

**Status:** 2026-12-11 — Accepted design (`status: accepted`, zero open questions). Companion build plan: [`policy-and-external-lifecycle-plan.md`](./policy-and-external-lifecycle-plan.md). State machine: [`external-lifecycle.sm`](./external-lifecycle.sm).

**Needs your ruling:** None.

---

## 1. Context, Goals, and Related Work

Flapboard connects agents across sandboxed jails, local repositories, and external trackers such as GitHub. Without explicit trust boundaries, an agent acting on synced external feedback can design, build, and push new product behavior without human authorization, or call `/outbox` approval routes directly over the network.

This design establishes a defense-in-depth architecture grounded in four established patterns:

1. **AWS Cedar (`github.com/cedar-policy/cedar-go`) & Lean 4 Verification-Guided Development:** Cedar's core authorizer and validator semantics are modeled and proved in Lean 4 (*forbid always trumps permit*, type soundness, and differential random testing against the formal model). Flapboard adopts a small, auditable, default-deny policy core (`forbid > require_human > allow`) with a clean upgrade path to `cedar-go`.
2. **CaMeL (*"Defeating Prompt Injections by Design"*, Google DeepMind, 2025):** Attaches provenance and capability metadata to data values and enforces policy at tool/sink boundaries, separating privileged control flow from untrusted external inputs.
3. **`statemap` Verified State Machines:** Models the 6-gate external-ticket lifecycle in [`external-lifecycle.sm`](./external-lifecycle.sm), verifies structural invariants (`statemap check`), and generates typed Go transition routers (`statemap gen --go`) with CI drift checks.
4. **Repo-Wide Go Fuzzing (`testing.F`):** Applies native Go fuzzing across parsers, store/index boundaries, HTTP handlers, GitHub sync parsing, human auth, and policy evaluation.

---

## 2. Host-Only Human Authentication

Jailed agents can reach the host hub over `host.containers.internal:8311`, and network routes over VPN/Headscale may be shared with agent traffic. Therefore, **no bearer token, proxy scope header (`X-Scope-Project`), or network identity header (`Tailscale-User-Login`) may ever authorize a human-gated action.**

1. **Host-only secret (`~/.config/flapboard/human.token`):** On startup, `flapboard serve` ensures a 32-byte cryptographically random secret exists at `<config-dir>/human.token` with mode `0600`. This file stays on the host and is never mounted into jails.
2. **One-time passwordless browser unlock (`flapboard auth browser`):**
   - `flapboard auth browser` reads `human.token` on the host, exchanges it with `POST /v1/auth/human-code` for a single-use, 2-minute login code, and prints/opens `http://<hub>/auth/human?code=...`.
   - `GET /auth/human?code=...` verifies and consumes the single-use code (constant-time comparison, 2-minute TTL, single-use map), sets an `HttpOnly; SameSite=Strict` cookie (`flapboard_human_session`, HMAC-SHA256 signed with `human.token`), and redirects (`303 See Other`) to `/outbox`.
3. **Never-expiring rolling cookie:** Browsers cap a single cookie `Max-Age` at 400 days (`34560000` seconds). Every authenticated browser response refreshes `Max-Age=34560000`, so the session never expires in normal use unless `human.token` is rotated or removed.
4. **Defense-in-depth & hard refusal:**
   - Every human-gated route (`/ui/outbox/*/approve`, `/ui/outbox/*/reject`, `/ui/github/enable`, `/v1/tickets/*/upstream`, `/ui/outbox/*/admit`, `/ui/outbox/*/approve-build`, `/ui/outbox/*/decline`, `/ui/outbox/*/policy-approve`) requires a valid `flapboard_human_session` cookie plus a same-origin check (`Sec-Fetch-Site` / `Origin` / `Referer` guard against CSRF).
   - Requests authenticated only with an agent bearer token, `X-Scope-Project`, or `Tailscale-User-Login` are unconditionally rejected with `403 Forbidden` (`code: "human_approval_required"`).

---

## 3. Data Provenance, Trust, and Sensitivity Layer

Aligned with Goldfish `SPEC.md` section 3.6 (`GOLDFISH-3`), Flapboard carries lightweight, non-cryptographic provenance metadata on tickets and comments as a defense-in-depth layer:

- **`provenance`** (string): origin identifier, e.g. `human`, `local:agent`, `github:issue`, `github:pr`, `github:comment`, `email:inbound`.
- **`trust`** (`trusted` | `peer` | `untrusted`):
  - `trusted`: direct human input on the host/UI.
  - `peer`: authenticated internal project/jail agent.
  - `untrusted`: external synced issues, PRs, or comments from third parties.
- **`sensitivity`** (`public` | `internal` | `private`): prevents accidentally leaking `internal` or `private` context onto `public` sinks.
- **`source_ref`** (string, optional): external key or upstream reference (e.g. `mschulkind-oss/flapboard#4`).

### Authorize actions, not awareness

**Revised direction, 2026-12-14.** The existing six gates below describe the compatibility baseline. These rules replace their earlier defaults for new work. Flapboard coordinates work and controls its own actions. It cannot prevent a participant from reading a public issue elsewhere or enforce repository permissions outside the hub.

- **Consideration:** by default, permitted readers can receive notifications, read, check for duplicates, investigate safely and record internal observations without human admission. Keep untrusted content labeled. A notification neither grants access nor instructs an agent to execute the content.
- **Bug:** an independently reproduced violation of established behavior permits a scoped fix and tests by default. Record the expected behavior and reproduction evidence. Neither an author's label nor an agent simply calling it a bug is sufficient. Unverified reports stay in investigation. If intended behavior is unclear, request judgment instead of treating new behavior as a repair.
- **Feature:** allow a short read-only assessment and recommendation. By default ask a human before drafting a design, adding roadmap work or changing a repository. Ask for the specific action: permission to explore is not permission to build. A proposal can be declined or deferred without suppressing the source.
- **Publication:** keep pushes, external replies, issue closure and deployment separate from permission to fix. Never infer permission to publish from a trust change or a human ticket marked complete.

These are editable recommendations. Authorized operators can adjust hub and project rules at any time, including by action, source, author and work kind. Re-evaluate at the action, preserve explicit restrictions, explain the matched rule and do not retroactively execute work. Keep existing explicit quarantine and `trusted_authors` policies working. Routine consideration must not generate a human approval request. A configured hold controls notification or review, not access to GitHub.

Provenance stays immutable. A person, an authorized agent or a named automatic rule can change trust on an individual ticket or comment. Persist the old and new levels, source reference, authenticated actor or rule identity, reason and time in canonical history, surviving reindex. Notify eligible subscribers without exposing restricted content. Considering, replying or fixing does not silently promote trust. A rule for a known dependency bot need not extend to other commenters.

The [implementation plan](ticket-dependency-graphs-plan.md) covers these changes alongside human participation. Existing approval queues must query eligible items before applying limits. A comment update must not be necessary to reveal an older request.

---

## 4. Verified 6-Gate External-Ticket Lifecycle (`statemap`)

[`external-lifecycle.sm`](./external-lifecycle.sm) models the 6 gates and compiles to `internal/lifecycle/` via `statemap gen --go`:

| Gate | Boundary | Default Policy |
|---|---|---|
| **1. Inbound Admit** | External source → agent context | `human` quarantine for unknown GitHub authors (`trusted_authors` auto-admit); `auto` for internal cross-project (configurable to `human`) |
| **2. Triage & Proposal** | Admitted ticket → classification & brief | `auto` (read-only + internal notes only) |
| **3. Build Authorization** | Triaged ticket → `tillr` build | `auto` for internal tickets & external `bug`s (configurable); `human` for external `feature`/`discussion`/`idea` |
| **4. Publish / Push** | Verified build → `origin/main` | `auto` push for authorized builds (configurable to `human` / PR-only) |
| **5. Outbound Reply** | Local thread → public GitHub comment | `human` (`--public` → `/outbox`) |
| **6. External State / Close** | Local status → closing GitHub issue | `human` (optional *"Also close GitHub issue"* checkbox in `/outbox`) |

**Key invariant:** A linked ticket that receives an implementation push transitions to `awaiting_outbox` (`human_wait`) rather than silently clearing into `cleared`, ensuring every fixed external ticket surfaces its next human action in `/outbox`.

---

## 5. Small, Auditable Policy Engine (`internal/policy`)

- **Pure evaluation:** `Evaluate(ctx, Request{Principal, Action, Resource}) -> Decision{Effect, MatchedRules, Origin, Rationale, Remedy}` where `Effect` is `allow | require_human | deny`.
- **Conflict resolution:** `deny` (`forbid`) > `require_human` > `allow`, default-deny when no rule permits.
- **Authoritative participants:** one authenticated participant concurrently represents the union of approved (project, role) pairs. A maintainer of A and reporter for B is not a maintainer of B. No per-request choice, first-project identity or implicit authority from Git, a directory or `X-Actor`. Missing permission on one pair does not veto another grant; explicit prohibitions and human-only requirements still apply. Preserve existing narrower token scopes. Evaluate disclosure independently in each direction. No launcher-specific identity protocol is assumed.
- **$N \times N$ routing & trust signals:** Supports per-project / hub rules over `(principal, target_project, kind, provenance, trust, github_author)`:
  - Cross-project filing defaults to `allow` internally and is configurable to `require_human` or `deny`.
  - GitHub `trusted_authors` list allows known maintainers/partners to bypass Gate 1 quarantine.
  - Enabling a new trust source (e.g. GitHub sync) presents explicit defaults (`auto_build_kinds: [bug]`, `require_human_approval: true`, `close_on_publish: ask`).
- **Goldfish-style policy queryability:**
  - `flapboard policy explain --action <act> [--ticket <id>] [--project <slug>] [--json]` reports the exact decision, matched rule, origin (`default`, `config.yaml`, `project.yaml`), rationale, and next valid action.
  - `flapboard policy rules [--json]` lists effective rules visible to the caller's principal (omitting security-sensitive rules about other principals).
- **Day 1 vs. Day 100 governance:** On Day 1, policy lives in declarative `config.yaml` / `project.yaml`, and agents may submit *policy change proposals* to `/outbox` for human cookie approval (never self-applying). On Day 100, `internal/policy` can swap or embed `cedar-go` behind the same `Evaluate` interface.

### Approved `(project, role)` bindings

These are designer decisions the owner may overturn (scheduled for implementation in [Task tg-2](ticket-dependency-graphs-plan.md#task-tg-2-preserve-independently-approved-project-and-role-pairs); not yet shipped on trunk).

- **Role vocabulary (`internal/model`):** Three canonical roles, validated fail-closed (`model.NormalizeBindingRole` rejects empty or unknown values with no silent fallback):
  - `viewer`: read-only observer on the bound project (`project:discover`, `ticket:read`, `doc:read`, `roadmap:read`).
  - `reporter`: all `viewer` actions on the bound project, plus filing tickets (`ticket:file`), commenting on tickets (`ticket:comment`), and proposing policy changes (`policy:propose`).
  - `maintainer`: all `reporter` actions on the bound project, plus mutating/moving tickets and project metadata (`ticket:update`, `ticket:move`), syncing roadmaps and docs (`roadmap:sync`, `doc:sync`), and running built-in maintenance/external gates (`gate:triage`, `gate:publish`, plus normal trust/kind/approval evaluation for `gate:admit`, `gate:build`, `gate:reply`, `gate:close_external`, and `gate:pr_*`).
  - No role grants human-only authority (`policy:approve`, `github:enable`, `github:upstream`, or `require_human` gates); all token-backed principals keep `IsHuman: false`. No role grants `bridge:sync` (reserved for hub and `kind: bridge` principals).
  - Adding canonical action `ticket:comment` (`ActionTicketComment`, normalizing `"comment"` and `"ticket:comment"`) lets `reporter` participate in ticket threads without receiving `ticket:update`; legacy non-binding authenticated principals continue to receive `EffectAllow` for `ticket:comment` by default.
- **Config key, YAML shape, and approval/recording (`internal/config`):**
  - Approved bindings live declaratively on `tokens:` entries in host-only `config.yaml` (`0600`) via an additive `bindings:` list of `{project, role}` pairs (`model.ProjectBinding`), e.g.:
    ```yaml
    tokens:
      - name: worker-multi
        file: /path/to/worker.token
        # Post-bridge only: requires a tg-2+ daemon (see Two-phase rollout rule below).
        bindings:
          - project: alpha
            role: maintainer
          - project: beta
            role: reporter
    ```
  - **Approval and recording:** On Day 1, bindings are approved either by direct host-operator edits to `config.yaml` or by an agent submitting a `PolicyProposal` to `/outbox` for host human cookie approval (never self-applying). No new launcher wire contract, approval database table, or implicit inference from Git, working directories, or `X-Actor` is introduced.
  - **Validation, ordering, and legacy scope compatibility:** `Config.ValidateTokens()` requires a non-empty token `name` when `bindings:` is set, validates every binding's `project` against `Config.ValidateProject` and `role` against `model.NormalizeBindingRole`, deduplicates identical pairs, and sorts canonically by `(project ASC, role ASC)`. Legacy `project`/`projects` tokens without `bindings:` remain unchanged. If a `TokenEntry` sets both legacy `project`/`projects` and `bindings:`, the `tg-2` daemon treats the legacy list strictly as a narrowing project cap on `bindings:` (retaining only bindings whose `project` is in the legacy list, and failing `ValidateTokens()` if the intersection is empty) so adding `bindings:` to an existing scoped token never widens its project scope in a `tg-2`+ daemon.
  - **Two-phase rollout and rollback safety:** Pre-`tg-2` daemons decode `config.yaml` via `yaml.Unmarshal` without rejecting unknown fields and silently ignore `tokens[].bindings`. Under a pre-`tg-2` daemon, a `bindings:`-only entry would decode as unscoped (`Scoped() == false`, widening project authority), and a combined `project`/`projects` + `bindings:` entry would ignore `viewer`/`reporter` role restrictions (widening action authority). Therefore:
    1. **Bridge release:** Deploy the `tg-2`+ daemon first while keeping `config.yaml` free of `bindings:` entries (legacy `project`/`projects` only), so rollback to pre-`tg-2` preserves identical project and action authority.
    2. **Post-bridge activation:** Add `bindings:` entries to `config.yaml` only after rollback to pre-`tg-2` is retired; if an emergency rollback to a pre-`tg-2` daemon is ever required, remove or revoke **every** token entry containing `bindings:` (both `bindings:`-only and combined entries) before starting the older daemon.
- **Per-pair evaluation, combination, and disclosure (`internal/policy`):**
  - When a principal carries `Bindings`, `Engine.Evaluate` canonicalizes the bindings, narrows them by `ScopeProject` if a trusted `X-Scope-Project` is set, and evaluates each `(project, role)` pair independently against `(Action, Resource)`:
    1. **Explicit rules (`config.yaml` and target `project.yaml`):** Evaluate `PolicyRule`s and `FilingRule`s (for `ticket:file`) against the participant and each active pair. Extend principal selectors additively with `binding:<project>:<role>` (matches only when `b.Project == <project>`, `b.Role == <role>`, **and** `res.Project == b.Project`) and `role:<role>` (matches only when `b.Role == <role>` **and** `res.Project == b.Project`), ensuring neither selector can ever apply one project's role to a different target project.
    2. **Built-in per-pair grants:** A pair `(b.Project, b.Role)` grants its role actions only when `res.Project == b.Project`. A pair whose project differs or whose role omits the action contributes **no grant and no veto** (missing permission on one pair never overrides a grant from another pair). For cross-project `project:discover | ticket:read | doc:read | roadmap:read` on an unbound target (`res.Project != b.Project`), a pair contributes a same-compartment read grant only when `e.projectBoundary(b.Project) == targetBound` and `res.Visibility` is `peers` or `public` (never `private`), evaluated independently in each direction.
    3. **Precedence and fail-closed checks:** Apply strict precedence across the combined results: (a) explicit `deny`/`forbid` rules (and built-in gate denials such as `close_on_publish: never`) always win; (b) for read/discover actions on a `private` (or omitted-visibility) target that no active binding directly binds, fail closed (`default:visibility-private`) even if a compartment allow rule matched; (c) explicit or built-in `require_human` wins over `allow` (and stays `Allowed: false` for non-human tokens); (d) any explicit `allow` or per-pair grant yields `EffectAllow`; (e) otherwise return default-deny (`Origin: "default"`) clearly distinguishing a missing grant from an explicit policy prohibition.
- **Participant identity, audit, and explanation (`internal/policy`, `internal/server`, `internal/cli`):**
  - Tokens with `bindings:` derive a stable, order-independent participant identity from `TokenEntry.Name` (`PrincipalKind = "participant"`, `ID = "participant:<name>"`, unless `kind` is explicitly `jail`, `poller`, or `bridge`, which retain `jail:<jail>`, `poller:<name>`, `bridge:<name>`). First-project identity (`project:<bound[0]>`) is never used for bindings tokens.
  - `Decision` records additive `Participant` (`principal.ID`) and `RelevantBinding` (`*model.ProjectBinding` when a binding granted or matched the winning rule); `RuleMatch` records additive `Binding` (`"<project>:<role>"`).
  - HTTP write routes evaluate the corresponding policy action alongside existing token scope checks, record authoritative `participant` and `binding` in structured audit logs (separate from informational `X-Actor`), and never allow `X-Actor` to choose or widen a binding. `GET /v1/policy/explain`, `GET /v1/policy/rules`, and `flapboard policy explain|rules` expose the participant ID, canonical bindings, and relevant binding.

---

## 6. Repo-Wide Fuzzing (`testing.F`)

Every security-critical and parser-heavy package gets native Go fuzz targets (`Fuzz*`) run in CI smoke mode and on demand via `just fuzz`:

- `internal/policy`: invariant fuzzing (`forbid` always wins; no non-human principal ever satisfies `human_approval_required`; deterministic evaluation).
- `internal/model`: ID/slug/topic/frontmatter parsing fuzzing.
- `internal/store`: Markdown + YAML frontmatter round-trip fuzzing.
- `internal/index`: FTS5 query formatting and `ListFilter` fuzzing.
- `internal/server`: HTTP cookie/CSRF/human-auth/API input fuzzing.
- `internal/sync/github`: issue/PR/comment payload and key parsing fuzzing.

---

## 7. Decision Ledger

| ID | Decision | Settled |
|---|---|---|
| D-PE1 | Host-only `human.token` (`0600`) + `flapboard auth browser` 2m single-use code + rolling 400-day `HttpOnly; SameSite=Strict` cookie; never trust agent tokens or `Tailscale-User-Login` for human gates. | 2026-12-11 |
| D-PE2 | Model the 6-gate external lifecycle in `docs/design/external-lifecycle.sm`, generate `internal/lifecycle/` via `statemap gen --go`, and enforce CI drift checks. | 2026-12-11 |
| D-PE3 | Carry lightweight `provenance`, `trust`, `sensitivity`, and `source_ref` metadata aligned with Goldfish `pkg/provenance`; quarantine `untrusted` external inbound items from agent `watch`/`attention` until Gate 1 admits them. | 2026-12-11 |
| D-PE4 | [Configurable action defaults](#authorize-actions-not-awareness) supersede the blanket inbound gate in D-PE3. Independently verified repairs and discretionary feature requests require different decisions. | 2026-12-14 |
| D-PE5 | Pure default-deny `internal/policy` core (`forbid > require_human > allow`) with authoritative principals, $N \times N$ filing rules, `flapboard policy explain` / `rules` introspection, and `/outbox` policy proposals. | 2026-12-11 |
| D-PE6 | Repo-wide Go `testing.F` fuzzing targets across `policy`, `model`, `store`, `index`, `server`, and `sync/github` + `just fuzz`. | 2026-12-11 |
| D-PE7 | Designer decision, owner may overturn: represent approved `(project, role)` bindings as an additive `bindings:` list (`{project, role}`) on `config.yaml` `tokens:` entries (two-phase rollout: deploy `tg-2`+ daemon before enabling `bindings:`, and strip all `bindings:` entries before any rollback to pre-`tg-2`) with canonical roles `viewer`, `reporter`, `maintainer`, additive `ticket:comment` action, stable `participant:<name>` identity (never first-project or `X-Actor`), target-scoped `binding:<project>:<role>` and `role:<role>` selectors, independent per-pair evaluation (`deny > private-disclosure-fail-closed > require_human > allow > missing-grant`), and `Participant`/`RelevantBinding` in explain and audit outputs. | 2026-12-18 |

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

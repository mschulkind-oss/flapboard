---
status: draft
stage: DESIGN
next: "Rule OQ-PX1 and OQ-PX2. The pack test change and the proxy principal both wait on them."
design-audit:
  content-sha256: "36de789114a8853b23c8ac4013b7ec8342f8c81daffb13e8205c205617d710e4"
  open-oqs:
    - OQ-PX1
    - OQ-PX2
---

# Per-token trusted proxy scope for a single host proxy token

**Status:** 2026-12-18. Nothing built. Evidence verified at `ea896b7`.

> **In short.** An operator request asks for one host-held bearer token that the `yolo-jail` proxy uses for every workspace. The proxy would inject `X-Scope-Project` and `X-Actor` from the workspace name. The hub would trust those headers for that token only, and derive the policy principal `project:<slug>` from them. Two parts of that request collide with recorded decisions, so they need the owner's ruling before anything is built.

**Why it matters.** The [per-project auth migration](../reference/per-project-auth-migration.md#6-open-decisions-for-the-owner) (open decision 4) has no way to give each `yolo-jail` workspace its own token. The pack's loophole has one user-scope `token_file`. Without per-workspace identity, every jailed agent reaches the hub as `hub:default`.

**The shape.** Add `kind: proxy` to `config.yaml` `tokens:` entries. A request on a proxy token must carry a valid `X-Scope-Project`. That header sets the principal and the scope for the request, and the request fails closed without it. Other tokens keep today's behavior. The pack's `loopholes/flapboard/loophole.toml` gains `[http_proxy.inject_headers]`.

**Cost.** One token kind in `internal/config` and `internal/policy`, one scope branch in `internal/server`, one manifest table, tests, and a section in the migration reference. It also changes the pack test's recorded "unrestricted" rule, depending on [OQ-PX1](#OQ-PX1).

**Start at [§2](#2-where-the-request-collides-with-recorded-decisions)**: the two collisions that block the build.

**Needs your ruling:** [OQ-PX1](#OQ-PX1), [OQ-PX2](#OQ-PX2).

**Reads with:** [`founding.md`](./founding.md) (trusted-proxy seam under `--trust-actor-header`), [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md) (human-gated actions and `D-PE7` bindings), [`policy-bindings.md`](../reference/policy-bindings.md) (binding identity), [`per-project-auth-migration.md`](../reference/per-project-auth-migration.md) (per-project token rollout).

---

## 1. What exists today

Each fact below was read at `ea896b7`.

- **Trusted headers are global.** `flapboard serve --trust-actor-header` (`internal/cli/cli.go`) trusts `X-Actor` and `X-Scope-Project` for every request. `validateTrustActorBindAddrs` refuses any non-loopback bind address when the flag is set. In `internal/server/server.go`, `Server.scopeProject` and the token scope check read `X-Scope-Project` only when `s.opts.TrustActorHeader` is true. [`founding.md` §5](./founding.md#5-the-design) describes this seam: a loopback-bound hub behind a gateway, with `404` on cross-project access when the header is present.
- **Token kinds.** `config.TokenEntry` (`internal/config/config.go`) has a free-form `Kind` string. `policy.principalFromToken` (`internal/policy/policy.go`) maps `poller` and `bridge` to their own principal kinds, and `jail` is mapped there too. No other value has meaning. Config load does not validate the token `kind` value, so an older daemon accepts `kind: proxy` and ignores it.
- **Scoped tokens.** A token with `project` or `projects` is confined to those projects (`403 project_out_of_scope` on a filter outside them). `allow_cross_project_file: true` lets such a token file new tickets into other projects, sidings, or `inbox`, while every other route stays bound.
- **The loophole manifest.** `loopholes/flapboard/loophole.toml` defines `[http_proxy]` with `listen = "127.0.0.1:8311"`, `caller_token = true`, and `[http_proxy.client_env]`. It has no injected headers.
- **The pack test forbids injected scope.** `TestFlapboardLoopholeTOML` in `pack_test.go` fails when the manifest contains `x-scope-project` anywhere (lines 76–78, "must NOT inject X-Scope-Project"). It also fails when `[http_proxy]` defines `headers` or `inject_headers` keys, with the message "cross-workspace ticketing must stay unrestricted" (lines 136–141). Commit `2bed8c7` (2026-12-10) added this test along with the manifest.
- **Human gates.** [`policy-and-external-lifecycle.md` §2](./policy-and-external-lifecycle.md#2-host-only-human-authentication) states that no bearer token or `X-Scope-Project` may ever authorize a human-gated action. Those routes return `403 human_approval_required`.
- **Binding identity.** [`policy-bindings.md`](../reference/policy-bindings.md#configuration) states that bindings are approved by a host operator editing `config.yaml` or by an approved policy proposal. It also says "Nothing is inferred from Git, working directories, or `X-Actor`." This comes from designer decision `D-PE7`, which the owner may overturn.

## 2. Where the request collides with recorded decisions

### 2.1 Cross-workspace ticketing

The request asks the proxy to inject `X-Scope-Project = "{workspace_name}"` for every jail. It also asks the hub to isolate cross-project reads and writes (`404`) for that token. Together these confine each jailed agent to its own project. That agent could not search another project's board before filing, file a ticket against an upstream tool, or watch that ticket being fixed. Those steps are the [charter's cross-project feedback cycle](../charter.md#the-cross-project-feedback-cycle).

The pack test records the opposite rule ("cross-workspace ticketing must stay unrestricted") and forbids exactly the manifest text the request asks for. The request also says to keep `pack_test.go` passing. Both cannot hold. Changing the test changes a recorded decision, so it waits on [OQ-PX1](#OQ-PX1).

### 2.2 Authority from a launcher-supplied name

The request derives the authoritative principal `project:<slug>` from `X-Scope-Project`, with no static list of slugs in `config.yaml`. The proxy fills that header from the launcher's workspace name. `D-PE7` says bindings come only from operator config or approved proposals, and are never inferred from working directories or `X-Actor`. Whether a host-proxy-asserted workspace name is an acceptable source of project authority is a policy call. It waits on [OQ-PX2](#OQ-PX2).

### 2.3 What the recorded decisions already settle

These parts of the request need no ruling:

- **Human gates stay closed.** A proxy principal has `IsHuman: false`. The proxy path adds no branch that reaches a human-gated route, so those routes keep returning `403 human_approval_required`. This follows from the [human authentication rule](./policy-and-external-lifecycle.md#2-host-only-human-authentication).
- **Non-proxy tokens are unchanged.** Without the global flag, they never read `X-Scope-Project` or `X-Actor` as trusted. The request asks for this too.
- **Additive across versions.** The repository's operating principle in `AGENTS.md` requires additive, skew-safe changes. [§3](#3-designer-decisions-for-the-build) applies it.

## 3. Designer decisions for the build

These are designer decisions, or decisions taken from the operator request. The owner may overturn any of them. They hold whichever way the open questions are answered.

- **PX-D1. Spelling.** `kind: proxy` is the only switch. `trust_scope_header` is not added. `kind` already selects how `principalFromToken` derives a principal, and the request's "and/or" allows either spelling. One switch avoids two ways to say the same thing.
- **PX-D2. Fail closed on a missing scope.** On a `kind: proxy` token, a request with a missing, empty, or invalid-slug `X-Scope-Project` is refused with `403`. It gets no principal and no fallback scope. `GET /v1/health` stays unauthenticated as it is today. The build picks the error code and its hint following the [error ladder](../reference/happy-path-onboarding-and-goldfish/error-ladder-and-doctor.md).
- **PX-D3. Actor binding.** On a proxy token, an omitted `X-Actor` becomes `project:<scope>/agent`. A sent `X-Actor` is accepted only when it canonicalizes to `project:<scope>`. Anything else gets `403 project_out_of_scope`. This mirrors today's single-project scoped token.
- **PX-D4. Optional cap.** A proxy entry may also set `project` or `projects`. The header must then name one of them, or the request gets `403`. Combining `kind: proxy` with `jail` or `bindings` fails config load, because each selects a different principal.
- **PX-D5. No loopback rule for proxy tokens.** The global flag requires loopback because any client on the bind address could send the headers. A proxy token's trust comes from the token secret, which only the host proxy holds through the grant's host-side `token_file`. The token must never be mounted into a jail, the same rule as `human.token`.
- **PX-D6. Rollout and rollback order.** An older daemon accepts `kind: proxy`, ignores it, and treats the token as an unscoped `hub:<name>` token. That would give every jail full hub access. So: deploy the daemon first, then add the proxy entry, then point the grant's `token_file` at it. Before downgrading the daemon, remove the proxy entry. The migration reference must state both orders.
- **PX-D7. Manifest.** `[http_proxy.inject_headers]` sets `X-Scope-Project = "{workspace_name}"` and `X-Actor = "project:{workspace_name}/agent"`, as requested. The tree cannot show whether the launcher supports `inject_headers` or the `{workspace_name}` placeholder (`YOLO-JAIL-119`). The build checks this with `yolo pack lint .` on the proposed pack revision. If the lint refuses either one, the manifest part stops there. The injected headers do nothing on a hub that does not trust them.

### 3.1 Separable pieces

The request names pieces that could each ship alone. The server's proxy kind is inert until an operator adds a `kind: proxy` entry. The manifest change is inert on a hub that does not trust the headers. The migration section documents both. After the rulings, the build plan may land them in that order.

### 3.2 Reference to check

The request cites `FLAPBOARD-29`. In [`docs/roadmap.md`](../roadmap.md#outstanding-ticket-follow-through), `FLAPBOARD-29` has the slug `adopt-from-inbox-substring-match`, an unrelated subject. This document cites the request's words and does not rely on that ticket.

## 4. Verification expectations

After the rulings, the build adds tests in the same commit as each behavior:

- A proxy token with a valid `X-Scope-Project` and `X-Actor` resolves to `project:<slug>`, as shown by `flapboard policy rules`. Cross-project access then behaves as [OQ-PX1](#OQ-PX1) rules.
- A proxy token with a missing or empty `X-Scope-Project` is refused (PX-D2).
- A regular token without `--trust-actor-header` cannot change its principal or scope with `X-Scope-Project` or `X-Actor`.
- A proxy token cannot reach a human-gated route.
- `TestFlapboardLoopholeTOML` asserts the injected headers. Its "unrestricted" assertions change only as [OQ-PX1](#OQ-PX1) rules.
- `uvx vantage-check` passes on each changed Markdown file.

## 5. Open questions

1. 💬 **OQ-PX1: Should a jailed agent behind the shared proxy token be confined to its own project?**<a id="OQ-PX1"></a>

   Sam runs forty `yolo-jail` workspaces against one host hub. The proxy stamps each request with that workspace's project name. An agent in `beacon-cli` hits a missing flag in `orbit-ui` and runs `flapboard search` and then `flapboard file --project orbit-ui`. Today, on the shared `hub:default` token, both work. The pack test says this must stay so ("cross-workspace ticketing must stay unrestricted"). The request asks for `404` on every cross-project read and write. The hub cannot do both.

   - **A — Confine reads, allow filing across projects.** The agent reads, searches, and watches only `beacon-cli`. Filing into `orbit-ui`, a siding, or `inbox` works, as with `allow_cross_project_file` today. The agent cannot search `orbit-ui` for duplicates first, and cannot follow its upstream ticket after filing. The pack test's "unrestricted" assertion is rewritten to say filing stays open.
   - **B — Confine everything, as the request says.** `search` and `file` against `orbit-ui` both return `404`, so cross-project reports go through `inbox` or a human. The pack test's "unrestricted" assertion is removed.
   - **C — Identity only, no confinement.** The agent becomes `project:beacon-cli` for attribution and policy, but reads and filing stay open to every project, subject only to the policy engine's visibility rules. The pack test keeps its "unrestricted" intent, and only its ban on the header text changes. This drops the request's `404` isolation.

   <!-- vantage: question id=OQ-PX1 leaning="A (Confine reads, allow filing across projects) — it keeps the charter's report-the-friction step and reuses the existing per-project token behavior; the leaning is weak because searching before filing is lost." -->

   _Leaning:_ A (Confine reads, allow filing across projects) — it keeps the charter's report-the-friction step and reuses the existing per-project token behavior; the leaning is weak because searching before filing is lost.

   **Answer:**
   > **C — Identity only, no transport confinement** (owner ruling, 2026-12-18). The `kind: proxy` token grants the host proxy (`yolo-jail`) permission to assert **caller identity** (`project:<slug>` principal + `project:<slug>/agent` actor), not hard transport confinement. All authorization and visibility boundaries belong in Flapboard's policy engine (`visibility`, `policy.rules`, `bindings`, audience views), so enabling the proxy token preserves default cross-workspace ticketing and lets permissions layer in cleanly. Use **`X-Caller-Project`** (not `X-Scope-Project`, which stays reserved for `--trust-actor-header` hard tenant confinement) as the identity header on `kind: proxy` tokens and in `loopholes/flapboard/loophole.toml`. Keep `pack_test.go`'s "cross-workspace ticketing must stay unrestricted" intent, updating only its ban on `inject_headers` to assert `X-Caller-Project` and `X-Actor`.

2. 💬 **OQ-PX2: May the workspace name the proxy injects grant that project's authority without the operator listing the project?**<a id="OQ-PX2"></a>

   Sam adds one `kind: proxy` token to `config.yaml` and lists no projects. A new workspace named `orbit-ui` starts, and the proxy sends `X-Scope-Project: orbit-ui`. Under the request, that agent is now `project:orbit-ui` with whatever that project's principal may do. Policy bindings today say authority is never inferred from working directories or `X-Actor`, only from operator config or an approved proposal. A launcher-supplied workspace name sits between those two.

   - **A — Any valid slug.** Any workspace name that is a valid slug becomes that project's principal, as the request says. If `allow_projects` is set, the slug must be in it. Sam lists nothing, and a mistyped or new workspace name gets its own principal.
   - **B — Only adopted projects.** The slug must also be an adopted project. A workspace whose project is not adopted yet is refused with `403` until someone runs `flapboard adopt`.
   - **C — Operator-listed projects only.** The proxy entry must list its projects in `projects:` or `bindings:`. Sam keeps a forty-slug list, which the request wanted to avoid.

   <!-- vantage: question id=OQ-PX2 leaning="B (Only adopted projects) — adoption is already the explicit operator step that creates a project, so it approves the slug without a second list." -->

   _Leaning:_ B (Only adopted projects) — adoption is already the explicit operator step that creates a project, so it approves the slug without a second list.

   **Answer:**
   > **A — Any valid slug** (owner ruling, 2026-12-18). The `kind: proxy` token is the operator's explicit trust grant to the host proxy (`yolo-jail`) to assert any valid workspace slug (subject to an optional `project`/`projects` cap on the token entry if an operator wants to narrow a specific proxy). Allowing any valid slug keeps day-1 onboarding working (`flapboard adopt`, filing to `inbox`/sidings from unadopted workspaces), while the policy engine still governs what that principal may read or mutate.

## 6. Decision ledger

| ID | Decision | Date | Settled in |
| :--- | :--- | :--- | :--- |
| PX-D1 | *Designer decision, from operator request (owner may overturn):* `kind: proxy` is the only switch; `trust_scope_header` is not added. | 2026-12-18 | [§3](#3-designer-decisions-for-the-build) |
| PX-D2 | *Owner overturned (2026-12-18):* a `kind: proxy` token reads **`X-Caller-Project`** (not `X-Scope-Project`, which remains reserved for `--trust-actor-header` hard confinement) and refuses a missing, empty, or invalid-slug `X-Caller-Project` with `403` and no fallback. | 2026-12-18 | [§3](#3-designer-decisions-for-the-build), [OQ-PX1](#OQ-PX1) |
| PX-D3 | *Owner clarified (2026-12-18):* proxy `X-Actor` defaults to `project:<caller-project>/agent` and must canonicalize to the asserted `X-Caller-Project`; identity-only (no hardcoded transport confinement — policy engine governs reads/writes). | 2026-12-18 | [§3](#3-designer-decisions-for-the-build), [OQ-PX1](#OQ-PX1) |
| PX-D4 | *Designer decision (owner may overturn):* optional `project`/`projects` cap on a proxy entry; `kind: proxy` with `jail` or `bindings` fails config load. | 2026-12-18 | [§3](#3-designer-decisions-for-the-build) |
| PX-D5 | *Designer decision (owner may overturn):* no loopback bind requirement for proxy tokens; the token file stays host-only. | 2026-12-18 | [§3](#3-designer-decisions-for-the-build) |
| PX-D6 | *Designer decision (owner may overturn):* daemon before config on rollout; remove the proxy entry before a daemon downgrade. | 2026-12-18 | [§3](#3-designer-decisions-for-the-build) |
| PX-D7 | *Owner overturned (2026-12-18):* `[http_proxy.inject_headers]` in `loopholes/flapboard/loophole.toml` sets `X-Caller-Project = "{workspace_name}"` and `X-Actor = "project:{workspace_name}/agent"` (using `X-Caller-Project` instead of `X-Scope-Project` to match identity-only semantics). | 2026-12-18 | [§3](#3-designer-decisions-for-the-build), [OQ-PX1](#OQ-PX1) |
| PX-D8 | *Owner ruling (2026-12-18, OQ-PX1=C, OQ-PX2=A):* `kind: proxy` asserts caller identity (`project:<slug>`) for any valid slug without transport-level confinement; authorization is layered cleanly through Flapboard's policy engine. | 2026-12-18 | [OQ-PX1](#OQ-PX1), [OQ-PX2](#OQ-PX2) |

---
status: accepted
stage: DECIDED
next: "Build kind: proxy tokens that take caller identity from X-Caller-Project, the loophole's injected headers, the pack test change, and the migration section."
---

# Per-token proxy identity for a single host proxy token

**Status:** 2026-12-18. Decided, nothing built. Evidence verified at `ea896b7`.

> **In short.** One host-held bearer token, marked `kind: proxy` in `config.yaml`, lets the `yolo-jail` proxy tell the hub which workspace a request comes from. The proxy injects `X-Caller-Project` and `X-Actor` from the workspace name. The hub turns that into the policy principal `project:<slug>`. It does not confine the request: a jailed agent keeps the cross-workspace reach it has today, and the policy engine is where any narrowing happens.

**Why it matters.** The [per-project auth migration](../reference/per-project-auth-migration.md#6-open-decisions-for-the-owner) (open decision 4) has no way to give each `yolo-jail` workspace its own identity. The pack's loophole has one user-scope `token_file`, so every jailed agent reaches the hub as `hub:default`. Policy rules cannot tell one workspace from another.

**The shape.** Add `kind: proxy` to `config.yaml` `tokens:` entries. A request on a proxy token must carry a valid `X-Caller-Project`, which sets the principal. Without it, the request is refused. `X-Scope-Project` keeps its existing meaning: hard confinement, read only under `flapboard serve --trust-actor-header`. Other tokens keep today's behavior. The pack's `loopholes/flapboard/loophole.toml` gains `[http_proxy.inject_headers]`.

**Cost.** One token kind in `internal/config` and `internal/policy`, one identity branch in `internal/server`, one manifest table, a changed assertion in `pack_test.go`, tests, and a section in the migration reference.

**Start at [§3](#3-the-design)** for what the build does.

**Settled by owner rulings:** [OQ-PX1](#OQ-PX1), [OQ-PX2](#OQ-PX2).

**Reads with:** [`founding.md`](./founding.md) (trusted-proxy seam under `--trust-actor-header`), [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md) (human-gated actions and `D-PE7` bindings), [`policy-bindings.md`](../reference/policy-bindings.md) (binding identity), [`per-project-auth-migration.md`](../reference/per-project-auth-migration.md) (per-project token rollout).

---

## 1. What exists today

Each fact below was read at `ea896b7`.

- **Trusted headers are global.** `flapboard serve --trust-actor-header` (`internal/cli/cli.go`) trusts `X-Actor` and `X-Scope-Project` for every request. `validateTrustActorBindAddrs` refuses any non-loopback bind address when the flag is set. In `internal/server/server.go`, `Server.scopeProject` and `Server.enforceTokenScope` read `X-Scope-Project` only when `s.opts.TrustActorHeader` is true. [`founding.md` §5](./founding.md#5-the-design) describes this seam: a loopback-bound hub behind a gateway, with `404` on cross-project access when the header is present.
- **Token kinds.** `config.TokenEntry` (`internal/config/config.go`) has a free-form `Kind` string. `policy.principalFromToken` (`internal/policy/policy.go`) maps `poller`, `bridge` and `jail` to their own principal kinds. No other value has meaning. Config load does not validate the `kind` value, so an older daemon accepts `kind: proxy` and ignores it.
- **Scoped tokens.** `requireAuth` runs `enforceTokenScope` only for a token with `project`, `projects`, or `bindings`. Its bound list is `project` and `projects` plus the project of each binding. The middleware refuses a `project` or `for` query filter outside the bound list, and under `--trust-actor-header` a trusted `X-Scope-Project` outside it (`403 project_out_of_scope`). It also checks `X-Actor`:
  - On a token with `bindings`, an `X-Actor` naming the token's own `participant:<name>`, or its own `jail:<jail>`, is accepted as informational. An omitted `X-Actor` becomes `participant:<name>`, even when only one project is bound. Any other value must name a bound project.
  - On other bound tokens, `X-Actor` must name a bound project. An omitted `X-Actor` becomes `project:<bound>/agent` only when exactly one project is bound.

  The effective scope is the trusted `X-Scope-Project` when `--trust-actor-header` is set and that header names a bound project. Otherwise it falls back to the single bound project when exactly one is bound.

  The middleware does not inspect write targets or addressed items; route handlers do. `enforceCreateScope` refuses a filing target outside the bound list with `403` unless `allow_cross_project_file: true` is set. `checkTicketInScope` hands an effective single-project scope to the handler without looking the ticket up, so a scoped lookup of another project's ticket can return `404`. Only without an effective scope does it look the ticket up and refuse one outside the bound list with `403`.

  `principalFromToken` checks explicit identities first: `kind: poller` or `kind: bridge`, then a `jail` field or `kind: jail`, then `bindings` (a `participant:<name>` principal). Only a token with none of these becomes a `project:` principal from its bound list. That principal is the trusted `X-Scope-Project` when `--trust-actor-header` is set and the header names a bound project; `principalFromRequest` (`internal/server/policy_api.go`) passes the header only under that flag. Otherwise the principal falls back to the first bound project. The fallback names the principal only and does not narrow the transport scope.
- **`X-Actor` is write attribution.** `Server.requireActor` takes `X-Actor` as the recorded actor on write routes for every token, with no `TrustActorHeader` check, and returns `400 missing_actor` when it is absent. This is the standalone rule in [`founding.md` §5](./founding.md#5-the-design). It never builds a policy principal. The CLI sends `X-Actor` from `--as` or `FLAPBOARD_ACTOR`.
- **Default reach.** An unscoped token is `hub:<name>`. `isHubLevelPrincipal` gives it default read and discover on every project, and `IsOwnerPrincipal` treats it as owner of every project. A `project` principal with bound projects sees only those (`projectVisibleToPrincipal`).
- **The loophole manifest.** `loopholes/flapboard/loophole.toml` defines `[http_proxy]` with `listen = "127.0.0.1:8311"`, `caller_token = true`, and `[http_proxy.client_env]`. It injects no headers.
- **The pack test.** `TestFlapboardLoopholeTOML` in `pack_test.go` fails when the manifest contains `x-scope-project` anywhere (lines 76–78). It also fails when the `[http_proxy]` table itself has a `headers` or `inject_headers` key, with the message "cross-workspace ticketing must stay unrestricted" (lines 136–141). The test's `parseTOML` stores a subtable such as `[http_proxy.inject_headers]` separately, under `doc.tables["http_proxy.inject_headers"]`, the same way it stores `[http_proxy.client_env]`. So those two key checks do not see the requested subtable. Only the `x-scope-project` text ban catches the header the request named.
- **Human gates.** [`policy-and-external-lifecycle.md` §2](./policy-and-external-lifecycle.md#2-host-only-human-authentication) states that no bearer token or proxy header may ever authorize a human-gated action. Those routes return `403 human_approval_required`.

## 2. Owner rulings

The first draft asked two questions. The owner answered both on 2026-12-18. Their words are quoted verbatim.

### <a id="OQ-PX1"></a>[OQ-PX1](#OQ-PX1): Should a jailed agent behind the shared proxy token be confined to its own project?

> **C — Identity only, no transport confinement** (owner ruling, 2026-12-18). The `kind: proxy` token grants the host proxy (`yolo-jail`) permission to assert **caller identity** (`project:<slug>` principal + `project:<slug>/agent` actor), not hard transport confinement. All authorization and visibility boundaries belong in Flapboard's policy engine (`visibility`, `policy.rules`, `bindings`, audience views), so enabling the proxy token preserves default cross-workspace ticketing and lets permissions layer in cleanly. Use **`X-Caller-Project`** (not `X-Scope-Project`, which stays reserved for `--trust-actor-header` hard tenant confinement) as the identity header on `kind: proxy` tokens and in `loopholes/flapboard/loophole.toml`. Keep `pack_test.go`'s "cross-workspace ticketing must stay unrestricted" intent, updating only its ban on `inject_headers` to assert `X-Caller-Project` and `X-Actor`.

The other options were confining reads while allowing cross-project filing (A), and confining everything as the request asked (B).

### <a id="OQ-PX2"></a>[OQ-PX2](#OQ-PX2): May the workspace name the proxy injects grant that project's authority without the operator listing the project?

> **A — Any valid slug** (owner ruling, 2026-12-18). The `kind: proxy` token is the operator's explicit trust grant to the host proxy (`yolo-jail`) to assert any valid workspace slug (subject to an optional `project`/`projects` cap on the token entry if an operator wants to narrow a specific proxy). Allowing any valid slug keeps day-1 onboarding working (`flapboard adopt`, filing to `inbox`/sidings from unadopted workspaces), while the policy engine still governs what that principal may read or mutate.

The other options were adopted projects only (B) and operator-listed projects only (C).

## 3. The design

Everything in this section is a designer decision, or is taken from the operator request, unless it cites an owner ruling. The owner may overturn any designer decision.

### 3.1 Token and identity

- **PX-D1. One switch.** `kind: proxy` is the only switch. `trust_scope_header` is not added. `kind` already selects how `principalFromToken` derives a principal, and the request allowed either spelling. With the identity header renamed by [OQ-PX1](#OQ-PX1), the name `trust_scope_header` would also mislead.
- **PX-D2. The identity header is required.** On a `kind: proxy` token, `X-Caller-Project` must be present and must be a valid project slug ([OQ-PX1](#OQ-PX1)). Missing, empty, or invalid gets `403` with no principal and no fallback identity. The request asked for this fail-closed behavior. The build picks the error code and hint following the [error ladder](../reference/happy-path-onboarding-and-goldfish/error-ladder-and-doctor.md). `GET /v1/health` stays unauthenticated.
- **PX-D3. The actor follows the identity.** On a proxy token, an omitted `X-Actor` becomes `project:<caller>/agent`. A sent `X-Actor` is accepted only when it canonicalizes to `project:<caller>`. Anything else gets `403`. This mirrors today's single-project scoped token, and matches the actor named in [OQ-PX1](#OQ-PX1).
- **PX-D4. Any valid slug, with an optional cap.** Any valid slug is accepted, adopted or not ([OQ-PX2](#OQ-PX2)). If the proxy entry sets `project` or `projects`, `X-Caller-Project` must name one of them, or the request gets `403`. On a proxy entry, the cap limits which identities the proxy may assert. It does not confine the request's reach. `kind: proxy` combined with `jail`, `bindings`, or `allow_cross_project_file` fails config load, because each of those selects a different principal or scope. Failing load avoids a silent fallback.
- **PX-D5. No loopback rule.** The global flag requires loopback because any client on the bind address could send the headers. A proxy token's trust comes from the token secret, which only the host proxy holds through the grant's host-side `token_file`. The token must never be mounted into a jail, the same rule as `human.token`.

### 3.2 Reach and policy

- **PX-D6. No confinement by default.** A proxy principal has ID `project:<caller>`, kind `project`, no bound projects, and no scope project. Its default reach equals an unscoped `hub:<name>` token's: read, discover, file, comment, and update across every project. That is what jailed agents have today on `hub:default`, and it is how this design reads "preserves default cross-workspace ticketing" ([OQ-PX1](#OQ-PX1)). The build makes `isHubLevelPrincipal`, `projectVisibleToPrincipal`, and `IsOwnerPrincipal` treat a proxy principal this way, and skips the bound-project checks in `enforceTokenScope` for proxy tokens.
- **PX-D7. Narrowing goes through the policy engine.** `policy.rules` that name the principal `project:<caller>` apply to proxy requests. Existing `forbid` precedence holds, so an operator can narrow one workspace without touching the token. Project `visibility` and audience views apply as they do to any principal at hub reach.
- **PX-D8. Human gates stay closed.** A proxy principal has `IsHuman: false`. Proxy requests reach no human-gated route, which keeps returning `403 human_approval_required` ([`policy-and-external-lifecycle.md` §2](./policy-and-external-lifecycle.md#2-host-only-human-authentication)).
- **PX-D9. `X-Scope-Project` is unchanged.** Without the global flag, no token reads `X-Scope-Project`, proxy tokens included. Under `--trust-actor-header`, it keeps confining every request exactly as today. On a proxy token, `X-Caller-Project` still sets the identity ([OQ-PX1](#OQ-PX1)). Non-proxy tokens never read `X-Caller-Project`. For them, `X-Actor` stays what it is today: write attribution through `requireActor`, checked against the bound list by `enforceTokenScope`, and never a source of principal or scope.

### 3.3 Manifest, pack test, and rollout

- **PX-D10. Manifest.** `[http_proxy.inject_headers]` sets `X-Caller-Project = "{workspace_name}"` and `X-Actor = "project:{workspace_name}/agent"` ([OQ-PX1](#OQ-PX1)). The build adds this subtable to `loopholes/flapboard/loophole.toml` and verifies the pack statically with `yolo pack lint .` (if `yolo pack lint .` itself fails, the manifest part stops there and is reported). The two headers do not behave alike on a hub that has no proxy token. Such a hub ignores `X-Caller-Project`. It does read the injected `X-Actor`: `requireActor` records it as the writer on every daemon version, and `enforceTokenScope` refuses it with `403` on a project-bound token whose list does not include that workspace. It never changes the principal. Neither the repository tree nor an in-jail `yolo pack lint .` run can observe live host-proxy execution (`{workspace_name}` expansion and whether the host launcher replaces or preserves a client-sent `X-Actor`). Those live launcher checks are not a pre-landing build gate: if the launcher replaces a client-sent `X-Actor` with the injected value the hub receives the canonical workspace actor, and if it preserves a client-sent `X-Actor` the hub refuses any received actor outside `project:<caller>` with `403` (PX-D3). The build documents both checks as host-side rollout verification steps in [`docs/reference/per-project-auth-migration.md`](../reference/per-project-auth-migration.md) before any grant switches its `token_file` to a proxy token (PX-D12 step 3).
- **PX-D11. Pack test.** `TestFlapboardLoopholeTOML` keeps its ban on `x-scope-project` text and its check against a `headers` key on `[http_proxy]`. The check against an `inject_headers` key on `[http_proxy]` is replaced with a positive assertion on the subtable: `doc.tables["http_proxy.inject_headers"]` holds exactly `X-Caller-Project` and `X-Actor`, with the values above ([OQ-PX1](#OQ-PX1)). The assertion must read the subtable, because the old key check never saw it. The "unrestricted" intent stays in the test's messages.
- **PX-D12. Rollout and rollback.** Every step keeps old and new pieces working together, as the request's skew rule requires. A proxy token refuses a request without `X-Caller-Project` (PX-D2). So no workspace may use the proxy token until its pack revision injects that header.
  1. Deploy the daemon that understands `kind: proxy`.
  2. Add the `kind: proxy` entry to `config.yaml`. Keep the token each grant uses today.
  3. Verify the injecting pack revision on the host launcher from a test workspace before any grant switches its `token_file` to the proxy token: confirm `{workspace_name}` expands to the workspace slug, and observe whether the host launcher replaces or preserves a client-sent `X-Actor` (if replaced, the hub receives the injected workspace actor; if preserved, `PX-D3` refuses any received actor outside `project:<caller>` with `403`).
  4. Roll out the pack revision that injects the headers, while each grant still uses its current token. That is safe when the current token is unscoped: the hub ignores `X-Caller-Project` and records `X-Actor` as the writer (PX-D10). It is also safe when the token is bound to the workspace's own project. A grant whose bound token does not cover every workspace using it would refuse the injected `X-Actor` with `403`. For such a grant, switch the pack revision and the grant's `token_file` in the same change (after completing step 3).
  5. Once every remaining workspace on a grant runs the injecting revision, point that grant's `token_file` at the proxy token. Keep the old token in `config.yaml` until nothing uses it, and through the rollback window.

  Rollback mirrors the rollout for each grant. A grant whose old token is unscoped, or bound to each of its workspaces' own projects, points its `token_file` back at the old token first, then downgrades the pack. A grant that switched pack and token in the same change (step 4) reverts both in the same change: its old token would refuse the injected `X-Actor` while the injecting pack is still active. To roll back the daemon, first revert every grant this way, then remove the proxy entry from `config.yaml`, then downgrade. Never drop the cap from a proxy entry that is still in use: on a daemon that understands `kind: proxy`, that would let the proxy assert workspace slugs the operator excluded ([OQ-PX2](#OQ-PX2), PX-D4). Retiring the entry first matters because an older daemon misreads it. That daemon ignores `kind: proxy` and `X-Caller-Project`. A proxy entry without a cap would act as an unscoped `hub:<name>` token: the same reach, with writes still attributed through the injected `X-Actor`, but without per-workspace policy identity. A proxy entry with a cap would be read as a project-bound token. Query filters and injected `X-Actor` values outside the cap would get `403` from the token middleware. Filing outside the cap would get `403` from the filing check; PX-D4 keeps `allow_cross_project_file` off proxy entries. Item routes would follow `checkTicketInScope`: with no effective scope, a ticket outside the cap gets `403`; with one, the scoped lookup of another project's ticket can return `404`. With a single-entry cap, every request would also be scoped to that one project. The principal would be `project:<first cap entry>` for requests without an effective trusted scope. Under `--trust-actor-header`, a trusted `X-Scope-Project` inside the cap would set the principal instead (`principalFromToken`). The migration reference states these orders.

### 3.4 How the request's words are read

The request was filed before the rulings. The build reads it this way:

- Where the request names `X-Scope-Project` as the proxy's header, read `X-Caller-Project` ([OQ-PX1](#OQ-PX1)).
- Where it asks for strict isolation and `404` on cross-project reads and writes, read identity only. Cross-project access works by default (PX-D6), and narrowing comes from policy rules (PX-D7).
- "Keep `pack_test.go` passing" holds with the one assertion change in PX-D11. As written, the request's manifest would fail only the `x-scope-project` text ban, which stays.
- "Without requiring a static list of 40 project slugs" holds ([OQ-PX2](#OQ-PX2)).
- The fail-closed rule and the migration section stand as written.
- "Non-proxy tokens must never trust `X-Scope-Project` / `X-Actor` unless global `--trust-actor-header` is explicitly set" is read as three separate contracts (PX-D9). `X-Scope-Project` keeps today's rule: it is trusted only under the global flag. `X-Caller-Project` is never read for a non-proxy token, with or without the flag. `X-Actor` is never a source of principal or scope on any token, with or without the flag. It keeps its standalone role as write attribution through `requireActor`, checked against the bound list by `enforceTokenScope`. Removing that role would break every existing client, and the request asks for backwards-compatible changes.

### 3.5 Reference to check

The request cites `FLAPBOARD-29`. That ticket ID does not appear in [`docs/roadmap.md`](../roadmap.md#outstanding-ticket-follow-through), which instead links this design under item 16 (`FLAPBOARD-30-host-proxy-trusted-jail-metadata`). This document relies on the request's words, not `FLAPBOARD-29`.

## 4. Verification expectations

The build adds tests in the same commit as each behavior:

- A proxy token with a valid `X-Caller-Project` and matching `X-Actor` resolves to `project:<slug>`, as shown by `flapboard policy rules` or the policy explain output.
- The same request reads, searches, and files into another project successfully, with no `404` or `403`.
- A `policy.rules` `forbid` naming `project:<slug>` denies that workspace's matching action, while another workspace on the same token is unaffected.
- A proxy token with a missing, empty, or invalid `X-Caller-Project` is refused (PX-D2). A mismatched `X-Actor` is refused (PX-D3). A slug outside a configured cap is refused (PX-D4).
- `kind: proxy` with `jail`, `bindings`, or `allow_cross_project_file` fails config load.
- A regular `hub` token without `--trust-actor-header` cannot change its principal or scope with `X-Caller-Project`, `X-Scope-Project`, or `X-Actor`.
- A proxy token cannot reach a human-gated route.
- `TestFlapboardLoopholeTOML` asserts the two injected headers by reading `doc.tables["http_proxy.inject_headers"]`, and still rejects `x-scope-project` text and a `headers` key on `[http_proxy]`.
- `yolo pack lint .` passes on the updated `loopholes/flapboard/loophole.toml`. Live host-launcher checks (`{workspace_name}` expansion and client-sent `X-Actor` handling) are documented as host rollout verification steps in [`docs/reference/per-project-auth-migration.md`](../reference/per-project-auth-migration.md) before any grant switches its `token_file` (PX-D12 step 3), not required in-jail before landing.
- `uvx vantage-check` passes on each changed Markdown file.

## 5. Decision ledger

| ID | Decision | Date | Settled in |
| :--- | :--- | :--- | :--- |
| [OQ-PX1](#OQ-PX1) | *Owner ruling:* C, identity only, no transport confinement; `X-Caller-Project` is the proxy identity header; `X-Scope-Project` stays reserved for `--trust-actor-header`; the pack test keeps its "unrestricted" intent. | 2026-12-18 | [§2](#2-owner-rulings) |
| [OQ-PX2](#OQ-PX2) | *Owner ruling:* A, any valid slug, with an optional `project`/`projects` cap on the token entry. | 2026-12-18 | [§2](#2-owner-rulings) |
| PX-D1 | *Designer decision, from operator request (owner may overturn):* `kind: proxy` is the only switch; `trust_scope_header` is not added. | 2026-12-18 | [§3.1](#31-token-and-identity) |
| PX-D2 | *From operator request and [OQ-PX1](#OQ-PX1); designer chose `403` (owner may overturn):* a missing, empty, or invalid `X-Caller-Project` on a proxy token is refused with no fallback. | 2026-12-18 | [§3.1](#31-token-and-identity) |
| PX-D3 | *Designer decision (owner may overturn):* proxy `X-Actor` defaults to `project:<caller>/agent` and must canonicalize to `project:<caller>`. | 2026-12-18 | [§3.1](#31-token-and-identity) |
| PX-D4 | *Designer decision under [OQ-PX2](#OQ-PX2) (owner may overturn):* the optional cap limits asserted identities, not reach; `kind: proxy` with `jail`, `bindings`, or `allow_cross_project_file` fails config load. | 2026-12-18 | [§3.1](#31-token-and-identity) |
| PX-D5 | *Designer decision (owner may overturn):* no loopback bind requirement for proxy tokens; the token file stays host-only. | 2026-12-18 | [§3.1](#31-token-and-identity) |
| PX-D6 | *Designer reading of [OQ-PX1](#OQ-PX1) (owner may overturn):* a proxy principal's default reach equals an unscoped `hub:<name>` token's. | 2026-12-18 | [§3.2](#32-reach-and-policy) |
| PX-D7 | *Designer decision under [OQ-PX1](#OQ-PX1) (owner may overturn):* `policy.rules` naming `project:<caller>` narrow a proxy workspace. | 2026-12-18 | [§3.2](#32-reach-and-policy) |
| PX-D8 | *Designer decision, follows [`policy-and-external-lifecycle.md` §2](./policy-and-external-lifecycle.md#2-host-only-human-authentication) (owner may overturn):* proxy principals are never human. | 2026-12-18 | [§3.2](#32-reach-and-policy) |
| PX-D9 | *Designer decision under [OQ-PX1](#OQ-PX1) (owner may overturn):* `X-Scope-Project` handling is unchanged for every token. | 2026-12-18 | [§3.2](#32-reach-and-policy) |
| PX-D10 | *From operator request and [OQ-PX1](#OQ-PX1); designer revised the launcher checks (owner may overturn):* `[http_proxy.inject_headers]` sets `X-Caller-Project` and `X-Actor` from `{workspace_name}`; the build lands the manifest and verifies it statically with `yolo pack lint .`, while live host-launcher checks (`{workspace_name}` expansion and client-sent `X-Actor` handling) move to the host rollout checklist in [`docs/reference/per-project-auth-migration.md`](../reference/per-project-auth-migration.md). | 2026-12-18 | [§3.3](#33-manifest-pack-test-and-rollout) |
| PX-D11 | *From [OQ-PX1](#OQ-PX1); designer kept the `headers` ban (owner may overturn):* only the pack test's `inject_headers` check changes, into a positive assertion on the `[http_proxy.inject_headers]` subtable. | 2026-12-18 | [§3.3](#33-manifest-pack-test-and-rollout) |
| PX-D12 | *Designer decision (owner may overturn):* daemon, then proxy entry, then host-launcher verification of the injecting pack from a test workspace before switching any grant's `token_file`, then the injecting pack on the old token (or pack and `token_file` together for a grant whose bound token does not cover its workspaces), then each remaining grant's `token_file` once all its workspaces inject; keep the old token for rollback; rollback reverts each grant the way it rolled out (token first, or pack and token together for a coordinated grant); before a daemon downgrade, revert every grant and then remove the proxy entry; never drop the cap from an entry in use. | 2026-12-18 | [§3.3](#33-manifest-pack-test-and-rollout) |

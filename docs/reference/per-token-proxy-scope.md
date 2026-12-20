---
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: e9384a7
covers:
  - internal/config/config.go
  - internal/policy/policy.go
  - internal/server/server.go
  - internal/server/policy_api.go
  - internal/server/ui_api.go
  - internal/cli/cli.go
  - loopholes/flapboard/loophole.toml
  - pack_test.go
tags:
  - auth
  - proxy
  - policy
  - yolo-jail
---

# Per-Token Proxy Identity (`kind: proxy`)

**Status:** Source and unit-test contracts verified 2026-12-20 against `e9384a7`. Live host-launcher verification (`{workspace_name}` expansion and client-sent `X-Actor` precedence under `yolo-jail`'s `http_proxy`): **UNMEASURED** (no dated host-launcher run recorded; tracked in [`docs/roadmap.md`](../roadmap.md#outstanding-follow-through)).

A single host-held bearer token configured with `kind: proxy` in `config.yaml` lets the `yolo-jail` host proxy (or a direct host CLI machine) assert per-workspace caller identity via `X-Caller-Project`. The hub derives the non-human policy principal `project:<caller>` with hub-level default reach rather than hard transport confinement, so cross-workspace ticketing keeps working while Flapboard's policy engine (`policy.rules`, project visibility, and audience views) narrows individual workspaces. Hard transport confinement via `X-Scope-Project` remains strictly reserved for `flapboard serve --trust-actor-header`.

| Component | Lives in |
| :--- | :--- |
| Token kind constant, config validation, and `default_project` field | [`internal/config/config.go`](../../internal/config/config.go) (`TokenKindProxy`, `IsProxyKind`, `validateProxyToken`, `Config.DefaultProject`) |
| Proxy principal derivation and hub-level reach helpers | [`internal/policy/policy.go`](../../internal/policy/policy.go) (`Principal.Proxy`, `PrincipalFromProxy`, `isHubLevelPrincipal`, `IsOwnerPrincipal`, `projectVisibleToPrincipal`) |
| Caller name grammar, normalization, hints, API/web middleware, and login refusal | [`internal/server/server.go`](../../internal/server/server.go) (`proxyCallerNameRe`, `proxyRefusalHint`, `normalizeProxyCallerSlug`, `normalizeProxyActor`, `proxyIdentity`, `proxyCaller`, `enforceProxyScope`, `requireWebAuth`, `isWebAuthenticated`, `refuseProxyWebRequest`, `handleWebLoginPost`) |
| `/v1/ui/*` view and mutation `requireWebAuth` wrappers | [`internal/server/ui_api.go`](../../internal/server/ui_api.go) (`requireUIWebAuth`, `registerUIAPIRoutes`, `registerUIMutationRoutes`) |
| Request principal, read context, and action policy evaluation | [`internal/server/policy_api.go`](../../internal/server/policy_api.go) (`principalFromRequest`, `tokenReadContext`, `enforceActionPolicy`, `enforceTicketMovePolicy`, `handlePolicyRules`) |
| Direct host CLI caller-project resolution and `doctor --client` reporting | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`resolveClientCallerProject`, `applyAuthHeaders`, `newClientWithStderr`, `doctorClientChecks`, leading `--caller-project` flag) |
| Host proxy header injection manifest and pack test | [`loopholes/flapboard/loophole.toml`](../../loopholes/flapboard/loophole.toml) (`[http_proxy.inject_headers]`), [`pack_test.go`](../../pack_test.go) (`TestFlapboardLoopholeTOML`) |
| Rollout, rollback, and host-launcher verification checklist | [`per-project-auth-migration.md`](./per-project-auth-migration.md#per-workspace-identity-through-a-proxy-token) |

**Reads with:** [`per-project-auth-migration.md`](./per-project-auth-migration.md) (rollout, rollback, and host-launcher verification), [`client-auth-without-token-file.md`](./client-auth-without-token-file.md) (client `FLAPBOARD_AUTH=proxy` mode vs bearer token resolution), [`policy-bindings.md`](./policy-bindings.md) (policy principals and bindings), [`policy-and-external-lifecycle.md`](../design/policy-and-external-lifecycle.md#2-host-only-human-authentication) (host-only human gates), [`founding.md`](../design/founding.md#5-the-design) (trusted-proxy `--trust-actor-header` seam).

---

## Vocabulary

- **Proxy token (`kind: proxy`)** *(coined here)*: A bearer token entry in `config.yaml` (`TokenKindProxy = "proxy"`) that trusts the bearer holder to assert a per-request workspace caller name via `X-Caller-Project`.
- **Caller identity (`X-Caller-Project`)** *(coined here)*: The HTTP request header naming the workspace a `kind: proxy` request acts for, mapped to the non-human policy principal `project:<caller>`.
- **Workspace caller name** *(coined here)*: The normalized `X-Caller-Project` value accepted by `proxyCallerNameRe` (`^[a-z0-9]+(?:[-_. ][a-z0-9]+)*$`) after `normalizeProxyCallerSlug` (trim, lowercase, and single-leading-dot strip). Distinct from a strict adopted project slug (`model.ValidateProjectSlug`).
- **Workspace cap** *(coined here)*: Optional `project` or `projects` fields on a `kind: proxy` token entry limiting which project slugs `X-Caller-Project` may assert, without confining cross-project reach.
- **Transport confinement (`X-Scope-Project`)**: Hard single-project request isolation read only under `flapboard serve --trust-actor-header`, defined in [`founding.md`](../design/founding.md#5-the-design).
- **Policy principal (`policy.Principal`)**: The server-derived identity evaluated by the policy engine, defined alongside binding principals in [`policy-bindings.md`](./policy-bindings.md#identity).
- **Human gate (`human_approval_required`)**: A host-only human-authenticated action that no bearer token or proxy header may ever authorize, defined in [`policy-and-external-lifecycle.md`](../design/policy-and-external-lifecycle.md#2-host-only-human-authentication).

---

## Invariants

- **Identity only, no default transport confinement.** `PrincipalFromProxy` (`internal/policy/policy.go`) constructs a `PrincipalProject` principal (`ID: "project:<caller>"`, `Proxy: true`, `IsHuman: false`) with empty `Projects` and `ScopeProject` unless `--trust-actor-header` also supplies `X-Scope-Project`. Unscoped proxy principals satisfy `isHubLevelPrincipal`, `IsOwnerPrincipal`, and `projectVisibleToPrincipal` with the same default reach as an unscoped `hub:<name>` token, while `enforceActionPolicy` and `enforceTicketMovePolicy` still run `policy.rules` against `project:<caller>`.

  > [!WARNING]
  > Do not reuse `X-Scope-Project` for proxy caller identity or inject `X-Scope-Project` in [`loopholes/flapboard/loophole.toml`](../../loopholes/flapboard/loophole.toml). `X-Scope-Project` enforces hard tenant confinement under `--trust-actor-header`; injecting it breaks cross-workspace ticketing and fails `TestFlapboardLoopholeTOML`.

- **Fail-closed on missing, invalid, out-of-cap, or actor-mismatched caller headers.** Every `requireAuth`-wrapped API route (`enforceProxyScope`) and every `requireWebAuth`-wrapped web route (`refuseProxyWebRequest`, which runs unconditionally before `web_auth.enabled` is checked) refuses a `kind: proxy` bearer request with HTTP `403` when `X-Caller-Project` is absent, empty, invalid, outside an optional workspace cap, or paired with an `X-Actor` that does not canonicalize to `project:<caller>`. `principalFromRequest` and `tokenReadContext` return `policy.AnonymousPrincipal()` whenever `proxyCaller` refuses the identity, so there is no fallback principal. Unwrapped static/public `webRoute` endpoints and `GET /v1/health` do not run these checks; `POST /login` separately refuses `kind: proxy` tokens with `403 proxy_token_login_refused`.
- **Workspace caller names kept as sent; project slugs stay strict.** `proxyIdentity` validates normalized `X-Caller-Project` values against `proxyCallerNameRe` with no separator remapping or prefixing, while `model.ValidateProjectSlug` remains unchanged for adopted projects, filing targets, store paths, sidings, and `kind: proxy` cap entries.
- **Strict config separation from other principal and scope modes.** `validateProxyToken` (`internal/config/config.go`) rejects any `kind: proxy` entry that also sets `jail`, `bindings`, or `allow_cross_project_file` at config load so no silent fallback can occur. An optional `project`/`projects` cap is checked with `model.ValidateProjectSlug` only and does not require `allow_projects` membership.
- **Human gates and web login cookies stay closed.** `PrincipalFromProxy` always sets `IsHuman: false`, so human-gated routes return `403 human_approval_required`. `handleWebLoginPost` refuses `kind: proxy` tokens with `403 proxy_token_login_refused`, and `isWebAuthenticated` never authenticates a `kind: proxy` token from a `flapboard_web_token` cookie because a cookie cannot carry `X-Caller-Project`.
- **No bleed into non-proxy tokens and no loopback bind requirement.** Non-proxy tokens never read `X-Caller-Project`. `X-Scope-Project` is read only when `flapboard serve --trust-actor-header` is explicitly enabled (for every token kind). Because proxy trust comes from the host-held bearer secret rather than a bind-address assumption, `kind: proxy` imposes no loopback bind check; the proxy token file must stay host-only and must never be mounted into a jail, the same rule as `human.token`.
- **Proxy-mode CLI hands both headers to the host proxy.** When `FLAPBOARD_AUTH=proxy`, `resolveClientCallerProject` (`internal/cli/cli.go`) always returns `""`, so the CLI omits both `Authorization` and `X-Caller-Project` and lets the host `http_proxy` inject them.

---

## Token Configuration and Identity Validation

### `config.yaml` entry

A proxy token uses `kind: proxy` (`IsProxyKind` compares trimmed, case-insensitive `"proxy"`):

```yaml
tokens:
  - name: yolo-proxy
    file: yolo-proxy.token
    kind: proxy
    # Optional identity cap (strict project slugs; does not confine cross-project reach):
    # projects: [alpha, beta]
```

`validateProxyToken` (`internal/config/config.go`) enforces two rules during `(*Config).ValidateTokens()`:

1. `jail`, `bindings`, and `allow_cross_project_file` must all be unset/false; combining any of them with `kind: proxy` fails config load.
2. Each slug in an optional `project`/`projects` list must pass `model.ValidateProjectSlug`. Unlike project-bound tokens, the cap does not require entries to appear in `allow_projects`, and projects do not need to be adopted yet. Because the cap keeps the strict project-slug grammar, a capped proxy entry refuses workspace caller names that are not valid project slugs with `403 caller_project_out_of_scope`.

### Caller name and actor normalization

`proxyIdentity` (`internal/server/server.go`) validates every `kind: proxy` request before setting request context:

1. **Require `X-Caller-Project`:** Checked before normalization; missing or whitespace-only returns `403 caller_project_required`.
2. **Normalize single leading dot and match workspace caller grammar:** `normalizeProxyCallerSlug` trims and lowercases the header and strips a single leading `.` when the trimmed value is longer than one character and does not start with `..` (so dotdir workspaces such as `.dotfiles` map to `dotfiles`). `proxyCallerNameRe` (`^[a-z0-9]+(?:[-_. ][a-z0-9]+)*$`) then accepts one or more ASCII `a`–`z`/`0`–`9` runs joined by single `-`, `_`, `.`, or ASCII space (`0x20`) characters—such as `2fa-service`, `foo-2`, `throwaway-npm-2026-12-19`, `foo_bar`, `foo.bar`, and `my ws`—keeping the normalized name verbatim with no separator rewriting or prefixing. Anything else fails with `403 invalid_caller_project`, including `.`, `..`, `..dotfiles`, `../etc`, any `/`, `\`, `:`, `@`, or other punctuation, non-ASCII characters remaining after `strings.ToLower` (such as `café`), interior control characters (`\t`, `\n`, `\x00`), and leading, trailing, or doubled separators (`-foo`, `.-foo`, `foo-`, `foo..bar`, `foo  bar`).
3. **Check optional workspace cap:** When `tok.Projects` is non-empty and does not contain the normalized caller name, returns `403 caller_project_out_of_scope`.
4. **Validate and normalize `X-Actor`:**
   - If the `X-Actor` header is completely absent (`len(r.Header.Values("X-Actor")) == 0`), `enforceProxyScope` sets `X-Actor` to `project:<caller>/agent`.
   - If `X-Actor` is present (including an explicit empty or whitespace-only header), `normalizeProxyActor` canonicalizes a single leading dot in `project:.<slug>` forms (e.g. `project:.dotfiles/agent` → `project:dotfiles/agent`) and `model.CanonicalProject` (which reads up to the first `/`) must equal `<caller>`, or the request fails with `403 project_out_of_scope`.

Both `enforceProxyScope` and `refuseProxyWebRequest` attach code-specific hints from `proxyRefusalHint(code)` following the [error ladder](./happy-path-onboarding-and-goldfish/error-ladder-and-doctor.md): `caller_project_required` points to `[http_proxy.inject_headers]`, `invalid_caller_project` explains the `yolo-jail` workspace basename grammar and suggests renaming the workspace directory, `caller_project_out_of_scope` states only the hub owner can widen the token's project list, and `project_out_of_scope` asks for a matching `X-Actor` or none.

---

## Reach, Policy Evaluation, and Web Routes

### Principal derivation and reach

- **`principalFromRequest` and `tokenReadContext`** (`internal/server/policy_api.go`) derive a `kind: proxy` request's principal by calling `proxyCaller(r, tok)` and `policy.PrincipalFromProxy(tok, caller, trustedScope)`.
- **Default hub reach:** When `--trust-actor-header` is off (or `X-Scope-Project` is absent), `Principal.ScopeProject` is `""`, `Principal.Projects` is `nil`, and `tokenReadContext` returns a `nil` bound list. `isHubLevelPrincipal`, `IsOwnerPrincipal`, and `projectVisibleToPrincipal` (`internal/policy/policy.go`) grant full hub-level read, discover, file, comment, and update reach across projects.
- **Policy narrowing:** Both `enforceActionPolicy` and `enforceTicketMovePolicy` (`internal/server/policy_api.go`) evaluate the policy engine whenever `p.Proxy` is true, even though proxy principals carry no bindings. A `policy.rules` `forbid` naming `project:<caller>` denies matching actions (`403 policy_denied`) for that workspace alone—covering explicit target projects, omitted-project (`inbox`) filing, updates, and moves—without affecting other workspaces sharing the same proxy token.
- **Optional `--trust-actor-header` confinement:** If the hub is explicitly started with `--trust-actor-header` and a request carries `X-Scope-Project`, `enforceProxyScope`, `PrincipalFromProxy`, and `tokenReadContext` confine the request to that scope project exactly as they do for other tokens, while keeping `project:<caller>` as the principal ID.
- **Policy inspection:** `GET /v1/policy/rules` (`handlePolicyRules`) and `GET /v1/policy/explain` report `principal.id` as `project:<caller>` (`kind: project`, `is_human: false`, `proxy: true`).

### Web routes, wrapper boundaries, and login sessions

Web-surface enforcement splits cleanly across three boundaries in [`internal/server/server.go`](../../internal/server/server.go) and [`internal/server/ui_api.go`](../../internal/server/ui_api.go):

- **`requireWebAuth`-wrapped routes (unconditional `refuseProxyWebRequest`):** `requireWebAuth` runs `refuseProxyWebRequest(w, r)` first—**regardless of whether `web_auth.enabled` is `true` or `false`**. Any `Authorization: Bearer` header matching a `kind: proxy` token whose `X-Caller-Project` or `X-Actor` fails `proxyIdentity` gets `403` immediately before `isWebAuthenticated`, login redirects, or `401` responses run. This wrapper guards:
  - `protectedWebRoute` routes: SPA shell pages (`GET /{$}`, `/surveys`, `/outbox`, `/roadmap`, `/projects/{slug}/roadmap`, `/sidings`, `/external`, `/feedback`, `/tickets/{id}`), web SSE (`GET /ui/events`), and non-human-gated UI posts (`POST /ui/feedback`, `POST /ui/sidings/{slug}/repo`).
  - `humanGatedWebRoute` routes (`POST /ui/outbox/...`, `POST /ui/github/enable`, `POST /ui/roadmap/{slug}/versions/{audience}/approve`), where `requireWebAuth` wraps `requireHumanApproval`.
  - `/v1/ui/*` JSON view routes (`GET /v1/ui/...` via `requireUIWebAuth`) and mutation mirrors (`POST /v1/ui/...` via `registerUIMutationRoutes`), both delegating to `requireWebAuth(..., true)`.
  When `web_auth.enabled` is `true`, `requireWebAuth` then evaluates `isWebAuthenticated(r)`: a `kind: proxy` bearer token with a valid identity authenticates, whereas a `kind: proxy` token in a `flapboard_web_token` cookie is ignored.
- **Routes outside `requireWebAuth`:** Static and public `webRoute` endpoints (`GET /assets/{path...}`, `GET /favicon.svg`, `GET /static/favicon.svg`, `GET /auth/human`, and when `web_auth.enabled` is `true`, `GET /login`, `POST /login`, `POST /logout`) apply `webSecurityHeaders` only, so `refuseProxyWebRequest` does not run on them. `GET /v1/github/status` uses `requireAuthOrWebSession` (routing requests carrying `Authorization` through `requireAuth` / `enforceProxyScope`, and empty-`Authorization` requests through `isWebAuthenticated`). `GET /v1/health` is unauthenticated.
- **Separate login-token refusal (`POST /login`):** Independent of `requireWebAuth`, `handleWebLoginPost` (registered only when `web_auth.enabled` is `true`, via `webRoute`) validates the submitted form or JSON `token` field and rejects any `kind: proxy` token with `403 proxy_token_login_refused` (JSON) or HTTP `403` HTML (`"Proxy tokens cannot start a web session."`) without setting a login cookie, because a cookie cannot carry `X-Caller-Project`.

---

## Host Proxy Manifest and Direct Host CLI

### `yolo-jail` loophole manifest and pack test

[`loopholes/flapboard/loophole.toml`](../../loopholes/flapboard/loophole.toml) injects caller identity headers via the `[http_proxy.inject_headers]` subtable:

```toml
[http_proxy.inject_headers]
X-Caller-Project = "{workspace_name}"
X-Actor = "project:{workspace_name}/agent"
```

`TestFlapboardLoopholeTOML` (`pack_test.go`) enforces three invariants on the manifest:

1. No `x-scope-project` substring appears anywhere in the file.
2. `[http_proxy]` defines neither a `headers` key nor an inline `inject_headers` key.
3. The `[http_proxy.inject_headers]` subtable holds exactly `X-Caller-Project = "{workspace_name}"` and `X-Actor = "project:{workspace_name}/agent"`.

### Live host-launcher verification (UNMEASURED)

Repository tests (`TestFlapboardLoopholeTOML`, Go unit/server tests, and static `yolo pack lint .`) verify only the manifest syntax and hub/CLI code—they do not execute a host `yolo-jail` launcher. Live host-launcher verification is **UNMEASURED** (no dated run recorded) for two runtime behaviors:

1. Confirming the host launcher expands `{workspace_name}` to the workspace basename in `X-Caller-Project` and `X-Actor`.
2. Observing whether the host launcher replaces or preserves a client-sent `X-Actor` header (if replaced, the hub receives the canonical workspace actor; if preserved, the hub refuses any actor outside `project:<caller>` with `403`).

Complete both checks from a test workspace before switching any host grant's `token_file` to a `kind: proxy` token; see the rollout and rollback checklist in [`per-project-auth-migration.md#per-workspace-identity-through-a-proxy-token`](./per-project-auth-migration.md#per-workspace-identity-through-a-proxy-token).

### Direct host CLI caller-project header

Host machines running `flapboard` directly with a `kind: proxy` token (not behind `yolo-jail`'s `http_proxy`) supply `X-Caller-Project` through `resolveClientCallerProject` (`internal/cli/cli.go`), which resolves in strict precedence order:

1. **Proxy mode omission:** When `FLAPBOARD_AUTH=proxy`, returns `""` immediately (omitting both `Authorization` and `X-Caller-Project`).
2. **Leading global flag:** `--caller-project <slug>` (or `--caller-project=<slug>`) before the subcommand (temporarily populates `FLAPBOARD_CALLER_PROJECT` for the invocation; a blank value exits with code `2`).
3. **Environment variable:** `FLAPBOARD_CALLER_PROJECT`.
4. **Config default:** `default_project` in `config.yaml` (`Config.DefaultProject`).
5. **Project actor fallback:** If `FLAPBOARD_ACTOR` has the form `project:<slug>` or `project:<slug>/...` and `<slug>` passes `model.ValidateProjectSlug`, derives `<slug>`. Human actors (e.g. `human:matt`) yield `""`. (This direct-host fallback keeps `model.ValidateProjectSlug` rather than `proxyCallerNameRe` and is unused in `FLAPBOARD_AUTH=proxy` jail mode.)

`(*apiClient).applyAuthHeaders` attaches `X-Caller-Project` whenever the resolved value is non-empty, covering ordinary JSON requests as well as `watch` attention and SSE reconnect requests. `doctorClientChecks` (`flapboard doctor --client`) sends the header on its auth probe and reports a passing `caller_project` check line whenever a caller project is resolved.

---

## Scope Boundaries

- **No hard tenant confinement by default:** Cross-workspace read, search, list, file, comment, and update stay open unless narrowed by `policy.rules`, project `visibility`, or explicit `--trust-actor-header` + `X-Scope-Project`.
- **No `X-Caller-Project` reading on non-proxy tokens:** Hub, project-bound, binding, poller, bridge, and jail tokens ignore `X-Caller-Project`.
- **No `X-Actor` principal derivation:** `X-Actor` remains write attribution through `requireActor` and never constructs a `policy.Principal` on any token kind.
- **No loosening of `model.ValidateProjectSlug`:** Adoption, filing targets, store paths, sidings, `kind: proxy` cap entries, and CLI actor-fallback derivation keep the strict project-slug rule.
- **No `allow_projects` requirement for proxy tokens:** Neither an optional proxy cap nor an asserted `X-Caller-Project` requires membership in `allow_projects` or prior project adoption.
- **No live host-launcher coverage in repository tests:** Live `{workspace_name}` expansion and client-sent `X-Actor` handling remain **UNMEASURED** until verified on the host during rollout ([Live host-launcher verification (UNMEASURED)](#live-host-launcher-verification-unmeasured)).

---

## Current Values

Source and unit-test contracts verified at `e9384a7`; live host-launcher behavior is **UNMEASURED**.

| Setting / Contract | Value | Defined in |
| :--- | :--- | :--- |
| Token kind constant | `TokenKindProxy = "proxy"` (`IsProxyKind`, case-insensitive) | `internal/config/config.go` |
| Client default caller config key | `default_project` (`Config.DefaultProject`) | `internal/config/config.go` |
| Caller identity HTTP header | `X-Caller-Project` | `internal/server/server.go`, `internal/cli/cli.go` |
| CLI caller override flag / env var | Leading `--caller-project <slug>`, `FLAPBOARD_CALLER_PROJECT` | `internal/cli/cli.go` |
| Proxy principal shape | `ID: "project:<caller>"`, `Kind: "project"`, `IsHuman: false`, `Proxy: true` | `internal/policy/policy.go` (`PrincipalFromProxy`) |
| Default proxy actor when `X-Actor` omitted | `project:<caller>/agent` | `internal/server/server.go` (`enforceProxyScope`) |
| Leading-dot workspace normalization | Single leading `.` stripped when len > 1 and not `..` (`.dotfiles` → `dotfiles`, `project:.dotfiles/agent` → `project:dotfiles/agent`) | `internal/server/server.go` (`normalizeProxyCallerSlug`, `normalizeProxyActor`) |
| Workspace caller name grammar | `^[a-z0-9]+(?:[-_. ][a-z0-9]+)*$` (applied after `normalizeProxyCallerSlug`) | `internal/server/server.go` (`proxyCallerNameRe`) |
| `403` missing caller header | `caller_project_required` (hint points to `[http_proxy.inject_headers]`) | `internal/server/server.go` (`proxyIdentity`, `proxyRefusalHint`) |
| `403` invalid caller name | `invalid_caller_project` (hint names accepted grammar and workspace rename) | `internal/server/server.go` (`proxyIdentity`, `proxyRefusalHint`) |
| `403` caller outside token cap | `caller_project_out_of_scope` (hint notes only hub owner can widen) | `internal/server/server.go` (`proxyIdentity`, `proxyRefusalHint`) |
| `403` mismatched or blank `X-Actor` | `project_out_of_scope` (hint asks for matching `X-Actor` or none) | `internal/server/server.go` (`proxyIdentity`, `proxyRefusalHint`) |
| `403` web session login with proxy token | `proxy_token_login_refused` | `internal/server/server.go` (`handleWebLoginPost`) |
| `403` policy rule denial | `policy_denied` | `internal/server/policy_api.go` (`writeActionDenied`) |
| `403` human-gated route denial | `human_approval_required` | `internal/server/policy_api.go` (`writeActionDenied`) |
| Loophole injected headers | `X-Caller-Project = "{workspace_name}"`, `X-Actor = "project:{workspace_name}/agent"` | `loopholes/flapboard/loophole.toml` (`[http_proxy.inject_headers]`) |
| `doctor --client` check name | `caller_project` (emitted when non-empty) | `internal/cli/cli.go` (`doctorClientChecks`) |

---

## Why It's This Way

Forward-facing rulings retained so future refactors do not accidentally undo deliberate constraints (preserving IDs still cited in source and tests).

| ID | Ruling | Why not the obvious alternative |
| :--- | :--- | :--- |
| OQ-PX1 | `kind: proxy` asserts caller identity via `X-Caller-Project` with hub-level default reach; `X-Scope-Project` stays reserved for `--trust-actor-header` hard transport confinement, and `loopholes/flapboard/loophole.toml` / `pack_test.go` never inject `X-Scope-Project` | Confining jailed workspaces at the transport layer breaks cross-workspace ticketing by default; keeping transport open and narrowing in the policy engine lets permissions layer in cleanly without per-workspace grants |
| OQ-PX2 | Accept any valid workspace caller name (adopted or unadopted) with an optional `project`/`projects` identity cap checked against `model.ValidateProjectSlug` only (not `allow_projects`), while refusing `jail`, `bindings`, or `allow_cross_project_file` on `kind: proxy` entries | Requiring prior adoption or static project lists breaks day-1 onboarding (`flapboard adopt`, filing to `inbox`/sidings from new workspaces); combining `kind: proxy` with other principal fields would create ambiguous silent fallbacks |
| PX-D3 | An omitted `X-Actor` defaults to `project:<caller>/agent`, whereas any sent `X-Actor` (including an explicit blank or whitespace header) must canonicalize to `project:<caller>` or fail with `403` | Treating an explicit blank header as omitted or ignoring actor mismatches would let a client spoof another workspace's write attribution if a host proxy preserves client-sent `X-Actor` headers |
| PX-D7 | `enforceActionPolicy` and `enforceTicketMovePolicy` evaluate `policy.rules` whenever `p.Proxy` is true, covering explicit targets, omitted-project (`inbox`) filing, updates, and moves | Skipping action policy on binding-free tokens would prevent `forbid` rules targeting `project:<caller>` from narrowing one workspace without disturbing other workspaces on the same proxy token |
| PX-D13 | Validate normalized `X-Caller-Project` with `proxyCallerNameRe` (`^[a-z0-9]+(?:[-_. ][a-z0-9]+)*$`) and keep the caller name verbatim without remapping separators or prefixing digits, while leaving `model.ValidateProjectSlug` strict for projects, store paths, and proxy caps | Adopted project slugs must start segments with letters so ticket ID prefixes never collide with sequence numbers, whereas caller names only populate principal/actor strings; rewriting separators or prefixing digits would silently merge distinct workspaces or collide with real adopted project slugs |

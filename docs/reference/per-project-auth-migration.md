# Per-Project Bearer Auth Migration

Verified against `internal/config/config.go`, `internal/policy/policy.go`, `internal/server/server.go`, `internal/server/policy_api.go`, `internal/server/human_auth.go`, and `internal/cli/cli.go`, plus `loopholes/flapboard/loophole.toml` and the README `yolo-jail` section, at base `95a3f6e`.

This guide moves a live hub from the single shared token `hub:default` (`~/.config/flapboard/token`) to per-project token principals such as `project:beacon-cli`. The example hosts are `matt-desktop` (host hub) and `hs-mbp` (remote client). Replace the example names, slugs, and URLs with your own.

## 1. Readiness and prerequisites

### What works now in `flapboard`

- **Scoped tokens.** A `tokens:` entry with `project` or `projects` binds a bearer token to those project slugs. `requireAuth` enforces the binding (`enforceTokenScope`). A request outside the bound projects gets `403` with `project_out_of_scope`.
- **Principal derivation.** `policy.PrincipalFromToken` sets the principal from the token entry:
  - A scoped entry with no `kind` and no `jail` becomes `project:<slug>`, using the first bound project. A trusted `X-Scope-Project` replaces it only when that value is in the bound list.
  - An unscoped entry becomes `hub:<name>`. The shared token with `name: default` is `hub:default`.
- **Actor binding.** A scoped token accepts an `X-Actor` only for a bound project. When the token is bound to exactly one project and no `X-Actor` is sent, the server sets `project:<slug>/agent`.
- **Principal check.** `flapboard policy rules` prints the server's resolved principal as `principal: <id> (kind=<kind>, is_human=<bool>)`. `--json` prints the same value at `.principal.id`.

### Prerequisites outside this repository

- **Hub restart.** `server.New` calls `ResolveTokenScopes` once at startup and caches the values. Any change to `tokens:` or to a token file's contents needs a hub restart. Restarts briefly interrupt connections.
- **`yolo-jail` grant takes one token file.** The bundled pack's loophole (`loopholes/flapboard/loophole.toml`) has a single user-scope `token_file` setting. To give each workspace its own `project:<caller>` principal over that single grant, use a `kind: proxy` token with `[http_proxy.inject_headers]` (see [Per-token proxy identity](per-token-proxy-scope.md) and [Per-workspace identity through a proxy token](#per-workspace-identity-through-a-proxy-token)).
- **Launcher version.** The proxy manifest uses `[http_proxy.client_env]`, so the launcher must support it. Run `yolo pack lint .` on the proposed pack revision before switching. See the [README `yolo-jail` section](../../README.md#2-wire-into-yolo-jail-workspaces-pack).

## 2. `config.yaml` syntax

### Per-project token entries

Relative `file` paths resolve against the directory that holds `config.yaml` (`config.Load`). Use a separate file for each token:

```yaml
tokens:
  - name: default
    file: token
  - name: beacon-cli
    file: beacon-cli.token
    project: beacon-cli
```

Fields of `TokenEntry` (`internal/config/config.go`):

| Key | Effect |
| :--- | :--- |
| `name` | Label. Unscoped entries become `hub:<name>`. Scoped entries keep it as the token name. |
| `file` | Token file. The hub fails to start if the file cannot be read. An empty file contributes no token and does not fail. |
| `value` | Inline token. It puts the secret in `config.yaml`, so avoid it. |
| `project` | One bound project slug. Setting it makes the entry scoped. |
| `projects` | List of bound slugs. Setting it makes the entry scoped. |
| `allow_cross_project_file` | Default `false`. When `true`, a scoped token may file tickets (`POST /v1/tickets`) into other projects, sidings, or `inbox`. Other endpoints stay bound. |
| `jail` | Changes the principal to `jail:<jail>`, even when the entry is project-bound. Do not set it on a per-project client token. |
| `kind` | `poller`, `bridge`, or `jail` produce `poller:<name>`, `bridge:<name>`, or `jail:<name>`. These checks come before project binding. Do not set it on a per-project client token. |

Setting both `value` and `file` on one entry creates two credentials from one entry. Do not do this.

`ValidateTokens` checks each scoped slug. When `allow_projects` is set in `config.yaml`, every bound slug must appear in it, or the hub fails to start. The project does not need to be adopted yet.

### `human.token` (host-only, `0600`)

`human.token` is a file, not a `config.yaml` key. There is no `human:` section. The hub reads it from the directory that holds `config.yaml` (`config.HumanTokenPath`, default name `DefaultHumanTokenFile = "human.token"`). `flapboard serve` creates it with mode `0600` on first start if it is missing (`config.EnsureHumanToken`).

It has two roles in `internal/server/human_auth.go`:

1. **Human-code bearer.** `POST /v1/auth/human-code` accepts it as a bearer token. `flapboard auth browser` reads the file on the host and sends it there. Both are host-side human actions.
2. **HMAC signing key for browser-session cookies.** `humanSignature` uses it as the HMAC-SHA256 key for the `flapboard_human_session` cookie. The host-admin cookie is `v1.<unix>.<hmac>`, and a named consumer cookie is `v2.<unix>.<name>.<hmac>`. A cookie is valid only if its HMAC verifies against the current `human.token`.

It is not a client API token. Keep it on the host. Never mount it into a jail or copy it to a remote client.

**Rotation impact.** `human.token` is read once at startup. Rotating it does three things:

- Every existing `flapboard_human_session` browser cookie (both v1 and v2) stops verifying after the hub restarts. Each browser must sign in again with `flapboard auth browser`.
- Unredeemed human-code links are lost on restart, because codes are held in memory.
- It does **not** affect bearer tokens or the `flapboard_web_token` cookie. The web-login cookie stores the bearer token value, so rotating a per-project bearer token invalidates that cookie only for that token.

Check the mode:

```bash
ls -l ~/.config/flapboard/human.token    # expect -rw------- (0600)
chmod 0600 ~/.config/flapboard/human.token
```

### Minting and rotating token files

Create each token file under a new name with mode `0600`. The format is `fb_` followed by 64 hex characters (32 random bytes), matching `flapboard init`:

```bash
cd ~/.config/flapboard
umask 077
printf 'fb_%s\n' "$(openssl rand -hex 32)" > beacon-cli.token
chmod 0600 beacon-cli.token
```

Rules:

- **Do not overwrite a live token file in place** (for example `mv new beacon-cli.token`). The hub caches token values at startup, while clients reread their token files, so the two sides disagree until the hub restarts.
- **Use a new filename.** Add a second `tokens:` entry, restart the hub, move the clients, then remove the old entry and restart again. Section 5 gives the steps.
- Back up `config.yaml` before each edit: `cp ~/.config/flapboard/config.yaml ~/.config/flapboard/config.yaml.$(date +%Y%m%d%H%M%S).bak`.

## 3. Zero-downtime rollout order

`default` and the per-project tokens are valid at the same time. Keep `default` in `config.yaml` until every caller is verified on its own token. A hub restart is brief, and no client needs a new credential until its own cutover step.

### Step 0: inventory every `hub:default` caller

List every consumer and how it supplies its token: `FLAPBOARD_TOKEN`, `--token`, `FLAPBOARD_TOKEN_FILE`, the sibling `~/.config/flapboard/token` fallback, the `config.yaml` fallback, or a `yolo-jail` grant `token_file`. Include host shells and scripts on `matt-desktop`, the `yolo-jail` grants, and `hs-mbp`.

Back up before changing anything:

```bash
cp ~/.config/flapboard/config.yaml ~/.config/flapboard/config.yaml.pre-migration.bak
cp ~/.config/flapboard/token ~/.config/flapboard/token.pre-migration.bak
```

### Step 1: mint per-project token files

Create one `0600` file per project with distinct names such as `beacon-cli.token` (section 2). Do not reuse or move `token`.

### Step 2: add scoped entries next to `default`

```yaml
tokens:
  - name: default
    file: token
  - name: beacon-cli
    file: beacon-cli.token
    project: beacon-cli
```

### Step 3: restart the hub and verify the new principal

```bash
systemctl --user restart flapboard   # unit from contrib/flapboard.service
env -u FLAPBOARD_TOKEN -u FLAPBOARD_AUTH FLAPBOARD_TOKEN_FILE=~/.config/flapboard/beacon-cli.token \
  flapboard policy rules --url "$HUB_URL" | head -1
# principal: project:beacon-cli (kind=project, is_human=false)
```

Do not pass `--token` here. It overrides the file, so the check would prove nothing about the file.

### Step 4: migrate remote clients (`hs-mbp`)

Copy the new file over a secure channel and keep mode `0600`:

```bash
scp matt-desktop:.config/flapboard/beacon-cli.token ~/.config/flapboard/beacon-cli.token
chmod 0600 ~/.config/flapboard/beacon-cli.token
```

On `hs-mbp`, unset `FLAPBOARD_TOKEN` (it overrides the token file) and `FLAPBOARD_AUTH` (`proxy` mode sends no bearer token at all), then point `FLAPBOARD_TOKEN_FILE` at the new file. Start a new shell so earlier exports do not linger:

```bash
unset FLAPBOARD_TOKEN FLAPBOARD_AUTH
export FLAPBOARD_TOKEN_FILE=~/.config/flapboard/beacon-cli.token
flapboard doctor --client
flapboard policy rules | head -1     # principal: project:beacon-cli (kind=project, is_human=false)
```

`resolveClientAuth` checks, in order: `FLAPBOARD_AUTH=proxy` (returns with no token), `--token`, `FLAPBOARD_TOKEN`, `FLAPBOARD_TOKEN_FILE`, then fallbacks. If `FLAPBOARD_TOKEN_FILE` is missing or empty, the client falls back to the sibling `~/.config/flapboard/token`, then to the first token in the client's `config.yaml`. The fallback prints a `warning:` on stderr. A fallback can resolve to `hub:default` without an error, so check the principal line and stderr every time.

### Step 5: migrate `yolo-jail` workspaces

The host grant's `token_file` is host-owned and applies to the whole grant. With the pack as documented in the README:

```toml
# ~/.config/yolo-jail/config.toml (host, user scope)
[allow."mschulkind-oss/flapboard"]
url = "http://127.0.0.1:8311"
token_file = "~/.config/flapboard/beacon-cli.token"
on_request = ["read"]
```

Set `allowed_methods = ["GET", "HEAD"]` in that table for a read-only client. The workspace requests the grant in its `yolo-jail.toml` (`[requests."mschulkind-oss/flapboard"]` with `read = true`), and the launcher approval flow must approve it.

For a single shared host grant serving multiple workspaces, point `token_file` at a `kind: proxy` token and follow [Per-workspace identity through a proxy token](#per-workspace-identity-through-a-proxy-token) (full contract in [Per-token proxy identity](per-token-proxy-scope.md)). After migrating, test a fresh, isolated workspace with the grant approved and no `FLAPBOARD_URL`, `FLAPBOARD_TOKEN`, or `FLAPBOARD_TOKEN_FILE` overrides. Confirm the proxy started, then run `flapboard policy rules | head -1` from the jail. It should report `project:<workspace>`.

### Step 6: confirm no caller still uses `hub:default`

Run `flapboard policy rules | head -1` from every item in the Step 0 inventory. Each must report a `project:` principal. Include `matt-desktop` shells, scripts, and remote clients. This inventory is the only check for unknown callers.

### Step 7: retire `default`

Remove the `default` entry, leave the `default` file in place for now, and restart:

```yaml
tokens:
  - name: beacon-cli
    file: beacon-cli.token
    project: beacon-cli
```

```bash
systemctl --user restart flapboard
env -u FLAPBOARD_TOKEN -u FLAPBOARD_AUTH FLAPBOARD_TOKEN_FILE=~/.config/flapboard/token \
  flapboard policy rules --url "$HUB_URL" | head -1          # expect: 401 unauthorized
env -u FLAPBOARD_TOKEN -u FLAPBOARD_AUTH FLAPBOARD_TOKEN_FILE=~/.config/flapboard/beacon-cli.token \
  flapboard policy rules --url "$HUB_URL" | head -1          # expect: principal: project:beacon-cli
```

Archive or delete the `token` file only after both checks pass and after a waiting period you choose. The sibling `token` file is also a client fallback (Step 4). Once `default` is removed, a client that falls back to `token` gets `401`. That is the intended result, but confirm it with the Step 6 inventory first.

### Rollback

- Before Step 7: restore `config.yaml.pre-migration.bak` and restart.
- After Step 7: restore `config.yaml` from the Step 0 backup, restore `token` from `token.pre-migration.bak` if it was removed, and restart. Keep that backup until the waiting period ends.
- Clients roll back by restoring their previous `FLAPBOARD_TOKEN_FILE` value, or by unsetting it so the sibling `token` file is used.

## 4. Verification commands

Every direct-token command clears `FLAPBOARD_TOKEN` and `FLAPBOARD_AUTH`, and sets `FLAPBOARD_TOKEN_FILE` explicitly. `FLAPBOARD_AUTH=proxy` is checked before the token file, so an inherited proxy setting would bypass the file under test.

```bash
# Principal for one token, resolved by the hub
env -u FLAPBOARD_TOKEN -u FLAPBOARD_AUTH FLAPBOARD_TOKEN_FILE=~/.config/flapboard/beacon-cli.token \
  flapboard policy rules --url "$HUB_URL" --json | jq -r .principal.id

# Client resolver check, with fallbacks visible on stderr
env -u FLAPBOARD_TOKEN -u FLAPBOARD_AUTH FLAPBOARD_TOKEN_FILE=~/.config/flapboard/beacon-cli.token \
  flapboard doctor --client

# Scope check: a project filter outside the token's bound projects returns 403 project_out_of_scope
env -u FLAPBOARD_TOKEN -u FLAPBOARD_AUTH FLAPBOARD_TOKEN_FILE=~/.config/flapboard/beacon-cli.token \
  flapboard policy rules --url "$HUB_URL" --project orbit-ui
```

`flapboard policy rules --project <slug>` filters the rules list. It does not change the principal.

### Per-workspace identity through a proxy token

A `kind: proxy` entry in `config.yaml` is the one token for the `yolo-jail` proxy (full
contract in [Per-token proxy identity](per-token-proxy-scope.md)). The
proxy requires an `X-Caller-Project` header and acts as `project:<caller>` with hub-level
reach. The pack injects `X-Caller-Project` and `X-Actor` from `{workspace_name}` through
`[http_proxy.inject_headers]`. A proxy token refuses a request without a valid caller
with `403`. An optional `project`/`projects` cap limits which slugs it may assert. `jail`,
`bindings`, and `allow_cross_project_file` cannot be combined with `kind: proxy`.

Rollout (each step keeps old and new pieces working together):

1. Deploy the daemon that understands `kind: proxy`.
2. Add the `kind: proxy` entry to `config.yaml`. Keep the token each grant uses today.
3. Before any grant switches its `token_file` to the proxy token, verify the injecting pack
   revision on the host launcher from a test workspace:
   - Confirm the launcher expands `{workspace_name}` to the workspace slug.
   - Confirm whether the launcher replaces or preserves a client-sent `X-Actor`. If it
     replaces it, the hub gets the canonical workspace actor. If it preserves it, the hub
     refuses any actor outside `project:<caller>` with `403`.
4. Roll out the pack revision that injects the headers while each grant still uses its
   current token. This is safe when the current token is unscoped (the hub ignores
   `X-Caller-Project` and records `X-Actor` as the writer) or bound to the workspace's own
   project. A grant whose bound token does not cover every workspace using it refuses the
   injected `X-Actor` with `403`. For such a grant, switch the pack revision and the
   grant's `token_file` in the same change, after step 3.
5. When every workspace on a grant runs the injecting revision, point that grant's
   `token_file` at the proxy token. Keep the old token in `config.yaml` until nothing uses
   it and through the rollback window.

A proxy token refuses a request without `X-Caller-Project`, so no workspace may use it
before its pack revision injects that header.

Rollback mirrors the rollout for each grant:

- A grant whose old token is unscoped, or bound to each of its workspaces' own projects,
  points `token_file` back at the old token first, then downgrades the pack.
- A grant that switched pack and token in the same change (step 4) reverts both together.
  Its old token would refuse the injected `X-Actor` while the injecting pack is active.
- To roll back the daemon, first revert every grant this way, then remove the proxy entry
  from `config.yaml`, then downgrade the daemon.
- Never drop the cap from a proxy entry that is still in use. A daemon that understands
  `kind: proxy` would then let the proxy assert workspace slugs the operator excluded.

Retire the proxy entry before a downgrade because an older daemon misreads it. That daemon
ignores `kind: proxy` and `X-Caller-Project`. A proxy entry without a cap would act as an
unscoped `hub:<name>` token. A proxy entry with a cap would be read as a project-bound
token, and requests outside the cap would get `403`.

## 5. Rotating a live per-project token

Use this procedure for a project token that is already live. It is separate from Step 7 (retiring `default`).

1. Mint a new file under a new name, for example `beacon-cli-v2.token` (mode `0600`). Do not write over `beacon-cli.token`.
2. Add a second entry with a distinct `name`, keeping the old one:

   ```yaml
   tokens:
     - name: beacon-cli
       file: beacon-cli.token
       project: beacon-cli
     - name: beacon-cli-v2
       file: beacon-cli-v2.token
       project: beacon-cli
   ```

3. Restart the hub. Confirm both files resolve to `project:beacon-cli`.
4. Move each client to `beacon-cli-v2.token` (Steps 4 and 5) and verify each one.
5. Remove the old `beacon-cli` entry and restart. Confirm `beacon-cli.token` now returns `401` and `beacon-cli-v2.token` still works.
6. Archive or delete `beacon-cli.token` only after step 5 passes.

The principal stays `project:beacon-cli` across a rotation, because it comes from the bound project and not the token name.

## 6. Open decisions for the owner

This guide does not settle these. Each needs an owner decision.

1. **Which projects each client receives.** Should `hs-mbp` get one per-project token or a multi-project token? A multi-project token's principal is its first bound project. Options: one token per project, or one multi-project token per client.
2. **Whether `hub:default` is retired or kept.** Options: (a) remove it and keep only per-project tokens; (b) keep an unscoped break-glass token, governed separately, since it has full hub access.
3. **Whether any token gets `allow_cross_project_file: true`.** It widens filing scope. Options: keep the default `false`, or enable it for a named token after review.
4. **How `yolo-jail` selects a per-workspace identity (resolved).** Settled by `kind: proxy` tokens with `X-Caller-Project` and `X-Actor` header injection in `loopholes/flapboard/loophole.toml` — see [Per-token proxy identity](per-token-proxy-scope.md) and [Per-workspace identity through a proxy token](#per-workspace-identity-through-a-proxy-token). Separate per-jail token files remain unnecessary unless an operator wants one host grant per project.

Related: [Per-token proxy identity](per-token-proxy-scope.md), [Host and jail client authentication](client-auth-without-token-file.md), and the [README `tokens:` example](../../README.md#1-initialize-and-run-the-host-daemon).

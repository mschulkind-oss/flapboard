# Policy bindings: approved `(project, role)` pairs

Reference for tokens that carry approved `(project, role)` bindings (plan item tg-2, design decision D-PE7 in [`docs/design/policy-and-external-lifecycle.md`](../design/policy-and-external-lifecycle.md)).

## Roles

| Role | Grants on its own project |
| --- | --- |
| `viewer` | discover, read tickets, docs, roadmap |
| `reporter` | viewer grants, plus `ticket:file`, `ticket:comment`, `policy:propose` |
| `maintainer` | reporter grants, plus `ticket:update`, `ticket:move`, roadmap/doc sync, and gate actions |

Roles are canonical and validated fail-closed: an empty or unknown role is rejected, never defaulted.

## Configuration

Bindings live on `tokens:` entries in the host-only `config.yaml` (mode `0600`):

```yaml
tokens:
  - name: reviewer-bot
    file: /etc/flapboard/reviewer-bot.token
    bindings:
      - project: alpha
        role: reporter
      - project: beta
        role: viewer
```

- `name` is required when `bindings:` is set.
- Each `project` must be an adopted, valid slug; each `role` must be `viewer`, `reporter`, or `maintainer`.
- Identical pairs are deduplicated and the list is sorted by `(project, role)`.
- Legacy `project`/`projects` tokens without `bindings:` are unchanged.
- If a token sets both legacy `project`/`projects` and `bindings:`, the legacy list is a narrowing cap: only bindings whose project is in the legacy list survive. An empty intersection fails validation, so adding `bindings:` never widens an existing scope.

Bindings are approved by a host operator editing `config.yaml`, or by an agent submitting a policy proposal to `/outbox` for human approval. Nothing is inferred from Git, working directories, or `X-Actor`.

## Identity

A binding token's authoritative principal is `participant:<token name>` (kind `participant`). It is never the first bound project.

`X-Actor` is informational only. It can never choose or widen authority:

- Omitted on a binding token: the server sets `X-Actor` to `participant:<name>`.
- `participant:<name>` (the token's own name), `jail:<jail>` (the token's own jail), or a bound `project:<slug>[/...]` are accepted.
- Any other value is rejected with `403 project_out_of_scope`.

## Enforcement

A trusted `X-Scope-Project` narrows bindings to that project. If nothing matches, the principal fails closed.

Write routes evaluate their action against the authoritative principal, using the target project (and for ticket routes, the ticket's project):

| Route | Action |
| --- | --- |
| `POST /v1/tickets` | `ticket:file` |
| `POST /v1/tickets/{id}/comments` | `ticket:comment` |
| `PATCH /v1/tickets/{id}`, `PATCH /v1/tickets/{id}/comments/{cid}` | `ticket:update` |
| `POST /v1/tickets/{id}/move` | `ticket:move` on the source and on the destination project |
| `POST /v1/projects`, `PATCH /v1/projects/{slug}` | `ticket:update` on the project |

Ordering: the existing token scope check runs first, then the ticket is resolved. A missing ticket returns `404` before any policy decision. A denial returns `403` with:

- `human_approval_required` when the winning effect is `require_human`, or
- `policy_denied` otherwise.

Legacy (non-binding) tokens keep their existing checks and are not evaluated by this policy path.

## Evaluation

Each `(project, role)` pair is evaluated independently against `(action, resource)`. A pair grants only on its own project. Precedence:

1. Explicit `deny`/`forbid` rules always win.
2. Explicit or built-in `require_human` wins over `allow`.
3. Any explicit `allow` or matching per-pair grant allows.
4. Otherwise default-deny (`origin: default`).

Explicit rules may use `binding:<project>:<role>` and `role:<role>` selectors. Both match only when the target project equals the binding's project.

## Explain and audit

- `flapboard policy explain` prints `bindings:` for the principal, plus `participant:` and `binding:` for the decision.
- `flapboard policy rules` prints the principal's `bindings:`.
- A matched explain rule carries `binding=<project>:<role>` when a per-pair selector decided it.
- Request logs record `participant` (authoritative) and `binding` (the deciding pair) separately from `actor` (informational `X-Actor`).

## Two-phase rollout and rollback

Pre-`tg-2` daemons decode `config.yaml` without rejecting unknown fields and silently ignore `bindings:`. Under such a daemon:

- a `bindings:`-only entry decodes as unscoped, widening project authority, and
- a combined `project`/`projects` + `bindings:` entry ignores `viewer`/`reporter` restrictions, widening action authority.

Therefore:

1. **Bridge release.** Deploy the `tg-2`+ daemon first, keeping `config.yaml` free of `bindings:` entries. Rolling back to a pre-`tg-2` daemon then preserves identical authority.
2. **Post-bridge activation.** Add `bindings:` entries only after rollback to pre-`tg-2` is retired. If an emergency rollback is ever needed, remove or revoke **every** token entry containing `bindings:` before starting the older daemon.

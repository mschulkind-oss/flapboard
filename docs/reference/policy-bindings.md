# Policy bindings: approved `(project, role)` pairs

Reference for tokens that carry approved `(project, role)` bindings (plan item tg-2, design decision D-PE7 in [`docs/reference/policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md)).

## Roles

| Role | Grants on its own project |
| --- | --- |
| `viewer` | discover, read tickets, docs, roadmap |
| `reporter` | viewer grants, plus `ticket:file`, `ticket:comment`, `ticket:subscribe` (on the subscriber's own project), `policy:propose` |
| `maintainer` | reporter grants, plus `ticket:update`, `ticket:move`, roadmap/doc sync, and gate actions |

The `reporter` role also grants `request:maintain` (see [Request maintenance](#request-maintenance)); `maintainer` inherits it.

`gate:triage` is a `maintainer` grant on the ticket's project. It authorizes `flapboard policy triage-complete` (`POST /v1/tickets/{id}/triage-complete`) and `flapboard policy verify-defect`. A `viewer` or `reporter` binding receives `403 policy_denied`, and an unbound or out-of-scope ticket returns `404`. Triage completion routes the ticket by `gate:build`: `allow` moves it to `building`, `require_human` moves it to `awaiting_build_approval` for a host human in `/outbox`, and `deny` leaves it in investigation with a `409 triage_denied` response and no write. See [§4.5 of the policy reference](./policy-and-external-lifecycle.md#45-triage-completion-shipped-triage-routing).

`flapboard policy request-judgment` (`POST /v1/tickets/{id}/judgment-requests`) needs no role grant beyond reading the ticket. Poller, bridge, anonymous, and consumer principals are refused with `policy_denied`, and the request never grants a gate. Approving a request is a host-cookie action on `/outbox`. See [§4.6 of the policy reference](./policy-and-external-lifecycle.md#46-human-judgment-requests-shipped).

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
| `POST /v1/branch-events` | `ticket:update` on the project (records a `branch.updated` event; creates no ticket — see [`branch-change-watch-events.md`](./branch-change-watch-events.md)) |
| `POST /v1/release-events` | `ticket:update` on the project (records a `tag.created` or `release.published` event; creates no ticket; see [the release and tag design](../design/release-and-tag-watch-events.md)) |

Ordering: the existing token scope check runs first, then the ticket is resolved. A missing ticket returns `404` before any policy decision. A denial returns `403` with:

- `human_approval_required` when the winning effect is `require_human`, or
- `policy_denied` otherwise.

Legacy (non-binding) tokens keep their existing checks and are not evaluated by this policy path.

For how `GET /v1/projects?can_file=true` reuses `POST /v1/tickets`'s `ticket:file` authorization predicate for CLI pre-file routing suggestions, see [`inbox-routing-suggestions-filter.md`](./inbox-routing-suggestions-filter.md).

## Evaluation

Each `(project, role)` pair is evaluated independently against `(action, resource)`. A pair grants only on its own project. Precedence:

1. Explicit `deny`/`forbid` rules always win.
2. Explicit or built-in `require_human` wins over `allow`.
3. Any explicit `allow` or matching per-pair grant allows.
4. Otherwise default-deny (`origin: default`).

Explicit rules may use `binding:<project>:<role>` and `role:<role>` selectors. Both match only when the target project equals the binding's project.

## Request maintenance

`request:maintain` lets a requester maintain their own human request (see [`human-requests.md`](./ticket-dependency-graphs/human-requests.md#request-maintenance-requestmaintain)).

- **Eligibility gate:** the action is granted only by a `reporter` or `maintainer` pair on the ticket's project, for a principal whose ID equals a non-empty `Resource.Requester`. Without such a pair, or with an empty or different requester, the request is refused before any rule effect is weighed. This includes a `require_human` match for a principal with `IsHuman` set.
- **Rules:** no `allow` rule, whatever action it names (`request:maintain`, `ticket:update` or `*`), and no built-in default grants it. A `deny` rule, or a `require_human` rule, naming `ticket:update` also constrains `request:maintain`. A `deny` or `require_human` rule naming `request:maintain` directly works the same way.
- **Precedence after eligibility:** an eligible request follows the usual order. A winning `deny` refuses it. A winning `require_human` refuses it unless the principal has `IsHuman` set.
- **Alias:** `maintain_request` normalizes to `request:maintain`.
- **HTTP fallback (`PATCH /v1/tickets/{id}`):** `enforceUpdateTicketPolicy` tries `ticket:update` first and falls back to `request:maintain` (with `Resource.Requester` set to the ticket's requester) only after `ticket:update` refuses. The fallback applies only when the caller is a binding principal whose ID equals the ticket's requester, the body has at least one top-level key, and every present top-level body key is a request field (`title`, `slug`, `body`, `status`, `priority`, `severity`, `add_labels`, `remove_labels`, `add_topics`, `remove_topics`).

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

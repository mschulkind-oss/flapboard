# External contribution action defaults

Three settings decide what happens to an untrusted external (for example GitHub) contribution. Each publication action (`gate:publish`, `gate:reply`, `gate:close_external`, `gate:pr_*`) stays independent of these settings.

## Settings

| Setting | Values (first is the built-in default) | Rule IDs and outcome |
| --- | --- | --- |
| `consider` | `allow`, `hold` | `allow` admits the item for consideration (`default:consider`, allow). It grants no build or design authority. `hold` quarantines it for human admission (`default:gate1-quarantine`, require_human). |
| `repair` | `verified`, `label`, `ask` | `verified`: a scoped repair is allowed only with a recorded defect verification (`verified-defect:<kind>`, allow); without one it is denied (`default:gate3-unverified`, deny, with a remedy). `label`: allowed for kinds in `auto_build_kinds` (`auto-build-kind:<kind>`, allow). `ask`: requires human approval (`default:gate3-repair-ask`, require_human). |
| `design` | `ask`, `allow` | `allow` lets design work on an untrusted item proceed (`default:design-allow`, allow). `ask` requires human judgment (`default:design-ask`, require_human). A defect verification never permits design. |

Values outside these lists are rejected at config load. A decision on an invalid stored value is a deny with an `invalid-setting:external_defaults.<key>` rule ID and never falls back to a lower source.

## Where values come from

Resolution order, first match wins:

1. The project sidecar `external-defaults.yaml` in the project's store directory.
2. The hub `config.yaml` `policy.external_defaults`.
3. The built-in default (`consider: allow`, `repair: verified`, `design: ask`).

`policy.external_defaults` in `project.yaml` is not honored. `flapboard policy rules` shows the effective values as `external_defaults:`, and each decision reports its `origin` (`default`, `config.yaml`, or the project sidecar) so that `flapboard policy explain` and actual outcomes agree.

```yaml
# config.yaml (host-only)
policy:
  external_defaults:
    consider: hold
    repair: verified
    design: ask
```

No code change is needed to change a default.

## Defect verification

A defect counts as verified only when the hub holds a recorded attestation in `<store>/<project>/<ID>-<slug>/defect-verification.md`. An author's label, the ticket kind, or text in the body does not count.

Token declarations in host-only `config.yaml` (`tokens:` entries):

- `defect_verifier: true` lets the token record attestations.
- `external_identities: [github:alice]` lists the token holder's own external accounts, so the hub can refuse a token that verifies its own contribution.

Recording a verification (`POST /v1/tickets/{id}/defect-verification` with `{"expected_behavior": "...", "reproduction": "..."}`) requires bearer auth, a ticket in the token's scope, and `gate:triage`. The hub then applies these checks in order:

1. Principal kind `poller`, `bridge`, `anonymous` or `consumer`: `409 verification_not_independent`.
2. A token without `defect_verifier: true`: `403 policy_denied`.
3. No contribution author key (a non-GitHub source, or an empty `context.author`): `409 verification_not_independent`.
4. The author key is listed in the token's `external_identities`: `409 verification_not_independent`.

Both text fields are required and each is capped at `model.MaxBodyBytes` (256 KiB) after JSON decoding. The raw request body may be up to about 12 times that, so JSON escapes do not push valid fields over the limit. Oversized fields return `400`.

- `DELETE /v1/tickets/{id}/defect-verification` clears the record (`204`), with the same checks.
- CLI: `flapboard policy verify-defect <ticket> --expected <text> --reproduction <text> [--json]`, and `--clear` to remove the record.
- Events: `ticket.defect_verified` and `ticket.defect_verification_cleared`, carrying `verified_by` but not the text.
- Importers (GitHub sync, comment import, bridge apply) never write or clear the record. Ticket updates, comments, lifecycle transitions, external refresh, moves, slug renames, and `flapboard reindex` leave it unchanged.

## Explain and hypothetical queries

- `flapboard policy explain --design-approved` (without `--ticket`) and `GET /v1/policy/explain?design_approved=true` ask a hypothetical question with design judgment assumed approved. The flag is ignored when `--ticket` is given. Approved design judgment is canonical (see [§4.6](./policy-and-external-lifecycle.md#46-human-judgment-requests-shipped)) and grants `gate:design` only.
- `flapboard policy explain --ticket <ID>` and `GET /v1/policy/explain?ticket=<ID>` evaluate only the ticket's canonical attributes: project, kind, provenance, trust, sensitivity, source reference, visibility, target boundary, audience tags, the contribution author, and `defect_verified` from the canonical `defect-verification.md` record. This matches intake.
- When a ticket is given, every resource query parameter is ignored: `project`, `kind`, `provenance`, `trust`, `sensitivity`, `author`, `github_author`, `defect_verified`, `visibility`, `boundary`, `target_boundary`, `audience`, and `audience_tags`. A query cannot change the defaults or forge a trusted-author allow.
- Without a ticket, the resource query parameters above answer a hypothetical question. `?defect_verified=true|false` is accepted only there, and a malformed value returns `400`.

## Legacy holds

A quarantined external ticket is released on refresh or startup promotion only when the winning allow rule is a built-in `trusted-author:` match. `consider: allow` alone never releases a held ticket, and an explicit admit rule that wins does not release a legacy hold. Explicit holds, such as `require_human` or `deny` for `gate:admit`, keep working.

## Upgrade and rollback

- The settings, token fields, and sidecar are additive. Older binaries ignore `external_defaults` in `config.yaml`, `defect_verifier`, and `external_identities`, and they never read or rewrite `external-defaults.yaml` or `defect-verification.md`. Deploy the hub before workspace CLIs that use `verify-defect`.
- Rolling back the hub leaves the sidecar in place. An older binary ignores it and applies its kind-only build rule, so verified defects lose the scoped-repair allowance until the hub is upgraded again. The sidecar is not deleted by a rollback.
- To revert the defaults without code changes, remove `policy.external_defaults` from `config.yaml` (built-in values apply again) or set `consider: hold`, `repair: ask`, `design: ask`.

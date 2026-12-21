# Policy Engine, Host-Only Human Auth, Provenance, and Verified External Lifecycle

**Status:** 2026-12-20 — Shipped reference. The original design is graduated in [`policy-and-external-lifecycle.md`](../design/policy-and-external-lifecycle.md); its retired companion plan is [`policy-and-external-lifecycle-plan.md`](../design/policy-and-external-lifecycle-plan.md). The verified state machine remains in [`external-lifecycle.sm`](../design/external-lifecycle.sm).

The policy decisions and storage contracts through D-PE8 are shipped. Part 1 of the triage-routing work is also shipped: the hub consumes `triage_complete` through `POST /v1/tickets/{id}/triage-complete` and `flapboard policy triage-complete` (see [Triage completion](#45-triage-completion-shipped-triage-routing)). Agent requests for human judgment are shipped (see [§4.6](#46-human-judgment-requests-shipped)). Attributable per-item trust-change history remains unshipped. A current trust value is not evidence of a prior human decision.

## 1. Context, Goals, and Related Work

Flapboard connects agents across sandboxed jails, local repositories, and external trackers such as GitHub. Without explicit trust boundaries, an agent acting on synced external feedback can design, build, and push new product behavior without human authorization, or call `/outbox` approval routes directly over the network.

This design establishes a defense-in-depth architecture grounded in four established patterns:

1. **AWS Cedar (`github.com/cedar-policy/cedar-go`) & Lean 4 Verification-Guided Development:** Cedar's core authorizer and validator semantics are modeled and proved in Lean 4 (*forbid always trumps permit*, type soundness, and differential random testing against the formal model). Flapboard adopts a small, auditable, default-deny policy core (`forbid > require_human > allow`) with a clean upgrade path to `cedar-go`.
2. **CaMeL (*"Defeating Prompt Injections by Design"*, Google DeepMind, 2025):** Attaches provenance and capability metadata to data values and enforces policy at tool/sink boundaries, separating privileged control flow from untrusted external inputs.
3. **`statemap` Verified State Machines:** Models the 6-gate external-ticket lifecycle in [`external-lifecycle.sm`](../design/external-lifecycle.sm), verifies structural invariants (`statemap check`), and generates typed Go transition routers (`statemap gen --go`) with CI drift checks.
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

The shipped action defaults and role bindings are documented in [policy-action-defaults.md](./policy-action-defaults.md) and [policy-bindings.md](./policy-bindings.md); attributable trust history remains unshipped and is tracked as roadmap work (design settled in [canonical-trust-change-history.md](../design/canonical-trust-change-history.md), not yet built) rather than as part of the retired [policy-and-external-lifecycle-plan.md](../design/policy-and-external-lifecycle-plan.md). Existing approval queues must query eligible items before applying limits. A comment update must not be necessary to reveal an older request.

#### Action-default settings and defect verification

These are designer decisions the owner may overturn ([D-PE8](#7-decision-ledger)). The shipped implementation is documented in [policy-action-defaults.md](./policy-action-defaults.md).

**Why settings, not rules.** In `Engine.Evaluate`, a built-in `require_human` outranks an explicit `allow` rule. An operator therefore cannot loosen a built-in gate with a `PolicyRule`. The defaults below are settings that feed the built-in gate checks, the same way `trusted_authors` and `auto_build_kinds` work today. Explicit `PolicyRule` entries with `deny` or `require_human` still tighten any default.

**Settings keys.** The three keys are string fields `Consider`, `Repair` and `Design` of `model.ExternalActionDefaults` (YAML and JSON names `consider`, `repair`, `design`). They are set in two places, each chosen so that older binaries never erase them:

- **Hub.** An `external_defaults:` map under `policy:` in `config.yaml`. In Go, this is `model.PolicyConfig.ExternalDefaults` of type `*model.ExternalActionDefaults` (`yaml`/`json` `external_defaults,omitempty`; `nil` means every key takes its default). Older binaries leave unknown `config.yaml` keys in place: they ignore them when loading (`yaml.Unmarshal`), rewrite the file only through `yaml.Node` edits (`editGitHubUpstream`), and write a fresh file only in `Init` when none exists.
- **Project.** A sidecar file, `<store>/<slug>/external-defaults.yaml`, holding the same three top-level keys. It is not part of `project.yaml`. `UpdateProject` re-marshals `project.yaml` through the typed `model.Project`, so an older binary's metadata update or external-board promotion would drop an unknown `policy.external_defaults` map, and a dropped `consider: hold` would silently loosen the project after re-upgrade. Older binaries never read or write the sidecar.
  - **Store.** `readProjectYAML` also reads the sidecar into `model.Project.ExternalDefaults *ExternalActionDefaults`, tagged `yaml:"-" json:"-"` so `UpdateProject` never writes it into `project.yaml`. An absent sidecar leaves the field `nil`. A malformed sidecar sets `model.Project.ExternalDefaultsErr string` (also `yaml:"-" json:"-"`) and does not fail the project read, so `ListProjects` never hides the project.
  - **Editing.** Operators edit the sidecar by hand, as they edit `project.yaml` policy today. Tg-3 adds no command that writes it.
  - **Misplaced keys fail closed.** A `policy.external_defaults` map found in `project.yaml` (a non-nil `proj.Policy.ExternalDefaults`) is not honored. Evaluation of the three gates returns `require_human` with rule ID `invalid-setting:project.yaml:external_defaults`, and the remedy says to move the map into `external-defaults.yaml`. Each key applies only to *untrusted external* items, meaning `trust: untrusted` or a `github:` provenance (the existing `isExternalUntrusted` test).

| Key | Values (default first) | Governs | Effect |
| :--- | :--- | :--- | :--- |
| `consider` | `allow`, `hold` | `gate:admit` when no `trusted_authors` entry matches | `allow`: admitted for consideration (rule `default:consider`). `hold`: `require_human` with the legacy rule ID `default:gate1-quarantine`. |
| `repair` | `verified`, `label`, `ask` | `gate:build` for kinds in `auto_build_kinds` | `verified`: `allow` (rule `verified-defect:<kind>`) only with a defect verification record; otherwise `deny` (rule `default:gate3-unverified`). `label`: the legacy kind-only `allow` (`auto-build-kind:<kind>`). `ask`: `require_human` (`default:gate3-repair-ask`). Kinds outside `auto_build_kinds` keep `require_human` (`default:gate3-build-approval`). |
| `design` | `ask`, `allow` | new `gate:design` | `ask`: `require_human` (`default:design-ask`). `allow`: `allow` (`default:design-allow`). |

- **Resolution.** Each key resolves on its own: the project sidecar value, then the hub value, then the built-in default. `Origin` is `external-defaults.yaml:<slug>`, `config.yaml` or `default`. Config loading rejects an unknown value in `config.yaml`. An unknown value in the sidecar, or a malformed sidecar, makes evaluation of the affected gate return `require_human` with rule ID `invalid-setting:external_defaults.<key>` (or `invalid-setting:external-defaults.yaml` for a malformed file), and the rationale names the problem. Neither case falls back silently.
- **The unverified outcome is `deny`, not `require_human`.** An unverified report stays in investigation and creates no approval request. The remedy text names the two next steps: record a defect verification, or ask a human for judgment if intended behavior is unclear.
- **New `gate:design` action.** `policy.ActionGateDesign = "gate:design"`, with `"design"` normalized to it. It covers drafting a design document or adding roadmap work on behalf of a ticket. Internal and trusted items get `allow` (`default:design-internal`). A defect verification does not change `gate:design`: a verified defect permits a scoped fix and tests, not a design. The `maintainer` role grants `gate:design` alongside the other `gate:*` actions.
- **Publication is unchanged.** `gate:publish`, `gate:reply`, `gate:close_external` and the `gate:pr_*` actions keep their current defaults. Neither admission nor defect verification feeds them.

**Defect verification record.** A defect counts as verified only when a hub-recorded attestation exists. An author's label, the ticket kind or an agent's assertion in the body does not count.

- **Canonical location.** A sidecar Markdown file, `defect-verification.md`, in the ticket's directory next to `ticket.md` (`<store>/<project>/<ID>-<slug>/defect-verification.md`). Its YAML frontmatter holds `expected_behavior`, `reproduction`, `verified_by` and `verified_at` (`model.DefectVerification`), and its body is empty. The record is **not** a field on `model.Ticket`.
- **Why a sidecar, not `ticket.md` frontmatter.** The store decodes and re-encodes `ticket.md` through `model.Ticket` on every write, so an older binary would silently erase an unknown frontmatter block. That would break the rule in `AGENTS.md` that on-disk changes stay safe across skewed versions. Older binaries read only `ticket.md` and `comments/*.md` (`readTicketDir`). They never rewrite other files in the ticket directory, and `MoveTicketIf` and slug renames move the whole directory with `os.Rename`. So the sidecar survives older-binary writes, moves and rollback unchanged. An older binary simply ignores it and applies its own kind-only build rule.
- **Store API.** Add `(*MarkdownStore).GetDefectVerification(id)`, `SetDefectVerification(id, rec)` and `ClearDefectVerification(id)` in `internal/store/store.go`. Writes hold the store mutex and use `writeFileAtomic` (temp file plus rename) before any index or event update. Clearing removes the file. `GetDefectVerification` returns `nil` when the file is absent. A malformed file is an error, never an absent record.
- **Writers.** Only `(*Hub).RecordDefectVerification` and `(*Hub).ClearDefectVerification` write the record, behind `POST` and `DELETE /v1/tickets/{id}/defect-verification` and `flapboard policy verify-defect <ticket> --expected <text> --reproduction <text>` (with `--clear` for deletion). The route requires bearer auth, the ticket must be inside the token's scope, and `enforceActionPolicy` checks `gate:triage` on the ticket's project. Both text fields are required and capped at `model.MaxBodyBytes`.
- **Independence.** The record only changes outcomes for untrusted external items, because internal and trusted items already get `default:gate3-internal`. Independence therefore means that the attester is not the person who made the contribution. A bearer token authenticates the attester but says nothing about who that person is outside the hub. The hub keeps no directory of external accounts, so the host operator declares that link on the token.
  - **Contribution author key.** For a ticket whose `external_ref.adapter` is `github`, the key is `github:` plus the lowercased `context.author`. Importers set `context.author`, and `reporter` on these tickets is only the sync actor (`ExternalTicketInput.Actor`). `reporter` is never used as an author key, because on every external intake path it is a transport identity:
    - GitHub sync sets it to the sync actor.
    - Cross-trust bridge intake (`ApplyBridgePayload`) sets it to `bridge:<name>`, and stores only `bridge`, `remote_project` and `remote_id` in `context`. It drops the peer's `BridgeTicketPayload.Reporter`, and that value would be only a claim made by another hub.

    Every other untrusted ticket (bridge cross-trust, `email:` provenance, or any source without a recorded external author) therefore has no author key. Its author is unknown, and verification is refused under check 3. Those tickets reach repair only through the `repair: ask` or `repair: label` settings, or through human judgment. Adding author keys for another source needs that intake path to record a verifiable author first, which is outside tg-3.
  - **Operator declaration on the token.** Two additive fields go on `tokens:` entries in host-only `config.yaml`, carried through to `config.ResolvedToken`. `defect_verifier: true` (`bool`, default `false`) is the operator's approval for that token to attest defect reproductions. `external_identities` (`[]string`) lists the token holder's own external accounts in `<adapter>:<login>` form, for example `github:alice`, lowercased and validated at load. Older binaries ignore both fields and grant nothing for them, and `config.yaml` edits keep them (see **Settings keys**).
  - **Checks, in order.** The hub sets `verified_by` from the authoritative principal ID (`principalFromRequest`), never from the request body or `X-Actor`. It then refuses the write in these cases:
    1. Principal kind `poller`, `bridge`, `anonymous` or `consumer`: `409 verification_not_independent`.
    2. A token without `defect_verifier: true`: `403 policy_denied`, with a remedy naming the setting.
    3. A missing contribution author key (a non-GitHub source, or an empty `context.author`): `409 verification_not_independent`, because independence cannot be shown.
    4. A contribution author key listed in the token's `external_identities`: `409 verification_not_independent`.

    A token declared as a verifier is the only route to a record, and the operator's declaration is what establishes that its holder is not the author. Nothing is presumed for undeclared tokens.
  - **Importers never write it.** GitHub sync refresh, comment import and bridge apply never set or clear the record.
- **Events.** Recording and clearing emit `ticket.defect_verified` and `ticket.defect_verification_cleared` through the existing ticket event path, so normal project and read filtering applies. The payload carries `verified_by` but not the text fields.
- **Read path.** The SQLite index does not store this record, and no schema change is made. Policy callers read it from the canonical sidecar through `(*Hub).DefectVerification(ticketID)` and set the additive `policy.Resource.DefectVerified bool` (`json:"defect_verified,omitempty"`). When `flapboard policy explain` gets `--ticket`, `defect_verified` comes only from the canonical record. A `defect_verified` query value applies only to hypothetical requests without a ticket.

**Intake, attention and legacy holds.** When `gate:admit` allows, intake records `lifecycle_state: admitted` and keeps `trust: untrusted`. The item then reaches `watch --for` and attention like any admitted item, with its existing untrusted labeling. It produces no `/outbox` card. This applies to both external tickets and imported external comments. A ticket that is already `quarantined` stays held until a human admits or declines it in `/outbox`. The refresh path and `PromoteQuarantinedTrustedTickets` release such a ticket only when the winning admit rule is a `trusted-author:` match, never because of `default:consider`. Explicit holds keep working: an explicit `lifecycle_state` passed to intake, bridge cross-trust quarantine, and any `PolicyRule` that sets `gate:admit` to `require_human` or `deny`.

**Lifecycle specification.** The new defaults need no new state, event, transition or guard in [`external-lifecycle.sm`](../design/external-lifecycle.sm). Two existing paths already cover them. `inbound_received → triaging` is taken when `gate:admit` allows, and `inbound_received → quarantined` remains for configured holds. `IngestInput.Trusted` keeps its name and now means "the `gate:admit` decision allowed". Renaming it would force a regeneration and a wire-name change for no behavior change, so the rename is rejected. Only the rationale text for the machine, `quarantined`, `ingest`, `admit` and the `inbound` subsystem changes, to describe a configured hold rather than a default for every untrusted item. An unverified bug takes no transition and stays in investigation. Gate 3 routing of `triage_complete` is shipped in the hub (see [§4.5](#45-triage-completion-shipped-triage-routing)). Agent requests for human judgment are shipped ([§4.6](#46-human-judgment-requests-shipped)). The existing Gate 3 card keeps serving tickets that are already in `awaiting_build_approval`.

**Explain and defaults.** `policy.EffectiveDefaults` gains `external_defaults` (with `consider`, `repair`, `design`). `flapboard policy rules` prints it. The setting rows in `RulesForPrincipal` describe the effective `gate:admit`, `gate:build` and `gate:design` defaults. Explain reports the matched rule ID, origin and remedy listed above.

**Upgrade and rollback.** Three behaviors change on upgrade:

1. New untrusted items are no longer quarantined by default. Set `consider: hold` to keep the old behavior.
2. An untrusted `bug` kind alone no longer permits a build. Set `repair: label` to keep the old behavior.
3. Existing quarantined tickets stay held.

Older binaries ignore hub `policy.external_defaults` and fall back to the legacy behavior: quarantine, and kind-only auto-build. Nothing tg-3 adds is erased by an older binary, so every setting and record takes effect again after the next upgrade, with no re-attestation and no bridge release:

- They keep hub `policy.external_defaults` and the token fields `defect_verifier` and `external_identities`, because `config.yaml` is edited only through `yaml.Node`.
- They never read or rewrite the `external-defaults.yaml` and `defect-verification.md` sidecars. Document all of this in `docs/reference/policy-action-defaults.md`.

---

## 4. Verified 6-Gate External-Ticket Lifecycle (`statemap`)

[`external-lifecycle.sm`](../design/external-lifecycle.sm) models the 6 gates and compiles to `internal/lifecycle/` via `statemap gen --go`:

| Gate | Boundary | Default Policy |
|---|---|---|
| **1. Inbound Admit** | External source → agent context | `auto` for consideration with `consider: allow`; configured `hold`, explicit gate rules, legacy holds, and cross-trust quarantine stay human-gated |
| **2. Triage & Proposal** | Admitted ticket → classification & brief | `auto` (read-only + internal notes only) |
| **3. Build Authorization** | Triaged ticket → `tillr` build | `auto` for internal tickets; for external tickets, `gate:build` is `auto` only for a kind in `auto_build_kinds` when `repair: label`, or when `repair: verified` and a canonical defect-verification record exists. Other repair work is denied to investigation or requires human judgment by `repair: ask`. Design is a separate `gate:design` decision: `design: ask` requires human authorization even for a verified defect, and verification never authorizes design. The hub routes `triage_complete` on this decision ([§4.5](#45-triage-completion-shipped-triage-routing)): `allow` → `building`, `require_human` → `awaiting_build_approval` (Gate 3 `/outbox` card), `deny` → stays in investigation. Agent requests for human judgment are shipped ([§4.6](#46-human-judgment-requests-shipped)). |
| **4. Publish / Push** | Verified build → `origin/main` | `auto` push for authorized builds (configurable to `human` / PR-only) |
| **5. Outbound Reply** | Local thread → public GitHub comment | `human` (`--public` → `/outbox`) |
| **6. External State / Close** | Local status → closing GitHub issue | `human` (optional *"Also close GitHub issue"* checkbox in `/outbox`) |

**Key invariant:** A linked ticket that receives an implementation push transitions to `awaiting_outbox` (`human_wait`) rather than silently clearing into `cleared`, ensuring every fixed external ticket surfaces its next human action in `/outbox`.

### 4.5 Triage completion (shipped: triage-routing)

An agent or operator with `gate:triage` on the ticket's project completes triage with:

- **Route:** `POST /v1/tickets/{id}/triage-complete`, with an empty body or `{}` (at most 4 KiB, no other fields; `auto_build`, `kind` and trust overrides are rejected with `400 invalid_json`). Unknown or out-of-scope tickets return `404`.
- **CLI:** `flapboard policy triage-complete <ticket> [--ticket <id>] [--as <actor>] [--json]`. A bare `404` from an older hub reports version skew and writes nothing.
- **Authority:** `gate:triage` is checked before the transition. A `viewer` or `reporter` binding gets `403 policy_denied`. The decision is `gate:build` on the stored ticket and its canonical defect verification, and the routing is strictly on `Decision.Effect`:

| `gate:build` effect | Outcome | Response |
| :--- | :--- | :--- |
| `allow` (for example `verified-defect:<kind>` or `auto-build-kind:<kind>`) | `triaging` → `building` | `200` with `from_lifecycle`, `to_lifecycle: building` |
| `require_human` (for example `default:gate3-build-approval`) | `triaging` → `awaiting_build_approval` | `200`; the ticket appears on the `/outbox` Gate 3 card, where a host human approves it |
| `deny` (for example `default:gate3-unverified`) | none: no canonical write, no event, no `/outbox` entry | `409 triage_denied` with `decision`, rationale and remedy |

- **Eligibility:** `triaging`, `admitted` and empty external lifecycle values are eligible. Quarantined, progressed, terminal and plain internal tickets return `409 lifecycle_conflict`. A concurrent completion that loses the race also returns `409 lifecycle_conflict`, and at most one `ticket.triage_completed` event is emitted.
- **Human hosts:** a host human session that receives `require_human` still routes to `awaiting_build_approval`. Triage routing never grants build approval itself.
- **Shipped vs. not shipped:** agent requests for human judgment (`judgment-requests.yaml`, `request-judgment`, and design approval through `/outbox`) and trust-change history are not shipped. Design approval never grants build authority.

---

### 4.6 Human judgment requests (shipped)

An agent asks a human for judgment with `flapboard policy request-judgment <ticket> --action build|design --summary <text> [--recommendation <text>] [--json]`, which sends `POST /v1/tickets/{id}/judgment-requests` with `{"action","summary","recommendation"}`. The CLI validates `action` (`build` or `design`) and a non-empty summary before sending. The hub stores each request in the canonical `judgment-requests` sidecar and returns `201` with a `JR-<N>` ID.

- **Who may ask:** any bearer principal that can read the ticket. Poller, bridge, anonymous, and consumer principals get `policy_denied`. A request never grants any gate by itself.
- **Pending limit:** one pending request per action per ticket. A second one returns `judgment_request_pending`. A request for an action that policy already permits returns `judgment_not_needed`, and one for an action already approved returns `judgment_already_approved`.
- **Human decision:** `/outbox` shows pending requests. A build request appears on the Gate 3 card with Approve Build, Defer, and Decline. A design request appears in the Design Judgment section with Approve Design, Defer, and Decline. Both act on `/v1/ui/outbox/tickets/{id}/judgment/{rid}/{approve|defer|decline}`. No design action ever posts to `approve-build`.
- **Design approval:** an approved design judgment sets `DesignApproved` from the canonical sidecar. It grants `gate:design` only, never `gate:build`. Approving design does not move the ticket to building. A later build approval is still required.
- **Explain:** `flapboard policy explain --action gate:design --design-approved` is a hypothetical query. It sends `design_approved=true` only when no `--ticket` is given. With `--ticket`, the canonical judgment decides and the flag is ignored.
- **Older hubs:** a bare `404` from `POST /v1/tickets/{id}/judgment-requests` is reported as `POST .../judgment-requests returned 404 (client/server version skew): upgrade the flapboard hub server ...; nothing was written`. No ordinary route is used as a fallback.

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

These are designer decisions the owner may overturn (shipped and documented in [policy-bindings.md](./policy-bindings.md)).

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
| D-PE8 | Designer decision, owner may overturn: implement [D-PE4](#authorize-actions-not-awareness) as [action-default settings](#action-default-settings-and-defect-verification). Add `consider: allow\|hold`, `repair: verified\|label\|ask` and `design: ask\|allow`. They are set in hub `config.yaml` `policy.external_defaults` and in a per-project `<store>/<slug>/external-defaults.yaml` sidecar, never in `project.yaml`, which older binaries re-marshal. They resolve per key in the order project, hub, default. Unknown values fail closed and are explained. Add a `gate:design` action. A defect is verified only by a hub-recorded `defect-verification.md` sidecar in the ticket directory (`expected_behavior`, `reproduction`, `verified_by` from the authoritative principal). Only a token the operator marks `defect_verifier: true` may write it. The contribution author key is `github:<context.author>` and exists only for GitHub tickets; `reporter` is never used, since it is a transport identity (the sync actor, or `bridge:<name>`). The write is refused when the key is absent, which covers bridge cross-trust, email and other sources, or when it appears in the token's operator-declared `external_identities`. It is never written by `poller`, `bridge`, `anonymous` or `consumer` principals. It is read from the canonical store, not the index, and older binaries leave it untouched. An unverified kind in `auto_build_kinds` gets `deny` with a remedy, not an approval request. Legacy quarantined tickets stay held except for `trusted_authors` promotion. The lifecycle spec changes rationale text only. Rejected: loosening defaults through explicit `PolicyRule` allows (they cannot outrank a built-in `require_human`), labels or `context` as verification evidence (sync can set them), `ticket.md` frontmatter for the record (older binaries erase it on rewrite), using `reporter` as the author (it is the sync actor on imported issues and `bridge:<name>` on cross-trust bridge intake), presuming that any authenticated principal is independent, `project.yaml` for project overrides (older binaries drop unknown keys on rewrite), an index column for the record, and renaming `IngestInput.Trusted`. | 2026-12-18 |

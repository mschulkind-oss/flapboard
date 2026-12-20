---
status: accepted
stage: DECIDED
---

# Inbox Routing Suggestions Come Only from Projects the Sender May File Into

**Status:** 2026-12-20. Nothing built. Evidence verified at `49cfa79`. Revised 2026-12-20 to state exactly when the pre-file check runs and when it matches projects, to separate destination resolution from successful filing, to limit the filter-versus-filing equality to the filtered `GET` response, to separate the candidate list from the printed suggestions in the summary, and to state when the candidate list is fetched at all.

> **In short.** When `flapboard file` is given no `--project`, its pre-file check can fetch a candidate list of projects from the hub and print up to five of them as matching-project suggestions. Whether it runs and whether it fetches depend on further conditions listed in [§1](#1-what-exists-today). Today that candidate list holds every project the caller can *see*. It should hold only projects whose filing-authorization checks would pass for that caller. The CLI keeps choosing suggestions from the list with its existing rules. The hub builds the narrower list through a new optional `can_file=true` query parameter on `GET /v1/projects`, using the same authorization checks that `POST /v1/tickets` runs in `enforceCreateScope`.

**Why it matters.** Roadmap item 4 (`FLAPBOARD-19-inbox-tiered-auto-router-and-ntfy-escalation`) asks for this before any timed escalation notifications are added. A suggestion the hub then refuses with `403` sends the sender in a circle. For a filing with no destination flag, whose destination would otherwise usually resolve to `inbox`, these suggestions are the inbox routing step.

**The shape.** Factor the filing checks into one non-writing predicate, use it in both the filing route and a new `can_file=true` filter on `GET /v1/projects`, and have the CLI pre-file check request the filtered list.

**Cost.** One additive query parameter and one additive response field on `GET /v1/projects`, one CLI request change, no on-disk change. Older hubs and older CLIs keep working (see [§4](#4-version-skew-and-rollback)).

**Start at [§3](#3-the-design).**

**Needs your ruling:** None. Sender identity and legacy-token behavior follow from the shipped rules in [`policy-bindings.md`](../reference/policy-bindings.md). The mechanism, parameter name, and response field are designer decisions in the [Decision Ledger](#decision-ledger) that the owner may overturn.

**Reads with:** [`policy-bindings.md`](../reference/policy-bindings.md) (identity and filing enforcement), [`policy-and-external-lifecycle.md`](./policy-and-external-lifecycle.md) (policy engine), [`roadmap.md`](../roadmap.md) item 4.

---

## 1. What exists today

Terms used here:

- **Pre-file check:** `preflightFileCheck` in `internal/cli/cli.go`, which `flapboard file` calls before creating a ticket. The caller runs it only when all of these hold: no `--request`, no `--force`, a blank `--idempotency-key`, and a nonblank `--title`. The check searches for related tickets and matching projects, and stops the filing with suggestions when it finds any.
- **Routing suggestion:** a project the pre-file check lists under `Matching projects:`. The first one is also named in a `flapboard file --project <slug>` (managed board) or `flapboard file --external <slug>` (external board) next step. `preflightFileCheck` calls `GET /v1/projects` only when all of these hold:
  1. the pre-file check runs;
  2. no `--project` was given;
  3. either the title yields at least one search keyword or an external source was given.

  A search keyword is a lowercase token of three or more letters, digits, `-` or `_` that is not a stopword (`extractSearchKeywords`). With no keyword and no external source, the function returns before any request. If the `GET` fails, the check prints no project suggestions, which is today's behavior and unchanged here. Two kinds of filing can reach project matching:
  - **No destination flag.** The CLI sends an empty `project`. Matches are managed boards whose slug or keywords equal a title keyword.
  - **`--external <source>` (or `--siding`).** The CLI sends `project: <source>` with `board_type: external`. Matches are projects whose slug, display name, or keywords match the source name.
- **Destination resolution for an empty `project`:** `enforceCreateScope` decides where a filing with no project goes before any policy check:
  - a token bound to exactly one project gets that project filled in;
  - a token bound to several projects without `allow_cross_project_file` is refused with `403 project_out_of_scope`;
  - any other token resolves to `inbox` (`filingDestination`).
  Resolving a destination is not the same as filing successfully: `ticket:file` policy is then judged on the resolved project, `inbox` included, and can still refuse.
- **Binding token:** a bearer token that carries approved `(project, role)` pairs. Its **authoritative principal** is `participant:<token name>` ([`policy-bindings.md` §Identity](../reference/policy-bindings.md#identity)).
- **Legacy token:** a bearer token with no bindings that is neither a participant nor a proxy token. The policy engine does not judge its writes; only its token scope checks apply ([`policy-bindings.md` §Enforcement](../reference/policy-bindings.md#enforcement)).

The tree as of `49cfa79`:

- `preflightFileCheck` fetches candidates with `GET /v1/projects`, skips `inbox` and the exact external board being filed to, keeps those with a match reason (`matchProjectReason`), and stops at five.
- `handleListProjects` in `internal/server/server.go` filters only by discover visibility (`gate.allowsProjectDiscover`). Being able to see a project does not mean being allowed to file into it.
- `enforceCreateScope` in `internal/server/server.go` guards `POST /v1/tickets` in two steps:
  1. A token with bound projects may file only into those projects, unless it has `allow_cross_project_file`.
  2. `enforceActionPolicy` in `internal/server/policy_api.go` then judges `ticket:file` on the destination project. It returns "allowed" without evaluation for legacy tokens.
- `GET /v1/policy/explain` evaluates the policy engine for every principal, legacy tokens included. It skips both the legacy-token bypass and the bound-project check, so its answer can differ from what `POST /v1/tickets` does.

## 2. Constraints

- **The filtered list must agree with filing authorization.** This is a property of the `GET /v1/projects?can_file=true` response, not of the final CLI output. Among the projects the existing filters already return (`q`, `type`, discover visibility), a project is kept exactly when a `POST /v1/tickets` naming it, sent with the same credentials, would pass `enforceCreateScope`. The CLI then narrows that list further with its unchanged rules ([§3.3](#33-cli-pre-file-check)), so every suggestion it prints is in the filtered list, but not every listed project is printed. Anything looser brings back the `403` loop. Anything stricter hides valid destinations. The filter does not predict the create route's other refusals, such as a missing or out-of-scope `X-Actor`, body decoding, reserved keys, withheld dependencies, `project_not_adopted`, or other `create_failed` errors. Those depend on the request headers, the ticket body, or the store, not on whether this sender may file into the project.
- **The sender is the credential, not `--as`.** `X-Actor` (set by `--as`) is informational and can never choose or widen authority ([`policy-bindings.md` §Identity](../reference/policy-bindings.md#identity)). The filter therefore judges the request's authoritative principal, narrowed by a trusted `X-Scope-Project` when present, exactly as the filing route does.
- **Legacy tokens stay as they are.** Their filings are not judged by the policy engine, so their suggestions are not either. They are filtered only by the bound-project check, which also applies to their filings.
- **Changes are additive across skewed versions** (`AGENTS.md`, safe client/server transitions), and failures are never silently hidden.

## 3. The design

### 3.1 One filing predicate

Split `enforceCreateScope` into:

- a pure, non-writing predicate that returns allow or deny (with the refusal code and message) for a destination project, and
- the existing writer, which calls the predicate and writes the `403` on deny.

The predicate covers both steps from [§1](#1-what-exists-today): the bound-project check for an explicit project, then the `ticket:file` evaluation with the legacy, participant, and proxy branching that `enforceActionPolicy` uses today. Only the writer records an audit decision. Filtering a list is not an action, so it records no audit decision.

The filing route's behavior, status codes, and audit records do not change.

### 3.2 `GET /v1/projects?can_file=true`

- **`can_file=true`:** after the existing `q`, `type`, and discover filters, keep only projects for which the predicate allows filing.
- **`can_file=false` or omitted:** same response as today.
- **Any other value:** `400 invalid_can_file`. This matches the existing `invalid_type` refusal.
- **Response field:** when the filter was applied, the response carries `"can_file": true` beside `"projects"`. An older hub does not send this field, which is how a newer client detects the skew.
- **No-match result:** zero allowed projects returns `"projects": []`, not an error.

### 3.3 CLI pre-file check

`preflightFileCheck` sends `GET /v1/projects?can_file=true`. All other matching rules stay the same: keyword and metadata reasons, the `inbox` skip, the exact-external-board skip, and the cap of five.

If the response lacks `"can_file": true`, the hub is older and ignored the parameter. The CLI then keeps the unfiltered suggestions and prints one line on `stderr`:

```text
note: this hub does not filter suggestions by filing permission; a suggested project may refuse the ticket
```

That covers the older-hub case without hiding it ([§2](#2-constraints)).

The related-ticket search and the `flapboard comment` next step are not destination projects and are out of scope.

### 3.4 Build items and tests

These are for the build seat. Tests run under `go test -race` (`just check`).

1. **Server unit tests** for the predicate:
   - binding token allowed and denied by `ticket:file`;
   - participant and proxy principals;
   - trusted `X-Scope-Project` narrowing;
   - legacy token with bound projects, with and without `allow_cross_project_file`;
   - unrestricted legacy token.
2. **Server integration tests** for `GET /v1/projects`:
   - `can_file=true` omits a discoverable project whose filing is denied and keeps an allowed one;
   - the response carries `"can_file": true`;
   - omitted and `false` responses match today's;
   - an invalid value returns `400 invalid_can_file`;
   - for every case, start from the same token's response without `can_file` (same `q` and `type`). For each project in it, send an otherwise valid `POST /v1/tickets` naming that project (valid `X-Actor`, adopted project, valid title and kind, no reserved keys, no dependencies). The `can_file=true` result must contain exactly the projects whose `POST` is not refused with `403`. The claim covers only projects that pass the existing `GET` filters ([§2](#2-constraints)).
3. **CLI tests** extending `TestCLIPreflightFileCheck`:
   - a matching project the token cannot file into is not suggested, and the `--project` next step names an allowed project;
   - against a stub hub response without `"can_file"`, the unfiltered suggestions remain and the `stderr` note appears.
4. **Existing tests stay green.** `TestCLIPreflightFileCheck`, `TestCLIPreflightMatchedTermsOutput`, and `TestProjectsInboxAdoptAndMove` must pass unchanged.

## 4. Version skew and rollback

| Client | Hub | Result |
| :--- | :--- | :--- |
| Old | New | No parameter sent; response unchanged. |
| New | Old | Parameter ignored; no `can_file` field; CLI shows unfiltered suggestions plus the `stderr` note. |
| New | New | Filtered suggestions. |

Nothing is written to disk, so rolling either side back needs no migration.

## Decision Ledger

| ID | Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| `D-RS1` | Filter on the hub with an additive `can_file=true` parameter on `GET /v1/projects`, not by calling `GET /v1/policy/explain?action=ticket:file` once per candidate. Explain skips the legacy-token bypass and the bound-project check, so it would disagree with `POST /v1/tickets`, and it costs one round trip per candidate. *(From operator request roadmap item 4; the designer chose the mechanism and the parameter name. The owner may overturn this.)* | 2026-12-19 | [§3.2](#32-get-v1projectscan_filetrue) | No |
| `D-RS2` | The filter judges the authoritative principal (narrowed by a trusted `X-Scope-Project`), never `X-Actor` or `--as`. *(Designer decision. It follows the shipped identity rule in `policy-bindings.md` §Identity; the owner may overturn this.)* | 2026-12-19 | [§2](#2-constraints) | No |
| `D-RS3` | Legacy tokens get the same treatment as their filings: the bound-project check applies and the policy engine does not. This is neither a new fail-open nor a new fail-closed rule. *(Designer decision. It follows `policy-bindings.md` §Enforcement; the owner may overturn this.)* | 2026-12-19 | [§3.1](#31-one-filing-predicate) | No |
| `D-RS4` | A newer CLI talking to an older hub detects the missing `"can_file": true` field, keeps the unfiltered suggestions, and prints a one-line `stderr` note. It does not drop suggestions or fail the filing. *(Designer decision; the owner may overturn this.)* | 2026-12-19 | [§3.3](#33-cli-pre-file-check) | No |

---
title: "Permission-Filtered Inbox Routing Suggestions"
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: 6484018
covers:
  - internal/server/server.go
  - internal/cli/cli.go
tags: [cli, server, projects, policy, preflight]
summary: "Shared judgeFiling authorization predicate, GET /v1/projects?can_file=true filtering, CLI pre-file routing suggestions, and old-hub version-skew compatibility."
---

# Permission-Filtered Inbox Routing Suggestions

**Status:** Verified 2026-12-20 against `6484018` (implementation shipped in `c976bed`). **MEASURED:** `go test -race -v ./internal/server -run '^(TestProjectsCanFileFilter|TestJudgeFilingPredicate)$'` and `go test -race -v ./internal/cli -run '^TestCLIPreflightFileCheck$'` passed at `6484018`, exercising `judgeFiling`, `GET /v1/projects?can_file=true` parity with `POST /v1/tickets`, CLI pre-file filtering, and old-hub skew fallback via in-process `httptest` servers (not observed against a deployed multi-version host daemon).

When `flapboard file` runs its pre-file check without `--project`, it fetches project candidates from `GET /v1/projects?can_file=true` rather than an unfiltered project listing. The hub filters discoverable projects through `judgeFiling`, the same non-writing authorization predicate that `POST /v1/tickets` runs in `enforceCreateScope`, and includes `"can_file": true` in the JSON response when the filter was applied. The CLI applies its existing matching rules and cap of five to the returned candidates; if an older hub omits `"can_file": true` and at least one returned project matches, the CLI keeps the unfiltered suggestions and writes a one-line compatibility note on `stderr` (with zero matching projects, no compatibility note is printed).

| Component | Lives in |
| :--- | :--- |
| `GET /v1/projects?can_file=true` query handling and filtering | [`internal/server/server.go`](../../internal/server/server.go) (`handleListProjects`) |
| Shared filing authorization predicate and create-scope writer | [`internal/server/server.go`](../../internal/server/server.go) (`judgeFiling`, `filingJudgement`, `enforceCreateScope`, `filingDestination`) |
| CLI pre-file routing check, keyword matching, and skew note | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`cmdFile`, `preflightFileCheck`, `matchProjectReason`, `extractSearchKeywords`) |
| Server predicate and HTTP parity tests | [`internal/server/projects_can_file_test.go`](../../internal/server/projects_can_file_test.go) (`TestProjectsCanFileFilter`, `TestJudgeFilingPredicate`) |
| CLI pre-file and old-hub compatibility tests | [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) (`TestCLIPreflightFileCheck`) |

**Reads with:** [`policy-bindings.md`](./policy-bindings.md) (binding token identity and `ticket:file` enforcement), [`policy-and-external-lifecycle.md`](../design/policy-and-external-lifecycle.md) (policy engine).

---

## Invariants

- **Single filing predicate (`judgeFiling`).** Both `POST /v1/tickets` (`enforceCreateScope`) and `GET /v1/projects?can_file=true` (`handleListProjects`) call `(*Server).judgeFiling(r, project)`. Among projects that pass the existing `q`, `type`, and discover visibility filters, a project appears in `GET /v1/projects?can_file=true` if and only if a `POST /v1/tickets` naming that project with the same credentials would pass `enforceCreateScope`.

  > [!WARNING]
  > Do not implement `can_file=true` by calling `GET /v1/policy/explain` or duplicating authorization logic. `GET /v1/policy/explain` evaluates every principal through the policy engine without the legacy-token bypass or bound-project scope check, so it disagrees with `POST /v1/tickets` and would either reintroduce `403` routing loops or hide valid destinations.

- **Pure, non-writing predicate.** `judgeFiling` performs no HTTP writes and records no audit decisions. Only `enforceCreateScope` calls `addAuditDecision` and writes HTTP `403` refusals (`project_out_of_scope`, `policy_denied`, or `human_approval_required`). Listing projects with `can_file=true` is a read operation and never emits write-audit entries.
- **Authoritative credential identity, never `X-Actor`.** `judgeFiling` evaluates the request's authoritative principal from `principalFromRequest(r)` and bound projects from `boundProjects(r)` (narrowed by a trusted `X-Scope-Project` header when `--trust-actor-header` is active), following [`policy-bindings.md`](./policy-bindings.md#identity). `X-Actor` (`--as`) is informational and cannot select or widen filing authority.
- **Legacy-token parity.** A bearer token with no bindings that is neither a `participant` nor a `proxy` token (`len(p.Bindings) == 0 && p.Kind != policy.PrincipalParticipant && !p.Proxy`) bypasses the policy engine in both `POST /v1/tickets` and `GET /v1/projects?can_file=true`, following [`policy-bindings.md`](./policy-bindings.md#enforcement). Its candidates are filtered only by its bound-project scope check (`boundProjects` and `allowCrossProjectFile`).
- **Explicit skew detection when suggestions are printed.** When `can_file=true` is applied, the hub returns `"can_file": true` alongside `"projects"`. Against an older hub that ignores unknown query parameters and omits `"can_file": true`, if at least one returned project matches, `preflightFileCheck` preserves the unfiltered suggestions and writes a one-line `stderr` note directly under `Matching projects:` rather than hiding the gap or dropping suggestions. When no returned project matches, `Matching projects:` is omitted and no compatibility note is printed.

---

## Server Contract

### Shared filing predicate (`judgeFiling`)

`(*Server).judgeFiling(r, project)` evaluates one destination project in two steps and returns a `filingJudgement`:

1. **Bound-project scope check.** When `boundProjects(r)` is non-empty and `project` is non-empty, if `!ts.allowCrossProjectFile` and `strings.ToLower(strings.TrimSpace(project))` is not in `bound`, `judgeFiling` returns `refusalCode: "project_out_of_scope"`.
2. **Principal and `ticket:file` policy check.** `judgeFiling` resolves `p := s.principalFromRequest(r)`.
   - For legacy tokens (`len(p.Bindings) == 0 && p.Kind != policy.PrincipalParticipant && !p.Proxy`), it returns `judged: false` with `decision.Allowed: true`.
   - For binding, participant, and proxy principals, it evaluates `policy.ActionTicketFile` on `policy.Resource{Project: filingDestination(project)}` (`filingDestination` lowercases and trims non-empty names and maps an empty project to `inbox`) and returns `judged: true` with the policy decision.

On the write path (`POST /v1/tickets`), `enforceCreateScope` handles empty-project destination resolution before calling `judgeFiling`: for a token with bound projects and a blank `req.Project`, a single bound project fills `req.Project`, multiple bound projects without `allowCrossProjectFile` fail with `403 project_out_of_scope`, and any other token leaves `req.Project` blank so `filingDestination` evaluates `ticket:file` against `inbox`. `enforceCreateScope` then calls `judgeFiling`, writes any refusal, records `addAuditDecision` for judged principals, and delegates denied policy decisions to `writeActionDenied`.

### `GET /v1/projects` with `can_file`

`handleListProjects` parses `strings.TrimSpace(r.URL.Query().Get("can_file"))`:

- **`""` or `"false"`:** Returns `200 OK` with `{"projects": [...]}` and no `"can_file"` field, identical to unfiltered behavior.
- **`"true"`:** Runs the existing `SearchProjectSummaries(q)`, optional `type` filter, and `gate.allowsProjectDiscover(p.Slug)` visibility filter, then retains only summaries where `j := s.judgeFiling(r, p.Slug)` satisfies `j.refusalCode == "" && (!j.judged || j.decision.Allowed)`. Returns `200 OK` with `{"projects": [...], "can_file": true}`. Zero allowed projects returns `"projects": []` rather than an error.
- **Any other value:** Returns `400 Bad Request` with error code `invalid_can_file`, matching the `invalid_type` refusal pattern.

---

## CLI Pre-File Routing Suggestions

### Trigger and fetch conditions

- `cmdFile` calls `preflightFileCheck` only when all four conditions hold: `--request` is not set, `--force` is `false`, `--idempotency-key` is blank, and `--title` is nonblank.
- `preflightFileCheck` calls `GET /v1/projects?can_file=true` only when `targetProject == ""` (no `--project` given) and either `extractSearchKeywords(title)` produces at least one keyword or an external source (`--siding` / `--external`) was supplied. With no keywords and no external source, `preflightFileCheck` returns `nil` before sending any HTTP request.
- If `GET /v1/projects?can_file=true` fails, the check prints no project suggestions and does not mask the filing flow (preserving pre-existing behavior).

### Matching, caps, and output

For each returned `ProjectSummary`, `preflightFileCheck`:

1. Skips `inbox` (`model.InboxProject`).
2. When filing with `--siding` / `--external <source>`, skips the exact matching external board (`p.Slug == strings.ToLower(extSource)` with `p.EffectiveType() == model.BoardTypeExternal`).
3. Calls `matchProjectReason(p, extSource, keywords)`:
   - With `--siding` / `--external <source>`: matches projects whose slug, display name, or keywords match `extSource` (case-insensitive substring).
   - With no destination flag: matches managed boards (`model.BoardTypeManaged`) whose slug or keywords equal a title keyword.
4. Stops collecting after five matches.

When at least one project matches, `preflightFileCheck` prints `Matching projects:` on `stderr`, prints the compatibility note directly beneath it if `!projResp.CanFile`, lists each matched project with its match reason, and prints a `Next steps:` command naming the first match (`flapboard file --project <slug> ...` for managed boards, `flapboard file --external <slug> ...` for external boards) before returning an error that pauses filing until the caller picks a destination or passes `--force`. When no returned project matches (`len(matchedProjects) == 0`), neither `Matching projects:` nor the compatibility note is printed.

---

## Version Skew and Rollback

| Client | Hub | Result |
| :--- | :--- | :--- |
| Old | New | No `can_file` parameter sent; response shape is unchanged (`{"projects": [...]}`). |
| New | Old | Hub ignores `can_file=true` and omits `"can_file"`; when at least one returned project matches, CLI keeps the unfiltered suggestions and prints the compatibility note on `stderr` (with no project matches, no compatibility note is printed). |
| New | New | Hub filters candidates with `judgeFiling` and returns `"can_file": true`; CLI suggests only projects the caller may file into with no warning. |

Nothing is written to canonical Markdown files or SQLite schema, so rolling either the CLI or the hub back requires no migration.

---

## Scope Boundaries

- **Other `POST /v1/tickets` refusals are not predicted:** `can_file=true` mirrors `enforceCreateScope` only. It does not predict refusals caused by request headers, ticket payloads, or store state (such as a missing or out-of-scope `X-Actor`, invalid JSON, reserved keys, withheld dependencies, `project_not_adopted`, or other `create_failed` errors).
- **Discover visibility still runs first:** `can_file=true` narrows the discoverable project list; it never reveals projects hidden by `gate.allowsProjectDiscover`.
- **Related-ticket search is unchanged:** The `/v1/search` deduplication lookup and its `flapboard comment` next step do not suggest destination projects and are unaffected by `can_file=true`.

---

## Current Values

Verified at `6484018`. Exact query parameters, error codes, response fields, warning copy, caps, and test names live here.

| Setting | Value | Defined in |
| :--- | :--- | :--- |
| Query parameter | `can_file` (`""`, `"false"`, `"true"`) | [`internal/server/server.go`](../../internal/server/server.go) (`handleListProjects`) |
| Invalid parameter error | HTTP `400`, code `"invalid_can_file"`, message `"query parameter 'can_file' must be true or false"` | [`internal/server/server.go`](../../internal/server/server.go) (`handleListProjects`) |
| Bound-project refusal | HTTP `403`, code `"project_out_of_scope"` | [`internal/server/server.go`](../../internal/server/server.go) (`judgeFiling`, `enforceCreateScope`) |
| Evaluated policy action | `policy.ActionTicketFile` (`ticket:file`) | [`internal/server/server.go`](../../internal/server/server.go) (`judgeFiling`) |
| Filtered response marker | `"can_file": true` | [`internal/server/server.go`](../../internal/server/server.go) (`handleListProjects`) |
| Old-hub `stderr` note | `"note: this hub does not filter suggestions by filing permission; a suggested project may refuse the ticket"` | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`preflightFileCheck`) |
| Printed project suggestion cap | `5` | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`preflightFileCheck`) |
| Title keyword extraction limits | min token length `3`, max `6` keywords (excluding `preflightStopwords`) | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`extractSearchKeywords`) |
| Verification tests | `TestProjectsCanFileFilter`, `TestJudgeFilingPredicate`, `TestCLIPreflightFileCheck` | [`internal/server/projects_can_file_test.go`](../../internal/server/projects_can_file_test.go), [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) |

---

## Settled Design Decisions

| ID | Decision |
| :--- | :--- |
| `D-RS1` | Filter on the hub with an additive `can_file=true` query parameter on `GET /v1/projects` backed by `judgeFiling`, rather than calling `GET /v1/policy/explain?action=ticket:file` per candidate (which disagrees with `POST /v1/tickets` on legacy tokens and bound-project checks and costs one round trip per candidate). |
| `D-RS2` | Judge the request's authoritative principal (narrowed by a trusted `X-Scope-Project`), never `X-Actor` or `--as`, matching [`policy-bindings.md`](./policy-bindings.md#identity). |
| `D-RS3` | Give legacy tokens the same treatment as their filings: apply the bound-project check and bypass the policy engine, matching [`policy-bindings.md`](./policy-bindings.md#enforcement). |
| `D-RS4` | When a newer CLI talks to an older hub whose response omits `"can_file": true`, keep any matching unfiltered suggestions and print a one-line `stderr` compatibility note under `Matching projects:` (printing no note when zero projects match) rather than dropping suggestions or failing the filing. |

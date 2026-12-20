---
title: "Scoped Docs & Roadmaps: Compartments, Visibility, and Read/Discover Enforcement"
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: e9384a7
covers:
  - internal/model/model.go
  - internal/policy/policy.go
  - internal/server/policy_api.go
  - internal/server/web_aggregates.go
  - internal/server/server.go
  - internal/cli/policy.go
tags: [compartments, visibility, policy, authorization, isolation]
summary: "How Flapboard assigns project compartments, evaluates fail-closed visibility in pure internal/policy, and enforces non-existence 404 isolation across HTTP, SQLite aggregates, search, and CLI policy explain."
---

# Scoped Docs & Roadmaps: Compartments, Visibility, and Read/Discover Enforcement

**Status:** Verified 2026-12-20 against `e9384a7`.

Every cross-project read or discovery query on a Flapboard hub passes through two decoupled layers: pure compartment and visibility evaluation in `internal/policy`, and request-scoped `readGate` enforcement in `internal/server`. The pure layer performs zero database or network I/O; the effectful shell applies its verdicts before returning projects, tickets, roadmap entries, docs, search hits, SSE events, or sidebar counts.

## Compartments and Fail-Closed Visibility

Each adopted project carries an optional `boundary` in `project.yaml` naming its trust compartment (`Project.EffectiveBoundary` in `internal/model`). Projects that omit `boundary` default to the hub's personal compartment, and hub operators may define additional lowercase boundary slugs as needed.

Projects, synced roadmap entries, synced docs, and charters also carry a three-tier disclosure level (`public`, `peers`, `private`). Resolution strictly fails closed (`model.NormalizeVisibility`):

- **Project visibility (`Project.EffectiveVisibility`):** Uses explicit `project.visibility` when set; otherwise falls back to `project.docs.default_visibility`; otherwise fails closed to `private`. Unconfigured projects and `inbox` stay `private` to cross-project callers.
- **Sidecar path rules (`ProjectDocsConfig.EffectiveVisibilityForPath`):** Matches a normalized repo-relative path against `project.yaml`'s `docs.rules` (exact match or `path.Match` glob) in declared order, returning the rule's normalized visibility and optional `audience` tags, or falling back to `docs.default_visibility` (failing closed to `private`).
- **Frontmatter precedence:** Explicit frontmatter `visibility` on a doc (including `private`) is preserved on sync so a permissive sidecar rule never widens an explicitly private document; only omitted visibility inherits from `docs.rules`.

## Pure Policy Evaluation

`internal/policy` evaluates `(Principal, action, Resource{Project, TargetBoundary, Visibility, AudienceTags}) -> Decision` under `forbid > require_human > allow` precedence without touching disk, SQLite, or the network.

- **Ownership and hub-level access (`policy.IsOwnerPrincipal`):** Hub-level principals (host-admin `PrincipalHuman`, unscoped `PrincipalHub`, `PrincipalPoller`, unscoped proxy), principals owning the target project (`ScopeProject` taking precedence over `Projects`), and principals holding a `maintainer` role binding on the project (with empty or matching `ScopeProject`) retain full read/discover access to their own project even when its visibility is `private`.
- **Cross-project read/discover (`evalReadDiscover`):** For non-owning callers on `project:discover`, `ticket:read`, `doc:read`, `roadmap:read`, and `charter:read`:
  - Any `private` resource is denied by default — a compartment match alone never discloses a `private` item.
  - Non-private (`peers` or `public`) resources in the caller's own compartment are allowed by default unless an explicit `forbid` rule overrides them.
  - Cross-compartment reads (for example, `work` reading `oss`) are denied by default unless an explicit hub or project policy rule allows them.
- **`send` never implies `read`:** A grant allowing `ticket:file` toward another project confers zero `project:discover`, `ticket:read`, `doc:read`, or `roadmap:read` permission.
- **Charter independence:** `charter:read` evaluates solely against the charter's configured visibility and audience tags in `sharing.yaml`; it does not require `project:discover`, `roadmap:read`, or `ticket:read`, and reading a charter does not make the project discoverable.
- **Sync and bridge gates:** `roadmap:sync` and `doc:sync` require hub-level or owning/maintainer principals (never `PrincipalConsumer`). `bridge:sync` permits hub-level principals or `PrincipalBridge` with a matching explicit rule or bound project ownership.

> [!WARNING]
> **Never read `X-Actor` for authorization.** `internal/server` derives `Principal` strictly from verified bearer credentials, trusted-proxy scope, or signed human session cookies (`apiReadContext` / `webReadContext`), never from mutable actor headers.

## Request-Scoped Enforcement (`readGate` and `webAggregates`)

`Server.buildReadGate` (`internal/server`) loads the project catalog once per request and evaluates discovery, project reads, per-item visibility, audience view selection, and public-roadmap withdrawal consistently across API and Web handlers.

- **Fail-closed catalog errors:** If loading the project catalog fails (`readGate.loadErr`), discovery, item reads, ticket reads, and event delivery fail closed rather than falling back to unfiltered SQLite rows.
- **Non-existence `404`:** Unreadable projects, tickets, roadmap entries, docs, and charters return the same `404` as missing items so callers cannot probe whether a hidden project or ticket exists.
- **SQL allowlist vs. conditional Go recomputation (`webAggregates`):** To keep `internal/index` decoupled from `internal/policy`, Web UI ticket counts and sidebar aggregates use allowlist-scoped `*ForProjects` SQL queries when no candidate project carries conditional per-ticket policy rules (such as visibility, kind, or audience-tag conditions). Whenever any candidate project has conditional rules, `webAggregates` recomputes counts in Go over `allowsTicket`-permitted rows; roadmap sidebar counts evaluate `roadmap:read` per entry across discoverable projects.
- **Reference sanitization:** Ticket, comment, dependency, and event serializers pass through `sanitizeTicket`, `sanitizeComment`, and `sanitizeEvent` so links to hidden projects or tickets are stripped before leaving the server.

## Inspecting Decisions (`policy explain`)

Operators and agents inspect read/discover decisions without guessing via `GET /v1/policy/explain` and `flapboard policy explain`:

- Passing `--action read` or `--action discover` (alongside explicit actions such as `doc:read`, `roadmap:read`, or `charter:read`) accepts `--visibility`, `--boundary`, and `--audience` to test hypothetical compartment and visibility combinations.
- Rules returned by `GET /v1/policy/rules` are filtered through `sanitizeRuleProjects` so hidden project names do not leak through hub-wide rule listings.

## What This Part Is Not

- Not a replacement for `X-Scope-Project` token scoping: bound scopes narrow the candidate project set before compartment rules run and cannot be widened by a compartment rule.
- Not an audience-view or public-withdrawal storage engine: `readGate` queries sharing state owned by [`charters-audiences-and-public-retrieval.md`](./charters-audiences-and-public-retrieval.md) and sequence projection owned by [`audience-isolation-search-and-events.md`](./audience-isolation-search-and-events.md).
- Not comment-level GitHub reply visibility (`internal` vs. `public` on `Comment.Visibility`), which governs external tracker publishing rather than compartment disclosure.

## What a Designer Can Change Here

- Add or adjust default compartment boundaries or hub-level cross-compartment policy rules in `config.yaml` / `project.yaml`.
- Extend `ProjectDocsConfig.Rules` patterns and audience tags without changing repository files.
- Adjust conditional-rule detection in `readGate.hasConditionalRules` if new ticket-level policy dimensions are added to `internal/policy`.

## Current Values

Verified at `e9384a7`.

| Value | Setting | Defined in |
| :--- | :--- | :--- |
| Default compartment boundary | `"personal"` (`oss`, `personal`, `family`, `work` built-in constants; custom lowercase slugs accepted) | `NormalizeBoundary`, `Boundary*` (`internal/model`) |
| Default / fail-closed visibility | `"private"` (`public`, `peers`, `private`) | `NormalizeVisibility`, `Visibility*` (`internal/model`) |
| Read/discover policy actions | `project:discover`, `ticket:read`, `doc:read`, `roadmap:read`, `charter:read` | `Action*` (`internal/policy`) |
| Write/sync policy actions | `roadmap:sync`, `doc:sync`, `bridge:sync` | `Action*` (`internal/policy`) |
| CLI explain flags for compartments | `--action read\|discover\|...`, `--visibility`, `--boundary`, `--audience` | `cmdPolicyExplain` (`internal/cli`) |

## Where the Code Lives

| Component | Package & Key Symbols |
| :--- | :--- |
| Boundary, visibility, and sidecar rules | `internal/model` (`Project.EffectiveBoundary`, `Project.EffectiveVisibility`, `ProjectDocsConfig.EffectiveVisibilityForPath`, `NormalizeVisibility`) |
| Pure compartment & ownership policy | `internal/policy` (`Engine.Evaluate`, `evalReadDiscover`, `IsOwnerPrincipal`, `PrincipalMatchesSelectors`, `AudienceForbidCovered`) |
| Request gate, redaction, & explain API | `internal/server` (`buildReadGate`, `readGate`, `apiReadContext`, `webReadContext`, `handlePolicyExplain`, `newWebAggregates`) |
| CLI policy inspection | `internal/cli` (`cmdPolicyExplain`) |

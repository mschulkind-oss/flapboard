---
title: "Siding Filter Alias (--siding) for flapboard list and flapboard search"
status: accepted
stage: CURRENT
verified: 2026-12-19
verified_commit: 54a8ca9
covers:
  - internal/cli/cli.go
tags: [cli, sidings, filtering]
summary: "Client-side --siding filter alias on flapboard list and flapboard search, mutual exclusion with --project, and query mapping."
---

# Siding Filter Alias (`--siding`) for `flapboard list` and `flapboard search`

**Status:** Verified 2026-12-19 against `54a8ca9`.

`flapboard list` and `flapboard search` accept `--siding <source>` as a repeatable client-side alias for `--project <source>`. Both subcommands reject combining `--project` and `--siding` in one invocation before constructing an HTTP client, and forward collected siding slugs through the existing `project` query parameter on `GET /v1/tickets` and `GET /v1/search` with no wire or server changes.

A [Siding](./sidings-upstream-github-feedback/README.md#shared-vocabulary) shares the same canonical board slug namespace as a managed Concourse project (see [`board-types-and-external-feedback.md`](../design/board-types-and-external-feedback.md)). Registering `--siding` on read queries keeps CLI vocabulary symmetrical with `flapboard file --siding <source>` and `flapboard projects --type siding`.

| Component | Lives in |
| :--- | :--- |
| `list` and `search` flag registration and dispatch | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`cmdList`, `cmdSearch`) |
| Mutual-exclusion check and filter selection | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`resolveProjectOrSiding`) |
| Query parameter encoding | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`buildFilterQuery`) |
| Empty-state filter detection | [`internal/cli/forward_pointers.go`](../../internal/cli/forward_pointers.go) (`listHasFilters`, `listEmptyState`, `searchEmptyState`) |
| Unit tests | [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) (`TestCLISidingFilterAlias`) |

**Reads with:** [`board-types-and-external-feedback.md`](../design/board-types-and-external-feedback.md) (board types and Siding model), [`sidings-upstream-github-feedback/README.md`](./sidings-upstream-github-feedback/README.md) (Siding upstream GitHub filing), [`happy-path-onboarding-and-goldfish/forward-pointers-and-empty-states.md`](./happy-path-onboarding-and-goldfish/forward-pointers-and-empty-states.md) (CLI empty-state hints on `list` and `search`).

---

## Invariants

- **Pure client-side alias.** `cmdList` and `cmdSearch` translate `--siding` values into `project=<source>` query parameters via `resolveProjectOrSiding` and `buildFilterQuery`. The hub HTTP routes, query parameter names, SQLite index, and canonical Markdown store are untouched, preserving full client/server version-skew compatibility.

  > [!WARNING]
  > Do not introduce a separate server-side `siding=` query parameter on `/v1/tickets` or `/v1/search`. Older hub daemons ignore unknown query parameters, which would silently drop the filter across skewed CLI/daemon versions.

- **Fail-fast mutual exclusion.** Passing both `--project` and `--siding` to `flapboard list` or `flapboard search` returns an error from `resolveProjectOrSiding` before `newClientWithStderr` is called or any network request is sent.

  > [!WARNING]
  > Do not merge `--project` and `--siding` silently when both are passed. Rejecting the combination matches `cmdFile`'s guardrail and prevents callers from conflating managed project and Siding intent.

- **Repeatable union semantics.** `--siding` uses the `stringSlice` flag type alongside `--project`, so repeating `--siding` emits multiple `project=` parameters and filters to the union of those boards identically to repeating `--project`.
- **No board-type restriction on `--siding`.** `--siding <source>` does not reject managed project slugs on `list` or `search`. Callers that want to restrict results by board type pass `--type siding` or `--type external`, which combines freely with `--siding`.

---

## CLI Surface and Query Mapping

### Flag registration and help output

Both `cmdList` and `cmdSearch` bind `--siding` on their `flag.FlagSet` using `stringSlice`:

- `flapboard list --siding <source>` returns the same tickets as `flapboard list --project <source>`.
- `flapboard search --siding <source> "<query>"` and `flapboard search "<query>" --siding <source>` return the same results as `flapboard search --project <source> "<query>"`. Both argument orders work because `cmdSearch` calls `extractLeadingPositional` before `fs.Parse`.
- Repeating `--siding` (`--siding podman --siding yeet`) returns the union of matching tickets across the named boards.
- Both `flapboard list --help` and `flapboard search --help` emit the `--siding` usage line on `stderr`, noting that it is a repeatable alias for `--project` and mutually exclusive with `--project`.

### Validation and request flow

1. `cmdList` parses flags and checks `--all` against `--status`; `cmdSearch` extracts any leading positional query, parses flags, and joins trailing positional arguments when no leading query was given.
2. Both commands call `resolveProjectOrSiding(projects, sidings)`. If both slices are non-empty, it returns the conflict error and exits non-zero before constructing an HTTP client. Otherwise it returns `sidings` when non-empty, or `projects`.
3. Both commands pass the returned `boardFilters` slice as the first argument to `buildFilterQuery`, which appends one `project=<slug>` query parameter per entry alongside any status, kind, label, topic, reporter, board-type (`--type`), updated-since, or limit filters.
4. On an empty human-mode result, both commands pass `boardFilters` to `listHasFilters` (and `cmdList` passes `boardFilters` to `listEmptyState`) so zero-hit invocations are classified as filtered empty states rather than an empty hub.

---

## Scope Boundaries

- **No `--external` alias on `list` or `search`:** Only `flapboard file` accepts `--external` as a bridge alias for `--siding`. Neither `cmdList` nor `cmdSearch` registers `--external`.
- **No `flapboard watch --for` changes:** Event-stream filtering for `watch` is governed separately by [`agent-attention-and-duty.md`](./agent-attention-and-duty.md).
- **No HTTP API or storage changes:** No routes, query parameters, handlers, SQLite tables, or Markdown frontmatter fields change for `--siding` filtering.

---

## Current Values

Verified at `54a8ca9`. Exact flag names, error strings, wire endpoints, and test symbols live here.

| Setting | Value | Defined in |
| :--- | :--- | :--- |
| CLI flag name (`list`, `search`) | `--siding` (`stringSlice`, repeatable) | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`cmdList`, `cmdSearch`) |
| Flag help text | `"siding filter, alias for --project (repeatable; mutually exclusive with --project)"` | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`cmdList`, `cmdSearch`) |
| Mutual-exclusion error | `"cannot pass both --project and --siding"` | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`resolveProjectOrSiding`) |
| Forwarded HTTP query parameter | `project` (repeated once per slug) | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`buildFilterQuery`) |
| Target HTTP endpoints | `GET /v1/tickets`, `GET /v1/search` | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`cmdList`, `cmdSearch`) |
| Verification test | `TestCLISidingFilterAlias` | [`internal/cli/cli_test.go`](../../internal/cli/cli_test.go) |

---

## Settled Design Decisions

| ID | Decision |
| :--- | :--- |
| D-CS1 | Register `--siding` as a repeatable `stringSlice` flag on `flapboard list` and `flapboard search`, mapping directly to the existing `project` query parameter without server or HTTP changes. |
| D-CS2 | Reject passing both `--project` and `--siding` together on `list` and `search` with a usage error before constructing an HTTP client, matching `cmdFile`'s mutual-exclusion convention. |
| D-CS3 | Keep `flapboard watch --for` filtering, `--external` on `list`/`search`, and server-side `siding=` query parameters out of scope. |

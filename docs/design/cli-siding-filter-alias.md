---
status: accepted
stage: DECIDED
owner: mschulkind
next: "Implement Task cs-1 in cli-siding-filter-alias-plan.md"
---

# Siding Filter Alias (`--siding`) for `flapboard list` and `flapboard search`

**Status:** 2026-12-11. Design settled against `072faa2`; zero open questions.

> **In short.** `flapboard list` and `flapboard search` accept `--siding <source>` as a repeatable CLI alias for `--project <source>`, rejecting conflicting `--project` and `--siding` flags together while leaving the HTTP API and server unchanged.

**Why it matters.** Filing (`flapboard file --siding <source>`) and board discovery (`flapboard projects --type siding`) already use the **siding** vocabulary (an external or unadopted board auto-created for third-party dependencies or unowned repositories, as opposed to an adopted managed Concourse project; see [`board-types-and-external-feedback.md`](./board-types-and-external-feedback.md)). Running `flapboard list --siding <source>` or `flapboard search --siding <source>` currently fails with `flag provided but not defined: -siding`, breaking muscle memory for humans and agents working on sidings (`FLAPBOARD-15`).

**The shape.** Client-side CLI flag aliasing in `cmdList` and `cmdSearch` that forwards `--siding` values into the existing `project` query parameter of `GET /v1/tickets` and `GET /v1/search`.

**Cost.** Zero wire, HTTP, storage, or server changes; adds one repeatable flag and one mutual-exclusion check to two CLI subcommands.

**Needs your ruling:** None.

**Reads with:** [`cli-siding-filter-alias-plan.md`](./cli-siding-filter-alias-plan.md) (companion build plan, ready to build), [`board-types-and-external-feedback.md`](./board-types-and-external-feedback.md) (siding / `external` board model).

---

## 1. Problem and Goal

Agents and operators file external dependency friction with `flapboard file --siding <source>` and browse sidings with `flapboard projects --type siding`. When they immediately try to inspect or deduplicate tickets on that siding with `flapboard list --siding <source>` or `flapboard search --siding <source> "<query>"`, the CLI rejects the flag with `flag provided but not defined: -siding`.

The goal is to make `--siding` work symmetrically on `list` and `search` as a clear alias for `--project`, fail loudly when both `--project` and `--siding` are combined, and document `--siding` in both subcommands' `--help` output.

## 2. CLI Surface and Behavior

### Flag Definition and Help Output

Both `flapboard list` and `flapboard search` register `--siding` as a repeatable string-slice flag alongside `--project`:

- `flapboard list --siding <source>` filters tickets to `<source>` identically to `flapboard list --project <source>`.
- `flapboard search --siding <source> <query>` (and `flapboard search <query> --siding <source>`) filters search results to `<source>` identically to `flapboard search --project <source> <query>`.
- Repeating `--siding` (`--siding podman --siding yeet`) filters to the union of those boards identically to repeating `--project`.
- Both `flapboard list --help` and `flapboard search --help` include `--siding` in their flag usage output, clearly describing it as a repeatable siding filter alias for `--project` that is mutually exclusive with `--project`.

### Mutual Exclusion and Failure Path

Passing both `--project` and `--siding` in the same `list` or `search` invocation is a usage error:

- Both `cmdList` and `cmdSearch` reject the combination before constructing an HTTP client or sending a request.
- The command prints a clear error message naming both conflicting flags (matching the `cmdFile` style, e.g. `cannot pass both --project and --siding`) and exits non-zero.

### Query Mapping and Client/Server Compatibility

Because sidings and managed projects share the same canonical board slug namespace in `flapboard`, the hub's `GET /v1/tickets` and `GET /v1/search` endpoints already filter sidings through the `project` query parameter.

- When `--siding` is provided, the CLI passes the collected siding values into `buildFilterQuery` in place of `projects`, emitting `project=<source>` query parameter(s).
- No HTTP route, query parameter, server handler, SQLite schema, or Markdown format changes. Older and newer CLI binaries and host hub daemons remain 100% compatible across version skew.

### Degenerate Inputs and Edge Cases

- **Neither `--project` nor `--siding` passed:** Preserves existing unfiltered behavior (all boards subject to any other filters such as `--type`).
- **Combined with `--type siding` or `--type external`:** Allowed; both `project=<source>` and `type=<boardType>` are forwarded identically to `--project` + `--type`.
- **Positional query ordering in `search`:** Both `flapboard search "<query>" --siding <source>` and `flapboard search --siding <source> "<query>"` work identically to `--project` because `extractLeadingPositional` runs before flag parsing.
- **No server-side board-type restriction:** `--siding <source>` is a pure alias for `--project <source>` on read queries (`list` and `search`); it does not reject or special-case managed project slugs.
- **Concurrency and ordering:** Not applicable; `list` and `search` are stateless read-only CLI invocations.

### Observable Outcomes (What Done Looks Like)

- `flapboard list --siding <source>` returns the exact same tickets as `flapboard list --project <source>`.
- `flapboard search --siding <source> "<query>"` returns the exact same results as `flapboard search --project <source> "<query>"`.
- `flapboard list --project <a> --siding <b>` and `flapboard search --project <a> --siding <b> "<query>"` exit non-zero with a clear conflict error.
- `flapboard list --help` and `flapboard search --help` both mention `--siding`.

## 3. Non-Goals

- **No changes to `flapboard watch --for` filtering:** Watch noise filtering is explicitly out of scope and tracked separately under `FLAPBOARD-2`.
- **No `--external` alias on `list` or `search`:** The request (`FLAPBOARD-15`) scopes this change strictly to `--siding` on `list` and `search`; adding unrequested flags is out of scope.
- **No HTTP API or server changes:** Filtering continues to use the existing `project` query parameter on `/v1/tickets` and `/v1/search`.

## 4. Alternatives Considered

- **Add a `siding=` HTTP query parameter on `/v1/tickets` and `/v1/search`:** Rejected as unnecessary and worse under client/server skew — older hub servers would ignore an unknown query parameter, whereas mapping `--siding` to `project=` in the CLI works immediately against every existing hub version.
- **Allow `--project` and `--siding` together by merging them:** Rejected because `FLAPBOARD-15` explicitly specifies rejecting conflicting `--project` + `--siding` together, matching `flapboard file`'s mutual-exclusion guardrail so callers do not accidentally conflate managed project and siding intent.
- **Enforce on `list`/`search` that `--siding` only matches `type: external` boards:** Rejected because `FLAPBOARD-15` specifies `--siding` as an alias for `--project` filtering identically to `--project`, and callers who want board-type filtering already have `--type siding`.

## 5. Decision Ledger

| ID | Ruling / Decision | Date | Settled in | Built |
| :--- | :--- | :--- | :--- | :--- |
| D-CS1 | Register `--siding` as a repeatable `stringSlice` flag on `flapboard list` and `flapboard search`, mapping directly to the existing `project` query parameter without server/HTTP changes. *(From operator request FLAPBOARD-15 / designer decision — owner may overturn)* | 2026-12-11 | [§2](#2-cli-surface-and-behavior) | No |
| D-CS2 | Reject passing both `--project` and `--siding` together on `list` and `search` with a clear usage error before making any HTTP call, matching `cmdFile`'s mutual-exclusion convention. *(From operator request FLAPBOARD-15 / designer decision — owner may overturn)* | 2026-12-11 | [§2](#2-cli-surface-and-behavior) | No |
| D-CS3 | Keep `flapboard watch --for` filtering (`FLAPBOARD-2`), `--external` on `list`/`search`, and server-side query parameters out of scope. *(From operator request FLAPBOARD-15 / designer decision — owner may overturn)* | 2026-12-11 | [§3](#3-non-goals) | No |

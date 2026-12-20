---
title: "Multi-Project Boards, Explicit Adoption, and First-Time Onboarding"
status: accepted
stage: CURRENT
verified: 2026-12-20
verified_commit: 6484018
covers:
  - internal/model/model.go
  - internal/store/store.go
  - internal/hub/hub.go
  - internal/hub/adopt.go
  - internal/server/server.go
  - internal/server/web_aggregates.go
  - internal/cli/cli.go
  - internal/config/config.go
  - frontend/src/pages/BoardPage.tsx
  - frontend/src/pages/TicketPage.tsx
  - frontend/src/api/useLiveView.ts
tags: [projects, boards, concourse, onboarding, personas, cli, web]
summary: "Explicit project adoption, the inbox holding queue, ticket moves with aliases, project discovery, Concourse active-by-default board semantics, first-time host/client setup, and canonical personas."
---

# Multi-Project Boards, Explicit Adoption, and First-Time Onboarding

**Status:** Source-verified 2026-12-20 against `6484018`.

**UNMEASURED:** Runtime behavior, live HTTP/SSE streaming, browser SPA rendering, and `just deploy` execution were not observed against a running hub for this document; all contracts, defaults, error codes, and Current Values below were verified directly from source files at `6484018`.

Flapboard manages multiple projects on one local-first hub without silent ghost boards or setup ceremony. Managed projects are explicitly adopted via `<store>/<slug>/project.yaml` (`flapboard adopt`), untargeted tickets land in the built-in `inbox` holding queue, `flapboard move` routes tickets across projects while keeping every previous ID resolvable through `aliases`, `flapboard projects` exposes searchable project metadata, and the React SPA Concourse board at `/` defaults to active lifecycle statuses with in-place Server-Sent Events (SSE) updates.

| Component | Lives in |
| :--- | :--- |
| Board types, lifecycle statuses, project/ticket models, ID/slug parsing | [`internal/model/model.go`](../../internal/model/model.go) (`InboxProject`, `NormalizeBoardType`, `ValidStatuses`, `DefaultKinds`, `Project`, `ParseTicketID`, `SearchText`) |
| Explicit project adoption, `inbox` lookup, ticket moves, alias resolution | [`internal/store/store.go`](../../internal/store/store.go) (`AdoptProject`, `getProjectLocked`, `MoveTicketIf`, `findTicketDirLocked`, `ErrProjectNotAdopted`) |
| Adoption orchestration, `--from-inbox` matching, move events | [`internal/hub/hub.go`](../../internal/hub/hub.go), [`internal/hub/adopt.go`](../../internal/hub/adopt.go) (`AdoptProject`, `MoveTicket`) |
| Project/ticket HTTP routes, `X-Actor` write gate, Concourse board filter and aggregates | [`internal/server/server.go`](../../internal/server/server.go) (`requireActor`, `handleListProjects`, `handleWebBoard`), [`internal/server/web_aggregates.go`](../../internal/server/web_aggregates.go) (`isActiveStatus` for sidebar, flow, and survey aggregates) |
| CLI subcommands (`init`, `adopt`, `projects`, `move`, `file`, `doctor`) | [`internal/cli/cli.go`](../../internal/cli/cli.go) (`cmdInit`, `cmdAdopt`, `cmdProjects`, `cmdMove`, `cmdDoctor`, `doctorMode`) |
| Host initialization defaults and bind address | [`internal/config/config.go`](../../internal/config/config.go), [`Justfile`](../../Justfile) (`DefaultBindAddr`, `Init`, `deploy`) |
| Concourse SPA board, ticket detail, and live SSE refresh | [`frontend/src/pages/BoardPage.tsx`](../../frontend/src/pages/BoardPage.tsx), [`frontend/src/pages/TicketPage.tsx`](../../frontend/src/pages/TicketPage.tsx), [`frontend/src/api/useLiveView.ts`](../../frontend/src/api/useLiveView.ts), [`frontend/src/api/liveEvents.tsx`](../../frontend/src/api/liveEvents.tsx), [`frontend/src/api/sse.ts`](../../frontend/src/api/sse.ts) |

**Reads with:** [`founding.md`](../design/founding.md) (canonical Markdown / ephemeral SQLite split), [`board-types-and-external-feedback.md`](../design/board-types-and-external-feedback.md) (managed vs. Siding/`external` board model), [`happy-path-onboarding-and-goldfish/README.md`](./happy-path-onboarding-and-goldfish/README.md) (CLI discovery, error/doctor repair ladder, and Web UI empty states), [`client-auth-without-token-file.md`](./client-auth-without-token-file.md) (client token precedence and `FLAPBOARD_AUTH=proxy`), [`agent-attention-and-duty.md`](./agent-attention-and-duty.md) (`attention` and `watch --for` duty semantics), [`sidings-upstream-github-feedback/README.md`](./sidings-upstream-github-feedback/README.md) (Sidings GitHub filing), [`dense-operator-web-ui/README.md`](./dense-operator-web-ui/README.md) and [`web-ui-persona-flow-decisions.md`](../design/web-ui-persona-flow-decisions.md) (canonical four-persona Web UI contracts).

---

## Vocabulary

- **Concourse:** Flapboard's multi-project Web UI board served at `/` (backed by `GET /v1/ui/board` and `handleWebBoard`), displaying managed adopted lines by default. Distinct from the external-feedback Sidings shelf at `/sidings` (alias `/external`).
- **Adopted line (managed project):** A project explicitly registered via `<store>/<slug>/project.yaml` (`flapboard adopt <slug>` or `POST /v1/projects`) with `type: managed`.
- **`inbox` holding queue:** The built-in synthetic project (`slug: inbox`, prefix `INBOX`) receiving tickets filed without `--project` or `--siding`. It has no `project.yaml` and cannot be adopted explicitly.
- **Siding (`external` board):** An external feedback shelf auto-created on first `flapboard file --siding <source>` (normalized to `type: external` on disk and on the wire). Adopting a Siding slug promotes it to a managed line while preserving existing tickets and its ID prefix.
- **Display ID and alias:** Sequential canonical ID (`<PREFIX>-<N>`) paired with an auto-generated title slug (`<PREFIX>-<N>-<slug>`). When a ticket moves between projects, its previous canonical ID is appended to `aliases` in `ticket.md` and indexed in SQLite `ticket_aliases`.
- **Active statuses:** The four non-terminal, non-paused managed lifecycle statuses shown by default on the Concourse board: `open`, `triaged`, `in_progress`, and `needs_info`.

---

## Invariants

- **No implicit auto-creation of managed projects ([`OQ-1`](#settled-design-decisions)).** `MarkdownStore.getProjectLocked` resolves only `inbox` or projects with an existing `<store>/<slug>/project.yaml`. Filing with an unadopted `--project <slug>` fails with `ErrProjectNotAdopted` (HTTP `404`, code `project_not_adopted`) and tells the caller to omit `--project` (routing to `inbox`) or run `flapboard adopt <slug>`.

  > [!WARNING]
  > Do not reintroduce open-by-default `--project` creation. Typo-prone auto-creation silently spawns ghost boards on disk and in the Concourse project picker. Auto-creation is reserved exclusively for external Sidings (`--siding`).

- **Move-safe ticket identity and forgiving lookup.** `MoveTicketIf` acquires the store mutex, verifies the destination project, allocates the destination's next sequential ID, records the prior ID in `aliases` (deduplicated), rewrites `ticket.md` and comment files, and atomically renames the ticket directory. `ParseTicketID` accepts case-insensitive canonical IDs or slugged display IDs (`tillr-14` or `TILLR-14-sse-reconnect`), and both `MarkdownStore.findTicketDirLocked` and SQLite `Index` fall back to `aliases` after checking canonical IDs first.
- **Active-by-default Concourse filtering ([`OQ-3`](#settled-design-decisions)).** `handleWebBoard` (`internal/server/server.go`) normalizes an absent or blank `status` query parameter to `"active"` and assigns the four-status slice `[]string{"open", "triaged", "in_progress", "needs_info"}` directly to `index.ListFilter.Statuses`. Separately, `isActiveStatus` (`internal/server/web_aggregates.go`) encodes the same four-status set for Concourse sidebar counts, flow aggregates, and active-survey counts. `paused`, `resolved`, `closed`, and `wontfix` are hidden from the default board until the caller selects `status=all` or a specific status.

  > [!WARNING]
  > Do not add `paused` or terminal statuses (`resolved`, `closed`, `wontfix`) to the `status == "active"` filter literal in `handleWebBoard` (`internal/server/server.go`) or to `isActiveStatus` (`internal/server/web_aggregates.go`), do not let those two definitions drift apart, and do not change the omitted-`status` default back to `all`. Mixing terminal history into the default board buries open triage work once a hub accumulates more than a dozen tickets.

- **In-place SPA live updates without full-page reloads.** `BoardPage` (`useLiveView` + `useRouteEvents`) and `TicketPage` (`useEventStream` with `shared: true`) subscribe to `/v1/events` and refresh JSON view models in place with burst-coalesced single-flight re-fetches, preserving scroll position and URL filter state. No `window.location.reload()` call exists in `frontend/src/`.
- **Mandatory write attribution (`X-Actor`).** `Server.requireActor` rejects any write request lacking a non-empty `X-Actor` header with HTTP `400` (`missing_actor`) in all server modes (independent of `--trust-actor-header`), preventing anonymous mutations.
- **Read-gated discovery.** `GET /v1/projects` and `handleWebBoard` filter project summaries, ticket rows, and aggregate counts through the caller's discoverability and read gates; hidden projects are omitted identically to nonexistent projects.

---

## Explicit Project Adoption, Inbox, and Ticket Moves

### Adopting a project (`flapboard adopt` / `POST /v1/projects`)

`flapboard adopt <slug>` creates `<store>/<slug>/project.yaml`, indexes the project in SQLite, and publishes a `project.adopted` event. Supported CLI metadata flags include `--name`, `--description`, `--prefix`, `--repo`, `--kind` (repeatable), `--keyword` (repeatable), `--topic` (repeatable), `--meta key=value` (repeatable), and `--from-inbox <query>`.

- **Reserved `inbox` slug:** Attempting to adopt `inbox` is rejected by `MarkdownStore.AdoptProject`.
- **Re-adoption conflict:** Re-adopting an existing managed project returns `ErrProjectExists` (HTTP `409`, code `project_exists`).
- **Promoting a Siding:** Adopting a slug that already exists as an auto-created `external` Siding promotes it to `managed` while preserving existing tickets and its ID prefix.
- **Migrating `inbox` tickets (`--from-inbox`):** Passing `--from-inbox <query>` searches `inbox` tickets (or scans all `inbox` tickets when the query equals the adopted slug) and moves only tickets with explicit project evidence (`context.target_project`, matching GitHub source/repo, or a complete `project:<slug>` / `@<slug>` mention in title or body), rechecking each ticket canonically under the store lock.

### Untargeted filing into `inbox`

Calling `flapboard file` without `--project` or `--siding` (or `POST /v1/tickets` with an empty `project`) defaults to `model.InboxProject` (`"inbox"`), allocating an `INBOX-<N>-<slug>` ticket directory under `<store>/inbox/`. Passing both `--project` and `--siding` (or compatibility alias `--external`) is rejected on the CLI.

### Moving tickets and resolving aliases (`flapboard move` / `POST /v1/tickets/{id}/move`)

`flapboard move <id> --to <project>` moves a ticket and all of its comments to an adopted destination project:

1. Resolves `<id>` forgivingly (case-insensitive canonical ID, `<ID>-<slug>`, or an existing moved-from alias).
2. If the destination equals the ticket's current project, returns the current ID as a no-op without rewriting files.
3. Otherwise allocates the destination's next sequential ID (reserving moved-from aliases against sequence reuse), appends the old canonical ID to `aliases`, writes updated Markdown/comments, renames the directory atomically, updates SQLite + FTS5 (`ticket_aliases`), and emits `ticket.moved`.
4. Subsequent lookups on `GET /v1/tickets/{id}`, CLI `show`/`comment`/`update`/`move`, and subscription operations accept the old alias and resolve it to the current canonical ticket (subject to read-scope checks, which return HTTP `404 not_found` on cross-scope access).

---

## Project Discovery

`flapboard projects` (`GET /v1/projects`) eliminates guesswork when humans or agents select a `--project` or `--siding` slug:

- **Query parameters:** `q` performs case-insensitive token search across each project's `SearchText` (concatenating `slug`, `display_name`, `description`, `id_prefix`, `repo`, `keywords`, and `metadata` keys/values; `topics` are stored in `project.yaml` but are not included in `SearchText`). `type` filters by `managed` or `external` (`siding` / `sidings` normalize to `external` server-side; unrecognized types return HTTP `400 invalid_type`). Optional `can_file=true` further filters results to projects the caller may file into (`judgeFiling`) and includes `"can_file": true` in the response (invalid values return HTTP `400 invalid_can_file`).
- **Response payload:** Returns `{"projects": [...]}` (never `null`), where each `ProjectSummary` includes canonical project metadata alongside `open_count` and `total_count`. When filtering by `type=external`, `inbox` is included only if it has a positive ticket count.
- **Single-project inspection:** `flapboard projects show <slug>` fetches `GET /v1/projects` and matches `<slug>` case-insensitively on the client (no separate `/v1/projects/{slug}` GET route), failing with `project "<slug>" not found` when absent or outside read scope.

---

## Concourse Board Semantics and Live Updates

### Managed scope and status filtering

When `GET /v1/ui/board` (serving the Concourse React SPA at `/`) is requested without `?project=`, `handleWebBoard` restricts rows to `type: managed` boards within the caller's allowed projects (Sidings live on `/sidings` / `/external`).

Status query semantics:

- **Omitted or `status=active` (default):** `handleWebBoard` directly sets `f.Statuses = []string{"open", "triaged", "in_progress", "needs_info"}`. `BoardPage` displays an empty URL parameter as `active (default)` and omits blank params when updating the URL.
- **`status=all`:** Applies no status filter, exposing `paused` and terminal tickets (`resolved`, `closed`, `wontfix`).
- **Any other value:** Filters to that single exact lifecycle status.
- **`draft` separation:** `draft` is a separate boolean (`Ticket.Draft`), not a member of `ValidStatuses`; it is not selected via the Concourse status dropdown.
- **CLI filing boundary:** When rows are present, `BoardPage` keeps general filing off the browser and exposes a collapsed disclosure (`Add a project or file a ticket on the CLI`) with copyable `flapboard adopt` and `flapboard file` commands.

### Live SSE updates and ticket detail boundaries

- **Board live refresh:** `BoardPage` uses `useLiveView`, which joins the router-root `/v1/events` stream via `useRouteEvents` (or opens its own stream outside `LiveEventsProvider`). Incoming events and reconnects are burst-coalesced over a short throttle window and trigger a single-flight JSON re-fetch of `/v1/ui/board` (retaining the last good view with a retry prompt on error).
- **Ticket live refresh:** `TicketPage` (`GET /v1/ui/tickets/{id}`) subscribes to `/v1/events` via `useEventStream({ shared: true })` and filters incoming payloads with `eventConcernsTicket` to events matching the viewed ticket's canonical ID, display ID, dependency edges, `resync_required` / `store.reindexed`, or reconnect, ignoring unrelated ticket traffic so scrolling and reading are never disrupted.
- **Ticket inspector metadata:** `TicketPage` renders `Project`, `Kind`, `Status`, `Priority`, `Severity`, `Reporter`, `Trust`, `Provenance`, `Sensitivity`, `Created`, `Updated`, `Formerly` (aliases), `Topics`, `Labels`, `Watchers`, and `External`. It does not expose local filesystem `ticket.md` paths on the ticket page, keeping browser views decoupled from host store paths.

---

## First-Time Host and Client Setup

### Host initialization and service deployment

- **`flapboard init` (`config.Init`):** Creates the config directory (`0700`), store directory (`0755`), and SQLite parent directory; reuses an existing non-empty sibling `<config-dir>/token` or generates a new `0600` token; writes `config.yaml` only if absent (preserving existing configs); and prints shell export hints (`FLAPBOARD_URL`, `FLAPBOARD_TOKEN`) plus `stderr` pointers to `serve`, `doctor`, and `adopt`.
- **`just deploy`:** Host-only convenience recipe (refuses to run inside a YOLO jail) that builds/installs the binary to `$GOBIN`/`$GOPATH/bin`, runs `flapboard init`, runs server-mode `flapboard doctor`, installs/restarts `flapboard.service` under `systemctl --user` when available, and polls `/v1/health` until an `epoch` response confirms the daemon is live.

### Client/sandbox setup and `doctor` auto-detection ([`OQ-2`](#settled-design-decisions))

Clients and sandboxed agent workspaces connect by setting `FLAPBOARD_URL` (or `client_url` in `config.yaml`), `FLAPBOARD_ACTOR` (or per-command `--as`), and either bearer credentials or `FLAPBOARD_AUTH=proxy`.

When `flapboard doctor` runs with `--client`, `--url`, `FLAPBOARD_URL`, or a `client_url`-only `config.yaml` (empty `store_dir`), `doctorMode` selects client mode automatically unless `--server` is passed, probing remote `/v1/health` and authenticated `/v1/projects` without opening or creating a local store or `flapboard.db`. Exact auth-mode precedence and fallback warnings are owned by [`client-auth-without-token-file.md`](./client-auth-without-token-file.md); exact `doctorMode` rules, check inventories, and `fix:` repair mappings are owned by [`happy-path-onboarding-and-goldfish/error-ladder-and-doctor.md`](./happy-path-onboarding-and-goldfish/error-ladder-and-doctor.md).

---

## Canonical Personas and Reference Workflows

Per [`OQ-6`](../design/web-ui-persona-flow-decisions.md#3-layout-gate--canonical-personas) in [`web-ui-persona-flow-decisions.md`](../design/web-ui-persona-flow-decisions.md), all Flapboard UX and onboarding documentation uses the single canonical four-persona cast defined in [`dense-operator-web-ui/README.md`](./dense-operator-web-ui/README.md#persona-definitions), alongside autonomous CLI consumer agents (reconciling earlier exploratory user stories that had cast Maya as a single-maintainer filer and Priya as an upstream maintainer agent):

1. **Maya — Fleet Operator (cross-workspace triage):** Operates 4–20 adopted lines and sandboxes on one hub. Uses `flapboard adopt` to register new lines, `flapboard move` to clear `inbox`, `/` Concourse (active-by-default) to spot cross-line bottlenecks and active surveys, and `/sidings` to track upstream friction.
2. **Sam — Project Maintainer (single-line owner):** Runs host deployment (`just deploy`, `flapboard init`, `flapboard doctor`) and owns one adopted line (`/?project=<slug>`), triaging incoming issues, replying to surveys, and filing upstream GitHub issues from Sidings.
3. **Priya — Host Human Approver (irreversible-action gatekeeper):** Holds the host-signed `v1` browser session cookie, reviews and approves `/outbox` gates and ticket approvals, and monitors Concourse triage using human-readable display IDs (`TILLR-14-sse-reconnect`) and forgiving short IDs (`tillr-14`).
4. **Derek — Scoped Consumer / Read-Only Reader (`v2` consumer, `--read-only` viewer, or solo local operator):** Reads active Concourse tickets, published roadmaps, and ticket threads with zero terminal clutter (`status=active` default) and no broken admin controls.
5. **Kai — Autonomous Consumer Agent (sandbox CLI participant):** Discovers board slugs via `flapboard projects`, searches FTS5 before filing (`flapboard search "<query>" --project <slug> --json`), pipes reproductions via stdin (`flapboard comment <ID> --body-file -`), and subscribes via `flapboard watch` (see [`agent-attention-and-duty.md`](./agent-attention-and-duty.md)).

---

## Scope Boundaries

- **Client token resolution and `FLAPBOARD_AUTH=proxy`:** Owned by [`client-auth-without-token-file.md`](./client-auth-without-token-file.md); not duplicated here.
- **CLI discovery (`--help`, `docs`, `__schema`), `doctor` check inventories/repairs, `stderr` forward pointers, and Web UI empty states:** Owned by [`happy-path-onboarding-and-goldfish/README.md`](./happy-path-onboarding-and-goldfish/README.md).
- **Siding upstream GitHub filing and `/feedback`:** Owned by [`sidings-upstream-github-feedback/README.md`](./sidings-upstream-github-feedback/README.md).
- **Agent attention queues, mentions, and `watch --for` filtering:** Owned by [`agent-attention-and-duty.md`](./agent-attention-and-duty.md).

---

## Current Values

Source-verified at `6484018` (UNMEASURED at runtime). Values owned by [`client-auth-without-token-file.md`](./client-auth-without-token-file.md) or [`happy-path-onboarding-and-goldfish/README.md`](./happy-path-onboarding-and-goldfish/README.md) are intentionally omitted here to avoid duplication.

| Setting | Value | Defined in |
| :--- | :--- | :--- |
| Built-in holding queue slug / ID prefix | `inbox` / `INBOX` (`built_in: true`) | [`internal/model/model.go`](../../internal/model/model.go) (`InboxProject`, `InboxProjectMeta`) |
| Built-in board types | `managed`, `external` (aliases `siding`, `sidings` normalize to `external`) | [`internal/model/model.go`](../../internal/model/model.go) (`NormalizeBoardType`) |
| Managed lifecycle statuses | `open`, `triaged`, `in_progress`, `needs_info`, `paused`, `resolved`, `closed`, `wontfix` | [`internal/model/model.go`](../../internal/model/model.go) (`ValidStatuses`) |
| Concourse default active statuses | `open`, `triaged`, `in_progress`, `needs_info` (`status=active`; unfiltered `status=all`) | [`internal/server/server.go`](../../internal/server/server.go) (`handleWebBoard` row filter literal); [`internal/server/web_aggregates.go`](../../internal/server/web_aggregates.go) (`isActiveStatus` for sidebar, flow, and survey aggregates) |
| Default ticket kinds | `bug`, `feature`, `idea`, `question`, `task`, `discussion`, `pr` | [`internal/model/model.go`](../../internal/model/model.go) (`DefaultKinds`) |
| Project slug regex | `^[a-z][a-z0-9]*(?:-[a-z][a-z0-9]*)*$` | [`internal/model/model.go`](../../internal/model/model.go) (`ValidateProjectSlug`) |
| Forgiving ticket ID regex | `^([A-Za-z][A-Za-z0-9]*(?:-[A-Za-z][A-Za-z0-9]*)*)-([0-9]+)(?:-.*)?$` | [`internal/model/model.go`](../../internal/model/model.go) (`ParseTicketID`) |
| Unadopted project error | `ErrProjectNotAdopted`; HTTP `404`, code `project_not_adopted` | [`internal/store/store.go`](../../internal/store/store.go), [`internal/server/server.go`](../../internal/server/server.go) |
| Already-adopted conflict error | `ErrProjectExists`; HTTP `409`, code `project_exists` | [`internal/store/store.go`](../../internal/store/store.go), [`internal/server/server.go`](../../internal/server/server.go) |
| Missing `X-Actor` write error | HTTP `400`, code `missing_actor`, `"X-Actor header is required on write endpoints"` | [`internal/server/server.go`](../../internal/server/server.go) (`Server.requireActor`) |
| Default host bind address | `127.0.0.1:8311` | [`internal/config/config.go`](../../internal/config/config.go) (`DefaultBindAddr`) |
| `flapboard init` default paths | Config `${XDG_CONFIG_HOME:-~/.config}/flapboard/config.yaml`, store `${XDG_DATA_HOME:-~/.local/share}/flapboard/store`, DB `${XDG_STATE_HOME:-~/.local/state}/flapboard/flapboard.db` (or legacy data-dir DB if present) | [`internal/config/config.go`](../../internal/config/config.go) (`Init`) |
| Generated host token format & mode | `fb_<64 hex chars>`, file mode `0600` | [`internal/config/config.go`](../../internal/config/config.go) (`Init`) |
| `just deploy` health probe | `GET /v1/health`, up to `40` attempts at `250 ms` intervals | [`Justfile`](../../Justfile) (`deploy`) |
| Core project & board HTTP routes | `GET/POST /v1/projects`, `PATCH /v1/projects/{slug}`, `POST /v1/tickets`, `GET /v1/tickets/{id}`, `POST /v1/tickets/{id}/move`, `GET /v1/ui/board`, `GET /v1/ui/tickets/{id}`, `GET /v1/events` | [`internal/server/server.go`](../../internal/server/server.go), [`internal/server/ui_api.go`](../../internal/server/ui_api.go) |
| Concourse board query limit | `200` tickets | [`internal/server/server.go`](../../internal/server/server.go) (`handleWebBoard`) |
| SPA SSE refresh burst coalesce | `150 ms` | [`frontend/src/api/useLiveView.ts`](../../frontend/src/api/useLiveView.ts) (`useLiveView`) |

---

## Settled Design Decisions

| ID | Decision | Settled |
| :--- | :--- | :--- |
| `OQ-1` | **No implicit project auto-creation.** Filing with `--project <slug>` refuses unadopted projects; omitting `--project` routes to the built-in `inbox` holding queue; `flapboard adopt <slug>` creates `<store>/<slug>/project.yaml`; `flapboard move <id> --to <project>` reassigns sequential IDs while preserving previous IDs in `aliases`. | 2026-12-06 |
| `OQ-4` | **Add `flapboard projects` (`GET /v1/projects`).** Return adopted projects (`slug`, `display_name`, `description`, `id_prefix`, `kinds`, open/total counts) with searchable metadata (`?q=`), board-type filtering (`?type=`), and optional filing-permission filtering (`?can_file=true`). | 2026-12-06 |
| `OQ-2` | **Auto-detect client mode in `flapboard doctor`.** Select client mode automatically when remote client settings (`FLAPBOARD_URL`, `--url`, or `client_url`-only config) are present, probing `/v1/health` and authenticated `/v1/projects` without touching local store or SQLite. | 2026-12-11 |
| `OQ-3` | **Default Concourse `GET /` board to active statuses.** Show `open`, `triaged`, `in_progress`, and `needs_info` by default with an explicit `all statuses` (`status=all`) option. | 2026-12-11 |
| `OQ-6` | **Align user-story personas to the canonical four-persona cast.** Maya (Fleet Operator), Sam (Project Maintainer), Priya (Host Human Approver), and Derek (Scoped Consumer / Read-Only Reader) from [`dense-operator-web-ui/README.md`](./dense-operator-web-ui/README.md#persona-definitions) are the single canonical cast (from [`web-ui-persona-flow-decisions.md`](../design/web-ui-persona-flow-decisions.md#3-layout-gate--canonical-personas)). | 2026-12-19 |

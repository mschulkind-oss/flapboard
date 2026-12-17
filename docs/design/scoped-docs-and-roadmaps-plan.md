---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
next: "Execute Task dr-7 (dr-1 through dr-6 are implemented on main)."
depends-on:
  - ./scoped-docs-and-roadmaps.md
---

# Scoped Docs, Network-Synced Roadmaps, and Compartments — Companion Build Plan

**Status:** 2026-12-13. Completed against the tree, written against `4e24556`.
**Design:** [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md).

> **Precedence.** [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md) owns all behavioral decisions (`D1`–`D7`, [`OQ-DR1`](./scoped-docs-and-roadmaps.md#OQ-DR1), [`OQ-DR2`](./scoped-docs-and-roadmaps.md#OQ-DR2), [`OQ-DR3`](./scoped-docs-and-roadmaps.md#OQ-DR3)). The tree wins on cosmetic fact; this plan is advice and is the first thing to be wrong. Never twist the code to match the plan.
>
> **Stop and report; do not commit** if a predicted red test fails to fail, a named file is dirty with unrelated work, a named symbol is missing, the fix requires files outside the task's fence, or an unrelated gate fails.

---

## Map

| Path | Change |
| :--- | :--- |
| `internal/model/model.go` | `Project.Boundary`, `Project.Docs`, `RoadmapSnapshot`, `RoadmapEntry`, `DocEntry`, `SnapshotDiff`, `KindRoadmap`, `BridgeSyncPayload`, `BridgeOutboxItem` |
| `internal/model/model_test.go` | Unit tests for boundary defaults, visibility defaults, repo-key normalization, bridge payload/outbox types |
| `internal/config/config.go` | Consumer human principals (`WebAuthConfig.Consumers`), `Bridges []BridgeConfig` + validation & relative `TokenFile` resolution |
| `internal/config/config_test.go` | Config parsing & validation tests for boundaries, consumers, and bridges |
| `internal/policy/policy.go` | `read`/`discover`/`sync`/`bridge` actions, compartment matrix, visibility tier gating, `PrincipalConsumer`, `PrincipalBridge` |
| `internal/policy/policy_test.go` | Unit, property, and `FuzzPolicyEvaluate` seed cases for compartments, fail-closed visibility, consumers, and bridge principals |
| `internal/store/snapshots.go` | **new** — atomic hub-side `<store>/<project>/snapshots/` persistence |
| `internal/store/snapshots_test.go` | **new** — atomic snapshot round-trip and empty-snapshot tests |
| `internal/store/bridge_outbox.go` | **new** — atomic canonical `<store>/.bridge_outbox/BO-<N>.yaml` persistence for `cross_trust` outbound bridge writes |
| `internal/store/bridge_outbox_test.go` | **new** — bridge outbox CRUD round-trip tests |
| `internal/index/index.go` | Schema v18 (`roadmap_entries`, `project_docs`), queue exclusion for `kind = 'roadmap'` |
| `internal/index/index_test.go` | Update schema version assertion (`"18"`), snapshot index & queue exclusion tests |
| `internal/hub/roadmap.go` | **new** — pure `DiffRoadmapSnapshots`, `SyncRoadmap`, `SyncDocs` (including hub-side `Project.Docs.EffectiveVisibilityForPath` sidecar visibility resolution), lazy materialization, rename/vanish catch-up |
| `internal/hub/hub.go` | `depends_on` roadmap repo-key hook; `bridgeTransport` field & `SetBridgeTransport` |
| `internal/hub/bridge.go` | **new** — `BridgeTransport`, `HTTPBridgeTransport`, `BridgeSync`, `ExportBridgePayload`, `ApplyBridgePayload`, bridge outbox approve/reject |
| `internal/hub/roadmap_test.go` | **new** — pure diff, Jaccard rename, vanish -> `needs_info`, lazy materialization tests |
| `internal/hub/bridge_test.go` | **new** — `same_trust` auto-sync, `cross_trust` source/destination `/outbox` gating, direction (`push`/`pull`/`bidirectional`), loop prevention, conflict handling tests |
| `internal/server/server.go` | Compartment filtering on read/search/SSE/counts; roadmap/doc sync & read HTTP routes; bridge routes, `humanCodes` map update, outbox bridge wiring |
| `internal/server/human_auth.go` | Named consumer human principals (`v2` signed cookie), `hasAdminHumanSession` vs `hasValidHumanSession`, `/v1/auth/human-code?principal=...` |
| `internal/server/policy_api.go` | Consumer principal & explicit `bound` resolution in `principalFromRequest`, `apiReadContext`, `webReadContext` |
| `internal/server/bridge_api.go` | **new** — `POST /v1/bridges/{name}/sync`, `GET /v1/bridges/{name}/export`, `POST /ui/outbox/bridge/{id}/approve`, `POST /ui/outbox/bridge/{id}/reject` |
| `internal/server/bridge_api_test.go` | **new** — end-to-end two-hub HTTP bridge sync & `/outbox` approval tests |
| `internal/server/roadmap_api_test.go` | **new** — HTTP `404` isolation, `413` payload cap, `200` hash no-op, lazy materialize tests |
| `internal/web/embed.go` | `RoadmapData`, sidebar compartment filtering, source verification display helpers, `OutboxData.BridgeOutboxItems` |
| `internal/web/templates/outbox.html` | Render pending `cross_trust` outbound bridge writes with host-admin approve/reject forms |
| `internal/web/templates/roadmap.html` | **new** — per-project Roadmap & Docs tab template |
| `internal/web/templates/board.html` | Add Roadmap tab link in project navigation |
| `internal/web/static/style.css` | Styles for Roadmap tab, verification status/warning banner, visibility pills |
| `internal/web/embed_test.go` | Render tests for Roadmap tab, publication/verification status, visibility pills |
| `internal/cli/cli.go` | Dispatch `roadmap` command and update `printUsage` (matching `commandRegistry`) |
| `internal/cli/roadmap.go` | **new** — checkout Markdown/frontmatter parsers, `flapboard roadmap sync`, `flapboard roadmap <project>`, and `flapboard docs sync` |
| `internal/cli/roadmap_test.go` | **new** — unit & CLI tests for roadmap/doc parsing, sync, no-op, error handling without checkout mutation, and `roadmap <project>` |
| `internal/cli/docs.go` | Dispatch `flapboard docs sync` while preserving Goldfish L2 `flapboard docs`; register `roadmap` in `commandRegistry` |
| `internal/cli/policy.go` | Add `--visibility`, `--boundary`, and `--audience` flags to `cmdPolicyExplain` and update `printPolicyUsage` |
| `internal/cli/policy_test.go` | CLI tests for `policy explain --action read|discover` with `--visibility`/`--boundary`/`--audience` |
| `internal/cli/cli_test.go` | Verify Goldfish `--help`/`docs --output json` compatibility with `roadmap` and `docs sync` |

---

## Reuse

- **Policy engine (`internal/policy/policy.go`):** Reuse `Engine.Evaluate`, `effectRank` (`forbid > require_human > allow`), `PrincipalFromToken` (`internal/policy/policy.go:93`), and `evalPolicyRule` (`:849`). Never read `X-Actor` for authorization (`internal/server/policy_api.go:46`).
- **Config & atomic writes (`internal/config/config.go`):** Reuse `writeFileAtomic` (`:741`) and `ProjectConfig` (`:363`).
- **Markdown store (`internal/store/store.go`):** Reuse `MarkdownStore` mutex pattern and `writeFileAtomic` (`:1180`) for hub-side snapshot JSON files; never write into repo checkouts.
- **SQLite index (`internal/index/index.go`):** Mirror `ListSurveys` (`:2938`) and `buildFilterSQL` (`:1751`) to keep `kind: roadmap` separated from the default ticket queue.
- **Human auth (`internal/server/human_auth.go`):** Reuse `signHumanSessionCookie` (`:66`) and `verifyHumanSessionValue` (`:74`) to encode optional consumer principal IDs (`v2` or additive claim, keeping `v1` host-admin cookies valid).
- **CLI helpers (`internal/cli/cli.go`):** Reuse `parseVariadicFlags`, `newClientWithStderr`, and `writeIndentedJSON`.

---

## House Style & Traps

- **Safe client/server transitions (Constraint):** Every YAML, JSON, SQLite, and HTTP addition must be additive with `omitempty` / defaults so older `ticket.md` and `project.yaml` files remain valid.
- **Write ordering (Constraint):** Always acquire the store mutex and atomically write canonical files (`ticket.md` / `snapshots/*.json`) *before* updating SQLite or publishing to `pubsub`.
- **Fail-closed visibility (Constraint):** Omitted visibility on any doc, rule, or roadmap item defaults to `private`. Both compartment policy and item visibility must allow access.
- **Zero leakage on `404` (Constraint):** Unreadable projects, roadmap items, or docs must return `404` and be omitted from search, sidebar counts, and SSE streams.
- **Schema version test (Trap):** Bumping `targetSchemaVersion` in `internal/index/index.go:413` from `"17"` to `"18"` requires updating the hardcoded version assertion in `internal/index/index_test.go`.
- **Default queue separation (Trap):** `kind: roadmap` tickets must not appear in default `flapboard list` or `/` board views unless explicitly requested or viewed on the Roadmap tab (same separation as Surveys).
- **CI gates (Constraint):** `Justfile` `lint-ci` runs `gofmt`, `go vet`, `staticcheck`, `statemap check`, and `scripts/test-changelog-section.sh`.

---

Fences list exact repository-relative files, including planned new files, not directories or globs. Delivery classification must inspect the task and current tree rather than copy the fence. If additional files are necessary, stop and report the required fence correction before writing them.

## Tasks

### Task dr-1: Compartment boundaries, fail-closed visibility, and `read`/`discover` policy engine

- **After:** none
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Every adopted project has `boundary` in `project.yaml` (default `"personal"` when unset): `oss`, `personal`, `family`, or `work` (extensible per hub).
  - `internal/policy` evaluates pure `(principal, action, target_project, item_visibility, audience_tags) -> allow | deny | require_human` with zero DB or network I/O.
  - Same-compartment reads are allowed for authenticated principals; cross-compartment reads are denied by default unless explicitly permitted (e.g., `work -> oss` or explicit rule).
  - `send` (`ticket:file`) never implies `read` or `discover`.
  - Visibility tiers (`public`, `peers`, `private`) strictly fail closed: omitted visibility metadata defaults to `private`.
- **Preconditions:** Worktree clean on lane branch; `internal/policy/policy.go` and `internal/model/model.go` match the map above.
- **Tests first:** Add unit and property tests in `internal/policy/policy_test.go` and `internal/model/model_test.go`:
  1. `Project.EffectiveBoundary()` defaults to `"personal"`; `ProjectDocsConfig` visibility defaults to `"private"`.
  2. Cross-compartment `read`/`discover` denied by default; `work -> oss` allowed when configured; `ticket:file` grant does not grant `ticket:read`.
  3. Omitted visibility fails closed (`private`); caller receives item only when both compartment and visibility permit.
  - Red command: `go test -timeout 60s -run 'Test(Compartment|Visibility|Boundary)' ./internal/policy/... ./internal/model/...`
- **Change:**
  - `internal/model/model.go`: add `Boundary`, `Docs *ProjectDocsConfig` on `Project`; `EffectiveBoundary()`; `KindRoadmap = "roadmap"`.
  - `internal/policy/policy.go`: add `ActionProjectDiscover`, `ActionDocRead`, `ActionRoadmapRead`, `ActionRoadmapSync`, `ActionDocSync`, `ActionBridgeSync`; extend `Resource` with `TargetBoundary`, `Visibility`, `AudienceTags`; evaluate compartment + visibility in `Engine.Evaluate` / `evalBuiltin`.
- **Gates:**
  - `go test -timeout 60s ./internal/model/... ./internal/policy/...`
  - `just check-fast`
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`.
- **Commit message:** `feat(policy): add compartment boundaries, fail-closed visibility, and read/discover actions`
- **Criteria:**
  - **c1:** `Project.Boundary` (default `personal`) and sidecar `Docs` config exist in `internal/model` with fail-closed `private` visibility default.
  - **c2:** `internal/policy` evaluates pure `read`/`discover` compartment and visibility decisions (`send` never implies `read`) and passes unit, property, and fuzz tests.

### Task dr-2: Network-first snapshot model, pure diff engine, and canonical store/index persistence

- **After:** dr-1
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Doc-backed roadmap entries key by repo-relative path (e.g., `docs/design/scoped-docs-and-roadmaps.md`); heading-backed entries key by `(roadmap_path, section_slug, normalized_item_slug)`.
  - Duplicate slugs in one section append a deterministic ordinal suffix (`-2`, `-3`) and emit a non-fatal sync warning.
  - Pure `DiffRoadmapSnapshots(prev, incoming)` computes `(added, updated, removed, suspected_renames)` without disk or SQLite I/O; token Jaccard similarity `>= 0.5` in the same section flags `SuspectedRenames`.
  - Maximum snapshot payload is `1 MiB`; identical `content_hash` payloads return `200 OK` as a no-op; empty snapshots clear unmaterialized entries while preserving materialized tickets.
- **Preconditions:** `dr-1` landed; `internal/index/index.go` is at `targetSchemaVersion = "17"`.
- **Tests first:** Add tests in `internal/hub/roadmap_test.go`, `internal/store/snapshots_test.go`, and `internal/index/index_test.go`:
  1. Pure `DiffRoadmapSnapshots` covering doc-backed stability, heading-backed keys, duplicate slug `-2`/`-3` ordinals, and Jaccard `>= 0.5` rename detection.
  2. Atomic snapshot write/read under `<store>/<project>/snapshots/` with zero repo checkout writes.
  3. Schema v18 `roadmap_entries` and `project_docs` round-trip, `content_hash` idempotency, and `kind: roadmap` exclusion from default `ListTickets` queries.
  - Red command: `go test -timeout 60s -run 'Test(RoadmapDiff|SnapshotStore|SchemaVersion)' ./internal/hub/... ./internal/store/... ./internal/index/...`
- **Change:**
  - `internal/model/model.go`: add `RoadmapSnapshot`, `RoadmapEntry`, `DocEntry`, `SnapshotDiff`, and `NormalizeRepoKey` helpers.
  - `internal/store/snapshots.go` (new): atomic `SaveRoadmapSnapshot`, `LoadRoadmapSnapshot`, `SaveDocsSnapshot`, `LoadDocsSnapshot`.
  - `internal/index/index.go`: bump `targetSchemaVersion` to `"18"`, add `roadmap_entries` and `project_docs` tables, `UpsertRoadmapSnapshot`, `UpsertDocsSnapshot`, `ListRoadmapEntries`, `ListProjectDocs`, and default queue exclusion for `kind = 'roadmap'`.
  - `internal/hub/roadmap.go` (new): pure `DiffRoadmapSnapshots` (exact tokenizer is **cheap** — lowercase alphanumeric word tokens), `SyncRoadmap`, `SyncDocs`.
- **Gates:**
  - `go test -timeout 60s ./internal/store/... ./internal/index/... ./internal/hub/...`
  - `just check-fast`
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/store/snapshots.go`, `internal/store/snapshots_test.go`, `internal/index/index.go`, `internal/index/index_test.go`, `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`.
- **Commit message:** `feat(roadmap): add network-first snapshot store, pure diff engine, and schema v18`
- **Criteria:**
  - **c1:** Pure `DiffRoadmapSnapshots` computes deterministic repo keys, ordinal suffixes, and `>= 0.5` Jaccard suspected renames without I/O.
  - **c2:** Hub-side atomic snapshot store, SQLite schema v18 (`roadmap_entries`, `project_docs`), `content_hash` no-op, and default queue exclusion for `kind: roadmap` pass tests.

### Task dr-3: Lazy materialization, rename-drift catch-up, and vanished-key `needs_info` wake

- **After:** dr-2
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Unmaterialized roadmap entries create zero tickets on sync.
  - First `watch`, `comment`, or `depends_on` against an unmaterialized repo key atomically creates one `kind: roadmap` ticket bound to `source_ref` and links any originating tickets named in the entry.
  - Subsequent `roadmap sync` updating a materialized item's milestone, priority, or status updates the ticket and fires `ticket.updated` / `ticket.status_changed`.
  - Suspected renames notify the owning project's watcher for rebind; vanished materialized keys without a rename move the ticket to `needs_info` and emit a wake event for the owning project's watcher (Flapboard remains LLM-free).
- **Preconditions:** `dr-2` landed.
- **Tests first:** Add tests in `internal/hub/roadmap_test.go`:
  1. Lazy materialization creates exactly one `kind: roadmap` ticket on first interaction; repeated interactions reuse it.
  2. Subsequent `SyncRoadmap` updates materialized ticket fields and publishes `ticket.updated` / `ticket.status_changed`.
  3. Vanished key moves materialized ticket to `needs_info` and emits wake event; suspected rename emits rebind event.
  - Red command: `go test -timeout 60s -run 'Test(LazyMaterialize|VanishedKey|SuspectedRename)' ./internal/hub/...`
- **Change:**
  - `internal/hub/roadmap.go`: add `MaterializeRoadmapEntry` (under store mutex, writing `ticket.md` before SQLite/pubsub), wire `SyncRoadmap` to update materialized tickets, transition vanished keys to `needs_info`, and emit rename/vanish wake events.
  - `internal/hub/hub.go`: hook `depends_on` resolution to recognize repo keys and materialize on demand.
- **Gates:**
  - `go test -timeout 60s ./internal/hub/... ./internal/index/...`
  - `just check-fast`
- **Fences:** `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`, `internal/hub/hub.go`, `internal/hub/hub_test.go`, `internal/index/index.go`, `internal/index/index_test.go`.
- **Commit message:** `feat(roadmap): add lazy materialization, rename-drift catch-up, and vanished-key wake`
- **Criteria:**
  - **c1:** First `watch`, `comment`, or `depends_on` atomically materializes one `kind: roadmap` ticket bound to `source_ref`.
  - **c2:** Subsequent syncs propagate updates to materialized tickets, flag suspected renames, and move vanished keys to `needs_info` with watcher wake events.

### Task dr-4: Compartment enforcement on HTTP read/search/SSE/counts & Sync/Roadmap APIs

- **After:** dr-3, item-ticket-dependency-graphs-tg-1a
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Unreadable projects, roadmap items, and docs return `404` and are omitted from search, counts, SSE events, and sidebar listings.
  - `POST /v1/projects/{slug}/roadmap/sync` and `POST /v1/projects/{slug}/docs/sync` enforce `1 MiB` payload limit (`413 Payload Too Large`) and `content_hash` `200 OK` no-op.
  - `GET /v1/projects/{slug}/roadmap`, `GET /v1/projects/{slug}/docs`, and `GET /v1/projects/{slug}/docs/{path...}` enforce compartment + visibility gating.
- **Preconditions:** `dr-3` landed.
- **Tests first:** Add `internal/server/roadmap_api_test.go`:
  1. Disallowed compartment caller receives `404` on `GET /v1/tickets/{id}`, `GET /v1/projects/{slug}/roadmap`, `GET /v1/projects/{slug}/docs`, and zero leaked hits/counts in `GET /v1/search`, `GET /v1/projects`, and `GET /v1/events`.
  2. `POST /v1/projects/{slug}/roadmap/sync` returns `413` above `1 MiB`, `200` no-op on identical `content_hash`, and `POST /v1/projects/{slug}/roadmap/materialize` (or `watch`/`comment` on repo key) materializes once.
  - Red command: `go test -timeout 60s -run 'Test(CompartmentHTTP|RoadmapSyncAPI|DocsSyncAPI)' ./internal/server/...`
- **Change:**
  - `internal/server/server.go`: register roadmap/docs sync and read routes; apply `s.policyEngine().Evaluate` (`ActionTicketRead`, `ActionProjectDiscover`, `ActionRoadmapRead`, `ActionDocRead`) in `handleListProjects`, `handleListTickets`, `handleGetTicket`, `handleSearch`, `handleEvents`, and `handleAttention`.
- **Gates:**
  - `go test -timeout 60s ./internal/server/...`
  - `just check-fast`
- **Fences:** `internal/server/server.go`, `internal/server/server_test.go`, `internal/server/roadmap_api_test.go`.
- **Commit message:** `feat(server): enforce compartment read/discover isolation and add roadmap/docs sync APIs`
- **Criteria:**
  - **c1:** All HTTP read, search, SSE, and count endpoints filter by compartment + visibility with `404` and zero existence leakage.
  - **c2:** Roadmap/docs sync (`1 MiB` `413` limit, `content_hash` `200` no-op) and read/materialize endpoints pass HTTP tests.

### Task dr-5: Single-admin named human consumers & bounded instance-to-instance bridge

- **After:** dr-4
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - **Single-admin consumer access (`FLAPBOARD-18`, designer mechanism `D4` in [`§3.2`](./scoped-docs-and-roadmaps.md#32-single-admin-family-access-and-bounded-bridging)):**
    - `web_auth.consumers` (`[]ConsumerConfig`: required slug `name`, optional `projects`, optional `boundaries`).
    - Host admin mints one-time links via `POST /v1/auth/human-code?principal=<name>` (accepting `<name>` or `human:<name>`, validated against `web_auth.consumers`; unknown/malformed names fail with `400`/`404`). Host-admin cookies remain `v1.<unix>.<hmac>`; consumer cookies use `v2.<unix>.<name>.<hmac>` and fail closed if `<name>` is removed from `web_auth.consumers`. Cookie refresh preserves the caller's session identity and never promotes `v2` to `v1`.
    - `Principal.IsHuman` is strictly the host-admin human-approval flag (`EffectRequireHuman`). Only `v1` host-admin cookies yield `HumanPrincipal()` (`Kind: PrincipalHuman`, `IsHuman: true`). Consumer `v2` cookies yield `ConsumerHumanPrincipal(name, projects)` (`ID: "human:<name>"`, `Kind: PrincipalConsumer`, `IsHuman: false`).
    - `hasValidHumanSession(r)` accepts `v1` or `v2` for shared read access (`/`, `/outbox`, `/surveys`, `/tickets/{id}`, `/ui/events`, read-only `/v1` human-session routes); `hasAdminHumanSession(r)` accepts `v1` only and gates `requireHumanApproval` (all `/ui/outbox/...` approve/reject/gate POSTs, `/ui/github/enable`, `POST /v1/tickets/{id}/upstream`) and the Web UI `HumanAuthenticated` unlock badge.
    - `PrincipalConsumer` is excluded from `isHubLevelPrincipal` (denied `roadmap:sync`, `doc:sync`, `bridge:sync`, and all `require_human` gates) and allowed `read`/`discover` on its resolved `projects`/`boundaries` (non-nil `bound` slice failing closed when empty; all hub projects when both are empty, subject to explicit `forbid` rules).
  - **Bounded instance-to-instance bridge ([`OQ-DR2`](./scoped-docs-and-roadmaps.md#OQ-DR2), designer mechanism `D5` in [`§3.2`](./scoped-docs-and-roadmaps.md#32-single-admin-family-access-and-bounded-bridging)):**
    - `Config.Bridges []BridgeConfig`: `name` (unique slug -> `bridge:<name>`), `remote_url` (`http(s)`), `token_file` (relative paths resolved in `config.Load` against `config.yaml`'s dir) or inline `token`, `direction` (`push` [default] | `pull` | `bidirectional`), `trust_mode` (`cross_trust` [fail-closed default] | `same_trust`), non-empty `projects` allowlist, optional `project_map` (`local -> remote`), optional `visibilities` (subset of `public`, `peers`; `private` rejected; default `[public, peers]` for `same_trust`, `[public]` for `cross_trust`), optional `tags` (case-insensitive match on `Labels`, `Topics`, or resolved `audienceTags`).
    - `PrincipalBridge = "bridge"` (`ID: "bridge:<name>"`, `IsHuman: false`) derived from `kind: bridge` bearer tokens; `ActionBridgeSync` permits `isHubLevelPrincipal` or `PrincipalBridge` with matching explicit policy rule or bound project ownership (`forbid > require_human > allow`).
    - Transport is HTTP/JSON with `Authorization: Bearer <token>` behind `BridgeTransport` / `HTTPBridgeTransport` targeting `POST /v1/bridges/{name}/sync` (push) and `GET /v1/bridges/{name}/export?project=<remote_project>[&since=<RFC3339>]` (pull). Receiving hub never trusts sender-asserted `trust_mode`; it uses its own local `BridgeConfig` for `{name}`, failing closed to `cross_trust`.
    - Identity, ID mapping, comments, loop prevention, and conflicts: destination assigns local sequential `<PROJECT>-<N>` IDs and binds via `ExternalRef{Adapter: "bridge:<name>", Kind: "ticket", Key: "<remote_project>/<remote_ticket_id>", State, SyncedAt}` (`UpsertExternalTicket`, local-wins on mutable ticket fields, `ExternalRef` refreshed). Comments deduplicate via `Comment.ExternalID = "bridge:<name>:<source_ticket_id>/<source_comment_id>"` (`ImportExternalComment`); `cross_trust` exports only `public` comments; `same_trust` exports `public` and `internal` comments unless `sensitivity == "private"`. Bridged tickets (`ExternalRef.Adapter == "bridge:<name>"`) are never re-exported as new tickets; only newly authored local eligible comments reply back via `origin_ticket_id`.
    - Direction & `cross_trust` `/outbox` ownership:
      - `push`: `same_trust` pushes immediately over HTTP; `cross_trust` queues canonical `<store>/.bridge_outbox/BO-<N>.yaml` (`model.BridgeOutboxItem`, deduplicated by `PayloadHash`, no SQLite schema bump) in the **source hub's `/outbox`** until the **source host admin** approves (`POST /ui/outbox/bridge/{id}/approve`) or rejects (`POST /ui/outbox/bridge/{id}/reject`).
      - `pull` (and `cross_trust` received pushes): `same_trust` auto-admits (`trust: peer`, non-quarantined); `cross_trust` imports into the **destination hub's `/outbox`** as Gate 1 quarantined tickets (`trust: untrusted`, `lifecycle_state: quarantined`) for the **destination host admin** to Admit or Decline.
      - `bidirectional`: executes `pull` then `push` in one `BridgeSync` invocation with loop prevention.
- **Preconditions:** `dr-4` landed; `internal/server/human_auth.go`, `internal/server/policy_api.go`, `internal/config/config.go`, `internal/hub/external.go`, and `internal/store/policy_proposals.go` match the map.
- **Tests first:** Add tests in `internal/config/config_test.go`, `internal/policy/policy_test.go`, `internal/store/bridge_outbox_test.go`, `internal/hub/bridge_test.go`, `internal/server/human_auth_test.go`, `internal/server/policy_api_test.go`, `internal/server/bridge_api_test.go`, and `internal/web/embed_test.go`:
  1. Named consumer `v2` cookie authenticates as `human:<name>` (`Kind: PrincipalConsumer`, `IsHuman: false`), reads allowed board/outbox pages, is denied (`403`) on `requireHumanApproval` routes and `ActionRoadmapSync`/`ActionBridgeSync`, is revoked when removed from `web_auth.consumers`, stays `v2` across cookie refreshes, and keeps `v1` host-admin cookies valid.
  2. `BridgeConfig` validation rejects empty `projects`, `"private"` visibility, invalid `direction`/`trust_mode`, duplicate names, and resolves relative `token_file`.
  3. `same_trust` bridge auto-syncs allowlisted project tickets/comments (`push`, `pull`, `bidirectional`) with `ExternalRef` local-ID mapping, local-wins conflict preservation, comment dedup, and zero echo loops; drops non-allowlisted projects, `private` tickets, and non-matching tags.
  4. `cross_trust` bridge holds outbound pushes in the **source** hub's `/outbox` (`<store>/.bridge_outbox/BO-<N>.yaml`, deduplicated by `PayloadHash`, zero bytes sent before host-admin approval) and holds inbound pulls/pushes in the **destination** hub's Gate 1 `/outbox` (`quarantined`), enforcing host-admin-only approval on both sides and ignoring sender-asserted `trust_mode`.
  - Red command: `go test -timeout 60s -run 'Test(ConsumerHuman|BoundedBridge|BridgeConfig|BridgeOutbox|BridgeAPI|RenderOutboxBridge)' ./internal/model/... ./internal/config/... ./internal/policy/... ./internal/store/... ./internal/hub/... ./internal/server/... ./internal/web/...`
- **Change:**
  - `internal/model/model.go`: add `BridgeSyncPayload`, `BridgeTicketPayload`, `BridgeCommentPayload`, `BridgeApplyResult`, `BridgeOutboxItem`, and bridge direction/trust/status constants.
  - `internal/config/config.go`: add `ConsumerConfig` + `Consumers []ConsumerConfig` under `WebAuthConfig`, and `BridgeConfig` + `Bridges []BridgeConfig` under `Config` with validation and relative `TokenFile` resolution in `Load`.
  - `internal/policy/policy.go`: add `PrincipalConsumer`, `PrincipalBridge`, `ConsumerHumanPrincipal`, `kind: bridge` handling in `PrincipalFromToken`, consumer read/discover handling in `evalReadDiscover`, and `PrincipalBridge` handling for `ActionBridgeSync`.
  - `internal/store/bridge_outbox.go` (new): atomic `<store>/.bridge_outbox/BO-<N>.yaml` CRUD (`CreateBridgeOutboxItem`, `GetBridgeOutboxItem`, `ListBridgeOutboxItems`, `UpdateBridgeOutboxItem`).
  - `internal/hub/hub.go`: add `bridgeTransport BridgeTransport` field and `SetBridgeTransport`.
  - `internal/hub/bridge.go` (new): implement `BridgeTransport`, `HTTPBridgeTransport`, `Hub.BridgeSync`, `Hub.ExportBridgePayload`, `Hub.ApplyBridgePayload`, `Hub.ListBridgeOutbox`, `Hub.ApproveBridgeOutboxItem`, `Hub.RejectBridgeOutboxItem`.
  - `internal/server/human_auth.go`: add `humanAuthCode`/`humanSession`, `v2` consumer cookie sign/verify (checking `web_auth.consumers`), `/v1/auth/human-code?principal=...`, `hasAdminHumanSession` vs `hasValidHumanSession`, and session-preserving refresh.
  - `internal/server/policy_api.go`: resolve consumer `v2` sessions to `ConsumerHumanPrincipal` with explicit `bound` projects when `projects`/`boundaries` are configured; keep `HumanPrincipal()` exclusively for `v1` host-admin sessions.
  - `internal/server/bridge_api.go` (new): handlers for `POST /v1/bridges/{name}/sync`, `GET /v1/bridges/{name}/export`, `POST /ui/outbox/bridge/{id}/approve`, `POST /ui/outbox/bridge/{id}/reject`.
  - `internal/server/server.go`: update `Server.humanCodes` type, register bridge API and human-gated `/ui/outbox/bridge/{id}/{approve,reject}` routes, wire `BridgeOutboxItems` and `hasAdminHumanSession` into `/outbox` & sidebar, and preserve consumer session on `protectedWebRoute` refresh.
  - `internal/web/embed.go`, `internal/web/templates/outbox.html`: add `OutboxData.BridgeOutboxItems` and render pending `cross_trust` bridge writes in `/outbox`.
- **Gates:**
  - `go test -timeout 60s ./internal/model/... ./internal/config/... ./internal/policy/... ./internal/store/... ./internal/hub/... ./internal/server/... ./internal/web/...`
  - `just check-fast`
- **Fences:** `internal/model/model.go`, `internal/model/model_test.go`, `internal/config/config.go`, `internal/config/config_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/store/bridge_outbox.go`, `internal/store/bridge_outbox_test.go`, `internal/hub/hub.go`, `internal/hub/bridge.go`, `internal/hub/bridge_test.go`, `internal/server/server.go`, `internal/server/human_auth.go`, `internal/server/human_auth_test.go`, `internal/server/policy_api.go`, `internal/server/policy_api_test.go`, `internal/server/bridge_api.go`, `internal/server/bridge_api_test.go`, `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/outbox.html`.
- **Commit message:** `feat(bridge): add named human consumer auth and bounded cross-hub bridges`
- **Criteria:**
  - **c1:** Named human consumers authenticate via host-minted browser links without server admin privileges.
  - **c2:** Bounded bridges enforce project/visibility allowlists, auto-syncing `same_trust` bridges and `/outbox`-gating `cross_trust` bridges.

### Task dr-6: Roadmap & Docs Web UI tab

- **After:** dr-4
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - Synced roadmap entries and `kind: roadmap` tickets appear on a dedicated per-project **Roadmap** tab (plus Docs index), excluded from the default ticket queue.
  - Show publication (`PublishedAt` and `ContentHash` from `s.hub.Index().GetSnapshotHash(slug, "roadmap")`) and verification (`RoadmapVerification{Status, VerifiedAt, Reason}`) separately; age alone never establishes staleness or verification failure, and `RoadmapSnapshot.Warnings` (duplicate-slug ordinal warnings from `model.AssignRoadmapRepoKeys`) are not verification failures (designer decision `D6` in [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md#verification-record-contract); owner may overturn).
  - Hub-side verification persistence and public-source checks land in `tg-5` and `tg-6` ([`ticket-dependency-graphs-plan.md`](./ticket-dependency-graphs-plan.md)). In `dr-6`, `server.go` passes an unrecorded (`Status: ""`) `RoadmapVerification` rather than modifying `internal/model`/`internal/store`/`internal/index` or aliasing `synced_at`; `RenderRoadmap` renders all three states (`""`/`"unverified"`, `"verified"`, `"failed"`) so `tg-5`/`tg-6` can wire persisted records directly into `RoadmapData`.
  - Sidebar counts and listings omit projects/items unreadable to the current principal (reusing `s.newWebReadGateForRequest(r)`, `s.webVisibleProjects(gate)`, and `s.web.BuildSidebar`).
- **Preconditions:** `dr-4` landed; `internal/web/embed.go` and `internal/web/templates/board.html` match the map.
- **Tests first:** Add tests in `internal/web/embed_test.go` and `internal/server/roadmap_api_test.go`:
  1. `RenderRoadmap` renders synced entries, materialized ticket links (`/tickets/<ID>`), docs index, visibility pills, and separate publication and verification metadata across all three states (`""`/`"unverified"` with no warning and no fabricated verification timestamp, `"verified"` with separate `VerifiedAt`, and `"failed"` with a verification warning banner and `Reason`), and renders no stale or failure warning when `PublishedAt`/`SyncedAt` is arbitrarily old (e.g., > 30 days ago).
  2. `GET /roadmap` and `GET /projects/{slug}/roadmap` enforce compartment and per-item visibility isolation (`404` when disallowed or missing, unreadable entries/docs omitted, sidebar counts/listings restricted to visible projects, publication fields populated from `s.hub.Index().GetSnapshotHash`, verification rendered as unrecorded).
  - Red command: `go test -timeout 60s -run 'Test(RenderRoadmap|WebRoadmap)' ./internal/web/... ./internal/server/...`
- **Change:**
  - `internal/web/embed.go`: add `RoadmapVerification` (`Status`, `VerifiedAt`, `Reason`), `RoadmapData` (with separate `PublishedAt`/`ContentHash` and `Verification`, plus `Entries`, `Docs`, `Sidebar`, project metadata), `RenderRoadmap`, preload `"roadmap.html"` in `NewRenderer`, and add `RoadmapActive` on `SidebarData` as needed.
  - `internal/web/templates/roadmap.html` (new), `internal/web/templates/board.html`, `internal/web/static/style.css`: add Roadmap tab navigation link, synced roadmap entries with materialized ticket links and visibility pills, docs list, and separate publication and verification status display (rendering a verification warning only when `Verification.Status == "failed"`).
  - `internal/server/server.go`: register `GET /roadmap` and `GET /projects/{slug}/roadmap` Web UI routes using `s.newWebReadGateForRequest`, `s.webVisibleProjects`, `allowsProjectDiscover`/`allowsProjectRead`, per-item `itemAllowed` (`policy.ActionRoadmapRead`/`policy.ActionDocRead`), `s.hub.Index().ListRoadmapEntries`, `s.hub.Index().ListProjectDocs`, and `s.hub.Index().GetSnapshotHash`; pass an unrecorded `RoadmapVerification{}` until `tg-5`/`tg-6` persist verification records.
- **Gates:**
  - `go test -timeout 60s ./internal/web/... ./internal/server/...`
  - `just check-fast`
- **Fences:** `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/roadmap.html`, `internal/web/templates/board.html`, `internal/web/static/style.css`, `internal/server/server.go`, `internal/server/roadmap_api_test.go`.
- **Commit message:** `feat(web): add per-project Roadmap and Docs Web UI tab with publication and verification status`
- **Criteria:**
  - **c1:** Dedicated Roadmap & Docs tab renders synced entries, materialized ticket links, docs index, and separate publication/verification status (supporting unrecorded, verified, and failed-check warning states without deriving staleness from elapsed time) while keeping `kind: roadmap` out of the default board.
  - **c2:** Web UI routes (`GET /roadmap`, `GET /projects/{slug}/roadmap`) and sidebar counts enforce compartment and visibility isolation (`404` on disallowed projects, zero existence leakage).

### Task dr-7: CLI verbs (`roadmap sync`, `docs sync`, `roadmap <project>`, `policy explain --action read`)

- **After:** dr-4
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - *Designer specification (`D7` in [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md#checkout-parsing-grammar-and-hub-side-sidecar-visibility-resolution); owner may overturn):*
    - **Sidecar rules live on the hub (`<store>/<project>/project.yaml`), never in the repo checkout.** The CLI never reads `project.yaml`; it leaves top-level `ContentHash` empty (`""`) on `model.RoadmapSnapshot` and `model.DocsSnapshot` (which marshals as `"content_hash": ""` because neither struct tag has `omitempty`, matching `decodeSnapshotBody` in `internal/server/roadmap_api.go`). In `Hub.SyncRoadmap` and `Hub.SyncDocs` (`internal/hub/roadmap.go`), before `NormalizeVisibility` / `AssignRoadmapRepoKeys` / `computeSnapshotHash`, resolve `proj.Docs.EffectiveVisibilityForPath(targetPath)` (normalized `e.DocPath` if non-empty, else normalized `e.RoadmapPath` with `"docs/roadmap.md"` fallback for roadmap entries; normalized `d.RepoPath` for docs) whenever an incoming entry's `visibility` is empty (`""`), and inherit rule `audience` when `audience_tags` is empty. Preserve explicit frontmatter `visibility` (including `private`) so a permissive sidecar rule never widens an explicit `private` doc; fail closed to `private` when both frontmatter and sidecar rules omit visibility. When `strings.TrimSpace(snap.ContentHash) == ""`, the hub computes `snap.ContentHash` over the post-sidecar normalized entries.
    - **`flapboard roadmap sync [--project <slug>] [--file <path>] [--root <dir>] [--url <url>] [--token <tok>] [--json]`:** `--project` falls back to `model.CanonicalProject(os.Getenv("FLAPBOARD_ACTOR"))` when omitted (error if still empty). `--file` defaults to `docs/roadmap.md` relative to `--root` (default `.`); missing file exits non-zero without calling the hub, while an existing file with zero list items sends `entries: []`. Parses plain prose Markdown lists like `docs/roadmap.md` (H2 -> `section`, H3 inside H2 -> default `milestone`; top-level `-`/`*`/`+`/`1.` items -> `RoadmapEntry` with continuation lines in `body`; leading local `.md` link `[Text](target)` -> `title` + normalized `doc_path` resolved relative to `path.Dir(roadmap_path)` via `path.Join` + `model.NormalizeRepoPath`; leading `**Title**` or first sentence fallback -> `title` with empty `doc_path`; optional `[x]`/`[X]` checkbox -> `status: "resolved"`; optional inline `[status: ..., priority: ..., milestone: ...]` validated against `model.ValidStatuses`/`model.ValidPriorities`; canonical `\b([A-Z][A-Z0-9]*(?:-[A-Z][A-Z0-9]*)*-[0-9]+)\b` ticket IDs -> `originating_tickets`; for doc-backed entries whose local `doc_path` exists under `--root`, read optional YAML frontmatter `visibility`/`audience`, otherwise leave `visibility: ""` for hub sidecar resolution). `POST`s `model.RoadmapSnapshot` (with `ContentHash: ""`, serialized as `"content_hash": ""`) to `/v1/projects/{slug}/roadmap/sync` and prints warnings to `stderr` (or full JSON under `--json`).
    - **`flapboard docs sync [--project <slug>] [--path <file|dir|glob>]... [--root <dir>] [--url <url>] [--token <tok>] [--json]`:** Coexists with Goldfish L2 `flapboard docs` in `internal/cli/docs.go` — when `len(args) > 0 && args[0] == "sync"`, dispatch to `cmdDocsSync`; keep `flapboard docs` and `flapboard docs --output json|table` / `--json` unchanged. Repeatable `--path` (using `stringSlice`) defaults to `docs` (recursive `*.md` under `--root`, excluding `docs/roadmap.md` on the default scan); reject paths escaping `--root`; deduplicate and sort by normalized `repo_path`. Parse optional leading YAML frontmatter (`title`, `visibility`, `audience` string or list — unknown keys ignored; unknown non-empty `visibility` fails closed to `"private"` on client; when `visibility` is omitted and `audience` contains visibility tier names, pick the most restrictive tier `private` < `peers` < `public`, keeping non-tier tags in `audience_tags` and leaving `visibility: ""` if no tier is present), fallback `title` to first `# H1` then filename stem, strip frontmatter from `body`, set per-doc `content_hash` (`sha256:` of raw file bytes), and `POST` `model.DocsSnapshot` (with `ContentHash: ""`, serialized as `"content_hash": ""`) to `/v1/projects/{slug}/docs/sync`.
    - **No checkout mutation:** Network, auth (`401`/`403`/`404`), or `413` errors exit non-zero with the HTTP error and never create, edit, or delete any file in the repository checkout.
    - **`flapboard roadmap <project> [--url <url>] [--token <tok>] [--json]`** (supporting flags before or after `<project>` via `parseVariadicFlags`, and `roadmap --help` exiting 0): calls `GET /v1/projects/{slug}/roadmap` (`project`, `content_hash`, `synced_at`, `entries`) and renders synced entries (section, title, repo_key, optional status/priority/milestone, materialized ticket ID, visibility) or JSON.
    - **`flapboard policy explain --action read|discover|doc:read|roadmap:read ...`:** `internal/server/policy_api.go` (`handlePolicyExplain`) already supports `visibility`, `boundary`/`target_boundary`, and `audience`/`audience_tags`, and `policy.NormalizeAction` already maps `read`/`discover`. Wire `--visibility`, `--boundary`, and `--audience` flags in `internal/cli/policy.go`, show them in text `resource:` output when populated, and document `read`/`discover` in `printPolicyUsage`.
- **Preconditions:** `dr-4` landed; `internal/server/roadmap_api.go`, `internal/server/policy_api.go`, `internal/hub/roadmap.go`, `internal/cli/docs.go`, and `internal/cli/policy.go` match the map.
- **Tests first:** Add tests in `internal/hub/roadmap_test.go`, `internal/cli/roadmap_test.go`, and `internal/cli/policy_test.go`:
  1. Hub sidecar tests in `internal/hub/roadmap_test.go`: `SyncRoadmap` and `SyncDocs` apply `Project.Docs.EffectiveVisibilityForPath` when incoming `visibility` is omitted, preserve explicit frontmatter `visibility` (including `private` under a `public` rule), fail closed to `private` when unmatched, and change `content_hash` when a `project.yaml` rule changes.
  2. Parser & CLI tests in `internal/cli/roadmap_test.go`: parse plain prose bullets matching `docs/roadmap.md` (leading local `.md` links resolved relative to `roadmap_path`, leading bold spans with mid-sentence non-doc links staying heading-backed, external URLs staying heading-backed, backticked `FLAPBOARD-32-...` and hyphenated `YOLO-JAIL-14` ticket extraction, optional checkbox & `[status/priority/milestone]`), parse doc YAML frontmatter (`visibility`, one-line `audience: peers`, multi-tier fail-closed `audience: [public, private]`, non-tier `audience: [ops]`, unknown keys ignored), verify `flapboard roadmap sync` and `flapboard docs sync` send snapshots, handle `200` `no_op: true`, exit non-zero on `413`/`401` without modifying repo files, keep `flapboard docs --output json` working, and render `flapboard roadmap <project>` in text and JSON.
  3. Policy CLI tests in `internal/cli/policy_test.go`: `flapboard policy explain --action read --project <slug> --visibility peers --boundary oss --audience agents` (and `--action discover`) in text and `--json` output.
  - Red command: `go test -timeout 60s -run 'Test(RoadmapSidecar|DocsSidecar|ParseRoadmap|ParseDocFrontmatter|CLIRoadmap|CLIDocsSync|CLIPolicyExplainRead)' ./internal/hub/... ./internal/cli/...`
- **Change:**
  - `internal/hub/roadmap.go`: apply `proj.Docs.EffectiveVisibilityForPath` in `SyncRoadmap` and `SyncDocs` when incoming entry `visibility` is empty (and inherit rule `audience` when empty) before `NormalizeVisibility` / `AssignRoadmapRepoKeys` / `computeSnapshotHash`.
  - `internal/cli/roadmap.go` (new): implement roadmap & doc checkout parsers, `cmdRoadmap` (`sync`, `<project>`, `--help`), and `cmdDocsSync`.
  - `internal/cli/docs.go`: dispatch `sync` in `cmdDocs` without changing Goldfish `docs [--output json|table] [--json]`; add `roadmap` to `commandRegistry` and note `docs sync` in `docs` summary.
  - `internal/cli/cli.go`: dispatch `case "roadmap":` in `Run` and add `roadmap` to `printUsage` (matching `commandRegistry`).
  - `internal/cli/policy.go`: add `--visibility`, `--boundary`, and `--audience` flags to `cmdPolicyExplain`, include them in text `resource:` output when populated, and update `printPolicyUsage`.
- **Gates:**
  - `go test -timeout 60s ./internal/hub/... ./internal/cli/...`
  - `just check-fast`
- **Fences:** `internal/hub/roadmap.go`, `internal/hub/roadmap_test.go`, `internal/cli/cli.go`, `internal/cli/roadmap.go`, `internal/cli/roadmap_test.go`, `internal/cli/docs.go`, `internal/cli/cli_test.go`, `internal/cli/policy.go`, `internal/cli/policy_test.go`, `docs/roadmap.md`.
- **Commit message:** `feat(cli): add roadmap sync, docs sync, roadmap list, and read/discover policy explain`
- **Criteria:**
  - **c1:** `flapboard roadmap sync` and `flapboard docs sync` parse local Markdown/frontmatter, push snapshots over HTTP with hub-side `project.yaml` sidecar visibility resolution (failing closed to `private`), preserve Goldfish `flapboard docs`, and never mutate repo files on success or failure.
  - **c2:** `flapboard roadmap <project>` and `flapboard policy explain --action read` (with `--visibility`/`--boundary`/`--audience`) work and pass hub + CLI tests and `just check-fast`.

---

## Ships with

- **Tests by level:** Unit + property + `FuzzPolicyEvaluate` in `internal/policy`; pure diff + materialization + bridge unit tests in `internal/hub`; schema v18 + queue exclusion in `internal/index`; end-to-end compartment `404`/zero-leakage + `413` + sync no-op HTTP tests in `internal/server/roadmap_api_test.go`; Web UI template tests in `internal/web/embed_test.go`; CLI tests in `internal/cli/cli_test.go`.
- **Docs & surfaces:** Update `printUsage` in `internal/cli/cli.go`, `docs/roadmap.md` links/status as tasks land, and graduate `docs/design/scoped-docs-and-roadmaps.md` to `docs/reference/` after all tasks land.
- **Norms enforced:** `just check-fast` (`gofmt`, `go vet`, `staticcheck`, `statemap check`, `go test -short -race ./...`) before every commit; `just check-ci` before landing.

---

## Don't

- **Never write Flapboard IDs or sync markers into any repo checkout** — repositories own their Markdown (`P2`).
- **Never use on-the-fly LLM summarization for visibility** — visibility is deterministic `internal/policy` rules (`P4`).
- **Never leak existence, counts, or titles on `404`** — unreadable projects/items must be invisible across search, counts, and SSE.

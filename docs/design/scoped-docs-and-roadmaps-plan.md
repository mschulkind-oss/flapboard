---
status: accepted
stage: DECIDED
owner: mschulkind
planning-actions: none
next: "Execute Tasks dr-1 through dr-7 in order"
depends-on:
  - ./scoped-docs-and-roadmaps.md
---

# Scoped Docs, Network-Synced Roadmaps, and Compartments — Companion Build Plan

**Status:** 2026-12-13. Completed against the tree, written against `4e24556`.
**Design:** [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md).

> **Precedence.** [`scoped-docs-and-roadmaps.md`](./scoped-docs-and-roadmaps.md) owns all behavioral decisions (`D1`–`D3`, [`OQ-DR1`](./scoped-docs-and-roadmaps.md#OQ-DR1), [`OQ-DR2`](./scoped-docs-and-roadmaps.md#OQ-DR2), [`OQ-DR3`](./scoped-docs-and-roadmaps.md#OQ-DR3)). The tree wins on cosmetic fact; this plan is advice and is the first thing to be wrong. Never twist the code to match the plan.
>
> **Stop and report; do not commit** if a predicted red test fails to fail, a named file is dirty with unrelated work, a named symbol is missing, the fix requires files outside the task's fence, or an unrelated gate fails.

---

## Map

| Path | Change |
| :--- | :--- |
| `internal/model/model.go` | `Project.Boundary`, `Project.Docs`, `RoadmapSnapshot`, `RoadmapEntry`, `DocEntry`, `SnapshotDiff`, `KindRoadmap` |
| `internal/model/model_test.go` | Unit tests for boundary defaults, visibility defaults, repo-key normalization |
| `internal/config/config.go` | Consumer human principals (`web_auth`), `bridges` config (`BridgeConfig`) |
| `internal/config/config_test.go` | Config parsing & validation tests for boundaries, consumers, and bridges |
| `internal/policy/policy.go` | `read`/`discover`/`sync`/`bridge` actions, compartment matrix, visibility tier gating |
| `internal/policy/policy_test.go` | Unit, property, and `FuzzPolicyEvaluate` seed cases for compartments & fail-closed visibility |
| `internal/store/snapshots.go` | **new** — atomic hub-side `<store>/<project>/snapshots/` persistence |
| `internal/store/snapshots_test.go` | **new** — atomic snapshot round-trip and empty-snapshot tests |
| `internal/index/index.go` | Schema v18 (`roadmap_entries`, `project_docs`), queue exclusion for `kind = 'roadmap'` |
| `internal/index/index_test.go` | Update schema version assertion (`"18"`), snapshot index & queue exclusion tests |
| `internal/hub/roadmap.go` | **new** — pure `DiffRoadmapSnapshots`, `SyncRoadmap`, `SyncDocs`, lazy materialization, rename/vanish catch-up |
| `internal/hub/bridge.go` | **new** — bounded instance-to-instance bridge (`same_trust` auto-sync vs `cross_trust` `/outbox` gate) |
| `internal/hub/roadmap_test.go` | **new** — pure diff, Jaccard rename, vanish -> `needs_info`, lazy materialization tests |
| `internal/server/server.go` | Compartment filtering on read/search/SSE/counts; roadmap/doc sync & read HTTP routes |
| `internal/server/human_auth.go` | Named consumer human principals in signed session cookie |
| `internal/server/roadmap_api_test.go` | **new** — HTTP `404` isolation, `413` payload cap, `200` hash no-op, lazy materialize tests |
| `internal/web/embed.go` | `RoadmapData`, sidebar compartment filtering, source verification display helpers |
| `internal/web/templates/roadmap.html` | **new** — per-project Roadmap & Docs tab template |
| `internal/web/templates/board.html` | Add Roadmap tab link in project navigation |
| `internal/web/static/style.css` | Styles for Roadmap tab, stale badge, visibility pills |
| `internal/web/embed_test.go` | Render tests for Roadmap tab, stale badge, visibility pills |
| `internal/cli/cli.go` | `flapboard roadmap sync`, `flapboard docs sync`, `flapboard roadmap <project>`, `policy explain` read/discover flags |
| `internal/cli/cli_test.go` | CLI tests for sync, no repo mutation on failure, `policy explain --action read` |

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
  - Single-admin consumer access (`FLAPBOARD-18`): named human principals (e.g., `human:hayley`) sign in via host-minted browser link and share the board/outbox view without CLI or server admin privileges.
  - Bounded bridge ([`OQ-DR2`](./scoped-docs-and-roadmaps.md#OQ-DR2)): administrator configures `bridge:<name>` with allowlisted projects/tags, direction, and trust mode: `same_trust` auto-syncs tickets/comments; `cross_trust` gates writes in `/outbox` for human approval.
- **Preconditions:** `dr-4` landed; `internal/server/human_auth.go` and `internal/config/config.go` match the map.
- **Tests first:** Add tests in `internal/server/human_auth_test.go`, `internal/config/config_test.go`, and `internal/hub/bridge_test.go`:
  1. Consumer human principal cookie authenticates as `human:<name>` (`IsHuman: false` for server-admin-only gates or scoped consumer role, while allowing board/outbox read) and existing `v1` host-admin cookies remain valid.
  2. `same_trust` bridge syncs allowlisted project tickets/comments; `cross_trust` bridge queues writes into `/outbox` for human approval and drops non-allowlisted projects.
  - Red command: `go test -timeout 60s -run 'Test(ConsumerHuman|BoundedBridge)' ./internal/config/... ./internal/hub/... ./internal/server/...`
- **Change:**
  - `internal/config/config.go`: add `Consumers []ConsumerConfig` under `WebAuthConfig` and `Bridges []BridgeConfig` under `Config`.
  - `internal/server/human_auth.go`: support named consumer principal in signed session cookie and `/v1/auth/human-code?principal=...`.
  - `internal/hub/bridge.go` (new): implement `BridgeSync` with project/visibility allowlist and `same_trust` vs `cross_trust` (`/outbox` gate) modes.
- **Gates:**
  - `go test -timeout 60s ./internal/config/... ./internal/hub/... ./internal/server/...`
  - `just check-fast`
- **Fences:** `internal/config/config.go`, `internal/config/config_test.go`, `internal/policy/policy.go`, `internal/policy/policy_test.go`, `internal/hub/bridge.go`, `internal/hub/bridge_test.go`, `internal/server/human_auth.go`, `internal/server/human_auth_test.go`.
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
  - Show publication and last verification separately; age alone does not establish staleness.
  - Sidebar counts and listings omit projects/items unreadable to the current principal.
- **Preconditions:** `dr-4` landed; `internal/web/embed.go` and `internal/web/templates/board.html` match the map.
- **Tests first:** Add tests in `internal/web/embed_test.go` and `internal/server/roadmap_api_test.go`:
  1. `RenderRoadmap` renders synced entries, materialized ticket links, visibility pills, and a verification warning for failed checks, never from elapsed time alone.
  2. `GET /roadmap` / `GET /projects/{slug}/roadmap` enforces compartment isolation (`404` when disallowed).
  - Red command: `go test -timeout 60s -run 'Test(RenderRoadmap|WebRoadmap)' ./internal/web/... ./internal/server/...`
- **Change:**
  - `internal/web/embed.go`: add `RoadmapData`, `RenderRoadmap`, verification and publication evidence, and compartment-filtered sidebar builder.
  - `internal/web/templates/roadmap.html` (new), `internal/web/templates/board.html`, `internal/web/static/style.css`: add Roadmap tab, stale badge, and docs list.
  - `internal/server/server.go`: register `GET /roadmap` / `GET /projects/{slug}/roadmap` Web UI routes.
- **Gates:**
  - `go test -timeout 60s ./internal/web/... ./internal/server/...`
  - `just check-fast`
- **Fences:** `internal/web/embed.go`, `internal/web/embed_test.go`, `internal/web/templates/roadmap.html`, `internal/web/templates/board.html`, `internal/web/static/style.css`, `internal/server/server.go`, `internal/server/roadmap_api_test.go`.
- **Commit message:** `feat(web): add per-project Roadmap and Docs Web UI tab with stale sync indicator`
- **Criteria:**
  - **c1:** Dedicated Roadmap & Docs tab renders synced entries, materialized ticket links, and verification status while keeping `kind: roadmap` out of the default board.
  - **c2:** Web UI routes and sidebar counts enforce compartment isolation.

### Task dr-7: CLI verbs (`roadmap sync`, `docs sync`, `roadmap <project>`, `policy explain --action read`)

- **After:** dr-4
- **Seat:** build
- **Waits on questions:** none
- **Settled (do not re-open):**
  - `flapboard roadmap sync` and `flapboard docs sync` read local checkout (`docs/roadmap.md`, configured docs, `project.yaml` sidecar rules, `audience` frontmatter) and `POST` snapshots over HTTP.
  - Network, auth, or `413` errors exit non-zero with the HTTP error and never mutate any repository file.
  - `flapboard roadmap <project>` lists synced roadmap entries; `flapboard policy explain --action read ...` explains governing compartment + visibility rules.
- **Preconditions:** `dr-4` landed; `internal/cli/cli.go` matches the map.
- **Tests first:** Add tests in `internal/cli/cli_test.go`:
  1. `flapboard roadmap sync` and `flapboard docs sync` parse markdown bullets/frontmatter, send snapshots, handle `200` no-op, and exit non-zero on `413`/`401` without modifying repo files.
  2. `flapboard roadmap <project>` and `flapboard policy explain --action read --project <slug>` return expected JSON/text output.
  - Red command: `go test -timeout 60s -run 'TestCLI(Roadmap|DocsSync|PolicyExplainRead)' ./internal/cli/...`
- **Change:**
  - `internal/cli/cli.go`: add `roadmap` (`sync`, `<project>`) and `docs` (`sync`) subcommands, update `cmdPolicy` explain flags (`--action read|discover`), and update `printUsage`.
- **Gates:**
  - `go test -timeout 60s ./internal/cli/...`
  - `just check-fast`
- **Fences:** `internal/cli/cli.go`, `internal/cli/cli_test.go`, `internal/cli/policy.go`, `internal/cli/policy_test.go`, `docs/roadmap.md`.
- **Commit message:** `feat(cli): add roadmap sync, docs sync, roadmap list, and read/discover policy explain`
- **Criteria:**
  - **c1:** `flapboard roadmap sync` and `flapboard docs sync` push snapshots over HTTP and never mutate repo files on success or failure.
  - **c2:** `flapboard roadmap <project>` and `flapboard policy explain --action read` work and pass CLI tests and `just check-fast`.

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
